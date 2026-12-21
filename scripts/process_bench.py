#!/usr/bin/env python3
"""Linux process measurements with a shared loopback streaming mock."""
import argparse
import http.server
import json
import os
from pathlib import Path
import pty
import statistics
import select
import subprocess
import tempfile
import termios
import threading
import time


PROMPT = "Return the two-word benchmark acknowledgement."
REPLY = "agent ready"


class Mock(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def do_POST(self):
        if self.path != "/v1/chat/completions":
            self.send_error(404)
            return
        self.rfile.read(int(self.headers["Content-Length"]))
        self.server.turns += 1
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        for delta in ("agent ", "ready"):
            chunk = {"id": "mock", "object": "chat.completion.chunk", "model": "mock",
                     "choices": [{"index": 0, "delta": {"role": "assistant", "content": delta}}]}
            self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())
            self.wfile.flush()
        self.wfile.write(b'data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}\n\n'
                         b'data: {"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":2,"total_tokens":14}}\n\n'
                         b'data: [DONE]\n\n')


def sample(pid):
    proc = Path(f"/proc/{pid}")
    fields = (proc / "stat").read_text().rsplit(")", 1)[1].split()
    values = {}
    for filename, keys in (("status", ("VmRSS:", "VmHWM:")), ("smaps_rollup", ("Pss:",))):
        for line in (proc / filename).read_text().splitlines():
            if line.startswith(keys):
                name, kib, _ = line.split()
                values[name[:-1]] = int(kib)
    return values, int(fields[11]) + int(fields[12])


def idle(command, env, stdin, out):
    with subprocess.Popen(command, env=env, stdin=stdin, stdout=out, stderr=out) as process:
        try:
            time.sleep(2)
            start, cpu_start = sample(process.pid)
            t = time.monotonic()
            time.sleep(10)
            end, cpu_end = sample(process.pid)
            cpu = 100 * (cpu_end - cpu_start) / os.sysconf("SC_CLK_TCK") / (time.monotonic() - t)
            return {"start": start, "end": end, "cpu_pct_one_core": round(cpu, 2)}
        finally:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    process.kill()


def memory_recovery(binary, env):
    command = [binary, "headless", "--json"]
    with subprocess.Popen(command, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL) as process:
        try:
            time.sleep(1)
            before, _ = sample(process.pid)
            process.stdin.write(((PROMPT + "\n") * 5).encode())
            process.stdin.flush()
            remaining = 5
            end = time.monotonic() + 20
            buf = b""
            while remaining:
                ready, _, _ = select.select([process.stdout], [], [], max(0, end-time.monotonic()))
                if not ready:
                    raise RuntimeError("timed out reading streamed turns")
                chunk = os.read(process.stdout.fileno(), 8192)
                if not chunk:
                    raise RuntimeError("agent exited during the recovery workload")
                buf += chunk
                while b"\n" in buf:
                    line, buf = buf.split(b"\n", 1)
                    event = json.loads(line)
                    if event["kind"] == "turn.finished":
                        remaining -= 1
            after, _ = sample(process.pid)
            time.sleep(10)
            recovered, _ = sample(process.pid)
            return {"before": before, "after_five_turns": after, "after_10s_idle": recovered}
        finally:
            process.stdin.close()
            if process.poll() is None:
                try:
                    process.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    process.kill()


def read_turns(mode, command, env, count, mock, results_path, **metadata):
    durations = []
    peaks = []
    for i in range(count):
        before = mock.turns
        full_command = ["/usr/bin/time", "-f", "%M", "-o", str(results_path), *command(i)]
        start = time.perf_counter()
        done = subprocess.run(full_command, env=env, capture_output=True, text=True, timeout=90)
        elapsed_ms = (time.perf_counter() - start) * 1000
        if done.returncode or REPLY not in done.stdout or mock.turns != before + 1:
            raise RuntimeError(f"mock response failed (exit {done.returncode}, "
                               f"{mock.turns - before} mock calls): {done.stderr[-1000:]}")
        durations.append(round(elapsed_ms, 2))
        peaks.append(int(results_path.read_text()))
    print(json.dumps({"mode": mode, "one_shot_ms": durations,
                      "median_ms": statistics.median(durations),
                      "peak_rss_kib": peaks, **metadata}), flush=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("binary", type=Path)
    parser.add_argument("--desktop", type=Path)
    parser.add_argument("--openclaw", type=Path, help="path to openclaw.mjs, run with Node")
    parser.add_argument("--hermes", type=Path, help="path to an installed Hermes CLI")
    parser.add_argument("--turns-only", action="store_true")
    parser.add_argument("--recovery", action="store_true")
    args = parser.parse_args()
    binary = str(args.binary.resolve())
    with tempfile.TemporaryDirectory(prefix="agentgo-bench-") as temp, \
            http.server.ThreadingHTTPServer(("127.0.0.1", 0), Mock) as mock:
        home = Path(temp)
        url = f"http://127.0.0.1:{mock.server_port}/v1"
        mock.turns = 0
        metrics = home / "metrics"
        threading.Thread(target=mock.serve_forever, daemon=True).start()
        (home / "config.json").write_text(json.dumps({
            "provider": "mock", "model": "mock",
            "providers": {"mock": {"kind": "openai", "base_url": url}},
        }))
        env = dict(os.environ, AGENTGO_HOME=temp, TERM="xterm-256color")
        read_turns("agentgo", lambda i: [binary, "headless", "--session", f"fresh-{i}", "-p", PROMPT],
                   env, 5, mock, metrics, binary_bytes=Path(binary).stat().st_size)
        if not args.turns_only:
            print(json.dumps({"mode": "headless", **idle([binary, "headless"], env, subprocess.PIPE,
                                                       subprocess.DEVNULL)}), flush=True)
            primary, terminal = pty.openpty()
            try:
                termios.tcsetwinsize(terminal, (30, 120))
                print(json.dumps({"mode": "terminal", **idle(["setsid", "-c", binary, "chat"],
                                                            env, terminal, terminal)}), flush=True)
            finally:
                os.close(primary)
                os.close(terminal)
            if args.desktop:
                with tempfile.TemporaryFile() as diagnostics:
                    try:
                        result = idle([str(args.desktop.resolve()), "gui"], env,
                                      subprocess.DEVNULL, diagnostics)
                    except FileNotFoundError:
                        diagnostics.seek(0)
                        raise RuntimeError(diagnostics.read().decode(errors="replace"))
                print(json.dumps({"mode": "desktop", **result}), flush=True)
        if args.recovery:
            print(json.dumps({"mode": "recovery", **memory_recovery(binary, env)}), flush=True)
        if args.openclaw:
            openclaw = home / "openclaw"
            openclaw.mkdir()
            open_config = openclaw / "openclaw.json"
            open_config.write_text(json.dumps({
                "models": {"providers": {"mock": {"baseUrl": url, "api": "openai-completions",
                                                   "apiKey": "benchmark", "models": [
                                                       {"id": "mock", "name": "Mock"}]}}},
                "agents": {"defaults": {"model": {"primary": "mock/mock"}}},
            }))
            open_env = dict(env, OPENCLAW_STATE_DIR=str(openclaw),
                            OPENCLAW_CONFIG_PATH=str(open_config),
                            OPENCLAW_NO_AUTO_UPDATE="1", DO_NOT_TRACK="1")
            cmd = ["node", str(args.openclaw.resolve()), "agent", "--local", "--json", "-m", PROMPT]
            read_turns("openclaw", lambda i: [*cmd, "--session-id", f"bench-{i}"],
                       open_env, 5, mock, metrics)
        if args.hermes:
            hermes = home / "hermes"
            hermes.mkdir()
            (hermes / "config.yaml").write_text(f'model:\n  provider: custom\n  default: mock\n  base_url: "{url}"\n')
            hermes_env = dict(env, HERMES_HOME=str(hermes), OPENAI_API_KEY="benchmark")
            cmd = [str(args.hermes.resolve()), "chat", "-q", PROMPT]
            read_turns("hermes", lambda _: cmd, hermes_env, 5, mock, metrics)
        mock.shutdown()


if __name__ == "__main__":
    main()

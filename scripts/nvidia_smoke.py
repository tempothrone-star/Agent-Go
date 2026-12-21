#!/usr/bin/env python3
"""Opt-in end-to-end test against NVIDIA, using synthetic data in a temporary home."""

import argparse
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import tempfile
import time


MODEL = "nvidia/nemotron-3.5-super-vl-120b-a12b"
PROMPTS = (
    "/session continuity",
    "The test code word is LARK-731. Reply with exactly ACK.",
    "What was the test code word from my previous message? Reply only with the code word.",
    "/session native",
    "Call math_statistics once with values [7, 11, 13, 29]. Reply only with the sum from the tool.",
    "/session wasm",
    'Call wordcount_word_count once with text "red blue red green". Reply only with the number of unique words.',
    "/session denied",
    'Request text_stats once with text "permission test". If permission is denied, reply only with DENIED.',
    "/session memory",
    "Which release color does Project Saffron use? Reply only with the color from memory.",
    "/quit",
)


def ensure(condition, message):
    if not condition:
        raise RuntimeError(message)


def verify(home, events):
    done = [event["session"] for event in events if event["kind"] == "turn.finished"]
    ensure(done == ["continuity", "continuity", "native", "wasm", "denied", "memory"],
           "expected six successful turns")
    ensure(any(event["kind"] == "text.delta" for event in events), "no streamed text")
    ensure(all(event["data"]["PromptTokens"] > 0 and event["data"]["CompletionTokens"] > 0
               for event in events if event["kind"] == "turn.finished"), "missing token usage")
    allowed = {event["session"]: event["data"]["Allowed"] for event in events
               if event["kind"] == "permission.decision"}
    ensure(allowed == {"native": True, "wasm": True, "denied": False},
           "unexpected tool permission decisions")
    ensure(not any(event["kind"] == "module.started" and event["session"] == "denied"
                   for event in events), "denied tool ran")

    with sqlite3.connect(Path(home) / "agentgo.db") as db:
        replies = db.execute(
            """SELECT session_id, content FROM messages
               WHERE role='assistant' AND tool_call_id='' ORDER BY id"""
        ).fetchall()
        replies = [(session, reply.strip().strip('`.!? ')) for session, reply in replies]
        ensure(replies == [("continuity", "ACK"), ("continuity", "LARK-731"), ("native", "60"),
                           ("wasm", "3"), ("denied", "DENIED"), ("memory", "cobalt")],
               "unexpected persisted replies")
        results = dict(db.execute("SELECT tool_name, content FROM messages WHERE role='tool'"))
        ensure(set(results) == {"math_statistics", "wordcount_word_count", "text_stats"},
               "unexpected persisted tool results")
        ensure(json.loads(results["math_statistics"])["sum"] == 60, "incorrect native result")
        ensure(json.loads(results["wordcount_word_count"])["unique_words"] == 3,
               "incorrect WASM result")
        ensure("permission denied" in results["text_stats"], "missing denied tool result")

    print("PASS: streaming and usage, sessions, native and WASM tools, permission denial, owner memory")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path, help="path to a built Agent-Go CLI")
    args = parser.parse_args()
    key = os.environ.get("NVIDIA_API_KEY")
    if not key:
        parser.error("set NVIDIA_API_KEY in the environment")
    binary = args.binary.resolve()
    module_dir = Path(__file__).resolve().parents[1] / "modules" / "wasm"
    config = {
        "provider": "nvidia",
        "model": MODEL,
        "providers": {"nvidia": {
            "kind": "openai",
            "base_url": "https://integrate.api.nvidia.com/v1",
            "api_key_env": "NVIDIA_API_KEY",
            "requests_per_minute": 40,
            "stream_usage": True,
        }},
        "modules_dir": str(module_dir),
        "security": {"approval_mode": "deny", "auto_allow": [
            "module.invoke:math", "module.invoke:wordcount",
        ]},
        "context": {"summary_trigger_ratio": 0},
        "limits": {"max_turn_seconds": 60, "max_iterations": 3, "max_retries": 0,
                   "max_output_tokens": 512},
    }
    env = os.environ.copy()
    env.pop("AGENTGO_WASM_DIR", None)
    with tempfile.TemporaryDirectory(prefix="agentgo-nvidia-smoke-") as home:
        config_path = Path(home) / "config.json"
        config_path.write_text(json.dumps(config), encoding="utf-8")
        try:
            enable = subprocess.run([binary, "modules", "-home", home, "enable", "wordcount"],
                                    env=env, capture_output=True, text=True, timeout=15)
            ensure(enable.returncode == 0, "could not enable the bundled word-count module")
            owner = subprocess.run([binary, "memory", "-home", home, "add",
                                    "For Project Saffron the release color is cobalt."],
                                   env=env, capture_output=True, text=True, timeout=15)
            ensure(owner.returncode == 0, "could not seed user-authored memory")
            imports = Path(home) / "import.json"
            imports.write_text(json.dumps([{
                "kind": "fact",
                "content": "Project Saffron release color is crimson.",
                "provenance": "owner",
            }]), encoding="utf-8")
            imported = subprocess.run([binary, "memory", "-home", home, "import", imports],
                                      env=env, capture_output=True, text=True, timeout=15)
            ensure(imported.returncode == 0, "could not seed untrusted imported memory")
            start = time.monotonic()
            run = subprocess.run([binary, "headless", "-home", home, "-json"], env=env,
                                 input="\n".join(PROMPTS) + "\n", capture_output=True,
                                 text=True, timeout=375)
            events = [json.loads(line) for line in run.stdout.splitlines() if line]
            for event in events:
                if event["kind"] == "turn.failed":
                    message = event["data"]["Message"].replace(key, "[redacted]")
                    print(f"FAILED {event.get('session', '')}: {message[:300]}")
                elif event["kind"] == "turn.cancelled":
                    print(f"Timed out or cancelled: {event.get('session', '')}")
            ensure(run.returncode == 0, f"headless batch exited with status {run.returncode}")
            verify(home, events)
            print(f"Model: {MODEL}, elapsed: {time.monotonic()-start:.1f}s")
        except (RuntimeError, json.JSONDecodeError, sqlite3.Error, OSError,
                subprocess.TimeoutExpired) as error:
            parser.exit(1, f"Smoke test failed: {str(error).replace(key, '[redacted]')}\n")


if __name__ == "__main__":
    main()

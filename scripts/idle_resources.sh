#!/usr/bin/env bash
# Measure idle RSS, idle CPU and headless startup of the agentgo binary
# against a local mock LLM. Writes a markdown report to
# docs/benchmarks/results/ (or prints to stdout with --stdout).
#
# Usage: scripts/idle_resources.sh [--stdout]
set -euo pipefail
cd "$(dirname "$0")/.."

OUTDIR="docs/benchmarks/results"
TO_STDOUT=0
[ "${1:-}" = "--stdout" ] && TO_STDOUT=1

export GOPROXY=direct GOSUMDB=off GOFLAGS=-mod=mod
TMPDIR_BENCH="$(mktemp -d -t agentgo-bench-XXXX)"
BIN="$TMPDIR_BENCH/agentgo"
go build -tags sqlite_fts5 -o "$BIN" ./cmd/agentgo

HOME_DIR="$(mktemp -d -t agentgo-home-XXXX)"
export AGENTGO_HOME="$HOME_DIR"
PORT=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')
cat > "$HOME_DIR/config.json" <<JSON
{
  "provider": "mock",
  "model": "mock-1",
  "providers": {"mock": {"kind": "openai", "base_url": "http://127.0.0.1:${PORT}/v1"}},
  "security": {"approval_mode": "deny"},
  "monitor": {"active_interval_ms": 500, "idle_interval_ms": 5000}
}
JSON

# Mock LLM (SSE, instant reply).
MOCK_PID=""
cleanup() {
  [ -n "$MOCK_PID" ] && kill "$MOCK_PID" 2>/dev/null || true
}
trap cleanup EXIT
MOCK_PORT=$PORT python3 - <<'PY' &
import json, os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
class H(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length", 0)))
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        self.wfile.write(b'data: {"choices":[{"index":0,"delta":{"content":"idle bench"},"finish_reason":"stop"}]}\n\n')
        self.wfile.write(b'data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":2}}\n\n')
        self.wfile.write(b'data: [DONE]\n\n')
ThreadingHTTPServer(("127.0.0.1", int(__import__("os").environ["MOCK_PORT"])), H).serve_forever()
PY
MOCK_PID=$!
# Fail fast if the mock did not come up.
for _ in $(seq 1 40); do
  if python3 -c "import socket,sys; s=socket.socket(); sys.exit(0 if s.connect_ex(('127.0.0.1', $PORT))==0 else 1)" 2>/dev/null; then
    break
  fi
  sleep 0.1
done
if ! python3 -c "import socket,sys; s=socket.socket(); sys.exit(0 if s.connect_ex(('127.0.0.1', $PORT))==0 else 1)" 2>/dev/null; then
  echo "mock server failed to start on port $PORT" >&2
  exit 1
fi

# --- startup: cold headless one-shot (init + turn + exit) ---
startup_ms=0
for i in 1 2 3; do
  t0=$(date +%s%N)
  "$BIN" headless -p "ping" >/dev/null 2>&1
  t1=$(date +%s%N)
  ms=$(( (t1 - t0) / 1000000 ))
  if [ "$i" = 1 ] || [ "$ms" -lt "$startup_ms" ]; then startup_ms=$ms; fi
done

# --- idle: hold a headless session open on stdin, sample RSS + CPU ---
# FIFO instead of a `sleep | agent` pipeline: `wait` on a pipeline job
# would block on every member; with a FIFO we own the write end.
FIFO="$HOME_DIR/stdin.fifo"
mkfifo "$FIFO"
"$BIN" headless <"$FIFO" >"$HOME_DIR/idle.log" 2>&1 &
AGENT_PID=$!
exec 3>"$FIFO"   # hold stdin open
sleep 2  # let it initialise

read_rss_kb() { awk '/VmRSS/{print $2}' "/proc/$1/status"; }
read_cpu_cs() { awk '{print $14+$15}' "/proc/$1/stat"; }  # utime+stime (clock ticks)

RSS0=$(read_rss_kb "$AGENT_PID")
CPU0=$(read_cpu_cs "$AGENT_PID")
sleep 10
RSS1=$(read_rss_kb "$AGENT_PID")
CPU1=$(read_cpu_cs "$AGENT_PID")
# SIGTERM is handled (graceful shutdown) but the stdin read may still
# block; escalate to SIGKILL so the measurement loop always finishes.
kill "$AGENT_PID" 2>/dev/null || true
sleep 0.5
kill -9 "$AGENT_PID" 2>/dev/null || true
exec 3>&- # close FIFO writer; reader sees EOF
for _ in $(seq 1 50); do
  kill -0 "$AGENT_PID" 2>/dev/null || break
  sleep 0.1
done

HZ=$(getconf CLK_TCK)
cpu_ticks=$((CPU1 - CPU0))
idle_cpu_pct=$(( 100 * cpu_ticks / (HZ * 10) ))
rss_start_mb=$((RSS0 / 1024))
rss_end_mb=$((RSS1 / 1024))

report=$(cat <<MD
# Idle resource measurements

- Date: $(date -u +%Y-%m-%dT%H:%M:%SZ)
- Mock port: $PORT (random)
- Host: $(uname -sm), $(nproc) CPUs, Go $(go version | awk '{print $3}')
- Binary: \`go build -tags sqlite_fts5 ./cmd/agentgo\`
- Method: scripts/idle_resources.sh — mock LLM on 127.0.0.1:$PORT; idle
  session held open on stdin; /proc sampling over a 10 s window.

| Metric | Value | Target |
|---|---|---|
| Idle RSS (start) | ${rss_start_mb} MiB | 10–30 MiB |
| Idle RSS (after 10 s) | ${rss_end_mb} MiB | 10–30 MiB |
| Idle CPU (10 s window) | ${idle_cpu_pct} % | < 1 % |
| Headless one-shot (min of 3, incl. mock round trip) | ${startup_ms} ms | < 1000 ms |

Notes: RSS includes the SQLite page cache and the Go runtime heap.
Startup includes config load, store open (WAL), monitor start, one
streamed turn against the local mock, and process exit.
MD
)

if [ "$TO_STDOUT" = 1 ]; then
  printf '%s\n' "$report"
else
  stamp=$(date -u +%Y%m%d)
  out="$OUTDIR/idle-$stamp.md"
  printf '%s\n' "$report" > "$out"
  printf '%s\n' "$report"
  echo "--- written to $out" >&2
fi

# Comparison results — Agent-Go vs OpenClaw (vs Hermes: blocked)

- Date: 2026-12-21 (UTC)
- Host: Linux x86_64, 2 CPUs, ~3.8 GiB RAM, Go 1.27.5, Node 24.22.3,
  Python 3.11.2
- Mock: one shared in-process SSE mock (OpenAI-compatible,
  `POST /v1/chat/completions` → canned streamed reply + usage) on
  `127.0.0.1:8123` for **both** systems. No network model calls.

## Systems under test

| System | Version | How obtained | Notes |
|---|---|---|---|
| Agent-Go | this repo @ `fbb7e35`+ | `go build -tags sqlite_fts5 ./cmd/agentgo` | default config, approval `deny` |
| OpenClaw | 2026.12.16 (012a457) | `npm install -g openclaw@2026.12.16` (prebuilt), run on Node 24.22.3 from npm pkg `node-linux-x64` (nodejs.org blocked) | `telemetry.enabled=false`, `OPENCLAW_NO_AUTO_UPDATE=1`, `DO_NOT_TRACK=1`; custom provider `mock` (`api: openai-completions`, `auth: none`) |
| Hermes Agent | — | source tarball fetched (119 MB) | **cannot run here — see below** |

Benchmark-subject adjustments (documented for honesty): OpenClaw's
`@matrix-org/matrix-sdk-crypto-nodejs` postinstall was no-op'd (its
native-lib download host is unreachable; matrix E2EE is not exercised).
Its Node-version gate is satisfied by the real Node 24.22.3 runtime.

## Workloads run

W1 idle resident process (10 s /proc sample) · W2 one-shot process wall
time (min of 5 warm runs) · W3 turn duration + peak RSS during one-shot
(`getrusage(RUSAGE_CHILDREN).ru_maxrss`, clean process).

## Results

| Metric | Agent-Go | OpenClaw | Hermes |
|---|---|---|---|
| **W1 idle RSS** | **11 MiB** (headless, stdin held) | **1128 MiB** (gateway, settled) | blocked |
| **W1 idle CPU** (10 s) | **0 %** | **0 %** | blocked |
| **W2 one-shot wall, warm** (min of 5) | **9 ms** (runs: 14/10/9/9/9) | **9336 ms** (runs ≈ 9.3–10.2 s) | blocked |
| **W3 in-turn duration** | **≈ 0.6 ms** (in-process engine bench, 1972 iters) | **1303 ms** (min `meta.durationMs`; runs 1303–1509) | blocked |
| **W3 peak RSS, one-shot** | **14.0 MiB** (max of 5 runs) | **781.6 MiB** (single run) | blocked |
| Mock round trip (logged) | < 1 ms (same mock) | 24 ms (`[model-fetch] elapsedMs=24`) | — |

Derived (Agent-Go vs OpenClaw, this environment): idle RSS ≈ **103×**
smaller; one-shot wall ≈ **1037×** faster; peak RSS ≈ **56×** smaller;
in-turn ≈ **2170×** faster (0.577 ms vs 1303 ms).

## Reading the numbers (caveats)

1. **Architecture difference is the point.** OpenClaw's one-shot CLI
   boots a full Node runtime + plugin graph + session/trajectory DBs
   every invocation (~4.5 s pre-logging boot, visible in its debug log
   timeline: first log → run end ≈ 4.7 s of which the turn is 1.4 s).
   Its gateway-resident mode amortizes boot; we measured that mode for
   W1 (idle), not for W3 (turn through gateway adds a WS hop we did not
   measure). Agent-Go's design goal is exactly this: modular monolith,
   lazy init, resident cost near the floor.
2. **In-turn comparison** uses OpenClaw's own `meta.durationMs` vs our
   in-process `BenchmarkEngineTurn`. OpenClaw's turn carried a growing
   session (27 messages, 12.8 KB system prompt); our bench session was
   small. The gap (orders of magnitude) is not explained by history.
3. **OpenClaw does far more per turn** by design (plugin hooks,
   trajectory records, failover machinery, decision prefilters). The
   numbers quantify what that costs, not correctness.
4. Telemetry/update checks were disabled for OpenClaw (they target
   hosts outside this sandbox's allowlist; disabling is also standard
   bench hygiene). It did not change wall time measurably.
5. Single host, N=5, min/median reported; raw runs preserved in this
   file. Not a statistical study.

## Hermes Agent: blocked (no numbers, no claims)

- Source: `NousResearch/hermes-agent` main tarball fetched OK.
- **Requires Python 3.13/3.14**: every core dependency in `pyproject.toml`
  is marker-gated `python_version >= '3.14'`; the project states
  "3.11 is an install bridge for pre-PM updaters, never a runtime";
  upstream CI runs 3.13.
- Environment has **Python 3.11.2 only**, and cannot obtain another:
  - apt mirrors unreachable → no `libssl-dev`/`zlib1g-dev`/`libffi-dev`/
    `libsqlite3-dev` to build CPython from source;
  - prebuilt CPython (python-build-standalone, used by `uv` and the
    Hermes installer) is served from GitHub Releases and
    hermesagent.com — both outside the sandbox allowlist.
- Therefore the Hermes row stays **blocked** until the environment
  provides Python ≥ 3.13. Per policy: no invented results.

## Reproduce

```sh
# Agent-Go
./scripts/idle_resources.sh                       # W1/W2
go test ./benchmarks/ -bench .                   # W3 in-process
# OpenClaw (Node 24+, npm registry)
npm i -g openclaw@2026.12.16
openclaw agent --local -m "Say hello" --json      # meta.durationMs = W3
# (gateway W1: openclaw gateway run --allow-unconfigured, sample /proc)
```

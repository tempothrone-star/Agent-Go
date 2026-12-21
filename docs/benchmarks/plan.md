# Benchmarking plan

Goal: quantify resource efficiency and framework overhead, and compare
against **Hermes Agent** (Python, NousResearch) and **OpenClaw**
(TypeScript, MIT) under **mocked LLM responses** — never invented
numbers; every result file records host, date and command.

## Principles

1. **Mocked LLM everywhere** — identical canned SSE responses for every
   system, so network/model variance cannot skew results.
2. **Subtract the baseline** — measure the raw HTTP+SSE round trip
   (`BenchmarkDirectSSECall`) next to the full engine turn
   (`BenchmarkEngineTurn`); the difference is framework overhead.
3. **Reproducible** — scripts pin ports randomly, warm up, report
   min-of-N for startup.
4. **Same workload** — one-shot turn + a 3-round tool loop + a 50-message
   session, defined once here, implemented per system.

## Workloads

| ID | Workload | Measures |
|---|---|---|
| W1 | idle process, stdin held open, 10 s sample | RSS, idle CPU |
| W2 | cold start to first streamed token (min of 3) | startup latency |
| W3 | single text turn vs mock (1000 iterations) | turn latency, overhead |
| W4 | tool loop (3 rounds) vs mock | iteration cost |
| W5 | 50-message session assembly | prompt build cost |
| W6 | module invocation: native vs WASI | sandbox cost |

## Systems

| System | Runtime | How mocked |
|---|---|---|
| Agent-Go | Go 1.27 | in-repo `httptest` SSE mock (benchmarks/) |
| Hermes Agent | Python 3.x + its deps | local mock server, OpenAI-compatible base_url |
| OpenClaw | Node/TS + its deps | local mock server, OpenAI-compatible base_url |

Fairness rules: default configurations, same mock payload, no real API
keys, cold process for W1/W2, in-process warm loop for W3–W5. Where a
system's architecture forces an HTTP hop (microservices), that hop is
part of its measured cost — noted in the results.

## Results (Agent-Go, measured in this repo)

- `results/idle-20261221.md` — W1/W2: **11 MiB RSS, 0 % idle CPU,
  9 ms headless one-shot** (targets: 10–30 MiB, <1 %, <1 s — all met).
- `results/micro-20261221.md` — W3/W5/W6 raw numbers:
  direct SSE ≈ 26 µs, full engine turn ≈ 577 µs (overhead ≈ 551 µs/turn),
  assemble 1000 msgs ≈ 516 µs, native tool ≈ 3.9 µs, WASI tool ≈ 4.8 ms
  (per-call instantiation, no reuse).

## Cross-system results

- `results/comparison-20261221.md` — **OpenClaw 2026.12.16 measured**
  against the shared mock: idle 1128 MiB / 0 % CPU (gateway), one-shot
  wall min 9336 ms, in-turn min 1303 ms, peak RSS 781.6 MiB — vs
  Agent-Go 11 MiB / 0 % / 9 ms / 0.577 ms in-turn / 14.0 MiB peak.
  W4–W6 were not run for OpenClaw (its tool/permission model and lack
  of a wasm sandbox are not equivalent workloads — noted in the file).
- **Hermes Agent: blocked** in this environment (requires Python
  ≥ 3.13; only 3.11 present; prebuilt CPython sources are outside the
  sandbox allowlist and apt mirrors are unreachable). No Hermes numbers
  exist and none are claimed.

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

## Reports

- [Ryzen 5 7520U, Agent-Go 0.2.0](results/ryzen-7520u-20261221.md)
  records idle measurements across local modes, three-system fresh-CLI
  measurements, recovery, SQLite and the two WASI compilers. Its startup
  numbers are process wall times that include a streamed mock turn.
- [Earlier sandbox comparison](results/comparison-20261221.md) documents
  the previous OpenClaw run and Hermes installation constraints for
  that environment. Its workloads and host differ from the Ryzen series.
- [Earlier microbenchmarks](results/micro-20261221.md) and
  [idle results](results/idle-20261221.md) are archived baselines.

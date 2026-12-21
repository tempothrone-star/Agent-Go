# Agent-Go

A production-oriented, open-source, resource-efficient AI agent framework
written in Go, with sandboxed WASI modules (Wazero; TinyGo-compatible
sources). Modular monolith — no internal HTTP, no microservices, std-lib
first.

```
┌─────────────────────────────────────────────────────────────┐
│  UIs: headless (script/CI) · TUI (Bubble Tea) · GUI (Gio)   │
├─────────────────────────────────────────────────────────────┤
│  core.Engine — the single turn execution path                │
│   streaming · cancellation · retries · token accounting      │
├──────────────┬──────────────┬──────────────┬────────────────┤
│ providers    │ modules      │ memory       │ context        │
│ openai/      │ native Go +  │ working /    │ token-budgeted │
│ anthropic/   │ sandboxed    │ short-term / │ assembly +     │
│ gemini/      │ WASI wasm    │ SQLite+FTS5  │ summaries      │
│ openrouter/  │ manifests ·  │ recall       │                │
│ ollama/…     │ permissions  │              │                │
├──────────────┴──────────────┴──────────────┴────────────────┤
│ security: least-privilege gates · prompt-injection-         │
│ resistant approval policy · audit log · emergency stop      │
│ resources: token bucket · bounded queues · backpressure     │
│ storage: SQLite (WAL) sessions · messages · audit · usage   │
└─────────────────────────────────────────────────────────────┘
```

## Status

Phase 1–4 complete (research → core → UIs). See
[ROADMAP.md](ROADMAP.md) and [CHANGELOG.md](CHANGELOG.md).

| Deliverable | State |
|---|---|
| Headless UI (one-shot + interactive + NDJSON) | ✅ implemented, tested |
| TUI (sessions, streaming, permissions, panes) | ✅ implemented, compiles |
| Desktop GUI (Gio, light/dark, permission modal) | ✅ implemented, behind `-tags desktopgui` |
| Provider layer (OpenAI, Anthropic, Gemini, +compatibles) | ✅ implemented, tested |
| Module system (native + WASI sandbox, manifests, integrity) | ✅ implemented, tested + fuzzed |
| Layered memory + FTS5 recall | ✅ implemented, tested |
| Context optimizer (token budget, summaries) | ✅ implemented, tested |
| Security gates + audit + emergency stop | ✅ implemented, tested |
| Idle resource targets (RSS/CPU/startup) | ✅ **measured: 11 MiB / 0% / 8 ms** |
| Benchmarks vs Hermes Agent / OpenClaw | ✅ OpenClaw measured ([results](docs/benchmarks/results/comparison-20261221.md)); Hermes blocked on Python ≥ 3.13 |
| CI, fuzz corpus, race | ✅ workflows + corpus present |

## Quick start

```sh
go build -tags sqlite_fts5 -o agentgo ./cmd/agentgo   # sqlite_fts5: enable FTS5 recall

# one-shot, headless (NDJSON events with --json)
export OPENAI_API_KEY=sk-...
./agentgo headless -p "summarise this repo" --json

# interactive TUI
./agentgo chat

# desktop GUI (Linux needs libxkbcommon + display SDK; see docs/building.md)
go build -tags "desktopgui sqlite_fts5" -o agentgo-gui ./cmd/agentgo && ./agentgo-gui gui
```

No API key? Point any OpenAI-compatible endpoint at it (Ollama, LM
Studio, a mock — see `docs/configuration.md`).

## Layout

```
cmd/agentgo/          CLI entry (chat, headless, gui, modules, …)
internal/app/         composition root
internal/core/        engine: turns, tools, retries, compaction
internal/providers/   unified provider interface + wire formats
internal/modules/     registry, native loaders, wazero WASI host
internal/memory/      working store, LRU, SQLite long-term recall
internal/context/     token estimation, budgeted assembly
internal/security/    policies, gates, approvers, audit, credentials
internal/storage/     SQLite (WAL, FTS5), sessions, usage
internal/events/      bounded pub/sub bus
internal/resources/   monitor (RSS, CPU, tokens, latency)
internal/scheduler/   token bucket, bounded task scheduler
internal/ui/          headless, tui (bubbletea), gui (gio, tag-gated)
modules/native/       math, text, data modules (linked in)
modules/wasm/         wordcount: WASI demo + manifest (scripts/wasm.sh)
benchmarks/           end-to-end overhead harness (mocked LLM)
docs/                 architecture, configuration, security, building, …
scripts/              wasm.sh, idle_resources.sh
.github/workflows/    CI
```

## Documentation

- [docs/architecture.md](docs/architecture.md) — components, data flow, algorithms
- [docs/configuration.md](docs/configuration.md) — config reference
- [docs/security.md](docs/security.md) — threat model, permissions, audit
- [docs/building.md](docs/building.md) — build tags, GUI deps, wasm, cross-builds
- [docs/dependencies.md](docs/dependencies.md) — every dependency and why
- [docs/benchmarks/plan.md](docs/benchmarks/plan.md) — methodology + results
- [docs/phase1-research.md](docs/phase1-research.md) — competitor research, decisions D1–D12

## License

MIT — see [LICENSE](LICENSE).

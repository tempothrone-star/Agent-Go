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

Agent-Go 0.2.0 provides headless, terminal and optional desktop modes.
The core streams responses, persists sessions in SQLite with FTS5, and
runs deterministic utilities through an approval gate. The release CLI
uses a pure-Go SQLite driver. The bundled word-count WASI command was
compiled with TinyGo and runs in Wazero.

See [target-hardware measurements](docs/benchmarks/results/ryzen-7520u-20261221.md),
[architecture and limits](docs/architecture.md), and the [roadmap](ROADMAP.md).

## Quick start

```sh
CGO_ENABLED=0 go build -trimpath -o agentgo ./cmd/agentgo

# With OPENAI_API_KEY set in your environment
./agentgo headless -p "Give me a three-item project checklist" --json
./agentgo chat

# Optional Linux desktop build, after installing the display SDK
go build -tags desktopgui -o agentgo-desktop ./cmd/agentgo
./agentgo-desktop gui
```

For a local model server, copy [the example configuration](docs/config.example.json)
to `~/.agentgo/config.json` and enter the model ID already installed on that
server. See [building and installing](docs/building.md) for executables,
dependency requirements, and module installation.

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

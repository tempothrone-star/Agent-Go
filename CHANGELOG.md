# Changelog

All notable changes to this project are documented here. Format loosely
follows [Keep a Changelog](https://keepachangelog.com/); versions are
pre-1.0 until the release checklist in ROADMAP.md completes.

## [0.2.0] — 2026-12-21

- Defaulted to pure-Go SQLite with FTS5 and added an FTS backfill for existing
  stores. The C SQLite driver remains selectable at build time.
- Added checksummed cross-platform builds, a runnable configuration example
  and a process benchmark for local modes and reference CLIs.
- Bounded concurrent turns and provider streams, serialized turns per
  session, capped scheduler admission, and kept model selections across resumed turns. Headless output
  preserves streaming events and automatically continues its session.
- Added validated memory import, episode expiry on startup and
  owner-provenance recall. Summaries carry lineage and use the turn's
  provider, timeout and rate limit.
- Enforced module manifests, digest-pinned enablement and schema validation.
  Rebuilt the WASI demo with fresh instances with TinyGo and bounded the cache of
  compiled modules.
- Fixed session history, module switches and event-driven rendering in the
  terminal and desktop interfaces.

## [0.1.0]

### Added

- **Phase 1 — research**: competitor analysis (Hermes Agent, OpenClaw)
  and decisions D1–D12 (`docs/phase1-research.md`).
- **Core engine** (`internal/core`): single turn execution path with
  streaming, per-session cancellation, retries (exponential backoff +
  jitter, Retry-After), token accounting, tool loop, opportunistic
  compaction.
- **Providers** (`internal/providers`): unified interface; OpenAI,
  Anthropic, Gemini wire formats; OpenRouter/Ollama/LM Studio via the
  OpenAI-compatible path; SSE parsing with usage and streamed tool calls.
- **Storage** (`internal/storage`): SQLite WAL store for sessions,
  messages (immutable originals + summaries), usage, audit, memory with
  FTS5 (LIKE fallback).
- **Memory** (`internal/memory`): working cache (LRU by bytes),
  short-term, long-term recall with provenance filtering; `agent_remember`
  builtin tool with approval-required policy.
- **Context** (`internal/context`): ≈4-bytes/token estimation,
  newest-first budgeted assembly, summary markers.
- **Modules** (`internal/modules`): versioned manifests, native Go
  modules (math/text/data, default-on), WASI wasm sandbox via wazero
  (memory/wall/output caps, SHA-256 integrity, default-off),
  single permissioned `Execute` choke point.
- **Security** (`internal/security`): policy precedence
  deny > auto-allow > prompt/deny/allow, approvers (interactive,
  deny-all, allow-all), audit log, credential store (keyring + file),
  injection-resistant system prompt.
- **UIs**: headless (one-shot/interactive/NDJSON), TUI (Bubble Tea:
  sessions, streaming, permissions, modules, memory, audit, settings),
  desktop GUI (Gio, light/dark, permission modal) behind `-tags
  desktopgui`.
- **Resources** (`internal/resources`, `internal/scheduler`): RSS/CPU/
  token/latency monitor with active/idle cadence; token bucket; bounded
  task scheduler; bounded event bus with drop counters.
- **CLI** (`cmd/agentgo`): chat, headless, gui, modules, memory,
  sessions, credentials, doctor, version.
- **Tests**: unit + integration across all core packages; fuzz targets
  (config load, SSE reader, manifest parse); race-tested packages;
  end-to-end engine tests against mocked LLM (stream, tool loop,
  deny/allow, retry, cancellation, session continuity).
- **Benchmarks**: micro suite + end-to-end overhead harness; idle
  resource script — measured 11 MiB RSS / 0 % idle CPU / 9 ms startup.
- **WASI demo module** `wordcount` + `scripts/wasm.sh` (TinyGo-first,
  Go wasip1 fallback) with manifest integrity.
- **Docs**: README, architecture, configuration, security, building,
  dependencies, benchmark plan, changelog, roadmap, MIT license.
- **CI**: fmt/vet/test/race/fuzz-seed/wasm/idle-workflow.

- **Phase 5 (partial) — cross-system benchmarking**: OpenClaw
  2026.12.16 installed from npm on Node 24.22.3 (node-linux-x64 npm
  package) and measured against the shared mock; results committed in
  `docs/benchmarks/results/comparison-20261221.md` (idle RSS 1128 MiB,
  one-shot wall min 9336 ms, in-turn min 1303 ms, peak RSS 781.6 MiB).
  Hermes Agent attempted and blocked on Python ≥ 3.13 availability —
  documented, no numbers invented.

### Known limitations

- Cross-system benchmark numbers (Hermes, OpenClaw) pending Phase 5 runs.
- Token counting is heuristic, not provider BPE.
- WASI demo built with Go wasip1 (TinyGo unavailable in the build
  sandbox); sources are TinyGo-compatible.
- Linux GUI build requires system SDKs (documented); default builds do
  not.

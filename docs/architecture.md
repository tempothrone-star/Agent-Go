# Architecture

Modular monolith (D1): one process, explicit package boundaries, no
internal HTTP. The engine is the only stateful path; UIs are
presentation adapters.

## Components

```
UI (headless | tui | gui)
  │  publishes input, subscribes to events
  ▼
core.Engine ─── events.Bus (bounded, drop-on-full, backpressure)
  │  RunTurn: per-session cancel, max iterations, tool loop
  ├─► context.Assembler   token-budgeted prompt (system+recall+summary+tail)
  ├─► providers.Registry  Stream() → Delta stream (text|tool_call|usage)
  ├─► modules.Registry    Execute() — the single permissioned choke point
  ├─► memory.Manager      working/short-term/long-term (SQLite+FTS5)
  ├─► security.Gate       policy → approver → audit (fail-closed)
  ├─► scheduler.Bucket    token-bucket rate limit before every attempt
  └─► storage.Store       sessions, messages, usage, audit (WAL)
resources.Monitor samples RSS/CPU/tokens/latency (active/idle cadence)
```

### Turn lifecycle

1. **Input** → `TurnRequest{SessionID?, Input, Provider?, Model?}`.
2. **Assembly** — `Assembler.Assemble` builds a bounded prompt:
   system block, memory recall (provenance-filtered), optional summary
   marker, then history newest-first until the token budget fills.
   Estimation is the documented ≈4-bytes/token heuristic (provider-agnostic).
3. **Stream** — provider `Stream(ctx, req)` returns an iterator of
   `Delta{text|tool_call|usage}`. SSE parsing tolerates keep-alives,
   comments and garbage lines; `stream_options.include_usage` is sent
   where supported.
4. **Retries** — `openStreamWithRetry`: token-bucket `Wait` → attempt →
   on temporary failure (429/5xx/network) exponential backoff
   250 ms → 8 s with ±20 % jitter, honoring `Retry-After`.
5. **Tool loop** — tool calls accumulate per iteration; each executes
   through `modules.Registry.Execute` **only after** `security.Gate.Check`
   (deny > auto-allow > prompt/deny/allow). Results append as `tool`
   messages; loop until text finish or `limits.max_iterations`.
6. **Persist** — assistant text + usage in one transaction; originals
   immutable; summaries are separate `summary` rows (§8 of the spec).
7. **Events** — `turn.started`, `text.delta`, `permission.request`,
   `turn.finished`/`turn.failed` on the bus; subscribers have bounded
   queues and count drops (a slow UI can never block the engine).

Cancellation: `ctx` is per-turn (SIGINT cancels); a cancelled stream may
surface as `context.Canceled` **or** `io.EOF` (server closes first) — the
engine checks `ctx.Err()` before treating EOF as a normal end.

## Algorithms (documented, as required)

| Where | Algorithm | Notes |
|---|---|---|
| `memory/lru.go` | LRU by byte capacity | O(1) map + recency list; evict-oldest; oversized values rejected |
| `scheduler/scheduler.go` | binary-heap task queue + semaphore | bounded concurrency, panic-contained tasks |
| `scheduler/scheduler.go` | token bucket | burst = 30 s of rate; refill on demand; ctx-cancellable wait |
| `events/bus.go` | ring-buffer history + per-subscriber queues | drop-oldest with drop counters (never blocks publishers) |
| `core/engine.go` | exponential backoff + jitter | 250 ms base, 8 s cap, Retry-After honored |
| `context/manager.go` | newest-first page fill under budget | O(budget), never scans whole sessions |
| `storage/db.go` | WAL + busy_timeout, single writer conn | bounded memory, crash-safe |
| `modules/wasm.go` | tiered wazero runtimes per memory limit | compile cache per tier; instance-per-call by default |

## Module system

- **Native** (linked in): `modules/native/{math,text,data}` — enabled by
  default, deterministic functions, JSON-schema I/O.
- **WASM** (sandboxed): directory with `manifest.json` + `module.wasm`.
  ABI `wasi`: JSON args on stdin → JSON result on stdout. Host grants
  **no** fs/net/exec; memory via wazero `MemoryLimitPages`; wall clock via
  context deadline; output via capped writer; integrity via SHA-256 in
  the manifest (tampered artifact ⇒ module marked broken, fail-closed).
- Default **disabled** on discovery (least privilege); `modules enable`
  persists the choice.
- Model-facing tool names: `ToolNameFor(moduleID, fn)` → sanitized,
  ≤64 chars.

## UIs

- **headless**: one-shot `-p` or stdin loop; plain text or NDJSON
  (`--json`) event stream for scripting; `headless` defaults the approver
  to deny-all.
- **TUI** (Bubble Tea): editor, streaming pane, session list, module
  toggles, memory, audit, settings; permission prompts routed through
  `Gate.OnAsk` → async reply.
- **GUI** (Gio): same panes as the TUI, light/dark theme, permission
  modal, slash commands. Behind build tag `desktopgui` (Linux needs
  system libs; Windows/js-wasm build clean — see docs/building.md).

## Known limitations (honest list)

- Token estimation is a heuristic (≈4 bytes/token), not a real BPE.
- Auto-compaction summaries fire opportunistically; no background
  scheduler task yet (Phase 5).
- WASM modules receive args only (no function name) — one exported
  function per manifest today.
- Benchmarking against Hermes Agent and OpenClaw needs their runtimes
  (Python/Node); plan + methodology ready, results pending (docs/benchmarks).
- Go's `wasip1` binaries are used for the demo wasm module (TinyGo not
  available in this environment); sources are TinyGo-compatible.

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
6. **Persist** — completed assistant text and tool batches are appended
   transactionally. Usage has its own accounting records. Summaries are
   separately marked rows with a source message reference.
7. **Events** — `turn.started`, `text.delta`, `permission.request`,
   `turn.finished`/`turn.failed` on the bus. Dashboard subscriptions have
   bounded queues. Headless uses a synchronous per-turn sink so stdout
   backpressure preserves streamed events.

Cancellation: `ctx` is per-turn (SIGINT cancels); a cancelled stream may
surface as `context.Canceled` **or** `io.EOF` (server closes first) — the
engine checks `ctx.Err()` before treating EOF as a normal end.

## Algorithms (documented, as required)

| Where | Algorithm | Notes |
|---|---|---|
| `memory/lru.go` | LRU by byte capacity | O(1) map + recency list; evict-oldest; oversized values rejected |
| `scheduler/scheduler.go` | binary-heap task queue + semaphore | bounded admission and worker concurrency, panic-contained tasks |
| `scheduler/scheduler.go` | token bucket | burst = 30 s of rate; refill on demand; ctx-cancellable wait |
| `events/bus.go` | ring-buffer history + per-subscriber queues | drop-oldest with drop counters (never blocks publishers) |
| `core/engine.go` | exponential backoff + jitter | 250 ms base, 8 s cap, Retry-After honored |
| `context/manager.go` | newest-first page fill under budget | O(budget), never scans whole sessions |
| `storage/db.go` | WAL + busy_timeout, single writer conn | bounded memory, crash-safe |
| `modules/wasm.go` | cache by artifact digest and memory limit | up to four compiled modules; one-minute idle timeout; fresh instance per call |

## Module system

- **Native** (linked in): `modules/native/{math,text,data}` — enabled by
  default, deterministic functions, JSON-schema I/O.
- **WASM** (sandboxed): directory with `manifest.json` + `module.wasm`.
  ABI `wasi`: JSON args on stdin → JSON result on stdout. Host grants
  no filesystem mounts, network, environment or shell. Wazero enforces
  linear-memory pages and context deadlines. The host caps and validates
  output bytes.
- WASM modules start disabled. Enablement is tied to the module ID, version
  and artifact digest. Artifacts load only on enablement or first use and
  the bytes passed to the compiler are digest-verified.
- Each function declares an object input schema and may declare a
  `result_schema`. The validated subset covers `type`, `properties`,
  `required`, `items`, string `enum`, `additionalProperties`, and
  `description`. The host rejects unsupported schema keywords.
- Model-facing tool names: `ToolNameFor(moduleID, fn)` → sanitized,
  ≤64 chars.

## UIs

- **headless**: one-shot `-p` or stdin loop; plain text or NDJSON
  (`--json`) events for scripting. Interactive mode continues the current
  session and the headless approver denies prompts by default.
- **TUI** uses Bubble Tea. It renders conversation history, streamed
  responses, resources, module controls, memory and audit records.
- **GUI** uses Gio and the `desktopgui` build tag. It includes a chat
  workspace, history, model settings, module switches, resources, audit
  and permission prompts.

## Current limits

- Context budgeting estimates tokens from bytes. A provider's tokenizer
  and framing can yield different totals. Oversized active turns return an
  error. Older complete turns fall outside the prompt budget and remain in
  SQLite.
- Opportunistic summarization can add up to five seconds within the
  existing turn deadline. It uses bounded recent history and stores a
  separate record. Hierarchical summarization and background compaction
  are open.
- Automatic memory recall injects user-authored entries. Model-written
  and imported entries remain available for inspection. Semantic retrieval
  is reserved in configuration.
- Provider tests use mocked endpoints. Gemini's newer reasoning-specific
  metadata and live provider/model interoperability need additional
  verification.
- Each WASI command defines one entry function. Compile caching has a
  fixed capacity. WASI linear memory is limited per invocation, and the
  resource dashboard does not currently measure live guest pages.
- Process RSS, PSS and CPU sampling use Linux procfs. Go heap and
  goroutine counts are portable. The working-memory cache is available to
  internal callers and remains small in workloads that do not populate it.
- The desktop build exceeded the 100 MiB idle RSS target in the Linux
  software-display test. See the benchmark report for PSS and methodology.

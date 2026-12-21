# Phase 1 — Research Report

Status: complete. Date: 2026-12-21.
Scope: study of `NousResearch/hermes-agent` and `openclaw/openclaw`, dependency
analysis, bottleneck hypotheses, proposed architecture for Agent-Go, and the
benchmarking methodology used by later phases.

Throughout this document:

- **[FACT]** — observed directly in the referenced project's public source,
  README, or official documentation (fetched from GitHub during this phase).
- **[HYPOTHESIS]** — an inference that has not yet been measured. Measurements and remaining questions are tracked in
  `docs/benchmarks/`.

---

## Primary sources

The Hermes implementation paths and runtime requirements were checked in
[the source repository](https://github.com/NousResearch/hermes-agent)
and [its dependency manifest](https://github.com/NousResearch/hermes-agent/blob/main/pyproject.toml).
OpenClaw describes its process and plugin ownership in
[Gateway architecture](https://docs.openclaw.ai/concepts/architecture),
its state flow in [Agent loop](https://docs.openclaw.ai/concepts/agent-loop),
and its retrieval tiers in [Memory architecture](https://docs.openclaw.ai/concepts/memory-architecture).

## 1. Reference project summaries

### 1.1 Hermes Agent (Nous Research)

- **[FACT]** Written in Python (repository language: Python). The installer
  delegates Python 3.14, Node.js, npm, pnpm, ripgrep and FFmpeg to a package
  manager it calls "PM". No runtime-free installation exists.
- **[FACT]** One `AIAgent` core (`run_agent.py`, loop in
  `agent/conversation_loop.py`) is shared by CLI, messaging gateway, ACP
  (IDE) adapter, batch runner and API server. Platform differences live in
  the entry point, not the agent ("platform-agnostic core" design principle).
- **[FACT]** Session persistence: SQLite with FTS5 full-text search,
  session lineage (parent/child across context compressions), per-platform
  isolation, atomic writes with contention handling.
- **[FACT]** Prompt assembly uses ordered tiers: stable → context →
  volatile, with Anthropic prompt-cache breakpoints; a context compressor
  summarizes middle turns when thresholds are exceeded; original
  conversations remain in the session store alongside summaries.
- **[FACT]** Provider layer: a shared resolver maps `(provider, model)` to
  `(api_mode, api_key, base_url)`; 18+ providers, 5 API modes
  (chat_completions, codex_responses, anthropic_messages, bedrock_converse,
  codex_app_server).
- **[FACT]** Tools: a central registry with 70+ tools across ~28 toolsets;
  tools self-register at import time. An `approval/` package gates dangerous
  commands. Terminal execution supports 7 backends (local, Docker, SSH,
  Modal, Daytona, Vercel Sandbox, plus plugins).
- **[FACT]** Plugins: three discovery sources (user dir, project dir, pip
  entry points); specialized single-select plugin types for memory providers
  and context engines. Skills (procedural memory) follow the agentskills.io
  standard and self-improve during use.
- **[FACT]** Design principles published in the architecture doc: prompt
  stability, observable execution, interruptibility, platform-agnostic core,
  loose coupling (registry + `check_fn` gating), agent isolation (each agent
  gets its own `HERMES_HOME`).
- **[FACT]** Cron scheduler runs first-class agent tasks (not shell tasks)
  with JSON job storage and platform delivery.

**Implications for Agent-Go.** Hermes validates: a single core serving many
front-ends; SQLite+FTS5 as the only storage engine; tiered prompt assembly
with cache-friendly stability; approval gating as a separate package;
registry-pattern optional subsystems. Its Python+Node runtime stack, import
time tool registration (work done at startup whether or not used) and
70+ always-registered tools are exactly the resource model Agent-Go must
avoid.

### 1.2 OpenClaw

- **[FACT]** Written in TypeScript; pnpm workspace monorepo; Node.js
  24.16+ required (24.24+/26.15.1+ strongly recommended for security).
- **[FACT]** A single long-lived **Gateway** daemon owns all messaging
  surfaces; control-plane clients (desktop app, CLI, web UI, device nodes)
  connect over WebSocket (default `127.0.0.1:18789`). Inbound frames are
  validated against JSON Schema; side-effecting methods require idempotency
  keys; device pairing uses challenge nonces and signed handshakes.
- **[FACT]** Stated security architecture: "trusted gateway, untrusted
  execution, policy enforced by code". Inbound messages are untrusted input;
  DM-capable channels pair unknown senders by default.
- **[FACT]** Memory Core (default memory plugin): plain files plus **one
  SQLite index**, organized in tiers (instructions / curated core /
  episodic / prospective) with different trust levels and write rules.
- **[FACT]** Every memory entry carries provenance metadata in SQLite
  columns the model cannot write through prose: origin class is a closed set
  (`owner`, `agent`, `untrusted`, `system`); conservative classification —
  undeterminable provenance is never defaulted to `owner`.
- **[FACT]** Recall is split into two lanes: lane 1 is rule-based,
  zero-model-call, always on; lane 2 escalates to a real sub-agent and is
  reserved for turns that need it. "Failures never block replies" — every
  memory step in the reply path has a timeout, a fallback, or both.
- **[FACT]** Fixed checks, model judgment inside them: scoring, thresholds,
  eligibility and lifecycle are fixed code rules; the LLM is used only
  where language judgment is needed, inside bounds fixed code enforces.
- **[FACT]** Scheduling: one `GatewayScheduler` per host drives maintenance
  and cron wakeups with wall-time + elapsed-time clock correction, coalesced
  ticks, admission-closing shutdown budgets, and no persisted duplicate
  scheduler state (owners reconstruct schedules from stored deadlines).
- **[FACT]** Model providers, tools, skills and plugins are all swappable
  plugins (ClawHub registry). State, memory and credentials stay on the
  user's hardware.
- **[FACT]** Tool execution runs on the host for the main session *unless
  sandboxing is configured* — the docs explicitly tell operators to read the
  sandboxing guide before exposure.

**Implications for Agent-Go.** OpenClaw validates: provenance columns that
the model cannot forge; tiered memory with a cheap always-on recall lane;
fail-open memory (never eat a turn); one scheduler reconstructing from
deadlines rather than persisting timer state; code-enforced policy. Its
WebSocket gateway daemon, JSON-Schema-over-wire control plane and Node
runtime are heavier than a modular monolith needs — Agent-Go communicates
via direct function calls instead.

---

## 2. Dependency and resource comparison

| Dimension | Hermes Agent | OpenClaw | Agent-Go (target) |
|---|---|---|---|
| Language | Python 3.14 | TypeScript / Node 24+ | Go 1.27 (+ TinyGo for WASM) |
| Mandatory runtimes | Python, Node, npm, ripgrep, FFmpeg | Node.js | **none** (static binary) |
| IPC model | library calls in one Python process | WebSocket gateway daemon + JSON Schema frames | direct Go calls, event bus |
| Storage | SQLite + FTS5 | 1 SQLite index + plain files | SQLite + FTS5 (WAL) |
| Plugin registration | at import time (startup cost) | workspace packages | on demand, lazy |
| Sandboxing | approval gate; terminal backends (Docker/SSH/…) | opt-in sandboxing | WASM sandbox (wazero) + capability grants |
| UI | Python TUI + desktop app | Web control UI + TUI + native apps | Bubble Tea TUI + Gio desktop + headless |

**[FACT]** Both reference projects require a large language runtime before
they can start. **[HYPOTHESIS]** This dominates their idle RSS and startup
latency relative to a compiled Go binary; measured in Phase 5
(`docs/benchmarks/`).

---

## 3. Potential resource bottlenecks (in the reference designs)

1. **Startup work done eagerly.** Hermes registers 70+ tools by importing
   every tool module at startup; OpenClaw boots a gateway daemon plus
   workspace packages even for single CLI invocations. **[HYPOTHESIS]**
   Lazy, demand-driven registration is strictly better for idle cost.
2. **Runtime floor.** CPython + site-packages and Node + node_modules both
   carry tens of MB of baseline RSS before any agent logic runs.
   **[HYPOTHESIS]** A Go modular monolith should hit 10–30 MB headless idle.
3. **GC/allocation churn in the hot path.** Python object graphs and
   JSON-heavy TS message flows allocate continuously. **[HYPOTHESIS]**
   bounded buffers + reuse (measured via `testing.AllocsPerRun`) keep the
   Go version near allocation-free in steady state.
4. **Context growth.** Both projects compress/summarize mid-conversation.
   **[FACT]** Hermes keeps originals in SQLite and stores summaries
   separately with session lineage. Agent-Go adopts the same invariant.
5. **Unbounded tool/plugin surfaces.** More always-loaded code = more
   resident pages. **[HYPOTHESIS]** unloadable WASM modules with byte
   budgets keep the marginal cost of an installed-but-unused module ≈ 0.

---

## 4. Proposed architectural decisions (Agent-Go)

| # | Decision | Rationale | Origin |
|---|---|---|---|
| D1 | Modular monolith, single process, direct calls + Go interfaces | both references show IPC (gateway/WS) buys nothing for a single-user local agent; removes serialization overhead | §1.2, objective |
| D2 | SQLite (WAL, FTS5) as the only persistent store | proven by both projects; zero-admin, single file, inspectable | FACT from both |
| D3 | Layered memory: working (bounded) / short-term (session) / long-term (SQLite) with provenance columns and conservative trust defaults | OpenClaw provenance model; prevents prompt-injection poisoning | FACT §1.2 |
| D4 | Cheap always-on rule-based recall lane; optional semantic (embedding) lane behind a flag | OpenClaw two-lane recall; embeddings must not be mandatory | FACT §1.2 |
| D5 | Context manager: token budget, incremental assembly, dedup, summaries stored beside originals | Hermes tiered prompt assembly + compressor invariants | FACT §1.1 |
| D6 | Unified provider interface; wire formats isolated per provider; lazy connection init | Hermes provider resolver pattern (18+ providers, shared resolution) | FACT §1.1 |
| D7 | Modules: native Go + TinyGo/WASM (wazero, no host FS/net by default), versioned manifests, capability grants, integrity hashes, budgets | both projects' plugin systems, minus import-time registration | FACT + objective |
| D8 | Permissions enforced in application code; model output can never widen grants; approval gate for sensitive ops | OpenClaw "policy enforced by code"; Hermes approval package | FACT both |
| D9 | Event-driven core with bounded queues and ring buffers; UIs are presentation-only clients | objective; Hermes "platform-agnostic core" | FACT §1.1 |
| D10 | Min-heap scheduler reconstructing deadlines at startup, no persisted timer state | OpenClaw GatewayScheduler invariant | FACT §1.2 |
| D11 | Adaptive resource sampler (default 2 s, configurable), metrics in ring buffers | objective §12; monitoring must stay cheap | objective |
| D12 | Selective TinyGo: only deterministic leaf utilities compiled to WASM; benchmark vs pure Go before adopting | objective §2; TinyGo is not automatically smaller/faster | objective |

**Non-goals:** no mandatory Python/Node/Electron; no internal HTTP
microservices; no auto-loading of local models; no unreviewed model output
reaching shells, filesystem writes, or permission changes.

---

## 5. Benchmarking methodology (used from Phase 2 onward)

Hardware context: measurements in this repository are produced in a shared
CI-like sandbox (x86-64, 2 vCPU, ~4 GB RAM, Linux). Reported numbers state
the environment. The design target hardware is Ryzen 5 7520U / 8 GB / NVMe
— numbers from the sandbox are treated as *relative* comparisons, not as
claims about that hardware.

Rules:

1. **No invented results.** Every number in `docs/benchmarks/` comes from a
   committed script in `scripts/` or a committed Go benchmark in
   `benchmarks/` / `*_test.go`.
2. **Mocked LLM I/O** isolates framework overhead: an `httptest` server
   emits SSE chunks at fixed cadence; we measure processing latency, not
   provider latency.
3. **Measurements:** startup latency (exec → ready), idle/peak RSS and PSS
   (via `/proc/<pid>/smaps_rollup`), CPU (via `/proc/<pid>/stat`),
   `testing.B` benchmarks with `-benchmem`, allocation counts
   (`testing.AllocsPerRun`), pprof CPU/heap profiles, SQLite ops/sec,
   module init overhead, post-workload memory recovery, binary size.
4. **Comparisons** against reference projects run identical mocked
   workloads where the reference can run in the sandbox; if a reference
   cannot run (missing runtime), the report says so instead of estimating.
5. Every benchmark report documents: workload, commands, environment,
   raw output location.

---

## 6. Phase 1 conclusion

The architecture in `docs/architecture.md` follows from D1–D12. Phase 2
implements the minimal core (provider interface, session storage, streaming
conversations, resource monitoring) against this report.

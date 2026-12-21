# Roadmap

## Phase 1 — Research ✅
Competitor analysis, decisions D1–D12, benchmarking methodology
(`docs/phase1-research.md`).

## Phase 2 — Core ✅
Engine, providers, storage, memory, context, modules, security,
resources, scheduler, composition root.

## Phase 3 — Interfaces ✅
Headless, TUI, Gio GUI (build-tagged), CLI surface, WASI demo module.

## Phase 4 — Hardening ✅ (initial)
Tests (unit/integration/fuzz), race, gofmt/vet, idle-resource
measurements meeting all targets, benchmark harness, docs set, CI.

## Phase 5 — Benchmarking & comparison (next)
1. Provision Python (Hermes) and Node (OpenClaw) runtimes.
2. Implement W1–W6 against the shared mock for both systems.
3. Commit `docs/benchmarks/results/comparison-<date>.md` with raw
   output — no numbers without a committed run.
4. Profile Agent-Go hot paths from those runs (candidate: assembly
   allocations, wasm instantiation warm pool).

## Phase 6 — Release
- [ ] TinyGo-built wasm demo (smaller artifact) when toolchain available
- [ ] Auto-compaction as a scheduled task (currently opportunistic)
- [ ] Semantic memory option behind `memory.semantic_enabled` (embeddings
      provider hook already reserved)
- [ ] Signed releases (goreleaser), versioned module marketplace format
- [ ] Security review checklist + CONTRIBUTING/CODE_OF_CONDUCT
- [ ] Benchmark dashboard generator (renders results/*.md → HTML)

## Continuous
- Every phase ends with: green `go test ./...`, `go vet`, `gofmt`,
  updated CHANGELOG, measured (never invented) benchmark results.

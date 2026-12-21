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

## Phase 5 — Benchmarking & comparison (in progress)
- [x] OpenClaw 2026.12.16: W1/W2/W3 measured against the shared mock
      (`docs/benchmarks/results/comparison-20261221.md`).
- [ ] Hermes Agent: blocked on Python ≥ 3.13 in this environment
      (install attempt + exact blockers recorded in the results file).
- [ ] W4–W6 for OpenClaw where workloads are equivalent (tool-loop
      harness through its approval model; skip non-equivalents).
- [ ] Profile Agent-Go hot paths from comparison runs (candidates:
      assembly allocations, wasm instantiation warm pool).
- [ ] Re-run comparison on a host with Python 3.13+ and publish the
      three-way table.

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

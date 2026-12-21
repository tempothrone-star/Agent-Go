# Roadmap

1. **Research.** Compare the reference architectures and run the same mock
   against their CLI entry points. See [research](docs/phase1-research.md)
   and [benchmark methodology](docs/benchmarks/plan.md).
2. **Core.** Shared streaming, cancellation, provider selection, session
   persistence, accounting and rate limits power all operating modes.
3. **Memory and modules.** Indexed SQLite recall, transactional import,
   episode retention, native utilities and a TinyGo WASI command are
   supported. Optional embeddings and a larger utility catalog are open.
4. **Interfaces.** Headless and Bubble Tea use the standard CLI. Gio builds
   separately. OS-native end-to-end desktop tests and Windows/macOS resource
   measurements are open.
5. **Optimization.** The target Ryzen Linux run measures fresh processes,
   idle modes, SQLite operations and cold/warm WASI. Longer-session
   compaction quality, approval/tool-loop parity across reference projects,
   and sustained-load memory recovery need follow-up measurements.
6. **Release.** Checksummed CLI binaries are built for Linux, Windows and
   macOS in two architectures. Linux and Windows desktop packages are
   available in this build. Signed releases, desktop installers and native
   macOS desktop verification are open.

See the [current limitations](docs/architecture.md#current-limits) and
[security model](docs/security.md) before deploying a shared or unattended
installation.

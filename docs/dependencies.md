# Dependencies and attribution

Agent-Go is available under the [MIT license](../LICENSE). Go modules retain
their upstream licenses. The exact module graph and checksums are in
[`go.mod`](../go.mod) and [`go.sum`](../go.sum).

| Direct dependency | Purpose | Upstream license |
|---|---|---|
| [modernc.org/sqlite](https://gitlab.com/cznic/sqlite) | CGO-free SQLite with WAL and FTS5 for portable binaries | BSD-3-Clause, with public-domain SQLite |
| [go-sqlite3](https://github.com/mattn/go-sqlite3) | Optional C SQLite driver for native builds and comparison | MIT, with public-domain SQLite |
| [Wazero](https://github.com/tetratelabs/wazero) | In-process WASI execution with memory and cancellation controls | Apache-2.0 |
| [Bubble Tea](https://github.com/charmbracelet/bubbletea), [Bubbles](https://github.com/charmbracelet/bubbles), [Lip Gloss](https://github.com/charmbracelet/lipgloss) | Terminal event loop, input and viewport widgets, and styles | MIT |
| [Gio](https://gioui.org) | Build-tagged native desktop UI | MIT or Unlicense |
| [go-keyring](https://github.com/zalando/go-keyring) | Secret Service, Keychain, and Credential Manager integration | MIT |

The SQLite drivers are build alternatives and only one links into each
binary. Gio and its font shaping dependencies link into desktop builds.
The SQLite and WASI compiler measurements are recorded in
[the benchmark reports](benchmarks/plan.md).

Run `./scripts/notices.sh` after building to copy applicable upstream
notices and record the versioned modules in `dist/licenses/`. To inspect
one binary, run `go version -m <binary>`.

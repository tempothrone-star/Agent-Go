# Dependencies

Policy (D2): stdlib-first; every dependency must serve a measurable
purpose. Direct requirements of this module:

| Module | Version | Purpose | Alternative considered |
|---|---|---|---|
| `github.com/mattn/go-sqlite3` | v1.14.55 | SQLite with **FTS5** (WAL, long-term memory) | `modernc.org/sqlite` (pure Go): larger binary, no FTS5 advantage here; cgo cost accepted for a battle-tested driver |
| `github.com/tetratelabs/wazero` | v1.12.0 | WASI runtime for sandboxed modules — **zero CGO**, in-process | Wasmer/wasmtime (CGO, heavier); wazero is the only zero-dep option |
| `github.com/charmbracelet/bubbletea` | v1.3.11 | TUI framework (ANSI, alt-screen, input) | hand-rolled termios loop: reinventing input/resize handling |
| `github.com/charmbracelet/bubbles` | v1.0.1 | TUI widgets (viewport, textarea) used by the chat pane | — |
| `github.com/charmbracelet/lipgloss` | v1.1.1 | TUI styling (colors, borders) | — |
| `gioui.org` (mirror `github.com/gioui/gio`) | v0.10.3 | Desktop GUI: retained-mode, GPU-accelerated, pure Go | GTK bindings (CGO, system deps), Fyne (larger runtime) |
| `github.com/go-keyring/go-keyring` | v0.2.9 | OS keychain for provider credentials | plain files only — weaker secret storage |
| `gopkg.in/yaml.v3` (mirror `github.com/go-yaml/yaml`) | v3.0.1 | YAML read (some tool ecosystems emit YAML manifests) | JSON only — acceptable fallback, kept minimal |

Transitive highlights (pulled by the above, not chosen directly):
`golang.org/x/{sys,net,text,exp,image}`, `go-text/typesetting` (Gio
shaping), `godbus/dbus` (Gio/Wayland input), `gioui.org/shader`,
`gioui.org/cpu` (metadata only — see below).

## Mirror replaces (build sandbox)

Vanity hosts (`gioui.org`, `eliasnaur.com`, `golang.org/x/…`,
`gopkg.in`) were unreachable from the build environment, so `go.mod`
pins mirrors:

- `gioui.org => github.com/gioui/gio`
- `gioui.org/shader => github.com/NuclearKev/gio-shader` (declares the
  right module path; upstream `inkeliz` mirror has no tags)
- `eliasnaur.com/font => ./third_party/eliasnaur-font-stub` — **only
  Gio's test files import this module**; the stub satisfies the module
  graph without vendoring fonts
- `gioui.org/cpu => ./third_party/gioui-cpu-stub` — only Gio's *shader
  piet* package imports it (not on Gio's build path); metadata only
- `golang.org/x/…` and `golang.org/x/exp/shiny` → `github.com/golang/…`
  mirrors (same content)

On a normal network these replaces can be dropped; they do not change
the code that is built.

## Deliberately NOT used

- No web framework (no internal HTTP at all).
- No ORM (hand-written SQL, small surface).
- No DI framework (explicit `core.Deps` struct).
- No logging framework (stdlib `log` + structured events).
- No Prometheus client (resource monitor samples `/proc` directly).

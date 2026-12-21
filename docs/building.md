# Building

## Requirements

- Go ≥ 1.22 (developed with 1.27.5). No CGO for the default build.
- Optional: TinyGo (for smaller wasm modules), a Linux desktop SDK
  (for the GUI on Linux).

## Build matrix

| Target | Command | Notes |
|---|---|---|
| Default CLI (headless+TUI, no GUI) | `go build -tags sqlite_fts5 -o agentgo ./cmd/agentgo` | zero system deps; `sqlite_fts5` enables FTS5 recall (else LIKE fallback) |
| Desktop GUI | `go build -tags "desktopgui sqlite_fts5" -o agentgo ./cmd/agentgo` | see below |
| Windows (with GUI) | `GOOS=windows GOARCH=amd64 go build -tags "desktopgui sqlite_fts5" ./...` | Gio is pure-Go on Windows |
| js/wasm typecheck (GUI) | `GOOS=js GOARCH=wasm go build -tags desktopgui ./internal/ui/gui` | portable code compiles clean |
| WASI modules | `./scripts/wasm.sh` | TinyGo if present, else Go `wasip1` |

Without the tag, `agentgo gui` prints a rebuild hint (the stub keeps
default builds and CI free of desktop system libraries).

### Linux GUI system dependencies

Gio needs, at build time: `pkg-config`, `libxkbcommon-dev`, Wayland or
X11 client headers, Vulkan headers (or the Mesa GL stack). On Debian/Ubuntu:

```sh
sudo apt install pkg-config libxkbcommon-dev libwayland-dev libx11-dev \
    libvulkan-dev mesa-common-dev
go build -tags "desktopgui sqlite_fts5" -o agentgo ./cmd/agentgo
```

Verified in this repo: Windows and js/wasm cross-builds of the GUI
compile with no system libraries (Gio is pure Go on those targets).
macOS builds were not exercised here — build on a Mac with Xcode CLI
tools.

## WASM modules

```sh
./scripts/wasm.sh          # builds modules/wasm/*/module.wasm + updates sha256
```

- Prefers `tinygo build -target wasi -no-debug` (binaries ~100–300 KB).
- Falls back to `GOOS=wasip1 GOARCH=wasm go build -ldflags "-s -w"`
  (~4 MB — used when TinyGo is unavailable; sources are identical).
- The script refreshes `manifest.json.sha256`; scan-time verification
  refuses tampered artifacts.

Module sources must be stdlib-only (TinyGo-compatible): JSON on stdin,
JSON on stdout, exit 0 on success.

## Verification (what CI runs)

```sh
gofmt -l .                     # must be empty
go vet ./...
go test -tags sqlite_fts5 ./...
go test -race ./...            # wasm demo test skips under -race (documented)
go test -fuzz FuzzX -fuzztime 10s   # per fuzz target
./scripts/wasm.sh && go test ./internal/modules/
./scripts/idle_resources.sh    # RSS/CPU/startup report → docs/benchmarks/results/
```

## Troubleshooting

- `pkg-config: executable file not found` → you are building
  `-tags desktopgui` on Linux without the SDK packages above.
- `module closed with context deadline exceeded` for a wasm module →
  first-run compilation consumed the manifest `wall_ms` budget; raise
  `limits.wall_ms` in that module's manifest (compile results are cached
  per process afterwards).
- `permission denied: approval_mode=deny` from a tool → add an explicit
  `security.auto_allow` entry (`module.invoke:<id>`) or switch the mode;
  see docs/security.md.

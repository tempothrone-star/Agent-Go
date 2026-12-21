# Building and installing

Use Go 1.27.5 to reproduce the release builds. Start from the repository root.

```sh
CGO_ENABLED=0 go build -mod=readonly -trimpath -o agentgo ./cmd/agentgo
./agentgo doctor
./agentgo chat
```

The default CLI includes headless and terminal modes and links SQLite with
FTS5. A prebuilt CLI in `dist/` needs no language runtime. Copy it to a
directory on your PATH, or run it by its full path. On Linux and macOS make
the file executable if the copy lost its permissions.

```sh
./scripts/build.sh                          # Linux, Windows and macOS, amd64 + arm64
./scripts/build.sh linux/amd64 darwin/arm64  # selected targets
./scripts/notices.sh                        # release license and third-party notices
(cd dist && shasum -a 256 -c ./*.sha256)     # verify release files
```

To build with the C SQLite backend on a host with a C compiler, use
`CGO_ENABLED=1 go build -tags 'sqlite_cgo sqlite_fts5' ./cmd/agentgo`. Both
backends use the same SQLite database format. The default build automatically
backfills FTS5 for accounts created by earlier versions without FTS5.

## Desktop

On Debian or Ubuntu, install the display development dependencies before
building. Windows can cross-compile the Gio application with CGO disabled.
Build the macOS desktop on macOS with the Xcode command-line tools installed.

```sh
sudo apt-get install pkg-config libxkbcommon-dev libxkbcommon-x11-dev \
    libwayland-dev libx11-dev libx11-xcb-dev libxcursor-dev libxfixes-dev \
    libegl-dev libvulkan-dev
go build -tags desktopgui -trimpath -o agentgo-desktop ./cmd/agentgo
./agentgo-desktop gui
```

At runtime Linux desktop requires a working X11 or Wayland display and its
shared libraries. `novulkan` can select the OpenGL path when building for a
system with the required EGL/GLES libraries.

## WASI utility

```sh
WASM_COMPILER=tinygo ./scripts/wasm.sh    # TinyGo 0.45.0, uses -target wasi
WASM_COMPILER=go ./scripts/wasm.sh        # standard Go, uses GOOS=wasip1
```

The script updates the SHA-256 in the manifest alongside the built artifact.
The supplied module directory and manifest are ready to use together.

```sh
mkdir -p "${AGENTGO_HOME:-$HOME/.agentgo}/modules"
cp -R modules/wasm/wordcount "${AGENTGO_HOME:-$HOME/.agentgo}/modules/"
./agentgo modules enable wordcount
```

Enablement registers the utility. The application still applies the user's
tool approval policy to each invocation.

## Verification

```sh
gofmt -l cmd internal modules benchmarks
go vet ./...
go test ./...
go test -race ./...
go test -tags 'sqlite_cgo sqlite_fts5' ./internal/storage ./internal/core
go test ./benchmarks ./internal/storage ./internal/context ./internal/modules \
  -run '^$' -bench . -benchmem
```

CI checks the default binaries on all three operating systems, builds the
desktop on native OS runners, compiles the WASI source with both compilers,
and runs the parser fuzz targets on Linux.

### Optional NVIDIA live test

With `NVIDIA_API_KEY` set in your environment, run the smoke test against the
NVIDIA-hosted Nemotron 3.5 Super endpoint. It uses synthetic prompts and a
disposable local profile. It verifies streamed text, token usage, session
continuity, native and WASI execution, a denied tool call, and owner-memory
recall alongside an untrusted import. It consumes nine requests when every
turn follows the test prompt. The test profile
paces requests at 40 per minute and disables retries.

```sh
python3 scripts/nvidia_smoke.py ./agentgo
```

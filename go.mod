module github.com/tempothrone-star/Agent-Go

go 1.27

// The sandbox this project is built in can only reach github.com, codeload,
// api.github.com, registry.npmjs.org and pypi.org. golang.org/x/* vanity
// imports resolve to go.googlesource.com, which is unreachable, so every
// golang.org/x module is replaced with its official github.com/golang
// mirror (identical commits, identical module paths in go.mod).
// Builds on unrestricted networks work without these replaces.

replace (
	// Only Gio's *tests* import eliasnaur.com/font (font data). The
	// canonical host is unreachable here, so a stub module satisfies
	// `go mod tidy`; the binary never links it. See stub go.mod.
	eliasnaur.com/font => ./third_party/eliasnaur-font-stub
	// Gio lives on git.sr.ht behind the gioui.org vanity import;
	// github.com/gioui/gio is the official mirror.
	gioui.org => github.com/gioui/gio v0.10.3
	gioui.org/cpu => ./third_party/gioui-cpu-stub
	gioui.org/shader => github.com/NuclearKev/gio-shader v1.0.9
	golang.org/x/crypto => github.com/golang/crypto v0.62.0
	golang.org/x/exp => github.com/golang/exp v0.0.0-20261218190411-d2ce13eaf1d9
	golang.org/x/exp/shiny => github.com/golang/exp/shiny v0.0.0-20250408133849-7e4ce0ab07d0
	golang.org/x/image => github.com/golang/image v0.49.0
	golang.org/x/net => github.com/golang/net v0.65.0
	golang.org/x/sync => github.com/golang/sync v0.25.0
	golang.org/x/sys => github.com/golang/sys v0.51.0
	golang.org/x/term => github.com/golang/term v0.49.0
	golang.org/x/text => github.com/golang/text v0.45.0
	gopkg.in/yaml.v3 => github.com/go-yaml/yaml v3.0.1+incompatible
)

require (
	gioui.org v0.0.0-00010101000000-000000000000
	github.com/charmbracelet/bubbles v1.0.1
	github.com/charmbracelet/bubbletea v1.3.11
	github.com/charmbracelet/lipgloss v1.1.1
	github.com/mattn/go-sqlite3 v1.14.55
	github.com/tetratelabs/wazero v1.12.0
	github.com/zalando/go-keyring v0.2.9
)

require (
	gioui.org/shader v1.0.9 // indirect
	github.com/atotto/clipboard v0.1.4 // indirect
	github.com/aymanbagabas/go-osc52/v2 v2.0.1 // indirect
	github.com/charmbracelet/colorprofile v0.4.1 // indirect
	github.com/charmbracelet/x/ansi v0.11.6 // indirect
	github.com/charmbracelet/x/cellbuf v0.0.15 // indirect
	github.com/charmbracelet/x/term v0.2.2 // indirect
	github.com/clipperhouse/displaywidth v0.9.0 // indirect
	github.com/clipperhouse/stringish v0.1.1 // indirect
	github.com/clipperhouse/uax29/v2 v2.5.0 // indirect
	github.com/danieljoos/wincred v1.2.3 // indirect
	github.com/erikgeiser/coninput v0.0.0-20211004153227-1c3628e74d0f // indirect
	github.com/go-text/typesetting v0.3.5 // indirect
	github.com/godbus/dbus/v5 v5.2.2 // indirect
	github.com/lucasb-eyer/go-colorful v1.3.0 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/mattn/go-localereader v0.0.1 // indirect
	github.com/mattn/go-runewidth v0.0.19 // indirect
	github.com/muesli/ansi v0.0.0-20230316100256-276c6243b2f6 // indirect
	github.com/muesli/cancelreader v0.2.2 // indirect
	github.com/muesli/termenv v0.16.0 // indirect
	github.com/rivo/uniseg v0.4.7 // indirect
	github.com/xo/terminfo v0.0.0-20220910002029-abceb7e1c41e // indirect
	golang.org/x/exp/shiny v0.0.0-20250408133849-7e4ce0ab07d0 // indirect
	golang.org/x/image v0.26.0 // indirect
	golang.org/x/net v0.48.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

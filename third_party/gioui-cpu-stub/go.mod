// Stub replacement for gioui.org/cpu.
//
// Canonical host (git.sr.ht / gioui.org vanity) is unreachable from the
// build sandbox. Only gioui.org/shader's *piet* package imports this
// module; Gio's build path (shader, shader/gio) never does, so metadata
// alone is sufficient for the module graph. See docs/dependencies.md.
module gioui.org/cpu

go 1.16

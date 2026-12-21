// Stub replacement for eliasnaur.com/font.
//
// The canonical host (git.sr.ht / eliasnaur.com) is unreachable from the
// build sandbox. Gio only imports this module from its *test* files; the
// packages below exist so `go mod tidy` can resolve those imports. The
// Agent-Go binary never links font data from this module.
module eliasnaur.com/font

go 1.21

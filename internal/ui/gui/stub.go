//go:build !desktopgui

// Package gui (stub) keeps default builds free of desktop system
// dependencies. The real Gio implementation is behind the desktopgui
// build tag (see gui.go and docs/building.md): Linux desktop builds need
// libxkbcommon + a display-server SDK; Windows and js/wasm builds of the
// real implementation need no system libraries at all.
package gui

import (
	"fmt"

	appcore "github.com/tempothrone-star/Agent-Go/internal/app"
)

// Run reports that this binary was built without the desktop GUI.
func Run(a *appcore.App) error {
	return fmt.Errorf("gui: this binary was built without the desktop GUI; rebuild with -tags desktopgui (see docs/building.md)")
}

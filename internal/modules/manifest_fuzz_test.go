package modules

import (
	"os"
	"path/filepath"
	"testing"
)

// FuzzLoadManifestNeverPanics: arbitrary bytes must produce a parse
// error or a validated manifest — never a panic.
func FuzzLoadManifestNeverPanics(f *testing.F) {
	seeds := []string{
		`{"id":"x","name":"X","version":"1.0.0","kind":"wasm","capabilities":["none"],"functions":[]}`,
		`{}`,
		`{"id":"UPPER","version":"bad","kind":"wasm"}`,
		`[1]`,
		`not json`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		m, _, err := LoadManifest(dir)
		if err != nil {
			return
		}
		if m.ID == "" {
			t.Fatal("empty id accepted")
		}
	})
}

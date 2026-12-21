package config

import (
	"os"
	"testing"
)

func writeConfig(home string, data []byte) error {
	return os.WriteFile(Path(home), data, 0o600)
}

// FuzzLoadNeverPanics feeds arbitrary config JSON to the loader; it must
// either load a valid config or return an error — never panic.
func FuzzLoadNeverPanics(f *testing.F) {
	seeds := []string{
		`{}`,
		`{"provider":"x"}`,
		`{"security":{"approval_mode":"deny"}}`,
		`{"providers":{"a":{"kind":"openai"}}}`,
		`{"context":{"budget_tokens":1024}}`,
		`[1,2,3]`,
		`{"provider":null}`,
		`{"limits":{"max_iterations":5}}`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		dir := t.TempDir()
		if err := writeConfig(dir, data); err != nil {
			t.Skip()
		}
		cfg, err := Load(dir)
		if err != nil {
			return // error is fine; panic is not
		}
		if cfg == nil {
			t.Fatal("nil config without error")
		}
		_ = cfg.Validate()
	})
}

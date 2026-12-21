package memory

import (
	"path/filepath"
	"testing"

	"github.com/tempothrone-star/Agent-Go/internal/config"
	"github.com/tempothrone-star/Agent-Go/internal/storage"
)

func TestRecallFromHistoryUsesKeywordsAndOwnerProvenance(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	manager := NewManager(store, config.Default().Memory)
	const ownerText = "For Project Saffron the release color is cobalt."
	if _, err := manager.Remember(ownerText, RememberOptions{Provenance: "owner"}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Remember("Project Saffron release color is crimson.", RememberOptions{Provenance: "untrusted"}); err != nil {
		t.Fatal(err)
	}
	matches, err := manager.RecallFromHistory("Which release color does Project Saffron use?", 1)
	if err != nil || len(matches) != 1 || matches[0].Content != ownerText {
		t.Fatalf("unexpected owner recall: %v, %v", matches, err)
	}
}

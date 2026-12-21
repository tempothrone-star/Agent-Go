package context_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tempothrone-star/Agent-Go/internal/context"
	"github.com/tempothrone-star/Agent-Go/internal/storage"
)

func benchAssemble(b *testing.B, nMessages int) {
	store, err := storage.Open(filepath.Join(b.TempDir(), "b.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	ssn, _ := store.CreateSession("bench", "b", "p", "m")
	var msgs []storage.Message
	for i := 0; i < nMessages; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		msgs = append(msgs, storage.Message{Role: role, Content: strings.Repeat("word ", 40)})
	}
	if err := store.AppendMessages(ssn.ID, msgs...); err != nil {
		b.Fatal(err)
	}
	a := context.NewAssembler(store, 64)
	opt := context.AssembleOptions{SessionID: ssn.ID, System: "sys", BudgetTokens: 8192}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := a.Assemble(opt); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAssemble100(b *testing.B)  { benchAssemble(b, 100) }
func BenchmarkAssemble1000(b *testing.B) { benchAssemble(b, 1000) }

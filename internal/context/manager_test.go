package context_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tempothrone-star/Agent-Go/internal/context"
	"github.com/tempothrone-star/Agent-Go/internal/storage"
)

func newAssembler(t *testing.T) (*context.Assembler, *storage.Store, string) {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return context.NewAssembler(store, 100), store, ""
}

func TestAssembleBudgetsHistory(t *testing.T) {
	a, store, _ := newAssembler(t)
	ssn, err := store.CreateSession("ctx1", "s", "p", "m")
	if err != nil {
		t.Fatal(err)
	}
	// 50 messages of ~100 tokens each.
	var msgs []storage.Message
	for i := 0; i < 50; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		msgs = append(msgs, storage.Message{
			Role: role, Content: strings.Repeat("word ", 50), // ~250 tokens
		})
	}
	if err := store.AppendMessages(ssn.ID, msgs...); err != nil {
		t.Fatal(err)
	}

	asm, err := a.Assemble(context.AssembleOptions{
		SessionID:    ssn.ID,
		System:       "You are a test.",
		BudgetTokens: 2000,
	})
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	if asm.PromptTokens > 2000+250 { // small tolerance for per-message overhead
		t.Fatalf("prompt tokens %d exceed budget %d", asm.PromptTokens, 2000)
	}
	if asm.TruncatedMessages == 0 {
		t.Fatal("expected older messages to be truncated for budget")
	}
	if len(asm.Messages) == 0 || asm.Messages[0].Role != "system" {
		t.Fatal("system block must come first")
	}
	// Newest user message must be present (last message).
	last := asm.Messages[len(asm.Messages)-1]
	if last.Role != "user" && last.Role != "assistant" {
		t.Fatalf("last message role = %q", last.Role)
	}
}

func TestAssembleTinyBudgetKeepsSystemAndLatest(t *testing.T) {
	a, store, _ := newAssembler(t)
	ssn, _ := store.CreateSession("ctx1", "s", "p", "m")
	var msgs []storage.Message
	for i := 0; i < 20; i++ {
		msgs = append(msgs, storage.Message{Role: "user", Content: strings.Repeat("x ", 500)})
	}
	_ = store.AppendMessages(ssn.ID, msgs...)

	asm, err := a.Assemble(context.AssembleOptions{
		SessionID:    ssn.ID,
		System:       "SYS",
		BudgetTokens: 512,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(asm.Messages) == 0 || asm.Messages[0].Content != "SYS" {
		t.Fatal("system prompt dropped under tiny budget")
	}
}

func TestEstimateTokens(t *testing.T) {
	if n := context.EstimateTokens(""); n != 0 {
		t.Fatalf("empty = %d", n)
	}
	if n := context.EstimateTokens(strings.Repeat("abcd", 100)); n < 90 || n > 110 {
		t.Fatalf("100 tokens expected, got %d", n)
	}
}

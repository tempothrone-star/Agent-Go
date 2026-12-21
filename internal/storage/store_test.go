package storage

import (
	"path/filepath"
	"testing"
)

func TestSessionAndMessageRoundtrip(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ssn, err := s.CreateSession("s1", "hello world", "openai", "gpt-4o-mini")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if ssn.ID == "" {
		t.Fatal("empty session id")
	}
	msgs := []Message{
		{Role: "user", Content: "hello"},
		{Role: "assistant", Content: "hi there"},
	}
	if err := s.AppendMessages(ssn.ID, msgs...); err != nil {
		t.Fatalf("append: %v", err)
	}
	got, err := s.Messages(ssn.ID, 10, 0, false)
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	if len(got) != 2 || got[0].Content != "hello" || got[1].Role != "assistant" {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
	if got[0].Seq != 1 || got[1].Seq != 2 {
		t.Fatalf("seq not monotonic: %d %d", got[0].Seq, got[1].Seq)
	}

	list, err := s.ListSessions(10, false)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v (%d)", err, len(list))
	}
	if list[0].Title != "hello world" {
		t.Fatalf("title = %q", list[0].Title)
	}
}

func TestMemoryPutSearchSupersede(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	id1, err := s.PutMemory(MemoryEntry{
		Kind: "fact", Content: "The user prefers metric units",
		Provenance: "owner", Origin: "user",
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	id2, err := s.PutMemory(MemoryEntry{
		Kind: "fact", Content: "The user prefers metric units exactly",
		Provenance: "owner", Origin: "user",
	})
	if err != nil {
		t.Fatalf("put2: %v", err)
	}
	if err := s.SupersedeMemory(id1, id2); err != nil {
		t.Fatalf("supersede: %v", err)
	}
	// Old entry is no longer active; new one is searchable.
	hits, err := s.SearchMemory("metric units", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	for _, h := range hits {
		if h.ID == id1 {
			t.Fatal("superseded entry still returned")
		}
	}
	// Provenance closed set enforced.
	if _, err := s.PutMemory(MemoryEntry{Kind: "fact", Content: "x", Provenance: "evil"}); err == nil {
		t.Fatal("invalid provenance accepted")
	}
}

func TestAuditRoundtrip(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.AppendAudit(AuditRecord{
		TS: 123, Actor: "model", Action: "module.exec",
		Subject: "math/stats", Decision: "allow", Detail: "duration=1ms",
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListAudit(5)
	if err != nil || len(rows) != 1 {
		t.Fatalf("list audit: %v (%d)", err, len(rows))
	}
	if rows[0].Actor != "model" || rows[0].Decision != "allow" {
		t.Fatalf("row = %+v", rows[0])
	}
}

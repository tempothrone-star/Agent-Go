package storage

import (
	"path/filepath"
	"testing"
)

func BenchmarkAppendMessage(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "b.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	ssn, _ := storeCreate(s)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := s.AppendMessages(ssn, Message{Role: "assistant", Content: "hello world"}); err != nil {
			b.Fatal(err)
		}
	}
}

func storeCreate(s *Store) (string, error) {
	ssn, err := s.CreateSession("bench", "b", "p", "m")
	return ssn.ID, err
}

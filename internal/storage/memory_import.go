package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ValidMemoryKind validates a memory category.
func ValidMemoryKind(kind string) bool {
	switch kind {
	case "fact", "preference", "episode", "instruction":
		return true
	default:
		return false
	}
}

// ImportMemory imports an export shaped JSON array in one transaction.
// External data always enters as untrusted, with local IDs and timestamps.
func (s *Store) ImportMemory(input io.Reader) (int, error) {
	const maxBytes = 8 << 20
	reader := &io.LimitedReader{R: input, N: maxBytes + 1}
	dec := json.NewDecoder(reader)
	if token, err := dec.Token(); err != nil || token != json.Delim('[') {
		return 0, errors.New("storage: expected a JSON array of memory entries")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	write, err := tx.Prepare(`INSERT INTO memory(kind,content,provenance,origin,created_at,updated_at)
		VALUES(?,?,'untrusted','import',?,?)`)
	if err != nil {
		return 0, err
	}
	defer write.Close()
	now := nowMS()
	count := 0
	for dec.More() {
		var entry MemoryEntry
		if err := dec.Decode(&entry); err != nil {
			return 0, fmt.Errorf("storage: decode memory entry %d: %w", count+1, err)
		}
		if count >= 10000 || !ValidMemoryKind(entry.Kind) ||
			strings.TrimSpace(entry.Content) == "" || len(entry.Content) > 1<<20 {
			return 0, fmt.Errorf("storage: invalid memory entry %d or import count exceeded", count+1)
		}
		if !entry.Deleted {
			if _, err := write.Exec(entry.Kind, entry.Content, now, now); err != nil {
				return 0, err
			}
			count++
		}
	}
	if _, err := dec.Token(); err != nil {
		return 0, err
	}
	if _, err := dec.Token(); err != io.EOF || reader.N == 0 {
		return 0, errors.New("storage: trailing data or memory import exceeds 8 MiB")
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return count, nil
}

// ExpireEpisodes soft-deletes episodes older than the cutoff with one query.
func (s *Store) ExpireEpisodes(cutoff int64) (int, error) {
	result, err := s.db.Exec(`UPDATE memory SET deleted=1, updated_at=?
		WHERE kind='episode' AND deleted=0 AND created_at<?`, nowMS(), cutoff)
	if err != nil {
		return 0, err
	}
	count, err := result.RowsAffected()
	return int(count), err
}

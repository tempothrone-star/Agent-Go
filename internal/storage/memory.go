package storage

import (
	"database/sql"
	"fmt"
	"strings"
)

// MemoryEntry is one long-term memory row. Provenance is a closed set
// (docs/security.md): owner | agent | untrusted | system. It is stored in a
// column the model cannot write through prose (§11, D3).
type MemoryEntry struct {
	ID           int64  `json:"id"`
	Kind         string `json:"kind"` // preference | fact | episode | instruction
	Content      string `json:"content"`
	Provenance   string `json:"provenance"`
	SessionID    string `json:"session_id,omitempty"`
	Origin       string `json:"origin,omitempty"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
	SupersededBy int64  `json:"superseded_by,omitempty"`
	Deleted      bool   `json:"deleted,omitempty"`
}

// ValidProvenance reports whether p is in the closed provenance set.
func ValidProvenance(p string) bool {
	switch p {
	case "owner", "agent", "untrusted", "system":
		return true
	}
	return false
}

// PutMemory inserts a memory entry. Unknown provenance is rejected rather
// than defaulted — conservative classification (§11).
func (s *Store) PutMemory(e MemoryEntry) (int64, error) {
	if !ValidProvenance(e.Provenance) {
		return 0, fmt.Errorf("storage: invalid provenance %q (closed set: owner|agent|untrusted|system)", e.Provenance)
	}
	if e.Kind == "" {
		e.Kind = "fact"
	}
	if !ValidMemoryKind(e.Kind) || strings.TrimSpace(e.Content) == "" || len(e.Content) > 1<<20 {
		return 0, fmt.Errorf("storage: invalid memory kind or content")
	}
	now := nowMS()
	res, err := s.db.Exec(
		`INSERT INTO memory(kind,content,provenance,session_id,origin,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?)`,
		e.Kind, e.Content, e.Provenance, e.SessionID, e.Origin, now, now)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	return id, nil
}

// GetMemory fetches one entry (including soft-deleted, for inspection).
func (s *Store) GetMemory(id int64) (MemoryEntry, error) {
	var e MemoryEntry
	var deleted int
	err := s.db.QueryRow(
		`SELECT id,kind,content,provenance,session_id,origin,created_at,updated_at,
			COALESCE(superseded_by,0),deleted FROM memory WHERE id=?`, id).
		Scan(&e.ID, &e.Kind, &e.Content, &e.Provenance, &e.SessionID, &e.Origin,
			&e.CreatedAt, &e.UpdatedAt, &e.SupersededBy, &deleted)
	if err == sql.ErrNoRows {
		return MemoryEntry{}, ErrNotFound
	}
	e.Deleted = deleted != 0
	return e, err
}

// ListMemory returns live entries of a kind ("" = all), newest-first,
// bounded — never a full table scan into RAM.
func (s *Store) ListMemory(kind string, limit, offset int) ([]MemoryEntry, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	q := `SELECT id,kind,content,provenance,session_id,origin,created_at,updated_at,
			COALESCE(superseded_by,0) FROM memory WHERE deleted=0 AND superseded_by IS NULL`
	args := []any{}
	if kind != "" {
		q += ` AND kind=?`
		args = append(args, kind)
	}
	q += ` ORDER BY updated_at DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemoryEntry{}
	for rows.Next() {
		var e MemoryEntry
		if err := rows.Scan(&e.ID, &e.Kind, &e.Content, &e.Provenance, &e.SessionID, &e.Origin,
			&e.CreatedAt, &e.UpdatedAt, &e.SupersededBy); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SearchMemory retrieves memory entries by query. Uses FTS5 when available
// (phrase query), LIKE otherwise. Always bounded; results ordered by
// relevance (bm25) or recency.
func (s *Store) SearchMemory(query string, limit int) ([]MemoryEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return s.ListMemory("", limit, 0)
	}
	if s.hasFTS {
		// Quote as an FTS5 phrase to keep user input from being parsed as
		// query syntax (input validation, §11).
		return s.searchFTSMemory(quoteFTS(query), "", limit)
	}
	like := "%" + strings.ReplaceAll(strings.ReplaceAll(query, "%", `\%`), "_", `\_`) + "%"
	rows, err := s.db.Query(
		`SELECT id,kind,content,provenance,session_id,origin,created_at,updated_at
		 FROM memory WHERE content LIKE ? ESCAPE '\' AND deleted=0 AND superseded_by IS NULL
		 ORDER BY updated_at DESC LIMIT ?`, like, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMemoryRows(rows)
}

// SearchOwnerMemory ranks literal keyword matches from user-authored memory.
// Provenance is applied before limiting results so other entries cannot crowd
// out the eligible candidates.
func (s *Store) SearchOwnerMemory(terms []string, limit int) ([]MemoryEntry, error) {
	if len(terms) == 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 8
	}
	phrases := make([]string, 0, len(terms))
	for _, term := range terms {
		phrases = append(phrases, quoteFTS(term))
	}
	return s.searchFTSMemory(strings.Join(phrases, " OR "), "owner", limit)
}

func quoteFTS(phrase string) string {
	return `"` + strings.ReplaceAll(phrase, `"`, `""`) + `"`
}

func (s *Store) searchFTSMemory(query, provenance string, limit int) ([]MemoryEntry, error) {
	rows, err := s.db.Query(
		`SELECT m.id,m.kind,m.content,m.provenance,m.session_id,m.origin,m.created_at,m.updated_at
		 FROM memory_fts f JOIN memory m ON m.id=f.rowid
		 WHERE memory_fts MATCH ? AND m.deleted=0 AND m.superseded_by IS NULL
		   AND (?='' OR m.provenance=?)
		 ORDER BY bm25(memory_fts), m.updated_at DESC, m.id DESC LIMIT ?`, query, provenance, provenance, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMemoryRows(rows)
}

func scanMemoryRows(rows *sql.Rows) ([]MemoryEntry, error) {
	out := []MemoryEntry{}
	for rows.Next() {
		var e MemoryEntry
		if err := rows.Scan(&e.ID, &e.Kind, &e.Content, &e.Provenance, &e.SessionID, &e.Origin,
			&e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SupersedeMemory marks oldID as superseded by newID (lineage, §7).
func (s *Store) SupersedeMemory(oldID, newID int64) error {
	res, err := s.db.Exec(
		`UPDATE memory SET superseded_by=?, updated_at=? WHERE id=? AND superseded_by IS NULL`,
		newID, nowMS(), oldID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteMemory soft-deletes an entry (kept for inspection/export until
// purged; deletion is visible in listing APIs).
func (s *Store) DeleteMemory(id int64) error {
	res, err := s.db.Exec(`UPDATE memory SET deleted=1, updated_at=? WHERE id=?`, nowMS(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PurgeMemory permanently removes soft-deleted entries (retention policy).
func (s *Store) PurgeMemory() (int64, error) {
	res, err := s.db.Exec(`DELETE FROM memory WHERE deleted=1`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// ExportMemory returns live entries for export (bounded by limit).
func (s *Store) ExportMemory(limit int) ([]MemoryEntry, error) {
	if limit <= 0 || limit > 10000 {
		limit = 1000
	}
	rows, err := s.db.Query(
		`SELECT id,kind,content,provenance,session_id,origin,created_at,updated_at,
			COALESCE(superseded_by,0) FROM memory WHERE deleted=0 ORDER BY id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemoryEntry{}
	for rows.Next() {
		var e MemoryEntry
		if err := rows.Scan(&e.ID, &e.Kind, &e.Content, &e.Provenance, &e.SessionID, &e.Origin,
			&e.CreatedAt, &e.UpdatedAt, &e.SupersededBy); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

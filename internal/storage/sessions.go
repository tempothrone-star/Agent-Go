package storage

import (
	"database/sql"
	"fmt"
	"strings"
)

// Session is a conversation container.
type Session struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	CreatedAt int64  `json:"created_at"` // unix ms
	UpdatedAt int64  `json:"updated_at"`
	Archived  bool   `json:"archived"`
}

// Message is the canonical persisted conversation row. Roles: system, user,
// assistant, tool, summary. Summaries are generated rows (IsSummary) and
// never replace the originals they summarise.
type Message struct {
	ID               int64  `json:"id"`
	SessionID        string `json:"session_id"`
	Seq              int    `json:"seq"`
	Role             string `json:"role"`
	Content          string `json:"content"`
	ToolCallID       string `json:"tool_call_id,omitempty"`
	ToolName         string `json:"tool_name,omitempty"`
	Model            string `json:"model,omitempty"`
	PromptTokens     int    `json:"prompt_tokens,omitempty"`
	CompletionTokens int    `json:"completion_tokens,omitempty"`
	IsSummary        bool   `json:"is_summary,omitempty"`
	ParentID         int64  `json:"parent_id,omitempty"`
	CreatedAt        int64  `json:"created_at"`
}

// CreateSession inserts a new session and returns it with timestamps set.
func (s *Store) CreateSession(id, title, provider, model string) (Session, error) {
	now := nowMS()
	_, err := s.db.Exec(
		`INSERT INTO sessions(id,title,provider,model,created_at,updated_at) VALUES(?,?,?,?,?,?)`,
		id, title, provider, model, now, now)
	if err != nil {
		return Session{}, fmt.Errorf("storage: create session: %w", err)
	}
	return Session{ID: id, Title: title, Provider: provider, Model: model, CreatedAt: now, UpdatedAt: now}, nil
}

// GetSession fetches one session by id.
func (s *Store) GetSession(id string) (Session, error) {
	var ssn Session
	var archived int
	err := s.db.QueryRow(
		`SELECT id,title,provider,model,created_at,updated_at,archived FROM sessions WHERE id=?`, id).
		Scan(&ssn.ID, &ssn.Title, &ssn.Provider, &ssn.Model, &ssn.CreatedAt, &ssn.UpdatedAt, &archived)
	if err == sql.ErrNoRows {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, err
	}
	ssn.Archived = archived != 0
	return ssn, nil
}

// ListSessions returns sessions newest-first, bounded by limit. Archived
// sessions are included only when requested (§7 lazy, bounded retrieval).
func (s *Store) ListSessions(limit int, includeArchived bool) ([]Session, error) {
	if limit <= 0 || limit > 1000 {
		limit = 50
	}
	q := `SELECT id,title,provider,model,created_at,updated_at,archived FROM sessions`
	if !includeArchived {
		q += ` WHERE archived=0`
	}
	q += ` ORDER BY updated_at DESC LIMIT ?`
	rows, err := s.db.Query(q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		var ssn Session
		var archived int
		if err := rows.Scan(&ssn.ID, &ssn.Title, &ssn.Provider, &ssn.Model, &ssn.CreatedAt, &ssn.UpdatedAt, &archived); err != nil {
			return nil, err
		}
		ssn.Archived = archived != 0
		out = append(out, ssn)
	}
	return out, rows.Err()
}

// TouchSession bumps updated_at (and optionally title/model).
func (s *Store) TouchSession(id, title, provider, model string) error {
	res, err := s.db.Exec(
		`UPDATE sessions SET updated_at=?,
			title=CASE WHEN ?<>'' THEN ? ELSE title END,
			provider=CASE WHEN ?<>'' THEN ? ELSE provider END,
			model=CASE WHEN ?<>'' THEN ? ELSE model END
		 WHERE id=?`,
		nowMS(), title, title, provider, provider, model, model, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ArchiveSession sets or clears the archived flag.
func (s *Store) ArchiveSession(id string, archived bool) error {
	v := 0
	if archived {
		v = 1
	}
	res, err := s.db.Exec(`UPDATE sessions SET archived=?, updated_at=? WHERE id=?`, v, nowMS(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteSession removes a session and cascades its messages (FK ON DELETE
// CASCADE with foreign_keys=on).
func (s *Store) DeleteSession(id string) error {
	res, err := s.db.Exec(`DELETE FROM sessions WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AppendMessages persists messages with fresh sequential seq numbers and
// bumps the session timestamp. One transaction: partial writes never land.
func (s *Store) AppendMessages(sessionID string, msgs ...Message) error {
	if len(msgs) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var maxSeq sql.NullInt64
	if err := tx.QueryRow(`SELECT MAX(seq) FROM messages WHERE session_id=?`, sessionID).Scan(&maxSeq); err != nil {
		return err
	}
	seq := int(maxSeq.Int64)
	now := nowMS()
	for _, m := range msgs {
		seq++
		m.Seq = seq
		isSum := 0
		if m.IsSummary {
			isSum = 1
		}
		var parent any
		if m.ParentID != 0 {
			parent = m.ParentID
		}
		res, err := tx.Exec(
			`INSERT INTO messages(session_id,seq,role,content,tool_call_id,tool_name,model,
				prompt_tokens,completion_tokens,is_summary,parent_id,created_at)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			sessionID, seq, m.Role, m.Content, m.ToolCallID, m.ToolName, m.Model,
			m.PromptTokens, m.CompletionTokens, isSum, parent, now)
		if err != nil {
			return fmt.Errorf("storage: append message: %w", err)
		}
		m.ID, _ = res.LastInsertId()
	}
	if _, err := tx.Exec(`UPDATE sessions SET updated_at=? WHERE id=?`, now, sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

// Messages reads a bounded page of a conversation, newest-first when
// newestFirst is true. beforeSeq < 0 reads the latest page. Summaries are
// included; callers decide how to use them (originals are never dropped).
func (s *Store) Messages(sessionID string, limit int, beforeSeq int, newestFirst bool) ([]Message, error) {
	if limit <= 0 || limit > 2000 {
		limit = 200
	}
	order := "ASC"
	cond := `session_id=?`
	args := []any{sessionID}
	if newestFirst {
		order = "DESC"
	}
	if beforeSeq > 0 {
		cond += ` AND seq<?`
		args = append(args, beforeSeq)
	}
	args = append(args, limit)
	rows, err := s.db.Query(
		`SELECT id,session_id,seq,role,content,tool_call_id,tool_name,model,
			prompt_tokens,completion_tokens,is_summary,COALESCE(parent_id,0),created_at
		 FROM messages WHERE `+cond+` ORDER BY seq `+order+` LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		var isSum int
		if err := rows.Scan(&m.ID, &m.SessionID, &m.Seq, &m.Role, &m.Content, &m.ToolCallID,
			&m.ToolName, &m.Model, &m.PromptTokens, &m.CompletionTokens, &isSum, &m.ParentID, &m.CreatedAt); err != nil {
			return nil, err
		}
		m.IsSummary = isSum != 0
		out = append(out, m)
	}
	if newestFirst {
		// Return oldest-first regardless: assembly reads chronologically.
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	return out, rows.Err()
}

// CountMessages returns the number of messages in a session (O(1) via
// index, used for paging and tests).
func (s *Store) CountMessages(sessionID string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE session_id=?`, sessionID).Scan(&n)
	return n, err
}

// LatestSummary returns the newest generated summary for a session, if any.
func (s *Store) LatestSummary(sessionID string) (Message, error) {
	var m Message
	var isSum int
	err := s.db.QueryRow(
		`SELECT id,session_id,seq,role,content,is_summary,created_at
		 FROM messages WHERE session_id=? AND is_summary=1 ORDER BY seq DESC LIMIT 1`, sessionID).
		Scan(&m.ID, &m.SessionID, &m.Seq, &m.Role, &m.Content, &isSum, &m.CreatedAt)
	if err == sql.ErrNoRows {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, err
	}
	m.IsSummary = isSum != 0
	return m, nil
}

// SearchMessages bounded LIKE search across sessions (fallback when FTS5 is
// unavailable). pattern is escaped by the caller only for wildcards.
func (s *Store) SearchMessages(pattern string, limit int) ([]Message, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	like := "%" + strings.ReplaceAll(strings.ReplaceAll(pattern, "%", `\%`), "_", `\_`) + "%"
	rows, err := s.db.Query(
		`SELECT id,session_id,seq,role,content,created_at FROM messages
		 WHERE content LIKE ? ESCAPE '\' ORDER BY created_at DESC LIMIT ?`, like, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.SessionID, &m.Seq, &m.Role, &m.Content, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UnsummarizedBytes estimates new history size without materializing message bodies.
func (s *Store) UnsummarizedBytes(sessionID string) (int64, error) {
	var size int64
	err := s.db.QueryRow(`SELECT COALESCE(SUM(length(CAST(content AS BLOB))),0)
		FROM messages WHERE session_id=? AND seq > COALESCE(
			(SELECT MAX(seq) FROM messages WHERE session_id=? AND is_summary=1), 0)`,
		sessionID, sessionID).Scan(&size)
	return size, err
}

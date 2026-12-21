package storage

import (
	"database/sql"
	"encoding/json"
	"time"
)

// AuditRecord is one security-relevant decision or action (§11).
type AuditRecord struct {
	ID       int64  `json:"id"`
	TS       int64  `json:"ts"`
	Actor    string `json:"actor"`              // user | model | module:<id> | system
	Action   string `json:"action"`             // permission.request, module.exec, ...
	Subject  string `json:"subject"`            // what the action targeted
	Decision string `json:"decision,omitempty"` // allow | deny | error
	Detail   string `json:"detail,omitempty"`
}

// AppendAudit writes one audit row. Auditing must never fail the caller's
// operation silently: errors are returned so the security layer can decide
// (fail-closed for permission decisions).
func (s *Store) AppendAudit(rec AuditRecord) error {
	if rec.TS == 0 {
		rec.TS = nowMS()
	}
	_, err := s.db.Exec(
		`INSERT INTO audit(ts,actor,action,subject,decision,detail) VALUES(?,?,?,?,?,?)`,
		rec.TS, rec.Actor, rec.Action, rec.Subject, rec.Decision, rec.Detail)
	return err
}

// ListAudit returns recent audit records newest-first (bounded).
func (s *Store) ListAudit(limit int) ([]AuditRecord, error) {
	if limit <= 0 || limit > 5000 {
		limit = 200
	}
	rows, err := s.db.Query(
		`SELECT id,ts,actor,action,subject,decision,detail FROM audit ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditRecord{}
	for rows.Next() {
		var r AuditRecord
		if err := rows.Scan(&r.ID, &r.TS, &r.Actor, &r.Action, &r.Subject, &r.Decision, &r.Detail); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UsageRecord accounts one provider round-trip.
type UsageRecord struct {
	TS               int64  `json:"ts"`
	SessionID        string `json:"session_id,omitempty"`
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	LatencyMS        int64  `json:"latency_ms"`
	OK               bool   `json:"ok"`
}

// RecordUsage stores one usage row.
func (s *Store) RecordUsage(u UsageRecord) error {
	if u.TS == 0 {
		u.TS = nowMS()
	}
	ok := 0
	if u.OK {
		ok = 1
	}
	_, err := s.db.Exec(
		`INSERT INTO usage(ts,session_id,provider,model,prompt_tokens,completion_tokens,latency_ms,ok)
		 VALUES(?,?,?,?,?,?,?,?)`,
		u.TS, u.SessionID, u.Provider, u.Model, u.PromptTokens, u.CompletionTokens, u.LatencyMS, ok)
	return err
}

// UsageTotal aggregates token consumption since the given unix-ms time.
func (s *Store) UsageTotal(sinceMS int64) (prompt, completion int, requests int, err error) {
	err = s.db.QueryRow(
		`SELECT COALESCE(SUM(prompt_tokens),0), COALESCE(SUM(completion_tokens),0), COUNT(*)
		 FROM usage WHERE ts>=?`, sinceMS).
		Scan(&prompt, &completion, &requests)
	return
}

// KVGet reads a KV value; returns ErrNotFound when absent.
func (s *Store) KVGet(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM kv WHERE key=?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", ErrNotFound
	}
	return v, err
}

// KVSet upserts a KV value.
func (s *Store) KVSet(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO kv(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// ModuleStateRow is persisted per-module enablement and grants.
type ModuleStateRow struct {
	ID        string   `json:"id"`
	Version   string   `json:"version"`
	Enabled   bool     `json:"enabled"`
	SHA256    string   `json:"sha256"`
	Granted   []string `json:"granted"`
	UpdatedAt int64    `json:"updated_at"`
}

// UpsertModuleState persists module enablement + grants (grants come only
// from user/config actions — never from model output; enforced by callers).
func (s *Store) UpsertModuleState(m ModuleStateRow) error {
	granted, err := json.Marshal(m.Granted)
	if err != nil {
		return err
	}
	en := 0
	if m.Enabled {
		en = 1
	}
	_, err = s.db.Exec(
		`INSERT INTO modules(id,version,enabled,sha256,granted,updated_at) VALUES(?,?,?,?,?,?)
		 ON CONFLICT(id,version) DO UPDATE SET enabled=excluded.enabled, sha256=excluded.sha256,
			granted=excluded.granted, updated_at=excluded.updated_at`,
		m.ID, m.Version, en, m.SHA256, string(granted), nowMS())
	return err
}

// ModuleStates loads all persisted module states.
func (s *Store) ModuleStates() ([]ModuleStateRow, error) {
	rows, err := s.db.Query(`SELECT id,version,enabled,sha256,granted,updated_at FROM modules`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ModuleStateRow{}
	for rows.Next() {
		var m ModuleStateRow
		var en int
		var granted string
		if err := rows.Scan(&m.ID, &m.Version, &en, &m.SHA256, &granted, &m.UpdatedAt); err != nil {
			return nil, err
		}
		m.Enabled = en != 0
		if granted != "" {
			_ = json.Unmarshal([]byte(granted), &m.Granted)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// DBStats returns coarse table statistics for the dashboard.
func (s *Store) DBStats() (messages, memoryRows, sessions int, err error) {
	err = s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM messages),
		(SELECT COUNT(*) FROM memory WHERE deleted=0),
		(SELECT COUNT(*) FROM sessions)`).Scan(&messages, &memoryRows, &sessions)
	return
}

// timeNowMS is used by tests that need deterministic clocks.
var timeNowMS = func() int64 { return time.Now().UnixMilli() }

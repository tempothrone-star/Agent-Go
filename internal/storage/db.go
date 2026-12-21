// Package storage is the single persistent store: one SQLite database file
// in WAL mode holding sessions, messages, long-term memory (FTS5),
// usage statistics, audit records, module state and KV configuration.
//
// Invariants:
//   - Never load an entire conversation database into RAM: every read is
//     indexed, bounded (LIMIT) and streamed per page (D7/§7).
//   - Original messages are immutable; generated summaries are separate
//     rows flagged is_summary with lineage (§8).
//   - FTS5 indexes long-term memory in both supported SQLite builds.
package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Store wraps the SQLite database.
type Store struct {
	db   *sql.DB
	path string

	// hasFTS reports whether the FTS5 virtual table is usable.
	hasFTS bool

	// sizeCache avoids stat() on every monitor tick.
	sizeMu  sync.Mutex
	sizeAt  time.Time
	sizeVal int64
}

// Open opens (and migrates) the database at path. The parent directory is
// created as needed with 0700.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("storage: mkdir: %w", err)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uriPath := filepath.ToSlash(absolute)
	if volume := filepath.VolumeName(absolute); volume != "" {
		uriPath = "/" + uriPath
	}
	uri := url.URL{Scheme: "file", Path: uriPath, RawQuery: sqliteOptions}
	db, err := sql.Open(sqliteDriver, uri.String())
	if err != nil {
		return nil, fmt.Errorf("storage: open: %w", err)
	}
	// Single writer/reader connection: SQLite serialises writes anyway and
	// a single connection removes SQLITE_BUSY storms without spin-waits.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	s := &Store{db: db, path: path}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.migrateFTS(); err != nil {
		db.Close()
		return nil, fmt.Errorf("storage: migrate FTS5: %w", err)
	}
	s.hasFTS = true
	return s, nil
}

// Path returns the database file path.
func (s *Store) Path() string { return s.path }

// HasFTS reports whether full-text search is available.
func (s *Store) HasFTS() bool { return s.hasFTS }

// DB exposes the raw handle for benchmarks/tests only.
func (s *Store) DB() *sql.DB { return s.db }

// Close flushes and closes the database.
func (s *Store) Close() error { return s.db.Close() }

// FileSize returns the database + WAL + SHM size in bytes, cached for 1s
// so the resource monitor does not stat on every tick.
func (s *Store) FileSize() int64 {
	s.sizeMu.Lock()
	defer s.sizeMu.Unlock()
	if time.Since(s.sizeAt) < time.Second && s.sizeVal > 0 {
		return s.sizeVal
	}
	var total int64
	for _, p := range []string{s.path, s.path + "-wal", s.path + "-shm"} {
		if fi, err := os.Stat(p); err == nil {
			total += fi.Size()
		}
	}
	s.sizeAt, s.sizeVal = time.Now(), total
	return total
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS kv (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			id        TEXT PRIMARY KEY,
			title     TEXT NOT NULL DEFAULT '',
			provider  TEXT NOT NULL DEFAULT '',
			model     TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			archived  INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS messages (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id  TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
			seq         INTEGER NOT NULL,
			role        TEXT NOT NULL,
			content     TEXT NOT NULL,
			tool_call_id TEXT NOT NULL DEFAULT '',
			tool_name   TEXT NOT NULL DEFAULT '',
			model       TEXT NOT NULL DEFAULT '',
			prompt_tokens INTEGER NOT NULL DEFAULT 0,
			completion_tokens INTEGER NOT NULL DEFAULT 0,
			is_summary  INTEGER NOT NULL DEFAULT 0,
			parent_id   INTEGER,
			created_at  INTEGER NOT NULL,
			UNIQUE(session_id, seq)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_updated ON sessions(updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_summary ON messages(session_id, seq DESC) WHERE is_summary=1`,
		`CREATE TABLE IF NOT EXISTS memory (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			kind       TEXT NOT NULL,
			content    TEXT NOT NULL,
			provenance TEXT NOT NULL,
			session_id TEXT NOT NULL DEFAULT '',
			origin     TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			superseded_by INTEGER,
			deleted    INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_memory_kind ON memory(kind, deleted)`,
		`CREATE TABLE IF NOT EXISTS audit (
			id      INTEGER PRIMARY KEY AUTOINCREMENT,
			ts      INTEGER NOT NULL,
			actor   TEXT NOT NULL,
			action  TEXT NOT NULL,
			subject TEXT NOT NULL,
			decision TEXT NOT NULL DEFAULT '',
			detail  TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit(ts DESC)`,
		`CREATE TABLE IF NOT EXISTS usage (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ts INTEGER NOT NULL,
			session_id TEXT NOT NULL DEFAULT '',
			provider TEXT NOT NULL,
			model TEXT NOT NULL,
			prompt_tokens INTEGER NOT NULL,
			completion_tokens INTEGER NOT NULL,
			latency_ms INTEGER NOT NULL DEFAULT 0,
			ok INTEGER NOT NULL DEFAULT 1
		)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_ts ON usage(ts DESC)`,
		`CREATE TABLE IF NOT EXISTS modules (
			id TEXT NOT NULL,
			version TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1,
			sha256 TEXT NOT NULL DEFAULT '',
			granted TEXT NOT NULL DEFAULT '[]',
			updated_at INTEGER NOT NULL,
			PRIMARY KEY(id, version)
		)`,
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("storage: begin migration: %w", err)
	}
	defer tx.Rollback()
	for _, q := range stmts {
		if _, err := tx.Exec(q); err != nil {
			return fmt.Errorf("storage: migration: %w\nquery: %s", err, q)
		}
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO kv(key,value) VALUES('schema_version','1')`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) migrateFTS() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	statements := []string{
		`CREATE VIRTUAL TABLE IF NOT EXISTS memory_fts USING fts5(content, content='memory', content_rowid='id')`,
		`CREATE TRIGGER IF NOT EXISTS memory_ai AFTER INSERT ON memory BEGIN
			INSERT INTO memory_fts(rowid, content) VALUES (new.id, new.content);
		END`,
		`CREATE TRIGGER IF NOT EXISTS memory_ad AFTER DELETE ON memory BEGIN
			INSERT INTO memory_fts(memory_fts, rowid, content) VALUES('delete', old.id, old.content);
		END`,
		`CREATE TRIGGER IF NOT EXISTS memory_au AFTER UPDATE OF content ON memory BEGIN
			INSERT INTO memory_fts(memory_fts, rowid, content) VALUES('delete', old.id, old.content);
			INSERT INTO memory_fts(rowid, content) VALUES (new.id, new.content);
		END`,
	}
	for _, q := range statements {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	// Backfill rows created by releases that ran without FTS5.
	result, err := tx.Exec(`INSERT OR IGNORE INTO kv(key,value) VALUES('memory_fts_backfill','1')`)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed > 0 {
		if _, err := tx.Exec(`INSERT INTO memory_fts(memory_fts) VALUES('rebuild')`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func nowMS() int64 { return time.Now().UnixMilli() }

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("storage: not found")

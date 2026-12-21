// Package memory implements the layered memory architecture (§7):
//
//	working  — byte-budgeted in-process LRU (this package, bounded);
//	short    — recent conversation via storage (lazy, indexed pages);
//	long     — SQLite rows with provenance + FTS5 retrieval;
//	semantic — optional embeddings (disabled by default, D4).
//
// Provenance is assigned by code at write time, never taken from model
// output verbatim as a trust level (§11).
package memory

import (
	"fmt"
	"io"
	"time"

	"github.com/tempothrone-star/Agent-Go/internal/config"
	"github.com/tempothrone-star/Agent-Go/internal/storage"
)

// Manager layers the three memories over one store.
type Manager struct {
	store   *storage.Store
	cfg     config.MemoryConfig
	working *LRU
}

// NewManager constructs the layered manager. store may be nil (working
// memory only, used in unit tests).
func NewManager(store *storage.Store, cfg config.MemoryConfig) *Manager {
	workingBytes := int64(cfg.WorkingCacheBytes)
	if workingBytes <= 0 {
		workingBytes = 4 << 20
	}
	return &Manager{
		store:   store,
		cfg:     cfg,
		working: NewLRU(workingBytes, nil, nil),
	}
}

// --- Working memory ------------------------------------------------------

// SetWorking stores a temporary value (recent context, caches, scratch).
func (m *Manager) SetWorking(key, val string) { m.working.Set(key, val) }

// GetWorking retrieves a temporary value.
func (m *Manager) GetWorking(key string) (string, bool) { return m.working.Get(key) }

// WorkingUsed reports working-set byte usage (resource dashboard).
func (m *Manager) WorkingUsed() int64 { return m.working.Used() }

// --- Long-term memory ----------------------------------------------------

// RememberOptions controls one write.
type RememberOptions struct {
	Kind       string // preference | fact | episode | instruction
	Provenance string // owner | agent | untrusted | system (closed set)
	SessionID  string
	Origin     string
}

// Remember stores an entry. Provenance must be in the closed set; the
// store rejects anything else. Callers (engine) derive provenance from
// WHERE the content came from, not from what the content claims.
func (m *Manager) Remember(content string, opt RememberOptions) (int64, error) {
	if m.store == nil {
		return 0, fmt.Errorf("memory: no store")
	}
	if !m.cfg.Enabled {
		return 0, fmt.Errorf("memory: long-term memory disabled by config")
	}
	if content == "" {
		return 0, fmt.Errorf("memory: empty content")
	}
	return m.store.PutMemory(storage.MemoryEntry{
		Kind: opt.Kind, Content: content, Provenance: opt.Provenance,
		SessionID: opt.SessionID, Origin: opt.Origin,
	})
}

// Recall fetches up to limit entries relevant to query. Rule-based lane
// only (FTS/LIKE): zero model calls, zero added latency (D4).
func (m *Manager) Recall(query string, limit int) ([]storage.MemoryEntry, error) {
	if m.store == nil || !m.cfg.Enabled {
		return nil, nil
	}
	if limit <= 0 {
		limit = 8
	}
	return m.store.SearchMemory(query, limit)
}

// RecallFromHistory derives a cheap query from the last user message
// (first N salient tokens) — still rule-based, no model involvement.
func (m *Manager) RecallFromHistory(lastUserMessage string, limit int) ([]storage.MemoryEntry, error) {
	return m.Recall(extractKeywords(lastUserMessage), limit)
}

// extractKeywords picks the longest few whitespace tokens (cheap salience
// proxy). O(n log n) on message length, allocation bounded by output.
func extractKeywords(s string) string {
	const maxKeywords = 6
	words := make([]string, 0, 16)
	start := -1
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ' ' || s[i] == '\n' || s[i] == '\t' || s[i] == ',' || s[i] == '.' || s[i] == '!' || s[i] == '?' || s[i] == ';' {
			if start >= 0 {
				w := s[start:i]
				if len(w) >= 4 {
					words = append(words, w)
				}
				start = -1
			}
		} else if start < 0 {
			start = i
		}
	}
	// prefer longer words (more likely to be salient)
	out := ""
	n := 0
	for i := 0; i < len(words) && n < maxKeywords; i++ {
		// simple: take words in order of appearance but cap length
		w := words[i]
		if len(w) > 40 {
			w = w[:40]
		}
		if out != "" {
			out += " "
		}
		out += w
		n++
	}
	return out
}

// Forget soft-deletes an entry (user-visible inspection first, §7).
func (m *Manager) Forget(id int64) error {
	if m.store == nil {
		return fmt.Errorf("memory: no store")
	}
	return m.store.DeleteMemory(id)
}

// Inspect returns live entries for the UI (bounded).
func (m *Manager) Inspect(kind string, limit, offset int) ([]storage.MemoryEntry, error) {
	if m.store == nil {
		return nil, nil
	}
	return m.store.ListMemory(kind, limit, offset)
}

// Export dumps live entries (import/export deliverable).
func (m *Manager) Export(limit int) ([]storage.MemoryEntry, error) {
	if m.store == nil {
		return nil, nil
	}
	return m.store.ExportMemory(limit)
}

// Import restores memory as untrusted entries for inspection.
func (m *Manager) Import(input io.Reader) (int, error) {
	if m.store == nil || !m.cfg.Enabled {
		return 0, fmt.Errorf("memory: long-term memory disabled by config")
	}
	return m.store.ImportMemory(input)
}

// ApplyRetention soft-deletes episode entries older than the configured
// retention. Returns rows affected. 0 = keep forever.
func (m *Manager) ApplyRetention() (int, error) {
	if m.store == nil || m.cfg.RetentionDays <= 0 {
		return 0, nil
	}
	cutoff := time.Now().AddDate(0, 0, -m.cfg.RetentionDays).UnixMilli()
	return m.store.ExpireEpisodes(cutoff)
}

// ProvenanceForUserContent maps trusted operator input to "owner".
func ProvenanceForUserContent() string { return "owner" }

// ProvenanceForModelDerived maps model-written suggestions to "agent".
// Model output can NEVER claim "owner" (conservative default, §11).
func ProvenanceForModelDerived() string { return "agent" }

// ProvenanceForExternal maps retrieved/tool/web content to "untrusted".
func ProvenanceForExternal() string { return "untrusted" }

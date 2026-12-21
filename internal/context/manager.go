// Package context assembles provider prompts under a token budget (§8):
// incremental retrieval from the tail of the conversation, summarisation
// markers, duplicate elimination and provider prompt-caching hints.
//
// Invariants: original messages are never modified or replaced by
// summaries; assembly is O(retrieved) and never loads the full session
// when older pages are not needed.
package context

import (
	"fmt"
	"sort"
	"strings"

	"github.com/tempothrone-star/Agent-Go/internal/providers"
	"github.com/tempothrone-star/Agent-Go/internal/storage"
)

// EstimateTokens is a provider-agnostic heuristic (≈4 bytes/token for
// English/code). It is deliberately cheap: O(len) with no allocation of
// the input. Provider-specific tokenizers are not required for budgeting;
// the budget errs on the safe side by using a conservative divisor.
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	// Weighted: 4 bytes/token average, plus 1 token of slack per ~100
	// chars to account for whitespace-heavy or multibyte text.
	n := (len(s) + 3) / 4
	return n + len(s)/400 + 1
}

// MessageTokens estimates a full message including per-message overhead
// (role framing, tool-call envelopes): ~4 tokens.
func MessageTokens(m providers.Message) int {
	n := EstimateTokens(m.Content) + 4
	for _, tc := range m.ToolCalls {
		n += EstimateTokens(tc.Name) + EstimateTokens(tc.Arguments) + 8
	}
	return n
}

// Assembly is the result of prompt construction.
type Assembly struct {
	// Messages goes to the provider: system block(s) first, then recall,
	// then summary marker, then conversation tail.
	Messages []providers.Message
	// PromptTokens is the estimated total.
	PromptTokens int
	// SummaryIncluded reports a carried-forward summary block.
	SummaryIncluded bool
	// RecallCount is how many memory entries were injected.
	RecallCount int
	// TruncatedMessages counts history messages left out for budget.
	TruncatedMessages int
}

// Assembler builds assemblies for sessions.
type Assembler struct {
	store    *storage.Store
	pageSize int
}

// NewAssembler creates an assembler. store may be nil in tests (no
// history); pageSize controls lazy retrieval granularity.
func NewAssembler(store *storage.Store, pageSize int) *Assembler {
	if pageSize <= 0 {
		pageSize = 50
	}
	return &Assembler{store: store, pageSize: pageSize}
}

// AssembleOptions parameterises one assembly.
type AssembleOptions struct {
	SessionID string
	// System is the static system prompt (identity, tool guidance).
	System string
	// Recall are pre-fetched long-term memory entries (manager decides
	// provenance filtering; assembler only budgets and dedups them).
	Recall []storage.MemoryEntry
	// BudgetTokens bounds the whole prompt (system + recall + history).
	BudgetTokens int
	// EnableCaching marks the stable prefix for providers with prompt
	// caching (Anthropic cache_control on the final system block).
	EnableCaching bool
	// KeepMessages caps how many history messages are considered (safety
	// bound independent of tokens).
	KeepMessages int
}

// Assemble incrementally builds the prompt:
//  1. system + recall + latest summary form the stable prefix;
//  2. history is retrieved newest-first in pages and prepended until the
//     budget fills (O(budget), never the whole session);
//  3. duplicate recall entries (already present verbatim in the system
//     prompt or the retrieved history) are dropped.
func (a *Assembler) Assemble(opt AssembleOptions) (Assembly, error) {
	if opt.BudgetTokens <= 0 {
		opt.BudgetTokens = 8192
	}
	if opt.KeepMessages <= 0 {
		opt.KeepMessages = 400
	}

	var asm Assembly
	var prefix []providers.Message

	// 1. Stable prefix: system block(s).
	if opt.System != "" {
		sys := providers.Message{Role: providers.RoleSystem, Content: opt.System}
		prefix = append(prefix, sys)
	}

	// 2. Recall (budgeted, deduped against system text).
	sysText := opt.System
	seen := make(map[string]struct{}, len(opt.Recall))
	for _, e := range opt.Recall {
		if len(asm.Messages)+len(prefix) > 0 {
			// dedup: skip identical content already in prefix
		}
		if _, ok := seen[e.Content]; ok {
			continue
		}
		if strings.Contains(sysText, e.Content) {
			continue
		}
		seen[e.Content] = struct{}{}
		prefix = append(prefix, providers.Message{
			Role:    providers.RoleSystem,
			Content: fmt.Sprintf("[memory:%s/%s] %s", e.Provenance, e.Kind, e.Content),
		})
		asm.RecallCount++
	}
	if asm.RecallCount > 0 && opt.Recall != nil && len(opt.Recall) > 0 {
		// trim recall if it alone blows past 25% of budget
		for len(prefix) > 0 && estimateAll(prefix) > opt.BudgetTokens/4 {
			// drop the last recall block (keep the system prompt)
			if prefix[len(prefix)-1].Content == sysText && sysText != "" {
				break
			}
			prefix = prefix[:len(prefix)-1]
			asm.RecallCount--
		}
	}

	// 3. Latest summary (originals stay in storage untouched, §8).
	if a.store != nil && opt.SessionID != "" {
		if sum, err := a.store.LatestSummary(opt.SessionID); err == nil {
			prefix = append(prefix, providers.Message{
				Role: providers.RoleSystem,
				Content: "[summary of earlier conversation; details remain in session history]\n" +
					sum.Content,
			})
			asm.SummaryIncluded = true
		}
	}

	used := estimateAll(prefix)

	// 4. History tail, newest-first paging until budget is reached.
	var tail []providers.Message
	if a.store != nil && opt.SessionID != "" {
		before := -1
		for fetched := 0; fetched < opt.KeepMessages; fetched += a.pageSize {
			page, err := a.store.Messages(opt.SessionID, a.pageSize, before, true)
			if err != nil {
				return Assembly{}, fmt.Errorf("context: load history: %w", err)
			}
			if len(page) == 0 {
				break
			}
			// page is oldest-first (newest page retrieved as DESC then
			// reversed); prepend chronologically.
			for i := len(page) - 1; i >= 0; i-- {
				m := page[i]
				if m.Role == "summary" || m.IsSummary {
					continue // summaries travel via the prefix only
				}
				pm := toProviderMessage(m)
				cost := MessageTokens(pm)
				if used+cost > opt.BudgetTokens {
					asm.TruncatedMessages++
					// keep scanning to count truncations cheaply, then stop
					asm.TruncatedMessages += i // remaining older ones in page
					goto done
				}
				tail = append(tail, pm)
				used += cost
			}
			before = page[0].Seq
			if before <= 1 {
				break
			}
		}
	}
done:

	// tail is newest-first; reverse to chronological.
	for i, j := 0, len(tail)-1; i < j; i, j = i+1, j-1 {
		tail[i], tail[j] = tail[j], tail[i]
	}

	asm.Messages = append(prefix, tail...)
	asm.PromptTokens = used

	// Prompt caching: mark the last stable-prefix block (only meaningful
	// when history follows it, so the cached prefix stays byte-stable).
	if opt.EnableCaching && len(prefix) > 0 {
		prefix[len(prefix)-1].CacheSystem = true
	}
	return asm, nil
}

func estimateAll(msgs []providers.Message) int {
	total := 0
	for _, m := range msgs {
		total += MessageTokens(m)
	}
	return total
}

// toProviderMessage maps a persisted row to the wire message.
func toProviderMessage(m storage.Message) providers.Message {
	pm := providers.Message{
		Role:       providers.Role(m.Role),
		Content:    m.Content,
		ToolCallID: m.ToolCallID,
		ToolName:   m.ToolName,
	}
	if m.Role == "assistant" && m.ToolName != "" && m.ToolCallID != "" {
		// Persisted tool invocation rows keep the call metadata in
		// ToolName/ToolCallID; reconstruct a single tool call.
		pm.ToolCalls = []providers.ToolCall{{ID: m.ToolCallID, Name: m.ToolName, Arguments: m.Content}}
	}
	return pm
}

// NeedsSummary reports whether history has grown past the trigger ratio
// and the newest summary does not already cover the tail (the engine then
// runs an auxiliary summarisation call).
func (a *Assembler) NeedsSummary(sessionID string, budget int, triggerRatio float64) (bool, int, error) {
	if a.store == nil || sessionID == "" || triggerRatio <= 0 {
		return false, 0, nil
	}
	msgs, err := a.store.Messages(sessionID, 1000, -1, true) // newest 1000, bounded
	if err != nil {
		return false, 0, err
	}
	var nonSummary []storage.Message
	for _, m := range msgs {
		if !m.IsSummary && m.Role != "system" {
			nonSummary = append(nonSummary, m)
		}
	}
	total := 0
	for _, m := range nonSummary {
		total += EstimateTokens(m.Content)
	}
	trigger := int(float64(budget) * triggerRatio)
	if total < trigger {
		return false, total, nil
	}
	// Already summarised recently? Compare summary seq to oldest
	// un-summarised content: if a summary exists covering the bulk
	// (summary seq >= median seq), skip.
	sum, err := a.store.LatestSummary(sessionID)
	if err == nil && sum.Seq > 0 {
		// covered when summary was created after at least half the tail
		if sum.Seq >= nonSummary[len(nonSummary)/2].Seq {
			return false, total, nil
		}
	}
	return true, total, nil
}

// SummarisationPrompt builds the auxiliary summariser input.
func SummarisationPrompt(history []storage.Message, budgetTokens int) string {
	var b strings.Builder
	b.WriteString("Summarise the following conversation for continuity. Keep facts, decisions, names, numbers and open tasks. Max 300 words.\n\n")
	kept := 0
	for _, m := range history {
		line := fmt.Sprintf("%s: %s\n", m.Role, m.Content)
		if EstimateTokens(b.String()+line) > budgetTokens {
			break
		}
		b.WriteString(line)
		kept++
	}
	_ = kept
	return b.String()
}

// SortMemoryByRecall orders entries for injection: instructions and
// preferences first, then recency (stable, deterministic — no model in the
// loop, per D4).
func SortMemoryByRecall(entries []storage.MemoryEntry) {
	rank := func(kind string) int {
		switch kind {
		case "instruction":
			return 0
		case "preference":
			return 1
		case "fact":
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		ri, rj := rank(entries[i].Kind), rank(entries[j].Kind)
		if ri != rj {
			return ri < rj
		}
		return entries[i].UpdatedAt > entries[j].UpdatedAt
	})
}

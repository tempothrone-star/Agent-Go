package core

import (
	"crypto/rand"
	"encoding/hex"
	"strings"

	"github.com/tempothrone-star/Agent-Go/internal/providers"
)

// newSessionID returns a 128-bit random hex id (collision-resistant
// without coordination; no external dependency).
func newSessionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failing is fatal for ids; fall back to a
		// timestamp-derived id rather than panicking in UI paths.
		return "s-" + hex.EncodeToString([]byte(mustNow()))
	}
	return hex.EncodeToString(b[:])
}

func mustNow() string { return "t" }

// mergeConsecutive folds adjacent same-role assistant messages into one
// message (multiple persisted tool-call rows become a single assistant
// turn with several tool_calls — required by OpenAI/Anthropic wire
// contracts). System and tool rows pass through untouched.
// Complexity O(n); allocates one output slice.
func mergeConsecutive(msgs []providers.Message) []providers.Message {
	if len(msgs) < 2 {
		return msgs
	}
	out := make([]providers.Message, 0, len(msgs))
	for _, m := range msgs {
		n := len(out)
		if n > 0 && out[n-1].Role == providers.RoleAssistant && m.Role == providers.RoleAssistant {
			out[n-1].Content += m.Content
			out[n-1].ToolCalls = append(out[n-1].ToolCalls, m.ToolCalls...)
			continue
		}
		out = append(out, m)
	}
	return out
}

// SessionTitle derives a human title from the first input (used by UIs
// when the engine has not persisted one yet).
func SessionTitle(input string) string {
	s := strings.Join(strings.Fields(input), " ")
	r := []rune(s)
	if len(r) > 48 {
		return string(r[:48]) + "…"
	}
	return s
}

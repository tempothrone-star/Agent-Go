package tui

import (
	"strings"
	"testing"
)

func TestTerminalTextNeutralizesControlSequences(t *testing.T) {
	raw := "line one\n\tline two\x1b]52;clipboard\x07\u009b2J"
	got := terminalText(raw)
	if !strings.HasPrefix(got, "line one\n\tline two") || strings.ContainsAny(got, "\x1b\x07\u009b") {
		t.Fatalf("unsafe or unreadable terminal output: %q", got)
	}
}

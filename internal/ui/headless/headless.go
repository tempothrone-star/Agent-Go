// Package headless runs the agent with zero rendering infrastructure:
// plain stdout (or NDJSON for machines). It subscribes to the event bus
// like every other front-end — no privileged path into the core (§3).
package headless

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/tempothrone-star/Agent-Go/internal/app"
	"github.com/tempothrone-star/Agent-Go/internal/core"
	"github.com/tempothrone-star/Agent-Go/internal/events"
)

// Options configures a headless run.
type Options struct {
	Prompt    string // one-shot prompt ("" = read lines from Input)
	SessionID string
	Model     string
	Provider  string
	JSON      bool // NDJSON event stream instead of plain text
	Input     io.Reader
}

// Run executes a one-shot prompt or an interactive stdin loop.
func Run(ctx context.Context, a *app.App, opts Options) error {
	sub, cancel := a.Bus.Subscribe("headless", 256)
	defer cancel()

	// Event pump: plain text mirrors assistant deltas; JSON mode emits
	// one event per line.
	pumpCtx, stopPump := context.WithCancel(ctx)
	defer stopPump()
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		for {
			select {
			case <-pumpCtx.Done():
				return
			case ev, ok := <-sub:
				if !ok {
					return
				}
				printEvent(opts.JSON, os.Stdout, ev)
			}
		}
	}()

	runTurn := func(input string) error {
		res := a.Engine.RunTurn(ctx, appTurn(opts, input))
		if res.Err != nil {
			return res.Err
		}
		if res.Cancelled {
			return fmt.Errorf("cancelled")
		}
		if !opts.JSON {
			fmt.Fprintf(os.Stdout, "\n[session %s | %d in / %d out tokens | %s]\n",
				res.SessionID[:min(8, len(res.SessionID))], res.PromptTokens,
				res.CompletionTokens, res.Duration.Round(time.Millisecond))
		}
		return nil
	}

	if strings.TrimSpace(opts.Prompt) != "" {
		err := runTurn(opts.Prompt)
		stopPump()
		<-pumpDone
		return err
	}

	// Interactive loop over stdin lines.
	in := opts.Input
	if in == nil {
		in = os.Stdin
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	if !opts.JSON {
		fmt.Fprintln(os.Stdout, "agentgo (headless) — type a message, Ctrl-D to exit")
	}
	for {
		if ctx.Err() != nil {
			break
		}
		if !sc.Scan() {
			break
		}
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if line == "/quit" || line == "/exit" {
			break
		}
		if strings.HasPrefix(line, "/session ") {
			opts.SessionID = strings.TrimSpace(strings.TrimPrefix(line, "/session "))
			fmt.Fprintf(os.Stdout, "session set to %s\n", opts.SessionID)
			continue
		}
		if err := runTurn(line); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
		}
	}
	stopPump()
	<-pumpDone
	return sc.Err()
}

func appTurn(opts Options, input string) core.TurnRequest {
	return core.TurnRequest{
		SessionID: opts.SessionID, Input: input,
		Model: opts.Model, Provider: opts.Provider,
	}
}

func printEvent(asJSON bool, w io.Writer, ev events.Event) {
	if asJSON {
		payload := map[string]any{"kind": string(ev.Kind), "ts": ev.TS.UnixMilli()}
		if ev.SessionID != "" {
			payload["session"] = ev.SessionID
		}
		if ev.Data != nil {
			payload["data"] = ev.Data
		}
		b, err := json.Marshal(payload)
		if err == nil {
			fmt.Fprintln(w, string(b))
		}
		return
	}
	switch ev.Kind {
	case events.KindTextDelta:
		if d, ok := ev.Data.(events.TextDelta); ok {
			fmt.Fprint(w, d.Text)
		}
	case events.KindTurnFinished:
		if d, ok := ev.Data.(events.TurnFinished); ok {
			fmt.Fprintf(w, "\n[done: %d prompt + %d completion tokens in %s]\n",
				d.PromptTokens, d.CompletionTokens, d.Duration.Round(time.Millisecond))
		}
	case events.KindTurnFailed:
		if d, ok := ev.Data.(events.ErrorData); ok {
			fmt.Fprintf(w, "\n[failed: %s]\n", d.Message)
		}
	case events.KindTurnCancelled:
		fmt.Fprint(w, "\n[interrupted]\n")
	case events.KindPermissionDecision:
		if d, ok := ev.Data.(events.PermissionDecisionData); ok {
			if !d.Allowed {
				fmt.Fprintf(w, "\n[permission denied by %s]\n", d.By)
			}
		}
	case events.KindModuleFinished:
		if d, ok := ev.Data.(events.ToolCallData); ok && d.Err != "" {
			fmt.Fprintf(w, "\n[module %s.%s error: %s]\n", d.Module, d.Function, d.Err)
		}
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

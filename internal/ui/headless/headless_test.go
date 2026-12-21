package headless

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tempothrone-star/Agent-Go/internal/app"
	"github.com/tempothrone-star/Agent-Go/internal/config"
	"github.com/tempothrone-star/Agent-Go/internal/providers"
)

func TestRunCancelsWhileWaitingForInput(t *testing.T) {
	in, writer := io.Pipe()
	defer in.Close()
	defer writer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, nil, Options{Input: in, JSON: true}) }()

	// A session command is local and confirms the input loop is active.
	if _, err := io.WriteString(writer, "/session cancellation\n"); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want cancellation, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("headless run waited for input after cancellation")
	}
}

func TestBatchReportsFailedTurnsAndContinues(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"incomplete\"}}]}\n\n")
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"complete\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()

	home := t.TempDir()
	cfg := config.Default()
	cfg.Provider = "mock"
	cfg.Providers["mock"] = providers.EndpointSpec{Kind: "openai", BaseURL: server.URL}
	if err := cfg.Save(home); err != nil {
		t.Fatal(err)
	}
	a, err := app.Open(app.Options{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close(context.Background())

	err = Run(context.Background(), a, Options{Input: strings.NewReader("first\nsecond\n"), JSON: true})
	if err == nil || err.Error() != "1 headless turn(s) failed" {
		t.Fatalf("expected a batch failure, got %v", err)
	}
	if count := requests.Load(); count != 2 {
		t.Fatalf("expected both prompts to run, got %d", count)
	}
}

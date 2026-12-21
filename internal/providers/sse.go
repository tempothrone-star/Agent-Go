package providers

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"time"
)

// sseReader incrementally parses text/event-stream bodies. It is a shared
// building block for the OpenAI-compatible, Anthropic and Gemini clients.
// Parsing is streaming (O(bytes)) — no full-body buffering (§9).
type sseReader struct {
	body      io.ReadCloser
	sc        *bufio.Scanner
	done      bool
	remaining int
}

func newSSEReader(body io.ReadCloser) *sseReader {
	sc := bufio.NewScanner(body)
	// Allow long single-line JSON payloads (tool calls, big completions).
	sc.Buffer(make([]byte, 0, 4096), 1<<20)
	return &sseReader{body: body, sc: sc, remaining: 4 << 20}
}

// nextEvent returns the next `data:` payload; io.EOF at stream end.
// Lines that are comments, event: or id: fields are skipped.
func (r *sseReader) nextEvent() ([]byte, error) {
	if r.done {
		return nil, io.EOF
	}
	var data []byte
	for r.sc.Scan() {
		line := r.sc.Bytes()
		r.remaining -= len(line) + 1
		if r.remaining < 0 {
			return nil, errors.New("providers: SSE stream exceeds byte limit")
		}
		if len(line) == 0 {
			if data != nil {
				return data, nil
			}
			continue // event separator with no accumulated data
		}
		if bytes.HasPrefix(line, []byte("data:")) {
			v := bytes.TrimPrefix(line[len("data:"):], []byte(" "))
			if bytes.Equal(bytes.TrimSpace(v), []byte("[DONE]")) {
				r.done = true
				if data != nil {
					return data, nil
				}
				return nil, io.EOF
			}
			if data != nil {
				data = append(data, '\n')
			}
			if len(data)+len(v) > 1<<20 {
				return nil, errors.New("providers: SSE event exceeds byte limit")
			}
			data = append(data, v...)
			continue
		}
		// event:/id:/retry: lines ignored — providers distinguish by payload.
	}
	if err := r.sc.Err(); err != nil {
		return nil, err
	}
	if data != nil {
		return data, nil
	}
	return nil, io.EOF
}

func (r *sseReader) close() error { return r.body.Close() }

// httpPostJSON issues a POST with the given JSON body and returns the
// response; caller must close the body. Context controls cancellation and
// the request deadline (set by the engine).
func httpPostJSON(ctx context.Context, client *http.Client, url, contentType string, body []byte, header map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "text/event-stream, application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return client.Do(req)
}

// newTimeoutClient returns an HTTP client with keep-alive connection
// reuse and a hard response-header timeout. Total duration is governed by
// the caller's context (turn timeout), not by the transport.
func newTimeoutClient(headerTimeout time.Duration) *http.Client {
	if headerTimeout <= 0 {
		headerTimeout = 60 * time.Second
	}
	return &http.Client{
		// Provider credentials must stay on the configured endpoint.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			MaxIdleConns:          8,
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       90 * time.Second,
			ResponseHeaderTimeout: headerTimeout,
		},
		Timeout: 0, // total duration is governed by the caller's context
	}
}

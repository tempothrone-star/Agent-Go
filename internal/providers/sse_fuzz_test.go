package providers

import (
	"io"
	"strings"
	"testing"
)

// FuzzSSEReaderNeverPanics feeds arbitrary byte streams to the SSE
// reader. It must terminate with either an event or an error, never
// panic or loop forever.
func FuzzSSEReaderNeverPanics(f *testing.F) {
	seeds := []string{
		"data: {\"choices\":[]}\n\n",
		"data: [DONE]\n\n",
		": comment\n\ndata: x\n\n",
		"",
		"\n\n\n",
		"data: {broken\n\n",
		"data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\nDATA: x\n\n",
		"data: x",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		r := newSSEReader(io.NopCloser(strings.NewReader(string(data))))
		for i := 0; i < 1000; i++ {
			_, err := r.nextEvent()
			if err != nil {
				return
			}
		}
		t.Fatal("reader did not terminate after 1000 events")
	})
}

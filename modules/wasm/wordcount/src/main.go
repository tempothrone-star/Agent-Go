// Command wordcount is a sandboxed WASI module: JSON on stdin, JSON on
// stdout, no filesystem or network (the host grants none). Build with
// TinyGo (`tinygo build -target wasi`) or upstream Go
// (`GOOS=wasip1 GOARCH=wasm go build`) — see scripts/wasm.sh.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"unicode"
)

type request struct {
	Text string `json:"text"`
}

type response struct {
	Chars       int `json:"chars"`
	Words       int `json:"words"`
	Lines       int `json:"lines"`
	UniqueWords int `json:"unique_words"`
	LongestWord int `json:"longest_word"`
}

func main() {
	var req request
	dec := json.NewDecoder(os.Stdin)
	if err := dec.Decode(&req); err != nil {
		fmt.Fprintln(os.Stderr, "wordcount: invalid JSON input:", err)
		os.Exit(2)
	}
	if len(req.Text) > 64*1024 {
		fmt.Fprintln(os.Stderr, "wordcount: input too large (max 64 KiB)")
		os.Exit(2)
	}

	words := strings.FieldsFunc(req.Text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	seen := make(map[string]struct{}, len(words))
	longest := 0
	for _, w := range words {
		lw := len([]rune(w))
		if lw > longest {
			longest = lw
		}
		seen[strings.ToLower(w)] = struct{}{}
	}
	resp := response{
		Chars:       len([]rune(req.Text)),
		Words:       len(words),
		Lines:       strings.Count(req.Text, "\n") + 1,
		UniqueWords: len(seen),
		LongestWord: longest,
	}
	enc := json.NewEncoder(os.Stdout)
	if err := enc.Encode(resp); err != nil {
		fmt.Fprintln(os.Stderr, "wordcount: encode:", err)
		os.Exit(2)
	}
}

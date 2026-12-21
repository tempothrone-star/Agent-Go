//go:build race

package modules_test

// raceEnabled is true when tests run under -race (the instrumentation
// makes wazero compile the demo WASM module exceed its wall budget).
const raceEnabled = true

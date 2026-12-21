// Package modules implements the utility-module system (§6): native Go
// modules and sandboxed WASM modules (wazero) behind one manifest-driven
// registry with capability declarations, integrity verification, resource
// budgets and explicit enablement. Installed modules cost nothing until
// invoked (lazy init, on-demand instantiation).
package modules

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Manifest is the versioned module descriptor (manifest.json).
type Manifest struct {
	// ID is stable and namespaced, e.g. "text.stats", "math.expr".
	ID   string `json:"id"`
	Name string `json:"name"`
	// Version is semver-ish "MAJOR.MINOR.PATCH" (validated).
	Version string `json:"version"`
	// Kind: "native" (linked into the binary) or "wasm".
	Kind string `json:"kind"`
	// Entry is the wasm artifact path relative to the manifest dir.
	Entry string `json:"entry,omitempty"`
	// ABI for wasm modules: "wasi" (stdin JSON -> stdout JSON).
	ABI string `json:"abi,omitempty"`
	// Capabilities the module declares it needs. The host grants a
	// subset; undeclared needs are never provided. Current host offers no
	// fs/net/exec to any module — caps exist so future hosts can widen
	// safely. ["none"] for pure functions.
	Capabilities []string `json:"capabilities"`
	// Limits bound one invocation.
	Limits ModuleLimits `json:"limits"`
	// SHA256 is the expected hash of the wasm artifact (integrity, §11).
	SHA256 string `json:"sha256,omitempty"`
	// Functions are structured I/O schemas exposed to the model (§6).
	Functions []Function `json:"functions"`
	// Description shown in module management UIs.
	Description string `json:"description,omitempty"`
}

// ModuleLimits bounds a single invocation.
type ModuleLimits struct {
	// MemoryBytes caps wasm linear memory (host-enforced via memory
	// limit pages; ignored for native).
	MemoryBytes int64 `json:"memory_bytes,omitempty"`
	// WallMS caps wall-clock time (host-enforced via context).
	WallMS int64 `json:"wall_ms,omitempty"`
	// MaxOutputBytes caps stdout capture.
	MaxOutputBytes int64 `json:"max_output_bytes,omitempty"`
}

// Function is one callable with a JSON-Schema parameters object.
type Function struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	// Deterministic marks pure functions (safe to memoise; required for
	// native math/text/data utilities).
	Deterministic bool `json:"deterministic,omitempty"`
}

var (
	idRe      = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*$`)
	versionRe = regexp.MustCompile(`^\d+\.\d+\.\d+([-.][0-9A-Za-z.-]+)?$`)
	funcRe    = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// Validate checks manifest invariants. An invalid manifest never loads.
func (m *Manifest) Validate() error {
	if !idRe.MatchString(m.ID) {
		return fmt.Errorf("modules: invalid id %q", m.ID)
	}
	if !versionRe.MatchString(m.Version) {
		return fmt.Errorf("modules: invalid version %q (want semver)", m.Version)
	}
	switch m.Kind {
	case "native", "wasm":
	default:
		return fmt.Errorf("modules: kind must be native|wasm, got %q", m.Kind)
	}
	if m.Kind == "wasm" {
		if m.Entry == "" {
			return fmt.Errorf("modules: wasm module %q needs entry", m.ID)
		}
		if m.ABI == "" {
			m.ABI = "wasi"
		}
		if m.ABI != "wasi" {
			return fmt.Errorf("modules: unsupported abi %q", m.ABI)
		}
		if !filepath.IsLocal(m.Entry) {
			return fmt.Errorf("modules: entry %q must be a relative path inside the module dir", m.Entry)
		}
	}
	for _, c := range m.Capabilities {
		switch c {
		case "none", "fs.read", "net.fetch", "clock":
		default:
			return fmt.Errorf("modules: unknown capability %q", c)
		}
	}
	if len(m.Functions) == 0 {
		return fmt.Errorf("modules: module %q declares no functions", m.ID)
	}
	seen := map[string]bool{}
	for i := range m.Functions {
		f := &m.Functions[i]
		if !funcRe.MatchString(f.Name) {
			return fmt.Errorf("modules: invalid function name %q", f.Name)
		}
		if seen[f.Name] {
			return fmt.Errorf("modules: duplicate function %q", f.Name)
		}
		seen[f.Name] = true
		if len(f.Parameters) == 0 {
			f.Parameters = json.RawMessage(`{"type":"object"}`)
		}
		if !json.Valid(f.Parameters) {
			return fmt.Errorf("modules: function %q has invalid parameters schema", f.Name)
		}
	}
	return nil
}

// LoadManifest reads and validates manifest.json from dir.
func LoadManifest(dir string) (Manifest, string, error) {
	var m Manifest
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return m, "", fmt.Errorf("modules: read manifest in %s: %w", dir, err)
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, "", fmt.Errorf("modules: parse manifest in %s: %w", dir, err)
	}
	if err := m.Validate(); err != nil {
		return m, "", err
	}
	return m, dir, nil
}

// ArtifactPath returns the absolute wasm path for a manifest in dir.
func (m Manifest) ArtifactPath(dir string) string {
	return filepath.Join(dir, m.Entry)
}

// HashFile returns the sha256 hex of a file (integrity checks).
func HashFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// VerifyArtifact checks the on-disk artifact against the manifest hash.
// Empty manifest hash means "not pinned" (allowed only for local dev
// modules; installs should pin).
func (m Manifest) VerifyArtifact(dir string) error {
	if m.Kind != "wasm" || m.SHA256 == "" {
		return nil
	}
	got, err := HashFile(m.ArtifactPath(dir))
	if err != nil {
		return fmt.Errorf("modules: hash %s: %w", m.ID, err)
	}
	if !strings.EqualFold(got, m.SHA256) {
		return fmt.Errorf("modules: integrity check failed for %s: sha256 %s != manifest %s", m.ID, got, m.SHA256)
	}
	return nil
}

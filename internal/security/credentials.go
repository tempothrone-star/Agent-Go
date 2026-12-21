// Package security holds capability enforcement, approval gating, audit
// integration and credential storage. Model output never reaches the
// grant store: only user/config actions call Set/Revoke (§11).
package security

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/zalando/go-keyring"
)

const keyringService = "agentgo"

// CredentialStore abstracts secret storage. The primary backend is the OS
// credential store (Secret Service / Keychain / Credential Manager); a
// 0600 file is the portable fallback with a degraded-security warning.
type CredentialStore interface {
	Get(ref string) (string, error)
	Set(ref, value string) error
	Delete(ref string) error
	// Backend names the active implementation: "keyring" | "file".
	Backend() string
}

// NewCredentialStore returns the best store for this machine: OS keyring
// when usable, otherwise a protected file under home.
func NewCredentialStore(home string) CredentialStore {
	return &compositeStore{home: home}
}

type compositeStore struct {
	home string
	mu   sync.Mutex
	// fileCache memoises the fallback file contents per process.
	fileCache map[string]string
	// backend records which path worked first ("" = undecided).
	backend string
}

func (c *compositeStore) Backend() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.backend != "" {
		return c.backend
	}
	return "file"
}

func (c *compositeStore) Get(ref string) (string, error) {
	// Try OS keyring first unless the file already holds it.
	if v, err := keyring.Get(keyringService, ref); err == nil {
		c.mu.Lock()
		c.backend = "keyring"
		c.mu.Unlock()
		return v, nil
	}
	v, err := c.fileGet(ref)
	if err == nil && v != "" {
		return v, nil
	}
	return "", fmt.Errorf("security: credential %q not found (keyring: %v)", ref, err)
}

func (c *compositeStore) Set(ref, value string) error {
	if err := keyring.Set(keyringService, ref, value); err == nil {
		c.mu.Lock()
		c.backend = "keyring"
		c.mu.Unlock()
		return nil
	}
	return c.fileSet(ref, value)
}

func (c *compositeStore) Delete(ref string) error {
	errK := keyring.Delete(keyringService, ref)
	errF := c.fileSet(ref, "")
	if errK != nil && errF != nil {
		return fmt.Errorf("security: delete credential %q: keyring=%v file=%v", ref, errK, errF)
	}
	return nil
}

func (c *compositeStore) credPath() string {
	return filepath.Join(c.home, "credentials.json")
}

func (c *compositeStore) fileGet(ref string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fileCache == nil {
		c.fileCache = map[string]string{}
		b, err := os.ReadFile(c.credPath())
		if err != nil {
			return "", err
		}
		if err := json.Unmarshal(b, &c.fileCache); err != nil {
			return "", fmt.Errorf("security: credentials file corrupt: %w", err)
		}
	}
	v, ok := c.fileCache[ref]
	if !ok {
		return "", os.ErrNotExist
	}
	return v, nil
}

func (c *compositeStore) fileSet(ref, value string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	all := map[string]string{}
	if b, err := os.ReadFile(c.credPath()); err == nil {
		_ = json.Unmarshal(b, &all)
	}
	if value == "" {
		delete(all, ref)
	} else {
		all[ref] = value
	}
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.home, 0o700); err != nil {
		return err
	}
	tmp := c.credPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, c.credPath()); err != nil {
		return err
	}
	c.fileCache = nil // invalidate
	return nil
}

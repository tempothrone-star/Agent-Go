package providers

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/tempothrone-star/Agent-Go/internal/scheduler"
)

// EndpointSpec describes one configured provider endpoint. It is plain
// data so config files can carry it (see internal/config).
type EndpointSpec struct {
	// Kind selects the wire format: "openai" (also all OpenAI-compatible
	// endpoints), "anthropic", "gemini".
	Kind string `json:"kind"`
	// BaseURL overrides the provider default (required for compatible
	// endpoints such as Ollama/LM Studio/OpenRouter).
	BaseURL string `json:"base_url,omitempty"`
	// APIKeyEnv names an environment variable holding the key.
	APIKeyEnv string `json:"api_key_env,omitempty"`
	// APIKeyRef names a credential-store entry (OS keyring / file
	// fallback). Resolution order: APIKeyEnv, then APIKeyRef.
	APIKeyRef string `json:"api_key_ref,omitempty"`
	// APIKey is a literal key (discouraged; last resort for local setups).
	APIKey string `json:"api_key,omitempty"`
	// Headers are extra static request headers.
	Headers map[string]string `json:"headers,omitempty"`
	// Models advertised for this endpoint (model picker).
	Models []string `json:"models,omitempty"`
	// RequestsPerMinute paces provider attempts within this process. Zero disables it.
	RequestsPerMinute int `json:"requests_per_minute,omitempty"`
	// StreamUsage requests usage in the final stream chunk. nil = default
	// per kind (openai-compatible: true; others: false).
	StreamUsage *bool `json:"stream_usage,omitempty"`
}

// ResolveCredentials resolves a named secret. Implemented by
// internal/security's credential store; injected to avoid an import cycle.
type ResolveCredentials func(ref string) (string, error)

// Registry lazily constructs and caches Provider instances. Construction
// happens on first use (never at startup) and instances are reused —
// connections ride the shared HTTP keep-alive pool (§5, §10).
type Registry struct {
	mu      sync.Mutex
	specs   map[string]EndpointSpec
	resolve ResolveCredentials
	built   map[string]Provider
	defName string
}

// NewRegistry creates an empty registry. resolve may be nil (keys then
// come only from specs/env).
func NewRegistry(resolve ResolveCredentials) *Registry {
	return &Registry{
		specs:   map[string]EndpointSpec{},
		resolve: resolve,
		built:   map[string]Provider{},
	}
}

// SetDefault names the default endpoint.
func (r *Registry) SetDefault(name string) { r.defName = name }

// Default returns the default endpoint name ("" when unset).
func (r *Registry) Default() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.defName
}

// Register validates and stores an endpoint spec. Re-registering a name
// replaces its spec and drops the cached instance (hot reload).
func (r *Registry) Register(name string, spec EndpointSpec) error {
	switch spec.Kind {
	case "openai", "anthropic", "gemini":
	default:
		return fmt.Errorf("providers: unknown kind %q for endpoint %q (want openai|anthropic|gemini)", spec.Kind, name)
	}
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("providers: empty endpoint name")
	}
	if spec.RequestsPerMinute < 0 {
		return fmt.Errorf("providers: requests_per_minute for %q must be non-negative", name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.specs[name] = spec
	delete(r.built, name)
	if r.defName == "" {
		r.defName = name
	}
	return nil
}

// Names returns registered endpoint names, sorted.
func (r *Registry) Names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.specs))
	for n := range r.specs {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Spec returns one endpoint spec.
func (r *Registry) Spec(name string) (EndpointSpec, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.specs[name]
	return s, ok
}

// Get returns a (cached) provider instance, constructing it on first use.
func (r *Registry) Get(name string) (Provider, error) {
	if name == "" {
		name = r.Default()
	}
	r.mu.Lock()
	if p, ok := r.built[name]; ok {
		r.mu.Unlock()
		return p, nil
	}
	spec, ok := r.specs[name]
	r.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("providers: unknown endpoint %q", name)
	}

	key, err := r.apiKey(spec)
	if err != nil {
		return nil, err
	}

	var p Provider
	switch spec.Kind {
	case "openai":
		p = NewOpenAI(name, spec.BaseURL, key, spec.Headers)
	case "anthropic":
		p = NewAnthropic(name, spec.BaseURL, key, spec.Headers)
	case "gemini":
		p = NewGemini(name, spec.BaseURL, key, spec.Headers)
	default:
		return nil, fmt.Errorf("providers: unhandled kind %q", spec.Kind)
	}
	if spec.RequestsPerMinute > 0 {
		p = pacedProvider{Provider: p, requests: scheduler.NewRequestBucket(spec.RequestsPerMinute)}
	}

	r.mu.Lock()
	// Another goroutine may have built it meanwhile; keep first.
	if existing, ok := r.built[name]; ok {
		r.mu.Unlock()
		return existing, nil
	}
	r.built[name] = p
	r.mu.Unlock()
	return p, nil
}

type pacedProvider struct {
	Provider
	requests *scheduler.Bucket
}

func (p pacedProvider) Stream(ctx context.Context, req Request) (Stream, error) {
	if err := p.requests.Wait(ctx, 1); err != nil {
		return nil, err
	}
	return p.Provider.Stream(ctx, req)
}

// apiKey resolves an endpoint's key: literal > env > credential store.
func (r *Registry) apiKey(spec EndpointSpec) (string, error) {
	if spec.APIKey != "" {
		return spec.APIKey, nil
	}
	if spec.APIKeyEnv != "" {
		if v := os.Getenv(spec.APIKeyEnv); v != "" {
			return v, nil
		}
	}
	if spec.APIKeyRef != "" && r.resolve != nil {
		return r.resolve(spec.APIKeyRef)
	}
	// Local endpoints (Ollama, LM Studio) legitimately need no key.
	return "", nil
}

// StreamUsageFor applies the per-kind default for usage-in-stream.
func (r *Registry) StreamUsageFor(name string) bool {
	spec, ok := r.Spec(name)
	if !ok {
		return false
	}
	if spec.StreamUsage != nil {
		return *spec.StreamUsage
	}
	return spec.Kind == "openai"
}

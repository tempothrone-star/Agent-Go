package security

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/tempothrone-star/Agent-Go/internal/config"
	"github.com/tempothrone-star/Agent-Go/internal/storage"
)

// Action is a structured capability request. All matching happens on these
// typed fields — never on concatenated model text (prompt-injection
// resistance, §11).
type Action struct {
	// Kind: "module.invoke" | "memory.write" | "fs.read" | "fs.write" |
	// "net.fetch" | "exec" | "session.delete"
	Kind string
	// Target is the concrete object: module id, file path, URL, ...
	Target string
	// Module/Function identify a module invocation precisely.
	Module   string
	Function string
	Detail   string
}

// String renders the action for logs (not for policy matching).
func (a Action) String() string {
	if a.Target != "" {
		return a.Kind + ":" + a.Target
	}
	return a.Kind
}

// Policy evaluates actions against config-derived grants. Precedence:
// Deny (config) > AutoAllow (config) > approval gate. Model output has no
// path into this struct — only Config.Security feeds it.
type Policy struct {
	mode  string
	deny  []string
	allow []string
}

// NewPolicy builds a policy from validated config.
func NewPolicy(sec config.SecurityConfig) *Policy {
	return &Policy{mode: sec.ApprovalMode, deny: append([]string{}, sec.Deny...), allow: append([]string{}, sec.AutoAllow...)}
}

// Outcome of evaluating one action.
type Outcome int

const (
	// OutcomeDeny: never permitted.
	OutcomeDeny Outcome = iota
	// OutcomeAllow: permitted without asking.
	OutcomeAllow
	// OutcomeAsk: needs user approval before running.
	OutcomeAsk
)

func (o Outcome) String() string {
	switch o {
	case OutcomeAllow:
		return "allow"
	case OutcomeAsk:
		return "ask"
	default:
		return "deny"
	}
}

// Evaluate applies deny > allow > mode heuristics. Patterns are exact
// kind matches with optional ":target" suffix, e.g. "module.invoke:math".
func (p *Policy) Evaluate(a Action) (Outcome, string) {
	spec := a.Kind
	if a.Kind == "module.invoke" && a.Module != "" {
		spec = "module.invoke:" + a.Module
	}
	if matchAny(p.deny, a.Kind, spec) {
		return OutcomeDeny, "matched deny list"
	}
	if matchAny(p.allow, a.Kind, spec) {
		return OutcomeAllow, "matched auto-allow list"
	}
	switch p.mode {
	case "allow":
		return OutcomeAllow, "approval_mode=allow"
	case "deny":
		return OutcomeDeny, "approval_mode=deny"
	default: // prompt
		return OutcomeAsk, "requires approval"
	}
}

func matchAny(patterns []string, kind, spec string) bool {
	for _, pat := range patterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		if pat == kind || pat == spec {
			return true
		}
		// Prefix wildcard: "module.invoke:math.*"
		if strings.HasSuffix(pat, "*") {
			pre := strings.TrimSuffix(pat, "*")
			if strings.HasPrefix(spec, pre) {
				return true
			}
		}
	}
	return false
}

// Decision is the final result of the approval pipeline.
type Decision struct {
	Allowed bool
	Reason  string
	By      string // "policy" | "user" | "approver"
}

// Approver resolves OutcomeAsk actions. Implementations: interactive TUI
// (blocks on user input), deny-all (headless default), allow-all
// (explicit --yes, still audited).
type Approver interface {
	Approve(ctx context.Context, a Action) Decision
}

// DenyAllApprover denies every ask (fail-closed headless default).
type DenyAllApprover struct{}

func (DenyAllApprover) Approve(context.Context, Action) Decision {
	return Decision{Allowed: false, Reason: "approval denied (deny-all approver)", By: "approver"}
}

// AllowAllApprover approves everything asked of it. Used only when the
// operator passes an explicit trust flag; every use is audited.
type AllowAllApprover struct{}

func (AllowAllApprover) Approve(context.Context, Action) Decision {
	return Decision{Allowed: true, Reason: "operator enabled explicit approval override", By: "approver"}
}

// FuncApprover adapts a function (TUI prompt) to the interface.
type FuncApprover func(ctx context.Context, a Action) Decision

// Approve implements Approver.
func (f FuncApprover) Approve(ctx context.Context, a Action) Decision { return f(ctx, a) }

// Gate combines Policy + Approver + audit sink. It is the single choke
// point every sensitive operation passes through.
type Gate struct {
	policy   *Policy
	approver Approver
	audit    *Auditor
	// OnAsk fires (non-blocking, may be nil) when an action needs user
	// approval — used by UIs to surface the request before the approver
	// blocks on user input.
	OnAsk func(a Action)
	mu    sync.Mutex
	// pending supports asynchronous UI approval flows.
	pending map[string]chan Decision
}

// NewGate constructs the enforcement gate.
func NewGate(policy *Policy, approver Approver, audit *Auditor) *Gate {
	if approver == nil {
		approver = DenyAllApprover{}
	}
	return &Gate{
		policy: policy, approver: approver, audit: audit,
		pending: map[string]chan Decision{},
	}
}

// SetApprover swaps the approver (UI attaches an interactive one at
// startup). Concurrent-safe.
func (g *Gate) SetApprover(a Approver) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if a == nil {
		a = DenyAllApprover{}
	}
	g.approver = a
}

// Check evaluates the policy and, when needed, asks the approver. Every
// path produces an audit record when auditing is on.
func (g *Gate) Check(ctx context.Context, actor string, a Action) Decision {
	outcome, reason := g.policy.Evaluate(a)
	var d Decision
	switch outcome {
	case OutcomeAllow:
		d = Decision{Allowed: true, Reason: reason, By: "policy"}
	case OutcomeDeny:
		d = Decision{Allowed: false, Reason: reason, By: "policy"}
	case OutcomeAsk:
		if g.OnAsk != nil {
			g.OnAsk(a)
		}
		g.mu.Lock()
		approver := g.approver
		g.mu.Unlock()
		d = approver.Approve(ctx, a)
	}
	if ctx.Err() != nil {
		d = Decision{Reason: ctx.Err().Error(), By: "policy"}
	}
	if g.audit != nil {
		decision := "deny"
		if d.Allowed {
			decision = "allow"
		}
		if err := g.audit.Record(actor, a.String(), decision, d.Reason); err != nil {
			return Decision{Reason: "permission audit unavailable", By: "policy"}
		}
	}
	return d
}

// Auditor persists security decisions; nil-safe everywhere.
type Auditor struct {
	store *storage.Store
	// OnRecord optionally mirrors records to the event bus (TUI log pane).
	OnRecord func(storage.AuditRecord)
}

// NewAuditor wraps a store (may be nil for tests).
func NewAuditor(s *storage.Store) *Auditor { return &Auditor{store: s} }

// Record writes one audit row.
func (au *Auditor) Record(actor, subject, decision, detail string) error {
	if au == nil {
		return nil
	}
	rec := storage.AuditRecord{
		TS: time.Now().UnixMilli(), Actor: actor, Action: "permission.check",
		Subject: subject, Decision: decision, Detail: detail,
	}
	if au.store != nil {
		if err := au.store.AppendAudit(rec); err != nil {
			return fmt.Errorf("audit write failed (fail-closed for permission paths): %w", err)
		}
	}
	if au.OnRecord != nil {
		au.OnRecord(rec)
	}
	return nil
}

// RecordAction writes an arbitrary audit action (module exec, memory
// change, session deletion).
func (au *Auditor) RecordAction(actor, action, subject, decision, detail string) {
	if au == nil {
		return
	}
	rec := storage.AuditRecord{
		TS: time.Now().UnixMilli(), Actor: actor, Action: action,
		Subject: subject, Decision: decision, Detail: detail,
	}
	if au.store != nil {
		_ = au.store.AppendAudit(rec)
	}
	if au.OnRecord != nil {
		au.OnRecord(rec)
	}
}

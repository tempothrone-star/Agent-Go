package security

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/tempothrone-star/Agent-Go/internal/config"
	"github.com/tempothrone-star/Agent-Go/internal/storage"
)

func policy(sec config.SecurityConfig) *Policy { return NewPolicy(sec) }

func TestPolicyPrecedence(t *testing.T) {
	p := policy(config.SecurityConfig{
		ApprovalMode: "prompt",
		Deny:         []string{"exec"},
		AutoAllow:    []string{"module.invoke:math"},
	})
	cases := []struct {
		name string
		act  Action
		want Outcome
	}{
		{"deny wins", Action{Kind: "exec", Target: "rm -rf"}, OutcomeDeny},
		{"auto-allow beats prompt", Action{Kind: "module.invoke", Module: "math"}, OutcomeAllow},
		{"prompt otherwise", Action{Kind: "fs.read", Target: "/etc/passwd"}, OutcomeAsk},
		{"deny pattern with target", Action{Kind: "fs.write", Target: "x"}, OutcomeAsk},
	}
	// add fs.write to deny for last case
	p2 := policy(config.SecurityConfig{ApprovalMode: "prompt", Deny: []string{"fs.write"}})
	for _, tc := range cases[:3] {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := p.Evaluate(tc.act)
			if got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
	got, _ := p2.Evaluate(Action{Kind: "fs.write", Target: "x"})
	if got != OutcomeDeny {
		t.Fatalf("deny list: got %v", got)
	}
	// mode=allow allows everything not denied
	p3 := policy(config.SecurityConfig{ApprovalMode: "allow", Deny: []string{"exec"}})
	if got, _ := p3.Evaluate(Action{Kind: "net.fetch"}); got != OutcomeAllow {
		t.Fatalf("allow mode: got %v", got)
	}
	if got, _ := p3.Evaluate(Action{Kind: "exec"}); got != OutcomeDeny {
		t.Fatalf("deny beats allow mode: got %v", got)
	}
	// mode=deny denies non-listed
	p4 := policy(config.SecurityConfig{ApprovalMode: "deny", AutoAllow: []string{"module.invoke:math"}})
	if got, _ := p4.Evaluate(Action{Kind: "module.invoke", Module: "math"}); got != OutcomeAllow {
		t.Fatalf("auto-allow beats deny mode: got %v", got)
	}
	if got, _ := p4.Evaluate(Action{Kind: "module.invoke", Module: "text"}); got != OutcomeDeny {
		t.Fatalf("deny mode: got %v", got)
	}
}

func TestGateApprovers(t *testing.T) {
	ctx := context.Background()
	p := policy(config.SecurityConfig{ApprovalMode: "prompt"})

	// Prompt with no approver → deny (headless default, §11).
	g := NewGate(p, nil, nil)
	d := g.Check(ctx, "model", Action{Kind: "exec", Target: "ls"})
	if d.Allowed {
		t.Fatal("nil approver must deny prompt outcomes")
	}

	// Explicit approver decides prompt outcomes.
	g.SetApprover(FuncApprover(func(ctx context.Context, a Action) Decision {
		return Decision{Allowed: true, By: "approver", Reason: "test"}
	}))
	d = g.Check(ctx, "model", Action{Kind: "exec", Target: "ls"})
	if !d.Allowed || d.By != "approver" {
		t.Fatalf("approver decision lost: %+v", d)
	}

	// Deny-listed actions never reach the approver.
	g.SetApprover(AllowAllApprover{})
	p2 := policy(config.SecurityConfig{ApprovalMode: "prompt", Deny: []string{"exec"}})
	g2 := NewGate(p2, AllowAllApprover{}, nil)
	d = g2.Check(ctx, "model", Action{Kind: "exec", Target: "ls"})
	if d.Allowed {
		t.Fatal("deny list must override approver")
	}
}

func TestAuditorPersists(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	au := NewAuditor(store)
	au.RecordAction("model", "permission.check", "exec:ls", "deny", "matched deny list")

	rows, err := store.DB().Query("SELECT actor, action, subject, decision FROM audit ORDER BY id DESC LIMIT 1")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatal("no audit row written")
	}
	var actor, action, subject, decision string
	if err := rows.Scan(&actor, &action, &subject, &decision); err != nil {
		t.Fatal(err)
	}
	if actor != "model" || action != "permission.check" || decision != "deny" {
		t.Fatalf("unexpected row: %s %s %s %s", actor, action, subject, decision)
	}
}

// Command agentgo is the Agent-Go binary: one process, three optional
// front-ends (TUI, headless, desktop GUI) over the same core (D1).
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/tempothrone-star/Agent-Go/internal/app"
	"github.com/tempothrone-star/Agent-Go/internal/config"
	"github.com/tempothrone-star/Agent-Go/internal/memory"
	"github.com/tempothrone-star/Agent-Go/internal/security"
	"github.com/tempothrone-star/Agent-Go/internal/ui/gui"
	"github.com/tempothrone-star/Agent-Go/internal/ui/headless"
	"github.com/tempothrone-star/Agent-Go/internal/ui/tui"
)

const version = "0.2.0"

func main() {
	if len(os.Args) < 2 {
		runChat(os.Args[1:])
		return
	}
	switch os.Args[1] {
	case "chat", "tui":
		runChat(os.Args[2:])
	case "headless":
		runHeadless(os.Args[2:])
	case "gui":
		runGUI(os.Args[2:])
	case "modules":
		runModules(os.Args[2:])
	case "memory":
		runMemory(os.Args[2:])
	case "sessions":
		runSessions(os.Args[2:])
	case "credentials":
		runCredentials(os.Args[2:])
	case "doctor":
		runDoctor(os.Args[2:])
	case "version", "--version", "-v":
		fmt.Println("agentgo", version)
	case "help", "--help", "-h":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Print(`agentgo — resource-efficient local AI agent

Usage:
  agentgo                     interactive terminal UI (default)
  agentgo chat                terminal UI
  agentgo headless [flags]    no UI: stdin/stdout scripting
      -p, --prompt TEXT       one-shot prompt (else read stdin lines)
      --session ID            continue a session
      --model PROVIDER:MODEL  override model for this run
      --json                  NDJSON event stream
      --approval MODE         prompt|deny|allow (permission policy)
  agentgo gui                 desktop GUI (requires display)
  agentgo modules list|enable|disable ID
  agentgo memory list|search Q|add TEXT|forget ID|import FILE|export
  agentgo sessions list|delete ID
  agentgo credentials set REF  (reads secret from stdin)
  agentgo doctor              environment diagnostics
  agentgo version

Environment:
  AGENTGO_HOME       data directory (default ~/.agentgo)
  AGENTGO_WASM_DIR   extra wasm module scan dir
`)
}

// globalFlags shared by interactive commands.
type globalFlags struct {
	home     string
	approval string
	model    string
	provider string
}

func (g *globalFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&g.home, "home", "", "data directory (default $AGENTGO_HOME or ~/.agentgo)")
	fs.StringVar(&g.approval, "approval", "", "permission mode: prompt|deny|allow")
	fs.StringVar(&g.model, "model", "", "model override (name)")
	fs.StringVar(&g.provider, "provider", "", "provider override (endpoint name)")
}

func openApp(g globalFlags) (*app.App, context.Context, error) {
	a, err := app.Open(app.Options{Home: g.home, ApprovalMode: g.approval, StartMonitor: true})
	if err != nil {
		return nil, nil, err
	}
	// The returned context is cancelled by SIGINT/SIGTERM; the signal
	// registration lives for the process lifetime (CLI exits anyway).
	ctx, _ := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	return a, ctx, nil
}

func runChat(args []string) {
	fs := flag.NewFlagSet("chat", flag.ExitOnError)
	var g globalFlags
	g.register(fs)
	_ = fs.Parse(args)

	a, ctx, err := openApp(g)
	if err != nil {
		fatal(err)
	}
	defer a.Close(context.Background())
	_ = ctx
	if err := tui.Run(a); err != nil {
		fatal(err)
	}
}

func runHeadless(args []string) {
	fs := flag.NewFlagSet("headless", flag.ExitOnError)
	var g globalFlags
	g.register(fs)
	prompt := fs.String("p", "", "one-shot prompt")
	promptLong := fs.String("prompt", "", "one-shot prompt")
	session := fs.String("session", "", "session id")
	jsonOut := fs.Bool("json", false, "NDJSON events")
	_ = fs.Parse(args)

	a, ctx, err := openApp(g)
	if err != nil {
		fatal(err)
	}
	defer a.Close(context.Background())

	p := *prompt
	if *promptLong != "" {
		p = *promptLong
	}
	err = headless.Run(ctx, a, headless.Options{
		Prompt:    p,
		SessionID: *session,
		Model:     g.model,
		Provider:  g.provider,
		JSON:      *jsonOut,
	})
	if err != nil {
		fatal(err)
	}
}

func runGUI(args []string) {
	fs := flag.NewFlagSet("gui", flag.ExitOnError)
	var g globalFlags
	g.register(fs)
	_ = fs.Parse(args)

	a, _, err := openApp(g)
	if err != nil {
		fatal(err)
	}
	defer a.Close(context.Background())
	if err := gui.Run(a); err != nil {
		fatal(err)
	}
}

func runModules(args []string) {
	if len(args) < 1 {
		args = []string{"list"}
	}
	fs := flag.NewFlagSet("modules", flag.ExitOnError)
	var g globalFlags
	g.register(fs)
	_ = fs.Parse(args)
	rest := fs.Args()

	a, _, err := openApp(g)
	if err != nil {
		fatal(err)
	}
	defer a.Close(context.Background())

	cmd := "list"
	if len(rest) > 0 {
		cmd = rest[0]
	}
	switch cmd {
	case "list":
		for _, m := range a.Modules.List() {
			state := "off"
			if m.Enabled {
				state = "on"
			}
			extra := ""
			if m.Broken != "" {
				extra = " BROKEN: " + m.Broken
			}
			fmt.Printf("%-28s v%-8s %-6s %-8s funcs=%s%s\n",
				m.ID, m.Version, state, m.Kind, strings.Join(m.Functions, ","), extra)
		}
	case "enable", "disable":
		if len(rest) < 2 {
			fatal(fmt.Errorf("usage: modules %s <id>", cmd))
		}
		if err := a.Modules.SetEnabled(rest[1], cmd == "enable"); err != nil {
			fatal(err)
		}
		if a.Auditor != nil {
			a.Auditor.RecordAction("user", "module.toggle", rest[1], cmd, "")
		}
		fmt.Printf("%s %s\n", rest[1], cmd+"d")
	default:
		fatal(fmt.Errorf("unknown modules command %q", cmd))
	}
}

func runMemory(args []string) {
	fs := flag.NewFlagSet("memory", flag.ExitOnError)
	var g globalFlags
	g.register(fs)
	_ = fs.Parse(args)
	rest := fs.Args()

	a, _, err := openApp(g)
	if err != nil {
		fatal(err)
	}
	defer a.Close(context.Background())

	cmd := "list"
	if len(rest) > 0 {
		cmd = rest[0]
	}
	switch cmd {
	case "list":
		entries, err := a.Memory.Inspect("", 100, 0)
		if err != nil {
			fatal(err)
		}
		for _, e := range entries {
			fmt.Printf("#%-4d %-11s %-10s %s\n", e.ID, e.Kind, e.Provenance, e.Content)
		}
	case "search":
		if len(rest) < 2 {
			fatal(fmt.Errorf("usage: memory search <query>"))
		}
		entries, err := a.Memory.Recall(strings.Join(rest[1:], " "), 20)
		if err != nil {
			fatal(err)
		}
		for _, e := range entries {
			fmt.Printf("#%-4d %-11s %-10s %s\n", e.ID, e.Kind, e.Provenance, e.Content)
		}
	case "add":
		if len(rest) < 2 {
			fatal(fmt.Errorf("usage: memory add <text> [--kind preference|fact|episode|instruction]"))
		}
		kind := "fact"
		text := rest[1:]
		if len(text) > 2 && text[len(text)-2] == "--kind" {
			kind = text[len(text)-1]
			text = text[:len(text)-2]
		}
		id, err := a.Memory.Remember(strings.Join(text, " "), memory.RememberOptions{
			Kind: kind, Provenance: "owner", Origin: "cli",
		})
		if err != nil {
			fatal(err)
		}
		if a.Auditor != nil {
			a.Auditor.RecordAction("user", "memory.add", fmt.Sprintf("#%d", id), "allow", kind)
		}
		fmt.Printf("stored #%d\n", id)
	case "forget":
		if len(rest) < 2 {
			fatal(fmt.Errorf("usage: memory forget <id>"))
		}
		var id int64
		fmt.Sscanf(rest[1], "%d", &id)
		if err := a.Memory.Forget(id); err != nil {
			fatal(err)
		}
		if a.Auditor != nil {
			a.Auditor.RecordAction("user", "memory.forget", fmt.Sprintf("#%d", id), "allow", "")
		}
		fmt.Println("forgotten")
	case "import":
		if len(rest) != 2 {
			fatal(fmt.Errorf("usage: memory import <file>"))
		}
		file, err := os.Open(rest[1])
		if err != nil {
			fatal(err)
		}
		count, err := a.Memory.Import(file)
		_ = file.Close()
		if err != nil {
			fatal(err)
		}
		a.Auditor.RecordAction("user", "memory.import", "memories", "allow", fmt.Sprint(count))
		fmt.Printf("imported %d entries\n", count)
	case "export":
		entries, err := a.Memory.Export(10000)
		if err != nil {
			fatal(err)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(entries)
	default:
		fatal(fmt.Errorf("unknown memory command %q", cmd))
	}
}

func runSessions(args []string) {
	fs := flag.NewFlagSet("sessions", flag.ExitOnError)
	var g globalFlags
	g.register(fs)
	_ = fs.Parse(args)
	rest := fs.Args()

	a, _, err := openApp(g)
	if err != nil {
		fatal(err)
	}
	defer a.Close(context.Background())

	cmd := "list"
	if len(rest) > 0 {
		cmd = rest[0]
	}
	switch cmd {
	case "list":
		list, err := a.Store.ListSessions(50, true)
		if err != nil {
			fatal(err)
		}
		for _, s := range list {
			n, _ := a.Store.CountMessages(s.ID)
			fmt.Printf("%s  %-40s %s  msgs=%d\n", s.ID[:min(8, len(s.ID))],
				trunc(s.Title, 40), time.UnixMilli(s.UpdatedAt).Format("2006-01-02 15:04"), n)
		}
	case "delete":
		if len(rest) < 2 {
			fatal(fmt.Errorf("usage: sessions delete <id-prefix>"))
		}
		list, err := a.Store.ListSessions(500, true)
		if err != nil {
			fatal(err)
		}
		matched := ""
		for _, s := range list {
			if strings.HasPrefix(s.ID, rest[1]) {
				matched = s.ID
				break
			}
		}
		if matched == "" {
			fatal(fmt.Errorf("no session matching %q", rest[1]))
		}
		if err := a.Store.DeleteSession(matched); err != nil {
			fatal(err)
		}
		if a.Auditor != nil {
			a.Auditor.RecordAction("user", "session.delete", matched, "allow", "")
		}
		fmt.Println("deleted", matched[:min(8, len(matched))])
	default:
		fatal(fmt.Errorf("unknown sessions command %q", cmd))
	}
}

func runCredentials(args []string) {
	fs := flag.NewFlagSet("credentials", flag.ExitOnError)
	var g globalFlags
	g.register(fs)
	_ = fs.Parse(args)
	rest := fs.Args()

	if len(rest) < 2 || rest[0] != "set" {
		fatal(fmt.Errorf("usage: credentials set <ref>  (secret read from stdin)"))
	}
	home := g.home
	if home == "" {
		var err error
		home, err = config.Home()
		if err != nil {
			fatal(err)
		}
	}
	creds := security.NewCredentialStore(home)
	fmt.Fprintf(os.Stderr, "reading secret for %q from stdin (backend: %s)…\n", rest[1], creds.Backend())
	sc := bufio.NewScanner(os.Stdin)
	sc.Scan()
	secret := strings.TrimSpace(sc.Text())
	if secret == "" {
		fatal(fmt.Errorf("empty secret"))
	}
	if err := creds.Set(rest[1], secret); err != nil {
		fatal(err)
	}
	fmt.Println("stored")
}

func runDoctor(args []string) {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	var g globalFlags
	g.register(fs)
	_ = fs.Parse(args)

	a, err := app.Open(app.Options{Home: g.home, StartMonitor: false})
	if err != nil {
		fmt.Println("✗ open app:", err)
		os.Exit(1)
	}
	defer a.Close(context.Background())

	ok := func(cond bool, label string) string {
		if cond {
			return "✓ " + label
		}
		return "✗ " + label
	}
	fmt.Println("agentgo doctor")
	fmt.Println(" ", ok(true, "go toolchain: "+runtime.Version()))
	fmt.Println("  data dir:", a.Home)
	fmt.Println(" ", ok(a.Store != nil, fmt.Sprintf("database: %s (fts5=%v)", a.Store.Path(), a.Store.HasFTS())))
	fmt.Println(" ", ok(true, "credential backend: "+a.Creds.Backend()))
	fmt.Println(" ", ok(len(a.Providers.Names()) > 0,
		fmt.Sprintf("providers configured: %s (default %s)", strings.Join(a.Providers.Names(), ","), a.Providers.Default())))
	for _, n := range a.Providers.Names() {
		spec, _ := a.Providers.Spec(n)
		key := spec.APIKeyEnv
		if key == "" {
			key = spec.APIKeyRef
		}
		_, perr := a.Providers.Get(n)
		status := "lazy-ok"
		if key != "" && perr != nil {
			status = "no key yet"
		}
		fmt.Printf("    %-12s %-8s %s\n", n, spec.Kind, status)
	}
	native := 0
	wasm := 0
	for _, m := range a.Modules.List() {
		if m.Kind == "native" {
			native++
		} else {
			wasm++
		}
	}
	fmt.Println(" ", ok(true, fmt.Sprintf("modules: %d native, %d wasm (wasm dir home/modules)", native, wasm)))
	fmt.Println(" ", ok(a.Cfg.Security.ApprovalMode == "prompt" || a.Cfg.Security.ApprovalMode == "deny" || a.Cfg.Security.ApprovalMode == "allow",
		"approval mode: "+a.Cfg.Security.ApprovalMode))
	fmt.Println("  deny list:", strings.Join(a.Cfg.Security.Deny, ", "))
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

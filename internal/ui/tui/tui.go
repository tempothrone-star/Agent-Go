// Package tui implements the Bubble Tea terminal interface: streaming
// chat, session navigation, module management, resource dashboard, audit
// log, model switching and light/dark themes. It is a pure presentation
// layer — all state lives in the core (§3).
package tui

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/tempothrone-star/Agent-Go/internal/app"
	"github.com/tempothrone-star/Agent-Go/internal/core"
	"github.com/tempothrone-star/Agent-Go/internal/events"
	"github.com/tempothrone-star/Agent-Go/internal/modules"
	"github.com/tempothrone-star/Agent-Go/internal/security"
	"github.com/tempothrone-star/Agent-Go/internal/storage"
)

type view int

const (
	viewChat view = iota
	viewSessions
	viewModules
	viewResources
	viewAudit
	viewMemory
)

// hooks shares mutable references across the value-copied tea models.
type hooks struct {
	program *tea.Program
}

// Model is the root tea model.
type Model struct {
	app   *app.App
	hooks *hooks

	// approvalReply carries the pending permission decision.
	approvalReply chan security.Decision

	input  textinput.Model
	vp     viewport.Model
	width  int
	height int

	view       view
	session    string
	transcript []string
	streaming  *strings.Builder
	streamOn   bool

	// overrides for next turn
	model, provider string

	// async results
	turnRunning bool

	// list state
	sessions []storage.Session
	modules  []modules.Info
	audit    []storage.AuditRecord
	memory   []storage.MemoryEntry
	cursor   int

	// permission overlay
	pending *events.PermissionRequestData

	sub       <-chan events.Event
	cancelSub func()

	status   string
	errLine  string
	theme    theme
	quitting bool

	// turn history for input recall
	history []string
	histIdx int
}

type theme struct {
	name      string
	primary   lipgloss.Style
	secondary lipgloss.Style
	dim       lipgloss.Style
	err       lipgloss.Style
	bubble    lipgloss.Style
	border    lipgloss.Style
}

func themeFor(name string) theme {
	if name == "light" {
		return theme{
			name:      "light",
			primary:   lipgloss.NewStyle().Foreground(lipgloss.Color("27")).Bold(true),
			secondary: lipgloss.NewStyle().Foreground(lipgloss.Color("30")),
			dim:       lipgloss.NewStyle().Foreground(lipgloss.Color("244")),
			err:       lipgloss.NewStyle().Foreground(lipgloss.Color("160")).Bold(true),
			bubble:    lipgloss.NewStyle().Foreground(lipgloss.Color("28")),
			border:    lipgloss.NewStyle().Foreground(lipgloss.Color("240")),
		}
	}
	return theme{
		name:      "dark",
		primary:   lipgloss.NewStyle().Foreground(lipgloss.Color("81")).Bold(true),
		secondary: lipgloss.NewStyle().Foreground(lipgloss.Color("114")),
		dim:       lipgloss.NewStyle().Foreground(lipgloss.Color("241")),
		err:       lipgloss.NewStyle().Foreground(lipgloss.Color("203")).Bold(true),
		bubble:    lipgloss.NewStyle().Foreground(lipgloss.Color("170")),
		border:    lipgloss.NewStyle().Foreground(lipgloss.Color("238")),
	}
}

type eventMsg struct{ ev events.Event }
type turnDoneMsg struct{ res core.TurnResult }
type errMsg struct{ err error }

// New builds the model. Call Run to start.
func New(a *app.App) Model {
	ti := textinput.New()
	ti.Placeholder = "message… (/help for commands)"
	ti.Focus()
	ti.CharLimit = 8192
	ti.Width = 60

	vp := viewport.New(80, 20)

	sub, cancel := a.Bus.Subscribe("tui", 512)
	h := &hooks{}
	m := Model{
		app: a, hooks: h, input: ti, vp: vp,
		sub: sub, cancelSub: cancel,
		theme:     themeFor(a.Cfg.Theme),
		status:    "ready",
		histIdx:   -1,
		streaming: new(strings.Builder),
	}
	// Interactive approval: publish request, block on user decision.
	a.SetApprover(security.FuncApprover(func(ctx context.Context, act security.Action) security.Decision {
		dec := make(chan security.Decision, 1)
		if h.program == nil {
			return security.Decision{Allowed: false, Reason: "no UI attached", By: "approver"}
		}
		h.program.Send(askMsg{action: act, reply: dec})
		select {
		case d := <-dec:
			return d
		case <-ctx.Done():
			return security.Decision{Allowed: false, Reason: "cancelled", By: "approver"}
		}
	}))

	return m
}

type askMsg struct {
	action security.Action
	reply  chan security.Decision
}

// Init subscribes to events and starts the first read.
func (m Model) Init() tea.Cmd {
	return m.readEvent()
}

func (m Model) readEvent() tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-m.sub
		if !ok {
			return nil
		}
		return eventMsg{ev: ev}
	}
}

// Update is the single message loop.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.vp.Width = msg.Width - 2
		m.vp.Height = msg.Height - 6
		m.input.Width = msg.Width - 4
		m.refreshViewport()
		return m, nil

	case eventMsg:
		return m.handleEvent(msg.ev)

	case askMsg:
		m.pending = &events.PermissionRequestData{
			RequestID: fmt.Sprintf("%p", &msg.reply),
			Action:    msg.action.String(),
			Detail:    msg.action.Detail,
			Module:    msg.action.Module,
		}
		m.approvalReply = msg.reply
		m.refreshViewport()
		return m, nil

	case turnDoneMsg:
		m.turnRunning = false
		m.pending = nil
		m.approvalReply = nil
		if msg.res.Output != "" {
			m.appendTranscript(m.theme.bubble.Render("agent") + m.wrap(msg.res.Output))
		}
		m.streaming.Reset()
		if m.session == "" && msg.res.SessionID != "" {
			m.session = msg.res.SessionID
		}
		if msg.res.Err != nil {
			m.errLine = m.theme.err.Render("error: " + terminalText(msg.res.Err.Error()))
		} else if msg.res.Cancelled {
			m.errLine = m.theme.dim.Render("interrupted")
		} else {
			m.status = fmt.Sprintf("%d in / %d out tokens · %d iters · %s",
				msg.res.PromptTokens, msg.res.CompletionTokens,
				msg.res.Iterations, msg.res.Duration.Round(time.Millisecond))
			m.errLine = ""
		}
		m.streamOn = false
		m.refreshViewport()
		return m, nil

	case errMsg:
		m.errLine = m.theme.err.Render(terminalText(msg.err.Error()))
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	m.vp, _ = m.vp.Update(msg)
	return m, cmd
}

func (m Model) handleEvent(ev events.Event) (tea.Model, tea.Cmd) {
	switch ev.Kind {
	case events.KindTextDelta:
		if d, ok := ev.Data.(events.TextDelta); ok && m.turnRunning {
			m.streaming.WriteString(d.Text)
			m.streamOn = true
			m.renderStream()
		}
	case events.KindTurnStarted:
		m.turnRunning = true
		m.streaming.Reset()
		m.session = ev.SessionID
		m.status = "streaming…"
		m.refreshViewport()
	case events.KindModuleStarted:
		if d, ok := ev.Data.(events.ToolCallData); ok {
			m.transcript = append(m.transcript,
				m.theme.dim.Render(fmt.Sprintf("⚙ %s.%s…", d.Module, d.Function)))
			m.refreshViewport()
		}
	case events.KindSessionChanged, events.KindSessionCreated, events.KindModelChanged:
		m.refreshViewport()
	case events.KindResourceSample:
		if m.view == viewResources {
			m.refreshViewport()
		}
	}
	return m, m.readEvent()
}

// renderStream updates the viewport with committed + live text.
func (m *Model) renderStream() {
	var b strings.Builder
	for _, l := range m.transcript {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	if m.streamOn {
		b.WriteString(m.theme.bubble.Render("agent"))
		b.WriteString(m.wrap(m.streaming.String()))
	}
	m.vp.SetContent(b.String())
	m.vp.GotoBottom()
}

func (m *Model) refreshViewport() {
	switch m.view {
	case viewChat:
		m.renderStream()
	case viewSessions:
		m.vp.SetContent(m.renderSessions())
	case viewModules:
		m.vp.SetContent(m.renderModules())
	case viewResources:
		m.vp.SetContent(m.renderResources())
	case viewAudit:
		m.vp.SetContent(m.renderAudit())
	case viewMemory:
		m.vp.SetContent(m.renderMemory())
	}
	m.vp.GotoBottom()
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Permission overlay takes priority.
	if m.pending != nil {
		switch msg.String() {
		case "y", "Y":
			m.resolveApproval(true)
			return m, nil
		case "n", "N", "esc":
			m.resolveApproval(false)
			return m, nil
		}
		return m, nil
	}

	switch msg.String() {
	case "ctrl+c":
		if m.turnRunning {
			m.app.Engine.InterruptAll()
			m.status = "interrupting…"
			return m, nil
		}
		m.quitting = true
		return m, tea.Quit
	case "esc":
		if m.view != viewChat {
			m.view = viewChat
			m.refreshViewport()
		}
		return m, nil
	case "tab":
		m.view = (m.view + 1) % 6
		if m.view == viewSessions {
			m.sessions, _ = m.app.Store.ListSessions(50, false)
		}
		if m.view == viewModules {
			m.modules = m.app.Modules.List()
		}
		if m.view == viewAudit {
			m.audit, _ = m.app.Store.ListAudit(100)
		}
		if m.view == viewMemory {
			m.memory, _ = m.app.Memory.Inspect("", 100, 0)
		}
		m.cursor = 0
		m.refreshViewport()
		return m, nil
	case "up", "down":
		if m.view != viewChat {
			delta := 1
			if msg.String() == "up" {
				delta = -1
			}
			m.cursor += delta
			if m.cursor < 0 {
				m.cursor = 0
			}
			max := 0
			switch m.view {
			case viewSessions:
				max = len(m.sessions) - 1
			case viewModules:
				max = len(m.modules) - 1
			case viewAudit:
				max = len(m.audit) - 1
			case viewMemory:
				max = len(m.memory) - 1
			}
			if m.cursor > max && max >= 0 {
				m.cursor = max
			}
			return m, nil
		}
		// input history recall
		if msg.String() == "up" && len(m.history) > 0 {
			if m.histIdx < 0 {
				m.histIdx = len(m.history) - 1
			} else if m.histIdx > 0 {
				m.histIdx--
			}
			m.input.SetValue(m.history[m.histIdx])
		}
		if msg.String() == "down" && m.histIdx >= 0 {
			m.histIdx++
			if m.histIdx >= len(m.history) {
				m.histIdx = -1
				m.input.SetValue("")
			} else {
				m.input.SetValue(m.history[m.histIdx])
			}
		}
		return m, nil
	case "enter":
		if m.view != viewChat {
			return m.activateCursor()
		}
		return m.submit()
	}

	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m *Model) resolveApproval(allowed bool) {
	if m.approvalReply != nil {
		d := security.Decision{Allowed: allowed, By: "user"}
		if allowed {
			d.Reason = "user approved in TUI"
		} else {
			d.Reason = "user denied in TUI"
		}
		select {
		case m.approvalReply <- d:
		default:
		}
		m.approvalReply = nil
	}
	m.pending = nil
	m.refreshViewport()
}

// submit handles slash commands and message sending.
func (m Model) submit() (tea.Model, tea.Cmd) {
	val := strings.TrimSpace(m.input.Value())
	if val == "" {
		return m, nil
	}
	m.input.SetValue("")
	m.histIdx = -1

	if strings.HasPrefix(val, "/") {
		return m.runCommand(val)
	}

	if m.turnRunning {
		m.errLine = m.theme.err.Render("a turn is already running (ctrl+c to interrupt)")
		return m, nil
	}
	if len(m.history) >= 100 {
		m.history = m.history[1:]
	}
	m.history = append(m.history, val)
	m.appendTranscript(m.theme.primary.Render("you") + "  " + terminalText(val))
	m.turnRunning = true
	m.refreshViewport()
	input, session := val, m.session
	cmd := func() tea.Msg {
		res := m.app.Engine.RunTurn(context.Background(), core.TurnRequest{
			SessionID: session, Input: input, Model: m.model, Provider: m.provider,
		})
		return turnDoneMsg{res: res}
	}
	return m, cmd
}

func (m Model) runCommand(cmd string) (tea.Model, tea.Cmd) {
	parts := strings.Fields(cmd)
	switch parts[0] {
	case "/quit", "/exit":
		m.quitting = true
		return m, tea.Quit
	case "/help":
		m.transcript = append(m.transcript, m.theme.dim.Render(
			"commands: /new /model <prov:model> /sessions /modules /resources /audit /memory /theme /clear /quit · tab=view · esc=back · ctrl+c=interrupt"))
		m.refreshViewport()
		return m, nil
	case "/new":
		if m.turnRunning {
			return m, nil
		}
		m.session = ""
		m.transcript = nil
		m.streaming.Reset()
		m.status = "new session"
		m.refreshViewport()
		return m, nil
	case "/clear":
		m.transcript = nil
		m.streaming.Reset()
		m.refreshViewport()
		return m, nil
	case "/model":
		if len(parts) >= 2 {
			prov, model := "", parts[1]
			if i := strings.IndexByte(parts[1], ':'); i > 0 {
				prov, model = parts[1][:i], parts[1][i+1:]
			}
			m.model, m.provider = model, prov
			m.status = "model → " + parts[1]
		} else {
			m.status = "current: " + m.providerDisplay()
		}
		return m, nil
	case "/sessions":
		m.view = viewSessions
		m.sessions, _ = m.app.Store.ListSessions(50, false)
		m.refreshViewport()
		return m, nil
	case "/modules":
		m.view = viewModules
		m.modules = m.app.Modules.List()
		m.refreshViewport()
		return m, nil
	case "/resources":
		m.view = viewResources
		m.refreshViewport()
		return m, nil
	case "/audit":
		m.view = viewAudit
		m.audit, _ = m.app.Store.ListAudit(100)
		m.refreshViewport()
		return m, nil
	case "/memory":
		m.view = viewMemory
		m.memory, _ = m.app.Memory.Inspect("", 100, 0)
		m.refreshViewport()
		return m, nil
	case "/theme":
		if m.theme.name == "dark" {
			m.theme = themeFor("light")
		} else {
			m.theme = themeFor("dark")
		}
		cfg := *m.app.Cfg
		cfg.Theme = m.theme.name
		if err := cfg.Save(m.app.Home); err != nil {
			m.errLine = m.theme.err.Render(terminalText(err.Error()))
		}
		m.refreshViewport()
		return m, nil
	case "/select":
		// /select <n> activates the cursor row in list views
		return m.activateCursor()
	}
	m.errLine = m.theme.err.Render("unknown command: " + parts[0])
	return m, nil
}

// activateCursor handles Enter-like selection in list views.
func (m Model) activateCursor() (tea.Model, tea.Cmd) {
	switch m.view {
	case viewSessions:
		if !m.turnRunning && m.cursor >= 0 && m.cursor < len(m.sessions) {
			session := m.sessions[m.cursor]
			messages, err := m.app.Store.Messages(session.ID, 100, -1, true)
			if err != nil {
				m.errLine = m.theme.err.Render(terminalText(err.Error()))
				return m, nil
			}
			m.session = session.ID
			m.provider, m.model = session.Provider, session.Model
			m.transcript = nil
			for _, message := range messages {
				if message.Role == "user" || (message.Role == "assistant" && message.ToolCallID == "") {
					m.appendTranscript(message.Role + " " + m.wrap(message.Content))
				}
			}
			m.streaming.Reset()
			m.status = "session → " + m.sessionTitle(m.sessions[m.cursor])
			m.view = viewChat
			m.refreshViewport()
		}
	case viewModules:
		if m.cursor >= 0 && m.cursor < len(m.modules) {
			info := m.modules[m.cursor]
			err := m.app.Modules.SetEnabled(info.ID, !info.Enabled)
			if err != nil {
				m.errLine = m.theme.err.Render(terminalText(err.Error()))
			} else {
				decision := "enabled"
				if !info.Enabled {
					decision = "disabled"
				}
				if m.app.Auditor != nil {
					m.app.Auditor.RecordAction("user", "module.toggle", info.ID, decision, "")
				}
				m.status = info.ID + " " + decision
			}
			m.modules = m.app.Modules.List()
		}
	}
	return m, nil
}

// --- renderers -----------------------------------------------------------

func (m *Model) appendTranscript(line string) {
	if len(m.transcript) >= 200 {
		m.transcript = m.transcript[1:]
	}
	m.transcript = append(m.transcript, line)
}

func terminalText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
}

func (m Model) wrap(s string) string {
	s = terminalText(s)
	if s == "" {
		return ""
	}
	w := m.width - 10
	if w < 20 {
		w = 20
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		runes := []rune(para)
		for len(runes) > w {
			out = append(out, string(runes[:w]))
			runes = runes[w:]
		}
		out = append(out, string(runes))
	}
	return "\n" + strings.Join(out, "\n")
}

func (m Model) renderSessions() string {
	var b strings.Builder
	b.WriteString(m.theme.primary.Render("Sessions") + m.theme.dim.Render("  (enter to open, esc to leave)") + "\n\n")
	if len(m.sessions) == 0 {
		b.WriteString(m.theme.dim.Render("no sessions yet"))
	}
	for i, s := range m.sessions {
		cursor := "  "
		if i == m.cursor {
			cursor = m.theme.secondary.Render("▸ ")
		}
		title := terminalText(s.Title)
		if title == "" {
			title = "(untitled)"
		}
		b.WriteString(fmt.Sprintf("%s%s  %s %s\n", cursor, s.ID[:min(8, len(s.ID))],
			m.theme.primary.Render(truncate(title, 50)),
			m.theme.dim.Render(time.UnixMilli(s.UpdatedAt).Format("2006-01-02 15:04"))))
	}
	return b.String()
}

func (m Model) renderModules() string {
	var b strings.Builder
	b.WriteString(m.theme.primary.Render("Modules") + m.theme.dim.Render("  (enter toggles, esc to leave)") + "\n\n")
	for i, mod := range m.modules {
		cursor := "  "
		if i == m.cursor {
			cursor = m.theme.secondary.Render("▸ ")
		}
		state := m.theme.dim.Render("off")
		if mod.Enabled {
			state = m.theme.bubble.Render("on")
		}
		broken := ""
		if mod.Broken != "" {
			broken = " " + m.theme.err.Render("BROKEN: "+truncate(mod.Broken, 60))
		}
		b.WriteString(fmt.Sprintf("%s%-28s v%-8s %s  [%s]%s\n",
			cursor, mod.ID, mod.Version, state, strings.Join(mod.Functions, ","), broken))
	}
	if len(m.modules) == 0 {
		b.WriteString(m.theme.dim.Render("no modules installed (wasm dir empty)"))
	}
	return b.String()
}

func (m Model) renderResources() string {
	s := m.app.Monitor.Latest()
	var b strings.Builder
	b.WriteString(m.theme.primary.Render("Resources") + m.theme.dim.Render("  (esc to leave)") + "\n\n")
	rows := [][2]string{
		{"RSS", mb(s.RSSBytes)},
		{"PSS", mb(s.PSSBytes)},
		{"heap alloc", mb(s.HeapAlloc)},
		{"heap sys", mb(s.HeapSys)},
		{"goroutines", fmt.Sprintf("%d", s.Goroutines)},
		{"CPU", fmt.Sprintf("%.1f%%", s.CPUPercent)},
		{"GC pause", fmt.Sprintf("%.2f ms", s.GCPauseMs)},
		{"database", mb(s.DBBytes)},
		{"working cache", mb(s.CacheBytes)},
		{"active turns", fmt.Sprintf("%d", s.ActiveTurns)},
		{"loaded modules", fmt.Sprintf("%d", s.LoadedModules)},
		{"wasm memory", mb(s.WASMMemBytes)},
		{"provider p50", fmt.Sprintf("%.0f ms", s.ProviderP50Ms)},
		{"provider p95", fmt.Sprintf("%.0f ms", s.ProviderP95Ms)},
	}
	for _, r := range rows {
		b.WriteString(fmt.Sprintf("  %-16s %s\n", m.theme.dim.Render(r[0]), r[1]))
	}
	b.WriteString(m.theme.dim.Render("\n  press tab/esc to leave"))
	return b.String()
}

func (m Model) renderAudit() string {
	var b strings.Builder
	b.WriteString(m.theme.primary.Render("Audit log") + m.theme.dim.Render("  (esc to leave)") + "\n\n")
	for i, a := range m.audit {
		if i > 80 {
			break
		}
		dec := m.theme.dim.Render(a.Decision)
		if a.Decision == "deny" {
			dec = m.theme.err.Render(a.Decision)
		} else if a.Decision == "allow" {
			dec = m.theme.bubble.Render(a.Decision)
		}
		b.WriteString(fmt.Sprintf("%s  %-8s %-22s %s  %s\n",
			m.theme.dim.Render(time.UnixMilli(a.TS).Format("01-02 15:04:05")),
			a.Actor, a.Action, dec, truncate(a.Subject, 60)))
	}
	if len(m.audit) == 0 {
		b.WriteString(m.theme.dim.Render("no audit records"))
	}
	return b.String()
}

func (m Model) renderMemory() string {
	var b strings.Builder
	b.WriteString(m.theme.primary.Render("Long-term memory") + m.theme.dim.Render("  (esc to leave)") + "\n\n")
	for i, e := range m.memory {
		if i > 80 {
			break
		}
		b.WriteString(fmt.Sprintf("%s  %s/%s  %s\n",
			m.theme.dim.Render(fmt.Sprintf("#%d", e.ID)), e.Kind, e.Provenance,
			truncate(terminalText(e.Content), 90)))
	}
	if len(m.memory) == 0 {
		b.WriteString(m.theme.dim.Render("no memories stored"))
	}
	return b.String()
}

// View renders the chrome + active pane.
func (m Model) View() string {
	if m.quitting {
		return ""
	}
	header := m.theme.border.Render(strings.Repeat("─", max(0, m.width))) + "\n" +
		m.theme.primary.Render(" agentgo ") +
		m.theme.dim.Render(m.providerDisplay()) +
		"  " + m.theme.dim.Render("session:"+short(m.session)) +
		"\n" + m.theme.border.Render(strings.Repeat("─", max(0, m.width)))

	var body string
	if m.view == viewChat {
		body = m.vp.View()
	} else {
		body = m.vp.View()
	}

	// Permission overlay.
	if m.pending != nil {
		overlay := m.theme.err.Render("⚠ PERMISSION: ") +
			m.theme.primary.Render(m.pending.Action) + "\n" +
			m.theme.dim.Render("detail: "+truncate(terminalText(m.pending.Detail), 200)) + "\n" +
			"allow? [y/n]"
		body = body + "\n" + overlay
	}

	status := m.status
	if m.errLine != "" {
		status = m.errLine
	}
	footer := m.theme.border.Render(strings.Repeat("─", max(0, m.width))) + "\n" +
		m.theme.dim.Render(status) + "\n" +
		m.input.View()

	return header + "\n" + body + "\n" + footer
}

func (m Model) providerDisplay() string {
	p, mod := m.provider, m.model
	if p == "" {
		p = m.app.Cfg.Provider
	}
	if mod == "" {
		mod = m.app.Cfg.Model
	}
	return p + ":" + mod
}

func (m Model) sessionTitle(s storage.Session) string {
	if s.Title != "" {
		return terminalText(s.Title)
	}
	return short(s.ID)
}

// Run starts the program and blocks until quit. It installs a signal
// handler so SIGINT during idle exits cleanly; during a turn it
// interrupts the turn first (emergency stop, §11).
func Run(a *app.App) error {
	m := New(a)
	p := tea.NewProgram(m, tea.WithAltScreen())
	m.hooks.program = p

	// Route OS signals: first SIGINT interrupts the active turn, second
	// quits.
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	stop := make(chan struct{})
	defer close(stop)
	defer m.cancelSub()
	defer a.Engine.InterruptAll()
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-sig:
				if a.Engine.InterruptAll() == 0 {
					p.Quit()
				}
			}
		}
	}()

	_, err := p.Run()
	return err
}

func short(id string) string {
	if id == "" {
		return "new"
	}
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func mb(b uint64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(b)/(1<<10))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

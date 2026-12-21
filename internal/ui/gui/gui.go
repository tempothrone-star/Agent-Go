//go:build desktopgui

// Package gui implements the desktop interface with Gio UI (pure Go,
// no cgo). It is a presentation layer over the same core as the TUI and
// headless modes (§3): conversation workspace, history, model selection,
// module management, task status, resource dashboard, settings,
// permission management, audit log, light/dark themes.
package gui

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"strings"
	"time"

	"gioui.org/app"
	"gioui.org/font/gofont"
	gioio "gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	appcore "github.com/tempothrone-star/Agent-Go/internal/app"
	"github.com/tempothrone-star/Agent-Go/internal/core"
	"github.com/tempothrone-star/Agent-Go/internal/events"
	"github.com/tempothrone-star/Agent-Go/internal/security"
	"github.com/tempothrone-star/Agent-Go/internal/storage"
)

type pane int

const (
	paneChat pane = iota
	paneSessions
	paneModules
	paneResources
	paneAudit
	paneSettings
)

var paneNames = [...]string{"Chat", "Sessions", "Modules", "Resources", "Audit", "Settings"}

type ask struct {
	action security.Action
	reply  chan security.Decision
}

// ui owns all widget state. Authoritative state stays in the core; this
// struct only mirrors what it renders.
type ui struct {
	app *appcore.App
	ops op.Ops
	th  *material.Theme

	pane    pane
	navBtns [len(paneNames)]widget.Clickable

	// conversation workspace
	editor     widget.Editor
	streamText string
	sessionID  string
	sendBtn    widget.Clickable
	stopBtn    widget.Clickable
	transcript widget.List
	lines      []string
	running    bool

	// history
	sessList widget.List
	sessions []storage.Session
	newBtn   widget.Clickable

	// modules
	modList    widget.List
	modToggles map[string]*widget.Bool
	// resources
	// audit
	auditList widget.List
	auditRows []storage.AuditRecord
	// settings
	modelEditor     widget.Editor
	modelSave       widget.Clickable
	themeToggle     widget.Clickable
	themeName       string
	provider, model string
	sessionBtns     map[string]*widget.Clickable
	window          *app.Window

	// permission management modal
	pending *ask
	approve widget.Clickable
	deny    widget.Clickable

	// async channels (pumped by goroutines that call Invalidate)
	evs     chan events.Event
	asks    chan ask
	done    chan core.TurnResult
	status  string
	errLine string
}

// Run starts the desktop application (requires a display server).
func Run(a *appcore.App) error {
	u := &ui{
		app:         a,
		th:          material.NewTheme(),
		evs:         make(chan events.Event, 512),
		asks:        make(chan ask, 4),
		done:        make(chan core.TurnResult, 1),
		modToggles:  map[string]*widget.Bool{},
		themeName:   a.Cfg.Theme,
		provider:    a.Cfg.Provider,
		model:       a.Cfg.Model,
		sessionBtns: make(map[string]*widget.Clickable),
		window:      new(app.Window),
	}
	u.th.Shaper = text.NewShaper(text.WithCollection(gofont.Collection()))
	u.applyTheme()

	// Input editor: single line, submit on Enter.
	u.editor.SingleLine = true
	u.editor.Submit = true
	u.modelEditor.SingleLine = true
	u.modelEditor.Submit = true
	u.modelEditor.SetText(u.providerLabel())
	u.window.Option(app.Title("Agent-Go"), app.Size(unit.Dp(1120), unit.Dp(760)))

	// Bus pump: wake the window whenever the core publishes.
	sub, cancelSub := a.Bus.Subscribe("gui", 512)
	go func() {
		for ev := range sub {
			select {
			case u.evs <- ev:
				u.window.Invalidate()
			default:
			}
		}
	}()
	// Approval pump: engine goroutine blocks here until the user decides.
	a.SetApprover(security.FuncApprover(func(ctx context.Context, act security.Action) security.Decision {
		reply := make(chan security.Decision, 1)
		select {
		case u.asks <- ask{action: act, reply: reply}:
			u.window.Invalidate()
		case <-ctx.Done():
			return security.Decision{Allowed: false, Reason: "cancelled", By: "approver"}
		}
		select {
		case d := <-reply:
			return d
		case <-ctx.Done():
			return security.Decision{Allowed: false, Reason: "cancelled", By: "approver"}
		}
	}))
	defer cancelSub()

	loopDone := make(chan error, 1)
	go func() { loopDone <- u.run(u.window) }()

	// app.Main blocks until the window closes (platform main thread).
	app.Main()
	return <-loopDone
}

// run is the window event loop (must run off the main thread).
func (u *ui) run(w *app.Window) error {
	defer u.app.Engine.InterruptAll()

	for {
		e := w.Event()
		switch e := e.(type) {
		case app.FrameEvent:
			u.frame(e)
			e.Frame(&u.ops)
		case *app.ClosingEvent:
			return nil
		case app.DestroyEvent:
			return e.Err
		case gioio.Event:
			_ = e
		}
	}
}

// frame drains async channels, updates widget state, draws one frame.
func (u *ui) frame(e app.FrameEvent) {
	// Drain core events.
	for {
		select {
		case ev := <-u.evs:
			u.onEvent(ev)
			continue
		default:
		}
		break
	}
	select {
	case res := <-u.done:
		u.running = false
		u.pending = nil
		u.streamText = ""
		if res.SessionID != "" {
			u.sessionID = res.SessionID
		}
		if res.Output != "" {
			u.appendLine("agent: " + res.Output)
		}
		switch {
		case res.Err != nil:
			u.errLine = res.Err.Error()
		case res.Cancelled:
			u.status = "Interrupted"
		default:
			u.status = fmt.Sprintf("%d input / %d output tokens", res.PromptTokens, res.CompletionTokens)
		}
	default:
	}
	// Drain approval requests (one modal at a time).
	if u.pending == nil {
		select {
		case a := <-u.asks:
			u.pending = &a
		default:
		}
	}

	gtx := app.NewContext(&u.ops, e)

	// Keyboard: Esc closes modal; Ctrl+C interrupts.
	for {
		ev, ok := gtx.Source.Event(key.Filter{Name: key.NameEscape})
		if !ok {
			break
		}
		_ = ev
		if u.pending != nil {
			u.resolveAsk(false)
		}
	}

	u.layout(gtx)
}

func (u *ui) layout(gtx layout.Context) {
	// Background.
	paint.Fill(gtx.Ops, u.th.Palette.Bg)

	layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(u.header),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
				layout.Rigid(u.sidebar),
				layout.Flexed(1, u.content),
			)
		}),
		layout.Rigid(u.statusBar),
	)

	if u.pending != nil {
		u.permissionModal(gtx)
	}
}

func (u *ui) header(gtx layout.Context) layout.Dimensions {
	return layout.Inset{Top: 8, Bottom: 8, Left: 12, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Baseline}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return material.H6(u.th, "Agent-Go").Layout(gtx)
			}),
			layout.Rigid(layout.Spacer{Width: unit.Dp(12)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return material.Body2(u.th, u.providerLabel()).Layout(gtx)
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return layout.E.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					label := "Theme: " + u.themeName
					if material.Button(u.th, &u.themeToggle, label).Layout(gtx); u.themeToggle.Clicked(gtx) {
						u.toggleTheme()
					}
					return layout.Dimensions{}
				})
			}),
		)
	})
}

func (u *ui) sidebar(gtx layout.Context) layout.Dimensions {
	return layout.Inset{Top: 8, Left: 8, Bottom: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		children := make([]layout.FlexChild, 0, len(paneNames))
		for i := range paneNames {
			i := i
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				style := material.Body1(u.th, paneNames[i])
				if pane(i) == u.pane {
					style = material.H6(u.th, paneNames[i])
				}
				btn := material.ButtonLayout(u.th, &u.navBtns[i])
				dims := btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Top: 6, Bottom: 6, Left: 8, Right: 14}.Layout(gtx, style.Layout)
				})
				if u.navBtns[i].Clicked(gtx) {
					u.pane = pane(i)
					if u.pane == paneSessions {
						u.sessions, _ = u.app.Store.ListSessions(50, false)
					}
					if u.pane == paneAudit {
						u.auditRows, _ = u.app.Store.ListAudit(150)
					}
					if u.pane == paneModules {
						u.syncModuleToggles()
					}
				}
				return dims
			}))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

func (u *ui) content(gtx layout.Context) layout.Dimensions {
	switch u.pane {
	case paneChat:
		return u.chatPane(gtx)
	case paneSessions:
		return u.sessionsPane(gtx)
	case paneModules:
		return u.modulesPane(gtx)
	case paneResources:
		return u.resourcesPane(gtx)
	case paneAudit:
		return u.auditPane(gtx)
	case paneSettings:
		return u.settingsPane(gtx)
	}
	return layout.Dimensions{}
}

// --- chat ----------------------------------------------------------------

func (u *ui) chatPane(gtx layout.Context) layout.Dimensions {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			// Transcript: bounded window over the last 400 rendered lines.
			lines := u.lines
			if u.running && u.streamText != "" {
				lines = append(append([]string{}, lines...), "agent: "+u.streamText)
			}
			const maxRender = 400
			start := 0
			if len(lines) > maxRender {
				start = len(lines) - maxRender
			}
			visible := lines[start:]
			return material.List(u.th, &u.transcript).Layout(gtx, len(visible), func(gtx layout.Context, i int) layout.Dimensions {
				return layout.Inset{Top: 2, Bottom: 2, Left: 12, Right: 12}.Layout(gtx,
					material.Body1(u.th, visible[i]).Layout)
			})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 4, Bottom: 4, Left: 12, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				// Drain editor events (Enter = send).
				for {
					ev, ok := u.editor.Update(gtx)
					if !ok {
						break
					}
					if _, isSubmit := ev.(widget.SubmitEvent); isSubmit {
						u.submit()
					}
				}
				return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
					layout.Flexed(1, material.Editor(u.th, &u.editor, "message…").Layout),
					layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						label := "Send"
						if u.running {
							label = "Stop"
						}
						if material.Button(u.th, &u.sendBtn, label).Layout(gtx); u.sendBtn.Clicked(gtx) {
							if u.running {
								u.stop()
							} else {
								u.submit()
							}
						}
						return layout.Dimensions{}
					}),
				)
			})
		}),
	)
}

// --- sessions ------------------------------------------------------------

func (u *ui) sessionsPane(gtx layout.Context) layout.Dimensions {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		rigidInset(layout.Inset{Top: 8, Left: 12, Bottom: 4}, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
				layout.Rigid(material.H6(u.th, "Conversation history").Layout),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return layout.E.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						if material.Button(u.th, &u.newBtn, "New").Layout(gtx); u.newBtn.Clicked(gtx) {
							if !u.running {
								u.startSession()
							}
						}
						return layout.Dimensions{}
					})
				}),
			)
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			if len(u.sessions) == 0 {
				u.sessions, _ = u.app.Store.ListSessions(50, false)
			}
			return material.List(u.th, &u.sessList).Layout(gtx, len(u.sessions), func(gtx layout.Context, i int) layout.Dimensions {
				s := u.sessions[i]
				title := s.Title
				if title == "" {
					title = "(untitled)"
				}
				label := fmt.Sprintf("%s   %s   %s", s.ID[:min(8, len(s.ID))], title,
					time.UnixMilli(s.UpdatedAt).Format("2006-01-02 15:04"))
				btn := u.sessionBtns[s.ID]
				if btn == nil {
					btn = new(widget.Clickable)
					u.sessionBtns[s.ID] = btn
				}
				if btn.Clicked(gtx) && !u.running {
					u.openSession(s)
				}
				return material.ButtonLayout(u.th, btn).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Top: 5, Bottom: 5, Left: 12, Right: 12}.Layout(gtx,
						material.Body1(u.th, label).Layout)
				})
			})
		}),
	)
}

// --- modules -------------------------------------------------------------

func (u *ui) syncModuleToggles() {
	for _, m := range u.app.Modules.List() {
		if _, ok := u.modToggles[m.ID]; !ok {
			b := &widget.Bool{}
			b.Value = m.Enabled
			u.modToggles[m.ID] = b
		} else {
			u.modToggles[m.ID].Value = m.Enabled
		}
	}
}

func (u *ui) modulesPane(gtx layout.Context) layout.Dimensions {
	mods := u.app.Modules.List()
	return material.List(u.th, &u.modList).Layout(gtx, len(mods), func(gtx layout.Context, i int) layout.Dimensions {
		m := mods[i]
		sw := u.modToggles[m.ID]
		if sw == nil {
			sw = &widget.Bool{}
			u.modToggles[m.ID] = sw
		}
		sw.Value = m.Enabled
		state := "off"
		if sw.Value {
			state = "on"
		}
		desc := fmt.Sprintf("%s  v%s  [%s]  %s", m.ID, m.Version, strings.Join(m.Functions, ","), state)
		if m.Broken != "" {
			desc += "  BROKEN: " + m.Broken
		}
		return layout.Inset{Top: 4, Bottom: 4, Left: 12, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
				layout.Flexed(1, material.Body1(u.th, desc).Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					dims := material.Switch(u.th, sw, m.ID).Layout(gtx)
					if sw.Value != m.Enabled {
						if err := u.app.Modules.SetEnabled(m.ID, sw.Value); err != nil {
							u.errLine = err.Error()
							sw.Value = m.Enabled
						}
					}
					return dims
				}),
			)
		})
	})
}

// --- resources -----------------------------------------------------------

func (u *ui) resourcesPane(gtx layout.Context) layout.Dimensions {
	s := u.app.Monitor.Latest()
	rows := []string{
		fmt.Sprintf("RSS            %s", mb(s.RSSBytes)),
		fmt.Sprintf("PSS            %s", mb(s.PSSBytes)),
		fmt.Sprintf("Heap alloc     %s", mb(s.HeapAlloc)),
		fmt.Sprintf("Heap sys       %s", mb(s.HeapSys)),
		fmt.Sprintf("Goroutines     %d", s.Goroutines),
		fmt.Sprintf("CPU            %.1f%%", s.CPUPercent),
		fmt.Sprintf("GC pause       %.2f ms", s.GCPauseMs),
		fmt.Sprintf("Database       %s", mb(s.DBBytes)),
		fmt.Sprintf("Working cache  %s", mb(s.CacheBytes)),
		fmt.Sprintf("Active turns   %d", s.ActiveTurns),
		fmt.Sprintf("Loaded modules %d", s.LoadedModules),
		fmt.Sprintf("WASM memory    %s", mb(s.WASMMemBytes)),
		fmt.Sprintf("Provider p50   %.0f ms", s.ProviderP50Ms),
		fmt.Sprintf("Provider p95   %.0f ms", s.ProviderP95Ms),
	}
	return layout.Inset{Top: 8, Left: 12, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{layout.Rigid(material.H6(u.th, "Resource dashboard").Layout)}
		for _, r := range rows {
			r := r
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: 3, Bottom: 3}.Layout(gtx, material.Body1(u.th, r).Layout)
			}))
		}
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 10}.Layout(gtx, material.Body2(u.th,
				"sampled adaptively (2s active / 10s idle); values come from the core monitor").Layout)
		}))
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

// --- audit ---------------------------------------------------------------

func (u *ui) auditPane(gtx layout.Context) layout.Dimensions {
	if u.auditRows == nil {
		u.auditRows, _ = u.app.Store.ListAudit(150)
	}
	return material.List(u.th, &u.auditList).Layout(gtx, len(u.auditRows), func(gtx layout.Context, i int) layout.Dimensions {
		a := u.auditRows[i]
		line := fmt.Sprintf("%s  %-8s %-20s %-6s %s",
			time.UnixMilli(a.TS).Format("01-02 15:04:05"), a.Actor, a.Action, a.Decision, a.Subject)
		return layout.Inset{Top: 2, Bottom: 2, Left: 12, Right: 12}.Layout(gtx,
			material.Body2(u.th, line).Layout)
	})
}

// --- settings ------------------------------------------------------------

func (u *ui) settingsPane(gtx layout.Context) layout.Dimensions {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		rigidInset(layout.Inset{Top: 8, Left: 12}, material.H6(u.th, "Settings").Layout),
		rigidInset(layout.Inset{Top: 10, Left: 12}, material.Body1(u.th, "Default model (provider:model or model)").Layout),
		rigidInset(layout.Inset{Top: 4, Left: 12, Right: 12}, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
				layout.Flexed(1, material.Editor(u.th, &u.modelEditor, "model").Layout),
				layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					if material.Button(u.th, &u.modelSave, "Apply").Layout(gtx); u.modelSave.Clicked(gtx) {
						val := strings.TrimSpace(u.modelEditor.Text())
						if val != "" {
							if i := strings.IndexByte(val, ':'); i > 0 {
								u.provider, u.model = val[:i], val[i+1:]
							} else {
								u.model = val
							}
							u.savePreferences()
							u.status = "model → " + val
						}
					}
					return layout.Dimensions{}
				}),
			)
		}),
		rigidInset(layout.Inset{Top: 16, Left: 12}, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(material.Body1(u.th, "Security").Layout),
				layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout),
				layout.Rigid(material.Body2(u.th, "approval mode: "+u.app.Cfg.Security.ApprovalMode+" (prompt|deny|allow)").Layout),
				layout.Rigid(material.Body2(u.th, "deny list: "+strings.Join(u.app.Cfg.Security.Deny, ", ")).Layout),
				layout.Rigid(material.Body2(u.th, "grants come only from this file — the model cannot widen them").Layout),
				layout.Rigid(layout.Spacer{Height: unit.Dp(10)}.Layout),
				layout.Rigid(material.Body1(u.th, "Permissions").Layout),
				layout.Rigid(material.Body2(u.th, "sensitive actions open a modal below; decisions are audited").Layout),
			)
		}),
	)
}

// --- permission modal ----------------------------------------------------

func (u *ui) permissionModal(gtx layout.Context) {
	// Dim background.
	paint.Fill(gtx.Ops, color.NRGBA{A: 0x88})

	inset := layout.Inset{
		Top:  unit.Dp(float32(gtx.Constraints.Max.Y)/2 - 90),
		Left: unit.Dp(float32(gtx.Constraints.Max.X)/2 - 240),
	}
	inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		// Card background.
		cardStack := clip.Rect{Max: image.Pt(480, 180)}.Push(gtx.Ops)
		paint.Fill(gtx.Ops, u.th.Palette.Bg)
		defer cardStack.Pop()

		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			rigidInset(layout.Inset{Top: 14, Left: 14}, material.H6(u.th, "Permission required").Layout),
			rigidInset(layout.Inset{Top: 8, Left: 14, Right: 14}, material.Body1(u.th, u.pending.action.String()).Layout),
			rigidInset(layout.Inset{Top: 6, Left: 14, Right: 14}, material.Body2(u.th, truncate(u.pending.action.Detail, 200)).Layout),
			rigidInset(layout.Inset{Top: 16, Left: 14}, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if material.Button(u.th, &u.approve, "Allow").Layout(gtx); u.approve.Clicked(gtx) {
							u.resolveAsk(true)
						}
						return layout.Dimensions{}
					}),
					layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if material.Button(u.th, &u.deny, "Deny").Layout(gtx); u.deny.Clicked(gtx) {
							u.resolveAsk(false)
						}
						return layout.Dimensions{}
					}),
				)
			}),
		)
	})
}

func (u *ui) resolveAsk(allowed bool) {
	if u.pending == nil {
		return
	}
	d := security.Decision{Allowed: allowed, By: "user"}
	if allowed {
		d.Reason = "user approved in desktop GUI"
	} else {
		d.Reason = "user denied in desktop GUI"
	}
	select {
	case u.pending.reply <- d:
	default:
	}
	u.pending = nil
}

// --- status bar ----------------------------------------------------------

func (u *ui) statusBar(gtx layout.Context) layout.Dimensions {
	txt := u.status
	if u.errLine != "" {
		txt = u.errLine
	}
	return layout.Inset{Top: 6, Bottom: 8, Left: 12, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		// top separator
		sepStack := clip.Rect{Max: image.Pt(gtx.Constraints.Max.X, 1)}.Push(gtx.Ops)
		paint.Fill(gtx.Ops, color.NRGBA{A: 0x33})
		sepStack.Pop()
		return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
			layout.Flexed(1, material.Body2(u.th, txt).Layout),
			layout.Rigid(material.Body2(u.th, u.providerLabel()).Layout),
		)
	})
}

// --- core interaction ----------------------------------------------------

func (u *ui) submit() {
	text := strings.TrimSpace(u.editor.Text())
	if text == "" || u.running {
		return
	}
	u.editor.SetText("")
	if strings.HasPrefix(text, "/") {
		u.command(text)
		return
	}
	u.appendLine("you: " + text)
	u.streamText = ""
	u.running = true
	u.status = "streaming…"
	u.errLine = ""
	input, session, provider, model := text, u.sessionID, u.provider, u.model
	go func() {
		res := u.app.Engine.RunTurn(context.Background(), core.TurnRequest{
			SessionID: session, Input: input, Provider: provider, Model: model,
		})
		select {
		case u.done <- res:
			u.window.Invalidate()
		default:
		}
	}()
}

func (u *ui) stop() {
	u.app.Engine.InterruptAll()
	u.status = "interrupting…"
}

func (u *ui) command(text string) {
	switch strings.Fields(text)[0] {
	case "/new":
		u.startSession()
	case "/theme":
		u.toggleTheme()
	case "/sessions":
		u.pane = paneSessions
		u.sessions, _ = u.app.Store.ListSessions(50, false)
	case "/modules":
		u.pane = paneModules
		u.syncModuleToggles()
	case "/resources":
		u.pane = paneResources
	case "/audit":
		u.pane = paneAudit
		u.auditRows, _ = u.app.Store.ListAudit(150)
	case "/settings":
		u.pane = paneSettings
	case "/help":
		u.lines = append(u.lines, "commands: /new /sessions /modules /resources /audit /settings /theme /help")
	default:
		u.errLine = "unknown command"
	}
}

func (u *ui) appendLine(line string) {
	if len(u.lines) >= 400 {
		copy(u.lines, u.lines[1:])
		u.lines = u.lines[:399]
	}
	u.lines = append(u.lines, line)
}

func (u *ui) startSession() {
	u.sessionID = ""
	u.lines = nil
	u.streamText = ""
	u.errLine = ""
	u.status = "New session"
	u.pane = paneChat
}

func (u *ui) openSession(session storage.Session) {
	messages, err := u.app.Store.Messages(session.ID, 100, -1, true)
	if err != nil {
		u.errLine = err.Error()
		return
	}
	u.startSession()
	u.sessionID = session.ID
	u.provider, u.model = session.Provider, session.Model
	u.modelEditor.SetText(u.providerLabel())
	u.status = session.Title
	for _, message := range messages {
		if message.Role == "user" || (message.Role == "assistant" && message.ToolCallID == "") {
			u.appendLine(message.Role + ": " + message.Content)
		}
	}
}

func (u *ui) onEvent(ev events.Event) {
	if u.running && ev.Kind == events.KindTextDelta {
		d := ev.Data.(events.TextDelta)
		u.streamText += d.Text
	}
}

func (u *ui) savePreferences() {
	cfg := *u.app.Cfg
	cfg.Provider, cfg.Model, cfg.Theme = u.provider, u.model, u.themeName
	if err := cfg.Save(u.app.Home); err != nil {
		u.errLine = err.Error()
	}
}

func (u *ui) toggleTheme() {
	if u.themeName == "dark" {
		u.themeName = "light"
	} else {
		u.themeName = "dark"
	}
	u.savePreferences()
	u.applyTheme()
}

func (u *ui) applyTheme() {
	if u.themeName == "light" {
		u.th.Palette = material.Palette{
			Bg:         color.NRGBA{R: 0xf7, G: 0xf7, B: 0xf8, A: 0xff},
			Fg:         color.NRGBA{R: 0x1a, G: 0x1a, B: 0x1e, A: 0xff},
			ContrastBg: color.NRGBA{R: 0x2f, G: 0x6f, B: 0xeb, A: 0xff},
			ContrastFg: color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff},
		}
		return
	}
	u.th.Palette = material.Palette{
		Bg:         color.NRGBA{R: 0x14, G: 0x16, B: 0x1b, A: 0xff},
		Fg:         color.NRGBA{R: 0xe6, G: 0xe6, B: 0xea, A: 0xff},
		ContrastBg: color.NRGBA{R: 0x4f, G: 0x8c, B: 0xf7, A: 0xff},
		ContrastFg: color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff},
	}
}

func (u *ui) providerLabel() string {
	return u.provider + ":" + u.model
}

// rigidInset wraps an inset-laid-out widget as a FlexChild.
func rigidInset(in layout.Inset, w layout.Widget) layout.FlexChild {
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return in.Layout(gtx, w)
	})
}

// helpers ---------------------------------------------------------------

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

func truncate(s string, n int) string {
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

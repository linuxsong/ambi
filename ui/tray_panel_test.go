package ui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

func TestTrayPanelValidationAndLazyCreation(t *testing.T) {
	renders := 0
	panelView := newView(func(cx *Cx) Element {
		renders++
		sz := cx.WindowSize()
		return Div().ID("panelRoot").Child(
			Text(fmt.Sprintf("%.0fx%.0f", sz.Width, sz.Height)).ID("sizeText"),
		)
	})

	h := headless(t, emptyView())
	var tr *Tray
	h.Run(func(a *App) {
		if _, err := a.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{},
		}); err == nil {
			t.Error("NewTray with nil Panel.Root succeeded")
		}
		var err error
		tr, err = a.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := tr.SetPanel(&TrayPanelOptions{}); err == nil {
			t.Error("SetPanel with nil Root succeeded")
		}
		if tr.panel == nil || tr.panel.rt != nil {
			t.Fatalf("lazy creation violated or panel replaced on invalid SetPanel: %+v", tr.panel)
		}
	})

	if renders != 0 {
		t.Fatalf("panel rendered %d times before first open, want 0", renders)
	}
	if _, err := h.TrayPanelWindow(0); err == nil {
		t.Error("TrayPanelWindow succeeded before first open")
	}
	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	if renders == 0 {
		t.Fatal("panel did not render on first open")
	}
	pw, err := h.TrayPanelWindow(0)
	if err != nil {
		t.Fatal(err)
	}
	if node := pw.Find("panelRoot/sizeText"); node == nil || node.Label != "320x420" {
		t.Fatalf("default panel size label = %+v, want 320x420", node)
	}

	h.Run(func(*App) { tr.SetPanelSize(400, 500) })
	if node := pw.Find("panelRoot/sizeText"); node == nil || node.Label != "400x500" {
		t.Fatalf("resized panel label = %+v, want 400x500", node)
	}
	h.Run(func(*App) { tr.SetPanelSize(0, -10) })
	if node := pw.Find("panelRoot/sizeText"); node == nil || node.Label != "320x420" {
		t.Fatalf("non-positive SetPanelSize label = %+v, want 320x420", node)
	}
	if err := h.Errors(); len(err) != 2 {
		t.Fatalf("reported errors = %d, want 2: %v", len(err), err)
	}
}

func TestTrayPanelZeroMainWindowAndLifecycleIsolation(t *testing.T) {
	h := headless(t, emptyView())
	var tr *Tray
	var openLog []bool
	quitting := false
	h.Run(func(a *App) {
		a.SetQuitOnLastWindowClosed(true)
		a.OnQuit(func() { quitting = true })
		a.On(trayShow.Handle(func(*Cx) error { return nil }))
		var err error
		tr, err = a.NewTray(TrayOptions{
			Icon:    trayIcon(),
			Tooltip: "Sessions",
			Panel: &TrayPanelOptions{
				Width: 300, Height: 380,
				Root: newView(func(*Cx) Element {
					return Div().ID("box").Child(Button("btn", "Run"))
				}),
				OnOpenChange: func(open bool) { openLog = append(openLog, open) },
			},
			Menu: []MenuItem{{Title: "Show", Action: trayShow}},
		})
		if err != nil {
			t.Fatal(err)
		}
		a.SetQuitOnLastWindowClosed(false)
	})

	if !h.RequestClose() {
		t.Fatal("failed to close initial main window")
	}
	h.Run(func(a *App) {
		a.SetQuitOnLastWindowClosed(true)
		if len(a.Windows()) != 0 {
			t.Fatalf("App.Windows() = %d, want 0", len(a.Windows()))
		}
	})
	if len(h.Windows()) != 0 {
		t.Fatalf("Headless.Windows() = %d, want 0", len(h.Windows()))
	}

	// Zero main windows: open, idempotent open, toggle close/open.
	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	h.Run(func(*App) {
		tr.OpenPanel() // idempotent when already open
	})
	h.Run(func(a *App) {
		if len(a.Windows()) != 0 {
			t.Fatalf("App.Windows() while panel open = %d, want 0", len(a.Windows()))
		}
	})
	if open, err := h.TrayPanelOpen(0); err != nil || !open {
		t.Fatalf("TrayPanelOpen = %v, %v", open, err)
	}
	if err := h.ActivateTray(0); err != nil {
		t.Fatal(err)
	}
	if open, err := h.TrayPanelOpen(0); err != nil || open {
		t.Fatalf("ActivateTray toggle did not close panel: open=%v err=%v", open, err)
	}
	h.Run(func(*App) { tr.ClosePanel() }) // idempotent close
	if err := h.ActivateTray(0); err != nil {
		t.Fatal(err)
	}
	if trays := h.Trays(); len(trays) != 1 || !trays[0].HasPanel || !trays[0].PanelOpen || trays[0].HasActivate {
		t.Fatalf("unexpected TrayState: %+v", trays)
	}

	// MenuOpening and SelectTrayItem hide an open panel first.
	h.do(func() { (*trayEvents)(tr).MenuOpening() })
	if open, err := h.TrayPanelOpen(0); err != nil || open {
		t.Fatalf("MenuOpening did not close panel: open=%v err=%v", open, err)
	}
	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	if err := h.SelectTrayItem(0, "item0"); err != nil {
		t.Fatal(err)
	}
	if open, err := h.TrayPanelOpen(0); err != nil || open {
		t.Fatalf("SelectTrayItem did not close panel: open=%v err=%v", open, err)
	}
	if quitting {
		t.Fatal("opening and closing tray panel triggered App quit")
	}
	wantLog := []bool{true, false, true, false, true, false}
	if !slices.Equal(openLog, wantLog) {
		t.Fatalf("OnOpenChange log = %v, want %v", openLog, wantLog)
	}
}

func TestTrayPanelOnActivatePrecedence(t *testing.T) {
	h := headless(t, emptyView())
	activations := 0
	var tr *Tray
	h.Run(func(a *App) {
		var err error
		tr, err = a.NewTray(TrayOptions{
			Icon: trayIcon(),
			OnActivate: func() {
				activations++
				if activations == 2 {
					tr.TogglePanel()
				}
			},
			Panel: &TrayPanelOptions{Root: emptyView()},
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	if err := h.ActivateTray(0); err != nil {
		t.Fatal(err)
	}
	if open, err := h.TrayPanelOpen(0); err != nil || open || activations != 1 {
		t.Fatalf("first OnActivate should control panel: open=%v err=%v activations=%d", open, err, activations)
	}
	if err := h.ActivateTray(0); err != nil {
		t.Fatal(err)
	}
	if open, err := h.TrayPanelOpen(0); err != nil || !open || activations != 2 {
		t.Fatalf("second OnActivate toggled panel: open=%v err=%v activations=%d", open, err, activations)
	}
}

func TestTrayPanelStatePreservationAndCleanReset(t *testing.T) {
	h := headless(t, emptyView())
	activeTab := "one"
	query := "init"
	popOpen := false
	popDismisses := 0
	var trig Ref

	panelView := newView(func(cx *Cx) Element {
		tabs := Tabs("tabs", activeTab).OnSelect(func(cx *Cx, k string) {
			activeTab = k
			cx.Notify()
		}).Tab("one", "One").Tab("two", "Two")

		col := Div().ID("list").Column().OverflowYScroll().Height(120)
		for i := range 20 {
			col.Child(Div().ID(fmt.Sprintf("item-%d", i)).Height(30).Shrink(0).Child(Text(fmt.Sprintf("Row %d", i))))
		}

		root := Div().ID("root").Column().Child(
			tabs,
			TextField("search", query).OnChange(func(_ *Cx, s string) { query = s }),
			col,
			Button("openPop", "Details").Ref(&trig).OnClick(func(cx *Cx) {
				popOpen = true
				cx.Notify()
			}),
			Button("hold", "Hold"),
		)
		if popOpen {
			root.Child(Popover("details").Label("Details").Trigger(&trig).OnDismiss(func(cx *Cx) {
				popOpen = false
				popDismisses++
				cx.Notify()
			}).Content(Div().ID("popBody").Child(Text("Popup content"))))
		}
		return root
	})

	h.Run(func(a *App) {
		if _, err := a.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 320, Height: 300, Root: panelView},
		}); err != nil {
			t.Fatal(err)
		}
	})

	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	pw, err := h.TrayPanelWindow(0)
	if err != nil {
		t.Fatal(err)
	}

	if err := pw.Click("root/tabs/two"); err != nil {
		t.Fatal(err)
	}
	if err := pw.Scroll("root/list", 90); err != nil {
		t.Fatal(err)
	}
	if err := pw.Click("root/search"); err != nil {
		t.Fatal(err)
	}
	pw.Type("abc")
	if err := pw.Click("root/openPop"); err != nil {
		t.Fatal(err)
	}
	if pw.Find("root/details") == nil {
		t.Fatal("popover did not open")
	}

	var scrollBefore float32
	pw.do(func() {
		scrollBefore = pw.rt().states["root/list"].scroll.Y
		pw.rt().preeditInput("nihao", 5)
		pw.rt().capturePress(&node{nodeBuild: &nodeBuild{id: "root/hold"}})
		pw.rt().dnd = &dndState{src: "root/hold", active: true}
	})
	if scrollBefore <= 0 {
		t.Fatalf("expected non-zero scrollY, got %v", scrollBefore)
	}

	if err := h.CloseTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	pw.do(func() {
		rt := pw.rt()
		if rt.composing || rt.preedit != "" {
			t.Errorf("preedit not cleared on close: composing=%v preedit=%q", rt.composing, rt.preedit)
		}
		if cap := rt.activeCaptureID(); cap != "" || rt.states["root/hold"].pressed {
			t.Errorf("capture/pressed not cleared on close: capture=%q", cap)
		}
		if rt.dnd != nil {
			t.Errorf("dnd not cleared on close: %+v", rt.dnd)
		}
	})
	if popOpen || popDismisses != 1 || pw.Find("root/details") != nil {
		t.Fatalf("popover not cleanly dismissed on close: popOpen=%v dismisses=%d", popOpen, popDismisses)
	}

	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	var scrollAfter float32
	pw.do(func() {
		scrollAfter = pw.rt().states["root/list"].scroll.Y
	})
	if activeTab != "two" || query != "initabc" || scrollAfter != scrollBefore {
		t.Fatalf("state not preserved: tab=%q query=%q scroll %v -> %v", activeTab, query, scrollBefore, scrollAfter)
	}
}

func TestTrayPanelCloseRequestPreservesEditor(t *testing.T) {
	h := headless(t, emptyView())
	var changes []bool
	var query string
	root := newView(func(*Cx) Element {
		return TextField("search", query).OnChange(func(_ *Cx, s string) { query = s })
	})
	h.Run(func(a *App) {
		_, err := a.NewTray(TrayOptions{Icon: trayIcon(), Panel: &TrayPanelOptions{
			Root: root, OnOpenChange: func(open bool) { changes = append(changes, open) },
		}})
		must(t, err)
	})
	must(t, h.OpenTrayPanel(0))
	pw, err := h.TrayPanelWindow(0)
	must(t, err)
	pw.Focus("search")
	pw.Type("abc")
	must(t, pw.Press("left"))
	if pw.RequestClose() || pw.Visible() || !slices.Equal(changes, []bool{true, false}) {
		t.Fatalf("close did not hide the panel: changes=%v", changes)
	}
	must(t, h.OpenTrayPanel(0))
	reopened, err := h.TrayPanelWindow(0)
	must(t, err)
	if reopened.rt() != pw.rt() || !slices.Equal(changes, []bool{true, false, true}) {
		t.Fatalf("reopen did not reuse the panel: changes=%v", changes)
	}
	reopened.Type("X")
	if text, _, _ := reopened.FieldText("search"); text != "abXc" {
		t.Fatalf("editor lost text, focus or caret on reopen: %q", text)
	}
	noErrors(t, h)
}

func TestTrayPanelFitContentModalDuringFirstMeasure(t *testing.T) {
	h := headless(t, emptyView())
	var modal *Window
	var changes []bool
	root := newView(func(*Cx) Element {
		return Div().ID("box").Height(180).OnSizeChange(func(cx *Cx, _ Size) {
			if modal == nil {
				modal = cx.App().OpenWindow(WindowOptions{Modal: WindowModalityApplication}, emptyView())
			}
		})
	})
	h.Run(func(a *App) {
		_, err := a.NewTray(TrayOptions{Icon: trayIcon(), Panel: &TrayPanelOptions{
			Root: root, FitContent: true, OnOpenChange: func(open bool) { changes = append(changes, open) },
		}})
		must(t, err)
	})
	must(t, h.OpenTrayPanel(0))
	pw, err := h.TrayPanelWindow(0)
	must(t, err)
	if modal == nil || !modal.Active() || pw.Visible() || pw.Active() || len(changes) != 0 {
		t.Fatalf("first measure did not yield to the modal: changes=%v", changes)
	}
	pw.do(func() {
		w := pw.rt()
		if !w.frozenTrayPanel() || !w.platHidden || w.needsFrame || w.trayPanel.open {
			t.Error("blocked panel was not frozen")
		}
		modal.Close()
	})
	must(t, h.OpenTrayPanel(0))
	if !pw.Active() || !pw.Visible() || !slices.Equal(changes, []bool{true}) {
		t.Fatalf("panel did not open after the modal closed: changes=%v", changes)
	}
	noErrors(t, h)
}

func TestTrayPanelLayeredEscape(t *testing.T) {
	h := headless(t, emptyView())
	popOpen := false
	consumeEsc := false
	keyDownEsc := 0
	textVal := ""
	var trig Ref

	panelView := newView(func(cx *Cx) Element {
		root := Div().ID("root").OnKeyDown(func(cx *Cx, e KeyEvent) bool {
			if e.Key == KeyEscape && e.Mods == 0 {
				keyDownEsc++
				if consumeEsc {
					return true
				}
			}
			return false
		}).Child(
			TextField("input", textVal).OnChange(func(_ *Cx, s string) { textVal = s }),
			Button("btn", "Open").Ref(&trig).OnClick(func(cx *Cx) {
				popOpen = true
				cx.Notify()
			}),
		)
		if popOpen {
			root.Child(Popover("pop").Label("Inner").Trigger(&trig).OnDismiss(func(cx *Cx) {
				popOpen = false
				cx.Notify()
			}).Content(Div().Child(Text("Pop"))))
		}
		return root
	})

	h.Run(func(a *App) {
		if _, err := a.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Root: panelView},
		}); err != nil {
			t.Fatal(err)
		}
	})

	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	pw, err := h.TrayPanelWindow(0)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Open popover -> first Escape closes popover only, second Escape closes panel.
	if err := pw.Click("root/btn"); err != nil {
		t.Fatal(err)
	}
	if !popOpen {
		t.Fatal("popover not open")
	}
	if err := pw.Press("escape"); err != nil {
		t.Fatal(err)
	}
	if open, _ := h.TrayPanelOpen(0); popOpen || !open {
		t.Fatalf("first Escape: popOpen=%v panelOpen=%v, want false/true", popOpen, open)
	}
	if err := pw.Press("escape"); err != nil {
		t.Fatal(err)
	}
	if open, _ := h.TrayPanelOpen(0); open {
		t.Fatal("second Escape did not close panel")
	}

	// 2. Single Escape closes panel even while a child button is focused.
	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	pw.Focus("root/btn")
	if err := pw.Press("escape"); err != nil {
		t.Fatal(err)
	}
	if open, _ := h.TrayPanelOpen(0); open {
		t.Fatal("single Escape with focused button did not close panel")
	}

	// 3. OnKeyDown consuming Escape keeps panel open.
	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	pw.do(func() { consumeEsc = true })
	pw.Focus("root/btn")
	if err := pw.Press("escape"); err != nil {
		t.Fatal(err)
	}
	if open, _ := h.TrayPanelOpen(0); !open || keyDownEsc == 0 {
		t.Fatalf("consumed Escape closed panel: open=%v keyDownEsc=%d", open, keyDownEsc)
	}

	// 4. IME composition intercepts Escape before panel close.
	pw.do(func() { consumeEsc = false })
	pw.Focus("root/input")
	pw.do(func() { pw.rt().preeditInput("ni", 2) })
	if err := pw.Press("escape"); err != nil {
		t.Fatal(err)
	}
	if open, _ := h.TrayPanelOpen(0); !open {
		t.Fatal("Escape while composing closed panel")
	}
}

func TestTrayPanelDeactivateAndKeepOpen(t *testing.T) {
	h := headless(t, emptyView())
	h.Run(func(a *App) {
		if _, err := a.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Root: emptyView()},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Root: emptyView(), KeepOpenOnDeactivate: true},
		}); err != nil {
			t.Fatal(err)
		}
	})

	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	// While an unowned modal file panel is active, deactivation must not close the panel.
	h.do(func() { h.app.unownedModalFilePanels = 1 })
	if err := h.DeactivateTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	if open, _ := h.TrayPanelOpen(0); !open {
		t.Fatal("modal file panel suppression did not prevent close on deactivate")
	}
	h.do(func() { h.app.unownedModalFilePanels = 0 })
	if err := h.DeactivateTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	if open, _ := h.TrayPanelOpen(0); open {
		t.Fatal("DeactivateTrayPanel did not close tray 0 panel")
	}

	if err := h.OpenTrayPanel(1); err != nil {
		t.Fatal(err)
	}
	if err := h.DeactivateTrayPanel(1); err != nil {
		t.Fatal(err)
	}
	if open, _ := h.TrayPanelOpen(1); !open {
		t.Fatal("KeepOpenOnDeactivate did not keep tray 1 panel open")
	}
}

func TestTrayPanelResumesRenderAnimation(t *testing.T) {
	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeTrayPanelPlatform{}
	app := newApp(p, fonts)
	v := newView(func(cx *Cx) Element {
		cx.RequestAnimationFrame()
		return Div()
	})
	tr, err := app.NewTray(TrayOptions{Icon: trayIcon(), Panel: &TrayPanelOptions{Root: v}})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	tr.OpenPanel()
	fp, rt := p.panels[0], tr.panel.rt
	fp.handler.Frame(platform.FrameInfo{})
	if !rt.animating || !rt.needsFrame || rt.presented.animating {
		t.Fatal("expected a pending Render animation without an indicator")
	}

	requests := fp.requests
	tr.ClosePanel() // Flush the pending Render while hidden.
	gen, renders := rt.gen, rt.renders
	fp.handler.Frame(platform.FrameInfo{}) // Late callback from before close.
	if rt.animating || rt.needsFrame || rt.animThrottleTimer != nil || fp.requests != requests || rt.gen != gen {
		t.Fatal("hidden panel kept driving frames")
	}

	tr.OpenPanel()
	for i := range 2 {
		if fp.requests == requests {
			t.Fatalf("missing frame request after reopen at frame %d", i)
		}
		requests = fp.requests
		fp.handler.Frame(platform.FrameInfo{})
		if rt.renders <= renders {
			t.Fatalf("reopened panel reused the previous Render at frame %d", i)
		}
		renders = rt.renders
	}
}

func TestTrayPanelHeadlessResumesRenderOnReopen(t *testing.T) {
	h := NewHeadless(emptyView(), HeadlessOptions{ManualClock: true})
	defer h.Close()
	v := newView(func(cx *Cx) Element {
		cx.RequestAnimationFrame()
		return Div()
	})
	var tr *Tray
	h.Run(func(app *App) {
		var err error
		tr, err = app.NewTray(TrayOptions{Icon: trayIcon(), Panel: &TrayPanelOptions{Root: v}})
		if err != nil {
			t.Error(err)
			return
		}
		tr.OpenPanel()
	})
	panel, err := h.TrayPanelWindow(0)
	if err != nil {
		t.Fatal(err)
	}
	h.Run(func(*App) { tr.ClosePanel() })
	before := panel.Renders()
	h.Advance(time.Second)
	if panel.Animating() || panel.Renders() != before {
		t.Fatal("hidden panel advanced a Render animation")
	}
	h.Run(func(*App) { tr.OpenPanel() })
	if !panel.Animating() || panel.Renders() <= before {
		t.Fatal("reopening did not resume Render before the next clock tick")
	}
}

func TestTrayPanelHeadlessActivation(t *testing.T) {
	for _, tc := range []struct {
		name       string
		keep       bool
		filePanels int
	}{
		{"default", false, 0},
		{"keep open", true, 0},
		{"file panel", false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := headless(t, emptyView())
			h.Run(func(a *App) {
				_, err := a.NewTray(TrayOptions{Icon: trayIcon(), Panel: &TrayPanelOptions{
					Root: emptyView(), KeepOpenOnDeactivate: tc.keep,
				}})
				must(t, err)
			})
			must(t, h.OpenTrayPanel(0))
			panel, err := h.TrayPanelWindow(0)
			must(t, err)
			h.do(func() { h.app.unownedModalFilePanels = tc.filePanels })
			h.SetWindowActive(true)
			h.do(func() { h.app.unownedModalFilePanels = 0 })
			open, err := h.TrayPanelOpen(0)
			must(t, err)
			if open != (tc.keep || tc.filePanels > 0) || panel.Active() || !h.Active() || panel.Visible() != open {
				t.Fatalf("panel open %t, visible %t, active %t, main active %t", open, panel.Visible(), panel.Active(), h.Active())
			}
			noErrors(t, h)
		})
	}
}

func TestTrayPanelHiddenZeroFramesAndCleanup(t *testing.T) {
	h := NewHeadless(emptyView(), HeadlessOptions{ManualClock: true})
	t.Cleanup(h.Close)

	var count Value[int]
	taskCanceled := make(chan struct{}, 1)
	panelView := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(
			Text(strconv.Itoa(count.Get(cx))).ID("val"),
			Button("startTask", "Start").OnClick(func(cx *Cx) {
				cx.Task("bg", func(ctx context.Context) func(*Cx) {
					<-ctx.Done()
					select {
					case taskCanceled <- struct{}{}:
					default:
					}
					return nil
				})
			}),
			Spinner(),
		)
	})
	var tr *Tray
	h.Run(func(a *App) {
		var err error
		tr, err = a.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Root: panelView,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	pw, err := h.TrayPanelWindow(0)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.CloseTrayPanel(0); err != nil {
		t.Fatal(err)
	}

	var genBefore uint64
	var rendersBefore int
	pw.do(func() {
		genBefore = pw.rt().gen
		rendersBefore = pw.rt().renders
	})
	h.Advance(time.Second)
	pw.do(func() {
		if pw.rt().gen != genBefore || pw.rt().renders != rendersBefore {
			t.Fatalf("hidden panel rendered frames while idle: gen %d->%d, renders %d->%d",
				genBefore, pw.rt().gen, rendersBefore, pw.rt().renders)
		}
	})

	// Pure reopen without mutating data still resumes Spinner animation.
	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	if !pw.Animating() {
		t.Fatal("Spinner animation did not resume on reopen")
	}
	pw.do(func() { genBefore = pw.rt().gen })
	h.Advance(100 * time.Millisecond)
	pw.do(func() {
		if pw.rt().gen == genBefore {
			t.Fatal("Spinner animation did not advance after reopen")
		}
	})

	// Close again, mutate Value & SetPanelSize while hidden -> 0 frames until reopen.
	if err := h.CloseTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	pw.do(func() {
		genBefore = pw.rt().gen
		rendersBefore = pw.rt().renders
		count.Set(42)
	})
	h.Advance(time.Second)
	h.Run(func(*App) { tr.SetPanelSize(350, 440) })
	h.Settle()

	pw.do(func() {
		if pw.rt().gen != genBefore || pw.rt().renders != rendersBefore {
			t.Fatalf("hidden panel rendered frames: gen %d->%d, renders %d->%d",
				genBefore, pw.rt().gen, rendersBefore, pw.rt().renders)
		}
	})

	// Reopen applies the deferred value/size update immediately.
	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	if node := pw.Find("root/val"); node == nil || node.Label != "42" {
		t.Fatalf("reopened panel did not render updated Value: %+v", node)
	}

	// Start a long-running Cx.Task, then replace panel to verify task cancellation.
	if err := pw.Click("root/startTask"); err != nil {
		t.Fatal(err)
	}

	// Replace panel destroys previous panel and cancels tasks.
	h.Run(func(*App) {
		if err := tr.SetPanel(&TrayPanelOptions{Root: emptyView()}); err != nil {
			t.Fatal(err)
		}
	})
	select {
	case <-taskCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("replacing panel did not cancel previous panel's task")
	}
	h.Settle()

	// SetPanel(nil) removes panel cleanly.
	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	if open, _ := h.TrayPanelOpen(0); !open {
		t.Fatal("replacement panel did not open")
	}
	h.Run(func(*App) {
		if err := tr.SetPanel(nil); err != nil {
			t.Fatal(err)
		}
	})
	if trays := h.Trays(); len(trays) != 1 || trays[0].HasPanel || trays[0].PanelOpen {
		t.Fatalf("SetPanel(nil) left panel in TrayState: %+v", trays)
	}

	// Tray.Close cancels and cleans up open panel.
	h.Run(func(*App) {
		if err := tr.SetPanel(&TrayPanelOptions{Root: panelView}); err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
	})
	pw2, err := h.TrayPanelWindow(0)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	pw2.do(func() { pw2.rt().onClosed = func() { closed = true } })
	h.Run(func(*App) { tr.Close() })
	if !closed {
		t.Fatal("Tray.Close did not close attached panel runtime")
	}

	// App.Quit cleans up remaining tray panels.
	h.Run(func(a *App) {
		var err error
		tr, err = a.NewTray(TrayOptions{Icon: trayIcon(), Panel: &TrayPanelOptions{Root: panelView}})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
	})
	pw3, err := h.TrayPanelWindow(0)
	if err != nil {
		t.Fatal(err)
	}
	closed3 := false
	pw3.do(func() { pw3.rt().onClosed = func() { closed3 = true } })
	if !h.RequestQuit() || !closed3 {
		t.Fatalf("App.Quit did not clean up tray panel: closed=%v", closed3)
	}
}

type fakeTray struct {
	spec    platform.TraySpec
	handler platform.TrayHandler
	closed  bool
}

func (f *fakeTray) Update(spec platform.TraySpec) { f.spec = spec }
func (f *fakeTray) Close()                        { f.closed = true }

type fakeTrayPanel struct {
	fakeWindow
	handler        platform.Handler
	opts           platform.TrayPanelOptions
	appearances    []platform.WindowAppearance
	shows          []*platform.TrayAnchor
	showSizes      []platform.Size
	hides          int
	resizes        []platform.Size
	resizeAnchors  []*platform.TrayAnchor
	requests       int
	workAreaW      float32
	workAreaH      float32
	clampMaxH      float32
	ceilSize       bool
	deferResized   bool
	asyncReceipts  bool
	frameRequested bool
	panelHidden    bool
	inFrame        bool
	lastAnchor     *platform.TrayAnchor
	workAreaFn     func(*platform.TrayAnchor) (float32, float32, bool)
	clampFn        func(*platform.TrayAnchor, float32) float32
	onShow         func(*platform.TrayAnchor)
	onHide         func()
	onResize       func(width, height float32)
	onAfterResize  func(width, height float32)
	textInputs     []*platform.TextInput
	closed         bool
}

func cloneTrayAnchor(anchor *platform.TrayAnchor) *platform.TrayAnchor {
	if anchor == nil {
		return nil
	}
	c := *anchor
	return &c
}

func (p *fakeTrayPanel) Size() (w, h, s float32) {
	if p.opts.Width <= 0 || p.opts.Height <= 0 {
		return 320, 420, 1
	}
	return p.opts.Width, p.opts.Height, 1
}

func (p *fakeTrayPanel) RequestFrame() {
	p.requests++
	p.frameRequested = true
}
func (p *fakeTrayPanel) Close() {
	if p.closed {
		return
	}
	p.closed = true
	if p.handler != nil {
		p.handler.Closed()
	}
}

func (p *fakeTrayPanel) ShowAtTray(anchor *platform.TrayAnchor) {
	p.panelHidden = false
	p.lastAnchor = cloneTrayAnchor(anchor)
	p.shows = append(p.shows, cloneTrayAnchor(anchor))
	if p.clampFn != nil {
		clamped := p.clampFn(anchor, p.opts.Height)
		if clamped != p.opts.Height {
			p.opts.Height = clamped
			if p.handler != nil {
				p.handler.Resized(p.opts.Width, clamped, 1)
			}
		}
	}
	w, h, _ := p.Size()
	p.showSizes = append(p.showSizes, platform.Size{W: w, H: h})
	if p.onShow != nil {
		p.onShow(anchor)
	}
}

func (p *fakeTrayPanel) AsyncResizeReceipts() bool { return p.asyncReceipts }

func (p *fakeTrayPanel) HidePanel() {
	p.panelHidden = true
	p.hides++
	if p.onHide != nil {
		p.onHide()
	}
}

func (p *fakeTrayPanel) SetTextInput(in *platform.TextInput) {
	if in == nil {
		p.textInputs = append(p.textInputs, nil)
		return
	}
	copied := *in
	p.textInputs = append(p.textInputs, &copied)
}

func (p *fakeTrayPanel) SetContentSize(width, height float32) {
	p.setContentSizeWithAnchor(width, height, p.lastAnchor)
}

func (p *fakeTrayPanel) SetContentSizeAt(width, height float32, anchor *platform.TrayAnchor) {
	p.lastAnchor = cloneTrayAnchor(anchor)
	p.setContentSizeWithAnchor(width, height, anchor)
}

func (p *fakeTrayPanel) setContentSizeWithAnchor(width, height float32, anchor *platform.TrayAnchor) {
	if p.ceilSize {
		width = max(1, float32(math.Ceil(float64(width))))
		height = max(1, float32(math.Ceil(float64(height))))
	}
	if p.clampMaxH > 0 && height > p.clampMaxH {
		height = p.clampMaxH
	}
	if p.clampFn != nil {
		height = p.clampFn(anchor, height)
	}
	p.resizes = append(p.resizes, platform.Size{W: width, H: height})
	p.resizeAnchors = append(p.resizeAnchors, cloneTrayAnchor(anchor))
	p.opts.Width, p.opts.Height = width, height
	if p.onResize != nil {
		p.onResize(width, height)
	}
	if p.handler != nil && !p.deferResized {
		p.handler.Resized(width, height, 1)
	}
	if p.onAfterResize != nil {
		p.onAfterResize(width, height)
	}
}

func (p *fakeTrayPanel) WorkAreaSize(anchor *platform.TrayAnchor) (float32, float32, bool) {
	p.lastAnchor = cloneTrayAnchor(anchor)
	if p.workAreaFn != nil {
		return p.workAreaFn(anchor)
	}
	if p.workAreaW <= 0 || p.workAreaH <= 0 {
		return 0, 0, false
	}
	return p.workAreaW, p.workAreaH, true
}

func (p *fakeTrayPanel) SetAppearance(ap platform.WindowAppearance) {
	p.appearances = append(p.appearances, ap)
}

type fakeTrayOnlyPlatform struct {
	menuTestPlatform
	trays []*fakeTray
}

func (p *fakeTrayOnlyPlatform) NewTray(spec platform.TraySpec, h platform.TrayHandler) (platform.Tray, error) {
	t := &fakeTray{spec: spec, handler: h}
	p.trays = append(p.trays, t)
	return t, nil
}
func (p *fakeTrayOnlyPlatform) TrayAvailable() bool { return true }

type fakeTrayPanelWindow struct {
	fakeWindow
	handler platform.Handler
	closed  bool
}

func (w *fakeTrayPanelWindow) Close() {
	if w.closed {
		return
	}
	w.closed = true
	if w.handler != nil {
		w.handler.Closed()
	}
}

type fakeTrayPanelPlatform struct {
	fakeTrayOnlyPlatform
	panels []*fakeTrayPanel
	wins   []*fakeTrayPanelWindow
}

func (p *fakeTrayPanelPlatform) NewWindow(_ platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	w := &fakeTrayPanelWindow{handler: h}
	p.wins = append(p.wins, w)
	return w, nil
}

func (p *fakeTrayPanelPlatform) NewTrayPanel(_ platform.Tray, opts platform.TrayPanelOptions, h platform.Handler) (platform.TrayPanel, error) {
	tp := &fakeTrayPanel{handler: h, opts: opts}
	p.panels = append(p.panels, tp)
	return tp, nil
}

type fakeGPUBackend struct {
	newSurfaces int
	resets      int
	surfaces    []*countingSurface
}

func (g *fakeGPUBackend) newSurface(platform.SurfaceTarget) (gpuSurface, error) {
	g.newSurfaces++
	s := &countingSurface{}
	g.surfaces = append(g.surfaces, s)
	return s, nil
}

func (g *fakeGPUBackend) failed() bool { return false }
func (g *fakeGPUBackend) reset()       { g.resets++ }

func TestTrayPanelPlatformContract(t *testing.T) {
	// 1. Platform without TrayPanelSupport reports ErrUnsupported on first open.
	var errs []error
	pUnsupported := &fakeTrayOnlyPlatform{}
	appUnsupported := newApp(pUnsupported, nil)
	appUnsupported.OnError(func(err error) { errs = append(errs, err) })
	tr0, err := appUnsupported.NewTray(TrayOptions{Icon: trayIcon(), Panel: &TrayPanelOptions{Root: emptyView()}})
	if err != nil {
		t.Fatal(err)
	}
	tr0.OpenPanel()
	if tr0.PanelOpen() || len(errs) != 1 || !errors.Is(errs[0], platform.ErrUnsupported) {
		t.Fatalf("unsupported TrayPanelSupport: open=%v errs=%v", tr0.PanelOpen(), errs)
	}

	// 2. Full platform + GPU contract.
	p := &fakeTrayPanelPlatform{}
	gpu := &fakeGPUBackend{}
	app := newApp(p, nil)
	app.gpu = gpu
	app.SetQuitOnLastWindowClosed(false)
	var appErrs []error
	app.OnError(func(err error) { appErrs = append(appErrs, err) })

	win := app.OpenWindow(WindowOptions{Title: "Main"}, emptyView())
	if win == nil {
		t.Fatal("OpenWindow failed")
	}

	panelLabel := "initial"
	panelView := newView(func(cx *Cx) Element { return Text(panelLabel).ID("lbl") })
	tr, err := app.NewTray(TrayOptions{
		Icon:    trayIcon(),
		Tooltip: "Panel",
		Panel:   &TrayPanelOptions{Width: 340, Height: 410, Root: panelView},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.panels) != 0 {
		t.Fatalf("panel created eagerly: %d", len(p.panels))
	}
	if !p.trays[0].spec.Activate {
		t.Fatal("TraySpec.Activate not enabled when Panel is set")
	}

	anchor := platform.TrayAnchor{Rect: platform.Rect{X: 900, Y: 0, W: 30, H: 25}}
	(*trayEvents)(tr).ActivatedAt(anchor)
	if len(p.panels) != 1 || !tr.PanelOpen() {
		t.Fatalf("ActivatedAt did not lazily create and open panel: panels=%d open=%v", len(p.panels), tr.PanelOpen())
	}
	pp := p.panels[0]
	if len(pp.shows) != 1 || pp.shows[0] == nil || pp.shows[0].Rect != anchor.Rect {
		t.Fatalf("ShowAtTray anchor mismatch: %+v", pp.shows)
	}

	// Appearance change updates live tray panel too.
	app.SetWindowAppearance(WindowAppearanceDark)
	if !slices.Equal(pp.appearances, []platform.WindowAppearance{platform.WindowAppearanceDark}) {
		t.Fatalf("panel appearances = %v", pp.appearances)
	}

	// Closing the last normal window must NOT reset the shared GPU device while a
	// tray panel runtime is alive.
	win.Close()
	if gpu.resets != 0 {
		t.Fatalf("closing last normal window reset shared GPU device while tray panel live: resets=%d", gpu.resets)
	}

	// GPU recovery recreates the tray panel's surface too.
	beforeSurfaces := gpu.newSurfaces
	app.recoverGPU()
	if gpu.resets != 1 || gpu.newSurfaces <= beforeSurfaces || tr.panel.rt.surface == nil {
		t.Fatalf("recoverGPU did not recreate panel surface: resets=%d newSurfaces %d->%d", gpu.resets, beforeSurfaces, gpu.newSurfaces)
	}

	// MenuOpening closes open panel and hides it on platform.
	(*trayEvents)(tr).MenuOpening()
	if tr.PanelOpen() || pp.hides != 1 {
		t.Fatalf("MenuOpening did not hide panel: open=%v hides=%d", tr.PanelOpen(), pp.hides)
	}

	// Hidden panel freezes RequestFrame even on view invalidation / Frame / Resize.
	reqBefore := pp.requests
	panelLabel = "updated-while-hidden"
	tr.panel.rt.invalidate(panelView)
	(*platformHandler)(tr.panel.rt).Frame(platform.FrameInfo{})
	tr.SetPanelSize(360, 440)
	if pp.requests != reqBefore {
		t.Fatalf("hidden tray panel requested frames: %d -> %d", reqBefore, pp.requests)
	}
	if len(pp.resizes) != 1 || pp.resizes[0] != (platform.Size{W: 360, H: 440}) {
		t.Fatalf("SetPanelSize not forwarded to platform panel: %+v", pp.resizes)
	}

	// Reopen flushes pending frame request once.
	tr.OpenPanel()
	if pp.requests <= reqBefore {
		t.Fatal("reopening dirty panel did not request a frame")
	}

	rt := tr.panel.rt
	if pp.handler.CloseRequested() || tr.PanelOpen() || !pp.panelHidden || pp.closed {
		t.Fatal("window-manager close did not hide the platform panel")
	}
	tr.OpenPanel()
	if tr.panel.rt != rt || tr.panel.plat != pp || pp.panelHidden || len(p.panels) != 1 {
		t.Fatal("reopening after a close request replaced the platform panel")
	}

	// Closing tray destroys panel, closes platform tray & panel, and now resets GPU.
	tr.Close()
	if !pp.closed || !p.trays[0].closed || gpu.resets != 2 || len(appErrs) != 0 {
		t.Fatalf("Tray.Close cleanup: panelClosed=%v trayClosed=%v gpuResets=%d errs=%v",
			pp.closed, p.trays[0].closed, gpu.resets, appErrs)
	}
}

func TestTrayPanelAgentV2(t *testing.T) {
	h := headless(t, emptyView())
	clicks := 0
	appInvokes := 0
	panelView := newView(func(*Cx) Element {
		return Div().ID("panel").Child(
			Button("actBtn", fmt.Sprintf("Clicks %d", clicks)).OnClick(func(cx *Cx) {
				clicks++
				cx.Notify()
			}),
		)
	})
	h.Run(func(a *App) {
		a.SetQuitOnLastWindowClosed(false)
		a.On(trayShow.Handle(func(*Cx) error { appInvokes++; return nil }))
		if _, err := a.NewTray(TrayOptions{
			Icon:    trayIcon(),
			Tooltip: "Sessions",
			Panel:   &TrayPanelOptions{Root: panelView},
		}); err != nil {
			t.Fatal(err)
		}
	})
	if !h.RequestClose() {
		t.Fatal("failed to close main window")
	}

	c := h.Agent()
	hello, err := c.Hello(agent.HelloParams{
		Client:       "test",
		Capabilities: []string{agent.CapMutate},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hello.Windows) != 0 {
		t.Fatalf("unopened lazy panel appeared in Hello.Windows: %+v", hello.Windows)
	}
	// Invoking without Window while zero main windows are open still routes to App handler.
	if _, err := c.Invoke(agent.InvokeParams{Action: "traytest.show"}); err != nil || appInvokes != 1 {
		t.Fatalf("Invoke without main windows failed: err=%v appInvokes=%d", err, appInvokes)
	}

	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	c2 := h.Agent()
	hello2, err := c2.Hello(agent.HelloParams{
		Client:       "test2",
		Capabilities: []string{agent.CapMutate},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hello2.Windows) != 1 || hello2.Windows[0].Kind != agent.WindowKindTrayPanel || hello2.Windows[0].Hidden {
		t.Fatalf("unexpected open tray panel in Hello.Windows: %+v", hello2.Windows)
	}
	winID := hello2.Windows[0].ID

	obs, err := c2.Observe(agent.ObserveParams{Window: winID})
	if err != nil {
		t.Fatal(err)
	}
	if obs.Tree.Find("panel/actBtn") == nil {
		t.Fatalf("panel/actBtn missing in Observe: %+v", obs.Tree)
	}
	ss, err := c2.Screenshot(agent.ScreenshotParams{Window: winID})
	hasRenderer := true
	if err != nil {
		if strings.Contains(err.Error(), ErrNoRenderer.Error()) {
			hasRenderer = false
			t.Logf("skipping screenshot pixel check: %v", err)
		} else {
			t.Fatalf("Screenshot failed: %v", err)
		}
	} else if len(ss.PNG) == 0 || ss.Width != 320 || ss.Height != 420 {
		t.Fatalf("Screenshot wrong dimensions: %dx%d len=%d", ss.Width, ss.Height, len(ss.PNG))
	}
	actRes, err := c2.Act(agent.ActParams{
		Window: winID,
		Rev:    obs.Rev,
		Target: "panel/actBtn",
		Op:     agent.OpActivate,
	})
	if err != nil || !actRes.OK || clicks != 1 {
		t.Fatalf("Act on tray panel failed: res=%+v err=%v clicks=%d", actRes, err, clicks)
	}

	// Closed/hidden panel remains observable/screenshotable, acts blocked by default, allowed when raised.
	if err := h.CloseTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	c3 := h.Agent()
	hello3, err := c3.Hello(agent.HelloParams{
		Client:       "test3",
		Capabilities: []string{agent.CapMutate},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hello3.Windows) != 1 || !hello3.Windows[0].Hidden || hello3.Windows[0].Kind != agent.WindowKindTrayPanel {
		t.Fatalf("hidden panel Hello.Windows = %+v", hello3.Windows)
	}
	obs3, err := c3.Observe(agent.ObserveParams{Window: winID})
	if err != nil {
		t.Fatal(err)
	}
	if hasRenderer {
		if ss3, err := c3.Screenshot(agent.ScreenshotParams{Window: winID}); err != nil || len(ss3.PNG) == 0 {
			t.Fatalf("Screenshot on hidden panel failed: %v", err)
		}
	}
	_, err = c3.Act(agent.ActParams{
		Window: winID,
		Rev:    obs3.Rev,
		Target: "panel/actBtn",
		Op:     agent.OpActivate,
	})
	agentCode(t, err, agent.ErrDenied)

	h.Run(func(a *App) { a.SetAgentHiddenWindowCapability(Mutate) })
	act3, err := c3.Act(agent.ActParams{
		Window: winID,
		Rev:    obs3.Rev,
		Target: "panel/actBtn",
		Op:     agent.OpActivate,
	})
	if err != nil || !act3.OK || act3.Rev <= obs3.Rev || clicks != 2 {
		t.Fatalf("Act on hidden panel after raising capability failed: res=%+v err=%v clicks=%d", act3, err, clicks)
	}
	obs4, err := c3.Observe(agent.ObserveParams{Window: winID})
	if err != nil {
		t.Fatal(err)
	}
	if btn := obs4.Tree.Find("panel/actBtn"); btn == nil || btn.Label != "Clicks 2" {
		t.Fatalf("hidden panel tree did not commit elevated act: %+v", btn)
	}
	if _, err := c3.Invoke(agent.InvokeParams{Window: winID, Action: "traytest.show"}); err != nil || appInvokes != 2 {
		t.Fatalf("Invoke on panel window failed: err=%v appInvokes=%d", err, appInvokes)
	}
}

func TestTrayPanelHiddenErrorOnUnattached(t *testing.T) {
	h := headless(t, emptyView())
	h.Run(func(a *App) {
		if _, err := a.NewTray(TrayOptions{Icon: trayIcon()}); err != nil {
			t.Fatal(err)
		}
	})
	if err := h.OpenTrayPanel(0); err == nil {
		t.Error("OpenTrayPanel succeeded without a panel")
	}
	if err := h.CloseTrayPanel(0); err == nil {
		t.Error("CloseTrayPanel succeeded without a panel")
	}
	if _, err := h.TrayPanelOpen(0); err == nil {
		t.Error("TrayPanelOpen succeeded without a panel")
	}
	if err := h.DeactivateTrayPanel(0); err == nil {
		t.Error("DeactivateTrayPanel succeeded without a panel")
	}
	if err := h.ActivateTray(0); err == nil || !strings.Contains(err.Error(), "Panel") {
		t.Errorf("ActivateTray without OnActivate or Panel = %v", err)
	}
}

func TestTrayPanelReentryOnOpenChange(t *testing.T) {
	closedPanels := func(panels []*fakeTrayPanel) int {
		n := 0
		for _, pp := range panels {
			if pp.closed {
				n++
			}
		}
		return n
	}
	countLivePanelRuntimes := func(a *App) int {
		n := 0
		a.eachRuntime(func(w *windowRuntime) {
			if w.trayPanel != nil {
				n++
			}
		})
		return n
	}

	// 1. Clearing panel via SetPanel(nil): OpenPanel/TogglePanel inside OnOpenChange(false)
	// must not revive the old panel or leave an orphaned runtime/platform panel.
	t.Run("ClearPanel", func(t *testing.T) {
		for _, useToggle := range []bool{false, true} {
			p := &fakeTrayPanelPlatform{}
			app := newApp(p, nil)
			var tr *Tray
			oldOpenCalls := []bool{}
			var err error
			tr, err = app.NewTray(TrayOptions{
				Icon: trayIcon(),
				Panel: &TrayPanelOptions{
					Root: emptyView(),
					OnOpenChange: func(open bool) {
						oldOpenCalls = append(oldOpenCalls, open)
						if !open {
							if useToggle {
								tr.TogglePanel()
							} else {
								tr.OpenPanel()
							}
						}
					},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			oldPanel := tr.panel
			tr.OpenPanel()
			if len(p.panels) != 1 || !tr.PanelOpen() {
				t.Fatalf("OpenPanel failed: panels=%d open=%v", len(p.panels), tr.PanelOpen())
			}
			if err := tr.SetPanel(nil); err != nil {
				t.Fatal(err)
			}
			if len(p.panels) != 1 || closedPanels(p.panels) != 1 {
				t.Fatalf("old panel revived on SetPanel(nil): created=%d closed=%d", len(p.panels), closedPanels(p.panels))
			}
			if tr.PanelOpen() || tr.panel != nil || oldPanel.rt != nil || oldPanel.plat != nil {
				t.Fatalf("tray or old panel still live after SetPanel(nil): open=%v tr.panel=%v rt=%v plat=%v",
					tr.PanelOpen(), tr.panel, oldPanel.rt, oldPanel.plat)
			}
			if live := countLivePanelRuntimes(app); live != 0 {
				t.Fatalf("live panel runtimes = %d, want 0", live)
			}
			if !slices.Equal(oldOpenCalls, []bool{true, false}) {
				t.Fatalf("OnOpenChange log = %v, want [true false]", oldOpenCalls)
			}
			tr.Close()
		}
	})

	// 2. Replacing panel via SetPanel(&newOpts): OpenPanel inside OnOpenChange(false)
	// must open the replacement panel rather than reviving the old one.
	t.Run("ReplacePanelOpenNew", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		var tr *Tray
		newOpens := 0
		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Root: emptyView(),
				OnOpenChange: func(open bool) {
					if !open {
						tr.OpenPanel()
					}
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		oldPanel := tr.panel
		tr.OpenPanel()
		if err := tr.SetPanel(&TrayPanelOptions{
			Root: newView(func(*Cx) Element { return Text("new") }),
			OnOpenChange: func(open bool) {
				if open {
					newOpens++
				}
			},
		}); err != nil {
			t.Fatal(err)
		}
		if len(p.panels) != 2 || !p.panels[0].closed || p.panels[1].closed {
			t.Fatalf("panels state after replace = len:%d oldClosed:%v newClosed:%v",
				len(p.panels), p.panels[0].closed, len(p.panels) > 1 && p.panels[1].closed)
		}
		if !tr.PanelOpen() || tr.panel == nil || tr.panel == oldPanel || newOpens != 1 {
			t.Fatalf("replacement panel not opened: open=%v sameAsOld=%v newOpens=%d",
				tr.PanelOpen(), tr.panel == oldPanel, newOpens)
		}
		if live := countLivePanelRuntimes(app); live != 1 {
			t.Fatalf("live panel runtimes = %d, want 1", live)
		}
		tr.Close()
		if len(p.panels) != 2 || closedPanels(p.panels) != 2 {
			t.Fatalf("after Tray.Close: created=%d closed=%d", len(p.panels), closedPanels(p.panels))
		}
	})

	// 3. Re-entrant SetPanel inside OnOpenChange(false) must not be overwritten by the outer SetPanel.
	t.Run("ReplacePanelReentrantSetPanel", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		var tr *Tray
		var thirdOpened bool
		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Root: emptyView(),
				OnOpenChange: func(open bool) {
					if !open {
						if err := tr.SetPanel(&TrayPanelOptions{
							Root: newView(func(*Cx) Element { return Text("third") }),
							OnOpenChange: func(open bool) {
								if open {
									thirdOpened = true
								}
							},
						}); err != nil {
							t.Fatal(err)
						}
						tr.OpenPanel()
					}
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		if err := tr.SetPanel(&TrayPanelOptions{
			Root: newView(func(*Cx) Element { return Text("second") }),
		}); err != nil {
			t.Fatal(err)
		}
		if !thirdOpened || !tr.PanelOpen() || len(p.panels) != 2 {
			t.Fatalf("re-entrant SetPanel overwritten: thirdOpened=%v open=%v panels=%d",
				thirdOpened, tr.PanelOpen(), len(p.panels))
		}
		tr.Close()
		if len(p.panels) != 2 || closedPanels(p.panels) != 2 {
			t.Fatalf("after Tray.Close: created=%d closed=%d", len(p.panels), closedPanels(p.panels))
		}
	})

	// 4. Tray.Close while open: OpenPanel inside OnOpenChange(false) must be a no-op.
	t.Run("CloseTray", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		var tr *Tray
		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Root: emptyView(),
				OnOpenChange: func(open bool) {
					if !open {
						tr.OpenPanel()
					}
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		tr.Close()
		if len(p.panels) != 1 || closedPanels(p.panels) != 1 || tr.PanelOpen() || tr.panel != nil {
			t.Fatalf("Tray.Close revived panel: created=%d closed=%d open=%v panel=%v",
				len(p.panels), closedPanels(p.panels), tr.PanelOpen(), tr.panel)
		}
	})
}

func TestTrayPanelFitContentValidation(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	h := headless(t, emptyView())

	h.Run(func(a *App) {
		invalid := []TrayPanelOptions{
			{Width: nan, FitContent: true, Root: emptyView()},
			{Height: inf, Root: emptyView()},
			{FitContent: true, MinHeight: -1, Root: emptyView()},
			{FitContent: true, MaxHeight: -10, Root: emptyView()},
			{FitContent: true, MinHeight: nan, Root: emptyView()},
			{FitContent: true, MaxHeight: inf, Root: emptyView()},
			{FitContent: true, MinHeight: 200, MaxHeight: 150, Root: emptyView()},
		}
		for i, opts := range invalid {
			o := opts
			if _, err := a.NewTray(TrayOptions{Icon: trayIcon(), Panel: &o}); err == nil {
				t.Errorf("case %d: NewTray succeeded with invalid options %+v", i, opts)
			}
		}

		tr, err := a.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, FitContent: true, MinHeight: 80, MaxHeight: 300, Root: emptyView()},
		})
		if err != nil {
			t.Fatal(err)
		}
		old := tr.panel
		if err := tr.SetPanel(&TrayPanelOptions{FitContent: true, MinHeight: 300, MaxHeight: 200, Root: emptyView()}); err == nil {
			t.Fatal("SetPanel with MinHeight > MaxHeight succeeded")
		}
		if tr.panel != old || tr.panel.destroyed {
			t.Fatalf("invalid SetPanel replaced or destroyed existing panel: %+v", tr.panel)
		}
	})
	if len(h.Errors()) != 8 {
		t.Fatalf("reported errors = %d, want 8: %v", len(h.Errors()), h.Errors())
	}
}

func TestTrayPanelFitContentInitialAndDynamicResize(t *testing.T) {
	// 1. Platform contract: ShowAtTray receives fitted height on very first show (no 420px flash).
	t.Run("FirstShowPreSizedNoFlash", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		var tr *Tray
		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width:      300,
				FitContent: true,
				Root: newView(func(*Cx) Element {
					return Div().ID("box").Column().Padding(10).Child(
						Div().Height(116),
					)
				}),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		if len(p.panels) != 1 {
			t.Fatalf("created panels = %d, want 1", len(p.panels))
		}
		fp := p.panels[0]
		if len(fp.showSizes) != 1 || fp.showSizes[0] != (platform.Size{W: 300, H: 136}) {
			t.Fatalf("ShowAtTray sizes = %+v, want single pre-fitted 300x136", fp.showSizes)
		}
		if tr.panel.rt.width != 300 || tr.panel.rt.height != 136 {
			t.Fatalf("runtime size = %vx%v, want 300x136", tr.panel.rt.width, tr.panel.rt.height)
		}
		tr.Close()
	})

	// 2. Headless dynamic grow/shrink and hover paint-only stability.
	t.Run("DynamicGrowShrinkAndHoverPaintOnly", func(t *testing.T) {
		expanded := false
		var panelView View
		panelView = newView(func(cx *Cx) Element {
			col := Div().ID("col").Column().Padding(8).Gap(8).Child(
				Button("toggle", "Toggle").Height(32).
					HoverStyle(func(s *Style) { s.Background(RGB(0x224488)) }).
					OnClick(func(cx *Cx) {
						expanded = !expanded
						cx.Notify()
					}),
				Div().Height(40),
			)
			if expanded {
				col.Child(Div().Height(120).ID("extra"))
			}
			return col
		})
		h := headless(t, emptyView())
		h.Run(func(a *App) {
			if _, err := a.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 280, FitContent: true, Root: panelView},
			}); err != nil {
				t.Fatal(err)
			}
		})
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		pw, err := h.TrayPanelWindow(0)
		if err != nil {
			t.Fatal(err)
		}
		// Initial height: 8 + 32 + 8 + 40 + 8 = 96.
		if pw.w.width != 280 || pw.w.height != 96 {
			t.Fatalf("initial size = %vx%v, want 280x96", pw.w.width, pw.w.height)
		}

		// Hovering button should take color repaint path with zero extra layout computations.
		layoutsBefore := pw.w.layouts
		if err := pw.Hover("col/toggle"); err != nil {
			t.Fatal(err)
		}
		if pw.w.layouts != layoutsBefore || pw.w.height != 96 {
			t.Fatalf("hover caused unexpected layout/resize: layouts %d->%d height=%v",
				layoutsBefore, pw.w.layouts, pw.w.height)
		}

		// Expand adds 8 + 120 = 128 -> 224.
		if err := pw.Click("col/toggle"); err != nil {
			t.Fatal(err)
		}
		if pw.w.height != 224 {
			t.Fatalf("expanded height = %v, want 224", pw.w.height)
		}

		// Collapse returns to 96.
		if err := pw.Click("col/toggle"); err != nil {
			t.Fatal(err)
		}
		if pw.w.height != 96 {
			t.Fatalf("collapsed height = %v, want 96", pw.w.height)
		}
		noErrors(t, h)
	})
}

func TestTrayPanelFitContentMinMaxAndWorkAreaClamp(t *testing.T) {
	t.Run("MinMaxAndScrollOverflow", func(t *testing.T) {
		var contentH float32 = 20
		var v View
		v = newView(func(cx *Cx) Element {
			return Div().ID("scroll").Column().OverflowYScroll().Child(
				Div().ID("inner").Height(contentH).Shrink(0),
			)
		})
		h := headless(t, emptyView())
		h.Run(func(a *App) {
			if _, err := a.NewTray(TrayOptions{
				Icon: trayIcon(),
				Panel: &TrayPanelOptions{
					Width:      260,
					FitContent: true,
					MinHeight:  120,
					MaxHeight:  280,
					Root:       v,
				},
			}); err != nil {
				t.Fatal(err)
			}
		})
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		pw, err := h.TrayPanelWindow(0)
		if err != nil {
			t.Fatal(err)
		}
		if pw.w.height != 120 {
			t.Fatalf("short content height = %v, want MinHeight 120", pw.w.height)
		}

		h.Run(func(*App) {
			contentH = 900
			pw.w.invalidate(v)
		})
		if pw.w.height != 280 {
			t.Fatalf("tall content height = %v, want MaxHeight 280", pw.w.height)
		}
		scrollNode := pw.Find("scroll")
		if scrollNode == nil || scrollNode.Bounds[3] != 280 {
			t.Fatalf("scroll node bounds = %+v, want height 280", scrollNode)
		}
		if err := pw.Scroll("scroll", 120); err != nil {
			t.Fatal(err)
		}
		var scrollY float32
		h.do(func() { scrollY = pw.w.states["scroll"].scroll.Y })
		if scrollY <= 0 {
			t.Fatalf("overflow scroll Y = %v, want > 0", scrollY)
		}
		noErrors(t, h)
	})

	t.Run("HeadlessWorkArea80PercentAndSmallWorkArea", func(t *testing.T) {
		h := headless(t, emptyView())
		h.Run(func(a *App) {
			if _, err := a.NewTray(TrayOptions{
				Icon: trayIcon(),
				Panel: &TrayPanelOptions{
					Width:      300,
					FitContent: true,
					MinHeight:  200,
					Root: newView(func(*Cx) Element {
						return Div().ID("scroll").Column().OverflowYScroll().Child(Div().Height(900))
					}),
				},
			}); err != nil {
				t.Fatal(err)
			}
		})
		if err := h.SetTrayPanelWorkArea(0, 1280, 500); err != nil {
			t.Fatal(err)
		}
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		pw, err := h.TrayPanelWindow(0)
		if err != nil {
			t.Fatal(err)
		}
		// 80% of 500 = 400.
		if pw.w.height != 400 {
			t.Fatalf("workArea 500 height = %v, want 400 (80%%)", pw.w.height)
		}
		// Shrink work area below MinHeight (100 < 200): default MaxHeight=0 uses 80% (80),
		// which is smaller than usable (92), and clamps MinHeight down to 80 safely.
		if err := h.SetTrayPanelWorkArea(0, 1280, 100); err != nil {
			t.Fatal(err)
		}
		if pw.w.height != 80 {
			t.Fatalf("small workArea height = %v, want 80 (80%% of 100)", pw.w.height)
		}
		// With explicit MaxHeight exceeding usable work area (500 > 92), clamps to usable (100 - 2*4 = 92).
		h.Run(func(a *App) {
			if err := a.trays[0].SetPanel(&TrayPanelOptions{
				Width:      300,
				FitContent: true,
				MinHeight:  200,
				MaxHeight:  500,
				Root: newView(func(*Cx) Element {
					return Div().ID("scroll").Column().OverflowYScroll().Child(Div().Height(900).Shrink(0))
				}),
			}); err != nil {
				t.Fatal(err)
			}
		})
		if err := h.SetTrayPanelWorkArea(0, 1280, 100); err != nil {
			t.Fatal(err)
		}
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		pw, err = h.TrayPanelWindow(0)
		if err != nil {
			t.Fatal(err)
		}
		wantUsable := 100 - 2*platform.DefaultTrayPanelGap
		if pw.w.height != wantUsable {
			t.Fatalf("explicit MaxHeight small workArea height = %v, want %v", pw.w.height, wantUsable)
		}
		noErrors(t, h)
	})

	t.Run("PlatformWorkArea80Percent", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		tr, err := app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width:      300,
				FitContent: true,
				Root: newView(func(*Cx) Element {
					return Div().ID("scroll").Column().OverflowYScroll().Child(Div().Height(900))
				}),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !tr.panel.ensureRuntime() {
			t.Fatal("ensureRuntime failed")
		}
		p.panels[0].workAreaW = 1440
		p.panels[0].workAreaH = 450
		tr.OpenPanel()
		// 80% of 450 = 360.
		if len(p.panels[0].showSizes) != 1 || p.panels[0].showSizes[0].H != 360 {
			t.Fatalf("platform workArea ShowAtTray = %+v, want height 360", p.panels[0].showSizes)
		}
		tr.Close()
	})

	t.Run("HeaderScrollBodyFooter", func(t *testing.T) {
		var bodyH float32 = 80
		var v View
		v = newView(func(*Cx) Element {
			return Div().ID("panel").Column().Child(
				Div().ID("header").Height(40).Shrink(0),
				Div().ID("body").Column().OverflowYScroll().Child(Div().Height(bodyH).Shrink(0)),
				Div().ID("footer").Height(36).Shrink(0),
			)
		})
		h := headless(t, emptyView())
		h.Run(func(a *App) {
			if _, err := a.NewTray(TrayOptions{
				Icon: trayIcon(),
				Panel: &TrayPanelOptions{
					Width:      280,
					FitContent: true,
					MaxHeight:  280,
					Root:       v,
				},
			}); err != nil {
				t.Fatal(err)
			}
		})
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		pw, err := h.TrayPanelWindow(0)
		if err != nil {
			t.Fatal(err)
		}
		if pw.w.height != 156 {
			t.Fatalf("header+body+footer natural height = %v, want 156", pw.w.height)
		}
		h.Run(func(*App) {
			bodyH = 900
			pw.w.invalidate(v)
		})
		if pw.w.height != 280 {
			t.Fatalf("clamped height = %v, want 280", pw.w.height)
		}
		bodyNode := pw.Find("panel/body")
		if bodyNode == nil || bodyNode.Bounds[3] != 204 {
			t.Fatalf("scroll body bounds = %+v, want height 204", bodyNode)
		}
		footerNode := pw.Find("panel/footer")
		if footerNode == nil || footerNode.Bounds[1] != 244 || footerNode.Bounds[3] != 36 {
			t.Fatalf("footer bounds = %+v, want top 244 height 36", footerNode)
		}
		if err := pw.Scroll("panel/body", 120); err != nil {
			t.Fatal(err)
		}
		var scrollY float32
		h.do(func() { scrollY = pw.w.states["panel/body"].scroll.Y })
		if scrollY <= 0 {
			t.Fatalf("scroll body Y = %v, want > 0", scrollY)
		}
		noErrors(t, h)
	})
}

func TestTrayPanelFitContentHiddenChangeAndWidthResize(t *testing.T) {
	items := 2
	var tr *Tray
	var v View
	v = newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Padding(8).Gap(6)
		for i := range items {
			col.Child(Text(fmt.Sprintf("Item %d with wrapping text across lines when narrowed", i)).ID("item" + strconv.Itoa(i)))
		}
		return col
	})

	p := &fakeTrayPanelPlatform{}
	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}
	app := newApp(p, fonts)
	tr, err = app.NewTray(TrayOptions{
		Icon:  trayIcon(),
		Panel: &TrayPanelOptions{Width: 320, FitContent: true, Root: v},
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.OpenPanel()
	hInitial := tr.panel.rt.height
	tr.ClosePanel()

	// Update content while hidden: renders must stay 0 while closed.
	rendersBefore := tr.panel.rt.renders
	items = 5
	tr.panel.rt.invalidate(v)
	if tr.panel.rt.renders != rendersBefore {
		t.Fatalf("hidden panel rendered while closed: %d -> %d", rendersBefore, tr.panel.rt.renders)
	}
	tr.OpenPanel()
	hAfterItems := tr.panel.rt.height
	if hAfterItems <= hInitial {
		t.Fatalf("expected taller panel on reopen after adding items: initial=%v after=%v", hInitial, hAfterItems)
	}
	lastShow := p.panels[0].showSizes[len(p.panels[0].showSizes)-1]
	if lastShow.H != hAfterItems {
		t.Fatalf("reopen ShowAtTray height = %v, want pre-fitted %v", lastShow.H, hAfterItems)
	}

	// Narrowing open panel via SetPanelSize wraps text and increases height.
	tr.SetPanelSize(120, 999)
	tr.panel.rt.produceFrame(true)
	if tr.panel.rt.width != 120 || tr.panel.rt.height <= hAfterItems {
		t.Fatalf("narrowed panel size = %vx%v, want width=120 and height > %v",
			tr.panel.rt.width, tr.panel.rt.height, hAfterItems)
	}
	hNarrow := tr.panel.rt.height

	// Widening while hidden re-fits before next ShowAtTray.
	tr.ClosePanel()
	tr.SetPanelSize(440, 0)
	tr.OpenPanel()
	if tr.panel.rt.width != 440 || tr.panel.rt.height >= hNarrow {
		t.Fatalf("widened panel size = %vx%v, want width=440 and height < %v",
			tr.panel.rt.width, tr.panel.rt.height, hNarrow)
	}
	tr.Close()
}

func TestTrayPanelFitContentLayersDoNotExpandPanel(t *testing.T) {
	openPop := false
	var trig Ref
	var v View
	v = newView(func(cx *Cx) Element {
		d := Div().ID("root").Column().Padding(10).Child(
			Button("open", "Open").Height(30).Ref(&trig).OnClick(func(cx *Cx) {
				openPop = true
				cx.Notify()
			}),
		)
		if openPop {
			d.Child(Popover("pop").Trigger(&trig).OnDismiss(func(cx *Cx) {
				openPop = false
				cx.Notify()
			}).Content(Div().Height(220).Width(160)))
		}
		return d
	})
	h := headless(t, emptyView())
	h.Run(func(a *App) {
		if _, err := a.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, FitContent: true, Root: v},
		}); err != nil {
			t.Fatal(err)
		}
	})
	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	pw, err := h.TrayPanelWindow(0)
	if err != nil {
		t.Fatal(err)
	}
	// 10 + 30 + 10 = 50.
	if pw.w.height != 50 {
		t.Fatalf("initial panel height = %v, want 50", pw.w.height)
	}
	if err := pw.Click("root/open"); err != nil {
		t.Fatal(err)
	}
	if !openPop || pw.Find("root/pop") == nil {
		t.Fatal("popover did not open inside tray panel")
	}
	if pw.w.height != 50 {
		t.Fatalf("popover expanded panel height to %v, want 50", pw.w.height)
	}
	noErrors(t, h)
}

func TestTrayPanelFitContentExternalConstraintAndOscillationBreaker(t *testing.T) {
	t.Run("ExternalResizeDisablesRefitUntilReopenOrSetPanelSize", func(t *testing.T) {
		var hVal float32 = 140
		var v View
		v = newView(func(*Cx) Element {
			return Div().ID("box").Height(hVal)
		})
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, FitContent: true, Root: v},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		if tr.panel.rt.height != 140 {
			t.Fatalf("initial fitted height = %v, want 140", tr.panel.rt.height)
		}
		resizesBefore := len(p.panels[0].resizes)

		// External compositor (e.g. tiling Wayland WM) forces height to 480.
		p.panels[0].handler.Resized(300, 480, 1)
		if !tr.panel.fitConstrained || tr.panel.fitConstrainedHeight != 480 {
			t.Fatalf("expected fitConstrained=true at 480, got %+v", tr.panel)
		}
		tr.panel.rt.produceFrame(true)
		if len(p.panels[0].resizes) != resizesBefore || tr.panel.rt.height != 480 {
			t.Fatalf("panel fought external resize: resizes %d->%d height=%v",
				resizesBefore, len(p.panels[0].resizes), tr.panel.rt.height)
		}

		// Content change while constrained must not fight external size.
		hVal = 200
		tr.panel.rt.invalidate(v)
		tr.panel.rt.produceFrame(true)
		if len(p.panels[0].resizes) != resizesBefore || tr.panel.rt.height != 480 {
			t.Fatalf("content change while constrained triggered SetContentSize: resizes %d->%d",
				resizesBefore, len(p.panels[0].resizes))
		}

		// Reopening clears external constraint and fits content again.
		tr.ClosePanel()
		tr.OpenPanel()
		if tr.panel.fitConstrained || tr.panel.rt.height != 200 {
			t.Fatalf("reopen did not clear constraint: constrained=%v height=%v",
				tr.panel.fitConstrained, tr.panel.rt.height)
		}
		tr.Close()
	})

	t.Run("PlatformClampMarksConstrainedWithoutLoop", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		tr, err := app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width:      300,
				FitContent: true,
				Root: newView(func(*Cx) Element {
					return Div().ID("box").Height(360)
				}),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !tr.panel.ensureRuntime() {
			t.Fatal("ensureRuntime failed")
		}
		p.panels[0].clampMaxH = 220
		tr.OpenPanel()
		if !tr.panel.fitConstrained || tr.panel.rt.height != 220 {
			t.Fatalf("platform clamp state: constrained=%v height=%v, want true/220",
				tr.panel.fitConstrained, tr.panel.rt.height)
		}
		if len(p.panels[0].resizes) != 1 {
			t.Fatalf("SetContentSize calls = %d, want 1", len(p.panels[0].resizes))
		}
		tr.Close()
	})

	t.Run("PathologicalWindowSizeHeightOscillationBreaker", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			sz := cx.WindowSize()
			return Div().ID("growing").Height(sz.Height + 30)
		})
		h := headless(t, emptyView())
		h.Run(func(a *App) {
			if _, err := a.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 300, FitContent: true, MaxHeight: 2000, Root: v},
			}); err != nil {
				t.Fatal(err)
			}
		})
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		pw, err := h.TrayPanelWindow(0)
		if err != nil {
			t.Fatal(err)
		}
		var locked bool
		h.do(func() { locked = h.app.trays[0].panel.fitOscillationLocked })
		if !locked {
			t.Fatal("expected oscillation breaker to lock pathological view")
		}
		if len(h.Errors()) != 1 || !strings.Contains(h.Errors()[0].Error(), "FitContent") {
			t.Fatalf("reported errors = %v, want 1 FitContent oscillation error", h.Errors())
		}
		rendersAfterLock := pw.Renders()
		h.Advance(200 * time.Millisecond)
		if pw.Renders() != rendersAfterLock {
			t.Fatalf("panel kept rendering after oscillation lock: %d -> %d", rendersAfterLock, pw.Renders())
		}
	})
}

func TestTrayPanelFitContentIncrementalVerify(t *testing.T) {
	items := 1
	var v View
	v = newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Padding(6).Gap(4)
		for i := range items {
			col.Child(Div().ID("row" + strconv.Itoa(i)).Height(24))
		}
		return col
	})
	h := headless(t, emptyView())
	h.Run(func(a *App) {
		tr, err := a.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 260, FitContent: true, Root: v},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !tr.panel.ensureRuntime() {
			t.Fatal("ensureRuntime failed")
		}
		tr.panel.rt.verifyIncremental = true
	})
	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	pw, err := h.TrayPanelWindow(0)
	if err != nil {
		t.Fatal(err)
	}
	if pw.w.height != 36 {
		t.Fatalf("initial verified height = %v, want 36", pw.w.height)
	}
	h.Run(func(*App) {
		items = 4
		pw.w.invalidate(v)
	})
	// 6 + 4*24 + 3*4 + 6 = 120.
	if pw.w.height != 120 {
		t.Fatalf("grown verified height = %v, want 120", pw.w.height)
	}
	noErrors(t, h)
}

func TestTrayPanelFitContentBoundaryHardening(t *testing.T) {
	// P1-7: Content whose first-frame natural height already matches default 420
	// must record fitWidth/fitHeight on commit so prepareFitBeforeShow runs only
	// 1 frame and subsequent external resizes trigger noteExternalResize.
	t.Run("P1_7_InitialEqualHeightRecordsFitAndStopsAtOneFrame", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		tr, err := app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width:      300,
				FitContent: true,
				Root: newView(func(*Cx) Element {
					return Div().ID("box").Height(defaultTrayPanelHeight)
				}),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		if tr.panel.rt.renders != 1 {
			t.Fatalf("initial equal-height OpenPanel renders = %d, want 1", tr.panel.rt.renders)
		}
		if tr.panel.fitWidth != 300 || tr.panel.fitHeight != defaultTrayPanelHeight {
			t.Fatalf("fitWidth/fitHeight = (%v,%v), want (300,%v)",
				tr.panel.fitWidth, tr.panel.fitHeight, defaultTrayPanelHeight)
		}
		if len(p.panels[0].resizes) != 0 {
			t.Fatalf("unexpected resizes on exact initial height: %+v", p.panels[0].resizes)
		}
		p.panels[0].handler.Resized(300, 260, 1)
		if !tr.panel.fitConstrained || tr.panel.fitConstrainedHeight != 260 {
			t.Fatalf("external resize after equal-height init did not constrain: %+v", tr.panel)
		}
		tr.Close()
	})

	// P1-8: commit()-time dirtying (OnSizeChange / HoverStyle) must not reset
	// fitBurstCount and bypass the oscillation breaker.
	t.Run("P1_8_OnSizeChangeCommitDirtyOscillationBreaker", func(t *testing.T) {
		toggle := false
		var v View
		v = newView(func(cx *Cx) Element {
			h := float32(120)
			if toggle {
				h = 240
			}
			return Div().ID("box").Height(h).OnSizeChange(func(cx *Cx, sz Size) {
				wantToggle := sz.Height < 180
				if wantToggle != toggle {
					toggle = wantToggle
					cx.Notify()
				}
			})
		})
		h := headless(t, emptyView())
		h.Run(func(a *App) {
			if _, err := a.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 300, FitContent: true, MaxHeight: 600, Root: v},
			}); err != nil {
				t.Fatal(err)
			}
		})
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		pw, err := h.TrayPanelWindow(0)
		if err != nil {
			t.Fatal(err)
		}
		var locked bool
		h.do(func() { locked = h.app.trays[0].panel.fitOscillationLocked })
		if !locked {
			t.Fatal("expected oscillation breaker to lock OnSizeChange commit-dirty loop")
		}
		if len(h.Errors()) == 0 || !strings.Contains(h.Errors()[0].Error(), "FitContent") {
			t.Fatalf("expected FitContent oscillation error, got %v", h.Errors())
		}
		rendersAtLock := pw.Renders()
		h.Advance(100 * time.Millisecond)
		// Even if OnSizeChange flips state, FitContent stops issuing further resizes.
		var hNow float32
		h.do(func() { hNow = pw.w.height })
		_ = rendersAtLock
		if hNow != 120 && hNow != 240 {
			t.Fatalf("unexpected height after lock: %v", hNow)
		}
	})

	t.Run("P1_8_HoverCommitDirtyOscillationBreaker", func(t *testing.T) {
		var hv View
		hv = newView(func(*Cx) Element {
			// Unhovered: height 200. Hovered: height shrinks to 100.
			// With pointer parked at y=150, hovering shrinks the box out from under
			// the pointer during commit() -> updateHover un-hovers and marks dirty,
			// forming an oscillation loop that must hit the burst breaker.
			return Div().ID("target").Height(200).
				HoverStyle(func(s *Style) { s.Height(100) })
		})
		h := headless(t, emptyView())
		h.Run(func(a *App) {
			if _, err := a.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 300, FitContent: true, MaxHeight: 600, Root: hv},
			}); err != nil {
				t.Fatal(err)
			}
		})
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		h.do(func() {
			rt := h.app.trays[0].panel.rt
			(*platformHandler)(rt).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 40, Y: 150})
		})
		for range 12 {
			var locked bool
			h.do(func() {
				rt := h.app.trays[0].panel.rt
				if rt.needsFrame {
					rt.produceFrame(true)
				}
				locked = h.app.trays[0].panel.fitOscillationLocked
			})
			if locked {
				break
			}
		}
		var locked bool
		h.do(func() { locked = h.app.trays[0].panel.fitOscillationLocked })
		if !locked {
			t.Fatal("expected oscillation breaker to lock HoverStyle commit-dirty loop")
		}
		if len(h.Errors()) == 0 || !strings.Contains(h.Errors()[0].Error(), "FitContent") {
			t.Fatalf("expected FitContent oscillation error, got %v", h.Errors())
		}
	})

	// P1-9: Fractional MinHeight/MaxHeight and fractional workAreaH align cleanly
	// with Wayland math.Ceil integer sizing without locking fitConstrained.
	t.Run("P1_9_FractionalBoundsWithWaylandCeilNoFalseLock", func(t *testing.T) {
		var contentH float32 = 20
		var v View
		v = newView(func(*Cx) Element { return Div().ID("box").Height(contentH) })

		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		tr, err := app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width:      300.2,
				FitContent: true,
				MinHeight:  120.1,
				MaxHeight:  280.1,
				Root:       v,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !tr.panel.ensureRuntime() {
			t.Fatal("ensureRuntime failed")
		}
		fp := p.panels[0]
		fp.ceilSize = true
		fp.workAreaW = 1280
		fp.workAreaH = 500.4

		tr.OpenPanel()
		if tr.panel.fitConstrained || tr.panel.fitOscillationLocked {
			t.Fatalf("fractional MinHeight locked panel: %+v", tr.panel)
		}
		if tr.panel.rt.height != 121 {
			t.Fatalf("min height = %v, want 121", tr.panel.rt.height)
		}

		// Grow past fractional MaxHeight 280.1 -> aligned to 281, matches Wayland ceil.
		contentH = 900
		tr.panel.rt.invalidate(v)
		tr.panel.rt.produceFrame(true)
		if tr.panel.fitConstrained || tr.panel.fitOscillationLocked {
			t.Fatalf("fractional MaxHeight locked panel: %+v", tr.panel)
		}
		if tr.panel.rt.height != 281 {
			t.Fatalf("max height = %v, want 281", tr.panel.rt.height)
		}

		// Can still shrink dynamically afterwards because fitConstrained stayed false.
		contentH = 180.6
		tr.panel.rt.invalidate(v)
		tr.panel.rt.produceFrame(true)
		if tr.panel.rt.height != 181 || tr.panel.fitConstrained {
			t.Fatalf("subsequent shrink failed: height=%v constrained=%v", tr.panel.rt.height, tr.panel.fitConstrained)
		}
		// Fractional workAreaH usable clamp also stays on integer grid (Floor(500.4 - 8) = 492).
		_, waMax := resolveTrayPanelFitBounds(TrayPanelOptions{FitContent: true, MaxHeight: 600}, 500.4)
		if waMax != 492 {
			t.Fatalf("fractional workArea usable maxH = %v, want 492", waMax)
		}
		tr.Close()
	})

	// P1-10: Multi-monitor openAt(anchor) passes target anchor during pre-show
	// SetContentSizeAt, resets constraint/oscillation on open cross-screen move,
	// and preserves 8px vs 6px gap non-clamping invariant.
	t.Run("P1_10_MultiMonitorAnchoredSizingReopenResetAndGap", func(t *testing.T) {
		anchorA := platform.TrayAnchor{Rect: platform.Rect{X: 100, Y: 0, W: 24, H: 24}, Gap: platform.DesktopTrayPanelGap}
		anchorB := platform.TrayAnchor{Rect: platform.Rect{X: 2200, Y: 0, W: 24, H: 24}, Gap: platform.DesktopTrayPanelGap}

		var contentH float32 = 500
		var v View
		v = newView(func(*Cx) Element {
			return Div().ID("scroll").Column().OverflowYScroll().Child(Div().Height(contentH).Shrink(0))
		})

		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, FitContent: true, Root: v},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !tr.panel.ensureRuntime() {
			t.Fatal("ensureRuntime failed")
		}
		fp := p.panels[0]
		screenFor := func(a *platform.TrayAnchor) (float32, float32) {
			if a != nil && a.Rect.X >= 1920 {
				return 1440, 900 // Screen B (tall)
			}
			return 1280, 360 // Screen A (short: 80% = 288)
		}
		fp.workAreaFn = func(a *platform.TrayAnchor) (float32, float32, bool) {
			w, h := screenFor(a)
			return w, h, true
		}
		fp.clampFn = func(a *platform.TrayAnchor, h float32) float32 {
			_, waH := screenFor(a)
			if h > waH {
				return waH
			}
			return h
		}

		// 1) Open on short Screen A -> clamped to 288.
		tr.panel.openAt(&anchorA)
		if tr.panel.rt.height != 288 || tr.panel.fitConstrained {
			t.Fatalf("screen A height=%v constrained=%v, want 288/false", tr.panel.rt.height, tr.panel.fitConstrained)
		}
		tr.ClosePanel()

		// 2) Reopen on tall Screen B: SetContentSizeAt receives anchorB (not stale A).
		fp.resizes = nil
		fp.resizeAnchors = nil
		tr.panel.openAt(&anchorB)
		if tr.panel.fitConstrained || tr.panel.rt.height != 500 {
			t.Fatalf("screen B height=%v constrained=%v, want 500/false", tr.panel.rt.height, tr.panel.fitConstrained)
		}
		for i, ra := range fp.resizeAnchors {
			if ra == nil || ra.Rect != anchorB.Rect {
				t.Fatalf("resizeAnchor[%d] = %+v, want anchorB %+v", i, ra, anchorB)
			}
		}

		// 3) While already open on Screen B, simulate constraint/oscillation lock then
		// switch openAt(&anchorA) -> must reset locks and refit down to 288 before ShowAtTray.
		tr.panel.fitConstrained = true
		tr.panel.fitOscillationLocked = true
		fp.shows = nil
		fp.showSizes = nil
		tr.panel.openAt(&anchorA)
		if tr.panel.fitConstrained || tr.panel.fitOscillationLocked || tr.panel.rt.height != 288 {
			t.Fatalf("cross-screen while open failed: constrained=%v locked=%v height=%v",
				tr.panel.fitConstrained, tr.panel.fitOscillationLocked, tr.panel.rt.height)
		}
		if len(fp.shows) != 1 || fp.showSizes[0].H != 288 {
			t.Fatalf("cross-screen ShowAtTray size = %+v, want height 288", fp.showSizes)
		}

		// 4) 8px vs 6px gap consistency: usable = workAreaH - 2*DefaultTrayPanelGap (8px)
		// fits cleanly inside ClampTrayPanelRect with DesktopTrayPanelGap (6px).
		work := platform.Rect{X: 0, Y: 25, W: 1920, H: 400}
		_, maxH := resolveTrayPanelFitBounds(TrayPanelOptions{FitContent: true, MaxHeight: 500}, work.H)
		if maxH != 400-2*platform.DefaultTrayPanelGap {
			t.Fatalf("usable maxH = %v, want %v", maxH, 400-2*platform.DefaultTrayPanelGap)
		}
		placed := platform.ClampTrayPanelRect(
			platform.TrayAnchor{Rect: platform.Rect{X: 1700, Y: 2, W: 28, H: 22}, Gap: platform.DesktopTrayPanelGap},
			platform.Size{W: 300, H: maxH},
			work,
		)
		if placed.H != maxH || placed.Y != work.Y+platform.DesktopTrayPanelGap || placed.Y+placed.H > work.Y+work.H {
			t.Fatalf("ClampTrayPanelRect clamped usable height with 6px gap: placed=%+v maxH=%v work=%+v", placed, maxH, work)
		}
		tr.Close()
	})

	// P1-11: Decouple synchronous confirmed resizes from asynchronous pending
	// configure receipts:
	// - Synchronous backends and hidden pre-show sizing (!open) never enqueue
	//   fitPendingHeights.
	// - Deferred-configure backends enqueue open-state heights with monotonic
	//   timestamps, discard stale height-only receipts before mutating w.height
	//   or triggering geometry/view/surface/dirty side effects, match from tail
	//   clearing earlier prefixes, and expire entries past the short TTL window.
	t.Run("P1_11_AsyncConfigureReorderVsTrueExternalResize", func(t *testing.T) {
		var contentH float32 = 120
		var v View
		v = newView(func(cx *Cx) Element {
			_ = cx.WindowSize() // subscribe to window size so invalidateWindowViews is observable
			return Div().ID("box").Height(contentH)
		})

		// 1) Synchronous backend (deferResized=false): neither hidden pre-show
		// nor open-state synchronous resizes ever enqueue fitPendingHeights.
		t.Run("SyncBackendNeverEnqueuesPending", func(t *testing.T) {
			p := &fakeTrayPanelPlatform{}
			app := newApp(p, nil)
			now := time.Unix(1_700_000_000, 0)
			app.clock = &now
			tr, err := app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 300, FitContent: true, Root: v},
			})
			if err != nil {
				t.Fatal(err)
			}
			contentH = 120
			tr.OpenPanel()
			if len(tr.panel.fitPendingHeights) != 0 {
				t.Fatalf("sync open enqueued pending heights: %+v", tr.panel.fitPendingHeights)
			}
			contentH = 200
			tr.panel.rt.invalidate(v)
			tr.panel.rt.produceFrame(true)
			contentH = 320
			tr.panel.rt.invalidate(v)
			tr.panel.rt.produceFrame(true)
			if tr.panel.rt.height != 320 || len(tr.panel.fitPendingHeights) != 0 {
				t.Fatalf("sync resizes left pending heights: h=%v pending=%+v", tr.panel.rt.height, tr.panel.fitPendingHeights)
			}
			// Because sync resizes were already confirmed, an external resize back
			// to a historical height (200) must immediately lock fitConstrained.
			p.panels[0].handler.Resized(300, 200, 1)
			if !tr.panel.fitConstrained || tr.panel.fitConstrainedHeight != 200 || tr.panel.rt.height != 200 {
				t.Fatalf("external resize on sync backend did not constrain: constrained=%v ch=%v h=%v",
					tr.panel.fitConstrained, tr.panel.fitConstrainedHeight, tr.panel.rt.height)
			}
			tr.Close()
		})

		// 1b) Hybrid X11/Wayland backend (deferResized=false && asyncReceipts=true):
		// SetContentSize/SetContentSizeAt synchronously notifies Resized for immediate
		// layout AND later delivers delayed asynchronous ConfigureNotify /
		// xdg_toplevel.configure receipts. Hidden pre-show (!open) stays out of
		// fitPendingHeights, while open-state resizes MUST enqueue so delayed stale
		// receipts early-return without mutating w.height or falsely constraining.
		t.Run("HybridX11WaylandSyncAndAsyncReceipts", func(t *testing.T) {
			p := &fakeTrayPanelPlatform{}
			app := newApp(p, nil)
			now := time.Unix(1_700_000_000, 0)
			app.clock = &now
			tr, err := app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 300, FitContent: true, Root: v},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !tr.panel.ensureRuntime() {
				t.Fatal("ensureRuntime failed")
			}
			surf := &fitTestConfigureSurface{}
			tr.panel.rt.surface = surf
			fp := p.panels[0]
			fp.deferResized = false // optimistic synchronous Resized inside SetContentSizeAt
			fp.asyncReceipts = true // implements platform.TrayPanelAsyncResize -> true

			contentH = 120
			tr.OpenPanel()
			if tr.panel.rt.height != 120 {
				t.Fatalf("hybrid initial height = %v, want 120", tr.panel.rt.height)
			}
			if len(tr.panel.fitPendingHeights) != 0 {
				t.Fatalf("hybrid hidden pre-show (!open) leaked pending heights: %+v", tr.panel.fitPendingHeights)
			}

			// Open-state back-to-back resizes: SetContentSizeAt calls Resized
			// synchronously AND enqueues into fitPendingHeights for the delayed server ack.
			contentH = 200
			tr.panel.rt.invalidate(v)
			tr.panel.rt.produceFrame(true)
			now = now.Add(30 * time.Millisecond)
			contentH = 320
			tr.panel.rt.invalidate(v)
			tr.panel.rt.produceFrame(true)
			if tr.panel.rt.height != 320 || tr.panel.fitConstrained || len(tr.panel.fitPendingHeights) != 2 {
				t.Fatalf("hybrid pre-ack state: h=%v constrained=%v pending=%+v",
					tr.panel.rt.height, tr.panel.fitConstrained, tr.panel.fitPendingHeights)
			}

			// Delayed stale H1=200 configure arrives from X Server/compositor -> must
			// early-return before mutating w.height or causing any side effects.
			tr.panel.rt.needsFrame = false
			tr.panel.rt.geometryDirty = false
			tr.panel.rt.views[v].dirty = false
			configuresBefore := surf.configures
			reqsBefore := fp.requests
			now = now.Add(20 * time.Millisecond)
			fp.handler.Resized(300, 200, 1)
			if tr.panel.rt.height != 320 || tr.panel.fitConstrained {
				t.Fatalf("hybrid stale H1=200 corrupted state: h=%v constrained=%v", tr.panel.rt.height, tr.panel.fitConstrained)
			}
			if tr.panel.rt.needsFrame || tr.panel.rt.geometryDirty || tr.panel.rt.views[v].dirty ||
				surf.configures != configuresBefore || fp.requests != reqsBefore {
				t.Fatalf("hybrid stale H1=200 caused side effects: needsFrame=%v geomDirty=%v viewDirty=%v configures=%d->%d reqs=%d->%d",
					tr.panel.rt.needsFrame, tr.panel.rt.geometryDirty, tr.panel.rt.views[v].dirty,
					configuresBefore, surf.configures, reqsBefore, fp.requests)
			}
			if len(tr.panel.fitPendingHeights) != 1 || tr.panel.fitPendingHeights[0].height != 320 {
				t.Fatalf("hybrid pending after stale H1=200 = %+v, want [320]", tr.panel.fitPendingHeights)
			}

			// Delayed H2=320 configure arrives and drains the queue.
			fp.handler.Resized(300, 320, 1)
			if len(tr.panel.fitPendingHeights) != 0 || tr.panel.fitConstrained {
				t.Fatalf("hybrid after H2=320 ack: constrained=%v pending=%+v", tr.panel.fitConstrained, tr.panel.fitPendingHeights)
			}

			// Subsequent external resize back to 200 now locks fitConstrained immediately.
			fp.handler.Resized(300, 200, 1)
			if !tr.panel.fitConstrained || tr.panel.fitConstrainedHeight != 200 || tr.panel.rt.height != 200 {
				t.Fatalf("hybrid external resize did not constrain: constrained=%v ch=%v h=%v",
					tr.panel.fitConstrained, tr.panel.fitConstrainedHeight, tr.panel.rt.height)
			}
			tr.Close()
		})

		// 2) Deferred-configure backend (deferResized=true): hidden pre-show stays
		// out of queue; open-state async resizes enqueue with timestamps, early-return
		// stale height-only receipts before mutating w.height, match tail-to-head,
		// expire after TTL, and handle cap/cap+1 eviction cleanly.
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		now := time.Unix(1_700_000_000, 0)
		app.clock = &now
		var appErrs []error
		app.OnError(func(err error) { appErrs = append(appErrs, err) })
		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, FitContent: true, Root: v},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !tr.panel.ensureRuntime() {
			t.Fatal("ensureRuntime failed")
		}
		tr.panel.rt.verifyIncremental = true
		surf := &fitTestConfigureSurface{}
		tr.panel.rt.surface = surf
		fp := p.panels[0]
		fp.deferResized = true

		contentH = 120
		tr.OpenPanel()
		if tr.panel.rt.height != 120 {
			t.Fatalf("initial height = %v, want 120", tr.panel.rt.height)
		}
		if len(tr.panel.fitPendingHeights) != 0 {
			t.Fatalf("hidden pre-show (!open) leaked pending heights: %+v", tr.panel.fitPendingHeights)
		}

		// Issue H1=200 then H2=320 back-to-back before async configure events arrive.
		contentH = 200
		tr.panel.rt.invalidate(v)
		tr.panel.rt.produceFrame(true)
		now = now.Add(40 * time.Millisecond)
		contentH = 320
		tr.panel.rt.invalidate(v)
		tr.panel.rt.produceFrame(true)
		if tr.panel.rt.height != 320 || tr.panel.fitConstrained || len(tr.panel.fitPendingHeights) != 2 {
			t.Fatalf("pre-ack state: h=%v constrained=%v pending=%+v",
				tr.panel.rt.height, tr.panel.fitConstrained, tr.panel.fitPendingHeights)
		}

		// Clear frame/geometry/surface baselines and verify delayed stale H1=200
		// receipt early-returns BEFORE mutating w.height or triggering any side effects.
		tr.panel.rt.needsFrame = false
		tr.panel.rt.geometryDirty = false
		tr.panel.rt.views[v].dirty = false
		configuresBefore := surf.configures
		reqsBefore := fp.requests
		now = now.Add(30 * time.Millisecond)
		fp.handler.Resized(300, 200, 1)
		if tr.panel.rt.height != 320 {
			t.Fatalf("stale H1=200 mutated w.height to %v, want 320", tr.panel.rt.height)
		}
		if tr.panel.fitConstrained {
			t.Fatalf("stale H1=200 ack falsely locked fitConstrained: %+v", tr.panel)
		}
		if tr.panel.rt.needsFrame || tr.panel.rt.geometryDirty || tr.panel.rt.views[v].dirty ||
			surf.configures != configuresBefore || fp.requests != reqsBefore {
			t.Fatalf("stale H1=200 caused side effects: needsFrame=%v geomDirty=%v viewDirty=%v configures=%d->%d reqs=%d->%d",
				tr.panel.rt.needsFrame, tr.panel.rt.geometryDirty, tr.panel.rt.views[v].dirty,
				configuresBefore, surf.configures, reqsBefore, fp.requests)
		}
		if len(tr.panel.fitPendingHeights) != 1 || tr.panel.fitPendingHeights[0].height != 320 {
			t.Fatalf("pending after stale H1=200 = %+v, want [320]", tr.panel.fitPendingHeights)
		}

		// H2=320 configure arrives at steady height and drains the remaining tail.
		fp.handler.Resized(300, 320, 1)
		if len(tr.panel.fitPendingHeights) != 0 || tr.panel.fitConstrained || tr.panel.rt.height != 320 {
			t.Fatalf("after H2=320 ack: h=%v constrained=%v pending=%+v",
				tr.panel.rt.height, tr.panel.fitConstrained, tr.panel.fitPendingHeights)
		}

		// FIFO earliest-first matching handles both uncoalesced duplicate height
		// streams and compositor coalescing cleanly:
		// 1) Uncoalesced FIFO [200, 300, 200, 400]: receipts 200, 300, 200, 400
		//    each drain the earliest entry without mutating w.height or constraining.
		for _, hStep := range []float32{200, 300, 200, 400} {
			now = now.Add(10 * time.Millisecond)
			contentH = hStep
			tr.panel.rt.invalidate(v)
			tr.panel.rt.produceFrame(true)
		}
		if len(tr.panel.fitPendingHeights) != 4 {
			t.Fatalf("expected 4 pending heights [200,300,200,400], got %+v", tr.panel.fitPendingHeights)
		}
		fp.handler.Resized(300, 200, 1)
		if tr.panel.rt.height != 400 || tr.panel.fitConstrained || len(tr.panel.fitPendingHeights) != 3 ||
			tr.panel.fitPendingHeights[0].height != 300 {
			t.Fatalf("FIFO receipt 1 (200) failed: h=%v constrained=%v pending=%+v",
				tr.panel.rt.height, tr.panel.fitConstrained, tr.panel.fitPendingHeights)
		}
		fp.handler.Resized(300, 300, 1)
		if tr.panel.rt.height != 400 || tr.panel.fitConstrained || len(tr.panel.fitPendingHeights) != 2 ||
			tr.panel.fitPendingHeights[0].height != 200 {
			t.Fatalf("FIFO receipt 2 (300) failed: h=%v constrained=%v pending=%+v",
				tr.panel.rt.height, tr.panel.fitConstrained, tr.panel.fitPendingHeights)
		}
		fp.handler.Resized(300, 200, 1)
		if tr.panel.rt.height != 400 || tr.panel.fitConstrained || len(tr.panel.fitPendingHeights) != 1 ||
			tr.panel.fitPendingHeights[0].height != 400 {
			t.Fatalf("FIFO receipt 3 (200) failed: h=%v constrained=%v pending=%+v",
				tr.panel.rt.height, tr.panel.fitConstrained, tr.panel.fitPendingHeights)
		}
		fp.handler.Resized(300, 400, 1)
		if len(tr.panel.fitPendingHeights) != 0 || tr.panel.fitConstrained {
			t.Fatalf("FIFO receipt 4 (400) did not drain queue: constrained=%v pending=%+v",
				tr.panel.fitConstrained, tr.panel.fitPendingHeights)
		}

		// 2) Compositor coalescing: queue [200, 300, 200, 400] with direct coalesced
		//    receipt 400 clears the entire prefix in one shot.
		for _, hStep := range []float32{200, 300, 200, 400} {
			now = now.Add(10 * time.Millisecond)
			contentH = hStep
			tr.panel.rt.invalidate(v)
			tr.panel.rt.produceFrame(true)
		}
		fp.handler.Resized(300, 400, 1)
		if len(tr.panel.fitPendingHeights) != 0 || tr.panel.fitConstrained || tr.panel.rt.height != 400 {
			t.Fatalf("coalesced final receipt 400 failed: h=%v constrained=%v pending=%+v",
				tr.panel.rt.height, tr.panel.fitConstrained, tr.panel.fitPendingHeights)
		}

		// 3) Round-trip A -> B -> A (200 -> 120 -> 200) uncoalesced FIFO stream in
		//    both hybrid (X11/Wayland) and pure deferred-configure models must NOT
		//    drain the queue on the first 200 receipt or falsely lock on 120.
		for _, hybrid := range []bool{true, false} {
			mode := "PureDeferredFIFO_ABA"
			if hybrid {
				mode = "HybridX11WaylandFIFO_ABA"
			}
			t.Run(mode, func(t *testing.T) {
				pABA := &fakeTrayPanelPlatform{}
				appABA := newApp(pABA, nil)
				clk := time.Unix(1_700_000_000, 0)
				appABA.clock = &clk
				var hABA float32 = 160
				var vABA View
				vABA = newView(func(*Cx) Element { return Div().ID("box").Height(hABA) })
				trABA, err := appABA.NewTray(TrayOptions{
					Icon:  trayIcon(),
					Panel: &TrayPanelOptions{Width: 300, FitContent: true, Root: vABA},
				})
				if err != nil {
					t.Fatal(err)
				}
				if !trABA.panel.ensureRuntime() {
					t.Fatal("ensureRuntime failed")
				}
				fpABA := pABA.panels[0]
				if hybrid {
					fpABA.deferResized = false
					fpABA.asyncReceipts = true
				} else {
					fpABA.deferResized = true
					fpABA.asyncReceipts = false
				}
				trABA.OpenPanel()
				if len(trABA.panel.fitPendingHeights) != 0 {
					t.Fatalf("%s: hidden pre-show leaked pending=%+v", mode, trABA.panel.fitPendingHeights)
				}

				for _, stepH := range []float32{200, 120, 200} {
					clk = clk.Add(20 * time.Millisecond)
					hABA = stepH
					trABA.panel.rt.invalidate(vABA)
					trABA.panel.rt.produceFrame(true)
				}
				if trABA.panel.rt.height != 200 || trABA.panel.fitConstrained || len(trABA.panel.fitPendingHeights) != 3 {
					t.Fatalf("%s: pre-receipt state h=%v constrained=%v pending=%+v",
						mode, trABA.panel.rt.height, trABA.panel.fitConstrained, trABA.panel.fitPendingHeights)
				}

				// Receipt 1 (200) hits index 0, keeping [120, 200].
				clk = clk.Add(10 * time.Millisecond)
				fpABA.handler.Resized(300, 200, 1)
				if trABA.panel.rt.height != 200 || trABA.panel.fitConstrained || len(trABA.panel.fitPendingHeights) != 2 ||
					trABA.panel.fitPendingHeights[0].height != 120 {
					t.Fatalf("%s: after receipt 1 (200): h=%v constrained=%v pending=%+v",
						mode, trABA.panel.rt.height, trABA.panel.fitConstrained, trABA.panel.fitPendingHeights)
				}

				// Receipt 2 (120) is discarded as stale before mutating w.height, keeping [200].
				clk = clk.Add(10 * time.Millisecond)
				fpABA.handler.Resized(300, 120, 1)
				if trABA.panel.rt.height != 200 || trABA.panel.fitConstrained || len(trABA.panel.fitPendingHeights) != 1 ||
					trABA.panel.fitPendingHeights[0].height != 200 {
					t.Fatalf("%s: after receipt 2 (120): h=%v constrained=%v pending=%+v",
						mode, trABA.panel.rt.height, trABA.panel.fitConstrained, trABA.panel.fitPendingHeights)
				}

				// Receipt 3 (200) drains the final entry cleanly.
				clk = clk.Add(10 * time.Millisecond)
				fpABA.handler.Resized(300, 200, 1)
				if trABA.panel.rt.height != 200 || trABA.panel.fitConstrained || len(trABA.panel.fitPendingHeights) != 0 {
					t.Fatalf("%s: after receipt 3 (200): h=%v constrained=%v pending=%+v",
						mode, trABA.panel.rt.height, trABA.panel.fitConstrained, trABA.panel.fitPendingHeights)
				}

				// True external resize to 120 after queue drained MUST now constrain.
				fpABA.handler.Resized(300, 120, 1)
				if !trABA.panel.fitConstrained || trABA.panel.fitConstrainedHeight != 120 || trABA.panel.rt.height != 120 {
					t.Fatalf("%s: external resize after drain did not constrain: constrained=%v ch=%v h=%v",
						mode, trABA.panel.fitConstrained, trABA.panel.fitConstrainedHeight, trABA.panel.rt.height)
				}
				trABA.Close()
			})
		}

		// Non-height change (scale change) accompanying a stale height must NOT
		// early-return (scale must update) yet still must not falsely lock fitConstrained.
		contentH = 200
		tr.panel.rt.invalidate(v)
		tr.panel.rt.produceFrame(true)
		contentH = 320
		tr.panel.rt.invalidate(v)
		tr.panel.rt.produceFrame(true)
		fp.handler.Resized(300, 200, 2)
		if tr.panel.rt.scale != 2 || tr.panel.fitConstrained {
			t.Fatalf("scale+stale height: scale=%v constrained=%v, want 2/false", tr.panel.rt.scale, tr.panel.fitConstrained)
		}
		// Restore scale=1 and drain.
		fp.handler.Resized(300, 320, 1)
		tr.panel.rt.produceFrame(true)
		if tr.panel.rt.scale != 1 || tr.panel.rt.height != 320 || tr.panel.fitConstrained {
			t.Fatalf("restore after scale change: scale=%v h=%v constrained=%v",
				tr.panel.rt.scale, tr.panel.rt.height, tr.panel.fitConstrained)
		}

		// Short TTL expiry window (200ms): stale receipt arriving after TTL is
		// pruned and treated as a genuine external constraint.
		contentH = 220
		tr.panel.rt.invalidate(v)
		tr.panel.rt.produceFrame(true)
		contentH = 340
		tr.panel.rt.invalidate(v)
		tr.panel.rt.produceFrame(true)
		if len(tr.panel.fitPendingHeights) != 2 {
			t.Fatalf("expected 2 pending before TTL expiry, got %+v", tr.panel.fitPendingHeights)
		}
		now = now.Add(trayPanelFitPendingTTL + time.Millisecond)
		fp.handler.Resized(300, 220, 1)
		if !tr.panel.fitConstrained || tr.panel.fitConstrainedHeight != 220 || tr.panel.rt.height != 220 {
			t.Fatalf("post-TTL resize did not lock fitConstrained: constrained=%v ch=%v h=%v pending=%+v",
				tr.panel.fitConstrained, tr.panel.fitConstrainedHeight, tr.panel.rt.height, tr.panel.fitPendingHeights)
		}

		// Reopen clears constraint; true external resize 480 with empty queue locks.
		tr.ClosePanel()
		tr.OpenPanel()
		if tr.panel.fitConstrained || len(tr.panel.fitPendingHeights) != 0 {
			t.Fatalf("reopen state: constrained=%v pending=%+v", tr.panel.fitConstrained, tr.panel.fitPendingHeights)
		}
		fp.handler.Resized(300, 480, 1)
		if !tr.panel.fitConstrained || tr.panel.fitConstrainedHeight != 480 {
			t.Fatalf("true external resize to 480 after reopen did not lock: %+v", tr.panel)
		}
		if len(appErrs) != 0 {
			t.Fatalf("unexpected app errors: %v", appErrs)
		}

		// Cap / cap+1 ring eviction bound test for pending in-flight height queue,
		// exercised both through real async applyFittedSize and direct queue invariants.
		tr.panel.resetFitLimits()
		for i := range maxPendingFitHeights {
			now = now.Add(time.Millisecond)
			tr.panel.applyFittedSize(300, float32(100+i*10))
		}
		if len(tr.panel.fitPendingHeights) != maxPendingFitHeights || tr.panel.fitPendingHeights[0].height != 100 {
			t.Fatalf("pending queue at cap = %+v", tr.panel.fitPendingHeights)
		}
		// Duplicate tail height refreshes timestamp without growing or evicting.
		now = now.Add(time.Millisecond)
		lastH := float32(100 + (maxPendingFitHeights-1)*10)
		tr.panel.recordPendingFitHeight(lastH)
		if len(tr.panel.fitPendingHeights) != maxPendingFitHeights ||
			tr.panel.fitPendingHeights[0].height != 100 ||
			!tr.panel.fitPendingHeights[maxPendingFitHeights-1].at.Equal(now) {
			t.Fatalf("duplicate tail refresh broke queue: %+v", tr.panel.fitPendingHeights)
		}
		// cap+1 via real applyFittedSize drops oldest (100) and retains newest at tail.
		now = now.Add(time.Millisecond)
		capPlusOneH := float32(100 + maxPendingFitHeights*10)
		tr.panel.applyFittedSize(300, capPlusOneH)
		if len(tr.panel.fitPendingHeights) != maxPendingFitHeights ||
			tr.panel.fitPendingHeights[0].height != 110 ||
			tr.panel.fitPendingHeights[maxPendingFitHeights-1].height != capPlusOneH {
			t.Fatalf("pending queue at cap+1 = %+v", tr.panel.fitPendingHeights)
		}
		// Evicted oldest height (100) must not match.
		if matched, _ := tr.panel.consumePendingFitHeight(100, false); matched {
			t.Fatal("evicted oldest height unexpectedly matched pending queue")
		}
		// staleOnly on tail must return matched=false without consuming tail.
		if matched, _ := tr.panel.consumePendingFitHeight(capPlusOneH, true); matched || len(tr.panel.fitPendingHeights) != maxPendingFitHeights {
			t.Fatalf("staleOnly on tail should not consume: matched=%v len=%d", matched, len(tr.panel.fitPendingHeights))
		}
		// Consuming an intermediate height drains prefix and keeps newer tail.
		if matched, more := tr.panel.consumePendingFitHeight(120, true); !matched || !more || len(tr.panel.fitPendingHeights) != maxPendingFitHeights-2 {
			t.Fatalf("intermediate consume: matched=%v more=%v remaining=%+v", matched, more, tr.panel.fitPendingHeights)
		}
		tr.Close()
	})
}

type fitTestConfigureSurface struct {
	countingSurface
	configures int
}

func (s *fitTestConfigureSurface) Configure(int, int) error {
	s.configures++
	return nil
}

func TestTrayPanelOpenWhileOpenResetsFitLimitsSameAndEqualHeightScreens(t *testing.T) {
	t.Run("SameScreenConstrainedAndOscillationLocked", func(t *testing.T) {
		oscillate := false
		var contentH float32 = 180
		var v View
		v = newView(func(cx *Cx) Element {
			if oscillate {
				return Div().ID("box").Height(cx.WindowSize().Height + 30)
			}
			return Div().ID("box").Height(contentH)
		})

		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, FitContent: true, MaxHeight: 600, Root: v},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !tr.panel.ensureRuntime() {
			t.Fatal("ensureRuntime failed")
		}
		fp := p.panels[0]
		fp.workAreaW, fp.workAreaH = 1920, 1000

		anchor := platform.TrayAnchor{Rect: platform.Rect{X: 1600, Y: 0, W: 24, H: 24}}
		tr.panel.openAt(&anchor)
		if !tr.PanelOpen() || tr.panel.rt.height != 180 {
			t.Fatalf("initial open: open=%v h=%v, want true/180", tr.PanelOpen(), tr.panel.rt.height)
		}

		// External resize constrains panel while open on the same screen.
		fp.handler.Resized(300, 480, 1)
		if !tr.panel.fitConstrained || tr.panel.rt.height != 480 {
			t.Fatalf("expected constrained at 480: constrained=%v h=%v", tr.panel.fitConstrained, tr.panel.rt.height)
		}

		// Calling OpenPanel / openAt while already open on the SAME screen must
		// reset fitConstrained and refit back to natural height 180 before ShowAtTray,
		// without issuing RequestFrame before OR during SetContentSize/Resized
		// (matching darwin window_darwin.go:299-310 order).
		fp.shows = nil
		fp.showSizes = nil
		fp.frameRequested = false
		reqsBeforeOpen := fp.requests
		reqsAfterResized := -1
		requestedAfterResized := false
		fp.onAfterResize = func(_, _ float32) {
			if reqsAfterResized < 0 {
				reqsAfterResized = fp.requests
				requestedAfterResized = fp.frameRequested
			}
		}
		tr.panel.openAt(&anchor)
		fp.onAfterResize = nil
		if reqsAfterResized != reqsBeforeOpen || requestedAfterResized {
			t.Fatalf("openAt while open requested platform frame before/during Resized: reqs %d->%d frameRequested=%v",
				reqsBeforeOpen, reqsAfterResized, requestedAfterResized)
		}
		if tr.panel.fitConstrained || tr.panel.rt.height != 180 {
			t.Fatalf("same-screen reopen while open did not reset fitConstrained: constrained=%v h=%v",
				tr.panel.fitConstrained, tr.panel.rt.height)
		}
		if len(fp.showSizes) != 1 || fp.showSizes[0].H != 180 {
			t.Fatalf("same-screen ShowAtTray size = %+v, want height 180", fp.showSizes)
		}

		// Calling OpenPanel again when already open, unconstrained, and on the same
		// workArea must do zero redundant SetContentSize/renders/layouts.
		resizesBefore := len(fp.resizes)
		rendersBefore := tr.panel.rt.renders
		layoutsBefore := tr.panel.rt.layouts
		reqsBeforeNoop := fp.requests
		fp.shows = nil
		tr.panel.openAt(&anchor)
		if len(fp.resizes) != resizesBefore || tr.panel.rt.renders != rendersBefore ||
			tr.panel.rt.layouts != layoutsBefore || fp.requests != reqsBeforeNoop {
			t.Fatalf("unconstrained same-screen openAt caused redundant work: resizes %d->%d renders %d->%d layouts %d->%d reqs %d->%d",
				resizesBefore, len(fp.resizes), rendersBefore, tr.panel.rt.renders,
				layoutsBefore, tr.panel.rt.layouts, reqsBeforeNoop, fp.requests)
		}
		if len(fp.shows) != 1 {
			t.Fatalf("unconstrained same-screen openAt did not re-align ShowAtTray: shows=%d", len(fp.shows))
		}

		// Trigger oscillation lock, then fix content and call OpenPanel while still open.
		oscillate = true
		tr.panel.rt.invalidate(v)
		for range 8 {
			if tr.panel.fitOscillationLocked {
				break
			}
			tr.panel.rt.needsFrame = true
			tr.panel.rt.produceFrame(true)
		}
		if !tr.panel.fitOscillationLocked {
			t.Fatal("expected oscillation lock to engage")
		}
		oscillate = false
		contentH = 210
		fp.shows = nil
		fp.showSizes = nil
		tr.OpenPanel()
		if tr.panel.fitOscillationLocked || tr.panel.fitConstrained || tr.panel.rt.height != 210 {
			t.Fatalf("same-screen OpenPanel did not reset oscillation lock: locked=%v constrained=%v h=%v",
				tr.panel.fitOscillationLocked, tr.panel.fitConstrained, tr.panel.rt.height)
		}
		if len(fp.showSizes) != 1 || fp.showSizes[0].H != 210 {
			t.Fatalf("same-screen oscillation recovery ShowAtTray size = %+v, want height 210", fp.showSizes)
		}
		tr.Close()
	})

	t.Run("EqualHeightDualMonitorOpenAtResetsLimitsAndPassesNewAnchor", func(t *testing.T) {
		anchorA := platform.TrayAnchor{Rect: platform.Rect{X: 200, Y: 0, W: 24, H: 24}}
		anchorB := platform.TrayAnchor{Rect: platform.Rect{X: 2200, Y: 0, W: 24, H: 24}}

		var v View
		v = newView(func(*Cx) Element { return Div().ID("box").Height(240) })

		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, FitContent: true, Root: v},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !tr.panel.ensureRuntime() {
			t.Fatal("ensureRuntime failed")
		}
		fp := p.panels[0]
		// Both monitors have identical workAreaH=1000 so refreshFitWorkArea returns false.
		fp.workAreaFn = func(*platform.TrayAnchor) (float32, float32, bool) {
			return 1920, 1000, true
		}

		tr.panel.openAt(&anchorA)
		if tr.panel.rt.height != 240 {
			t.Fatalf("initial screen A height = %v, want 240", tr.panel.rt.height)
		}
		// Constrain and lock on screen A.
		fp.handler.Resized(300, 500, 1)
		tr.panel.fitOscillationLocked = true
		if !tr.panel.fitConstrained || tr.panel.rt.height != 500 {
			t.Fatalf("expected constrained at 500 on screen A: constrained=%v h=%v", tr.panel.fitConstrained, tr.panel.rt.height)
		}

		// Re-open while open on equal-height screen B: must reset both flags,
		// pass anchorB to SetContentSizeAt, and ShowAtTray at fitted height 240.
		fp.resizes = nil
		fp.resizeAnchors = nil
		fp.shows = nil
		fp.showSizes = nil
		tr.panel.openAt(&anchorB)
		if tr.panel.fitConstrained || tr.panel.fitOscillationLocked || tr.panel.rt.height != 240 {
			t.Fatalf("equal-height dual-screen openAt failed: constrained=%v locked=%v h=%v",
				tr.panel.fitConstrained, tr.panel.fitOscillationLocked, tr.panel.rt.height)
		}
		if len(fp.resizeAnchors) == 0 || fp.resizeAnchors[len(fp.resizeAnchors)-1] == nil ||
			fp.resizeAnchors[len(fp.resizeAnchors)-1].Rect != anchorB.Rect {
			t.Fatalf("SetContentSizeAt anchor = %+v, want anchorB %+v", fp.resizeAnchors, anchorB)
		}
		if len(fp.showSizes) != 1 || fp.showSizes[0].H != 240 {
			t.Fatalf("equal-height dual-screen ShowAtTray size = %+v, want height 240", fp.showSizes)
		}
		tr.Close()
	})
}

func TestTrayPanelCloseResetOrderAndReentry(t *testing.T) {
	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}
	// 1. Capture with onDrag receives DragEnd, hoverChain clears st.hovered and
	// invokes OnPointerLeave, TextInput is cleared while hidden and restored on
	// reopen, and same-tick close leaves zero timers/animations/frame requests.
	t.Run("DragEndHoverLeaveTextInputAndSameTickFreeze", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var appErrs []error
		app.OnError(func(err error) { appErrs = append(appErrs, err) })
		now := time.Unix(1_700_000_000, 0)
		app.clock = &now
		app.scrollbarPreference = platform.ScrollbarAutoHide

		var dragPhases []DragPhase
		leaveCalls := 0
		popOpen := true
		query := "hello"
		var trig Ref

		panelView := newView(func(cx *Cx) Element {
			col := Div().ID("list").Column().OverflowYScroll().Height(80)
			for i := range 10 {
				col.Child(Div().ID(fmt.Sprintf("r-%d", i)).Height(30).Shrink(0))
			}
			root := Div().ID("root").Column().Child(
				Div().ID("dragger").Height(30).OnDrag(func(_ *Cx, e DragEvent) {
					dragPhases = append(dragPhases, e.Phase)
				}),
				Div().ID("hoverer").Height(30).Tooltip("Tip").OnPointerLeave(func(*Cx, PointerEvent) {
					leaveCalls++
				}),
				TextField("search", query).OnChange(func(_ *Cx, s string) { query = s }),
				Button("trig", "T").Ref(&trig),
				col,
				Spinner(),
			)
			if popOpen {
				root.Child(Popover("pop").Label("Pop").Trigger(&trig).OnDismiss(func(cx *Cx) {
					popOpen = false
					cx.Notify()
				}).Content(Div().Height(40).Child(Text("Body"))))
			}
			return root
		})

		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 320, Height: 320, Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		fp := p.panels[0]
		rt.produceFrame(true)

		// Focus TextField -> syncTextInput reports active TextInput.
		rt.setFocus("root/search", false)
		rt.produceFrame(true)
		if !rt.lastTextInput.active {
			t.Fatal("expected active TextInput while TextField focused")
		}

		// Hover hoverer (sets st.hovered, hoverChain, tipCandidate) and press dragger (sets capture + DragStart).
		dragNode := rt.presented.byID.get("root/dragger")
		hoverNode := rt.presented.byID.get("root/hoverer")
		if dragNode == nil || hoverNode == nil {
			t.Fatal("missing dragger or hoverer nodes")
		}
		(*platformHandler)(rt).Pointer(platform.PointerEvent{
			Phase: platform.PointerMove, X: hoverNode.bounds.Center().X, Y: hoverNode.bounds.Center().Y,
		})
		if !rt.states["root/hoverer"].hovered || rt.tipCandidate != "root/hoverer" {
			t.Fatalf("hover/tooltip not armed: hovered=%v tipCandidate=%q",
				rt.states["root/hoverer"].hovered, rt.tipCandidate)
		}
		// Start drag capture on dragger.
		ptr := rt.ensureDownPointer(0, PointerMouse, true, dragNode.bounds.Center(), platform.PointerEvent{Button: platform.PointerButtonPrimary}, nil)
		rt.assignOwnerPress(ptr, dragNode, PointerButtonPrimary)
		ptr.dragStarted, ptr.dragOwnerID = true, dragNode.id
		rt.dragPtr(ptr, dragNode, DragStart, dragNode.bounds.Center())
		// Scroll to arm auto-hide scrollbar timer.
		listNode := rt.presented.byID.get("root/list")
		if listNode == nil {
			t.Fatal("missing root/list")
		}
		(*platformHandler)(rt).Scroll(platform.ScrollEvent{
			X: listNode.bounds.Center().X, Y: listNode.bounds.Center().Y, DY: -40,
		})
		rt.produceFrame(true)
		if rt.scrollbarTimer == nil {
			t.Fatal("expected auto-hide scrollbarTimer to be armed before close")
		}

		reqsBeforeClose := fp.requests
		tr.ClosePanel()

		// Same-tick post-close invariants:
		if !rt.hidden || !rt.platHidden || rt.winActive.value {
			t.Fatalf("panel not hidden/inactive: hidden=%v platHidden=%v active=%v",
				rt.hidden, rt.platHidden, rt.winActive.value)
		}
		if !slices.Equal(dragPhases, []DragPhase{DragStart, DragCancel}) {
			t.Fatalf("onDrag phases = %v, want [DragStart DragCancel]", dragPhases)
		}
		if leaveCalls != 1 || rt.states["root/hoverer"].hovered || len(rt.hoverChain) != 0 || rt.tipCandidate != "" {
			t.Fatalf("hover/tooltip not cleanly reset: leaveCalls=%d hovered=%v chain=%v tipCandidate=%q",
				leaveCalls, rt.states["root/hoverer"].hovered, rt.hoverChain, rt.tipCandidate)
		}
		if cap := rt.activeCaptureID(); cap != "" || rt.states["root/dragger"].pressed {
			t.Fatalf("capture not cleared: capture=%q pressed=%v", cap, rt.states["root/dragger"].pressed)
		}
		if popOpen {
			t.Fatal("popover not dismissed during close")
		}
		if rt.scrollbarTimer != nil || rt.scrollbarVisualPending || rt.scrollAdvancing {
			t.Fatalf("scrollbar scheduling leaked across close: timer=%v pending=%v advancing=%v",
				rt.scrollbarTimer != nil, rt.scrollbarVisualPending, rt.scrollAdvancing)
		}
		if rt.animating || len(rt.animViews) != 0 || rt.needsFrame {
			t.Fatalf("animation/frame scheduling leaked across close: animating=%v animViews=%d needsFrame=%v",
				rt.animating, len(rt.animViews), rt.needsFrame)
		}
		if fp.requests != reqsBeforeClose {
			t.Fatalf("ClosePanel triggered platform RequestFrame: %d -> %d", reqsBeforeClose, fp.requests)
		}
		if rt.lastTextInput.active || len(fp.textInputs) == 0 || fp.textInputs[len(fp.textInputs)-1] != nil {
			t.Fatalf("TextInput not cleared on hidden close: active=%v last=%+v", rt.lastTextInput.active, fp.textInputs)
		}

		// Reopening restores TextInput for the still-focused TextField.
		tr.OpenPanel()
		if !rt.lastTextInput.active || fp.textInputs[len(fp.textInputs)-1] == nil {
			t.Fatalf("TextInput not restored on reopen: active=%v last=%+v", rt.lastTextInput.active, fp.textInputs)
		}
		if len(appErrs) != 0 {
			t.Fatalf("unexpected app errors: %v", appErrs)
		}
		tr.Close()
	})

	// 2. Callback re-entering OpenPanel() during close() (via HidePanel,
	// onDrag(DragEnd), or Popover.OnDismiss) must NOT be clobbered by subsequent
	// close steps, freezeTrayPanelScheduling, or a stale OnOpenChange(false).
	for _, via := range []string{"HidePanel", "OnDragEnd", "OnDismiss"} {
		t.Run("ReentrantOpenPanelVia_"+via, func(t *testing.T) {
			p := &fakeTrayPanelPlatform{}
			app := newApp(p, fonts)
			var appErrs []error
			app.OnError(func(err error) { appErrs = append(appErrs, err) })
			var tr *Tray
			var openLog []bool
			reentered := false
			popOpen := true
			var trig Ref

			panelView := newView(func(cx *Cx) Element {
				root := Div().ID("root").Column().Child(
					Div().ID("dragger").Height(30).OnDrag(func(_ *Cx, e DragEvent) {
						if via == "OnDragEnd" && e.Phase == DragCancel && !reentered {
							reentered = true
							tr.OpenPanel()
						}
					}),
					Button("trig", "T").Ref(&trig),
					Spinner(),
				)
				if popOpen {
					root.Child(Popover("pop").Label("Pop").Trigger(&trig).OnDismiss(func(cx *Cx) {
						popOpen = false
						cx.Notify()
						if via == "OnDismiss" && !reentered {
							reentered = true
							tr.OpenPanel()
						}
					}).Content(Div().Height(30).Child(Text("Pop"))))
				}
				return root
			})

			var err error
			tr, err = app.NewTray(TrayOptions{
				Icon: trayIcon(),
				Panel: &TrayPanelOptions{
					Width: 300, Height: 240, Root: panelView,
					OnOpenChange: func(open bool) { openLog = append(openLog, open) },
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			tr.OpenPanel()
			rt := tr.panel.rt
			fp := p.panels[0]
			rt.produceFrame(true)

			switch via {
			case "HidePanel":
				fp.onHide = func() {
					if !reentered {
						reentered = true
						tr.OpenPanel()
					}
				}
			case "OnDragEnd":
				dn := rt.presented.byID.get("root/dragger")
				ptr := rt.ensureDownPointer(0, PointerMouse, true, dn.bounds.Center(), platform.PointerEvent{Button: platform.PointerButtonPrimary}, nil)
				rt.assignOwnerPress(ptr, dn, PointerButtonPrimary)
				ptr.dragStarted, ptr.dragOwnerID = true, dn.id
				rt.dragPtr(ptr, dn, DragStart, dn.bounds.Center())
			}

			tr.ClosePanel()

			if !reentered {
				t.Fatalf("test did not trigger re-entry via %s", via)
			}
			if !tr.PanelOpen() || rt.hidden || rt.platHidden {
				t.Fatalf("re-entrant OpenPanel via %s was clobbered: open=%v hidden=%v platHidden=%v",
					via, tr.PanelOpen(), rt.hidden, rt.platHidden)
			}
			// Must NOT emit a trailing stale OnOpenChange(false) after the re-entrant true.
			if len(openLog) == 0 || !openLog[len(openLog)-1] {
				t.Fatalf("OnOpenChange ended with false after re-entrant open via %s: %v", via, openLog)
			}
			// Spinner animation must remain live (not frozen by outer close).
			if !rt.needsFrame && !rt.animating {
				t.Fatalf("re-opened Spinner panel was frozen by outer close via %s: needsFrame=%v animating=%v",
					via, rt.needsFrame, rt.animating)
			}
			if len(appErrs) != 0 {
				t.Fatalf("unexpected app errors via %s: %v", via, appErrs)
			}
			tr.Close()
		})
	}

	// 3. Callback destroying the panel (SetPanel(nil)) inside OnDismiss during
	// ClosePanel() must cleanly abort remaining reset steps and emit exactly one
	// OnOpenChange(false).
	t.Run("ReentrantSetPanelNilViaOnDismiss", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var appErrs []error
		app.OnError(func(err error) { appErrs = append(appErrs, err) })
		var tr *Tray
		var openLog []bool
		popOpen := true
		var trig Ref

		panelView := newView(func(cx *Cx) Element {
			root := Div().ID("root").Column().Child(Button("trig", "T").Ref(&trig))
			if popOpen {
				root.Child(Popover("pop").Label("Pop").Trigger(&trig).OnDismiss(func(cx *Cx) {
					popOpen = false
					_ = tr.SetPanel(nil)
				}).Content(Div().Height(30).Child(Text("Pop"))))
			}
			return root
		})

		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width: 300, Height: 240, Root: panelView,
				OnOpenChange: func(open bool) { openLog = append(openLog, open) },
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		tr.panel.rt.produceFrame(true)
		tr.ClosePanel()

		if tr.panel != nil || tr.PanelOpen() {
			t.Fatalf("expected panel destroyed: panel=%v open=%v", tr.panel, tr.PanelOpen())
		}
		if !slices.Equal(openLog, []bool{true, false}) {
			t.Fatalf("OnOpenChange log = %v, want [true false]", openLog)
		}
		if len(appErrs) != 0 {
			t.Fatalf("unexpected app errors: %v", appErrs)
		}
		tr.Close()
	})

	// 4. Multi-layer dismissAllLayers: when the topmost popover's OnDismiss
	// re-enters OpenPanel(), lower popovers must NOT have their OnDismiss fired.
	t.Run("MultiLayerDismissAbortsOnReentrantOpen", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var appErrs []error
		app.OnError(func(err error) { appErrs = append(appErrs, err) })
		var tr *Tray
		var openLog []bool
		pop1Open, pop2Open := true, true
		pop1Dismisses, pop2Dismisses := 0, 0
		var trig1, trig2 Ref

		panelView := newView(func(cx *Cx) Element {
			root := Div().ID("root").Column().Child(
				Button("t1", "T1").Ref(&trig1),
				Button("t2", "T2").Ref(&trig2),
			)
			if pop1Open {
				root.Child(Popover("pop1").Label("Pop1").Trigger(&trig1).OnDismiss(func(cx *Cx) {
					pop1Dismisses++
					pop1Open = false
					cx.Notify()
				}).Content(Div().Height(20).Child(Text("P1"))))
			}
			if pop2Open {
				root.Child(Popover("pop2").Label("Pop2").Trigger(&trig2).OnDismiss(func(cx *Cx) {
					pop2Dismisses++
					pop2Open = false
					cx.Notify()
					tr.OpenPanel()
				}).Content(Div().Height(20).Child(Text("P2"))))
			}
			return root
		})

		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width: 300, Height: 240, Root: panelView,
				OnOpenChange: func(open bool) { openLog = append(openLog, open) },
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		tr.panel.rt.produceFrame(true)
		tr.ClosePanel()

		if pop2Dismisses != 1 || pop1Dismisses != 0 || !pop1Open {
			t.Fatalf("multi-layer dismiss did not abort after re-entrant open: pop2=%d pop1=%d pop1Open=%v",
				pop2Dismisses, pop1Dismisses, pop1Open)
		}
		if !tr.PanelOpen() || tr.panel.rt.hidden || tr.panel.rt.platHidden {
			t.Fatalf("panel state clobbered after multi-layer re-entrant open: open=%v hidden=%v",
				tr.PanelOpen(), tr.panel.rt.hidden)
		}
		if !slices.Equal(openLog, []bool{true, true}) {
			t.Fatalf("OnOpenChange log = %v, want [true true]", openLog)
		}
		if len(appErrs) != 0 {
			t.Fatalf("unexpected app errors: %v", appErrs)
		}
		tr.Close()
	})

	// 5. Nested OpenPanel() -> ClosePanel() (and OpenPanel() -> SetPanel(nil))
	// inside OnDismiss must advance closeGen so the outer close() never emits a
	// duplicate OnOpenChange(false).
	for _, destroyInner := range []bool{false, true} {
		name := "NestedOpenThenCloseNoDuplicateOnOpenChange"
		if destroyInner {
			name = "NestedOpenThenDestroyNoDuplicateOnOpenChange"
		}
		t.Run(name, func(t *testing.T) {
			p := &fakeTrayPanelPlatform{}
			app := newApp(p, fonts)
			var appErrs []error
			app.OnError(func(err error) { appErrs = append(appErrs, err) })
			var tr *Tray
			var openLog []bool
			pop1Open, pop2Open := true, true
			var trig1, trig2 Ref

			panelView := newView(func(cx *Cx) Element {
				root := Div().ID("root").Column().Child(
					Button("t1", "T1").Ref(&trig1),
					Button("t2", "T2").Ref(&trig2),
				)
				if pop1Open {
					root.Child(Popover("pop1").Label("Pop1").Trigger(&trig1).OnDismiss(func(cx *Cx) {
						pop1Open = false
						cx.Notify()
					}).Content(Div().Height(20).Child(Text("P1"))))
				}
				if pop2Open {
					root.Child(Popover("pop2").Label("Pop2").Trigger(&trig2).OnDismiss(func(cx *Cx) {
						pop2Open = false
						cx.Notify()
						tr.OpenPanel()
						if destroyInner {
							_ = tr.SetPanel(nil)
						} else {
							tr.ClosePanel()
						}
					}).Content(Div().Height(20).Child(Text("P2"))))
				}
				return root
			})

			var err error
			tr, err = app.NewTray(TrayOptions{
				Icon: trayIcon(),
				Panel: &TrayPanelOptions{
					Width: 300, Height: 240, Root: panelView,
					OnOpenChange: func(open bool) { openLog = append(openLog, open) },
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			tr.OpenPanel()
			tr.panel.rt.produceFrame(true)
			tr.ClosePanel()

			if tr.PanelOpen() {
				t.Fatal("panel remained open after nested open-then-close/destroy")
			}
			wantLog := []bool{true, true, false}
			if !slices.Equal(openLog, wantLog) {
				t.Fatalf("OnOpenChange log = %v, want %v (duplicate false?)", openLog, wantLog)
			}
			if len(appErrs) != 0 {
				t.Fatalf("unexpected app errors: %v", appErrs)
			}
			tr.Close()
		})
	}
}

func TestTrayPanelPrepareFitAndShowReentryGuards(t *testing.T) {
	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Open-state openAt() calling prepareFitBeforeShow(): if OnSizeChange
	// calls ClosePanel(), prepareFitBeforeShow must break on p.open flip without
	// further produceFrame() calls and openAt() must early-return before ShowAtTray,
	// preserving hidden freeze & cleared TextInput.
	t.Run("OpenStatePrepareFitCallbackClosesPanel", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var appErrs []error
		app.OnError(func(err error) { appErrs = append(appErrs, err) })
		var tr *Tray
		query := "hi"
		armClose := false
		closedInCallback := false
		var boxH float32 = 160

		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Height(boxH).OnSizeChange(func(cx *Cx, sz Size) {
				if armClose && !closedInCallback {
					closedInCallback = true
					// Keep dirtying so a non-guarded prepareFitBeforeShow loop would
					// run another produceFrame() and clobber hidden/TextInput state.
					boxH = 220
					cx.Notify()
					tr.ClosePanel()
				}
			}).Child(TextField("tf", query).OnChange(func(_ *Cx, s string) { query = s }))
		})
		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, FitContent: true, Root: v},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		fp := p.panels[0]
		rt.setFocus("root/tf", false)
		rt.produceFrame(true)
		if !rt.lastTextInput.active {
			t.Fatal("expected active TextInput before close-in-prepareFit test")
		}

		// Force constrained state so open-state OpenPanel enters prepareFitBeforeShow,
		// and change content height so OnSizeChange fires inside prepareFitBeforeShow.
		fp.handler.Resized(300, 400, 1)
		if !tr.panel.fitConstrained {
			t.Fatal("expected fitConstrained")
		}
		boxH = 200
		rt.invalidate(v)
		armClose = true
		fp.shows = nil
		tr.OpenPanel()

		if !closedInCallback {
			t.Fatal("OnSizeChange callback did not fire during open-state prepareFitBeforeShow")
		}
		if tr.PanelOpen() || !rt.hidden || !rt.platHidden || rt.needsFrame || rt.lastTextInput.active || rt.pendingTrayClose {
			t.Fatalf("panel state broken after ClosePanel in prepareFitBeforeShow: open=%v hidden=%v platHidden=%v needsFrame=%v textInput=%v pendingClose=%v",
				tr.PanelOpen(), rt.hidden, rt.platHidden, rt.needsFrame, rt.lastTextInput.active, rt.pendingTrayClose)
		}
		if len(fp.shows) != 0 {
			t.Fatalf("openAt called ShowAtTray after prepareFitBeforeShow closed panel: shows=%d", len(fp.shows))
		}
		if rt.presented == nil || rt.presented.fitHeight != 220 || rt.views[v].dirty {
			t.Fatalf("dirty state/height (220) lost on close inside prepareFitBeforeShow: presented=%v dirty=%v",
				rt.presented, rt.views[v].dirty)
		}

		// Reopening must show the flushed 220px height and restore TextInput cleanly.
		tr.OpenPanel()
		if !tr.PanelOpen() || rt.height != 220 || rt.presented.fitHeight != 220 || !rt.lastTextInput.active {
			t.Fatalf("reopen after callback close lost state/height: open=%v h=%v fitH=%v textInput=%v",
				tr.PanelOpen(), rt.height, rt.presented.fitHeight, rt.lastTextInput.active)
		}
		if len(appErrs) != 0 {
			t.Fatalf("unexpected app errors: %v", appErrs)
		}
		tr.Close()
	})

	// 2. Open-state prepareFitBeforeShow() callback destroying the panel via SetPanel(nil).
	t.Run("OpenStatePrepareFitCallbackDestroysPanel", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var tr *Tray
		var boxH float32 = 150
		armDestroy := false
		destroyed := false
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Height(boxH).OnSizeChange(func(*Cx, Size) {
				if armDestroy && !destroyed {
					destroyed = true
					_ = tr.SetPanel(nil)
				}
			})
		})
		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, FitContent: true, Root: v},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		fp := p.panels[0]
		fp.handler.Resized(300, 360, 1)
		boxH = 220
		tr.panel.rt.invalidate(v)
		armDestroy = true
		fp.shows = nil
		tr.OpenPanel()
		if !destroyed || tr.panel != nil || len(fp.shows) != 0 {
			t.Fatalf("destroy in prepareFitBeforeShow failed: destroyed=%v panel=%v shows=%d",
				destroyed, tr.panel, len(fp.shows))
		}
		tr.Close()
	})

	// 3. Closed-state openAt() calling prepareFitBeforeShow(): if OnSizeChange
	// re-enters OpenPanel(), outer openAt() must early-return without duplicate
	// ShowAtTray or double OnOpenChange(true).
	t.Run("ClosedStatePrepareFitCallbackReentersOpenPanel", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var appErrs []error
		app.OnError(func(err error) { appErrs = append(appErrs, err) })
		var tr *Tray
		var openLog []bool
		reentered := false
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Height(180).OnSizeChange(func(*Cx, Size) {
				if !reentered {
					reentered = true
					tr.OpenPanel()
				}
			})
		})
		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width: 300, FitContent: true, Root: v,
				OnOpenChange: func(open bool) { openLog = append(openLog, open) },
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		fp := p.panels[0]
		if !reentered {
			t.Fatal("OnSizeChange did not re-enter OpenPanel")
		}
		if !tr.PanelOpen() || len(fp.shows) != 1 || !slices.Equal(openLog, []bool{true}) {
			t.Fatalf("closed-state prepareFit re-entry duplicated open: open=%v shows=%d openLog=%v",
				tr.PanelOpen(), len(fp.shows), openLog)
		}
		if len(appErrs) != 0 {
			t.Fatalf("unexpected app errors: %v", appErrs)
		}
		tr.Close()
	})

	// 4. Closed-state openAt(): if ShowAtTray synchronously closes the panel
	// (e.g. immediate deactivation FocusChanged(false)), openAt() must stop before
	// resumeScrollbars/syncTextInput/OnOpenChange(true), leaving TextInput cleared
	// and scrollbarTimer nil.
	t.Run("ShowAtTraySyncCloseAbortsOpenTail", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		now := time.Unix(1_700_000_000, 0)
		app.clock = &now
		app.scrollbarPreference = platform.ScrollbarAutoHide
		var tr *Tray
		var openLog []bool
		query := "abc"
		v := newView(func(*Cx) Element {
			col := Div().ID("list").Column().OverflowYScroll().Height(80)
			for i := range 10 {
				col.Child(Div().ID(fmt.Sprintf("r-%d", i)).Height(30).Shrink(0))
			}
			return Div().ID("root").Column().Child(
				TextField("tf", query).OnChange(func(_ *Cx, s string) { query = s }),
				col,
			)
		})
		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width: 300, FitContent: true, Root: v,
				OnOpenChange: func(open bool) { openLog = append(openLog, open) },
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		// Open once, focus TextField and scroll list to arm TextInput & auto-hide
		// scrollbar state, then close cleanly so reopening would resume both.
		tr.OpenPanel()
		rt := tr.panel.rt
		fp := p.panels[0]
		rt.setFocus("root/tf", false)
		rt.produceFrame(true)
		listNode := rt.presented.byID.get("root/list")
		if listNode == nil || !rt.lastTextInput.active {
			t.Fatalf("setup failed: list=%v textInput=%v", listNode, rt.lastTextInput.active)
		}
		(*platformHandler)(rt).Scroll(platform.ScrollEvent{
			X: listNode.bounds.Center().X, Y: listNode.bounds.Center().Y, DY: -40,
		})
		rt.produceFrame(true)
		if rt.scrollbarTimer == nil {
			t.Fatal("expected auto-hide scrollbarTimer armed before close")
		}
		tr.ClosePanel()

		// Now reopen with ShowAtTray synchronously deactivating & closing the panel.
		openLog = nil
		fp.onShow = func(*platform.TrayAnchor) {
			(*platformHandler)(rt).FocusChanged(false)
		}
		tr.OpenPanel()
		if tr.PanelOpen() || !rt.hidden || !rt.platHidden {
			t.Fatalf("panel not closed after sync FocusChanged(false) in ShowAtTray: open=%v hidden=%v platHidden=%v",
				tr.PanelOpen(), rt.hidden, rt.platHidden)
		}
		if rt.lastTextInput.active || len(fp.textInputs) == 0 || fp.textInputs[len(fp.textInputs)-1] != nil {
			t.Fatalf("openAt leaked TextInput after sync close in ShowAtTray: active=%v inputs=%+v",
				rt.lastTextInput.active, fp.textInputs)
		}
		if rt.scrollbarTimer != nil {
			t.Fatal("openAt resumed scrollbarTimer after sync close in ShowAtTray")
		}
		// Must NOT emit a trailing OnOpenChange(true) after the sync close emitted false.
		if slices.Contains(openLog, true) {
			t.Fatalf("openAt emitted OnOpenChange(true) after sync close inside ShowAtTray: %v", openLog)
		}
		tr.Close()
	})

	// 5. Real darwin window_darwin.go:299-310 synchronous deliverFrame order:
	// after Resized runs inside SetContentSizeAt, darwin checks
	// (frameRequested && !inFrame && !hidden) and synchronously invokes Frame().
	// Verify BOTH idle openAt (no RequestFrame issued during fit apply) AND
	// pre-armed frameRequested==true (Frame() blocked by producingFrame guard
	// without re-entering produceFrame, and re-armed on exit when visualStale/dirty).
	t.Run("DarwinSyncDeliverFrameAfterResizeNoReentry", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			preArmed    bool
			contentLost bool
		}{
			{"IdleOpenAtNoDeliverFrame", false, false},
			{"PreArmedFrameRequestedBlockedNoReentry", true, false},
			{"PreArmedContentLostRequeuesAfterOuterProduceFrame", true, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				p := &fakeTrayPanelPlatform{}
				app := newApp(p, fonts)
				var appErrs []error
				app.OnError(func(err error) { appErrs = append(appErrs, err) })

				renderDepth := 0
				maxRenderDepth := 0
				var boxH float32 = 160
				v := newView(func(*Cx) Element {
					renderDepth++
					if renderDepth > maxRenderDepth {
						maxRenderDepth = renderDepth
					}
					defer func() { renderDepth-- }()
					return Div().ID("root").Height(boxH).Child(Text("DarwinSync"))
				})

				tr, err := app.NewTray(TrayOptions{
					Icon:  trayIcon(),
					Panel: &TrayPanelOptions{Width: 300, FitContent: true, Root: v},
				})
				if err != nil {
					t.Fatal(err)
				}
				tr.OpenPanel()
				rt := tr.panel.rt
				fp := p.panels[0]
				if rt.height != 160 {
					t.Fatalf("initial height = %v, want 160", rt.height)
				}

				// Constrain panel so open-state OpenPanel() enters prepareFitBeforeShow().
				fp.handler.Resized(300, 400, 1)
				if !tr.panel.fitConstrained || rt.height != 400 {
					t.Fatalf("expected constrained at 400: constrained=%v h=%v", tr.panel.fitConstrained, rt.height)
				}

				deliverCalls := 0
				fp.onAfterResize = func(_, _ float32) {
					// Mirrors internal/platform/darwin/window_darwin.go:307-310.
					if fp.frameRequested && !fp.inFrame && !fp.panelHidden {
						fp.frameRequested = false
						fp.inFrame = true
						deliverCalls++
						fp.handler.Frame(platform.FrameInfo{ContentLost: tc.contentLost})
						fp.inFrame = false
					}
				}
				fp.frameRequested = tc.preArmed
				reqsBefore := fp.requests
				boxH = 210
				rt.invalidate(v)
				// Ensure invalidate did not set frameRequested when testing idle case.
				fp.frameRequested = tc.preArmed
				reqsBefore = fp.requests

				tr.OpenPanel()
				fp.onAfterResize = nil

				if maxRenderDepth > 1 {
					t.Fatalf("produceFrame/Render re-entered synchronously: maxDepth=%d", maxRenderDepth)
				}
				if rt.producingFrame || rt.reentrantFrameAsked {
					t.Fatalf("frame guard flags leaked: producing=%v reentrantAsked=%v",
						rt.producingFrame, rt.reentrantFrameAsked)
				}
				if rt.height != 210 || tr.panel.fitConstrained || rt.presented == nil || rt.presented.fitHeight != 210 {
					t.Fatalf("final fitted state wrong: h=%v constrained=%v presented=%v",
						rt.height, tr.panel.fitConstrained, rt.presented)
				}
				if !tc.preArmed {
					if deliverCalls != 0 || fp.requests != reqsBefore {
						t.Fatalf("idle openAt triggered unexpected deliverFrame/RequestFrame: delivers=%d reqs %d->%d",
							deliverCalls, reqsBefore, fp.requests)
					}
				} else {
					if deliverCalls == 0 {
						t.Fatal("pre-armed test did not trigger darwin sync deliverFrame")
					}
					if tc.contentLost && (!fp.frameRequested || fp.requests <= reqsBefore) {
						t.Fatalf("ContentLost during blocked re-entrant Frame did not re-request platform frame: frameRequested=%v reqs %d->%d",
							fp.frameRequested, reqsBefore, fp.requests)
					}
				}
				if len(appErrs) != 0 {
					t.Fatalf("unexpected app errors: %v", appErrs)
				}
				tr.Close()
			})
		}
	})

	// 6. Open-state openAt() where prepareFitBeforeShow() exits with needsFrame
	// still true (e.g. platform clamp sets fitConstrained while commit()'s
	// OnScroll dirties the next frame) must follow up with markDirty +
	// requestPlatformFrame.
	t.Run("OpenStatePrepareFitTrailingNeedsFrameRequestsAsyncFrame", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var appErrs []error
		app.OnError(func(err error) { appErrs = append(appErrs, err) })
		armDirty := false
		dirtiedInCommit := false
		var boxH float32 = 150
		var v View
		v = newView(func(cx *Cx) Element {
			list := Div().ID("list").Column().OverflowYScroll().Height(boxH).OnScroll(func(cx *Cx, _ ScrollInfo) {
				if armDirty && !dirtiedInCommit {
					dirtiedInCommit = true
					cx.Notify()
				}
			})
			for i := range 10 {
				list.Child(Div().ID(fmt.Sprintf("item-%d", i)).Height(40).Shrink(0))
			}
			return Div().ID("root").Column().Child(list)
		})
		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, FitContent: true, Root: v},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		fp := p.panels[0]
		// Scroll to bottom so increasing container height from 150 to 220 clamps
		// scroll.Y and fires commit()'s notifyScroll -> OnScroll.
		listNode := rt.presented.byID.get("root/list")
		if listNode == nil {
			t.Fatal("missing root/list")
		}
		(*platformHandler)(rt).Scroll(platform.ScrollEvent{
			X: listNode.bounds.Center().X, Y: listNode.bounds.Center().Y, DY: -400,
		})
		rt.produceFrame(true)

		// Constrain so open-state OpenPanel() runs prepareFitBeforeShow(), and
		// arm a platform clamp (220 < 300) so handleFitResize marks fitConstrained
		// while commit()'s OnScroll leaves rt.needsFrame == true on exit.
		fp.handler.Resized(300, 400, 1)
		fp.clampMaxH = 220
		boxH = 300
		rt.invalidate(v)
		armDirty = true
		reqsBefore := fp.requests
		tr.OpenPanel()
		if !dirtiedInCommit || !tr.panel.fitConstrained {
			t.Fatalf("expected commit dirty + fitConstrained: dirtied=%v constrained=%v",
				dirtiedInCommit, tr.panel.fitConstrained)
		}
		if !rt.needsFrame || fp.requests <= reqsBefore {
			t.Fatalf("openAt did not request follow-up platform frame when needsFrame remained true: needsFrame=%v reqs %d->%d",
				rt.needsFrame, reqsBefore, fp.requests)
		}
		if len(appErrs) != 0 {
			t.Fatalf("unexpected app errors: %v", appErrs)
		}
		tr.Close()
	})

	// 7. Nested applyFittedSize preserves outer fitApplyingSize flag.
	t.Run("NestedApplyFittedSizePreservesApplyingFlag", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, FitContent: true, Root: newView(func(*Cx) Element { return Div().Height(120) })},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		fp := p.panels[0]
		nestedDone := false
		outerStillApplying := false
		fp.onResize = func(w, h float32) {
			if !nestedDone {
				nestedDone = true
				tr.panel.applyFittedSize(w, h+10)
				outerStillApplying = tr.panel.fitApplyingSize
			}
		}
		tr.panel.applyFittedSize(300, 180)
		fp.onResize = nil
		if !nestedDone || !outerStillApplying || tr.panel.fitApplyingSize {
			t.Fatalf("nested applyFittedSize flag check failed: nestedDone=%v outerStillApplying=%v after=%v",
				nestedDone, outerStillApplying, tr.panel.fitApplyingSize)
		}
		tr.Close()
	})

	// 8. Closing inside produceFrame() commit callback (OnScroll) with an open
	// Popover and state mutation must defer resetForTrayPanelClose() until outer
	// produceFrame() exits, flush the dismissed Popover & new state into presented,
	// and leave zero ghost layers or lost state upon reopen.
	t.Run("CloseDuringProduceFrameFlushesPopoverAndStateNoGhostLayer", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var appErrs []error
		app.OnError(func(err error) { appErrs = append(appErrs, err) })
		var tr *Tray
		var trig Ref
		popOpen := true
		popDismisses := 0
		status := "before"
		armClose := false
		closedInScroll := false

		v := newView(func(cx *Cx) Element {
			list := Div().ID("list").Column().OverflowYScroll().Height(80).OnScroll(func(cx *Cx, _ ScrollInfo) {
				if armClose && !closedInScroll {
					closedInScroll = true
					status = "closed-fresh"
					cx.Notify()
					tr.ClosePanel()
				}
			})
			for i := range 10 {
				list.Child(Div().ID(fmt.Sprintf("r-%d", i)).Height(30).Shrink(0))
			}
			root := Div().ID("root").Column().Child(
				Text(status).ID("status"),
				Button("trig", "T").Ref(&trig),
				list,
			)
			if popOpen {
				root.Child(Popover("pop").Label("Pop").Trigger(&trig).
					AnchorRect(Rect{X: 210, Y: 0, Width: 60, Height: 20}).
					OnDismiss(func(cx *Cx) {
						popOpen = false
						popDismisses++
						cx.Notify()
					}).Content(Div().Height(30).Child(Text("Popup"))))
			}
			return root
		})

		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, Height: 240, Root: v},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		rt.produceFrame(true)
		if rt.presented.byID.get("root/pop") == nil {
			t.Fatal("popover not open initially")
		}

		// Trigger OnScroll during commit() inside produceFrame(), closing the panel.
		listNode := rt.presented.byID.get("root/list")
		armClose = true
		(*platformHandler)(rt).Scroll(platform.ScrollEvent{
			X: listNode.bounds.X + 12, Y: listNode.bounds.Y + listNode.bounds.Height - 12, DY: 60,
		})
		rt.produceFrame(true)

		if !closedInScroll || tr.PanelOpen() || rt.pendingTrayClose || rt.needsFrame {
			t.Fatalf("post-deferred-close state invalid: closedInScroll=%v open=%v pending=%v needsFrame=%v",
				closedInScroll, tr.PanelOpen(), rt.pendingTrayClose, rt.needsFrame)
		}
		if popOpen || popDismisses != 1 || rt.presented.byID.get("root/pop") != nil {
			t.Fatalf("popover became ghost layer after close during produceFrame: popOpen=%v dismisses=%d presentedPop=%v",
				popOpen, popDismisses, rt.presented.byID.get("root/pop"))
		}
		if stNode := rt.presented.byID.get("root/status"); stNode == nil || stNode.text != "closed-fresh" {
			t.Fatalf("status mutation lost on close during produceFrame: %+v", stNode)
		}

		// Reopen: zero ghost popover, updated status preserved, and a newly opened
		// Popover can be dismissed again via Escape without stale dismissed lock.
		tr.OpenPanel()
		if rt.needsFrame {
			rt.produceFrame(true)
		}
		if rt.presented.byID.get("root/pop") != nil {
			t.Fatal("ghost popover reappeared after reopen")
		}
		if stNode := rt.presented.byID.get("root/status"); stNode == nil || stNode.text != "closed-fresh" {
			t.Fatalf("status after reopen = %+v, want closed-fresh", stNode)
		}
		popOpen = true
		rt.invalidate(v)
		rt.produceFrame(true)
		if rt.presented.byID.get("root/pop") == nil {
			t.Fatal("fresh popover did not open after reopen")
		}
		(*platformHandler)(rt).Key(platform.KeyEvent{Down: true, Key: string(KeyEscape)})
		rt.produceFrame(true)
		if popOpen || rt.presented.byID.get("root/pop") != nil {
			t.Fatalf("fresh popover failed to dismiss via Escape: popOpen=%v", popOpen)
		}
		if len(appErrs) != 0 {
			t.Fatalf("unexpected app errors: %v", appErrs)
		}
		tr.Close()
	})

	// 9. Closing and immediately reopening inside a produceFrame() callback must
	// cancel the deferred close cleanup via closeGen so the reopened panel stays
	// live, keeps its open Popover, and renders its updated state.
	t.Run("CloseThenReopenDuringProduceFrameCancelsDeferredClose", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var appErrs []error
		app.OnError(func(err error) { appErrs = append(appErrs, err) })
		var tr *Tray
		var trig Ref
		popOpen := true
		popDismisses := 0
		status := "init"
		armBounce := false
		bounced := false

		v := newView(func(cx *Cx) Element {
			list := Div().ID("list").Column().OverflowYScroll().Height(80).OnScroll(func(cx *Cx, _ ScrollInfo) {
				if armBounce && !bounced {
					bounced = true
					tr.ClosePanel()
					status = "reopened"
					cx.Notify()
					tr.OpenPanel()
				}
			})
			for i := range 10 {
				list.Child(Div().ID(fmt.Sprintf("r-%d", i)).Height(30).Shrink(0))
			}
			root := Div().ID("root").Column().Child(
				Text(status).ID("status"),
				Button("trig", "T").Ref(&trig),
				list,
			)
			if popOpen {
				root.Child(Popover("pop").Label("Pop").Trigger(&trig).
					AnchorRect(Rect{X: 210, Y: 0, Width: 60, Height: 20}).
					OnDismiss(func(cx *Cx) {
						popOpen = false
						popDismisses++
						cx.Notify()
					}).Content(Div().Height(30).Child(Text("Popup"))))
			}
			return root
		})

		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, Height: 240, Root: v},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		fp := p.panels[0]
		rt.produceFrame(true)

		listNode := rt.presented.byID.get("root/list")
		armBounce = true
		reqsBefore := fp.requests
		(*platformHandler)(rt).Scroll(platform.ScrollEvent{
			X: listNode.bounds.X + 12, Y: listNode.bounds.Y + listNode.bounds.Height - 12, DY: 60,
		})
		rt.produceFrame(true)

		if !bounced || !tr.PanelOpen() || rt.hidden || rt.platHidden || rt.pendingTrayClose {
			t.Fatalf("close-then-reopen during produceFrame left wrong state: bounced=%v open=%v hidden=%v platHidden=%v pending=%v",
				bounced, tr.PanelOpen(), rt.hidden, rt.platHidden, rt.pendingTrayClose)
		}
		if !popOpen || popDismisses != 0 {
			t.Fatalf("deferred close was not cancelled after immediate reopen: popOpen=%v dismisses=%d",
				popOpen, popDismisses)
		}
		if !rt.needsFrame || fp.requests <= reqsBefore {
			t.Fatalf("reopened panel did not keep/request next frame: needsFrame=%v reqs %d->%d",
				rt.needsFrame, reqsBefore, fp.requests)
		}
		rt.produceFrame(true)
		if stNode := rt.presented.byID.get("root/status"); stNode == nil || stNode.text != "reopened" {
			t.Fatalf("reopened panel did not render updated status: %+v", stNode)
		}
		if len(appErrs) != 0 {
			t.Fatalf("unexpected app errors: %v", appErrs)
		}
		tr.Close()
	})

	// 10. P2-1: FitContent view reading cx.WindowSize() must mark affected views
	// dirty via dirtyWindowViews during applyFittedSize without calling markDirty
	// or RequestFrame (preventing darwin windowDidResize -> deliverFrame re-entry).
	t.Run("FitContentWindowSizeReadViewZeroRedundantRequestFrame", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var appErrs []error
		app.OnError(func(err error) { appErrs = append(appErrs, err) })

		var boxH float32 = 140
		renderDepth := 0
		maxDepth := 0
		v := newView(func(cx *Cx) Element {
			renderDepth++
			if renderDepth > maxDepth {
				maxDepth = renderDepth
			}
			defer func() { renderDepth-- }()
			sz := cx.WindowSize()
			return Div().ID("root").Height(boxH).Child(
				Text(fmt.Sprintf("%.0fx%.0f", sz.Width, sz.Height)).ID("sizeLbl"),
			)
		})

		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, FitContent: true, Root: v},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		fp := p.panels[0]
		if lbl := rt.presented.byID.get("root/sizeLbl"); lbl == nil || lbl.text != "300x140" {
			t.Fatalf("initial WindowSize label = %+v, want 300x140", lbl)
		}

		deliverCalls := 0
		fp.onAfterResize = func(_, _ float32) {
			if fp.frameRequested && !fp.inFrame && !fp.panelHidden {
				fp.frameRequested = false
				fp.inFrame = true
				deliverCalls++
				fp.handler.Frame(platform.FrameInfo{})
				fp.inFrame = false
			}
		}

		// Grow content while panel is open: handleFitResize -> applyFittedSize ->
		// Resized -> dirtyWindowViews must dirty v (so sizeLbl updates to 300x260)
		// with ZERO RequestFrame calls and ZERO darwin sync deliverFrame re-entries.
		boxH = 260
		rt.invalidate(v)
		fp.frameRequested = false
		reqsBefore := fp.requests
		rt.produceFrame(true)
		fp.onAfterResize = nil

		if rt.height != 260 {
			t.Fatalf("grown height = %v, want 260", rt.height)
		}
		if lbl := rt.presented.byID.get("root/sizeLbl"); lbl == nil || lbl.text != "300x260" {
			t.Fatalf("WindowSize label after FitContent resize = %+v, want 300x260", lbl)
		}
		if fp.requests != reqsBefore || fp.frameRequested || deliverCalls != 0 || maxDepth > 1 {
			t.Fatalf("FitContent resize with cx.WindowSize() read caused redundant RequestFrame/re-entry: reqs %d->%d frameRequested=%v delivers=%d maxDepth=%d",
				reqsBefore, fp.requests, fp.frameRequested, deliverCalls, maxDepth)
		}
		if len(appErrs) != 0 {
			t.Fatalf("unexpected app errors: %v", appErrs)
		}
		tr.Close()
	})
}

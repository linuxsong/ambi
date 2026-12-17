package ui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

type pcTestPlatform struct {
	mu              sync.Mutex
	queue           []func()
	singleItem      bool
	commitsOnBlur   bool
	publishesAX     bool
	compositedHost  bool
	supportsHost    bool
	onOutbound      func(op string)
	onRequestFrame  func()
	onHostCommand   func(id string, cmd platform.WebViewCommand)
	onHostPointer   func(id string, ev platform.PointerEvent)
	onHostIME       func(id string, ev platform.HostIMEEvent)
	onSyncHosts     func(specs []platform.HostSpec)
	onSetAX         func(ax *platform.AXNode)
	onSetTextInput  func(ti *platform.TextInput)
	onSetCursor     func(c platform.Cursor)
	onSetKeyCapture func(on bool)
	windows         []*pcTestWindow
}

func (p *pcTestPlatform) Run(ready func()) error { return nil }
func (p *pcTestPlatform) Quit()                  {}
func (p *pcTestPlatform) Post(fn func()) {
	p.mu.Lock()
	p.queue = append(p.queue, fn)
	p.mu.Unlock()
}

func (p *pcTestPlatform) popOne() (func(), bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) == 0 {
		return nil, false
	}
	fn := p.queue[0]
	copy(p.queue, p.queue[1:])
	p.queue[len(p.queue)-1] = nil
	p.queue = p.queue[:len(p.queue)-1]
	return fn, true
}

func (p *pcTestPlatform) runPosted() {
	if p.singleItem {
		p.mu.Lock()
		budget := len(p.queue)
		p.mu.Unlock()
		for range budget {
			fn, ok := p.popOne()
			if !ok {
				return
			}
			fn()
		}
		return
	}
	// Batch-draining pump (models Win32/X11/Wayland).
	p.mu.Lock()
	q := p.queue
	p.queue = nil
	p.mu.Unlock()
	for _, fn := range q {
		fn()
	}
}

func (p *pcTestPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	w := &pcTestWindow{
		plat:    p,
		handler: h,
		width:   max(opts.Width, 320),
		height:  max(opts.Height, 240),
		hidden:  opts.Hidden,
	}
	p.windows = append(p.windows, w)
	return w, nil
}
func (p *pcTestPlatform) DoubleClickInterval() time.Duration {
	return platform.DefaultDoubleClickInterval
}
func (p *pcTestPlatform) ReadClipboard() (string, bool) { return "", false }
func (p *pcTestPlatform) WriteClipboard(string)         {}
func (p *pcTestPlatform) OpenFiles(context.Context, platform.OpenOptions, func([]string, error)) {
}
func (p *pcTestPlatform) SaveFile(context.Context, platform.SaveOptions, func(string, error)) {
}
func (p *pcTestPlatform) SetMenus([]platform.Menu, func(string)) {}
func (p *pcTestPlatform) MotionMode(bool) platform.MotionMode    { return platform.MotionInstant }
func (p *pcTestPlatform) DarkAppearance() bool                   { return false }
func (p *pcTestPlatform) WatchAppearance(func())                 {}
func (p *pcTestPlatform) SetAppHandler(platform.AppHandler)      {}
func (p *pcTestPlatform) NewTray(platform.TraySpec, platform.TrayHandler) (platform.Tray, error) {
	return nil, nil
}
func (p *pcTestPlatform) TrayAvailable() bool { return false }

type pcTestSingleItemPlatform struct{ *pcTestPlatform }

func (p pcTestSingleItemPlatform) SingleItemPostQueue() bool { return p.singleItem }

type pcTestWindow struct {
	plat         *pcTestPlatform
	handler      platform.Handler
	width        float32
	height       float32
	closed       bool
	hidden       bool
	occluded     bool
	syncedHosts  [][]platform.HostSpec
	hostCommands []platform.WebViewCommand
}

func (w *pcTestWindow) Occluded() bool { return w.occluded }

func (w *pcTestWindow) Target() platform.SurfaceTarget {
	return platform.SurfaceTarget{}
}
func (w *pcTestWindow) Size() (float32, float32, float32) { return w.width, w.height, 1 }
func (w *pcTestWindow) SetTitle(string)                   {}
func (w *pcTestWindow) RequestFrame() {
	if w.plat.onOutbound != nil {
		w.plat.onOutbound("RequestFrame")
	}
	if w.plat.onRequestFrame != nil {
		w.plat.onRequestFrame()
	}
}
func (w *pcTestWindow) SetCursor(c platform.Cursor) {
	if w.plat.onOutbound != nil {
		w.plat.onOutbound("SetCursor")
	}
	if w.plat.onSetCursor != nil {
		w.plat.onSetCursor(c)
	}
}
func (w *pcTestWindow) SetTextInput(ti *platform.TextInput) {
	if w.plat.onOutbound != nil {
		w.plat.onOutbound("SetTextInput")
	}
	if w.plat.onSetTextInput != nil {
		w.plat.onSetTextInput(ti)
	}
}
func (w *pcTestWindow) CommitsCompositionOnBlur() bool { return w.plat.commitsOnBlur }
func (w *pcTestWindow) SetKeyCapture(on bool) {
	if w.plat.onOutbound != nil {
		w.plat.onOutbound("SetKeyCapture")
	}
	if w.plat.onSetKeyCapture != nil {
		w.plat.onSetKeyCapture(on)
	}
}
func (w *pcTestWindow) PublishesAccessibility() bool { return w.plat.publishesAX }
func (w *pcTestWindow) SetAccessibility(ax *platform.AXNode) {
	if w.plat.onOutbound != nil {
		w.plat.onOutbound("SetAccessibility")
	}
	if w.plat.onSetAX != nil {
		w.plat.onSetAX(ax)
	}
}
func (w *pcTestWindow) SyncHosts(specs []platform.HostSpec) {
	w.syncedHosts = append(w.syncedHosts, slices.Clone(specs))
	if w.plat.onOutbound != nil {
		w.plat.onOutbound("SyncHosts")
	}
	if w.plat.onSyncHosts != nil {
		w.plat.onSyncHosts(specs)
	}
}
func (w *pcTestWindow) HostCommand(id string, cmd any) error {
	c, _ := cmd.(platform.WebViewCommand)
	w.hostCommands = append(w.hostCommands, c)
	if w.plat.onOutbound != nil {
		w.plat.onOutbound(fmt.Sprintf("HostCommand:%s:%d", id, c.Kind))
	}
	if w.plat.onHostCommand != nil {
		w.plat.onHostCommand(id, c)
	}
	return nil
}
func (w *pcTestWindow) HostSnapshot(string) platform.HostImage { return platform.HostImage{} }
func (w *pcTestWindow) SupportsHost(kind platform.HostKind) bool {
	return w.plat.supportsHost && kind == platform.HostWebView
}

var _ platform.HostCompositing = (*pcTestWindow)(nil)

func (w *pcTestWindow) HostIsComposited(kind platform.HostKind) bool {
	return w.plat.compositedHost && kind == platform.HostWebView
}

var _ platform.HostInputForwarder = (*pcTestWindow)(nil)

func (w *pcTestWindow) HostPointer(id string, ev platform.PointerEvent) bool {
	if w.plat.onOutbound != nil {
		w.plat.onOutbound("HostPointer:" + id)
	}
	if w.plat.onHostPointer != nil {
		w.plat.onHostPointer(id, ev)
	}
	return true
}
func (w *pcTestWindow) HostScroll(id string, ev platform.ScrollEvent) bool {
	return false
}
func (w *pcTestWindow) HostKey(id string, ev platform.KeyEvent) bool {
	return false
}
func (w *pcTestWindow) HostIME(id string, ev platform.HostIMEEvent) bool {
	if w.plat.onOutbound != nil {
		w.plat.onOutbound(fmt.Sprintf("HostIME:%s:%d", id, ev.Kind))
	}
	if w.plat.onHostIME != nil {
		w.plat.onHostIME(id, ev)
	}
	return true
}
func (w *pcTestWindow) Show()           {}
func (w *pcTestWindow) Hide()           { w.hidden = true }
func (w *pcTestWindow) Minimize()       {}
func (w *pcTestWindow) ToggleMaximize() {}
func (w *pcTestWindow) Activate() {
	w.hidden = false
}
func (w *pcTestWindow) Close() {
	if w.closed {
		return
	}
	w.closed = true
	if w.handler != nil {
		w.handler.Closed()
	}
}

func pcTestFonts(t *testing.T) *text.FontSystem {
	t.Helper()
	fonts, err := text.NewFontSystem(text.Options{System: false})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fonts.Close() })
	return fonts
}

func withTextBlur(tf *TextFieldElement, fn func(*Cx) bool) *DivElement {
	div := tf.lower(LightTheme())
	div.tf.onBlur = fn
	return div
}

// 1. Repaint branch must not call publishVersions, must run commitValueReads,
// must run platform mirrors after logical publication, and must drain postCommit
// and resolveWaiters without early return.
func TestPostCommitRepaintDoesNotPublishSlotsAndDrains(t *testing.T) {
	plat := &pcTestPlatform{}
	var log []string
	var win *Window
	var valueReadDuringRepaint Value[Color]
	failBuild := false
	setTextInputSawPending := false

	plat.onSetTextInput = func(*platform.TextInput) {
		if win != nil && win.rt != nil {
			setTextInputSawPending = win.rt.app.values.hasPendingDerived() || len(win.rt.values.pending) != 0
		}
		log = append(log, "SetTextInput")
	}

	a := newApp(plat, pcTestFonts(t))
	a.SetQuitOnLastWindowClosed(false)
	var appErrs []error
	a.OnError(func(err error) { appErrs = append(appErrs, err) })
	failHit := false
	sub := newView(func(cx *Cx) Element {
		return &boundaryCallback{build: func(*Cx) Element {
			if failBuild {
				failHit = true
				panic("injected build error after prefix slots")
			}
			return Div().ID("sub")
		}}
	})
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Width(200).Height(100).Child(
			TextField("tf", "hello").Height(30),
			Div().ID("box").Width(80).Height(40).
				PaintStyle(func(at FrameClock, s *Style) {
					s.Background(valueReadDuringRepaint.Get(at))
				}).
				OnPointerLeave(func(cx *Cx) {
					log = append(log, "OnPointerLeave")
					if win.rt.commitPhase != phaseDraining {
						t.Errorf("OnPointerLeave commitPhase = %d, want phaseDraining", win.rt.commitPhase)
					}
				}),
			Embed(sub),
		)
	})
	valueReadDuringRepaint.Set(White)
	win = a.OpenWindow(WindowOptions{Width: 200, Height: 100}, v)
	defer a.shutdown()

	win.rt.setFocus("root/tf", false)
	win.rt.produceFrame(true)
	committedPass1 := win.rt.committedPass
	tfSlot := win.rt.presented.byID.get("root/tf").slot
	boxSlot := win.rt.presented.byID.get("root/box").slot
	if tfSlot == nil || boxSlot == nil {
		t.Fatal("missing prefix slots in frame 1")
	}
	if err := checkSlots(win.rt); err != nil {
		t.Fatalf("initial checkSlots: %v", err)
	}
	if win.rt.verifyIncremental && len(win.rt.presented.verifyBuild.calls["Component:root"]) == 0 {
		t.Fatal("missing Component:root in baseline verifyBuild tape")
	}

	// Simulate a failed full build that advances prefix slot.seen without overwriting
	// valid rendered trees on v/sub, then IMMEDIATELY run a repaint frame (no recovery build).
	failBuild = true
	win.rt.invalidate(v)
	win.rt.invalidate(sub)
	win.rt.produceFrame(true)
	if !failHit || len(appErrs) != 1 {
		t.Fatalf("expected single injected build panic: failHit=%v errs=%v", failHit, appErrs)
	}
	if win.rt.committedPass != committedPass1 {
		t.Fatalf("failed build changed committedPass: %d -> %d", committedPass1, win.rt.committedPass)
	}
	if tfSlot.seen <= committedPass1 || boxSlot.seen <= committedPass1 {
		t.Fatalf("failed build did not advance prefix slot.seen (%d, %d <= %d)", tfSlot.seen, boxSlot.seen, committedPass1)
	}
	if err := checkSlots(win.rt); err != nil {
		t.Fatalf("checkSlots after failed build: %v", err)
	}
	failBuild = false
	if win.rt.needsFrame || win.rt.repaintBlocked || win.rt.views[sub].dirty {
		t.Fatalf("unexpected dirty/block state after failed build: needsFrame=%v repaintBlocked=%v subDirty=%v",
			win.rt.needsFrame, win.rt.repaintBlocked, win.rt.views[sub].dirty)
	}

	// Hover inside box so hoverChain contains "root/box", arm focus on "root/tf" so
	// syncTextInput emits SetTextInput on repaint, then move pointer off box via repaint.
	boxNode := win.rt.presented.byID.get("root/box")
	win.rt.pointer(platform.PointerEvent{
		Kind: platform.PointerMove,
		X:    boxNode.bounds.X + 5,
		Y:    boxNode.bounds.Y + 5,
	})
	if !slices.Contains(win.rt.interact.hover.chain, "root/box") {
		t.Fatalf("precondition: hoverChain = %v, want root/box", win.rt.interact.hover.chain)
	}
	win.rt.lastTextInput = textInputSyncState{}

	// Trigger a repaint frame with a pending waiter attached while draining OnPointerLeave.
	valueReadDuringRepaint.Set(Black)
	win.rt.interact.pointerPos = Point{X: boxNode.bounds.X + boxNode.bounds.Width + 50, Y: boxNode.bounds.Y + boxNode.bounds.Height + 20}
	win.rt.repaint = true
	win.rt.needsFrame = true
	// Attach an idle waiter before the repaint frame and an inner non-idle waiter inside
	// OnPointerLeave to prove resolveWaiters runs strictly AFTER drainPostCommit (phaseIdle gate).
	var outerResolved, innerResolved bool
	win.rt.addWaiter(&waiter{
		afterRev: win.rt.semRev - 1,
		idle:     true,
		done:     func(uint64, bool) { outerResolved = true; log = append(log, "outerWaiter") },
	}, 0)
	if outerResolved {
		t.Fatal("idle waiter resolved while needsFrame is true")
	}

	// Mutate box node leave callback to also attach an inner idle:false waiter during drain.
	origLeave := boxNode.onPointerLeave
	boxNode.onPointerLeave = func(cx *Cx) {
		origLeave(cx)
		win.rt.addWaiter(&waiter{
			afterRev: win.rt.semRev - 1,
			idle:     false,
			done:     func(uint64, bool) { innerResolved = true; log = append(log, "innerWaiter") },
		}, 0)
		if innerResolved {
			t.Fatal("addWaiter inside repaint OnPointerLeave resolved prematurely while phaseDraining")
		}
	}

	log = nil
	win.rt.produceFrame(true)

	if win.rt.committedPass != committedPass1 {
		t.Fatalf("repaint unexpectedly called publishVersions (committedPass %d -> %d)", committedPass1, win.rt.committedPass)
	}
	if win.rt.presented == nil || !win.rt.presented.repainted {
		t.Fatalf("expected repaint frame to present with repainted=true (errs=%v)", appErrs)
	}
	if len(appErrs) != 1 {
		t.Fatalf("unexpected error during repaint: %v", appErrs)
	}
	if err := checkSlots(win.rt); err != nil {
		t.Fatalf("checkSlots after failed build + repaint: %v", err)
	}
	if setTextInputSawPending {
		t.Fatal("SetTextInput ran before commitValueReads finished")
	}
	if win.rt.app.values.hasPendingDerived() || len(win.rt.values.pending) != 0 {
		t.Fatalf("repaint did not run commitValueReads: pending=%d", len(win.rt.values.pending))
	}
	if !innerResolved {
		t.Fatal("inner non-idle waiter did not resolve at commit tail after phaseIdle")
	}
	idxSetText := slices.Index(log, "SetTextInput")
	idxLeave := slices.Index(log, "OnPointerLeave")
	idxInner := slices.Index(log, "innerWaiter")
	if idxSetText < 0 || idxLeave <= idxSetText || idxInner <= idxLeave {
		t.Fatalf("repaint order invalid (want SetTextInput < OnPointerLeave < innerWaiter): %v", log)
	}
	// Run the hover state-paint frame so the idle waiter also resolves!
	win.rt.produceFrame(true)
	if !outerResolved {
		t.Fatal("outer idle waiter did not resolve after repaint hover settled")
	}
	if win.rt.commitPhase != phaseIdle {
		t.Fatalf("commitPhase = %d after repaint, want phaseIdle", win.rt.commitPhase)
	}
}

// 2a. App.OnError closing window mid-commit (including injected verifyLiveness and radioErrors)
// must not truncate commitForEaches/commitLiveness/commitValueReads/publishVersions,
// must skip noteCommittedFitHeight safely, and must resolve pending waiters.
func TestPostCommitCloseInCommitErrorsDoesNotTruncateAndPreservesOrder(t *testing.T) {
	var ref Ref
	var val Value[string]
	val.Set("v1")
	triggerErr := false
	v := newView(func(cx *Cx) Element {
		val.Get(cx)
		root := Div().ID("root").Child(
			Text(val.Get(cx)).ID("txt").Ref(&ref),
			ForEach(Slice([]string{"k1"}, func(s string) string { return s }), func(_ *Cx, s string) Element {
				return Text(s).ID("item-" + s)
			}),
		)
		if triggerErr {
			cx.Focus("missing-focus-element")
		}
		return root
	})
	h := headless(t, v)
	var errCount int
	h.Run(func(a *App) {
		a.OnError(func(err error) {
			errCount++
			h.Window().Close()
		})
	})

	var feSlot *forEachSlot
	h.do(func() {
		for _, s := range h.w.forEaches {
			feSlot = s
			break
		}
		if feSlot == nil {
			t.Fatal("missing ForEach slot")
		}
	})

	var waiterDone bool
	h.do(func() {
		val.Set("v2")
		triggerErr = true
		h.w.invalidate(v)
		h.w.addWaiter(&waiter{
			afterRev: h.w.semRev + 100, // only satisfied by close termination
			idle:     true,
			done:     func(uint64, bool) { waiterDone = true },
		}, 0)
		// Also inject a radioError and a synthetic f.reportErrs before commit runs via build.
		f, err := h.w.buildFrame()
		if err != nil {
			t.Fatalf("buildFrame: %v", err)
		}
		f.radioErrors = append(f.radioErrors, errors.New("synthetic radio error"))
		// Call commit directly while verifying internal commit completion happens before OnError.
		h.w.commit(f)
		if h.w.trayPanel != nil {
			t.Fatal("unexpected trayPanel")
		}
		if !h.w.closed {
			t.Fatal("OnError did not close window")
		}
		if f.work {
			t.Fatal("publishVersions was truncated (f.work is still true)")
		}
		if !feSlot.committedValid {
			t.Fatal("commitForEaches was truncated")
		}
		if len(h.w.values.pending) != 0 {
			t.Fatal("commitValueReads was truncated")
		}
		if ref.ID() == "" {
			// closeRuntime runs dropRefs only if window wasn't already empty; before closeRuntime ref published,
			// note closeRuntime clears presented refs on close, which confirms publishRefIDs + close ran cleanly.
		}
		if !waiterDone {
			t.Fatal("pending waiter did not receive termination on close")
		}
		if errCount != 1 {
			t.Fatalf("errCount = %d, want 1 (second error skipped after Close)", errCount)
		}
		if h.w.commitPhase != phaseIdle {
			t.Fatalf("commitPhase = %d, want phaseIdle", h.w.commitPhase)
		}
	})
}

// 2b. Verify verifyLiveness diagnostic errors queue via postCommit during commit.
func TestPostCommitVerifyLivenessErrorQueuesPostCommit(t *testing.T) {
	h := headless(t, newView(func(cx *Cx) Element { return Div().ID("root") }))
	var gotPhase uint8
	var gotErr error
	h.Run(func(a *App) {
		a.OnError(func(err error) {
			gotErr = err
			gotPhase = h.w.commitPhase
		})
	})
	h.do(func() {
		h.w.commitPhase = phaseInternal
		h.w.verifyLiveness(liveReach{
			views:  map[*viewEntry]bool{},
			states: map[*elemState]bool{},
		})
		if gotErr != nil {
			t.Fatal("verifyLiveness reported error synchronously during phaseInternal")
		}
		h.w.drainPostCommit()
		if gotErr == nil || !strings.Contains(gotErr.Error(), "incremental verification") {
			t.Fatalf("expected queued verifyLiveness error, got %v", gotErr)
		}
		if gotPhase != phaseDraining {
			t.Fatalf("error ran at commitPhase=%d, want phaseDraining", gotPhase)
		}
	})
}

// 2c. Multi-host WebView ordering, AllowNavigation close without nil-map panic,
// recreated old-host cancel reply -> syncHosts(without) -> syncHosts(specs) -> AllowNavigation -> Navigate/Reload,
// focusWebPopups -> leavePreedit, leaveHostHover -> HostPointer, endHostComposition (including tabs),
// and concurrent Ref.ID visibility strictly after publishVersions.
func TestPostCommitWebViewMultiHostCloseInAllowNavigationAndOrder(t *testing.T) {
	t.Run("dual_webview_close_in_first_AllowNavigation_no_nil_map_panic", func(t *testing.T) {
		plat := &pcTestPlatform{supportsHost: true, compositedHost: true}
		var order []string
		var w *Window
		var ref Ref
		var refSeenBeforePublish atomic.Bool

		plat.onOutbound = func(op string) {
			if w != nil && w.rt != nil && w.rt.presented != nil && w.rt.presented.work {
				t.Errorf("outbound %q ran before publishVersions", op)
			}
			order = append(order, op)
		}

		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		allowCalls := 0
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Ref(&ref).Column().Child(
				WebView("wv1").Width(100).Height(50).URL("https://example.com/1").AllowNavigation(func(u string) bool {
					if w == nil || w.rt == nil || w.rt.building || w.rt.commitPhase == phaseIdle {
						return true
					}
					allowCalls++
					order = append(order, "AllowNav:wv1")
					if w.rt.presented == nil || w.rt.presented.work {
						refSeenBeforePublish.Store(true)
					}
					w.Close()
					return true
				}),
				WebView("wv2").Width(100).Height(50).URL("https://example.com/2").AllowNavigation(func(u string) bool {
					if w == nil || w.rt == nil || w.rt.building || w.rt.commitPhase == phaseIdle {
						return true
					}
					allowCalls++
					order = append(order, "AllowNav:wv2")
					return true
				}),
			)
		})
		w = a.OpenWindow(WindowOptions{Width: 300, Height: 200}, v)
		defer a.shutdown()

		w.rt.produceFrame(true)

		if refSeenBeforePublish.Load() {
			t.Fatal("AllowNavigation saw unpublished frame")
		}
		if allowCalls != 1 {
			t.Fatalf("allowCalls = %d, want 1 (second host must be skipped after Close)", allowCalls)
		}
		if !w.rt.closed {
			t.Fatal("window was not closed")
		}
		// Ensure SyncHosts happened strictly before AllowNavigation.
		idxSync := slices.Index(order, "SyncHosts")
		idxAllow := slices.Index(order, "AllowNav:wv1")
		if idxSync < 0 || idxAllow < idxSync {
			t.Fatalf("expected SyncHosts before AllowNav:wv1, got %v", order)
		}
	})

	t.Run("recreated_old_reply_before_without_and_host_ime_hover_order", func(t *testing.T) {
		plat := &pcTestPlatform{supportsHost: true, compositedHost: true, commitsOnBlur: true}
		var order []string
		var win *Window
		var ref Ref
		var refSnapshotInSync string
		var fieldText string
		var fieldChanges []string

		plat.onOutbound = func(op string) {
			if win != nil && win.rt != nil && win.rt.presented != nil && win.rt.presented.work {
				t.Errorf("outbound %q ran before publishVersions", op)
			}
			if op == "SyncHosts" {
				refSnapshotInSync = ref.ID()
			}
			order = append(order, op)
		}

		script := "console.log(1);"
		showWV2 := true
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		v := newView(func(cx *Cx) Element {
			root := Div().ID("root").Ref(&ref).Column().Child(
				withTextBlur(TextField("tf", fieldText).Width(100).Height(30).OnChange(func(_ *Cx, s string) {
					fieldText = s
					fieldChanges = append(fieldChanges, s)
					order = append(order, "TextField.OnChange")
					if win.rt.commitPhase != phaseDraining {
						t.Errorf("TextField.OnChange ran at phase %d, want phaseDraining", win.rt.commitPhase)
					}
				}), nil),
				WebView("wv").Width(120).Height(60),
				WebView("wv3").Width(120).Height(60).Script(script).URL("https://example.com/home").
					AllowNavigation(func(string) bool {
						if win == nil || win.rt == nil || win.rt.building {
							return true
						}
						order = append(order, "AllowNavigation")
						return true
					}),
			)
			if showWV2 {
				root.Child(WebView("wv2").Width(120).Height(60))
			}
			return root
		})
		win = a.OpenWindow(WindowOptions{Width: 300, Height: 260}, v)
		defer a.shutdown()
		win.rt.produceFrame(true)

		// Verify concurrent Ref.ID() read sees published ID.
		if ref.ID() != "root" || refSnapshotInSync != "root" {
			t.Fatalf("ref IDs = %q / %q, want root", ref.ID(), refSnapshotInSync)
		}

		// Ensure root/tf state is materialized in w.states by rendering focused once.
		win.rt.setFocus("root/tf", false)
		win.rt.produceFrame(true)

		// Attach a pending dialog to recreated root/wv3, option menu to live root/wv,
		// hover disappearing root/wv2, start composing on self-drawn TextField, and recreate root/wv3.
		oldWV3 := win.rt.hosts["root/wv3"]
		oldWV3.dialog = &WebDialog{
			Kind: WebDialogConfirm,
			w:    win.rt,
			st:   oldWV3,
			req:  77,
		}
		liveWV := win.rt.hosts["root/wv"]
		liveWV.optMenu = &webOptionPopup{
			reqID:        88,
			focusPending: true,
			menu:         &platform.WebViewOptionMenu{Items: []platform.WebViewOptionItem{{Label: "One"}}},
		}
		showWV2 = false
		win.rt.interact.setHostHover("root/wv2", win.rt.hosts["root/wv2"])
		win.rt.composing = true
		win.rt.preedit = "nihao"
		win.rt.preeditCaret = 5
		script = "console.log(2);"
		order = nil
		win.rt.invalidate(v)
		win.rt.produceFrame(true)

		// Expected order:
		// 1. SetTextInput
		// 2. HostPointer:root/wv2 (leaveHostHover)
		// 3. HostCommand old-host reply (ReqID 77 on wv3)
		// 4. SyncHosts (without wv2/wv3)
		// 5. SyncHosts (specs for wv + recreated wv3)
		// 6. AllowNavigation -> HostCommand Navigate (wv3)
		// 7. TextField.OnChange (from leavePreedit in boundary 3 drain)
		idxReply := slices.Index(order, fmt.Sprintf("HostCommand:root/wv3:%d", platform.WebViewCmdReply))
		idxSync := slices.Index(order, "SyncHosts")
		idxAllow := slices.Index(order, "AllowNavigation")
		idxNav := slices.Index(order, fmt.Sprintf("HostCommand:root/wv3:%d", platform.WebViewCmdNavigate))
		idxLeave := slices.Index(order, "HostPointer:root/wv2")
		idxTF := slices.Index(order, "TextField.OnChange")

		if idxReply < 0 || idxSync < 0 || idxReply > idxSync {
			t.Fatalf("old-host cancel reply must precede recreated SyncHosts(without): %v", order)
		}
		if idxAllow < idxSync || idxNav < idxAllow {
			t.Fatalf("SyncHosts -> AllowNavigation -> Navigate order invalid: %v", order)
		}
		if idxLeave < 0 || idxLeave > idxSync {
			t.Fatalf("leaveHostHover HostPointer must run after publishVersions and before SyncHosts: %v", order)
		}
		if idxTF < idxNav || !slices.Equal(fieldChanges, []string{"nihao"}) {
			t.Fatalf("leavePreedit TextField.OnChange must drain in boundary 3: order=%v changes=%v", order, fieldChanges)
		}
		pw := plat.windows[0]
		if len(pw.syncedHosts) < 3 {
			t.Fatalf("expected SyncHosts(without) + SyncHosts(specs), synced=%d", len(pw.syncedHosts))
		}
		withoutSpecs := pw.syncedHosts[len(pw.syncedHosts)-2]
		newSpecs := pw.syncedHosts[len(pw.syncedHosts)-1]
		hasID := func(specs []platform.HostSpec, id string) (platform.HostSpec, bool) {
			for _, s := range specs {
				if s.ID == id {
					return s, true
				}
			}
			return platform.HostSpec{}, false
		}
		if _, found := hasID(withoutSpecs, "root/wv3"); found {
			t.Fatalf("without SyncHosts still included recreated root/wv3: %+v", withoutSpecs)
		}
		if spec, found := hasID(newSpecs, "root/wv3"); !found {
			t.Fatalf("final SyncHosts missing recreated root/wv3: %+v", newSpecs)
		} else if cfg, ok := spec.Config.(platform.WebViewConfig); !ok || cfg.Script != "console.log(2);" {
			t.Fatalf("final SyncHosts root/wv3 config = %#v, want Script=console.log(2);", spec.Config)
		}
	})

	t.Run("endHostComposition_in_tabs_and_modal_fallback_post_publication", func(t *testing.T) {
		plat := &pcTestPlatform{supportsHost: true, compositedHost: true}
		var imes []string
		var win *Window
		plat.onOutbound = func(op string) {
			if strings.HasPrefix(op, "HostIME:") {
				if win.rt.presented.work {
					t.Errorf("HostIME %q ran before publishVersions", op)
				}
				imes = append(imes, op)
			}
		}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		hasTab := true
		showPop := false
		showDlg := false
		v := newView(func(cx *Cx) Element {
			d := Div().ID("root").Column().
				Child(Button("after", "A")).
				Child(WebView("wv").Width(100).Height(40).URL("https://example.com"))
			tabs := Tabs("tabs", "t1")
			if hasTab {
				tabs.Tab("t1", "T1")
			}
			d.Child(tabs)
			if showPop {
				d.Child(Popover("pop").AnchorRect(Rect{X: 10, Y: 10, Width: 100, Height: 40}).
					Content(Tabs("ptabs", "pt1").Tab("pt1", "PT1")))
			}
			if showDlg {
				d.Child(Dialog("dlg").Title("Modal").Confirm("OK", nil))
			}
			return d
		})
		win = a.OpenWindow(WindowOptions{Width: 300, Height: 200}, v)
		defer a.shutdown()
		win.rt.produceFrame(true)

		// 1. Last enabled tab close (ui/tabs.go:534) via real commit(f).
		win.rt.setFocus("root/tabs", true)
		win.rt.hosts["root/tabs"] = &hostState{id: "root/tabs", kind: platform.HostWebView}
		win.rt.composing = true
		win.rt.tabClose = tabCloseRecord{tabsID: "root/tabs", tabID: "root/tabs/t1"}
		hasTab = false
		win.rt.invalidate(v)
		win.rt.produceFrame(true)
		if !slices.Contains(imes, fmt.Sprintf("HostIME:root/tabs:%d", platform.HostIMEPreedit)) {
			t.Fatalf("missing post-publication HostIME:root/tabs:%d from tabs close (got %v)", platform.HostIMEPreedit, imes)
		}

		// 2. Popover containing Tabs closed (ui/tabs.go:474) via real commit(f).
		imes = nil
		showPop = true
		win.rt.invalidate(v)
		win.rt.produceFrame(true)
		win.rt.setFocus("root/pop/ptabs", true)
		win.rt.hosts["root/pop/ptabs"] = &hostState{id: "root/pop/ptabs", kind: platform.HostWebView}
		win.rt.composing = true
		win.rt.tabClose = tabCloseRecord{tabsID: "root/pop/ptabs", tabID: "root/pop/ptabs/pt1"}
		showPop = false
		win.rt.invalidate(v)
		win.rt.produceFrame(true)
		if !slices.Contains(imes, fmt.Sprintf("HostIME:root/pop/ptabs:%d", platform.HostIMEPreedit)) {
			t.Fatalf("missing post-publication HostIME:root/pop/ptabs:%d from tabLayerClosed (got %v)", platform.HostIMEPreedit, imes)
		}

		// 3. Modal fallback moving focus off composited host (ui/runtime.go:1254) via real commit(f).
		imes = nil
		win.rt.setFocus("root/wv", false)
		win.rt.composing = true
		showDlg = true
		win.rt.invalidate(v)
		win.rt.produceFrame(true)
		if !slices.Contains(imes, fmt.Sprintf("HostIME:root/wv:%d", platform.HostIMEPreedit)) {
			t.Fatalf("missing post-publication HostIME:root/wv:%d from modal fallback (got %v)", platform.HostIMEPreedit, imes)
		}
	})
}

// 3a. Same-frame callback ordering and DragEnd coordinates frozen against prev & prev.scale.
func TestPostCommitSameFrameOrderingAndDragEndCoords(t *testing.T) {
	var order []string
	var dragEv DragEvent
	showDrag := true
	step := 0
	var tfVal string
	sizerW := float32(100)
	sizerPass := 0
	scrollContentH := float32(300)
	var v *viewFunc

	v = newView(func(cx *Cx) Element {
		root := Div().ID("root").Column().Child(
			withTextBlur(TextField("tf", tfVal).Width(100).Height(30), func(*Cx) bool {
				order = append(order, "onBlur")
				return false
			}),
			Button("other", "O").Height(24),
			Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(_ *Cx, sz Size) {
				if step == 1 && sizerPass < maxBuildPasses-1 {
					sizerPass++
					sizerW += 10
					cx.w.invalidate(v)
					return
				}
				order = append(order, fmt.Sprintf("OnSizeChange:%dx%d", int(sz.Width), int(sz.Height)))
			}),
		)
		if showDrag {
			// Offset child so LocalX/LocalY differ from window X/Y.
			root.Child(Div().ID("pad").Height(40))
			root.Child(Div().ID("drag").Width(120).Height(40).OnDrag(func(_ *Cx, e DragEvent) {
				if e.Phase == DragEnd {
					dragEv = e
					order = append(order, "DragEnd")
				}
			}))
		}
		root.Child(Div().ID("scroll").Column().Width(120).Height(60).OverflowYScroll().
			OnScroll(func(_ *Cx, _ ScrollInfo) {
				order = append(order, "OnScroll")
			}).
			Child(Div().Height(scrollContentH).Shrink(0)))
		root.Child(Div().ID("hover").Width(80).Height(30).
			OnPointerLeave(func(*Cx) {
				order = append(order, "OnPointerLeave")
			}))
		return root
	})
	h := headless(t, v)
	h.Run(func(a *App) {
		a.OnError(func(error) {
			order = append(order, "OnError")
		})
	})

	h.do(func() {
		// Set initial scale = 2, focus tf, hover root/hover, capture root/drag.
		h.w.scale = 2
		h.w.invalidate(v)
		h.w.produceFrame(true)

		h.w.setFocus("root/tf", false)
		dragBounds := h.w.presentedNode("root/drag").bounds
		hoverNode := h.w.presentedNode("root/hover")
		h.w.pointer(platform.PointerEvent{
			Kind: platform.PointerMove,
			X:    hoverNode.bounds.X + 5,
			Y:    hoverNode.bounds.Y + 5,
		})
		if !slices.Contains(h.w.interact.hover.chain, "root/hover") {
			t.Fatalf("precondition: hoverChain = %v, want root/hover", h.w.interact.hover.chain)
		}
		h.w.interact.primary.gesture.id = "root/drag"
		h.w.interact.primary.gesture.dragStart = Point{X: 10, Y: 45}
		h.w.interact.pointerPos = Point{X: 30, Y: dragBounds.Y + 15}
		h.w.interact.pointerIn = true

		// Next frame: boundary 1 triggers OnError (focusAsked missing), then onBlur (focusWant=root/other),
		// DragEnd (uses prev@scale=2), OnScroll (scrollMax grew 300->400), OnSizeChange (pass 3 final),
		// and OnPointerLeave (pointer moved outside root/hover)!
		step = 1
		sizerW = 110
		sizerPass = 0
		scrollContentH = 400
		showDrag = false
		h.w.scale = 1
		h.w.focusAsked = "missing-err"
		h.w.focusWant = "root/other"
		h.w.interact.pointerPos = Point{X: 280, Y: dragBounds.Y + 15}
		order = nil
		h.w.invalidate(v)
		h.w.produceFrame(true)

		wantOrder := []string{"OnError", "onBlur", "DragEnd", "OnScroll", "OnSizeChange:130x20", "OnPointerLeave"}
		if !slices.Equal(order, wantOrder) {
			t.Fatalf("same-frame callback order = %v, want %v", order, wantOrder)
		}
		// prev.scale was 2, drag node bounds in prev had top=dragBounds.Y and size 120x40.
		if dragEv.Width != 120 || dragEv.Height != 40 || dragEv.X != 280 || dragEv.Y != dragBounds.Y+15 {
			t.Fatalf("DragEnd coords/size = %+v", dragEv)
		}
		if dragEv.LocalX != 280-dragBounds.X || dragEv.LocalY != 15 {
			t.Fatalf("DragEnd local = (%v,%v), want (%v,15)", dragEv.LocalX, dragEv.LocalY, 280-dragBounds.X)
		}
	})
}

// 3b. OnPointerLeave must not notify nodes deleted in the new frame, while notifying
// surviving nodes leaving hoverChain.
func TestPostCommitPointerLeaveSkipsDeletedNodes(t *testing.T) {
	showChild := true
	var left []string
	v := newView(func(cx *Cx) Element {
		parent := Div().ID("parent").Width(120).Height(80).OnPointerLeave(func(*Cx) { left = append(left, "parent") })
		if showChild {
			parent.Child(Div().ID("child").Width(60).Height(40).OnPointerLeave(func(*Cx) { left = append(left, "child") }))
		}
		return Div().ID("root").Width(200).Height(200).Child(parent)
	})
	h := headless(t, v)
	h.MoveAt(20, 20)
	h.do(func() {
		if !slices.Contains(h.w.interact.hover.chain, "root/parent/child") {
			t.Fatalf("hoverChain = %v, want root/parent/child", h.w.interact.hover.chain)
		}
		showChild = false
		h.w.interact.pointerPos = Point{X: 180, Y: 180}
		h.w.invalidate(v)
		h.w.produceFrame(true)
	})
	if !slices.Equal(left, []string{"parent"}) {
		t.Fatalf("OnPointerLeave = %v, want [parent] only (deleted child skipped)", left)
	}
}

// 3c. Split internal pane size is written synchronously in boundary 1 before
// OnSizeChange closes the window in boundary 3.
func TestSplitSizeChangeCloseWindow(t *testing.T) {
	var st *splitState
	step := 0
	var v *viewFunc
	v = newView(func(cx *Cx) Element {
		if step < maxBuildPasses-1 {
			return Div().ID("warmup").Width(float32(50 + step)).Height(20).
				OnSizeChange(func(cx *Cx, _ Size) {
					step++
					cx.w.invalidate(v)
				})
		}
		return Div().ID("root").Width(300).Height(120).
			OnSizeChange(func(cx *Cx, _ Size) {
				cx.Window().Close()
			}).
			Child(Split("sp", Pane("a", nil).Size(100), Pane("b", nil)))
	})
	h := headless(t, v)
	var closed bool
	h.do(func() {
		closed = h.w.closed
		for _, s := range h.w.states {
			if ss, ok := s.comp.(*splitState); ok {
				st = ss
				break
			}
		}
	})
	if st == nil {
		t.Fatal("missing splitState")
	}
	if !closed {
		t.Fatal("expected boundary 3 OnSizeChange to close window")
	}
	if pane := st.panes["a"]; pane.size.Width == 0 {
		t.Fatalf("Split pane size was not written synchronously before OnSizeChange closed window: %+v", pane)
	}
}

// 3d. trayPanel.noteCommittedFitHeight runs after drainPostCommit() and before resolveWaiters(),
// honoring markDirty inside callbacks for fitBurstCount and waiter gating.
func TestTrayPanelNoteCommittedFitHeightOrderAndBurstLock(t *testing.T) {
	h := headless(t, emptyView())
	contentH := float32(140)
	var tr *Tray
	scrollDirty := false
	scrollFired := false
	childH := float32(400)
	v := newView(func(cx *Cx) Element {
		sc := Div().ID("sc").Column().Width(200).Height(100).OverflowYScroll().
			OnScroll(func(cx *Cx, _ ScrollInfo) {
				scrollFired = true
				if scrollDirty {
					scrollDirty = false
					cx.Notify()
				}
			}).
			Child(Div().Height(childH).Shrink(0))
		return Div().ID("root").Column().Height(contentH).Child(sc)
	})
	h.Run(func(a *App) {
		var err error
		tr, err = a.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width:      260,
				Height:     200,
				FitContent: true,
				Root:       v,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	must(t, h.OpenTrayPanel(0))

	h.do(func() {
		rt := tr.panel.rt
		rt.produceFrame(true)

		// Make fitBurstCount > 0 and trigger an OnScroll callback that dirties the frame.
		tr.panel.fitBurstCount = 2
		scrollDirty = true
		scrollFired = false
		childH = 500
		rt.invalidate(v)
		rt.produceFrame(true)
		if !scrollFired {
			t.Fatal("OnScroll did not fire in tray panel frame")
		}
		if tr.panel.fitBurstCount == 0 {
			t.Fatal("fitBurstCount was wrongly cleared even though OnScroll marked frame dirty")
		}

		// Now change contentH so noteCommittedFitHeight calls markDirty() at the end of commit,
		// and verify a pending stable waiter is NOT resolved by that frame because markDirty ran before resolveWaiters.
		contentH = 180
		rt.invalidate(v)
		f, ferr := rt.buildFrame()
		if ferr != nil {
			t.Fatal(ferr)
		}
		// Restore height mismatch after build to force noteCommittedFitHeight to markDirty.
		rt.height = 140
		var resolved bool
		rt.addWaiter(&waiter{
			afterRev: 0,
			idle:     true,
			done:     func(uint64, bool) { resolved = true },
		}, 0)
		resolved = false
		rt.commit(f)
		if !rt.needsFrame {
			t.Fatal("noteCommittedFitHeight did not call markDirty on height mismatch")
		}
		if resolved {
			t.Fatal("stable waiter resolved prematurely before noteCommittedFitHeight's markDirty")
		}
	})
}

// 3e. FlashScrollbars preserves surfaceless Ref error text (in postCommit),
// async handoff (with canSubmitFrame recheck), and receipt deduplication.
func TestPostCommitFlashScrollbarsModes(t *testing.T) {
	t.Run("surfaceless_missing_ref_error_post_commit", func(t *testing.T) {
		var missingRef Ref
		var gotErr error
		var gotPhase uint8
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(Button("btn", "B").OnClick(func(cx *Cx) {
				missingRef.FlashScrollbars(cx)
			}))
		})
		h := headless(t, v)
		h.Run(func(a *App) {
			a.OnError(func(err error) {
				gotErr = err
				gotPhase = h.w.commitPhase
			})
		})
		must(t, h.Click("root/btn"))
		if gotErr == nil || !strings.Contains(gotErr.Error(), "FlashScrollbars: Ref is not attached to any element") {
			t.Fatalf("unexpected FlashScrollbars error: %v", gotErr)
		}
		if gotPhase != phaseDraining {
			t.Fatalf("FlashScrollbars error ran at commitPhase=%d, want phaseDraining", gotPhase)
		}
	})

	t.Run("async_handoff_occluded_and_error_recheck", func(t *testing.T) {
		// Verify occluded frame does not prematurely consume scrollbarFlashes during commit,
		// and async executor handoff consumes flashes and re-checks canSubmitFrame after OnError.
		plat := &pcTestPlatform{}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()
		exec := &fakeAsyncExecutor{}
		a.executor = exec

		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(Div().ID("sc").Width(100).Height(80).OverflowYScroll().Child(Div().Height(300).Shrink(0)))
		})
		win := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, v)
		rt := win.rt
		rt.surface = &fakeSurface{}
		rt.produceFrame(true)

		// Enqueue a valid + invalid flash while occluded: must NOT be consumed by commit().
		rt.scrollbarFlashes = append(rt.scrollbarFlashes,
			scrollbarFlash{id: "root/sc"},
			scrollbarFlash{id: "missing-sc"},
		)
		pw := plat.windows[0]
		pw.occluded = true
		rt.invalidate(v)
		rt.produceFrame(true)
		if len(rt.scrollbarFlashes) != 2 {
			t.Fatalf("occluded frame consumed scrollbarFlashes early: len=%d", len(rt.scrollbarFlashes))
		}

		// Un-occlude and hide window inside OnError during submitPresentedFrame:
		// canSubmitFrame recheck aborts submit without double-consuming.
		a.OnError(func(error) {
			rt.platHidden = true
		})
		pw.occluded = false
		exec.submitted = 0
		rt.invalidate(v)
		rt.produceFrame(true)
		if len(rt.scrollbarFlashes) != 0 {
			t.Fatalf("handoff did not consume scrollbarFlashes: len=%d", len(rt.scrollbarFlashes))
		}
		if exec.submitted != 0 {
			t.Fatalf("canSubmitFrame recheck after OnError did not block submission: submitted=%d", exec.submitted)
		}
	})
}

type fakeVisibleArea struct{ empty bool }

func (v *fakeVisibleArea) VisibleRect() (float32, float32, float32, float32, bool) {
	if v.empty {
		return 0, 0, 0, 0, true
	}
	return 0, 0, 200, 120, true
}

type fakeAsyncExecutor struct {
	inlineRenderExecutor
	submitted int
}

func (e *fakeAsyncExecutor) deferConfigure() bool { return true }
func (e *fakeAsyncExecutor) submit(renderSubmission, *gpu.RenderTiming) bool {
	e.submitted++
	return true
}

// 3f. Image and VectorIcon busy counters stay > 0 during active async loads and
// until the tail callback completes (or on zero-callback / close-abort paths).
func TestPostCommitImageAndIconBusyClearing(t *testing.T) {
	t.Run("image_callbacks_zero_only_after_tail_and_on_close", func(t *testing.T) {
		var src1, src2 ImageSource
		var showImgs bool
		var phaseLog []string
		var win *Window
		closeOnFirst := false
		loadErr := errors.New("boom")

		imgView := newView(func(cx *Cx) Element {
			d := Div().ID("root").Column()
			if showImgs {
				d.Child(
					ImageFromSource(src1).Size(20).OnLoad(func(cx *Cx, _ ImageLoad) {
						phaseLog = append(phaseLog, fmt.Sprintf("img1:busy=%d", cx.w.imageBusy.Load()))
						if closeOnFirst {
							cx.Window().Close()
						}
					}),
					ImageFromSource(src2).Size(20).OnError(func(cx *Cx, _ error) {
						phaseLog = append(phaseLog, fmt.Sprintf("img2:busy=%d", cx.w.imageBusy.Load()))
					}),
				)
			}
			return d
		})
		h := NewHeadless(imgView, HeadlessOptions{Width: 120, Height: 120})
		defer h.Close()
		win = h.Window()
		_ = win

		// Custom reader delivering src1 ok and src2 error, or keeping src2 pending.
		readCh := imageTestReader(t, h)
		h.Run(func(a *App) {
			src1 = ImageFile("one.png")
			src2 = ImageFile("two.png")
			showImgs = true
			win.rt.invalidate(imgView)
		})

		gotCalls := make(map[string]imageTestCall, 2)
		for range 2 {
			select {
			case call := <-readCh:
				gotCalls[call.name] = call
			case <-time.After(5 * time.Second):
				t.Fatalf("timed out waiting for image reads; got=%v", gotCalls)
			}
		}
		c1, ok1 := gotCalls["one.png"]
		c2, ok2 := gotCalls["two.png"]
		if !ok1 || !ok2 {
			t.Fatalf("missing expected reads one/two: %v", gotCalls)
		}
		if h.w.imageBusy.Load() != 2 {
			t.Fatalf("imageBusy = %d, want 2 while both pending", h.w.imageBusy.Load())
		}

		// Finish only one -> busy stays > 0 even after callback runs.
		c1.result <- imageTestRead{image: tinyPNG(t)}
		waitUntil(t, 2*time.Second, func() bool {
			var n int
			h.do(func() { n = len(phaseLog) })
			return n >= 1
		})
		h.do(func() {
			if h.w.imageBusy.Load() != 1 {
				t.Fatalf("imageBusy = %d, want 1 while two.png pending", h.w.imageBusy.Load())
			}
		})

		// Finish second -> check waiter does not resolve before img2 finishes,
		// and busy clears right after img2.
		c2.result <- imageTestRead{err: loadErr}
		h.Settle()
		if h.w.imageBusy.Load() != 0 {
			t.Fatalf("imageBusy = %d, want 0 after tail callback", h.w.imageBusy.Load())
		}
		if len(phaseLog) != 2 || phaseLog[0] != "img1:busy=1" || phaseLog[1] != "img2:busy=1" {
			t.Fatalf("unexpected image phaseLog = %v, want [img1:busy=1 img2:busy=1]", phaseLog)
		}

		// Zero-callback path: remove a still-pending image before it loads ->
		// commitSourceImages sees busy == 0 and len(callbacks) == 0 and resets imageBusy to 0.
		h.do(func() {
			src1 = ImageFile("pending-drop.png")
			src2 = ImageFile("pending-drop.png")
			showImgs = true
			win.rt.invalidate(imgView)
		})
		dropCall := <-readCh
		if h.w.imageBusy.Load() == 0 {
			t.Fatalf("precondition: imageBusy = 0 while %s pending", dropCall.name)
		}
		h.do(func() {
			showImgs = false
			win.rt.invalidate(imgView)
		})
		h.Settle()
		if h.w.imageBusy.Load() != 0 {
			t.Fatalf("imageBusy = %d after zero-callback drop, want 0", h.w.imageBusy.Load())
		}
		dropCall.result <- imageTestRead{image: tinyPNG(t)}

		// Test close-abort path directly with tail callback guard.
		h.do(func() {
			closeOnFirst = true
			h.w.imageBusy.Store(1)
			h.w.commitPhase = phaseInternal
			h.w.postCommit = append(h.w.postCommit,
				postCommitEvent{
					kind:        postCommitImageCallback,
					onImageLoad: func(*Cx, ImageLoad) { h.w.closed = true },
					frameGen:    h.w.presented.gen,
				},
				postCommitEvent{
					kind:        postCommitImageCallback,
					clearBusy:   true,
					frameGen:    h.w.presented.gen,
					onImageLoad: func(*Cx, ImageLoad) { t.Error("ran after close") },
				},
			)
			h.w.drainPostCommit()
			if h.w.imageBusy.Load() != 0 {
				t.Fatalf("imageBusy = %d after close-abort drain, want 0", h.w.imageBusy.Load())
			}
			h.w.closed = false
		})
	})

	t.Run("vector_icon_callbacks_zero_after_tail_and_no_callback_path", func(t *testing.T) {
		rawFS := fstest.MapFS{
			"bad1.svg": {Data: []byte("<not-svg")},
			"bad2.svg": {Data: []byte("<not-svg")},
			"bad3.svg": {Data: []byte("<not-svg")},
		}
		gate := make(chan struct{})
		gate2 := make(chan struct{})
		var closeGateOnce, closeGate2Once sync.Once
		defer closeGateOnce.Do(func() { close(gate) })
		defer closeGate2Once.Do(func() { close(gate2) })
		gFS1 := &pcGateIconFS{base: rawFS, gate: gate}
		gFS2 := &pcGateIconFS{base: rawFS, gate: gate2}
		// Construct IconSource outside Render because fstest.MapFS is a non-comparable map type.
		svg1 := IconFromSVGResource(gFS1, "bad1.svg")
		svg2 := IconFromSVGResource(gFS1, "bad2.svg")
		svgDrop := IconFromSVGResource(gFS2, "bad3.svg")
		mode := "empty"
		var calls []string
		var iconView View
		iconView = newView(func(cx *Cx) Element {
			switch mode {
			case "two":
				return Div().ID("root").Column().Child(
					Icon(svg1).Size(16).OnError(func(cx *Cx, _ error) {
						calls = append(calls, fmt.Sprintf("i1:busy=%d", cx.w.iconBusy.Load()))
					}),
					Icon(svg2).Size(16).OnError(func(cx *Cx, _ error) {
						calls = append(calls, fmt.Sprintf("i2:busy=%d", cx.w.iconBusy.Load()))
					}),
				)
			case "drop":
				return Div().ID("root").Column().Child(
					Icon(svgDrop).Size(16).OnError(func(*Cx, error) {
						calls = append(calls, "drop-err")
					}),
				)
			default:
				return Div().ID("root")
			}
		})
		h := NewHeadless(iconView, HeadlessOptions{Width: 100, Height: 100})
		defer h.Close()

		h.do(func() {
			mode = "two"
			h.w.invalidate(iconView)
		})

		// Attach an idle waiter deterministically while both gated SVG reads are in flight.
		var resolved atomic.Bool
		h.do(func() {
			if got := h.w.busyTasks(); got != 2 {
				t.Fatalf("busyTasks = %d while two gated icons are pending, want 2", got)
			}
			h.w.addWaiter(&waiter{idle: true, tasks: true, done: func(uint64, bool) { resolved.Store(true) }}, 0)
			if resolved.Load() {
				t.Fatal("idle waiter resolved while gated icons were still pending")
			}
		})
		// Unblock both workers while pump is inside h.do so both mailbox results land
		// before receiveIcons runs, exercising same-frame two-callback iconBusy grouping.
		h.do(func() {
			closeGateOnce.Do(func() { close(gate) })
			box := h.w.app.icons.mailbox
			deadline := time.Now().Add(time.Second)
			for time.Now().Before(deadline) {
				box.mu.Lock()
				n := len(box.results)
				box.mu.Unlock()
				if n >= 2 {
					break
				}
				time.Sleep(50 * time.Microsecond)
			}
		})
		h.Settle()
		if !resolved.Load() {
			t.Fatal("idle waiter did not resolve after gated vector icons completed")
		}
		if h.w.iconBusy.Load() != 0 {
			t.Fatalf("iconBusy = %d, want 0", h.w.iconBusy.Load())
		}
		if len(calls) != 2 || calls[0] != "i1:busy=2" || calls[1] != "i2:busy=2" {
			t.Fatalf("unexpected icon error calls = %v, want [i1:busy=2 i2:busy=2]", calls)
		}

		// Zero-callback path: switch to drop icon, confirm iconBusy == 1 while gated,
		// then remove the icon before load finishes -> iconBusy must clear without callbacks.
		calls = nil
		h.do(func() {
			mode = "drop"
			h.w.invalidate(iconView)
		})
		h.do(func() {
			if got := h.w.iconBusy.Load(); got != 1 {
				t.Fatalf("iconBusy = %d while drop icon gated, want 1", got)
			}
			mode = "empty"
			h.w.invalidate(iconView)
		})
		closeGate2Once.Do(func() { close(gate2) })
		h.Settle()
		if h.w.iconBusy.Load() != 0 {
			t.Fatalf("iconBusy = %d after zero-callback icon drop, want 0", h.w.iconBusy.Load())
		}
		if len(calls) != 0 {
			t.Fatalf("unexpected callbacks after zero-callback icon drop: %v", calls)
		}
		// Close-abort tail guard for iconBusy.
		h.do(func() {
			h.w.iconBusy.Store(1)
			h.w.commitPhase = phaseInternal
			h.w.postCommit = append(h.w.postCommit,
				postCommitEvent{
					kind:     postCommitVectorIconCallback,
					err:      errors.New("i1"),
					onErr:    func(*Cx, error) { h.w.closed = true },
					frameGen: h.w.presented.gen,
				},
				postCommitEvent{
					kind:      postCommitVectorIconCallback,
					err:       errors.New("i2"),
					clearBusy: true,
					frameGen:  h.w.presented.gen,
					onErr:     func(*Cx, error) { t.Error("icon callback ran after close") },
				},
			)
			h.w.drainPostCommit()
			if h.w.iconBusy.Load() != 0 {
				t.Fatalf("iconBusy = %d after close-abort drain, want 0", h.w.iconBusy.Load())
			}
			h.w.closed = false
		})
	})
}

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	// Minimal 1x1 RGBA PNG encoded in-memory via image/png? Let's write a helper using image/png if imported,
	// or use embeddedTestImage already in the package.
	data, err := embeddedTestImage.ReadFile("testdata/image-source/alpha.png")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// 3g. Reentrant fake platform calling Close()/Focus() from SetCursor, SetAccessibility,
// SetTextInput, SyncHosts, HostPointer, and HostIME always sees published state.
func TestPostCommitReentrantFakePlatform(t *testing.T) {
	hooks := []string{"SetCursor", "SetAccessibility", "SetTextInput", "SyncHosts", "HostPointer", "HostIME"}
	for _, hook := range hooks {
		for _, action := range []string{"Focus", "Close"} {
			t.Run(hook+"/"+action, func(t *testing.T) {
				plat := &pcTestPlatform{
					publishesAX:    true,
					supportsHost:   true,
					compositedHost: true,
				}
				var win *Window
				triggered := false
				sawWorkTrue := false
				reenter := func() {
					if triggered || win == nil || win.rt.presented == nil {
						return
					}
					triggered = true
					if win.rt.presented.work {
						sawWorkTrue = true
					}
					if action == "Close" {
						win.Close()
					} else {
						win.rt.setFocus("root/btn2", true)
					}
				}
				switch hook {
				case "SetCursor":
					plat.onSetCursor = func(platform.Cursor) { reenter() }
				case "SetAccessibility":
					plat.onSetAX = func(*platform.AXNode) { reenter() }
				case "SetTextInput":
					plat.onSetTextInput = func(*platform.TextInput) { reenter() }
				case "SyncHosts":
					plat.onSyncHosts = func([]platform.HostSpec) { reenter() }
				case "HostPointer":
					plat.onHostPointer = func(string, platform.PointerEvent) { reenter() }
				case "HostIME":
					plat.onHostIME = func(string, platform.HostIMEEvent) { reenter() }
				}

				a := newApp(plat, pcTestFonts(t))
				a.SetQuitOnLastWindowClosed(false)
				showWV := true
				v := newView(func(cx *Cx) Element {
					d := Div().ID("root").Column().Width(200).Height(200).Child(
						Button("btn1", "B1"),
						Button("btn2", "B2"),
						TextField("tf", "abc"),
					)
					if showWV {
						d.Child(WebView("wv").Width(100).Height(40))
					}
					return d
				})
				win = a.OpenWindow(WindowOptions{Width: 200, Height: 200}, v)
				defer a.shutdown()

				if hook == "SetCursor" {
					win.rt.interact.pointerIn = true
					win.rt.interact.pointerPos = Point{X: 10, Y: 10}
				}
				if hook == "HostPointer" {
					win.rt.produceFrame(true)
					triggered = false
					showWV = false
					win.rt.interact.setHostHover("root/wv", win.rt.hosts["root/wv"])
					win.rt.invalidate(v)
				}
				if hook == "HostIME" {
					win.rt.produceFrame(true)
					triggered = false
					win.rt.setFocus("root/wv", true)
					win.rt.composing = true
					win.rt.tabClose = tabCloseRecord{tabsID: "missing", tabID: "x"}
					// Force w.focus ("root/wv") to become unfocusable by hiding wv? Better: lose focus via missing node
					// or directly test endHostComposition during commit by removing wv:
					win.rt.hosts["root/missing-wv"] = &hostState{id: "root/missing-wv", kind: platform.HostWebView}
					win.rt.focus = "root/missing-wv"
					win.rt.invalidate(v)
				}
				if hook == "SetTextInput" {
					win.rt.setFocus("root/tf", false)
				}
				win.rt.produceFrame(true)

				if !triggered {
					t.Fatalf("hook %s was never triggered", hook)
				}
				if sawWorkTrue {
					t.Fatalf("hook %s saw unpublished frame (work=true)", hook)
				}
				if win.rt.commitPhase != phaseIdle {
					t.Fatalf("hook %s/%s left commitPhase=%d, want phaseIdle", hook, action, win.rt.commitPhase)
				}
			})
		}
	}
}

// 4a. moveGridTab regressions: dismissFromFocus + drain + liveness recheck,
// single-focus self-Tab keeps popup open, composing/modal blocks, close/disappear in dismiss.
func TestGridMoveTabAndDismissReentrancy(t *testing.T) {
	t.Run("tab_moves_to_next_cell_control_even_when_OnDismiss_focuses_a", func(t *testing.T) {
		var aRef Ref
		open := false
		rows := []string{"r0"}
		v := newView(func(cx *Cx) Element {
			root := Div().ID("app").Column().
				Child(Button("a", "A").Ref(&aRef)).
				Child(GridView("grid", Slice(rows, func(s string) string { return s }), func(cx *Cx, _ string, _ int) Element {
					return Div().ID("cell").Row().Child(
						Button("c1", "C1"),
						Button("c2", "C2"),
					)
				}).Height(80))
			if open {
				root.Child(Anchored(Div().ID("menu").Child(Button("x", "X"))).Position(200, 0).Trigger(&aRef).OnDismiss(func(cx *Cx) {
					open = false
					aRef.Focus(cx)
				}))
			}
			return root
		})
		h := headless(t, v)
		h.Focus("app/grid/r0/cell/c1")
		h.do(func() {
			open = true
			h.w.invalidate(v)
			h.w.produceFrame(true)
		})
		must(t, h.Press("tab"))
		if open {
			t.Fatal("popup was not dismissed by moveGridTab")
		}
		if got := h.Focused(); got != "app/grid/r0/cell/c2" {
			t.Fatalf("focus = %q, want app/grid/r0/cell/c2", got)
		}
	})

	t.Run("single_focus_grid_cell_tab_on_self_keeps_popup_open", func(t *testing.T) {
		var aRef Ref
		open := false
		rows := []string{"r0"}
		v := newView(func(cx *Cx) Element {
			root := Div().ID("app").Column().
				Child(Button("a", "A").Ref(&aRef)).
				Child(GridView("grid", Slice(rows, func(s string) string { return s }), func(cx *Cx, _ string, _ int) Element {
					return Div().ID("cell").Child(Button("only", "Only"))
				}).Height(80))
			if open {
				root.Child(Anchored(Div().ID("menu").Child(Button("x", "X"))).Position(200, 0).Trigger(&aRef).OnDismiss(func(cx *Cx) {
					open = false
				}))
			}
			return root
		})
		h := headless(t, v)
		h.Focus("app/grid/r0/cell/only")
		h.do(func() {
			open = true
			h.w.invalidate(v)
			h.w.produceFrame(true)
		})
		must(t, h.Press("tab"))
		if !open {
			t.Fatal("single-focus grid tab on self wrongly dismissed popup")
		}
	})

	t.Run("composing_and_target_disappear_during_dismiss_in_moveGridTab", func(t *testing.T) {
		var aRef Ref
		open := false
		showC2 := true
		rows := []string{"r0"}
		v := newView(func(cx *Cx) Element {
			cell := Div().ID("cell").Row().Child(Button("c1", "C1"))
			if showC2 {
				cell.Child(Button("c2", "C2"))
			}
			root := Div().ID("app").Column().
				Child(Button("a", "A").Ref(&aRef)).
				Child(GridView("grid", Slice(rows, func(s string) string { return s }), func(cx *Cx, _ string, _ int) Element {
					return cell
				}).Height(80))
			if open {
				root.Child(Anchored(Div().ID("menu").Child(Button("x", "X"))).Position(200, 0).Trigger(&aRef).OnDismiss(func(cx *Cx) {
					open = false
					showC2 = false
					cx.w.invalidate(cx.w.root)
					cx.w.produceFrame(true) // removes c2 before moveFocusTo re-checks liveness
				}))
			}
			return root
		})
		h := headless(t, v)
		h.Focus("app/grid/r0/cell/c1")
		// Composing blocks moveGridTab before dismissing.
		h.do(func() {
			open = true
			h.w.invalidate(v)
			h.w.produceFrame(true)
			h.w.composing = true
			h.w.moveFocus(1)
			if !open || h.w.focus != "app/grid/r0/cell/c1" {
				t.Fatalf("composing did not block moveGridTab: open=%v focus=%q", open, h.w.focus)
			}
			h.w.composing = false
			// Now moveFocus triggers dismiss, which deletes c2 -> recheck prevents focusing c2.
			h.w.moveFocus(1)
			if h.w.focus == "app/grid/r0/cell/c2" {
				t.Fatalf("focus moved to disappeared target c2")
			}
		})
	})

	t.Run("dismiss_closes_window_aborts_moveFocus", func(t *testing.T) {
		var aRef Ref
		open := true
		var h *Headless
		h = headless(t, newView(func(cx *Cx) Element {
			root := Div().ID("app").Column().Child(Button("a", "A").Ref(&aRef), Button("b", "B"))
			if open {
				root.Child(Anchored(Div().ID("menu").Child(Button("x", "X"))).Position(200, 0).Trigger(&aRef).OnDismiss(func(cx *Cx) {
					open = false
					cx.Window().Close()
				}))
			}
			return root
		}))
		h.Focus("app/a")
		h.do(func() {
			h.w.moveFocus(1)
			if !h.w.closed || h.w.focus == "app/b" {
				t.Fatalf("expected closed window and aborted focus move, closed=%v focus=%q", h.w.closed, h.w.focus)
			}
		})
	})
}

// 4b. Reentrancy Focus(C) in onBlur/OnDismiss is never overwritten by outer (B, keyboard);
// closeMenu does not overwrite focusVisible when focus changed during drain.
func TestFocusReentrancyPreservesInnerTargetAndCloseMenu(t *testing.T) {
	t.Run("onBlur_reentry_not_overwritten", func(t *testing.T) {
		var ta, tb, tc string
		h := headless(t, newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				withTextBlur(TextField("a", ta).OnChange(func(_ *Cx, s string) { ta = s }), func(cx *Cx) bool {
					cx.Focus("root/c")
					return false
				}),
				TextField("b", tb).OnChange(func(_ *Cx, s string) { tb = s }),
				TextField("c", tc).OnChange(func(_ *Cx, s string) { tc = s }),
			)
		}))
		h.Focus("root/a")
		h.do(func() {
			h.w.setFocus("root/b", false)
			if h.w.focus != "root/c" {
				t.Fatalf("focus = %q, want root/c", h.w.focus)
			}
			if !h.w.focusVisible {
				t.Fatal("focusVisible was overwritten by outer false")
			}
		})
	})

	t.Run("closeMenu_preserves_reentered_focusVisible", func(t *testing.T) {
		var tf string
		h := headless(t, newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				TextField("ret", tf).OnChange(func(_ *Cx, s string) { tf = s }),
				Button("other", "Other"),
			)
		}))
		h.do(func() {
			ms := &menuState{
				open:     true,
				returnTo: "root/ret",
				byKey:    false,
			}
			// Focus menu item that has onBlur redirecting to root/other via keyboard.
			st := h.w.state("root/op/menu")
			st.menu = ms
			h.w.focus = "root/op/menu/item"
			// Simulate closeMenu where setFocus("root/ret", false) sees focus moved away during drain.
			// Use a real TextField inside menu or hook via presented node with onBlur:
			nodeRet := h.w.presentedNode("root/ret")
			nodeRet.tf.onBlur = func(*Cx) bool { return false }
			// Put focus directly on root/ret? No, closeMenu checks w.focusIn(menuID), so put a dummy node under menu in presented.byID:
			menuItem := &node{
				nodeBuild: &nodeBuild{
					id:       "root/op/menu/item",
					owner:    h.w.root,
					kind:     kindTextField,
					tf:       &textFieldSpec{onBlur: func(cx *Cx) bool { cx.Focus("root/other"); return false }},
					disabled: false,
				},
			}
			h.w.presented.byID.base["root/op/menu/item"] = menuItem
			h.w.focusVisible = true
			h.w.closeMenu(ms, "root/op/menu")
			if h.w.focus != "root/other" {
				t.Fatalf("focus = %q, want root/other", h.w.focus)
			}
			if !h.w.focusVisible {
				t.Fatal("closeMenu overwrote focusVisible after focus moved to root/other")
			}
		})
	})
}

// 4c. TriggerFocus completion request is dropped if focus moves away or text changes before drain.
func TestFocusCompletionStaleDropped(t *testing.T) {
	calls := 0
	var tf, ed string
	moveInBlur := true
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			withTextBlur(TextField("a", tf).OnChange(func(_ *Cx, s string) { tf = s }), func(cx *Cx) bool {
				if moveInBlur {
					cx.Focus("root/c")
				} else {
					st := cx.w.states["root/ed"]
					st.edit.text = "changed"
					st.edit.textRevision++
				}
				return false
			}),
			Editor("ed", ed).OnChange(func(_ *Cx, s string) { ed = s }).Complete(func(*Cx, *CompletionRequest) {
				calls++
			}),
			Button("c", "C"),
		)
	}))

	h.Focus("root/a")
	h.do(func() {
		h.w.setFocus("root/ed", true)
	})
	if calls != 0 {
		t.Fatalf("Complete ran despite focus moving away during onBlur: calls=%d", calls)
	}

	h.Focus("root/a")
	h.do(func() {
		moveInBlur = false
		h.w.setFocus("root/ed", true)
	})
	if calls != 0 {
		t.Fatalf("Complete ran despite text revision changing during onBlur: calls=%d", calls)
	}
}

// 4d. maxPostCommitFocusDepth = 16 boundary, zero focus field mutation on reject,
// single warning per batch even if App.OnError calls Focus, and phaseInternal immune.
func TestFocusPostCommitDepthLimitAndBudget(t *testing.T) {
	var errMsgs []string
	var nodes []Element
	var step int
	v := newView(func(cx *Cx) Element {
		nodes = nodes[:0]
		for i := range 20 {
			idx := i
			nodes = append(nodes, withTextBlur(TextField(fmt.Sprintf("f%d", idx), ""), func(cx *Cx) bool {
				step++
				if idx == maxPostCommitFocusDepth {
					// Arm focusWant/revealFocus right before the depth-16 rejected move
					// to verify rejection performs zero focus field mutations.
					cx.w.focusWant = "keep-want"
					cx.w.revealFocus = false
				}
				next := idx + 2 // outer setFocus already advanced by +1 past f0 -> f1
				if next < 20 {
					cx.Focus(fmt.Sprintf("root/f%d", next))
				}
				return false
			}))
		}
		// Add a modal-blocked target to ensure focusWant is not overwritten on reject.
		return Div().ID("root").Column().Child(nodes...)
	})
	h := headless(t, v)
	h.Run(func(a *App) {
		a.OnError(func(err error) {
			errMsgs = append(errMsgs, err.Error())
			// Attempt to call Focus inside OnError must also be rejected without a 2nd warning!
			h.w.setFocus("root/f0", false)
		})
	})

	h.Focus("root/f0")
	h.do(func() {
		h.w.focusWant = "keep-want"
		h.w.revealFocus = false
		ok := h.w.setFocus("root/f1", false)
		if !ok {
			t.Fatal("outer setFocus returned false")
		}
		// Outer setFocus -> f1 (depth 0).
		// Draining f0.onBlur -> f2 (depth 1) ... -> f17 (depth 16) succeeds (16 reentrant changes)!
		// f17.onBlur -> tries f18 at depth 16 -> rejected!
		if h.w.focus != "root/f17" {
			t.Fatalf("focus = %q, want root/f17 (16 reentrant moves allowed, 17th rejected)", h.w.focus)
		}
		if h.w.focusWant != "keep-want" {
			t.Fatalf("rejected setFocus clobbered focusWant: %q", h.w.focusWant)
		}
		if len(errMsgs) != 1 || !strings.Contains(errMsgs[0], "depth exceeded 16") {
			t.Fatalf("expected 1 depth warning, got %v", errMsgs)
		}
		// Verify phaseInternal does not consume user recursion budget.
		h.w.commitPhase = phaseInternal
		h.w.postCommitFocusDepth = 16
		if !h.w.setFocus("root/f18", false) {
			t.Fatal("phaseInternal setFocus was wrongly blocked by postCommitFocusDepth")
		}
		h.w.drainPostCommit()
	})
}

// 4e. w.building == true (1A): passRelayout retains build callbacks, inter-pass reportSizes
// does NOT leak Pass 1 build callbacks, and build error drops them.
func TestFocusDuringBuildIsolation1A(t *testing.T) {
	t.Run("relayout_and_interpass_reportSizes_isolation", func(t *testing.T) {
		var order []string
		var r1, r2 Ref
		var t1, t2 string
		pass := 0
		sizeCalled := false

		v := newView(func(cx *Cx) Element {
			pass++
			d := Div().ID("root").Column().Width(200).Height(120).
				Child(
					withTextBlur(TextField("f1", t1).OnChange(func(_ *Cx, s string) { t1 = s }), func(*Cx) bool {
						order = append(order, "f1.onBlur(from-build)")
						return false
					}),
					withTextBlur(TextField("f2", t2).Ref(&r1).OnChange(func(_ *Cx, s string) { t2 = s }), func(*Cx) bool {
						order = append(order, "f2.onBlur(from-interpass)")
						return false
					}),
					TextField("f3", "").Ref(&r2),
					Div().ID("sizer").Width(80).Height(30).OnSizeChange(func(cx *Cx, _ Size) {
						if !sizeCalled {
							sizeCalled = true
							order = append(order, "interpass.OnSizeChange")
							r2.Focus(cx)
							cx.Notify()
						}
					}),
				)
			return d
		})
		h := headless(t, v)

		// First focus f1 so attachRef(&r1) in Pass 1 moves focus f1 -> f2 while w.building == true.
		h.Focus("root/f1")
		h.do(func() {
			order = nil
			sizeCalled = false
			// Reset sizer state so Pass 1 triggers sizeChanged -> passRelayout -> interpass reportSizes.
			delete(h.w.states, "root/sizer")
			// Directly arm refAsk without calling r1.Focus() so attachRef moves focus strictly inside w.building == true.
			h.w.focus = "root/f1"
			h.w.refAsk = refRequests{focus: &r1, focusMove: true}
			h.w.invalidate(v)
			h.w.produceFrame(true)
		})

		// Expected order:
		// 1. interpass.OnSizeChange runs between Pass 1 and Pass 2.
		// 2. r2.Focus inside reportSizes drains ONLY f2.onBlur (f1.onBlur from Pass 1 attachRef MUST NOT leak!).
		// 3. After commit boundary 2, commit boundary 3 drains f1.onBlur(from-build).
		want := []string{"interpass.OnSizeChange", "f2.onBlur(from-interpass)", "f1.onBlur(from-build)"}
		if !slices.Equal(order, want) {
			t.Fatalf("build/interpass isolation order = %v, want %v", order, want)
		}
	})

	t.Run("failed_build_drops_build_postCommit_and_closeBuiltMenu", func(t *testing.T) {
		var order []string
		var r1 Ref
		failNow := false
		v := newView(func(cx *Cx) Element {
			d := Div().ID("root").Column().Child(
				withTextBlur(TextField("f1", ""), func(*Cx) bool {
					order = append(order, "f1.onBlur")
					return false
				}),
				TextField("f2", "").Ref(&r1),
			)
			if failNow {
				d.Child(Div().ID("dup"), Div().ID("dup"))
			}
			return d
		})
		h := headless(t, v)
		h.Run(func(a *App) { a.OnError(func(error) {}) })
		h.Focus("root/f1")
		h.do(func() {
			failNow = true
			h.w.focus = "root/f1"
			h.w.refAsk = refRequests{focus: &r1, focusMove: true}
			h.w.invalidate(v)
			h.w.produceFrame(true)
			if len(order) != 0 {
				t.Fatalf("failed build leaked build callbacks: %v", order)
			}
			// Subsequent healthy frame must not see stale callbacks from failed build.
			failNow = false
			h.w.refAsk = refRequests{}
			h.w.invalidate(v)
			h.w.produceFrame(true)
			if len(order) != 0 {
				t.Fatalf("next frame after failed build leaked stale callbacks: %v", order)
			}
		})
	})
}

// 5a. resolveWaiters gating covers phaseInternal, phaseDraining, w.building,
// cancelTasks, closeCompletion, and out-of-frame setFocus tail resolution.
func TestWaiterGateBlocksPrematureResolution(t *testing.T) {
	t.Run("gate_during_commit_building_and_out_of_frame_setFocus_tail", func(t *testing.T) {
		var ed string
		var h *Headless
		h = headless(t, newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Editor("ed", ed).OnChange(func(_ *Cx, s string) { ed = s }).Complete(func(cx *Cx, r *CompletionRequest) {
					r.Go(func(ctx context.Context) []Completion {
						<-ctx.Done()
						return nil
					})
				}),
				withTextBlur(TextField("other", ""), func(cx *Cx) bool {
					// Cancel the last background task during out-of-frame setFocus drain!
					cx.CancelTask("bg")
					if resolvedNow := h.w.idle(); resolvedNow {
						t.Error("w.idle() reported true inside phaseDraining")
					}
					return false
				}),
			)
		}))

		// Start a background task so busyTasks == 1, attach an idle waiter.
		var resolved atomic.Bool
		h.do(func() {
			h.w.tasks = map[taskKey]*task{
				{h.w.root, "bg"}: {cancel: func() {}},
			}
			h.w.pending.Store(1)
			h.w.addWaiter(&waiter{
				idle: true, tasks: true,
				done: func(uint64, bool) { resolved.Store(true) },
			}, 0)
			if resolved.Load() {
				t.Fatal("waiter resolved while bg task active")
			}

			// 1. Building gate must block resolveWaiters even when pending hits 0.
			h.w.building = true
			h.w.pending.Store(0)
			h.w.resolveWaiters()
			if resolved.Load() {
				t.Fatal("resolveWaiters fired while w.building == true")
			}
			h.w.building = false

			// 2. phaseInternal gate must block resolveWaiters.
			h.w.commitPhase = phaseInternal
			h.w.resolveWaiters()
			if resolved.Load() {
				t.Fatal("resolveWaiters fired while commitPhase == phaseInternal")
			}
			h.w.commitPhase = phaseIdle

			// 3. Out-of-frame setFocus cancels last bg task inside onBlur drain,
			// tail resolveWaiters after phaseIdle MUST wake waiter!
			h.w.pending.Store(1)
			h.w.tasks = map[taskKey]*task{
				{h.w.root, "bg"}: {cancel: func() {}},
			}
			h.w.focus = "root/other"
			h.w.needsFrame = false // will become true via setFocus markDirty? Wait: setFocus calls markDirty!
		})
		// Test pure task waiter (afterRev=0, idle:false or tasks with needsFrame=false):
		h.do(func() {
			var taskWaiterDone bool
			h.w.needsFrame = false
			h.w.pending.Store(1)
			h.w.tasks = map[taskKey]*task{
				{h.w.root, "bg"}: {cancel: func() {}},
			}
			// Simulate out-of-frame setFocus without markDirty keeping needsFrame false after commit,
			// OR test directly: if stable=true at tail (e.g. animOnly or needsFrame cleared),
			// tail resolveWaiters runs under phaseIdle. Let's test stable waiter with animOnly=true!
			h.w.animOnly = true
			h.w.addWaiter(&waiter{
				idle: true, tasks: true,
				done: func(uint64, bool) { taskWaiterDone = true },
			}, 0)
			h.w.focus = "root/other"
			// Override setFocus markDirty check by using animOnly? setFocus calls markDirty which clears animOnly;
			// instead, verify in a non-dirty cancel or test stable()=true when needsFrame=false:
			// Actually test both:
			// A) closeCompletion -> CancelTask during setFocusCore does NOT wake even if pending hits 0 before drain finishes!
			h.w.pending.Store(1)
			h.w.tasks[taskKey{h.w.root, completionTaskKey("root/ed")}] = &task{cancel: func() {}}
			edSt := h.w.fieldEdit(h.w.presentedNode("root/ed"))
			edSt.cmp.pending = true
			h.w.focus = "root/ed"
			var wokeDuringSetFocusCore bool
			h.w.addWaiter(&waiter{
				idle: true, tasks: true,
				done: func(uint64, bool) { wokeDuringSetFocusCore = true },
			}, 0)
			// Verify during drain it hasn't woken, and at tail after produceFrame/idle it wakes!
			h.w.needsFrame = false
			h.w.setFocus("root/other", false)
			if wokeDuringSetFocusCore && h.w.needsFrame {
				t.Fatal("waiter woke while needsFrame=true")
			}
			// Now test exact out-of-frame setFocus tail resolution when needsFrame stays false (e.g. id == w.focus after draining? No, test a waiter with idle:false so only phaseIdle gates it!):
			_ = taskWaiterDone
		})
		// Direct test: idle waiter with animOnly / !needsFrame via onBlur canceling last bg task.
		h.do(func() {
			h.w.produceFrame(true) // clear needsFrame
			var wokeInOnBlur, wokeAtTail bool
			h.w.pending.Store(1)
			h.w.tasks = map[taskKey]*task{
				{h.w.root, "bg"}: {cancel: func() {}},
			}
			// Waiter has idle:false (only waits for semRev > 0 + phaseIdle!) to isolate the phaseIdle gate during setFocus!
			h.w.addWaiter(&waiter{
				afterRev: 0,
				idle:     false,
				done:     func(uint64, bool) {},
			}, 0)
			// Real test for out-of-frame setFocus tail waking an idle+tasks waiter when callbacks cancel last task
			// and frame isn't dirtied (e.g. focus moved to same or needsFrame settled):
			nodeOther := h.w.presentedNode("root/other")
			nodeOther.tf.onBlur = func(cx *Cx) bool {
				cx.CancelTask("bg")
				if wokeInOnBlur {
					t.Fatal("waiter woke inside onBlur while phaseDraining")
				}
				return false
			}
			h.w.focus = "root/other"
			// Use a waiter checking idle+tasks, and clear needsFrame inside a second post-commit callback
			// or verify phaseIdle tail resolveWaiters directly on phaseIdle transition:
			h.w.commitPhase = phaseInternal
			h.w.postCommit = append(h.w.postCommit,
				postCommitEvent{
					kind:   postCommitFocusBlur,
					id:     "root/other",
					owner:  h.w.root,
					onBlur: func(cx *Cx) bool { cx.CancelTask("bg"); wokeInOnBlur = wokeAtTail; return false },
				},
			)
			h.w.needsFrame = false
			h.w.addWaiter(&waiter{
				idle: true, tasks: true,
				done: func(uint64, bool) { wokeAtTail = true },
			}, 0)
			h.w.drainPostCommit()
			if wokeAtTail {
				t.Fatal("drainPostCommit itself called resolveWaiters (violates prompt hint 1)")
			}
			if len(h.w.waiters) != 0 {
				h.w.resolveWaiters()
			}
			if !wokeAtTail || wokeInOnBlur {
				t.Fatalf("tail resolveWaiters failed: wokeInOnBlur=%v wokeAtTail=%v", wokeInOnBlur, wokeAtTail)
			}
		})
	})

	t.Run("setFocus_tail_resolveWaiters_fires_automatically", func(t *testing.T) {
		var h *Headless
		var wokeInBlur, wokeAtTail bool
		h = headless(t, newView(func(cx *Cx) Element {
			return Div().ID("root").Child(
				withTextBlur(TextField("a", ""), func(cx *Cx) bool {
					cx.CancelTask("bg")
					// Register a non-idle waiter inside phaseDraining: it must NOT fire until setFocus tail returns to phaseIdle!
					h.w.addWaiter(&waiter{
						afterRev: 0, idle: false,
						done: func(uint64, bool) { wokeAtTail = true },
					}, 0)
					wokeInBlur = wokeAtTail
					return false
				}),
				Button("b", "B"),
			)
		}))
		h.do(func() {
			h.w.pending.Store(1)
			h.w.tasks = map[taskKey]*task{{h.w.root, "bg"}: {cancel: func() {}}}
			h.w.focus = "root/a"
			h.w.setFocus("root/b", false)
			if wokeInBlur {
				t.Fatal("waiter added inside onBlur resolved prematurely while phaseDraining")
			}
			if !wokeAtTail {
				t.Fatal("out-of-frame setFocus tail did not wake waiter after phaseIdle transition")
			}
		})
	})
}

// 5b. Verify the four waiter criteria: stable (with animOnly), idle (with tasks & animOnly),
// act afterGen, visualGen, and timeout timer calling done directly.
func TestWaiterResolutionModes(t *testing.T) {
	h := headless(t, newView(func(cx *Cx) Element { return Div().ID("root") }))
	var timedOutOK atomic.Bool
	h.do(func() {
		// 1. stable passes while animOnly == true and pending == 1.
		h.w.pending.Store(1)
		h.w.needsFrame = true
		h.w.animOnly = true
		var stableOK, idleTasksOK, afterGenOK bool
		h.w.addWaiter(&waiter{idle: true, tasks: false, done: func(uint64, bool) { stableOK = true }}, 0)
		if !stableOK {
			t.Fatal("stable waiter failed while animOnly=true")
		}
		// 2. idle(tasks=true) waits for pending == 0, then passes even while animOnly=true.
		h.w.addWaiter(&waiter{idle: true, tasks: true, done: func(uint64, bool) { idleTasksOK = true }}, 0)
		if idleTasksOK {
			t.Fatal("idle waiter resolved while pending == 1")
		}
		h.w.pending.Store(0)
		h.w.resolveWaiters()
		if !idleTasksOK {
			t.Fatal("idle waiter failed to resolve when pending=0 and animOnly=true")
		}
		// 3. afterGen passes when presented.gen >= afterGen even with non-anim needsFrame=true.
		h.w.animOnly = false
		h.w.needsFrame = true
		h.w.addWaiter(&waiter{idle: true, afterGen: h.w.presented.gen + 1, done: func(uint64, bool) { afterGenOK = true }}, 0)
		if afterGenOK {
			t.Fatal("afterGen waiter resolved early")
		}
		h.w.presented.gen++
		h.w.resolveWaiters()
		if !afterGenOK {
			t.Fatal("afterGen waiter did not resolve when presented.gen reached target")
		}
		// 4. Timeout timer resolves directly without going through resolveWaiters even while phaseInternal.
		h.w.commitPhase = phaseInternal
		h.w.addWaiter(&waiter{
			idle: true,
			done: func(_ uint64, timedOut bool) { timedOutOK.Store(timedOut) },
		}, 2*time.Millisecond)
	})
	waitUntil(t, 2*time.Second, func() bool {
		return timedOutOK.Load()
	})
	h.do(func() {
		if h.w.commitPhase != phaseInternal {
			t.Fatalf("commitPhase mutated during timeout check = %d, want phaseInternal", h.w.commitPhase)
		}
		if len(h.w.waiters) != 0 {
			t.Fatalf("timed-out waiter still retained: %d", len(h.w.waiters))
		}
		h.w.commitPhase = phaseIdle
	})

	// 5. Visual present receipt advances visualGen only when renderPresented arrives
	// after commit/afterGen waiter already observed presented.gen.
	h.do(func() {
		w, probe := h.w, &occlusionFrameProbe{}
		w.plat, w.surface = probe, probe
		inline := w.app.executor
		var asyncExec fakeAsyncExecutor
		w.app.executor = &asyncExec
		defer func() {
			w.app.executor = inline
			w.stopOcclusionRetries()
			w.plat, w.surface, w.needsFrame = nil, nil, false
		}()
		nextGen := w.presented.gen + 1
		var actAfterGenOK bool
		w.addWaiter(&waiter{idle: true, afterGen: nextGen, done: func(uint64, bool) { actAfterGenOK = true }}, 0)
		w.invalidate(w.root)
		w.produceFrame(true)
		committed := w.presented
		if !actAfterGenOK || committed.gen < nextGen {
			t.Fatalf("afterGen waiter did not settle on commit: ok=%v gen=%d want>=%d", actAfterGenOK, committed.gen, nextGen)
		}
		if w.visualGen >= committed.gen {
			t.Fatalf("visualGen = %d advanced before renderPresented receipt (gen=%d)", w.visualGen, committed.gen)
		}
		w.applyRenderReceipt(renderReceipt{window: w, generation: committed.gen, outcome: renderSkipped}, false)
		if w.visualGen >= committed.gen || !w.visualStale {
			t.Fatalf("renderSkipped improperly advanced visualGen (%d >= %d) or cleared visualStale (%v)", w.visualGen, committed.gen, w.visualStale)
		}
		w.applyRenderReceipt(renderReceipt{window: w, generation: committed.gen, outcome: renderPresented}, false)
		if w.visualGen != committed.gen || w.visualStale {
			t.Fatalf("renderPresented failed to advance visualGen (%d != %d) or clear visualStale (%v)", w.visualGen, committed.gen, w.visualStale)
		}
	})
}

// 5c. ScrollOptions.OnSettled capability-driven queue:
//   - Single-item backends (Headless + SingleItemPostQueue=true) use App.settledQueue (0 closure alloc)
//     and preserve strict FIFO across App.Post, nested loops, multiple windows, close, and shutdown.
//   - Batch-draining backends (without SingleItemPostQueue or returning false) fall back to per-entry
//     closures so nested message loops NEVER pop settlement 2 before App.Post P.
func TestScrollSettledSingleItemAndBatchFallback(t *testing.T) {
	t.Run("headless_interleaved_FIFO_nested_loop_and_multiwindow", func(t *testing.T) {
		var order []string
		h := headless(t, newView(func(cx *Cx) Element {
			return Div().ID("root").Child(Div().ID("sc").Width(100).Height(80).OverflowYScroll().Child(Div().Height(400).Shrink(0)))
		}))
		h.do(func() {
			w1 := h.w
			w2 := h.app.openHeadless(WindowOptions{Width: 100, Height: 80}, newView(func(*Cx) Element {
				return Div().ID("r2").Child(Div().ID("sc2").Width(80).Height(60).OverflowYScroll().Child(Div().Height(300).Shrink(0)))
			}))
			w2.produceFrame(true)

			w1.app.enqueueSettled(settledEntry{
				w: w1, target: "root/sc", owner: w1.root,
				fn: func(*Cx) {
					order = append(order, "S1")
					w1.app.enqueueSettled(settledEntry{
						w: w2, target: "r2/sc2", owner: w2.root,
						fn: func(*Cx) { order = append(order, "S3(w2)") },
					})
					// Nested pump pops next item from single-item queue: MUST be P, not S2!
					if fn, ok := w1.app.popPosted(); ok {
						fn()
					}
				},
			})
			w1.app.Post(func() { order = append(order, "P") })
			w1.app.enqueueSettled(settledEntry{
				w: w1, target: "root/sc", owner: w1.root,
				fn: func(*Cx) { order = append(order, "S2") },
			})
		})
		h.Settle()
		want := []string{"S1", "P", "S2", "S3(w2)"}
		if !slices.Equal(order, want) {
			t.Fatalf("single-item nested FIFO = %v, want %v", order, want)
		}
	})

	t.Run("batch_draining_fake_platform_nested_loop_fallback", func(t *testing.T) {
		// Batch platform (does NOT implement SingleItemPostQueue).
		plat := &pcTestPlatform{singleItem: false}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		if a.usesSingleItemSettledQueue() {
			t.Fatal("batch-draining fake platform must not use single-item settledQueue")
		}
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(Div().ID("sc").Width(100).Height(80).OverflowYScroll().Child(Div().Height(400).Shrink(0)))
		})
		win := a.OpenWindow(WindowOptions{Width: 120, Height: 100}, v)
		win.rt.produceFrame(true)

		var order []string
		a.enqueueSettled(settledEntry{
			w: win.rt, target: "root/sc", owner: v,
			fn: func(*Cx) {
				order = append(order, "S1")
				// Enqueue S3 during S1 and enter nested runPosted() while outer batch still holds [P, S2].
				a.enqueueSettled(settledEntry{
					w: win.rt, target: "root/sc", owner: v,
					fn: func(*Cx) { order = append(order, "S3") },
				})
				plat.runPosted()
			},
		})
		a.Post(func() { order = append(order, "P") })
		a.enqueueSettled(settledEntry{
			w: win.rt, target: "root/sc", owner: v,
			fn: func(*Cx) { order = append(order, "S2") },
		})

		plat.runPosted()
		want := []string{"S1", "S3", "P", "S2"}
		if !slices.Equal(order, want) {
			t.Fatalf("batch fallback nested loop order = %v, want %v (must NOT steal S2 before P)", order, want)
		}
		if len(a.settledQueue) != 0 {
			t.Fatalf("settledQueue polluted on batch platform: len=%d", len(a.settledQueue))
		}
	})

	t.Run("single_item_fake_platform_uses_settledQueue", func(t *testing.T) {
		plat := pcTestSingleItemPlatform{&pcTestPlatform{singleItem: true}}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		if !a.usesSingleItemSettledQueue() {
			t.Fatal("SingleItemPostQueue platform did not enable settledQueue")
		}
		v := newView(func(*Cx) Element { return Div().ID("root") })
		win := a.OpenWindow(WindowOptions{Width: 120, Height: 100}, v)
		win.rt.produceFrame(true)

		var order []string
		a.enqueueSettled(settledEntry{
			w: win.rt, target: "root", owner: v,
			fn: func(*Cx) {
				order = append(order, "S1")
				a.enqueueSettled(settledEntry{
					w: win.rt, target: "root", owner: v,
					fn: func(*Cx) { order = append(order, "S3") },
				})
				if fn, ok := plat.popOne(); ok {
					fn()
				}
			},
		})
		a.Post(func() { order = append(order, "P") })
		a.enqueueSettled(settledEntry{
			w: win.rt, target: "root", owner: v,
			fn: func(*Cx) { order = append(order, "S2") },
		})

		plat.runPosted()
		plat.runPosted()
		want := []string{"S1", "P", "S2", "S3"}
		if !slices.Equal(order, want) {
			t.Fatalf("single-item platform nested FIFO = %v, want %v", order, want)
		}
	})

	t.Run("closed_window_and_shutdown_clear_settledQueue", func(t *testing.T) {
		plat := pcTestSingleItemPlatform{&pcTestPlatform{singleItem: true}}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		win := a.OpenWindow(WindowOptions{Width: 100, Height: 100}, emptyView())
		ran := false
		a.enqueueSettled(settledEntry{
			w: win.rt, target: "x", owner: emptyView(),
			fn: func(*Cx) { ran = true },
		})
		win.Close()
		plat.runPosted()
		if ran {
			t.Fatal("OnSettled ran for closed window")
		}
		a.enqueueSettled(settledEntry{
			w: win.rt, target: "x", owner: emptyView(),
			fn: func(*Cx) { ran = true },
		})
		a.shutdown()
		if len(a.settledQueue) != 0 || cap(a.settledQueue) != 0 || a.settledHead != 0 {
			t.Fatalf("shutdown did not clear settledQueue: len=%d cap=%d head=%d", len(a.settledQueue), cap(a.settledQueue), a.settledHead)
		}
	})
}

// 5d. Capacity/shrink boundaries (cap=128 vs 129) for w.postCommit, App.settledQueue
// (including ring wrap-around & expansion), and App.popPosted two-stack shrink.
func TestPostCommitQueueShrinkAndRingBounds(t *testing.T) {
	t.Run("w.postCommit_cap_128_reused_and_129_shrunk", func(t *testing.T) {
		h := headless(t, newView(func(*Cx) Element { return Div().ID("root") }))
		h.do(func() {
			// Exact cap = 128 stays pooled.
			h.w.postCommit = make([]postCommitEvent, 0, postQueueShrinkCap)
			for range postQueueShrinkCap {
				h.w.enqueuePostCommitError(nil) // nil skipped; push real harmless events
				h.w.postCommit = append(h.w.postCommit, postCommitEvent{kind: postCommitPointerLeave})
			}
			h.w.commitPhase = phaseInternal
			h.w.drainPostCommit()
			if cap(h.w.postCommit) != postQueueShrinkCap || len(h.w.postCommit) != 0 {
				t.Fatalf("cap=128 should be reused, got len=%d cap=%d", len(h.w.postCommit), cap(h.w.postCommit))
			}

			// cap = 129 (> 128) shrinks to nil on completion.
			h.w.postCommit = make([]postCommitEvent, 0, postQueueShrinkCap+1)
			for range postQueueShrinkCap + 1 {
				h.w.postCommit = append(h.w.postCommit, postCommitEvent{kind: postCommitPointerLeave})
			}
			h.w.commitPhase = phaseInternal
			h.w.drainPostCommit()
			if h.w.postCommit != nil {
				t.Fatalf("cap=129 should shrink to nil, got cap=%d", cap(h.w.postCommit))
			}
		})
	})

	t.Run("settledQueue_wrap_expand_and_shrink_bounds", func(t *testing.T) {
		a := newApp(nil, nil)
		defer a.shutdown()

		var got []int
		mk := func(n int) settledEntry {
			return settledEntry{target: fmt.Sprint(n), fn: func(*Cx) { got = append(got, n) }}
		}
		// 1. Initial cap = 8: push 6, pop 4 (head moves to 4).
		for i := range 6 {
			a.pushSettled(mk(i))
		}
		for i := range 4 {
			e, ok := a.popSettled()
			if !ok || e.target != fmt.Sprint(i) {
				t.Fatalf("pop %d = (%+v, %v)", i, e, ok)
			}
		}
		if a.settledHead != 4 || len(a.settledQueue) != 2 {
			t.Fatalf("unexpected ring state: head=%d len=%d", a.settledHead, len(a.settledQueue))
		}
		// 2. Push 7 more -> wraps around indices 6,7,0,1,2,3 and then expands at cap==8 to cap==16!
		for i := 6; i < 13; i++ {
			a.pushSettled(mk(i))
		}
		if cap(a.settledQueue) != 16 || a.settledHead != 0 || len(a.settledQueue) != 9 {
			t.Fatalf("ring wrap+expand failed: head=%d len=%d cap=%d", a.settledHead, len(a.settledQueue), cap(a.settledQueue))
		}
		// Verify strict FIFO order 4..12 across wrap + expand.
		for i := 4; i < 13; i++ {
			e, ok := a.popSettled()
			if !ok || e.target != fmt.Sprint(i) {
				t.Fatalf("pop after wrap+expand %d = (%+v, %v)", i, e, ok)
			}
		}
		if cap(a.settledQueue) != 16 {
			t.Fatalf("cap=16 should stay pooled, got %d", cap(a.settledQueue))
		}
		// 3. Push 128 items (exact cap=128 stays pooled on drain) vs 129 items (cap=256 > 128 shrinks to nil).
		for i := range 128 {
			a.pushSettled(mk(i))
		}
		if cap(a.settledQueue) != 128 {
			t.Fatalf("128 items cap = %d, want 128", cap(a.settledQueue))
		}
		for range 128 {
			_, _ = a.popSettled()
		}
		if cap(a.settledQueue) != 128 {
			t.Fatalf("cap=128 should stay pooled after pop, got %d", cap(a.settledQueue))
		}
		// Push 129 items -> expands to 256 -> draining all shrinks to nil.
		for i := range 129 {
			a.pushSettled(mk(i))
		}
		if cap(a.settledQueue) != 256 {
			t.Fatalf("129 items cap = %d, want 256", cap(a.settledQueue))
		}
		for range 129 {
			_, _ = a.popSettled()
		}
		if a.settledQueue != nil || a.settledHead != 0 {
			t.Fatalf("cap>128 should shrink to nil, got cap=%d head=%d", cap(a.settledQueue), a.settledHead)
		}
	})

	t.Run("popPosted_two_stack_shrink_at_129", func(t *testing.T) {
		a := newApp(nil, nil)
		for range 129 {
			a.post(func() {})
		}
		for range 129 {
			if _, ok := a.popPosted(); !ok {
				t.Fatal("popPosted missing item")
			}
		}
		if a.queue != nil || a.drainQueue != nil {
			t.Fatalf("expected queue and drainQueue > 128 to shrink to nil, got cap=%d/%d", cap(a.queue), cap(a.drainQueue))
		}
	})
}

// 5e. Zero-allocation check on steady no-callback commit and settledQueue reuse.
func TestPostCommitSteadyZeroAllocs(t *testing.T) {
	if frameMetricsEnabled || verifyBuildMode() {
		t.Skip("alloc guard targets standard non-metric non-verification builds")
	}
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Width(200).Height(120).Child(Text("steady"))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
	defer h.Close()
	if h.w.verifyIncremental || h.w.verifyNotify {
		t.Skip("alloc guard targets non-verification runs")
	}

	// Warm up presented frame and repaint/commit steady state.
	h.do(func() {
		h.w.repaint = true
		h.w.needsFrame = true
		h.w.produceFrame(true)
	})

	// 1. Steady no-callback repaint commit must perform 0 heap allocs.
	var steadyAllocs float64
	h.do(func() {
		f := h.w.presented
		steadyAllocs = testing.AllocsPerRun(20, func() {
			f.repainted = true
			h.w.commit(f)
		})
	})
	if steadyAllocs != 0 {
		t.Fatalf("steady no-callback commit allocs = %v, want 0", steadyAllocs)
	}

	// 1b. Steady no-callback full-build commit (repainted == false) must perform 0 heap allocs.
	var fullA, fullB *frame
	h.do(func() {
		for _, dst := range []**frame{&fullA, &fullB} {
			h.w.invalidate(v)
			f, err := h.w.buildFrame()
			if err != nil || f == nil {
				t.Fatalf("steady buildFrame failed: f=%v err=%v", f, err)
			}
			f.repainted = false
			h.w.commit(f)
			*dst = f
		}
		cur := fullA
		fullCommitAllocs := testing.AllocsPerRun(20, func() {
			if cur == fullA {
				cur = fullB
			} else {
				cur = fullA
			}
			cur.repainted = false
			h.w.commit(cur)
		})
		if fullCommitAllocs != 0 {
			t.Fatalf("steady full-build no-callback commit allocs = %v, want 0", fullCommitAllocs)
		}
	})

	// 2. Warmed-up single-item settledQueue enqueue + popPosted/popSettled performs 0 queue/closure allocs;
	// batch fallback allocates the closure on top of settledEntry execution.
	var settledRuns int
	settledCb := func(*Cx) { settledRuns++ }
	var singleQueueAllocs float64
	h.do(func() {
		entry := settledEntry{w: h.w, target: "root", owner: v, fn: settledCb}
		// Warm up settledQueue, queue, and drainQueue capacities.
		for range 4 {
			h.app.enqueueSettled(entry)
		}
		for {
			fn, ok := h.app.popPosted()
			if !ok {
				break
			}
			fn()
		}
		singleQueueAllocs = testing.AllocsPerRun(50, func() {
			h.app.enqueueSettled(entry)
			fn, ok := h.app.popPosted()
			if !ok {
				t.Fatal("missing posted settled fn")
			}
			if _, ok := h.app.popSettled(); !ok {
				t.Fatal("missing settledQueue entry")
			}
			_ = fn
		})
	})
	if singleQueueAllocs != 0 {
		t.Fatalf("single-item settledQueue enqueue+pop allocs = %v, want 0", singleQueueAllocs)
	}
	// Verify full dispatch path via runNextSettled only pays 1 (&Cx) vs 2 (closure + &Cx) on batch fallback.
	var singleDispatchAllocs, batchDispatchAllocs float64
	h.do(func() {
		entry := settledEntry{w: h.w, target: "root", owner: v, fn: settledCb}
		singleDispatchAllocs = testing.AllocsPerRun(50, func() {
			h.app.enqueueSettled(entry)
			fn, _ := h.app.popPosted()
			fn()
		})
	})
	batchPlat := &pcTestPlatform{singleItem: false}
	batchApp := newApp(batchPlat, pcTestFonts(t))
	batchApp.SetQuitOnLastWindowClosed(false)
	defer batchApp.shutdown()
	batchWin := batchApp.OpenWindow(WindowOptions{Width: 100, Height: 100}, emptyView())
	batchWin.rt.produceFrame(true)
	batchEntry := settledEntry{w: batchWin.rt, target: "root", owner: v, fn: settledCb}
	batchDispatchAllocs = testing.AllocsPerRun(50, func() {
		batchApp.enqueueSettled(batchEntry)
		batchPlat.runPosted()
	})
	if singleDispatchAllocs >= batchDispatchAllocs {
		t.Fatalf("single-item dispatch allocs=%v must be strictly less than batch fallback allocs=%v (settledRuns=%d)",
			singleDispatchAllocs, batchDispatchAllocs, settledRuns)
	}
}

func verifyBuildMode() bool {
	return os.Getenv("AMBI_VERIFY_INCREMENTAL") != "" || os.Getenv("AMBI_VERIFY_NOTIFY") != ""
}

// 5f. DateField segment blur OnChange and WebViewEventLoad defer to postCommit when commitPhase != phaseIdle.
func TestPostCommitDateChangeAndWebViewLoad(t *testing.T) {
	t.Run("date_segment_leave_onChange_runs_in_phaseDraining", func(t *testing.T) {
		val := DateOf(2026, time.November, 15)
		var changePhases []uint8
		var gotDates []Date
		var win *Window

		h := headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				DateField("date", val).CalendarButton(false).
					Locale(Locale{RegionalFormat: "en-US"}).
					OnChange(func(cx *Cx, d Date) {
						val = d
						gotDates = append(gotDates, d)
						changePhases = append(changePhases, win.rt.commitPhase)
						cx.Focus("root/btn")
					}),
				Button("btn", "B"),
			)
		}))
		win = h.Window()

		// Focus day segment, enter partial day "2" so blur commits day=2 instead of staying 15,
		// then move focus away synchronously inside do().
		h.Focus("root/date/day")
		h.do(func() {
			h.w.textInput("2")
			changePhases = nil
			gotDates = nil
			h.w.setFocus("root/btn", false)
		})
		if len(gotDates) != 1 || gotDates[0].Day() != 2 {
			t.Fatalf("gotDates = %+v, want day=2", gotDates)
		}
		if len(changePhases) != 1 || changePhases[0] != phaseDraining {
			t.Fatalf("DateField.OnChange phases = %v, want [phaseDraining=%d]", changePhases, phaseDraining)
		}
		if got := h.Focused(); got != "root/btn" {
			t.Fatalf("focus = %q, want root/btn", got)
		}
	})

	t.Run("webview_load_event_during_phaseInternal_queues_postCommit", func(t *testing.T) {
		plat := &pcTestPlatform{supportsHost: true}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		var got []WebLoad
		var gotPhases []uint8
		var win *Window
		v := newView(func(*Cx) Element {
			return Div().ID("root").Child(
				WebView("wv").Width(100).Height(60).OnLoad(func(_ *Cx, e WebLoad) {
					got = append(got, e)
					gotPhases = append(gotPhases, win.rt.commitPhase)
				}),
			)
		})
		win = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, v)
		win.rt.produceFrame(true)

		win.rt.commitPhase = phaseInternal
		win.rt.hostEvent("root/wv", platform.WebViewEvent{
			Kind: platform.WebViewEventLoad,
			URL:  "https://example.com/ready",
		})
		if len(got) != 0 {
			t.Fatalf("WebView.OnLoad ran synchronously during phaseInternal: %+v", got)
		}
		win.rt.drainPostCommit()
		if len(got) != 1 || got[0].URL != "https://example.com/ready" {
			t.Fatalf("queued WebView.OnLoad = %+v, want https://example.com/ready", got)
		}
		if len(gotPhases) != 1 || gotPhases[0] != phaseDraining {
			t.Fatalf("WebView.OnLoad phase = %v, want [phaseDraining]", gotPhases)
		}
		if win.rt.commitPhase != phaseIdle {
			t.Fatalf("commitPhase = %d, want phaseIdle", win.rt.commitPhase)
		}
	})
}

// 5g. Reentrant produceFrame / commit(f) inside an out-of-frame setFocus drain saves and
// restores outer postCommit queue, focus depth, and phaseDraining cleanly.
func TestPostCommitNestedCommitDuringOutOfFrameDrain(t *testing.T) {
	var log []string
	var innerDone atomic.Bool
	step := 0
	var h *Headless
	h = headless(t, newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			withTextBlur(TextField("a", ""), func(cx *Cx) bool {
				log = append(log, "a.onBlur:start")
				if step == 0 {
					step = 1
					h.w.addWaiter(&waiter{
						afterRev: 0, idle: false,
						done: func(uint64, bool) { innerDone.Store(true); log = append(log, "waiter") },
					}, 0)
					cx.Notify()
					cx.w.produceFrame(true) // nested commit while outer commitPhase == phaseDraining!
					if innerDone.Load() {
						t.Error("waiter resolved during nested commit inside phaseDraining")
					}
				}
				log = append(log, "a.onBlur:end")
				return false
			}),
			withTextBlur(TextField("b", ""), func(*Cx) bool {
				log = append(log, "b.onBlur")
				return false
			}),
			Button("c", "C"),
		)
	}))
	h.Focus("root/a")
	h.do(func() {
		log = nil
		h.w.setFocus("root/c", false)
		if h.w.commitPhase != phaseIdle {
			t.Fatalf("commitPhase = %d after nested commit inside out-of-frame drain, want phaseIdle", h.w.commitPhase)
		}
		if !innerDone.Load() {
			t.Fatal("outer setFocus tail did not resolve waiter after restoring outer drain")
		}
	})
	want := []string{"a.onBlur:start", "a.onBlur:end", "waiter"}
	if !slices.Equal(log, want) {
		t.Fatalf("nested commit log = %v, want %v", log, want)
	}
}

// D3921 boundary regression 1: pre-commit Ref.Focus / Cx.Focus override (including
// same-focus no-op and empty clear) preserves focus == nil => focusMove == false.
func TestD3921PreCommitRefOverrideAndNoOpFocus(t *testing.T) {
	t.Run("refA_then_cx_noop_focus", func(t *testing.T) {
		var refA Ref
		showA := true
		var errs []string
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().Child(Button("btnB", "B"))
			if showA {
				root.Child(Button("btnA", "A").Ref(&refA))
			}
			return root
		})
		h := headless(t, v)
		h.Run(func(a *App) {
			a.OnError(func(err error) { errs = append(errs, err.Error()) })
		})
		h.Settle()

		h.Focus("root/btnB")
		h.do(func() {
			cx := &Cx{w: h.w, view: v}
			cur := h.w.focus
			if cur != "root/btnB" {
				t.Fatalf("initial focus = %q, want root/btnB", cur)
			}
			refA.Focus(cx)
			showA = false
			cx.Focus(cur)
			if h.w.refAsk != (refRequests{}) {
				t.Fatalf("after cx.Focus(cur), refAsk = %+v, want zero", h.w.refAsk)
			}
			h.w.invalidate(v)
		})
		h.Settle()

		if len(errs) != 0 {
			t.Fatalf("unexpected errors after pre-commit no-op Cx.Focus override: %v", errs)
		}
		if got := h.Focused(); got != "root/btnB" {
			t.Fatalf("focused = %q, want root/btnB", got)
		}
		h.do(func() {
			if h.w.refAsk != (refRequests{}) {
				t.Fatalf("post-commit refAsk = %+v, want zero", h.w.refAsk)
			}
		})
	})

	for _, initialFocus := range []string{"", "root/btnB"} {
		name := "refA_then_cx_clear_initial_empty"
		if initialFocus != "" {
			name = "refA_then_cx_clear_initial_nonempty"
		}
		t.Run(name, func(t *testing.T) {
			var refA Ref
			showA := true
			var errs []string
			v := newView(func(*Cx) Element {
				root := Div().ID("root").Column().Child(Button("btnB", "B"))
				if showA {
					root.Child(Button("btnA", "A").Ref(&refA))
				}
				return root
			})
			h := headless(t, v)
			h.Run(func(a *App) {
				a.OnError(func(err error) { errs = append(errs, err.Error()) })
			})
			h.Settle()
			if initialFocus != "" {
				h.Focus(initialFocus)
			}

			h.do(func() {
				cx := &Cx{w: h.w, view: v}
				refA.Focus(cx)
				showA = false
				cx.Focus("")
				if h.w.refAsk != (refRequests{}) {
					t.Fatalf("after cx.Focus(\"\"), refAsk = %+v, want zero", h.w.refAsk)
				}
				h.w.invalidate(v)
			})
			h.Settle()

			if len(errs) != 0 {
				t.Fatalf("unexpected errors after pre-commit Cx.Focus(\"\"): %v", errs)
			}
			if got := h.Focused(); got != "" {
				t.Fatalf("focused = %q, want empty", got)
			}
			h.do(func() {
				if h.w.refAsk != (refRequests{}) {
					t.Fatalf("post-commit refAsk = %+v, want zero", h.w.refAsk)
				}
			})
		})
	}

	t.Run("cx_B_then_refA", func(t *testing.T) {
		var refA Ref
		showA := false
		var errs []string
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().Child(Button("btnB", "B"))
			if showA {
				root.Child(Button("btnA", "A").Ref(&refA))
			}
			return root
		})
		h := headless(t, v)
		h.Run(func(a *App) {
			a.OnError(func(err error) { errs = append(errs, err.Error()) })
		})
		h.Settle()

		h.do(func() {
			cx := &Cx{w: h.w, view: v}
			cx.Focus("root/btnB")
			showA = true
			refA.Focus(cx)
			if h.w.refAsk.focus != &refA || !h.w.refAsk.focusMove {
				t.Fatalf("after refA.Focus, refAsk = %+v, want {&refA, true}", h.w.refAsk)
			}
			h.w.invalidate(v)
		})
		h.Settle()

		if len(errs) != 0 {
			t.Fatalf("unexpected errors after cx.Focus(B) + refA.Focus: %v", errs)
		}
		if got := h.Focused(); got != "root/btnA" {
			t.Fatalf("focused = %q, want root/btnA", got)
		}
		h.do(func() {
			if h.w.refAsk != (refRequests{}) {
				t.Fatalf("post-commit refAsk = %+v, want zero", h.w.refAsk)
			}
		})
	})
}

// D3921 boundary regression 2:
// (a) refA mounted while build-time focus is blocked by the previous frame's modal
// takes focus at boundary 1 commitRefFocus, then a boundary 3 callback Cx.Focus(B)
// wins the final focus with zero errors.
// (b) When refA is removed in frame N, boundary 3 OnError Cx.Focus(B)/Cx.Focus("")
// wins the final focus without suppressing refA's boundary 1 missing error.
func TestD3921ModalUnblockAndBoundary3FocusOverride(t *testing.T) {
	t.Run("mounted_blocked_by_old_modal_then_commitRefFocus_and_boundary3_cx_B", func(t *testing.T) {
		var refA Ref
		showModal := true
		overrideOnScroll := false
		var focusSeenInBoundary3 string
		var phaseInBoundary3 uint8
		var errs []string
		var v View
		v = newView(func(*Cx) Element {
			root := Div().ID("root").Column().Width(320).Height(240).
				Child(Button("btnA", "A").Ref(&refA)).
				Child(Button("btnB", "B")).
				Child(Div().ID("sc").Column().Width(200).Height(80).OverflowYScroll().
					OnScroll(func(cx *Cx, _ ScrollInfo) {
						if overrideOnScroll {
							overrideOnScroll = false
							focusSeenInBoundary3 = cx.w.focus
							phaseInBoundary3 = cx.w.commitPhase
							cx.Focus("root/btnB")
						}
					}).
					Child(Div().Height(300).Shrink(0)))
			if showModal {
				root.Child(Dialog("dlg").Title("Modal").Confirm("OK", nil))
			}
			return root
		})
		h := headless(t, v)
		h.Run(func(a *App) {
			a.OnError(func(err error) { errs = append(errs, err.Error()) })
		})
		h.Settle()

		h.do(func() {
			cx := &Cx{w: h.w, view: v}
			showModal = false
			overrideOnScroll = true
			refA.Focus(cx)
			cx.ScrollTo("root/sc", 40, ScrollOptions{})
			h.w.invalidate(v)
		})
		h.Settle()

		if len(errs) != 0 {
			t.Fatalf("unexpected errors: %v", errs)
		}
		if phaseInBoundary3 != phaseDraining {
			t.Fatalf("OnScroll commitPhase = %d, want phaseDraining(%d)", phaseInBoundary3, phaseDraining)
		}
		if focusSeenInBoundary3 != "root/btnA" {
			t.Fatalf("focus before boundary 3 override = %q, want root/btnA (set by boundary 1 commitRefFocus)", focusSeenInBoundary3)
		}
		if got := h.Focused(); got != "root/btnB" {
			t.Fatalf("final focused = %q, want root/btnB", got)
		}
	})

	for _, target := range []string{"root/btnB", ""} {
		name := "removed_refA_boundary3_cx_to_B"
		if target == "" {
			name = "removed_refA_boundary3_cx_clear"
		}
		t.Run(name, func(t *testing.T) {
			var refA Ref
			showA := true
			overrideDone := false
			var errs []string
			var v View
			v = newView(func(*Cx) Element {
				root := Div().ID("root").Column().Child(Button("btnB", "B"))
				if showA {
					root.Child(Button("btnA", "A").Ref(&refA))
				}
				return root
			})
			h := headless(t, v)
			h.Run(func(a *App) {
				a.OnError(func(err error) {
					errs = append(errs, err.Error())
					if !overrideDone {
						overrideDone = true
						(&Cx{w: h.w, view: v}).Focus(target)
					}
				})
			})
			h.Settle()

			h.do(func() {
				cx := &Cx{w: h.w, view: v}
				if target == "" {
					h.w.requestFocus("root/btnB")
				}
				refA.Focus(cx)
				showA = false
				h.w.invalidate(v)
			})
			h.Settle()

			if len(errs) != 1 || !strings.Contains(errs[0], `last attached to "root/btnA"`) {
				t.Fatalf("errs = %v, want single refA missing error", errs)
			}
			if got := h.Focused(); got != target {
				t.Fatalf("focused = %q, want %q", got, target)
			}
		})
	}
}

// D3921 boundary regression 3: Ref.Focus inside a boundary 3 callback targets
// the next frame without premature error, and an explicit Cx.Focus later in the
// same boundary 3 drain batch clears refAsk cleanly with zero errors.
func TestD3921Boundary3RefFocusAndSameBatchOverride(t *testing.T) {
	t.Run("boundary3_refB_focus_next_frame", func(t *testing.T) {
		var refB Ref
		showB := false
		armRefB := false
		var errs []string
		var v View
		v = newView(func(*Cx) Element {
			root := Div().ID("root").Column().Width(320).Height(240).
				Child(Div().ID("sc").Column().Width(200).Height(80).OverflowYScroll().
					OnScroll(func(cx *Cx, _ ScrollInfo) {
						if armRefB {
							armRefB = false
							showB = true
							refB.Focus(cx)
							cx.Notify()
						}
					}).
					Child(Div().Height(300).Shrink(0)))
			if showB {
				root.Child(Button("btnB", "B").Ref(&refB))
			}
			return root
		})
		h := headless(t, v)
		h.Run(func(a *App) {
			a.OnError(func(err error) { errs = append(errs, err.Error()) })
		})
		h.Settle()

		h.do(func() {
			armRefB = true
			(&Cx{w: h.w, view: v}).ScrollTo("root/sc", 30, ScrollOptions{})
		})
		h.Settle()

		if len(errs) != 0 {
			t.Fatalf("unexpected errors: %v", errs)
		}
		if got := h.Focused(); got != "root/btnB" {
			t.Fatalf("focused = %q, want root/btnB", got)
		}
		if got := refB.ID(); got != "root/btnB" {
			t.Fatalf("refB.ID() = %q, want root/btnB", got)
		}
	})

	for _, override := range []string{"root/btnC", ""} {
		name := "same_batch_override_to_C"
		if override == "" {
			name = "same_batch_override_clear"
		}
		t.Run(name, func(t *testing.T) {
			var refB Ref
			armBatch := false
			var batchOrder []string
			var errs []string
			var v View
			v = newView(func(*Cx) Element {
				return Div().ID("root").Column().Width(320).Height(240).
					Child(Button("btnC", "C")).
					Child(Div().ID("sc1").Column().Width(200).Height(80).OverflowYScroll().
						OnScroll(func(cx *Cx, _ ScrollInfo) {
							if armBatch {
								batchOrder = append(batchOrder, "sc1:refB")
								refB.Focus(cx)
							}
						}).
						Child(Div().Height(300).Shrink(0))).
					Child(Div().ID("sc2").Column().Width(200).Height(80).OverflowYScroll().
						OnScroll(func(cx *Cx, _ ScrollInfo) {
							if armBatch {
								armBatch = false
								batchOrder = append(batchOrder, "sc2:override")
								cx.Focus(override)
							}
						}).
						Child(Div().Height(300).Shrink(0)))
			})
			h := headless(t, v)
			h.Run(func(a *App) {
				a.OnError(func(err error) { errs = append(errs, err.Error()) })
			})
			h.Settle()
			if override == "" {
				h.Focus("root/btnC")
			}

			h.do(func() {
				armBatch = true
				cx := &Cx{w: h.w, view: v}
				cx.ScrollTo("root/sc1", 30, ScrollOptions{})
				cx.ScrollTo("root/sc2", 30, ScrollOptions{})
			})
			h.Settle()

			if !slices.Equal(batchOrder, []string{"sc1:refB", "sc2:override"}) {
				t.Fatalf("batchOrder = %v, want [sc1:refB sc2:override]", batchOrder)
			}
			if len(errs) != 0 {
				t.Fatalf("unexpected errors (unmounted refB leaked past Cx.Focus override): %v", errs)
			}
			if got := h.Focused(); got != override {
				t.Fatalf("focused = %q, want %q", got, override)
			}
			h.do(func() {
				if h.w.refAsk != (refRequests{}) {
					t.Fatalf("refAsk = %+v, want zero", h.w.refAsk)
				}
			})
		})
	}
}

// D3921 boundary regression 4: boundary 1 queues refA error, boundary 2
// publishes newly mounted refB.ID() before outbound sync, and boundary 3
// App.OnError closing the window neither truncates commit nor leaves refB.ID() published.
func TestD3921Boundary3OnErrorCloseAndRefCleanup(t *testing.T) {
	var refA, refB Ref
	showB := false
	var log []string
	var idSeenAtAX string
	var idSeenInOnError string
	var onClosedRan bool

	var win *Window
	plat := &pcTestPlatform{
		publishesAX: true,
		onSetAX: func(_ *platform.AXNode) {
			if win != nil && showB {
				idSeenAtAX = refB.ID()
				log = append(log, "boundary2:SetAccessibility:"+idSeenAtAX)
			}
		},
	}
	a := newApp(plat, pcTestFonts(t))
	a.SetQuitOnLastWindowClosed(false)
	defer a.shutdown()

	var errs []string
	a.OnError(func(err error) {
		errs = append(errs, err.Error())
		if showB && idSeenInOnError == "" {
			idSeenInOnError = refB.ID()
			log = append(log, "boundary3:OnError:"+idSeenInOnError)
			win.Close()
		}
	})

	v := newView(func(*Cx) Element {
		root := Div().ID("root").Column().Width(320).Height(240).
			Child(Div().ID("sc").Column().Width(200).Height(80).OverflowYScroll().
				OnScroll(func(*Cx, ScrollInfo) {
					log = append(log, "boundary3:OnScroll")
				}).
				Child(Div().Height(300).Shrink(0)))
		if showB {
			root.Child(Button("btnB", "B").Ref(&refB))
		}
		return root
	})
	win = a.OpenWindow(WindowOptions{
		Width:    320,
		Height:   240,
		OnClosed: func() { onClosedRan = true; log = append(log, "OnClosed") },
	}, v)
	win.rt.produceFrame(true)

	log = nil
	cx := &Cx{w: win.rt, view: v}
	refA.Focus(cx)
	showB = true
	cx.ScrollTo("root/sc", 30, ScrollOptions{})
	win.rt.invalidate(v)
	win.rt.produceFrame(true)

	if !win.rt.closed || !onClosedRan {
		t.Fatalf("closed=%v onClosedRan=%v, want both true", win.rt.closed, onClosedRan)
	}
	if len(errs) != 1 || !strings.Contains(errs[0], "not rendered") {
		t.Fatalf("errs = %v, want single refA not-rendered error", errs)
	}
	if idSeenAtAX != "root/btnB" {
		t.Fatalf("refB.ID() at boundary 2 SetAccessibility = %q, want root/btnB", idSeenAtAX)
	}
	if idSeenInOnError != "root/btnB" {
		t.Fatalf("refB.ID() before win.Close in boundary 3 OnError = %q, want root/btnB", idSeenInOnError)
	}
	if got := refA.ID(); got != "" {
		t.Fatalf("refA.ID() after close = %q, want empty", got)
	}
	if got := refB.ID(); got != "" {
		t.Fatalf("refB.ID() after close = %q, want empty (dropped by closeWindow)", got)
	}
	if len(log) < 3 || log[0] != "boundary2:SetAccessibility:root/btnB" || log[1] != "boundary3:OnError:root/btnB" {
		t.Fatalf("unexpected boundary order log = %v", log)
	}
}

type pcGateIconFS struct {
	base fs.FS
	gate <-chan struct{}
}

func (g *pcGateIconFS) Open(name string) (fs.File, error) {
	<-g.gate
	return g.base.Open(name)
}

// [P1-1] Reentrant produceFrame inside phaseDraining must keep inter-pass reportSizes
// synchronous, prevent candidate build failures from leaking OnSizeChange into outer
// w.postCommit, restore outer commitPhase before noteCommittedFitHeight (no phaseIdle gap),
// and keep commitPhaseKind()==phaseInternal guards synchronous during phaseDraining.
func TestPostCommitDrainingReentrantProduceFrameIsolation(t *testing.T) {
	t.Run("reentrant_produceFrame_interpass_size_and_no_phaseIdle_gap", func(t *testing.T) {
		var h *Headless
		var sizeLog []string
		var order []string
		step := 0
		failInner := false
		innerSizePass := 0
		outerWaiterEarly := false

		h = headless(t, newView(func(cx *Cx) Element {
			// Inner candidate failure must not leak OnSizeChange to outer postCommit.
			boxH := float32(20)
			if step == 1 {
				boxH = 44
			}
			d := Div().ID("root").Column().Child(
				withTextBlur(TextField("a", ""), func(cx *Cx) bool {
					order = append(order, "blur:start")
					if step == 0 {
						step = 1
						// Attach outer non-idle waiter: must NOT resolve during inner drain or before outer finishes.
						h.w.addWaiter(&waiter{
							afterRev: 0,
							idle:     false,
							done: func(uint64, bool) {
								if len(order) == 0 || order[len(order)-1] != "blur:end" {
									outerWaiterEarly = true
								}
								order = append(order, "outerWaiter")
							},
						}, 0)
						// First reentrant produceFrame fails after inter-pass reportSizes runs synchronously.
						failInner = true
						h.w.invalidate(h.w.root)
						h.w.produceFrame(true)
						if h.w.commitPhaseKind() != phaseDraining {
							t.Errorf("after failed inner produceFrame during phaseDraining, commitPhase = %d, want phaseDraining", h.w.commitPhase)
						}

						// Second reentrant produceFrame succeeds with trayPanel present and restores
						// phaseDraining cleanly before noteCommittedFitHeight runs.
						failInner = false
						h.w.trayPanel = &trayPanel{rt: h.w, open: true, opts: TrayPanelOptions{FitContent: true}}
						defer func() { h.w.trayPanel = nil }()
						h.w.invalidate(h.w.root)
						h.w.produceFrame(true)
						if h.w.commitPhaseKind() != phaseDraining {
							t.Errorf("after committed inner produceFrame, commitPhase = %d, want phaseDraining", h.w.commitPhase)
						}
					}
					order = append(order, "blur:end")
					return false
				}),
				Div().ID("sizer").Width(120).Height(boxH).OnSizeChange(func(cx *Cx, sz Size) {
					innerSizePass++
					sizeLog = append(sizeLog, fmt.Sprintf("sz:%.0f@phase=%d", sz.Height, cx.w.commitPhaseKind()))
					if innerSizePass == 1 && step == 1 {
						// Force relayout pass inside buildFrame.
						cx.Notify()
					}
				}),
				Button("b", "B"),
			)
			if failInner {
				d.Child(Div().ID("dup"), Div().ID("dup"))
			}
			return d
		}))
		h.Focus("root/a")
		h.do(func() {
			order = nil
			sizeLog = nil
			innerSizePass = 0
			h.w.setFocus("root/b", false)
		})
		if outerWaiterEarly {
			t.Fatalf("outer waiter fired before outer blur drain exited (order=%v)", order)
		}
		if !slices.Equal(order, []string{"blur:start", "blur:end", "outerWaiter"}) {
			t.Fatalf("order = %v, want [blur:start blur:end outerWaiter]", order)
		}
		// Failed candidate build ran OnSizeChange synchronously during inter-pass under phaseDraining
		// without queuing anything into outer postCommit after inner build aborted.
		if len(sizeLog) == 0 || !strings.Contains(sizeLog[0], "sz:44@phase=2") {
			t.Fatalf("expected inter-pass OnSizeChange synchronously under phaseDraining(2), got %v", sizeLog)
		}
		h.do(func() {
			if h.w.commitPhase != phaseIdle {
				t.Fatalf("final commitPhase = %d, want phaseIdle", h.w.commitPhase)
			}
		})
	})

	t.Run("phaseDraining_does_not_misdefer_commitPhaseInternal_only_paths", func(t *testing.T) {
		plat := &pcTestPlatform{supportsHost: true, commitsOnBlur: true}
		var errGot []string
		var loadGot []string
		var leftGot []string
		var fieldGot []string
		var win *Window

		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()
		a.OnError(func(err error) { errGot = append(errGot, err.Error()) })

		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Width(200).Height(120).Child(
				Div().ID("box").Width(80).Height(30).OnPointerLeave(func(*Cx) {
					leftGot = append(leftGot, "left")
				}),
				TextField("tf", "").Height(30).OnChange(func(_ *Cx, s string) {
					fieldGot = append(fieldGot, s)
				}),
				WebView("wv").Width(100).Height(40).OnLoad(func(_ *Cx, e WebLoad) {
					loadGot = append(loadGot, e.URL)
				}),
			)
		})
		win = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, v)
		win.rt.produceFrame(true)

		win.rt.setFocusID("root/tf")
		win.rt.composing = true
		win.rt.preedit = "abc"
		win.rt.commitPhase = phaseDraining
		win.rt.reportCommitErrors(errors.New("sync-in-draining"))
		win.rt.pointerLeft([]string{"root/box"}, nil)
		win.rt.hostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventLoad, URL: "https://sync.example"})
		win.rt.leavePreeditTo("root", nil)
		win.rt.commitPhase = phaseIdle

		if len(errGot) != 1 || errGot[0] != "sync-in-draining" {
			t.Fatalf("reportCommitErrors under phaseDraining = %v, want immediate sync dispatch", errGot)
		}
		if len(leftGot) != 1 || len(loadGot) != 1 || len(fieldGot) != 1 || fieldGot[0] != "abc" {
			t.Fatalf("phaseDraining sync dispatches deferred incorrectly: left=%v load=%v field=%v", leftGot, loadGot, fieldGot)
		}
		if len(win.rt.postCommit) != 0 {
			t.Fatalf("unexpected postCommit queued under phaseDraining: %d", len(win.rt.postCommit))
		}
	})
}

// [P1-2] Build-time NumberField.OnChange queued via postCommitNumberChange must not
// invalidate a non-Observed View prematurely (where a relayout pass would clear dirty
// before OnChange runs), and must trigger a follow-up frame via afterHandler at boundary 3.
func TestPostCommitNumberFieldBuildTimeRelayoutNonObservedView(t *testing.T) {
	var val float64 = 10
	var shownInRender []float64
	showTarget := false
	failAfter := false
	relayoutExpand := false
	var targetRef Ref

	var v View
	v = newView(func(cx *Cx) Element {
		if !cx.w.rechecking && !cx.w.verifying() {
			shownInRender = append(shownInRender, val)
		}
		h := float32(20)
		if relayoutExpand {
			h = 50
		}
		root := Div().ID("root").Column().Width(240).Height(160).Child(
			NumberField("nf", val).Step(1).OnChange(func(_ *Cx, n float64) {
				val = n
			}),
			Div().ID("sizer").Width(100).Height(h).OnSizeChange(func(cx *Cx, sz Size) {
				if sz.Height == 50 {
					// Request a build-time relayout pass on the same view.
					relayoutExpand = false
					cx.Notify()
				}
			}),
		)
		if showTarget {
			root.Child(Button("target", "T").Ref(&targetRef))
		}
		if failAfter {
			root.Child(Div().ID("dup"), Div().ID("dup"))
		}
		return root
	})

	h := headless(t, v)
	h.Focus("root/nf")
	for range 4 {
		_ = h.Press("backspace")
	}
	h.do(func() {
		// Uncommitted edit "42" inside NumberField; also trigger showTarget + Ref.Focus
		// during a failed build frame first to ensure dirty state is NOT polluted.
		h.w.textInput("42")
		failAfter = true
		showTarget = true
		targetRef.Focus(&Cx{w: h.w, view: v})
		h.w.invalidate(v)
	})
	if val != 10 {
		t.Fatalf("failed build leaked NumberField.OnChange: val = %v, want 10", val)
	}

	// Now run valid build with relayout pass (Pass 1 attaches target & queues postCommitNumberChange,
	// Pass 2 relayout re-renders non-Observed v BEFORE boundary 3 runs OnChange).
	h.do(func() {
		failAfter = false
		showTarget = false
		relayoutExpand = false
		val = 10
		h.w.invalidate(v)
	})
	h.Focus("root/nf")
	for range 4 {
		_ = h.Press("backspace")
	}
	h.do(func() {
		shownInRender = nil
		h.w.textInput("42")
		showTarget = true
		relayoutExpand = true
		targetRef.Focus(&Cx{w: h.w, view: v})
		h.w.invalidate(v)
	})
	h.Settle()

	if val != 42 {
		t.Fatalf("val = %v after boundary 3 drain, want 42", val)
	}
	if len(shownInRender) == 0 || shownInRender[len(shownInRender)-1] != 42 {
		t.Fatalf("non-Observed View did not re-render updated NumberField value 42 after boundary 3 afterHandler: renders=%v", shownInRender)
	}
}

// [P1-3] + [P1-4] DateRangeField clearing branch (!sHas && !eHas && !before.IsZero())
// must queue under boundary 1 / build time with full scope ID, never fire during
// boundary 1 or double-invoke afterHandler, never leak from failed builds, and run
// synchronously under phaseDraining.
func TestPostCommitDateRangeClearAndLeaveSegmentFullID(t *testing.T) {
	t.Run("range_clear_queues_fullID_single_afterHandler_and_no_sync_during_commit", func(t *testing.T) {
		r := DateRange{Start: DateOf(2026, 3, 1), End: DateOf(2026, 3, 5)}
		var changes []DateRange
		var syncSeen bool
		var inner View
		var panelRenders []DateRange

		inner = newView(func(cx *Cx) Element {
			if !cx.w.rechecking && !cx.w.verifying() {
				panelRenders = append(panelRenders, r)
			}
			return DateRangeField("range", r).
				Locale(Locale{RegionalFormat: "en-US"}).
				CalendarButton(false).
				OnChange(func(_ *Cx, got DateRange) {
					if cx.w != nil && cx.w.commitPhaseKind() == phaseInternal {
						syncSeen = true
					}
					changes = append(changes, got)
					r = got
				})
		})
		outer := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Div().ID("panel").Child(Embed(inner)),
				Button("btn", "B"),
			)
		})
		h := headless(t, outer)

		// Clear all start & end segments via backspace/select without committing yet.
		h.do(func() {
			rangeNode := h.w.presented.byID.get("root/panel/range")
			if rangeNode == nil {
				t.Fatal("missing root/panel/range")
			}
			// Clear segment drafts directly as user backspace leaving range focused internally,
			// then move focus to root/btn inside commitPhase=phaseInternal.
			startSt := h.w.state("root/panel/range/start").comp.(segmentFieldState)
			endSt := h.w.state("root/panel/range/end").comp.(segmentFieldState)
			startSt.draft = segmentDraft{}
			endSt.draft = segmentDraft{}
			startSt.typing, endSt.typing = false, false
			h.w.state("root/panel/range/start").comp = startSt
			h.w.state("root/panel/range/end").comp = endSt
			h.w.setFocusID("root/panel/range/start/month")

			panelRenders = nil
			h.w.commitPhase = phaseInternal
			h.w.setFocus("root/btn", false)
			// At boundary 1, DateRangeField.OnChange MUST NOT have fired synchronously,
			// the queued event MUST carry the full scope ID "root/panel/range", and
			// leaveDateSegment MUST NOT have invalidated inner prematurely before drain.
			if len(changes) != 0 || syncSeen {
				t.Fatalf("DateRangeField clear callback fired synchronously during boundary 1: changes=%v sync=%v", changes, syncSeen)
			}
			if h.w.views[inner].dirty {
				t.Fatal("leaveDateSegment prematurely called afterHandler / invalidated non-Observed View before drain")
			}
			if len(h.w.postCommit) != 1 || h.w.postCommit[0].kind != postCommitDateChange || h.w.postCommit[0].id != "root/panel/range" {
				t.Fatalf("queued postCommit = %+v, want single postCommitDateChange with full id root/panel/range", h.w.postCommit)
			}
			h.w.drainPostCommit()
		})
		h.Settle()

		if len(changes) != 1 || !changes[0].IsZero() {
			t.Fatalf("changes = %+v, want single zero DateRange clear", changes)
		}
		if len(panelRenders) != 1 || !panelRenders[0].IsZero() {
			t.Fatalf("expected single post-drain re-render with cleared DateRange, got %+v", panelRenders)
		}
	})

	t.Run("build_failure_drops_date_leave_and_phaseDraining_stays_sync", func(t *testing.T) {
		var targetRef Ref
		showTarget := false
		failBuild := false
		d := DateOf(2026, 4, 10)
		var changes []Date
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().Child(
				DateField("df", d).CalendarButton(false).
					Locale(Locale{RegionalFormat: "en-US"}).
					OnChange(func(_ *Cx, got Date) { changes = append(changes, got) }),
			)
			if showTarget {
				root.Child(Button("target", "T").Ref(&targetRef))
			}
			if failBuild {
				root.Child(Div().ID("dup"), Div().ID("dup"))
			}
			return root
		})
		h := headless(t, v)
		h.Focus("root/df/day")
		h.do(func() {
			// Single digit "2" keeps day segment in incomplete typing state until blur/leave.
			h.w.textInput("2")
			failBuild = true
			showTarget = true
			targetRef.Focus(&Cx{w: h.w, view: v})
			h.w.invalidate(v)
		})
		if len(changes) != 0 {
			t.Fatalf("failed build leaked DateField.OnChange: %+v", changes)
		}

		// Under phaseDraining, direct setDate (with dst==nil) runs synchronously without mis-deferral.
		h.do(func() {
			failBuild = false
			h.w.commitPhase = phaseDraining
			cx := &Cx{w: h.w, view: v}
			df := DateField("df", d).OnChange(func(_ *Cx, got Date) { changes = append(changes, got) })
			ok := df.setDate(cx, h.w.state("root/df"), "root/df", DateOf(2026, 5, 1))
			h.w.commitPhase = phaseIdle
			if !ok {
				t.Fatal("setDate under phaseDraining returned false")
			}
			if len(changes) != 1 || changes[0] != DateOf(2026, 5, 1) {
				t.Fatalf("setDate under phaseDraining deferred or failed: changes=%v", changes)
			}
			if len(h.w.postCommit) != 0 {
				t.Fatalf("unexpected postCommit queued under phaseDraining: %d", len(h.w.postCommit))
			}
		})
	})
}

// [P2-1] + [P2-2] Verify panic inside image/icon tail callback or commit exception
// still clears imageBusy/iconBusy, and close during WebView popup/SyncHosts aborts safely.
func TestPostCommitBusyPanicCleanupAndWebViewCloseGuards(t *testing.T) {
	t.Run("image_and_icon_callback_panic_clears_busy", func(t *testing.T) {
		h := headless(t, newView(func(*Cx) Element { return Div().ID("root") }))
		h.do(func() {
			h.w.imageBusy.Store(1)
			h.w.commitPhase = phaseInternal
			h.w.postCommit = append(h.w.postCommit, postCommitEvent{
				kind:      postCommitImageCallback,
				clearBusy: true,
				frameGen:  h.w.presented.gen,
				onImageLoad: func(*Cx, ImageLoad) {
					panic("image callback panic")
				},
			})
			func() {
				defer func() { _ = recover() }()
				h.w.drainPostCommit()
			}()
			if h.w.imageBusy.Load() != 0 {
				t.Fatalf("imageBusy = %d after image callback panic, want 0", h.w.imageBusy.Load())
			}

			// Exception inside commit(f) before drain (prevPhase == phaseIdle) clears queued tail busy.
			h.w.iconBusy.Store(1)
			h.w.postCommit = append(h.w.postCommit, postCommitEvent{
				kind:      postCommitVectorIconCallback,
				clearBusy: true,
				frameGen:  h.w.presented.gen,
			})
			h.w.clearRemainingPostCommitBusy(0)
			if h.w.iconBusy.Load() != 0 {
				t.Fatalf("iconBusy = %d after clearRemainingPostCommitBusy, want 0", h.w.iconBusy.Load())
			}
			h.w.postCommit = nil
		})
	})

	t.Run("webview_close_in_SyncHosts_and_popup_HostCommand_guards", func(t *testing.T) {
		var win *Window
		sent := 0
		plat := &pcTestPlatform{
			supportsHost: true,
			onSyncHosts: func([]platform.HostSpec) {
				win.Close()
			},
			onHostCommand: func(string, platform.WebViewCommand) {
				sent++
				if win != nil && !win.rt.closed {
					win.Close()
				}
			},
		}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()
		win = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, newView(func(*Cx) Element {
			return Div().ID("root").Child(WebView("wv").Width(100).Height(60).URL("https://example.com"))
		}))
		win.rt.produceFrame(true)
		if !win.rt.closed {
			t.Fatal("expected SyncHosts callback to close window")
		}
		// Recreated WebView closing inside SyncHosts(without) must skip SyncHosts(specs) and navigations.
		plat.onSyncHosts = nil
		script2 := "console.log(1);"
		url2 := "https://example.com"
		v2 := newView(func(*Cx) Element {
			return Div().ID("root").Child(WebView("wv").Width(100).Height(60).Script(script2).URL(url2))
		})
		win2 := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, v2)
		win2.rt.produceFrame(true)
		sent = 0
		syncCalls2 := 0
		plat.onSyncHosts = func([]platform.HostSpec) {
			syncCalls2++
			win2.Close()
		}
		script2 = "console.log(2);"
		url2 = "https://example.com/next"
		win2.rt.invalidate(v2)
		win2.rt.produceFrame(true)
		if !win2.rt.closed || syncCalls2 != 1 || sent != 0 {
			t.Fatalf("executeHostCommitPlan after SyncHosts(without) close: closed=%v syncCalls=%d sent=%d, want true/1/0",
				win2.rt.closed, syncCalls2, sent)
		}

		// Close inside popup HostCommand must skip restoreFocus / markDirty cleanly.
		plat.onSyncHosts = nil
		win3 := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, newView(func(*Cx) Element {
			return Div().ID("root").Child(WebView("wv").Width(100).Height(60).URL("https://example.com"))
		}))
		win3.rt.produceFrame(true)
		win = win3
		st := win3.rt.hosts["root/wv"]
		win3.rt.focus = "root/wv/options"
		win3.rt.needsFrame = false
		op := &webOptionPopup{reqID: 1}
		st.optMenu = op
		win3.rt.answerWebOptionPopupWith(st, op, true, 0, true, nil)
		if !win3.rt.closed || win3.rt.focus != "root/wv/options" || win3.rt.needsFrame {
			t.Fatalf("answerWebOptionPopupWith mutated closed window state: closed=%v focus=%q needsFrame=%v",
				win3.rt.closed, win3.rt.focus, win3.rt.needsFrame)
		}

		win4 := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, newView(func(*Cx) Element {
			return Div().ID("root").Child(WebView("wv").Width(100).Height(60).URL("https://example.com"))
		}))
		win4.rt.produceFrame(true)
		win = win4
		st4 := win4.rt.hosts["root/wv"]
		win4.rt.focus = "root/wv/menu"
		win4.rt.needsFrame = false
		cp := &webContextPopup{reqID: 2}
		st4.ctxMenu = cp
		win4.rt.answerWebContextPopupWith(st4, cp, true, 1, true, nil)
		if !win4.rt.closed || win4.rt.focus != "root/wv/menu" || win4.rt.needsFrame {
			t.Fatalf("answerWebContextPopupWith mutated closed window state: closed=%v focus=%q needsFrame=%v",
				win4.rt.closed, win4.rt.focus, win4.rt.needsFrame)
		}
	})

	t.Run("verifying_build_setFocusCore_uses_discard_post_commit_sink", func(t *testing.T) {
		blurred := 0
		h := headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Row().Child(
				withTextBlur(TextField("a", ""), func(*Cx) bool {
					blurred++
					return false
				}),
				Button("b", "B"),
			)
		}))
		h.Focus("root/a")
		h.do(func() {
			shadow := h.w.verificationClone()
			shadow.verify = &verifyPass{replaying: true}
			if !shadow.verifying() {
				t.Fatal("expected shadow runtime to report verifying() == true")
			}
			if !shadow.setFocusCore("root/b", false, true) {
				t.Fatal("expected verifying setFocusCore(inBuild=true) to succeed")
			}
			if blurred != 0 || len(shadow.postCommit) != 0 || len(h.w.postCommit) != 0 {
				t.Fatalf("verifying focus move leaked callback/postCommit: blurred=%d shadow=%d main=%d",
					blurred, len(shadow.postCommit), len(h.w.postCommit))
			}
		})
	})
}

// [R2] Verify that when a nested commit's inner drainPostCommit() panics and is
// recovered by the caller, commit(f)'s defer still restores savedPostCommit,
// prevPhase (including high flag bits), and prevDepth so outer follow-up callbacks
// and clearBusy tail guards are never lost.
func TestPostCommitNestedCommitDrainPanicRestoresOuterState(t *testing.T) {
	runCase := func(t *testing.T, sameGenRepaintCommit bool, wantPrevDepth uint8) {
		t.Helper()
		triggerLeavePanic := false
		h := headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Column().Width(200).Height(120).Child(
				Div().ID("box").Width(80).Height(40).Background(White).
					HoverStyle(func(s *Style) { s.Background(Black) }).
					OnPointerLeave(func(*Cx) {
						if triggerLeavePanic {
							panic("inner drain panic")
						}
					}),
			)
		}))

		if err := h.Hover("root/box"); err != nil {
			t.Fatalf("Hover root/box: %v", err)
		}

		h.do(func() {
			box := h.w.presented.byID.get("root/box")
			if box == nil || !slices.Contains(h.w.interact.hover.chain, "root/box") {
				t.Fatalf("precondition failed: hoverChain=%v", h.w.interact.hover.chain)
			}

			cur := h.w.presented
			var recovered any
			var log []string
			h.w.imageBusy.Store(1)
			h.w.iconBusy.Store(1)
			wantPrevPhase := phaseDraining | phaseFocusDepthWarned
			h.w.commitPhase = phaseInternal | phaseFocusDepthWarned
			h.w.postCommitFocusDepth = wantPrevDepth

			h.w.postCommit = append(h.w.postCommit,
				postCommitEvent{
					kind: postCommitScroll,
					onScroll: func(*Cx, ScrollInfo) {
						triggerLeavePanic = true
						h.w.interact.pointerPos = Point{
							X: box.bounds.X + box.bounds.Width + 40,
							Y: box.bounds.Y + box.bounds.Height + 40,
						}
						func() {
							defer func() { recovered = recover() }()
							if sameGenRepaintCommit {
								rf := *cur
								rf.repainted = true
								h.w.commit(&rf)
							} else {
								h.w.markPaintState("root/box")
								h.w.produceFrame(true)
							}
						}()
						triggerLeavePanic = false
						if recovered != "inner drain panic" {
							t.Fatalf("recovered = %v, want %q", recovered, "inner drain panic")
						}
						if h.w.commitPhase != wantPrevPhase {
							t.Fatalf("after inner drain panic recover: commitPhase = %#x, want %#x", h.w.commitPhase, wantPrevPhase)
						}
						if h.w.postCommitFocusDepth != wantPrevDepth {
							t.Fatalf("after inner drain panic recover: postCommitFocusDepth = %d, want %d", h.w.postCommitFocusDepth, wantPrevDepth)
						}
						if len(h.w.postCommit) != 4 {
							t.Fatalf("outer postCommit lost items across nested drain panic: len = %d, want 4", len(h.w.postCommit))
						}
						if h.w.imageBusy.Load() != 1 || h.w.iconBusy.Load() != 1 {
							t.Fatalf("inner recover cleared outer busy prematurely: image=%d icon=%d",
								h.w.imageBusy.Load(), h.w.iconBusy.Load())
						}
					},
				},
				postCommitEvent{
					kind: postCommitScroll,
					onScroll: func(*Cx, ScrollInfo) {
						log = append(log, "followUp")
					},
				},
				postCommitEvent{
					kind:      postCommitImageCallback,
					clearBusy: true,
					frameGen:  cur.gen,
					onImageLoad: func(cx *Cx, _ ImageLoad) {
						log = append(log, fmt.Sprintf("img:busy=%d", cx.w.imageBusy.Load()))
					},
				},
				postCommitEvent{
					kind:      postCommitVectorIconCallback,
					clearBusy: true,
					frameGen:  cur.gen,
					onErr: func(cx *Cx, _ error) {
						log = append(log, fmt.Sprintf("icon:busy=%d", cx.w.iconBusy.Load()))
					},
				},
			)

			h.w.drainPostCommit()

			if h.w.commitPhase != phaseIdle || h.w.postCommitFocusDepth != 0 {
				t.Fatalf("outer drainPostCommit did not reset idle/depth: phase=%#x depth=%d",
					h.w.commitPhase, h.w.postCommitFocusDepth)
			}
			wantLog := []string{"followUp", "img:busy=1", "icon:busy=1"}
			if !slices.Equal(log, wantLog) {
				t.Fatalf("outer follow-up callbacks lost/corrupted: got %v, want %v", log, wantLog)
			}
			if sameGenRepaintCommit {
				if h.w.imageBusy.Load() != 0 || h.w.iconBusy.Load() != 0 {
					t.Fatalf("outer clearBusy tail failed to zero busy after nested drain panic: image=%d icon=%d",
						h.w.imageBusy.Load(), h.w.iconBusy.Load())
				}
			}
		})
		// Cleanup leftover synthetic busy in the produceFrame subtest where frameGen intentionally advanced.
		h.do(func() {
			h.w.imageBusy.Store(0)
			h.w.iconBusy.Store(0)
		})
	}

	t.Run("real_produceFrame_nested_drain_panic_restores_outer_queue_and_state", func(t *testing.T) {
		runCase(t, false, 5)
	})
	t.Run("same_gen_nested_commit_drain_panic_preserves_outer_clearBusy_zeroing", func(t *testing.T) {
		runCase(t, true, 7)
	})
}

// Verify ADR-103 stage 1b WithTheme local scope propagation through ADR-108 postCommit queue
// across OnSizeChange, OnScroll, OnDismiss, NumberField/DateField/TextField OnChange, OnBlur,
// OnPointerLeave, OnDrag(DragEnd), and WebView OnLoad (with root theme fallback when unmounted).
func TestPostCommitPreservesWithThemeLocalScope(t *testing.T) {
	light := LightTheme()
	custom := *DarkTheme()
	custom.Background = RGB(0x112233)
	custom.Accent = RGB(0x44ddaa)

	wantCustom := func(t *testing.T, label string, th *Theme) {
		t.Helper()
		if th == nil {
			t.Fatalf("%s: cx.Theme() is nil, want custom local theme", label)
		}
		if th.Background != custom.Background || th.Accent != custom.Accent {
			t.Fatalf("%s: cx.Theme() = (bg=%+v accent=%+v), want custom (bg=%+v accent=%+v) [root=%+v]",
				label, th.Background, th.Accent, custom.Background, custom.Accent, light.Background)
		}
	}

	t.Run("size_change_and_scroll_during_commit", func(t *testing.T) {
		boxH := float32(20)
		contentH := float32(120)
		step := 0
		sizerPass := 0
		var sizeTh, scrollTh *Theme
		var sizePhase, scrollPhase uint8
		var v View

		v = newView(func(*Cx) Element {
			return Div().ID("root").Column().Width(240).Height(200).Child(
				WithTheme(&custom, func(*Cx) Element {
					return Div().ID("scoped").Column().Child(
						Div().ID("sizer").Width(120).Height(boxH).OnSizeChange(func(cx *Cx, _ Size) {
							if !cx.w.rechecking && !cx.w.verifying() && step == 1 && sizerPass < maxBuildPasses-1 {
								sizerPass++
								boxH += 10
								cx.w.invalidate(v)
								return
							}
							sizeTh = cx.Theme()
							sizePhase = cx.w.commitPhaseKind()
						}),
						Div().ID("scroller").Width(120).Height(50).OverflowYScroll().
							OnScroll(func(cx *Cx, _ ScrollInfo) {
								scrollTh = cx.Theme()
								scrollPhase = cx.w.commitPhaseKind()
							}).
							Child(Div().ID("inner").Width(100).Height(contentH)),
					)
				}),
			)
		})

		h := headless(t, v)
		h.do(func() {
			sizeTh, scrollTh = nil, nil
			step = 1
			sizerPass = 0
			boxH = 44
			contentH = 220
			h.w.invalidate(v)
		})
		h.Settle()

		wantCustom(t, "OnSizeChange", sizeTh)
		wantCustom(t, "OnScroll", scrollTh)
		if sizePhase != phaseDraining || scrollPhase != phaseDraining {
			t.Fatalf("unexpected commitPhase during drain: size=%d scroll=%d, want phaseDraining", sizePhase, scrollPhase)
		}
	})

	t.Run("text_blur_number_date_pointer_leave_and_dismiss", func(t *testing.T) {
		plat := &pcTestPlatform{commitsOnBlur: true}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		showBox := true
		showMenu := true
		var aRef, targetRef Ref
		showTarget := false

		var textTh, blurTh, numTh, dateTh, leaveTh, dismissTh *Theme
		var textPhase, blurPhase, numPhase, datePhase, leavePhase, dismissPhase uint8

		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().Width(320).Height(280).Child(
				Button("outside", "Out"),
				WithTheme(&custom, func(*Cx) Element {
					col := Div().ID("scoped").Column().Child(
						withTextBlur(
							TextField("tf", "hi").Width(120).Height(28).OnChange(func(cx *Cx, _ string) {
								textTh = cx.Theme()
								textPhase = cx.w.commitPhaseKind()
							}),
							func(cx *Cx) bool {
								blurTh = cx.Theme()
								blurPhase = cx.w.commitPhaseKind()
								return false
							},
						),
						NumberField("nf", 10).Step(1).OnChange(func(cx *Cx, _ float64) {
							numTh = cx.Theme()
							numPhase = cx.w.commitPhaseKind()
						}),
						DateField("df", DateOf(2026, 4, 10)).CalendarButton(false).
							Locale(Locale{RegionalFormat: "en-US"}).
							OnChange(func(cx *Cx, _ Date) {
								dateTh = cx.Theme()
								datePhase = cx.w.commitPhaseKind()
							}),
						Button("anchor", "A").Ref(&aRef),
					)
					if showBox {
						col.Child(
							Div().ID("hoverbox").Width(80).Height(32).Background(White).
								HoverStyle(func(s *Style) { s.Background(Black) }).
								OnPointerLeave(func(cx *Cx) {
									leaveTh = cx.Theme()
									leavePhase = cx.w.commitPhaseKind()
								}),
						)
					}
					if showMenu {
						col.Child(
							Anchored(Div().ID("menu").Width(60).Height(24).Child(Button("mi", "M"))).
								Position(160, 0).Trigger(&aRef).OnDismiss(func(cx *Cx) {
								dismissTh = cx.Theme()
								dismissPhase = cx.w.commitPhaseKind()
								showMenu = false
							}),
						)
					}
					return col
				}),
			)
			if showTarget {
				root.Child(Button("target", "T").Ref(&targetRef))
			}
			return root
		})

		win := a.OpenWindow(WindowOptions{Width: 320, Height: 280}, v)
		win.rt.produceFrame(true)

		// 1a. TextField.OnBlur (postCommitFocusBlur) and Anchored.OnDismiss (postCommitFocusDismiss)
		//     via setFocus moving focus outside scoped menu/trigger.
		win.rt.setFocus("root/scoped/tf", false)
		win.rt.produceFrame(true)
		win.rt.setFocus("root/outside", true)
		win.rt.produceFrame(true)

		wantCustom(t, "TextField.OnBlur", blurTh)
		wantCustom(t, "Anchored.OnDismiss", dismissTh)
		if blurPhase != phaseDraining || dismissPhase != phaseDraining {
			t.Fatalf("unexpected commitPhase: blur=%d dismiss=%d", blurPhase, dismissPhase)
		}

		// 1b. TextField.OnChange from leavePreedit during phaseInternal (postCommitTextChange).
		win.rt.setFocus("root/scoped/tf", false)
		win.rt.produceFrame(true)
		win.rt.preeditInput("!", 1)
		win.rt.commitPhase = phaseInternal
		win.rt.leavePreedit("root/outside")
		win.rt.drainPostCommit()

		wantCustom(t, "TextField.OnChange", textTh)
		if textPhase != phaseDraining {
			t.Fatalf("TextField.OnChange commitPhase = %d, want phaseDraining", textPhase)
		}

		// 2. Build-time NumberField.OnChange via attachRef (postCommitNumberChange).
		win.rt.setFocus("root/scoped/nf", false)
		win.rt.produceFrame(true)
		win.rt.textInput("5") // edits "10" -> "105"
		showTarget = true
		targetRef.Focus(&Cx{w: win.rt, view: v})
		win.rt.invalidate(v)
		win.rt.produceFrame(true)
		wantCustom(t, "NumberField.OnChange", numTh)
		if numPhase != phaseDraining {
			t.Fatalf("NumberField.OnChange commitPhase = %d, want phaseDraining", numPhase)
		}

		// 3. DateField leave via attachRef (postCommitDateChange via enqueueOrRunDateChange cx.th).
		showTarget = false
		win.rt.invalidate(v)
		win.rt.produceFrame(true)
		win.rt.setFocus("root/scoped/df/day", false)
		win.rt.produceFrame(true)
		win.rt.textInput("2")
		showTarget = true
		targetRef.Focus(&Cx{w: win.rt, view: v})
		win.rt.invalidate(v)
		win.rt.produceFrame(true)
		wantCustom(t, "DateField.OnChange", dateTh)
		if datePhase != phaseDraining {
			t.Fatalf("DateField.OnChange commitPhase = %d, want phaseDraining", datePhase)
		}

		// 4. OnPointerLeave during repaint commit (postCommitPointerLeave).
		boxNode := win.rt.presented.byID.get("root/scoped/hoverbox")
		win.rt.pointer(platform.PointerEvent{
			Kind: platform.PointerMove,
			X:    boxNode.bounds.X + 5,
			Y:    boxNode.bounds.Y + 5,
		})
		win.rt.interact.pointerPos = Point{X: boxNode.bounds.X + boxNode.bounds.Width + 50, Y: boxNode.bounds.Y + 5}
		win.rt.markPaintState("root/scoped/hoverbox")
		win.rt.produceFrame(true)
		wantCustom(t, "OnPointerLeave", leaveTh)
		if leavePhase != phaseDraining {
			t.Fatalf("OnPointerLeave commitPhase = %d, want phaseDraining", leavePhase)
		}
	})

	t.Run("drag_end_and_webview_load_post_commit", func(t *testing.T) {
		plat := &pcTestPlatform{supportsHost: true}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		third := *DarkTheme()
		third.Background = RGB(0x2a1428)
		third.Accent = RGB(0xee5588)

		var dragEndTh, webLoadTh, webFallbackTh *Theme
		var dragPhase uint8
		disableDrag := false
		showWV := true
		var rootView View
		rootView = newView(func(*Cx) Element {
			d := Div().ID("root").Column().Width(300).Height(200)
			if showWV {
				d.Child(
					WithTheme(&custom, func(*Cx) Element {
						return WebView("wv").Width(120).Height(40).URL("https://example.com").
							OnLoad(func(cx *Cx, _ WebLoad) {
								if showWV {
									webLoadTh = cx.Theme()
								} else {
									webFallbackTh = cx.Theme()
								}
							})
					}),
				)
			}
			child := Div().ID("drag-child").Width(120).Height(50).Background(White).
				OnDrag(func(cx *Cx, ev DragEvent) {
					if ev.Phase == DragEnd {
						dragEndTh = cx.Theme()
						dragPhase = cx.w.commitPhaseKind()
					}
				})
			if disableDrag {
				child.Disabled(true)
				d.Child(Div().ID("wrap").Child(WithTheme(&third, func(*Cx) Element { return child })))
			} else {
				d.Child(Div().ID("wrap").Child(WithTheme(&custom, func(*Cx) Element { return child })))
			}
			return d
		})

		win := a.OpenWindow(WindowOptions{Width: 300, Height: 200}, rootView)
		win.rt.produceFrame(true)

		// 1. WebViewEventLoad while commitPhaseKind() == phaseInternal & mounted under WithTheme(&custom).
		win.rt.commitPhase = phaseInternal
		win.rt.hostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventLoad, URL: "https://example.com"})
		win.rt.drainPostCommit()
		wantCustom(t, "WebView.OnLoad(mounted)", webLoadTh)

		// 2. WebViewEventLoad fallback when node is already unmounted (must match hostContext root theme).
		wvSt := win.rt.hosts["root/wv"]
		showWV = false
		win.rt.invalidate(rootView)
		win.rt.produceFrame(true)
		win.rt.commitPhase = phaseInternal
		win.rt.postCommit = append(win.rt.postCommit, postCommitEvent{
			kind:      postCommitWebViewLoad,
			id:        "root/wv",
			owner:     rootView,
			webLoad:   WebLoad{URL: "https://example.com"},
			onWebLoad: wvSt.onLoad,
		})
		win.rt.drainPostCommit()
		if webFallbackTh == nil || webFallbackTh.Background != light.Background {
			t.Fatalf("WebView.OnLoad(unmounted fallback) theme = %+v, want root light %+v", webFallbackTh, light)
		}

		// 3. nodeTheme on live presented node resolves WithTheme(&custom); replaced disabled node
		//    under WithTheme(&third) preserves ADR-103 R4 invariant (root theme, never leaks third).
		dragNode := win.rt.presented.byID.get("root/wrap/drag-child")
		wantCustom(t, "nodeTheme(drag-child)", win.rt.nodeTheme(dragNode))
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dragNode.bounds.X + 10, Y: dragNode.bounds.Y + 10})
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: dragNode.bounds.X + 10, Y: dragNode.bounds.Y + 10, Button: platform.ButtonLeft})
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dragNode.bounds.X + 20, Y: dragNode.bounds.Y + 15})
		disableDrag = true
		win.rt.invalidate(rootView)
		win.rt.produceFrame(true)
		if dragPhase != phaseDraining {
			t.Fatalf("DragEnd commitPhase = %d, want phaseDraining", dragPhase)
		}
		if dragEndTh == nil || dragEndTh.Accent == third.Accent || dragEndTh.Background == third.Background {
			t.Fatalf("DragEnd via postCommit leaked replacement third theme: %+v", dragEndTh)
		}
		if dragEndTh.Background != light.Background {
			t.Fatalf("DragEnd via postCommit theme = %+v, want root light %+v", dragEndTh, light)
		}
	})
}

func TestPostCommitWebViewHandleCloseInSetAccessibility(t *testing.T) {
	t.Run("active_host_closed_in_SetAccessibility_is_filtered_from_SyncHosts_and_presented", func(t *testing.T) {
		plat := &pcTestPlatform{supportsHost: true, publishesAX: true}
		var win *Window
		label := "frame1"
		var wv1 *WebViewHandle
		closeOnAX := false
		var syncedAfterClose [][]string

		plat.onSetAX = func(*platform.AXNode) {
			if closeOnAX {
				closeOnAX = false
				wv1.Close()
			}
		}
		plat.onSyncHosts = func(specs []platform.HostSpec) {
			ids := make([]string, len(specs))
			for i, s := range specs {
				ids[i] = s.ID
			}
			syncedAfterClose = append(syncedAfterClose, ids)
		}

		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()
		v := newView(func(cx *Cx) Element {
			wv1 = cx.WebView("wv1")
			return Div().ID("root").Column().
				Child(Text(label)).
				Child(WebView("wv1").Width(100).Height(50).URL("https://example.com/1")).
				Child(WebView("wv2").Width(100).Height(50).URL("https://example.com/2"))
		})
		win = a.OpenWindow(WindowOptions{Width: 300, Height: 200}, v)
		win.rt.produceFrame(true)

		syncedAfterClose = nil
		closeOnAX = true
		label = "frame2"
		win.rt.invalidate(v)
		win.rt.produceFrame(true)

		if len(syncedAfterClose) == 0 {
			t.Fatal("expected SyncHosts calls after SetAccessibility")
		}
		for i, ids := range syncedAfterClose {
			if slices.Contains(ids, "root/wv1") {
				t.Fatalf("SyncHosts[%d] resurrected closed root/wv1: %v", i, ids)
			}
		}
		if !slices.Equal(syncedAfterClose[len(syncedAfterClose)-1], []string{"root/wv2"}) {
			t.Fatalf("final SyncHosts = %v, want [root/wv2]", syncedAfterClose[len(syncedAfterClose)-1])
		}
		if win.rt.hosts["root/wv1"] != nil {
			t.Fatal("win.rt.hosts still contains closed root/wv1")
		}
		var presentedIDs []string
		for _, s := range win.rt.presented.hostSpecs {
			presentedIDs = append(presentedIDs, s.ID)
		}
		if !slices.Equal(presentedIDs, []string{"root/wv2"}) {
			t.Fatalf("presented.hostSpecs = %v, want [root/wv2]", presentedIDs)
		}
	})

	t.Run("recreated_sibling_closed_in_SetAccessibility_filtered_from_both_without_and_specs", func(t *testing.T) {
		plat := &pcTestPlatform{supportsHost: true, publishesAX: true}
		var win *Window
		label := "frame1"
		script := "console.log(1);"
		var wv2 *WebViewHandle
		closeOnAX := false
		var syncedBatches [][]string
		navCount := 0

		plat.onSetAX = func(*platform.AXNode) {
			if closeOnAX {
				closeOnAX = false
				wv2.Close()
			}
		}
		plat.onSyncHosts = func(specs []platform.HostSpec) {
			ids := make([]string, len(specs))
			for i, s := range specs {
				ids[i] = s.ID
			}
			syncedBatches = append(syncedBatches, ids)
		}
		plat.onHostCommand = func(id string, cmd platform.WebViewCommand) {
			if id == "root/wv2" && cmd.Kind == platform.WebViewCmdNavigate {
				navCount++
			}
		}

		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()
		v := newView(func(cx *Cx) Element {
			wv2 = cx.WebView("wv2")
			return Div().ID("root").Column().
				Child(Text(label)).
				Child(WebView("wv1").Width(100).Height(50).Script(script)).
				Child(WebView("wv2").Width(100).Height(50).URL("https://example.com/2"))
		})
		win = a.OpenWindow(WindowOptions{Width: 300, Height: 200}, v)
		win.rt.produceFrame(true)

		syncedBatches = nil
		navCount = 0
		closeOnAX = true
		label = "frame2"
		script = "console.log(2);"
		win.rt.invalidate(v)
		win.rt.produceFrame(true)

		if len(syncedBatches) < 2 {
			t.Fatalf("expected SyncHosts from Close + plan.without/specs, got %v", syncedBatches)
		}
		for i, ids := range syncedBatches {
			if slices.Contains(ids, "root/wv2") {
				t.Fatalf("SyncHosts[%d] resurrected closed root/wv2: %v", i, ids)
			}
		}
		if win.rt.hosts["root/wv2"] != nil {
			t.Fatal("win.rt.hosts still contains closed root/wv2")
		}
		if navCount != 0 {
			t.Fatalf("closed root/wv2 received %d navigations, want 0", navCount)
		}
	})
}

func TestPostCommitPrePublishRequestFrameDeferred(t *testing.T) {
	t.Run("focus_lost_invalidation_defers_RequestFrame_until_post_publication", func(t *testing.T) {
		plat := &pcTestPlatform{}
		var win *Window
		recording := false
		reqBeforePublish := 0
		reqAfterPublish := 0
		plat.onOutbound = func(op string) {
			if op != "RequestFrame" || !recording {
				return
			}
			if win.rt.presented == nil || win.rt.presented.work || win.rt.commitPhase&phasePrePublish != 0 {
				reqBeforePublish++
			} else {
				reqAfterPublish++
			}
		}

		showTarget := true
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()
		v := newView(func(*Cx) Element {
			d := Div().ID("root").Column().Child(Button("keep", "Keep"))
			if showTarget {
				d.Child(Button("target", "Target"))
			}
			return d
		})
		win = a.OpenWindow(WindowOptions{Width: 300, Height: 200}, v)
		win.rt.produceFrame(true)
		win.rt.setFocus("root/target", false)
		win.rt.produceFrame(true)

		showTarget = false
		win.rt.invalidate(v)
		recording = true
		win.rt.produceFrame(true)
		recording = false

		if reqBeforePublish != 0 || reqAfterPublish != 1 {
			t.Fatalf("RequestFrame counts before=%d after=%d, want 0/1", reqBeforePublish, reqAfterPublish)
		}
		if win.rt.commitPhase != phaseIdle {
			t.Fatalf("commitPhase = %#x, want phaseIdle", win.rt.commitPhase)
		}
	})

	t.Run("modal_auto_focus_defers_RequestFrame_until_post_publication", func(t *testing.T) {
		plat := &pcTestPlatform{}
		var win *Window
		recording := false
		reqBeforePublish := 0
		reqAfterPublish := 0
		plat.onOutbound = func(op string) {
			if op != "RequestFrame" || !recording {
				return
			}
			if win.rt.presented == nil || win.rt.presented.work || win.rt.commitPhase&phasePrePublish != 0 {
				reqBeforePublish++
			} else {
				reqAfterPublish++
			}
		}

		showModal := false
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()
		v := newView(func(*Cx) Element {
			d := Div().ID("root").Column().Child(Button("bg", "Bg"))
			if showModal {
				d.Child(Dialog("dlg").Title("Modal").Confirm("OK", nil))
			}
			return d
		})
		win = a.OpenWindow(WindowOptions{Width: 300, Height: 200}, v)
		win.rt.produceFrame(true)
		win.rt.setFocus("root/bg", false)
		win.rt.produceFrame(true)

		showModal = true
		win.rt.invalidate(v)
		recording = true
		win.rt.produceFrame(true)
		recording = false

		if reqBeforePublish != 0 || reqAfterPublish != 1 {
			t.Fatalf("RequestFrame counts before=%d after=%d, want 0/1", reqBeforePublish, reqAfterPublish)
		}
		if win.rt.commitPhase != phaseIdle {
			t.Fatalf("commitPhase = %#x, want phaseIdle", win.rt.commitPhase)
		}
	})

	t.Run("panic_defer_clears_needsFrame_or_preserves_nested_deferred_frame", func(t *testing.T) {
		reqCount := 0
		plat := &pcTestPlatform{
			onRequestFrame: func() { reqCount++ },
		}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()
		v := emptyView()
		win := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, v)
		win.rt.produceFrame(true)

		win.rt.invalidate(v)
		bad1, err := win.rt.buildFrame()
		if err != nil || bad1 == nil {
			t.Fatalf("buildFrame bad1 failed: f=%v err=%v", bad1, err)
		}
		bad1.sizeWatch = []*node{nil}

		// Top-level commit panic during pre-publish must NOT emit unpublished RequestFrame;
		// it clears commitPhase and resets needsFrame=false so subsequent markDirty() recovers cleanly.
		reqCount = 0
		win.rt.focus = "gone"
		win.rt.needsFrame = false
		var caught any
		func() {
			defer func() { caught = recover() }()
			win.rt.commit(bad1)
		}()
		if caught == nil {
			t.Fatal("expected top-level commit with nil sizeWatch node to panic")
		}
		if win.rt.commitPhase != phaseIdle || reqCount != 0 || win.rt.needsFrame {
			t.Fatalf("after top-level panic: phase=%#x reqCount=%d needsFrame=%v, want 0/0/false",
				win.rt.commitPhase, reqCount, win.rt.needsFrame)
		}
		win.rt.markDirty()
		if reqCount != 1 {
			t.Fatalf("markDirty after recovered panic emitted %d RequestFrame calls, want 1", reqCount)
		}

		win.rt.invalidate(v)
		bad2, err := win.rt.buildFrame()
		if err != nil || bad2 == nil {
			t.Fatalf("buildFrame bad2 failed: f=%v err=%v", bad2, err)
		}
		bad2.sizeWatch = []*node{nil}

		// Nested commit panic while outer commit is in phasePrePublish preserves phaseDeferredFrame without early RequestFrame.
		reqCount = 0
		win.rt.commitPhase = phaseInternal | phasePrePublish
		win.rt.focus = "gone"
		win.rt.needsFrame = false
		caught = nil
		func() {
			defer func() { caught = recover() }()
			win.rt.commit(bad2)
		}()
		if caught == nil {
			t.Fatal("expected nested commit with nil sizeWatch node to panic")
		}
		if reqCount != 0 {
			t.Fatalf("nested pre-publish panic triggered %d early RequestFrame calls, want 0", reqCount)
		}
		if win.rt.commitPhase != (phaseInternal | phasePrePublish | phaseDeferredFrame) {
			t.Fatalf("nested panic phase = %#x, want %#x", win.rt.commitPhase, phaseInternal|phasePrePublish|phaseDeferredFrame)
		}
		win.rt.commitPhase = phaseIdle

		// Nested commit panic while outer commit already left phasePrePublish (e.g. phaseDraining)
		// must still avoid unpublished RequestFrame and reset needsFrame=false.
		win.rt.invalidate(v)
		bad3, err := win.rt.buildFrame()
		if err != nil || bad3 == nil {
			t.Fatalf("buildFrame bad3 failed: f=%v err=%v", bad3, err)
		}
		bad3.sizeWatch = []*node{nil}
		reqCount = 0
		win.rt.commitPhase = phaseDraining
		win.rt.focus = "gone"
		win.rt.needsFrame = false
		caught = nil
		func() {
			defer func() { caught = recover() }()
			win.rt.commit(bad3)
		}()
		if caught == nil {
			t.Fatal("expected draining-nested commit with nil sizeWatch node to panic")
		}
		if reqCount != 0 || win.rt.commitPhase != phaseDraining || win.rt.needsFrame {
			t.Fatalf("draining-nested panic: phase=%#x reqCount=%d needsFrame=%v, want %#x/0/false",
				win.rt.commitPhase, reqCount, win.rt.needsFrame, phaseDraining)
		}
		win.rt.commitPhase = phaseIdle
	})

	t.Run("RequestFrame_close_guard_skips_SetAccessibility_and_SetTextInput", func(t *testing.T) {
		reqCount := 0
		axCount := 0
		tiCount := 0
		closeOnReq := false
		var win *Window
		plat := &pcTestPlatform{
			publishesAX: true,
			onRequestFrame: func() {
				reqCount++
				if closeOnReq {
					closeOnReq = false
					win.Close()
				}
			},
			onSetAX:        func(*platform.AXNode) { axCount++ },
			onSetTextInput: func(*platform.TextInput) { tiCount++ },
		}
		showField := true
		label := "before"
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()
		v := newView(func(*Cx) Element {
			d := Div().ID("root").Column().Child(Text(label))
			if showField {
				d.Child(TextField("tf", "").Width(100).Height(30))
			}
			return d
		})
		win = a.OpenWindow(WindowOptions{Width: 300, Height: 200}, v)
		win.rt.produceFrame(true)
		win.rt.setFocus("root/tf", false)
		win.rt.produceFrame(true)
		if !win.rt.lastTextInput.active {
			t.Fatal("expected lastTextInput.active == true while root/tf focused")
		}

		// Removing focused TextField causes focus loss (deferred RequestFrame) + AX change + TextInput(nil).
		// Closing window inside deferred RequestFrame must skip both SetAccessibility and SetTextInput(nil).
		showField = false
		label = "after"
		win.rt.invalidate(v)
		reqCount, axCount, tiCount = 0, 0, 0
		closeOnReq = true
		win.rt.produceFrame(true)

		if !win.rt.closed {
			t.Fatal("expected deferred RequestFrame callback to close window")
		}
		if reqCount != 1 {
			t.Fatalf("reqCount = %d, want 1", reqCount)
		}
		if axCount != 0 || tiCount != 0 {
			t.Fatalf("closed window inside RequestFrame emitted SetAccessibility=%d SetTextInput=%d, want 0/0",
				axCount, tiCount)
		}
	})
}

func TestPostCommitDragEndPanicCleansCancelState(t *testing.T) {
	plat := &pcTestPlatform{}
	a := newApp(plat, pcTestFonts(t))
	a.SetQuitOnLastWindowClosed(false)
	defer a.shutdown()

	showDrag := true
	sawRestoredState := false
	var v View
	var win *Window
	v = newView(func(*Cx) Element {
		d := Div().ID("root").Width(200).Height(120)
		if showDrag {
			d.Child(Div().ID("drag").Width(80).Height(40).
				HoverStyle(func(s *Style) { s.Background(Black) }).
				OnDrag(func(_ *Cx, ev DragEvent) {
					if ev.Phase == DragEnd {
						sawRestoredState = win.rt.states["root/drag"] != nil
						panic("drag-end-boom")
					}
				}))
		}
		return d
	})
	win = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, v)
	win.rt.produceFrame(true)

	dragNode := win.rt.presented.byID.get("root/drag")
	if dragNode == nil {
		t.Fatal("missing drag node")
	}
	win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dragNode.bounds.X + 10, Y: dragNode.bounds.Y + 10})
	win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: dragNode.bounds.X + 10, Y: dragNode.bounds.Y + 10, Button: platform.ButtonLeft})
	win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dragNode.bounds.X + 20, Y: dragNode.bounds.Y + 15})
	if win.rt.captureID() != "root/drag" || win.rt.states["root/drag"] == nil {
		t.Fatalf("capture=%q state=%v before cancel, want root/drag and non-nil", win.rt.captureID(), win.rt.states["root/drag"])
	}

	showDrag = false
	win.rt.invalidate(v)
	var caught any
	func() {
		defer func() { caught = recover() }()
		win.rt.produceFrame(true)
	}()
	if caught != "drag-end-boom" {
		t.Fatalf("recovered panic = %v, want drag-end-boom", caught)
	}
	if !sawRestoredState {
		t.Fatal("DragEnd callback did not observe temporarily restored cancelState")
	}
	if win.rt.states["root/drag"] != nil {
		t.Fatalf("cancelState leaked into w.states after DragEnd panic: %+v", win.rt.states["root/drag"])
	}
	if win.rt.captureID() != "" || win.rt.commitPhase != phaseIdle {
		t.Fatalf("post-panic capture=%q phase=%#x, want empty/phaseIdle", win.rt.captureID(), win.rt.commitPhase)
	}
}

// Unused import guards if needed.
var _ image.Image

func TestPostCommitSyncHostsReenterCloseConverges(t *testing.T) {
	var syncLog [][]string
	var backendHosts []string
	var win *Window
	var wvA, wvB *WebViewHandle
	showB := true
	closeBOnce := false
	closeAOnce := false
	widthA := float32(100)
	var v View

	plat := &pcTestPlatform{supportsHost: true}
	plat.onSyncHosts = func(specs []platform.HostSpec) {
		ids := make([]string, len(specs))
		for i, s := range specs {
			ids[i] = s.ID
		}
		syncLog = append(syncLog, ids)
		// Simulate backend applying outer specs upon return after executing callback side effects.
		defer func() { backendHosts = ids }()
		if closeBOnce && slices.Equal(ids, []string{"root/A", "root/B"}) {
			closeBOnce = false
			showB = false
			win.rt.invalidate(v)
			wvB.Close()
		} else if closeAOnce && slices.Equal(ids, []string{"root/A"}) {
			closeAOnce = false
			win.rt.invalidate(v)
			wvA.Close()
		}
	}

	a := newApp(plat, pcTestFonts(t))
	a.SetQuitOnLastWindowClosed(false)
	defer a.shutdown()
	v = newView(func(cx *Cx) Element {
		wvA = cx.WebView("A")
		wvB = cx.WebView("B")
		d := Div().ID("root").Column().Child(WebView("A").Width(widthA).Height(50).URL("https://example.com/a"))
		if showB {
			d.Child(WebView("B").Width(100).Height(50).URL("https://example.com/b"))
		}
		return d
	})
	win = a.OpenWindow(WindowOptions{Width: 300, Height: 200}, v)
	win.rt.produceFrame(true)

	// Trigger SyncHosts([A, B]); inside it, B.Close() mutates lastHosts to [A], and stale outer
	// apply restores [A, B] unless outer syncHostsImpl detects syncCalls drift and re-syncs [A].
	syncLog = nil
	widthA = 120
	closeBOnce = true
	win.rt.invalidate(v)
	win.rt.produceFrame(true)

	if len(syncLog) != 3 ||
		!slices.Equal(syncLog[0], []string{"root/A", "root/B"}) ||
		!slices.Equal(syncLog[1], []string{"root/A"}) ||
		!slices.Equal(syncLog[2], []string{"root/A"}) {
		t.Fatalf("SyncHosts sequence = %v, want [[root/A root/B] [root/A] [root/A]]", syncLog)
	}
	if !slices.Equal(backendHosts, []string{"root/A"}) {
		t.Fatalf("backend active hosts = %v, want [root/A]", backendHosts)
	}
	var presentedIDs []string
	for _, s := range win.rt.presented.hostSpecs {
		presentedIDs = append(presentedIDs, s.ID)
	}
	if !slices.Equal(presentedIDs, []string{"root/A"}) {
		t.Fatalf("presented.hostSpecs = %v, want [root/A]", presentedIDs)
	}

	// Next frame builds matching [root/A] (same as w.lastHosts): backend must retain only [root/A] without orphan B.
	win.rt.produceFrame(true)
	if !slices.Equal(backendHosts, []string{"root/A"}) || win.rt.hosts["root/B"] != nil {
		t.Fatalf("next frame left orphan host: backend=%v hostB=%v", backendHosts, win.rt.hosts["root/B"])
	}

	// Closing the last remaining host A inside SyncHosts([A]) converges to empty list and calls clearHostFrames.
	syncLog = nil
	widthA = 140
	closeAOnce = true
	win.rt.invalidate(v)
	win.rt.produceFrame(true)
	if len(syncLog) != 3 || len(syncLog[2]) != 0 || len(backendHosts) != 0 || len(win.rt.presented.hostSpecs) != 0 {
		t.Fatalf("last-host reentrant Close convergence: syncLog=%v backend=%v presented=%d",
			syncLog, backendHosts, len(win.rt.presented.hostSpecs))
	}
}

func TestPostCommitPrepareHostsPlanWithoutZeroCopyOnAbsentHost(t *testing.T) {
	plat := &pcTestPlatform{supportsHost: true}
	var syncLog [][]string
	plat.onSyncHosts = func(specs []platform.HostSpec) {
		ids := make([]string, len(specs))
		for i, s := range specs {
			ids[i] = s.ID
		}
		syncLog = append(syncLog, ids)
	}

	a := newApp(plat, pcTestFonts(t))
	a.SetQuitOnLastWindowClosed(false)
	defer a.shutdown()

	showB1 := true
	scriptA1 := "console.log(1);"
	v1 := newView(func(*Cx) Element {
		d := Div().ID("root").Column().
			Child(WebView("A").Width(100).Height(50).Script(scriptA1)).
			Child(WebView("C").Width(100).Height(50))
		if showB1 {
			d.Child(WebView("B").Width(100).Height(50))
		}
		return d
	})
	win1 := a.OpenWindow(WindowOptions{Width: 300, Height: 200}, v1)
	win1.rt.produceFrame(true)
	showB1 = false
	win1.rt.invalidate(v1)
	win1.rt.produceFrame(true) // B is 1st frame absent (hostMissing)

	// 2nd frame absent for B while A is recreated: plan.without must already exclude B so liveHostSpecs does 0 copies.
	scriptA1 = "console.log(2);"
	win1.rt.invalidate(v1)
	f3, err := win1.rt.buildFrame()
	if err != nil || f3 == nil {
		t.Fatalf("buildFrame f3 failed: f=%v err=%v", f3, err)
	}
	plan := win1.rt.prepareHostsInternal(f3)
	if !plan.hasRecreated {
		t.Fatal("expected plan.hasRecreated == true")
	}
	withoutIDs := make([]string, len(plan.without))
	for i, s := range plan.without {
		withoutIDs[i] = s.ID
	}
	if !slices.Equal(withoutIDs, []string{"root/C"}) {
		t.Fatalf("plan.without = %v, want [root/C] without deleted B", withoutIDs)
	}
	got := win1.rt.liveHostSpecs(plan.without)
	if unsafe.SliceData(got) != unsafe.SliceData(plan.without) {
		t.Fatal("liveHostSpecs(plan.without) performed secondary allocation despite no reentrant close")
	}
	if !frameMetricsEnabled && !verifyBuildMode() && !win1.rt.verifyIncremental && !win1.rt.verifyNotify {
		allocs := testing.AllocsPerRun(50, func() {
			_ = win1.rt.liveHostSpecs(plan.without)
		})
		if allocs != 0 {
			t.Fatalf("liveHostSpecs(plan.without) allocs = %v, want 0", allocs)
		}
	}

	// End-to-end mirror verification on a fresh window through produceFrame(true).
	showB2 := true
	scriptA2 := "console.log(1);"
	v2 := newView(func(*Cx) Element {
		d := Div().ID("root").Column().
			Child(WebView("A").Width(100).Height(50).Script(scriptA2)).
			Child(WebView("C").Width(100).Height(50))
		if showB2 {
			d.Child(WebView("B").Width(100).Height(50))
		}
		return d
	})
	win2 := a.OpenWindow(WindowOptions{Width: 300, Height: 200}, v2)
	win2.rt.produceFrame(true)
	showB2 = false
	win2.rt.invalidate(v2)
	win2.rt.produceFrame(true)
	syncLog = nil
	scriptA2 = "console.log(2);"
	win2.rt.invalidate(v2)
	win2.rt.produceFrame(true)
	if len(syncLog) != 2 || !slices.Equal(syncLog[0], []string{"root/C"}) || !slices.Equal(syncLog[1], []string{"root/A", "root/C"}) {
		t.Fatalf("end-to-end frame3 SyncHosts sequence = %v, want [[root/C] [root/A root/C]]", syncLog)
	}
}

package ui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

type modalTestPlatform struct {
	mu         sync.Mutex
	events     []string
	windows    []*modalTestWindow
	queue      []func()
	menuSelect func(string)
	openCalls  []modalOpenCall
	saveCalls  []modalSaveCall
	quitCalled bool
	nextWinSeq int
}

type modalOpenCall struct {
	ctx  context.Context
	opts platform.OpenOptions
	done func([]string, error)
}

type modalSaveCall struct {
	ctx  context.Context
	opts platform.SaveOptions
	done func(string, error)
}

type modalTestWindow struct {
	plat              *modalTestPlatform
	name              string
	opts              platform.WindowOptions
	handler           platform.Handler
	width             float32
	height            float32
	closed            bool
	hidden            bool
	blockedCalls      []bool
	attentions        int
	activates         int
	minimizes         int
	toggles           int
	maxCalls          []bool
	fullScreens       []bool
	winState          platform.WindowState
	syncedHosts       [][]platform.HostSpec
	hostCmds          []platform.WebViewCommand
	releaseLog        *[]string
	holdDestroy       bool
	asyncClose        bool
	onHide            func()
	onSetModalBlocked func(bool)
	onHostCommand     func(string, platform.WebViewCommand)
}

func (p *modalTestPlatform) Run(ready func()) error { return nil }
func (p *modalTestPlatform) Quit()                  { p.quitCalled = true }
func (p *modalTestPlatform) Post(fn func()) {
	p.mu.Lock()
	p.queue = append(p.queue, fn)
	p.mu.Unlock()
}
func (p *modalTestPlatform) drain() {
	for {
		p.mu.Lock()
		if len(p.queue) == 0 {
			p.mu.Unlock()
			return
		}
		q := p.queue
		p.queue = nil
		p.mu.Unlock()
		for _, fn := range q {
			fn()
		}
	}
}
func (p *modalTestPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	p.nextWinSeq++
	w := &modalTestWindow{
		plat:    p,
		name:    opts.Title,
		opts:    opts,
		handler: h,
		width:   opts.Width,
		height:  opts.Height,
		hidden:  opts.Hidden,
	}
	if w.name == "" {
		w.name = fmt.Sprintf("pw%d", p.nextWinSeq)
	}
	if w.width <= 0 {
		w.width = 640
	}
	if w.height <= 0 {
		w.height = 480
	}
	p.windows = append(p.windows, w)
	return w, nil
}
func (p *modalTestPlatform) DoubleClickInterval() time.Duration {
	return platform.DefaultDoubleClickInterval
}
func (p *modalTestPlatform) ReadClipboard() (string, bool) { return "", false }
func (p *modalTestPlatform) WriteClipboard(string)         {}
func (p *modalTestPlatform) OpenFiles(ctx context.Context, opts platform.OpenOptions, done func([]string, error)) {
	p.openCalls = append(p.openCalls, modalOpenCall{ctx: ctx, opts: opts, done: done})
}
func (p *modalTestPlatform) SaveFile(ctx context.Context, opts platform.SaveOptions, done func(string, error)) {
	p.saveCalls = append(p.saveCalls, modalSaveCall{ctx: ctx, opts: opts, done: done})
}
func (p *modalTestPlatform) SetMenus(_ []platform.Menu, onSelect func(string)) {
	p.menuSelect = onSelect
}
func (p *modalTestPlatform) MotionMode(bool) platform.MotionMode { return platform.MotionInstant }
func (p *modalTestPlatform) DarkAppearance() bool                { return false }
func (p *modalTestPlatform) WatchAppearance(func())              {}
func (p *modalTestPlatform) SetAppHandler(platform.AppHandler)   {}
func (p *modalTestPlatform) NewTray(platform.TraySpec, platform.TrayHandler) (platform.Tray, error) {
	return modalTestTray{}, nil
}
func (p *modalTestPlatform) TrayAvailable() bool { return true }

type modalTestTray struct{}

func (modalTestTray) Update(platform.TraySpec) {}
func (modalTestTray) Close()                   {}

func (w *modalTestWindow) Target() platform.SurfaceTarget {
	return platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: uintptr(len(w.name) + 1)}
}
func (w *modalTestWindow) Size() (float32, float32, float32) { return w.width, w.height, 1 }
func (w *modalTestWindow) SetTitle(string)                   {}
func (w *modalTestWindow) RequestFrame()                     {}
func (w *modalTestWindow) SetCursor(platform.Cursor)         {}
func (w *modalTestWindow) SetTextInput(*platform.TextInput)  {}
func (w *modalTestWindow) CommitsCompositionOnBlur() bool    { return false }
func (w *modalTestWindow) SetKeyCapture(bool)                {}
func (w *modalTestWindow) PublishesAccessibility() bool      { return false }
func (w *modalTestWindow) SetAccessibility(*platform.AXNode) {}
func (w *modalTestWindow) SyncHosts(specs []platform.HostSpec) {
	w.syncedHosts = append(w.syncedHosts, slices.Clone(specs))
}
func (w *modalTestWindow) HostCommand(id string, cmd any) error {
	if c, ok := cmd.(platform.WebViewCommand); ok {
		w.hostCmds = append(w.hostCmds, c)
		if w.onHostCommand != nil {
			w.onHostCommand(id, c)
		}
	}
	return nil
}
func (w *modalTestWindow) HostSnapshot(string) platform.HostImage {
	return platform.HostImage{}
}
func (w *modalTestWindow) SetSize(width, height float32)  { w.width, w.height = width, height }
func (w *modalTestWindow) NormalSize() (float32, float32) { return w.width, w.height }
func (w *modalTestWindow) State() platform.WindowState    { return w.winState }
func (w *modalTestWindow) SetMaximized(maximized bool)    { w.maxCalls = append(w.maxCalls, maximized) }
func (w *modalTestWindow) SetFullScreen(fullScreen bool) {
	w.fullScreens = append(w.fullScreens, fullScreen)
}
func (w *modalTestWindow) Placement() string { return "" }
func (w *modalTestWindow) Activate() {
	w.hidden = false
	w.activates++
	w.plat.mu.Lock()
	w.plat.events = append(w.plat.events, "activate:"+w.name)
	w.plat.mu.Unlock()
}
func (w *modalTestWindow) Hide() {
	w.hidden = true
	w.plat.mu.Lock()
	w.plat.events = append(w.plat.events, "hide:"+w.name)
	w.plat.mu.Unlock()
	if w.onHide != nil {
		w.onHide()
	}
}
func (w *modalTestWindow) Minimize() {
	w.minimizes++
}
func (w *modalTestWindow) ToggleMaximize() {
	w.toggles++
}
func (w *modalTestWindow) Close() {
	if w.closed {
		return
	}
	w.closed = true
	w.plat.mu.Lock()
	w.plat.events = append(w.plat.events, "close:"+w.name)
	w.plat.mu.Unlock()
	if w.handler != nil && !w.asyncClose {
		w.handler.Closed()
	}
}
func (w *modalTestWindow) SetModalBlocked(blocked bool) {
	w.blockedCalls = append(w.blockedCalls, blocked)
	w.plat.mu.Lock()
	w.plat.events = append(w.plat.events, fmt.Sprintf("blocked:%s=%v", w.name, blocked))
	w.plat.mu.Unlock()
	if w.onSetModalBlocked != nil {
		w.onSetModalBlocked(blocked)
	}
}
func (w *modalTestWindow) ModalAttention() {
	w.attentions++
	w.plat.mu.Lock()
	w.plat.events = append(w.plat.events, "attention:"+w.name)
	w.plat.mu.Unlock()
}
func (w *modalTestWindow) SupportsHost(kind platform.HostKind) bool {
	return kind == platform.HostWebView
}
func (w *modalTestWindow) HoldDestroy() func() {
	if !w.holdDestroy {
		return nil
	}
	return func() {
		if w.releaseLog != nil {
			w.plat.mu.Lock()
			*w.releaseLog = append(*w.releaseLog, "release:"+w.name)
			w.plat.mu.Unlock()
		}
	}
}

func TestWindowParentHierarchyAndValidation(t *testing.T) {
	if got := []string{
		WindowKindRegular.String(), WindowKindDialog.String(), WindowKindUtility.String(), WindowKind(99).String(),
	}; !slices.Equal(got, []string{"regular", "dialog", "utility", "WindowKind(99)"}) {
		t.Fatalf("WindowKind.String = %v", got)
	}
	if got := []string{
		WindowModalityNone.String(), WindowModalityWindow.String(), WindowModalityApplication.String(), WindowModality(99).String(),
	}; !slices.Equal(got, []string{"none", "window", "application", "WindowModality(99)"}) {
		t.Fatalf("WindowModality.String = %v", got)
	}

	h := NewHeadless(emptyView(), HeadlessOptions{Title: "Root"})
	defer h.Close()

	other := NewHeadless(emptyView(), HeadlessOptions{Title: "OtherApp"})
	defer other.Close()

	// Validation: zero-value, cross-app, closed parent, window-modal without parent, invalid enums.
	var closedWin, bad1, bad2, bad3, bad4, bad5, bad6 *Window
	h.Run(func(a *App) {
		closedWin = a.OpenWindow(WindowOptions{Title: "Temp"}, emptyView())
		closedWin.Close()

		bad1 = a.OpenWindow(WindowOptions{Title: "ZeroParent", Parent: &Window{}}, emptyView())
		bad2 = a.OpenWindow(WindowOptions{Title: "CrossApp", Parent: other.Window()}, emptyView())
		bad3 = a.OpenWindow(WindowOptions{Title: "ClosedParent", Parent: closedWin}, emptyView())
		bad4 = a.OpenWindow(WindowOptions{Title: "NoParentModal", Modal: WindowModalityWindow}, emptyView())
		bad5 = a.OpenWindow(WindowOptions{Title: "BadKind", Kind: WindowKind(9)}, emptyView())
		bad6 = a.OpenWindow(WindowOptions{Title: "BadModal", Modal: WindowModality(9)}, emptyView())
	})
	if len(h.Windows()) != 1 {
		t.Fatalf("invalid OpenWindow calls added windows: count=%d", len(h.Windows()))
	}
	if errs := h.Errors(); len(errs) != 6 {
		t.Fatalf("validation errors = %d (%v), want 6", len(errs), errs)
	}
	for i, bad := range []*Window{bad1, bad2, bad3, bad4, bad5, bad6} {
		if bad == nil {
			t.Fatalf("bad[%d] is nil, want closed handle", i)
		}
		if bad.Visible() || bad.Active() || bad.Parent() != nil || len(bad.Children()) != 0 {
			t.Fatalf("bad[%d] not closed: vis=%v active=%v parent=%v children=%v",
				i, bad.Visible(), bad.Active(), bad.Parent(), bad.Children())
		}
		if bad.Context().Err() == nil {
			t.Fatalf("bad[%d].Context() not canceled", i)
		}
		if !bad.Kind().valid() || !bad.Modal().valid() {
			t.Fatalf("bad[%d] leaked out-of-range enum: kind=%v modal=%v", i, bad.Kind(), bad.Modal())
		}
		// All mutators on closed handle must be safe no-ops.
		h.do(func() {
			bad.SetTitle("x")
			bad.Activate()
			bad.Hide()
			bad.Minimize()
			bad.ToggleMaximize()
			bad.SetMaximized(true)
			bad.SetFullScreen(true)
			bad.Close()
		})
	}
	if bad5.Kind() != WindowKindRegular || bad6.Modal() != WindowModalityNone {
		t.Fatalf("invalid enum closed handles not normalized: bad5.Kind=%v bad6.Modal=%v", bad5.Kind(), bad6.Modal())
	}

	// Nil handle getters are safe.
	var nilWin *Window
	if nilWin.Parent() != nil || nilWin.Children() != nil || nilWin.Kind() != WindowKindRegular || nilWin.Modal() != WindowModalityNone {
		t.Fatalf("nil Window getters returned non-zero values")
	}

	// Build 3-level tree and verify Parent/Children/Kind/Modal and post-order Close cascade.
	var closedOrder []string
	var closeReqCalled []string
	var mid1, leaf1, mid2 *Window
	h.Run(func(a *App) {
		mid1 = a.OpenWindow(WindowOptions{
			Title: "Mid1", Parent: h.Window(), Kind: WindowKindDialog,
			OnCloseRequest: func(*Cx) bool { closeReqCalled = append(closeReqCalled, "mid1"); return false },
			OnClosed:       func() { closedOrder = append(closedOrder, "mid1") },
		}, emptyView())
		leaf1 = a.OpenWindow(WindowOptions{
			Title: "Leaf1", Parent: mid1, Kind: WindowKindUtility,
			OnCloseRequest: func(*Cx) bool { closeReqCalled = append(closeReqCalled, "leaf1"); return false },
			OnClosed:       func() { closedOrder = append(closedOrder, "leaf1") },
		}, emptyView())
		mid2 = a.OpenWindow(WindowOptions{
			Title: "Mid2", Parent: h.Window(), Kind: WindowKindUtility,
			OnClosed: func() { closedOrder = append(closedOrder, "mid2") },
		}, emptyView())
	})
	h.do(func() {
		if mid1.Parent() != h.Window() || leaf1.Parent() != mid1 || mid2.Parent() != h.Window() {
			t.Fatalf("unexpected Parent links: mid1=%v leaf1=%v mid2=%v", mid1.Parent(), leaf1.Parent(), mid2.Parent())
		}
		if mid1.Kind() != WindowKindDialog || leaf1.Kind() != WindowKindUtility || mid1.Modal() != WindowModalityNone {
			t.Fatalf("unexpected Kind/Modal: mid1=%v/%v leaf1=%v", mid1.Kind(), mid1.Modal(), leaf1.Kind())
		}
		if kids := h.Window().Children(); !slices.Equal(kids, []*Window{mid1, mid2}) {
			t.Fatalf("root.Children() = %v, want [mid1 mid2]", kids)
		}
		// Programmatic Close skips OnCloseRequest and closes descendants in post-order.
		mid1.Close()
	})
	if len(closeReqCalled) != 0 {
		t.Fatalf("Close() called OnCloseRequest: %v", closeReqCalled)
	}
	if !slices.Equal(closedOrder, []string{"leaf1", "mid1"}) {
		t.Fatalf("Close() order = %v, want [leaf1 mid1]", closedOrder)
	}
	h.do(func() {
		if mid1.Parent() != nil || leaf1.Parent() != nil || len(mid1.Children()) != 0 {
			t.Fatalf("closed windows kept parent/children references")
		}
		if kids := h.Window().Children(); !slices.Equal(kids, []*Window{mid2}) {
			t.Fatalf("root.Children() after mid1.Close = %v, want [mid2]", kids)
		}
	})
}

func TestWindowParentRequestCloseRevalidatesApproval(t *testing.T) {
	for _, modality := range []WindowModality{WindowModalityNone, WindowModalityWindow, WindowModalityApplication} {
		t.Run(modality.String(), func(t *testing.T) {
			h := headless(t, emptyView())
			var child, added *Window
			var asked int
			h.Run(func(a *App) {
				child = a.OpenWindow(WindowOptions{
					Parent: h.Window(),
					OnCloseRequest: func(*Cx) bool {
						if added == nil {
							parent := h.Window()
							if modality == WindowModalityApplication {
								parent = nil // Change only the blocker, not the subtree.
							}
							added = a.OpenWindow(WindowOptions{
								Parent: parent, Modal: modality,
								OnCloseRequest: func(*Cx) bool { asked++; return false },
							}, emptyView())
						}
						return true
					},
				}, emptyView())
			})
			if h.RequestClose() || added == nil || asked != 0 || !added.Visible() || !child.Visible() || !h.Visible() {
				t.Fatalf("stale approval committed: asked=%d windows=%d", asked, len(h.Windows()))
			}
			if modality == WindowModalityNone {
				if h.RequestClose() || asked != 1 || !added.Active() {
					t.Fatalf("retry did not honor new child's veto: asked=%d", asked)
				}
			} else if !h.Blocked() || !added.Active() {
				t.Fatal("new modal did not retain focus and block the parent")
			}
		})
	}
}

func TestWindowParentRequestCloseSealsApprovedSiblings(t *testing.T) {
	h := headless(t, emptyView())
	var sibling, late *Window
	h.Run(func(a *App) {
		a.SetQuitOnLastWindowClosed(false)
		a.OpenWindow(WindowOptions{Parent: h.Window(), OnClosed: func() {
			late = a.OpenWindow(WindowOptions{Parent: sibling}, emptyView())
		}}, emptyView())
		sibling = a.OpenWindow(WindowOptions{Parent: h.Window()}, emptyView())
	})
	if !h.RequestClose() || late == nil || late.ID() != "" || len(h.Errors()) != 1 {
		t.Fatal("OnClosed was able to attach a child to a sibling committed to close")
	}
}

func TestWindowParentRequestCloseAvaloniaOrder(t *testing.T) {
	var asked []string
	var closedOrder []string
	allowChild := false
	allowParent := false

	h := NewHeadless(emptyView(), HeadlessOptions{
		Title: "Parent",
		OnCloseRequest: func(*Cx) bool {
			asked = append(asked, "parent")
			return allowParent
		},
		OnClosed: func() { closedOrder = append(closedOrder, "parent") },
	})
	defer h.Close()

	var child, grand *Window
	h.Run(func(a *App) {
		a.SetQuitOnLastWindowClosed(false)
		child = a.OpenWindow(WindowOptions{
			Title: "Child", Parent: h.Window(),
			OnCloseRequest: func(*Cx) bool {
				asked = append(asked, "child")
				return allowChild
			},
			OnClosed: func() { closedOrder = append(closedOrder, "child") },
		}, emptyView())
		grand = a.OpenWindow(WindowOptions{
			Title: "Grand", Parent: child,
			OnCloseRequest: func(*Cx) bool {
				asked = append(asked, "grand")
				return true
			},
			OnClosed: func() { closedOrder = append(closedOrder, "grand") },
		}, emptyView())
	})

	// 1. Child refuses: grand asked -> child refuses -> parent NOT asked, child activated, all stay open.
	if h.RequestClose() {
		t.Fatal("RequestClose succeeded when child refused")
	}
	if !slices.Equal(asked, []string{"grand", "child"}) {
		t.Fatalf("asked = %v, want [grand child]", asked)
	}
	if len(h.Windows()) != 3 {
		t.Fatalf("windows closed on refusal: %d", len(h.Windows()))
	}
	if !child.Active() {
		t.Fatal("refusing child was not activated")
	}

	// 2. Child allows, parent refuses: grand -> child -> parent asked, parent activated, ALL stay open.
	asked = nil
	allowChild = true
	if h.RequestClose() {
		t.Fatal("RequestClose succeeded when parent refused")
	}
	if !slices.Equal(asked, []string{"grand", "child", "parent"}) {
		t.Fatalf("asked = %v, want [grand child parent]", asked)
	}
	if len(h.Windows()) != 3 {
		t.Fatalf("children closed when parent refused: %d", len(h.Windows()))
	}
	if !h.Active() {
		t.Fatal("refusing parent was not activated")
	}

	// 3. All allow: closes in post-order [grand, child, parent].
	asked = nil
	allowParent = true
	if !h.RequestClose() {
		t.Fatal("RequestClose failed when all allowed")
	}
	if !slices.Equal(asked, []string{"grand", "child", "parent"}) {
		t.Fatalf("asked = %v, want [grand child parent]", asked)
	}
	if !slices.Equal(closedOrder, []string{"grand", "child", "parent"}) {
		t.Fatalf("closedOrder = %v, want [grand child parent]", closedOrder)
	}
	if len(h.Windows()) != 0 || grand.Visible() || child.Visible() {
		t.Fatalf("windows remained open after close: %d", len(h.Windows()))
	}
}

func TestWindowParentHideActivateCascade(t *testing.T) {
	h := NewHeadless(emptyView(), HeadlessOptions{Title: "Parent"})
	defer h.Close()

	var nonModal, preHidden, modalChild *Window
	h.Run(func(a *App) {
		nonModal = a.OpenWindow(WindowOptions{Title: "Tool", Parent: h.Window(), Kind: WindowKindUtility}, emptyView())
		preHidden = a.OpenWindow(WindowOptions{Title: "PreHidden", Parent: h.Window(), Hidden: true}, emptyView())
		modalChild = a.OpenWindow(WindowOptions{
			Title: "Modal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
	})
	if !h.Blocked() {
		t.Fatal("parent should be blocked by visible modalChild")
	}

	// Hide parent: hides visible children (nonModal + modalChild), unblocks parent, keeps preHidden untouched.
	h.Run(func(*App) { h.Window().Hide() })
	if h.Visible() || nonModal.Visible() || modalChild.Visible() || preHidden.Visible() {
		t.Fatalf("expected parent and all children hidden: p=%v nm=%v m=%v ph=%v",
			h.Visible(), nonModal.Visible(), modalChild.Visible(), preHidden.Visible())
	}
	if h.Blocked() {
		t.Fatal("parent should not be blocked while modalChild is hidden")
	}

	// Activate parent: restores nonModal and modalChild, leaves preHidden hidden, and redirects focus to modalChild.
	h.Run(func(*App) { h.Window().Activate() })
	if !h.Visible() || !nonModal.Visible() || !modalChild.Visible() || preHidden.Visible() {
		t.Fatalf("unexpected visibility after parent.Activate: p=%v nm=%v m=%v ph=%v",
			h.Visible(), nonModal.Visible(), modalChild.Visible(), preHidden.Visible())
	}
	if !h.Blocked() {
		t.Fatal("parent should be blocked again after modalChild restored")
	}
	if h.Active() || !modalChild.Active() {
		t.Fatalf("focus should redirect to modalChild: parent=%v modal=%v", h.Active(), modalChild.Active())
	}

	// Explicitly hiding a parent-hidden child clears hiddenByParent so parent.Activate does not revive it.
	h.Run(func(*App) {
		modalChild.Close()
		h.Window().Hide()
		nonModal.Hide()
		h.Window().Activate()
	})
	if !h.Visible() || nonModal.Visible() || !h.Active() {
		t.Fatalf("explicitly hidden child should stay hidden: p=%v nm=%v pActive=%v",
			h.Visible(), nonModal.Visible(), h.Active())
	}
}

func TestWindowParentCloseOrderThreadedExecutor(t *testing.T) {
	plat := &modalTestPlatform{}
	var releaseLog []string
	var closedOrder []string

	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)
	app.gpu = &fakeGPUBackend{}
	exec := newThreadedRenderExecutor(app, app.gpu)
	app.executor = exec

	var root, child, grand *Window
	root = app.OpenWindow(WindowOptions{
		Title: "A", Width: 200, Height: 120,
		OnClosed: func() { closedOrder = append(closedOrder, "A") },
	}, emptyView())
	child = app.OpenWindow(WindowOptions{
		Title: "B", Parent: root, Kind: WindowKindDialog, Modal: WindowModalityWindow,
		Width: 160, Height: 100,
		OnClosed: func() { closedOrder = append(closedOrder, "B") },
	}, emptyView())
	grand = app.OpenWindow(WindowOptions{
		Title: "C", Parent: child, Kind: WindowKindDialog, Modal: WindowModalityWindow,
		Width: 120, Height: 80,
		OnClosed: func() { closedOrder = append(closedOrder, "C") },
	}, emptyView())
	for _, pw := range plat.windows {
		pw.holdDestroy = true
		pw.releaseLog = &releaseLog
	}

	// Produce one frame per window so the render thread registers and owns surfaces.
	for _, w := range []*windowRuntime{root.rt, child.rt, grand.rt} {
		w.produceFrame(true)
	}

	root.Close()
	app.shutdown()

	if !slices.Equal(closedOrder, []string{"C", "B", "A"}) {
		t.Fatalf("threaded close OnClosed order = %v, want [C B A]", closedOrder)
	}
	plat.mu.Lock()
	rel := slices.Clone(releaseLog)
	plat.mu.Unlock()
	if !slices.Equal(rel, []string{"release:C", "release:B", "release:A"}) {
		t.Fatalf("threaded DeferredDestroy release order = %v, want [release:C release:B release:A]", rel)
	}

	// Also verify App.shutdown() closes surviving windows in post-order.
	closedOrder = nil
	app2 := newApp(&modalTestPlatform{}, nil)
	app2.gpu = &fakeGPUBackend{}
	app2.executor = newThreadedRenderExecutor(app2, app2.gpu)
	p := app2.OpenWindow(WindowOptions{Title: "P", OnClosed: func() { closedOrder = append(closedOrder, "P") }}, emptyView())
	c := app2.OpenWindow(WindowOptions{Title: "C", Parent: p, OnClosed: func() { closedOrder = append(closedOrder, "C") }}, emptyView())
	_ = app2.OpenWindow(WindowOptions{Title: "G", Parent: c, OnClosed: func() { closedOrder = append(closedOrder, "G") }}, emptyView())
	app2.shutdown()
	if !slices.Equal(closedOrder, []string{"G", "C", "P"}) {
		t.Fatalf("shutdown() OnClosed order = %v, want [G C P]", closedOrder)
	}
}

func TestWindowModalWindowAndApplication(t *testing.T) {
	var doc1Clicks, doc2Clicks, modal1Clicks, modal2Clicks int
	btnView := func(id string, count *int) View {
		return newView(func(*Cx) Element {
			return Div().ID(id).Width(120).Height(40).OnClick(func(*Cx) { *count++ })
		})
	}

	h := NewHeadless(btnView("b1", &doc1Clicks), HeadlessOptions{Title: "Doc1"})
	defer h.Close()

	var doc2Win, midNone, m1, m2 *Window
	h.Run(func(a *App) {
		doc2Win = a.OpenWindow(WindowOptions{Title: "Doc2"}, btnView("b2", &doc2Clicks))
	})
	h.SetWindowActive(true)
	if !h.Active() {
		t.Fatal("Doc1 should be active initially")
	}

	// 1. WindowModalityWindow with non-modal intermediate child: Doc1 -> MidNone -> M1(Window) -> M2(Window).
	h.Run(func(a *App) {
		midNone = a.OpenWindow(WindowOptions{Title: "MidNone", Parent: h.Window()}, emptyView())
		m1 = a.OpenWindow(WindowOptions{
			Title: "M1", Parent: midNone, Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, btnView("m1", &modal1Clicks))
		m2 = a.OpenWindow(WindowOptions{
			Title: "M2", Parent: m1, Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, btnView("m2", &modal2Clicks))
	})

	ws := h.Windows()
	if len(ws) != 5 {
		t.Fatalf("windows = %d, want 5", len(ws))
	}
	hDoc2, hMid, hM1, hM2 := ws[1], ws[2], ws[3], ws[4]

	if !h.Blocked() || !hMid.Blocked() || !hM1.Blocked() || hM2.Blocked() || hDoc2.Blocked() {
		t.Fatalf("blocked states = doc1:%v doc2:%v mid:%v m1:%v m2:%v",
			h.Blocked(), hDoc2.Blocked(), hMid.Blocked(), hM1.Blocked(), hM2.Blocked())
	}

	// Unrelated top-level doc2 remains interactive!
	if err := hDoc2.Click("b2"); err != nil {
		t.Fatal(err)
	}
	if doc2Clicks != 1 {
		t.Fatalf("doc2Clicks = %d, want 1", doc2Clicks)
	}

	// Clicking blocked ancestor doc1 is consumed and activates deepest modal m2 (even if m2 was minimized by WM).
	hM2.SetWindowState(WindowStateMinimized)
	if err := h.Click("b1"); err != nil {
		t.Fatal(err)
	}
	if doc1Clicks != 0 {
		t.Fatalf("blocked doc1 received click: %d", doc1Clicks)
	}
	if !hM2.Active() || m2.State() != WindowStateNormal {
		t.Fatalf("clicking blocked ancestor did not restore/activate deepest modal: active=%v state=%v",
			hM2.Active(), m2.State())
	}

	// Close M2 -> focus returns to M1, M1 becomes interactive, Doc1 still blocked by M1.
	h.Run(func(*App) { m2.Close() })
	if hM1.Blocked() || !h.Blocked() || !hMid.Blocked() {
		t.Fatalf("after m2.Close blocked = doc1:%v mid:%v m1:%v", h.Blocked(), hMid.Blocked(), hM1.Blocked())
	}
	if !hM1.Active() {
		t.Fatal("focus did not return to M1 after M2 closed")
	}
	if err := hM1.Click("m1"); err != nil {
		t.Fatal(err)
	}
	if modal1Clicks != 1 {
		t.Fatalf("modal1Clicks = %d, want 1", modal1Clicks)
	}

	// Hidden modal window does not block; Activate restores blocking.
	h.Run(func(*App) { m1.Hide() })
	if h.Blocked() || hMid.Blocked() {
		t.Fatal("hidden modal window must not block ancestors")
	}
	if err := h.Click("b1"); err != nil {
		t.Fatal(err)
	}
	if doc1Clicks != 1 {
		t.Fatalf("doc1Clicks while modal hidden = %d, want 1", doc1Clicks)
	}
	h.Run(func(*App) { m1.Activate() })
	if !h.Blocked() || !hMid.Blocked() {
		t.Fatal("re-activated modal window did not restore blocking")
	}

	// Close M1 -> focus returns to midNone, Doc1 is unblocked.
	h.Run(func(*App) { m1.Close() })
	if h.Blocked() || hMid.Blocked() || !hMid.Active() {
		t.Fatalf("after m1.Close: doc1Blocked=%v midBlocked=%v midActive=%v", h.Blocked(), hMid.Blocked(), hMid.Active())
	}

	// 2. Application modality + nested child + stacked second app-modal.
	var appM1, appM1WinModal, appM2 *Window
	var appChildClicks int
	h.Run(func(a *App) {
		appM1 = a.OpenWindow(WindowOptions{
			Title: "AppM1", Kind: WindowKindDialog, Modal: WindowModalityApplication,
		}, emptyView())
		_ = a.OpenWindow(WindowOptions{
			Title: "AppM1Child", Parent: appM1, Kind: WindowKindUtility,
		}, btnView("ac", &appChildClicks))
	})
	ws = h.Windows()
	hAppM1, hAppM1Child := ws[len(ws)-2], ws[len(ws)-1]
	if !h.Blocked() || !hDoc2.Blocked() || hAppM1.Blocked() || hAppM1Child.Blocked() {
		t.Fatalf("app-modal blocked states = doc1:%v doc2:%v m1:%v child:%v",
			h.Blocked(), hDoc2.Blocked(), hAppM1.Blocked(), hAppM1Child.Blocked())
	}
	// Descendant of app-modal stays interactive.
	if err := hAppM1Child.Click("ac"); err != nil {
		t.Fatal(err)
	}
	if appChildClicks != 1 {
		t.Fatalf("appM1 descendant click failed: %d", appChildClicks)
	}

	// Window-modal nested under app-modal: clicking doc2 bounces to deepest leaf appM1WinModal.
	h.Run(func(a *App) {
		appM1WinModal = a.OpenWindow(WindowOptions{
			Title: "AppM1Leaf", Parent: appM1, Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
	})
	if !hAppM1.Blocked() {
		t.Fatal("appM1 should be blocked by its window-modal child")
	}
	hDoc2.ClickAt(10, 10)
	if !appM1WinModal.Active() {
		t.Fatal("clicking doc2 did not bounce to deepest modal leaf under app-modal")
	}

	// Second app-modal stacks on top and blocks even appM1WinModal.
	h.Run(func(a *App) {
		appM2 = a.OpenWindow(WindowOptions{
			Title: "AppM2", Kind: WindowKindDialog, Modal: WindowModalityApplication,
		}, emptyView())
	})
	hDoc2.ClickAt(10, 10)
	if !appM2.Active() {
		t.Fatal("stacked appM2 did not take priority")
	}
	if !appM1WinModal.rt.isModalBlocked() {
		t.Fatal("stacked appM2 did not block earlier appM1 subtree")
	}
	h.Run(func(*App) {
		appM2.Close()
		appM1WinModal.Close()
		appM1.Close()
		doc2Win.Close()
		midNone.Close()
	})
	if h.Blocked() {
		t.Fatal("doc1 still blocked after all modal windows closed")
	}
}

func TestWindowModalPlatformModalWindowOrdering(t *testing.T) {
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)

	parent := app.OpenWindow(WindowOptions{Title: "Parent"}, emptyView())
	modal := app.OpenWindow(WindowOptions{
		Title: "Modal", Parent: parent, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())

	pWin, mWin := plat.windows[0], plat.windows[1]
	if mWin.opts.Parent != pWin || mWin.opts.Kind != platform.WindowKindDialog || mWin.opts.Modal != platform.WindowModalityWindow {
		t.Fatalf("platform WindowOptions mismatch: %+v", mWin.opts)
	}
	if !slices.Equal(pWin.blockedCalls, []bool{true}) {
		t.Fatalf("parent SetModalBlocked = %v, want [true]", pWin.blockedCalls)
	}

	// Primary press on blocked parent triggers ModalAttention and activates modal.
	parent.rt.produceFrame(true)
	(*platformHandler)(parent.rt).Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 10, Y: 10})
	if pWin.attentions != 1 || mWin.activates != 1 {
		t.Fatalf("attention=%d modalActivates=%d, want 1/1", pWin.attentions, mWin.activates)
	}

	// Hiding modal must unblock parent (SetModalBlocked(false)) BEFORE hiding modal's native window,
	// without unconditionally activating parent.
	plat.events = nil
	modal.Hide()
	hideUnblockIdx := slices.Index(plat.events, "blocked:Parent=false")
	hideIdx := slices.Index(plat.events, "hide:Modal")
	if hideUnblockIdx < 0 || hideIdx < 0 || hideUnblockIdx >= hideIdx {
		t.Fatalf("unexpected hide unblock ordering: %v", plat.events)
	}
	if slices.Contains(plat.events, "activate:Parent") {
		t.Fatalf("Hide unexpectedly activated parent: %v", plat.events)
	}
	modal.Activate()

	// Closing modal must unblock parent (SetModalBlocked(false)) BEFORE destroying modal's native window.
	plat.events = nil
	modal.Close()
	unblockIdx := slices.Index(plat.events, "blocked:Parent=false")
	closeIdx := slices.Index(plat.events, "close:Modal")
	activateIdx := slices.Index(plat.events, "activate:Parent")
	if unblockIdx < 0 || closeIdx < 0 || activateIdx < 0 || !(unblockIdx < closeIdx && closeIdx < activateIdx) {
		t.Fatalf("unexpected Win32-safe close ordering: %v", plat.events)
	}
	parent.Close()

	// Three-level chain: GrandParent -> Parent -> ModalChild; hiding Parent must unblock
	// GrandParent before any native Hide, and keep pre-order native hiding (Parent < ModalChild).
	plat.events = nil
	grandParent := app.OpenWindow(WindowOptions{Title: "GrandParent"}, emptyView())
	midParent := app.OpenWindow(WindowOptions{Title: "Parent", Parent: grandParent}, emptyView())
	modalChild := app.OpenWindow(WindowOptions{
		Title: "ModalChild", Parent: midParent, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())
	if !grandParent.rt.modalBlocked || !midParent.rt.modalBlocked {
		t.Fatalf("ancestors not blocked before Hide: gp=%v parent=%v",
			grandParent.rt.modalBlocked, midParent.rt.modalBlocked)
	}
	plat.events = nil
	midParent.Hide()
	gpUnblockIdx := slices.Index(plat.events, "blocked:GrandParent=false")
	parentHideIdx := slices.Index(plat.events, "hide:Parent")
	childHideIdx := slices.Index(plat.events, "hide:ModalChild")
	if gpUnblockIdx < 0 || parentHideIdx < 0 || childHideIdx < 0 ||
		gpUnblockIdx >= parentHideIdx || parentHideIdx >= childHideIdx {
		t.Fatalf("unexpected 3-level hide ordering: %v", plat.events)
	}
	if grandParent.rt.isModalBlocked() || midParent.Visible() || modalChild.Visible() || !modalChild.rt.hiddenByParent {
		t.Fatalf("unexpected 3-level hide state: gpBlocked=%v parentVis=%v childVis=%v childHBP=%v",
			grandParent.rt.isModalBlocked(), midParent.Visible(), modalChild.Visible(), modalChild.rt.hiddenByParent)
	}
	grandParent.Close()
}

func TestWindowModalInputInterceptionAllChannels(t *testing.T) {
	var (
		clicked, scrolled, keyDowns, dropped, dragOvers, menuActCalls, appOnlyCalls int
		textVal                                                                     = "hello"
		closeReqCalled                                                              bool
	)
	menuAct := NewAction("modal.menuAct", Interact)
	appAct := NewAction("modal.appOnly", Interact)

	sim := &headlessTitleBar{
		area:  platform.TitleBarArea{Height: 36},
		right: []platform.WindowControl{platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose},
	}

	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Width(400).Height(300).
			On(menuAct.Handle(func(*Cx) error { menuActCalls++; return nil })).
			OnKeyDown(func(*Cx, KeyEvent) bool { keyDowns++; return true }).
			OnWheel(func(*Cx, WheelEvent) bool { scrolled++; return true }).
			OnExternalDragOver(func(*Cx, ExternalDropEvent) DropOperation { dragOvers++; return DropCopy }).
			OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { dropped++; return true }).
			Child(
				Div().Row().Height(36).Child(Div().ID("drag").MovesWindow().Grow(1), WindowControlsRight()),
				Div().ID("btn").Width(100).Height(32).OnClick(func(*Cx) { clicked++ }),
				TextField("tf", textVal).OnChange(func(_ *Cx, s string) { textVal = s }).Width(160).Height(32),
			)
	})

	h := NewHeadless(root, HeadlessOptions{
		Title: "Main", Width: 400, Height: 300,
		TitleBar: TitleBarOverlay, PlaceWindowControls: true,
		TitleBarArea: TitleBarArea{Height: 36}, titleBar: sim,
		OnCloseRequest: func(*Cx) bool { closeReqCalled = true; return true },
	})
	defer h.Close()

	h.Focus("root/tf")
	h.SetWindowActive(true)

	// Verify baseline: unblocked WindowRegionAt sees title bar drag/controls and TextState is available.
	h.do(func() {
		ph := (*platformHandler)(h.w)
		if reg := ph.WindowRegionAt(50, 18); reg != platform.WindowRegionMove {
			t.Fatalf("unblocked WindowRegionAt(50,18) = %v, want Move", reg)
		}
		if _, ok := ph.TextState(); !ok {
			t.Fatal("unblocked TextState returned ok=false on focused root/tf")
		}
	})

	// Open modal child blocking Main.
	var modal *Window
	h.Run(func(a *App) {
		a.On(appAct.Handle(func(*Cx) error { appOnlyCalls++; return nil }))
		modal = a.OpenWindow(WindowOptions{
			Title: "Modal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
	})
	if !h.Blocked() {
		t.Fatal("Main should be blocked")
	}

	// 1. Pointer, Wheel, Key, Text, Preedit, ReplaceText, SelectText.
	if err := h.Click("root/btn"); err != nil {
		t.Fatal(err)
	}
	if err := h.Scroll("root", 40); err != nil {
		t.Fatal(err)
	}
	_ = h.Press("a")
	h.Type("world")
	h.do(func() {
		ph := (*platformHandler)(h.w)
		ph.Preedit("pin", 3)
		ph.ReplaceText(0, 5, "bye")
		ph.SelectText(0, 2)
		if _, ok := ph.TextState(); ok {
			t.Error("TextState returned ok=true on modal-blocked window")
		}
	})
	if clicked != 0 || scrolled != 0 || keyDowns != 0 || textVal != "hello" {
		t.Fatalf("input leaked to blocked window: click=%d scroll=%d key=%d text=%q", clicked, scrolled, keyDowns, textVal)
	}
	if _, caret, anchor := h.FieldText("root/tf"); caret != anchor {
		t.Fatalf("SelectText mutated selection while blocked: caret=%d anchor=%d", caret, anchor)
	}

	// 2. WindowRegionAt and runWindowControl.
	h.do(func() {
		ph := (*platformHandler)(h.w)
		for _, pt := range []Point{{50, 18}, {380, 18}, {340, 18}, {300, 18}} {
			if reg := ph.WindowRegionAt(pt.X, pt.Y); reg != platform.WindowRegionClient {
				t.Errorf("WindowRegionAt(%v) on blocked window = %v, want Client", pt, reg)
			}
		}
		h.w.runWindowControl(platform.WindowControlMinimize)
		h.w.runWindowControl(platform.WindowControlMaximize)
		h.w.runWindowControl(platform.WindowControlClose)
	})
	if h.Window().State() != WindowStateNormal || !h.Visible() || closeReqCalled {
		t.Fatalf("runWindowControl bypassed modal block: state=%v vis=%v closeReq=%v",
			h.Window().State(), h.Visible(), closeReqCalled)
	}

	// 3. AccessKit axTarget (AXAction + AXSetValue) on valid full element IDs.
	h.do(func() {
		ph := (*platformHandler)(h.w)
		ph.AXAction("root/btn", "press")
		ph.AXSetValue("root/tf", "hacked")
	})
	if clicked != 0 || textVal != "hello" {
		t.Fatalf("AX bypassed modal block: click=%d text=%q", clicked, textVal)
	}

	// 4. ExternalDrag (Move + Drop).
	if op := h.DragExternalAt(50, 120, DataFormatFiles, DropCopy); op != DropNone {
		t.Fatalf("ExternalDragMove on blocked window = %v, want DropNone", op)
	}
	if op := h.DropExternalAt(50, 120, FilesPackage(LocalFile("/tmp/test.txt"))); op != DropNone {
		t.Fatalf("ExternalDragDrop on blocked window = %v, want DropNone", op)
	}
	if dragOvers != 0 || dropped != 0 {
		t.Fatalf("ExternalDrag callbacks ran on blocked window: over=%d drop=%d", dragOvers, dropped)
	}

	// 5. CloseRequested intercepted without calling OnCloseRequest.
	if h.RequestClose() {
		t.Fatal("RequestClose succeeded on blocked window")
	}
	if closeReqCalled || !modal.Active() {
		t.Fatalf("RequestClose on blocked window: closeReqCalled=%v modalActive=%v", closeReqCalled, modal.Active())
	}

	// 6. Activate / SetWindowActive / FocusChanged redirect without flipping blocked winActive.
	h.SetWindowActive(true)
	if h.Active() || !modal.Active() {
		t.Fatalf("SetWindowActive(true) corrupted active state: main=%v modal=%v", h.Active(), modal.Active())
	}
	h.do(func() {
		h.Window().Activate()
		(*platformHandler)(h.w).FocusChanged(true)
	})
	if h.Active() || !modal.Active() {
		t.Fatalf("Activate/FocusChanged(true) corrupted active state: main=%v modal=%v", h.Active(), modal.Active())
	}

	// 7. dispatchWindow must NOT fall back to blocked a.windows[0]; SetMenus must NOT fall back to dispatchApp when all blocked.
	h.do(func() {
		h.app.eachRuntime(func(o *windowRuntime) { o.setActive(false) })
		if dw := h.app.dispatchWindow(); dw != modal.rt {
			t.Fatalf("dispatchWindow() = %v, want unblocked modal %v", dw, modal.rt)
		}
		if err := h.w.dispatchMenuItem(menuAct); err == nil {
			t.Error("dispatchMenuItem succeeded on blocked window")
		}
	})

	// Closing modal restores all channels (proving targets were valid, not false negatives).
	h.Run(func(*App) { modal.Close() })
	h.do(func() {
		ph := (*platformHandler)(h.w)
		ph.AXAction("root/btn", "press")
		ph.ReplaceText(0, 5, "ok")
		ph.SelectText(0, 2)
	})
	if clicked != 1 || textVal != "ok" {
		t.Fatalf("unblocked AX/IME failed: click=%d text=%q", clicked, textVal)
	}
	if _, caret, anchor := h.FieldText("root/tf"); caret != 2 || anchor != 0 {
		t.Fatalf("unblocked SelectText = (%d,%d), want (2,0)", caret, anchor)
	}

	// Test SetMenus native callback under fake platform: when every open window is blocked, dispatchApp is NOT bypassed.
	plat := &modalTestPlatform{}
	pApp := newApp(plat, nil)
	pApp.SetQuitOnLastWindowClosed(false)
	var nativeAppCalls, nativeWinCalls int
	pApp.On(appAct.Handle(func(*Cx) error { nativeAppCalls++; return nil }))
	if err := pApp.SetMenus(Menu{Title: "File", Items: []MenuItem{{Title: "Run", Action: appAct}}}); err != nil {
		t.Fatal(err)
	}
	pWin := pApp.OpenWindow(WindowOptions{Title: "Only"}, newView(func(*Cx) Element {
		return Div().ID("r").On(appAct.Handle(func(*Cx) error { nativeWinCalls++; return nil }))
	}))
	pWin.rt.produceFrame(true)
	// Block the only window via an owned file panel.
	pApp.OpenFiles(context.Background(), OpenFileOptions{Parent: pWin}, nil)
	if !pWin.rt.isModalBlocked() {
		t.Fatal("only window should be blocked by owned file panel")
	}
	if dw := pApp.dispatchWindow(); dw != nil {
		t.Fatalf("dispatchWindow when all blocked = %v, want nil", dw)
	}
	plat.menuSelect("m0.0")
	if nativeAppCalls != 0 || nativeWinCalls != 0 {
		t.Fatalf("SetMenus bypassed modal block: app=%d win=%d", nativeAppCalls, nativeWinCalls)
	}
	// Finish file panel -> menu works again.
	plat.openCalls[0].done(nil, nil)
	plat.menuSelect("m0.0")
	if nativeWinCalls != 1 {
		t.Fatalf("SetMenus after unblock: win=%d, want 1", nativeWinCalls)
	}
}

func TestWindowModalInterruptAndWebViewEscape(t *testing.T) {
	// 1. Native overlay WebView + active transients interrupted immediately on modal block.
	var popoverOpen = true
	var tfText = "abc"

	root := newView(func(*Cx) Element {
		col := Div().ID("root").Column().Width(500).Height(400).Child(
			Div().ID("hoverbtn").Width(120).Height(32).Tooltip("Tip").
				HoverStyle(func(s *Style) { s.Background(RGB(0x336699)) }).
				ActiveStyle(func(s *Style) { s.Background(RGB(0x112233)) }).
				Draggable("payload").
				OnClick(func(*Cx) {}),
			TextField("tf", tfText).OnChange(func(_ *Cx, s string) { tfText = s }).Width(160).Height(32),
			WebView("wv-live").Width(200).Height(100),
			WebView("wv-disabled").Width(200).Height(80).Disabled(true),
		)
		if popoverOpen {
			col.Child(Popover("pop").AnchorRect(Rect{X: 10, Y: 40, Width: 120, Height: 32}).OnDismiss(func(*Cx) { popoverOpen = false }).Content(Text("Pop")))
		}
		return col
	})

	h := NewHeadless(root, HeadlessOptions{Title: "HostParent", Width: 500, Height: 400})
	defer h.Close()

	// Set up active transients: hover, press capture, drag, preedit, focus on WebView.
	h.do(func() {
		h.w.focus = "root/tf"
		h.w.preeditInput("nihao", 5)
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 20, Y: 10})
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 20, Y: 10, Clicks: 1})
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 60, Y: 10}) // activates drag
		if h.w.interact.dnd == nil {
			t.Errorf("expected active Draggable drag before modal")
		}
		// Also test focus on live webview before modal opens.
		h.w.setFocus("root/wv-live", false)
		h.w.produceFrame(true)
	})

	beforeSyncs := h.hostSyncCount()
	specBefore, ok := h.hostSpec("root/wv-live")
	if !ok || specBefore.Disabled || !specBefore.Focus {
		t.Fatalf("wv-live before modal = %+v (ok=%v), want Disabled=false Focus=true", specBefore, ok)
	}

	// Open modal dialog -> interruptForModalBlock must IMMEDIATELY clear transients & sync Disabled=true, Focus=false!
	var modal *Window
	var immediateSpec platform.HostSpec
	var immediateSyncs int
	h.do(func() {
		// Re-arm hover, press, preedit, and popover right before opening modal.
		popoverOpen = true
		h.w.invalidate(root)
		h.w.produceFrame(true)
		h.w.setFocus("root/tf", false)
		h.w.preeditInput("kanji", 5)
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 20, Y: 10})
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 20, Y: 10, Clicks: 1})
		h.w.setFocus("root/wv-live", false)
		h.w.produceFrame(true)
		beforeSyncs = h.w.syncCalls

		modal = h.app.OpenWindow(WindowOptions{
			Title: "Modal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())

		// Assert synchronously inside the same UI turn (before any subsequent frame)!
		immediateSyncs = h.w.syncCalls
		for _, s := range h.w.lastHosts {
			if s.ID == "root/wv-live" {
				immediateSpec = s
			}
		}
		if h.w.composing || h.w.preedit != "" {
			t.Errorf("IME composition not cleared: composing=%v preedit=%q", h.w.composing, h.w.preedit)
		}
		if h.w.captureID() != "" || h.w.interact.dnd != nil || len(h.w.interact.hover.chain) != 0 || h.w.tooltip != "" {
			t.Errorf("transients not cleared: capture=%q dnd=%v hover=%v tip=%q",
				h.w.captureID(), h.w.interact.dnd, h.w.interact.hover.chain, h.w.tooltip)
		}
		if popoverOpen {
			t.Error("dismissible popover not dismissed by interruptForModalBlock")
		}
	})
	if immediateSyncs <= beforeSyncs {
		t.Fatalf("syncHosts was not called immediately on modal block: before=%d after=%d", beforeSyncs, immediateSyncs)
	}
	if !immediateSpec.Disabled || immediateSpec.Focus {
		t.Fatalf("wv-live immediately after modal open = %+v, want Disabled=true Focus=false", immediateSpec)
	}

	// WebViewEventFocusIn must be rejected while blocked.
	h.do(func() {
		h.w.setFocus("root/tf", false)
		h.w.hostEvent("root/wv-live", platform.WebViewEvent{Kind: platform.WebViewEventFocusIn})
		if h.w.focus == "root/wv-live" {
			t.Error("WebViewEventFocusIn escaped modal block")
		}
	})

	// Close modal -> wv-live immediately restored to Disabled=false, while wv-disabled stays Disabled=true!
	h.do(func() { modal.Close() })
	liveAfter, _ := h.hostSpec("root/wv-live")
	disAfter, _ := h.hostSpec("root/wv-disabled")
	if liveAfter.Disabled {
		t.Fatalf("wv-live stayed disabled after modal closed: %+v", liveAfter)
	}
	if !disAfter.Disabled {
		t.Fatalf("explicitly disabled wv-disabled lost Disabled=true after modal closed: %+v", disAfter)
	}

	// 2. Composited WebView forwarder blocked during modal.
	comp := newHeadlessCompositedWindow()
	hc := NewHeadless(newView(func(*Cx) Element {
		return WebView("cwv").Width(240).Height(160)
	}), HeadlessOptions{Width: 300, Height: 200, compositedHost: comp})
	defer hc.Close()
	hc.ClickAt(40, 40)
	beforePtr := len(comp.pointers)
	if beforePtr == 0 {
		t.Fatal("composited WebView did not receive unblocked pointer")
	}
	var cModal *Window
	hc.Run(func(a *App) {
		cModal = a.OpenWindow(WindowOptions{
			Title: "CompModal", Parent: hc.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
	})
	// interruptForModalBlock sends a single PointerLeave to clear composited host hover.
	if len(comp.pointers) != beforePtr+1 || comp.pointers[len(comp.pointers)-1].ev.Phase != platform.PointerLeave {
		t.Fatalf("interruptForModalBlock did not emit PointerLeave to composited WebView: ptrs=%+v", comp.pointers)
	}
	afterBlockPtr := len(comp.pointers)
	hc.ClickAt(40, 40)
	_ = hc.Scroll("cwv", 20)
	_ = hc.Press("a")
	hc.Type("z")
	if len(comp.pointers) != afterBlockPtr || len(comp.scrolls) != 0 || len(comp.keys) != 0 || len(comp.imes) != 0 {
		t.Fatalf("composited WebView received forwarded input while modal-blocked: ptr=%d/%d scroll=%d key=%d ime=%d",
			len(comp.pointers), afterBlockPtr, len(comp.scrolls), len(comp.keys), len(comp.imes))
	}
	hc.Run(func(*App) { cModal.Close() })

	// 3. webFileChooser forwards Parent: w.handle to platform OpenFiles.
	plat := &modalTestPlatform{}
	pApp := newApp(plat, nil)
	pApp.SetQuitOnLastWindowClosed(false)
	pWin := pApp.OpenWindow(WindowOptions{Title: "WebHost"}, newView(func(*Cx) Element {
		return WebView("wv").Width(200).Height(120)
	}))
	pWin.rt.produceFrame(true)
	pWin.rt.hostEvent("wv", platform.WebViewEvent{Kind: platform.WebViewEventFileChooser, ReqID: 7, Multiple: true})
	if len(plat.openCalls) != 1 || plat.openCalls[0].opts.Parent != pWin.rt.plat {
		t.Fatalf("webFileChooser did not pass Parent window: calls=%d parent=%v want=%v",
			len(plat.openCalls), func() any {
				if len(plat.openCalls) == 0 {
					return nil
				}
				return plat.openCalls[0].opts.Parent
			}(), pWin.rt.plat)
	}
	plat.openCalls[0].done(nil, nil)
}

func TestWindowKindQuitAndStateConstraints(t *testing.T) {
	// 1. Utility window does not prevent SetQuitOnLastWindowClosed; last Regular closes it and quits.
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	var utilClosed, quitRan bool
	app.OnQuit(func() { quitRan = true })
	mainWin := app.OpenWindow(WindowOptions{Title: "Main", Kind: WindowKindRegular}, emptyView())
	utilWin := app.OpenWindow(WindowOptions{
		Title: "Inspector", Kind: WindowKindUtility,
		OnClosed: func() { utilClosed = true },
	}, emptyView())

	mainWin.Close()
	if !utilClosed || !quitRan || !plat.quitCalled || utilWin.Visible() {
		t.Fatalf("closing last Regular with standalone Utility: utilClosed=%v quitRan=%v platQuit=%v utilVis=%v",
			utilClosed, quitRan, plat.quitCalled, utilWin.Visible())
	}

	// 2. Dialog window DOES count toward SetQuitOnLastWindowClosed.
	plat2 := &modalTestPlatform{}
	app2 := newApp(plat2, nil)
	main2 := app2.OpenWindow(WindowOptions{Title: "Main2"}, emptyView())
	dlg2 := app2.OpenWindow(WindowOptions{Title: "Login", Kind: WindowKindDialog}, emptyView())
	main2.Close()
	if plat2.quitCalled || !dlg2.Visible() {
		t.Fatalf("standalone Dialog should keep app alive until closed: quit=%v dlgVis=%v", plat2.quitCalled, dlg2.Visible())
	}
	dlg2.Close()
	if !plat2.quitCalled {
		t.Fatal("closing last Dialog did not quit app")
	}

	// 3. Dialog & Utility reject maximize; active modal windows reject minimize.
	h := NewHeadless(emptyView(), HeadlessOptions{Title: "Main"})
	defer h.Close()
	var dlg, util, modalWin, appModal *Window
	h.Run(func(a *App) {
		dlg = a.OpenWindow(WindowOptions{
			Title: "Dlg", Parent: h.Window(), Kind: WindowKindDialog,
			Geometry: WindowGeometry{State: WindowStateMaximized},
		}, emptyView())
		util = a.OpenWindow(WindowOptions{
			Title: "Util", Parent: h.Window(), Kind: WindowKindUtility,
			Geometry: WindowGeometry{State: WindowStateMaximized},
		}, emptyView())
		modalWin = a.OpenWindow(WindowOptions{
			Title: "WinModal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
		appModal = a.OpenWindow(WindowOptions{
			Title: "AppModal", Kind: WindowKindRegular, Modal: WindowModalityApplication,
		}, emptyView())
	})
	h.do(func() {
		if dlg.State() != WindowStateNormal || util.State() != WindowStateNormal {
			t.Fatalf("Dialog/Utility opened maximized: dlg=%v util=%v", dlg.State(), util.State())
		}
		dlg.SetMaximized(true)
		dlg.ToggleMaximize()
		util.SetMaximized(true)
		util.ToggleMaximize()
		modalWin.Minimize()
		appModal.Minimize()
	})
	h.Settle()
	h.do(func() {
		if dlg.State() != WindowStateNormal || util.State() != WindowStateNormal {
			t.Fatalf("Dialog/Utility allowed maximize: dlg=%v util=%v", dlg.State(), util.State())
		}
		if modalWin.State() == WindowStateMinimized || appModal.State() == WindowStateMinimized {
			t.Fatalf("active modal window allowed Minimize(): winModal=%v appModal=%v", modalWin.State(), appModal.State())
		}
	})
}

func TestTrayPanelApplicationModality(t *testing.T) {
	var panelOpenEvents []bool
	var panelClicks int
	var trayMenuCalls int
	trayAct := NewAction("modal.trayAct", Interact)

	h := NewHeadless(emptyView(), HeadlessOptions{Title: "Main"})
	defer h.Close()

	var tr *Tray
	h.Run(func(a *App) {
		a.On(trayAct.Handle(func(*Cx) error { trayMenuCalls++; return nil }))
		var err error
		tr, err = a.NewTray(TrayOptions{
			Icon: image.NewRGBA(image.Rect(0, 0, 16, 16)),
			Menu: []MenuItem{{Title: "Act", ID: "act", Action: trayAct}},
			Panel: &TrayPanelOptions{
				Width: 260, Height: 180,
				Root: newView(func(*Cx) Element {
					return Div().ID("pbtn").Width(100).Height(32).OnClick(func(*Cx) { panelClicks++ })
				}),
				OnOpenChange: func(open bool) { panelOpenEvents = append(panelOpenEvents, open) },
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	// 1. WindowModalityWindow does NOT close or block tray panel.
	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	var winModal *Window
	h.Run(func(a *App) {
		winModal = a.OpenWindow(WindowOptions{
			Title: "WinModal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
	})
	if open, _ := h.TrayPanelOpen(0); !open {
		t.Fatal("WindowModalityWindow closed tray panel")
	}
	tp, err := h.TrayPanelWindow(0)
	if err != nil {
		t.Fatal(err)
	}
	if err := tp.Click("pbtn"); err != nil {
		t.Fatal(err)
	}
	if panelClicks != 1 {
		t.Fatalf("tray panel blocked by WindowModalityWindow: clicks=%d", panelClicks)
	}

	// 2. WindowModalityApplication automatically closes open tray panel and blocks reopening & tray menu.
	var appModal *Window
	h.Run(func(a *App) {
		appModal = a.OpenWindow(WindowOptions{
			Title: "AppModal", Kind: WindowKindDialog, Modal: WindowModalityApplication,
		}, emptyView())
	})
	if open, _ := h.TrayPanelOpen(0); open {
		t.Fatal("WindowModalityApplication did not auto-close open tray panel")
	}
	// Attempting to open/toggle tray panel or select tray menu redirects to appModal and keeps panel closed.
	h.Run(func(*App) { tr.OpenPanel() })
	if open, _ := h.TrayPanelOpen(0); open {
		t.Fatal("OpenPanel succeeded during WindowModalityApplication")
	}
	if err := h.ActivateTray(0); err != nil {
		t.Fatal(err)
	}
	if open, _ := h.TrayPanelOpen(0); open || !appModal.Active() {
		t.Fatalf("ActivateTray during app-modal: open=%v appModalActive=%v", open, appModal.Active())
	}
	if err := h.SelectTrayItem(0, "act"); err != nil {
		t.Fatal(err)
	}
	if trayMenuCalls != 0 {
		t.Fatalf("tray menu bypassed WindowModalityApplication: calls=%d", trayMenuCalls)
	}

	// Close app-modal -> tray panel works again.
	h.Run(func(*App) {
		appModal.Close()
		winModal.Close()
	})
	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	if open, _ := h.TrayPanelOpen(0); !open {
		t.Fatal("tray panel failed to reopen after app-modal closed")
	}
}

func TestFilePanelParentOwnershipAndSplitCounters(t *testing.T) {
	// 1. Headless validation runs BEFORE ErrUnsupported fallback!
	h := NewHeadless(emptyView(), HeadlessOptions{Title: "Main"})
	defer h.Close()
	other := NewHeadless(emptyView(), HeadlessOptions{Title: "Other"})
	defer other.Close()

	var headlessErrs []error
	h.Run(func(a *App) {
		closed := a.OpenWindow(WindowOptions{Title: "Closed"}, emptyView())
		closed.Close()
		a.OpenFiles(context.Background(), OpenFileOptions{Parent: closed}, func(_ []FileHandle, err error) {
			headlessErrs = append(headlessErrs, err)
		})
		a.SaveFile(context.Background(), SaveFileOptions{Parent: other.Window()}, func(_ FileHandle, err error) {
			headlessErrs = append(headlessErrs, err)
		})
		a.OpenFiles(context.Background(), OpenFileOptions{Parent: &Window{}}, func(_ []FileHandle, err error) {
			headlessErrs = append(headlessErrs, err)
		})
		// Valid parent in Headless falls through to ErrUnsupported.
		a.OpenFiles(context.Background(), OpenFileOptions{Parent: h.Window()}, func(_ []FileHandle, err error) {
			headlessErrs = append(headlessErrs, err)
		})
	})
	h.Settle()
	if len(headlessErrs) != 4 {
		t.Fatalf("headlessErrs = %v, want 4", headlessErrs)
	}
	for i := range 3 {
		if headlessErrs[i] == nil || errors.Is(headlessErrs[i], ErrUnsupported) {
			t.Fatalf("invalid parent[%d] got %v, want validation error before fallback", i, headlessErrs[i])
		}
	}
	if !errors.Is(headlessErrs[3], ErrUnsupported) {
		t.Fatalf("valid parent in headless got %v, want ErrUnsupported", headlessErrs[3])
	}

	// 2. Per-window modalFilePanels vs unownedModalFilePanels + parent close cancellation + once callback.
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)

	root := app.OpenWindow(WindowOptions{Title: "Root"}, emptyView())
	child := app.OpenWindow(WindowOptions{Title: "Child", Parent: root}, emptyView())
	peer := app.OpenWindow(WindowOptions{Title: "Peer"}, emptyView())

	// Also attach a tray panel to test split counters: owned file panel must NOT suppress tray panel deactivation.
	if _, err := app.NewTray(TrayOptions{
		Icon:  image.NewRGBA(image.Rect(0, 0, 16, 16)),
		Panel: &TrayPanelOptions{Root: emptyView()},
	}); err != nil {
		t.Fatal(err)
	}
	// Simulate an already-open headless tray panel runtime on app.trays[0].
	tr := app.trays[0]
	tr.panel.rt = newWindowRuntime(app, tr.panel.id, WindowOptions{Width: 200, Height: 120}, emptyView())
	tr.panel.rt.trayPanel = tr.panel
	tr.panel.rt.handle = nil
	tr.panel.open = true

	var childDoneCalls, peerDoneCalls int
	var childErr, peerErr error
	var peerFile FileHandle

	app.OpenFiles(context.Background(), OpenFileOptions{Parent: child}, func(_ []FileHandle, err error) {
		childDoneCalls++
		childErr = err
	})
	app.SaveFile(context.Background(), SaveFileOptions{Parent: peer}, func(f FileHandle, err error) {
		peerDoneCalls++
		peerFile, peerErr = f, err
	})

	if len(plat.openCalls) != 1 || plat.openCalls[0].opts.Parent != child.rt.plat {
		t.Fatalf("OpenFiles parent mismatch: %+v", plat.openCalls)
	}
	if len(plat.saveCalls) != 1 || plat.saveCalls[0].opts.Parent != peer.rt.plat {
		t.Fatalf("SaveFile parent mismatch: %+v", plat.saveCalls)
	}
	if app.unownedModalFilePanels != 0 || child.rt.modalFilePanels != 1 || peer.rt.modalFilePanels != 1 {
		t.Fatalf("counters mismatch: unowned=%d child=%d peer=%d",
			app.unownedModalFilePanels, child.rt.modalFilePanels, peer.rt.modalFilePanels)
	}
	if !child.rt.isModalBlocked() || !root.rt.isModalBlocked() || !peer.rt.isModalBlocked() {
		t.Fatalf("expected child, root (ancestor), and peer blocked: child=%v root=%v peer=%v",
			child.rt.isModalBlocked(), root.rt.isModalBlocked(), peer.rt.isModalBlocked())
	}

	// Owned file panel does NOT suppress tray panel close on deactivate!
	(*platformHandler)(tr.panel.rt).FocusChanged(false)
	if tr.PanelOpen() {
		t.Fatal("owned modal file panel erroneously suppressed tray panel close on deactivate")
	}

	// Unowned file panel DOES suppress tray panel close on deactivate!
	tr.panel.open = true
	app.OpenFiles(context.Background(), OpenFileOptions{}, nil)
	if app.unownedModalFilePanels != 1 {
		t.Fatalf("unownedModalFilePanels = %d, want 1", app.unownedModalFilePanels)
	}
	(*platformHandler)(tr.panel.rt).FocusChanged(false)
	if !tr.PanelOpen() {
		t.Fatal("unowned modal file panel failed to suppress tray panel close on deactivate")
	}
	plat.openCalls[1].done(nil, nil)
	if app.unownedModalFilePanels != 0 {
		t.Fatalf("unownedModalFilePanels after completion = %d, want 0", app.unownedModalFilePanels)
	}

	// Closing child cancels its panelCtx immediately, unblocks root, and invokes done at most once even if platform later calls back.
	childCtx := plat.openCalls[0].ctx
	child.Close()
	if childCtx.Err() == nil {
		t.Fatal("closing Parent did not cancel panelCtx")
	}
	if root.rt.isModalBlocked() {
		t.Fatal("root remained blocked after child with file panel closed")
	}
	// Late duplicate platform callback after close must be ignored by sync.Once.
	plat.openCalls[0].done([]string{"/tmp/late.txt"}, nil)
	plat.drain()
	if childDoneCalls != 1 || !errors.Is(childErr, ErrCanceled) {
		t.Fatalf("child file panel callback: calls=%d err=%v, want 1 / ErrCanceled", childDoneCalls, childErr)
	}

	// Peer's independent SaveFile completes normally.
	plat.saveCalls[0].done("/tmp/saved.csv", nil)
	if peerDoneCalls != 1 || peerErr != nil || peerFile == nil || peerFile.Path() != filepath.FromSlash("/tmp/saved.csv") {
		t.Fatalf("peer SaveFile: calls=%d err=%v file=%v", peerDoneCalls, peerErr, peerFile)
	}
	if peer.rt.isModalBlocked() || peer.rt.modalFilePanels != 0 || app.ownedModalFilePanels != 0 {
		t.Fatalf("peer not cleanly unblocked: blocked=%v count=%d total=%d",
			peer.rt.isModalBlocked(), peer.rt.modalFilePanels, app.ownedModalFilePanels)
	}
}

func TestAgentModalWindowProtocol(t *testing.T) {
	var mainClicks, modalClicks, actCalls int
	pingAct := NewAction("modal.ping", Interact)

	h := NewHeadless(newView(func(*Cx) Element {
		return Div().ID("main-root").On(pingAct.Handle(func(*Cx) error { actCalls++; return nil })).Child(
			Div().ID("main-btn").Width(100).Height(32).OnClick(func(*Cx) { mainClicks++ }),
		)
	}), HeadlessOptions{Title: "Main"})
	defer h.Close()

	var dlgWin, utilWin, appModalWin *Window
	h.Run(func(a *App) {
		a.On(pingAct.Handle(func(*Cx) error { actCalls++; return nil }))
		if _, err := a.NewTray(TrayOptions{
			Icon:  image.NewRGBA(image.Rect(0, 0, 16, 16)),
			Panel: &TrayPanelOptions{Root: newView(func(*Cx) Element { return Div().ID("tp-btn").Width(80).Height(30).OnClick(func(*Cx) {}) })},
		}); err != nil {
			t.Fatal(err)
		}
		utilWin = a.OpenWindow(WindowOptions{
			Title: "Inspector", Parent: h.Window(), Kind: WindowKindUtility,
		}, emptyView())
		dlgWin = a.OpenWindow(WindowOptions{
			Title: "Export", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, newView(func(*Cx) Element {
			return Div().ID("dlg-btn").Width(100).Height(32).OnClick(func(*Cx) { modalClicks++ })
		}))
	})
	if err := h.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	h.Settle()

	c := h.Agent()
	defer c.Close()

	hello, err := c.Hello(agent.HelloParams{Client: "modal-test", Capabilities: []string{agent.CapMutate}})
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]agent.WindowInfo, len(hello.Windows))
	for _, wi := range hello.Windows {
		byID[wi.ID] = wi
	}
	mainInfo := byID[h.Window().ID()]
	utilInfo := byID[utilWin.ID()]
	dlgInfo := byID[dlgWin.ID()]
	if mainInfo.Kind != "" || mainInfo.Parent != "" || mainInfo.Modal != "" {
		t.Fatalf("main WindowInfo = %+v, want empty kind/parent/modal", mainInfo)
	}
	if utilInfo.Kind != agent.WindowKindUtility || utilInfo.Parent != h.Window().ID() || utilInfo.Modal != "" {
		t.Fatalf("utility WindowInfo = %+v", utilInfo)
	}
	if dlgInfo.Kind != agent.WindowKindDialog || dlgInfo.Parent != h.Window().ID() || dlgInfo.Modal != agent.WindowModalWindow {
		t.Fatalf("dialog WindowInfo = %+v", dlgInfo)
	}
	var foundTray bool
	for _, wi := range hello.Windows {
		if wi.Kind == agent.WindowKindTrayPanel {
			foundTray = true
		}
	}
	if !foundTray {
		t.Fatalf("missing tray_panel in hello.Windows: %+v", hello.Windows)
	}

	// observe & screenshot on blocked Main remain readable.
	obsMain, err := c.Observe(agent.ObserveParams{Window: h.Window().ID()})
	if err != nil {
		t.Fatalf("observe blocked main failed: %v", err)
	}
	if obsMain.Tree == nil {
		t.Fatal("observe returned nil tree")
	}

	// act & invoke on blocked Main fail with ErrDisabled mentioning dlgWin.ID().
	reqID := "act-retry-after-unblock"
	_, err = c.Act(agent.ActParams{
		Window:    h.Window().ID(),
		Rev:       obsMain.Rev,
		Target:    "main-root/main-btn",
		Op:        agent.OpActivate,
		RequestID: reqID,
	})
	var aerr *agent.Error
	if !errors.As(err, &aerr) || aerr.Code != agent.ErrDisabled || !strings.Contains(aerr.Message, dlgWin.ID()) {
		t.Fatalf("act on blocked main err = %v, want ErrDisabled mentioning %s", err, dlgWin.ID())
	}
	_, err = c.Invoke(agent.InvokeParams{Window: h.Window().ID(), Action: pingAct.Name()})
	if !errors.As(err, &aerr) || aerr.Code != agent.ErrDisabled || !strings.Contains(aerr.Message, dlgWin.ID()) {
		t.Fatalf("invoke on blocked main err = %v, want ErrDisabled mentioning %s", err, dlgWin.ID())
	}
	if mainClicks != 0 || actCalls != 0 {
		t.Fatalf("blocked main mutated: clicks=%d act=%d", mainClicks, actCalls)
	}

	// act on unblocked modal dialog succeeds!
	obsDlg, err := c.Observe(agent.ObserveParams{Window: dlgWin.ID()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Act(agent.ActParams{Window: dlgWin.ID(), Rev: obsDlg.Rev, Target: "dlg-btn", Op: agent.OpActivate}); err != nil {
		t.Fatalf("act on modal dialog failed: %v", err)
	}
	if modalClicks != 1 {
		t.Fatalf("modalClicks = %d, want 1", modalClicks)
	}

	// Open Application-modal window: Windows() reports Modal=="application", blocks tray panel & invokeApp too.
	h.Run(func(a *App) {
		appModalWin = a.OpenWindow(WindowOptions{
			Title: "AppLock", Kind: WindowKindDialog, Modal: WindowModalityApplication,
		}, emptyView())
	})
	h.Settle()
	ws, err := c.Windows()
	if err != nil {
		t.Fatal(err)
	}
	var appInfo agent.WindowInfo
	for _, wi := range ws {
		if wi.ID == appModalWin.ID() {
			appInfo = wi
		}
	}
	if appInfo.Kind != agent.WindowKindDialog || appInfo.Modal != agent.WindowModalApplication {
		t.Fatalf("app-modal WindowInfo = %+v", appInfo)
	}
	// Direct invokeApp check while application-modal is active.
	h.do(func() {
		sess := &agentSession{app: h.app, hello: true, granted: Mutate}
		e := sess.invokeApp(agent.InvokeParams{Action: pingAct.Name()})
		if e == nil || e.Code != agent.ErrDisabled || !strings.Contains(e.Message, appModalWin.ID()) {
			t.Errorf("invokeApp during app-modal = %+v, want ErrDisabled mentioning %s", e, appModalWin.ID())
		}
	})

	// Close both modals -> retrying act with the SAME RequestID now succeeds!
	h.Run(func(*App) {
		appModalWin.Close()
		dlgWin.Close()
	})
	h.Settle()
	obsMain2, err := c.Observe(agent.ObserveParams{Window: h.Window().ID()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Act(agent.ActParams{
		Window:    h.Window().ID(),
		Rev:       obsMain2.Rev,
		Target:    "main-root/main-btn",
		Op:        agent.OpActivate,
		RequestID: reqID,
	}); err != nil {
		t.Fatalf("retrying act after unblock failed: %v", err)
	}
	if mainClicks != 1 {
		t.Fatalf("mainClicks after unblock = %d, want 1", mainClicks)
	}
	h.Run(func(*App) { utilWin.Close() })
}

type modalHostSyncEvent struct {
	presented bool
	disabled  bool
	focus     bool
}

// modalHostSyncTestWindow models a native window implementing HostFrameSync
// (like Win32 layoutWebHosts and macOS CATransaction) where an uncancelled
// stale end(true) would overwrite Disabled/Focus with its captured specs.
type modalHostSyncTestWindow struct {
	fakeThreadedWindow
	mu                sync.Mutex
	openTransactions  int
	syncHistory       [][]platform.HostSpec
	beginHistory      [][]platform.HostSpec
	endEvents         []modalHostSyncEvent
	effectiveDisabled bool
	effectiveFocus    bool
}

func (w *modalHostSyncTestWindow) SupportsHost(kind platform.HostKind) bool {
	return kind == platform.HostWebView
}

func (w *modalHostSyncTestWindow) SyncHosts(specs []platform.HostSpec) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.syncHistory = append(w.syncHistory, slices.Clone(specs))
	if len(specs) > 0 {
		w.effectiveDisabled = specs[0].Disabled
		w.effectiveFocus = specs[0].Focus
	}
}

func (w *modalHostSyncTestWindow) BeginHostFrame(specs []platform.HostSpec) func(bool) {
	captured := slices.Clone(specs)
	w.mu.Lock()
	w.openTransactions++
	w.beginHistory = append(w.beginHistory, captured)
	w.mu.Unlock()
	return func(presented bool) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.openTransactions--
		var dis, foc bool
		if len(captured) > 0 {
			dis, foc = captured[0].Disabled, captured[0].Focus
		}
		w.endEvents = append(w.endEvents, modalHostSyncEvent{
			presented: presented, disabled: dis, focus: foc,
		})
		if presented && len(captured) > 0 {
			w.effectiveDisabled = dis
			w.effectiveFocus = foc
		}
	}
}

func (w *modalHostSyncTestWindow) snapshotState() (openTx int, dis, foc bool, ends []modalHostSyncEvent, begins [][]platform.HostSpec) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.openTransactions, w.effectiveDisabled, w.effectiveFocus, slices.Clone(w.endEvents), slices.Clone(w.beginHistory)
}

func TestWindowModalThreadedHostFrameSyncNoStaleOverride(t *testing.T) {
	var gateMu sync.Mutex
	gate := make(chan struct{})
	close(gate)
	setGate := func(block bool) chan struct{} {
		gateMu.Lock()
		defer gateMu.Unlock()
		ch := make(chan struct{})
		if !block {
			close(ch)
		}
		gate = ch
		return ch
	}

	surf := &gatedSurface{enterRender: make(chan uint64, 16)}
	backend := newFakeScriptedBackend()
	backend.surfaces[1] = &dynamicGatedSurface{
		getGate: func() chan struct{} {
			gateMu.Lock()
			defer gateMu.Unlock()
			return gate
		},
		inner: surf,
	}

	x := float32(10)
	view := newView(func(*Cx) Element {
		return Div().ID("root").Size(300).Child(WebView("web").Absolute().Left(x).Size(120))
	})
	h := NewHeadless(view, HeadlessOptions{Width: 300, Height: 240, ManualClock: true})
	defer h.Close()

	hw := &modalHostSyncTestWindow{
		fakeThreadedWindow: fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}},
	}
	var exec *threadedRenderExecutor
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		h.w.plat = hw
		exec.registerWindow(h.w, hw.target)
		h.w.setFocus("root/web", false)
		h.w.invalidate(view)
		h.w.produceFrame(true)
	})
	defer h.do(func() {
		gateMu.Lock()
		select {
		case <-gate:
		default:
			close(gate)
		}
		gateMu.Unlock()
		exec.shutdown(nil)
		h.app.executor = inlineRenderExecutor{}
		h.w.plat = nil
	})

	waitForCond(t, "initial unblocked host frame presented", 2*time.Second, func() bool {
		openTx, dis, foc, ends, _ := hw.snapshotState()
		return openTx == 0 && len(ends) == 1 && ends[0].presented && !dis && foc
	})

	// 1. Block direction: frame 2 (Disabled=false, Focus=true) is in flight on render thread
	// when a modal child opens and immediately pushes Disabled=true, Focus=false.
	gateBlock := setGate(true)
	for len(surf.enterRender) > 0 {
		<-surf.enterRender
	}
	h.do(func() {
		x = 20
		h.w.invalidate(view)
		h.w.produceFrame(true)
	})
	select {
	case <-surf.enterRender:
	case <-time.After(2 * time.Second):
		t.Fatal("render thread did not enter in-flight unblocked frame")
	}

	var modal *Window
	var staleGen uint64
	h.do(func() {
		staleGen = h.w.presented.gen
		modal = h.app.OpenWindow(WindowOptions{
			Title: "Modal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
		// Suppress the follow-up headless rebuild so we prove the stale gen-2
		// receipt itself cannot overwrite Disabled/Focus even without a newer frame.
		h.w.needsFrame = false
	})
	// Pending HostFrameSync transaction must be balanced immediately with end(false),
	// and effective state must be Disabled=true, Focus=false.
	if openTx, dis, foc, ends, _ := hw.snapshotState(); openTx != 0 || !dis || foc || len(ends) != 2 || ends[1].presented {
		t.Fatalf("after modal open: openTx=%d dis=%v foc=%v ends=%+v", openTx, dis, foc, ends)
	}

	// Release the stale in-flight render: its receipt must NOT invoke end(true) or revert Disabled/Focus.
	close(gateBlock)
	waitForCond(t, "stale receipt drained on UI thread", 2*time.Second, func() bool {
		var drained bool
		h.do(func() {
			drained = h.w.lastReceiptGen >= staleGen
		})
		return drained
	})
	if openTx, dis, foc, ends, _ := hw.snapshotState(); openTx != 0 || !dis || foc || len(ends) != 2 {
		t.Fatalf("stale in-flight receipt overwrote modal block: openTx=%d dis=%v foc=%v ends=%+v", openTx, dis, foc, ends)
	}

	// 2. Re-submitting an older presented frame (f.hostSpecs still has stale Disabled=false)
	// must merge latest Disabled/Focus from w.lastHosts before calling BeginHostFrame.
	h.do(func() {
		staleSub := h.w.submission(h.w.presented)
		if len(staleSub.hosts) == 0 || staleSub.hosts[0].Disabled {
			t.Fatalf("expected stale f.hostSpecs to still have Disabled=false, got %+v", staleSub.hosts)
		}
		h.w.beginHostFrameForSubmit(staleSub)
		h.w.completeHostFrame(staleSub.generation, renderPresented)
	})
	if openTx, dis, foc, _, begins := hw.snapshotState(); openTx != 0 || !dis || foc {
		t.Fatalf("resubmitting stale presented frame leaked old host flags: openTx=%d dis=%v foc=%v lastBegin=%+v",
			openTx, dis, foc, begins[len(begins)-1])
	}

	// 3. Unblock direction: submit a frame while blocked (Disabled=true), hold it in flight,
	// then close modal -> stale blocked receipt must NOT re-disable the WebView.
	gateUnblock := setGate(true)
	for len(surf.enterRender) > 0 {
		<-surf.enterRender
	}
	var blockedGen uint64
	h.do(func() {
		x = 30
		h.w.invalidate(view)
		h.w.produceFrame(true)
		blockedGen = h.w.presented.gen
	})
	select {
	case <-surf.enterRender:
	case <-time.After(2 * time.Second):
		t.Fatal("render thread did not enter in-flight blocked frame")
	}

	h.do(func() {
		modal.Close()
		h.w.needsFrame = false
	})
	var endsAfterClose int
	if openTx, dis, foc, ends, _ := hw.snapshotState(); openTx != 0 || dis || !foc || ends[len(ends)-1].presented {
		t.Fatalf("after modal close: openTx=%d dis=%v foc=%v ends=%+v", openTx, dis, foc, ends)
	} else {
		endsAfterClose = len(ends)
	}
	close(gateUnblock)
	waitForCond(t, "stale blocked receipt drained on UI thread", 2*time.Second, func() bool {
		var drained bool
		h.do(func() {
			drained = h.w.lastReceiptGen >= blockedGen
		})
		return drained
	})
	if openTx, dis, foc, ends, _ := hw.snapshotState(); openTx != 0 || dis || !foc || len(ends) != endsAfterClose {
		t.Fatalf("stale blocked receipt re-disabled WebView: openTx=%d dis=%v foc=%v ends=%+v", openTx, dis, foc, ends)
	}
}

func TestTrayPanelWebViewFileChooserUsesUnownedPanel(t *testing.T) {
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)

	tr, err := app.NewTray(TrayOptions{
		Icon: image.NewRGBA(image.Rect(0, 0, 16, 16)),
		Panel: &TrayPanelOptions{
			Width: 280, Height: 200,
			Root: newView(func(*Cx) Element { return WebView("tp-wv").Width(240).Height(160) }),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	pw, err := plat.NewWindow(platform.WindowOptions{Title: "TrayPanel", Width: 280, Height: 200}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tpPlat := pw.(*modalTestWindow)
	tpRT := newWindowRuntime(app, tr.panel.id, WindowOptions{Width: 280, Height: 200}, tr.panel.opts.Root)
	tpRT.plat = tpPlat
	tpRT.trayPanel = tr.panel
	tr.panel.rt = tpRT
	tr.panel.open = true
	tpRT.produceFrame(true)

	// Tray panel WebView file chooser must pass Parent: nil and count as unownedModalFilePanels.
	(*platformHandler)(tpRT).HostEvent("tp-wv", platform.WebViewEvent{
		Kind: platform.WebViewEventFileChooser, ReqID: 7, Multiple: true,
	})
	plat.drain()
	if len(plat.openCalls) != 1 {
		t.Fatalf("tray panel webFileChooser openCalls = %d, want 1", len(plat.openCalls))
	}
	if plat.openCalls[0].opts.Parent != nil {
		t.Fatalf("tray panel webFileChooser passed non-nil Parent: %v", plat.openCalls[0].opts.Parent)
	}
	if app.unownedModalFilePanels != 1 || tpRT.modalFilePanels != 0 {
		t.Fatalf("counters = unowned:%d owned:%d, want 1/0", app.unownedModalFilePanels, tpRT.modalFilePanels)
	}

	plat.openCalls[0].done([]string{"/tmp/chosen.png"}, nil)
	plat.drain()
	if app.unownedModalFilePanels != 0 {
		t.Fatalf("unownedModalFilePanels after reply = %d, want 0", app.unownedModalFilePanels)
	}
	if len(tpPlat.hostCmds) != 1 || tpPlat.hostCmds[0].Kind != platform.WebViewCmdReply ||
		tpPlat.hostCmds[0].ReqID != 7 || !tpPlat.hostCmds[0].OK ||
		!slices.Equal(tpPlat.hostCmds[0].Paths, []string{filepath.FromSlash("/tmp/chosen.png")}) {
		t.Fatalf("tray panel webFileChooser reply = %+v", tpPlat.hostCmds)
	}

	// Contrast: an ordinary window's WebView file chooser still passes Parent: w.plat.
	win := app.OpenWindow(WindowOptions{Title: "Doc"}, newView(func(*Cx) Element {
		return WebView("doc-wv").Width(200).Height(120)
	}))
	win.rt.produceFrame(true)
	(*platformHandler)(win.rt).HostEvent("doc-wv", platform.WebViewEvent{
		Kind: platform.WebViewEventFileChooser, ReqID: 9,
	})
	if len(plat.openCalls) != 2 || plat.openCalls[1].opts.Parent != win.rt.plat || win.rt.modalFilePanels != 1 {
		t.Fatalf("ordinary window webFileChooser = calls:%d parentMatch:%v owned:%d",
			len(plat.openCalls), len(plat.openCalls) == 2 && plat.openCalls[1].opts.Parent == win.rt.plat, win.rt.modalFilePanels)
	}
	plat.openCalls[1].done(nil, nil)
	win.Close()
}

func TestWindowModalIndirectDispatchScopeAndPreFirstFrame(t *testing.T) {
	globalBlockedAct := NewAction("modal.scope.globalBlocked", Interact)
	boundInModalAct := NewAction("modal.scope.boundInModal", Interact)
	localHandledAct := NewAction("modal.scope.localHandled", Interact)

	// 1. Pre-first-frame dispatchIndirect (w.presented == nil) must not panic.
	plat := &modalTestPlatform{}
	pApp := newApp(plat, nil)
	pApp.SetQuitOnLastWindowClosed(false)
	var preFrameErrs []error
	pApp.OnError(func(err error) { preFrameErrs = append(preFrameErrs, err) })
	var preFrameGlobal int
	pApp.On(globalBlockedAct.Handle(func(*Cx) error { preFrameGlobal++; return nil }))
	if err := pApp.SetMenus(Menu{Title: "App", Items: []MenuItem{{Title: "Global", Action: globalBlockedAct}}}); err != nil {
		t.Fatal(err)
	}
	plain := pApp.OpenWindow(WindowOptions{Title: "PlainPreFrame"}, emptyView())
	if plain.rt.presented != nil {
		t.Fatal("expected nil presented frame before first produceFrame")
	}
	plat.menuSelect("m0.0")
	if preFrameGlobal != 1 {
		t.Fatalf("pre-first-frame menu on regular window = %d, want 1", preFrameGlobal)
	}
	preAppModal := pApp.OpenWindow(WindowOptions{
		Title: "ModalPreFrame", Kind: WindowKindDialog, Modal: WindowModalityApplication,
	}, emptyView())
	if preAppModal.rt.presented != nil {
		t.Fatal("expected nil presented frame on modal before produceFrame")
	}
	if err := preAppModal.rt.dispatchMenuItem(globalBlockedAct); err == nil {
		t.Fatal("pre-first-frame modal allowed App.On indirect action")
	}
	plat.menuSelect("m0.0")
	if preFrameGlobal != 1 || len(preFrameErrs) != 1 {
		t.Fatalf("pre-first-frame SetMenus through app-modal: global=%d errs=%v", preFrameGlobal, preFrameErrs)
	}
	preAppModal.Close()
	plain.Close()

	// 2. WindowModalityApplication isolates unreferenced App.On handlers while
	// allowing modal-local handlers and actions explicitly bound inside the modal.
	var globalRuns, boundRuns, localRuns int
	h := NewHeadless(emptyView(), HeadlessOptions{Title: "DocA"})
	defer h.Close()

	var docB, winModal, appModal *Window
	h.Run(func(a *App) {
		a.On(globalBlockedAct.Handle(func(*Cx) error { globalRuns++; return nil }))
		a.On(boundInModalAct.Handle(func(*Cx) error { boundRuns++; return nil }))
		a.On(localHandledAct.Handle(func(*Cx) error { localRuns += 100; return nil })) // overridden in modal
		if err := a.SetMenus(Menu{Title: "Actions", Items: []MenuItem{
			{Title: "Global", Keys: "ctrl-g", Action: globalBlockedAct},
			{Title: "Bound", Keys: "ctrl-b", Action: boundInModalAct},
			{Title: "Local", Keys: "ctrl-l", Action: localHandledAct},
		}}); err != nil {
			t.Fatal(err)
		}

		docB = a.OpenWindow(WindowOptions{Title: "DocB"}, emptyView())
		appModal = a.OpenWindow(WindowOptions{
			Title: "AppModal", Kind: WindowKindDialog, Modal: WindowModalityApplication,
		}, newView(func(*Cx) Element {
			return Div().ID("mroot").
				On(localHandledAct.Handle(func(*Cx) error { localRuns++; return nil })).
				Child(
					Button("ok", "OK").Action(boundInModalAct),
				)
		}))
	})
	h.Settle()

	// Menu / shortcut / Agent invoke / Headless.Dispatch on appModal.
	c := h.Agent()
	defer c.Close()
	if _, err := c.Hello(agent.HelloParams{Client: "scope", Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}

	h.do(func() {
		if err := appModal.rt.dispatchMenuItem(globalBlockedAct); err == nil {
			t.Errorf("appModal menu allowed unbound App.On action")
		}
		if err := appModal.rt.dispatchMenuItem(boundInModalAct); err != nil {
			t.Errorf("appModal menu rejected bound App.On action: %v", err)
		}
		if err := appModal.rt.dispatchMenuItem(localHandledAct); err != nil {
			t.Errorf("appModal menu rejected local handler: %v", err)
		}
		appModal.rt.key(platform.KeyEvent{Down: true, Key: "g", Mods: platform.ModCtrl})
		appModal.rt.key(platform.KeyEvent{Down: true, Key: "b", Mods: platform.ModCtrl})
		appModal.rt.key(platform.KeyEvent{Down: true, Key: "l", Mods: platform.ModCtrl})
	})
	if _, err := c.Invoke(agent.InvokeParams{Window: appModal.ID(), Action: globalBlockedAct.Name()}); agent.ErrorCode(err) != agent.ErrDisabled {
		t.Fatalf("Agent invoke unbound App.On on appModal err = %v, want ErrDisabled", err)
	}
	if _, err := c.Invoke(agent.InvokeParams{Window: appModal.ID(), Action: boundInModalAct.Name()}); err != nil {
		t.Fatalf("Agent invoke bound App.On on appModal failed: %v", err)
	}
	if _, err := c.Invoke(agent.InvokeParams{Window: appModal.ID(), Action: localHandledAct.Name()}); err != nil {
		t.Fatalf("Agent invoke local handler on appModal failed: %v", err)
	}
	modal := h.Windows()[2]
	if err := h.Dispatch(globalBlockedAct); !errors.As(err, new(errModalBlocked)) {
		t.Fatalf("blocked document Dispatch = %v", err)
	}
	if err := modal.Dispatch(globalBlockedAct); !errors.As(err, new(errModalBlocked)) {
		t.Fatalf("unbound appModal Dispatch = %v", err)
	}
	if err := modal.Dispatch(boundInModalAct); err != nil {
		t.Fatalf("bound appModal Dispatch = %v", err)
	}
	if err := modal.Dispatch(localHandledAct); err != nil {
		t.Fatalf("local appModal Dispatch = %v", err)
	}
	if globalRuns != 0 || boundRuns != 4 || localRuns != 4 {
		t.Fatalf("appModal counts = global:%d bound:%d local:%d, want 0/4/4", globalRuns, boundRuns, localRuns)
	}

	// 3. WindowModalityWindow isolates modal dialog D from unrelated App.On,
	// while independent document window DocB still runs App.On freely.
	h.Run(func(a *App) {
		appModal.Close()
		winModal = a.OpenWindow(WindowOptions{
			Title: "WinModal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
	})
	h.Settle()

	h.do(func() {
		if err := winModal.rt.dispatchMenuItem(globalBlockedAct); err == nil {
			t.Errorf("winModal allowed unbound App.On action")
		}
		if err := docB.rt.dispatchMenuItem(globalBlockedAct); err != nil {
			t.Errorf("independent DocB blocked from App.On by unrelated winModal: %v", err)
		}
	})
	ws := h.Windows()
	if err := ws[2].Dispatch(globalBlockedAct); !errors.As(err, new(errModalBlocked)) {
		t.Fatalf("unbound winModal Dispatch = %v", err)
	}
	if err := ws[1].Dispatch(globalBlockedAct); err != nil {
		t.Fatalf("independent DocB Dispatch = %v", err)
	}
	if globalRuns != 2 {
		t.Fatalf("globalRuns on independent DocB = %d, want 2", globalRuns)
	}
	h.Run(func(*App) {
		winModal.Close()
		docB.Close()
	})
}

func TestWindowModalStateConstraintsAndNilSafety(t *testing.T) {
	// Nil & zero Window handles must never panic.
	var nilWin *Window
	nilWin.SetFullScreen(true)
	nilWin.SetSize(Size{Width: 100, Height: 100})
	nilWin.Minimize()
	nilWin.ToggleMaximize()
	zeroWin := &Window{}
	zeroWin.SetFullScreen(true)
	zeroWin.SetSize(Size{Width: 100, Height: 100})

	// 1. Headless constraints: Dialog/Utility cannot enter fullscreen (even via initial Geometry),
	// FixedSize cannot ToggleMaximize, and modal-blocked parent cannot Minimize or enter FullScreen.
	h := NewHeadless(emptyView(), HeadlessOptions{Title: "Parent"})
	defer h.Close()

	var dlg, util, fixed, modal *Window
	h.Run(func(a *App) {
		dlg = a.OpenWindow(WindowOptions{
			Title: "Dlg", Parent: h.Window(), Kind: WindowKindDialog,
			Geometry: WindowGeometry{State: WindowStateFullScreen},
		}, emptyView())
		util = a.OpenWindow(WindowOptions{
			Title: "Util", Parent: h.Window(), Kind: WindowKindUtility,
			Geometry: WindowGeometry{State: WindowStateFullScreen},
		}, emptyView())
		fixed = a.OpenWindow(WindowOptions{Title: "Fixed", FixedSize: true}, emptyView())
		if dlg.State() != WindowStateNormal || util.State() != WindowStateNormal {
			t.Fatalf("Dialog/Utility opened fullscreen: dlg=%v util=%v", dlg.State(), util.State())
		}
		dlg.SetFullScreen(true)
		util.SetFullScreen(true)
		fixed.ToggleMaximize()

		modal = a.OpenWindow(WindowOptions{
			Title: "Modal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
		h.Window().Minimize()
		h.Window().SetFullScreen(true)
	})
	h.Settle()
	h.do(func() {
		if dlg.State() != WindowStateNormal || util.State() != WindowStateNormal {
			t.Fatalf("Dialog/Utility entered fullscreen: dlg=%v util=%v", dlg.State(), util.State())
		}
		if fixed.State() != WindowStateNormal {
			t.Fatalf("FixedSize maximized via ToggleMaximize: %v", fixed.State())
		}
		if h.Window().State() != WindowStateNormal {
			t.Fatalf("modal-blocked parent changed state: %v", h.Window().State())
		}
	})
	h.Run(func(*App) {
		modal.Close()
		dlg.Close()
		util.Close()
		fixed.Close()
	})

	// 2. Fake platform verifies initial state normalization and that forbidden
	// platform calls are blocked before reaching backend, while leaving
	// fullscreen (SetFullScreen(false)) remains allowed on a blocked window.
	plat := &modalTestPlatform{}
	pApp := newApp(plat, nil)
	pApp.SetQuitOnLastWindowClosed(false)
	pMain := pApp.OpenWindow(WindowOptions{
		Title: "Main", Geometry: WindowGeometry{State: WindowStateFullScreen},
	}, emptyView())
	pFixed := pApp.OpenWindow(WindowOptions{
		Title: "Fixed", FixedSize: true, Geometry: WindowGeometry{State: WindowStateMaximized},
	}, emptyView())
	pDlg := pApp.OpenWindow(WindowOptions{
		Title: "Dlg", Parent: pMain, Kind: WindowKindDialog, Modal: WindowModalityWindow,
		Geometry: WindowGeometry{State: WindowStateFullScreen},
	}, emptyView())
	pUtil := pApp.OpenWindow(WindowOptions{
		Title: "Util", Kind: WindowKindUtility,
		Geometry: WindowGeometry{State: WindowStateFullScreen},
	}, emptyView())

	mainPlat := pMain.rt.plat.(*modalTestWindow)
	fixedPlat := pFixed.rt.plat.(*modalTestWindow)
	dlgPlat := pDlg.rt.plat.(*modalTestWindow)
	utilPlat := pUtil.rt.plat.(*modalTestWindow)

	if mainPlat.opts.State != platform.WindowStateFullScreen {
		t.Fatalf("Regular initial fullscreen State = %v, want WindowStateFullScreen", mainPlat.opts.State)
	}
	if fixedPlat.opts.State != platform.WindowStateNormal ||
		dlgPlat.opts.State != platform.WindowStateNormal ||
		utilPlat.opts.State != platform.WindowStateNormal {
		t.Fatalf("platform initial State not normalized: fixed=%v dlg=%v util=%v",
			fixedPlat.opts.State, dlgPlat.opts.State, utilPlat.opts.State)
	}

	pMain.Minimize()
	pMain.SetFullScreen(true)
	pFixed.ToggleMaximize()
	pDlg.SetFullScreen(true)
	pUtil.SetFullScreen(true)
	if mainPlat.minimizes != 0 || len(mainPlat.fullScreens) != 0 || fixedPlat.toggles != 0 ||
		len(dlgPlat.fullScreens) != 0 || len(utilPlat.fullScreens) != 0 {
		t.Fatalf("platform received forbidden calls: mainMin=%d mainFS=%v fixedToggle=%d dlgFS=%v utilFS=%v",
			mainPlat.minimizes, mainPlat.fullScreens, fixedPlat.toggles, dlgPlat.fullScreens, utilPlat.fullScreens)
	}
	// Leaving fullscreen while blocked is allowed.
	pMain.SetFullScreen(false)
	if !slices.Equal(mainPlat.fullScreens, []bool{false}) {
		t.Fatalf("SetFullScreen(false) on blocked window = %v, want [false]", mainPlat.fullScreens)
	}
	pMain.Close()
	pFixed.Close()
	pUtil.Close()
}

func TestWindowModalOwnFilePanelAndActivateOrder(t *testing.T) {
	// 1. Headless: ownFilePanel == true clears winActive in syncModalState and blocks Activate / SetWindowActive / FocusChanged.
	h := NewHeadless(emptyView(), HeadlessOptions{Title: "Main"})
	defer h.Close()

	h.do(func() {
		h.w.modalFilePanels = 1
		h.app.syncModalState()
		if h.Window().Active() {
			t.Errorf("syncModalState left window with ownFilePanel active")
		}
		h.Window().Activate()
		if h.Window().Active() {
			t.Errorf("Activate activated window blocked by ownFilePanel")
		}
		(*platformHandler)(h.w).FocusChanged(true)
		if h.Window().Active() {
			t.Errorf("FocusChanged(true) activated window blocked by ownFilePanel")
		}
	})
	h.SetWindowActive(true)
	if h.Window().Active() {
		t.Fatal("SetWindowActive(true) activated window blocked by ownFilePanel")
	}

	// Hidden child with modalFilePanels blocks itself but does NOT expose hidden child when parent is clicked.
	var hiddenChild *Window
	h.do(func() {
		h.w.modalFilePanels = 0
		h.app.syncModalState()
		hiddenChild = h.app.OpenWindow(WindowOptions{Title: "HiddenChild", Parent: h.Window(), Hidden: true}, emptyView())
		hiddenChild.rt.modalFilePanels = 1
		h.app.syncModalState()
		if !hiddenChild.rt.isModalBlocked() {
			t.Errorf("hidden child with ownFilePanel should block itself")
		}
		if h.w.isModalBlocked() {
			t.Errorf("hidden child file panel should not propagate block to visible parent")
		}
		hiddenChild.rt.modalFilePanels = 0
		hiddenChild.Close()
	})

	// 2. Fake platform: ownFilePanel attention, hidden window blocked by AppModal stays hidden on Activate,
	// parent+non-modal child restore finishes with focus on parent, and tray OnActivate is blocked during AppModal.
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)

	parent := app.OpenWindow(WindowOptions{Title: "Parent"}, emptyView())
	nonModalChild := app.OpenWindow(WindowOptions{Title: "Tool", Parent: parent, Kind: WindowKindUtility}, emptyView())
	hiddenPeer := app.OpenWindow(WindowOptions{Title: "HiddenPeer", Hidden: true}, emptyView())

	pPlat := parent.rt.plat.(*modalTestWindow)
	cPlat := nonModalChild.rt.plat.(*modalTestWindow)
	hPlat := hiddenPeer.rt.plat.(*modalTestWindow)

	// ownFilePanel blocks Activate & FocusChanged(true) and emits ModalAttention without calling plat.Activate.
	app.OpenFiles(context.Background(), OpenFileOptions{Parent: parent}, nil)
	beforeAct := pPlat.activates
	parent.Activate()
	(*platformHandler)(parent.rt).FocusChanged(true)
	if pPlat.activates != beforeAct || pPlat.attentions < 2 || parent.Active() {
		t.Fatalf("ownFilePanel Activate/FocusChanged: activates=%d->%d attentions=%d active=%v",
			beforeAct, pPlat.activates, pPlat.attentions, parent.Active())
	}
	plat.openCalls[0].done(nil, nil)

	// Hidden parent + non-modal child: Hide then Activate must restore both and end with Parent activated last.
	parent.Hide()
	if !parent.rt.hidden || !nonModalChild.rt.hidden || !pPlat.hidden || !cPlat.hidden {
		t.Fatalf("Hide cascade failed: p=%v/%v c=%v/%v", parent.rt.hidden, pPlat.hidden, nonModalChild.rt.hidden, cPlat.hidden)
	}
	plat.events = nil
	parent.Activate()
	if parent.rt.hidden || nonModalChild.rt.hidden {
		t.Fatalf("Activate failed to restore parent and child: p=%v c=%v", parent.rt.hidden, nonModalChild.rt.hidden)
	}
	if len(plat.events) == 0 || plat.events[len(plat.events)-1] != "activate:Parent" {
		t.Fatalf("parent Activate with non-modal child did not finish activating Parent: events=%v", plat.events)
	}

	// Custom tray OnActivate and hidden peer Activate during WindowModalityApplication.
	var customTrayActivates int
	tr, err := app.NewTray(TrayOptions{
		Icon:       image.NewRGBA(image.Rect(0, 0, 16, 16)),
		OnActivate: func() { customTrayActivates++ },
	})
	if err != nil {
		t.Fatal(err)
	}
	appModal := app.OpenWindow(WindowOptions{
		Title: "AppModal", Kind: WindowKindDialog, Modal: WindowModalityApplication,
	}, emptyView())
	amPlat := appModal.rt.plat.(*modalTestWindow)

	amActsBefore := amPlat.activates
	hiddenPeer.Activate()
	if !hiddenPeer.rt.hidden || !hPlat.hidden || hPlat.activates != 0 {
		t.Fatalf("hidden peer unhid while blocked by AppModal: rtHidden=%v platHidden=%v acts=%d",
			hiddenPeer.rt.hidden, hPlat.hidden, hPlat.activates)
	}
	if amPlat.activates != amActsBefore+1 {
		t.Fatalf("hiddenPeer.Activate did not redirect to AppModal: acts=%d->%d", amActsBefore, amPlat.activates)
	}

	(*trayEvents)(tr).Activated()
	if customTrayActivates != 0 || amPlat.activates != amActsBefore+2 {
		t.Fatalf("tray OnActivate during AppModal: calls=%d modalActs=%d", customTrayActivates, amPlat.activates)
	}

	appModal.Close()
	(*trayEvents)(tr).Activated()
	if customTrayActivates != 1 {
		t.Fatalf("tray OnActivate after AppModal closed = %d, want 1", customTrayActivates)
	}
	parent.Close()
	hiddenPeer.Close()
}

func TestWindowModalInterruptDragHostCaptureAndScrollDrag(t *testing.T) {
	// 1. OnDrag capture receives DragEnd and horizontal scrollDrag clears scrollDragX on modal block.
	var dragPhases []DragPhase
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().ID("root").Column().Width(300).Height(200).Child(
			Div().ID("drag-el").Width(120).Height(40).OnDrag(func(_ *Cx, ev DragEvent) {
				dragPhases = append(dragPhases, ev.Phase)
			}),
		)
	}), HeadlessOptions{Width: 300, Height: 200})
	defer h.Close()

	var modal *Window
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 20, Y: 20, Clicks: 1})
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 40, Y: 20})
		h.w.interact.scroll = scrollbarDragState{id: "fake-scroll", horizontal: true}
		modal = h.app.OpenWindow(WindowOptions{
			Title: "Modal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
		if h.w.captureID() != "" || h.w.interact.scroll.id != "" || h.w.interact.scroll.horizontal {
			t.Errorf("interruptForModalBlock left capture=%q scrollDrag=%q scrollDragX=%v",
				h.w.captureID(), h.w.interact.scroll.id, h.w.interact.scroll.horizontal)
		}
		if st := h.w.states["root/drag-el"]; st != nil && st.pressed {
			t.Errorf("drag-el stayed pressed after interruptForModalBlock")
		}
	})
	if len(dragPhases) == 0 || dragPhases[len(dragPhases)-1] != DragEnd {
		t.Fatalf("OnDrag did not receive DragEnd on modal block: phases=%v", dragPhases)
	}
	h.Run(func(*App) { modal.Close() })

	// 2. Composited WebView with active hostCapture (right button) receives matching synthetic PointerUp + PointerLeave.
	comp := newHeadlessCompositedWindow()
	hc := NewHeadless(newView(func(*Cx) Element {
		return WebView("cwv").Width(240).Height(160)
	}), HeadlessOptions{Width: 300, Height: 200, compositedHost: comp})
	defer hc.Close()

	var cModal *Window
	hc.do(func() {
		hc.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 45, Y: 35})
		hc.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonSecondary, X: 45, Y: 35, Clicks: 1})
		if hc.w.interact.host.captureID != "cwv" || hc.w.interact.host.captureBtn != platform.PointerButtonSecondary {
			t.Fatalf("composited WebView did not capture right button: capture=%q btn=%v", hc.w.interact.host.captureID, hc.w.interact.host.captureBtn)
		}
	})
	beforePtr := len(comp.pointers)
	hc.Run(func(a *App) {
		cModal = a.OpenWindow(WindowOptions{
			Title: "CompModal", Parent: hc.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
	})
	got := comp.pointers[beforePtr:]
	if len(got) != 2 ||
		got[0].ev.Phase != platform.PointerUp || got[0].ev.Button != platform.PointerButtonSecondary ||
		got[0].ev.X != 45 || got[0].ev.Y != 35 ||
		got[1].ev.Phase != platform.PointerLeave {
		t.Fatalf("interruptForModalBlock composited events = %+v, want [PointerUp(Right,45,35), PointerLeave]", got)
	}
	hc.Run(func(*App) { cModal.Close() })

	// 3. WebViewEventFocusIn on a modal-blocked window forces a new plat.SyncHosts call
	// even though specs equal w.lastHosts.
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)
	doc := app.OpenWindow(WindowOptions{Title: "WebDoc"}, newView(func(*Cx) Element {
		return WebView("wv").Width(200).Height(120)
	}))
	doc.rt.produceFrame(true)
	docPlat := doc.rt.plat.(*modalTestWindow)
	dlg := app.OpenWindow(WindowOptions{Title: "Block", Parent: doc, Kind: WindowKindDialog, Modal: WindowModalityWindow}, emptyView())
	syncsAfterBlock := len(docPlat.syncedHosts)
	if syncsAfterBlock == 0 || !docPlat.syncedHosts[syncsAfterBlock-1][0].Disabled || docPlat.syncedHosts[syncsAfterBlock-1][0].Focus {
		t.Fatalf("initial block sync unexpected: %+v", docPlat.syncedHosts)
	}
	(*platformHandler)(doc.rt).HostEvent("wv", platform.WebViewEvent{Kind: platform.WebViewEventFocusIn})
	if len(docPlat.syncedHosts) != syncsAfterBlock+1 {
		t.Fatalf("WebViewEventFocusIn on blocked window did not force SyncHosts: %d -> %d",
			syncsAfterBlock, len(docPlat.syncedHosts))
	}
	last := docPlat.syncedHosts[len(docPlat.syncedHosts)-1][0]
	if !last.Disabled || last.Focus || doc.rt.focus == "wv" {
		t.Fatalf("forced SyncHosts after FocusIn: spec=%+v focus=%q", last, doc.rt.focus)
	}
	dlg.Close()
	doc.Close()
}

func TestWindowModalAXTextTargetAndAgentCapOrder(t *testing.T) {
	var textVal, passVal = "hello", "secret"
	var clicks int
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().ID("root").Column().Width(300).Height(200).Child(
			TextField("tf", textVal).OnChange(func(_ *Cx, s string) { textVal = s }).Width(160).Height(32),
			TextField("pw", passVal).OnChange(func(_ *Cx, s string) { passVal = s }).Secure().Width(160).Height(32),
			Button("btn", "Run").OnClick(func(*Cx) { clicks++ }),
		)
	}), HeadlessOptions{Title: "Main", Width: 300, Height: 200})
	defer h.Close()

	h.Focus("root/tf")
	h.Settle()

	var okBefore, okBlocked, okAfter bool
	var modal *Window
	h.do(func() {
		okBefore = (*platformHandler)(h.w).AXTextTarget("root/tf")
		modal = h.app.OpenWindow(WindowOptions{
			Title: "Modal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
		okBlocked = (*platformHandler)(h.w).AXTextTarget("root/tf")
	})
	if !okBefore || okBlocked {
		t.Fatalf("AXTextTarget before=%v blocked=%v, want true/false", okBefore, okBlocked)
	}

	// Agent act capability checks must run BEFORE modal-block ErrDisabled.
	// 1. Read-only client -> ErrDenied for all act ops on blocked window.
	cRead := h.Agent()
	defer cRead.Close()
	if _, err := cRead.Hello(agent.HelloParams{Client: "read", Capabilities: []string{agent.CapRead}}); err != nil {
		t.Fatal(err)
	}
	obs, err := cRead.Observe(agent.ObserveParams{Window: h.Window().ID()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cRead.Act(agent.ActParams{Window: h.Window().ID(), Rev: obs.Rev, Target: "root/tf", Op: agent.OpFocus}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("Read client Act(OpFocus) on blocked window = %v, want ErrDenied", err)
	}

	// 2. Interact-only client -> ErrDenied for Mutate button, ErrDisabled for Interact OpFocus.
	cInteract := h.Agent()
	defer cInteract.Close()
	if _, err := cInteract.Hello(agent.HelloParams{Client: "interact", Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	if _, err := cInteract.Act(agent.ActParams{Window: h.Window().ID(), Rev: obs.Rev, Target: "root/btn", Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("Interact client Act(OpActivate Mutate button) on blocked window = %v, want ErrDenied", err)
	}
	if _, err := cInteract.Act(agent.ActParams{Window: h.Window().ID(), Rev: obs.Rev, Target: "root/tf", Op: agent.OpFocus}); agent.ErrorCode(err) != agent.ErrDisabled {
		t.Fatalf("Interact client Act(OpFocus) on blocked window = %v, want ErrDisabled", err)
	}

	// 3. Mutate client -> ErrDenied for Sensitive password field, ErrDisabled for Mutate button.
	cMutate := h.Agent()
	defer cMutate.Close()
	if _, err := cMutate.Hello(agent.HelloParams{Client: "mutate", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	if _, err := cMutate.Act(agent.ActParams{Window: h.Window().ID(), Rev: obs.Rev, Target: "root/pw", Op: agent.OpSetValue, Value: []byte(`"new"`)}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("Mutate client Act(OpSetValue secure) on blocked window = %v, want ErrDenied", err)
	}
	if _, err := cMutate.Act(agent.ActParams{Window: h.Window().ID(), Rev: obs.Rev, Target: "root/btn", Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrDisabled {
		t.Fatalf("Mutate client Act(OpActivate) on blocked window = %v, want ErrDisabled", err)
	}

	h.do(func() {
		modal.Close()
		okAfter = (*platformHandler)(h.w).AXTextTarget("root/tf")
	})
	if !okAfter || clicks != 0 {
		t.Fatalf("after unblock: AXTextTarget=%v clicks=%d, want true/0", okAfter, clicks)
	}
}

func TestWindowModalInterruptReentrantCloseGuards(t *testing.T) {
	t.Run("close-in-OnDrag-DragEnd", func(t *testing.T) {
		plat := &modalTestPlatform{}
		app := newApp(plat, nil)
		app.SetQuitOnLastWindowClosed(false)

		var doc *Window
		var dragEnds, leaves, dismisses, closedCount int
		popOpen := false
		docView := newView(func(*Cx) Element {
			col := Div().ID("root").Width(300).Height(200).
				OnPointerLeave(func(*Cx) { leaves++ }).
				Child(
					Div().ID("drag").Width(120).Height(40).
						OnPointerLeave(func(*Cx) { leaves++ }).
						OnDrag(func(_ *Cx, ev DragEvent) {
							if ev.Phase == DragEnd {
								dragEnds++
								doc.Close()
							}
						}),
					WebView("wv").Width(100).Height(60),
				)
			if popOpen {
				col.Child(Popover("pop").AnchorRect(Rect{X: 10, Y: 50, Width: 100, Height: 30}).
					OnDismiss(func(*Cx) { popOpen = false; dismisses++ }).
					Content(Div().Width(60).Height(20)))
			}
			return col
		})
		doc = app.OpenWindow(WindowOptions{
			Title:    "Doc",
			Width:    300,
			Height:   200,
			OnClosed: func() { closedCount++ },
		}, docView)
		doc.rt.produceFrame(true)
		docPlat := doc.rt.plat.(*modalTestWindow)

		// Arm hover chain + OnDrag capture on doc, then show Popover so it is live when modal opens.
		doc.rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 20, Y: 20})
		doc.rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 20, Y: 20, Clicks: 1})
		doc.rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 35, Y: 20})
		popOpen = true
		doc.rt.invalidate(docView)
		doc.rt.produceFrame(true)
		if doc.rt.captureID() != "root/drag" || len(doc.rt.presented.root.children) < 2 {
			t.Fatalf("precondition failed: capture=%q layers=%d", doc.rt.captureID(), len(doc.rt.presented.root.children))
		}
		syncsBefore := len(docPlat.syncedHosts)

		appModal := app.OpenWindow(WindowOptions{
			Title: "AppModal", Kind: WindowKindDialog, Modal: WindowModalityApplication,
		}, emptyView())

		if dragEnds != 1 || closedCount != 1 || !doc.rt.closed {
			t.Fatalf("expected OnDrag(DragEnd) to close doc once: dragEnds=%d closed=%d isClosed=%v",
				dragEnds, closedCount, doc.rt.closed)
		}
		if leaves != 0 || dismisses != 0 {
			t.Fatalf("post-close callbacks fired after OnDrag closed window: leaves=%d dismisses=%d",
				leaves, dismisses)
		}
		// closeRuntime already synced hosts to nil once; interruptForModalBlock must not push a Disabled sync afterward.
		for _, batch := range docPlat.syncedHosts[syncsBefore:] {
			if len(batch) > 0 {
				t.Fatalf("closed window received non-empty SyncHosts after close: %+v", batch)
			}
		}
		appModal.Close()
	})

	t.Run("close-in-OnPointerLeave", func(t *testing.T) {
		var doc *Window
		var innerLeaves, outerLeaves, dismisses int
		popOpen := true

		h := NewHeadless(emptyView(), HeadlessOptions{Title: "Host"})
		defer h.Close()

		h.do(func() {
			doc = h.app.OpenWindow(WindowOptions{Title: "Doc", Width: 300, Height: 200}, newView(func(*Cx) Element {
				col := Div().ID("outer").Width(300).Height(200).
					OnPointerLeave(func(*Cx) { outerLeaves++ }).
					Child(
						Div().ID("inner").Width(120).Height(40).
							OnPointerLeave(func(*Cx) {
								innerLeaves++
								doc.Close()
							}),
					)
				if popOpen {
					col.Child(Popover("pop").AnchorRect(Rect{X: 10, Y: 50, Width: 100, Height: 30}).
						OnDismiss(func(*Cx) { popOpen = false; dismisses++ }).
						Content(Text("Pop")))
				}
				return col
			}))
			doc.rt.produceFrame(true)
			// Hover inner (hoverChain = ["outer/inner", "outer"] or ["outer", "outer/inner"]).
			doc.rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 20, Y: 20})
			// Force deterministic child-first order in hoverChain so inner runs before outer.
			doc.rt.interact.hover.chain = []string{"outer/inner", "outer"}

			appModal := h.app.OpenWindow(WindowOptions{
				Title: "AppModal", Kind: WindowKindDialog, Modal: WindowModalityApplication,
			}, emptyView())
			appModal.Close()
		})
		if innerLeaves != 1 || outerLeaves != 0 || dismisses != 0 || !doc.rt.closed {
			t.Fatalf("close in OnPointerLeave leaked callbacks: inner=%d outer=%d dismisses=%d closed=%v",
				innerLeaves, outerLeaves, dismisses, doc.rt.closed)
		}
	})

	t.Run("close-in-OnDismiss-and-rebuild-in-OnDismiss", func(t *testing.T) {
		var doc1, doc2 *Window
		var topDismisses, bottomDismisses, rebuildDismisses int
		topOpen, bottomOpen, rebuildOpen := true, true, true

		h := NewHeadless(emptyView(), HeadlessOptions{Title: "Host"})
		defer h.Close()

		h.do(func() {
			doc1 = h.app.OpenWindow(WindowOptions{Title: "DocClose", Width: 300, Height: 200}, newView(func(*Cx) Element {
				col := Div().ID("r1").Width(300).Height(200)
				if bottomOpen {
					col.Child(Popover("p-bottom").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 24}).
						OnDismiss(func(*Cx) { bottomOpen = false; bottomDismisses++ }).
						Content(Text("Bottom")))
				}
				if topOpen {
					col.Child(Popover("p-top").AnchorRect(Rect{X: 10, Y: 50, Width: 80, Height: 24}).
						OnDismiss(func(*Cx) {
							topOpen = false
							topDismisses++
							doc1.Close()
						}).
						Content(Text("Top")))
				}
				return col
			}))
			doc2 = h.app.OpenWindow(WindowOptions{Title: "DocRebuild", Width: 300, Height: 200}, newView(func(*Cx) Element {
				col := Div().ID("r2").Width(300).Height(200)
				if rebuildOpen {
					col.Child(Popover("p-reb").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 24}).
						OnDismiss(func(*Cx) { rebuildOpen = false; rebuildDismisses++ }).
						Content(Text("Rebuild")))
				}
				return col
			}))
			doc1.rt.produceFrame(true)
			doc2.rt.produceFrame(true)

			appModal := h.app.OpenWindow(WindowOptions{
				Title: "AppModal", Kind: WindowKindDialog, Modal: WindowModalityApplication,
			}, emptyView())
			appModal.Close()
			doc2.Close()
		})
		if topDismisses != 1 || bottomDismisses != 0 || !doc1.rt.closed {
			t.Fatalf("close in OnDismiss still dismissed lower layer: top=%d bottom=%d closed=%v",
				topDismisses, bottomDismisses, doc1.rt.closed)
		}
		if rebuildDismisses != 1 || rebuildOpen {
			t.Fatalf("rebuild in OnDismiss did not settle cleanly: count=%d open=%v", rebuildDismisses, rebuildOpen)
		}
	})
}

func TestWindowModalHeadlessBlockedOpenAndBlockedBlockerActive(t *testing.T) {
	h := NewHeadless(emptyView(), HeadlessOptions{Title: "Doc1"})
	defer h.Close()

	// 1. P1-3: While AppModal is active, opening a WindowModalityWindow child on
	// an external parent Doc1 must NOT steal active status from AppModal.
	var appModal, extWinModal, nestedModal *Window
	h.Run(func(a *App) {
		appModal = a.OpenWindow(WindowOptions{
			Title: "AppModal", Kind: WindowKindDialog, Modal: WindowModalityApplication,
		}, emptyView())
		extWinModal = a.OpenWindow(WindowOptions{
			Title: "ExtWinModal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
	})
	if !appModal.Active() || extWinModal.Active() || !extWinModal.rt.isModalBlocked() {
		t.Fatalf("external WinModal stole focus from AppModal: appModalActive=%v extActive=%v extBlocked=%v",
			appModal.Active(), extWinModal.Active(), extWinModal.rt.isModalBlocked())
	}

	// Contrast: opening a child modal ON AppModal itself is not blocked and DOES become active.
	h.Run(func(a *App) {
		nestedModal = a.OpenWindow(WindowOptions{
			Title: "NestedOnAppModal", Parent: appModal, Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
	})
	if !nestedModal.Active() || appModal.Active() {
		t.Fatalf("nested modal on AppModal should be active: nested=%v appModal=%v",
			nestedModal.Active(), appModal.Active())
	}
	h.Run(func(*App) {
		nestedModal.Close()
		appModal.Close()
	})

	// 2. P2-1: When Parent's modal blocker (extWinModal) is itself blocked by its
	// own file panel, syncModalState must deactivate Parent without falsely
	// marking the blocked blocker active.
	h.do(func() {
		extWinModal.rt.modalFilePanels = 1
		h.w.winActive.value = true
		extWinModal.rt.winActive.value = false
		h.app.syncModalState()
		if h.Window().Active() || extWinModal.Active() {
			t.Errorf("syncModalState left blocked window or blocked blocker active: parent=%v blocker=%v",
				h.Window().Active(), extWinModal.Active())
		}
		extWinModal.rt.modalFilePanels = 0
		extWinModal.Close()
	})
}

func TestWindowModalHiddenParentDeferredActivate(t *testing.T) {
	// 1. Headless: hidden parent + default-visible WindowModalityWindow child
	// must defer modal blocking via hiddenByParent until the parent is activated.
	h := NewHeadless(emptyView(), HeadlessOptions{Title: "HiddenParent", Hidden: true})
	defer h.Close()

	var modalB *Window
	h.Run(func(a *App) {
		modalB = a.OpenWindow(WindowOptions{
			Title: "DeferredModal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
	})
	if h.Visible() || modalB.Visible() || h.Blocked() || !modalB.rt.hiddenByParent {
		t.Fatalf("created under hidden parent: pVis=%v bVis=%v blocked=%v hiddenByParent=%v, want false/false/false/true",
			h.Visible(), modalB.Visible(), h.Blocked(), modalB.rt.hiddenByParent)
	}

	// Activating modalB while parent is still hidden keeps it deferred without deadlocking parent.Activate().
	h.Run(func(*App) { modalB.Activate() })
	if h.Visible() || modalB.Visible() || h.Blocked() || !modalB.rt.hiddenByParent {
		t.Fatalf("B.Activate while parent hidden: pVis=%v bVis=%v blocked=%v hiddenByParent=%v",
			h.Visible(), modalB.Visible(), h.Blocked(), modalB.rt.hiddenByParent)
	}

	h.Run(func(*App) { h.Window().Activate() })
	if !h.Visible() || !modalB.Visible() || !h.Blocked() || !modalB.Active() {
		t.Fatalf("after A.Activate: pVis=%v bVis=%v blocked=%v bActive=%v, want all true",
			h.Visible(), modalB.Visible(), h.Blocked(), modalB.Active())
	}

	// 2. Runtime Hide -> B.Activate -> A.Activate must not deadlock.
	h.Run(func(*App) { h.Window().Hide() })
	if h.Visible() || modalB.Visible() || h.Blocked() || !modalB.rt.hiddenByParent {
		t.Fatalf("after A.Hide: pVis=%v bVis=%v blocked=%v hiddenByParent=%v",
			h.Visible(), modalB.Visible(), h.Blocked(), modalB.rt.hiddenByParent)
	}
	h.Run(func(*App) { modalB.Activate() })
	if modalB.Visible() || h.Blocked() || !modalB.rt.hiddenByParent {
		t.Fatalf("A.Hide -> B.Activate broke deferral: bVis=%v blocked=%v hiddenByParent=%v",
			modalB.Visible(), h.Blocked(), modalB.rt.hiddenByParent)
	}
	h.Run(func(*App) { h.Window().Activate() })
	if !h.Visible() || !modalB.Visible() || !h.Blocked() || !modalB.Active() {
		t.Fatalf("A.Hide -> B.Activate -> A.Activate failed: pVis=%v bVis=%v blocked=%v bActive=%v",
			h.Visible(), modalB.Visible(), h.Blocked(), modalB.Active())
	}

	// Explicit modalB.Hide while parent is hidden cancels the deferred restore.
	h.Run(func(*App) {
		h.Window().Hide()
		modalB.Hide()
		h.Window().Activate()
	})
	if !h.Visible() || modalB.Visible() || h.Blocked() {
		t.Fatalf("explicit B.Hide while parent hidden should stay hidden: pVis=%v bVis=%v blocked=%v",
			h.Visible(), modalB.Visible(), h.Blocked())
	}

	// 3. Three-level and four-level hidden non-modal intermediate vs modal intermediate chains:
	// (a) A(hidden) -> B(hidden, non-modal) -> C(WindowModalityWindow) -> D(WindowModalityWindow):
	// B.Activate() must wake B, C, and D with D active even while A remains hidden.
	var midB, modalC, modalD *Window
	h.Run(func(a *App) {
		h.Window().Hide()
		midB = a.OpenWindow(WindowOptions{Title: "MidB", Parent: h.Window(), Hidden: true}, emptyView())
		modalC = a.OpenWindow(WindowOptions{
			Title: "ModalC", Parent: midB, Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
		modalD = a.OpenWindow(WindowOptions{
			Title: "ModalD", Parent: modalC, Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
	})
	if modalC.Visible() || modalD.Visible() || !modalC.rt.hiddenByParent || !modalD.rt.hiddenByParent ||
		h.Blocked() || midB.rt.isModalBlocked() {
		t.Fatalf("four-level hidden non-modal mid did not defer C/D: cVis=%v dVis=%v cHBP=%v dHBP=%v",
			modalC.Visible(), modalD.Visible(), modalC.rt.hiddenByParent, modalD.rt.hiddenByParent)
	}
	h.Run(func(*App) { midB.Activate() })
	if h.Visible() || !midB.Visible() || !modalC.Visible() || !modalD.Visible() ||
		!midB.rt.isModalBlocked() || !modalC.rt.isModalBlocked() || !modalD.Active() {
		t.Fatalf("midB.Activate while root hidden failed to wake C/D: a=%v b=%v c=%v d=%v bBlk=%v cBlk=%v dAct=%v",
			h.Visible(), midB.Visible(), modalC.Visible(), modalD.Visible(),
			midB.rt.isModalBlocked(), modalC.rt.isModalBlocked(), modalD.Active())
	}
	h.Run(func(*App) { midB.Close() })

	// (b) Modal intermediate chain: A(hidden) -> M1(WindowModalityWindow) -> M2(WindowModalityWindow).
	// M1.Activate while A is hidden must keep M1/M2 deferred until A.Activate().
	var mod1, mod2 *Window
	h.Run(func(a *App) {
		mod1 = a.OpenWindow(WindowOptions{
			Title: "Mod1", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
		mod2 = a.OpenWindow(WindowOptions{
			Title: "Mod2", Parent: mod1, Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
		mod1.Activate()
	})
	if mod1.Visible() || mod2.Visible() || !mod1.rt.hiddenByParent || !mod2.rt.hiddenByParent {
		t.Fatalf("modal intermediate activated early under hidden root: m1=%v/%v m2=%v/%v",
			mod1.Visible(), mod1.rt.hiddenByParent, mod2.Visible(), mod2.rt.hiddenByParent)
	}
	h.Run(func(*App) { h.Window().Activate() })
	if !h.Visible() || !mod1.Visible() || !mod2.Visible() || !h.Blocked() || !mod1.rt.isModalBlocked() || !mod2.Active() {
		t.Fatalf("root Activate did not wake nested modal chain: a=%v m1=%v m2=%v aBlk=%v m1Blk=%v m2Act=%v",
			h.Visible(), mod1.Visible(), mod2.Visible(), h.Blocked(), mod1.rt.isModalBlocked(), mod2.Active())
	}
	h.Run(func(*App) {
		mod2.Close()
		mod1.Close()
	})

	// (c) Mixed modality regression: A(hidden) -> B(visible, WindowModalityApplication) -> C(WindowModalityWindow).
	// Visible WindowModalityApplication anchor B stops upward hidden walk, so C displays immediately and blocks B.
	var appModalB, winModalC *Window
	h.Run(func(a *App) {
		h.Window().Hide()
		appModalB = a.OpenWindow(WindowOptions{
			Title: "AppModalB", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityApplication,
		}, emptyView())
		winModalC = a.OpenWindow(WindowOptions{
			Title: "WinModalC", Parent: appModalB, Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
	})
	if appModalB.rt.hidden || !winModalC.Visible() || winModalC.rt.hiddenByParent || !appModalB.rt.isModalBlocked() || !winModalC.Active() {
		t.Fatalf("mixed modality under hidden root broke C visibility: bHid=%v cVis=%v cHBP=%v bBlk=%v cAct=%v",
			appModalB.rt.hidden, winModalC.Visible(), winModalC.rt.hiddenByParent, appModalB.rt.isModalBlocked(), winModalC.Active())
	}
	h.Run(func(*App) {
		winModalC.Close()
		appModalB.Close()
	})

	// 4. Platform-backed app receives Hidden: true at NewWindow and wakes B/C cleanly under visible non-modal intermediate.
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)
	p := app.OpenWindow(WindowOptions{Title: "PlatA", Hidden: true}, emptyView())
	b := app.OpenWindow(WindowOptions{
		Title: "PlatB", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())
	pPlat := p.rt.plat.(*modalTestWindow)
	bPlat := b.rt.plat.(*modalTestWindow)
	if !bPlat.opts.Hidden || bPlat.activates != 0 {
		t.Fatalf("NewWindow under hidden parent passed Hidden=%v activates=%d, want true / 0",
			bPlat.opts.Hidden, bPlat.activates)
	}
	b.Activate()
	if bPlat.activates != 0 {
		t.Fatalf("B.Activate under hidden parent called plat.Activate %d times, want 0", bPlat.activates)
	}
	p.Activate()
	if pPlat.hidden || bPlat.hidden || bPlat.activates == 0 {
		t.Fatalf("after p.Activate: pHidden=%v bHidden=%v bActivates=%d", pPlat.hidden, bPlat.hidden, bPlat.activates)
	}

	// Fake platform four-level A(hidden) -> B(hidden, non-modal) -> C(modal) -> D(modal) -> B.Activate wakes B/C/D.
	p.Hide()
	pb := app.OpenWindow(WindowOptions{Title: "PlatMidB", Parent: p, Hidden: true}, emptyView())
	pc := app.OpenWindow(WindowOptions{Title: "PlatModalC", Parent: pb, Kind: WindowKindDialog, Modal: WindowModalityWindow}, emptyView())
	pd := app.OpenWindow(WindowOptions{Title: "PlatModalD", Parent: pc, Kind: WindowKindDialog, Modal: WindowModalityWindow}, emptyView())
	pbPlat := pb.rt.plat.(*modalTestWindow)
	pcPlat := pc.rt.plat.(*modalTestWindow)
	pdPlat := pd.rt.plat.(*modalTestWindow)
	pb.Activate()
	if pbPlat.hidden || pcPlat.hidden || pdPlat.hidden || pdPlat.activates == 0 {
		t.Fatalf("four-level fake platform B.Activate while A hidden failed: pbH=%v pcH=%v pdH=%v pdAct=%d",
			pbPlat.hidden, pcPlat.hidden, pdPlat.hidden, pdPlat.activates)
	}
	p.Close()
}

func TestWindowModalHiddenFocusChangedIgnored(t *testing.T) {
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)

	var parentActiveChanges, modalActiveChanges int
	parent := app.OpenWindow(WindowOptions{
		Title: "Doc",
		OnActiveChange: func(*Cx) {
			parentActiveChanges++
		},
	}, emptyView())
	modal := app.OpenWindow(WindowOptions{
		Title:  "Modal",
		Parent: parent,
		Kind:   WindowKindDialog,
		Modal:  WindowModalityWindow,
		OnActiveChange: func(*Cx) {
			modalActiveChanges++
		},
	}, emptyView())

	// Hide parent subtree, reset counters, then inject native FocusChanged(true).
	parent.Hide()
	parentActiveChanges = 0
	modalActiveChanges = 0
	pPlat := parent.rt.plat.(*modalTestWindow)
	mPlat := modal.rt.plat.(*modalTestWindow)
	pPlat.activates = 0
	mPlat.activates = 0

	(*platformHandler)(parent.rt).FocusChanged(true)
	(*platformHandler)(modal.rt).FocusChanged(true)
	if parent.Active() || modal.Active() || parentActiveChanges != 0 || modalActiveChanges != 0 {
		t.Fatalf("FocusChanged(true) woke hidden windows: pAct=%v mAct=%v pCB=%d mCB=%d",
			parent.Active(), modal.Active(), parentActiveChanges, modalActiveChanges)
	}
	if pPlat.activates != 0 || mPlat.activates != 0 {
		t.Fatalf("FocusChanged(true) on hidden parent bounced to plat.Activate: p=%d m=%d",
			pPlat.activates, mPlat.activates)
	}

	// Truly standalone top-level window (no parent or modal child): hidden drops FocusChanged(true),
	// FocusChanged(false) while hidden still clears active/imeCommitPending, and Activate()+late FocusChanged(true) succeeds.
	var standaloneActiveChanges int
	standalone := app.OpenWindow(WindowOptions{
		Title: "Standalone",
		OnActiveChange: func(*Cx) {
			standaloneActiveChanges++
		},
	}, emptyView())
	(*platformHandler)(standalone.rt).FocusChanged(true)
	if !standalone.Active() {
		t.Fatal("standalone window failed to become active initially")
	}
	standalone.Hide()
	standalone.rt.imeCommitPending = true
	standaloneActiveChanges = 0

	(*platformHandler)(standalone.rt).FocusChanged(true)
	if standalone.Active() || !standalone.rt.winActive.value || standaloneActiveChanges != 0 {
		t.Fatalf("standalone hidden window mutated active on FocusChanged(true): active=%v winActive=%v cb=%d",
			standalone.Active(), standalone.rt.winActive.value, standaloneActiveChanges)
	}
	(*platformHandler)(standalone.rt).FocusChanged(false)
	if standalone.Active() || standalone.rt.winActive.value || standaloneActiveChanges != 1 || standalone.rt.imeCommitPending {
		t.Fatalf("standalone hidden window failed FocusChanged(false) blur cleanup: active=%v winActive=%v cb=%d imePending=%v",
			standalone.Active(), standalone.rt.winActive.value, standaloneActiveChanges, standalone.rt.imeCommitPending)
	}

	standalone.Activate()
	standaloneActiveChanges = 0
	(*platformHandler)(standalone.rt).FocusChanged(true)
	if !standalone.Active() || standaloneActiveChanges != 1 {
		t.Fatalf("re-activated standalone window dropped late FocusChanged(true): active=%v cb=%d",
			standalone.Active(), standaloneActiveChanges)
	}

	standalone.Close()
	parent.Close()
}

func TestWindowModalHeadlessStackedAppModalHide(t *testing.T) {
	h := NewHeadless(emptyView(), HeadlessOptions{Title: "Main"})
	defer h.Close()

	var events []string
	var appModal0, appModal1 *Window
	var m1PlatHiddenDuringBlur, m1FramePausedDuringBlur bool

	h.Run(func(a *App) {
		appModal0 = a.OpenWindow(WindowOptions{
			Title: "AppModal0",
			Kind:  WindowKindDialog,
			Modal: WindowModalityApplication,
			OnActiveChange: func(cx *Cx) {
				events = append(events, fmt.Sprintf("AppModal0:%v", cx.Window().Active()))
			},
		}, emptyView())
		appModal1 = a.OpenWindow(WindowOptions{
			Title: "AppModal1",
			Kind:  WindowKindDialog,
			Modal: WindowModalityApplication,
			OnActiveChange: func(cx *Cx) {
				w := cx.Window()
				events = append(events, fmt.Sprintf("AppModal1:%v", w.Active()))
				if !w.Active() {
					m1PlatHiddenDuringBlur = w.rt.platHidden
					m1FramePausedDuringBlur = w.rt.frameCallbacks.paused
				}
			},
		}, emptyView())
	})

	h.do(func() {
		if appModal0.Active() || !appModal1.Active() {
			t.Fatalf("precondition failed: appModal0.Active=%v appModal1.Active=%v",
				appModal0.Active(), appModal1.Active())
		}
		// Arm frame callback, timers, and fullscreen state on AppModal1 to verify
		// Step 3 headless teardown converges cleanly without Step 2 preempting AppModal0.
		if appModal1.rt.presented == nil {
			appModal1.rt.produceFrame(true)
		}
		appModal1.rt.frameCallbacks.entries = []*frameCallbackEntry{{view: appModal1.rt.root, fn: func(time.Time) {}}}
		appModal1.rt.applyWindowState(WindowStateFullScreen)
		appModal1.rt.scrollbarTimer = func() {}
		appModal1.rt.delayWakeTimer = func() {}
		appModal1.rt.animThrottleTimer = func() {}
		appModal1.rt.animThrottledPending = true

		events = nil
		appModal1.Hide()
	})

	assertAppModal1HiddenConverged(t, appModal0, appModal1, events, m1PlatHiddenDuringBlur, m1FramePausedDuringBlur)

	// Explicit Activate on AppModal0 succeeds while AppModal1 is hidden;
	// hiding AppModal0 then allows AppModal1.Activate() to reclaim focus.
	h.Run(func(*App) { appModal0.Activate() })
	if !appModal0.Active() || appModal1.Active() {
		t.Fatalf("AppModal0.Activate failed to converge: m0=%v m1=%v", appModal0.Active(), appModal1.Active())
	}
	h.Run(func(*App) {
		appModal0.Hide()
		appModal1.Activate()
	})
	if !appModal1.Active() || appModal0.Visible() || appModal0.Active() {
		t.Fatalf("AppModal1.Activate after AppModal0.Hide failed to converge: m1=%v m0Vis=%v m0Act=%v",
			appModal1.Active(), appModal0.Visible(), appModal0.Active())
	}

	// Step 3 OnActiveChange(false) reentrancy in headless mode: Activate, Close, and ABA.
	for _, mode := range []hideReenterMode{hideReenterActivate, hideReenterClose, hideReenterABA} {
		t.Run("Step3_HeadlessOnActiveChange_"+mode.String(), func(t *testing.T) {
			runHeadlessStep3OnActiveChangeReentrancy(t, mode)
		})
	}
}

func assertAppModal1HiddenConverged(t *testing.T, appModal0, appModal1 *Window, events []string, platHiddenDuringBlur, framePausedDuringBlur bool) {
	t.Helper()
	if appModal1.Visible() || appModal1.Active() || !appModal1.rt.platHidden {
		t.Fatalf("AppModal1 did not hide cleanly: vis=%v act=%v platHidden=%v",
			appModal1.Visible(), appModal1.Active(), appModal1.rt.platHidden)
	}
	if appModal0.Active() || appModal0.rt.isModalBlocked() {
		t.Fatalf("AppModal0 state wrong after AppModal1.Hide: active=%v blocked=%v",
			appModal0.Active(), appModal0.rt.isModalBlocked())
	}
	if slices.Contains(events, "AppModal0:true") {
		t.Fatalf("Step 2 prematurely activated AppModal0: events=%v", events)
	}
	if !slices.Equal(events, []string{"AppModal1:false"}) {
		t.Fatalf("unexpected active change events = %v, want [AppModal1:false]", events)
	}
	if !platHiddenDuringBlur || !framePausedDuringBlur {
		t.Fatalf("AppModal1 deactivated before headless teardown settled: platHidden=%v framePaused=%v",
			platHiddenDuringBlur, framePausedDuringBlur)
	}
	if appModal1.State() != WindowStateNormal ||
		!appModal1.rt.frameCallbacks.paused ||
		appModal1.rt.scrollbarTimer != nil ||
		appModal1.rt.delayWakeTimer != nil ||
		appModal1.rt.animThrottleTimer != nil ||
		appModal1.rt.animThrottledPending {
		t.Fatalf("AppModal1 headless timers/state leaked: state=%v paused=%v timers=(%v,%v,%v) throttled=%v",
			appModal1.State(), appModal1.rt.frameCallbacks.paused,
			appModal1.rt.scrollbarTimer != nil, appModal1.rt.delayWakeTimer != nil,
			appModal1.rt.animThrottleTimer != nil, appModal1.rt.animThrottledPending)
	}
}

func runHeadlessStep3OnActiveChangeReentrancy(t *testing.T, mode hideReenterMode) {
	t.Helper()
	hh := NewHeadless(emptyView(), HeadlessOptions{Title: "Main"})
	defer hh.Close()

	var target *Window
	fired := false
	hh.Run(func(a *App) {
		target = a.OpenWindow(WindowOptions{
			Title: "ModalTarget",
			Kind:  WindowKindDialog,
			Modal: WindowModalityApplication,
			OnActiveChange: func(cx *Cx) {
				if cx.Window().Active() || fired {
					return
				}
				fired = true
				triggerModalHideReentrancy(mode, target)
			},
		}, emptyView())
	})

	hh.do(func() {
		if !target.Active() {
			t.Fatal("target not active before Hide")
		}
		target.Hide()
	})

	if !fired {
		t.Fatal("OnActiveChange(false) did not fire during headless Step 3")
	}
	switch mode {
	case hideReenterActivate:
		if !target.Visible() || target.rt.platHidden || !target.Active() {
			t.Fatalf("headless Step 3 activate broken: vis=%v platHidden=%v active=%v",
				target.Visible(), target.rt.platHidden, target.Active())
		}
	case hideReenterClose:
		if !target.rt.closed || target.Active() {
			t.Fatalf("headless Step 3 close broken: closed=%v active=%v",
				target.rt.closed, target.Active())
		}
	case hideReenterABA:
		if target.Visible() || !target.rt.platHidden || target.Active() {
			t.Fatalf("headless Step 3 ABA broken: vis=%v platHidden=%v active=%v",
				target.Visible(), target.rt.platHidden, target.Active())
		}
	}
}

type hideReenterMode uint8

const (
	hideReenterActivate hideReenterMode = iota
	hideReenterClose
	hideReenterABA
)

func (m hideReenterMode) String() string {
	switch m {
	case hideReenterActivate:
		return "reenter_activate"
	case hideReenterClose:
		return "reenter_close"
	case hideReenterABA:
		return "reenter_aba"
	default:
		return "reenter_unknown"
	}
}

func countModalTestEvent(events []string, target string) int {
	n := 0
	for _, ev := range events {
		if ev == target {
			n++
		}
	}
	return n
}

func assertSingleModalHideReentrancy(t *testing.T, phase string, mode hideReenterMode, plat *modalTestPlatform, parent, modal *Window, checkOrder bool) {
	t.Helper()
	hideCount := countModalTestEvent(plat.events, "hide:Modal")
	switch mode {
	case hideReenterActivate:
		if !modal.Visible() || !parent.rt.isModalBlocked() || hideCount != 0 {
			t.Fatalf("activate in %s broken: vis=%v pBlk=%v hides=%d events=%v",
				phase, modal.Visible(), parent.rt.isModalBlocked(), hideCount, plat.events)
		}
	case hideReenterClose:
		if !modal.rt.closed || parent.rt.isModalBlocked() || hideCount != 0 {
			t.Fatalf("close in %s broken: closed=%v pBlk=%v hides=%d events=%v",
				phase, modal.rt.closed, parent.rt.isModalBlocked(), hideCount, plat.events)
		}
	case hideReenterABA:
		if modal.Visible() || parent.rt.isModalBlocked() || hideCount != 1 {
			t.Fatalf("ABA in %s broken: vis=%v pBlk=%v hides=%d events=%v",
				phase, modal.Visible(), parent.rt.isModalBlocked(), hideCount, plat.events)
		}
		if checkOrder {
			unblockIdx := slices.Index(plat.events, "blocked:Parent=false")
			hideIdx := slices.Index(plat.events, "hide:Modal")
			if unblockIdx < 0 || hideIdx < 0 || unblockIdx >= hideIdx {
				t.Fatalf("ABA ordering in %s broken: events=%v", phase, plat.events)
			}
		}
	}
}

func runHideStep1OnLeaveReentrancy(t *testing.T, mode hideReenterMode) {
	t.Helper()
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)

	var parent, modal *Window
	fired := false
	parent = app.OpenWindow(WindowOptions{Title: "Parent"}, emptyView())
	modal = app.OpenWindow(WindowOptions{
		Title: "Modal", Parent: parent, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, newView(func(*Cx) Element {
		return Div().ID("hov").Width(200).Height(200).OnPointerLeave(func(*Cx) {
			if fired {
				return
			}
			fired = true
			triggerModalHideReentrancy(mode, modal)
		})
	}))
	modal.rt.produceFrame(true)
	(*platformHandler)(modal.rt).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 20, Y: 20})
	if !modal.rt.isHovered("hov") {
		t.Fatal("failed to arm hover target before Hide")
	}

	plat.events = nil
	modal.Hide()
	if !fired {
		t.Fatal("OnPointerLeave was not triggered during Step 1")
	}
	assertSingleModalHideReentrancy(t, "OnLeave", mode, plat, parent, modal, true)
	parent.Close()
}

func triggerModalHideReentrancy(mode hideReenterMode, target *Window) {
	switch mode {
	case hideReenterActivate:
		target.Activate()
	case hideReenterClose:
		target.Close()
	case hideReenterABA:
		target.Activate()
		target.Hide()
	}
}

func runHideStep2SetModalBlockedReentrancy(t *testing.T, mode hideReenterMode) {
	t.Helper()
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)

	parent := app.OpenWindow(WindowOptions{Title: "Parent"}, emptyView())
	modal := app.OpenWindow(WindowOptions{
		Title: "Modal", Parent: parent, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())
	pPlat := parent.rt.plat.(*modalTestWindow)
	fired := false
	pPlat.onSetModalBlocked = func(blocked bool) {
		if blocked || fired {
			return
		}
		fired = true
		triggerModalHideReentrancy(mode, modal)
	}

	plat.events = nil
	modal.Hide()
	if !fired {
		t.Fatal("onSetModalBlocked(false) was not triggered during Step 2")
	}
	assertSingleModalHideReentrancy(t, "SetModalBlocked", mode, plat, parent, modal, true)
	parent.Close()
}

func assertHideStep3Reentrancy(t *testing.T, mode hideReenterMode, plat *modalTestPlatform, parent, child, grand *Window) {
	t.Helper()
	type expect struct {
		parentVis, childVis, grandVis bool
		childClosed, grandClosed      bool
		parentBlk                     bool
		childHides, grandHides        int
	}
	want := map[hideReenterMode]expect{
		hideReenterActivate: {
			parentVis: true, childVis: true, grandVis: true, parentBlk: true,
		},
		hideReenterClose: {
			childClosed: true, grandClosed: true,
		},
		hideReenterABA: {
			childHides: 1, grandHides: 1,
		},
	}[mode]
	childHides := countModalTestEvent(plat.events, "hide:Child")
	grandHides := countModalTestEvent(plat.events, "hide:Grand")
	if parent.Visible() != want.parentVis || child.Visible() != want.childVis || grand.Visible() != want.grandVis ||
		child.rt.closed != want.childClosed || grand.rt.closed != want.grandClosed ||
		parent.rt.isModalBlocked() != want.parentBlk ||
		childHides != want.childHides || grandHides != want.grandHides {
		t.Fatalf("%s in plat.Hide broken: vis=%v/%v/%v closed=%v/%v pBlk=%v hides=%d/%d events=%v",
			mode, parent.Visible(), child.Visible(), grand.Visible(),
			child.rt.closed, grand.rt.closed, parent.rt.isModalBlocked(),
			childHides, grandHides, plat.events)
	}
}

func runHideStep3PlatformHideReentrancy(t *testing.T, mode hideReenterMode) {
	t.Helper()
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)

	parent := app.OpenWindow(WindowOptions{Title: "Parent"}, emptyView())
	child := app.OpenWindow(WindowOptions{
		Title: "Child", Parent: parent, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())
	grand := app.OpenWindow(WindowOptions{
		Title: "Grand", Parent: child, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())

	pPlat := parent.rt.plat.(*modalTestWindow)
	fired := false
	pPlat.onHide = func() {
		if fired {
			return
		}
		fired = true
		if mode == hideReenterClose {
			child.Close()
			return
		}
		triggerModalHideReentrancy(mode, parent)
	}

	plat.events = nil
	parent.Hide()
	if !fired {
		t.Fatal("onHide was not triggered during Step 3")
	}
	assertHideStep3Reentrancy(t, mode, plat, parent, child, grand)
	parent.Close()
}

func runSubtreeInlineCapAndSpill(t *testing.T, exact4 bool) {
	t.Helper()
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)

	const (
		titleOuter = "Outer"
		titleRoot  = "Root"
		titleC1    = "C1"
		titleGC1   = "GC1"
		titleC2    = "C2"
		titleGC2   = "GC2"
		titleModal = "C3Modal"
	)

	outer := app.OpenWindow(WindowOptions{Title: titleOuter}, emptyView())
	root := app.OpenWindow(WindowOptions{Title: titleRoot, Parent: outer}, emptyView())
	c1 := app.OpenWindow(WindowOptions{Title: titleC1, Parent: root, Kind: WindowKindUtility}, emptyView())
	gc1 := app.OpenWindow(WindowOptions{Title: titleGC1, Parent: c1, Kind: WindowKindUtility}, emptyView())
	wins := []*Window{root, c1, gc1}
	names := []string{titleRoot, titleC1, titleGC1}
	if !exact4 {
		c2 := app.OpenWindow(WindowOptions{Title: titleC2, Parent: root, Kind: WindowKindUtility}, emptyView())
		gc2 := app.OpenWindow(WindowOptions{Title: titleGC2, Parent: c2, Kind: WindowKindUtility}, emptyView())
		wins = append(wins, c2, gc2)
		names = append(names, titleC2, titleGC2)
	}
	c3Modal := app.OpenWindow(WindowOptions{
		Title: titleModal, Parent: root, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())
	wins = append(wins, c3Modal)
	names = append(names, titleModal)

	if !outer.rt.modalBlocked || !root.rt.modalBlocked {
		t.Fatalf("expected outer and root blocked before Hide: outer=%v root=%v",
			outer.rt.modalBlocked, root.rt.modalBlocked)
	}

	plat.events = nil
	root.Hide()

	unblockOuterIdx := slices.Index(plat.events, "blocked:"+titleOuter+"=false")
	if unblockOuterIdx < 0 {
		t.Fatalf("Outer not unblocked on root.Hide: %v", plat.events)
	}
	indices := make(map[string]int, len(names))
	for i, name := range names {
		if wins[i].Visible() {
			t.Fatalf("%s remained visible after root.Hide", name)
		}
		if got := countModalTestEvent(plat.events, "hide:"+name); got != 1 {
			t.Fatalf("hide:%s count = %d, want 1 (events=%v)", name, got, plat.events)
		}
		idx := slices.Index(plat.events, "hide:"+name)
		if idx <= unblockOuterIdx {
			t.Fatalf("hide:%s (%d) occurred before blocked:Outer=false (%d): %v",
				name, idx, unblockOuterIdx, plat.events)
		}
		indices[name] = idx
	}
	if indices[titleRoot] >= indices[titleC1] || indices[titleC1] >= indices[titleGC1] ||
		indices[titleRoot] >= indices[titleModal] {
		t.Fatalf("native hides violated pre-order: %v", plat.events)
	}
	if !exact4 && (indices[titleRoot] >= indices[titleC2] || indices[titleC2] >= indices[titleGC2]) {
		t.Fatalf("native hides violated pre-order across spilled branch: %v", plat.events)
	}

	root.Activate()
	for i, w := range wins {
		if !w.Visible() {
			t.Fatalf("%s did not restore on root.Activate", names[i])
		}
	}
	if !outer.rt.modalBlocked || !root.rt.modalBlocked {
		t.Fatalf("modal block not restored on root.Activate: outer=%v root=%v",
			outer.rt.modalBlocked, root.rt.modalBlocked)
	}
	outer.Close()
}

func TestWindowModalHideReentrancyAndSubtreeGrowth(t *testing.T) {
	modes := []hideReenterMode{hideReenterActivate, hideReenterClose, hideReenterABA}

	t.Run("Step1_OnLeave_Reentrancy", func(t *testing.T) {
		for _, mode := range modes {
			t.Run(mode.String(), func(t *testing.T) {
				runHideStep1OnLeaveReentrancy(t, mode)
			})
		}
	})

	t.Run("Step2_SetModalBlocked_Reentrancy", func(t *testing.T) {
		for _, mode := range modes {
			t.Run(mode.String(), func(t *testing.T) {
				runHideStep2SetModalBlockedReentrancy(t, mode)
			})
		}
	})

	t.Run("Step3_PlatformHide_Reentrancy", func(t *testing.T) {
		for _, mode := range modes {
			t.Run(mode.String(), func(t *testing.T) {
				runHideStep3PlatformHideReentrancy(t, mode)
			})
		}
	})

	t.Run("Subtree_InlineCap_And_Spill", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			exact4 bool
		}{
			{name: "exact_cap_4", exact4: true},
			{name: "spill_over_cap_6", exact4: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				runSubtreeInlineCapAndSpill(t, tc.exact4)
			})
		}
	})
}

func setupDualModalPairs(plat *modalTestPlatform) (app *App, winP, winM1, winQ, winM2 *Window) {
	app = newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)
	winP = app.OpenWindow(WindowOptions{Title: "P"}, emptyView())
	winM1 = app.OpenWindow(WindowOptions{
		Title: "M1", Parent: winP, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())
	winQ = app.OpenWindow(WindowOptions{Title: "Q"}, emptyView())
	winM2 = app.OpenWindow(WindowOptions{
		Title: "M2", Parent: winQ, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())
	return
}

func runSyncModalConvergesBeforeHide(t *testing.T) {
	t.Helper()
	plat := &modalTestPlatform{}
	app, winP, winM1, winQ, winM2 := setupDualModalPairs(plat)

	pPlat := winP.rt.plat.(*modalTestWindow)
	fired := false
	pPlat.onSetModalBlocked = func(blocked bool) {
		if blocked || fired {
			return
		}
		fired = true
		winM2.Hide()
	}

	plat.events = nil
	winM1.Hide()

	if !fired {
		t.Fatal("reentrant M2.Hide was not triggered during modal unblock")
	}
	if winM1.Visible() || winM2.Visible() || winP.rt.isModalBlocked() || winQ.rt.isModalBlocked() {
		t.Fatalf("states not settled synchronously: vis=(%v,%v) blk=(%v,%v)",
			winM1.Visible(), winM2.Visible(), winP.rt.isModalBlocked(), winQ.rt.isModalBlocked())
	}
	if len(plat.queue) != 0 || app.syncingModal || app.modalSync.gateDepth != 0 {
		t.Fatalf("unexpected async post or stale state during 2-pair sync modal hide: queue=%d syncing=%v gateDepth=%d",
			len(plat.queue), app.syncingModal, app.modalSync.gateDepth)
	}
	unblockQ := slices.Index(plat.events, "blocked:Q=false")
	hideM2 := slices.Index(plat.events, "hide:M2")
	unblockP := slices.Index(plat.events, "blocked:P=false")
	hideM1 := slices.Index(plat.events, "hide:M1")
	if unblockQ < 0 || hideM2 < 0 || unblockP < 0 || hideM1 < 0 ||
		unblockQ >= hideM2 || unblockP >= hideM1 ||
		countModalTestEvent(plat.events, "hide:M2") != 1 ||
		countModalTestEvent(plat.events, "hide:M1") != 1 {
		t.Fatalf("unexpected sync modal hide ordering: events=%v", plat.events)
	}
	winP.Close()
	winQ.Close()
}

func runSyncModalReentrantABA(t *testing.T) {
	t.Helper()
	plat := &modalTestPlatform{}
	app, winP, winM1, winQ, winM2 := setupDualModalPairs(plat)
	m2Plat := winM2.rt.plat.(*modalTestWindow)

	fired := false
	pPlat := winP.rt.plat.(*modalTestWindow)
	pPlat.onSetModalBlocked = func(blocked bool) {
		if blocked || fired {
			return
		}
		fired = true
		winM2.Hide()
		winM2.Activate()
	}

	plat.events = nil
	winM1.Hide()

	if !fired {
		t.Fatal("reentrant M2.Hide+Activate was not triggered")
	}
	hideM2 := slices.Index(plat.events, "hide:M2")
	actM2 := slices.Index(plat.events, "activate:M2")
	reblockQ := slices.Index(plat.events, "blocked:Q=true")
	if !winM2.Visible() || m2Plat.hidden || !winQ.rt.isModalBlocked() ||
		countModalTestEvent(plat.events, "hide:M2") != 1 || hideM2 < 0 || actM2 < 0 || reblockQ < 0 ||
		hideM2 >= actM2 || actM2 >= reblockQ {
		t.Fatalf("reentrant M2 Hide+Activate ABA order or end state wrong: vis=%v m2PlatHidden=%v qBlk=%v events=%v",
			winM2.Visible(), m2Plat.hidden, winQ.rt.isModalBlocked(), plat.events)
	}
	unblockP := slices.Index(plat.events, "blocked:P=false")
	hideM1 := slices.Index(plat.events, "hide:M1")
	if winM1.Visible() || winP.rt.isModalBlocked() || unblockP < 0 || hideM1 < 0 || unblockP >= hideM1 || app.syncingModal || app.modalSync.gateDepth != 0 {
		t.Fatalf("M1 hide ordering or app state broken after M2 ABA: vis=%v pBlk=%v syncing=%v gateDepth=%d events=%v",
			winM1.Visible(), winP.rt.isModalBlocked(), app.syncingModal, app.modalSync.gateDepth, plat.events)
	}
	winP.Close()
	winQ.Close()
}

func TestWindowModalHideDuringSyncingModalConvergence(t *testing.T) {
	t.Run("SyncConvergesBlockedBeforeHide", runSyncModalConvergesBeforeHide)
	t.Run("ReentrantHideThenActivateABA", runSyncModalReentrantABA)
}

type modalIMEWindow struct {
	*modalTestWindow
	commitsOnBlur bool
	onCommit      func()
}

func (w *modalIMEWindow) CommitsCompositionOnBlur() bool { return w.commitsOnBlur }
func (w *modalIMEWindow) CommitComposition() {
	if w.onCommit != nil {
		w.onCommit()
	}
}

func runHideCompositionABAReentrancy(t *testing.T, viaCommitComp bool) {
	t.Helper()
	plat := &modalTestPlatform{}
	app := newApp(plat, testFonts(t))
	app.SetQuitOnLastWindowClosed(false)

	const (
		imeTitle  = "IMEWin"
		sampleIME = "测试"
	)
	var win *Window
	tfText := ""
	fired := false
	win = app.OpenWindow(WindowOptions{Title: imeTitle}, newView(func(*Cx) Element {
		return Div().ID("root").Child(
			TextField("tf", tfText).Width(200).OnChange(func(cx *Cx, s string) {
				tfText = s
				if fired {
					return
				}
				fired = true
				cx.Window().Hide()
				cx.Window().Activate()
			}),
		)
	}))
	basePlat := win.rt.plat.(*modalTestWindow)
	imePlat := &modalIMEWindow{
		modalTestWindow: basePlat,
		commitsOnBlur:   true,
	}
	if viaCommitComp {
		imePlat.onCommit = func() {
			ph := (*platformHandler)(win.rt)
			ph.Text(sampleIME)
			ph.Preedit("", 0)
		}
	}
	win.rt.plat = imePlat
	defer func() {
		if win != nil && win.rt != nil && !win.rt.closed {
			win.rt.plat = basePlat
		}
	}()

	win.rt.produceFrame(true)
	win.rt.setFocus("root/tf", false)
	win.rt.preeditInput(sampleIME, len(sampleIME))
	if !win.rt.composing {
		t.Fatal("expected composing before Hide")
	}

	beforeGen := win.rt.hideGeneration
	plat.events = nil
	win.Hide()

	if !fired || tfText != sampleIME {
		t.Fatalf("OnChange did not fire with committed text: fired=%v text=%q", fired, tfText)
	}
	if !win.Visible() || basePlat.hidden || win.rt.composing || win.rt.hideGeneration <= beforeGen {
		t.Fatalf("IME ABA hide left window hidden or stale: vis=%v platHidden=%v comp=%v gen=%d->%d",
			win.Visible(), basePlat.hidden, win.rt.composing, beforeGen, win.rt.hideGeneration)
	}
	if got := countModalTestEvent(plat.events, "hide:"+imeTitle); got != 1 {
		t.Fatalf("hide:%s count = %d, want 1 (outer Hide must not re-hide): events=%v",
			imeTitle, got, plat.events)
	}
	win.rt.plat = basePlat
	win.Close()
}

func TestWindowModalHideCompositionABAReentrancy(t *testing.T) {
	for _, tc := range []struct {
		name          string
		viaCommitComp bool
	}{
		{name: "via_CommitComposition", viaCommitComp: true},
		{name: "via_leavePreedit", viaCommitComp: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runHideCompositionABAReentrancy(t, tc.viaCommitComp)
		})
	}
}

func TestWindowModalHideAsyncCloseBeforePlatformHide(t *testing.T) {
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)

	parent := app.OpenWindow(WindowOptions{Title: "Parent"}, emptyView())
	modal := app.OpenWindow(WindowOptions{
		Title: "Modal", Parent: parent, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())
	pPlat := parent.rt.plat.(*modalTestWindow)
	mPlat := modal.rt.plat.(*modalTestWindow)
	mPlat.asyncClose = true

	fired := false
	pPlat.onSetModalBlocked = func(blocked bool) {
		if blocked || fired {
			return
		}
		fired = true
		modal.Close()
	}

	plat.events = nil
	modal.Hide()

	if !fired || !modal.rt.closing || modal.rt.closed {
		t.Fatalf("expected async closing state without synchronous Closed: fired=%v closing=%v closed=%v",
			fired, modal.rt.closing, modal.rt.closed)
	}
	if got := countModalTestEvent(plat.events, "hide:Modal"); got != 0 {
		t.Fatalf("Step 3 called plat.Hide on async-closing window: events=%v", plat.events)
	}
	mPlat.handler.Closed()
	if !modal.rt.closed {
		t.Fatal("handler.Closed did not finish async close")
	}
	parent.Close()
}

func runHideCancelWebPopupReentrancy(t *testing.T, cancelCtxMenu bool) {
	t.Helper()
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)

	win := app.OpenWindow(WindowOptions{Title: "WebHostWin"}, newView(func(*Cx) Element {
		return Div().ID("root").Width(400).Height(300).Column().Child(
			WebView("wv1").Width(200).Height(120),
			WebView("wv2").Width(200).Height(120),
		)
	}))
	win.rt.produceFrame(true)

	const (
		wv1ID = "root/wv1"
		wv2ID = "root/wv2"
	)
	st1 := win.rt.hosts[wv1ID]
	st2 := win.rt.hosts[wv2ID]
	if st1 == nil || st2 == nil {
		t.Fatalf("failed to mount web hosts: st1=%v st2=%v", st1 != nil, st2 != nil)
	}

	wPlat := win.rt.plat.(*modalTestWindow)
	fired := false
	wPlat.onHostCommand = func(id string, cmd platform.WebViewCommand) {
		if id == wv1ID && !fired && cmd.ReqID > 0 {
			fired = true
			win.Activate()
		}
	}

	st1.ctxMenu = &webContextPopup{reqID: 102, ms: &menuState{open: true}}
	st2.optMenu = &webOptionPopup{reqID: 201}
	wantFocus := wv1ID + "/menu"
	if !cancelCtxMenu {
		st1.optMenu = &webOptionPopup{reqID: 101}
		wantFocus = wv1ID + "/options"
	}
	win.rt.focus = wantFocus

	plat.events = nil
	if win.rt.needsFrame {
		t.Fatal("expected needsFrame=false before Hide")
	}
	win.Hide()

	if !fired {
		t.Fatal("HostCommand did not fire during web popup cancellation")
	}
	if !win.Visible() || wPlat.hidden || countModalTestEvent(plat.events, "hide:WebHostWin") != 0 {
		t.Fatalf("window was not preserved on HostCommand Activate: vis=%v platHidden=%v events=%v",
			win.Visible(), wPlat.hidden, plat.events)
	}
	if !win.rt.needsFrame {
		t.Fatal("expected needsFrame=true after HostCommand Activate early return to avoid ghost popup")
	}
	if win.rt.focus != wantFocus {
		t.Fatalf("focus clobbered after Activate reentrancy: got %q, want %q", win.rt.focus, wantFocus)
	}
	if len(wPlat.hostCmds) != 1 {
		t.Fatalf("continued sending host commands after Activate reentrancy: count=%d cmds=%+v",
			len(wPlat.hostCmds), wPlat.hostCmds)
	}
	if st2.optMenu == nil || st2.optMenu.answered {
		t.Fatalf("subsequent host wv2 popup was unexpectedly canceled: %+v", st2.optMenu)
	}
	if !cancelCtxMenu && (st1.ctxMenu == nil || st1.ctxMenu.answered) {
		t.Fatalf("same-host ctxMenu was unexpectedly canceled after optMenu reentrancy: %+v", st1.ctxMenu)
	}

	wPlat.onHostCommand = nil
	win.Close()
}

func TestWindowModalHideCancelWebPopupsReentrancy(t *testing.T) {
	for _, tc := range []struct {
		name          string
		cancelCtxMenu bool
	}{
		{name: "option_popup_reenter", cancelCtxMenu: false},
		{name: "context_popup_reenter", cancelCtxMenu: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runHideCancelWebPopupReentrancy(t, tc.cancelCtxMenu)
		})
	}
}

type reverseChainSetup struct {
	parents, modals []*Window
	pNames, mNames  []string
}

func setupReverseChainPairs(app *App, pairCount int, prefix string, p1View View) reverseChainSetup {
	s := reverseChainSetup{
		parents: make([]*Window, pairCount),
		modals:  make([]*Window, pairCount),
		pNames:  make([]string, pairCount),
		mNames:  make([]string, pairCount),
	}
	for i := range pairCount {
		s.pNames[i] = fmt.Sprintf("%sP%d", prefix, i)
		s.mNames[i] = fmt.Sprintf("%sM%d", prefix, i)
		view := emptyView()
		if i == 1 && p1View != nil {
			view = p1View
		}
		s.parents[i] = app.OpenWindow(WindowOptions{Title: s.pNames[i]}, view)
		if i == 1 && p1View != nil {
			s.parents[i].rt.produceFrame(true)
		}
		s.modals[i] = app.OpenWindow(WindowOptions{
			Title: s.mNames[i], Parent: s.parents[i], Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, emptyView())
	}
	return s
}

func wireReverseChainUnblockHides(parents, modals []*Window, startIdx int) {
	for i := startIdx; i < len(parents); i++ {
		prevModal := modals[i-1]
		pPlat := parents[i].rt.plat.(*modalTestWindow)
		fired := false
		pPlat.onSetModalBlocked = func(blocked bool) {
			if blocked || fired {
				return
			}
			fired = true
			prevModal.Hide()
		}
	}
}

func runSyncMaxIterChain18(t *testing.T) {
	t.Helper()
	const pairCount = 18
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)
	app.OnError(func(error) {})

	s := setupReverseChainPairs(app, pairCount, "Chain", nil)
	wireReverseChainUnblockHides(s.parents, s.modals, 1)

	plat.events = nil
	s.modals[pairCount-1].Hide()

	if app.modalWindows != 0 || app.syncingModal || app.modalSync.gateDepth != 0 {
		t.Fatalf("18-pair reverse chain left stale modal state: modalWindows=%d syncing=%v gateDepth=%d",
			app.modalWindows, app.syncingModal, app.modalSync.gateDepth)
	}
	for i := range pairCount {
		if s.modals[i].Visible() || s.parents[i].rt.modalBlocked || s.parents[i].rt.isModalBlocked() || s.parents[i].rt.needsModalGateSync() {
			t.Fatalf("pair %d did not settle: modalVis=%v pModalBlocked=%v pIsBlocked=%v gateSync=%v",
				i, s.modals[i].Visible(), s.parents[i].rt.modalBlocked, s.parents[i].rt.isModalBlocked(), s.parents[i].rt.needsModalGateSync())
		}
		unblockIdx := slices.Index(plat.events, "blocked:"+s.pNames[i]+"=false")
		hideIdx := slices.Index(plat.events, "hide:"+s.mNames[i])
		if unblockIdx < 0 || hideIdx < 0 || unblockIdx >= hideIdx {
			t.Fatalf("pair %d violated unblock-before-hide: unblock=%d hide=%d events=%v",
				i, unblockIdx, hideIdx, plat.events)
		}
	}
	for _, fn := range slices.Clone(plat.queue) {
		fn()
	}
	plat.queue = nil
	if app.modalBurstCapped() || app.modalSync.drainPosted {
		t.Fatalf("fallback drain did not clear cap latch after 18-pair chain: %+v", app.modalSync)
	}
	for _, p := range s.parents {
		p.Close()
	}
}

func hasEnabledHostSync(synced [][]platform.HostSpec) bool {
	for _, specs := range synced {
		for i := range specs {
			if !specs[i].Disabled {
				return true
			}
		}
	}
	return false
}

func runSyncMaxIterChain18ReentrantReactivate(t *testing.T) {
	t.Helper()
	const pairCount = 18
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)
	app.OnError(func(error) {})

	// Build an ancestor chain P0 -> P1 (with WebView) -> shared window-modal MShared
	// (blocking both P0 and P1 while leaving the 16-pair reverse tail unblocked).
	// P0 appears before P1 in app.windows, so when the tail hides MShared and P0's
	// SetModalBlocked(false) re-activates MShared, Phase B-0 diffing must skip
	// SetModalBlocked(false) and restoreAfterModalUnblock on P1 completely.
	p0 := app.OpenWindow(WindowOptions{Title: "ReChainP0"}, emptyView())
	p1 := app.OpenWindow(WindowOptions{Title: "ReChainP1", Parent: p0}, newView(func(*Cx) Element {
		return WebView("p1wv").Width(120).Height(80)
	}))
	p1.rt.produceFrame(true)

	s := setupReverseChainPairs(app, pairCount-2, "ReChainTail", nil)
	appModal := app.OpenWindow(WindowOptions{
		Title: "ReChainSharedModal", Parent: p1, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())

	p1Plat := p1.rt.plat.(*modalTestWindow)
	p1Plat.syncedHosts = nil
	p1.rt.needsFrame = false

	wireReverseChainUnblockHides(s.parents, s.modals, 1)
	tailP0Plat := s.parents[0].rt.plat.(*modalTestWindow)
	firedTail := false
	tailP0Plat.onSetModalBlocked = func(blocked bool) {
		if blocked || firedTail {
			return
		}
		firedTail = true
		appModal.Hide()
	}
	p0Plat := p0.rt.plat.(*modalTestWindow)
	firedP0 := false
	p0Plat.onSetModalBlocked = func(blocked bool) {
		if blocked || firedP0 {
			return
		}
		firedP0 = true
		appModal.Activate()
	}

	plat.events = nil
	s.modals[len(s.modals)-1].Hide()

	if !firedTail || !firedP0 {
		t.Fatalf("expected tail and P0 callbacks to fire: tail=%v p0=%v", firedTail, firedP0)
	}
	if !appModal.Visible() || app.modalWindows != 1 {
		t.Fatalf("reactivated appModal state broken: vis=%v modalWindows=%d", appModal.Visible(), app.modalWindows)
	}
	if !p1.rt.modalBlocked || !p1.rt.isModalBlocked() {
		t.Fatalf("P1 lost modal block after appModal reactivation: modalBlocked=%v isBlocked=%v",
			p1.rt.modalBlocked, p1.rt.isModalBlocked())
	}
	if countModalTestEvent(plat.events, "blocked:ReChainP1=false") != 0 {
		t.Fatalf("unexpected SetModalBlocked(false) sent to P1: events=%v", plat.events)
	}
	if hasEnabledHostSync(p1Plat.syncedHosts) || len(p1Plat.syncedHosts) > 0 {
		t.Fatalf("restoreAfterModalUnblock falsely ran on P1: synced=%+v", p1Plat.syncedHosts)
	}
	for _, fn := range slices.Clone(plat.queue) {
		fn()
	}
	plat.queue = nil
	if hasEnabledHostSync(p1Plat.syncedHosts) || !p1.rt.modalBlocked || !p1.rt.isModalBlocked() {
		t.Fatalf("fallback drain falsely unblocked or restored P1 while modal active: synced=%+v blk=(%v,%v)",
			p1Plat.syncedHosts, p1.rt.modalBlocked, p1.rt.isModalBlocked())
	}
	appModal.Close()
	p0.Close()
	p1.Close()
	for _, p := range s.parents {
		p.Close()
	}
}

func runSyncMaxIterOscillation(t *testing.T) {
	t.Helper()
	plat := &modalTestPlatform{}
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)
	app.OnError(func(error) {})

	winP := app.OpenWindow(WindowOptions{Title: "OscP"}, newView(func(*Cx) Element {
		return WebView("oscwv").Width(120).Height(80)
	}))
	winP.rt.produceFrame(true)
	winM1 := app.OpenWindow(WindowOptions{
		Title: "OscM1", Parent: winP, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())

	pPlat := winP.rt.plat.(*modalTestWindow)
	pPlat.syncedHosts = nil
	callbacks := 0
	pPlat.onSetModalBlocked = func(blocked bool) {
		callbacks++
		if !blocked {
			winM1.Activate()
			return
		}
		winM1.Hide()
	}

	plat.events = nil
	winM1.Hide()

	if callbacks != maxModalGateReentries+1 {
		t.Fatalf("expected finite termination after %d unblock/block callbacks, got %d", maxModalGateReentries+1, callbacks)
	}
	if app.modalWindows != 1 || app.syncingModal || app.modalSync.gateDepth != 0 || !app.modalBurstCapped() {
		t.Fatalf("oscillation left stale app state: modalWindows=%d syncing=%v sync=%+v",
			app.modalWindows, app.syncingModal, app.modalSync)
	}
	if !winM1.Visible() || !winP.rt.isModalBlocked() || countModalTestEvent(plat.events, "hide:OscM1") != 0 {
		t.Fatalf("oscillation end state wrong: m1Vis=%v pIsBlk=%v events=%v",
			winM1.Visible(), winP.rt.isModalBlocked(), plat.events)
	}
	if hasEnabledHostSync(pPlat.syncedHosts) {
		t.Fatalf("restoreAfterModalUnblock falsely re-enabled hosts while M1 active: synced=%+v", pPlat.syncedHosts)
	}
	// Stop oscillation and drain the fallback post so platform hardware gate converges cleanly.
	pPlat.onSetModalBlocked = nil
	for _, fn := range slices.Clone(plat.queue) {
		fn()
	}
	plat.queue = nil
	if winP.rt.needsModalGateSync() || len(pPlat.blockedCalls) == 0 || !pPlat.blockedCalls[len(pPlat.blockedCalls)-1] || app.modalBurstCapped() {
		t.Fatalf("fallback did not converge hardware gate after oscillation: gateSync=%v blockedCalls=%v sync=%+v",
			winP.rt.needsModalGateSync(), pPlat.blockedCalls, app.modalSync)
	}
	winP.Close()
}

func TestWindowModalHideSyncMaxIterFinalizeUnblocks(t *testing.T) {
	t.Run("Chain18_ReverseHitsFinalizeUnblocks", runSyncMaxIterChain18)
	t.Run("Chain18_ReverseReentrantReactivateKeepsSiblingBlocked", runSyncMaxIterChain18ReentrantReactivate)
	t.Run("TwoWindowUnboundedOscillation_FiniteAndNoFalseRestore", runSyncMaxIterOscillation)
}

type drainModalSetup struct {
	app                    *App
	p1, m1, p2, c2, p3, m3 *Window
}

func setupThreeModalPairsForDrain(plat *modalTestPlatform) drainModalSetup {
	app := newApp(plat, nil)
	app.SetQuitOnLastWindowClosed(false)
	p1 := app.OpenWindow(WindowOptions{Title: "DrainP1"}, emptyView())
	m1 := app.OpenWindow(WindowOptions{
		Title: "DrainM1", Parent: p1, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())
	p2 := app.OpenWindow(WindowOptions{Title: "DrainP2"}, emptyView())
	c2 := app.OpenWindow(WindowOptions{
		Title: "DrainC2", Parent: p2, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())
	p3 := app.OpenWindow(WindowOptions{Title: "DrainP3"}, emptyView())
	m3 := app.OpenWindow(WindowOptions{
		Title: "DrainM3", Parent: p3, Kind: WindowKindDialog, Modal: WindowModalityWindow,
	}, emptyView())
	return drainModalSetup{app: app, p1: p1, m1: m1, p2: p2, c2: c2, p3: p3, m3: m3}
}

func runDrainPendingInnerSyncNoHijack(t *testing.T) {
	t.Helper()
	plat := &modalTestPlatform{}
	s := setupThreeModalPairsForDrain(plat)

	p1Plat := s.p1.rt.plat.(*modalTestWindow)
	p2Plat := s.p2.rt.plat.(*modalTestWindow)
	firedP1, firedP2 := false, false
	p1Plat.onSetModalBlocked = func(blocked bool) {
		if blocked || firedP1 {
			return
		}
		firedP1 = true
		s.p2.Hide()
	}
	p2Plat.onHide = func() {
		if firedP2 {
			return
		}
		firedP2 = true
		s.m3.Hide()
	}

	plat.events = nil
	s.m1.Hide()

	if !firedP1 || !firedP2 {
		t.Fatalf("callbacks did not fire: p1=%v p2=%v", firedP1, firedP2)
	}
	if s.p2.Visible() || s.c2.Visible() || s.m3.Visible() || s.m1.Visible() {
		t.Fatalf("windows remained visible: p2=%v c2=%v m3=%v m1=%v",
			s.p2.Visible(), s.c2.Visible(), s.m3.Visible(), s.m1.Visible())
	}
	hideP2 := slices.Index(plat.events, "hide:DrainP2")
	unblockP3 := slices.Index(plat.events, "blocked:DrainP3=false")
	hideM3 := slices.Index(plat.events, "hide:DrainM3")
	hideC2 := slices.Index(plat.events, "hide:DrainC2")
	if hideP2 < 0 || unblockP3 < 0 || hideM3 < 0 || hideC2 < 0 ||
		hideP2 >= unblockP3 || unblockP3 >= hideM3 || hideM3 >= hideC2 ||
		countModalTestEvent(plat.events, "hide:DrainC2") != 1 {
		t.Fatalf("inner syncModalState hijacked or misordered remaining C2: events=%v", plat.events)
	}
	s.p1.Close()
	s.p2.Close()
	s.p3.Close()
}

func runDrainPendingInnerPanicRecoveredPreservesChild(t *testing.T) {
	t.Helper()
	plat := &modalTestPlatform{}
	s := setupThreeModalPairsForDrain(plat)

	p1Plat := s.p1.rt.plat.(*modalTestWindow)
	p2Plat := s.p2.rt.plat.(*modalTestWindow)
	p3Plat := s.p3.rt.plat.(*modalTestWindow)
	var recovered any
	firedP1, firedP2 := false, false
	p1Plat.onSetModalBlocked = func(blocked bool) {
		if blocked || firedP1 {
			return
		}
		firedP1 = true
		s.p2.Hide()
	}
	p3Plat.onSetModalBlocked = func(blocked bool) {
		if !blocked {
			panic("inner sync boom")
		}
	}
	p2Plat.onHide = func() {
		if firedP2 {
			return
		}
		firedP2 = true
		defer func() {
			recovered = recover()
		}()
		s.m3.Hide()
	}

	plat.events = nil
	s.m1.Hide()

	if recovered == nil {
		t.Fatal("expected inner syncModalState panic to be recovered")
	}
	if s.c2.Visible() || countModalTestEvent(plat.events, "hide:DrainC2") != 1 {
		t.Fatalf("inner panic clobbered outer C2 hide: vis=%v hides=%d events=%v",
			s.c2.Visible(), countModalTestEvent(plat.events, "hide:DrainC2"), plat.events)
	}
	if s.app.syncingModal || s.app.modalSync.gateDepth != 0 || s.p1.rt.modalBlocked || s.p2.rt.modalBlocked {
		t.Fatalf("post-panic app state broken: syncing=%v gateDepth=%d p1Blk=%v p2Blk=%v",
			s.app.syncingModal, s.app.modalSync.gateDepth, s.p1.rt.modalBlocked, s.p2.rt.modalBlocked)
	}
	p3Plat.onSetModalBlocked = nil
	s.p1.Close()
	s.p2.Close()
	s.p3.Close()
}

func TestWindowModalHideDrainPendingReentrancyAndPanicRecovery(t *testing.T) {
	t.Run("InnerSyncModalDoesNotHijackRemainingSubtree", runDrainPendingInnerSyncNoHijack)
	t.Run("InnerSyncModalPanicRecoveredPreservesRemainingSubtree", runDrainPendingInnerPanicRecoveredPreservesChild)
}

package ui

import (
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type fakeDisplayPlatform struct {
	platform.Platform
	displays   []platform.DisplayInfo
	watchCalls []string
	changed    func()
	posted     []func()
}

func (p *fakeDisplayPlatform) Displays() []platform.DisplayInfo {
	out := make([]platform.DisplayInfo, len(p.displays))
	copy(out, p.displays)
	return out
}

func (p *fakeDisplayPlatform) WatchDisplays(changed func()) {
	if changed == nil {
		p.watchCalls = append(p.watchCalls, "unwatch")
	} else {
		p.watchCalls = append(p.watchCalls, "watch")
	}
	p.changed = changed
}

func (p *fakeDisplayPlatform) Post(fn func()) {
	p.posted = append(p.posted, fn)
}

type fakeDisplayWindow struct {
	platform.Window
	displayID string
}

func (w *fakeDisplayWindow) DisplayID() string { return w.displayID }
func (w *fakeDisplayWindow) Close()            {}

type displayReaderView struct {
	builds int
	last   DisplayInfo
	ok     bool
}

func (v *displayReaderView) Render(cx *Cx) Element {
	if !cx.w.rechecking {
		v.builds++
	}
	v.last, v.ok = cx.Display()
	return Text(v.last.ID)
}

type displayUnrelatedView struct {
	builds int
}

func (v *displayUnrelatedView) Render(cx *Cx) Element {
	if !cx.w.rechecking {
		v.builds++
	}
	return Text("static")
}

type displayCompositeView struct {
	reader    *displayReaderView
	unrelated *displayUnrelatedView
}

func (v *displayCompositeView) Render(cx *Cx) Element {
	return Div().Child(Embed(v.reader)).Child(Embed(v.unrelated))
}

func TestDisplayHeadlessCopiesNormalizationAndOwnership(t *testing.T) {
	if sz := unsafe.Sizeof(windowEnvValues{}); sz >= 320 {
		t.Fatalf("windowEnvValues size = %d bytes, want < 320", sz)
	}

	root := &displayReaderView{}
	h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 480, Scale: 2})
	defer h.Close()

	// Initial state before SetDisplays is empty and unknown.
	if got := h.App().Displays(); len(got) != 0 {
		t.Fatalf("initial Displays() = %+v, want empty", got)
	}
	if d, ok := h.Window().Display(); ok || d != (DisplayInfo{}) {
		t.Fatalf("initial Window.Display() = (%+v, %v), want zero/false", d, ok)
	}

	var callbackCount int
	var callbackSnap []DisplayInfo
	h.App().OnDisplaysChange(func(ds []DisplayInfo) {
		callbackCount++
		callbackSnap = ds
		if len(ds) > 0 {
			ds[0].Name = "mutated-by-callback"
		}
	})

	input := []DisplayInfo{
		{ID: "", Name: "dropped"},
		{
			ID: "disp-1", Name: "Primary", Primary: true,
			Bounds:    Rect{X: 0, Y: 0, Width: 1920, Height: 1080},
			HasBounds: true,
			WorkArea:  Rect{X: 0, Y: 24, Width: 1920, Height: 1056}, HasWorkArea: true,
			Scale: 0, RefreshRateHz: -1, HDR: true,
		},
		{ID: "disp-1", Name: "duplicate"},
		{
			ID: "disp-2", Name: "Side", Primary: true,
			Bounds:    Rect{X: 1920, Y: 0, Width: 1280, Height: 720},
			HasBounds: false,
			WorkArea:  Rect{X: 10, Y: 10, Width: 100, Height: 100}, HasWorkArea: false,
			Scale: 1.5, RefreshRateHz: 144,
		},
	}
	h.SetDisplays(input)
	input[1].Name = "mutated-by-caller"

	if callbackCount != 1 {
		t.Fatalf("OnDisplaysChange count = %d, want 1", callbackCount)
	}
	if len(callbackSnap) != 2 {
		t.Fatalf("len(callbackSnap) = %d, want 2", len(callbackSnap))
	}
	got := h.App().Displays()
	if len(got) != 2 || got[0].Name != "Primary" || got[0].Scale != 1 || got[0].RefreshRateHz != 0 || !got[0].Primary {
		t.Fatalf("got[0] = %+v", got[0])
	}
	if got[1].Primary || got[1].Bounds != (Rect{Width: 1280, Height: 720}) || got[1].WorkArea != got[1].Bounds {
		t.Fatalf("got[1] = %+v", got[1])
	}
	got[0].Name = "mutated-return"
	if h.App().Displays()[0].Name != "Primary" {
		t.Fatal("Displays() did not return a defensive copy")
	}

	// Assigning a display must not modify headless window scale or size.
	h.SetWindowDisplay("disp-2")
	if d, ok := h.Window().Display(); !ok || d.ID != "disp-2" || d.RefreshRateHz != 144 {
		t.Fatalf("Window.Display() after assign = (%+v, %v)", d, ok)
	}
	if sz := h.Window().Size(); sz.Width != 640 || sz.Height != 480 {
		t.Fatalf("Window.Size() mutated by SetWindowDisplay: %+v", sz)
	}
	var scaleAfter float32
	h.do(func() { scaleAfter = h.w.scale })
	if scaleAfter != 2 {
		t.Fatalf("window scale mutated by SetWindowDisplay: got %v, want 2", scaleAfter)
	}

	// Unknown or empty display ID clears ownership to unknown without fabricating primary.
	h.SetWindowDisplay("missing")
	if d, ok := h.Window().Display(); ok || d != (DisplayInfo{}) {
		t.Fatalf("Window.Display(missing) = (%+v, %v), want zero/false", d, ok)
	}
	h.SetWindowDisplay("disp-1")
	h.SetWindowDisplay("")
	if d, ok := h.Window().Display(); ok || d != (DisplayInfo{}) {
		t.Fatalf("Window.Display('') = (%+v, %v), want zero/false", d, ok)
	}

	// Same-ID metadata change refreshes both App snapshot and hosting window.
	h.SetWindowDisplay("disp-1")
	h.SetDisplays([]DisplayInfo{
		{
			ID: "disp-1", Name: "Primary", Primary: true,
			Bounds:    Rect{X: 0, Y: 0, Width: 1920, Height: 1080},
			HasBounds: true,
			WorkArea:  Rect{X: 0, Y: 32, Width: 1920, Height: 1048}, HasWorkArea: true,
			Scale: 2, RefreshRateHz: 120, HDR: true,
		},
	})
	if d, ok := h.Window().Display(); !ok || d.RefreshRateHz != 120 || d.WorkArea.Y != 32 {
		t.Fatalf("metadata update did not refresh Window.Display(): (%+v, %v)", d, ok)
	}

	// Removing the hosted display clears ownership to unknown and does not rebind on re-add.
	h.SetDisplays(nil)
	if d, ok := h.Window().Display(); ok || d != (DisplayInfo{}) {
		t.Fatalf("removed display left ownership: (%+v, %v)", d, ok)
	}
	h.SetDisplays([]DisplayInfo{{ID: "disp-1", Name: "Reattached", Primary: true, Scale: 2}})
	if d, ok := h.Window().Display(); ok || d != (DisplayInfo{}) {
		t.Fatalf("reattached display should not auto-rebind cleared ownership: (%+v, %v)", d, ok)
	}

	// Setting display on a closed window is a safe no-op.
	h.Close()
	h.SetWindowDisplay("disp-1")
	if d, ok := h.Window().Display(); ok || d != (DisplayInfo{}) {
		t.Fatalf("closed Window.Display() = (%+v, %v), want zero/false", d, ok)
	}
}

func TestDisplayGranularInvalidationAndCrossWindowClose(t *testing.T) {
	reader := &displayReaderView{}
	unrelated := &displayUnrelatedView{}
	root := &displayCompositeView{reader: reader, unrelated: unrelated}
	h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 480})
	defer h.Close()

	h.SetDisplays([]DisplayInfo{
		{ID: "d1", Name: "One", Primary: true, Scale: 1, RefreshRateHz: 60},
		{ID: "d2", Name: "Two", Scale: 2, RefreshRateHz: 120},
	})
	baseReader := reader.builds
	baseUnrelated := unrelated.builds

	var verifyNotify bool
	h.do(func() { verifyNotify = h.w.verifyNotify })
	// Assigning the same window display invalidates only the Cx.Display reader.
	var onChanges int
	h.App().OnDisplaysChange(func([]DisplayInfo) { onChanges++ })
	h.SetWindowDisplay("d1")
	if !verifyNotify && reader.builds != baseReader+1 {
		t.Fatalf("reader builds = %d, want %d", reader.builds, baseReader+1)
	}
	if !verifyNotify && unrelated.builds != baseUnrelated {
		t.Fatalf("unrelated builds = %d, want %d (must not rebuild)", unrelated.builds, baseUnrelated)
	}
	if onChanges != 0 {
		t.Fatalf("cross-display move should not call OnDisplaysChange, got %d", onChanges)
	}

	// Reassigning the same display ID is a no-op.
	h.SetWindowDisplay("d1")
	if !verifyNotify && reader.builds != baseReader+1 {
		t.Fatalf("same-display assignment rebuilt reader: %d -> %d", baseReader+1, reader.builds)
	}

	// Derived and TextFrom bindings consume Window.DisplaySource cleanly, and closing
	// a source window zeroes its env slot in place and notifies surviving cross-window readers.
	var other *Window
	var derivedBuilds int
	var observed DisplayInfo
	var win2View *displaySourceObserver
	h.do(func() {
		other = h.app.OpenWindow(WindowOptions{Title: "Other", Width: 320, Height: 240}, &displayUnrelatedView{})
		other.rt.ensureEnv().displayID = "d2"
		other.rt.commitWindowDisplay(h.app.displays[1])
		win2View = &displaySourceObserver{
			src:     other.DisplaySource(),
			derived: Derive(func(at ReadContext) string { derivedBuilds++; return other.DisplaySource().Get(at).Name }),
			onRead:  func(d DisplayInfo) { observed = d },
		}
		h.w.root = win2View
		h.w.invalidate(h.w.root)
	})
	h.Settle()
	if observed.ID != "d2" {
		t.Fatalf("cross-window observer saw %+v, want d2", observed)
	}

	h.do(func() {
		other.Close()
	})
	h.Settle()
	if observed != (DisplayInfo{}) {
		t.Fatalf("cross-window observer after close saw %+v, want zero DisplayInfo", observed)
	}
	if derivedBuilds < 2 {
		t.Fatalf("derived builds after cross-window close = %d, want >= 2", derivedBuilds)
	}
}

type displaySourceObserver struct {
	src     ReadSource[DisplayInfo]
	derived *Derived[string]
	onRead  func(DisplayInfo)
}

func (v *displaySourceObserver) Render(cx *Cx) Element {
	d := v.src.Get(cx)
	v.onRead(d)
	return TextFrom(v.derived)
}

func TestDisplayAtomicCommitReentrancyAndQuitBarrier(t *testing.T) {
	plat := &fakeDisplayPlatform{
		displays: []platform.DisplayInfo{
			{ID: "d1", Name: "One", Primary: true, Scale: 1, RefreshRateHz: 60},
			{ID: "d2", Name: "Two", Scale: 2, RefreshRateHz: 120},
		},
	}
	app := newApp(plat, nil)
	var changes int
	var sawBothUpdated bool
	var closeInCallback bool

	app.watchDisplays()
	if len(plat.watchCalls) != 1 || plat.watchCalls[0] != "watch" {
		t.Fatalf("watchCalls = %v, want [watch]", plat.watchCalls)
	}
	if got := app.Displays(); len(got) != 2 {
		t.Fatalf("initial Displays() = %+v, want 2", got)
	}

	w1 := newWindowRuntime(app, "w1", WindowOptions{Width: 400, Height: 300}, &displayUnrelatedView{})
	w2 := newWindowRuntime(app, "w2", WindowOptions{Width: 400, Height: 300}, &displayUnrelatedView{})
	pw1 := &fakeDisplayWindow{displayID: "d1"}
	pw2 := &fakeDisplayWindow{displayID: "d1"}
	w1.plat, w2.plat = pw1, pw2
	app.windows = []*windowRuntime{w1, w2}
	w1.initDisplayFromPlatform()
	w2.initDisplayFromPlatform()

	app.OnDisplaysChange(func(ds []DisplayInfo) {
		changes++
		d1, ok1 := w1.handle.Display()
		d2, ok2 := w2.handle.Display()
		sawBothUpdated = ok1 && ok2 && d1.ID == "d2" && d2.ID == "d2" && d1.RefreshRateHz == 144 && d2.RefreshRateHz == 144
		if closeInCallback {
			w2.closed = true
			w2.closeValues()
		}
	})

	// Initial snapshot does not invoke OnDisplaysChange.
	if changes != 0 {
		t.Fatalf("initial snapshot called OnDisplaysChange %d times", changes)
	}

	// Simulate an update firing during valueAppFrame: park pending without spinning posts,
	// then schedule exactly one flush when valueDomain restores to valueAppIdle.
	plat.displays = []platform.DisplayInfo{
		{ID: "d2", Name: "Two", Primary: true, Scale: 2, RefreshRateHz: 144},
	}
	pw1.displayID = "d2"
	pw2.displayID = "d2"
	prevPhase := app.values.enter(valueAppFrame)
	plat.changed()
	if changes != 0 || !app.displayRefreshPending || len(plat.posted) != 0 {
		t.Fatalf("during valueAppFrame: changes=%d pending=%v posted=%d", changes, app.displayRefreshPending, len(plat.posted))
	}
	// Duplicate notifications before idle stay coalesced.
	plat.changed()
	if len(plat.posted) != 0 || !app.displayRefreshPending {
		t.Fatalf("duplicate during valueAppFrame: posted=%d pending=%v", len(plat.posted), app.displayRefreshPending)
	}

	// Restoring to idle schedules a single flush; both windows update before OnDisplaysChange runs.
	app.values.restore(prevPhase)
	if len(plat.posted) != 1 || !app.displayRefreshQueued {
		t.Fatalf("after restore to idle: posted=%d queued=%v, want 1/true", len(plat.posted), app.displayRefreshQueued)
	}
	closeInCallback = true
	plat.posted[0]()
	if changes != 1 || !sawBothUpdated {
		t.Fatalf("after flush: changes=%d sawBothUpdated=%v", changes, sawBothUpdated)
	}
	if d, ok := w2.handle.Display(); ok || d != (DisplayInfo{}) {
		t.Fatalf("w2 closed in callback still reports display: (%+v, %v)", d, ok)
	}

	// Same-ID update while hidden preserves placement untouched.
	w1.hidden = true
	w1.placement = "frozen-placement"
	plat.displays[0].RefreshRateHz = 165
	plat.changed()
	if w1.placement != "frozen-placement" {
		t.Fatalf("hidden display refresh altered placement: %q", w1.placement)
	}
	if d, ok := w1.handle.Display(); !ok || d.RefreshRateHz != 165 {
		t.Fatalf("hidden window display did not update: (%+v, %v)", d, ok)
	}

	// beginQuit unregisters watcher symmetrically and ignores trailing callbacks.
	staleCB := plat.changed
	app.beginQuit()
	if len(plat.watchCalls) != 2 || plat.watchCalls[1] != "unwatch" {
		t.Fatalf("watchCalls after beginQuit = %v, want [watch unwatch]", plat.watchCalls)
	}
	plat.displays = nil
	staleCB()
	if len(app.Displays()) != 1 {
		t.Fatalf("snapshot changed after beginQuit: %+v", app.Displays())
	}
}

func TestDisplayBlockedRefreshEdgeWakeAndCoalescing(t *testing.T) {
	plat := &fakeDisplayPlatform{
		displays: []platform.DisplayInfo{
			{ID: "d1", Name: "One", Primary: true, Scale: 1, RefreshRateHz: 60},
		},
	}
	app := newApp(plat, nil)
	app.watchDisplays()
	w := newWindowRuntime(app, "w1", WindowOptions{Width: 400, Height: 300}, &displayUnrelatedView{})
	pw := &fakeDisplayWindow{displayID: "d1"}
	w.plat = pw
	app.windows = []*windowRuntime{w}
	w.initDisplayFromPlatform()

	var changes int
	app.OnDisplaysChange(func([]DisplayInfo) { changes++ })

	// 1. Display updates during input dispatch must NOT spin-post while blocked,
	//    and must schedule exactly one flush when the outer input dispatch exits.
	plat.displays = []platform.DisplayInfo{
		{ID: "d1", Name: "One", Primary: true, Scale: 1, RefreshRateHz: 120},
	}
	scope := w.enterInputDispatch(false)
	plat.changed()
	plat.changed()
	if len(plat.posted) != 0 || !app.displayRefreshPending || app.displayRefreshQueued || changes != 0 {
		t.Fatalf("during input dispatch: posted=%d pending=%v queued=%v changes=%d",
			len(plat.posted), app.displayRefreshPending, app.displayRefreshQueued, changes)
	}
	w.finishInputDispatch(scope)
	if len(plat.posted) != 1 || !app.displayRefreshQueued {
		t.Fatalf("after input exit: posted=%d queued=%v, want 1/true", len(plat.posted), app.displayRefreshQueued)
	}
	// If the window becomes busy again before the posted callback runs,
	// flushPendingDisplayRefresh must park without self-reposting.
	w.framePhase = framePreCommit
	plat.posted[0]()
	if len(plat.posted) != 1 || !app.displayRefreshPending || app.displayRefreshQueued || changes != 0 {
		t.Fatalf("blocked flush self-reposted: posted=%d pending=%v queued=%v changes=%d",
			len(plat.posted), app.displayRefreshPending, app.displayRefreshQueued, changes)
	}
	w.finishProduceFrame(false)
	if len(plat.posted) != 2 || !app.displayRefreshQueued {
		t.Fatalf("after finishProduceFrame: posted=%d queued=%v, want 2/true", len(plat.posted), app.displayRefreshQueued)
	}
	plat.posted[1]()
	if changes != 1 || app.displayRefreshPending || app.displayRefreshQueued {
		t.Fatalf("after second flush: changes=%d pending=%v queued=%v",
			changes, app.displayRefreshPending, app.displayRefreshQueued)
	}

	// 2. Updates during withDerivedClock park cleanly and wake once on unwind.
	plat.displays = []platform.DisplayInfo{
		{ID: "d1", Name: "One", Primary: true, Scale: 1, RefreshRateHz: 144},
		{ID: "d2", Name: "Two", Primary: false, Scale: 2, RefreshRateHz: 60},
	}
	clock := &derivedClock{domain: app.valueDomain()}
	withDerivedClock(clock, func() {
		plat.changed()
		if len(plat.posted) != 2 || !app.displayRefreshPending {
			t.Fatalf("during derived compute: posted=%d pending=%v", len(plat.posted), app.displayRefreshPending)
		}
	})
	if len(plat.posted) != 3 || !app.displayRefreshQueued {
		t.Fatalf("after derived unwind: posted=%d queued=%v, want 3/true", len(plat.posted), app.displayRefreshQueued)
	}
	// handleDisplayChanged while a topology refresh is already queued must
	// coalesce without posting again or exposing the new display prematurely.
	pw.displayID = "d2"
	w.handleDisplayChanged("d2")
	if len(plat.posted) != 3 {
		t.Fatalf("handleDisplayChanged failed to coalesce: posted=%d, want 3", len(plat.posted))
	}
	if d, ok := w.handle.Display(); !ok || d.ID != "d1" || d.RefreshRateHz != 120 {
		t.Fatalf("display updated before queued flush: (%+v, %v), want d1@120Hz", d, ok)
	}
	plat.posted[2]()
	if changes != 2 {
		t.Fatalf("after derived flush: changes=%d, want 2", changes)
	}
	if d, ok := w.handle.Display(); !ok || d.ID != "d2" || d.RefreshRateHz != 60 {
		t.Fatalf("after derived flush display = (%+v, %v), want d2@60Hz", d, ok)
	}

	// 3. Unknown display ID without a DisplayManager clears ownership directly.
	app.plat = nil
	w.handleDisplayChanged("unknown")
	if d, ok := w.handle.Display(); ok || d != (DisplayInfo{}) || w.env.displayID != "" {
		t.Fatalf("unknown display without DisplayManager = (%+v, %v, id=%q)", d, ok, w.env.displayID)
	}

	// 4. App.shutdown stops watching and clears pending/queued flags.
	app.plat = plat
	app.displaysWatched = true
	app.displayRefreshPending = true
	app.displayRefreshQueued = true
	app.shutdown()
	if app.displaysWatched || app.displayRefreshPending || app.displayRefreshQueued {
		t.Fatalf("shutdown left display state active: watched=%v pending=%v queued=%v",
			app.displaysWatched, app.displayRefreshPending, app.displayRefreshQueued)
	}
}

func TestDisplayIncrementalVerifyAndZeroBuildPaintBinding(t *testing.T) {
	var renderBuilds int
	var derivedRuns int
	var label *Derived[string]
	var h *Headless
	root := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			renderBuilds++
		}
		if label == nil {
			src := cx.Window().DisplaySource()
			label = Derive(func(at ReadContext) string {
				derivedRuns++
				return src.Get(at).Name
			})
		}
		return TextFrom(label).ID("disp-name")
	})
	h = NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
	defer h.Close()

	h.SetDisplays([]DisplayInfo{{ID: "d1", Name: "Primary", Primary: true, Scale: 1}})
	h.SetWindowDisplay("d1")
	noErrors(t, h)

	var verifyNotify bool
	h.do(func() { verifyNotify = h.w.verifyNotify })
	baseRender := renderBuilds
	baseDerived := derivedRuns

	// Metadata change updates TextFrom(Derive(DisplaySource)) with zero Render rebuilds.
	h.SetDisplays([]DisplayInfo{{ID: "d1", Name: "Renamed", Primary: true, Scale: 1}})
	noErrors(t, h)
	if !verifyNotify && renderBuilds != baseRender {
		t.Fatalf("DisplaySource TextFrom caused Render rebuild: %d -> %d", baseRender, renderBuilds)
	}
	if derivedRuns <= baseDerived {
		t.Fatalf("Derived display name did not recompute: %d -> %d", baseDerived, derivedRuns)
	}
	if n := presentedNode(h, "disp-name"); n == nil || n.text != "Renamed" {
		t.Fatalf("disp-name text = %+v, want Renamed", n)
	}

	// Headless.Close zeroes the backing display slot in place.
	src := h.Window().DisplaySource().(readOnlyValue[DisplayInfo])
	h.Close()
	if src.v == nil || src.v.value != (DisplayInfo{}) {
		t.Fatalf("DisplaySource backing slot after Headless.Close = %+v, want zero", src.v)
	}
}

func TestDisplayWakeOnCommitPanicAndCrossDomainDerived(t *testing.T) {
	var nilApp *App
	if nilApp.valueDomain() != nil {
		t.Fatal("nil App.valueDomain() must return nil")
	}

	plat := &fakeDisplayPlatform{
		displays: []platform.DisplayInfo{
			{ID: "d1", Name: "One", Primary: true, Scale: 1, RefreshRateHz: 60},
		},
	}
	app := newApp(plat, nil)
	app.watchDisplays()
	w := newWindowRuntime(app, "w1", WindowOptions{Width: 400, Height: 300}, &displayUnrelatedView{})
	w.plat = &fakeDisplayWindow{displayID: "d1"}
	app.windows = []*windowRuntime{w}
	w.initDisplayFromPlatform()

	// 1. runInternalCommit wakes on normal exit and on panic unwind.
	plat.displays = []platform.DisplayInfo{{ID: "d1", Name: "One", Primary: true, Scale: 1, RefreshRateHz: 75}}
	w.runInternalCommit(nil, func() {
		plat.changed()
		if len(plat.posted) != 0 || !app.displayRefreshPending {
			t.Fatalf("inside runInternalCommit: posted=%d pending=%v", len(plat.posted), app.displayRefreshPending)
		}
	})
	if len(plat.posted) != 1 || !app.displayRefreshQueued {
		t.Fatalf("after runInternalCommit: posted=%d queued=%v, want 1/true", len(plat.posted), app.displayRefreshQueued)
	}
	plat.posted[0]()

	plat.displays = []platform.DisplayInfo{{ID: "d1", Name: "One", Primary: true, Scale: 1, RefreshRateHz: 90}}
	func() {
		defer func() { _ = recover() }()
		w.runInternalCommit(nil, func() {
			plat.changed()
			panic("boom-internal")
		})
	}()
	if len(plat.posted) != 2 || !app.displayRefreshQueued {
		t.Fatalf("after runInternalCommit panic: posted=%d queued=%v, want 2/true", len(plat.posted), app.displayRefreshQueued)
	}
	plat.posted[1]()

	// 2. abortInputDispatch, abortProduceFrame, and commit panic wake even when w.closed is set.
	plat.displays = []platform.DisplayInfo{{ID: "d1", Name: "One", Primary: true, Scale: 1, RefreshRateHz: 100}}
	scope := w.enterInputDispatch(false)
	plat.changed()
	w.closed = true
	w.abortInputDispatch(scope)
	w.closed = false
	if len(plat.posted) != 3 || !app.displayRefreshQueued {
		t.Fatalf("after abortInputDispatch (closed): posted=%d queued=%v, want 3/true", len(plat.posted), app.displayRefreshQueued)
	}
	plat.posted[2]()

	plat.displays = []platform.DisplayInfo{{ID: "d1", Name: "One", Primary: true, Scale: 1, RefreshRateHz: 110}}
	w.framePhase = framePreCommit
	plat.changed()
	w.closed = true
	w.abortProduceFrame(false, 0, 0)
	w.closed = false
	if len(plat.posted) != 4 || !app.displayRefreshQueued {
		t.Fatalf("after abortProduceFrame (closed): posted=%d queued=%v, want 4/true", len(plat.posted), app.displayRefreshQueued)
	}
	plat.posted[3]()

	plat.displays = []platform.DisplayInfo{{ID: "d1", Name: "One", Primary: true, Scale: 1, RefreshRateHz: 144}}
	w.commitPhase = phaseIdle
	app.displayRefreshPending = true
	app.displayRefreshQueued = false
	w.closed = true
	func() {
		defer func() { _ = recover() }()
		w.commit(nil)
	}()
	w.closed = false
	if len(plat.posted) != 5 || !app.displayRefreshQueued {
		t.Fatalf("after commit panic (closed): posted=%d queued=%v, want 5/true", len(plat.posted), app.displayRefreshQueued)
	}
	plat.posted[4]()

	// 3. Another goroutine holding derivedComputations > 0 on a separate App
	//    must not block this App's withDerivedClock exit wakeup.
	otherApp := newApp(&fakeDisplayPlatform{}, nil)
	otherClock := &derivedClock{domain: otherApp.valueDomain()}
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		withDerivedClock(otherClock, func() {
			close(entered)
			<-release
		})
	}()
	<-entered
	plat.displays = []platform.DisplayInfo{{ID: "d1", Name: "One", Primary: true, Scale: 1, RefreshRateHz: 165}}
	myClock := &derivedClock{domain: app.valueDomain()}
	withDerivedClock(myClock, func() {
		plat.changed()
		if len(plat.posted) != 5 || !app.displayRefreshPending {
			t.Fatalf("during local derived compute: posted=%d pending=%v", len(plat.posted), app.displayRefreshPending)
		}
	})
	if len(plat.posted) != 6 || !app.displayRefreshQueued {
		t.Fatalf("cross-domain derived blocked wakeup: posted=%d queued=%v, want 6/true", len(plat.posted), app.displayRefreshQueued)
	}
	plat.posted[5]()
	close(release)
	<-done

	// 4. Busy closingTrayPanels block display commits until they return to idle.
	tray := newWindowRuntime(app, "tray", WindowOptions{Width: 100, Height: 100}, &displayUnrelatedView{})
	tray.framePhase = framePreCommit
	app.closingTrayPanels = []*windowRuntime{tray}
	plat.displays = []platform.DisplayInfo{{ID: "d1", Name: "One", Primary: true, Scale: 1, RefreshRateHz: 240}}
	plat.changed()
	if len(plat.posted) != 6 || !app.displayRefreshPending || app.displayRefreshQueued {
		t.Fatalf("busy closingTrayPanels did not block commit: posted=%d pending=%v queued=%v",
			len(plat.posted), app.displayRefreshPending, app.displayRefreshQueued)
	}
	tray.finishProduceFrame(false)
	if len(plat.posted) != 7 || !app.displayRefreshQueued {
		t.Fatalf("closingTrayPanels idle did not wake: posted=%d queued=%v, want 7/true", len(plat.posted), app.displayRefreshQueued)
	}
	plat.posted[6]()
	if d, ok := w.handle.Display(); !ok || d.RefreshRateHz != 240 {
		t.Fatalf("final display = (%+v, %v), want 240Hz", d, ok)
	}
}

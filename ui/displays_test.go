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

	// Simulate an update firing during valueAppFrame: commit must be deferred via app.post.
	plat.displays = []platform.DisplayInfo{
		{ID: "d2", Name: "Two", Primary: true, Scale: 2, RefreshRateHz: 144},
	}
	pw1.displayID = "d2"
	pw2.displayID = "d2"
	app.values.phase = valueAppFrame
	plat.changed()
	if changes != 0 {
		t.Fatalf("callback ran during valueAppFrame: %d", changes)
	}
	if len(plat.posted) != 1 {
		t.Fatalf("deferred post count = %d, want 1", len(plat.posted))
	}
	// Duplicate notifications before idle coalesce into a single posted refresh.
	plat.changed()
	if len(plat.posted) != 1 {
		t.Fatalf("coalesced post count = %d, want 1", len(plat.posted))
	}

	// Flush after returning to idle: both windows update before OnDisplaysChange runs.
	app.values.phase = valueAppIdle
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

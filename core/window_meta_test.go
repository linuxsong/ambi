package core

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

type fakeMetaPlat struct {
	fakeCursorPlat
	state     platform.WindowState
	setSizes  []Size
	setLimits [][4]float32
	titles    []string
}

func newFakeMetaPlat() *fakeMetaPlat {
	return &fakeMetaPlat{
		fakeCursorPlat: *newFakeCursorPlat(),
		state:          platform.WindowStateNormal,
	}
}

func (f *fakeMetaPlat) SetTitle(title string) {
	f.title = title
	f.titles = append(f.titles, title)
}

func (f *fakeMetaPlat) SetSize(w, h float32) {
	f.setSizes = append(f.setSizes, Size{Width: w, Height: h})
}

func (f *fakeMetaPlat) NormalSize() (width, height float32) { return f.width, f.height }
func (f *fakeMetaPlat) State() platform.WindowState         { return f.state }
func (f *fakeMetaPlat) SetMaximized(bool)                   {}
func (f *fakeMetaPlat) SetFullScreen(bool)                  {}
func (f *fakeMetaPlat) Placement() string                   { return "" }

func (f *fakeMetaPlat) SetSizeLimits(minW, minH, maxW, maxH float32) {
	f.setLimits = append(f.setLimits, [4]float32{minW, minH, maxW, maxH})
}

func TestWindowMetaTitleLimitsAndADR066StateContract(t *testing.T) {
	t.Run("window_state_string_and_normalize", func(t *testing.T) {
		cases := []struct {
			st   WindowState
			want string
		}{
			{WindowStateNormal, "Normal"},
			{WindowStateMaximized, "Maximized"},
			{WindowStateFullScreen, "FullScreen"},
			{WindowStateMinimized, "Minimized"},
			{WindowState(99), "WindowState(unknown)"},
		}
		for _, tc := range cases {
			if got := tc.st.String(); got != tc.want {
				t.Fatalf("WindowState(%d).String() = %q, want %q", tc.st, got, tc.want)
			}
		}
		if normalizeWindowState(uint8(WindowStateFullScreen)) != WindowStateFullScreen {
			t.Fatal("normalizeWindowState valid value mismatch")
		}
		if normalizeWindowState(99) != WindowStateNormal {
			t.Fatal("normalizeWindowState out-of-range must fall back to Normal")
		}
	})

	t.Run("headless_title_size_limits_and_strict_adr066_state", func(t *testing.T) {
		hc := newPointerTestHeadless(t, Div().Style(NewStyle().Width(100).Height(80).Build()), 400, 300)
		defer hc.Close()
		w := hc.win

		// Initial getters.
		if w.Title() != "" || w.Size() != (Size{Width: 400, Height: 300}) || w.Scale() != 1 {
			t.Fatalf("initial meta: title=%q size=%+v scale=%v", w.Title(), w.Size(), w.Scale())
		}
		if w.MinSize() != (Size{}) || w.MaxSize() != (Size{}) {
			t.Fatalf("initial limits: min=%+v max=%+v", w.MinSize(), w.MaxSize())
		}

		// SetTitle update and same-value idempotency.
		w.SetTitle("Editor")
		w.SetTitle("Editor")
		if w.Title() != "Editor" {
			t.Fatalf("Title() = %q, want Editor", w.Title())
		}

		// SetSizeLimits normalizes invalid/inverted values and clamps current Normal viewport.
		nan := float32(math.NaN())
		w.SetSizeLimits(Size{Width: 500, Height: -10}, Size{Width: 450, Height: nan})
		// minW=500, minH=0, maxW=500 (raised to minW), maxH=0.
		if w.MinSize() != (Size{Width: 500, Height: 0}) || w.MaxSize() != (Size{Width: 500, Height: 0}) {
			t.Fatalf("normalized limits: min=%+v max=%+v", w.MinSize(), w.MaxSize())
		}
		if w.Size() != (Size{Width: 500, Height: 300}) {
			t.Fatalf("Normal viewport after tightening minW = %+v, want {500 300}", w.Size())
		}
		// Idempotent SetSizeLimits is no-op.
		w.SetSizeLimits(Size{Width: 500, Height: 0}, Size{Width: 500, Height: 0})

		// SetMinSize and SetMaxSize preserve the other bound.
		w.SetMinSize(Size{Width: 200, Height: 150})
		w.SetMaxSize(Size{Width: 600, Height: 400})
		if w.MinSize() != (Size{Width: 200, Height: 150}) || w.MaxSize() != (Size{Width: 600, Height: 400}) {
			t.Fatalf("SetMin/MaxSize: min=%+v max=%+v", w.MinSize(), w.MaxSize())
		}

		// SetSize ignores non-positive/non-finite dimensions as a whole; clamps valid Normal size.
		w.SetSize(Size{Width: nan, Height: 250})
		w.SetSize(Size{Width: 300, Height: 0})
		w.SetSize(Size{Width: -1, Height: 250})
		if w.Size() != (Size{Width: 500, Height: 300}) {
			t.Fatalf("invalid SetSize mutated viewport: %+v", w.Size())
		}
		w.SetSize(Size{Width: 900, Height: 100}) // clamps to {600, 150}
		if w.Size() != (Size{Width: 600, Height: 150}) {
			t.Fatalf("clamped SetSize = %+v, want {600 150}", w.Size())
		}
		// Same-size SetSize is no-op.
		w.SetSize(Size{Width: 600, Height: 150})

		// ADR-066 §4.8 (D2575): SetWindowState updates state immediately without
		// caching a synthetic normal size; restoring Normal clamps an out-of-bounds
		// viewport to [MinSize, MaxSize].
		w.setHeadlessWindowState(WindowState(99)) // out-of-range ignored
		if w.meta.geometry.tuple.state != WindowStateNormal {
			t.Fatalf("out-of-range state mutated tuple.state to %v", w.meta.geometry.tuple.state)
		}
		w.setHeadlessWindowState(WindowStateMaximized)
		// Non-Normal SetSize and SetSizeLimits do NOT mutate current viewport.
		w.SetSize(Size{Width: 350, Height: 250})
		if w.Size() != (Size{Width: 600, Height: 150}) {
			t.Fatalf("Maximized SetSize mutated viewport: %+v", w.Size())
		}
		w.SetSizeLimits(Size{Width: 200, Height: 150}, Size{Width: 400, Height: 300})
		if w.Size() != (Size{Width: 600, Height: 150}) {
			t.Fatalf("Maximized SetSizeLimits mutated viewport: %+v", w.Size())
		}
		// External Resize changes viewport to 1280x720 while Maximized; returning to Normal clamps to [200x150, 400x300].
		hc.Resize(1280, 720, 2)
		if w.Size() != (Size{Width: 1280, Height: 720}) || w.Scale() != 2 {
			t.Fatalf("after Maximized Resize: size=%+v scale=%v", w.Size(), w.Scale())
		}
		w.setHeadlessWindowState(WindowStateNormal)
		if w.Size() != (Size{Width: 400, Height: 300}) {
			t.Fatalf("returning to Normal must clamp out-of-bounds viewport to {400 300}, got %+v", w.Size())
		}

		// applyHeadlessViewportSize rejects nil pipeline / invalid dims.
		if (&Window{}).applyHeadlessViewportSize(100, 100) {
			t.Fatal("nil pipeline applyHeadlessViewportSize must return false")
		}
		if w.applyHeadlessViewportSize(0, 100) {
			t.Fatal("zero width applyHeadlessViewportSize must return false")
		}
	})

	t.Run("platform_dispatch_solely_by_plat_non_nil", func(t *testing.T) {
		hc := newPointerTestHeadless(t, Div().Style(NewStyle().Width(100).Height(80).Build()), 400, 300)
		defer hc.Close()
		w := hc.win

		// 1. Plain platform.Window (without GeometryWindow or SizeLimitsWindow):
		//    w.plat != nil routes SetTitle to plat, confirmed state remains Normal,
		//    SetSize / SetSizeLimits do NOT mutate headless viewport.
		plain := newFakeCursorPlat()
		w.plat = plain
		w.SetTitle("PlainPlat")
		if plain.title != "PlainPlat" {
			t.Fatalf("plain plat title = %q, want PlainPlat", plain.title)
		}
		w.SetSizeLimits(Size{Width: 100, Height: 100}, Size{Width: 200, Height: 200})
		w.SetSize(Size{Width: 150, Height: 150})
		if w.Size() != (Size{Width: 400, Height: 300}) {
			t.Fatalf("plain plat SetSize/Limits unexpectedly mutated headless viewport: %+v", w.Size())
		}

		// 2. Full GeometryWindow + SizeLimitsWindow fake (even with w.headless == true!).
		fp := newFakeMetaPlat()
		w.plat = fp
		w.SetTitle("FullPlat")
		if len(fp.titles) != 1 || fp.titles[0] != "FullPlat" {
			t.Fatalf("FullPlat titles = %+v", fp.titles)
		}
		w.SetSizeLimits(Size{Width: 200, Height: 150}, Size{Width: 500, Height: 400})
		if len(fp.setLimits) != 1 || fp.setLimits[0] != [4]float32{200, 150, 500, 400} {
			t.Fatalf("SizeLimitsWindow.SetSizeLimits = %+v", fp.setLimits)
		}
		w.SetSize(Size{Width: 800, Height: 100}) // clamped to {500, 150}
		if len(fp.setSizes) != 1 || fp.setSizes[0] != (Size{Width: 500, Height: 150}) {
			t.Fatalf("GeometryWindow.SetSize = %+v, want [{500 150}]", fp.setSizes)
		}
		// Maximized GeometryWindow suppresses SetSize once sampled into core.
		fp.state = platform.WindowStateMaximized
		w.syncNativeGeometry(true)
		w.SetSize(Size{Width: 300, Height: 300})
		if len(fp.setSizes) != 1 {
			t.Fatalf("Maximized GeometryWindow should ignore SetSize, got %+v", fp.setSizes)
		}
	})

	t.Run("nil_and_closed_window_safe_zero_getters_and_noop_setters", func(t *testing.T) {
		var nilW *Window
		nilW.SetTitle("x")
		nilW.SetMinSize(Size{Width: 10, Height: 10})
		nilW.SetMaxSize(Size{Width: 20, Height: 20})
		nilW.SetSizeLimits(Size{Width: 10, Height: 10}, Size{Width: 20, Height: 20})
		nilW.SetSize(Size{Width: 15, Height: 15})
		nilW.setHeadlessWindowState(WindowStateMaximized)
		if nilW.Title() != "" || nilW.Size() != (Size{}) || nilW.Scale() != 1 || nilW.MinSize() != (Size{}) || nilW.MaxSize() != (Size{}) {
			t.Fatalf("nil Window getters violated zero contract")
		}

		hc := newPointerTestHeadless(t, Div().Style(NewStyle().Width(100).Height(80).Build()), 400, 300)
		w := hc.win
		w.SetTitle("BeforeClose")
		w.SetSizeLimits(Size{Width: 100, Height: 100}, Size{Width: 600, Height: 500})
		hc.Close()

		w.SetTitle("AfterClose")
		w.SetMinSize(Size{Width: 50, Height: 50})
		w.SetMaxSize(Size{Width: 700, Height: 700})
		w.SetSizeLimits(Size{Width: 50, Height: 50}, Size{Width: 700, Height: 700})
		w.SetSize(Size{Width: 300, Height: 200})
		w.setHeadlessWindowState(WindowStateFullScreen)
		if w.Title() != "" || w.Size() != (Size{}) || w.Scale() != 1 || w.MinSize() != (Size{}) || w.MaxSize() != (Size{}) {
			t.Fatalf("closed Window getters: title=%q size=%+v scale=%v min=%+v max=%+v",
				w.Title(), w.Size(), w.Scale(), w.MinSize(), w.MaxSize())
		}
	})
}

func TestGeometryNotificationCoalescing(t *testing.T) {
	t.Run("same_batch_coalesces_cross_batch_and_callback_reentry_requeues", func(t *testing.T) {
		var calls int
		var win *Window
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  500,
			Height: 400,
			Root:   Div().Style(NewStyle().Width(50).Height(50).Build()),
			OnGeometryChange: func(*Cx) {
				calls++
				if calls == 1 {
					// Mutate geometry inside callback: must enqueue cleanly into the next external post batch.
					win.SetSizeLimits(Size{Width: 100, Height: 100}, Size{Width: 450, Height: 350})
				}
			},
		})
		defer hc.Close()
		win = hc.win

		// Multiple mutations before one batch drain coalesce to a single notification.
		win.SetSize(Size{Width: 600, Height: 420})
		win.SetSizeLimits(Size{Width: 200, Height: 150}, Size{Width: 700, Height: 500})
		win.SetMaximized(true)
		hc.app.drainExternalPostsOnce()
		if calls != 1 {
			t.Fatalf("same-batch mutations must coalesce to 1 callback, got %d", calls)
		}
		if win.State() != WindowStateMaximized {
			t.Fatalf("State() after batch 1 = %v, want Maximized", win.State())
		}

		// Second batch delivers the mutation made inside callback #1.
		hc.app.drainExternalPostsOnce()
		if calls != 2 {
			t.Fatalf("callback-enqueued mutation must fire in batch 2, got %d", calls)
		}

		// A third independent batch fires again (multiple batches within one frame/pump).
		win.SetMaximized(false)
		hc.app.drainExternalPostsOnce()
		if calls != 3 {
			t.Fatalf("third batch notify count = %d, want 3", calls)
		}
	})
}

func TestGeometryFlushFailurePaths(t *testing.T) {
	t.Run("post_failure_resets_geometry_flush_state", func(t *testing.T) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:            400,
			Height:           300,
			Root:             Div(),
			OnGeometryChange: func(*Cx) {},
		})
		defer hc.Close()
		w := hc.win
		w.async.closedAtomic.Store(true)
		defer w.async.closedAtomic.Store(false)

		w.SetMaximized(true)
		g := &w.meta.geometry
		if len(g.headlessReqs) != 0 || g.flushQueued || g.notifyPending {
			t.Fatalf("failed post left dirty flush state: reqs=%v queued=%v pending=%v",
				g.headlessReqs, g.flushQueued, g.notifyPending)
		}
	})

	t.Run("drop_on_close_and_stopping_guard_suppress_notification", func(t *testing.T) {
		var calls int
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:            400,
			Height:           300,
			Root:             Div(),
			OnGeometryChange: func(*Cx) { calls++ },
		})
		w := hc.win
		w.SetMaximized(true)
		if !w.meta.geometry.flushQueued {
			t.Fatal("expected queued flush before close")
		}
		hc.Close()
		g := &w.meta.geometry
		if len(g.headlessReqs) != 0 || g.flushQueued || g.notifyPending || calls != 0 {
			t.Fatalf("close drop failed: reqs=%v queued=%v pending=%v calls=%d",
				g.headlessReqs, g.flushQueued, g.notifyPending, calls)
		}

		// Real window entering stopping drops queued flush without notifying.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var gw *fakeGeometryRealWindow
		var realCalls int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			gw = newFakeGeometryRealWindow(plat, opts, h)
			return gw, nil
		}
		err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			rw, err := a.OpenWindow(WindowOptions{
				Width:            400,
				Height:           300,
				OnGeometryChange: func(*Cx) { realCalls++ },
			}, Div())
			if err != nil {
				return err
			}
			gw.state = platform.WindowStateMaximized
			gw.h.StateChanged()
			rw.host.appHost.stopPhase.Store(uint32(hostStopping))
			rw.flushGeometry()
			if rw.meta.geometry.flushQueued || rw.meta.geometry.notifyPending || realCalls != 0 {
				t.Fatalf("stopping flushGeometry did not drop cleanly: queued=%v pending=%v calls=%d",
					rw.meta.geometry.flushQueued, rw.meta.geometry.notifyPending, realCalls)
			}
			// Also verify markGeometryChanged is gated while stopping.
			rw.markGeometryChanged()
			if rw.meta.geometry.flushQueued || rw.meta.geometry.notifyPending {
				t.Fatal("stopping markGeometryChanged must be no-op")
			}
			rw.host.appHost.stopPhase.Store(uint32(hostRunning))
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("callback_panic_propagates_without_retry_and_recovers_for_next_change", func(t *testing.T) {
		var calls int
		shouldPanic := true
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root:   Div(),
			OnGeometryChange: func(*Cx) {
				calls++
				if shouldPanic {
					shouldPanic = false
					panic("geom-cb-boom")
				}
			},
		})
		defer hc.Close()
		w := hc.win
		w.SetMaximized(true)

		var pv any
		func() {
			defer func() { pv = recover() }()
			hc.app.drainExternalPostsOnce()
		}()
		if pv != "geom-cb-boom" {
			t.Fatalf("panic = %#v, want geom-cb-boom", pv)
		}
		if w.meta.geometry.flushQueued || w.meta.geometry.notifyPending {
			t.Fatalf("post-panic flags not clean: queued=%v pending=%v",
				w.meta.geometry.flushQueued, w.meta.geometry.notifyPending)
		}
		// No retry on next drain.
		hc.app.drainExternalPostsOnce()
		if calls != 1 {
			t.Fatalf("panicked callback retried: calls=%d, want 1", calls)
		}
		// Subsequent change notifies cleanly.
		w.SetMaximized(false)
		hc.app.drainExternalPostsOnce()
		if calls != 2 {
			t.Fatalf("subsequent change after callback panic: calls=%d, want 2", calls)
		}
	})

	t.Run("wake_panic_clears_flags_and_subsequent_change_recovers", func(t *testing.T) {
		var calls int
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:            400,
			Height:           300,
			Root:             Div().Style(NewStyle().Width(50).Height(50).Build()),
			OnGeometryChange: func(*Cx) { calls++ },
		})
		defer hc.Close()
		w := hc.win

		// Force dirty frame work during commitWindowStateTuple (Normal clamp) so wakeIfNeedsNextFrame invokes onNeedsFrame.
		w.setHeadlessWindowState(WindowStateMaximized)
		hc.SettleSync()
		calls = 0
		w.SetSizeLimits(Size{Width: 100, Height: 100}, Size{Width: 300, Height: 250})
		hc.SettleSync()
		calls = 0

		w.SetMaximized(false)
		// Arm panicking onNeedsFrame AFTER enqueue so only flushGeometry's wakeIfNeedsNextFrame panics.
		w.setOnNeedsFrame(func() { panic("wake-boom") })

		var pv any
		func() {
			defer func() { pv = recover() }()
			hc.app.drainExternalPostsOnce()
		}()
		if pv != "wake-boom" {
			t.Fatalf("wake panic = %#v, want wake-boom", pv)
		}
		if w.meta.geometry.flushQueued || w.meta.geometry.notifyPending {
			t.Fatalf("wake panic left dangling flags: flushQueued=%v notifyPending=%v",
				w.meta.geometry.flushQueued, w.meta.geometry.notifyPending)
		}
		if calls != 0 {
			t.Fatalf("panicking wake should drop current notification, got calls=%d", calls)
		}

		// Clear panicking wake and verify new geometry change posts & notifies cleanly.
		w.setOnNeedsFrame(nil)
		w.SetMaximized(true)
		hc.app.drainExternalPostsOnce()
		if calls != 1 || w.State() != WindowStateMaximized {
			t.Fatalf("post-wake-panic recovery failed: calls=%d state=%v", calls, w.State())
		}
	})

	t.Run("wake_closes_window_suppresses_callback_and_wake_enqueues_next_batch", func(t *testing.T) {
		// Part A: wake closes window -> OnGeometryChange must NOT run.
		var closedCalls int
		hcClose := newHeadlessCore(corebridge.HeadlessConfig{
			Width:            400,
			Height:           300,
			Root:             Div().Style(NewStyle().Width(50).Height(50).Build()),
			OnGeometryChange: func(*Cx) { closedCalls++ },
		})
		wClose := hcClose.win
		wClose.setHeadlessWindowState(WindowStateMaximized)
		hcClose.SettleSync()
		closedCalls = 0
		wClose.SetSizeLimits(Size{Width: 100, Height: 100}, Size{Width: 300, Height: 250})
		hcClose.SettleSync()
		closedCalls = 0

		wClose.SetMaximized(false)
		wClose.setOnNeedsFrame(func() { hcClose.Close() })
		hcClose.app.drainExternalPostsOnce()
		if !wClose.Closed() || closedCalls != 0 {
			t.Fatalf("wake-induced close must suppress OnGeometryChange: closed=%v calls=%d", wClose.Closed(), closedCalls)
		}

		// Part B: wake enqueues a new state request -> flushQueued was already reset before wake so it runs in next batch.
		var nextCalls int
		hcRequeue := newHeadlessCore(corebridge.HeadlessConfig{
			Width:            400,
			Height:           300,
			Root:             Div().Style(NewStyle().Width(50).Height(50).Build()),
			OnGeometryChange: func(*Cx) { nextCalls++ },
		})
		defer hcRequeue.Close()
		wReq := hcRequeue.win
		wReq.setHeadlessWindowState(WindowStateMaximized)
		hcRequeue.SettleSync()
		nextCalls = 0
		wReq.SetSizeLimits(Size{Width: 100, Height: 100}, Size{Width: 300, Height: 250})
		hcRequeue.SettleSync()
		nextCalls = 0

		wReq.SetMaximized(false)
		triggered := false
		wReq.setOnNeedsFrame(func() {
			if !triggered {
				triggered = true
				wReq.SetFullScreen(true)
			}
		})
		hcRequeue.app.drainExternalPostsOnce()
		if !triggered || wReq.State() != WindowStateNormal || nextCalls != 1 {
			t.Fatalf("batch 1 after wake requeue: triggered=%v state=%v calls=%d", triggered, wReq.State(), nextCalls)
		}
		if !wReq.meta.geometry.flushQueued || len(wReq.meta.geometry.headlessReqs) != 1 {
			t.Fatalf("request enqueued during wake must not stall: queued=%v reqs=%v",
				wReq.meta.geometry.flushQueued, wReq.meta.geometry.headlessReqs)
		}
		hcRequeue.app.drainExternalPostsOnce()
		if wReq.State() != WindowStateFullScreen || nextCalls != 2 {
			t.Fatalf("batch 2 wake-enqueued request failed: state=%v calls=%d", wReq.State(), nextCalls)
		}
	})
}

func TestSizeLimitsGeometrySync(t *testing.T) {
	t.Run("headless_non_normal_updates_dto_and_notifies_without_layout", func(t *testing.T) {
		var calls int
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:            600,
			Height:           450,
			State:            uint8(WindowStateMaximized),
			Root:             Div().Style(NewStyle().Width(50).Height(50).Build()),
			OnGeometryChange: func(*Cx) { calls++ },
		})
		defer hc.Close()
		gb := corebridge.AppBridge(hc.app).(corebridge.GeometryBridge)

		layoutsBefore := hc.Counters().Layouts
		hc.win.SetSizeLimits(Size{Width: 200, Height: 150}, Size{Width: 500, Height: 350})
		hc.Frame()
		if hc.Counters().Layouts != layoutsBefore {
			t.Fatalf("non-Normal SetSizeLimits dirtied layout: %d -> %d", layoutsBefore, hc.Counters().Layouts)
		}
		if hc.win.Size() != (Size{Width: 600, Height: 450}) {
			t.Fatalf("non-Normal SetSizeLimits mutated viewport: %+v", hc.win.Size())
		}
		if calls != 1 {
			t.Fatalf("non-Normal DTO-changing SetSizeLimits notifyCalls = %d, want 1", calls)
		}
		dto, ok := gb.WindowGeometry(hc.win)
		if !ok || dto.NormalWidth != 500 || dto.NormalHeight != 350 {
			t.Fatalf("non-Normal DTO = (%+v, %v), want 500x350", dto, ok)
		}
	})

	t.Run("headless_normal_relaxing_max_after_external_oversize_notifies_without_viewport_change", func(t *testing.T) {
		var calls int
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:            400,
			Height:           300,
			MaxWidth:         400,
			MaxHeight:        300,
			Root:             Div().Style(NewStyle().Width(50).Height(50).Build()),
			OnGeometryChange: func(*Cx) { calls++ },
		})
		defer hc.Close()
		gb := corebridge.AppBridge(hc.app).(corebridge.GeometryBridge)

		// External Resize exceeds max without clamping viewport; derived DTO stays clamped at 400x300.
		hc.Resize(600, 500, 1)
		calls = 0
		if dto, _ := gb.WindowGeometry(hc.win); dto.NormalWidth != 400 || dto.NormalHeight != 300 {
			t.Fatalf("DTO before relax = %+v, want 400x300", dto)
		}

		// Relaxing max to 800x700 keeps viewport at 600x500 (unchanged), yet DTO changes 400x300 -> 600x500.
		hc.win.SetSizeLimits(Size{}, Size{Width: 800, Height: 700})
		hc.app.drainExternalPostsOnce()
		if hc.win.Size() != (Size{Width: 600, Height: 500}) {
			t.Fatalf("viewport unexpectedly changed to %+v", hc.win.Size())
		}
		if dto, _ := gb.WindowGeometry(hc.win); dto.NormalWidth != 600 || dto.NormalHeight != 500 {
			t.Fatalf("DTO after relax = %+v, want 600x500", dto)
		}
		if calls != 1 {
			t.Fatalf("relaxing limits in Normal with changed DTO must notify once, got %d", calls)
		}
	})

	t.Run("native_size_limits_window_samples_and_respects_closing_or_stopping", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var slw *fakeGeometrySizeLimitsRealWindow
		var notifyCalls int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			slw = &fakeGeometrySizeLimitsRealWindow{
				fakeGeometryRealWindow: newFakeGeometryRealWindow(plat, opts, h),
			}
			return slw, nil
		}
		err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{
				Width:            640,
				Height:           480,
				OnGeometryChange: func(*Cx) { notifyCalls++ },
			}, Div())
			if err != nil {
				return err
			}

			// Normal sync: backend clamps its normal size during SetSizeLimits -> sampled & notified.
			slw.onSetLimits = func(f *fakeGeometrySizeLimitsRealWindow, minW, minH, maxW, maxH float32) {
				f.normalW, f.normalH = platform.ClampContentSize(f.normalW, f.normalH, minW, minH, maxW, maxH)
			}
			w.SetSizeLimits(Size{Width: 200, Height: 150}, Size{Width: 500, Height: 350})
			plat.drainPosts()
			if notifyCalls != 1 {
				t.Fatalf("native SizeLimitsWindow sync notifyCalls = %d, want 1", notifyCalls)
			}
			dto, _ := corebridge.AppBridge(a).(corebridge.GeometryBridge).WindowGeometry(w)
			if dto.NormalWidth != 500 || dto.NormalHeight != 350 {
				t.Fatalf("native DTO after SetSizeLimits = %+v, want 500x350", dto)
			}

			// If backend enters stopping inside SetSizeLimits, core must NOT sample or notify.
			normBefore := slw.normalSizeCalls
			slw.onSetLimits = func(f *fakeGeometrySizeLimitsRealWindow, _, _, _, _ float32) {
				f.normalW, f.normalH = 420, 310
				w.host.appHost.stopPhase.Store(uint32(hostStopping))
			}
			w.SetSizeLimits(Size{Width: 100, Height: 100}, Size{Width: 420, Height: 310})
			if slw.normalSizeCalls != normBefore {
				t.Fatalf("stopping inside SetSizeLimits must skip sampling: calls %d -> %d", normBefore, slw.normalSizeCalls)
			}
			w.host.appHost.stopPhase.Store(uint32(hostRunning))

			// If backend closes window inside SetSizeLimits, core must NOT re-sample or notify.
			slw.onSetLimits = func(f *fakeGeometrySizeLimitsRealWindow, _, _, _, _ float32) {
				f.normalW, f.normalH = 380, 290
				f.h.Closed()
			}
			w.SetSizeLimits(Size{Width: 100, Height: 100}, Size{Width: 380, Height: 290})
			plat.drainPosts()
			if !w.Closed() || notifyCalls != 1 {
				t.Fatalf("closing inside SetSizeLimits must suppress notify: closed=%v calls=%d", w.Closed(), notifyCalls)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("native_without_size_limits_window_preserves_t1_intent_only", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var gw *fakeGeometryRealWindow
		var notifyCalls int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			gw = newFakeGeometryRealWindow(plat, opts, h)
			return gw, nil
		}
		err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{
				Width:            640,
				Height:           480,
				OnGeometryChange: func(*Cx) { notifyCalls++ },
			}, Div())
			if err != nil {
				return err
			}
			// T1: real window without SizeLimitsWindow updates core intent only, does not fabricate notification.
			w.SetSizeLimits(Size{Width: 300, Height: 200}, Size{Width: 500, Height: 400})
			plat.drainPosts()
			if w.MinSize() != (Size{Width: 300, Height: 200}) || w.MaxSize() != (Size{Width: 500, Height: 400}) {
				t.Fatalf("T1 intent not recorded: min=%+v max=%+v", w.MinSize(), w.MaxSize())
			}
			if notifyCalls != 0 {
				t.Fatalf("T1 SetSizeLimits must not fabricate OnGeometryChange, got %d", notifyCalls)
			}
			// Subsequent SetSize clamps against updated core limits before forwarding.
			w.SetSize(Size{Width: 900, Height: 100})
			if len(gw.setSizeCalls) != 1 || gw.setSizeCalls[0] != (Size{Width: 500, Height: 200}) {
				t.Fatalf("T1 SetSize forwarding = %+v, want [{500 200}]", gw.setSizeCalls)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

func TestHeadlessStateTransitionTable(t *testing.T) {
	type tuple = windowStateTuple
	const (
		N = WindowStateNormal
		M = WindowStateMaximized
		F = WindowStateFullScreen
		Z = WindowStateMinimized
	)

	// Exhaustive 7 requests x 4 states (with both preFullScreen variants for FullScreen
	// and all 3 lastNonMinimized variants for Minimized).
	cases := []struct {
		name string
		cur  tuple
		req  headlessStateReq
		want tuple
	}{
		// Normal
		{"N/minimize", tuple{N, N, N}, headlessReqMinimize, tuple{Z, N, N}},
		{"N/maximize", tuple{N, N, N}, headlessReqMaximize, tuple{M, M, N}},
		{"N/unmaximize", tuple{N, N, N}, headlessReqUnmaximize, tuple{N, N, N}},
		{"N/toggleMaximize", tuple{N, N, N}, headlessReqToggleMaximize, tuple{M, M, N}},
		{"N/enterFullScreen", tuple{N, N, N}, headlessReqEnterFullScreen, tuple{F, F, N}},
		{"N/exitFullScreen", tuple{N, N, N}, headlessReqExitFullScreen, tuple{N, N, N}},
		{"N/restore", tuple{N, N, N}, headlessReqRestore, tuple{N, N, N}},

		// Maximized
		{"M/minimize", tuple{M, M, N}, headlessReqMinimize, tuple{Z, M, N}},
		{"M/maximize", tuple{M, M, N}, headlessReqMaximize, tuple{M, M, N}},
		{"M/unmaximize", tuple{M, M, N}, headlessReqUnmaximize, tuple{N, N, N}},
		{"M/toggleMaximize", tuple{M, M, N}, headlessReqToggleMaximize, tuple{N, N, N}},
		{"M/enterFullScreen", tuple{M, M, N}, headlessReqEnterFullScreen, tuple{F, F, M}},
		{"M/exitFullScreen", tuple{M, M, N}, headlessReqExitFullScreen, tuple{M, M, N}},
		{"M/restore", tuple{M, M, N}, headlessReqRestore, tuple{M, M, N}},

		// FullScreen (pre=Normal) — A3: maximize -> Maximized, toggleMaximize -> no-op
		{"F(pre=N)/minimize", tuple{F, F, N}, headlessReqMinimize, tuple{Z, F, N}},
		{"F(pre=N)/maximize", tuple{F, F, N}, headlessReqMaximize, tuple{M, M, N}},
		{"F(pre=N)/unmaximize", tuple{F, F, N}, headlessReqUnmaximize, tuple{F, F, N}},
		{"F(pre=N)/toggleMaximize", tuple{F, F, N}, headlessReqToggleMaximize, tuple{F, F, N}},
		{"F(pre=N)/enterFullScreen", tuple{F, F, N}, headlessReqEnterFullScreen, tuple{F, F, N}},
		{"F(pre=N)/exitFullScreen", tuple{F, F, N}, headlessReqExitFullScreen, tuple{N, N, N}},
		{"F(pre=N)/restore", tuple{F, F, N}, headlessReqRestore, tuple{F, F, N}},

		// FullScreen (pre=Maximized)
		{"F(pre=M)/minimize", tuple{F, F, M}, headlessReqMinimize, tuple{Z, F, M}},
		{"F(pre=M)/maximize", tuple{F, F, M}, headlessReqMaximize, tuple{M, M, M}},
		{"F(pre=M)/unmaximize", tuple{F, F, M}, headlessReqUnmaximize, tuple{F, F, M}},
		{"F(pre=M)/toggleMaximize", tuple{F, F, M}, headlessReqToggleMaximize, tuple{F, F, M}},
		{"F(pre=M)/enterFullScreen", tuple{F, F, M}, headlessReqEnterFullScreen, tuple{F, F, M}},
		{"F(pre=M)/exitFullScreen", tuple{F, F, M}, headlessReqExitFullScreen, tuple{M, M, M}},
		{"F(pre=M)/restore", tuple{F, F, M}, headlessReqRestore, tuple{F, F, M}},

		// Minimized (lastNonMinimized=Normal / Maximized / FullScreen)
		{"Z(last=N)/minimize", tuple{Z, N, N}, headlessReqMinimize, tuple{Z, N, N}},
		{"Z(last=N)/maximize", tuple{Z, N, N}, headlessReqMaximize, tuple{Z, N, N}},
		{"Z(last=N)/unmaximize", tuple{Z, N, N}, headlessReqUnmaximize, tuple{Z, N, N}},
		{"Z(last=N)/toggleMaximize", tuple{Z, N, N}, headlessReqToggleMaximize, tuple{Z, N, N}},
		{"Z(last=N)/enterFullScreen", tuple{Z, N, N}, headlessReqEnterFullScreen, tuple{Z, N, N}},
		{"Z(last=N)/exitFullScreen", tuple{Z, N, N}, headlessReqExitFullScreen, tuple{Z, N, N}},
		{"Z(last=N)/restore", tuple{Z, N, N}, headlessReqRestore, tuple{N, N, N}},
		{"Z(last=M)/restore", tuple{Z, M, N}, headlessReqRestore, tuple{M, M, N}},
		{"Z(last=F,pre=M)/restore", tuple{Z, F, M}, headlessReqRestore, tuple{F, F, M}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stepHeadlessState(tc.cur, tc.req); got != tc.want {
				t.Fatalf("stepHeadlessState(%+v, %d) = %+v, want %+v", tc.cur, tc.req, got, tc.want)
			}
		})
	}
}

func TestHeadlessStateBatchFold(t *testing.T) {
	newWin := func(t *testing.T, init WindowState, w, h float32) (*headlessCore, *int) {
		t.Helper()
		calls := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:            w,
			Height:           h,
			State:            uint8(init),
			Root:             Div().Style(NewStyle().Width(50).Height(50).Build()),
			OnGeometryChange: func(*Cx) { calls++ },
		})
		t.Cleanup(hc.Close)
		return hc, &calls
	}

	t.Run("maximize_then_fullscreen_records_preFullScreen_maximized", func(t *testing.T) {
		hc, calls := newWin(t, WindowStateNormal, 500, 400)
		w := hc.win
		w.SetMaximized(true)
		w.SetFullScreen(true)
		hc.app.drainExternalPostsOnce()
		want := windowStateTuple{WindowStateFullScreen, WindowStateFullScreen, WindowStateMaximized}
		if w.meta.geometry.tuple != want || *calls != 1 {
			t.Fatalf("tuple=%+v calls=%d, want %+v / 1", w.meta.geometry.tuple, *calls, want)
		}
		w.SetFullScreen(false)
		hc.app.drainExternalPostsOnce()
		if w.State() != WindowStateMaximized {
			t.Fatalf("exit fullscreen = %v, want Maximized", w.State())
		}
	})

	t.Run("maximize_then_minimize_restores_to_maximized", func(t *testing.T) {
		hc, calls := newWin(t, WindowStateNormal, 500, 400)
		w := hc.win
		w.SetMaximized(true)
		w.Minimize()
		hc.app.drainExternalPostsOnce()
		want := windowStateTuple{WindowStateMinimized, WindowStateMaximized, WindowStateNormal}
		if w.meta.geometry.tuple != want || *calls != 1 {
			t.Fatalf("tuple=%+v calls=%d, want %+v / 1", w.meta.geometry.tuple, *calls, want)
		}
		w.Activate()
		hc.app.drainExternalPostsOnce()
		if w.State() != WindowStateMaximized {
			t.Fatalf("Activate after Maximize+Minimize = %v, want Maximized", w.State())
		}
	})

	t.Run("minimized_activate_maximize_minimize_updates_dto_to_maximized", func(t *testing.T) {
		hc, calls := newWin(t, WindowStateNormal, 500, 400)
		w := hc.win
		w.setHeadlessWindowState(WindowStateMinimized)
		hc.SettleSync()
		*calls = 0

		w.Activate()
		w.SetMaximized(true)
		w.Minimize()
		hc.app.drainExternalPostsOnce()
		want := windowStateTuple{WindowStateMinimized, WindowStateMaximized, WindowStateNormal}
		if w.meta.geometry.tuple != want || *calls != 1 {
			t.Fatalf("tuple=%+v calls=%d, want %+v / 1", w.meta.geometry.tuple, *calls, want)
		}
		dto, _ := corebridge.AppBridge(hc.app).(corebridge.GeometryBridge).WindowGeometry(w)
		if dto.State != uint8(WindowStateMaximized) {
			t.Fatalf("DTO.State = %d, want Maximized", dto.State)
		}
	})

	t.Run("fullscreen_maximize_fullscreen_updates_preFullScreen_silently", func(t *testing.T) {
		hc, calls := newWin(t, WindowStateFullScreen, 500, 400)
		w := hc.win
		w.SetMaximized(true)
		w.SetFullScreen(true)
		hc.app.drainExternalPostsOnce()
		want := windowStateTuple{WindowStateFullScreen, WindowStateFullScreen, WindowStateMaximized}
		if w.meta.geometry.tuple != want {
			t.Fatalf("tuple = %+v, want %+v", w.meta.geometry.tuple, want)
		}
		if *calls != 0 {
			t.Fatalf("preFullScreen-only change must emit 0 notifications, got %d", *calls)
		}
		w.SetFullScreen(false)
		hc.app.drainExternalPostsOnce()
		if w.State() != WindowStateMaximized {
			t.Fatalf("exit fullscreen = %v, want Maximized", w.State())
		}
	})

	t.Run("net_normal_to_normal_does_not_clamp_out_of_bounds_viewport", func(t *testing.T) {
		hc, calls := newWin(t, WindowStateNormal, 800, 600)
		w := hc.win
		w.SetSizeLimits(Size{Width: 800, Height: 600}, Size{})
		// External Resize shrinks viewport below min without clamping.
		hc.Resize(500, 400, 1)
		*calls = 0

		// Same-batch Maximize + Unmaximize folds back to Normal: no net non-Normal -> Normal transition.
		w.SetMaximized(true)
		w.SetMaximized(false)
		hc.app.drainExternalPostsOnce()
		if w.Size() != (Size{Width: 500, Height: 400}) {
			t.Fatalf("net Normal->Normal batch must NOT clamp viewport, got %+v", w.Size())
		}
		if *calls != 0 {
			t.Fatalf("no-op net Normal->Normal batch emitted %d notifications", *calls)
		}
	})

	t.Run("minimize_maximize_and_double_toggle_and_minimize_activate", func(t *testing.T) {
		hc, calls := newWin(t, WindowStateNormal, 500, 400)
		w := hc.win

		// Minimize + SetMaximized(true) -> stays Minimized (maximize is no-op while Minimized).
		w.Minimize()
		w.SetMaximized(true)
		hc.app.drainExternalPostsOnce()
		if w.State() != WindowStateMinimized || *calls != 1 {
			t.Fatalf("Minimize+Maximize: state=%v calls=%d", w.State(), *calls)
		}
		w.Activate()
		hc.app.drainExternalPostsOnce()
		*calls = 0

		// Double ToggleMaximize folds back to Normal with 0 notifications.
		w.ToggleMaximize()
		w.ToggleMaximize()
		hc.app.drainExternalPostsOnce()
		if w.State() != WindowStateNormal || *calls != 0 {
			t.Fatalf("double ToggleMaximize: state=%v calls=%d", w.State(), *calls)
		}

		// Minimize + Activate in same batch folds back to Normal with 0 notifications.
		w.Minimize()
		w.Activate()
		hc.app.drainExternalPostsOnce()
		if w.State() != WindowStateNormal || *calls != 0 {
			t.Fatalf("Minimize+Activate: state=%v calls=%d", w.State(), *calls)
		}
	})
}

func TestHeadlessExternalStateOverridesQueue(t *testing.T) {
	var calls int
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:            500,
		Height:           400,
		Root:             Div().Style(NewStyle().Width(50).Height(50).Build()),
		OnGeometryChange: func(*Cx) { calls++ },
	})
	defer hc.Close()
	w := hc.win

	// External SetWindowState clears queued requests and takes effect immediately.
	w.SetFullScreen(true)
	if len(w.meta.geometry.headlessReqs) != 1 {
		t.Fatalf("expected 1 queued req, got %d", len(w.meta.geometry.headlessReqs))
	}
	w.setHeadlessWindowState(WindowStateMaximized)
	if w.State() != WindowStateMaximized || len(w.meta.geometry.headlessReqs) != 0 {
		t.Fatalf("external override failed: state=%v reqs=%v", w.State(), w.meta.geometry.headlessReqs)
	}
	hc.app.drainExternalPostsOnce()
	if w.State() != WindowStateMaximized || calls != 1 {
		t.Fatalf("queued FullScreen leaked past external override: state=%v calls=%d", w.State(), calls)
	}

	// Out-of-range external state is ignored without disturbing queued requests.
	w.SetFullScreen(true)
	w.setHeadlessWindowState(WindowState(99))
	if len(w.meta.geometry.headlessReqs) != 1 || w.State() != WindowStateMaximized {
		t.Fatalf("out-of-range state touched queue/state: reqs=%v state=%v", w.meta.geometry.headlessReqs, w.State())
	}

	// Hidden window ignores external state without disturbing queued state.
	w.hidden = true
	w.setHeadlessWindowState(WindowStateNormal)
	if len(w.meta.geometry.headlessReqs) != 1 || w.State() != WindowStateMaximized {
		t.Fatalf("hidden external state touched queue/state: reqs=%v state=%v", w.meta.geometry.headlessReqs, w.State())
	}
	w.hidden = false

	// Native platform window ignores setHeadlessWindowState without disturbing queue.
	w.plat = newFakeCursorPlat()
	w.setHeadlessWindowState(WindowStateNormal)
	if len(w.meta.geometry.headlessReqs) != 1 || w.State() != WindowStateMaximized {
		t.Fatalf("non-headless permit touched queue/state: reqs=%v state=%v", w.meta.geometry.headlessReqs, w.State())
	}
	w.plat = nil

	hc.app.drainExternalPostsOnce()
	if w.State() != WindowStateFullScreen {
		t.Fatalf("preserved queued request did not apply: state=%v", w.State())
	}
}

func TestHeadlessHideGeometryState(t *testing.T) {
	t.Run("fullscreen_normalizes_to_normal_and_clamps_and_notifies", func(t *testing.T) {
		var calls int
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:            600,
			Height:           450,
			State:            uint8(WindowStateFullScreen),
			Root:             Div().Style(NewStyle().Width(50).Height(50).Build()),
			OnGeometryChange: func(*Cx) { calls++ },
		})
		defer hc.Close()
		w := hc.win
		w.SetSizeLimits(Size{Width: 200, Height: 150}, Size{Width: 500, Height: 350})
		hc.SettleSync()
		calls = 0

		w.Minimize() // queued request must be cleared on Hide
		w.Hide()
		if w.State() != WindowStateNormal || len(w.meta.geometry.headlessReqs) != 0 {
			t.Fatalf("Hide from FullScreen: state=%v reqs=%v", w.State(), w.meta.geometry.headlessReqs)
		}
		if w.Size() != (Size{Width: 500, Height: 350}) {
			t.Fatalf("Hide normalizing FullScreen->Normal must clamp viewport: got %+v", w.Size())
		}
		hc.app.drainExternalPostsOnce()
		if calls != 1 {
			t.Fatalf("Hide FullScreen->Normal notifyCalls = %d, want 1", calls)
		}
	})

	t.Run("minimized_with_fullscreen_restore_state_normalizes_restore_and_notifies_while_hidden", func(t *testing.T) {
		var calls int
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:            500,
			Height:           400,
			State:            uint8(WindowStateFullScreen),
			Root:             Div().Style(NewStyle().Width(50).Height(50).Build()),
			OnGeometryChange: func(*Cx) { calls++ },
		})
		defer hc.Close()
		w := hc.win
		w.setHeadlessWindowState(WindowStateMinimized)
		hc.SettleSync()
		calls = 0

		w.Hide()
		if w.State() != WindowStateMinimized {
			t.Fatalf("Hide from Minimized(last=FullScreen) changed state to %v", w.State())
		}
		dto, _ := corebridge.AppBridge(hc.app).(corebridge.GeometryBridge).WindowGeometry(w)
		if dto.State != uint8(WindowStateNormal) {
			t.Fatalf("DTO.State after Hide = %d, want Normal", dto.State)
		}
		hc.app.drainExternalPostsOnce()
		if calls != 1 {
			t.Fatalf("Minimized restore-state normalization on Hide must notify once, got %d", calls)
		}
	})

	t.Run("maximized_preserved_on_hide_and_flush_running_return_path_notifies", func(t *testing.T) {
		var calls int
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:            500,
			Height:           400,
			State:            uint8(WindowStateMaximized),
			Root:             Div().Style(NewStyle().Width(50).Height(50).Build()),
			OnGeometryChange: func(*Cx) { calls++ },
		})
		defer hc.Close()
		w := hc.win
		w.Minimize()
		w.Hide()
		hc.app.drainExternalPostsOnce()
		if w.State() != WindowStateMaximized || len(w.meta.geometry.headlessReqs) != 0 || calls != 0 {
			t.Fatalf("Hide from Maximized: state=%v reqs=%v calls=%d", w.State(), w.meta.geometry.headlessReqs, calls)
		}

		// Also cover applyHideTransition's flushRunning early return path.
		var flushCalls int
		hcFlush := newHeadlessCore(corebridge.HeadlessConfig{
			Width:            500,
			Height:           400,
			State:            uint8(WindowStateFullScreen),
			Root:             Div().Style(NewStyle().Width(50).Height(50).Build()),
			OnGeometryChange: func(*Cx) { flushCalls++ },
		})
		defer hcFlush.Close()
		hcFlush.win.input.flush.phase = flushRunning
		hcFlush.win.Hide()
		hcFlush.win.input.flush.phase = flushIdle
		hcFlush.app.drainExternalPostsOnce()
		if hcFlush.win.State() != WindowStateNormal || flushCalls != 1 {
			t.Fatalf("flushRunning Hide path: state=%v calls=%d, want Normal/1", hcFlush.win.State(), flushCalls)
		}
	})

	t.Run("native_hide_skips_headless_fullscreen_normalization", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var gw *fakeGeometryRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			gw = newFakeGeometryRealWindow(plat, opts, h)
			gw.state = platform.WindowStateFullScreen
			return gw, nil
		}
		err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{Width: 500, Height: 400}, Div())
			if err != nil {
				return err
			}
			w.Hide()
			if w.State() != WindowStateFullScreen {
				t.Fatalf("native Hide must not run headless FullScreen->Normal normalization, got %v", w.State())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("ime_veto_of_hide_leaves_state_and_queue_untouched", func(t *testing.T) {
		st := NewTextFieldState("")
		var hc *headlessCore
		var calls int
		armed := false
		hc = newHeadlessCore(corebridge.HeadlessConfig{
			Width:  320,
			Height: 160,
			State:  uint8(WindowStateFullScreen),
			Root: EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
				OnChange: func(*Cx, string) {
					if !armed {
						return
					}
					armed = false
					// Veto Hide by requesting Show during IME exit settlement.
					hc.win.show()
				},
			}).ID("ed").Style(NewStyle().Width(200).Height(32).Build()),
			OnGeometryChange: func(*Cx) { calls++ },
		})
		defer hc.Close()
		focusEditableByID(t, hc, "ed")
		hc.win.sendPreedit("ni", 2)
		hc.Frame()
		calls = 0

		hc.win.Minimize() // queued request must remain intact when Hide is vetoed
		armed = true
		hc.win.Hide()
		if hc.win.hidden {
			t.Fatal("expected IME callback to veto Hide")
		}
		if hc.win.State() != WindowStateFullScreen || len(hc.win.meta.geometry.headlessReqs) != 1 {
			t.Fatalf("vetoed Hide mutated geometry: state=%v reqs=%v", hc.win.State(), hc.win.meta.geometry.headlessReqs)
		}
		if calls != 0 {
			t.Fatalf("vetoed Hide notified %d times", calls)
		}
	})
}

func TestHeadlessRestoreClampsLimits(t *testing.T) {
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                500,
		Height:               400,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root:                 Div().ID("box").Style(NewStyle().WidthPercent(100).HeightPercent(100).Build()),
	})
	defer hc.Close()
	w := hc.win

	// 1. 500x400 -> Maximized -> min 800x600 (no layout) -> Normal => 800x600 + VerifyIncremental.
	w.SetMaximized(true)
	hc.SettleSync()
	layoutsBefore := hc.Counters().Layouts
	w.SetSizeLimits(Size{Width: 800, Height: 600}, Size{})
	hc.Frame()
	if hc.Counters().Layouts != layoutsBefore {
		t.Fatalf("Maximized SetSizeLimits triggered layout: %d -> %d", layoutsBefore, hc.Counters().Layouts)
	}
	if w.Size() != (Size{Width: 500, Height: 400}) {
		t.Fatalf("Maximized viewport changed before restore: %+v", w.Size())
	}
	w.SetMaximized(false)
	hc.SettleSync()
	if w.Size() != (Size{Width: 800, Height: 600}) {
		t.Fatalf("restore Normal min clamp = %+v, want {800 600}", w.Size())
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after min clamp: %v", err)
	}

	// 2. Max tightened while Maximized -> restoring Normal clamps down to 400x300.
	w.SetMaximized(true)
	hc.SettleSync()
	w.SetSizeLimits(Size{Width: 200, Height: 150}, Size{Width: 400, Height: 300})
	hc.SettleSync()
	w.SetMaximized(false)
	hc.SettleSync()
	if w.Size() != (Size{Width: 400, Height: 300}) {
		t.Fatalf("restore Normal max clamp = %+v, want {400 300}", w.Size())
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after max clamp: %v", err)
	}

	// 3. In-bounds viewport stays unchanged when restoring Normal.
	w.SetMaximized(true)
	hc.SettleSync()
	w.SetSizeLimits(Size{Width: 200, Height: 150}, Size{Width: 700, Height: 600})
	hc.SettleSync()
	w.SetMaximized(false)
	hc.SettleSync()
	if w.Size() != (Size{Width: 400, Height: 300}) {
		t.Fatalf("in-bounds restore mutated viewport: %+v, want {400 300}", w.Size())
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after in-bounds restore: %v", err)
	}
}

func TestHeadlessActivateRestoreOrdering(t *testing.T) {
	t.Run("minimize_inside_on_active_change_wins_over_activate_restore", func(t *testing.T) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  500,
			Height: 400,
			Root:   Div().Style(NewStyle().Width(50).Height(50).Build()),
		})
		defer hc.Close()
		w := hc.win
		w.setActive(false)
		w.setHeadlessWindowState(WindowStateMinimized)
		hc.SettleSync()

		onActiveCalled := false
		w.meta.onActiveChange = func(_ *Cx, active bool) {
			if active {
				onActiveCalled = true
				w.Minimize()
			}
		}

		w.Activate()
		hc.app.drainExternalPostsOnce()
		if !onActiveCalled {
			t.Fatal("expected OnActiveChange(true)")
		}
		if w.State() != WindowStateMinimized {
			t.Fatalf("Minimize inside OnActiveChange(true) was overwritten: state=%v, want Minimized", w.State())
		}
	})

	t.Run("show_closing_or_rehiding_prevents_enqueue_and_wake_closing_prevents_activate", func(t *testing.T) {
		// Case A: onNeedsFrame during show() closes the window -> must not enqueue restore or activate.
		hcShowClose := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root:   Div().Style(NewStyle().Width(50).Height(50).Build()),
		})
		wA := hcShowClose.win
		wA.setActive(false)
		wA.setHeadlessWindowState(WindowStateMinimized)
		wA.Hide()
		wA.pipeline.render.visualStale = true
		wA.setOnNeedsFrame(func() { hcShowClose.Close() })
		wA.Activate()
		if !wA.Closed() || wA.Active() {
			t.Fatalf("show-close failed: closed=%v active=%v", wA.Closed(), wA.Active())
		}

		// Case B: onNeedsFrame during show() re-hides the window -> must not enqueue restore or activate.
		hcShowRehide := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root:   Div().Style(NewStyle().Width(50).Height(50).Build()),
		})
		defer hcShowRehide.Close()
		wB := hcShowRehide.win
		wB.setActive(false)
		wB.setHeadlessWindowState(WindowStateMinimized)
		wB.Hide()
		wB.pipeline.render.visualStale = true
		rehid := false
		wB.setOnNeedsFrame(func() {
			if !rehid {
				rehid = true
				wB.Hide()
			}
		})
		wB.Activate()
		if !rehid || !wB.hidden || wB.Active() || len(wB.meta.geometry.headlessReqs) != 0 {
			t.Fatalf("show-rehide failed: rehid=%v hidden=%v active=%v reqs=%v",
				rehid, wB.hidden, wB.Active(), wB.meta.geometry.headlessReqs)
		}

		// Case C: onNeedsFrame during enqueueHeadlessStateReq(restore) closes window -> must not activate.
		hcWakeClose := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root:   Div().Style(NewStyle().Width(50).Height(50).Build()),
		})
		wC := hcWakeClose.win
		wC.setActive(false)
		wC.setHeadlessWindowState(WindowStateMinimized)
		hcWakeClose.SettleSync()
		activeCalls := 0
		wC.meta.onActiveChange = func(_ *Cx, active bool) {
			if active {
				activeCalls++
			}
		}
		wC.setOnNeedsFrame(func() { hcWakeClose.Close() })
		wC.Activate()
		if !wC.Closed() || wC.Active() || activeCalls != 0 {
			t.Fatalf("wake-close failed: closed=%v active=%v activeCalls=%d", wC.Closed(), wC.Active(), activeCalls)
		}
	})

	t.Run("lifeDepth_reentrant_activate_preserves_or_discards_restore_by_target_visibility", func(t *testing.T) {
		for _, rehideInWake := range []bool{false, true} {
			name := "sync_wake_pumps_without_rehide"
			if rehideInWake {
				name = "sync_wake_rehides_and_discards_restore"
			}
			t.Run(name, func(t *testing.T) {
				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Width:  300,
					Height: 200,
					Root:   Div().Style(NewStyle().Width(200).Height(100).Build()),
				})
				defer hc.Close()
				w := hc.win
				w.setActive(false)
				w.setHeadlessWindowState(WindowStateMaximized)
				w.setHeadlessWindowState(WindowStateMinimized)
				hc.SettleSync()

				reentered := false
				wakeRan := false
				// Trigger synchronous onNeedsFrame via applyHideTransition's flushRunning
				// wakeIfPendingDeferredWork while lifeDepth > 0 && w.hidden == true.
				w.pipeline.render.visualStale = true
				w.input.flush.phase = flushRunning
				w.setOnNeedsFrame(func() {
					if reentered {
						return
					}
					reentered = true
					w.input.flush.phase = flushIdle
					if w.ime.lifeDepth == 0 || !w.hidden {
						t.Errorf("expected lifeDepth>0 && hidden during applyHideTransition wake, got lifeDepth=%d hidden=%v",
							w.ime.lifeDepth, w.hidden)
					}
					w.setOnNeedsFrame(func() {
						if wakeRan {
							return
						}
						wakeRan = true
						if rehideInWake {
							w.Hide()
						}
						hc.app.drainExternalPostsOnce()
					})
					w.Activate()
				})
				w.Hide()
				w.input.flush.phase = flushIdle
				w.setOnNeedsFrame(nil)
				hc.app.drainExternalPostsOnce()

				if !reentered || !wakeRan {
					t.Fatalf("reentry did not execute as expected: reentered=%v wakeRan=%v", reentered, wakeRan)
				}
				if rehideInWake {
					if !w.hidden || w.Active() || w.State() != WindowStateMinimized {
						t.Fatalf("rehide in wake must discard restore and stay hidden/minimized: hidden=%v active=%v state=%v",
							w.hidden, w.Active(), w.State())
					}
				} else {
					if w.hidden || !w.Active() || w.State() != WindowStateMaximized {
						t.Fatalf("reentrant Activate with sync pump must restore & activate: hidden=%v active=%v state=%v",
							w.hidden, w.Active(), w.State())
					}
				}
			})
		}
	})
}

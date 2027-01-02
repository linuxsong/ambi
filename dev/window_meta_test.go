package dev_test

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestHeadlessOptionsMetaCursorInsetsAndWindowState(t *testing.T) {
	// 1. Pre-first-frame initialization order for all 5 new options:
	//    Width/Height clamped by normalized Min/Max before Frame 1, Title & sanitized Insets visible in Frame 1 Build,
	//    out-of-range WindowState normalized to WindowStateNormal.
	var frame1Insets core.WindowInsets
	var latestInsets core.WindowInsets
	frameBuilds := 0
	nan := float32(math.NaN())

	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			frameBuilds++
			in := cx.WindowInsets()
			if frameBuilds == 1 {
				frame1Insets = in
			}
			latestInsets = in
			return core.Row(
				core.Div().ID("hoverBox").Style(core.NewStyle().Width(100).Height(80).
					Hover(core.NewStyle().Cursor(core.CursorPointer).Build()).Build()),
				core.Div().ID("grabBox").Style(core.NewStyle().Width(100).Height(80).Cursor(core.CursorGrab).Build()),
			).ID("rootRow").Style(core.NewStyle().WidthPercent(100).HeightPercent(100).Build())
		}),
		dev.WithSize(100, 100),
		dev.WithTitle("InitialTitle"),
		dev.WithMinSize(320, 240),
		dev.WithMaxSize(280, 600), // maxW < minW -> raised to 320
		dev.WithWindowInsets(core.WindowInsets{
			SafeArea: core.EdgeInsets{Top: 44, Left: -5, Bottom: 34, Right: nan},
			Keyboard: core.EdgeInsets{Bottom: 260},
		}),
		dev.WithWindowState(core.WindowState(99)), // out-of-range falls back to Normal
	)

	wantInitialInsets := core.WindowInsets{
		SafeArea: core.EdgeInsets{Top: 44, Bottom: 34},
		Keyboard: core.EdgeInsets{Bottom: 260},
	}
	rootInfo, err := dev.Inspect(h, "rootRow")
	if err != nil {
		t.Fatalf("Inspect(rootRow): %v", err)
	}
	if rootInfo.Bounds.Width != 320 || rootInfo.Bounds.Height != 240 {
		t.Fatalf("Frame 1 viewport clamp before render: rootRow bounds = %+v, want 320x240", rootInfo.Bounds)
	}
	if frame1Insets != wantInitialInsets {
		t.Fatalf("Frame 1 Build WindowInsets = %+v, want %+v", frame1Insets, wantInitialInsets)
	}
	if h.Title() != "InitialTitle" || h.Size() != (core.Size{Width: 320, Height: 240}) ||
		h.MinSize() != (core.Size{Width: 320, Height: 240}) || h.MaxSize() != (core.Size{Width: 320, Height: 600}) ||
		h.WindowInsets() != wantInitialInsets || h.Cursor() != core.CursorDefault {
		t.Fatalf("initial Headless getters mismatch: title=%q size=%+v min=%+v max=%+v insets=%+v cursor=%v",
			h.Title(), h.Size(), h.MinSize(), h.MaxSize(), h.WindowInsets(), h.Cursor())
	}

	// 2. Cursor() updates live via black-box pointer events (no extra Frame needed).
	if err := h.Hover("hoverBox"); err != nil {
		t.Fatalf("Hover(hoverBox): %v", err)
	}
	if h.Cursor() != core.CursorPointer {
		t.Fatalf("Cursor() over hover pointer box = %v, want CursorPointer", h.Cursor())
	}
	if err := h.Hover("grabBox"); err != nil {
		t.Fatalf("Hover(grabBox): %v", err)
	}
	if h.Cursor() != core.CursorGrab {
		t.Fatalf("Cursor() over static grab box = %v, want CursorGrab", h.Cursor())
	}

	// 3. SetTitle / SetSizeLimits / SetWindowInsets / SetWindowState do NOT force synchronous Frame renders.
	rendersBefore := h.Counters().Renders
	h.SetTitle("UpdatedTitle")
	h.SetSizeLimits(core.Size{Width: 200, Height: 180}, core.Size{Width: 500, Height: 400})
	h.SetWindowInsets(core.WindowInsets{
		SafeArea: core.EdgeInsets{Top: 12},
		Keyboard: core.EdgeInsets{Bottom: 180},
	})
	h.SetWindowState(core.WindowStateMaximized)
	if h.Counters().Renders != rendersBefore {
		t.Fatalf("meta/insets/state setters forced synchronous render: %d -> %d", rendersBefore, h.Counters().Renders)
	}
	if h.Title() != "UpdatedTitle" || h.MinSize() != (core.Size{Width: 200, Height: 180}) ||
		h.MaxSize() != (core.Size{Width: 500, Height: 400}) ||
		h.WindowInsets() != (core.WindowInsets{SafeArea: core.EdgeInsets{Top: 12}, Keyboard: core.EdgeInsets{Bottom: 180}}) {
		t.Fatalf("updated Headless getters mismatch")
	}
	h.Frame()
	if latestInsets != (core.WindowInsets{SafeArea: core.EdgeInsets{Top: 12}, Keyboard: core.EdgeInsets{Bottom: 180}}) {
		t.Fatalf("Frame() did not deliver updated insets to Build: %+v", latestInsets)
	}

	// 4. ADR-066 §4.8 (D2575): Resize while Maximized, then SetWindowState(Normal)
	//    clamps an out-of-bounds viewport to [MinSize, MaxSize] (200x180..500x400).
	h.Resize(1024, 768, 2)
	if h.Size() != (core.Size{Width: 1024, Height: 768}) {
		t.Fatalf("Size() after Maximized Resize = %+v, want {1024 768}", h.Size())
	}
	h.SetWindowState(core.WindowStateNormal)
	if h.Size() != (core.Size{Width: 500, Height: 400}) {
		t.Fatalf("SetWindowState(Normal) must clamp out-of-bounds viewport: got %+v, want {500 400}", h.Size())
	}

	// Verify SetSizeLimits in Normal clamps current viewport immediately without running Frame.
	h.SetSizeLimits(core.Size{Width: 200, Height: 180}, core.Size{Width: 480, Height: 360})
	if h.Size() != (core.Size{Width: 480, Height: 360}) {
		t.Fatalf("Normal SetSizeLimits clamp = %+v, want {480 360}", h.Size())
	}
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}

	// 5. Closed window: all 10 HeadlessHandle methods return safe zero values / no-op without panic.
	h.Close()
	h.SetTitle("AfterClose")
	h.SetSizeLimits(core.Size{Width: 10, Height: 10}, core.Size{Width: 20, Height: 20})
	h.SetWindowInsets(core.WindowInsets{SafeArea: core.EdgeInsets{Top: 50}})
	h.SetWindowState(core.WindowStateMinimized)
	if h.Cursor() != core.CursorDefault || h.Title() != "" || h.Size() != (core.Size{}) ||
		h.MinSize() != (core.Size{}) || h.MaxSize() != (core.Size{}) || h.WindowInsets() != (core.WindowInsets{}) {
		t.Fatalf("closed Headless getters violated zero contract")
	}

	// 6. Nil and zero-value *dev.Headless receivers: all 10 methods safe zero / no-op.
	var nilH *dev.Headless
	var zeroH dev.Headless
	for _, target := range []*dev.Headless{nilH, &zeroH} {
		target.SetTitle("x")
		target.SetSizeLimits(core.Size{Width: 1, Height: 1}, core.Size{Width: 2, Height: 2})
		target.SetWindowInsets(core.WindowInsets{SafeArea: core.EdgeInsets{Top: 1}})
		target.SetWindowState(core.WindowStateFullScreen)
		if target.Cursor() != core.CursorDefault || target.Title() != "" || target.Size() != (core.Size{}) ||
			target.MinSize() != (core.Size{}) || target.MaxSize() != (core.Size{}) || target.WindowInsets() != (core.WindowInsets{}) {
			t.Fatalf("nil/zero Headless getters violated zero contract")
		}
	}
}

func TestHeadlessWindowStateOptionAndSetterAffectViewportPolicy(t *testing.T) {
	// 1. WithWindowState(Maximized) freezes viewport against SetSizeLimits clamping,
	//    while still recording normalized limits; SetWindowState(Normal) clamps an
	//    out-of-bounds viewport immediately to [MinSize, MaxSize] (ADR-066 §4.8, D2575)
	//    and restores clamping on subsequent Normal limit tightenings.
	hMax := dev.NewHeadless(
		core.Div().Style(core.NewStyle().Width(50).Height(50).Build()),
		dev.WithSize(400, 300),
		dev.WithWindowState(core.WindowStateMaximized),
	)
	defer hMax.Close()

	hMax.SetSizeLimits(core.Size{Width: 100, Height: 100}, core.Size{Width: 250, Height: 200})
	if hMax.Size() != (core.Size{Width: 400, Height: 300}) {
		t.Fatalf("Maximized WithWindowState must freeze viewport against SetSizeLimits clamp: got %+v, want {400 300}", hMax.Size())
	}
	if hMax.MinSize() != (core.Size{Width: 100, Height: 100}) || hMax.MaxSize() != (core.Size{Width: 250, Height: 200}) {
		t.Fatalf("Maximized SetSizeLimits did not record limits: min=%+v max=%+v", hMax.MinSize(), hMax.MaxSize())
	}
	hMax.SetWindowState(core.WindowStateNormal)
	if hMax.Size() != (core.Size{Width: 250, Height: 200}) {
		t.Fatalf("SetWindowState(Normal) must clamp out-of-bounds viewport: got %+v, want {250 200}", hMax.Size())
	}
	hMax.SetSizeLimits(core.Size{Width: 100, Height: 100}, core.Size{Width: 260, Height: 210})
	if hMax.Size() != (core.Size{Width: 250, Height: 200}) {
		t.Fatalf("relaxing max in Normal must keep in-bounds viewport: got %+v, want {250 200}", hMax.Size())
	}
	// Tightening limits in Normal clamps the viewport immediately.
	hMax.SetSizeLimits(core.Size{Width: 100, Height: 100}, core.Size{Width: 220, Height: 180})
	if hMax.Size() != (core.Size{Width: 220, Height: 180}) {
		t.Fatalf("tightening limits in Normal must clamp viewport: got %+v, want {220 180}", hMax.Size())
	}

	// 2. Out-of-range WithWindowState(99) normalizes to WindowStateNormal so
	//    SetSizeLimits immediately clamps the viewport.
	hOOB := dev.NewHeadless(
		core.Div().Style(core.NewStyle().Width(50).Height(50).Build()),
		dev.WithSize(400, 300),
		dev.WithWindowState(core.WindowState(99)),
	)
	defer hOOB.Close()

	hOOB.SetSizeLimits(core.Size{Width: 100, Height: 100}, core.Size{Width: 250, Height: 200})
	if hOOB.Size() != (core.Size{Width: 250, Height: 200}) {
		t.Fatalf("out-of-range WithWindowState(99) must fall back to Normal clamping: got %+v, want {250 200}", hOOB.Size())
	}

	// 3. Out-of-range SetWindowState(99) is ignored without clearing Maximized freeze;
	//    Resize while Maximized + SetWindowState(Normal) clamps the out-of-bounds
	//    viewport to [MinSize, MaxSize] (ADR-066 §4.8, D2575) and resumes Normal clamping.
	hOOB.SetWindowState(core.WindowStateMaximized)
	hOOB.SetWindowState(core.WindowState(99))
	hOOB.SetSizeLimits(core.Size{Width: 100, Height: 100}, core.Size{Width: 180, Height: 140})
	if hOOB.Size() != (core.Size{Width: 250, Height: 200}) {
		t.Fatalf("out-of-range SetWindowState(99) broke Maximized freeze: got %+v, want {250 200}", hOOB.Size())
	}
	hOOB.Resize(640, 480, 2)
	hOOB.SetWindowState(core.WindowStateNormal)
	if hOOB.Size() != (core.Size{Width: 180, Height: 140}) {
		t.Fatalf("SetWindowState(Normal) must clamp out-of-bounds Maximized Resize viewport: got %+v, want {180 140}", hOOB.Size())
	}
	hOOB.SetSizeLimits(core.Size{Width: 100, Height: 100}, core.Size{Width: 320, Height: 240})
	if hOOB.Size() != (core.Size{Width: 180, Height: 140}) {
		t.Fatalf("relaxing max after restoring Normal must keep in-bounds viewport: got %+v, want {180 140}", hOOB.Size())
	}
	hOOB.SetSizeLimits(core.Size{Width: 100, Height: 100}, core.Size{Width: 160, Height: 120})
	if hOOB.Size() != (core.Size{Width: 160, Height: 120}) {
		t.Fatalf("tightening limits in Normal clamp = %+v, want {160 120}", hOOB.Size())
	}
}

func TestHeadlessOnGeometryChangeOption(t *testing.T) {
	t.Run("callback_invoked_and_untyped_nil_clears_previous_option", func(t *testing.T) {
		var calls int
		h := dev.NewHeadless(
			core.Div().Style(core.NewStyle().Width(50).Height(50).Build()),
			dev.WithSize(400, 300),
			dev.WithOnGeometryChange(func(cx *core.Cx) {
				if cx == nil {
					t.Error("expected non-nil Cx in OnGeometryChange")
				}
				calls++
			}),
		)
		defer h.Close()
		if calls != 0 {
			t.Fatalf("initial frame should not invoke OnGeometryChange, got %d", calls)
		}
		h.Resize(500, 350, 1)
		if calls != 1 {
			t.Fatalf("Resize should invoke OnGeometryChange once, got %d", calls)
		}

		// Passing nil overrides a previously set callback and must not store typed-nil.
		var clearedCalls int
		hCleared := dev.NewHeadless(
			core.Div().Style(core.NewStyle().Width(50).Height(50).Build()),
			dev.WithSize(400, 300),
			dev.WithOnGeometryChange(func(*core.Cx) { clearedCalls++ }),
			dev.WithOnGeometryChange(nil),
		)
		defer hCleared.Close()
		hCleared.Resize(520, 360, 1)
		hCleared.SetWindowState(core.WindowStateMaximized)
		hCleared.Frame()
		if clearedCalls != 0 {
			t.Fatalf("cleared callback must not fire, got %d", clearedCalls)
		}
	})

	t.Run("direct_corebridge_typed_nil_treated_as_no_callback", func(t *testing.T) {
		var typedNil func(*core.Cx)
		hh := corebridge.NewHeadless(corebridge.HeadlessConfig{
			Width:            400,
			Height:           300,
			Root:             core.Div().Style(core.NewStyle().Width(50).Height(50).Build()),
			OnGeometryChange: typedNil,
		})
		defer hh.Close()
		hh.Resize(480, 320, 1)
		hh.SetWindowState(uint8(core.WindowStateMaximized))
		hh.Frame()
	})

	t.Run("wrong_type_panics_before_app_creation_or_app_validation", func(t *testing.T) {
		// Pass an invalid App too: OnGeometryChange type assertion MUST run before
		// App creation or App type validation, guaranteeing zero side effects.
		for _, bad := range []any{func() {}, "bad-fn", 123, (func())(nil)} {
			var pv any
			func() {
				defer func() { pv = recover() }()
				_ = corebridge.NewHeadless(corebridge.HeadlessConfig{
					App:              "invalid-app-must-not-be-checked-first",
					OnGeometryChange: bad,
				})
			}()
			const want = "core: HeadlessConfig.OnGeometryChange must be func(*core.Cx)"
			if pv != want {
				t.Fatalf("OnGeometryChange=%T panic = %#v, want %q", bad, pv, want)
			}
		}
	})
}

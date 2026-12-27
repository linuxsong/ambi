package core_test

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
)

type sampleComponent struct {
	count *core.State[int]
}

func (s *sampleComponent) Build(cx *core.Cx) core.Element {
	_ = s.count.Get(cx)
	return core.Func(func(*core.Cx) core.Element { return nil })
}

func TestPublicAPIContracts(t *testing.T) {
	t.Parallel()
	var _ core.ReadContext = (*core.Cx)(nil)
	var _ core.EnvironmentContext = (*core.Cx)(nil)
	var _ core.FrameClock = (*core.Cx)(nil)
	var _ core.Scope = (*core.Cx)(nil)
	var _ core.Scope = (*core.InitContext)(nil)
	var _ core.ReadSource[int] = (*core.State[int])(nil)
	var _ core.ReadSource[int] = (*core.CustomState[int])(nil)
	var _ core.ReadSource[int] = (*core.Computed[int])(nil)
	var _ core.ListSource[string] = (*core.List[string])(nil)
	var _ core.Element = core.Mount(func(*core.InitContext) *sampleComponent {
		return &sampleComponent{count: core.NewState(0)}
	})

	// Ensure InitContext does NOT implement ReadContext or EnvironmentContext.
	var ic any = (*core.InitContext)(nil)
	if _, ok := ic.(core.ReadContext); ok {
		t.Fatalf("InitContext must not implement ReadContext")
	}
	if _, ok := ic.(core.EnvironmentContext); ok {
		t.Fatalf("InitContext must not implement EnvironmentContext")
	}

	// Ensure Computed callback argument does NOT implement EnvironmentContext or FrameClock.
	s := core.NewState(1)
	comp := core.NewComputed(func(rc core.ReadContext) int {
		if _, ok := rc.(core.EnvironmentContext); ok {
			t.Fatalf("Computed ReadContext must not implement EnvironmentContext")
		}
		if _, ok := rc.(core.FrameClock); ok {
			t.Fatalf("Computed ReadContext must not implement FrameClock")
		}
		return s.Get(rc) + 1
	})
	if got := comp.Peek(); got != 2 {
		t.Fatalf("comp.Peek() = %d, want 2", got)
	}

	// Lock D4481 exported signatures: IsVerifyReadOnly and ReadTracker.Replace.
	checkD4481 := func(
		isRO func(core.ReadContext) bool,
		replace func(*core.ReadTracker, core.ReadContext, func(core.ReadContext)),
	) {
		if isRO(nil) {
			t.Fatalf("IsVerifyReadOnly(nil) must be false")
		}
		if isRO((*core.Cx)(nil)) {
			t.Fatalf("IsVerifyReadOnly((*Cx)(nil)) must be false")
		}
		_ = replace
	}
	checkD4481(core.IsVerifyReadOnly, (*core.ReadTracker).Replace)
	// Ensure ReadTracker public API works cleanly.
	tr := core.NewReadTracker()
	tr.Track(nil, func(rc core.ReadContext) {
		_ = s.Get(rc)
	})
	v0 := tr.Version(nil)
	s.Set(2)
	if tr.Version(nil) <= v0 {
		t.Fatalf("ReadTracker version should advance")
	}
	v1 := tr.Version(nil)
	s.Set(3)
	tr.Replace(nil, nil)
	if tr.Version(nil) <= v1 {
		t.Fatalf("ReadTracker.Replace(nil, nil) must advance version when old dep changed")
	}
	v2 := tr.Version(nil)
	tr.Track(nil, func(rc core.ReadContext) {
		_ = s.Get(rc)
	})
	tr.Reset()
	if tr.Version(nil) != v2 {
		t.Fatalf("ReadTracker Reset must preserve monotonic version silently")
	}

	// Ensure public geometry and path APIs work.
	r := core.Rect{X: 0, Y: 0, Width: 20, Height: 10}.Inset(2)
	if r.Center() != (core.Point{X: 10, Y: 5}) {
		t.Fatalf("unexpected Rect center: %+v", r.Center())
	}
	if got := core.JoinPath("a/b", "c%d"); got != "a%2Fb/c%25d" {
		t.Fatalf("JoinPath = %q", got)
	}
	if got := core.EscapePathSegment("plain"); got != "plain" {
		t.Fatalf("EscapePathSegment = %q", got)
	}
	_ = core.NewRef()
	_ = core.NewGlobalKey()

	// Lock D4461 static input exported signatures.
	checkD4461 := func(
		add func(core.Point, core.Point) core.Point,
		sub func(core.Point, core.Point) core.Point,
		scale func(core.Point, float32) core.Point,
		contains func(core.Modifiers, core.Modifiers) bool,
		shift func(core.Modifiers) bool,
		ctrl func(core.Modifiers) bool,
		alt func(core.Modifiers) bool,
		cmd func(core.Modifiers) bool,
		btnMask func(core.PointerButton) (core.PointerButtons, bool),
		btnsHas func(core.PointerButtons, core.PointerButton) bool,
		onPtr func(core.PointerHandler, core.Element) core.Element,
		onCtx func(core.ContextMenuHandler, core.Element) core.Element,
		disabled func(*core.DivElement, bool) *core.DivElement,
		onClick func(*core.DivElement, func(*core.Cx)) *core.DivElement,
		onDbl func(*core.DivElement, func(*core.Cx)) *core.DivElement,
		divPtr func(*core.DivElement, core.PointerHandler) *core.DivElement,
		onDrag func(*core.DivElement, core.DragHandler) *core.DivElement,
		divCtx func(*core.DivElement, core.ContextMenuHandler) *core.DivElement,
		nodeBounds func(*core.Cx, core.NodeID) (core.Rect, bool),
		mods core.Modifiers,
		ptrID core.PointerID,
		phase core.PointerPhase,
		ptrType core.PointerType,
		btn core.PointerButton,
		btns core.PointerButtons,
		dragPhase core.DragPhase,
		ctxSrc core.ContextMenuSource,
	) {
		_, _, _, _, _, _, _, _, _ = add, sub, scale, contains, shift, ctrl, alt, cmd, btnMask
		_, _, _, _, _, _, _, _, _ = btnsHas, onPtr, onCtx, disabled, onClick, onDbl, divPtr, onDrag, divCtx
		_ = nodeBounds
		_, _, _, _, _, _, _, _ = mods, ptrID, phase, ptrType, btn, btns, dragPhase, ctxSrc
	}
	checkD4461(
		core.Point.Add,
		core.Point.Sub,
		core.Point.Scale,
		core.Modifiers.Contains,
		core.Modifiers.Shift,
		core.Modifiers.Control,
		core.Modifiers.Alt,
		core.Modifiers.Command,
		core.PointerButton.Mask,
		core.PointerButtons.Has,
		core.OnPointer,
		core.OnContextMenu,
		(*core.DivElement).Disabled,
		(*core.DivElement).OnClick,
		(*core.DivElement).OnDoubleClick,
		(*core.DivElement).OnPointer,
		(*core.DivElement).OnDrag,
		(*core.DivElement).OnContextMenu,
		(*core.Cx).NodeBounds,
		core.ModifierNone|core.ModifierShift|core.ModifierControl|core.ModifierAlt|core.ModifierCommand,
		core.MousePointerID,
		core.PointerMove|core.PointerDown|core.PointerUp|core.PointerEnter|core.PointerLeave|core.PointerCancel,
		core.PointerMouse|core.PointerTouch|core.PointerPen,
		core.PointerButtonNone|core.PointerButtonPrimary|core.PointerButtonSecondary|core.PointerButtonMiddle|core.PointerButtonBack|core.PointerButtonForward,
		core.PointerButtonsNone|core.PointerButtonsPrimary|core.PointerButtonsSecondary|core.PointerButtonsMiddle|core.PointerButtonsBack|core.PointerButtonsForward,
		core.DragStart|core.DragMove|core.DragEnd|core.DragCancel,
		core.ContextMenuPointer|core.ContextMenuKeyboard|core.ContextMenuSemantic,
	)

	// Lock D4462 pointer capture exported signatures.
	checkD4462 := func(
		valid func(core.CaptureHandle) bool,
		capture func(*core.Cx, core.NodeID, core.PointerID, func(*core.Cx)) core.CaptureHandle,
		release func(*core.Cx, core.CaptureHandle),
	) {
		var zero core.CaptureHandle
		if valid(zero) {
			t.Fatal("zero CaptureHandle must not be valid")
		}
		if capture == nil || release == nil {
			t.Fatal("capture/release signatures must be non-nil")
		}
	}
	checkD4462(
		core.CaptureHandle.Valid,
		(*core.Cx).CapturePointer,
		(*core.Cx).ReleasePointer,
	)

	// Lock M1.4a Timing, TimerHandle, and Cx.After exported signatures.
	checkM14a := func(
		dur func(core.Timing, time.Duration) core.Timing,
		del func(core.Timing, time.Duration) core.Timing,
		ease func(core.Timing, core.Easing) core.Timing,
		stop func(core.TimerHandle),
		after func(*core.Cx, time.Duration, func(*core.Cx)) core.TimerHandle,
	) {
		var zeroTiming core.Timing
		instant := dur(zeroTiming, 0)
		if instant == zeroTiming {
			t.Fatal("Timing{}.Duration(0) must be distinct from zero Timing{}")
		}
		if instant != dur(zeroTiming, -time.Second) {
			t.Fatal("negative Timing.Duration must normalize equal to Duration(0)")
		}
		if del(zeroTiming, -time.Millisecond) != zeroTiming {
			t.Fatal("negative Timing.Delay must normalize to zero")
		}
		if ease(zeroTiming, core.EaseOut) != zeroTiming {
			t.Fatal("Timing.Ease(EaseOut) must equal zero Timing{}")
		}
		custom := ease(del(dur(zeroTiming, 250*time.Millisecond), 10*time.Millisecond), core.Spring)
		if custom != (core.Timing{}).Duration(250*time.Millisecond).Delay(10*time.Millisecond).Ease(core.Spring) {
			t.Fatal("Timing chaining must be comparable and deterministic")
		}
		var zeroHandle core.TimerHandle
		stop(zeroHandle)
		if zeroHandle != (core.TimerHandle{}) {
			t.Fatal("zero TimerHandle comparability mismatch")
		}
		if after == nil {
			t.Fatal("Cx.After signature must be non-nil")
		}
	}
	checkM14a(
		core.Timing.Duration,
		core.Timing.Delay,
		core.Timing.Ease,
		core.TimerHandle.Stop,
		(*core.Cx).After,
	)

	// Lock M1.6a window-bound async and five-phase Resource[T] exported signatures.
	var _ core.ReadSource[core.ResourceSnapshot[int]] = (*core.Resource[int])(nil)
	m16a := struct {
		winRun           func(*core.Window, func(*core.Cx)) bool
		winPost          func(*core.Window, func(*core.Cx)) bool
		cxHandle         func(*core.Cx) *core.Handle
		hdlUpdate        func(*core.Handle, func(*core.Cx)) bool
		tcUpdate         func(core.TaskContext, func(*core.Cx)) bool
		tcLatest         func(core.TaskContext, func(*core.Cx)) bool
		cxTask           func(*core.Cx, string, func(core.TaskContext) func(*core.Cx))
		cxCancelTask     func(*core.Cx, string)
		cxTaskRunning    func(*core.Cx, string) bool
		phaseStr         func(core.ResourcePhase) string
		reportProg       func(core.ResourceContext, float32, string)
		withDispose      func(func(int)) core.ResourceOption[int]
		newRes           func(core.Scope, func(core.ReadContext) (int, bool), func(core.ResourceContext, int) (int, error), ...core.ResourceOption[int]) *core.Resource[int]
		resGet           func(*core.Resource[int], core.ReadContext) core.ResourceSnapshot[int]
		resPeek          func(*core.Resource[int]) core.ResourceSnapshot[int]
		resRefetch       func(*core.Resource[int])
		resCancel        func(*core.Resource[int])
		resMutate        func(*core.Resource[int], int)
		resMutateInPlace func(*core.Resource[int], func(*int))
	}{
		winRun:           (*core.Window).Run,
		winPost:          (*core.Window).Post,
		cxHandle:         (*core.Cx).Handle,
		hdlUpdate:        (*core.Handle).Update,
		tcUpdate:         core.TaskContext.Update,
		tcLatest:         core.TaskContext.UpdateLatest,
		cxTask:           (*core.Cx).Task,
		cxCancelTask:     (*core.Cx).CancelTask,
		cxTaskRunning:    (*core.Cx).TaskRunning,
		phaseStr:         core.ResourcePhase.String,
		reportProg:       core.ResourceContext.ReportProgress,
		withDispose:      core.WithDispose[int],
		newRes:           core.NewResource[int, int],
		resGet:           (*core.Resource[int]).Get,
		resPeek:          (*core.Resource[int]).Peek,
		resRefetch:       (*core.Resource[int]).Refetch,
		resCancel:        (*core.Resource[int]).Cancel,
		resMutate:        (*core.Resource[int]).Mutate,
		resMutateInPlace: (*core.Resource[int]).MutateInPlace,
	}
	if m16a.winRun == nil || m16a.winPost == nil || m16a.cxHandle == nil || m16a.hdlUpdate == nil ||
		m16a.tcUpdate == nil || m16a.tcLatest == nil || m16a.cxTask == nil || m16a.cxCancelTask == nil ||
		m16a.cxTaskRunning == nil || m16a.phaseStr == nil || m16a.reportProg == nil || m16a.withDispose == nil ||
		m16a.newRes == nil || m16a.resGet == nil || m16a.resPeek == nil || m16a.resRefetch == nil ||
		m16a.resCancel == nil || m16a.resMutate == nil || m16a.resMutateInPlace == nil {
		t.Fatal("M1.6a exported signatures must be non-nil")
	}
	for _, p := range []core.ResourcePhase{
		core.ResourceIdle,
		core.ResourceLoading,
		core.ResourceReloading,
		core.ResourceReady,
		core.ResourceError,
	} {
		if m16a.phaseStr(p) == "" {
			t.Fatalf("empty ResourcePhase.String() for %d", p)
		}
	}

	// Lock M3a exported signatures: SanitizeTheme, NormalizeTheme, StyleBuilder.DefaultBackground, Painter.TextColor.
	checkM3a := func(
		sanitize func(*core.Theme) *core.Theme,
		normalize func(*core.Theme) *core.Theme,
		defaultBg func(*core.StyleBuilder, core.Color) *core.StyleBuilder,
		painterTextColor func(*core.Painter) core.ResolvedColor,
	) {
		if sanitize(nil) == nil || normalize(nil) == nil {
			t.Fatal("SanitizeTheme/NormalizeTheme(nil) must return non-nil LightTheme copy")
		}
		if defaultBg(core.NewStyle(), core.ColorSurface).Build().IsZero() {
			t.Fatal("StyleBuilder.DefaultBackground must produce a non-zero Style")
		}
		if painterTextColor(nil) != (core.ResolvedColor{}) {
			t.Fatal("(*Painter)(nil).TextColor() must return zero ResolvedColor")
		}
	}
	checkM3a(
		core.SanitizeTheme,
		core.NormalizeTheme,
		(*core.StyleBuilder).DefaultBackground,
		(*core.Painter).TextColor,
	)
}

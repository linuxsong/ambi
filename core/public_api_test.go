package core_test

import (
	"context"
	"errors"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"image"
	"reflect"
	"runtime"
	"slices"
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

	// Lock M1.6c-1b FileHandle, DataPackage, error sentinels, clipboard, and
	// Resource[T] WithDispose(nil) exported signatures.
	if !errors.Is(core.ErrUnsupported, errors.ErrUnsupported) {
		t.Fatal("core.ErrUnsupported must match errors.ErrUnsupported")
	}
	sentinels := []error{
		core.ErrUnsupported,
		core.ErrUnavailable,
		core.ErrCanceled,
		core.ErrDataTooLarge,
		core.ErrPermissionDenied,
	}
	for i, sErr := range sentinels {
		if sErr == nil {
			t.Fatalf("sentinel[%d] must be non-nil", i)
		}
		for j := i + 1; j < len(sentinels); j++ {
			if errors.Is(sErr, sentinels[j]) {
				t.Fatalf("sentinel[%d] and sentinel[%d] must be distinct", i, j)
			}
		}
	}
	m16c1b := struct {
		localFile      func(string) core.FileHandle
		textPkg        func(string) core.DataPackage
		htmlPkg        func(string, string) core.DataPackage
		imagePkg       func(image.Image) core.DataPackage
		filesPkg       func(...core.FileHandle) core.DataPackage
		urlsPkg        func(...string) core.DataPackage
		pkgFormats     func(core.DataPackage) core.DataFormat
		pkgIsEmpty     func(core.DataPackage) bool
		pkgClose       func(core.DataPackage) error
		appWriteClip   func(*core.App, core.DataPackage) error
		appClearClip   func(*core.App) error
		appReadClip    func(*core.App, context.Context, core.DataFormat, func(core.DataPackage, error))
		appClipFormats func(*core.App) core.DataFormat
		appOwnsClip    func(*core.App) bool
		appOnClipChg   func(*core.App, func(core.DataFormat)) func()
		cxWriteClip    func(*core.Cx, core.DataPackage) error
		cxClearClip    func(*core.Cx) error
		cxReadClip     func(*core.Cx, context.Context, core.DataFormat, func(*core.Cx, core.DataPackage, error))
		cxClipFormats  func(*core.Cx) core.DataFormat
		cxOwnsClip     func(*core.Cx) bool
		disposeFile    func(func(core.FileHandle)) core.ResourceOption[core.FileHandle]
		disposeFiles   func(func([]core.FileHandle)) core.ResourceOption[[]core.FileHandle]
		disposePkg     func(func(core.DataPackage)) core.ResourceOption[core.DataPackage]
		formats        core.DataFormat
	}{
		localFile:      core.LocalFile,
		textPkg:        core.TextPackage,
		htmlPkg:        core.HTMLPackage,
		imagePkg:       core.ImagePackage,
		filesPkg:       core.FilesPackage,
		urlsPkg:        core.URLsPackage,
		pkgFormats:     core.DataPackage.Formats,
		pkgIsEmpty:     core.DataPackage.IsEmpty,
		pkgClose:       core.DataPackage.Close,
		appWriteClip:   (*core.App).WriteClipboard,
		appClearClip:   (*core.App).ClearClipboard,
		appReadClip:    (*core.App).ReadClipboard,
		appClipFormats: (*core.App).ClipboardFormats,
		appOwnsClip:    (*core.App).OwnsClipboard,
		appOnClipChg:   (*core.App).OnClipboardChange,
		cxWriteClip:    (*core.Cx).WriteClipboard,
		cxClearClip:    (*core.Cx).ClearClipboard,
		cxReadClip:     (*core.Cx).ReadClipboard,
		cxClipFormats:  (*core.Cx).ClipboardFormats,
		cxOwnsClip:     (*core.Cx).OwnsClipboard,
		disposeFile:    core.WithDispose[core.FileHandle],
		disposeFiles:   core.WithDispose[[]core.FileHandle],
		disposePkg:     core.WithDispose[core.DataPackage],
		formats:        core.DataFormatText | core.DataFormatImage | core.DataFormatHTML | core.DataFormatURLs | core.DataFormatFiles | core.DataFormatCustom,
	}
	if m16c1b.localFile == nil || m16c1b.textPkg == nil || m16c1b.htmlPkg == nil ||
		m16c1b.imagePkg == nil || m16c1b.filesPkg == nil || m16c1b.urlsPkg == nil ||
		m16c1b.pkgFormats == nil || m16c1b.pkgIsEmpty == nil || m16c1b.pkgClose == nil ||
		m16c1b.appWriteClip == nil || m16c1b.appClearClip == nil || m16c1b.appReadClip == nil ||
		m16c1b.appClipFormats == nil || m16c1b.appOwnsClip == nil || m16c1b.appOnClipChg == nil ||
		m16c1b.cxWriteClip == nil || m16c1b.cxClearClip == nil || m16c1b.cxReadClip == nil ||
		m16c1b.cxClipFormats == nil || m16c1b.cxOwnsClip == nil ||
		m16c1b.disposeFile == nil || m16c1b.disposeFiles == nil || m16c1b.disposePkg == nil ||
		m16c1b.formats == 0 {
		t.Fatal("M1.6c-1b exported signatures must be non-nil")
	}
	if m16c1b.pkgIsEmpty(m16c1b.textPkg("")) || m16c1b.pkgFormats(m16c1b.textPkg("")) != core.DataFormatText {
		t.Fatal("TextPackage(\"\") must report DataFormatText and IsEmpty() == false")
	}
	_ = m16c1b.disposeFile(nil)
	_ = m16c1b.disposeFiles(nil)
	_ = m16c1b.disposePkg(nil)

	// Lock D4661 #4 VirtualScroll exported signatures.
	var _ core.Element = (*core.VirtualScrollElement)(nil)
	var _ core.ReadContext = (*core.VirtualScrollContext)(nil)
	var _ core.EnvironmentContext = (*core.VirtualScrollContext)(nil)
	vsAPI := struct {
		ctor          func(core.VirtualScrollSpec) *core.VirtualScrollElement
		style         func(*core.VirtualScrollElement, ...core.Style) *core.VirtualScrollElement
		paint         func(*core.VirtualScrollElement, core.PaintBindings) *core.VirtualScrollElement
		ref           func(*core.VirtualScrollElement, *core.Ref) *core.VirtualScrollElement
		id            func(*core.VirtualScrollElement, string) *core.VirtualScrollElement
		scopeID       func(*core.VirtualScrollElement, string) *core.VirtualScrollElement
		key           func(*core.VirtualScrollElement, string) *core.VirtualScrollElement
		globalKey     func(*core.VirtualScrollElement, core.GlobalKey) *core.VirtualScrollElement
		private       func(*core.VirtualScrollElement) *core.VirtualScrollElement
		disabled      func(*core.VirtualScrollElement, bool) *core.VirtualScrollElement
		focusable     func(*core.VirtualScrollElement, bool) *core.VirtualScrollElement
		onWheel       func(*core.VirtualScrollElement, core.WheelHandler) *core.VirtualScrollElement
		vcCx          func(*core.VirtualScrollContext) *core.Cx
		vcViewport    func(*core.VirtualScrollContext) core.Size
		vcScale       func(*core.VirtualScrollContext) float32
		vcScrollOff   func(*core.VirtualScrollContext) core.Point
		vcItemExtent  func(*core.VirtualScrollContext, int) (float32, bool)
		scrollToIndex func(*core.ScrollController, *core.Cx, int, core.ScrollOptions)
	}{
		ctor:          core.VirtualScroll,
		style:         (*core.VirtualScrollElement).Style,
		paint:         (*core.VirtualScrollElement).Paint,
		ref:           (*core.VirtualScrollElement).Ref,
		id:            (*core.VirtualScrollElement).ID,
		scopeID:       (*core.VirtualScrollElement).ScopeID,
		key:           (*core.VirtualScrollElement).Key,
		globalKey:     (*core.VirtualScrollElement).GlobalKey,
		private:       (*core.VirtualScrollElement).Private,
		disabled:      (*core.VirtualScrollElement).Disabled,
		focusable:     (*core.VirtualScrollElement).Focusable,
		onWheel:       (*core.VirtualScrollElement).OnWheel,
		vcCx:          (*core.VirtualScrollContext).Cx,
		vcViewport:    (*core.VirtualScrollContext).Viewport,
		vcScale:       (*core.VirtualScrollContext).Scale,
		vcScrollOff:   (*core.VirtualScrollContext).ScrollOffset,
		vcItemExtent:  (*core.VirtualScrollContext).ItemExtent,
		scrollToIndex: (*core.ScrollController).ScrollToIndex,
	}
	if vsAPI.ctor == nil || vsAPI.style == nil || vsAPI.paint == nil || vsAPI.ref == nil ||
		vsAPI.id == nil || vsAPI.scopeID == nil || vsAPI.key == nil || vsAPI.globalKey == nil ||
		vsAPI.private == nil || vsAPI.disabled == nil || vsAPI.focusable == nil || vsAPI.onWheel == nil ||
		vsAPI.vcCx == nil || vsAPI.vcViewport == nil || vsAPI.vcScale == nil || vsAPI.vcScrollOff == nil ||
		vsAPI.vcItemExtent == nil || vsAPI.scrollToIndex == nil {
		t.Fatal("D4661 #4 VirtualScroll exported signatures must be non-nil")
	}
	if (*core.VirtualScrollElement)(nil).Style(core.NewStyle().Build()).Paint(core.PaintBindings{}).
		Ref(nil).ID("x").ScopeID("s").Key("k").GlobalKey(core.NewGlobalKey()).Private().
		Disabled(true).Focusable(true).OnWheel(nil) != nil {
		t.Fatal("nil *VirtualScrollElement fluent modifiers must stay nil")
	}

	// Lock M1.6b-2 PinnedRow, PinnedRowSpec, and all 23 *PinnedRowElement methods bidirectionally.
	var specRef core.Ref
	specVal := core.PinnedRowSpec{
		ScrollSource: &specRef,
		StartCount:   1,
		EndCount:     1,
		PinSurface:   core.ColorSurface,
		PinShadow:    true,
	}
	if reflect.TypeFor[core.PinnedRowSpec]().NumField() != 5 {
		t.Fatalf("PinnedRowSpec field count = %d, want 5", reflect.TypeFor[core.PinnedRowSpec]().NumField())
	}
	m16b2 := struct {
		ctor          func(core.PinnedRowSpec, ...core.Element) *core.PinnedRowElement
		style         func(*core.PinnedRowElement, ...core.Style) *core.PinnedRowElement
		paint         func(*core.PinnedRowElement, core.PaintBindings) *core.PinnedRowElement
		ref           func(*core.PinnedRowElement, *core.Ref) *core.PinnedRowElement
		id            func(*core.PinnedRowElement, string) *core.PinnedRowElement
		scopeID       func(*core.PinnedRowElement, string) *core.PinnedRowElement
		key           func(*core.PinnedRowElement, string) *core.PinnedRowElement
		globalKey     func(*core.PinnedRowElement, core.GlobalKey) *core.PinnedRowElement
		private       func(*core.PinnedRowElement) *core.PinnedRowElement
		disabled      func(*core.PinnedRowElement, bool) *core.PinnedRowElement
		child         func(*core.PinnedRowElement, core.Element) *core.PinnedRowElement
		children      func(*core.PinnedRowElement, ...core.Element) *core.PinnedRowElement
		focusable     func(*core.PinnedRowElement, bool) *core.PinnedRowElement
		onClick       func(*core.PinnedRowElement, func(*core.Cx)) *core.PinnedRowElement
		onDoubleClick func(*core.PinnedRowElement, func(*core.Cx)) *core.PinnedRowElement
		onPointer     func(*core.PinnedRowElement, core.PointerHandler) *core.PinnedRowElement
		onDrag        func(*core.PinnedRowElement, core.DragHandler) *core.PinnedRowElement
		onContextMenu func(*core.PinnedRowElement, core.ContextMenuHandler) *core.PinnedRowElement
		onKeyDown     func(*core.PinnedRowElement, core.KeyHandler) *core.PinnedRowElement
		onWheel       func(*core.PinnedRowElement, core.WheelHandler) *core.PinnedRowElement
		on            func(*core.PinnedRowElement, core.ActionHandler) *core.PinnedRowElement
		action        func(*core.PinnedRowElement, core.ActionCall) *core.PinnedRowElement
		onSizeChange  func(*core.PinnedRowElement, func(*core.Cx, core.Size)) *core.PinnedRowElement
		onVisChange   func(*core.PinnedRowElement, core.VisibilityOptions, func(*core.Cx, core.VisibilityInfo)) *core.PinnedRowElement
	}{
		ctor:          core.PinnedRow,
		style:         (*core.PinnedRowElement).Style,
		paint:         (*core.PinnedRowElement).Paint,
		ref:           (*core.PinnedRowElement).Ref,
		id:            (*core.PinnedRowElement).ID,
		scopeID:       (*core.PinnedRowElement).ScopeID,
		key:           (*core.PinnedRowElement).Key,
		globalKey:     (*core.PinnedRowElement).GlobalKey,
		private:       (*core.PinnedRowElement).Private,
		disabled:      (*core.PinnedRowElement).Disabled,
		child:         (*core.PinnedRowElement).Child,
		children:      (*core.PinnedRowElement).Children,
		focusable:     (*core.PinnedRowElement).Focusable,
		onClick:       (*core.PinnedRowElement).OnClick,
		onDoubleClick: (*core.PinnedRowElement).OnDoubleClick,
		onPointer:     (*core.PinnedRowElement).OnPointer,
		onDrag:        (*core.PinnedRowElement).OnDrag,
		onContextMenu: (*core.PinnedRowElement).OnContextMenu,
		onKeyDown:     (*core.PinnedRowElement).OnKeyDown,
		onWheel:       (*core.PinnedRowElement).OnWheel,
		on:            (*core.PinnedRowElement).On,
		action:        (*core.PinnedRowElement).Action,
		onSizeChange:  (*core.PinnedRowElement).OnSizeChange,
		onVisChange:   (*core.PinnedRowElement).OnVisibilityChange,
	}
	if m16b2.ctor(specVal) == nil {
		t.Fatal("core.PinnedRow must return non-nil *PinnedRowElement")
	}
	wantPinnedMethods := map[string]struct{}{
		"Style": {}, "Paint": {}, "Ref": {}, "ID": {}, "ScopeID": {},
		"Key": {}, "GlobalKey": {}, "Private": {}, "Disabled": {}, "Child": {}, "Children": {},
		"Focusable": {}, "OnClick": {}, "OnDoubleClick": {}, "OnPointer": {}, "OnDrag": {},
		"OnContextMenu": {}, "OnKeyDown": {}, "OnWheel": {}, "On": {}, "Action": {},
		"OnSizeChange": {}, "OnVisibilityChange": {},
	}
	rt := reflect.TypeFor[*core.PinnedRowElement]()
	if rt.NumMethod() != len(wantPinnedMethods) {
		t.Fatalf("*PinnedRowElement method count = %d, want %d", rt.NumMethod(), len(wantPinnedMethods))
	}
	for m := range rt.Methods() {
		if _, ok := wantPinnedMethods[m.Name]; !ok {
			t.Fatalf("unexpected exported method on *PinnedRowElement: %q", m.Name)
		}
	}
	var _ core.Element = m16b2.ctor(specVal)
	_ = m16b2.style
	_ = m16b2.paint
	_ = m16b2.ref
	_ = m16b2.onVisChange

	m14d2 := struct {
		hasBoundedW func(core.BoxConstraints) bool
		hasBoundedH func(core.BoxConstraints) bool
		hasTightW   func(core.BoxConstraints) bool
		hasTightH   func(core.BoxConstraints) bool
		isTight     func(core.BoxConstraints) bool
		constrain   func(core.BoxConstraints, core.Size) core.Size
		smallest    func(core.BoxConstraints) core.Size
		biggest     func(core.BoxConstraints) core.Size
		builder     func(func(*core.Cx, core.BoxConstraints) core.Element) *core.LayoutBuilderElement
		style       func(*core.LayoutBuilderElement, ...core.Style) *core.LayoutBuilderElement
		paint       func(*core.LayoutBuilderElement, core.PaintBindings) *core.LayoutBuilderElement
		ref         func(*core.LayoutBuilderElement, *core.Ref) *core.LayoutBuilderElement
		id          func(*core.LayoutBuilderElement, string) *core.LayoutBuilderElement
		scopeID     func(*core.LayoutBuilderElement, string) *core.LayoutBuilderElement
		key         func(*core.LayoutBuilderElement, string) *core.LayoutBuilderElement
		globalKey   func(*core.LayoutBuilderElement, core.GlobalKey) *core.LayoutBuilderElement
		private     func(*core.LayoutBuilderElement) *core.LayoutBuilderElement
		disabled    func(*core.LayoutBuilderElement, bool) *core.LayoutBuilderElement
	}{
		hasBoundedW: core.BoxConstraints.HasBoundedWidth,
		hasBoundedH: core.BoxConstraints.HasBoundedHeight,
		hasTightW:   core.BoxConstraints.HasTightWidth,
		hasTightH:   core.BoxConstraints.HasTightHeight,
		isTight:     core.BoxConstraints.IsTight,
		constrain:   core.BoxConstraints.Constrain,
		smallest:    core.BoxConstraints.Smallest,
		biggest:     core.BoxConstraints.Biggest,
		builder:     core.LayoutBuilder,
		style:       (*core.LayoutBuilderElement).Style,
		paint:       (*core.LayoutBuilderElement).Paint,
		ref:         (*core.LayoutBuilderElement).Ref,
		id:          (*core.LayoutBuilderElement).ID,
		scopeID:     (*core.LayoutBuilderElement).ScopeID,
		key:         (*core.LayoutBuilderElement).Key,
		globalKey:   (*core.LayoutBuilderElement).GlobalKey,
		private:     (*core.LayoutBuilderElement).Private,
		disabled:    (*core.LayoutBuilderElement).Disabled,
	}
	if m14d2.builder(nil) == nil {
		t.Fatal("core.LayoutBuilder(nil) must return non-nil *LayoutBuilderElement")
	}
	wantConstraintsFields := []string{"MinWidth", "MaxWidth", "MinHeight", "MaxHeight"}
	constraintsType := reflect.TypeFor[core.BoxConstraints]()
	if constraintsType.NumField() != len(wantConstraintsFields) {
		t.Fatalf("BoxConstraints field count = %d, want %d", constraintsType.NumField(), len(wantConstraintsFields))
	}
	for i, want := range wantConstraintsFields {
		if field := constraintsType.Field(i); field.Name != want || field.Type.Kind() != reflect.Float32 {
			t.Fatalf("BoxConstraints field %d = %s %s, want %s float32", i, field.Name, field.Type, want)
		}
	}
	wantConstraintsMethods := []string{
		"HasBoundedWidth", "HasBoundedHeight", "HasTightWidth", "HasTightHeight",
		"IsTight", "Constrain", "Smallest", "Biggest",
	}
	for _, lock := range []struct {
		typ  reflect.Type
		want []string
	}{
		{constraintsType, wantConstraintsMethods},
		{reflect.PointerTo(constraintsType), wantConstraintsMethods},
		{reflect.TypeFor[*core.LayoutBuilderElement](), []string{
			"Style", "Paint", "Ref", "ID", "ScopeID", "Key", "GlobalKey", "Private", "Disabled",
		}},
	} {
		if lock.typ.NumMethod() != len(lock.want) {
			t.Fatalf("%s method count = %d, want %d", lock.typ, lock.typ.NumMethod(), len(lock.want))
		}
		for method := range lock.typ.Methods() {
			if !slices.Contains(lock.want, method.Name) {
				t.Fatalf("unexpected exported method on %s: %q", lock.typ, method.Name)
			}
		}
	}
	var _ core.Element = m14d2.builder(nil)
	if m14d2.hasBoundedW == nil || m14d2.hasBoundedH == nil || m14d2.hasTightW == nil ||
		m14d2.hasTightH == nil || m14d2.isTight == nil || m14d2.constrain == nil ||
		m14d2.smallest == nil || m14d2.biggest == nil || m14d2.builder == nil ||
		m14d2.style == nil || m14d2.paint == nil || m14d2.ref == nil || m14d2.id == nil ||
		m14d2.scopeID == nil || m14d2.key == nil || m14d2.globalKey == nil ||
		m14d2.private == nil || m14d2.disabled == nil {
		t.Fatal("M1.4d2 exported signatures must be non-nil")
	}
}

func TestAnimatedPublicAPIContracts(t *testing.T) {
	t.Parallel()

	// Lock Source[T] conformance across all 5 allowed types.
	var _ core.Source[float32] = (*core.Animated[float32])(nil)
	var _ core.Source[core.Point] = (*core.Animated[core.Point])(nil)
	var _ core.Source[core.Size] = (*core.Animated[core.Size])(nil)
	var _ core.Source[core.Color] = (*core.Animated[core.Color])(nil)
	var _ core.Source[core.Rect] = (*core.Animated[core.Rect])(nil)

	// Ensure Animated[T] does NOT implement ReadSource[T].
	var a any = (*core.Animated[float32])(nil)
	if _, ok := a.(core.ReadSource[float32]); ok {
		t.Fatal("Animated[T] must not implement ReadSource[T]")
	}

	// Compile-time exact signature lock (ADR-032:112).
	sigs := struct {
		value     func(*core.Animated[float32], core.FrameClock) float32
		animating func(*core.Animated[float32], core.FrameClock) bool
		target    func(*core.Animated[float32]) float32
		animateTo func(*core.Animated[float32], *core.Cx, float32, core.Timing) *core.Animated[float32]
		keyframes func(*core.Animated[float32], *core.Cx, core.Timing, ...float32) *core.Animated[float32]
		loop      func(*core.Animated[float32], *core.Cx, core.Timing, ...float32) *core.Animated[float32]
		set       func(*core.Animated[float32], float32)
		onSettled func(*core.Animated[float32], func(*core.Cx))
	}{
		value:     (*core.Animated[float32]).Value,
		animating: (*core.Animated[float32]).Animating,
		target:    (*core.Animated[float32]).Target,
		animateTo: (*core.Animated[float32]).AnimateTo,
		keyframes: (*core.Animated[float32]).Keyframes,
		loop:      (*core.Animated[float32]).Loop,
		set:       (*core.Animated[float32]).Set,
		onSettled: (*core.Animated[float32]).OnSettled,
	}
	if sigs.value == nil || sigs.animating == nil || sigs.target == nil || sigs.animateTo == nil ||
		sigs.keyframes == nil || sigs.loop == nil || sigs.set == nil || sigs.onSettled == nil {
		t.Fatal("Animated[T] exported signatures must be non-nil")
	}

	// Lock exact exported method count (8 methods).
	rt := reflect.TypeFor[*core.Animated[float32]]()
	wantMethods := map[string]bool{
		"Value":     true,
		"Animating": true,
		"Target":    true,
		"AnimateTo": true,
		"Keyframes": true,
		"Loop":      true,
		"Set":       true,
		"OnSettled": true,
	}
	if rt.NumMethod() != len(wantMethods) {
		t.Fatalf("Animated[T] exported method count = %d, want %d", rt.NumMethod(), len(wantMethods))
	}
	for m := range rt.Methods() {
		if !wantMethods[m.Name] {
			t.Fatalf("unexpected exported method on Animated[T]: %s", m.Name)
		}
	}

	// go/types negative compilation lock requires host go/importer (os/exec pipe), unavailable on js/wasm.
	if runtime.GOOS == "js" {
		return
	}
	typeCheck := func(src string) error {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "check.go", src, 0)
		if err != nil {
			return err
		}
		conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
		_, err = conf.Check("p", fset, []*ast.File{f}, nil)
		return err
	}
	const validSrc = `package p
import "github.com/linuxsong/ambi/core"
var (
	_ core.Animated[float32]
	_ core.Animated[core.Point]
	_ core.Animated[core.Size]
	_ core.Animated[core.Color]
	_ core.Animated[core.Rect]
)
`
	if err := typeCheck(validSrc); err != nil {
		t.Fatalf("valid Animated instantiations failed type-check: %v", err)
	}
	for _, bad := range []string{"bool", "string"} {
		src := "package p\nimport \"github.com/linuxsong/ambi/core\"\nvar _ core.Animated[" + bad + "]\n"
		if err := typeCheck(src); err == nil {
			t.Fatalf("Animated[%s] unexpectedly passed type-check", bad)
		}
	}
}

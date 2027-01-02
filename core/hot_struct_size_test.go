package core

import (
	"reflect"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
)

func typeContainsPointer(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.UnsafePointer, reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Slice, reflect.String:
		return true
	case reflect.Array:
		return typeContainsPointer(t.Elem())
	case reflect.Struct:
		for f := range t.Fields() {
			if typeContainsPointer(f.Type) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func TestColorSizesAndPointerFree(t *testing.T) {
	if got := unsafe.Sizeof(Color{}); got != 20 {
		t.Fatalf("sizeof(Color) = %d, want 20", got)
	}
	if got := unsafe.Sizeof(ResolvedColor{}); got != 16 {
		t.Fatalf("sizeof(ResolvedColor) = %d, want 16", got)
	}
	if typeContainsPointer(reflect.TypeFor[Color]()) {
		t.Fatal("Color must be pointer-free")
	}
	if typeContainsPointer(reflect.TypeFor[ResolvedColor]()) {
		t.Fatal("ResolvedColor must be pointer-free")
	}
}

func typePtrData(t reflect.Type) uintptr {
	ptrSize := unsafe.Sizeof(uintptr(0))
	var scan func(typ reflect.Type, base uintptr) uintptr
	scan = func(typ reflect.Type, base uintptr) uintptr {
		switch typ.Kind() {
		case reflect.Pointer, reflect.UnsafePointer, reflect.Chan, reflect.Func, reflect.Map, reflect.Slice, reflect.String:
			return base + ptrSize
		case reflect.Interface:
			return base + 2*ptrSize
		case reflect.Array:
			if typ.Len() == 0 || !typeContainsPointer(typ.Elem()) {
				return 0
			}
			elemSize := typ.Elem().Size()
			return scan(typ.Elem(), base+uintptr(typ.Len()-1)*elemSize)
		case reflect.Struct:
			var maxEnd uintptr
			for f := range typ.Fields() {
				if end := scan(f.Type, base+f.Offset); end > maxEnd {
					maxEnd = end
				}
			}
			return maxEnd
		default:
			return 0
		}
	}
	return scan(t, 0)
}

func TestRenderNodeSizeAndPtrData(t *testing.T) {
	t.Parallel()
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	size := unsafe.Sizeof(RenderNode{})
	if size != 168 {
		t.Fatalf("sizeof(RenderNode) = %d, want 168 (ADR-127 cap 256)", size)
	}
	ptrData := typePtrData(reflect.TypeFor[RenderNode]())
	if ptrData != 32 {
		t.Fatalf("ptrdata(RenderNode) = %d, want 32 (ADR-127 cap 48)", ptrData)
	}
}

func TestOverlayCorePre2BSizeLocks(t *testing.T) {
	t.Parallel()
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	cases := []struct {
		name    string
		typ     reflect.Type
		size    uintptr
		ptrData uintptr
	}{
		{name: "OverlaySpec", typ: reflect.TypeFor[OverlaySpec](), size: 120, ptrData: 96},
		{name: "overlaySnapshot", typ: reflect.TypeFor[overlaySnapshot](), size: 128, ptrData: 104},
		{name: "overlayCold", typ: reflect.TypeFor[overlayCold](), size: 528, ptrData: 432},
		{name: "overlayPriorityKey", typ: reflect.TypeFor[overlayPriorityKey](), size: 24, ptrData: 0},
		{name: "overlayFocusEntry", typ: reflect.TypeFor[overlayFocusEntry](), size: 48, ptrData: 32},
		{name: "pendingReadOnlyLink", typ: reflect.TypeFor[pendingReadOnlyLink](), size: 48, ptrData: 0},
	}
	for _, tc := range cases {
		if got := tc.typ.Size(); got != tc.size {
			t.Errorf("sizeof(%s) = %d, want %d", tc.name, got, tc.size)
		}
		if got := typePtrData(tc.typ); got != tc.ptrData {
			t.Errorf("ptrdata(%s) = %d, want %d", tc.name, got, tc.ptrData)
		}
	}
}

func TestSemNodeSizeAndPtrData(t *testing.T) {
	t.Parallel()
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	if got := unsafe.Sizeof(semNode{}); got != 200 {
		t.Fatalf("sizeof(semNode) = %d, want 200", got)
	}
	if got := typePtrData(reflect.TypeFor[semNode]()); got != 184 {
		t.Fatalf("ptrdata(semNode) = %d, want 184", got)
	}
	if got := unsafe.Sizeof(SemNode{}); got != 8 {
		t.Fatalf("sizeof(SemNode) = %d, want 8", got)
	}
	if got := typePtrData(reflect.TypeFor[SemNode]()); got != 8 {
		t.Fatalf("ptrdata(SemNode) = %d, want 8", got)
	}
}

func TestTextSpanSizeAndPtrData(t *testing.T) {
	t.Parallel()
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	if got := unsafe.Sizeof(TextSpan{}); got != 56 {
		t.Fatalf("sizeof(TextSpan) = %d, want 56", got)
	}
	if got := typePtrData(reflect.TypeFor[TextSpan]()); got != 24 {
		t.Fatalf("ptrdata(TextSpan) = %d, want 24", got)
	}
	if got := unsafe.Sizeof(TextElement{}); got != 144 {
		t.Fatalf("sizeof(TextElement) = %d, want 144", got)
	}
	if got := typePtrData(reflect.TypeFor[TextElement]()); got != 120 {
		t.Fatalf("ptrdata(TextElement) = %d, want 120", got)
	}

	// Plain Text must stay on the zero-overhead path with nil richTextCold and no link children.
	tree := newTreeStore(NewApp())
	pipe := newFramePipeline(tree, nil)
	pipe.runSyncFrame(Text("hi"), 200, 80, 1)
	root := tree.rootNode()
	if root == nil || root.cold == nil || root.cold.text == nil {
		t.Fatalf("expected reconciled text node, got %+v", root)
	}
	if root.cold.text.rich != nil {
		t.Fatal("plain Text must keep textCold.rich == nil")
	}
	if len(root.children) != 0 {
		t.Fatalf("plain Text children len = %d, want 0", len(root.children))
	}
}

func TestStaticSemanticStyleDivStaysColdNil(t *testing.T) {
	t.Parallel()
	semanticStyle := NewStyle().Background(ColorSurface).TextColor(ColorTextMuted).BorderColor(ColorBorder).Build()
	buildRoot := func() Element {
		return Column(
			Div().Style(semanticStyle),
			Div().Style(semanticStyle),
			Div().Style(semanticStyle),
		)
	}
	tree := newTreeStore(NewApp())
	pipe := newFramePipeline(tree, nil)
	pipe.runSyncFrame(buildRoot(), 400, 300, 1)

	root := tree.rootNode()
	if root == nil || len(root.children) != 3 {
		t.Fatalf("expected root with 3 children, got %+v", root)
	}
	ids := make([]NodeID, 3)
	for i, ch := range root.children {
		if ch.cold != nil {
			t.Fatalf("child[%d] cold must remain nil after 4-phase frame for static single-style semantic Div", i)
		}
		if ch.declaredStyle != semanticStyle {
			t.Fatalf("child[%d] declaredStyle mismatch", i)
		}
		ids[i] = ch.id
	}

	tree.runRoot(buildRoot(), true)
	pipe.runSyncFrame(buildRoot(), 400, 300, 1)
	root = tree.rootNode()
	for i, ch := range root.children {
		if ch.cold != nil {
			t.Fatalf("child[%d] cold became non-nil after reconcile + 4-phase frame", i)
		}
		if ch.id != ids[i] {
			t.Fatalf("child[%d] NodeID changed: got %d want %d", i, ch.id, ids[i])
		}
	}
}

func TestStyleHotStructSizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	if got := unsafe.Sizeof(Style{}); got != 8 {
		t.Fatalf("sizeof(Style) = %d, want 8", got)
	}
	if got := unsafe.Sizeof(StyleBuilder{}); got != 24 {
		t.Fatalf("sizeof(StyleBuilder) = %d, want 24", got)
	}
	if got := unsafe.Sizeof(styleChain{}); got != 24 {
		t.Fatalf("sizeof(styleChain) = %d, want 24", got)
	}
	if got := unsafe.Sizeof(PartStyle{}); got != 32 {
		t.Fatalf("sizeof(PartStyle) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(resolvedStyle{}); got != 312 {
		t.Fatalf("sizeof(resolvedStyle) = %d, want 312", got)
	}
	if got := typePtrData(reflect.TypeFor[resolvedStyle]()); got != 312 {
		t.Fatalf("ptrdata(resolvedStyle) = %d, want 312", got)
	}
	if got := unsafe.Sizeof(paintRareStyle{}); got != 56 {
		t.Fatalf("sizeof(paintRareStyle) = %d, want 56", got)
	}
	if got := unsafe.Sizeof(Easing{}); got != 8 {
		t.Fatalf("sizeof(Easing) = %d, want 8", got)
	}
	if got := typePtrData(reflect.TypeFor[Easing]()); got != 8 {
		t.Fatalf("ptrdata(Easing) = %d, want 8", got)
	}
	assertComparable[Easing]()
	if got := unsafe.Sizeof(Timing{}); got != 24 {
		t.Fatalf("sizeof(Timing) = %d, want 24", got)
	}
	if got := typePtrData(reflect.TypeFor[Timing]()); got != 8 {
		t.Fatalf("ptrdata(Timing) = %d, want 8", got)
	}
	assertComparable[Timing]()
	if got := unsafe.Sizeof(TimerHandle{}); got != 16 {
		t.Fatalf("sizeof(TimerHandle) = %d, want 16", got)
	}
	if got := typePtrData(reflect.TypeFor[TimerHandle]()); got != 8 {
		t.Fatalf("ptrdata(TimerHandle) = %d, want 8", got)
	}
	assertComparable[TimerHandle]()
}

func assertComparable[T comparable]() {
	var a, b T
	_ = a == b
}

func TestInputEventAndDivElementSizes(t *testing.T) {
	t.Parallel()
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	if got := unsafe.Sizeof(DivElement{}); got != 144 {
		t.Fatalf("sizeof(DivElement) = %d, want 144", got)
	}
	if got := typePtrData(reflect.TypeFor[DivElement]()); got != 144 {
		t.Fatalf("ptrdata(DivElement) = %d, want 144", got)
	}
	if got := unsafe.Sizeof(PinnedRowSpec{}); got != 48 {
		t.Fatalf("sizeof(PinnedRowSpec) = %d, want 48", got)
	}
	if got := typePtrData(reflect.TypeFor[PinnedRowSpec]()); got != 8 {
		t.Fatalf("ptrdata(PinnedRowSpec) = %d, want 8", got)
	}
	assertComparable[PinnedRowSpec]()
	if got := unsafe.Sizeof(PinnedRowElement{}); got != 184 {
		t.Fatalf("sizeof(PinnedRowElement) = %d, want 184 (<= 192 cap)", got)
	}
	if got := unsafe.Sizeof(CanvasElement{}); got > 144 {
		t.Fatalf("sizeof(CanvasElement) = %d, want <= 144", got)
	}
	if got := unsafe.Sizeof(OverflowRowElement{}); got > 160 {
		t.Fatalf("sizeof(OverflowRowElement) = %d, want <= 160", got)
	}
	if got := unsafe.Sizeof(overflowSlotMeta{}); got != 16 {
		t.Fatalf("sizeof(overflowSlotMeta) = %d, want 16", got)
	}
	if got := unsafe.Sizeof(PointerEvent{}); got != 88 {
		t.Fatalf("sizeof(PointerEvent) = %d, want 88", got)
	}
	if got := unsafe.Sizeof(DragEvent{}); got != 80 {
		t.Fatalf("sizeof(DragEvent) = %d, want 80", got)
	}
	if got := unsafe.Sizeof(ContextMenuEvent{}); got != 48 {
		t.Fatalf("sizeof(ContextMenuEvent) = %d, want 48", got)
	}
	if got := unsafe.Sizeof(KeyEvent{}); got > 48 {
		t.Fatalf("sizeof(KeyEvent) = %d, want <= 48", got)
	}
	if got := unsafe.Sizeof(Keystroke{}); got > 24 {
		t.Fatalf("sizeof(Keystroke) = %d, want <= 24", got)
	}
	if got := unsafe.Sizeof(CaptureHandle{}); got != 32 {
		t.Fatalf("sizeof(CaptureHandle) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(secondaryPress{}); got != 56 {
		t.Fatalf("sizeof(secondaryPress) = %d, want 56", got)
	}
	if got := unsafe.Sizeof(overlayFocusEntry{}); got != 48 {
		t.Fatalf("sizeof(overlayFocusEntry) = %d, want 48", got)
	}
	// FocusDelegate adds exactly one *Ref slot to each cold interaction struct.
	if got := unsafe.Sizeof(divInteract{}); got != 168 {
		t.Fatalf("sizeof(divInteract) = %d, want 168", got)
	}
	if got := unsafe.Sizeof(interactCold{}); got != 272 {
		t.Fatalf("sizeof(interactCold) = %d, want 272", got)
	}
	if got := unsafe.Sizeof(ScrollInfo{}); got != 40 {
		t.Fatalf("sizeof(ScrollInfo) = %d, want 40", got)
	}
	if got := typePtrData(reflect.TypeFor[ScrollInfo]()); got != 0 {
		t.Fatalf("ptrdata(ScrollInfo) = %d, want 0", got)
	}
	if got := unsafe.Sizeof(WheelEvent{}); got != 48 {
		t.Fatalf("sizeof(WheelEvent) = %d, want 48", got)
	}
	if got := typePtrData(reflect.TypeFor[WheelEvent]()); got != 0 {
		t.Fatalf("ptrdata(WheelEvent) = %d, want 0", got)
	}
	if got := unsafe.Sizeof(EdgeMargins{}); got != 16 {
		t.Fatalf("sizeof(EdgeMargins) = %d, want 16", got)
	}
	if got := typePtrData(reflect.TypeFor[EdgeMargins]()); got != 0 {
		t.Fatalf("ptrdata(EdgeMargins) = %d, want 0", got)
	}
	assertComparable[EdgeMargins]()
	if got := unsafe.Sizeof(VisibilityOptions{}); got != 20 {
		t.Fatalf("sizeof(VisibilityOptions) = %d, want 20", got)
	}
	if got := typePtrData(reflect.TypeFor[VisibilityOptions]()); got != 0 {
		t.Fatalf("ptrdata(VisibilityOptions) = %d, want 0", got)
	}
	assertComparable[VisibilityOptions]()
	if got := unsafe.Sizeof(VisibilityInfo{}); got != 8 {
		t.Fatalf("sizeof(VisibilityInfo) = %d, want 8", got)
	}
	if got := typePtrData(reflect.TypeFor[VisibilityInfo]()); got != 0 {
		t.Fatalf("ptrdata(VisibilityInfo) = %d, want 0", got)
	}
	assertComparable[VisibilityInfo]()
	if d := Div().OnSizeChange(nil).OnVisibilityChange(VisibilityOptions{Threshold: -1}, nil); d.interact != nil {
		t.Fatalf("nil observer registrations must keep DivElement.interact == nil")
	}
	if d := Div().OnExternalDrop(DataFormatFiles, nil).OnExternalDragOver(nil).ExternalDraggable(nil, nil); d.interact != nil {
		t.Fatalf("nil external DnD registrations must keep DivElement.interact == nil")
	}
	if d := Div().
		OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }).
		OnExternalDragOver(func(*Cx, ExternalDropEvent) DropOperation { return DropCopy }).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) { return DataPackage{}, DropCopy }, nil).
		OnExternalDrop(0, nil).
		OnExternalDragOver(nil).
		ExternalDraggable(nil, nil); d.interact != nil {
		t.Fatalf("clearing external DnD registrations must prune DivElement.interact to nil")
	}
	if typeContainsPointer(reflect.TypeFor[PointerEvent]()) {
		t.Fatal("PointerEvent must be pointer-free")
	}
	if typeContainsPointer(reflect.TypeFor[DragEvent]()) {
		t.Fatal("DragEvent must be pointer-free")
	}
	if typeContainsPointer(reflect.TypeFor[ContextMenuEvent]()) {
		t.Fatal("ContextMenuEvent must be pointer-free")
	}
	if got := typePtrData(reflect.TypeFor[CaptureHandle]()); got != 0 {
		t.Fatalf("ptrdata(CaptureHandle) = %d, want 0", got)
	}
	if got := unsafe.Sizeof(SemNode{}); got != 8 {
		t.Fatalf("sizeof(SemNode) = %d, want 8", got)
	}
	if got := typePtrData(reflect.TypeFor[SemNode]()); got != 8 {
		t.Fatalf("ptrdata(SemNode) = %d, want 8", got)
	}
	assertComparable[SemNode]()
	if got := unsafe.Sizeof(Semantics{}); got != 8 {
		t.Fatalf("sizeof(Semantics) = %d, want 8", got)
	}
	if got := typePtrData(reflect.TypeFor[Semantics]()); got != 8 {
		t.Fatalf("ptrdata(Semantics) = %d, want 8", got)
	}
	assertComparable[Semantics]()
	if got := unsafe.Sizeof(SemanticsBuilder{}); got != 16 {
		t.Fatalf("sizeof(SemanticsBuilder) = %d, want 16", got)
	}
	if got := unsafe.Sizeof(semanticsSpec{}); got != 368 {
		t.Fatalf("sizeof(semanticsSpec) = %d, want 368 (+0 B after D4664 #S7)", got)
	}
	if got := typePtrData(reflect.TypeFor[semanticsSpec]()); got != 368 {
		t.Fatalf("ptrdata(semanticsSpec) = %d, want 368 (+0 B)", got)
	}
	if got := unsafe.Sizeof(ImageData{}); got != 24 {
		t.Fatalf("sizeof(ImageData) = %d, want 24", got)
	}
	if got := typePtrData(reflect.TypeFor[ImageData]()); got != 8 {
		t.Fatalf("ptrdata(ImageData) = %d, want 8", got)
	}
	if got := unsafe.Sizeof(ImageBuffer{}); got != 32 {
		t.Fatalf("sizeof(ImageBuffer) = %d, want 32", got)
	}
	if got := typePtrData(reflect.TypeFor[ImageBuffer]()); got != 16 {
		t.Fatalf("ptrdata(ImageBuffer) = %d, want 16", got)
	}
	if got := unsafe.Sizeof(RovingOptions{}); got != 16 {
		t.Fatalf("sizeof(RovingOptions) = %d, want 16", got)
	}
	if got := unsafe.Sizeof(OverlaySpec{}); got != 120 {
		t.Fatalf("sizeof(OverlaySpec) = %d, want 120", got)
	}
	if got := typePtrData(reflect.TypeFor[OverlaySpec]()); got != 96 {
		t.Fatalf("ptrdata(OverlaySpec) = %d, want 96 (+0 B)", got)
	}
	// Cx packs its 128 B pointer prefix (including liveness) ahead of the
	// pointer-free scalar tail (nodeID + layoutDir = 9 B, aligning to 144 B),
	// preserving ptrdata(Cx) == 128 B (+0 B).
	if got := unsafe.Sizeof(Cx{}); got != 144 {
		t.Fatalf("sizeof(Cx) = %d, want 144", got)
	}
	if got := typePtrData(reflect.TypeFor[Cx]()); got != 128 {
		t.Fatalf("ptrdata(Cx) = %d, want 128 (+0 B)", got)
	}
	appType := reflect.TypeFor[App]()
	sysEnvField, ok := appType.FieldByName("sysEnv")
	if !ok {
		t.Fatal("App.sysEnv field not found")
	}
	phaseField, ok := appType.FieldByName("exclusivePhase")
	if !ok {
		t.Fatal("App.exclusivePhase field not found")
	}
	wantAppPtrData := sysEnvField.Offset + sysEnvField.Type.Size()
	if got := typePtrData(appType); got != wantAppPtrData {
		t.Fatalf("ptrdata(App) = %d, want %d (sysEnv end; scalar fields must remain in tail)", got, wantAppPtrData)
	}
	if phaseField.Offset < wantAppPtrData {
		t.Fatalf("App.exclusivePhase offset %d < ptrdata %d; must remain in pointer-free tail", phaseField.Offset, wantAppPtrData)
	}
	if got := unsafe.Sizeof(timerQueue{}); got != 224 {
		t.Fatalf("sizeof(timerQueue) = %d, want 224 (+0 B)", got)
	}
	if !frameMetricsEnabled {
		for _, tc := range []struct {
			name string
			size uintptr
		}{
			{"appProfile", unsafe.Sizeof(appProfile{})},
			{"metricsState", unsafe.Sizeof(metricsState{})},
			{"renderMetricsSubmit", unsafe.Sizeof(renderMetricsSubmit{})},
			{"renderMetricsReceipt", unsafe.Sizeof(renderMetricsReceipt{})},
			{"pendingInputMetric", unsafe.Sizeof(pendingInputMetric{})},
			{"savedActiveFrame", unsafe.Sizeof(savedActiveFrame{})},
			{"savedInputState", unsafe.Sizeof(savedInputState{})},
			{"preflushSuspendToken", unsafe.Sizeof(preflushSuspendToken{})},
			{"wallInFlightState", unsafe.Sizeof(wallInFlightState{})},
		} {
			if tc.size != 0 {
				t.Fatalf("sizeof(%s) = %d in default build, want 0", tc.name, tc.size)
			}
		}
	}
	tree := newTreeStore(NewApp())
	pipe := newFramePipeline(tree, nil)
	pipe.runSyncFrame(Div().Disabled(true), 200, 100, 1)
	if root := tree.rootNode(); root == nil || root.cold != nil {
		t.Fatalf("static Div().Disabled(true) must keep cold == nil, got %+v", root)
	}
	pipe.runSyncFrame(
		Column(
			IgnorePointer(Div()),
			RovingActive(Div()),
			Div().InteractionScope(true).InheritInteractionState(true).BlockActivation(true).ExcludeFocus(true),
		),
		200, 100, 1,
	)
	for i, ch := range tree.rootNode().children {
		if ch.cold != nil {
			t.Fatalf("static wrapper/flag child[%d] must keep cold == nil, got %+v", i, ch.cold)
		}
	}
}

func TestVirtualScrollStructSizes(t *testing.T) {
	t.Parallel()
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	if got := unsafe.Sizeof(dirtyFlags(0)); got != 2 {
		t.Fatalf("sizeof(dirtyFlags) = %d, want 2", got)
	}
	if got := unsafe.Sizeof(overlayDirtyFlags(0)); got != 2 {
		t.Fatalf("sizeof(overlayDirtyFlags) = %d, want 2", got)
	}
	// Lock scrollCold and virtualScrollCold sizes (+0 B invariant).
	if got := unsafe.Sizeof(scrollCold{}); got != 512 {
		t.Fatalf("sizeof(scrollCold) = %d, want 512 (+0 B)", got)
	}
	if got := unsafe.Sizeof(virtualScrollCold{}); got != 400 {
		t.Fatalf("sizeof(virtualScrollCold) = %d, want 400 (+0 B)", got)
	}
	if got := typePtrData(reflect.TypeFor[virtualScrollCold]()); got != 264 {
		t.Fatalf("ptrdata(virtualScrollCold) = %d, want 264 (+0 B)", got)
	}
	if got := unsafe.Sizeof(VirtualScrollElement{}); got > 240 {
		t.Fatalf("sizeof(VirtualScrollElement) = %d, want <= 240", got)
	}
}

func TestControlledTextSizeAndAllocs(t *testing.T) {
	assertComparable[ControlledText]()
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if size, ptr := unsafe.Sizeof(ControlledText{}), typePtrData(reflect.TypeFor[ControlledText]()); size != 32 || ptr != 16 {
			t.Fatalf("ControlledText size/ptrdata = %d/%d, want 32/16", size, ptr)
		}
	}
	s := NewTextFieldState("same")
	w := &Window{}
	ec := &editableCold{state: s}
	for _, mode := range []ControlledTextMode{ControlledTextNone, ControlledTextStrict, ControlledTextExternal} {
		ec.spec.Controlled = ControlledText{Mode: mode, Text: s.text}
		ec.controlledTracked = mode != ControlledTextNone
		if ec.controlledTracked {
			ec.controlledState = s
		}
		ec.lastControlled = ec.spec.Controlled
		if got := testing.AllocsPerRun(100, func() {
			ec.refreshControlledProjection(nil, nil)
			ec.withStrictEditMutation(w, 1, s, func() bool { return false })
			if ec.frameDocView().text != "same" {
				panic("unexpected projection")
			}
		}); got != 0 {
			t.Fatalf("mode %d allocated %v times on the unchanged path", mode, got)
		}
	}
}

func TestEditableTextHotStructSizes(t *testing.T) {
	t.Parallel()
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	if got := unsafe.Sizeof(EditableTextSpec{}); got != 160 {
		t.Fatalf("sizeof(EditableTextSpec) = %d, want 160", got)
	}
	if got := unsafe.Sizeof(editableLayoutKey{}); got != 48 {
		t.Fatalf("sizeof(editableLayoutKey) = %d, want 48", got)
	}
	if got := unsafe.Sizeof(editableClickLayoutIdentity{}); got != 88 {
		t.Fatalf("sizeof(editableClickLayoutIdentity) = %d, want 88", got)
	}
}

func TestGeometryStructSizes(t *testing.T) {
	t.Parallel()
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	cases := []struct {
		name    string
		typ     reflect.Type
		size    uintptr
		ptrData uintptr
	}{
		{name: "windowGeometryState", typ: reflect.TypeFor[windowGeometryState](), size: 56, ptrData: 24},
		{name: "windowMeta", typ: reflect.TypeFor[windowMeta](), size: 128, ptrData: 96},
		{name: "WindowGeometryDTO", typ: reflect.TypeFor[corebridge.WindowGeometryDTO](), size: 32, ptrData: 8},
		{name: "WindowOptions", typ: reflect.TypeFor[WindowOptions](), size: 112, ptrData: 112},
	}
	for _, tc := range cases {
		if got := tc.typ.Size(); got != tc.size {
			t.Errorf("sizeof(%s) = %d, want %d", tc.name, got, tc.size)
		}
		if got := typePtrData(tc.typ); got != tc.ptrData {
			t.Errorf("ptrdata(%s) = %d, want %d", tc.name, got, tc.ptrData)
		}
	}
	t.Logf("sizeof(Window) = %d, ptrdata(Window) = %d",
		unsafe.Sizeof(Window{}), typePtrData(reflect.TypeFor[Window]()))
}

func TestGeometrySteadyFrameAllocs(t *testing.T) {
	if unsafe.Sizeof(threadGuard{}) != 0 {
		t.Skip("steady-state 0-alloc guard runs under !ambi_dev && !race builds")
	}
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                400,
		Height:               300,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
		Root:                 Div().Style(NewStyle().Width(100).Height(80).Build()),
	})
	defer hc.Close()
	w := hc.win
	w.SetSizeLimits(Size{Width: 200, Height: 150}, Size{Width: 800, Height: 600})
	hc.SettleSync()

	allocs := testing.AllocsPerRun(100, func() {
		if w.State() != WindowStateNormal {
			panic("unexpected state")
		}
		dto := w.geometryDTO()
		if dto.NormalWidth != 400 || dto.NormalHeight != 300 {
			panic("unexpected dto")
		}
		next := stepHeadlessState(w.meta.geometry.tuple, headlessReqUnmaximize)
		if w.commitWindowStateTuple(next) {
			panic("unexpected tuple change")
		}
		hc.Frame()
	})
	if allocs != 0 {
		t.Fatalf("steady geometry read + unchanged frame allocated %v times/run, want 0", allocs)
	}
}

// T30: Lock +0 B invariant across existing hot structs and lock baseline sizes for textCold and resolvedSpanVisual.
func TestWavyUnderlineHotStructSizes(t *testing.T) {
	t.Parallel()
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	type sizeLock struct {
		name     string
		typ      reflect.Type
		size     uintptr
		checkPtr bool
		ptrData  uintptr
	}
	locks := []sizeLock{
		{name: "UnderlineStyle", typ: reflect.TypeFor[UnderlineStyle](), size: 1, checkPtr: true, ptrData: 0},
		{name: "textSpanFlags", typ: reflect.TypeFor[textSpanFlags](), size: 1, checkPtr: true, ptrData: 0},
		{name: "textCold", typ: reflect.TypeFor[textCold](), size: 128, checkPtr: true, ptrData: 128},
		{name: "resolvedSpanVisual", typ: reflect.TypeFor[resolvedSpanVisual](), size: 52, checkPtr: true, ptrData: 0},
		{name: "RenderNode", typ: reflect.TypeFor[RenderNode](), size: 168, checkPtr: true, ptrData: 32},
		{name: "resolvedStyle", typ: reflect.TypeFor[resolvedStyle](), size: 312, checkPtr: true, ptrData: 312},
		{name: "Style", typ: reflect.TypeFor[Style](), size: 8},
		{name: "StyleBuilder", typ: reflect.TypeFor[StyleBuilder](), size: 24},
		{name: "styleChain", typ: reflect.TypeFor[styleChain](), size: 24},
		{name: "PartStyle", typ: reflect.TypeFor[PartStyle](), size: 32},
		{name: "paintRareStyle", typ: reflect.TypeFor[paintRareStyle](), size: 56},
		{name: "TextSpan", typ: reflect.TypeFor[TextSpan](), size: 56, checkPtr: true, ptrData: 24},
		{name: "TextElement", typ: reflect.TypeFor[TextElement](), size: 144, checkPtr: true, ptrData: 120},
		{name: "EditableTextSpec", typ: reflect.TypeFor[EditableTextSpec](), size: 160},
		{name: "editableLayoutKey", typ: reflect.TypeFor[editableLayoutKey](), size: 48},
		{name: "scrollCold", typ: reflect.TypeFor[scrollCold](), size: 512},
		{name: "scene.Scene", typ: reflect.TypeFor[scene.Scene](), size: 576},
		{name: "scene.Mark", typ: reflect.TypeFor[scene.Mark](), size: 192},
		{name: "scene.Cmd", typ: reflect.TypeFor[scene.Cmd](), size: 24},
		{name: "scene.Pos", typ: reflect.TypeFor[scene.Pos](), size: 80},
		{name: "scene.Layer", typ: reflect.TypeFor[scene.Layer](), size: 44},
		{name: "scene.Image", typ: reflect.TypeFor[scene.Image](), size: 104},
		{name: "scene.GradMask", typ: reflect.TypeFor[scene.GradMask](), size: 72},
		{name: "scene.GlyphKey", typ: reflect.TypeFor[scene.GlyphKey](), size: 16},
		{name: "paint.Path", typ: reflect.TypeFor[paint.Path](), size: 48},
	}
	for _, tc := range locks {
		if got := tc.typ.Size(); got != tc.size {
			t.Errorf("sizeof(%s) = %d, want %d (+0 B)", tc.name, got, tc.size)
		}
		if tc.checkPtr {
			if got := typePtrData(tc.typ); got != tc.ptrData {
				t.Errorf("ptrdata(%s) = %d, want %d", tc.name, got, tc.ptrData)
			}
		}
	}
}

func TestEffectNodeSize(t *testing.T) {
	t.Parallel()
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	if got := unsafe.Sizeof(effectNode{}); got != 80 {
		t.Fatalf("sizeof(effectNode) = %d, want 80 (+0 B)", got)
	}
	if got := typePtrData(reflect.TypeFor[effectNode]()); got != 56 {
		t.Fatalf("ptrdata(effectNode) = %d, want 56 (+0 B)", got)
	}
}

func TestReactivePrimitivesZeroBloatSizes(t *testing.T) {
	t.Parallel()
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	locks := []struct {
		name    string
		typ     reflect.Type
		size    uintptr
		ptrData uintptr
	}{
		{"virtualScrollCold", reflect.TypeFor[virtualScrollCold](), 400, 264},
		{"selectorCore", reflect.TypeFor[selectorCore](), 216, 216},
		{"Selector[int]", reflect.TypeFor[Selector[int]](), 312, 296},
		{"Animated[float32]", reflect.TypeFor[Animated[float32]](), 376, 368},
		{"Animated[Color]", reflect.TypeFor[Animated[Color]](), 408, 400},
		{"ReadTracker", reflect.TypeFor[ReadTracker](), 168, 168},
		{"computedCore", reflect.TypeFor[computedCore](), 192, 192},
		{"nodeSubscriber", reflect.TypeFor[nodeSubscriber](), 112, 112},
		{"componentSlot", reflect.TypeFor[componentSlot](), 112, 88},
	}
	for _, tc := range locks {
		if got := tc.typ.Size(); got != tc.size {
			t.Errorf("sizeof(%s) = %d, want %d (+0 B)", tc.name, got, tc.size)
		}
		if got := typePtrData(tc.typ); got != tc.ptrData {
			t.Errorf("ptrdata(%s) = %d, want %d (+0 B)", tc.name, got, tc.ptrData)
		}
	}
}

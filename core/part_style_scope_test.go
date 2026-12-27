package core

import (
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

type componentStyleSlotSpec struct {
	name string
	set  func(o *ComponentStylesOptions, s Style)
	get  func(o ComponentStylesOptions) Style
}

func all58ComponentStyleSlots() []componentStyleSlotSpec {
	partSlots := func(prefix string, field func(o *ComponentStylesOptions) *PartStyle) []componentStyleSlotSpec {
		return []componentStyleSlotSpec{
			{
				name: prefix + ".Base",
				set:  func(o *ComponentStylesOptions, s Style) { field(o).Base = s },
				get:  func(o ComponentStylesOptions) Style { return field(&o).Base },
			},
			{
				name: prefix + ".Checked",
				set:  func(o *ComponentStylesOptions, s Style) { field(o).Checked = s },
				get:  func(o ComponentStylesOptions) Style { return field(&o).Checked },
			},
			{
				name: prefix + ".Selected",
				set:  func(o *ComponentStylesOptions, s Style) { field(o).Selected = s },
				get:  func(o ComponentStylesOptions) Style { return field(&o).Selected },
			},
			{
				name: prefix + ".Highlighted",
				set:  func(o *ComponentStylesOptions, s Style) { field(o).Highlighted = s },
				get:  func(o ComponentStylesOptions) Style { return field(&o).Highlighted },
			},
		}
	}

	var slots []componentStyleSlotSpec
	addStyle := func(name string, field func(o *ComponentStylesOptions) *Style) {
		slots = append(slots, componentStyleSlotSpec{
			name: name,
			set:  func(o *ComponentStylesOptions, s Style) { *field(o) = s },
			get:  func(o ComponentStylesOptions) Style { return *field(&o) },
		})
	}
	addPart := func(name string, field func(o *ComponentStylesOptions) *PartStyle) {
		slots = append(slots, partSlots(name, field)...)
	}

	addStyle("Tooltip", func(o *ComponentStylesOptions) *Style { return &o.Tooltip })
	addStyle("Toast", func(o *ComponentStylesOptions) *Style { return &o.Toast })
	addPart("ToastAction", func(o *ComponentStylesOptions) *PartStyle { return &o.ToastAction })
	addPart("ToastClose", func(o *ComponentStylesOptions) *PartStyle { return &o.ToastClose })
	addStyle("DialogScrim", func(o *ComponentStylesOptions) *Style { return &o.DialogScrim })
	addStyle("DialogCard", func(o *ComponentStylesOptions) *Style { return &o.DialogCard })
	addStyle("SheetCard", func(o *ComponentStylesOptions) *Style { return &o.SheetCard })
	addStyle("PopoverCard", func(o *ComponentStylesOptions) *Style { return &o.PopoverCard })
	addStyle("MenuPopup", func(o *ComponentStylesOptions) *Style { return &o.MenuPopup })
	addPart("MenuItem", func(o *ComponentStylesOptions) *PartStyle { return &o.MenuItem })
	addPart("MenuItemDestructive", func(o *ComponentStylesOptions) *PartStyle { return &o.MenuItemDestructive })
	addStyle("SelectPopup", func(o *ComponentStylesOptions) *Style { return &o.SelectPopup })
	addPart("SelectOption", func(o *ComponentStylesOptions) *PartStyle { return &o.SelectOption })
	addStyle("ComboboxPopup", func(o *ComponentStylesOptions) *Style { return &o.ComboboxPopup })
	addPart("ComboboxItem", func(o *ComponentStylesOptions) *PartStyle { return &o.ComboboxItem })
	addStyle("CompletionPopup", func(o *ComponentStylesOptions) *Style { return &o.CompletionPopup })
	addPart("CompletionItem", func(o *ComponentStylesOptions) *PartStyle { return &o.CompletionItem })
	addPart("Tab", func(o *ComponentStylesOptions) *PartStyle { return &o.Tab })
	addPart("TabClose", func(o *ComponentStylesOptions) *PartStyle { return &o.TabClose })
	addPart("Segment", func(o *ComponentStylesOptions) *PartStyle { return &o.Segment })
	addPart("CheckboxBox", func(o *ComponentStylesOptions) *PartStyle { return &o.CheckboxBox })
	addPart("RadioCircle", func(o *ComponentStylesOptions) *PartStyle { return &o.RadioCircle })
	return slots
}

type scopeProbeComp struct {
	builds *int
	onRead func(cx *Cx)
}

func (c scopeProbeComp) Build(cx *Cx) Element {
	if !IsVerifyReadOnly(cx) {
		*c.builds++
	}
	if c.onRead != nil {
		if !IsVerifyReadOnly(cx) {
			c.onRead(cx)
		} else {
			_ = cx.ControlSize()
			_ = cx.ComponentStyles()
		}
	}
	return Div()
}

func TestComponentStyles58SlotsMergeReplaceAndZeroNormalization(t *testing.T) {
	slots := all58ComponentStyleSlots()
	if len(slots) != 58 {
		t.Fatalf("expected 58 leaf Style slots, got %d", len(slots))
	}

	// Verify reflection leaf count matches ComponentStylesOptions exactly.
	var leafCount int
	optType := reflect.TypeFor[ComponentStylesOptions]()
	for f := range optType.Fields() {
		switch f.Type {
		case reflect.TypeFor[Style]():
			leafCount++
		case reflect.TypeFor[PartStyle]():
			leafCount += 4
		default:
			t.Fatalf("unexpected field %s of type %v in ComponentStylesOptions", f.Name, f.Type)
		}
	}
	if leafCount != 58 {
		t.Fatalf("ComponentStylesOptions reflection leaf count = %d, want 58", leafCount)
	}

	if cs := NewComponentStyles(ComponentStylesOptions{}); cs != nil {
		t.Fatalf("NewComponentStyles(zero) = %v, want nil", cs)
	}
	if !componentStylesEqual(nil, &ComponentStyles{}) {
		t.Fatal("componentStylesEqual must normalize non-nil all-zero handle to nil")
	}

	for i, slot := range slots {
		appStyle := NewStyle().Padding(float32(i + 1)).Build()
		outerStyle := NewStyle().Padding(float32(i + 101)).Build()
		innerStyle := NewStyle().Padding(float32(i + 201)).Build()
		innerClone := NewStyle().Padding(float32(i + 201)).Build()

		var appOpts, outerOpts, outerOnlyOpts, innerOpts, innerCloneOpts ComponentStylesOptions
		slot.set(&appOpts, appStyle)
		slot.set(&outerOpts, outerStyle)
		slot.set(&outerOnlyOpts, outerStyle)
		slot.set(&innerOpts, innerStyle)
		slot.set(&innerCloneOpts, innerClone)

		// Also set a companion slot on outer so inner merge retains untouched slots.
		otherSlot := slots[(i+1)%len(slots)]
		keepStyle := NewStyle().Margin(float32(i + 5)).Build()
		otherSlot.set(&outerOpts, keepStyle)

		appCS := NewComponentStyles(appOpts)
		outerCS := NewComponentStyles(outerOpts)
		outerOnlyCS := NewComponentStyles(outerOnlyOpts)
		innerCS := NewComponentStyles(innerOpts)
		innerCloneCS := NewComponentStyles(innerCloneOpts)
		if appCS == nil || outerCS == nil || outerOnlyCS == nil || innerCS == nil {
			t.Fatalf("slot %s: expected non-nil ComponentStyles", slot.name)
		}
		if !componentStylesEqual(innerCS, innerCloneCS) {
			t.Fatalf("slot %s: equal value handles compared unequal", slot.name)
		}
		if componentStylesEqual(outerOnlyCS, innerCS) {
			t.Fatalf("slot %s: single-slot distinct handles compared equal", slot.name)
		}
		if componentStylesEqual(outerCS, innerCS) {
			t.Fatalf("slot %s: distinct handles compared equal", slot.name)
		}

		app := NewApp()
		app.SetComponentStyles(appCS)
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)

		var gotMerged, gotReplaced, gotCleared *ComponentStyles
		root := WithComponentStyles(outerCS, Column(
			WithComponentStyles(innerCS, Func(func(cx *Cx) Element {
				gotMerged = cx.ComponentStyles()
				return Div()
			})),
			WithComponentStylesReplace(innerCS, Func(func(cx *Cx) Element {
				gotReplaced = cx.ComponentStyles()
				return Div()
			})),
			WithComponentStylesReplace(nil, Func(func(cx *Cx) Element {
				gotCleared = cx.ComponentStyles()
				return Div()
			})),
		))
		pipe.runSyncFrame(root, 200, 100, 1)

		if gotMerged == nil {
			t.Fatalf("slot %s: merged styles is nil", slot.name)
		}
		if !styleSpecEqual(slot.get(gotMerged.Options()).spec, innerStyle.spec) {
			t.Fatalf("slot %s: inner override lost in merge", slot.name)
		}
		if !styleSpecEqual(otherSlot.get(gotMerged.Options()).spec, keepStyle.spec) {
			t.Fatalf("slot %s: outer untouched slot %s lost in merge", slot.name, otherSlot.name)
		}
		if gotReplaced != innerCS {
			t.Fatalf("slot %s: single replace layer must return exact handle without allocation", slot.name)
		}
		if !otherSlot.get(gotReplaced.Options()).IsZero() {
			t.Fatalf("slot %s: replace leaked outer slot %s", slot.name, otherSlot.name)
		}
		if gotCleared != nil {
			t.Fatalf("slot %s: WithComponentStylesReplace(nil) = %v, want nil", slot.name, gotCleared)
		}
	}
}

func TestComponentStylesReplaceToggleInlineOracleAndStackSlowPath(t *testing.T) {
	sApp := NewComponentStyles(ComponentStylesOptions{Tooltip: NewStyle().Padding(2).Build()})
	s1 := NewComponentStyles(ComponentStylesOptions{Toast: NewStyle().Padding(4).Build()})

	t.Run("in-place toggle between WithComponentStyles and WithComponentStylesReplace notifies", func(t *testing.T) {
		app := NewApp()
		app.SetComponentStyles(sApp)
		useReplace := NewState(false)
		builds := 0
		var observed *ComponentStyles

		root := Func(func(cx *Cx) Element {
			child := Mount(func(*InitContext) scopeProbeComp {
				return scopeProbeComp{
					builds: &builds,
					onRead: func(cx *Cx) { observed = cx.ComponentStyles() },
				}
			})
			if useReplace.Get(cx) {
				return WithComponentStylesReplace(s1, child)
			}
			return WithComponentStyles(s1, child)
		})

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:                  app,
			Root:                 root,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Frame()
		if builds != 1 || observed == nil || observed.Options().Tooltip.IsZero() || observed.Options().Toast.IsZero() {
			t.Fatalf("frame 1 builds=%d observed=%+v", builds, observed)
		}

		useReplace.Set(true)
		hc.Frame()
		if builds != 2 || observed != s1 || !observed.Options().Tooltip.IsZero() {
			t.Fatalf("frame 2 replace toggle failed: builds=%d observed=%+v", builds, observed)
		}

		useReplace.Set(false)
		hc.Frame()
		if builds != 3 || observed == nil || observed.Options().Tooltip.IsZero() || observed.Options().Toast.IsZero() {
			t.Fatalf("frame 3 restore failed: builds=%d observed=%+v", builds, observed)
		}
	})

	t.Run("inline NewComponentStyles inside Build passes incremental oracle and suppresses noise", func(t *testing.T) {
		app := NewApp()
		tick := NewState(0)
		pad := NewState(float32(6))
		childBuilds := 0
		var gotPad float32

		root := Func(func(cx *Cx) Element {
			_ = tick.Get(cx)
			inlineCS := NewComponentStyles(ComponentStylesOptions{
				Tooltip: NewStyle().Padding(pad.Get(cx)).Build(),
			})
			return WithComponentStyles(inlineCS, Mount(func(*InitContext) scopeProbeComp {
				return scopeProbeComp{
					builds: &childBuilds,
					onRead: func(cx *Cx) {
						cs := cx.ComponentStyles()
						if cs != nil && cs.Options().Tooltip.spec != nil {
							gotPad = cs.Options().Tooltip.spec.core.padding[0]
						}
					},
				}
			}))
		})

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:                  app,
			Root:                 root,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Frame()
		if childBuilds != 1 || gotPad != 6 {
			t.Fatalf("frame 1 childBuilds=%d gotPad=%v", childBuilds, gotPad)
		}

		// Re-run parent with semantically identical freshly allocated ComponentStyles: child must not rebuild.
		tick.Set(1)
		hc.Frame()
		if childBuilds != 1 {
			t.Fatalf("semantically equal inline NewComponentStyles caused spurious rebuild: childBuilds=%d", childBuilds)
		}

		// Mutate leaf style value: child must rebuild and oracle must pass.
		pad.Set(12)
		hc.Frame()
		if childBuilds != 2 || gotPad != 12 {
			t.Fatalf("frame 3 childBuilds=%d gotPad=%v, want 2 and 12", childBuilds, gotPad)
		}
	})

	t.Run("stack buffer cap=8 and heap fallback at 9 and 10 layers", func(t *testing.T) {
		slots := all58ComponentStyleSlots()
		makeLayer := func(slotIdx int, pad float32) *ComponentStyles {
			var opts ComponentStylesOptions
			slots[slotIdx].set(&opts, NewStyle().Padding(pad).Build())
			return NewComponentStyles(opts)
		}

		for _, depth := range []int{0, 1, 2, 8, 9, 10} {
			app := NewApp()
			layers := make([]*ComponentStyles, depth)
			for i := range depth {
				layers[i] = makeLayer(i, float32(i+1))
			}

			var observed *ComponentStyles
			el := Func(func(cx *Cx) Element {
				observed = cx.ComponentStyles()
				return Div()
			})
			// Wrap from innermost (depth-1) out to outermost (0).
			for i := depth - 1; i >= 0; i-- {
				el = WithComponentStyles(layers[i], el)
			}

			tree := newTreeStore(app)
			pipe := newFramePipeline(tree, nil)
			pipe.runSyncFrame(el, 200, 100, 1)

			switch depth {
			case 0:
				if observed != nil {
					t.Fatalf("depth=0: got %v, want nil", observed)
				}
			case 1:
				if observed != layers[0] {
					t.Fatalf("depth=1: expected exact pointer reuse")
				}
			default:
				if observed == nil {
					t.Fatalf("depth=%d: got nil", depth)
				}
				opts := observed.Options()
				for i := range depth {
					got := slots[i].get(opts)
					if got.IsZero() || got.spec.core.padding[0] != float32(i+1) {
						t.Fatalf("depth=%d slot %d (%s): got %+v, want pad=%d", depth, i, slots[i].name, got, i+1)
					}
				}
			}
		}

		// Directly verify inline stack buffer stays heap==nil at cap=8 and spills to heap at 9.
		var layerBuf componentStylesLayerBuf
		for i := range componentStylesStackCap {
			layerBuf.push(makeLayer(i, float32(i+1)))
		}
		if layerBuf.heap != nil || len(layerBuf.slice()) != componentStylesStackCap {
			t.Fatalf("cap=%d must stay inline without heap spill: heap=%v len=%d",
				componentStylesStackCap, layerBuf.heap != nil, len(layerBuf.slice()))
		}
		layerBuf.push(makeLayer(componentStylesStackCap, float32(componentStylesStackCap+1)))
		if layerBuf.heap == nil || len(layerBuf.slice()) != componentStylesStackCap+1 {
			t.Fatalf("cap+1=%d must spill to heap: heap=%v len=%d",
				componentStylesStackCap+1, layerBuf.heap != nil, len(layerBuf.slice()))
		}

		// Verify 0-layer and 1-layer (*Cx).ComponentStyles() perform 0 heap allocations on an untracked Cx.
		zeroApp := NewApp()
		cx0 := &Cx{app: zeroApp}
		if allocs0 := testing.AllocsPerRun(50, func() {
			if cs := cx0.ComponentStyles(); cs != nil {
				t.Fatalf("expected nil for 0 layers, got %v", cs)
			}
		}); allocs0 != 0 {
			t.Fatalf("0-layer Cx.ComponentStyles() allocated %.1f allocs/op, want 0", allocs0)
		}
		oneCS := makeLayer(0, 5)
		cx1 := &Cx{
			app: zeroApp,
			env: &envScope{
				keyID: componentStylesEnvKey.id,
				val:   componentStylesScopeVal{styles: oneCS, replace: false},
			},
		}
		if allocs1 := testing.AllocsPerRun(50, func() {
			if cs := cx1.ComponentStyles(); cs != oneCS {
				t.Fatalf("expected exact handle for 1 layer, got %v", cs)
			}
		}); allocs1 != 0 {
			t.Fatalf("1-layer Cx.ComponentStyles() allocated %.1f allocs/op, want 0", allocs1)
		}

		// Also verify overlapping slot precedence across 9 layers (innermost wins over outermost + App).
		app := NewApp()
		app.SetComponentStyles(NewComponentStyles(ComponentStylesOptions{Tooltip: NewStyle().Padding(1).Build()}))
		el := Func(func(cx *Cx) Element {
			got := cx.ComponentStyles()
			if got == nil || got.Options().Tooltip.spec.core.padding[0] != 9 {
				t.Fatalf("expected innermost layer 9 to win, got %+v", got)
			}
			return Div()
		})
		for i := 9; i >= 2; i-- {
			el = WithComponentStyles(NewComponentStyles(ComponentStylesOptions{Tooltip: NewStyle().Padding(float32(i)).Build()}), el)
		}
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		pipe.runSyncFrame(el, 200, 100, 1)
	})
}

func TestPartSkipHoverActive4CombinationMatrix(t *testing.T) {
	scopeBase := NewStyle().Padding(2).
		HoverFunc(func(s *StyleBuilder) { s.Background(RGB(0x110000)) }).
		ActiveFunc(func(s *StyleBuilder) { s.Opacity(0.8) }).
		FocusFunc(func(s *StyleBuilder) { s.BorderWidth(1) }).
		DisabledFunc(func(s *StyleBuilder) { s.Opacity(0.4) }).
		DraggingFunc(func(s *StyleBuilder) { s.Cursor(CursorGrabbing) }).
		DragOverFunc(func(s *StyleBuilder) { s.BorderColor(ColorAccent) }).
		Build()
	instBase := NewStyle().
		HoverFunc(func(s *StyleBuilder) { s.TextColor(RGB(0x220000)) }).
		ActiveFunc(func(s *StyleBuilder) { s.BorderWidth(2) }).
		Build()
	scopeChecked := NewStyle().
		HoverFunc(func(s *StyleBuilder) { s.PaddingTop(5) }).
		ActiveFunc(func(s *StyleBuilder) { s.PaddingBottom(5) }).
		Build()
	instChecked := NewStyle().
		HoverFunc(func(s *StyleBuilder) { s.PaddingLeft(5) }).
		ActiveFunc(func(s *StyleBuilder) { s.PaddingRight(5) }).
		Build()
	scopeSel := NewStyle().
		HoverFunc(func(s *StyleBuilder) { s.Background(RGB(0x330000)) }).
		ActiveFunc(func(s *StyleBuilder) { s.ScaleEffect(0.95) }).
		Build()
	instSel := NewStyle().
		HoverFunc(func(s *StyleBuilder) { s.BorderColor(ColorFocus) }).
		ActiveFunc(func(s *StyleBuilder) { s.Opacity(0.7) }).
		Build()
	scopeHL := NewStyle().
		HoverFunc(func(s *StyleBuilder) { s.MarginTop(3) }).
		ActiveFunc(func(s *StyleBuilder) { s.MarginBottom(3) }).
		Build()
	instHL := NewStyle().
		HoverFunc(func(s *StyleBuilder) { s.MarginLeft(3) }).
		ActiveFunc(func(s *StyleBuilder) { s.MarginRight(3) }).
		Build()

	scope := PartStyle{Base: scopeBase, Checked: scopeChecked, Selected: scopeSel, Highlighted: scopeHL}
	inst := PartStyle{Base: instBase, Checked: instChecked, Selected: instSel, Highlighted: instHL}

	cases := []struct {
		name          string
		flags         PartStyleFlags
		wantHover     bool
		wantBaseHover bool
		wantActive    bool
	}{
		{
			name:          "PartSelected only keeps base and selected hover and active",
			flags:         PartSelected,
			wantHover:     true,
			wantBaseHover: true,
			wantActive:    true,
		},
		{
			name:          "PartSelected|PartNoSelectedBaseHover skips base hover but keeps selected hover and active",
			flags:         PartSelected | PartNoSelectedBaseHover,
			wantHover:     true,
			wantBaseHover: false,
			wantActive:    true,
		},
		{
			name:          "PartSkipHoverActive skips hover and active across all 8 scope/inst layers",
			flags:         PartChecked | PartSelected | PartHighlighted | PartSkipHoverActive,
			wantHover:     false,
			wantBaseHover: false,
			wantActive:    false,
		},
		{
			name:          "PartSelected|PartNoSelectedBaseHover|PartSkipHoverActive full-layer skip wins",
			flags:         PartSelected | PartNoSelectedBaseHover | PartSkipHoverActive,
			wantHover:     false,
			wantBaseHover: false,
			wantActive:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := PreparePartStyle(scope, inst, tc.flags)
			if res.IsZero() || res.spec.states == nil {
				t.Fatalf("expected non-zero style with states")
			}
			st := res.spec.states
			if (st.hover != nil) != tc.wantHover {
				t.Fatalf("hover != nil is %v, want %v", st.hover != nil, tc.wantHover)
			}
			if tc.wantHover {
				hasBaseHover := st.hover.set[0]&sTextColor != 0
				if hasBaseHover != tc.wantBaseHover {
					t.Fatalf("base hover present=%v, want %v", hasBaseHover, tc.wantBaseHover)
				}
				if st.hover.resolveBg(nil) != RGB(0x330000).Resolve(nil) {
					t.Fatalf("selected hover bg mismatch: %+v", st.hover.resolveBg(nil))
				}
			}
			if (st.active != nil) != tc.wantActive {
				t.Fatalf("active != nil is %v, want %v", st.active != nil, tc.wantActive)
			}
			// Focus, Disabled, Dragging, DragOver are never suppressed by PartSkipHoverActive.
			if st.focus == nil || st.disabled == nil || st.dragging == nil || st.dragOver == nil {
				t.Fatalf("non-hover/active states must remain intact: focus=%v disabled=%v dragging=%v dragOver=%v",
					st.focus != nil, st.disabled != nil, st.dragging != nil, st.dragOver != nil)
			}
		})
	}

	// Hover/Active-only PartStyle returns zero Style{} under PartSkipHoverActive.
	onlyHoverActive := PartStyle{
		Base:     NewStyle().HoverFunc(func(s *StyleBuilder) { s.Opacity(0.5) }).Build(),
		Selected: NewStyle().ActiveFunc(func(s *StyleBuilder) { s.Opacity(0.6) }).Build(),
	}
	if got := PreparePartStyle(onlyHoverActive, onlyHoverActive, PartSelected|PartSkipHoverActive); !got.IsZero() {
		t.Fatalf("expected zero Style when all states skipped, got %+v", got)
	}
}

func TestControlSizeAndComponentStylesNoopPassThroughAndSingleSlotGuard(t *testing.T) {
	leaf := Div()
	if got := WithControlSize(ControlSizeInherit, leaf); got != leaf {
		t.Fatal("WithControlSize(Inherit, single) must return child unchanged")
	}
	if got := WithControlSize(ControlSize(99), leaf); got != leaf {
		t.Fatal("WithControlSize(out-of-range, single) must return child unchanged")
	}
	if got := WithComponentStyles(nil, leaf); got != leaf {
		t.Fatal("WithComponentStyles(nil, single) must return child unchanged")
	}
	if got := WithComponentStyles(&ComponentStyles{}, leaf); got != leaf {
		t.Fatal("WithComponentStyles(all-zero, single) must return child unchanged")
	}
	if got := WithControlSize(ControlSizeCompact, nil); got != emptySlotSingleton {
		t.Fatal("WithControlSize on nil child must return emptySlotSingleton")
	}
	if got := WithControlSize(ControlSizeInherit, When(false, leaf)); got != emptySlotSingleton {
		t.Fatal("WithControlSize(Inherit, empty When) must return emptySlotSingleton")
	}
	if got := WithControlSize(ControlSizeInherit, IfElse(false, leaf, nil)); got != emptySlotSingleton {
		t.Fatal("WithControlSize(Inherit, empty IfElse) must return emptySlotSingleton")
	}
	if got := WithControlSize(ControlSizeInherit, WithID("empty", When(false, leaf))); got != emptySlotSingleton {
		t.Fatal("WithControlSize(Inherit, WithID empty When) must return emptySlotSingleton")
	}
	// Non-empty wrapper shell around an empty slot exercises unwrapNoopSingleSlot !hasContent branch.
	if got := WithControlSize(ControlSizeInherit, WithID("empty", &singleSlotGuard{child: nil})); got != emptySlotSingleton {
		t.Fatal("WithControlSize(Inherit, non-empty empty-slot wrapper) must return emptySlotSingleton")
	}
	if got := WithComponentStyles(nil, When(false, leaf)); got != emptySlotSingleton {
		t.Fatal("WithComponentStyles(nil, empty When) must return emptySlotSingleton")
	}
	nonEmptyCS := NewComponentStyles(ComponentStylesOptions{Tooltip: NewStyle().Padding(1).Build()})
	if got := WithComponentStyles(nonEmptyCS, When(false, leaf)); got != emptySlotSingleton {
		t.Fatal("WithComponentStyles(nonEmpty, empty When) must return emptySlotSingleton")
	}
	if got := WithComponentStylesReplace(nil, When(false, leaf)); got != emptySlotSingleton {
		t.Fatal("WithComponentStylesReplace(nil, empty When) must return emptySlotSingleton")
	}

	// Zero-allocation verification for pass-through wrappers.
	allocsCS := testing.AllocsPerRun(50, func() {
		_ = WithControlSize(ControlSizeInherit, leaf)
		_ = WithControlSize(ControlSize(99), leaf)
		_ = WithComponentStyles(nil, leaf)
	})
	if allocsCS != 0 {
		t.Fatalf("pass-through wrappers allocated %.1f allocs/op, want 0", allocsCS)
	}

	// Multi-element children must stay wrapped in singleSlotGuard and fail single-slot reconcile.
	for _, tc := range []struct {
		name string
		el   Element
	}{
		{"WithControlSize Inherit empty Fragment", WithControlSize(ControlSizeInherit, Fragment())},
		{"WithControlSize Inherit", WithControlSize(ControlSizeInherit, Fragment(Div(), Div()))},
		{"WithControlSize out-of-range", WithControlSize(ControlSize(42), Fragment(Div(), Div()))},
		{"WithComponentStyles nil", WithComponentStyles(nil, Fragment(Div(), Div()))},
		{"WithComponentStylesReplace nil", WithComponentStylesReplace(nil, Fragment(Div(), Div()))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := NewApp()
			tree := newTreeStore(app)
			pipe := newFramePipeline(tree, nil)
			didPanic := false
			func() {
				defer func() {
					if r := recover(); r != nil {
						didPanic = true
					}
				}()
				pipe.runSyncFrame(Column(tc.el), 200, 100, 1)
			}()
			if !didPanic {
				t.Fatalf("%s: expected errMultiElementInSingleSlot panic", tc.name)
			}
		})
	}
}

func TestSameNodeInPlaceNestedSameKeyScopeAppendAndRemove(t *testing.T) {
	s1 := NewComponentStyles(ComponentStylesOptions{Tooltip: NewStyle().Padding(4).Build()})
	s2 := NewComponentStyles(ComponentStylesOptions{Toast: NewStyle().Padding(8).Build()})

	addInner := NewState(false)
	outerSize := NewState(ControlSizeCompact)
	builds := 0
	var gotSize ControlSize
	var gotCS *ComponentStyles

	root := Func(func(cx *Cx) Element {
		probe := Div(Mount(func(*InitContext) scopeProbeComp {
			return scopeProbeComp{
				builds: &builds,
				onRead: func(cx *Cx) {
					gotSize = cx.ControlSize()
					gotCS = cx.ComponentStyles()
				},
			}
		}))
		var inner Element = probe
		if addInner.Get(cx) {
			inner = WithControlSize(ControlSizeLarge, WithComponentStyles(s2, probe))
		}
		return WithControlSize(outerSize.Get(cx), WithComponentStyles(s1, inner))
	})

	app := NewApp()
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:                  app,
		Root:                 root,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	hc.Frame()
	if builds != 1 || gotSize != ControlSizeCompact || gotCS != s1 {
		t.Fatalf("frame 1: builds=%d size=%v cs=%v", builds, gotSize, gotCS)
	}

	// Append inner same-key scopes in place on the same Div node.
	addInner.Set(true)
	hc.Frame()
	if builds != 2 || gotSize != ControlSizeLarge || gotCS == nil || gotCS.Options().Tooltip.IsZero() || gotCS.Options().Toast.IsZero() {
		t.Fatalf("frame 2 append inner same-key failed: builds=%d size=%v cs=%+v", builds, gotSize, gotCS)
	}

	// Remove inner same-key scopes in place.
	addInner.Set(false)
	hc.Frame()
	if builds != 3 || gotSize != ControlSizeCompact || gotCS != s1 {
		t.Fatalf("frame 3 remove inner same-key failed: builds=%d size=%v cs=%+v", builds, gotSize, gotCS)
	}

	// Mutate outer ControlSize in place on the same node (Compact -> Large) to exercise controlSizeEnvEqual == false.
	outerSize.Set(ControlSizeLarge)
	hc.Frame()
	if builds != 4 || gotSize != ControlSizeLarge || gotCS != s1 {
		t.Fatalf("frame 4 in-place ControlSize change failed: builds=%d size=%v cs=%+v", builds, gotSize, gotCS)
	}
	if len(hc.win.pipeline.tree.defaultEnvDeps) != 0 {
		t.Fatalf("defaultEnvDeps must remain empty, got %d entries", len(hc.win.pipeline.tree.defaultEnvDeps))
	}
}

func TestBareAppDefaultControlSizeZeroNotifyVerifyReadOnlyAndDisposingGuards(t *testing.T) {
	// Bare &App{} starts with zero controlSize (ControlSizeInherit) normalizing to ControlSizeRegular.
	bare := &App{}
	if got := bare.ControlSize(); got != ControlSizeRegular {
		t.Fatalf("bare.ControlSize() = %v, want ControlSizeRegular", got)
	}
	if got := bare.ComponentStyles(); got != nil {
		t.Fatalf("bare.ComponentStyles() = %v, want nil", got)
	}

	// VerifyReadOnly on a bare &App{} must not mutate ownerApp on either App dep.
	bareRO := &App{}
	bareRO.withVerifyReadOnly(nil, func() {
		cx := &Cx{app: bareRO, readTarget: &readRecorder{}}
		if got := cx.ControlSize(); got != ControlSizeRegular {
			t.Fatalf("VerifyReadOnly ControlSize = %v, want ControlSizeRegular", got)
		}
		if got := cx.ComponentStyles(); got != nil {
			t.Fatalf("VerifyReadOnly ComponentStyles = %v, want nil", got)
		}
	})
	if bareRO.controlSizeDep.ownerApp != nil || bareRO.componentStylesDep.ownerApp != nil {
		t.Fatal("VerifyReadOnly must not lazily bind ownerApp on bare &App{}")
	}

	// Setting ControlSizeRegular / Inherit / out-of-range on bare &App{} must emit 0 notifications.
	tree := newTreeStore(bare)
	pipe := newFramePipeline(tree, nil)
	builds := 0
	var seenSize ControlSize
	root := Mount(func(*InitContext) scopeProbeComp {
		return scopeProbeComp{
			builds: &builds,
			onRead: func(cx *Cx) { seenSize = cx.ControlSize() },
		}
	})
	pipe.runSyncFrame(root, 200, 100, 1)
	if builds != 1 || seenSize != ControlSizeRegular {
		t.Fatalf("initial builds=%d size=%v", builds, seenSize)
	}
	v0 := bare.controlSizeDep.version

	bare.SetControlSize(ControlSizeRegular)
	bare.SetControlSize(ControlSizeInherit)
	bare.SetControlSize(ControlSize(99))
	if bare.controlSizeDep.version != v0 {
		t.Fatalf("normalized no-op SetControlSize bumped version from %d to %d", v0, bare.controlSizeDep.version)
	}
	pipe.runSyncFrame(root, 200, 100, 1)
	if builds != 1 {
		t.Fatalf("no-op SetControlSize triggered rebuild: builds=%d", builds)
	}

	// Genuine change notifies once.
	bare.SetControlSize(ControlSizeCompact)
	if bare.controlSizeDep.version != v0+1 {
		t.Fatalf("expected version %d, got %d", v0+1, bare.controlSizeDep.version)
	}
	pipe.runSyncFrame(root, 200, 100, 1)
	if builds != 2 || seenSize != ControlSizeCompact {
		t.Fatalf("after Compact: builds=%d size=%v", builds, seenSize)
	}

	// Bare &App{} SetComponentStyles(nil / all-zero) emits 0 notifications; non-zero lazily binds ownerApp.
	csV0 := bare.componentStylesDep.version
	bare.SetComponentStyles(nil)
	bare.SetComponentStyles(&ComponentStyles{})
	if bare.componentStylesDep.version != csV0 {
		t.Fatalf("no-op SetComponentStyles bumped version from %d to %d", csV0, bare.componentStylesDep.version)
	}
	nonZeroCS := NewComponentStyles(ComponentStylesOptions{Tooltip: NewStyle().Padding(3).Build()})
	bare.SetComponentStyles(nonZeroCS)
	if bare.componentStylesDep.ownerApp != bare || bare.componentStylesDep.version != csV0+1 {
		t.Fatalf("bare SetComponentStyles did not bind ownerApp or bump version: owner=%v ver=%d", bare.componentStylesDep.ownerApp, bare.componentStylesDep.version)
	}

	// Nil App and nil Cx receivers remain safe.
	var nilApp *App
	if nilApp.ControlSize() != ControlSizeRegular || nilApp.ComponentStyles() != nil {
		t.Fatal("nil App defaults mismatch")
	}
	nilApp.SetControlSize(ControlSizeLarge)
	nilApp.SetComponentStyles(nonZeroCS)
	var nilCx *Cx
	if nilCx.ControlSize() != ControlSizeRegular || nilCx.ComponentStyles() != nil {
		t.Fatal("nil Cx defaults mismatch")
	}

	// No defaultEnvDeps entries should ever be created for ControlSize or ComponentStyles.
	if len(tree.defaultEnvDeps) != 0 {
		t.Fatalf("defaultEnvDeps leaked %d entries", len(tree.defaultEnvDeps))
	}

	// Disposing phase blocks App.ControlSize() and App.ComponentStyles().
	app := NewApp()
	app.withPhase(phaseDisposing, func() {
		assertPanics(t, "App.ControlSize during disposing", func() { _ = app.ControlSize() })
		assertPanics(t, "App.ComponentStyles during disposing", func() { _ = app.ComponentStyles() })
	})
}

func TestDualWindowIsolationAndAppWakeForControlSizeAndComponentStyles(t *testing.T) {
	app := NewApp()
	s1 := NewComponentStyles(ComponentStylesOptions{Tooltip: NewStyle().Padding(4).Build()})
	s2 := NewComponentStyles(ComponentStylesOptions{Toast: NewStyle().Padding(9).Build()})

	w1Local := NewState(false)
	w1Builds, w2Builds := 0, 0
	var w1Size, w2Size ControlSize
	var w1CS, w2CS *ComponentStyles

	root1 := Func(func(cx *Cx) Element {
		probe := Div(Mount(func(*InitContext) scopeProbeComp {
			return scopeProbeComp{
				builds: &w1Builds,
				onRead: func(cx *Cx) {
					w1Size = cx.ControlSize()
					w1CS = cx.ComponentStyles()
				},
			}
		}))
		if w1Local.Get(cx) {
			return WithControlSize(ControlSizeLarge, WithComponentStylesReplace(s1, probe))
		}
		return probe
	})
	root2 := Div(Mount(func(*InitContext) scopeProbeComp {
		return scopeProbeComp{
			builds: &w2Builds,
			onRead: func(cx *Cx) {
				w2Size = cx.ControlSize()
				w2CS = cx.ComponentStyles()
			},
		}
	}))

	hc1 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: root1})
	defer hc1.Close()
	hc2 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: root2})
	defer hc2.Close()

	w1Wakes, w2Wakes := 0, 0
	hc1.win.setOnNeedsFrame(func() { w1Wakes++ })
	hc2.win.setOnNeedsFrame(func() { w2Wakes++ })

	hc1.Frame()
	hc2.Frame()
	if w1Builds != 1 || w2Builds != 1 {
		t.Fatalf("initial builds w1=%d w2=%d", w1Builds, w2Builds)
	}

	// Wrapping local scopes in w1 triggers findEnvDep -> app deps; w2 must NOT be invalidated!
	w1Local.Set(true)
	hc1.Frame()
	hc2.Frame()
	if w1Builds != 2 || w1Size != ControlSizeLarge || w1CS != s1 {
		t.Fatalf("w1 after local wrap: builds=%d size=%v cs=%v", w1Builds, w1Size, w1CS)
	}
	if w2Builds != 1 {
		t.Fatalf("cross-window leak: w1 local scope invalidated w2 (w2Builds=%d)", w2Builds)
	}

	// Updating App defaults must wake subscribed w2 (and not rebuild w1's locally overridden subtree).
	w1Wakes, w2Wakes = 0, 0
	app.SetControlSize(ControlSizeCompact)
	if w2Wakes == 0 {
		t.Fatal("App.SetControlSize failed to wake subscribed window w2")
	}
	hc1.Frame()
	hc2.Frame()
	if w1Builds != 2 {
		t.Fatalf("locally overridden w1 rebuilt on App.SetControlSize: w1Builds=%d", w1Builds)
	}
	if w2Builds != 2 || w2Size != ControlSizeCompact {
		t.Fatalf("w2 after App.SetControlSize: builds=%d size=%v", w2Builds, w2Size)
	}

	w2Wakes = 0
	app.SetComponentStyles(s2)
	if w2Wakes == 0 {
		t.Fatal("App.SetComponentStyles failed to wake subscribed window w2")
	}
	hc1.Frame()
	hc2.Frame()
	if w1Builds != 2 || w1CS != s1 {
		t.Fatalf("replace-shielded w1 rebuilt on App.SetComponentStyles: builds=%d cs=%v", w1Builds, w1CS)
	}
	if w2Builds != 3 || w2CS != s2 {
		t.Fatalf("w2 after App.SetComponentStyles: builds=%d cs=%v", w2Builds, w2CS)
	}

	// Semantically identical ComponentStyles value must be a no-op (no wake, no rebuild).
	w2Wakes = 0
	s2Clone := NewComponentStyles(ComponentStylesOptions{Toast: NewStyle().Padding(9).Build()})
	app.SetComponentStyles(s2Clone)
	if w2Wakes != 0 {
		t.Fatalf("semantically equal SetComponentStyles woke window %d times", w2Wakes)
	}
	hc2.Frame()
	if w2Builds != 3 {
		t.Fatalf("semantically equal SetComponentStyles rebuilt w2: builds=%d", w2Builds)
	}

	if len(hc1.win.pipeline.tree.defaultEnvDeps) != 0 || len(hc2.win.pipeline.tree.defaultEnvDeps) != 0 {
		t.Fatalf("defaultEnvDeps leaked: w1=%d w2=%d",
			len(hc1.win.pipeline.tree.defaultEnvDeps), len(hc2.win.pipeline.tree.defaultEnvDeps))
	}
}

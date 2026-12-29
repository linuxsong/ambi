package core

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/text"
)

func makeNumberedLines(n int) string {
	var b strings.Builder
	b.Grow(n * 18)
	for i := range n {
		fmt.Fprintf(&b, "line%03d wordA wordB\n", i)
	}
	return b.String()
}

// makeNestedBiDiIsolateLine constructs a single-line string using UAX #9 explicit
// directional isolates (RLI U+2067 / LRI U+2066 / PDI U+2069) so that selecting
// logical byte range [0, selEnd) produces exactly `depth` visually disjoint
// selection extents (tested at stack inline cap=16 and heap slow-path cap+1=17).
func makeNestedBiDiIsolateLine(depth int) (line string, selEnd int) {
	var b strings.Builder
	for k := range depth {
		if k%2 == 0 {
			b.WriteString("a\u2067")
		} else {
			b.WriteString("א\u2066")
		}
	}
	selEnd = b.Len()
	if depth%2 == 0 {
		b.WriteString("m")
	} else {
		b.WriteString("ג")
	}
	for k := depth - 1; k >= 0; k-- {
		if k%2 == 0 {
			b.WriteString("\u2069b")
		} else {
			b.WriteString("\u2069ב")
		}
	}
	return b.String(), selEnd
}

func dispatchEditableKeyOS(hc *headlessCore, edID NodeID, ev KeyEvent, goos string) bool {
	w := hc.win
	t := w.pipeline.tree
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	w.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	defer w.input.leaveInputDispatch()
	return w.dispatchKeyL15EditableForOS(t, edID, w.focus.pendingSeq, ev, goos)
}

func TestEditableMultiLineScrollContainerAndController(t *testing.T) {
	t.Run("multiline_flags_and_outer_scrollview_isolation", func(t *testing.T) {
		for _, hideOverflow := range []bool{false, true} {
			st := NewTextFieldState(makeNumberedLines(80))
			outerCtrl := NewScrollController()
			innerCtrl := NewScrollController()
			hc := newEditableTestHC(Func(func(*Cx) Element {
				edStyle := NewStyle().Width(200).Height(90)
				if hideOverflow {
					edStyle = edStyle.OverflowHidden()
				}
				return ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: outerCtrl,
					Child: Column(
						EditableText(EditableTextSpec{
							State:            st,
							LineLimits:       MultiLine(3, 5),
							ScrollController: innerCtrl,
						}).ID("ed").Style(edStyle.Build()),
						Div().Style(NewStyle().Width(200).Height(50).Build()),
					),
				}).ID("outer").Style(NewStyle().Width(240).Height(180).Build())
			}), nil, 300, 260, 1, LayoutDirectionLeftToRight, true)

			edID, _ := hc.win.pipeline.tree.lookupByID("ed")
			edNode := hc.win.pipeline.tree.arena.resolve(edID)
			sc := edNode.scrollCold()
			if edNode.flags&flagScrollable == 0 || edNode.flags&flagClips == 0 || sc == nil || sc.canScrollX || !sc.canScrollY {
				hc.Close()
				t.Fatalf("hideOverflow=%v: expected scrollable+clipped multi-line node, flags=%v sc=%+v", hideOverflow, edNode.flags, sc)
			}
			// Outer ScrollView has total child height 90+50=140 <= viewport 180 -> max.Y must stay 0.
			if outerInfo := outerCtrl.Info(); outerInfo.Max.Y != 0 {
				hc.Close()
				t.Fatalf("hideOverflow=%v: inner multi-line EditableText inflated outer ScrollView max.Y=%v", hideOverflow, outerInfo.Max.Y)
			}
			if innerInfo := innerCtrl.Info(); !innerInfo.CanScrollY() || innerInfo.Max.Y <= 0 {
				hc.Close()
				t.Fatalf("hideOverflow=%v: expected positive inner max.Y, got %+v", hideOverflow, innerInfo)
			}
			err := hc.VerifyIncremental()
			hc.Close()
			if err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("single_line_overflow_scroll_and_dynamic_config_clear", func(t *testing.T) {
		stPlain := NewTextFieldState("single line text")
		hcPlain := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stPlain,
				LineLimits: SingleLine(),
			}).ID("sl").Style(NewStyle().Width(120).Height(28).OverflowYScroll().Build())
		}), nil, 240, 120, 1, LayoutDirectionLeftToRight, true)
		defer hcPlain.Close()
		slID, _ := hcPlain.win.pipeline.tree.lookupByID("sl")
		slNode := hcPlain.win.pipeline.tree.arena.resolve(slID)
		if slNode.flags&flagScrollable != 0 || slNode.scrollCold() != nil {
			t.Fatalf("unconfigured single-line with OverflowScroll must stay non-scrollable with nil scrollCold, flags=%v sc=%+v", slNode.flags, slNode.scrollCold())
		}

		// Multi-line with controller+OnScroll+ScrollChainContain dynamically switches to unconfigured single-line.
		st := NewTextFieldState(makeNumberedLines(30))
		ctrl := NewScrollController()
		multiMode := NewState(true)
		withCfg := NewState(true)
		onScrollCount := 0
		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			spec := EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
			}
			if multiMode.Get(cx) {
				spec.LineLimits = MultiLine(2, 4)
			}
			if withCfg.Get(cx) {
				spec.ScrollController = ctrl
				spec.ScrollChain = ScrollChainContain
				spec.OnScroll = func(*Cx, ScrollInfo) { onScrollCount++ }
			}
			return EditableText(spec).ID("dyn").Style(NewStyle().Width(200).Height(80).Build())
		}), nil, 280, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		dynID, _ := hc.win.pipeline.tree.lookupByID("dyn")
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 30, DeltaY: 50})
		hc.Settle()
		if !ctrl.Attached() || ctrl.Offset().Y <= 0 || onScrollCount == 0 {
			t.Fatalf("expected attached controller with scroll offset & OnScroll: attached=%v off=%v count=%d", ctrl.Attached(), ctrl.Offset(), onScrollCount)
		}

		// Drop config and switch to single-line -> config fields cleared, scrollCold preserved, controller detached, offset zeroed.
		multiMode.Set(false)
		withCfg.Set(false)
		hc.Settle()
		dynNode := hc.win.pipeline.tree.arena.resolve(dynID)
		sc := dynNode.scrollCold()
		if dynNode.flags&flagScrollable != 0 || ctrl.Attached() {
			t.Fatalf("expected detached & non-scrollable after switch: flags=%v attached=%v", dynNode.flags, ctrl.Attached())
		}
		if sc == nil || sc.controller != nil || sc.onScroll != nil || sc.chain != ScrollChainPropagate || sc.offset != (Point{}) {
			t.Fatalf("scrollCold config/runtime not cleared cleanly: %+v", sc)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}

		// Switch back to multi-line without config -> still scrollable with clean offset=0.
		multiMode.Set(true)
		hc.Settle()
		if dynNode.flags&flagScrollable == 0 || dynNode.scrollCold().offset != (Point{}) {
			t.Fatalf("expected restored multi-line scrollability with zero offset")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("duplicate_controller_panic_does_not_pollute_seen_text_states", func(t *testing.T) {
		ctrl := NewScrollController()
		st1 := NewTextFieldState("one")
		st2 := NewTextFieldState("two")
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return Column(
				EditableText(EditableTextSpec{
					State:            st1,
					LineLimits:       SingleLine(),
					ScrollController: ctrl,
				}).ID("first").Style(NewStyle().Width(120).Height(28).Build()),
				ErrorBoundary(
					func(*Cx) Element {
						// Collides on ctrl before recordSeenTextState(st2), so fallback can legally host st2.
						return EditableText(EditableTextSpec{
							State:            st2,
							LineLimits:       SingleLine(),
							ScrollController: ctrl,
						}).ID("dup").Style(NewStyle().Width(120).Height(28).Build())
					},
					func(error, func()) Element {
						return EditableText(EditableTextSpec{
							State:      st2,
							LineLimits: SingleLine(),
						}).ID("fallback_ok").Style(NewStyle().Width(120).Height(28).Build())
					},
				),
			)
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		if _, err := hc.win.pipeline.tree.lookupByID("fallback_ok"); err != nil {
			t.Fatalf("fallback hosting st2 failed (seenTextStates polluted?): %v", err)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("controller_commands_pending_priority_and_scroll_chain", func(t *testing.T) {
		st := NewTextFieldState(makeNumberedLines(40))
		ctrl := NewScrollController()
		deadCtrl := NewScrollController()
		outerCtrl := NewScrollController()
		chainMode := NewState(ScrollChainPropagate)
		showOv := NewState(false)
		mountDead := NewState(true)
		var runCmd func(*Cx)

		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			var kids []Element
			kids = append(kids,
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: outerCtrl,
					Child: Column(
						EditableText(EditableTextSpec{
							State:            st,
							LineLimits:       MultiLine(3, 5),
							ScrollController: ctrl,
							ScrollChain:      chainMode.Get(cx),
						}).ID("ed").Style(NewStyle().Width(200).Height(80).Build()),
						Div().Style(NewStyle().Width(200).Height(400).Build()),
					),
				}).ID("outer").Style(NewStyle().Width(240).Height(150).Build()),
				Div().ID("btn").OnClick(func(cx *Cx) {
					if runCmd != nil {
						runCmd(cx)
					}
				}).Style(NewStyle().Width(40).Height(20).Build()),
			)
			if mountDead.Get(cx) {
				kids = append(kids, EditableText(EditableTextSpec{
					State:            NewTextFieldState("x\ny\nz\nw\nu\nv"),
					LineLimits:       MultiLine(2, 2),
					ScrollController: deadCtrl,
				}).ID("dead_ed").Style(NewStyle().Width(100).Height(40).Build()))
			}
			if showOv.Get(cx) {
				kids = append(kids, Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(20).Height(20).Build())
					},
				}))
			}
			return Column(kids...)
		}), nil, 320, 260, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		btnID, _ := hc.win.pipeline.tree.lookupByID("btn")
		clickBtn := func(fn func(*Cx)) {
			runCmd = fn
			b := hc.win.pipeline.tree.arena.resolve(btnID).bounds
			pt := Point{X: b.X + 5, Y: b.Y + 5}
			hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
			hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
			hc.Settle()
		}

		// No overlay (phase1ScrollPending path): ScrollToY, ScrollBy, ScrollToBottom, ScrollToTop.
		clickBtn(func(cx *Cx) { ctrl.ScrollToY(cx, 60, ScrollOptions{}) })
		if ctrl.Offset().Y != 60 {
			t.Fatalf("ScrollToY(60) got %v", ctrl.Offset().Y)
		}
		clickBtn(func(cx *Cx) { ctrl.ScrollBy(cx, Point{Y: 25}, ScrollOptions{}) })
		if ctrl.Offset().Y != 85 {
			t.Fatalf("ScrollBy(25) got %v", ctrl.Offset().Y)
		}
		clickBtn(func(cx *Cx) { ctrl.ScrollToBottom(cx, ScrollOptions{}) })
		if !ctrl.Info().AtBottom() {
			t.Fatalf("ScrollToBottom failed: %+v", ctrl.Info())
		}
		clickBtn(func(cx *Cx) { ctrl.ScrollToTop(cx, ScrollOptions{}) })
		if !ctrl.Info().AtTop() {
			t.Fatalf("ScrollToTop failed: %+v", ctrl.Info())
		}

		// ScrollChainPropagate chains boundary wheel to outer ScrollView; ScrollChainContain blocks it.
		hc.SendWheel(corebridge.WheelInput{PositionX: 40, PositionY: 30, DeltaY: 5000})
		hc.Settle()
		if outerCtrl.Offset().Y <= 0 {
			t.Fatalf("ScrollChainPropagate did not chain excess wheel to outer ScrollView: outer=%v", outerCtrl.Offset().Y)
		}
		clickBtn(func(cx *Cx) { outerCtrl.ScrollToTop(cx, ScrollOptions{}) })
		chainMode.Set(ScrollChainContain)
		hc.Settle()
		hc.SendWheel(corebridge.WheelInput{PositionX: 40, PositionY: 30, DeltaY: 5000})
		hc.Settle()
		if outerCtrl.Offset().Y != 0 {
			t.Fatalf("ScrollChainContain leaked excess wheel to outer ScrollView: outer=%v", outerCtrl.Offset().Y)
		}

		// Overlay slow path -> needLiveScrollCtrlCommit=true: test both live controller hit and unmounted controller miss (0).
		settledDead := true
		clickBtn(func(cx *Cx) {
			showOv.Set(true)
			mountDead.Set(false)
			ctrl.ScrollToY(cx, 35, ScrollOptions{})
			deadCtrl.ScrollToY(cx, 10, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { settledDead = ok }})
		})
		if ctrl.Offset().Y != 35 {
			t.Fatalf("needLiveScrollCtrlCommit live hit failed: got %v, want 35", ctrl.Offset().Y)
		}
		if settledDead {
			t.Fatal("unmounted deadCtrl command under needLiveScrollCtrlCommit must settle false")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("state_swap_hidden_prevoffset_and_placeholder_preserves_preferredX", func(t *testing.T) {
		st1 := NewTextFieldState(makeNumberedLines(30))
		st2 := NewTextFieldState(makeNumberedLines(30))
		curState := NewState(st1)
		hidden := NewState(false)
		ph := NewState("first")
		ctrl := NewScrollController()

		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			stStyle := NewStyle().Width(200).Height(80)
			if hidden.Get(cx) {
				stStyle = stStyle.Hidden(true)
			}
			return EditableText(EditableTextSpec{
				State:            curState.Get(cx),
				LineLimits:       MultiLine(3, 5),
				Placeholder:      ph.Get(cx),
				ScrollController: ctrl,
			}).ID("sw").Style(stStyle.Build())
		}), nil, 280, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("sw")
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		hc.Focus(uint64(edID))
		hc.Settle()

		// Establish preferredX, then change placeholder only -> preferredX must survive.
		st1.SetSelection(CollapsedSelection(10))
		hc.Settle()
		hc.win.sendKey(KeyEvent{Key: KeyDown})
		hc.Settle()
		if !edNode.editableCold().preferredX.valid {
			t.Fatal("expected valid preferredX after Down")
		}
		ph.Set("second")
		hc.Settle()
		if !edNode.editableCold().preferredX.valid {
			t.Fatal("placeholderChanged must not clear preferredX")
		}

		// Scroll down, hide node, swap state while hidden -> offset & prevOffset both reset cleanly.
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 30, DeltaY: 80})
		hc.Settle()
		if ctrl.Offset().Y <= 0 || edNode.scrollCold().prevOffset.Y <= 0 {
			t.Fatalf("expected non-zero offset & prevOffset before swap: off=%v prev=%v", ctrl.Offset(), edNode.scrollCold().prevOffset)
		}
		hidden.Set(true)
		curState.Set(st2)
		hc.Settle()
		sc := edNode.scrollCold()
		if sc.offset != (Point{}) || sc.prevOffset != (Point{}) || edNode.editableCold().preferredX.valid {
			t.Fatalf("Hidden(true)+stateSwapped failed to reset offset/prevOffset/preferredX: off=%v prev=%v pref=%+v",
				sc.offset, sc.prevOffset, edNode.editableCold().preferredX)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("wrap_width_hidpi_fractional_layoutcheck_disabled_redacted", func(t *testing.T) {
		// Table-driven editableWrapWidthPx finite/non-positive guards.
		for _, tc := range []struct {
			w, s, want float32
		}{
			{float32(math.NaN()), 1, 1},
			{float32(math.Inf(1)), 1, 1},
			{float32(math.Inf(-1)), 1, 1},
			{100, float32(math.NaN()), 1},
			{0, 2, 1},
			{-10, 2, 1},
			{0.1, 1, 1},
			{100, 1.25, 125},
		} {
			if got := editableWrapWidthPx(tc.w, tc.s); got != tc.want {
				t.Fatalf("editableWrapWidthPx(%v,%v)=%v, want %v", tc.w, tc.s, got, tc.want)
			}
		}

		// HiDPI scales including 1.25x zero phantom max.Y + trailing newline virtual line.
		for _, scale := range []float32{1, 1.25, 1.5, 2, 3} {
			stFit := NewTextFieldState("aaa\nbbb\nccc")
			ctrlFit := NewScrollController()
			hcFit := newEditableTestHC(Func(func(*Cx) Element {
				return EditableText(EditableTextSpec{
					State:            stFit,
					LineLimits:       MultiLine(3, 5),
					ScrollController: ctrlFit,
				}).ID("fit").Style(NewStyle().Width(200).Build())
			}), nil, 300, 240, scale, LayoutDirectionLeftToRight, true)
			if got := ctrlFit.Info().Max.Y; got != 0 {
				hcFit.Close()
				t.Fatalf("scale=%v: 3-line fit produced phantom max.Y=%v", scale, got)
			}
			hcFit.Close()
		}

		// Fractional width/padding + sibling resize under ambi_layoutcheck + trailing newline virtual line
		// + auto-width multi-line inside definite container (AvailableDefinite) + shrinking text clamps scroll offset.
		sibW := NewState(float32(40))
		stFrac := NewTextFieldState("one two three four five six seven eight nine ten\n")
		ctrlFrac := NewScrollController()
		stAuto := NewTextFieldState(makeNumberedLines(20))
		ctrlAuto := NewScrollController()
		hcFrac := newEditableTestHC(Func(func(cx *Cx) Element {
			return Column(
				Row(
					EditableText(EditableTextSpec{
						State:            stFrac,
						LineLimits:       MultiLine(2, 2),
						ScrollController: ctrlFrac,
					}).ID("frac").Style(NewStyle().Width(100.2).Padding(0.1).Build()),
					Div().Style(NewStyle().Width(sibW.Get(cx)).Height(20).Build()),
				),
				Column(
					EditableText(EditableTextSpec{
						State:            stAuto,
						LineLimits:       MultiLine(2, 3),
						ScrollController: ctrlAuto,
					}).ID("auto_ed"),
				).Style(NewStyle().Width(180).AlignItems(Start).Build()),
			)
		}), nil, 300, 260, 2, LayoutDirectionLeftToRight, true)
		defer hcFrac.Close()
		if ctrlFrac.Info().Max.Y <= 0 {
			t.Fatalf("fractional wrapped text + trailing newline expected positive max.Y, got %+v", ctrlFrac.Info())
		}
		// Scroll auto_ed down, then shrink text so syncPlacedEditableScrollMetrics clamps sc.offset & marks scrollOffsetDirty.
		autoID, _ := hcFrac.win.pipeline.tree.lookupByID("auto_ed")
		ab := hcFrac.win.pipeline.tree.arena.resolve(autoID).bounds
		hcFrac.SendWheel(corebridge.WheelInput{PositionX: ab.X + 20, PositionY: ab.Y + 10, DeltaY: 500})
		hcFrac.Settle()
		if ctrlAuto.Offset().Y <= 0 {
			t.Fatalf("expected positive offset on auto_ed before shrink, got %v", ctrlAuto.Offset().Y)
		}
		stAuto.SetText("short")
		sibW.Set(60)
		hcFrac.Settle()
		if ctrlAuto.Offset().Y != 0 {
			t.Fatalf("shrinking text did not clamp scroll offset to 0, got %v", ctrlAuto.Offset().Y)
		}
		if err := hcFrac.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
		// Direct unit verification for resolveEditableMultiWidthPx across all AvailableSpace kinds and known width.
		if got := resolveEditableMultiWidthPx(120, layout.MaxContent(), 2); got != 240 {
			t.Fatalf("resolveEditableMultiWidthPx(known=120, scale=2) = %v, want 240", got)
		}
		if got := resolveEditableMultiWidthPx(float32(math.NaN()), layout.Definite(120), 2); got != 240 {
			t.Fatalf("resolveEditableMultiWidthPx(Definite(120), scale=2) = %v, want 240", got)
		}
		if got := resolveEditableMultiWidthPx(float32(math.NaN()), layout.MinContent(), 2); got != 1 {
			t.Fatalf("resolveEditableMultiWidthPx(MinContent) = %v, want 1", got)
		}
		if got := resolveEditableMultiWidthPx(float32(math.NaN()), layout.MaxContent(), 2); got != 0 {
			t.Fatalf("resolveEditableMultiWidthPx(MaxContent) = %v, want 0", got)
		}

		// Disabled editable passes wheel through to outer ScrollView while allowing programmatic scroll.
		stDis := NewTextFieldState(makeNumberedLines(30))
		disCtrl := NewScrollController()
		outerDisCtrl := NewScrollController()
		var runDis func(*Cx)
		hcDis := newEditableTestHC(Func(func(*Cx) Element {
			return Column(
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: outerDisCtrl,
					Child: Column(
						EditableText(EditableTextSpec{
							State:            stDis,
							LineLimits:       MultiLine(3, 4),
							ScrollController: disCtrl,
						}).ID("dis_ed").Disabled(true).Style(NewStyle().Width(200).Height(80).Build()),
						Div().Style(NewStyle().Width(200).Height(300).Build()),
					),
				}).Style(NewStyle().Width(220).Height(120).Build()),
				Div().ID("dis_btn").OnClick(func(cx *Cx) {
					if runDis != nil {
						runDis(cx)
					}
				}).Style(NewStyle().Width(30).Height(20).Build()),
			)
		}), nil, 300, 220, 1, LayoutDirectionLeftToRight, true)
		defer hcDis.Close()
		hcDis.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 30, DeltaY: 60})
		hcDis.Settle()
		if disCtrl.Offset().Y != 0 || outerDisCtrl.Offset().Y <= 0 {
			t.Fatalf("Disabled editable wheel routing wrong: inner=%v outer=%v", disCtrl.Offset().Y, outerDisCtrl.Offset().Y)
		}
		disBtnID, _ := hcDis.win.pipeline.tree.lookupByID("dis_btn")
		b := hcDis.win.pipeline.tree.arena.resolve(disBtnID).bounds
		runDis = func(cx *Cx) { disCtrl.ScrollToY(cx, 40, ScrollOptions{}) }
		pt := Point{X: b.X + 5, Y: b.Y + 5}
		hcDis.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
		hcDis.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
		hcDis.Settle()
		if disCtrl.Offset().Y != 40 {
			t.Fatalf("Disabled editable programmatic scroll failed: got %v want 40", disCtrl.Offset().Y)
		}

		// Redacted multi-line editable (Private + ErrorBoundary fallback): !flagScrollable, !flagClips, redacted inspect.
		stRed := NewTextFieldState(makeNumberedLines(20))
		hcRed := newEditableTestHC(Func(func(*Cx) Element {
			return Div(
				ErrorBoundary(
					func(*Cx) Element { panic("boom") },
					func(error, func()) Element {
						return EditableText(EditableTextSpec{
							State:      stRed,
							LineLimits: MultiLine(3, 5),
						}).ID("red").Style(NewStyle().Width(200).Height(80).Build())
					},
				),
			).Private()
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hcRed.Close()
		redID, _ := hcRed.win.pipeline.tree.lookupByID("red")
		redNode := hcRed.win.pipeline.tree.arena.resolve(redID)
		if redNode.flags&(flagScrollable|flagClips) != 0 {
			t.Fatalf("redacted multi-line must clear flagScrollable and flagClips, got %v", redNode.flags)
		}
		ins := buildInspectEditableText(redNode, redNode.editableCold(), hcRed.win.pipeline.textLayoutEnv(redNode.editableCold().textScaleFixed))
		if !ins.Redacted || ins.Content != "" {
			t.Fatalf("redacted inspect leaked content: %+v", ins)
		}
		if err := hcRed.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestEditablePaintViewportCullingAndRangeExtentSlowPath(t *testing.T) {
	t.Run("viewport_culling_border_radius_and_virtual_caret", func(t *testing.T) {
		st := NewTextFieldState(makeNumberedLines(500))
		ctrl := NewScrollController()
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:            st,
				LineLimits:       MultiLine(4, 6),
				ScrollController: ctrl,
			}).ID("ml500").Style(NewStyle().Width(220).Height(100).Padding(4).Radius(8).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("ml500")
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		hc.Focus(uint64(edID))
		// Scroll to middle so top lines and bottom lines are both culled, and caret at 0 is above viewport.
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 40, DeltaY: 2000})
		hc.Settle()

		sc := hc.win.pipeline.render.presentedScene()
		// 500 lines * ~18 glyphs/line = ~9000 glyphs total; visible ~5 lines should emit < 250 glyphs.
		if len(sc.Glyphs) == 0 || len(sc.Glyphs) > 400 {
			t.Fatalf("viewport culling failed: emitted %d glyphs for 500-line editor", len(sc.Glyphs))
		}
		// Multi-line uses paintNodeTx padBox rounded clip, never pushing a redundant inner contentRect clip.
		cr := editableContentRect(edNode)
		if sceneHasClipRect(sc, cr) {
			t.Fatalf("multi-line EditableText must not push redundant contentRect clip %+v", cr)
		}
		// Caret at offset 0 is scrolled above viewport -> no thin caret quad emitted.
		if sceneHasThinCaretQuad(sc) {
			t.Fatal("caret above scrolled viewport must be culled")
		}
		// Caret at end of text (virtual empty line after '\n') scrolled below viewport -> culled;
		// then scroll to bottom -> virtual empty line caret is rendered.
		st.SetSelection(CollapsedSelection(len(st.PeekText())))
		hc.Settle()
		if sceneHasThinCaretQuad(hc.win.pipeline.render.presentedScene()) {
			t.Fatal("caret below scrolled viewport must be culled")
		}
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 40, DeltaY: 50000})
		hc.Settle()
		if !sceneHasThinCaretQuad(hc.win.pipeline.render.presentedScene()) {
			t.Fatal("expected caret quad on trailing virtual empty line when scrolled to bottom")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("empty_padbox_short_large_padding_and_empty_caret_cull", func(t *testing.T) {
		// Zero-height padBox hits early return cleanly.
		stZero := NewTextFieldState("hello\nworld")
		hcZero := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stZero,
				LineLimits: MultiLine(2, 2),
			}).ID("z").Style(NewStyle().Width(0).Height(0).Build())
		}), nil, 200, 100, 1, LayoutDirectionLeftToRight, true)
		defer hcZero.Close()
		if len(hcZero.win.pipeline.render.presentedScene().Glyphs) != 0 {
			t.Fatal("zero-size multi-line padBox must emit 0 glyphs")
		}

		// Large padding where contentRect.Height==0 but padBox.Height>0 must still render glyphs (no contentRect.Empty early return).
		stPad := NewTextFieldState("visible-in-padbox\nline2")
		hcPad := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stPad,
				LineLimits: MultiLine(1, 2),
			}).ID("lp").Style(NewStyle().Width(200).Height(20).PaddingY(12).Build())
		}), nil, 240, 120, 1, LayoutDirectionLeftToRight, true)
		defer hcPad.Close()
		lpID, _ := hcPad.win.pipeline.tree.lookupByID("lp")
		lpNode := hcPad.win.pipeline.tree.arena.resolve(lpID)
		if cr := editableContentRect(lpNode); cr.Height != 0 {
			t.Fatalf("expected contentRect.Height==0 for test setup, got %v", cr.Height)
		}
		if len(hcPad.win.pipeline.render.presentedScene().Glyphs) == 0 {
			t.Fatal("multi-line with padBox.Height>0 and contentRect.Height==0 must still paint")
		}

		// Empty multi-line caret: visible normally, culled when top padding pushes caret below padBox.
		stEmpty := NewTextFieldState("")
		padTop := NewState(float32(2))
		hcEmpty := newEditableTestHC(Func(func(cx *Cx) Element {
			return EditableText(EditableTextSpec{
				State:       stEmpty,
				LineLimits:  MultiLine(1, 2),
				Placeholder: "hint",
			}).ID("emp").Style(NewStyle().Width(180).Height(24).PaddingTop(padTop.Get(cx)).Build())
		}), nil, 240, 120, 1, LayoutDirectionLeftToRight, true)
		defer hcEmpty.Close()
		empID, _ := hcEmpty.win.pipeline.tree.lookupByID("emp")
		hcEmpty.Focus(uint64(empID))
		hcEmpty.Settle()
		if !sceneHasThinCaretQuad(hcEmpty.win.pipeline.render.presentedScene()) {
			t.Fatal("expected empty multi-line caret quad when visible")
		}
		padTop.Set(40)
		hcEmpty.Settle()
		if sceneHasThinCaretQuad(hcEmpty.win.pipeline.render.presentedScene()) {
			t.Fatal("expected empty multi-line caret quad culled below padBox")
		}
	})

	t.Run("range_extents_stack_cap16_and_slow_path_cap17", func(t *testing.T) {
		for _, multi := range []bool{false, true} {
			for _, wantSegs := range []int{16, 17} {
				lineStr, selEnd := makeNestedBiDiIsolateLine(wantSegs)
				st := NewTextFieldState(lineStr)
				limits := SingleLine()
				if multi {
					limits = MultiLine(1, 3)
				}
				hc := newEditableTestHC(Func(func(*Cx) Element {
					return EditableText(EditableTextSpec{
						State:      st,
						LineLimits: limits,
					}).ID("bidi").Style(NewStyle().Width(1400).Height(60).Build())
				}), nil, 1500, 120, 1, LayoutDirectionLeftToRight, true)
				edID, _ := hc.win.pipeline.tree.lookupByID("bidi")
				hc.Focus(uint64(edID))
				st.SetSelection(TextSelection{Anchor: 0, Focus: selEnd})
				hc.Settle()

				edNode := hc.win.pipeline.tree.arena.resolve(edID)
				ec := edNode.editableCold()
				var layoutLine *text.Line
				if multi {
					para, _, _ := ec.blocks.Paragraph(0)
					if len(para.Lines) != 1 {
						hc.Close()
						t.Fatalf("multi=true wantSegs=%d: expected single visual line, got %d", wantSegs, len(para.Lines))
					}
					layoutLine = &para.Lines[0]
				} else {
					layoutLine = &ec.para.Lines[0]
				}
				extents := layoutLine.RangeExtents(0, selEnd)
				if wantSegs == 16 && len(extents) != 16 {
					hc.Close()
					t.Fatalf("multi=%v wantSegs=16: len(RangeExtents)=%d, want exact 16", multi, len(extents))
				}
				if wantSegs == 17 && len(extents) < 17 {
					hc.Close()
					t.Fatalf("multi=%v wantSegs=17: len(RangeExtents)=%d, want >= 17 to exercise heap slow path", multi, len(extents))
				}

				// Count only selection-colored quads (excluding any caret/background quads).
				selCol := toSceneColor(ec.selectionColor)
				sc := hc.win.pipeline.render.presentedScene()
				selQuads := 0
				for _, q := range sc.Quads {
					if q.Fill == selCol {
						selQuads++
					}
				}
				if selQuads != len(extents) {
					hc.Close()
					t.Fatalf("multi=%v wantSegs=%d: selection quads=%d, want exact len(extents)=%d", multi, wantSegs, selQuads, len(extents))
				}
				if err := hc.VerifyIncremental(); err != nil {
					hc.Close()
					t.Fatal(err)
				}
				hc.Close()
			}
		}
	})

	t.Run("private_multiline_scrolled_padding_mask", func(t *testing.T) {
		// Neon P2-2: multi-line .Private() EditableText clips by padBox so scrolled glyphs/caret
		// can enter top/bottom padding; paintEditableTextNode must emit AddPrivateMask(padBox)
		// and Redacted() must drop all private glyphs while masking the full padBox.
		st := NewTextFieldState(makeNumberedLines(20))
		stSL := NewTextFieldState("single-secret")
		ctrl := NewScrollController()
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return Column(
				EditableText(EditableTextSpec{
					State:            st,
					LineLimits:       MultiLine(2, 3),
					ScrollController: ctrl,
				}).Private().ID("priv_ed").Style(NewStyle().Width(200).Height(84).PaddingX(8).PaddingY(16).Build()),
				EditableText(EditableTextSpec{
					State:      stSL,
					LineLimits: SingleLine(),
				}).Private().ID("priv_sl").Style(NewStyle().Width(200).Height(32).PaddingX(6).PaddingY(4).Build()),
			)
		}), nil, 260, 180, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("priv_ed")
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		slID, _ := hc.win.pipeline.tree.lookupByID("priv_sl")
		slNode := hc.win.pipeline.tree.arena.resolve(slID)
		hc.Focus(uint64(edID))
		// Scroll partway (10px) so scrolled text and caret intersect top/bottom 16px padding inside padBox.
		eb := edNode.bounds
		hc.SendWheel(corebridge.WheelInput{PositionX: eb.X + 20, PositionY: eb.Y + 20, DeltaY: 10})
		hc.Settle()
		if ctrl.Offset().Y <= 0 {
			t.Fatalf("expected positive scroll offset into padding area, got %v", ctrl.Offset().Y)
		}

		padBox, contentRect, _ := editablePaddingAndContentRect(edNode)
		if padBox.Height <= contentRect.Height {
			t.Fatalf("expected padBox(%+v) strictly taller than contentRect(%+v)", padBox, contentRect)
		}
		slContentRect := editableContentRect(slNode)
		sc := hc.win.pipeline.render.presentedScene()
		if !sc.HasRedaction() {
			t.Fatal("private EditableText scene must record redaction")
		}
		red := sc.Redacted()
		if len(red.Glyphs) != 0 {
			t.Fatalf("Redacted scene leaked %d private glyphs", len(red.Glyphs))
		}
		wantPadMask := toSceneRect(padBox)
		wantSLMask := toSceneRect(slContentRect)
		foundPadMask, foundSLMask := false, false
		for _, q := range red.Quads {
			if q.Fill.R == 0 && q.Fill.G == 0 && q.Fill.B == 0 && q.Fill.A == 1 {
				if q.Bounds == wantPadMask {
					foundPadMask = true
				}
				if q.Bounds == wantSLMask {
					foundSLMask = true
				}
			}
		}
		if !foundPadMask || !foundSLMask {
			t.Fatalf("Redacted scene missing masks: padBox=%v(%+v) singleContent=%v(%+v); quads=%+v",
				foundPadMask, wantPadMask, foundSLMask, wantSLMask, red.Quads)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestEditableCaretRevealAndArbitration(t *testing.T) {
	t.Run("editing_selection_affinity_and_wheel_cancel", func(t *testing.T) {
		st := NewTextFieldState(makeNumberedLines(40))
		ctrl := NewScrollController()
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:            st,
				LineLimits:       MultiLine(3, 4),
				ScrollController: ctrl,
			}).ID("ed").Style(NewStyle().Width(220).Height(80).Padding(4).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		hc.Focus(uint64(edID))
		// Programmatic SetSelection must NOT trigger reveal.
		st.SetSelection(CollapsedSelection(len(st.PeekText())))
		hc.Settle()
		if ctrl.Offset().Y != 0 {
			t.Fatalf("programmatic SetSelection must not reveal caret, got offset=%v", ctrl.Offset().Y)
		}
		// Programmatic SetText must NOT trigger reveal.
		st.SetText(makeNumberedLines(42))
		st.SetSelection(CollapsedSelection(len(st.PeekText())))
		hc.Settle()
		if ctrl.Offset().Y != 0 {
			t.Fatalf("programmatic SetText must not reveal caret, got offset=%v", ctrl.Offset().Y)
		}

		// User typing at bottom triggers caret reveal -> scrolls down so caret is visible.
		hc.SendText("Z")
		hc.Settle()
		if ctrl.Offset().Y <= 0 {
			t.Fatalf("typing off-screen caret did not reveal: offset=%v", ctrl.Offset().Y)
		}

		// Scroll back to top via wheel, then boundary no-op arrow key (Right at end) still reveals!
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 30, DeltaY: -50000})
		hc.Settle()
		if ctrl.Offset().Y != 0 {
			t.Fatalf("expected top offset=0, got %v", ctrl.Offset().Y)
		}
		hc.win.sendKey(KeyEvent{Key: KeyRight})
		hc.Settle()
		if ctrl.Offset().Y <= 0 {
			t.Fatalf("boundary key press at end did not reveal caret: offset=%v", ctrl.Offset().Y)
		}

		// 1) ADR-092 SendText -> SendWheel: SendText marks logical dirty so SendWheel flushes
		// the reveal first, then applies wheel DeltaY relative to that revealed offset.
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 30, DeltaY: -50000})
		hc.Settle()
		hc.SendText("!")
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 30, DeltaY: -20})
		hc.Settle()
		if ctrl.Offset().Y <= 0 || ctrl.Info().AtBottom() {
			t.Fatalf("ADR-092 SendText->SendWheel(-20) expected revealed then scrolled up 20px, got %+v", ctrl.Info())
		}

		// 2) Same unsettled batch dispatchWheelEvent at top boundary (DeltaY=-10) cancels pending reveal.
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 30, DeltaY: -50000})
		hc.Settle()
		hc.win.enqueueRevealEditableCaret(edID)
		hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		hc.win.dispatchWheelEvent(WheelEvent{Position: Point{X: 50, Y: 30}, Delta: Point{Y: -10}})
		hc.win.input.leaveInputDispatch()
		hc.Settle()
		if ctrl.Offset().Y != 0 {
			t.Fatalf("same-batch wheel at top boundary must cancel pending reveal, got offset=%v", ctrl.Offset().Y)
		}

		// Delete, Undo, Redo all reveal caret; duplicate reveals in one batch dedup to last.
		hc.win.sendKey(KeyEvent{Key: KeyBackspace})
		hc.win.sendKey(KeyEvent{Key: KeyBackspace})
		hc.Settle()
		if ctrl.Offset().Y <= 0 {
			t.Fatalf("Backspace did not reveal caret: offset=%v", ctrl.Offset().Y)
		}
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 30, DeltaY: -50000})
		hc.Settle()
		hc.win.sendKey(KeyEvent{Key: "z", Modifiers: modKey()})
		hc.Settle()
		if ctrl.Offset().Y <= 0 {
			t.Fatalf("Undo did not reveal caret: offset=%v", ctrl.Offset().Y)
		}

		// Affinity-only flip (sel unchanged) still triggers reveal.
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 30, DeltaY: -50000})
		hc.Settle()
		hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		hc.win.applyEditableSelectionMode(hc.win.pipeline.tree, edID, st.PeekSelection(), text.AffinityBefore, false, 0, true)
		hc.win.input.leaveInputDispatch()
		hc.Settle()
		if ctrl.Offset().Y <= 0 {
			t.Fatalf("affinity-only selection change did not reveal caret: offset=%v", ctrl.Offset().Y)
		}

		// Defensive guard coverage for invalid/closed reveal enqueue & cancel, and nil fonts in executeEditableCaretReveal.
		var nilWin *Window
		nilWin.enqueueRevealEditableCaret(edID)
		nilWin.cancelPendingEditableReveal(edID)
		hc.win.enqueueRevealEditableCaret(0)
		hc.win.cancelPendingEditableReveal(0)
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		savedFonts := hc.win.pipeline.fonts
		hc.win.pipeline.fonts = nil
		if changed := hc.win.pipeline.executeEditableCaretReveal(&presentRestartState{}, edNode); changed {
			hc.win.pipeline.fonts = savedFonts
			t.Fatal("executeEditableCaretReveal with nil fonts must return false")
		}
		hc.win.pipeline.fonts = savedFonts

		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("fifo_arbitration_and_focus_settlement_parity", func(t *testing.T) {
		st := NewTextFieldState(makeNumberedLines(40))
		ctrl := NewScrollController()
		otherScrollCtrl := NewScrollController()
		otherRef := NewRef()
		ovEdRef := NewRef()
		mode := "scroll_top_after"
		openModal := NewState(false)
		openOv := NewState(false)

		var hc *headlessCore
		hc = newEditableTestHC(Func(func(cx *Cx) Element {
			var kids []Element
			kids = append(kids,
				EditableText(EditableTextSpec{
					State:            st,
					LineLimits:       MultiLine(3, 4),
					ScrollController: ctrl,
					OnChange: func(cx *Cx, _ string) {
						switch mode {
						case "scroll_top_after":
							otherScrollCtrl.ScrollTo(cx, Point{Y: 10}, ScrollOptions{})
							ctrl.ScrollToTop(cx, ScrollOptions{})
						case "blur":
							cx.Blur()
						case "focus_other":
							otherRef.Focus(cx)
						case "focus_disabled":
							disID, _ := hc.win.pipeline.tree.lookupByID("dis_other")
							cx.Focus(disID)
						case "focus_ov_ref":
							openOv.Set(true)
							ovEdRef.Focus(cx)
						case "open_modal":
							openModal.Set(true)
						}
					},
				}).ID("ed").Style(NewStyle().Width(220).Height(80).Build()),
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: otherScrollCtrl,
					Child:      Div().Style(NewStyle().Width(40).Height(120).Build()),
				}).Style(NewStyle().Width(40).Height(30).Build()),
				Div().ID("other").Ref(otherRef).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
				Div().Disabled(true).Children(
					Div().ID("dis_other").Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
				),
			)
			if openOv.Get(cx) {
				kids = append(kids, Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 120},
					Content: func(*Cx) Element {
						return Div().Ref(ovEdRef).Focusable(true).Style(NewStyle().Width(40).Height(20).Build())
					},
				}))
			}
			if openModal.Get(cx) {
				kids = append(kids, Overlay(OverlaySpec{
					Modal:       true,
					FocusOnOpen: true,
					Content: func(*Cx) Element {
						return Div().ID("mbtn").Focusable(true).Style(NewStyle().Width(40).Height(20).Build())
					},
				}))
			}
			return Column(kids...)
		}), nil, 320, 260, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		hc.Focus(uint64(edID))
		st.SetSelection(CollapsedSelection(len(st.PeekText())))
		hc.Settle()

		// 1. Pre-consumed command + reveal + OnChange ScrollToTop (j < i) -> hits consumed[j] skip & supersedes earlier reveal.
		mode = "scroll_top_after"
		ctrl.enqueueCmd(hc.win.pipeline.tree.baseCx(), scrollCommand{kind: scrollCmdToY, offset: Point{Y: 10}}, ScrollOptions{}, "test")
		hc.SendText("A")
		hc.Settle()
		if ctrl.Offset().Y != 0 {
			t.Fatalf("OnChange ScrollToTop must supersede earlier reveal, got offset=%v", ctrl.Offset().Y)
		}

		// 2. Explicit ScrollToTop queued BEFORE key input (j > i) -> FIFO reveal wins after ScrollToTop.
		mode = "none"
		hc.SendWheel(corebridge.WheelInput{PositionX: 40, PositionY: 30, DeltaY: 50})
		hc.Settle()
		ctrl.enqueueCmd(hc.win.pipeline.tree.baseCx(), scrollCommand{kind: scrollCmdToTop}, ScrollOptions{}, "test")
		hc.SendText("B")
		hc.Settle()
		if ctrl.Offset().Y <= 0 {
			t.Fatalf("reveal queued after ScrollToTop must win in FIFO order, got offset=%v", ctrl.Offset().Y)
		}

		// 3. OnChange Blur -> settled focus != ed -> reveal dropped.
		hc.SendWheel(corebridge.WheelInput{PositionX: 40, PositionY: 30, DeltaY: -50000})
		hc.Settle()
		mode = "blur"
		hc.SendText("C")
		hc.Settle()
		if ctrl.Offset().Y != 0 || hc.FocusedNode() != 0 {
			t.Fatalf("OnChange Blur must drop reveal: off=%v focus=%d", ctrl.Offset().Y, hc.FocusedNode())
		}

		// 4. OnChange Focus(inheritedDisabled) -> focus stays on ed -> reveal executes!
		hc.Focus(uint64(edID))
		hc.Settle()
		mode = "focus_disabled"
		hc.SendText("D")
		hc.Settle()
		if ctrl.Offset().Y <= 0 || hc.FocusedNode() != uint64(edID) {
			t.Fatalf("Focus(disabled) must keep focus on ed and reveal: off=%v focus=%d", ctrl.Offset().Y, hc.FocusedNode())
		}

		// 5. OnChange Focus(otherRef) -> settled focus moves to other -> reveal dropped.
		hc.SendWheel(corebridge.WheelInput{PositionX: 40, PositionY: 30, DeltaY: -50000})
		hc.Settle()
		mode = "focus_other"
		hc.SendText("E")
		hc.Settle()
		if ctrl.Offset().Y != 0 {
			t.Fatalf("Focus(otherRef) must drop reveal, got off=%v", ctrl.Offset().Y)
		}

		// 6. OnChange opens overlay & FocusRef(ovEdRef) -> needLiveRefCommit resolves new overlay ref -> reveal dropped.
		hc.Focus(uint64(edID))
		hc.Settle()
		mode = "focus_ov_ref"
		hc.SendText("F")
		hc.Settle()
		if ctrl.Offset().Y != 0 || hc.FocusedNode() == uint64(edID) {
			t.Fatalf("FocusRef(newOverlayRef) must drop reveal: off=%v focus=%d", ctrl.Offset().Y, hc.FocusedNode())
		}

		// 7. OnChange opens FocusOnOpen modal -> focus stolen by modal -> reveal dropped.
		openOv.Set(false)
		hc.Settle()
		hc.Focus(uint64(edID))
		hc.Settle()
		mode = "open_modal"
		hc.SendText("G")
		hc.Settle()
		if ctrl.Offset().Y != 0 || hc.FocusedNode() == uint64(edID) {
			t.Fatalf("FocusOnOpen modal must drop reveal: off=%v focus=%d", ctrl.Offset().Y, hc.FocusedNode())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("same_frame_roving_anchor_trigger_ref_rebind_and_restore", func(t *testing.T) {
		// Exercise full resolveRef chain: roving ActiveRef, nested roving fallback, Overlay AnchorRef/TriggerRef,
		// RestoreFocus, and needLiveRefCommit hit & miss (0).
		st := NewTextFieldState(makeNumberedLines(35))
		ctrl := NewScrollController()
		activeRef := NewRef()
		anchorRef := NewRef()
		trigRef := NewRef()
		staleRef := NewRef()
		useSecond := NewState(false)
		hideEd := NewState(false)
		showPop := NewState(true)
		showNested := NewState(true)
		useActiveRef := NewState(true)
		var focusStale bool

		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			rebind := useSecond.Get(cx)
			rOpts := RovingOptions{Orientation: RovingHorizontal}
			if useActiveRef.Get(cx) {
				rOpts.ActiveRef = activeRef
			}
			var r1Ref, r2Ref *Ref
			if !rebind {
				r1Ref = activeRef
			} else {
				r2Ref = activeRef
			}
			var a1Ref, a2Ref *Ref
			if !rebind {
				a1Ref = anchorRef
			} else {
				a2Ref = anchorRef
			}
			var t1Ref, t2Ref *Ref
			if !rebind {
				t1Ref = trigRef
			} else {
				t2Ref = trigRef
			}
			var rowKids []Element
			if !hideEd.Get(cx) {
				rowKids = append(rowKids, EditableText(EditableTextSpec{
					State:            st,
					LineLimits:       MultiLine(3, 4),
					ScrollController: ctrl,
					OnChange: func(cx *Cx, _ string) {
						if focusStale {
							staleRef.Focus(cx)
						}
					},
				}).ID("ed").Ref(r1Ref).Style(NewStyle().Width(180).Height(70).Build()))
			}
			rowKids = append(rowKids, Div().ID("r2").Ref(r2Ref).Focusable(true).Style(NewStyle().Width(30).Height(20).Build()))
			if showNested.Get(cx) {
				rowKids = append(rowKids, RovingGroup(RovingOptions{Orientation: RovingVertical},
					Div().ID("sub_item").Focusable(true).Style(NewStyle().Width(30).Height(20).Build()),
				))
			}
			var rootKids []Element
			rootKids = append(rootKids,
				RovingGroup(rOpts, Row(rowKids...)),
				Div().ID("a1").Ref(a1Ref).Focusable(true).Style(NewStyle().Width(30).Height(20).Build()),
				Div().ID("a2").Ref(a2Ref).Focusable(true).Style(NewStyle().Width(30).Height(20).Build()),
				Div().ID("t1").Ref(t1Ref).Focusable(true).Style(NewStyle().Width(30).Height(20).Build()),
				Div().ID("t2").Ref(t2Ref).Focusable(true).Style(NewStyle().Width(30).Height(20).Build()),
			)
			if showPop.Get(cx) {
				rootKids = append(rootKids,
					Overlay(OverlaySpec{
						AnchorRef:    anchorRef,
						TriggerRef:   trigRef,
						RestoreFocus: true,
						FocusOnOpen:  true,
						Content: func(*Cx) Element {
							return Div().ID("pop_btn").Focusable(true).Style(NewStyle().Width(40).Height(20).Build())
						},
					}),
					Overlay(OverlaySpec{
						AnchorRef: anchorRef,
						Content: func(*Cx) Element {
							return Div().ID("anchor_only_btn").Focusable(true).Style(NewStyle().Width(40).Height(20).Build())
						},
					}),
				)
			}
			return Column(rootKids...)
		}), nil, 360, 260, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		// Focus ed, put caret at end, then rebind ActiveRef/AnchorRef/TriggerRef while closing popup -> RestoreFocus resolves new trigRef (t2) via resolveRef!
		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		hc.Focus(uint64(edID))
		st.SetSelection(CollapsedSelection(len(st.PeekText())))
		hc.Settle()

		// Focus staleRef (unbound) under Overlay slow path -> hits resolvePendingRef needLiveRefCommit miss returning 0, focus stays on ed -> reveal succeeds.
		focusStale = true
		useSecond.Set(true)
		hc.SendText("1")
		hc.Settle()
		focusStale = false
		if ctrl.Offset().Y <= 0 {
			t.Fatalf("unbound staleRef Focus must leave focus on ed and reveal, got off=%v", ctrl.Offset().Y)
		}

		// Focus popup button, then close popup + rebind trigRef in same frame while another editable queues reveal -> RestoreFocus wins.
		popID, _ := hc.win.pipeline.tree.lookupByID("pop_btn")
		hc.Focus(uint64(popID))
		hc.Settle()
		hc.SendWheel(corebridge.WheelInput{PositionX: 40, PositionY: 20, DeltaY: -50000})
		hc.Settle()
		hc.win.enqueueRevealEditableCaret(edID)
		showPop.Set(false)
		useSecond.Set(false)
		hc.Settle()
		t1ID, _ := hc.win.pipeline.tree.lookupByID("t1")
		if hc.FocusedNode() != uint64(t1ID) || ctrl.Offset().Y != 0 {
			t.Fatalf("RestoreFocus to rebound t1 mismatch: focus=%d want=%d off=%v", hc.FocusedNode(), t1ID, ctrl.Offset().Y)
		}

		// Test lost-focus recovery inside RovingGroup with ActiveRef removed (hits firstRovingSlotWithLookup & nested rovingStopWithLookup).
		showPop.Set(true)
		useActiveRef.Set(false)
		hc.Settle()
		hc.Focus(uint64(edID))
		hc.Settle()
		hc.win.enqueueRevealEditableCaret(edID)
		hideEd.Set(true)
		hc.Settle()
		if hc.FocusedNode() == 0 {
			t.Fatal("lost-focus recovery inside roving group must recover to surviving sibling")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("focus_settlement_deep_overlay_modal_and_nested_roving_paths", func(t *testing.T) {
		// Cover every upgraded resolveRef/workStack branch in focus.go & roving.go under L582 predictSettledFocus:
		// 1) Nested RovingGroup (firstRovingSlotWithLookup & rovingStopWithLookup directSub + resolveRef!=nil fallback)
		// 2) Overlay AnchorRef-only tab plan under resolveRef!=nil
		// 3) Inactive overlay (plan.count == 0 -> collectTabStops with roving group)
		// 4) Modal tab stops (collectModalTabStops), dual-modal close chain (collectClosedModalChainRestore),
		//    unrelated active modal clearing lost focus (computeFocusSettlement)
		// 5) Overlay own tab stops recovery & empty overlay fallback to RestoreFocus (recoverLostFocusInOverlay)
		// 6) Trigger inside RovingGroup disabled/unmounted fallback (resolveOverlayRestoreCandidate roving branches)
		// 7) Pointer-opened FocusOnOpen overlay with nested RovingGroup & child focus targets
		//    (selectOverlayReturnFocus pointerHandled, firstOverlayFocusTarget, firstOverlayDescendantFocusTarget, sortOverlayFocusStack)
		// 8) Same overlay swapping TriggerRef (syncAndPruneOverlayStack specChanged).
		st := NewTextFieldState(makeNumberedLines(30))
		ctrl := NewScrollController()
		trigA := NewRef()
		trigB := NewRef()
		anchorOnly := NewRef()
		cycRef1 := NewRef()
		cycRef2 := NewRef()
		cycInnerRovRef := NewRef()
		showInactiveOv := NewState(true)
		showAnchorOv := NewState(false)
		showCycleOvs := NewState(false)
		showEmptyFocusOv := NewState(false)
		showNoFocusModal := NewState(false)
		showModal1 := NewState(false)
		showModal2 := NewState(false)
		hideModal2Btn1 := NewState(false)
		showPopA := NewState(false)
		showPopB := NewState(false)
		useTrigB := NewState(false)
		disableTrigA := NewState(false)
		hideTrigA := NewState(false)
		hidePopItem1 := NewState(false)
		hidePopItem2 := NewState(false)
		hideMainFocused := NewState(false)
		popFocusRovingRoot := NewState(false)

		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			var kids []Element
			kids = append(kids,
				EditableText(EditableTextSpec{
					State:            st,
					LineLimits:       MultiLine(3, 4),
					ScrollController: ctrl,
				}).ID("ed").Style(NewStyle().Width(180).Height(70).Build()),
				Div().ID("anchor_host").Ref(anchorOnly).Style(NewStyle().Width(20).Height(10).Build()),
			)
			var mainSlot []Element
			if !hideMainFocused.Get(cx) {
				mainSlot = append(mainSlot, Div().ID("main_btn").Focusable(true).Style(NewStyle().Width(40).Height(20).Build()))
			}
			kids = append(kids, Column(mainSlot...))
			// Outer RovingGroup with nested RovingGroup and trigger items.
			var trigRow []Element
			if !hideTrigA.Get(cx) {
				trigRow = append(trigRow, Div().Key("trigA").ID("trigA").Ref(trigA).Focusable(true).Disabled(disableTrigA.Get(cx)).
					OnClick(func(*Cx) { showPopA.Set(true); showPopB.Set(true) }).
					Style(NewStyle().Width(40).Height(20).Build()))
			}
			trigRow = append(trigRow,
				Div().Key("nested_rov").Child(
					RovingGroup(RovingOptions{Orientation: RovingVertical},
						Column(
							Div().ID("nested_slot").Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
						),
					),
				),
				Div().Key("trigB").ID("trigB").Ref(trigB).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
			)
			kids = append(kids, RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(trigRow...)))

			if showInactiveOv.Get(cx) {
				// Disabled overlay host is registered in t.overlays but !isOverlayInteractive -> plan.count == 0.
				kids = append(kids, Div().Disabled(true).Child(Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(20).Height(20).Build())
					},
				})))
			}
			if showAnchorOv.Get(cx) {
				kids = append(kids, Overlay(OverlaySpec{
					AnchorRef: anchorOnly, // no TriggerRef -> hits resolveOverlayTabAnchorNodeWithLookup
					Content: func(*Cx) Element {
						return Div().ID("anch_ov_btn").Focusable(true).Style(NewStyle().Width(30).Height(20).Build())
					},
				}))
			}
			if showCycleOvs.Get(cx) {
				// cyc0 targets nested roving inside cyc1; cyc1 <-> cyc2 form a cycle -> Pass 2 emits cycle (1,2) then fallback emits cyc0 (L298).
				kids = append(kids,
					Overlay(OverlaySpec{
						TriggerRef: cycInnerRovRef,
						Position:   &Point{X: 10, Y: 170},
						Content: func(*Cx) Element {
							return Div().ID("cyc0_btn").Focusable(true).Style(NewStyle().Width(30).Height(20).Build())
						},
					}),
					Overlay(OverlaySpec{
						TriggerRef: cycRef2,
						Position:   &Point{X: 10, Y: 140},
						Content: func(*Cx) Element {
							return Column(
								Div().ID("cyc1_btn").Ref(cycRef1).Focusable(true).Style(NewStyle().Width(30).Height(20).Build()),
								RovingGroup(RovingOptions{Orientation: RovingHorizontal},
									RovingGroup(RovingOptions{Orientation: RovingVertical},
										Div().ID("cyc1_inner").Ref(cycInnerRovRef).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()),
									),
								),
							)
						},
					}),
					Overlay(OverlaySpec{
						TriggerRef: cycRef1,
						Position:   &Point{X: 60, Y: 140},
						Content: func(*Cx) Element {
							return Div().ID("cyc2_btn").Ref(cycRef2).Focusable(true).Style(NewStyle().Width(30).Height(20).Build())
						},
					}),
				)
			}
			if showEmptyFocusOv.Get(cx) {
				// FocusOnOpen overlay containing only a roving group with no enabled slots -> hits firstOverlayDescendantFocusTarget return 0 & enterNewOverlaysOnCommit fallback.
				kids = append(kids, Overlay(OverlaySpec{
					FocusOnOpen: true,
					Position:    &Point{X: 120, Y: 140},
					Content: func(*Cx) Element {
						return Column(
							RovingGroup(RovingOptions{Orientation: RovingHorizontal},
								Div().Disabled(true).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()),
							),
						)
					},
				}))
			}
			if showNoFocusModal.Get(cx) {
				kids = append(kids, Overlay(OverlaySpec{
					Modal:       true,
					FocusOnOpen: false,
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(30).Height(20).Build())
					},
				}))
			}
			if showPopA.Get(cx) {
				tRef := trigA
				if useTrigB.Get(cx) {
					tRef = trigB
				}
				kids = append(kids, Overlay(OverlaySpec{
					TriggerRef:   tRef,
					FocusOnOpen:  true,
					RestoreFocus: true,
					Position:     &Point{X: 20, Y: 100},
					Content: func(cx *Cx) Element {
						if popFocusRovingRoot.Get(cx) {
							return RovingGroup(RovingOptions{Orientation: RovingHorizontal},
								Row(Div().ID("pop_rov_root").Focusable(true).Style(NewStyle().Width(30).Height(20).Build())),
							)
						}
						var popKids []Element
						if !hidePopItem1.Get(cx) {
							popKids = append(popKids, RovingGroup(RovingOptions{Orientation: RovingHorizontal},
								Row(Div().ID("pop_item1").Focusable(true).Style(NewStyle().Width(30).Height(20).Build())),
							))
						}
						if !hidePopItem2.Get(cx) {
							popKids = append(popKids, Div().ID("pop_item2").Focusable(true).Style(NewStyle().Width(30).Height(20).Build()))
						}
						return Column(popKids...)
					},
				}))
			}
			if showPopB.Get(cx) {
				kids = append(kids, Overlay(OverlaySpec{
					Position:     &Point{X: 80, Y: 100},
					FocusOnOpen:  true,
					RestoreFocus: true,
					Content: func(*Cx) Element {
						return Column(Div().Child(Div().ID("popB_btn").Focusable(true).Style(NewStyle().Width(30).Height(20).Build())))
					},
				}))
			}
			if showModal1.Get(cx) {
				kids = append(kids, Overlay(OverlaySpec{
					Modal:        true,
					FocusOnOpen:  true,
					RestoreFocus: true,
					Content: func(*Cx) Element {
						return Column(Div().ID("m1_btn").Focusable(true).Style(NewStyle().Width(30).Height(20).Build()))
					},
				}))
			}
			if showModal2.Get(cx) {
				kids = append(kids, Overlay(OverlaySpec{
					Modal:        true,
					FocusOnOpen:  true,
					RestoreFocus: true,
					Content: func(cx *Cx) Element {
						var m2Kids []Element
						if !hideModal2Btn1.Get(cx) {
							m2Kids = append(m2Kids, Div().ID("m2_btn1").Focusable(true).Style(NewStyle().Width(30).Height(20).Build()))
						}
						m2Kids = append(m2Kids, Div().ID("m2_btn2").Focusable(true).Style(NewStyle().Width(30).Height(20).Build()))
						return Column(m2Kids...)
					},
				}))
			}
			return Column(kids...)
		}), nil, 360, 260, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		mainBtnID, _ := hc.win.pipeline.tree.lookupByID("main_btn")
		nestedID, _ := hc.win.pipeline.tree.lookupByID("nested_slot")
		// Put caret off-screen at document end so any reveal settled onto ed produces ctrl.Offset().Y > 0,
		// while focus settled onto any other node or 0 must keep ctrl.Offset().Y == 0.
		st.SetSelection(CollapsedSelection(len(st.PeekText())))
		hc.Settle()
		if ctrl.Offset().Y != 0 {
			t.Fatalf("setup expected offset 0, got %v", ctrl.Offset().Y)
		}

		// A. Lost focus on main_btn with inactive overlay (plan.count == 0 -> collectTabStops + rovingStopWithLookup
		//    with lastFocused inside nested RovingGroup -> directSub != nil, plus resolveRef != nil fallback).
		hc.Focus(uint64(nestedID))
		hc.Settle()
		hc.Focus(uint64(mainBtnID))
		hc.Settle()
		hc.win.enqueueRevealEditableCaret(edID)
		hideMainFocused.Set(true)
		hc.Settle()
		nestedID, _ = hc.win.pipeline.tree.lookupByID("nested_slot")
		if hc.FocusedNode() != uint64(nestedID) || ctrl.Offset().Y != 0 {
			t.Fatalf("A: expected focus on nested_slot(%d) and offset 0, got focus=%d off=%v", nestedID, hc.FocusedNode(), ctrl.Offset().Y)
		}
		hideMainFocused.Set(false)
		hc.Settle()

		// B. Same with anchor-only overlay active (hits buildOverlayTabPlan resolveOverlayTabAnchorNodeWithLookup)
		//    and outer roving group having no lastFocused (hits firstRovingSlotWithLookup nested subgroup & resolveRef!=nil).
		showAnchorOv.Set(true)
		hc.Settle()
		mainBtnID, _ = hc.win.pipeline.tree.lookupByID("main_btn")
		hc.Focus(uint64(mainBtnID))
		hc.Settle()
		// Clear outer roving lastFocused so rovingStopWithLookup falls through to firstRovingSlotWithLookup(resolveRef!=nil).
		nestedID, _ = hc.win.pipeline.tree.lookupByID("nested_slot")
		nestedNode := hc.win.pipeline.tree.arena.resolve(nestedID)
		for p := nestedNode.parentPtr; p != nil; p = p.parentPtr {
			if p.cold != nil && p.cold.roving != nil {
				p.cold.roving.lastFocused = 0
			}
		}
		// Disable trigA temporarily so firstRovingSlotWithLookup enters nested_slot subgroup!
		disableTrigA.Set(true)
		hc.win.enqueueRevealEditableCaret(edID)
		hideMainFocused.Set(true)
		hc.Settle()
		nestedID, _ = hc.win.pipeline.tree.lookupByID("nested_slot")
		if hc.FocusedNode() != uint64(nestedID) || ctrl.Offset().Y != 0 {
			t.Fatalf("B: expected focus on nested_slot(%d) and offset 0, got focus=%d off=%v", nestedID, hc.FocusedNode(), ctrl.Offset().Y)
		}
		disableTrigA.Set(false)
		hideMainFocused.Set(false)
		showAnchorOv.Set(false)
		hc.Settle()

		// C. Pointer click on trigA opens BOTH popA & popB in one frame -> hits pointerHandled selectOverlayReturnFocus,
		//    sortOverlayFocusStack, firstOverlayFocusTarget, firstOverlayDescendantFocusTarget (with roving & child).
		trigAID, _ := hc.win.pipeline.tree.lookupByID("trigA")
		tb := hc.win.pipeline.tree.arena.resolve(trigAID).bounds
		pt := Point{X: tb.X + 5, Y: tb.Y + 5}
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: pt})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: pt})
		hc.win.enqueueRevealEditableCaret(edID)
		hc.Settle()
		popBID, _ := hc.win.pipeline.tree.lookupByID("popB_btn")
		if hc.FocusedNode() != uint64(popBID) || ctrl.Offset().Y != 0 {
			t.Fatalf("C: expected focus on top FocusOnOpen popB_btn(%d) and offset 0, got focus=%d off=%v", popBID, hc.FocusedNode(), ctrl.Offset().Y)
		}

		// D. While popA stays open, swap its TriggerRef (specChanged=true); close popB -> RestoreFocus returns to trigA.
		showPopB.Set(false)
		useTrigB.Set(true)
		hc.win.enqueueRevealEditableCaret(edID)
		hc.Settle()
		trigAID, _ = hc.win.pipeline.tree.lookupByID("trigA")
		if hc.FocusedNode() != uint64(trigAID) || ctrl.Offset().Y != 0 {
			t.Fatalf("D: expected popB RestoreFocus on trigA(%d) and offset 0, got focus=%d off=%v", trigAID, hc.FocusedNode(), ctrl.Offset().Y)
		}

		// E. Inside popA: focus pop_item1, hide pop_item1 -> recoverLostFocusInOverlay hits collectOverlayOwnTabStops -> pop_item2;
		//    then hide pop_item2 too -> empty overlay falls back to findOverlayFocusEntryIn + resolveOverlayRestoreCandidate -> trigB!
		pop1ID, _ := hc.win.pipeline.tree.lookupByID("pop_item1")
		hc.Focus(uint64(pop1ID))
		hc.Settle()
		hc.win.enqueueRevealEditableCaret(edID)
		hidePopItem1.Set(true)
		hc.Settle()
		pop2ID, _ := hc.win.pipeline.tree.lookupByID("pop_item2")
		if hc.FocusedNode() != uint64(pop2ID) || ctrl.Offset().Y != 0 {
			t.Fatalf("E1: expected focus on pop_item2(%d) and offset 0, got focus=%d off=%v", pop2ID, hc.FocusedNode(), ctrl.Offset().Y)
		}
		hc.win.enqueueRevealEditableCaret(edID)
		hidePopItem2.Set(true)
		hc.Settle()
		trigBID, _ := hc.win.pipeline.tree.lookupByID("trigB")
		if hc.FocusedNode() != uint64(trigBID) || ctrl.Offset().Y != 0 {
			t.Fatalf("E2: expected empty popA fallback focus on rebound trigB(%d) and offset 0, got focus=%d off=%v", trigBID, hc.FocusedNode(), ctrl.Offset().Y)
		}

		// F. Reset popA with trigA, focus popA, disable trigA (rovingTabOwner(trig) branch) then close popA;
		//    reopen popA with popFocusRovingRoot=true (hits rovingTabOwner(visRoot)), hide trigA (triggerRovingGroup branch) and close popA!
		showPopA.Set(false)
		useTrigB.Set(false)
		hidePopItem1.Set(false)
		hidePopItem2.Set(false)
		hc.Settle()
		showPopA.Set(true)
		hc.Settle()
		pop1ID, _ = hc.win.pipeline.tree.lookupByID("pop_item1")
		if hc.FocusedNode() != uint64(pop1ID) {
			t.Fatalf("F0: expected popA FocusOnOpen on pop_item1(%d), got %d", pop1ID, hc.FocusedNode())
		}
		disableTrigA.Set(true)
		showPopA.Set(false)
		hc.win.enqueueRevealEditableCaret(edID)
		hc.Settle()
		trigBID, _ = hc.win.pipeline.tree.lookupByID("trigB")
		if hc.FocusedNode() != uint64(trigBID) || ctrl.Offset().Y != 0 {
			t.Fatalf("F1: expected disabled trigA roving restore onto trigB(%d) and offset 0, got focus=%d off=%v", trigBID, hc.FocusedNode(), ctrl.Offset().Y)
		}
		disableTrigA.Set(false)
		popFocusRovingRoot.Set(true)
		showPopA.Set(true)
		hc.Settle()
		popRovID, _ := hc.win.pipeline.tree.lookupByID("pop_rov_root")
		if hc.FocusedNode() != uint64(popRovID) {
			t.Fatalf("F2: expected popA roving-root FocusOnOpen on pop_rov_root(%d), got %d", popRovID, hc.FocusedNode())
		}
		hideTrigA.Set(true)
		showPopA.Set(false)
		hc.win.enqueueRevealEditableCaret(edID)
		hc.Settle()
		trigBID, _ = hc.win.pipeline.tree.lookupByID("trigB")
		if hc.FocusedNode() != uint64(trigBID) || ctrl.Offset().Y != 0 {
			t.Fatalf("F3: expected hidden trigA triggerRovingGroup restore onto trigB(%d) and offset 0, got focus=%d off=%v", trigBID, hc.FocusedNode(), ctrl.Offset().Y)
		}
		hideTrigA.Set(false)
		popFocusRovingRoot.Set(false)
		hc.Settle()

		// F4. Positive control: closing popB when returnFocus is ed settles focus onto ed -> reveal scrolls ctrl.Offset().Y > 0!
		hc.Focus(uint64(edID))
		hc.Settle()
		showPopB.Set(true)
		hc.Settle()
		showPopB.Set(false)
		hc.win.enqueueRevealEditableCaret(edID)
		hc.Settle()
		if hc.FocusedNode() != uint64(edID) || ctrl.Offset().Y <= 0 {
			t.Fatalf("F4: RestoreFocus returning to ed(%d) must execute caret reveal: focus=%d off=%v", edID, hc.FocusedNode(), ctrl.Offset().Y)
		}
		// Reset scroll to 0 for remaining assertions.
		hc.SendWheel(corebridge.WheelInput{PositionX: 40, PositionY: 30, DeltaY: -50000})
		hc.Settle()
		if ctrl.Offset().Y != 0 {
			t.Fatalf("reset wheel expected offset 0, got %v", ctrl.Offset().Y)
		}

		// G. Dual modals M1 -> M2:
		//    1) Open M1 -> M2, hide m2_btn1 while focused -> hits collectModalTabStops -> m2_btn2;
		//    2) Close M2 + M1 together -> hits collectClosedModalChainRestore & inheritedFallback -> main_btn;
		//    3) Blur inside M1 then close M1 -> stays 0.
		mainBtnID, _ = hc.win.pipeline.tree.lookupByID("main_btn")
		hc.Focus(uint64(mainBtnID))
		hc.Settle()
		showModal1.Set(true)
		hc.Settle()
		m1ID, _ := hc.win.pipeline.tree.lookupByID("m1_btn")
		if hc.FocusedNode() != uint64(m1ID) {
			t.Fatalf("G0: expected M1 focus on m1_btn(%d), got %d", m1ID, hc.FocusedNode())
		}
		showModal2.Set(true)
		hc.Settle()
		m2b1, _ := hc.win.pipeline.tree.lookupByID("m2_btn1")
		hc.Focus(uint64(m2b1))
		hc.Settle()
		hc.win.enqueueRevealEditableCaret(edID)
		hideModal2Btn1.Set(true)
		hc.Settle()
		m2b2, _ := hc.win.pipeline.tree.lookupByID("m2_btn2")
		if hc.FocusedNode() != uint64(m2b2) || ctrl.Offset().Y != 0 {
			t.Fatalf("G1: expected modal tab stop recovery onto m2_btn2(%d) and offset 0, got focus=%d off=%v", m2b2, hc.FocusedNode(), ctrl.Offset().Y)
		}
		// Close M2 + M1 chain -> restores focus back to main_btn.
		hc.win.enqueueRevealEditableCaret(edID)
		showModal2.Set(false)
		showModal1.Set(false)
		hc.Settle()
		mainBtnID, _ = hc.win.pipeline.tree.lookupByID("main_btn")
		if hc.FocusedNode() != uint64(mainBtnID) || ctrl.Offset().Y != 0 {
			t.Fatalf("G2: expected dual-modal chain restore onto main_btn(%d) and offset 0, got focus=%d off=%v", mainBtnID, hc.FocusedNode(), ctrl.Offset().Y)
		}

		// Clear focus to 0 inside M1 then close M1 -> prevActiveModalID restores focus to main_btn, reveal dropped.
		hideModal2Btn1.Set(false)
		showModal1.Set(true)
		hc.Settle()
		hc.Blur()
		hc.Settle()
		hc.win.enqueueRevealEditableCaret(edID)
		showModal1.Set(false)
		hc.Settle()
		mainBtnID, _ = hc.win.pipeline.tree.lookupByID("main_btn")
		if hc.FocusedNode() != uint64(mainBtnID) || ctrl.Offset().Y != 0 {
			t.Fatalf("G3: expected prevActiveModalID restore to main_btn(%d) and offset 0 after closing blurred M1, got focus=%d off=%v", mainBtnID, hc.FocusedNode(), ctrl.Offset().Y)
		}

		// H. Cycle-hosted overlays (Pass 2 of emitRemainingPlanOverlays).
		showCycleOvs.Set(true)
		hc.Settle()
		// Also directly verify Pass 2 defensive fallback when an entry's insertAfter node is unreachable from its host overlay traversal.
		if ovs := hc.win.pipeline.tree.overlays; len(ovs) >= 3 {
			ov0 := hc.win.pipeline.tree.arena.resolve(ovs[len(ovs)-3])
			ov1 := hc.win.pipeline.tree.arena.resolve(ovs[len(ovs)-2])
			ov2 := hc.win.pipeline.tree.arena.resolve(ovs[len(ovs)-1])
			var plan overlayTabPlan
			plan.count = 3
			plan.entries[0] = overlayTabPlanEntry{ovID: ov0.id, ovNode: ov0, insertAfter: NodeID(999999), insertAfterHostOverlay: ov1.id}
			plan.entries[1] = overlayTabPlanEntry{ovID: ov1.id, ovNode: ov1, insertAfter: NodeID(999998), insertAfterHostOverlay: ov2.id}
			plan.entries[2] = overlayTabPlanEntry{ovID: ov2.id, ovNode: ov2, insertAfter: NodeID(999997), insertAfterHostOverlay: ov1.id}
			gotStops := emitRemainingPlanOverlays(hc.win.pipeline.tree, &plan, nil, nil)
			if !plan.entries[0].emitted || !plan.entries[1].emitted || !plan.entries[2].emitted || len(gotStops) == 0 {
				t.Fatalf("emitRemainingPlanOverlays Pass 2 fallback must emit all overlays: e0=%v e1=%v e2=%v stops=%v",
					plan.entries[0].emitted, plan.entries[1].emitted, plan.entries[2].emitted, gotStops)
			}
		}
		mainBtnID, _ = hc.win.pipeline.tree.lookupByID("main_btn")
		hc.Focus(uint64(mainBtnID))
		hc.Settle()
		hc.win.enqueueRevealEditableCaret(edID)
		hideMainFocused.Set(true)
		hc.Settle()
		trigBID, _ = hc.win.pipeline.tree.lookupByID("trigB")
		if hc.FocusedNode() != uint64(trigBID) || ctrl.Offset().Y != 0 {
			t.Fatalf("H: expected focus on roving active trigB(%d) and offset 0, got focus=%d off=%v", trigBID, hc.FocusedNode(), ctrl.Offset().Y)
		}
		hideMainFocused.Set(false)
		showCycleOvs.Set(false)
		hc.Settle()

		// I. FocusOnOpen overlay with disabled-only RovingGroup (firstOverlayDescendantFocusTarget return 0 & enterNewOverlaysOnCommit fallback).
		hc.win.enqueueRevealEditableCaret(edID)
		showEmptyFocusOv.Set(true)
		hc.Settle()
		if hc.FocusedNode() != uint64(trigBID) || ctrl.Offset().Y != 0 {
			t.Fatalf("I: empty FocusOnOpen overlay must leave focus on trigB(%d) and offset 0, got focus=%d off=%v", trigBID, hc.FocusedNode(), ctrl.Offset().Y)
		}
		showEmptyFocusOv.Set(false)
		hc.Settle()

		// J. Unrelated activeModalID (FocusOnOpen: false) opens while main_btn disappears -> Step 5 else clears focus to 0.
		mainBtnID, _ = hc.win.pipeline.tree.lookupByID("main_btn")
		hc.Focus(uint64(mainBtnID))
		hc.Settle()
		hc.win.enqueueRevealEditableCaret(edID)
		hideMainFocused.Set(true)
		showNoFocusModal.Set(true)
		hc.Settle()
		if hc.FocusedNode() != 0 || ctrl.Offset().Y != 0 {
			t.Fatalf("J: unrelated activeModalID with lost focus must clear focus to 0 and offset 0, got focus=%d off=%v", hc.FocusedNode(), ctrl.Offset().Y)
		}
		showNoFocusModal.Set(false)
		hideMainFocused.Set(false)
		hc.Settle()

		// Guard nil Window on settleFocusOnCommit.
		(*Window)(nil).settleFocusOnCommit(nil, false, 0)

		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("paint_restart_bidirectional_rollback_and_reapply", func(t *testing.T) {
		// Direction 1: Round 1 temp FocusOnOpen overlay rejects reveal -> paint panic triggers errOverlayTopologyRestart
		// closing temp overlay -> Round 2 focus returns to ed -> reveal executes!
		stA := NewTextFieldState(makeNumberedLines(40))
		ctrlA := NewScrollController()
		boomA := NewState(false)
		hcA := newEditableTestHC(Func(func(cx *Cx) Element {
			shouldBoom := boomA.Get(cx)
			return Column(
				EditableText(EditableTextSpec{
					State:            stA,
					LineLimits:       MultiLine(3, 4),
					ScrollController: ctrlA,
					OnChange: func(*Cx, string) {
						boomA.Set(true)
					},
				}).ID("edA").Style(NewStyle().Width(200).Height(80).Build()),
				ErrorBoundary(
					func(*Cx) Element {
						var kids []Element
						if shouldBoom {
							kids = append(kids, Overlay(OverlaySpec{
								FocusOnOpen: true,
								Position:    &Point{X: 10, Y: 100},
								Content: func(*Cx) Element {
									return Div().ID("tmp_ov").Focusable(true).Style(NewStyle().Width(40).Height(20).Build())
								},
							}))
						}
						kids = append(kids, Canvas(func(_ *Painter) {
							if shouldBoom {
								panic("paint-boom-A")
							}
						}).Style(NewStyle().Width(20).Height(20).Build()))
						return Column(kids...)
					},
					func(error, func()) Element {
						return Div().ID("fbA").Style(NewStyle().Width(20).Height(20).Build())
					},
				),
			)
		}), nil, 300, 220, 1, LayoutDirectionLeftToRight, true)
		defer hcA.Close()

		edAID, _ := hcA.win.pipeline.tree.lookupByID("edA")
		hcA.Focus(uint64(edAID))
		stA.SetSelection(CollapsedSelection(len(stA.PeekText())))
		hcA.Settle()
		hcA.SendText("X")
		hcA.Settle()
		if ctrlA.Offset().Y <= 0 {
			t.Fatalf("Direction 1 restart must un-reject reveal and scroll caret into view, got off=%v", ctrlA.Offset().Y)
		}
		if err := hcA.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}

		// Direction 2 (both main-tree and overlay-hosted editable): Round 1 reveal mutates offset ->
		// paint panic spawns FocusOnOpen modal via ErrorBoundary fallback -> errOverlayTopologyRestart
		// rolls back offset/consumed/droppedReveal/ovDirty symmetrically on main & Oracle!
		for _, inOverlay := range []bool{false, true} {
			stB := NewTextFieldState(makeNumberedLines(40))
			ctrlB := NewScrollController()
			boomB := NewState(false)
			hcB := newEditableTestHC(Func(func(cx *Cx) Element {
				shouldBoom := boomB.Get(cx)
				editor := EditableText(EditableTextSpec{
					State:            stB,
					LineLimits:       MultiLine(3, 4),
					ScrollController: ctrlB,
					OnChange: func(*Cx, string) {
						boomB.Set(true)
					},
				}).ID("edB").Style(NewStyle().Width(200).Height(80).Build())

				var host Element = editor
				if inOverlay {
					host = Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10},
						Content:  func(*Cx) Element { return editor },
					})
				}
				return Column(
					host,
					ErrorBoundary(
						func(*Cx) Element {
							return Canvas(func(_ *Painter) {
								if shouldBoom {
									panic("paint-boom-B")
								}
							}).Style(NewStyle().Width(20).Height(20).Build())
						},
						func(error, func()) Element {
							return Overlay(OverlaySpec{
								Modal:       true,
								FocusOnOpen: true,
								Content: func(*Cx) Element {
									return Div().ID("modal_btn").Focusable(true).Style(NewStyle().Width(40).Height(20).Build())
								},
							})
						},
					),
				)
			}), nil, 320, 240, 1, LayoutDirectionLeftToRight, true)

			edBID, _ := hcB.win.pipeline.tree.lookupByID("edB")
			hcB.Focus(uint64(edBID))
			stB.SetSelection(CollapsedSelection(len(stB.PeekText())))
			hcB.Settle()
			hcB.SendText("Y")
			hcB.Settle()
			if ctrlB.Offset().Y != 0 {
				hcB.Close()
				t.Fatalf("inOverlay=%v: Direction 2 restart must rollback reveal offset to 0, got %v", inOverlay, ctrlB.Offset().Y)
			}
			modalBtnID, _ := hcB.win.pipeline.tree.lookupByID("modal_btn")
			if hcB.FocusedNode() != uint64(modalBtnID) {
				hcB.Close()
				t.Fatalf("inOverlay=%v: expected modal focus %d, got %d", inOverlay, modalBtnID, hcB.FocusedNode())
			}
			if inOverlay {
				ovHost := enclosingOverlay(hcB.win.pipeline.tree.arena.resolve(edBID))
				if ov := ovHost.overlayCold(); ov.ovDirty != 0 {
					hcB.Close()
					t.Fatalf("inOverlay=true: residual ovDirty=%v after restart rollback", ov.ovDirty)
				}
			}
			if err := hcB.VerifyIncremental(); err != nil {
				hcB.Close()
				t.Fatal(err)
			}
			hcB.Close()
		}

		// Direction 2b: ErrorBoundary fallback unmounts the editable that revealed in Round 1 ->
		// rollback skips dead node cleanly without panic and Oracle stays clean.
		stDead := NewTextFieldState(makeNumberedLines(40))
		ctrlDead := NewScrollController()
		boomDead := NewState(false)
		hcDead := newEditableTestHC(Func(func(cx *Cx) Element {
			shouldBoom := boomDead.Get(cx)
			return ErrorBoundary(
				func(*Cx) Element {
					return Column(
						EditableText(EditableTextSpec{
							State:            stDead,
							LineLimits:       MultiLine(3, 4),
							ScrollController: ctrlDead,
							OnChange: func(*Cx, string) {
								boomDead.Set(true)
							},
						}).ID("edDead").Style(NewStyle().Width(200).Height(80).Build()),
						Canvas(func(_ *Painter) {
							if shouldBoom {
								panic("paint-boom-dead")
							}
						}).Style(NewStyle().Width(20).Height(20).Build()),
					)
				},
				func(error, func()) Element {
					return Overlay(OverlaySpec{
						Modal:       true,
						FocusOnOpen: true,
						Content: func(*Cx) Element {
							return Div().ID("dead_fb").Focusable(true).Style(NewStyle().Width(40).Height(20).Build())
						},
					})
				},
			)
		}), nil, 300, 220, 1, LayoutDirectionLeftToRight, true)
		defer hcDead.Close()
		edDeadID, _ := hcDead.win.pipeline.tree.lookupByID("edDead")
		hcDead.Focus(uint64(edDeadID))
		stDead.SetSelection(CollapsedSelection(len(stDead.PeekText())))
		hcDead.Settle()
		hcDead.SendText("K")
		hcDead.Settle()
		if err := hcDead.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("hidden_inactive_overlay_pure_reveal_and_short_viewport", func(t *testing.T) {
		// Hidden window queues reveal and commits frame -> show() displays caret in view (no w.hidden gate).
		stHid := NewTextFieldState(makeNumberedLines(35))
		ctrlHid := NewScrollController()
		hcHid := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:            stHid,
				LineLimits:       MultiLine(3, 4),
				ScrollController: ctrlHid,
			}).ID("hed").Style(NewStyle().Width(200).Height(80).Build())
		}), nil, 280, 200, 1, LayoutDirectionLeftToRight, true)
		defer hcHid.Close()
		hedID, _ := hcHid.win.pipeline.tree.lookupByID("hed")
		hcHid.Focus(uint64(hedID))
		stHid.SetSelection(CollapsedSelection(len(stHid.PeekText())))
		hcHid.Settle()
		hcHid.win.hide()
		hcHid.win.enqueueRevealEditableCaret(hedID)
		hcHid.Frame()
		hcHid.win.show()
		hcHid.Settle()
		if ctrlHid.Offset().Y <= 0 {
			t.Fatalf("hidden-window reveal was dropped, offset=%v", ctrlHid.Offset().Y)
		}

		// Inactive window commits reveal, then activating window keeps caret visible.
		hcHid.SendWheel(corebridge.WheelInput{PositionX: 40, PositionY: 30, DeltaY: -50000})
		hcHid.Settle()
		hcHid.SetWindowActive(false)
		hcHid.Settle()
		hcHid.win.enqueueRevealEditableCaret(hedID)
		hcHid.Frame()
		hcHid.SetWindowActive(true)
		hcHid.Settle()
		if ctrlHid.Offset().Y <= 0 {
			t.Fatalf("inactive-window reveal was dropped, offset=%v", ctrlHid.Offset().Y)
		}

		// Overlay-hosted editable pure reveal (root.dirty == 0) triggers repaint, settles !hasFrameWork & ovDirty==0.
		stOv := NewTextFieldState(makeNumberedLines(35))
		ctrlOv := NewScrollController()
		hcOv := newEditableTestHC(Func(func(*Cx) Element {
			return Column(
				Div().Style(NewStyle().Width(40).Height(20).Build()),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return EditableText(EditableTextSpec{
							State:            stOv,
							LineLimits:       MultiLine(3, 4),
							ScrollController: ctrlOv,
						}).ID("ov_ed").Style(NewStyle().Width(200).Height(80).Build())
					},
				}),
			)
		}), nil, 300, 220, 1, LayoutDirectionLeftToRight, true)
		defer hcOv.Close()
		ovEdID, _ := hcOv.win.pipeline.tree.lookupByID("ov_ed")
		ovHost := enclosingOverlay(hcOv.win.pipeline.tree.arena.resolve(ovEdID))
		hcOv.Focus(uint64(ovEdID))
		stOv.SetSelection(CollapsedSelection(len(stOv.PeekText())))
		hcOv.Settle()
		paintsBefore := hcOv.Counters().Paints
		hcOv.win.enqueueRevealEditableCaret(ovEdID)
		hcOv.Settle()
		if ctrlOv.Offset().Y <= 0 {
			t.Fatalf("overlay pure reveal did not scroll, offset=%v", ctrlOv.Offset().Y)
		}
		if hcOv.Counters().Paints <= paintsBefore {
			t.Fatal("overlay pure reveal must trigger repaint")
		}
		if ov := ovHost.overlayCold(); ov.ovDirty != 0 {
			t.Fatalf("overlay pure reveal left residual ovDirty=%v", ov.ovDirty)
		}
		if hcOv.win.pipeline.hasFrameWork() {
			t.Fatal("overlay pure reveal left unsettled frame work")
		}
		if err := hcOv.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}

		// Empty text reveal + computeEditableCaretRevealY edge cases (maxY<=minY, large-padding short box up/down, ultra-short viewport monotonic top-align).
		stEmp := NewTextFieldState("")
		hcEmp := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stEmp,
				LineLimits: MultiLine(2, 2),
			}).ID("emp_rev").Style(NewStyle().Width(120).Height(40).Build())
		}), nil, 200, 120, 1, LayoutDirectionLeftToRight, true)
		defer hcEmp.Close()
		empID, _ := hcEmp.win.pipeline.tree.lookupByID("emp_rev")
		hcEmp.Focus(uint64(empID))
		hcEmp.Settle()
		hcEmp.win.enqueueRevealEditableCaret(empID)
		hcEmp.Settle()

		// Non-scrollable clamp.
		if got := computeEditableCaretRevealY(0, 20, 4, 4, 28, 0, 40, 0, 0); got != 0 {
			t.Fatalf("non-scrollable reveal=%v, want 0", got)
		}
		// Normal viewport scrolling up & down.
		if got := computeEditableCaretRevealY(10, 30, 4, 4, 200, 50, 80, 0, 120); got != 10 {
			t.Fatalf("normal reveal up=%v, want 10", got)
		}
		if got := computeEditableCaretRevealY(120, 140, 4, 4, 200, 0, 80, 0, 120); got != 68 {
			t.Fatalf("normal reveal down=%v, want 68", got)
		}
		// Large padding short box (paddedH > viewportH, rawH <= viewportH): up & down.
		if got := computeEditableCaretRevealY(20, 36, 12, 12, 200, 60, 24, 0, 176); got != 32 {
			t.Fatalf("short-padded reveal up=%v, want 32", got)
		}
		if got := computeEditableCaretRevealY(80, 96, 12, 12, 200, 0, 24, 0, 176); got != 84 {
			t.Fatalf("short-padded reveal down=%v, want 84", got)
		}
		// Ultra-short viewport (rawH > viewportH): monotonic top-align.
		y0 := computeEditableCaretRevealY(0, 20, 0, 0, 200, 50, 10, 0, 190)
		y1 := computeEditableCaretRevealY(20, 40, 0, 0, 200, y0, 10, 0, 190)
		y2 := computeEditableCaretRevealY(40, 60, 0, 0, 200, y1, 10, 0, 190)
		if !(y0 == 0 && y1 == 20 && y2 == 40) {
			t.Fatalf("ultra-short monotonic top-align failed: y0=%v y1=%v y2=%v", y0, y1, y2)
		}
	})

	t.Run("scrollbar_press_preinterrupt_cancels_pending_caret_reveal", func(t *testing.T) {
		st := NewTextFieldState(makeNumberedLines(80))
		ctrl := NewScrollController()
		extraDirty := NewState(0)
		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			_ = extraDirty.Get(cx)
			return EditableText(EditableTextSpec{
				State:            st,
				LineLimits:       MultiLine(4, 4),
				ScrollController: ctrl,
			}).ID("sb_ed").Style(NewStyle().Width(220).Height(120).ScrollbarVisibility(ScrollbarVisibilityVisible).Build())
		}), nil, 280, 180, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("sb_ed")
		hc.Focus(uint64(edID))
		st.SetSelection(CollapsedSelection(0))
		scrollCtrlTo(hc, ctrl, Point{Y: 200})
		if ctrl.Offset().Y != 200 {
			t.Fatalf("setup scroll offset = %v, want 200", ctrl.Offset().Y)
		}

		findVertAxis := func() presentedScrollbarAxis {
			for _, ax := range hc.win.pipeline.render.presentedScrollbars().axes {
				if ax.nodeID == edID && ax.axis == scrollbarVertical {
					return ax
				}
			}
			t.Fatalf("missing presented vertical scrollbar for editable %d", edID)
			return presentedScrollbarAxis{}
		}

		// Case 1: Only scrollCmdRevealEditableCaret queued (no other logical dirty).
		// Pressing the Thumb must tombstone the pending reveal in interruptScrollForNode
		// so pre-flush is unnecessary and drag starts at exact offset 200.
		if hc.win.scrollCmdAffectsContainer(hc.win.pipeline.tree, scrollCommand{kind: scrollCmdRevealEditableCaret, targetNodeID: edID}, edID+9999) {
			t.Fatal("scrollCmdAffectsContainer must not match reveal targeting a different container")
		}
		ax := findVertAxis()
		thumbPt := Point{X: ax.winThumbRect.X + ax.winThumbRect.Width/2, Y: ax.winThumbRect.Y + ax.winThumbRect.Height/2}
		hc.win.enqueueRevealEditableCaret(edID)
		sendEditMouseDown(hc, thumbPt, ModifierNone, 1)
		if !hc.win.scroll.drag.active() || hc.win.scroll.drag.target.nodeID != edID {
			t.Fatalf("thumb press did not start scrollbar drag: %+v", hc.win.scroll.drag)
		}
		if ctrl.Offset().Y != 200 || hc.win.scroll.drag.startOffset != 200 {
			t.Fatalf("pending caret reveal was not cancelled on thumb press: off=%v startOffset=%v",
				ctrl.Offset().Y, hc.win.scroll.drag.startOffset)
		}
		sendEditMouseUp(hc, thumbPt)
		hc.Settle()
		if ctrl.Offset().Y != 200 {
			t.Fatalf("offset drifted after thumb release: %v", ctrl.Offset().Y)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}

		// Case 2: Queued Reveal + extra logical dirty forcing discrete pre-flush on Thumb press.
		ax = findVertAxis()
		thumbPt = Point{X: ax.winThumbRect.X + ax.winThumbRect.Width/2, Y: ax.winThumbRect.Y + ax.winThumbRect.Height/2}
		hc.win.enqueueRevealEditableCaret(edID)
		extraDirty.Set(1)
		sendEditMouseDown(hc, thumbPt, ModifierNone, 1)
		if !hc.win.scroll.drag.active() || ctrl.Offset().Y != 200 || hc.win.scroll.drag.startOffset != 200 {
			t.Fatalf("pre-flush thumb press leaked caret reveal: active=%v off=%v startOffset=%v",
				hc.win.scroll.drag.active(), ctrl.Offset().Y, hc.win.scroll.drag.startOffset)
		}
		sendEditMouseUp(hc, thumbPt)
		hc.Settle()
		if ctrl.Offset().Y != 200 {
			t.Fatalf("offset drifted after pre-flush thumb release: %v", ctrl.Offset().Y)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}

		// Case 3: Queued Reveal + extra logical dirty forcing discrete pre-flush on lower Track press.
		// Track press must page DOWN from 200 (> 200), not snap back to 0 first.
		ax = findVertAxis()
		trackPt := Point{X: ax.winHitRect.X + ax.winHitRect.Width/2, Y: ax.winHitRect.Y + ax.winHitRect.Height - 2}
		if ax.winThumbRect.Contains(trackPt) {
			t.Fatalf("track point %+v unexpectedly inside thumb %+v", trackPt, ax.winThumbRect)
		}
		hc.win.enqueueRevealEditableCaret(edID)
		extraDirty.Set(2)
		sendEditMouseDown(hc, trackPt, ModifierNone, 1)
		if ctrl.Offset().Y <= 200 {
			t.Fatalf("lower track press paged from wrong offset (reveal leaked): off=%v, want > 200", ctrl.Offset().Y)
		}
		sendEditMouseUp(hc, trackPt)
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("scrollbar_thumb_drag_drops_caret_reveal_until_release", func(t *testing.T) {
		st := NewTextFieldState(makeNumberedLines(80))
		ctrl := NewScrollController()
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:            st,
				LineLimits:       MultiLine(4, 4),
				ScrollController: ctrl,
			}).ID("sb_drag_ed").Style(NewStyle().Width(220).Height(120).ScrollbarVisibility(ScrollbarVisibilityVisible).Build())
		}), nil, 280, 180, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("sb_drag_ed")
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		hc.Focus(uint64(edID))
		st.SetSelection(CollapsedSelection(0))
		hc.Settle()

		var ax presentedScrollbarAxis
		found := false
		for _, a := range hc.win.pipeline.render.presentedScrollbars().axes {
			if a.nodeID == edID && a.axis == scrollbarVertical {
				ax = a
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing presented vertical scrollbar for editable %d", edID)
		}
		_, geom, ok := liveScrollbarAxisGeom(hc.win.pipeline.tree, edID, scrollbarVertical, true)
		if !ok || geom.trackSpan <= 0 {
			t.Fatalf("expected live vertical scrollbar geom, got ok=%v geom=%+v", ok, geom)
		}
		sc := edNode.scrollCold()
		thumbStart := Point{X: ax.winThumbRect.X + ax.winThumbRect.Width/2, Y: ax.winThumbRect.Y + ax.winThumbRect.Height/2}
		dragDeltaY := float32(200) * geom.trackSpan / (sc.max.Y - sc.min.Y)
		dragTarget := Point{X: thumbStart.X, Y: thumbStart.Y + dragDeltaY}

		sendEditMouseDown(hc, thumbStart, ModifierNone, 1)
		sendEditMouseMove(hc, dragTarget)
		if !hc.win.scroll.drag.active() || hc.win.scroll.drag.target.nodeID != edID {
			t.Fatalf("expected active scrollbar thumb drag, got %+v", hc.win.scroll.drag)
		}
		draggedY := ctrl.Offset().Y
		if math.Abs(float64(draggedY-200)) > 0.5 {
			t.Fatalf("thumb drag reached %v, want ~200", draggedY)
		}

		// While thumb drag stays held, typing and moving caret near offset 0 enqueue
		// scrollCmdRevealEditableCaret; Frame() must drop them without snapping back.
		hc.SendText("X")
		hc.win.sendKey(KeyEvent{Key: KeyRight})
		hc.Frame()
		if !hc.win.scroll.drag.active() {
			t.Fatal("typing during scrollbar drag unexpectedly terminated drag")
		}
		if ctrl.Offset().Y != draggedY {
			t.Fatalf("caret reveal snapped scroll during active thumb drag: got %v want %v", ctrl.Offset().Y, draggedY)
		}

		// Releasing thumb must keep draggedY (dropped reveals never replay on release) and pass incremental oracle.
		sendEditMouseUp(hc, dragTarget)
		hc.Settle()
		if ctrl.Offset().Y != draggedY {
			t.Fatalf("dropped caret reveal replayed after thumb release: got %v want %v", ctrl.Offset().Y, draggedY)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("scrollbar_thumb_drag_vs_multi_pointer_edge_scroll", func(t *testing.T) {
		st := NewTextFieldState(makeNumberedLines(80))
		ctrl := NewScrollController()
		sbVis := NewState(ScrollbarVisibilityVisible)
		hc := newManualClockEditableHC(Func(func(cx *Cx) Element {
			return EditableText(EditableTextSpec{
				State:            st,
				LineLimits:       MultiLine(4, 4),
				ScrollController: ctrl,
			}).ID("sb_mp_ed").Style(NewStyle().Width(220).Height(120).ScrollbarVisibility(sbVis.Get(cx)).Build())
		}), 280, 180, 1)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("sb_mp_ed")
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		sc := edNode.scrollCold()
		wb, _ := nodeWindowBounds(hc.win.pipeline.tree, edNode)
		insidePt := Point{X: wb.X + 20, Y: wb.Y + 20}
		belowPt := Point{X: wb.X + 20, Y: wb.Y + wb.Height + 48}

		thumbCenter := func() (Point, scrollbarAxisGeom) {
			var ax presentedScrollbarAxis
			found := false
			for _, a := range hc.win.pipeline.render.presentedScrollbars().axes {
				if a.nodeID == edID && a.axis == scrollbarVertical {
					ax = a
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("missing presented vertical scrollbar for editable %d", edID)
			}
			_, geom, ok := liveScrollbarAxisGeom(hc.win.pipeline.tree, edID, scrollbarVertical, true)
			if !ok || geom.trackSpan <= 0 {
				t.Fatalf("expected live vertical scrollbar geom, got ok=%v geom=%+v", ok, geom)
			}
			return Point{X: ax.winThumbRect.X + ax.winThumbRect.Width/2, Y: ax.winThumbRect.Y + ax.winThumbRect.Height/2}, geom
		}

		// 1. Touch 1 edge-scrolls first, then Mouse grabs thumb -> tick yields and disarms without drifting offset.
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 101, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: insidePt})
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerTouch, PointerID: 101, Primary: true, Buttons: PointerButtonsPrimary, Position: belowPt})
		hc.Advance(16 * time.Millisecond)
		if ctrl.Offset().Y <= 0 {
			t.Fatalf("expected Touch 1 edge auto-scroll to advance offset, got %v", ctrl.Offset().Y)
		}
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("expected edge auto-scroll timer armed before scrollbar thumb grab")
		}
		hc.Settle()
		thumbPt, _ := thumbCenter()
		sendEditMouseDown(hc, thumbPt, ModifierNone, 1)
		if !hc.win.scroll.drag.active() || hc.win.scroll.drag.target.nodeID != edID {
			t.Fatalf("expected active scrollbar thumb drag, got %+v", hc.win.scroll.drag)
		}
		heldY := ctrl.Offset().Y
		// If an edge-scroll timer tick fires before the next vsync commit, it must yield and disarm immediately.
		hc.win.onEditableEdgeScrollTick()
		if ctrl.Offset().Y != heldY || hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatalf("pre-vsync edge-scroll tick did not yield to thumb drag: off=%v want=%v armed=%v",
				ctrl.Offset().Y, heldY, hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey))
		}
		hc.Advance(64 * time.Millisecond)
		if ctrl.Offset().Y != heldY {
			t.Fatalf("edge auto-scroll drifted during active thumb drag: got %v want %v", ctrl.Offset().Y, heldY)
		}
		if hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("edge auto-scroll timer must disarm when scrollbar thumb drag owns the node")
		}
		// Additional Touch 1 edge moves while Mouse holds thumb must not re-arm timer or drift offset.
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerTouch, PointerID: 101, Primary: true, Buttons: PointerButtonsPrimary, Position: Point{X: belowPt.X, Y: belowPt.Y + 4}})
		if hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) || ctrl.Offset().Y != heldY {
			t.Fatalf("Touch 1 move during thumb drag re-armed or drifted: armed=%v off=%v want=%v",
				hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey), ctrl.Offset().Y, heldY)
		}
		// Release only Mouse while keeping Touch 101 held stationary outside bottom edge;
		// Mouse remains hovered over the same scrollbar, and edge auto-scroll must rearm and resume.
		selBeforeUp := st.PeekSelection()
		sendEditMouseUp(hc, thumbPt)
		if hc.win.scroll.hover.target != (scrollbarTarget{nodeID: edID, axis: scrollbarVertical}) {
			t.Fatalf("expected Mouse hover retained on vertical scrollbar after release, got %+v", hc.win.scroll.hover.target)
		}
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("expected edge auto-scroll timer rearmed after Mouse PointerUp on scrollbar")
		}
		hc.Advance(32 * time.Millisecond)
		if ctrl.Offset().Y <= heldY {
			t.Fatalf("edge auto-scroll did not resume after Mouse PointerUp: off=%v want > %v", ctrl.Offset().Y, heldY)
		}
		if st.PeekSelection().Focus <= selBeforeUp.Focus {
			t.Fatalf("selection endpoint did not grow after Mouse PointerUp rearm: before=%+v after=%+v", selBeforeUp, st.PeekSelection())
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 101, Primary: true, Button: PointerButtonPrimary, Position: belowPt})
		hc.win.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerTouch, PointerID: 101, Primary: true, Position: belowPt})
		hc.Settle()

		// 2. Commit-time yield: Touch 1 arms timer, Mouse grabs thumb, Frame() disarms via retireEditableOnCommit.
		// Canceling Mouse scrollbar drag while Touch stays held outside bottom edge must rearm and resume.
		scrollCtrlTo(hc, ctrl, Point{})
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 102, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: insidePt})
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerTouch, PointerID: 102, Primary: true, Buttons: PointerButtonsPrimary, Position: belowPt})
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("expected edge auto-scroll timer armed before commit-time thumb grab")
		}
		thumbPt, _ = thumbCenter()
		sendEditMouseDown(hc, thumbPt, ModifierNone, 1)
		hc.Frame()
		if hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("retireEditableOnCommit must disarm edge auto-scroll timer when scrollbar drag owns node")
		}
		offBeforeCancel := ctrl.Offset().Y
		selBeforeCancel := st.PeekSelection()
		hc.win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Position: thumbPt})
		if hc.win.scroll.drag.active() {
			t.Fatal("expected Mouse PointerCancel to cancel scrollbar drag")
		}
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("expected edge auto-scroll timer rearmed after Mouse PointerCancel on scrollbar")
		}
		hc.Advance(32 * time.Millisecond)
		if ctrl.Offset().Y <= offBeforeCancel {
			t.Fatalf("edge auto-scroll did not resume after Mouse PointerCancel: off=%v want > %v", ctrl.Offset().Y, offBeforeCancel)
		}
		if st.PeekSelection().Focus <= selBeforeCancel.Focus {
			t.Fatalf("selection endpoint did not grow after Mouse PointerCancel rearm: before=%+v after=%+v", selBeforeCancel, st.PeekSelection())
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 102, Primary: true, Button: PointerButtonPrimary, Position: belowPt})
		hc.win.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerTouch, PointerID: 102, Primary: true, Position: belowPt})
		hc.Settle()

		// 3. Reverse ordering: Mouse grabs and drags thumb first, then Touch 1 drags past bottom -> no drift.
		// Retiring the scrollbar axis on commit while Touch stays held outside bottom edge must rearm and resume.
		scrollCtrlTo(hc, ctrl, Point{})
		thumbPt, geom := thumbCenter()
		dragTarget := Point{X: thumbPt.X, Y: thumbPt.Y + float32(60)*geom.trackSpan/(sc.max.Y-sc.min.Y)}
		sendEditMouseDown(hc, thumbPt, ModifierNone, 1)
		sendEditMouseMove(hc, dragTarget)
		if !hc.win.scroll.drag.active() || hc.win.scroll.drag.target.nodeID != edID {
			t.Fatalf("expected active scrollbar thumb drag in reverse ordering, got %+v", hc.win.scroll.drag)
		}
		heldY2 := ctrl.Offset().Y
		if !(heldY2 > 0 && heldY2 < sc.max.Y) {
			t.Fatalf("expected mid-range thumb drag offset before Touch 1 drag, got %v (max=%v)", heldY2, sc.max.Y)
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 103, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: insidePt})
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerTouch, PointerID: 103, Primary: true, Buttons: PointerButtonsPrimary, Position: belowPt})
		if hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("edge auto-scroll timer must not arm while Mouse owns scrollbar thumb drag")
		}
		hc.Advance(64 * time.Millisecond)
		if ctrl.Offset().Y != heldY2 {
			t.Fatalf("reverse-ordering edge auto-scroll drifted during thumb drag: got %v want %v", ctrl.Offset().Y, heldY2)
		}
		selBeforeRetire := st.PeekSelection()
		sbVis.Set(ScrollbarVisibilityHidden)
		hc.Frame()
		if hc.win.scroll.drag.active() {
			t.Fatal("expected retireScrollbarTargets to retire scrollbar drag when visibility becomes Hidden")
		}
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("expected edge auto-scroll timer rearmed after commit-time retireScrollbarTargets")
		}
		hc.Advance(64 * time.Millisecond)
		if ctrl.Offset().Y <= heldY2 {
			t.Fatalf("edge auto-scroll did not resume after commit retireScrollbarTargets: off=%v want > %v", ctrl.Offset().Y, heldY2)
		}
		if st.PeekSelection().Focus <= selBeforeRetire.Focus {
			t.Fatalf("selection endpoint did not grow after commit retireScrollbarTargets rearm: before=%+v after=%+v", selBeforeRetire, st.PeekSelection())
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 103, Primary: true, Button: PointerButtonPrimary, Position: belowPt})
		hc.win.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerTouch, PointerID: 103, Primary: true, Position: belowPt})
		sendEditMouseUp(hc, dragTarget)
		sbVis.Set(ScrollbarVisibilityVisible)
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestEditablePlatformKeysDarwinAndNonDarwin(t *testing.T) {
	t.Run("full_os_cartesian_matrix_and_nontext_guard", func(t *testing.T) {
		for _, goos := range []string{"darwin", "linux", "windows", "android", "ios"} {
			isMac := goos == "darwin"
			// Multi-line setup.
			stML := NewTextFieldState(makeNumberedLines(30))
			ctrlML := NewScrollController()
			submitML := 0
			hcML := newEditableTestHC(Func(func(*Cx) Element {
				return EditableText(EditableTextSpec{
					State:            stML,
					LineLimits:       MultiLine(3, 4),
					ScrollController: ctrlML,
					OnSubmit:         func(*Cx) { submitML++ },
				}).ID("ml").Style(NewStyle().Width(220).Height(80).Build())
			}), nil, 300, 220, 1, LayoutDirectionLeftToRight, true)
			mlID, _ := hcML.win.pipeline.tree.lookupByID("ml")
			hcML.Focus(uint64(mlID))
			stML.SetSelection(CollapsedSelection(25))
			hcML.Settle()

			// Bare End & Home.
			beforeSel := stML.PeekSelection()
			if !dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyEnd}, goos) {
				t.Fatalf("%s multi bare End must be consumed", goos)
			}
			hcML.Settle()
			if isMac {
				if stML.PeekSelection() != beforeSel || !ctrlML.Info().AtBottom() {
					t.Fatalf("darwin multi bare End: sel=%+v want=%+v atBottom=%v", stML.PeekSelection(), beforeSel, ctrlML.Info().AtBottom())
				}
			} else if stML.PeekSelection().Focus == beforeSel.Focus {
				t.Fatalf("%s multi bare End must move caret to line end", goos)
			}
			if !dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyHome}, goos) {
				t.Fatalf("%s multi bare Home must be consumed", goos)
			}
			hcML.Settle()
			if isMac && !ctrlML.Info().AtTop() {
				t.Fatalf("darwin multi bare Home must scroll to top, got %+v", ctrlML.Info())
			}

			// Shift+End / Shift+Home.
			line1Start := strings.IndexByte(stML.PeekText(), '\n') + 1
			line1End := line1Start + strings.IndexByte(stML.PeekText()[line1Start:], '\n')
			stML.SetSelection(CollapsedSelection(25))
			hcML.Settle()
			if !dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyEnd, Modifiers: ModifierShift}, goos) {
				t.Fatalf("%s multi Shift+End must be consumed", goos)
			}
			if isMac {
				if got := stML.PeekSelection(); got != (TextSelection{Anchor: 25, Focus: len(stML.PeekText())}) {
					t.Fatalf("darwin Shift+End must extend to doc end, got %+v", got)
				}
			} else if got := stML.PeekSelection(); got != (TextSelection{Anchor: 25, Focus: line1End}) {
				t.Fatalf("%s Shift+End must extend to visual line end %d, got %+v", goos, line1End, got)
			}
			if !dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyHome, Modifiers: ModifierShift}, goos) {
				t.Fatalf("%s multi Shift+Home must be consumed", goos)
			}
			if isMac {
				if got := stML.PeekSelection(); got != (TextSelection{Anchor: 25, Focus: 0}) {
					t.Fatalf("darwin Shift+Home must extend to doc start, got %+v", got)
				}
			} else if got := stML.PeekSelection(); got != (TextSelection{Anchor: 25, Focus: line1Start}) {
				t.Fatalf("%s Shift+Home must extend to visual line start %d, got %+v", goos, line1Start, got)
			}

			// Ctrl+(Shift+)Home/End: false on darwin (even with Text:"x"), doc start/end on non-darwin.
			txtBefore := stML.PeekText()
			stML.SetSelection(CollapsedSelection(25))
			hcML.Settle()
			gotCtrlEnd := dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyEnd, Modifiers: ModifierControl, Text: "x"}, goos)
			if gotCtrlEnd == isMac || stML.PeekText() != txtBefore {
				t.Fatalf("%s Ctrl+End got=%v textChanged=%v", goos, gotCtrlEnd, stML.PeekText() != txtBefore)
			}
			if !isMac && stML.PeekSelection() != CollapsedSelection(len(txtBefore)) {
				t.Fatalf("%s Ctrl+End sel=%+v want collapsed doc end %d", goos, stML.PeekSelection(), len(txtBefore))
			}
			gotCtrlHome := dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyHome, Modifiers: ModifierControl, Text: "x"}, goos)
			if gotCtrlHome == isMac || stML.PeekText() != txtBefore {
				t.Fatalf("%s Ctrl+Home got=%v", goos, gotCtrlHome)
			}
			if !isMac && stML.PeekSelection() != CollapsedSelection(0) {
				t.Fatalf("%s Ctrl+Home sel=%+v want collapsed 0", goos, stML.PeekSelection())
			}
			stML.SetSelection(CollapsedSelection(25))
			gotCtrlShiftEnd := dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyEnd, Modifiers: ModifierControl | ModifierShift}, goos)
			if gotCtrlShiftEnd == isMac {
				t.Fatalf("%s Ctrl+Shift+End got=%v", goos, gotCtrlShiftEnd)
			}
			if !isMac && stML.PeekSelection() != (TextSelection{Anchor: 25, Focus: len(txtBefore)}) {
				t.Fatalf("%s Ctrl+Shift+End sel=%+v want {25 %d}", goos, stML.PeekSelection(), len(txtBefore))
			}
			gotCtrlShiftHome := dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyHome, Modifiers: ModifierControl | ModifierShift}, goos)
			if gotCtrlShiftHome == isMac {
				t.Fatalf("%s Ctrl+Shift+Home got=%v", goos, gotCtrlShiftHome)
			}
			if !isMac && stML.PeekSelection() != (TextSelection{Anchor: 25, Focus: 0}) {
				t.Fatalf("%s Ctrl+Shift+Home sel=%+v want {25 0}", goos, stML.PeekSelection())
			}

			// Out-of-table modifiers and non-text function/system keys with non-empty Text:"x" must return false and insert nothing.
			for _, bad := range []KeyEvent{
				{Key: KeyHome, Modifiers: ModifierCommand, Text: "x"},
				{Key: KeyEnd, Modifiers: ModifierAlt, Text: "x"},
				{Key: KeyUp, Modifiers: ModifierAlt, Text: "x"},
				{Key: KeyDown, Modifiers: ModifierControl, Text: "x"},
				{Key: KeyPageUp, Modifiers: ModifierCommand, Text: "x"},
				{Key: KeyPageDown, Modifiers: ModifierControl, Text: "x"},
				{Key: KeyF1, Text: "x"},
				{Key: KeyF12, Text: "x"},
				{Key: KeyInsert, Text: "x"},
				{Key: KeyMenu, Text: "x"},
			} {
				if dispatchEditableKeyOS(hcML, mlID, bad, goos) || stML.PeekText() != txtBefore {
					t.Fatalf("%s out-of-table %+v leaked or inserted text", goos, bad)
				}
			}

			// Cmd+(Shift+)Up/Down: darwin doc start/end, non-darwin false.
			stML.SetSelection(CollapsedSelection(25))
			hcML.Settle()
			gotCmdDown := dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyDown, Modifiers: ModifierCommand, Text: "x"}, goos)
			if gotCmdDown != isMac || stML.PeekText() != txtBefore {
				t.Fatalf("%s Cmd+Down got=%v want=%v", goos, gotCmdDown, isMac)
			}
			if isMac && stML.PeekSelection().Focus != len(stML.PeekText()) {
				t.Fatalf("darwin Cmd+Down focus=%d want=%d", stML.PeekSelection().Focus, len(stML.PeekText()))
			}
			gotCmdShiftUp := dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyUp, Modifiers: ModifierCommand | ModifierShift}, goos)
			if gotCmdShiftUp != isMac {
				t.Fatalf("%s Cmd+Shift+Up got=%v want=%v", goos, gotCmdShiftUp, isMac)
			}
			if isMac && (stML.PeekSelection().Focus != 0 || stML.PeekSelection().Anchor != len(stML.PeekText())) {
				t.Fatalf("darwin Cmd+Shift+Up sel=%+v", stML.PeekSelection())
			}

			// PageDown/PageUp: bare, Shift, Opt.
			stML.SetSelection(CollapsedSelection(0))
			hcML.SendWheel(corebridge.WheelInput{PositionX: 40, PositionY: 30, DeltaY: -50000})
			hcML.Settle()
			if !dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyPageDown}, goos) {
				t.Fatalf("%s bare PageDown must be consumed", goos)
			}
			hcML.Settle()
			if ctrlML.Offset().Y <= 0 {
				t.Fatalf("%s bare PageDown must scroll viewport", goos)
			}
			if isMac && stML.PeekSelection().Focus != 0 {
				t.Fatalf("darwin bare PageDown must not move caret, got %+v", stML.PeekSelection())
			}
			if !isMac && stML.PeekSelection().Focus == 0 {
				t.Fatalf("%s bare PageDown must move caret", goos)
			}
			if !dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyPageDown, Modifiers: ModifierShift}, goos) {
				t.Fatalf("%s Shift+PageDown must be consumed", goos)
			}
			if stML.PeekSelection().Collapsed() {
				t.Fatalf("%s Shift+PageDown must extend selection", goos)
			}
			if !dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyPageUp, Modifiers: ModifierShift}, goos) {
				t.Fatalf("%s Shift+PageUp must be consumed", goos)
			}
			gotOptPage := dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyPageDown, Modifiers: ModifierAlt, Text: "x"}, goos)
			if gotOptPage != isMac || stML.PeekText() != txtBefore {
				t.Fatalf("%s Opt+PageDown got=%v want=%v", goos, gotOptPage, isMac)
			}
			gotOptPageUp := dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyPageUp, Modifiers: ModifierAlt}, goos)
			if gotOptPageUp != isMac {
				t.Fatalf("%s Opt+PageUp got=%v want=%v", goos, gotOptPageUp, isMac)
			}

			// mod+A hits applyEditableSelection wrapper; non-Shift Left/Right collapses selection;
			// darwin Cmd+Left/Right hits editableLineEdge; bare Enter inserts '\n' on multi-line;
			// Alt+printable on non-darwin hits isEditableNonTextKey=false + !textInputModifiersAllowed.
			mod := modKeyForOS(goos)
			if !dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyEnter, Modifiers: mod, Text: "x"}, goos) || submitML != 1 || stML.PeekText() != txtBefore {
				t.Fatalf("%s multi mod+Enter failed: submit=%d textChanged=%v", goos, submitML, stML.PeekText() != txtBefore)
			}
			if !dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: "a", Modifiers: mod}, goos) || stML.PeekSelection().Focus != len(txtBefore) {
				t.Fatalf("%s mod+A failed", goos)
			}
			if !dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyRight}, goos) || !stML.PeekSelection().Collapsed() || stML.PeekSelection().Focus != len(txtBefore) {
				t.Fatalf("%s Right on non-collapsed selection must collapse to end", goos)
			}
			if isMac {
				if !dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyLeft, Modifiers: ModifierCommand}, goos) {
					t.Fatal("darwin Cmd+Left failed")
				}
			}
			if !isMac {
				if dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: "a", Modifiers: ModifierAlt, Text: "a"}, goos) {
					t.Fatalf("%s Alt+a text input must return false", goos)
				}
			}
			if !dispatchEditableKeyOS(hcML, mlID, KeyEvent{Key: KeyEnter}, goos) || stML.PeekText() != txtBefore+"\n" {
				t.Fatalf("%s multi bare Enter must insert newline", goos)
			}
			hcML.Close()

			// Single-line checks for same GOOS.
			stSL := NewTextFieldState("hello world")
			hcSL := newEditableTestHC(Func(func(*Cx) Element {
				return EditableText(EditableTextSpec{
					State:      stSL,
					LineLimits: SingleLine(),
				}).ID("sl").Style(NewStyle().Width(200).Height(30).Build())
			}), nil, 260, 100, 1, LayoutDirectionLeftToRight, true)
			slID, _ := hcSL.win.pipeline.tree.lookupByID("sl")
			hcSL.Focus(uint64(slID))
			stSL.SetSelection(CollapsedSelection(5))
			hcSL.Settle()

			if !dispatchEditableKeyOS(hcSL, slID, KeyEvent{Key: KeyHome}, goos) {
				t.Fatalf("%s single bare Home must be consumed", goos)
			}
			if isMac && stSL.PeekSelection().Focus != 5 {
				t.Fatalf("darwin single bare Home must not move caret, got %d", stSL.PeekSelection().Focus)
			}
			if !isMac && stSL.PeekSelection().Focus != 0 {
				t.Fatalf("%s single bare Home must move to 0, got %d", goos, stSL.PeekSelection().Focus)
			}
			if !dispatchEditableKeyOS(hcSL, slID, KeyEvent{Key: KeyPageDown}, goos) {
				t.Fatalf("%s single bare PageDown must be consumed", goos)
			}
			if isMac && stSL.PeekSelection().Focus != 5 {
				t.Fatalf("darwin single bare PageDown must not move caret, got %d", stSL.PeekSelection().Focus)
			}
			if !isMac && stSL.PeekSelection().Focus != len(stSL.PeekText()) {
				t.Fatalf("%s single bare PageDown must move to end, got %d", goos, stSL.PeekSelection().Focus)
			}
			if !dispatchEditableKeyOS(hcSL, slID, KeyEvent{Key: KeyPageUp, Modifiers: ModifierShift}, goos) {
				t.Fatalf("%s single Shift+PageUp must be consumed", goos)
			}
			if stSL.PeekSelection().Focus != 0 {
				t.Fatalf("%s single Shift+PageUp must extend to 0, got %+v", goos, stSL.PeekSelection())
			}
			if !dispatchEditableKeyOS(hcSL, slID, KeyEvent{Key: KeyDown, Modifiers: ModifierShift}, goos) || stSL.PeekSelection().Focus != len(stSL.PeekText()) {
				t.Fatalf("%s single Shift+Down must extend to end", goos)
			}
			// Single-line mod+Enter with Text:"x" returns false and inserts nothing.
			if dispatchEditableKeyOS(hcSL, slID, KeyEvent{Key: KeyEnter, Modifiers: mod, Text: "x"}, goos) || stSL.PeekText() != "hello world" {
				t.Fatalf("%s single mod+Enter must return false with 0 insert", goos)
			}
			hcSL.Close()
		}
	})

	t.Run("page_lines_formula_preferredX_dpi_boundary_stale_and_l5_skip", func(t *testing.T) {
		// Exact pageLines step, cross-DPI preferredX, boundary clearing, programmatic auto-invalidation,
		// stale !hasFreshBlocks PageUp/Down fallback, and dispatchKeyL5Scroll skip.
		st := NewTextFieldState("0123456789\nab\n0123456789\n0123456789\n0123456789\n0123456789\n0123456789\n")
		ctrl := NewScrollController()
		outerCtrl := NewScrollController()
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: outerCtrl,
				Child: Column(
					EditableText(EditableTextSpec{
						State:            st,
						LineLimits:       MultiLine(3, 3),
						ScrollController: ctrl,
					}).ID("ed").Style(NewStyle().Width(220).Height(70).Build()),
					Div().Style(NewStyle().Width(220).Height(300).Build()),
				),
			}).Style(NewStyle().Width(260).Height(120).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		ec := edNode.editableCold()
		hc.Focus(uint64(edID))
		// Place caret at column 8 of line 0 ("01234567|89").
		st.SetSelection(CollapsedSelection(8))
		hc.Settle()

		// Move Down onto short line "ab" -> preferredX remembers column 8 in logical px.
		dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyDown}, "linux")
		hc.Settle()
		if !ec.preferredX.valid {
			t.Fatal("expected valid preferredX on short middle line")
		}
		savedLogicalX := ec.preferredX.x
		// Change DPI scale 1 -> 2, then move Down onto line 2 ("0123456789") -> lands near column 8!
		hc.Resize(300, 200, 2)
		hc.Settle()
		dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyDown}, "linux")
		hc.Settle()
		line2Start := len("0123456789\nab\n")
		if gotCol := st.PeekSelection().Focus - line2Start; gotCol < 6 || gotCol > 10 {
			t.Fatalf("cross-DPI preferredX drifted: savedX=%v landed col=%d (sel=%+v)", savedLogicalX, gotCol, st.PeekSelection())
		}

		// Programmatic SetSelection automatically invalidates preferredX.
		st.SetSelection(CollapsedSelection(line2Start + 1))
		hc.Settle()
		if _, ok := ec.activePreferredX(); ok {
			t.Fatal("programmatic SetSelection must auto-invalidate preferredX")
		}

		// Hitting top boundary (Up from line 0) clears preferredX.
		st.SetSelection(CollapsedSelection(8))
		hc.Settle()
		dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyDown}, "linux")
		dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyUp}, "linux")
		if !ec.preferredX.valid {
			t.Fatal("expected preferredX valid on line 0 before hitting boundary")
		}
		dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyUp}, "linux")
		if ec.preferredX.valid || st.PeekSelection().Focus != 0 {
			t.Fatalf("Up past line 0 must clamp to 0 and clear preferredX: valid=%v sel=%+v", ec.preferredX.valid, st.PeekSelection())
		}

		// Hitting bottom boundary (Down from trailing virtual line) clears preferredX and tests virtual branch of editableVerticalStepCrossesBoundary.
		st.SetSelection(CollapsedSelection(len(st.PeekText())))
		hc.Settle()
		if !editableVerticalStepCrossesBoundary(ec.blocks, len(st.PeekText()), text.AffinityStrong, 1) {
			t.Fatal("stepping down from trailing virtual line must cross boundary")
		}
		if editableVerticalStepCrossesBoundary(ec.blocks, len(st.PeekText()), text.AffinityStrong, -1) {
			t.Fatal("stepping up from trailing virtual line must not cross boundary")
		}

		// Trailing '\n' virtual empty line preserves preferredX on Down/PageDown into virtual line,
		// returns to exact column on Up, and only clears preferredX when stepping past the virtual line.
		stTrail := NewTextFieldState("0123456789\n")
		hcTrail := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stTrail,
				LineLimits: MultiLine(2, 4),
			}).ID("trail_ed").Style(NewStyle().Width(220).Height(70).Build())
		}), nil, 280, 120, 1, LayoutDirectionLeftToRight, true)
		defer hcTrail.Close()
		trailID, _ := hcTrail.win.pipeline.tree.lookupByID("trail_ed")
		trailEC := hcTrail.win.pipeline.tree.arena.resolve(trailID).editableCold()
		hcTrail.Focus(uint64(trailID))
		stTrail.SetSelection(CollapsedSelection(8))
		hcTrail.Settle()

		dispatchEditableKeyOS(hcTrail, trailID, KeyEvent{Key: KeyDown}, "linux")
		if stTrail.PeekSelection().Focus != len(stTrail.PeekText()) || !trailEC.preferredX.valid {
			t.Fatalf("Down into trailing virtual line must land at end and preserve preferredX: sel=%+v valid=%v",
				stTrail.PeekSelection(), trailEC.preferredX.valid)
		}
		dispatchEditableKeyOS(hcTrail, trailID, KeyEvent{Key: KeyUp}, "linux")
		if stTrail.PeekSelection().Focus != 8 || !trailEC.preferredX.valid {
			t.Fatalf("Up from trailing virtual line must return to col 8: sel=%+v valid=%v",
				stTrail.PeekSelection(), trailEC.preferredX.valid)
		}
		// Stepping Down again when already on the trailing virtual line crosses the true bottom boundary and clears preferredX.
		dispatchEditableKeyOS(hcTrail, trailID, KeyEvent{Key: KeyDown}, "linux")
		dispatchEditableKeyOS(hcTrail, trailID, KeyEvent{Key: KeyDown}, "linux")
		if stTrail.PeekSelection().Focus != len(stTrail.PeekText()) || trailEC.preferredX.valid {
			t.Fatalf("Down past trailing virtual line must clear preferredX: sel=%+v valid=%v",
				stTrail.PeekSelection(), trailEC.preferredX.valid)
		}

		// PageDown landing on the trailing virtual line also preserves preferredX; Up returns to col 8.
		stTrail.SetText("0123456789\n0123456789\n")
		stTrail.SetSelection(CollapsedSelection(8))
		hcTrail.Settle()
		dispatchEditableKeyOS(hcTrail, trailID, KeyEvent{Key: KeyPageDown}, "linux")
		if stTrail.PeekSelection().Focus != len(stTrail.PeekText()) || !trailEC.preferredX.valid {
			t.Fatalf("PageDown onto trailing virtual line must preserve preferredX: sel=%+v valid=%v",
				stTrail.PeekSelection(), trailEC.preferredX.valid)
		}
		dispatchEditableKeyOS(hcTrail, trailID, KeyEvent{Key: KeyUp}, "linux")
		line1Col8 := len("0123456789\n") + 8
		if stTrail.PeekSelection().Focus != line1Col8 {
			t.Fatalf("Up after PageDown onto trailing virtual line landed at %d, want %d", stTrail.PeekSelection().Focus, line1Col8)
		}
		// Without a trailing newline, Down from the last real line hits boundary and clears preferredX.
		stTrail.SetText("0123456789\n0123456789")
		stTrail.SetSelection(CollapsedSelection(line1Col8))
		hcTrail.Settle()
		dispatchEditableKeyOS(hcTrail, trailID, KeyEvent{Key: KeyDown}, "linux")
		if trailEC.preferredX.valid || stTrail.PeekSelection().Focus != len(stTrail.PeekText()) {
			t.Fatalf("Down past non-trailing last line must clear preferredX: sel=%+v valid=%v",
				stTrail.PeekSelection(), trailEC.preferredX.valid)
		}

		// Exact pageLines calculation check for Linux bare/Shift PageDown and macOS Opt+(Shift+)PageDown,
		// plus non-darwin soft-wrap visual line End AffinityBefore.
		visualLineIndex := func(pos int, aff text.Affinity) int {
			k, li, _ := ec.blocks.LineOf(pos, aff)
			idx := 0
			for p := range k {
				para, _, _ := ec.blocks.Paragraph(p)
				idx += len(para.Lines)
			}
			return idx + li
		}
		st.SetSelection(CollapsedSelection(0))
		hc.Settle()
		pageH := editablePageHeight(edNode)
		lineH := ec.blocks.LineHeight() / normalizeScale(ec.resolvedSig.scale)
		wantLines := min(max(1, int(math.Floor(float64(pageH)/float64(lineH)))), max(1, ec.blocks.LineCount()))
		dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyPageDown}, "linux")
		if gotLine := visualLineIndex(st.PeekSelection().Focus, st.affinity); gotLine != wantLines {
			t.Fatalf("linux PageDown moved %d lines, want %d (pageH=%v lineH=%v)", gotLine, wantLines, pageH, lineH)
		}
		// Non-darwin Shift+PageDown preserves anchor and moves focus by exact pageLines.
		st.SetSelection(CollapsedSelection(2))
		hc.Settle()
		dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyPageDown, Modifiers: ModifierShift}, "linux")
		if sel := st.PeekSelection(); sel.Anchor != 2 || visualLineIndex(sel.Focus, st.affinity) != wantLines {
			t.Fatalf("linux Shift+PageDown sel=%+v line=%d, want anchor=2 line=%d", sel, visualLineIndex(sel.Focus, st.affinity), wantLines)
		}
		// macOS Opt+PageDown moves collapsed caret by exact pageLines; Opt+Shift+PageDown extends from anchor.
		st.SetSelection(CollapsedSelection(0))
		hc.Settle()
		dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyPageDown, Modifiers: ModifierAlt}, "darwin")
		if sel := st.PeekSelection(); !sel.Collapsed() || visualLineIndex(sel.Focus, st.affinity) != wantLines {
			t.Fatalf("darwin Opt+PageDown sel=%+v line=%d, want collapsed line=%d", sel, visualLineIndex(sel.Focus, st.affinity), wantLines)
		}
		st.SetSelection(CollapsedSelection(3))
		hc.Settle()
		dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyPageDown, Modifiers: ModifierAlt | ModifierShift}, "darwin")
		if sel := st.PeekSelection(); sel.Anchor != 3 || visualLineIndex(sel.Focus, st.affinity) != wantLines {
			t.Fatalf("darwin Opt+Shift+PageDown sel=%+v line=%d, want anchor=3 line=%d", sel, visualLineIndex(sel.Focus, st.affinity), wantLines)
		}
		// Non-darwin Shift+End on LTR soft-wrapped line: independently verify Lines[0].End maps to line 1
		// for both AffinityStrong and AffinityBefore, so Shift+End lands at PrevGrapheme(Lines[0].End) with AffinityStrong.
		st.SetText("alpha-beta-gamma-delta-epsilon-zeta-eta-theta-iota-kappa-lambda-mu-nu-xi-omicron-pi-rho-sigma")
		st.SetSelection(CollapsedSelection(2))
		hc.Settle()
		para0, _, _ := ec.blocks.Paragraph(0)
		if len(para0.Lines) < 2 {
			t.Fatalf("expected soft-wrapped multi-line paragraph, got %d visual lines", len(para0.Lines))
		}
		ltrEnd0 := para0.Lines[0].End
		wantLTRPos := text.PrevGrapheme(st.PeekText(), ltrEnd0)
		if !dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyEnd, Modifiers: ModifierShift}, "linux") {
			t.Fatal("linux Shift+End on soft-wrapped line must be consumed")
		}
		if sel := st.PeekSelection(); sel.Anchor != 2 || sel.Focus != wantLTRPos || st.affinity != text.AffinityStrong || visualLineIndex(sel.Focus, st.affinity) != 0 {
			t.Fatalf("linux soft-wrap Shift+End: sel=%+v aff=%v line=%d, want {2 %d} AffinityStrong line=0",
				sel, st.affinity, visualLineIndex(sel.Focus, st.affinity), wantLTRPos)
		}

		// Codex P1-3 + Neon P2-1: BiDi soft-wrap boundary (LTR prefix + continuous RTL hyphen run wrapping to line 1):
		// hard-fail if wrap does not occur; independently prove Lines[0].End maps to line 1 under AffinityStrong
		// and line 0 under AffinityBefore, then assert Shift+End lands at exact (Lines[0].End, AffinityBefore).
		st.SetText("abcde שלום-שלום-שלום-שלום-שלום-שלום-שלום-שלום")
		st.SetSelection(CollapsedSelection(1))
		hc.Settle()
		paraBidi, _, _ := ec.blocks.Paragraph(0)
		if len(paraBidi.Lines) < 2 {
			t.Fatalf("expected BiDi soft-wrapped multi-line paragraph, got %d visual line(s)", len(paraBidi.Lines))
		}
		bidiEnd0 := paraBidi.Lines[0].End
		if _, lStrong, _ := ec.blocks.LineOf(bidiEnd0, text.AffinityStrong); lStrong != 1 {
			t.Fatalf("BiDi soft-wrap precondition failed: LineOf(%d, AffinityStrong) = line %d, want 1", bidiEnd0, lStrong)
		}
		if _, lBefore, _ := ec.blocks.LineOf(bidiEnd0, text.AffinityBefore); lBefore != 0 {
			t.Fatalf("BiDi soft-wrap precondition failed: LineOf(%d, AffinityBefore) = line %d, want 0", bidiEnd0, lBefore)
		}
		if !dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyEnd, Modifiers: ModifierShift}, "linux") {
			t.Fatal("linux BiDi soft-wrap Shift+End must be consumed")
		}
		if sel := st.PeekSelection(); sel.Anchor != 1 || sel.Focus != bidiEnd0 || st.affinity != text.AffinityBefore || visualLineIndex(sel.Focus, st.affinity) != 0 {
			t.Fatalf("linux BiDi soft-wrap Shift+End: sel=%+v aff=%v line=%d, want {1 %d} AffinityBefore line=0",
				sel, st.affinity, visualLineIndex(sel.Focus, st.affinity), bidiEnd0)
		}

		// Stale !hasFreshBlocks() PageDown/PageUp & Up/Down nil-safe fallbacks + scrollEditableViewportBy non-scrollable early return + fallback editablePageHeight.
		st.SetText("stale0\nstale1\nstale2") // layoutTextRev != textRev -> !hasFreshBlocks()
		st.SetSelection(CollapsedSelection(8))
		if !dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyDown}, "linux") || !dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyUp}, "linux") {
			t.Fatal("stale Up/Down hard-line fallback failed")
		}
		if !dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyPageDown, Modifiers: ModifierShift}, "linux") || st.PeekSelection().Focus != len(st.PeekText()) {
			t.Fatalf("stale Shift+PageDown fallback failed: sel=%+v", st.PeekSelection())
		}
		if !dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyPageUp}, "linux") || st.PeekSelection().Focus != 0 {
			t.Fatalf("stale PageUp fallback failed: sel=%+v", st.PeekSelection())
		}
		// Non-scrollable scrollEditableViewportBy early return & editablePageHeight contentRect fallback.
		origFlags := edNode.flags
		origVP := edNode.scrollCold().viewport
		edNode.flags &^= flagScrollable
		edNode.scrollCold().viewport = Size{}
		_ = editablePageHeight(edNode)
		hc.win.scrollEditableViewportBy(hc.win.pipeline.tree, edNode, 10)
		edNode.flags = origFlags
		edNode.scrollCold().viewport = origVP

		// dispatchKeyL5Scroll skips kindEditableText directly (never scrolls outer ScrollView).
		if hc.win.dispatchKeyL5Scroll(hc.win.pipeline.tree, edID, KeyEvent{Key: KeyPageDown}) {
			t.Fatal("dispatchKeyL5Scroll must skip kindEditableText")
		}
		if outerCtrl.Offset().Y != 0 {
			t.Fatalf("outer ScrollView must not scroll on editable keys, got %v", outerCtrl.Offset().Y)
		}
	})

	t.Run("preferredX_cleared_on_runtime_layout_direction_toggle", func(t *testing.T) {
		neutralText := "123456789012345\n12\n123456789012345\n123456789012345\n123456789012345\n123456789012345\n"
		st := NewTextFieldState(neutralText)
		app := NewApp()
		app.SetLayoutDirection(LayoutDirectionLeftToRight)
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: MultiLine(3, 3),
			}).ID("ed_dir").Style(NewStyle().Width(260).Height(72).Build())
		}), app, 320, 160, 1, LayoutDirectionAutomatic, true)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("ed_dir")
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		ec := edNode.editableCold()
		hc.Focus(uint64(edID))

		// 1. Start LTR, step Down from col 12 of line 0 onto short line "12" to establish LTR preferredX.
		st.SetSelection(CollapsedSelection(12))
		hc.Settle()
		dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyDown}, "linux")
		hc.Settle()
		if !ec.preferredX.valid {
			t.Fatal("expected valid LTR preferredX on short line")
		}
		staleLTRX := ec.preferredX.x

		// Flip runtime LayoutDirection LTR -> RTL; preferredX must clear and incremental oracle must match.
		app.SetLayoutDirection(LayoutDirectionRightToLeft)
		hc.Settle()
		if edNode.effectiveLayoutDir() != LayoutDirectionRightToLeft {
			t.Fatalf("effectiveLayoutDir = %v, want RTL", edNode.effectiveLayoutDir())
		}
		if ec.preferredX.valid {
			t.Fatalf("LTR->RTL flip must clear preferredX, got %+v", ec.preferredX)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}

		scale := normalizeScale(ec.resolvedSig.scale)
		shiftFn := ec.lineShiftFunc(max(ec.resolvedSig.contentW, 0), scale)
		freshRTLX, _ := ec.blocks.Caret(st.PeekSelection().Focus, st.affinity, shiftFn)
		wantDownRTL, _ := ec.blocks.VerticalAt(st.PeekSelection().Focus, st.affinity, 1, freshRTLX, shiftFn)
		staleDownLTR, _ := ec.blocks.VerticalAt(st.PeekSelection().Focus, st.affinity, 1, staleLTRX*scale, shiftFn)
		if wantDownRTL == staleDownLTR {
			t.Fatalf("test setup requires distinct RTL (%d) vs stale LTR (%d) Down targets (freshX=%v staleX=%v)",
				wantDownRTL, staleDownLTR, freshRTLX, staleLTRX*scale)
		}
		dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyDown}, "linux")
		hc.Settle()
		if got := st.PeekSelection().Focus; got != wantDownRTL {
			t.Fatalf("Down after LTR->RTL flip landed at %d, want fresh RTL %d (stale LTR=%d)", got, wantDownRTL, staleDownLTR)
		}
		if !ec.preferredX.valid {
			t.Fatal("expected valid RTL preferredX after RTL Down")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}

		// 2. Flip back RTL -> LTR (clears RTL preferredX), re-establish LTR preferredX, flip LTR -> RTL, verify PageDown.
		app.SetLayoutDirection(LayoutDirectionLeftToRight)
		hc.Settle()
		if ec.preferredX.valid {
			t.Fatalf("RTL->LTR flip must clear preferredX, got %+v", ec.preferredX)
		}
		st.SetSelection(CollapsedSelection(12))
		hc.Settle()
		dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyDown}, "linux")
		hc.Settle()
		if !ec.preferredX.valid {
			t.Fatal("expected valid LTR preferredX before PageDown RTL toggle")
		}
		staleLTRX2 := ec.preferredX.x
		app.SetLayoutDirection(LayoutDirectionRightToLeft)
		hc.Settle()
		if ec.preferredX.valid {
			t.Fatalf("second LTR->RTL flip must clear preferredX, got %+v", ec.preferredX)
		}
		scale = normalizeScale(ec.resolvedSig.scale)
		shiftFn = ec.lineShiftFunc(max(ec.resolvedSig.contentW, 0), scale)
		pageH := editablePageHeight(edNode)
		lineH := ec.blocks.LineHeight() / scale
		pageLines := min(max(1, int(math.Floor(float64(pageH)/float64(lineH)))), max(1, ec.blocks.LineCount()))
		freshRTLX2, _ := ec.blocks.Caret(st.PeekSelection().Focus, st.affinity, shiftFn)
		wantPageRTL, _ := ec.blocks.VerticalAt(st.PeekSelection().Focus, st.affinity, pageLines, freshRTLX2, shiftFn)
		stalePageLTR, _ := ec.blocks.VerticalAt(st.PeekSelection().Focus, st.affinity, pageLines, staleLTRX2*scale, shiftFn)
		if wantPageRTL == stalePageLTR {
			t.Fatalf("test setup requires distinct RTL (%d) vs stale LTR (%d) PageDown targets", wantPageRTL, stalePageLTR)
		}
		dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyPageDown}, "linux")
		hc.Settle()
		if got := st.PeekSelection().Focus; got != wantPageRTL {
			t.Fatalf("PageDown after LTR->RTL flip landed at %d, want fresh RTL %d (stale LTR=%d)", got, wantPageRTL, stalePageLTR)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}

		// 3. Dynamic-style editable toggling own LayoutDirection via signal covers resolveDynamicNodeStyle.
		stDyn := NewTextFieldState(neutralText)
		dirSig := NewState(LayoutDirectionLeftToRight)
		hcDyn := newEditableTestHC(Func(func(cx *Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stDyn,
				LineLimits: MultiLine(3, 3),
			}).ID("ed_dyn_dir").Style(
				NewStyle().Width(260).Height(72).LayoutDirection(dirSig.Get(cx)).
					Focus(NewStyle().BorderWidth(1).Build()).Build(),
			)
		}), nil, 320, 160, 1, LayoutDirectionLeftToRight, true)
		defer hcDyn.Close()

		dynID, _ := hcDyn.win.pipeline.tree.lookupByID("ed_dyn_dir")
		dynNode := hcDyn.win.pipeline.tree.arena.resolve(dynID)
		dynEC := dynNode.editableCold()
		hcDyn.Focus(uint64(dynID))
		stDyn.SetSelection(CollapsedSelection(12))
		hcDyn.Settle()
		dispatchEditableKeyOS(hcDyn, dynID, KeyEvent{Key: KeyDown}, "linux")
		hcDyn.Settle()
		if !dynEC.preferredX.valid {
			t.Fatal("expected valid preferredX on dynamic-style editable before dir flip")
		}
		dirSig.Set(LayoutDirectionRightToLeft)
		hcDyn.Settle()
		if dynNode.effectiveLayoutDir() != LayoutDirectionRightToLeft || dynEC.preferredX.valid {
			t.Fatalf("dynamic-style LTR->RTL flip failed: dir=%v pref=%+v", dynNode.effectiveLayoutDir(), dynEC.preferredX)
		}
		if err := hcDyn.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("editable_line_edge_table", func(t *testing.T) {
		// Independent literal table-driven verification of editableLineEdge across all 4 boundary classes:
		// hard break, paragraph end, LTR soft wrap, and BiDi soft wrap.
		cases := []struct {
			name      string
			text      string
			pos       int
			toEnd     bool
			wantAff   text.Affinity
			wantExact int // >= 0 for exact literal byte offset; -1 for soft-wrap derived from Lines[0].End
			softPrev  bool
		}{
			{name: "hard_break_end", text: "first line\nsecond line", pos: 2, toEnd: true, wantAff: text.AffinityStrong, wantExact: 10},
			{name: "hard_break_line1_start", text: "first line\nsecond line", pos: 15, toEnd: false, wantAff: text.AffinityStrong, wantExact: 11},
			{name: "paragraph_end", text: "single para", pos: 3, toEnd: true, wantAff: text.AffinityStrong, wantExact: 11},
			{name: "ltr_soft_wrap_end", text: "alpha-beta-gamma-delta-epsilon-zeta-eta-theta-iota-kappa-lambda-mu-nu-xi-omicron-pi-rho-sigma", pos: 2, toEnd: true, wantAff: text.AffinityStrong, wantExact: -1, softPrev: true},
			{name: "bidi_soft_wrap_end", text: "abcde שלום-שלום-שלום-שלום-שלום-שלום-שלום-שלום", pos: 1, toEnd: true, wantAff: text.AffinityBefore, wantExact: -1, softPrev: false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st := NewTextFieldState(tc.text)
				hc := newEditableTestHC(Func(func(*Cx) Element {
					return EditableText(EditableTextSpec{
						State:      st,
						LineLimits: MultiLine(3, 4),
					}).ID("ed").Style(NewStyle().Width(220).Height(80).Build())
				}), nil, 300, 160, 1, LayoutDirectionLeftToRight, true)
				defer hc.Close()

				edID, _ := hc.win.pipeline.tree.lookupByID("ed")
				ec := hc.win.pipeline.tree.arena.resolve(edID).editableCold()
				wantPos := tc.wantExact
				if wantPos < 0 {
					p0, _, _ := ec.blocks.Paragraph(0)
					if len(p0.Lines) < 2 {
						t.Fatalf("%s: expected >= 2 wrapped visual lines, got %d", tc.name, len(p0.Lines))
					}
					wantPos = p0.Lines[0].End
					if tc.softPrev {
						wantPos = text.PrevGrapheme(tc.text, wantPos)
					}
				}
				gotPos, gotAff := editableLineEdge(ec, tc.pos, text.AffinityStrong, tc.toEnd)
				if gotPos != wantPos || gotAff != tc.wantAff {
					t.Fatalf("%s: editableLineEdge(%d, toEnd=%v) = (%d, %v), want (%d, %v)",
						tc.name, tc.pos, tc.toEnd, gotPos, gotAff, wantPos, tc.wantAff)
				}
			})
		}
	})
}

func TestEditableUAX29WordNavigationAndDelete(t *testing.T) {
	// Independent hardcoded UAX #29 (UCD 18.0.0) literal oracle (never self-tested via text.NextWordEnd/PrevWordStart).
	samples := []struct {
		name        string
		text        string
		start       int
		wantNext    int
		wantPrev    int
		wantDelFwd  string
		wantDelBack string
	}{
		{
			name:        "contraction",
			text:        "don't stop",
			start:       0,
			wantNext:    5,
			wantPrev:    0,
			wantDelFwd:  " stop",
			wantDelBack: "don't ",
		},
		{
			name:        "decimal",
			text:        "3.14 end",
			start:       0,
			wantNext:    4,
			wantPrev:    0,
			wantDelFwd:  " end",
			wantDelBack: "3.14 ",
		},
		{
			name:        "decimal_across_space",
			text:        "pi 3.14 end",
			start:       2,
			wantNext:    7,
			wantPrev:    3,
			wantDelFwd:  "pi end",
			wantDelBack: "pi 3.14 ",
		},
		{
			name:        "cjk",
			text:        "你好世界 hello",
			start:       0,
			wantNext:    3,
			wantPrev:    0,
			wantDelFwd:  "好世界 hello",
			wantDelBack: "你好世界 ",
		},
		{
			name:        "emoji_zwj",
			text:        "👨‍👩‍👧‍👦 ok",
			start:       0,
			wantNext:    25,
			wantPrev:    0,
			wantDelFwd:  " ok",
			wantDelBack: "👨‍👩‍👧‍👦 ",
		},
		{
			name:        "combining",
			text:        "cafe\u0301 test",
			start:       0,
			wantNext:    6,
			wantPrev:    0,
			wantDelFwd:  " test",
			wantDelBack: "cafe\u0301 ",
		},
	}
	for _, tc := range samples {
		t.Run(tc.name, func(t *testing.T) {
			st := NewTextFieldState(tc.text)
			hc := newEditableTestHC(Func(func(*Cx) Element {
				return EditableText(EditableTextSpec{
					State:      st,
					LineLimits: SingleLine(),
				}).ID("w").Style(NewStyle().Width(240).Height(30).Build())
			}), nil, 300, 100, 1, LayoutDirectionLeftToRight, true)
			defer hc.Close()

			edID, _ := hc.win.pipeline.tree.lookupByID("w")
			hc.Focus(uint64(edID))
			st.SetSelection(CollapsedSelection(tc.start))
			hc.Settle()

			// Forward Opt+Right (darwin) matches independent UAX #29 word end byte offset.
			if !dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyRight, Modifiers: ModifierAlt}, "darwin") {
				t.Fatal("darwin Opt+Right not handled")
			}
			if got := st.PeekSelection().Focus; got != tc.wantNext {
				t.Fatalf("%s Opt+Right = %d, want %d", tc.name, got, tc.wantNext)
			}

			// Backward Ctrl+Left (linux) matches independent UAX #29 word start byte offset.
			if !dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyLeft, Modifiers: ModifierControl}, "linux") {
				t.Fatal("linux Ctrl+Left not handled")
			}
			if got := st.PeekSelection().Focus; got != tc.wantPrev {
				t.Fatalf("%s Ctrl+Left = %d, want %d", tc.name, got, tc.wantPrev)
			}

			// Forward word delete (Opt+Delete) from tc.start produces exact literal text.
			st.SetSelection(CollapsedSelection(tc.start))
			hc.Settle()
			if !dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyDelete, Modifiers: ModifierAlt}, "darwin") {
				t.Fatal("darwin Opt+Delete not handled")
			}
			if got := st.PeekText(); got != tc.wantDelFwd {
				t.Fatalf("%s Opt+Delete = %q, want %q", tc.name, got, tc.wantDelFwd)
			}

			// Backward word delete (Ctrl+Backspace) from end produces exact literal text.
			st.SetText(tc.text)
			st.SetSelection(CollapsedSelection(len(tc.text)))
			hc.Settle()
			if !dispatchEditableKeyOS(hc, edID, KeyEvent{Key: KeyBackspace, Modifiers: ModifierControl}, "linux") {
				t.Fatal("linux Ctrl+Backspace not handled")
			}
			if got := st.PeekText(); got != tc.wantDelBack {
				t.Fatalf("%s Ctrl+Backspace = %q, want %q", tc.name, got, tc.wantDelBack)
			}
		})
	}
}

func TestEditableCaretRevealRovingActiveBeforeSummaryPhase(t *testing.T) {
	t.Parallel()

	t.Run("mount_roving_active_editable_reveals_caret_in_single_frame", func(t *testing.T) {
		t.Parallel()
		textVal := makeNumberedLines(30)
		mountRoving := NewState(false)
		edKey := NewGlobalKey()
		outRef := NewRef()
		edRef := NewRef()
		st := NewTextFieldState(textVal)
		ctrl := NewScrollController()

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  240,
			Height: 180,
			Root: Func(func(cx *Cx) Element {
				edEl := GlobalKeyed(edKey,
					EditableText(EditableTextSpec{
						State:            st,
						LineLimits:       MultiLine(3, 4),
						ScrollController: ctrl,
					}).ID("ed1").Ref(edRef).Style(NewStyle().Width(180).Height(70).Build()),
				)
				if !mountRoving.Get(cx) {
					return Column(
						Div().ID("outside").Ref(outRef).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
						edEl,
					).Style(NewStyle().Width(240).Height(180).Build())
				}
				return Div().Style(NewStyle().Width(240).Height(180).Build()).Child(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal},
						Column(
							Div().ID("btn0").Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
							Div().Style(NewStyle().Width(200).Height(80).Build()).Child(
								RovingActive(edEl),
							),
						),
					),
				)
			}),
		})
		defer hc.Close()
		hc.Frame()

		liveCx := hc.win.pipeline.tree.baseCx()
		outRef.Focus(liveCx)
		hc.Frame()
		if hc.win.focus.nodeID != outRef.NodeID() {
			t.Fatalf("precondition failed: outside focus = %d, want %d", hc.win.focus.nodeID, outRef.NodeID())
		}

		edID := edRef.NodeID()
		st.SetSelection(CollapsedSelection(len(textVal)))
		mountRoving.Set(true)
		hc.win.enqueueRevealEditableCaret(edID)
		hc.Frame()

		if hc.win.focus.nodeID != edRef.NodeID() {
			t.Fatalf("mount focus = %d, want editable1 %d", hc.win.focus.nodeID, edRef.NodeID())
		}
		if ctrl.Offset().Y <= 0 {
			t.Fatalf("mount caret reveal dropped: scroll offset Y = %v, want > 0", ctrl.Offset().Y)
		}
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("mount VerifyIncremental failed: %v", err)
		}
	})

	t.Run("same_frame_toggle_roving_active_editable_reveals_caret", func(t *testing.T) {
		t.Parallel()
		textVal := makeNumberedLines(30)
		hideOutside := NewState(false)
		activeSecond := NewState(false)
		outRef := NewRef()
		edRef := NewRef()
		st := NewTextFieldState(textVal)
		ctrl := NewScrollController()

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  240,
			Height: 180,
			Root: Func(func(cx *Cx) Element {
				var ed Element = EditableText(EditableTextSpec{
					State:            st,
					LineLimits:       MultiLine(3, 4),
					ScrollController: ctrl,
				}).ID("ed1").Ref(edRef).Style(NewStyle().Width(180).Height(70).Build())
				if activeSecond.Get(cx) {
					ed = RovingActive(ed)
				}
				var outside Element
				if !hideOutside.Get(cx) {
					outside = Div().ID("outside").Ref(outRef).Focusable(true).Style(NewStyle().Width(40).Height(20).Build())
				}
				return Column(
					outside,
					RovingGroup(RovingOptions{Orientation: RovingHorizontal},
						Column(
							Div().ID("btn0").Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
							// Nested same-orientation subgroup wrapped in outer RovingActive tests
							// nodeHasOwnRovingActive, subtreeHasOwnRovingActive, and firstRovingActiveSlot pre-summary.
							RovingActive(
								RovingGroup(RovingOptions{Orientation: RovingHorizontal},
									Column(
										Div().ID("btnInner").Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
										Div().Style(NewStyle().Width(200).Height(80).Build()).Child(ed),
									),
								),
							),
						),
					),
				).Style(NewStyle().Width(240).Height(180).Build())
			}),
		})
		defer hc.Close()
		hc.Frame()

		liveCx := hc.win.pipeline.tree.baseCx()
		outRef.Focus(liveCx)
		hc.Frame()
		if hc.win.focus.nodeID != outRef.NodeID() {
			t.Fatalf("precondition failed: outside focus = %d, want %d", hc.win.focus.nodeID, outRef.NodeID())
		}

		hideOutside.Set(true)
		activeSecond.Set(true)
		st.SetSelection(CollapsedSelection(len(textVal)))
		hc.win.enqueueRevealEditableCaret(edRef.NodeID())
		hc.Frame()

		if hc.win.focus.nodeID != edRef.NodeID() {
			t.Fatalf("toggle focus = %d, want editable1 %d", hc.win.focus.nodeID, edRef.NodeID())
		}
		if ctrl.Offset().Y <= 0 {
			t.Fatalf("toggle caret reveal dropped: scroll offset Y = %v, want > 0", ctrl.Offset().Y)
		}
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("toggle VerifyIncremental failed: %v", err)
		}
	})
}

func TestEditableExcludeFocusPointerAndCursorGuard(t *testing.T) {
	t.Parallel()

	textVal := makeNumberedLines(30)
	exclude := NewState(true)
	clicks := 0
	st := NewTextFieldState(textVal)
	ctrl := NewScrollController()
	edRef := NewRef()

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:  240,
		Height: 180,
		Root: Func(func(cx *Cx) Element {
			return Div().
				OnClick(func(*Cx) { clicks++ }).
				Style(NewStyle().Width(220).Height(140).Cursor(CursorPointer).Build()).
				Child(
					Div().
						ExcludeFocus(exclude.Get(cx)).
						Style(NewStyle().Width(200).Height(80).Build()).
						Child(
							EditableText(EditableTextSpec{
								State:            st,
								LineLimits:       MultiLine(3, 4),
								ScrollController: ctrl,
							}).ID("ed-ex").Ref(edRef).Style(NewStyle().Width(180).Height(70).Build()),
						),
				)
		}),
	})
	defer hc.Close()
	hc.Frame()

	initSel := st.PeekSelection()
	initOff := ctrl.Offset()

	// Excluded EditableText must not force CursorText, mutate selection/scroll, start drag/edge-scroll, or swallow parent OnClick.
	hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 40, 30))
	if hc.win.cursor.committed != CursorPointer {
		t.Fatalf("cursor over ExcludeFocus EditableText = %v, want CursorPointer (not CursorText)", hc.win.cursor.committed)
	}
	hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 40, 30))
	hc.win.sendPointer(mouseEv(PointerMove, PointerButtonPrimary, 120, 120))
	if hc.win.input.editable.drag.active {
		t.Fatal("ExcludeFocus EditableText unexpectedly started editable.drag")
	}
	if hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
		t.Fatal("ExcludeFocus EditableText unexpectedly armed edge-scroll timer")
	}
	hc.win.sendPointer(mouseEv(PointerMove, PointerButtonPrimary, 60, 35))
	hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 60, 35))
	if st.PeekSelection() != initSel || ctrl.Offset() != initOff {
		t.Fatalf("ExcludeFocus EditableText mutated state: sel=%+v (want %+v) off=%+v (want %+v)",
			st.PeekSelection(), initSel, ctrl.Offset(), initOff)
	}
	if clicks != 1 {
		t.Fatalf("parent OnClick count = %d, want 1", clicks)
	}

	// Dynamic toggle: enable editable interaction, populate lastClick + active drag + edge-scroll timer, then toggle ExcludeFocus(true).
	exclude.Set(false)
	hc.Frame()
	hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 40, 30))
	if hc.win.cursor.committed != CursorText {
		t.Fatalf("cursor over active EditableText = %v, want CursorText", hc.win.cursor.committed)
	}
	hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 40, 30))
	hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 40, 30))
	if !hc.win.input.editable.lastClick.targetID.Valid() {
		t.Fatal("precondition failed: lastClick not recorded for active EditableText")
	}
	hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 40, 30))
	hc.win.sendPointer(mouseEv(PointerMove, PointerButtonPrimary, 120, 120))
	if !hc.win.input.editable.drag.active {
		t.Fatal("precondition failed: active drag did not start")
	}
	if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
		t.Fatal("precondition failed: edge-scroll timer not armed during drag below bounds")
	}

	exclude.Set(true)
	hc.Frame()
	if hc.win.input.editable.lastClick.targetID.Valid() {
		t.Fatal("dynamic ExcludeFocus(true) did not clear editable lastClick")
	}
	if hc.win.input.editable.drag.active {
		t.Fatal("dynamic ExcludeFocus(true) did not stop active editable drag")
	}
	if hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
		t.Fatal("dynamic ExcludeFocus(true) did not disarm edge-scroll timer")
	}
	hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 120, 120))
	hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 40, 30))
	if hc.win.cursor.committed != CursorPointer {
		t.Fatalf("cursor after dynamic ExcludeFocus(true) = %v, want CursorPointer", hc.win.cursor.committed)
	}
	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed after dynamic ExcludeFocus toggle: %v", err)
	}
}

package core

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

func sendEditMouseDown(hc *headlessCore, pos Point, mods Modifiers, clicks int) {
	hc.win.sendPointer(PointerEvent{
		Phase:     PointerDown,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Primary:   true,
		Button:    PointerButtonPrimary,
		Buttons:   PointerButtonsPrimary,
		Modifiers: mods,
		Clicks:    clicks,
		Position:  pos,
	})
}

func sendEditMouseMove(hc *headlessCore, pos Point) {
	hc.win.sendPointer(PointerEvent{
		Phase:     PointerMove,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Primary:   true,
		Buttons:   PointerButtonsPrimary,
		Position:  pos,
	})
}

func sendEditMouseUp(hc *headlessCore, pos Point) {
	hc.win.sendPointer(PointerEvent{
		Phase:     PointerUp,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Primary:   true,
		Button:    PointerButtonPrimary,
		Position:  pos,
	})
}

func scrollCtrlTo(hc *headlessCore, ctrl *ScrollController, pt Point) {
	ctrl.ScrollTo(&Cx{app: hc.win.app, win: hc.win}, pt, ScrollOptions{})
	hc.Settle()
}

func newManualClockEditableHC(root Element, w, h, scale float32) *headlessCore {
	return newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                w,
		Height:               h,
		Scale:                scale,
		ManualClock:          true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
}

func TestEditablePointerHitMultiClickAndDragSelection(t *testing.T) {
	t.Run("unfocused_click_multiclick_shift_and_drag_modes", func(t *testing.T) {
		st := NewTextFieldState("hello world! foo\nsecond line here\n")
		ctrl := NewScrollController()
		hc := newManualClockEditableHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:            st,
				LineLimits:       MultiLine(3, 5),
				ScrollController: ctrl,
			}).ID("ed").Style(NewStyle().Width(260).Height(90).Padding(4).Build())
		}), 320, 200, 1)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		b := edNode.bounds
		ptWord := Point{X: b.X + 16, Y: b.Y + 12}

		// 1. Unfocused click focuses editor and accepts keyboard typing after Settle.
		sendEditMouseDown(hc, ptWord, ModifierNone, 0)
		sendEditMouseUp(hc, ptWord)
		hc.Settle()
		if hc.FocusedNode() != uint64(edID) {
			t.Fatalf("click unfocused editable did not focus: got %d want %d", hc.FocusedNode(), edID)
		}

		// 2. Multi-click progression across Frame() with ev.Clicks==0:
		// 1=char, 2=word, 3=paragraph, 4=char (mod 3).
		hc.Advance(600 * time.Millisecond)
		sendEditMouseDown(hc, ptWord, ModifierNone, 0)
		sendEditMouseUp(hc, ptWord)
		hc.Frame() // Frame() must preserve editable.lastClick!
		if !st.PeekSelection().Collapsed() {
			t.Fatalf("1st click must collapse selection, got %+v", st.PeekSelection())
		}
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, ptWord, ModifierNone, 0)
		sendEditMouseUp(hc, ptWord)
		rng2 := st.PeekSelection().Range()
		if st.PeekText()[rng2.Start:rng2.End] != "hello" {
			t.Fatalf("2nd click selected %q, want \"hello\"", st.PeekText()[rng2.Start:rng2.End])
		}
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, ptWord, ModifierNone, 0)
		sendEditMouseUp(hc, ptWord)
		rng3 := st.PeekSelection().Range()
		if st.PeekText()[rng3.Start:rng3.End] != "hello world! foo\n" {
			t.Fatalf("3rd click selected %q, want first paragraph", st.PeekText()[rng3.Start:rng3.End])
		}
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, ptWord, ModifierNone, 0)
		sendEditMouseUp(hc, ptWord)
		if !st.PeekSelection().Collapsed() {
			t.Fatalf("4th click (mod 3) must return to char caret, got %+v", st.PeekSelection())
		}

		// 3. Shift+click extends selection and clears lastClick so immediate next click is single click.
		st.SetSelection(CollapsedSelection(0))
		hc.Settle()
		shiftPt := Point{X: b.X + 70, Y: b.Y + 12}
		sendEditMouseDown(hc, shiftPt, ModifierShift, 0)
		sendEditMouseUp(hc, shiftPt)
		if st.PeekSelection().Anchor != 0 || st.PeekSelection().Focus <= 0 {
			t.Fatalf("Shift+click did not extend from anchor 0: %+v", st.PeekSelection())
		}
		sendEditMouseDown(hc, shiftPt, ModifierNone, 0)
		sendEditMouseUp(hc, shiftPt)
		if !st.PeekSelection().Collapsed() {
			t.Fatalf("click after Shift+click must not escalate to double-click: %+v", st.PeekSelection())
		}

		// 4. Programmatic SetText+Frame invalidates lastClick via textRev; scrolling invalidates via targetScroll.
		hc.Advance(600 * time.Millisecond)
		sendEditMouseDown(hc, ptWord, ModifierNone, 0)
		sendEditMouseUp(hc, ptWord)
		st.SetText("alpha beta gamma\nsecond line\nthird\nfourth\nfifth\nsixth\n")
		hc.Settle()
		sendEditMouseDown(hc, ptWord, ModifierNone, 0)
		sendEditMouseUp(hc, ptWord)
		if !st.PeekSelection().Collapsed() {
			t.Fatalf("SetText+Frame must invalidate editable.lastClick: %+v", st.PeekSelection())
		}

		hc.SendWheel(corebridge.WheelInput{PositionX: ptWord.X, PositionY: ptWord.Y, DeltaY: 20})
		hc.Settle()
		sendEditMouseDown(hc, ptWord, ModifierNone, 0)
		sendEditMouseUp(hc, ptWord)
		if !st.PeekSelection().Collapsed() {
			t.Fatalf("own scroll must invalidate editable.lastClick: %+v", st.PeekSelection())
		}

		// 4b. Dragging beyond click tolerance (or changing selection) clears editable.lastClick so a follow-up click
		// within 500ms at the same position never escalates to double-click word selection (P2-1).
		hc.Advance(600 * time.Millisecond)
		sendEditMouseDown(hc, ptWord, ModifierNone, 0)
		sendEditMouseMove(hc, Point{X: ptWord.X + 40, Y: ptWord.Y})
		sendEditMouseMove(hc, ptWord)
		sendEditMouseUp(hc, ptWord)
		if hc.win.input.editable.lastClick.count != 0 {
			t.Fatalf("dragging past click tolerance must clear editable.lastClick, got %+v", hc.win.input.editable.lastClick)
		}
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, ptWord, ModifierNone, 0)
		sendEditMouseUp(hc, ptWord)
		if !st.PeekSelection().Collapsed() {
			t.Fatalf("click within 500ms after drag must stay collapsed, got %+v", st.PeekSelection())
		}

		// 5. Platform multi-click (rawClicks=1 -> 2) word drag forward, backward, and back inside initial anchor unit.
		hc.SendWheel(corebridge.WheelInput{PositionX: ptWord.X, PositionY: ptWord.Y, DeltaY: -5000})
		hc.Settle()
		ptMid := Point{X: b.X + 55, Y: b.Y + 12} // inside "beta"
		sendEditMouseDown(hc, ptMid, ModifierNone, 1)
		sendEditMouseUp(hc, ptMid)
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, ptMid, ModifierNone, 2)
		initSel := st.PeekSelection()
		if initSel.Collapsed() {
			t.Fatal("consecutive rawClicks=1->2 must select word")
		}
		// Forward extend right.
		sendEditMouseMove(hc, Point{X: b.X + 120, Y: b.Y + 12})
		if st.PeekSelection().Focus <= initSel.Focus {
			t.Fatalf("forward word drag failed: init=%+v now=%+v", initSel, st.PeekSelection())
		}
		// Backward extend left.
		sendEditMouseMove(hc, Point{X: b.X + 8, Y: b.Y + 12})
		if st.PeekSelection().Anchor != initSel.Focus || st.PeekSelection().Focus >= initSel.Anchor {
			t.Fatalf("backward word drag failed: init=%+v now=%+v", initSel, st.PeekSelection())
		}
		// Return inside initial word unit -> preserves full anchor word.
		sendEditMouseMove(hc, ptMid)
		if st.PeekSelection() != initSel {
			t.Fatalf("word drag back inside anchor unit: got %+v want %+v", st.PeekSelection(), initSel)
		}
		sendEditMouseUp(hc, ptMid)

		// 6. Paragraph drag (rawClicks=1 -> 2 -> 3) & char drag + Leave/Key/Text clearing lastClick.
		hc.Advance(600 * time.Millisecond)
		sendEditMouseDown(hc, ptMid, ModifierNone, 1)
		sendEditMouseUp(hc, ptMid)
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, ptMid, ModifierNone, 2)
		sendEditMouseUp(hc, ptMid)
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, ptMid, ModifierNone, 3)
		sendEditMouseMove(hc, Point{X: b.X + 40, Y: b.Y + 34})
		if st.PeekSelection().Range().End <= len("alpha beta gamma\n") {
			t.Fatalf("paragraph drag did not extend into second paragraph: %+v", st.PeekSelection())
		}
		sendEditMouseUp(hc, Point{X: b.X + 40, Y: b.Y + 34})

		// Leave clears lastClick; Key clears lastClick; Text clears lastClick.
		sendEditMouseDown(hc, ptWord, ModifierNone, 0)
		sendEditMouseUp(hc, ptWord)
		hc.win.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerMouse, PointerID: MousePointerID, Position: ptWord})
		sendEditMouseDown(hc, ptWord, ModifierNone, 0)
		sendEditMouseUp(hc, ptWord)
		if !st.PeekSelection().Collapsed() {
			t.Fatal("PointerLeave must clear editable.lastClick")
		}
		hc.win.sendKey(KeyEvent{Key: KeyRight})
		sendEditMouseDown(hc, ptWord, ModifierNone, 0)
		sendEditMouseUp(hc, ptWord)
		if !st.PeekSelection().Collapsed() {
			t.Fatal("dispatchKeyEvent must clear editable.lastClick")
		}
		hc.SendText("x")
		hc.Settle()
		sendEditMouseDown(hc, ptWord, ModifierNone, 0)
		sendEditMouseUp(hc, ptWord)
		if !st.PeekSelection().Collapsed() {
			t.Fatal("dispatchTextEvent must clear editable.lastClick")
		}

		// Unit tests for editableWordRangeAt & editableUnitRange edge cases:
		// empty, punctuation/space fallback to WordAt, end-of-text trailing punctuation, single-line paragraph.
		if a, z := editableWordRangeAt("", 0); a != 0 || z != 0 {
			t.Fatalf("empty word range = (%d,%d)", a, z)
		}
		if a, z := editableWordRangeAt("a   b", 2); a != 1 || z != 4 {
			t.Fatalf("space word range = (%d,%d), want (1,4)", a, z)
		}
		if a, z := editableWordRangeAt("hi!", 3); a != 2 || z != 3 {
			t.Fatalf("trailing punct word range = (%d,%d), want (2,3)", a, z)
		}
		if a, z := editableUnitRange("abc def", 2, false, false, editableSelectParagraph); a != 0 || z != 7 {
			t.Fatalf("single-line paragraph range = (%d,%d), want (0,7)", a, z)
		}
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("short_move_within_4px_clears_lastClick", func(t *testing.T) {
		// Independently verify editable_pointer.go:238-240 (nextSel != state.sel clears lastClick)
		// with total pointer travel <= 4px (distSq <= doubleClickMaxDistSq) so L224 distance guard does NOT fire.
		st := NewTextFieldState("hello world")
		hc := newManualClockEditableHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: MultiLine(2, 3),
			}).ID("ed").Style(NewStyle().Width(240).Height(70).Padding(4).Build())
		}), 300, 140, 1)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		ec := edNode.editableCold()
		_, contentRect, pad := editablePaddingAndContentRect(edNode)
		wb, _ := nodeWindowBounds(hc.win.pipeline.tree, edNode)
		contentX := contentRect.X + (wb.X - edNode.bounds.X)
		padBox, _, _ := editablePaddingAndContentRect(edNode)
		textOriginY := padBox.Y + (wb.Y - edNode.bounds.Y) + pad[0]
		scale := normalizeScale(hc.win.pipeline.tree.presentedScale)
		shiftFn := ec.lineShiftFunc(max(contentRect.Width, 0), scale)
		caret0Px, caret0YPx := ec.blocks.Caret(0, text.AffinityStrong, shiftFn)
		caret1Px, _ := ec.blocks.Caret(1, text.AffinityStrong, shiftFn)
		// Hit-testing splits at the midpoint of glyph 0 ("h"), so +/-1.5px across midpoint
		// crosses from offset 0 to offset 1 within 3px (distSq=9 <= doubleClickMaxDistSq=16).
		midX := contentX + (caret0Px+caret1Px)/(2*scale)
		y := textOriginY + caret0YPx/scale + 4

		startPt := Point{X: midX - 1.5, Y: y}
		endPt := Point{X: midX + 1.5, Y: y}
		if d2 := distSq(endPt, startPt); d2 > doubleClickMaxDistSq {
			t.Fatalf("test setup travel distSq=%v must stay <= doubleClickMaxDistSq(%v)", d2, doubleClickMaxDistSq)
		}

		hc.Advance(600 * time.Millisecond)
		sendEditMouseDown(hc, startPt, ModifierNone, 0)
		selAfterDown := st.PeekSelection()
		if hc.win.input.editable.lastClick.count != 1 {
			t.Fatalf("expected lastClick.count == 1 after down, got %d", hc.win.input.editable.lastClick.count)
		}
		sendEditMouseMove(hc, endPt)
		if st.PeekSelection() == selAfterDown || st.PeekSelection().Collapsed() {
			t.Fatalf("3px cross-boundary drag must change selection: down=%+v now=%+v", selAfterDown, st.PeekSelection())
		}
		if hc.win.input.editable.lastClick.count != 0 {
			t.Fatalf("selection change within 4px must clear editable.lastClick, got %+v", hc.win.input.editable.lastClick)
		}
		sendEditMouseUp(hc, endPt)
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, endPt, ModifierNone, 0)
		sendEditMouseUp(hc, endPt)
		if !st.PeekSelection().Collapsed() {
			t.Fatalf("click within 500ms after <=4px selection drag must stay collapsed, got %+v", st.PeekSelection())
		}
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("hit_offset_empty_hidden_stale_hidpi_outer_scroll_readonly_and_singleline_committed_scrollx", func(t *testing.T) {
		// 1. Empty text + hidden node + stale blocks + HiDPI 2x + outer ScrollView + ReadOnly.
		stML := NewTextFieldState("")
		outerCtrl := NewScrollController()
		hideEd := NewState(false)
		hcML := newManualClockEditableHC(Func(func(cx *Cx) Element {
			stStyle := NewStyle().Width(200).Height(90).Padding(4)
			if hideEd.Get(cx) {
				stStyle = stStyle.Hidden(true)
			}
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: outerCtrl,
				Child: Column(
					Div().Style(NewStyle().Width(200).Height(60).Build()),
					EditableText(EditableTextSpec{
						State:      stML,
						LineLimits: MultiLine(3, 5),
						ReadOnly:   true,
					}).ID("ro_ed").Style(stStyle.Build()),
					Div().Style(NewStyle().Width(200).Height(200).Build()),
				),
			}).Style(NewStyle().Width(240).Height(160).Build())
		}), 300, 220, 2)
		defer hcML.Close()

		roID, _ := hcML.win.pipeline.tree.lookupByID("ro_ed")
		roNode := hcML.win.pipeline.tree.arena.resolve(roID)
		// Empty text hit returns (0, Strong, true).
		if idx, _, ok := hcML.win.input.editableHitOffset(hcML.win.pipeline.tree, roNode, Point{X: 20, Y: 70}); !ok || idx != 0 {
			t.Fatalf("empty editableHitOffset = (%d, %v), want (0, true)", idx, ok)
		}
		// Set ReadOnly text, scroll outer ScrollView, click & drag selects on ReadOnly at 2x DPI.
		stML.SetText("readonly line one\nreadonly line two\n")
		hcML.Settle()
		hcML.SendWheel(corebridge.WheelInput{PositionX: 20, PositionY: 20, DeltaY: 40})
		hcML.Settle()
		wb, ok := nodeWindowBounds(hcML.win.pipeline.tree, roNode)
		if !ok {
			t.Fatal("expected visible window bounds")
		}
		sendEditMouseDown(hcML, Point{X: wb.X + 8, Y: wb.Y + 10}, ModifierNone, 0)
		sendEditMouseMove(hcML, Point{X: wb.X + 90, Y: wb.Y + 10})
		sendEditMouseUp(hcML, Point{X: wb.X + 90, Y: wb.Y + 10})
		if stML.PeekSelection().Collapsed() {
			t.Fatal("ReadOnly editable must support pointer drag selection")
		}
		// Stale multi-line blocks fallback (mutate text without Frame).
		stML.SetText("stale-new")
		stML.SetSelection(CollapsedSelection(4))
		if idx, _, ok := hcML.win.input.editableHitOffset(hcML.win.pipeline.tree, roNode, Point{X: wb.X + 10, Y: wb.Y + 10}); !ok || idx != 4 {
			t.Fatalf("stale multi-line editableHitOffset = (%d, %v), want (4, true)", idx, ok)
		}
		// Hidden node returns ok=false.
		hideEd.Set(true)
		hcML.Settle()
		if _, _, ok := hcML.win.input.editableHitOffset(hcML.win.pipeline.tree, roNode, Point{X: 10, Y: 10}); ok {
			t.Fatal("hidden node editableHitOffset must return ok=false")
		}

		// 2. Single-line overflowing unfocused committedScrollX + projToOrigOffset (contains '\n') + stale single-line fallback.
		stSL := NewTextFieldState("abc\ndefghijklmnopqrstuvwxyz0123456789")
		hcSL := newManualClockEditableHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stSL,
				LineLimits: SingleLine(),
			}).ID("sl").Style(NewStyle().Width(80).Height(28).Padding(2).Build())
		}), 200, 100, 1)
		defer hcSL.Close()
		slID, _ := hcSL.win.pipeline.tree.lookupByID("sl")
		slNode := hcSL.win.pipeline.tree.arena.resolve(slID)
		sb := slNode.bounds
		// Click inside unfocused single-line -> hits single-line editableHitOffset with projToOrigOffset.
		sendEditMouseDown(hcSL, Point{X: sb.X + 45, Y: sb.Y + 14}, ModifierNone, 0)
		sendEditMouseUp(hcSL, Point{X: sb.X + 45, Y: sb.Y + 14})
		hcSL.Settle()
		if stSL.PeekSelection().Focus <= 0 || stSL.PeekSelection().Focus > len(stSL.PeekText()) {
			t.Fatalf("single-line hit offset out of range: %+v", stSL.PeekSelection())
		}
		// Stale single-line fallback.
		stSL.SetText("fresh")
		stSL.SetSelection(CollapsedSelection(2))
		if idx, _, ok := hcSL.win.input.editableHitOffset(hcSL.win.pipeline.tree, slNode, Point{X: sb.X + 10, Y: sb.Y + 10}); !ok || idx != 2 {
			t.Fatalf("stale single-line editableHitOffset = (%d, %v), want (2, true)", idx, ok)
		}
	})

	t.Run("platform_rawClicks_content_bound_multiclick", func(t *testing.T) {
		stA := NewTextFieldState("hello world\nsecond line\n")
		stB := NewTextFieldState("other field\nsecond line\n")
		hc := newManualClockEditableHC(Func(func(*Cx) Element {
			return Column(
				EditableText(EditableTextSpec{
					State:      stA,
					LineLimits: MultiLine(2, 4),
				}).ID("ed_a").Style(NewStyle().Width(240).Height(64).Padding(4).Build()),
				EditableText(EditableTextSpec{
					State:      stB,
					LineLimits: MultiLine(2, 4),
				}).ID("ed_b").Style(NewStyle().Width(240).Height(64).Padding(4).Build()),
			)
		}), 300, 180, 1)
		defer hc.Close()

		idA, _ := hc.win.pipeline.tree.lookupByID("ed_a")
		idB, _ := hc.win.pipeline.tree.lookupByID("ed_b")
		wbA, _ := nodeWindowBounds(hc.win.pipeline.tree, hc.win.pipeline.tree.arena.resolve(idA))
		wbB, _ := nodeWindowBounds(hc.win.pipeline.tree, hc.win.pipeline.tree.arena.resolve(idB))
		ptA := Point{X: wbA.X + 16, Y: wbA.Y + 12}
		ptB := Point{X: wbB.X + 16, Y: wbB.Y + 12}

		// 1. Normal unchanged platform sequence Clicks:1 -> 2 -> 3 -> 4 -> 1.
		sendEditMouseDown(hc, ptA, ModifierNone, 1)
		sendEditMouseUp(hc, ptA)
		hc.Settle()
		if !stA.PeekSelection().Collapsed() {
			t.Fatalf("Clicks:1 must collapse caret, got %+v", stA.PeekSelection())
		}
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, ptA, ModifierNone, 2)
		sendEditMouseUp(hc, ptA)
		if rng := stA.PeekSelection().Range(); stA.PeekText()[rng.Start:rng.End] != "hello" {
			t.Fatalf("Clicks:2 selected %q, want \"hello\"", stA.PeekText()[rng.Start:rng.End])
		}
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, ptA, ModifierNone, 3)
		sendEditMouseUp(hc, ptA)
		if rng := stA.PeekSelection().Range(); stA.PeekText()[rng.Start:rng.End] != "hello world\n" {
			t.Fatalf("Clicks:3 selected %q, want first paragraph", stA.PeekText()[rng.Start:rng.End])
		}
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, ptA, ModifierNone, 4)
		sendEditMouseUp(hc, ptA)
		if !stA.PeekSelection().Collapsed() {
			t.Fatalf("Clicks:4 (mod 3) must collapse caret, got %+v", stA.PeekSelection())
		}
		// Explicit Clicks:1 resets count to 1 even immediately after a valid click.
		hc.Advance(50 * time.Millisecond)
		sendEditMouseDown(hc, ptA, ModifierNone, 1)
		sendEditMouseUp(hc, ptA)
		if !stA.PeekSelection().Collapsed() || hc.win.input.editable.lastClick.count != 1 {
			t.Fatalf("explicit Clicks:1 must reset to single click: sel=%+v count=%d",
				stA.PeekSelection(), hc.win.input.editable.lastClick.count)
		}

		// 2. Clicks:1 -> SetText + Settle -> Clicks:2 within 500ms stays collapsed; next Clicks:3 escalates to word (count=2), not paragraph.
		stA.SetText("alpha beta\nsecond line\n")
		hc.Settle()
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, ptA, ModifierNone, 2)
		sendEditMouseUp(hc, ptA)
		if !stA.PeekSelection().Collapsed() {
			t.Fatalf("SetText+Settle must block platform Clicks:2 escalation, got %+v", stA.PeekSelection())
		}
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, ptA, ModifierNone, 3)
		sendEditMouseUp(hc, ptA)
		if rng := stA.PeekSelection().Range(); stA.PeekText()[rng.Start:rng.End] != "alpha" {
			t.Fatalf("follow-up Clicks:3 after invalidated Clicks:2 must step to word \"alpha\", got %q", stA.PeekText()[rng.Start:rng.End])
		}

		// 3. Clicks:1 -> Replace + Settle -> Clicks:2 within 500ms stays collapsed.
		hc.Advance(600 * time.Millisecond)
		sendEditMouseDown(hc, ptA, ModifierNone, 1)
		sendEditMouseUp(hc, ptA)
		stA.Replace(TextRange{Start: 0, End: 5}, "gamma")
		hc.Settle()
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, ptA, ModifierNone, 2)
		sendEditMouseUp(hc, ptA)
		if !stA.PeekSelection().Collapsed() {
			t.Fatalf("Replace+Settle must block platform Clicks:2 escalation, got %+v", stA.PeekSelection())
		}

		// 4. Clicks:1 on target A -> Clicks:2 on target B within 500ms stays collapsed.
		hc.Advance(600 * time.Millisecond)
		sendEditMouseDown(hc, ptA, ModifierNone, 1)
		sendEditMouseUp(hc, ptA)
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, ptB, ModifierNone, 2)
		sendEditMouseUp(hc, ptB)
		if !stB.PeekSelection().Collapsed() {
			t.Fatalf("cross-target Clicks:1(A)->Clicks:2(B) must keep B collapsed, got %+v", stB.PeekSelection())
		}
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("touch_incrementing_pointer_id_multiclick_leave_cancel_and_mouse_leave", func(t *testing.T) {
		st := NewTextFieldState("hello world\nsecond line\n")
		hc := newManualClockEditableHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: MultiLine(2, 4),
			}).ID("ed_touch").Style(NewStyle().Width(240).Height(64).Padding(4).Build())
		}), 300, 120, 1)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("ed_touch")
		wb, _ := nodeWindowBounds(hc.win.pipeline.tree, hc.win.pipeline.tree.arena.resolve(edID))
		pt := Point{X: wb.X + 16, Y: wb.Y + 12}

		sendTouchTap := func(id PointerID, clicks int) {
			hc.win.sendPointer(PointerEvent{
				Phase:     PointerDown,
				Type:      PointerTouch,
				PointerID: id,
				Primary:   true,
				Button:    PointerButtonPrimary,
				Buttons:   PointerButtonsPrimary,
				Clicks:    clicks,
				Position:  pt,
			})
			hc.win.sendPointer(PointerEvent{
				Phase:     PointerUp,
				Type:      PointerTouch,
				PointerID: id,
				Primary:   true,
				Button:    PointerButtonPrimary,
				Clicks:    clicks,
				Position:  pt,
			})
			if idx := hc.win.input.findSessionIdx(id, PointerTouch); idx >= 0 {
				t.Fatalf("touch session %d must be removed after PointerUp", id)
			}
			leaveEv := PointerEvent{
				Phase:     PointerLeave,
				Type:      PointerTouch,
				PointerID: id,
				Primary:   true,
				Position:  pt,
			}
			if _, ok := hc.win.input.normalizeCanonicalPointerInput(leaveEv); ok {
				t.Fatalf("canonical touch PointerLeave after PointerUp (id=%d) must be dropped at normalizeCanonicalPointerInput", id)
			}
			prevLastClick := hc.win.input.editable.lastClick
			hc.win.sendPointer(leaveEv)
			if hc.win.input.editable.lastClick != prevLastClick {
				t.Fatalf("dropped touch PointerLeave must not clear editable.lastClick: got %+v want %+v",
					hc.win.input.editable.lastClick, prevLastClick)
			}
		}

		// 1. Platform rawClicks=1->2->3 with fresh incrementing touch PointerIDs (7->8->9) and PointerLeave on lift.
		sendTouchTap(7, 1)
		hc.Settle()
		if !st.PeekSelection().Collapsed() || hc.win.input.editable.lastClick.count != 1 {
			t.Fatalf("touch tap 1 failed: sel=%+v count=%d", st.PeekSelection(), hc.win.input.editable.lastClick.count)
		}
		hc.Advance(100 * time.Millisecond)
		sendTouchTap(8, 2)
		if rng := st.PeekSelection().Range(); st.PeekText()[rng.Start:rng.End] != "hello" || hc.win.input.editable.lastClick.count != 2 {
			t.Fatalf("touch double-tap (rawClicks=2) selected %q count=%d, want \"hello\" count=2",
				st.PeekText()[rng.Start:rng.End], hc.win.input.editable.lastClick.count)
		}
		hc.Advance(100 * time.Millisecond)
		sendTouchTap(9, 3)
		if rng := st.PeekSelection().Range(); st.PeekText()[rng.Start:rng.End] != "hello world\n" || hc.win.input.editable.lastClick.count != 3 {
			t.Fatalf("touch triple-tap (rawClicks=3) selected %q count=%d, want first paragraph count=3",
				st.PeekText()[rng.Start:rng.End], hc.win.input.editable.lastClick.count)
		}

		// 2. Core fallback rawClicks=0 with incrementing touch PointerIDs (10->11->12) and PointerLeave on lift.
		hc.Advance(600 * time.Millisecond)
		sendTouchTap(10, 0)
		if !st.PeekSelection().Collapsed() || hc.win.input.editable.lastClick.count != 1 {
			t.Fatalf("touch fallback tap 1 failed: sel=%+v count=%d", st.PeekSelection(), hc.win.input.editable.lastClick.count)
		}
		hc.Advance(100 * time.Millisecond)
		sendTouchTap(11, 0)
		if rng := st.PeekSelection().Range(); st.PeekText()[rng.Start:rng.End] != "hello" || hc.win.input.editable.lastClick.count != 2 {
			t.Fatalf("touch fallback double-tap selected %q count=%d, want \"hello\" count=2",
				st.PeekText()[rng.Start:rng.End], hc.win.input.editable.lastClick.count)
		}
		hc.Advance(100 * time.Millisecond)
		sendTouchTap(12, 0)
		if rng := st.PeekSelection().Range(); st.PeekText()[rng.Start:rng.End] != "hello world\n" || hc.win.input.editable.lastClick.count != 3 {
			t.Fatalf("touch fallback triple-tap selected %q count=%d, want first paragraph count=3",
				st.PeekText()[rng.Start:rng.End], hc.win.input.editable.lastClick.count)
		}

		// 3. Touch PointerCancel (full and single-button) breaks the multi-click sequence.
		hc.Advance(600 * time.Millisecond)
		hc.win.sendPointer(PointerEvent{
			Phase:     PointerDown,
			Type:      PointerTouch,
			PointerID: 13,
			Primary:   true,
			Button:    PointerButtonPrimary,
			Buttons:   PointerButtonsPrimary,
			Clicks:    1,
			Position:  pt,
		})
		hc.win.sendPointer(PointerEvent{
			Phase:     PointerCancel,
			Type:      PointerTouch,
			PointerID: 13,
			Primary:   true,
			Position:  pt,
		})
		if hc.win.input.editable.lastClick.count != 0 {
			t.Fatalf("touch full PointerCancel must clear lastClick, got count=%d", hc.win.input.editable.lastClick.count)
		}
		hc.Advance(50 * time.Millisecond)
		sendTouchTap(14, 2)
		if !st.PeekSelection().Collapsed() || hc.win.input.editable.lastClick.count != 1 {
			t.Fatalf("tap after touch cancel must stay collapsed: sel=%+v count=%d", st.PeekSelection(), hc.win.input.editable.lastClick.count)
		}
		hc.Advance(50 * time.Millisecond)
		hc.win.sendPointer(PointerEvent{
			Phase:     PointerDown,
			Type:      PointerTouch,
			PointerID: 15,
			Primary:   true,
			Button:    PointerButtonPrimary,
			Buttons:   PointerButtonsPrimary,
			Clicks:    2,
			Position:  pt,
		})
		hc.win.sendPointer(PointerEvent{
			Phase:     PointerCancel,
			Type:      PointerTouch,
			PointerID: 15,
			Primary:   true,
			Button:    PointerButtonPrimary,
			Position:  pt,
		})
		if hc.win.input.editable.lastClick.count != 0 {
			t.Fatalf("touch single-button PointerCancel must clear lastClick, got count=%d", hc.win.input.editable.lastClick.count)
		}
		hc.Advance(50 * time.Millisecond)
		sendTouchTap(16, 3)
		if !st.PeekSelection().Collapsed() || hc.win.input.editable.lastClick.count != 1 {
			t.Fatalf("tap after single-button touch cancel must stay collapsed: sel=%+v count=%d", st.PeekSelection(), hc.win.input.editable.lastClick.count)
		}

		// 4. Non-primary secondary touch (Primary=false) breaks the sequence.
		hc.Advance(600 * time.Millisecond)
		hc.win.sendPointer(PointerEvent{
			Phase:     PointerDown,
			Type:      PointerTouch,
			PointerID: 17,
			Primary:   true,
			Button:    PointerButtonPrimary,
			Buttons:   PointerButtonsPrimary,
			Clicks:    1,
			Position:  pt,
		})
		hc.win.sendPointer(PointerEvent{
			Phase:     PointerDown,
			Type:      PointerTouch,
			PointerID: 18,
			Primary:   false,
			Button:    PointerButtonPrimary,
			Buttons:   PointerButtonsPrimary,
			Clicks:    1,
			Position:  pt,
		})
		if hc.win.input.editable.lastClick.count != 0 {
			t.Fatalf("secondary non-primary touch must clear lastClick, got count=%d", hc.win.input.editable.lastClick.count)
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 18, Primary: false, Button: PointerButtonPrimary, Position: pt})
		hc.win.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerTouch, PointerID: 18, Primary: false, Position: pt})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 17, Primary: true, Button: PointerButtonPrimary, Position: pt})
		hc.win.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerTouch, PointerID: 17, Primary: true, Position: pt})
		hc.Advance(50 * time.Millisecond)
		sendTouchTap(19, 2)
		if !st.PeekSelection().Collapsed() || hc.win.input.editable.lastClick.count != 1 {
			t.Fatalf("tap after secondary touch must stay collapsed: sel=%+v count=%d", st.PeekSelection(), hc.win.input.editable.lastClick.count)
		}

		// 5. Mouse PointerLeave still resets editable.lastClick.
		hc.Advance(600 * time.Millisecond)
		sendEditMouseDown(hc, pt, ModifierNone, 1)
		sendEditMouseUp(hc, pt)
		if hc.win.input.editable.lastClick.count != 1 {
			t.Fatalf("mouse click 1 count = %d, want 1", hc.win.input.editable.lastClick.count)
		}
		hc.win.sendPointer(PointerEvent{
			Phase:     PointerLeave,
			Type:      PointerMouse,
			PointerID: MousePointerID,
			Primary:   true,
			Position:  pt,
		})
		if hc.win.input.editable.lastClick.count != 0 {
			t.Fatalf("mouse PointerLeave must clear editable.lastClick, got count=%d", hc.win.input.editable.lastClick.count)
		}
		hc.Advance(50 * time.Millisecond)
		sendEditMouseDown(hc, pt, ModifierNone, 2)
		sendEditMouseUp(hc, pt)
		if !st.PeekSelection().Collapsed() || hc.win.input.editable.lastClick.count != 1 {
			t.Fatalf("mouse click after PointerLeave must stay collapsed: sel=%+v count=%d", st.PeekSelection(), hc.win.input.editable.lastClick.count)
		}
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("empty_visible_padbox_click_clears_previous_lastClick", func(t *testing.T) {
		stA := NewTextFieldState("hello world\nsecond line\n")
		stB := NewTextFieldState("blocked field\n")
		hc := newManualClockEditableHC(Func(func(*Cx) Element {
			return Column(
				EditableText(EditableTextSpec{
					State:      stA,
					LineLimits: MultiLine(2, 4),
				}).ID("ed_pad_a").Style(NewStyle().Width(240).Height(28).Padding(2).Build()),
				EditableText(EditableTextSpec{
					State:      stB,
					LineLimits: MultiLine(2, 4),
				}).ID("ed_pad_b").Style(NewStyle().Width(240).Height(12).BorderWidth(6).Build()),
			)
		}), 300, 100, 1)
		defer hc.Close()

		idA, _ := hc.win.pipeline.tree.lookupByID("ed_pad_a")
		idB, _ := hc.win.pipeline.tree.lookupByID("ed_pad_b")
		nodeA := hc.win.pipeline.tree.arena.resolve(idA)
		nodeB := hc.win.pipeline.tree.arena.resolve(idB)
		wbA, _ := nodeWindowBounds(hc.win.pipeline.tree, nodeA)
		wbB, _ := nodeWindowBounds(hc.win.pipeline.tree, nodeB)
		ptA := Point{X: wbA.X + 16, Y: wbA.Y + wbA.Height - 2}
		ptB := Point{X: wbB.X + 16, Y: wbB.Y + 2}
		if distSq(ptA, ptB) > doubleClickMaxDistSq {
			t.Fatalf("expected ptA=%+v and ptB=%+v within 5px slop, distSq=%v", ptA, ptB, distSq(ptA, ptB))
		}
		if hit := hitTestTree(hc.win.pipeline.tree, ptB); hit != nodeB {
			t.Fatalf("ptB hit %v, want border-hittable editable B %v", hit, nodeB)
		}
		if _, _, _, visOK := editableVisiblePadBox(hc.win.pipeline.tree, nodeB); visOK {
			t.Fatal("expected editable B visible padBox to be empty")
		}

		sendEditMouseDown(hc, ptA, ModifierNone, 0)
		sendEditMouseUp(hc, ptA)
		hc.Settle()
		if !stA.PeekSelection().Collapsed() || hc.win.input.editable.lastClick.count != 1 {
			t.Fatalf("click 1 on A failed: sel=%+v count=%d", stA.PeekSelection(), hc.win.input.editable.lastClick.count)
		}

		hc.Advance(50 * time.Millisecond)
		sendEditMouseDown(hc, ptB, ModifierNone, 0)
		sendEditMouseUp(hc, ptB)
		if hc.win.input.editable.lastClick.count != 0 {
			t.Fatalf("clicking empty-padBox editable B must clear previous lastClick, got count=%d", hc.win.input.editable.lastClick.count)
		}

		hc.Advance(50 * time.Millisecond)
		sendEditMouseDown(hc, ptA, ModifierNone, 0)
		sendEditMouseUp(hc, ptA)
		if !stA.PeekSelection().Collapsed() || hc.win.input.editable.lastClick.count != 1 {
			t.Fatalf("follow-up click on A after empty-padBox B must stay collapsed with count=1: sel=%+v count=%d",
				stA.PeekSelection(), hc.win.input.editable.lastClick.count)
		}
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("singleline_horizontal_reveal_and_width_relayout_invalidate_multiclick", func(t *testing.T) {
		// 1. Overflowing RTL SingleLine: unfocused 1st click focuses & triggers horizontal reveal
		// (committedScrollX > 0), so a 2nd click at the same coordinate within 500ms must stay collapsed.
		stRTL := NewTextFieldState("שלום עולם בדיקה שלום עולם בדיקה שלום עולם בדיקה")
		hcRTL := newManualClockEditableHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stRTL,
				LineLimits: SingleLine(),
			}).ID("rtl_sl").Style(NewStyle().Width(80).Height(28).Padding(2).LayoutDirection(LayoutDirectionRightToLeft).Build())
		}), 200, 80, 1)
		defer hcRTL.Close()

		rtlID, _ := hcRTL.win.pipeline.tree.lookupByID("rtl_sl")
		rtlNode := hcRTL.win.pipeline.tree.arena.resolve(rtlID)
		rtlEC := rtlNode.editableCold()
		if rtlEC.committedScrollX != 0 {
			t.Fatalf("expected unfocused RTL committedScrollX==0, got %v", rtlEC.committedScrollX)
		}
		wbRTL, _ := nodeWindowBounds(hcRTL.win.pipeline.tree, rtlNode)
		ptRTL := Point{X: wbRTL.X + 60, Y: wbRTL.Y + 14}
		sendEditMouseDown(hcRTL, ptRTL, ModifierNone, 1)
		sendEditMouseUp(hcRTL, ptRTL)
		hcRTL.Settle()
		if hcRTL.FocusedNode() != uint64(rtlID) || rtlEC.committedScrollX <= 0 {
			t.Fatalf("expected RTL focus + horizontal reveal committedScrollX>0, got focus=%d scrollX=%v",
				hcRTL.FocusedNode(), rtlEC.committedScrollX)
		}
		hcRTL.Advance(100 * time.Millisecond)
		sendEditMouseDown(hcRTL, ptRTL, ModifierNone, 2)
		sendEditMouseUp(hcRTL, ptRTL)
		if !stRTL.PeekSelection().Collapsed() {
			t.Fatalf("2nd click after single-line horizontal reveal must stay collapsed, got %+v", stRTL.PeekSelection())
		}
		// With no further horizontal shift, next click at same point escalates to word selection.
		hcRTL.Settle()
		hcRTL.Advance(100 * time.Millisecond)
		sendEditMouseDown(hcRTL, ptRTL, ModifierNone, 2)
		sendEditMouseUp(hcRTL, ptRTL)
		if stRTL.PeekSelection().Collapsed() {
			t.Fatalf("unchanged single-line follow-up Clicks:2 should select word, got %+v", stRTL.PeekSelection())
		}

		// 2. Centered short SingleLine relayout width 200 -> 300 (same origin/text/scroll):
		// 2nd click at old coordinate within 500ms must stay collapsed.
		stCenter := NewTextFieldState("hello world")
		widthSt := NewState[float32](200)
		hcCenter := newManualClockEditableHC(Func(func(cx *Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stCenter,
				LineLimits: SingleLine(),
			}).ID("center_sl").Style(NewStyle().Width(widthSt.Get(cx)).Height(28).Padding(2).TextAlign(Center).Build())
		}), 360, 80, 1)
		defer hcCenter.Close()

		cID, _ := hcCenter.win.pipeline.tree.lookupByID("center_sl")
		cNode := hcCenter.win.pipeline.tree.arena.resolve(cID)
		hcCenter.Focus(uint64(cID))
		hcCenter.Settle()
		wbBefore, _ := nodeWindowBounds(hcCenter.win.pipeline.tree, cNode)
		ptCenter := Point{X: wbBefore.X + 100, Y: wbBefore.Y + 14}
		sendEditMouseDown(hcCenter, ptCenter, ModifierNone, 1)
		sendEditMouseUp(hcCenter, ptCenter)
		widthSt.Set(300)
		hcCenter.Settle()
		wbAfter, _ := nodeWindowBounds(hcCenter.win.pipeline.tree, cNode)
		if wbAfter.X != wbBefore.X || wbAfter.Y != wbBefore.Y || wbAfter.Width <= wbBefore.Width {
			t.Fatalf("expected same origin and wider width: before=%+v after=%+v", wbBefore, wbAfter)
		}
		hcCenter.Advance(100 * time.Millisecond)
		sendEditMouseDown(hcCenter, ptCenter, ModifierNone, 2)
		sendEditMouseUp(hcCenter, ptCenter)
		if !stCenter.PeekSelection().Collapsed() {
			t.Fatalf("width relayout 200->300 must block multi-click at stale coordinate, got %+v", stCenter.PeekSelection())
		}

		// 3. Stale single-line layout covers editableClickGeom fallback (-committedScrollX) branch.
		stEmpty := NewTextFieldState("init")
		hcEmpty := newManualClockEditableHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stEmpty,
				LineLimits: SingleLine(),
			}).ID("empty_sl").Style(NewStyle().Width(120).Height(28).Build())
		}), 180, 60, 1)
		defer hcEmpty.Close()
		eID, _ := hcEmpty.win.pipeline.tree.lookupByID("empty_sl")
		eNode := hcEmpty.win.pipeline.tree.arena.resolve(eID)
		stEmpty.SetText("stale-unsettled")
		if _, off, _ := hcEmpty.win.input.editableClickGeom(hcEmpty.win.pipeline.tree, eNode, stEmpty, 0, false); off.X != -eNode.editableCold().committedScrollX {
			t.Fatalf("stale single-line editableClickGeom scrollX=%v, want %v", off.X, -eNode.editableCold().committedScrollX)
		}

		// 4. Same-bounds TextAlign change (Start -> End) and MultiLine -> SingleLine switch
		// both change layout identity and must block multi-click at the same coordinate.
		stLayout := NewTextFieldState("hello world\nsecond line")
		alignSt := NewState(Start)
		multiSt := NewState(true)
		hcLayout := newManualClockEditableHC(Func(func(cx *Cx) Element {
			lim := SingleLine()
			if multiSt.Get(cx) {
				lim = MultiLine(2, 3)
			}
			return EditableText(EditableTextSpec{
				State:      stLayout,
				LineLimits: lim,
			}).ID("layout_ed").Style(NewStyle().Width(220).Height(56).Padding(4).TextAlign(alignSt.Get(cx)).Build())
		}), 280, 100, 1)
		defer hcLayout.Close()
		lID, _ := hcLayout.win.pipeline.tree.lookupByID("layout_ed")
		lNode := hcLayout.win.pipeline.tree.arena.resolve(lID)
		hcLayout.Focus(uint64(lID))
		hcLayout.Settle()
		wbL, _ := nodeWindowBounds(hcLayout.win.pipeline.tree, lNode)
		ptL := Point{X: wbL.X + 24, Y: wbL.Y + 14}
		sendEditMouseDown(hcLayout, ptL, ModifierNone, 1)
		sendEditMouseUp(hcLayout, ptL)
		alignSt.Set(End)
		hcLayout.Settle()
		hcLayout.Advance(100 * time.Millisecond)
		sendEditMouseDown(hcLayout, ptL, ModifierNone, 2)
		sendEditMouseUp(hcLayout, ptL)
		if !stLayout.PeekSelection().Collapsed() {
			t.Fatalf("same-bounds TextAlign Start->End must block multi-click escalation, got %+v", stLayout.PeekSelection())
		}
		multiSt.Set(false)
		hcLayout.Settle()
		hcLayout.Advance(100 * time.Millisecond)
		sendEditMouseDown(hcLayout, ptL, ModifierNone, 2)
		sendEditMouseUp(hcLayout, ptL)
		if !stLayout.PeekSelection().Collapsed() {
			t.Fatalf("same-bounds MultiLine->SingleLine must block multi-click escalation, got %+v", stLayout.PeekSelection())
		}
		hcLayout.Settle()
		if err := hcLayout.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
		hcRTL.Settle()
		if err := hcRTL.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
		hcCenter.Settle()
		if err := hcCenter.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
		hcEmpty.Settle()
		if err := hcEmpty.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("multiline_visBottom_half_open_and_border_down_move_parity", func(t *testing.T) {
		// 1. Bordered scrollable multi-line: clicking Y == visBottom (half-open lower edge)
		// must clamp monotonically identically to Y == visBottom + 1, and Down + Move at
		// Y == visBottom must produce zero selection drift.
		st := NewTextFieldState(makeNumberedLines(30))
		ctrl := NewScrollController()
		hc := newManualClockEditableHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:            st,
				LineLimits:       MultiLine(3, 3),
				ScrollController: ctrl,
			}).ID("bordered_ed").Style(NewStyle().Width(200).Height(68).Border(6, RGB(0x000000)).Build())
		}), 260, 140, 1)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("bordered_ed")
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		hc.Focus(uint64(edID))
		hc.Settle()

		visPadBox, _, _, ok := editableVisiblePadBox(hc.win.pipeline.tree, edNode)
		if !ok {
			t.Fatal("expected visible padBox")
		}
		visBottom := visPadBox.Y + visPadBox.Height
		ptAtBottom := Point{X: visPadBox.X + 40, Y: visBottom}
		ptBelowBottom := Point{X: visPadBox.X + 40, Y: visBottom + 1}

		idxClamped, _, okC := hc.win.input.editableHitOffset(hc.win.pipeline.tree, edNode, Point{X: ptAtBottom.X, Y: visBottom - 1})
		idxAtBottom, _, okA := hc.win.input.editableDragHitOffset(hc.win.pipeline.tree, edNode, ptAtBottom)
		idxBelow, _, okB := hc.win.input.editableDragHitOffset(hc.win.pipeline.tree, edNode, ptBelowBottom)
		if !okC || !okA || !okB || idxAtBottom != idxClamped || idxBelow != idxClamped {
			t.Fatalf("visBottom half-open clamp mismatch: clamped=%d atBottom=%d below=%d", idxClamped, idxAtBottom, idxBelow)
		}

		// Down on lower border at Y == visBottom, then Move at same point -> exact parity, collapsed caret.
		sendEditMouseDown(hc, ptAtBottom, ModifierNone, 1)
		selDown := st.PeekSelection()
		if !selDown.Collapsed() || selDown.Focus != idxClamped {
			t.Fatalf("Down at Y==visBottom got %+v, want collapsed %d", selDown, idxClamped)
		}
		sendEditMouseMove(hc, ptAtBottom)
		if st.PeekSelection() != selDown {
			t.Fatalf("Move at Y==visBottom drifted from Down: down=%+v move=%+v", selDown, st.PeekSelection())
		}
		sendEditMouseMove(hc, ptBelowBottom)
		if st.PeekSelection() != selDown {
			t.Fatalf("Move to Y==visBottom+1 jumped non-monotonically: atBottom=%+v below=%+v", selDown, st.PeekSelection())
		}
		sendEditMouseUp(hc, ptBelowBottom)

		// Half-open visBottom edge scroll: Y == visBottom yields dir=1, dist=0, base velocity 120 px/s,
		// and advances scroll offset while pointer stays stationary before max.Y.
		if dir, dist := editableEdgeScrollDirection(visPadBox, visBottom-1); dir != 0 || dist != 0 {
			t.Fatalf("editableEdgeScrollDirection(visBottom-1) = (%d, %v), want (0, 0)", dir, dist)
		}
		if dir, dist := editableEdgeScrollDirection(visPadBox, visBottom); dir != 1 || dist != 0 {
			t.Fatalf("editableEdgeScrollDirection(visBottom) = (%d, %v), want (1, 0)", dir, dist)
		}
		if v0 := editableEdgeScrollVelocity(0); v0 != 120 {
			t.Fatalf("editableEdgeScrollVelocity(0) = %v, want 120", v0)
		}
		hc.Advance(600 * time.Millisecond)
		scrollCtrlTo(hc, ctrl, Point{})
		sendEditMouseDown(hc, Point{X: visPadBox.X + 40, Y: visPadBox.Y + 10}, ModifierNone, 1)
		sendEditMouseMove(hc, ptAtBottom)
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("expected edge auto-scroll timer armed at Y == visBottom")
		}
		selBeforeEdge := st.PeekSelection()
		hc.Advance(160 * time.Millisecond)
		if ctrl.Offset().Y <= 0 {
			t.Fatalf("stationary drag at Y == visBottom (dist == 0) did not advance scroll offset: %v", ctrl.Offset().Y)
		}
		if st.PeekSelection().Focus <= selBeforeEdge.Focus {
			t.Fatalf("stationary drag at Y == visBottom did not extend selection: before=%+v after=%+v", selBeforeEdge, st.PeekSelection())
		}
		sendEditMouseUp(hc, ptAtBottom)

		// 2. Outer ScrollView bottom-clipped multi-line: Y == visBottom and Y == visBottom + 1
		// stay clamped inside the clipped visible band even when inner scroll is already at bottom.
		stClip := NewTextFieldState(makeNumberedLines(12))
		outerCtrl := NewScrollController()
		innerCtrl := NewScrollController()
		hcClip := newManualClockEditableHC(Func(func(*Cx) Element {
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: outerCtrl,
				Child: Column(
					Div().Style(NewStyle().Width(200).Height(50).Build()),
					EditableText(EditableTextSpec{
						State:            stClip,
						LineLimits:       MultiLine(6, 6),
						ScrollController: innerCtrl,
					}).ID("clipped_ed").Style(NewStyle().Width(200).Height(130).Build()),
					Div().Style(NewStyle().Width(200).Height(100).Build()),
				),
			}).Style(NewStyle().Width(220).Height(110).Build())
		}), 260, 160, 1)
		defer hcClip.Close()

		cID, _ := hcClip.win.pipeline.tree.lookupByID("clipped_ed")
		cNode := hcClip.win.pipeline.tree.arena.resolve(cID)
		hcClip.Focus(uint64(cID))
		hcClip.Settle()
		scrollCtrlTo(hcClip, outerCtrl, Point{Y: 0})
		scrollCtrlTo(hcClip, innerCtrl, Point{Y: 9999})
		visC, _, botClipped, okVis := editableVisiblePadBox(hcClip.win.pipeline.tree, cNode)
		if !okVis || !botClipped {
			t.Fatalf("expected bottom-clipped editable, got ok=%v botClipped=%v vis=%+v", okVis, botClipped, visC)
		}
		cBottom := visC.Y + visC.Height
		cClamped, _, _ := hcClip.win.input.editableHitOffset(hcClip.win.pipeline.tree, cNode, Point{X: visC.X + 20, Y: cBottom - 1})
		cAtBottom, _, _ := hcClip.win.input.editableDragHitOffset(hcClip.win.pipeline.tree, cNode, Point{X: visC.X + 20, Y: cBottom})
		cBelow, _, _ := hcClip.win.input.editableDragHitOffset(hcClip.win.pipeline.tree, cNode, Point{X: visC.X + 20, Y: cBottom + 1})
		if cAtBottom != cClamped || cBelow != cClamped || cAtBottom >= len(stClip.PeekText()) {
			t.Fatalf("bottom-clipped visBottom mismatch: clamped=%d atBottom=%d below=%d len=%d",
				cClamped, cAtBottom, cBelow, len(stClip.PeekText()))
		}
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
		hcClip.Settle()
		if err := hcClip.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestEditableExclusivePointerGestureAndOuterInterplay(t *testing.T) {
	t.Run("exclusive_gesture_flagHasDragging_isolation_cursor_and_outer_interplay", func(t *testing.T) {
		st := NewTextFieldState("editable drag selection text here")
		outerClicks, outerDbl, outerDrags := 0, 0, 0
		outerDowns, outerMoves, outerUps := 0, 0, 0
		dragWasStoppedOnOuterUp := false
		interceptDown := false
		hoverConsumesMove := false
		showPopup := NewState(false)
		var hc *headlessCore

		hc = newHeadlessCore(corebridge.HeadlessConfig{
			Width:                360,
			Height:               240,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				var kids []Element
				kids = append(kids,
					Div().ID("card").
						Style(NewStyle().Width(260).Height(110).Padding(8).
							Dragging(NewStyle().Opacity(0.5).Build()).Build()).
						OnClick(func(*Cx) { outerClicks++ }).
						OnDoubleClick(func(*Cx) { outerDbl++ }).
						OnDrag(func(*Cx, DragEvent) { outerDrags++ }).
						OnPointer(func(_ *Cx, ev PointerEvent) bool {
							switch ev.Phase {
							case PointerDown:
								outerDowns++
								if interceptDown {
									return true
								}
							case PointerMove:
								outerMoves++
							case PointerUp:
								outerUps++
								dragWasStoppedOnOuterUp = !hc.win.input.editable.drag.active
								hc.Frame() // reentrant Frame inside outer OnPointer(Up)
							}
							return false
						}).
						Children(
							EditableText(EditableTextSpec{
								State:      st,
								LineLimits: SingleLine(),
							}).ID("ed").Style(NewStyle().Width(200).Height(32).
								Dragging(NewStyle().Opacity(0.25).Build()).Build()),
						),
					Div().ID("btn").Style(NewStyle().Width(80).Height(30).Cursor(CursorPointer).Build()).
						OnPointer(func(_ *Cx, ev PointerEvent) bool {
							return hoverConsumesMove && ev.Phase == PointerMove
						}),
				)
				if showPopup.Get(cx) {
					kids = append(kids, Overlay(OverlaySpec{
						Modal:                 false,
						Position:              &Point{X: 280, Y: 10},
						DismissOnOutsideClick: true,
						ConsumeOutsideClick:   true,
						OnDismiss:             func(*Cx) { showPopup.Set(false) },
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(50).Height(30).Build())
						},
					}))
				}
				return Column(kids...)
			}),
		})
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		cardID, _ := hc.win.pipeline.tree.lookupByID("card")
		btnID, _ := hc.win.pipeline.tree.lookupByID("btn")
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		cardNode := hc.win.pipeline.tree.arena.resolve(cardID)
		eb := edNode.bounds
		cb := cardNode.bounds
		bb := hc.win.pipeline.tree.arena.resolve(btnID).bounds

		// 1. Click/drag inside editable -> 0 outer Click/DoubleClick/Drag, outer OnPointer paired Down/Move/Up,
		// flagHasDragging == 0, .Dragging(...) inactive, activeCursorOwner unset, CursorText maintained outside box!
		startPt := Point{X: eb.X + 10, Y: eb.Y + 14}
		btnPt := Point{X: bb.X + 20, Y: bb.Y + 15}
		outsideWinPt := Point{X: 400, Y: 300}

		sendEditMouseDown(hc, startPt, ModifierNone, 0)
		hoverConsumesMove = true
		// Drag out over btn (whose OnPointer(Move) returns true and cursor is CursorPointer) ->
		// drag continues unblocked AND window cursor remains CursorText!
		sendEditMouseMove(hc, btnPt)
		if !hc.win.input.editable.drag.active {
			t.Fatal("unrelated OnPointer(Move) returning true must not block editable drag")
		}
		if edNode.flags&flagHasDragging != 0 || cardNode.flags&flagHasDragging != 0 {
			t.Fatalf("editable drag must never set flagHasDragging: ed=%v card=%v", edNode.flags, cardNode.flags)
		}
		if _, hasOwner := hc.win.input.activeCursorOwner(); hasOwner {
			t.Fatal("editable drag must not claim generic activeCursorOwner")
		}
		if hc.win.cursor.committed != CursorText {
			t.Fatalf("non-touch editable drag outside box over CursorPointer button must keep CursorText, got %v", hc.win.cursor.committed)
		}
		// Drag even outside window viewport -> still CursorText while dragging!
		sendEditMouseMove(hc, outsideWinPt)
		if hc.win.cursor.committed != CursorText {
			t.Fatalf("non-touch editable drag outside window must keep CursorText, got %v", hc.win.cursor.committed)
		}
		// Move back inside over CursorPointer button while still dragging -> still CursorText; then release -> reverts to CursorPointer!
		sendEditMouseMove(hc, btnPt)
		if hc.win.cursor.committed != CursorText {
			t.Fatalf("non-touch editable drag back over CursorPointer button must keep CursorText, got %v", hc.win.cursor.committed)
		}
		sendEditMouseUp(hc, btnPt)
		hoverConsumesMove = false
		hc.Settle()
		if hc.win.cursor.committed != CursorPointer {
			t.Fatalf("cursor after mouse up over CursorPointer button = %v, want CursorPointer", hc.win.cursor.committed)
		}
		// While already focused (no pending focus-reveal scroll command), drag out over button and release ->
		// cursor restores to CursorPointer synchronously on PointerUp without even needing Settle()!
		sendEditMouseDown(hc, startPt, ModifierNone, 0)
		sendEditMouseMove(hc, btnPt)
		if hc.win.cursor.committed != CursorText {
			t.Fatalf("focused editable drag over CursorPointer button must keep CursorText, got %v", hc.win.cursor.committed)
		}
		sendEditMouseUp(hc, btnPt)
		if hc.win.cursor.committed != CursorPointer {
			t.Fatalf("sync cursor restore on mouse up = %v, want CursorPointer", hc.win.cursor.committed)
		}
		// Drag again and release inside card -> verify handleUp stopped editable drag BEFORE outer OnPointer(Up)!
		sendEditMouseDown(hc, startPt, ModifierNone, 0)
		sendEditMouseMove(hc, Point{X: eb.X + 40, Y: eb.Y + 14})
		sendEditMouseUp(hc, Point{X: eb.X + 40, Y: eb.Y + 14})
		if !dragWasStoppedOnOuterUp {
			t.Fatal("handleUp must stop editable drag BEFORE outer OnPointer(Up) runs")
		}
		if outerClicks != 0 || outerDbl != 0 || outerDrags != 0 {
			t.Fatalf("editable gesture leaked to outer card: clicks=%d dbl=%d drags=%d", outerClicks, outerDbl, outerDrags)
		}
		if outerDowns == 0 || outerMoves == 0 || outerUps == 0 {
			t.Fatalf("outer OnPointer missing paired events: down=%d move=%d up=%d", outerDowns, outerMoves, outerUps)
		}

		// 2. Touch drag does NOT override mouse cursor with CursorText.
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Position: btnPt})
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 7, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: startPt})
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerTouch, PointerID: 7, Primary: true, Buttons: PointerButtonsPrimary, Position: btnPt})
		if hc.win.cursor.committed != CursorPointer {
			t.Fatalf("touch editable drag must not force CursorText, got %v", hc.win.cursor.committed)
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 7, Primary: true, Button: PointerButtonPrimary, Position: btnPt})

		// 3. Alternating card -> editable -> card within 500ms must NOT fire outer OnDoubleClick.
		cardOnlyPt := Point{X: cb.X + cb.Width - 10, Y: cb.Y + cb.Height - 10}
		sendEditMouseDown(hc, cardOnlyPt, ModifierNone, 0)
		sendEditMouseUp(hc, cardOnlyPt)
		sendEditMouseDown(hc, startPt, ModifierNone, 0)
		sendEditMouseUp(hc, startPt)
		sendEditMouseDown(hc, cardOnlyPt, ModifierNone, 0)
		sendEditMouseUp(hc, cardOnlyPt)
		if outerDbl != 0 {
			t.Fatalf("alternating card <-> editable clicks falsely fired outer OnDoubleClick: %d", outerDbl)
		}

		// 4. Secondary touch (Primary=false) and chorded primary button (prevVisibleButtons!=0) do not hijack.
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 10, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: cardOnlyPt})
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 11, Primary: false, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: startPt})
		if hc.win.input.editable.drag.active {
			t.Fatal("non-primary touch must not start editable drag")
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 11, Primary: false, Button: PointerButtonPrimary, Position: startPt})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 10, Primary: true, Button: PointerButtonPrimary, Position: cardOnlyPt})

		// Chorded primary while secondary held.
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonSecondary, Buttons: PointerButtonsSecondary, Position: startPt})
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary | PointerButtonsPrimary, Position: startPt})
		if hc.win.input.editable.drag.active {
			t.Fatal("chorded primary press must not start editable drag")
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: startPt})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonSecondary, Position: startPt})

		// 5. OnPointer(Down) returning true clears editable.lastClick & skips editable gesture.
		sendEditMouseDown(hc, startPt, ModifierNone, 0)
		sendEditMouseUp(hc, startPt)
		interceptDown = true
		sendEditMouseDown(hc, startPt, ModifierNone, 0)
		sendEditMouseUp(hc, startPt)
		interceptDown = false
		if hc.win.input.editable.lastClick.count != 0 {
			t.Fatal("intercepted OnPointer(Down) must clear editable.lastClick")
		}

		// 6. Modal LightDismiss overlay (recordConsumedOutsideDown) & re-down stopping active regular/editable drags.
		// First: active Div.OnDrag interrupted by Modal LightDismiss outside click hits recordConsumedOutsideDown abortExistingDrag,
		// and a second Div.OnDrag interrupted by synthetic re-down hits handleDown abortExistingDrag!
		sendEditMouseDown(hc, cardOnlyPt, ModifierNone, 0)
		sendEditMouseMove(hc, Point{X: cardOnlyPt.X - 20, Y: cardOnlyPt.Y})
		showPopup.Set(true)
		hc.Settle()
		sendEditMouseDown(hc, startPt, ModifierNone, 0)
		sendEditMouseUp(hc, startPt)
		// Synthetic re-down during active Div.OnDrag hits handleDown abortExistingDrag.
		sendEditMouseDown(hc, cardOnlyPt, ModifierNone, 0)
		sendEditMouseMove(hc, Point{X: cardOnlyPt.X - 20, Y: cardOnlyPt.Y})
		sendEditMouseDown(hc, cardOnlyPt, ModifierNone, 0)
		sendEditMouseUp(hc, cardOnlyPt)
		// Active editable drag interrupted by Modal LightDismiss outside click hits recordConsumedOutsideDown stopEditableDrag!
		sendEditMouseDown(hc, startPt, ModifierNone, 0)
		if !hc.win.input.editable.drag.active {
			t.Fatal("expected active editable drag")
		}
		showPopup.Set(true)
		hc.Settle()
		sendEditMouseDown(hc, startPt, ModifierNone, 0)
		sendEditMouseUp(hc, startPt)
		if hc.win.input.editable.drag.active {
			t.Fatal("consumed outside click must stop editable drag")
		}
		// Re-down directly on editable without intermediate Up (synthetic missing Up):
		// handleDown stops the old drag cleanly and refuses to start a chorded drag (prevVisibleButtons != 0).
		sendEditMouseDown(hc, startPt, ModifierNone, 0)
		if !hc.win.input.editable.drag.active {
			t.Fatal("expected active editable drag before synthetic re-down")
		}
		sendEditMouseDown(hc, startPt, ModifierNone, 0)
		if hc.win.input.editable.drag.active {
			t.Fatal("re-down primary with button still held must stop old drag cleanly")
		}
		sendEditMouseUp(hc, startPt)

		// 7. dispatchPasteEvent clears editable.lastClick symmetrically with dispatchTextEvent.
		hc.Focus(uint64(edID))
		hc.Settle()
		sendEditMouseDown(hc, startPt, ModifierNone, 0)
		sendEditMouseUp(hc, startPt)
		if hc.win.input.editable.lastClick.count == 0 {
			t.Fatal("expected non-zero editable.lastClick before paste")
		}
		hc.win.dispatchPasteSync(platform.PasteData{Text: "P", HasText: true})
		if hc.win.input.editable.lastClick.count != 0 {
			t.Fatal("dispatchPasteEvent must clear editable.lastClick")
		}

		// 8. Settle after paste and verify incremental Oracle equivalence.
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestEditableEdgeAutoScrollAndTeardownReentrancy(t *testing.T) {
	t.Run("edge_scroll_anti_starvation_reverse_budget_discard_and_outer_isolation", func(t *testing.T) {
		st := NewTextFieldState(makeNumberedLines(60))
		ctrl := NewScrollController()
		outerCtrl := NewScrollController()
		hc := newManualClockEditableHC(Func(func(*Cx) Element {
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: outerCtrl,
				Child: Column(
					EditableText(EditableTextSpec{
						State:            st,
						LineLimits:       MultiLine(3, 4),
						ScrollController: ctrl,
					}).ID("ed").Style(NewStyle().Width(220).Height(80).Padding(4).Build()),
					Div().Style(NewStyle().Width(220).Height(400).Build()),
				),
			}).Style(NewStyle().Width(260).Height(150).Build())
		}), 320, 220, 1)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		eb := hc.win.pipeline.tree.arena.resolve(edID).bounds
		insidePt := Point{X: eb.X + 20, Y: eb.Y + 20}
		belowPt := Point{X: eb.X + 20, Y: eb.Y + eb.Height + 60}
		abovePt := Point{X: eb.X + 20, Y: eb.Y - 60}

		// Unit check velocity & canScrollFurther boundaries.
		if editableEdgeScrollVelocity(-1) != 0 ||
			editableEdgeScrollVelocity(float32(math.NaN())) != 0 ||
			editableEdgeScrollVelocity(float32(math.Inf(1))) != 0 ||
			editableEdgeScrollVelocity(float32(math.Inf(-1))) != 0 {
			t.Fatal("velocity negative/NaN/Inf must return 0")
		}
		if v0 := editableEdgeScrollVelocity(0); v0 != 120 {
			t.Fatalf("zero-distance velocity = %v, want 120", v0)
		}
		if v60 := editableEdgeScrollVelocity(60); v60 <= 120 || v60 >= 900 {
			t.Fatalf("mid velocity = %v, want in (120, 900)", v60)
		}
		if editableEdgeScrollVelocity(300) != 900 {
			t.Fatalf("clamped max velocity = %v, want 900", editableEdgeScrollVelocity(300))
		}
		if editableEdgeCanScrollFurther(nil, 1) || editableEdgeCanScrollFurther(&scrollCold{canScrollY: true}, 0) {
			t.Fatal("canScrollFurther nil/dir=0 must return false")
		}

		// 1. Start drag and move below viewport -> high-frequency 8ms PointerMove must NOT starve 16ms tick!
		sendEditMouseDown(hc, insidePt, ModifierNone, 0)
		sendEditMouseMove(hc, belowPt)
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("expected edge scroll internal timer armed")
		}
		for range 5 {
			hc.Advance(8 * time.Millisecond)
			sendEditMouseMove(hc, Point{X: belowPt.X + 1, Y: belowPt.Y + 1})
		}
		hc.Frame()
		if ctrl.Offset().Y <= 0 {
			t.Fatalf("high-frequency 8ms moves starved edge auto-scroll: offset=%v", ctrl.Offset().Y)
		}
		if outerCtrl.Offset().Y != 0 {
			t.Fatalf("edge auto-scroll must not scroll outer ScrollView: outer=%v", outerCtrl.Offset().Y)
		}

		// 2. Scroll to bottom -> timer auto-disarms; directly drag above top -> re-arms and scrolls upward!
		for range 140 {
			hc.Advance(20 * time.Millisecond)
		}
		hc.Frame()
		if !ctrl.Info().AtBottom() {
			t.Fatalf("expected bottom reached, got %+v", ctrl.Info())
		}
		if hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("edge scroll timer must disarm at bottom boundary")
		}
		bottomY := ctrl.Offset().Y
		sendEditMouseMove(hc, abovePt)
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("reversing drag to top edge must immediately re-arm timer")
		}
		hc.Advance(50 * time.Millisecond)
		hc.Frame()
		if ctrl.Offset().Y >= bottomY {
			t.Fatalf("upward edge auto-scroll failed: bottom=%v now=%v", bottomY, ctrl.Offset().Y)
		}

		// 3. Queue SSOT auto-recovery after single-turn timer budget discardInternalDue (512 earlier internal timers):
		// budget exhaustion discards due timers without firing the discarded edge-scroll callback,
		// and drainDueTimers immediately re-arms the next edge-scroll tick (+16ms) for active drags so
		// stationary pointers keep auto-scrolling with ZERO additional PointerMove events!
		edgeAt, ok := hc.win.timers.peekNextAt()
		if !ok {
			t.Fatal("expected pending edge scroll timer deadline")
		}
		earlier := edgeAt.Add(-time.Millisecond)
		for i := range maxInternalTimersPerTurn + 16 {
			hc.win.timers.scheduleInternalTimer(hc.win, internalTimerScrollbar, uint64(i+100), earlier, 0, func(*Window) {})
		}
		if !hc.win.timers.hasInternalTimer(internalTimerScrollbar, uint64(100)) {
			t.Fatal("hasInternalTimer must match scheduled scrollbar timer kind+key")
		}
		turnBudget := defaultTurnTimerBudgets()
		hc.win.drainDueTimers(edgeAt, &turnBudget) // 512 earlier scrollbar timers exhaust budget -> discardInternalDue -> auto re-arm edge scroll!
		if hc.win.timers.hasInternalTimer(internalTimerScrollbar, uint64(100)) {
			t.Fatal("expected budget overflow to drain/discard scrollbar timers")
		}
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("active editable drag must immediately re-arm edge scroll timer after budget discard")
		}
		offAfterDiscard := ctrl.Offset().Y
		selAfterDiscard := st.PeekSelection()
		// Without sending ANY new PointerMove, advancing time must keep scrolling upward and extending selection!
		hc.Advance(80 * time.Millisecond)
		hc.Frame()
		if ctrl.Offset().Y >= offAfterDiscard {
			t.Fatalf("stationary pointer must keep auto-scrolling after budget discard without new Move: before=%v after=%v",
				offAfterDiscard, ctrl.Offset().Y)
		}
		if st.PeekSelection().Focus >= selAfterDiscard.Focus {
			t.Fatalf("stationary pointer must keep extending selection upward after budget discard: before=%+v after=%+v",
				selAfterDiscard, st.PeekSelection())
		}

		// Release cleanly, then also test word-mode drag (rawClicks=1 -> 2) with edge auto-scroll tick!
		sendEditMouseUp(hc, abovePt)
		hc.Advance(600 * time.Millisecond)
		sendEditMouseDown(hc, insidePt, ModifierNone, 1)
		sendEditMouseUp(hc, insidePt)
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, insidePt, ModifierNone, 2)
		if hc.win.input.editable.drag.mode != editableSelectWord || st.PeekSelection().Collapsed() {
			t.Fatalf("expected word-mode drag after Clicks:1->2, got mode=%d sel=%+v",
				hc.win.input.editable.drag.mode, st.PeekSelection())
		}
		sendEditMouseMove(hc, belowPt)
		hc.Advance(40 * time.Millisecond)
		sendEditMouseUp(hc, belowPt)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("reentrancy_gen_textRev_callbacks_and_all_teardown_paths", func(t *testing.T) {
		// 1. OnSelectionChange inside beginEditablePointerGesture & Move mutates text via SetText("x") ->
		// textRev mismatch immediately stops drag without out-of-bounds selection or ghost timer.
		st := NewTextFieldState("alpha beta\n" + makeNumberedLines(25))
		ctrl := NewScrollController()
		var selAction string
		var hc *headlessCore
		mountEd := NewState(true)
		multiMode := NewState(true)

		hc = newManualClockEditableHC(Func(func(cx *Cx) Element {
			if !mountEd.Get(cx) {
				return Div().ID("gone").Style(NewStyle().Width(200).Height(80).Build())
			}
			lim := SingleLine()
			if multiMode.Get(cx) {
				lim = MultiLine(3, 4)
			}
			return Column(
				EditableText(EditableTextSpec{
					State:            st,
					LineLimits:       lim,
					ScrollController: ctrl,
					OnSelectionChange: func(cx *Cx, _ TextSelection) {
						switch selAction {
						case "shrink_text":
							selAction = ""
							st.SetText("x")
						case "down_panic":
							selAction = ""
							panic("down-boom")
						case "begin_replace_and_panic":
							selAction = ""
							edID2, _ := hc.win.pipeline.tree.lookupByID("ed")
							edN2 := hc.win.pipeline.tree.arena.resolve(edID2)
							eb2 := edN2.bounds
							hc.win.input.stopEditableDrag()
							hc.win.input.beginEditablePointerGesture(edN2, PointerEvent{
								Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
								Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary,
								Position: Point{X: eb2.X + 12, Y: eb2.Y + 12},
							}, 0)
							panic("begin-replace-boom")
						case "replace_drag_same_node":
							selAction = ""
							edID2, _ := hc.win.pipeline.tree.lookupByID("ed")
							edN2 := hc.win.pipeline.tree.arena.resolve(edID2)
							eb2 := edN2.bounds
							hc.win.input.stopEditableDrag()
							hc.win.input.beginEditablePointerGesture(edN2, PointerEvent{
								Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
								Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary,
								Position: Point{X: eb2.X + 12, Y: eb2.Y + 12},
							}, 0)
						case "tick_replace_and_panic":
							selAction = ""
							edID2, _ := hc.win.pipeline.tree.lookupByID("ed")
							edN2 := hc.win.pipeline.tree.arena.resolve(edID2)
							eb2 := edN2.bounds
							hc.win.input.stopEditableDrag()
							hc.win.input.beginEditablePointerGesture(edN2, PointerEvent{
								Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
								Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary,
								Position: Point{X: eb2.X + 12, Y: eb2.Y + 12},
							}, 0)
							panic("tick-replace-boom")
						case "capture_and_restart":
							selAction = ""
							btnID, _ := hc.win.pipeline.tree.lookupByID("cap_btn")
							_ = hc.win.capturePointer(btnID, MousePointerID, nil)
						case "unmount_in_move":
							selAction = ""
							mountEd.Set(false)
							hc.Frame()
						case "tick_deactivate":
							selAction = ""
							hc.SetWindowActive(false)
						case "tick_hide":
							selAction = ""
							hc.win.hide()
						case "tick_panic":
							selAction = ""
							panic("tick-boom")
						}
					},
				}).ID("ed").Style(NewStyle().Width(220).Height(80).Padding(4).Build()),
				Div().ID("cap_btn").Focusable(true).OnPointer(func(*Cx, PointerEvent) bool { return false }).
					Style(NewStyle().Width(40).Height(20).Cursor(CursorPointer).Build()),
			)
		}), 300, 220, 1)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		capBtnID, _ := hc.win.pipeline.tree.lookupByID("cap_btn")
		eb := hc.win.pipeline.tree.arena.resolve(edID).bounds
		cb := hc.win.pipeline.tree.arena.resolve(capBtnID).bounds
		pt1 := Point{X: eb.X + 12, Y: eb.Y + 12}
		pt2 := Point{X: eb.X + 60, Y: eb.Y + 12}
		btnPt := Point{X: cb.X + 10, Y: cb.Y + 10}
		belowPt := Point{X: eb.X + 20, Y: eb.Y + eb.Height + 50}

		// A. SetText("x") during beginEditablePointerGesture callback stops drag immediately.
		st.SetSelection(CollapsedSelection(0))
		hc.Settle()
		selAction = "shrink_text"
		sendEditMouseDown(hc, pt2, ModifierNone, 0)
		if hc.win.input.editable.drag.active {
			t.Fatal("SetText inside beginEditablePointerGesture OnSelectionChange must stop drag via textRev check")
		}
		sendEditMouseUp(hc, pt2)

		// A2. Panic during beginEditablePointerGesture OnSelectionChange rolls back drag, timer, lastClick & cursor (P1-2).
		st.SetText("alpha beta\n" + makeNumberedLines(25))
		st.SetSelection(CollapsedSelection(0))
		hc.Settle()
		selAction = "down_panic"
		downPanicked := false
		func() {
			defer func() {
				if recover() != nil {
					downPanicked = true
				}
			}()
			sendEditMouseDown(hc, pt2, ModifierNone, 0)
		}()
		hc.Frame()
		hc.Advance(40 * time.Millisecond)
		if !downPanicked || hc.win.input.editable.drag.active || hc.win.input.editable.lastClick.count != 0 ||
			hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatalf("down panic rollback failed: panicked=%v active=%v clicks=%d hasTimer=%v",
				downPanicked, hc.win.input.editable.drag.active, hc.win.input.editable.lastClick.count,
				hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey))
		}
		sendEditMouseUp(hc, btnPt)
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Position: btnPt})
		if cur, ok := resolveWindowCursor(hc.win); !ok || cur == CursorText {
			t.Fatalf("cursor after down panic rollback over button must not force CursorText, got cur=%v ok=%v", cur, ok)
		}

		// A2b. Codex P1-1: begin callback stops gen1 -> starts replacement gen2 -> panics ->
		// unconditional resetEditableInteraction tears down gen2, timer, lastClick & cursor.
		st.SetSelection(CollapsedSelection(0))
		hc.Settle()
		selAction = "begin_replace_and_panic"
		beginRepPanicked := false
		func() {
			defer func() {
				if recover() != nil {
					beginRepPanicked = true
				}
			}()
			sendEditMouseDown(hc, pt2, ModifierNone, 0)
		}()
		hc.Frame()
		hc.Advance(40 * time.Millisecond)
		if !beginRepPanicked || hc.win.input.editable.drag.active || hc.win.input.editable.lastClick.count != 0 ||
			hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatalf("begin replace+panic rollback failed: panicked=%v active=%v clicks=%d hasTimer=%v",
				beginRepPanicked, hc.win.input.editable.drag.active, hc.win.input.editable.lastClick.count,
				hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey))
		}
		sendEditMouseUp(hc, btnPt)
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Position: btnPt})
		if cur, ok := resolveWindowCursor(hc.win); !ok || cur == CursorText {
			t.Fatalf("cursor after begin replace+panic over button must not force CursorText, got cur=%v ok=%v", cur, ok)
		}

		// A3. Reentrant replacement drag gen2 started inside OnSelectionChange on same node must NOT be killed by old gen1 return (P1-1).
		st.SetSelection(CollapsedSelection(0))
		hc.Settle()
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		gen1 := hc.win.input.editable.drag.gen
		selAction = "replace_drag_same_node"
		sendEditMouseMove(hc, belowPt)
		if !hc.win.input.editable.drag.active || hc.win.input.editable.drag.gen <= gen1 {
			t.Fatalf("old Move return must not kill replacement drag gen2: active=%v gen=%d gen1=%d",
				hc.win.input.editable.drag.active, hc.win.input.editable.drag.gen, gen1)
		}
		if hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("old Move return must not arm ghost edge timer for replaced in-bounds drag session")
		}
		sendEditMouseUp(hc, belowPt)

		// A4. Focus settlement Blur() and transfer to another control stops active editable drag & edge timer (P1-3).
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		sendEditMouseMove(hc, belowPt)
		if !hc.win.input.editable.drag.active || !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("expected active drag and edge timer before Blur")
		}
		hc.Blur()
		hc.Settle()
		if hc.win.input.editable.drag.active || hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("Blur()+Settle() must stop editable drag and disarm edge timer")
		}
		offBlur, selBlur := ctrl.Offset().Y, st.PeekSelection()
		hc.Advance(60 * time.Millisecond)
		if ctrl.Offset().Y != offBlur || st.PeekSelection() != selBlur {
			t.Fatalf("Advance after Blur must not scroll or change selection: off %v->%v sel %+v->%+v",
				offBlur, ctrl.Offset().Y, selBlur, st.PeekSelection())
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Position: btnPt})
		if cur, ok := resolveWindowCursor(hc.win); !ok || cur == CursorText {
			t.Fatalf("cursor over button after Blur stopped drag must not stay CursorText: cur=%v ok=%v", cur, ok)
		}
		sendEditMouseUp(hc, belowPt)

		// Focus transfer to cap_btn while dragging stops drag & timer immediately on Settle().
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		sendEditMouseMove(hc, belowPt)
		hc.Focus(uint64(capBtnID))
		hc.Settle()
		if hc.win.input.editable.drag.active || hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("transferring focus to another control must stop editable drag and disarm edge timer")
		}
		offXfer, selXfer := ctrl.Offset().Y, st.PeekSelection()
		hc.Advance(60 * time.Millisecond)
		if ctrl.Offset().Y != offXfer || st.PeekSelection() != selXfer {
			t.Fatalf("Advance after focus transfer must not scroll or change selection: off %v->%v", offXfer, ctrl.Offset().Y)
		}
		sendEditMouseUp(hc, belowPt)

		// B. SetText("x") during Move OnSelectionChange stops drag & prevents ghost timer.
		st.SetText("alpha beta\n" + makeNumberedLines(25))
		hc.Settle()
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		selAction = "shrink_text"
		sendEditMouseMove(hc, belowPt)
		if hc.win.input.editable.drag.active || hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("SetText during Move must stop drag and disarm edge scroll timer")
		}
		sendEditMouseUp(hc, belowPt)

		// C. CapturePointer inside Move OnSelectionChange resets editable interaction cleanly + handleCapturedDown
		// (also exercise handleCapturedDown abortExistingDrag & stopEditableDrag guards directly).
		st.SetText("alpha beta\n" + makeNumberedLines(25))
		hc.Settle()
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		selAction = "capture_and_restart"
		sendEditMouseMove(hc, pt2)
		if hc.win.input.editable.drag.active {
			t.Fatal("CapturePointer during Move must stop editable drag")
		}
		// Settle pending focus/selection work first so prepareDiscreteInput does not flush a frame before handleCapturedDown.
		hc.Settle()
		// Captured primary down clears lastClick and defensively aborts any lingering drag state & edge timer (P1-4).
		idx := hc.win.input.findSessionIdx(MousePointerID, PointerMouse)
		if idx < 0 || !hc.win.input.pointers[idx].capture.targetID.Valid() {
			t.Fatalf("expected active pointer capture before handleCapturedDown, idx=%d", idx)
		}
		hc.win.input.pointers[idx].drag.state = dragPending
		hc.win.input.editable.drag = editableDragSession{
			active:      true,
			gen:         hc.win.input.editable.nextDragGen + 1,
			pointerID:   MousePointerID,
			pointerType: PointerMouse,
			targetID:    edID,
			state:       st,
			textRev:     st.textRev,
		}
		hc.win.input.armEditableEdgeScrollTimer(edID, hc.win.currentNow())
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		if hc.win.input.editable.drag.active || hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("handleCapturedDown primary press must immediately stop matching editable drag and disarm edge timer before Up")
		}
		if hc.win.input.pointers[idx].drag.state != dragIdle {
			t.Fatalf("handleCapturedDown primary press must abort regular drag, got state=%v", hc.win.input.pointers[idx].drag.state)
		}
		sendEditMouseUp(hc, pt1)

		// D. Live switch multi-line -> single-line during drag: retireEditableOnCommit disarms timer while keeping drag alive!
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		sendEditMouseMove(hc, belowPt)
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("expected armed edge scroll timer before switch to single-line")
		}
		multiMode.Set(false)
		hc.Settle()
		if !hc.win.input.editable.drag.active {
			t.Fatal("live switch to single-line should keep drag selection alive")
		}
		if hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("retireEditableOnCommit must disarm edge scroll timer when switching to single-line")
		}
		sendEditMouseUp(hc, belowPt)
		multiMode.Set(true)
		hc.Settle()

		// D2. Live switch multi-line -> single-line during triple-click paragraph drag:
		// retireEditableOnCommit disarms edge scroll AND re-anchors to full single-line [0, len(text)]
		// so subsequent Move never inherits a stale multi-line sub-paragraph anchor.
		st.SetText("para1\npara2\npara3\n")
		hc.Settle()
		para2Pt := Point{X: pt1.X + 8, Y: pt1.Y + 20}
		hc.Advance(600 * time.Millisecond)
		sendEditMouseDown(hc, para2Pt, ModifierNone, 1)
		sendEditMouseUp(hc, para2Pt)
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, para2Pt, ModifierNone, 2)
		sendEditMouseUp(hc, para2Pt)
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, para2Pt, ModifierNone, 3)
		if hc.win.input.editable.drag.mode != editableSelectParagraph || hc.win.input.editable.drag.anchorStart == 0 {
			t.Fatalf("expected multi-line paragraph drag on 2nd paragraph, got mode=%d anchor=[%d,%d]",
				hc.win.input.editable.drag.mode, hc.win.input.editable.drag.anchorStart, hc.win.input.editable.drag.anchorEnd)
		}
		multiMode.Set(false)
		hc.Settle()
		if !hc.win.input.editable.drag.active {
			t.Fatal("triple-click paragraph drag must remain active on multi->single switch")
		}
		if hc.win.input.editable.drag.anchorStart != 0 || hc.win.input.editable.drag.anchorEnd != len(st.PeekText()) {
			t.Fatalf("multi->single paragraph drag anchor not rebased to [0,%d]: got [%d,%d]",
				len(st.PeekText()), hc.win.input.editable.drag.anchorStart, hc.win.input.editable.drag.anchorEnd)
		}
		sendEditMouseMove(hc, pt1)
		if sel := st.PeekSelection(); sel != (TextSelection{Anchor: 0, Focus: len(st.PeekText())}) {
			t.Fatalf("Move after multi->single paragraph drag got %+v, want full single-line [0,%d]", sel, len(st.PeekText()))
		}
		sendEditMouseUp(hc, pt1)
		multiMode.Set(true)
		st.SetText("alpha beta\n" + makeNumberedLines(25))
		hc.Settle()

		// E. Move OnSelectionChange unmounts node via Frame() -> stops drag cleanly.
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		selAction = "unmount_in_move"
		sendEditMouseMove(hc, pt2)
		if hc.win.input.editable.drag.active {
			t.Fatal("unmounting editable inside Move must stop drag")
		}
		sendEditMouseUp(hc, pt2)
		mountEd.Set(true)
		hc.Settle()

		// F. Tick reentrancy: deactivate, hide, and panic inside onEditableEdgeScrollTick callback.
		edID, _ = hc.win.pipeline.tree.lookupByID("ed")
		eb = hc.win.pipeline.tree.arena.resolve(edID).bounds
		pt1 = Point{X: eb.X + 12, Y: eb.Y + 12}
		belowPt = Point{X: eb.X + 20, Y: eb.Y + eb.Height + 120}

		// F1. Deactivate during tick.
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		sendEditMouseMove(hc, belowPt)
		selAction = "tick_deactivate"
		hc.Advance(80 * time.Millisecond)
		if hc.win.input.editable.drag.active || hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("SetWindowActive(false) during tick must stop drag and disarm timer")
		}
		hc.SetWindowActive(true)
		hc.Settle()

		// F2. Hide during tick.
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		sendEditMouseMove(hc, belowPt)
		selAction = "tick_hide"
		hc.Advance(80 * time.Millisecond)
		if hc.win.input.editable.drag.active || hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("hide() during tick must stop drag and disarm timer")
		}
		hc.win.show()
		hc.Settle()

		// F3. Panic during tick -> defer stops drag cleanly with 0 ghost timer.
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		sendEditMouseMove(hc, belowPt)
		selAction = "tick_panic"
		panicked := false
		func() {
			defer func() {
				if recover() != nil {
					panicked = true
				}
			}()
			hc.Advance(80 * time.Millisecond)
		}()
		if !panicked || hc.win.input.editable.drag.active || hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatalf("tick panic recovery failed: panicked=%v active=%v hasTimer=%v",
				panicked, hc.win.input.editable.drag.active, hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey))
		}
		sendEditMouseUp(hc, belowPt)

		// F4. Codex P1-1: tick callback stops gen1 -> starts replacement gen2 -> panics ->
		// unconditional resetEditableInteraction tears down gen2, timer, lastClick & cursor.
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		sendEditMouseMove(hc, belowPt)
		selAction = "tick_replace_and_panic"
		tickRepPanicked := false
		func() {
			defer func() {
				if recover() != nil {
					tickRepPanicked = true
				}
			}()
			hc.Advance(80 * time.Millisecond)
		}()
		hc.Frame()
		if !tickRepPanicked || hc.win.input.editable.drag.active || hc.win.input.editable.lastClick.count != 0 ||
			hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatalf("tick replace+panic rollback failed: panicked=%v active=%v clicks=%d hasTimer=%v",
				tickRepPanicked, hc.win.input.editable.drag.active, hc.win.input.editable.lastClick.count,
				hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey))
		}
		sendEditMouseUp(hc, btnPt)
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Position: btnPt})
		if cur, ok := resolveWindowCursor(hc.win); !ok || cur == CursorText {
			t.Fatalf("cursor after tick replace+panic over button must not force CursorText, got cur=%v ok=%v", cur, ok)
		}

		// F5. Neon P2-3: rearmEditableEdgeScrollAfterDiscard stops stale drag when resolveLiveEditableForDrag returns nil.
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		sendEditMouseMove(hc, belowPt)
		st.SetText("mutated-stale-before-budget-discard")
		hc.win.input.rearmEditableEdgeScrollAfterDiscard(hc.win.currentNow())
		if hc.win.input.editable.drag.active || hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("rearmEditableEdgeScrollAfterDiscard must stop stale drag and disarm timer")
		}
		sendEditMouseUp(hc, belowPt)
		st.SetText("alpha beta\n" + makeNumberedLines(25))
		hc.Settle()

		// G. Teardown paths: handleFullCancel, handleSingleButtonCancel, abortDragOnMovePanic (even with missing session),
		// retireForFlushAbort, and direct onEditableEdgeScrollTick stale/inactive/disarm guards.
		// G1. Full cancel.
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		hc.win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonNone, Position: pt1})
		if hc.win.input.editable.drag.active {
			t.Fatal("handleFullCancel must stop editable drag")
		}
		// G2. Single button cancel (with primary editable drag).
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		hc.win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt1})
		if hc.win.input.editable.drag.active {
			t.Fatal("handleSingleButtonCancel must stop editable drag")
		}
		// G3. abortDragOnMovePanic before sessIdx < 0 resets drag and lastClick symmetrically with begin/tick unwind.
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		hc.win.input.pointers = hc.win.input.pointers[:0]
		hc.win.input.abortDragOnMovePanic(MousePointerID, PointerMouse)
		if hc.win.input.editable.drag.active || hc.win.input.editable.lastClick.count != 0 {
			t.Fatalf("abortDragOnMovePanic must reset editable drag & lastClick even when session missing: active=%v clicks=%d",
				hc.win.input.editable.drag.active, hc.win.input.editable.lastClick.count)
		}
		// G4. retireForFlushAbort resets editable interaction.
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		hc.win.input.retireForFlushAbort()
		if hc.win.input.editable.drag.active || hc.win.input.editable.lastClick.count != 0 {
			t.Fatal("retireForFlushAbort must reset editable drag & lastClick")
		}
		// G5. Direct onEditableEdgeScrollTick guards: inactive window, stale/dead drag, non-scrollable, and inside viewport.
		hc.SetWindowActive(false)
		hc.win.onEditableEdgeScrollTick()
		hc.SetWindowActive(true)
		hc.Settle()
		hc.win.onEditableEdgeScrollTick() // inactive drag -> resolveLiveEditableForDrag returns nil
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		hc.win.onEditableEdgeScrollTick() // lastPos inside viewport -> dir == 0 -> disarms
		// Non-scrollable node guard inside onEditableEdgeScrollTick & syncEditableEdgeScrollTimer + editableVisiblePadBox hidden guard.
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		origFlags := edNode.flags
		edNode.flags &^= flagScrollable
		hc.win.onEditableEdgeScrollTick()
		hc.win.input.syncEditableEdgeScrollTimer(edNode, belowPt)
		edNode.flags |= flagHidden
		if _, _, _, ok := editableVisiblePadBox(hc.win.pipeline.tree, edNode); ok {
			t.Fatal("hidden node editableVisiblePadBox must return ok=false")
		}
		hc.win.input.beginEditablePointerGesture(edNode, PointerEvent{Position: pt1}, 0)
		edNode.flags = origFlags
		// Also test updateEditableDragOnMove stale textRev guard.
		st.SetText("mutated-before-move")
		hc.win.input.updateEditableDragOnMove(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt2})
		if hc.win.input.editable.drag.active {
			t.Fatal("stale textRev on updateEditableDragOnMove must stop drag")
		}
		sendEditMouseUp(hc, pt2)
		// Verify retireEditableOnCommit clears lastClick when node unmounts.
		st.SetText("alpha beta\n" + makeNumberedLines(10))
		hc.Settle()
		sendEditMouseDown(hc, pt1, ModifierNone, 0)
		sendEditMouseUp(hc, pt1)
		if hc.win.input.editable.lastClick.count == 0 {
			t.Fatal("expected non-zero editable.lastClick before unmount")
		}
		mountEd.Set(false)
		hc.Settle()
		if hc.win.input.editable.lastClick.count != 0 {
			t.Fatal("retireEditableOnCommit must clear lastClick when node unmounts")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("outer_scrollview_clip_nested_and_clip_empty_recovery", func(t *testing.T) {
		// Anchor 1: Small outer ScrollView (H=100) clipping a tall scrollable multi-line EditableText (H=500, 60 lines).
		caretWinY := func(t *testing.T, tr *treeStore, n *RenderNode, offset int, aff text.Affinity) (float32, float32) {
			t.Helper()
			ec := n.editableCold()
			localPadBox, localContentRect, pad := editablePaddingAndContentRect(n)
			winPadBox := shiftRectToWindowCoords(tr, n, localPadBox)
			scale := normalizeScale(tr.presentedScale)
			var scrollY float32
			if sc := n.scrollCold(); sc != nil {
				scrollY = sc.presentedScrollShift(scale).Y
			}
			textOriginY := winPadBox.Y + pad[0] - scrollY
			shiftFn := ec.lineShiftFunc(max(localContentRect.Width, 0), scale)
			_, cyPx := ec.blocks.Caret(offset, aff, shiftFn)
			return textOriginY + cyPx/scale, ec.blocks.LineHeight() / scale
		}

		// 1A: Single outer ScrollView vertical clip + overshoot clamp + at-bottom clipped guard + clip-empty & scroll-back recovery + topClipped upward drag.
		st := NewTextFieldState(makeNumberedLines(60))
		edCtrl := NewScrollController()
		outerCtrl := NewScrollController()
		hc := newManualClockEditableHC(Func(func(*Cx) Element {
			return Column(
				Div().Style(NewStyle().Width(20).Height(20).Build()),
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: outerCtrl,
					Child: Column(
						Div().Style(NewStyle().Width(220).Height(80).Build()),
						EditableText(EditableTextSpec{
							State:            st,
							LineLimits:       MultiLine(2, 60),
							ScrollController: edCtrl,
						}).ID("ed").Style(NewStyle().Width(220).Height(500).Padding(4).Build()),
						Div().Style(NewStyle().Width(220).Height(400).Build()),
					),
				}).ID("outer").Style(NewStyle().Width(240).Height(100).Build()),
			)
		}), 300, 200, 1)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		// Focus ed first so pointer down does not enqueue RevealFocus and move outer ScrollView away from Y=80.
		hc.Focus(uint64(edID))
		hc.Settle()
		// Scroll outer down by 80px programmatically (without clicking outside) so EditableText stays focused and bottom-clipped.
		scrollCtrlTo(hc, outerCtrl, Point{Y: 80})

		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		vis, topClip, botClip, ok := editableVisiblePadBox(hc.win.pipeline.tree, edNode)
		if !ok || topClip || !botClip || vis.Height < 90 || vis.Height > 105 {
			t.Fatalf("expected bottom-clipped visPadBox ~100px, got vis=%+v topClip=%v botClip=%v ok=%v", vis, topClip, botClip, ok)
		}
		visBottom := vis.Y + vis.Height
		insidePt := Point{X: vis.X + 16, Y: vis.Y + 12}

		// Pointer 1px past visible bottom (still well inside full 500px padBox) must arm timer and scroll editor!
		sendEditMouseDown(hc, insidePt, ModifierNone, 0)
		sendEditMouseMove(hc, Point{X: insidePt.X, Y: visBottom + 1})
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("dragging 1px past outer ScrollView visible bottom must arm edge scroll timer")
		}
		hc.Advance(40 * time.Millisecond)
		hc.Frame()
		if edCtrl.Offset().Y <= 0 {
			t.Fatalf("edge scroll did not scroll bottom-clipped editable: offset=%v", edCtrl.Offset().Y)
		}

		// Large overshoot (+150px, still inside 500px full padBox): selection must clamp strictly to visible bottom line!
		sendEditMouseMove(hc, Point{X: insidePt.X, Y: visBottom + 150})
		selAtMove := st.PeekSelection()
		cy, lineH := caretWinY(t, hc.win.pipeline.tree, edNode, selAtMove.Focus, st.affinity)
		if cy > visBottom+0.5 || selAtMove.Focus >= len(st.PeekText()) {
			t.Fatalf("clipped overshoot leaked selection below visible bottom: focus=%d len=%d caretY=%v visBottom=%v",
				selAtMove.Focus, len(st.PeekText()), cy, visBottom)
		}
		// Advance ticks: selection advances smoothly while staying inside visible clip even after hitting edCtrl.Info().Max.Y!
		for range 160 {
			hc.Advance(20 * time.Millisecond)
		}
		hc.Frame()
		if !edCtrl.Info().AtBottom() {
			t.Fatalf("expected clipped editable to reach bottom, got %+v", edCtrl.Info())
		}
		sendEditMouseMove(hc, Point{X: insidePt.X, Y: visBottom + 150})
		selAtBottom := st.PeekSelection()
		cyBottom, _ := caretWinY(t, hc.win.pipeline.tree, edNode, selAtBottom.Focus, st.affinity)
		if cyBottom > visBottom+0.5 || selAtBottom.Focus >= len(st.PeekText()) {
			t.Fatalf("bottom-clipped editable at max.Y must NOT penetrate outer clip to len(text): focus=%d len=%d caretY=%v visBottom=%v bounds=%+v edInfo=%+v",
				selAtBottom.Focus, len(st.PeekText()), cyBottom, visBottom, edNode.bounds, edCtrl.Info())
		}
		if selAtBottom.Focus <= selAtMove.Focus {
			t.Fatalf("selection did not advance as clipped editable scrolled: move=%d bottom=%d", selAtMove.Focus, selAtBottom.Focus)
		}

		// Reverse drag above visible top scrolls upward and clamps to visible top line.
		offBeforeUp := edCtrl.Offset().Y
		sendEditMouseMove(hc, Point{X: insidePt.X, Y: vis.Y - 20})
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("dragging above visible top must arm upward edge scroll timer")
		}
		hc.Advance(50 * time.Millisecond)
		hc.Frame()
		if edCtrl.Offset().Y >= offBeforeUp {
			t.Fatalf("upward edge scroll failed: before=%v after=%v", offBeforeUp, edCtrl.Offset().Y)
		}
		cyUp, _ := caretWinY(t, hc.win.pipeline.tree, edNode, st.PeekSelection().Focus, st.affinity)
		if cyUp < vis.Y-lineH || cyUp > visBottom {
			t.Fatalf("upward drag caret escaped visible clip: caretY=%v vis=[%v,%v]", cyUp, vis.Y, visBottom)
		}

		// Ancestor shifts intersection so editable is topClipped too: scroll outer down by 120px (top 40px of editor clipped!).
		scrollCtrlTo(hc, outerCtrl, Point{Y: 120})
		vis2, topClip2, botClip2, ok2 := editableVisiblePadBox(hc.win.pipeline.tree, edNode)
		if !ok2 || !topClip2 || !botClip2 {
			t.Fatalf("expected both topClip and botClip after outer scroll 120, got top=%v bot=%v ok=%v", topClip2, botClip2, ok2)
		}
		// Keep scrolling up to offset 0 while topClipped -> must NOT jump to offset 0 above clipped top edge!
		for range 120 {
			hc.Advance(20 * time.Millisecond)
		}
		hc.Frame()
		sendEditMouseMove(hc, Point{X: insidePt.X, Y: vis2.Y - 30})
		if st.PeekSelection().Focus == 0 {
			t.Fatalf("topClipped editable at offset 0 must not penetrate top outer clip to byte 0: sel=%+v", st.PeekSelection())
		}

		// Vertical clip-empty: scroll outer past editor (Y=700) -> retireEditableOnCommit disarms timer, keeps drag alive, Move does NOT mutate selection!
		sendEditMouseMove(hc, Point{X: insidePt.X, Y: vis2.Y + vis2.Height + 30})
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("expected armed timer before clipping editor out of view")
		}
		scrollCtrlTo(hc, outerCtrl, Point{Y: 700})
		if _, _, _, visOK := editableVisiblePadBox(hc.win.pipeline.tree, edNode); visOK {
			t.Fatal("expected editor vertically clipped out of view")
		}
		if !hc.win.input.editable.drag.active {
			t.Fatal("vertical clip-empty must keep drag session alive")
		}
		if hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("retireEditableOnCommit must immediately disarm edge timer when clipped out of view")
		}
		selWhileHidden := st.PeekSelection()
		offWhileHidden := edCtrl.Offset().Y
		sendEditMouseMove(hc, Point{X: insidePt.X, Y: vis2.Y + vis2.Height + 80})
		hc.win.onEditableEdgeScrollTick()
		if st.PeekSelection() != selWhileHidden || edCtrl.Offset().Y != offWhileHidden ||
			hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatalf("clipped-empty editor must not mutate selection, scroll, or arm timer: sel %+v->%+v off %v->%v",
				selWhileHidden, st.PeekSelection(), offWhileHidden, edCtrl.Offset().Y)
		}

		// Scroll outer back into view (Y=80) -> dragging recovers immediately!
		scrollCtrlTo(hc, outerCtrl, Point{Y: 80})
		sendEditMouseMove(hc, Point{X: insidePt.X, Y: visBottom + 40})
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("scrolling editor back into view must restore edge scroll timer on drag")
		}
		hc.Advance(40 * time.Millisecond)
		hc.Frame()
		if edCtrl.Offset().Y <= offWhileHidden {
			t.Fatalf("scrolling editor back into view must resume edge auto-scroll: before=%v after=%v", offWhileHidden, edCtrl.Offset().Y)
		}
		sendEditMouseUp(hc, Point{X: insidePt.X, Y: visBottom + 40})
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}

		// 1B: Horizontal clip-empty stops timer and prevents blind selection mutation while keeping drag alive.
		stH := NewTextFieldState(makeNumberedLines(40))
		edCtrlH := NewScrollController()
		outerCtrlH := NewScrollController()
		hcH := newManualClockEditableHC(Func(func(*Cx) Element {
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisHorizontal,
				Controller: outerCtrlH,
				Child: Row(
					EditableText(EditableTextSpec{
						State:            stH,
						LineLimits:       MultiLine(2, 4),
						ScrollController: edCtrlH,
					}).ID("edh").Style(NewStyle().Width(120).Height(80).Build()),
					Div().Style(NewStyle().Width(400).Height(80).Build()),
				),
			}).Style(NewStyle().Width(120).Height(90).Build())
		}), 200, 140, 1)
		defer hcH.Close()
		edHID, _ := hcH.win.pipeline.tree.lookupByID("edh")
		hcH.Focus(uint64(edHID))
		hcH.Settle()
		edHNode := hcH.win.pipeline.tree.arena.resolve(edHID)
		visH, _, _, okH := editableVisiblePadBox(hcH.win.pipeline.tree, edHNode)
		if !okH {
			t.Fatal("expected horizontal editor initially visible")
		}
		sendEditMouseDown(hcH, Point{X: visH.X + 12, Y: visH.Y + 12}, ModifierNone, 0)
		sendEditMouseMove(hcH, Point{X: visH.X + 12, Y: visH.Y + visH.Height + 30})
		if !hcH.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("expected armed timer before horizontal clip-out")
		}
		scrollCtrlTo(hcH, outerCtrlH, Point{X: 250})
		if _, _, _, stillVis := editableVisiblePadBox(hcH.win.pipeline.tree, edHNode); stillVis {
			t.Fatal("expected horizontally scrolled-out editor to return visOK=false")
		}
		if !hcH.win.input.editable.drag.active || hcH.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("horizontal clip-empty must keep drag active while disarming edge timer")
		}
		selHBefore := stH.PeekSelection()
		sendEditMouseMove(hcH, Point{X: visH.X + 12, Y: visH.Y + visH.Height + 80})
		if stH.PeekSelection() != selHBefore {
			t.Fatalf("horizontally clipped-empty editor must not mutate selection: %+v -> %+v", selHBefore, stH.PeekSelection())
		}
		sendEditMouseUp(hcH, Point{X: visH.X + 12, Y: visH.Y + visH.Height + 80})

		// 1C: Two-level nested ScrollViews with both scrolled offsets -> intersection governs trigger and clamping.
		stN := NewTextFieldState(makeNumberedLines(60))
		edCtrlN := NewScrollController()
		innerSVCtrl := NewScrollController()
		outerSVCtrl := NewScrollController()
		hcN := newManualClockEditableHC(Func(func(*Cx) Element {
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: outerSVCtrl,
				Child: Column(
					Div().Style(NewStyle().Width(220).Height(30).Build()),
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: innerSVCtrl,
						Child: Column(
							Div().Style(NewStyle().Width(200).Height(25).Build()),
							EditableText(EditableTextSpec{
								State:            stN,
								LineLimits:       MultiLine(2, 60),
								ScrollController: edCtrlN,
							}).ID("edn").Style(NewStyle().Width(200).Height(400).Build()),
						),
					}).Style(NewStyle().Width(220).Height(140).Build()),
					Div().Style(NewStyle().Width(220).Height(200).Build()),
				),
			}).Style(NewStyle().Width(240).Height(110).Build())
		}), 280, 160, 1)
		defer hcN.Close()
		edNID, _ := hcN.win.pipeline.tree.lookupByID("edn")
		hcN.Focus(uint64(edNID))
		hcN.Settle()
		scrollCtrlTo(hcN, outerSVCtrl, Point{Y: 30})
		scrollCtrlTo(hcN, innerSVCtrl, Point{Y: 25})
		edNNode := hcN.win.pipeline.tree.arena.resolve(edNID)
		visN, _, botClipN, okN := editableVisiblePadBox(hcN.win.pipeline.tree, edNNode)
		if !okN || !botClipN || visN.Height < 105 || visN.Height > 115 {
			t.Fatalf("nested ScrollViews expected ~110px intersection height, got vis=%+v botClip=%v ok=%v", visN, botClipN, okN)
		}
		visNBottom := visN.Y + visN.Height
		sendEditMouseDown(hcN, Point{X: visN.X + 12, Y: visN.Y + 12}, ModifierNone, 0)
		sendEditMouseMove(hcN, Point{X: visN.X + 12, Y: visNBottom + 1})
		if !hcN.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("nested ScrollViews: dragging 1px past intersection bottom must arm timer")
		}
		hcN.Advance(40 * time.Millisecond)
		hcN.Frame()
		if edCtrlN.Offset().Y <= 0 {
			t.Fatalf("nested ScrollViews edge scroll failed: offset=%v", edCtrlN.Offset().Y)
		}
		cyN, _ := caretWinY(t, hcN.win.pipeline.tree, edNNode, stN.PeekSelection().Focus, stN.affinity)
		if cyN > visNBottom+0.5 {
			t.Fatalf("nested ScrollViews selection penetrated intersection bottom: caretY=%v visBottom=%v", cyN, visNBottom)
		}
		sendEditMouseUp(hcN, Point{X: visN.X + 12, Y: visNBottom + 1})
		if err := hcN.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("unclipped_large_overshoot_clamp_boundary_settle_nonscrollable_and_whitebox", func(t *testing.T) {
		// Anchor 2A: Unclipped scrollable multi-line editor with pad==0 (60 lines, H=80):
		// Throwing pointer +600px below bottom on Move must clamp strictly to first-screen visible bottom line
		// (NEVER jumping to line 34 or len(text)), then smoothly settle to len(text) once ticks reach bottom!
		st := NewTextFieldState(makeNumberedLines(60))
		ctrl := NewScrollController()
		hc := newManualClockEditableHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:            st,
				LineLimits:       MultiLine(3, 4),
				ScrollController: ctrl,
			}).ID("ed").Style(NewStyle().Width(220).Height(80).Build())
		}), 280, 200, 1)
		defer hc.Close()

		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		ec := edNode.editableCold()
		vis, topClip, botClip, ok := editableVisiblePadBox(hc.win.pipeline.tree, edNode)
		if !ok || topClip || botClip {
			t.Fatalf("expected unclipped visible padBox, got vis=%+v top=%v bot=%v ok=%v", vis, topClip, botClip, ok)
		}
		visBottom := vis.Y + vis.Height
		scale := normalizeScale(hc.win.pipeline.tree.presentedScale)
		lineH := ec.blocks.LineHeight() / scale
		localPadBox, localContentRect, pad := editablePaddingAndContentRect(edNode)
		winPadBox := shiftRectToWindowCoords(hc.win.pipeline.tree, edNode, localPadBox)
		shiftFn := ec.lineShiftFunc(max(localContentRect.Width, 0), scale)

		// Down near top, then throw pointer +600px below bottom while offset.Y == 0.
		sendEditMouseDown(hc, Point{X: vis.X + 10, Y: vis.Y + 6}, ModifierNone, 0)
		sendEditMouseMove(hc, Point{X: vis.X + 10, Y: visBottom + 600})
		selMove := st.PeekSelection()
		_, cyMovePx := ec.blocks.Caret(selMove.Focus, st.affinity, shiftFn)
		cyMove := winPadBox.Y + pad[0] - edNode.scrollCold().presentedScrollShift(scale).Y + cyMovePx/scale
		if cyMove > visBottom+0.5 || selMove.Focus > 200 {
			t.Fatalf("unclipped +600px overshoot jumped off-screen: focus=%d caretY=%v visBottom=%v", selMove.Focus, cyMove, visBottom)
		}
		// Advance ticks until reaching bottom -> with pad==0 and !botClip, selection cleanly settles to len(text)!
		for range 160 {
			hc.Advance(20 * time.Millisecond)
		}
		hc.Frame()
		if !ctrl.Info().AtBottom() || hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatalf("expected bottom reached & timer disarmed: info=%+v hasTimer=%v",
				ctrl.Info(), hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey))
		}
		if st.PeekSelection().Focus != len(st.PeekText()) {
			t.Fatalf("at unclipped bottom (pad==0), selection must settle to len(text)=%d, got %+v", len(st.PeekText()), st.PeekSelection())
		}

		// Throw pointer -600px above top while at bottom -> Move clamps to current visible top line (focus > 0),
		// then advancing ticks to top settles cleanly to byte 0!
		sendEditMouseMove(hc, Point{X: vis.X + 10, Y: vis.Y - 600})
		selUpMove := st.PeekSelection()
		if selUpMove.Focus == 0 {
			t.Fatalf("unclipped -600px upward overshoot jumped straight to 0 before scrolling: sel=%+v", selUpMove)
		}
		_, cyUpPx := ec.blocks.Caret(selUpMove.Focus, st.affinity, shiftFn)
		cyUp := winPadBox.Y + pad[0] - edNode.scrollCold().presentedScrollShift(scale).Y + cyUpPx/scale
		if cyUp < vis.Y-lineH || cyUp > visBottom {
			t.Fatalf("upward overshoot caret not on visible top line: caretY=%v vis=[%v,%v]", cyUp, vis.Y, visBottom)
		}
		for range 160 {
			hc.Advance(20 * time.Millisecond)
		}
		hc.Frame()
		if !ctrl.Info().AtTop() || st.PeekSelection().Focus != 0 {
			t.Fatalf("at unclipped top (pad==0), selection must settle to 0: info=%+v sel=%+v", ctrl.Info(), st.PeekSelection())
		}
		sendEditMouseUp(hc, Point{X: vis.X + 10, Y: vis.Y - 600})

		// Anchor 2B: Non-scrollable unclipped multi-line editor (3 short lines, max.Y == 0):
		// Dragging below bottom selects len(text) directly; dragging above top selects 0 directly.
		stShort := NewTextFieldState("line0\nline1\nline2")
		ctrlShort := NewScrollController()
		hcShort := newManualClockEditableHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:            stShort,
				LineLimits:       MultiLine(3, 6),
				ScrollController: ctrlShort,
			}).ID("short").Style(NewStyle().Width(200).Height(120).Build())
		}), 240, 160, 1)
		defer hcShort.Close()
		sID, _ := hcShort.win.pipeline.tree.lookupByID("short")
		sNode := hcShort.win.pipeline.tree.arena.resolve(sID)
		if ctrlShort.Info().Max.Y != 0 {
			t.Fatalf("expected non-scrollable max.Y==0, got %+v", ctrlShort.Info())
		}
		sb := sNode.bounds
		sendEditMouseDown(hcShort, Point{X: sb.X + 15, Y: sb.Y + 25}, ModifierNone, 0)
		sendEditMouseMove(hcShort, Point{X: sb.X + 15, Y: sb.Y + sb.Height + 100})
		if stShort.PeekSelection().Focus != len(stShort.PeekText()) {
			t.Fatalf("non-scrollable drag below must select to len(text)=%d, got %+v", len(stShort.PeekText()), stShort.PeekSelection())
		}
		sendEditMouseMove(hcShort, Point{X: sb.X + 15, Y: sb.Y - 100})
		if stShort.PeekSelection().Focus != 0 {
			t.Fatalf("non-scrollable drag above must select to 0, got %+v", stShort.PeekSelection())
		}
		sendEditMouseUp(hcShort, Point{X: sb.X + 15, Y: sb.Y - 100})

		// Anchor 2C: editableVisiblePadBox & editableScrollablePadBox white-box boundary coverage.
		if _, _, _, wbOK := editableVisiblePadBox(nil, edNode); wbOK {
			t.Fatal("t == nil must return ok=false")
		}
		if _, _, _, wbOK := editableVisiblePadBox(hc.win.pipeline.tree, nil); wbOK {
			t.Fatal("n == nil must return ok=false")
		}
		origBounds := edNode.bounds
		edNode.bounds.Height = 0
		if _, _, _, wbOK := editableVisiblePadBox(hc.win.pipeline.tree, edNode); wbOK {
			t.Fatal("empty padBox (height=0) must return ok=false")
		}
		if _, _, scOK := hc.win.input.editableScrollablePadBox(hc.win.pipeline.tree, edNode); scOK {
			t.Fatal("empty padBox must fail editableScrollablePadBox")
		}
		edNode.bounds = origBounds
		edNode.bounds.X = float32(math.Inf(1))
		if _, _, _, wbOK := editableVisiblePadBox(hc.win.pipeline.tree, edNode); wbOK {
			t.Fatal("+Inf bounds must return ok=false")
		}
		edNode.bounds.X = float32(math.NaN())
		if _, _, _, wbOK := editableVisiblePadBox(hc.win.pipeline.tree, edNode); wbOK {
			t.Fatal("NaN bounds must return ok=false")
		}
		edNode.bounds = origBounds
		edNode.scrollCold().canScrollY = false
		if _, _, scOK := hc.win.input.editableScrollablePadBox(hc.win.pipeline.tree, edNode); scOK {
			t.Fatal("canScrollY=false must fail editableScrollablePadBox")
		}
		edNode.scrollCold().canScrollY = true
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestEditablePointer25DUnmapClampEdgeScrollAndMultiClick(t *testing.T) {
	t.Parallel()
	longLines := "line 01 alpha\nline 02 bravo\nline 03 charlie\nline 04 delta\nline 05 echo\n" +
		"line 06 foxtrot\nline 07 golf\nline 08 hotel\nline 09 india\nline 10 juliet\n" +
		"line 11 kilo\nline 12 lima\nline 13 mike\nline 14 november\n"

	t.Run("scale2_single_and_multiline_no_premature_clamp_or_edge_scroll", func(t *testing.T) {
		t.Parallel()
		stMulti := NewTextFieldState(longLines)
		stSingle := NewTextFieldState("abcdefghijklmno")
		ctrl := NewScrollController()
		hc := newManualClockEditableHC(Func(func(*Cx) Element {
			return Div(
				EditableText(EditableTextSpec{
					State:            stMulti,
					LineLimits:       MultiLine(3, 5),
					ScrollController: ctrl,
				}).ID("ed_multi").Style(
					NewStyle().Absolute().Left(20).Top(20).Width(140).Height(70).Padding(4).
						ScaleEffect(2).EffectOrigin(0, 0).Build(),
				),
				EditableText(EditableTextSpec{
					State:      stSingle,
					LineLimits: SingleLine(),
				}).ID("ed_single").Style(
					NewStyle().Absolute().Left(20).Top(190).Width(140).Height(28).Padding(4).
						ScaleEffect(2).EffectOrigin(0, 0).Build(),
				),
			).Style(NewStyle().Width(360).Height(280).Build())
		}), 360, 280, 1)
		defer hc.Close()

		// Single-line ScaleEffect(2): visual width is 280 starting at x=20.
		// Clicking visual left (x=40 -> local 30) vs visual right (x=220 -> local 120).
		sendEditMouseDown(hc, Point{X: 40, Y: 210}, ModifierNone, 0)
		sendEditMouseUp(hc, Point{X: 40, Y: 210})
		offLeft := stSingle.PeekSelection().Focus
		hc.Advance(600 * time.Millisecond)
		sendEditMouseDown(hc, Point{X: 220, Y: 210}, ModifierNone, 0)
		sendEditMouseUp(hc, Point{X: 220, Y: 210})
		offRight := stSingle.PeekSelection().Focus
		if !(offRight > offLeft+2) {
			t.Fatalf("ScaleEffect(2) single-line caret did not track visual right: left=%d right=%d", offLeft, offRight)
		}

		// Multi-line ScaleEffect(2): local padBox y=[20..90], visual y=[20..160].
		// Dragging inside visual bottom at y=148 (local y=84 < 90) must NOT trigger edge scroll!
		sendEditMouseDown(hc, Point{X: 50, Y: 36}, ModifierNone, 0)
		sendEditMouseMove(hc, Point{X: 50, Y: 148})
		if hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("ScaleEffect(2) drag inside visual bottom (winY=148, localY=84) must NOT arm edge auto-scroll")
		}
		insideFocus := stMulti.PeekSelection().Focus
		if insideFocus == 0 {
			t.Fatal("ScaleEffect(2) drag to visual bottom should advance selection past start")
		}

		// Dragging past visual bottom at y=180 (local y=100 > 90) MUST arm edge scroll and scroll on tick.
		sendEditMouseMove(hc, Point{X: 50, Y: 180})
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("ScaleEffect(2) drag past visual bottom (winY=180, localY=100) must arm edge auto-scroll")
		}
		hc.Advance(48 * time.Millisecond)
		if ctrl.Info().Offset.Y <= 0 {
			t.Fatalf("ScaleEffect(2) edge auto-scroll tick failed to scroll down: %+v", ctrl.Info())
		}
		sendEditMouseUp(hc, Point{X: 50, Y: 180})
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("scale_half_drag_past_visual_bottom_triggers_edge_scroll", func(t *testing.T) {
		t.Parallel()
		st := NewTextFieldState(longLines)
		ctrl := NewScrollController()
		hc := newManualClockEditableHC(Func(func(*Cx) Element {
			return Div(
				EditableText(EditableTextSpec{
					State:            st,
					LineLimits:       MultiLine(3, 5),
					ScrollController: ctrl,
				}).ID("ed_half").Style(
					NewStyle().Absolute().Left(20).Top(20).Width(140).Height(80).Padding(4).
						ScaleEffect(0.5).EffectOrigin(0, 0).Build(),
				),
			).Style(NewStyle().Width(240).Height(180).Build())
		}), 240, 180, 1)
		defer hc.Close()

		// Local y=[20..100], visual y=[20..60]. Dragging to winY=75 (between 60 and 100) MUST trigger edge scroll!
		sendEditMouseDown(hc, Point{X: 40, Y: 30}, ModifierNone, 0)
		sendEditMouseMove(hc, Point{X: 40, Y: 75})
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("ScaleEffect(0.5) drag past visual bottom (winY=75, localY=130) must arm edge auto-scroll")
		}
		hc.Advance(48 * time.Millisecond)
		if ctrl.Info().Offset.Y <= 0 {
			t.Fatalf("ScaleEffect(0.5) edge auto-scroll tick failed to scroll down: %+v", ctrl.Info())
		}
		sendEditMouseUp(hc, Point{X: 40, Y: 75})
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("rotation_pi_over_2_click_direction_and_rotated_edge_scroll", func(t *testing.T) {
		t.Parallel()
		stSingle := NewTextFieldState("abcdefghijklmno")
		stMulti := NewTextFieldState(longLines)
		ctrl := NewScrollController()
		hc := newManualClockEditableHC(Func(func(*Cx) Element {
			return Div(
				EditableText(EditableTextSpec{
					State:      stSingle,
					LineLimits: SingleLine(),
				}).ID("rot_single").Style(
					NewStyle().Absolute().Left(20).Top(120).Width(160).Height(32).Padding(4).
						RotationEffect(math.Pi/2).Build(),
				),
				EditableText(EditableTextSpec{
					State:            stMulti,
					LineLimits:       MultiLine(3, 5),
					ScrollController: ctrl,
				}).ID("rot_multi").Style(
					NewStyle().Absolute().Left(190).Top(110).Width(120).Height(70).Padding(4).
						RotationEffect(math.Pi/2).Build(),
				),
			).Style(NewStyle().Width(360).Height(280).Build())
		}), 360, 280, 1)
		defer hc.Close()

		// rot_single bounds=[20,120,160,32], center=(100,136). +pi/2 rotates local +X to window +Y!
		sendEditMouseDown(hc, Point{X: 100, Y: 90}, ModifierNone, 0)
		sendEditMouseUp(hc, Point{X: 100, Y: 90})
		offTop := stSingle.PeekSelection().Focus
		hc.Advance(600 * time.Millisecond)
		sendEditMouseDown(hc, Point{X: 100, Y: 185}, ModifierNone, 0)
		sendEditMouseUp(hc, Point{X: 100, Y: 185})
		offBottom := stSingle.PeekSelection().Focus
		if !(offBottom > offTop+3) {
			t.Fatalf("RotationEffect(pi/2) clicks along rotated text direction failed: top=%d bottom=%d", offTop, offBottom)
		}

		// rot_multi bounds=[190,110,120,70], center=(250,145). +pi/2 rotates local +Y to window -X!
		// Dragging left to winX=195 (maps to local Y=145+55=200 > 180) must trigger downward edge scroll!
		sendEditMouseDown(hc, Point{X: 250, Y: 145}, ModifierNone, 0)
		sendEditMouseMove(hc, Point{X: 195, Y: 145})
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("RotationEffect(pi/2) drag past rotated bottom (winX=195) must arm edge auto-scroll")
		}
		hc.Advance(48 * time.Millisecond)
		if ctrl.Info().Offset.Y <= 0 {
			t.Fatalf("RotationEffect(pi/2) edge auto-scroll failed to scroll: %+v", ctrl.Info())
		}
		sendEditMouseUp(hc, Point{X: 195, Y: 145})
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("multiclick_invalidation_on_25d_change_with_scrollable_ancestor_and_fail_closed", func(t *testing.T) {
		t.Parallel()
		scaleVal := NewState[float32](1.0)
		st := NewTextFieldState("hello world\nsecond line\nthird line\nfourth line\nfifth line\nsixth line\n")
		ancCtrl := NewScrollController()
		edCtrl := NewScrollController()
		hc := newManualClockEditableHC(Func(func(cx *Cx) Element {
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ancCtrl,
				Child: Div(
					EditableText(EditableTextSpec{
						State:            st,
						LineLimits:       MultiLine(3, 5),
						ScrollController: edCtrl,
					}).ID("ed_anc").Style(
						NewStyle().Absolute().Left(20).Top(30).Width(160).Height(70).Padding(4).Build(),
					),
				).Style(NewStyle().Width(240).Height(300).Build()),
			}).Style(
				NewStyle().Width(240).Height(180).
					ScaleEffect(scaleVal.Get(cx)).EffectOrigin(0, 0).Build(),
			)
		}), 320, 240, 1)
		defer hc.Close()

		hc.Run(func(any) {
			ancCtrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 10, ScrollOptions{})
		})
		hc.Settle()

		pt := Point{X: 40, Y: 32}
		sendEditMouseDown(hc, pt, ModifierNone, 0)
		sendEditMouseUp(hc, pt)
		if !st.PeekSelection().Collapsed() {
			t.Fatalf("1st click must collapse selection, got %+v", st.PeekSelection())
		}

		// Change 2.5D transform between rapid clicks at identical window point -> must invalidate multi-click!
		hc.Advance(80 * time.Millisecond)
		scaleVal.Set(1.5)
		hc.Frame()
		sendEditMouseDown(hc, pt, ModifierNone, 0)
		sendEditMouseUp(hc, pt)
		if !st.PeekSelection().Collapsed() {
			t.Fatalf("2.5D transform change between clicks must invalidate double-click, got %+v", st.PeekSelection())
		}

		// Rapid second click under stable 2.5D transform (1.5) DOES trigger double-click word selection.
		hc.Advance(80 * time.Millisecond)
		sendEditMouseDown(hc, pt, ModifierNone, 0)
		sendEditMouseUp(hc, pt)
		if st.PeekSelection().Collapsed() {
			t.Fatalf("expected double-click word selection under stable 2.5D transform, got %+v", st.PeekSelection())
		}

		// Cover defensive fail-closed 2.5D branches (degenerate scale, hidden node, clipped-out node, tick fail).
		edID, _ := hc.win.pipeline.tree.lookupByID("ed_anc")
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		tStore := hc.win.pipeline.tree

		// 1) Hidden 2.5D node -> editableHitOffsetInSpace(isLocal=true) returns false.
		edNode.flags |= flagHidden
		if _, _, ok := hc.win.input.editableHitOffset(tStore, edNode, pt); ok {
			t.Fatal("hidden 2.5D node must fail editableHitOffset")
		}
		edNode.flags &^= flagHidden

		// 2) Clipped-out 2.5D node (scrolled completely outside clipping ancestor) -> editableVisiblePadBox vis.Empty().
		hc.Run(func(any) {
			ancCtrl.ScrollToY(tStore.baseCx(), 120, ScrollOptions{})
		})
		hc.Settle()
		if _, _, _, ok := editableVisiblePadBox(tStore, edNode); ok {
			t.Fatal("clipped-out 2.5D editable must fail editableVisiblePadBox")
		}
		if _, _, ok := hc.win.input.editableDragHitOffset(tStore, edNode, pt); ok {
			t.Fatal("clipped-out 2.5D editable must fail editableDragHitOffset")
		}
		if _, _, _, ok := hc.win.input.editableEdgeScrollContext(tStore, edNode, pt); ok {
			t.Fatal("clipped-out 2.5D editable must fail editableEdgeScrollContext")
		}

		// 3) Degenerate ScaleEffect(0) -> editablePointerPos returns ok=false across all callers + onEditableEdgeScrollTick disarms.
		hc.Run(func(any) {
			ancCtrl.ScrollToY(tStore.baseCx(), 10, ScrollOptions{})
		})
		hc.Settle()
		sendEditMouseDown(hc, Point{X: 40, Y: 40}, ModifierNone, 0)
		sendEditMouseMove(hc, Point{X: 40, Y: 200})
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("expected edge scroll armed before degenerate transform")
		}
		scaleVal.Set(0)
		hc.Frame()
		if _, _, ok := hc.win.input.editableHitOffset(tStore, edNode, pt); ok {
			t.Fatal("ScaleEffect(0) must fail editableHitOffset")
		}
		if _, _, ok := hc.win.input.editableDragHitOffset(tStore, edNode, pt); ok {
			t.Fatal("ScaleEffect(0) must fail editableDragHitOffset")
		}
		if _, _, _, ok := editableVisiblePadBox(tStore, edNode); ok {
			t.Fatal("ScaleEffect(0) must fail editableVisiblePadBox")
		}
		if _, _, _, ok := hc.win.input.editableEdgeScrollContext(tStore, edNode, pt); ok {
			t.Fatal("ScaleEffect(0) must fail editableEdgeScrollContext")
		}
		// Tick disarms cleanly when editableEdgeScrollContext fails.
		hc.win.onEditableEdgeScrollTick()
		if hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("onEditableEdgeScrollTick must disarm timer when editableEdgeScrollContext fails")
		}
		sendEditMouseUp(hc, pt)
		scaleVal.Set(1)
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})
}

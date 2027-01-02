package widgets_test

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func replaceAllText(t *testing.T, h *dev.Headless, path, next string) {
	t.Helper()
	cur, _, _, ok := h.FieldTextPath(path)
	if !ok {
		t.Fatalf("FieldTextPath(%q) unavailable before replaceAllText", path)
	}
	h.ReplaceText(0, len(cur), next)
}

func bareClickPoint(h *dev.Headless, pt core.Point) {
	h.SendPointer(core.PointerEvent{
		Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Position: pt,
	})
	h.SendPointer(core.PointerEvent{
		Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Primary: true, Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
		Position: pt,
	})
	h.SendPointer(core.PointerEvent{
		Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Primary: true, Button: core.PointerButtonPrimary,
		Position: pt,
	})
}

func TestNumberFieldBuilderNilSafetyAndLocaleFreeze(t *testing.T) {
	t.Parallel()

	t.Run("nil_receiver_chain", func(t *testing.T) {
		t.Parallel()
		var nilField *widgets.NumberFieldElement
		if nilField.State(nil).Label("l").Disabled(true).ReadOnly(true).Invalid(true).
			InputFilter(nil).OnChange(nil).OnSelectionChange(nil).OnEditEnd(nil).OnPaste(nil).
			OnSubmit(nil).Action(nil).ScrollController(nil).OnScroll(nil).ScrollChain(core.ScrollChainContain).
			Min(0).Max(10).Step(2).Precision(2).Locale(core.Locale{RegionalFormat: "de-DE"}).
			Style(core.NewStyle().Opacity(1).Build()).Paint(core.PaintBindings{}).Ref(nil).
			Private().ID("id").ScopeID("scope").Key("key").GlobalKey(core.NewGlobalKey()).Element() != nil {
			t.Fatal("nil NumberFieldElement chain must return nil")
		}
	})

	t.Run("freeze_locale_sanitization_and_delayed_bounds", func(t *testing.T) {
		t.Parallel()
		langs := []string{"de-DE"}
		wd := time.Monday
		loc := core.Locale{
			Languages:      langs,
			RegionalFormat: "de-DE",
			FirstWeekday:   &wd,
		}
		styles := []core.Style{core.NewStyle().Width(220).Build()}
		b := widgets.NumberField(1.5).ID("num").
			Locale(loc).
			Min(10).Max(5).Min(2). // delayed normalization -> [2, 5]
			Min(math.NaN()).Max(math.NaN()).
			Step(2.5).Step(0).Step(-1).Step(math.NaN()).Step(math.Inf(1)).
			Precision(2).
			Style(styles...)
		frozen := b.Element()

		// Mutate caller slices/pointers and builder after Element().
		// NumberField only observes numeric format fields of Locale (RegionalFormat,
		// separators, grouping), so this checks that mutating caller-owned Locale
		// fields and builder options after Element() leaves the frozen de-DE number
		// format, bounds, and width intact without side effects.
		langs[0] = "en-US"
		wd = time.Friday
		styles[0] = core.NewStyle().Width(400).Build()
		b.ID("mutated").Min(0).Max(100).Step(10).Precision(0).Locale(core.Locale{RegionalFormat: "en-US"})

		// Also check Min>Max normalization when Min stays > Max: [10, 5] -> [10, 10],
		// plus Precision(-5 -> auto) and Precision(1000 -> clamped 100) + huge-value rounding.
		collapsed := widgets.NumberField(10).ID("col").Min(10).Max(5).Precision(-5).Element()
		huge := widgets.NumberField(1e300).ID("huge").Precision(1000).
			OnChange(func(*core.Cx, float64) {}).Element()

		h := newTextInputHeadless(t, core.Column(frozen, collapsed, huge))
		root := mustInspectTextInputRoot(t, h, "num")
		if root.Bounds.Width != 220 {
			t.Fatalf("frozen width = %v, want 220", root.Bounds.Width)
		}
		if _, err := dev.InspectPath(h, "num/num"); err == nil {
			t.Fatal("unexpected doubled root path num/num")
		}
		if _, err := dev.InspectPath(h, "mutated"); err == nil {
			t.Fatal("builder mutation after Element affected frozen ID")
		}
		mustInspectTextInput(t, h, "num/input")
		mustInspectTextInput(t, h, "num/increment")
		mustInspectTextInput(t, h, "num/decrement")
		requireTextInputValue(t, h, "num/input", "1,50")

		sem, ok := h.Find("num/input")
		if !ok {
			t.Fatal("missing num/input semantics")
		}
		lo, hi, hasRange := sem.Range()
		if !hasRange || lo != 2 || hi != 5 {
			t.Fatalf("delayed bounds range = (%v, %v, %v), want (2, 5, true)", lo, hi, hasRange)
		}

		colSem, ok := h.Find("col/input")
		if !ok {
			t.Fatal("missing col/input semantics")
		}
		cLo, cHi, cHas := colSem.Range()
		if !cHas || cLo != 10 || cHi != 10 {
			t.Fatalf("collapsed bounds range = (%v, %v, %v), want (10, 10, true)", cLo, cHi, cHas)
		}

		// Trigger huge-value rounding (pow*v overflows float64 -> strconv fallback, no panic/OOM).
		if !h.PerformAction("huge/input", "set_value", "1e300") {
			t.Fatal("huge set_value failed")
		}
		h.Settle()
		requireTextInputHealthy(t, h)

		// Full builder option chain & callbacks (Label, Invalid, InputFilter, OnSelectionChange,
		// OnPaste, ScrollController, OnScroll, ScrollChain, Paint, Ref, Private, ScopeID, Key, GlobalKey).
		numRef := core.NewRef()
		ctrl := core.NewScrollController()
		selCalls := 0
		pasted := ""
		hFull := newTextInputHeadless(t, widgets.NumberField(42).
			ID("full").ScopeID("numscope").Key("nk").GlobalKey(core.NewGlobalKey()).
			Ref(numRef).Label("ExplicitNum").Invalid(true).Private().
			InputFilter(func(ch core.TextEditChange) (string, core.TextSelection, bool) {
				return ch.NewText, ch.NewSelection, true
			}).
			ScrollController(ctrl).OnScroll(func(*core.Cx, core.ScrollInfo) {}).ScrollChain(core.ScrollChainContain).
			Paint(core.PaintBindings{}).
			OnSelectionChange(func(*core.Cx, core.TextSelection) { selCalls++ }).
			OnPaste(func(_ *core.Cx, ev core.PasteEvent) bool {
				pasted = ev.Text
				return true
			}).Element())
		mustInspectTextInputRoot(t, hFull, "numscope/full")
		if fsem, ok := hFull.Find("numscope/full/input"); !ok || fsem.Label() != "ExplicitNum" || !fsem.Invalid() || !fsem.Private() {
			t.Fatalf("full number chain semantic = ok=%v label=%q invalid=%v private=%v",
				ok, fsem.Label(), fsem.Invalid(), fsem.Private())
		}
		if !numRef.NodeID().Valid() || !ctrl.Attached() {
			t.Fatalf("full chain ref=%v ctrl=%v", numRef.NodeID().Valid(), ctrl.Attached())
		}
		focusTextInput(t, hFull, "numscope/full/input")
		hFull.SelectText(0, 1)
		hFull.Settle()
		if err := hFull.SetClipboardText("99"); err != nil {
			t.Fatal(err)
		}
		sendTextInputKey(t, hFull, "mod-v")
		if selCalls == 0 || pasted != "99" {
			t.Fatalf("full chain callbacks: selCalls=%d pasted=%q", selCalls, pasted)
		}
		requireTextInputHealthy(t, hFull)
	})

	t.Run("control_sizes_and_stable_stepper_bounds", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(10.0)
		h := newTextInputHeadless(t, core.Column(
			core.WithControlSize(core.ControlSizeCompact, core.Row(
				widgets.Button("C").ID("btn-c").Element(),
				widgets.NumberField(1).ID("num-c").Element(),
			)),
			core.WithControlSize(core.ControlSizeRegular, core.Row(
				widgets.Button("R").ID("btn-r").Element(),
				core.Func(func(cx *core.Cx) core.Element {
					return widgets.NumberField(val.Get(cx)).ID("num-r").
						Style(core.NewStyle().Width(200).Build()).
						OnChange(func(_ *core.Cx, next float64) { val.Set(next) }).Element()
				}),
			)),
			core.WithControlSize(core.ControlSizeLarge, core.Row(
				widgets.Button("L").ID("btn-l").Element(),
				widgets.NumberField(1).ID("num-l").Element(),
			)),
		))

		for _, tc := range []struct {
			id    string
			wantH float32
		}{
			{"btn-c", 24},
			{"num-c", 24},
			{"btn-r", 30},
			{"num-r", 30},
			{"btn-l", 38},
			{"num-l", 38},
		} {
			if info := mustInspectTextInputRoot(t, h, tc.id); info.Bounds.Height != tc.wantH {
				t.Fatalf("%s height = %v, want %v", tc.id, info.Bounds.Height, tc.wantH)
			}
		}

		// Record exact bounds in steady state, during ack mount frame, and after ack unmount frame.
		steadyRoot := mustInspectTextInputRoot(t, h, "num-r").Bounds
		steadyInput := mustInspectTextInput(t, h, "num-r/input").Bounds
		steadyInc := mustInspectTextInput(t, h, "num-r/increment").Bounds

		if !h.PerformAction("num-r/input", "increment", "") {
			t.Fatal("increment failed")
		}
		h.Frame() // Frame 1: sync-ack mounted and acknowledged synchronously.
		ackRoot := mustInspectTextInputRoot(t, h, "num-r").Bounds
		ackInput := mustInspectTextInput(t, h, "num-r/input").Bounds
		ackInc := mustInspectTextInput(t, h, "num-r/increment").Bounds

		h.Frame() // Frame 2: sync-ack unmounted cleanly.
		postRoot := mustInspectTextInputRoot(t, h, "num-r").Bounds
		postInput := mustInspectTextInput(t, h, "num-r/input").Bounds
		postInc := mustInspectTextInput(t, h, "num-r/increment").Bounds

		if ackRoot != steadyRoot || postRoot != steadyRoot ||
			ackInput != steadyInput || postInput != steadyInput ||
			ackInc != steadyInc || postInc != steadyInc {
			t.Fatalf("sync-ack slot perturbed layout bounds:\nsteady=(%v,%v,%v)\nack=(%v,%v,%v)\npost=(%v,%v,%v)",
				steadyRoot, steadyInput, steadyInc, ackRoot, ackInput, ackInc, postRoot, postInput, postInc)
		}
		requireTextInputHealthy(t, h)
	})
}

func TestNumberFieldDraftLifecycleAndCommit(t *testing.T) {
	t.Parallel()

	t.Run("intermediate_drafts_commit_order_blur_and_precision_noop", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(1.234)
		var changes []float64
		var order []string
		var editEnds []core.EditEndEvent
		action := core.NewAction("number.submit", core.Mutate)
		app := core.NewApp()
		app.On(action.Handle(func(*core.Cx) error {
			order = append(order, "action")
			return nil
		}))
		h := dev.NewHeadlessApp(app,
			dev.WithSize(520, 420),
			dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					widgets.NumberField(val.Get(cx)).ID("num").Precision(1).
						OnChange(func(_ *core.Cx, next float64) {
							changes = append(changes, next)
							order = append(order, "change")
							val.Set(next)
						}).
						OnSubmit(func(*core.Cx) { order = append(order, "submit") }).
						Action(action).
						OnEditEnd(func(_ *core.Cx, ev core.EditEndEvent) {
							order = append(order, "editEnd")
							editEnds = append(editEnds, ev)
						}).Element(),
					widgets.Button("Other").ID("other").Element(),
				)
			})),
		)
		t.Cleanup(h.Close)

		// Unedited blur under Precision truncation must NOT emit OnChange.
		focusTextInput(t, h, "num/input")
		requireTextInputValue(t, h, "num/input", "1.2")
		other := mustInspectTextInput(t, h, "other")
		h.Focus(other.NodeID)
		h.Settle()
		if len(changes) != 0 || len(editEnds) != 1 || editEnds[0].Disabled {
			t.Fatalf("unedited blur emitted changes=%v editEnds=%+v", changes, editEnds)
		}

		// Intermediate drafts emit zero numeric OnChange while typing.
		focusTextInput(t, h, "num/input")
		for _, draft := range []string{"", "-", "+", ".", "1.", "1e", "1e+"} {
			replaceAllText(t, h, "num/input", draft)
			h.Settle()
		}
		if len(changes) != 0 {
			t.Fatalf("intermediate drafts emitted OnChange: %v", changes)
		}

		// Invalid text reverts on Enter without setting Invalid.
		replaceAllText(t, h, "num/input", "not-a-number")
		h.Settle()
		h.Press(core.KeyEnter)
		requireTextInputValue(t, h, "num/input", "1.2")
		if len(changes) != 0 {
			t.Fatalf("invalid commit emitted OnChange: %v", changes)
		}
		if sem, ok := h.Find("num/input"); !ok || sem.Invalid() {
			t.Fatalf("invalid text set Invalid semantic flag: ok=%v invalid=%v", ok, sem.Invalid())
		}

		// Equal non-canonical text normalizes display with zero OnChange.
		val.Set(1)
		h.Settle()
		replaceAllText(t, h, "num/input", "1.")
		h.Settle()
		h.Press(core.KeyEnter)
		requireTextInputValue(t, h, "num/input", "1.0")
		if len(changes) != 0 {
			t.Fatalf("equal non-canonical text emitted OnChange: %v", changes)
		}

		// Valid commit on Enter runs in strict order: OnChange -> OnSubmit -> Action.
		order = nil
		replaceAllText(t, h, "num/input", "4.56")
		h.Settle()
		h.Press(core.KeyEnter)
		requireTextInputValue(t, h, "num/input", "4.6")
		if !slices.Equal(changes, []float64{4.6}) || !slices.Equal(order, []string{"change", "submit", "action"}) {
			t.Fatalf("Enter commit mismatch: changes=%v order=%v", changes, order)
		}

		// Valid commit on Blur commits first then forwards EditEndEvent{Disabled:false}.
		replaceAllText(t, h, "num/input", "9.1")
		h.Settle()
		order = nil
		changes = nil
		editEnds = nil
		h.Focus(other.NodeID)
		h.Settle()
		if val.Peek() != 9.1 || !slices.Equal(changes, []float64{9.1}) {
			t.Fatalf("Blur commit value mismatch: val=%v changes=%v, want 9.1/[9.1]", val.Peek(), changes)
		}
		if len(editEnds) != 1 || editEnds[0].Disabled {
			t.Fatalf("Blur EditEndEvent = %+v, want single non-disabled event", editEnds)
		}
		if !slices.Equal(order, []string{"change", "editEnd"}) {
			t.Fatalf("Blur callback order = %v, want [change editEnd]", order)
		}
		requireTextInputValue(t, h, "num/input", "9.1")
		// Deleting back to identical baseText in same locale exits draft silently with zero OnChange.
		changes = nil
		focusTextInput(t, h, "num/input")
		requireTextInputValue(t, h, "num/input", "9.1")
		h.ReplaceText(3, 3, "9")
		h.ReplaceText(3, 4, "") // back to exact baseText "9.1" with syncSeq == anchorSyncSeq
		h.Settle()
		h.Press(core.KeyEnter)
		if len(changes) != 0 || val.Peek() != 9.1 {
			t.Fatalf("same-locale deleted-back Enter emitted changes=%v val=%v", changes, val.Peek())
		}
		requireTextInputValue(t, h, "num/input", "9.1")
		requireTextInputHealthy(t, h)
	})

	t.Run("precision_zero_external_override_and_blur", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(10.1)
		var changes []float64
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				widgets.NumberField(val.Get(cx)).ID("num").Precision(0).
					OnChange(func(_ *core.Cx, next float64) {
						changes = append(changes, next)
						val.Set(next)
					}).Element(),
				widgets.Button("Other").ID("other").Element(),
			)
		}))

		focusTextInput(t, h, "num/input")
		requireTextInputValue(t, h, "num/input", "10")
		replaceAllText(t, h, "num/input", "abc")
		h.Settle()
		requireTextInputValue(t, h, "num/input", "abc")

		// External value changes from 10.1 to 10.2 (identical "10" display!) -> must overwrite draft on that frame.
		val.Set(10.2)
		h.Frame()
		requireTextInputValue(t, h, "num/input", "10")

		// Same-frame external value change + blur must never overwrite external value 20.4.
		replaceAllText(t, h, "num/input", "abc")
		h.Settle()
		val.Set(20.4)
		other := mustInspectTextInput(t, h, "other")
		h.Focus(other.NodeID)
		h.Settle()
		if val.Peek() != 20.4 || len(changes) != 0 {
			t.Fatalf("external override + blur corrupted value: val=%v changes=%v", val.Peek(), changes)
		}
		requireTextInputValue(t, h, "num/input", "20")
		requireTextInputHealthy(t, h)
	})

	t.Run("single_frame_sync_and_on_edit_end_reentry", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(10.0)
		var order []string
		reenterEditEnd := false
		var h *dev.Headless
		h = newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				widgets.NumberField(val.Get(cx)).ID("num").
					OnChange(func(_ *core.Cx, next float64) {
						order = append(order, "change")
						val.Set(next)
					}).
					OnEditEnd(func(_ *core.Cx, _ core.EditEndEvent) {
						order = append(order, "editEnd")
						if reenterEditEnd {
							reenterEditEnd = false
							h.PerformAction("num/input", "increment", "")
						}
					}).Element(),
				widgets.Button("Other").ID("other").Element(),
			)
		}))

		focusTextInput(t, h, "num/input")
		h.SendKey(core.KeyEvent{Key: core.KeyUp})
		h.Frame() // Single Frame(): FieldTextPath synchronized and commit lifecycle completed.
		requireTextInputValue(t, h, "num/input", "11")
		rendersAfterAck := h.Counters().Renders
		h.Settle() // Exactly 1 follow-up frame cleans up the internal slot with zero extra loop.
		if h.Counters().Renders != rendersAfterAck+1 {
			t.Fatalf("post-sync cleanup renders = %d, want exactly %d (+1 frame)",
				h.Counters().Renders, rendersAfterAck+1)
		}

		// Blur commits draft "20", then OnEditEnd re-enters increment -> converges to 21.
		replaceAllText(t, h, "num/input", "20")
		h.Settle()
		order = nil
		reenterEditEnd = true
		other := mustInspectTextInput(t, h, "other")
		h.Focus(other.NodeID)
		h.Settle()
		if val.Peek() != 21 {
			t.Fatalf("OnEditEnd re-entrant increment val = %v, want 21 (order=%v)", val.Peek(), order)
		}
		requireTextInputValue(t, h, "num/input", "21")
		if !slices.Equal(order, []string{"change", "editEnd", "change"}) {
			t.Fatalf("OnEditEnd re-entry order = %v, want [change editEnd change]", order)
		}
		requireTextInputHealthy(t, h)
	})

	t.Run("discrete_input_and_bare_pointer_stepper_followed_by_send_text", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(1.0)
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.NumberField(val.Get(cx)).ID("num").
				OnChange(func(_ *core.Cx, next float64) { val.Set(next) }).Element()
		}))

		// "1." -> SendKey(Enter) -> SendText("5") => "15"
		focusTextInput(t, h, "num/input")
		replaceAllText(t, h, "num/input", "1.")
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter})
		h.SendText("5")
		h.Settle()
		requireTextInputValue(t, h, "num/input", "15")

		// Unfocused bare SendPointer(Move/Down/Up) on <root>/increment (10 -> 11) + immediate SendText("5") => "115"
		val.Set(10)
		h.Blur()
		h.Settle()
		inc := mustInspectTextInput(t, h, "num/increment")
		bareClickPoint(h, inc.Bounds.Center())
		h.SendText("5")
		h.Settle()
		requireTextInputValue(t, h, "num/input", "115")
		requireTextInputHealthy(t, h)
	})

	t.Run("same_frame_ime_edits_and_cross_frame_draft_retention", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(1.0)
		accept := true
		loc := core.NewState(&core.Locale{RegionalFormat: "en-US"})
		maxBound := core.NewState(math.Inf(1))
		fieldDisabled := core.NewState(false)
		var changes []float64
		var editEnds []core.EditEndEvent
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				widgets.Field("Num",
					widgets.NumberField(val.Get(cx)).ID("num").
						Max(maxBound.Get(cx)).
						Locale(*loc.Get(cx)).
						OnEditEnd(func(_ *core.Cx, ev core.EditEndEvent) {
							editEnds = append(editEnds, ev)
						}).
						OnChange(func(_ *core.Cx, next float64) {
							changes = append(changes, next)
							if accept {
								val.Set(next)
							}
						}).Element(),
				).Disabled(fieldDisabled.Get(cx)).Element(),
				widgets.Button("Other").ID("other").Element(),
			)
		}))

		focusTextInput(t, h, "num/input")

		// 1. Value-changing commit accepted + same-frame ReplaceText("5") -> "1.55" preserved;
		//    deleting back to "1" and hitting Enter MUST still emit OnChange(1.0).
		replaceAllText(t, h, "num/input", "1.5")
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter}) // pending(1.5), val=1.5 (not yet published to frame)
		h.ReplaceText(3, 3, "5")                     // promotes pending->drafting with baseValueBits=1.5
		h.Settle()
		requireTextInputValue(t, h, "num/input", "1.55")
		changes = nil
		h.ReplaceText(0, 4, "1")
		h.Settle()
		h.Press(core.KeyEnter)
		if !slices.Equal(changes, []float64{1}) || val.Peek() != 1 {
			t.Fatalf("deleting promoted draft back to 1 failed: changes=%v val=%v", changes, val.Peek())
		}

		// 2. Parent rejects commit + same-frame ReplaceText -> trips numberDraftInvalidated -> reverts cleanly.
		accept = false
		replaceAllText(t, h, "num/input", "1.5")
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter})
		h.ReplaceText(3, 3, "5")
		h.Settle()
		requireTextInputValue(t, h, "num/input", "1")
		accept = true

		// 3. Repeated same-frame ReplaceText after pending->drafting promotion ("1.556" preserved).
		replaceAllText(t, h, "num/input", "1.5")
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter})
		h.ReplaceText(3, 3, "5")
		h.ReplaceText(4, 4, "6")
		h.Settle()
		requireTextInputValue(t, h, "num/input", "1.556")

		// 4. Same-frame ReplaceText("abc") then Blur does not stick invalid text.
		val.Set(1)
		h.Settle()
		replaceAllText(t, h, "num/input", "1.5")
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter})
		h.ReplaceText(0, 3, "abc")
		other := mustInspectTextInput(t, h, "other")
		h.Focus(other.NodeID)
		h.Settle()
		requireTextInputValue(t, h, "num/input", "1.5")

		// 5. Same-frame ReplaceText("1.55") then Enter submits 1.55; same-frame ReplaceText("1") then Enter submits 1.
		val.Set(1)
		h.Settle()
		focusTextInput(t, h, "num/input")
		replaceAllText(t, h, "num/input", "1.5")
		h.Settle()
		changes = nil
		h.SendKey(core.KeyEvent{Key: core.KeyEnter})
		h.ReplaceText(3, 3, "5")
		h.SendKey(core.KeyEvent{Key: core.KeyEnter})
		h.Settle()
		if !slices.Equal(changes, []float64{1.5, 1.55}) || val.Peek() != 1.55 {
			t.Fatalf("same-frame promote + Enter lost commit: changes=%v val=%v", changes, val.Peek())
		}
		val.Set(1)
		h.Settle()
		replaceAllText(t, h, "num/input", "1.5")
		h.Settle()
		changes = nil
		h.SendKey(core.KeyEvent{Key: core.KeyEnter})
		h.ReplaceText(0, 3, "1")
		h.SendKey(core.KeyEvent{Key: core.KeyEnter})
		h.Settle()
		if !slices.Equal(changes, []float64{1.5, 1}) || val.Peek() != 1 {
			t.Fatalf("same-frame promote back to 1 lost OnChange(1): changes=%v val=%v", changes, val.Peek())
		}

		// 6. Equal non-canonical "1." -> Enter -> same-frame ReplaceText("5") => "1.5" preserved.
		replaceAllText(t, h, "num/input", "1.")
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter})
		h.ReplaceText(2, 2, "5")
		h.Settle()
		requireTextInputValue(t, h, "num/input", "1.5")

		// 7. Clamped Max(10) Up / idempotent set_value + same-frame ReplaceText => "105" preserved.
		val.Set(10)
		maxBound.Set(10)
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyUp})
		h.ReplaceText(2, 2, "5")
		h.Settle()
		requireTextInputValue(t, h, "num/input", "105")
		h.ReplaceText(0, 3, "10")
		h.Settle()
		if !h.PerformAction("num/input", "set_value", "10") {
			t.Fatal("idempotent set_value returned false")
		}
		h.ReplaceText(2, 2, "5")
		h.Settle()
		requireTextInputValue(t, h, "num/input", "105")
		maxBound.Set(math.Inf(1))
		val.Set(1.5)
		h.Settle()

		// 8. Invalid commit "abc" -> Enter (reverting) after locale switch + same-frame ReplaceText("2,5") => preserved.
		replaceAllText(t, h, "num/input", "abc")
		h.Settle()
		loc.Set(&core.Locale{RegionalFormat: "de-DE"})
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter}) // enters reverting while preserving en-US "1.5" anchor
		h.ReplaceText(0, 3, "2,5")                   // hits reverting -> drafting branch
		h.Settle()
		requireTextInputValue(t, h, "num/input", "2,5")
		loc.Set(&core.Locale{RegionalFormat: "en-US"})
		val.Set(1)
		h.Settle()

		// 9. Cross-frame surviving promoted draft & 5-step triple-value chain (1 -> 2 -> "25" -> Frame -> "256" -> Enter(256);
		//    and 25 -> "250" -> "2500").
		replaceAllText(t, h, "num/input", "2")
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter}) // pending(2), val=2
		h.ReplaceText(1, 1, "5")                     // promoted drafting: baseValueBits=2, anchorValBits=1, text="25"
		h.Frame()                                    // Frame 1: p.numValue==2 == baseValueBits -> draft "25" survives!
		requireTextInputValue(t, h, "num/input", "25")
		// Frame 2: continue editing surviving promoted draft ("256"), then Enter -> 256.
		h.ReplaceText(2, 2, "6")
		h.Frame()
		requireTextInputValue(t, h, "num/input", "256")
		h.Press(core.KeyEnter)
		if val.Peek() != 256 {
			t.Fatalf("cross-frame promoted draft commit = %v, want 256", val.Peek())
		}

		// Cross-frame surviving promoted draft with invalid text must revert on blur (no sticking).
		val.Set(1)
		h.Settle()
		replaceAllText(t, h, "num/input", "2")
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter})
		h.ReplaceText(1, 1, "5")
		h.Frame()
		requireTextInputValue(t, h, "num/input", "25")
		h.ReplaceText(0, 2, "bad")
		h.Frame()
		requireTextInputValue(t, h, "num/input", "bad")
		h.Focus(other.NodeID)
		h.Settle()
		if val.Peek() != 2 {
			t.Fatalf("invalid cross-frame promoted draft changed val to %v, want 2", val.Peek())
		}
		requireTextInputValue(t, h, "num/input", "2")

		// Cross-frame surviving promoted draft interrupted by enclosing Field.Disabled(true)
		// must receive EditEndEvent{Disabled:true}, discard draft without committing 25, and revert to "2".
		val.Set(1)
		h.Settle()
		focusTextInput(t, h, "num/input")
		replaceAllText(t, h, "num/input", "2")
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter})
		h.ReplaceText(1, 1, "5")
		h.Frame()
		requireTextInputValue(t, h, "num/input", "25")
		changes = nil
		editEnds = nil
		fieldDisabled.Set(true)
		h.Settle()
		if len(changes) != 0 || val.Peek() != 2 {
			t.Fatalf("Field.Disabled on cross-frame promoted draft committed: changes=%v val=%v", changes, val.Peek())
		}
		if len(editEnds) != 1 || !editEnds[0].Disabled {
			t.Fatalf("Field.Disabled on cross-frame promoted draft EditEndEvent = %+v, want Disabled=true", editEnds)
		}
		requireTextInputValue(t, h, "num/input", "2")
		fieldDisabled.Set(false)
		h.Settle()
		focusTextInput(t, h, "num/input")

		// 5-step cross-frame secondary pending -> drafting -> ReplaceText chain.
		val.Set(1)
		h.Settle()
		replaceAllText(t, h, "num/input", "2")
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter}) // pending(2)
		h.ReplaceText(1, 1, "5")                     // drafting("25")
		h.Frame()                                    // survives with p=2
		h.SendKey(core.KeyEvent{Key: core.KeyEnter}) // pending(25)
		h.ReplaceText(2, 2, "0")                     // promoted drafting("250")
		h.ReplaceText(3, 3, "0")                     // stays drafting("2500")
		h.Frame()                                    // survives with p=25
		requireTextInputValue(t, h, "num/input", "2500")
		h.Press(core.KeyEnter)
		if val.Peek() != 2500 {
			t.Fatalf("5-step cross-frame promoted chain commit = %v, want 2500", val.Peek())
		}

		// 10. Deleting back to baseText with syncSeq != anchorSyncSeq must revert (not silently drop anchor).
		val.Set(1)
		h.Settle()
		replaceAllText(t, h, "num/input", "1.")
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter}) // syncSeq=1, anchorSyncSeq=0
		h.ReplaceText(0, 2, "1")                     // promoted drafting: matchesUneditedBase("1") && syncSeq != anchorSyncSeq
		h.SendKey(core.KeyEvent{Key: core.KeyEnter}) // must call revertNumberDraft preserving anchor
		h.ReplaceText(1, 1, "5")                     // reverting -> drafting with "15"
		h.Settle()
		requireTextInputValue(t, h, "num/input", "15")
		requireTextInputHealthy(t, h)
	})

	t.Run("invalid_commit_follow_up_preserves_locale_and_numeric_base", func(t *testing.T) {
		t.Parallel()
		// Part A: en-US "1.500" edited and deleted back to "1.500", switched to de-DE, then Enter.
		// PerformAction queued inside OnSubmit runs after prepareDiscreteInput flushes the revert
		// frame to "1,500", and stepping increments from 1.5 to 2.5 rather than misparsing as 1500.
		valA := core.NewState(1.5)
		locA := core.NewState(&core.Locale{RegionalFormat: "en-US"})
		reenterIncA := false
		var hA *dev.Headless
		hA = newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.NumberField(valA.Get(cx)).ID("num").Precision(3).Locale(*locA.Get(cx)).
				OnChange(func(_ *core.Cx, next float64) { valA.Set(next) }).
				OnSubmit(func(*core.Cx) {
					if reenterIncA {
						reenterIncA = false
						hA.PerformAction("num/input", "increment", "")
					}
				}).Element()
		}))
		focusTextInput(t, hA, "num/input")
		requireTextInputValue(t, hA, "num/input", "1.500")
		hA.ReplaceText(5, 5, "9")
		hA.ReplaceText(5, 6, "") // deleted back to unedited base "1.500"
		hA.Settle()
		locA.Set(&core.Locale{RegionalFormat: "de-DE"})
		hA.Settle()
		reenterIncA = true
		hA.Press(core.KeyEnter)
		if valA.Peek() != 2.5 {
			t.Fatalf("follow-up increment after locale-switch Enter = %v, want 2.5", valA.Peek())
		}
		requireTextInputHealthy(t, hA)

		// Part B: commit 10 -> same-frame IME rewrite to "abc" -> Enter reverts invalid draft;
		// queued follow-up action in OnSubmit runs after prepareDiscreteInput flushes the revert
		// frame and must compare against 10 (emitting OnChange(1) or OnChange(11)).
		for _, mode := range []string{"set_value_1", "increment_11"} {
			valB := core.NewState(1.0)
			var changesB []float64
			fireOnSubmit := false
			var hB *dev.Headless
			hB = newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
				return widgets.NumberField(valB.Get(cx)).ID("num").
					OnChange(func(_ *core.Cx, next float64) {
						changesB = append(changesB, next)
						valB.Set(next)
					}).
					OnSubmit(func(*core.Cx) {
						if !fireOnSubmit {
							return
						}
						fireOnSubmit = false
						if mode == "set_value_1" {
							hB.PerformAction("num/input", "set_value", "1")
						} else {
							hB.PerformAction("num/input", "increment", "")
						}
					}).Element()
			}))
			focusTextInput(t, hB, "num/input")
			replaceAllText(t, hB, "num/input", "10")
			hB.Settle()
			changesB = nil
			hB.SendKey(core.KeyEvent{Key: core.KeyEnter}) // commits 10, emits OnChange(10)
			hB.ReplaceText(0, 2, "abc")                   // same-frame IME rewrite over committed 10
			fireOnSubmit = true
			hB.SendKey(core.KeyEvent{Key: core.KeyEnter}) // flushes promoted draft, reverts "abc", queues follow-up in OnSubmit
			hB.Settle()
			want := []float64{10, 1}
			if mode == "increment_11" {
				want = []float64{10, 11}
			}
			if !slices.Equal(changesB, want) {
				t.Fatalf("%s follow-up changes = %v, want %v", mode, changesB, want)
			}
			requireTextInputHealthy(t, hB)
		}
	})

	t.Run("step_plus_blur_external_state_swap_and_disabled_edit_end", func(t *testing.T) {
		t.Parallel()
		// 1. Step + cx.Blur() inside OnChange: blur settles focus after the step frame without rolling back 6.
		val := core.NewState(5.0)
		blurInChange := true
		hStep := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				widgets.NumberField(val.Get(cx)).ID("num").
					OnChange(func(ecx *core.Cx, next float64) {
						val.Set(next)
						if blurInChange {
							blurInChange = false
							ecx.Blur()
						}
					}).Element(),
				widgets.Button("Other").ID("other").Element(),
			)
		}))
		focusTextInput(t, hStep, "num/input")
		hStep.SendKey(core.KeyEvent{Key: core.KeyUp})
		hStep.Settle()
		if val.Peek() != 6 || hStep.FocusedNode() != 0 {
			t.Fatalf("same-frame Step+cx.Blur failed: val=%v focus=%d, want 6/0", val.Peek(), hStep.FocusedNode())
		}
		requireTextInputValue(t, hStep, "num/input", "6")
		requireTextInputHealthy(t, hStep)

		// 2. External .State steady invalid text reverts on Blur; state swap invalidates draft.
		ext1 := core.NewTextFieldState("")
		ext2 := core.NewTextFieldState("")
		useSecond := core.NewState(false)
		hExt := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			st := ext1
			if useSecond.Get(cx) {
				st = ext2
			}
			return core.Column(
				widgets.NumberField(7).ID("num").State(st).Element(),
				widgets.Button("Other").ID("other").Element(),
			)
		}))
		focusTextInput(t, hExt, "num/input")
		ext1.SetText("garbage")
		hExt.Settle()
		otherExt := mustInspectTextInput(t, hExt, "other")
		hExt.Focus(otherExt.NodeID)
		hExt.Settle()
		if ext1.PeekText() != "7" {
			t.Fatalf("steady external invalid text did not revert: %q", ext1.PeekText())
		}
		focusTextInput(t, hExt, "num/input")
		replaceAllText(t, hExt, "num/input", "99")
		hExt.Settle()
		useSecond.Set(true)
		hExt.Settle()
		requireTextInputValue(t, hExt, "num/input", "7")
		requireTextInputHealthy(t, hExt)

		// 3. Draft locked by ReadOnly / Field.ReadOnly / Field.Disabled / bare ancestor Div.Disabled,
		//    including same-frame disable combined with external authority value change.
		for _, mode := range []string{"own_readonly", "field_readonly", "field_disabled", "ancestor_div_disabled"} {
			for _, withExternalChange := range []bool{false, true} {
				if withExternalChange && mode != "field_disabled" && mode != "ancestor_div_disabled" {
					continue
				}
				valD := core.NewState(10.0)
				flag := core.NewState(false)
				var changesD []float64
				var editEndsD []core.EditEndEvent
				hD := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
					on := flag.Get(cx)
					nf := widgets.NumberField(valD.Get(cx)).ID("num").
						ReadOnly(mode == "own_readonly" && on).
						OnChange(func(_ *core.Cx, next float64) {
							changesD = append(changesD, next)
							valD.Set(next)
						}).
						OnEditEnd(func(_ *core.Cx, ev core.EditEndEvent) {
							editEndsD = append(editEndsD, ev)
						}).Element()
					switch mode {
					case "field_readonly":
						return widgets.Field("Qty", nf).ReadOnly(on).Element()
					case "field_disabled":
						return widgets.Field("Qty", nf).Disabled(on).Element()
					case "ancestor_div_disabled":
						return core.Div(nf).Disabled(on)
					default:
						return nf
					}
				}))
				focusTextInput(t, hD, "num/input")
				replaceAllText(t, hD, "num/input", "999")
				hD.Settle()
				requireTextInputValue(t, hD, "num/input", "999")
				wantVal := 10.0
				wantText := "10"
				if withExternalChange {
					wantVal = 25.0
					wantText = "25"
					valD.Set(wantVal)
				}
				flag.Set(true)
				hD.Settle()
				if len(changesD) != 0 || valD.Peek() != wantVal {
					t.Fatalf("%s (extChange=%v) committed draft on disable/readonly: changes=%v val=%v want=%v",
						mode, withExternalChange, changesD, valD.Peek(), wantVal)
				}
				requireTextInputValue(t, hD, "num/input", wantText)
				if mode == "field_disabled" || mode == "ancestor_div_disabled" {
					if len(editEndsD) != 1 || !editEndsD[0].Disabled {
						t.Fatalf("%s (extChange=%v) EditEndEvent = %+v, want Disabled=true",
							mode, withExternalChange, editEndsD)
					}
				}
				requireTextInputHealthy(t, hD)
			}
		}
	})
}

func TestNumberFieldLocaleParsingAndGrouping(t *testing.T) {
	t.Parallel()

	finite32, ok := core.NewNumberGrouping(false, 3, 2)
	if !ok {
		t.Fatal("NewNumberGrouping(false, 3, 2) failed")
	}
	repeat4, ok := core.NewNumberGrouping(true, 4)
	if !ok {
		t.Fatal("NewNumberGrouping(true, 4) failed")
	}

	locEN := core.Locale{RegionalFormat: "en-US"}
	locDE := core.Locale{RegionalFormat: "de-DE"}
	locFR := core.Locale{RegionalFormat: "fr-FR"}
	locCH := core.Locale{RegionalFormat: "de-CH"}
	locCHNoGrp := core.Locale{RegionalFormat: "de-CH", NumberGrouping: core.DisabledNumberGrouping()}
	locHI := core.Locale{RegionalFormat: "hi-IN"}
	locAR := core.Locale{RegionalFormat: "ar-EG"}
	locJA := core.Locale{RegionalFormat: "ja-JP"}
	locCustomNonASCII := core.Locale{
		RegionalFormat:    "en-US",
		DecimalSeparator:  "\uff0c",
		GroupingSeparator: "\uff0e",
	}
	locFinite32 := core.Locale{RegionalFormat: "en-US", NumberGrouping: finite32}
	locRepeat4 := core.Locale{RegionalFormat: "en-US", NumberGrouping: repeat4}
	locNoGrp := core.Locale{RegionalFormat: "en-US", NumberGrouping: core.DisabledNumberGrouping()}

	cases := []struct {
		name   string
		locale core.Locale
		input  string
		ok     bool
		want   float64
	}{
		{"en_grouped", locEN, "1,234.5", true, 1234.5},
		{"en_trimmed_whitespace", locEN, "  1,234.5  ", true, 1234.5},
		{"en_bad_group_comma", locEN, "1,5", false, 0},
		{"en_bad_internal_space", locEN, "1 5", false, 0},
		{"en_bad_internal_nbsp", locEN, "1\u00a05", false, 0},
		{"en_bad_internal_nnbsp", locEN, "1\u202f5", false, 0},
		{"en_reject_apostrophe", locEN, "1'234", false, 0},
		{"en_reject_right_single_quote", locEN, "1\u2019234", false, 0},
		{"en_machine_exponent", locEN, "1.5e2", true, 150},
		{"en_reject_hex", locEN, "0x10", false, 0},
		{"en_reject_underscore", locEN, "1_000", false, 0},
		{"en_reject_nan", locEN, "NaN", false, 0},
		{"en_reject_inf", locEN, "Inf", false, 0},
		{"en_reject_overflow", locEN, "1e999", false, 0},
		{"en_reject_locale_overflow", locEN, strings.Repeat("9", 400), false, 0},
		{"en_reject_double_decimal", locEN, "1.2.3", false, 0},
		{"en_reject_group_before_decimal", locEN, "1,.5", false, 0},
		{"en_reject_trailing_group_sep", locEN, "1,", false, 0},
		{"de_decimal", locDE, "1,5", true, 1.5},
		{"de_grouped", locDE, "1.234,5", true, 1234.5},
		{"de_machine_fallback", locDE, "1.5", true, 1.5},
		{"de_locale_priority_thousand", locDE, "1.500", true, 1500},
		{"fr_space", locFR, "1 234,5", true, 1234.5},
		{"fr_nbsp", locFR, "1\u00a0234,5", true, 1234.5},
		{"fr_nnbsp", locFR, "1\u202f234,5", true, 1234.5},
		{"fr_thin_space", locFR, "1\u2009234,5", true, 1234.5},
		{"ch_ascii_apostrophe", locCH, "1'234.5", true, 1234.5},
		{"ch_curly_apostrophe", locCH, "1\u2019234.5", true, 1234.5},
		{"ch_disabled_grouping_rejects_apostrophe", locCHNoGrp, "1'234.5", false, 0},
		{"ch_disabled_grouping_rejects_curly", locCHNoGrp, "1\u2019234.5", false, 0},
		{"hi_indian_3_2", locHI, "12,34,567.8", true, 1234567.8},
		{"hi_cldr_3_fallback", locHI, "1,234,567.8", true, 1234567.8},
		{"hi_reject_invalid_middle_group", locHI, "12,3456,789", false, 0},
		{"ar_nd_r16_and_arabic_seps", locAR, "\u0661\u066c\u0662\u0663\u0664\u066b\u0665", true, 1234.5},
		{"non_bmp_nd_r32", locEN, "\U0001d7cf\U0001d7d0.\U0001d7d3", true, 12.5},
		{"non_bmp_non_digit_reject", locEN, "1\U0001f6002", false, 0},
		{"ja_fullwidth", locJA, "\uff11\uff0c\uff12\uff13\uff14\uff0e\uff15", true, 1234.5},
		{"ja_fullwidth_plus", locJA, "\uff0b\uff12\uff0e\uff15", true, 2.5},
		{"bidi_and_minus_sign", locEN, "\u200e\u22121,234.5\u200f\u061c", true, -1234.5},
		{"custom_non_ascii_seps", locCustomNonASCII, "1\uff0e234\uff0c5", true, 1234.5},
		{"custom_non_ascii_refold_machine", locCustomNonASCII, "\uff11\uff0e\uff15", true, 1.5},
		{"finite_grouping_accept", locFinite32, "12345,67,890", true, 1234567890},
		{"finite_grouping_short_two_groups", locFinite32, "12,345", true, 12345},
		{"finite_grouping_reject_extra_sep", locFinite32, "12,345,67,890", false, 0},
		{"repeat4_accept", locRepeat4, "12,3456", true, 123456},
		{"repeat4_reject_3", locRepeat4, "1,234", false, 0},
		{"disabled_grouping_rejects_comma", locNoGrp, "1,234", false, 0},
		{"disabled_grouping_rejects_space", locNoGrp, "1 234", false, 0},
		// Stack buffer slow-path boundaries: clean [64]byte (64 vs 65 vs 66) & groupLens [16]int (16 vs 17 vs 18).
		{"clean_buf_exact_64", locEN, "1." + strings.Repeat("0", 62), true, 1},
		{"clean_buf_heap_65", locEN, "1." + strings.Repeat("0", 63), true, 1},
		{"clean_buf_heap_66", locEN, "1." + strings.Repeat("0", 64), true, 1},
		{"group_buf_exact_16", locEN, strings.Repeat("000,", 15) + "001", true, 1},
		{"group_buf_overflow_17", locEN, strings.Repeat("000,", 16) + "001", true, 1},
		{"group_buf_overflow_18", locEN, strings.Repeat("000,", 17) + "001", true, 1},
	}

	val := core.NewState(-999.0)
	curLoc := core.NewState(&locEN)
	changed := false
	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		return widgets.NumberField(val.Get(cx)).ID("num").Locale(*curLoc.Get(cx)).
			OnChange(func(_ *core.Cx, next float64) {
				changed = true
				val.Set(next)
			}).Element()
	}))
	focusTextInput(t, h, "num/input")

	for _, tc := range cases {
		val.Set(-999)
		locCopy := tc.locale
		curLoc.Set(&locCopy)
		h.Settle()
		changed = false
		replaceAllText(t, h, "num/input", tc.input)
		h.Settle()
		h.Press(core.KeyEnter)
		if tc.ok {
			if !changed || math.Abs(val.Peek()-tc.want) > 1e-9 {
				t.Errorf("%s: input %q -> changed=%v val=%v, want %v", tc.name, tc.input, changed, val.Peek(), tc.want)
			}
		} else if changed || val.Peek() != -999 {
			t.Errorf("%s: invalid input %q unexpectedly committed: changed=%v val=%v", tc.name, tc.input, changed, val.Peek())
		}
	}
	requireTextInputHealthy(t, h)
}

func TestNumberFieldLocaleSwitchDuringDraft(t *testing.T) {
	t.Parallel()
	val := core.NewState(1.5)
	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		return core.Column(
			widgets.NumberField(val.Get(cx)).ID("num").Precision(3).
				OnChange(func(_ *core.Cx, next float64) { val.Set(next) }).Element(),
			widgets.Button("Other").ID("other").Element(),
		)
	}))
	h.SetSystemLocale(core.Locale{RegionalFormat: "en-US"})
	h.Settle()

	// 1. Unedited focused field reformats immediately when locale switches.
	focusTextInput(t, h, "num/input")
	requireTextInputValue(t, h, "num/input", "1.500")
	h.SetSystemLocale(core.Locale{RegionalFormat: "de-DE"})
	h.Settle()
	requireTextInputValue(t, h, "num/input", "1,500")

	// 2. Typing in draft across locale switch parses with active locale.
	h.SetSystemLocale(core.Locale{RegionalFormat: "en-US"})
	h.Settle()
	replaceAllText(t, h, "num/input", "3,5")
	h.Settle()
	h.SetSystemLocale(core.Locale{RegionalFormat: "de-DE"})
	h.Settle()
	h.Press(core.KeyEnter)
	if val.Peek() != 3.5 {
		t.Fatalf("locale switch draft commit = %v, want 3.5", val.Peek())
	}

	// 3. Cross-locale pending -> drafting: en-US 1.5 switched to de-DE, "2,5" -> Enter -> ReplaceText("5") => "2,55".
	val.Set(1.5)
	h.SetSystemLocale(core.Locale{RegionalFormat: "en-US"})
	h.Settle()
	replaceAllText(t, h, "num/input", "2,5")
	h.Settle()
	h.SetSystemLocale(core.Locale{RegionalFormat: "de-DE"})
	h.Settle()
	h.SendKey(core.KeyEvent{Key: core.KeyEnter})
	h.ReplaceText(3, 3, "5")
	h.Settle()
	requireTextInputValue(t, h, "num/input", "2,55")

	// 4. External value change during draft overwrites immediately in the new locale.
	val.Set(4.25)
	h.Settle()
	requireTextInputValue(t, h, "num/input", "4,250")

	// 5. Deleting back to en-US baseText "1.500" then switching to de-DE must NOT multiply by 1000
	//    under semantics Value, Enter, Blur, or Up step.
	val.Set(1.5)
	h.SetSystemLocale(core.Locale{RegionalFormat: "en-US"})
	h.Settle()
	h.ReplaceText(5, 5, "9")
	h.ReplaceText(5, 6, "")
	h.Settle()
	h.SetSystemLocale(core.Locale{RegionalFormat: "de-DE"})
	h.Settle()
	if sem, ok := h.Find("num/input"); !ok || sem.Value() != "1.500" {
		t.Fatalf("deleted-back semantic Value after locale switch = %q (ok=%v), want 1.500", sem.Value(), ok)
	}
	h.Press(core.KeyEnter)
	if val.Peek() != 1.5 {
		t.Fatalf("deleted-back Enter after locale switch = %v, want 1.5", val.Peek())
	}
	requireTextInputValue(t, h, "num/input", "1,500")

	// Repeat for Blur and Up step.
	h.SetSystemLocale(core.Locale{RegionalFormat: "en-US"})
	h.Settle()
	h.ReplaceText(5, 5, "8")
	h.ReplaceText(5, 6, "")
	h.Settle()
	h.SetSystemLocale(core.Locale{RegionalFormat: "de-DE"})
	h.Settle()
	other := mustInspectTextInput(t, h, "other")
	h.Focus(other.NodeID)
	h.Settle()
	if val.Peek() != 1.5 {
		t.Fatalf("deleted-back Blur after locale switch = %v, want 1.5", val.Peek())
	}

	h.SetSystemLocale(core.Locale{RegionalFormat: "en-US"})
	h.Settle()
	focusTextInput(t, h, "num/input")
	h.ReplaceText(5, 5, "7")
	h.ReplaceText(5, 6, "")
	h.Settle()
	h.SetSystemLocale(core.Locale{RegionalFormat: "de-DE"})
	h.Settle()
	h.Press(core.KeyUp)
	if val.Peek() != 2.5 {
		t.Fatalf("deleted-back Up after locale switch = %v, want 2.5", val.Peek())
	}
	requireTextInputHealthy(t, h)
}

func TestNumberFieldKeyboardAndPointerStepping(t *testing.T) {
	t.Parallel()

	t.Run("keyboard_steps_bounds_overflow_and_reentrant_up_down", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(0.1)
		step := core.NewState(0.2)
		minB := core.NewState(math.Inf(-1))
		maxB := core.NewState(math.Inf(1))
		outerKeys := 0
		var changes []float64
		reenterDown := false
		var h *dev.Headless
		h = newTextInputHeadless(t, core.Div(core.Func(func(cx *core.Cx) core.Element {
			return widgets.NumberField(val.Get(cx)).ID("num").
				Step(step.Get(cx)).Min(minB.Get(cx)).Max(maxB.Get(cx)).
				OnChange(func(_ *core.Cx, next float64) {
					changes = append(changes, next)
					val.Set(next)
					if reenterDown {
						reenterDown = false
						// Enqueued inside OnChange and dispatched after prepareDiscreteInput flushes the Up step.
						h.SendKey(core.KeyEvent{Key: core.KeyDown})
					}
				}).Element()
		})).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
			if ev.Key == core.KeyEscape || ev.Key == core.KeyUp {
				outerKeys++
			}
			return false
		}))

		focusTextInput(t, h, "num/input")
		// 0.1 + 0.2 == 0.3 without binary float tail.
		h.Press(core.KeyUp)
		if val.Peek() != 0.3 {
			t.Fatalf("0.1 + 0.2 = %.17g, want 0.3", val.Peek())
		}
		requireTextInputValue(t, h, "num/input", "0.3")

		// Repeat key, PageUp, PageDown, modified Up passthrough, Escape passthrough.
		val.Set(10)
		step.Set(1)
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyUp, Repeat: true})
		h.Settle()
		if val.Peek() != 11 {
			t.Fatalf("Repeat Up = %v, want 11", val.Peek())
		}
		h.Press(core.KeyPageUp)
		if val.Peek() != 21 {
			t.Fatalf("PageUp = %v, want 21", val.Peek())
		}
		h.Press(core.KeyPageDown)
		if val.Peek() != 11 {
			t.Fatalf("PageDown = %v, want 11", val.Peek())
		}
		h.SendKey(core.KeyEvent{Key: core.KeyUp, Modifiers: core.ModifierShift})
		h.Settle()
		if val.Peek() != 11 {
			t.Fatalf("Shift+Up unexpectedly stepped value to %v", val.Peek())
		}
		h.Press(core.KeyEscape)
		if outerKeys != 1 || val.Peek() != 11 {
			t.Fatalf("Escape did not bubble: outerKeys=%d val=%v", outerKeys, val.Peek())
		}
		// Unhandled Escape triggers L5 unfocus; re-focus before subsequent key checks.
		focusTextInput(t, h, "num/input")

		// Open bounds: Home/End pass through to core identically to a plain TextField (cross-platform).
		hRef := newTextInputHeadless(t, widgets.TextField("11").ID("ref").Element())
		focusTextInput(t, hRef, "ref/input")
		hRef.SelectText(1, 1)
		hRef.Settle()
		h.SelectText(1, 1)
		h.Settle()
		hRef.Press(core.KeyHome)
		h.Press(core.KeyHome)
		_, refHome, _, _ := hRef.FieldTextPath("ref/input")
		_, numHome, _, _ := h.FieldTextPath("num/input")
		hRef.Press(core.KeyEnd)
		h.Press(core.KeyEnd)
		_, refEnd, _, _ := hRef.FieldTextPath("ref/input")
		_, numEnd, _, _ := h.FieldTextPath("num/input")
		if numHome != refHome || numEnd != refEnd || val.Peek() != 11 {
			t.Fatalf("unbounded Home/End diverged from core TextField: num=(%d,%d) ref=(%d,%d) val=%v",
				numHome, numEnd, refHome, refEnd, val.Peek())
		}

		// Finite bounds: Home/End jump to min/max and consume.
		minB.Set(0)
		maxB.Set(100)
		h.Settle()
		h.Press(core.KeyHome)
		if val.Peek() != 0 {
			t.Fatalf("bounded Home = %v, want 0", val.Peek())
		}
		h.Press(core.KeyEnd)
		if val.Peek() != 100 {
			t.Fatalf("bounded End = %v, want 100", val.Peek())
		}

		// Up followed by queued KeyDown inside OnChange steps 10 -> 11 -> 10, emitting both OnChange(11) and OnChange(10).
		minB.Set(math.Inf(-1))
		maxB.Set(math.Inf(1))
		val.Set(10)
		h.Settle()
		changes = nil
		reenterDown = true
		h.Press(core.KeyUp)
		if !slices.Equal(changes, []float64{11, 10}) || val.Peek() != 10 {
			t.Fatalf("re-entrant Up+Down changes = %v val=%v, want [11 10]/10", changes, val.Peek())
		}

		// Stepping from invalid draft falls back to baseValueBits (10 -> 11).
		replaceAllText(t, h, "num/input", "invalid")
		h.Settle()
		h.Press(core.KeyUp)
		if val.Peek() != 11 {
			t.Fatalf("Up from invalid draft = %v, want 11", val.Peek())
		}

		// Negative zero normalizes to +0.
		val.Set(math.Copysign(0, -1))
		h.Settle()
		requireTextInputValue(t, h, "num/input", "0")

		// Overflow MaxFloat64 + MaxFloat64 is a safe no-op preserving draft.
		val.Set(math.MaxFloat64)
		step.Set(math.MaxFloat64)
		h.Settle()
		replaceAllText(t, h, "num/input", "1e308")
		h.Settle()
		h.Press(core.KeyUp)
		requireTextInputValue(t, h, "num/input", "1e308")

		// External NaN / +Inf recover on typing "42" + Enter.
		step.Set(1)
		val.Set(math.NaN())
		h.Settle()
		requireTextInputValue(t, h, "num/input", "NaN")
		replaceAllText(t, h, "num/input", "42")
		h.Settle()
		h.Press(core.KeyEnter)
		if val.Peek() != 42 {
			t.Fatalf("NaN recovery = %v, want 42", val.Peek())
		}
		requireTextInputHealthy(t, h)

		// Steady-state external TextFieldState containing unparseable text falls back to p.numValue on Up.
		ext := core.NewTextFieldState("")
		valExt := core.NewState(20.0)
		hExt := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.NumberField(valExt.Get(cx)).ID("extnum").State(ext).
				OnChange(func(_ *core.Cx, next float64) { valExt.Set(next) }).Element()
		}))
		focusTextInput(t, hExt, "extnum/input")
		ext.SetText("bad-steady")
		hExt.Settle()
		hExt.Press(core.KeyUp)
		if valExt.Peek() != 21 {
			t.Fatalf("steady external unparseable Up = %v, want 21", valExt.Peek())
		}
		requireTextInputHealthy(t, hExt)
	})

	t.Run("pointer_stepper_focus_delegate_wheel_readonly_and_disabled", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(10.0)
		readOnly := core.NewState(false)
		disabled := core.NewState(false)
		editEnds := 0
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.NumberField(val.Get(cx)).ID("num").
				ReadOnly(readOnly.Get(cx)).Disabled(disabled.Get(cx)).
				OnEditEnd(func(*core.Cx, core.EditEndEvent) { editEnds++ }).
				OnChange(func(_ *core.Cx, next float64) { val.Set(next) }).Element()
		}))

		input := mustInspectTextInput(t, h, "num/input")
		inc := mustInspectTextInput(t, h, "num/increment")
		dec := mustInspectTextInput(t, h, "num/decrement")
		// Stepper buttons are hidden from semantics so they do not duplicate RoleSpinButton.
		if _, ok := h.Find("num/increment"); ok {
			t.Fatal("increment button should be hidden from semantics")
		}
		if _, ok := h.Find("num/decrement"); ok {
			t.Fatal("decrement button should be hidden from semantics")
		}

		// Click increment while unfocused: FocusDelegate focuses input with FocusVisible==false.
		if err := h.ClickPath("num/increment"); err != nil {
			t.Fatal(err)
		}
		if val.Peek() != 11 || h.FocusedNode() != input.NodeID || h.FocusVisible() || editEnds != 0 {
			t.Fatalf("unfocused increment click: val=%v focus=%d visible=%v editEnds=%d",
				val.Peek(), h.FocusedNode(), h.FocusVisible(), editEnds)
		}

		// Click decrement while focused: zero OnEditEnd.
		if err := h.ClickPath("num/decrement"); err != nil {
			t.Fatal(err)
		}
		if val.Peek() != 10 || editEnds != 0 || h.FocusedNode() != input.NodeID {
			t.Fatalf("focused decrement click: val=%v editEnds=%d focus=%d", val.Peek(), editEnds, h.FocusedNode())
		}

		// Right-click on increment does not step.
		if err := h.RightClickPath("num/increment"); err != nil {
			t.Fatal(err)
		}
		if val.Peek() != 10 {
			t.Fatalf("right-click stepped value to %v", val.Peek())
		}

		// Mouse wheel does not step NumberField.
		h.SendWheel(core.WheelEvent{Position: input.Bounds.Center(), Delta: core.Point{Y: -120}})
		h.Settle()
		if val.Peek() != 10 {
			t.Fatalf("SendWheel stepped value to %v", val.Peek())
		}
		_ = inc
		_ = dec

		// ReadOnly hides stepper buttons.
		readOnly.Set(true)
		h.Settle()
		if _, err := dev.InspectPath(h, "num/increment"); err == nil {
			t.Fatal("ReadOnly kept increment stepper mounted")
		}
		readOnly.Set(false)
		h.Settle()

		// Disabled keeps stepper mounted in disabled state and blocks stepping.
		disabled.Set(true)
		h.Settle()
		mustInspectTextInput(t, h, "num/increment")
		_ = h.ClickPath("num/increment")
		if val.Peek() != 10 {
			t.Fatalf("Disabled stepper changed value to %v", val.Peek())
		}
		requireTextInputHealthy(t, h)
	})
}

func TestNumberFieldSpinButtonSemanticsAndIMEGates(t *testing.T) {
	t.Parallel()

	t.Run("semantics_value_valuetext_range_and_actions", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(1.5)
		loc := core.NewState(&core.Locale{RegionalFormat: "en-US"})
		bounded := core.NewState(false)
		readOnly := core.NewState(false)
		disabled := core.NewState(false)
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			nf := widgets.NumberField(val.Get(cx)).ID("num").
				Locale(*loc.Get(cx)).
				ReadOnly(readOnly.Get(cx)).Disabled(disabled.Get(cx)).
				OnChange(func(_ *core.Cx, next float64) { val.Set(next) })
			if bounded.Get(cx) {
				nf.Min(0).Max(10)
			}
			return nf.Element()
		}))

		// en-US: Value=="1.5", ValueText=="" (identical to Value), no Range when unbounded.
		sem, ok := h.Find("num/input")
		if !ok || sem.Role() != core.RoleSpinButton || sem.Value() != "1.5" || sem.ValueText() != "" {
			t.Fatalf("en-US semantics = ok=%v role=%q val=%q valText=%q", ok, sem.Role(), sem.Value(), sem.ValueText())
		}
		if _, _, hasRange := sem.Range(); hasRange {
			t.Fatal("unbounded NumberField exported Range")
		}

		// de-DE + bounded: Value=="1.5", ValueText=="1,5", Range==(0,10).
		loc.Set(&core.Locale{RegionalFormat: "de-DE"})
		bounded.Set(true)
		h.Settle()
		sem, _ = h.Find("num/input")
		lo, hi, hasRange := sem.Range()
		if sem.Value() != "1.5" || sem.ValueText() != "1,5" || !hasRange || lo != 0 || hi != 10 {
			t.Fatalf("de-DE bounded semantics = val=%q valText=%q range=(%v,%v,%v)", sem.Value(), sem.ValueText(), lo, hi, hasRange)
		}

		// Draft valid & invalid Value/ValueText.
		focusTextInput(t, h, "num/input")
		replaceAllText(t, h, "num/input", "3,25")
		h.Settle()
		sem, _ = h.Find("num/input")
		if sem.Value() != "3.25" || sem.ValueText() != "3,25" {
			t.Fatalf("valid draft semantics = val=%q valText=%q, want 3.25 / 3,25", sem.Value(), sem.ValueText())
		}
		replaceAllText(t, h, "num/input", "bad")
		h.Settle()
		sem, _ = h.Find("num/input")
		if sem.Value() != "1.5" || sem.ValueText() != "1,5" {
			t.Fatalf("invalid draft semantics = val=%q valText=%q, want 1.5 / 1,5", sem.Value(), sem.ValueText())
		}

		// set_value: machine format accepted (incl. upper/lower clamping and idempotent), locale comma / NaN / invalid rejected.
		if !h.PerformAction("num/input", "set_value", "-50") {
			t.Fatal("lower-clamped set_value(-50) returned false")
		}
		h.Settle()
		if val.Peek() != 0 {
			t.Fatalf("lower-clamped set_value val = %v, want 0", val.Peek())
		}
		if !h.PerformAction("num/input", "set_value", "99") {
			t.Fatal("clamped set_value(99) returned false")
		}
		h.Settle()
		if val.Peek() != 10 {
			t.Fatalf("clamped set_value val = %v, want 10", val.Peek())
		}
		if !h.PerformAction("num/input", "set_value", "10") {
			t.Fatal("idempotent set_value(10) returned false")
		}
		// set_value updates are undoable: Mod+Z restores prior displayed text and Enter re-commits it.
		if !h.PerformAction("num/input", "set_value", "6") {
			t.Fatal("set_value(6) returned false")
		}
		h.Settle()
		if val.Peek() != 6 {
			t.Fatalf("set_value(6) val = %v, want 6", val.Peek())
		}
		requireTextInputValue(t, h, "num/input", "6")
		focusTextInput(t, h, "num/input")
		sendTextInputKey(t, h, "mod-z")
		requireTextInputValue(t, h, "num/input", "10")
		h.Press(core.KeyEnter)
		if val.Peek() != 10 {
			t.Fatalf("re-commit after Mod+Z on set_value = %v, want 10", val.Peek())
		}
		for _, bad := range []string{"1,5", "NaN", "Inf", "abc", ""} {
			if h.PerformAction("num/input", "set_value", bad) {
				t.Fatalf("set_value(%q) unexpectedly succeeded", bad)
			}
		}

		// Semantic increment/decrement and ReadOnly/Disabled rejection.
		if !h.PerformAction("num/input", "decrement", "") {
			t.Fatal("semantic decrement failed")
		}
		h.Settle()
		if val.Peek() != 9 {
			t.Fatalf("decrement val = %v, want 9", val.Peek())
		}
		readOnly.Set(true)
		h.Settle()
		if h.PerformAction("num/input", "set_value", "5") || h.PerformAction("num/input", "increment", "") {
			t.Fatal("ReadOnly allowed semantic mutation")
		}
		readOnly.Set(false)
		disabled.Set(true)
		h.Settle()
		if h.PerformAction("num/input", "set_value", "5") || h.PerformAction("num/input", "increment", "") {
			t.Fatal("Disabled allowed semantic mutation")
		}
		requireTextInputHealthy(t, h)
	})

	t.Run("ime_composition_gates_and_stepper_blur_policy", func(t *testing.T) {
		t.Parallel()
		for _, commitOnBlur := range []bool{true, false} {
			val := core.NewState(1.0)
			submits := 0
			h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
				return widgets.NumberField(val.Get(cx)).ID("num").
					OnSubmit(func(*core.Cx) { submits++ }).
					OnChange(func(_ *core.Cx, next float64) { val.Set(next) }).Element()
			}))
			h.SetCommitCompositionOnBlur(commitOnBlur)
			focusTextInput(t, h, "num/input")
			h.SendPreedit("5", 1)
			h.Settle()

			// Semantic actions must be rejected during active IME composition without harming preedit.
			for _, act := range []struct{ op, arg string }{
				{"set_value", "9"},
				{"increment", ""},
				{"decrement", ""},
			} {
				if h.PerformAction("num/input", act.op, act.arg) {
					t.Fatalf("commitOnBlur=%v: semantic %s succeeded during composition", commitOnBlur, act.op)
				}
			}
			ime, ok := h.IMEState()
			if !ok || !ime.Active || ime.Preedit != "5" {
				t.Fatalf("commitOnBlur=%v: preedit damaged by blocked semantic action: %+v", commitOnBlur, ime)
			}

			// Up/Down/Enter during composition are owned by IME, not NumberField stepping or submit.
			h.Press(core.KeyUp)
			h.Press(core.KeyDown)
			h.Press(core.KeyEnter)
			if submits != 0 {
				t.Fatalf("commitOnBlur=%v: KeyEnter triggered OnSubmit during composition: submits=%d", commitOnBlur, submits)
			}
			if val.Peek() != 1 {
				t.Fatalf("commitOnBlur=%v: Up/Down/Enter mutated value during composition: val=%v", commitOnBlur, val.Peek())
			}
			if imeKey, ok := h.IMEState(); !ok || !imeKey.Active || imeKey.Preedit != "5" {
				t.Fatalf("commitOnBlur=%v: Up/Down/Enter damaged preedit: %+v ok=%v", commitOnBlur, imeKey, ok)
			}

			// Clicking stepper button settles composition per platform commitOnBlur policy:
			// commitOnBlur=true commits "5" onto "1" -> "15" then increments to 16;
			// commitOnBlur=false discards "5" leaving "1" then increments to 2.
			if err := h.ClickPath("num/increment"); err != nil {
				t.Fatal(err)
			}
			if imeAfter, ok := h.IMEState(); ok && imeAfter.Active {
				t.Fatalf("commitOnBlur=%v: stepper click left composition active: %+v", commitOnBlur, imeAfter)
			}
			wantVal := 2.0
			wantText := "2"
			if commitOnBlur {
				wantVal = 16.0
				wantText = "16"
			}
			if val.Peek() != wantVal {
				t.Fatalf("commitOnBlur=%v: stepper click val = %v, want %v", commitOnBlur, val.Peek(), wantVal)
			}
			requireTextInputValue(t, h, "num/input", wantText)
			requireTextInputHealthy(t, h)
		}
	})
}

func TestNumberFieldFieldContextIntegration(t *testing.T) {
	t.Parallel()
	st := newFieldStates()
	val := core.NewState(10.0)
	var seenChange, seenSubmit, seenEditEnd widgets.FieldContext
	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		return core.Column(
			st.field(cx, "Amount",
				widgets.NumberField(val.Get(cx)).ID("num").
					OnChange(func(ecx *core.Cx, next float64) {
						seenChange = widgets.ReadFieldContext(ecx)
						val.Set(next)
					}).
					OnSubmit(func(ecx *core.Cx) {
						seenSubmit = widgets.ReadFieldContext(ecx)
					}).
					OnEditEnd(func(ecx *core.Cx, _ core.EditEndEvent) {
						seenEditEnd = widgets.ReadFieldContext(ecx)
					}).Element(),
			).Element(),
			widgets.Button("Other").ID("other").Element(),
		)
	}))

	st.errText.Set("Out of range")
	st.required.Set(true)
	h.Settle()

	ax := fieldAX(t, h, "num/input")
	fieldAssertRelations(t, ax, 1, 1, "num/input")
	if !ax.Invalid || !ax.Required || ax.Label != "Amount" {
		t.Fatalf("Field integration mismatch: %+v", ax)
	}

	focusTextInput(t, h, "num/input")
	replaceAllText(t, h, "num/input", "15")
	h.Settle()
	h.Press(core.KeyEnter)
	other := mustInspectTextInput(t, h, "other")
	h.Focus(other.NodeID)
	h.Settle()
	for name, fc := range map[string]widgets.FieldContext{
		"OnChange":  seenChange,
		"OnSubmit":  seenSubmit,
		"OnEditEnd": seenEditEnd,
	} {
		if !fc.Invalid || !fc.Required || fc.LabelRef == nil || fc.NoteRef == nil {
			t.Fatalf("%s did not observe enclosing FieldContext: %+v", name, fc)
		}
	}

	// Dynamic Field.ReadOnly hides stepper and blocks pre-rebuild IME rewrite as well as key/submit/semantic writes.
	focusTextInput(t, h, "num/input")
	st.readOnly.Set(true)
	// Direct IME ReplaceText bypasses prepareDiscreteInput before the Field rebuild runs;
	// settling must discard any unacknowledged edit without emitting OnChange and block key/submit/set_value.
	h.ReplaceText(0, 2, "88")
	h.SendKey(core.KeyEvent{Key: core.KeyUp})
	h.SendKey(core.KeyEvent{Key: core.KeyEnter})
	if h.PerformAction("num/input", "set_value", "99") {
		t.Fatal("Field.ReadOnly allowed set_value")
	}
	h.Settle()
	if val.Peek() != 15 {
		t.Fatalf("Field.ReadOnly allowed mutation: val=%v", val.Peek())
	}
	requireTextInputValue(t, h, "num/input", "15")
	if _, err := dev.InspectPath(h, "num/increment"); err == nil {
		t.Fatal("Field.ReadOnly did not hide stepper")
	}
	requireTextInputHealthy(t, h)
}

func TestNumberFieldWindowLifecycleAndNegativePaths(t *testing.T) {
	t.Parallel()

	t.Run("hide_deactivate_close_and_reentrant_unmount", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(10.0)
		mounted := core.NewState(true)
		unmountOnChange := false
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			if !mounted.Get(cx) {
				return core.Div()
			}
			return widgets.NumberField(val.Get(cx)).ID("num").
				OnChange(func(_ *core.Cx, next float64) {
					val.Set(next)
					if unmountOnChange {
						mounted.Set(false)
					}
				}).Element()
		}))

		focusTextInput(t, h, "num/input")
		replaceAllText(t, h, "num/input", "42")
		h.Settle()
		// Deactivate & Hide preserve draft.
		h.SetWindowActive(false)
		h.Settle()
		h.Window().Hide()
		h.Settle()
		requireTextInputValue(t, h, "num/input", "42")
		h.Window().Activate()
		h.SetWindowActive(true)
		h.Settle()

		// Synchronous unmount inside OnChange completes cleanly without panic or errors.
		unmountOnChange = true
		h.Press(core.KeyEnter)
		if val.Peek() != 42 {
			t.Fatalf("unmount-on-change lost value: %v", val.Peek())
		}
		if _, err := dev.InspectPath(h, "num"); err == nil {
			t.Fatal("NumberField remained mounted after OnChange unmount")
		}
		requireTextInputHealthy(t, h)

		// Panic inside OnChange leaves numState atomically updated without tearing.
		valP := core.NewState(5.0)
		shouldPanic := true
		hPanic := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.NumberField(valP.Get(cx)).ID("pnum").
				OnChange(func(_ *core.Cx, next float64) {
					valP.Set(next)
					if shouldPanic {
						shouldPanic = false
						panic("onChange boom")
					}
				}).Element()
		}))
		focusTextInput(t, hPanic, "pnum/input")
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			hPanic.SendKey(core.KeyEvent{Key: core.KeyUp})
		}()
		if recovered == nil {
			t.Fatal("expected OnChange panic to propagate")
		}
		hPanic.Settle()
		if valP.Peek() != 6 {
			t.Fatalf("value after OnChange panic = %v, want 6", valP.Peek())
		}
		requireTextInputValue(t, hPanic, "pnum/input", "6")
		requireTextInputHealthy(t, hPanic)
	})

	t.Run("overlay_virtual_scroll_display_none_and_sibling_error_boundary", func(t *testing.T) {
		t.Parallel()
		ovVal := core.NewState(1.0)
		vsVal := core.NewState(2.0)
		hdVal := core.NewState(3.0)
		hdHidden := core.NewState(false)
		hdState := core.NewTextFieldState("")
		var hdChanges []float64
		boom := core.NewState(false)
		anchorRef := core.NewRef()
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				core.Div().Ref(anchorRef).Style(core.NewStyle().Width(200).Height(20).Build()),
				core.Overlay(core.OverlaySpec{
					AnchorRef: anchorRef,
					Content: func(ocx *core.Cx) core.Element {
						return widgets.NumberField(ovVal.Get(ocx)).ID("ov-num").
							OnChange(func(_ *core.Cx, next float64) { ovVal.Set(next) }).Element()
					},
				}),
				core.VirtualScroll(core.VirtualScrollSpec{
					Axis:       core.ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 40,
					ItemKey:    func(int) string { return "r0" },
					BuildItem: func(vc *core.VirtualScrollContext, _ int) core.Element {
						return widgets.NumberField(vsVal.Get(vc)).ID("vs-num").
							OnChange(func(_ *core.Cx, next float64) { vsVal.Set(next) }).Element()
					},
				}).Style(core.NewStyle().Width(220).Height(60).Build()),
				core.Div(
					widgets.NumberField(hdVal.Get(cx)).ID("hd-num").State(hdState).
						OnChange(func(_ *core.Cx, next float64) {
							hdChanges = append(hdChanges, next)
							hdVal.Set(next)
						}).Element(),
				).Style(core.NewStyle().Hidden(hdHidden.Get(cx)).Build()),
				core.ErrorBoundary(
					func(bcx *core.Cx) core.Element {
						if boom.Get(bcx) {
							panic("sibling boom")
						}
						return core.Text("ok")
					},
					func(_ error, _ func()) core.Element {
						return core.Text("recovered")
					},
				),
			)
		}))

		if !h.PerformAction("ov-num/input", "increment", "") {
			t.Fatal("Overlay NumberField increment failed")
		}
		h.Frame()
		requireTextInputValue(t, h, "ov-num/input", "2")

		if !h.PerformAction("%kr0/vs-num/input", "increment", "") {
			t.Fatal("VirtualScroll NumberField increment failed")
		}
		h.Frame()
		requireTextInputValue(t, h, "%kr0/vs-num/input", "3")

		// Enter drafting while visible, then hide into DisplayNone in the same frame as an
		// external value update so needsSync mounts and runs OnMount while DisplayNone.
		focusTextInput(t, h, "hd-num/input")
		replaceAllText(t, h, "hd-num/input", "99")
		h.Settle()
		requireTextInputValue(t, h, "hd-num/input", "99")

		hdHidden.Set(true)
		hdVal.Set(4)
		boom.Set(true)
		h.Frame() // Single Frame(): DisplayNone subtree synchronizes text and runs ack OnMount before EditEnd.
		// DisplayNone nodes leave the path index (collectIDEntries skips flagHidden), so inspect hdState directly.
		if _, _, _, ok := h.FieldTextPath("hd-num/input"); ok {
			t.Fatal("hd-num/input unexpectedly remained in visible path index while DisplayNone")
		}
		if got := hdState.PeekText(); got != "4" {
			t.Fatalf("DisplayNone single-frame text sync = %q, want \"4\"", got)
		}
		if len(hdChanges) != 0 {
			t.Fatalf("DisplayNone sync emitted unexpected OnChange: %v", hdChanges)
		}
		h.Settle() // Remain DisplayNone and confirm zero post-settle drift or spurious OnChange.
		if got := hdState.PeekText(); got != "4" || len(hdChanges) != 0 || hdVal.Peek() != 4 {
			t.Fatalf("DisplayNone settle drifted: text=%q changes=%v val=%v, want \"4\"/[]/4",
				got, hdChanges, hdVal.Peek())
		}

		hdHidden.Set(false)
		h.Settle()
		requireTextInputValue(t, h, "hd-num/input", "4")
		if !h.PerformAction("hd-num/input", "increment", "") {
			t.Fatal("re-shown DisplayNone NumberField increment failed")
		}
		h.Settle()
		if !slices.Equal(hdChanges, []float64{5}) {
			t.Fatalf("re-shown DisplayNone increment changes = %v, want [5]", hdChanges)
		}
		if ovVal.Peek() != 2 || vsVal.Peek() != 3 || hdVal.Peek() != 5 {
			t.Fatalf("values = (%v,%v,%v), want (2,3,5)", ovVal.Peek(), vsVal.Peek(), hdVal.Peek())
		}
		requireTextInputValue(t, h, "hd-num/input", "5")
		requireTextInputHealthy(t, h)
	})
}

func TestNumberFieldIncrementalOracleAndVerifyOnly(t *testing.T) {
	t.Parallel()
	st := newFieldStates()
	val := core.NewState(10.1)
	loc := core.NewState(&core.Locale{RegionalFormat: "en-US"})
	prec := core.NewState(0)
	asPassword := core.NewState(false)
	pwVal := core.NewState("secret")

	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		var control core.Element
		if asPassword.Get(cx) {
			control = widgets.PasswordField(pwVal.Get(cx)).ID("ora").
				OnChange(func(_ *core.Cx, next string) { pwVal.Set(next) }).Element()
		} else {
			control = widgets.NumberField(val.Get(cx)).ID("ora").
				Precision(prec.Get(cx)).Locale(*loc.Get(cx)).
				OnChange(func(_ *core.Cx, next float64) { val.Set(next) }).Element()
		}
		return st.field(cx, "Value", control).Element()
	}), dev.WithVerifyIncremental(true))

	steps := []func(){
		func() {
			focusTextInput(t, h, "ora/input")
			replaceAllText(t, h, "ora/input", "abc")
		},
		func() { val.Set(10.2) }, // Precision(0) override
		func() { h.SendKey(core.KeyEvent{Key: core.KeyUp}) },
		func() { replaceAllText(t, h, "ora/input", "bad"); h.SendKey(core.KeyEvent{Key: core.KeyEnter}) },
		func() { prec.Set(2); loc.Set(&core.Locale{RegionalFormat: "de-DE"}) },
		func() { st.readOnly.Set(true) },
		func() { st.readOnly.Set(false); st.disabled.Set(true) },
		func() { st.disabled.Set(false); asPassword.Set(true) },
		func() { _ = h.PerformAction("ora/toggle", "activate", "") },
		func() { asPassword.Set(false) },
	}
	for i, step := range steps {
		step()
		h.Settle()
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("step %d VerifyIncremental: %v", i, err)
		}
	}
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
}

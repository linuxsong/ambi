package widgets_test

import (
	"strings"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestTextAreaNilReceiverRowsAndGrowth(t *testing.T) {
	t.Parallel()
	var nilArea *widgets.TextAreaElement
	if nilArea.State(nil).Placeholder("p").Label("l").Disabled(true).ReadOnly(true).Invalid(true).
		InputFilter(nil).OnChange(nil).OnSelectionChange(nil).OnEditEnd(nil).OnPaste(nil).
		OnSubmit(nil).Action(nil).ScrollController(nil).OnScroll(nil).ScrollChain(core.ScrollChainContain).
		Rows(0).MaxRows(0).AcceptsTab(true).Style(core.NewStyle().Opacity(1).Build()).
		Paint(core.PaintBindings{}).Ref(nil).Private().ID("id").ScopeID("scope").Key("key").
		GlobalKey(core.NewGlobalKey()).Element() != nil {
		t.Fatal("nil TextAreaElement chain must return nil")
	}

	fixedValue := core.NewState("two\nrows")
	growingValue := core.NewState("two\nrows")
	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		return core.Column(
			widgets.TextArea("").ID("one").Rows(0).MaxRows(-1).Element(),
			widgets.TextArea(fixedValue.Get(cx)).ID("fixed").Rows(2).MaxRows(2).Element(),
			widgets.TextArea(growingValue.Get(cx)).ID("growing").Rows(2).MaxRows(4).Element(),
			widgets.TextArea("").ID("default").Element(),
		)
	}))
	one := mustInspectTextInput(t, h, "one/input")
	fixed := mustInspectTextInput(t, h, "fixed/input")
	growing := mustInspectTextInput(t, h, "growing/input")
	defaultArea := mustInspectTextInput(t, h, "default/input")
	if one.Bounds.Height <= 0 || fixed.Bounds.Height <= one.Bounds.Height || growing.Bounds.Height != fixed.Bounds.Height {
		t.Fatalf("row heights one=%v fixed=%v growing=%v", one.Bounds.Height, fixed.Bounds.Height, growing.Bounds.Height)
	}
	if defaultArea.Bounds.Height <= fixed.Bounds.Height {
		t.Fatalf("default Rows=3 height %v, fixed Rows=2 height %v", defaultArea.Bounds.Height, fixed.Bounds.Height)
	}
	fixedBefore := fixed.Bounds.Height
	growingBefore := growing.Bounds.Height
	fixedValue.Set("one\ntwo\nthree\nfour\nfive")
	growingValue.Set("one\ntwo\nthree\nfour")
	h.Settle()
	fixed = mustInspectTextInput(t, h, "fixed/input")
	growing = mustInspectTextInput(t, h, "growing/input")
	if fixed.Bounds.Height != fixedBefore || fixed.Scroll == nil || fixed.Scroll.Max.Y <= 0 {
		t.Fatalf("fixed-height TextArea must stay clamped and scrollable: height=%v/%v scroll=%+v",
			fixed.Bounds.Height, fixedBefore, fixed.Scroll)
	}
	if growing.Bounds.Height <= growingBefore {
		t.Fatalf("growing TextArea did not expand: %v -> %v", growingBefore, growing.Bounds.Height)
	}

	h.SetSystemPreferences(core.SystemPreferences{TextScale: 2})
	h.Settle()
	scaled := mustInspectTextInput(t, h, "growing/input")
	if scaled.Bounds.Height <= growing.Bounds.Height {
		t.Fatalf("TextScale did not grow TextArea: %v -> %v", growing.Bounds.Height, scaled.Bounds.Height)
	}
	requireTextInputHealthy(t, h)

	t.Run("builder_freeze", func(t *testing.T) {
		t.Parallel()
		builder := widgets.TextArea("one\ntwo\nthree\nfour").ID("frozen-area").Rows(2).MaxRows(2).AcceptsTab(false)
		frozen := builder.Element()
		builder.ID("mutated-area").Rows(5).MaxRows(6).AcceptsTab(true).Disabled(true)
		hFrozen := newTextInputHeadless(t, core.Column(
			frozen,
			widgets.Button("Next").ID("after-frozen").Element(),
		))
		frozenInput := mustInspectTextInput(t, hFrozen, "frozen-area/input")
		if frozenInput.Scroll == nil || frozenInput.Scroll.Max.Y <= 0 {
			t.Fatalf("frozen TextArea lost fixed 2-row clamp: %+v", frozenInput.Scroll)
		}
		if _, err := dev.InspectPath(hFrozen, "mutated-area"); err == nil {
			t.Fatal("builder mutation after Element changed frozen TextArea ID")
		}
		focusTextInput(t, hFrozen, "frozen-area/input")
		hFrozen.Press(core.KeyTab)
		if hFrozen.FocusedNode() == frozenInput.NodeID {
			t.Fatal("builder mutation after Element enabled AcceptsTab on frozen TextArea")
		}
		requireTextInputHealthy(t, hFrozen)
	})

	t.Run("external_height_stretch_top_aligned", func(t *testing.T) {
		t.Parallel()
		hTall := newTextInputHeadless(t, widgets.TextArea("top line").ID("tall").Rows(2).
			Style(core.NewStyle().Width(240).Height(200).Build()).Element())
		root := mustInspectTextInputRoot(t, hTall, "tall")
		input := mustInspectTextInput(t, hTall, "tall/input")
		if root.Bounds.Height != 200 {
			t.Fatalf("tall TextArea root height = %v, want 200", root.Bounds.Height)
		}
		if input.Bounds.Height != 198 || input.Bounds.Y != root.Bounds.Y+1 {
			t.Fatalf("tall TextArea input did not stretch top-aligned inside root: root=%+v input=%+v", root.Bounds, input.Bounds)
		}
		focusTextInput(t, hTall, "tall/input")
		caretRect, ok := hTall.QueryTextRect(0, 0)
		if !ok || caretRect.Y > root.Bounds.Y+30 {
			t.Fatalf("tall TextArea first line is not top-aligned: ok=%v caret=%+v root=%+v", ok, caretRect, root.Bounds)
		}
		requireTextInputHealthy(t, hTall)
	})
}

func TestTextAreaEnterSubmitTabAndScroll(t *testing.T) {
	t.Parallel()
	value := core.NewState("")
	acceptsTab := core.NewState(false)
	controller := core.NewScrollController()
	submits := 0
	scrollCallbacks := 0
	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		return core.Column(
			widgets.TextArea(value.Get(cx)).ID("area").Rows(2).MaxRows(2).
				AcceptsTab(acceptsTab.Get(cx)).ScrollController(controller).ScrollChain(core.ScrollChainContain).
				OnScroll(func(*core.Cx, core.ScrollInfo) { scrollCallbacks++ }).
				OnChange(func(_ *core.Cx, next string) { value.Set(next) }).
				OnSubmit(func(*core.Cx) { submits++ }).Element(),
			widgets.Button("Next").ID("next").Element(),
		)
	}))
	input := focusTextInput(t, h, "area/input")
	h.Press(core.KeyEnter)
	requireTextInputValue(t, h, "area/input", "\n")
	if submits != 0 {
		t.Fatalf("plain Enter submitted %d times", submits)
	}
	sendTextInputKey(t, h, "mod-enter")
	if submits != 1 {
		t.Fatalf("Mod+Enter submits=%d, want 1", submits)
	}
	repeatSubmit := textInputKey(t, "mod-enter")
	repeatSubmit.Repeat = true
	h.SendKey(repeatSubmit)
	h.Settle()
	if submits != 1 {
		t.Fatalf("repeat Mod+Enter submits=%d, want 1", submits)
	}

	h.Press(core.KeyTab)
	if h.FocusedNode() == input {
		t.Fatal("AcceptsTab=false kept focus inside TextArea")
	}
	acceptsTab.Set(true)
	h.Settle()
	focusTextInput(t, h, "area/input")
	h.Press(core.KeyTab)
	requireTextInputValue(t, h, "area/input", "\n\t")
	h.Press(core.KeyTab, core.ModifierControl)
	if h.FocusedNode() == input {
		t.Fatal("Ctrl+Tab did not escape AcceptsTab TextArea")
	}

	value.Set(strings.Repeat("line\n", 12))
	h.Settle()
	focusTextInput(t, h, "area/input")
	area := mustInspectTextInput(t, h, "area/input")
	h.Scroll(area.Bounds.Center().X, area.Bounds.Center().Y, 0, -1000)
	h.Settle()
	area = mustInspectTextInput(t, h, "area/input")
	if area.Scroll == nil || area.Scroll.Max.Y <= 0 || !controller.Attached() || controller.Offset().Y != 0 {
		t.Fatalf("TextArea top scroll setup = %+v attached=%v offset=%+v", area.Scroll, controller.Attached(), controller.Offset())
	}
	beforeWheel := scrollCallbacks
	h.Scroll(area.Bounds.Center().X, area.Bounds.Center().Y, 0, 40)
	h.Settle()
	if controller.Offset().Y <= 0 {
		t.Fatalf("TextArea wheel did not advance Offset.Y: %+v", controller.Offset())
	}
	if scrollCallbacks <= beforeWheel {
		t.Fatalf("TextArea wheel did not invoke OnScroll: before=%d after=%d", beforeWheel, scrollCallbacks)
	}

	// Scroll back to top, then move caret to tail to verify trailing caret reveal + OnScroll.
	h.Scroll(area.Bounds.Center().X, area.Bounds.Center().Y, 0, -1000)
	h.Settle()
	if controller.Offset().Y != 0 {
		t.Fatalf("TextArea wheel to top failed: %+v", controller.Offset())
	}
	beforeReveal := scrollCallbacks
	h.SelectText(len(value.Peek()), len(value.Peek()))
	h.Settle()
	if controller.Offset().Y <= 0 {
		t.Fatalf("TextArea trailing caret reveal did not scroll: %+v", controller.Offset())
	}
	if scrollCallbacks <= beforeReveal {
		t.Fatalf("TextArea trailing caret reveal did not invoke OnScroll: before=%d after=%d", beforeReveal, scrollCallbacks)
	}
	requireTextInputHealthy(t, h)
}

func TestTextAreaSoftWrapTrailingNewlineAndIME(t *testing.T) {
	t.Parallel()
	t.Run("wrap_newline_and_commit", func(t *testing.T) {
		t.Parallel()
		value := core.NewState("a")
		var changes []string
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.TextArea(value.Get(cx)).ID("area").Rows(1).MaxRows(6).
				Style(core.NewStyle().Width(120).Build()).
				OnChange(func(_ *core.Cx, next string) {
					changes = append(changes, next)
					value.Set(next)
				}).Element()
		}))
		before := mustInspectTextInput(t, h, "area/input").Bounds.Height
		value.Set("soft wrap words " + strings.Repeat("long ", 12))
		h.Settle()
		wrapped := mustInspectTextInput(t, h, "area/input")
		if wrapped.Bounds.Height <= before || wrapped.Text == nil || wrapped.Text.Lines < 2 {
			t.Fatalf("soft wrap bounds=%v text=%+v, previous height=%v", wrapped.Bounds, wrapped.Text, before)
		}
		value.Set("hard\n")
		h.Settle()
		trailing := mustInspectTextInput(t, h, "area/input")
		if trailing.Bounds.Height <= before || trailing.Text == nil {
			t.Fatalf("trailing hard newline not measured: bounds=%v text=%+v", trailing.Bounds, trailing.Text)
		}

		value.Set("a")
		h.Settle()
		focusTextInput(t, h, "area/input")
		changes = nil
		h.SendPreedit("ni", 2)
		h.Settle()
		if len(changes) != 0 {
			t.Fatalf("TextArea preedit emitted OnChange: %v", changes)
		}
		ime, ok := h.IMEState()
		if !ok {
			t.Fatal("TextArea IME session unavailable")
		}
		h.SendIMECommit(dev.IMECommit{Session: ime.Session, FromComposition: true, Text: "好"})
		h.Settle()
		requireTextInputValue(t, h, "area/input", "a好")
		if len(changes) != 1 || changes[0] != "a好" {
			t.Fatalf("TextArea IME commit changes=%v", changes)
		}
		requireTextInputHealthy(t, h)
	})
	runTextInputIMELifecycleMatrix(t, "area")
}

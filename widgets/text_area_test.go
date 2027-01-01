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

	growingValue := core.NewState("two\nrows")
	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		return core.Column(
			widgets.TextArea("").ID("one").Rows(0).MaxRows(-1).Element(),
			widgets.TextArea("two\nrows").ID("fixed").Rows(2).MaxRows(2).Element(),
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
	growingValue.Set("one\ntwo\nthree\nfour")
	h.Settle()
	fixed = mustInspectTextInput(t, h, "fixed/input")
	growing = mustInspectTextInput(t, h, "growing/input")
	if fixed.Bounds.Height != fixedBefore || growing.Bounds.Height <= growingBefore {
		t.Fatalf("growth fixed=%v/%v growing=%v/%v", fixed.Bounds.Height, fixedBefore, growing.Bounds.Height, growingBefore)
	}

	h.SetSystemPreferences(core.SystemPreferences{TextScale: 2})
	h.Settle()
	scaled := mustInspectTextInput(t, h, "growing/input")
	if scaled.Bounds.Height <= growing.Bounds.Height {
		t.Fatalf("TextScale did not grow TextArea: %v -> %v", growing.Bounds.Height, scaled.Bounds.Height)
	}
	requireTextInputHealthy(t, h)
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
	h.SelectText(len(value.Peek()), len(value.Peek()))
	h.Settle()
	area := mustInspectTextInput(t, h, "area/input")
	if area.Scroll == nil || area.Scroll.Max.Y <= 0 || !controller.Attached() {
		t.Fatalf("TextArea scroll = %+v attached=%v", area.Scroll, controller.Attached())
	}
	before := scrollCallbacks
	h.Scroll(area.Bounds.Center().X, area.Bounds.Center().Y, 0, 40)
	if controller.Offset().Y == 0 && scrollCallbacks == before {
		t.Fatalf("TextArea wheel neither scrolled nor notified: offset=%+v callbacks=%d", controller.Offset(), scrollCallbacks)
	}
	requireTextInputHealthy(t, h)
}

func TestTextAreaSoftWrapTrailingNewlineAndIME(t *testing.T) {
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
}

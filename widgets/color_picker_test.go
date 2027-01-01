package widgets_test

import (
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func colorPickerVerify(t *testing.T, h *dev.Headless) {
	t.Helper()
	h.Settle()
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("headless errors: %v", errs)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("incremental verification: %v", err)
	}
}

func colorPickerPublicSignatureLock(
	func(core.Color) *widgets.ColorPickerElement,
	func(*widgets.ColorPickerElement, func(*core.Cx, core.Color)) *widgets.ColorPickerElement,
	func(*widgets.ColorPickerElement, func(*core.Cx, core.Color)) *widgets.ColorPickerElement,
) {
}

func colorPickerEvent(phase core.PointerPhase, at core.Point) core.PointerEvent {
	ev := core.PointerEvent{
		Phase: phase, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Primary: true, Position: at,
	}
	if phase == core.PointerDown || phase == core.PointerUp {
		ev.Button = core.PointerButtonPrimary
	}
	if phase == core.PointerDown || phase == core.PointerMove {
		ev.Buttons = core.PointerButtonsPrimary
	}
	return ev
}

func colorPickerPoint(t *testing.T, h *dev.Headless, id string, x, y float32) core.Point {
	t.Helper()
	n, ok := h.Find(id)
	if !ok {
		t.Fatalf("missing node %q", id)
	}
	r := n.Bounds()
	if strings.HasSuffix(id, "/area") || strings.HasSuffix(id, "/hue") || strings.HasSuffix(id, "/alpha") {
		return core.Point{
			X: r.X + 7 + x*max(0, r.Width-14),
			Y: r.Y + 7 + y*max(0, r.Height-14),
		}
	}
	return core.Point{X: r.X + x*r.Width, Y: r.Y + y*r.Height}
}

func colorPickerText(t *testing.T, h *dev.Headless, id string) string {
	t.Helper()
	text, _, _, ok := h.FieldTextPath(id)
	if !ok {
		t.Fatalf("missing editable text %q", id)
	}
	return text
}

func colorPickerFocus(t *testing.T, h *dev.Headless, path string) {
	t.Helper()
	info, err := dev.InspectPath(h, path)
	if err != nil {
		t.Fatalf("inspect %q: %v", path, err)
	}
	h.Focus(info.NodeID)
	h.Settle()
}

func colorPickerReplace(t *testing.T, h *dev.Headless, path, next string) {
	t.Helper()
	colorPickerFocus(t, h, path)
	h.ReplaceText(0, len(colorPickerText(t, h, path)), next)
	h.Settle()
}

func TestColorPickerAPIPathsAndDefaults(t *testing.T) {
	if got := unsafe.Sizeof(widgets.ColorSwatch{}); got != 40 {
		t.Fatalf("ColorSwatch size = %d, want 40", got)
	}
	var nilPicker *widgets.ColorPickerElement
	if nilPicker.OnChange(nil) != nil || nilPicker.OnChangeEnd(nil) != nil ||
		nilPicker.Alpha(true) != nil || nilPicker.ShowPreview(false) != nil ||
		nilPicker.Swatches() != nil || nilPicker.Label("x") != nil ||
		nilPicker.Disabled(true) != nil || nilPicker.ReadOnly(true) != nil ||
		nilPicker.Style() != nil || nilPicker.Paint(core.PaintBindings{}) != nil ||
		nilPicker.Ref(nil) != nil || nilPicker.Private() != nil || nilPicker.ID("x") != nil ||
		nilPicker.ScopeID("x") != nil || nilPicker.Key("x") != nil ||
		nilPicker.GlobalKey(core.GlobalKey{}) != nil || nilPicker.Element() != nil {
		t.Fatal("nil receiver did not return nil")
	}
	colorPickerPublicSignatureLock(widgets.ColorPicker, (*widgets.ColorPickerElement).OnChange, (*widgets.ColorPickerElement).OnChangeEnd)
	if _, ok := reflect.TypeOf(nilPicker).MethodByName("Epoch"); ok {
		t.Fatal("unexpected public Epoch method")
	}

	swatches := []widgets.ColorSwatch{{Color: core.RGB(0xff0000)}, {Color: core.RGB(0xff0000), Label: "again"}}
	picker := widgets.ColorPicker(core.RGB(0x336699)).ID("cp").Alpha(true).Swatches(swatches...)
	swatches[0].Label = "mutated"
	h := dev.NewHeadless(picker.Element(), dev.WithSize(420, 520), dev.WithVerifyIncremental(true))
	defer h.Close()
	colorPickerVerify(t, h)

	for _, path := range []string{
		"cp", "cp/area", "cp/hue", "cp/alpha", "cp/hex", "cp/r", "cp/g", "cp/b", "cp/a",
		"cp/swatches", "cp/swatches/swatch-0", "cp/swatches/swatch-1",
		"cp/preview", "cp/preview/origin", "cp/preview/current",
	} {
		if _, ok := h.Find(path); !ok {
			t.Errorf("missing path %q", path)
		}
	}
	for _, path := range []string{"cp/swatches/swatches", "cp/preview/preview", "cp/cp/area"} {
		if _, ok := h.Find(path); ok {
			t.Errorf("unexpected double-scoped path %q", path)
		}
	}
	root, _ := h.Find("cp")
	if root.Role() != core.RoleGroup || root.Label() != "Color picker" {
		t.Fatalf("root role=%v label=%q", root.Role(), root.Label())
	}
	if got := colorPickerText(t, h, "cp/hex"); got != "#336699ff" {
		t.Fatalf("hex = %q", got)
	}
	if got := colorPickerText(t, h, "cp/r"); got != "51" {
		t.Fatalf("r = %q", got)
	}
	if swatch, _ := h.Find("cp/swatches/swatch-0"); swatch.Label() == "mutated" {
		t.Fatal("swatches were not cloned")
	}
}

func TestColorPickerAPIEmptyLabelAndMultipleAnonymous(t *testing.T) {
	h := dev.NewHeadless(core.Row(
		widgets.ColorPicker(core.RGB(0xff0000)).Label("").ShowPreview(false).Element(),
		widgets.ColorPicker(core.RGB(0x00ff00)).ShowPreview(false).Element(),
	), dev.WithSize(600, 400), dev.WithVerifyIncremental(true))
	defer h.Close()
	colorPickerVerify(t, h)
	root := h.AccessibilityTree()
	if root == nil || len(root.Children) != 2 {
		t.Fatalf("anonymous root tree = %#v", root)
	}
	if root.Children[0].Label != "" {
		t.Fatalf("explicit empty label = %q", root.Children[0].Label)
	}
}

func TestColorPickerAPIShellIdentity(t *testing.T) {
	ref := core.NewRef()
	globalKey := core.NewGlobalKey()
	picker := widgets.ColorPicker(core.RGB(0x123456)).ScopeID("scope").ID("cp").Key("key").GlobalKey(globalKey).
		Ref(ref).Private().Paint(core.PaintBindings{}).Style(core.NewStyle().Width(260).Build())
	if picker == nil {
		t.Fatal("non-nil builder returned nil")
	}
	h := dev.NewHeadless(picker.Element(), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
	defer h.Close()
	if _, ok := h.Find("scope/cp/area"); !ok {
		t.Fatal("external ScopeID path missing")
	}
	info, err := dev.InspectPath(h, "scope/cp")
	if err != nil || !info.Private || info.NodeID != ref.NodeID() {
		t.Fatalf("shell identity info=%+v err=%v", info, err)
	}
	colorPickerVerify(t, h)
}

func TestColorPickerControlledDragQuantizationAndEnd(t *testing.T) {
	value := core.NewState(core.RGB(0xff0000))
	var changes, ends []core.Color
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.ColorPicker(value.Get(cx)).ID("cp").
			OnChange(func(_ *core.Cx, next core.Color) {
				changes = append(changes, next)
				value.Set(next)
			}).
			OnChangeEnd(func(_ *core.Cx, next core.Color) { ends = append(ends, next) }).
			Element()
	}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
	defer h.Close()
	colorPickerVerify(t, h)

	secondary := colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.1, 0.1))
	secondary.Button = core.PointerButtonSecondary
	secondary.Buttons = core.PointerButtonsSecondary
	h.SendPointer(secondary)
	h.Settle()
	if len(changes) != 0 {
		t.Fatal("secondary pointer started a drag")
	}
	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.25, 0.75)))
	h.Settle()
	if len(changes) != 1 {
		n, _ := h.Find("cp/area")
		info, _ := dev.Inspect(h, "area")
		t.Fatalf("down changes = %d, bounds=%+v inspect=%+v errors=%v", len(changes), n.Bounds(), info, h.Errors())
	}
	h.SendPointer(colorPickerEvent(core.PointerMove, colorPickerPoint(t, h, "cp/area", 0.5, 0.5)))
	h.Settle()
	if len(changes) != 2 {
		t.Fatalf("move changes = %d", len(changes))
	}
	value.Set(core.RGB(0x0000ff))
	h.Settle()
	if got := colorPickerText(t, h, "cp/hex"); got != "#0000ff" {
		t.Fatalf("third-party controlled hex = %q", got)
	}
	h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.5, 0.5)))
	colorPickerVerify(t, h)
	if len(ends) != 1 {
		t.Fatalf("ends = %v", ends)
	}
}

func TestColorPickerTextCommitCanonicalAndAX(t *testing.T) {
	value := core.NewState(core.RGB(0xff0000))
	var changes, ends []core.Color
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.ColorPicker(value.Get(cx)).ID("cp").Alpha(true).
			OnChange(func(_ *core.Cx, next core.Color) { changes = append(changes, next); value.Set(next) }).
			OnChangeEnd(func(_ *core.Cx, next core.Color) { ends = append(ends, next) }).Element()
	}), dev.WithSize(420, 520), dev.WithVerifyIncremental(true))
	defer h.Close()

	colorPickerReplace(t, h, "cp/hex", "  #F00 ")
	h.Press(core.KeyEnter)
	if len(changes) != 0 || len(ends) != 1 || colorPickerText(t, h, "cp/hex") != "#ff0000ff" {
		t.Fatalf("shorthand commit changes=%d ends=%d hex=%q", len(changes), len(ends), colorPickerText(t, h, "cp/hex"))
	}
	colorPickerReplace(t, h, "cp/hex", "#00ff00")
	h.Press(core.KeyEnter)
	colorPickerFocus(t, h, "cp/r")
	if len(changes) != 1 || len(ends) != 2 || value.Peek() != core.RGB(0x00ff00) {
		t.Fatalf("hex commit value=%v changes=%d ends=%d", value.Peek(), len(changes), len(ends))
	}

	if !h.PerformAction("cp/r", "set_value", "12") {
		t.Fatal("AX r set_value rejected")
	}
	if got := value.Peek().Resolve(nil).R; math.Abs(float64(got-12.0/255)) > 1e-7 {
		t.Fatalf("AX r channel = %v", got)
	}
	for _, bad := range []string{"", "1.5", "1e2", "256", "-1", "NaN"} {
		before := len(changes)
		if h.PerformAction("cp/r", "set_value", bad) {
			t.Fatalf("invalid AX value %q accepted", bad)
		}
		if len(changes) != before {
			t.Fatalf("invalid AX value %q changed color", bad)
		}
	}
	ok := h.PerformAction("cp/hex", "set_value", "#01020304")
	h.Settle()
	if !ok || colorPickerText(t, h, "cp/hex") != "#01020304" {
		t.Fatalf("AX hex ok=%v text=%q value=%v", ok, colorPickerText(t, h, "cp/hex"), value.Peek())
	}
	for _, item := range []struct {
		path, raw string
	}{{"cp/g", "5"}, {"cp/b", "6"}, {"cp/a", "7"}} {
		if !h.PerformAction(item.path, "set_value", item.raw) {
			t.Fatalf("AX %s=%s rejected", item.path, item.raw)
		}
	}
	h.Settle()
	if got := colorPickerText(t, h, "cp/hex"); got != "#01050607" {
		t.Fatalf("RGB(A) AX channels = %q", got)
	}
	if h.PerformAction("cp/hex", "set_value", "#gg0000") {
		t.Fatal("malformed hex accepted")
	}
	if h.PerformAction("cp/hex", "set_value", "#ffff") {
		t.Fatal("four-digit hex accepted")
	}
	if h.PerformAction("cp/hue", "set_value", "NaN") || h.PerformAction("cp/hue", "set_value", "Inf") {
		t.Fatal("non-finite hue set_value accepted")
	}
	if !h.PerformAction("cp/hue", "set_value", "720") {
		t.Fatal("finite hue clamp rejected")
	}
	if !h.PerformAction("cp/alpha", "set_value", "25") {
		t.Fatal("alpha set_value rejected")
	}
	if !h.PerformAction("cp/r", "increment", "") || !h.PerformAction("cp/r", "decrement", "") {
		t.Fatal("RGB semantic step rejected")
	}
	colorPickerVerify(t, h)
}

func TestColorPickerTextInvalidEscapeAndIndependentFields(t *testing.T) {
	value := core.NewState(core.RGB(0x102030))
	changes, ends := 0, 0
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.ColorPicker(value.Get(cx)).ID("cp").
			OnChange(func(_ *core.Cx, next core.Color) { changes++; value.Set(next) }).
			OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
	}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
	defer h.Close()

	colorPickerReplace(t, h, "cp/r", "999")
	h.Press(core.KeyEnter)
	n, _ := h.Find("cp/r")
	if !n.Invalid() || changes != 0 || ends != 0 || colorPickerText(t, h, "cp/r") != "999" {
		t.Fatalf("invalid r invalid=%v changes=%d ends=%d text=%q", n.Invalid(), changes, ends, colorPickerText(t, h, "cp/r"))
	}
	colorPickerReplace(t, h, "cp/g", "7")
	if colorPickerText(t, h, "cp/r") != "999" {
		t.Fatal("one dirty field reset another")
	}
	colorPickerFocus(t, h, "cp/r")
	beforeModifiedChanges, beforeModifiedEnds := changes, ends
	h.Press(core.KeyEscape, core.ModifierShift)
	if changes != beforeModifiedChanges || ends != beforeModifiedEnds {
		t.Fatal("modified Escape emitted color callbacks")
	}
	colorPickerReplace(t, h, "cp/r", "999")
	h.Press(core.KeyEscape)
	if colorPickerText(t, h, "cp/r") != "16" {
		t.Fatalf("Escape did not restore canonical r: %q", colorPickerText(t, h, "cp/r"))
	}
	h.Press(core.KeyEscape)
	colorPickerReplace(t, h, "cp/g", "8")
	beforeChanges, beforeEnds := changes, ends
	h.Press(core.KeyUp)
	if changes != beforeChanges+1 || ends != beforeEnds+1 || colorPickerText(t, h, "cp/g") != "9" {
		t.Fatalf("legal draft step changes=%d ends=%d text=%q", changes, ends, colorPickerText(t, h, "cp/g"))
	}
	colorPickerReplace(t, h, "cp/b", "bad")
	beforeChanges, beforeEnds = changes, ends
	h.Press(core.KeyDown)
	if changes != beforeChanges || ends != beforeEnds {
		t.Fatal("invalid draft step emitted callbacks")
	}
	colorPickerVerify(t, h)
}

func TestColorPickerDownSettlesTextBeforeCapture(t *testing.T) {
	value := core.NewState(core.RGB(0xff0000))
	var changes, ends []core.Color
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.ColorPicker(value.Get(cx)).ID("cp").
			OnChange(func(_ *core.Cx, next core.Color) { changes = append(changes, next); value.Set(next) }).
			OnChangeEnd(func(_ *core.Cx, next core.Color) { ends = append(ends, next) }).Element()
	}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
	defer h.Close()

	colorPickerReplace(t, h, "cp/hex", "#00ff00")
	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.5, 0.25)))
	h.Settle()
	if len(changes) < 2 || changes[0] != core.RGB(0x00ff00) || len(ends) != 1 {
		t.Fatalf("Down seed changes=%v ends=%v", changes, ends)
	}
	h.Press(core.KeyEscape)
	if changes[len(changes)-1] != core.RGB(0x00ff00) {
		t.Fatalf("Escape returned red instead of committed green seed: %v", changes)
	}
	if len(ends) != 1 {
		t.Fatalf("Escape emitted drag End: %v", ends)
	}

	colorPickerReplace(t, h, "cp/r", "999")
	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/hue", 0.5, 0.5)))
	h.Settle()
	if colorPickerText(t, h, "cp/r") != "0" {
		t.Fatalf("invalid Down draft was not discarded: %q", colorPickerText(t, h, "cp/r"))
	}
	h.SendPointer(colorPickerEvent(core.PointerCancel, colorPickerPoint(t, h, "cp/hue", 0.5, 0.5)))
	value.Set(core.RGB(0x00ff00))
	h.Settle()
	colorPickerReplace(t, h, "cp/hex", "#0f0")
	beforeChanges, beforeEnds := len(changes), len(ends)
	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/hue", 1.0/3, 0.5)))
	h.Settle()
	if len(changes) != beforeChanges || len(ends) != beforeEnds+1 {
		t.Fatalf("Down quantized shorthand changes=%v ends=%v", changes, ends)
	}
	h.SendPointer(colorPickerEvent(core.PointerCancel, colorPickerPoint(t, h, "cp/hue", 1.0/3, 0.5)))
	colorPickerVerify(t, h)
}

func TestColorPickerAlphaPreservesExactRGB(t *testing.T) {
	initial := (core.ResolvedColor{R: 1.0 / 255, G: 2.0 / 255, B: 3.0 / 255, A: 0.5}).Color()
	value := core.NewState(initial)
	var requests []core.ResolvedColor
	var ends []core.Color
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.ColorPicker(value.Get(cx)).ID("cp").Alpha(true).
			OnChange(func(_ *core.Cx, next core.Color) {
				rgb := next.Resolve(nil)
				requests = append(requests, rgb)
				value.Set(next)
			}).OnChangeEnd(func(_ *core.Cx, next core.Color) { ends = append(ends, next) }).Element()
	}), dev.WithSize(400, 520), dev.WithVerifyIncremental(true))
	defer h.Close()

	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/alpha", 0.25, 0.5)))
	h.Settle()
	h.SendPointer(colorPickerEvent(core.PointerMove, colorPickerPoint(t, h, "cp/alpha", 0.75, 0.5)))
	h.Settle()
	if len(requests) != 2 {
		t.Fatalf("alpha requests = %d", len(requests))
	}
	for _, got := range requests {
		if got.R != 1.0/255 || got.G != 2.0/255 || got.B != 3.0/255 {
			t.Fatalf("alpha HSV round trip drifted RGB: %+v", got)
		}
	}
	h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/alpha", 0.75, 0.5)))
	colorPickerVerify(t, h)
	if len(ends) != 1 || ends[0].Resolve(nil).R != 1.0/255 {
		t.Fatalf("alpha ends = %v", ends)
	}
}

func TestColorPickerEscapeAndNoCallback(t *testing.T) {
	t.Run("published restores original declaration", func(t *testing.T) {
		original := core.ColorAccent.WithAlpha(0.25)
		value := core.NewState(original)
		var changes []core.Color
		ends := 0
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.ColorPicker(value.Get(cx)).ID("cp").
				OnChange(func(_ *core.Cx, next core.Color) { changes = append(changes, next); value.Set(next) }).
				OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
		}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
		h.Settle()
		h.Press(core.KeyEscape)
		if len(changes) != 2 || changes[1] != original || ends != 0 {
			t.Fatalf("Escape changes=%v ends=%d", changes, ends)
		}
		if got := colorPickerText(t, h, "cp/hex"); got != "#2864cc" {
			t.Fatalf("Alpha(false) display = %q", got)
		}
		h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
		colorPickerVerify(t, h)
		if ends != 0 {
			t.Fatal("stale Up after Escape emitted End")
		}
	})
	t.Run("nil OnChange has no rollback", func(t *testing.T) {
		h := dev.NewHeadless(widgets.ColorPicker(core.RGB(0xff0000)).ID("cp").Element(),
			dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
		h.Settle()
		h.Press(core.KeyEscape)
		if got := colorPickerText(t, h, "cp/hex"); got != "#ff0000" {
			t.Fatalf("nil OnChange created optimistic RGB: %q", got)
		}
		colorPickerVerify(t, h)
	})
}

func TestColorPickerTerminationMatrix(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(*testing.T, *dev.Headless, *core.State[bool], *core.State[bool], *core.State[bool])
	}{
		{name: "cancel", end: func(t *testing.T, h *dev.Headless, _, _, _ *core.State[bool]) {
			t.Helper()
			h.SendPointer(colorPickerEvent(core.PointerCancel, colorPickerPoint(t, h, "cp/area", 0.4, 0.4)))
		}},
		{name: "blur", end: func(t *testing.T, h *dev.Headless, _, _, _ *core.State[bool]) {
			t.Helper()
			colorPickerFocus(t, h, "cp/hex")
		}},
		{name: "disabled", end: func(_ *testing.T, h *dev.Headless, disabled, _, _ *core.State[bool]) {
			disabled.Set(true)
			h.Settle()
		}},
		{name: "readonly", end: func(_ *testing.T, h *dev.Headless, _, readOnly, _ *core.State[bool]) {
			readOnly.Set(true)
			h.Settle()
		}},
		{name: "alpha", end: func(_ *testing.T, h *dev.Headless, _, _, alpha *core.State[bool]) {
			alpha.Set(true)
			h.Settle()
		}},
		{name: "theme", end: func(_ *testing.T, h *dev.Headless, _, _, _ *core.State[bool]) {
			h.App().SetTheme(core.DarkTheme())
			h.Settle()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := core.NewState(core.ColorAccent)
			disabled, readOnly, alpha := core.NewState(false), core.NewState(false), core.NewState(false)
			changes, ends := 0, 0
			h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
				return widgets.ColorPicker(value.Get(cx)).ID("cp").Disabled(disabled.Get(cx)).ReadOnly(readOnly.Get(cx)).Alpha(alpha.Get(cx)).
					OnChange(func(_ *core.Cx, next core.Color) { changes++; value.Set(next) }).
					OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
			}), dev.WithSize(400, 520), dev.WithVerifyIncremental(true))
			defer h.Close()
			h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
			h.Settle()
			if changes == 0 {
				t.Fatal("fixture did not publish a drag request")
			}
			tc.end(t, h, disabled, readOnly, alpha)
			h.Settle()
			h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
			colorPickerVerify(t, h)
			if ends != 0 {
				t.Fatalf("%s emitted OnChangeEnd %d times", tc.name, ends)
			}
		})
	}
}

func TestColorPickerExternalValueDoesNotCancel(t *testing.T) {
	value := core.NewState(core.RGB(0xff0000))
	changes, ends := 0, 0
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.ColorPicker(value.Get(cx)).ID("cp").
			OnChange(func(_ *core.Cx, next core.Color) { changes++; value.Set(next) }).
			OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
	}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
	defer h.Close()
	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
	h.Settle()
	value.Set(core.RGB(0x0000ff))
	h.Settle()
	h.SendPointer(colorPickerEvent(core.PointerMove, colorPickerPoint(t, h, "cp/area", 0.4, 0.5)))
	h.Settle()
	h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.4, 0.5)))
	colorPickerVerify(t, h)
	if changes != 2 || ends != 1 {
		t.Fatalf("external value canceled gesture: changes=%d ends=%d", changes, ends)
	}
}

func TestColorPickerControlledClampAndReject(t *testing.T) {
	t.Run("clamp display and literal End", func(t *testing.T) {
		value := core.NewState(core.RGB(0x123456))
		var requested, final core.Color
		changes, ends := 0, 0
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.ColorPicker(value.Get(cx)).ID("cp").Alpha(true).
				OnChange(func(_ *core.Cx, next core.Color) {
					changes++
					requested = next
					rgb := next.Resolve(nil)
					value.Set(next.WithAlpha(min(float32(0.4), rgb.A)))
				}).OnChangeEnd(func(_ *core.Cx, next core.Color) { ends++; final = next }).Element()
		}), dev.WithSize(400, 520), dev.WithVerifyIncremental(true))
		defer h.Close()
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/alpha", 0.8, 0.5)))
		h.Settle()
		if got := value.Peek().Resolve(nil).A; math.Abs(float64(got-0.4)) > 1e-6 || colorPickerText(t, h, "cp/a") != "102" {
			t.Fatalf("clamped alpha=%v text=%q", got, colorPickerText(t, h, "cp/a"))
		}
		h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/alpha", 0.8, 0.5)))
		colorPickerVerify(t, h)
		if changes != 1 || ends != 1 || requested != final || final.Resolve(nil).A <= 0.4 {
			t.Fatalf("clamp changes=%d ends=%d requested=%v final=%v", changes, ends, requested, final)
		}
	})
	t.Run("reject without State write", func(t *testing.T) {
		value := core.NewState(core.RGB(0xff0000))
		changes, ends := 0, 0
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.ColorPicker(value.Get(cx)).ID("cp").
				OnChange(func(_ *core.Cx, _ core.Color) { changes++ }).
				OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
		}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
		h.Settle()
		if colorPickerText(t, h, "cp/hex") != "#ff0000" {
			t.Fatal("rejected request created optimistic RGB")
		}
		h.SendPointer(colorPickerEvent(core.PointerMove, colorPickerPoint(t, h, "cp/area", 0.4, 0.5)))
		h.Settle()
		h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.4, 0.5)))
		colorPickerVerify(t, h)
		if changes != 2 || ends != 1 || value.Peek() != core.RGB(0xff0000) {
			t.Fatalf("reject changes=%d ends=%d value=%v", changes, ends, value.Peek())
		}
	})
}

func TestColorPickerTextProjectionResetRules(t *testing.T) {
	precise := (core.ResolvedColor{R: 0.5, G: 0.5, B: 0.5, A: 1}).Color()
	value := core.NewState(precise)
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.ColorPicker(value.Get(cx)).ID("cp").Element()
	}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
	defer h.Close()
	colorPickerReplace(t, h, "cp/hex", "#ff0000")
	value.Set(core.RGB(0x808080))
	h.Settle()
	if got := colorPickerText(t, h, "cp/hex"); got != "#808080" {
		t.Fatalf("raw change with same canonical retained draft: %q", got)
	}
	colorPickerReplace(t, h, "cp/hex", "#00ff00")
	h.App().SetTheme(core.DarkTheme())
	h.Settle()
	if got := colorPickerText(t, h, "cp/hex"); got != "#00ff00" {
		t.Fatalf("literal Theme-only change discarded draft: %q", got)
	}
	h.Press(core.KeyEscape)
	if got := colorPickerText(t, h, "cp/hex"); got != "#808080" {
		t.Fatalf("Escape after Theme draft = %q", got)
	}
	colorPickerVerify(t, h)
}

func TestColorPickerCapturePreemptionDuringDown(t *testing.T) {
	value := core.NewState(core.RGB(0xff0000))
	otherRef := core.NewRef()
	var stolen core.CaptureHandle
	var changes, ends []core.Color
	steal := true
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		other := core.Div().ID("other").Ref(otherRef).Focusable(true).Style(core.NewStyle().Width(30).Height(30).Build()).
			OnPointer(func(cx *core.Cx, ev core.PointerEvent) bool {
				if ev.Phase == core.PointerUp && stolen.Valid() {
					cx.ReleasePointer(stolen)
					stolen = core.CaptureHandle{}
				}
				return true
			})
		return core.Row(
			widgets.ColorPicker(value.Get(cx)).ID("cp").
				OnChange(func(cx *core.Cx, next core.Color) {
					changes = append(changes, next)
					value.Set(next)
					if steal && !stolen.Valid() {
						stolen = cx.CapturePointer(otherRef.NodeID(), core.MousePointerID, nil)
					}
				}).OnChangeEnd(func(_ *core.Cx, next core.Color) { ends = append(ends, next) }).Element(),
			other,
		)
	}), dev.WithSize(460, 520), dev.WithVerifyIncremental(true))
	defer h.Close()

	colorPickerReplace(t, h, "cp/r", "999")
	colorPickerReplace(t, h, "cp/hex", "#00ff00")
	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.75, 0.25)))
	h.Settle()
	if len(changes) != 1 || changes[0] != core.RGB(0x00ff00) || len(ends) != 1 {
		t.Fatalf("preempted Down emitted drag candidate: changes=%v ends=%v", changes, ends)
	}
	if colorPickerText(t, h, "cp/r") != "0" {
		t.Fatalf("invalid draft survived failed begin: %q", colorPickerText(t, h, "cp/r"))
	}
	h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.75, 0.25)))
	h.Settle()
	steal = false
	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.75, 0.25)))
	h.Settle()
	if len(changes) != 2 {
		t.Fatalf("Down after release did not start normally: %v", changes)
	}
	h.SendPointer(colorPickerEvent(core.PointerCancel, colorPickerPoint(t, h, "cp/area", 0.75, 0.25)))
	colorPickerVerify(t, h)
}

func TestColorPickerKeyboardAndGestureIsolation(t *testing.T) {
	value := core.NewState(core.HSV(120, 0.5, 0.5))
	changes, ends := 0, 0
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.ColorPicker(value.Get(cx)).ID("cp").Alpha(true).Swatches(widgets.ColorSwatch{Color: core.RGB(0x123456), Label: "other"}).
			OnChange(func(_ *core.Cx, next core.Color) { changes++; value.Set(next) }).
			OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
	}), dev.WithSize(400, 520), dev.WithVerifyIncremental(true))
	defer h.Close()
	operations := []struct {
		path string
		key  core.KeyName
		mods core.Modifiers
	}{
		{"cp/area", core.KeyLeft, core.ModifierNone},
		{"cp/area", core.KeyRight, core.ModifierNone},
		{"cp/area", core.KeyUp, core.ModifierShift},
		{"cp/area", core.KeyDown, core.ModifierNone},
		{"cp/area", core.KeyPageUp, core.ModifierNone},
		{"cp/area", core.KeyPageDown, core.ModifierNone},
		{"cp/area", core.KeyHome, core.ModifierNone},
		{"cp/area", core.KeyEnd, core.ModifierNone},
		{"cp/hue", core.KeyLeft, core.ModifierNone},
		{"cp/hue", core.KeyRight, core.ModifierNone},
		{"cp/hue", core.KeyDown, core.ModifierNone},
		{"cp/hue", core.KeyUp, core.ModifierShift},
		{"cp/hue", core.KeyPageDown, core.ModifierNone},
		{"cp/hue", core.KeyPageUp, core.ModifierNone},
		{"cp/hue", core.KeyHome, core.ModifierNone},
		{"cp/hue", core.KeyEnd, core.ModifierNone},
		{"cp/alpha", core.KeyLeft, core.ModifierNone},
		{"cp/alpha", core.KeyRight, core.ModifierNone},
		{"cp/alpha", core.KeyDown, core.ModifierNone},
		{"cp/alpha", core.KeyUp, core.ModifierNone},
		{"cp/alpha", core.KeyPageDown, core.ModifierNone},
		{"cp/alpha", core.KeyPageUp, core.ModifierNone},
		{"cp/alpha", core.KeyHome, core.ModifierNone},
		{"cp/alpha", core.KeyEnd, core.ModifierNone},
	}
	for _, tc := range operations {
		colorPickerFocus(t, h, tc.path)
		h.SendKey(core.KeyEvent{Key: tc.key, Modifiers: tc.mods, Repeat: true})
		h.Settle()
	}
	if changes == 0 || ends != len(operations) {
		t.Fatalf("keyboard operations changes=%d ends=%d", changes, ends)
	}
	colorPickerFocus(t, h, "cp/hue")
	before := ends
	h.Press(core.KeyEnd)
	if ends != before+1 {
		t.Fatal("boundary no-op did not emit End")
	}
	before = ends
	h.Press(core.KeyF1)
	colorPickerFocus(t, h, "cp/alpha")
	h.Press(core.KeyF1)
	h.SendKey(core.KeyEvent{Key: core.KeyRight, Modifiers: core.ModifierControl})
	h.Settle()
	if ends != before {
		t.Fatal("unrecognized key emitted End")
	}
	if !h.PerformAction("cp/hue", "increment", "") || !h.PerformAction("cp/hue", "decrement", "") ||
		!h.PerformAction("cp/alpha", "increment", "") || !h.PerformAction("cp/alpha", "decrement", "") {
		t.Fatal("normal semantic increment/decrement rejected")
	}
	h.Settle()
	if !h.PerformAction("cp/b", "increment", "") || !h.PerformAction("cp/a", "increment", "") {
		t.Fatal("B/A semantic increment rejected")
	}
	h.Settle()

	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
	h.Settle()
	focused := h.FocusedNode()
	beforeChanges, beforeEnds := changes, ends
	h.Press(core.KeyTab)
	if h.FocusedNode() != focused || changes != beforeChanges || ends != beforeEnds {
		t.Fatal("active drag did not consume Tab")
	}
	h.PerformAction("cp/hue", "increment", "")
	h.PerformAction("cp/r", "increment", "")
	h.PerformAction("cp/swatches/swatch-0", "activate", "")
	if h.PerformAction("cp/hue", "set_value", "20") || h.PerformAction("cp/hex", "set_value", "#00ff00") || changes != beforeChanges || ends != beforeEnds {
		t.Fatal("active drag allowed AX mutation")
	}
	h.SendPointer(colorPickerEvent(core.PointerCancel, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
	colorPickerVerify(t, h)
}

func TestColorPickerCaptureLostAndKeyReset(t *testing.T) {
	t.Run("capture lost is silent", func(t *testing.T) {
		value := core.NewState(core.RGB(0xff0000))
		changes, ends := 0, 0
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.ColorPicker(value.Get(cx)).ID("cp").
				OnChange(func(_ *core.Cx, next core.Color) { changes++; value.Set(next) }).
				OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
		}), dev.WithSize(450, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
		h.Settle()
		h.SetWindowActive(false)
		h.Settle()
		h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
		colorPickerVerify(t, h)
		if changes != 1 || ends != 0 {
			t.Fatalf("capture lost changes=%d ends=%d", changes, ends)
		}
	})
	t.Run("Key retires old gesture", func(t *testing.T) {
		key := core.NewState("a")
		value := core.NewState(core.RGB(0xff0000))
		ends := 0
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.ColorPicker(value.Get(cx)).ID("cp").Key(key.Get(cx)).
				OnChange(func(_ *core.Cx, next core.Color) { value.Set(next) }).
				OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
		}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
		h.Settle()
		key.Set("b")
		h.Settle()
		h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
		h.Press(core.KeyEscape)
		colorPickerVerify(t, h)
		if ends != 0 {
			t.Fatalf("Key reset emitted End %d", ends)
		}
	})
}

func TestColorPickerFieldIntegration(t *testing.T) {
	readOnly := core.NewState(true)
	value := core.NewState(core.RGB(0xff0000))
	changes, ends := 0, 0
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		picker := widgets.ColorPicker(value.Get(cx)).ID("cp").
			OnChange(func(_ *core.Cx, next core.Color) { changes++; value.Set(next) }).
			OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
		return widgets.Field("Accent", picker).Note("note").Required(true).Invalid(true).ReadOnly(readOnly.Get(cx)).Element()
	}), dev.WithSize(420, 540), dev.WithVerifyIncremental(true))
	defer h.Close()
	root := h.AccessibilityTree().Find("cp")
	if root == nil || !root.ReadOnly || !root.Required || !root.Invalid || len(root.LabelledBy) != 1 || len(root.DescribedBy) != 1 {
		t.Fatalf("Field root = %+v", root)
	}
	child := h.AccessibilityTree().Find("cp/hex")
	if child == nil || child.Required || child.Invalid || len(child.LabelledBy) != 0 || len(child.DescribedBy) != 0 {
		t.Fatalf("Field leaked into child = %+v", child)
	}
	colorPickerFocus(t, h, "cp/area")
	colorPickerFocus(t, h, "cp/hex")
	colorPickerFocus(t, h, "cp/hue")
	h.Press(core.KeyRight)
	if h.PerformAction("cp/hue", "increment", "") || h.PerformAction("cp/hex", "set_value", "#00ff00") {
		t.Fatal("inherited read-only accepted edit")
	}
	readOnly.Set(false)
	h.Settle()
	if !h.PerformAction("cp/hue", "increment", "") {
		t.Fatal("inherited read-only did not clear")
	}
	h.Settle()
	endsBefore := ends
	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
	h.Settle()
	readOnly.Set(true)
	h.Settle()
	h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
	colorPickerVerify(t, h)
	if changes != 2 || ends != endsBefore {
		t.Fatalf("Field read-only transition changes=%d ends=%d", changes, ends)
	}
}

func TestColorPickerAllocDuplicateMove(t *testing.T) {
	measure := func(withCallback bool) float64 {
		value := core.NewState(core.RGB(0xff0000))
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			picker := widgets.ColorPicker(value.Get(cx)).ID("cp")
			if withCallback {
				picker.OnChange(func(_ *core.Cx, next core.Color) { value.Set(next) })
			}
			return picker.Element()
		}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
		h.Settle()
		move := colorPickerEvent(core.PointerMove, colorPickerPoint(t, h, "cp/area", 0.4, 0.5))
		h.SendPointer(move)
		h.Settle()
		allocs := testing.AllocsPerRun(200, func() { h.SendPointer(move) })
		colorPickerVerify(t, h)
		return allocs
	}
	baseline := measure(false)
	got := measure(true)
	if got > baseline {
		t.Fatalf("duplicate Move allocations got=%v baseline=%v", got, baseline)
	}
}

func TestColorPickerZeroSpanGeometry(t *testing.T) {
	value := core.NewState(core.RGB(0xff0000))
	changes, ends := 0, 0
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.ColorPicker(value.Get(cx)).ID("cp").Alpha(true).
			Style(core.NewStyle().Width(14).Build()).
			OnChange(func(_ *core.Cx, next core.Color) { changes++; value.Set(next) }).
			OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
	}), dev.WithSize(400, 520), dev.WithVerifyIncremental(true))
	defer h.Close()
	for _, id := range []string{"cp/area", "cp/hue", "cp/alpha"} {
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, id, 0.5, 0.5)))
		h.Settle()
		h.SendPointer(colorPickerEvent(core.PointerMove, colorPickerPoint(t, h, id, 0.8, 0.5)))
		h.Settle()
		h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, id, 0.8, 0.5)))
		h.Settle()
	}
	colorPickerVerify(t, h)
	if changes != 0 || ends != 3 {
		t.Fatalf("zero-span geometry changes=%d ends=%d", changes, ends)
	}
}

func TestColorPickerPanicAndCloseReentrancy(t *testing.T) {
	t.Run("Up releases before panic", func(t *testing.T) {
		value := core.NewState(core.RGB(0xff0000))
		panicOnUp, ends := false, 0
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.ColorPicker(value.Get(cx)).ID("cp").
				OnChange(func(_ *core.Cx, next core.Color) {
					value.Set(next)
					if panicOnUp {
						panic("color-picker-up")
					}
				}).OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
		}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
		h.Settle()
		panicOnUp = true
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.4, 0.5)))
		}()
		panicOnUp = false
		if recovered != "color-picker-up" {
			t.Fatalf("panic = %v", recovered)
		}
		h.Settle()
		h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.4, 0.5)))
		colorPickerVerify(t, h)
		if ends != 0 {
			t.Fatalf("panic emitted End %d", ends)
		}
	})
	t.Run("text panic precedes capture", func(t *testing.T) {
		value := core.NewState(core.RGB(0xff0000))
		panicText, ends := true, 0
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.ColorPicker(value.Get(cx)).ID("cp").
				OnChange(func(_ *core.Cx, next core.Color) {
					value.Set(next)
					if panicText {
						panic("color-picker-text")
					}
				}).OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
		}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		colorPickerReplace(t, h, "cp/hex", "#00ff00")
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.4, 0.5)))
		}()
		panicText = false
		if recovered != "color-picker-text" {
			t.Fatalf("panic = %v", recovered)
		}
		h.Settle()
		h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.4, 0.5)))
		colorPickerVerify(t, h)
		if ends != 0 {
			t.Fatalf("text panic emitted End %d", ends)
		}
	})
	t.Run("close inside final Change suppresses End", func(t *testing.T) {
		value := core.NewState(core.RGB(0xff0000))
		ends := 0
		var h *dev.Headless
		h = dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.ColorPicker(value.Get(cx)).ID("cp").
				OnChange(func(_ *core.Cx, next core.Color) { value.Set(next); h.Close() }).
				OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
		}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		colorPickerReplace(t, h, "cp/hex", "#00ff00")
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.5)))
		h.Settle()
		if ends != 0 {
			t.Fatalf("closed component emitted End %d", ends)
		}
	})
	t.Run("close inside text End prevents capture", func(t *testing.T) {
		value := core.NewState(core.RGB(0xff0000))
		ends := 0
		var h *dev.Headless
		h = dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.ColorPicker(value.Get(cx)).ID("cp").
				OnChange(func(_ *core.Cx, next core.Color) { value.Set(next) }).
				OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++; h.Close() }).Element()
		}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		colorPickerReplace(t, h, "cp/hex", "#00ff00")
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.5)))
		h.Settle()
		if ends != 1 {
			t.Fatalf("text End count = %d", ends)
		}
	})
}

func TestColorPickerIMECompositionPolicies(t *testing.T) {
	t.Run("programmatic blur discards late composition", func(t *testing.T) {
		value := core.NewState(core.RGB(0xff0000))
		changes, ends := 0, 0
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.ColorPicker(value.Get(cx)).ID("cp").
				OnChange(func(_ *core.Cx, next core.Color) { changes++; value.Set(next) }).
				OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
		}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		colorPickerFocus(t, h, "cp/hex")
		h.SelectText(0, len(colorPickerText(t, h, "cp/hex")))
		h.SendPreedit("#00ff00", 7)
		h.Settle()
		colorPickerFocus(t, h, "cp/r")
		if changes != 0 || ends != 0 || value.Peek() != core.RGB(0xff0000) || colorPickerText(t, h, "cp/hex") != "#ff0000" {
			t.Fatalf("late IME commit changes=%d ends=%d value=%v hex=%q", changes, ends, value.Peek(), colorPickerText(t, h, "cp/hex"))
		}
		colorPickerVerify(t, h)
	})
	for _, commit := range []bool{true, false} {
		t.Run(map[bool]string{true: "Down commits composition", false: "Down drops composition"}[commit], func(t *testing.T) {
			value := core.NewState(core.RGB(0xff0000))
			var changes []core.Color
			ends := 0
			h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
				return widgets.ColorPicker(value.Get(cx)).ID("cp").
					OnChange(func(_ *core.Cx, next core.Color) { changes = append(changes, next); value.Set(next) }).
					OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
			}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
			defer h.Close()
			h.SetCommitCompositionOnBlur(commit)
			colorPickerFocus(t, h, "cp/hex")
			h.SelectText(0, len(colorPickerText(t, h, "cp/hex")))
			h.SendPreedit("#00ff00", 7)
			h.Settle()
			h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/hue", 0.5, 0.5)))
			h.Settle()
			if commit {
				if len(changes) != 2 || changes[0] != core.RGB(0x00ff00) || ends != 1 {
					t.Fatalf("Down IME commit changes=%v ends=%d", changes, ends)
				}
			} else if len(changes) != 1 || changes[0] == core.RGB(0x00ff00) || ends != 0 {
				t.Fatalf("Down IME drop changes=%v ends=%d", changes, ends)
			}
			h.SendPointer(colorPickerEvent(core.PointerCancel, colorPickerPoint(t, h, "cp/hue", 0.5, 0.5)))
			colorPickerVerify(t, h)
		})
	}
	t.Run("Disabled blocks late composition", func(t *testing.T) {
		value := core.NewState(core.RGB(0xff0000))
		disabled := core.NewState(false)
		changes := 0
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.ColorPicker(value.Get(cx)).ID("cp").Disabled(disabled.Get(cx)).
				OnChange(func(_ *core.Cx, next core.Color) { changes++; value.Set(next) }).Element()
		}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		colorPickerFocus(t, h, "cp/hex")
		h.SelectText(0, len(colorPickerText(t, h, "cp/hex")))
		h.SendPreedit("#00ff00", 7)
		h.Settle()
		disabled.Set(true)
		h.Settle()
		if changes != 0 || colorPickerText(t, h, "cp/hex") != "#ff0000" {
			t.Fatalf("Disabled late IME changes=%d hex=%q", changes, colorPickerText(t, h, "cp/hex"))
		}
		colorPickerVerify(t, h)
	})
}

func TestColorPickerDegenerateHSVViewMemory(t *testing.T) {
	value := core.NewState(core.RGB(0x000000))
	var changes []core.Color
	ends := 0
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.ColorPicker(value.Get(cx)).ID("cp").
			OnChange(func(_ *core.Cx, next core.Color) { changes = append(changes, next); value.Set(next) }).
			OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
	}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
	defer h.Close()

	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.9, 1)))
	h.Settle()
	h.SendPointer(colorPickerEvent(core.PointerCancel, colorPickerPoint(t, h, "cp/area", 0.9, 1)))
	h.Settle()
	if len(changes) != 0 {
		t.Fatalf("black hidden S emitted RGB change: %v", changes)
	}
	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/hue", 1.0/3, 0.5)))
	h.Settle()
	h.SendPointer(colorPickerEvent(core.PointerCancel, colorPickerPoint(t, h, "cp/hue", 1.0/3, 0.5)))
	h.Settle()
	if len(changes) != 0 {
		t.Fatalf("black hidden H emitted RGB change: %v", changes)
	}
	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.9, 0)))
	h.Settle()
	if len(changes) != 1 {
		t.Fatalf("restoring V did not use retained H/S: %v", changes)
	}
	hue, saturation, brightness := changes[0].Resolve(nil).HSV()
	if math.Abs(float64(hue-120)) > 1 || math.Abs(float64(saturation-0.88)) > 0.05 || brightness < 0.95 {
		t.Fatalf("restored HSV = (%v,%v,%v)", hue, saturation, brightness)
	}
	h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.9, 0)))
	colorPickerVerify(t, h)
	if ends != 1 {
		t.Fatalf("ends = %d", ends)
	}

	value.Set(core.RGB(0x336699))
	h.Settle()
	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.5, 0.5)))
	h.Settle()
	h.SendPointer(colorPickerEvent(core.PointerCancel, colorPickerPoint(t, h, "cp/area", 0.5, 0.5)))
	value.Set(core.RGB(0x000000))
	h.Settle()
	colorPickerFocus(t, h, "cp/area")
	h.Press(core.KeyPageDown)
	colorPickerVerify(t, h)
}

func TestColorPickerSwatchesPreviewAndTheme(t *testing.T) {
	value := core.NewState(core.RGB(0xff0000))
	changes, ends := 0, 0
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.ColorPicker(value.Get(cx)).ID("cp").Swatches(
			widgets.ColorSwatch{Color: core.ColorAccent, Label: "accent"},
			widgets.ColorSwatch{Color: core.RGB(0xff0000), Label: "red-a"},
			widgets.ColorSwatch{Color: core.RGB(0xff0000), Label: "red-b"},
		).OnChange(func(_ *core.Cx, next core.Color) { changes++; value.Set(next) }).
			OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
	}), dev.WithSize(420, 520), dev.WithVerifyIncremental(true))
	defer h.Close()
	for _, id := range []string{"cp/swatches/swatch-1", "cp/swatches/swatch-2"} {
		n, _ := h.Find(id)
		if !n.Selected() {
			t.Fatalf("duplicate resolved swatch %q not selected", id)
		}
	}
	if !h.PerformAction("cp/swatches/swatch-0", "activate", "") {
		t.Fatal("swatch activate rejected")
	}
	h.Settle()
	if changes != 1 || ends != 1 || value.Peek() != core.ColorAccent.WithAlpha(1) {
		t.Fatalf("swatch changes=%d ends=%d value=%v", changes, ends, value.Peek())
	}
	h.PerformAction("cp/swatches/swatch-0", "activate", "")
	h.Settle()
	if changes != 1 || ends != 2 {
		t.Fatalf("repeated swatch changes=%d ends=%d", changes, ends)
	}
	h.App().SetTheme(core.DarkTheme())
	h.Settle()
	if got := colorPickerText(t, h, "cp/hex"); got != "#64a3ff" {
		t.Fatalf("semantic Theme projection = %q", got)
	}
	h.PerformAction("cp/preview/origin", "activate", "")
	h.Settle()
	if value.Peek() != core.RGB(0xff0000) || changes != 2 || ends != 3 {
		t.Fatalf("origin did not restore initial declaration: value=%v changes=%d ends=%d", value.Peek(), changes, ends)
	}
	current, err := dev.InspectPath(h, "cp/preview/current")
	if err != nil || current.Focusable || current.Style.Background != value.Peek().Resolve(nil) {
		t.Fatalf("current preview info=%+v err=%v", current, err)
	}
	colorPickerVerify(t, h)
}

func TestColorPickerLocalThemeAndSameValueTheme(t *testing.T) {
	t.Run("local Theme cancels", func(t *testing.T) {
		theme := core.NewState(core.LightTheme())
		value := core.NewState(core.ColorAccent)
		ends := 0
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return core.WithTheme(theme.Get(cx), widgets.ColorPicker(value.Get(cx)).ID("cp").
				OnChange(func(_ *core.Cx, next core.Color) { value.Set(next) }).
				OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element())
		}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
		h.Settle()
		value.Set(core.ColorAccent)
		h.Settle()
		theme.Set(core.DarkTheme())
		h.Settle()
		h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
		colorPickerVerify(t, h)
		if ends != 0 || colorPickerText(t, h, "cp/hex") != "#64a3ff" {
			t.Fatalf("local Theme ends=%d hex=%q", ends, colorPickerText(t, h, "cp/hex"))
		}
	})
	t.Run("equal Theme value keeps drag", func(t *testing.T) {
		value := core.NewState(core.RGB(0xff0000))
		ends := 0
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.ColorPicker(value.Get(cx)).ID("cp").
				OnChange(func(_ *core.Cx, next core.Color) { value.Set(next) }).
				OnChangeEnd(func(_ *core.Cx, _ core.Color) { ends++ }).Element()
		}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
		h.Settle()
		h.App().SetTheme(core.LightTheme())
		h.Settle()
		h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.2, 0.3)))
		colorPickerVerify(t, h)
		if ends != 1 {
			t.Fatalf("equal Theme canceled drag: %d", ends)
		}
	})
}

func TestColorPickerRTLAndTextureBoundaries(t *testing.T) {
	t.Run("RTL hue", func(t *testing.T) {
		value := core.NewState(core.RGB(0xff0000))
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.ColorPicker(value.Get(cx)).ID("cp").Alpha(true).
				OnChange(func(_ *core.Cx, next core.Color) { value.Set(next) }).Element()
		}), dev.WithSize(400, 500), dev.WithDirection(core.LayoutDirectionRightToLeft), dev.WithVerifyIncremental(true))
		defer h.Close()
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/hue", 0.75, 0.5)))
		h.Settle()
		h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/hue", 0.75, 0.5)))
		h.Settle()
		n, _ := h.Find("cp/hue")
		hue, err := strconv.ParseFloat(n.Value(), 32)
		if err != nil || math.Abs(hue-90) > 2 {
			t.Fatalf("RTL hue value=%q err=%v", n.Value(), err)
		}
		colorPickerFocus(t, h, "cp/hue")
		h.Press(core.KeyLeft)
		h.Press(core.KeyRight)
		colorPickerFocus(t, h, "cp/alpha")
		h.Press(core.KeyLeft)
		h.Press(core.KeyRight)
		value.Set(value.Peek().WithAlpha(1))
		h.Settle()
		h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/alpha", 0.75, 0.5)))
		h.Settle()
		h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/alpha", 0.75, 0.5)))
		h.Settle()
		if got := value.Peek().Resolve(nil).A; math.Abs(float64(got-0.25)) > 0.02 {
			t.Fatalf("RTL alpha = %v", got)
		}
		colorPickerVerify(t, h)
	})
	for _, width := range []float32{256, 256.5} {
		t.Run(strconv.FormatFloat(float64(width), 'f', 1, 32), func(t *testing.T) {
			h := dev.NewHeadless(widgets.ColorPicker(core.RGBA(0x123456, 0.4)).ID("cp").Alpha(true).
				Style(core.NewStyle().Width(width).Build()).Element(),
				dev.WithSize(420, 520), dev.WithScale(2), dev.WithVerifyIncremental(true))
			defer h.Close()
			h.Settle()
			img, err := h.Screenshot()
			if err != nil || img == nil || img.Bounds().Empty() {
				t.Fatalf("software screenshot img=%v err=%v", img, err)
			}
			colorPickerVerify(t, h)
		})
	}
}

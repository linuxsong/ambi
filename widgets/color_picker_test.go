package widgets_test

import (
	"image"
	"math"
	"reflect"
	"slices"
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
	colorPickerReplace(t, h, "cp/r", "12")
	if n, _ = h.Find("cp/r"); n.Invalid() || changes != 0 || ends != 0 {
		t.Fatalf("legal draft invalid=%v changes=%d ends=%d, want a clean uncommitted draft", n.Invalid(), changes, ends)
	}
	colorPickerReplace(t, h, "cp/r", "999")
	h.Press(core.KeyEnter)
	if n, _ = h.Find("cp/r"); !n.Invalid() {
		t.Fatal("resubmitted illegal draft is not invalid")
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
		{name: "lost", end: func(_ *testing.T, h *dev.Headless, _, _, _ *core.State[bool]) {
			h.SetWindowActive(false)
			h.Settle()
			h.SetWindowActive(true)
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
			if changes != 1 {
				t.Fatalf("fixture published %d drag requests, want 1", changes)
			}
			dragged := value.Peek()
			tc.end(t, h, disabled, readOnly, alpha)
			h.Settle()
			h.SendPointer(colorPickerEvent(core.PointerMove, colorPickerPoint(t, h, "cp/area", 0.6, 0.7)))
			h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.8, 0.9)))
			colorPickerVerify(t, h)
			if ends != 0 || changes != 1 || value.Peek() != dragged {
				t.Fatalf("%s: changes=%d ends=%d value=%v, want 1, 0 and %v", tc.name, changes, ends, value.Peek(), dragged)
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
	colorPickerFocus(t, h, "cp/hue")
	h.Press(core.KeyEnd)
	colorPickerFocus(t, h, "cp/hue")
	before, beforeChanges := ends, changes
	h.Press(core.KeyEnd)
	if ends != before+1 || changes != beforeChanges {
		t.Fatalf("boundary no-op changes=%d ends=%d, want %d and %d", changes, ends, beforeChanges, before+1)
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
	t.Run("capture lost without cancel", func(t *testing.T) {
		value, open := core.NewState(core.RGB(0xff0000)), core.NewState(false)
		changes, ends := 0, 0
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return core.Row(
				widgets.ColorPicker(value.Get(cx)).ID("cp").
					OnChange(func(_ *core.Cx, next core.Color) { changes++; value.Set(next) }).
					OnChangeEnd(func(*core.Cx, core.Color) { ends++ }).Element(),
				widgets.Popover().Open(open.Get(cx)).Position(core.Point{X: 350, Y: 10}).
					Content(core.Div().Style(core.NewStyle().Width(20).Height(20).Build())).
					DismissOnOutsideClick(true).ConsumeOutsideClick(true).FocusOnOpen(false).
					OnDismiss(func(*core.Cx) { open.Set(false) }).Element(),
			)
		}), dev.WithSize(450, 500), dev.WithVerifyIncremental(true))
		defer h.Close()
		at := colorPickerPoint(t, h, "cp/area", 0.2, 0.3)
		h.SendPointer(colorPickerEvent(core.PointerDown, at))
		h.Settle()
		open.Set(true)
		h.Settle()
		h.SendPointer(colorPickerEvent(core.PointerDown, at))
		h.SendPointer(colorPickerEvent(core.PointerUp, at))
		h.Settle()
		if changes != 1 || ends != 0 || open.Peek() {
			t.Fatalf("lost capture changes=%d ends=%d popover open=%v", changes, ends, open.Peek())
		}
		if !h.PerformAction("cp/hue", "increment", "") || changes != 2 || ends != 1 {
			t.Fatalf("picker stayed in the lost gesture: changes=%d ends=%d", changes, ends)
		}
		colorPickerVerify(t, h)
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
		changes := 0
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			picker := widgets.ColorPicker(value.Get(cx)).ID("cp")
			if withCallback {
				picker.OnChange(func(_ *core.Cx, next core.Color) { changes++; value.Set(next) })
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
		want := 0
		if withCallback {
			want = 2
		}
		if changes != want {
			t.Fatalf("duplicate Move published %d requests, want %d", changes, want)
		}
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

func TestColorPickerFailedFrameKeepsPersistentState(t *testing.T) {
	for _, stage := range []string{"build", "paint"} {
		t.Run(stage, func(t *testing.T) {
			value, fail := core.NewState(core.RGB(0x00ff00)), core.NewState(false)
			h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
				picker := widgets.ColorPicker(value.Get(cx)).ID("cp").Element()
				failing := fail.Get(cx)
				if stage == "build" {
					return core.Row(picker, core.Func(func(*core.Cx) core.Element {
						if failing {
							panic("sibling-boom")
						}
						return nil
					}))
				}
				return core.Row(picker, core.Canvas(func(*core.Painter) {
					if failing {
						panic("sibling-boom")
					}
				}).Style(core.NewStyle().Width(10).Height(10).Build()))
			}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
			defer h.Close()
			value.Set(core.RGB(0x808080))
			colorPickerVerify(t, h)
			if n, _ := h.Find("cp/hue"); n.Value() != "120" {
				t.Fatalf("gray seed hue = %q, want 120", n.Value())
			}
			value.Set(core.RGB(0x0000ff))
			fail.Set(true)
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				h.Frame()
			}()
			if recovered != "sibling-boom" {
				t.Fatalf("panic = %v", recovered)
			}
			value.Set(core.RGB(0x808080))
			fail.Set(false)
			colorPickerVerify(t, h)
			if n, _ := h.Find("cp/hue"); n.Value() != "120" {
				t.Fatalf("failed frame overwrote retained hue: %q, want 120", n.Value())
			}
		})
	}
}

// colorPickerFixture hosts one controlled picker and records its callbacks.
type colorPickerFixture struct {
	*dev.Headless
	value         *core.State[core.Color]
	tick          *core.State[int]
	changes, ends []core.Color
	onChange      func(*core.Cx, core.Color)
}

func newColorPickerFixture(t *testing.T, initial core.Color, configure func(*core.Cx, *widgets.ColorPickerElement), opts ...dev.HeadlessOption) *colorPickerFixture {
	t.Helper()
	f := &colorPickerFixture{value: core.NewState(initial), tick: core.NewState(0)}
	f.onChange = func(_ *core.Cx, next core.Color) { f.value.Set(next) }
	root := core.Func(func(cx *core.Cx) core.Element {
		f.tick.Get(cx)
		picker := widgets.ColorPicker(f.value.Get(cx)).ID("cp").Alpha(true).
			OnChange(func(cx *core.Cx, next core.Color) {
				f.changes = append(f.changes, next)
				f.onChange(cx, next)
			}).
			OnChangeEnd(func(_ *core.Cx, next core.Color) { f.ends = append(f.ends, next) })
		if configure != nil {
			configure(cx, picker)
		}
		return picker.Element()
	})
	opts = append([]dev.HeadlessOption{dev.WithSize(420, 540), dev.WithVerifyIncremental(true)}, opts...)
	f.Headless = dev.NewHeadless(root, opts...)
	t.Cleanup(f.Close)
	return f
}

func (f *colorPickerFixture) send(t *testing.T, phase core.PointerPhase, id string, x, y float32) {
	t.Helper()
	f.SendPointer(colorPickerEvent(phase, colorPickerPoint(t, f.Headless, id, x, y)))
}

func (f *colorPickerFixture) wantCounts(t *testing.T, changes, ends int) {
	t.Helper()
	if len(f.changes) != changes || len(f.ends) != ends {
		t.Fatalf("changes=%v ends=%v, want %d and %d", f.changes, f.ends, changes, ends)
	}
}

func (f *colorPickerFixture) hue(t *testing.T) float64 {
	t.Helper()
	n, ok := f.Find("cp/hue")
	if !ok {
		t.Fatal("missing hue slider")
	}
	hue, err := strconv.ParseFloat(n.Value(), 64)
	if err != nil {
		t.Fatalf("hue value %q: %v", n.Value(), err)
	}
	return hue
}

func wantColorPickerHSVA(t *testing.T, name string, got core.Color, h, s, v, a float32) {
	t.Helper()
	rgb := got.Resolve(nil)
	want := core.HSVA(h, s, v, a).Resolve(nil)
	for i, pair := range [][2]float32{{rgb.R, want.R}, {rgb.G, want.G}, {rgb.B, want.B}, {rgb.A, want.A}} {
		if math.Abs(float64(pair[0]-pair[1])) > 1e-5 {
			t.Fatalf("%s channel %d: got %+v, want %+v", name, i, rgb, want)
		}
	}
}

func TestColorPickerFirstFrameFailureKeepsOrigin(t *testing.T) {
	value, show, fail := core.NewState(core.RGB(0x0000ff)), core.NewState(false), core.NewState(false)
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		if !show.Get(cx) {
			return nil
		}
		failing := fail.Get(cx)
		return core.Row(widgets.ColorPicker(value.Get(cx)).ID("cp").Element(), core.Canvas(func(*core.Painter) {
			if failing {
				panic("sibling-boom")
			}
		}).Style(core.NewStyle().Width(10).Height(10).Build()))
	}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
	defer h.Close()
	show.Set(true)
	fail.Set(true)
	func() {
		defer func() {
			if recovered := recover(); recovered != "sibling-boom" {
				t.Errorf("panic = %v", recovered)
			}
		}()
		h.Frame()
	}()
	value.Set(core.RGB(0xff0000))
	fail.Set(false)
	colorPickerVerify(t, h)
	origin, err := dev.InspectPath(h, "cp/preview/origin")
	if err != nil || origin.Style.Background != core.RGB(0xff0000).Resolve(nil) {
		t.Fatalf("failed first frame polluted origin: %+v err=%v", origin.Style.Background, err)
	}
	colorPickerReplace(t, h, "cp/hex", "#abcdef")
	colorPickerVerify(t, h)
	if got := colorPickerText(t, h, "cp/hex"); got != "#abcdef" {
		t.Fatalf("recovered picker lost draft: %q", got)
	}
}

func TestColorPickerDragOwnsKeyboard(t *testing.T) {
	for _, path := range []string{"cp/area", "cp/hue", "cp/alpha"} {
		t.Run(strings.TrimPrefix(path, "cp/"), func(t *testing.T) {
			f := newColorPickerFixture(t, core.HSVA(120, 0.5, 0.5, 0.5), nil)
			f.send(t, core.PointerDown, path, 0.2, 0.2)
			f.Settle()
			f.wantCounts(t, 1, 0)
			for _, key := range []core.KeyName{
				core.KeyRight, core.KeyLeft, core.KeyUp, core.KeyDown, core.KeyHome, core.KeyEnd,
				core.KeyPageUp, core.KeyPageDown, core.KeyTab, core.KeyEnter,
			} {
				f.Press(key)
				f.Press(key, core.ModifierShift)
				f.Settle()
				f.wantCounts(t, 1, 0)
			}
			f.send(t, core.PointerMove, path, 0.6, 0.6)
			f.Settle()
			f.wantCounts(t, 2, 0)
			f.send(t, core.PointerUp, path, 0.6, 0.6)
			colorPickerVerify(t, f.Headless)
			f.wantCounts(t, 2, 1)
		})
	}
	t.Run("text focus", func(t *testing.T) {
		f := newColorPickerFixture(t, core.RGB(0x102030), nil)
		colorPickerFocus(t, f.Headless, "cp/r")
		text := f.FocusedNode()
		f.onChange = func(cx *core.Cx, next core.Color) {
			f.value.Set(next)
			cx.Focus(text)
		}
		f.send(t, core.PointerDown, "cp/area", 0.2, 0.2)
		f.Settle()
		if f.FocusedNode() != text {
			t.Fatal("fixture did not keep text focused during the drag")
		}
		f.Press(core.KeyUp)
		f.Press(core.KeyDown)
		f.SendText("9")
		f.Press(core.KeyEnter)
		f.Settle()
		f.wantCounts(t, 1, 0)
		want := strconv.Itoa(int(math.Round(float64(f.value.Peek().Resolve(nil).R) * 255)))
		if got := colorPickerText(t, f.Headless, "cp/r"); got != want {
			t.Fatalf("typing during the drag left %q, want %q", got, want)
		}
		f.send(t, core.PointerUp, "cp/area", 0.2, 0.2)
		colorPickerVerify(t, f.Headless)
		f.wantCounts(t, 1, 1)
	})
}

func TestColorPickerKeyboardTable(t *testing.T) {
	type row struct {
		path       string
		key        core.KeyName
		mods       core.Modifiers
		h, s, v, a float32
	}
	shared := []row{
		{"cp/area", core.KeyLeft, core.ModifierNone, 120, 0.49, 0.5, 0.5},
		{"cp/area", core.KeyRight, core.ModifierNone, 120, 0.51, 0.5, 0.5},
		{"cp/area", core.KeyUp, core.ModifierNone, 120, 0.5, 0.51, 0.5},
		{"cp/area", core.KeyDown, core.ModifierNone, 120, 0.5, 0.49, 0.5},
		{"cp/area", core.KeyLeft, core.ModifierShift, 120, 0.4, 0.5, 0.5},
		{"cp/area", core.KeyRight, core.ModifierShift, 120, 0.6, 0.5, 0.5},
		{"cp/area", core.KeyUp, core.ModifierShift, 120, 0.5, 0.6, 0.5},
		{"cp/area", core.KeyDown, core.ModifierShift, 120, 0.5, 0.4, 0.5},
		{"cp/area", core.KeyPageUp, core.ModifierNone, 120, 0.5, 0.6, 0.5},
		{"cp/area", core.KeyPageDown, core.ModifierNone, 120, 0.5, 0.4, 0.5},
		{"cp/area", core.KeyHome, core.ModifierNone, 120, 0, 0.5, 0.5},
		{"cp/area", core.KeyEnd, core.ModifierNone, 120, 1, 0.5, 0.5},
		{"cp/hue", core.KeyUp, core.ModifierNone, 121, 0.5, 0.5, 0.5},
		{"cp/hue", core.KeyDown, core.ModifierNone, 119, 0.5, 0.5, 0.5},
		{"cp/hue", core.KeyUp, core.ModifierShift, 135, 0.5, 0.5, 0.5},
		{"cp/hue", core.KeyDown, core.ModifierShift, 105, 0.5, 0.5, 0.5},
		{"cp/hue", core.KeyPageUp, core.ModifierNone, 135, 0.5, 0.5, 0.5},
		{"cp/hue", core.KeyPageDown, core.ModifierNone, 105, 0.5, 0.5, 0.5},
		{"cp/hue", core.KeyHome, core.ModifierNone, 0, 0.5, 0.5, 0.5},
		{"cp/hue", core.KeyEnd, core.ModifierNone, 359, 0.5, 0.5, 0.5},
		{"cp/alpha", core.KeyUp, core.ModifierNone, 120, 0.5, 0.5, 0.51},
		{"cp/alpha", core.KeyDown, core.ModifierNone, 120, 0.5, 0.5, 0.49},
		{"cp/alpha", core.KeyUp, core.ModifierShift, 120, 0.5, 0.5, 0.6},
		{"cp/alpha", core.KeyDown, core.ModifierShift, 120, 0.5, 0.5, 0.4},
		{"cp/alpha", core.KeyPageUp, core.ModifierNone, 120, 0.5, 0.5, 0.6},
		{"cp/alpha", core.KeyPageDown, core.ModifierNone, 120, 0.5, 0.5, 0.4},
		{"cp/alpha", core.KeyHome, core.ModifierNone, 120, 0.5, 0.5, 0},
		{"cp/alpha", core.KeyEnd, core.ModifierNone, 120, 0.5, 0.5, 1},
	}
	for _, dir := range []struct {
		name string
		dir  core.LayoutDirection
		sign float32
	}{{"LTR", core.LayoutDirectionLeftToRight, 1}, {"RTL", core.LayoutDirectionRightToLeft, -1}} {
		t.Run(dir.name, func(t *testing.T) {
			start := core.HSVA(120, 0.5, 0.5, 0.5)
			f := newColorPickerFixture(t, start, nil, dev.WithDirection(dir.dir))
			rows := append(slices.Clone(shared),
				row{"cp/hue", core.KeyLeft, core.ModifierNone, 120 - dir.sign, 0.5, 0.5, 0.5},
				row{"cp/hue", core.KeyRight, core.ModifierNone, 120 + dir.sign, 0.5, 0.5, 0.5},
				row{"cp/hue", core.KeyLeft, core.ModifierShift, 120 - 15*dir.sign, 0.5, 0.5, 0.5},
				row{"cp/hue", core.KeyRight, core.ModifierShift, 120 + 15*dir.sign, 0.5, 0.5, 0.5},
				row{"cp/alpha", core.KeyLeft, core.ModifierNone, 120, 0.5, 0.5, 0.5 - 0.01*dir.sign},
				row{"cp/alpha", core.KeyRight, core.ModifierNone, 120, 0.5, 0.5, 0.5 + 0.01*dir.sign},
				row{"cp/alpha", core.KeyLeft, core.ModifierShift, 120, 0.5, 0.5, 0.5 - 0.1*dir.sign},
				row{"cp/alpha", core.KeyRight, core.ModifierShift, 120, 0.5, 0.5, 0.5 + 0.1*dir.sign},
			)
			for _, tc := range rows {
				name := tc.path + "/" + string(tc.key) + "/" + strconv.Itoa(int(tc.mods))
				f.value.Set(start)
				colorPickerFocus(t, f.Headless, tc.path)
				f.changes, f.ends = nil, nil
				f.SendKey(core.KeyEvent{Key: tc.key, Modifiers: tc.mods, Repeat: true})
				f.Settle()
				if len(f.changes) != 1 || len(f.ends) != 1 || f.changes[0] != f.ends[0] {
					t.Fatalf("%s changes=%v ends=%v, want one identical request", name, f.changes, f.ends)
				}
				wantColorPickerHSVA(t, name, f.ends[0], tc.h, tc.s, tc.v, tc.a)
				if got := f.hue(t); math.Abs(got-float64(tc.h)) > 1e-3 {
					t.Fatalf("%s displayed hue = %v, want %v", name, got, tc.h)
				}
			}
			colorPickerVerify(t, f.Headless)
		})
	}
	t.Run("boundaries", func(t *testing.T) {
		for _, tc := range []struct {
			path  string
			start core.Color
			keys  []core.KeyName
		}{
			{"cp/area", core.HSVA(120, 1, 1, 0.5), []core.KeyName{core.KeyRight, core.KeyEnd, core.KeyUp, core.KeyPageUp}},
			{"cp/area", core.HSVA(120, 0, 0, 0.5), []core.KeyName{core.KeyLeft, core.KeyHome, core.KeyDown, core.KeyPageDown}},
			{"cp/hue", core.HSVA(0, 1, 1, 0.5), []core.KeyName{core.KeyLeft, core.KeyDown, core.KeyPageDown, core.KeyHome}},
			{"cp/alpha", core.HSVA(120, 1, 1, 0), []core.KeyName{core.KeyLeft, core.KeyDown, core.KeyPageDown, core.KeyHome}},
			{"cp/alpha", core.HSVA(120, 1, 1, 1), []core.KeyName{core.KeyRight, core.KeyUp, core.KeyPageUp, core.KeyEnd}},
		} {
			f := newColorPickerFixture(t, tc.start, nil)
			colorPickerFocus(t, f.Headless, tc.path)
			for i, key := range tc.keys {
				f.Press(key)
				f.Settle()
				f.wantCounts(t, 0, i+1)
			}
			colorPickerVerify(t, f.Headless)
		}
	})
}

func TestColorPickerDownTextSeed(t *testing.T) {
	const seedAlpha = float32(128) / 255
	for _, path := range []string{"cp/alpha", "cp/hue", "cp/area"} {
		kind := strings.TrimPrefix(path, "cp/")
		check := func(t *testing.T, got core.Color, x, y, v, a float32) {
			t.Helper()
			switch path {
			case "cp/alpha":
				wantColorPickerHSVA(t, kind, got, 120, 1, v, x)
			case "cp/hue":
				wantColorPickerHSVA(t, kind, got, x*360, 1, v, a)
			default:
				wantColorPickerHSVA(t, kind, got, 120, x, 1-y, a)
			}
		}
		t.Run(kind+"/same frame", func(t *testing.T) {
			f := newColorPickerFixture(t, core.RGB(0xff0000), nil)
			colorPickerReplace(t, f.Headless, "cp/hex", "#00ff0080")
			f.send(t, core.PointerDown, path, 0.25, 0.25)
			f.send(t, core.PointerMove, path, 0.5, 0.5)
			f.send(t, core.PointerUp, path, 0.75, 0.25)
			f.wantCounts(t, 4, 2)
			if want := core.RGBA(0x00ff00, seedAlpha); f.changes[0] != want || f.ends[0] != want {
				t.Fatalf("settled text change=%v end=%v, want %v", f.changes[0], f.ends[0], want)
			}
			check(t, f.changes[1], 0.25, 0.25, 1, seedAlpha)
			check(t, f.changes[2], 0.5, 0.5, 1, seedAlpha)
			check(t, f.changes[3], 0.75, 0.25, 1, seedAlpha)
			if f.ends[1] != f.changes[3] {
				t.Fatalf("drag End %v, want final request %v", f.ends[1], f.changes[3])
			}
			colorPickerVerify(t, f.Headless)
		})
		for _, parent := range []struct {
			name   string
			settle func(*core.State[core.Color])
			v      float32
		}{
			{"rejected", func(*core.State[core.Color]) {}, 1},
			{"quantized", func(value *core.State[core.Color]) { value.Set(core.RGB(0x00cc00)) }, 0.8},
		} {
			t.Run(kind+"/"+parent.name, func(t *testing.T) {
				initial := core.RGB(0xff0000)
				f := newColorPickerFixture(t, initial, nil)
				f.onChange = func(_ *core.Cx, _ core.Color) {
					if len(f.changes) == 1 {
						parent.settle(f.value)
					}
				}
				colorPickerReplace(t, f.Headless, "cp/hex", "#00ff0080")
				f.send(t, core.PointerDown, path, 0.25, 0.25)
				f.Settle()
				f.wantCounts(t, 2, 1)
				check(t, f.changes[1], 0.25, 0.25, 1, seedAlpha)
				f.send(t, core.PointerMove, path, 0.5, 0.5)
				f.send(t, core.PointerUp, path, 0.75, 0.75)
				f.wantCounts(t, 4, 2)
				if parent.name == "rejected" && path == "cp/alpha" {
					wantColorPickerHSVA(t, "rejected Move", f.changes[2], 0, 1, 1, 0.5)
					wantColorPickerHSVA(t, "rejected Up", f.changes[3], 0, 1, 1, 0.75)
				} else {
					check(t, f.changes[2], 0.5, 0.5, parent.v, 1)
					check(t, f.changes[3], 0.75, 0.75, parent.v, 1)
				}
				colorPickerVerify(t, f.Headless)
			})
		}
	}
	t.Run("gray target keeps the settled hue", func(t *testing.T) {
		f := newColorPickerFixture(t, core.RGB(0xff0000), nil)
		colorPickerReplace(t, f.Headless, "cp/hex", "#00ff00ff")
		f.send(t, core.PointerDown, "cp/area", 0, 0.5)
		f.send(t, core.PointerUp, "cp/area", 0, 0.5)
		colorPickerVerify(t, f.Headless)
		if got := f.hue(t); got != 120 {
			t.Fatalf("hue after green text and gray drag = %v, want 120", got)
		}
	})
}

func TestColorPickerThemeNeverWritesStaleProjection(t *testing.T) {
	grayAccent, redAccent := *core.LightTheme(), *core.LightTheme()
	grayAccent.Accent, redAccent.Accent = core.RGB(0x808080), core.RGB(0xff0000)
	t.Run("same frame literal and Theme", func(t *testing.T) {
		f := newColorPickerFixture(t, core.ColorAccent, nil)
		f.App().SetTheme(&grayAccent)
		f.Settle()
		f.send(t, core.PointerDown, "cp/hue", 1.0/3, 0.5)
		f.send(t, core.PointerUp, "cp/hue", 1.0/3, 0.5)
		f.Settle()
		seed := f.hue(t)
		if math.Abs(seed-120) > 1e-3 {
			t.Fatalf("seed hue = %v, want 120", seed)
		}
		f.value.Set(core.RGB(0x808080))
		f.App().SetTheme(&redAccent)
		colorPickerVerify(t, f.Headless)
		if got := f.hue(t); got != seed {
			t.Fatalf("Theme effect overwrote retained hue: %v, want %v", got, seed)
		}
		f.send(t, core.PointerDown, "cp/area", 1, 0)
		f.Settle()
		wantColorPickerHSVA(t, "new Down", f.changes[len(f.changes)-1], 120, 1, 1, 1)
		f.send(t, core.PointerCancel, "cp/area", 1, 0)
		colorPickerVerify(t, f.Headless)
	})
	for _, source := range []string{"theme", "alpha"} {
		for _, terminal := range []string{"move", "up", "escape"} {
			t.Run(source+" before "+terminal, func(t *testing.T) {
				alpha := core.NewState(true)
				f := newColorPickerFixture(t, core.RGB(0x336699), func(cx *core.Cx, picker *widgets.ColorPickerElement) {
					picker.Alpha(alpha.Get(cx))
				})
				f.send(t, core.PointerDown, "cp/area", 0.2, 0.3)
				f.Settle()
				f.wantCounts(t, 1, 0)
				dragged := f.value.Peek()
				if source == "theme" {
					f.App().SetTheme(&redAccent)
				} else {
					alpha.Set(false)
				}
				switch terminal {
				case "move":
					if source == "alpha" {
						f.Frame()
					}
					f.send(t, core.PointerMove, "cp/area", 0.6, 0.7)
				case "up":
					f.send(t, core.PointerUp, "cp/area", 0.6, 0.7)
				default:
					f.Press(core.KeyEscape)
				}
				f.send(t, core.PointerUp, "cp/area", 0.8, 0.9)
				colorPickerVerify(t, f.Headless)
				f.wantCounts(t, 1, 0)
				if f.value.Peek() != dragged {
					t.Fatalf("invalidated %s changed value to %v, want %v", terminal, f.value.Peek(), dragged)
				}
			})
		}
	}
}

func TestColorPickerHueRightEndpoint(t *testing.T) {
	f := newColorPickerFixture(t, core.RGB(0xff0000), nil)
	f.send(t, core.PointerDown, "cp/hue", 1, 0.5)
	f.send(t, core.PointerUp, "cp/hue", 1, 0.5)
	f.Settle()
	if got := f.hue(t); got != 360 {
		t.Fatalf("right endpoint hue = %v, want 360", got)
	}
	f.send(t, core.PointerDown, "cp/area", 0.5, 0.5)
	f.Settle()
	f.send(t, core.PointerMove, "cp/area", 0, 0.25)
	f.Settle()
	if got := f.hue(t); got != 360 {
		t.Fatalf("hue during SV drag = %v, want 360", got)
	}
	f.Press(core.KeyEscape)
	f.Settle()
	if got := f.hue(t); got != 360 || f.value.Peek() != core.RGB(0xff0000) {
		t.Fatalf("Escape hue=%v value=%v, want 360 and red", got, f.value.Peek())
	}
	colorPickerFocus(t, f.Headless, "cp/hue")
	f.changes, f.ends = nil, nil
	f.Press(core.KeyLeft)
	f.Settle()
	f.wantCounts(t, 1, 1)
	if got := f.hue(t); math.Abs(got-359) > 1e-3 {
		t.Fatalf("Left from 360 = %v, want 359", got)
	}
	if !f.PerformAction("cp/hue", "set_value", "360") {
		t.Fatal("set_value 360 rejected")
	}
	f.Settle()
	colorPickerFocus(t, f.Headless, "cp/hue")
	f.Press(core.KeyRight)
	f.Settle()
	if got := f.hue(t); math.Abs(got-359) > 1e-3 {
		t.Fatalf("Right from 360 = %v, want the 359 keyboard bound", got)
	}
	colorPickerVerify(t, f.Headless)
}

func TestColorPickerDefaultsSemanticsAndFocusOrder(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		h := dev.NewHeadless(widgets.ColorPicker(core.RGBA(0x00ff00, 0.5)).ID("cp").Element(),
			dev.WithSize(420, 540), dev.WithVerifyIncremental(true))
		defer h.Close()
		colorPickerVerify(t, h)
		for _, path := range []string{"cp/alpha", "cp/a", "cp/swatches"} {
			if _, ok := h.Find(path); ok {
				t.Errorf("default picker built %q", path)
			}
		}
		for _, path := range []string{"cp/preview/origin", "cp/preview/current"} {
			if _, ok := h.Find(path); !ok {
				t.Errorf("default picker misses %q", path)
			}
		}
		if got := colorPickerText(t, h, "cp/hex"); got != "#00ff00" {
			t.Errorf("default opaque hex = %q", got)
		}
		root, _ := h.Find("cp")
		preview, _ := h.Find("cp/preview/origin")
		if got, want := root.Bounds().Y+root.Bounds().Height, preview.Bounds().Y+preview.Bounds().Height; got != want {
			t.Errorf("root bottom %v exceeds its last visible row %v", got, want)
		}
	})
	for _, mode := range []string{"editable", "disabled", "readonly"} {
		t.Run(mode, func(t *testing.T) {
			f := newColorPickerFixture(t, core.RGBA(0x00ff00, 0.5), func(_ *core.Cx, picker *widgets.ColorPickerElement) {
				picker.Disabled(mode == "disabled").ReadOnly(mode == "readonly").Swatches(
					widgets.ColorSwatch{Color: core.RGBA(0x00ff00, 0.5)},
					widgets.ColorSwatch{Color: core.RGB(0x0000ff), Label: "blue"},
				)
			})
			colorPickerVerify(t, f.Headless)
			editable := mode == "editable"
			for _, want := range []struct {
				path             string
				role             core.SemanticRole
				value, valueText string
				maximum          float64
				actions          []string
				selected         bool
			}{
				{path: "cp/area", role: core.RoleSlider, valueText: "Saturation 100%, Brightness 100%, #00ff00"},
				{path: "cp/hue", role: core.RoleSlider, value: "120", valueText: "120°", maximum: 360, actions: []string{"increment", "decrement", "set_value"}},
				{path: "cp/alpha", role: core.RoleSlider, value: "50", valueText: "50%", maximum: 100, actions: []string{"increment", "decrement", "set_value"}},
				{path: "cp/hex", role: core.RoleTextField, value: "#00ff0080", actions: []string{"set_value"}},
				{path: "cp/r", role: core.RoleSpinButton, value: "0", maximum: 255, actions: []string{"increment", "decrement", "set_value"}},
				{path: "cp/g", role: core.RoleSpinButton, value: "255", maximum: 255, actions: []string{"increment", "decrement", "set_value"}},
				{path: "cp/b", role: core.RoleSpinButton, value: "0", maximum: 255, actions: []string{"increment", "decrement", "set_value"}},
				{path: "cp/a", role: core.RoleSpinButton, value: "128", maximum: 255, actions: []string{"increment", "decrement", "set_value"}},
				{path: "cp/swatches", role: core.RoleGroup},
				{path: "cp/swatches/swatch-0", role: core.RoleButton, actions: []string{"activate"}, selected: true},
				{path: "cp/swatches/swatch-1", role: core.RoleButton, actions: []string{"activate"}},
				{path: "cp/preview/origin", role: core.RoleButton, actions: []string{"activate"}},
			} {
				n, ok := f.Find(want.path)
				if !ok {
					t.Fatalf("missing %q", want.path)
				}
				if n.Role() != want.role || n.Value() != want.value || n.ValueText() != want.valueText || n.Selected() != want.selected {
					t.Errorf("%s: role=%v value=%q text=%q selected=%v", want.path, n.Role(), n.Value(), n.ValueText(), n.Selected())
				}
				minimum, maximum, ranged := n.Range()
				if ranged != (want.maximum > 0) || minimum != 0 || maximum != want.maximum {
					t.Errorf("%s: range=%v..%v ok=%v, want maximum %v", want.path, minimum, maximum, ranged, want.maximum)
				}
				for _, action := range []string{"increment", "decrement", "set_value", "activate"} {
					if allowed := editable && slices.Contains(want.actions, action); n.HasAction(action) != allowed {
						t.Errorf("%s: action %s = %v, want %v", want.path, action, n.HasAction(action), allowed)
					}
				}
			}
			for _, path := range []string{"cp/area", "cp/hue", "cp/hex", "cp/swatches/swatch-1", "cp/preview/origin"} {
				for _, action := range []string{"increment", "set_value", "activate"} {
					if n, _ := f.Find(path); !n.HasAction(action) && f.PerformAction(path, action, "1") {
						t.Errorf("%s accepted missing action %s", path, action)
					}
				}
			}
			f.wantCounts(t, 0, 0)
			var order []string
			for _, id := range f.FocusOrder() {
				for _, path := range []string{
					"cp/area", "cp/hue", "cp/alpha", "cp/hex", "cp/r", "cp/g", "cp/b", "cp/a",
					"cp/swatches/swatch-0", "cp/swatches/swatch-1", "cp/preview/origin", "cp/preview/current",
				} {
					if n, ok := f.Find(path); ok && n.NodeID() == id {
						order = append(order, strings.TrimPrefix(path, "cp/"))
					}
				}
			}
			want := "area hue alpha hex r g b a swatches/swatch-0 swatches/swatch-1 preview/origin"
			if mode == "disabled" {
				want = ""
			}
			if got := strings.Join(order, " "); got != want || (mode == "disabled" && len(f.FocusOrder()) != 0) {
				t.Errorf("focus order = %q, want %q", got, want)
			}
		})
	}
}

func TestColorPickerPrivateRedaction(t *testing.T) {
	build := func(private bool) *dev.Headless {
		picker := widgets.ColorPicker(core.RGBA(0x336699, 0.5)).ID("cp").Alpha(true).Label("secret-label").
			Swatches(widgets.ColorSwatch{Color: core.RGB(0x123456), Label: "secret-swatch"})
		if private {
			picker.Private()
		}
		return dev.NewHeadless(picker.Element(), dev.WithSize(420, 540), dev.WithVerifyIncremental(true))
	}
	secrets := []string{"#336699", "#123456", "secret-label", "secret-swatch", "210", "50%", "153"}
	public := build(false)
	defer public.Close()
	colorPickerVerify(t, public)
	if tree := public.SemanticTree().Redacted().String(); !strings.Contains(tree, "#336699") || !strings.Contains(tree, "secret-swatch") {
		t.Fatalf("public picker was redacted:\n%s", tree)
	}
	h := build(true)
	defer h.Close()
	colorPickerVerify(t, h)
	root, ok := h.SemanticTree().Redacted().Find("cp")
	if !ok {
		t.Fatal("redacted tree lost the picker shell")
	}
	seen := 0
	for n := range root.Descendants() {
		seen++
		if !n.Private() {
			t.Errorf("descendant %q did not inherit Private", n.ID())
		}
		for _, text := range []string{n.Label(), n.Value(), n.ValueText(), n.Description(), n.Placeholder()} {
			if text != "" {
				t.Errorf("descendant %q leaks %q", n.ID(), text)
			}
		}
		if _, _, ranged := n.Range(); ranged {
			t.Errorf("descendant %q leaks its range", n.ID())
		}
	}
	if seen < 11 {
		t.Fatalf("redacted tree kept only %d nodes", seen)
	}
	dump := h.SemanticTree().Redacted().String()
	for _, secret := range secrets {
		if strings.Contains(dump, secret) {
			t.Errorf("redacted tree leaks %q:\n%s", secret, dump)
		}
	}
	for _, path := range []string{"cp/area", "cp/hue", "cp/alpha", "cp/hex", "cp/r", "cp/a", "cp/swatches/swatch-0", "cp/preview/origin", "cp/preview/current"} {
		if info, err := dev.InspectPath(h, path); err != nil || !info.Private {
			t.Errorf("%s private=%v err=%v", path, info.Private, err)
		}
	}
}

func TestColorPickerParentQuantization(t *testing.T) {
	snap := func(next core.Color, levels float64) core.Color {
		rgb := next.Resolve(nil)
		round := func(v float32) float32 { return float32(math.Round(float64(v)*levels) / levels) }
		return (core.ResolvedColor{R: round(rgb.R), G: round(rgb.G), B: round(rgb.B), A: rgb.A}).Color()
	}
	for _, levels := range []float64{255, 15} {
		t.Run(strconv.Itoa(int(levels)+1)+" levels", func(t *testing.T) {
			f := newColorPickerFixture(t, core.HSV(200, 0.6, 0.7), nil)
			f.onChange = func(_ *core.Cx, next core.Color) { f.value.Set(snap(next, levels)) }
			f.send(t, core.PointerDown, "cp/area", 0.3, 0.2)
			f.Settle()
			for _, at := range [][2]float32{{0.15, 0.4}, {0.45, 0.35}, {0.7, 0.6}, {0.9, 0.1}} {
				f.send(t, core.PointerMove, "cp/area", at[0], at[1])
				f.Settle()
				if got, want := colorPickerText(t, f.Headless, "cp/hex"), f.value.Peek().Resolve(nil).HexAlphaString(); got != want {
					t.Fatalf("display %q does not follow the parent %q", got, want)
				}
			}
			f.send(t, core.PointerUp, "cp/area", 0.9, 0.1)
			colorPickerVerify(t, f.Headless)
			f.wantCounts(t, 5, 1)
			for i, request := range f.changes {
				if hue, _, _ := request.Resolve(nil).HSV(); math.Abs(float64(hue-200)) > 1e-2 {
					t.Fatalf("request %d hue drifted to %v under parent snapping", i, hue)
				}
			}
			if f.ends[0] != f.changes[4] || f.ends[0] == f.value.Peek() {
				t.Fatalf("End %v, want the exact request %v rather than the snapped value %v", f.ends[0], f.changes[4], f.value.Peek())
			}
		})
	}
	t.Run("distinct float requests in one RGB8 cell", func(t *testing.T) {
		f := newColorPickerFixture(t, core.HSV(200, 0.6, 0.7), nil)
		f.onChange = func(_ *core.Cx, next core.Color) { f.value.Set(snap(next, 255)) }
		f.send(t, core.PointerDown, "cp/area", 0.5, 0.5)
		f.Settle()
		f.send(t, core.PointerMove, "cp/area", 0.5002, 0.5)
		f.Settle()
		f.send(t, core.PointerMove, "cp/area", 0.5002, 0.5)
		f.Settle()
		f.wantCounts(t, 2, 0)
		first, second := f.changes[0].Resolve(nil), f.changes[1].Resolve(nil)
		if first == second || first.HexString() != second.HexString() {
			t.Fatalf("fixture requests %+v and %+v must differ inside one RGB8 cell", first, second)
		}
		f.send(t, core.PointerUp, "cp/area", 0.5002, 0.5)
		colorPickerVerify(t, f.Headless)
		f.wantCounts(t, 2, 1)
		if f.ends[0] != f.changes[1] {
			t.Fatalf("End %v, want %v", f.ends[0], f.changes[1])
		}
	})
}

func TestColorPickerGestureKeepsDownCallbacks(t *testing.T) {
	value, version := core.NewState(core.RGB(0xff0000)), core.NewState("first")
	var log []string
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		name := version.Get(cx)
		return widgets.ColorPicker(value.Get(cx)).ID("cp").
			OnChange(func(_ *core.Cx, next core.Color) { log = append(log, name+" change"); value.Set(next) }).
			OnChangeEnd(func(*core.Cx, core.Color) { log = append(log, name+" end") }).Element()
	}), dev.WithSize(400, 500), dev.WithVerifyIncremental(true))
	defer h.Close()
	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.2, 0.2)))
	version.Set("second")
	h.Settle()
	h.SendPointer(colorPickerEvent(core.PointerMove, colorPickerPoint(t, h, "cp/area", 0.4, 0.4)))
	h.Settle()
	h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.6, 0.6)))
	h.Settle()
	h.Press(core.KeyLeft)
	colorPickerVerify(t, h)
	want := "first change,first change,first change,first end,second change,second end"
	if got := strings.Join(log, ","); got != want {
		t.Fatalf("callbacks = %q, want %q", got, want)
	}
}

func TestColorPickerDownTextCallbackInvalidation(t *testing.T) {
	dark := core.DarkTheme()
	for _, source := range []string{"disabled", "theme"} {
		t.Run("deferred "+source, func(t *testing.T) {
			disabled := core.NewState(false)
			f := newColorPickerFixture(t, core.RGB(0xff0000), func(cx *core.Cx, picker *widgets.ColorPickerElement) {
				picker.Disabled(disabled.Get(cx))
			})
			f.onChange = func(_ *core.Cx, next core.Color) {
				f.value.Set(next)
				if len(f.changes) > 1 {
					return
				}
				if source == "disabled" {
					disabled.Set(true)
				} else {
					f.App().SetTheme(dark)
				}
			}
			colorPickerReplace(t, f.Headless, "cp/hex", "#00ff00")
			f.send(t, core.PointerDown, "cp/area", 0.5, 0.5)
			f.wantCounts(t, 2, 1)
			wantColorPickerHSVA(t, "Down candidate", f.changes[1], 120, 0.5, 0.5, 1)
			f.Settle()
			f.send(t, core.PointerMove, "cp/area", 0.7, 0.7)
			f.send(t, core.PointerUp, "cp/area", 0.7, 0.7)
			f.Settle()
			f.wantCounts(t, 2, 1)
			if source == "theme" {
				colorPickerVerify(t, f.Headless)
				return
			}
			if errs := f.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "invalid focus target") {
				t.Fatalf("errors = %v, want only the focus intent dropped by Disabled", errs)
			}
			if err := f.VerifyIncremental(); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("synchronous Disabled stops Down", func(t *testing.T) {
		disabled := core.NewState(false)
		f := newColorPickerFixture(t, core.RGB(0xff0000), func(cx *core.Cx, picker *widgets.ColorPickerElement) {
			picker.Disabled(disabled.Get(cx))
		})
		f.onChange = func(_ *core.Cx, next core.Color) {
			f.value.Set(next)
			disabled.Set(true)
			f.Frame()
		}
		colorPickerReplace(t, f.Headless, "cp/hex", "#00ff00")
		f.send(t, core.PointerDown, "cp/area", 0.5, 0.5)
		f.send(t, core.PointerUp, "cp/area", 0.7, 0.7)
		colorPickerVerify(t, f.Headless)
		f.wantCounts(t, 1, 1)
		if f.value.Peek() != core.RGB(0x00ff00) || f.FocusedNode().Valid() {
			t.Fatalf("value=%v focused=%v", f.value.Peek(), f.FocusedNode())
		}
	})
	t.Run("synchronous rebuild rejects capture", func(t *testing.T) {
		f := newColorPickerFixture(t, core.RGB(0xff0000), nil)
		rebuild := true
		f.onChange = func(_ *core.Cx, next core.Color) {
			f.value.Set(next)
			if rebuild {
				f.Frame()
			}
		}
		colorPickerReplace(t, f.Headless, "cp/hex", "#00ff00")
		area, _ := f.Find("cp/area")
		f.send(t, core.PointerDown, "cp/area", 0.5, 0.5)
		f.wantCounts(t, 1, 1)
		if f.changes[0] != core.RGB(0x00ff00) || f.FocusedNode() == area.NodeID() {
			t.Fatalf("failed capture: change=%v focused area=%v", f.changes[0], f.FocusedNode() == area.NodeID())
		}
		f.send(t, core.PointerMove, "cp/area", 0.7, 0.7)
		f.send(t, core.PointerUp, "cp/area", 0.7, 0.7)
		f.Settle()
		f.wantCounts(t, 1, 1)
		rebuild = false
		f.send(t, core.PointerDown, "cp/area", 0.5, 0.5)
		f.send(t, core.PointerUp, "cp/area", 0.5, 0.5)
		colorPickerVerify(t, f.Headless)
		f.wantCounts(t, 2, 2)
	})
}

func TestColorPickerEscapeInsideDialog(t *testing.T) {
	for _, tc := range []struct {
		name     string
		initial  core.Color
		arrange  func(*testing.T, *dev.Headless)
		consumed bool
		changes  int
	}{
		{name: "dirty draft", initial: core.RGB(0xff0000), consumed: true, arrange: func(t *testing.T, h *dev.Headless) {
			t.Helper()
			colorPickerReplace(t, h, "cp/hex", "#00ff00")
		}},
		{name: "clean draft", initial: core.RGB(0xff0000), arrange: func(t *testing.T, h *dev.Headless) {
			t.Helper()
			colorPickerFocus(t, h, "cp/hex")
		}},
		{name: "published drag", initial: core.RGB(0xff0000), consumed: true, changes: 2, arrange: func(t *testing.T, h *dev.Headless) {
			t.Helper()
			h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.5, 0.5)))
			h.Settle()
		}},
		{name: "unpublished drag", initial: core.RGB(0x000000), arrange: func(t *testing.T, h *dev.Headless) {
			t.Helper()
			h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.8, 1)))
			h.Settle()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value, open := core.NewState(tc.initial), core.NewState(true)
			changes, ends, dismissed := 0, 0, 0
			h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
				picker := widgets.ColorPicker(value.Get(cx)).ID("cp").
					OnChange(func(_ *core.Cx, next core.Color) { changes++; value.Set(next) }).
					OnChangeEnd(func(*core.Cx, core.Color) { ends++ }).Element()
				return widgets.Dialog().Open(open.Get(cx)).Content(picker).DismissOnEscape(true).
					OnDismiss(func(*core.Cx) { dismissed++; open.Set(false) }).Element()
			}), dev.WithSize(700, 800), dev.WithVerifyIncremental(true))
			defer h.Close()
			h.Settle()
			tc.arrange(t, h)
			h.Press(core.KeyEscape)
			h.Settle()
			if tc.consumed {
				if dismissed != 0 || value.Peek() != tc.initial {
					t.Fatalf("first Escape dismissed=%d value=%v", dismissed, value.Peek())
				}
				if got := colorPickerText(t, h, "cp/hex"); got != "#ff0000" {
					t.Fatalf("Escape left draft %q", got)
				}
				h.Press(core.KeyEscape)
			}
			colorPickerVerify(t, h)
			if dismissed != 1 || changes != tc.changes || ends != 0 {
				t.Fatalf("dismissed=%d changes=%d ends=%d, want 1, %d and 0", dismissed, changes, ends, tc.changes)
			}
		})
	}
}

func TestColorPickerNearGrayMatrix(t *testing.T) {
	for _, tc := range []struct{ h, s, hue, saturation float32 }{
		{30, 3e-7, 24, 2.98023224e-7},
		{136.16136, 1.2e-7, 150, 1.1920929e-7},
		{180, 1e-8, 210, 0},
	} {
		t.Run(strconv.FormatFloat(float64(tc.s), 'g', -1, 32), func(t *testing.T) {
			near := core.HSV(tc.h, tc.s, 1)
			_, s, v := near.Resolve(nil).HSV()
			if s != tc.saturation || v != 1 {
				t.Fatalf("numeric fixture S=%v V=%v", s, v)
			}
			f := newColorPickerFixture(t, core.RGB(0x336699), nil)
			f.Settle()
			f.value.Set(near)
			for range 3 {
				f.tick.Set(f.tick.Peek() + 1)
				colorPickerVerify(t, f.Headless)
				if got := f.hue(t); math.Abs(got-float64(tc.hue)) > 1e-3 {
					t.Fatalf("near-gray hue = %v, want %v", got, tc.hue)
				}
			}
			f.wantCounts(t, 0, 0)
			f.send(t, core.PointerDown, "cp/area", 1, 0)
			f.send(t, core.PointerUp, "cp/area", 1, 0)
			colorPickerVerify(t, f.Headless)
			f.wantCounts(t, 1, 1)
			wantColorPickerHSVA(t, "drag from near gray", f.changes[0], tc.hue, 1, 1, 1)
		})
	}
	t.Run("RGB8 round trip", func(t *testing.T) {
		f := newColorPickerFixture(t, core.HSV(214.2505035, 0.4539895356, 0.4790509641), nil)
		f.onChange = func(_ *core.Cx, next core.Color) {
			quantized, err := core.ParseHex(next.Resolve(nil).HexString())
			if err != nil {
				t.Errorf("quantize %v: %v", next, err)
			}
			f.value.Set(quantized)
		}
		f.Settle()
		if got := colorPickerText(t, f.Headless, "cp/hex"); got != "#435a7aff" {
			t.Fatalf("canonical = %q", got)
		}
		f.send(t, core.PointerDown, "cp/hue", 0.6, 0.5)
		f.Settle()
		f.wantCounts(t, 1, 0)
		for range 3 {
			f.send(t, core.PointerMove, "cp/hue", 0.6, 0.5)
			f.Settle()
		}
		f.send(t, core.PointerUp, "cp/hue", 0.6, 0.5)
		colorPickerVerify(t, f.Headless)
		if len(f.ends) != 1 || f.ends[0] != f.changes[len(f.changes)-1] || f.ends[0] == f.value.Peek() {
			t.Fatalf("End %v must be the last exact request %v, not the quantized %v", f.ends, f.changes, f.value.Peek())
		}
		settled := len(f.changes)
		for range 3 {
			f.tick.Set(f.tick.Peek() + 1)
			f.Settle()
		}
		f.wantCounts(t, settled, 1)
	})
}

func TestColorPickerStableRebuildKeepsText(t *testing.T) {
	fields := []string{"cp/hex", "cp/r", "cp/g", "cp/b", "cp/a"}
	t.Run("same key", func(t *testing.T) {
		f := newColorPickerFixture(t, core.RGB(0x336699), nil)
		for _, path := range fields {
			colorPickerReplace(t, f.Headless, path, "123")
			f.SelectText(1, 2)
			_, caret, anchor, _ := f.FieldTextPath(path)
			for range 3 {
				f.tick.Set(f.tick.Peek() + 1)
				f.Settle()
			}
			if text, nextCaret, nextAnchor, _ := f.FieldTextPath(path); text != "123" || caret == anchor || nextCaret != caret || nextAnchor != anchor {
				t.Fatalf("%s: text=%q selection=%d..%d, want 123 and %d..%d", path, text, nextAnchor, nextCaret, anchor, caret)
			}
			f.Press(core.KeyEscape)
			f.Settle()
		}
		colorPickerVerify(t, f.Headless)
		f.wantCounts(t, 0, 0)
	})
	for _, mode := range []string{"disabled", "readonly"} {
		t.Run(mode, func(t *testing.T) {
			blocked := core.NewState(false)
			f := newColorPickerFixture(t, core.RGB(0x336699), func(cx *core.Cx, picker *widgets.ColorPickerElement) {
				on := blocked.Get(cx)
				picker.Disabled(on && mode == "disabled").ReadOnly(on && mode == "readonly")
			})
			for _, path := range fields {
				canonical := colorPickerText(t, f.Headless, path)
				colorPickerReplace(t, f.Headless, path, "12")
				blocked.Set(true)
				f.Settle()
				if got := colorPickerText(t, f.Headless, path); got != canonical {
					t.Fatalf("%s entering %s kept draft %q, want %q", path, mode, got, canonical)
				}
				if mode == "readonly" {
					colorPickerFocus(t, f.Headless, path)
					arrow := core.KeyRight
					if _, caret, _, _ := f.FieldTextPath(path); caret > 0 {
						arrow = core.KeyLeft
					}
					f.Press(arrow, core.ModifierShift)
				}
				text, caret, anchor, _ := f.FieldTextPath(path)
				if mode == "readonly" && caret == anchor {
					t.Fatalf("%s read-only selection was not created", path)
				}
				for range 3 {
					f.tick.Set(f.tick.Peek() + 1)
					f.Settle()
				}
				if nextText, nextCaret, nextAnchor, _ := f.FieldTextPath(path); nextText != text || nextCaret != caret || nextAnchor != anchor {
					t.Fatalf("%s: %q %d..%d, want %q %d..%d", path, nextText, nextAnchor, nextCaret, text, anchor, caret)
				}
				blocked.Set(false)
				f.Settle()
			}
			colorPickerVerify(t, f.Headless)
			f.wantCounts(t, 0, 0)
		})
	}
}

func TestColorPickerIMEChannelFields(t *testing.T) {
	for channel, path := range []string{"cp/r", "cp/g", "cp/b", "cp/a"} {
		compose := func(t *testing.T, f *colorPickerFixture) {
			t.Helper()
			colorPickerFocus(t, f.Headless, path)
			f.SelectText(0, len(colorPickerText(t, f.Headless, path)))
			f.SendPreedit("12", 2)
			f.Settle()
			if state, ok := f.IMEState(); !ok || state.Preedit != "12" {
				t.Fatalf("composition fixture = %+v ok=%v", state, ok)
			}
		}
		for _, commit := range []bool{true, false} {
			t.Run(path+"/Down commit="+strconv.FormatBool(commit), func(t *testing.T) {
				f := newColorPickerFixture(t, core.RGBA(0x336699, 0.8), nil)
				f.SetCommitCompositionOnBlur(commit)
				compose(t, f)
				f.send(t, core.PointerDown, "cp/hue", 0.5, 0.5)
				f.Settle()
				if !commit {
					f.wantCounts(t, 1, 0)
				} else {
					f.wantCounts(t, 2, 1)
					rgb := f.changes[0].Resolve(nil)
					if got := [4]float32{rgb.R, rgb.G, rgb.B, rgb.A}[channel]; got != float32(12)/255 || f.ends[0] != f.changes[0] {
						t.Fatalf("committed channel = %v, want 12/255; End %v", got, f.ends[0])
					}
				}
				f.send(t, core.PointerCancel, "cp/hue", 0.5, 0.5)
				colorPickerVerify(t, f.Headless)
			})
		}
		for _, leave := range []string{"blur", "readonly", "disabled"} {
			t.Run(path+"/late "+leave, func(t *testing.T) {
				blocked := core.NewState(false)
				f := newColorPickerFixture(t, core.RGBA(0x336699, 0.8), func(cx *core.Cx, picker *widgets.ColorPickerElement) {
					on := blocked.Get(cx)
					picker.ReadOnly(on && leave == "readonly").Disabled(on && leave == "disabled")
				})
				canonical := colorPickerText(t, f.Headless, path)
				initial := f.value.Peek()
				compose(t, f)
				if f.PerformAction(path, "set_value", "7") || f.PerformAction(path, "increment", "") {
					t.Fatal("semantic edit bypassed the active composition")
				}
				if leave == "blur" {
					colorPickerFocus(t, f.Headless, "cp/hex")
				} else {
					blocked.Set(true)
					if leave == "readonly" {
						f.Frame()
						colorPickerFocus(t, f.Headless, "cp/hex")
					}
				}
				f.Settle()
				f.wantCounts(t, 0, 0)
				if got := colorPickerText(t, f.Headless, path); got != canonical || f.value.Peek() != initial {
					t.Fatalf("late composition left %q and %v, want %q", got, f.value.Peek(), canonical)
				}
				colorPickerVerify(t, f.Headless)
			})
		}
	}
}

// colorPickerPixels samples the physical pixels of one picker region.
type colorPickerPixels struct {
	img    *image.RGBA
	bounds core.Rect
	scale  float32
}

func newColorPickerPixels(t *testing.T, h *dev.Headless, path string, scale float32) colorPickerPixels {
	t.Helper()
	h.Settle()
	img, err := h.Screenshot()
	if err != nil {
		t.Fatalf("screenshot: %v", err)
	}
	info, err := dev.InspectPath(h, path)
	if err != nil {
		t.Fatalf("inspect %s: %v", path, err)
	}
	return colorPickerPixels{img: img, bounds: info.Bounds, scale: scale}
}

func (p colorPickerPixels) size() (int, int) {
	return int(math.Ceil(float64(p.bounds.Width * p.scale))), int(math.Ceil(float64(p.bounds.Height * p.scale)))
}

func (p colorPickerPixels) want(t *testing.T, name string, x, y int, want core.ResolvedColor, tolerance float64) {
	t.Helper()
	got := p.img.RGBAAt(int(p.bounds.X*p.scale)+x, int(p.bounds.Y*p.scale)+y)
	for i, pair := range [][2]float64{{float64(got.R), float64(want.R) * 255}, {float64(got.G), float64(want.G) * 255}, {float64(got.B), float64(want.B) * 255}} {
		if math.Abs(pair[0]-pair[1]) > tolerance {
			t.Errorf("%s at %d,%d channel %d: pixel %v, want %+v", name, x, y, i, got, want)
			return
		}
	}
}

func TestColorPickerTexturePixels(t *testing.T) {
	base := core.HSVA(60, 0.5, 0.5, 0.5)
	for _, width := range []float32{256, 256.5} {
		for _, rtl := range []bool{false, true} {
			name := strconv.Itoa(int(width*2)) + " physical"
			direction := core.LayoutDirectionLeftToRight
			if rtl {
				name += " RTL"
				direction = core.LayoutDirectionRightToLeft
			}
			t.Run(name, func(t *testing.T) {
				f := newColorPickerFixture(t, base, func(_ *core.Cx, picker *widgets.ColorPickerElement) {
					picker.Style(core.NewStyle().Width(width).Build())
				}, dev.WithScale(2), dev.WithDirection(direction))
				area := newColorPickerPixels(t, f.Headless, "cp/area", 2)
				w, h := area.size()
				area.want(t, "SV top left", 1, 1, core.RGB(0xffffff).Resolve(nil), 8)
				area.want(t, "SV top right", w-3, 1, core.HSV(60, 1, 1).Resolve(nil), 8)
				area.want(t, "SV bottom left", 1, h-2, core.RGB(0x000000).Resolve(nil), 8)
				area.want(t, "SV bottom right", w-3, h-2, core.RGB(0x000000).Resolve(nil), 8)

				hue := newColorPickerPixels(t, f.Headless, "cp/hue", 2)
				w, h = hue.size()
				for _, degrees := range []float32{0, 120, 180, 240, 300, 360} {
					x := int(degrees / 360 * float32(w-3))
					if rtl {
						x = w - 3 - x
					}
					hue.want(t, "Hue "+strconv.Itoa(int(degrees)), x, h/2, core.HSV(degrees, 1, 1).Resolve(nil), 10)
				}

				alpha := newColorPickerPixels(t, f.Headless, "cp/alpha", 2)
				w, _ = alpha.size()
				textureW := min(512, w)
				rgb := base.Resolve(nil)
				for _, x := range []int{4, 12, 20, 100, 124, 380, 396, 492, 500} {
					for _, y := range []int{4, 12} {
						at := x
						if rtl {
							at = textureW - 1 - x
						}
						opacity := float32(at) / float32(textureW-1)
						checker := float32(0.8)
						if (x/8+y/8)%2 == 0 {
							checker = 0.55
						}
						alpha.want(t, "Alpha", x*w/textureW, y, core.ResolvedColor{
							R: rgb.R*opacity + checker*(1-opacity),
							G: rgb.G*opacity + checker*(1-opacity),
							B: rgb.B*opacity + checker*(1-opacity),
						}, 3)
					}
				}
				colorPickerVerify(t, f.Headless)
			})
		}
	}
	t.Run("hue wrap shares one texture", func(t *testing.T) {
		f := newColorPickerFixture(t, core.RGB(0xff0000), nil)
		sample := func() []uint8 {
			area := newColorPickerPixels(t, f.Headless, "cp/area", 1)
			rect := image.Rect(int(area.bounds.X), int(area.bounds.Y), int(area.bounds.X+area.bounds.Width), int(area.bounds.Y+area.bounds.Height))
			var pixels []uint8
			for y := rect.Min.Y; y < rect.Max.Y; y++ {
				pixels = append(pixels, area.img.Pix[area.img.PixOffset(rect.Min.X, y):area.img.PixOffset(rect.Max.X, y)]...)
			}
			return pixels
		}
		zero := sample()
		for _, hue := range []string{"360", "359.95"} {
			if !f.PerformAction("cp/hue", "set_value", hue) {
				t.Fatalf("hue %s rejected", hue)
			}
			if !slices.Equal(sample(), zero) {
				t.Fatalf("hue %s repainted SV differently from hue 0", hue)
			}
		}
		if !f.PerformAction("cp/hue", "set_value", "180") || slices.Equal(sample(), zero) {
			t.Fatal("distinct hue did not repaint SV")
		}
		colorPickerVerify(t, f.Headless)
	})
}

func TestColorPickerTextureUnlocksAfterTermination(t *testing.T) {
	green, blue := core.HSV(120, 1, 1).Resolve(nil), core.HSV(240, 1, 1).Resolve(nil)
	for _, tc := range []struct {
		name string
		end  func(*testing.T, *colorPickerFixture)
	}{
		{"up", func(t *testing.T, f *colorPickerFixture) {
			t.Helper()
			f.send(t, core.PointerUp, "cp/area", 0.3, 0.3)
		}},
		{"cancel", func(t *testing.T, f *colorPickerFixture) {
			t.Helper()
			f.send(t, core.PointerCancel, "cp/area", 0.3, 0.3)
		}},
		{"escape", func(_ *testing.T, f *colorPickerFixture) { f.Press(core.KeyEscape) }},
		{"blur", func(t *testing.T, f *colorPickerFixture) {
			t.Helper()
			colorPickerFocus(t, f.Headless, "cp/hue")
		}},
		{"lost", func(_ *testing.T, f *colorPickerFixture) {
			f.SetWindowActive(false)
			f.Settle()
			f.SetWindowActive(true)
		}},
		{"theme", func(_ *testing.T, f *colorPickerFixture) { f.App().SetTheme(core.DarkTheme()) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newColorPickerFixture(t, core.HSV(120, 0.5, 0.5), nil)
			f.onChange = func(_ *core.Cx, _ core.Color) { f.value.Set(core.HSV(240, 0.5, 0.5)) }
			f.send(t, core.PointerDown, "cp/area", 0.3, 0.3)
			locked := newColorPickerPixels(t, f.Headless, "cp/area", 1)
			w, _ := locked.size()
			locked.want(t, "locked SV", w-2, 1, green, 12)
			tc.end(t, f)
			newColorPickerPixels(t, f.Headless, "cp/area", 1).want(t, "unlocked SV", w-2, 1, blue, 12)
			colorPickerVerify(t, f.Headless)
		})
	}
}

// colorPickerRunaway hosts an Effect that exceeds the flush depth on demand.
type colorPickerRunaway struct{}

func (colorPickerRunaway) Build(*core.Cx) core.Element { return nil }

func TestColorPickerEscapeAfterDroppedEffect(t *testing.T) {
	value, spin := core.NewState(core.RGB(0xff0000)), core.NewState(0)
	runs, lastRun, changes, ends := 0, 0, 0, 0
	var h *dev.Headless
	h = dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return core.Row(
			widgets.ColorPicker(value.Get(cx)).ID("cp").
				OnChange(func(_ *core.Cx, next core.Color) { changes++; value.Set(next) }).
				OnChangeEnd(func(*core.Cx, core.Color) { ends++ }).Element(),
			core.MountWith(0, func(ic *core.InitContext, _ core.ReadSource[int]) colorPickerRunaway {
				core.Effect(ic, func(cx *core.Cx) func() {
					turn := spin.Get(cx)
					if turn == 0 {
						return nil
					}
					runs++
					if runs == lastRun {
						h.App().SetTheme(core.DarkTheme())
					}
					spin.Set(turn + 1)
					return nil
				})
				return colorPickerRunaway{}
			}),
		)
	}), dev.WithSize(450, 500))
	defer h.Close()
	h.Settle()
	spin.Set(1)
	h.Settle()
	lastRun, runs = runs, 0
	h.SendPointer(colorPickerEvent(core.PointerDown, colorPickerPoint(t, h, "cp/area", 0.5, 0.5)))
	h.Settle()
	dragged := value.Peek()
	spin.Set(spin.Peek() + 1)
	h.Press(core.KeyEscape)
	h.Settle()
	h.SendPointer(colorPickerEvent(core.PointerUp, colorPickerPoint(t, h, "cp/area", 0.7, 0.7)))
	h.Settle()
	if runs != lastRun || *h.App().Theme() != *core.DarkTheme() || len(h.Errors()) != 2 {
		t.Fatalf("fixture runs=%d want=%d errors=%v", runs, lastRun, h.Errors())
	}
	if changes != 1 || ends != 0 || value.Peek() != dragged {
		t.Fatalf("stale-theme Escape changes=%d ends=%d value=%v, want silent cancel at %v", changes, ends, value.Peek(), dragged)
	}
}

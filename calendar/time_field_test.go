package calendar_test

import (
	"runtime"
	"testing"

	"github.com/linuxsong/ambi/calendar"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func modKeyForOS() core.Modifiers {
	if runtime.GOOS == "darwin" {
		return core.ModifierCommand
	}
	return core.ModifierControl
}

func focusByID(t *testing.T, h *dev.Headless, id string) {
	t.Helper()
	sn, ok := h.Find(id)
	if !ok {
		t.Fatalf("node %q not found", id)
	}
	h.Focus(sn.NodeID())
	h.Settle()
}

func TestTimeField24hTypingNavigationAndErase(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.TimeOfDay{})
	var changes []calendar.TimeOfDay
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				calendar.TimeField(val.Get(cx)).
					ID("tf").
					Label("Meeting time").
					HourCycle(core.HourCycle24).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) {
						changes = append(changes, next)
						val.Set(next)
					}).
					Element(),
				core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(20).Height(20).Build()),
			)
		}),
		dev.WithSize(280, 120),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	h.Settle()
	root, ok := h.Find("tf")
	if !ok || root.Role() != core.RoleTimeField || root.Label() != "Meeting time" || root.Value() != "" {
		t.Fatalf("initial root sem = %v (ok=%v)", root, ok)
	}

	// Typing "14" auto-advances to minute; typing "35" commits 14:35:00.
	focusByID(t, h, "tf/hour")
	h.Type("1")
	if txt, _, _, ok := h.FieldTextPath("tf/hour"); !ok || txt != "01" {
		t.Fatalf("after typing '1': hour=%q ok=%v", txt, ok)
	}
	// Reject invalid non-digit input.
	h.Type("a")
	if txt, _, _, ok := h.FieldTextPath("tf/hour"); !ok || txt != "01" {
		t.Fatalf("after invalid 'a': hour=%q ok=%v", txt, ok)
	}
	h.Type("4")
	h.Settle()
	minNode, _ := h.Find("tf/minute")
	if h.FocusedNode() != minNode.NodeID() {
		t.Fatalf("expected auto-advance to minute segment, focused=%v want=%v", h.FocusedNode(), minNode.NodeID())
	}
	h.Type("35")
	h.Settle()
	if got := val.Peek().String(); got != "14:35:00" {
		t.Fatalf("committed time = %q, want 14:35:00", got)
	}
	root, _ = h.Find("tf")
	if root.Value() != "14:35" || root.ValueText() == "" {
		t.Fatalf("root value=%q valueText=%q", root.Value(), root.ValueText())
	}

	// ArrowUp/Down wraps within segment without carrying.
	focusByID(t, h, "tf/hour")
	h.Press(core.KeyUp)
	h.Settle()
	if got := val.Peek().String(); got != "15:35:00" {
		t.Fatalf("after Up: %q, want 15:35:00", got)
	}
	// Backspace trims last digit ("15" -> "1") and keeps typing active for next digit ("9" -> "19").
	h.Press(core.KeyBackspace)
	h.Settle()
	if got := val.Peek().String(); got != "01:35:00" {
		t.Fatalf("after Backspace: %q, want 01:35:00", got)
	}
	h.Type("9")
	h.Settle()
	if got := val.Peek().String(); got != "19:35:00" {
		t.Fatalf("after extending erased prefix: %q, want 19:35:00", got)
	}

	// Left/Right move between segments; Delete clears segment and marks partial draft invalid on blur.
	focusByID(t, h, "tf/minute")
	h.Press(core.KeyLeft)
	h.Settle()
	hourNode, _ := h.Find("tf/hour")
	if h.FocusedNode() != hourNode.NodeID() {
		t.Fatalf("expected Left to focus hour")
	}
	h.Press(core.KeyRight)
	h.Settle()
	if h.FocusedNode() != minNode.NodeID() {
		t.Fatalf("expected Right to focus minute")
	}
	h.Press(core.KeyDelete)
	h.Settle()
	// Moving to another segment inside the same field must not mark invalid.
	focusByID(t, h, "tf/hour")
	root, _ = h.Find("tf")
	if root.Invalid() {
		t.Fatal("internal segment move must not mark field invalid")
	}
	// Leaving the field with a partial draft marks invalid.
	focusByID(t, h, "outside")
	root, _ = h.Find("tf")
	if !root.Invalid() {
		t.Fatal("blur with partial draft must mark field invalid")
	}
	// Clearing the remaining segment commits empty TimeOfDay{}.
	focusByID(t, h, "tf/hour")
	h.Press(core.KeyDelete)
	h.Settle()
	if !val.Peek().IsZero() {
		t.Fatalf("expected cleared value, got %q", val.Peek().String())
	}
	// Pressing Backspace on an empty minute segment moves back to hour.
	focusByID(t, h, "tf/minute")
	h.Press(core.KeyBackspace)
	h.Settle()
	if h.FocusedNode() != hourNode.NodeID() {
		t.Fatalf("expected Backspace on empty minute to move focus to hour")
	}
	if len(changes) == 0 {
		t.Fatal("expected OnChange callbacks to fire")
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestTimeFieldTypingSameTextAndEnterCommit(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.TimeOf(2, 5, 0))
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.TimeField(val.Get(cx)).
				ID("tf").
				HourCycle(core.HourCycle24).
				OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
				Element()
		}),
		dev.WithSize(260, 100),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	h.Settle()
	focusByID(t, h, "tf/hour")
	// Type '2' then press Enter to commit incomplete 2-digit draft explicitly.
	h.Type("2")
	h.Press(core.KeyEnter)
	h.Settle()
	if got := val.Peek().String(); got != "02:05:00" {
		t.Fatalf("after Enter commit: %q, want 02:05:00", got)
	}
	// Repeating same text with selected range exercises OnSelectionChange fallback.
	mod := modKeyForOS()
	h.Press("a", mod)
	h.Type("2")
	h.Press(core.KeyEnter)
	h.Settle()
	if got := val.Peek().String(); got != "02:05:00" {
		t.Fatalf("after repeated digit: %q, want 02:05:00", got)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestTimeField12hLocaleConversionAndPeriod(t *testing.T) {
	t.Parallel()

	cycle := core.NewState(core.HourCycle24)
	val := core.NewState(calendar.TimeOf(14, 30, 0))
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.TimeField(val.Get(cx)).
				ID("tf").
				Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
				HourCycle(cycle.Get(cx)).
				OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
				Element()
		}),
		dev.WithSize(320, 120),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	h.Settle()
	if txt, _, _, ok := h.FieldTextPath("tf/hour"); !ok || txt != "14" {
		t.Fatalf("24h hour = %q ok=%v, want 14", txt, ok)
	}

	// Switch 24h -> 12h: CLDR en-US uses single-digit "h", so 14:30 becomes "2":30 PM.
	cycle.Set(core.HourCycle12)
	h.Settle()
	if txt, _, _, ok := h.FieldTextPath("tf/hour"); !ok || txt != "2" {
		t.Fatalf("12h hour = %q ok=%v, want 2", txt, ok)
	}
	if txt, _, _, ok := h.FieldTextPath("tf/dayPeriod"); !ok || txt != "PM" {
		t.Fatalf("12h period = %q ok=%v, want PM", txt, ok)
	}
	// Replace single-digit "2" with identical "2": exercises OnSelectionChange fallback and auto-advances.
	focusByID(t, h, "tf/hour")
	h.Press("a", modKeyForOS())
	h.Type("2")
	h.Settle()
	if got := val.Peek().String(); got != "14:30:00" {
		t.Fatalf("after same-text digit '2': %q, want 14:30:00", got)
	}

	// Type 'a' in dayPeriod to switch PM -> AM (02:30:00).
	focusByID(t, h, "tf/dayPeriod")
	h.Type("a")
	h.Settle()
	if got := val.Peek().String(); got != "02:30:00" {
		t.Fatalf("after typing 'a': %q, want 02:30:00", got)
	}
	// Step dayPeriod with Down wraps AM -> PM (14:30:00).
	h.Press(core.KeyDown)
	h.Settle()
	if got := val.Peek().String(); got != "14:30:00" {
		t.Fatalf("after Down on period: %q, want 14:30:00", got)
	}

	// Switch back 12h -> 24h: PM hour stays 14.
	cycle.Set(core.HourCycle24)
	h.Settle()
	if txt, _, _, ok := h.FieldTextPath("tf/hour"); !ok || txt != "14" {
		t.Fatalf("converted back 24h hour = %q ok=%v, want 14", txt, ok)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestTimeFieldShowSecondsMinMaxPasteAndSemantics(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.TimeOf(9, 15, 30))
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.TimeField(val.Get(cx)).
				ID("tf").
				ShowSeconds(true).
				HourCycle(core.HourCycle24).
				Min(calendar.TimeOf(8, 0, 0)).
				Max(calendar.TimeOf(18, 0, 0)).
				OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
				Element()
		}),
		dev.WithSize(320, 120),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	h.Settle()
	root, _ := h.Find("tf")
	if root.Value() != "09:15:30" {
		t.Fatalf("wire value = %q, want 09:15:30", root.Value())
	}

	// Reject wrong precision, out-of-range, and malformed wire values.
	h.PerformAction("tf", "set_value", "10:00")
	h.Settle()
	if val.Peek().String() != "09:15:30" {
		t.Fatalf("wrong precision set_value changed value to %q", val.Peek().String())
	}
	h.PerformAction("tf", "set_value", "20:00:00")
	h.Settle()
	if val.Peek().String() != "09:15:30" {
		t.Fatalf("out-of-range set_value changed value to %q", val.Peek().String())
	}
	h.PerformAction("tf", "set_value", "11:22:33")
	h.Settle()
	if val.Peek().String() != "11:22:33" {
		t.Fatalf("valid set_value got %q, want 11:22:33", val.Peek().String())
	}

	// Segment increment/decrement and set_value.
	h.PerformAction("tf/second", "increment", "")
	h.Settle()
	if val.Peek().String() != "11:22:34" {
		t.Fatalf("after second increment: %q, want 11:22:34", val.Peek().String())
	}
	h.PerformAction("tf/second", "decrement", "")
	h.Settle()
	if val.Peek().String() != "11:22:33" {
		t.Fatalf("after second decrement: %q, want 11:22:33", val.Peek().String())
	}
	h.PerformAction("tf/minute", "set_value", "45")
	h.Settle()
	if val.Peek().String() != "11:45:33" {
		t.Fatalf("after minute set_value: %q, want 11:45:33", val.Peek().String())
	}

	// Paste valid ISO time via Mod+V and reject invalid / out-of-range paste.
	mod := modKeyForOS()
	focusByID(t, h, "tf/hour")
	if err := h.SetClipboardText("16:05:12"); err != nil {
		t.Fatal(err)
	}
	h.SendKey(core.KeyEvent{Key: "v", Modifiers: mod})
	h.Settle()
	if val.Peek().String() != "16:05:12" {
		t.Fatalf("after ISO paste: %q, want 16:05:12", val.Peek().String())
	}
	if err := h.SetClipboardText("23:00:00"); err != nil {
		t.Fatal(err)
	}
	h.SendKey(core.KeyEvent{Key: "v", Modifiers: mod})
	h.Settle()
	if val.Peek().String() != "16:05:12" {
		t.Fatalf("out-of-range paste mutated value to %q", val.Peek().String())
	}
	if err := h.SetClipboardText("not-a-time"); err != nil {
		t.Fatal(err)
	}
	h.SendKey(core.KeyEvent{Key: "v", Modifiers: mod})
	h.Settle()
	if val.Peek().String() != "16:05:12" {
		t.Fatalf("malformed paste mutated value to %q", val.Peek().String())
	}

	// Clear via wire set_value("").
	h.PerformAction("tf", "set_value", "")
	h.Settle()
	if !val.Peek().IsZero() {
		t.Fatalf("expected zero value after clear, got %q", val.Peek().String())
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestTimeFieldReadOnlyDisabledPrivateRTLAndIdentity(t *testing.T) {
	t.Parallel()

	ref := core.NewRef()
	gk := core.NewGlobalKey()
	h := dev.NewHeadless(
		core.Column(
			calendar.TimeField(calendar.TimeOf(8, 30, 0)).
				ID("ro").
				ReadOnly(true).
				HourCycle(core.HourCycle24).
				Element(),
			calendar.TimeField(calendar.TimeOf(8, 30, 0)).
				ID("dis").
				Disabled(true).
				HourCycle(core.HourCycle24).
				Element(),
			calendar.TimeField(calendar.TimeOf(8, 30, 0)).
				ID("priv").
				Private().
				Invalid(true).
				Ref(ref).
				Key("priv-key").
				GlobalKey(gk).
				ScopeID("priv-scope").
				Style(core.NewStyle().PaddingX(6).Build()).
				Paint(core.PaintBindings{}).
				HourCycle(core.HourCycle24).
				Element(),
			// Two anonymous fields must coexist with zero duplicate ID errors.
			calendar.TimeField(calendar.TimeOf(1, 0, 0)).HourCycle(core.HourCycle24).Element(),
			calendar.TimeField(calendar.TimeOf(2, 0, 0)).HourCycle(core.HourCycle24).Element(),
		),
		dev.WithSize(360, 260),
		dev.WithDirection(core.LayoutDirectionRightToLeft),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	h.Settle()
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	ro, _ := h.Find("ro")
	if !ro.ReadOnly() || ro.HasAction("set_value") {
		t.Fatalf("readonly sem mismatch: readOnly=%v hasSet=%v", ro.ReadOnly(), ro.HasAction("set_value"))
	}
	dis, _ := h.Find("dis")
	if !dis.Disabled() {
		t.Fatal("disabled field must expose Disabled=true")
	}
	priv, ok := h.Find("priv-scope/priv")
	if !ok || !priv.Private() || !priv.Invalid() {
		t.Fatalf("private/invalid sem mismatch: ok=%v private=%v invalid=%v", ok, priv.Private(), priv.Invalid())
	}
	// Under RTL, Left advances from hour to minute and Right returns to hour.
	focusByID(t, h, "priv-scope/priv/hour")
	h.Press(core.KeyLeft)
	h.Settle()
	minNode, _ := h.Find("priv-scope/priv/minute")
	if h.FocusedNode() != minNode.NodeID() {
		t.Fatal("RTL Left should advance from hour to minute")
	}
	h.Press(core.KeyRight)
	h.Settle()
	hourNode, _ := h.Find("priv-scope/priv/hour")
	if h.FocusedNode() != hourNode.NodeID() {
		t.Fatal("RTL Right should move back from minute to hour")
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestTimeFieldNilReceiverSafetyAndLocalizedPaste(t *testing.T) {
	t.Parallel()

	var nilField *calendar.TimeFieldElement
	if nilField.OnChange(nil) != nil ||
		nilField.ShowSeconds(true) != nil ||
		nilField.HourCycle(core.HourCycle12) != nil ||
		nilField.Min(calendar.TimeOfDay{}) != nil ||
		nilField.Max(calendar.TimeOfDay{}) != nil ||
		nilField.Locale(core.Locale{}) != nil ||
		nilField.Label("x") != nil ||
		nilField.ReadOnly(true) != nil ||
		nilField.Disabled(true) != nil ||
		nilField.Invalid(true) != nil ||
		nilField.Style() != nil ||
		nilField.Paint(core.PaintBindings{}) != nil ||
		nilField.Ref(nil) != nil ||
		nilField.Private() != nil ||
		nilField.ID("x") != nil ||
		nilField.ScopeID("x") != nil ||
		nilField.Key("x") != nil ||
		nilField.GlobalKey(core.GlobalKey{}) != nil ||
		nilField.Element() != nil {
		t.Fatal("nil *TimeFieldElement methods must be nil-safe")
	}

	val := core.NewState(calendar.TimeOf(1, 0, 0))
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.TimeField(val.Get(cx)).
				ID("tf").
				Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
				HourCycle(core.HourCycle12).
				OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
				Element()
		}),
		dev.WithSize(320, 120),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	h.Settle()
	// Paste localized 12h text containing bidi marks and NNBSP.
	focusByID(t, h, "tf/hour")
	if err := h.SetClipboardText("\u200e09:45\u202fPM\u200f"); err != nil {
		t.Fatal(err)
	}
	h.SendKey(core.KeyEvent{Key: "v", Modifiers: modKeyForOS()})
	h.Settle()
	if got := val.Peek().String(); got != "21:45:00" {
		t.Fatalf("after localized paste: %q, want 21:45:00", got)
	}
	// Editing a value initialized with seconds when ShowSeconds is false zeroes seconds.
	val.Set(calendar.TimeOf(10, 20, 45))
	h.Settle()
	h.PerformAction("tf/minute", "increment", "")
	h.Settle()
	if got := val.Peek().String(); got != "10:21:00" {
		t.Fatalf("seconds not zeroed on edit: %q, want 10:21:00", got)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

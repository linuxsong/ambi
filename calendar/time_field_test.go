package calendar_test

import (
	"image"
	"math"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/calendar"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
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

func assertSegValueText(t *testing.T, h *dev.Headless, id, want string) {
	t.Helper()
	sn, ok := h.Find(id)
	if !ok || sn.ValueText() != want {
		t.Fatalf("%s ValueText = %q (ok=%v), want %q", id, sn.ValueText(), ok, want)
	}
}

func assertSegRawValueText(t *testing.T, h *dev.Headless, id, want string) {
	t.Helper()
	sn, ok := h.Find(id)
	if !ok || sn.ValueText() != want || sn.Value() != "" {
		t.Fatalf("%s raw AX = (value=%q, valueText=%q, ok=%v), want (\"\", %q)", id, sn.Value(), sn.ValueText(), ok, want)
	}
}

func imagesEqual(a, b *image.RGBA) bool {
	if a.Rect != b.Rect || len(a.Pix) != len(b.Pix) {
		return false
	}
	for i := range a.Pix {
		if a.Pix[i] != b.Pix[i] {
			return false
		}
	}
	return true
}

func compositeOver(fg, bg core.ResolvedColor) core.ResolvedColor {
	a := fg.A
	inv := 1 - a
	return core.ResolvedColor{
		R: fg.R*a + bg.R*inv,
		G: fg.G*a + bg.G*inv,
		B: fg.B*a + bg.B*inv,
		A: 1,
	}
}

func colorClose(a image.RGBA, x, y int, want core.ResolvedColor) bool {
	c := a.RGBAAt(x, y)
	wr := int(math.Round(float64(want.R) * 255))
	wg := int(math.Round(float64(want.G) * 255))
	wb := int(math.Round(float64(want.B) * 255))
	diff := func(u, v int) int {
		if u > v {
			return u - v
		}
		return v - u
	}
	return diff(int(c.R), wr) <= 4 && diff(int(c.G), wg) <= 4 && diff(int(c.B), wb) <= 4
}

func TestTimeField24hTypingClickPasteUndoAndFocusRing(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.TimeOfDay{})
	var changes []calendar.TimeOfDay
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return core.Div(
				calendar.TimeField(val.Get(cx)).
					ID("tf").
					Label("Meeting time").
					HourCycle(core.HourCycle24).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) {
						changes = append(changes, next)
						val.Set(next)
					}).
					Element(),
				core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(24).Height(24).Build()),
			).Style(core.NewStyle().Column().Padding(16).Gap(8).Build())
		}),
		dev.WithSize(280, 140),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	h.Settle()
	root, ok := h.Find("tf")
	if !ok || root.Role() != core.RoleTimeField || root.Label() != "Meeting time" || root.Value() != "" {
		t.Fatalf("initial root sem = %v (ok=%v)", root, ok)
	}
	// PresentationalDescendants keeps spinbutton clean with no statictext child nodes.
	hourSem, _ := h.Find("tf/hour")
	if hourSem.ChildCount() != 0 {
		t.Fatalf("spinbutton should have 0 semantic children, got %d", hourSem.ChildCount())
	}

	// Mouse click focuses the hour segment directly without EditableText.
	if err := h.ClickPath("tf/hour"); err != nil {
		t.Fatalf("ClickPath(tf/hour): %v", err)
	}
	h.Settle()
	if h.FocusedNode() != hourSem.NodeID() {
		t.Fatalf("click did not focus hour segment: focused=%v want=%v", h.FocusedNode(), hourSem.NodeID())
	}

	// Keyboard focus shows outer 2px FocusRingWithin and no inner segment focus ring.
	h.Focus(hourSem.NodeID())
	h.Settle()
	shot, err := h.Screenshot()
	if err != nil {
		t.Fatalf("Screenshot: %v", err)
	}
	th := h.App().Theme()
	focusCol := compositeOver(core.ColorFocus.Resolve(th), core.ColorBackground.Resolve(th))
	rb := root.Bounds()
	outerSampleX := int(math.Round(float64(rb.X + rb.Width/2)))
	outerSampleY := int(math.Round(float64(rb.Y - 2)))
	if outerSampleY < 0 || !colorClose(*shot, outerSampleX, outerSampleY, focusCol) {
		t.Fatalf("expected FocusRingWithin focus color at (%d,%d), got %v want %+v", outerSampleX, outerSampleY, shot.RGBAAt(outerSampleX, outerSampleY), focusCol)
	}
	// Verify no second focus ring is drawn around the inner hour segment.
	hb := hourSem.Bounds()
	innerTopX := int(math.Round(float64(hb.X + hb.Width/2)))
	innerTopY := int(math.Round(float64(hb.Y - 1)))
	if innerTopY >= int(rb.Y) && colorClose(*shot, innerTopX, innerTopY, focusCol) {
		t.Fatalf("unexpected inner focus ring at (%d,%d): %v", innerTopX, innerTopY, shot.RGBAAt(innerTopX, innerTopY))
	}

	// Typing "1" renders "01" immediately; non-digit 'a' is ignored; "4" auto-advances to minute.
	h.Type("1")
	assertSegValueText(t, h, "tf/hour", "01")
	h.Type("a")
	assertSegValueText(t, h, "tf/hour", "01")
	h.Type("4")
	h.Settle()
	minNode, _ := h.Find("tf/minute")
	if h.FocusedNode() != minNode.NodeID() {
		t.Fatalf("expected auto-advance to minute, focused=%v want=%v", h.FocusedNode(), minNode.NodeID())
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

	// Cmd/Ctrl+Z must not undo or corrupt segment text or value.
	beforeUndo, err := h.Screenshot()
	if err != nil {
		t.Fatalf("Screenshot before Undo: %v", err)
	}
	h.SendKey(core.KeyEvent{Key: "z", Modifiers: modKeyForOS()})
	h.Settle()
	afterUndo, err := h.Screenshot()
	if err != nil {
		t.Fatalf("Screenshot after Undo: %v", err)
	}
	if val.Peek().String() != "14:35:00" || !imagesEqual(beforeUndo, afterUndo) {
		t.Fatalf("Mod+Z mutated TimeField: value=%q", val.Peek().String())
	}

	// ArrowUp wraps within segment; Backspace trims last digit ("15" -> "1") and extends with "9".
	focusByID(t, h, "tf/hour")
	h.Press(core.KeyUp)
	h.Settle()
	if got := val.Peek().String(); got != "15:35:00" {
		t.Fatalf("after Up: %q, want 15:35:00", got)
	}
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
	if h.FocusedNode() != hourSem.NodeID() {
		t.Fatal("expected Left to focus hour")
	}
	h.Press(core.KeyRight)
	h.Settle()
	if h.FocusedNode() != minNode.NodeID() {
		t.Fatal("expected Right to focus minute")
	}
	h.Press(core.KeyDelete)
	h.Settle()
	focusByID(t, h, "tf/hour")
	root, _ = h.Find("tf")
	if root.Invalid() {
		t.Fatal("internal segment move must not mark field invalid")
	}
	focusByID(t, h, "outside")
	root, _ = h.Find("tf")
	if !root.Invalid() {
		t.Fatal("blur with partial draft must mark field invalid")
	}
	focusByID(t, h, "tf/hour")
	h.Press(core.KeyDelete)
	h.Settle()
	if !val.Peek().IsZero() {
		t.Fatalf("expected cleared value, got %q", val.Peek().String())
	}
	focusByID(t, h, "tf/minute")
	h.Press(core.KeyBackspace)
	h.Settle()
	if h.FocusedNode() != hourSem.NodeID() {
		t.Fatal("expected Backspace on empty minute to move focus to hour")
	}
	if len(changes) == 0 {
		t.Fatal("expected OnChange callbacks to fire")
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestTimeFieldZeroTearSingleFrameExternalUpdates(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.TimeOf(8, 15, 0))
	cycle := core.NewState(core.HourCycle24)
	tag := core.NewState("en-US")

	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.TimeField(val.Get(cx)).
				ID("tf").
				Locale(core.Locale{RegionalFormat: tag.Get(cx), Languages: []string{tag.Get(cx)}}).
				HourCycle(cycle.Get(cx)).
				Element()
		}),
		dev.WithSize(280, 100),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	// Single Frame() (no Settle) must already render exact initial value.
	h.Frame()
	assertSegValueText(t, h, "tf/hour", "08")
	assertSegValueText(t, h, "tf/minute", "15")
	shot1, err := h.Screenshot()
	if err != nil {
		t.Fatal(err)
	}

	// External value update reflects in both semantics and rendered pixels on the same single Frame().
	val.Set(calendar.TimeOf(21, 45, 0))
	h.Frame()
	assertSegValueText(t, h, "tf/hour", "21")
	assertSegValueText(t, h, "tf/minute", "45")
	shot2, err := h.Screenshot()
	if err != nil {
		t.Fatal(err)
	}
	if imagesEqual(shot1, shot2) {
		t.Fatal("expected rendered pixels to update in the same single Frame() on external value change")
	}

	// External HourCycle + Locale update reflects on the same single Frame().
	cycle.Set(core.HourCycle12)
	tag.Set("en-US")
	h.Frame()
	assertSegValueText(t, h, "tf/hour", "9")
	assertSegValueText(t, h, "tf/dayPeriod", "PM")
	shot3, err := h.Screenshot()
	if err != nil {
		t.Fatal(err)
	}
	if imagesEqual(shot2, shot3) {
		t.Fatal("expected rendered pixels to update in the same single Frame() on HourCycle change")
	}
	h.Settle()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestTimeFieldSyncedDraftAcrossABA(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.TimeOf(8, 15, 0))
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.TimeField(val.Get(cx)).
				ID("tf").
				Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
				HourCycle(core.HourCycle24).
				OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
				Element()
		}),
		dev.WithSize(280, 100),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	h.Settle()
	// User commits A (08:15) -> 09:15 so raw.rev advances and synced tracks 09:15.
	focusByID(t, h, "tf/hour")
	h.Press(core.KeyUp)
	h.Settle()
	if got := val.Peek().String(); got != "09:15:00" {
		t.Fatalf("after KeyUp: %q, want 09:15:00", got)
	}

	// User enters partial draft "2" on minute without changing external 09:15.
	focusByID(t, h, "tf/minute")
	h.Type("2")
	h.Settle()
	assertSegValueText(t, h, "tf/minute", "02")

	// External update A(09:15) -> B(21:45) discards partial draft on the same frame.
	val.Set(calendar.TimeOf(21, 45, 0))
	h.Frame()
	assertSegValueText(t, h, "tf/hour", "21")
	assertSegValueText(t, h, "tf/minute", "45")
	h.Settle()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after A->B: %v", err)
	}

	// External reset B(21:45) -> A(09:15) must detect change via reconciled state and stay clean.
	val.Set(calendar.TimeOf(9, 15, 0))
	h.Frame()
	assertSegValueText(t, h, "tf/hour", "09")
	assertSegValueText(t, h, "tf/minute", "15")
	h.Settle()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after B->A: %v", err)
	}
}

func TestTimeField12hLeadingZeroBackspace(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		locale string
	}{
		{name: "en_US", locale: "en-US"},
		{name: "zh_CN", locale: "zh-CN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			val := core.NewState(calendar.TimeOfDay{})
			h := dev.NewHeadless(
				core.Func(func(cx *core.Cx) core.Element {
					return calendar.TimeField(val.Get(cx)).
						ID("tf").
						Locale(core.Locale{RegionalFormat: tc.locale, Languages: []string{tc.locale}}).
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
			focusByID(t, h, "tf/hour")
			hourNode, _ := h.Find("tf/hour")
			emptyShot, err := h.Screenshot()
			if err != nil {
				t.Fatal(err)
			}

			h.Type("0")
			h.Settle()
			assertSegRawValueText(t, h, "tf/hour", "0")
			typedShot, err := h.Screenshot()
			if err != nil {
				t.Fatal(err)
			}
			if imagesEqual(emptyShot, typedShot) {
				t.Fatalf("%s: expected pending leading zero to render visually", tc.name)
			}

			h.Press(core.KeyBackspace)
			h.Settle()
			if h.FocusedNode() != hourNode.NodeID() {
				t.Fatalf("%s: Backspace on pending leading zero moved focus away from hour", tc.name)
			}
			assertSegValueText(t, h, "tf/hour", "Empty")
			clearedShot, err := h.Screenshot()
			if err != nil {
				t.Fatal(err)
			}
			if !imagesEqual(emptyShot, clearedShot) {
				t.Fatalf("%s: Backspace on pending leading zero did not clear visual text", tc.name)
			}
			if err := h.VerifyIncremental(); err != nil {
				t.Fatalf("VerifyIncremental: %v", err)
			}
		})
	}
}

func TestTimeField12hRejectsZeroZeroAndEnterCommit(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.TimeOf(14, 30, 0))
	cycle := core.NewState(core.HourCycle12)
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
	assertSegValueText(t, h, "tf/hour", "2")
	assertSegValueText(t, h, "tf/dayPeriod", "PM")

	// Typing "00" in 12-hour mode must be rejected without leaving a ghost zero value.
	focusByID(t, h, "tf/hour")
	h.Type("00")
	h.Settle()
	assertSegValueText(t, h, "tf/hour", "2")
	if got := val.Peek().String(); got != "14:30:00" {
		t.Fatalf("typing 00 in 12h changed value to %q", got)
	}

	// Typing "1" + Enter commits 1:30 PM explicitly.
	h.Type("1")
	h.Press(core.KeyEnter)
	h.Settle()
	if got := val.Peek().String(); got != "13:30:00" {
		t.Fatalf("after '1'+Enter: %q, want 13:30:00", got)
	}

	// Period typing 'a' switches PM -> AM; Down wraps AM -> PM.
	focusByID(t, h, "tf/dayPeriod")
	h.Type("a")
	h.Settle()
	if got := val.Peek().String(); got != "01:30:00" {
		t.Fatalf("after typing 'a': %q, want 01:30:00", got)
	}
	h.Press(core.KeyDown)
	h.Settle()
	if got := val.Peek().String(); got != "13:30:00" {
		t.Fatalf("after Down on period: %q, want 13:30:00", got)
	}
	// Switching 12h -> 24h preserves PM hour as 13 on the same single Frame().
	cycle.Set(core.HourCycle24)
	h.Frame()
	assertSegValueText(t, h, "tf/hour", "13")
	h.Settle()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestTimeFieldSharedDayPeriodPrefixes(t *testing.T) {
	t.Parallel()

	t.Run("ja_JP_shared_prefix_reentry", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOfDay{})
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Div(
					calendar.TimeField(val.Get(cx)).
						ID("tf").
						Locale(core.Locale{RegionalFormat: "ja-JP", Languages: []string{"ja-JP"}}).
						HourCycle(core.HourCycle12).
						OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
						Element(),
					core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(20).Height(20).Build()),
				).Style(core.NewStyle().Column().Gap(8).Build())
			}),
			dev.WithSize(320, 120),
			dev.WithManualClock(),
		)
		defer h.Close()

		h.Settle()
		focusByID(t, h, "tf/hour")
		h.Type("2")
		h.Type("15")
		h.Settle()
		// ja-JP day periods are "午前" / "午後": typing "午" enters ambiguous prefix.
		focusByID(t, h, "tf/dayPeriod")
		beforePrefix, err := h.Screenshot()
		if err != nil {
			t.Fatal(err)
		}
		h.Type("午")
		h.Settle()
		assertSegRawValueText(t, h, "tf/dayPeriod", "午")
		afterPrefix, err := h.Screenshot()
		if err != nil {
			t.Fatal(err)
		}
		if imagesEqual(beforePrefix, afterPrefix) {
			t.Fatal("expected ja-JP ambiguous prefix '午' to render visually")
		}
		// Leave to hour (resets edit) and re-enter dayPeriod: stale "午" must be cleared.
		focusByID(t, h, "tf/hour")
		focusByID(t, h, "tf/dayPeriod")
		h.Type("午後")
		h.Settle()
		if got := val.Peek().String(); got != "14:15:00" {
			t.Fatalf("ja-JP after reentry 午後: %q, want 14:15:00", got)
		}
	})

	t.Run("hu_HU_shared_prefix", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(3, 20, 0))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					Locale(core.Locale{RegionalFormat: "hu-HU", Languages: []string{"hu-HU"}}).
					HourCycle(core.HourCycle12).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
					Element()
			}),
			dev.WithSize(320, 120),
			dev.WithManualClock(),
		)
		defer h.Close()

		h.Settle()
		// hu-HU uses "de." / "du.".
		focusByID(t, h, "tf/dayPeriod")
		h.Type("d")
		h.Settle()
		h.Type("u")
		h.Settle()
		if got := val.Peek().String(); got != "15:20:00" {
			t.Fatalf("hu-HU after 'd'+'u': %q, want 15:20:00", got)
		}
	})

	t.Run("ak_strict_prefix_disambiguates_on_enter_and_blur", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(16, 10, 0))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Div(
					calendar.TimeField(val.Get(cx)).
						ID("tf").
						Locale(core.Locale{RegionalFormat: "ak", Languages: []string{"ak"}}).
						HourCycle(core.HourCycle12).
						OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
						Element(),
					core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(20).Height(20).Build()),
				).Style(core.NewStyle().Column().Gap(8).Build())
			}),
			dev.WithSize(320, 120),
			dev.WithManualClock(),
		)
		defer h.Close()

		h.Settle()
		// ak uses "AN" (AM) and "ANW" (PM). Typing "an" matches both prefixes.
		focusByID(t, h, "tf/dayPeriod")
		h.Type("an")
		h.Settle()
		h.Press(core.KeyEnter)
		h.Settle()
		if got := val.Peek().String(); got != "04:10:00" {
			t.Fatalf("ak Enter disambiguation = %q, want 04:10:00", got)
		}

		// Reset to PM, type "an", then blur outside -> must also disambiguate to AM.
		val.Set(calendar.TimeOf(16, 10, 0))
		h.Settle()
		focusByID(t, h, "tf/dayPeriod")
		h.Type("an")
		h.Settle()
		focusByID(t, h, "outside")
		if got := val.Peek().String(); got != "04:10:00" {
			t.Fatalf("ak Blur disambiguation = %q, want 04:10:00", got)
		}

		// Reset to PM, type "an", move focus internally to hour (ak pattern is "h:mm a"),
		// verify AM disambiguated immediately while focus stays inside, then type "5" -> 05:10:00.
		val.Set(calendar.TimeOf(16, 10, 0))
		h.Settle()
		focusByID(t, h, "tf/dayPeriod")
		h.Type("an")
		h.Settle()
		focusByID(t, h, "tf/hour")
		if got := val.Peek().String(); got != "04:10:00" {
			t.Fatalf("ak internal focus transfer to hour disambiguation = %q, want 04:10:00", got)
		}
		h.Type("5")
		h.Settle()
		focusByID(t, h, "outside")
		if got := val.Peek().String(); got != "05:10:00" {
			t.Fatalf("ak internal move->hour->5 disambiguation = %q, want 05:10:00", got)
		}
	})

	t.Run("cv_nnbsp_day_period_accepts_ascii_space", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(3, 20, 0))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					Locale(core.Locale{RegionalFormat: "cv", Languages: []string{"cv"}}).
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
		// cv day periods are "к.\u202fу." (AM) and "к.\u202fх." (PM).
		// Typing an ordinary ASCII space must normalize to match the NNBSP string.
		focusByID(t, h, "tf/dayPeriod")
		h.Type("к. х.")
		h.Settle()
		if got := val.Peek().String(); got != "15:20:00" {
			t.Fatalf("cv ASCII space dayPeriod match = %q, want 15:20:00", got)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})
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

	h.PerformAction("tf", "set_value", "")
	h.Settle()
	if !val.Peek().IsZero() {
		t.Fatalf("expected zero value after clear, got %q", val.Peek().String())
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestTimeFieldInvertedMinMaxRejectsNonZero(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.TimeOfDay{})
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.TimeField(val.Get(cx)).
				ID("tf").
				HourCycle(core.HourCycle24).
				Min(calendar.TimeOf(18, 0, 0)).
				Max(calendar.TimeOf(8, 0, 0)).
				OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
				Element()
		}),
		dev.WithSize(280, 100),
		dev.WithManualClock(),
	)
	defer h.Close()

	h.Settle()
	h.PerformAction("tf", "set_value", "12:00")
	h.Settle()
	if !val.Peek().IsZero() {
		t.Fatalf("inverted Min/Max must reject non-zero time, got %q", val.Peek().String())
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
		nilField.OnDraftChange(nil) != nil ||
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
	focusByID(t, h, "tf/hour")
	if err := h.SetClipboardText("\u200e09:45\u202fPM\u200f"); err != nil {
		t.Fatal(err)
	}
	h.SendKey(core.KeyEvent{Key: "v", Modifiers: modKeyForOS()})
	h.Settle()
	if got := val.Peek().String(); got != "21:45:00" {
		t.Fatalf("after localized paste: %q, want 21:45:00", got)
	}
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

func TestTimeFieldDayPeriodUnifiedStateMachine(t *testing.T) {
	t.Parallel()

	t.Run("en_US_switch_backspace_enter_bubble_and_reentry", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(14, 30, 0))
		outerEnter := 0
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Div(
					calendar.TimeField(val.Get(cx)).
						ID("tf").
						Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
						HourCycle(core.HourCycle12).
						OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
						Element(),
					core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(20).Height(20).Build()),
				).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
					if ev.Key == core.KeyEnter {
						outerEnter++
						return true
					}
					return false
				}).Style(core.NewStyle().Column().Gap(8).Build())
			}),
			dev.WithSize(320, 120),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		h.Settle()
		focusByID(t, h, "tf/dayPeriod")
		// a -> p instant switch.
		h.Type("a")
		h.Settle()
		if got := val.Peek().String(); got != "02:30:00" {
			t.Fatalf("after 'a': %q, want 02:30:00", got)
		}
		h.Type("p")
		h.Settle()
		if got := val.Peek().String(); got != "14:30:00" {
			t.Fatalf("after 'a'->'p': %q, want 14:30:00", got)
		}
		// p -> Enter must not swallow Enter bubbling to outer container.
		h.Press(core.KeyEnter)
		h.Settle()
		if outerEnter != 1 {
			t.Fatalf("outerEnter after 'p'+Enter = %d, want 1", outerEnter)
		}
		// pm -> Enter must also bubble Enter.
		h.Type("m")
		h.Settle()
		h.Press(core.KeyEnter)
		h.Settle()
		if outerEnter != 2 {
			t.Fatalf("outerEnter after 'pm'+Enter = %d, want 2", outerEnter)
		}
		// a -> m -> Backspace clears entire dayPeriod in one step.
		h.Type("a")
		h.Type("m")
		h.Settle()
		h.Press(core.KeyBackspace)
		h.Settle()
		assertSegValueText(t, h, "tf/dayPeriod", "Empty")

		// Select AM, blur out, re-enter dayPeriod and type "m": must not reuse stale "a".
		val.Set(calendar.TimeOf(14, 30, 0))
		h.Settle()
		focusByID(t, h, "tf/dayPeriod")
		h.Type("a")
		h.Settle()
		focusByID(t, h, "outside")
		focusByID(t, h, "tf/dayPeriod")
		val.Set(calendar.TimeOf(14, 30, 0))
		h.Settle()
		h.Type("m")
		h.Settle()
		if got := val.Peek().String(); got != "14:30:00" {
			t.Fatalf("reentry 'm' after blur flipped period: %q, want 14:30:00", got)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("el_GR_full_word_min_bound_and_disable_recovery", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(15, 0, 0))
		minTime := core.NewState(calendar.TimeOfDay{})
		readOnly := core.NewState(false)
		disabled := core.NewState(false)
		ancestorDisabled := core.NewState(false)

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Div(
					core.Div(
						calendar.TimeField(val.Get(cx)).
							ID("tf").
							Locale(core.Locale{RegionalFormat: "el-GR", Languages: []string{"el-GR"}}).
							Min(minTime.Get(cx)).
							ReadOnly(readOnly.Get(cx)).
							Disabled(disabled.Get(cx)).
							OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
							Element(),
					).Disabled(ancestorDisabled.Get(cx)),
					core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(20).Height(20).Build()),
				).Style(core.NewStyle().Column().Gap(8).Build())
			}),
			dev.WithSize(360, 120),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		h.Settle()
		// Default el-GR uses 12h clock with "π.μ." (AM) and "μ.μ." (PM).
		focusByID(t, h, "tf/dayPeriod")
		h.Type("π.μ.")
		h.Settle()
		if got := val.Peek().String(); got != "03:00:00" {
			t.Fatalf("el-GR full π.μ. = %q, want 03:00:00", got)
		}
		// Reset to PM and type stripped "πμ" -> must stay AM without flipping to PM.
		val.Set(calendar.TimeOf(15, 0, 0))
		h.Settle()
		focusByID(t, h, "outside")
		focusByID(t, h, "tf/dayPeriod")
		h.Type("πμ")
		h.Settle()
		if got := val.Peek().String(); got != "03:00:00" {
			t.Fatalf("el-GR stripped πμ = %q, want 03:00:00", got)
		}

		// Min(12:00) rejects AM: typing π.μ. must keep AM continuation buffer and not flip PM;
		// then typing extra μ falls back to PM and commits 15:00:00.
		val.Set(calendar.TimeOf(15, 0, 0))
		minTime.Set(calendar.TimeOf(12, 0, 0))
		h.Settle()
		focusByID(t, h, "outside")
		focusByID(t, h, "tf/dayPeriod")
		for _, r := range "π.μ." {
			h.Type(string(r))
			h.Settle()
			root, _ := h.Find("tf")
			if !root.Invalid() {
				t.Fatalf("el-GR Min(12:00) after %q expected invalid=true while rejecting AM", string(r))
			}
		}
		h.Type("μ")
		h.Settle()
		if got := val.Peek().String(); got != "15:00:00" {
			t.Fatalf("el-GR after rejected π.μ. + μ: %q, want 15:00:00", got)
		}
		root, _ := h.Find("tf")
		if root.Invalid() {
			t.Fatal("el-GR valid PM commit should clear invalid")
		}

		// Helper check: after typing π (AM), toggling ReadOnly, Disabled, or ancestor Disabled
		// must clear continuation buffer so typing μ switches straight to PM.
		modes := []struct {
			name   string
			toggle func(bool)
		}{
			{name: "readOnly", toggle: readOnly.Set},
			{name: "disabled", toggle: disabled.Set},
			{name: "ancestorDisabled", toggle: ancestorDisabled.Set},
		}
		minTime.Set(calendar.TimeOfDay{})
		h.Settle()
		for _, m := range modes {
			val.Set(calendar.TimeOf(15, 0, 0))
			h.Settle()
			focusByID(t, h, "outside")
			focusByID(t, h, "tf/dayPeriod")
			h.Type("π")
			h.Settle()
			if got := val.Peek().String(); got != "03:00:00" {
				t.Fatalf("%s before disable: got %q, want 03:00:00", m.name, got)
			}
			m.toggle(true)
			h.Settle()
			m.toggle(false)
			h.Settle()
			focusByID(t, h, "tf/dayPeriod")
			h.Type("μ")
			h.Settle()
			if got := val.Peek().String(); got != "15:00:00" {
				t.Fatalf("%s after re-enable + μ: got %q, want 15:00:00", m.name, got)
			}
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("cs_continuation_priority_d_o_stays_am", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(15, 20, 0))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					Locale(core.Locale{RegionalFormat: "cs", Languages: []string{"cs"}}).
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
		// cs uses "dop." (AM) and "odp." (PM). Continuation priority keeps "d"+"o"="do" on AM.
		focusByID(t, h, "tf/dayPeriod")
		h.Type("d")
		h.Settle()
		if got := val.Peek().String(); got != "03:20:00" {
			t.Fatalf("cs after 'd': %q, want 03:20:00", got)
		}
		h.Type("o")
		h.Settle()
		if got := val.Peek().String(); got != "03:20:00" {
			t.Fatalf("cs after 'd'+'o': %q, want 03:20:00 (continuation priority)", got)
		}
		h.Type("p.")
		h.Settle()
		if got := val.Peek().String(); got != "03:20:00" {
			t.Fatalf("cs after full 'dop.': %q, want 03:20:00", got)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("ak_same_side_am_variants_and_set_part_preserves_prefix", func(t *testing.T) {
		t.Parallel()

		variants := []string{"an", "an ", "an.", "a.n."}
		for _, mode := range []string{"enter", "focus_hour_5", "blur_outside"} {
			for _, v := range variants {
				val := core.NewState(calendar.TimeOf(4, 10, 0))
				h := dev.NewHeadless(
					core.Func(func(cx *core.Cx) core.Element {
						return core.Div(
							calendar.TimeField(val.Get(cx)).
								ID("tf").
								Locale(core.Locale{RegionalFormat: "ak", Languages: []string{"ak"}}).
								HourCycle(core.HourCycle12).
								OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
								Element(),
							core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(20).Height(20).Build()),
						).Style(core.NewStyle().Column().Gap(8).Build())
					}),
					dev.WithSize(320, 120),
					dev.WithManualClock(),
				)
				h.Settle()
				focusByID(t, h, "tf/dayPeriod")
				h.Type(v)
				h.Settle()
				switch mode {
				case "enter":
					h.Press(core.KeyEnter)
					h.Settle()
					if got := val.Peek().String(); got != "04:10:00" {
						t.Fatalf("ak(%q/%s): got %q, want 04:10:00", v, mode, got)
					}
				case "focus_hour_5":
					focusByID(t, h, "tf/hour")
					h.Type("5")
					h.Settle()
					if got := val.Peek().String(); got != "05:10:00" {
						t.Fatalf("ak(%q/%s): got %q, want 05:10:00", v, mode, got)
					}
				case "blur_outside":
					focusByID(t, h, "outside")
					if got := val.Peek().String(); got != "04:10:00" {
						t.Fatalf("ak(%q/%s): got %q, want 04:10:00", v, mode, got)
					}
				}
				root, _ := h.Find("tf")
				if root.Invalid() {
					t.Fatalf("ak(%q/%s): expected valid state after disambiguation", v, mode)
				}
				h.Close()
			}
		}

		// Setting hour via semantic action while "an" is pending must keep "an" intact.
		val := core.NewState(calendar.TimeOf(4, 10, 0))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					Locale(core.Locale{RegionalFormat: "ak", Languages: []string{"ak"}}).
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
		focusByID(t, h, "tf/dayPeriod")
		h.Type("an")
		h.Settle()
		h.PerformAction("tf/hour", "set_value", "5")
		h.Settle()
		// Still pending AM prefix, so hour change has not committed yet.
		assertSegRawValueText(t, h, "tf/dayPeriod", "an")
		if got := val.Peek().String(); got != "04:10:00" {
			t.Fatalf("ak pending set_value committed prematurely: %q", got)
		}
		// Semantic increment (step) on hour must also preserve dayPeriod "an" owner.
		h.PerformAction("tf/hour", "increment", "")
		h.Settle()
		assertSegRawValueText(t, h, "tf/dayPeriod", "an")
		if got := val.Peek().String(); got != "04:10:00" {
			t.Fatalf("ak pending increment committed prematurely: %q", got)
		}
		h.Press(core.KeyEnter)
		h.Settle()
		if got := val.Peek().String(); got != "06:10:00" {
			t.Fatalf("ak Enter after set_value(5)+increment with preserved 'an': %q, want 06:10:00", got)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("ja_JP_ambiguous_prefix_blur_invalid_and_reentry", func(t *testing.T) {
		t.Parallel()

		for _, follow := range []string{"後", "午後"} {
			val := core.NewState(calendar.TimeOfDay{})
			h := dev.NewHeadless(
				core.Func(func(cx *core.Cx) core.Element {
					return core.Div(
						calendar.TimeField(val.Get(cx)).
							ID("tf").
							Locale(core.Locale{RegionalFormat: "ja-JP", Languages: []string{"ja-JP"}}).
							HourCycle(core.HourCycle12).
							OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
							Element(),
						core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(20).Height(20).Build()),
					).Style(core.NewStyle().Column().Gap(8).Build())
				}),
				dev.WithSize(320, 120),
				dev.WithManualClock(),
				dev.WithVerifyIncremental(true),
			)
			h.Settle()
			focusByID(t, h, "tf/hour")
			h.Type("2")
			h.Type("15")
			h.Settle()
			focusByID(t, h, "tf/dayPeriod")
			emptyShot, err := h.Screenshot()
			if err != nil {
				t.Fatal(err)
			}
			h.Type("午")
			h.Settle()
			focusByID(t, h, "outside")
			root, _ := h.Find("tf")
			if !root.Invalid() {
				t.Fatalf("ja-JP(%s): external blur on ambiguous '午' must set invalid=true", follow)
			}
			assertSegRawValueText(t, h, "tf/dayPeriod", "午")
			blurredShot, err := h.Screenshot()
			if err != nil {
				t.Fatal(err)
			}
			if imagesEqual(emptyShot, blurredShot) {
				t.Fatalf("ja-JP(%s): ambiguous '午' must remain visually rendered after blur", follow)
			}
			focusByID(t, h, "tf/dayPeriod")
			h.Type(follow)
			h.Settle()
			if got := val.Peek().String(); got != "14:15:00" {
				t.Fatalf("ja-JP(%s): got %q, want 14:15:00", follow, got)
			}
			if err := h.VerifyIncremental(); err != nil {
				t.Fatalf("VerifyIncremental: %v", err)
			}
			h.Close()
		}
	})

	t.Run("erase_1535_backspace_then_9_yields_1935", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(15, 35, 0))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					HourCycle(core.HourCycle24).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
					Element()
			}),
			dev.WithSize(320, 120),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		h.Settle()
		focusByID(t, h, "tf/hour")
		h.Press(core.KeyBackspace)
		h.Settle()
		if got := val.Peek().String(); got != "01:35:00" {
			t.Fatalf("after Backspace on 15: %q, want 01:35:00", got)
		}
		h.Type("9")
		h.Settle()
		if got := val.Peek().String(); got != "19:35:00" {
			t.Fatalf("after Backspace then '9': %q, want 19:35:00", got)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("bidi_controls_do_not_clear_day_period", func(t *testing.T) {
		t.Parallel()

		for _, locale := range []string{"en-US", "he-IL", "ar-EG"} {
			for _, bidi := range []string{"\u200e", "\u200f", "\u061c"} {
				val := core.NewState(calendar.TimeOf(14, 30, 0))
				h := dev.NewHeadless(
					core.Func(func(cx *core.Cx) core.Element {
						return calendar.TimeField(val.Get(cx)).
							ID("tf").
							Locale(core.Locale{RegionalFormat: locale, Languages: []string{locale}}).
							HourCycle(core.HourCycle12).
							OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
							Element()
					}),
					dev.WithSize(320, 120),
					dev.WithManualClock(),
				)
				h.Settle()
				focusByID(t, h, "tf/dayPeriod")
				h.Type(bidi)
				h.Settle()
				if got := val.Peek().String(); got != "14:30:00" {
					t.Fatalf("locale=%s bidi=%q cleared period: %q", locale, bidi, got)
				}
				h.Close()
			}
		}
	})
}

func TestTimeFieldPerformActionSetValueReceipt(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.TimeOf(8, 15, 0))
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.TimeField(val.Get(cx)).
				ID("tf").
				Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
				HourCycle(core.HourCycle24).
				OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
				Element()
		}),
		dev.WithSize(320, 120),
		dev.WithManualClock(),
	)
	t.Cleanup(h.Close)

	h.Settle()
	if h.PerformAction("tf", "set_value", "99:99") {
		t.Fatal("root timefield set_value(99:99) must return false")
	}
	if !h.PerformAction("tf", "set_value", "14:30") {
		t.Fatal("root timefield set_value(14:30) must return true")
	}
	if got := val.Peek().String(); got != "14:30:00" {
		t.Fatalf("committed time after root set_value = %q, want 14:30:00", got)
	}
	if h.PerformAction("tf/hour", "set_value", "abc") {
		t.Fatal("segment set_value(abc) must return false")
	}
	if h.PerformAction("tf/hour", "set_value", "99") {
		t.Fatal("segment set_value(99) must return false")
	}
	if !h.PerformAction("tf/hour", "set_value", "09") {
		t.Fatal("segment set_value(09) must return true")
	}
	if got := val.Peek().String(); got != "09:30:00" {
		t.Fatalf("committed time after hour set_value = %q, want 09:30:00", got)
	}

	t.Run("segment_respects_field_range", func(t *testing.T) {
		t.Parallel()

		constrainedVal := core.NewState(calendar.TimeOf(10, 0, 0))
		changes := 0
		constrained := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(constrainedVal.Get(cx)).
					ID("tf").
					HourCycle(core.HourCycle24).
					Min(calendar.TimeOf(9, 0, 0)).
					Max(calendar.TimeOf(17, 0, 0)).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) {
						changes++
						constrainedVal.Set(next)
					}).
					Element()
			}),
			dev.WithSize(320, 120),
			dev.WithManualClock(),
		)
		defer constrained.Close()

		constrained.Settle()
		if constrained.PerformAction("tf/hour", "set_value", "08") {
			t.Fatal("out-of-range segment set_value(08) must return false")
		}
		if got := constrainedVal.Peek().String(); got != "10:00:00" {
			t.Fatalf("out-of-range segment set_value committed %q, want 10:00:00", got)
		}
		if changes != 0 {
			t.Fatalf("out-of-range segment set_value triggered %d OnChange calls", changes)
		}
		if ax := constrained.AccessibilityTree().Find("tf"); ax == nil || ax.Invalid {
			t.Fatalf("out-of-range segment set_value AX Invalid = %v, want false", ax != nil && ax.Invalid)
		}
		if !constrained.PerformAction("tf/hour", "set_value", "11") {
			t.Fatal("in-range segment set_value(11) must return true")
		}
		if got := constrainedVal.Peek().String(); got != "11:00:00" {
			t.Fatalf("in-range segment set_value committed %q, want 11:00:00", got)
		}
	})

	t.Run("blank_partial_draft", func(t *testing.T) {
		t.Parallel()

		blankVal := core.NewState(calendar.TimeOfDay{})
		blank := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(blankVal.Get(cx)).
					ID("tf").
					HourCycle(core.HourCycle24).
					Min(calendar.TimeOf(9, 0, 0)).
					Max(calendar.TimeOf(17, 0, 0)).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { blankVal.Set(next) }).
					Element()
			}),
			dev.WithSize(320, 120),
			dev.WithManualClock(),
		)
		defer blank.Close()

		blank.Settle()
		if !blank.PerformAction("tf/hour", "set_value", "08") {
			t.Fatal("blank partial segment set_value(08) must return true")
		}
		if !blankVal.Peek().IsZero() {
			t.Fatalf("blank partial segment set_value committed %q, want empty", blankVal.Peek().String())
		}
	})
}

func TestTimeFieldBackspaceContinuation(t *testing.T) {
	t.Parallel()

	t.Run("24h_1535_backspace_extends_to_1935_and_0509_clears_without_zero_commit", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(15, 35, 0))
		var changes []calendar.TimeOfDay
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					HourCycle(core.HourCycle24).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) {
						changes = append(changes, next)
						val.Set(next)
					}).
					Element()
			}),
			320, 120,
		)

		h.Settle()
		focusByID(t, h, "tf/hour")
		h.Press(core.KeyBackspace)
		h.Settle()
		if got := val.Peek().String(); got != "01:35:00" {
			t.Fatalf("15:35 Backspace committed %q, want 01:35:00", got)
		}
		h.Type("9")
		h.Settle()
		if got := val.Peek().String(); got != "19:35:00" {
			t.Fatalf("15:35 Backspace+'9' committed %q, want 19:35:00", got)
		}

		// 24h 05:09: Backspace on Hour ("5") and Minute ("9") must clear each segment
		// rather than padding "05"/"09" and erroneously committing 00:09 or 05:00.
		val.Set(calendar.TimeOf(5, 9, 0))
		h.Settle()
		beforeChanges := len(changes)
		focusByID(t, h, "tf/hour")
		h.Press(core.KeyBackspace)
		h.Settle()
		if len(changes) != beforeChanges || val.Peek().String() != "05:09:00" {
			t.Fatalf("05:09 Hour Backspace erroneously committed: changes=%d val=%q", len(changes)-beforeChanges, val.Peek().String())
		}
		assertSegRawValueText(t, h, "tf/hour", "Empty")

		// Reset via a distinct external value so Hour is restored before testing Minute Backspace.
		val.Set(calendar.TimeOf(5, 8, 0))
		h.Settle()
		beforeChanges = len(changes)
		focusByID(t, h, "tf/minute")
		h.Press(core.KeyBackspace)
		h.Settle()
		if len(changes) != beforeChanges || val.Peek().String() != "05:08:00" {
			t.Fatalf("05:08 Minute Backspace erroneously committed: changes=%d val=%q", len(changes)-beforeChanges, val.Peek().String())
		}
		assertSegRawValueText(t, h, "tf/minute", "Empty")
	})

	t.Run("en_US_period_am_backspace_clears_in_one_step", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(14, 30, 0))
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					HourCycle(core.HourCycle12).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
					Element()
			}),
			320, 120,
		)

		h.Settle()
		focusByID(t, h, "tf/dayPeriod")
		h.Type("a")
		h.Type("m")
		h.Settle()
		h.Press(core.KeyBackspace)
		h.Settle()
		assertSegRawValueText(t, h, "tf/dayPeriod", "Empty")
	})

	t.Run("unresolved_period_active_and_raw_backspace", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(4, 10, 0))
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					Locale(core.Locale{RegionalFormat: "ak", Languages: []string{"ak"}}).
					HourCycle(core.HourCycle12).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
					Element()
			}),
			320, 120,
		)

		h.Settle()
		focusByID(t, h, "tf/dayPeriod")
		h.Type("an")
		h.Settle()
		assertSegRawValueText(t, h, "tf/dayPeriod", "an")
		h.Press(core.KeyBackspace)
		h.Settle()
		assertSegRawValueText(t, h, "tf/dayPeriod", "a")
	})
}

func TestTimeFieldHourCycleConversionMatrix(t *testing.T) {
	t.Parallel()

	t.Run("12h_to_24h_with_period_and_leading_zero_fallback_revocation", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(14, 30, 0))
		cycle := core.NewState(core.HourCycle12)
		changes := 0
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					HourCycle(cycle.Get(cx)).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) {
						changes++
						val.Set(next)
					}).
					Element()
			}),
			320, 120,
		)

		h.Settle()
		focusByID(t, h, "tf/hour")
		// Leading zero on 12h Hour creates fallback copy over "2" with activeBuf="0".
		h.Type("0")
		h.Settle()
		assertSegRawValueText(t, h, "tf/hour", "0")

		// Switching 12h -> 24h must revoke old fallback copy "2" and keep unresolved "0" (not revive "14").
		cycle.Set(core.HourCycle24)
		h.Settle()
		assertSegRawValueText(t, h, "tf/hour", "0")
		if changes != 0 || val.Peek().String() != "14:30:00" {
			t.Fatalf("12h->24h conversion mutated committed value: changes=%d val=%q", changes, val.Peek().String())
		}
		// Typing "5" extends preserved "0" into 05:30:00 in 24h mode.
		h.Type("5")
		h.Settle()
		if val.Peek().String() != "05:30:00" {
			t.Fatalf("extending preserved '0' in 24h got %q, want 05:30:00", val.Peek().String())
		}
	})

	t.Run("12h_to_24h_unset_or_ambiguous_period_with_committed_normalizes_hour", func(t *testing.T) {
		t.Parallel()

		for _, mode := range []string{"empty_period", "ambiguous_period"} {
			t.Run(mode, func(t *testing.T) {
				t.Parallel()

				val := core.NewState(calendar.TimeOf(16, 20, 0))
				cycle := core.NewState(core.HourCycle12)
				tag := core.NewState("ja-JP")
				changes := 0
				h := newFieldTestHost(t,
					core.Func(func(cx *core.Cx) core.Element {
						return calendar.TimeField(val.Get(cx)).
							ID("tf").
							Locale(core.Locale{RegionalFormat: tag.Get(cx), Languages: []string{tag.Get(cx)}}).
							HourCycle(cycle.Get(cx)).
							OnChange(func(_ *core.Cx, next calendar.TimeOfDay) {
								changes++
								val.Set(next)
							}).
							Element()
					}),
					320, 120,
				)

				h.Settle()
				focusByID(t, h, "tf/dayPeriod")
				if mode == "empty_period" {
					h.Press(core.KeyDelete)
				} else {
					h.Type("午")
				}
				h.Settle()
				focusByID(t, h, "tf/hour")
				h.Type("5")
				h.Settle()
				if changes != 0 {
					t.Fatalf("partial 12h edit without period committed early: %d", changes)
				}

				// Switching 12h -> 24h normalizes Hour=5 using committed PM -> 17 without committing.
				cycle.Set(core.HourCycle24)
				h.Settle()
				assertSegValueText(t, h, "tf/hour", "17")
				if changes != 0 || val.Peek().String() != "16:20:00" {
					t.Fatalf("12h->24h must not auto-commit: changes=%d val=%q", changes, val.Peek().String())
				}
			})
		}
	})

	t.Run("24h_to_12h_parsed_and_unparsed_hour_and_effect_persists_mode", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOfDay{})
		cycle := core.NewState(core.HourCycle24)
		changes := 0
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					HourCycle(cycle.Get(cx)).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) {
						changes++
						val.Set(next)
					}).
					Element()
			}),
			320, 120,
		)

		h.Settle()
		// 24h parsed Hour=17 (Minute empty) -> 12h derives Hour=5 and Period=PM without committing.
		focusByID(t, h, "tf/hour")
		h.Type("17")
		h.Settle()
		cycle.Set(core.HourCycle12)
		h.Settle()
		assertSegValueText(t, h, "tf/hour", "5")
		assertSegValueText(t, h, "tf/dayPeriod", "PM")
		if changes != 0 {
			t.Fatalf("24h->12h auto-committed: changes=%d", changes)
		}

		// Clear hour in 24h, switch to 12h: Period stays empty and root does not auto-expose Incomplete.
		cycle.Set(core.HourCycle24)
		h.Settle()
		focusByID(t, h, "tf/hour")
		h.Press(core.KeyDelete)
		h.Settle()
		cycle.Set(core.HourCycle12)
		h.Settle()
		assertSegRawValueText(t, h, "tf/hour", "Empty")
		assertSegRawValueText(t, h, "tf/dayPeriod", "Empty")
		if root, _ := h.Find("tf"); root.Invalid() {
			t.Fatal("24h->12h with empty hour must not auto-expose Incomplete")
		}
	})

	t.Run("active_buffers_cleared_across_hour_cycle_and_incomplete_cleared_on_12_to_24", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(14, 30, 0))
		cycle := core.NewState(core.HourCycle12)
		showSec := core.NewState(true)
		outerEnter := 0
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return core.Div(
					calendar.TimeField(val.Get(cx)).
						ID("tf").
						Locale(core.Locale{RegionalFormat: "ja-JP", Languages: []string{"ja-JP"}}).
						HourCycle(cycle.Get(cx)).
						ShowSeconds(showSec.Get(cx)).
						OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
						Element(),
					core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(20).Height(20).Build()),
				).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
					if ev.Key == core.KeyEnter {
						outerEnter++
						return true
					}
					return false
				}).Style(core.NewStyle().Column().Gap(8).Build())
			}),
			360, 140,
		)

		h.Settle()
		// 1. 12h with ShowSeconds(true): Hour activeBuf "1" + Period set -> 24h clears activeBuf and keeps PM hour 13.
		focusByID(t, h, "tf/hour")
		h.Type("1")
		h.Settle()
		cycle.Set(core.HourCycle24)
		h.Settle()
		assertSegValueText(t, h, "tf/hour", "13")

		// 2. 24h with Hour activeBuf "1" -> 12h clears activeBuf and derives 1 AM.
		focusByID(t, h, "tf/hour")
		h.Type("1")
		h.Settle()
		cycle.Set(core.HourCycle12)
		h.Settle()
		assertSegValueText(t, h, "tf/hour", "1")
		assertSegValueText(t, h, "tf/dayPeriod", "午前")

		// 3. 12h dirty Hour (5 != committed 14) + unset Period -> blur exposes Incomplete -> 12h->24h
		// produces complete-but-still-pending 17:30, hitting Stage 6 !isStructurallyIncomplete branch.
		val.Set(calendar.TimeOf(14, 30, 0))
		cycle.Set(core.HourCycle12)
		h.Settle()
		focusByID(t, h, "tf/dayPeriod")
		h.Press(core.KeyDelete)
		h.Settle()
		focusByID(t, h, "tf/hour")
		h.Type("5")
		h.Settle()
		focusByID(t, h, "outside")
		if root, _ := h.Find("tf"); !root.Invalid() || !strings.Contains(root.ValueText(), "Incomplete time") {
			t.Fatalf("expected invalidIncomplete before 12h->24h: invalid=%v vt=%q", root.Invalid(), root.ValueText())
		}
		cycle.Set(core.HourCycle24)
		h.Settle()
		assertSegValueText(t, h, "tf/hour", "17")
		if root, _ := h.Find("tf"); root.Invalid() {
			t.Fatalf("12h->24h completing dirty draft must clear stale invalidIncomplete: vt=%q", root.ValueText())
		}

		// 4. 12h unset Period + Hour activeBuf "1" + committed != "" -> 24h normalizes Hour and clears activeBuf.
		cycle.Set(core.HourCycle12)
		h.Settle()
		focusByID(t, h, "tf/dayPeriod")
		h.Press(core.KeyDelete)
		h.Settle()
		focusByID(t, h, "tf/hour")
		h.Type("1")
		h.Settle()
		cycle.Set(core.HourCycle24)
		h.Settle()
		assertSegValueText(t, h, "tf/hour", "13")

		// 5. 12h activeBuf on Period ("午") directly switching to 24h clears Period activeBuf:
		// plain Enter bubbles (no stale activeBuf) and switching back to 12h leaves Period clean.
		val.Set(calendar.TimeOf(16, 20, 0))
		cycle.Set(core.HourCycle12)
		h.Settle()
		focusByID(t, h, "tf/dayPeriod")
		h.Type("午")
		h.Settle()
		cycle.Set(core.HourCycle24)
		h.Settle()
		focusByID(t, h, "tf/hour")
		enterBefore := outerEnter
		h.Press(core.KeyEnter)
		h.Settle()
		if outerEnter != enterBefore+1 {
			t.Fatalf("stale Period activeBuf blocked plain Enter after 12h->24h: outerEnter=%d want=%d", outerEnter, enterBefore+1)
		}
		cycle.Set(core.HourCycle12)
		h.Settle()
		assertSegValueText(t, h, "tf/dayPeriod", "午後")

		// 6. Active buffer on Second ("1") cleared on ShowSeconds(false):
		// plain Enter bubbles and re-enabling ShowSeconds does not concatenate stale "1" with "5".
		val.Set(calendar.TimeOf(15, 25, 0))
		cycle.Set(core.HourCycle24)
		showSec.Set(true)
		h.Settle()
		focusByID(t, h, "tf/second")
		h.Type("1")
		h.Settle()
		showSec.Set(false)
		h.Settle()
		focusByID(t, h, "tf/minute")
		enterBefore = outerEnter
		h.Press(core.KeyEnter)
		h.Settle()
		if outerEnter != enterBefore+1 {
			t.Fatalf("stale Second activeBuf blocked plain Enter after ShowSeconds(false): outerEnter=%d want=%d", outerEnter, enterBefore+1)
		}
		showSec.Set(true)
		h.Settle()
		focusByID(t, h, "tf/second")
		h.Type("5")
		h.Settle()
		assertSegValueText(t, h, "tf/second", "05")
		if got := val.Peek().String(); got != "15:25:00" {
			t.Fatalf("typing '5' after ShowSeconds re-enable unexpectedly merged old buffer: val=%q", got)
		}

		// 7. Empty committed + 12h unset Period + Hour activeBuf "1" -> 24h clears Hour & activeBuf.
		val.Set(calendar.TimeOfDay{})
		cycle.Set(core.HourCycle12)
		h.Settle()
		focusByID(t, h, "tf/hour")
		h.Type("1")
		h.Settle()
		cycle.Set(core.HourCycle24)
		h.Settle()
		assertSegRawValueText(t, h, "tf/hour", "Empty")
	})
}

func TestTimeFieldHourCycleNoTwelveDeadlock(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.TimeOfDay{})
	cycle := core.NewState(core.HourCycle12)
	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.TimeField(val.Get(cx)).
				ID("tf").
				Locale(core.Locale{RegionalFormat: "ja-JP", Languages: []string{"ja-JP"}}).
				HourCycle(cycle.Get(cx)).
				OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
				Element()
		}),
		320, 120,
	)

	h.Settle()
	// Empty committed, Hour="12", Period ambiguous "午".
	focusByID(t, h, "tf/dayPeriod")
	h.Type("午")
	h.Settle()
	focusByID(t, h, "tf/hour")
	h.Type("12")
	h.Settle()
	assertSegValueText(t, h, "tf/hour", "12")

	// Switching 12h -> 24h with empty committed and unset Period must clear Hour
	// (preventing full-width "12" deadlock) and drop hidden Period raw.
	cycle.Set(core.HourCycle24)
	h.Settle()
	assertSegRawValueText(t, h, "tf/hour", "Empty")

	// Switching back to 12h must not resurrect hidden "午" prefix.
	cycle.Set(core.HourCycle12)
	h.Settle()
	assertSegRawValueText(t, h, "tf/dayPeriod", "Empty")

	// User can freely re-enter hour and period in 24h.
	cycle.Set(core.HourCycle24)
	h.Settle()
	focusByID(t, h, "tf/hour")
	h.Type("0930")
	h.Settle()
	if got := val.Peek().String(); got != "09:30:00" {
		t.Fatalf("after clearing deadlock got %q, want 09:30:00", got)
	}
}

func TestTimeFieldShowSecondsDraftVisibility(t *testing.T) {
	t.Parallel()

	t.Run("valid_baseline_clears_invalid_on_hide_seconds", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(14, 30, 10))
		showSec := core.NewState(true)
		maxTime := core.NewState(calendar.TimeOf(14, 30, 30))
		var drafts []bool
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					HourCycle(core.HourCycle24).
					ShowSeconds(showSec.Get(cx)).
					Max(maxTime.Get(cx)).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
					OnDraftChange(func(_ *core.Cx, pending bool) { drafts = append(drafts, pending) }).
					Element()
			}),
			320, 120,
		)

		h.Settle()
		if len(drafts) != 0 {
			t.Fatalf("initial clean mount emitted OnDraftChange: %v", drafts)
		}
		// Make seconds out-of-range (14:30:55 > 14:30:30) -> invalid & pending=true.
		focusByID(t, h, "tf/second")
		h.Type("55")
		h.Settle()
		if root, _ := h.Find("tf"); !root.Invalid() {
			t.Fatal("out-of-range seconds draft should be invalid")
		}
		if len(drafts) != 1 || !drafts[0] {
			t.Fatalf("drafts after invalid second = %v, want [true]", drafts)
		}

		// Turning ShowSeconds(false) resets second draft to committed baseline, revalidates via
		// reconcileEffect to clear invalid, emits OnDraftChange(false), and preserves committed seconds.
		showSec.Set(false)
		h.Settle()
		root, _ := h.Find("tf")
		if root.Invalid() {
			t.Fatal("hiding sole dirty out-of-range second segment over valid baseline must clear invalidReason")
		}
		if root.Value() != "14:30" || val.Peek().String() != "14:30:10" {
			t.Fatalf("after ShowSeconds(false): root.Value=%q committed=%q", root.Value(), val.Peek().String())
		}
		if len(drafts) != 2 || drafts[1] {
			t.Fatalf("drafts after ShowSeconds(false) = %v, want [true false]", drafts)
		}

		// Re-enabling ShowSeconds(true) restores committed seconds (10) and never resurrects 55.
		showSec.Set(true)
		h.Settle()
		assertSegValueText(t, h, "tf/second", "10")

		// Hiding seconds again and editing minute commits seconds=0.
		showSec.Set(false)
		h.Settle()
		maxTime.Set(calendar.TimeOfDay{})
		h.Settle()
		focusByID(t, h, "tf/minute")
		h.Press(core.KeyUp)
		h.Settle()
		if got := val.Peek().String(); got != "14:31:00" {
			t.Fatalf("edit with ShowSeconds(false) committed %q, want 14:31:00", got)
		}
	})

	t.Run("invalid_baseline_retains_out_of_range_on_hide_seconds", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(14, 30, 10))
		showSec := core.NewState(true)
		minTime := core.NewState(calendar.TimeOf(14, 35, 0))
		var drafts []bool
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					HourCycle(core.HourCycle24).
					ShowSeconds(showSec.Get(cx)).
					Min(minTime.Get(cx)).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
					OnDraftChange(func(_ *core.Cx, pending bool) { drafts = append(drafts, pending) }).
					Element()
			}),
			320, 120,
		)

		h.Settle()
		// Form !pending && invalidOutOfRange on committed 14:30:10 (< Min 14:35:00).
		focusByID(t, h, "tf/hour")
		h.Type("13")
		h.Settle()
		focusByID(t, h, "tf/hour")
		h.Type("14")
		h.Settle()
		if root, _ := h.Find("tf"); !root.Invalid() || !strings.Contains(root.ValueText(), "Outside allowed range") {
			t.Fatalf("expected !pending invalidOutOfRange before editing seconds: invalid=%v vt=%q", root.Invalid(), root.ValueText())
		}

		// Edit seconds to 55 -> pending && invalidOutOfRange.
		drafts = nil
		focusByID(t, h, "tf/second")
		h.Type("55")
		h.Settle()
		if len(drafts) != 1 || !drafts[0] {
			t.Fatalf("drafts after editing seconds = %v, want [true]", drafts)
		}

		// Turning ShowSeconds(false) discards pending second delta (emits OnDraftChange(false)),
		// yet MUST retain Invalid()==true && Outside allowed range because 14:30:00 < Min 14:35:00.
		showSec.Set(false)
		h.Settle()
		root, _ := h.Find("tf")
		if !root.Invalid() || !strings.Contains(root.ValueText(), "Outside allowed range") {
			t.Fatalf("hiding seconds over out-of-range baseline erroneously cleared invalidReason: invalid=%v vt=%q", root.Invalid(), root.ValueText())
		}
		if len(drafts) != 2 || drafts[1] {
			t.Fatalf("drafts after ShowSeconds(false) = %v, want [true false]", drafts)
		}

		// Relaxing Min below 14:30 clears invalid via reconcileEffect.
		minTime.Set(calendar.TimeOf(14, 0, 0))
		h.Settle()
		if root, _ := h.Find("tf"); root.Invalid() {
			t.Fatalf("relaxing Min did not clear retained invalidOutOfRange: vt=%q", root.ValueText())
		}
	})
}

func TestTimeFieldLocalePeriodRevalidation(t *testing.T) {
	t.Parallel()

	t.Run("unrelated_props_keep_active_period_buffer_and_locale_change_revalidates", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(4, 15, 0))
		tag := core.NewState("ja-JP")
		label := core.NewState("Start")
		minTime := core.NewState(calendar.TimeOfDay{})
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					Label(label.Get(cx)).
					Min(minTime.Get(cx)).
					Locale(core.Locale{RegionalFormat: tag.Get(cx), Languages: []string{tag.Get(cx)}}).
					HourCycle(core.HourCycle12).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
					Element()
			}),
			320, 120,
		)

		h.Settle()
		focusByID(t, h, "tf/dayPeriod")
		h.Type("午")
		h.Settle()
		assertSegRawValueText(t, h, "tf/dayPeriod", "午")

		// Changing unrelated Label and Min must NOT clear activeBuf "午".
		label.Set("Updated")
		minTime.Set(calendar.TimeOf(1, 0, 0))
		h.Settle()
		assertSegRawValueText(t, h, "tf/dayPeriod", "午")
		h.Type("後")
		h.Settle()
		if got := val.Peek().String(); got != "16:15:00" {
			t.Fatalf("continuing '午'+'後' after Label/Min update got %q, want 16:15:00", got)
		}

		// Switching locale with untranslatable pending raw clears it.
		focusByID(t, h, "tf/dayPeriod")
		h.Type("午")
		h.Settle()
		assertSegRawValueText(t, h, "tf/dayPeriod", "午")
		tag.Set("en-US")
		h.Settle()
		assertSegRawValueText(t, h, "tf/dayPeriod", "Empty")
	})

	t.Run("same_focus_continuation_merges_preserved_raw_after_locale_change", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(4, 15, 0))
		tag := core.NewState("ak")
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					Locale(core.Locale{RegionalFormat: tag.Get(cx), Languages: []string{tag.Get(cx)}}).
					HourCycle(core.HourCycle12).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
					Element()
			}),
			320, 120,
		)

		h.Settle()
		focusByID(t, h, "tf/dayPeriod")
		// In ak ("AN"/"ANW"), typing "a" is ambiguous prefix.
		h.Type("a")
		h.Settle()
		assertSegRawValueText(t, h, "tf/dayPeriod", "a")

		// Switch to en-US ("AM"/"PM"): "a" is a legal prefix of "AM" (not exact),
		// so reconcilePeriodLocale keeps raw="a" and clears activeBuf.
		tag.Set("en-US")
		h.Settle()
		assertSegRawValueText(t, h, "tf/dayPeriod", "a")

		// Continuing on the same focus without refocussing merges raw="a" + "m" -> AM.
		h.Type("m")
		h.Settle()
		assertSegValueText(t, h, "tf/dayPeriod", "AM")
		if got := val.Peek().String(); got != "04:15:00" {
			t.Fatalf("same-focus continuation after locale change got %q, want 04:15:00", got)
		}
	})
}

func TestTimeFieldReadOnlyDisabledPeriodBuffer(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.TimeOf(15, 0, 0))
	fieldRO := core.NewState(false)
	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			return core.Div(
				widgets.Field("Time",
					calendar.TimeField(val.Get(cx)).
						ID("tf").
						Locale(core.Locale{RegionalFormat: "el-GR", Languages: []string{"el-GR"}}).
						OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
						Element(),
				).ReadOnly(fieldRO.Get(cx)).Element(),
			)
		}),
		360, 140,
	)

	h.Settle()
	// Select AM with "π" (leaves continuation buffer "π" while staying focused on dayPeriod).
	focusByID(t, h, "tf/dayPeriod")
	h.Type("π")
	h.Settle()
	if got := val.Peek().String(); got != "03:00:00" {
		t.Fatalf("before Field.ReadOnly: got %q, want 03:00:00", got)
	}

	// Inherited Field.ReadOnly(true) clears selected period buffer even without moving focus.
	fieldRO.Set(true)
	h.Settle()
	if root, _ := h.Find("tf"); !root.ReadOnly() || root.HasAction("set_value") {
		t.Fatalf("inherited Field.ReadOnly did not take effect: ro=%v hasSet=%v", root.ReadOnly(), root.HasAction("set_value"))
	}
	fieldRO.Set(false)
	h.Settle()
	// Typing "μ" directly without refocussing must immediately pick PM (buffer was cleared).
	h.Type("μ")
	h.Settle()
	if got := val.Peek().String(); got != "15:00:00" {
		t.Fatalf("after Field.ReadOnly(false) + μ: got %q, want 15:00:00", got)
	}
}

func TestTimeFieldDynamicConstraintsRevalidateOnly(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.TimeOf(14, 35, 0))
	minTime := core.NewState(calendar.TimeOf(15, 0, 0))
	showSec := core.NewState(false)
	cycle := core.NewState(core.HourCycle24)
	tag := core.NewState("en-US")
	changes := 0
	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.TimeField(val.Get(cx)).
				ID("tf").
				Locale(core.Locale{RegionalFormat: tag.Get(cx), Languages: []string{tag.Get(cx)}}).
				HourCycle(cycle.Get(cx)).
				ShowSeconds(showSec.Get(cx)).
				Min(minTime.Get(cx)).
				OnChange(func(_ *core.Cx, next calendar.TimeOfDay) {
					changes++
					val.Set(next)
				}).
				Element()
		}),
		360, 120,
	)

	h.Settle()
	// Clean external value 14:35 is not marked invalid before user edits.
	if root, _ := h.Find("tf"); root.Invalid() {
		t.Fatal("clean controlled value below Min must not be marked invalid on mount")
	}

	// Edit hour to 13 (invalidOutOfRange), then back to 14 (!pending && invalidReason == invalidOutOfRange).
	focusByID(t, h, "tf/hour")
	h.Type("13")
	h.Settle()
	focusByID(t, h, "tf/hour")
	h.Type("14")
	h.Settle()
	assertOutOfRange := func(step string) {
		t.Helper()
		root, _ := h.Find("tf")
		if !root.Invalid() || !strings.Contains(root.ValueText(), "Outside allowed range") {
			t.Fatalf("%s: expected !pending && invalidOutOfRange to stay invalid, invalid=%v vt=%q", step, root.Invalid(), root.ValueText())
		}
	}
	assertOutOfRange("initial !pending invalidOutOfRange")

	// Mode/config changes while !pending && invalidOutOfRange must NOT prematurely clear invalidReason.
	showSec.Set(true)
	h.Settle()
	assertOutOfRange("after ShowSeconds(true)")

	showSec.Set(false)
	h.Settle()
	assertOutOfRange("after ShowSeconds(false)")

	cycle.Set(core.HourCycle12)
	h.Settle()
	assertOutOfRange("after HourCycle(12)")

	tag.Set("ja-JP")
	h.Settle()
	assertOutOfRange("after Locale(ja-JP)")

	tag.Set("en-US")
	cycle.Set(core.HourCycle24)
	h.Settle()
	assertOutOfRange("after restoring 24h en-US")

	// Relaxing Min to 14:00 must clear invalidReason via Effect without committing or calling OnChange.
	minTime.Set(calendar.TimeOf(14, 0, 0))
	h.Settle()
	root, _ := h.Find("tf")
	if root.Invalid() {
		t.Fatalf("relaxing Min did not clear !pending invalidReason: vt=%q", root.ValueText())
	}
	if changes != 0 {
		t.Fatalf("constraint relaxation auto-committed: changes=%d", changes)
	}

	// Also verify dirty draft becoming valid when Min relaxes clears Invalid without committing.
	minTime.Set(calendar.TimeOf(16, 0, 0))
	h.Settle()
	focusByID(t, h, "tf/hour")
	h.Type("15")
	h.Settle()
	root, _ = h.Find("tf")
	if !root.Invalid() || !strings.Contains(root.ValueText(), "Outside allowed range") {
		t.Fatalf("15:35 below Min=16:00 should be invalid: invalid=%v vt=%q", root.Invalid(), root.ValueText())
	}
	minTime.Set(calendar.TimeOf(15, 0, 0))
	h.Settle()
	root, _ = h.Find("tf")
	if root.Invalid() || strings.Contains(root.ValueText(), ",") || changes != 0 || val.Peek().String() != "14:35:00" {
		t.Fatalf("relaxed dirty draft: invalid=%v vt=%q changes=%d committed=%q", root.Invalid(), root.ValueText(), changes, val.Peek().String())
	}
}

func TestDateAndTimeFieldLeadingZeroSettle(t *testing.T) {
	t.Parallel()

	t.Run("date_month_fallback_double_zero_and_leave_revocation", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.DateOf(2026, time.May, 10))
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return core.Div(
					calendar.DateField(val.Get(cx)).
						ID("df").
						Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
						OnChange(func(_ *core.Cx, next calendar.Date) { val.Set(next) }).
						Element(),
					core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(20).Height(20).Build()),
				).Style(core.NewStyle().Column().Gap(8).Build())
			}),
			360, 140,
		)

		h.Settle()
		focusByID(t, h, "df/month")
		// Leading zero over set "05" holds fallback copy; AX exports ValueText="0" and no old Value.
		h.Type("0")
		h.Settle()
		assertSegRawValueText(t, h, "df/month", "0")
		// Second "0" in same segment restores "5".
		h.Type("0")
		h.Settle()
		assertSegValueText(t, h, "df/month", "5")

		// Leading zero -> leave segment revokes fallback copy -> return -> "0" clears segment without reviving committed "05".
		h.Type("0")
		h.Settle()
		focusByID(t, h, "df/day")
		assertSegRawValueText(t, h, "df/month", "0")
		focusByID(t, h, "df/month")
		h.Type("0")
		h.Settle()
		assertSegRawValueText(t, h, "df/month", "Empty")

		// step on leading-zero fallback treats segment as empty (Up = lo = 1, Down = hi = 12).
		val.Set(calendar.DateOf(2026, time.June, 10))
		h.Settle()
		focusByID(t, h, "df/month")
		h.Type("0")
		h.Settle()
		h.Press(core.KeyUp)
		h.Settle()
		if val.Peek() != calendar.DateOf(2026, time.January, 10) {
			t.Fatalf("Up on leading-zero fallback committed %v, want 2026-01-10", val.Peek())
		}
		h.Type("0")
		h.Settle()
		h.Press(core.KeyDown)
		h.Settle()
		if val.Peek() != calendar.DateOf(2026, time.December, 10) {
			t.Fatalf("Down on leading-zero fallback committed %v, want 2026-12-10", val.Peek())
		}
	})

	t.Run("24h_double_zero_commits_midnight", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(10, 15, 0))
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					HourCycle(core.HourCycle24).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
					Element()
			}),
			320, 120,
		)

		h.Settle()
		focusByID(t, h, "tf/hour")
		// Single "0" in 24h mode sets Hour=0 with active prefix and keeps visual / SpinButton AX / root ValueText aligned as "00".
		h.Type("0")
		h.Settle()
		assertSegParsed(t, h, "tf/hour", "0", "00")
		if root, _ := h.Find("tf"); root.Invalid() || root.ValueText() != "00:15" {
			t.Fatalf("after 24h single '0': invalid=%v root.ValueText=%q, want \"00:15\"", root.Invalid(), root.ValueText())
		}
		if got := val.Peek().String(); got != "10:15:00" {
			t.Fatalf("single '0' committed early: %q", got)
		}
		// Second "0" commits midnight 00:15:00 cleanly.
		h.Type("0")
		h.Settle()
		if got := val.Peek().String(); got != "00:15:00" {
			t.Fatalf("24h '00' committed %q, want 00:15:00", got)
		}
	})
}

func TestDateAndTimeFieldInvalidReasonRevalidation(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.May, 15))
	minDate := core.NewState(calendar.DateOf(2026, time.May, 20))
	unavailCalls := 0
	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			return core.Div(
				calendar.DateField(val.Get(cx)).
					ID("df").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					Min(minDate.Get(cx)).
					Unavailable(func(calendar.Date) bool {
						unavailCalls++
						return false
					}).
					OnChange(func(_ *core.Cx, next calendar.Date) { val.Set(next) }).
					Element(),
				core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(20).Height(20).Build()),
			).Style(core.NewStyle().Column().Gap(8).Build())
		}),
		360, 140,
	)

	h.Settle()
	if unavailCalls != 0 {
		t.Fatalf("Build invoked Unavailable %d times, want 0", unavailCalls)
	}
	// Make invalid draft (2026-05-12 < Min 20), then type first digit "1" on Day -> clears old reason immediately.
	focusByID(t, h, "df/day")
	h.Type("12")
	h.Settle()
	if root, _ := h.Find("df"); !root.Invalid() {
		t.Fatal("2026-05-12 < Min 20 should be invalid")
	}
	focusByID(t, h, "df/day")
	h.Type("1")
	h.Settle()
	if root, _ := h.Find("df"); root.Invalid() {
		t.Fatal("first accepted incomplete key must clear stale invalidReason without flashing red")
	}

	// Re-enter 15 (!pending && invalidOutOfRange), then relax Min -> Effect clears invalidReason.
	h.Type("5")
	h.Settle()
	if root, _ := h.Find("df"); !root.Invalid() {
		t.Fatal("!pending 2026-05-15 < Min 20 should stay invalid")
	}
	minDate.Set(calendar.DateOf(2026, time.May, 10))
	h.Settle()
	if root, _ := h.Find("df"); root.Invalid() {
		t.Fatal("relaxing Min did not clear !pending invalidReason on DateField")
	}
}

func TestDateAndTimeFieldCommitCallbackOrder(t *testing.T) {
	t.Parallel()

	dateVal := core.NewState(calendar.DateOf(2026, time.May, 10))
	timeVal := core.NewState(calendar.TimeOf(10, 30, 0))
	var dateEvents []string
	var timeEvents []string
	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				calendar.DateField(dateVal.Get(cx)).
					ID("df").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					OnChange(func(_ *core.Cx, next calendar.Date) {
						dateEvents = append(dateEvents, "change:"+next.String())
						dateVal.Set(next)
					}).
					OnDraftChange(func(_ *core.Cx, pending bool) {
						if pending {
							dateEvents = append(dateEvents, "draft:true")
						} else {
							dateEvents = append(dateEvents, "draft:false")
						}
					}).
					Element(),
				calendar.TimeField(timeVal.Get(cx)).
					ID("tf").
					HourCycle(core.HourCycle24).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) {
						timeEvents = append(timeEvents, "change:"+next.String())
						timeVal.Set(next)
					}).
					OnDraftChange(func(_ *core.Cx, pending bool) {
						if pending {
							timeEvents = append(timeEvents, "draft:true")
						} else {
							timeEvents = append(timeEvents, "draft:false")
						}
					}).
					Element(),
			)
		}),
		360, 180,
	)

	h.Settle()
	if len(dateEvents) != 0 || len(timeEvents) != 0 {
		t.Fatalf("clean mount emitted callbacks: date=%v time=%v", dateEvents, timeEvents)
	}
	focusByID(t, h, "df/day")
	h.Type("2")
	h.Settle()
	h.Type("1")
	h.Settle()
	wantDate := []string{"draft:true", "change:2026-05-21", "draft:false"}
	if strings.Join(dateEvents, ",") != strings.Join(wantDate, ",") {
		t.Fatalf("DateField callback order = %v, want %v", dateEvents, wantDate)
	}

	focusByID(t, h, "tf/hour")
	h.Type("1")
	h.Settle()
	h.Type("6")
	h.Settle()
	wantTime := []string{"draft:true", "change:16:30:00", "draft:false"}
	if strings.Join(timeEvents, ",") != strings.Join(wantTime, ",") {
		t.Fatalf("TimeField callback order = %v, want %v", timeEvents, wantTime)
	}
}

func TestDateAndTimeFieldSaveReentrantDispatch(t *testing.T) {
	t.Parallel()

	t.Run("on_change_sync_dispatch_state_change", func(t *testing.T) {
		t.Parallel()

		tVal := core.NewState(calendar.TimeOf(15, 30, 0))
		ro := core.NewState(false)
		lockAct := core.NewAction("calendar.test.time.lock", core.Mutate)
		var events []string
		locked := false
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return core.OnAction(lockAct.Handle(func(*core.Cx) error {
					events = append(events, "action:ro")
					ro.Set(true)
					return nil
				}),
					calendar.TimeField(tVal.Get(cx)).
						ID("tf").
						HourCycle(core.HourCycle24).
						ReadOnly(ro.Get(cx)).
						OnChange(func(ocx *core.Cx, next calendar.TimeOfDay) {
							events = append(events, "change:"+next.String())
							tVal.Set(next)
							if !locked {
								locked = true
								_ = ocx.Dispatch(lockAct)
							}
						}).
						OnDraftChange(func(_ *core.Cx, pending bool) {
							if pending {
								events = append(events, "draft:true")
							} else {
								events = append(events, "draft:false")
							}
						}).
						Element(),
				)
			}),
			320, 120,
		)

		h.Settle()
		focusByID(t, h, "tf/hour")
		h.Type("1")
		h.Settle()
		h.Type("4")
		h.Settle()
		want := []string{"draft:true", "change:14:30:00", "action:ro", "draft:false"}
		if strings.Join(events, ",") != strings.Join(want, ",") {
			t.Fatalf("sync OnChange dispatch order = %v, want %v", events, want)
		}
		if root, _ := h.Find("tf"); !root.ReadOnly() {
			t.Fatal("synchronous OnChange Cx.Dispatch ReadOnly update did not apply")
		}
		// Unlocking and making another edit proves pending cursor remained monotonic.
		ro.Set(false)
		h.Settle()
		focusByID(t, h, "tf/hour")
		h.Type("16")
		h.Settle()
		want = append(want, "draft:true", "change:16:30:00", "draft:false")
		if strings.Join(events, ",") != strings.Join(want, ",") {
			t.Fatalf("post-unlock edit order = %v, want %v", events, want)
		}
	})

	t.Run("on_draft_change_queued_followup_edit", func(t *testing.T) {
		t.Parallel()

		// External PerformAction invoked from OnDraftChange is queued by core until the
		// current discrete input exits; verify the resulting cursor sequence stays consistent.
		// True same-stack reentrant suppression of stale false is covered in segments_internal_test.go.
		dateVal := core.NewState(calendar.DateOf(2026, time.May, 10))
		followup := core.NewAction("calendar.test.followup", core.Mutate)
		var drafts []bool
		var h *dev.Headless
		triggered := false
		h = newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return core.OnAction(followup.Handle(func(*core.Cx) error {
					h.PerformAction("df/month", "decrement", "")
					return nil
				}),
					calendar.DateField(dateVal.Get(cx)).
						ID("df").
						Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
						Min(calendar.DateOf(2026, time.May, 1)).
						OnChange(func(_ *core.Cx, next calendar.Date) {
							dateVal.Set(next)
						}).
						OnDraftChange(func(dcx *core.Cx, pending bool) {
							drafts = append(drafts, pending)
							if !pending && !triggered {
								triggered = true
								_ = dcx.Dispatch(followup)
							}
						}).
						Element(),
				)
			}),
			360, 120,
		)

		h.Settle()
		focusByID(t, h, "df/day")
		h.Type("2")
		h.Settle()
		h.Type("0")
		h.Settle()
		if len(drafts) != 3 || !drafts[0] || drafts[1] || !drafts[2] {
			t.Fatalf("queued followup drafts = %v, want [true false true]", drafts)
		}
		if dateVal.Peek() != calendar.DateOf(2026, time.May, 20) {
			t.Fatalf("committed date = %v, want 2026-05-20", dateVal.Peek())
		}
		h.PerformAction("df/month", "increment", "")
		h.Settle()
		if len(drafts) != 4 || drafts[3] {
			t.Fatalf("after restoring clean draft = %v, want [true false true false]", drafts)
		}
	})
}

func TestDateAndTimeFieldEnterEdgeOrder(t *testing.T) {
	t.Parallel()

	t.Run("readonly_blur_and_non_enter_clear_repeat", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(14, 30, 0))
		ro := core.NewState(false)
		outerEnter := 0
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return core.Div(
					calendar.TimeField(val.Get(cx)).
						ID("tf").
						Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
						HourCycle(core.HourCycle12).
						ReadOnly(ro.Get(cx)).
						OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
						Element(),
					core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(20).Height(20).Build()),
				).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
					if ev.Key == core.KeyEnter {
						outerEnter++
						return true
					}
					return false
				}).Style(core.NewStyle().Column().Gap(8).Build())
			}),
			320, 140,
		)

		h.Settle()
		focusByID(t, h, "tf/hour")
		// Modified Enter (Shift+Enter) always bubbles.
		h.Press(core.KeyEnter, core.ModifierShift)
		if outerEnter != 1 {
			t.Fatalf("Shift+Enter did not bubble: outerEnter=%d", outerEnter)
		}
		// Create pending draft, then set ReadOnly(true): plain Enter consumes without committing.
		h.Type("1")
		h.Settle()
		ro.Set(true)
		h.Settle()
		h.Press(core.KeyEnter)
		if outerEnter != 1 || val.Peek() != calendar.TimeOf(14, 30, 0) {
			t.Fatalf("ReadOnly pending Enter leaked or committed: outerEnter=%d val=%q", outerEnter, val.Peek().String())
		}
		// Repeat Enter with same keystroke keeps consumed=true.
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		h.Settle()
		if outerEnter != 1 {
			t.Fatalf("Repeat Enter while cursor valid leaked: outerEnter=%d", outerEnter)
		}
		// Blur while ReadOnly MUST still invalidate enterRepeat cursor!
		focusByID(t, h, "outside")
		focusByID(t, h, "tf/hour")
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		h.Settle()
		if outerEnter != 2 {
			t.Fatalf("Repeat Enter after ReadOnly OnBlur did not clear cursor: outerEnter=%d, want 2", outerEnter)
		}

		// Non-Enter edit also clears Enter repeat cursor.
		ro.Set(false)
		h.Settle()
		h.Press(core.KeyEnter) // commits 13:30:00 and sets consumed=true
		if outerEnter != 2 || val.Peek() != calendar.TimeOf(13, 30, 0) {
			t.Fatalf("Enter commit got outerEnter=%d val=%q", outerEnter, val.Peek().String())
		}
		h.Press(core.KeyUp) // non-Enter edit clears cursor
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		h.Settle()
		if outerEnter != 3 {
			t.Fatalf("Repeat Enter after non-Enter edit reused stale cursor: outerEnter=%d, want 3", outerEnter)
		}

		// Boundary navigation (Left on first segment / Right on last segment) does not blur,
		// yet must still invalidate enterRepeat at keyDown source.
		h.Type("1") // dirty active prefix on first segment (tf/hour)
		h.Settle()
		h.Press(core.KeyEnter) // consumes and sets enterRepeat.consumed = true
		if outerEnter != 3 {
			t.Fatalf("first-segment Enter did not consume: outerEnter=%d", outerEnter)
		}
		h.Press(core.KeyLeft) // boundary Left: no focus change, no OnBlur
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		h.Settle()
		if outerEnter != 4 {
			t.Fatalf("Repeat Enter after boundary Left on first segment did not bubble: outerEnter=%d, want 4", outerEnter)
		}

		// Same boundary check on last segment (tf/dayPeriod) with Right.
		focusByID(t, h, "tf/dayPeriod")
		h.Press(core.KeyDelete) // pending incomplete draft while staying focused on last segment
		h.Settle()
		h.Press(core.KeyEnter) // consumes pending draft from last segment
		if outerEnter != 4 {
			t.Fatalf("last-segment Enter did not consume: outerEnter=%d", outerEnter)
		}
		h.Press(core.KeyRight) // boundary Right: no focus change, no OnBlur
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		h.Settle()
		if outerEnter != 5 {
			t.Fatalf("Repeat Enter after boundary Right on last segment did not bubble: outerEnter=%d, want 5", outerEnter)
		}
	})

	t.Run("active_numeric_prefix_and_backspace_buffer_consume_enter", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(0, 30, 0))
		cycle := core.NewState(core.HourCycle24)
		outerEnter := 0
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return core.Div(
					calendar.TimeField(val.Get(cx)).
						ID("tf").
						Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
						HourCycle(cycle.Get(cx)).
						OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
						Element(),
				).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
					if ev.Key == core.KeyEnter {
						outerEnter++
						return true
					}
					return false
				})
			}),
			320, 120,
		)

		h.Settle()
		// 1. 24h 00:30 + single "0": same numeric value with active prefix must consume Enter and flush buffer.
		focusByID(t, h, "tf/hour")
		h.Type("0")
		h.Settle()
		h.Press(core.KeyEnter)
		h.Settle()
		if outerEnter != 0 {
			t.Fatalf("24h 00:30 + '0' leaked plain Enter: outerEnter=%d", outerEnter)
		}
		h.Press(core.KeyEnter) // now clean: must bubble
		h.Settle()
		if outerEnter != 1 {
			t.Fatalf("second plain Enter after flushing '0' did not bubble: outerEnter=%d", outerEnter)
		}

		// 2. 24h 01:30 + same-value first digit "1": must consume Enter and flush activeBuf so next "9" is 09:30 not 19:30.
		val.Set(calendar.TimeOf(1, 30, 0))
		h.Settle()
		focusByID(t, h, "tf/hour")
		h.Type("1")
		h.Settle()
		h.Press(core.KeyEnter)
		h.Settle()
		if outerEnter != 1 {
			t.Fatalf("24h 01:30 + '1' leaked plain Enter: outerEnter=%d", outerEnter)
		}
		h.Type("9")
		h.Settle()
		if got := val.Peek().String(); got != "09:30:00" {
			t.Fatalf("after flushing same-value '1' + '9', got %q, want 09:30:00", got)
		}

		// 3. 24h 15:35 + Backspace (commits 01:35 with activeBuf="1"): plain Enter consumes and flushes buffer.
		val.Set(calendar.TimeOf(15, 35, 0))
		h.Settle()
		focusByID(t, h, "tf/hour")
		h.Press(core.KeyBackspace)
		h.Settle()
		if got := val.Peek().String(); got != "01:35:00" {
			t.Fatalf("15:35 Backspace got %q, want 01:35:00", got)
		}
		h.Press(core.KeyEnter)
		h.Settle()
		if outerEnter != 1 {
			t.Fatalf("Backspace continuation buffer leaked plain Enter: outerEnter=%d", outerEnter)
		}
		// Next plain Enter bubbles now that activeBuf is flushed, and typing "9" yields 09:35:00 (not 19:35:00).
		h.Press(core.KeyEnter)
		h.Settle()
		if outerEnter != 2 {
			t.Fatalf("plain Enter after Backspace buffer flush did not bubble: outerEnter=%d", outerEnter)
		}
		h.Type("9")
		h.Settle()
		if got := val.Peek().String(); got != "09:35:00" {
			t.Fatalf("after Backspace+Enter+'9', got %q, want 09:35:00", got)
		}

		// 4. 12h selected period continuation buffer stays clean: plain Enter still bubbles.
		cycle.Set(core.HourCycle12)
		h.Settle()
		focusByID(t, h, "tf/dayPeriod")
		h.Type("p") // selects PM and retains selected-period continuation buffer "p"
		h.Settle()
		if got := val.Peek().String(); got != "21:35:00" {
			t.Fatalf("12h 'p' got %q, want 21:35:00", got)
		}
		h.Press(core.KeyEnter)
		h.Settle()
		if outerEnter != 3 {
			t.Fatalf("selected period continuation buffer blocked plain Enter: outerEnter=%d, want 3", outerEnter)
		}
	})

	t.Run("modifiers_alt_down_and_noop_accepted_edits_clear_repeat", func(t *testing.T) {
		t.Parallel()

		tVal := core.NewState(calendar.TimeOf(14, 30, 0))
		dVal := core.NewState(calendar.DateOf(2026, time.May, 10))
		dRO := core.NewState(false)
		outerEnter := 0
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					calendar.TimeField(tVal.Get(cx)).
						ID("tf").
						Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
						HourCycle(core.HourCycle24).
						OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { tVal.Set(next) }).
						Element(),
					calendar.DateField(dVal.Get(cx)).
						ID("df").
						Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
						ReadOnly(dRO.Get(cx)).
						OnChange(func(_ *core.Cx, next calendar.Date) { dVal.Set(next) }).
						Element(),
				).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
					if ev.Key == core.KeyEnter {
						outerEnter++
						return true
					}
					return false
				})
			}),
			360, 180,
		)

		h.Settle()
		// 1. Modified non-Enter key (Shift+Left) clears enterRepeat cursor at keyDown source.
		focusByID(t, h, "tf/hour")
		h.Type("1")
		h.Settle()
		h.Press(core.KeyEnter) // commits 01:30:00 and sets enterRepeat.consumed = true
		h.Settle()
		if outerEnter != 0 || tVal.Peek().String() != "01:30:00" {
			t.Fatalf("setup Enter commit failed: outerEnter=%d val=%q", outerEnter, tVal.Peek().String())
		}
		h.Press(core.KeyLeft, core.ModifierShift)
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		h.Settle()
		if outerEnter != 1 {
			t.Fatalf("Repeat Enter after Shift+Left reused stale consumed cursor: outerEnter=%d, want 1", outerEnter)
		}

		// 2. Accepted same-value semantic setPart clears enterRepeat before next==cur early return.
		h.Type("0")
		h.Settle()
		h.Press(core.KeyEnter) // commits 00:30:00 and sets consumed = true
		h.Settle()
		if !h.PerformAction("tf/hour", "set_value", "0") {
			t.Fatal("same-value set_value on tf/hour failed")
		}
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		h.Settle()
		if outerEnter != 2 {
			t.Fatalf("Repeat Enter after same-value setPart did not bubble: outerEnter=%d, want 2", outerEnter)
		}

		// 3. Accepted same-value paste clears enterRepeat.
		h.Type("1")
		h.Settle()
		h.Press(core.KeyEnter) // commits 01:30:00 and sets consumed = true
		h.Settle()
		if err := h.SetClipboardText("01:30"); err != nil {
			t.Fatal(err)
		}
		h.SendKey(core.KeyEvent{Key: "v", Modifiers: modKeyForOS()})
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		h.Settle()
		if outerEnter != 3 {
			t.Fatalf("Repeat Enter after same-value paste did not bubble: outerEnter=%d, want 3", outerEnter)
		}

		// 4. Accepted same-value root set_value clears enterRepeat before next==cur early return.
		h.Type("0")
		h.Settle()
		h.Press(core.KeyEnter) // commits 00:30:00 and sets consumed = true
		h.Settle()
		if !h.PerformAction("tf", "set_value", "00:30") {
			t.Fatal("same-value root set_value on tf failed")
		}
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		h.Settle()
		if outerEnter != 4 {
			t.Fatalf("Repeat Enter after same-value root set_value did not bubble: outerEnter=%d, want 4", outerEnter)
		}

		// 5. ReadOnly DateField Alt+Down clears enterRepeat even though popup does not open.
		focusByID(t, h, "df/day")
		h.Type("2")
		h.Settle()
		dRO.Set(true)
		h.Settle()
		h.Press(core.KeyEnter) // ReadOnly pending Enter consumes and sets consumed = true
		h.Settle()
		if outerEnter != 4 {
			t.Fatalf("ReadOnly DateField pending Enter leaked: outerEnter=%d", outerEnter)
		}
		h.Press(core.KeyDown, core.ModifierAlt)
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		h.Settle()
		if outerEnter != 5 {
			t.Fatalf("Repeat Enter after ReadOnly Alt+Down did not bubble: outerEnter=%d, want 5", outerEnter)
		}
	})
}

func TestDateAndTimeFieldPendingValueText(t *testing.T) {
	t.Parallel()

	dateVal := core.NewState(calendar.DateOf(2026, time.May, 10))
	minDate := core.NewState(calendar.Date{})
	maxDate := core.NewState(calendar.Date{})
	blockDate := core.NewState(calendar.Date{})
	timeVal := core.NewState(calendar.TimeOf(14, 30, 0))
	minTime := core.NewState(calendar.TimeOfDay{})
	maxTime := core.NewState(calendar.TimeOfDay{})

	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			blocked := blockDate.Get(cx)
			return core.Column(
				calendar.DateField(dateVal.Get(cx)).
					ID("df").
					Private().
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					Min(minDate.Get(cx)).
					Max(maxDate.Get(cx)).
					Unavailable(func(d calendar.Date) bool { return !blocked.IsZero() && d == blocked }).
					OnChange(func(_ *core.Cx, next calendar.Date) { dateVal.Set(next) }).
					Element(),
				calendar.TimeField(timeVal.Get(cx)).
					ID("tf").
					Private().
					HourCycle(core.HourCycle24).
					Min(minTime.Get(cx)).
					Max(maxTime.Get(cx)).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { timeVal.Set(next) }).
					Element(),
				calendar.DateField(calendar.Date{}).
					ID("empty-df").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					Element(),
				calendar.TimeField(calendar.TimeOfDay{}).
					ID("empty-tf").
					HourCycle(core.HourCycle24).
					Element(),
				core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(20).Height(20).Build()),
			)
		}),
		400, 300,
	)

	h.Settle()
	// 0. Clean empty DateField and TimeField export empty root Value and empty ValueText.
	if emptyDF, _ := h.Find("empty-df"); emptyDF.Value() != "" || emptyDF.ValueText() != "" {
		t.Fatalf("clean empty DateField root value=%q vt=%q, want both empty", emptyDF.Value(), emptyDF.ValueText())
	}
	if emptyTF, _ := h.Find("empty-tf"); emptyTF.Value() != "" || emptyTF.ValueText() != "" {
		t.Fatalf("clean empty TimeField root value=%q vt=%q, want both empty", emptyTF.Value(), emptyTF.ValueText())
	}

	// 1. Clean ValueText, parsed segments, and root Value == committed.
	dfRoot, _ := h.Find("df")
	if dfRoot.Value() != "2026-05-10" || dfRoot.ValueText() != "5/10/2026" {
		t.Fatalf("clean DateField root value=%q vt=%q", dfRoot.Value(), dfRoot.ValueText())
	}
	assertSegParsed(t, h, "df/month", "5", "5")
	assertSegParsed(t, h, "tf/hour", "14", "14")

	// 2. Redacted() clears value/valueText/label/description and leaks zero date/time in IDs.
	red := h.SemanticTree().Redacted()
	for node := range red.Root().Descendants() {
		if node.ID() == "df" || strings.HasPrefix(node.ID(), "df/") || node.ID() == "tf" || strings.HasPrefix(node.ID(), "tf/") {
			if node.Label() != "" || node.Value() != "" || node.ValueText() != "" || node.Description() != "" {
				t.Fatalf("Redacted node %q leaked metadata: label=%q value=%q vt=%q desc=%q",
					node.ID(), node.Label(), node.Value(), node.ValueText(), node.Description())
			}
			if strings.Contains(node.ID(), "2026") || strings.Contains(node.ID(), "14:30") {
				t.Fatalf("Redacted node ID %q leaked date/time value", node.ID())
			}
		}
	}

	// 3. Pending without error outputs localizedDraft with NO trailing comma.
	focusByID(t, h, "df/year")
	h.Type("202")
	h.Settle()
	dfRoot, _ = h.Find("df")
	if dfRoot.Value() != "2026-05-10" || dfRoot.ValueText() != "5/10/202" || strings.Contains(dfRoot.ValueText(), ",") {
		t.Fatalf("pending-no-error DateField value=%q vt=%q", dfRoot.Value(), dfRoot.ValueText())
	}

	// 4. Incomplete on blur -> "5/10/202, Incomplete date".
	focusByID(t, h, "outside")
	dfRoot, _ = h.Find("df")
	if dfRoot.Value() != "2026-05-10" || dfRoot.ValueText() != "5/10/202, Incomplete date" {
		t.Fatalf("incomplete DateField value=%q vt=%q", dfRoot.Value(), dfRoot.ValueText())
	}

	// 5. TimeField Incomplete & InvertedRange wording ("Outside allowed range").
	focusByID(t, h, "tf/minute")
	h.Press(core.KeyDelete)
	h.Settle()
	focusByID(t, h, "outside")
	tfRoot, _ := h.Find("tf")
	if tfRoot.Value() != "14:30" || !strings.Contains(tfRoot.ValueText(), "Incomplete time") {
		t.Fatalf("incomplete TimeField value=%q vt=%q", tfRoot.Value(), tfRoot.ValueText())
	}
	minTime.Set(calendar.TimeOf(18, 0, 0))
	maxTime.Set(calendar.TimeOf(8, 0, 0))
	h.Settle()
	focusByID(t, h, "tf/minute")
	h.Type("15")
	h.Settle()
	tfRoot, _ = h.Find("tf")
	if !strings.Contains(tfRoot.ValueText(), "Outside allowed range") {
		t.Fatalf("inverted TimeField vt=%q, want Outside allowed range", tfRoot.ValueText())
	}
}

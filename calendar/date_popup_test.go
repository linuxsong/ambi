package calendar_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/calendar"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/widgets"
)

func popupCalendarDayPath(day string) string {
	return "df/popup/calendar/grid/" + day
}

func TestDateFieldPopupOpenSettlesDraft(t *testing.T) {
	t.Parallel()

	t.Run("valid_pending_commits_and_opens_calendar_at_new_committed", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.DateOf(2026, time.May, 10))
		var changes []calendar.Date
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.DateField(val.Get(cx)).
					ID("df").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					OnChange(func(_ *core.Cx, next calendar.Date) {
						changes = append(changes, next)
						val.Set(next)
					}).
					Element()
			}),
			460, 460,
		)

		h.Settle()
		// Enter single-digit valid pending day "2" (not auto-committed yet).
		focusByID(t, h, "df/day")
		h.Type("2")
		h.Settle()
		if len(changes) != 0 {
			t.Fatalf("pending single digit committed early: %v", changes)
		}

		// Opening popup via Alt+Down runs opener-mode settlePopupOpen:
		// commits 2026-05-02 AND keeps open=true with Calendar showing 2026-05-02 selected & focused.
		h.Press(core.KeyDown, core.ModifierAlt)
		h.Settle()
		if val.Peek() != calendar.DateOf(2026, time.May, 2) || len(changes) != 1 {
			t.Fatalf("opener settle did not commit 2026-05-02: val=%v changes=%v", val.Peek(), changes)
		}
		if _, ok := h.Find("df/popup"); !ok {
			t.Fatal("popup closed unexpectedly after opener-mode commit")
		}
		cell, ok := h.Find(popupCalendarDayPath("2026-05-02"))
		if !ok || !cell.Selected() || h.FocusedNode() != cell.NodeID() {
			t.Fatalf("popup calendar did not adopt newly committed date: ok=%v sel=%v focused=%v want=%v",
				ok, cell.Selected(), h.FocusedNode(), cell.NodeID())
		}
	})

	t.Run("incomplete_and_invalid_draft_expose_reason_and_open_at_old_committed_or_today", func(t *testing.T) {
		t.Parallel()

		fixedNow := func() time.Time { return time.Date(2026, time.July, 18, 10, 0, 0, 0, time.UTC) }
		val := core.NewState(calendar.DateOf(2026, time.May, 10))
		h := newFieldTestHost(t,
			calendar.WithClock(fixedNow, core.Func(func(cx *core.Cx) core.Element {
				return calendar.DateField(val.Get(cx)).
					ID("df").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					OnChange(func(_ *core.Cx, next calendar.Date) { val.Set(next) }).
					Element()
			})),
			460, 460,
		)

		h.Settle()
		focusByID(t, h, "df/year")
		h.Type("202")
		h.Settle()
		if err := h.ClickPath("df/calendar"); err != nil {
			t.Fatalf("click calendar button: %v", err)
		}
		h.Settle()
		root, _ := h.Find("df")
		if !root.Invalid() || !strings.Contains(root.ValueText(), "Incomplete date") {
			t.Fatalf("popup open on incomplete draft did not expose Incomplete: invalid=%v vt=%q", root.Invalid(), root.ValueText())
		}
		if _, ok := h.Find(popupCalendarDayPath("2026-05-10")); !ok {
			t.Fatal("popup calendar did not open at prior committed date 2026-05-10")
		}
		h.Press(core.KeyEscape)
		h.Settle()

		// Empty committed opens at clock today (2026-07-18).
		val.Set(calendar.Date{})
		h.Settle()
		if err := h.ClickPath("df/calendar"); err != nil {
			t.Fatalf("click calendar button on empty value: %v", err)
		}
		h.Settle()
		todayCell, ok := h.Find(popupCalendarDayPath("2026-07-18"))
		if !ok || h.FocusedNode() != todayCell.NodeID() {
			t.Fatalf("empty committed popup did not focus today 2026-07-18: ok=%v focused=%v want=%v",
				ok, h.FocusedNode(), todayCell.NodeID())
		}
	})
}

func TestDateFieldPopupOpenReentrantEdit(t *testing.T) {
	t.Parallel()

	// Synchronous OnChange Cx.Dispatch changing controlled editability prevents Popover mount;
	// same-stack ordinary edit reentering openPopup is separately verified in TestDateFieldInternalPopupLatch.
	t.Run("sync_dispatch_making_field_readonly_prevents_popup_mount", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.DateOf(2026, time.May, 10))
		ro := core.NewState(false)
		reenter := core.NewAction("calendar.test.popup.reenter.ro", core.Mutate)
		fired := false
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return core.OnAction(reenter.Handle(func(*core.Cx) error {
					ro.Set(true)
					return nil
				}),
					calendar.DateField(val.Get(cx)).
						ID("df").
						Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
						ReadOnly(ro.Get(cx)).
						OnChange(func(ocx *core.Cx, next calendar.Date) {
							val.Set(next)
							if !fired {
								fired = true
								_ = ocx.Dispatch(reenter)
							}
						}).
						Element(),
				)
			}),
			460, 460,
		)

		h.Settle()
		focusByID(t, h, "df/day")
		h.Type("2")
		h.Settle()
		h.Press(core.KeyDown, core.ModifierAlt)
		h.Settle()
		if !fired || val.Peek() != calendar.DateOf(2026, time.May, 2) {
			t.Fatalf("opener settle did not commit 2026-05-02: fired=%v val=%v", fired, val.Peek())
		}
		if _, ok := h.Find("df/popup"); ok {
			t.Fatal("popup must not mount when OnChange sync dispatch sets ReadOnly")
		}
		// Clearing ReadOnly later must not resurrect the closed popup.
		ro.Set(false)
		h.Settle()
		if _, ok := h.Find("df/popup"); ok {
			t.Fatal("clearing ReadOnly resurrected closed popup")
		}
	})

	// External semantic action queued after popup mounts passes through Core overlay gating
	// (first dismisses + blocks without mutating value, second executes).
	t.Run("queued_external_semantic_action_follows_overlay_gating", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.DateOf(2026, time.May, 10))
		h := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.DateField(val.Get(cx)).
					ID("df").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					OnChange(func(_ *core.Cx, next calendar.Date) { val.Set(next) }).
					Element()
			}),
			460, 460,
		)

		h.Settle()
		focusByID(t, h, "df/day")
		h.Type("2")
		h.Settle()
		h.Press(core.KeyDown, core.ModifierAlt)
		h.Settle()
		if _, ok := h.Find("df/popup"); !ok {
			t.Fatal("popup should be mounted after opener settle")
		}
		if h.PerformAction("df/day", "increment", "") {
			t.Fatal("first external semantic action while popup open must be blocked by overlay")
		}
		h.Settle()
		if _, ok := h.Find("df/popup"); ok {
			t.Fatal("first external semantic action did not dismiss popup")
		}
		if val.Peek() != calendar.DateOf(2026, time.May, 2) {
			t.Fatalf("blocked action mutated committed date to %v, want 2026-05-02", val.Peek())
		}
		if !h.PerformAction("df/day", "increment", "") {
			t.Fatal("second semantic action after dismiss must succeed")
		}
		h.Settle()
		if val.Peek() != calendar.DateOf(2026, time.May, 3) {
			t.Fatalf("second semantic action got %v, want 2026-05-03", val.Peek())
		}
	})
}

func TestDateFieldPopupFocusDomain(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.May, 10))
	changes := 0
	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				calendar.DateField(val.Get(cx)).
					ID("df").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					OnChange(func(_ *core.Cx, next calendar.Date) {
						changes++
						val.Set(next)
					}).
					Element(),
				core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(24).Height(24).Build()),
			)
		}),
		420, 200,
	)

	h.Settle()
	// Typing single digit "2" on Day, moving focus to calendar button must NOT prematurely commit.
	focusByID(t, h, "df/day")
	h.Type("2")
	h.Settle()
	focusByID(t, h, "df/calendar")
	if changes != 0 || val.Peek() != calendar.DateOf(2026, time.May, 10) {
		t.Fatalf("segment->button prematurely committed: changes=%d val=%v", changes, val.Peek())
	}
	// Moving back from button to segment also must NOT prematurely commit.
	focusByID(t, h, "df/day")
	if changes != 0 || val.Peek() != calendar.DateOf(2026, time.May, 10) {
		t.Fatalf("button->segment prematurely committed: changes=%d val=%v", changes, val.Peek())
	}
	// Moving to button then outside settles exactly once.
	focusByID(t, h, "df/calendar")
	focusByID(t, h, "outside")
	if changes != 1 || val.Peek() != calendar.DateOf(2026, time.May, 2) {
		t.Fatalf("button->outside settle: changes=%d val=%v, want 1 and 2026-05-02", changes, val.Peek())
	}

	// PointerDown on calendar button dragged outside without click settles once when moving outside.
	focusByID(t, h, "df/day")
	h.Type("1")
	h.Settle()
	btn, _ := h.Find("df/calendar")
	outside, _ := h.Find("outside")
	h.Drag(btn.Bounds().Center(), outside.Bounds().Center(), 2)
	h.Settle()
	if changes != 1 {
		t.Fatalf("drag away from calendar button committed before outside blur: changes=%d", changes)
	}
	focusByID(t, h, "outside")
	if changes != 2 || val.Peek() != calendar.DateOf(2026, time.May, 1) {
		t.Fatalf("after drag-away external blur: changes=%d val=%v, want 2 and 2026-05-01", changes, val.Peek())
	}
}

func TestDateFieldPopupEditClosesAndSettles(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.May, 10))
	changes := 0
	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				calendar.DateField(val.Get(cx)).
					ID("df").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					OnChange(func(_ *core.Cx, next calendar.Date) {
						changes++
						val.Set(next)
					}).
					Element(),
				core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(24).Height(24).Build()),
			)
		}),
		460, 460,
	)

	h.Settle()
	if err := h.ClickPath("df/calendar"); err != nil {
		t.Fatalf("open popup: %v", err)
	}
	h.Settle()
	if _, ok := h.Find("df/popup"); !ok {
		t.Fatal("popup did not open")
	}

	// Same-value single-key completion on Month ("5" over existing "5") while popup is open:
	// accepted edit closes popup first and advances focus to Day consistently.
	focusByID(t, h, "df/month")
	dayNode, _ := h.Find("df/day")
	h.Type("5")
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("same-value completed digit must close popup before advancing focus")
	}
	if h.FocusedNode() != dayNode.NodeID() {
		t.Fatalf("same-value completed digit focus = %v, want df/day %v", h.FocusedNode(), dayNode.NodeID())
	}

	// Same-value full date paste while popup is open and focus is on a segment:
	// closes popup without invoking OnChange.
	if err := h.ClickPath("df/calendar"); err != nil {
		t.Fatalf("reopen popup for same-value paste: %v", err)
	}
	h.Settle()
	focusByID(t, h, "df/month")
	changesBeforePaste := changes
	if err := h.SetClipboardText("2026-05-10"); err != nil {
		t.Fatal(err)
	}
	h.SendKey(core.KeyEvent{Key: "v", Modifiers: modKeyForOS()})
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("same-value paste while popup open did not close popup")
	}
	if changes != changesBeforePaste || val.Peek() != calendar.DateOf(2026, time.May, 10) {
		t.Fatalf("same-value paste unexpectedly triggered OnChange: delta=%d val=%v", changes-changesBeforePaste, val.Peek())
	}

	// Reopen popup, focus Year segment, Delete closes popup first without exposing Incomplete yet.
	if err := h.ClickPath("df/calendar"); err != nil {
		t.Fatalf("reopen popup: %v", err)
	}
	h.Settle()
	focusByID(t, h, "df/year")
	if _, ok := h.Find("df/popup"); !ok {
		t.Fatal("focusing segment while popup open should not prematurely close popup")
	}
	h.Press(core.KeyDelete)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("accepted Delete edit on segment must close popup")
	}
	if root, _ := h.Find("df"); root.Invalid() {
		t.Fatal("Delete alone while staying on field must not yet expose Incomplete")
	}

	// Reopen popup while Year is empty, focus empty Year, and press Delete:
	// zero-change rejection must keep popup open!
	if err := h.ClickPath("df/calendar"); err != nil {
		t.Fatalf("reopen popup with empty year: %v", err)
	}
	h.Settle()
	focusByID(t, h, "df/year")
	h.Press(core.KeyDelete)
	h.Settle()
	if _, ok := h.Find("df/popup"); !ok {
		t.Fatal("Delete on already-empty segment is a zero-change rejection and must not close popup")
	}

	// Focusing df/calendar button while popup is open and pressing Enter / Space toggles popup closed.
	focusByID(t, h, "df/calendar")
	h.Press(core.KeyEnter)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("Enter on focused calendar button did not toggle open popup closed")
	}
	h.Press(core.KeySpace)
	h.Settle()
	if _, ok := h.Find("df/popup"); !ok {
		t.Fatal("Space on focused calendar button did not reopen popup")
	}
	focusByID(t, h, "df/calendar")
	h.Press(core.KeySpace)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("Space on focused calendar button did not toggle open popup closed")
	}

	// Subsequent blur outside triggers unique settle exposing Incomplete date.
	focusByID(t, h, "outside")
	root, _ := h.Find("df")
	if !root.Invalid() || !strings.Contains(root.ValueText(), "Incomplete date") {
		t.Fatalf("subsequent outside blur did not expose Incomplete: invalid=%v vt=%q", root.Invalid(), root.ValueText())
	}

	// Reopening popup over an already-invalid draft (invalidIncomplete, activeBuf empty)
	// and pressing plain Enter on a segment closes popup even when commitEvaluated returns false.
	if err := h.ClickPath("df/calendar"); err != nil {
		t.Fatalf("reopen popup over invalidIncomplete draft: %v", err)
	}
	h.Settle()
	focusByID(t, h, "df/year")
	h.Press(core.KeyEnter)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("plain Enter on dirty invalid draft while popup open did not close popup")
	}
}

func TestDateFieldPopupBackspaceFocusFromButton(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.May, 15))
	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.DateField(val.Get(cx)).
				ID("df").
				Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
				OnChange(func(_ *core.Cx, next calendar.Date) { val.Set(next) }).
				Element()
		}),
		460, 460,
	)

	h.Settle()
	// Open from calendar button.
	if err := h.ClickPath("df/calendar"); err != nil {
		t.Fatalf("open from button: %v", err)
	}
	h.Settle()
	// Move focus to Day segment while popup is open; Backspace trims "15"->"1", closes popup,
	// and focus MUST remain on Day (RestoreFocus must not steal focus back to calendar button).
	focusByID(t, h, "df/day")
	dayNode, _ := h.Find("df/day")
	h.Press(core.KeyBackspace)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("Backspace edit must close popup")
	}
	if h.FocusedNode() != dayNode.NodeID() {
		t.Fatalf("focus after Backspace = %v, want df/day %v", h.FocusedNode(), dayNode.NodeID())
	}
	// Next digit "9" lands on Day and commits 2026-05-19.
	h.Type("9")
	h.Settle()
	if val.Peek() != calendar.DateOf(2026, time.May, 19) {
		t.Fatalf("next digit after button-opened popup Backspace committed %v, want 2026-05-19", val.Peek())
	}
}

func TestDateFieldPopupBackspaceFocusFromAltDown(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.May, 15))
	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.DateField(val.Get(cx)).
				ID("df").
				Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
				OnChange(func(_ *core.Cx, next calendar.Date) { val.Set(next) }).
				Element()
		}),
		460, 460,
	)

	h.Settle()
	// Open via Alt+Down from Month segment.
	focusByID(t, h, "df/month")
	h.Press(core.KeyDown, core.ModifierAlt)
	h.Settle()
	// Move focus to Day segment while popup is open; Backspace closes popup without stealing focus to Month.
	focusByID(t, h, "df/day")
	dayNode, _ := h.Find("df/day")
	h.Press(core.KeyBackspace)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("Backspace edit must close popup")
	}
	if h.FocusedNode() != dayNode.NodeID() {
		t.Fatalf("focus after Backspace = %v, want df/day %v", h.FocusedNode(), dayNode.NodeID())
	}
	h.Type("8")
	h.Settle()
	if val.Peek() != calendar.DateOf(2026, time.May, 18) {
		t.Fatalf("next digit after Alt+Down popup Backspace committed %v, want 2026-05-18", val.Peek())
	}
}

func TestDateFieldPopupTriggerFocus(t *testing.T) {
	t.Parallel()

	userRef := core.NewRef()
	val := core.NewState(calendar.DateOf(2026, time.May, 10))
	minDate := core.NewState(calendar.Date{})
	maxDate := core.NewState(calendar.Date{})
	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.DateField(val.Get(cx)).
				ID("df").
				Ref(userRef).
				Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
				Min(minDate.Get(cx)).
				Max(maxDate.Get(cx)).
				OnChange(func(_ *core.Cx, next calendar.Date) { val.Set(next) }).
				Element()
		}),
		460, 460,
	)

	h.Settle()
	root, _ := h.Find("df")
	if userRef.NodeID() != root.NodeID() {
		t.Fatalf("user .Ref(r) was overwritten: userRef=%v root=%v", userRef.NodeID(), root.NodeID())
	}

	// Open from button -> auto-focuses active day cell; Escape restores focus to button.
	btn, _ := h.Find("df/calendar")
	if err := h.ClickPath("df/calendar"); err != nil {
		t.Fatalf("click button: %v", err)
	}
	h.Settle()
	cell, ok := h.Find(popupCalendarDayPath("2026-05-10"))
	if !ok || h.FocusedNode() != cell.NodeID() {
		t.Fatalf("popup mount did not focus active day cell: ok=%v focused=%v want=%v", ok, h.FocusedNode(), cell.NodeID())
	}
	h.Press(core.KeyEscape)
	h.Settle()
	if h.FocusedNode() != btn.NodeID() {
		t.Fatalf("Escape after button open restored focus to %v, want button %v", h.FocusedNode(), btn.NodeID())
	}

	// Open via Alt+Down from Day segment -> Escape restores focus to Day segment.
	focusByID(t, h, "df/day")
	dayNode, _ := h.Find("df/day")
	h.Press(core.KeyDown, core.ModifierAlt)
	h.Settle()
	cell2, ok := h.Find(popupCalendarDayPath("2026-05-10"))
	if !ok || h.FocusedNode() != cell2.NodeID() {
		t.Fatalf("Alt+Down popup mount did not focus active day cell: ok=%v focused=%v want=%v", ok, h.FocusedNode(), cell2.NodeID())
	}
	h.Press(core.KeyEscape)
	h.Settle()
	if h.FocusedNode() != dayNode.NodeID() {
		t.Fatalf("Escape after Alt+Down open restored focus to %v, want df/day %v", h.FocusedNode(), dayNode.NodeID())
	}

	// Inverted Min > Max focuses the grid container itself on popup mount.
	minDate.Set(calendar.DateOf(2026, time.December, 1))
	maxDate.Set(calendar.DateOf(2026, time.January, 1))
	h.Settle()
	if err := h.ClickPath("df/calendar"); err != nil {
		t.Fatalf("click button under inverted bounds: %v", err)
	}
	h.Settle()
	grid, ok := h.Find("df/popup/calendar/grid")
	if !ok || h.FocusedNode() != grid.NodeID() {
		t.Fatalf("inverted popup mount did not focus grid container: ok=%v focused=%v want=%v", ok, h.FocusedNode(), grid.NodeID())
	}
}

func TestDateFieldPopupConsumeOutsideClick(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.May, 10))
	outsideClicks := 0
	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				calendar.DateField(val.Get(cx)).
					ID("df").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					OnChange(func(_ *core.Cx, next calendar.Date) { val.Set(next) }).
					Element(),
				core.Div(core.Text("Outside")).
					ID("outside").
					Focusable(true).
					OnClick(func(*core.Cx) { outsideClicks++ }).
					Style(core.NewStyle().Width(120).Height(32).MarginTop(340).Build()),
			).Style(core.NewStyle().Padding(12).Build())
		}),
		460, 480,
	)

	h.Settle()
	// Open popup, click outside: ConsumeOutsideClick dismisses popup without clicking/focusing outside target.
	if err := h.ClickPath("df/calendar"); err != nil {
		t.Fatalf("open popup: %v", err)
	}
	h.Settle()
	outside, _ := h.Find("outside")
	h.ClickAt(outside.Bounds().Center())
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("outside click did not dismiss popup")
	}
	if outsideClicks != 0 || h.FocusedNode() == outside.NodeID() {
		t.Fatalf("ConsumeOutsideClick leaked to outside target: clicks=%d focused=%v outside=%v", outsideClicks, h.FocusedNode(), outside.NodeID())
	}

	// Valid external semantic action while popup is open:
	// First call dismisses popup and returns blocked (false); second call executes.
	if err := h.ClickPath("df/calendar"); err != nil {
		t.Fatalf("reopen popup: %v", err)
	}
	h.Settle()
	if h.PerformAction("df/day", "increment", "") {
		t.Fatal("first external semantic action while popup open must be blocked by overlay")
	}
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("first external semantic action did not dismiss popup")
	}
	if val.Peek() != calendar.DateOf(2026, time.May, 10) {
		t.Fatalf("blocked semantic action mutated value to %v", val.Peek())
	}
	if !h.PerformAction("df/day", "increment", "") {
		t.Fatal("second semantic action after dismissal must succeed")
	}
	h.Settle()
	if val.Peek() != calendar.DateOf(2026, time.May, 11) {
		t.Fatalf("second semantic action committed %v, want 2026-05-11", val.Peek())
	}

	// Illegal external semantic actions while popup is open are ALSO gated by Core overlay:
	// first call dismisses popup and returns false without mutating value or invalid state.
	for _, action := range []struct {
		target string
		val    string
	}{
		{"df", "2026-02-30"},
		{"df/day", "99"},
	} {
		if err := h.ClickPath("df/calendar"); err != nil {
			t.Fatalf("reopen popup for illegal action %s=%s: %v", action.target, action.val, err)
		}
		h.Settle()
		if h.PerformAction(action.target, "set_value", action.val) {
			t.Fatalf("illegal external action %s=%s returned true while popup open", action.target, action.val)
		}
		h.Settle()
		if _, ok := h.Find("df/popup"); ok {
			t.Fatalf("illegal external action %s=%s did not dismiss popup via Core gating", action.target, action.val)
		}
		if val.Peek() != calendar.DateOf(2026, time.May, 11) {
			t.Fatalf("illegal external action mutated value to %v", val.Peek())
		}
		if root, _ := h.Find("df"); root.Invalid() {
			t.Fatalf("gated illegal external action marked field invalid: vt=%q", root.ValueText())
		}
	}
}

func TestDateFieldPopupSameDateAccept(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.May, 10))
	changes := 0
	var drafts []bool
	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.DateField(val.Get(cx)).
				ID("df").
				Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
				OnChange(func(_ *core.Cx, next calendar.Date) {
					changes++
					val.Set(next)
				}).
				OnDraftChange(func(_ *core.Cx, pending bool) {
					drafts = append(drafts, pending)
				}).
				Element()
		}),
		460, 460,
	)

	h.Settle()
	// Move to February (commits 2026-02-10), then enter invalid day 30 so committed stays 2026-02-10 with dirty draft.
	focusByID(t, h, "df/month")
	h.Type("02")
	h.Settle()
	focusByID(t, h, "df/day")
	h.Type("30")
	h.Settle()
	changesBefore := changes
	drafts = nil
	if err := h.ClickPath("df/calendar"); err != nil {
		t.Fatalf("open popup: %v", err)
	}
	h.Settle()
	// Selecting same committed date (2026-02-10) in popup: OnChange=0, clears dirty draft -> OnDraftChange(false), closes popup.
	if err := h.ClickPath(popupCalendarDayPath("2026-02-10")); err != nil {
		t.Fatalf("click same date in popup: %v", err)
	}
	h.Settle()
	if changes != changesBefore {
		t.Fatalf("same-date accept invoked OnChange: delta=%d", changes-changesBefore)
	}
	if !slices.Equal(drafts, []bool{false}) {
		t.Fatalf("same-date accept drafts = %v, want [false]", drafts)
	}
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("same-date accept did not close popup")
	}
	if root, _ := h.Find("df"); root.Invalid() {
		t.Fatal("same-date accept did not clear invalid draft state")
	}
}

func TestDateFieldPopupSelection(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.May, 10))
	blocked := calendar.DateOf(2026, time.May, 12)
	var trace []string
	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.DateField(val.Get(cx)).
				ID("df").
				Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
				Min(calendar.DateOf(2026, time.May, 5)).
				Max(calendar.DateOf(2026, time.May, 25)).
				Unavailable(func(d calendar.Date) bool { return d == blocked }).
				OnChange(func(_ *core.Cx, next calendar.Date) {
					trace = append(trace, "change:"+next.String())
					val.Set(next)
				}).
				OnDraftChange(func(_ *core.Cx, pending bool) {
					if pending {
						trace = append(trace, "draft:true")
					} else {
						trace = append(trace, "draft:false")
					}
				}).
				Element()
		}),
		460, 460,
	)

	h.Settle()
	// Enter incomplete draft first so selecting a date from popup produces OnChange -> OnDraftChange(false) -> close.
	focusByID(t, h, "df/year")
	h.Type("202")
	h.Settle()
	trace = nil

	if err := h.ClickPath("df/calendar"); err != nil {
		t.Fatalf("open popup: %v", err)
	}
	h.Settle()

	// Unavailable date (May 12) and out-of-range date (May 2) do not close popup or commit.
	if err := h.ClickPath(popupCalendarDayPath("2026-05-12")); err != nil {
		t.Fatalf("click unavailable day: %v", err)
	}
	h.Settle()
	if _, ok := h.Find("df/popup"); !ok {
		t.Fatal("clicking Unavailable day closed popup")
	}
	if err := h.ClickPath(popupCalendarDayPath("2026-05-02")); err != nil {
		t.Fatalf("click out-of-range day: %v", err)
	}
	h.Settle()
	if _, ok := h.Find("df/popup"); !ok {
		t.Fatal("clicking out-of-range day closed popup")
	}

	// Clicking a distinct valid day (May 15) must commit, emit OnChange -> OnDraftChange(false),
	// close popup, restore focus to calendar button, and record ZERO headless errors (no errInvalidFocusTarget).
	btn, _ := h.Find("df/calendar")
	if err := h.ClickPath(popupCalendarDayPath("2026-05-15")); err != nil {
		t.Fatalf("click valid day 2026-05-15: %v", err)
	}
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("selecting valid day did not close popup")
	}
	if val.Peek() != calendar.DateOf(2026, time.May, 15) {
		t.Fatalf("selected value = %v, want 2026-05-15", val.Peek())
	}
	wantTrace := []string{"change:2026-05-15", "draft:false"}
	if !slices.Equal(trace, wantTrace) {
		t.Fatalf("selection callback order = %v, want %v", trace, wantTrace)
	}
	if h.FocusedNode() != btn.NodeID() {
		t.Fatalf("focus after popup selection = %v, want button %v", h.FocusedNode(), btn.NodeID())
	}
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("popup selection produced unexpected errors (e.g. errInvalidFocusTarget): %v", errs)
	}

	t.Run("outside_month_click_and_drag_cancel", func(t *testing.T) {
		t.Parallel()

		oVal := core.NewState(calendar.DateOf(2026, time.May, 10))
		oh := newFieldTestHost(t,
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.DateField(oVal.Get(cx)).
					ID("df").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					OnChange(func(_ *core.Cx, next calendar.Date) { oVal.Set(next) }).
					Element()
			}),
			460, 460,
		)

		oh.Settle()
		// 1. Same-frame ClickPath on next-month selectable outside-month cell (2026-06-01)
		// commits, closes popup, restores focus to calendar button, and records ZERO errors.
		btnNode, _ := oh.Find("df/calendar")
		if err := oh.ClickPath("df/calendar"); err != nil {
			t.Fatalf("open popup for next-month outside cell: %v", err)
		}
		oh.Settle()
		if err := oh.ClickPath(popupCalendarDayPath("2026-06-01")); err != nil {
			t.Fatalf("click outside-month cell 2026-06-01: %v", err)
		}
		oh.Settle()
		if _, ok := oh.Find("df/popup"); ok {
			t.Fatal("clicking outside-month cell 2026-06-01 did not close popup")
		}
		if oVal.Peek() != calendar.DateOf(2026, time.June, 1) {
			t.Fatalf("outside-month click committed %v, want 2026-06-01", oVal.Peek())
		}
		if oh.FocusedNode() != btnNode.NodeID() {
			t.Fatalf("focus after outside-month selection = %v, want button %v", oh.FocusedNode(), btnNode.NodeID())
		}
		if errs := oh.Errors(); len(errs) != 0 {
			t.Fatalf("outside-month selection produced unexpected errors: %v", errs)
		}

		// 2. Same-frame ClickPath on previous-month selectable outside-month cell (2026-05-31 in June grid).
		if err := oh.ClickPath("df/calendar"); err != nil {
			t.Fatalf("open popup for prev-month outside cell: %v", err)
		}
		oh.Settle()
		if err := oh.ClickPath(popupCalendarDayPath("2026-05-31")); err != nil {
			t.Fatalf("click outside-month cell 2026-05-31: %v", err)
		}
		oh.Settle()
		if _, ok := oh.Find("df/popup"); ok {
			t.Fatal("clicking outside-month cell 2026-05-31 did not close popup")
		}
		if oVal.Peek() != calendar.DateOf(2026, time.May, 31) {
			t.Fatalf("prev-month outside click committed %v, want 2026-05-31", oVal.Peek())
		}
		if errs := oh.Errors(); len(errs) != 0 {
			t.Fatalf("prev-month outside selection produced unexpected errors: %v", errs)
		}

		// 3. Split-frame PointerDown on outside-month cell -> Settle -> drag away -> PointerUp:
		// focus stays anchored on hostRef (in-month focused day), no month jump, no selection, zero errors.
		oVal.Set(calendar.DateOf(2026, time.May, 10))
		oh.Settle()
		if err := oh.ClickPath("df/calendar"); err != nil {
			t.Fatalf("open popup for drag-cancel check: %v", err)
		}
		oh.Settle()
		hostCell, ok := oh.Find(popupCalendarDayPath("2026-05-10"))
		if !ok || oh.FocusedNode() != hostCell.NodeID() {
			t.Fatalf("initial popup focus = %v, want hostRef 2026-05-10 (%v, ok=%v)", oh.FocusedNode(), hostCell.NodeID(), ok)
		}
		outsideCell, ok := oh.Find(popupCalendarDayPath("2026-06-01"))
		if !ok {
			t.Fatal("2026-06-01 outside-month cell missing from May 2026 grid")
		}
		oh.SendPointer(core.PointerEvent{
			Phase:     core.PointerDown,
			Type:      core.PointerMouse,
			Primary:   true,
			PointerID: core.MousePointerID,
			Button:    core.PointerButtonPrimary,
			Position:  outsideCell.Bounds().Center(),
		})
		oh.Settle()
		if _, ok := oh.Find("df/popup"); !ok {
			t.Fatal("PointerDown on outside-month cell closed popup prematurely")
		}
		if oh.FocusedNode() != hostCell.NodeID() {
			t.Fatalf("PointerDown on outside-month cell shifted focus to %v, want hostRef %v", oh.FocusedNode(), hostCell.NodeID())
		}
		oh.SendPointer(core.PointerEvent{
			Phase:     core.PointerMove,
			Type:      core.PointerMouse,
			Primary:   true,
			PointerID: core.MousePointerID,
			Position:  hostCell.Bounds().Center(),
		})
		oh.SendPointer(core.PointerEvent{
			Phase:     core.PointerUp,
			Type:      core.PointerMouse,
			Primary:   true,
			PointerID: core.MousePointerID,
			Button:    core.PointerButtonPrimary,
			Position:  hostCell.Bounds().Center(),
		})
		oh.Settle()
		if _, ok := oh.Find("df/popup"); !ok {
			t.Fatal("drag-cancel PointerUp unexpectedly closed popup")
		}
		if oVal.Peek() != calendar.DateOf(2026, time.May, 10) {
			t.Fatalf("drag-cancel unexpectedly committed %v, want 2026-05-10", oVal.Peek())
		}
		if oh.FocusedNode() != hostCell.NodeID() {
			t.Fatalf("after drag-cancel PointerUp focus = %v, want hostRef %v", oh.FocusedNode(), hostCell.NodeID())
		}
		if errs := oh.Errors(); len(errs) != 0 {
			t.Fatalf("split-frame outside-month drag-cancel produced unexpected errors: %v", errs)
		}
	})
}

func TestDateFieldPopupLifecycle(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.May, 10))
	hidden := core.NewState(false)
	selfDisabled := core.NewState(false)
	selfReadOnly := core.NewState(false)
	fieldDisabled := core.NewState(false)
	fieldReadOnly := core.NewState(false)
	fieldInvalid := core.NewState(true)
	changes := 0

	h := newFieldTestHost(t,
		core.Func(func(cx *core.Cx) core.Element {
			return core.Div(
				widgets.Field("Birth date",
					calendar.DateField(val.Get(cx)).
						ID("df").
						Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
						Disabled(selfDisabled.Get(cx)).
						ReadOnly(selfReadOnly.Get(cx)).
						OnChange(func(_ *core.Cx, next calendar.Date) {
							changes++
							val.Set(next)
						}).
						Element(),
				).
					Note("Must be valid").
					Required(true).
					Invalid(fieldInvalid.Get(cx)).
					Disabled(fieldDisabled.Get(cx)).
					ReadOnly(fieldReadOnly.Get(cx)).
					Element(),
			).Style(core.NewStyle().Hidden(hidden.Get(cx)).Build())
		}),
		460, 460,
	)

	h.Settle()

	openAndCheck := func(label string) {
		t.Helper()
		if err := h.ClickPath("df/calendar"); err != nil {
			t.Fatalf("%s: open popup: %v", label, err)
		}
		h.Settle()
		if _, ok := h.Find("df/popup"); !ok {
			t.Fatalf("%s: popup did not open", label)
		}
		btn, _ := h.Find("df/calendar")
		if expanded, has := btn.Expanded(); !has || !expanded {
			t.Fatalf("%s: calendar button Expanded=(%v,%v), want (true,true)", label, expanded, has)
		}
	}

	// 1. Verify ClearFieldContext isolates enclosing FieldContext from popup Calendar.
	openAndCheck("clear_field_context")
	ax := h.AccessibilityTree()
	if popupCal := ax.Find("df/popup/calendar"); popupCal == nil || len(popupCal.LabelledBy) != 0 || len(popupCal.DescribedBy) != 0 || popupCal.Invalid || popupCal.Required {
		t.Fatalf("popup Calendar leaked enclosing FieldContext: %+v", popupCal)
	}
	h.Press(core.KeyEscape)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("Escape did not dismiss popup")
	}

	// 2. DismissOnHidden closes popup and unhiding does not resurrect it.
	openAndCheck("dismiss_on_hidden")
	hidden.Set(true)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("hiding anchor did not dismiss popup")
	}
	hidden.Set(false)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("unhiding anchor resurrected popup")
	}

	// 3. Ancestor widgets.Field.Disabled(true) closes popup via DismissOnDisabled(true),
	// preserves un-settled pending/incomplete draft without committing or exposing Incomplete,
	// and re-enabling does not resurrect popup.
	fieldInvalid.Set(false)
	h.Settle()
	focusByID(t, h, "df/year")
	h.Type("202")
	h.Settle()
	changesBeforeDis := changes
	fieldDisabled.Set(true)
	h.Settle()
	assertSegRawValueText(t, h, "df/year", "202")
	if root, _ := h.Find("df"); root.Invalid() || changes != changesBeforeDis {
		t.Fatalf("ancestor Field.Disabled settled pending incomplete draft: invalid=%v vt=%q changes=%d",
			root.Invalid(), root.ValueText(), changes-changesBeforeDis)
	}
	fieldDisabled.Set(false)
	h.Settle()
	assertSegRawValueText(t, h, "df/year", "202")
	// Restore clean year and verify ancestor Field.Disabled closes an open popup without resurrecting.
	focusByID(t, h, "df/year")
	h.Type("6")
	h.Settle()
	openAndCheck("ancestor_field_disabled")
	fieldDisabled.Set(true)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("ancestor Field.Disabled(true) did not dismiss popup via DismissOnDisabled")
	}
	fieldDisabled.Set(false)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("re-enabling ancestor Field resurrected popup")
	}

	// 4. Self Disabled closes popup and re-enabling does not resurrect it.
	openAndCheck("self_disabled")
	selfDisabled.Set(true)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("self Disabled(true) did not close popup")
	}
	selfDisabled.Set(false)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("re-enabling self Disabled resurrected popup")
	}

	// 5. Inherited Field.ReadOnly(true) closes popup without resurrecting,
	// and calendar button stays physically focusable with Disabled=true, Expanded=false, Activate blocked.
	openAndCheck("inherited_field_readonly")
	fieldReadOnly.Set(true)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("inherited Field.ReadOnly(true) did not close popup")
	}
	btn, _ := h.Find("df/calendar")
	if !btn.Disabled() {
		t.Fatal("ReadOnly calendar button must expose semantic Disabled=true")
	}
	if expanded, has := btn.Expanded(); !has || expanded {
		t.Fatalf("ReadOnly calendar button Expanded=(%v,%v), want (false,true)", expanded, has)
	}
	h.Focus(btn.NodeID())
	h.Settle()
	if h.FocusedNode() != btn.NodeID() {
		t.Fatalf("ReadOnly calendar button must remain physically focusable: focused=%v want=%v", h.FocusedNode(), btn.NodeID())
	}
	if h.PerformAction("df/calendar", "activate", "") {
		t.Fatal("ReadOnly calendar button semantic Activate must return false (semActionDisabled)")
	}
	fieldReadOnly.Set(false)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("clearing Field.ReadOnly resurrected popup")
	}

	// 6. Self ReadOnly(true) also closes popup and blocks Alt+Down without resurrecting.
	openAndCheck("self_readonly")
	selfReadOnly.Set(true)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("self ReadOnly(true) did not close popup")
	}
	focusByID(t, h, "df/day")
	h.Press(core.KeyDown, core.ModifierAlt)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("Alt+Down opened popup while ReadOnly")
	}
	selfReadOnly.Set(false)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("clearing self ReadOnly resurrected popup")
	}

	// 7. Opening via Alt+Down from a segment then focusing df/calendar and pressing Enter or Space
	// must close the popup without reopening via same-frame OnDismiss->OnClick or poisoning dismissTicket
	// for subsequent ancestor Field.Disabled / Hidden transitions.
	for _, key := range []core.KeyName{core.KeyEnter, core.KeySpace} {
		focusByID(t, h, "df/year")
		h.Press(core.KeyDown, core.ModifierAlt)
		h.Settle()
		if _, ok := h.Find("df/popup"); !ok {
			t.Fatalf("Alt+Down before %s did not open popup", key)
		}
		focusByID(t, h, "df/calendar")
		h.Press(key)
		h.Settle()
		if _, ok := h.Find("df/popup"); ok {
			t.Fatalf("pressing %s on focused df/calendar after Alt+Down reopened popup", key)
		}
	}
	// Verify dismissTicket was not poisoned: reopen and dismiss via ancestor Field.Disabled(true) and Hidden(true).
	openAndCheck("post_alt_down_toggle_disabled")
	fieldDisabled.Set(true)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("ancestor Field.Disabled(true) after Alt+Down toggle did not dismiss popup")
	}
	fieldDisabled.Set(false)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("restoring ancestor Field.Disabled(false) after Alt+Down toggle resurrected popup")
	}
	openAndCheck("post_alt_down_toggle_hidden")
	hidden.Set(true)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("Hidden(true) after Alt+Down toggle did not dismiss popup")
	}
	hidden.Set(false)
	h.Settle()
	if _, ok := h.Find("df/popup"); ok {
		t.Fatal("restoring Hidden(false) after Alt+Down toggle resurrected popup")
	}

	// 8. Private DateField popup propagates Private() to Popover and Calendar and leaks zero dates when Redacted.
	privHost := newFieldTestHost(t,
		calendar.DateField(calendar.DateOf(2026, time.May, 10)).
			ID("pdf").
			Private().
			Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
			Element(),
		460, 460,
	)
	privHost.Settle()
	if err := privHost.ClickPath("pdf/calendar"); err != nil {
		t.Fatalf("open private popup: %v", err)
	}
	privHost.Settle()
	red := privHost.SemanticTree().Redacted()
	popNode, ok := red.Find("pdf/popup")
	if !ok || popNode.Label() != "" {
		t.Fatalf("redacted private popup ok=%v label=%q", ok, popNode.Label())
	}
	for node := range red.Root().Descendants() {
		for _, s := range []string{node.ID(), node.Label(), node.Value(), node.ValueText()} {
			if strings.Contains(s, "2026") {
				t.Fatalf("redacted private popup leaked year via %q on node %q", s, node.ID())
			}
		}
	}
}

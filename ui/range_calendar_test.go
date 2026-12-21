package ui

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func inRangeModes(t *testing.T, w, h float32, test func(t *testing.T, headless func(*testing.T, View) *Headless)) {
	t.Helper()
	for _, verify := range []bool{false, true} {
		name := "plain"
		if verify {
			name = "verify"
		}
		t.Run(name, func(t *testing.T) {
			test(t, func(t *testing.T, v View) *Headless {
				hd := NewHeadless(v, HeadlessOptions{Width: w, Height: h, verifyIncremental: verify})
				t.Cleanup(hd.Close)
				return hd
			})
		})
	}
}

func TestRangeCalendarDayContentDirection(t *testing.T) {
	inRangeModes(t, 640, 420, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		for _, tc := range []struct{ parent, local, want LayoutDirection }{
			{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft, LayoutDirectionRightToLeft},
			{LayoutDirectionRightToLeft, LayoutDirectionAutomatic, LayoutDirectionRightToLeft},
			{LayoutDirectionRightToLeft, LayoutDirectionLeftToRight, LayoutDirectionLeftToRight},
		} {
			var got LayoutDirection
			h := headless(t, newView(func(*Cx) Element {
				return Div().LayoutDirection(tc.parent).Child(
					RangeCalendar("rc", DateRange{}).LayoutDirection(tc.local).
						DayContent(func(cx *Cx, _ Date, _ RangeDayState) Element {
							got = cx.LayoutDirection()
							return nil
						}),
				)
			}))
			noErrors(t, h)
			if got != tc.want {
				t.Errorf("parent %v, local %v: day direction %v, want %v", tc.parent, tc.local, got, tc.want)
			}
		}
	})
}

func TestRangeCalendarTwoStepHoverAndReverseNormalization(t *testing.T) {
	inRangeModes(t, 640, 420, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var value DateRange
		var changes []DateRange
		states := make(map[Date]RangeDayState)
		view := newView(func(*Cx) Element {
			return RangeCalendar("rc", value).
				Locale(Locale{RegionalFormat: "en-US"}).
				DayContent(func(_ *Cx, d Date, st RangeDayState) Element {
					states[d] = st
					return nil
				}).
				OnChange(func(_ *Cx, r DateRange) {
					value = r
					changes = append(changes, r)
				})
		})
		h := headless(t, view)
		noErrors(t, h)

		// Default 2 months should show grid and grid-1.
		if h.Find("rc/grid") == nil || h.Find("rc/grid-1") == nil {
			t.Fatalf("expected 2 visible grids, got grid=%v grid-1=%v", h.Find("rc/grid"), h.Find("rc/grid-1"))
		}

		// Step 1: pick anchor (no OnChange yet).
		today := DateFromTime(h.App().calendarNow())
		d1 := DateOf(today.Year(), today.Month(), 10)
		d2 := DateOf(today.Year(), today.Month(), 15)
		dMid := DateOf(today.Year(), today.Month(), 12)
		dBefore := DateOf(today.Year(), today.Month(), 5)

		must(t, h.Click("rc/grid/"+d1.String()))
		if len(changes) != 0 {
			t.Fatalf("picking first anchor unexpectedly fired OnChange: %v", changes)
		}
		if st := states[d1]; !st.Selected || !st.InRange || !st.RangeStart || !st.RangeEnd || !st.Preview {
			t.Fatalf("anchor state after 1st click = %+v", st)
		}

		// Hover forward drives live preview.
		must(t, h.Hover("rc/grid/"+d2.String()))
		if st := states[dMid]; !st.InRange || !st.Preview || st.Selected {
			t.Fatalf("hovered mid day state = %+v", st)
		}
		if st := states[d2]; !st.InRange || !st.RangeEnd || !st.Preview || st.Selected {
			t.Fatalf("hovered end day state = %+v", st)
		}

		// Hover backward (reverse) previews [dBefore, d1].
		must(t, h.Hover("rc/grid/"+dBefore.String()))
		if !states[dBefore].RangeStart || !states[dBefore].Preview || !states[d1].RangeEnd || states[d2].InRange {
			t.Fatalf("reverse hover mismatch: before=%+v d1=%+v d2=%+v", states[dBefore], states[d1], states[d2])
		}

		// Leaving window clears hover preview back to [d1, d1].
		h.LeaveWindow()
		if states[dBefore].InRange || !states[d1].RangeStart || !states[d1].RangeEnd {
			t.Fatalf("leave window did not reset hover preview: before=%+v d1=%+v", states[dBefore], states[d1])
		}

		// Step 2: reverse click completes and normalizes range [dBefore, d1].
		must(t, h.Click("rc/grid/"+dBefore.String()))
		want1 := DateRangeOf(dBefore, d1)
		if !slices.Equal(changes, []DateRange{want1}) || value != want1 {
			t.Fatalf("reverse commit changes=%v value=%v want=%v", changes, value, want1)
		}
		if st := states[dMid]; st.InRange || st.Preview {
			t.Fatalf("stale day after commit = %+v", st)
		}
		if !states[dBefore].Selected || !states[d1].Selected || !states[DateOf(today.Year(), today.Month(), 7)].Selected {
			t.Fatalf("committed range days should be Selected: before=%+v d1=%+v", states[dBefore], states[d1])
		}

		// Single-day range: clicking the same day twice commits [d2, d2].
		must(t, h.Click("rc/grid/"+d2.String()))
		must(t, h.Click("rc/grid/"+d2.String()))
		want2 := DateRangeOf(d2, d2)
		if len(changes) != 2 || changes[1] != want2 {
			t.Fatalf("single-day selection = %v, want %v", changes, want2)
		}
		noErrors(t, h)
	})
}

func TestRangeCalendarUnnormalizedExternalValue(t *testing.T) {
	inRangeModes(t, 640, 420, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		jan10 := DateOf(2026, time.January, 10)
		jan20 := DateOf(2026, time.January, 20)
		ext := DateRange{Start: jan20, End: jan10} // intentionally reversed literal
		view := newView(func(*Cx) Element {
			return RangeCalendar("rc", ext).Locale(Locale{RegionalFormat: "en-US"})
		})
		h := headless(t, view)
		noErrors(t, h)
		if n := h.Find("rc/grid/2026-01-10"); n == nil || !n.Selected {
			t.Fatalf("normalized start not selected: %+v", n)
		}
		if n := h.Find("rc/grid/2026-01-20"); n == nil || !n.Selected {
			t.Fatalf("normalized end not selected: %+v", n)
		}
		// Half-specified external literal behaves safely as empty.
		update(h, view, func() { ext = DateRange{Start: jan10} })
		if n := h.Find("rc/grid/2026-01-10"); n == nil || n.Selected {
			t.Fatalf("half external literal should clear selection: %+v", n)
		}
		noErrors(t, h)
	})
}

func TestRangeCalendarAdaptiveMonthsAndRelayout(t *testing.T) {
	inRangeModes(t, 340, 420, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := DateRangeOf(DateOf(2026, time.January, 15), DateOf(2026, time.February, 10))
		req := 2
		view := newView(func(*Cx) Element {
			return RangeCalendar("rc", val).Months(req).Locale(Locale{RegionalFormat: "en-US"})
		})
		h := headless(t, view)
		noErrors(t, h)

		// Narrow 340px window must converge to 1 month via passRelayout with zero overflow.
		if h.Find("rc/grid") == nil || h.Find("rc/grid-1") != nil {
			t.Fatalf("narrow 340px should show 1 month, got grid=%v grid-1=%v", h.Find("rc/grid") != nil, h.Find("rc/grid-1") != nil)
		}
		rcNode := presentedNode(h, "rc")
		if rcNode.bounds.Width > 340 {
			t.Fatalf("narrow RangeCalendar overflowed: width=%v", rcNode.bounds.Width)
		}

		// Widening window to 640px restores 2 months.
		h.Resize(640, 420, 1)
		if h.Find("rc/grid") == nil || h.Find("rc/grid-1") == nil {
			t.Fatalf("wide 640px should restore 2 months, got grid=%v grid-1=%v", h.Find("rc/grid") != nil, h.Find("rc/grid-1") != nil)
		}

		// Focusing a day in the 2nd month (click moves roving focus), then shrinking window,
		// must shift viewMonth so focus stays alive.
		must(t, h.Click("rc/grid-1/2026-02-10"))
		h.Resize(340, 420, 1)
		if h.Find("rc/grid-1") != nil || h.Focused() != "rc/grid/2026-02-10" {
			t.Fatalf("shrinking while focused in 2nd month: grid-1=%v focus=%q", h.Find("rc/grid-1") != nil, h.Focused())
		}

		// Explicit Months(3) in 640px falls back to 2 (needs ~678px for 3, fits 452px for 2),
		// and fits all 3 in 760px.
		update(h, view, func() { req = 3 })
		h.Resize(640, 420, 1)
		if h.Find("rc/grid-1") == nil || h.Find("rc/grid-2") != nil {
			t.Fatalf("Months(3) at 640px should fit 2 months: grid-1=%v grid-2=%v", h.Find("rc/grid-1") != nil, h.Find("rc/grid-2") != nil)
		}
		h.Resize(760, 420, 1)
		if h.Find("rc/grid-2") == nil {
			t.Fatalf("Months(3) at 760px should show 3 months")
		}
		noErrors(t, h)
	})
}

func TestRangeCalendarUnavailablePendingAnchor(t *testing.T) {
	inRangeModes(t, 640, 420, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		original := DateRangeOf(DateOf(2026, time.January, 2), DateOf(2026, time.January, 4))
		value := original
		anchor := DateOf(2026, time.January, 12)
		blocked := false
		changes := 0
		states := make(map[Date]RangeDayState)
		view := newView(func(*Cx) Element {
			return RangeCalendar("rc", value).
				Unavailable(func(d Date) bool { return blocked && d == anchor }).
				DayContent(func(_ *Cx, d Date, st RangeDayState) Element {
					states[d] = st
					return nil
				}).
				OnChange(func(_ *Cx, r DateRange) { value = r; changes++ })
		})
		h := headless(t, view)
		must(t, h.Click("rc/grid/2026-01-12"))
		must(t, h.Hover("rc/grid/2026-01-14"))
		if !states[anchor].Preview || !states[anchor.AddDays(2)].RangeEnd {
			t.Fatal("missing pending range before availability changed")
		}
		update(h, view, func() { blocked = true })
		if !states[anchor].Unavailable || states[anchor].Preview || states[anchor.AddDays(2)].InRange ||
			!states[original.Start].Selected || !states[original.End].Selected {
			t.Fatal("invalid anchor did not give way to the committed range")
		}
		must(t, h.Click("rc/grid/2026-01-13"))
		if st := states[anchor.AddDays(1)]; !st.Preview || !st.Selected || changes != 0 || value != original {
			t.Fatalf("new anchor = %+v, changes = %d, value = %v", st, changes, value)
		}
		must(t, h.Click("rc/grid/2026-01-14"))
		if changes != 1 || value != DateRangeOf(anchor.AddDays(1), anchor.AddDays(2)) {
			t.Fatalf("new selection: changes = %d, value = %v", changes, value)
		}
		noErrors(t, h)
	})
}

func TestRangeCalendarUnavailableContiguousAndSpan(t *testing.T) {
	inRangeModes(t, 640, 420, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := DateRangeOf(DateOf(2026, time.January, 2), DateOf(2026, time.January, 3))
		allowNonContiguous := false
		minSpan, maxSpan := 2, 5
		var changes []DateRange
		states := make(map[Date]RangeDayState)
		view := newView(func(*Cx) Element {
			return RangeCalendar("rc", val).
				Locale(Locale{RegionalFormat: "en-US"}).
				Min(DateOf(2026, time.January, 1)).Max(DateOf(2026, time.February, 20)).
				MinSpan(minSpan).MaxSpan(maxSpan).
				AllowNonContiguous(allowNonContiguous).
				Unavailable(func(d Date) bool { return d == DateOf(2026, time.January, 15) }).
				DayContent(func(_ *Cx, d Date, st RangeDayState) Element {
					states[d] = st
					return nil
				}).
				OnChange(func(_ *Cx, r DateRange) {
					val = r
					changes = append(changes, r)
				})
		})
		h := headless(t, view)
		noErrors(t, h)

		// Unavailable day cannot be picked as anchor or endpoint.
		must(t, h.Click("rc/grid/2026-01-15"))
		if states[DateOf(2026, time.January, 15)].Preview || len(changes) != 0 {
			t.Fatal("unavailable day should not become anchor")
		}

		// Pick Jan 12 as anchor; hovering Jan 18 crosses unavailable Jan 15 -> preview stops at Jan 14.
		must(t, h.Click("rc/grid/2026-01-12"))
		must(t, h.Hover("rc/grid/2026-01-18"))
		if !states[DateOf(2026, time.January, 14)].InRange || !states[DateOf(2026, time.January, 14)].RangeEnd ||
			states[DateOf(2026, time.January, 15)].InRange || states[DateOf(2026, time.January, 18)].InRange {
			t.Fatalf("contiguous preview across unavailable day failed: 14=%+v 15=%+v 18=%+v",
				states[DateOf(2026, time.January, 14)],
				states[DateOf(2026, time.January, 15)],
				states[DateOf(2026, time.January, 18)])
		}
		// Clicking across unavailable day must be rejected.
		must(t, h.Click("rc/grid/2026-01-18"))
		if len(changes) != 0 {
			t.Fatalf("non-contiguous click unexpectedly committed: %v", changes)
		}

		// Same-day click rejected because MinSpan(2).
		must(t, h.Click("rc/grid/2026-01-12"))
		if len(changes) != 0 {
			t.Fatalf("1-day range committed under MinSpan(2): %v", changes)
		}

		// Valid contiguous range within [MinSpan(2), MaxSpan(5)]: [Jan 10, Jan 12] = 3 days.
		must(t, h.Click("rc/grid/2026-01-10"))
		want1 := DateRangeOf(DateOf(2026, time.January, 10), DateOf(2026, time.January, 12))
		if !slices.Equal(changes, []DateRange{want1}) {
			t.Fatalf("valid range changes = %v, want [%v]", changes, want1)
		}

		// Exceeding MaxSpan(5) rejected: [Jan 18, Jan 24] = 7 days.
		must(t, h.Click("rc/grid/2026-01-18"))
		must(t, h.Click("rc/grid/2026-01-24"))
		if len(changes) != 1 {
			t.Fatalf("over-MaxSpan click committed: %v", changes)
		}
		// Pressing Escape cancels the anchor so we can pick cleanly again.
		must(t, h.Press("escape"))
		if states[DateOf(2026, time.January, 18)].Preview {
			t.Fatal("Escape did not cancel anchor preview")
		}

		// AllowNonContiguous(true) permits crossing Jan 15 when MaxSpan allows it.
		update(h, view, func() { allowNonContiguous = true; maxSpan = 10 })
		must(t, h.Click("rc/grid/2026-01-12"))
		must(t, h.Click("rc/grid/2026-01-18"))
		want2 := DateRangeOf(DateOf(2026, time.January, 12), DateOf(2026, time.January, 18))
		if len(changes) != 2 || changes[1] != want2 {
			t.Fatalf("AllowNonContiguous commit = %v, want %v", changes, want2)
		}
		noErrors(t, h)
	})
}

func TestRangeCalendarKeyboardCrossMonthLeapYearRTLAndEscape(t *testing.T) {
	inRangeModes(t, 640, 420, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := DateRangeOf(DateOf(2024, time.January, 30), DateOf(2024, time.January, 31))
		var months []Date
		var changes []DateRange
		pageByVisible := false
		rtl := false
		view := newView(func(*Cx) Element {
			dir := LayoutDirectionLeftToRight
			if rtl {
				dir = LayoutDirectionRightToLeft
			}
			return Div().LayoutDirection(dir).Child(
				RangeCalendar("rc", val).
					Locale(Locale{RegionalFormat: "en-US"}).
					PageByVisible(pageByVisible).
					OnVisibleMonthChange(func(_ *Cx, m Date) { months = append(months, m) }).
					OnChange(func(_ *Cx, r DateRange) { val = r; changes = append(changes, r) }),
			)
		})
		h := headless(t, view)
		noErrors(t, h)

		// Initial roving focus is on 2024-01-30; press Right -> 2024-01-31 -> seamlessly crosses into grid-1 (2024-02-01) without paging!
		h.Focus("rc/grid/2024-01-30")
		must(t, h.Press("right"))
		if got := h.Focused(); got != "rc/grid/2024-01-31" {
			t.Fatalf("focus = %q, want rc/grid/2024-01-31", got)
		}
		must(t, h.Press("right"))
		if got := h.Focused(); got != "rc/grid-1/2024-02-01" || len(months) != 0 {
			t.Fatalf("cross-month Right focus=%q months=%v, want rc/grid-1/2024-02-01 and no flip", got, months)
		}

		// Navigate across leap day Feb 29 -> Mar 1 via keyboard (shifts viewMonth to [Feb, Mar]).
		for range 3 {
			must(t, h.Press("down")) // 2024-02-01 -> 08 -> 15 -> 22
		}
		for range 6 {
			must(t, h.Press("right")) // 2024-02-22 -> 28
		}
		if got := h.Focused(); got != "rc/grid-1/2024-02-28" {
			t.Fatalf("keyboard focus to Feb 28 = %q", got)
		}
		must(t, h.Press("right"))
		if got := h.Focused(); got != "rc/grid-1/2024-02-29" || len(months) != 0 {
			t.Fatalf("leap day focus=%q months=%v", got, months)
		}
		must(t, h.Press("right"))
		if got := h.Focused(); got != "rc/grid-1/2024-03-01" || !slices.Equal(months, []Date{DateOf(2024, time.February, 1)}) {
			t.Fatalf("post-leap cross edge focus=%q months=%v", got, months)
		}

		// Two-step keyboard selection across months with Enter/Space, plus Escape cancellation.
		must(t, h.Press("enter")) // anchor = 2024-03-01
		must(t, h.Press("left"))  // 2024-02-29 (now in grid!)
		if got := h.Focused(); got != "rc/grid/2024-02-29" {
			t.Fatalf("Left back to Feb 29 focus=%q", got)
		}
		must(t, h.Press("escape")) // cancels anchor, keeps focus on 2024-02-29
		if len(changes) != 0 || h.Focused() != "rc/grid/2024-02-29" {
			t.Fatalf("Escape should cancel anchor without changing value: changes=%v focus=%q", changes, h.Focused())
		}
		must(t, h.Press("space")) // anchor = 2024-02-29
		must(t, h.Press("right")) // 2024-03-01
		must(t, h.Press("enter")) // commits [2024-02-29, 2024-03-01]
		wantLeap := DateRangeOf(DateOf(2024, time.February, 29), DateOf(2024, time.March, 1))
		if !slices.Equal(changes, []DateRange{wantLeap}) {
			t.Fatalf("keyboard leap range = %v, want [%v]", changes, wantLeap)
		}

		// Year picker open & Escape close.
		must(t, h.Click("rc/month"))
		if h.Find("rc/years") == nil {
			t.Fatal("year list did not open")
		}
		must(t, h.Press("escape"))
		if h.Find("rc/years") != nil || h.Focused() != "rc/month" {
			t.Fatalf("year list Escape failed: years=%v focus=%q", h.Find("rc/years"), h.Focused())
		}

		// PageByVisible(true) shifts by 2 months on next and previous click.
		months = nil
		update(h, view, func() { pageByVisible = true })
		must(t, h.Click("rc/next"))
		if !slices.Equal(months, []Date{DateOf(2024, time.April, 1)}) {
			t.Fatalf("PageByVisible next months = %v, want [2024-04-01]", months)
		}
		must(t, h.Click("rc/previous"))
		if !slices.Equal(months, []Date{DateOf(2024, time.April, 1), DateOf(2024, time.February, 1)}) {
			t.Fatalf("PageByVisible previous months = %v, want [2024-04-01 2024-02-01]", months)
		}

		// Verify band mirroring in LTR vs RTL on committed [2024-02-29, 2024-03-01].
		update(h, view, func() { val = wantLeap; rtl = false })
		startNodeLTR := presentedNode(h, "rc/grid/2024-02-29")
		if startNodeLTR == nil || len(startNodeLTR.children) < 2 {
			t.Fatalf("unexpected LTR start cell children: %+v", startNodeLTR)
		}
		// In LTR, Start cell's half-width band sits on the right half (X > cell.X).
		bandLTR := startNodeLTR.children[0]
		if bandLTR.bounds.X <= startNodeLTR.bounds.X {
			t.Fatalf("LTR start band should hug right edge: cell=%+v band=%+v", startNodeLTR.bounds, bandLTR.bounds)
		}

		update(h, view, func() { rtl = true })
		startNodeRTL := presentedNode(h, "rc/grid/2024-02-29")
		if startNodeRTL == nil || len(startNodeRTL.children) < 2 {
			t.Fatalf("unexpected RTL start cell children: %+v", startNodeRTL)
		}
		// In RTL, Start cell's half-width band mirrors to the left half (X == cell.X).
		bandRTL := startNodeRTL.children[0]
		if bandRTL.bounds.X != startNodeRTL.bounds.X {
			t.Fatalf("RTL start band should hug left edge: cell=%+v band=%+v", startNodeRTL.bounds, bandRTL.bounds)
		}
		// In RTL, Right moves backward (-1 day) and Left moves forward (+1 day).
		h.Focus("rc/grid-1/2024-03-01")
		must(t, h.Press("right"))
		if got := h.Focused(); got != "rc/grid/2024-02-29" {
			t.Fatalf("RTL Right focus = %q, want rc/grid/2024-02-29", got)
		}
		must(t, h.Press("left"))
		if got := h.Focused(); got != "rc/grid-1/2024-03-01" {
			t.Fatalf("RTL Left focus = %q, want rc/grid-1/2024-03-01", got)
		}
		noErrors(t, h)
	})
}

func TestRangeCalendarReadOnlyDisabledAgentAndStylegen(t *testing.T) {
	inRangeModes(t, 640, 420, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := DateRangeOf(DateOf(2026, time.May, 10), DateOf(2026, time.May, 12))
		var ref Ref
		var changes int
		readOnly := true
		disabled := false
		view := newView(func(*Cx) Element {
			return Div().ID("wrap").Private().Child(
				RangeCalendar("rc", val).
					Locale(Locale{RegionalFormat: "en-US"}).
					Label("Trip dates").
					ReadOnly(readOnly).
					Disabled(disabled).
					Margin(4).
					Ref(&ref).
					OnChange(func(_ *Cx, _ DateRange) { changes++ }),
			)
		})
		h := headless(t, view)
		noErrors(t, h)

		if n := h.Find("wrap/rc"); n == nil || n.Label != "Trip dates" || !n.Private {
			t.Fatalf("RangeCalendar semantic node = %+v", n)
		}
		if ref.ID() != "wrap/rc" {
			t.Fatalf("Ref ID = %q, want wrap/rc", ref.ID())
		}
		// ReadOnly allows focus/navigation without picking.
		must(t, h.Click("wrap/rc/grid/2026-05-15"))
		if changes != 0 {
			t.Fatalf("ReadOnly RangeCalendar changed value")
		}
		// Agent interaction on readOnly cell.
		c := hello(t, h, agent.CapMutate)
		if _, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: "wrap/rc/grid/2026-05-15", Op: agent.OpActivate}); err == nil {
			t.Fatal("ReadOnly day should not accept OpActivate")
		}

		// Turn off readOnly and verify Agent two-step OpActivate commits.
		update(h, view, func() { readOnly = false })
		must(t, act(t, h, c, "wrap/rc/grid/2026-05-15", agent.OpActivate))
		must(t, act(t, h, c, "wrap/rc/grid/2026-05-18", agent.OpActivate))
		if changes != 1 {
			t.Fatalf("Agent two-step activate changes=%d, want 1", changes)
		}

		// Disabled blocks all interaction.
		update(h, view, func() { disabled = true })
		if n := h.Find("wrap/rc"); n == nil || !n.Disabled {
			t.Fatalf("disabled RangeCalendar = %+v", n)
		}
		noErrors(t, h)
	})
}

func countFocusableGridCells(h *Headless, prefix string) (focusable []string) {
	h.do(func() {
		for _, n := range h.w.presented.focusOrder() {
			if n.role == RoleGridCell && len(n.id) > len(prefix) && n.id[:len(prefix)] == prefix {
				focusable = append(focusable, n.id)
			}
		}
	})
	return focusable
}

func TestRangeCalendarFocusPreservationAndExtremeYearPicker(t *testing.T) {
	inRangeModes(t, 700, 440, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := DateRangeOf(DateOf(2026, time.May, 10), DateOf(2026, time.June, 15))
		months := 2
		var minDate Date
		view := newView(func(*Cx) Element {
			rc := RangeCalendar("rc", val).
				Locale(Locale{RegionalFormat: "en-US"}).
				Months(months).
				OnChange(func(_ *Cx, r DateRange) { val = r })
			if !minDate.IsZero() {
				rc.Min(minDate)
			}
			return rc
		})
		h := headless(t, view)

		// 1. Focus a cell in the right month (grid-1), then shrink Months(2 -> 1):
		// viewMonth must align to 2026-06 and w.focus must migrate seamlessly to rc/grid/2026-06-15.
		must(t, h.Click("rc/grid-1/2026-06-15"))
		must(t, h.Press("escape")) // cancel anchor while keeping roving focus on 2026-06-15
		if got := h.Focused(); got != "rc/grid-1/2026-06-15" {
			t.Fatalf("right month focus = %q", got)
		}
		update(h, view, func() { months = 1 })
		if got := h.Focused(); got != "rc/grid/2026-06-15" {
			t.Fatalf("focus after shrinking Months(2->1) = %q, want rc/grid/2026-06-15", got)
		}
		if fc := countFocusableGridCells(h, "rc/grid/"); len(fc) != 1 || fc[0] != "rc/grid/2026-06-15" {
			t.Fatalf("roving focusable cells = %v", fc)
		}

		// 2. Restore Months(2), move back so 2026-06-15 sits in grid-1, then raise Min so viewMonth shifts ->
		// oldViewMonth focus migration must not drop w.focus!
		update(h, view, func() { months = 2 })
		must(t, h.Click("rc/previous"))
		must(t, h.Click("rc/grid-1/2026-06-15"))
		must(t, h.Press("escape"))
		update(h, view, func() { minDate = DateOf(2026, time.June, 1) })
		if got := h.Focused(); got != "rc/grid/2026-06-15" {
			t.Fatalf("focus after raising Min to viewMonth shift = %q, want rc/grid/2026-06-15", got)
		}

		// 3. External value change to a distant month while focused must migrate w.focus using oldViewMonth.
		update(h, view, func() {
			minDate = Date{}
			val = DateRangeOf(DateOf(2026, time.September, 3), DateOf(2026, time.September, 5))
		})
		if got := h.Focused(); got != "rc/grid/2026-09-03" {
			t.Fatalf("focus after external value jump = %q, want rc/grid/2026-09-03", got)
		}

		// 4. Extreme year picker jumps (overflowing AddMonths near 0001 and 9999) never produce zero focusedDay.
		// Start at [0001-12, 0002-01] with focusedDay in 0001-12, open right-month (0002-01) year picker and select 0001 (-12m).
		update(h, view, func() {
			val = DateRangeOf(DateOf(1, time.December, 10), DateOf(1, time.December, 12))
		})
		must(t, h.Click("rc/month-1"))
		must(t, h.Press("up"))
		must(t, h.Press("enter"))
		if fc := countFocusableGridCells(h, "rc/grid"); len(fc) == 0 {
			t.Fatal("year picker jump to year 0001 lost all focusable grid cells")
		}

		// Set [9999-01] view, flip back one month to [9998-12, 9999-01], keep focusedDay in 9999-01, open left-month (9998-12) year picker and select 9999 (+12m).
		update(h, view, func() {
			val = DateRangeOf(DateOf(lastDateYear, time.January, 10), DateOf(lastDateYear, time.January, 12))
		})
		must(t, h.Click("rc/previous"))
		must(t, h.Click("rc/grid-1/9999-01-10"))
		must(t, h.Press("escape"))
		must(t, h.Click("rc/month"))
		must(t, h.Press("down"))
		must(t, h.Press("enter"))
		if fc := countFocusableGridCells(h, "rc/grid"); len(fc) == 0 {
			t.Fatal("year picker jump to year 9999 lost all focusable grid cells")
		}
		noErrors(t, h)
	})
}

func TestRangeCalendarExtremeDatesAndNavBounds(t *testing.T) {
	inRangeModes(t, 920, 460, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := DateRangeOf(DateOf(lastDateYear, time.August, 5), DateOf(lastDateYear, time.August, 10))
		var maxDate Date
		view := newView(func(*Cx) Element {
			rc := RangeCalendar("rc", val).
				Locale(Locale{RegionalFormat: "en-US"}).
				Months(3).
				PageByVisible(true)
			if !maxDate.IsZero() {
				rc.Max(maxDate)
			}
			return rc
		})
		h := headless(t, view)

		// Click Next from 9999-08 with Months(3), PageByVisible(true): lands on [9999-10, 9999-11, 9999-12] and disables Next!
		must(t, h.Click("rc/next"))
		if h.Find("rc/grid-2/9999-12-31") == nil {
			t.Fatalf("expected 9999-12-31 in grid-2; got grid=%v grid-2=%v", h.Find("rc/grid"), h.Find("rc/grid-2"))
		}
		if nextBtn := h.Find("rc/next"); nextBtn == nil || !nextBtn.Disabled {
			t.Fatalf("rc/next at [9999-10..9999-12] must be disabled: %+v", nextBtn)
		}
		// Clicking disabled next must never wrap back to year 0001.
		_ = h.Click("rc/next")
		if h.Find("rc/grid-2/9999-12-31") == nil {
			t.Fatal("calendar wrapped away from 9999-12")
		}

		// Max in year 0001-02 with Months(3): candidate underflows AddMonths(-2) -> must clamp viewMonth to 0001-01, NOT skip Max!
		update(h, view, func() {
			val = DateRange{}
			maxDate = DateOf(1, time.February, 10)
		})
		if h.Find("rc/grid/0001-01-01") == nil || h.Find("rc/grid-1/0001-02-10") == nil {
			t.Fatalf("Max(0001-02-10) with Months(3) should start at 0001-01; grid-1/0001-02-10=%v", h.Find("rc/grid-1/0001-02-10"))
		}
		noErrors(t, h)
	})
}

func TestRangeCalendarLargeSpanContiguousFast(t *testing.T) {
	rc := RangeCalendar("rc", DateRange{})
	limit, blocked := rc.contiguousRange(DateOf(1, time.January, 1), DateOf(lastDateYear, time.December, 31))
	if blocked || limit != DateOf(lastDateYear, time.December, 31) {
		t.Fatalf("contiguousRange 9999-year span without Unavailable = (%v, %v)", limit, blocked)
	}
	rcMin := RangeCalendar("rc2", DateRange{}).Max(DateOf(5000, time.June, 1))
	limit2, blocked2 := rcMin.contiguousRange(DateOf(1, time.January, 1), DateOf(lastDateYear, time.December, 31))
	if !blocked2 || limit2 != DateOf(5000, time.June, 1) {
		t.Fatalf("contiguousRange clamped to Max = (%v, %v)", limit2, blocked2)
	}
}

func TestRangeCalendarYearPickerShrinksToSingleMonth(t *testing.T) {
	inRangeModes(t, 640, 440, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		width := float32(600)
		val := DateRangeOf(DateOf(2026, time.May, 10), DateOf(2026, time.May, 12))
		view := newView(func(*Cx) Element {
			return Div().Width(width).Child(
				RangeCalendar("rc", val).Locale(Locale{RegionalFormat: "en-US"}).Months(2),
			)
		})
		h := headless(t, view)

		// Open right-month year picker (pickMonthIdx = 1 -> title rc/month-1).
		must(t, h.Click("rc/month-1"))
		if h.Find("rc/years") == nil {
			t.Fatal("year picker did not open from month-1")
		}
		// Narrow container so effMonths drops 2 -> 1 while year picker is open.
		update(h, view, func() { width = 260 })
		must(t, h.Press("escape"))
		if h.Find("rc/years") != nil || h.Focused() != "rc/month" {
			t.Fatalf("Escape after shrinking while year picker open = years:%v focus:%q, want nil and rc/month",
				h.Find("rc/years"), h.Focused())
		}
		noErrors(t, h)
	})
}

func TestRangeCalendarEdgeInteractionsAndEndpointHoverActive(t *testing.T) {
	inRangeModes(t, 700, 460, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := DateRangeOf(DateOf(2026, time.May, 12), DateOf(2026, time.May, 16))
		allowNC := false
		readOnly := false
		disabled := false
		var minD Date
		view := newView(func(*Cx) Element {
			rc := RangeCalendar("rc", val).
				Locale(Locale{RegionalFormat: "en-US"}).
				Months(2).
				PageByVisible(true).
				AllowNonContiguous(allowNC).
				ReadOnly(readOnly).
				Disabled(disabled).
				Unavailable(func(d Date) bool { return d == DateOf(2026, time.May, 15) }).
				OnChange(func(_ *Cx, r DateRange) { val = r })
			if !minD.IsZero() {
				rc.Min(minD)
			}
			return rc
		})
		h := headless(t, view)

		var th *Theme
		h.do(func() { th = h.w.app.theme })
		accentSC := toSceneColor(th.AccentFill, 1)
		hoverSC := toSceneColor(th.AccentHover, 1)
		activeSC := toSceneColor(th.AccentActive, 1)

		cellHasBgQuad := func(id string, want scene.Color) bool {
			for _, q := range quadsIn(h, id) {
				if q.Fill == want {
					return true
				}
			}
			return false
		}

		// 1. RangeStart endpoint reflects HoverStyle and ActiveStyle (no opaque cap child blocking cell bg).
		if !cellHasBgQuad("rc/grid/2026-05-12", accentSC) {
			t.Fatalf("resting RangeStart cell missing Accent bg quad")
		}
		must(t, h.Hover("rc/grid/2026-05-12"))
		if !cellHasBgQuad("rc/grid/2026-05-12", hoverSC) {
			t.Fatalf("hovered RangeStart cell did not show AccentHover bg quad (hover=%+v)", hoverSC)
		}
		h.do(func() {
			n := h.w.presented.byID.get("rc/grid/2026-05-12")
			c := n.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: c.X, Y: c.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		})
		h.Settle()
		if !cellHasBgQuad("rc/grid/2026-05-12", activeSC) {
			t.Fatalf("pressed RangeStart cell did not show AccentActive bg quad")
		}
		h.do(func() {
			n := h.w.presented.byID.get("rc/grid/2026-05-12")
			c := n.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: c.X, Y: c.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		})
		h.Settle()

		// 2. AllowNonContiguous(true): hovering an unavailable date must NOT draw a solid endpoint cap on it.
		update(h, view, func() { val = DateRange{}; allowNC = true })
		must(t, h.Click("rc/grid/2026-05-12")) // sets anchor = 2026-05-12
		must(t, h.Hover("rc/grid/2026-05-15")) // unavailable date
		if cellHasBgQuad("rc/grid/2026-05-15", accentSC) || cellHasBgQuad("rc/grid/2026-05-15", toSceneColor(th.AccentFill.WithAlpha(0.82), 1)) {
			t.Fatal("AllowNonContiguous hover on unavailable day should not draw solid endpoint cap")
		}

		// 3. Switching ReadOnly(true) mid-anchor cancels anchor/hover preview; Disabled(true) also clears pickYear.
		update(h, view, func() { readOnly = true })
		update(h, view, func() { readOnly = false })
		// Clicking 2026-05-14 now starts a fresh anchor instead of committing [2026-05-12, 2026-05-14].
		must(t, h.Click("rc/grid/2026-05-14"))
		if !val.IsZero() {
			t.Fatalf("ReadOnly transition mid-anchor failed to clear anchor: val=%v", val)
		}
		must(t, h.Click("rc/month")) // open pickYear
		update(h, view, func() { disabled = true })
		update(h, view, func() { disabled = false })
		if h.Find("rc/years") != nil {
			t.Fatal("Disabled transition should clear pickYear")
		}

		// 4. PageUp with PageByVisible(true) approaches Min without swallowing key or getting stuck.
		update(h, view, func() {
			minD = DateOf(2026, time.May, 10)
			val = DateRangeOf(DateOf(2026, time.June, 15), DateOf(2026, time.June, 18))
		})
		h.Focus("rc/grid/2026-06-15")
		must(t, h.Press("pageup")) // 2026-06-15 - 2 months = 2026-04-15 < Min -> clamps to 2026-05-10!
		if got := h.Focused(); got != "rc/grid/2026-05-10" {
			t.Fatalf("PageUp near Min focus = %q, want rc/grid/2026-05-10", got)
		}
		noErrors(t, h)
	})
}

func TestRangeCalendarHiddenAnchoredOverlayDoesNotStealEscape(t *testing.T) {
	popOpen := true
	popDismisses := 0
	hiddenDismisses := 0
	val := DateRangeOf(DateOf(2026, time.May, 10), DateOf(2026, time.May, 15))
	v := newView(func(*Cx) Element {
		root := Div().ID("root").Column().SizeFull().Child(Text("Host"))
		if popOpen {
			root.Child(
				Popover("cal-pop").Label("Calendar").
					OnDismiss(func(*Cx) {
						popDismisses++
						popOpen = false
					}).
					Content(
						RangeCalendar("rc", val).
							Locale(Locale{RegionalFormat: "en-US"}),
					),
			)
		}
		root.Child(
			Anchored(Div().ID("hidden-overlay").Hidden(true)).
				OnDismiss(func(*Cx) { hiddenDismisses++ }),
		)
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 420, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Verify both the visible Popover layer and the topmost hidden-child Anchored layer exist.
	var layerCount int
	var topHidden bool
	h.do(func() {
		layerCount = len(h.w.presented.root.children)
		if layerCount >= 3 {
			topHidden = h.w.presented.root.children[layerCount-1].isHidden()
		}
	})
	if layerCount != 3 || !topHidden {
		t.Fatalf("expected 2 layers with hidden topmost Anchored overlay: root children=%d topHidden=%v", layerCount, topHidden)
	}

	// Open the calendar year picker, then clear focus so Escape reaches the layer scan loop.
	const calPrefix = "root/cal-pop/rc"
	must(t, h.Click(calPrefix+"/month"))
	if h.Find(calPrefix+"/years") == nil {
		t.Fatal("year picker did not open")
	}
	h.do(func() { h.w.setFocus("", false) })

	// First Escape must skip the hidden top Anchored layer and close only the calendar year picker.
	must(t, h.Press("escape"))
	if h.Find(calPrefix+"/years") != nil {
		t.Fatal("Escape did not close RangeCalendar year picker beneath hidden Anchored overlay")
	}
	if !popOpen || popDismisses != 0 || hiddenDismisses != 0 {
		t.Fatalf("first Escape dismissed outer layer prematurely: popOpen=%v popDismisses=%d hiddenDismisses=%d",
			popOpen, popDismisses, hiddenDismisses)
	}

	// Second Escape must skip the hidden top Anchored layer and dismiss the visible Popover.
	must(t, h.Press("escape"))
	if popOpen || popDismisses != 1 || hiddenDismisses != 0 {
		t.Fatalf("second Escape state: popOpen=%v popDismisses=%d hiddenDismisses=%d, want false/1/0",
			popOpen, popDismisses, hiddenDismisses)
	}
	noErrors(t, h)
}

func TestRangeCalendarUnavailableRangeBinarySearchFullSpan(t *testing.T) {
	first := DateOf(1, time.January, 1)
	last := DateOf(lastDateYear, time.December, 31)

	// Clear span takes exactly 1 call across 0001-01-01..9999-12-31 in both directions.
	for _, tc := range []struct {
		name           string
		anchor, target Date
	}{
		{"forward", first, last},
		{"backward", last, first},
	} {
		calls := 0
		rc := RangeCalendar("rc", DateRange{}).UnavailableRange(func(DateRange) bool {
			calls++
			return false
		})
		limit, blocked := rc.contiguousRange(tc.anchor, tc.target)
		// 1 call for selectable(anchor) (since Unavailable is nil) + 1 full-range check.
		if blocked || limit != tc.target || calls != 2 {
			t.Fatalf("%s clear full span: limit=%s blocked=%v calls=%d, want %s/false/2",
				tc.name, limit, blocked, calls, tc.target)
		}
	}

	// With Unavailable set for endpoints, clear full span uses strictly 1 UnavailableRange call.
	rangeCalls := 0
	rcWithDay := RangeCalendar("rc", DateRange{}).
		Unavailable(func(Date) bool { return false }).
		UnavailableRange(func(DateRange) bool {
			rangeCalls++
			return false
		})
	if limit, blocked := rcWithDay.contiguousRange(first, last); blocked || limit != last || rangeCalls != 1 {
		t.Fatalf("clear full span with day predicate: limit=%s blocked=%v rangeCalls=%d, want %s/false/1",
			limit, blocked, rangeCalls, last)
	}

	// Blocked dates across full 9,999-year span (forward and backward):
	// bisect probes <= 22, total calls <= 23 (1 full check + <= 22 bisection probes), exact limit match.
	blockCases := []struct {
		name           string
		anchor, target Date
		blockedDay     Date
		wantLimit      Date
	}{
		{"fwd_adjacent", first, last, first.AddDays(1), first},
		{"fwd_day2", first, last, first.AddDays(2), first.AddDays(1)},
		{"fwd_mid", first, last, DateOf(5000, time.June, 15), DateOf(5000, time.June, 14)},
		{"fwd_400y", first, last, DateOf(401, time.January, 1), DateOf(400, time.December, 31)},
		{"fwd_last_minus_1", first, last, last.AddDays(-1), last.AddDays(-2)},
		{"fwd_last", first, last, last, last.AddDays(-1)},
		{"bwd_adjacent", last, first, last.AddDays(-1), last},
		{"bwd_mid", last, first, DateOf(5000, time.June, 15), DateOf(5000, time.June, 16)},
		{"bwd_first_plus_1", last, first, first.AddDays(1), first.AddDays(2)},
		{"bwd_first", last, first, first, first.AddDays(1)},
	}
	for _, tc := range blockCases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			rc := RangeCalendar("rc", DateRange{}).
				Unavailable(func(d Date) bool { return d == tc.blockedDay }).
				UnavailableRange(func(r DateRange) bool {
					calls++
					return r.Contains(tc.blockedDay)
				})
			limit, blocked := rc.contiguousRange(tc.anchor, tc.target)
			if !blocked || limit != tc.wantLimit {
				t.Fatalf("got (%s, %v), want (%s, true)", limit, blocked, tc.wantLimit)
			}
			// 1 initial full-range probe + at most 22 bisection probes.
			if calls > 23 {
				t.Fatalf("calls = %d, want <= 23 (1 initial + <= 22 bisection)", calls)
			}
		})
	}

	// MaxSpan + UnavailableRange preserves spanWarn preview when clear inside MaxSpan,
	// clamps when blocked inside MaxSpan, and respects Min/Max clamping.
	calls := 0
	rcSpan := RangeCalendar("rc", DateRange{}).
		Min(DateOf(2026, time.January, 1)).
		Max(DateOf(2026, time.January, 20)).
		MaxSpan(5).
		Unavailable(func(d Date) bool { return d == DateOf(2026, time.January, 18) }).
		UnavailableRange(func(r DateRange) bool {
			calls++
			return r.Contains(DateOf(2026, time.January, 18))
		})
	if limit, blocked := rcSpan.contiguousRange(DateOf(2026, time.January, 10), DateOf(2026, time.January, 19)); blocked || limit != DateOf(2026, time.January, 19) || calls != 1 {
		t.Fatalf("MaxSpan clear inside span: limit=%s blocked=%v calls=%d", limit, blocked, calls)
	}
	if limit, blocked := rcSpan.contiguousRange(DateOf(2026, time.January, 10), DateOf(2026, time.January, 25)); !blocked || limit != DateOf(2026, time.January, 20) {
		t.Fatalf("MaxSpan past Max clamp: limit=%s blocked=%v, want 2026-01-20/true", limit, blocked)
	}
	// MaxSpan with a block strictly inside the MaxSpan window bisects to the day before that block.
	rcSpanBlock := RangeCalendar("rc", DateRange{}).
		MaxSpan(5).
		Unavailable(func(d Date) bool { return d == DateOf(2026, time.January, 12) }).
		UnavailableRange(func(r DateRange) bool { return r.Contains(DateOf(2026, time.January, 12)) })
	if limit, blocked := rcSpanBlock.contiguousRange(DateOf(2026, time.January, 10), DateOf(2026, time.January, 19)); !blocked || limit != DateOf(2026, time.January, 11) {
		t.Fatalf("MaxSpan blocked inside window: limit=%s blocked=%v, want 2026-01-11/true", limit, blocked)
	}
	// MaxSpan(1) skips bisection and returns target unblocked for spanWarn preview.
	rcSpan1 := RangeCalendar("rc", DateRange{}).
		MaxSpan(1).
		Unavailable(func(Date) bool { return false }).
		UnavailableRange(func(DateRange) bool { t.Fatal("should not probe beyond MaxSpan(1)"); return false })
	if limit, blocked := rcSpan1.contiguousRange(DateOf(2026, time.January, 10), DateOf(2026, time.January, 12)); blocked || limit != DateOf(2026, time.January, 12) {
		t.Fatalf("MaxSpan(1) preview: limit=%s blocked=%v", limit, blocked)
	}

	// anchor == target is still rejected when UnavailableRange blocks [anchor, anchor] even if Unavailable missed it.
	d0 := DateOf(2026, time.January, 10)
	rcMismatch := RangeCalendar("rc", DateRange{}).
		Unavailable(func(Date) bool { return false }).
		UnavailableRange(func(r DateRange) bool { return r.Contains(d0) })
	if limit, blocked := rcMismatch.contiguousRange(d0, d0); !blocked || limit != d0 {
		t.Fatalf("same-day UnavailableRange block: limit=%s blocked=%v", limit, blocked)
	}

	// UnavailableRange alone also guards selectable() endpoints and yields to AllowNonContiguous(true).
	rcOnly := RangeCalendar("rc", DateRange{}).UnavailableRange(func(r DateRange) bool { return r.Contains(d0) })
	if rcOnly.selectable(d0) {
		t.Fatal("UnavailableRange-only calendar should reject blocked endpoint in selectable()")
	}
	rcNC := RangeCalendar("rc", DateRange{}).
		AllowNonContiguous(true).
		Unavailable(func(d Date) bool { return d == DateOf(2026, time.January, 12) }).
		UnavailableRange(func(r DateRange) bool { return r.Contains(DateOf(2026, time.January, 12)) })
	if limit, blocked := rcNC.contiguousRange(d0, DateOf(2026, time.January, 15)); blocked || limit != DateOf(2026, time.January, 15) {
		t.Fatalf("AllowNonContiguous with UnavailableRange: limit=%s blocked=%v", limit, blocked)
	}
}

func TestRangeCalendarScanBoundsAndAnchorCache(t *testing.T) {
	// 1. Explicit MaxSpan stops single-day scanning early.
	calls := 0
	anchor := DateOf(2026, time.January, 1)
	far := DateOf(9999, time.December, 31)
	rcMax := RangeCalendar("rc", DateRange{}).
		MaxSpan(10).
		Unavailable(func(Date) bool { calls++; return false })
	limit, blocked := rcMax.contiguousRange(anchor, far)
	if blocked || limit != far || calls > 10 {
		t.Fatalf("MaxSpan early stop: limit=%s blocked=%v calls=%d, want %s/false/<=10", limit, blocked, calls, far)
	}

	// 2. Without MaxSpan/UnavailableRange: 15y, 200y, and 400y (146,097d) pass; 146,098d is capped and rejected.
	start := DateOf(1800, time.January, 1)
	capEnd := DateOf(2199, time.December, 31) // exact 146,097 inclusive days
	overEnd := DateOf(2200, time.January, 1)  // exact 146,098 inclusive days
	if got := DateRangeOf(start, capEnd).Days(); got != gregorianCycleDays {
		t.Fatalf("fixture cap days = %d, want %d", got, gregorianCycleDays)
	}
	if got := DateRangeOf(start, overEnd).Days(); got != gregorianCycleDays+1 {
		t.Fatalf("fixture over days = %d, want %d", got, gregorianCycleDays+1)
	}
	rcUnbounded := RangeCalendar("rc", DateRange{}).Unavailable(func(Date) bool { return false })
	for _, end := range []Date{DateOf(1814, time.December, 31), DateOf(1999, time.December, 31), capEnd} {
		if l, b := rcUnbounded.contiguousRange(start, end); b || l != end {
			t.Fatalf("span %s..%s unexpectedly rejected: (%s, %v)", start, end, l, b)
		}
	}
	if l, b := rcUnbounded.contiguousRange(start, overEnd); !b || l != capEnd {
		t.Fatalf("cap+1 forward span: got (%s, %v), want (%s, true)", l, b, capEnd)
	}
	if l, b := rcUnbounded.contiguousRange(capEnd, start); b || l != start {
		t.Fatalf("cap backward span: got (%s, %v), want (%s, false)", l, b, start)
	}
	if l, b := rcUnbounded.contiguousRange(overEnd, start); !b || l != start.stepDay(1) {
		t.Fatalf("cap+1 backward span: got (%s, %v), want (%s, true)", l, b, start.stepDay(1))
	}

	// 3. Same-anchor directional cache: incremental extension, backward independence, O(1) beyond block/cap,
	//    and invalidation on unblocked date or changed anchor/constraints.
	blockedDay := DateOf(2026, time.January, 20)
	dayBlocked := true
	probeCalls := 0
	rc := RangeCalendar("rc", DateRange{}).Unavailable(func(d Date) bool {
		probeCalls++
		return dayBlocked && d == blockedDay
	})
	a := DateOf(2026, time.January, 10)
	var cache rangeScanCache
	// Initial forward scan hits Jan 20 (11 calls including selectable(anchor)).
	l, b, cache := rc.contiguousRangeWithCache(a, DateOf(2026, time.January, 25), cache, 1, true)
	if !b || l != DateOf(2026, time.January, 19) {
		t.Fatalf("initial cached scan = (%s, %v)", l, b)
	}
	// Hovering even farther forward only re-checks anchor + blockedAt (O(1), 2 calls total).
	for _, target := range []Date{DateOf(2026, time.January, 26), DateOf(2026, time.February, 15), DateOf(2050, time.January, 1)} {
		probeCalls = 0
		l, b, cache = rc.contiguousRangeWithCache(a, target, cache, 1, true)
		if !b || l != DateOf(2026, time.January, 19) || probeCalls != 2 {
			t.Fatalf("cached hover to %s = (%s, %v) calls=%d, want 2026-01-19/true/2", target, l, b, probeCalls)
		}
	}
	// Hovering within proven range before block makes only anchor + blockedAt checks (0 scan steps).
	probeCalls = 0
	l, b, cache = rc.contiguousRangeWithCache(a, DateOf(2026, time.January, 15), cache, 1, true)
	if b || l != DateOf(2026, time.January, 15) || probeCalls != 2 {
		t.Fatalf("within reached range = (%s, %v) calls=%d", l, b, probeCalls)
	}
	// anchor == target and clamped == anchor drop stale cache when outputGen changes.
	if _, _, kept := rc.contiguousRangeWithCache(a, a, cache, 2, true); !kept.anchor.IsZero() {
		t.Fatalf("anchor==target retained stale cache across outputGen bump: %+v", kept)
	}
	rcClamped := RangeCalendar("rc", DateRange{}).Max(a).Unavailable(func(Date) bool { return false })
	if _, _, kept := rcClamped.contiguousRangeWithCache(a, a.AddDays(5), cache, 1, true); !kept.anchor.IsZero() {
		t.Fatalf("clamped==anchor retained mismatched cache: %+v", kept)
	}
	// Backward direction stays independent.
	l, b, cache = rc.contiguousRangeWithCache(a, DateOf(2026, time.January, 5), cache, 1, true)
	if b || l != DateOf(2026, time.January, 5) {
		t.Fatalf("backward scan = (%s, %v)", l, b)
	}
	// Unblocking blockedDay invalidates forward cache and succeeds.
	dayBlocked = false
	l, b, cache = rc.contiguousRangeWithCache(a, DateOf(2026, time.January, 25), cache, 1, true)
	if b || l != DateOf(2026, time.January, 25) {
		t.Fatalf("after unblock forward scan = (%s, %v)", l, b)
	}
	// Extending beyond reached scans only the new tail (5 days + 1 anchor check = 6 calls).
	probeCalls = 0
	l, b, cache = rc.contiguousRangeWithCache(a, DateOf(2026, time.January, 30), cache, 1, true)
	if b || l != DateOf(2026, time.January, 30) || probeCalls != 6 {
		t.Fatalf("incremental tail scan = (%s, %v) calls=%d, want 2026-01-30/false/6", l, b, probeCalls)
	}
	// Reaching 400-year cap caches capped=true; subsequent farther hovers only check anchor (1 call).
	l, b, cache = rc.contiguousRangeWithCache(start, overEnd, cache, 1, true)
	if !b || l != capEnd {
		t.Fatalf("initial cap hit = (%s, %v)", l, b)
	}
	probeCalls = 0
	l, b, _ = rc.contiguousRangeWithCache(start, overEnd.AddDays(500), cache, 1, true)
	if !b || l != capEnd || probeCalls != 1 {
		t.Fatalf("cached capped hover = (%s, %v) calls=%d, want %s/true/1", l, b, probeCalls, capEnd)
	}

	// 4. Headless hover test verifies multiple hovers past a block do not re-render or re-scan,
	//    and mutating view state invalidates cache immediately so hover preview clamps to the new block.
	farBlock := DateOf(2026, time.May, 20)
	farCalls := 0
	blockMid := false
	var committed DateRange
	states := make(map[Date]RangeDayState)
	v := newView(func(*Cx) Element {
		rc := RangeCalendar("rc", committed).
			Locale(Locale{RegionalFormat: "en-US"}).
			Min(DateOf(2026, time.January, 1)).Max(DateOf(2026, time.June, 30)).
			Unavailable(func(d Date) bool {
				if d.Month() >= time.March {
					farCalls++
				}
				return d == farBlock || (blockMid && d == DateOf(2026, time.January, 18))
			}).
			DayContent(func(_ *Cx, d Date, st RangeDayState) Element {
				states[d] = st
				return nil
			}).
			OnChange(func(_ *Cx, r DateRange) { committed = r })
		rc.initialDay = DateOf(2026, time.January, 15)
		return rc
	})
	h := NewHeadless(v, HeadlessOptions{Width: 720, Height: 460, verifyIncremental: true})
	defer h.Close()
	must(t, h.Click("rc/grid/2026-01-15"))
	// Advance view to May/June while keeping anchor = 2026-01-15.
	for range 4 {
		must(t, h.Click("rc/next"))
	}
	var outBeforeHover uint64
	h.do(func() { outBeforeHover = h.w.views[v].output })
	farCalls = 0
	must(t, h.Hover("rc/grid/2026-05-21"))
	firstHoverCalls := farCalls
	for day := 22; day <= 30; day++ {
		farCalls = 0
		must(t, h.Hover("rc/grid/2026-05-"+strconv.Itoa(day)))
		if farCalls >= firstHoverCalls {
			t.Fatalf("hover day %d unexpectedly rescanned: first=%d got=%d", day, firstHoverCalls, farCalls)
		}
	}
	var outAfterHover uint64
	h.do(func() { outAfterHover = h.w.views[v].output })
	if outAfterHover != outBeforeHover {
		t.Fatalf("pure hover across 10 cells unexpectedly re-rendered owner view: output %d -> %d", outBeforeHover, outAfterHover)
	}
	if firstHoverCalls <= 60 {
		t.Fatalf("expected initial far hover to scan through May 20 block: first=%d", firstHoverCalls)
	}
	if !states[DateOf(2026, time.May, 19)].InRange {
		t.Fatal("expected preview band to reach May 19 before May 20 block")
	}
	// Mutating an interior day to unavailable bumps outputGen, invalidating preview cache immediately.
	update(h, v, func() { blockMid = true })
	must(t, h.Hover("rc/grid/2026-05-27"))
	if states[DateOf(2026, time.May, 1)].InRange || states[DateOf(2026, time.May, 19)].InRange {
		t.Fatalf("stale hover preview crossed newly unavailable interior day 2026-01-18: may1=%+v may19=%+v",
			states[DateOf(2026, time.May, 1)], states[DateOf(2026, time.May, 19)])
	}
	must(t, h.Click("rc/grid/2026-05-10"))
	if !committed.IsZero() {
		t.Fatalf("pickDay committed stale cached range across newly unavailable interior day: %v", committed)
	}
	// MaxSpan > 0 click rejects oversized spans in spanAllowed without scanning interior days.
	clickScans := 0
	rcClickMax := RangeCalendar("rc", DateRange{}).
		MaxSpan(5).
		Unavailable(func(Date) bool { clickScans++; return false })
	var st elemState
	st.comp = rangeCalendarState{anchor: DateOf(2026, time.January, 10)}
	w := &windowRuntime{}
	rcClickMax.pickDay(&Cx{w: w}, &st, "rc", DateOf(2026, time.January, 25))
	if clickScans != 1 {
		t.Fatalf("oversized MaxSpan pickDay scanned %d times, want 1 (endpoint only)", clickScans)
	}
	// Unbounded single-day Unavailable pickDay rejects > 400y spans in O(1) without scanning interior days.
	overScans := 0
	rcClickOver := RangeCalendar("rc", DateRange{}).
		Unavailable(func(Date) bool { overScans++; return false })
	st.comp = rangeCalendarState{anchor: start}
	rcClickOver.pickDay(&Cx{w: w}, &st, "rc", overEnd)
	if overScans != 1 {
		t.Fatalf("over-cap pickDay scanned %d times, want 1 (endpoint only)", overScans)
	}
	noErrors(t, h)
}

func TestRangeCalendarDefaultYearPickerBounds(t *testing.T) {
	val := DateRangeOf(DateOf(2026, time.January, 10), DateOf(2026, time.January, 15))
	st := rangeCalendarState{value: val, focusedDay: val.Start}
	rc := RangeCalendar("rc", val)
	if got := rc.years(st, val.Start); got.min != 1900 || got.max != 2100 || got.Len() != 201 {
		t.Fatalf("default RangeCalendar years = %+v, want 1900..2100", got)
	}
	stAnchor := rangeCalendarState{value: val, anchor: DateOf(1820, time.March, 1), focusedDay: val.Start}
	if got := rc.years(stAnchor, DateOf(2130, time.March, 1)); got.min != 1820 || got.max != 2130 {
		t.Fatalf("expanded RangeCalendar years = %+v, want 1820..2130", got)
	}
	rcBounded := RangeCalendar("rc", val).Min(DateOf(2020, time.January, 1)).Max(DateOf(2030, time.December, 31))
	if got := rcBounded.years(stAnchor, DateOf(2130, time.March, 1)); got.min != 2020 || got.max != 2030 {
		t.Fatalf("explicit RangeCalendar years = %+v, want 2020..2030", got)
	}
}

func TestRangeCalendarUnavailableRangeOnlyDisplayEntryAndSingleDayPick(t *testing.T) {
	blocked := DateOf(2026, time.January, 10)
	var committed DateRange
	v := newView(func(*Cx) Element {
		rc := RangeCalendar("rc", committed).
			Locale(Locale{RegionalFormat: "en-US"}).
			Min(blocked).Max(DateOf(2026, time.January, 31)).
			UnavailableRange(func(r DateRange) bool {
				return r.Contains(blocked)
			}).
			OnChange(func(_ *Cx, r DateRange) { committed = r })
		rc.initialDay = DateOf(2026, time.January, 1) // strictly before Min so entryDay skips blocked Min
		return rc
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 420, verifyIncremental: true})
	defer h.Close()

	// Entry day skips unavailable Min (2026-01-10) and focuses 2026-01-11.
	var focusedDay Date
	var cellUnavailable, cellMuted bool
	h.do(func() {
		st := h.w.states["rc"].comp.(rangeCalendarState)
		focusedDay = st.focusedDay
		if n := h.w.presented.byID.get("rc/grid/2026-01-10"); n != nil {
			cellUnavailable = n.attrs.unavailable
			cellMuted = n.style.textColor == h.w.app.theme.TextMuted
		}
	})
	if focusedDay != DateOf(2026, time.January, 11) {
		t.Fatalf("entryDay = %s, want 2026-01-11", focusedDay)
	}
	if !cellUnavailable || !cellMuted {
		t.Fatalf("UnavailableRange-only cell unavailable=%v muted=%v, want true/true", cellUnavailable, cellMuted)
	}
	if sem := h.Find("rc/grid/2026-01-10"); sem == nil || !sem.Disabled || sem.Description != "Unavailable" {
		t.Fatalf("UnavailableRange-only cell semantics = %+v", sem)
	}
	// Clicking blocked cell must not start an anchor or commit.
	must(t, h.Click("rc/grid/2026-01-10"))
	if !committed.IsZero() {
		t.Fatalf("blocked click committed %v", committed)
	}
	h.do(func() {
		if st := h.w.states["rc"].comp.(rangeCalendarState); !st.anchor.IsZero() {
			t.Fatalf("blocked cell became anchor: %s", st.anchor)
		}
	})
	// Committing a single-day range with UnavailableRange only calls fn once inside pickDay.
	pickCalls := 0
	day := DateOf(2026, time.January, 15)
	rcSingle := RangeCalendar("rc", DateRange{}).
		UnavailableRange(func(r DateRange) bool {
			pickCalls++
			return false
		})
	var st elemState
	st.comp = rangeCalendarState{anchor: day}
	rcSingle.pickDay(&Cx{w: &windowRuntime{}}, &st, "rc", day)
	if pickCalls != 1 {
		t.Fatalf("anchor==day UnavailableRange-only pickDay called fn %d times, want 1", pickCalls)
	}
	noErrors(t, h)
}

func TestRangeCalendarHoverChainIsolationAndCapture(t *testing.T) {
	// Grid segment validator rejects leading zeros, signs, non-digits, and out-of-range indices.
	for _, tc := range []struct {
		seg       string
		effMonths int
		want      bool
	}{
		{"grid", 1, true},
		{"grid", 2, true},
		{"grid-1", 1, false},
		{"grid-1", 2, true},
		{"grid-2", 2, false},
		{"grid-0", 3, false},
		{"grid-01", 3, false},
		{"grid-+1", 3, false},
		{"grid--1", 3, false},
		{"grid-a", 3, false},
		{"other", 3, false},
	} {
		if got := isRangeCalendarGridID(tc.seg, tc.effMonths); got != tc.want {
			t.Fatalf("isRangeCalendarGridID(%q, %d) = %v, want %v", tc.seg, tc.effMonths, got, tc.want)
		}
	}

	// Prefix boundary check ("rc2/..." must not match "rc").
	var w windowRuntime
	w.interact.hover.chain = []string{"rc2/grid/2026-01-15"}
	if got := hoveredRangeCalendarDay(&w, "rc", 2); !got.IsZero() {
		t.Fatalf("prefix collision matched %s", got)
	}

	inRangeModes(t, 720, 480, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Helper()
		states := make(map[Date]RangeDayState)
		extDisabled := false
		d10 := DateOf(2026, time.January, 10)
		d12 := DateOf(2026, time.January, 12)
		d15 := DateOf(2026, time.January, 15)
		view := newView(func(*Cx) Element {
			rc := RangeCalendar("rc", DateRange{}).
				Locale(Locale{RegionalFormat: "en-US"}).
				DayContent(func(_ *Cx, d Date, st RangeDayState) Element {
					states[d] = st
					if d == d10 {
						// Grandchild carries another date string as its ID.
						return Div().ID("2026-01-15").Size(16)
					}
					return nil
				})
			rc.initialDay = d10
			return Div().ID("root").Column().Gap(8).Child(
				Button("ext", "Ext").Disabled(extDisabled).OnClick(func(*Cx) {}),
				rc,
			)
		})
		h := headless(t, view)
		noErrors(t, h)

		// Pick anchor on Jan 12 via pointer.
		must(t, h.Click("root/rc/grid/2026-01-12"))

		// Hover grandchild ID("2026-01-15") inside Jan 10 cell: preview must match Jan 10, never Jan 15.
		must(t, h.Hover("root/rc/grid/2026-01-10/content/2026-01-15"))
		if !states[d10].InRange || !states[d10].RangeStart || states[d15].InRange {
			t.Fatalf("grandchild date ID polluted hover preview: d10=%+v d15=%+v", states[d10], states[d15])
		}

		// Pressing PointerDown on hovered D15 must preserve [D12, D15] preview without flicker.
		must(t, h.Hover("root/rc/grid/2026-01-15"))
		if !states[d15].RangeEnd || !states[d12].RangeStart {
			t.Fatalf("hover preview before PointerDown mismatch: d12=%+v d15=%+v", states[d12], states[d15])
		}
		h.do(func() {
			n := h.w.presented.byID.get("root/rc/grid/2026-01-15")
			c := n.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: c.X, Y: c.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		})
		h.Settle()
		if !states[d15].RangeEnd || !states[d12].RangeStart {
			t.Fatalf("PointerDown on hovered cell dropped preview: d12=%+v d15=%+v", states[d12], states[d15])
		}
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: 0, Y: 0, Button: platform.PointerButtonPrimary, Clicks: 1})
		})
		h.Settle()

		// Move off D15 onto ext so preview resets to [D12, D12], then drag from ext across D15.
		must(t, h.Hover("root/ext"))
		if states[d15].InRange {
			t.Fatalf("hovering ext did not clear D15 preview: d15=%+v", states[d15])
		}
		var dragHovered Date
		h.do(func() {
			ext := h.w.presented.byID.get("root/ext")
			ec := ext.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: ec.X, Y: ec.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
			day := h.w.presented.byID.get("root/rc/grid/2026-01-15")
			dc := day.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: dc.X, Y: dc.Y})
			dragHovered = hoveredRangeCalendarDay(h.w, "root/rc", 2)
		})
		h.Settle()
		if !dragHovered.IsZero() || states[d15].InRange {
			t.Fatalf("external captured drag unexpectedly updated preview: dragHovered=%s d15=%+v", dragHovered, states[d15])
		}
		// Releasing external capture directly over D15 immediately expands [D12, D15] with no extra mouse move.
		h.do(func() {
			day := h.w.presented.byID.get("root/rc/grid/2026-01-15")
			dc := day.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: dc.X, Y: dc.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		})
		h.Settle()
		if !states[d15].RangeEnd || !states[d12].RangeStart {
			t.Fatalf("releasing external capture on D15 did not immediately expand preview: d12=%+v d15=%+v", states[d12], states[d15])
		}

		// Same-calendar cross-cell drag D15 -> D16 collapses preview to [D12, D12];
		// PointerUp on D16 center immediately expands [D12, D16] without extra mouse move.
		d16 := DateOf(2026, time.January, 16)
		h.do(func() {
			n15 := h.w.presented.byID.get("root/rc/grid/2026-01-15")
			c15 := n15.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: c15.X, Y: c15.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
			n16 := h.w.presented.byID.get("root/rc/grid/2026-01-16")
			c16 := n16.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: c16.X, Y: c16.Y})
		})
		h.Settle()
		if states[d16].InRange || states[d15].InRange {
			t.Fatalf("cross-cell drag D15->D16 did not collapse preview: d15=%+v d16=%+v", states[d15], states[d16])
		}
		h.do(func() {
			n16 := h.w.presented.byID.get("root/rc/grid/2026-01-16")
			c16 := n16.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: c16.X, Y: c16.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		})
		h.Settle()
		if !states[d16].RangeEnd || !states[d12].RangeStart {
			t.Fatalf("PointerUp on D16 did not immediately expand preview: d12=%+v d16=%+v", states[d12], states[d16])
		}

		// Same-calendar cross-cell drag D15 -> D16 canceled via PointerCancel also immediately restores [D12, D16].
		h.do(func() {
			n15 := h.w.presented.byID.get("root/rc/grid/2026-01-15")
			c15 := n15.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: c15.X, Y: c15.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
			n16 := h.w.presented.byID.get("root/rc/grid/2026-01-16")
			c16 := n16.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: c16.X, Y: c16.Y})
		})
		h.Settle()
		if states[d16].InRange {
			t.Fatalf("cross-cell drag before cancel did not collapse preview: d16=%+v", states[d16])
		}
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonPrimary})
		})
		h.Settle()
		if !states[d16].RangeEnd || !states[d12].RangeStart {
			t.Fatalf("PointerCancel on D16 did not immediately restore preview: d12=%+v d16=%+v", states[d12], states[d16])
		}

		// Commit-invalidated capture retirement: hold ext while dragging onto D15 (collapses to [D12, D12]),
		// then disable ext so commit boundary 1 retires capture; preview expands to [D12, D15] with no mouse move.
		must(t, h.Hover("root/ext"))
		if states[d15].InRange {
			t.Fatalf("hovering ext before commit invalidation did not clear D15 preview: d15=%+v", states[d15])
		}
		h.do(func() {
			ext := h.w.presented.byID.get("root/ext")
			ec := ext.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: ec.X, Y: ec.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
			day := h.w.presented.byID.get("root/rc/grid/2026-01-15")
			dc := day.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: dc.X, Y: dc.Y})
		})
		h.Settle()
		if states[d15].InRange {
			t.Fatalf("external capture before disable did not collapse D15 preview: d15=%+v", states[d15])
		}
		update(h, view, func() { extDisabled = true })
		h.Settle()
		if !states[d15].RangeEnd || !states[d12].RangeStart {
			t.Fatalf("commit-invalidated capture retirement did not immediately expand preview: d12=%+v d15=%+v", states[d12], states[d15])
		}
		noErrors(t, h)
	})
}

func TestRangeCalendarKeyboardSuppressHoverAndWakeup(t *testing.T) {
	inRangeModes(t, 720, 480, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Helper()
		states := make(map[Date]RangeDayState)
		renders := 0
		d1 := DateOf(2026, time.January, 10)
		d2 := DateOf(2026, time.January, 11)
		d5 := DateOf(2026, time.January, 14)
		view := newView(func(*Cx) Element {
			renders++
			rc := RangeCalendar("rc", DateRange{}).
				Locale(Locale{RegionalFormat: "en-US"}).
				DayContent(func(_ *Cx, d Date, st RangeDayState) Element {
					states[d] = st
					return nil
				})
			rc.initialDay = d1
			return Div().ID("root").Column().Gap(8).Child(
				rc,
				Popover("pop").Label("Info").Content(Text("Active")),
			)
		})
		h := headless(t, view)
		noErrors(t, h)

		// 1. Focus D1 first, then click D1 via pointer; hovering 10 cells must not re-render owner view.
		h.Focus("root/rc/grid/2026-01-10")
		must(t, h.Click("root/rc/grid/2026-01-10"))
		var outBefore uint64
		h.do(func() { outBefore = h.w.views[view].output })
		for day := 11; day <= 20; day++ {
			must(t, h.Hover("root/rc/grid/2026-01-"+strconv.Itoa(day)))
		}
		var outAfter uint64
		h.do(func() { outAfter = h.w.views[view].output })
		if outAfter != outBefore {
			t.Fatalf("pure hover after Focus+Click re-rendered owner view: output %d -> %d (renders=%d)", outBefore, outAfter, renders)
		}

		// 2. Hover D5 ([D1, D5]), then press Right (focus -> D2): stationary pointer on D5 is suppressed.
		must(t, h.Hover("root/rc/grid/2026-01-14"))
		if !states[d5].RangeEnd {
			t.Fatalf("hover D5 did not preview [D1, D5]: d5=%+v", states[d5])
		}
		must(t, h.Press("right"))
		if !states[d2].RangeEnd || states[d5].InRange {
			t.Fatalf("keyboard Right did not suppress stationary hover on D5: d2=%+v d5=%+v", states[d2], states[d5])
		}

		// 3. Moving pointer 1px inside D5 wakes mouse preview back to [D1, D5] even with an active Popover.
		h.do(func() {
			n := h.w.presented.byID.get("root/rc/grid/2026-01-14")
			c := n.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: c.X + 1, Y: c.Y})
		})
		h.Settle()
		if !states[d5].RangeEnd || !states[d1].RangeStart {
			t.Fatalf("1px move inside D5 did not wake mouse preview: d1=%+v d5=%+v", states[d1], states[d5])
		}

		// 4. PageDown while pointer rests on D5 keeps hover suppressed (stationary cursor does not hijack preview).
		must(t, h.Press("pagedown"))
		var suppressed bool
		h.do(func() { suppressed = h.w.states["root/rc"].comp.(rangeCalendarState).suppressHover })
		if !suppressed {
			t.Fatal("PageDown under stationary pointer cleared suppressHover")
		}
		must(t, h.Press("pageup"))

		// 5. Leaving D5 and returning to the exact same center coordinate resumes mouse preview.
		h.LeaveWindow()
		must(t, h.Hover("root/rc/grid/2026-01-14"))
		if !states[d5].RangeEnd {
			t.Fatalf("re-entering D5 did not resume mouse preview: d5=%+v", states[d5])
		}

		// 6. Click D1 -> Escape (focusVisible=false) -> move mouse onto D5 -> press Enter to pick anchor:
		//    keyboard Enter sets suppressHover=true so the stationary pointer on D5 stays suppressed.
		must(t, h.Press("escape")) // cancel anchor (keeps focus on D1)
		must(t, h.Click("root/rc/grid/2026-01-10"))
		must(t, h.Press("escape")) // clears anchor; focusVisible is false until keyboard navigation
		must(t, h.Hover("root/rc/grid/2026-01-14"))
		must(t, h.Press("enter")) // pick anchor on D1 via keyboard while pointer rests on D5
		h.do(func() { suppressed = h.w.states["root/rc"].comp.(rangeCalendarState).suppressHover })
		if !suppressed || states[d5].InRange {
			t.Fatalf("keyboard Enter anchor failed to suppress stationary D5 hover: suppressed=%v d5=%+v", suppressed, states[d5])
		}

		// 7. Pointer clicks on nav buttons, year-picker title toggle (closeYears), and year selection (chooseYear)
		//    symmetrically clear suppressHover.
		checkSuppressed := func(step string, want bool) {
			t.Helper()
			var got bool
			h.do(func() { got = h.w.states["root/rc"].comp.(rangeCalendarState).suppressHover })
			if got != want {
				t.Fatalf("%s: suppressHover = %v, want %v", step, got, want)
			}
		}
		// Pointer click on next without PointerMove (so root.OnPointerMove cannot mask it) clears suppressHover.
		must(t, h.Hover("root/rc/next"))
		h.Focus("root/rc/grid/2026-01-10")
		must(t, h.Press("right"))
		checkSuppressed("keyboard right before pointer next", true)
		h.do(func() {
			next := h.w.presented.byID.get("root/rc/next")
			nc := next.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: nc.X, Y: nc.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: nc.X, Y: nc.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		})
		h.Settle()
		checkSuppressed("pointer next without move", false)
		// Re-suppress via keyboard Right, open year picker via keyboard (no root.OnPointerMove mounted),
		// verify suppressHover stays true while open, then close by clicking title (closeYears).
		h.Focus("root/rc/grid/2026-02-11")
		must(t, h.Press("right"))
		checkSuppressed("keyboard right before title close", true)
		h.Focus("root/rc/month")
		must(t, h.Press("enter"))
		checkSuppressed("year picker open before closeYears", true)
		must(t, h.Click("root/rc/month"))
		checkSuppressed("pointer closeYears", false)
		// Re-suppress via keyboard Right, open year picker via keyboard, verify suppressHover stays true,
		// then pick a year via pointer (chooseYear).
		h.Focus("root/rc/grid/2026-02-12")
		must(t, h.Press("right"))
		checkSuppressed("keyboard right before chooseYear", true)
		h.Focus("root/rc/month")
		must(t, h.Press("enter"))
		checkSuppressed("year picker open before chooseYear", true)
		must(t, h.Click("root/rc/years/2026/choose"))
		checkSuppressed("pointer chooseYear", false)
		noErrors(t, h)
	})
}

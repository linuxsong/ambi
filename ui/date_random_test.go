package ui

import (
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testIncrementalDateControls(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	value := DateOf(2026, time.January, 16)
	shown, sibling := true, false
	locale := Locale{RegionalFormat: "en-US"}
	changes, flips := 0, 0
	inputDate, inputTime := value, TimeOf(13, 0, 0)
	popupShown := false
	view := newView(func(*Cx) Element {
		root := Div().Column().Gap(6)
		if sibling {
			root.Child(Text("A neighboring view").ID("sibling"))
		}
		if shown {
			root.Child(Calendar("dates", value).Locale(locale).
				Unavailable(func(day Date) bool { return day.Weekday() == time.Sunday }).
				OnChange(func(cx *Cx, date Date) {
					value = date
					changes++
					cx.Notify()
				}).
				OnVisibleMonthChange(func(*Cx, Date) { flips++ }),
				DateField("date-input", inputDate).Locale(locale).
					OnChange(func(_ *Cx, value Date) { inputDate = value }),
				TimeField("time-input", inputTime).Locale(locale).ShowSeconds(sibling).
					OnChange(func(_ *Cx, value TimeOfDay) { inputTime = value }))
		}
		return root
	})
	h := NewHeadless(view, HeadlessOptions{Width: 550, Height: 520, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	for step := range steps {
		switch rng.Intn(12) {
		case 0:
			update(h, view, func() { shown = !shown })
		case 1:
			update(h, view, func() { sibling = !sibling })
		case 2:
			update(h, view, func() {
				value = DateOf(2026, time.Month(1+rng.Intn(12)), 1+rng.Intn(28))
			})
		case 3:
			update(h, view, func() {
				locale.RegionalFormat = [...]string{"en-US", "de-DE", "ar-AE", "zh-TW"}[rng.Intn(4)]
			})
		case 4:
			h.Advance(time.Duration(1+rng.Intn(49)) * time.Hour)
		case 5:
			h.do(func() { h.w.markDirty() })
		case 6, 7:
			if shown {
				focusCalendarDay(h)
				key := [...]string{"left", "right", "up", "down", "pageup", "pagedown", "home", "end", "enter"}[rng.Intn(9)]
				if err := h.Press(key); err != nil {
					t.Fatalf("seed %d step %d: %v", seed, step, err)
				}
			}
		case 8:
			if shown {
				h.Focus("date-input/month")
				must(t, h.Press("alt-down"))
				popupShown = popupShown || h.Find("date-input/calendar-dialog") != nil
			}
		case 9:
			if shown {
				h.Focus("date-input/day")
				h.Type([...]string{"1", "05", "23", "31"}[rng.Intn(4)])
			}
		case 10:
			if shown {
				h.Focus("time-input/minute")
				h.Type([...]string{"0", "7", "25", "59"}[rng.Intn(4)])
			}
		case 11:
			must(t, h.Press("escape"))
		}
		h.Settle()
		var slotErr error
		h.do(func() { slotErr = checkSlots(h.w) })
		if slotErr != nil {
			t.Fatalf("seed %d step %d: %v", seed, step, slotErr)
		}
		noErrors(t, h)
	}
	if steps >= 500 && (changes == 0 || flips == 0 || !popupShown) {
		t.Errorf("seed %d: incomplete date control coverage: %d date changes, %d flips, popup %t", seed, changes, flips, popupShown)
	}
}

func focusCalendarDay(h *Headless) {
	h.do(func() {
		for _, day := range h.w.presented.focusOrder() {
			if day.role == RoleGridCell {
				h.w.setFocus(day.id, true)
				return
			}
		}
	})
}

func TestIncrementalRandomDateRangeControls(t *testing.T) {
	seeds := append([]int64{1, 42, 20261111}, extraIncrementalSeeds(t)...)
	steps := incrementalSteps(t, 500)
	for _, seed := range seeds {
		t.Run("seed_"+strconv.FormatInt(seed, 10), func(t *testing.T) {
			testIncrementalDateRangeControls(t, seed, steps)
		})
	}
}

func testIncrementalDateRangeControls(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	base := DateOf(2026, time.January, 12)
	rcVal := DateRangeOf(base, base.AddDays(2))
	drVal := DateRangeOf(base, base.AddDays(3))
	shown, sibling, wide := true, false, true
	locale := Locale{RegionalFormat: "en-US"}
	rcChanges, drChanges, flips := 0, 0, 0
	popupShown, singleMonthSeen, dualMonthSeen := false, false, false

	p1 := DateRangeOf(DateOf(2026, time.January, 5), DateOf(2026, time.January, 9))
	p2 := DateRangeOf(DateOf(2026, time.February, 2), DateOf(2026, time.February, 6))

	view := newView(func(*Cx) Element {
		root := Div().Column().Gap(6)
		if wide {
			root.Width(540)
		} else {
			root.Width(260)
		}
		if sibling {
			root.Child(Text("Neighboring range banner").ID("sibling"))
		}
		if shown {
			root.Child(
				RangeCalendar("range-cal", rcVal).Months(2).Locale(locale).
					Unavailable(func(day Date) bool { return day.Weekday() == time.Sunday }).
					OnChange(func(cx *Cx, r DateRange) {
						rcVal = r
						rcChanges++
						cx.Notify()
					}).
					OnVisibleMonthChange(func(*Cx, Date) { flips++ }),
				DateRangeField("range-input", drVal).Clearable(true).Locale(locale).
					Presets(
						DateRangePreset{Label: "Week 1", Range: p1},
						DateRangePreset{Label: "Feb Week", Range: p2},
					).
					OnChange(func(_ *Cx, r DateRange) {
						drVal = r
						drChanges++
					}),
			)
		}
		return root
	})
	h := NewHeadless(view, HeadlessOptions{Width: 620, Height: 600, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	for step := range steps {
		switch rng.Intn(13) {
		case 0:
			update(h, view, func() { shown = !shown })
		case 1:
			update(h, view, func() { sibling = !sibling })
		case 2:
			update(h, view, func() { wide = !wide })
		case 3:
			update(h, view, func() {
				if rng.Intn(4) == 0 {
					rcVal = DateRange{}
				} else {
					start := DateOf(2026, time.Month(1+rng.Intn(12)), 1+rng.Intn(20))
					rcVal = DateRangeOf(start, start.AddDays(1+rng.Intn(5)))
				}
			})
		case 4:
			update(h, view, func() {
				locale.RegionalFormat = [...]string{"en-US", "de-DE", "ar-AE", "zh-TW"}[rng.Intn(4)]
			})
		case 5:
			h.Advance(time.Duration(1+rng.Intn(49)) * time.Hour)
		case 6:
			h.do(func() { h.w.markDirty() })
		case 7, 8:
			if shown && h.Find("range-input/popover") == nil {
				focusRangeCalendarDay(h, "range-cal/")
				key := [...]string{"left", "right", "up", "down", "pageup", "pagedown", "home", "end", "space", "enter"}[rng.Intn(10)]
				if err := h.Press(key); err != nil {
					t.Fatalf("seed %d step %d: %v", seed, step, err)
				}
			}
		case 9:
			if shown && h.Find("range-input/popover") == nil {
				focusRangeCalendarDay(h, "range-cal/")
				_ = h.Press("enter")
				_ = h.Press("right")
				_ = h.Press("enter")
			}
		case 10:
			if shown {
				if h.Find("range-input/popover") != nil {
					if rng.Intn(2) == 0 && h.Find("range-input/popover/preset/0") != nil {
						_ = h.Click("range-input/popover/preset/0")
					} else {
						_ = h.Press("escape")
					}
				} else {
					h.Focus("range-input/start/month")
					must(t, h.Press("alt-down"))
					if h.Find("range-input/popover") != nil {
						popupShown = true
					}
				}
			}
		case 11:
			if shown && h.Find("range-input/popover") == nil {
				if rng.Intn(5) == 0 && h.Find("range-input/clear") != nil {
					_ = h.Click("range-input/clear")
				} else {
					seg := [...]string{"range-input/start/day", "range-input/end/day"}[rng.Intn(2)]
					h.Focus(seg)
					h.Type([...]string{"05", "12", "15", "24"}[rng.Intn(4)])
				}
			}
		case 12:
			must(t, h.Press("escape"))
		}
		h.Settle()
		if shown && h.Find("range-cal/years") == nil {
			if h.Find("range-cal/grid-1") != nil {
				dualMonthSeen = true
			} else if h.Find("range-cal/grid") != nil {
				singleMonthSeen = true
			}
		}
		var slotErr error
		h.do(func() { slotErr = checkSlots(h.w) })
		if slotErr != nil {
			t.Fatalf("seed %d step %d: %v", seed, step, slotErr)
		}
		noErrors(t, h)
	}
	if steps >= 500 && (rcChanges == 0 || drChanges == 0 || flips == 0 || !popupShown || !singleMonthSeen || !dualMonthSeen) {
		t.Errorf("seed %d: incomplete coverage rcChanges=%d drChanges=%d flips=%d popup=%t single=%t dual=%t",
			seed, rcChanges, drChanges, flips, popupShown, singleMonthSeen, dualMonthSeen)
	}
}

func focusRangeCalendarDay(h *Headless, prefix string) {
	h.do(func() {
		for _, day := range h.w.presented.focusOrder() {
			if day.role == RoleGridCell && strings.HasPrefix(day.id, prefix) {
				h.w.setFocus(day.id, true)
				return
			}
		}
	})
}

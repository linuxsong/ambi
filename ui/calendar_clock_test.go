package ui

import (
	"encoding/binary"
	"testing"
	"time"
	_ "time/tzdata" // named zones for the fixtures; Windows test hosts may lack zoneinfo
)

// calendarClockProbe uses the same build-time input as a calendar, without
// adding layout, edit, or animation dependencies to the clock assertions.
type calendarClockProbe struct {
	owner View
	id    string
	shown *bool
}

func (*calendarClockProbe) isElement() {}

func (p *calendarClockProbe) lowerFrame(b *builder, _ string) (*DivElement, bool) {
	if p.shown != nil && !*p.shown {
		return Div(), false
	}
	return Div().ID(p.id).Child(Text(b.calendarToday(p.owner).String())), false
}

func TestCalendarClockSharesOneMidnight(t *testing.T) {
	shown := false
	first := newView(func(cx *Cx) Element {
		return Div().Child(
			&calendarClockProbe{owner: cx.view, id: "first"},
			&calendarClockProbe{owner: cx.view, id: "second"},
		)
	})
	unrelated := newView(func(cx *Cx) Element {
		return Text("unrelated")
	})
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").Child(Embed(unrelated))
		if shown {
			d.Child(Embed(first))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{ManualClock: true, verifyIncremental: true})
	defer h.Close()
	location := time.FixedZone("evening", -7*60*60)
	now := time.Date(2026, 9, 1, 23, 30, 0, 0, location)
	var other, empty *Window
	h.do(func() {
		*h.app.clock = now
		if len(h.app.timers) != 0 || h.w.calendar != nil {
			t.Error("window without a calendar created a midnight timer")
		}
		other = h.app.OpenWindow(WindowOptions{}, newView(func(cx *Cx) Element {
			return &calendarClockProbe{owner: cx.view, id: "third"}
		}))
		empty = h.app.OpenWindow(WindowOptions{}, newView(func(cx *Cx) Element { return Text("Empty") }))
	})
	update(h, root, func() { shown = true })
	p1, p2, p3 := h.w.presented, other.rt.presented, empty.rt.presented

	checkClock := func(timers int, deadline time.Time) {
		t.Helper()
		h.do(func() {
			if len(h.app.timers) != timers {
				t.Errorf("timers = %d, want %d", len(h.app.timers), timers)
			} else if timers == 1 && !h.app.timers[0].at.Equal(deadline) {
				t.Errorf("timer at %v, want %v", h.app.timers[0].at, deadline)
			}
		})
	}
	checkClock(1, now.Add(30*time.Minute))
	h.Advance(29 * time.Minute)
	if h.w.presented != p1 || other.rt.presented != p2 || empty.rt.presented != p3 {
		t.Fatal("idle calendars scheduled a frame before midnight")
	}
	beforeCalendar := h.w.views[first].output
	beforeRoot, beforeUnrelated := h.w.views[root].output, h.w.views[unrelated].output
	h.Advance(time.Minute)
	noErrors(t, h)
	if h.w.presented == p1 || other.rt.presented == p2 || empty.rt.presented != p3 {
		t.Fatal("midnight should present a frame in exactly the calendar windows")
	}
	if h.w.views[first].output == beforeCalendar || h.w.views[root].output != beforeRoot || h.w.views[unrelated].output != beforeUnrelated {
		t.Fatal("midnight should render only the views reading today")
	}
	wantDay := DateOf(2026, time.September, 2)
	if h.w.calendar.live.day != wantDay || other.rt.calendar.live.day != wantDay {
		t.Fatalf("day after midnight = %s/%s, want %s", h.w.calendar.live.day, other.rt.calendar.live.day, wantDay)
	}
	checkClock(1, now.Add(24*time.Hour+30*time.Minute))
	h.do(other.Close)
	checkClock(1, now.Add(24*time.Hour+30*time.Minute))
	update(h, root, func() { shown = false })
	checkClock(0, time.Time{})
	if h.w.calendar != nil {
		t.Fatal("removing the final calendar left window clock state")
	}
}

func TestCalendarClockTracksDeferredLayerOwner(t *testing.T) {
	layerShown := true
	view := newView(func(cx *Cx) Element {
		return Anchored(&calendarClockProbe{owner: cx.view, id: "layer", shown: &layerShown})
	})
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Embed(view))
	})
	h := NewHeadless(root, HeadlessOptions{ManualClock: true, verifyIncremental: true})
	defer h.Close()
	beforeLayer, beforeRoot := h.w.views[view].output, h.w.views[root].output
	h.Advance(24 * time.Hour)
	noErrors(t, h)
	if h.w.views[view].output == beforeLayer || h.w.views[root].output != beforeRoot {
		t.Fatal("midnight should render the deferred layer's owner")
	}
	// Dynamic lowering can stop reading today without re-running Render.
	h.do(func() {
		layerShown = false
		h.w.markDirty()
	})
	noErrors(t, h)
	if len(h.app.timers) != 0 || h.w.calendar != nil {
		t.Error("a closed deferred calendar kept its timer")
	}
}

func TestCalendarClockRefreshesAfterClockChange(t *testing.T) {
	for _, event := range []string{"activation", "locale notification"} {
		t.Run(event, func(t *testing.T) {
			h := NewHeadless(newView(func(cx *Cx) Element {
				return &calendarClockProbe{owner: cx.view, id: "calendar"}
			}), HeadlessOptions{ManualClock: true, verifyIncremental: true})
			defer h.Close()
			later := time.Date(2026, time.January, 5, 13, 30, 0, 0, time.FixedZone("east", 14*60*60))
			h.do(func() {
				*h.app.clock = later
				switch event {
				case "activation":
					h.w.handle.Activate()
				case "locale notification":
					h.app.setLocale(h.app.locale)
				}
			})
			noErrors(t, h)
			h.do(func() {
				if want := DateOf(2026, time.January, 5); h.w.calendar.live.day != want {
					t.Errorf("refreshed day = %s, want %s", h.w.calendar.live.day, want)
				}
				if len(h.app.timers) != 1 {
					t.Errorf("timers = %d after %s, want 1", len(h.app.timers), event)
				} else if want := time.Date(2026, time.January, 6, 0, 0, 0, 0, later.Location()); !h.app.timers[0].at.Equal(want) {
					t.Errorf("timer at %v, want %v", h.app.timers[0].at, want)
				}
			})
		})
	}
}

func TestCalendarClockRollbackAcrossMidnight(t *testing.T) {
	// TZif v1: at 00:30 local on November 1, switch from UTC+1 to UTC.
	rollback := time.Date(2026, time.October, 31, 23, 30, 0, 0, time.UTC)
	var data [69]byte
	copy(data[:], "TZif")
	binary.BigEndian.PutUint32(data[32:], 1) // transitions
	binary.BigEndian.PutUint32(data[36:], 2) // local time types
	binary.BigEndian.PutUint32(data[40:], 8) // abbreviation bytes
	binary.BigEndian.PutUint32(data[44:], uint32(rollback.Unix()))
	data[48] = 1
	binary.BigEndian.PutUint32(data[49:], 3600)
	data[53], data[60] = 1, 4
	copy(data[61:], "DST\x00STD\x00")
	zone, err := time.LoadLocationFromTZData("Rollback", data[:])
	must(t, err)

	h := NewHeadless(newView(func(cx *Cx) Element {
		return &calendarClockProbe{owner: cx.view, id: "calendar"}
	}), HeadlessOptions{ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.do(func() {
		*h.app.clock = rollback.Add(-time.Hour).In(zone)
		h.app.refreshCalendarDay()
	})
	oct := DateOf(2026, time.October, 31)
	nov := oct.AddDays(1)
	for i, day := range []Date{oct, nov, oct, nov} {
		if i > 0 {
			h.Advance(30 * time.Minute)
		}
		noErrors(t, h)
		if got := h.w.calendar.live.day; got != day {
			t.Fatalf("step %d: today = %s, want %s", i, got, day)
		}
		if i < 3 {
			want := rollback.Add(time.Duration(i-1) * 30 * time.Minute)
			if got := h.app.calendarMidnight; !got.Equal(want) || got.Location() != zone {
				t.Fatalf("step %d: deadline = %v, want %v", i, got, want.In(zone))
			}
		}
	}
}

func TestCalendarClockUsesFirstInstantOfNextDay(t *testing.T) {
	for _, tt := range []struct {
		name string
		zone string
		now  string
		want string
	}{
		{"skipped midnight", "America/Santiago", "2019-09-08T03:30:00Z", "2019-09-08T04:00:00Z"},
		{"repeated midnight", "America/Havana", "2020-11-01T03:30:00Z", "2020-11-01T04:00:00Z"},
		{"skipped date", "Pacific/Apia", "2011-12-30T09:30:00Z", "2011-12-30T10:00:00Z"},
		{"extrapolated leap year", "America/New_York", "2040-12-31T23:30:00Z", "2041-01-01T05:00:00Z"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			location, err := time.LoadLocation(tt.zone)
			if err != nil {
				t.Fatal(err)
			}
			now, err := time.Parse(time.RFC3339, tt.now)
			if err != nil {
				t.Fatal(err)
			}
			want, err := time.Parse(time.RFC3339, tt.want)
			if err != nil {
				t.Fatal(err)
			}
			got := nextCalendarMidnight(now.In(location))
			if !got.Equal(want) || got.Location() != location {
				t.Errorf("nextCalendarMidnight = %v, want %v", got, want.In(location))
			}
		})
	}
}

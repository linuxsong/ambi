package ui

import "time"

// calendarReads records the views that lowered a calendar in one build pass.
type calendarReads struct {
	pass  uint64
	day   Date
	views []*viewEntry
}

// finish clears the deduplication marks from the pending pass. The view list
// can then become the committed subscriptions or be discarded.
func (r *calendarReads) finish() {
	for _, e := range r.views {
		e.calendarReading = false
	}
}

func (r *calendarReads) reset() {
	clear(r.views)
	*r = calendarReads{views: r.views[:0]}
}

// windowCalendar keeps the last presented subscriptions until a full frame
// commits. A failed or skipped build does not replace them.
type windowCalendar struct {
	live, next calendarReads
}

func (a *App) calendarNow() time.Time {
	if a.clock != nil {
		return *a.clock
	}
	if a.calendarLocation == nil {
		a.calendarLocation = systemCalendarLocation()
	}
	return time.Now().In(a.calendarLocation)
}

// calendarToday samples the civil date once for the whole build pass.
// The control lowering path prevents reuse of a subtree that reads it.
func (b *builder) calendarToday(owner View) Date {
	w := b.w
	if w.calendar == nil {
		w.calendar = &windowCalendar{}
	}
	r := &w.calendar.next
	if r.pass != b.f.pass {
		r.finish()
		r.reset()
		r.pass = b.f.pass
		r.day = verifyPureValue(w, "calendar date", func() Date {
			return DateFromTime(w.app.calendarNow())
		})
	}
	if e := w.views[owner]; !w.verifying() && e != nil && !e.calendarReading {
		e.calendarReading = true
		r.views = append(r.views, e)
	}
	return r.day
}

func (w *windowRuntime) discardCalendarReads() {
	c := w.calendar
	if c == nil {
		return
	}
	c.next.finish()
	c.next.reset()
	if len(c.live.views) == 0 {
		w.calendar = nil
	}
}

func (w *windowRuntime) commitCalendarReads(pass uint64) {
	c := w.calendar
	if c == nil {
		return
	}
	c.next.finish()
	if c.next.pass != pass {
		c.next.reset()
	}
	previousDay := c.live.day
	hadCalendar := len(c.live.views) != 0
	c.live, c.next = c.next, c.live
	c.next.reset()
	hasCalendar := len(c.live.views) != 0
	if !hasCalendar {
		w.calendar = nil
	}
	if hadCalendar != hasCalendar || hasCalendar && previousDay != c.live.day {
		w.app.refreshCalendarDay()
	}
}

// refreshCalendarZone discards the cached location on activation, on a system
// locale notification and at the scheduled midnight. Date and popup rendering
// then share the same location without reading the system on every frame.
func (a *App) refreshCalendarZone() {
	a.calendarLocation = nil
	a.refreshCalendarDay()
}

// refreshCalendarDay updates subscribers and arms one timer for the next
// civil day while at least one committed window has a calendar.
func (a *App) refreshCalendarDay() {
	var now time.Time
	var day Date
	found := false
	a.eachRuntime(func(w *windowRuntime) {
		c := w.calendar
		if c == nil || len(c.live.views) == 0 {
			return
		}
		if !found {
			now = a.calendarNow()
			day = DateFromTime(now)
			found = true
		}
		if c.live.day != day {
			for _, e := range c.live.views {
				w.dirtyView(e)
			}
			w.markDirty()
		}
	})
	if !found {
		a.calendarLocation = nil
		a.stopCalendarMidnight()
		return
	}

	deadline := nextCalendarMidnight(now)
	if a.cancelCalendarMidnight != nil && deadline.Equal(a.calendarMidnight) {
		return
	}
	a.stopCalendarMidnight()
	a.calendarMidnight = deadline
	a.cancelCalendarMidnight = a.after(deadline.Sub(now), func() {
		a.cancelCalendarMidnight = nil
		a.refreshCalendarZone()
	})
}

func (a *App) stopCalendarMidnight() {
	if a.cancelCalendarMidnight != nil {
		a.cancelCalendarMidnight()
		a.cancelCalendarMidnight = nil
	}
}

// nextCalendarMidnight finds the first change of local date. A transition
// can skip midnight or take us back to the previous day.
func nextCalendarMidnight(now time.Time) time.Time {
	year, month, day := now.Date()
	wall := time.Date(year, month, day+1, 0, 0, 0, 0, time.UTC)
	for at := now; ; {
		_, offset := at.Zone()
		midnight := wall.Add(-time.Duration(offset) * time.Second)
		_, end := at.ZoneBounds()
		if !end.IsZero() && !end.After(at) {
			// For extrapolated rules Go approximates some bounds with
			// 365-day years. Look up the next year's offset if needed.
			end = time.Date(at.UTC().Year()+1, time.January, 1, 0, 0, 0, 0, time.UTC)
			end = end.In(now.Location())
		}
		if end.IsZero() || midnight.Before(end) {
			return midnight.In(now.Location())
		}
		if y, m, d := end.Date(); y != year || m != month || d != day {
			return end
		}
		at = end
	}
}

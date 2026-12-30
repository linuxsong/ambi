package calendar

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/calendar/internal/gregorian"
	"github.com/linuxsong/ambi/core"
)

const (
	clockInitialBackoff = time.Second
	clockMaxBackoff     = time.Hour
)

type clockEnv struct {
	today  Date
	hasNow bool
	now    func() time.Time
}

func clockEnvEqual(a, b clockEnv) bool {
	return a.today == b.today && a.hasNow == b.hasNow
}

var clockEnvKey = core.NewCustomEnvironmentKey(clockEnv{}, clockEnvEqual)

func defaultClockNow() time.Time {
	return time.Now().In(systemCalendarLocation())
}

func sampleClockNow(now func() time.Time) time.Time {
	if now != nil {
		return now()
	}
	return defaultClockNow()
}

func clockLocaleEqual(a, b core.Locale) bool {
	if a.RegionalFormat != b.RegionalFormat ||
		a.HourCycle != b.HourCycle ||
		a.DecimalSeparator != b.DecimalSeparator ||
		a.GroupingSeparator != b.GroupingSeparator ||
		a.NumberGrouping != b.NumberGrouping {
		return false
	}
	if !slices.Equal(a.Languages, b.Languages) {
		return false
	}
	if a.FirstWeekday == b.FirstWeekday {
		return true
	}
	return a.FirstWeekday != nil && b.FirstWeekday != nil && *a.FirstWeekday == *b.FirstWeekday
}

type clockProps struct {
	now   func() time.Time
	child core.Element
}

type calendarClockComp struct {
	props             core.ReadSource[clockProps]
	today             *core.State[Date]
	initialNow        time.Time
	consumedInitial   bool
	armed             bool
	gen               uint64
	timer             core.TimerHandle
	scheduledDeadline time.Time
	lastLocale        core.Locale
	lastActive        bool
	lastHasCustomNow  bool
	lastDay           Date
	lastSample        time.Time
	backoff           time.Duration
}

// WithClock provides a calendar clock scope for descendants of child and
// refreshes the environment date on local midnight transitions, locale changes,
// and window reactivation via Cx.After and Cx.WindowActive.
// Passing nil for now uses the current system wall-clock time in the host time zone.
func WithClock(now func() time.Time, child core.Element) core.Element {
	resolved, ok := core.SingleSlot(child)
	if !ok {
		return resolved
	}
	props := clockProps{now: now, child: resolved}
	return core.MountWith(props, func(ic *core.InitContext, src core.ReadSource[clockProps]) *calendarClockComp {
		initial := sampleClockNow(now)
		c := &calendarClockComp{
			props:      src,
			today:      core.NewState(DateFromTime(initial)),
			initialNow: initial,
		}
		core.Effect(ic, func(*core.Cx) func() {
			return c.stopTimer
		})
		core.Effect(ic, c.syncClock)
		return c
	})
}

func (c *calendarClockComp) sampleNow() time.Time {
	return sampleClockNow(c.props.Peek().now)
}

func (c *calendarClockComp) stopTimer() {
	c.gen++
	c.armed = false
	c.timer.Stop()
	c.timer = core.TimerHandle{}
}

func (c *calendarClockComp) syncClock(cx *core.Cx) func() {
	p := c.props.Get(cx)
	loc := cx.Locale()
	active := cx.WindowActive()
	hasCustomNow := p.now != nil

	localeChanged := !clockLocaleEqual(c.lastLocale, loc)
	reactivated := !c.lastActive && active
	wasCustom := c.lastHasCustomNow
	c.lastLocale = loc
	c.lastActive = active
	c.lastHasCustomNow = hasCustomNow

	if !hasCustomNow {
		if c.armed && !wasCustom && !localeChanged && !reactivated {
			return nil
		}
		c.armAt(cx, c.takeInitialOrSample(nil), false)
		return nil
	}

	cur := c.takeInitialOrSample(p.now)
	day := DateFromTime(cur)
	deadline := gregorian.NextMidnight(cur)
	if c.armed && wasCustom && !reactivated && !localeChanged &&
		day == c.lastDay && deadline.Equal(c.scheduledDeadline) && cur.Equal(c.lastSample) {
		return nil
	}
	c.armAt(cx, cur, false)
	return nil
}

func (c *calendarClockComp) takeInitialOrSample(now func() time.Time) time.Time {
	if !c.consumedInitial {
		c.consumedInitial = true
		return c.initialNow
	}
	return sampleClockNow(now)
}

func (c *calendarClockComp) armAt(cx *core.Cx, cur time.Time, fromFire bool) {
	day := DateFromTime(cur)
	deadline := gregorian.NextMidnight(cur)
	delay := max(0, deadline.Sub(cur))
	if fromFire {
		if day != c.lastDay {
			c.backoff = 0
		} else {
			c.backoff = nextClockBackoff(c.backoff)
			delay = max(delay, c.backoff)
		}
	} else {
		c.backoff = 0
	}
	c.stopTimer()
	gen := c.gen
	c.lastDay = day
	c.lastSample = cur
	c.scheduledDeadline = deadline
	c.armed = true
	c.today.Set(day)
	c.timer = cx.After(delay, func(fcx *core.Cx) {
		c.onMidnightFire(fcx, gen)
	})
}

func (c *calendarClockComp) onMidnightFire(cx *core.Cx, gen uint64) {
	if gen != c.gen {
		return
	}
	c.armAt(cx, c.sampleNow(), true)
}

func nextClockBackoff(cur time.Duration) time.Duration {
	if cur <= 0 {
		return clockInitialBackoff
	}
	return min(cur*2, clockMaxBackoff)
}

func (c *calendarClockComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	env := clockEnv{
		today:  c.today.Get(cx),
		hasNow: p.now != nil,
		now:    c.sampleNow,
	}
	return core.WithEnvironment(clockEnvKey, env, p.child)
}

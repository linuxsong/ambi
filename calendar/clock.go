package calendar

import (
	"time"

	"github.com/linuxsong/ambi/calendar/internal/gregorian"
	"github.com/linuxsong/ambi/core"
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

type clockProps struct {
	now   func() time.Time
	child core.Element
}

type calendarClockComp struct {
	props           core.ReadSource[clockProps]
	today           *core.State[Date]
	initialNow      time.Time
	consumedInitial bool
}

// WithClock provides a calendar clock scope for descendants of child and
// refreshes the environment date at each local midnight transition via Cx.After.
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
		core.Effect(ic, c.runMidnightTimer)
		return c
	})
}

func (c *calendarClockComp) runMidnightTimer(cx *core.Cx) func() {
	p := c.props.Get(cx)
	var cur time.Time
	if !c.consumedInitial {
		cur = c.initialNow
		c.consumedInitial = true
	} else {
		cur = sampleClockNow(p.now)
	}
	c.today.Set(DateFromTime(cur))

	var handle core.TimerHandle
	cancelled := false
	var fire func(*core.Cx)
	fire = func(fcx *core.Cx) {
		if cancelled {
			return
		}
		nextNow := sampleClockNow(p.now)
		c.today.Set(DateFromTime(nextNow))
		delay := max(0, gregorian.NextMidnight(nextNow).Sub(nextNow))
		handle = fcx.After(delay, fire)
	}
	delay := max(0, gregorian.NextMidnight(cur).Sub(cur))
	handle = cx.After(delay, fire)
	return func() {
		cancelled = true
		handle.Stop()
	}
}

func (c *calendarClockComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	env := clockEnv{
		today:  c.today.Get(cx),
		hasNow: p.now != nil,
		now:    p.now,
	}
	return core.WithEnvironment(clockEnvKey, env, p.child)
}

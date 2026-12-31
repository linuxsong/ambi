package calendar

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
)

func TestClockEnvEqual(t *testing.T) {
	t.Parallel()

	d1 := DateOf(2026, time.December, 30)
	d2 := DateOf(2026, time.December, 31)
	if !clockEnvEqual(clockEnv{today: d1, hasNow: true, now: time.Now}, clockEnv{today: d1, hasNow: true, now: defaultClockNow}) {
		t.Fatal("same day and hasNow should compare equal regardless of closure identity")
	}
	if clockEnvEqual(clockEnv{today: d1, hasNow: true}, clockEnv{today: d2, hasNow: true}) {
		t.Fatal("different days must not compare equal")
	}
	if clockEnvEqual(clockEnv{today: d1, hasNow: false}, clockEnv{today: d1, hasNow: true}) {
		t.Fatal("different hasNow flags must not compare equal")
	}
}

func TestClockLocaleEqualAndBackoff(t *testing.T) {
	t.Parallel()

	mon := time.Monday
	tue := time.Tuesday
	base := core.Locale{Languages: []string{"en-US"}, RegionalFormat: "en-US", HourCycle: core.HourCycle12, FirstWeekday: &mon}
	same := core.Locale{Languages: []string{"en-US"}, RegionalFormat: "en-US", HourCycle: core.HourCycle12, FirstWeekday: &mon}
	diffDay := core.Locale{Languages: []string{"en-US"}, RegionalFormat: "en-US", HourCycle: core.HourCycle12, FirstWeekday: &tue}
	diffLang := core.Locale{Languages: []string{"zh-CN"}, RegionalFormat: "en-US", HourCycle: core.HourCycle12, FirstWeekday: &mon}
	diffFmt := core.Locale{Languages: []string{"en-US"}, RegionalFormat: "de-DE", HourCycle: core.HourCycle12, FirstWeekday: &mon}
	diffDec := core.Locale{Languages: []string{"en-US"}, RegionalFormat: "en-US", HourCycle: core.HourCycle12, FirstWeekday: &mon, DecimalSeparator: ","}
	diffGrp := core.Locale{Languages: []string{"en-US"}, RegionalFormat: "en-US", HourCycle: core.HourCycle12, FirstWeekday: &mon, GroupingSeparator: " "}
	diffNumGrp := core.Locale{Languages: []string{"en-US"}, RegionalFormat: "en-US", HourCycle: core.HourCycle12, FirstWeekday: &mon, NumberGrouping: core.DisabledNumberGrouping()}
	if !clockLocaleEqual(base, same) {
		t.Fatal("identical locales should compare equal")
	}
	if clockLocaleEqual(base, diffDay) ||
		clockLocaleEqual(base, diffLang) ||
		clockLocaleEqual(base, diffFmt) ||
		clockLocaleEqual(base, diffDec) ||
		clockLocaleEqual(base, diffGrp) ||
		clockLocaleEqual(base, diffNumGrp) {
		t.Fatal("distinct locales must not compare equal")
	}
	if got := nextClockBackoff(0); got != time.Second {
		t.Fatalf("nextClockBackoff(0) = %v, want 1s", got)
	}
	if got := nextClockBackoff(time.Second); got != 2*time.Second {
		t.Fatalf("nextClockBackoff(1s) = %v, want 2s", got)
	}
	if got := nextClockBackoff(40 * time.Minute); got != time.Hour {
		t.Fatalf("nextClockBackoff(40m) = %v, want 1h cap", got)
	}
}

// ClockProbe wraps the production clock component setup so external tests in
// package calendar_test can assert internal backoff state directly without
// importing ambi/dev from package calendar (D2-Q5).
type ClockProbe struct {
	initCount int
	comp      *calendarClockComp
}

// Mount wraps child with the same MountWith/syncClock component used by WithClock.
func (p *ClockProbe) Mount(now func() time.Time, child core.Element) core.Element {
	props := clockProps{now: now, child: child}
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
		p.initCount++
		p.comp = c
		return c
	})
}

// InitCount returns how many times the captured component initialized.
func (p *ClockProbe) InitCount() int { return p.initCount }

// Backoff returns the current backoff duration of the captured component.
func (p *ClockProbe) Backoff() time.Duration {
	if p.comp == nil {
		return -1
	}
	return p.comp.backoff
}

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

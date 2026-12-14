package ui

import (
	"testing"

	"github.com/linuxsong/ambi/internal/cldr"
)

func TestTimeFieldRegionalDayPeriod(t *testing.T) {
	for _, tag := range []string{"fr-CM", "es-AR"} {
		for _, seconds := range []bool{false, true} {
			var value TimeOfDay
			changes := 0
			h := headless(t, newView(func(*Cx) Element {
				return TimeField("time", value).Locale(Locale{RegionalFormat: tag}).
					HourCycle(HourCycle12).ShowSeconds(seconds).
					OnChange(func(_ *Cx, v TimeOfDay) { value = v; changes++ })
			}))
			h.Focus("time/hour")
			h.Type("02")
			h.Type("35")
			second := 0
			if seconds {
				h.Type("48")
				second = 48
			}
			if h.Focused() != "time/dayPeriod" || changes != 0 {
				t.Fatalf("%s seconds=%v: focus %q, changes %d", tag, seconds, h.Focused(), changes)
			}
			h.Type(cldr.DateLocale(tag).DayPeriod(true))
			h.Focus("")
			if value != TimeOf(14, 35, second) || changes != 1 || h.Find("time").Invalid {
				t.Fatalf("%s seconds=%v: value %v, changes %d", tag, seconds, value, changes)
			}
			noErrors(t, h)
		}
	}
}

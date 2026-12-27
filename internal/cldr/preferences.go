package cldr

import (
	"time"

	"github.com/linuxsong/ambi/internal/localedata"
)

// FirstWeekday returns the territory's first day of the week.
func FirstWeekday(regionalFormat string) time.Weekday {
	return localedata.FirstWeekday(regionalFormat)
}

// HourCycle returns the locale's preferred hour cycle, either 12 or 24.
func HourCycle(regionalFormat string) int {
	return localedata.HourCycle(regionalFormat)
}

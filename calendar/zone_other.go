//go:build (!darwin || ios) && (!linux || android)

package calendar

import "time"

func systemCalendarLocation() *time.Location { return time.Local }

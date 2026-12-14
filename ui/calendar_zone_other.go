//go:build (!darwin || ios) && (!linux || android)

package ui

import "time"

func systemCalendarLocation() *time.Location { return time.Local }

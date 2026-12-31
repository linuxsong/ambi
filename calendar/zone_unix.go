//go:build (darwin && !ios) || (linux && !android)

package calendar

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// systemCalendarLocation reads the current desktop zone independently of
// time.Local, which Go caches for the lifetime of the process.
func systemCalendarLocation() *time.Location {
	zone, overridden := os.LookupEnv("TZ")
	if !overridden {
		zone = "/etc/localtime"
	}
	zone = strings.TrimPrefix(zone, ":")
	if zone == "" || zone == "UTC" || zone == "Local" {
		return time.UTC
	}
	if !filepath.IsAbs(zone) {
		if location, err := time.LoadLocation(zone); err == nil {
			return location
		}
		return time.UTC
	}
	data, err := os.ReadFile(zone)
	if err != nil {
		return time.UTC
	}
	if location, err := time.LoadLocationFromTZData("Local", data); err == nil {
		return location
	}
	return time.UTC
}

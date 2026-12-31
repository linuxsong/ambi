//go:build (darwin && !ios) || (linux && !android)

package calendar

import (
	"testing"
	"time"
)

func TestSystemCalendarLocation(t *testing.T) {
	t.Setenv("TZ", "UTC")
	if loc := systemCalendarLocation(); loc != time.UTC {
		t.Fatalf("TZ=UTC got %v, want UTC", loc)
	}

	t.Setenv("TZ", "America/New_York")
	if loc := systemCalendarLocation(); loc.String() != "America/New_York" {
		t.Fatalf("TZ=America/New_York got %v, want America/New_York", loc)
	}

	t.Setenv("TZ", ":/nonexistent/zonefile")
	if loc := systemCalendarLocation(); loc != time.UTC {
		t.Fatalf("invalid TZ got %v, want UTC", loc)
	}
}

//go:build (darwin && !ios) || (linux && !android)

package ui

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCalendarReloadsZoneOnActivation(t *testing.T) {
	zoneFile := filepath.Join(t.TempDir(), "localtime")
	t.Setenv("TZ", ":"+zoneFile)
	writeZone := func(offset int) {
		t.Helper()
		// A version 1 TZif with one fixed offset and no transitions.
		var data [54]byte
		copy(data[:], "TZif")
		binary.BigEndian.PutUint32(data[36:], 1)
		binary.BigEndian.PutUint32(data[40:], 4)
		binary.BigEndian.PutUint32(data[44:], uint32(int32(offset)))
		copy(data[50:], "TST\x00")
		must(t, os.WriteFile(zoneFile, data[:], 0600))
	}
	const east, west = 14 * 3600, -12 * 3600
	writeZone(east)
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Column().Child(Calendar("calendar", Date{}), DateField("date", Date{}))
	}), HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	checkDate := func(offset int) Date {
		t.Helper()
		now := time.Now().In(time.FixedZone("expected", offset))
		day := DateFromTime(now)
		h.do(func() {
			if got := h.w.calendar.live.day; got != day {
				t.Errorf("calendar date = %s, want %s", got, day)
			}
			_, gotOffset := h.app.calendarNow().Zone()
			if gotOffset != offset {
				t.Errorf("calendar zone offset = %d, want %d", gotOffset, offset)
			}
			if want := nextCalendarMidnight(now); !h.app.calendarMidnight.Equal(want) {
				t.Errorf("midnight = %s, want %s", h.app.calendarMidnight, want)
			}
		})
		return day
	}
	checkDate(east)
	writeZone(west)
	h.do(func() {
		h.w.setActive(false)
		h.w.handle.Activate()
	})
	noErrors(t, h)
	day := checkDate(west)
	must(t, h.Click("date/choose-date"))
	if want := calendarPopupPath + "/grid/" + day.String(); h.Focused() != want {
		t.Errorf("empty popup focus = %q, want %q", h.Focused(), want)
	}
}

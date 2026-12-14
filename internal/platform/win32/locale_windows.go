//go:build windows

package win32

import (
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

var _ platform.LocaleDatePreferences = (*plat)(nil)
var _ platform.LocaleNumberPreferences = (*plat)(nil)

var procGetLocaleInfoEx = kernel32.NewProc("GetLocaleInfoEx")

const (
	localeDecimal        = 0x000e // LOCALE_SDECIMAL
	localeThousand       = 0x000f // LOCALE_STHOUSAND
	localeGrouping       = 0x0010 // LOCALE_SGROUPING
	localeTimeFormat     = 0x1003
	localeFirstDayOfWeek = 0x100c
	localeReturnNumber   = 0x20000000
)

// DatePreferences queries NLS with LOCALE_NAME_USER_DEFAULT, so the
// returned format and first weekday include the user's overrides.
func (p *plat) DatePreferences() platform.DatePreferences {
	var prefs platform.DatePreferences
	var day uint32
	if n, _, _ := procGetLocaleInfoEx.Call(0, localeFirstDayOfWeek|localeReturnNumber, uintptr(unsafe.Pointer(&day)), 2); n != 0 && day < 7 {
		prefs.FirstWeekday = new(time.Weekday((day + 1) % 7)) // NLS numbers Monday from 0.
	}
	if s := readLocaleString(localeTimeFormat); s != "" {
		prefs.HourCycle = platform.HourCycleFromPattern(s)
	}
	return prefs
}

// NumberPreferences queries NLS with LOCALE_NAME_USER_DEFAULT for decimal and
// digit grouping separators and the Windows grouping pattern, including user
// overrides.
func (p *plat) NumberPreferences() platform.NumberPreferences {
	return platform.NumberPreferences{
		DecimalSeparator:  readLocaleString(localeDecimal),
		GroupingSeparator: readLocaleString(localeThousand),
		Grouping:          platform.ParseWindowsGrouping(readLocaleString(localeGrouping)),
	}
}

func readLocaleString(lcType uint32) string {
	n, _, _ := procGetLocaleInfoEx.Call(0, uintptr(lcType), 0, 0)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n)
	if written, _, _ := procGetLocaleInfoEx.Call(0, uintptr(lcType), uintptr(unsafe.Pointer(&buf[0])), n); written != 0 {
		return windows.UTF16ToString(buf)
	}
	return ""
}

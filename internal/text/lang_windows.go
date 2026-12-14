package text

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// windowsPreferredLanguages returns the user's preferred UI languages
// (BCP 47 tags, most preferred first); nil when Windows cannot tell.
func windowsPreferredLanguages() []string {
	l, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil {
		return nil
	}
	return l
}

var procGetUserDefaultLocaleName = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetUserDefaultLocaleName")

// localeNameMaxLength is LOCALE_NAME_MAX_LENGTH, including the terminator.
const localeNameMaxLength = 85

// windowsRegionalFormat returns the user default locale ("en-GB"), which
// Settings > Time & language > Language & region calls the regional
// format; "" when Windows cannot tell.
func windowsRegionalFormat() string {
	if procGetUserDefaultLocaleName.Find() != nil {
		return ""
	}
	var buf [localeNameMaxLength]uint16
	n, _, _ := procGetUserDefaultLocaleName.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}

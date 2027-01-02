//go:build windows

package win32

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetUserDefaultLocaleName = kernel32.NewProc("GetUserDefaultLocaleName")

const uiaLocaleNameMaxLength = 85 // LOCALE_NAME_MAX_LENGTH

// Package-internal seams for testing OS UI language queries without mutating
// process or system NLS state.
var (
	uiaPreferredUILanguagesFn = defaultUIAPreferredUILanguages
	uiaUserDefaultLocaleFn    = defaultUIAUserLocaleName
)

func defaultUIAPreferredUILanguages() ([]string, error) {
	return windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
}

func defaultUIAUserLocaleName() string {
	if procGetUserDefaultLocaleName.Find() != nil {
		return ""
	}
	var buf [uiaLocaleNameMaxLength]uint16
	n, _, _ := procGetUserDefaultLocaleName.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}

func resolveCurrentUIALandmarks() uiaLandmarkStrings {
	langs, err := uiaPreferredUILanguagesFn()
	if err == nil && hasNonEmptyLocaleTag(langs) {
		return resolveUIALandmarks(langs...)
	}
	return resolveUIALandmarksWithFallback(nil, uiaUserDefaultLocaleFn())
}

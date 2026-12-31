package win32

// win32A11yBackend identifies the accessibility backend selected for a window.
type win32A11yBackend uint8

const (
	win32A11yDisabled win32A11yBackend = iota
	win32A11yNativeUIA
	win32A11yAccessKit
)

// defaultWin32A11yBackend is the single flip point for ADR-136 Stage 4B-2.
const defaultWin32A11yBackend = win32A11yAccessKit

// selectWin32A11yBackend resolves the Windows accessibility backend from
// environment values using the strict precedence:
//  1. AMBI_A11Y=0 or AMBI_ACCESSKIT=0 -> Disabled
//  2. AMBI_WIN32_UIA=1                -> NativeUIA (overrides AMBI_ACCESSKIT=1)
//  3. AMBI_ACCESSKIT=1                -> AccessKit (explicit fallback)
//  4. otherwise (including =0/unset)  -> defaultWin32A11yBackend
func selectWin32A11yBackend(a11y, accessKit, win32UIA string) win32A11yBackend {
	if a11y == "0" || accessKit == "0" {
		return win32A11yDisabled
	}
	if win32UIA == "1" {
		return win32A11yNativeUIA
	}
	if accessKit == "1" {
		return win32A11yAccessKit
	}
	return defaultWin32A11yBackend
}

package linuxdesktop

// LinuxA11yBackend identifies the accessibility backend selected for a Linux window.
type LinuxA11yBackend uint8

const (
	// LinuxA11yDisabled disables accessibility publishing for the window.
	LinuxA11yDisabled LinuxA11yBackend = iota
	// LinuxA11yNativeATSPI selects the pure-Go AT-SPI2 backend (internal/platform/atspi).
	LinuxA11yNativeATSPI
	// LinuxA11yAccessKit selects the dynamic AccessKit C library backend.
	LinuxA11yAccessKit
)

// defaultLinuxA11yBackend is the single flip point for ADR-135 Stage 2B-2.
const defaultLinuxA11yBackend = LinuxA11yAccessKit

// SelectLinuxA11yBackend resolves the Linux accessibility backend from
// environment values using the strict precedence:
//  1. AMBI_A11Y=0 or AMBI_ACCESSKIT=0 -> LinuxA11yDisabled
//  2. AMBI_ATSPI_NATIVE=1             -> LinuxA11yNativeATSPI (overrides AMBI_ACCESSKIT=1)
//  3. AMBI_ACCESSKIT=1                -> LinuxA11yAccessKit (explicit fallback)
//  4. otherwise (including =0/unset)  -> defaultLinuxA11yBackend
func SelectLinuxA11yBackend(a11y, accessKit, nativeATSPI string) LinuxA11yBackend {
	return selectLinuxA11yBackendWithDefault(a11y, accessKit, nativeATSPI, defaultLinuxA11yBackend)
}

func selectLinuxA11yBackendWithDefault(a11y, accessKit, nativeATSPI string, defaultBackend LinuxA11yBackend) LinuxA11yBackend {
	if a11y == "0" || accessKit == "0" {
		return LinuxA11yDisabled
	}
	if nativeATSPI == "1" {
		return LinuxA11yNativeATSPI
	}
	if accessKit == "1" {
		return LinuxA11yAccessKit
	}
	return defaultBackend
}

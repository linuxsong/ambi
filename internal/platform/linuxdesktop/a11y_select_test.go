package linuxdesktop

import "testing"

func TestSelectLinuxA11yBackend(t *testing.T) {
	cases := []struct {
		name        string
		a11y        string
		accessKit   string
		nativeATSPI string
		want        LinuxA11yBackend
	}{
		{name: "all_unset_uses_default", want: defaultLinuxA11yBackend},
		{name: "native_0_uses_default", nativeATSPI: "0", want: defaultLinuxA11yBackend},
		{name: "a11y_1_uses_default", a11y: "1", want: defaultLinuxA11yBackend},
		{name: "a11y_1_native_0_uses_default", a11y: "1", nativeATSPI: "0", want: defaultLinuxA11yBackend},
		{name: "invalid_values_use_default", a11y: "yes", accessKit: "true", nativeATSPI: "on", want: defaultLinuxA11yBackend},
		{name: "a11y_0_alone", a11y: "0", want: LinuxA11yDisabled},
		{name: "a11y_0_overrides_native_1", a11y: "0", nativeATSPI: "1", want: LinuxA11yDisabled},
		{name: "a11y_0_overrides_accesskit_1", a11y: "0", accessKit: "1", want: LinuxA11yDisabled},
		{name: "a11y_0_overrides_both_1", a11y: "0", accessKit: "1", nativeATSPI: "1", want: LinuxA11yDisabled},
		{name: "accesskit_0_alone", accessKit: "0", want: LinuxA11yDisabled},
		{name: "accesskit_0_overrides_native_1", accessKit: "0", nativeATSPI: "1", want: LinuxA11yDisabled},
		{name: "a11y_1_keeps_accesskit_0", a11y: "1", accessKit: "0", nativeATSPI: "1", want: LinuxA11yDisabled},
		{name: "native_1_alone", nativeATSPI: "1", want: LinuxA11yNativeATSPI},
		{name: "native_1_overrides_accesskit_1", accessKit: "1", nativeATSPI: "1", want: LinuxA11yNativeATSPI},
		{name: "a11y_1_allows_native_1", a11y: "1", nativeATSPI: "1", want: LinuxA11yNativeATSPI},
		{name: "accesskit_1_alone", accessKit: "1", want: LinuxA11yAccessKit},
		{name: "accesskit_1_overrides_native_0", accessKit: "1", nativeATSPI: "0", want: LinuxA11yAccessKit},
		{name: "a11y_1_allows_accesskit_1", a11y: "1", accessKit: "1", want: LinuxA11yAccessKit},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SelectLinuxA11yBackend(tc.a11y, tc.accessKit, tc.nativeATSPI); got != tc.want {
				t.Fatalf("SelectLinuxA11yBackend(%q, %q, %q) = %v, want %v",
					tc.a11y, tc.accessKit, tc.nativeATSPI, got, tc.want)
			}
		})
	}
}

func TestSelectLinuxA11yBackendWithNativeDefault(t *testing.T) {
	cases := []struct {
		name        string
		a11y        string
		accessKit   string
		nativeATSPI string
		want        LinuxA11yBackend
	}{
		{name: "all_unset_uses_native", want: LinuxA11yNativeATSPI},
		{name: "native_0_uses_native", nativeATSPI: "0", want: LinuxA11yNativeATSPI},
		{name: "a11y_1_uses_native", a11y: "1", want: LinuxA11yNativeATSPI},
		{name: "a11y_1_native_0_uses_native", a11y: "1", nativeATSPI: "0", want: LinuxA11yNativeATSPI},
		{name: "invalid_values_use_native", a11y: "yes", accessKit: "true", nativeATSPI: "on", want: LinuxA11yNativeATSPI},
		{name: "a11y_0_alone", a11y: "0", want: LinuxA11yDisabled},
		{name: "a11y_0_overrides_native_1", a11y: "0", nativeATSPI: "1", want: LinuxA11yDisabled},
		{name: "a11y_0_overrides_accesskit_1", a11y: "0", accessKit: "1", want: LinuxA11yDisabled},
		{name: "a11y_0_overrides_both_1", a11y: "0", accessKit: "1", nativeATSPI: "1", want: LinuxA11yDisabled},
		{name: "accesskit_0_alone", accessKit: "0", want: LinuxA11yDisabled},
		{name: "accesskit_0_overrides_native_1", accessKit: "0", nativeATSPI: "1", want: LinuxA11yDisabled},
		{name: "a11y_1_keeps_accesskit_0", a11y: "1", accessKit: "0", nativeATSPI: "1", want: LinuxA11yDisabled},
		{name: "native_1_alone", nativeATSPI: "1", want: LinuxA11yNativeATSPI},
		{name: "native_1_overrides_accesskit_1", accessKit: "1", nativeATSPI: "1", want: LinuxA11yNativeATSPI},
		{name: "a11y_1_allows_native_1", a11y: "1", nativeATSPI: "1", want: LinuxA11yNativeATSPI},
		{name: "accesskit_1_alone", accessKit: "1", want: LinuxA11yAccessKit},
		{name: "accesskit_1_overrides_native_0", accessKit: "1", nativeATSPI: "0", want: LinuxA11yAccessKit},
		{name: "a11y_1_allows_accesskit_1", a11y: "1", accessKit: "1", want: LinuxA11yAccessKit},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := selectLinuxA11yBackendWithDefault(tc.a11y, tc.accessKit, tc.nativeATSPI, LinuxA11yNativeATSPI); got != tc.want {
				t.Fatalf("selectLinuxA11yBackendWithDefault(%q, %q, %q, native) = %v, want %v",
					tc.a11y, tc.accessKit, tc.nativeATSPI, got, tc.want)
			}
		})
	}
}

package win32

import "testing"

func TestSelectWin32A11yBackend(t *testing.T) {
	cases := []struct {
		name      string
		a11y      string
		accessKit string
		win32UIA  string
		want      win32A11yBackend
	}{
		{name: "all_unset_uses_default", want: defaultWin32A11yBackend},
		{name: "uia_0_uses_default", win32UIA: "0", want: defaultWin32A11yBackend},
		{name: "a11y_1_uses_default", a11y: "1", want: defaultWin32A11yBackend},
		{name: "a11y_1_uia_0_uses_default", a11y: "1", win32UIA: "0", want: defaultWin32A11yBackend},
		{name: "invalid_values_use_default", a11y: "yes", accessKit: "true", win32UIA: "on", want: defaultWin32A11yBackend},
		{name: "a11y_0_alone", a11y: "0", want: win32A11yDisabled},
		{name: "a11y_0_overrides_uia_1", a11y: "0", win32UIA: "1", want: win32A11yDisabled},
		{name: "a11y_0_overrides_accesskit_1", a11y: "0", accessKit: "1", want: win32A11yDisabled},
		{name: "a11y_0_overrides_both_1", a11y: "0", accessKit: "1", win32UIA: "1", want: win32A11yDisabled},
		{name: "accesskit_0_alone", accessKit: "0", want: win32A11yDisabled},
		{name: "accesskit_0_overrides_uia_1", accessKit: "0", win32UIA: "1", want: win32A11yDisabled},
		{name: "a11y_1_keeps_accesskit_0", a11y: "1", accessKit: "0", win32UIA: "1", want: win32A11yDisabled},
		{name: "uia_1_alone", win32UIA: "1", want: win32A11yNativeUIA},
		{name: "uia_1_overrides_accesskit_1", accessKit: "1", win32UIA: "1", want: win32A11yNativeUIA},
		{name: "a11y_1_allows_uia_1", a11y: "1", win32UIA: "1", want: win32A11yNativeUIA},
		{name: "accesskit_1_alone", accessKit: "1", want: win32A11yAccessKit},
		{name: "accesskit_1_overrides_uia_0", accessKit: "1", win32UIA: "0", want: win32A11yAccessKit},
		{name: "a11y_1_allows_accesskit_1", a11y: "1", accessKit: "1", want: win32A11yAccessKit},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := selectWin32A11yBackend(tc.a11y, tc.accessKit, tc.win32UIA); got != tc.want {
				t.Fatalf("selectWin32A11yBackend(%q, %q, %q) = %v, want %v",
					tc.a11y, tc.accessKit, tc.win32UIA, got, tc.want)
			}
		})
	}
}

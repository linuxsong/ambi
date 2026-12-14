package platform

import "testing"

type fakeProcessNamePlatform struct {
	Platform
	name string
}

func (f fakeProcessNamePlatform) ProcessName() string { return f.name }

func TestProcessNamePlatformPrecedence(t *testing.T) {
	if got := ProcessName(fakeProcessNamePlatform{name: "Welog App"}); got != "Welog App" {
		t.Fatalf("ProcessName(ProcessNamePlatform) = %q, want Welog App", got)
	}
	// Empty platform name falls back to executable name rather than returning "".
	if got := ProcessName(fakeProcessNamePlatform{name: ""}); got == "" {
		t.Fatal("ProcessName returned empty string when ProcessNamePlatform returned empty")
	}
	if got := ProcessName(nil); got == "" {
		t.Fatal("ProcessName(nil) returned empty string")
	}
}

func TestFallbackProcessName(t *testing.T) {
	cases := []struct {
		arg0     string
		execPath string
		want     string
	}{
		{"/Applications/Notes.app/Contents/MacOS/Notes", "/ignored/exec", "Notes"},
		{`C:\Program Files\Ambi\Welog.EXE`, "", "Welog"},
		{"notes.exe", "", "notes"},
		{"", "/usr/local/bin/ambi-demo", "ambi-demo"},
		{".", `D:\bin\Tool.exe`, "Tool"},
		{"/", "..", "ambi"},
		{"", "", "ambi"},
		{".exe", "", "ambi"},
	}
	for _, tc := range cases {
		if got := fallbackProcessName(tc.arg0, tc.execPath); got != tc.want {
			t.Errorf("fallbackProcessName(%q, %q) = %q, want %q", tc.arg0, tc.execPath, got, tc.want)
		}
	}
}

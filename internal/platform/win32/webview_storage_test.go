package win32

import (
	"path/filepath"
	"testing"
)

func TestWebViewDataPath(t *testing.T) {
	for _, tc := range []struct{ id, exe, name string }{
		{" com.example.one ", "app.EXE", "com.example.one"},
		{"com.example.two", "app.EXE", "com.example.two"},
		{"com.example.one", "renamed.exe", "com.example.one"},
		{"", "app.EXE", "app"},
		{"  ", "other.exe", "other"},
		{"..", "app.exe", ""},
		{"../other", "app.exe", ""},
		{"dir\\child", "app.exe", ""},
	} {
		got, err := webViewDataPath("cache", tc.id, func() (string, error) {
			return filepath.Join("bin", tc.exe), nil
		})
		if tc.name == "" {
			if err == nil {
				t.Errorf("accepted invalid ID %q as %q", tc.id, got)
			}
		} else if err != nil || got != filepath.Join("cache", tc.name, "WebView2") {
			t.Errorf("ID %q executable %q got %q, %v", tc.id, tc.exe, got, err)
		}
	}
}

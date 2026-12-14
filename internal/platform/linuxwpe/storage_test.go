package linuxwpe

import (
	"path/filepath"
	"testing"
)

func TestWebViewStoragePaths(t *testing.T) {
	root := t.TempDir()
	data, cache := filepath.Join(root, "data"), filepath.Join(root, "cache")
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("XDG_CACHE_HOME", cache)
	for _, tc := range []struct{ id, exe, name string }{
		{" com.example.one ", "app", "com.example.one"},
		{"com.example.two", "app", "com.example.two"},
		{"com.example.one", "renamed", "com.example.one"},
		{"", "app", "app"},
		{"  ", "app.bin", "app.bin"},
		{"..", "app", ""},
		{"../other", "app", ""},
		{"id\x00other", "app", ""},
	} {
		d, c, err := storagePaths(tc.id, func() (string, error) {
			return filepath.Join("bin", tc.exe), nil
		})
		if tc.name == "" {
			if err == nil {
				t.Errorf("accepted invalid ID %q as %q / %q", tc.id, d, c)
			}
		} else if err != nil || d != filepath.Join(data, tc.name, "wpe", "data") || c != filepath.Join(cache, tc.name, "wpe", "cache") {
			t.Errorf("ID %q executable %q got %q / %q, %v", tc.id, tc.exe, d, c, err)
		}
	}

	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "relative")
	t.Setenv("HOME", root)
	d, c, err := storagePaths("com.example.one", nil)
	if err != nil || d != filepath.Join(root, ".local", "share", "com.example.one", "wpe", "data") ||
		c != filepath.Join(root, ".cache", "com.example.one", "wpe", "cache") {
		t.Fatalf("HOME fallback got %q / %q, %v", d, c, err)
	}
}

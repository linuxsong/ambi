package win32

import (
	"errors"
	"path/filepath"
	"strings"
)

// Both mounted and data-clear controllers use this environment directory.
func webViewDataPath(cache, appID string, executable func() (string, error)) (string, error) {
	name := strings.TrimSpace(appID)
	if name == "" {
		exe, err := executable()
		if err != nil {
			return "", err
		}
		name = filepath.Base(exe)
		if strings.EqualFold(filepath.Ext(name), ".exe") {
			name = name[:len(name)-len(".exe")]
		}
	}
	if !filepath.IsLocal(name) || strings.ContainsAny(name, "/\\:\x00") || strings.HasSuffix(name, ".") {
		return "", errors.New("invalid WebView2 storage name")
	}
	return filepath.Join(cache, name, "WebView2"), nil
}

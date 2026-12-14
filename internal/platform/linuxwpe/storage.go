package linuxwpe

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func storagePaths(appID string, executable func() (string, error)) (string, string, error) {
	name := strings.TrimSpace(appID)
	if name == "" {
		exe, err := executable()
		if err != nil {
			return "", "", err
		}
		name = filepath.Base(exe)
	}
	if name == "." || !filepath.IsLocal(name) || strings.ContainsAny(name, "/\\\x00") {
		return "", "", errors.New("linuxwpe: invalid storage name")
	}
	data, cache := os.Getenv("XDG_DATA_HOME"), os.Getenv("XDG_CACHE_HOME")
	if !filepath.IsAbs(data) {
		data = filepath.Join(os.Getenv("HOME"), ".local", "share")
	}
	if !filepath.IsAbs(cache) {
		cache = filepath.Join(os.Getenv("HOME"), ".cache")
	}
	if !filepath.IsAbs(data) || !filepath.IsAbs(cache) {
		return "", "", errors.New("linuxwpe: no absolute XDG storage directory")
	}
	return filepath.Join(data, name, "wpe", "data"), filepath.Join(cache, name, "wpe", "cache"), nil
}

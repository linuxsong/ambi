//go:build !windows

package text

func windowsPreferredLanguages() []string { return nil }

func windowsRegionalFormat() string { return "" }

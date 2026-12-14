//go:build !(linux && !android && (amd64 || arm64))

package ui

func showStartupPlatformFatalDialog(string, string) {}

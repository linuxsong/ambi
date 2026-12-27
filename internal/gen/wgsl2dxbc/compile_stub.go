//go:build !windows || (!amd64 && !arm64)

package main

import "errors"

var errWindowsCompilerOnly = errors.New("wgsl2dxbc: d3dcompiler_47.dll compilation requires windows/amd64 or windows/arm64")

func compileDXBCOnce(_, _ string) error {
	return errWindowsCompilerOnly
}

func compileDXBCWindows(_, _ string) error {
	return errWindowsCompilerOnly
}

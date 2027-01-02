//go:build !wasm && !android && !ios

package core

import "runtime"

func platformAllowsRenderThread() bool {
	return true
}

func isWindowsRuntimePlatform() bool {
	return runtime.GOOS == "windows"
}

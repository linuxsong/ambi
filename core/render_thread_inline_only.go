//go:build wasm || android || ios

package core

func platformAllowsRenderThread() bool {
	return false
}

func isWindowsRuntimePlatform() bool {
	return false
}

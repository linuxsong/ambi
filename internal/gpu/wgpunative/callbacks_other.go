//go:build !windows && !wasm && !android && !ios

package wgpunative

import "github.com/ebitengine/purego"

func newCallbacks() {
	callbacks.requestAdapter = purego.NewCallback(func(status uint32, adapter uintptr, msg nativeStringView, token, _ uintptr) {
		complete(token, status, adapter, msg)
	})
	callbacks.requestDevice = purego.NewCallback(func(status uint32, device uintptr, msg nativeStringView, token, _ uintptr) {
		completeDevice(token, status, device, msg)
	})
	callbacks.bufferMap = purego.NewCallback(func(status uint32, msg nativeStringView, token, _ uintptr) {
		complete(token, status, 0, msg)
	})
	callbacks.deviceLost = purego.NewCallback(func(_ uintptr, reason uint32, msg nativeStringView, token, _ uintptr) {
		onDeviceLost(reason, msg, token)
	})
	callbacks.uncapturedErrorEvent = purego.NewCallback(func(_ uintptr, kind uint32, msg nativeStringView, token, _ uintptr) {
		onUncapturedError(kind, msg, token)
	})
	callbacks.log = purego.NewCallback(func(level uint32, msg nativeStringView, _ uintptr) {
		onWGPULog(level, msg)
	})
}

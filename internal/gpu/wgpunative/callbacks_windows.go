package wgpunative

import "github.com/ebitengine/purego"

// On Windows purego.NewCallback is syscall.NewCallback: no argument may be
// larger than a pointer and the function must return one uintptr. The Win64
// ABI passes the 16-byte WGPUStringView by reference, so the message arrives
// as a pointer; the native callbacks return void and ignore the result.
func newCallbacks() {
	callbacks.requestAdapter = purego.NewCallback(func(status uint32, adapter uintptr, msg *nativeStringView, token, _ uintptr) uintptr {
		complete(token, status, adapter, *msg)
		return 0
	})
	callbacks.requestDevice = purego.NewCallback(func(status uint32, device uintptr, msg *nativeStringView, token, _ uintptr) uintptr {
		completeDevice(token, status, device, *msg)
		return 0
	})
	callbacks.bufferMap = purego.NewCallback(func(status uint32, msg *nativeStringView, token, _ uintptr) uintptr {
		complete(token, status, 0, *msg)
		return 0
	})
	callbacks.deviceLost = purego.NewCallback(func(_ uintptr, reason uint32, msg *nativeStringView, token, _ uintptr) uintptr {
		onDeviceLost(reason, *msg, token)
		return 0
	})
	callbacks.uncapturedErrorEvent = purego.NewCallback(func(_ uintptr, kind uint32, msg *nativeStringView, token, _ uintptr) uintptr {
		onUncapturedError(kind, *msg, token)
		return 0
	})
	callbacks.log = purego.NewCallback(func(level uint32, msg *nativeStringView, _ uintptr) uintptr {
		onWGPULog(level, *msg)
		return 0
	})
}

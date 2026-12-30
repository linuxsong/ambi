package wgpunative

import (
	"github.com/ebitengine/purego"

	"github.com/linuxsong/ambi/internal/platform"
)

func derefStringView(msg *nativeStringView) nativeStringView {
	if msg == nil {
		return nativeStringView{}
	}
	return *msg
}

func wgpuRequestAdapterCB(status uint32, adapter uintptr, msg *nativeStringView, token, _ uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 0
			platform.CatchActiveFFIPanic(r)
		}
	}()
	if platform.ActiveFFITripped() {
		return 0
	}
	complete(token, status, adapter, derefStringView(msg))
	return 0
}

func wgpuRequestDeviceCB(status uint32, device uintptr, msg *nativeStringView, token, _ uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 0
			platform.CatchActiveFFIPanic(r)
		}
	}()
	if platform.ActiveFFITripped() {
		return 0
	}
	completeDevice(token, status, device, derefStringView(msg))
	return 0
}

func wgpuBufferMapCB(status uint32, msg *nativeStringView, token, _ uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 0
			platform.CatchActiveFFIPanic(r)
		}
	}()
	if platform.ActiveFFITripped() {
		return 0
	}
	complete(token, status, 0, derefStringView(msg))
	return 0
}

func wgpuDeviceLostCB(_ uintptr, reason uint32, msg *nativeStringView, token, _ uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 0
			platform.CatchActiveFFIPanic(r)
		}
	}()
	if platform.ActiveFFITripped() {
		return 0
	}
	onDeviceLost(reason, derefStringView(msg), token)
	return 0
}

func wgpuUncapturedErrorCB(_ uintptr, kind uint32, msg *nativeStringView, token, _ uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 0
			platform.CatchActiveFFIPanic(r)
		}
	}()
	if platform.ActiveFFITripped() {
		return 0
	}
	onUncapturedError(kind, derefStringView(msg), token)
	return 0
}

func wgpuLogCB(level uint32, msg *nativeStringView, _ uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 0
			platform.CatchActiveFFIPanic(r)
		}
	}()
	if platform.ActiveFFITripped() {
		return 0
	}
	onWGPULog(level, derefStringView(msg))
	return 0
}

// On Windows purego.NewCallback is syscall.NewCallback: no argument may be
// larger than a pointer and the function must return one uintptr. The Win64
// ABI passes the 16-byte WGPUStringView by reference, so the message arrives
// as a pointer; the native callbacks return void and ignore the result.
func newCallbacks() {
	callbacks.requestAdapter = purego.NewCallback(wgpuRequestAdapterCB)
	callbacks.requestDevice = purego.NewCallback(wgpuRequestDeviceCB)
	callbacks.bufferMap = purego.NewCallback(wgpuBufferMapCB)
	callbacks.deviceLost = purego.NewCallback(wgpuDeviceLostCB)
	callbacks.uncapturedErrorEvent = purego.NewCallback(wgpuUncapturedErrorCB)
	callbacks.log = purego.NewCallback(wgpuLogCB)
}

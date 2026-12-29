//go:build !windows && !wasm && !android && !ios

package wgpunative

import (
	"github.com/ebitengine/purego"

	"github.com/linuxsong/ambi/internal/platform"
)

func wgpuRequestAdapterCB(status uint32, adapter uintptr, msg nativeStringView, token, _ uintptr) {
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
	}()
	complete(token, status, adapter, msg)
}

func wgpuRequestDeviceCB(status uint32, device uintptr, msg nativeStringView, token, _ uintptr) {
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
	}()
	completeDevice(token, status, device, msg)
}

func wgpuBufferMapCB(status uint32, msg nativeStringView, token, _ uintptr) {
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
	}()
	complete(token, status, 0, msg)
}

func wgpuDeviceLostCB(_ uintptr, reason uint32, msg nativeStringView, token, _ uintptr) {
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
	}()
	onDeviceLost(reason, msg, token)
}

func wgpuUncapturedErrorCB(_ uintptr, kind uint32, msg nativeStringView, token, _ uintptr) {
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
	}()
	onUncapturedError(kind, msg, token)
}

func wgpuLogCB(level uint32, msg nativeStringView, _ uintptr) {
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
	}()
	onWGPULog(level, msg)
}

func newCallbacks() {
	callbacks.requestAdapter = purego.NewCallback(wgpuRequestAdapterCB)
	callbacks.requestDevice = purego.NewCallback(wgpuRequestDeviceCB)
	callbacks.bufferMap = purego.NewCallback(wgpuBufferMapCB)
	callbacks.deviceLost = purego.NewCallback(wgpuDeviceLostCB)
	callbacks.uncapturedErrorEvent = purego.NewCallback(wgpuUncapturedErrorCB)
	callbacks.log = purego.NewCallback(wgpuLogCB)
}

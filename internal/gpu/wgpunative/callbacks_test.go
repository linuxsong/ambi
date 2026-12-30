//go:build !wasm && !android && !ios

package wgpunative

import (
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"

	"github.com/linuxsong/ambi/internal/platform"
)

// The native callbacks are called through the C calling convention with the
// signatures of webgpu.h, so a Go signature that does not match the platform
// ABI (on Windows the message arrives by reference) misreads the arguments.
func TestCallbacksDecodeArguments(t *testing.T) {
	initCallbacks()
	text := []byte("callback message")
	msg := stringView{data: unsafe.SliceData(text), length: uintptr(len(text))}
	defer runtime.KeepAlive(text)

	result := func(call func(token uintptr)) *asyncResult {
		r := &asyncResult{}
		token := newToken()
		receivers.Store(token, r)
		defer receivers.Delete(token)
		call(token)
		return r
	}
	var requestAdapter, requestDevice func(status uint32, handle uintptr, msg stringView, userdata1, userdata2 uintptr)
	var bufferMap func(status uint32, msg stringView, userdata1, userdata2 uintptr)
	purego.RegisterFunc(&requestAdapter, callbacks.requestAdapter)
	purego.RegisterFunc(&requestDevice, callbacks.requestDevice)
	purego.RegisterFunc(&bufferMap, callbacks.bufferMap)
	for _, c := range []struct {
		name   string
		call   func(token uintptr)
		status uint32
		handle uintptr
	}{
		{"requestAdapter", func(token uintptr) { requestAdapter(2, 0xada, msg, token, 7) }, 2, 0xada},
		{"requestDevice", func(token uintptr) { requestDevice(3, 0xde1, msg, token, 7) }, 3, 0xde1},
		{"bufferMap", func(token uintptr) { bufferMap(4, msg, token, 7) }, 4, 0},
	} {
		r := result(c.call)
		if !r.done || r.status != c.status || r.handle != c.handle || r.msg != string(text) {
			t.Errorf("%s: got %+v, want status %d handle %#x msg %q", c.name, *r, c.status, c.handle, text)
		}
	}

	var deviceLost, uncapturedError func(device uintptr, kind uint32, msg stringView, userdata1, userdata2 uintptr)
	purego.RegisterFunc(&deviceLost, callbacks.deviceLost)
	purego.RegisterFunc(&uncapturedError, callbacks.uncapturedErrorEvent)
	for _, c := range []struct {
		name string
		call func(token uintptr)
		err  string
		lost bool
	}{
		{"deviceLost", func(token uintptr) { deviceLost(0xde1, 2, msg, token, 7) }, "device lost (reason 2): callback message", true},
		{"uncapturedError", func(token uintptr) { uncapturedError(0xde1, 2, msg, token, 7) }, "uncaptured validation error: callback message", false},
	} {
		s := &faultSink{}
		token := newToken()
		receivers.Store(token, s)
		c.call(token)
		receivers.Delete(token)
		if err := s.get(); err == nil || !strings.HasSuffix(err.Error(), c.err) || s.deviceLost() != c.lost {
			t.Errorf("%s: error %v lost %v, want %q lost %v", c.name, err, s.deviceLost(), c.err, c.lost)
		}
	}
}

// wgpu-native reports empty messages with a dangling non-nil data address
// (Rust's empty slice is 0x1). A callback that types it as a Go pointer
// throws "invalid pointer found on stack" when the runtime copies the stack
// during the callback, here forced by concurrent collections and stack growth.
func TestCallbacksAcceptDanglingEmptyMessage(t *testing.T) {
	initCallbacks()
	type cStringView struct{ data, _ uintptr } // as the C caller passes it (data, length)
	var bufferMap func(status uint32, msg cStringView, userdata1, userdata2 uintptr)
	purego.RegisterFunc(&bufferMap, callbacks.bufferMap)

	stop := make(chan struct{})
	collected := make(chan struct{})
	go func() {
		defer close(collected)
		for {
			select {
			case <-stop:
				return
			default:
				runtime.GC()
			}
		}
	}()
	defer func() { close(stop); <-collected }()

	for deadline := time.Now().Add(200 * time.Millisecond); time.Now().Before(deadline); {
		growStack(32)
		r := &asyncResult{}
		token := newToken()
		receivers.Store(token, r)
		bufferMap(requestStatusSuccess, cStringView{data: 1}, token, 0)
		receivers.Delete(token)
		if !r.done || r.msg != "" {
			t.Fatalf("got %+v, want done with an empty message", *r)
		}
	}
}

// growStack recurses through about depth KiB of stack so the next collection
// can shrink it.
func growStack(depth int) byte {
	var pad [1024]byte
	if depth == 0 {
		return pad[0]
	}
	pad[depth%len(pad)] = byte(depth)
	return growStack(depth-1) + pad[depth%len(pad)]
}

type panickingLogWriter struct {
	msg string
}

func (w panickingLogWriter) Write([]byte) (int, error) {
	panic(w.msg)
}

func TestCallbacksFFIPanicGuarded(t *testing.T) {
	initCallbacks()

	t.Run("LogCallback", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		wgpuLog.writeMu.Lock()
		origWriter := wgpuLog.writer
		wgpuLog.writer = panickingLogWriter{msg: "wgpu-log-ffi-boom"}
		wgpuLog.writeMu.Unlock()
		defer func() {
			wgpuLog.writeMu.Lock()
			wgpuLog.writer = origWriter
			wgpuLog.writeMu.Unlock()
		}()

		var logCB func(level uint32, msg stringView, userdata uintptr)
		purego.RegisterFunc(&logCB, callbacks.log)
		msgBytes := []byte("boom")
		sv := stringView{data: unsafe.SliceData(msgBytes), length: uintptr(len(msgBytes))}
		defer runtime.KeepAlive(msgBytes)

		logCB(logLevelError, sv, 0)
		if !g.Tripped() || g.Fatal().Value != "wgpu-log-ffi-boom" {
			t.Fatalf("log callback guard fatal = %#v, want wgpu-log-ffi-boom", g.Fatal())
		}
	})

	t.Run("RequestDeviceLateReleaseCallback", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		origRel := lateDeviceRelease.Load()
		panicRel := func(uintptr) { panic("wgpu-request-device-ffi-boom") }
		lateDeviceRelease.Store(&panicRel)
		defer lateDeviceRelease.Store(origRel)

		var reqDev func(status uint32, device uintptr, msg stringView, userdata1, userdata2 uintptr)
		purego.RegisterFunc(&reqDev, callbacks.requestDevice)
		reqDev(requestStatusSuccess, 0x1234, stringView{}, newToken(), 0)
		if !g.Tripped() || g.Fatal().Value != "wgpu-request-device-ffi-boom" {
			t.Fatalf("requestDevice callback guard fatal = %#v, want wgpu-request-device-ffi-boom", g.Fatal())
		}
	})

	t.Run("TrippedEntryShortCircuitsAll6CallbacksAndCompleteDevice", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)
		g.Catch("pre-tripped-wgpu")

		var lateRelCalls int
		origRel := lateDeviceRelease.Load()
		spyRel := func(uintptr) { lateRelCalls++ }
		lateDeviceRelease.Store(&spyRel)
		defer lateDeviceRelease.Store(origRel)

		wgpuLog.writeMu.Lock()
		origWriter := wgpuLog.writer
		var logWrites int
		wgpuLog.writer = countingLogWriter{onWrite: func() { logWrites++ }}
		wgpuLog.writeMu.Unlock()
		defer func() {
			wgpuLog.writeMu.Lock()
			wgpuLog.writer = origWriter
			wgpuLog.writeMu.Unlock()
		}()

		msgBytes := []byte("blocked")
		sv := stringView{data: unsafe.SliceData(msgBytes), length: uintptr(len(msgBytes))}
		defer runtime.KeepAlive(msgBytes)

		rAdapter, tokAdapter := &asyncResult{}, newToken()
		rDevice, tokDevice := &asyncResult{}, newToken()
		rMap, tokMap := &asyncResult{}, newToken()
		sLost, tokLost := &faultSink{}, newToken()
		sErr, tokErr := &faultSink{}, newToken()
		receivers.Store(tokAdapter, rAdapter)
		receivers.Store(tokDevice, rDevice)
		receivers.Store(tokMap, rMap)
		receivers.Store(tokLost, sLost)
		receivers.Store(tokErr, sErr)
		defer func() {
			receivers.Delete(tokAdapter)
			receivers.Delete(tokDevice)
			receivers.Delete(tokMap)
			receivers.Delete(tokLost)
			receivers.Delete(tokErr)
		}()

		var requestAdapter, requestDevice func(status uint32, handle uintptr, msg stringView, userdata1, userdata2 uintptr)
		var bufferMap func(status uint32, msg stringView, userdata1, userdata2 uintptr)
		var deviceLost, uncapturedError func(device uintptr, kind uint32, msg stringView, userdata1, userdata2 uintptr)
		var logCB func(level uint32, msg stringView, userdata uintptr)
		purego.RegisterFunc(&requestAdapter, callbacks.requestAdapter)
		purego.RegisterFunc(&requestDevice, callbacks.requestDevice)
		purego.RegisterFunc(&bufferMap, callbacks.bufferMap)
		purego.RegisterFunc(&deviceLost, callbacks.deviceLost)
		purego.RegisterFunc(&uncapturedError, callbacks.uncapturedErrorEvent)
		purego.RegisterFunc(&logCB, callbacks.log)

		requestAdapter(2, 0xada, sv, tokAdapter, 0)
		requestDevice(3, 0xde1, sv, tokDevice, 0)
		bufferMap(4, sv, tokMap, 0)
		deviceLost(0xde1, 2, sv, tokLost, 0)
		uncapturedError(0xde1, 2, sv, tokErr, 0)
		logCB(logLevelError, sv, 0)
		completeDevice(newToken(), requestStatusSuccess, 0x5678, nativeStringView{})

		if rAdapter.done || rDevice.done || rMap.done || sLost.get() != nil || sErr.get() != nil || logWrites != 0 || lateRelCalls != 0 {
			t.Fatalf("tripped wgpu callbacks leaked work: adapter=%v device=%v map=%v lost=%v err=%v logs=%d lateRel=%d",
				rAdapter.done, rDevice.done, rMap.done, sLost.get(), sErr.get(), logWrites, lateRelCalls)
		}
	})

	t.Run("AwaitShortCircuitsOnPreTripAndMidProgressTrip", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		// 1. Mid-progress trip stops subsequent progress() calls immediately (count == 1, !done).
		var startCalls, progressCalls int
		res := await(
			func(uintptr) { startCalls++ },
			func() {
				progressCalls++
				g.Catch("wgpu-await-mid-trip")
			},
			10,
		)
		if res.done || startCalls != 1 || progressCalls != 1 {
			t.Fatalf("mid-progress trip await mismatch: done=%v start=%d progress=%d, want false/1/1",
				res.done, startCalls, progressCalls)
		}

		// 2. Pre-tripped entry skips start() and progress() completely (0 calls, !done).
		startCalls, progressCalls = 0, 0
		res = await(
			func(uintptr) { startCalls++ },
			func() { progressCalls++ },
			10,
		)
		if res.done || startCalls != 0 || progressCalls != 0 {
			t.Fatalf("pre-tripped await mismatch: done=%v start=%d progress=%d, want false/0/0",
				res.done, startCalls, progressCalls)
		}
	})
}

type countingLogWriter struct {
	onWrite func()
}

func (w countingLogWriter) Write(p []byte) (int, error) {
	if w.onWrite != nil {
		w.onWrite()
	}
	return len(p), nil
}

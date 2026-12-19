//go:build darwin && !ios

package main

import (
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

func TestDarwinOSMetricsABISizesAndOffsets(t *testing.T) {
	if got := unsafe.Sizeof(darwinRusageInfoV4Struct{}); got != 296 {
		t.Fatalf("sizeof(darwinRusageInfoV4Struct) = %d, want 296", got)
	}
	if got := unsafe.Offsetof(darwinRusageInfoV4Struct{}.pkgIdleWkups); got != 32 {
		t.Fatalf("offsetof(pkgIdleWkups) = %d, want 32", got)
	}
	if got := unsafe.Offsetof(darwinRusageInfoV4Struct{}.interruptWkups); got != 40 {
		t.Fatalf("offsetof(interruptWkups) = %d, want 40", got)
	}
	if got := unsafe.Offsetof(darwinRusageInfoV4Struct{}.cycles); got != 256 {
		t.Fatalf("offsetof(cycles) = %d, want 256", got)
	}
	if got := unsafe.Sizeof(darwinTaskEventsInfoStruct{}); got != 32 {
		t.Fatalf("sizeof(darwinTaskEventsInfoStruct) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(darwinTaskPowerInfoStruct{}); got != 48 {
		t.Fatalf("sizeof(darwinTaskPowerInfoStruct) = %d, want 48", got)
	}
	if got := unsafe.Sizeof(darwinProcThreadInfo{}); got != 112 {
		t.Fatalf("sizeof(darwinProcThreadInfo) = %d, want 112", got)
	}
}

func currentDarwinTIDForTest(t *testing.T) uint64 {
	t.Helper()
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatalf("dlopen libSystem: %v", err)
	}
	defer func() { _ = purego.Dlclose(lib) }()
	sym, err := purego.Dlsym(lib, "pthread_threadid_np")
	if err != nil {
		t.Fatalf("dlsym pthread_threadid_np: %v", err)
	}
	var tid uint64
	rc, _, _ := purego.SyscallN(sym, 0, uintptr(unsafe.Pointer(&tid)))
	if int32(rc) != 0 || tid == 0 {
		t.Fatalf("pthread_threadid_np rc=%d tid=%d", int32(rc), tid)
	}
	return tid
}

// TestDarwinOSSamplerPinnedThreadSeparation verifies that Darwin process and
// pinned-thread metrics separate an active thread from a sleeping thread.
// Direct purego.SyscallN calls satisfy Go's //go:uintptrescapes rule, which
// causes variadic argument slices to escape; sample() runs only twice outside
// the idle measurement window, so it does not affect zero-allocation window
// accounting.
func TestDarwinOSSamplerPinnedThreadSeparation(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	busyTID := currentDarwinTIDForTest(t)

	idleTIDCh := make(chan uint64, 1)
	stopIdle := make(chan struct{})
	doneIdle := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(doneIdle)
		idleTIDCh <- currentDarwinTIDForTest(t)
		<-stopIdle
	}()
	idleTID := <-idleTIDCh
	defer func() {
		close(stopIdle)
		<-doneIdle
	}()

	// Allow the parked goroutine's OS thread to settle into sleep.
	time.Sleep(20 * time.Millisecond)

	var sampler osSampler
	sampler.warm()
	defer sampler.close()
	sampler.bindThreads(busyTID, idleTID)
	_ = sampler.sample()

	start := sampler.sample()
	// Burn ~15 ms of CPU on the busy pinned thread while the idle thread sleeps.
	deadline := time.Now().Add(15 * time.Millisecond)
	var sink uint64
	for time.Now().Before(deadline) {
		sink++
	}
	runtime.KeepAlive(sink)
	end := sampler.sample()

	cfg := config{
		threadCPUWarnPer10s: 10 * time.Millisecond,
		threadCswWarnPer10s: 20,
	}
	rep := computeOSMetricsReport(cfg, int64(15*time.Millisecond), start, end)
	if !rep.Available || !rep.Process.Available || !rep.Process.CPUAvailable ||
		!rep.Process.WakeupsAvailable || !rep.Process.ContextSwitchesAvailable {
		t.Fatalf("expected darwin process metrics available: %+v", rep)
	}
	if !rep.UIThread.Available || !rep.UIThread.CPUAvailable || !rep.UIThread.CPUSplitAvailable ||
		rep.UIThread.TID != busyTID || rep.UIThread.TotalMS <= 0 {
		t.Fatalf("expected busy pinned thread split CPU > 0, got %+v", rep.UIThread)
	}
	if !rep.RenderThread.Available || !rep.RenderThread.CPUAvailable || !rep.RenderThread.CPUSplitAvailable ||
		rep.RenderThread.TID != idleTID || rep.RenderThread.TotalMS > 1.0 {
		t.Fatalf("expected sleeping pinned thread CPU near 0, got %+v", rep.RenderThread)
	}
}

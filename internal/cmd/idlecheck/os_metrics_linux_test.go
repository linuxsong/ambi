//go:build linux && !android

package main

import (
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLinuxOSSamplerPinnedThreadSeparation(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	busyTID := uint64(unix.Gettid())

	idleTIDCh := make(chan uint64, 1)
	stopIdle := make(chan struct{})
	doneIdle := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(doneIdle)
		idleTIDCh <- uint64(unix.Gettid())
		<-stopIdle
	}()
	idleTID := <-idleTIDCh
	defer func() {
		close(stopIdle)
		<-doneIdle
	}()

	time.Sleep(20 * time.Millisecond)

	var sampler osSampler
	sampler.warm()
	defer sampler.close()
	sampler.bindThreads(busyTID, idleTID)
	_ = sampler.sample()

	start := sampler.sample()
	deadline := time.Now().Add(20 * time.Millisecond)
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
	rep := computeOSMetricsReport(cfg, int64(20*time.Millisecond), start, end)
	if !rep.Available || !rep.Process.Available || !rep.Process.CPUAvailable || !rep.Process.ContextSwitchesAvailable {
		t.Fatalf("expected linux process metrics available: %+v", rep)
	}
	if !rep.UIThread.Available || !rep.UIThread.CPUAvailable || rep.UIThread.CPUSplitAvailable ||
		!rep.UIThread.ContextSwitchesAvailable || rep.UIThread.TID != busyTID || rep.UIThread.TotalMS <= 0 {
		t.Fatalf("expected busy pinned thread total CPU > 0 and csw available, got %+v", rep.UIThread)
	}
	if !rep.RenderThread.Available || !rep.RenderThread.CPUAvailable || rep.RenderThread.CPUSplitAvailable ||
		!rep.RenderThread.ContextSwitchesAvailable || rep.RenderThread.TID != idleTID ||
		rep.RenderThread.TotalMS > 2.0 || rep.RenderThread.TotalContextSwitches > 2 {
		t.Fatalf("expected sleeping pinned thread near 0 CPU and csw, got %+v", rep.RenderThread)
	}
}

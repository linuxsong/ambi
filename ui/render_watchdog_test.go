package ui

import (
	"os"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
)

type stageBlockingDevice struct {
	webgpu.Device
	mu         sync.Mutex
	blockStage gpu.CallStage
	entered    chan gpu.CallStage
	gate       chan struct{}
}

func newStageBlockingDevice() *stageBlockingDevice {
	return &stageBlockingDevice{
		Device:  webgputest.New(),
		entered: make(chan gpu.CallStage, 8),
	}
}

func (d *stageBlockingDevice) arm(stage gpu.CallStage) chan struct{} {
	gate := make(chan struct{})
	d.mu.Lock()
	d.blockStage = stage
	d.gate = gate
	d.mu.Unlock()
	return gate
}

func (d *stageBlockingDevice) waitIfBlocked(stage gpu.CallStage) {
	d.mu.Lock()
	match := d.blockStage == stage && d.gate != nil
	gate := d.gate
	if match {
		d.blockStage = gpu.CallIdle
		d.gate = nil
	}
	d.mu.Unlock()
	if match {
		d.entered <- stage
		<-gate
	}
}

func (d *stageBlockingDevice) CurrentTexture(s webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	d.waitIfBlocked(gpu.CallAcquire)
	return d.Device.CurrentTexture(s)
}

func (d *stageBlockingDevice) Submit(cb webgpu.CommandBuffer) {
	d.waitIfBlocked(gpu.CallSubmit)
	d.Device.Submit(cb)
}

func (d *stageBlockingDevice) Present(s webgpu.Surface) webgpu.SurfaceStatus {
	d.waitIfBlocked(gpu.CallPresent)
	return d.Device.Present(s)
}

func drainFakePlatform(plat *fakeThreadedPlatform) {
	for {
		select {
		case fn := <-plat.work:
			if fn != nil {
				fn()
			}
		default:
			return
		}
	}
}

func TestThreadedRenderWatchdog(t *testing.T) {
	dev := newStageBlockingDevice()
	backend := newWebGPUTestBackend(dev)
	plat := newFakeThreadedPlatform()
	app := newApp(plat, nil)
	app.gpu = backend
	exec := newThreadedRenderExecutor(app, backend)
	exec.watchdog.mu.Lock()
	exec.watchdog.threshold = 25 * time.Millisecond
	reportsCh := make(chan watchdogReport, 16)
	exec.watchdog.onReport = func(rep watchdogReport) {
		reportsCh <- rep
	}
	exec.watchdog.mu.Unlock()
	app.executor = exec

	pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
	w := newWindowRuntime(app, "w1", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element {
		return Div().ID("box").Width(40).Height(40)
	}))
	app.windows = append(app.windows, w)
	w.plat = pw
	exec.registerWindow(w, pw.Target())
	defer func() {
		exec.closeWindow(w, nil)
		exec.shutdown(nil)
		drainFakePlatform(plat)
	}()

	stages := []gpu.CallStage{gpu.CallAcquire, gpu.CallSubmit, gpu.CallPresent}
	for _, st := range stages {
		gate := dev.arm(st)
		w.markDirty()
		w.produceFrame(true)
		drainFakePlatform(plat)

		select {
		case got := <-dev.entered:
			if got != st {
				close(gate)
				t.Fatalf("blocked on %s, want %s", got, st)
			}
		case <-time.After(2 * time.Second):
			close(gate)
			t.Fatalf("timed out waiting for render thread to enter %s", st)
		}

		var rep watchdogReport
		select {
		case rep = <-reportsCh:
		case <-time.After(2 * time.Second):
			close(gate)
			t.Fatalf("timed out waiting for watchdog report on %s", st)
		}
		if rep.Call != st.String() {
			close(gate)
			t.Fatalf("watchdog call = %q, want %q", rep.Call, st.String())
		}
		if rep.Window != "w1" || rep.Driver == "" || rep.PresentMode != "FIFO" {
			close(gate)
			t.Fatalf("incomplete watchdog diagnostic: %+v", rep)
		}
		if rep.Elapsed < 20*time.Millisecond {
			close(gate)
			t.Fatalf("watchdog reported too early: %+v", rep)
		}

		// Ensure the same stalled call is only reported once even if kept blocked.
		time.Sleep(45 * time.Millisecond)
		select {
		case extra := <-reportsCh:
			close(gate)
			t.Fatalf("unexpected duplicate watchdog report for %s: %+v", st, extra)
		default:
		}

		close(gate)
		targetGen := w.presented.gen
		waitForCond(t, "frame after watchdog unblock", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w.visualGen >= targetGen
		})
	}

	// Verify idle wait emits no spurious reports and only a single timer was created.
	time.Sleep(60 * time.Millisecond)
	select {
	case extra := <-reportsCh:
		t.Fatalf("unexpected watchdog report while idle: %+v", extra)
	default:
	}
	if creates := exec.watchdog.timerCreates.Load(); creates != 1 {
		t.Fatalf("watchdog timerCreates = %d, want 1", creates)
	}
}

func TestRenderExecutorSelectionByEnv(t *testing.T) {
	t.Setenv(renderThreadEnv, "")
	_ = os.Unsetenv(renderThreadEnv)
	plat := newFakeThreadedPlatform()
	backend := newWebGPUTestBackend(webgputest.New())

	appUnset := newApp(plat, nil)
	appUnset.gpu = backend
	if wantThreadedExecutor() {
		t.Fatalf("wantThreadedExecutor should be false when %s is unset", renderThreadEnv)
	}
	if exec := selectRenderExecutor(appUnset, wantThreadedExecutor()); exec.deferConfigure() {
		t.Fatal("unset env must select inline executor")
	}

	t.Setenv(renderThreadEnv, "0")
	if wantThreadedExecutor() {
		t.Fatalf("wantThreadedExecutor should be false when %s=0", renderThreadEnv)
	}
	if exec := selectRenderExecutor(appUnset, wantThreadedExecutor()); exec.deferConfigure() {
		t.Fatal("AMBI_RENDER_THREAD=0 must select inline executor")
	}

	t.Setenv(renderThreadEnv, "1")
	if !wantThreadedExecutor() {
		t.Fatalf("wantThreadedExecutor should be true when %s=1", renderThreadEnv)
	}
	if exec := selectRenderExecutor(appUnset, wantThreadedExecutor()); !exec.deferConfigure() {
		t.Fatal("AMBI_RENDER_THREAD=1 on desktop platform must select threaded executor")
	}

	appInlinePlat := newApp(&inlineReqFakePlatform{fakeThreadedPlatform: plat, requireInline: true}, nil)
	appInlinePlat.gpu = backend
	if exec := selectRenderExecutor(appInlinePlat, true); exec.deferConfigure() {
		t.Fatal("RequiresInlinePresentation platform must fall back to inline executor")
	}

	appHeadless := newApp(nil, nil)
	if exec := selectRenderExecutor(appHeadless, true); exec.deferConfigure() {
		t.Fatal("headless app without platform must stay inline")
	}
}

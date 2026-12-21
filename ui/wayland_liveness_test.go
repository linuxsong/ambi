//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package ui

import (
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

const waylandProgressLimit = 250 * time.Millisecond

// Dispatch native frame events and Agent/UI posts on the same event loop.
// The headless pump also presents dirty windows without a platform frame,
// which would bypass the withheld callback being tested.
type progressLoop struct {
	platform.Platform
	work chan func()
	stop chan struct{}
}

func (l *progressLoop) Post(fn func()) {
	select {
	case l.work <- fn:
	case <-l.stop:
	}
}

type presentHook func()

func (f presentHook) BeforePresent() { f() }

type progressDevice struct {
	*webgputest.Device
	mu                          sync.Mutex
	target                      webgpu.Surface
	block                       string
	entered                     chan time.Time
	release                     chan struct{}
	peerPresented               func()
	acquires, submits, presents int
}

func (d *progressDevice) CreateSurface(t platform.SurfaceTarget) (webgpu.Surface, error) {
	s, err := d.Device.CreateSurface(t)
	d.mu.Lock()
	if d.target == 0 {
		d.target = s
	}
	d.mu.Unlock()
	return s, err
}

func (d *progressDevice) waitAt(call string) {
	d.mu.Lock()
	shouldBlock := d.block == call
	if shouldBlock {
		d.block = ""
	}
	d.mu.Unlock()
	if shouldBlock {
		d.entered <- time.Now()
		<-d.release
	}
}

func (d *progressDevice) CurrentTexture(s webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	d.mu.Lock()
	isTarget := s == d.target
	if isTarget {
		d.acquires++
	}
	d.mu.Unlock()
	if isTarget {
		d.waitAt("Acquire")
	}
	return d.Device.CurrentTexture(s)
}

func (d *progressDevice) Submit(command webgpu.CommandBuffer) {
	d.mu.Lock()
	d.submits++
	d.mu.Unlock()
	d.waitAt("submit")
	d.Device.Submit(command)
}

func (d *progressDevice) Present(s webgpu.Surface) webgpu.SurfaceStatus {
	d.mu.Lock()
	isTarget := s == d.target
	if isTarget {
		d.presents++
	}
	d.mu.Unlock()
	if isTarget {
		d.waitAt("Present")
	}
	status := d.Device.Present(s)
	if !isTarget && status == webgpu.SurfaceStatusOptimal {
		d.mu.Lock()
		cb := d.peerPresented
		if cb != nil {
			d.peerPresented = nil
		}
		d.mu.Unlock()
		if cb != nil {
			cb()
		}
	}
	return status
}

func TestMissingWaylandCallbackProgress(t *testing.T) { testWaylandProgress(t, "") }

// TestBlockedWaylandWSIProgress verifies that UI posts, real Agent Observe/Act/Observe,
// and peer logical commits finish well under 250ms while the render thread is blocked >=450ms
// inside Acquire, submit, or Present, and that peer resumes Present after unblock.
func TestBlockedWaylandWSIProgress(t *testing.T) {
	if os.Getenv("AMBI_TEST_BLOCKED_WSI") != "1" {
		t.Skip("set AMBI_TEST_BLOCKED_WSI=1 to test progress while inside Acquire/submit/Present")
	}
	for _, call := range []string{"Acquire", "submit", "Present"} {
		t.Run(call, func(t *testing.T) { testWaylandProgress(t, call) })
	}
}

func testWaylandProgress(t *testing.T, block string) {
	t.Helper()
	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}
	loop := &progressLoop{work: make(chan func(), 32), stop: make(chan struct{})}
	app := newApp(loop, fonts)
	count := 0
	w := app.openHeadless(WindowOptions{}, newView(func(*Cx) Element {
		return Button("count", fmt.Sprint(count)).OnClick(func(*Cx) { count++ })
	}))
	w.produceFrame(true)
	peer := app.openHeadless(WindowOptions{}, newView(func(cx *Cx) Element {
		cx.RequestAnimationFrame()
		return Text(cx.Now().String())
	}))

	d := &progressDevice{Device: webgputest.New(), block: block,
		entered: make(chan time.Time, 1), release: make(chan struct{})}
	d.Strict = true

	var (
		inlineCtx *gpu.Context
		exec      *threadedRenderExecutor
	)
	if block == "" {
		inlineCtx, err = gpu.NewContextWithQuota(d, gpu.NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
	} else {
		exec = newThreadedRenderExecutor(app, newWebGPUTestBackend(d))
		app.executor = exec
	}

	target := &presentationProbe{}
	registered := false
	var deadline atomic.Pointer[time.Timer]
	var pendingAt, deniedAt time.Time

	if block == "" {
		backend := contextGPUBackend{ctx: inlineCtx}
		surface := func(hook presentHook) gpuSurface {
			spec := platform.SurfaceTarget{Kind: platform.SurfaceWayland}
			if hook != nil {
				spec.Presentation = hook
			}
			s, err := backend.newSurface(spec)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Configure(int(w.width), int(w.height)); err != nil {
				t.Fatal(err)
			}
			return s
		}
		w.plat, w.surface = target, surface(func() {
			if registered {
				return
			}
			// The production renderer calls this at the presentation commit.
			// The compositor never supplies done. The native framing state
			// machine's exact before/at boundary is tested in package wayland.
			registered = true
			now := time.Now()
			deadline.Store(time.AfterFunc(waylandProgressLimit, func() {
				loop.Post(func() {
					target.covered, deniedAt = true, time.Now()
					(*platformHandler)(w).Frame(platform.FrameInfo{ResetPrediction: true})
				})
			}))
			d.entered <- now
		})
		target.onRequest = func() {
			if registered && !target.covered {
				pendingAt = time.Now()
				return
			}
			loop.Post(func() { (*platformHandler)(w).Frame(platform.FrameInfo{}) })
		}
		peer.plat, peer.surface = &presentationProbe{onRequest: func() {}}, surface(nil)
		peer.produceFrame(true) // its RAF requests the next platform frame
	} else {
		// Set peer.plat before produceFrame (while offThreadSurface is still false)
		// so peer schedules its next RAF frame without submitting to exec before
		// w enters the blocked WSI call.
		w.plat = target
		peer.plat = &presentationProbe{onRequest: func() {}}
		peer.produceFrame(true)
		target.onRequest = func() {
			loop.Post(func() { (*platformHandler)(w).Frame(platform.FrameInfo{}) })
		}
		exec.registerWindow(w, platform.SurfaceTarget{Kind: platform.SurfaceWayland, WaylandSurface: 1})
		exec.registerWindow(peer, platform.SurfaceTarget{Kind: platform.SurfaceWayland, WaylandSurface: 2})
	}
	type result struct {
		work string
		end  time.Time
		err  error
	}
	results := make(chan result, 4)
	peerPresentDone := make(chan time.Time, 1)
	if block == "" {
		d.mu.Lock()
		d.peerPresented = func() { results <- result{"peer Present", time.Now(), nil} }
		d.mu.Unlock()
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case fn := <-loop.work:
				fn()
			case <-loop.stop:
				return
			}
		}
	}()
	// Release an injected device wait before shutting down executor and joining the event loop.
	release := sync.OnceFunc(func() { close(d.release) })
	defer func() {
		release()
		close(loop.stop)
		<-stopped
		if tmr := deadline.Load(); tmr != nil {
			tmr.Stop()
		}
		if exec != nil {
			exec.shutdown(nil)
		} else if inlineCtx != nil {
			inlineCtx.Close()
		}
		if len(d.Violations) != 0 {
			t.Errorf("GPU recorder violations: %v", d.Violations)
		}
	}()

	requests, tx := io.Pipe()
	rx, responses := io.Pipe()
	app.serveAgent(requests, responses)
	client := agent.NewClient(rx, tx)
	defer func() {
		rx.Close()
		// Wake the server writer so it sees the closed response pipe.
		fmt.Fprintln(tx, "{")
		tx.Close()
	}()
	if _, err := client.Hello(agent.HelloParams{Capabilities: []string{"mutate"}}); err != nil {
		t.Fatal(err)
	}
	app.Post(w.markDirty)
	var entered time.Time
	select {
	case entered = <-d.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("target never registered its frame callback or entered the requested device call")
	}
	var blockTimer *time.Timer
	if block != "" {
		d.mu.Lock()
		d.peerPresented = func() { peerPresentDone <- time.Now() }
		d.mu.Unlock()
		blockTimer = time.AfterFunc(450*time.Millisecond, release)
		defer blockTimer.Stop()
	} else {
		// Queue real work 50 ms into the *same* outstanding callback's
		// 250 ms lifetime. This leaves 200 ms to the logical wake and
		// allows ordinary wall-clock scheduling jitter in its RPC reply.
		time.Sleep(time.Until(entered.Add(50 * time.Millisecond)))
	}

	start := time.Now()
	app.Post(func() { results <- result{"App.Post", time.Now(), nil} })
	go func() {
		err := changeObservedCount(client, w.id)
		results <- result{"Agent Observe/Act/Observe", time.Now(), err}
	}()
	if block == "" {
		app.Post(func() { (*platformHandler)(peer).Frame(platform.FrameInfo{}) })
	} else {
		app.Post(func() {
			beforePeerGen := peer.presented.gen
			(*platformHandler)(peer).Frame(platform.FrameInfo{})
			if peer.presented.gen <= beforePeerGen {
				results <- result{"peer logical commit", time.Now(), fmt.Errorf("peer logical generation did not advance: %d", beforePeerGen)}
				return
			}
			results <- result{"peer logical commit", time.Now(), nil}
		})
	}
	timeout := time.After(3 * time.Second)
	for range 3 {
		select {
		case r := <-results:
			if r.err != nil {
				t.Error(r.err)
			}
			t.Logf("%s: %s from work submission, %s from injection", r.work, r.end.Sub(start), r.end.Sub(entered))
			if r.end.Sub(start) > waylandProgressLimit {
				t.Errorf("%s exceeded %s", r.work, waylandProgressLimit)
			}
		case <-timeout:
			t.Fatal("the UI, Agent or peer failed to finish after the injection")
		}
	}
	if block != "" {
		// Verify later Observe sees logical commits pushed while target GPU call remained blocked.
		obsDone := make(chan error, 1)
		go func() {
			obs, err := client.Observe(agent.ObserveParams{Window: w.id, Root: "count"})
			if err == nil && (obs.Tree == nil || obs.Tree.Label != "1") {
				err = fmt.Errorf("post-commit observation got %+v, want label 1", obs.Tree)
			}
			obsDone <- err
		}()
		select {
		case err := <-obsDone:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(time.Second):
			t.Fatal("follow-up Agent Observe timed out")
		}

		// After the >=450ms block releases, peer must resume and complete Present.
		select {
		case pAt := <-peerPresentDone:
			elapsed := pAt.Sub(entered)
			t.Logf("peer Present resumed after unblock: %s from injection", elapsed)
			if elapsed < 400*time.Millisecond {
				t.Errorf("peer Present completed too early (%s < 400ms); WSI call did not hold the block", elapsed)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("peer Present did not resume after unblocking WSI call")
		}
	} else {
		checked := make(chan struct{})
		app.Post(func() {
			defer close(checked)
			if pendingAt.Before(entered) || pendingAt.After(entered.Add(waylandProgressLimit)) || deniedAt.Before(entered.Add(waylandProgressLimit)) {
				t.Errorf("pending request at %v, denied at %v after registration", pendingAt.Sub(entered), deniedAt.Sub(entered))
			}
			if d.acquires != 1 || d.presents != 1 || !w.visualStale || !w.handle.Visible() {
				t.Errorf("after first present: acquires %d, presents %d, stale=%t, visible=%t", d.acquires, d.presents, w.visualStale, w.handle.Visible())
			}
		})
		<-checked
	}
}

func changeObservedCount(client *agent.Client, window string) error {
	query := agent.ObserveParams{Window: window, Root: "count"}
	before, err := client.Observe(query)
	if err != nil {
		return err
	}
	if before.Tree == nil || before.Tree.Label != "0" {
		return fmt.Errorf("initial observation: %+v", before.Tree)
	}
	if _, err := client.Act(agent.ActParams{Window: window, Target: "count", Op: agent.OpActivate, Rev: before.Rev}); err != nil {
		return err
	}
	after, err := client.Observe(query)
	if err == nil && (after.Tree == nil || after.Tree.Label != "1" || after.Rev <= before.Rev) {
		return fmt.Errorf("final observation at rev %d: %+v", after.Rev, after.Tree)
	}
	return err
}

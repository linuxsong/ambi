//go:build ambi_metrics

package ui

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/testexcl"
	"github.com/linuxsong/ambi/internal/uibridge"
)

func TestOnNextFrameIdleProbe(t *testing.T) {
	testexcl.Exclusive(t)

	for _, threaded := range []bool{false, true} {
		mode := map[bool]string{false: "inline", true: "threaded"}[threaded]
		t.Run(mode, func(t *testing.T) {
			resetIdleProbeForTest(t)
			idleProbeSetActive(true)
			firstCh := make(chan struct{}, 1)
			idleProbeOnFirstPresent(func() {
				select {
				case firstCh <- struct{}{}:
				default:
				}
			})

			var val Value[float32]
			val.Set(24)
			var hdl atomic.Pointer[Handle]
			view := newView(func(cx *Cx) Element {
				hdl.Store(cx.Handle())
				return Div().Width(320).Height(240).Child(
					Canvas(func(p *Painter) {
						p.FillRect(0, 0, val.Get(p), 16, RGB(0x2563eb))
					}).Width(200).Height(24),
				)
			})

			plat := newIdleProbeTestPlatform()
			backend := newWebGPUTestBackend(webgputest.New())
			appCh := make(chan *App, 1)
			doneCh := make(chan error, 1)
			go func() {
				doneCh <- runWithPlatform(AppOptions{}, plat, testFonts(t), backend, threaded, nil, nil, nil, func(a *App) {
					a.OpenWindow(WindowOptions{Title: "on next frame probe", Width: 320, Height: 240}, view)
					appCh <- a
				})
			}()

			var app *App
			select {
			case app = <-appCh:
			case err := <-doneCh:
				t.Fatalf("platform loop exited early: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("timed out starting app")
			}
			t.Cleanup(func() {
				plat.Post(app.Quit)
				select {
				case <-doneCh:
				case <-time.After(5 * time.Second):
					plat.Quit()
					<-doneCh
				}
			})

			select {
			case <-firstCh:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for first present")
			}

			waitSettled := func() {
				t.Helper()
				deadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(deadline) {
					ctx, cancel := context.WithTimeout(context.Background(), time.Second)
					st, err := uibridge.IdleProbeQueryAppState(ctx, app)
					cancel()
					if err != nil {
						t.Fatal(err)
					}
					if st.Settled {
						base := idleProbeSnapshot()
						time.Sleep(40 * time.Millisecond)
						if idleProbeSnapshot().CountersEqual(base) {
							return
						}
						continue
					}
					time.Sleep(10 * time.Millisecond)
				}
				t.Fatal("app did not settle")
			}
			waitSettled()

			h := hdl.Load()
			if h == nil {
				t.Fatal("handle not captured")
			}

			// 1. Single non-invalidating OnNextFrame runs once with zero ProduceFrames/WSIPresents,
			// then returns to zero-activity idle.
			beforeSingle := idleProbeSnapshot()
			singleDone := make(chan struct{}, 1)
			h.OnNextFrame(func(time.Time) {
				close(singleDone)
			})
			select {
			case <-singleDone:
			case <-time.After(5 * time.Second):
				t.Fatal("single OnNextFrame did not run")
			}
			waitSettled()
			afterSingle := idleProbeSnapshot()
			singleDelta := uibridge.DiffIdleProbeSnapshots(beforeSingle, afterSingle)
			if singleDelta.PlatformFrameCallbacks != 1 || singleDelta.FrameRequests != 1 {
				t.Fatalf("single no-op callback frame delta = %+v, want PlatformFrameCallbacks=1 FrameRequests=1", singleDelta)
			}
			if singleDelta.ProduceFrames != 0 || singleDelta.WSIPresents != 0 || singleDelta.TimerWakeups != 0 {
				t.Fatalf("single no-op callback produced visual work: %+v", singleDelta)
			}
			if d := idleProbeTestWindowDelta(200 * time.Millisecond); d.PlatformFrameCallbacks != 0 ||
				d.FrameRequests != 0 || d.TimerWakeups != 0 || d.PostWakeups != 0 ||
				d.ProduceFrames != 0 || d.WSIPresents != 0 || !d.NoActivity() {
				t.Fatalf("after single OnNextFrame, idle probe not silent: %+v", d)
			}

			// 2. Five-tick chain: tick 3 updates Canvas Value (1 ProduceFrame, 1 WSIPresent),
			// tick 5 stops renewing, followed by 250ms zero-activity idle.
			beforeChain := idleProbeSnapshot()
			var count atomic.Int32
			chainDone := make(chan struct{})
			var tick func(time.Time)
			tick = func(time.Time) {
				n := count.Add(1)
				if n == 3 {
					val.Set(88)
				}
				if n < 5 {
					h.OnNextFrame(tick)
				} else {
					close(chainDone)
				}
			}
			h.OnNextFrame(tick)
			select {
			case <-chainDone:
			case <-time.After(5 * time.Second):
				t.Fatal("5-tick OnNextFrame chain did not finish")
			}
			waitSettled()
			afterChain := idleProbeSnapshot()
			chainDelta := uibridge.DiffIdleProbeSnapshots(beforeChain, afterChain)
			if got := count.Load(); got != 5 {
				t.Fatalf("chain callback count = %d, want 5", got)
			}
			if chainDelta.PlatformFrameCallbacks != 5 || chainDelta.ProduceFrames != 1 || chainDelta.WSIPresents != 1 {
				t.Fatalf("5-tick chain delta = %+v, want PlatformFrameCallbacks=5 ProduceFrames=1 WSIPresents=1", chainDelta)
			}
			if d := idleProbeTestWindowDelta(250 * time.Millisecond); d.PlatformFrameCallbacks != 0 ||
				d.FrameRequests != 0 || d.TimerWakeups != 0 || d.PostWakeups != 0 ||
				d.ProduceFrames != 0 || d.WSIPresents != 0 || !d.NoActivity() {
				t.Fatalf("after stopping renewal, idle probe not silent: %+v", d)
			}
		})
	}
}

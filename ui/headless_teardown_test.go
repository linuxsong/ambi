package ui

import (
	"context"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestHeadlessTeardownClearsAfterTimers(t *testing.T) {
	t.Run("toast_and_unclosed_timers_cancelled_on_close", func(t *testing.T) {
		var longFiredA, longFiredB, postCloseFired atomic.Bool
		h := NewHeadless(newView(func(*Cx) Element {
			return Button("toast", "Show Toast").OnClick(func(cx *Cx) {
				cx.Toast(Toast{Text: "saved", Duration: 5 * time.Second})
			})
		}), HeadlessOptions{Width: 320, Height: 240})

		if err := h.Click("toast"); err != nil {
			t.Fatalf("Click toast: %v", err)
		}
		h.do(func() {
			h.app.after(time.Hour, func() { longFiredA.Store(true) })
			h.app.after(2*time.Hour, func() { longFiredB.Store(true) })
		})
		if got := h.app.pendingAfterTimerCount(); got < 3 {
			t.Fatalf("pending timers before Close = %d, want >= 3", got)
		}

		h.Close()
		if got := h.app.pendingAfterTimerCount(); got != 0 {
			t.Fatalf("pending timers after Close = %d, want 0", got)
		}

		// Timers armed after Close must be ignored cleanly.
		h.app.after(5*time.Millisecond, func() { postCloseFired.Store(true) })
		if got := h.app.pendingAfterTimerCount(); got != 0 {
			t.Fatalf("pending timers after post-Close after() = %d, want 0", got)
		}

		time.Sleep(30 * time.Millisecond)
		if longFiredA.Load() || longFiredB.Load() || postCloseFired.Load() {
			t.Fatalf("cancelled timer fired after Close: a=%v b=%v postClose=%v",
				longFiredA.Load(), longFiredB.Load(), postCloseFired.Load())
		}
	})

	t.Run("fired_timer_stays_tracked_until_ui_thread_consumes", func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 200, Height: 160})
		defer h.Close()

		var fired atomic.Bool
		inPump := make(chan struct{})
		releasePump := make(chan struct{})
		h.app.post(func() {
			close(inPump)
			<-releasePump
		})
		<-inPump

		// While pump is blocked, arm a 1ms timer and wait until AfterFunc posts
		// its wrapper to App.queue before the UI thread pops it.
		h.app.after(time.Millisecond, func() { fired.Store(true) })
		deadline := time.Now().Add(2 * time.Second)
		for {
			h.app.mu.Lock()
			qlen := len(h.app.queue)
			h.app.mu.Unlock()
			if qlen > 0 {
				break
			}
			if time.Now().After(deadline) {
				close(releasePump)
				t.Fatal("AfterFunc did not post callback in time")
			}
			time.Sleep(time.Millisecond)
		}
		if got := h.app.pendingAfterTimerCount(); got != 1 {
			close(releasePump)
			t.Fatalf("pending timers while queued for UI thread = %d, want 1", got)
		}
		// stopAfterTimers must still find and cancel the queued entry before UI runs it.
		h.app.stopAfterTimers()
		if got := h.app.pendingAfterTimerCount(); got != 0 {
			close(releasePump)
			t.Fatalf("pending timers after stopAfterTimers = %d, want 0", got)
		}
		close(releasePump)
		h.Settle()
		if fired.Load() {
			t.Fatal("timer callback ran after stopAfterTimers cancelled queued wrapper")
		}
	})

	t.Run("explicit_cancel_and_zero_delay_race", func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 200, Height: 160})
		defer h.Close()

		var fired atomic.Bool
		var cancel func()
		h.do(func() {
			cancel = h.app.after(time.Second, func() { fired.Store(true) })
		})
		if got := h.app.pendingAfterTimerCount(); got != 1 {
			t.Fatalf("pending timers before cancel = %d, want 1", got)
		}
		cancel()
		cancel() // idempotent
		if got := h.app.pendingAfterTimerCount(); got != 0 {
			t.Fatalf("pending timers after cancel = %d, want 0", got)
		}
		if fired.Load() {
			t.Fatal("explicitly cancelled timer fired")
		}

		// Hammer zero-delay after() + concurrent cancel() under -race.
		for range 50 {
			c := h.app.after(0, func() {})
			c()
		}
		h.Settle()
		if got := h.app.pendingAfterTimerCount(); got != 0 {
			t.Fatalf("pending timers after zero-delay storm = %d, want 0", got)
		}
	})

	t.Run("manual_clock_timers_cleared_on_close", func(t *testing.T) {
		var fired atomic.Bool
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 200, Height: 160, ManualClock: true})
		var cancel func()
		h.do(func() {
			cancel = h.app.after(time.Second, func() { fired.Store(true) })
			h.app.after(time.Second, func() { fired.Store(true) })
			noop := h.app.after(time.Second, nil)
			noop()
		})
		h.do(func() {
			cancel()
		})
		if got := h.app.pendingAfterTimerCount(); got != 1 {
			t.Fatalf("pending manual timers after cancel = %d, want 1", got)
		}
		h.Close()
		if got := h.app.pendingAfterTimerCount(); got != 0 {
			t.Fatalf("pending manual timers after Close = %d, want 0", got)
		}
		cancelPostClose := h.app.after(time.Second, func() { fired.Store(true) })
		cancelPostClose()
		if got := h.app.pendingAfterTimerCount(); got != 0 {
			t.Fatalf("pending manual timers after post-Close after() = %d, want 0", got)
		}
		if fired.Load() {
			t.Fatal("manual-clock timer fired unexpectedly")
		}
	})
}

func TestHeadlessTeardownCancelsNormalWindowTasks(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	h := NewHeadless(newView(func(*Cx) Element {
		return Button("start", "Start Task").OnClick(func(cx *Cx) {
			cx.Task("bg", func(ctx context.Context) func(*Cx) {
				close(started)
				<-ctx.Done()
				close(cancelled)
				return nil
			})
		})
	}), HeadlessOptions{Width: 240, Height: 160})

	if err := h.Click("start"); err != nil {
		t.Fatalf("Click start: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("background task did not start")
	}
	if got := h.w.busyTasks(); got != 1 {
		t.Fatalf("busyTasks while running = %d, want 1", got)
	}

	closeDone := make(chan struct{})
	go func() {
		h.Close()
		close(closeDone)
	}()
	select {
	case <-closeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Headless.Close blocked waiting on background task")
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("normal window background task context was not cancelled on Headless.Close")
	}
	if got := h.w.busyTasks(); got != 0 {
		t.Fatalf("busyTasks after Close = %d, want 0", got)
	}
}

func TestHeadlessTeardownStopsWindowTimersAndAppShutdown(t *testing.T) {
	t.Run("window_timers_cleaned_on_headless_close", func(t *testing.T) {
		var sbFired, tcFired, occFired, surfFired atomic.Bool
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 240, Height: 160})
		h.do(func() {
			w := h.w
			w.scrollbarTimer = w.app.after(time.Hour, func() { sbFired.Store(true) })
			w.interact.textClick = pendingTextClick{
				id:   "txt",
				stop: w.app.after(time.Hour, func() { tcFired.Store(true) }),
			}
			w.cancelOcclusionRetry = w.app.after(time.Hour, func() { occFired.Store(true) })
			w.cancelSurfaceRetry = w.app.after(time.Hour, func() { surfFired.Store(true) })
			w.scrollCommands = append(w.scrollCommands, scrollCommand{id: "x"})
		})
		if got := h.app.pendingAfterTimerCount(); got != 4 {
			t.Fatalf("pending timers before Close = %d, want 4", got)
		}

		h.Close()
		if got := h.app.pendingAfterTimerCount(); got != 0 {
			t.Fatalf("pending timers after Close = %d, want 0", got)
		}
		if h.w.scrollbarTimer != nil || h.w.interact.textClick.id != "" || h.w.interact.textClick.stop != nil ||
			h.w.cancelOcclusionRetry != nil || h.w.cancelSurfaceRetry != nil || len(h.w.scrollCommands) != 0 {
			t.Fatalf("window timers/commands not cleared on Close: sb=%v tc=%q/%v occ=%v surf=%v cmds=%d",
				h.w.scrollbarTimer != nil, h.w.interact.textClick.id, h.w.interact.textClick.stop != nil,
				h.w.cancelOcclusionRetry != nil, h.w.cancelSurfaceRetry != nil, len(h.w.scrollCommands))
		}
		if sbFired.Load() || tcFired.Load() || occFired.Load() || surfFired.Load() {
			t.Fatalf("stopped window timers fired after Close: sb=%v tc=%v occ=%v surf=%v",
				sbFired.Load(), tcFired.Load(), occFired.Load(), surfFired.Load())
		}
	})

	t.Run("app_shutdown_clears_after_timers", func(t *testing.T) {
		app := newApp(nil, nil)
		var fired atomic.Bool
		app.after(time.Hour, func() { fired.Store(true) })
		app.after(2*time.Hour, func() { fired.Store(true) })
		if got := app.pendingAfterTimerCount(); got != 2 {
			t.Fatalf("pending timers before shutdown = %d, want 2", got)
		}

		app.shutdown()
		if got := app.pendingAfterTimerCount(); got != 0 {
			t.Fatalf("pending timers after shutdown = %d, want 0", got)
		}
		app.after(5*time.Millisecond, func() { fired.Store(true) })
		if got := app.pendingAfterTimerCount(); got != 0 {
			t.Fatalf("pending timers after post-shutdown after() = %d, want 0", got)
		}
		time.Sleep(30 * time.Millisecond)
		if fired.Load() {
			t.Fatal("timer fired after App.shutdown")
		}
	})

	t.Run("app_quit_does_not_drop_concurrent_headless_run", func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 200, Height: 160})
		defer h.Close()

		inQuit := make(chan struct{})
		releaseQuit := make(chan struct{})
		h.app.post(func() {
			close(inQuit)
			<-releaseQuit
			h.app.Quit()
		})
		<-inQuit

		var secondRan atomic.Bool
		runDone := make(chan struct{})
		go func() {
			h.Run(func(*App) { secondRan.Store(true) })
			close(runDone)
		}()

		deadline := time.Now().Add(2 * time.Second)
		for {
			h.app.mu.Lock()
			qlen := len(h.app.queue)
			h.app.mu.Unlock()
			if qlen > 0 {
				break
			}
			if time.Now().After(deadline) {
				close(releaseQuit)
				t.Fatal("concurrent h.Run did not enqueue onto App.queue in time")
			}
			time.Sleep(time.Millisecond)
		}
		close(releaseQuit)

		select {
		case <-runDone:
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent h.Run deadlocked after App.Quit cleared timers")
		}
		if !secondRan.Load() {
			t.Fatal("concurrent h.Run callback did not execute")
		}
	})

	t.Run("post_close_rejects_late_posts_and_retaining_cancel_clears_fn", func(t *testing.T) {
		type retainedPayload struct{ _ [64]byte }
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 200, Height: 160})

		cleaned := make(chan struct{})
		arm := func() func() {
			p := &retainedPayload{}
			runtime.SetFinalizer(p, func(*retainedPayload) { close(cleaned) })
			return h.app.after(time.Hour, func() { _ = p })
		}
		var cancel func()
		h.do(func() {
			cancel = arm()
		})

		h.Close()

		var lateRan atomic.Bool
		h.app.Post(func() { lateRan.Store(true) })
		h.app.after(time.Millisecond, func() { lateRan.Store(true) })

		h.app.mu.Lock()
		pumpClosed := h.app.pumpClosed
		qlen := len(h.app.queue)
		dqlen := len(h.app.drainQueue)
		h.app.mu.Unlock()
		if !pumpClosed || qlen != 0 || dqlen != 0 {
			t.Fatalf("after Close expected pumpClosed=true and empty queues, got closed=%v q=%d dq=%d",
				pumpClosed, qlen, dqlen)
		}

		// Retaining cancel after Close must not keep entry.fn's captured payload alive.
		runtime.GC()
		runtime.GC()
		select {
		case <-cleaned:
		case <-time.After(2 * time.Second):
			t.Fatal("payload captured by after callback was not collected while cancel was retained")
		}
		cancel()
		runtime.KeepAlive(cancel)
		if lateRan.Load() {
			t.Fatal("late post or timer ran after Close")
		}
	})

	t.Run("ref_cleared_on_headless_close", func(t *testing.T) {
		var btn Ref
		h := NewHeadless(newView(func(*Cx) Element {
			return Button("ok", "OK").Ref(&btn)
		}), HeadlessOptions{Width: 200, Height: 160})
		if got := btn.ID(); got != "ok" {
			h.Close()
			t.Fatalf("btn.ID() before Close = %q, want %q", got, "ok")
		}
		h.Close()
		if got := btn.ID(); got != "" {
			t.Fatalf("btn.ID() after Close = %q, want empty", got)
		}
	})

	t.Run("animated_on_settled_manual_clock_quit_clears_closure", func(t *testing.T) {
		type retainedPayload struct{ _ [4096]byte }
		var anim Animated[float32]
		var called atomic.Int32
		cleaned := make(chan struct{})
		arm := func(cx *Cx) {
			p := &retainedPayload{}
			runtime.SetFinalizer(p, func(*retainedPayload) { close(cleaned) })
			anim.AnimateTo(cx, 100, Timing{Duration: time.Second}).OnSettled(func(*Cx) {
				_ = p
				called.Add(1)
			})
		}
		v := newView(func(cx *Cx) Element {
			return Button("arm", "Arm").OnClick(func(cx *Cx) { arm(cx) })
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160, ManualClock: true})
		defer h.Close()

		if err := h.Click("arm"); err != nil {
			t.Fatalf("Click arm: %v", err)
		}
		h.do(func() {
			if len(h.app.motionSettlers) != 1 {
				t.Fatalf("motionSettlers before quit = %d, want 1", len(h.app.motionSettlers))
			}
		})
		if !h.RequestQuit() {
			t.Fatal("RequestQuit returned false")
		}
		h.Advance(2 * time.Second)
		if got := called.Load(); got != 0 {
			t.Fatalf("OnSettled called %d times after RequestQuit, want 0", got)
		}
		h.do(func() {
			if len(h.app.motionSettlers) != 0 {
				t.Fatalf("motionSettlers after RequestQuit = %d, want 0", len(h.app.motionSettlers))
			}
		})
		runtime.GC()
		runtime.GC()
		select {
		case <-cleaned:
		case <-time.After(2 * time.Second):
			t.Fatal("OnSettled payload was not collected after RequestQuit")
		}
		runtime.KeepAlive(&anim)
	})

	t.Run("animated_on_settled_zero_delay_quit_clears_closure", func(t *testing.T) {
		type retainedPayload struct{ _ [4096]byte }
		var anim Animated[float32]
		var called atomic.Int32
		cleaned := make(chan struct{})
		arm := func(cx *Cx) {
			p := &retainedPayload{}
			runtime.SetFinalizer(p, func(*retainedPayload) { close(cleaned) })
			anim.AnimateTo(cx, 100, Timing{Duration: time.Second}).OnSettled(func(*Cx) {
				_ = p
				called.Add(1)
			})
		}
		v := newView(func(*Cx) Element { return Div() })
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160})
		defer h.Close()

		h.do(func() {
			cx := &Cx{w: h.w, view: v}
			arm(cx)
			if len(h.app.motionSettlers) != 1 || !anim.armed {
				t.Fatalf("expected delay=0 settler armed and tracked, got settlers=%d armed=%v",
					len(h.app.motionSettlers), anim.armed)
			}
			h.app.Quit()
			if anim.armed || anim.fn != nil || anim.cancel != nil || len(h.app.motionSettlers) != 0 {
				t.Fatalf("after Quit expected cleared Animated and motionSettlers, got armed=%v fnNil=%v cancelNil=%v settlers=%d",
					anim.armed, anim.fn == nil, anim.cancel == nil, len(h.app.motionSettlers))
			}
		})
		h.Settle()
		if got := called.Load(); got != 0 {
			t.Fatalf("delay=0 OnSettled called %d times after Quit, want 0", got)
		}
		runtime.GC()
		runtime.GC()
		select {
		case <-cleaned:
		case <-time.After(2 * time.Second):
			t.Fatal("delay=0 OnSettled payload was not collected after Quit while Animated remained alive")
		}
		runtime.KeepAlive(&anim)
	})

	for _, manual := range []bool{false, true} {
		name := "wall_clock"
		if manual {
			name = "manual_clock"
		}
		t.Run("animated_on_settled_after_quit_post_guarded_"+name, func(t *testing.T) {
			type retainedPayload struct{ _ [4096]byte }
			var anim Animated[float32]
			var called atomic.Int32
			cleaned := make(chan struct{})
			postDone := make(chan struct{})
			makeSettled := func() func(*Cx) {
				p := &retainedPayload{}
				runtime.SetFinalizer(p, func(*retainedPayload) { close(cleaned) })
				return func(*Cx) {
					_ = p
					called.Add(1)
				}
			}
			v := newView(func(*Cx) Element { return Div() })
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160, ManualClock: manual})
			defer h.Close()

			h.do(func() {
				cx := &Cx{w: h.w, view: v}
				anim.AnimateTo(cx, 100, Timing{Duration: time.Second})
				cb := makeSettled()
				h.app.Post(func() {
					anim.OnSettled(cb)
					close(postDone)
				})
				h.app.Quit()
			})
			select {
			case <-postDone:
			case <-time.After(2 * time.Second):
				t.Fatal("posted OnSettled task did not run")
			}
			h.Run(func(*App) {})
			if manual {
				h.Advance(2 * time.Second)
			}
			h.do(func() {
				if len(h.app.motionSettlers) != 0 {
					t.Fatalf("motionSettlers after post-Quit OnSettled = %d, want 0", len(h.app.motionSettlers))
				}
				if anim.fn != nil || anim.cancel != nil {
					t.Fatalf("OnSettled retained callback/cancel after Quit: fnNil=%v cancelNil=%v",
						anim.fn == nil, anim.cancel == nil)
				}
			})
			if got := h.app.pendingAfterTimerCount(); got != 0 {
				t.Fatalf("pendingAfterTimerCount = %d, want 0", got)
			}
			if got := called.Load(); got != 0 {
				t.Fatalf("OnSettled called %d times after Quit, want 0", got)
			}
			runtime.GC()
			runtime.GC()
			select {
			case <-cleaned:
			case <-time.After(2 * time.Second):
				t.Fatal("post-Quit OnSettled payload was not collected before Headless.Close")
			}
			runtime.KeepAlive(&anim)
		})
	}
}

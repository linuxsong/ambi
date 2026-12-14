package ui

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHeadlessLiveRuntimeSnapshot(t *testing.T) {
	h := headless(t, emptyView())
	var first, next []*Window
	var second *Window
	h.Run(func(a *App) {
		h.eachLiveRuntime(func(w *windowRuntime) {
			first = append(first, w.handle)
			if w == h.w {
				second = a.OpenWindow(WindowOptions{}, emptyView())
			}
		})
		h.eachLiveRuntime(func(w *windowRuntime) { next = append(next, w.handle) })
	})
	if !slices.Equal(first, []*Window{h.Window()}) || !slices.Equal(next, []*Window{h.Window(), second}) {
		t.Fatalf("visited %v then %v, want [%p] then [%p %p]", first, next, h.Window(), h.Window(), second)
	}
	noErrors(t, h)
}

func TestHeadlessIdleReuse(t *testing.T) {
	h := headless(t, emptyView())
	for _, n := range []int{headlessIdleReuseCap, headlessIdleReuseCap + 1} {
		t.Run(fmt.Sprintf("capacity_%d", n), func(t *testing.T) {
			// do appends its own waiter last. Fix the capacity independently
			// of the runtime's slice growth policy.
			results := make(chan bool, n-1)
			batch := make([]chan bool, n-1, n)
			for i := range batch {
				batch[i] = results
			}
			h.do(func() { h.idle = batch })
			if len(results) != n-1 {
				t.Fatalf("delivered %d of %d idle results", len(results), n-1)
			}
			h.do(func() {
				if n > headlessIdleReuseCap {
					if h.idle != nil {
						t.Errorf("retained oversized idle buffer of capacity %d", cap(h.idle))
					}
					return
				}
				if len(h.idle) != 0 || cap(h.idle) != n || &h.idle[:n][0] != &batch[0] {
					t.Errorf("idle buffer not reused: len=%d cap=%d", len(h.idle), cap(h.idle))
					return
				}
				for i, c := range h.idle[:n] {
					if c != nil {
						t.Errorf("idle buffer retained waiter %d", i)
					}
				}
			})
		})
	}
}

func TestHeadlessSingleWindowAllocs(t *testing.T) {
	h := headless(t, emptyView())
	var passAllocs float64
	h.do(func() {
		passAllocs = testing.AllocsPerRun(100, func() { h.eachLiveRuntime(func(*windowRuntime) {}) })
	})
	if passAllocs != 0 {
		t.Errorf("single-window pass allocates %v times, want zero", passAllocs)
	}
	// The result channel, sync.Once and posted closure belong to each call.
	if allocs := testing.AllocsPerRun(100, func() { h.do(nil) }); allocs > 3 {
		t.Errorf("steady do(nil) allocates %v times, want at most 3", allocs)
	}
}

func TestHeadlessBlurChangesWindows(t *testing.T) {
	for _, tc := range []struct {
		change string
		count  int
		active bool
	}{
		{"close self", 1, true},
		{"close target", 1, false},
		{"hide target", 2, false},
		{"open third", 3, true},
		{"open modal", 3, false},
	} {
		t.Run(tc.change, func(t *testing.T) {
			var target *Window
			h := NewHeadless(emptyView(), HeadlessOptions{OnActiveChange: func(cx *Cx) {
				if cx.WindowActive() {
					return
				}
				switch tc.change {
				case "close self":
					cx.Window().Close()
				case "close target":
					target.Close()
				case "hide target":
					target.Hide()
				case "open third":
					cx.App().OpenWindow(WindowOptions{}, emptyView())
				case "open modal":
					cx.App().OpenWindow(WindowOptions{Kind: WindowKindDialog, Modal: WindowModalityApplication}, emptyView())
				}
			}})
			defer h.Close()
			var focused int
			h.Run(func(a *App) {
				target = a.OpenWindow(WindowOptions{OnActiveChange: func(cx *Cx) {
					if cx.WindowActive() {
						focused++
					}
				}}, emptyView())
			})
			h.SetWindowActive(true)
			second := h.Windows()[1]
			second.SetWindowActive(true)
			ws := h.Windows()
			if len(ws) != tc.count || h.Active() || second.Active() != tc.active || (focused == 1) != tc.active {
				t.Fatalf("windows=%d first=%v second=%v focus events=%d", len(ws), h.Active(), second.Active(), focused)
			}
			if tc.change == "open modal" && !ws[2].Active() {
				t.Fatal("new modal lost focus")
			}
			noErrors(t, h)
		})
	}
}

func TestHeadlessCloseDuringRequestClose(t *testing.T) {
	for _, where := range []string{"OnCloseRequest", "OnClosed"} {
		t.Run(where, func(t *testing.T) {
			entered, stop, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var h *Headless
			closeInCallback := func() {
				close(entered)
				<-stop
				h.Close()
				<-release
			}
			opts := HeadlessOptions{Title: "Document"}
			if where == "OnCloseRequest" {
				opts.OnCloseRequest = func(*Cx) bool { closeInCallback(); return true }
			} else {
				opts.OnClosed = closeInCallback
			}
			h = NewHeadless(emptyView(), opts)
			defer h.Close()
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			startClose := sync.OnceFunc(func() { close(stop) })
			defer startClose()
			request := make(chan bool, 1)
			go func() { request <- h.RequestClose() }()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("close callback did not run")
			}
			// Queued calls can be canceled even while the first RequestClose
			// is still computing its return value.
			queued := make(chan bool, 3)
			go func() { queued <- h.Tree() == nil }()
			go func() { queued <- h.Title() == "" }()
			go func() { queued <- !h.RequestClose() }()
			waitForCond(t, "queued calls", 2*time.Second, func() bool {
				h.app.mu.Lock()
				defer h.app.mu.Unlock()
				return len(h.app.queue) >= 3
			})
			startClose()
			for range 3 {
				select {
				case ok := <-queued:
					if !ok {
						t.Fatal("queued call ran after stop")
					}
				case <-time.After(2 * time.Second):
					t.Fatal("queued call blocked on running callback")
				}
			}
			select {
			case <-request:
				t.Fatal("RequestClose returned before the callback finished")
			default:
			}
			unblock()
			select {
			case closed := <-request:
				if !closed {
					t.Fatal("RequestClose lost the result")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("RequestClose did not finish")
			}
		})
	}
}

func TestHeadlessCloseWaitsForPumpTeardown(t *testing.T) {
	t.Run("idle", func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 160, Height: 120})
		h.Close()
		select {
		case <-h.done:
		default:
			t.Fatal("Close returned before pump exited")
		}
		h.app.mu.Lock()
		stopped := h.app.agentStopped
		h.app.mu.Unlock()
		if !stopped {
			t.Fatal("Close returned before closeAgentSessions ran")
		}
		if h.app.fonts != nil {
			t.Fatal("Close returned before fonts were closed")
		}
		// Second Close must return immediately without blocking.
		h.Close()
	})

	t.Run("concurrent_while_callback_running", func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 160, Height: 120})
		entered := make(chan struct{})
		release := make(chan struct{})
		var cbDone atomic.Bool
		h.app.post(func() {
			close(entered)
			<-release
			cbDone.Store(true)
		})
		<-entered

		// External Close callers must block until the running callback and all
		// teardown defers complete, even though h.inPump is true.
		const callers = 3
		returned := make(chan struct{}, callers)
		var wg sync.WaitGroup
		for range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				h.Close()
				returned <- struct{}{}
			}()
		}

		select {
		case <-returned:
			t.Fatal("external Close returned while pump callback was still running")
		case <-time.After(30 * time.Millisecond):
		}

		close(release)
		waitDone := make(chan struct{})
		go func() {
			wg.Wait()
			close(waitDone)
		}()
		select {
		case <-waitDone:
		case <-time.After(2 * time.Second):
			t.Fatal("external Close callers did not finish after callback released")
		}
		if !cbDone.Load() {
			t.Fatal("Close returned before callback completed")
		}
		select {
		case <-h.done:
		default:
			t.Fatal("Close returned before pump closed h.done")
		}
	})
}

func TestHeadlessCloseFromAnotherPumpWaitsForTeardown(t *testing.T) {
	a := NewHeadless(emptyView(), HeadlessOptions{})
	b := NewHeadless(emptyView(), HeadlessOptions{})
	defer a.Close()
	defer b.Close()

	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	b.app.post(func() {
		close(entered)
		<-release
	})
	<-entered

	returned := make(chan bool, 1)
	a.app.post(func() {
		b.Close()
		select {
		case <-b.done:
			returned <- true
		default:
			returned <- false
		}
	})
	select {
	case <-b.stop:
	case <-time.After(2 * time.Second):
		t.Fatal("A did not request B's shutdown")
	}
	select {
	case <-returned:
		t.Fatal("B.Close returned while B's callback was blocked")
	case <-time.After(30 * time.Millisecond):
	}
	unblock()
	select {
	case stopped := <-returned:
		if !stopped {
			t.Fatal("B.Close returned before B's teardown finished")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("B.Close did not return to A")
	}
}

func TestHeadlessCloseInsidePumpDoesNotDeadlock(t *testing.T) {
	t.Run("run_callback", func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 160, Height: 120})
		done := make(chan struct{})
		go func() {
			defer close(done)
			h.Run(func(*App) {
				h.Close()
			})
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("Headless.Close inside Run deadlocked")
		}
		// External Close still waits for full teardown.
		h.Close()
		select {
		case <-h.done:
		default:
			t.Fatal("pump did not finish teardown")
		}
	})

	t.Run("click_callback", func(t *testing.T) {
		var h *Headless
		h = NewHeadless(newView(func(*Cx) Element {
			return Button("quit", "Quit").OnClick(func(*Cx) {
				h.Close()
			})
		}), HeadlessOptions{Width: 160, Height: 120})
		done := make(chan error, 1)
		go func() {
			done <- h.Click("quit")
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("Click: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Headless.Close inside OnClick deadlocked")
		}
		h.Close()
		select {
		case <-h.done:
		default:
			t.Fatal("pump did not finish teardown after OnClick Close")
		}
	})

	// Exercise the PC fallback and its stack-growth path without an ID.
	for _, depth := range []int{headlessCallerStackCap, headlessCallerStackCap + 1, headlessCallerStackCap + 16} {
		t.Run(fmt.Sprintf("deep_stack_%d", depth), func(t *testing.T) {
			h := NewHeadless(emptyView(), HeadlessOptions{Width: 160, Height: 120})
			h.pumpID.Store(0)
			var recurse func(n int) int
			recurse = func(n int) int {
				if n == 0 {
					h.Close()
					return 1
				}
				return recurse(n-1) + 1
			}
			var got int
			done := make(chan struct{})
			go func() {
				defer close(done)
				h.Run(func(*App) {
					got = recurse(depth)
				})
				h.Close()
			}()
			select {
			case <-done:
				if got != depth+1 {
					t.Fatalf("recurse(%d) = %d, want %d", depth, got, depth+1)
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("Headless.Close at stack depth %d deadlocked", depth)
			}
		})
	}

	t.Run("zero_pump_entry_and_nil_done", func(t *testing.T) {
		h := &Headless{headlessApp: &headlessApp{stop: make(chan struct{})}}
		if h.callerInPump() {
			t.Fatal("callerInPump should be false when pumpEntry is zero")
		}
		h.Close()
	})
}

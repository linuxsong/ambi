package win32

import (
	"slices"
	"testing"
)

func TestWin32DPIChangeState(t *testing.T) {
	t.Run("single_without_nested_size", func(t *testing.T) {
		var s win32DPIChangeState
		if s.active() {
			t.Fatal("zero state must be inactive")
		}
		s.begin()
		if !s.active() {
			t.Fatal("state must be active after begin")
		}
		pending, outermost := s.end()
		if !outermost || pending.sawSize || pending.sawClientSize || pending.restored {
			t.Fatalf("unexpected end result: pending=%+v outermost=%v", pending, outermost)
		}
		if s.active() {
			t.Fatal("state must be inactive after outermost end")
		}
	})

	t.Run("single_with_client_size", func(t *testing.T) {
		var s win32DPIChangeState
		s.begin()
		s.recordSize(true, false)
		pending, outermost := s.end()
		if !outermost || !pending.sawSize || !pending.sawClientSize || pending.restored {
			t.Fatalf("unexpected pending flags: pending=%+v outermost=%v", pending, outermost)
		}
		if s != (win32DPIChangeState{}) {
			t.Fatalf("state not cleared after outermost end: %+v", s)
		}
	})

	t.Run("minimized_size_does_not_set_client_size", func(t *testing.T) {
		var s win32DPIChangeState
		s.begin()
		s.recordSize(false, false)
		pending, outermost := s.end()
		if !outermost || !pending.sawSize || pending.sawClientSize || pending.restored {
			t.Fatalf("unexpected pending flags: pending=%+v outermost=%v", pending, outermost)
		}
	})

	t.Run("nested_dpichanged_merges_to_outermost", func(t *testing.T) {
		var s win32DPIChangeState
		s.begin()
		s.begin()
		s.recordSize(false, true)
		if pending, outermost := s.end(); outermost || pending != (win32DPIChangeState{}) {
			t.Fatalf("inner end drained prematurely: pending=%+v outermost=%v", pending, outermost)
		}
		if !s.active() {
			t.Fatal("state must remain active after inner end")
		}
		s.recordSize(true, false)
		pending, outermost := s.end()
		if !outermost || !pending.sawSize || !pending.sawClientSize || !pending.restored {
			t.Fatalf("outer end lost merged flags: pending=%+v outermost=%v", pending, outermost)
		}
		if s != (win32DPIChangeState{}) {
			t.Fatalf("state not cleared after nested drain: %+v", s)
		}
	})

	t.Run("end_on_idle_is_noop", func(t *testing.T) {
		var s win32DPIChangeState
		if pending, outermost := s.end(); outermost || pending != (win32DPIChangeState{}) {
			t.Fatalf("idle end returned pending=%+v outermost=%v", pending, outermost)
		}
		if s.active() {
			t.Fatal("idle end must not activate state")
		}
	})

	t.Run("panic_inside_scope_resets_via_defer", func(t *testing.T) {
		var s win32DPIChangeState
		var recovered any
		var pending win32DPIChangeState
		var outermost bool
		func() {
			s.begin()
			defer func() {
				pending, outermost = s.end()
			}()
			defer func() {
				recovered = recover()
			}()
			s.recordSize(true, true)
			panic("boom")
		}()
		if recovered != "boom" {
			t.Fatalf("recovered=%v, want boom", recovered)
		}
		if !outermost || !pending.sawSize || !pending.sawClientSize || !pending.restored {
			t.Fatalf("defer end failed to capture pending: pending=%+v outermost=%v", pending, outermost)
		}
		if s != (win32DPIChangeState{}) {
			t.Fatalf("state leaked after panic: %+v", s)
		}
	})
}

func TestWin32FlushDPIChange(t *testing.T) {
	t.Run("resized_request_frame_triggers_sync_resize_live", func(t *testing.T) {
		var events []string
		inSizeMove := true
		frameRequested := false // not yet set during nested WM_SIZE
		minimized := false
		closed := false
		win32FlushDPIChange(win32DPIChangeState{sawSize: true, sawClientSize: true}, win32DPIChangeActions{
			skip:   func() bool { return closed },
			closed: func() bool { return closed },
			reportStateIfChanged: func() {
				events = append(events, "state")
			},
			reportTitleBarMax: func() bool {
				events = append(events, "titlebar_max")
				return false
			},
			shouldNotifyTitleBar: func() bool { return true },
			notifyTitleBarChanged: func() {
				events = append(events, "titlebar_changed")
			},
			reportSize: func() {
				events = append(events, "resized")
				frameRequested = true // requested inside Resized callback
			},
			requestFrame: func() {
				events = append(events, "request_frame")
				frameRequested = true
			},
			canDeliverSyncResize: func() bool {
				return inSizeMove && frameRequested && !minimized && !closed
			},
			deliverSyncResizeFrame: func() {
				frameRequested = false
				events = append(events, "sync_resize")
			},
		})
		want := []string{"state", "titlebar_max", "titlebar_changed", "resized", "sync_resize"}
		if !slices.Equal(events, want) {
			t.Fatalf("events = %v, want %v", events, want)
		}
	})

	t.Run("restored_client_size_requests_frame_before_sync_resize", func(t *testing.T) {
		var events []string
		frameRequested := false
		win32FlushDPIChange(win32DPIChangeState{sawSize: true, sawClientSize: true, restored: true}, win32DPIChangeActions{
			skip:                   func() bool { return false },
			closed:                 func() bool { return false },
			reportStateIfChanged:   func() { events = append(events, "state") },
			reportTitleBarMax:      func() bool { return true },
			shouldNotifyTitleBar:   func() bool { return true },
			notifyTitleBarChanged:  func() { events = append(events, "titlebar_changed") },
			reportSize:             func() { events = append(events, "resized") },
			requestFrame:           func() { events = append(events, "request_frame"); frameRequested = true },
			canDeliverSyncResize:   func() bool { return frameRequested },
			deliverSyncResizeFrame: func() { events = append(events, "sync_resize") },
		})
		want := []string{"state", "resized", "request_frame", "sync_resize"}
		if !slices.Equal(events, want) {
			t.Fatalf("events = %v, want %v", events, want)
		}
	})

	t.Run("size_minimized_suppresses_sync_resize", func(t *testing.T) {
		var events []string
		win32FlushDPIChange(win32DPIChangeState{sawSize: true, sawClientSize: false}, win32DPIChangeActions{
			skip:                   func() bool { return false },
			closed:                 func() bool { return false },
			reportStateIfChanged:   func() { events = append(events, "state") },
			reportTitleBarMax:      func() bool { return false },
			shouldNotifyTitleBar:   func() bool { return false },
			notifyTitleBarChanged:  func() { events = append(events, "titlebar_changed") },
			reportSize:             func() { events = append(events, "resized") },
			requestFrame:           func() { events = append(events, "request_frame") },
			canDeliverSyncResize:   func() bool { return true },
			deliverSyncResizeFrame: func() { events = append(events, "sync_resize") },
		})
		want := []string{"state", "resized"}
		if !slices.Equal(events, want) {
			t.Fatalf("events = %v, want %v", events, want)
		}
	})

	t.Run("skip_hidden_panel_or_closed", func(t *testing.T) {
		called := false
		win32FlushDPIChange(win32DPIChangeState{sawSize: true, sawClientSize: true, restored: true}, win32DPIChangeActions{
			skip:                   func() bool { return true },
			closed:                 func() bool { called = true; return false },
			reportStateIfChanged:   func() { called = true },
			reportTitleBarMax:      func() bool { called = true; return false },
			shouldNotifyTitleBar:   func() bool { called = true; return true },
			notifyTitleBarChanged:  func() { called = true },
			reportSize:             func() { called = true },
			requestFrame:           func() { called = true },
			canDeliverSyncResize:   func() bool { called = true; return true },
			deliverSyncResizeFrame: func() { called = true },
		})
		if called {
			t.Fatal("skip=true must suppress all notifications")
		}
	})

	t.Run("closed_mid_flush_aborts_subsequent_callbacks", func(t *testing.T) {
		for _, closeAt := range []string{"state", "titlebar_max", "titlebar_changed", "resized"} {
			t.Run(closeAt, func(t *testing.T) {
				closed := false
				var events []string
				win32FlushDPIChange(win32DPIChangeState{sawSize: true, sawClientSize: true, restored: true}, win32DPIChangeActions{
					skip:   func() bool { return closed },
					closed: func() bool { return closed },
					reportStateIfChanged: func() {
						events = append(events, "state")
						if closeAt == "state" {
							closed = true
						}
					},
					reportTitleBarMax: func() bool {
						events = append(events, "titlebar_max")
						if closeAt == "titlebar_max" {
							closed = true
						}
						return false
					},
					shouldNotifyTitleBar: func() bool { return true },
					notifyTitleBarChanged: func() {
						events = append(events, "titlebar_changed")
						if closeAt == "titlebar_changed" {
							closed = true
						}
					},
					reportSize: func() {
						events = append(events, "resized")
						if closeAt == "resized" {
							closed = true
						}
					},
					requestFrame:           func() { events = append(events, "request_frame") },
					canDeliverSyncResize:   func() bool { return true },
					deliverSyncResizeFrame: func() { events = append(events, "sync_resize") },
				})
				if events[len(events)-1] != closeAt {
					t.Fatalf("closeAt=%s: events=%v did not stop immediately", closeAt, events)
				}
			})
		}
	})
}

package win32

import "testing"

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
		if !outermost || pending.sawSize || pending.restored || pending.wantSyncFrame {
			t.Fatalf("unexpected end result: pending=%+v outermost=%v", pending, outermost)
		}
		if s.active() {
			t.Fatal("state must be inactive after outermost end")
		}
	})

	t.Run("single_with_nested_size_and_sync_frame", func(t *testing.T) {
		var s win32DPIChangeState
		s.begin()
		s.recordSize(false, true)
		pending, outermost := s.end()
		if !outermost || !pending.sawSize || pending.restored || !pending.wantSyncFrame {
			t.Fatalf("unexpected pending flags: pending=%+v outermost=%v", pending, outermost)
		}
		if s != (win32DPIChangeState{}) {
			t.Fatalf("state not cleared after outermost end: %+v", s)
		}
	})

	t.Run("nested_dpichanged_merges_to_outermost", func(t *testing.T) {
		var s win32DPIChangeState
		s.begin()
		s.begin()
		s.recordSize(true, false)
		if pending, outermost := s.end(); outermost || pending != (win32DPIChangeState{}) {
			t.Fatalf("inner end drained prematurely: pending=%+v outermost=%v", pending, outermost)
		}
		if !s.active() {
			t.Fatal("state must remain active after inner end")
		}
		s.recordSize(false, true)
		pending, outermost := s.end()
		if !outermost || !pending.sawSize || !pending.restored || !pending.wantSyncFrame {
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
		if !outermost || !pending.sawSize || !pending.restored || !pending.wantSyncFrame {
			t.Fatalf("defer end failed to capture pending: pending=%+v outermost=%v", pending, outermost)
		}
		if s != (win32DPIChangeState{}) {
			t.Fatalf("state leaked after panic: %+v", s)
		}
	})
}

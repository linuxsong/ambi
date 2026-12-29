package win32

// win32DPIChangeState tracks nested WM_SIZE and WM_DPICHANGED re-entrancy
// while SetWindowPos and DPI-dependent window subsystems finish updating.
// It is UI-thread-only and must be paired with begin/defer end.
type win32DPIChangeState struct {
	depth         int
	sawSize       bool
	restored      bool
	wantSyncFrame bool
}

func (s *win32DPIChangeState) begin() {
	s.depth++
}

func (s *win32DPIChangeState) active() bool {
	return s.depth > 0
}

func (s *win32DPIChangeState) recordSize(restored, wantSyncFrame bool) {
	s.sawSize = true
	if restored {
		s.restored = true
	}
	if wantSyncFrame {
		s.wantSyncFrame = true
	}
}

// end decrements the active nesting depth. Only the outermost call drains and
// clears the accumulated flags so nested WM_DPICHANGED dispatches cannot emit
// premature notifications before outer updates complete.
func (s *win32DPIChangeState) end() (pending win32DPIChangeState, outermost bool) {
	if s.depth == 0 {
		return win32DPIChangeState{}, false
	}
	s.depth--
	if s.depth > 0 {
		return win32DPIChangeState{}, false
	}
	pending = *s
	*s = win32DPIChangeState{}
	return pending, true
}

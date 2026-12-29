package win32

// win32DPIChangeState tracks nested WM_SIZE and WM_DPICHANGED re-entrancy
// while SetWindowPos and DPI-dependent window subsystems finish updating.
// It is UI-thread-only and must be paired with begin/defer end.
type win32DPIChangeState struct {
	depth         int
	sawSize       bool
	sawClientSize bool
	restored      bool
}

func (s *win32DPIChangeState) begin() {
	s.depth++
}

func (s *win32DPIChangeState) active() bool {
	return s.depth > 0
}

func (s *win32DPIChangeState) recordSize(clientSize, restored bool) {
	s.sawSize = true
	if clientSize {
		s.sawClientSize = true
	}
	if restored {
		s.restored = true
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

// win32DPIChangeActions decouples the post-DPI-change notification sequence
// from Win32 HWNDs so ordering and live SyncResize eligibility can be tested
// directly without a Windows host.
type win32DPIChangeActions struct {
	skip                   func() bool
	closed                 func() bool
	reportStateIfChanged   func()
	reportTitleBarMax      func() bool
	shouldNotifyTitleBar   func() bool
	notifyTitleBarChanged  func()
	reportSize             func()
	requestFrame           func()
	canDeliverSyncResize   func() bool
	deliverSyncResizeFrame func()
}

// win32FlushDPIChange emits deferred notifications strictly after DPI-dependent
// window subsystems have updated. SyncResize eligibility is evaluated live
// after reportSize and optional restore RequestFrame so a frame requested by
// Resized is never dropped.
func win32FlushDPIChange(pending win32DPIChangeState, acts win32DPIChangeActions) {
	if acts.skip() {
		return
	}
	if pending.sawSize {
		acts.reportStateIfChanged()
		if acts.closed() {
			return
		}
	}
	reportedTitleBar := false
	if pending.sawSize {
		reportedTitleBar = acts.reportTitleBarMax()
		if acts.closed() {
			return
		}
	}
	if acts.shouldNotifyTitleBar() && !reportedTitleBar {
		acts.notifyTitleBarChanged()
		if acts.closed() {
			return
		}
	}
	acts.reportSize()
	if acts.closed() {
		return
	}
	if pending.restored {
		acts.requestFrame()
	}
	if pending.sawClientSize && acts.canDeliverSyncResize() {
		acts.deliverSyncResizeFrame()
	}
}

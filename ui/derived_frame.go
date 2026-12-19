package ui

// requestDerivedFrame asks for a frame without committing to building or
// disturbing an already requested paint-only frame.
func (w *windowRuntime) requestDerivedFrame() {
	w.metricDerivedRequested()
	if w.interPass != nil && !w.closed {
		w.interPass.needsFrame = true
	}
	if !w.closed && !w.needsFrame && w.plat != nil {
		w.requestPlatformFrame()
	}
}

func (d *valueDomain) hasPendingDerived() bool {
	return d != nil && d.pendingCount != 0
}

// stabilizeDerived drains the application's queue on its UI thread. A
// failed computation reopens its readers, which then report errors at the
// usual Render, Build or paint boundary.
func (w *windowRuntime) stabilizeDerived() {
	d := w.app.values
	if w.closed || !d.hasPendingDerived() || d.phase != valueAppIdle || d.stabilizing {
		return
	}
	d.wave++
	d.stabilizing = true
	defer func() {
		for _, n := range d.pending {
			if n != nil {
				n.queueIndex = 0
			}
		}
		d.pendingCount = 0
		clear(d.pending)
		d.pending = d.pending[:0]
		d.stabilizing = false
		// A repair after a failed stabilization must be able to enqueue
		// a reader that was already marked while this queue was drained.
		d.wave++
		// This queue holds back every window's stability. Equal results
		// may leave no frame to wake waiters at commit. Skip windows
		// still inside frame production or commit/drain phases; their
		// own exit checkpoints settle waiters once complete.
		w.app.eachRuntime(func(win *windowRuntime) {
			if win.closed || (!win.inProduceFrame() && win.commitPhase == phaseIdle && len(win.postCommit) == 0 && len(win.pendingHostIMEs) == 0) {
				win.resolveWaiters()
			}
		})
	}()
	if frameMetricsEnabled {
		d.setDerivedMetricsWindow(w)
		defer d.setDerivedMetricsWindow(nil)
	}
	if w.verifyNotify {
		d.notifyWindow = w
		defer func() { d.notifyWindow = nil }()
	}
	for i := 0; i < len(d.pending); i++ {
		n := d.pending[i]
		if n != nil && n.source.hasReaders() {
			n.stabilize(d)
		}
	}
}

func (n *derivedNode) stabilize(d *valueDomain) {
	defer func() { _ = recover() }()
	n.pull(d)
}

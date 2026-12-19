package win32

func (w *window) Minimize() {
	if w.closed || w.hidden || w.modalBlocked || w.style&wsMinimizeBox == 0 || call(procIsIconic, w.hwnd) != 0 {
		return
	}
	call(procShowWindow, w.hwnd, swMinimize)
}

func (w *window) ToggleMaximize() {
	if w.closed || w.hidden || w.modalBlocked || w.geomPhase.fullScreenStyleActive() || !w.canMaximize() || call(procIsIconic, w.hwnd) != 0 {
		return
	}
	w.SetMaximized(call(procIsZoomed, w.hwnd) == 0)
}

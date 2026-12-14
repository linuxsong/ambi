//go:build windows

package win32

const (
	wmSetIcon  = 0x0080
	iconSmall  = 0
	iconBig    = 1
	imageIcon  = 1
	smCXIcon   = 11
	smCYIcon   = 12
	smCYSmIcon = 50
)

// loadWindowIcons picks each size from the executable's icon group 1.
// LR_SHARED caches by resource name regardless of size. Each successful
// load here yields a private handle, owned until replacement or Close.
func (w *window) loadWindowIcons() {
	for kind, metrics := range [2][2]int{iconSmall: {smCXSmIcon, smCYSmIcon}, iconBig: {smCXIcon, smCYIcon}} {
		if w.closed { // a synchronous window message can close the window
			return
		}
		width := systemMetric(metrics[0], w.dpi)
		height := systemMetric(metrics[1], w.dpi)
		icon := call(procLoadImageW, w.p.instance, 1, imageIcon, uintptr(width), uintptr(height), 0)
		if icon != 0 {
			w.setWindowIcon(kind, icon)
		}
	}
}

func (w *window) clearWindowIcons() {
	for kind, icon := range w.icons {
		if icon != 0 {
			w.setWindowIcon(kind, 0)
		}
	}
}

func (w *window) setWindowIcon(kind int, icon uintptr) {
	old := w.icons[kind]
	w.icons[kind] = icon
	call(procSendMessageW, w.hwnd, wmSetIcon, uintptr(kind), icon)
	if old != 0 {
		call(procDestroyIcon, old)
	}
}

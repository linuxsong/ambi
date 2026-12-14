//go:build windows

package win32

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// TestGUIFrameIntervalMatchesDWM is the ADR-080 stage 1 check for a real
// display (run it on 60 Hz, 120 Hz and VRR monitors): frames report the DWM
// composition period, or the window's monitor rate where that differs from
// it by more than 5%, and their targets advance.
func TestGUIFrameIntervalMatchesDWM(t *testing.T) {
	runHarness(t, func(h *harness) {
		dwm, ok := queryDWMRefreshInterval(new(dwmTimingQuery), h.p.qpcFreq)
		if !ok {
			h.t.Log("DwmGetCompositionTimingInfo unavailable; nothing to compare")
			return
		}
		const want = 30
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "ambi frame interval", Width: 240, Height: 160}, r)
		r.onFrame = func() {
			if len(r.frames) < want {
				w.RequestFrame()
			}
		}
		h.do(w.RequestFrame)
		h.waitFor("frames", func() bool { return len(r.frames) >= want })
		var (
			frames  []recordedFrame
			monitor time.Duration
			monOK   bool
		)
		h.do(func() {
			frames = append(frames, r.frames...)
			hmon := call(procMonitorFromWindow, w.hwnd, monitorNearest)
			monitor, monOK = queryMonitorRefreshIntervalForHMON(hmon, new(monitorInfoExW), new([devModeWSize]byte))
		})
		expect := dwm
		if monOK && (monitor-dwm > dwm/20 || dwm-monitor > dwm/20) {
			expect = monitor
		}
		h.t.Logf("DWM period %v, monitor %v (ok=%v), expected Interval %v", dwm, monitor, monOK, expect)
		for i, f := range frames {
			if d := f.Interval - expect; d > expect/50 || -d > expect/50 {
				h.fatalf("frame %d Interval = %v, want %v within 2%%", i, f.Interval, expect)
			}
			if i > 0 && f.Target.Before(frames[i-1].Target) {
				h.fatalf("frame %d Target %v before the previous %v", i, f.Target, frames[i-1].Target)
			}
		}
	})
}

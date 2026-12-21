package x11

import (
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	// doubleClickSlop bounds a multi-click sequence in logical pixels.
	doubleClickSlop = 4
	// scrollLine is the logical distance of one wheel notch.
	scrollLine = 40
	// defaultFrameInterval paces Handler.Frame when a window's refresh
	// rate is unknown (see frameIntervalFor).
	defaultFrameInterval = time.Second / 60
	// While a present may still be in flight, Mesa's WSI thread can read X
	// events from the shared socket into Xlib/XCB's queue without waking our
	// poll. For presentGuard after the last frame that could present, the
	// poll timeout is capped at presentGuardSlice so such events are picked
	// up promptly. Idle loops outside that window block indefinitely.
	presentGuard      = 250 * time.Millisecond
	presentGuardSlice = 10 * time.Millisecond
)

// clickCounter assigns click counts to presses of one window.
type clickCounter struct {
	valid  bool
	button platform.PointerButton
	time   uint32 // X server milliseconds (wraps)
	x, y   float32
	count  int
}

// press records a button press and returns its click count: 1 for a new
// sequence, n+1 when the same button is pressed again within interval and
// doubleClickSlop of the previous press (defaulting to DefaultDoubleClickInterval).
func (c *clickCounter) press(b platform.PointerButton, t uint32, x, y float32, interval time.Duration) int {
	limitMs := uint32(platform.ClampDoubleClickInterval(interval) / time.Millisecond)
	dx, dy := x-c.x, y-c.y
	if c.valid && c.button == b && t-c.time <= limitMs &&
		dx <= doubleClickSlop && dx >= -doubleClickSlop && dy <= doubleClickSlop && dy >= -doubleClickSlop {
		c.count++
	} else {
		c.count = 1
	}
	c.valid, c.button, c.time, c.x, c.y = true, b, t, x, y
	return c.count
}

func (c *clickCounter) reset() { c.valid = false }

// pointerButton maps X buttons 1-3 and 8-9 to platform buttons. Buttons 4-7
// are wheel events handled by scrollDelta.
func pointerButton(button uint32) (platform.PointerButton, bool) {
	switch button {
	case 1:
		return platform.PointerButtonPrimary, true
	case 2:
		return platform.PointerButtonMiddle, true
	case 3:
		return platform.PointerButtonSecondary, true
	case 8:
		return platform.PointerButtonBack, true
	case 9:
		return platform.PointerButtonForward, true
	}
	return platform.PointerButtonNone, false
}

// scrollDelta maps wheel buttons 4-7 to logical deltas. Positive DY reveals
// content further down (wheel down), positive DX content further right.
func scrollDelta(button uint32) (dx, dy float32, ok bool) {
	switch button {
	case 4:
		return 0, -scrollLine, true
	case 5:
		return 0, scrollLine, true
	case 6:
		return -scrollLine, 0, true
	case 7:
		return scrollLine, 0, true
	}
	return 0, 0, false
}

// parseXftDPI returns the last valid Xft.dpi value of an X resource string
// (RESOURCE_MANAGER property contents).
func parseXftDPI(resources string) (float64, bool) {
	dpi, found := 0.0, false
	for _, line := range strings.Split(resources, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(key) != "Xft.dpi" {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err == nil && v > 0 {
			dpi, found = v, true
		}
	}
	return dpi, found
}

// scaleAndDPIFromResources derives the scale factor and Xft.dpi value from
// RESOURCE_MANAGER. Missing or implausible values (outside 0.5x-8x) yield (1, 0, false).
func scaleAndDPIFromResources(resources string) (float32, float64, bool) {
	dpi, ok := parseXftDPI(resources)
	if !ok {
		return 1, 0, false
	}
	s := dpi / 96
	if s < 0.5 || s > 8 {
		return 1, 0, false
	}
	return float32(s), dpi, true
}

// scaleFromResources derives the scale factor from Xft.dpi / 96. Missing or
// implausible values (outside 0.5x-8x) yield 1.
func scaleFromResources(resources string) float32 {
	s, _, _ := scaleAndDPIFromResources(resources)
	return s
}

// physical converts a logical length to whole physical pixels (at least 1).
func physical(logical, scale float32) uint32 {
	v := float64(logical)*float64(scale) + 0.5
	if math.IsNaN(v) || v <= 1 {
		return 1
	}
	if v >= 32767 {
		return 32767
	}
	return uint32(v)
}

// A logical-only frame leaves any other window's guard in place.
func guardAfterFrame(now, until time.Time, occluded bool) time.Time {
	if occluded {
		return until
	}
	return now.Add(presentGuard)
}

// loopTimeout returns how long the event loop may block: -1 for no limit.
// nextFrame is when a requested frame becomes due; guardUntil ends the
// post-present guard window (see presentGuard).
func loopTimeout(now time.Time, frameWanted bool, nextFrame, guardUntil time.Time) time.Duration {
	t := time.Duration(-1)
	if frameWanted {
		t = max(nextFrame.Sub(now), 0)
	}
	if now.Before(guardUntil) && (t < 0 || t > presentGuardSlice) {
		t = presentGuardSlice
	}
	return t
}

// nextFrameDue returns when the frame after one that was due at due and
// delivered at now becomes due, interval later. Continuous frames keep a
// fixed cadence, so wake-up latency does not accumulate into a lower rate;
// after an idle period or an overrun of a whole interval the cadence
// restarts at now.
func nextFrameDue(due, now time.Time, interval time.Duration) time.Time {
	if now.Sub(due) >= interval {
		return now.Add(interval)
	}
	return due.Add(interval)
}

// RandR mode flags that change the refresh rate.
const (
	rrInterlace  = 0x10
	rrDoubleScan = 0x20
)

// Refresh rates outside this range are treated as unknown (Xvfb reports 0).
const minRefreshRate, maxRefreshRate = 10, 1000

// modeRefresh returns the refresh rate in Hz of a RandR mode, computed as
// xrandr does; 0 when unknown.
func modeRefresh(dotClock uint64, hTotal, vTotal uint32, flags uint64) float64 {
	v := float64(vTotal)
	if flags&rrDoubleScan != 0 {
		v *= 2
	}
	if flags&rrInterlace != 0 {
		v /= 2
	}
	if hTotal == 0 || v == 0 {
		return 0
	}
	return float64(dotClock) / (float64(hTotal) * v)
}

// crtcRate is an active CRTC's area of the root window, its refresh rate,
// primary output name, and whether it owns the RandR primary output.
type crtcRate struct {
	x, y          int32
	width, height uint32
	hz            float64
	outputName    string
	outputID      uint64
	crtcID        uint64
	primary       bool
}

// frameIntervalFor returns the frame interval of a window covering the given
// root window area: the refresh period of the CRTC it overlaps most, as the
// X server picks one for Present, or defaultFrameInterval when it overlaps
// none or that CRTC's rate is unknown.
func frameIntervalFor(crtcs []crtcRate, x, y int32, width, height uint32) time.Duration {
	best, bestArea := -1, int64(0)
	for i, c := range crtcs {
		w := min(int64(x)+int64(width), int64(c.x)+int64(c.width)) - max(int64(x), int64(c.x))
		h := min(int64(y)+int64(height), int64(c.y)+int64(c.height)) - max(int64(y), int64(c.y))
		if w > 0 && h > 0 && w*h > bestArea {
			best, bestArea = i, w*h
		}
	}
	if best < 0 || crtcs[best].hz < minRefreshRate || crtcs[best].hz > maxRefreshRate {
		return defaultFrameInterval
	}
	return time.Duration(float64(time.Second) / crtcs[best].hz)
}

// latin1ToUTF8 decodes ISO 8859-1 (the STRING selection target).
func latin1ToUTF8(b []byte) string {
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}

// utf8ToLatin1 encodes s as ISO 8859-1, replacing other characters by '?'.
func utf8ToLatin1(s string) []byte {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		if r > 0xff || r == utf8.RuneError {
			r = '?'
		}
		out = append(out, byte(r))
	}
	return out
}

// isASCII reports whether s needs no encoding beyond STRING for WM_NAME.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// x11OcclusionState combines the X11 visibility and WM iconification signals
// into a single Occluded predicate without false positives before the initial MapNotify.
// Under a compositing window manager (_NET_WM_CM_S* present), VisibilityFullyObscured
// does not indicate stopped rendering because offscreen pixmaps remain live.
type x11OcclusionState struct {
	hidden             bool
	everMapped         bool
	mapped             bool
	wmHidden           bool
	iconic             bool
	visibilityObscured bool
	composited         bool
}

func (s x11OcclusionState) occluded() bool {
	if s.hidden || (s.everMapped && !s.mapped) || s.wmHidden || s.iconic {
		return true
	}
	return !s.composited && s.visibilityObscured
}

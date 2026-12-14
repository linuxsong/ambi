package x11

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestModifiersFromState(t *testing.T) {
	for _, c := range []struct {
		state uint32
		want  platform.Modifiers
	}{
		{0, 0},
		{stateShift, platform.ModShift},
		{stateControl | stateShift, platform.ModCtrl | platform.ModShift},
		{stateMod1, platform.ModAlt},
		{stateMod4, platform.ModCmd},
		{1<<1 | 1<<4 | 1<<7 | 1<<8, 0}, // Lock, NumLock, AltGr, Button1
	} {
		if got := modifiersFromState(c.state); got != c.want {
			t.Errorf("modifiersFromState(%#x) = %v, want %v", c.state, got, c.want)
		}
	}
}

func TestKeyName(t *testing.T) {
	for _, c := range []struct {
		base, effective uint32
		want            string
	}{
		{'a', 'a', "a"},
		{'a', 'A', "a"},
		{'1', '!', "1"}, // shift-1 names the unshifted key
		{';', ':', ";"},
		{'/', '?', "/"},
		{' ', ' ', "space"},
		{xkReturn, xkReturn, "enter"},
		{xkKPEnter, xkKPEnter, "enter"},
		{xkTab, xkISOLeftTab, "tab"},
		{xkBackSpace, xkBackSpace, "backspace"},
		{xkDelete, xkDelete, "delete"},
		{xkEscape, xkEscape, "escape"},
		{xkLeft, xkLeft, "left"},
		{xkPageDown, xkPageDown, "pagedown"},
		{xkF1, xkF1, "f1"},
		{xkF12, xkF12, "f12"},
		{xkMenu, xkMenu, "menu"},
		{0xffca, 0xffca, ""},   // F13 is not a normalized name
		{xkKPEnd, 0xffb1, "1"}, // keypad with Num Lock
		{xkKPEnd, xkKPEnd, "end"},
		{xkKPAdd, xkKPAdd, "+"},
		{0xe9, 0xc9, "é"},
		{0xc9, 0xc9, "é"},
		{0x10003b1, 0x10003b1, "α"},
		{0, 'x', "x"},
		{0, 0, ""},
	} {
		if got := keyName(c.base, c.effective); got != c.want {
			t.Errorf("keyName(%#x, %#x) = %q, want %q", c.base, c.effective, got, c.want)
		}
	}
}

func TestModifierAndRuneKeysyms(t *testing.T) {
	for _, sym := range []uint32{0xffe1, 0xffe2, 0xffe3, 0xffe4, 0xffe5, 0xffe9, 0xffea, 0xffeb, 0xffec, 0xff7f, 0xfe03} {
		if !isModifierKeysym(sym) {
			t.Errorf("%#x should be a modifier keysym", sym)
		}
	}
	for _, sym := range []uint32{'a', xkReturn, xkF1, xkKPEnter, xkISOLeftTab} {
		if isModifierKeysym(sym) {
			t.Errorf("%#x should not be a modifier keysym", sym)
		}
	}
	for sym, want := range map[uint32]rune{'a': 'a', '~': '~', 0xe9: 'é', 0x1004e2d: '中', 0xffb5: '5', xkKPMultiply: '*', xkReturn: 0, xkF1: 0} {
		if got := keysymRune(sym); got != want {
			t.Errorf("keysymRune(%#x) = %q, want %q", sym, got, want)
		}
	}
}

func TestTextHelpers(t *testing.T) {
	for in, want := range map[string]string{"Ж": "ж", "a": "a", "ab": "", " ": "", "\x01": "", "": "", "\xff": ""} {
		if got := nameFromText(in); got != want {
			t.Errorf("nameFromText(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"\r": "", "a\x7fb": "ab", "é中": "é中", "\x1b": "", "x\u0085": "x", "a\xffb": "a\uFFFDb"} {
		if got := sanitizeText(in); got != want {
			t.Errorf("sanitizeText(%q) = %q, want %q", in, got, want)
		}
	}
	if got := latin1ToUTF8([]byte{'c', 'a', 'f', 0xe9}); got != "café" {
		t.Errorf("latin1ToUTF8 = %q", got)
	}
	if got := utf8ToLatin1("café 中"); string(got) != "caf\xe9 ?" {
		t.Errorf("utf8ToLatin1 = %q", got)
	}
	if !isASCII("Counter 1") || isASCII("计数") {
		t.Error("isASCII")
	}
}

func TestClickCounter(t *testing.T) {
	var c clickCounter
	steps := []struct {
		b    platform.PointerButton
		t    uint32
		x, y float32
		intv time.Duration
		want int
	}{
		{platform.PointerButtonPrimary, 1000, 10, 10, 0, 1},
		{platform.PointerButtonPrimary, 1450, 12, 9, 0, 2},    // within default 500ms fallback and slop
		{platform.PointerButtonPrimary, 1800, 13, 10, 0, 3},   // measured from the previous press
		{platform.PointerButtonPrimary, 2350, 13, 10, 0, 1},   // > 500ms default resets
		{platform.PointerButtonPrimary, 2450, 30, 10, 0, 1},   // moved too far
		{platform.PointerButtonSecondary, 2500, 30, 10, 0, 1}, // other button
		{platform.PointerButtonSecondary, 2600, 30, 10, 0, 2},
		{platform.PointerButtonSecondary, 2900, 30, 10, 250 * time.Millisecond, 1}, // > custom 250ms resets
		{platform.PointerButtonSecondary, 3450, 30, 10, 600 * time.Millisecond, 2}, // <= custom 600ms groups
		{platform.PointerButtonSecondary, 0xfffffff0, 30, 10, 0, 1},                // time going backwards (wrap) resets
		{platform.PointerButtonSecondary, 0x00000100, 30, 10, 0, 2},                // wrapped forward by 272 ms
	}
	for i, s := range steps {
		if got := c.press(s.b, s.t, s.x, s.y, s.intv); got != s.want {
			t.Fatalf("step %d: clicks = %d, want %d", i, got, s.want)
		}
	}
	c.reset()
	if got := c.press(platform.PointerButtonSecondary, 0x110, 30, 10, 0); got != 1 {
		t.Fatalf("after reset clicks = %d", got)
	}
}

func TestButtonsAndScroll(t *testing.T) {
	for button, want := range map[uint32]platform.PointerButton{
		1: platform.PointerButtonPrimary,
		2: platform.PointerButtonMiddle,
		3: platform.PointerButtonSecondary,
		8: platform.PointerButtonBack,
		9: platform.PointerButtonForward,
	} {
		if got, ok := pointerButton(button); !ok || got != want {
			t.Errorf("pointerButton(%d) = %v, %v", button, got, ok)
		}
	}
	if _, ok := pointerButton(4); ok {
		t.Error("button 4 is a wheel")
	}
	if _, ok := pointerButton(10); ok {
		t.Error("button 10 is unmapped")
	}
	for button, want := range map[uint32][2]float32{4: {0, -scrollLine}, 5: {0, scrollLine}, 6: {-scrollLine, 0}, 7: {scrollLine, 0}} {
		dx, dy, ok := scrollDelta(button)
		if !ok || dx != want[0] || dy != want[1] {
			t.Errorf("scrollDelta(%d) = %v, %v, %v", button, dx, dy, ok)
		}
	}
	if _, _, ok := scrollDelta(8); ok {
		t.Error("button 8 is not a wheel")
	}
}

func TestScaleFromResources(t *testing.T) {
	for res, want := range map[string]float32{
		"":                                     1,
		"Xft.dpi:\t96\n":                       1,
		"Xft.antialias:\t1\nXft.dpi:\t144\n":   1.5,
		"Xft.dpi : 192":                        2,
		"Xft.dpi:\t120\nXft.dpi:\t192\n":       2, // last value wins
		"Xft.dpi:\tabc\n":                      1,
		"Xft.dpi:\t30\n":                       1, // implausible
		"*dpi:\t192\nXft.dpis:\t192\n":         1,
		"Xcursor.size:\t24\nXft.dpi:\t240.0\n": 2.5,
	} {
		if got := scaleFromResources(res); got != want {
			t.Errorf("scaleFromResources(%q) = %v, want %v", res, got, want)
		}
	}
	for _, c := range []struct {
		l, s float32
		want uint32
	}{{100, 1, 100}, {100, 1.5, 150}, {33, 1.5, 50}, {0, 2, 1}, {0.2, 1, 1}} {
		if got := physical(c.l, c.s); got != c.want {
			t.Errorf("physical(%v, %v) = %d, want %d", c.l, c.s, got, c.want)
		}
	}
}

func TestLoopTimeout(t *testing.T) {
	now := time.Unix(1000, 0)
	past, future := now.Add(-time.Second), now.Add(5*time.Millisecond)
	for _, c := range []struct {
		name       string
		wanted     bool
		next, edge time.Time
		want       time.Duration
	}{
		{"idle blocks", false, past, past, -1},
		{"due frame", true, past, past, 0},
		{"paced frame", true, future, past, 5 * time.Millisecond},
		{"guard caps idle", false, past, now.Add(time.Second), presentGuardSlice},
		{"guard keeps shorter frame wait", true, future, now.Add(time.Second), 5 * time.Millisecond},
		{"guard caps longer frame wait", true, now.Add(time.Second), now.Add(time.Second), presentGuardSlice},
	} {
		if got := loopTimeout(now, c.wanted, c.next, c.edge); got != c.want {
			t.Errorf("%s: loopTimeout = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLoopTimeoutAfterLogicalFrames(t *testing.T) {
	now := time.Unix(1000, 0)
	const animationTick = 250 * time.Millisecond
	for _, state := range []x11OcclusionState{{hidden: true}, {visibilityObscured: true}} {
		// A visible window's guard survives a logical frame on another window.
		edge := guardAfterFrame(now, time.Time{}, false)
		at := now.Add(50 * time.Millisecond)
		edge = guardAfterFrame(at, edge, state.occluded())
		if !edge.Equal(now.Add(presentGuard)) || loopTimeout(at, false, time.Time{}, edge) != presentGuardSlice {
			t.Fatalf("%+v changed the visible window's guard to %v", state, edge.Sub(now))
		}
		// After that guard expires, repeated throttled frames allow full sleeps.
		for range 3 {
			at = at.Add(animationTick)
			edge = guardAfterFrame(at, edge, state.occluded())
			if got := loopTimeout(at, true, at.Add(animationTick), edge); got != animationTick {
				t.Fatalf("%+v: loop timeout = %v, want %v", state, got, animationTick)
			}
			if got := loopTimeout(at, false, time.Time{}, edge); got != -1 {
				t.Fatalf("%+v: idle loop timeout = %v, want unlimited", state, got)
			}
		}
	}
}

// Frames requested continuously must average the frame interval even though
// the loop wakes up late; the old pacing measured each interval from the late
// wake-up and ran at ~56 Hz.
func TestNextFrameDue(t *testing.T) {
	start := time.Unix(1000, 0)
	for _, interval := range []time.Duration{defaultFrameInterval, time.Second / 144} {
		due := time.Time{} // nothing delivered yet: the first frame is due at once
		now := start
		const frames = 600
		for range frames {
			if now.Before(due) {
				now = due
			}
			now = now.Add(interval / 10) // wake-up and dispatch latency
			due = nextFrameDue(due, now, interval)
			if !due.After(now) {
				t.Fatalf("%v: next frame due %v, not after delivery at %v", interval, due, now)
			}
		}
		if got, want := due.Sub(start), frames*interval; got < want || got > want+interval {
			t.Errorf("%v: %d frames took %v, want %v (one interval per frame)", interval, frames, got, want)
		}
	}
	const iv = defaultFrameInterval
	for _, c := range []struct {
		name     string
		due, now time.Time
		want     time.Time
	}{
		{"on time", start, start, start.Add(iv)},
		{"late keeps cadence", start, start.Add(5 * time.Millisecond), start.Add(iv)},
		{"overrun restarts", start, start.Add(iv), start.Add(2 * iv)},
		{"after idle", start, start.Add(time.Hour), start.Add(time.Hour + iv)},
	} {
		if got := nextFrameDue(c.due, c.now, iv); !got.Equal(c.want) {
			t.Errorf("%s: nextFrameDue = %v, want %v", c.name, got.Sub(start), c.want.Sub(start))
		}
	}
}

func TestModeRefresh(t *testing.T) {
	for _, c := range []struct {
		name           string
		dotClock       uint64
		hTotal, vTotal uint32
		flags          uint64
		want           float64
	}{
		{"1080p60", 148500000, 2200, 1125, 0, 60},
		{"1440p144", 586586000, 2720, 1497, 0, 144.06},
		{"double scan", 25175000, 800, 525, rrDoubleScan, 29.97},
		{"interlace", 74250000, 2200, 1125, rrInterlace, 60},
		{"Xvfb", 0, 0, 0, 0, 0},
	} {
		if got := modeRefresh(c.dotClock, c.hTotal, c.vTotal, c.flags); math.Abs(got-c.want) > 0.01 {
			t.Errorf("%s: modeRefresh = %.3f, want %.2f", c.name, got, c.want)
		}
	}
}

func TestFrameIntervalFor(t *testing.T) {
	// A 60 Hz 1920x1080 monitor with a 144 Hz 2560x1440 one to its right,
	// and a CRTC with an unknown rate below.
	crtcs := []crtcRate{
		{x: 0, y: 0, width: 1920, height: 1080, hz: 60},
		{x: 1920, y: 0, width: 2560, height: 1440, hz: 144},
		{x: 0, y: 1440, width: 1024, height: 768, hz: 0},
	}
	rate := 144.0
	hz144 := time.Duration(float64(time.Second) / rate)
	for _, c := range []struct {
		name          string
		x, y          int32
		width, height uint32
		want          time.Duration
	}{
		{"inside 60 Hz", 100, 100, 800, 600, time.Second / 60},
		{"inside 144 Hz", 2000, 100, 800, 600, hz144},
		{"mostly on 144 Hz", 1800, 100, 800, 600, hz144},
		{"mostly on 60 Hz", 1500, 100, 800, 600, time.Second / 60},
		{"negative origin", -400, -300, 800, 600, time.Second / 60},
		{"unknown rate", 10, 1500, 400, 300, defaultFrameInterval},
		{"off screen", 5000, 5000, 400, 300, defaultFrameInterval},
	} {
		if got := frameIntervalFor(crtcs, c.x, c.y, c.width, c.height); got != c.want {
			t.Errorf("%s: frameIntervalFor = %v, want %v", c.name, got, c.want)
		}
	}
	if got := frameIntervalFor(nil, 0, 0, 100, 100); got != defaultFrameInterval {
		t.Errorf("no CRTCs: frameIntervalFor = %v, want %v", got, defaultFrameInterval)
	}
}

func TestX11OcclusionState(t *testing.T) {
	// Before initial MapNotify, a visible window must not report Occluded=true.
	var s x11OcclusionState
	if s.occluded() {
		t.Fatal("initial unmapped window before first MapNotify should not be occluded")
	}

	// Hidden at construction reports occluded immediately.
	s.hidden = true
	if !s.occluded() {
		t.Fatal("explicitly hidden window should report occluded")
	}
	s.hidden = false

	// Mapping records everMapped and visible.
	s.everMapped = true
	s.mapped = true
	if s.occluded() {
		t.Fatal("mapped window should not be occluded")
	}

	// Unmap after initial map (e.g., workspace switch or WM iconify) reports occluded.
	s.mapped = false
	if !s.occluded() {
		t.Fatal("unmapped window after everMapped should report occluded")
	}
	s.mapped = true

	// _NET_WM_STATE_HIDDEN, ICCCM IconicState, and VisibilityFullyObscured each trigger occlusion.
	for _, mod := range []struct {
		name string
		set  func(bool)
	}{
		{"wmHidden", func(v bool) { s.wmHidden = v }},
		{"iconic", func(v bool) { s.iconic = v }},
		{"visibilityObscured", func(v bool) { s.visibilityObscured = v }},
	} {
		mod.set(true)
		if !s.occluded() {
			t.Fatalf("%s=true did not report occluded", mod.name)
		}
		mod.set(false)
		if s.occluded() {
			t.Fatalf("%s=false remained occluded", mod.name)
		}
	}

	// Under a compositing WM (composited=true), VisibilityFullyObscured does not
	// report occluded, while wmHidden / iconic / unmap still do.
	s.composited = true
	s.visibilityObscured = true
	if s.occluded() {
		t.Fatal("composited window with VisibilityFullyObscured should not report occluded")
	}
	s.wmHidden = true
	if !s.occluded() {
		t.Fatal("composited window with _NET_WM_STATE_HIDDEN should report occluded")
	}
	s.wmHidden = false
	s.iconic = true
	if !s.occluded() {
		t.Fatal("composited window with IconicState should report occluded")
	}
	s.iconic = false
	s.composited = false
	if !s.occluded() {
		t.Fatal("non-composited window with VisibilityFullyObscured should report occluded")
	}
}

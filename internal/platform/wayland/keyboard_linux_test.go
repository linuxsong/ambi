//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

type closingTrayHandler struct {
	inputRecorder
	panel *window
}

func (h *closingTrayHandler) FocusChanged(focused bool) {
	if !focused {
		h.panel.hidden = true
	}
}

func TestTrayKeyboardLeaveThenEnter(t *testing.T) {
	tray := &waylandTray{}
	panel := &window{focused: true}
	panel.panel = &trayPanel{window: panel, owner: tray}
	tray.setPanel(panel.panel)
	panel.handler = &closingTrayHandler{panel: panel}
	main := &window{handler: &inputRecorder{}}
	p := &Platform{windows: map[uintptr]*window{1: panel, 2: main}}
	s := &inputSeat{input: &input{p: p}, focused: panel}
	s.keyboardEvent(2, []uintptr{1, 1})
	if tray.suppressToggleUntil.IsZero() {
		t.Fatal("deactivation did not arm suppression")
	}
	s.keyboardEvent(1, []uintptr{2, 2, 0})
	if s.focused != main || !tray.suppressToggleUntil.IsZero() {
		t.Fatal("internal keyboard transfer retained suppression")
	}
}

func TestKeyboardKeymapAndCompose(t *testing.T) {
	t.Setenv("LC_ALL", "C")
	x, err := openXKB()
	if err != nil {
		if os.Getenv("AMBI_WAYLAND_TESTS") != "" {
			t.Fatal(err)
		}
		t.Skipf("libxkbcommon unavailable: %v", err)
	}
	defer x.close()
	s := inputSeat{input: &input{x: x}}
	defer s.clearKeymap()
	data := []byte(`xkb_keymap {
	xkb_keycodes { include "evdev+aliases(qwerty)" };
	xkb_types { include "complete" };
	xkb_compatibility { include "complete" };
	xkb_symbols { include "pc+us(intl)" };
};` + "\x00")
	file := filepath.Join(t.TempDir(), "keymap")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(file, unix.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	s.keyboardEvent(0, []uintptr{1, uintptr(fd), uintptr(len(data))})
	if s.state == 0 || s.compose == 0 {
		t.Fatal("no XKB state for mapped keyboard")
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != unix.EBADF {
		t.Fatalf("keymap fd still open: %v", err)
	}
	h := &inputRecorder{}
	w := &window{handler: h}
	p := &Platform{windows: map[uintptr]*window{9: w}, wake: [2]int{-1, -1}}
	s.p = p
	s.keyboardEvent(1, []uintptr{6, 9, 0})
	if len(h.focus) != 1 || !h.focus[0] {
		t.Fatal("keyboard enter did not focus the window")
	}
	const keyE, keyApostrophe = 26, 48
	if got := s.keyText(keyApostrophe, x.sym(s.state, keyApostrophe)); got != "" {
		t.Fatalf("dead key emitted %q", got)
	}
	if got := s.keyText(keyE, x.sym(s.state, keyE)); got != "é" {
		t.Fatalf("composed %q, want é", got)
	}
	s.keyboardEvent(4, []uintptr{0, 1, 0, 0, 0})
	if s.mods != platform.ModShift || s.keyText(keyE, x.sym(s.state, keyE)) != "E" {
		t.Fatal("shift did not reach XKB state")
	}
	s.keyboardEvent(4, []uintptr{0, 0, 0, 0, 0})
	if s.mods != 0 || s.keyText(keyE, x.sym(s.state, keyE)) != "e" {
		t.Fatal("shift remained active")
	}
	s.keyboardEvent(5, []uintptr{25, 320})
	if s.repeatRate != 40*time.Millisecond || s.repeatDelay != 320*time.Millisecond {
		t.Fatalf("repeat info = %v / %v", s.repeatRate, s.repeatDelay)
	}
	s.keyboardEvent(5, []uintptr{0, 320})
	if s.repeatRate != 0 {
		t.Fatal("repeat rate zero did not disable repeat")
	}
	// Client repeat posts through the UI queue. A release cancels even a
	// repeat tick that has been posted but has not run yet.
	s.keyboardEvent(5, []uintptr{1000, 1})
	s.keyboardEvent(3, []uintptr{10, 1, keyE - 8, 1})
	nextTick := func() func() {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			p.mu.Lock()
			if len(p.posted) > 0 {
				fn := p.posted[0]
				p.posted = nil
				p.mu.Unlock()
				return fn
			}
			p.mu.Unlock()
			time.Sleep(time.Millisecond)
		}
		t.Fatal("no repeat tick posted")
		return nil
	}
	nextTick()()
	stale := nextTick()
	s.keyboardEvent(3, []uintptr{11, 2, keyE - 8, 0})
	stale()
	if len(h.keys) != 3 || h.keys[0].Repeat || !h.keys[1].Repeat || h.keys[1].Key != "e" || h.keys[2].Down ||
		!h.keys[0].TextInputCandidate || !h.keys[1].TextInputCandidate || h.keys[2].TextInputCandidate ||
		len(h.text) != 2 || h.text[1] != "e" {
		t.Fatalf("key sequence = %+v, text %v", h.keys, h.text)
	}
	h.keys, h.text = nil, nil
	s.keyboardEvent(4, []uintptr{0, 1 << 3, 0, 0, 0}) // Mod1 (Alt).
	s.key(keyE, true, false, time.Time{})
	if len(h.keys) != 1 || h.keys[0] != (platform.KeyEvent{Down: true, Key: "e", Text: "e", Mods: platform.ModAlt}) || len(h.text) != 0 {
		t.Fatalf("Alt+E: keys %+v, text %v", h.keys, h.text)
	}
	s.keyboardEvent(4, []uintptr{0, 1 << 7, 0, 0, 0}) // Mod5 (AltGr).
	s.key(keyE, true, false, time.Time{})
	if len(h.keys) != 2 || h.keys[1].Mods != 0 || !h.keys[1].TextInputCandidate ||
		len(h.text) != 1 || h.text[0] == "" || h.text[0] != h.keys[1].Text {
		t.Fatalf("AltGr+E: keys %+v, text %v", h.keys, h.text)
	}
	s.keyboardEvent(2, []uintptr{12, 9})
	if len(h.focus) != 2 || h.focus[1] {
		t.Fatal("keyboard leave did not clear focus")
	}

	s.seats = map[uint32]*inputSeat{1: &s}
	s.keyboardEvent(1, []uintptr{13, 9, 0})
	s.keyboardEvent(4, []uintptr{14, 5, 0, 0, 0}) // Shift + Control
	if s.mods != platform.ModCtrl|platform.ModShift {
		t.Fatalf("modifiers before close = %v", s.mods)
	}
	w.closed = true
	s.input.windowClosed(w)
	delete(p.windows, 9)
	if s.focused != nil || s.mods != 0 || len(h.focus) != 3 {
		t.Fatalf("closed focus: focused=%p mods=%v callbacks=%v", s.focused, s.mods, h.focus)
	}
	// A fresh snapshot can arrive without a focused surface. A late leave
	// from the destroyed surface must not discard it.
	s.keyboardEvent(4, []uintptr{15, 1, 0, 0, 0})
	s.keyboardEvent(2, []uintptr{16, 9})
	if s.mods != platform.ModShift || len(h.focus) != 3 {
		t.Fatalf("late leave: mods=%v callbacks=%v", s.mods, h.focus)
	}
}

func TestBufferedKeyboardEventsCancelPostedRepeat(t *testing.T) {
	for _, tc := range []struct {
		name string
		op   uint32
		args []uintptr
	}{
		{"release", 3, []uintptr{1, 1, 18, 0}},
		{"leave", 2, []uintptr{1, 9}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &inputRecorder{}
			w := &window{handler: h}
			p := &Platform{windows: map[uintptr]*window{9: w}, wake: [2]int{-1, -1}}
			x := &xkbLibrary{
				sym:       func(uintptr, uint32) uint32 { return 'e' },
				layout:    func(uintptr, uint32) uint32 { return 0 },
				levelSyms: func(uintptr, uint32, uint32, uint32, **uint32) int32 { return 0 },
				utf32:     func(sym uint32) uint32 { return sym },
				utf8:      func(uintptr, uint32, *byte, uintptr) int32 { return 0 },
			}
			s := &inputSeat{input: &input{p: p, x: x}, focused: w, state: 1, repeatKey: 26, repeatRate: time.Hour}
			defer s.stopRepeat()
			p.client = &client{
				dispatchPending: func(uintptr) int32 { s.keyboardEvent(tc.op, tc.args); return 1 },
				flush:           func(uintptr) int32 { return 0 },
				prepareRead:     func(uintptr) int32 { return -1 },
			}
			epoch := s.repeatEpoch
			ran := false
			p.Post(func() { ran = true; s.repeatTick(epoch, time.Time{}) })
			p.iterate()
			if !ran || s.repeatKey != 0 || s.timer != nil {
				t.Fatalf("ran=%v repeatKey=%d timer=%v", ran, s.repeatKey, s.timer)
			}
			if tc.name == "release" && (len(h.keys) != 1 || h.keys[0].Down) ||
				tc.name == "leave" && (len(h.keys) != 0 || len(h.focus) != 1 || h.focus[0]) {
				t.Fatalf("keys=%+v focus=%v", h.keys, h.focus)
			}
		})
	}
}

func TestKeyTextBufferOverflowBoundaries(t *testing.T) {
	runMock := func(composed bool, firstN, secondN int32, payload string) (string, int, bool) {
		calls := 0
		reset := false
		writeResp := func(buf *byte, size uintptr, ret int32) int32 {
			calls++
			dst := unsafe.Slice(buf, int(size))
			if int(ret) > 0 && int(ret) < len(dst) && len(payload) >= int(ret) {
				copy(dst, payload[:ret])
				dst[ret] = 0
			}
			return ret
		}
		x := &xkbLibrary{
			utf8: func(_ uintptr, _ uint32, buf *byte, size uintptr) int32 {
				if composed {
					t.Fatal("composed path unexpectedly called xkb.utf8")
				}
				if calls == 0 {
					return writeResp(buf, size, firstN)
				}
				return writeResp(buf, size, secondN)
			},
			composeFeed:   func(uintptr, uint32) uint32 { return 1 },
			composeStatus: func(uintptr) uint32 { return 2 },
			composeUTF8: func(_ uintptr, buf *byte, size uintptr) int32 {
				if !composed {
					t.Fatal("direct path unexpectedly called xkb.composeUTF8")
				}
				if calls == 0 {
					return writeResp(buf, size, firstN)
				}
				return writeResp(buf, size, secondN)
			},
			composeReset: func(uintptr) { reset = true },
		}
		var composePtr uintptr
		if composed {
			composePtr = 1
		}
		s := inputSeat{input: &input{x: x}, state: 1, compose: composePtr}
		got := s.keyText(10, 'a')
		return got, calls, reset
	}

	s31 := strings.Repeat("a", 31)
	s32 := strings.Repeat("b", 32)
	s33 := strings.Repeat("c", 33)
	s80Ctrl := strings.Repeat("语", 26) + "\x01" + "z" // 26*3 + 1 + 1 = 80 bytes

	for _, composed := range []bool{false, true} {
		if got, calls, reset := runMock(composed, 31, 0, s31); got != s31 || calls != 1 || reset != composed {
			t.Fatalf("composed=%v 31B: got (%q, calls=%d, reset=%v)", composed, got, calls, reset)
		}
		if got, calls, _ := runMock(composed, 32, 32, s32); got != s32 || calls != 2 {
			t.Fatalf("composed=%v 32B: got (%q, calls=%d)", composed, got, calls)
		}
		if got, calls, _ := runMock(composed, 33, 33, s33); got != s33 || calls != 2 {
			t.Fatalf("composed=%v 33B: got (%q, calls=%d)", composed, got, calls)
		}
		wantSanitized := strings.Repeat("语", 26) + "z"
		if got, calls, _ := runMock(composed, int32(len(s80Ctrl)), int32(len(s80Ctrl)), s80Ctrl); got != wantSanitized || calls != 2 {
			t.Fatalf("composed=%v 80B ctrl: got (%q, calls=%d)", composed, got, calls)
		}
		if got, calls, _ := runMock(composed, 0, 0, ""); got != "" || calls != 1 {
			t.Fatalf("composed=%v n=0: got (%q, calls=%d)", composed, got, calls)
		}
		if got, calls, _ := runMock(composed, 40, 41, strings.Repeat("x", 41)); got != "" || calls != 2 {
			t.Fatalf("composed=%v oversized 2nd call: got (%q, calls=%d)", composed, got, calls)
		}
	}
}

type stubPlatformTray struct {
	platform.Tray
	closed int
}

func (s *stubPlatformTray) Close() { s.closed++ }

type callbackFocusHandler struct {
	inputRecorder
	onFocus func(bool)
}

func (h *callbackFocusHandler) FocusChanged(focused bool) {
	h.focus = append(h.focus, focused)
	if h.onFocus != nil {
		h.onFocus(focused)
	}
}

func TestWaylandTrayRelinkAndFanInStaleEdge(t *testing.T) {
	t1 := &waylandTray{Tray: &stubPlatformTray{}}
	t2 := &waylandTray{Tray: &stubPlatformTray{}}
	p1 := &trayPanel{window: &window{hidden: true}}
	p2 := &trayPanel{window: &window{hidden: true}}

	// Bind, duplicate idempotent bind, replace, and relink across trays.
	relinkPanel(t1, p1)
	gen1 := p1.relinkGen
	if p1.owner != t1 || t1.livePanel() != p1 || gen1 == 0 {
		t.Fatalf("initial relink failed: owner=%v live=%v gen=%d", p1.owner, t1.livePanel(), gen1)
	}
	relinkPanel(t1, p1)
	if p1.relinkGen != gen1 {
		t.Fatalf("idempotent relink bumped relinkGen from %d to %d", gen1, p1.relinkGen)
	}
	relinkPanel(t1, p2)
	if p1.owner != nil || p1.relinkGen <= gen1 || p2.owner != t1 || t1.livePanel() != p2 {
		t.Fatalf("replace relink wrong: p1.owner=%v p2.owner=%v t1.live=%v", p1.owner, p2.owner, t1.livePanel())
	}
	relinkPanel(t2, p2)
	if t1.livePanel() != nil || p2.owner != t2 || t2.livePanel() != p2 {
		t.Fatalf("relink to t2 wrong: t1.live=%v p2.owner=%v t2.live=%v", t1.livePanel(), p2.owner, t2.livePanel())
	}

	// White-box fan-in stale edge: T1.panel == P && T2.panel == P && P.owner == T2.
	t1.panel = p2
	t1.Close()
	if p2.owner != t2 || t2.livePanel() != p2 || t1.panel != nil {
		t.Fatalf("T1.Close corrupted T2 ownership: p2.owner=%v t2.live=%v t1.panel=%v", p2.owner, t2.livePanel(), t1.panel)
	}
	t2.Close()
	if p2.owner != nil || t2.panel != nil {
		t.Fatalf("T2.Close left dangling edge: p2.owner=%v t2.panel=%v", p2.owner, t2.panel)
	}

	// Stale mirror cache self-heals on livePanel() and shouldSuppressToggle treats it as hidden.
	t3 := &waylandTray{Tray: &stubPlatformTray{}, panel: p1, suppressToggleUntil: time.Now().Add(time.Second)}
	p1.hidden = false
	p1.owner = nil
	if !t3.shouldSuppressToggle(time.Now()) {
		t.Fatal("shouldSuppressToggle did not treat stale mirror edge as hidden")
	}
	if t3.panel != nil {
		t.Fatal("livePanel did not lazily clear stale mirror cache")
	}
	if t3.livePanel() != nil {
		t.Fatal("expected nil livePanel")
	}
	// window.retire() detaches panel via relinkPanel(nil, w.panel).
	t4 := &waylandTray{Tray: &stubPlatformTray{}}
	w4 := &window{p: &Platform{windows: map[uintptr]*window{}, input: &input{seats: map[uint32]*inputSeat{}}}}
	p4 := &trayPanel{window: w4}
	w4.panel = p4
	relinkPanel(t4, p4)
	w4.retire()
	if p4.owner != nil || t4.panel != nil {
		t.Fatalf("window.retire did not detach tray panel: owner=%v panel=%v", p4.owner, t4.panel)
	}
}

func TestWaylandPanelFocusLossTokenFourCasesAndTwoSeats(t *testing.T) {
	newHarness := func() (*Platform, *waylandTray, *waylandTray, *window, *trayPanel, *inputSeat, *callbackFocusHandler) {
		t1 := &waylandTray{Tray: &stubPlatformTray{}}
		t2 := &waylandTray{Tray: &stubPlatformTray{}}
		h := &callbackFocusHandler{}
		w := &window{focused: true, handler: h}
		tp := &trayPanel{window: w}
		w.panel = tp
		relinkPanel(t1, tp)
		p := &Platform{windows: map[uintptr]*window{1: w}}
		s := &inputSeat{input: &input{p: p}, focused: w}
		return p, t1, t2, w, tp, s, h
	}

	t.Run("initially-hidden-returns-zero-token", func(t *testing.T) {
		_, t1, _, w, _, s, _ := newHarness()
		w.hidden = true
		s.keyboardEvent(2, []uintptr{1, 1})
		if !t1.suppressToggleUntil.IsZero() {
			t.Fatalf("initially hidden panel armed suppression: %v", t1.suppressToggleUntil)
		}
	})

	t.Run("reentrant-close-in-focus-callback", func(t *testing.T) {
		_, t1, _, w, _, s, h := newHarness()
		h.onFocus = func(f bool) {
			if !f {
				w.hidden = true
				w.closed = true
				relinkPanel(nil, w.panel)
			}
		}
		s.keyboardEvent(2, []uintptr{1, 1})
		if !t1.suppressToggleUntil.IsZero() {
			t.Fatalf("closed panel armed suppression: %v", t1.suppressToggleUntil)
		}
	})

	t.Run("reentrant-relink-to-t2", func(t *testing.T) {
		_, t1, t2, w, tp, s, h := newHarness()
		h.onFocus = func(f bool) {
			if !f {
				w.hidden = true
				relinkPanel(t2, tp)
			}
		}
		s.keyboardEvent(2, []uintptr{1, 1})
		if !t1.suppressToggleUntil.IsZero() || !t2.suppressToggleUntil.IsZero() {
			t.Fatalf("relinked panel armed suppression: t1=%v t2=%v", t1.suppressToggleUntil, t2.suppressToggleUntil)
		}
	})

	t.Run("reentrant-detach-reattach-same-owner-aba", func(t *testing.T) {
		_, t1, _, w, tp, s, h := newHarness()
		h.onFocus = func(f bool) {
			if !f {
				w.hidden = true
				relinkPanel(nil, tp)
				relinkPanel(t1, tp)
			}
		}
		s.keyboardEvent(2, []uintptr{1, 1})
		if !t1.suppressToggleUntil.IsZero() {
			t.Fatalf("ABA relink armed suppression: %v", t1.suppressToggleUntil)
		}
	})

	t.Run("two-seats-distinct-armed-timestamps", func(t *testing.T) {
		p, t1, _, w, _, seatA, h := newHarness()
		other := &window{handler: &inputRecorder{}}
		p.windows[2] = other
		h.onFocus = func(f bool) {
			if !f {
				w.hidden = true
			}
		}
		seatB := &inputSeat{input: &input{p: p}}

		// Force identical base timestamp to verify +1ns monotonic bump on seatB.
		seatA.keyboardEvent(2, []uintptr{1, 1})
		armedA := t1.suppressToggleUntil
		if armedA.IsZero() || seatA.trayLoss.armed != armedA {
			t.Fatalf("seatA did not arm trayLoss: until=%v armed=%v", armedA, seatA.trayLoss.armed)
		}

		// Re-open panel and dismiss via seatB (even if time.Now() matches armedA - d).
		w.hidden = false
		w.focused = true
		seatB.focused = w
		t1.suppressToggleUntil = time.Now().Add(waylandSuppressToggleWindow + time.Second)
		prevB := t1.suppressToggleUntil
		seatB.keyboardEvent(2, []uintptr{2, 1})
		armedB := t1.suppressToggleUntil
		if !armedB.After(prevB) || seatB.trayLoss.armed != armedB {
			t.Fatalf("seatB arm not strictly monotonic: prev=%v armedB=%v trayLoss=%v", prevB, armedB, seatB.trayLoss.armed)
		}

		// seatA entering another window must not clear seatB's newer deadline.
		seatA.keyboardEvent(1, []uintptr{3, 2, 0})
		if t1.suppressToggleUntil != armedB {
			t.Fatalf("seatA enter cleared seatB deadline: got=%v want=%v", t1.suppressToggleUntil, armedB)
		}
		// seatB entering clears its own deadline.
		seatB.keyboardEvent(1, []uintptr{4, 2, 0})
		if !t1.suppressToggleUntil.IsZero() {
			t.Fatalf("seatB enter did not clear its own deadline: %v", t1.suppressToggleUntil)
		}
	})
}

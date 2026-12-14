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

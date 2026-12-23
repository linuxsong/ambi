//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

type xkbLibrary struct {
	lib, context, table uintptr
	contextNew          func(uint32) uintptr
	contextUnref        func(uintptr)
	keymapFromBuffer    func(uintptr, *byte, uintptr, uint32, uint32) uintptr
	keymapUnref         func(uintptr)
	stateNew            func(uintptr) uintptr
	stateUnref          func(uintptr)
	updateMask          func(uintptr, uint32, uint32, uint32, uint32, uint32, uint32) uint32
	modActive           func(uintptr, string, uint32) int32
	sym                 func(uintptr, uint32) uint32
	layout              func(uintptr, uint32) uint32
	levelSyms           func(uintptr, uint32, uint32, uint32, **uint32) int32
	utf8                func(uintptr, uint32, *byte, uintptr) int32
	utf32               func(uint32) uint32
	repeats             func(uintptr, uint32) int32
	tableNew            func(uintptr, string, uint32) uintptr
	tableUnref          func(uintptr)
	composeNew          func(uintptr, uint32) uintptr
	composeUnref        func(uintptr)
	composeFeed         func(uintptr, uint32) uint32
	composeStatus       func(uintptr) uint32
	composeUTF8         func(uintptr, *byte, uintptr) int32
	composeReset        func(uintptr)
}

func openXKB() (*xkbLibrary, error) {
	lib, err := purego.Dlopen("libxkbcommon.so.0", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("load libxkbcommon: %w", err)
	}
	x := &xkbLibrary{lib: lib}
	for _, f := range []struct {
		name string
		fn   any
	}{
		{"context_new", &x.contextNew}, {"context_unref", &x.contextUnref},
		{"keymap_new_from_buffer", &x.keymapFromBuffer}, {"keymap_unref", &x.keymapUnref},
		{"state_new", &x.stateNew}, {"state_unref", &x.stateUnref}, {"state_update_mask", &x.updateMask},
		{"state_mod_name_is_active", &x.modActive}, {"state_key_get_one_sym", &x.sym}, {"state_key_get_layout", &x.layout},
		{"keymap_key_get_syms_by_level", &x.levelSyms}, {"state_key_get_utf8", &x.utf8}, {"keysym_to_utf32", &x.utf32},
		{"keymap_key_repeats", &x.repeats}, {"compose_table_new_from_locale", &x.tableNew}, {"compose_table_unref", &x.tableUnref},
		{"compose_state_new", &x.composeNew}, {"compose_state_unref", &x.composeUnref}, {"compose_state_feed", &x.composeFeed},
		{"compose_state_get_status", &x.composeStatus}, {"compose_state_get_utf8", &x.composeUTF8}, {"compose_state_reset", &x.composeReset},
	} {
		name := "xkb_" + f.name
		symbol, err := purego.Dlsym(lib, name)
		if err != nil {
			x.close()
			return nil, fmt.Errorf("resolve %s: %w", name, err)
		}
		purego.RegisterFunc(f.fn, symbol)
	}
	x.context = x.contextNew(0)
	if x.context == 0 {
		x.close()
		return nil, fmt.Errorf("libxkbcommon: cannot create context")
	}
	locale := "C"
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if value := os.Getenv(name); value != "" {
			locale = value
			break
		}
	}
	x.table = x.tableNew(x.context, locale, 0)
	if x.table == 0 && locale != "C" {
		x.table = x.tableNew(x.context, "C", 0)
	}
	if x.table == 0 {
		x.close()
		return nil, fmt.Errorf("libxkbcommon: no compose table for %s or C", locale)
	}
	return x, nil
}

func (x *xkbLibrary) close() {
	if x == nil {
		return
	}
	if x.table != 0 {
		x.tableUnref(x.table)
		x.table = 0
	}
	if x.context != 0 {
		x.contextUnref(x.context)
		x.context = 0
	}
	if x.lib != 0 {
		purego.Dlclose(x.lib)
		x.lib = 0
	}
}

func (s *inputSeat) clearKeymap() {
	s.resetKeys()
	if s.x == nil {
		return
	}
	if s.compose != 0 {
		s.x.composeUnref(s.compose)
		s.compose = 0
	}
	if s.state != 0 {
		s.x.stateUnref(s.state)
		s.state = 0
	}
	if s.keymap != 0 {
		s.x.keymapUnref(s.keymap)
		s.keymap = 0
	}
}

func (s *inputSeat) setKeymap(format uint32, fd, size int) {
	defer unix.Close(fd)
	s.clearKeymap()
	if format != 1 || size < 2 {
		return
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Size < int64(size) {
		return
	}
	// MAP_PRIVATE is required for wl_keyboard v7 and also works on older seats.
	data, err := unix.Mmap(fd, 0, size, unix.PROT_READ, unix.MAP_PRIVATE)
	if err != nil {
		return
	}
	defer unix.Munmap(data)
	if data[size-1] != 0 {
		return
	}
	s.keymap = s.x.keymapFromBuffer(s.x.context, &data[0], uintptr(size-1), 1, 0)
	if s.keymap == 0 {
		return
	}
	s.state = s.x.stateNew(s.keymap)
	s.compose = s.x.composeNew(s.x.table, 0)
}

func (s *inputSeat) resetKeys() {
	s.stopRepeat()
	s.mods = 0
	if s.x != nil && s.compose != 0 {
		s.x.composeReset(s.compose)
	}
}

func (s *inputSeat) focus(w *window) {
	old := s.focused
	if w == old {
		return
	}
	if w != nil {
		s.trayLoss.enter()
	}
	s.focused = w
	s.resetKeys()
	if old != nil && !s.otherKeyboardFocus(old) {
		old.focused = false
		old.syncAccessibilityFocus()
		if old.panel != nil {
			wasOpen := !old.hidden
			if old.handler != nil {
				old.handler.FocusChanged(false)
			}
			if w == nil && wasOpen && old.hidden && old.panel.owner != nil {
				old.panel.armOwnerSuppress(waylandSuppressToggleWindow)
				until := &old.panel.owner.suppressToggleUntil
				s.trayLoss = trayFocusLoss{deadline: until, armed: *until}
			}
		} else if old.handler != nil {
			old.handler.FocusChanged(false)
		}
	}
	if w != nil && s.focused == w && !s.otherKeyboardFocus(w) {
		if w.handler != nil {
			w.resumeInput()
		}
		if s.focused == w {
			w.focused = true
			w.syncAccessibilityFocus()
			if w.handler != nil {
				w.handler.FocusChanged(true)
			}
		}
	}
}

func (s *inputSeat) otherKeyboardFocus(w *window) bool {
	for _, other := range s.seats {
		if other != s && other.focused == w {
			return true
		}
	}
	return false
}

func (s *inputSeat) canDeliverKey(w *window) bool {
	return w.acceptsVisibleInput() && w.handler != nil && s.state != 0 && !s.inputStopped()
}

func (s *inputSeat) keyboardEvent(op uint32, a []uintptr) {
	switch op {
	case 0: // keymap
		s.setKeymap(uint32(a[0]), int(int32(a[1])), int(uint32(a[2])))
	case 1: // enter: the keys in the array are already held; do not replay them.
		if len(a) < 2 || s.inputStopped() {
			return
		}
		w := s.p.windows[a[1]]
		if w != nil && w.closed {
			w = nil
		}
		if w != nil && !w.acceptsVisibleInput() {
			if w == s.focused {
				return
			}
			w = nil
		}
		if w != nil {
			s.recordSerial(uint32(a[0]), w)
		}
		s.focus(w)
	case 2: // leave
		if len(a) < 2 {
			return
		}
		if w := s.p.windows[a[1]]; w != nil && s.focused == w {
			s.focus(nil)
		}
	case 3: // key: the evdev offset is part of the XKB v1 keymap contract.
		if len(a) < 4 {
			return
		}
		if s.focused.acceptsVisibleInput() && !s.inputStopped() && uint32(a[3]) < 2 {
			s.recordSerial(uint32(a[0]), s.focused)
		}
		code := uint32(a[2]) + 8
		switch uint32(a[3]) {
		case 0:
			if code == s.repeatKey {
				s.stopRepeat()
			}
			s.key(code, false, false, inputTime(uint32(a[1])))
		case 1:
			if s.canDeliverKey(s.focused) && s.x.repeats(s.keymap, code) != 0 {
				s.stopRepeat()
				if s.repeatRate > 0 {
					s.repeatKey = code
					s.scheduleRepeat(s.repeatDelay)
				}
			}
			s.key(code, true, false, inputTime(uint32(a[1])))
		case 2: // wl_keyboard v10 allows compositor-driven repeat with rate zero.
			s.key(code, true, true, inputTime(uint32(a[1])))
		}
	case 4: // modifiers
		if s.state == 0 {
			return
		}
		s.x.updateMask(s.state, uint32(a[1]), uint32(a[2]), uint32(a[3]), 0, 0, uint32(a[4]))
		s.mods = 0
		for j, name := range [...]string{"Shift", "Control", "Mod1", "Mod4"} {
			if s.x.modActive(s.state, name, 1<<3) > 0 {
				s.mods |= 1 << j
			}
		}
	case 5: // repeat_info
		s.stopRepeat()
		s.repeatRate = 0
		if rate, delay := int32(a[0]), int32(a[1]); rate > 0 && delay >= 0 {
			s.repeatRate = max(time.Nanosecond, time.Second/time.Duration(rate))
			s.repeatDelay = time.Duration(delay) * time.Millisecond
		}
	}
}

func (s *inputSeat) stopRepeat() {
	s.repeatEpoch++
	s.repeatKey = 0
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
}

// One timer posts one event. Only the dispatch thread reads or changes repeat
// state, and a queued tick cannot outlive a release, focus loss or seat removal.
func (s *inputSeat) scheduleRepeat(delay time.Duration) {
	epoch := s.repeatEpoch
	s.timer = time.AfterFunc(delay, func() {
		// A client-side repeat is generated when its timer fires (D1167).
		var at time.Time
		if platform.MeasureInputTime {
			at = time.Now()
		}
		s.p.Post(func() { s.repeatTick(epoch, at) })
	})
}

func (s *inputSeat) repeatTick(epoch uint64, at time.Time) {
	if s.repeatEpoch != epoch {
		return
	}
	if !s.canDeliverKey(s.focused) {
		s.stopRepeat()
		return
	}
	s.key(s.repeatKey, true, true, at)
	if s.repeatEpoch == epoch {
		if s.canDeliverKey(s.focused) {
			s.scheduleRepeat(s.repeatRate)
		} else {
			s.stopRepeat()
		}
	}
}

func (s *inputSeat) key(code uint32, down, repeat bool, at time.Time) {
	w := s.focused
	if !s.canDeliverKey(w) {
		return
	}
	w.resumeInput()
	if s.focused != w || !s.canDeliverKey(w) {
		return
	}
	x := s.x
	effective := x.sym(s.state, code)
	base := effective
	var syms *uint32
	if x.levelSyms(s.keymap, code, x.layout(s.state, code), 0, &syms) == 1 {
		base = *syms
	}
	// The keypad follows Num Lock. Other keys use their unshifted names so
	// Shift+1 remains a shortcut on 1 even when it produces an exclamation.
	if base >= 0xff80 && base <= 0xffbd {
		base = effective
	}
	name := x.keyName(base)
	if name == "" {
		name = x.keyName(effective)
	}
	var text string
	if down {
		text = s.keyText(code, effective)
	}
	if text == "" && name == "" {
		return
	}
	mods := s.mods
	key := platform.KeyEvent{
		Key: name, Down: down, Text: text, Mods: mods, Repeat: repeat, Time: at,
		TextInputCandidate: text != "" && mods&(platform.ModCtrl|platform.ModAlt|platform.ModCmd) == 0,
	}
	used := w.handler.Key(key)
	if !used && s.focused == w && s.canDeliverKey(w) && key.TextInputCandidate {
		if platform.MeasureInputTime {
			platform.NoteInputTime(w.handler, at)
		}
		w.handler.Text(text)
		if platform.MeasureInputTime {
			platform.NoteInputTime(w.handler, time.Time{})
		}
	}
}

func (x *xkbLibrary) keyName(sym uint32) string {
	switch sym {
	case 0xff08:
		return "backspace"
	case 0xff09, 0xfe20, 0xff89:
		return "tab"
	case 0xff0d, 0xff8d:
		return "enter"
	case 0xff1b:
		return "escape"
	case 0xffff, 0xff9f:
		return "delete"
	case 0xff63, 0xff9e:
		return "insert"
	case 0xff50, 0xff95:
		return "home"
	case 0xff57, 0xff9c:
		return "end"
	case 0xff51, 0xff96:
		return "left"
	case 0xff52, 0xff97:
		return "up"
	case 0xff53, 0xff98:
		return "right"
	case 0xff54, 0xff99:
		return "down"
	case 0xff55, 0xff9a:
		return "pageup"
	case 0xff56, 0xff9b:
		return "pagedown"
	case 0xff67:
		return "menu"
	case 0x20, 0xff80:
		return "space"
	}
	if sym >= 0xffbe && sym <= 0xffc9 {
		return "f" + strconv.Itoa(int(sym-0xffbe)+1)
	}
	if r := rune(x.utf32(sym)); unicode.IsPrint(r) {
		return string(unicode.ToLower(r))
	}
	return ""
}

func (s *inputSeat) keyText(code, sym uint32) string {
	composed := false
	if s.compose != 0 && s.x.composeFeed(s.compose, sym) == 1 {
		switch s.x.composeStatus(s.compose) {
		case 1:
			return "" // composing
		case 2:
			composed = true
			defer s.x.composeReset(s.compose)
		case 3:
			s.x.composeReset(s.compose)
			return "" // cancelled sequence
		}
	}
	get := func(buf []byte) int32 {
		if composed {
			return s.x.composeUTF8(s.compose, &buf[0], uintptr(len(buf)))
		}
		return s.x.utf8(s.state, code, &buf[0], uintptr(len(buf)))
	}
	var small [32]byte
	buf := small[:]
	n := get(buf)
	if n >= int32(len(buf)) {
		buf = make([]byte, int(n)+1)
		n = get(buf)
	}
	if n <= 0 || int(n) >= len(buf) {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, string(buf[:n]))
}

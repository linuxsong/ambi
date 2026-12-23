package darwin

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestModifiersFromFlags(t *testing.T) {
	cases := []struct {
		flags uint64
		want  platform.Modifiers
	}{
		{0, 0},
		{flagShift, platform.ModShift},
		{flagControl, platform.ModCtrl},
		{flagOption, platform.ModAlt},
		{flagCommand, platform.ModCmd},
		{flagCommand | flagShift | 0x10a, platform.ModCmd | platform.ModShift}, // device bits ignored
		{flagCapsLock | flagFunction, 0},
		{flagShift | flagControl | flagOption | flagCommand, platform.ModShift | platform.ModCtrl | platform.ModAlt | platform.ModCmd},
	}
	for _, c := range cases {
		if got := modifiersFromFlags(c.flags); got != c.want {
			t.Errorf("modifiersFromFlags(%#x) = %v, want %v", c.flags, got, c.want)
		}
	}
}

func TestKeyName(t *testing.T) {
	cases := []struct {
		code       uint16
		unmodified string
		want       string
	}{
		{0, "a", "a"},
		{0, "A", "a"},  // layout reports uppercase: still normalized
		{0, "ф", "a"},  // non-ASCII layout falls back to ANSI position
		{0, "q", "q"},  // AZERTY: physical A produces q
		{18, "1", "1"}, // unshifted digit
		{18, "&", "&"}, // AZERTY digit row: layout punctuation
		{27, "-", "-"},
		{24, "=", "="},
		{41, ";", ";"},
		{50, "`", "`"},
		{36, "\r", "enter"},
		{76, "\x03", "enter"},
		{48, "\t", "tab"},
		{49, " ", "space"},
		{51, "\x7f", "backspace"},
		{117, "\uF728", "delete"},
		{53, "\x1b", "escape"},
		{123, "\uF702", "left"},
		{124, "\uF703", "right"},
		{125, "\uF701", "down"},
		{126, "\uF700", "up"},
		{115, "", "home"},
		{119, "", "end"},
		{116, "", "pageup"},
		{121, "", "pagedown"},
		{122, "", "f1"},
		{111, "", "f12"},
		{110, "", "menu"},
		{92, "9", "9"}, // keypad
		{200, "", ""},  // unknown
		{8, "", "c"},   // dead key/no output: ANSI fallback
	}
	for _, c := range cases {
		if got := keyName(c.code, c.unmodified); got != c.want {
			t.Errorf("keyName(%d, %q) = %q, want %q", c.code, c.unmodified, got, c.want)
		}
	}
}

func TestModifierKey(t *testing.T) {
	cases := []struct {
		code     uint16
		flags    uint64
		name     string
		down, ok bool
	}{
		{56, flagShift, "shift", true, true},                 // synthetic: no device bits
		{56, 0, "shift", false, true},                        // released
		{56, flagShift | 0x02 | 0x100, "shift", true, true},  // left shift down
		{56, flagShift | 0x04 | 0x100, "shift", false, true}, // left released, right held
		{60, flagShift | 0x04 | 0x100, "shift", true, true},
		{55, flagCommand | 0x08, "cmd", true, true},
		{54, flagCommand | 0x08, "cmd", false, true},
		{58, flagOption, "alt", true, true},
		{59, flagControl | 0x01, "ctrl", true, true},
		{57, flagCapsLock, "capslock", true, true},
		{57, 0, "capslock", false, true},
		{0, flagShift, "", false, false},
	}
	for _, c := range cases {
		name, down, ok := modifierKey(c.code, c.flags)
		if name != c.name || down != c.down || ok != c.ok {
			t.Errorf("modifierKey(%d, %#x) = %q,%v,%v, want %q,%v,%v", c.code, c.flags, name, down, ok, c.name, c.down, c.ok)
		}
	}
}

func TestPrintableText(t *testing.T) {
	cases := map[string]string{
		"":               "",
		"a":              "a",
		"中文":             "中文",
		"\r":             "",
		"\t":             "",
		"\x1b":           "",
		"\x7f":           "",
		"\uF702":         "",
		"a\x00b":         "ab",
		"å":              "å",
		"x\uF8FFy\u0001": "xy",
	}
	for in, want := range cases {
		if got := printableText(in); got != want {
			t.Errorf("printableText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStripNUL(t *testing.T) {
	if got := stripNUL("a\x00b\x00"); got != "ab" {
		t.Fatalf("stripNUL = %q", got)
	}
	if got := stripNUL("plain"); got != "plain" {
		t.Fatalf("stripNUL = %q", got)
	}
}

func TestParseKeyEquivalent(t *testing.T) {
	cases := []struct {
		spec string
		key  string
		mask uint64
		ok   bool
	}{
		{"mod-n", "n", flagCommand, true},
		{"cmd-n", "n", flagCommand, true},
		// AppKit ignores Shift in the mask of printable key equivalents and
		// matches the produced character: "z"+Shift would fire on plain
		// Command-Z. Shifted printable keys use the shifted character (US
		// layout, AppKit's own key-equivalent convention) without the bit.
		{"Mod-Shift-Z", "Z", flagCommand, true},
		{"mod-shift-n", "N", flagCommand, true},
		{"ctrl-shift-a", "A", flagControl, true},
		{"mod-shift-1", "!", flagCommand, true},
		{"mod-shift-/", "?", flagCommand, true},
		{"mod-shift-=", "+", flagCommand, true},
		{"mod-shift-`", "~", flagCommand, true},
		// Function keys honor the Shift bit.
		{"mod-shift-left", "\uF702", flagCommand | flagShift, true},
		{"shift-f3", "\uF706", flagShift, true},
		{"ctrl-alt-f1", "\uF704", flagControl | flagOption, true},
		{"mod-enter", "\r", flagCommand, true},
		{"mod-backspace", "\x7f", flagCommand, true},
		{"mod-shift-backspace", "\x7f", flagCommand | flagShift, true},
		{"mod-delete", "\uF728", flagCommand, true},
		{"mod-up", "\uF700", flagCommand, true},
		{"f12", "\uF70F", 0, true},
		{"mod--", "-", flagCommand, true},
		{"mod-shift--", "_", flagCommand, true},
		{"-", "-", 0, true},
		{"mod-=", "=", flagCommand, true},
		{"mod-,", ",", flagCommand, true},
		{"mod-space", " ", flagCommand, true},
		{"", "", 0, false},
		{"hyper-n", "", 0, false},
		{"mod-", "", 0, false},
		{"mod-nope", "", 0, false},
	}
	for _, c := range cases {
		key, mask, ok := parseKeyEquivalent(c.spec)
		if key != c.key || mask != c.mask || ok != c.ok {
			t.Errorf("parseKeyEquivalent(%q) = %q,%#x,%v, want %q,%#x,%v", c.spec, key, mask, ok, c.key, c.mask, c.ok)
		}
	}
}

func TestScrollDelta(t *testing.T) {
	// Trackpad: content-motion deltas in points, sign inverted so positive
	// DY reveals content further down (fingers moving up with natural
	// scrolling yields negative scrollingDeltaY).
	dx, dy := scrollDelta(3, -12.5, true)
	if dx != -3 || dy != 12.5 {
		t.Fatalf("precise: got %v,%v", dx, dy)
	}
	// Wheel: one line toward the user (scrollingDeltaY -1; a slow notch
	// reports -0.1) scrolls down by lineScrollPixels.
	dx, dy = scrollDelta(0, -1, false)
	if dx != 0 || dy != lineScrollPixels {
		t.Fatalf("lines: got %v,%v", dx, dy)
	}
	dx, dy = scrollDelta(0.5, 2, false)
	if dx != -0.5*lineScrollPixels || dy != -2*lineScrollPixels {
		t.Fatalf("lines: got %v,%v", dx, dy)
	}
}

func TestScrollPhase(t *testing.T) {
	for _, c := range []struct {
		phase, momentum uint64
		want            platform.ScrollPhase
		ok              bool
	}{
		{0, 0, platform.ScrollNoPhase, true},
		{phaseMayBegin, 0, 0, false},
		{phaseBegan, 0, platform.ScrollBegin, true},
		{phaseChanged, 0, platform.ScrollUpdate, true},
		{phaseStationary, 0, platform.ScrollUpdate, true},
		{phaseEnded, 0, platform.ScrollEnd, true},
		{phaseCancelled, 0, platform.ScrollEnd, true},
		{0, phaseBegan, platform.ScrollMomentum, true},
		{0, phaseChanged, platform.ScrollMomentum, true},
		{0, phaseEnded, platform.ScrollMomentumEnd, true},
		{0, phaseCancelled, platform.ScrollMomentumEnd, true},
		{0, phaseMayBegin, 0, false},
		{1 << 9, 0, 0, false},
	} {
		got, ok := scrollPhase(c.phase, c.momentum)
		if got != c.want || ok != c.ok {
			t.Errorf("scrollPhase(%#x, %#x) = %v, %v; want %v, %v", c.phase, c.momentum, got, ok, c.want, c.ok)
		}
	}
}

func TestMagnifyPhase(t *testing.T) {
	for _, c := range []struct {
		phase uint64
		want  platform.ScrollPhase
		ok    bool
	}{
		{0, 0, false},
		{phaseMayBegin, 0, false},
		{phaseStationary, 0, false},
		{phaseBegan, platform.ScrollBegin, true},
		{phaseChanged, platform.ScrollUpdate, true},
		{phaseEnded, platform.ScrollEnd, true},
		{phaseCancelled, platform.ScrollEnd, true},
	} {
		got, ok := magnifyPhase(c.phase)
		if got != c.want || ok != c.ok {
			t.Errorf("magnifyPhase(%#x) = %v, %v; want %v, %v", c.phase, got, ok, c.want, c.ok)
		}
	}
}

// TestGesturePairing replays AppKit scroll phases: a scroll with momentum,
// then fingers resting (MayBegin) that start a pinch, so AppKit cancels the
// scroll that never began. Each begin keeps exactly one end.
func TestGesturePairing(t *testing.T) {
	var g gesturePairing
	var got []platform.ScrollPhase
	for _, e := range [][2]uint64{
		{phaseMayBegin, 0}, {phaseBegan, 0}, {phaseChanged, 0}, {phaseEnded, 0},
		{0, phaseBegan}, {0, phaseChanged}, {0, phaseEnded},
		{phaseMayBegin, 0}, {phaseCancelled, 0}, // a pinch starts
		{phaseEnded, 0},
		{phaseBegan, 0}, {phaseCancelled, 0},
	} {
		if p, ok := scrollPhase(e[0], e[1]); ok && g.keep(p) {
			got = append(got, p)
		}
	}
	want := []platform.ScrollPhase{
		platform.ScrollBegin, platform.ScrollUpdate, platform.ScrollEnd,
		platform.ScrollMomentum, platform.ScrollMomentum, platform.ScrollMomentumEnd,
		platform.ScrollBegin, platform.ScrollEnd,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("phases = %v, want %v", got, want)
	}
}

func TestCoordinateFlips(t *testing.T) {
	if got := flipY(10, 300); got != 290 {
		t.Fatalf("flipY = %v", got)
	}
	if got := flipY(flipY(42, 300), 300); got != 42 {
		t.Fatalf("flipY is not an involution: %v", got)
	}
	r := nsRect{Origin: nsPoint{X: 5, Y: 20}, Size: nsSize{W: 100, H: 30}}
	f := flipRect(r, 200)
	if f.Origin.X != 5 || f.Origin.Y != 150 || f.Size != r.Size {
		t.Fatalf("flipRect = %+v", f)
	}
	if flipRect(f, 200) != r {
		t.Fatal("flipRect is not an involution")
	}
}

func TestCommandKey(t *testing.T) {
	const alt, cmd, ctrl, shift = platform.ModAlt, platform.ModCmd, platform.ModCtrl, platform.ModShift
	ts := time.Unix(123, 456)
	key := func(name string, mods platform.Modifiers) *platform.KeyEvent {
		return &platform.KeyEvent{Down: true, Key: name, Mods: mods}
	}
	cases := []struct {
		command string
		raw     *platform.KeyEvent
		want    platform.KeyEvent
		ok      bool
	}{
		// Without a key: the chord with the same meaning.
		{"moveWordLeft:", nil, platform.KeyEvent{Down: true, Key: "left", Mods: alt}, true},
		{"moveWordForwardAndModifySelection:", nil, platform.KeyEvent{Down: true, Key: "right", Mods: alt | shift}, true},
		{"moveToEndOfParagraph:", nil, platform.KeyEvent{Down: true, Key: "right", Mods: cmd, Command: platform.EditCommandParagraphEnd}, true},
		{"deleteWordBackward:", nil, platform.KeyEvent{Down: true, Key: "backspace", Mods: alt}, true},
		{"insertBacktab:", nil, platform.KeyEvent{Down: true, Key: "tab", Mods: shift}, true},
		{"noop:", nil, platform.KeyEvent{}, false},
		{"transpose:", nil, platform.KeyEvent{Down: true, Key: "t", Mods: ctrl, Command: platform.EditCommandTranspose}, true},
		{"yank:", nil, platform.KeyEvent{Down: true, Key: "y", Mods: ctrl, Command: platform.EditCommandYank}, true},
		{"insertNewlineIgnoringFieldEditor:", nil, platform.KeyEvent{Down: true, Key: "o", Mods: ctrl, Command: platform.EditCommandOpenLine}, true},
		{"centerSelectionInVisibleArea:", nil, platform.KeyEvent{Down: true, Key: "l", Mods: ctrl, Command: platform.EditCommandCenterSelection}, true},
		{"pageUp:", nil, platform.KeyEvent{Down: true, Key: "pageup", Command: platform.EditCommandPageUpMove}, true},
		{"pageUpAndModifySelection:", nil, platform.KeyEvent{Down: true, Key: "pageup", Mods: shift, Command: platform.EditCommandPageUpSelect}, true},
		{"pageDown:", nil, platform.KeyEvent{Down: true, Key: "pagedown", Command: platform.EditCommandPageDownMove}, true},
		{"pageDownAndModifySelection:", nil, platform.KeyEvent{Down: true, Key: "pagedown", Mods: shift, Command: platform.EditCommandPageDownSelect}, true},
		// The key as typed.
		{"insertNewline:", key("enter", shift), *key("enter", shift), true},
		{"moveWordLeft:", key("left", alt), *key("left", alt), true},
		{"moveBackward:", key("up", alt), *key("up", alt), true}, // Option-Up
		{"cancelOperation:", key("escape", 0), *key("escape", 0), true},
		{"noop:", &platform.KeyEvent{Down: true, Key: "x", Text: "x", Mods: ctrl}, platform.KeyEvent{Down: true, Key: "x", Text: "x", Mods: ctrl}, true},
		{"insertLineBreak:", key("enter", ctrl), *key("enter", ctrl), true},
		// Option-Return must stay a plain raw key event rather than Ctrl-O.
		{"insertNewlineIgnoringFieldEditor:", &platform.KeyEvent{Down: true, Key: "enter", Mods: alt, Time: ts}, platform.KeyEvent{Down: true, Key: "enter", Mods: alt, Time: ts}, true},
		{"insertNewlineIgnoringFieldEditor:", &platform.KeyEvent{Down: true, Key: "o", Text: "o", Mods: ctrl, Time: ts}, platform.KeyEvent{Down: true, Key: "o", Text: "o", Mods: ctrl, Time: ts, Command: platform.EditCommandOpenLine}, true},
		// Scroll-only page keys remain distinct from pageDown:/pageUp:.
		{"scrollPageDown:", key("pagedown", 0), *key("pagedown", 0), true},
		{"scrollPageUp:", key("pageup", 0), *key("pageup", 0), true},
		// Non-Control bindings and EditCommand selectors preserve physical Key/Mods/Text/Repeat/Time/TextInputCandidate.
		{"pageUp:", &platform.KeyEvent{Down: true, Key: "pageup", Mods: alt, Time: ts}, platform.KeyEvent{Down: true, Key: "pageup", Mods: alt, Time: ts, Command: platform.EditCommandPageUpMove}, true},
		{"pageDown:", &platform.KeyEvent{Down: true, Key: "pagedown", Mods: alt, Time: ts}, platform.KeyEvent{Down: true, Key: "pagedown", Mods: alt, Time: ts, Command: platform.EditCommandPageDownMove}, true},
		// Option+Shift+PageUp/PageDown fall back to pageUp:/pageDown: in StandardKeyBinding.dict; preserve Shift selection.
		{"pageUp:", &platform.KeyEvent{Down: true, Key: "pageup", Mods: alt | shift, Time: ts}, platform.KeyEvent{Down: true, Key: "pageup", Mods: alt | shift, Time: ts, Command: platform.EditCommandPageUpSelect}, true},
		{"pageDown:", &platform.KeyEvent{Down: true, Key: "pagedown", Mods: alt | shift, Time: ts}, platform.KeyEvent{Down: true, Key: "pagedown", Mods: alt | shift, Time: ts, Command: platform.EditCommandPageDownSelect}, true},
		{"yank:", &platform.KeyEvent{Down: true, Key: "y", Text: "y", Mods: alt, Repeat: true, TextInputCandidate: true, Time: ts}, platform.KeyEvent{Down: true, Key: "y", Text: "y", Mods: alt, Repeat: true, TextInputCandidate: true, Time: ts, Command: platform.EditCommandYank}, true},
		// Visual-line selectors remain plain ModCmd chords.
		{"moveToBeginningOfLine:", key("left", cmd), *key("left", cmd), true},
		{"moveToEndOfLine:", key("right", cmd), *key("right", cmd), true},
		{"deleteToEndOfLine:", key("delete", cmd), *key("delete", cmd), true},
		// Emacs-style Control bindings preserve raw physical metadata for EditCommand selectors and pass Time through for mapped chords.
		{"moveToBeginningOfParagraph:", &platform.KeyEvent{Down: true, Key: "a", Text: "a", Mods: ctrl, Time: ts}, platform.KeyEvent{Down: true, Key: "a", Text: "a", Mods: ctrl, Time: ts, Command: platform.EditCommandParagraphStart}, true},
		{"moveToBeginningOfParagraphAndModifySelection:", key("a", ctrl|shift), platform.KeyEvent{Down: true, Key: "a", Mods: ctrl | shift, Command: platform.EditCommandParagraphStartSelect}, true},
		{"moveToEndOfParagraphAndModifySelection:", key("e", ctrl|shift), platform.KeyEvent{Down: true, Key: "e", Mods: ctrl | shift, Command: platform.EditCommandParagraphEndSelect}, true},
		{"deleteToEndOfParagraph:", &platform.KeyEvent{Down: true, Key: "k", Text: "k", Mods: ctrl, Time: ts}, platform.KeyEvent{Down: true, Key: "k", Text: "k", Mods: ctrl, Time: ts, Command: platform.EditCommandKillToParagraphEnd}, true},
		{"moveUp:", &platform.KeyEvent{Down: true, Key: "p", Mods: ctrl, Time: ts}, platform.KeyEvent{Down: true, Key: "up", Time: ts}, true},
		{"deleteForward:", key("d", ctrl), platform.KeyEvent{Down: true, Key: "delete"}, true},
		{"deleteBackward:", &platform.KeyEvent{Down: true, Key: "h", Mods: ctrl, Repeat: true, Time: ts}, platform.KeyEvent{Down: true, Key: "backspace", Repeat: true, Time: ts}, true},
		{"moveWordBackward:", key("b", ctrl|alt), platform.KeyEvent{Down: true, Key: "left", Mods: alt}, true},
		{"moveToLeftEndOfLine:", key("left", ctrl), platform.KeyEvent{Down: true, Key: "left", Mods: cmd}, true},
		// The explicit completion trigger.
		{"complete:", &platform.KeyEvent{Down: true, Key: "escape", Mods: alt, Time: ts}, platform.KeyEvent{Down: true, Key: "space", Mods: ctrl, Time: ts}, true},
		{"complete:", key("f5", 0), platform.KeyEvent{Down: true, Key: "space", Mods: ctrl}, true},
		{"complete:", nil, platform.KeyEvent{Down: true, Key: "space", Mods: ctrl}, true},
	}
	for _, c := range cases {
		got, ok := commandKey(c.command, c.raw)
		if got != c.want || ok != c.ok {
			t.Errorf("commandKey(%q, %+v) = %+v, %v; want %+v, %v", c.command, c.raw, got, ok, c.want, c.ok)
		}
	}
}

func TestUTF16Offsets(t *testing.T) {
	const s = "a😀b\x00你\xff" // bytes: a 0, 😀 1-4, b 5, NUL 6, 你 7-9, invalid 10
	for _, c := range []struct {
		b    int
		want uint64
	}{{0, 0}, {1, 1}, {3, 1}, {5, 3}, {6, 4}, {7, 5}, {8, 5}, {10, 6}, {11, 7}, {99, 7}, {-1, 0}} {
		if got := utf16Index(s, c.b); got != c.want {
			t.Errorf("utf16Index(%d) = %d, want %d", c.b, got, c.want)
		}
	}
	for _, c := range []struct {
		u        uint64
		down, up int
	}{{0, 0, 0}, {1, 1, 1}, {2, 1, 5}, {3, 5, 5}, {4, 6, 6}, {5, 7, 7}, {6, 10, 10}, {7, 11, 11}, {99, 11, 11}} {
		if got := byteIndex(s, c.u, false); got != c.down {
			t.Errorf("byteIndex(%d, down) = %d, want %d", c.u, got, c.down)
		}
		if got := byteIndex(s, c.u, true); got != c.up {
			t.Errorf("byteIndex(%d, up) = %d, want %d", c.u, got, c.up)
		}
	}
	for _, c := range []struct {
		r          nsRange
		start, end int
		ok         bool
	}{
		{nsRange{Location: 2, Length: 1}, 1, 5, true}, // inside the pair: widened
		{nsRange{Location: 3, Length: 1}, 5, 6, true},
		{nsRange{Location: 6, Length: nsNotFound}, 10, 11, true},
		{nsRange{Location: 50, Length: 2}, 11, 11, true},
		{nsRange{Location: nsNotFound}, 0, 0, false},
		{nsRange{Location: math.MaxUint64, Length: 1}, 0, 0, false},
	} {
		start, end, ok := byteRange(s, c.r)
		if start != c.start || end != c.end || ok != c.ok {
			t.Errorf("byteRange(%+v) = %d, %d, %v; want %d, %d, %v", c.r, start, end, ok, c.start, c.end, c.ok)
		}
	}
	if r := range16(s, 7, 1); r != (nsRange{Location: 1, Length: 4}) {
		t.Errorf("range16(7, 1) = %+v", r)
	}
}

func TestFindClusterWindowBoundaries(t *testing.T) {
	longASCII := strings.Repeat("a", 500)
	longCJK := strings.Repeat("中", 300)
	flags := strings.Repeat("🇺🇸", 30)
	zalgo := "e" + strings.Repeat("\u0301", 150) + "z"

	cases := []struct {
		name      string
		s         string
		loc, len  uint64
		wantAtEnd bool
	}{
		{"empty", "", 0, 0, true},
		{"ascii mid", longASCII, 250, 5, false},
		{"cjk mid", longCJK, 150, 3, false},
		{"surrogate interior", "a😀b", 2, 2, false},
		{"zwj family", "x👨‍👩‍👧‍👦y", 2, 1, false},
		{"long regional indicators", "a" + flags + "b", 10, 4, false},
		{"long zalgo", "a" + zalgo + "b", 20, 2, false},
		{"crlf on cr", strings.Repeat("a", 200) + "\r\n" + strings.Repeat("b", 200), 200, 0, false},
		{"crlf on lf", strings.Repeat("a", 200) + "\r\n" + strings.Repeat("b", 200), 201, 0, false},
		{"nul and invalid utf8", "a\x00\xff\xfeb", 1, 3, false},
		{"exact end", "a😀b", 4, 0, true},
		{"overflow length", "a😀b", 0x8000000000000000, 0x8000000000000005, true},
		{"nsNotFound", "a😀b", nsNotFound, 1, true},
	}

	for _, tc := range cases {
		winStart, winEnd, winStart16, total16, atEnd := findClusterWindow(tc.s, tc.loc, tc.len)
		if atEnd != tc.wantAtEnd {
			t.Errorf("%s: atEnd=%v, want %v", tc.name, atEnd, tc.wantAtEnd)
			continue
		}
		if atEnd {
			if want := utf16Index(tc.s, len(tc.s)); total16 != want {
				t.Errorf("%s: total16=%d, want %d", tc.name, total16, want)
			}
			continue
		}
		if winStart < 0 || winStart >= winEnd || winEnd > len(tc.s) {
			t.Errorf("%s: invalid window [%d,%d) for len %d", tc.name, winStart, winEnd, len(tc.s))
			continue
		}
		if got := utf16Index(tc.s, winStart); winStart16 != got {
			t.Errorf("%s: winStart16=%d, want %d (winStart=%d)", tc.name, winStart16, got, winStart)
		}
		if winStart16 > tc.loc {
			t.Errorf("%s: winStart16=%d > loc=%d", tc.name, winStart16, tc.loc)
		}
		winEnd16 := winStart16 + utf16Index(tc.s[winStart:winEnd], winEnd-winStart)
		if winEnd16 <= tc.loc {
			t.Errorf("%s: winEnd16=%d <= loc=%d", tc.name, winEnd16, tc.loc)
		}
	}
}

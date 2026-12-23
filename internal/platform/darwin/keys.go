package darwin

// This file holds the pure translation helpers (key codes, modifier flags,
// menu key equivalents, text-system commands, text offsets, scroll deltas,
// coordinate flips). It carries no build constraint so its tests also run on
// non-macOS CI hosts.

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

// Cocoa geometry (CGFloat is float64 on 64-bit targets).
type nsPoint struct{ X, Y float64 }
type nsSize struct{ W, H float64 }
type nsRect struct {
	Origin nsPoint
	Size   nsSize
}

// NSRange uses NSUInteger fields.
type nsRange struct{ Location, Length uint64 }

// nsNotFound is NSNotFound (NSIntegerMax), the location of "no range".
const nsNotFound = uint64(math.MaxInt64)

// NSEventModifierFlags bits.
const (
	flagCapsLock uint64 = 1 << 16
	flagShift    uint64 = 1 << 17
	flagControl  uint64 = 1 << 18
	flagOption   uint64 = 1 << 19
	flagCommand  uint64 = 1 << 20
	flagFunction uint64 = 1 << 23
)

// lineScrollPixels converts line-based (mouse wheel) scroll deltas to logical
// pixels. It matches Chromium's pixels-per-Cocoa-tick constant.
const lineScrollPixels = 40

// modifiersFromFlags maps NSEventModifierFlags to platform modifiers.
func modifiersFromFlags(flags uint64) platform.Modifiers {
	var m platform.Modifiers
	if flags&flagShift != 0 {
		m |= platform.ModShift
	}
	if flags&flagControl != 0 {
		m |= platform.ModCtrl
	}
	if flags&flagOption != 0 {
		m |= platform.ModAlt
	}
	if flags&flagCommand != 0 {
		m |= platform.ModCmd
	}
	return m
}

// namedKeys maps layout-independent virtual key codes (Carbon kVK_*) to
// normalized key names.
var namedKeys = map[uint16]string{
	36: "enter", 76: "enter", // Return, keypad Enter
	48: "tab", 49: "space", 51: "backspace", 53: "escape", 117: "delete",
	115: "home", 119: "end", 116: "pageup", 121: "pagedown",
	123: "left", 124: "right", 125: "down", 126: "up",
	122: "f1", 120: "f2", 99: "f3", 118: "f4", 96: "f5", 97: "f6",
	98: "f7", 100: "f8", 101: "f9", 109: "f10", 103: "f11", 111: "f12",
	110: "menu", // kVK_ContextualMenu (PC keyboards)
}

// ansiKeys maps ANSI (US) key positions to their unshifted characters. It is
// the fallback when the active layout produces no ASCII character (for
// example Cyrillic), so that "mod-c" style shortcuts keep working.
var ansiKeys = map[uint16]string{
	0: "a", 1: "s", 2: "d", 3: "f", 4: "h", 5: "g", 6: "z", 7: "x", 8: "c", 9: "v",
	11: "b", 12: "q", 13: "w", 14: "e", 15: "r", 16: "y", 17: "t",
	18: "1", 19: "2", 20: "3", 21: "4", 22: "6", 23: "5", 24: "=", 25: "9", 26: "7",
	27: "-", 28: "8", 29: "0", 30: "]", 31: "o", 32: "u", 33: "[", 34: "i", 35: "p",
	37: "l", 38: "j", 39: "'", 40: "k", 41: ";", 42: "\\", 43: ",", 44: "/", 45: "n",
	46: "m", 47: ".", 50: "`",
	65: ".", 67: "*", 69: "+", 75: "/", 78: "-", 81: "=",
	82: "0", 83: "1", 84: "2", 85: "3", 86: "4", 87: "5", 88: "6", 89: "7", 91: "8", 92: "9",
}

// modifierKeys maps modifier key codes to names reported by flagsChanged,
// with the device-independent flag and the device-dependent (left/right)
// bit from IOKit's NX_DEVICE*KEYMASK.
var modifierKeys = map[uint16]struct {
	name   string
	flag   uint64
	device uint64
}{
	55: {"cmd", flagCommand, 0x08}, 54: {"cmd", flagCommand, 0x10},
	56: {"shift", flagShift, 0x02}, 60: {"shift", flagShift, 0x04},
	58: {"alt", flagOption, 0x20}, 61: {"alt", flagOption, 0x40},
	59: {"ctrl", flagControl, 0x01}, 62: {"ctrl", flagControl, 0x2000},
	57: {"capslock", flagCapsLock, 0}, 63: {"fn", flagFunction, 0},
}

// keyName returns the normalized key name for a key event. unmodified is the
// character the active layout produces for the key without any modifier
// (NSEvent charactersByApplyingModifiers:0). Named keys use the physical code;
// printable keys use the layout character when it is ASCII, falling back to
// the ANSI position. It returns "" for unknown keys.
func keyName(code uint16, unmodified string) string {
	if name, ok := namedKeys[code]; ok {
		return name
	}
	if r, size := utf8.DecodeRuneInString(unmodified); size == len(unmodified) && r > 0x20 && r < 0x7f {
		return string(unicode.ToLower(r))
	}
	return ansiKeys[code]
}

// modifierKey reports the modifier key name for a flagsChanged event and
// whether the key is now down according to the new modifier flags.
// Device-dependent bits distinguish left and right keys when present (so
// releasing one Shift while the other is held reports a release).
func modifierKey(code uint16, flags uint64) (name string, down bool, ok bool) {
	k, ok := modifierKeys[code]
	if !ok {
		return "", false, false
	}
	if k.device != 0 && flags&0xffff != 0 {
		return k.name, flags&k.device != 0, true
	}
	return k.name, flags&k.flag != 0, true
}

// printableText drops control characters, NUL and the private-use range
// AppKit uses for function keys (U+F700..U+F8FF) from typed characters.
func printableText(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0xF700 && r <= 0xF8FF) || r == utf8.RuneError {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// commandKeys maps text-system selectors from doCommandBySelector: to the
// corresponding platform key event and optional EditCommand. Visual-line
// selectors keep plain ModCmd chords; paragraph and Emacs selectors carry an
// explicit EditCommand so they never collide with visual-line or scroll-only
// PageUp/PageDown keys.
var commandKeys = func() map[string]platform.KeyEvent {
	const alt, cmd, ctrl, shift = platform.ModAlt, platform.ModCmd, platform.ModCtrl, platform.ModShift
	m := map[string]platform.KeyEvent{
		"deleteBackward:": {Key: "backspace"},
		"deleteBackwardByDecomposingPreviousCharacter:": {Key: "backspace"},
		"deleteForward:":                    {Key: "delete"},
		"deleteWordBackward:":               {Key: "backspace", Mods: alt},
		"deleteWordForward:":                {Key: "delete", Mods: alt},
		"deleteToBeginningOfLine:":          {Key: "backspace", Mods: cmd},
		"deleteToBeginningOfParagraph:":     {Key: "backspace", Mods: cmd},
		"deleteToEndOfLine:":                {Key: "delete", Mods: cmd},
		"deleteToEndOfParagraph:":           {Key: "delete", Mods: cmd, Command: platform.EditCommandKillToParagraphEnd},
		"insertNewline:":                    {Key: "enter"},
		"insertNewlineIgnoringFieldEditor:": {Key: "o", Mods: ctrl, Command: platform.EditCommandOpenLine},
		"insertTab:":                        {Key: "tab"},
		"insertBacktab:":                    {Key: "tab", Mods: shift},
		"cancelOperation:":                  {Key: "escape"},
		"yank:":                             {Key: "y", Mods: ctrl, Command: platform.EditCommandYank},
		"transpose:":                        {Key: "t", Mods: ctrl, Command: platform.EditCommandTranspose},
		"centerSelectionInVisibleArea:":     {Key: "l", Mods: ctrl, Command: platform.EditCommandCenterSelection},
		// Option-Escape and F5: the ui's explicit completion trigger.
		"complete:": {Key: "space", Mods: ctrl},
	}
	moves := []struct {
		names     []string
		key       string
		mods      platform.Modifiers
		cmd       platform.EditCommand
		selectCmd platform.EditCommand
	}{
		{names: []string{"moveLeft", "moveBackward"}, key: "left"},
		{names: []string{"moveRight", "moveForward"}, key: "right"},
		{names: []string{"moveUp"}, key: "up"},
		{names: []string{"moveDown"}, key: "down"},
		{names: []string{"moveWordLeft", "moveWordBackward"}, key: "left", mods: alt},
		{names: []string{"moveWordRight", "moveWordForward"}, key: "right", mods: alt},
		{names: []string{"moveToBeginningOfLine", "moveToLeftEndOfLine"}, key: "left", mods: cmd},
		{names: []string{"moveToEndOfLine", "moveToRightEndOfLine"}, key: "right", mods: cmd},
		{names: []string{"moveToBeginningOfParagraph"}, key: "left", mods: cmd, cmd: platform.EditCommandParagraphStart, selectCmd: platform.EditCommandParagraphStartSelect},
		{names: []string{"moveToEndOfParagraph"}, key: "right", mods: cmd, cmd: platform.EditCommandParagraphEnd, selectCmd: platform.EditCommandParagraphEndSelect},
		{names: []string{"moveToBeginningOfDocument"}, key: "up", mods: cmd},
		{names: []string{"moveToEndOfDocument"}, key: "down", mods: cmd},
		{names: []string{"pageUp"}, key: "pageup", cmd: platform.EditCommandPageUpMove, selectCmd: platform.EditCommandPageUpSelect},
		{names: []string{"pageDown"}, key: "pagedown", cmd: platform.EditCommandPageDownMove, selectCmd: platform.EditCommandPageDownSelect},
	}
	for _, mv := range moves {
		for _, name := range mv.names {
			m[name+":"] = platform.KeyEvent{Key: mv.key, Mods: mv.mods, Command: mv.cmd}
			m[name+"AndModifySelection:"] = platform.KeyEvent{Key: mv.key, Mods: mv.mods | shift, Command: mv.selectCmd}
		}
	}
	return m
}()

// commandKey returns the key-down a self-drawn field reports for a
// text-system command (doCommandBySelector:), given the key-down that
// produced it, if any (raw). Selectors carrying an explicit EditCommand
// (except insertNewlineIgnoringFieldEditor: without Control, which is
// Option-Return rather than Ctrl-O) preserve the raw physical key, modifiers,
// text, repeat and timestamp when raw is present. complete:, commands without
// a key event, and Control chords use the mapped chord. Other key-downs go to
// the ui as typed. ok is false when an unmapped command has no key event.
func commandKey(name string, raw *platform.KeyEvent) (platform.KeyEvent, bool) {
	e, mapped := commandKeys[name]
	if !mapped {
		if raw != nil {
			return *raw, true
		}
		return platform.KeyEvent{}, false
	}
	if name == "insertNewlineIgnoringFieldEditor:" && raw != nil && raw.Mods&platform.ModCtrl == 0 {
		return *raw, true
	}
	if raw != nil && e.Command != platform.EditCommandNone {
		out := *raw
		out.Down = true
		out.Command = resolveRawShiftCommand(e.Command, raw)
		return out, true
	}
	useMapped := raw == nil || name == "complete:" || raw.Mods&platform.ModCtrl != 0
	if !useMapped {
		return *raw, true
	}
	e.Down = true
	if raw != nil {
		e.Repeat = raw.Repeat
		e.Time = raw.Time
	}
	return e, true
}

// resolveRawShiftCommand promotes non-selecting page commands when AppKit falls
// back from Option+Shift+PageUp/PageDown (absent from StandardKeyBinding.dict)
// to pageUp:/pageDown: while the physical key event still carries ModShift.
func resolveRawShiftCommand(cmd platform.EditCommand, raw *platform.KeyEvent) platform.EditCommand {
	if raw.Mods&platform.ModShift == 0 {
		return cmd
	}
	switch {
	case cmd == platform.EditCommandPageUpMove && raw.Key == "pageup":
		return platform.EditCommandPageUpSelect
	case cmd == platform.EditCommandPageDownMove && raw.Key == "pagedown":
		return platform.EditCommandPageDownSelect
	default:
		return cmd
	}
}

// Self-drawn fields describe text with UTF-8 byte offsets, input methods
// with NSRange UTF-16 indexes. Both count a NUL as one character and an
// invalid UTF-8 byte as one U+FFFD (nsStringUTF16 builds NSStrings the same
// way), so the two agree on every string.

// runeLen16 is the number of UTF-16 code units of a decoded rune.
func runeLen16(r rune) int {
	if n := utf16.RuneLen(r); n > 0 {
		return n
	}
	return 1
}

// utf16Index returns the UTF-16 index of byte offset b of s, moved back to
// the start of the code point it falls in and clamped to s.
func utf16Index(s string, b int) uint64 {
	n := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if i+size > b {
			break
		}
		n += runeLen16(r)
		i += size
	}
	return uint64(n)
}

// advanceUTF16 walks s from byte 0 until reaching UTF-16 unit target.
// An index inside a surrogate pair moves to the end of the pair when roundUp
// is true, or to its start otherwise. When target reaches or exceeds the end
// of s, reachedEnd is true and u16 holds the document's total UTF-16 length.
func advanceUTF16(s string, target uint64, roundUp bool) (byteIdx int, u16 uint64, reachedEnd bool) {
	var n uint64
	for i := 0; i < len(s); {
		if n >= target {
			return i, n, false
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		w := uint64(runeLen16(r))
		if n+w > target {
			if roundUp {
				return i + size, n + w, false
			}
			return i, n, false
		}
		n += w
		i += size
	}
	return len(s), n, true
}

// byteIndex returns the byte offset of UTF-16 index u of s, clamped to s.
// An index inside a surrogate pair moves to the end of the pair with up,
// to its start otherwise.
func byteIndex(s string, u uint64, up bool) int {
	i, _, _ := advanceUTF16(s, u, up)
	return i
}

const clusterWindowRadius = 128

// isGraphemeSafeIsolator reports whether a rune lies outside every stateful
// UAX #29 and NSString composed-sequence rule (not Control/CR/LF, Prepend,
// Extend, ZWJ, SpacingMark, RI, Hangul, Extended_Pictographic, or Indic
// consonant/linker), so two adjacent isolators always form a true boundary.
func isGraphemeSafeIsolator(r rune) bool {
	return (r >= 0x20 && r <= 0x7E) || (r >= 0x4E00 && r <= 0x9FFF)
}

func findSafeWinStart(s string, startByte int) int {
	paraStart := 0
	if nl := strings.LastIndexByte(s[:startByte], '\n'); nl >= 0 {
		paraStart = nl + 1
	}
	if startByte-paraStart <= clusterWindowRadius {
		return paraStart
	}
	pos := startByte - clusterWindowRadius
	for pos > paraStart && !utf8.RuneStart(s[pos]) {
		pos--
	}
	if pos <= paraStart {
		return paraStart
	}
	rRight, _ := utf8.DecodeRuneInString(s[pos:startByte])
	for pos > paraStart {
		rLeft, sz := utf8.DecodeLastRuneInString(s[paraStart:pos])
		if isGraphemeSafeIsolator(rLeft) && isGraphemeSafeIsolator(rRight) {
			return pos
		}
		pos -= sz
		rRight = rLeft
	}
	return paraStart
}

func findSafeWinEnd(s string, winStart, rightBase int) int {
	paraEnd := len(s)
	if nl := strings.IndexByte(s[rightBase:], '\n'); nl >= 0 {
		paraEnd = rightBase + nl + 1
	}
	if paraEnd-rightBase <= clusterWindowRadius {
		return paraEnd
	}
	pos := rightBase + clusterWindowRadius
	for pos < paraEnd && !utf8.RuneStart(s[pos]) {
		pos++
	}
	if pos >= paraEnd || pos <= winStart {
		return paraEnd
	}
	rLeft, _ := utf8.DecodeLastRuneInString(s[winStart:pos])
	for pos < paraEnd {
		rRight, sz := utf8.DecodeRuneInString(s[pos:paraEnd])
		if isGraphemeSafeIsolator(rLeft) && isGraphemeSafeIsolator(rRight) {
			return pos
		}
		pos += sz
		rLeft = rRight
	}
	return paraEnd
}

// findClusterWindow returns byte bounds [winStart:winEnd] around UTF-16 range
// [loc, loc+length) whose edges sit on safe composed-sequence boundaries, along
// with winStart16 (the UTF-16 index of winStart). When loc reaches or exceeds
// the end of s, atOrBeyondEnd is true and total16 holds the UTF-16 length.
func findClusterWindow(s string, loc, length uint64) (winStart, winEnd int, winStart16, total16 uint64, atOrBeyondEnd bool) {
	startByte, startByteU16, reachedEnd := advanceUTF16(s, loc, false)
	if reachedEnd {
		return len(s), len(s), startByteU16, startByteU16, true
	}
	end16 := uint64(math.MaxUint64)
	if length <= math.MaxUint64-loc {
		end16 = loc + length
	}
	var rightBase int
	if length == 0 {
		_, sz := utf8.DecodeRuneInString(s[startByte:])
		rightBase = startByte + sz
	} else {
		rightBase = startByte
		if end16 > startByteU16 {
			rel, _, _ := advanceUTF16(s[startByte:], end16-startByteU16, true)
			rightBase = startByte + rel
		}
	}
	winStart = findSafeWinStart(s, startByte)
	winStart16 = startByteU16 - utf16Index(s[winStart:startByte], startByte-winStart)
	winEnd = findSafeWinEnd(s, winStart, rightBase)
	return winStart, winEnd, winStart16, 0, false
}

// byteRange converts an input method range of s to byte offsets, clamped
// to s and widened to whole code points. ok is false for NSNotFound.
func byteRange(s string, r nsRange) (start, end int, ok bool) {
	if r.Location >= nsNotFound {
		return 0, 0, false
	}
	end16 := r.Location + min(r.Length, nsNotFound-r.Location)
	return byteIndex(s, r.Location, false), byteIndex(s, end16, true), true
}

// range16 converts the byte offsets [start, end) of s (in either order) to
// an NSRange.
func range16(s string, start, end int) nsRange {
	a, b := utf16Index(s, min(start, end)), utf16Index(s, max(start, end))
	return nsRange{Location: a, Length: b - a}
}

// stripNUL removes NUL characters, which AppKit text fields cannot carry.
func stripNUL(s string) string {
	if strings.IndexByte(s, 0) < 0 {
		return s
	}
	return strings.ReplaceAll(s, "\x00", "")
}

// keyEquivalentKeys maps named keys to AppKit menu key-equivalent strings.
var keyEquivalentKeys = map[string]string{
	"enter": "\r", "escape": "\x1b", "tab": "\t", "space": " ",
	"backspace": "\x7f",   // Physical Backspace (⌫); matches the AppKit key event.
	"delete":    "\uF728", // NSDeleteFunctionKey (⌦)
	"up":        "\uF700", "down": "\uF701", "left": "\uF702", "right": "\uF703",
	"home": "\uF729", "end": "\uF72B", "pageup": "\uF72C", "pagedown": "\uF72D",
	"f1": "\uF704", "f2": "\uF705", "f3": "\uF706", "f4": "\uF707", "f5": "\uF708",
	"f6": "\uF709", "f7": "\uF70A", "f8": "\uF70B", "f9": "\uF70C", "f10": "\uF70D",
	"f11": "\uF70E", "f12": "\uF70F",
}

// parseKeyEquivalent converts a keystroke in ui keymap syntax ("mod-n",
// "mod-shift-z", "ctrl-alt-f1", "mod--") into an AppKit key equivalent and
// NSEventModifierFlags mask. "mod" and "cmd" mean Command on macOS.
func parseKeyEquivalent(spec string) (key string, mask uint64, ok bool) {
	spec = strings.TrimSpace(strings.ToLower(spec))
	if spec == "" {
		return "", 0, false
	}
	var keyPart string
	var mods []string
	switch {
	case spec == "-":
		keyPart = "-"
	case strings.HasSuffix(spec, "--"):
		keyPart = "-"
		if rest := strings.TrimSuffix(spec, "--"); rest != "" {
			mods = strings.Split(rest, "-")
		}
	default:
		parts := strings.Split(spec, "-")
		keyPart = parts[len(parts)-1]
		mods = parts[:len(parts)-1]
	}
	for _, m := range mods {
		switch m {
		case "mod", "cmd", "command", "super":
			mask |= flagCommand
		case "ctrl", "control":
			mask |= flagControl
		case "alt", "opt", "option":
			mask |= flagOption
		case "shift":
			mask |= flagShift
		default:
			return "", 0, false
		}
	}
	if k, found := keyEquivalentKeys[keyPart]; found {
		return k, mask, true
	}
	if r, size := utf8.DecodeRuneInString(keyPart); size == len(keyPart) && size > 0 && r > 0x20 && r != 0x7f {
		// AppKit matches printable key equivalents by the character the
		// key produces and ignores Shift in their mask: "n" with Shift
		// would fire on plain Command-N and never on Command-Shift-N. A
		// shifted printable key is therefore its shifted character, the
		// letter's capital or, for digits and punctuation, the US-layout
		// symbol (AppKit's convention for key equivalents, which it
		// localizes to other layouts itself).
		if mask&flagShift != 0 {
			if r >= 'a' && r <= 'z' {
				return strings.ToUpper(keyPart), mask &^ flagShift, true
			}
			if s, found := usShifted[keyPart]; found {
				return s, mask &^ flagShift, true
			}
		}
		return keyPart, mask, true
	}
	return "", 0, false
}

// usShifted maps unshifted digit and punctuation keys to the character
// Shift produces on the US layout.
var usShifted = map[string]string{
	"1": "!", "2": "@", "3": "#", "4": "$", "5": "%", "6": "^", "7": "&", "8": "*", "9": "(", "0": ")",
	"-": "_", "=": "+", "[": "{", "]": "}", "\\": "|", ";": ":", "'": "\"", ",": "<", ".": ">", "/": "?", "`": "~",
}

// scrollDelta converts NSEvent scrollingDeltaX/Y into platform scroll deltas.
// AppKit's deltas describe content motion (positive Y moves content down,
// revealing content above, and already honors the natural-scrolling
// preference), while platform.ScrollEvent uses positive DY to reveal content
// further down, so the sign is inverted. Line deltas become pixels.
func scrollDelta(dx, dy float64, precise bool) (float32, float32) {
	if !precise {
		dx *= lineScrollPixels
		dy *= lineScrollPixels
	}
	if math.IsNaN(dx) || math.IsInf(dx, 0) {
		dx = 0
	}
	if math.IsNaN(dy) || math.IsInf(dy, 0) {
		dy = 0
	}
	return float32(-dx), float32(-dy)
}

// NSEventPhase bits (phase and momentumPhase of scroll and gesture events).
const (
	phaseBegan      uint64 = 1 << 0
	phaseStationary uint64 = 1 << 1
	phaseChanged    uint64 = 1 << 2
	phaseEnded      uint64 = 1 << 3
	phaseCancelled  uint64 = 1 << 4
	phaseMayBegin   uint64 = 1 << 5
)

// scrollPhase maps NSEvent phase and momentumPhase to a platform phase. It
// reports false for events to drop: MayBegin (fingers resting before a
// gesture is recognized) and unknown values.
func scrollPhase(phase, momentum uint64) (platform.ScrollPhase, bool) {
	switch {
	case momentum&(phaseBegan|phaseStationary|phaseChanged) != 0:
		return platform.ScrollMomentum, true
	case momentum&(phaseEnded|phaseCancelled) != 0:
		return platform.ScrollMomentumEnd, true
	case momentum != 0:
		return 0, false
	case phase == 0:
		return platform.ScrollNoPhase, true
	case phase&phaseBegan != 0:
		return platform.ScrollBegin, true
	case phase&(phaseStationary|phaseChanged) != 0:
		return platform.ScrollUpdate, true
	case phase&(phaseEnded|phaseCancelled) != 0:
		return platform.ScrollEnd, true
	}
	return 0, false
}

// magnifyPhase maps the phase of a magnify (pinch) gesture event. Only
// Began, Changed, Ended and Cancelled are kept, as in winit and Chromium.
func magnifyPhase(phase uint64) (platform.ScrollPhase, bool) {
	switch phase {
	case phaseBegan:
		return platform.ScrollBegin, true
	case phaseChanged:
		return platform.ScrollUpdate, true
	case phaseEnded, phaseCancelled:
		return platform.ScrollEnd, true
	}
	return 0, false
}

// gesturePairing keeps the begin and end of a trackpad gesture paired.
// AppKit ends with Cancelled a MayBegin that never began, for example when
// fingers resting on the trackpad start a pinch; MayBegin is dropped
// (scrollPhase), so that end is dropped too.
type gesturePairing struct{ began bool }

// keep reports whether to deliver a gesture event of phase p (not a
// momentum phase).
func (g *gesturePairing) keep(p platform.ScrollPhase) bool {
	switch p {
	case platform.ScrollBegin:
		g.began = true
	case platform.ScrollEnd:
		if !g.began {
			return false
		}
		g.began = false
	}
	return true
}

// flipY converts a y coordinate between a top-left origin and AppKit's
// bottom-left origin within a space of the given height. It is its own
// inverse.
func flipY(y, height float64) float64 { return height - y }

// flipRect converts a rectangle between top-left and bottom-left origins
// within a space of the given height.
func flipRect(r nsRect, height float64) nsRect {
	r.Origin.Y = height - r.Origin.Y - r.Size.H
	return r
}

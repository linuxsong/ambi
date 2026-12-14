package win32

import (
	"image"
	"image/color"
	"reflect"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWindowControlStyleForBuild(t *testing.T) {
	for _, tc := range []struct {
		build uint32
		want  platform.WindowControlStyle
	}{
		{19045, platform.WindowControlStyleWindows10}, // Windows 10 22H2
		{20348, platform.WindowControlStyleWindows10}, // Windows Server 2022
		{22000, platform.WindowControlStyleWindows11},
		{26100, platform.WindowControlStyleWindows11},
	} {
		if got := windowControlStyleForBuild(tc.build); got != tc.want {
			t.Errorf("build %d: got style %d, want %d", tc.build, got, tc.want)
		}
	}
}

func TestClickCounter(t *testing.T) {
	var c clickCounter
	const maxTime, slop = 500, 4
	steps := []struct {
		b    platform.PointerButton
		t    uint32
		x, y int32
		want int
	}{
		{platform.PointerButtonPrimary, 1000, 10, 10, 1},
		{platform.PointerButtonPrimary, 1200, 12, 8, 2},         // inside the 4x4 rectangle
		{platform.PointerButtonPrimary, 1600, 12, 8, 3},         // timed from the previous press
		{platform.PointerButtonPrimary, 2200, 12, 8, 1},         // too late
		{platform.PointerButtonPrimary, 2300, 15, 8, 1},         // 3 px away: outside
		{platform.PointerButtonSecondary, 2400, 15, 8, 1},       // another button
		{platform.PointerButtonSecondary, 0xffffffff, 15, 8, 1}, // far in the future
		{platform.PointerButtonSecondary, 100, 15, 8, 2},        // the tick count wrapped
		{platform.PointerButtonBack, 200, 15, 8, 1},
		{platform.PointerButtonBack, 300, 15, 8, 2},
	}
	for i, s := range steps {
		if got := c.press(s.b, s.t, s.x, s.y, maxTime, slop, slop); got != s.want {
			t.Fatalf("step %d: clicks %d, want %d", i, got, s.want)
		}
	}
	c.reset()
	if got := c.press(platform.PointerButtonSecondary, 150, 15, 8, maxTime, slop, slop); got != 1 {
		t.Fatalf("after reset: clicks %d, want 1", got)
	}
}

func TestMouseCaptureLostCancelsOutsideWindow(t *testing.T) {
	c := mouseCapture{
		buttons:    platform.PointerButtonsPrimary | platform.PointerButtonsSecondary | platform.PointerButtonsMiddle,
		downClicks: [platform.PointerButtonCount]int{2, 1, 1, 1, 1},
		clicks:     clickCounter{valid: true},
	}
	var got []platform.PointerEvent
	c.cancel(platform.ModShift, func(e platform.PointerEvent) bool {
		if c.buttons != 0 || c.downClicks != ([platform.PointerButtonCount]int{}) || c.clicks.valid {
			t.Fatal("capture state still live during cancellation")
		}
		got = append(got, e)
		return true
	})
	c.cancel(0, func(platform.PointerEvent) bool {
		t.Fatal("duplicate cancellation")
		return false
	})
	if len(got) != 1 {
		t.Fatalf("cancelled events = %+v, want 1 whole-stream PointerCancel", got)
	}
	e := got[0]
	if e.Phase != platform.PointerCancel || !e.Primary || e.Button != platform.PointerButtonNone || e.Buttons != 0 ||
		e.X >= 0 || e.Y >= 0 || e.Clicks != 0 || e.Mods != platform.ModShift || !e.Time.IsZero() {
		t.Fatalf("unexpected cancellation: %+v", e)
	}
}

func TestMouseCaptureLostReentry(t *testing.T) {
	c := mouseCapture{buttons: platform.PointerButtonsPrimary | platform.PointerButtonsMiddle}
	idxMid, _ := platform.PointerButtonMiddle.Index()
	calls := 0
	c.cancel(0, func(e platform.PointerEvent) bool {
		calls++
		if e.Phase != platform.PointerCancel || e.Button != platform.PointerButtonNone || e.Buttons != 0 {
			t.Fatalf("unexpected cancel event: %+v", e)
		}
		c.buttons = platform.PointerButtonsMiddle
		c.downClicks[idxMid] = c.clicks.press(platform.PointerButtonMiddle, 10, 1, 1, 500, 4, 4)
		return true
	})
	if calls != 1 || c.buttons != platform.PointerButtonsMiddle || c.downClicks[idxMid] != 1 || !c.clicks.valid {
		t.Fatalf("new capture was lost: calls=%d %+v", calls, c)
	}
	c.buttons = platform.PointerButtonsPrimary | platform.PointerButtonsSecondary
	calls = 0
	c.cancel(0, func(platform.PointerEvent) bool {
		calls++
		return false // window closed
	})
	if calls != 1 || c.buttons != 0 {
		t.Fatalf("after close: calls=%d buttons=%d", calls, c.buttons)
	}
}

func TestWheelScroll(t *testing.T) {
	cases := []struct {
		delta      int16
		horizontal bool
		dx, dy     float32
	}{
		{120, false, 0, -40}, // away from the user: content further up
		{-240, false, 0, 80},
		{30, false, 0, -10},
		{120, true, 40, 0}, // tilted right
		{-120, true, -40, 0},
	}
	for _, c := range cases {
		dx, dy := wheelScroll(c.delta, c.horizontal)
		if dx != c.dx || dy != c.dy {
			t.Errorf("wheelScroll(%d, %v) = %v, %v, want %v, %v", c.delta, c.horizontal, dx, dy, c.dx, c.dy)
		}
	}
}

func TestToCRLF(t *testing.T) {
	cases := map[string]string{
		"":         "",
		"a":        "a",
		"a\nb":     "a\r\nb",
		"\n":       "\r\n",
		"a\r\nb\n": "a\r\nb\r\n",
		"a\rb":     "a\rb",
		"\n\n":     "\r\n\r\n",
		"中\n文\r\n": "中\r\n文\r\n",
	}
	for in, want := range cases {
		if got := toCRLF(in); got != want {
			t.Errorf("toCRLF(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUTF16Text(t *testing.T) {
	collect := func(units ...uint16) string {
		var u utf16Text
		var b []byte
		for _, c := range units {
			b = u.add(b, c)
		}
		return string(u.flush(b))
	}
	cases := []struct {
		units []uint16
		want  string
	}{
		{[]uint16{'a', 0x4e2d}, "a中"},
		{[]uint16{0xd83d, 0xde00}, "😀"},
		{[]uint16{0xd83d}, "\ufffd"},
		{[]uint16{0xde00, 'a'}, "\ufffda"},
		{[]uint16{0xd83d, 'a'}, "\ufffda"},
		{[]uint16{0xd83d, 0xd83d, 0xde00}, "\ufffd😀"},
	}
	for _, c := range cases {
		if got := collect(c.units...); got != c.want {
			t.Errorf("units %x: %q, want %q", c.units, got, c.want)
		}
	}
}

func TestSanitizeText(t *testing.T) {
	cases := map[string]string{
		"abc":    "abc",
		"\r":     "",
		"\x01":   "",
		"a\x08b": "ab",
		"\x1b":   "",
		"\x7f":   "",
		"é中😀":    "é中😀",
	}
	for in, want := range cases {
		if got := sanitizeText(in); got != want {
			t.Errorf("sanitizeText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNextFrameDue(t *testing.T) {
	t0 := time.Unix(100, 0)
	if got := nextFrameDue(t0, t0.Add(3*time.Millisecond)); !got.Equal(t0.Add(frameInterval)) {
		t.Errorf("late delivery moved the cadence: %v", got.Sub(t0))
	}
	idle := t0.Add(time.Second)
	if got := nextFrameDue(t0, idle); !got.Equal(idle.Add(frameInterval)) {
		t.Errorf("after idle: %v, want restart at now", got.Sub(idle))
	}
}

func TestKeyName(t *testing.T) {
	layout := map[uint32]uint32{
		0xba: ';', 0xbb: '=', 0xbc: ',', 0xc0: '`', 0xde: '\'',
		0xdb: 0x80000000 | '^', // a dead key
		0xe2: 'Ä',
	}
	toChar := func(vk uint32) uint32 { return layout[vk] }
	cases := map[uint32]string{
		'A': "a", 'Z': "z", '0': "0", '9': "9",
		vkNumpad0: "0", vkNumpad9 - 2: "7", vkAdd: "+", vkDecimal: ".", vkDivide: "/",
		vkReturn: "enter", vkBack: "backspace", vkEscape: "escape", vkTab: "tab",
		vkSpace: "space", vkPrior: "pageup", vkNext: "pagedown", vkHome: "home", vkEnd: "end",
		vkLeft: "left", vkRight: "right", vkUp: "up", vkDown: "down",
		vkInsert: "insert", vkDelete: "delete", vkApps: "menu",
		vkF1: "f1", vkF10: "f10", vkF12: "f12", vkF12 + 1: "",
		0xba: ";", 0xbb: "=", 0xbc: ",", 0xc0: "`", 0xde: "'", 0xdb: "^", 0xe2: "ä",
		vkShift: "", vkLControl: "", vkRMenu: "", vkLWin: "", vkCapital: "", vkNumLock: "",
		vkProcess: "", vkPacket: "", vkClear: "", vkPause: "",
	}
	for vk, want := range cases {
		if got := keyName(vk, toChar); got != want {
			t.Errorf("keyName(%#x) = %q, want %q", vk, got, want)
		}
	}
}

func TestModifiers(t *testing.T) {
	held := func(vks ...uint32) func(uint32) bool {
		return func(vk uint32) bool {
			for _, v := range vks {
				if v == vk {
					return true
				}
			}
			return false
		}
	}
	all := platform.ModShift | platform.ModCtrl | platform.ModAlt | platform.ModCmd
	if got := modifiers(held(vkShift, vkControl, vkMenu, vkRWin), false); got != all {
		t.Errorf("all held: %v", got)
	}
	// AltGr: synthesized left Ctrl plus right Alt.
	altGr := held(vkControl, vkLControl, vkMenu, vkRMenu)
	if got := modifiers(altGr, true); got != 0 {
		t.Errorf("AltGr: %v, want none", got)
	}
	if got := modifiers(altGr, false); got != platform.ModCtrl|platform.ModAlt {
		t.Errorf("right Alt + left Ctrl without AltGr: %v", got)
	}
	if got := modifiers(held(vkControl, vkLControl, vkRControl, vkMenu, vkRMenu), true); got != platform.ModCtrl {
		t.Errorf("AltGr + right Ctrl: %v, want Ctrl", got)
	}
}

func TestVisibleRect(t *testing.T) {
	work := rect{0, 0, 1920, 1040} // taskbar at the bottom
	cases := []struct {
		origin        point
		width, height int32
		x, y, w, h    float32
	}{
		{point{100, 100}, 800, 600, 0, 0, 400, 300},
		{point{1600, 800}, 800, 600, 0, 0, 160, 120},     // off the right and bottom
		{point{-200, -100}, 800, 600, 100, 50, 300, 250}, // off the left and top
		{point{2000, 100}, 800, 600, 0, 0, 0, 0},         // on another monitor
	}
	for _, c := range cases {
		x, y, w, h := visibleRect(c.origin, c.width, c.height, work, 2)
		if x != c.x || y != c.y || w != c.w || h != c.h {
			t.Errorf("visibleRect(%v, %dx%d) = %v %v %v %v, want %v %v %v %v",
				c.origin, c.width, c.height, x, y, w, h, c.x, c.y, c.w, c.h)
		}
	}
}

func TestFilePatterns(t *testing.T) {
	got := filePatterns([]string{".log", "txt", "..tar.gz", "", ".", "a;b", ".c\x00sv"})
	if want := []string{"*.log", "*.txt", "*.tar.gz", "*.csv"}; !reflect.DeepEqual(got, want) {
		t.Errorf("filePatterns = %q, want %q", got, want)
	}
}

func TestTruncateUTF16(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{
		{"abc", 5, "abc"},
		{"a\x00bc", 2, "ab"},
		{"a😀", 2, "a"}, // the pair is not split
		{"a😀", 3, "a😀"},
		{"😀b", 2, "😀"},
	} {
		if got := string(utf16.Decode(truncateUTF16(c.s, c.n))); got != c.want {
			t.Errorf("truncateUTF16(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
}

func TestIconBitmaps(t *testing.T) {
	if _, _, ok := iconBitmaps(nil, 16, false, false); ok {
		t.Errorf("iconBitmaps of no image succeeded")
	}
	// A 2×1 image fills the middle two rows of a 4×4 icon.
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	img.SetNRGBA(1, 0, color.NRGBA{R: 255, A: 255})
	for _, c := range []struct {
		template, light bool
		pixel           [4]byte // BGRA
	}{
		{false, false, [4]byte{0, 0, 255, 255}},
		{true, false, [4]byte{255, 255, 255, 255}},
		{true, true, [4]byte{0, 0, 0, 255}},
	} {
		bgra, mask, ok := iconBitmaps(img, 4, c.template, c.light)
		if !ok || len(bgra) != 4*4*4 || len(mask) != 2*4 {
			t.Fatalf("iconBitmaps: %d color bytes, %d mask bytes, %v", len(bgra), len(mask), ok)
		}
		for y := range 4 {
			want, wantMask := c.pixel, byte(0)
			if y == 0 || y == 3 {
				want, wantMask = [4]byte{}, 0xf0
			}
			for x := range 4 {
				if got := [4]byte(bgra[4*(4*y+x):]); got != want {
					t.Errorf("template %v, light %v: pixel (%d, %d) = %v, want %v", c.template, c.light, x, y, got, want)
				}
			}
			if mask[2*y] != wantMask || mask[2*y+1] != 0 {
				t.Errorf("mask row %d = %#x %#x, want %#x 0", y, mask[2*y], mask[2*y+1], wantMask)
			}
		}
	}
}

func TestCompositionText(t *testing.T) {
	cases := []struct {
		text      string
		cursor    int
		wantCaret int
	}{
		{"nihao", 2, 2},
		{"你好", 1, 3},
		{"a😀b", 1, 1},
		{"a😀b", 2, 1}, // inside the surrogate pair
		{"a😀b", 3, 5},
		{"你好", 2, 6},
		{"你好", -1, 6},
		{"你好", 3, 6},
	}
	for _, c := range cases {
		s, caret := compositionText(utf16.Encode([]rune(c.text)), c.cursor)
		if s != c.text || caret != c.wantCaret {
			t.Errorf("%q cursor %d: %q, %d; want %q, %d", c.text, c.cursor, s, caret, c.text, c.wantCaret)
		}
	}
}

func TestMarkedOffset(t *testing.T) {
	st := platform.TextState{Text: "ab你好c", MarkStart: 2, MarkEnd: 8}
	for _, c := range []struct{ charPos, want int }{{0, 2}, {1, 5}, {2, 8}, {9, 8}} {
		if got, ok := markedOffset(st, c.charPos); !ok || got != c.want {
			t.Errorf("charPos %d: %d, %v; want %d", c.charPos, got, ok, c.want)
		}
	}
	for _, st := range []platform.TextState{
		{Text: "abc", MarkStart: -1, MarkEnd: -1},
		{Text: "abc", MarkStart: 2, MarkEnd: 1},
		{Text: "abc", MarkStart: 1, MarkEnd: 4},
	} {
		if _, ok := markedOffset(st, 0); ok {
			t.Errorf("%+v: ok without a valid composition", st)
		}
	}
}

func TestTextSpot(t *testing.T) {
	spot := spotOf(&platform.TextInput{X: 10, Y: 20, W: 100, H: 30, CaretX: 15.2, CaretY: 22, CaretH: 16})
	if got, want := spot.caretRect(1.5), (rect{23, 33, 24, 57}); got != want {
		t.Errorf("caret at 1.5: %+v, want %+v", got, want)
	}
	if got, want := spot.fieldRect(1.5), (rect{15, 30, 165, 75}); got != want {
		t.Errorf("field at 1.5: %+v, want %+v", got, want)
	}
	spot.caretHeight = 0
	if got, want := spot.caretRect(2), (rect{20, 40, 220, 100}); got != want {
		t.Errorf("unknown caret at 2: %+v, want the field %+v", got, want)
	}
}

func TestWin32MouseCaptureChordAndSingleCancel(t *testing.T) {
	var c mouseCapture
	for _, btn := range []platform.PointerButton{
		platform.PointerButtonPrimary,
		platform.PointerButtonBack,
		platform.PointerButtonForward,
	} {
		mask, ok := btn.Mask()
		idx, okIdx := btn.Index()
		if !ok || !okIdx {
			t.Fatalf("button %d invalid", btn)
		}
		c.buttons |= mask
		c.downClicks[idx] = c.clicks.press(btn, 100, 10, 10, 500, 4, 4)
	}
	if !c.buttons.Has(platform.PointerButtonBack) || !c.buttons.Has(platform.PointerButtonForward) {
		t.Fatalf("buttons mask missing side buttons: %#x", c.buttons)
	}
	var cancelled []platform.PointerEvent
	c.cancel(platform.ModCtrl, func(e platform.PointerEvent) bool {
		cancelled = append(cancelled, e)
		return true
	})
	if len(cancelled) != 1 || cancelled[0].Phase != platform.PointerCancel ||
		cancelled[0].Button != platform.PointerButtonNone || cancelled[0].Buttons != 0 ||
		cancelled[0].Mods != platform.ModCtrl {
		t.Fatalf("cancelled chord = %+v, want single whole-stream PointerCancel", cancelled)
	}
}

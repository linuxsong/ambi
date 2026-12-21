package linuxwpe

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestMapCursorName(t *testing.T) {
	cases := []struct {
		name string
		want platform.Cursor
	}{
		{"pointer", platform.CursorPointer},
		{"hand2", platform.CursorPointer},
		{"text", platform.CursorText},
		{"vertical-text", platform.CursorText},
		{"ew-resize", platform.CursorResizeEW},
		{"col-resize", platform.CursorResizeEW},
		{"ns-resize", platform.CursorResizeNS},
		{"row-resize", platform.CursorResizeNS},
		{"grab", platform.CursorGrab},
		{"grabbing", platform.CursorGrabbing},
		{"move", platform.CursorGrabbing},
		{"default", platform.CursorDefault},
		{"auto", platform.CursorDefault},
		{"", platform.CursorDefault},
		{"unknown-shape", platform.CursorDefault},
	}
	for _, tc := range cases {
		if got := MapCursorName(tc.name); got != tc.want {
			t.Errorf("MapCursorName(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestMapModifiersAndButtons(t *testing.T) {
	if got := MapButton(platform.PointerButtonPrimary); got != wpeButtonPrimary {
		t.Fatalf("PointerButtonPrimary = %d, want %d", got, wpeButtonPrimary)
	}
	if got := MapButton(platform.PointerButtonMiddle); got != wpeButtonMiddle {
		t.Fatalf("PointerButtonMiddle = %d, want %d", got, wpeButtonMiddle)
	}
	if got := MapButton(platform.PointerButtonSecondary); got != wpeButtonSecondary {
		t.Fatalf("PointerButtonSecondary = %d, want %d", got, wpeButtonSecondary)
	}
	if got := MapButton(platform.PointerButtonBack); got != wpeButtonBack {
		t.Fatalf("PointerButtonBack = %d, want %d", got, wpeButtonBack)
	}
	if got := MapButton(platform.PointerButtonForward); got != wpeButtonForward {
		t.Fatalf("PointerButtonForward = %d, want %d", got, wpeButtonForward)
	}
	if got := MapButton(platform.PointerButtonNone); got != 0 {
		t.Fatalf("PointerButtonNone = %d, want 0", got)
	}
	mods := MapModifiers(platform.ModCtrl|platform.ModShift|platform.ModAlt|platform.ModCmd, ButtonModifierBit(platform.PointerButtonPrimary))
	want := wpeModCtrl | wpeModShift | wpeModAlt | wpeModMeta | wpeModButton1
	if mods != want {
		t.Fatalf("MapModifiers = %#x, want %#x", mods, want)
	}
	if got := ButtonModifierMask(platform.PointerButtonsPrimary | platform.PointerButtonsBack | platform.PointerButtonsForward); got != wpeModButton1 {
		t.Fatalf("ButtonModifierMask(primary|back|forward) = %#x, want %#x", got, wpeModButton1)
	}
	if got := ButtonModifierMask(platform.PointerButtonsPrimary | platform.PointerButtonsMiddle | platform.PointerButtonsSecondary); got != wpeModButton1|wpeModButton2|wpeModButton3 {
		t.Fatalf("ButtonModifierMask(all3) = %#x, want %#x", got, wpeModButton1|wpeModButton2|wpeModButton3)
	}
}

func TestScrollDeltas(t *testing.T) {
	dx, dy, precise, isStop := ScrollDeltas(platform.ScrollEvent{DX: 10, DY: 40, Phase: platform.ScrollUpdate})
	if dx != -10 || dy != -40 || !precise || isStop {
		t.Fatalf("ScrollDeltas(Update) = (%v, %v, %v, %v)", dx, dy, precise, isStop)
	}
	_, _, _, isStop = ScrollDeltas(platform.ScrollEvent{Phase: platform.ScrollEnd})
	if !isStop {
		t.Fatal("ScrollEnd must set isStop=true")
	}
	_, _, _, isStop = ScrollDeltas(platform.ScrollEvent{Phase: platform.ScrollMomentumEnd})
	if !isStop {
		t.Fatal("ScrollMomentumEnd must set isStop=true")
	}
}

func TestOriginFromURL(t *testing.T) {
	cases := []struct {
		raw, want string
	}{
		{"https://example.com/a/b", "https://example.com"},
		{"https://example.com:443/a", "https://example.com"},
		{"https://example.com:8443/a", "https://example.com:8443"},
		{"http://127.0.0.1:80/x", "http://127.0.0.1"},
		{"http://127.0.0.1:8080/x", "http://127.0.0.1:8080"},
		{"http://[::1]:9000/x", "http://[::1]:9000"},
		{"http://[::1]/x", "http://[::1]"},
		{"file:///tmp/index.html", "null"},
		{"about:blank", "null"},
		{"data:text/html,hi", "null"},
		{"", "null"},
	}
	for _, tc := range cases {
		if got := OriginFromURL(tc.raw); got != tc.want {
			t.Errorf("OriginFromURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestMapKeyToKeysym(t *testing.T) {
	cases := []struct {
		key, text string
		mods      platform.Modifiers
		wantVal   uint32
		wantCode  uint32
		wantOK    bool
	}{
		{"enter", "", 0, 0xff0d, 36, true},
		{"tab", "", 0, 0xff09, 23, true},
		{"tab", "", platform.ModShift, 0xfe20, 23, true},
		{"backspace", "", 0, 0xff08, 22, true},
		{"a", "a", 0, 'a', 38, true},
		{"a", "A", platform.ModShift, 'A', 38, true},
		{"a", "", platform.ModShift, 'A', 38, true},
		{"1", "!", platform.ModShift, '!', 10, true},
		{"1", "!", platform.ModAlt | platform.ModShift, '!', 10, true},
		{"f5", "", 0, 0xffc2, 71, true},
		{"", "é", 0, 0xe9, 0, true},
		{"", "中", 0, 0x01004e2d, 0, true},
		{"", "", 0, 0, 0, false},
	}
	for _, tc := range cases {
		kv, kc, ok := MapKeyToKeysym(tc.key, tc.text, tc.mods)
		if ok != tc.wantOK || kv != tc.wantVal || kc != tc.wantCode {
			t.Errorf("MapKeyToKeysym(%q, %q, %v) = (%#x, %d, %v), want (%#x, %d, %v)",
				tc.key, tc.text, tc.mods, kv, kc, ok, tc.wantVal, tc.wantCode, tc.wantOK)
		}
	}
}

func TestUTF8ByteToRuneOffset(t *testing.T) {
	cases := []struct {
		s       string
		byteOff int
		want    uint32
	}{
		{"", 0, 0},
		{"ni'hao", -5, 0},
		{"ni'hao", 3, 3},
		{"ni'hao", 99, 6},
		{"你好世界", 0, 0},
		{"你好世界", 3, 1},
		{"你好世界", 4, 1}, // mid-rune byte clamps down cleanly
		{"你好世界", 6, 2},
		{"你好世界", 12, 4},
		{"a中b", 4, 2},
	}
	for _, tc := range cases {
		if got := UTF8ByteToRuneOffset(tc.s, tc.byteOff); got != tc.want {
			t.Errorf("UTF8ByteToRuneOffset(%q, %d) = %d, want %d", tc.s, tc.byteOff, got, tc.want)
		}
	}
}

func TestIsPasteKey(t *testing.T) {
	if !IsPasteKey(platform.KeyEvent{Down: true, Key: "v", Mods: platform.ModCtrl}) {
		t.Error("Ctrl+V down must be detected as paste")
	}
	if !IsPasteKey(platform.KeyEvent{Down: true, Key: "V", Mods: platform.ModCtrl}) {
		t.Error("Ctrl+V (uppercase key) must be detected as paste")
	}
	if !IsPasteKey(platform.KeyEvent{Down: true, Key: "insert", Mods: platform.ModShift}) {
		t.Error("Shift+Insert down must be detected as paste")
	}
	if IsPasteKey(platform.KeyEvent{Down: false, Key: "v", Mods: platform.ModCtrl}) {
		t.Error("key release must not trigger paste sync")
	}
	if IsPasteKey(platform.KeyEvent{Down: true, Key: "v", Mods: platform.ModCtrl | platform.ModShift}) {
		t.Error("Ctrl+Shift+V must not match plain Ctrl+V")
	}
	if IsPasteKey(platform.KeyEvent{Down: true, Key: "c", Mods: platform.ModCtrl}) {
		t.Error("Ctrl+C must not match paste")
	}
}

func TestCleanMenuMnemonic(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"Copy", "Copy"},
		{"_Copy", "Copy"},
		{"Copy _Link Address", "Copy Link Address"},
		{"foo__bar", "foo_bar"},
		{"_A__B_", "A_B"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := CleanMenuMnemonic(tc.in); got != tc.want {
			t.Errorf("CleanMenuMnemonic(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

//go:build darwin && !ios && arm64

package darwin

import (
	"slices"
	"testing"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestIMECommandTabRefreshesKeyboardAccessBeforeDelivery(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	onAnyMain(t, func() {
		const name = "AmbiTestKeyboardAccess"
		cls := objc.GetClass(name)
		if cls == 0 {
			var err error
			cls, err = objc.RegisterClass(name, objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{{
				Cmd: sel("isFullKeyboardAccessEnabled"),
				Fn:  func(objc.ID, objc.SEL) bool { return false },
			}})
			if err != nil {
				t.Error(err)
				return
			}
		}
		a := &app{nsApp: send(objc.ID(cls), "new"), hasLastPref: true}
		defer send(a.nsApp, "release")
		r := &recorder{}
		w := &window{app: a, h: r, ready: true}
		var refreshedAt []int
		a.prefsChanged = func() { refreshedAt = append(refreshedAt, len(r.keys)) }
		a.lastPrefSnap.HasFullKeyboard = true
		a.lastPrefSnap.FullKeyboardAccess = true
		w.imeCommand(sel("insertNewline:"))
		w.imeCommand(sel("insertTab:"))
		a.lastPrefSnap.FullKeyboardAccess = true
		w.imeCommand(sel("insertBacktab:"))
		want := []platform.KeyEvent{
			{Down: true, Key: "enter"},
			{Down: true, Key: "tab"},
			{Down: true, Key: "tab", Mods: platform.ModShift},
		}
		if !slices.Equal(r.keys, want) || !slices.Equal(refreshedAt, []int{1, 2}) || a.lastPrefSnap.FullKeyboardAccess {
			t.Errorf("keys = %+v, refresh positions = %v, full keyboard access = %v", r.keys, refreshedAt, a.lastPrefSnap.FullKeyboardAccess)
		}
		a.lastPrefSnap.FullKeyboardAccess = true
		a.prefsChanged = func() { w.closed = true }
		w.imeCommand(sel("insertTab:"))
		if !w.closed || len(r.keys) != len(want) {
			t.Errorf("preference callback closed = %v, received %d keys", w.closed, len(r.keys))
		}
	})
}

type firstRectHandler struct{ platform.Handler }

func (firstRectHandler) TextRectRange(start, end int) (platform.Rect, int, int, bool) {
	return platform.Rect{W: 20}, start, start + len("😀"), start == len("中") && end == len("中😀\nx")
}

func TestFirstTextRectActualUTF16Range(t *testing.T) {
	box, actual, ok := firstTextRect(firstRectHandler{}, "中😀\nx", nsRange{Location: 1, Length: 4})
	if !ok || box.W != 20 || actual != (nsRange{Location: 1, Length: 2}) {
		t.Fatalf("first rect = %+v, actual = %+v, ok = %v", box, actual, ok)
	}
}

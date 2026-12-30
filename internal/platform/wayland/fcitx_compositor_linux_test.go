//go:build linux && !android && (amd64 || arm64) && ambi_wayland_test

package wayland

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/linuxsong/ambi/internal/platform"
)

type fcitxWindow struct {
	protocolIMEWindow
	keys []platform.KeyEvent
}

func (h *fcitxWindow) Key(e platform.KeyEvent) bool {
	h.keys = append(h.keys, e)
	return false
}

func TestWaylandFcitxPinyin(t *testing.T) {
	if os.Getenv("AMBI_WAYLAND_REAL_IME") != "1" {
		t.Skip("opt-in real Fcitx input method test")
	}
	swayOnly(t)
	app := protocolClient(t)
	var nextSession uint64 = 1
	h := &fcitxWindow{protocolIMEWindow: protocolIMEWindow{
		protocolWindowHandler: protocolWindowHandler{focus: make(chan bool, 16)},
		record:                imeRecorder{session: nextSession, id: "first", doc: platform.TextState{MarkStart: -1, MarkEnd: -1}},
	}}
	field := &platform.TextInput{Session: nextSession, ID: "first", CaretX: 80, CaretY: 90, CaretH: 21}
	if err := protocolCall(t, app, func() error {
		w, err := app.NewWindow(platform.WindowOptions{Title: "Real Fcitx test", Width: 320, Height: 200, Resizable: true}, h)
		if err == nil {
			h.window = w.(*window)
			h.window.SetTextInput(field)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	assertProtocolFocus(t, &h.protocolWindowHandler, true)
	awaitClient(t, app, "text input did not enter the real IME window", func() bool {
		for _, seat := range app.input.seats {
			if seat.textWindow == h.window && seat.field == "first" {
				return true
			}
		}
		return false
	})

	remote := func(t *testing.T, args ...string) {
		t.Helper()
		command := exec.Command("fcitx5-remote", args...)
		if os.Geteuid() == 0 {
			command = exec.Command("runuser", append([]string{"-u", "nobody", "--", "fcitx5-remote"}, args...)...)
		}
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("fcitx5-remote %v: %v (%s)", args, err, out)
		}
	}
	typeKeys := func(t *testing.T, args ...string) {
		t.Helper()
		if out, err := exec.Command("wtype", args...).CombinedOutput(); err != nil {
			t.Fatalf("wtype %v: %v (%s)", args, err, out)
		}
	}
	setField := func(t *testing.T, id string, multiline, secure bool) {
		protocolCall(t, app, func() bool {
			h.window.SetTextInput(nil)
			var sess uint64
			if !secure {
				nextSession++
				sess = nextSession
			}
			h.record = imeRecorder{session: sess, id: id, doc: platform.TextState{MarkStart: -1, MarkEnd: -1}}
			h.keys = nil
			h.window.SetTextInput(&platform.TextInput{Session: sess, ID: id, Multiline: multiline, Secure: secure, CaretX: 80, CaretY: 90, CaretH: 21})
			return true
		})
	}
	preedit := func(t *testing.T) {
		t.Helper()
		awaitClient(t, app, "Fcitx did not send preedit", func() bool {
			return slices.ContainsFunc(h.record.events, func(s string) bool {
				return strings.HasPrefix(s, "preedit ") && !strings.HasPrefix(s, `preedit ""`)
			})
		})
	}
	result := func(t *testing.T) string {
		return protocolCall(t, app, func() string { return h.record.doc.Text })
	}
	waitResult := func(t *testing.T, description string, predicate func(string) bool) {
		t.Helper()
		awaitClient(t, app, description, func() bool { return predicate(h.record.doc.Text) })
	}
	oneHan := func(s string) bool {
		runes := []rune(s)
		return len(runes) == 1 && unicode.Is(unicode.Han, runes[0])
	}
	startPinyin := func(t *testing.T) {
		remote(t, "-o")
		remote(t, "-s", "pinyin")
	}

	t.Run("space and ordered commits", func(t *testing.T) {
		startPinyin(t)
		typeKeys(t, "ni")
		preedit(t)
		typeKeys(t, "-k", "space")
		waitResult(t, "space did not commit 你", func(s string) bool { return s == "你" })
		typeKeys(t, "hao", "-k", "space")
		waitResult(t, "ordered commits did not produce 你好", func(s string) bool { return s == "你好" })
	})
	t.Run("number", func(t *testing.T) {
		setField(t, "number", false, false)
		startPinyin(t)
		typeKeys(t, "ni", "-s", "75", "-k", "1")
		preedit(t)
		waitResult(t, "number did not select a Han candidate", oneHan)
	})
	t.Run("escape", func(t *testing.T) {
		setField(t, "escape", false, false)
		startPinyin(t)
		old := result(t)
		count := protocolCall(t, app, func() int { return len(h.record.events) })
		typeKeys(t, "hao", "-s", "75", "-k", "Escape")
		preedit(t)
		awaitClient(t, app, "Escape did not clear preedit", func() bool {
			return len(h.record.events) > count && strings.HasPrefix(h.record.events[len(h.record.events)-1], `preedit ""`)
		})
		if result(t) != old {
			t.Fatalf("Escape changed the committed document: %q", result(t))
		}
	})
	t.Run("ascii and rapid input", func(t *testing.T) {
		setField(t, "ascii", false, false)
		startPinyin(t)
		typeKeys(t, "ni", "-k", "space")
		waitResult(t, "Pinyin did not commit before ASCII", oneHan)
		old := result(t)
		remote(t, "-c")
		typeKeys(t, "abcdefghijklmnopqrstuvwxyz")
		waitResult(t, "ASCII was lost or repeated", func(s string) bool { return s == old+"abcdefghijklmnopqrstuvwxyz" })
	})
	t.Run("field switch discards composition", func(t *testing.T) {
		setField(t, "old", false, false)
		startPinyin(t)
		typeKeys(t, "ni")
		preedit(t)
		setField(t, "new", false, false)
		remote(t, "-c")
		typeKeys(t, "fresh")
		waitResult(t, "a pending composition crossed the field switch", func(s string) bool { return s == "fresh" })
	})
	t.Run("DirectSessionSwitchNoNil", func(t *testing.T) {
		setField(t, "direct-a", false, false)
		startPinyin(t)
		typeKeys(t, "ni")
		preedit(t)
		// Switch directly from non-zero Session A to non-zero Session B without
		// an intermediate SetTextInput(nil) (D4679 FIFO disable+commit -> enable+commit).
		protocolCall(t, app, func() bool {
			nextSession++
			sess := nextSession
			h.record = imeRecorder{session: sess, id: "direct-b", doc: platform.TextState{MarkStart: -1, MarkEnd: -1}}
			h.keys = nil
			h.window.SetTextInput(&platform.TextInput{Session: sess, ID: "direct-b", CaretX: 80, CaretY: 90, CaretH: 21})
			return true
		})
		startPinyin(t)
		typeKeys(t, "hao")
		preedit(t)
		typeKeys(t, "-k", "space")
		waitResult(t, "direct Session A->B switch did not commit 好", func(s string) bool { return s == "好" })
	})
	t.Run("multiline enter and secure direct input", func(t *testing.T) {
		setField(t, "lines", true, false)
		startPinyin(t)
		typeKeys(t, "ni", "-s", "75", "-k", "Return")
		preedit(t)
		waitResult(t, "Return did not confirm composing Latin text", func(s string) bool { return s != "" && !strings.ContainsAny(s, "\n\r") })
		if enter := protocolCall(t, app, func() bool {
			return slices.ContainsFunc(h.keys, func(e platform.KeyEvent) bool { return e.Key == "enter" && e.Down })
		}); enter {
			t.Fatal("the confirming Enter also reached the text field")
		}
		setField(t, "secure", false, true)
		typeKeys(t, "ni123")
		waitResult(t, "secure field did not receive keyboard layout text", func(s string) bool { return s == "ni123" })
		if events := protocolCall(t, app, func() []string { return slices.Clone(h.record.events) }); slices.ContainsFunc(events, func(s string) bool {
			return strings.HasPrefix(s, "preedit ")
		}) {
			t.Fatal("secure field received an input-method preedit")
		}
	})
	t.Log("real Fcitx input finished", time.Now().Format(time.RFC3339))
}

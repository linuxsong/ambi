//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type commitRecorder struct {
	platform.Handler
	focus     string
	activeKey uint64
	useKey    bool
	text      string
	preedits  int
	commits   []platform.IMECommitEvent
}

func (h *commitRecorder) TextInputFocused(id string) bool { return id == h.focus }
func (h *commitRecorder) TextInputSessionActive(key uint64) bool {
	if !h.useKey {
		return true
	}
	return key == h.activeKey
}
func (h *commitRecorder) Preedit(platform.PreeditEvent) { h.preedits++ }
func (h *commitRecorder) IMECommit(e platform.IMECommitEvent) {
	h.commits = append(h.commits, e)
	h.text += e.Text
}
func (h *commitRecorder) Text(s string) { h.text += s }

func TestIMCommitDrainsOldField(t *testing.T) {
	lookups := 0
	p := &plat{scale: 1, x: &xlibAPI{
		utf8LookupString: func(_ uintptr, _ *xEvent, buf *byte, _ int32, _ *uint64, status *int32) int32 {
			lookups++
			*buf, *status = 'x', lookupChars
			return 1
		},
		mbResetIC:    func(uintptr) unsafe.Pointer { return nil },
		eventsQueued: func(uintptr, int32) int32 { return 1 },
	}}
	h := &commitRecorder{focus: "b"}
	w := &window{p: p, h: h, ic: 1, icFocused: true, focused: true, textActive: true, textID: "a"}
	w.keyPress(&xEvent{}) // Focus moved before the frame.
	w.SetTextInput(&platform.TextInput{ID: "b"})
	w.keyPress(&xEvent{}) // Waiting for reset.
	w.syncIM()
	w.keyPress(&xEvent{}) // Queued by reset.
	if h.text != "" || lookups != 3 {
		t.Fatalf("old commits delivered %q after %d lookups", h.text, lookups)
	}
	w.syncIM()
	w.preedit = []rune("old")
	w.preeditDirty = true
	w.keyPress(&xEvent{})
	if h.text != "x" || h.preedits != 0 || len(h.commits) != 1 || len(w.preedit) != 0 {
		t.Fatalf("atomic commit mismatch: text=%q preedits=%d commits=%+v remPreedit=%q", h.text, h.preedits, h.commits, string(w.preedit))
	}
}

func TestX11AnonymousFieldKeyAndResetSeq(t *testing.T) {
	resets := 0
	p := &plat{scale: 1, x: &xlibAPI{
		utf8LookupString: func(_ uintptr, _ *xEvent, buf *byte, _ int32, _ *uint64, status *int32) int32 {
			*buf, *status = 'y', lookupChars
			return 1
		},
		mbResetIC: func(uintptr) unsafe.Pointer {
			resets++
			return nil
		},
		eventsQueued: func(uintptr, int32) int32 { return 0 },
	}}
	h := &commitRecorder{useKey: true, activeKey: 7}
	w := &window{p: p, h: h, ic: 1, icFocused: true, focused: true}
	w.SetTextInput(&platform.TextInput{FieldKey: 7, ID: ""})
	w.syncIM()
	if resets != 1 {
		t.Fatalf("initial field resets = %d, want 1", resets)
	}
	// Selection-only update must not trigger blocking XmbResetIC.
	w.SetTextInput(&platform.TextInput{FieldKey: 7, ID: "", SelStart: 1, SelEnd: 3})
	w.syncIM()
	if resets != 1 {
		t.Fatalf("selection-only update triggered XmbResetIC: resets=%d", resets)
	}
	// Explicit CompositionResetSeq increment triggers XmbResetIC.
	w.SetTextInput(&platform.TextInput{FieldKey: 7, ID: "", CompositionResetSeq: 1})
	w.syncIM()
	if resets != 2 {
		t.Fatalf("CompositionResetSeq bump did not trigger XmbResetIC: resets=%d", resets)
	}
	// TextInputSessionHandler gates XIM commit by FieldKey.
	w.keyPress(&xEvent{})
	if h.text != "y" || len(h.commits) != 1 {
		t.Fatalf("active FieldKey commit failed: text=%q commits=%+v", h.text, h.commits)
	}
	h.activeKey = 8
	w.keyPress(&xEvent{})
	if len(h.commits) != 1 {
		t.Fatalf("inactive FieldKey leaked commit: %+v", h.commits)
	}
}

func TestX11TrayPanelOcclusionWake(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		hidden, closed, wake bool
	}{
		{name: "visible", wake: true},
		{name: "hidden", hidden: true},
		{name: "closed", closed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &window{hidden: tc.hidden, closed: tc.closed}
			w.panel = &trayPanel{window: w}
			w.occlusion.wmHidden = true
			wasOccluded := w.Occluded()
			w.occlusion.wmHidden = false
			w.noteOcclusionTransition(wasOccluded)
			if w.frameRequested != tc.wake {
				t.Fatalf("frameRequested = %v, want %v", w.frameRequested, tc.wake)
			}
			w.frameRequested = false
			w.noteOcclusionTransition(w.Occluded())
			if w.frameRequested {
				t.Fatal("duplicate visibility notification requested another frame")
			}
		})
	}
}

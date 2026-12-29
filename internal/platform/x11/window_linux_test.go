//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type commitRecorder struct {
	platform.Handler
	text       string
	preedits   int
	preeditLog []platform.PreeditEvent
	commits    []platform.IMECommitEvent
}

func (h *commitRecorder) Preedit(ev platform.PreeditEvent) {
	h.preedits++
	h.preeditLog = append(h.preeditLog, ev)
}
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
	h := &commitRecorder{}
	w := &window{p: p, h: h, ic: 1, icFocused: true, focused: true, textActive: true, textSession: 1, textID: "a"}
	w.SetTextInput(&platform.TextInput{Session: 2, ID: "b"})
	w.keyPress(&xEvent{}) // Waiting for reset.
	w.syncIM()
	w.keyPress(&xEvent{}) // Queued by reset.
	if h.text != "" || lookups != 2 {
		t.Fatalf("old commits delivered %q after %d lookups", h.text, lookups)
	}
	w.syncIM()
	w.preedit = []rune("old")
	w.preeditDirty = true
	w.keyPress(&xEvent{})
	if h.text != "x" || h.preedits != 0 || len(h.commits) != 1 || h.commits[0].Session != 2 || !h.commits[0].FromComposition || len(w.preedit) != 0 {
		t.Fatalf("atomic commit mismatch: text=%q preedits=%d commits=%+v remPreedit=%q", h.text, h.preedits, h.commits, string(w.preedit))
	}
}

func TestX11SessionSemanticsAndResetWindow(t *testing.T) {
	resets := 0
	raw := []byte("旧\x00")
	draw := &ximPreeditDraw{
		caret: 1,
		text:  &ximText{length: 1, str: unsafe.Pointer(&raw[0])},
	}
	var w *window
	p := &plat{scale: 1, x: &xlibAPI{
		utf8LookupString: func(_ uintptr, _ *xEvent, buf *byte, _ int32, _ *uint64, status *int32) int32 {
			*buf, *status = 'y', lookupChars
			return 1
		},
		mbResetIC: func(uintptr) unsafe.Pointer {
			resets++
			w.drawPreedit(draw)
			w.ximPreeditReset()
			return nil
		},
		eventsQueued: func(uintptr, int32) int32 { return 0 },
	}}
	h := &commitRecorder{}
	w = &window{p: p, h: h, ic: 1, icFocused: true, focused: true}
	p.order = []*window{w}

	// Session == 0 with non-empty ID must not activate IME (D4676).
	w.SetTextInput(&platform.TextInput{Session: 0, ID: "named-only"})
	if w.textActive || w.textSession != 0 || resets != 0 {
		t.Fatalf("Session==0 activated IME: active=%v sess=%d resets=%d", w.textActive, w.textSession, resets)
	}

	// Non-zero anonymous Session activates and triggers initial reset.
	w.SetTextInput(&platform.TextInput{Session: 7, ID: ""})
	w.syncIM()
	if resets != 1 {
		t.Fatalf("initial session resets = %d, want 1", resets)
	}
	// Selection-only update or AX ID update within same Session does not trigger blocking XmbResetIC.
	w.SetTextInput(&platform.TextInput{Session: 7, ID: "ax-7", SelStart: 1, SelEnd: 3})
	w.syncIM()
	if resets != 1 || w.textID != "ax-7" {
		t.Fatalf("same-session update triggered XmbResetIC or dropped ID: resets=%d id=%q", resets, w.textID)
	}

	// Switching Session silently retires preedit without Preedit({}) echo and ignores XIM callbacks during reset.
	w.preedit = []rune("拼")
	w.preeditCaret = 1
	w.preeditDirty = true
	w.SetTextInput(&platform.TextInput{Session: 8, ID: ""})
	w.drawPreedit(draw)
	w.ximPreeditReset()
	p.deliverPreedit()
	w.syncIM()
	if resets != 2 || h.preedits != 0 || len(w.preedit) != 0 {
		t.Fatalf("session switch leaked preedit: resets=%d preedits=%d rem=%q", resets, h.preedits, string(w.preedit))
	}

	// Active Session delivers IMECommit carrying Session=8.
	w.keyPress(&xEvent{})
	if h.text != "y" || len(h.commits) != 1 || h.commits[0].Session != 8 || !h.commits[0].FromComposition {
		t.Fatalf("active Session commit failed: text=%q commits=%+v", h.text, h.commits)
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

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

type preeditEnvelopeHandler struct {
	platform.Handler
	events    []platform.PreeditEvent
	onPreedit func(platform.PreeditEvent)
}

func (h *preeditEnvelopeHandler) Preedit(ev platform.PreeditEvent) {
	h.events = append(h.events, ev)
	if h.onPreedit != nil {
		h.onPreedit(ev)
	}
}

func TestX11ActiveOpEnvelopeAndConsumeBeforeDeliver(t *testing.T) {
	rawA := []byte("拼\x00")
	drawA := &ximPreeditDraw{
		caret: 1,
		text:  &ximText{length: 1, str: unsafe.Pointer(&rawA[0])},
	}
	rawB := []byte("音\x00")
	drawB := &ximPreeditDraw{
		caret: 1,
		text:  &ximText{length: 1, str: unsafe.Pointer(&rawB[0])},
	}

	var onFilter func()
	p := &plat{
		scale:   1,
		windows: make(map[uint64]*window),
		x: &xlibAPI{
			filterEvent: func(*xEvent, uint64) int32 {
				if onFilter != nil {
					onFilter()
				}
				return 1
			},
			unsetICFocus: func(uintptr) {},
			setICFocus:   func(uintptr) {},
			destroyIC:    func(uintptr) {},
			eventsQueued: func(uintptr, int32) int32 { return 0 },
		},
	}
	h := &preeditEnvelopeHandler{}
	w := &window{p: p, h: h, id: 100, ic: 1, icFocused: true, focused: true}
	p.windows[w.id] = w
	p.order = []*window{w}
	w.SetTextInput(&platform.TextInput{Session: 10})
	w.resetPending = false

	// 1. Empty activeOp stack fails closed (never falls back to mutable w.textSession, P0-3).
	w.drawPreedit(drawA)
	w.movePreeditCaret(&ximPreeditCaret{direction: ximForwardChar})
	w.ximPreeditReset()
	if w.preeditDirty || len(w.preedit) != 0 {
		t.Fatalf("empty activeOp stack accepted XIM callback: dirty=%v preedit=%q", w.preeditDirty, string(w.preedit))
	}

	// 2. XFilterEvent pushes live envelope; deliverPreedit consumes dirty state before
	//    invoking Handler.Preedit so reentrant SetTextInput is never clobbered.
	var ev xEvent
	ev.any().Type = evKeyPress
	ev.any().Window = w.id
	onFilter = func() {
		w.drawPreedit(drawA)
	}
	var sawConsumed bool
	h.onPreedit = func(pe platform.PreeditEvent) {
		sawConsumed = !w.preeditDirty && w.preeditSession == 0 && w.preeditRev == 0
		w.SetTextInput(&platform.TextInput{Session: 11})
		w.resetPending = false
	}
	p.dispatch(&ev)
	h.onPreedit = nil
	if !sawConsumed || len(h.events) != 1 || h.events[0].Session != 10 || h.events[0].Text != "拼" || w.textSession != 11 {
		t.Fatalf("XFilterEvent deliverPreedit mismatch: consumed=%v events=%+v sess=%d", sawConsumed, h.events, w.textSession)
	}

	// 3. Envelope captured for Session 11 is rejected if SetTextInput switches to Session 12
	//    inside the same XFilterEvent before deliverPreedit runs.
	h.events = nil
	onFilter = func() {
		w.drawPreedit(drawB)
		w.SetTextInput(&platform.TextInput{Session: 12})
		w.resetPending = false
	}
	p.dispatch(&ev)
	if len(h.events) != 0 || w.preeditDirty || w.preeditSession != 0 || w.textSession != 12 {
		t.Fatalf("stale envelope leaked across session switch in XFilterEvent: events=%+v dirty=%v preSess=%d sess=%d",
			h.events, w.preeditDirty, w.preeditSession, w.textSession)
	}

	// 4. Muted XIC operations (unsetICFocus, destroyIC) reject synchronous XIM callbacks.
	p.x.unsetICFocus = func(uintptr) { w.drawPreedit(drawA) }
	w.focused = false
	w.applyICFocus()
	p.deliverPreedit()
	if len(h.events) != 0 || w.preeditDirty {
		t.Fatalf("muted unsetICFocus accepted XIM draw: events=%+v dirty=%v", h.events, w.preeditDirty)
	}
	p.x.destroyIC = func(uintptr) { w.drawPreedit(drawA) }
	w.destroyIC()
	p.deliverPreedit()
	if len(h.events) != 0 || w.preeditDirty {
		t.Fatalf("muted destroyIC accepted XIM draw: events=%+v dirty=%v", h.events, w.preeditDirty)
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

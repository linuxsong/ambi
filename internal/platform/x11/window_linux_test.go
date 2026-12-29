//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type commitRecorder struct {
	platform.Handler
	focus           string
	activeKey       uint64
	useKey          bool
	onSessionActive func(uint64) bool
	text            string
	preedits        int
	commits         []platform.IMECommitEvent
}

func (h *commitRecorder) TextInputFocused(id string) bool { return id == h.focus }
func (h *commitRecorder) TextInputSessionActive(key uint64) bool {
	if h.onSessionActive != nil {
		return h.onSessionActive(key)
	}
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
	// Explicit CompositionResetSeq increment triggers XmbResetIC and clears
	// local preedit silently without echoing Preedit("") back to Handler (P1-2).
	w.preedit = []rune("拼")
	w.preeditCaret = 1
	w.preeditDirty = true
	p.order = []*window{w}
	w.SetTextInput(&platform.TextInput{FieldKey: 7, ID: "", CompositionResetSeq: 1})
	p.deliverPreedit()
	w.syncIM()
	if resets != 2 || h.preedits != 0 || len(w.preedit) != 0 {
		t.Fatalf("CompositionResetSeq bump failed: resets=%d preedits=%d rem=%q", resets, h.preedits, string(w.preedit))
	}
	// TextInputSessionHandler gates XIM commit and non-empty preedit by FieldKey (P2-4).
	w.keyPress(&xEvent{})
	if h.text != "y" || len(h.commits) != 1 {
		t.Fatalf("active FieldKey commit failed: text=%q commits=%+v", h.text, h.commits)
	}
	h.activeKey = 8
	w.keyPress(&xEvent{})
	w.setPreedit([]rune("迟"), 1)
	p.deliverPreedit()
	if len(h.commits) != 1 || h.preedits != 0 || len(w.preedit) != 0 {
		t.Fatalf("inactive FieldKey leaked commit or preedit: commits=%+v preedits=%d rem=%q", h.commits, h.preedits, string(w.preedit))
	}
}

func TestX11ResetWindowIgnoresXIMPreeditAndCrossSessionSilent(t *testing.T) {
	raw := []byte("旧\x00")
	draw := &ximPreeditDraw{
		caret: 1,
		text:  &ximText{length: 1, str: unsafe.Pointer(&raw[0])},
	}

	// 1. During resetPending, XIM drawPreedit followed by preeditDone (ximPreeditReset)
	//    must be ignored so deliverPreedit emits 0 Preedit events (P1-5).
	var w *window
	p := &plat{scale: 1, x: &xlibAPI{
		mbResetIC: func(uintptr) unsafe.Pointer {
			// Synchronous XIM callbacks inside XmbResetIC must also be ignored.
			w.drawPreedit(draw)
			w.ximPreeditReset()
			return nil
		},
		eventsQueued: func(uintptr, int32) int32 { return 1 },
	}}
	h := &commitRecorder{useKey: true, activeKey: 7}
	w = &window{p: p, h: h, ic: 1, icFocused: true, focused: true}
	p.order = []*window{w}
	w.SetTextInput(&platform.TextInput{FieldKey: 7})
	w.syncIM()
	w.syncIM() // Clear resetDraining from initial enable.

	w.SetTextInput(&platform.TextInput{FieldKey: 7, CompositionResetSeq: 1})
	if !w.resetPending {
		t.Fatal("CompositionResetSeq did not set resetPending")
	}
	w.drawPreedit(draw)
	w.ximPreeditReset()
	p.deliverPreedit()
	if h.preedits != 0 || len(w.preedit) != 0 {
		t.Fatalf("resetPending leaked XIM preedit: preedits=%d rem=%q", h.preedits, string(w.preedit))
	}

	// 2. mbResetIC synchronous callbacks + resetDraining window also ignore XIM preedit callbacks.
	w.syncIM()
	if !w.resetDraining {
		t.Fatal("syncIM with queued events did not enter resetDraining")
	}
	w.drawPreedit(draw)
	w.ximPreeditReset()
	p.deliverPreedit()
	if h.preedits != 0 || len(w.preedit) != 0 {
		t.Fatalf("mbResetIC/resetDraining leaked XIM preedit: preedits=%d rem=%q", h.preedits, string(w.preedit))
	}

	// 3. Cross-session SetTextInput with TextInputSessionActive(prev)==false drops silently (P1-5).
	w.syncIM() // Exit resetDraining.
	w.preedit = []rune("拼")
	w.preeditCaret = 1
	w.preeditDirty = false
	h.activeKey = 8 // Previous FieldKey 7 is already inactive in UI.
	w.SetTextInput(&platform.TextInput{FieldKey: 8})
	p.deliverPreedit()
	if h.preedits != 0 || len(w.preedit) != 0 || w.textFieldKey != 8 {
		t.Fatalf("inactive cross-session SetTextInput echoed Preedit: preedits=%d rem=%q key=%d",
			h.preedits, string(w.preedit), w.textFieldKey)
	}
}

func TestX11R3CheckSessionReentrancyAndXIMEmptyPreeditEcho(t *testing.T) {
	p := &plat{scale: 1, x: &xlibAPI{
		utf8LookupString: func(_ uintptr, _ *xEvent, buf *byte, _ int32, _ *uint64, status *int32) int32 {
			*buf, *status = 'z', lookupChars
			return 1
		},
		mbResetIC:    func(uintptr) unsafe.Pointer { return nil },
		eventsQueued: func(uintptr, int32) int32 { return 0 },
	}}
	h := &commitRecorder{useKey: true, activeKey: 7}
	w := &window{p: p, h: h, ic: 1, icFocused: true, focused: true}
	p.order = []*window{w}
	w.SetTextInput(&platform.TextInput{FieldKey: 7})
	w.syncIM()

	// 1. P1-5: Reentrant SetTextInput inside CheckTextInputSession during SetTextInput
	//    must win without being clobbered by the outer call.
	reentered := false
	h.onSessionActive = func(uint64) bool {
		if reentered {
			return true
		}
		reentered = true
		h.activeKey = 9
		w.SetTextInput(&platform.TextInput{FieldKey: 9})
		return true
	}
	w.SetTextInput(&platform.TextInput{FieldKey: 8})
	h.onSessionActive = nil
	if !reentered || w.textFieldKey != 9 {
		t.Fatalf("reentrant SetTextInput clobbered: reentered=%v fieldKey=%d", reentered, w.textFieldKey)
	}
	w.syncIM()

	// 2. P1-5: Reentrant SetTextInput inside CheckTextInputSession during acceptsIMCommit
	//    must reject the stale XIM commit.
	h.onSessionActive = func(uint64) bool {
		w.SetTextInput(&platform.TextInput{FieldKey: 9, CompositionResetSeq: 1})
		return true
	}
	w.keyPress(&xEvent{})
	h.onSessionActive = nil
	if len(h.commits) != 0 {
		t.Fatalf("stale XIM commit bypassed acceptsIMCommit textInputSeq guard: commits=%+v", h.commits)
	}
	w.syncIM()

	// 3. P2-1: Between frames after focus moved (TextInputSessionActive == false),
	//    XIM preeditDone and empty drawPreedit must not echo Preedit("") to the new focus.
	w.preedit = []rune("拼")
	w.preeditCaret = 1
	h.activeKey = 10
	w.ximPreeditReset()
	p.deliverPreedit()
	if h.preedits != 0 || len(w.preedit) != 0 {
		t.Fatalf("inter-frame XIM preeditDone echoed Preedit: preedits=%d rem=%q", h.preedits, string(w.preedit))
	}

	w.preedit = []rune("拼")
	w.preeditCaret = 1
	w.drawPreedit(&ximPreeditDraw{chgFirst: 0, chgLength: 1})
	p.deliverPreedit()
	if h.preedits != 0 || len(w.preedit) != 0 {
		t.Fatalf("inter-frame XIM empty drawPreedit echoed Preedit: preedits=%d rem=%q", h.preedits, string(w.preedit))
	}

	// Active session still receives normal XIM preeditDone cancellation.
	w.preedit = []rune("拼")
	w.preeditCaret = 1
	h.activeKey = 9
	w.ximPreeditReset()
	p.deliverPreedit()
	if h.preedits != 1 || len(w.preedit) != 0 {
		t.Fatalf("active session XIM preeditDone dropped: preedits=%d rem=%q", h.preedits, string(w.preedit))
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

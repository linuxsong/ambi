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
	closed    int
}

func (h *preeditEnvelopeHandler) Preedit(ev platform.PreeditEvent) {
	h.events = append(h.events, ev)
	if h.onPreedit != nil {
		h.onPreedit(ev)
	}
}

func (h *preeditEnvelopeHandler) Closed() { h.closed++ }

func newX11ReopenTestPlat(onCreateIC func()) *plat {
	return &plat{
		scale:   1,
		im:      0x10,
		windows: make(map[uint64]*window),
		x: &xlibAPI{
			setLocaleModifiers: func(string) uintptr { return 1 },
			openIM:             func(uintptr, uintptr, uintptr, uintptr) uintptr { return 0x20 },
			closeIM:            func(uintptr) int32 { return 0 },
			getIMValues:        func(uintptr, uintptr, *unsafe.Pointer, uintptr) uintptr { return 1 },
			setIMValues:        func(uintptr, uintptr, unsafe.Pointer, uintptr) uintptr { return 0 },
			malloc:             func(uintptr) unsafe.Pointer { return unsafe.Pointer(new(xPoint)) },
			createIC: func(uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr) uintptr {
				if onCreateIC != nil {
					onCreateIC()
				}
				return 0x30
			},
			getICValues:   func(uintptr, uintptr, *uint64, uintptr) uintptr { return 1 },
			destroyIC:     func(uintptr) {},
			unsetICFocus:  func(uintptr) {},
			setICFocus:    func(uintptr) {},
			unmapWindow:   func(uintptr, uint64) int32 { return 0 },
			destroyWindow: func(uintptr, uint64) int32 { return 0 },
			flush:         func(uintptr) int32 { return 0 },
			eventsQueued:  func(uintptr, int32) int32 { return 0 },
		},
	}
}

func TestX11XIMAcceptsPreeditAndConsumeBeforeDeliver(t *testing.T) {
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
	p := newX11ReopenTestPlat(nil)
	p.x.filterEvent = func(*xEvent, uint64) int32 {
		if onFilter != nil {
			onFilter()
		}
		return 1
	}
	h := &preeditEnvelopeHandler{}
	w := &window{p: p, h: h, id: 100, ic: 1, icFocused: true, focused: true}
	p.windows[w.id] = w
	p.order = []*window{w}
	w.SetTextInput(&platform.TextInput{Session: 10})
	w.resetPending = false

	// 1. Verify every condition of ximAcceptsPreedit().
	if !w.ximAcceptsPreedit() {
		t.Fatal("active focused window should accept XIM preedit")
	}
	for _, tc := range []struct {
		name  string
		apply func()
		undo  func()
	}{
		{"closed", func() { w.closed = true }, func() { w.closed = false }},
		{"unfocused", func() { w.focused = false }, func() { w.focused = true }},
		{"inactive", func() { w.textActive = false }, func() { w.textActive = true }},
		{"zeroSession", func() { w.textSession = 0 }, func() { w.textSession = 10 }},
		{"secure", func() { w.secure = true }, func() { w.secure = false }},
		{"muted", func() { w.imMuteDepth = 1 }, func() { w.imMuteDepth = 0 }},
		{"resetPending", func() { w.resetPending = true }, func() { w.resetPending = false }},
		{"resetDraining", func() { w.resetDraining = true }, func() { w.resetDraining = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.apply()
			defer tc.undo()
			if w.ximAcceptsPreedit() {
				t.Fatalf("ximAcceptsPreedit() = true under %s, want false", tc.name)
			}
			w.drawPreedit(drawA)
			w.movePreeditCaret(&ximPreeditCaret{direction: ximForwardChar})
			w.ximPreeditReset()
			if w.preeditDirty || len(w.preedit) != 0 {
				t.Fatalf("%s accepted XIM callback: dirty=%v preedit=%q", tc.name, w.preeditDirty, string(w.preedit))
			}
		})
	}

	// 2. XFilterEvent updates preedit; deliverPreedit consumes dirty state before
	//    invoking Handler.Preedit so reentrant SetTextInput is never clobbered.
	var ev xEvent
	ev.any().Type = evKeyPress
	ev.any().Window = w.id
	onFilter = func() {
		w.drawPreedit(drawA)
	}
	var sawConsumed bool
	h.onPreedit = func(pe platform.PreeditEvent) {
		sawConsumed = !w.preeditDirty && w.preeditRev == 0 && w.preeditSession == 10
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

	// 4. Muted XIC operations (unsetICFocus, destroyIC, createIC) reject synchronous XIM callbacks.
	p.x.unsetICFocus = func(uintptr) { w.drawPreedit(drawA) }
	w.focused = false
	w.applyICFocus()
	p.deliverPreedit()
	if len(h.events) != 0 || w.preeditDirty {
		t.Fatalf("muted unsetICFocus accepted XIM draw: events=%+v dirty=%v", h.events, w.preeditDirty)
	}
	w.focused = true
	p.x.destroyIC = func(uintptr) { w.drawPreedit(drawA) }
	w.destroyIC()
	p.deliverPreedit()
	if len(h.events) != 0 || w.preeditDirty {
		t.Fatalf("muted destroyIC accepted XIM draw: events=%+v dirty=%v", h.events, w.preeditDirty)
	}
	p.x.unsetICFocus = func(uintptr) {}
	p.x.createIC = func(uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr) uintptr {
		w.drawPreedit(drawA)
		return 0x40
	}
	w.createIC()
	p.deliverPreedit()
	if len(h.events) != 0 || w.preeditDirty {
		t.Fatalf("muted createIC accepted XIM draw: events=%+v dirty=%v", h.events, w.preeditDirty)
	}
}

func TestX11BypassIMSecureIndependentOfTextActive(t *testing.T) {
	filterCalls := 0
	p := newX11ReopenTestPlat(nil)
	p.x.filterEvent = func(*xEvent, uint64) int32 {
		filterCalls++
		return 1
	}
	p.x.lookupString = func(*xEvent, *byte, int32, *uint64, uintptr) int32 { return 0 }
	p.x.keycodeToKeysym = func(uintptr, uint8, int32, int32) uint64 { return 0 }
	h := &preeditEnvelopeHandler{}
	w := &window{p: p, h: h, id: 101, ic: 1, focused: true}
	p.windows[w.id] = w
	p.order = []*window{w}

	// ActiveIMESession returns 0 for Secure:true, so textActive is false while secure is true.
	w.SetTextInput(&platform.TextInput{Session: 1, Secure: true})
	if w.textActive || !w.secure {
		t.Fatalf("secure field state mismatch: textActive=%v secure=%v", w.textActive, w.secure)
	}

	var keyEv xEvent
	ke := eventAs[xKeyEvent](&keyEv)
	ke.Type = evKeyPress
	ke.Window = w.id
	ke.Keycode = 38
	if !p.bypassIM(&keyEv) {
		t.Fatal("bypassIM = false for secure field with textActive=false, want true")
	}
	p.dispatch(&keyEv)
	if filterCalls != 0 {
		t.Fatalf("secure key event reached XFilterEvent (%d calls)", filterCalls)
	}

	// Keycode == 0 (synthetic IM commit) still passes through XFilterEvent.
	ke.Keycode = 0
	if p.bypassIM(&keyEv) {
		t.Fatal("bypassIM = true for synthetic IM commit (keycode 0), want false")
	}

	// Non-secure field does not bypass IM.
	ke.Keycode = 38
	w.SetTextInput(&platform.TextInput{Session: 2, Secure: false})
	if p.bypassIM(&keyEv) {
		t.Fatal("bypassIM = true for non-secure field, want false")
	}
}

func TestX11DeliverPreeditCloseMutatesOrder(t *testing.T) {
	rawA := []byte("甲\x00")
	drawA := &ximPreeditDraw{caret: 1, text: &ximText{length: 1, str: unsafe.Pointer(&rawA[0])}}
	rawB := []byte("乙\x00")
	drawB := &ximPreeditDraw{caret: 1, text: &ximText{length: 1, str: unsafe.Pointer(&rawB[0])}}

	t.Run("closeSelfKeepsDeliveringSibling", func(t *testing.T) {
		p := newX11ReopenTestPlat(nil)
		h1 := &preeditEnvelopeHandler{}
		h2 := &preeditEnvelopeHandler{}
		w1 := &window{p: p, h: h1, id: 201, ic: 1, focused: true}
		w2 := &window{p: p, h: h2, id: 202, ic: 2, focused: true}
		p.windows[w1.id] = w1
		p.windows[w2.id] = w2
		p.order = []*window{w1, w2}
		w1.SetTextInput(&platform.TextInput{Session: 21})
		w2.SetTextInput(&platform.TextInput{Session: 22})
		w1.resetPending, w2.resetPending = false, false
		w1.drawPreedit(drawA)
		w2.drawPreedit(drawB)

		h1.onPreedit = func(platform.PreeditEvent) { w1.Close() }
		p.deliverPreedit()

		if !w1.closed || len(p.order) != 1 || p.order[0] != w2 {
			t.Fatalf("w1 close did not update p.order: closed=%v order=%d", w1.closed, len(p.order))
		}
		if len(h1.events) != 1 || h1.events[0].Text != "甲" || len(h2.events) != 1 || h2.events[0].Text != "乙" {
			t.Fatalf("deliverPreedit skipped sibling after Close: h1=%+v h2=%+v", h1.events, h2.events)
		}
	})

	t.Run("closeSiblingSkipsClosedTarget", func(t *testing.T) {
		p := newX11ReopenTestPlat(nil)
		h1 := &preeditEnvelopeHandler{}
		h2 := &preeditEnvelopeHandler{}
		w1 := &window{p: p, h: h1, id: 203, ic: 1, focused: true}
		w2 := &window{p: p, h: h2, id: 204, ic: 2, focused: true}
		p.windows[w1.id] = w1
		p.windows[w2.id] = w2
		p.order = []*window{w1, w2}
		w1.SetTextInput(&platform.TextInput{Session: 23})
		w2.SetTextInput(&platform.TextInput{Session: 24})
		w1.resetPending, w2.resetPending = false, false
		w1.drawPreedit(drawA)
		w2.drawPreedit(drawB)

		h1.onPreedit = func(platform.PreeditEvent) { w2.Close() }
		p.deliverPreedit()

		if len(h1.events) != 1 || len(h2.events) != 0 || !w2.closed {
			t.Fatalf("closed sibling still received preedit: h1=%+v h2=%+v closed=%v", h1.events, h2.events, w2.closed)
		}
	})
}

func TestX11IMLostAndReopenPreeditBarrier(t *testing.T) {
	raw := []byte("拼\x00")
	draw := &ximPreeditDraw{caret: 1, text: &ximText{length: 1, str: unsafe.Pointer(&raw[0])}}

	setupActive := func(onCreateIC func()) (*plat, *window, *preeditEnvelopeHandler) {
		p := newX11ReopenTestPlat(onCreateIC)
		h := &preeditEnvelopeHandler{}
		w := &window{p: p, h: h, id: 300, ic: 1, icFocused: true, focused: true}
		p.windows[w.id] = w
		p.order = []*window{w}
		w.SetTextInput(&platform.TextInput{Session: 30})
		w.resetPending = false
		w.drawPreedit(draw)
		p.deliverPreedit()
		if len(h.events) != 1 || h.events[0].Text != "拼" {
			t.Fatalf("setup preedit failed: %+v", h.events)
		}
		h.events = nil
		return p, w, h
	}

	t.Run("directReopenWithoutIMLost", func(t *testing.T) {
		p, _, h := setupActive(nil)
		p.reopenIM()
		if len(h.events) != 1 || h.events[0].Session != 30 || h.events[0].Text != "" {
			t.Fatalf("direct reopenIM events = %+v, want single empty PreeditEvent for Session 30", h.events)
		}
		// Subsequent deliverPreedit and reopenIM without composition emit nothing.
		p.deliverPreedit()
		p.reopenIM()
		if len(h.events) != 1 {
			t.Fatalf("extra empty PreeditEvent emitted: %+v", h.events)
		}
	})

	t.Run("imLostDispatchThenReopenSingleEmpty", func(t *testing.T) {
		p, w, h := setupActive(nil)
		p.x.filterEvent = func(*xEvent, uint64) int32 {
			p.imLost()
			return 1
		}
		var ev xEvent
		ev.any().Type = evKeyPress
		ev.any().Window = w.id
		p.dispatch(&ev)
		if len(h.events) != 0 {
			t.Fatalf("imLost + dispatch delivered early empty preedit: %+v", h.events)
		}
		if !p.imReopen || w.imResetClearSession != 30 {
			t.Fatalf("imLost state mismatch: imReopen=%v captured=%d", p.imReopen, w.imResetClearSession)
		}
		p.reopenIM()
		p.deliverPreedit()
		if len(h.events) != 1 || h.events[0].Session != 30 || h.events[0].Text != "" {
			t.Fatalf("imLost -> reopenIM events = %+v, want exactly one empty PreeditEvent(30)", h.events)
		}
	})

	t.Run("reopenReentrantSessionMutationDropsClear", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			mutate func(*window)
		}{
			{"switchSession", func(w *window) { w.SetTextInput(&platform.TextInput{Session: 31}) }},
			{"clearTextInput", func(w *window) { w.SetTextInput(nil) }},
			{"switchSecure", func(w *window) { w.SetTextInput(&platform.TextInput{Session: 31, Secure: true}) }},
			{"closeWindow", func(w *window) { w.Close() }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var target *window
				p, w, h := setupActive(func() {
					if target != nil {
						tc.mutate(target)
					}
				})
				target = w
				p.imLost()
				p.reopenIM()
				p.deliverPreedit()
				if len(h.events) != 0 {
					t.Fatalf("%s leaked stale empty PreeditEvent: %+v", tc.name, h.events)
				}
			})
		}
	})

	t.Run("staleDirtyRevNotCapturedOnIMLost", func(t *testing.T) {
		p := newX11ReopenTestPlat(nil)
		h := &preeditEnvelopeHandler{}
		w := &window{p: p, h: h, id: 305, ic: 1, icFocused: true, focused: true}
		p.windows[w.id] = w
		p.order = []*window{w}
		w.SetTextInput(&platform.TextInput{Session: 35})
		w.resetPending = false
		w.drawPreedit(draw)
		w.textTargetRev++ // dirty preedit now belongs to an older rev
		p.imLost()
		p.reopenIM()
		if len(h.events) != 0 {
			t.Fatalf("stale dirty rev leaked empty PreeditEvent: %+v", h.events)
		}
	})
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

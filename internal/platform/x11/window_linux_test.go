//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"fmt"
	"slices"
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
	commits   []platform.IMECommitEvent
	log       []string
	onPreedit func(platform.PreeditEvent)
	closed    int
}

func (h *preeditEnvelopeHandler) Preedit(ev platform.PreeditEvent) {
	h.events = append(h.events, ev)
	h.log = append(h.log, fmt.Sprintf("preedit:%d:%s", ev.Session, ev.Text))
	if h.onPreedit != nil {
		h.onPreedit(ev)
	}
}

func (h *preeditEnvelopeHandler) IMECommit(ev platform.IMECommitEvent) {
	h.commits = append(h.commits, ev)
	h.log = append(h.log, fmt.Sprintf("commit:%d:%s", ev.Session, ev.Text))
}

func (h *preeditEnvelopeHandler) FocusChanged(focused bool) {
	h.log = append(h.log, fmt.Sprintf("focus:%v", focused))
}

func (h *preeditEnvelopeHandler) VisibilityChanged(visible bool) {
	h.log = append(h.log, fmt.Sprintf("vis:%v", visible))
}

func (h *preeditEnvelopeHandler) Resized(float32, float32, float32) {}

func (h *preeditEnvelopeHandler) Closed() { h.closed++ }

func newX11ReopenTestPlat(onCreateIC func()) *plat {
	return &plat{
		scale:   1,
		im:      0x10,
		held:    make(map[uint32]string),
		windows: make(map[uint64]*window),
		x: &xlibAPI{
			defaultScreen:      func(uintptr) int32 { return 0 },
			rootWindow:         func(uintptr, int32) uint64 { return 1 },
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
			getICValues:      func(uintptr, uintptr, *uint64, uintptr) uintptr { return 1 },
			destroyIC:        func(uintptr) {},
			unsetICFocus:     func(uintptr) {},
			setICFocus:       func(uintptr) {},
			mbResetIC:        func(uintptr) unsafe.Pointer { return nil },
			nextRequest:      func(uintptr) uint64 { return 1 },
			mapWindow:        func(uintptr, uint64) int32 { return 0 },
			unmapWindow:      func(uintptr, uint64) int32 { return 0 },
			withdrawWindow:   func(uintptr, uint64, int32) int32 { return 0 },
			raiseWindow:      func(uintptr, uint64) int32 { return 0 },
			moveWindow:       func(uintptr, uint64, int32, int32) int32 { return 0 },
			resizeWindow:     func(uintptr, uint64, uint32, uint32) int32 { return 0 },
			moveResizeWindow: func(uintptr, uint64, int32, int32, uint32, uint32) int32 { return 0 },
			setWMNormalHints: func(uintptr, uint64, *xSizeHints) {},
			changeProperty:   func(uintptr, uint64, uint64, uint64, int32, int32, *byte, int32) int32 { return 0 },
			deleteProperty:   func(uintptr, uint64, uint64) int32 { return 0 },
			sendEvent:        func(uintptr, uint64, int32, int64, *xEvent) int32 { return 0 },
			sync:             func(uintptr, int32) int32 { return 0 },
			setInputFocus:    func(uintptr, uint64, int32, uint64) int32 { return 0 },
			getGeometry: func(_ uintptr, _ uint64, _ *uint64, _, _ *int32, width, height, _, _ *uint32) int32 {
				if width != nil {
					*width = 1024
				}
				if height != nil {
					*height = 768
				}
				return 1
			},
			getWindowAttributes:  func(uintptr, uint64, *xWindowAttributes) int32 { return 0 },
			translateCoordinates: func(uintptr, uint64, uint64, int32, int32, *int32, *int32, *uint64) int32 { return 0 },
			queryPointer:         func(uintptr, uint64, *uint64, *uint64, *int32, *int32, *int32, *int32, *uint32) int32 { return 0 },
			getWindowProperty: func(uintptr, uint64, uint64, int64, int64, int32, uint64, *uint64, *int32, *uint64, *uint64, **byte) int32 {
				return 1
			},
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

func TestX11FocusOutRetiresIMEAndPreventsSplice(t *testing.T) {
	rawPin := []byte("拼\x00")
	drawPin := &ximPreeditDraw{caret: 1, text: &ximText{length: 1, str: unsafe.Pointer(&rawPin[0])}}
	rawA := []byte("a\x00")
	drawA := &ximPreeditDraw{caret: 1, chgFirst: 0, chgLength: 0, text: &ximText{length: 1, str: unsafe.Pointer(&rawA[0])}}

	p := newX11ReopenTestPlat(nil)
	resets := 0
	p.x.mbResetIC = func(uintptr) unsafe.Pointer {
		resets++
		return nil
	}
	h := &preeditEnvelopeHandler{}
	w := &window{p: p, h: h, id: 400, ic: 1, icFocused: true, focused: true}
	p.windows[w.id] = w
	p.order = []*window{w}
	w.SetTextInput(&platform.TextInput{Session: 40})
	w.resetPending = false
	w.drawPreedit(drawPin)
	p.deliverPreedit()
	h.events, h.log = nil, nil

	// FocusOut during active composition emits empty PreeditEvent before FocusChanged(false),
	// clears local w.preedit, and schedules XmbResetIC (resetPending=true).
	w.focusChange(&xFocusChangeEvent{Type: evFocusOut, Window: w.id})
	if !slices.Equal(h.log, []string{"preedit:40:", "focus:false"}) {
		t.Fatalf("FocusOut event order = %v, want [preedit:40: focus:false]", h.log)
	}
	if len(w.preedit) != 0 || !w.resetPending || !w.focusPending {
		t.Fatalf("FocusOut retirement state mismatch: preedit=%q resetPending=%v focusPending=%v",
			string(w.preedit), w.resetPending, w.focusPending)
	}

	// Sync reset + refocus, then PreeditDraw(0,0,"a") produces only "a" (no "a拼" splice).
	w.syncIM()
	if resets != 1 || w.icFocused || w.resetPending {
		t.Fatalf("syncIM after FocusOut mismatch: resets=%d icFocused=%v resetPending=%v", resets, w.icFocused, w.resetPending)
	}
	h.events, h.log = nil, nil
	w.focusChange(&xFocusChangeEvent{Type: evFocusIn, Window: w.id})
	w.syncIM()
	w.drawPreedit(drawA)
	p.deliverPreedit()
	if len(h.events) != 1 || h.events[0].Session != 40 || h.events[0].Text != "a" {
		t.Fatalf("refocus PreeditDraw spliced stale text: events=%+v", h.events)
	}

	// Reentrant Close() inside FocusOut Preedit("") suppresses FocusChanged(false).
	h.log = nil
	h.onPreedit = func(platform.PreeditEvent) { w.Close() }
	w.focusChange(&xFocusChangeEvent{Type: evFocusOut, Window: w.id})
	h.onPreedit = nil
	if !w.closed || !slices.Equal(h.log, []string{"preedit:40:"}) {
		t.Fatalf("reentrant Close in FocusOut Preedit leaked FocusChanged: closed=%v log=%v", w.closed, h.log)
	}
}

func TestX11HideAndHidePanelRetireIMEBoundary(t *testing.T) {
	rawPin := []byte("拼\x00")
	drawPin := &ximPreeditDraw{caret: 1, text: &ximText{length: 1, str: unsafe.Pointer(&rawPin[0])}}

	setupVisible := func(asPanel bool, session uint64) (*plat, *window, *preeditEnvelopeHandler) {
		p := newX11ReopenTestPlat(nil)
		p.x.utf8LookupString = func(_ uintptr, _ *xEvent, buf *byte, _ int32, _ *uint64, status *int32) int32 {
			*buf, *status = 'x', lookupChars
			return 1
		}
		h := &preeditEnvelopeHandler{}
		w := &window{
			p:           p,
			h:           h,
			id:          500 + session,
			ic:          1,
			icFocused:   true,
			focused:     true,
			currentSize: x11Size{w: 200, h: 160},
			normalGeom:  x11Size{w: 200, h: 160},
		}
		if asPanel {
			w.panel = &trayPanel{window: w, panelWidth: 200, panelHeight: 160}
		}
		p.windows[w.id] = w
		p.order = []*window{w}
		w.SetTextInput(&platform.TextInput{Session: session})
		w.resetPending = false
		w.drawPreedit(drawPin)
		p.deliverPreedit()
		h.events, h.commits, h.log = nil, nil, nil
		return p, w, h
	}

	t.Run("windowHideRetiresBlocksHiddenInputAndActivateRestoresICFocus", func(t *testing.T) {
		p, w, h := setupVisible(false, 50)
		w.Hide()
		if !slices.Equal(h.log, []string{"preedit:50:", "vis:false"}) {
			t.Fatalf("Hide event order = %v, want [preedit:50: vis:false]", h.log)
		}
		if !w.hidden || len(w.preedit) != 0 || !w.resetPending || !w.focusPending {
			t.Fatalf("Hide IME state mismatch: hidden=%v preedit=%q reset=%v focus=%v",
				w.hidden, string(w.preedit), w.resetPending, w.focusPending)
		}

		// applyICFocus unfocuses IC while hidden even if X FocusOut has not arrived yet.
		w.applyICFocus()
		if w.icFocused {
			t.Fatal("applyICFocus kept IC focused while hidden")
		}
		w.resetPending = false

		// Hidden window drops buffered XIM PreeditDraw, IMECommit, and flushIMResetPreedits.
		h.events, h.commits, h.log = nil, nil, nil
		w.drawPreedit(drawPin)
		p.deliverPreedit()
		w.keyPress(&xEvent{}) // keycode == 0 synthetic IME commit
		w.imResetClearSession = 50
		p.flushIMResetPreedits()
		if len(h.events) != 0 || len(h.commits) != 0 {
			t.Fatalf("hidden window accepted IME traffic: preedits=%+v commits=%+v", h.events, h.commits)
		}

		// Late async FocusOut after Hide must not emit a duplicate empty PreeditEvent.
		w.focusChange(&xFocusChangeEvent{Type: evFocusOut, Window: w.id})
		if !slices.Equal(h.log, []string{"focus:false"}) {
			t.Fatalf("async FocusOut after Hide emitted duplicate preedit: log=%v", h.log)
		}

		// Activate restores hidden=false and schedules updateICFocus().
		w.focusPending = false
		w.Activate()
		if w.hidden || !w.focusPending {
			t.Fatalf("Activate did not restore hidden/focusPending: hidden=%v focusPending=%v", w.hidden, w.focusPending)
		}
	})

	t.Run("hidePanelRetiresAndShowAtTrayRestoresICFocus", func(t *testing.T) {
		_, w, h := setupVisible(true, 60)
		w.panel.HidePanel()
		if !slices.Equal(h.log, []string{"preedit:60:", "vis:false"}) {
			t.Fatalf("HidePanel event order = %v, want [preedit:60: vis:false]", h.log)
		}
		if !w.hidden || len(w.preedit) != 0 || !w.resetPending || !w.focusPending {
			t.Fatalf("HidePanel IME state mismatch: hidden=%v preedit=%q reset=%v focus=%v",
				w.hidden, string(w.preedit), w.resetPending, w.focusPending)
		}

		// Async FocusOut after HidePanel does not duplicate empty PreeditEvent.
		h.log = nil
		w.focusChange(&xFocusChangeEvent{Type: evFocusOut, Window: w.id})
		if !slices.Equal(h.log, []string{"focus:false"}) {
			t.Fatalf("async FocusOut after HidePanel emitted duplicate preedit: log=%v", h.log)
		}

		// ShowAtTray restores hidden=false and schedules updateICFocus().
		w.focusPending = false
		w.panel.ShowAtTray(nil)
		if w.hidden || !w.focusPending {
			t.Fatalf("ShowAtTray did not restore hidden/focusPending: hidden=%v focusPending=%v", w.hidden, w.focusPending)
		}
	})

	t.Run("reentrantCloseAndActivateInsideHidePreeditAbortVisibilityFalse", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			asPanel bool
			action  string
		}{
			{"windowClose", false, "close"},
			{"windowActivate", false, "activate"},
			{"panelClose", true, "close"},
			{"panelShowAtTray", true, "activate"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, w, h := setupVisible(tc.asPanel, 70)
				h.onPreedit = func(platform.PreeditEvent) {
					if tc.action == "close" {
						w.Close()
						return
					}
					if tc.asPanel {
						w.panel.ShowAtTray(nil)
					} else {
						w.Activate()
					}
				}
				if tc.asPanel {
					w.panel.HidePanel()
				} else {
					w.Hide()
				}
				h.onPreedit = nil
				if slices.Contains(h.log, "vis:false") {
					t.Fatalf("%s leaked VisibilityChanged(false) after reentrant %s: log=%v", tc.name, tc.action, h.log)
				}
				if tc.action == "activate" && w.hidden {
					t.Fatalf("%s left window hidden after reentrant activate", tc.name)
				}
			})
		}
	})
}

func TestX11OwesPreeditClearAcrossIMLostMultiWindowFlushAndPendingEmpty(t *testing.T) {
	rawPin := []byte("拼\x00")
	drawPin := &ximPreeditDraw{caret: 1, text: &ximText{length: 1, str: unsafe.Pointer(&rawPin[0])}}
	drawDeleteAll := &ximPreeditDraw{caret: 0, chgFirst: 0, chgLength: 1, text: nil}

	newComposedWindow := func(p *plat, id, sess uint64, asPanel bool) (*window, *preeditEnvelopeHandler) {
		h := &preeditEnvelopeHandler{}
		w := &window{
			p:           p,
			h:           h,
			id:          id,
			ic:          1,
			icFocused:   true,
			focused:     true,
			currentSize: x11Size{w: 200, h: 160},
			normalGeom:  x11Size{w: 200, h: 160},
		}
		if asPanel {
			w.panel = &trayPanel{window: w, panelWidth: 200, panelHeight: 160}
		}
		p.windows[w.id] = w
		p.order = append(p.order, w)
		w.SetTextInput(&platform.TextInput{Session: sess})
		w.resetPending = false
		w.drawPreedit(drawPin)
		p.deliverPreedit()
		h.events, h.log = nil, nil
		return w, h
	}

	// 1. imLost -> FocusOut / Hide / HidePanel -> reopenIM (incl. flushIMResetPreedits):
	//    exactly one empty PreeditEvent strictly before FocusChanged(false)/VisibilityChanged(false),
	//    with zero duplicate dispatch on subsequent reopenIM, and no redundant resetPending.
	for _, tc := range []struct {
		name    string
		asPanel bool
		retire  func(*window)
		wantLog []string
	}{
		{
			name:    "imLostThenFocusOut",
			retire:  func(w *window) { w.focusChange(&xFocusChangeEvent{Type: evFocusOut, Window: w.id}) },
			wantLog: []string{"preedit:81:", "focus:false"},
		},
		{
			name:    "imLostThenHide",
			retire:  func(w *window) { w.Hide() },
			wantLog: []string{"preedit:81:", "vis:false"},
		},
		{
			name:    "imLostThenHidePanel",
			asPanel: true,
			retire:  func(w *window) { w.panel.HidePanel() },
			wantLog: []string{"preedit:81:", "vis:false"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newX11ReopenTestPlat(nil)
			w, h := newComposedWindow(p, 801, 81, tc.asPanel)
			p.imLost()
			if w.imResetClearSession != 81 || len(h.events) != 0 {
				t.Fatalf("imLost setup mismatch: captured=%d events=%+v", w.imResetClearSession, h.events)
			}
			tc.retire(w)
			if !slices.Equal(h.log, tc.wantLog) {
				t.Fatalf("%s event order = %v, want %v", tc.name, h.log, tc.wantLog)
			}
			if w.imResetClearSession != 0 || w.resetPending {
				t.Fatalf("%s post-retire state mismatch: imResetClear=%d resetPending=%v", tc.name, w.imResetClearSession, w.resetPending)
			}
			// Subsequent reopenIM / flushIMResetPreedits must emit zero duplicate Preedit events.
			p.reopenIM()
			p.deliverPreedit()
			if len(h.events) != 1 {
				t.Fatalf("%s reopenIM duplicated empty PreeditEvent: events=%+v", tc.name, h.events)
			}
		})
	}

	// 2. Two-window flushIMResetPreedits: window A's empty Preedit callback calls B.Hide();
	//    window B still receives exactly one empty PreeditEvent before VisibilityChanged(false).
	t.Run("twoWindowFlushReentrantHideB", func(t *testing.T) {
		p := newX11ReopenTestPlat(nil)
		wA, hA := newComposedWindow(p, 811, 82, false)
		wB, hB := newComposedWindow(p, 812, 83, false)
		p.imLost()
		hA.onPreedit = func(platform.PreeditEvent) { wB.Hide() }
		p.reopenIM()
		hA.onPreedit = nil
		if !slices.Equal(hA.log, []string{"preedit:82:"}) {
			t.Fatalf("window A log = %v, want [preedit:82:]", hA.log)
		}
		if !slices.Equal(hB.log, []string{"preedit:83:", "vis:false"}) {
			t.Fatalf("window B log = %v, want [preedit:83: vis:false]", hB.log)
		}
		if wA.imResetClearSession != 0 || wB.imResetClearSession != 0 || wB.preeditDirty {
			t.Fatalf("post-flush state dirty: A=%d B=%d dirtyB=%v", wA.imResetClearSession, wB.imResetClearSession, wB.preeditDirty)
		}
	})

	// 3. Undelivered empty XIM clear (preedit deleted to "" before deliverPreedit) followed by
	//    Hide / FocusOut / imLost+reopenIM must still deliver exactly one empty PreeditEvent.
	for _, mode := range []string{"Hide", "FocusOut", "IMLostReopen"} {
		t.Run("pendingEmptyClearBefore"+mode, func(t *testing.T) {
			p := newX11ReopenTestPlat(nil)
			w, h := newComposedWindow(p, 820, 84, false)
			// XIM callback deletes preedit to "" (preeditDirty=true, len(preedit)==0) before deliverPreedit runs.
			w.drawPreedit(drawDeleteAll)
			if !w.preeditDirty || len(w.preedit) != 0 {
				t.Fatalf("expected pending empty preedit clear: dirty=%v len=%d", w.preeditDirty, len(w.preedit))
			}
			switch mode {
			case "Hide":
				w.Hide()
				p.deliverPreedit()
				if !slices.Equal(h.log, []string{"preedit:84:", "vis:false"}) {
					t.Fatalf("Hide pending empty clear log = %v, want [preedit:84: vis:false]", h.log)
				}
			case "FocusOut":
				w.focusChange(&xFocusChangeEvent{Type: evFocusOut, Window: w.id})
				p.deliverPreedit()
				if !slices.Equal(h.log, []string{"preedit:84:", "focus:false"}) {
					t.Fatalf("FocusOut pending empty clear log = %v, want [preedit:84: focus:false]", h.log)
				}
			case "IMLostReopen":
				p.imLost()
				p.deliverPreedit()
				if len(h.events) != 0 {
					t.Fatalf("imLost delivered early preedit: %+v", h.events)
				}
				p.reopenIM()
				p.deliverPreedit()
				if !slices.Equal(h.log, []string{"preedit:84:"}) {
					t.Fatalf("imLost+reopenIM pending empty clear log = %v, want [preedit:84:]", h.log)
				}
			}
		})
	}
}

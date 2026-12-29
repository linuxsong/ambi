//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
	"golang.org/x/sys/unix"
)

type waylandDragRecorder struct {
	platform.Handler
	events []platform.ExternalDragEvent
	reply  func(platform.ExternalDragEvent) platform.DragOperation
	closed int
}

func writeMockPipePayload(wfd int, payload []byte) {
	defer func() { _ = unix.Close(wfd) }()
	for len(payload) > 0 {
		n, err := unix.Write(wfd, payload)
		if n > 0 {
			payload = payload[n:]
		}
		if err == unix.EINTR {
			continue
		}
		if err != nil || n == 0 {
			break
		}
	}
}

func (r *waylandDragRecorder) Closed()                { r.closed++ }
func (r *waylandDragRecorder) VisibilityChanged(bool) {}
func (r *waylandDragRecorder) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	r.events = append(r.events, e)
	if r.reply != nil {
		return r.reply(e)
	}
	return platform.DragNone
}

func TestWaylandDragActionMapping(t *testing.T) {
	if got := wlDndActionsToPlatform(wlDndActionCopy | wlDndActionMove); got != (platform.DragCopy | platform.DragMove) {
		t.Fatalf("wlDndActionsToPlatform = %v", got)
	}
	if got := constrainWaylandDragOp(platform.DragCopy|platform.DragMove, platform.DragCopy|platform.DragMove); got != platform.DragCopy {
		t.Fatalf("constrainWaylandDragOp(Copy|Move) = %v, want DragCopy", got)
	}
	if got := constrainWaylandFileDragOp(platform.DragMove, platform.DragMove); got != platform.DragNone {
		t.Fatalf("constrainWaylandFileDragOp(Move-only) = %v, want DragNone", got)
	}
	if got := constrainWaylandFileDragOp(platform.DragCopy|platform.DragMove, platform.DragCopy|platform.DragMove); got != platform.DragCopy {
		t.Fatalf("constrainWaylandFileDragOp(Copy|Move) = %v, want DragCopy", got)
	}
	sup, pref := platformDragOperationToWL(platform.DragCopy, platform.DragCopy|platform.DragMove)
	if sup != wlDndActionCopy || pref != wlDndActionCopy {
		t.Fatalf("platformDragOperationToWL(Copy, Copy|Move) = (%#x, %#x), want (%#x, %#x)", sup, pref, wlDndActionCopy, wlDndActionCopy)
	}
	sup, pref = platformDragOperationToWL(platform.DragCopy|platform.DragMove, platform.DragCopy|platform.DragMove)
	if sup != (wlDndActionCopy|wlDndActionMove) || pref != wlDndActionCopy {
		t.Fatalf("platformDragOperationToWL(Copy|Move, Copy|Move) = (%#x, %#x)", sup, pref)
	}
	if sup, pref := platformDragOperationToWL(platform.DragMove, platform.DragCopy); sup != 0 || pref != 0 {
		t.Fatalf("disallowed Move should yield (0, 0), got (%d, %d)", sup, pref)
	}
	if got := constrainWaylandDragOp(platform.DragCopy|platform.DragMove, 0); got != platform.DragNone {
		t.Fatalf("constrainWaylandDragOp(..., 0) = %v, want DragNone", got)
	}
	if got := constrainWaylandFileDragOp(platform.DragCopy, 0); got != platform.DragNone {
		t.Fatalf("constrainWaylandFileDragOp(Copy, 0) = %v, want DragNone", got)
	}
	if sup, pref := platformDragOperationToWL(platform.DragCopy|platform.DragMove, 0); sup != wlDndActionNone || pref != wlDndActionNone {
		t.Fatalf("platformDragOperationToWL(..., 0) = (%#x, %#x), want (0, 0)", sup, pref)
	}
}

func TestWaylandV3MissingSourceActionsDefaultsToDragCopy(t *testing.T) {
	p := &Platform{client: &client{
		version: func(uintptr) uint32 { return 3 },
		marshal: func(uintptr, uint32, *wlInterface, uint32, uint32, *uintptr) uintptr { return 0 },
		flush:   func(uintptr) int32 { return 0 },
	}}
	rec := &waylandDragRecorder{reply: func(ev platform.ExternalDragEvent) platform.DragOperation {
		if ev.Kind == platform.ExternalDragLeave {
			return platform.DragNone
		}
		return platform.DragCopy
	}}
	seat := inputSeat{input: &input{p: p}}
	seat.drag = seatDragState{
		window: &window{p: p, handler: rec},
		offer:  &selectionOffer{proxy: 1, hasSourceActions: false, sourceActions: 0, types: map[string]string{clipboardTextPlain: clipboardTextPlain}},
	}
	seat.evaluateDragMove()
	if len(rec.events) != 1 || !rec.events[0].AllowedSet || rec.events[0].Allowed != platform.DragCopy || seat.drag.op != platform.DragCopy {
		t.Fatalf("missing source_actions v3 events=%+v op=%v, want AllowedSet=true Allowed=DragCopy", rec.events, seat.drag.op)
	}
}

func TestWaylandV3ExplicitZeroSourceActionsEmitsAllowedSetTrueAllowedNone(t *testing.T) {
	var pin runtime.Pinner
	t.Cleanup(pin.Unpin)
	emitCString := func(s string) uintptr {
		b := append([]byte(s), 0)
		pin.Pin(&b[0])
		return uintptr(unsafe.Pointer(&b[0]))
	}
	p := &Platform{
		proxies: make(map[uintptr]struct{}),
		tokens:  make(map[uintptr]uintptr),
		client: &client{
			version:       func(uintptr) uint32 { return 3 },
			addDispatcher: func(uintptr, uintptr, uintptr, uintptr) int32 { return 0 },
			marshal:       func(uintptr, uint32, *wlInterface, uint32, uint32, *uintptr) uintptr { return 0 },
			flush:         func(uintptr) int32 { return 0 },
		},
	}
	rec := &waylandDragRecorder{reply: func(ev platform.ExternalDragEvent) platform.DragOperation {
		if ev.Kind == platform.ExternalDragLeave {
			return platform.DragNone
		}
		return platform.DragCopy | platform.DragMove
	}}
	w := &window{p: p, handler: rec, surface: 5, width: 200, height: 120}
	p.windows = map[uintptr]*window{5: w}
	p.input = &input{p: p, seats: map[uint32]*inputSeat{}}
	seat := &inputSeat{input: p.input, seatClipboard: seatClipboard{offers: make(map[uintptr]*selectionOffer)}}
	const offerProxy uintptr = 202
	seat.dataDeviceEvent(0, []uintptr{offerProxy})
	offerToken := p.tokens[offerProxy]
	t.Cleanup(func() { deleteListener(offerToken) })
	offerListenerVal, ok := listeners.Load(offerToken)
	if !ok {
		t.Fatalf("missing offer listener for proxy %d", offerProxy)
	}
	offerListener := offerListenerVal.(listener)
	offerListener(0, []uintptr{emitCString(clipboardTextPlain)})
	seat.dataDeviceEvent(1, []uintptr{1, 5, 10 * 256, 20 * 256, offerProxy})
	if len(rec.events) != 1 || !rec.events[0].AllowedSet || rec.events[0].Allowed != platform.DragCopy {
		t.Fatalf("pre-source_actions enter events=%+v, want AllowedSet=true Allowed=DragCopy", rec.events)
	}
	rec.events = nil
	// Real wl_data_offer.source_actions (op=1, arg=0) event path (clipboard_linux.go:118).
	offerListener(1, []uintptr{0})
	if len(rec.events) != 1 || !rec.events[0].AllowedSet || rec.events[0].Allowed != platform.DragNone || seat.drag.op != platform.DragNone || seat.drag.accepted {
		t.Fatalf("explicit zero source_actions v3 events=%+v drag=%+v, want AllowedSet=true Allowed=DragNone rejected", rec.events, seat.drag)
	}
}

func TestWaylandDropHasTextEmptyStringDominance(t *testing.T) {
	var finished bool
	p := &Platform{client: &client{
		version: func(uintptr) uint32 { return 3 },
		marshal: func(_ uintptr, op uint32, _ *wlInterface, _, _ uint32, _ *uintptr) uintptr {
			finished = finished || op == 3
			return 0
		},
	}}
	rec := &waylandDragRecorder{reply: func(platform.ExternalDragEvent) platform.DragOperation {
		return platform.DragMove
	}}
	seat := inputSeat{input: &input{p: p}}
	drag := seatDragState{
		window: &window{p: p, handler: rec},
		offer: &selectionOffer{
			proxy:            3,
			hasSourceActions: true,
			sourceActions:    wlDndActionMove,
			action:           wlDndActionMove,
			types:            map[string]string{clipboardURIList: clipboardURIList, clipboardTextPlain: clipboardTextPlain},
		},
		op:      platform.DragMove,
		allowed: platform.DragMove,
		formats: platform.ClipboardFiles | platform.ClipboardText,
	}
	seat.completeDragDrop(drag, platform.ClipboardData{Text: "", HasText: true, Files: []string{"/a"}}, nil)
	if !finished || len(rec.events) != 1 || rec.events[0].Kind != platform.ExternalDragDrop || !rec.events[0].AllowedSet || !rec.events[0].Data.HasText {
		t.Fatalf("HasText empty string dominance failed: finished=%v events=%+v", finished, rec.events)
	}
}

func TestWaylandDropHonorsConfirmedAction(t *testing.T) {
	const copyOp, moveOp = platform.DragCopy, platform.DragMove
	for _, tc := range []struct {
		name            string
		version, action uint32
		hover, reply    platform.DragOperation
		drop, finish    bool
	}{
		{"copy", 3, wlDndActionCopy, copyOp, copyOp, true, true},
		{"move", 3, wlDndActionMove, moveOp, moveOp, true, true},
		{"copy rejected as move", 3, wlDndActionCopy, copyOp, moveOp, true, false},
		{"move rejected as copy", 3, wlDndActionMove, moveOp, copyOp, true, false},
		{"stale move", 3, wlDndActionMove, copyOp, copyOp, false, false},
		{"stale copy", 3, wlDndActionCopy, moveOp, moveOp, false, false},
		{"no action", 3, wlDndActionNone, copyOp, copyOp, false, false},
		{"ask", 3, wlDndActionAsk, copyOp, copyOp, false, false},
		{"implicit copy", 2, wlDndActionNone, copyOp, copyOp, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var finished bool
			p := &Platform{client: &client{
				version: func(uintptr) uint32 { return tc.version },
				marshal: func(_ uintptr, op uint32, _ *wlInterface, _, _ uint32, _ *uintptr) uintptr {
					finished = finished || op == 3
					return 0
				},
			}}
			h := &waylandDragRecorder{reply: func(platform.ExternalDragEvent) platform.DragOperation { return tc.reply }}
			s := inputSeat{input: &input{p: p}}
			d := seatDragState{
				window: &window{p: p, handler: h},
				offer:  &selectionOffer{proxy: 1, action: tc.action, types: map[string]string{clipboardTextPlain: clipboardTextPlain}},
				op:     tc.hover, allowed: copyOp | moveOp, formats: platform.ClipboardText,
			}
			s.completeDragDrop(d, platform.ClipboardData{Text: "hello"}, nil)
			if len(h.events) != 1 || !d.offer.destroyed || finished != tc.finish {
				t.Fatalf("events=%v destroyed=%t finish=%t", h.events, d.offer.destroyed, finished)
			}
			e := h.events[0]
			if tc.drop && (e.Kind != platform.ExternalDragDrop || e.Allowed != d.allowed || e.ConfirmedOp != tc.hover) ||
				!tc.drop && e.Kind != platform.ExternalDragLeave {
				t.Fatalf("unexpected drop negotiation: %+v", e)
			}
		})
	}
}

func TestWaylandDataDeviceExternalDropV3AndV2(t *testing.T) {
	var pin runtime.Pinner
	t.Cleanup(pin.Unpin)
	emitCString := func(s string) uintptr {
		b := append([]byte(s), 0)
		pin.Pin(&b[0])
		return uintptr(unsafe.Pointer(&b[0]))
	}
	type wireCall struct {
		proxy uintptr
		op    uint32
		args  []uintptr
		str   string
	}
	var callsMu sync.Mutex
	var calls []wireCall
	var offerVer uint32 = 3
	var nextProxy uintptr = 500
	var pipePayload string

	p := &Platform{
		wake:    [2]int{-1, -1},
		proxies: make(map[uintptr]struct{}),
		tokens:  make(map[uintptr]uintptr),
		client: &client{
			version: func(uintptr) uint32 { return offerVer },
			addDispatcher: func(uintptr, uintptr, uintptr, uintptr) int32 {
				return 0
			},
			flush: func(uintptr) int32 { return 0 },
			marshal: func(proxy uintptr, op uint32, iface *wlInterface, _ uint32, flags uint32, args *uintptr) uintptr {
				var copyArgs []uintptr
				if args != nil && proxy >= 100 {
					var argc int
					switch op {
					case 0, 1, 4: // wl_data_offer.accept, receive, set_actions
						argc = 2
					}
					if argc > 0 {
						copyArgs = append([]uintptr(nil), unsafe.Slice(args, argc)...)
					}
				}
				var str string
				// wl_data_offer.accept(serial, ?mime) has string at index 1.
				if proxy >= 100 && op == 0 && len(copyArgs) >= 2 && copyArgs[1] != 0 {
					str = nativeString(copyArgs[1])
				}
				// wl_data_offer.receive(mime, fd) has string at index 0 and fd at index 1.
				// Real libwayland duplicates fd arguments synchronously before returning,
				// allowing requestClipboard to close its write end immediately.
				if proxy >= 100 && op == 1 && len(copyArgs) >= 2 {
					str = nativeString(copyArgs[0])
					wfd, dupErr := unix.FcntlInt(copyArgs[1], unix.F_DUPFD_CLOEXEC, 0)
					if dupErr != nil {
						t.Errorf("dup receive pipe fd: %v", dupErr)
					} else {
						payload := pipePayload
						go writeMockPipePayload(wfd, []byte(payload))
					}
				}
				callsMu.Lock()
				calls = append(calls, wireCall{proxy: proxy, op: op, args: copyArgs, str: str})
				callsMu.Unlock()
				if iface != nil && flags == 0 {
					nextProxy++
					return nextProxy
				}
				return 0
			},
		},
	}

	h := &waylandDragRecorder{
		reply: func(e platform.ExternalDragEvent) platform.DragOperation {
			if e.Kind == platform.ExternalDragLeave || e.Formats&platform.ClipboardFiles == 0 {
				return platform.DragNone
			}
			return platform.DragCopy
		},
	}
	w := &window{p: p, handler: h, surface: 5, width: 400, height: 300}
	p.windows = map[uintptr]*window{5: w}
	p.input = &input{p: p, seats: map[uint32]*inputSeat{}}
	seat := &inputSeat{input: p.input, proxy: 7, seatClipboard: seatClipboard{dataDevice: 8, offers: make(map[uintptr]*selectionOffer)}}
	p.input.seats[1] = seat

	invokeProxy := func(proxy uintptr, op uint32, args ...uintptr) {
		id := p.tokens[proxy]
		fn, ok := listeners.Load(id)
		if !ok {
			t.Fatalf("missing listener for proxy %d", proxy)
		}
		fn.(listener)(op, args)
	}

	// --- Scenario 1: v3 file drop + finish (only when compositor selects Copy) ---
	offerVer = 3
	offer1 := uintptr(101)
	seat.dataDeviceEvent(0, []uintptr{offer1})
	invokeProxy(offer1, 0, emitCString("text/plain"))
	invokeProxy(offer1, 0, emitCString("text/uri-list"))
	invokeProxy(offer1, 1, uintptr(wlDndActionCopy|wlDndActionMove))

	seat.dataDeviceEvent(1, []uintptr{77, 5, 100 * 256, 80 * 256, offer1})
	invokeProxy(offer1, 2, uintptr(wlDndActionCopy))
	seat.dataDeviceEvent(3, []uintptr{10, 140 * 256, 120 * 256})

	pipePayload = "file:///tmp/hello%20world.txt\r\nfile:///tmp/%E4%B8%AD%E6%96%87.md\r\n"
	seat.dataDeviceEvent(4, nil)

	// Drain p.Post completion callback from background pipe read.
	deadline := time.Now().Add(2 * time.Second)
	for len(h.events) < 3 && time.Now().Before(deadline) {
		p.mu.Lock()
		q := p.posted
		p.posted = nil
		p.mu.Unlock()
		for _, fn := range q {
			fn()
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(h.events) != 3 {
		t.Fatalf("expected 3 events (Move, Move, Drop), got %d: %+v", len(h.events), h.events)
	}
	if math.Abs(float64(h.events[0].X-100)) > 0.1 || math.Abs(float64(h.events[0].Y-80)) > 0.1 {
		t.Fatalf("enter coords = (%v, %v), want (100, 80)", h.events[0].X, h.events[0].Y)
	}
	if h.events[2].Kind != platform.ExternalDragDrop || !reflect.DeepEqual(h.events[2].Data.Files, []string{"/tmp/hello world.txt", "/tmp/中文.md"}) {
		t.Fatalf("drop event = %+v", h.events[2])
	}

	callsMu.Lock()
	var sawAccept, sawActions, sawFinish, sawDestroy bool
	for _, c := range calls {
		if c.proxy == offer1 {
			switch c.op {
			case 0:
				if c.str == "text/uri-list" && c.args[0] == 77 {
					sawAccept = true
				}
			case 4:
				if c.args[0] == uintptr(wlDndActionCopy) && c.args[1] == uintptr(wlDndActionCopy) {
					sawActions = true
				}
			case 3:
				sawFinish = true
			case 2:
				sawDestroy = true
			}
		}
	}
	calls = nil
	callsMu.Unlock()
	if !sawAccept || !sawActions || !sawFinish || !sawDestroy {
		t.Fatalf("v3 wire calls missing: accept=%v actions=%v finish=%v destroy=%v", sawAccept, sawActions, sawFinish, sawDestroy)
	}

	// --- Scenario 2: v2 offer rejected (non-file MIME) must NOT call set_actions or finish ---
	h.events = nil
	offerVer = 2
	offer2 := uintptr(102)
	seat.dataDeviceEvent(0, []uintptr{offer2})
	invokeProxy(offer2, 0, emitCString("text/plain"))
	seat.dataDeviceEvent(1, []uintptr{88, 5, 10 * 256, 20 * 256, offer2})
	seat.dataDeviceEvent(4, nil)

	callsMu.Lock()
	var sawNilAccept, sawV3Call, sawDestroy2 bool
	for _, c := range calls {
		if c.proxy == offer2 {
			if c.op == 0 && len(c.args) >= 2 && c.args[1] == 0 {
				sawNilAccept = true
			}
			if c.op == 3 || c.op == 4 {
				sawV3Call = true
			}
			if c.op == 2 {
				sawDestroy2 = true
			}
		}
	}
	calls = nil
	callsMu.Unlock()
	if !sawNilAccept || sawV3Call || !sawDestroy2 {
		t.Fatalf("v2 rejected wire calls: nilAccept=%v v3Call=%v destroy=%v", sawNilAccept, sawV3Call, sawDestroy2)
	}

	// --- Scenario 3: window hide during active hover emits ExternalDragLeave ---
	h.events = nil
	offerVer = 3
	offer3 := uintptr(103)
	seat.dataDeviceEvent(0, []uintptr{offer3})
	invokeProxy(offer3, 0, emitCString("text/uri-list"))
	seat.dataDeviceEvent(1, []uintptr{99, 5, 50 * 256, 50 * 256, offer3})
	w.hideSurface()
	if len(h.events) != 2 || h.events[1].Kind != platform.ExternalDragLeave || seat.drag.offer != nil {
		t.Fatalf("hideSurface mid-drag: events=%+v drag=%+v", h.events, seat.drag)
	}
	// Hidden window rejects new dragEnter offers without emitting events.
	hiddenOffer := uintptr(199)
	seat.dataDeviceEvent(0, []uintptr{hiddenOffer})
	invokeProxy(hiddenOffer, 0, emitCString("text/uri-list"))
	seat.dataDeviceEvent(1, []uintptr{100, 5, 50 * 256, 50 * 256, hiddenOffer})
	if len(h.events) != 2 || seat.drag.offer != nil {
		t.Fatalf("hidden window accepted dragEnter: events=%+v drag=%+v", h.events, seat.drag)
	}
	w.hidden = false

	// --- Scenario 4: Move-only v3 offer rejected on hover (even if source_actions arrives after enter) ---
	h.events = nil
	callsMu.Lock()
	calls = nil
	callsMu.Unlock()
	origReply := h.reply
	h.reply = func(e platform.ExternalDragEvent) platform.DragOperation {
		if e.Kind == platform.ExternalDragLeave {
			return platform.DragNone
		}
		return platform.DragMove | platform.DragCopy
	}
	offer4 := uintptr(104)
	seat.dataDeviceEvent(0, []uintptr{offer4})
	invokeProxy(offer4, 0, emitCString("text/uri-list"))
	invokeProxy(offer4, 1, uintptr(wlDndActionMove))
	seat.dataDeviceEvent(1, []uintptr{101, 5, 50 * 256, 50 * 256, offer4})
	seat.dataDeviceEvent(4, nil)

	callsMu.Lock()
	var sawRejectAccept, sawRejectActions, sawFinish4, sawDestroy4 bool
	for _, c := range calls {
		if c.proxy == offer4 {
			switch c.op {
			case 0:
				if len(c.args) >= 2 && c.args[1] == 0 {
					sawRejectAccept = true
				}
			case 4:
				if c.args[0] == uintptr(wlDndActionNone) && c.args[1] == uintptr(wlDndActionNone) {
					sawRejectActions = true
				}
			case 3:
				sawFinish4 = true
			case 2:
				sawDestroy4 = true
			}
		}
	}
	calls = nil
	callsMu.Unlock()
	if !sawRejectAccept || !sawRejectActions || sawFinish4 || !sawDestroy4 {
		t.Fatalf("Move-only wire calls: rejectAccept=%v rejectActions=%v finish=%v destroy=%v", sawRejectAccept, sawRejectActions, sawFinish4, sawDestroy4)
	}

	// Late source_actions(Move-only) arriving after enter re-evaluates and withdraws accept.
	h.events = nil
	offer4b := uintptr(110)
	seat.dataDeviceEvent(0, []uintptr{offer4b})
	invokeProxy(offer4b, 0, emitCString("text/uri-list"))
	seat.dataDeviceEvent(1, []uintptr{102, 5, 50 * 256, 50 * 256, offer4b})
	invokeProxy(offer4b, 1, uintptr(wlDndActionMove))
	seat.dataDeviceEvent(4, nil)
	callsMu.Lock()
	var sawWithdrawAccept, sawWithdrawActions, sawFinish4b bool
	for _, c := range calls {
		if c.proxy == offer4b {
			if c.op == 0 && len(c.args) >= 2 && c.args[1] == 0 {
				sawWithdrawAccept = true
			}
			if c.op == 4 && c.args[0] == uintptr(wlDndActionNone) && c.args[1] == uintptr(wlDndActionNone) {
				sawWithdrawActions = true
			}
			if c.op == 3 {
				sawFinish4b = true
			}
		}
	}
	calls = nil
	callsMu.Unlock()
	if !sawWithdrawAccept || !sawWithdrawActions || sawFinish4b {
		t.Fatalf("late source_actions Move-only: withdrawAccept=%v withdrawActions=%v finish=%v", sawWithdrawAccept, sawWithdrawActions, sawFinish4b)
	}

	// --- Scenario 5: Copy|Move offer, but compositor selects Move or None -> drop must NOT call handler Drop or finish ---
	for _, chosenAction := range []uint32{wlDndActionMove, wlDndActionNone} {
		h.events = nil
		offer5 := uintptr(105 + uintptr(chosenAction))
		seat.dataDeviceEvent(0, []uintptr{offer5})
		invokeProxy(offer5, 0, emitCString("text/uri-list"))
		invokeProxy(offer5, 1, uintptr(wlDndActionCopy|wlDndActionMove))
		seat.dataDeviceEvent(1, []uintptr{102, 5, 60 * 256, 60 * 256, offer5})
		invokeProxy(offer5, 2, uintptr(chosenAction))
		seat.dataDeviceEvent(4, nil)

		callsMu.Lock()
		var sawFinish5, sawReceive5, sawDestroy5 bool
		for _, c := range calls {
			if c.proxy == offer5 {
				switch c.op {
				case 1:
					sawReceive5 = true
				case 2:
					sawDestroy5 = true
				case 3:
					sawFinish5 = true
				}
			}
		}
		calls = nil
		callsMu.Unlock()
		if sawFinish5 || sawReceive5 || !sawDestroy5 {
			t.Fatalf("action=%d drop wire calls: receive=%v finish=%v destroy=%v", chosenAction, sawReceive5, sawFinish5, sawDestroy5)
		}
		if len(h.events) != 2 || h.events[1].Kind != platform.ExternalDragLeave {
			t.Fatalf("action=%d expected [Move Leave], got %+v", chosenAction, h.events)
		}
	}

	// --- Scenario 6: Compositor selects Copy, but handler rejects Drop -> must NOT call finish ---
	h.events = nil
	h.reply = func(e platform.ExternalDragEvent) platform.DragOperation {
		if e.Kind == platform.ExternalDragDrop {
			return platform.DragNone
		}
		if e.Kind == platform.ExternalDragLeave {
			return platform.DragNone
		}
		return platform.DragCopy
	}
	offer6 := uintptr(109)
	seat.dataDeviceEvent(0, []uintptr{offer6})
	invokeProxy(offer6, 0, emitCString("text/uri-list"))
	invokeProxy(offer6, 1, uintptr(wlDndActionCopy|wlDndActionMove))
	seat.dataDeviceEvent(1, []uintptr{103, 5, 70 * 256, 70 * 256, offer6})
	invokeProxy(offer6, 2, uintptr(wlDndActionCopy))
	pipePayload = "file:///tmp/reject.md\r\n"
	seat.dataDeviceEvent(4, nil)

	deadline = time.Now().Add(2 * time.Second)
	for len(h.events) < 2 && time.Now().Before(deadline) {
		p.mu.Lock()
		q := p.posted
		p.posted = nil
		p.mu.Unlock()
		for _, fn := range q {
			fn()
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(h.events) != 2 || h.events[1].Kind != platform.ExternalDragDrop {
		t.Fatalf("rejected Drop events = %+v", h.events)
	}
	callsMu.Lock()
	var sawFinish6, sawDestroy6 bool
	for _, c := range calls {
		if c.proxy == offer6 {
			if c.op == 3 {
				sawFinish6 = true
			}
			if c.op == 2 {
				sawDestroy6 = true
			}
		}
	}
	calls = nil
	callsMu.Unlock()
	h.reply = origReply
	if sawFinish6 || !sawDestroy6 {
		t.Fatalf("rejected Drop wire calls: finish=%v destroy=%v, want (false, true)", sawFinish6, sawDestroy6)
	}
}

func TestWaylandOpenURLActivationTokenAndTimeout(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent-wl-portal")
	mvBin, err := exec.LookPath("mv")
	if err != nil {
		t.Fatalf("locate mv: %v", err)
	}
	dir := t.TempDir()
	logFile := filepath.Join(dir, "xdg.log")
	tmpLog := logFile + ".tmp"
	script := filepath.Join(dir, "xdg-open")
	scriptBody := fmt.Sprintf("#!/bin/sh\nprintf '%%s|%%s\\n' \"$1\" \"$XDG_ACTIVATION_TOKEN\" > %q && %q -f %q %q\n", tmpLog, mvBin, tmpLog, logFile)
	if err := os.WriteFile(script, []byte(scriptBody), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	// openWithXDGOpen may return after its 150ms confirmation window before
	// the launched script finishes writing; poll for the atomically renamed log.
	waitXDGLog := func(label string) string {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			raw, err := os.ReadFile(logFile)
			if err == nil {
				return strings.TrimSpace(string(raw))
			}
			if !os.IsNotExist(err) || time.Now().After(deadline) {
				t.Fatalf("%s xdg-open log = (%q, %v)", label, string(raw), err)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	var nextID uintptr = 700
	var createdTokenProxy uintptr
	var commitSent, destroySent bool

	p := &Platform{
		wake:            [2]int{-1, -1},
		proxies:         make(map[uintptr]struct{}),
		tokens:          make(map[uintptr]uintptr),
		activationState: activationState{activationManager: 40},
		client: &client{
			version:       func(uintptr) uint32 { return 1 },
			addDispatcher: func(uintptr, uintptr, uintptr, uintptr) int32 { return 0 },
			flush:         func(uintptr) int32 { return 0 },
			marshal: func(proxy uintptr, op uint32, iface *wlInterface, _ uint32, flags uint32, _ *uintptr) uintptr {
				if proxy == 40 && op == 1 && iface != nil {
					nextID++
					createdTokenProxy = nextID
					return nextID
				}
				if proxy == createdTokenProxy && op == 3 {
					commitSent = true
				}
				if proxy == createdTokenProxy && op == 4 && flags == 1 {
					destroySent = true
				}
				return 0
			},
		},
	}
	p.Services = linuxdesktop.New("wayland", p.Post)
	p.input = &input{p: p, seats: map[uint32]*inputSeat{}}
	w := &window{p: p, surface: 11}
	p.windows = map[uintptr]*window{11: w}
	p.input.seats[1] = &inputSeat{input: p.input, proxy: 7, focused: w, serial: inputSerial{value: 55, order: 1, window: w}}

	pumpUntil := func(done func() bool) {
		deadline := time.Now().Add(2 * time.Second)
		for !done() && time.Now().Before(deadline) {
			p.mu.Lock()
			q := p.posted
			p.posted = nil
			p.mu.Unlock()
			for _, fn := range q {
				fn()
			}
			time.Sleep(5 * time.Millisecond)
		}
		if !done() {
			t.Fatal("timed out pumping posted callbacks")
		}
	}

	// 1. Compositor delivers activation token before timeout.
	_ = os.Remove(logFile)
	var gotErr error
	var finished bool
	p.OpenURL(context.Background(), "https://example.com/wl", w, func(err error) {
		gotErr = err
		finished = true
	})
	if !commitSent || createdTokenProxy == 0 {
		t.Fatalf("did not send xdg_activation_token_v1.commit (proxy=%d commit=%v)", createdTokenProxy, commitSent)
	}
	var pin runtime.Pinner
	defer pin.Unpin()
	tokBytes := append([]byte("wl-act-tok-77"), 0)
	pin.Pin(&tokBytes[0])
	fn, ok := listeners.Load(p.tokens[createdTokenProxy])
	if !ok {
		t.Fatal("missing activation token listener")
	}
	fn.(listener)(0, []uintptr{uintptr(unsafe.Pointer(&tokBytes[0]))})
	pumpUntil(func() bool { return finished })
	if gotErr != nil || !destroySent {
		t.Fatalf("OpenURL with token err=%v destroy=%v", gotErr, destroySent)
	}
	if got := waitXDGLog("OpenURL"); got != "https://example.com/wl|wl-act-tok-77" {
		t.Fatalf("xdg-open log = %q, want %q", got, "https://example.com/wl|wl-act-tok-77")
	}

	// 2. Compositor never responds -> timeout fallback completes launch cleanly.
	_ = os.Remove(logFile)
	commitSent, destroySent, finished, gotErr = false, false, false, nil
	createdTokenProxy = 0
	p.OpenFile(context.Background(), "/tmp/wl-file.txt", w, func(err error) {
		gotErr = err
		finished = true
	})
	pumpUntil(func() bool { return finished })
	if gotErr != nil || !destroySent {
		t.Fatalf("timeout fallback OpenFile err=%v destroy=%v", gotErr, destroySent)
	}
	if got := waitXDGLog("OpenFile fallback"); got != "/tmp/wl-file.txt|" {
		t.Fatalf("xdg-open fallback log = %q, want %q", got, "/tmp/wl-file.txt|")
	}

	// 3. RevealFile carries activation token; TrashFile moves to XDG Trash; Share is Unsupported.
	wlBase := t.TempDir()
	sample := filepath.Join(wlBase, "wl-reveal.txt")
	if err := os.WriteFile(sample, []byte("wl-trash"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", filepath.Join(wlBase, "xdg-data"))

	if sup := p.ShareSupport(w); sup != platform.CapabilityUnsupported {
		t.Fatalf("Wayland ShareSupport = %v, want CapabilityUnsupported", sup)
	}

	_ = os.Remove(logFile)
	finished = false
	gotErr = nil
	commitSent, destroySent = false, false
	createdTokenProxy = 0
	p.RevealFile(context.Background(), sample, w, func(err error) {
		gotErr = err
		finished = true
	})
	tok2 := append([]byte("wl-reveal-tok"), 0)
	pin.Pin(&tok2[0])
	fn2, ok := listeners.Load(p.tokens[createdTokenProxy])
	if !ok {
		t.Fatal("missing RevealFile activation token listener")
	}
	fn2.(listener)(0, []uintptr{uintptr(unsafe.Pointer(&tok2[0]))})
	pumpUntil(func() bool { return finished })
	if gotErr != nil || !destroySent {
		t.Fatalf("Wayland RevealFile err=%v destroy=%v", gotErr, destroySent)
	}
	if got, want := waitXDGLog("Wayland RevealFile"), filepath.Dir(sample)+"|wl-reveal-tok"; got != want {
		t.Fatalf("Wayland RevealFile xdg-open log = %q, want %q", got, want)
	}

	finished = false
	gotErr = nil
	p.TrashFile(context.Background(), sample, w, func(err error) {
		gotErr = err
		finished = true
	})
	pumpUntil(func() bool { return finished })
	if gotErr != nil {
		t.Fatalf("Wayland TrashFile err = %v", gotErr)
	}

	finished = false
	gotErr = nil
	p.Share(context.Background(), w, platform.ShareData{Clipboard: platform.ClipboardData{Text: "hi"}}, platform.Rect{}, func(err error) {
		gotErr = err
		finished = true
	})
	pumpUntil(func() bool { return finished })
	if !errors.Is(gotErr, platform.ErrUnsupported) {
		t.Fatalf("Wayland Share err = %v, want ErrUnsupported", gotErr)
	}
}

func TestWaylandExternalDropMultiFormatPortalAndMove(t *testing.T) {
	var pin runtime.Pinner
	t.Cleanup(pin.Unpin)
	emitCString := func(s string) uintptr {
		b := append([]byte(s), 0)
		pin.Pin(&b[0])
		return uintptr(unsafe.Pointer(&b[0]))
	}
	type wireCall struct {
		proxy uintptr
		op    uint32
		args  []uintptr
		str   string
	}
	var callsMu sync.Mutex
	var calls []wireCall
	pipePayloads := map[string][]byte{}
	var payloadsMu sync.Mutex

	p := &Platform{
		wake:    [2]int{-1, -1},
		proxies: make(map[uintptr]struct{}),
		tokens:  make(map[uintptr]uintptr),
		client: &client{
			version:       func(uintptr) uint32 { return 3 },
			addDispatcher: func(uintptr, uintptr, uintptr, uintptr) int32 { return 0 },
			flush:         func(uintptr) int32 { return 0 },
			marshal: func(proxy uintptr, op uint32, _ *wlInterface, _ uint32, _ uint32, args *uintptr) uintptr {
				var copyArgs []uintptr
				if args != nil && proxy >= 200 {
					var argc int
					switch op {
					case 0, 1, 4:
						argc = 2
					}
					if argc > 0 {
						copyArgs = append([]uintptr(nil), unsafe.Slice(args, argc)...)
					}
				}
				var str string
				if proxy >= 200 && op == 0 && len(copyArgs) >= 2 && copyArgs[1] != 0 {
					str = nativeString(copyArgs[1])
				}
				if proxy >= 200 && op == 1 && len(copyArgs) >= 2 {
					str = nativeString(copyArgs[0])
					wfd, dupErr := unix.FcntlInt(copyArgs[1], unix.F_DUPFD_CLOEXEC, 0)
					if dupErr != nil {
						t.Errorf("dup receive pipe fd: %v", dupErr)
					} else {
						payloadsMu.Lock()
						payload := pipePayloads[str]
						payloadsMu.Unlock()
						go writeMockPipePayload(wfd, payload)
					}
				}
				callsMu.Lock()
				calls = append(calls, wireCall{proxy: proxy, op: op, args: copyArgs, str: str})
				callsMu.Unlock()
				return 0
			},
		},
	}

	h := &waylandDragRecorder{}
	w := &window{p: p, handler: h, surface: 5, width: 400, height: 300}
	p.windows = map[uintptr]*window{5: w}
	p.input = &input{p: p, seats: map[uint32]*inputSeat{}}
	seat := &inputSeat{input: p.input, proxy: 7, seatClipboard: seatClipboard{dataDevice: 8, offers: make(map[uintptr]*selectionOffer)}}
	p.input.seats[1] = seat

	invokeProxy := func(proxy uintptr, op uint32, args ...uintptr) {
		fn, ok := listeners.Load(p.tokens[proxy])
		if !ok {
			t.Fatalf("missing listener for proxy %d", proxy)
		}
		fn.(listener)(op, args)
	}
	drainPosted := func(wantEvents int) {
		deadline := time.Now().Add(2 * time.Second)
		for len(h.events) < wantEvents && time.Now().Before(deadline) {
			p.mu.Lock()
			q := p.posted
			p.posted = nil
			p.mu.Unlock()
			for _, fn := range q {
				fn()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	// 1. Portal FileTransfer + HTML + Custom multi-format drop.
	var gotPortalKey string
	p.portalFileTransferHook = func(_ context.Context, key string) ([]string, bool, error) {
		gotPortalKey = key
		return []string{"/run/user/1000/doc/42/report.pdf"}, true, nil
	}
	payloadsMu.Lock()
	pipePayloads[clipboardFileTransfer] = []byte("ft-transfer-42\n")
	pipePayloads[clipboardURIList] = []byte("file:///tmp/fallback.txt\r\n")
	pipePayloads[clipboardHTML] = []byte("<em>Rich</em>")
	pipePayloads["application/x-ambi-wl"] = []byte{0xde, 0xad, 0xbe, 0xef}
	payloadsMu.Unlock()

	h.reply = func(e platform.ExternalDragEvent) platform.DragOperation {
		if e.Kind == platform.ExternalDragLeave {
			return platform.DragNone
		}
		return platform.DragCopy
	}
	offer1 := uintptr(201)
	seat.dataDeviceEvent(0, []uintptr{offer1})
	invokeProxy(offer1, 0, emitCString(clipboardFileTransfer))
	invokeProxy(offer1, 0, emitCString(clipboardURIList))
	invokeProxy(offer1, 0, emitCString(clipboardHTML))
	invokeProxy(offer1, 0, emitCString("application/x-ambi-wl"))
	invokeProxy(offer1, 1, uintptr(wlDndActionCopy))
	seat.dataDeviceEvent(1, []uintptr{10, 5, 50 * 256, 60 * 256, offer1})
	invokeProxy(offer1, 2, uintptr(wlDndActionCopy))
	seat.dataDeviceEvent(4, nil)
	drainPosted(2)

	if len(h.events) != 2 || h.events[1].Kind != platform.ExternalDragDrop {
		t.Fatalf("portal multi-format events = %+v", h.events)
	}
	d1 := h.events[1].Data
	if gotPortalKey != "ft-transfer-42" || !reflect.DeepEqual(d1.Files, []string{"/run/user/1000/doc/42/report.pdf"}) ||
		d1.HTML != "<em>Rich</em>" || !bytes.Equal(d1.Custom["application/x-ambi-wl"], []byte{0xde, 0xad, 0xbe, 0xef}) {
		t.Fatalf("portal multi-format drop data = %+v (portalKey=%q)", d1, gotPortalKey)
	}
	callsMu.Lock()
	for _, c := range calls {
		if c.proxy == offer1 && c.op == 1 && c.str == clipboardURIList {
			t.Errorf("portal success must not open secondary %s pipe", clipboardURIList)
		}
	}
	calls = nil
	callsMu.Unlock()

	// 2. Non-file multi-format offer allows DragMove and sends wl_data_offer.finish.
	h.events = nil
	callsMu.Lock()
	calls = nil
	callsMu.Unlock()
	p.portalFileTransferHook = nil
	payloadsMu.Lock()
	pipePayloads[clipboardHTML] = []byte("<p>Move me</p>")
	pipePayloads["application/x-ambi-wl"] = []byte{1, 2}
	payloadsMu.Unlock()
	h.reply = func(e platform.ExternalDragEvent) platform.DragOperation {
		if e.Kind == platform.ExternalDragLeave {
			return platform.DragNone
		}
		if e.Allowed&platform.DragMove != 0 {
			return platform.DragMove
		}
		return platform.DragCopy
	}
	offer2 := uintptr(202)
	seat.dataDeviceEvent(0, []uintptr{offer2})
	invokeProxy(offer2, 0, emitCString(clipboardHTML))
	invokeProxy(offer2, 0, emitCString("application/x-ambi-wl"))
	invokeProxy(offer2, 1, uintptr(wlDndActionMove))
	seat.dataDeviceEvent(1, []uintptr{11, 5, 40 * 256, 40 * 256, offer2})
	invokeProxy(offer2, 2, uintptr(wlDndActionMove))
	seat.dataDeviceEvent(4, nil)
	drainPosted(2)

	if len(h.events) != 2 || h.events[1].Kind != platform.ExternalDragDrop || h.events[1].Data.HTML != "<p>Move me</p>" {
		t.Fatalf("Move multi-format drop = %+v", h.events)
	}
	callsMu.Lock()
	sawFinish2 := false
	for _, c := range calls {
		if c.proxy == offer2 && c.op == 3 {
			sawFinish2 = true
		}
	}
	callsMu.Unlock()
	if !sawFinish2 {
		t.Fatalf("non-file Move drop did not send wl_data_offer.finish")
	}

	// 3. Oversized (>16 MiB) custom pipe aborts via ReadLimited and emits Leave without finish.
	h.events = nil
	callsMu.Lock()
	calls = nil
	callsMu.Unlock()
	payloadsMu.Lock()
	pipePayloads["application/x-ambi-wl"] = bytes.Repeat([]byte{'z'}, platform.MaxDataPackageBytes+1)
	payloadsMu.Unlock()
	offer3 := uintptr(203)
	seat.dataDeviceEvent(0, []uintptr{offer3})
	invokeProxy(offer3, 0, emitCString("application/x-ambi-wl"))
	invokeProxy(offer3, 1, uintptr(wlDndActionCopy))
	seat.dataDeviceEvent(1, []uintptr{12, 5, 20 * 256, 20 * 256, offer3})
	invokeProxy(offer3, 2, uintptr(wlDndActionCopy))
	seat.dataDeviceEvent(4, nil)
	drainPosted(2)

	if len(h.events) != 2 || h.events[1].Kind != platform.ExternalDragLeave {
		t.Fatalf("oversized Wayland drop events = %+v, want [Move Leave]", h.events)
	}
	callsMu.Lock()
	sawFinish3 := false
	for _, c := range calls {
		if c.proxy == offer3 && c.op == 3 {
			sawFinish3 = true
		}
	}
	callsMu.Unlock()
	if sawFinish3 {
		t.Fatalf("oversized Wayland drop unexpectedly sent wl_data_offer.finish")
	}

	// 4. Mixed Files+Text allows DragMove and delivers both.
	h.events = nil
	callsMu.Lock()
	calls = nil
	callsMu.Unlock()
	payloadsMu.Lock()
	pipePayloads[clipboardURIList] = []byte("file:///tmp/mixed.txt\r\n")
	pipePayloads[clipboardTextPlain] = []byte("mixed-wl-text")
	payloadsMu.Unlock()
	offer4 := uintptr(204)
	seat.dataDeviceEvent(0, []uintptr{offer4})
	invokeProxy(offer4, 0, emitCString(clipboardURIList))
	invokeProxy(offer4, 0, emitCString(clipboardTextPlain))
	invokeProxy(offer4, 1, uintptr(wlDndActionCopy|wlDndActionMove))
	seat.dataDeviceEvent(1, []uintptr{13, 5, 25 * 256, 25 * 256, offer4})
	invokeProxy(offer4, 2, uintptr(wlDndActionMove))
	seat.dataDeviceEvent(4, nil)
	drainPosted(2)
	if len(h.events) != 2 || h.events[1].Kind != platform.ExternalDragDrop ||
		len(h.events[1].Data.Files) != 1 || h.events[1].Data.Text != "mixed-wl-text" {
		t.Fatalf("mixed Files+Text drop = %+v", h.events)
	}
	callsMu.Lock()
	sawFinish4 := false
	for _, c := range calls {
		if c.proxy == offer4 && c.op == 3 {
			sawFinish4 = true
		}
	}
	callsMu.Unlock()
	if !sawFinish4 {
		t.Fatalf("mixed Files+Text Move drop did not send wl_data_offer.finish")
	}

	// 5. Partial oversized custom + valid HTML still delivers HTML in DnD.
	h.events = nil
	payloadsMu.Lock()
	pipePayloads[clipboardHTML] = []byte("<i>survive</i>")
	pipePayloads["application/x-ambi-wl"] = bytes.Repeat([]byte{'q'}, platform.MaxDataPackageBytes+1)
	payloadsMu.Unlock()
	offer5 := uintptr(205)
	seat.dataDeviceEvent(0, []uintptr{offer5})
	invokeProxy(offer5, 0, emitCString(clipboardHTML))
	invokeProxy(offer5, 0, emitCString("application/x-ambi-wl"))
	invokeProxy(offer5, 1, uintptr(wlDndActionCopy))
	seat.dataDeviceEvent(1, []uintptr{14, 5, 30 * 256, 30 * 256, offer5})
	invokeProxy(offer5, 2, uintptr(wlDndActionCopy))
	seat.dataDeviceEvent(4, nil)
	drainPosted(2)
	if len(h.events) != 2 || h.events[1].Kind != platform.ExternalDragDrop ||
		h.events[1].Data.HTML != "<i>survive</i>" || len(h.events[1].Data.Custom) != 0 {
		t.Fatalf("partial oversized DnD = %+v", h.events)
	}

	// 6. Portal unhandled falls back sequentially to text/uri-list, and 0-byte custom is skipped cleanly.
	h.events = nil
	p.portalFileTransferHook = func(_ context.Context, _ string) ([]string, bool, error) {
		return nil, false, nil
	}
	payloadsMu.Lock()
	pipePayloads[clipboardFileTransfer] = []byte("ft-unused\n")
	pipePayloads[clipboardURIList] = []byte("file:///tmp/fallback-seq.txt\r\n")
	pipePayloads[clipboardTextPlain] = []byte("text-with-empty-custom")
	pipePayloads["application/x-empty-wl"] = nil
	payloadsMu.Unlock()
	offer6 := uintptr(206)
	seat.dataDeviceEvent(0, []uintptr{offer6})
	invokeProxy(offer6, 0, emitCString(clipboardFileTransfer))
	invokeProxy(offer6, 0, emitCString(clipboardURIList))
	invokeProxy(offer6, 0, emitCString(clipboardTextPlain))
	invokeProxy(offer6, 0, emitCString("application/x-empty-wl"))
	invokeProxy(offer6, 1, uintptr(wlDndActionCopy))
	seat.dataDeviceEvent(1, []uintptr{15, 5, 30 * 256, 30 * 256, offer6})
	invokeProxy(offer6, 2, uintptr(wlDndActionCopy))
	seat.dataDeviceEvent(4, nil)
	drainPosted(2)
	if len(h.events) != 2 || h.events[1].Kind != platform.ExternalDragDrop ||
		!reflect.DeepEqual(h.events[1].Data.Files, []string{"/tmp/fallback-seq.txt"}) ||
		h.events[1].Data.Text != "text-with-empty-custom" || len(h.events[1].Data.Custom) != 0 {
		t.Fatalf("portal fallback + 0-byte custom = %+v", h.events)
	}

	// 7. ReadClipboardData (non-DnD) tolerates unrelated soft errors (both portal/format
	//    soft errors and bad fallback payloads) when sibling formats succeed, reports
	//    soft errors when no format succeeds, and rejects >64 custom MIMEs before pipes.
	p.dataDeviceManager = 9
	seat.focused = w
	payloadsMu.Lock()
	pipePayloads[clipboardTextPlain] = []byte("clip-ok")
	pipePayloads[clipboardGnomeFiles] = []byte("bad-gnome-payload")
	pipePayloads[clipboardFileTransfer] = []byte("invalid\nkey\n")
	payloadsMu.Unlock()
	offerClip := uintptr(207)
	seat.dataDeviceEvent(0, []uintptr{offerClip})
	invokeProxy(offerClip, 0, emitCString(clipboardTextPlain))
	invokeProxy(offerClip, 0, emitCString(clipboardGnomeFiles))
	invokeProxy(offerClip, 0, emitCString(clipboardFileTransfer))
	seat.dataDeviceEvent(5, []uintptr{offerClip})
	clipResCh := make(chan struct {
		d   platform.ClipboardData
		err error
	}, 1)
	p.ReadClipboardData(platform.ClipboardText|platform.ClipboardFiles, func(d platform.ClipboardData, err error) {
		clipResCh <- struct {
			d   platform.ClipboardData
			err error
		}{d, err}
	})
	deadline := time.Now().Add(2 * time.Second)
	for len(clipResCh) == 0 && time.Now().Before(deadline) {
		p.mu.Lock()
		q := p.posted
		p.posted = nil
		p.mu.Unlock()
		for _, fn := range q {
			fn()
		}
		time.Sleep(5 * time.Millisecond)
	}
	resClip := <-clipResCh
	if resClip.err != nil || resClip.d.Text != "clip-ok" || len(resClip.d.Files) != 0 {
		t.Fatalf("ReadClipboardData partial soft error = (%+v, %v)", resClip.d, resClip.err)
	}

	// Only a soft-failing format with empty result surfaces the soft error.
	offerSoftOnly := uintptr(209)
	seat.dataDeviceEvent(0, []uintptr{offerSoftOnly})
	invokeProxy(offerSoftOnly, 0, emitCString(clipboardFileTransfer))
	seat.dataDeviceEvent(5, []uintptr{offerSoftOnly})
	p.ReadClipboardData(platform.ClipboardFiles, func(d platform.ClipboardData, err error) {
		clipResCh <- struct {
			d   platform.ClipboardData
			err error
		}{d, err}
	})
	deadline = time.Now().Add(2 * time.Second)
	for len(clipResCh) == 0 && time.Now().Before(deadline) {
		p.mu.Lock()
		q := p.posted
		p.posted = nil
		p.mu.Unlock()
		for _, fn := range q {
			fn()
		}
		time.Sleep(5 * time.Millisecond)
	}
	resSoftOnly := <-clipResCh
	if resSoftOnly.err == nil {
		t.Fatalf("ReadClipboardData soft-only failure = (%+v, nil), want soft error", resSoftOnly.d)
	}

	// 8. ClipboardURLs avoids opening secondary uri-list pipe when portal/gnome is present,
	//    and propagates ErrDataTooLarge when reading an oversized text/uri-list as URLs only.
	callsMu.Lock()
	calls = nil
	callsMu.Unlock()
	offerURLPortal := uintptr(210)
	seat.dataDeviceEvent(0, []uintptr{offerURLPortal})
	invokeProxy(offerURLPortal, 0, emitCString(clipboardFileTransfer))
	invokeProxy(offerURLPortal, 0, emitCString(clipboardURIList))
	seat.dataDeviceEvent(5, []uintptr{offerURLPortal})
	p.ReadClipboardData(platform.ClipboardURLs, func(d platform.ClipboardData, err error) {
		clipResCh <- struct {
			d   platform.ClipboardData
			err error
		}{d, err}
	})
	deadline = time.Now().Add(2 * time.Second)
	for len(clipResCh) == 0 && time.Now().Before(deadline) {
		p.mu.Lock()
		q := p.posted
		p.posted = nil
		p.mu.Unlock()
		for _, fn := range q {
			fn()
		}
		time.Sleep(5 * time.Millisecond)
	}
	resURLPortal := <-clipResCh
	if resURLPortal.err != nil || len(resURLPortal.d.URLs) != 0 {
		t.Fatalf("ClipboardURLs with portal present = (%+v, %v)", resURLPortal.d, resURLPortal.err)
	}
	callsMu.Lock()
	for _, c := range calls {
		if c.proxy == offerURLPortal && c.op == 1 && c.str == clipboardURIList {
			t.Errorf("ClipboardURLs with portal present opened unexpected %s pipe", clipboardURIList)
		}
	}
	callsMu.Unlock()

	payloadsMu.Lock()
	pipePayloads[clipboardURIList] = bytes.Repeat([]byte("a"), platform.MaxDataPackageBytes+1)
	payloadsMu.Unlock()
	offerURLHuge := uintptr(211)
	seat.dataDeviceEvent(0, []uintptr{offerURLHuge})
	invokeProxy(offerURLHuge, 0, emitCString(clipboardURIList))
	seat.dataDeviceEvent(5, []uintptr{offerURLHuge})
	p.ReadClipboardData(platform.ClipboardURLs, func(d platform.ClipboardData, err error) {
		clipResCh <- struct {
			d   platform.ClipboardData
			err error
		}{d, err}
	})
	deadline = time.Now().Add(2 * time.Second)
	for len(clipResCh) == 0 && time.Now().Before(deadline) {
		p.mu.Lock()
		q := p.posted
		p.posted = nil
		p.mu.Unlock()
		for _, fn := range q {
			fn()
		}
		time.Sleep(5 * time.Millisecond)
	}
	resURLHuge := <-clipResCh
	if !errors.Is(resURLHuge.err, platform.ErrDataTooLarge) {
		t.Fatalf("ClipboardURLs oversized uri-list err = %v, want ErrDataTooLarge", resURLHuge.err)
	}

	callsMu.Lock()
	calls = nil
	callsMu.Unlock()
	offerMany := uintptr(208)
	seat.dataDeviceEvent(0, []uintptr{offerMany})
	for i := range platform.MaxCustomFormatsPerPackage + 1 {
		invokeProxy(offerMany, 0, emitCString(fmt.Sprintf("application/x-many-%02d", i)))
	}
	seat.dataDeviceEvent(5, []uintptr{offerMany})
	p.ReadClipboardData(platform.ClipboardCustom, func(d platform.ClipboardData, err error) {
		clipResCh <- struct {
			d   platform.ClipboardData
			err error
		}{d, err}
	})
	deadline = time.Now().Add(2 * time.Second)
	for len(clipResCh) == 0 && time.Now().Before(deadline) {
		p.mu.Lock()
		q := p.posted
		p.posted = nil
		p.mu.Unlock()
		for _, fn := range q {
			fn()
		}
		time.Sleep(5 * time.Millisecond)
	}
	resMany := <-clipResCh
	if !errors.Is(resMany.err, platform.ErrDataTooLarge) {
		t.Fatalf(">64 custom ReadClipboardData err = %v, want ErrDataTooLarge", resMany.err)
	}
	callsMu.Lock()
	for _, c := range calls {
		if c.proxy == offerMany && c.op == 1 {
			t.Errorf(">64 custom opened unexpected pipe for %q", c.str)
		}
	}
	callsMu.Unlock()
}

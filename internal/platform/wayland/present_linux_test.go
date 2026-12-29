//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxwpe"
)

type mockMarshalCall struct {
	proxy uintptr
	op    uint32
	iface string
	args  []uintptr
	ret   uintptr
}

type mockQueuedEvent struct {
	proxy uintptr
	op    uint32
	args  []uintptr
}

type mockWaylandClient struct {
	nextID atomic.Uintptr

	mu           sync.Mutex
	wrappers     map[uintptr]uintptr // wrapper -> target proxy
	proxyQueue   map[uintptr]uintptr // proxy -> queue
	queues       map[uintptr][]mockQueuedEvent
	listenerIDs  map[uintptr]uintptr
	destroyed    map[uintptr]int
	calls        []mockMarshalCall
	presentation uintptr
	surface      uintptr
	xdg          uintptr
	viewport     uintptr

	prepareReadRet      int32
	prepareReadQueueRet int32
	prepareReadCalls    int
	prepareQueueCalls   int
	cancelReadCalls     int
	disconnectCalls     int
}

func newMockWaylandClient() *mockWaylandClient {
	m := &mockWaylandClient{
		wrappers:    make(map[uintptr]uintptr),
		proxyQueue:  make(map[uintptr]uintptr),
		queues:      make(map[uintptr][]mockQueuedEvent),
		listenerIDs: make(map[uintptr]uintptr),
		destroyed:   make(map[uintptr]int),
	}
	m.nextID.Store(100)
	return m
}

func (m *mockWaylandClient) client() *client {
	return &client{
		disconnect: func(uintptr) {
			m.mu.Lock()
			m.disconnectCalls++
			m.mu.Unlock()
		},
		prepareRead: func(uintptr) int32 {
			m.mu.Lock()
			m.prepareReadCalls++
			ret := m.prepareReadRet
			m.mu.Unlock()
			return ret
		},
		prepareReadQueue: func(uintptr, uintptr) int32 {
			m.mu.Lock()
			m.prepareQueueCalls++
			ret := m.prepareReadQueueRet
			m.mu.Unlock()
			return ret
		},
		cancelRead: func(uintptr) {
			m.mu.Lock()
			m.cancelReadCalls++
			m.mu.Unlock()
		},
		version: func(uintptr) uint32 { return 6 },
		marshal: func(proxy uintptr, op uint32, iface *wlInterface, _, flags uint32, args *uintptr) uintptr {
			m.mu.Lock()
			target := proxy
			if tProxy, ok := m.wrappers[proxy]; ok {
				target = tProxy
			}
			argc := 0
			if args != nil {
				switch target {
				case m.presentation:
					if op == 1 {
						argc = 2
					}
				case m.surface:
					switch op {
					case 1:
						argc = 3
					case 3, 8:
						argc = 1
					}
				case m.xdg:
					switch op {
					case 3:
						argc = 4
					case 4:
						argc = 1
					}
				case m.viewport:
					if op == 2 {
						argc = 2
					}
				}
			}
			var copiedArgs []uintptr
			if argc > 0 {
				copiedArgs = slices.Clone(unsafe.Slice(args, argc))
			}
			var ifaceName string
			var ret uintptr
			if iface != nil {
				ifaceName = "new"
				ret = m.nextID.Add(1)
			} else if flags == 1 {
				ifaceName = "destroy"
			}
			if ret != 0 {
				if q := m.proxyQueue[proxy]; q != 0 {
					m.proxyQueue[ret] = q
				}
			}
			m.calls = append(m.calls, mockMarshalCall{
				proxy: proxy, op: op, iface: ifaceName, args: copiedArgs, ret: ret,
			})
			m.mu.Unlock()
			return ret
		},
		addDispatcher: func(proxy, _, _, userData uintptr) int32 {
			m.mu.Lock()
			m.listenerIDs[proxy] = userData
			m.mu.Unlock()
			return 0
		},
		destroyProxy: func(proxy uintptr) {
			m.mu.Lock()
			delete(m.listenerIDs, proxy)
			delete(m.proxyQueue, proxy)
			m.destroyed[proxy]++
			m.mu.Unlock()
		},
		createQueue: func(uintptr) uintptr {
			q := m.nextID.Add(1)
			m.mu.Lock()
			m.queues[q] = nil
			m.mu.Unlock()
			return q
		},
		destroyQueue: func(q uintptr) {
			m.mu.Lock()
			delete(m.queues, q)
			m.destroyed[q]++
			m.mu.Unlock()
		},
		dispatchQueuePending: func(_ uintptr, q uintptr) int32 {
			m.mu.Lock()
			evs := m.queues[q]
			m.queues[q] = nil
			m.mu.Unlock()
			for _, ev := range evs {
				m.mu.Lock()
				id := m.listenerIDs[ev.proxy]
				m.mu.Unlock()
				if id == 0 {
					continue
				}
				if fn, ok := listeners.Load(id); ok {
					fn.(listener)(ev.op, ev.args)
				}
			}
			return 0
		},
		createWrapper: func(target uintptr) uintptr {
			w := m.nextID.Add(1)
			m.mu.Lock()
			m.wrappers[w] = target
			m.mu.Unlock()
			return w
		},
		destroyWrapper: func(wrapper uintptr) {
			m.mu.Lock()
			delete(m.wrappers, wrapper)
			delete(m.proxyQueue, wrapper)
			m.destroyed[wrapper]++
			m.mu.Unlock()
		},
		setQueue: func(proxy, q uintptr) {
			m.mu.Lock()
			m.proxyQueue[proxy] = q
			m.mu.Unlock()
		},
	}
}

func (m *mockWaylandClient) enqueue(proxy uintptr, op uint32, args ...uintptr) {
	m.mu.Lock()
	q := m.proxyQueue[proxy]
	if q != 0 {
		m.queues[q] = append(m.queues[q], mockQueuedEvent{proxy: proxy, op: op, args: args})
	}
	m.mu.Unlock()
}

type testPresentHandler struct {
	platform.Handler
	mu         sync.Mutex
	closed     int
	visibility []bool
	onClosed   func()
}

func (h *testPresentHandler) VisibilityChanged(v bool) {
	h.mu.Lock()
	h.visibility = append(h.visibility, v)
	h.mu.Unlock()
}

func (h *testPresentHandler) Closed() {
	h.mu.Lock()
	h.closed++
	fn := h.onClosed
	h.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func newTestWaylandWindow(mc *mockWaylandClient) (*Platform, *window, *testPresentHandler) {
	mc.mu.Lock()
	mc.presentation = 10
	mc.surface = 30
	mc.xdg = 31
	mc.viewport = 32
	mc.mu.Unlock()

	c := mc.client()
	p := &Platform{
		client:         c,
		display:        1,
		presentation:   10,
		globals:        make(map[uint32]string),
		outputs:        make(map[uintptr]*output),
		windows:        make(map[uintptr]*window),
		proxies:        make(map[uintptr]struct{}),
		tokens:         make(map[uintptr]uintptr),
		feedbackTokens: make(map[uintptr]uintptr),
		wake:           [2]int{-1, -1},
	}
	p.feedbackQueue = c.createQueue(p.display)
	p.presentationWrapper = p.newWrapper(p.presentation)
	p.activationManager = 20
	p.input = &input{p: p, seats: make(map[uint32]*inputSeat)}
	p.proxies[1] = struct{}{}
	p.tokens[1] = 999

	h := &testPresentHandler{}
	surface := uintptr(30)
	w := &window{
		p:        p,
		handler:  h,
		xdg:      31,
		surface:  surface,
		viewport: 32,
		width:    800,
		height:   600,
		scale:    2,
		outputs:  map[uintptr]bool{40: true},
		feedback: make(map[uintptr]bool),
	}
	w.surfaceWrapper = p.newWrapper(surface)
	w.pacing.configure(time.Now(), false)
	p.windows[surface] = w
	return p, w, h
}

func drainPosted(p *Platform) {
	for {
		p.mu.Lock()
		q := p.posted
		p.posted = nil
		p.mu.Unlock()
		if len(q) == 0 {
			return
		}
		for _, fn := range q {
			fn()
		}
	}
}

func setTestPendingConfigure(w *window, serial uint32) {
	w.configureSeq++
	w.current.seq = w.configureSeq
	w.current.serial = serial
	w.current.hasSerial = true
}

func TestWaylandPresentationControllerConcurrentFeedback(t *testing.T) {
	mc := newMockWaylandClient()
	p, w, _ := newTestWaylandWindow(mc)
	defer func() {
		drainPosted(p)
		p.feedbackMu.Lock()
		for proxy := range p.feedbackTokens {
			p.destroyFeedbackLocked(proxy)
		}
		p.feedbackMu.Unlock()
	}()

	if w.Target().Presentation != nil {
		t.Fatal("SurfaceTarget.Presentation must be nil when PresentationController is implemented")
	}

	p.presentationClockID = 1
	p.hasPresentationClockID = true
	p.clockNow = func(int32) (int64, error) { return 10_000_000_000, nil }

	// Skipped frame before any render-thread BeforePresent must not mark hasBuffer or clear pending ack.
	setTestPendingConfigure(w, 7)
	w.pendingActivation = "startup-token"
	skippedPF := w.PreparePresent()
	if skippedPF == nil || w.inFlightPresents != 1 {
		t.Fatalf("PreparePresent failed: pf=%v inFlight=%d", skippedPF, w.inFlightPresents)
	}
	w.CompletePresent(skippedPF, false)
	if w.hasBuffer || !w.hasPendingAck() || w.inFlightPresents != 0 || w.pendingActivation != "startup-token" {
		t.Fatalf("skipped frame mutated state: hasBuffer=%v ackPending=%v inFlight=%d token=%q",
			w.hasBuffer, w.hasPendingAck(), w.inFlightPresents, w.pendingActivation)
	}

	// Run 20 frames across separate UI and render goroutines with concurrent feedback dispatch.
	const frames = 20
	for i := range frames {
		w.width = int32(800 + i)
		setTestPendingConfigure(w, uint32(100+i))
		mc.mu.Lock()
		startCalls := len(mc.calls)
		mc.mu.Unlock()

		pf := w.PreparePresent()
		if pf == nil {
			t.Fatalf("frame %d: PreparePresent returned nil", i)
		}
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			pf.BeforePresent()
		}()
		wg.Wait()

		// Inspect calls issued during BeforePresent and verify wrappers & raw surface args.
		mc.mu.Lock()
		newCalls := slices.Clone(mc.calls[startCalls:])
		mc.mu.Unlock()
		var cbProxy, fbProxy uintptr
		for _, call := range newCalls {
			if call.iface != "new" {
				continue
			}
			if call.proxy == w.surfaceWrapper && call.op == 3 {
				cbProxy = call.ret
			}
			if call.proxy == p.presentationWrapper && call.op == 1 {
				fbProxy = call.ret
				if call.args[0] != w.surface {
					t.Fatalf("frame %d: wp_presentation.feedback passed proxy %d, want raw surface %d", i, call.args[0], w.surface)
				}
			}
		}
		if cbProxy == 0 || fbProxy == 0 {
			t.Fatalf("frame %d: missing feedback proxies cb=%d fb=%d", i, cbProxy, fbProxy)
		}
		mc.mu.Lock()
		cbQ := mc.proxyQueue[cbProxy]
		fbQ := mc.proxyQueue[fbProxy]
		mc.mu.Unlock()
		if cbQ != p.feedbackQueue || fbQ != p.feedbackQueue {
			t.Fatalf("frame %d: feedback proxies not bound to feedbackQueue", i)
		}

		// Deliver feedback events through feedbackQueue only.
		mc.enqueue(cbProxy, 0, 1)
		mc.enqueue(fbProxy, 0, 40) // sync_output
		if i%2 == 0 {
			mc.enqueue(fbProxy, 1, 0, 10, 2_000_000, 16_666_667, 0, 0, 0) // presented
		} else {
			mc.enqueue(fbProxy, 2) // discarded
		}
		if p.client.dispatchQueuePending(p.display, p.feedbackQueue) < 0 {
			t.Fatalf("frame %d: dispatchQueuePending failed", i)
		}

		w.CompletePresent(pf, true)
		drainPosted(p)
		if !w.hasBuffer || w.hasPendingAck() || w.inFlightPresents != 0 {
			t.Fatalf("frame %d: post-CompletePresent state invalid: hasBuffer=%v ackPending=%v inFlight=%d",
				i, w.hasBuffer, w.hasPendingAck(), w.inFlightPresents)
		}
		if i == 0 && w.pendingActivation != "" {
			t.Fatalf("afterInitialPresent did not consume pendingActivation, left %q", w.pendingActivation)
		}
	}

	// Verify UI-only proxy/token maps were never polluted by render-thread feedback creation.
	if len(p.proxies) != 1 || len(p.tokens) != 1 || p.tokens[1] != 999 {
		t.Fatalf("UI proxy maps modified by feedback path: proxies=%v tokens=%v", p.proxies, p.tokens)
	}
	p.feedbackMu.Lock()
	leftoverFeedback := len(p.feedbackTokens)
	p.feedbackMu.Unlock()
	if leftoverFeedback != 0 {
		t.Fatalf("expected all feedback tokens cleaned up, got %d", leftoverFeedback)
	}
}

func TestWaylandHideActivateUnmapDeferred(t *testing.T) {
	mc := newMockWaylandClient()
	_, w, _ := newTestWaylandWindow(mc)
	w.hasBuffer = true

	countNullAttach := func() int {
		mc.mu.Lock()
		defer mc.mu.Unlock()
		n := 0
		for _, c := range mc.calls {
			if c.proxy == w.surface && c.op == 1 && len(c.args) > 0 && c.args[0] == 0 {
				n++
			}
		}
		return n
	}

	// 1. Hide during in-flight present defers unmap; Activate before CompletePresent cancels it.
	pf1 := w.PreparePresent()
	w.Hide()
	if !w.unmapDeferred || !w.hasBuffer || countNullAttach() != 0 {
		t.Fatalf("Hide during in-flight present unmapped early: deferred=%v hasBuffer=%v nullAttaches=%d",
			w.unmapDeferred, w.hasBuffer, countNullAttach())
	}
	w.Activate()
	if w.unmapDeferred || w.hidden {
		t.Fatalf("Activate did not cancel unmapDeferred: deferred=%v hidden=%v", w.unmapDeferred, w.hidden)
	}
	w.CompletePresent(pf1, true)
	if !w.hasBuffer || countNullAttach() != 0 {
		t.Fatalf("CompletePresent unmapped after Activate canceled unmapDeferred")
	}

	// 2. Hide during in-flight present without Activate performs deferred unmap on CompletePresent.
	pf2 := w.PreparePresent()
	w.Hide()
	if !w.unmapDeferred || countNullAttach() != 0 {
		t.Fatalf("expected unmapDeferred before CompletePresent")
	}
	w.CompletePresent(pf2, true)
	if w.unmapDeferred || w.hasBuffer || countNullAttach() != 1 {
		t.Fatalf("CompletePresent did not execute deferred unmap: deferred=%v hasBuffer=%v nullAttaches=%d",
			w.unmapDeferred, w.hasBuffer, countNullAttach())
	}
}

func TestWaylandDeferredDestroy(t *testing.T) {
	mc := newMockWaylandClient()
	p, w, h := newTestWaylandWindow(mc)

	var release func()
	h.onClosed = func() {
		release = w.HoldDestroy()
	}

	w.Close()
	if !w.closed || w.destroyed || w.surfaceWrapper == 0 || release == nil {
		t.Fatalf("Close did not defer destruction cleanly: closed=%v destroyed=%v wrapper=%d release=%v",
			w.closed, w.destroyed, w.surfaceWrapper, release != nil)
	}
	if _, ok := p.windows[w.surface]; ok {
		t.Fatal("window remained in p.windows after Close before DeferredDestroy release")
	}

	// Verify late BeforePresent calls skip feedback creation once feedbackDisabled is set.
	pfLate := &waylandPresentFrame{
		w: w, xdg: w.xdg, surface: w.surface, surfaceWrapper: w.surfaceWrapper,
		presentation: p.presentationWrapper, width: w.width, height: w.height,
	}
	pfLate.BeforePresent()
	p.feedbackMu.Lock()
	tokensWhileClosed := len(p.feedbackTokens)
	p.feedbackMu.Unlock()
	if tokensWhileClosed != 0 {
		t.Fatalf("created feedback proxy after Close: %d", tokensWhileClosed)
	}

	// Release twice from another goroutine, then process posted callback on UI thread.
	wrapper := w.surfaceWrapper
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		release()
		release()
	}()
	wg.Wait()

	drainPosted(p)
	if !w.destroyed || w.surfaceWrapper != 0 {
		t.Fatalf("finishDestroy did not run after release: destroyed=%v wrapper=%d", w.destroyed, w.surfaceWrapper)
	}
	if _, ok := p.windows[w.surface]; ok {
		t.Fatal("window still present in p.windows after deferred destroy")
	}
	mc.mu.Lock()
	destroyedWrapper := mc.destroyed[wrapper]
	mc.mu.Unlock()
	if destroyedWrapper != 1 {
		t.Fatalf("surfaceWrapper destroy count = %d, want 1", destroyedWrapper)
	}
}

func TestWaylandPresentationClockConversion(t *testing.T) {
	base := time.Unix(1000, 0)
	readClock := func(clockID int32) (int64, error) {
		if clockID != 1 {
			t.Fatalf("unexpected clockID %d", clockID)
		}
		return 5_000_000_000, nil
	}

	at, ok := presentationTime(base, 1, 0, 5, 2_000_000, readClock)
	if !ok || !at.Equal(base.Add(2*time.Millisecond)) {
		t.Fatalf("positive delta conversion = (%v, %v), want %v", at, ok, base.Add(2*time.Millisecond))
	}
	atPast, ok := presentationTime(base, 1, 0, 4, 996_000_000, readClock)
	if !ok || !atPast.Equal(base.Add(-4*time.Millisecond)) {
		t.Fatalf("negative delta conversion = (%v, %v), want %v", atPast, ok, base.Add(-4*time.Millisecond))
	}
	if _, ok := presentationTime(base, 1, 0, 5, 1_000_000_000, readClock); ok {
		t.Fatal("accepted invalid nsec >= 1s")
	}

	// Verify monotonic vblank target grid and reset on discard/output change.
	const outA uintptr = 40
	entered := map[uintptr]bool{outA: true}
	var c outputClock
	interval := 16 * time.Millisecond
	c.presentedAt(outA, uint32(interval), base.Add(-10*time.Millisecond), entered)
	t1 := c.nextTarget(base)
	want1 := base.Add(6 * time.Millisecond)
	if !t1.Equal(want1) {
		t.Fatalf("nextTarget = %v, want %v", t1, want1)
	}
	// Monotonic clamp when an earlier target is computed without reset.
	c.lastPresented = base.Add(-20 * time.Millisecond)
	t2 := c.nextTarget(base.Add(-5 * time.Millisecond))
	if t2.Before(t1) {
		t.Fatalf("target decreased: %v < %v", t2, t1)
	}

	c.discarded()
	if !c.reset || !c.nextTarget(base).IsZero() {
		t.Fatalf("discarded did not reset target prediction: %+v", c)
	}
}

func TestWaylandAckConfigureDedupAcrossInFlightAndPending(t *testing.T) {
	mc := newMockWaylandClient()
	p, w, _ := newTestWaylandWindow(mc)
	mc.mu.Lock()
	mc.xdg = w.xdg
	mc.surface = w.surface
	mc.viewport = w.viewport
	mc.mu.Unlock()
	defer func() {
		drainPosted(p)
		p.feedbackMu.Lock()
		for proxy := range p.feedbackTokens {
			p.destroyFeedbackLocked(proxy)
		}
		p.feedbackMu.Unlock()
	}()

	countAck := func(xdg uintptr, serial uint32) int {
		mc.mu.Lock()
		defer mc.mu.Unlock()
		n := 0
		for _, c := range mc.calls {
			if c.proxy == xdg && c.op == 4 && len(c.args) == 1 && uint32(c.args[0]) == serial {
				n++
			}
		}
		return n
	}

	// Pipeline two frames while the same configure serial S is pending.
	setTestPendingConfigure(w, 42)
	pf1 := w.PreparePresent()
	pf2 := w.PreparePresent()
	if pf1 == nil || pf2 == nil || w.inFlightPresents != 2 {
		t.Fatalf("pipelined PreparePresent failed: pf1=%v pf2=%v inFlight=%d", pf1, pf2, w.inFlightPresents)
	}
	pf1.BeforePresent()
	pf2.BeforePresent()
	if got := countAck(w.xdg, 42); got != 1 {
		t.Fatalf("ack_configure(42) sent %d times across pipelined frames, want 1", got)
	}
	w.CompletePresent(pf1, true)
	w.CompletePresent(pf2, true)
	if w.hasPendingAck() {
		t.Fatal("pending ack stayed true after acked serial completed")
	}

	// If the first frame is superseded/revoked before BeforePresent, the second must still ack.
	setTestPendingConfigure(w, 43)
	pfSkip := w.PreparePresent()
	pfRetry := w.PreparePresent()
	w.CompletePresent(pfSkip, false)
	if !w.hasPendingAck() {
		t.Fatal("revoked frame before BeforePresent cleared pending ack")
	}
	pfRetry.BeforePresent()
	if got := countAck(w.xdg, 43); got != 1 {
		t.Fatalf("ack_configure(43) sent %d times on fallback frame, want 1", got)
	}
	w.CompletePresent(pfRetry, true)

	// destroyRole resets the acked state so a remapped role can ack cleanly.
	oldXdg := w.xdg
	w.destroyRole()
	if !w.createRole() {
		t.Fatal("recreate role failed")
	}
	if w.xdg == oldXdg {
		t.Fatal("createRole reused the destroyed xdg_surface proxy")
	}
	mc.mu.Lock()
	mc.xdg = w.xdg
	mc.mu.Unlock()
	setTestPendingConfigure(w, 43)
	pfAfterUnmap := w.PreparePresent()
	pfAfterUnmap.BeforePresent()
	if got := countAck(oldXdg, 43); got != 1 {
		t.Fatalf("ack_configure(43) on initial role = %d, want 1", got)
	}
	if got := countAck(w.xdg, 43); got != 1 {
		t.Fatalf("ack_configure(43) on recreated role = %d, want 1", got)
	}
	w.CompletePresent(pfAfterUnmap, true)
}

func TestWaylandCompletePresentDestroysUnpresentedCallback(t *testing.T) {
	mc := newMockWaylandClient()
	p, w, _ := newTestWaylandWindow(mc)
	mc.mu.Lock()
	mc.xdg = w.xdg
	mc.surface = w.surface
	mc.mu.Unlock()
	defer func() {
		drainPosted(p)
		p.feedbackMu.Lock()
		for proxy := range p.feedbackTokens {
			p.destroyFeedbackLocked(proxy)
		}
		p.feedbackMu.Unlock()
	}()

	pf := w.PreparePresent()
	if pf == nil {
		t.Fatal("PreparePresent returned nil")
	}
	pf.BeforePresent()
	p.feedbackMu.Lock()
	cb := w.callback
	p.feedbackMu.Unlock()
	if cb == 0 {
		t.Fatal("expected BeforePresent to create wl_callback")
	}

	// Render aborted before eglSwapBuffers: CompletePresent(_, false) must destroy cb.
	w.CompletePresent(pf, false)
	p.feedbackMu.Lock()
	cbAfter := w.callback
	p.feedbackMu.Unlock()
	if cbAfter != 0 {
		t.Fatalf("unpresented wl_callback leaked: w.callback=%d, want 0", cbAfter)
	}
	if !w.pacing.callbackDue.IsZero() {
		t.Fatalf("unpresented frame armed callbackDue=%v", w.pacing.callbackDue)
	}
	mc.mu.Lock()
	destroyed := mc.destroyed[cb]
	mc.mu.Unlock()
	if destroyed != 1 {
		t.Fatalf("wl_callback destroy count = %d, want 1", destroyed)
	}
}

func TestWaylandPrepareReadChecksFeedbackQueue(t *testing.T) {
	mc := newMockWaylandClient()
	p, _, _ := newTestWaylandWindow(mc)

	// Both queues empty: returns true and balances double reservation via cancelRead.
	if !p.prepareReadAll() {
		t.Fatal("prepareReadAll returned false when queues are empty")
	}
	mc.mu.Lock()
	reads, qReads, cancels := mc.prepareReadCalls, mc.prepareQueueCalls, mc.cancelReadCalls
	mc.mu.Unlock()
	if reads != 1 || qReads != 1 || cancels != 1 {
		t.Fatalf("unexpected prepareRead counts when empty: read=%d queue=%d cancel=%d", reads, qReads, cancels)
	}

	// Pending events on feedbackQueue: prepareReadAll must cancel default reservation and return false.
	mc.mu.Lock()
	mc.prepareReadQueueRet = -1
	mc.mu.Unlock()
	if p.prepareReadAll() {
		t.Fatal("prepareReadAll returned true while feedbackQueue had pending events")
	}
	mc.mu.Lock()
	cancelsAfter := mc.cancelReadCalls
	mc.mu.Unlock()
	if cancelsAfter != 2 {
		t.Fatalf("expected cancelRead on non-empty feedbackQueue, got %d", cancelsAfter)
	}
}

func TestWaylandShutdownDisablesHoldDestroyAndSkipsDisconnectWhenAbandoned(t *testing.T) {
	mc := newMockWaylandClient()
	p, w, h := newTestWaylandWindow(mc)
	p.presentation = 0 // disable extra protocol send teardown in mock shutdown
	p.presentationWrapper = 0
	w.xdg, w.surface, w.viewport = 0, 0, 0
	var holdNilDuringShutdown bool
	h.onClosed = func() {
		holdNilDuringShutdown = w.HoldDestroy() == nil
	}

	var ss platform.ShutdownSafety = p
	ss.MarkRenderThreadAbandoned()
	if got := w.HoldDestroy(); got != nil {
		t.Fatal("HoldDestroy must return nil after MarkRenderThreadAbandoned")
	}
	w.surfaceWrapper = 9001
	w.destroyPending = true
	w.finishDestroy()
	if !w.destroyed {
		t.Fatal("finishDestroy did not mark window destroyed while abandoned")
	}
	if w.p.windows[w.surface] != nil {
		t.Fatal("finishDestroy did not detach window from Platform.windows map")
	}
	if w.surfaceWrapper != 9001 {
		t.Fatalf("finishDestroy cleared surfaceWrapper=%d while abandoned", w.surfaceWrapper)
	}
	w.destroyed, w.destroyPending = false, false
	w.p.windows[w.surface] = w

	p.shutdown()

	if !holdNilDuringShutdown {
		t.Fatal("HoldDestroy must return nil during Wayland Platform.shutdown")
	}
	mc.mu.Lock()
	disc := mc.disconnectCalls
	wrapDest := mc.destroyed[9001]
	mc.mu.Unlock()
	if disc != 0 || wrapDest != 0 {
		t.Fatalf("wl_display_disconnect=%d wrapperDestroyed=%d while render thread abandoned, want 0/0", disc, wrapDest)
	}
}

func TestWaylandShutdownSkipsDisconnectWhileRetiredWindowHoldsDestroy(t *testing.T) {
	mc := newMockWaylandClient()
	p, w, _ := newTestWaylandWindow(mc)
	p.presentation = 0
	p.presentationWrapper = 0
	w.xdg, w.viewport = 0, 0
	surf := w.surface
	wrap := uintptr(9002)
	w.surfaceWrapper = wrap

	release := w.HoldDestroy()
	if release == nil {
		t.Fatal("HoldDestroy returned nil before shutdown")
	}
	if p.activeDestroyHolds.Load() != 1 {
		t.Fatalf("activeDestroyHolds = %d, want 1", p.activeDestroyHolds.Load())
	}
	// Retire w before shutdown so shutdown does not visit it through p.windows.
	delete(p.windows, surf)
	w.closed = true
	w.destroyPending = true

	p.shutdown()

	mc.mu.Lock()
	disc := mc.disconnectCalls
	wrapDest := mc.destroyed[wrap]
	surfDest := mc.destroyed[surf]
	mc.mu.Unlock()
	if disc != 0 || wrapDest != 0 || surfDest != 0 {
		t.Fatalf("shutdown destroyed native resources while activeDestroyHolds=1: disconnect=%d wrap=%d surf=%d", disc, wrapDest, surfDest)
	}
	release()
	release()
	if p.activeDestroyHolds.Load() != 0 {
		t.Fatalf("activeDestroyHolds = %d after double release, want 0", p.activeDestroyHolds.Load())
	}
}

type testShutdownDragTextHandler struct {
	*testPresentHandler
	dragLeaves int
	preedits   int
}

func (h *testShutdownDragTextHandler) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	if e.Kind == platform.ExternalDragLeave {
		h.dragLeaves++
	}
	return platform.DragNone
}

func (h *testShutdownDragTextHandler) Preedit(platform.PreeditEvent) {
	h.preedits++
}
func (h *testShutdownDragTextHandler) IMECommit(platform.IMECommitEvent) {}

func TestWaylandShutdownSkipsWindowTeardownProtocolCalls(t *testing.T) {
	for _, mode := range []string{"renderAbandoned", "activeDestroyHold"} {
		t.Run(mode, func(t *testing.T) {
			mc := newMockWaylandClient()
			p, w, base := newTestWaylandWindow(mc)
			h := &testShutdownDragTextHandler{testPresentHandler: base}
			w.handler = h
			p.input.captionGrabs = map[*window]captionGrabOwner{w: {}}

			offer := &selectionOffer{proxy: 8001}
			seat := &inputSeat{
				input:          p.input,
				textInputProxy: 8003,
				textWindow:     w,
				field:          "notes",
				batch:          textInputBatch{preedit: "abc"},
				drag:           seatDragState{window: w, offer: offer},
			}
			p.input.seats[1] = seat
			w.activationRequest = 8002
			w.pendingActivation = "startup-token"
			clipSrc := &selectionSource{proxy: 8004}
			p.dataDeviceManager = 50
			p.clipboardSource = clipSrc

			var holdRelease func()
			if mode == "renderAbandoned" {
				var ss platform.ShutdownSafety = p
				ss.MarkRenderThreadAbandoned()
				w.Close()
				if h.dragLeaves != 1 {
					t.Fatalf("Close() ExternalDragLeave = %d, want 1", h.dragLeaves)
				}
			} else {
				holder := &window{p: p, surface: 99, handler: &testPresentHandler{}}
				holdRelease = holder.HoldDestroy()
				if holdRelease == nil {
					t.Fatal("HoldDestroy returned nil before shutdown")
				}
				defer holdRelease()
			}

			p.shutdown()

			mc.mu.Lock()
			calls := len(mc.calls)
			disc := mc.disconnectCalls
			mc.mu.Unlock()
			if calls != 0 || disc != 0 {
				t.Fatalf("%s: shutdown emitted native Wayland calls=%d disconnect=%d, want 0/0", mode, calls, disc)
			}
			if seat.drag.window != nil || seat.drag.offer != nil || !offer.destroyed || offer.proxy != 0 {
				t.Fatalf("%s: drag/offer not cleaned locally: drag=%+v offer=%+v", mode, seat.drag, offer)
			}
			if w.activationRequest != 0 || w.pendingActivation != "" {
				t.Fatalf("%s: activation state not cleared: req=%d tok=%q", mode, w.activationRequest, w.pendingActivation)
			}
			if seat.field != "" || seat.textWindow != nil || seat.batch.preedit != "" {
				t.Fatalf("%s: text input state not cleared: field=%q win=%v batch=%+v", mode, seat.field, seat.textWindow, seat.batch)
			}
			if len(p.input.captionGrabs) != 0 || len(p.input.seats) != 0 {
				t.Fatalf("%s: input maps not cleared: grabs=%d seats=%d", mode, len(p.input.captionGrabs), len(p.input.seats))
			}
			if !clipSrc.retired {
				t.Fatalf("%s: clipboardSource was not retired locally", mode)
			}
			if h.dragLeaves != 1 {
				t.Fatalf("%s: ExternalDragLeave count = %d, want 1", mode, h.dragLeaves)
			}
		})
	}

	t.Run("resetTextInput_whileOpen_abandoned", func(t *testing.T) {
		mc := newMockWaylandClient()
		p, w, base := newTestWaylandWindow(mc)
		h := &testShutdownDragTextHandler{testPresentHandler: base}
		w.handler = h
		w.textInput = platform.TextInput{Session: 1, ID: "notes"}
		w.hasTextInput = true
		seat := &inputSeat{input: p.input}
		seat.textInputProxy, seat.textWindow, seat.session, seat.field, seat.preeditActive = 8003, w, 1, "notes", true
		p.input.seats[1] = seat

		var ss platform.ShutdownSafety = p
		ss.MarkRenderThreadAbandoned()
		seat.freezeUnboundWindow(w, true)

		mc.mu.Lock()
		calls := len(mc.calls)
		mc.mu.Unlock()
		if calls != 0 {
			t.Fatalf("freezeUnboundWindow while abandoned issued %d marshal calls, want 0", calls)
		}
		if h.preedits != 1 || seat.session != 0 || seat.field != "" {
			t.Fatalf("local Preedit or session reset failed: preedits=%d session=%d field=%q", h.preedits, seat.session, seat.field)
		}
	})

	t.Run("shutdown_releasesHoldInClosedBeforeClipboard", func(t *testing.T) {
		mc := newMockWaylandClient()
		p, w, base := newTestWaylandWindow(mc)
		p.presentation, p.presentationWrapper = 0, 0
		w.xdg, w.viewport, w.surfaceWrapper = 0, 0, 0
		rel := w.HoldDestroy()
		if rel == nil {
			t.Fatal("HoldDestroy returned nil before shutdown")
		}
		base.onClosed = func() { rel() }
		clipSrc := &selectionSource{proxy: 8005}
		p.dataDeviceManager = 50
		p.clipboardSource = clipSrc

		p.shutdown()

		if clipSrc.proxy != 0 || !clipSrc.retired {
			t.Fatalf("clipboardSource was not natively released after Closed released hold: proxy=%d retired=%v", clipSrc.proxy, clipSrc.retired)
		}
	})
}

func TestWaylandUnmapFeedbackDelaysRemapUntilNullAttachApplied(t *testing.T) {
	mc := newMockWaylandClient()
	p, w, _ := newTestWaylandWindow(mc)
	p.shell = 12
	w.initialSent = true
	w.hasBuffer = true
	w.top = 33
	mc.mu.Lock()
	mc.calls = nil
	mc.mu.Unlock()

	emitDefault := func(proxy uintptr, op uint32, args ...uintptr) {
		mc.mu.Lock()
		id := mc.listenerIDs[proxy]
		mc.mu.Unlock()
		if id == 0 {
			t.Fatalf("no listener registered on proxy %d", proxy)
		}
		fn, ok := listeners.Load(id)
		if !ok {
			t.Fatalf("listener %d missing for proxy %d", id, proxy)
		}
		fn.(listener)(op, args)
	}

	w.Hide()
	if w.hasBuffer || w.xdg != 0 || w.top != 0 {
		t.Fatalf("Hide did not unmap/destroy role: hasBuffer=%v xdg=%d top=%d", w.hasBuffer, w.xdg, w.top)
	}
	if w.unmapSync == 0 || w.unmapFeedback == 0 || !w.unmapPending() {
		t.Fatalf("Hide must arm both unmapSync and unmapFeedback: sync=%d fb=%d", w.unmapSync, w.unmapFeedback)
	}

	// Verify wire order: attach(nil) -> wp_presentation.feedback(surface) -> commit ->
	// destroy role -> bare superseding commit -> wl_display.sync.
	mc.mu.Lock()
	calls := slices.Clone(mc.calls)
	mc.mu.Unlock()
	idxAttach, idxFB, idxCommit1, idxXdgDestroy, idxCommit2, idxSync := -1, -1, -1, -1, -1, -1
	for i, c := range calls {
		switch {
		case c.proxy == w.surface && c.op == 1 && len(c.args) == 3 && c.args[0] == 0:
			idxAttach = i
		case c.proxy == p.presentation && c.op == 1 && c.ret == w.unmapFeedback && len(c.args) == 2 && c.args[0] == w.surface:
			idxFB = i
		case c.proxy == w.surface && c.op == 6:
			if idxCommit1 == -1 {
				idxCommit1 = i
			} else if idxCommit2 == -1 {
				idxCommit2 = i
			}
		case c.proxy == 31 && c.iface == "destroy":
			idxXdgDestroy = i
		case c.proxy == p.display && c.op == 0 && c.ret == w.unmapSync:
			idxSync = i
		}
	}
	if !(0 <= idxAttach && idxAttach < idxFB && idxFB < idxCommit1 && idxCommit1 < idxXdgDestroy && idxXdgDestroy < idxCommit2 && idxCommit2 < idxSync) {
		t.Fatalf("unexpected unmap wire order: attach=%d fb=%d commit1=%d xdgDestroy=%d commit2=%d sync=%d calls=%+v",
			idxAttach, idxFB, idxCommit1, idxXdgDestroy, idxCommit2, idxSync, calls)
	}

	// Completing wl_display.sync while a queued wp_fifo_v1 wait_barrier still holds
	// the NULL attach must NOT allow Activate to emit xdg_wm_base.get_xdg_surface yet.
	syncProxy := w.unmapSync
	fbProxy := w.unmapFeedback
	emitDefault(syncProxy, 0)
	if w.unmapSync != 0 || !w.unmapPending() {
		t.Fatalf("after sync done: unmapSync=%d unmapFeedback=%d", w.unmapSync, w.unmapFeedback)
	}
	w.Activate()
	if w.hidden || w.xdg != 0 || w.initialSent {
		t.Fatalf("Activate recreated xdg_surface before NULL attach applied: hidden=%v xdg=%d initialSent=%v",
			w.hidden, w.xdg, w.initialSent)
	}

	// sync_output (op 0) is non-terminal and must not trigger remap.
	emitDefault(fbProxy, 0, 99)
	if w.xdg != 0 || w.unmapFeedback != fbProxy {
		t.Fatalf("sync_output prematurely finished unmapFeedback: xdg=%d fb=%d", w.xdg, w.unmapFeedback)
	}

	// discarded (op 2) proves the NULL attach was applied and superseded; remap now runs.
	emitDefault(fbProxy, 2)
	if w.unmapFeedback != 0 || w.unmapPending() || w.xdg == 0 || w.top == 0 || !w.initialSent {
		t.Fatalf("discarded did not complete remap: fb=%d xdg=%d top=%d initialSent=%v",
			w.unmapFeedback, w.xdg, w.top, w.initialSent)
	}

	// Closing while unmapFeedback is still pending must destroy the feedback proxy cleanly.
	w.hasBuffer = true
	w.Hide()
	pendingFB := w.unmapFeedback
	if pendingFB == 0 {
		t.Fatal("second Hide did not arm unmapFeedback")
	}
	w.Close()
	if w.unmapFeedback != 0 {
		t.Fatalf("Close left unmapFeedback=%d", w.unmapFeedback)
	}
	mc.mu.Lock()
	destroyed := mc.destroyed[pendingFB]
	mc.mu.Unlock()
	if destroyed == 0 {
		t.Fatalf("Close did not destroy pending unmapFeedback proxy %d", pendingFB)
	}
}

func TestWaylandShutdownCoordinatorOrderAndListenersCleanup(t *testing.T) {
	setupPlatform := func(t *testing.T) (*mockWaylandClient, *Platform, *window, *testPresentHandler, uintptr, uintptr) {
		t.Helper()
		mc := newMockWaylandClient()
		p, w, h := newTestWaylandWindow(mc)
		p.presentation, p.presentationWrapper = 0, 0
		w.xdg, w.viewport = 0, 0

		// Register both main-queue and feedback-queue listeners in the package map.
		const extraProxy uintptr = 7001
		const fbProxy uintptr = 7002
		p.listen(extraProxy, func(uint32, []uintptr) {})
		p.feedbackMu.Lock()
		p.listenFeedbackLocked(fbProxy, func(uint32, []uintptr) {})
		p.feedbackMu.Unlock()
		mainID := p.tokens[extraProxy]
		p.feedbackMu.Lock()
		fbID := p.feedbackTokens[fbProxy]
		p.feedbackMu.Unlock()
		if mainID == 0 || fbID == 0 {
			t.Fatalf("failed to register test listeners: main=%d fb=%d", mainID, fbID)
		}
		t.Cleanup(func() {
			listeners.Delete(mainID)
			listeners.Delete(fbID)
		})
		return mc, p, w, h, mainID, fbID
	}

	t.Run("withoutHoldDestroy", func(t *testing.T) {
		mc, p, w, h, mainID, fbID := setupPlatform(t)
		var coord platform.ShutdownCoordinator = p

		var log []string
		h.onClosed = func() { log = append(log, "closed:win") }
		var hookSawShuttingDown, hookSawRunning bool
		var disconnectBeforeHook int
		coord.SetShutdownHook(func() {
			hookSawShuttingDown = p.isShuttingDown()
			hookSawRunning = p.running
			mc.mu.Lock()
			disconnectBeforeHook = mc.disconnectCalls
			mc.mu.Unlock()
			log = append(log, "hook")
			w.Close()
			coord.FlushPendingDestroys()
		})

		if err := p.Run(func() { p.Quit() }); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if hookSawShuttingDown || hookSawRunning || disconnectBeforeHook != 0 {
			t.Fatalf("shutdownHook state invalid: shuttingDown=%v running=%v disconnect=%d",
				hookSawShuttingDown, hookSawRunning, disconnectBeforeHook)
		}
		if !slices.Equal(log, []string{"hook", "closed:win"}) {
			t.Fatalf("log = %v, want [hook closed:win]", log)
		}
		mc.mu.Lock()
		disc := mc.disconnectCalls
		mc.mu.Unlock()
		if disc != 1 || !w.destroyed {
			t.Fatalf("post-shutdown state: disconnect=%d destroyed=%v", disc, w.destroyed)
		}
		if _, ok := listeners.Load(mainID); ok {
			t.Fatal("package listeners map leaked main listener after shutdown")
		}
		if _, ok := listeners.Load(fbID); ok {
			t.Fatal("package listeners map leaked feedback listener after shutdown")
		}
	})

	t.Run("withHoldDestroyReleasedInHook", func(t *testing.T) {
		mc, p, w, h, mainID, fbID := setupPlatform(t)
		var coord platform.ShutdownCoordinator = p

		surf := w.surface
		wrap := w.surfaceWrapper
		var rel func()
		h.onClosed = func() {
			rel = w.HoldDestroy()
		}

		var destroyedBeforeFlush, destroyedAfterFlush, discBeforeShutdown int
		coord.SetShutdownHook(func() {
			w.Close()
			if rel == nil {
				t.Error("HoldDestroy returned nil inside shutdownHook")
				return
			}
			mc.mu.Lock()
			destroyedBeforeFlush = mc.destroyed[wrap]
			mc.mu.Unlock()
			rel()
			coord.FlushPendingDestroys()
			mc.mu.Lock()
			destroyedAfterFlush = mc.destroyed[wrap]
			discBeforeShutdown = mc.disconnectCalls
			mc.mu.Unlock()
		})

		if err := p.Run(func() { p.Quit() }); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if destroyedBeforeFlush != 0 || destroyedAfterFlush == 0 || discBeforeShutdown != 0 {
			t.Fatalf("FlushPendingDestroys sequencing failed: beforeFlush=%d afterFlush=%d discBeforeShutdown=%d",
				destroyedBeforeFlush, destroyedAfterFlush, discBeforeShutdown)
		}
		mc.mu.Lock()
		disc := mc.disconnectCalls
		mc.mu.Unlock()
		if disc != 1 || !w.destroyed || w.surface != 0 || surf == 0 {
			t.Fatalf("held shutdown did not complete cleanly: disconnect=%d destroyed=%v surface=%d",
				disc, w.destroyed, w.surface)
		}
		if _, ok := listeners.Load(mainID); ok {
			t.Fatal("package listeners map leaked main listener after held shutdown")
		}
		if _, ok := listeners.Load(fbID); ok {
			t.Fatal("package listeners map leaked feedback listener after held shutdown")
		}
	})

	t.Run("activeHoldSkipsNativeCleanupAndClearsListeners", func(t *testing.T) {
		mc, p, w, _, mainID, fbID := setupPlatform(t)
		rel := w.HoldDestroy()
		if rel == nil {
			t.Fatal("HoldDestroy returned nil before shutdown")
		}
		defer rel()
		w.Close()

		p.shutdown()

		mc.mu.Lock()
		disc := mc.disconnectCalls
		mc.mu.Unlock()
		if disc != 0 {
			t.Fatalf("disconnect called %d times while HoldDestroy active, want 0", disc)
		}
		if _, ok := listeners.Load(mainID); ok {
			t.Fatal("package listeners map leaked main listener when native cleanup skipped")
		}
		if _, ok := listeners.Load(fbID); ok {
			t.Fatal("package listeners map leaked feedback listener when native cleanup skipped")
		}
		if p.display == 0 {
			t.Fatal("expected display handle to remain non-zero when native cleanup is skipped")
		}
		if err := p.Run(nil); err == nil {
			t.Fatal("Run succeeded on dead Platform whose display handle remained non-zero")
		}
	})

	t.Run("fallbackShutdownClosesChildrenBeforeParents", func(t *testing.T) {
		mc, p, root, rootH, _, _ := setupPlatform(t)
		_ = mc
		var order []string
		rootH.onClosed = func() { order = append(order, "root") }
		midH := &testPresentHandler{onClosed: func() { order = append(order, "mid") }}
		leafH := &testPresentHandler{onClosed: func() { order = append(order, "leaf") }}
		mid := &window{p: p, surface: 31, handler: midH, feedback: make(map[uintptr]bool)}
		leaf := &window{p: p, surface: 32, handler: leafH, feedback: make(map[uintptr]bool)}
		mid.attachToParentModel(root)
		leaf.attachToParentModel(mid)
		p.windows[mid.surface] = mid
		p.windows[leaf.surface] = leaf

		p.shutdown()

		if !slices.Equal(order, []string{"leaf", "mid", "root"}) {
			t.Fatalf("fallback shutdown close order = %v, want [leaf mid root]", order)
		}
	})

	t.Run("flushPendingDestroysDefersWhileRunning", func(t *testing.T) {
		mc, p, w, _, _, _ := setupPlatform(t)
		var coord platform.ShutdownCoordinator = p
		wrap := w.surfaceWrapper

		rel := w.HoldDestroy()
		if rel == nil {
			t.Fatal("HoldDestroy returned nil")
		}
		w.Close()
		rel()
		// Clear the Post queued by rel() so FlushPendingDestroys is verified on its own.
		p.mu.Lock()
		p.posted = nil
		p.mu.Unlock()

		p.running = true
		coord.FlushPendingDestroys()
		mc.mu.Lock()
		destroyedWhileRunning := mc.destroyed[wrap]
		mc.mu.Unlock()
		if w.destroyed || destroyedWhileRunning != 0 {
			t.Fatalf("FlushPendingDestroys destroyed synchronously while running: destroyed=%v wrap=%d", w.destroyed, destroyedWhileRunning)
		}
		p.mu.Lock()
		queued := len(p.posted)
		p.mu.Unlock()
		if queued != 1 {
			t.Fatalf("FlushPendingDestroys while running queued %d callbacks, want 1", queued)
		}
		drainPosted(p)
		mc.mu.Lock()
		destroyedAfterDrain := mc.destroyed[wrap]
		mc.mu.Unlock()
		if !w.destroyed || destroyedAfterDrain == 0 {
			t.Fatalf("posted flush did not finalize window: destroyed=%v wrap=%d", w.destroyed, destroyedAfterDrain)
		}
	})

	t.Run("preClosedHoldReleasedAfterFirstFlushDestroysWrapperAndResources", func(t *testing.T) {
		mc, p, preClosed, _, _, _ := setupPlatform(t)
		p.shutdownHook = func() {}
		wrap := preClosed.surfaceWrapper
		surf := preClosed.surface

		rel := preClosed.HoldDestroy()
		if rel == nil {
			t.Fatal("HoldDestroy returned nil")
		}
		preClosed.Close()
		// Release the hold during finishClipboard (after shutdown's first FlushPendingDestroys
		// and before skipNativeCleanup is evaluated).
		p.readCancel = rel

		p.shutdown()

		mc.mu.Lock()
		wrapDest := mc.destroyed[wrap]
		disc := mc.disconnectCalls
		mc.mu.Unlock()
		if !preClosed.destroyed || preClosed.surfaceWrapper != 0 || preClosed.surface != 0 || surf == 0 {
			t.Fatalf("pre-closed window not finalized cleanly: destroyed=%v wrapper=%d surface=%d",
				preClosed.destroyed, preClosed.surfaceWrapper, preClosed.surface)
		}
		if wrapDest == 0 || disc != 1 {
			t.Fatalf("native teardown missed pre-closed window: wrapDestroyed=%d disconnect=%d", wrapDest, disc)
		}
		if p.shutdownHook != nil {
			t.Fatal("shutdown did not clear shutdownHook")
		}
	})

	t.Run("preClosedWindowRetainedDuringSiblingHoldThenDestroyed", func(t *testing.T) {
		mc, p, winA, _, _, _ := setupPlatform(t)
		wrapA := winA.surfaceWrapper

		hB := &testPresentHandler{}
		winB := &window{
			p:        p,
			surface:  31,
			handler:  hB,
			feedback: make(map[uintptr]bool),
		}
		winB.surfaceWrapper = p.newWrapper(winB.surface)
		wrapB := winB.surfaceWrapper
		p.windows[winB.surface] = winB

		relA := winA.HoldDestroy()
		relB := winB.HoldDestroy()
		if relA == nil || relB == nil {
			t.Fatal("HoldDestroy returned nil before shutdown")
		}
		winA.Close()

		// During shutdown's fallback Close of winB, winA's hold releases while
		// winB still keeps activeDestroyHolds > 0. The first FlushPendingDestroys
		// must leave winA in pendingDestroys rather than marking it destroyed
		// without freeing wrapA.
		hB.onClosed = func() {
			relA()
		}
		// Release winB's hold during finishClipboard so the final
		// FlushPendingDestroys runs with activeDestroyHolds == 0.
		p.readCancel = relB

		p.shutdown()

		mc.mu.Lock()
		destWrapA := mc.destroyed[wrapA]
		destWrapB := mc.destroyed[wrapB]
		disc := mc.disconnectCalls
		mc.mu.Unlock()
		if !winA.destroyed || winA.surfaceWrapper != 0 || winA.surface != 0 || destWrapA == 0 {
			t.Fatalf("winA native resources leaked after sibling hold cleared: destroyed=%v wrap=%d surf=%d destWrapA=%d",
				winA.destroyed, winA.surfaceWrapper, winA.surface, destWrapA)
		}
		if !winB.destroyed || winB.surfaceWrapper != 0 || winB.surface != 0 || destWrapB == 0 || disc != 1 {
			t.Fatalf("winB or disconnect incomplete: destroyed=%v wrap=%d surf=%d destWrapB=%d disc=%d",
				winB.destroyed, winB.surfaceWrapper, winB.surface, destWrapB, disc)
		}
	})
}

type retireOrderSpyHandler struct {
	platform.Handler
	events     []string
	sizes      [][3]float32
	visibility []bool
	frames     int
	onTitleBar func()
	onState    func()
	onResized  func(w, h, s float32)
}

func (h *retireOrderSpyHandler) TitleBarChanged() {
	h.events = append(h.events, "titlebar")
	if h.onTitleBar != nil {
		h.onTitleBar()
	}
}

func (h *retireOrderSpyHandler) StateChanged() {
	h.events = append(h.events, "state")
	if h.onState != nil {
		h.onState()
	}
}

func (h *retireOrderSpyHandler) Resized(w, hgt, s float32) {
	h.events = append(h.events, "resized")
	h.sizes = append(h.sizes, [3]float32{w, hgt, s})
	if h.onResized != nil {
		h.onResized(w, hgt, s)
	}
}

func (h *retireOrderSpyHandler) Frame(platform.FrameInfo) {
	h.frames++
	h.events = append(h.events, "frame")
}

func (h *retireOrderSpyHandler) VisibilityChanged(visible bool) {
	h.visibility = append(h.visibility, visible)
	h.events = append(h.events, "visibility")
}

func (h *retireOrderSpyHandler) Closed() {
	h.events = append(h.events, "closed")
}

func TestWaylandRetireDuringHoldSilencesAllProxiesAndCompletePresent(t *testing.T) {
	mc := newMockWaylandClient()
	p, w, _ := newTestWaylandWindow(mc)
	spy := &retireOrderSpyHandler{}
	w.handler = spy
	w.fractional = 201
	w.top = 202
	w.decoration = 203
	w.activationRequest = 204
	w.unmapFeedback = 205
	w.unmapSync = 206
	w.callback = 207
	w.feedback = map[uintptr]bool{208: true}
	w.pacing.request(time.Now())
	w.pacing.configured = true

	proxies := [8]uintptr{w.surface, w.fractional, w.xdg, w.top, w.decoration, w.activationRequest, w.unmapFeedback, w.unmapSync}
	mainIDs := make([]uintptr, 0, len(proxies))
	for _, px := range proxies {
		p.proxies[px] = struct{}{}
		id := nextListener.Add(1)
		p.tokens[px] = id
		listeners.Store(id, listener(func(uint32, []uintptr) { t.Fatalf("late main event fired on proxy %d", px) }))
		ownedListeners.Store(id, ownedListener{p: p, call: func(uint32, []uintptr, *bool) { t.Fatalf("late owned event fired on proxy %d", px) }})
		mainIDs = append(mainIDs, id)
	}
	var fbIDs []uintptr
	for _, fb := range []uintptr{207, 208} {
		id := nextListener.Add(1)
		p.feedbackTokens[fb] = id
		listeners.Store(id, listener(func(uint32, []uintptr) { t.Fatalf("late feedback fired on proxy %d", fb) }))
		ownedListeners.Store(id, ownedListener{p: p, call: func(uint32, []uintptr, *bool) { t.Fatalf("late owned feedback fired on proxy %d", fb) }})
		fbIDs = append(fbIDs, id)
	}
	seat := &inputSeat{input: p.input, focused: w}
	seat.serial = inputSerial{value: 9, order: 1, window: w}
	p.input.seats[1] = seat
	p.input.p = p

	fTrue := &waylandPresentFrame{w: w, frameGen: 5, snap: wlFrameSnapshot{roleGen: w.roleGen, valid: true}}
	fTrue.ran.Store(true)
	fTrue.callbackProxy.Store(207)
	fFalse := &waylandPresentFrame{w: w, frameGen: 6}
	fFalse.callbackProxy.Store(207)
	fFalse.feedbackProxy.Store(208)
	w.inFlightPresents = 2

	hold := w.HoldDestroy()
	if hold == nil {
		t.Fatal("HoldDestroy returned nil")
	}
	surf := w.surface
	w.Close()

	if _, ok := p.windows[surf]; ok {
		t.Fatal("closed window remained in p.windows")
	}
	if seat.serial.window != nil || seat.focused != nil {
		t.Fatalf("retirePhase1 did not clear seat refs: focused=%v serial.window=%v", seat.focused, seat.serial.window)
	}
	for i, px := range proxies {
		if p.tokens[px] != 0 {
			t.Fatalf("proxy %d retained listener token after retire", px)
		}
		if _, ok := listeners.Load(mainIDs[i]); ok {
			t.Fatalf("proxy %d listener still in global listeners map", px)
		}
	}
	for i, fb := range []uintptr{207, 208} {
		if p.feedbackTokens[fb] != 0 {
			t.Fatalf("feedback proxy %d retained listener token after retire", fb)
		}
		if _, ok := listeners.Load(fbIDs[i]); ok {
			t.Fatalf("feedback proxy %d listener still in global listeners map", fb)
		}
	}
	if !w.nextFrame().IsZero() {
		t.Fatal("closed window still reported nextFrame")
	}
	w.tick(time.Now().Add(time.Second))
	if spy.frames != 0 {
		t.Fatalf("closed window tick delivered %d frames", spy.frames)
	}
	if (w.pacing != framePacing{}) {
		t.Fatalf("retire did not zero pacing: %+v", w.pacing)
	}

	// CompletePresent(true) on closed window must only decrement inFlightPresents.
	w.CompletePresent(fTrue, true)
	if w.inFlightPresents != 1 || w.hasBuffer || w.committedFrame.valid || !w.pacing.callbackDue.IsZero() {
		t.Fatalf("CompletePresent(true) mutated closed window: inflight=%d hasBuf=%v committed=%v cbDue=%v",
			w.inFlightPresents, w.hasBuffer, w.committedFrame.valid, w.pacing.callbackDue)
	}
	// CompletePresent(false) on closed window cleans cb/feedback without writing pacing.
	w.CompletePresent(fFalse, false)
	if w.inFlightPresents != 0 || w.callback != 0 || len(w.feedback) != 0 {
		t.Fatalf("CompletePresent(false) did not clean closed feedback: inflight=%d cb=%d fb=%v",
			w.inFlightPresents, w.callback, w.feedback)
	}

	// Unlistened leave event on removed surface must neither change another
	// focused window nor clear an armed trayLoss deadline.
	otherWin := &window{handler: &retireOrderSpyHandler{}}
	deadline := time.Now().Add(time.Second)
	seat.focused = otherWin
	seat.trayLoss = trayFocusLoss{deadline: &deadline, armed: deadline}
	seat.keyboardEvent(2, []uintptr{10, surf})
	if seat.focused != otherWin || deadline.IsZero() {
		t.Fatalf("stale leave mutated unrelated focus/trayLoss: focused=%v deadline=%v", seat.focused, deadline)
	}

	hold()
	drainPosted(p)
}

func TestWaylandFeedbackCallbacksNoDoubleFreeAndRegisterFailureFallback(t *testing.T) {
	mc := newMockWaylandClient()
	p, w, _ := newTestWaylandWindow(mc)
	w.surfaceWrapper = p.newWrapper(w.surface)
	w.inFlightPresents = 1

	pf := w.PreparePresent().(*waylandPresentFrame)
	pf.BeforePresent()
	cb := pf.callbackProxy.Load()
	fb := pf.feedbackProxy.Load()
	if cb == 0 || fb == 0 {
		t.Fatalf("expected cb and fb proxies, got cb=%d fb=%d", cb, fb)
	}
	p.feedbackMu.Lock()
	cbID := p.feedbackTokens[cb]
	fbID := p.feedbackTokens[fb]
	p.feedbackMu.Unlock()
	cbRaw, _ := listeners.Load(cbID)
	fbRaw, _ := listeners.Load(fbID)
	cbFn := cbRaw.(listener)
	fbFn := fbRaw.(listener)

	// Abort first via CompletePresent(false), then fire late callbacks and abort again.
	w.CompletePresent(pf, false)
	cbFn(0, nil)
	fbFn(2, nil)
	w.abortPresentationFeedback(pf)

	mc.mu.Lock()
	destCB := mc.destroyed[cb]
	destFB := mc.destroyed[fb]
	mc.mu.Unlock()
	if destCB != 1 || destFB != 1 {
		t.Fatalf("feedback destroy counts = (cb:%d fb:%d), want (1, 1)", destCB, destFB)
	}

	// cancelFeedback clears w.feedback while leaving pf.feedbackProxy non-zero;
	// abortPresentationFeedback must hit the ok==false branch without double-freeing.
	pfCancel := w.PreparePresent().(*waylandPresentFrame)
	pfCancel.BeforePresent()
	fbCancel := pfCancel.feedbackProxy.Load()
	if fbCancel == 0 {
		t.Fatal("expected presentation feedback proxy")
	}
	w.cancelFeedback()
	w.abortPresentationFeedback(pfCancel)
	mc.mu.Lock()
	destCancelFB := mc.destroyed[fbCancel]
	mc.mu.Unlock()
	if destCancelFB != 1 {
		t.Fatalf("cancelFeedback + abortPresentationFeedback destroyed proxy %d times, want 1", destCancelFB)
	}

	// Failure inside listenFeedbackLocked (lines 624/684) under skipNativeCleanup
	// must record zero-token keys without destroying, then destroy once on recovery.
	mc2 := newMockWaylandClient()
	p2, w2, _ := newTestWaylandWindow(mc2)
	p2.client.addDispatcher = func(uintptr, uintptr, uintptr, uintptr) int32 { return -1 }
	p2.advanceLifecycle(lifecycleShuttingDown)
	p2.activeDestroyHolds.Store(1)

	pf2 := &waylandPresentFrame{
		w: w2, xdg: w2.xdg, surface: w2.surface, surfaceWrapper: w2.surfaceWrapper,
		presentation: p2.presentationWrapper, width: 100, height: 100,
	}
	pf2.BeforePresent()
	mc2.mu.Lock()
	if len(mc2.destroyed) != 0 {
		mc2.mu.Unlock()
		t.Fatalf("listenFeedbackLocked failure destroyed proxy under hold: %v", mc2.destroyed)
	}
	mc2.mu.Unlock()
	p2.feedbackMu.Lock()
	if len(p2.feedbackTokens) != 2 {
		p2.feedbackMu.Unlock()
		t.Fatalf("expected 2 retained zero-token feedback keys, got %v", p2.feedbackTokens)
	}
	var retained []uintptr
	for px, tok := range p2.feedbackTokens {
		if tok != 0 {
			p2.feedbackMu.Unlock()
			t.Fatalf("expected zero token for proxy %d, got %d", px, tok)
		}
		retained = append(retained, px)
	}
	p2.feedbackMu.Unlock()

	p2.activeDestroyHolds.Store(0)
	p2.releaseNativeResources(nil)
	mc2.mu.Lock()
	for _, px := range retained {
		if mc2.destroyed[px] != 1 {
			mc2.mu.Unlock()
			t.Fatalf("retained feedback proxy %d destroyed %d times, want 1", px, mc2.destroyed[px])
		}
	}
	mc2.mu.Unlock()
}

func TestWaylandApplyConfigurePlanOrderAndReentrancyGuards(t *testing.T) {
	newWin := func(t *testing.T) (*window, *retireOrderSpyHandler) {
		t.Helper()
		mc := newMockWaylandClient()
		_, w, _ := newTestWaylandWindow(mc)
		spy := &retireOrderSpyHandler{}
		w.handler = spy
		w.options.Resizable = true
		w.scale120 = 120
		w.scale = 1
		w.width, w.height = 300, 200
		w.normalWidth, w.normalHeight = 300, 200
		w.current = wlConfigureState{csd: true}
		w.pacing.configured = true
		w.pacing.callbackDue = time.Time{}
		w.pacing.lastNoCommit = time.Time{}
		return w, spy
	}

	t.Run("ordered-5-step-dispatch", func(t *testing.T) {
		w, spy := newWin(t)
		w.webHosts = linuxwpe.NewManager(w.p.Post).NewWindowHosts(linuxwpe.WindowCallbacks{
			Scale: func() float32 { return w.scale },
			Live:  func() bool { return !w.closed },
		})
		w.webHosts.AddTestScaleHost("wv", 1, func(sc float64) {
			spy.events = append(spy.events, "syncscale")
			if sc != 2 {
				t.Errorf("SyncScale got %v, want 2", sc)
			}
		})
		w.scale120 = 240 // triggers scaleChanged (1 -> 2)
		w.applyConfigure(wlConfigureState{csd: false, maximized: true, suspended: true, width: 800, height: 600, hasToplevel: true})
		want := []string{"titlebar", "state", "syncscale", "resized", "frame"}
		if !slices.Equal(spy.events, want) {
			t.Fatalf("events = %v, want %v", spy.events, want)
		}
		if len(spy.sizes) != 1 || spy.sizes[0] != ([3]float32{800, 600, 2}) {
			t.Fatalf("sizes = %v, want [800 600 2]", spy.sizes)
		}
	})

	t.Run("hide-in-syncscale-stops-remaining", func(t *testing.T) {
		w, spy := newWin(t)
		w.webHosts = linuxwpe.NewManager(w.p.Post).NewWindowHosts(linuxwpe.WindowCallbacks{
			Scale: func() float32 { return w.scale },
			Live:  func() bool { return !w.closed },
		})
		w.webHosts.AddTestScaleHost("wv", 1, func(float64) {
			spy.events = append(spy.events, "syncscale")
			w.hideSurface()
		})
		w.scale120 = 240
		w.applyConfigure(wlConfigureState{csd: false, maximized: true, suspended: true, width: 800, height: 600, hasToplevel: true})
		want := []string{"titlebar", "state", "syncscale", "visibility"}
		if !slices.Equal(spy.events, want) {
			t.Fatalf("events = %v, want %v", spy.events, want)
		}
	})

	t.Run("setcontentsize-in-syncscale-blocks-stale-resized", func(t *testing.T) {
		w, spy := newWin(t)
		tp := &trayPanel{window: w, panelWidth: 300, panelHeight: 200}
		w.panel = tp
		w.webHosts = linuxwpe.NewManager(w.p.Post).NewWindowHosts(linuxwpe.WindowCallbacks{
			Scale: func() float32 { return w.scale },
			Live:  func() bool { return !w.closed },
		})
		w.webHosts.AddTestScaleHost("wv", 1, func(float64) {
			spy.events = append(spy.events, "syncscale")
			genBefore := tp.notifyGen
			tp.SetContentSize(480, 360)
			if tp.notifyGen != genBefore+1 {
				t.Errorf("SetContentSize did not increment notifyGen: before=%d after=%d", genBefore, tp.notifyGen)
			}
		})
		w.scale120 = 240
		w.applyConfigure(wlConfigureState{suspended: true, width: 800, height: 600, hasToplevel: true})
		if len(spy.sizes) != 1 || spy.sizes[0][0] != 480 || spy.sizes[0][1] != 360 {
			t.Fatalf("expected only SetContentSize(480,360) Resized, got %v (events=%v)", spy.sizes, spy.events)
		}
		if slices.Contains(spy.events, "frame") {
			t.Fatalf("stale revokePresentation leaked after SetContentSize: %v", spy.events)
		}
	})

	t.Run("close-in-titlebar-stops-remaining", func(t *testing.T) {
		w, spy := newWin(t)
		spy.onTitleBar = func() { w.Close() }
		w.applyConfigure(wlConfigureState{csd: false, maximized: true, suspended: true, width: 800, height: 600, hasToplevel: true})
		want := []string{"titlebar", "closed"}
		if !slices.Equal(spy.events, want) {
			t.Fatalf("events = %v, want %v", spy.events, want)
		}
	})

	t.Run("hide-activate-aba-in-titlebar-stops-stale-plan", func(t *testing.T) {
		w, spy := newWin(t)
		spy.onTitleBar = func() {
			w.hideSurface()
			w.activateSurface()
		}
		w.applyConfigure(wlConfigureState{csd: false, maximized: true, suspended: true, width: 800, height: 600, hasToplevel: true})
		want := []string{"titlebar", "visibility", "visibility"}
		if !slices.Equal(spy.events, want) {
			t.Fatalf("events = %v, want %v", spy.events, want)
		}
	})

	t.Run("setsize-in-titlebar-blocks-stale-resized", func(t *testing.T) {
		w, spy := newWin(t)
		spy.onTitleBar = func() {
			w.SetSize(500, 400)
		}
		// Keep state normal so SetSize applies and increments notifyGen.
		w.applyConfigure(wlConfigureState{csd: false, suspended: true, width: 800, height: 600, hasToplevel: true})
		if len(spy.sizes) != 1 || spy.sizes[0][0] != 500 || spy.sizes[0][1] != 400 {
			t.Fatalf("expected only SetSize(500,400) Resized, got %v (events=%v)", spy.sizes, spy.events)
		}
		if slices.Contains(spy.events, "frame") {
			t.Fatalf("stale revokePresentation leaked after SetSize: %v", spy.events)
		}
	})

	t.Run("hide-inside-activate-deferred-configure-suppresses-visibility-true", func(t *testing.T) {
		w, spy := newWin(t)
		w.hidden = true
		w.initialSent = true
		w.deferred = wlConfigureState{serial: 42, hasSerial: true, csd: false, width: 400, height: 300, hasToplevel: true}
		spy.onTitleBar = func() {
			w.hideSurface()
		}
		w.activateSurface()
		if slices.Contains(spy.visibility, true) {
			t.Fatalf("VisibilityChanged(true) fired after reentrant hideSurface: %v", spy.visibility)
		}
	})
}

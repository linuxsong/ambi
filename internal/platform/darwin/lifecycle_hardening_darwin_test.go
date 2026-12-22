//go:build darwin && !ios && arm64

package darwin

import (
	"os"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/platform"
)

type darwinLifecycleStubHandler struct {
	platform.Handler
	closedCount int
	dragEvents  []platform.ExternalDragEvent
	onDrag      func(platform.ExternalDragEvent)
}

func (h *darwinLifecycleStubHandler) Closed() { h.closedCount++ }
func (h *darwinLifecycleStubHandler) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	h.dragEvents = append(h.dragEvents, e)
	if h.onDrag != nil {
		h.onDrag(e)
	}
	return platform.DragNone
}

var (
	testNotifAttOnce  sync.Once
	testNotifAttClass objc.Class
	testNotifAttCalls int
)

func registerTestNotifAttachmentClass() objc.Class {
	testNotifAttOnce.Do(func() {
		if err := loadRuntime(); err != nil {
			panic(err)
		}
		var err error
		testNotifAttClass, err = objc.RegisterClass(
			"AmbiTestNotifAttachmentHost",
			objc.GetClass("NSObject"),
			nil,
			nil,
			[]objc.MethodDef{
				{
					Cmd: sel("attachmentWithIdentifier:URL:options:error:"),
					Fn: func(self objc.ID, _ objc.SEL, id, url, opts objc.ID, outErr *objc.ID) objc.ID {
						testNotifAttCalls++
						// Grow Go's stack inside the ObjC callback before writing
						// to *outErr to prove purego keeps outErr valid across stacks.
						var grow func(int) int
						grow = func(n int) int {
							if n <= 0 {
								return 1
							}
							var buf [256]byte
							buf[0] = byte(n)
							return int(buf[0]) + grow(n-1)
						}
						_ = grow(16)
						runtime.GC()
						if outErr != nil {
							*outErr = objc.ID(0x13572468)
						}
						return 0
					},
				},
			},
		)
		if err != nil {
			panic(err)
		}
	})
	return testNotifAttClass
}

func TestDarwinShutdownClosesTrackedWindowsTraysAndFlushesDestroys(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	a := &app{}
	h1 := &darwinLifecycleStubHandler{}
	h2 := &darwinLifecycleStubHandler{}

	var w1, w2 *window
	var tr *tray
	var fakeView1, fakeDel1, fakeView2, fakeDel2 objc.ID
	var rel1 func()
	onAnyMain(t, func() {
		withPool(func() {
			fakeView1 = send(send(class("NSObject"), "alloc"), "init")
			fakeDel1 = send(send(class("NSObject"), "alloc"), "init")
			fakeView2 = send(send(class("NSObject"), "alloc"), "init")
			fakeDel2 = send(send(class("NSObject"), "alloc"), "init")
		})
		w1 = &window{app: a, h: h1, hidden: true, phase: phaseInitializing, view: fakeView1, delegate: fakeDel1}
		w2 = &window{app: a, h: h2, hidden: true, phase: phaseInitializing, view: fakeView2, delegate: fakeDel2}
		viewWindows[fakeView1] = w1
		delegateWindows[fakeDel1] = w1
		viewWindows[fakeView2] = w2
		delegateWindows[fakeDel2] = w2

		a.trackWindow(w1)
		a.trackWindow(w2)

		tr = &tray{app: a}
		a.trackTray(tr)

		rel1 = w1.HoldDestroy()
		if rel1 == nil {
			t.Error("HoldDestroy returned nil before shutdown")
			return
		}
		a.shutdown()
	})
	defer onAnyMain(t, func() {
		delete(viewWindows, fakeView1)
		delete(delegateWindows, fakeDel1)
		delete(viewWindows, fakeView2)
		delete(delegateWindows, fakeDel2)
	})
	if t.Failed() {
		return
	}

	if !a.shuttingDown {
		t.Fatal("shutdown did not set shuttingDown=true")
	}
	if !tr.closed {
		t.Fatal("shutdown did not close tracked tray")
	}
	if !w1.closed || !w2.closed || h1.closedCount != 1 || h2.closedCount != 1 {
		t.Fatalf("shutdown missed open window teardown: w1=(%v,%d) w2=(%v,%d)",
			w1.closed, h1.closedCount, w2.closed, h2.closedCount)
	}
	if w1.destroyed {
		t.Fatal("window with live HoldDestroy was finalized prematurely")
	}
	if !w2.destroyed {
		t.Fatal("window without holds was not synchronously finalized by shutdown")
	}

	// Releasing w1's GPU hold posts w1.finalize to a stopped loop;
	// FlushPendingDestroys must finalize w1 synchronously on the main thread without needing Run().
	rel1()
	onAnyMain(t, func() {
		a.FlushPendingDestroys()
	})
	if !w1.destroyed {
		t.Fatal("FlushPendingDestroys did not finalize w1 once HoldDestroy released")
	}
	if len(a.windows) != 0 || len(a.trays) != 0 {
		t.Fatalf("tracked slices still populated after flush: windows=%d trays=%d", len(a.windows), len(a.trays))
	}

	onAnyMain(t, func() {
		if _, err := a.NewWindow(platform.WindowOptions{Width: 100, Height: 100}, &darwinLifecycleStubHandler{}); err == nil {
			t.Error("NewWindow succeeded during shuttingDown")
		}
		if _, err := a.NewTray(platform.TraySpec{}, &darwinTrayMenuOpeningSpy{}); err == nil {
			t.Error("NewTray succeeded during shuttingDown")
		}
		if _, err := a.NewTrayPanel(tr, platform.TrayPanelOptions{Width: 100, Height: 100}, &darwinLifecycleStubHandler{}); err == nil {
			t.Error("NewTrayPanel succeeded during shuttingDown")
		}
	})
}

func TestDarwinCloseDragLeaveReentrancySingleTeardown(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	a := &app{}
	h := &darwinLifecycleStubHandler{}
	var w *window
	h.onDrag = func(e platform.ExternalDragEvent) {
		if e.Kind == platform.ExternalDragLeave {
			if !w.closed {
				t.Error("w.closed must already be true before ExternalDragLeave on close")
			}
			// Reentrant Window.Close inside Leave must be an immediate no-op.
			w.Close()
		}
	}
	w = &window{
		app:           a,
		h:             h,
		hidden:        true,
		phase:         phaseInitializing,
		extDragActive: true,
	}

	onAnyMain(t, func() {
		w.Close()
		w.Close()
	})

	if h.closedCount != 1 {
		t.Fatalf("Closed called %d times, want 1", h.closedCount)
	}
	if len(h.dragEvents) != 1 || h.dragEvents[0].Kind != platform.ExternalDragLeave {
		t.Fatalf("drag events = %+v, want single ExternalDragLeave", h.dragEvents)
	}
}

var (
	testTraySpyOnce       sync.Once
	testTrayBtnClass      objc.Class
	testTrayMenuClass     objc.Class
	testTrayEventClass    objc.Class
	testTrayPerformClicks int
)

func registerTestTraySpies() (objc.Class, objc.Class, objc.Class) {
	testTraySpyOnce.Do(func() {
		if err := loadRuntime(); err != nil {
			panic(err)
		}
		var err error
		testTrayBtnClass, err = objc.RegisterClass(
			"AmbiTestTraySpyButton",
			objc.GetClass("NSObject"),
			nil,
			nil,
			[]objc.MethodDef{
				{Cmd: sel("button"), Fn: func(self objc.ID, _ objc.SEL) objc.ID { return self }},
				{Cmd: sel("window"), Fn: func(objc.ID, objc.SEL) objc.ID { return 0x4242 }},
				{Cmd: sel("setMenu:"), Fn: func(objc.ID, objc.SEL, objc.ID) {}},
				{Cmd: sel("performClick:"), Fn: func(objc.ID, objc.SEL, objc.ID) { testTrayPerformClicks++ }},
			},
		)
		if err != nil {
			panic(err)
		}
		testTrayMenuClass, err = objc.RegisterClass(
			"AmbiTestTraySpyMenu",
			objc.GetClass("NSObject"),
			nil,
			nil,
			[]objc.MethodDef{
				{Cmd: sel("numberOfItems"), Fn: func(objc.ID, objc.SEL) int64 { return 1 }},
			},
		)
		if err != nil {
			panic(err)
		}
		testTrayEventClass, err = objc.RegisterClass(
			"AmbiTestTraySpyEvent",
			objc.GetClass("NSObject"),
			nil,
			nil,
			[]objc.MethodDef{
				{Cmd: sel("window"), Fn: func(objc.ID, objc.SEL) objc.ID { return 0x4242 }},
				{Cmd: sel("type"), Fn: func(objc.ID, objc.SEL) uint64 { return eventTypeRightMouseUp }},
				{Cmd: sel("modifierFlags"), Fn: func(objc.ID, objc.SEL) uint64 { return 0 }},
			},
		)
		if err != nil {
			panic(err)
		}
	})
	return testTrayBtnClass, testTrayMenuClass, testTrayEventClass
}

func TestDarwinTrayClickMenuOpeningReentrantCloseSkipsOpenMenu(t *testing.T) {
	btnCls, menuCls, evCls := registerTestTraySpies()
	for _, tc := range []struct {
		name   string
		mutate func(*app, *tray)
	}{
		{
			name:   "close-tray",
			mutate: func(_ *app, tr *tray) { tr.closed = true },
		},
		{
			name:   "shutdown-app",
			mutate: func(a *app, _ *tray) { a.shuttingDown = true },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testTrayPerformClicks = 0
			var openedCalls int
			a := &app{}
			h := &darwinTrayMenuOpeningSpy{}
			var tHost *tray
			h.onOpening = func() {
				openedCalls++
				tc.mutate(a, tHost)
			}
			var item, menu, ev objc.ID
			withPool(func() {
				item = send(send(objc.ID(btnCls), "alloc"), "init")
				menu = send(send(objc.ID(menuCls), "alloc"), "init")
				ev = send(send(objc.ID(evCls), "alloc"), "init")
			})
			defer withPool(func() {
				send(item, "release")
				send(menu, "release")
				send(ev, "release")
			})
			tHost = &tray{app: a, h: h, item: item, menu: menu, activate: true}
			withPool(func() {
				tHost.clicked(ev)
			})
			if openedCalls != 1 {
				t.Fatalf("MenuOpening calls = %d, want 1", openedCalls)
			}
			if testTrayPerformClicks != 0 {
				t.Fatalf("performClick: ran %d times after %s inside MenuOpening, want 0", testTrayPerformClicks, tc.name)
			}
		})
	}
}

type darwinTrayMenuOpeningSpy struct {
	platform.TrayHandler
	onOpening func()
}

func (s *darwinTrayMenuOpeningSpy) Activated()   {}
func (s *darwinTrayMenuOpeningSpy) MenuOpening() { s.onOpening() }

func TestDarwinNotificationAttachmentTypedErrorOutPtr(t *testing.T) {
	cls := registerTestNotifAttachmentClass()
	testNotifAttCalls = 0
	var got objc.ID
	withPool(func() {
		host := send(send(objc.ID(cls), "alloc"), "init")
		defer send(host, "release")
		var nsErr objc.ID
		att := newNotificationAttachmentWithClass(host, nsString("icon"), objc.ID(0), &nsErr)
		got = nsErr
		if att != 0 {
			t.Fatalf("stub attachment = %v, want 0", att)
		}
	})
	if testNotifAttCalls != 1 {
		t.Fatalf("attachment selector calls = %d, want 1", testNotifAttCalls)
	}
	if got != objc.ID(0x13572468) {
		t.Fatalf("typed *objc.ID outErr = %#x, want 0x13572468", got)
	}
}

func TestDarwinReclaimSafepointCallbackDepthAndShutdownOrder(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	onAnyMain(t, func() {
		a := &app{}
		h1 := &darwinLifecycleStubHandler{}
		h2 := &darwinLifecycleStubHandler{}

		var closeOrder []string
		var fakeView1, fakeDel1, fakeView2, fakeDel2 objc.ID
		var trayObj1, trayObj2 objc.ID
		withPool(func() {
			fakeView1 = send(send(class("NSObject"), "alloc"), "init")
			fakeDel1 = send(send(class("NSObject"), "alloc"), "init")
			fakeView2 = send(send(class("NSObject"), "alloc"), "init")
			fakeDel2 = send(send(class("NSObject"), "alloc"), "init")
			// Extra retain each so pendingReleases release doesn't under-retain our cleanup check,
			// while retaining a distinct menu/target-like object whose retainCount drops on release.
			trayObj1 = send(send(class("NSObject"), "alloc"), "init")
			trayObj2 = send(send(class("NSObject"), "alloc"), "init")
		})
		w1 := &window{app: a, h: &darwinCloseOrderSpy{onClosed: func() { closeOrder = append(closeOrder, "w1") }, inner: h1}, hidden: true, phase: phaseInitializing, view: fakeView1, delegate: fakeDel1}
		w2 := &window{app: a, h: &darwinCloseOrderSpy{onClosed: func() { closeOrder = append(closeOrder, "w2") }, inner: h2}, hidden: true, phase: phaseInitializing, view: fakeView2, delegate: fakeDel2}
		viewWindows[fakeView1] = w1
		delegateWindows[fakeDel1] = w1
		viewWindows[fakeView2] = w2
		delegateWindows[fakeDel2] = w2
		defer func() {
			delete(viewWindows, fakeView1)
			delete(delegateWindows, fakeDel1)
			delete(viewWindows, fakeView2)
			delete(delegateWindows, fakeDel2)
		}()

		a.trackWindow(w1)
		a.trackWindow(w2)

		// While running=true, FlushPendingDestroys must refuse early flush.
		a.running = true
		w1.Close()
		a.FlushPendingDestroys()
		if w1.destroyed {
			t.Error("FlushPendingDestroys finalized window while app.running=true")
			return
		}

		// While callbackDepth > 0 (nested callback / performClick / runModal), neither
		// drainPosted nor drainReclaimSafepoint may finalize queued objects.
		a.enterCallback()
		a.scheduleRelease(trayObj1, trayObj2)
		var postedRan bool
		a.Post(func() { postedRan = true })
		a.drainPosted()
		a.drainReclaimSafepoint()
		if !postedRan || w1.destroyed || len(a.pendingReleases) != 2 {
			t.Errorf("reclaim ran inside callbackDepth>0: posted=%v destroyed=%v pendingReleases=%d",
				postedRan, w1.destroyed, len(a.pendingReleases))
			return
		}
		a.leaveCallback()
		if a.callbackDepth != 0 {
			t.Errorf("callbackDepth after leave = %d, want 0", a.callbackDepth)
			return
		}

		// At callbackDepth==0 safepoint, drainPosted runs queued closures without
		// reclaiming; only the default-mode reclaim safepoint drains pending destroys.
		var postedAtDepthZero bool
		a.Post(func() { postedAtDepthZero = true })
		a.drainPosted()
		if !postedAtDepthZero || w1.destroyed || len(a.pendingReleases) != 2 {
			t.Errorf("drainPosted touched reclaim objects: posted=%v destroyed=%v pendingReleases=%d",
				postedAtDepthZero, w1.destroyed, len(a.pendingReleases))
			return
		}
		a.drainReclaimSafepoint()
		if !w1.destroyed || len(a.pendingReleases) != 0 {
			t.Errorf("safepoint drainReclaimSafepoint failed to reclaim: w1.destroyed=%v pendingReleases=%d", w1.destroyed, len(a.pendingReleases))
			return
		}

		// shutdown() while !running walks snapshot in reverse order and closes Post queue under lock.
		a.running = false
		a.trackWindow(w2)
		var postAfterShutdown bool
		a.shutdown()
		a.Post(func() { postAfterShutdown = true })
		if !w2.closed || !w2.destroyed || !a.dead.Load() {
			t.Errorf("shutdown state mismatch: w2=(%v,%v) dead=%v", w2.closed, w2.destroyed, a.dead.Load())
			return
		}
		a.mu.Lock()
		qLen := len(a.queue)
		a.mu.Unlock()
		if qLen != 0 || postAfterShutdown {
			t.Errorf("Post accepted closure after shutdown: qLen=%d ran=%v", qLen, postAfterShutdown)
			return
		}

		// nil t.app in tray.clicked after MenuOpening must not panic.
		h3 := &darwinTrayMenuOpeningSpy{}
		trNilApp := &tray{h: h3}
		h3.onOpening = func() { trNilApp.closed = true }
		btnCls, menuCls, evCls := registerTestTraySpies()
		var item, menu, ev objc.ID
		withPool(func() {
			item = send(send(objc.ID(btnCls), "alloc"), "init")
			menu = send(send(objc.ID(menuCls), "alloc"), "init")
			ev = send(send(objc.ID(evCls), "alloc"), "init")
		})
		defer withPool(func() {
			send(item, "release")
			send(menu, "release")
			send(ev, "release")
		})
		trNilApp.item, trNilApp.menu, trNilApp.activate = item, menu, true
		withPool(func() { trNilApp.clicked(ev) })
	})
}

type darwinCloseOrderSpy struct {
	platform.Handler
	inner    *darwinLifecycleStubHandler
	onClosed func()
}

func (s *darwinCloseOrderSpy) Closed() {
	if s.inner != nil {
		s.inner.Closed()
	}
	if s.onClosed != nil {
		s.onClosed()
	}
}

func TestDarwinDefaultModeReclaimIsolatesMenuTrackingReadPasteboardAndCrossThreadHold(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	onAnyMain(t, func() {
		mainLoop := cfRunLoopGetMain()
		var a *app
		if gui != nil {
			a = gui
		} else {
			ctx := cfRunLoopSourceContext{Perform: runLoopPerformCallback}
			src := cfRunLoopSourceCreate(0, 0, &ctx)
			if src == 0 {
				t.Error("cfRunLoopSourceCreate(post) returned 0")
				return
			}
			reclaimCtx := cfRunLoopSourceContext{Perform: reclaimRunLoopPerformCallback}
			reclaimSrc := cfRunLoopSourceCreate(0, 0, &reclaimCtx)
			if reclaimSrc == 0 {
				cfReleaseDisplay(src)
				t.Error("cfRunLoopSourceCreate(reclaim) returned 0")
				return
			}
			cfRunLoopAddSource(mainLoop, src, kCFRunLoopCommonModes)
			cfRunLoopAddSource(mainLoop, reclaimSrc, kCFRunLoopDefaultMode)

			a = &app{
				mainLoop:      mainLoop,
				source:        src,
				reclaimSource: reclaimSrc,
				running:       true,
			}
			testRunLoopApp.Store(a)
			defer func() {
				testRunLoopApp.Store(nil)
				cfRunLoopRemoveSource(mainLoop, src, kCFRunLoopCommonModes)
				cfRunLoopRemoveSource(mainLoop, reclaimSrc, kCFRunLoopDefaultMode)
				cfReleaseDisplay(src)
				cfReleaseDisplay(reclaimSrc)
			}()
		}

		newTestWindow := func() (*window, func()) {
			var fakeView, fakeDel objc.ID
			withPool(func() {
				fakeView = send(send(class("NSObject"), "alloc"), "init")
				fakeDel = send(send(class("NSObject"), "alloc"), "init")
			})
			w := &window{
				app:      a,
				h:        &darwinLifecycleStubHandler{},
				hidden:   true,
				phase:    phaseInitializing,
				view:     fakeView,
				delegate: fakeDel,
			}
			viewWindows[fakeView] = w
			delegateWindows[fakeDel] = w
			a.trackWindow(w)
			return w, func() {
				delete(viewWindows, fakeView)
				delete(delegateWindows, fakeDel)
				a.untrackWindow(w)
				if !w.destroyed {
					w.destroyed = true
					withPool(func() {
						send(fakeView, "release")
						send(fakeDel, "release")
					})
				}
			}
		}

		// 1. Nested menu tracking mode runs Post closures via CommonModes without
		// firing reclaimSource, which runs only after returning to DefaultMode.
		w1, cleanW1 := newTestWindow()
		defer cleanW1()
		var trayObj1 objc.ID
		withPool(func() { trayObj1 = send(send(class("NSObject"), "alloc"), "init") })
		defer func() {
			if slices.Contains(a.pendingReleases, trayObj1) {
				a.pendingReleases = slices.DeleteFunc(a.pendingReleases, func(id objc.ID) bool { return id == trayObj1 })
				withPool(func() { send(trayObj1, "release") })
			}
		}()
		w1.Close()
		a.scheduleRelease(trayObj1)

		var postedInTracking bool
		a.Post(func() { postedInTracking = true })
		cf, err := purego.Dlopen(pathCF, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			t.Errorf("dlopen CoreFoundation: %v", err)
			return
		}
		var addCommonMode func(rl, mode uintptr)
		purego.RegisterLibFunc(&addCommonMode, cf, "CFRunLoopAddCommonMode")
		var trackingMode objc.ID
		withPool(func() {
			trackingMode = send(nsString("NSEventTrackingRunLoopMode"), "retain")
		})
		defer func() {
			if gui == nil && a.source != 0 {
				cfRunLoopRemoveSource(mainLoop, a.source, uintptr(trackingMode))
			}
			cfReleaseDisplay(uintptr(trackingMode))
		}()
		withPool(func() {
			// AppKit registers NSEventTrackingRunLoopMode as a common mode when its
			// run loop starts; register it explicitly for this headless CFRunLoop test.
			if gui == nil {
				addCommonMode(mainLoop, uintptr(trackingMode))
			}
			deadline := time.Now().Add(300 * time.Millisecond)
			for !postedInTracking && time.Now().Before(deadline) {
				cfRunLoopRunInMode(uintptr(trackingMode), 0.01, true)
			}
		})
		if !postedInTracking {
			t.Error("Post closure did not run in NSEventTrackingRunLoopMode")
			return
		}
		if w1.destroyed || !slices.Contains(a.pendingReleases, trayObj1) {
			t.Errorf("reclaim ran inside tracking mode: w1.destroyed=%v pendingReleases=%d",
				w1.destroyed, len(a.pendingReleases))
			return
		}
		withPool(func() {
			deadline := time.Now().Add(300 * time.Millisecond)
			for (!w1.destroyed || slices.Contains(a.pendingReleases, trayObj1)) && time.Now().Before(deadline) {
				cfRunLoopRunInMode(kCFRunLoopDefaultMode, 0.01, true)
			}
		})
		if !w1.destroyed || slices.Contains(a.pendingReleases, trayObj1) {
			t.Errorf("default mode did not flush reclaim after tracking: w1.destroyed=%v pendingReleases=%d",
				w1.destroyed, len(a.pendingReleases))
			return
		}

		// 2. Outermost readPasteboard exit re-wakes default-mode reclaimSource if a
		// default-mode turn ran while pasteboardReads > 0 blocked reclamation.
		w2, cleanW2 := newTestWindow()
		defer cleanW2()
		var trayObj2 objc.ID
		withPool(func() { trayObj2 = send(send(class("NSObject"), "alloc"), "init") })
		defer func() {
			if slices.Contains(a.pendingReleases, trayObj2) {
				a.pendingReleases = slices.DeleteFunc(a.pendingReleases, func(id objc.ID) bool { return id == trayObj2 })
				withPool(func() { send(trayObj2, "release") })
			}
		}()
		failedDuringPasteboard := false
		a.readPasteboard(func() {
			w2.Close()
			a.scheduleRelease(trayObj2)
			withPool(func() {
				cfRunLoopRunInMode(kCFRunLoopDefaultMode, 0.02, true)
			})
			if w2.destroyed || !slices.Contains(a.pendingReleases, trayObj2) {
				t.Errorf("reclaim ran during readPasteboard: w2.destroyed=%v pendingReleases=%d",
					w2.destroyed, len(a.pendingReleases))
				failedDuringPasteboard = true
			}
		})
		if failedDuringPasteboard {
			return
		}
		withPool(func() {
			deadline := time.Now().Add(300 * time.Millisecond)
			for (!w2.destroyed || slices.Contains(a.pendingReleases, trayObj2)) && time.Now().Before(deadline) {
				cfRunLoopRunInMode(kCFRunLoopDefaultMode, 0.01, true)
			}
		})
		if !w2.destroyed || slices.Contains(a.pendingReleases, trayObj2) {
			t.Errorf("readPasteboard exit did not wake default-mode reclaim: w2.destroyed=%v pendingReleases=%d",
				w2.destroyed, len(a.pendingReleases))
			return
		}

		// 3. Releasing HoldDestroy on a background goroutine wakes reclaimSource directly.
		w3, cleanW3 := newTestWindow()
		defer cleanW3()
		rel := w3.HoldDestroy()
		if rel == nil {
			t.Error("HoldDestroy returned nil")
			return
		}
		w3.Close()
		withPool(func() {
			cfRunLoopRunInMode(kCFRunLoopDefaultMode, 0.01, true)
		})
		if w3.destroyed {
			t.Error("held window finalized before HoldDestroy release")
			return
		}
		done := make(chan struct{})
		go func() {
			rel()
			close(done)
		}()
		deadline := time.Now().Add(2 * time.Second)
		withPool(func() {
			for !w3.destroyed && time.Now().Before(deadline) {
				cfRunLoopRunInMode(kCFRunLoopDefaultMode, 0.02, true)
			}
		})
		<-done
		if !w3.destroyed {
			t.Error("background HoldDestroy.Release did not wake default-mode reclaim")
		}
	})
}

type darwinAccessKitTestHandler struct {
	*darwinLifecycleStubHandler
	onPubChanged func()
	onTextLines  func(string) (platform.AccessibleText, bool)
}

func (h *darwinAccessKitTestHandler) AccessibilityPublicationChanged() {
	if h.onPubChanged != nil {
		h.onPubChanged()
	}
}

func (h *darwinAccessKitTestHandler) TextLines(id string) (platform.AccessibleText, bool) {
	if h.onTextLines != nil {
		return h.onTextLines(id)
	}
	return platform.AccessibleText{}, false
}

func TestDarwinAccessKitFlushAndQueryReschedule(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	if err := registerClasses(); err != nil {
		t.Fatalf("registerClasses: %v", err)
	}
	t.Setenv("AMBI_ACCESSKIT", "1")

	var libOK bool
	onAnyMain(t, func() {
		lib := loadWindowAccessKit()
		if lib == nil {
			if os.Getenv("AMBI_ACCESSKIT_LIB") != "" {
				t.Error("loadWindowAccessKit returned nil when AMBI_ACCESSKIT_LIB is set")
			}
			return
		}
		libOK = true

		var nsApp objc.ID
		withPool(func() {
			nsApp = send(class("NSApplication"), "sharedApplication")
		})
		a := &app{nsApp: nsApp}
		drainPosted := func() int {
			a.mu.Lock()
			budget := len(a.queue)
			a.mu.Unlock()
			ran := 0
			for ; budget > 0; budget-- {
				a.mu.Lock()
				if len(a.queue) == 0 {
					a.mu.Unlock()
					return ran
				}
				fn := a.queue[0]
				a.queue = a.queue[1:]
				a.mu.Unlock()
				fn()
				ran++
			}
			return ran
		}

		makeOffscreenAXWindow := func(h *darwinAccessKitTestHandler) (*window, func()) {
			var nsWin, view objc.ID
			rect := nsRect{Size: nsSize{W: 200, H: 120}}
			withPool(func() {
				nsWin = send(send(class("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:",
					rect, uint64(styleTitled), uint64(backingBuffered), false)
				send(nsWin, "setReleasedWhenClosed:", false)
				view = send(send(objc.ID(clsAccessKitView), "alloc"), "initWithFrame:", rect)
				send(nsWin, "setContentView:", view)
				send(nsWin, "makeFirstResponder:", view)
			})
			w := &window{
				app:           a,
				h:             h,
				nsWindow:      nsWin,
				view:          view,
				hidden:        true,
				ready:         true,
				scale:         1,
				focusReported: true,
			}
			viewWindows[view] = w
			w.accessKit = &accessKitWindow{}
			w.accessKit.adapter = lib.NewAdapter(uintptr(view), false, 1, h, a.Post, w.activateAccessKit)
			return w, func() {
				w.closed = true
				if w.accessKit != nil && w.accessKit.adapter != nil {
					w.accessKit.adapter.Close()
				}
				delete(viewWindows, view)
				withPool(func() {
					send(nsWin, "setContentView:", objc.ID(0))
					send(view, "release")
					send(nsWin, "close")
					send(nsWin, "release")
				})
			}
		}

		textTree := func(label string) *platform.AXNode {
			return &platform.AXNode{
				ID: "win", Role: "window", Label: label, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: true},
				},
			}
		}
		sampleText := func(id string) platform.AccessibleText {
			return platform.AccessibleText{
				ID:   id,
				Text: "abc",
				Lines: []platform.TextLine{
					{ID: 1, Start: 0, End: 3, Width: 24, Height: 14, Clusters: []int{1, 1, 1}, WordStarts: []int{0}},
				},
			}
		}

		// 1. Placeholder -> first flushAccessKit promotes Active directly, and
		// flushAccessKit reschedules when Pending() becomes true inside Update().
		var reenteredInFlush bool
		var textLinesFlush int
		var wFlush *window
		hFlush := &darwinAccessKitTestHandler{
			darwinLifecycleStubHandler: &darwinLifecycleStubHandler{},
			onTextLines: func(id string) (platform.AccessibleText, bool) {
				textLinesFlush++
				if !reenteredInFlush {
					reenteredInFlush = true
					wFlush.accessKit.adapter.SetRoot(nil)
					wFlush.accessKit.adapter.SetRoot(textTree("FlushLatest"))
				}
				return sampleText(id), true
			},
		}
		var cleanFlush func()
		wFlush, cleanFlush = makeOffscreenAXWindow(hFlush)
		defer cleanFlush()

		withPool(func() {
			_ = accessKitChildren(wFlush.view, sel("accessibilityChildren"))
		})
		if !wFlush.PublishesAccessibility() || wFlush.accessKit.adapter.Pending() || len(a.queue) != 0 {
			t.Errorf("Placeholder state unexpected: publishes=%v pending=%v queue=%d",
				wFlush.PublishesAccessibility(), wFlush.accessKit.adapter.Pending(), len(a.queue))
			return
		}

		wFlush.SetAccessibility(textTree("FlushFirst"))
		if len(a.queue) != 1 || !wFlush.accessKit.posted {
			t.Errorf("SetAccessibility did not post flush: queue=%d posted=%v", len(a.queue), wFlush.accessKit.posted)
			return
		}
		drainPosted()
		if !reenteredInFlush || textLinesFlush != 1 {
			t.Errorf("flush TextLines reentrancy did not run: reentered=%v count=%d", reenteredInFlush, textLinesFlush)
			return
		}
		if !wFlush.accessKit.adapter.Pending() || !wFlush.accessKit.posted || !wFlush.accessKit.updateNeeded || len(a.queue) != 1 {
			t.Errorf("flushAccessKit did not reschedule Pending() after TextLines SetRoot: pending=%v posted=%v updateNeeded=%v queue=%d",
				wFlush.accessKit.adapter.Pending(), wFlush.accessKit.posted, wFlush.accessKit.updateNeeded, len(a.queue))
			return
		}
		drainPosted()
		if textLinesFlush != 2 || wFlush.accessKit.adapter.Pending() || wFlush.accessKit.posted || len(a.queue) != 0 {
			t.Errorf("rescheduled flush failed to settle: textLines=%d pending=%v posted=%v queue=%d",
				textLinesFlush, wFlush.accessKit.adapter.Pending(), wFlush.accessKit.posted, len(a.queue))
			return
		}

		// 2. All three query entry points (Children, Focused, HitTest) reschedule
		// when Pending() becomes true during activation/query.
		for _, tc := range []struct {
			name  string
			query func(*window)
		}{
			{
				name: "accessKitChildren",
				query: func(w *window) {
					_ = accessKitChildren(w.view, sel("accessibilityChildren"))
				},
			},
			{
				name: "accessKitFocused",
				query: func(w *window) {
					if !w.viewFocused() {
						t.Error("offscreen view is not first responder for accessKitFocused")
						return
					}
					_ = accessKitFocused(w.view, sel("accessibilityFocusedUIElement"))
				},
			},
			{
				name: "accessKitHitTest",
				query: func(w *window) {
					_ = accessKitHitTest(w.view, sel("accessibilityHitTest:"), nsPoint{X: 10, Y: 10})
				},
			},
		} {
			var reenteredQuery bool
			var queryTextLines int
			var wq *window
			hq := &darwinAccessKitTestHandler{
				darwinLifecycleStubHandler: &darwinLifecycleStubHandler{},
				onPubChanged: func() {
					// Set root directly on the adapter (without SetAccessibility pre-posting)
					// so only the query exit reschedule path can enqueue flushAccessKit.
					wq.accessKit.adapter.SetRoot(textTree(tc.name + "-First"))
				},
				onTextLines: func(id string) (platform.AccessibleText, bool) {
					queryTextLines++
					if !reenteredQuery {
						reenteredQuery = true
						wq.accessKit.adapter.SetRoot(nil)
						wq.accessKit.adapter.SetRoot(textTree(tc.name + "-Latest"))
					}
					return sampleText(id), true
				},
			}
			var cleanQ func()
			wq, cleanQ = makeOffscreenAXWindow(hq)

			if len(a.queue) != 0 || wq.accessKit.posted {
				t.Errorf("%s: unexpected pre-query schedule state: queue=%d posted=%v", tc.name, len(a.queue), wq.accessKit.posted)
				cleanQ()
				continue
			}

			withPool(func() { tc.query(wq) })
			if !reenteredQuery || queryTextLines != 1 {
				t.Errorf("%s: activateUpdate did not invoke TextLines reentrancy: reentered=%v count=%d",
					tc.name, reenteredQuery, queryTextLines)
				cleanQ()
				continue
			}
			if !wq.accessKit.adapter.Pending() || !wq.accessKit.posted || !wq.accessKit.updateNeeded || len(a.queue) != 1 {
				t.Errorf("%s: query did not reschedule Pending(): pending=%v posted=%v updateNeeded=%v queue=%d",
					tc.name, wq.accessKit.adapter.Pending(), wq.accessKit.posted, wq.accessKit.updateNeeded, len(a.queue))
				cleanQ()
				continue
			}

			drainPosted()
			if queryTextLines != 2 || wq.accessKit.adapter.Pending() || wq.accessKit.posted || len(a.queue) != 0 {
				t.Errorf("%s: rescheduled flush failed to settle: textLines=%d pending=%v posted=%v queue=%d",
					tc.name, queryTextLines, wq.accessKit.adapter.Pending(), wq.accessKit.posted, len(a.queue))
			}
			cleanQ()
		}

		// 3. Reentrant nested flushAccessKit() during building (TextLines) or inQuery
		// (Children/Focused/HitTest) must perform 0 re-posts (no CommonModes spin) and
		// exit outer frame/query with exactly 1 rescheduled flush that delivers Latest.
		var reenteredBuildNested bool
		var buildNestedCount int
		var buildNestedRan, buildNestedQueueLen int
		var buildNestedPosted, buildNestedPending, buildNestedNeed bool
		var wBuild *window
		hBuild := &darwinAccessKitTestHandler{
			darwinLifecycleStubHandler: &darwinLifecycleStubHandler{},
			onTextLines: func(id string) (platform.AccessibleText, bool) {
				buildNestedCount++
				if buildNestedCount == 2 && !reenteredBuildNested {
					reenteredBuildNested = true
					wBuild.SetAccessibility(textTree("NestedBuildLatest"))
					// Simulate CommonModes nested loop draining the posted flushAccessKit while building==true.
					buildNestedRan = drainPosted()
					buildNestedPending = wBuild.accessKit.adapter.Pending()
					buildNestedPosted = wBuild.accessKit.posted
					buildNestedNeed = wBuild.accessKit.updateNeeded
					a.mu.Lock()
					buildNestedQueueLen = len(a.queue)
					a.mu.Unlock()
				}
				return sampleText(id), true
			},
		}
		var cleanBuild func()
		wBuild, cleanBuild = makeOffscreenAXWindow(hBuild)
		defer cleanBuild()

		withPool(func() {
			_ = accessKitChildren(wBuild.view, sel("accessibilityChildren"))
		})
		wBuild.SetAccessibility(textTree("NestedBuildFirst"))
		if ran := drainPosted(); ran != 1 || buildNestedCount != 1 {
			t.Errorf("building setup failed: ran=%d count=%d", ran, buildNestedCount)
			return
		}
		wBuild.SetAccessibility(textTree("NestedBuildOuter"))
		if ran := drainPosted(); ran != 1 || !reenteredBuildNested {
			t.Errorf("building nested trigger failed: ran=%d reentered=%v", ran, reenteredBuildNested)
			return
		}
		if buildNestedRan != 1 || buildNestedPending || buildNestedPosted || buildNestedNeed || buildNestedQueueLen != 0 {
			t.Errorf("nested flushAccessKit during building spun/misbehaved: ran=%d pending=%v posted=%v need=%v qLen=%d",
				buildNestedRan, buildNestedPending, buildNestedPosted, buildNestedNeed, buildNestedQueueLen)
			return
		}
		if len(a.queue) != 1 || !wBuild.accessKit.posted || !wBuild.accessKit.updateNeeded || !wBuild.accessKit.adapter.Pending() {
			t.Errorf("outer flushAccessKit exit did not schedule exactly 1 recovery flush: qLen=%d posted=%v need=%v pending=%v",
				len(a.queue), wBuild.accessKit.posted, wBuild.accessKit.updateNeeded, wBuild.accessKit.adapter.Pending())
			return
		}
		if ran := drainPosted(); ran != 1 || buildNestedCount != 3 || wBuild.accessKit.adapter.Pending() || wBuild.accessKit.posted || len(a.queue) != 0 {
			t.Errorf("rescheduled flush after building failed to settle Latest: ran=%d count=%d pending=%v posted=%v qLen=%d",
				ran, buildNestedCount, wBuild.accessKit.adapter.Pending(), wBuild.accessKit.posted, len(a.queue))
			return
		}

		for _, tc := range []struct {
			name  string
			query func(*window)
		}{
			{
				name: "accessKitChildren-nested",
				query: func(w *window) {
					_ = accessKitChildren(w.view, sel("accessibilityChildren"))
				},
			},
			{
				name: "accessKitFocused-nested",
				query: func(w *window) {
					if !w.viewFocused() {
						t.Error("offscreen view is not first responder for accessKitFocused-nested")
						return
					}
					_ = accessKitFocused(w.view, sel("accessibilityFocusedUIElement"))
				},
			},
			{
				name: "accessKitHitTest-nested",
				query: func(w *window) {
					_ = accessKitHitTest(w.view, sel("accessibilityHitTest:"), nsPoint{X: 10, Y: 10})
				},
			},
		} {
			var pubNestedRan, pubNestedQueueLen int
			var pubNestedPosted, pubNestedPending, pubNestedNeed bool
			var tlNestedRan, tlNestedQueueLen int
			var tlNestedPosted, tlNestedPending, tlNestedNeed bool
			var tlCalls int
			var wnq *window
			hnq := &darwinAccessKitTestHandler{
				darwinLifecycleStubHandler: &darwinLifecycleStubHandler{},
				onPubChanged: func() {
					wnq.accessKit.focusChanged = true
					wnq.SetAccessibility(textTree(tc.name + "-First"))
					pubNestedRan = drainPosted()
					pubNestedPending = wnq.accessKit.adapter.Pending()
					pubNestedPosted = wnq.accessKit.posted
					pubNestedNeed = wnq.accessKit.updateNeeded
					a.mu.Lock()
					pubNestedQueueLen = len(a.queue)
					a.mu.Unlock()
				},
				onTextLines: func(id string) (platform.AccessibleText, bool) {
					tlCalls++
					if tlCalls == 1 {
						// Flip focusReported temporarily so syncAccessKitState sets adapter.focusDirty=true
						// inside the query; only !inQuery && inNative==0 keeps Pending() false here.
						wnq.focusReported = false
						wnq.accessKit.focusChanged = true
						wnq.SetAccessibility(textTree(tc.name + "-Latest"))
						tlNestedRan = drainPosted()
						tlNestedPending = wnq.accessKit.adapter.Pending()
						tlNestedPosted = wnq.accessKit.posted
						tlNestedNeed = wnq.accessKit.updateNeeded
						a.mu.Lock()
						tlNestedQueueLen = len(a.queue)
						a.mu.Unlock()
						wnq.focusReported = true
						wnq.accessKit.adapter.SetFocused(true)
					}
					return sampleText(id), true
				},
			}
			var cleanNQ func()
			wnq, cleanNQ = makeOffscreenAXWindow(hnq)

			withPool(func() { tc.query(wnq) })
			if pubNestedRan != 1 || pubNestedPending || pubNestedPosted || pubNestedNeed || pubNestedQueueLen != 0 {
				t.Errorf("%s onPubChanged nested flush spun/misbehaved: ran=%d pending=%v posted=%v need=%v qLen=%d",
					tc.name, pubNestedRan, pubNestedPending, pubNestedPosted, pubNestedNeed, pubNestedQueueLen)
				cleanNQ()
				continue
			}
			if tlCalls != 1 || tlNestedRan != 1 || tlNestedPending || tlNestedPosted || tlNestedNeed || tlNestedQueueLen != 0 {
				t.Errorf("%s TextLines nested flush spun/misbehaved: tl=%d ran=%d pending=%v posted=%v need=%v qLen=%d",
					tc.name, tlCalls, tlNestedRan, tlNestedPending, tlNestedPosted, tlNestedNeed, tlNestedQueueLen)
				cleanNQ()
				continue
			}
			if len(a.queue) != 1 || !wnq.accessKit.posted || !wnq.accessKit.updateNeeded || !wnq.accessKit.adapter.Pending() {
				t.Errorf("%s outer query exit did not schedule exactly 1 recovery flush: qLen=%d posted=%v need=%v pending=%v",
					tc.name, len(a.queue), wnq.accessKit.posted, wnq.accessKit.updateNeeded, wnq.accessKit.adapter.Pending())
				cleanNQ()
				continue
			}
			if ran := drainPosted(); ran != 1 || tlCalls != 2 || wnq.accessKit.adapter.Pending() || wnq.accessKit.posted || len(a.queue) != 0 {
				t.Errorf("%s rescheduled flush failed to settle Latest: ran=%d tl=%d pending=%v posted=%v qLen=%d",
					tc.name, ran, tlCalls, wnq.accessKit.adapter.Pending(), wnq.accessKit.posted, len(a.queue))
			}
			cleanNQ()
		}
	})
	if !libOK && !t.Failed() {
		t.Skip("AccessKit library unavailable")
	}
}

func TestDarwinEndTitleBarObservationIdempotent(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	if err := registerClasses(); err != nil {
		t.Fatalf("registerClasses: %v", err)
	}
	onAnyMain(t, func() {
		withPool(func() {
			send(class("NSApplication"), "sharedApplication")
			rect := nsRect{Size: nsSize{W: 240, H: 160}}
			nsWin := send(send(class("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:",
				rect, uint64(styleTitled|styleClosable|styleFullSizeContentView), uint64(backingBuffered), true)
			send(nsWin, "setReleasedWhenClosed:", false)
			del := send(send(class("NSObject"), "alloc"), "init")
			defer func() {
				send(nsWin, "close")
				send(nsWin, "release")
				send(del, "release")
			}()

			// Calling endTitleBarObservation before startTitleBarObservation must not raise NSRangeException.
			w := &window{nsWindow: nsWin, delegate: del, titleBar: &overlayTitleBar{}}
			w.endTitleBarObservation()
			if w.titleBar != nil {
				t.Error("endTitleBarObservation did not clear w.titleBar")
				return
			}

			// Starting and ending twice must remain idempotent with zero NSRangeException.
			w.titleBar = &overlayTitleBar{}
			w.startTitleBarObservation()
			if !w.titleBar.observingLayout {
				t.Error("startTitleBarObservation did not mark observingLayout")
				return
			}
			w.endTitleBarObservation()
			w.endTitleBarObservation()
			if w.titleBar != nil {
				t.Error("repeated endTitleBarObservation left w.titleBar populated")
				return
			}
		})
	})
}

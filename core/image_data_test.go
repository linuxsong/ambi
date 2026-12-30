package core

import (
	"context"
	"errors"
	"image"
	"image/color"
	"math"
	"slices"
	"sync"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestImageBufferConcurrencyStableKeyAndPrivateCopy(t *testing.T) {
	t.Run("private_copy_stable_key_empty_and_zero_value", func(t *testing.T) {
		var nilImg *ImageBuffer
		if w, h := nilImg.Size(); w != 0 || h != 0 {
			t.Fatalf("nil ImageBuffer.Size() = (%d,%d), want (0,0)", w, h)
		}
		nilImg.Update(makeTestRGBA(2, 2, 1)) // safe no-op

		emptyImg := NewImageBuffer(nil)
		if w, h := emptyImg.Size(); w != 0 || h != 0 {
			t.Fatalf("NewImageBuffer(nil).Size() = (%d,%d), want (0,0)", w, h)
		}

		src := makeTestRGBA(4, 3, 10)
		d := NewImageBuffer(src)
		origKey := d.key
		origVer := d.version
		if w, h := d.Size(); w != 4 || h != 3 {
			t.Fatalf("Size() = (%d,%d), want (4,3)", w, h)
		}
		// Mutating caller *image.RGBA must not affect ImageBuffer pixels.
		origPix0 := d.rgba.Pix[0]
		src.Pix[0] ^= 0xff
		if d.rgba.Pix[0] != origPix0 {
			t.Fatal("NewImageBuffer must deep-copy *image.RGBA")
		}

		// Update from non-RGBA (NRGBA) keeps key stable and advances version.
		nrgba := image.NewNRGBA(image.Rect(2, 2, 7, 6))
		nrgba.SetNRGBA(2, 2, color.NRGBA{R: 200, G: 100, B: 50, A: 255})
		d.Update(nrgba)
		if d.key != origKey {
			t.Fatalf("Update changed ImageBuffer.key: %d -> %d", origKey, d.key)
		}
		if d.version <= origVer {
			t.Fatalf("Update did not increment version: %d -> %d", origVer, d.version)
		}
		if w, h := d.Size(); w != 5 || h != 4 {
			t.Fatalf("Size() after Update = (%d,%d), want (5,4)", w, h)
		}

		// Zero-value &ImageBuffer{} lazily allocates a stable key on first Update.
		var zero ImageBuffer
		zero.Update(makeTestRGBA(2, 2, 5))
		k1 := zero.key
		zero.Update(makeTestRGBA(3, 3, 6))
		if k1 == 0 || zero.key != k1 {
			t.Fatalf("zero-value ImageBuffer key stability failed: k1=%d k2=%d", k1, zero.key)
		}
	})

	t.Run("five_windows_heap_subs_and_five_canvas_nodes_extra", func(t *testing.T) {
		img := NewImageBuffer(makeTestRGBA(4, 4, 1))
		app := NewApp()

		// 5 windows (spills stackSubs [4] -> heapSubs) + 5 Canvas nodes in window 0 (spills inline [4] -> extra).
		wins := make([]*headlessCore, 5)
		paintCounts := make([]int, 5)
		for i := range wins {
			idx := i
			var root Element
			if idx == 0 {
				var nodes []Element
				for range 5 {
					nodes = append(nodes, Canvas(func(p *Painter) {
						paintCounts[idx]++
						p.DrawImageBuffer(img, Rect{X: 0, Y: 0, Width: 10, Height: 10})
					}).Style(NewStyle().Width(20).Height(20).Build()))
				}
				root = Row(nodes...)
			} else {
				root = Canvas(func(p *Painter) {
					paintCounts[idx]++
					p.DrawImageBuffer(img, Rect{X: 0, Y: 0, Width: 10, Height: 10})
				}).Style(NewStyle().Width(20).Height(20).Build())
			}
			wins[i] = newTestHeadless(t, corebridge.HeadlessConfig{
				App:                  app,
				Width:                120,
				Height:               40,
				Root:                 root,
				VerifyIncremental:    idx == 0,
				VerifyIncrementalSet: idx == 0,
			})
		}
		if got := img.subCount(); got != 5 {
			t.Fatalf("img.subCount() = %d, want 5", got)
		}

		// Concurrent background Update + UI frames with VerifyIncremental active on wins[0] (DE-2).
		var wg sync.WaitGroup
		wg.Go(func() {
			for step := range 20 {
				img.Update(makeTestRGBA(4, 4, byte(10+step)))
			}
		})
		for range 8 {
			wins[0].Frame()
			if errs := wins[0].Errors(); len(errs) != 0 {
				t.Fatalf("concurrent background Update caused Oracle/window errors on wins[0]: %v", errs)
			}
		}
		wg.Wait()

		// Drain and converge all windows -> wins[0] must have 0 errors and pass VerifyIncremental.
		for range 2 {
			for _, hc := range wins {
				hc.Frame()
			}
		}
		if errs := wins[0].Errors(); len(errs) != 0 {
			t.Fatalf("post-drain errors on wins[0]: %v", errs)
		}
		if err := wins[0].VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after concurrent background ImageBuffer.Update failed: %v", err)
		}
		// Direct unit verification of canvasImageEntry.addOrMin inline(4) + extra deduplication and minDrawnVer lowering.
		var entry canvasImageEntry
		for id := NodeID(1); id <= 6; id++ {
			entry.addOrMin(id, 10)
		}
		// Lower minDrawnVer on both inline (id=2) and extra (id=6) entries.
		entry.addOrMin(2, 5)
		entry.addOrMin(6, 4)
		// Higher ver must not overwrite lower minDrawnVer.
		entry.addOrMin(2, 12)
		entry.addOrMin(6, 12)
		if entry.inline[1].minDrawnVer != 5 || entry.extra[1].minDrawnVer != 4 {
			t.Fatalf("addOrMin minDrawnVer mismatch: inline[1]=%d extra[1]=%d, want 5/4", entry.inline[1].minDrawnVer, entry.extra[1].minDrawnVer)
		}

		// Explicit revokeWindowExternalPosts compaction test: enqueue posts for both wins[1] and wins[2],
		// close wins[1] before draining, and verify wins[1]'s entry is revoked while wins[2]'s survives.
		w1Ran := false
		w2Ran := false
		app.postExternalForWindow(wins[1].win, func() { w1Ran = true }, nil)
		app.postExternalForWindow(wins[2].win, func() { w2Ran = true }, nil)
		wins[1].Close()
		wins[2].Frame()
		if w1Ran || !w2Ran {
			t.Fatalf("revokeWindowExternalPosts mismatch: w1Ran=%v w2Ran=%v, want false/true", w1Ran, w2Ran)
		}

		img.Update(makeTestRGBA(4, 4, 99))
		for i, hc := range wins {
			if i != 1 {
				hc.Close()
			}
		}
		if got := img.subCount(); got != 0 {
			t.Fatalf("img.subCount() after closing all windows = %d, want 0", got)
		}
		app.closeApp()
	})

	t.Run("torn_frame_minDrawnVer_empty_to_grown_and_verify_readonly_deferral", func(t *testing.T) {
		// 1. Empty image -> out-of-bounds Source -> Update expands image -> auto repaints.
		img := NewImageBuffer(nil)
		paintCount := 0
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  100,
			Height: 100,
			Root: Canvas(func(p *Painter) {
				paintCount++
				p.DrawImageBuffer(img, Rect{X: 0, Y: 0, Width: 40, Height: 40}, DrawImageOptions{
					Source: Rect{X: 10, Y: 10, Width: 4, Height: 4},
				})
			}).Style(NewStyle().Width(80).Height(80).Build()),
		})
		defer hc.Close()
		if img.subCount() != 1 {
			t.Fatalf("empty image must still subscribe Canvas: subCount=%d", img.subCount())
		}
		// Update with 4x4 (still out-of-bounds for Source(10,10,4,4)), then 16x16.
		img.Update(makeTestRGBA(4, 4, 1))
		hc.Frame()
		if paintCount != 2 {
			t.Fatalf("expected repaint after empty->4x4 update, paintCount=%d", paintCount)
		}
		img.Update(makeTestRGBA(16, 16, 2))
		hc.Frame()
		if paintCount != 3 {
			t.Fatalf("expected repaint after 4x4->16x16 update, paintCount=%d", paintCount)
		}

		// Single-version frame suppresses redundant repaint when notified with an already-drawn version.
		_, _, curVer := img.snapshot()
		paintsBefore := hc.Counters().Paints
		hc.win.markSubscribedCanvasNodesDirty(img, curVer)
		hc.Frame()
		if hc.Counters().Paints != paintsBefore {
			t.Fatalf("already-drawn version should not repaint: %d -> %d", paintsBefore, hc.Counters().Paints)
		}

		// 2. Torn frame across 9 Canvases (> flushStale stackBuf cap 8 -> hits heap fallback slow path):
		// Frame 1: all 9 Canvases draw v1, 9th Canvas triggers Update to v2 and draws v2 -> staleNodes len=9 > 8 -> flushStale heap copy schedules frame 2.
		// Frame 2: hcTorn.win is already subscribed in tornImg.subs, so 9th Canvas calling Update(v3) on the UI thread during phasePaint
		// hits deliverCanvasImageUpdateOnUI postExternalForWindow deferral (L567-L570), converging on Frame 3.
		tornImg := NewImageBuffer(makeTestRGBA(4, 4, 1))
		midUpdateStep := 0
		tornPaints := make([]int, 9)
		tornNodes := make([]Element, 9)
		for i := range 9 {
			idx := i
			tornNodes[i] = Canvas(func(p *Painter) {
				tornPaints[idx]++
				p.DrawImageBuffer(tornImg, Rect{X: 0, Y: 0, Width: 10, Height: 10})
				if idx == 8 && midUpdateStep < 2 {
					midUpdateStep++
					tornImg.Update(makeTestRGBA(4, 4, byte(1+midUpdateStep)))
					p.DrawImageBuffer(tornImg, Rect{X: 12, Y: 0, Width: 10, Height: 10})
				}
			}).Style(NewStyle().Width(24).Height(12).Build())
		}
		hcTorn := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  260,
			Height: 120,
			Root:   Row(tornNodes...),
		})
		defer hcTorn.Close()
		for i, c := range tornPaints {
			if c != 1 {
				t.Fatalf("initial tornPaints[%d] = %d, want 1", i, c)
			}
		}
		// Stale nodes (9 > stackBuf[8]) were marked dirtyPaint after frame 1; Frame 2 triggers in-paint Update(v3) via postExternalForWindow.
		hcTorn.Frame()
		for i, c := range tornPaints {
			if c != 2 {
				t.Fatalf("torn frame minDrawnVer did not schedule follow-up repaint for node %d: tornPaints=%d, want 2", i, c)
			}
		}
		// Frame 3 converges to v3 after deferred extPostQueue delivery and staleNodes flush.
		hcTorn.Frame()
		for i, c := range tornPaints {
			if c != 3 {
				t.Fatalf("deferred in-paint Update did not schedule frame 3 for node %d: tornPaints=%d, want 3", i, c)
			}
		}

		// 3. Nested VerifyReadOnly defers same-UI-thread ImageBuffer.Update into App.pendingImageUpdates,
		// reports isBusyOrPending()==true, and flushes on outermost exit.
		paintsBeforeRO := hc.Counters().Paints
		hc.app.withPhase(phaseVerifyReadOnly, func() {
			hc.app.withVerifyReadOnly(nil, func() {
				img.Update(makeTestRGBA(16, 16, 7))
				if len(hc.app.pendingImageUpdates) != 1 || !hc.app.isBusyOrPending() {
					t.Fatalf("VerifyReadOnly must defer update into pendingImageUpdates: len=%d busy=%v", len(hc.app.pendingImageUpdates), hc.app.isBusyOrPending())
				}
			})
			// Still inside outer withPhase(phaseVerifyReadOnly): must stay deferred.
			if len(hc.app.pendingImageUpdates) != 1 {
				t.Fatalf("nested VerifyReadOnly flushed early: len=%d", len(hc.app.pendingImageUpdates))
			}
		})
		if len(hc.app.pendingImageUpdates) != 0 {
			t.Fatalf("outermost VerifyReadOnly exit did not flush pendingImageUpdates: len=%d", len(hc.app.pendingImageUpdates))
		}
		hc.Frame()
		if hc.Counters().Paints != paintsBeforeRO+1 {
			t.Fatalf("deferred VerifyReadOnly image update was dropped: paints %d -> %d", paintsBeforeRO, hc.Counters().Paints)
		}

		// 3b. P2-1: when App closes while pendingImageUpdates is populated under VerifyReadOnly,
		// exiting VerifyReadOnly must clear and nil pendingImageUpdates without delivering or leaking.
		closedApp := NewApp()
		closedImg := NewImageBuffer(makeTestRGBA(4, 4, 3))
		hcClosed := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    closedApp,
			Width:  80,
			Height: 80,
			Root: Canvas(func(p *Painter) {
				p.DrawImageBuffer(closedImg, Rect{Width: 20, Height: 20})
			}).Style(NewStyle().Width(60).Height(60).Build()),
		})
		defer func() {
			hcClosed.Close()
			closedApp.closeApp()
		}()
		closedApp.withPhase(phaseVerifyReadOnly, func() {
			closedImg.Update(makeTestRGBA(4, 4, 4))
			if len(closedApp.pendingImageUpdates) != 1 {
				t.Fatalf("expected 1 deferred update before close, got %d", len(closedApp.pendingImageUpdates))
			}
			// M1.6a contract: App.closeApp() is forbidden during VerifyReadOnly.
			assertLifecycleOpPhase(t, "App.Close", phaseVerifyReadOnly.String(), func() {
				closedApp.closeApp()
			})
			// White-box simulate closed App before exiting VerifyReadOnly to cover
			// flushPendingImageUpdatesIfWritable's !a.isAlive() cleanup branch.
			closedApp.postMu.Lock()
			closedApp.lifeState = appClosed
			closedApp.postMu.Unlock()
		})
		if closedApp.pendingImageUpdates != nil {
			t.Fatalf("pendingImageUpdates must be cleared and nil after dead-app VerifyReadOnly exit, got len=%d", len(closedApp.pendingImageUpdates))
		}
		closedApp.postMu.Lock()
		closedApp.lifeState = appAlive
		closedApp.postMu.Unlock()

		// 4. Invalid DrawImageBuffer options report ErrInvalidInput both with win != nil and win == nil.
		hcErr := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  100,
			Height: 100,
			Root: Canvas(func(p *Painter) {
				p.DrawImageBuffer(img, Rect{Width: 10, Height: 10}, DrawImageOptions{}, DrawImageOptions{})
				p.DrawImageBuffer(img, Rect{Width: 10, Height: 10}, DrawImageOptions{Filter: ImageFilter(99)})
			}).Style(NewStyle().Width(80).Height(80).Build()),
		})
		defer hcErr.Close()
		if len(hcErr.win.errLedger.entries) != 2 {
			t.Fatalf("expected 2 window ErrInvalidInput entries, got %d", len(hcErr.win.errLedger.entries))
		}
		for _, err := range hcErr.win.errLedger.entries {
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
		}

		// win == nil pipeline safety and App error reporting.
		winlessApp := NewApp()
		winlessTree := newTreeStore(winlessApp)
		winlessPipe := newFramePipeline(winlessTree, nil)
		winlessPipe.runSyncFrame(Canvas(func(p *Painter) {
			p.DrawImageBuffer(img, Rect{Width: 10, Height: 10})
			p.DrawImageBuffer(img, Rect{Width: 10, Height: 10}, DrawImageOptions{Filter: ImageFilter(77)})
		}).Style(NewStyle().Width(40).Height(40).Build()), 100, 100, 1)
		if len(winlessApp.errLedger.entries) != 1 || !errors.Is(winlessApp.errLedger.entries[0], ErrInvalidInput) {
			t.Fatalf("win == nil invalid filter did not record App ErrInvalidInput: %+v", winlessApp.errLedger.entries)
		}

		// 5. finishCloseApp clears and nils App.pendingImageUpdates (including backing pointer slots).
		closeQueueApp := NewApp()
		closeQueueBuf := NewImageBuffer(makeTestRGBA(4, 4, 9))
		hcCloseQueue := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    closeQueueApp,
			Width:  60,
			Height: 60,
			Root: Canvas(func(p *Painter) {
				p.DrawImageBuffer(closeQueueBuf, Rect{Width: 20, Height: 20})
			}).Style(NewStyle().Width(40).Height(40).Build()),
		})
		backing := []pendingImageUpdate{{win: hcCloseQueue.win, buf: closeQueueBuf, ver: 42}}
		closeQueueApp.pendingImageUpdates = backing
		closeQueueApp.closeApp()
		if closeQueueApp.pendingImageUpdates != nil {
			t.Fatalf("finishCloseApp must nil pendingImageUpdates, got len=%d", len(closeQueueApp.pendingImageUpdates))
		}
		if backing[0].win != nil || backing[0].buf != nil || backing[0].ver != 0 {
			t.Fatalf("finishCloseApp must clear pendingImageUpdates backing slot, got %+v", backing[0])
		}
	})
}

func TestActiveUIAppsCrossGIDOverflowAndNestedBatch(t *testing.T) {
	t.Run("overflow_17_concurrent_goroutines_race", func(t *testing.T) {
		const workers = 20
		ready := make(chan struct{})
		release := make(chan struct{})
		var readyWG, doneWG sync.WaitGroup
		readyWG.Add(workers)
		doneWG.Add(workers)

		for i := range workers {
			gid := uint64(900000 + i)
			appA := &App{}
			appB := &App{}
			go func() {
				defer doneWG.Done()
				t1 := pushActiveUIAppForGID(gid, appA)
				t2 := pushActiveUIAppForGID(gid, appA) // same-app depth++
				t3 := pushActiveUIAppForGID(gid, appB) // cross-app override
				if act, ok := currentActiveUIApp(gid); !ok || act != appB {
					t.Errorf("gid %d active = (%p,%v), want (%p,true)", gid, act, ok, appB)
				}
				readyWG.Done()
				<-release
				popActiveUIApp(t3)
				if act, ok := currentActiveUIApp(gid); !ok || act != appA {
					t.Errorf("gid %d after pop cross-app = (%p,%v), want (%p,true)", gid, act, ok, appA)
				}
				popActiveUIApp(t2)
				popActiveUIApp(t1)
				if act, ok := currentActiveUIApp(gid); ok || act != nil {
					t.Errorf("gid %d leaked active app (%p,%v)", gid, act, ok)
				}
			}()
		}
		readyWG.Wait()
		activeUIApps.mu.Lock()
		overflowLen := len(activeUIApps.overflow)
		activeUIApps.mu.Unlock()
		if overflowLen == 0 {
			close(release)
			doneWG.Wait()
			t.Fatal("20 concurrent goroutines must spill into activeUIApps.overflow")
		}
		close(ready)
		close(release)
		doneWG.Wait()
	})

	t.Run("cross_app_same_goroutine_callbacks_route_via_extPostQueue", func(t *testing.T) {
		// App A owns a Canvas subscribed to imgB. App B runs user callbacks on the same
		// goroutine and calls imgB.Update(...); every entry point must route App A's
		// notification through extPostQueue rather than mutating App A's tree inline.
		img := NewImageBuffer(makeTestRGBA(4, 4, 1))
		appA := NewApp()
		hcA := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appA,
			Width:  100,
			Height: 100,
			Root: Canvas(func(p *Painter) {
				p.DrawImageBuffer(img, Rect{Width: 40, Height: 40})
			}).Style(NewStyle().Width(80).Height(80).Build()),
		})
		defer hcA.Close()

		appB := NewApp()
		triggerExtQueued := func(label string, step byte) {
			appA.postMu.Lock()
			before := len(appA.extPosts.queue)
			appA.postMu.Unlock()
			img.Update(makeTestRGBA(4, 4, step))
			appA.postMu.Lock()
			after := len(appA.extPosts.queue)
			appA.postMu.Unlock()
			if after <= before {
				t.Errorf("%s: same-goroutine cross-App Update was not routed to App A extPosts.queue (%d -> %d)", label, before, after)
			}
			hcA.Frame()
		}

		// 1. OnClick (pushEventCx / popEventCx, including >8 nested depth check).
		var clickRan bool
		appAction := NewAction("test.appAction", Interact)
		appB.On(appAction.Handle(func(*Cx) error {
			triggerExtQueued("dispatchAppActionHandler", 11)
			return nil
		}))
		hcB := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appB,
			Width:  100,
			Height: 100,
			Root: Div().Style(NewStyle().Width(80).Height(80).Build()).OnClick(func(*Cx) {
				clickRan = true
				triggerExtQueued("OnClick", 10)
			}),
		})
		defer hcB.Close()

		hcB.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: 20, Y: 20}})
		hcB.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		if !clickRan {
			t.Fatal("OnClick did not fire")
		}

		// Verify popEventCx clears eventActiveAppStack and eventActiveAppExtra beyond cap 8.
		r := &hcB.win.input
		rootB := hcB.win.pipeline.tree.rootNode()
		depths := make([]int, 10)
		for i := range depths {
			_, depths[i] = r.pushEventCx(hcB.win.pipeline.tree, rootB, hcB.win.currentNow())
		}
		for _, d := range slices.Backward(depths) {
			r.popEventCx(d)
		}
		for i := range r.eventActiveAppStack {
			if r.eventActiveAppStack[i].pushed || r.eventActiveAppStack[i].prevApp != nil {
				t.Fatalf("eventActiveAppStack[%d] not cleared after popEventCx", i)
			}
		}
		if len(r.eventActiveAppExtra) != 0 {
			t.Fatalf("eventActiveAppExtra len = %d, want 0", len(r.eventActiveAppExtra))
		}

		// 2. dispatchAppActionHandler.
		if err := hcB.win.dispatchDirect(rootB.id, appAction); err != nil {
			t.Fatalf("dispatchAppActionHandler err = %v", err)
		}

		// 3. OnError (flushPendingOnErrors).
		onErrRan := false
		appB.OnError(func(error) {
			onErrRan = true
			triggerExtQueued("OnError", 12)
		})
		appB.recordAppError(errors.New("synthetic-err"))
		if !onErrRan {
			t.Fatal("OnError did not fire")
		}

		// 4. RunSync same-goroutine branch.
		if err := corebridge.AppBridge(appB).RunSync(context.Background(), func() {
			triggerExtQueued("RunSync", 13)
		}); err != nil {
			t.Fatalf("RunSync err = %v", err)
		}

		// 5. State.Update, CustomState.Set/Update, Computed.Peek/eval, ReadTracker.Track/Replace.
		stB := NewState(1)
		cstB := NewCustomState(1, func(a, b int) bool {
			triggerExtQueued("CustomState.equal", 14)
			return a == b
		})
		compB := NewComputed(func(rc ReadContext) int {
			v := stB.Get(rc)
			triggerExtQueued("Computed.eval", 15)
			return v * 2
		})
		trackerB := NewReadTracker()
		// Bind states/computed/tracker to appB inside a quick headless Run.
		hcB.Run(func(any) {
			stB.src.depBind(appB, "bind")
			cstB.src.depBind(appB, "bind")
			compB.core.depBind(appB, "bind")
			trackerB.depBind(appB, "bind")
		})
		stB.Update(func(v int) int {
			triggerExtQueued("State.Update", 16)
			return v + 1
		})
		cstB.Set(2)
		cstB.Update(func(v int) int {
			triggerExtQueued("CustomState.Update", 17)
			return v + 1
		})
		_ = compB.Peek()
		trackerB.Track(nil, func(rc ReadContext) {
			_ = stB.Get(rc)
			triggerExtQueued("ReadTracker.Track", 18)
		})
		trackerB.Replace(nil, func(rc ReadContext) {
			_ = stB.Get(rc)
			triggerExtQueued("ReadTracker.Replace", 19)
		})

		// 5b. P1-1: unbound Computed / ReadTracker lazily capturing appB mid-callback must push activeUIApps
		// via computedContext.attachGuard so cross-App imgA.Update routes to appA.extPostQueue and never marks appA dirty directly.
		assertNotDirectlyDirty := func(label string, step byte) {
			t.Helper()
			rootA := hcA.win.pipeline.tree.rootNode()
			if rootA.dirty&(dirtyPaint|subDirtyPaint) != 0 {
				t.Fatalf("%s: appA root unexpectedly dirty before update", label)
			}
			appA.postMu.Lock()
			before := len(appA.extPosts.queue)
			appA.postMu.Unlock()
			img.Update(makeTestRGBA(4, 4, step))
			appA.postMu.Lock()
			after := len(appA.extPosts.queue)
			appA.postMu.Unlock()
			if after <= before {
				t.Errorf("%s: unbound captureApp cross-App Update was not routed to appA.extPosts.queue (%d -> %d)", label, before, after)
			}
			if rootA.dirty&(dirtyPaint|subDirtyPaint) != 0 {
				t.Errorf("%s: cross-App Update directly marked appA dirty (0x%x) instead of queueing", label, rootA.dirty)
			}
		}

		unboundComp := NewComputed(func(rc ReadContext) int {
			v := stB.Get(rc) // lazily calls captureApp(appB) -> attachGuard(appB)
			assertNotDirectlyDirty("unbound Computed.Peek", 30)
			return v + 10
		})
		_ = unboundComp.Peek()
		hcA.Frame()

		unboundTrack := NewReadTracker()
		unboundTrack.Track(nil, func(rc ReadContext) {
			_ = stB.Get(rc) // lazily calls captureApp(appB)
			assertNotDirectlyDirty("unbound ReadTracker.Track", 31)
		})
		hcA.Frame()

		unboundReplace := NewReadTracker()
		unboundReplace.Replace(nil, func(rc ReadContext) {
			_ = stB.Get(rc) // lazily calls captureApp(appB)
			assertNotDirectlyDirty("unbound ReadTracker.Replace", 32)
		})
		hcA.Frame()

		// 5c. P2-2: peekVersionRO must push activeUIApps around CustomComputed.equal under VerifyReadOnly.
		roEqRan := false
		roCompB := NewCustomComputed(func(a, b int) bool {
			roEqRan = true
			assertNotDirectlyDirty("peekVersionRO CustomComputed.equal", 33)
			return a == b
		}, func(rc ReadContext) int {
			return stB.Get(rc)
		})
		_ = roCompB.Peek()
		vrcB := &verifyReadContext{app: appB}
		appB.withVerifyReadOnly(vrcB, func() {
			_ = roCompB.core.depPeekVersionReadOnly(vrcB)
		})
		if !roEqRan {
			t.Fatal("peekVersionRO did not invoke CustomComputed.equal")
		}
		hcA.Frame()

		// 5d. TextFieldState.Edit bound to appB must push activeUIApps so cross-App imgA.Update routes to appA.extPostQueue.
		tfB := NewTextFieldState("hello")
		hcB.Run(func(any) {
			tfB.bindApp(appB, "bind")
		})
		tfEditRan := false
		tfB.Edit(func(b *TextEditBuffer) {
			tfEditRan = true
			b.Replace(TextRange{Start: 5, End: 5}, "!")
			assertNotDirectlyDirty("TextFieldState.Edit", 34)
		})
		if !tfEditRan || tfB.PeekText() != "hello!" {
			t.Fatalf("TextFieldState.Edit did not commit: ran=%v text=%q", tfEditRan, tfB.PeekText())
		}
		hcA.Frame()

		// 5e. M1.6a cross-line synergy: Window.Run, Window.Post (via drainExternalPosts),
		// and Resource (source, MutateInPlace, WithDispose) on appB must all push activeUIApps
		// so cross-App imgA.Update routes to appA.extPosts.queue without mutating appA inline.
		if !hcB.win.Run(func(*Cx) {
			assertNotDirectlyDirty("Window.Run", 35)
		}) {
			t.Fatal("hcB.win.Run returned false")
		}
		hcA.Frame()

		postRan := false
		if !hcB.win.Post(func(*Cx) {
			postRan = true
			assertNotDirectlyDirty("Window.Post/drainExternalPosts", 36)
		}) {
			t.Fatal("hcB.win.Post returned false")
		}
		appB.drainExternalPosts()
		if !postRan {
			t.Fatal("hcB.win.Post callback did not execute")
		}
		hcA.Frame()

		resKeyB := NewState(1)
		var resSourceRan, resMutateRan, resDisposeRan bool
		elResB, resBPtr := mountResHost[int, int](
			func(ic *InitContext) *Resource[int] {
				return NewResource(
					ic,
					func(rc ReadContext) (int, bool) {
						k := resKeyB.Get(rc)
						if k > 1 {
							resSourceRan = true
							assertNotDirectlyDirty("Resource.source", 37)
						}
						return k, false
					},
					func(ResourceContext, int) (int, error) { return 1, nil },
					WithDispose(func(int) {
						resDisposeRan = true
						assertNotDirectlyDirty("Resource.WithDispose", 39)
					}),
				)
			},
			nil, nil, nil, false,
		)
		hcResB := newTestHeadless(t, corebridge.HeadlessConfig{App: appB, Width: 80, Height: 80, Root: elResB})
		resB := *resBPtr
		resKeyB.Set(2)
		appB.drainPost()
		hcA.Frame()
		resB.Mutate(10)
		resB.MutateInPlace(func(v *int) {
			resMutateRan = true
			*v = 20
			assertNotDirectlyDirty("Resource.MutateInPlace", 38)
		})
		hcA.Frame()
		resB.Mutate(30) // triggers WithDispose(20)
		hcA.Frame()
		hcResB.Close()
		if !resSourceRan || !resMutateRan || !resDisposeRan {
			t.Fatalf("M1.6a Resource activeUIApps callbacks missed: source=%v mutateInPlace=%v dispose=%v", resSourceRan, resMutateRan, resDisposeRan)
		}

		gidCheck := currentGoroutineID()
		if act, found := currentActiveUIApp(gidCheck); found || act != nil {
			t.Fatalf("activeUIApps leaked after unbound/peekVersionRO tests: (%p, %v)", act, found)
		}

		// 6. Cross-nested appA.Batch -> hcB.Run -> appA.Batch (§0.0 #6).
		gid := currentGoroutineID()
		var seen [5]*App
		appA.Batch(func() {
			seen[0], _ = currentActiveUIApp(gid)
			hcB.Run(func(any) {
				seen[1], _ = currentActiveUIApp(gid)
				appA.Batch(func() {
					seen[2], _ = currentActiveUIApp(gid)
				})
				seen[3], _ = currentActiveUIApp(gid)
			})
			seen[4], _ = currentActiveUIApp(gid)
		})
		if seen[0] != appA || seen[1] != appB || seen[2] != appA || seen[3] != appB || seen[4] != appA {
			t.Fatalf("nested Batch/Run active app sequence mismatch: got %v, want [A B A B A]", seen)
		}
		if act, found := currentActiveUIApp(gid); found || act != nil {
			t.Fatalf("activeUIApps leaked after nested Batch/Run: (%p, %v)", act, found)
		}

		// 6b. P1-1: Closing hcB inside appA.Batch and inside 3-level appC -> appA -> hcB.Close()
		// MUST keep activeUIApps LIFO balanced across closeInternal's endCloseBatch and finalizeClose
		// (never clobbering appA or erasing outer appC).
		appC := NewApp()
		defer appC.closeApp()
		var hookSeenApp2, hookSeenApp3 *App
		hcBClose2 := newTestHeadless(t, corebridge.HeadlessConfig{App: appB, Width: 60, Height: 60, Root: Div()})
		hcBClose3 := newTestHeadless(t, corebridge.HeadlessConfig{App: appB, Width: 60, Height: 60, Root: Div()})
		detachCloseHook, err := appB.newBridgeHandle().AttachAgentHook(&asyncTestAgentHook{
			onRemoved: func(w any) {
				act, _ := currentActiveUIApp(gid)
				switch w {
				case hcBClose2.win.agentWindow():
					hookSeenApp2 = act
					assertNotDirectlyDirty("OnWindowRemoved(2-level close)", 40)
				case hcBClose3.win.agentWindow():
					hookSeenApp3 = act
					assertNotDirectlyDirty("OnWindowRemoved(3-level close)", 41)
				}
			},
		})
		if err != nil {
			t.Fatalf("AttachAgentHook failed: %v", err)
		}
		defer detachCloseHook()

		var afterCloseInA *App
		appA.Batch(func() {
			hcBClose2.Close()
			afterCloseInA, _ = currentActiveUIApp(gid)
		})
		if hookSeenApp2 != appB || afterCloseInA != appA {
			t.Fatalf("2-level appA.Batch->hcB.Close activeUIApp mismatch: hook=%p(want %p) after=%p(want %p)",
				hookSeenApp2, appB, afterCloseInA, appA)
		}
		if act, found := currentActiveUIApp(gid); found || act != nil {
			t.Fatalf("activeUIApps leaked after 2-level close: (%p, %v)", act, found)
		}
		hcA.Frame()

		var afterClose3InA, afterAInC *App
		appC.Batch(func() {
			appA.Batch(func() {
				hcBClose3.Close()
				afterClose3InA, _ = currentActiveUIApp(gid)
			})
			afterAInC, _ = currentActiveUIApp(gid)
		})
		if hookSeenApp3 != appB || afterClose3InA != appA || afterAInC != appC {
			t.Fatalf("3-level appC->appA->hcB.Close activeUIApp mismatch: hook=%p(want %p) inA=%p(want %p) inC=%p(want %p)",
				hookSeenApp3, appB, afterClose3InA, appA, afterAInC, appC)
		}
		if act, found := currentActiveUIApp(gid); found || act != nil {
			t.Fatalf("activeUIApps leaked after 3-level close: (%p, %v)", act, found)
		}
		hcA.Frame()

		// 7. Synthetic foreign App.uiGID forces extPosts.queue routing.
		origGID := appA.uiGID.Swap(gid + 777777)
		appA.postMu.Lock()
		qBefore := len(appA.extPosts.queue)
		appA.postMu.Unlock()
		img.Update(makeTestRGBA(4, 4, 25))
		appA.postMu.Lock()
		qAfter := len(appA.extPosts.queue)
		appA.postMu.Unlock()
		appA.uiGID.Store(origGID)
		if qAfter <= qBefore {
			t.Fatalf("foreign App.uiGID did not route via extPosts.queue: %d -> %d", qBefore, qAfter)
		}
		hcA.Frame()
	})
}

func TestImageUpdateConcurrentWindowClose(t *testing.T) {
	// P2-5: barrier-synchronized concurrent ImageBuffer.Update and hc.Close() overlap under -race.
	for iter := range 16 {
		app := NewApp()
		img := NewImageBuffer(makeTestRGBA(4, 4, byte(iter+1)))
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  100,
			Height: 100,
			Root: Canvas(func(p *Painter) {
				p.DrawImageBuffer(img, Rect{X: 0, Y: 0, Width: 20, Height: 20})
			}).Style(NewStyle().Width(80).Height(80).Build()),
		})
		if got := img.subCount(); got != 1 {
			t.Fatalf("iter %d: initial subCount = %d, want 1", iter, got)
		}

		ready := make(chan struct{})
		goRun := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			close(ready)
			<-goRun
			for step := range 32 {
				img.Update(makeTestRGBA(4, 4, byte(iter+step+2)))
			}
		})
		<-ready
		close(goRun)
		hc.Close()
		wg.Wait()

		if got := img.subCount(); got != 0 {
			t.Fatalf("iter %d: subCount after Close = %d, want 0", iter, got)
		}
		app.drainExternalPosts()
		app.postMu.Lock()
		rem := len(app.extPosts.queue)
		app.postMu.Unlock()
		if rem != 0 {
			t.Fatalf("iter %d: extPosts.queue not empty after drain: len=%d", iter, rem)
		}
		app.closeApp()
	}
}

type imgDataToctouBoundsImage struct {
	calls int
	img   *image.RGBA
}

func (t *imgDataToctouBoundsImage) ColorModel() color.Model { return color.RGBAModel }
func (t *imgDataToctouBoundsImage) Bounds() image.Rectangle {
	t.calls++
	if t.calls == 1 {
		return image.Rect(0, 0, 4, 4)
	}
	return image.Rect(0, 0, 8, 8)
}
func (t *imgDataToctouBoundsImage) At(x, y int) color.Color { return t.img.At(x, y) }

type imgDataPanicBoundsImage struct{}

func (imgDataPanicBoundsImage) ColorModel() color.Model { return color.RGBAModel }
func (imgDataPanicBoundsImage) Bounds() image.Rectangle { panic("boom-bounds") }
func (imgDataPanicBoundsImage) At(int, int) color.Color { return color.Transparent }

type imgDataPanicAtImage struct{}

func (imgDataPanicAtImage) ColorModel() color.Model { return color.RGBAModel }
func (imgDataPanicAtImage) Bounds() image.Rectangle { return image.Rect(0, 0, 2, 2) }
func (imgDataPanicAtImage) At(int, int) color.Color { panic("boom-at") }

func TestImageDataImmutableFromRGBAAndOOMGuards(t *testing.T) {
	t.Parallel()

	t.Run("nil_empty_and_private_copy", func(t *testing.T) {
		t.Parallel()
		var nilImg *ImageData
		if w, h := nilImg.Size(); w != 0 || h != 0 {
			t.Fatalf("nil ImageData.Size() = (%d,%d), want (0,0)", w, h)
		}
		if w, h := NewImage(nil).Size(); w != 0 || h != 0 {
			t.Fatalf("NewImage(nil).Size() = (%d,%d), want (0,0)", w, h)
		}
		if w, h := NewImage(image.NewRGBA(image.Rect(3, 3, 3, 3))).Size(); w != 0 || h != 0 {
			t.Fatalf("NewImage(empty).Size() = (%d,%d), want (0,0)", w, h)
		}
		src := makeTestRGBA(4, 3, 17)
		d := NewImage(src)
		if w, h := d.Size(); w != 4 || h != 3 {
			t.Fatalf("NewImage Size() = (%d,%d), want (4,3)", w, h)
		}
		orig := d.rgba.Pix[0]
		src.Pix[0] ^= 0xff
		if d.rgba.Pix[0] != orig {
			t.Fatal("NewImage must deep-copy caller *image.RGBA")
		}
	})

	t.Run("NewImageFromRGBA_zero_copy_and_fallbacks", func(t *testing.T) {
		t.Parallel()
		// 1. Canonical exact-length RGBA adopts backing slice without copy.
		srcExact := makeTestRGBA(4, 3, 21)
		need := 4 * 3 * 4
		dExact := NewImageFromRGBA(srcExact)
		if dExact.rgba == nil || &dExact.rgba.Pix[0] != &srcExact.Pix[0] || len(dExact.rgba.Pix) != need || cap(dExact.rgba.Pix) != need {
			t.Fatalf("exact RGBA not zero-copy adopted: len=%d cap=%d samePtr=%v", len(dExact.rgba.Pix), cap(dExact.rgba.Pix), &dExact.rgba.Pix[0] == &srcExact.Pix[0])
		}

		// 2. Extra-capacity slice adopts Pix[:need:need] with cap clamped to need.
		pixExtraCap := make([]byte, need, need+16)
		pixExtraCap[0] = 0x5a
		srcExtraCap := &image.RGBA{Pix: pixExtraCap, Stride: 4 * 4, Rect: image.Rect(0, 0, 4, 3)}
		dExtraCap := NewImageFromRGBA(srcExtraCap)
		if dExtraCap.rgba == nil || &dExtraCap.rgba.Pix[0] != &srcExtraCap.Pix[0] || len(dExtraCap.rgba.Pix) != need || cap(dExtraCap.rgba.Pix) != need {
			t.Fatalf("extra-cap RGBA not zero-copy adopted with cap clamp: len=%d cap=%d", len(dExtraCap.rgba.Pix), cap(dExtraCap.rgba.Pix))
		}

		// 3. Extra-length slice adopts Pix[:need:need] with len and cap clamped to need.
		pixExtraLen := make([]byte, need+12)
		pixExtraLen[0] = 0xa5
		srcExtraLen := &image.RGBA{Pix: pixExtraLen, Stride: 4 * 4, Rect: image.Rect(0, 0, 4, 3)}
		dExtraLen := NewImageFromRGBA(srcExtraLen)
		if dExtraLen.rgba == nil || &dExtraLen.rgba.Pix[0] != &srcExtraLen.Pix[0] || len(dExtraLen.rgba.Pix) != need || cap(dExtraLen.rgba.Pix) != need {
			t.Fatalf("extra-len RGBA not zero-copy adopted with clamp: len=%d cap=%d", len(dExtraLen.rgba.Pix), cap(dExtraLen.rgba.Pix))
		}

		// 4. Five non-canonical fallbacks: nil, non-zero origin, padded stride, short pix, oversized.
		if w, h := NewImageFromRGBA(nil).Size(); w != 0 || h != 0 {
			t.Fatalf("NewImageFromRGBA(nil) size = (%d,%d), want (0,0)", w, h)
		}
		nonZero := image.NewRGBA(image.Rect(2, 3, 6, 6))
		nonZero.SetRGBA(2, 3, color.RGBA{R: 99, G: 88, B: 77, A: 255})
		dNonZero := NewImageFromRGBA(nonZero)
		if w, h := dNonZero.Size(); w != 4 || h != 3 {
			t.Fatalf("non-zero origin fallback size = (%d,%d), want (4,3)", w, h)
		}
		if &dNonZero.rgba.Pix[0] == &nonZero.Pix[0] || dNonZero.rgba.RGBAAt(0, 0) != (color.RGBA{R: 99, G: 88, B: 77, A: 255}) {
			t.Fatal("non-zero origin must fall back to normalized private copy")
		}

		padded := &image.RGBA{Pix: make([]byte, 3*20), Stride: 20, Rect: image.Rect(0, 0, 4, 3)}
		padded.SetRGBA(1, 2, color.RGBA{R: 11, G: 22, B: 33, A: 255})
		dPadded := NewImageFromRGBA(padded)
		if w, h := dPadded.Size(); w != 4 || h != 3 || &dPadded.rgba.Pix[0] == &padded.Pix[0] {
			t.Fatal("padded stride must fall back to tight private copy")
		}
		if dPadded.rgba.RGBAAt(1, 2) != (color.RGBA{R: 11, G: 22, B: 33, A: 255}) {
			t.Fatal("padded stride fallback lost pixel value")
		}

		shortPix := &image.RGBA{Pix: make([]byte, need-1), Stride: 4 * 4, Rect: image.Rect(0, 0, 4, 3)}
		if w, h := NewImageFromRGBA(shortPix).Size(); w != 0 || h != 0 {
			t.Fatalf("short pix RGBA must produce empty ImageData, got (%d,%d)", w, h)
		}

		oversized := &image.RGBA{Pix: make([]byte, 8193*4), Stride: 8193 * 4, Rect: image.Rect(0, 0, 8193, 1)}
		if w, h := NewImageFromRGBA(oversized).Size(); w != 0 || h != 0 {
			t.Fatalf("oversized RGBA must produce empty ImageData, got (%d,%d)", w, h)
		}
	})

	t.Run("layer1_bounds_tight_ceiling_and_uniform", func(t *testing.T) {
		t.Parallel()
		// ADR-045:183 / D4472 / D4473 GPU pixel primitive ceiling: 8192 px per side and 256 MiB
		// total RGBA bytes (independent of the 32 MP clipboard/drag-drop codec limit in core/data_package.go:38-39).
		if w, h, ok := validImageBounds(image.Rect(0, 0, 8192, 8192)); !ok || w != 8192 || h != 8192 {
			t.Fatalf("validImageBounds(8192x8192) = (%d,%d,%v), want (8192,8192,true)", w, h, ok)
		}
		if _, _, ok := validImageBounds(image.Rect(0, 0, 8193, 1)); ok {
			t.Fatal("validImageBounds(8193x1) must fail")
		}
		if _, _, ok := validImageBounds(image.Rect(0, 0, 1, 8193)); ok {
			t.Fatal("validImageBounds(1x8193) must fail")
		}
		if _, _, ok := validImageBounds(image.Rectangle{Min: image.Pt(5, 5), Max: image.Pt(1, 1)}); ok {
			t.Fatal("inverted empty bounds must fail")
		}
		if _, _, ok := validImageBounds(image.Rectangle{Min: image.Pt(math.MinInt, 0), Max: image.Pt(math.MaxInt, 1)}); ok {
			t.Fatal("extreme signed-overflow bounds must fail")
		}
		if w, h := NewImage(image.NewUniform(color.White)).Size(); w != 0 || h != 0 {
			t.Fatalf("image.Uniform must be rejected by bounds ceiling, got (%d,%d)", w, h)
		}
	})

	t.Run("layer2_all_12_stdlib_types_and_malformed_backing", func(t *testing.T) {
		t.Parallel()
		pal := color.Palette{color.RGBA{R: 10, G: 20, B: 30, A: 255}, color.RGBA{R: 40, G: 50, B: 60, A: 255}}
		validCases := []struct {
			name string
			img  image.Image
		}{
			{"RGBA", image.NewRGBA(image.Rect(0, 0, 4, 3))},
			{"NRGBA", image.NewNRGBA(image.Rect(1, 1, 5, 4))},
			{"CMYK", image.NewCMYK(image.Rect(0, 0, 4, 3))},
			{"RGBA64", image.NewRGBA64(image.Rect(0, 0, 4, 3))},
			{"NRGBA64", image.NewNRGBA64(image.Rect(0, 0, 4, 3))},
			{"Gray16", image.NewGray16(image.Rect(0, 0, 4, 3))},
			{"Alpha16", image.NewAlpha16(image.Rect(0, 0, 4, 3))},
			{"Gray", image.NewGray(image.Rect(0, 0, 4, 3))},
			{"Alpha", image.NewAlpha(image.Rect(0, 0, 4, 3))},
			{"Paletted", image.NewPaletted(image.Rect(0, 0, 4, 3), pal)},
			{"YCbCr444", image.NewYCbCr(image.Rect(0, 0, 4, 4), image.YCbCrSubsampleRatio444)},
			{"YCbCr422", image.NewYCbCr(image.Rect(0, 0, 4, 4), image.YCbCrSubsampleRatio422)},
			{"YCbCr420", image.NewYCbCr(image.Rect(-1, -1, 3, 3), image.YCbCrSubsampleRatio420)},
			{"YCbCr440", image.NewYCbCr(image.Rect(0, 0, 4, 4), image.YCbCrSubsampleRatio440)},
			{"YCbCr410", image.NewYCbCr(image.Rect(0, 0, 4, 4), image.YCbCrSubsampleRatio410)},
			{"YCbCr411", image.NewYCbCr(image.Rect(0, 0, 4, 4), image.YCbCrSubsampleRatio411)},
			{"YCbCrDefault", &image.YCbCr{
				Y:              make([]byte, 16),
				Cb:             make([]byte, 16),
				Cr:             make([]byte, 16),
				YStride:        4,
				CStride:        4,
				SubsampleRatio: image.YCbCrSubsampleRatio(99),
				Rect:           image.Rect(0, 0, 4, 4),
			}},
			{"NYCbCrA", image.NewNYCbCrA(image.Rect(0, 0, 4, 4), image.YCbCrSubsampleRatio420)},
		}
		for _, tc := range validCases {
			got := NewImage(tc.img)
			wantB := tc.img.Bounds()
			if w, h := got.Size(); w != wantB.Dx() || h != wantB.Dy() {
				t.Fatalf("%s: Size() = (%d,%d), want (%d,%d)", tc.name, w, h, wantB.Dx(), wantB.Dy())
			}
		}

		// Malformed backing stores (short slices, huge overflow stride, empty palette, short chroma/alpha).
		badCases := []struct {
			name string
			img  image.Image
		}{
			{"RGBA_short", &image.RGBA{Pix: make([]byte, 8), Stride: 16, Rect: image.Rect(0, 0, 4, 4)}},
			{"RGBA_huge_stride", &image.RGBA{Pix: make([]byte, 64), Stride: math.MaxInt / 2, Rect: image.Rect(0, 0, 4, 4)}},
			{"NRGBA_bad_stride", &image.NRGBA{Pix: make([]byte, 64), Stride: 4, Rect: image.Rect(0, 0, 4, 4)}},
			{"CMYK_short", &image.CMYK{Pix: make([]byte, 16), Stride: 16, Rect: image.Rect(0, 0, 4, 2)}},
			{"RGBA64_short", &image.RGBA64{Pix: make([]byte, 16), Stride: 32, Rect: image.Rect(0, 0, 4, 2)}},
			{"NRGBA64_short", &image.NRGBA64{Pix: make([]byte, 16), Stride: 32, Rect: image.Rect(0, 0, 4, 2)}},
			{"Gray16_short", &image.Gray16{Pix: make([]byte, 4), Stride: 8, Rect: image.Rect(0, 0, 4, 2)}},
			{"Alpha16_short", &image.Alpha16{Pix: make([]byte, 4), Stride: 8, Rect: image.Rect(0, 0, 4, 2)}},
			{"Gray_short", &image.Gray{Pix: make([]byte, 2), Stride: 4, Rect: image.Rect(0, 0, 4, 2)}},
			{"Alpha_short", &image.Alpha{Pix: make([]byte, 2), Stride: 4, Rect: image.Rect(0, 0, 4, 2)}},
			{"Paletted_empty_palette", &image.Paletted{Pix: make([]byte, 16), Stride: 4, Rect: image.Rect(0, 0, 4, 4)}},
			{"YCbCr_short_Y", &image.YCbCr{Y: make([]byte, 2), Cb: make([]byte, 16), Cr: make([]byte, 16), YStride: 4, CStride: 4, Rect: image.Rect(0, 0, 4, 4)}},
			{"YCbCr_short_Cb", &image.YCbCr{Y: make([]byte, 16), Cb: make([]byte, 1), Cr: make([]byte, 16), YStride: 4, CStride: 4, Rect: image.Rect(0, 0, 4, 4)}},
			{"NYCbCrA_short_A", &image.NYCbCrA{
				YCbCr:   *image.NewYCbCr(image.Rect(0, 0, 4, 4), image.YCbCrSubsampleRatio420),
				A:       make([]byte, 2),
				AStride: 4,
			}},
		}
		for _, tc := range badCases {
			if w, h := NewImage(tc.img).Size(); w != 0 || h != 0 {
				t.Fatalf("%s: malformed backing should yield empty ImageData, got (%d,%d)", tc.name, w, h)
			}
		}
		if validStridedPix(10, 4, 0, 2, 4) {
			t.Fatal("validStridedPix with w=0 must fail")
		}
	})

	t.Run("layer3_typed_nil_toctou_and_recover", func(t *testing.T) {
		t.Parallel()
		var typedNilRGBA *image.RGBA
		var typedNilNRGBA *image.NRGBA
		if w, h := NewImage(typedNilRGBA).Size(); w != 0 || h != 0 {
			t.Fatalf("typed-nil *image.RGBA size = (%d,%d), want (0,0)", w, h)
		}
		if w, h := NewImage(typedNilNRGBA).Size(); w != 0 || h != 0 {
			t.Fatalf("typed-nil *image.NRGBA size = (%d,%d), want (0,0)", w, h)
		}

		// Custom image whose Bounds() grows on subsequent calls is frozen to first Bounds().
		toctou := &imgDataToctouBoundsImage{img: makeTestRGBA(4, 4, 55)}
		dToctou := NewImage(toctou)
		if w, h := dToctou.Size(); w != 4 || h != 4 {
			t.Fatalf("TOCTOU custom image size = (%d,%d), want (4,4)", w, h)
		}
		if dToctou.rgba.RGBAAt(0, 0) != toctou.img.RGBAAt(0, 0) {
			t.Fatal("TOCTOU custom image lost pixel content")
		}

		// Panicking Bounds() and At() recover safely into empty ImageData.
		if w, h := NewImage(imgDataPanicBoundsImage{}).Size(); w != 0 || h != 0 {
			t.Fatalf("imgDataPanicBoundsImage size = (%d,%d), want (0,0)", w, h)
		}
		if w, h := NewImage(imgDataPanicAtImage{}).Size(); w != 0 || h != 0 {
			t.Fatalf("imgDataPanicAtImage size = (%d,%d), want (0,0)", w, h)
		}
		// Paletted with out-of-range palette index also recovers safely.
		badPal := &image.Paletted{
			Pix:     []byte{5, 0, 0, 0},
			Stride:  2,
			Rect:    image.Rect(0, 0, 2, 2),
			Palette: color.Palette{color.Black},
		}
		if w, h := NewImage(badPal).Size(); w != 0 || h != 0 {
			t.Fatalf("out-of-range paletted index size = (%d,%d), want (0,0)", w, h)
		}
	})
}

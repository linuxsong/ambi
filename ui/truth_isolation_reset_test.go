package ui

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"
)

func truthFindNode(h *Headless, shortID string) *node {
	var found *node
	h.do(func() {
		if h.w.presented == nil || h.w.presented.root == nil {
			return
		}
		var walk func(*node)
		walk = func(n *node) {
			if n == nil || found != nil {
				return
			}
			if n.id == shortID || strings.HasSuffix(n.id, "/"+shortID) {
				found = n
				return
			}
			for _, c := range n.children {
				walk(c)
			}
		}
		walk(h.w.presented.root)
	})
	return found
}

type truthTrackedComp struct {
	ComponentBase
	val    *Value[int]
	builds *int
}

func (c *truthTrackedComp) Build(cx *Cx) Element {
	*c.builds++
	v := c.val.Get(cx)
	return Text(fmt.Sprintf("comp:%d", v)).ID("tracked-comp-text")
}

type truthPlainDynComp struct {
	ComponentBase
	id     string
	builds *int
}

func (c *truthPlainDynComp) Build(*Cx) Element {
	*c.builds++
	return Text("dyn:" + c.id).ID("plain-dyn-" + c.id)
}

type truthSkipToggleComp struct {
	ComponentBase
	read   *bool
	val    *Value[int]
	builds *int
}

func (c *truthSkipToggleComp) Build(cx *Cx) Element {
	*c.builds++
	if *c.read {
		return Text(fmt.Sprintf("read:%d", c.val.Get(cx))).ID("skip-toggle-txt")
	}
	return Text("unread").ID("skip-toggle-txt")
}

func TestSkipRollbackUndoesRetiredChildrenAndProtectsPromotion(t *testing.T) {
	t.Run("SkipKeyChangeFailureRestoresOwnershipAndValueSub", func(t *testing.T) {
		var val Value[int]
		var showComp Value[bool]
		var failVal Value[bool]
		val.Set(1)
		showComp.Set(true)
		failVal.Set(false)
		childBuilds := 0
		rootRenders := 0
		comp := &truthTrackedComp{val: &val, builds: &childBuilds}
		faultView := newView(func(cx *Cx) Element {
			if failVal.Get(cx) {
				return Canvas(func(*Painter) { panic("fail after skip replace") }).Size(10)
			}
			return Div().ID("fault-ok").Size(10)
		})

		root := newView(func(cx *Cx) Element {
			rootRenders++
			branch := Memo("branch-a", func(cx *Cx) Element {
				if showComp.Get(cx) {
					return comp
				}
				return Div().ID("branch-b")
			})
			return Div().ID("root").Column().Child(branch, Embed(faultView))
		})

		h := headless(t, root)
		noErrors(t, h)
		if (!h.w.verifyNotify && childBuilds != 1) || valueSubscriberCount(&val.source) != 1 {
			t.Fatalf("initial builds=%d subs=%d, want 1/1", childBuilds, valueSubscriberCount(&val.source))
		}
		renders0 := rootRenders

		// Candidate updates Memo via showComp without re-rendering root, retiring comp from the committed slot, and fails in faultView.
		h.do(func() {
			showComp.Set(false)
			failVal.Set(true)
		})
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatal("expected failed frame error")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()

		if !h.w.verifyNotify && rootRenders != renders0 {
			t.Fatalf("root View unexpectedly re-rendered (%d -> %d)", renders0, rootRenders)
		}
		var undoErr string
		h.do(func() {
			e := h.w.views[root]
			if len(h.w.retiredChildren) != 0 {
				undoErr = fmt.Sprintf("retiredChildren not undone on rollback: %+v", h.w.retiredChildren)
				return
			}
			var slotOut uint64
			for _, slot := range h.w.skipSlots {
				slotOut = slot.committedComp.output
			}
			if _, ok := h.w.componentChildren[e][slotOut][comp]; !ok {
				undoErr = fmt.Sprintf("comp not restored into componentChildren[root][%d]: %+v", slotOut, h.w.componentChildren[e])
				return
			}
			if valueSubscriberCount(&val.source) != 1 || !h.w.componentReadsValue(root, comp) {
				undoErr = fmt.Sprintf("lost committed child Value subscription: subs=%d reads=%v",
					valueSubscriberCount(&val.source), h.w.componentReadsValue(root, comp))
				return
			}
		})
		if undoErr != "" {
			t.Fatal(undoErr)
		}

		// Commit a clean frame keeping branch-a; verify later Value writes still reach comp.
		h.do(func() {
			showComp.Set(true)
			failVal.Set(false)
		})
		h.Settle()
		noErrors(t, h)

		h.do(func() { val.Set(2) })
		h.Settle()
		noErrors(t, h)
		if childBuilds < 2 {
			t.Fatalf("expected Value write to re-build restored Skip child, builds=%d", childBuilds)
		}
		if got := truthFindNode(h, "tracked-comp-text").text; got != "comp:2" {
			t.Fatalf("restored child text = %q, want %q", got, "comp:2")
		}
	})

	t.Run("FirstValueReadRollbackDoesNotUnmanageSkipSlot", func(t *testing.T) {
		var val Value[int]
		val.Set(10)
		memoKey := "unread"
		fail := false
		memoBuilds := 0

		root := newView(func(cx *Cx) Element {
			m := Memo(memoKey, func(cx *Cx) Element {
				memoBuilds++
				if memoKey == "read" {
					return Text(fmt.Sprintf("memo:%d", val.Get(cx))).ID("memo-txt")
				}
				return Text("memo:static").ID("memo-txt")
			})
			col := Div().ID("root").Column().Child(m)
			if fail {
				col.Child(Canvas(func(*Painter) { panic("fail after first read in memo") }).Size(10))
			}
			return col
		})

		h := headless(t, root)
		noErrors(t, h)
		var slotCount int
		h.do(func() { slotCount = len(h.w.skipSlots) })
		if slotCount != 1 {
			t.Fatalf("initial skipSlots = %d, want 1", slotCount)
		}

		update(h, root, func() {
			memoKey = "read"
			fail = true
		})
		if len(h.Errors()) == 0 {
			t.Fatal("expected failure after first Memo Value read")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()

		var badComp string
		h.do(func() {
			e := h.w.views[root]
			slotCount = len(h.w.skipSlots)
			for _, slot := range h.w.skipSlots {
				if !h.w.managedComponents[e][slot] {
					badComp = "skipSlot missing from w.managedComponents after rollback"
					return
				}
				if slot.committedComp.output == 0 || slot.committedComp.build != nil {
					badComp = fmt.Sprintf("%+v", slot.committedComp)
				}
			}
		})
		if slotCount != 1 {
			t.Fatalf("abandonComponentPromotion removed skipSlot: %d", slotCount)
		}
		if badComp != "" {
			t.Fatalf("unexpected committed skipSlot state after rollback: %s", badComp)
		}

		update(h, root, func() {
			memoKey = "read"
			fail = false
		})
		noErrors(t, h)
		if got := truthFindNode(h, "memo-txt").text; got != "memo:10" {
			t.Fatalf("recovered memo text = %q, want %q", got, "memo:10")
		}
		h.do(func() { val.Set(20) })
		h.Settle()
		noErrors(t, h)
		if got := truthFindNode(h, "memo-txt").text; got != "memo:20" {
			t.Fatalf("post-recovery memo Value update = %q, want %q", got, "memo:20")
		}
	})

	t.Run("ChildComponentFirstReadRollbackDoesNotRetireParentSkip", func(t *testing.T) {
		var val Value[int]
		val.Set(5)
		readChild := false
		fail := false
		builds := 0
		comp := &truthSkipToggleComp{read: &readChild, val: &val, builds: &builds}

		root := newView(func(cx *Cx) Element {
			col := Div().ID("root").Column().Child(comp)
			if fail {
				col.Child(Canvas(func(*Painter) { panic("fail after child first read") }).Size(10))
			}
			return col
		})
		h := headless(t, root)
		noErrors(t, h)

		update(h, root, func() {
			readChild = true
			fail = true
		})
		if len(h.Errors()) == 0 {
			t.Fatal("expected failure")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()

		update(h, root, func() { fail = false })
		noErrors(t, h)
		h.do(func() { val.Set(6) })
		h.Settle()
		noErrors(t, h)
		if got := truthFindNode(h, "skip-toggle-txt").text; got != "read:6" {
			t.Fatalf("text after Value write = %q, want %q", got, "read:6")
		}
	})
}

func TestResetBuildCachesClearsAllRegenerableCachesPreservesTruthAndSubscriptions(t *testing.T) {
	var sibVal Value[int]
	sibVal.Set(1)
	var rowsVal Value[[]string]
	rowsVal.Set([]string{"a", "b", "c"})

	img := NewImage(drawImageTestRGBA(4, 4, color.RGBA{R: 200, A: 255}))
	includeDyn := true
	includeTempFresh := false
	fail := false
	dynBuilds := 0
	sibRenders := 0
	var hdl *Handle

	sibling := newView(func(cx *Cx) Element {
		sibRenders++
		return Div().ID("sib-txt").Width(80).Height(24).
			HoverStyle(func(s *Style) { s.Background(RGB(0xeeeeee)) }).
			Child(Text(fmt.Sprintf("sib:%d", sibVal.Get(cx))).ID("sib-label"))
	})

	listItems := make([]int, 20)
	for i := range listItems {
		listItems[i] = i
	}

	var root *viewFunc
	root = newView(func(cx *Cx) Element {
		hdl = cx.Handle()
		_ = cx.Theme()
		children := []Element{
			Embed(sibling),
			Memo("m", func(cx *Cx) Element {
				return Text("memo-body").ID("memo-body")
			}),
			ForEach(Slice(rowsVal.Get(cx), func(s string) string { return s }), func(cx *Cx, s string) Element {
				return WithTheme(DarkTheme(), func(*Cx) Element {
					return Text(s).ID("fe-" + s)
				})
			}),
			List("scroll-list", Slice(listItems, func(i int) string { return fmt.Sprintf("%d", i) }), func(_ *Cx, i int, _ int) Element {
				return Div().Height(24).Child(Text(fmt.Sprintf("li-%d", i)).ID(fmt.Sprintf("li-%d", i)))
			}).Height(60).EstimatedRowHeight(24),
			Canvas(func(p *Painter) {
				p.DrawImage(img, Rect{0, 0, 8, 8})
			}).Size(8),
		}
		if includeDyn {
			children = append(children, &truthPlainDynComp{id: "d1", builds: &dynBuilds})
		}
		if includeTempFresh {
			children = append(children, Div().ID("fresh-without-cur"))
		}
		if fail {
			children = append(children, Canvas(func(*Painter) { panic("boom reset caches") }).Size(10))
		}
		return Div().ID("root").Column().Child(children...)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	onNextFrameTicks := 0
	cancelNextFrame := hdl.OnNextFrame(func(time.Time) {
		onNextFrameTicks++
	})
	defer cancelNextFrame()

	if err := h.Hover("root/sib-txt"); err != nil {
		t.Fatal(err)
	}
	var sibVerBefore uint64
	var imgSubsBefore int
	var memoNodeBefore *node
	var dynCountBefore int
	var foundSibState bool
	h.do(func() {
		stSib := h.w.states["root/sib-txt"]
		if stSib == nil {
			for k, v := range h.w.states {
				if strings.HasSuffix(k, "sib-txt") {
					stSib = v
					break
				}
			}
		}
		if stSib != nil {
			foundSibState = true
			sibVerBefore = stSib.ver
		}
		imgSubsBefore = img.subCount()
		dynCountBefore = len(h.w.dynamicComponents)
	})
	memoNodeBefore = truthFindNode(h, "memo-body")
	if !foundSibState || sibVerBefore == 0 {
		t.Fatalf("missing sibling elemState or ver: found=%v ver=%d", foundSibState, sibVerBefore)
	}
	if dynCountBefore == 0 {
		t.Fatal("expected dynamicComponents entry for plain pointer component")
	}
	if imgSubsBefore == 0 {
		t.Fatal("expected active ImageData subscription")
	}

	// Fail twice with candidate introducing fresh slot without cur while preserving committed state.
	for range 2 {
		update(h, root, func() {
			includeTempFresh = true
			fail = true
		})
		if len(h.Errors()) == 0 {
			t.Fatal("expected build failure")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()
	}

	var checkErr string
	h.do(func() {
		if len(h.w.dynamicComponents) != 0 || len(h.w.newComponents) == 0 {
			checkErr = fmt.Sprintf("expected dynamicComponents migrated to newComponents: dyn=%d new=%d",
				len(h.w.dynamicComponents), len(h.w.newComponents))
			return
		}
		if !h.w.live.overflow {
			checkErr = "expected w.live.overflow == true after resetBuildCaches"
			return
		}
		for _, e := range h.w.views {
			if e.build != nil {
				checkErr = fmt.Sprintf("viewEntry.build not cleared: %p", e)
				return
			}
			for _, r := range e.comps {
				if r.build != nil {
					checkErr = fmt.Sprintf("component built cache not cleared: %+v", r)
					return
				}
			}
		}
		for _, s := range h.w.forEaches {
			if s.committedBuilt.build != nil {
				checkErr = fmt.Sprintf("forEachSlot.committedBuilt.build not cleared: %+v", s.committedBuilt)
				return
			}
			for _, row := range s.committedRows {
				if row.committedCache != nil || row.committedBuilt.build != nil || row.committedNode != nil {
					checkErr = fmt.Sprintf("forEach row cache not cleared: %+v", row)
					return
				}
			}
		}
		for _, s := range h.w.skipSlots {
			if s.committedComp.build != nil {
				checkErr = fmt.Sprintf("skipSlot.committedComp.build not cleared: %+v", s.committedComp)
				return
			}
		}
		var stSib *elemState
		for id, st := range h.w.states {
			if strings.HasSuffix(id, "sib-txt") {
				stSib = st
			}
			if st.scroller != nil {
				checkErr = fmt.Sprintf("st.scroller not cleared on %s", id)
				return
			}
			if st.reader != nil || st.readFields != 0 {
				checkErr = fmt.Sprintf("st.reader not cleared on %s", id)
				return
			}
			if st.readers != nil && len(st.readers.views) != 0 {
				checkErr = fmt.Sprintf("st.readers.views not cleared on %s: %d", id, len(st.readers.views))
				return
			}
		}
		if stSib == nil || stSib.ver != sibVerBefore {
			checkErr = fmt.Sprintf("lost st.ver across resetBuildCaches: %+v (want %d)", stSib, sibVerBefore)
			return
		}
		if h.w.slots[layoutKey{id: "root/sib-txt"}] == nil {
			checkErr = "expected scoped slot root/sib-txt to exist (layoutKey prefix mismatch?)"
			return
		}
		if sl := h.w.slots[layoutKey{id: "root/fresh-without-cur"}]; sl != nil {
			checkErr = fmt.Sprintf("cur-less fresh slot survived resetBuildCaches: %+v", sl)
			return
		}
		if len(h.w.fresh) != 0 {
			checkErr = fmt.Sprintf("w.fresh not cleared: len=%d", len(h.w.fresh))
			return
		}
		for i, c := range h.w.dropBuf[:cap(h.w.dropBuf)] {
			if c != nil {
				checkErr = fmt.Sprintf("w.dropBuf backing[%d] not zeroed", i)
				return
			}
		}
		for i, e := range h.w.memoDeps[:cap(h.w.memoDeps)] {
			if e != (stateRead{}) {
				checkErr = fmt.Sprintf("w.memoDeps backing[%d] not zeroed", i)
				return
			}
		}
		for i, c := range h.w.memoInner[:cap(h.w.memoInner)] {
			if c != nil {
				checkErr = fmt.Sprintf("w.memoInner backing[%d] not zeroed", i)
				return
			}
		}
		if img.subCount() != imgSubsBefore {
			checkErr = fmt.Sprintf("ImageData subscription count altered on failure: %d -> %d", imgSubsBefore, img.subCount())
			return
		}
		if valueSubscriberCount(&sibVal.source) != 1 {
			checkErr = fmt.Sprintf("sibling Value subscription lost: subs=%d", valueSubscriberCount(&sibVal.source))
			return
		}
		if !h.w.frameCallbacks.hasAny() {
			checkErr = "OnNextFrame registration cleared by failed frame"
			return
		}
	})
	if checkErr != "" {
		t.Fatal(checkErr)
	}
	if truthFindNode(h, "memo-body") != memoNodeBefore {
		t.Fatal("presented nodeSlot.cur was altered on failure")
	}

	rendersBeforeDynDrop := sibRenders
	update(h, root, func() {
		includeDyn = false
		includeTempFresh = false
		fail = false
	})
	noErrors(t, h)
	if !h.w.verifyNotify && sibRenders != rendersBeforeDynDrop {
		t.Fatalf("clean sibling view re-rendered unexpectedly across failure recovery: %d -> %d", rendersBeforeDynDrop, sibRenders)
	}
	var leakDyn, leakNew int
	h.do(func() {
		leakDyn, leakNew = len(h.w.dynamicComponents), len(h.w.newComponents)
	})
	if leakDyn != 0 || leakNew != 0 {
		t.Fatalf("dynamic component leaked after recovery drop: dyn=%d new=%d", leakDyn, leakNew)
	}

	// Next Advance must run the preserved OnNextFrame callback and Value write must wake sibling.
	h.Advance(16 * time.Millisecond)
	h.do(func() {
		sibVal.Set(42)
	})
	h.Settle()
	noErrors(t, h)
	if onNextFrameTicks == 0 {
		t.Fatal("preserved OnNextFrame callback did not execute after recovery")
	}
	if got := truthFindNode(h, "sib-label").text; got != "sib:42" {
		t.Fatalf("sibling Value update after recovery = %q, want %q", got, "sib:42")
	}
}

type truthInterPassPaintProbe struct {
	ComponentBase
	val  *Value[int]
	seen *int
}

func (p *truthInterPassPaintProbe) Build(cx *Cx) Element {
	*p.seen = p.val.Get(cx)
	return Text(fmt.Sprintf("comp:%d", *p.seen)).ID("ip-comp-txt")
}

type truthInterPassRowsComp struct {
	ComponentBase
	hostVal *Value[int]
	val     *Value[int]
	builds  *int
}

func (c *truthInterPassRowsComp) Build(cx *Cx) Element {
	if c.hostVal != nil {
		_ = c.hostVal.Get(cx)
	}
	if !cx.w.verifying() && !cx.w.rechecking {
		*c.builds++
	}
	return Div().ID("ip-comp-rows").Child(
		List("ip-crows", Slice([]string{"crow0"}, func(s string) string { return s }), func(rcx *Cx, s string, _ int) Element {
			return Text(fmt.Sprintf("%s:%d", s, c.val.Get(rcx))).ID("ip-crow0")
		}).RowHeight(20).Height(20),
	)
}

func TestInterPassReportSizesSevenMutationsWaiterCloseAndRecover(t *testing.T) {
	t.Run("SevenInterPassMutationsSurvivePassFailureAndAutoSchedule", func(t *testing.T) {
		var viewVal, compVal, hostRowVal, rowVal, compRowVal, derivedSrc, paintDirty Value[int]
		var paintColor Value[Color]
		viewVal.Set(1)
		compVal.Set(1)
		hostRowVal.Set(1)
		rowVal.Set(1)
		compRowVal.Set(1)
		derivedSrc.Set(1)
		paintColor.Set(RGB(0x112233))
		paintDirty.Set(1)
		drv := Derive(func(at ReadContext) int { return derivedSrc.Get(at) * 10 })

		side := float32(10)
		triggerInterPass := false
		failPass1 := false
		cleanRenders := 0
		rootRenders := 0
		rowsRenders := 0
		rowsCompViewRenders := 0
		rowsCompBuilds := 0
		watchRenders := 0
		compValSeen := 0
		ipNeedsFrameHook := false

		cleanSib := newView(func(cx *Cx) Element {
			cleanRenders++
			return Text("clean").ID("ip-clean")
		})
		obsDerivedView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Text(fmt.Sprintf("drv:%d", drv.Get(cx))).ID("ip-drv-txt")
		})}
		notifyState := "pre-notify"
		notifyView := newView(func(cx *Cx) Element {
			return Text(notifyState).ID("ip-notify-txt")
		})
		valView := newView(func(cx *Cx) Element {
			return Text(fmt.Sprintf("vv:%d", viewVal.Get(cx))).ID("ip-vv-txt")
		})
		compProbe := &truthInterPassPaintProbe{val: &compVal, seen: &compValSeen}
		compHostView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("ip-comp-host").Child(compProbe)
		})}
		rowsView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			if !cx.w.verifying() && !cx.w.rechecking {
				rowsRenders++
			}
			return Div().ID("ip-rows-host").Child(
				List("ip-rows", Slice([]string{"row0"}, func(s string) string { return s }), func(cx *Cx, s string, _ int) Element {
					return Text(fmt.Sprintf("%s:%d", s, rowVal.Get(cx))).ID("ip-row0")
				}).RowHeight(20).Height(20),
			)
		})}
		rowsComp := &truthInterPassRowsComp{hostVal: &hostRowVal, val: &compRowVal, builds: &rowsCompBuilds}
		rowsCompView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			if !cx.w.verifying() && !cx.w.rechecking {
				rowsCompViewRenders++
			}
			return Div().ID("ip-crows-host").Child(rowsComp)
		})}
		paintView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("ip-paint-box").Size(20).Background(RGB(0x112233)).PaintStyle(func(at FrameClock, s *Style) {
				s.Background(paintColor.Get(at))
				_ = paintDirty.Get(at)
			})
		})}
		watchNotifyLabel := "watch-init"
		var watchView *observedTestView
		watchView = &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			watchRenders++
			return Div().ID("ip-watch").Size(side).Child(Text(watchNotifyLabel).ID("ip-watch-txt")).
				OnSizeChange(func(cx *Cx, _ Size) {
					if triggerInterPass {
						triggerInterPass = false
						// 1) Notify / dirtyView on notifyView
						notifyState = "post-notify"
						cx.w.invalidate(notifyView)
						// 2) Value.Set read by View
						viewVal.Set(2)
						// 3) Value.Set read by Component (inside Observed host)
						compVal.Set(2)
						// 4) Value.Set read by ForEach/List valueRows (inside Observed host view and component)
						rowVal.Set(2)
						compRowVal.Set(2)
						// 5) Derived upstream read by Observed view
						derivedSrc.Set(2)
						// 6) valuePaint fast-path update (verified in scene.Quads)
						paintColor.Set(RGB(0xabcdef))
						paintDirty.Set(2)
						// 7) explicit Notify on watchView itself without touching root
						ipNeedsFrameHook = true
						watchNotifyLabel = "watch-notified"
						cx.Notify()
					}
				})
		})}
		faultView := newView(func(cx *Cx) Element {
			return Canvas(func(*Painter) {
				if failPass1 {
					failPass1 = false // auto-scheduled retry succeeds cleanly
					panic("reject pass 1 after reportSizes")
				}
			}).Size(10)
		})

		root := newView(func(cx *Cx) Element {
			rootRenders++
			_ = cx.Theme()
			return Div().ID("root").Column().Child(
				Embed(cleanSib),
				Embed(notifyView),
				Embed(valView),
				Embed(compHostView),
				Embed(rowsView),
				Embed(rowsCompView),
				Embed(obsDerivedView),
				Embed(paintView),
				Embed(watchView),
				Embed(faultView),
			)
		})

		h := headless(t, root)
		noErrors(t, h)
		var missingValueRows bool
		h.do(func() {
			missingValueRows = h.w.values.rows[valueReaderKey{view: rowsView, phase: valueRows}] == nil ||
				h.w.values.rows[valueReaderKey{view: rowsCompView, target: rowsComp, phase: valueRows}] == nil
		})
		if missingValueRows {
			t.Fatal("expected rowsView and rowsComp List rows to register valueRows subscriptions")
		}
		cleanBefore := cleanRenders
		rootBefore := rootRenders
		rowsBefore := rowsRenders
		rowsCompViewBefore := rowsCompViewRenders
		rowsCompBefore := rowsCompBuilds
		watchBefore := watchRenders

		// Change watch size while failPass1 is armed (invalidating only watchView, not root):
		// Pass 0 -> reportSizes fires 7 isolated mutations -> Pass 1 fails -> replayInterPass schedules Frame 2 -> succeeds.
		h.do(func() {
			side = 25
			triggerInterPass = true
			failPass1 = true
			h.w.invalidate(watchView)
		})
		h.Settle()

		if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "reject pass 1") {
			t.Fatalf("expected single Pass 1 panic error before clean auto-retry, got %v", errs)
		}
		if !ipNeedsFrameHook {
			t.Fatal("OnSizeChange inter-pass hook did not fire")
		}
		if !h.w.verifyNotify && cleanRenders != cleanBefore {
			t.Fatalf("un-dirtied sibling view re-rendered across failure + retry: %d -> %d", cleanBefore, cleanRenders)
		}
		if !h.w.verifyNotify && rootRenders != rootBefore {
			t.Fatalf("root View re-rendered unexpectedly across isolated inter-pass recovery: %d -> %d", rootBefore, rootRenders)
		}
		if watchRenders <= watchBefore {
			t.Fatalf("watchView Notify did not replay render after failure: %d -> %d", watchBefore, watchRenders)
		}
		if got := truthFindNode(h, "ip-watch-txt").text; got != "watch-notified" {
			t.Fatalf("inter-pass watchView cx.Notify lost: got %q", got)
		}
		if got := truthFindNode(h, "ip-notify-txt").text; got != "post-notify" {
			t.Fatalf("inter-pass Notify lost: got %q", got)
		}
		if got := truthFindNode(h, "ip-vv-txt").text; got != "vv:2" {
			t.Fatalf("inter-pass View Value.Set lost: got %q", got)
		}
		if compValSeen != 2 || truthFindNode(h, "ip-comp-txt").text != "comp:2" {
			t.Fatalf("inter-pass Component Value.Set lost: compValSeen=%d text=%q", compValSeen, truthFindNode(h, "ip-comp-txt").text)
		}
		if got := truthFindNode(h, "ip-row0").text; got != "row0:2" {
			t.Fatalf("inter-pass ForEach valueRows lost: got %q", got)
		}
		if got := truthFindNode(h, "ip-crow0").text; got != "crow0:2" {
			t.Fatalf("inter-pass component valueRows lost: got %q", got)
		}
		if !h.w.verifyNotify && rowsRenders != rowsBefore {
			t.Fatalf("rowsView re-rendered unexpectedly across valueRows recovery: %d -> %d", rowsBefore, rowsRenders)
		}
		if !h.w.verifyNotify && (rowsCompViewRenders != rowsCompViewBefore || rowsCompBuilds != rowsCompBefore) {
			t.Fatalf("component host re-rendered/rebuilt unexpectedly across valueRows recovery: view %d->%d comp %d->%d",
				rowsCompViewBefore, rowsCompViewRenders, rowsCompBefore, rowsCompBuilds)
		}
		var dirtyHostErr string
		h.do(func() {
			if re := h.w.views[rowsView]; re == nil || re.dirty {
				dirtyHostErr = "expected rowsView e.dirty=false after valueRows recovery"
				return
			}
			if ce := h.w.views[rowsCompView]; ce == nil || ce.dirty || ce.comps[rowsComp].dirty {
				dirtyHostErr = "expected rowsCompView/rowsComp dirty=false after valueRows recovery"
			}
		})
		if dirtyHostErr != "" {
			t.Fatal(dirtyHostErr)
		}
		if got := truthFindNode(h, "ip-drv-txt").text; got != "drv:20" {
			t.Fatalf("inter-pass Derived Observed update lost: got %q", got)
		}
		var hasPaintColor bool
		h.do(func() {
			wantPaint := toSceneColor(RGB(0xabcdef), 1)
			for _, q := range h.w.presented.scene.Quads {
				if q.Fill == wantPaint {
					hasPaintColor = true
					break
				}
			}
		})
		if !hasPaintColor {
			t.Fatal("inter-pass valuePaint RGB(0xabcdef) fill missing in presented scene.Quads")
		}
	})

	t.Run("InterPassTouchedNewStatePreservedAndUnifiedRecoverAndWaiter", func(t *testing.T) {
		showWatcher := false
		failNext := false
		panicInReport := false
		var waiterDoneInReport bool
		var waiterDoneAfter bool

		root := newView(func(cx *Cx) Element {
			col := Div().ID("root").Column().Child(Div().ID("base").Size(10))
			if showWatcher {
				col.Child(Div().ID("inter-st").Size(15).OnSizeChange(func(cx *Cx, _ Size) {
					cx.w.addWaiter(&waiter{
						afterRev: cx.w.semRev,
						idle:     true,
						done:     func(uint64, bool) { waiterDoneAfter = true },
					}, 0)
					if cx.w.stable() {
						t.Error("window reported stable while w.interPass != nil")
					}
					cx.w.resolveWaiters()
					waiterDoneInReport = waiterDoneAfter
					if panicInReport {
						panicInReport = false
						panic("panic inside reportSizes")
					}
				}))
			}
			if failNext {
				col.Child(Canvas(func(*Painter) {
					failNext = false
					panic("fail after inter-st reportSizes")
				}).Size(10))
			}
			return col
		})

		h := headless(t, root)
		noErrors(t, h)

		// 1) Pass 0 creates "inter-st" state, reportSizes touches st.size, Pass 1 fails.
		update(h, root, func() {
			showWatcher = true
			failNext = true
		})
		if len(h.Errors()) == 0 {
			t.Fatal("expected Pass 1 panic")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()
		if waiterDoneInReport {
			t.Fatal("waiter resolved prematurely while w.interPass != nil")
		}
		if !waiterDoneAfter {
			t.Fatal("waiter should resolve after candidate exited")
		}
		var preservedSizeSeen bool
		var leakedInterPass bool
		h.do(func() {
			if st := h.w.states["root/inter-st"]; st != nil {
				preservedSizeSeen = st.sizeSeen
			}
			leakedInterPass = h.w.interPass != nil
		})
		if !preservedSizeSeen {
			t.Fatal("interPassStates did not preserve touched Pass 0 state root/inter-st")
		}
		if leakedInterPass {
			t.Fatal("w.interPass leaked after failure")
		}

		// 2) Panic directly inside reportSizes is caught by unified outer recover cleanly.
		waiterDoneAfter = false
		h.do(func() {
			if st := h.w.states["root/inter-st"]; st != nil {
				st.sizeSeen = false
			}
			showWatcher = true
			panicInReport = true
			h.w.invalidate(root)
		})
		h.Settle()
		if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "panic inside reportSizes") {
			t.Fatalf("unified recover did not catch reportSizes panic: %v", errs)
		}
		h.do(func() { leakedInterPass = h.w.interPass != nil })
		if leakedInterPass {
			t.Fatal("w.interPass still non-nil after reportSizes panic")
		}
	})

	t.Run("ThreeCloseExitsAbortWithoutRevivingSnapshots", func(t *testing.T) {
		t.Run("closeInFirstObserver", func(t *testing.T) {
			var obsVal Value[int]
			obsVal.Set(0)
			armed := false
			var events []string
			var interPassDuringClose bool
			var h *Headless
			obsChild := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				_ = obsVal.Get(cx)
				return Div().ID("obs1").Size(20).OnSizeChange(func(cx *Cx, _ Size) {
					events = append(events, "obs1")
					interPassDuringClose = h.w.interPass != nil
					obsVal.Set(1)
					h.Window().Close()
				})
			})}
			root := newView(func(cx *Cx) Element {
				col := Div().ID("root").Column()
				if armed {
					col.Child(
						Embed(obsChild),
						Div().ID("obs2").Size(25).OnSizeChange(func(cx *Cx, _ Size) {
							events = append(events, "obs2")
						}),
					)
				}
				return col
			})
			h = headless(t, root)
			noErrors(t, h)
			var presBefore *frame
			var closed, childDirty, needsFrame bool
			var readerCount int
			var pres *frame
			var ip *interPassRecord
			h.do(func() {
				presBefore = h.w.presented
				armed = true
				h.w.invalidate(root)
				h.w.produceFrame(true)
				closed = h.w.closed
				needsFrame = h.w.needsFrame
				readerCount = len(h.w.values.readers)
				pres = h.w.presented
				ip = h.w.interPass
				if e := h.w.views[obsChild]; e != nil {
					childDirty = e.dirty
				}
			})
			if !slices.Equal(events, []string{"obs1"}) || !interPassDuringClose {
				t.Fatalf("unexpected closeInFirstObserver trace: events=%v interPass=%v", events, interPassDuringClose)
			}
			if len(h.Errors()) != 0 {
				t.Fatalf("unexpected error when closing in first observer: %v", h.Errors())
			}
			if !closed || childDirty || needsFrame || readerCount != 0 || pres != presBefore || ip != nil {
				t.Fatalf("closed window revived state/snapshots: closed=%v childDirty=%v needsFrame=%v readers=%d presSame=%v ip=%v",
					closed, childDirty, needsFrame, readerCount, pres == presBefore, ip)
			}
		})

		t.Run("closeDuringReport", func(t *testing.T) {
			var obsVal Value[int]
			obsVal.Set(0)
			armed := false
			var events []string
			var interPassDuringClose bool
			var h *Headless
			obsChild := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				_ = obsVal.Get(cx)
				return Div().ID("obs1").Size(20).OnSizeChange(func(cx *Cx, _ Size) {
					events = append(events, "obs1")
					obsVal.Set(1)
				})
			})}
			root := newView(func(cx *Cx) Element {
				col := Div().ID("root").Column()
				if armed {
					obs2 := Div().ID("obs2").Size(25)
					obs2.setSizeObserver(&sizeObserver{
						differs: func(sz Size) bool { return sz.Width == 25 },
						report: func(cx *Cx, _ Size) {
							events = append(events, "obs2-differs")
							interPassDuringClose = h.w.interPass != nil
							h.Window().Close()
						},
					})
					col.Child(
						Embed(obsChild),
						obs2,
						Div().ID("obs3").Size(30).OnSizeChange(func(cx *Cx, _ Size) {
							events = append(events, "obs3")
						}),
					)
				}
				return col
			})
			h = headless(t, root)
			noErrors(t, h)
			var presBefore *frame
			var closed, childDirty, needsFrame bool
			var readerCount int
			var pres *frame
			var ip *interPassRecord
			h.do(func() {
				presBefore = h.w.presented
				armed = true
				h.w.invalidate(root)
				h.w.produceFrame(true)
				closed = h.w.closed
				needsFrame = h.w.needsFrame
				readerCount = len(h.w.values.readers)
				pres = h.w.presented
				ip = h.w.interPass
				if e := h.w.views[obsChild]; e != nil {
					childDirty = e.dirty
				}
			})
			if !slices.Equal(events, []string{"obs1", "obs2-differs"}) || !interPassDuringClose {
				t.Fatalf("unexpected closeDuringReport trace: events=%v interPass=%v", events, interPassDuringClose)
			}
			if len(h.Errors()) != 0 {
				t.Fatalf("unexpected error when closing inside differs observer: %v", h.Errors())
			}
			if !closed || childDirty || needsFrame || readerCount != 0 || pres != presBefore || ip != nil {
				t.Fatalf("closed window revived state/snapshots: closed=%v childDirty=%v needsFrame=%v readers=%d presSame=%v ip=%v",
					closed, childDirty, needsFrame, readerCount, pres == presBefore, ip)
			}
		})

		t.Run("closeDuringPassFitResize", func(t *testing.T) {
			p := &fakeTrayPanelPlatform{}
			app := newApp(p, nil)
			var panelErrors []error
			app.OnError(func(err error) { panelErrors = append(panelErrors, err) })
			tr, err := app.NewTray(TrayOptions{
				Icon: trayIcon(),
				Panel: &TrayPanelOptions{
					Width:      300,
					FitContent: true,
					Root: newView(func(*Cx) Element {
						return Div().ID("box").Height(260)
					}),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !tr.panel.ensureRuntime() {
				t.Fatal("ensureRuntime failed")
			}
			rt := tr.panel.rt
			var events []string
			var interPassDuringClose bool
			p.panels[0].onResize = func(float32, float32) {
				events = append(events, "fitResize")
				interPassDuringClose = rt.interPass != nil
				rt.closeRuntime()
			}
			tr.OpenPanel()
			if !slices.Equal(events, []string{"fitResize"}) || !interPassDuringClose {
				t.Fatalf("unexpected closeDuringPassFitResize trace: events=%v interPass=%v", events, interPassDuringClose)
			}
			if len(panelErrors) != 0 {
				t.Fatalf("unexpected errors when closing panel inside passFitResize: %v", panelErrors)
			}
			if !rt.closed || rt.presented != nil || rt.needsFrame || len(rt.values.readers) != 0 || rt.interPass != nil {
				t.Fatalf("closed fit-resize runtime revived state: closed=%v pres=%v needsFrame=%v readers=%d interPass=%v",
					rt.closed, rt.presented, rt.needsFrame, len(rt.values.readers), rt.interPass)
			}
			tr.Close()
		})
	})
}

func TestDeferredCandidateErrorsAndEditorCrossPassDecoVerify(t *testing.T) {
	t.Run("EditorDecoErrorDeferredAllowsValueSetInOnError", func(t *testing.T) {
		var afterErr Value[int]
		afterErr.Set(0)
		badDeco := false

		root := newView(func(cx *Cx) Element {
			ed := Editor("ed", "abc").Rows(1).MaxRows(3).Width(180).Decorations(func(s string) []Decoration {
				if badDeco {
					return []Decoration{Decorate(0, 999).Bold()}
				}
				return nil
			})
			return Div().ID("root").Column().Child(
				ed,
				Text(fmt.Sprintf("after:%d", afterErr.Get(cx))).ID("after-err"),
			)
		})
		h := headless(t, root)
		noErrors(t, h)

		var reported []error
		h.Run(func(a *App) {
			a.OnError(func(err error) {
				reported = append(reported, err)
				badDeco = false
				afterErr.Set(77) // must not trigger valueAppFrame reentrancy panic
			})
		})

		update(h, root, func() { badDeco = true })
		var gotAfter int
		h.do(func() { gotAfter = afterErr.value })
		if len(reported) != 1 || !strings.Contains(reported[0].Error(), "out of range") || gotAfter != 77 {
			t.Fatalf("OnError reported=%v afterErr=%d, want 1 out-of-range error and 77", reported, gotAfter)
		}
		if got := truthFindNode(h, "after-err").text; got != "after:77" {
			t.Fatalf("post-OnError recovery text = %q, want %q", got, "after:77")
		}
	})

	t.Run("FitContentOscillationDeferredAllowsValueSetInOnError", func(t *testing.T) {
		var afterErr Value[int]
		afterErr.Set(0)

		v := newView(func(cx *Cx) Element {
			sz := cx.WindowSize()
			return Div().ID("growing").Height(sz.Height + 30)
		})
		h := headless(t, emptyView())
		var reported []error
		updateVal := 0
		h.Run(func(a *App) {
			a.OnError(func(err error) {
				reported = append(reported, err)
				afterErr.Set(88)
				updateVal = afterErr.value
			})
			if _, err := a.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 300, FitContent: true, MaxHeight: 2000, Root: v},
			}); err != nil {
				t.Fatal(err)
			}
		})
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		if len(reported) != 1 || !strings.Contains(reported[0].Error(), "FitContent") || updateVal != 88 {
			t.Fatalf("FitContent OnError reported=%v afterErr=%d, want 1 FitContent error and 88", reported, updateVal)
		}
	})

	t.Run("EditorCrossPassDecoCacheHitRecordsVerifyTape", func(t *testing.T) {
		calls := 0
		side := float32(10)
		second := false
		var root *viewFunc
		root = newView(func(cx *Cx) Element {
			ed := Editor("ed", "cross pass text").Rows(1).MaxRows(3).Width(180).Decorations(func(s string) []Decoration {
				calls++
				return []Decoration{Decorate(0, 5).Bold()}
			})
			watch := Div().ID("watch").Size(side).OnSizeChange(func(cx *Cx, _ Size) {
				if !second {
					second = true
					cx.w.invalidate(root)
				}
			})
			return Div().ID("root").Column().Child(ed, watch)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 360, Height: 240, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		calls = 0
		second = false
		update(h, root, func() { side = 20 })
		noErrors(t, h)
		if !second || calls == 0 {
			t.Fatalf("expected cross-pass editor verification pass: second=%v calls=%d", second, calls)
		}
	})
}

package ui

import (
	"testing"
	"time"
	"unsafe"
)

func TestTruthIsolationFrameTxHotStructSizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 || frameMetricsEnabled {
		t.Skip("64-bit non-metrics struct layout check")
	}
	if got := unsafe.Sizeof(viewEntry{}); got != 128 {
		t.Fatalf("unsafe.Sizeof(viewEntry{}) = %d, want 128", got)
	}
	if got := unsafe.Sizeof(builtComponent{}); got > 96 {
		t.Fatalf("unsafe.Sizeof(builtComponent{}) = %d, want <= 96", got)
	}
	if got := unsafe.Sizeof(forEachSlot{}); got > 488 {
		t.Fatalf("unsafe.Sizeof(forEachSlot{}) = %d, want <= 488", got)
	}
}

type scopeReaderView struct {
	useID    bool
	useKeyed bool
	renders  int
	lastID   string
	lastSlot *int
}

func (v *scopeReaderView) Render(cx *Cx) Element {
	v.renders++
	if v.useID {
		v.lastID = cx.ID("item")
	}
	if v.useKeyed {
		slot := KeyedState[int](cx, "slot")
		*slot++
		v.lastSlot = slot
	}
	return Div().ID("item").Size(16)
}

func TestTruthIsolationEmbedScopeMigration(t *testing.T) {
	cases := []struct {
		name         string
		useID        bool
		useKeyed     bool
		wantFlag     bool
		wantRerender bool
	}{
		{"plainNoScopeRead", false, false, false, false},
		{"explicitID", true, false, true, true},
		{"keyedStateImplicitID", false, true, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
			scopeName := "scope-a"
			child := &scopeReaderView{useID: tc.useID, useKeyed: tc.useKeyed}
			root := newView(func(cx *Cx) Element {
				return Div().ID(scopeName).Child(Embed(child))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 120, Height: 80})
			defer h.Close()

			var beforeRenders int
			var beforeFlag bool
			var beforeSlot *int
			h.do(func() {
				e := h.w.views[child]
				if e == nil {
					t.Fatal("embedded child view missing")
				}
				beforeFlag = e.readFlags&viewReadScope != 0
				beforeRenders = child.renders
				beforeSlot = child.lastSlot
			})
			if beforeFlag != tc.wantFlag {
				t.Fatalf("readFlags&viewReadScope = %v, want %v", beforeFlag, tc.wantFlag)
			}

			h.do(func() {
				scopeName = "scope-b"
				h.w.invalidate(root)
			})

			var afterRenders int
			var afterID string
			var afterSlot *int
			var afterFlag bool
			h.do(func() {
				e := h.w.views[child]
				if e == nil {
					t.Fatal("embedded child view missing after scope move")
				}
				afterRenders = child.renders
				afterID = child.lastID
				afterSlot = child.lastSlot
				afterFlag = e.readFlags&viewReadScope != 0
			})
			if tc.wantRerender && afterRenders != beforeRenders+1 {
				t.Fatalf("renders after scope move = %d, want %d", afterRenders, beforeRenders+1)
			}
			if !tc.wantRerender && afterRenders != beforeRenders {
				t.Fatalf("unexpected rerender without scope read: %d -> %d", beforeRenders, afterRenders)
			}
			if afterFlag != tc.wantFlag {
				t.Fatalf("readFlags&viewReadScope after move = %v, want %v", afterFlag, tc.wantFlag)
			}
			if tc.useID && afterID != "scope-b/item" {
				t.Fatalf("cx.ID after scope move = %q, want %q", afterID, "scope-b/item")
			}
			if tc.useKeyed && (afterSlot == nil || afterSlot == beforeSlot || *afterSlot != 1) {
				t.Fatalf("KeyedState after scope move did not isolate to new scope: before=%p after=%p val=%v", beforeSlot, afterSlot, afterSlot)
			}
		})
	}
}

func TestTruthIsolationViewEntryRollbackAndOrphanRemoval(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	mountOrphan := false
	changeCleanScope := false
	failNext := false
	cleanScopeName := "clean-a"
	cleanDir := LayoutDirectionLeftToRight

	orphan := newView(func(cx *Cx) Element {
		return Div().ID("orphan-leaf").Size(12)
	})
	cleanChild := newView(func(cx *Cx) Element {
		return Div().ID("clean-leaf").Size(12)
	})
	dirtyChild := newView(func(cx *Cx) Element {
		return Div().ID("dirty-leaf").Size(12)
	})
	faultView := newView(func(cx *Cx) Element {
		if failNext {
			failNext = false
			panic("reject candidate after view mutations")
		}
		return Div().ID("fault").Size(10)
	})
	root := newView(func(cx *Cx) Element {
		host := Div().ID("root").Column().Child(
			Div().ID(cleanScopeName).LayoutDirection(cleanDir).Child(Embed(cleanChild)),
			Embed(dirtyChild),
			Embed(faultView),
		)
		if mountOrphan {
			host = host.Child(Embed(orphan))
		}
		return host
	})
	h := NewHeadless(root, HeadlessOptions{Width: 160, Height: 120})
	defer h.Close()
	var appErrs []error
	h.app.OnError(func(err error) { appErrs = append(appErrs, err) })

	var cleanSnap, dirtySnap viewEntrySnap
	var rootDirtyBefore bool
	h.do(func() {
		ce := h.w.views[cleanChild]
		de := h.w.views[dirtyChild]
		cleanSnap = viewEntrySnap{
			el: ce.el, scope: ce.scope, readDirection: ce.readDirection, direction: ce.direction,
			windowDeps: ce.windowDeps, dirty: ce.dirty, readFlags: ce.readFlags,
			themeSnapshot: ce.themeSnapshot, rendered: ce.rendered, output: ce.output, nodes: ce.nodes,
		}
		dirtySnap = viewEntrySnap{
			el: de.el, scope: de.scope, readDirection: de.readDirection, direction: de.direction,
			windowDeps: de.windowDeps, dirty: de.dirty, readFlags: de.readFlags,
			themeSnapshot: de.themeSnapshot, rendered: de.rendered, output: de.output, nodes: de.nodes,
		}
		rootDirtyBefore = h.w.views[root].dirty

		changeCleanScope = true
		cleanScopeName = "clean-b"
		cleanDir = LayoutDirectionRightToLeft
		mountOrphan = true
		failNext = true
		h.w.invalidate(root)
		h.w.invalidate(dirtyChild)
		h.w.invalidate(faultView)
	})

	if len(appErrs) != 1 {
		t.Fatalf("expected 1 failed frame error, got %v", appErrs)
	}
	if !changeCleanScope {
		t.Fatal("test setup error")
	}
	h.do(func() {
		if _, ok := h.w.views[orphan]; ok {
			t.Fatal("orphan child view leaked into w.views after failed build")
		}
		ce := h.w.views[cleanChild]
		if ce == nil {
			t.Fatal("clean child view vanished")
		}
		if ce.scope != cleanSnap.scope || ce.direction != cleanSnap.direction ||
			ce.readDirection != cleanSnap.readDirection || ce.windowDeps != cleanSnap.windowDeps ||
			ce.dirty != cleanSnap.dirty || ce.readFlags != cleanSnap.readFlags ||
			ce.el != cleanSnap.el || ce.output != cleanSnap.output ||
			ce.rendered != cleanSnap.rendered || ce.themeSnapshot != cleanSnap.themeSnapshot ||
			ce.nodes != cleanSnap.nodes {
			t.Fatalf("clean view entry mutated across failed build: got %+v want %+v", *ce, cleanSnap)
		}
		de := h.w.views[dirtyChild]
		if de == nil || !de.dirty || de.el != dirtySnap.el || de.output != dirtySnap.output || de.rendered != dirtySnap.rendered {
			t.Fatalf("dirty view entry not restored properly: got %+v want %+v", de, dirtySnap)
		}
		if !h.w.views[root].dirty || rootDirtyBefore {
			t.Fatalf("root dirty flag mismatch: before=%v after=%v", rootDirtyBefore, h.w.views[root].dirty)
		}

		// Verify saveViewWindowDep snapshots clean views before modifying windowDeps.
		tx := h.w.acquireFrameTx()
		h.w.frameTx = tx
		h.w.saveViewWindowDep(ce, viewDepWindowSize)
		if ce.windowDeps&viewDepWindowSize == 0 {
			t.Fatal("saveViewWindowDep failed to record dep flag")
		}
		h.w.restoreCandidateViews(tx)
		h.w.frameTx = nil
		tx.reset()
		if ce.windowDeps != cleanSnap.windowDeps {
			t.Fatalf("windowDeps leaked after restoreCandidateViews: got %v want %v", ce.windowDeps, cleanSnap.windowDeps)
		}

		// Uncommitted dirty view must not block repaint verification.
		tmpView := newView(func(*Cx) Element { return Div() })
		h.w.views[root].dirty = false
		h.w.views[dirtyChild].dirty = false
		h.w.views[faultView].dirty = false
		h.w.views[tmpView] = &viewEntry{view: tmpView, dirty: true, committed: false}
		if h.w.hasBlockingDirty() {
			t.Fatal("uncommitted dirty view unexpectedly triggered hasBlockingDirty")
		}
		delete(h.w.views, tmpView)
	})
}

type txTestComp struct {
	ComponentBase
	label   string
	builds  int
	useKey  bool
	child   Element
	onBuild func(cx *Cx)
}

func (c *txTestComp) Build(cx *Cx) Element {
	c.builds++
	if c.onBuild != nil {
		c.onBuild(cx)
	}
	if c.useKey {
		slot := KeyedState[int](cx, "k")
		*slot++
	}
	if c.child != nil {
		return Div().ID(c.label).Child(c.child)
	}
	return Div().ID(c.label).Size(16)
}

type txRow struct {
	id  string
	val string
}

func TestTruthIsolationCompSnapshotAndCleanForEachZeroRerun(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	var triggerFail bool
	var mountNewComp bool
	var mutateExisting bool
	var labelVal Value[string]
	labelVal.Set("v1")
	rows := NewModel(func(r txRow) string { return r.id }, txRow{id: "r1", val: "a"}, txRow{id: "r2", val: "b"})
	rowBuilds := map[string]int{}
	viewRenders := 0

	existing := &txTestComp{label: "existing"}
	existing.onBuild = func(cx *Cx) { _ = labelVal.Get(cx) }
	fresh := &txTestComp{label: "fresh", useKey: true}

	listView := newView(func(cx *Cx) Element {
		viewRenders++
		return Div().ID("list").Column().Child(
			ForEach(rows, func(cx *Cx, r txRow) Element {
				rowBuilds[r.id]++
				return Text(r.val).ID(r.id)
			}),
		)
	})
	compView := newView(func(cx *Cx) Element {
		box := Div().ID("comps").Column().Child(existing)
		if mountNewComp {
			box = box.Child(fresh)
		}
		return box
	})
	faultView := newView(func(cx *Cx) Element {
		if triggerFail {
			triggerFail = false
			panic("reject comp candidate")
		}
		return Div().ID("fault").Size(8)
	})
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Embed(listView), Embed(compView), Embed(faultView))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 180, Height: 140})
	defer h.Close()
	var appErrs []error
	h.app.OnError(func(err error) { appErrs = append(appErrs, err) })

	var prevComp builtComponent
	var listRendersBefore int
	var r1Before, r2Before int
	h.do(func() {
		ce := h.w.views[compView]
		var ok bool
		prevComp, ok = ce.comps[existing]
		if !ok {
			t.Fatal("existing component missing from e.comps")
		}
		listRendersBefore = viewRenders
		r1Before, r2Before = rowBuilds["r1"], rowBuilds["r2"]

		mountNewComp = true
		mutateExisting = true
		triggerFail = true
		labelVal.Set("v2")
		h.w.invalidate(compView)
		h.w.invalidate(faultView)
	})

	if len(appErrs) != 1 || !mutateExisting {
		t.Fatalf("expected 1 comp rollback error, got %v", appErrs)
	}
	h.do(func() {
		ce := h.w.views[compView]
		got, ok := ce.comps[existing]
		if !ok {
			t.Fatal("existing component lost after rollback")
		}
		if got.output != prevComp.output || got.parentOutput != prevComp.parentOutput || got.el != prevComp.el {
			t.Fatalf("existing component snapshot mismatch: got %+v want %+v", got, prevComp)
		}
		if got.build != nil {
			t.Fatal("existing component build cache was not cleared after failed build reset")
		}
		if _, exists := ce.comps[fresh]; exists {
			t.Fatal("fresh component leaked into e.comps after failed build")
		}
		if uses := h.w.keyedUses[keyedOwner{view: compView, component: fresh}]; len(uses) != 0 {
			t.Fatalf("fresh component keyedUses leaked after rollback: %v", uses)
		}
		// Recover cleanly without mounting fresh component and verify clean ForEach rows stay at zero reruns.
		mountNewComp = false
	})

	h.do(func() {
		h.w.markDirty()
	})
	h.do(func() {
		if viewRenders != listRendersBefore {
			t.Fatalf("clean listView rerendered across failure recovery: %d -> %d", listRendersBefore, viewRenders)
		}
		if rowBuilds["r1"] != r1Before || rowBuilds["r2"] != r2Before {
			t.Fatalf("unchanged ForEach rows rebuilt across failure recovery: r1 %d->%d r2 %d->%d",
				r1Before, rowBuilds["r1"], r2Before, rowBuilds["r2"])
		}
	})
}

func TestTruthIsolationMemoWrapperSharedEdgePreservedAndCascades(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	var sharedVal Value[int]
	sharedVal.Set(1)
	memoKey := 1
	showMemo := true
	parentGen := 0

	shared := &txTestComp{label: "shared"}
	shared.onBuild = func(cx *Cx) { _ = sharedVal.Get(cx) }
	wrapper := &txTestComp{label: "wrapper", child: shared}

	root := newView(func(cx *Cx) Element {
		parentGen++
		box := Div().ID("memo-host").Column()
		if showMemo {
			box = box.Child(Memo(memoKey, func(cx *Cx) Element {
				return wrapper
			}))
		}
		return box
	})
	h := NewHeadless(root, HeadlessOptions{Width: 160, Height: 100})
	defer h.Close()

	h.do(func() {
		re := h.w.views[root]
		if _, ok := re.comps[wrapper]; !ok {
			t.Fatal("wrapper component not registered initially")
		}
		if _, ok := re.comps[shared]; !ok {
			t.Fatal("shared component not registered initially")
		}
		// Rerender parent with identical memoKey so Memo skips; wrapper/shared must stay linked.
		h.w.invalidate(root)
	})
	h.do(func() {
		if parentGen < 2 {
			t.Fatalf("expected parent rerender, got gen=%d", parentGen)
		}
		re := h.w.views[root]
		if _, ok := re.comps[wrapper]; !ok {
			t.Fatal("wrapper dropped when parent rerendered and Memo skipped")
		}
		if _, ok := re.comps[shared]; !ok {
			t.Fatal("shared dropped when parent rerendered and Memo skipped")
		}
		// Retire Memo and confirm cascading cleanup releases both wrapper and shared.
		showMemo = false
		h.w.invalidate(root)
	})
	h.do(func() {
		re := h.w.views[root]
		if _, ok := re.comps[wrapper]; ok {
			t.Fatal("wrapper survived Memo retirement")
		}
		if _, ok := re.comps[shared]; ok {
			t.Fatal("shared survived Memo retirement")
		}
		if h.w.componentReadsValue(root, shared) {
			t.Fatal("shared value read edge survived Memo retirement")
		}
	})
}

func TestTruthIsolationMultiPassRetiredViewOutputsAndSiteRollback(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	// Direct unit check for multi-pass retiredViewOutputs accumulation,
	// retired non-managed component exclusion, and site/managed/layer/newComp rollback.
	owner := newView(func(*Cx) Element { return Div() })
	h := NewHeadless(owner, HeadlessOptions{Width: 120, Height: 80})
	defer h.Close()

	h.do(func() {
		w := h.w
		e := w.views[owner]
		tx := w.acquireFrameTx()
		w.frameTx = tx
		defer func() {
			w.frameTx = nil
			tx.reset()
		}()

		tx.noteRetiredViewOutput(e, 10)
		tx.noteRetiredViewOutput(e, 11)
		if !tx.isRetiredOutput(e, 10) || !tx.isRetiredOutput(e, 11) || tx.isRetiredOutput(e, 12) {
			t.Fatalf("retiredViewOutputs lookup mismatch")
		}

		staleComp := &txTestComp{label: "stale"}
		if e.comps == nil {
			e.comps = make(map[Element]builtComponent)
		}
		e.comps[staleComp] = builtComponent{parentOutput: 10, seenPass: w.passSeq - 1, output: 100}
		if !w.isRetiredNonManagedComp(e, staleComp, e.comps[staleComp]) {
			t.Fatal("expected stale non-managed component from retired output to be flagged retired")
		}

		site := componentSite{owner: owner, scope: "root/s"}
		alias := &componentSite{owner: owner, scope: "root/s"}
		if w.componentSites == nil {
			w.componentSites = make(map[componentSite]*componentSite)
		}
		w.componentSites[site] = alias
		tx.noteAddedSite(site, alias)

		managedComp := &txTestComp{label: "managed"}
		w.manageComponent(e, managedComp)
		tx.noteAddedManaged(e, managedComp)

		layerUse := componentUse{owner: e, component: &txTestComp{label: "layer"}}
		if w.layerComponents == nil {
			w.layerComponents = make(map[componentUse]struct{})
		}
		w.layerComponents[layerUse] = struct{}{}
		tx.noteAddedLayerComp(layerUse)

		newUse := componentUse{owner: e, component: &txTestComp{label: "new"}}
		w.newComponents = append(w.newComponents, newUse)

		w.restoreCandidateComps(tx)
		if _, ok := w.componentSites[site]; ok {
			t.Fatal("added componentSite leaked after rollback")
		}
		if w.isManagedComponent(e, managedComp) {
			t.Fatal("added managed component leaked after rollback")
		}
		if _, ok := w.layerComponents[layerUse]; ok {
			t.Fatal("added layer component leaked after rollback")
		}
		if len(w.newComponents) != tx.newCompMark {
			t.Fatalf("newComponents length = %d, want %d", len(w.newComponents), tx.newCompMark)
		}
		delete(e.comps, staleComp)
	})
}

func TestTruthIsolationNoBuildOuterMultiPassProtection(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	cases := []struct {
		name string
		kind string
	}{
		{"managed", "managed"},
		{"dynamic", "dynamic"},
		{"existingNewComp", "existingNewComp"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			owner := newView(func(*Cx) Element { return Div() })
			h := NewHeadless(owner, HeadlessOptions{Width: 120, Height: 80})
			defer h.Close()

			h.do(func() {
				w := h.w
				e := w.views[owner]
				comp := &txTestComp{label: tc.name}
				use := componentUse{owner: e, component: comp}
				if e.comps == nil {
					e.comps = make(map[Element]builtComponent)
				}
				e.comps[comp] = builtComponent{output: 77, build: nil, seenPass: 1}
				outer := &viewBuildCache{used: 2}
				switch tc.kind {
				case "managed":
					w.manageComponent(e, comp)
				case "existingNewComp":
					w.newComponents = append(w.newComponents, use)
				}
				tx := w.acquireFrameTx()
				w.frameTx = tx
				tx.commitPending = true
				tx.commitGen = 99
				isDynamic := tc.kind == "dynamic"
				w.recordNoBuildOuter(e, comp, outer, 77, isDynamic, false)
				w.frameTx = nil

				if !w.frameTxNoBuildKept(use, 77, 99, 2) {
					t.Fatalf("expected %s component with nil build to be kept in winning pass", tc.name)
				}
				if w.frameTxNoBuildKept(use, 77, 99, 1) {
					t.Fatalf("stale outer pass unexpectedly kept %s component", tc.name)
				}
				if w.frameTxNoBuildKept(use, 78, 99, 2) {
					t.Fatalf("mismatched output unexpectedly kept %s component", tc.name)
				}
				tx.reset()
				if tc.kind == "managed" {
					w.unmanageComponent(e, comp)
				}
				delete(e.comps, comp)
			})
		})
	}
}

func TestTruthIsolationFreshStatesOverflowAndInterPassGuard(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	owner := newView(func(*Cx) Element { return Div() })
	h := NewHeadless(owner, HeadlessOptions{Width: 120, Height: 80})
	defer h.Close()

	h.do(func() {
		w := h.w
		w.live.overflow = true
		tx := w.acquireFrameTx()
		w.frameTx = tx
		defer func() {
			w.frameTx = nil
			tx.reset()
		}()

		orphanID := "root/fresh-orphan"
		guardedID := "root/fresh-interpass"
		orphanState := w.addState(orphanID, &elemState{})
		guardedState := w.addState(guardedID, &elemState{})
		if w.states[orphanID] != orphanState || w.states[guardedID] != guardedState {
			t.Fatal("addState did not populate w.states")
		}
		if len(tx.freshStates) < 2 {
			t.Fatalf("expected freshStates tracking under live.overflow, got %d", len(tx.freshStates))
		}
		ip := &interPassRecord{states: map[string]*elemState{guardedID: guardedState}}
		w.restoreCandidateFreshStates(tx, ip)

		if _, ok := w.states[orphanID]; ok {
			t.Fatal("orphan fresh state survived rollback under live.overflow")
		}
		if got := w.states[guardedID]; got != guardedState {
			t.Fatalf("inter-pass guarded fresh state removed: got %v want %v", got, guardedState)
		}
		delete(w.states, guardedID)
	})
}

func TestTruthIsolationHiddenBuildSideTablesZeroPollution(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	owner := newView(func(*Cx) Element { return Div() })
	h := NewHeadless(owner, HeadlessOptions{Width: 120, Height: 80, verifyNotify: true})
	defer h.Close()

	h.do(func() {
		w := h.w
		e := w.views[owner]
		animMark := len(w.animViews)
		areaMark := len(w.areaIDs)
		decoMark := len(w.decoIDs)

		keptAreaID := "root/kept-area"
		dropAreaID := "root/drop-area"
		keptDecoID := "root/kept-deco"
		dropDecoID := "root/drop-deco"
		w.states[keptAreaID] = &elemState{area: &areaLayoutCache{}}
		w.states[dropAreaID] = &elemState{}
		w.states[keptDecoID] = &elemState{deco: &decoCache{}}
		w.states[dropDecoID] = &elemState{}

		// Prepare committed notify twin and a fresh candidate twin.
		existingKey := "existing-twin"
		addedKey := "added-twin"
		existingPrev := notifyTwin{gen: 1}
		if w.notifyTwins == nil {
			w.notifyTwins = make(map[any]notifyTwin)
		}
		w.notifyTwins[existingKey] = existingPrev

		tx := w.acquireFrameTx()
		w.frameTx = tx
		w.animViews = append(w.animViews, owner)
		w.areaIDs = append(w.areaIDs, keptAreaID, dropAreaID)
		w.decoIDs = append(w.decoIDs, keptDecoID, dropDecoID)

		tx.saveTwin(existingKey, w.notifyTwins)
		tx.saveTwin(addedKey, w.notifyTwins)
		w.notifyTwins[existingKey] = notifyTwin{gen: 99}
		w.notifyTwins[addedKey] = notifyTwin{gen: 42}
		if w.compOrders == nil {
			w.compOrders = make(map[compOrder]int)
		}
		w.compOrders[compOrder{owner: e, output: 1, scope: "root/ord"}] = 1

		// Populate pending calendar read with no committed live subscriber.
		w.calendar = &windowCalendar{next: calendarReads{pass: 7, day: DateFromTime(time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)), views: []*viewEntry{e}}}
		e.calendarReading = true
		w.discardCalendarReads()
		if w.calendar != nil || e.calendarReading {
			t.Fatalf("discardCalendarReads failed to clear empty calendar: cal=%v reading=%v", w.calendar, e.calendarReading)
		}

		// With committed live subscriber, discardCalendarReads keeps live and clears next.
		liveDay := DateFromTime(time.Date(2025, time.December, 31, 0, 0, 0, 0, time.UTC))
		w.calendar = &windowCalendar{
			live: calendarReads{day: liveDay, views: []*viewEntry{e}},
			next: calendarReads{pass: 8, day: DateFromTime(time.Date(2026, time.January, 2, 0, 0, 0, 0, time.UTC)), views: []*viewEntry{e}},
		}
		e.calendarReading = true
		w.discardCalendarReads()
		if w.calendar == nil || w.calendar.live.day != liveDay || len(w.calendar.next.views) != 0 || e.calendarReading {
			t.Fatalf("discardCalendarReads failed to preserve live subscriber: %+v", w.calendar)
		}
		w.calendar = nil

		w.restoreCandidateMarkers(tx)
		w.restoreCandidateTwins(tx)
		w.frameTx = nil
		tx.reset()

		if len(w.animViews) != animMark {
			t.Fatalf("animViews leaked: got %d want %d", len(w.animViews), animMark)
		}
		if len(w.areaIDs) != areaMark+1 || w.areaIDs[areaMark] != keptAreaID {
			t.Fatalf("areaIDs prune mismatch: %v", w.areaIDs[areaMark:])
		}
		if len(w.decoIDs) != decoMark+1 || w.decoIDs[decoMark] != keptDecoID {
			t.Fatalf("decoIDs prune mismatch: %v", w.decoIDs[decoMark:])
		}
		if got := w.notifyTwins[existingKey]; got.gen != existingPrev.gen {
			t.Fatalf("existing notifyTwin not restored: got %+v want %+v", got, existingPrev)
		}
		if _, ok := w.notifyTwins[addedKey]; ok {
			t.Fatal("added notifyTwin leaked after rollback")
		}
		if len(w.compOrders) != 0 {
			t.Fatalf("compOrders not cleared after rollback: %d", len(w.compOrders))
		}
		w.areaIDs = w.areaIDs[:areaMark]
		w.decoIDs = w.decoIDs[:decoMark]
		delete(w.states, keptAreaID)
		delete(w.states, dropAreaID)
		delete(w.states, keptDecoID)
		delete(w.states, dropDecoID)
		delete(w.notifyTwins, existingKey)
	})
}

func TestTruthIsolationDeferredRetirementOrdering(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	owner := newView(func(*Cx) Element { return Div() })
	h := NewHeadless(owner, HeadlessOptions{Width: 120, Height: 80})
	defer h.Close()

	h.do(func() {
		w := h.w
		e := w.views[owner]
		parent := &txTestComp{label: "p"}
		child := &txTestComp{label: "c"}
		if e.comps == nil {
			e.comps = make(map[Element]builtComponent)
		}
		// Parent belongs to retired output 10, child belongs to parent's output 20.
		// Winning parent output is 11 (separate component).
		e.comps[parent] = builtComponent{parentOutput: 10, output: 20}
		e.comps[child] = builtComponent{parentOutput: 20, output: 30}
		w.addComponentChildEdge(e, 10, parent)
		keeper := &txTestComp{label: "keeper"}
		e.comps[keeper] = builtComponent{parentOutput: 11, output: 21}

		tx := w.acquireFrameTx()
		tx.commitPending = true
		tx.commitGen = 55
		tx.notePendingChild(e, 20, child)
		tx.noteRetiredViewOutput(e, 10)
		w.reconcileDeferredComponentRetirements(&frame{gen: 55, pass: w.passSeq})
		if len(w.retiredChildren) != 1 || w.retiredChildren[0].output != 20 {
			t.Fatalf("expected parent output 20 queued in retiredChildren, got %+v", w.retiredChildren)
		}
		w.commitComponents(55)
		tx.reset()

		if _, ok := e.comps[parent]; ok {
			t.Fatal("retired parent component survived Boundary 1 reconciliation")
		}
		if _, ok := e.comps[child]; ok {
			t.Fatal("child of retired parent survived cascading Boundary 1 retirement")
		}
		if len(w.retiredChildren) != 0 {
			t.Fatalf("retiredChildren not drained after commitComponents: %+v", w.retiredChildren)
		}
		if _, ok := e.comps[keeper]; !ok {
			t.Fatal("keeper component on winning output was retired")
		}
		delete(e.comps, keeper)
	})
}

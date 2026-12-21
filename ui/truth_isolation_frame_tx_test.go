package ui

import (
	"context"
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
	if !cx.w.verifying() && !cx.w.rechecking {
		v.renders++
	}
	if v.useID {
		v.lastID = cx.ID("item")
	}
	if v.useKeyed {
		slot := KeyedState[int](cx, "slot")
		if !cx.w.verifying() && !cx.w.rechecking {
			*slot++
			v.lastSlot = slot
		}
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
	if !cx.w.verifying() && !cx.w.rechecking {
		c.builds++
	}
	if c.onBuild != nil {
		c.onBuild(cx)
	}
	if c.useKey {
		slot := KeyedState[int](cx, "k")
		if !cx.w.verifying() && !cx.w.rechecking {
			*slot++
		}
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
		if !cx.w.verifying() && !cx.w.rechecking {
			viewRenders++
		}
		return Div().ID("list").Column().Child(
			ForEach(rows, func(cx *Cx, r txRow) Element {
				if !cx.w.verifying() && !cx.w.rechecking {
					rowBuilds[r.id]++
				}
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
		if !cx.w.verifying() && !cx.w.rechecking {
			parentGen++
		}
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
	// Direct unit check for multi-pass retiredOutputs accumulation,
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

		tx.noteRetiredOutput(e, 10)
		tx.noteRetiredOutput(e, 11)
		if !tx.isRetiredOutput(w, e, 10) || !tx.isRetiredOutput(w, e, 11) || tx.isRetiredOutput(w, e, 12) {
			t.Fatalf("retiredOutputs lookup mismatch")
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
		tx.noteRetiredOutput(e, 10)
		w.reconcileDeferredComponentRetirements(&frame{gen: 55, pass: w.passSeq})
		if len(w.retiredChildren) != 1 || w.retiredChildren[0].output != 10 {
			t.Fatalf("expected parent output 10 queued in retiredChildren, got %+v", w.retiredChildren)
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

func TestTruthIsolationDeepUnmanagedNestedScopeAndTransitiveRetire(t *testing.T) {
	t.Run("viewResetAcrossScopes", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		scopeName := "nest-a"
		deep := &txTestComp{label: "deep"}
		mid := &txTestComp{label: "mid", child: deep}
		outer := &txTestComp{label: "outer", child: mid}

		root := newView(func(*Cx) Element {
			return Div().ID(scopeName).Child(outer)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 160, Height: 100})
		defer h.Close()

		h.do(func() {
			re := h.w.views[root]
			if _, ok := re.comps[outer]; !ok {
				t.Fatal("outer missing before scope move")
			}
			if _, ok := re.comps[mid]; !ok {
				t.Fatal("mid missing before scope move")
			}
			if _, ok := re.comps[deep]; !ok {
				t.Fatal("deep missing before scope move")
			}
			if len(h.w.componentSites) != 0 {
				t.Fatalf("unexpected initial componentSites: %v", h.w.componentSites)
			}
			scopeName = "nest-b"
			h.w.invalidate(root)
		})
		h.do(func() {
			re := h.w.views[root]
			if len(h.w.componentSites) != 0 {
				t.Fatalf("swap-on-reset created componentSite alias across scope move: %v", h.w.componentSites)
			}
			for _, c := range []Element{outer, mid, deep} {
				if h.w.isManagedComponent(re, c) {
					t.Fatalf("unmanaged nested component %v was promoted to managed", c)
				}
				if _, ok := re.comps[c]; !ok {
					t.Fatalf("expected %v rebuilt under new scope", c)
				}
			}
		})
	})

	t.Run("componentLevelTransitiveRetire", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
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

			mid := &txTestComp{label: "mid"}
			leaf := &txTestComp{label: "leaf"}
			deep := &txTestComp{label: "deep"}
			mg := &txTestComp{label: "managed"}
			mgChild := &txTestComp{label: "mgChild"}

			e.comps = map[Element]builtComponent{
				mid:     {parentOutput: 10, output: 20, seenPass: w.passSeq - 1},
				leaf:    {parentOutput: 20, output: 30, seenPass: w.passSeq - 1},
				deep:    {parentOutput: 30, output: 40, seenPass: w.passSeq - 1},
				mg:      {parentOutput: 10, output: 50, seenPass: w.passSeq - 1},
				mgChild: {parentOutput: 50, output: 60, seenPass: w.passSeq - 1},
			}
			w.manageComponent(e, mg)
			w.addComponentChildEdge(e, 10, mid)
			w.addComponentChildEdge(e, 20, leaf)
			w.addComponentChildEdge(e, 10, mg)
			w.addComponentChildEdge(e, 50, mgChild)

			tx.noteRetiredOutput(e, 10)
			if !tx.isRetiredOutput(w, e, 20) || !tx.isRetiredOutput(w, e, 30) {
				t.Fatal("expected transitive retirement for mid and leaf outputs")
			}
			// Late pending child attached to already-expanded output 30 must also propagate.
			tx.notePendingChild(e, 30, deep)
			if !tx.isRetiredOutput(w, e, 40) {
				t.Fatal("expected late pendingChild output 40 to be transitively retired")
			}
			if !w.isRetiredNonManagedComp(e, deep, e.comps[deep]) {
				t.Fatal("expected deep unmanaged component flagged retired")
			}
			// Managed barrier must not transitively retire its own children via unmanaged BFS.
			if tx.isRetiredOutput(w, e, 50) || tx.isRetiredOutput(w, e, 60) {
				t.Fatal("managed component unexpectedly propagated transitive retirement")
			}
			w.unmanageComponent(e, mg)
			e.comps = nil
			delete(w.componentChildren, e)
		})
	})
}

func TestTruthIsolationAddedViewFailureCleanup(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	var sharedVal Value[int]
	sharedVal.Set(1)
	mountChild := false
	failAfterChild := false
	childKeyedRuns := 0

	child := newView(func(cx *Cx) Element {
		slot := KeyedState[int](cx, "child-slot")
		if !cx.w.verifying() && !cx.w.rechecking {
			childKeyedRuns++
			*slot++
		}
		_ = sharedVal.Get(cx)
		cx.Task("child-task", func(ctx context.Context) func(cx *Cx) {
			<-ctx.Done()
			return nil
		})
		cx.Handle().OnNextFrame(func(time.Time) {})
		return Div().ID("child").Size(12)
	})
	faultView := newView(func(*Cx) Element {
		if failAfterChild {
			failAfterChild = false
			panic("reject frame after mounting new child view")
		}
		return Div().ID("fault").Size(8)
	})
	root := newView(func(*Cx) Element {
		box := Div().ID("root").Column()
		if mountChild {
			box = box.Child(Embed(child))
		}
		return box.Child(Embed(faultView))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 160, Height: 120})
	defer h.Close()
	var appErrs []error
	h.app.OnError(func(err error) { appErrs = append(appErrs, err) })

	h.do(func() {
		mountChild = true
		failAfterChild = true
		h.w.invalidate(root)
		h.w.invalidate(faultView)
	})
	if len(appErrs) != 1 || childKeyedRuns != 1 {
		t.Fatalf("expected 1 failed frame after child render: errs=%v childRuns=%d", appErrs, childKeyedRuns)
	}
	h.do(func() {
		w := h.w
		if _, ok := w.views[child]; ok {
			t.Fatal("added child view leaked in w.views")
		}
		if len(w.keyedUses[keyedOwner{view: child}]) != 0 {
			t.Fatalf("added child view keyedUses leaked: %v", w.keyedUses[keyedOwner{view: child}])
		}
		if _, ok := w.tasks[taskKey{view: child, key: "child-task"}]; ok {
			t.Fatal("added child view task leaked in w.tasks")
		}
		if _, ok := w.values.readers[valueReaderKey{view: child, phase: valueRender}]; ok {
			t.Fatal("added child view value reader leaked")
		}
		for _, cb := range w.frameCallbacks.entries {
			if cb != nil && cb.view == child {
				t.Fatal("added child view OnNextFrame callback leaked in entries")
			}
		}
		w.frameCallbacks.mu.Lock()
		pending := w.frameCallbacks.pending
		for _, cb := range pending {
			if cb != nil && cb.view == child {
				w.frameCallbacks.mu.Unlock()
				t.Fatal("added child view OnNextFrame callback leaked in pending")
			}
		}
		w.frameCallbacks.mu.Unlock()
	})
}

func TestTruthIsolationSetLayoutDirectionFailureBlocksStaleRepaint(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	failBuild := false
	root := newView(func(cx *Cx) Element {
		_ = cx.LayoutDirection()
		if failBuild {
			failBuild = false
			panic("reject RTL build")
		}
		return Div().ID("root").Row().Width(160).Height(80).Child(
			Div().ID("hover").Size(40).Background(RGB(0x202020)).
				HoverStyle(func(s *Style) { s.Background(RGB(0x336699)) }),
			Spinner(),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 160, Height: 80, ManualClock: true})
	defer h.Close()
	var appErrs []error
	h.app.OnError(func(err error) { appErrs = append(appErrs, err) })

	h.do(func() {
		if h.w.presented.root.ts.layoutDirection != LayoutDirectionLeftToRight {
			t.Fatalf("expected initial LTR frame, got %v", h.w.presented.root.ts.layoutDirection)
		}
		failBuild = true
		h.w.handle.SetLayoutDirection(LayoutDirectionRightToLeft)
	})
	if len(appErrs) != 1 {
		t.Fatalf("expected 1 failed RTL build error, got %v", appErrs)
	}
	h.do(func() {
		if h.w.canPaintFrame() {
			t.Fatal("canPaintFrame allowed stale LTR repaint after SetLayoutDirection(RTL)")
		}
		if !h.w.hasBlockingDirty() {
			t.Fatal("hasBlockingDirty missed presented direction mismatch")
		}
		if !h.w.repaintBlocked {
			t.Fatal("repaintBlocked was not set after direction mismatch failure")
		}
	})
	if err := h.Hover("root/hover"); err != nil {
		t.Fatal(err)
	}
	h.do(func() {
		if got := h.w.presented.root.ts.layoutDirection; got != LayoutDirectionRightToLeft {
			t.Fatalf("expected recovery frame to converge to RTL, got %v", got)
		}
	})
}

func TestTruthIsolationMultiPassSwapOnResetRollback(t *testing.T) {
	t.Run("pass0WriteThenPass1ResetRollback", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		owner := newView(func(*Cx) Element { return Div() })
		h := NewHeadless(owner, HeadlessOptions{Width: 120, Height: 80})
		defer h.Close()

		h.do(func() {
			w := h.w
			e := w.views[owner]
			e.committed = true
			mgComp := &txTestComp{label: "mg", useKey: true}
			untouchedMg := &txTestComp{label: "untouchedMg"}
			staticComp := &txTestComp{label: "static"}
			pass0New := &txTestComp{label: "pass0New"}
			pass1New := &txTestComp{label: "pass1New", useKey: true}

			mgBuild := &viewBuildCache{}
			untouchedBuild := &viewBuildCache{}
			pass0Build := &viewBuildCache{}
			pass1Build := &viewBuildCache{}
			origComps := map[Element]builtComponent{
				mgComp:      {output: 10, build: mgBuild, dirty: false},
				untouchedMg: {output: 12, build: untouchedBuild},
				staticComp:  {output: 11},
			}
			e.comps = origComps
			w.manageComponent(e, mgComp)
			w.manageComponent(e, untouchedMg)
			w.addComponentChildEdge(e, 10, staticComp)
			origChildren := w.componentChildren[e]

			tx := w.acquireFrameTx()
			w.frameTx = tx
			tx.passCount = 1

			// Pass 0 writes a managed component update and a brand-new component before reset.
			w.recordCompWrite(e, mgComp, e.comps[mgComp], true)
			e.comps[mgComp] = builtComponent{output: 20, build: mgBuild, dirty: true}
			w.recordCompWrite(e, pass0New, builtComponent{}, false)
			e.comps[pass0New] = builtComponent{output: 21, build: pass0Build}

			// Pass 1 resets the committed view (swap-on-reset) and adds another fresh component.
			// staticComp belonged to superseded output 10 (mgComp moved to 20), so it must leave temp e.comps.
			tx.passCount = 2
			w.resetComponentOutput(e)
			if _, ok := e.comps[staticComp]; ok {
				t.Fatal("staticComp from superseded output 10 stayed in swapped temp map")
			}
			e.comps[pass1New] = builtComponent{output: 31, build: pass1Build}
			if w.keyed == nil {
				w.keyed = make(map[keyedKey]*keyedEntry)
			}
			kk := keyedKey{view: owner, id: "root/p1"}
			w.keyed[kk] = &keyedEntry{val: new(int), uses: 1}
			if w.keyedUses == nil {
				w.keyedUses = make(map[keyedOwner]map[keyedKey]struct{})
			}
			w.keyedUses[keyedOwner{owner, pass1New}] = map[keyedKey]struct{}{kk: {}}

			w.rollbackCandidateTruth(tx, nil)
			w.frameTx = nil
			tx.reset()

			if len(e.comps) != 3 || e.comps[mgComp].output != 10 || e.comps[mgComp].dirty {
				t.Fatalf("origComps not faithfully restored: %+v", e.comps)
			}
			if _, ok := e.comps[staticComp]; !ok {
				t.Fatal("staticComp lost after multi-pass swap-on-reset rollback")
			}
			if _, ok := e.comps[pass0New]; ok {
				t.Fatal("pass0New leaked after rollback")
			}
			if _, ok := e.comps[pass1New]; ok {
				t.Fatal("pass1New leaked after rollback")
			}
			if !pass0Build.stale || !pass1Build.stale {
				t.Fatalf("temporary candidate builds not staled: p0=%v p1=%v", pass0Build.stale, pass1Build.stale)
			}
			if untouchedBuild.stale {
				t.Fatal("untouched committed managed build was incorrectly staled")
			}
			if w.componentChildren[e] == nil || len(w.componentChildren[e][10]) != 1 {
				t.Fatalf("origChildren not restored: %+v (want %+v)", w.componentChildren[e], origChildren)
			}
			if len(w.keyedUses[keyedOwner{owner, pass1New}]) != 0 {
				t.Fatal("pass1New keyedUses leaked after rollback")
			}
			w.unmanageComponent(e, mgComp)
			w.unmanageComponent(e, untouchedMg)
			e.comps = nil
			delete(w.componentChildren, e)
		})
	})

	t.Run("doubleResetDropsTempManagedAndKeyed", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		owner := newView(func(*Cx) Element { return Div() })
		h := NewHeadless(owner, HeadlessOptions{Width: 120, Height: 80})
		defer h.Close()

		h.do(func() {
			w := h.w
			e := w.views[owner]
			e.committed = true
			origMg := &txTestComp{label: "origMg"}
			origMgBuild := &viewBuildCache{}
			tempNew := &txTestComp{label: "tempNew"}
			tempBuild := &viewBuildCache{}
			e.comps = map[Element]builtComponent{origMg: {output: 10, build: origMgBuild}}
			w.manageComponent(e, origMg)

			tx := w.acquireFrameTx()
			w.frameTx = tx
			tx.passCount = 1
			w.resetComponentOutput(e)
			e.comps[tempNew] = builtComponent{output: 20, build: tempBuild}
			w.manageComponent(e, tempNew)
			if w.keyed == nil {
				w.keyed = make(map[keyedKey]*keyedEntry)
			}
			kk := keyedKey{view: owner, id: "root/temp"}
			w.keyed[kk] = &keyedEntry{val: new(int), uses: 1}
			if w.keyedUses == nil {
				w.keyedUses = make(map[keyedOwner]map[keyedKey]struct{})
			}
			w.keyedUses[keyedOwner{owner, tempNew}] = map[keyedKey]struct{}{kk: {}}

			// Second reset in the same attempt must preserve origComps and stale temporary builds.
			tx.passCount = 2
			w.resetComponentOutput(e)
			if len(tx.savedViewComps) != 1 {
				t.Fatalf("double reset overwrote/duplicated savedViewComps: len=%d", len(tx.savedViewComps))
			}

			w.rollbackCandidateTruth(tx, nil)
			w.frameTx = nil
			tx.reset()

			if len(e.comps) != 1 || e.comps[origMg].output != 10 {
				t.Fatalf("double-reset rollback corrupted origComps: %+v", e.comps)
			}
			if w.isManagedComponent(e, tempNew) {
				t.Fatal("tempNew stayed managed after double-reset rollback")
			}
			if !tempBuild.stale || origMgBuild.stale {
				t.Fatalf("build stale flags wrong: temp=%v orig=%v", tempBuild.stale, origMgBuild.stale)
			}
			if len(w.keyedUses[keyedOwner{owner, tempNew}]) != 0 {
				t.Fatal("tempNew keyedUses leaked after double-reset rollback")
			}
			w.unmanageComponent(e, origMg)
			e.comps = nil
		})
	})
}

func TestTruthIsolationSteadyZeroAllocsAndSlowPaths(t *testing.T) {
	t.Run("steadyZeroAllocs", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		owner := newView(func(*Cx) Element { return Div() })
		h := NewHeadless(owner, HeadlessOptions{Width: 120, Height: 80})
		defer h.Close()

		h.do(func() {
			w := h.w
			e := w.views[owner]
			e.committed = true
			comp := &txTestComp{label: "steady"}
			emptyView := newView(func(*Cx) Element { return Div() })
			emptyEntry := &viewEntry{view: emptyView, committed: true}

			// Warm up frameTxScratch and spareComps pool so steady iterations test reuse.
			tx := w.acquireFrameTx()
			w.frameTx = tx
			tx.passCount = 1
			e.comps = make(map[Element]builtComponent, 1)
			e.comps[comp] = builtComponent{output: 1}
			w.resetComponentOutput(e)
			e.comps = w.ensureComps(e)
			e.comps[comp] = builtComponent{output: 2}
			for _, entry := range tx.savedViewComps {
				w.recycleComps(entry.origComps)
			}
			tx.reset()
			w.frameTx = nil

			// 0-component view reset allocates zero times.
			allocsEmpty := testing.AllocsPerRun(50, func() {
				tx := w.acquireFrameTx()
				w.frameTx = tx
				tx.passCount = 1
				w.resetComponentOutput(emptyEntry)
				tx.reset()
				w.frameTx = nil
			})
			if allocsEmpty != 0 {
				t.Fatalf("0-component reset allocated %v times/run, want 0", allocsEmpty)
			}

			// 1-component view swap-on-reset + ensureComps pings-pongs via spareComps with zero allocs.
			allocsSwap := testing.AllocsPerRun(50, func() {
				tx := w.acquireFrameTx()
				w.frameTx = tx
				tx.passCount = 1
				w.resetComponentOutput(e)
				m := w.ensureComps(e)
				m[comp] = builtComponent{output: 3}
				for _, entry := range tx.savedViewComps {
					w.recycleComps(entry.origComps)
				}
				tx.reset()
				w.frameTx = nil
			})
			if allocsSwap != 0 {
				t.Fatalf("1-component swap-on-reset allocated %v times/run, want 0", allocsSwap)
			}

			// Existing component write undo op appends with zero allocs.
			allocsWrite := testing.AllocsPerRun(50, func() {
				tx := w.acquireFrameTx()
				w.frameTx = tx
				tx.passCount = 1
				w.recordCompWrite(emptyEntry, comp, builtComponent{output: 1}, true)
				tx.reset()
				w.frameTx = nil
			})
			if allocsWrite != 0 {
				t.Fatalf("existing component recordCompWrite allocated %v times/run, want 0", allocsWrite)
			}
			w.recycleComps(e.comps)
			e.comps = nil
		})
	})

	t.Run("poolShrinkAndMultiOuterSlowPaths", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		owner := newView(func(*Cx) Element { return Div() })
		h := NewHeadless(owner, HeadlessOptions{Width: 120, Height: 80})
		defer h.Close()

		h.do(func() {
			w := h.w
			e := w.views[owner]

			// Slice shrink boundary: cap == max kept, cap == max+1 dropped.
			sAt := make([]int, 1, frameTxSliceShrinkMax)
			if got := resetFrameTxSlice(sAt); got == nil || cap(got) != frameTxSliceShrinkMax {
				t.Fatalf("slice at cap=%d unexpectedly released", frameTxSliceShrinkMax)
			}
			sOver := make([]int, 1, frameTxSliceShrinkMax+1)
			if got := resetFrameTxSlice(sOver); got != nil {
				t.Fatalf("slice at cap=%d was not released", frameTxSliceShrinkMax+1)
			}

			// Map shrink boundary: len == max kept, len == max+1 dropped.
			m := make(map[int]struct{}, frameTxMapShrinkMax+1)
			for i := range frameTxMapShrinkMax {
				m[i] = struct{}{}
			}
			if got := resetFrameTxMap(m); got == nil {
				t.Fatalf("map at len=%d unexpectedly released", frameTxMapShrinkMax)
			}
			for i := range frameTxMapShrinkMax + 1 {
				m[i] = struct{}{}
			}
			if got := resetFrameTxMap(m); got != nil {
				t.Fatalf("map at len=%d was not released", frameTxMapShrinkMax+1)
			}

			// spareComps pool boundary: len == max pooled, len == max+1 discarded.
			w.spareComps = nil
			poolAt := make(map[Element]builtComponent, frameTxCompsPoolMax)
			for range frameTxCompsPoolMax {
				poolAt[&txTestComp{}] = builtComponent{}
			}
			w.recycleComps(poolAt)
			if w.spareComps == nil {
				t.Fatalf("comps map at len=%d was not pooled", frameTxCompsPoolMax)
			}
			w.spareComps = nil
			poolOver := make(map[Element]builtComponent, frameTxCompsPoolMax+1)
			for range frameTxCompsPoolMax + 1 {
				poolOver[&txTestComp{}] = builtComponent{}
			}
			w.recycleComps(poolOver)
			if w.spareComps != nil {
				t.Fatalf("comps map at len=%d unexpectedly pooled", frameTxCompsPoolMax+1)
			}

			// resetViewIdx promotion boundary (linear -> map) and lookup correctness.
			tx := w.acquireFrameTx()
			views := make([]*viewEntry, resetViewLinearLimit+2)
			for i := range views {
				v := newView(func(*Cx) Element { return Div() })
				ve := &viewEntry{view: v, committed: true}
				views[i] = ve
				tx.recordResetViewComps(ve, nil, nil)
			}
			if tx.resetViewIdx == nil || len(tx.resetViewIdx) != len(views) {
				t.Fatalf("resetViewIdx not promoted past linear limit %d", resetViewLinearLimit)
			}
			if !tx.isResetView(views[0]) || !tx.isResetView(views[len(views)-1]) {
				t.Fatal("resetViewIdx lookup failed after promotion")
			}

			// Multi-outer noBuildOuterOps must not overwrite a live outer with a stale outer.
			comp := &txTestComp{label: "multiOuter"}
			use := componentUse{owner: e, component: comp}
			liveOuter := &viewBuildCache{used: 5}
			staleOuter := &viewBuildCache{used: 4}
			tx.appendNoBuildOuter(use, liveOuter, 99)
			tx.appendNoBuildOuter(use, staleOuter, 99)
			if !tx.noBuildOuterKept(use, 99, 5) {
				t.Fatal("live outer was overwritten by stale outer for same component use")
			}
			if tx.noBuildOuterKept(use, 99, 6) {
				t.Fatal("unrelated pass unexpectedly matched noBuildOuterOps")
			}
			tx.reset()
		})
	})

	t.Run("managedNoChildrenResetZeroQueueAllocs", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		owner := newView(func(*Cx) Element { return Div() })
		h := NewHeadless(owner, HeadlessOptions{Width: 120, Height: 80})
		defer h.Close()

		h.do(func() {
			w := h.w
			e := w.views[owner]
			e.committed = true
			const count = 32
			comps := make([]*txTestComp, count)
			orig := make(map[Element]builtComponent, count)
			for i := range count {
				c := &txTestComp{label: "mg"}
				comps[i] = c
				orig[c] = builtComponent{output: uint64(i + 1)}
				w.manageComponent(e, c)
			}
			e.comps = orig
			w.spareComps = make(map[Element]builtComponent, count)

			// Warm up frameTxScratch and newComponents slice capacity.
			tx := w.acquireFrameTx()
			w.frameTx = tx
			tx.passCount = 1
			w.resetComponentOutput(e)
			next := e.comps
			e.comps = orig
			w.recycleComps(next)
			w.newComponents = w.newComponents[:0]
			tx.reset()
			w.frameTx = nil

			allocs := testing.AllocsPerRun(30, func() {
				tx := w.acquireFrameTx()
				w.frameTx = tx
				tx.passCount = 1
				w.resetComponentOutput(e)
				next := e.comps
				e.comps = orig
				w.recycleComps(next)
				w.newComponents = w.newComponents[:0]
				tx.reset()
				w.frameTx = nil
			})
			if allocs != 0 {
				t.Fatalf("managed no-children reset allocated %v times/run, want 0", allocs)
			}
			for _, c := range comps {
				w.unmanageComponent(e, c)
			}
			e.comps = nil
			w.spareComps = nil
		})
	})
}

func TestTruthIsolationResetViewIdxCrossFrameReuseAndLimits(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	owner := newView(func(*Cx) Element { return Div() })
	h := NewHeadless(owner, HeadlessOptions{Width: 120, Height: 80})
	defer h.Close()

	h.do(func() {
		w := h.w
		// Frame 1: promote resetViewIdx with linearLimit+2 views, then reset tx.
		tx := w.acquireFrameTx()
		frame1Views := make([]*viewEntry, resetViewLinearLimit+2)
		for i := range frame1Views {
			v := newView(func(*Cx) Element { return Div() })
			ve := &viewEntry{view: v, committed: true}
			frame1Views[i] = ve
			tx.recordResetViewComps(ve, nil, nil)
		}
		if !tx.resetViewIndexed || tx.resetViewIdx == nil {
			t.Fatal("frame 1 failed to promote resetViewIdx")
		}
		tx.reset()
		if tx.resetViewIndexed {
			t.Fatal("reset() did not clear resetViewIndexed")
		}
		if tx.resetViewIdx == nil || len(tx.resetViewIdx) != 0 {
			t.Fatalf("expected non-nil cleared resetViewIdx after reset, got %v", tx.resetViewIdx)
		}

		// Frame 2a: reset only 2 views (below limit) with reused non-nil empty map.
		w.frameTx = tx
		tx.passCount = 1
		v1 := newView(func(*Cx) Element { return Div() })
		e1 := &viewEntry{view: v1, committed: true}
		v2 := newView(func(*Cx) Element { return Div() })
		e2 := &viewEntry{view: v2, committed: true}
		w.views[v1], w.views[v2] = e1, e2
		comp := &txTestComp{label: "kept", useKey: true}
		e1.comps = map[Element]builtComponent{comp: {output: 10}}
		e2.comps = map[Element]builtComponent{&txTestComp{label: "other"}: {output: 11}}
		if w.keyed == nil {
			w.keyed = make(map[keyedKey]*keyedEntry)
		}
		kk := keyedKey{view: v1, id: "k1"}
		w.keyed[kk] = &keyedEntry{val: new(int), uses: 1}
		if w.keyedUses == nil {
			w.keyedUses = make(map[keyedOwner]map[keyedKey]struct{})
		}
		w.keyedUses[keyedOwner{v1, comp}] = map[keyedKey]struct{}{kk: {}}

		w.resetComponentOutput(e1)
		w.resetComponentOutput(e2)
		if !tx.isResetView(e1) || !tx.isResetView(e2) {
			t.Fatal("below-limit reset views missed lookup with reused resetViewIdx")
		}
		// Must short-circuit saveComp so rollback does not delete committed entry or keyedUses.
		w.recordCompWrite(e1, comp, builtComponent{}, false)
		if len(tx.compWriteOps) != 0 {
			t.Fatalf("saveComp failed to short-circuit reset view: ops=%d", len(tx.compWriteOps))
		}
		w.rollbackCandidateTruth(tx, nil)
		tx.reset()
		w.frameTx = nil

		if _, ok := e1.comps[comp]; !ok {
			t.Fatal("committed component deleted on rollback after reused resetViewIdx")
		}
		if len(w.keyedUses[keyedOwner{v1, comp}]) != 1 {
			t.Fatal("committed keyedUses lost on rollback after reused resetViewIdx")
		}
		delete(w.views, v1)
		delete(w.views, v2)

		// Frame 2b: exact 8 stays unindexed, 9 promotes and retains all 0..8 entries.
		tx = w.acquireFrameTx()
		exact := make([]*viewEntry, resetViewLinearLimit+1)
		for i := range resetViewLinearLimit {
			v := newView(func(*Cx) Element { return Div() })
			exact[i] = &viewEntry{view: v, committed: true}
			tx.recordResetViewComps(exact[i], nil, nil)
		}
		if tx.resetViewIndexed {
			t.Fatalf("resetViewIndexed promoted at exact limit %d", resetViewLinearLimit)
		}
		vLast := newView(func(*Cx) Element { return Div() })
		exact[resetViewLinearLimit] = &viewEntry{view: vLast, committed: true}
		tx.recordResetViewComps(exact[resetViewLinearLimit], nil, nil)
		if !tx.resetViewIndexed || len(tx.resetViewIdx) != len(exact) {
			t.Fatalf("resetViewIdx not promoted/backfilled at %d: indexed=%v len=%d",
				len(exact), tx.resetViewIndexed, len(tx.resetViewIdx))
		}
		for i, ve := range exact {
			if got := tx.resetViewEntryIdx(ve); got != i {
				t.Fatalf("entry %d index = %d after promotion", i, got)
			}
		}
		tx.reset()
	})
}

func TestTruthIsolationTwoPassMemoUnmanagedWrapperManagedGrandchild(t *testing.T) {
	modes := []struct {
		name        string
		resetCaches bool
	}{
		{"regularTwoPass", false},
		{"afterResetBuildCaches", true},
	}
	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
			var sharedVal Value[int]
			sharedVal.Set(1)
			memoKey := 1
			var sizerW float32 = 40
			var sharedSlot *int
			triggered := false

			shared := &txTestComp{label: "shared"}
			shared.onBuild = func(cx *Cx) {
				_ = sharedVal.Get(cx)
				s := KeyedState[int](cx, "sk")
				if !cx.w.verifying() && !cx.w.rechecking {
					*s++
					sharedSlot = s
				}
			}
			wrapper := &txTestComp{label: "wrapper", child: shared}

			var root View
			root = newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Child(
					Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width == 80 && !triggered {
							triggered = true
							cx.w.invalidate(root)
						}
					}),
					Memo(memoKey, func(cx *Cx) Element {
						return wrapper
					}),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 160, Height: 100})
			defer h.Close()

			var beforeSlot *int
			var beforeVal, beforeBuilds int
			h.do(func() {
				re := h.w.views[root]
				if _, ok := re.comps[wrapper]; !ok {
					t.Fatal("wrapper missing initially")
				}
				if _, ok := re.comps[shared]; !ok {
					t.Fatal("shared missing initially")
				}
				beforeSlot = sharedSlot
				beforeVal = *sharedSlot
				beforeBuilds = shared.builds
				if tc.resetCaches {
					h.w.resetBuildCaches()
				}
				sizerW = 80
				h.w.invalidate(root)
			})
			if !triggered {
				t.Fatal("expected 2-pass OnSizeChange to fire")
			}
			h.do(func() {
				re := h.w.views[root]
				if _, ok := re.comps[wrapper]; !ok {
					t.Fatal("unmanaged wrapper evicted during 2-pass Memo reuse")
				}
				if _, ok := re.comps[shared]; !ok {
					t.Fatal("managed grandchild evicted during 2-pass Memo reuse")
				}
				if !h.w.isManagedComponent(re, shared) {
					t.Fatal("managed grandchild lost managed status")
				}
				if !h.w.componentReadsValue(root, shared) {
					t.Fatal("managed grandchild lost Value subscription")
				}
				if sharedSlot != beforeSlot || *sharedSlot != beforeVal || shared.builds != beforeBuilds {
					t.Fatalf("managed grandchild KeyedState/builds disturbed: before=%p(%d,builds=%d) after=%p(%d,builds=%d)",
						beforeSlot, beforeVal, beforeBuilds, sharedSlot, *sharedSlot, shared.builds)
				}
			})
		})
	}
}

func TestTruthIsolationPass0ManagedPendingChildSurvivesPass1ViewReset(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "1")
	var hostVal Value[int]
	hostVal.Set(1)
	triggered := false

	oldStatic := &txTestComp{label: "oldStatic"}
	newStatic := &txTestComp{label: "newStatic"}
	hostComp := &txTestComp{label: "host"}
	var root View
	hostComp.onBuild = func(cx *Cx) {
		var sizerW float32 = 40
		if hostVal.Get(cx) == 2 {
			sizerW = 80
			hostComp.child = Div().ID("wrap").Column().Child(
				Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
					if sz.Width == 80 && !triggered {
						triggered = true
						cx.w.invalidate(root)
					}
				}),
				newStatic,
			)
		} else {
			hostComp.child = Div().ID("wrap").Column().Child(
				Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
					if sz.Width == 80 && !triggered {
						triggered = true
						cx.w.invalidate(root)
					}
				}),
				oldStatic,
			)
		}
	}
	root = newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(hostComp)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 160, Height: 100, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.do(func() {
		// Leave root clean in Pass 0 so hostComp rebuilds first and writes
		// newStatic into tx.pendingChildren before OnSizeChange invalidates root for Pass 1.
		hostVal.Set(2)
	})
	noErrors(t, h)
	if !triggered {
		t.Fatal("expected pass 1 view reset triggered by OnSizeChange")
	}
	h.do(func() {
		re := h.w.views[root]
		if _, ok := re.comps[newStatic]; !ok {
			t.Fatal("newStatic from Pass 0 pendingChildren lost on Pass 1 first view reset")
		}
		if _, ok := re.comps[oldStatic]; ok {
			t.Fatal("oldStatic lingered after hostComp switched output")
		}
	})
}

func TestTruthIsolationCopyManagedSubtreeBoundariesAndDoubleResetBuild(t *testing.T) {
	t.Run("parentOutputMismatchAndStackQueueGrowth", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		owner := newView(func(*Cx) Element { return Div() })
		h := NewHeadless(owner, HeadlessOptions{Width: 120, Height: 80})
		defer h.Close()

		h.do(func() {
			w := h.w
			e := w.views[owner]
			e.committed = true
			src := make(map[Element]builtComponent)
			srcChildren := make(map[uint64]map[Element]struct{})

			// 9 managed roots force stackBuf [8]uint64 growth past inline cap.
			mgRoots := make([]*txTestComp, 9)
			for i := range mgRoots {
				c := &txTestComp{label: "mg"}
				mgRoots[i] = c
				out := uint64(100 + i)
				src[c] = builtComponent{output: out}
				w.manageComponent(e, c)
				child := &txTestComp{label: "child"}
				src[child] = builtComponent{parentOutput: out, output: uint64(200 + i)}
				srcChildren[out] = map[Element]struct{}{child: {}}
			}
			// Stale edge pointing at a child whose parentOutput no longer matches must be skipped.
			staleChild := &txTestComp{label: "staleChild"}
			src[staleChild] = builtComponent{parentOutput: 999, output: 300}
			srcChildren[100][staleChild] = struct{}{}

			next, nextChildren := w.copyManagedSubtree(nil, e, src, srcChildren, false)
			if len(next) != 18 {
				t.Fatalf("expected 9 managed roots + 9 matching children, got %d", len(next))
			}
			if _, ok := next[staleChild]; ok {
				t.Fatal("child with mismatched parentOutput was copied into next")
			}
			if len(nextChildren) != 9 {
				t.Fatalf("expected 9 child edge groups, got %d", len(nextChildren))
			}
			for _, c := range mgRoots {
				w.unmanageComponent(e, c)
			}
			w.newComponents = w.newComponents[:0]
			w.recycleComps(next)
		})
	})

	t.Run("doubleResetDropsTempUnmanagedWithBuild", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		owner := newView(func(*Cx) Element { return Div() })
		h := NewHeadless(owner, HeadlessOptions{Width: 120, Height: 80})
		defer h.Close()

		h.do(func() {
			w := h.w
			e := w.views[owner]
			e.committed = true
			origMg := &txTestComp{label: "origMg"}
			origMgBuild := &viewBuildCache{}
			tempStatic := &txTestComp{label: "tempStatic"}
			tempStaticBuild := &viewBuildCache{}
			e.comps = map[Element]builtComponent{origMg: {output: 10, build: origMgBuild}}
			w.manageComponent(e, origMg)

			tx := w.acquireFrameTx()
			w.frameTx = tx
			tx.passCount = 1
			w.resetComponentOutput(e)
			e.comps[tempStatic] = builtComponent{output: 20, build: tempStaticBuild}
			if w.keyed == nil {
				w.keyed = make(map[keyedKey]*keyedEntry)
			}
			kk := keyedKey{view: owner, id: "root/tempStatic"}
			w.keyed[kk] = &keyedEntry{val: new(int), uses: 1}
			if w.keyedUses == nil {
				w.keyedUses = make(map[keyedOwner]map[keyedKey]struct{})
			}
			w.keyedUses[keyedOwner{owner, tempStatic}] = map[keyedKey]struct{}{kk: {}}

			tx.passCount = 2
			w.resetComponentOutput(e)
			if !tempStaticBuild.stale {
				t.Fatal("double reset did not stale dropped unmanaged tempStatic build")
			}
			if len(w.keyedUses[keyedOwner{owner, tempStatic}]) != 0 {
				t.Fatal("double reset did not release tempStatic keyedUses")
			}
			if origMgBuild.stale {
				t.Fatal("double reset staled surviving origMg build")
			}
			w.rollbackCandidateTruth(tx, nil)
			w.frameTx = nil
			tx.reset()
			w.unmanageComponent(e, origMg)
			e.comps = nil
		})
	})
}

func TestTruthIsolationRetiredPendingChildCursorDecoupled(t *testing.T) {
	cases := []struct {
		name               string
		addUnrelatedRetire bool
	}{
		{"noExtraRetire", false},
		{"withUnrelatedRetire", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
			owner := newView(func(*Cx) Element { return Div() })
			h := NewHeadless(owner, HeadlessOptions{Width: 120, Height: 80})
			defer h.Close()

			h.do(func() {
				w := h.w
				e := w.views[owner]
				e.committed = true
				tx := w.acquireFrameTx()
				w.frameTx = tx
				defer func() {
					w.frameTx = nil
					tx.reset()
				}()

				mgRoot := &txTestComp{label: "mgRoot"}
				mid := &txTestComp{label: "mid"}
				leaf := &txTestComp{label: "leaf"}
				e.comps = map[Element]builtComponent{
					mgRoot: {output: 50},
					mid:    {parentOutput: 10, output: 20},
					leaf:   {parentOutput: 20, output: 30},
				}
				w.manageComponent(e, mgRoot)
				w.addComponentChildEdge(e, 10, mid)

				// Expand initial retirement (10 -> 20).
				tx.noteRetiredOutput(e, 10)
				if !tx.isRetiredOutput(w, e, 20) {
					t.Fatal("expected initial transitive retirement for output 20")
				}

				// Append a late pending child under already-expanded output 20, then
				// run copyManagedSubtree so pendingChildIdx advances without checking retirements.
				tx.notePendingChild(e, 20, leaf)
				next, _ := w.copyManagedSubtree(tx, e, e.comps, w.componentChildren[e], true)
				w.recycleComps(next)
				if tc.addUnrelatedRetire {
					tx.noteRetiredOutput(e, 999)
				}

				if !tx.isRetiredOutput(w, e, 30) {
					t.Fatal("late pendingChild output 30 missed retirement propagation after copyManagedSubtree")
				}
				if tx.retiredPendingChildIdx != len(tx.pendingChildren) {
					t.Fatalf("retiredPendingChildIdx = %d, want %d", tx.retiredPendingChildIdx, len(tx.pendingChildren))
				}
				w.unmanageComponent(e, mgRoot)
				w.newComponents = w.newComponents[:0]
				e.comps = nil
				delete(w.componentChildren, e)
			})
		})
	}
}

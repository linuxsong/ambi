//go:build !ambi_dev && !race

package core

import (
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func fdRequireZeroAllocs(t *testing.T, name string, fn func()) {
	t.Helper()
	fn() // warm caches and lazily grown scratch buffers
	if allocs := testing.AllocsPerRun(200, fn); allocs != 0 {
		t.Fatalf("%s allocs/op = %v, want 0", name, allocs)
	}
}

func TestFocusDelegateResolveAndPointerZeroAllocs(t *testing.T) {
	hostRef, midRef, leafRef, deadRef, disabledRef, disabledHost := NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	enabledChild := NewRef()
	neverBound := NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Column(
			fdBox(hostRef, 60, 30).FocusDelegate(midRef).Child(
				fdBox(midRef, 50, 20).FocusDelegate(leafRef).Child(fdBox(leafRef, 20, 10).Focusable(true))),
			fdBox(deadRef, 20, 10).FocusDelegate(neverBound),
			fdBox(disabledHost, 60, 30).FocusDelegate(enabledChild).Children(
				fdBox(disabledRef, 20, 10).Disabled(true),
				fdBox(enabledChild, 20, 10).Focusable(true)),
		),
	})
	tree := hc.liveTree()
	host := tree.arena.resolve(hostRef.NodeID())
	dead := tree.arena.resolve(deadRef.NodeID())
	router := hc.win.input
	chain := []NodeID{tree.rootNode().id, hostRef.NodeID()}
	disabledPt := tree.arena.resolve(disabledRef.NodeID()).bounds.Center()
	if got := router.findDisabledHitDelegate(disabledPt); got != enabledChild.NodeID() {
		t.Fatalf("findDisabledHitDelegate = %d, want enabled child %d", got, enabledChild.NodeID())
	}

	fdRequireZeroAllocs(t, "multi-hop resolve", func() { _ = resolveFocusTarget(tree, host, nil) })
	fdRequireZeroAllocs(t, "failed resolve", func() { _ = resolveFocusTarget(tree, dead, nil) })
	fdRequireZeroAllocs(t, "unblocked resolve", func() { _ = resolveFocusTargetUnblockedByModal(tree, host, nil) })
	fdRequireZeroAllocs(t, "trigger owner", func() { _, _ = resolveTriggerRovingOwner(tree, host, nil) })
	fdRequireZeroAllocs(t, "findFocusableTarget", func() { _ = router.findFocusableTarget(chain) })
	fdRequireZeroAllocs(t, "findDisabledHitDelegate", func() { _ = router.findDisabledHitDelegate(disabledPt) })
}

func TestFocusDelegateIMEPrecheckZeroAllocs(t *testing.T) {
	hRef, aRef, h2Ref, bRef := NewRef(), NewRef(), NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Column(
			fdBox(hRef, 60, 30).FocusDelegate(aRef).Child(fdBox(aRef, 20, 10).Focusable(true)),
			fdBox(h2Ref, 60, 30).FocusDelegate(bRef).Child(fdBox(bRef, 20, 10).Focusable(true)),
		),
	})
	hc.win.requestFocusRef(aRef)
	hc.Settle()
	w, a := hc.win, aRef.NodeID()
	p := w.pipeline
	defer func() { w.focus.pending = pendingFocusIntent{} }()

	for _, open := range []bool{false, true} {
		if open {
			p.handleIndex.openFrame()
			p.handleIndex.cur.refs = map[*Ref]NodeID{hRef: hRef.NodeID(), aRef: a, h2Ref: h2Ref.NodeID(), bRef: bRef.NodeID()}
		}
		for i, intent := range []pendingFocusIntent{
			{kind: focusIntentNode, nodeID: hRef.NodeID()},
			{kind: focusIntentRef, ref: hRef},
			{kind: focusIntentNode, nodeID: h2Ref.NodeID()},
			{kind: focusIntentRef, ref: h2Ref},
			{kind: focusIntentNode, nodeID: a},
			{kind: focusIntentRef, ref: aRef},
		} {
			w.focus.pending = intent
			fdRequireZeroAllocs(t, fmt.Sprintf("hasPendingFocusLeaving open=%v #%d", open, i), func() { _ = w.hasPendingFocusLeaving(a) })
		}
		p.handleIndex.resetLayers()
		p.handleIndex.closeFrame()
	}
}

func TestFocusDelegateWillLeaveAndSnapshotZeroAllocs(t *testing.T) {
	for _, stops := range []int{17, 33} {
		t.Run(fmt.Sprintf("%d_stops", stops), func(t *testing.T) {
			refs := make([]*Ref, stops)
			items := make([]Element, stops)
			for i := range items {
				refs[i] = NewRef()
				items[i] = fdBox(refs[i], 20, 10).Focusable(true)
			}
			hRef := NewRef()
			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Width: 400, Height: 800,
				Root: Column(append([]Element{
					fdBox(hRef, 60, 30).FocusDelegate(refs[0]).Child(fdBox(nil, 5, 5)),
				}, items...)...),
			})
			w, tree := hc.win, hc.liveTree()
			root := tree.rootNode()
			w.requestFocusRef(refs[1])
			hc.Settle()
			fdExpectFocus(t, hc, refs[1], "precondition")

			// Healthy focus with a delegate intent that fails: full dry-run path.
			w.focus.pending = pendingFocusIntent{kind: focusIntentNode, nodeID: hRef.NodeID()}
			fdRequireZeroAllocs(t, "willLeave healthy", func() { _ = w.willLeaveFocusedNode(tree, root) })
			w.focus.pending = pendingFocusIntent{}

			// Invalid focused node: O(1) short circuit.
			n := tree.arena.resolve(refs[1].NodeID())
			n.flags |= flagDisabled
			w.focus.pending = pendingFocusIntent{kind: focusIntentNode, nodeID: refs[1].NodeID()}
			fdRequireZeroAllocs(t, "willLeave invalid focus", func() {
				if !w.willLeaveFocusedNode(tree, root) {
					panic("invalid focused node must leave")
				}
			})
			n.flags &^= flagDisabled
			w.focus.pending = pendingFocusIntent{}

			var snap preFrameFocusSnapshot
			fillPreFrameFocusSnapshot(w, tree, &snap)
			fdRequireZeroAllocs(t, "fillPreFrameFocusSnapshot", func() { fillPreFrameFocusSnapshot(w, tree, &snap) })
		})
	}
}

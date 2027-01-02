package core

import (
	"errors"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
)

// fdBox returns a fixed-size container; callers add Focusable/FocusDelegate.
func fdBox(ref *Ref, w, h float32) *DivElement {
	el := Div().Style(NewStyle().Width(w).Height(h).Build())
	if ref != nil {
		el = el.Ref(ref)
	}
	return el
}

func fdLiveNode(hc *headlessCore, ref *Ref) *RenderNode {
	return hc.liveTree().arena.resolve(ref.NodeID())
}

func fdExpectFocus(t *testing.T, hc *headlessCore, want *Ref, label string) {
	t.Helper()
	if got := hc.win.focus.nodeID; got != want.NodeID() || !got.Valid() {
		t.Fatalf("%s: focused = %d, want %d", label, got, want.NodeID())
	}
}

func fdHasError(hc *headlessCore) bool {
	for _, err := range hc.Errors() {
		if errors.Is(err, errInvalidFocusTarget) {
			return true
		}
	}
	return false
}

func TestFocusDelegateAPIAndReconcile(t *testing.T) {
	t.Parallel()

	var nilDiv *DivElement
	if nilDiv.FocusDelegate(NewRef()) != nil {
		t.Fatal("nil receiver must return nil")
	}
	ref, other := NewRef(), NewRef()
	d := Div()
	if d.FocusDelegate(nil) != d || d.interact != nil {
		t.Fatal("clearing an unset delegate must not allocate interact")
	}
	d.FocusDelegate(ref)
	if d.interact == nil || d.interact.focusDelegate != ref || d.interact.isEmpty() {
		t.Fatal("delegate alone must keep divInteract non-empty")
	}
	d.FocusDelegate(other)
	if d.interact.focusDelegate != other {
		t.Fatal("replacement failed")
	}
	d.OnClick(func(*Cx) {}).FocusDelegate(nil)
	if d.interact == nil || d.interact.focusDelegate != nil || d.interact.onClick == nil {
		t.Fatal("clearing delegate must preserve OnClick")
	}
	d2 := Div().FocusDelegate(ref).FocusDelegate(nil)
	if d2.interact != nil {
		t.Fatal("clearing the only interaction must prune interact")
	}

	show := NewState(true)
	hostRef, innerRef := NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			host := fdBox(hostRef, 100, 40)
			if show.Get(cx) {
				host = host.FocusDelegate(innerRef).OnClick(func(*Cx) {})
			}
			return host.Child(fdBox(innerRef, 50, 20).Focusable(true))
		}),
	})
	host := fdLiveNode(hc, hostRef)
	if host.cold == nil || host.cold.interact == nil || host.cold.interact.focusDelegate != innerRef {
		t.Fatal("reconcile must copy focusDelegate to interactCold")
	}
	if interactSemanticCapBits(host.cold.interact)&(1<<4) == 0 {
		t.Fatal("delegate must set capability bit 4")
	}
	assertNoVerifyErr(t, hc)
	show.Set(false)
	hc.Settle()
	host = fdLiveNode(hc, hostRef)
	if host.cold != nil && host.cold.interact != nil {
		t.Fatal("removing all interaction config must clear interactCold")
	}
	show.Set(true)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	if nodeFocusDelegate(fdLiveNode(hc, hostRef)) != innerRef || nodeFocusDelegate(nil) != nil {
		t.Fatal("nodeFocusDelegate mismatch")
	}
}

func TestFocusDelegateTraceRules(t *testing.T) {
	t.Parallel()

	hostRef, midRef, leafRef, siblingRef := NewRef(), NewRef(), NewRef(), NewRef()
	selfHostRef, unboundHostRef, ancRef, sibHostRef := NewRef(), NewRef(), NewRef(), NewRef()
	ancChildRef := NewRef()
	focusableHostRef, focusableHostInnerRef := NewRef(), NewRef()
	disabledTargetHost, disabledTarget := NewRef(), NewRef()
	hiddenTargetHost, hiddenTarget := NewRef(), NewRef()
	excludedTargetHost, excludedTarget := NewRef(), NewRef()
	disabledHost, disabledHostInner := NewRef(), NewRef()
	hiddenHost, hiddenHostInner := NewRef(), NewRef()
	foreignRef, unboundTarget := NewRef(), NewRef()
	// The foreign window binds foreignRef in its own tree only.
	_ = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{Root: fdBox(foreignRef, 10, 10).Focusable(true)})
	crossHostRef, crossLayerHostRef, overlayItemRef := NewRef(), NewRef(), NewRef()
	modalItemRef := NewRef()
	modalOpen := NewState(false)

	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			var modal Element
			if modalOpen.Get(cx) {
				modal = Overlay(OverlaySpec{
					Position: &Point{X: 200, Y: 10},
					Modal:    true,
					Content: func(*Cx) Element {
						return fdBox(modalItemRef, 20, 20).Focusable(true)
					},
				})
			}
			return Column(
				// multi-hop chain
				fdBox(hostRef, 60, 30).FocusDelegate(midRef).Child(
					fdBox(midRef, 50, 20).FocusDelegate(leafRef).Child(fdBox(leafRef, 20, 10).Focusable(true))),
				// self first: focusable host wins over delegate
				fdBox(focusableHostRef, 60, 30).Focusable(true).FocusDelegate(focusableHostInnerRef).Child(
					fdBox(focusableHostInnerRef, 20, 10).Focusable(true)),
				// unbound ref
				fdBox(unboundHostRef, 60, 30).FocusDelegate(unboundTarget),
				// self reference
				fdBox(selfHostRef, 60, 30).FocusDelegate(selfHostRef),
				// sibling target is not a descendant
				Row(fdBox(sibHostRef, 30, 30).FocusDelegate(siblingRef), fdBox(siblingRef, 30, 30).Focusable(true)),
				// ancestor target
				fdBox(ancRef, 60, 30).Focusable(true).Child(fdBox(ancChildRef, 20, 10).FocusDelegate(ancRef)),
				// target disabled / hidden / excluded
				fdBox(disabledTargetHost, 60, 30).FocusDelegate(disabledTarget).Child(fdBox(disabledTarget, 20, 10).Focusable(true).Disabled(true)),
				fdBox(hiddenTargetHost, 60, 30).FocusDelegate(hiddenTarget).Child(
					fdBox(hiddenTarget, 20, 10).Focusable(true).Style(NewStyle().Width(20).Height(10).Hidden(true).Build())),
				fdBox(excludedTargetHost, 60, 30).FocusDelegate(excludedTarget).Child(fdBox(excludedTarget, 20, 10).Focusable(true).ExcludeFocus(true)),
				// host disabled / hidden
				fdBox(disabledHost, 60, 30).Disabled(true).FocusDelegate(disabledHostInner).Child(fdBox(disabledHostInner, 20, 10).Focusable(true)),
				fdBox(hiddenHost, 60, 30).Style(NewStyle().Width(60).Height(30).Hidden(true).Build()).FocusDelegate(hiddenHostInner).Child(
					fdBox(hiddenHostInner, 20, 10).Focusable(true)),
				// delegate to another window's ref
				fdBox(nil, 10, 10).Ref(crossHostRef).FocusDelegate(foreignRef),
				// delegate into an overlay layer
				fdBox(crossLayerHostRef, 10, 10).FocusDelegate(overlayItemRef),
				Overlay(OverlaySpec{
					Position: &Point{X: 250, Y: 150},
					Content:  func(*Cx) Element { return fdBox(overlayItemRef, 20, 20).Focusable(true) },
				}),
				modal,
			)
		}),
	})
	tree := hc.liveTree()
	node := func(r *Ref) *RenderNode { return tree.arena.resolve(r.NodeID()) }
	check := func(name string, host *Ref, checkModal bool, wantFocusable, wantTerminal *Ref) {
		t.Helper()
		tr := traceFocusDelegate(tree, node(host), nil, checkModal)
		var gotF, gotT NodeID
		if tr.focusable != nil {
			gotF = tr.focusable.id
		}
		if tr.terminal != nil {
			gotT = tr.terminal.id
		}
		var wf, wt NodeID
		if wantFocusable != nil {
			wf = wantFocusable.NodeID()
		}
		if wantTerminal != nil {
			wt = wantTerminal.NodeID()
		}
		if gotF != wf || gotT != wt {
			t.Fatalf("%s: focusable/terminal = %d/%d, want %d/%d", name, gotF, gotT, wf, wt)
		}
	}

	check("multi-hop", hostRef, true, leafRef, leafRef)
	check("self first", focusableHostRef, true, focusableHostRef, focusableHostRef)
	check("unbound", unboundHostRef, true, nil, unboundHostRef)
	check("self ref", selfHostRef, true, nil, selfHostRef)
	check("sibling", sibHostRef, true, nil, sibHostRef)
	check("ancestor", ancChildRef, true, nil, ancChildRef)
	check("target disabled", disabledTargetHost, true, nil, disabledTarget)
	check("target hidden", hiddenTargetHost, true, nil, hiddenTarget)
	check("target excluded", excludedTargetHost, true, nil, excludedTarget)
	check("host disabled", disabledHost, true, nil, disabledHostInner)
	check("host hidden", hiddenHost, true, nil, hiddenHostInner)
	check("foreign window ref", crossHostRef, true, nil, crossHostRef)
	check("cross layer", crossLayerHostRef, true, nil, crossLayerHostRef)

	if got := resolveFocusTarget(tree, node(hostRef), nil); got != node(leafRef) {
		t.Fatal("resolveFocusTarget mismatch")
	}
	if got := resolveFocusTargetUnblockedByModal(tree, node(hostRef), nil); got != node(leafRef) {
		t.Fatal("resolveFocusTargetUnblockedByModal mismatch")
	}
	if tr := traceFocusDelegate(nil, node(hostRef), nil, true); tr.terminal != nil || tr.focusable != nil {
		t.Fatal("nil tree must yield empty trace")
	}
	if tr := traceFocusDelegate(tree, nil, nil, true); tr.terminal != nil {
		t.Fatal("nil node must yield empty trace")
	}

	// A chain that starts on a dead node yields nothing.
	dead := tree.arena.alloc()
	dead.flags |= flagDead
	if tr := traceFocusDelegate(tree, dead, nil, true); tr.terminal != nil {
		t.Fatal("dead node must yield empty trace")
	}

	// Modal blocking: checkModal=true fails, checkModal=false still resolves.
	modalOpen.Set(true)
	hc.Settle()
	tree = hc.liveTree()
	check("modal blocked", hostRef, true, nil, leafRef)
	check("modal unblocked policy", hostRef, false, leafRef, leafRef)
	assertNoVerifyErr(t, hc)
}

func TestFocusDelegateProgrammaticFocus(t *testing.T) {
	t.Parallel()

	hostRef, innerRef, otherRef, deadHostRef := NewRef(), NewRef(), NewRef(), NewRef()
	lateRef, lateHost, neverBound := NewRef(), NewRef(), NewRef()
	showLate := NewState(false)
	clickRef := NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			var late Element
			if showLate.Get(cx) {
				late = fdBox(lateRef, 20, 10).Focusable(true)
			}
			return Column(
				fdBox(hostRef, 80, 30).FocusDelegate(innerRef).Child(fdBox(innerRef, 20, 10).Focusable(true)),
				fdBox(otherRef, 20, 10).Focusable(true),
				fdBox(deadHostRef, 20, 10).FocusDelegate(neverBound),
				fdBox(nil, 80, 30).Ref(clickRef).OnClick(func(cx *Cx) {
					showLate.Set(true)
					lateHost.Focus(cx)
				}),
				fdBox(lateHost, 80, 30).FocusDelegate(lateRef).Child(late),
			)
		}),
	})

	// Ref.Focus path.
	hc.win.requestFocusRef(hostRef)
	hc.Settle()
	fdExpectFocus(t, hc, innerRef, "requestFocusRef")
	if !hc.win.focus.focusVisible {
		t.Fatal("programmatic delegated focus must be visible")
	}
	// Cx.Focus path (node intent).
	hc.win.requestFocusNode(otherRef.NodeID())
	hc.Settle()
	fdExpectFocus(t, hc, otherRef, "requestFocusNode other")
	hc.win.requestFocusNode(hostRef.NodeID())
	hc.Settle()
	fdExpectFocus(t, hc, innerRef, "requestFocusNode host")

	// Failure keeps current focus and reports errInvalidFocusTarget.
	hc.win.requestFocusNode(otherRef.NodeID())
	hc.Settle()
	hc.win.requestFocusRef(deadHostRef)
	hc.Settle()
	fdExpectFocus(t, hc, otherRef, "failed delegation keeps focus")
	if !fdHasError(hc) {
		t.Fatal("failed delegation must report errInvalidFocusTarget")
	}
	hc.win.requestFocusNode(deadHostRef.NodeID())
	hc.Settle()
	fdExpectFocus(t, hc, otherRef, "failed node delegation keeps focus")

	// Tab order is untouched: hosts never become stops.
	order := hc.FocusOrder()
	if len(order) != 2 || order[0] != uint64(innerRef.NodeID()) || order[1] != uint64(otherRef.NodeID()) {
		t.Fatalf("tab order = %v, want [inner other]", order)
	}

	// Same-frame mount through Ref.Focus inside an event handler.
	sendMouseClickNode(t, hc, clickRef)
	fdExpectFocus(t, hc, lateRef, "same-frame mounted delegate")
	assertNoVerifyErr(t, hc)
}

func TestFocusDelegateHotStructSizes(t *testing.T) {
	t.Parallel()
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	// overlayFocusEntry stores only the live/snapshot roving group, not a host.
	for _, tc := range []struct {
		name      string
		got, want uintptr
	}{
		{"RenderNode", unsafe.Sizeof(RenderNode{}), 168},
		{"DivElement", unsafe.Sizeof(DivElement{}), 144},
		{"semNode", unsafe.Sizeof(semNode{}), 200},
		{"divInteract", unsafe.Sizeof(divInteract{}), 168},
		{"interactCold", unsafe.Sizeof(interactCold{}), 272},
		{"Cx", unsafe.Sizeof(Cx{}), 144},
		{"nodeCold", unsafe.Sizeof(nodeCold{}), 416},
		{"overlayFocusEntry", unsafe.Sizeof(overlayFocusEntry{}), 48},
	} {
		if tc.got != tc.want {
			t.Errorf("sizeof(%s) = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}

// fdOverlayFixture builds a delegate host H (non-focusable) whose target T lives
// in a RovingGroup together with T2. nested=true puts the group inside H
// (H -> group -> T); nested=false puts H inside the group (group -> H -> T).
type fdOverlayFixture struct {
	open, showH, showT, disableT, hideH, delegate, swapTrigger, modal, dropTrigger *State[bool]
	rebindTrigger                                                                  *State[bool]
	hRef, tRef, t2Ref, altRef, itemRef                                             *Ref
	hc                                                                             *headlessCore
}

func newFDOverlayFixture(t *testing.T, nested bool) *fdOverlayFixture {
	t.Helper()
	f := &fdOverlayFixture{
		open: NewState(false), showH: NewState(true), showT: NewState(true), disableT: NewState(false),
		hideH: NewState(false), delegate: NewState(true), swapTrigger: NewState(false), modal: NewState(false), dropTrigger: NewState(false),
		rebindTrigger: NewState(false),
		hRef:          NewRef(), tRef: NewRef(), t2Ref: NewRef(), altRef: NewRef(), itemRef: NewRef(),
	}
	deadAltTarget := NewRef()
	f.hc = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			var tEl Element
			if f.showT.Get(cx) {
				tEl = fdBox(f.tRef, 60, 24).Focusable(true).Disabled(f.disableT.Get(cx))
			}
			t2 := fdBox(f.t2Ref, 60, 24).Focusable(true)
			h := fdBox(nil, 140, 60).Style(NewStyle().Width(140).Height(60).Hidden(f.hideH.Get(cx)).Build())
			if !f.rebindTrigger.Get(cx) {
				h = h.Ref(f.hRef)
			}
			if f.delegate.Get(cx) {
				h = h.FocusDelegate(f.tRef)
			}
			var body Element
			if nested {
				body = h.Child(RovingGroup(RovingOptions{}, Column(tEl, t2)))
			} else {
				body = RovingGroup(RovingOptions{}, Column(h.Child(tEl), t2))
			}
			if !f.showH.Get(cx) {
				if nested {
					body = nil
				} else {
					body = RovingGroup(RovingOptions{}, Column(t2))
				}
			}
			var ov Element
			if f.open.Get(cx) {
				trig := f.hRef
				if f.swapTrigger.Get(cx) {
					trig = f.altRef
				}
				if f.dropTrigger.Get(cx) {
					trig = nil
				}
				ov = Overlay(OverlaySpec{
					Position:     &Point{X: 220, Y: 100},
					TriggerRef:   trig,
					FocusOnOpen:  true,
					RestoreFocus: true,
					Modal:        f.modal.Get(cx),
					Content: func(*Cx) Element {
						return fdBox(f.itemRef, 40, 20).Focusable(true)
					},
				})
			}
			alt := fdBox(f.altRef, 30, 20).Focusable(true)
			var reboundHost Element
			if f.rebindTrigger.Get(cx) {
				reboundHost = fdBox(f.hRef, 30, 20).FocusDelegate(deadAltTarget)
			}
			return Column(body, alt, reboundHost, ov)
		}),
	})
	t.Cleanup(func() { assertNoVerifyErr(t, f.hc) })
	return f
}

func (f *fdOverlayFixture) node(r *Ref) *RenderNode { return f.hc.liveTree().arena.resolve(r.NodeID()) }

func (f *fdOverlayFixture) groupID() NodeID {
	return rovingTabOwner(f.node(f.t2Ref)).id
}

func (f *fdOverlayFixture) triggerGroup(t *testing.T) NodeID {
	t.Helper()
	if len(f.hc.win.focus.overlayStack) != 1 {
		t.Fatalf("overlayStack len = %d, want 1", len(f.hc.win.focus.overlayStack))
	}
	return f.hc.win.focus.overlayStack[0].triggerRovingGroup
}

// focusAndOpen focuses T through the delegate host and opens the overlay.
func (f *fdOverlayFixture) focusAndOpen(t *testing.T) {
	t.Helper()
	f.hc.win.requestFocusRef(f.hRef)
	f.hc.Settle()
	fdExpectFocus(t, f.hc, f.tRef, "delegated focus before open")
	f.open.Set(true)
	f.hc.Settle()
	fdExpectFocus(t, f.hc, f.itemRef, "FocusOnOpen")
}

func (f *fdOverlayFixture) closeAndExpect(t *testing.T, want *Ref, label string) {
	t.Helper()
	f.open.Set(false)
	f.hc.Settle()
	assertNoVerifyErr(t, f.hc)
	fdExpectFocus(t, f.hc, want, label)
}

func TestFocusDelegateOverlayRestoreTrigger(t *testing.T) {
	t.Parallel()
	for _, nested := range []bool{true, false} {
		t.Run(map[bool]string{true: "nested", false: "flat"}[nested], func(t *testing.T) {
			t.Parallel()
			f := newFDOverlayFixture(t, nested)
			f.focusAndOpen(t)
			if got, want := f.triggerGroup(t), f.groupID(); got != want {
				t.Fatalf("triggerRovingGroup = %d, want %d", got, want)
			}
			// Second frame must keep the captured group.
			f.hc.Frame()
			if got, want := f.triggerGroup(t), f.groupID(); got != want {
				t.Fatalf("triggerRovingGroup after frame = %d, want %d", got, want)
			}
			f.closeAndExpect(t, f.tRef, "restore to delegated target")
			if !f.hc.win.focus.focusVisible {
				t.Fatal("restored focus must reuse visible state")
			}

			// Invisible focus before opening must restore as invisible even though
			// the overlay item itself was focused visibly.
			f.hc.win.setPendingFocus(pendingFocusIntent{kind: focusIntentRef, ref: f.hRef})
			f.hc.Settle()
			fdExpectFocus(t, f.hc, f.tRef, "invisible delegated focus before open")
			if f.hc.win.focus.focusVisible {
				t.Fatal("precondition: focus before open must be invisible")
			}
			f.hc.win.focus.lastInputKeyboard = true
			f.open.Set(true)
			f.hc.Settle()
			fdExpectFocus(t, f.hc, f.itemRef, "FocusOnOpen after invisible focus")
			if !f.hc.win.focus.focusVisible || f.hc.win.focus.overlayStack[0].returnVisible {
				t.Fatalf("open overlay visibility = %v, returnVisible = %v; want true, false",
					f.hc.win.focus.focusVisible, f.hc.win.focus.overlayStack[0].returnVisible)
			}
			f.closeAndExpect(t, f.tRef, "restore invisible delegated target")
			if f.hc.win.focus.focusVisible {
				t.Fatal("restored focus must reuse returnVisible=false")
			}
		})
	}
}

func TestFocusDelegateOverlayDelegatedTargetDisabled(t *testing.T) {
	t.Parallel()
	f := newFDOverlayFixture(t, true)
	f.focusAndOpen(t)
	f.disableT.Set(true)
	f.hc.Settle()
	f.closeAndExpect(t, f.t2Ref, "disabled target falls back to group stop")
}

func TestFocusDelegateOverlayHiddenHostStillCapturesGroup(t *testing.T) {
	t.Parallel()
	for _, sameFrameOpen := range []bool{false, true} {
		t.Run(map[bool]string{false: "later_frame", true: "same_frame_open"}[sameFrameOpen], func(t *testing.T) {
			t.Parallel()
			// Flat layout: hiding H leaves the roving group itself visible.
			f := newFDOverlayFixture(t, false)
			if sameFrameOpen {
				f.hc.win.requestFocusRef(f.hRef)
				f.hc.Settle()
				fdExpectFocus(t, f.hc, f.tRef, "precondition")
				f.hideH.Set(true)
				f.open.Set(true)
			} else {
				f.focusAndOpen(t)
				f.hideH.Set(true)
			}
			group := f.groupID()
			f.hc.Settle()
			if got := f.triggerGroup(t); got != group {
				t.Fatalf("hidden host must keep group: got %d want %d", got, group)
			}
			f.closeAndExpect(t, f.t2Ref, "hidden host falls back to group stop")
		})
	}
}

func TestFocusDelegateOverlayHostAndTargetUnmountedSameFrame(t *testing.T) {
	t.Parallel()
	f := newFDOverlayFixture(t, false)
	f.hc.win.requestFocusRef(f.hRef)
	f.hc.Settle()
	fdExpectFocus(t, f.hc, f.tRef, "precondition")
	group := f.groupID()
	f.showH.Set(false)
	f.open.Set(true)
	f.hc.Settle()
	fdExpectFocus(t, f.hc, f.itemRef, "FocusOnOpen")
	if got := f.triggerGroup(t); got != group {
		t.Fatalf("snapshot-captured group = %d, want %d", got, group)
	}
	f.closeAndExpect(t, f.t2Ref, "group fallback after host unmount")
}

func TestFocusDelegateOverlayPanicRetryDeadTriggerKeepsGroup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		useNode bool
		focused bool
	}{
		{name: "delegate_host_ref"},
		{name: "focused_ref", focused: true},
		{name: "delegate_host_node", useNode: true},
		{name: "focused_node", useNode: true, focused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			open, showH, shouldPanic := NewState(false), NewState(true), NewState(false)
			hRef, tRef, t2Ref, itemRef := NewRef(), NewRef(), NewRef(), NewRef()
			var triggerRef *Ref
			var triggerNode NodeID
			if !tc.useNode {
				triggerRef = hRef
				if tc.focused {
					triggerRef = tRef
				}
			}
			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Root: Func(func(cx *Cx) Element {
					var h, ov Element
					if showH.Get(cx) {
						h = fdBox(hRef, 140, 60).FocusDelegate(tRef).Child(fdBox(tRef, 60, 24).Focusable(true))
					}
					if open.Get(cx) {
						ov = Overlay(OverlaySpec{
							Position: &Point{X: 220, Y: 100}, TriggerRef: triggerRef, TriggerNode: triggerNode,
							FocusOnOpen: true, RestoreFocus: true,
							Content: func(*Cx) Element { return fdBox(itemRef, 40, 20).Focusable(true) },
						})
					}
					return Column(
						RovingGroup(RovingOptions{}, Column(h, fdBox(t2Ref, 60, 24).Focusable(true))),
						fdBox(nil, 20, 20).Paint(PaintBindings{Background: NewComputed(func(rc ReadContext) Color {
							if shouldPanic.Get(rc) {
								panic("focus delegate retry")
							}
							return RGB(0x222222)
						})}),
						ov,
					)
				}),
			})
			hc.win.requestFocusRef(hRef)
			hc.Settle()
			fdExpectFocus(t, hc, tRef, "precondition")
			hostID, targetID := hRef.NodeID(), tRef.NodeID()
			if tc.useNode {
				triggerNode = hostID
				if tc.focused {
					triggerNode = targetID
				}
			}
			group := rovingTabOwner(fdLiveNode(hc, t2Ref)).id

			showH.Set(false)
			shouldPanic.Set(true)
			func() {
				defer func() {
					if recover() == nil {
						t.Fatal("paint panic must abort the frame")
					}
				}()
				hc.Frame()
			}()
			tree := hc.liveTree()
			snap := &hc.win.focus.snap
			if !snap.hasSnapshot || snap.prevFocusedID != targetID || snap.prevFocusedRef != tRef ||
				len(snap.prevFocusedDelegates) != 1 || snap.prevFocusedDelegates[0] != (prevFocusDelegateHost{id: hostID, ref: hRef}) {
				t.Fatalf("panic frame must retain the snapshot: %+v", snap)
			}
			if tree.arena.resolve(hostID) != nil || tree.arena.resolve(targetID) != nil {
				t.Fatal("host and target must be dead before the retry clones the tree")
			}

			refTree := clonePreFrameTree(tree)
			refSnap := &refTree.verifyFocusInput.snap
			if refSnap.prevFocusedID != 0 || refSnap.prevFocusedRef != tRef ||
				len(refSnap.prevFocusedDelegates) != 1 || refSnap.prevFocusedDelegates[0] != (prevFocusDelegateHost{ref: hRef}) {
				t.Fatalf("cloned snapshot must map dead IDs to 0 and keep Refs: %+v", refSnap)
			}
			if got := captureOverlayTriggerRovingGroup(tree, triggerRef, triggerNode, nil, snap, nil); got != group {
				t.Fatalf("main captured group = %d, want %d", got, group)
			}
			wantRef := refTree.verifyMainToRef[group]
			if got := captureOverlayTriggerRovingGroup(refTree, triggerRef, triggerNode, nil, refSnap, nil); !wantRef.Valid() || got != wantRef {
				t.Fatalf("reference captured group = %d, want %d", got, wantRef)
			}
			if tc.useNode {
				// Detached snapshot copy or unknown dead ID must not fall back to a match.
				snapCopy := *refSnap
				if triggerNodeMatchesSnapshot(refTree, &snapCopy, triggerNode) {
					t.Fatal("detached snapshot copy must not consult refTree.verifyMainFocusInput")
				}
				if triggerNodeMatchesSnapshot(refTree, refSnap, NodeID(nodeSlotMask)) {
					t.Fatal("unrelated dead triggerNode must not match frozen main snapshot")
				}
			}

			shouldPanic.Set(false)
			open.Set(true)
			hc.Settle()
			assertNoVerifyErr(t, hc)
			fdExpectFocus(t, hc, itemRef, "FocusOnOpen on retry")
			if stack := hc.win.focus.overlayStack; len(stack) != 1 || stack[0].triggerRovingGroup != group {
				t.Fatalf("retry overlay stack = %+v, want group %d", stack, group)
			}
			open.Set(false)
			hc.Settle()
			assertNoVerifyErr(t, hc)
			fdExpectFocus(t, hc, t2Ref, "group fallback after retry")
		})
	}
}

func TestFocusDelegateOverlayDanglingDelegate(t *testing.T) {
	t.Parallel()
	t.Run("same_frame_open", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, true)
		f.hc.win.requestFocusRef(f.hRef)
		f.hc.Settle()
		f.showT.Set(false)
		f.open.Set(true)
		f.hc.Settle()
		if got := f.triggerGroup(t); got != 0 {
			t.Fatalf("dangling same-frame group = %d, want 0", got)
		}
		f.closeAndExpect(t, f.altRef, "dangling fallback")
	})
	t.Run("later_frame_clears_group", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, true)
		f.focusAndOpen(t)
		f.showT.Set(false)
		f.hc.Settle()
		if got := f.triggerGroup(t); got != 0 {
			t.Fatalf("dangling later-frame group = %d, want 0", got)
		}
		f.closeAndExpect(t, f.altRef, "dangling later fallback")
	})
	t.Run("stable_frame_rebind_outside_group_clears_group", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, true)
		f.focusAndOpen(t)
		h1ID := f.hRef.NodeID()
		f.showT.Set(false)
		f.rebindTrigger.Set(true)
		f.hc.Settle()
		if f.hRef.NodeID() == h1ID {
			t.Fatal("trigger Ref must rebind from H1 to H2")
		}
		if got := f.triggerGroup(t); got != 0 {
			t.Fatalf("rebound dangling group = %d, want 0", got)
		}
		f.closeAndExpect(t, f.altRef, "rebound trigger uses outside-group fallback")
	})
	t.Run("same_frame_open_rebind_outside_group_clears_group", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, false)
		f.hc.win.requestFocusRef(f.hRef)
		f.hc.Settle()
		fdExpectFocus(t, f.hc, f.tRef, "precondition")
		h1ID := f.hRef.NodeID()
		f.showH.Set(false)
		f.rebindTrigger.Set(true)
		f.open.Set(true)
		f.hc.Settle()
		if f.hRef.NodeID() == h1ID {
			t.Fatal("trigger Ref must rebind from H1 to H2")
		}
		if got := f.triggerGroup(t); got != 0 {
			t.Fatalf("same-frame rebound group = %d, want 0", got)
		}
		f.closeAndExpect(t, f.altRef, "same-frame rebound trigger uses outside-group fallback")
	})
	t.Run("control_delegate_removed_clears_group", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, true)
		f.focusAndOpen(t)
		f.delegate.Set(false)
		f.hc.Settle()
		if got := f.triggerGroup(t); got != 0 {
			t.Fatalf("group after delegate removal = %d, want 0", got)
		}
		assertNoVerifyErr(t, f.hc)
	})
	t.Run("control_delegate_removed_and_target_unmounted", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, true)
		f.focusAndOpen(t)
		f.delegate.Set(false)
		f.showT.Set(false)
		f.hc.Settle()
		if got := f.triggerGroup(t); got != 0 {
			t.Fatalf("group = %d, want 0", got)
		}
	})
	t.Run("control_spec_change_clears_group", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, true)
		f.focusAndOpen(t)
		f.showT.Set(false)
		f.swapTrigger.Set(true)
		f.hc.Settle()
		if got := f.triggerGroup(t); got != 0 {
			t.Fatalf("specChanged dangling group = %d, want 0", got)
		}
	})
	t.Run("spec_change_to_missing_clears_group", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, true)
		f.focusAndOpen(t)
		f.dropTrigger.Set(true)
		f.hc.Settle()
		if got := f.triggerGroup(t); got != 0 {
			t.Fatalf("missing replacement trigger group = %d, want 0", got)
		}
		f.closeAndExpect(t, f.tRef, "missing replacement trigger uses return focus")
	})
	t.Run("flat_target_unmount_keeps_live_host_group", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, false)
		f.focusAndOpen(t)
		group := f.groupID()
		f.showT.Set(false)
		f.hc.Settle()
		if got := f.triggerGroup(t); got != group {
			t.Fatalf("live host group after target unmount = %d, want %d", got, group)
		}
		f.closeAndExpect(t, f.t2Ref, "live host falls back to group neighbor")
	})
	t.Run("nested_target_unmount_with_outside_return_focus", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, true)
		f.hc.win.requestFocusRef(f.altRef)
		f.hc.Settle()
		f.open.Set(true)
		f.hc.Settle()
		fdExpectFocus(t, f.hc, f.itemRef, "FocusOnOpen")
		if got := f.triggerGroup(t); got != f.groupID() {
			t.Fatalf("initial group = %d, want %d", got, f.groupID())
		}
		f.showT.Set(false)
		f.hc.Settle()
		if got := f.triggerGroup(t); got != 0 {
			t.Fatalf("group after target unmount = %d, want 0", got)
		}
		f.closeAndExpect(t, f.altRef, "target unmount uses return focus")
	})
	t.Run("close_same_frame_delegate_removed_uses_return_focus", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, true)
		f.hc.win.requestFocusRef(f.altRef)
		f.hc.Settle()
		f.open.Set(true)
		f.hc.Settle()
		fdExpectFocus(t, f.hc, f.itemRef, "FocusOnOpen")
		f.delegate.Set(false)
		f.closeAndExpect(t, f.altRef, "same-frame delegate removal uses return focus")
	})
	t.Run("close_same_frame_rebind_outside_group_uses_return_focus", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, true)
		f.hc.win.requestFocusRef(f.altRef)
		f.hc.Settle()
		f.open.Set(true)
		f.hc.Settle()
		fdExpectFocus(t, f.hc, f.itemRef, "FocusOnOpen")
		h1ID := f.hRef.NodeID()
		altID := f.altRef.NodeID()
		f.rebindTrigger.Set(true)
		f.closeAndExpect(t, f.altRef, "same-frame outside-group rebind uses return focus")
		if f.hRef.NodeID() == h1ID {
			t.Fatal("trigger Ref must rebind from H1 to H2")
		}
		if f.altRef.NodeID() != altID {
			t.Fatalf("return-focus Ref changed ID across rebind: %d -> %d", altID, f.altRef.NodeID())
		}
	})
}

func TestFocusDelegateOverlayMovedOutHostWithDanglingDelegate(t *testing.T) {
	t.Parallel()
	open := NewState(false)
	inGroup := NewState(true)
	showTarget := NewState(true)
	gk := NewGlobalKey()
	hRef, tRef, t2Ref, t3Ref, altRef, itemRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			h := fdBox(hRef, 80, 40).GlobalKey(gk).FocusDelegate(tRef)
			var target Element = fdBox(nil, 40, 20).Key("t")
			if showTarget.Get(cx) {
				target = fdBox(tRef, 40, 20).Focusable(true).Key("t")
			}
			t2 := fdBox(t2Ref, 40, 20).Focusable(true).Key("t2")
			t3 := fdBox(t3Ref, 40, 20).Focusable(true).Key("t3")
			var groupChildren []Element
			if inGroup.Get(cx) {
				groupChildren = append(groupChildren, h)
			}
			groupChildren = append(groupChildren, target, t2, t3)
			group := RovingGroup(RovingOptions{}, Column(groupChildren...))
			var detached Element
			if !inGroup.Get(cx) {
				detached = h
			}
			alt := fdBox(altRef, 40, 20).Focusable(true)
			var ov Element
			if open.Get(cx) {
				ov = Overlay(OverlaySpec{
					Position: &Point{X: 220, Y: 80}, TriggerRef: hRef,
					FocusOnOpen: true, RestoreFocus: true,
					Content: func(*Cx) Element { return fdBox(itemRef, 40, 20).Focusable(true) },
				})
			}
			return Column(group, detached, alt, ov)
		}),
	})
	hc.win.requestFocusRef(altRef)
	hc.Settle()
	open.Set(true)
	hc.Settle()
	fdExpectFocus(t, hc, itemRef, "overlay focus")
	oldID := hRef.NodeID()
	oldGroupID := rovingTabOwner(hc.liveTree().arena.resolve(t2Ref.NodeID())).id
	oldGroupNode := hc.liveTree().arena.resolve(oldGroupID)
	if got := hc.win.focus.overlayStack[0].triggerRovingGroup; got != oldGroupID {
		t.Fatalf("initial trigger group = %d, want %d", got, oldGroupID)
	}
	inGroup.Set(false)
	showTarget.Set(false)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	if hRef.NodeID() != oldID {
		t.Fatalf("host ID changed across GlobalKey move: %d -> %d", oldID, hRef.NodeID())
	}
	if hc.liveTree().arena.resolve(oldGroupID) != oldGroupNode || !isActiveRovingGroup(hc.liveTree().arena.resolve(oldGroupID)) {
		t.Fatal("old group must stay active")
	}
	if got := hc.win.focus.overlayStack[0].triggerRovingGroup; got != 0 {
		t.Fatalf("moved-out dangling host kept stale group %d, want 0", got)
	}
	open.Set(false)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	fdExpectFocus(t, hc, altRef, "close after moving trigger out and removing target")
}

func TestFocusDelegateOverlayRebindDelegateToMissingOnClose(t *testing.T) {
	t.Parallel()
	open := NewState(false)
	missingDelegate := NewState(false)
	hRef, tRef, t2Ref, altRef, itemRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	neverBound := NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			h := fdBox(hRef, 80, 60).FocusDelegate(tRef)
			if missingDelegate.Get(cx) {
				h = h.FocusDelegate(neverBound)
			}
			body := h.Child(RovingGroup(RovingOptions{}, Column(
				fdBox(tRef, 40, 20).Focusable(true),
				fdBox(t2Ref, 40, 20).Focusable(true),
			)))
			alt := fdBox(altRef, 40, 20).Focusable(true)
			var ov Element
			if open.Get(cx) {
				ov = Overlay(OverlaySpec{
					Position: &Point{X: 220, Y: 80}, TriggerRef: hRef,
					FocusOnOpen: true, RestoreFocus: true,
					Content: func(*Cx) Element { return fdBox(itemRef, 40, 20).Focusable(true) },
				})
			}
			return Column(body, alt, ov)
		}),
	})
	hc.win.requestFocusRef(altRef)
	hc.Settle()
	open.Set(true)
	hc.Settle()
	fdExpectFocus(t, hc, itemRef, "overlay focus")
	group := rovingTabOwner(hc.liveTree().arena.resolve(t2Ref.NodeID())).id
	if got := hc.win.focus.overlayStack[0].triggerRovingGroup; got != group {
		t.Fatalf("initial trigger group = %d, want %d", got, group)
	}
	missingDelegate.Set(true)
	open.Set(false)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	fdExpectFocus(t, hc, altRef, "close after delegate rebind to missing target")
}

func TestFocusDelegateOverlaySelfTriggerRebind(t *testing.T) {
	t.Parallel()
	open := NewState(false)
	moveTriggerIntoOverlay := NewState(false)
	hRef, tRef, t2Ref, altRef, itemRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			h := fdBox(nil, 80, 40).FocusDelegate(tRef)
			if !moveTriggerIntoOverlay.Get(cx) {
				h = h.Ref(hRef)
			}
			body := RovingGroup(RovingOptions{}, Column(
				h,
				fdBox(tRef, 40, 20).Focusable(true),
				fdBox(t2Ref, 40, 20).Focusable(true),
			))
			alt := fdBox(altRef, 40, 20).Focusable(true)
			var ov Element
			if open.Get(cx) {
				item := fdBox(itemRef, 40, 20).Focusable(true)
				if moveTriggerIntoOverlay.Get(cx) {
					item = item.Ref(hRef)
				}
				ov = Overlay(OverlaySpec{
					Position: &Point{X: 220, Y: 80}, TriggerRef: hRef,
					FocusOnOpen: true, RestoreFocus: true,
					Content: func(*Cx) Element { return item },
				})
			}
			return Column(body, alt, ov)
		}),
	})
	hc.win.requestFocusRef(altRef)
	hc.Settle()
	open.Set(true)
	hc.Settle()
	fdExpectFocus(t, hc, itemRef, "overlay focus")
	group := rovingTabOwner(hc.liveTree().arena.resolve(t2Ref.NodeID())).id
	if got := hc.win.focus.overlayStack[0].triggerRovingGroup; got != group {
		t.Fatalf("initial trigger group = %d, want %d", got, group)
	}
	moveTriggerIntoOverlay.Set(true)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	if got := hc.win.focus.overlayStack[0].triggerRovingGroup; got != 0 {
		t.Fatalf("self-descendant trigger kept stale group %d, want 0", got)
	}
	open.Set(false)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	fdExpectFocus(t, hc, altRef, "close after self-trigger rebind")
}

func TestFocusDelegateModalRestoreChain(t *testing.T) {
	t.Parallel()

	t.Run("zero_delegate_main_layer", func(t *testing.T) {
		t.Parallel()
		open := NewState(false)
		aRef, itemRef := NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if open.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position: &Point{X: 200, Y: 10}, Modal: true, FocusOnOpen: true, RestoreFocus: true,
						Content: func(*Cx) Element { return fdBox(itemRef, 20, 20).Focusable(true) },
					})
				}
				return Column(fdBox(aRef, 40, 20).Focusable(true), ov)
			}),
		})
		hc.win.requestFocusRef(aRef)
		hc.Settle()
		open.Set(true)
		hc.Settle()
		fdExpectFocus(t, hc, itemRef, "modal focus")
		open.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		fdExpectFocus(t, hc, aRef, "restore to A")
	})

	t.Run("delegate_trigger_modal", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, true)
		f.modal.Set(true)
		f.focusAndOpen(t)
		f.closeAndExpect(t, f.tRef, "modal restore through delegate")
	})

	t.Run("m1_closes_m2_opens_inherits_delegate_target", func(t *testing.T) {
		t.Parallel()
		m1, m2 := NewState(false), NewState(false)
		hRef, tRef, i1, i2 := NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				modal := func(open bool, trig *Ref, item *Ref) Element {
					if !open {
						return nil
					}
					return Overlay(OverlaySpec{
						Position: &Point{X: 200, Y: 10}, Modal: true, FocusOnOpen: true, RestoreFocus: true, TriggerRef: trig,
						Content: func(*Cx) Element { return fdBox(item, 20, 20).Focusable(true) },
					})
				}
				return Column(
					fdBox(hRef, 100, 40).FocusDelegate(tRef).Child(fdBox(tRef, 40, 20).Focusable(true)),
					modal(m1.Get(cx), hRef, i1),
					modal(m2.Get(cx), nil, i2),
				)
			}),
		})
		hc.win.requestFocusRef(hRef)
		hc.Settle()
		m1.Set(true)
		hc.Settle()
		fdExpectFocus(t, hc, i1, "m1 focus")
		m1.Set(false)
		m2.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		fdExpectFocus(t, hc, i2, "m2 focus")
		m2.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		fdExpectFocus(t, hc, tRef, "m2 close restores delegated target")
	})
}

func TestFocusDelegateOverlayFocusOnOpenIgnoresDelegate(t *testing.T) {
	t.Parallel()
	open := NewState(false)
	hRef, bRef, cRef := NewRef(), NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			var ov Element
			if open.Get(cx) {
				ov = Overlay(OverlaySpec{
					Position: &Point{X: 200, Y: 10}, FocusOnOpen: true,
					Content: func(*Cx) Element {
						return fdBox(hRef, 100, 60).FocusDelegate(cRef).Children(
							fdBox(bRef, 30, 20).Focusable(true), fdBox(cRef, 30, 20).Focusable(true))
					},
				})
			}
			return Column(fdBox(nil, 10, 10), ov)
		}),
	})
	open.Set(true)
	hc.Settle()
	fdExpectFocus(t, hc, bRef, "FocusOnOpen picks the first tab stop")
}

func fdPointerClick(hc *headlessCore, n *RenderNode, typ PointerType, mods Modifiers) {
	pt := n.bounds.Center()
	base := PointerEvent{Type: typ, Primary: true, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt, Modifiers: mods}
	if typ != PointerMouse {
		base.PointerID = 7
	}
	down, up := base, base
	down.Phase, up.Phase = PointerDown, PointerUp
	hc.win.sendPointer(down)
	hc.win.sendPointer(up)
	hc.Settle()
}

type fdPointerFixture struct {
	hc                                                                  *headlessCore
	hRef, innerRef, blankRef, plainRef, focusBtnRef, disabledRef        *Ref
	otherRef, outerRef, deadHostRef, deadBlankRef, passRef, passBlank   *Ref
	passInnerRef, focusableHostRef, focusableHostDisabled               *Ref
	focusableLiveHostRef, focusableLiveTargetRef, focusableLiveDisabled *Ref
	nestedOuter, nestedMid, nestedTargetRef, nestedDisabled             *Ref
	plainDisabledParent, plainDisabled, ovDisabled                      *Ref
	openOverlay                                                         *State[bool]
}

func newFDPointerFixture(t *testing.T) *fdPointerFixture {
	t.Helper()
	f := &fdPointerFixture{openOverlay: NewState(false)}
	for _, r := range []**Ref{
		&f.hRef, &f.innerRef, &f.blankRef, &f.plainRef, &f.focusBtnRef, &f.disabledRef, &f.otherRef, &f.outerRef,
		&f.deadHostRef, &f.deadBlankRef, &f.passRef, &f.passBlank, &f.passInnerRef,
		&f.focusableHostRef, &f.focusableHostDisabled, &f.focusableLiveHostRef, &f.focusableLiveTargetRef, &f.focusableLiveDisabled,
		&f.nestedOuter, &f.nestedMid, &f.nestedTargetRef, &f.nestedDisabled,
		&f.plainDisabledParent, &f.plainDisabled, &f.ovDisabled,
	} {
		*r = NewRef()
	}
	deadTarget := NewRef()
	f.hc = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Width: 600, Height: 900,
		Root: Func(func(cx *Cx) Element {
			var ov Element
			if f.openOverlay.Get(cx) {
				ov = Overlay(OverlaySpec{
					Position: &Point{X: 400, Y: 10},
					Content: func(*Cx) Element {
						return fdBox(nil, 80, 40).Child(fdBox(f.ovDisabled, 40, 20).Disabled(true))
					},
				})
			}
			return Column(
				fdBox(f.hRef, 160, 120).FocusDelegate(f.innerRef).Children(
					fdBox(f.blankRef, 40, 20),
					fdBox(f.innerRef, 60, 20).Focusable(true),
					fdBox(f.plainRef, 40, 20).Focusable(false).OnClick(func(*Cx) {}),
					fdBox(f.focusBtnRef, 40, 20).Focusable(true).OnClick(func(*Cx) {}),
					fdBox(f.disabledRef, 40, 20).Disabled(true),
				),
				fdBox(f.otherRef, 40, 20).Focusable(true),
				// Focusable outer container keeps focus when the inner delegate is dead.
				fdBox(f.outerRef, 100, 40).Focusable(true).Child(
					fdBox(f.deadHostRef, 80, 30).FocusDelegate(deadTarget).Child(fdBox(f.deadBlankRef, 20, 10))),
				// OnPointer returning true stops default focus handling.
				fdBox(f.passRef, 80, 30).FocusDelegate(f.passInnerRef).OnPointer(func(*Cx, PointerEvent) bool { return true }).Children(
					fdBox(f.passBlank, 20, 10), fdBox(f.passInnerRef, 20, 10).Focusable(true)),
				// A focusable host with a dead delegate must not self-focus a disabled hit.
				fdBox(f.focusableHostRef, 80, 30).Focusable(true).FocusDelegate(f.innerRef).Child(
					fdBox(f.focusableHostDisabled, 20, 10).Disabled(true)),
				// A live descendant delegate likewise cannot bypass the focusable host guard.
				fdBox(f.focusableLiveHostRef, 80, 30).Focusable(true).FocusDelegate(f.focusableLiveTargetRef).Children(
					fdBox(f.focusableLiveTargetRef, 20, 10).Focusable(true),
					fdBox(f.focusableLiveDisabled, 20, 10).Disabled(true)),
				// Delegating outer -> focusable middle -> disabled child keeps Blur.
				fdBox(f.nestedOuter, 80, 30).FocusDelegate(f.nestedTargetRef).Children(
					fdBox(f.nestedMid, 60, 20).Focusable(true).Child(fdBox(f.nestedDisabled, 20, 10).Disabled(true)),
					fdBox(f.nestedTargetRef, 20, 10).Focusable(true)),
				// Disabled child under a plain container: Blur.
				fdBox(f.plainDisabledParent, 80, 30).Child(fdBox(f.plainDisabled, 20, 10).Disabled(true)),
				ov,
			)
		}),
	})
	return f
}

func (f *fdPointerFixture) node(r *Ref) *RenderNode { return f.hc.liveTree().arena.resolve(r.NodeID()) }

func TestFocusDelegatePointerPress(t *testing.T) {
	t.Parallel()

	t.Run("blank_area_delegates_with_hidden_ring", func(t *testing.T) {
		t.Parallel()
		f := newFDPointerFixture(t)
		hc := f.hc
		fdPointerClick(hc, f.node(f.blankRef), PointerMouse, ModifierNone)
		fdExpectFocus(t, hc, f.innerRef, "blank click")
		if hc.win.focus.focusVisible {
			t.Fatal("pointer delegated focus must not show the focus ring")
		}
	})
	t.Run("focusable_child_keeps_own_focus", func(t *testing.T) {
		t.Parallel()
		f := newFDPointerFixture(t)
		hc := f.hc
		fdPointerClick(hc, f.node(f.focusBtnRef), PointerMouse, ModifierNone)
		fdExpectFocus(t, hc, f.focusBtnRef, "focusable child")
	})
	t.Run("non_focusable_child_falls_through_to_host", func(t *testing.T) {
		t.Parallel()
		f := newFDPointerFixture(t)
		hc := f.hc
		fdPointerClick(hc, f.node(f.otherRef), PointerMouse, ModifierNone)
		fdExpectFocus(t, hc, f.otherRef, "precondition")
		fdPointerClick(hc, f.node(f.plainRef), PointerMouse, ModifierNone)
		fdExpectFocus(t, hc, f.innerRef, "Focusable(false) child")
	})
	t.Run("touch_and_pen", func(t *testing.T) {
		t.Parallel()
		f := newFDPointerFixture(t)
		hc := f.hc
		for _, typ := range []PointerType{PointerTouch, PointerPen} {
			fdPointerClick(hc, f.node(f.otherRef), PointerMouse, ModifierNone)
			fdPointerClick(hc, f.node(f.blankRef), typ, ModifierNone)
			fdExpectFocus(t, hc, f.innerRef, "touch/pen blank")
		}
	})
	t.Run("disabled_attachment_delegates", func(t *testing.T) {
		t.Parallel()
		f := newFDPointerFixture(t)
		hc := f.hc
		fdPointerClick(hc, f.node(f.otherRef), PointerMouse, ModifierNone)
		fdPointerClick(hc, f.node(f.disabledRef), PointerMouse, ModifierNone)
		fdExpectFocus(t, hc, f.innerRef, "disabled child under delegate host")
	})
	t.Run("disabled_attachment_blur_cases", func(t *testing.T) {
		t.Parallel()
		f := newFDPointerFixture(t)
		hc := f.hc
		for name, r := range map[string]*Ref{
			"plain parent":              f.plainDisabled,
			"focusable host dead guard": f.focusableHostDisabled,
			"focusable host live guard": f.focusableLiveDisabled,
			"focusable middle ancestor": f.nestedDisabled,
		} {
			fdPointerClick(hc, f.node(f.otherRef), PointerMouse, ModifierNone)
			fdPointerClick(hc, f.node(r), PointerMouse, ModifierNone)
			if got := hc.win.focus.nodeID; got != 0 {
				t.Fatalf("%s: focus = %d, want blur", name, got)
			}
		}
	})
	t.Run("overlay_boundary_and_no_hit", func(t *testing.T) {
		t.Parallel()
		f := newFDPointerFixture(t)
		hc := f.hc
		f.openOverlay.Set(true)
		hc.Settle()
		fdPointerClick(hc, f.node(f.otherRef), PointerMouse, ModifierNone)
		fdPointerClick(hc, f.node(f.ovDisabled), PointerMouse, ModifierNone)
		if got := hc.win.focus.nodeID; got != 0 {
			t.Fatalf("overlay disabled child: focus = %d, want blur", got)
		}
		r := hc.win.input
		if r.findDisabledHitDelegate(Point{X: -50, Y: -50}) != 0 {
			t.Fatal("miss must not delegate")
		}
		if r.findDisabledHitDelegate(f.node(f.innerRef).bounds.Center()) != 0 {
			t.Fatal("enabled hit must not delegate")
		}
		var nilRouter *inputRouter
		if nilRouter.findDisabledHitDelegate(Point{}) != 0 {
			t.Fatal("nil router must not delegate")
		}
		f.openOverlay.Set(false)
		hc.Settle()
	})
	t.Run("dead_delegate_falls_out_to_focusable_ancestor", func(t *testing.T) {
		t.Parallel()
		f := newFDPointerFixture(t)
		hc := f.hc
		fdPointerClick(hc, f.node(f.deadBlankRef), PointerMouse, ModifierNone)
		fdExpectFocus(t, hc, f.outerRef, "outer fallback")
	})
	t.Run("onpointer_true_skips_default_focus", func(t *testing.T) {
		t.Parallel()
		f := newFDPointerFixture(t)
		hc := f.hc
		fdPointerClick(hc, f.node(f.otherRef), PointerMouse, ModifierNone)
		fdPointerClick(hc, f.node(f.passBlank), PointerMouse, ModifierNone)
		fdExpectFocus(t, hc, f.otherRef, "handled pointer")
	})
}

func TestFocusDelegateSelectionScopePress(t *testing.T) {
	t.Parallel()
	scopeRef, hRef, innerRef, textRef, blankRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Width: 400, Height: 300,
		Root: SelectionScope(
			fdBox(scopeRef, 300, 150).Child(
				fdBox(hRef, 280, 140).FocusDelegate(innerRef).Children(
					Text("selectable sample").Ref(textRef),
					fdBox(blankRef, 200, 40),
					fdBox(innerRef, 60, 20).Focusable(true),
				)),
		),
	})
	node := func(r *Ref) *RenderNode { return hc.liveTree().arena.resolve(r.NodeID()) }
	textBounds := node(textRef).bounds
	start := Point{X: textBounds.X + 2, Y: textBounds.Y + textBounds.Height/2}
	end := Point{X: textBounds.X + 50, Y: start.Y}
	hc.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
		Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: start,
	})
	hc.win.sendPointer(PointerEvent{
		Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
		Buttons: PointerButtonsPrimary, Position: end,
	})
	hc.win.sendPointer(PointerEvent{
		Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
		Button: PointerButtonPrimary, Position: end,
	})
	hc.Settle()
	if !hc.win.textSel.active {
		t.Fatal("text drag must create an active read-only selection")
	}
	fdExpectFocus(t, hc, scopeRef, "selection drag focuses the scope")
	fdPointerClick(hc, node(blankRef), PointerMouse, ModifierShift)
	fdExpectFocus(t, hc, scopeRef, "Shift+primary keeps scope focus")
	if !hc.win.textSel.active {
		t.Fatal("Shift+primary must preserve the active read-only selection")
	}
	fdPointerClick(hc, node(blankRef), PointerMouse, ModifierNone)
	fdExpectFocus(t, hc, innerRef, "plain blank press delegates through the scope host")
	if hc.win.textSel.active {
		t.Fatal("plain blank press must clear the read-only selection")
	}
	assertNoVerifyErr(t, hc)
}

func TestFocusDelegateHasPendingFocusLeaving(t *testing.T) {
	t.Parallel()

	showB, bDisabled := NewState(false), NewState(true)
	hRef, aRef, h2Ref, bRef, deadRef, neverBound := NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			var b Element
			if showB.Get(cx) {
				b = fdBox(bRef, 20, 10).Focusable(true).Disabled(bDisabled.Get(cx))
			}
			return Column(
				fdBox(hRef, 60, 30).FocusDelegate(aRef).Child(fdBox(aRef, 20, 10).Focusable(true)),
				fdBox(h2Ref, 60, 30).FocusDelegate(bRef).Child(b),
				fdBox(deadRef, 20, 10).FocusDelegate(neverBound),
			)
		}),
	})
	hc.win.requestFocusRef(aRef)
	hc.Settle()
	fdExpectFocus(t, hc, aRef, "precondition")
	a := aRef.NodeID()
	w := hc.win
	set := func(p pendingFocusIntent) { w.focus.pending = p }
	defer set(pendingFocusIntent{})

	var nilWin *Window
	if !nilWin.hasPendingFocusLeaving(a) || !w.hasPendingFocusLeaving(0) {
		t.Fatal("nil window or invalid id must report leaving")
	}
	// 1. No pending intent (including a same-frame FocusOnOpen overlay) never leaves.
	set(pendingFocusIntent{})
	if w.hasPendingFocusLeaving(a) {
		t.Fatal("none intent must not leave")
	}
	set(pendingFocusIntent{kind: focusIntentBlur})
	if !w.hasPendingFocusLeaving(a) {
		t.Fatal("blur intent must leave")
	}
	set(pendingFocusIntent{kind: focusIntentKind(99)})
	if w.hasPendingFocusLeaving(a) {
		t.Fatal("unknown intent kind must not leave")
	}
	// 2. Newly mounted / newly enabled targets leave the current node.
	set(pendingFocusIntent{kind: focusIntentRef, ref: bRef})
	if !w.hasPendingFocusLeaving(a) {
		t.Fatal("unmounted Ref target must leave")
	}
	showB.Set(true)
	hc.Settle()
	set(pendingFocusIntent{kind: focusIntentNode, nodeID: bRef.NodeID()})
	if !w.hasPendingFocusLeaving(a) {
		t.Fatal("disabled node target must leave")
	}
	set(pendingFocusIntent{kind: focusIntentNode, nodeID: h2Ref.NodeID()})
	if !w.hasPendingFocusLeaving(a) {
		t.Fatal("host delegating to a disabled target must leave")
	}
	set(pendingFocusIntent{})
	bDisabled.Set(false)
	hc.Settle()
	fdExpectFocus(t, hc, aRef, "still on A")
	set(pendingFocusIntent{kind: focusIntentNode, nodeID: bRef.NodeID()})
	if !w.hasPendingFocusLeaving(a) {
		t.Fatal("newly enabled node target must leave")
	}
	// 3. Deferred settlement window.
	set(pendingFocusIntent{})
	w.focus.deferred.active = true
	if !w.hasPendingFocusLeaving(a) {
		t.Fatal("deferred window on the focused node must leave")
	}
	w.focus.deferred.active = false
	// 4. Delegation back to the focused node does not leave.
	for _, p := range []pendingFocusIntent{
		{kind: focusIntentNode, nodeID: hRef.NodeID()},
		{kind: focusIntentRef, ref: hRef},
		{kind: focusIntentNode, nodeID: a},
		{kind: focusIntentRef, ref: aRef},
	} {
		set(p)
		if w.hasPendingFocusLeaving(a) {
			t.Fatalf("intent %+v resolves back to A and must not leave", p)
		}
	}
	// 5. Delegation elsewhere or through a dead delegate leaves.
	for _, p := range []pendingFocusIntent{
		{kind: focusIntentNode, nodeID: h2Ref.NodeID()},
		{kind: focusIntentRef, ref: h2Ref},
		{kind: focusIntentNode, nodeID: deadRef.NodeID()},
		{kind: focusIntentRef, ref: deadRef},
		{kind: focusIntentRef, ref: bRef},
	} {
		set(p)
		if !w.hasPendingFocusLeaving(a) {
			t.Fatalf("intent %+v moves away from A and must leave", p)
		}
	}
	// 6. Detached window / missing Ref.
	bare := &Window{}
	bare.focus.pending = pendingFocusIntent{kind: focusIntentNode, nodeID: 5}
	if bare.hasPendingFocusLeaving(5) || !bare.hasPendingFocusLeaving(6) {
		t.Fatal("pipeline-less Node intent must compare node IDs")
	}
	bare.focus.pending = pendingFocusIntent{kind: focusIntentRef, ref: aRef}
	if !bare.hasPendingFocusLeaving(5) {
		t.Fatal("pipeline-less Ref intent must leave")
	}
	set(pendingFocusIntent{kind: focusIntentRef})
	if !w.hasPendingFocusLeaving(a) {
		t.Fatal("nil Ref intent must leave")
	}
	set(pendingFocusIntent{})
	assertNoVerifyErr(t, hc)
}

// TestFocusDelegateSameIDReuseBecomesDelegate covers a node that keeps its ID
// while changing from focusable to a non-focusable delegate host.
func TestFocusDelegateSameIDReuseBecomesDelegate(t *testing.T) {
	t.Parallel()

	delegating := NewState(false)
	xRef, bRef := NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			x := fdBox(xRef, 80, 40).Focusable(!delegating.Get(cx))
			if delegating.Get(cx) {
				x = x.FocusDelegate(bRef)
			}
			return x.OnTextInput(func(*Cx, string) {}).Child(fdBox(bRef, 20, 10).Focusable(true))
		}),
	})
	hc.win.requestFocusRef(xRef)
	hc.Settle()
	fdExpectFocus(t, hc, xRef, "focusable X")
	x := xRef.NodeID()
	p := hc.win.pipeline
	for _, open := range []bool{false, true} {
		for _, intent := range []pendingFocusIntent{
			{kind: focusIntentNode, nodeID: x},
			{kind: focusIntentRef, ref: xRef},
		} {
			// While X is still a plain focusable node the same-ID intent stays put.
			hc.win.focus.pending = intent
			if open {
				p.handleIndex.openFrame()
				p.handleIndex.cur.refs = map[*Ref]NodeID{xRef: x, bRef: bRef.NodeID()}
			}
			if hc.win.hasPendingFocusLeaving(x) {
				t.Fatalf("open=%v %+v: focusable X must not leave", open, intent)
			}
			p.handleIndex.resetLayers()
			p.handleIndex.closeFrame()
		}
	}
	hc.win.focus.pending = pendingFocusIntent{}

	delegating.Set(true)
	hc.win.requestFocusRef(xRef)
	hc.Frame()
	hc.Settle()
	fdExpectFocus(t, hc, bRef, "Focus(X) after X became a delegate host settles on B")
	if got := xRef.NodeID(); got != x {
		t.Fatalf("X NodeID changed across delegate reuse: got %d, want %d", got, x)
	}

	for _, open := range []bool{false, true} {
		for _, intent := range []pendingFocusIntent{
			{kind: focusIntentNode, nodeID: x},
			{kind: focusIntentRef, ref: xRef},
		} {
			hc.win.focus.pending = intent
			if open {
				p.handleIndex.openFrame()
				p.handleIndex.cur.refs = map[*Ref]NodeID{xRef: x, bRef: bRef.NodeID()}
			}
			if !hc.win.hasPendingFocusLeaving(x) {
				t.Fatalf("open=%v %+v: delegating X must leave X", open, intent)
			}
			p.handleIndex.resetLayers()
			p.handleIndex.closeFrame()
		}
	}
	hc.win.focus.pending = pendingFocusIntent{}
	assertNoVerifyErr(t, hc)
}

func TestFocusDelegateWillLeaveFocusedNode(t *testing.T) {
	t.Parallel()

	hRef, aRef, deadRef, neverBound := NewRef(), NewRef(), NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Column(
			fdBox(hRef, 60, 30).FocusDelegate(aRef).Child(fdBox(aRef, 20, 10).Focusable(true)),
			fdBox(deadRef, 20, 10).FocusDelegate(neverBound),
		),
	})
	hc.win.requestFocusRef(aRef)
	hc.Settle()
	w, tree := hc.win, hc.liveTree()
	root := tree.rootNode()
	defer func() { w.focus.pending = pendingFocusIntent{} }()

	w.focus.pending = pendingFocusIntent{kind: focusIntentNode, nodeID: deadRef.NodeID()}
	if w.willLeaveFocusedNode(tree, root) {
		t.Fatal("failed delegation keeps the focused node")
	}
	w.focus.pending = pendingFocusIntent{kind: focusIntentNode, nodeID: hRef.NodeID()}
	if w.willLeaveFocusedNode(tree, root) {
		t.Fatal("delegation back to the focused node must not leave")
	}
	w.focus.pending = pendingFocusIntent{kind: focusIntentNode, nodeID: aRef.NodeID()}
	a := tree.arena.resolve(aRef.NodeID())
	a.flags |= flagDisabled
	if !w.willLeaveFocusedNode(tree, root) {
		t.Fatal("focused node that can no longer take focus must leave (O(1) short circuit)")
	}
	a.flags &^= flagDisabled
	w.focus.nodeID = 0
	w.focus.pending = pendingFocusIntent{}
	if w.willLeaveFocusedNode(tree, root) {
		t.Fatal("no focus and no intent must not leave")
	}
	w.focus.nodeID = aRef.NodeID()
	t.Run("controlled_strict_delegate_focus_back_preserves_composition", func(t *testing.T) {
		t.Parallel()
		stateA := NewTextFieldState("a")
		stateB := NewTextFieldState("b")
		hostRef, aRef, bRef := NewRef(), NewRef(), NewRef()
		var changes []string
		hc := newIMEHeadless(t, Column(
			fdBox(hostRef, 220, 40).FocusDelegate(aRef).Child(
				EditableText(EditableTextSpec{
					State:      stateA,
					Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
					OnChange:   func(_ *Cx, value string) { changes = append(changes, value) },
				}).Ref(aRef).ID("delegate-strict-a").Style(imeFieldStyle())),
			EditableText(EditableTextSpec{State: stateB}).Ref(bRef).Style(imeFieldStyle()),
		), 320, 120, withVerifyIncremental(true))
		idA := focusEditableByID(t, hc, "delegate-strict-a")
		hc.win.sendPreedit("x", 1)
		if !hc.win.ime.comp.active {
			t.Fatal("missing active strict composition")
		}
		hc.Focus(uint64(bRef.NodeID()))
		if !hc.win.deferFocusForStrictComposition(hc.win.pipeline.tree.rootNode(), false, 0) {
			t.Fatal("strict focus transition did not enter the deferred window")
		}
		hc.Run(func(any) { hostRef.Focus(hc.win.pipeline.tree.baseCx()) })
		if hc.FocusedNode() != uint64(idA) || hc.win.focus.deferred.active {
			t.Fatalf("delegate focus-back = %d, deferred=%v; want A/%v", hc.FocusedNode(), hc.win.focus.deferred.active, false)
		}
		if !hc.win.ime.comp.active || hc.win.ime.comp.text != "x" {
			t.Fatalf("delegate focus-back committed or lost composition: %+v", hc.win.ime.comp)
		}
		if len(changes) != 0 || stateA.PeekText() != "a" {
			t.Fatalf("delegate focus-back committed strict text: changes=%v text=%q", changes, stateA.PeekText())
		}
		assertFrameOracle(t, hc, "delegate strict focus-back")
	})
}

func fdCountSem(n SemNode) int {
	c := 1
	for ch := range n.Children() {
		c += fdCountSem(ch)
	}
	return c
}

func fdCountAX(n *corebridge.AccessibilityNode) int {
	if n == nil {
		return 0
	}
	c := 1
	for _, ch := range n.Children {
		c += fdCountAX(ch)
	}
	return c
}

func TestFocusDelegateSemanticsAndAgentFocus(t *testing.T) {
	t.Parallel()

	delegate, innerDisabled := NewState(true), NewState(false)
	hostRef, innerRef, anonRef := NewRef(), NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			host := fdBox(hostRef, 80, 40).ID("host")
			anon := fdBox(anonRef, 80, 30)
			if delegate.Get(cx) {
				host = host.FocusDelegate(innerRef)
				anon = anon.FocusDelegate(innerRef)
			}
			return Column(
				WithSemantics(NewSemantics().Role(RoleGroup).Label("host").Build(),
					host.Child(fdBox(innerRef, 20, 10).Focusable(true).Disabled(innerDisabled.Get(cx)))),
				anon,
			)
		}),
	})
	tree := hc.liveTree()
	sn := tree.sem.tree.byID["host"]
	if sn == nil || sn.actionMask&semActFocusEligible == 0 {
		t.Fatalf("exported delegate host must publish focus eligibility, got %#v", sn)
	}
	if semVisibleActionMask(sn.actionMask)&semActFocus == 0 {
		t.Fatal("agent-visible mask must contain focus")
	}
	if semMaskToAXMask(sn.actionMask)&(1<<2) != 0 {
		t.Fatal("platform AX must not gain a focus action for the host")
	}
	withDelegate := fdCountSem(tree.sem.tree.Root())
	axWith := fdCountAX(hc.AccessibilityTree())
	if tree.sem.tree.byID["host"] == nil {
		t.Fatal("host missing")
	}
	if n := tree.arena.resolve(anonRef.NodeID()); nodeShouldExportToSem(n, "", RoleNone, semAncCtx{}) {
		t.Fatal("anonymous delegate host must not be exported")
	}

	// Agent focus succeeds through the delegate and lands on the inner node.
	res := hc.win.actForAgent(corebridge.AgentActRequest{
		Rev: hc.win.agentWaitState().SemRev, Target: "host", Op: "focus", GrantedCap: corebridge.AgentCapInteract,
	})
	if res.Err != nil || !res.Executed {
		t.Fatalf("public agent focus result = %+v, want executed success", res)
	}
	hc.Settle()
	fdExpectFocus(t, hc, innerRef, "agent focus")

	// A disabled target reports disabled and keeps focus.
	hc.win.requestBlur()
	hc.Settle()
	innerDisabled.Set(true)
	hc.Settle()
	res = hc.win.actForAgent(corebridge.AgentActRequest{
		Rev: hc.win.agentWaitState().SemRev, Target: "host", Op: "focus", GrantedCap: corebridge.AgentCapInteract,
	})
	if res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled || res.Executed {
		t.Fatalf("public agent focus on disabled target = %+v, want Disabled", res)
	}
	if hc.win.focus.nodeID != 0 {
		t.Fatal("failed agent focus must not move focus")
	}
	innerDisabled.Set(false)
	hc.Settle()

	// Removing the delegate retracts the action and leaves node counts untouched.
	delegate.Set(false)
	hc.Settle()
	tree = hc.liveTree()
	sn = tree.sem.tree.byID["host"]
	if sn == nil || semVisibleActionMask(sn.actionMask)&semActFocus != 0 {
		t.Fatal("removing the delegate must retract the focus action")
	}
	if got := fdCountSem(tree.sem.tree.Root()); got != withDelegate {
		t.Fatalf("semantic node count changed: %d -> %d", withDelegate, got)
	}
	if got := fdCountAX(hc.AccessibilityTree()); got != axWith {
		t.Fatalf("AX node count changed: %d -> %d", axWith, got)
	}
	if st := runSemAction(hc.win, hostRef.NodeID(), semActFocus, ""); st != semActionNotSupported {
		t.Fatalf("agent focus without delegate = %v, want NotSupported", st)
	}
	assertNoVerifyErr(t, hc)
}

func TestFocusDelegateOracleDetectsDelegateMismatch(t *testing.T) {
	t.Parallel()

	hostRef, innerRef, otherRef := NewRef(), NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: fdBox(hostRef, 80, 40).FocusDelegate(innerRef).Children(
			fdBox(innerRef, 20, 10).Focusable(true), fdBox(otherRef, 20, 10).Focusable(true)),
	})
	assertNoVerifyErr(t, hc)
	host := hc.liveTree().arena.resolve(hostRef.NodeID())
	host.cold.interact.focusDelegate = otherRef
	err := hc.VerifyIncremental()
	if err == nil || !strings.Contains(err.Error(), "interact focusDelegate mismatch") {
		t.Fatalf("divergent focusDelegate pointers: err = %v, want focusDelegate mismatch", err)
	}
	host.cold.interact.focusDelegate = innerRef
	assertNoVerifyErr(t, hc)
}

func TestFocusDelegateRevealsTargetInScrollArea(t *testing.T) {
	t.Parallel()

	ctrl := NewScrollController()
	hostRef, innerRef := NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Column(Div().ScrollController(ctrl).Style(NewStyle().Width(100).Height(60).OverflowYScroll().Build()).Child(
			fdBox(hostRef, 80, 260).FocusDelegate(innerRef).Child(Column(
				fdBox(nil, 80, 200),
				fdBox(innerRef, 60, 30).Focusable(true),
			)),
		)),
	})
	if ctrl.Offset().Y != 0 {
		t.Fatalf("initial offset = %v", ctrl.Offset())
	}
	hc.win.requestFocusRef(hostRef)
	hc.Settle()
	fdExpectFocus(t, hc, innerRef, "delegated focus in scroll area")
	if ctrl.Offset().Y <= 0 {
		t.Fatalf("delegated target must be scrolled into view, offset = %v", ctrl.Offset())
	}
	assertNoVerifyErr(t, hc)
}

func TestFocusDelegateSnapshotLifecycle(t *testing.T) {
	t.Parallel()

	f := newFDOverlayFixture(t, false)
	f.hc.win.requestFocusRef(f.hRef)
	f.hc.Settle()
	tree := f.hc.liveTree()
	var snap preFrameFocusSnapshot
	fillPreFrameFocusSnapshot(f.hc.win, tree, &snap)
	if len(snap.prevFocusedDelegates) != 1 || snap.prevFocusedDelegates[0].ref != f.hRef || snap.prevFocusedDelegates[0].id != f.hRef.NodeID() {
		t.Fatalf("captured delegate hosts = %+v", snap.prevFocusedDelegates)
	}
	prevFocus := f.hc.win.focus.nodeID
	f.hc.win.focus.nodeID = 0
	fillPreFrameFocusSnapshot(f.hc.win, tree, &snap)
	if snap.hasSnapshot || snap.prevFocusedID != 0 || snap.prevFocusedRef != nil || snap.focusedRestoreGroup != 0 || len(snap.prevFocusedDelegates) != 0 {
		t.Fatalf("no-focus early return left stale snapshot: %+v", snap)
	}
	if tail := snap.prevFocusedDelegates[:1]; tail[0].ref != nil || tail[0].id != 0 {
		t.Fatalf("no-focus early return must clear the retained tail: %+v", tail[0])
	}
	f.hc.win.focus.nodeID = prevFocus
	fillPreFrameFocusSnapshot(f.hc.win, tree, &snap)

	// A second fill must drop stale entries (including the backing array tail).
	f.hc.win.requestFocusRef(f.t2Ref)
	f.hc.Settle()
	fillPreFrameFocusSnapshot(f.hc.win, tree, &snap)
	if len(snap.prevFocusedDelegates) != 0 {
		t.Fatalf("stale delegate hosts survived refill: %+v", snap.prevFocusedDelegates)
	}
	if tail := snap.prevFocusedDelegates[:1]; tail[0].ref != nil || tail[0].id != 0 {
		t.Fatalf("refill must clear the retained tail: %+v", tail[0])
	}

	// Release keeps small buffers and drops oversized ones.
	f.hc.win.focus.snap.prevFocusedDelegates = append(f.hc.win.focus.snap.prevFocusedDelegates[:0], prevFocusDelegateHost{id: 1, ref: f.hRef})
	f.hc.win.releasePreFrameFocusSnapshot()
	if s := f.hc.win.focus.snap.prevFocusedDelegates; len(s) != 0 || cap(s) == 0 {
		t.Fatalf("small buffer must be retained empty: len=%d cap=%d", len(s), cap(s))
	}
	f.hc.win.focus.snap.prevFocusedDelegates = make([]prevFocusDelegateHost, 0, maxPrevTabOrderRetain+1)
	f.hc.win.releasePreFrameFocusSnapshot()
	if f.hc.win.focus.snap.prevFocusedDelegates != nil {
		t.Fatal("oversized buffer must be released")
	}

	// Snapshot trigger-matching guards across main and verification arenas.
	s := &preFrameFocusSnapshot{}
	if triggerRefMatchesSnapshot(nil, f.hRef) || triggerRefMatchesSnapshot(s, nil) ||
		triggerRefMatchesSnapshot(s, f.hRef) || triggerNodeMatchesSnapshot(tree, nil, f.hRef.NodeID()) ||
		triggerNodeMatchesSnapshot(tree, s, f.hRef.NodeID()) || snapshotMatchesNodeID(nil, f.hRef.NodeID()) ||
		snapshotMatchesNodeID(s, 0) {
		t.Fatal("empty/nil snapshot must not match")
	}
	s.prevFocusedID = f.tRef.NodeID()
	s.prevFocusedRef = f.tRef
	s.prevFocusedDelegates = []prevFocusDelegateHost{{id: f.hRef.NodeID(), ref: f.hRef}, {id: 99}, {ref: f.t2Ref}}
	if !triggerRefMatchesSnapshot(s, f.hRef) || !triggerRefMatchesSnapshot(s, f.tRef) || !triggerRefMatchesSnapshot(s, f.t2Ref) ||
		triggerRefMatchesSnapshot(s, f.altRef) {
		t.Fatal("Ref trigger matching mismatch")
	}
	if !triggerNodeMatchesSnapshot(tree, s, f.hRef.NodeID()) || !triggerNodeMatchesSnapshot(tree, s, f.tRef.NodeID()) ||
		triggerNodeMatchesSnapshot(tree, s, f.altRef.NodeID()) || triggerNodeMatchesSnapshot(tree, s, 0) {
		t.Fatal("node trigger matching mismatch")
	}
	// Verification arena with live mapped nodes resolves via normalizeTriggerNodeID.
	f.hc.win.requestFocusRef(f.hRef)
	f.hc.Settle()
	refTree := clonePreFrameTree(tree)
	refSnap := &refTree.verifyFocusInput.snap
	if !triggerNodeMatchesSnapshot(refTree, refSnap, f.hRef.NodeID()) ||
		!triggerNodeMatchesSnapshot(refTree, refSnap, f.tRef.NodeID()) ||
		triggerNodeMatchesSnapshot(refTree, refSnap, f.altRef.NodeID()) {
		t.Fatal("verify-arena live mapped trigger matching mismatch")
	}
}

func TestFocusDelegateTriggerOwnerNilTrigger(t *testing.T) {
	t.Parallel()
	f := newFDOverlayFixture(t, true)
	tree := f.hc.liveTree()
	if owner := resolveTriggerRovingOwner(tree, nil, nil); owner != nil {
		t.Fatalf("nil trigger owner = %v, want nil", owner)
	}
	group := f.groupID()
	missingRef := NewRef()
	snap := &preFrameFocusSnapshot{
		hasSnapshot: true, prevFocusedID: f.t2Ref.NodeID(), prevFocusedRef: missingRef, focusedRestoreGroup: group,
	}
	if gotGroup := captureOverlayTriggerRovingGroup(tree, missingRef, 0, nil, snap, nil); gotGroup != group {
		t.Fatalf("unmounted Ref snapshot match = %d, want %d", gotGroup, group)
	}
	missingNode := NodeID(nodeSlotMask)
	snap.prevFocusedID = missingNode
	snap.prevFocusedRef = nil
	if gotGroup := captureOverlayTriggerRovingGroup(tree, nil, missingNode, nil, snap, nil); gotGroup != group {
		t.Fatalf("unmounted node snapshot match = %d, want %d", gotGroup, group)
	}
}

func TestFocusDelegateTriggerResolveStatus(t *testing.T) {
	t.Parallel()
	f := newFDOverlayFixture(t, true)
	f.focusAndOpen(t)
	tree := f.hc.liveTree()
	ovNode := tree.arena.resolve(f.hc.win.focus.overlayStack[0].overlayID)
	for _, tc := range []struct {
		name string
		ref  *Ref
		node NodeID
		want triggerResolveStatus
	}{
		{name: "resolved", ref: f.hRef, want: triggerResolved},
		{name: "missing", ref: NewRef(), want: triggerMissing},
		{name: "rejected", ref: f.itemRef, want: triggerRejected},
		{name: "rejected_overlay_host_self", node: ovNode.id, want: triggerRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			trig, status := resolveOverlayTriggerOriginNodeStatus(tree, tc.ref, tc.node, ovNode, nil)
			if status != tc.want || (status == triggerResolved) != (trig != nil) {
				t.Fatalf("resolve status = (%v, %v), want %v", trig, status, tc.want)
			}
			if status == triggerRejected {
				snap := &preFrameFocusSnapshot{
					hasSnapshot: true, prevFocusedID: tc.node, prevFocusedRef: tc.ref, focusedRestoreGroup: f.groupID(),
					prevFocusedDelegates: []prevFocusDelegateHost{{id: tc.node, ref: tc.ref}},
				}
				if got := captureOverlayTriggerRovingGroup(tree, tc.ref, tc.node, ovNode, snap, nil); got != 0 {
					t.Fatalf("rejected trigger fell back to snapshot group %d", got)
				}
			}
		})
	}
}

func TestFocusDelegateOverlayRejectedTriggerIgnoresPreOpenSnapshot(t *testing.T) {
	t.Parallel()
	open := NewState(false)
	selfTrigger := NewState(NodeID(0))
	hRef, tRef, t2Ref, itemRef := NewRef(), NewRef(), NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			h := fdBox(nil, 80, 40).FocusDelegate(tRef).Child(fdBox(tRef, 40, 20).Focusable(true))
			var ov Element
			if open.Get(cx) {
				spec := OverlaySpec{
					Position: &Point{X: 220, Y: 80}, TriggerRef: hRef, FocusOnOpen: true, RestoreFocus: true,
					Content: func(*Cx) Element {
						return fdBox(hRef, 60, 40).Child(fdBox(itemRef, 40, 20).Focusable(true))
					},
				}
				if id := selfTrigger.Get(cx); id.Valid() {
					spec.TriggerRef, spec.TriggerNode = nil, id
				}
				ov = Overlay(spec)
			} else {
				h = h.Ref(hRef)
			}
			return Column(RovingGroup(RovingOptions{}, Column(h, fdBox(t2Ref, 40, 20).Focusable(true))), ov)
		}),
	})
	hc.win.requestFocusRef(hRef)
	hc.Settle()
	fdExpectFocus(t, hc, tRef, "precondition")
	var before preFrameFocusSnapshot
	fillPreFrameFocusSnapshot(hc.win, hc.liveTree(), &before)
	if !before.focusedRestoreGroup.Valid() || !triggerRefMatchesSnapshot(&before, hRef) {
		t.Fatalf("pre-open snapshot must match the trigger: %+v", before)
	}

	open.Set(true)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	fdExpectFocus(t, hc, itemRef, "FocusOnOpen")
	if got := hc.win.focus.overlayStack[0].triggerRovingGroup; got != 0 {
		t.Fatalf("trigger inside its own overlay inherited snapshot group %d", got)
	}
	selfTrigger.Set(hc.win.focus.overlayStack[0].overlayID)
	hc.win.focus.overlayStack[0].triggerRovingGroup = before.focusedRestoreGroup
	hc.Settle()
	assertNoVerifyErr(t, hc)
	if e := hc.win.focus.overlayStack[0]; e.triggerNode != e.overlayID || e.triggerRovingGroup != 0 {
		t.Fatalf("self-host trigger entry = %+v, want group 0", e)
	}
	open.Set(false)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	fdExpectFocus(t, hc, tRef, "close uses returnFocus")
}

func TestFocusDelegateReturnFocusNormalization(t *testing.T) {
	t.Parallel()

	t.Run("stale_host_return_focus_resolves_through_delegate", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, true)
		f.dropTrigger.Set(true)
		f.focusAndOpen(t)
		f.hc.win.focus.overlayStack[0].returnFocus = f.hRef.NodeID()
		f.closeAndExpect(t, f.tRef, "returnFocus host normalised to delegated target")
	})

	t.Run("selection_helpers", func(t *testing.T) {
		t.Parallel()
		f := newFDOverlayFixture(t, true)
		f.focusAndOpen(t)
		tree := f.hc.liveTree()
		ovID := f.hc.win.focus.overlayStack[0].overlayID
		h, tID, t2, item := f.hRef.NodeID(), f.tRef.NodeID(), f.t2Ref.NodeID(), f.itemRef.NodeID()

		if id, ok := validReturnFocusCandidate(tree, 0, ovID, nil, nil); ok || id != 0 {
			t.Fatal("invalid candidate must be rejected")
		}
		if _, ok := validReturnFocusCandidate(tree, item, ovID, nil, nil); ok {
			t.Fatal("candidate inside the new overlay must be rejected")
		}
		if _, ok := validReturnFocusCandidate(tree, item, 999, []NodeID{ovID}, nil); ok {
			t.Fatal("candidate inside a closed overlay must be rejected")
		}
		if id, ok := validReturnFocusCandidate(tree, h, 999, nil, nil); !ok || id != tID {
			t.Fatalf("host candidate = (%d,%v), want (%d,true)", id, ok, tID)
		}

		sel := func(pointer bool, cur, start, restore, inherited NodeID) (NodeID, bool) {
			return selectOverlayReturnFocus(tree, ovID, nil, pointer, cur, start, true, restore, false, inherited, true, nil)
		}
		if id, vis := sel(true, tID, 0, 0, 0); id != tID || vis {
			t.Fatalf("pointer current = (%d,%v)", id, vis)
		}
		if id, vis := sel(true, 0, 0, 0, h); id != tID || !vis {
			t.Fatalf("pointer inherited = (%d,%v)", id, vis)
		}
		if id, _ := sel(true, 0, 0, 0, 0); id != 0 {
			t.Fatalf("pointer none = %d", id)
		}
		if id, vis := sel(false, 0, h, 0, 0); id != tID || !vis {
			t.Fatalf("start = (%d,%v)", id, vis)
		}
		if id, vis := sel(false, 0, 0, h, 0); id != tID || vis {
			t.Fatalf("restore = (%d,%v)", id, vis)
		}
		if id, vis := sel(false, 0, 0, 0, t2); id != t2 || !vis {
			t.Fatalf("inherited = (%d,%v)", id, vis)
		}
		if id, _ := sel(false, 0, 0, 0, 0); id != 0 {
			t.Fatalf("none = %d", id)
		}
	})

	t.Run("nested_overlays_inherit_delegated_return_focus", func(t *testing.T) {
		t.Parallel()
		openA, openB := NewState(false), NewState(false)
		hRef, tRef, aItem, bItem := NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if openA.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position: &Point{X: 200, Y: 10}, FocusOnOpen: true,
						Content: func(cx *Cx) Element {
							var inner Element
							if openB.Get(cx) {
								inner = Overlay(OverlaySpec{
									Position: &Point{X: 260, Y: 120}, FocusOnOpen: true, RestoreFocus: true,
									Content: func(*Cx) Element { return fdBox(bItem, 20, 20).Focusable(true) },
								})
							}
							return Column(fdBox(aItem, 20, 20).Focusable(true), inner)
						},
					})
				}
				return Column(fdBox(hRef, 80, 40).FocusDelegate(tRef).Child(fdBox(tRef, 40, 20).Focusable(true)), ov)
			}),
		})
		hc.win.requestFocusRef(hRef)
		hc.Settle()
		openA.Set(true)
		hc.Settle()
		fdExpectFocus(t, hc, aItem, "outer overlay focus")
		openB.Set(true)
		hc.Settle()
		fdExpectFocus(t, hc, bItem, "inner overlay focus")
		hc.win.focus.overlayStack[0].returnFocus = hRef.NodeID()
		openA.Set(false)
		openB.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		fdExpectFocus(t, hc, tRef, "inherited fallback through delegate")
	})
}

func TestFocusDelegateWrapperOnlyInteractReset(t *testing.T) {
	t.Parallel()
	on := NewState(true)
	hostRef, innerRef := NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			host := fdBox(hostRef, 80, 40)
			if on.Get(cx) {
				host = host.FocusDelegate(innerRef)
			}
			return OnPointer(func(*Cx, PointerEvent) bool { return false }, host.Child(fdBox(innerRef, 20, 10).Focusable(true)))
		}),
	})
	if nodeFocusDelegate(fdLiveNode(hc, hostRef)) != innerRef {
		t.Fatal("delegate must reconcile")
	}
	on.Set(false)
	hc.Settle()
	if nodeFocusDelegate(fdLiveNode(hc, hostRef)) != nil {
		t.Fatal("wrapper-only interact must drop the delegate")
	}
	assertNoVerifyErr(t, hc)
}

func TestFocusDelegatePreserveFocusOverlay(t *testing.T) {
	t.Parallel()

	bgRef, ovScopeRef, hostRef, innerRef := NewRef(), NewRef(), NewRef(), NewRef()
	modalHostRef, modalInnerRef := NewRef(), NewRef()
	showModal := NewState(false)
	clicks := 0
	pos := Point{X: 120, Y: 20}
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			modalOpen := showModal.Get(cx)
			return Column(
				fdBox(bgRef, 80, 30).Focusable(true),
				Overlay(OverlaySpec{
					Position:      &pos,
					PreserveFocus: true,
					Content: func(*Cx) Element {
						var modal Element
						if modalOpen {
							modal = Overlay(OverlaySpec{
								Modal:       true,
								FocusOnOpen: true,
								Content: func(*Cx) Element {
									return fdBox(modalHostRef, 80, 30).FocusDelegate(modalInnerRef).
										Child(fdBox(modalInnerRef, 30, 20).Focusable(true))
								},
							})
						}
						return Column(
							WithSemantics(NewSemantics().Role(RoleGroup).Label("preserve-host").Invalid(true).Build(),
								fdBox(hostRef, 90, 40).ID("preserve-host").FocusDelegate(innerRef).
									OnClick(func(*Cx) { clicks++ }).
									Child(fdBox(innerRef, 30, 20).Focusable(true))),
							modal,
						).Ref(ovScopeRef)
					},
				}),
			)
		}),
	})
	cx := hc.win.pipeline.tree.baseCx()
	hc.win.requestFocusRef(bgRef)
	hc.Settle()
	fdExpectFocus(t, hc, bgRef, "precondition background focus")

	// Programmatic Ref.Focus, pointer press, agent focus, and FocusFirstInvalid
	// inside a PreserveFocus overlay must all refuse to move focus into the host.
	hostRef.Focus(cx)
	hc.Settle()
	fdExpectFocus(t, hc, bgRef, "Ref.Focus in PreserveFocus overlay")

	fdPointerClick(hc, fdLiveNode(hc, hostRef), PointerMouse, ModifierNone)
	hc.Settle()
	fdExpectFocus(t, hc, bgRef, "pointer click in PreserveFocus overlay")
	if clicks != 1 {
		t.Fatalf("PreserveFocus delegate host clicks = %d, want 1", clicks)
	}

	res := hc.win.actForAgent(corebridge.AgentActRequest{
		Rev: hc.win.agentWaitState().SemRev, Target: "preserve-host", Op: "focus", GrantedCap: corebridge.AgentCapInteract,
	})
	if res.Executed || res.Err == nil {
		t.Fatalf("agent focus in PreserveFocus overlay = %+v, want error", res)
	}
	fdExpectFocus(t, hc, bgRef, "agent focus in PreserveFocus overlay")

	if ovScopeRef.FocusFirstInvalid(cx) {
		t.Fatal("FocusFirstInvalid inside PreserveFocus overlay must return false")
	}
	fdExpectFocus(t, hc, bgRef, "FocusFirstInvalid in PreserveFocus overlay")
	assertNoVerifyErr(t, hc)

	// A nested Modal breaks PreserveFocus exclusion inheritance, restoring normal
	// FocusDelegate resolution inside the modal.
	showModal.Set(true)
	hc.Settle()
	fdExpectFocus(t, hc, modalInnerRef, "nested modal FocusOnOpen")
	hc.win.requestBlur()
	hc.Settle()
	modalHostRef.Focus(cx)
	hc.Settle()
	fdExpectFocus(t, hc, modalInnerRef, "nested modal delegate focus")
	assertNoVerifyErr(t, hc)
}

func TestFocusDelegateOverlayLayerTopTrigger(t *testing.T) {
	t.Parallel()

	t.Run("restores delegated target and roving fallback", func(t *testing.T) {
		t.Parallel()
		hRef, tRef, t2Ref, topItemRef := NewRef(), NewRef(), NewRef(), NewRef()
		openTop := NewState(false)
		disableTarget := NewState(false)
		topPos := Point{X: 180, Y: 20}
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				var topOv Element
				if openTop.Get(cx) {
					topOv = Overlay(OverlaySpec{
						Position:     &topPos,
						Layer:        OverlayLayerTop,
						TriggerRef:   hRef,
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content: func(*Cx) Element {
							return fdBox(topItemRef, 60, 24).Focusable(true)
						},
					})
				}
				return Column(
					RovingGroup(RovingOptions{Orientation: RovingBoth}, Column(
						fdBox(hRef, 80, 30).FocusDelegate(tRef).
							Child(fdBox(tRef, 30, 20).Focusable(true).Disabled(disableTarget.Get(cx))),
						fdBox(t2Ref, 30, 20).Focusable(true),
					)),
					topOv,
				)
			}),
		})
		hc.win.requestFocusRef(hRef)
		hc.Settle()
		fdExpectFocus(t, hc, tRef, "initial delegated focus")

		openTop.Set(true)
		hc.Settle()
		fdExpectFocus(t, hc, topItemRef, "OverlayLayerTop FocusOnOpen")
		openTop.Set(false)
		hc.Settle()
		fdExpectFocus(t, hc, tRef, "OverlayLayerTop restore through delegate trigger")

		openTop.Set(true)
		hc.Settle()
		fdExpectFocus(t, hc, topItemRef, "OverlayLayerTop reopen")
		disableTarget.Set(true)
		openTop.Set(false)
		hc.Settle()
		fdExpectFocus(t, hc, t2Ref, "OverlayLayerTop restore roving fallback when delegated target disabled")
		assertNoVerifyErr(t, hc)
	})

	t.Run("respects active modal boundary on close", func(t *testing.T) {
		t.Parallel()
		bgHostRef, bgTargetRef := NewRef(), NewRef()
		modalHostRef, modalTargetRef, topItemRef := NewRef(), NewRef(), NewRef()
		openTop := NewState(false)
		triggerBg := NewState(false)
		modalPos := Point{X: 20, Y: 40}
		topPos := Point{X: 200, Y: 40}
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				trig := modalHostRef
				if triggerBg.Get(cx) {
					trig = bgHostRef
				}
				var topOv Element
				if openTop.Get(cx) {
					topOv = Overlay(OverlaySpec{
						Position:     &topPos,
						Layer:        OverlayLayerTop,
						TriggerRef:   trig,
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content: func(*Cx) Element {
							return fdBox(topItemRef, 60, 24).Focusable(true)
						},
					})
				}
				return Column(
					fdBox(bgHostRef, 80, 30).FocusDelegate(bgTargetRef).
						Child(fdBox(bgTargetRef, 30, 20).Focusable(true)),
					Overlay(OverlaySpec{
						Position:    &modalPos,
						Modal:       true,
						FocusOnOpen: true,
						Content: func(*Cx) Element {
							return fdBox(modalHostRef, 80, 30).FocusDelegate(modalTargetRef).
								Child(fdBox(modalTargetRef, 30, 20).Focusable(true))
						},
					}),
					topOv,
				)
			}),
		})
		fdExpectFocus(t, hc, modalTargetRef, "modal FocusOnOpen")

		// Modal-internal FocusDelegate host triggers OverlayLayerTop: closing restores modal target.
		openTop.Set(true)
		hc.Settle()
		fdExpectFocus(t, hc, topItemRef, "OverlayLayerTop above modal")
		openTop.Set(false)
		hc.Settle()
		fdExpectFocus(t, hc, modalTargetRef, "close restores modal delegate target")

		// Background FocusDelegate host blocked by active modal must not steal focus on close.
		triggerBg.Set(true)
		openTop.Set(true)
		hc.Settle()
		fdExpectFocus(t, hc, topItemRef, "OverlayLayerTop with background delegate trigger")
		openTop.Set(false)
		hc.Settle()
		fdExpectFocus(t, hc, modalTargetRef, "close stays inside active modal instead of blocked background delegate")
		assertNoVerifyErr(t, hc)
	})
}

package core

import (
	"errors"
	"reflect"
	"runtime/debug"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
)

var _ func(*Ref, *Cx) bool = (*Ref).FocusFirstInvalid

// --- fixtures ---------------------------------------------------------------

func ffBox(ref *Ref, id string) *DivElement {
	return Div().Ref(ref).ID(id).Style(NewStyle().Width(20).Height(20).Build())
}

func ffFocusable(ref *Ref, id string) *DivElement {
	return ffBox(ref, id).Focusable(true)
}

func ffInvalidSem(role SemanticRole, label string) Semantics {
	return NewSemantics().Role(role).Label(label).Invalid(true).Build()
}

func ffInvalidLeaf(ref *Ref, id string) Element {
	return WithSemantics(ffInvalidSem(RoleTextField, id), ffFocusable(ref, id))
}

func ffInvalidGroup(ref *Ref, id string, children ...Element) Element {
	return WithSemantics(ffInvalidSem(RoleGroup, id), Column(children...).Ref(ref).ID(id))
}

func ffForm(ref *Ref, id string, children ...Element) Element {
	return WithSemantics(NewSemantics().Role(RoleForm).Label(id).Build(), Column(children...).Ref(ref).ID(id))
}

func ffColumn(ref *Ref, id string, children ...Element) Element {
	return Column(children...).Ref(ref).ID(id)
}

func ffSetup(t *testing.T, root Element) (*headlessCore, *Cx) {
	t.Helper()
	hc := newOracleHeadless(t, corebridge.HeadlessConfig{Root: root})
	t.Cleanup(hc.Close)
	return hc, hc.win.pipeline.tree.baseCx()
}

type ffSnapshot struct {
	pending pendingFocusIntent
	seq     uint64
	node    NodeID
	visible bool
	errs    int
}

func ffTake(hc *headlessCore) ffSnapshot {
	return ffSnapshot{
		pending: hc.win.focus.pending,
		seq:     hc.win.focus.pendingSeq,
		node:    hc.win.focus.nodeID,
		visible: hc.win.focus.focusVisible,
		errs:    len(hc.Errors()),
	}
}

// ffExpectMiss asserts that FocusFirstInvalid reports false and leaves every
// focus-related observable untouched.
func ffExpectMiss(t *testing.T, hc *headlessCore, cx *Cx, scope *Ref, label string) {
	t.Helper()
	before := ffTake(hc)
	if scope.FocusFirstInvalid(cx) {
		t.Fatalf("%s: FocusFirstInvalid = true, want false", label)
	}
	if after := ffTake(hc); after != before {
		t.Fatalf("%s: side effects on miss: before=%+v after=%+v", label, before, after)
	}
}

// ffExpectHit asserts that FocusFirstInvalid queues exactly one request and
// that focus settles on want.
func ffExpectHit(t *testing.T, hc *headlessCore, cx *Cx, scope, want *Ref, label string) {
	t.Helper()
	before := ffTake(hc)
	if !scope.FocusFirstInvalid(cx) {
		t.Fatalf("%s: FocusFirstInvalid = false, want true", label)
	}
	if got := hc.win.focus.pendingSeq; got != before.seq+1 {
		t.Fatalf("%s: pendingSeq = %d, want %d", label, got, before.seq+1)
	}
	if p := hc.win.focus.pending; p.kind != focusIntentNode || !p.visible {
		t.Fatalf("%s: pending = %+v, want visible node intent", label, p)
	}
	hc.Settle()
	if got := hc.FocusedNode(); got != uint64(want.NodeID()) {
		t.Fatalf("%s: focused = %d, want %d", label, got, want.NodeID())
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("%s: VerifyIncremental: %v", label, err)
	}
}

// --- scope and phase guards -------------------------------------------------

func TestFormFocusRejectsInvalidScopeWithoutSideEffects(t *testing.T) {
	t.Parallel()

	bound, leaf, other, leafInner := NewRef(), NewRef(), NewRef(), NewRef()
	showLeaf := NewState(true)
	hc, cx := ffSetup(t, Func(func(c *Cx) Element {
		kids := []Element{ffFocusable(other, "other")}
		if showLeaf.Get(c) {
			kids = append(kids, ffColumn(leaf, "leaf-col", ffInvalidLeaf(leafInner, "leaf")))
		}
		return ffColumn(bound, "root", kids...)
	}))
	// Give the window a committed focus and a pending request to prove both survive.
	hc.win.requestFocusRef(other)
	hc.Settle()
	hc.win.requestFocusRef(other)

	var nilRef *Ref
	ffExpectMiss(t, hc, cx, nilRef, "nil scope")
	ffExpectMiss(t, hc, cx, NewRef(), "unbound scope")

	foreign := NewRef()
	hc3, cx3 := ffSetup(t, ffColumn(foreign, "root3", ffInvalidLeaf(NewRef(), "leaf3")))
	ffExpectMiss(t, hc, cx, foreign, "cross-window scope")
	if !foreign.FocusFirstInvalid(cx3) {
		t.Fatal("scope in its own window must still resolve")
	}

	showLeaf.Set(false)
	hc.win.focus.pending = pendingFocusIntent{}
	hc.Settle()
	ffExpectMiss(t, hc, cx, leaf, "stale scope after unmount")

	hc3.Close()
	before := len(hc3.closedErrors)
	if foreign.FocusFirstInvalid(cx3) {
		t.Fatal("closed window scope must return false")
	}
	if len(hc3.closedErrors) != before {
		t.Fatalf("closed window recorded errors: %v", hc3.closedErrors)
	}
	for _, err := range hc.Errors() {
		if errorsIsInvalidFocusTarget(err) {
			t.Fatalf("unexpected errInvalidFocusTarget: %v", err)
		}
	}
}

func errorsIsInvalidFocusTarget(err error) bool {
	return errors.Is(err, errInvalidFocusTarget)
}

func TestFormFocusPhaseGuard(t *testing.T) {
	t.Parallel()

	var nilRef *Ref
	var nilCx *Cx
	if nilRef.FocusFirstInvalid(nilCx) {
		t.Fatal("nil Cx must return false")
	}

	// No-window Cx: existing diagnostic, including for a nil scope.
	bareApp := NewApp()
	defer bareApp.closeApp()
	var bareErrs []error
	bareApp.OnError(func(err error) { bareErrs = append(bareErrs, err) })
	bareCx := newCx(bareApp)
	if nilRef.FocusFirstInvalid(bareCx) || NewRef().FocusFirstInvalid(bareCx) {
		t.Fatal("bare Cx must return false")
	}
	if len(bareErrs) != 2 {
		t.Fatalf("bare Cx errors = %v, want 2", bareErrs)
	}
	for _, err := range bareErrs {
		if !errorsIsNoWindow(err) {
			t.Fatalf("bare Cx error = %v, want errNoWindowForFocus", err)
		}
	}

	// Build phase rejection.
	ref, phaseLeaf := NewRef(), NewRef()
	checked := false
	hc, _ := ffSetup(t, Func(func(cx *Cx) Element {
		if !checked {
			checked = true
			func() {
				defer func() {
					if _, ok := recover().(lifecyclePhaseError); !ok {
						t.Error("FocusFirstInvalid during Build must panic with lifecyclePhaseError")
					}
				}()
				ref.FocusFirstInvalid(cx)
			}()
		}
		return ffColumn(ref, "root", ffInvalidLeaf(phaseLeaf, "leaf"))
	}))
	if !checked {
		t.Fatal("build guard did not run")
	}

	// VerifyReadOnly rejection.
	hc.app.withPhase(phaseVerifyReadOnly, func() {
		defer func() {
			if _, ok := recover().(lifecyclePhaseError); !ok {
				t.Error("FocusFirstInvalid in VerifyReadOnly must panic with lifecyclePhaseError")
			}
		}()
		ref.FocusFirstInvalid(hc.win.pipeline.tree.baseCx())
	})
}

func errorsIsNoWindow(err error) bool {
	return errors.Is(err, errNoWindowForFocus)
}

// --- traversal ---------------------------------------------------------------

func TestFormFocusPreordersInvalidControls(t *testing.T) {
	t.Parallel()

	rootRef, innerRef, scopeRef := NewRef(), NewRef(), NewRef()
	validA, invB, invC, invSelf := NewRef(), NewRef(), NewRef(), NewRef()
	hc, cx := ffSetup(t, ffColumn(rootRef, "root",
		ffFocusable(validA, "valid-a"),
		ffColumn(innerRef, "inner", ffInvalidLeaf(invB, "inv-b")),
		ffColumn(scopeRef, "scope-col", ffInvalidLeaf(invC, "inv-c")),
		WithSemantics(ffInvalidSem(RoleTextField, "self"), ffFocusable(invSelf, "self").Child(ffBox(nil, "self-child"))),
	))
	ffExpectHit(t, hc, cx, rootRef, invB, "document order from root")
	ffExpectHit(t, hc, cx, scopeRef, invC, "ordinary descendant scope")
	ffExpectHit(t, hc, cx, invSelf, invSelf, "scope root itself is a candidate")

	validRoot := NewRef()
	hcValid, cxValid := ffSetup(t, ffColumn(validRoot, "root-valid", ffFocusable(NewRef(), "only-valid")))
	ffExpectMiss(t, hcValid, cxValid, validRoot, "all controls valid")
}

func TestFormFocusInvalidCompoundPrefersInvalidDescendantThenFallback(t *testing.T) {
	t.Parallel()

	newSelectable := func(id string) Element { return Text(id).Selectable().ID(id) }
	cases := []struct {
		name  string
		build func(scope, want *Ref) Element
		miss  bool
	}{
		{"self legal", func(scope, want *Ref) Element {
			return ffColumn(scope, "s", WithSemantics(ffInvalidSem(RoleTextField, "x"), ffFocusable(want, "x").Child(ffFocusable(NewRef(), "x-child"))))
		}, false},
		{"invalid descendant beats earlier plain", func(scope, want *Ref) Element {
			return ffColumn(scope, "s", ffInvalidGroup(NewRef(), "g", ffFocusable(NewRef(), "plain"), ffInvalidLeaf(want, "inv")))
		}, false},
		{"focusable beats selectable fallback", func(scope, want *Ref) Element {
			return ffColumn(scope, "s", ffInvalidGroup(NewRef(), "g", newSelectable("sel"), ffFocusable(want, "btn")))
		}, false},
		{"selectable fallback when nothing focusable", func(scope, want *Ref) Element {
			return ffColumn(scope, "s", ffInvalidGroup(NewRef(), "g", Text("sel").Selectable().Ref(want).ID("sel")))
		}, false},
		{"compound fallback beats later invalid sibling", func(scope, want *Ref) Element {
			return ffColumn(scope, "s",
				ffInvalidGroup(NewRef(), "g", ffFocusable(want, "fallback")),
				ffInvalidLeaf(NewRef(), "later"))
		}, false},
		{"nested invalid root reports inner target", func(scope, want *Ref) Element {
			return ffColumn(scope, "s", ffInvalidGroup(NewRef(), "outer",
				ffFocusable(NewRef(), "plain"),
				ffInvalidGroup(NewRef(), "segmented", ffFocusable(NewRef(), "seg-plain"), ffInvalidLeaf(want, "seg-invalid"))))
		}, false},
		{"root without target continues with siblings", func(scope, want *Ref) Element {
			return ffColumn(scope, "s",
				ffInvalidGroup(NewRef(), "empty", ffBox(NewRef(), "inert")),
				ffInvalidLeaf(want, "next"))
		}, false},
		{"semantic disabled still hits", func(scope, want *Ref) Element {
			return ffColumn(scope, "s", WithSemantics(
				NewSemantics().Role(RoleTextField).Label("d").Invalid(true).Disabled(true).Build(),
				ffFocusable(want, "d")))
		}, false},
		{"pruned fallback candidates are skipped", func(scope, want *Ref) Element {
			return ffColumn(scope, "s", ffInvalidGroup(NewRef(), "g",
				ffFocusable(NewRef(), "off").Disabled(true), ffFocusable(want, "on")))
		}, false},
		{"barriers inside an invalid root are skipped", func(scope, want *Ref) Element {
			ovLeaf, formLeaf := NewRef(), NewRef()
			return ffColumn(scope, "s", ffInvalidGroup(NewRef(), "g",
				ffForm(NewRef(), "nested-form", ffFocusable(formLeaf, "form-leaf")),
				Overlay(OverlaySpec{Position: &Point{X: 3, Y: 3}, Content: func(*Cx) Element {
					return ffFocusable(ovLeaf, "ov-leaf")
				}}),
				ffFocusable(want, "after-barriers")))
		}, false},
		{"invalid descendant below a plain wrapper", func(scope, want *Ref) Element {
			return ffColumn(scope, "s", ffInvalidGroup(NewRef(), "g",
				ffColumn(NewRef(), "wrapper", ffInvalidLeaf(want, "deep"))))
		}, false},
		{"compound without any target misses", func(scope, want *Ref) Element {
			return ffColumn(scope, "s", ffInvalidGroup(NewRef(), "empty", ffBox(NewRef(), "inert")))
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scope, want := NewRef(), NewRef()
			hc, cx := ffSetup(t, tc.build(scope, want))
			if tc.miss {
				ffExpectMiss(t, hc, cx, scope, tc.name)
				return
			}
			ffExpectHit(t, hc, cx, scope, want, tc.name)
		})
	}

	t.Run("scope is RoleForm", func(t *testing.T) {
		t.Parallel()
		form, want := NewRef(), NewRef()
		hc, cx := ffSetup(t, ffForm(form, "form", ffInvalidLeaf(want, "in-form")))
		ffExpectHit(t, hc, cx, form, want, "form scope")
	})
}

func TestFormFocusStopsAtNestedRoleForm(t *testing.T) {
	t.Parallel()

	outer, inner := NewRef(), NewRef()
	innerLeaf, outerLeaf := NewRef(), NewRef()
	hasOuter := NewState(true)
	hc, cx := ffSetup(t, Func(func(c *Cx) Element {
		kids := []Element{ffForm(inner, "inner-form", ffInvalidLeaf(innerLeaf, "inner-leaf"))}
		if hasOuter.Get(c) {
			kids = append(kids, ffInvalidLeaf(outerLeaf, "outer-leaf"))
		}
		return ffColumn(outer, "outer", kids...)
	}))
	ffExpectHit(t, hc, cx, outer, outerLeaf, "outer sibling after nested form")
	ffExpectHit(t, hc, cx, inner, innerLeaf, "inner form as scope")
	hasOuter.Set(false)
	hc.Settle()
	ffExpectMiss(t, hc, cx, outer, "nested invalid must not be entered")
}

// --- roving normalization ----------------------------------------------------

func ffRadio(ref *Ref, id string) Element {
	return WithSemantics(ffInvalidSem(RoleRadio, id), ffFocusable(ref, id))
}

func TestFormFocusUsesCurrentRovingStopAndExcludeBoundary(t *testing.T) {
	t.Parallel()

	both := RovingOptions{Orientation: RovingBoth}

	t.Run("ActiveRef stop replaces first invalid radio", func(t *testing.T) {
		t.Parallel()
		scope, r1, r2, r3 := NewRef(), NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s", RovingGroup(
			RovingOptions{Orientation: RovingBoth, ActiveRef: r2},
			ffInvalidGroup(NewRef(), "radios", ffRadio(r1, "r1"), ffRadio(r2, "r2"), ffRadio(r3, "r3")))))
		ffExpectHit(t, hc, cx, scope, r2, "ActiveRef")
	})

	t.Run("RovingActive stop replaces first invalid radio", func(t *testing.T) {
		t.Parallel()
		scope, r1, r2, r3 := NewRef(), NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s", RovingGroup(both,
			ffInvalidGroup(NewRef(), "radios", ffRadio(r1, "r1"), ffRadio(r2, "r2"), RovingActive(ffRadio(r3, "r3"))))))
		ffExpectHit(t, hc, cx, scope, r3, "RovingActive")
	})

	t.Run("lastFocused stop", func(t *testing.T) {
		t.Parallel()
		scope, r1, r2, outside := NewRef(), NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(NewRef(), "root",
			ffFocusable(outside, "outside"),
			ffColumn(scope, "s", RovingGroup(both,
				ffInvalidGroup(NewRef(), "radios", ffRadio(r1, "r1"), ffRadio(r2, "r2"))))))
		focusRefAndSettle(hc, r2)
		focusRefAndSettle(hc, outside)
		ffExpectHit(t, hc, cx, scope, r2, "lastFocused")
	})

	t.Run("first legal slot", func(t *testing.T) {
		t.Parallel()
		scope, r1, r2 := NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s", RovingGroup(both,
			ffInvalidGroup(NewRef(), "radios",
				WithSemantics(ffInvalidSem(RoleRadio, "r1"), ffFocusable(NewRef(), "r1-off").Disabled(true)),
				ffRadio(r1, "r1"), ffRadio(r2, "r2")))))
		ffExpectHit(t, hc, cx, scope, r1, "first legal slot")
	})

	t.Run("nested invalid radio group inside valid toolbar", func(t *testing.T) {
		t.Parallel()
		scope, tb, r1, r2 := NewRef(), NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s", RovingGroup(
			RovingOptions{Orientation: RovingBoth, ActiveRef: tb},
			ffColumn(NewRef(), "toolbar",
				ffFocusable(tb, "tb"),
				RovingGroup(RovingOptions{Orientation: RovingBoth, ActiveRef: r2},
					ffInvalidGroup(NewRef(), "radios", ffRadio(r1, "r1"), ffRadio(r2, "r2")))))))
		ffExpectHit(t, hc, cx, scope, r2, "direct owner, not outermost toolbar")
	})

	t.Run("invalid checkbox inside valid toolbar keeps itself", func(t *testing.T) {
		t.Parallel()
		scope, tb, cb := NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s", RovingGroup(
			RovingOptions{Orientation: RovingBoth, ActiveRef: tb},
			ffColumn(NewRef(), "toolbar",
				WithSemantics(ffInvalidSem(RoleCheckbox, "cb"), ffFocusable(cb, "cb")),
				ffFocusable(tb, "tb")))))
		ffExpectHit(t, hc, cx, scope, cb, "valid outer group must not capture")
	})

	t.Run("valid help button stop is rejected inside invalid group", func(t *testing.T) {
		t.Parallel()
		scope, r1, r2, help := NewRef(), NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s", RovingGroup(
			RovingOptions{Orientation: RovingBoth, ActiveRef: help},
			ffInvalidGroup(NewRef(), "radios", ffRadio(r1, "r1"), ffRadio(r2, "r2"), ffFocusable(help, "help")))))
		ffExpectHit(t, hc, cx, scope, r1, "valid stop rejected")
	})

	t.Run("selectable-only group has no stop", func(t *testing.T) {
		t.Parallel()
		scope, text := NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s", RovingGroup(both,
			ffInvalidGroup(NewRef(), "g",
				WithSemantics(ffInvalidSem(RoleGroup, "t"), Text("t").Selectable().Ref(text).ID("t"))))))
		ffExpectHit(t, hc, cx, scope, text, "stop == nil keeps candidate")
	})

	t.Run("RovingExclude boundary", func(t *testing.T) {
		t.Parallel()
		scope, rx, r1 := NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s", RovingGroup(
			RovingOptions{Orientation: RovingBoth, ActiveRef: r1},
			ffInvalidGroup(NewRef(), "g", RovingExclude(ffRadio(rx, "rx")), ffRadio(r1, "r1")))))
		ffExpectHit(t, hc, cx, scope, rx, "excluded candidate keeps itself")
	})

	t.Run("plain fallback uses group inside invalid root", func(t *testing.T) {
		t.Parallel()
		scope, b1, b2 := NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s", ffInvalidGroup(NewRef(), "compound",
			RovingGroup(RovingOptions{Orientation: RovingBoth, ActiveRef: b2},
				ffColumn(NewRef(), "inner", ffFocusable(b1, "b1"), ffFocusable(b2, "b2"))))))
		ffExpectHit(t, hc, cx, scope, b2, "group inside root")
	})

	t.Run("plain fallback ignores group outside invalid root", func(t *testing.T) {
		t.Parallel()
		scope, b1, other := NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s", RovingGroup(
			RovingOptions{Orientation: RovingBoth, ActiveRef: other},
			ffColumn(NewRef(), "bar",
				ffInvalidGroup(NewRef(), "compound", ffFocusable(b1, "b1")),
				ffFocusable(other, "other")))))
		ffExpectHit(t, hc, cx, scope, b1, "group outside root")
	})

	t.Run("plain fallback without roving group", func(t *testing.T) {
		t.Parallel()
		scope, b1 := NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s", ffInvalidGroup(NewRef(), "compound", ffFocusable(b1, "b1"))))
		ffExpectHit(t, hc, cx, scope, b1, "no group")
	})

	t.Run("stop outside scope is rejected", func(t *testing.T) {
		t.Parallel()
		scope, c1, outside := NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, RovingGroup(
			RovingOptions{Orientation: RovingBoth, ActiveRef: outside},
			ffInvalidGroup(NewRef(), "radios",
				ffColumn(scope, "s", ffRadio(c1, "c1")),
				ffRadio(outside, "outside"))))
		ffExpectHit(t, hc, cx, scope, c1, "stop beyond scope")
	})

	t.Run("stop behind nested RoleForm is rejected", func(t *testing.T) {
		t.Parallel()
		scope, c1, hidden := NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s", RovingGroup(
			RovingOptions{Orientation: RovingBoth, ActiveRef: hidden},
			ffInvalidGroup(NewRef(), "radios",
				ffRadio(c1, "c1"),
				ffForm(NewRef(), "nested", ffRadio(hidden, "hidden"))))))
		ffExpectHit(t, hc, cx, scope, c1, "stop behind form")
	})

	t.Run("stop behind nested overlay is structurally ignored", func(t *testing.T) {
		t.Parallel()
		scope, c1, inOverlay := NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s", RovingGroup(
			RovingOptions{Orientation: RovingBoth, ActiveRef: inOverlay},
			ffInvalidGroup(NewRef(), "radios",
				ffRadio(c1, "c1"),
				Overlay(OverlaySpec{Position: &Point{X: 5, Y: 5}, Content: func(*Cx) Element {
					return ffRadio(inOverlay, "in-overlay")
				}})))))
		// isStrictRovingDescendant rejects a stop beyond an overlay host before
		// normalizeFormFocusTarget can reach formFocusReachable. The latter's
		// nested-overlay rejection is therefore a defensive helper branch that
		// this single-factor case cannot reach through the public API.
		ffExpectHit(t, hc, cx, scope, c1, "stop behind nested overlay")
	})

	t.Run("reachability helper rejects each single factor", func(t *testing.T) {
		t.Parallel()
		scope, inside, outside, inOverlay, inForm := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		hc, _ := ffSetup(t, ffColumn(NewRef(), "root",
			ffColumn(scope, "s",
				ffFocusable(inside, "inside"),
				Overlay(OverlaySpec{Position: &Point{X: 5, Y: 5}, Content: func(*Cx) Element {
					return ffFocusable(inOverlay, "in-overlay")
				}}),
				ffForm(NewRef(), "form", ffFocusable(inForm, "in-form"))),
			ffFocusable(outside, "outside")))
		tree := hc.liveTree()
		sNode := tree.arena.resolve(scope.NodeID())
		for _, tc := range []struct {
			name string
			ref  *Ref
			want bool
		}{
			{"inside", inside, true},
			{"scope itself", scope, true},
			{"beyond scope", outside, false},
			{"beyond nested overlay", inOverlay, false},
			{"beyond nested RoleForm", inForm, false},
		} {
			if got := formFocusReachable(sNode, tree.arena.resolve(tc.ref.NodeID())); got != tc.want {
				t.Fatalf("%s: formFocusReachable = %v, want %v", tc.name, got, tc.want)
			}
		}
		if formFocusReachable(sNode, nil) {
			t.Fatal("nil stop must be unreachable")
		}
	})
}

// --- pruning ----------------------------------------------------------------

func TestFormFocusPrunesHiddenDisabledAndBlocked(t *testing.T) {
	t.Parallel()

	hiddenStyle := NewStyle().Width(20).Height(20).Hidden(true).Build()
	cases := []struct {
		name string
		leaf func(ref *Ref) Element
	}{
		{"hidden", func(ref *Ref) Element {
			return WithSemantics(ffInvalidSem(RoleTextField, "h"), Div().Ref(ref).Focusable(true).Style(hiddenStyle).ID("h"))
		}},
		{"physically disabled", func(ref *Ref) Element {
			return WithSemantics(ffInvalidSem(RoleTextField, "d"), ffFocusable(ref, "d").Disabled(true))
		}},
		{"disabled ancestor", func(ref *Ref) Element {
			return Div().Disabled(true).Child(ffInvalidLeaf(ref, "da")).ID("da-host")
		}},
		{"focus excluded", func(ref *Ref) Element {
			return WithSemantics(ffInvalidSem(RoleTextField, "x"), ffFocusable(ref, "x").ExcludeFocus(true))
		}},
		{"not focusable", func(ref *Ref) Element {
			return WithSemantics(ffInvalidSem(RoleTextField, "n"), ffBox(ref, "n"))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scope := NewRef()
			hc, cx := ffSetup(t, ffColumn(scope, "s", tc.leaf(NewRef())))
			ffExpectMiss(t, hc, cx, scope, tc.name)
		})
	}

	t.Run("unmounted", func(t *testing.T) {
		t.Parallel()
		scope, gone := NewRef(), NewRef()
		show := NewState(true)
		hc, cx := ffSetup(t, Func(func(c *Cx) Element {
			return ffColumn(scope, "s", When(show.Get(c), ffInvalidLeaf(gone, "gone")))
		}))
		show.Set(false)
		hc.Settle()
		ffExpectMiss(t, hc, cx, scope, "unmounted leaf")
	})

	t.Run("dead node on search path skips to sibling", func(t *testing.T) {
		t.Parallel()
		scope, dead, want := NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s", ffInvalidLeaf(dead, "dead"), ffInvalidLeaf(want, "want")))
		deadNode := hc.liveTree().arena.resolve(dead.NodeID())
		if deadNode == nil {
			t.Fatal("dead candidate node not found")
		}
		before := ffTake(hc)
		deadNode.flags |= flagDead
		hit := scope.FocusFirstInvalid(cx)
		deadNode.flags &^= flagDead
		if !hit {
			t.Fatal("FocusFirstInvalid = false, want legal sibling after dead candidate")
		}
		if got := hc.win.focus.pendingSeq; got != before.seq+1 {
			t.Fatalf("pendingSeq = %d, want %d", got, before.seq+1)
		}
		if got := hc.win.focus.pending.nodeID; got != want.NodeID() {
			t.Fatalf("pending node = %d, want sibling %d", got, want.NodeID())
		}
		hc.Settle()
		if got := hc.FocusedNode(); got != uint64(want.NodeID()) {
			t.Fatalf("focused = %d, want sibling %d", got, want.NodeID())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("inactive overlay", func(t *testing.T) {
		t.Parallel()
		scope := NewRef()
		hc, cx := ffSetup(t, Overlay(OverlaySpec{AnchorRef: NewRef(), Content: func(*Cx) Element {
			return ffInvalidLeaf(NewRef(), "inactive-leaf")
		}}))
		tree := hc.liveTree()
		host := findOverlayHost(tree.rootNode())
		if host == nil || host.overlayCold().state != overlayInactive {
			t.Fatalf("overlay host = %v, want overlayInactive", host)
		}
		scope.bindToTree(tree, host.id)
		if tree.refs == nil {
			tree.refs = make(map[*Ref]NodeID)
		}
		tree.refs[scope] = host.id
		t.Cleanup(func() {
			delete(tree.refs, scope)
			scope.unbind()
		})
		ffExpectMiss(t, hc, cx, scope, "inactive overlay host")
	})

	t.Run("pass-through overlay is blocked", func(t *testing.T) {
		t.Parallel()
		scope, ptLeaf := NewRef(), NewRef()
		hc, cx := ffSetup(t, Overlay(OverlaySpec{PassThrough: true, Position: &Point{X: 1, Y: 1}, Content: func(*Cx) Element {
			return ffColumn(scope, "s", ffInvalidLeaf(ptLeaf, "pt"))
		}}))
		ffExpectMiss(t, hc, cx, scope, "pass-through host")
	})

	t.Run("modal blocks main tree but not its own content", func(t *testing.T) {
		t.Parallel()
		mainScope, modalScope, modalLeaf := NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(NewRef(), "root",
			ffColumn(mainScope, "main", ffInvalidLeaf(NewRef(), "main-leaf")),
			Overlay(OverlaySpec{Modal: true, ConsumeOutsideClick: true, Content: func(*Cx) Element {
				return ffColumn(modalScope, "modal", ffInvalidLeaf(modalLeaf, "modal-leaf"))
			}})))
		ffExpectMiss(t, hc, cx, mainScope, "outside an active modal")
		ffExpectHit(t, hc, cx, modalScope, modalLeaf, "inside the modal")
	})
}

func TestFormFocusOverlayRootAllowedNestedOverlaySkipped(t *testing.T) {
	t.Parallel()

	mainScope, overlayScope, mainLeaf, overlayLeaf := NewRef(), NewRef(), NewRef(), NewRef()
	showMain := NewState(true)
	hc, cx := ffSetup(t, Func(func(c *Cx) Element {
		kids := []Element{}
		if showMain.Get(c) {
			kids = append(kids, ffInvalidLeaf(mainLeaf, "main-leaf"))
		}
		kids = append(kids, Overlay(OverlaySpec{Position: &Point{X: 10, Y: 10}, Content: func(*Cx) Element {
			return ffColumn(overlayScope, "ov", ffInvalidLeaf(overlayLeaf, "ov-leaf"))
		}}))
		return ffColumn(mainScope, "main", kids...)
	}))
	ffExpectHit(t, hc, cx, mainScope, mainLeaf, "main tree scope")
	ffExpectHit(t, hc, cx, overlayScope, overlayLeaf, "scope inside overlay domain")
	showMain.Set(false)
	hc.Settle()
	ffExpectMiss(t, hc, cx, mainScope, "nested overlay must be skipped")

	tree := hc.liveTree()
	host := findOverlayHost(tree.rootNode())
	if host == nil {
		t.Fatal("overlay host not found")
	}
	if got := findFormFocusTarget(tree, host, host); got == nil || got.id != overlayLeaf.NodeID() {
		t.Fatalf("overlay host as scope resolved %v, want overlay leaf", got)
	}
}

// --- dynamic tree -----------------------------------------------------------

func TestFormFocusKeyedReorderMountUnmountAndOracle(t *testing.T) {
	t.Parallel()

	scope := NewRef()
	refs := map[string]*Ref{"a": NewRef(), "b": NewRef(), "c": NewRef()}
	order := NewState("abc")
	withOverlay := NewState(false)
	ovLeaf := NewRef()
	hc, cx := ffSetup(t, Func(func(c *Cx) Element {
		var kids []Element
		for _, r := range order.Get(c) {
			k := string(r)
			kids = append(kids, Keyed(k, ffInvalidLeaf(refs[k], "leaf-"+k)))
		}
		if withOverlay.Get(c) {
			kids = append(kids, Overlay(OverlaySpec{Position: &Point{X: 5, Y: 5}, Content: func(*Cx) Element {
				return ffInvalidLeaf(ovLeaf, "ov-leaf")
			}}))
		}
		return ffColumn(scope, "root", kids...)
	}))
	ffExpectHit(t, hc, cx, scope, refs["a"], "initial first")
	order.Set("cab")
	hc.Settle()
	ffExpectHit(t, hc, cx, scope, refs["c"], "after keyed reorder")
	order.Set("ab")
	hc.Settle()
	ffExpectHit(t, hc, cx, scope, refs["a"], "after unmount of c")
	order.Set("bc")
	hc.Settle()
	ffExpectHit(t, hc, cx, scope, refs["b"], "after mount of c and unmount of a")
	withOverlay.Set(true)
	hc.Settle()
	ffExpectHit(t, hc, cx, scope, refs["b"], "overlay mounted")
	order.Set("")
	hc.Settle()
	ffExpectMiss(t, hc, cx, scope, "only nested overlay leaf remains")
	withOverlay.Set(false)
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestFormFocusTrueMeansQueuedNotSettled(t *testing.T) {
	t.Parallel()

	scope, target, other, later := NewRef(), NewRef(), NewRef(), NewRef()
	innerScope := NewRef()
	disabled := NewState(false)
	asForm := NewState(false)
	reorder := NewState(false)
	hc, cx := ffSetup(t, Func(func(c *Cx) Element {
		leaf := WithSemantics(ffInvalidSem(RoleTextField, "t"), ffFocusable(target, "t").Disabled(disabled.Get(c)))
		var kids []Element
		if reorder.Get(c) {
			kids = []Element{ffFocusable(later, "later"), Keyed("t", leaf)}
		} else {
			kids = []Element{Keyed("t", leaf), ffFocusable(later, "later")}
		}
		inner := ffColumn(innerScope, "inner", kids...)
		if asForm.Get(c) {
			inner = ffForm(innerScope, "inner", kids...)
		}
		return ffColumn(other, "other", ffColumn(scope, "s", inner))
	}))

	// true means queued: committed focus is untouched until the next frame.
	before := hc.FocusedNode()
	if !scope.FocusFirstInvalid(cx) {
		t.Fatal("expected queued target")
	}
	if hc.FocusedNode() != before || hc.win.focus.pending.kind != focusIntentNode {
		t.Fatalf("true must only mean queued: focus=%d pending=%+v", hc.FocusedNode(), hc.win.focus.pending)
	}
	hc.Frame()
	if hc.FocusedNode() != uint64(target.NodeID()) {
		t.Fatalf("focus after frame = %d, want %d", hc.FocusedNode(), target.NodeID())
	}

	// A later request supersedes the queued one.
	focusRefAndSettle(hc, other)
	if !scope.FocusFirstInvalid(cx) {
		t.Fatal("expected queued target")
	}
	later.Focus(cx)
	hc.Settle()
	if hc.FocusedNode() != uint64(later.NodeID()) {
		t.Fatalf("superseded focus = %d, want %d", hc.FocusedNode(), later.NodeID())
	}

	// The queued request keeps following its NodeID across keyed migration and
	// role changes; the nested-form barrier only applies at lookup time.
	for _, flip := range []*State[bool]{reorder, asForm} {
		focusRefAndSettle(hc, later)
		if !scope.FocusFirstInvalid(cx) {
			t.Fatal("expected queued target")
		}
		flip.Set(true)
		hc.Settle()
		if hc.FocusedNode() != uint64(target.NodeID()) {
			t.Fatalf("focus after migration = %d, want %d", hc.FocusedNode(), target.NodeID())
		}
	}

	asForm.Set(false)
	reorder.Set(false)
	hc.Settle()

	// A target that becomes unfocusable before settlement keeps the previous focus.
	focusRefAndSettle(hc, later)
	if !scope.FocusFirstInvalid(cx) {
		t.Fatal("expected queued target")
	}
	disabled.Set(true)
	hc.Settle()
	if hc.FocusedNode() != uint64(later.NodeID()) {
		t.Fatalf("focus after target disabled = %d, want previous %d", hc.FocusedNode(), later.NodeID())
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestFormFocusReadsOnlyCommittedInvalid(t *testing.T) {
	t.Parallel()

	scope, leaf := NewRef(), NewRef()
	invalid := NewState(false)
	hc, cx := ffSetup(t, Func(func(c *Cx) Element {
		el := ffFocusable(leaf, "leaf")
		if invalid.Get(c) {
			return ffColumn(scope, "s", WithSemantics(ffInvalidSem(RoleTextField, "leaf"), el))
		}
		return ffColumn(scope, "s", el)
	}))
	invalid.Set(true)
	ffExpectMiss(t, hc, cx, scope, "same callback declaration is not committed yet")
	hc.Settle()
	ffExpectHit(t, hc, cx, scope, leaf, "after commit")
}

func TestFormFocusFalsePreservesPendingFocus(t *testing.T) {
	t.Parallel()

	scope, holder, plain := NewRef(), NewRef(), NewRef()
	hc, cx := ffSetup(t, ffColumn(NewRef(), "root",
		ffFocusable(holder, "holder"),
		ffColumn(scope, "valid-only", ffFocusable(plain, "plain")),
		ffColumn(NewRef(), "empty-compound-host", ffInvalidGroup(NewRef(), "empty", ffBox(NewRef(), "inert")))))
	focusRefAndSettle(hc, holder)
	plain.Focus(cx)

	ffExpectMiss(t, hc, cx, scope, "all valid")
	ffExpectMiss(t, hc, cx, NewRef(), "unbound")

	emptyScope := NewRef()
	hcEmpty, cxEmpty := ffSetup(t, ffColumn(emptyScope, "s", ffInvalidGroup(NewRef(), "compound", ffBox(NewRef(), "inert"))))
	hcEmpty.win.requestFocusNode(hcEmpty.win.pipeline.tree.rootNode().id)
	ffExpectMiss(t, hcEmpty, cxEmpty, emptyScope, "invalid compound without legal targets")
}

// --- focus delegate ---------------------------------------------------------

func ffInvalidDelegateHost(ref, target *Ref, id string, children ...Element) *DivElement {
	return Div(children...).Ref(ref).ID(id).FocusDelegate(target)
}

func TestFormFocusFocusDelegate(t *testing.T) {
	t.Parallel()

	t.Run("delegates over earlier plain child and multi-hop chain", func(t *testing.T) {
		t.Parallel()
		scope, host, mid, plainA, targetB := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s",
			WithSemantics(ffInvalidSem(RoleGroup, "compound"),
				ffInvalidDelegateHost(host, targetB, "host",
					ffFocusable(plainA, "plain-a"),
					ffFocusable(targetB, "target-b")))))
		ffExpectHit(t, hc, cx, scope, targetB, "single-hop delegate beats earlier plain child")

		scope2, host2, plainA2, targetB2 := NewRef(), NewRef(), NewRef(), NewRef()
		hc2, cx2 := ffSetup(t, ffColumn(scope2, "s2",
			WithSemantics(ffInvalidSem(RoleGroup, "compound2"),
				ffInvalidDelegateHost(host2, mid, "host2",
					ffFocusable(plainA2, "plain-a2"),
					ffInvalidDelegateHost(mid, targetB2, "mid",
						ffFocusable(targetB2, "target-b2"))))))
		ffExpectHit(t, hc2, cx2, scope2, targetB2, "multi-hop delegate chain")
	})

	t.Run("self-focusable invalid host wins over delegate", func(t *testing.T) {
		t.Parallel()
		scope, host, targetB := NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s",
			WithSemantics(ffInvalidSem(RoleGroup, "self-host"),
				ffInvalidDelegateHost(host, targetB, "host",
					ffFocusable(targetB, "target-b")).Focusable(true))))
		ffExpectHit(t, hc, cx, scope, host, "self focusable host wins")
	})

	t.Run("pruned delegate host skips to next invalid sibling without falling back", func(t *testing.T) {
		t.Parallel()
		scope, host, plainA, targetB, sibC := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s",
			WithSemantics(ffInvalidSem(RoleGroup, "pruned-host"),
				ffInvalidDelegateHost(host, targetB, "host",
					ffFocusable(plainA, "plain-a"),
					ffFocusable(targetB, "target-b")).Disabled(true)),
			ffInvalidLeaf(sibC, "sib-c")))
		ffExpectHit(t, hc, cx, scope, sibC, "pruned delegate host skips to sibling")
	})

	t.Run("disabled or unmounted delegate target skips plain child to next invalid sibling or misses", func(t *testing.T) {
		t.Parallel()
		scope, holder, host, plainA, targetB, sibC := NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		disableB := NewState(true)
		mountB := NewState(true)
		showC := NewState(true)
		hc, cx := ffSetup(t, Func(func(c *Cx) Element {
			hostKids := []Element{ffFocusable(plainA, "plain-a")}
			if mountB.Get(c) {
				hostKids = append(hostKids, ffFocusable(targetB, "target-b").Disabled(disableB.Get(c)))
			}
			kids := []Element{
				ffFocusable(holder, "holder"),
				WithSemantics(ffInvalidSem(RoleGroup, "host"),
					ffInvalidDelegateHost(host, targetB, "host", hostKids...)),
			}
			if showC.Get(c) {
				kids = append(kids, ffInvalidLeaf(sibC, "sib-c"))
			}
			return ffColumn(scope, "s", kids...)
		}))
		focusRefAndSettle(hc, holder)
		ffExpectHit(t, hc, cx, scope, sibC, "disabled delegate target skips plain child A to sibling C")

		focusRefAndSettle(hc, holder)
		disableB.Set(false)
		mountB.Set(false)
		hc.Settle()
		ffExpectHit(t, hc, cx, scope, sibC, "unmounted delegate target skips plain child A to sibling C")

		focusRefAndSettle(hc, holder)
		showC.Set(false)
		hc.Settle()
		ffExpectMiss(t, hc, cx, scope, "dangling delegate with no valid sibling returns false without side effects")
	})

	t.Run("nested invalid delegate host and nested RoleForm barrier reject without falling back to A", func(t *testing.T) {
		t.Parallel()
		scope, outer, outerPlain, inner, innerA, innerB, sibC := NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		disableB := NewState(false)
		showC := NewState(true)
		hc, cx := ffSetup(t, Func(func(c *Cx) Element {
			kids := []Element{
				ffFocusable(outerPlain, "outer-plain"),
				WithSemantics(ffInvalidSem(RoleGroup, "inner"),
					ffInvalidDelegateHost(inner, innerB, "inner",
						ffFocusable(innerA, "inner-a"),
						ffFocusable(innerB, "inner-b").Disabled(disableB.Get(c)))),
			}
			if showC.Get(c) {
				kids = append(kids, ffInvalidLeaf(sibC, "sib-c"))
			}
			return ffColumn(scope, "s", ffInvalidGroup(outer, "outer", kids...))
		}))
		ffExpectHit(t, hc, cx, scope, innerB, "nested invalid delegate target reachable")
		disableB.Set(true)
		hc.Settle()
		ffExpectHit(t, hc, cx, scope, sibC, "failed nested delegate skips inner-a to sibling C")
		showC.Set(false)
		hc.Settle()
		ffExpectHit(t, hc, cx, scope, outerPlain, "outer compound falls back to outer-plain, never inner-a")

		// Nested RoleForm boundary: delegate target lives inside a nested RoleForm
		// under the invalid delegate host. resolveFocusTargetUnblockedByModal resolves
		// it as a same-layer descendant, and formFocusReachable must reject it without
		// falling back to earlier plain child A.
		fScope, fHolder, fHost, fPlainA, fNestedForm, fNestedTarget, fSibC := NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		showFormSib := NewState(true)
		hcForm, cxForm := ffSetup(t, Func(func(c *Cx) Element {
			kids := []Element{
				ffFocusable(fHolder, "holder"),
				WithSemantics(ffInvalidSem(RoleGroup, "host"),
					ffInvalidDelegateHost(fHost, fNestedTarget, "host",
						ffFocusable(fPlainA, "plain-a"),
						ffForm(fNestedForm, "nested-form", ffFocusable(fNestedTarget, "nested-target")))),
			}
			if showFormSib.Get(c) {
				kids = append(kids, ffInvalidLeaf(fSibC, "sib-c"))
			}
			return ffColumn(fScope, "s", kids...)
		}))
		focusRefAndSettle(hcForm, fHolder)
		ffExpectHit(t, hcForm, cxForm, fScope, fSibC, "delegate into nested RoleForm skips plain A to sibling C")
		focusRefAndSettle(hcForm, fHolder)
		showFormSib.Set(false)
		hcForm.Settle()
		ffExpectMiss(t, hcForm, cxForm, fScope, "delegate into nested RoleForm with no sibling returns false")
	})

	t.Run("roving group normalization respects invalid delegate root boundary", func(t *testing.T) {
		t.Parallel()
		// Inner roving group inside the invalid delegate host normalizes to current stop.
		scope, host, plainA, item1, item2 := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		hc, cx := ffSetup(t, ffColumn(scope, "s",
			WithSemantics(ffInvalidSem(RoleGroup, "host"),
				ffInvalidDelegateHost(host, item1, "host",
					ffFocusable(plainA, "plain-a"),
					RovingGroup(RovingOptions{Orientation: RovingBoth, ActiveRef: item2},
						ffColumn(NewRef(), "inner-roving",
							ffFocusable(item1, "item1"),
							ffFocusable(item2, "item2")))))))
		ffExpectHit(t, hc, cx, scope, item2, "delegated target normalizes to inner roving stop")

		// Inner roving stop behind a nested RoleForm is rejected and keeps delegated item1.
		scopeForm, hostForm, item1Form, hiddenStop := NewRef(), NewRef(), NewRef(), NewRef()
		hcForm, cxForm := ffSetup(t, ffColumn(scopeForm, "s",
			WithSemantics(ffInvalidSem(RoleGroup, "host"),
				ffInvalidDelegateHost(hostForm, item1Form, "host",
					RovingGroup(RovingOptions{Orientation: RovingBoth, ActiveRef: hiddenStop},
						ffColumn(NewRef(), "inner-roving",
							ffFocusable(item1Form, "item1"),
							ffForm(NewRef(), "nested-form", ffFocusable(hiddenStop, "hidden-stop"))))))))
		ffExpectHit(t, hcForm, cxForm, scopeForm, item1Form, "inner roving stop in nested RoleForm keeps delegated target")

		// Outer roving group enclosing the invalid delegate host must not escape root.
		scopeOut, hostOut, targetB, otherStop := NewRef(), NewRef(), NewRef(), NewRef()
		hcOut, cxOut := ffSetup(t, ffColumn(scopeOut, "s",
			RovingGroup(RovingOptions{Orientation: RovingBoth, ActiveRef: otherStop},
				ffColumn(NewRef(), "outer-roving",
					WithSemantics(ffInvalidSem(RoleGroup, "host"),
						ffInvalidDelegateHost(hostOut, targetB, "host",
							ffFocusable(targetB, "target-b"))),
					ffFocusable(otherStop, "other-stop")))))
		ffExpectHit(t, hcOut, cxOut, scopeOut, targetB, "outer roving group must not steal delegated target")

		// Invalid delegated target inside an invalid roving host must not be
		// hijacked by a valid (non-invalid) roving stop such as helpBtn.
		scopeA, hostA, r1, helpBtn := NewRef(), NewRef(), NewRef(), NewRef()
		hcA, cxA := ffSetup(t, ffColumn(scopeA, "s",
			RovingGroup(RovingOptions{Orientation: RovingBoth, ActiveRef: helpBtn},
				WithSemantics(ffInvalidSem(RoleRadioGroup, "radios"),
					ffInvalidDelegateHost(hostA, r1, "radios",
						ffRadio(r1, "r1"),
						ffFocusable(helpBtn, "help"))))))
		ffExpectHit(t, hcA, cxA, scopeA, r1, "invalid delegated target rejects valid stop in invalid roving host")

		// Invalid delegated target inside a valid inner toolbar roving group must
		// keep itself instead of jumping to a valid toolbar stop.
		scopeB, hostB, cb, tbBtn := NewRef(), NewRef(), NewRef(), NewRef()
		hcB, cxB := ffSetup(t, ffColumn(scopeB, "s",
			WithSemantics(ffInvalidSem(RoleGroup, "compound"),
				ffInvalidDelegateHost(hostB, cb, "compound",
					RovingGroup(RovingOptions{Orientation: RovingBoth, ActiveRef: tbBtn},
						ffColumn(NewRef(), "toolbar",
							WithSemantics(ffInvalidSem(RoleCheckbox, "cb"), ffFocusable(cb, "cb")),
							ffFocusable(tbBtn, "tb")))))))
		ffExpectHit(t, hcB, cxB, scopeB, cb, "invalid delegated target rejects stop in valid inner roving toolbar")
	})

	t.Run("delegate into nested overlay or unfocusable roving group counts as miss without falling back", func(t *testing.T) {
		t.Parallel()
		// Delegate pointing into a nested overlay misses without falling back to A.
		ovScope, ovHolder, ovHost, ovPlainA, ovTarget, ovSibC := NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		showOvSib := NewState(true)
		ovPos := Point{X: 10, Y: 10}
		hcOv, cxOv := ffSetup(t, Func(func(c *Cx) Element {
			kids := []Element{
				ffFocusable(ovHolder, "holder"),
				WithSemantics(ffInvalidSem(RoleGroup, "host"),
					ffInvalidDelegateHost(ovHost, ovTarget, "host",
						ffFocusable(ovPlainA, "plain-a"),
						Overlay(OverlaySpec{Position: &ovPos, Content: func(*Cx) Element {
							return ffFocusable(ovTarget, "ov-target")
						}}))),
			}
			if showOvSib.Get(c) {
				kids = append(kids, ffInvalidLeaf(ovSibC, "sib-c"))
			}
			return ffColumn(ovScope, "s", kids...)
		}))
		focusRefAndSettle(hcOv, ovHolder)
		ffExpectHit(t, hcOv, cxOv, ovScope, ovSibC, "delegate into nested overlay skips plain A to sibling C")
		focusRefAndSettle(hcOv, ovHolder)
		showOvSib.Set(false)
		hcOv.Settle()
		ffExpectMiss(t, hcOv, cxOv, ovScope, "delegate into nested overlay with no sibling returns false")

		// Delegate pointing directly at an unfocusable RovingGroup container itself
		// misses without falling back to earlier plain child A.
		rgScope, rgHolder, rgHost, rgPlainA, rgGroup, rgItem, rgSibC := NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		showRgSib := NewState(true)
		hcRg, cxRg := ffSetup(t, Func(func(c *Cx) Element {
			kids := []Element{
				ffFocusable(rgHolder, "holder"),
				WithSemantics(ffInvalidSem(RoleGroup, "host"),
					ffInvalidDelegateHost(rgHost, rgGroup, "host",
						ffFocusable(rgPlainA, "plain-a"),
						RovingGroup(RovingOptions{Orientation: RovingBoth},
							ffColumn(rgGroup, "roving-group", ffFocusable(rgItem, "rg-item"))))),
			}
			if showRgSib.Get(c) {
				kids = append(kids, ffInvalidLeaf(rgSibC, "sib-c"))
			}
			return ffColumn(rgScope, "s", kids...)
		}))
		focusRefAndSettle(hcRg, rgHolder)
		ffExpectHit(t, hcRg, cxRg, rgScope, rgSibC, "delegate to unfocusable roving group skips plain A to sibling C")
		focusRefAndSettle(hcRg, rgHolder)
		showRgSib.Set(false)
		hcRg.Settle()
		ffExpectMiss(t, hcRg, cxRg, rgScope, "delegate to unfocusable roving group with no sibling returns false")
	})
}

func TestFormFocusFocusDelegateZeroAllocs(t *testing.T) {
	if raceDetectorEnabled() {
		t.Skip("allocation counts are not meaningful under the race detector")
	}
	hitScope, missScope, targetB, dangling := NewRef(), NewRef(), NewRef(), NewRef()
	hc, cx := ffSetup(t, ffColumn(NewRef(), "root",
		ffColumn(hitScope, "hit",
			WithSemantics(ffInvalidSem(RoleGroup, "host-hit"),
				ffInvalidDelegateHost(NewRef(), targetB, "host-hit",
					ffFocusable(NewRef(), "plain-a"),
					ffFocusable(targetB, "target-b")))),
		ffColumn(missScope, "miss",
			WithSemantics(ffInvalidSem(RoleGroup, "host-miss"),
				ffInvalidDelegateHost(NewRef(), dangling, "host-miss",
					ffFocusable(NewRef(), "plain-b"))))))
	hc.win.requestFocusRef(targetB)
	hc.Settle()
	for range 3 {
		hitScope.FocusFirstInvalid(cx)
		missScope.FocusFirstInvalid(cx)
	}
	if allocs := testing.AllocsPerRun(1000, func() {
		if !hitScope.FocusFirstInvalid(cx) {
			t.Fatal("expected delegated hit")
		}
	}); allocs != 0 {
		t.Fatalf("delegated FocusFirstInvalid hit allocs/op = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(1000, func() {
		if missScope.FocusFirstInvalid(cx) {
			t.Fatal("expected dangling delegate miss")
		}
	}); allocs != 0 {
		t.Fatalf("dangling delegate FocusFirstInvalid miss allocs/op = %v, want 0", allocs)
	}
}

// --- sizes and allocations --------------------------------------------------

func fieldNames(t reflect.Type) []string {
	var names []string
	for f := range t.Fields() {
		names = append(names, f.Name)
	}
	return names
}

func TestFormFocusZeroAllocsAndHotStructSizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(RenderNode{}); got != 168 {
			t.Fatalf("sizeof(RenderNode) = %d, want 168", got)
		}
		if got := unsafe.Sizeof(semanticsSpec{}); got != 368 {
			t.Fatalf("sizeof(semanticsSpec) = %d, want 368", got)
		}
	}
	// Zero new fields on the state structures this feature reads or queues into.
	want := map[reflect.Type][]string{
		reflect.TypeFor[focusState]():         {"nodeID", "focusVisible", "lastInputKeyboard", "focusedDivHasPaste", "pending", "pendingSeq", "pendingRovingActivate", "overlayStack", "snap", "activeEdit", "deferred", "nextPasteEpoch"},
		reflect.TypeFor[pendingFocusIntent](): {"kind", "source", "nodeID", "ref", "visible"},
		reflect.TypeFor[rovingCold]():         {"opts", "lastFocused"},
	}
	for typ, names := range want {
		if got := fieldNames(typ); !reflect.DeepEqual(got, names) {
			t.Fatalf("%s fields = %v, want %v", typ.Name(), got, names)
		}
	}
	wantCold := []string{"slotIndex", "hasSlotIndex", "hasKey", "flowPath", "key", "globalKey", "explicitID", "scopeIDs", "inEachRow", "eachRowKey", "eachRowScopePos", "virtualRowKind", "virtualRowIdx", "virtualRowKey", "ref", "styleChain", "paintBindings", "dynStyle", "anim", "text", "textLink", "editable", "canvas", "comp", "compType", "propsType", "buildFn", "buildSub", "envScopes", "theme", "eachMap", "boundary", "overlay", "interact", "roving", "semantics", "scroll", "virtual", "overflow", "observer", "pinnedRow", "layoutBuilder"}
	if got := fieldNames(reflect.TypeFor[nodeCold]()); !reflect.DeepEqual(got, wantCold) {
		t.Fatalf("nodeCold fields = %v, want %v", got, wantCold)
	}

	if raceDetectorEnabled() {
		t.Skip("allocation counts are not meaningful under the race detector")
	}
	scope, leaf := NewRef(), NewRef()
	okScope := NewRef()
	hc, cx := ffSetup(t, ffColumn(NewRef(), "root",
		ffColumn(okScope, "ok", ffInvalidGroup(NewRef(), "g", ffFocusable(NewRef(), "plain"), ffInvalidLeaf(leaf, "leaf"))),
		ffColumn(scope, "valid", ffFocusable(NewRef(), "valid"))))
	hc.win.requestFocusRef(leaf)
	hc.Settle()
	for range 3 {
		okScope.FocusFirstInvalid(cx)
		scope.FocusFirstInvalid(cx)
	}
	if allocs := testing.AllocsPerRun(1000, func() {
		if !okScope.FocusFirstInvalid(cx) {
			t.Fatal("expected hit")
		}
	}); allocs != 0 {
		t.Fatalf("successful FocusFirstInvalid allocs/op = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(1000, func() {
		if scope.FocusFirstInvalid(cx) {
			t.Fatal("expected miss")
		}
	}); allocs != 0 {
		t.Fatalf("failing FocusFirstInvalid allocs/op = %v, want 0", allocs)
	}
}

func raceDetectorEnabled() bool {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return false
	}
	for _, s := range info.Settings {
		if s.Key == "-race" {
			return s.Value == "true"
		}
	}
	return false
}

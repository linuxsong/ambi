package core

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/text"
)

func r9Box(id string, w float32) Element {
	return Div().ID(id).Style(NewStyle().Width(w).Height(10).Build())
}

type r9Comp struct {
	id   string
	read func(rc ReadContext) float32
}

func (c *r9Comp) Build(cx *Cx) Element { return r9Box(c.id, c.read(cx)) }

func r9Mount(id string, read func(rc ReadContext) float32) Element {
	return Mount(func(*InitContext) *r9Comp { return &r9Comp{id: id, read: read} })
}

func r9Func(id string, read func(cx *Cx) float32) Element {
	return Func(func(cx *Cx) Element { return r9Box(id, read(cx)) })
}

// r9LB wraps body in a LayoutBuilder whose constraints never change, so any
// descendant-only update is applied by Path 2 and never re-runs the builder.
func r9LB(builds *int, body func(cx *Cx) Element) Element {
	return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
		if !IsVerifyReadOnly(cx) {
			*builds++
		}
		return body(cx)
	}).ID("lb").Style(NewStyle().Width(200).Height(100).Build())
}

type r9Step struct {
	name string
	act  func()
	want map[string]float32
}

type r9Scenario struct {
	name     string
	root     Element
	lbBuilds *int
	steps    []r9Step
}

// r9RunChangingFrame applies act and runs exactly one frame. It deliberately
// reads lastVerifyErr before any further Frame() so an idle frame cannot
// overwrite the changing frame's verdict.
func r9RunChangingFrame(t *testing.T, hc *headlessCore, label string, act func()) {
	t.Helper()
	hc.Run(func(any) { act() })
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("%s: changing frame oracle mismatch: %v", label, err)
	}
	if errs := hc.Errors(); len(errs) != 0 {
		t.Fatalf("%s: changing frame errors: %v", label, errs)
	}
}

func r9RunScenario(t *testing.T, sc r9Scenario) {
	t.Helper()
	hc := newLBHeadless(t, sc.root, 240, 160, true)
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("mount frame oracle mismatch: %v", err)
	}
	if *sc.lbBuilds != 1 {
		t.Fatalf("mount LayoutBuilder builds = %d, want 1", *sc.lbBuilds)
	}
	for _, st := range sc.steps {
		r9RunChangingFrame(t, hc, st.name, st.act)
		for id, want := range st.want {
			info, err := hc.Inspect(id)
			if err != nil {
				t.Fatalf("%s: inspect %q: %v", st.name, id, err)
			}
			if info.Bounds.Width != want {
				t.Fatalf("%s: %q width = %v, want %v", st.name, id, info.Bounds.Width, want)
			}
		}
	}
	// Every step is a descendant-only update: the builder body must never re-run.
	if *sc.lbBuilds != 1 {
		t.Fatalf("LayoutBuilder builds = %d, want 1 (Path 2 only)", *sc.lbBuilds)
	}
}

func r9Scenarios() []r9Scenario {
	var out []r9Scenario
	add := func(name string, mk func(builds *int) (Element, []r9Step)) {
		builds := new(int)
		root, steps := mk(builds)
		out = append(out, r9Scenario{name: name, root: Column(root).Style(NewStyle().Width(240).Height(160).Build()), lbBuilds: builds, steps: steps})
	}
	col := func(children ...Element) Element {
		return Column(children...).Style(NewStyle().Width(200).Height(100).Build())
	}

	add("func_dirty_and_clean_sibling", func(b *int) (Element, []r9Step) {
		s1, s2 := NewState(float32(20)), NewState(float32(20))
		lb := r9LB(b, func(*Cx) Element {
			return col(
				r9Func("f1", func(cx *Cx) float32 { return s1.Get(cx) }),
				r9Func("f2", func(cx *Cx) float32 { return s2.Get(cx) }),
			)
		})
		return lb, []r9Step{
			{"f1 dirty", func() { s1.Set(40) }, map[string]float32{"f1": 40, "f2": 20}},
			{"f2 dirty", func() { s2.Set(50) }, map[string]float32{"f1": 40, "f2": 50}},
			{"both dirty", func() { s1.Set(21); s2.Set(22) }, map[string]float32{"f1": 21, "f2": 22}},
		}
	})

	add("component_dirty_and_clean_sibling", func(b *int) (Element, []r9Step) {
		s1, s2 := NewState(float32(20)), NewState(float32(20))
		lb := r9LB(b, func(*Cx) Element {
			return col(
				r9Mount("c1", func(rc ReadContext) float32 { return s1.Get(rc) }),
				r9Mount("c2", func(rc ReadContext) float32 { return s2.Get(rc) }),
			)
		})
		return lb, []r9Step{
			{"c1 dirty", func() { s1.Set(30) }, map[string]float32{"c1": 30, "c2": 20}},
			{"c2 dirty", func() { s2.Set(35) }, map[string]float32{"c1": 30, "c2": 35}},
		}
	})

	add("component_and_func_check_clean_and_check_dirty", func(b *int) (Element, []r9Step) {
		src := NewState(0)
		big := NewComputed(func(rc ReadContext) bool { return src.Get(rc) >= 10 })
		pick := func(rc ReadContext) float32 {
			if big.Get(rc) {
				return 40
			}
			return 20
		}
		lb := r9LB(b, func(*Cx) Element {
			return col(
				r9Mount("cc", pick),
				r9Func("cf", func(cx *Cx) float32 { return pick(cx) }),
			)
		})
		return lb, []r9Step{
			{"check->clean (stays small)", func() { src.Set(5) }, map[string]float32{"cc": 20, "cf": 20}},
			{"check->dirty (becomes big)", func() { src.Set(20) }, map[string]float32{"cc": 40, "cf": 40}},
			{"check->clean (stays big)", func() { src.Set(30) }, map[string]float32{"cc": 40, "cf": 40}},
			{"check->dirty (small again)", func() { src.Set(2) }, map[string]float32{"cc": 20, "cf": 20}},
		}
	})

	add("error_boundary_body_and_fallback", func(b *int) (Element, []r9Step) {
		bodyW, innerW := NewState(float32(20)), NewState(float32(20))
		fail, fbW := NewState(false), NewState(float32(20))
		healthy := ErrorBoundary(func(cx *Cx) Element {
			return Column(
				r9Box("b-body", bodyW.Get(cx)),
				r9Func("b-inner", func(cx *Cx) float32 { return innerW.Get(cx) }),
			)
		}, func(error, func()) Element { return r9Box("b-unused", 1) })
		failing := ErrorBoundary(func(cx *Cx) Element {
			if fail.Get(cx) {
				panic("r9 boom")
			}
			return r9Box("x-ok", 20)
		}, func(error, func()) Element {
			return r9Func("x-fb", func(cx *Cx) float32 { return fbW.Get(cx) })
		})
		lb := r9LB(b, func(*Cx) Element { return col(healthy, failing) })
		return lb, []r9Step{
			{"boundary body dirty", func() { bodyW.Set(40) }, map[string]float32{"b-body": 40, "b-inner": 20}},
			{"boundary descendant dirty only", func() { innerW.Set(45) }, map[string]float32{"b-body": 40, "b-inner": 45}},
			{"boundary enters fallback in Path 2", func() { fail.Set(true) }, map[string]float32{"x-fb": 20}},
			{"fallback descendant dirty only", func() { fbW.Set(33) }, map[string]float32{"x-fb": 33}},
		}
	})

	add("nested_layout_builder_and_container_chain", func(b *int) (Element, []r9Step) {
		so, si, sd := NewState(float32(20)), NewState(float32(20)), NewState(float32(20))
		innerBuilds := 0
		lb := r9LB(b, func(*Cx) Element {
			return col(
				r9Func("fo", func(cx *Cx) float32 { return so.Get(cx) }),
				Column(Row(Column(r9Func("deep", func(cx *Cx) float32 { return sd.Get(cx) })))).Style(NewStyle().Width(100).Height(30).Build()),
				LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					if !IsVerifyReadOnly(cx) {
						innerBuilds++
					}
					return Column(r9Func("fi", func(cx *Cx) float32 { return si.Get(cx) })).Style(NewStyle().Width(100).Height(20).Build())
				}).ID("inner-lb").Style(NewStyle().Width(100).Height(20).Build()),
			)
		})
		return lb, []r9Step{
			{"inner LB descendant dirty", func() { si.Set(40) }, map[string]float32{"fi": 40, "fo": 20, "deep": 20}},
			{"outer LB descendant dirty", func() { so.Set(35) }, map[string]float32{"fi": 40, "fo": 35, "deep": 20}},
			{"deep container chain dirty", func() { sd.Set(44) }, map[string]float32{"deep": 44}},
			{"outer and inner dirty together", func() { so.Set(21); si.Set(22); sd.Set(23) }, map[string]float32{"fo": 21, "fi": 22, "deep": 23}},
		}
	})

	add("environment_change_and_removal_below_retained_provider", func(b *int) (Element, []r9Step) {
		key := NewEnvironmentKey[float32](20)
		envVal, envOn, own := NewState(float32(30)), NewState(true), NewState(float32(0))
		lb := r9LB(b, func(*Cx) Element {
			return col(Func(func(cx *Cx) Element {
				inner := Column(
					r9Func("e1", func(cx *Cx) float32 { return ReadEnvironment(cx, key) }),
					r9Func("e2", func(cx *Cx) float32 { return ReadEnvironment(cx, key) + own.Get(cx) }),
				)
				if envOn.Get(cx) {
					return WithEnvironment(key, envVal.Get(cx), inner)
				}
				return inner
			}))
		})
		return lb, []r9Step{
			{"consumer dirty, env from retained scope", func() { own.Set(5) }, map[string]float32{"e1": 30, "e2": 35}},
			{"env value change", func() { envVal.Set(40) }, map[string]float32{"e1": 40, "e2": 45}},
			{"env removal", func() { envOn.Set(false) }, map[string]float32{"e1": 20, "e2": 25}},
			{"env restored", func() { envOn.Set(true) }, map[string]float32{"e1": 40, "e2": 45}},
		}
	})

	add("theme_change_and_removal_below_retained_provider", func(b *int) (Element, []r9Step) {
		dark := DarkTheme()
		pick := func(cx *Cx) float32 {
			if cx.Theme().Background == dark.Background {
				return 40
			}
			return 20
		}
		themed, themeOn, own := NewState(false), NewState(true), NewState(float32(0))
		lb := r9LB(b, func(*Cx) Element {
			return col(Func(func(cx *Cx) Element {
				inner := Column(
					r9Func("t1", pick),
					r9Func("t2", func(cx *Cx) float32 { return pick(cx) + own.Get(cx) }),
				)
				if themeOn.Get(cx) && themed.Get(cx) {
					return WithTheme(dark, inner)
				}
				return inner
			}))
		})
		return lb, []r9Step{
			{"consumer dirty under light", func() { own.Set(3) }, map[string]float32{"t1": 20, "t2": 23}},
			{"theme override applied", func() { themed.Set(true) }, map[string]float32{"t1": 40, "t2": 43}},
			{"consumer dirty under retained dark scope", func() { own.Set(7) }, map[string]float32{"t1": 40, "t2": 47}},
			{"theme override removed", func() { themeOn.Set(false) }, map[string]float32{"t1": 20, "t2": 27}},
		}
	})

	add("text_and_scroll_descendants", func(b *int) (Element, []r9Step) {
		label, w := NewState("short"), NewState(float32(20))
		lb := r9LB(b, func(*Cx) Element {
			return col(
				Func(func(cx *Cx) Element {
					return Text(label.Get(cx)).ID("txt").Style(NewStyle().Height(16).Build())
				}),
				ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Child: Div().Style(NewStyle().Width(20).Height(200).Build())}).ID("sv").Style(NewStyle().Width(60).Height(30).Build()),
				r9Func("tw", func(cx *Cx) float32 { return w.Get(cx) }),
			)
		})
		return lb, []r9Step{
			{"text content change", func() { label.Set("a much longer label") }, nil},
			{"sibling only next to scroll", func() { w.Set(44) }, map[string]float32{"tw": 44, "sv": 60}},
			{"text and sibling together", func() { label.Set("x"); w.Set(22) }, map[string]float32{"tw": 22}},
		}
	})

	return out
}

func TestLayoutBuilderR9Path2ChangingFrameOracle(t *testing.T) {
	for _, sc := range r9Scenarios() {
		t.Run(sc.name, func(t *testing.T) { r9RunScenario(t, sc) })
	}
}

// TestLayoutBuilderR9Path1WithRetainedDirtyDescendant changes the builder's
// constraints and a retained descendant in the same frame (Path 1 + dirty
// retained Func) and through the nested-root path (LayoutBuilder rebuilt from
// the parent).
func TestLayoutBuilderR9Path1WithRetainedDirtyDescendant(t *testing.T) {
	w, s := NewState(float32(150)), NewState(float32(20))
	builds := 0
	root := Func(func(cx *Cx) Element {
		return Column(
			LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
				if !IsVerifyReadOnly(cx) {
					builds++
				}
				return Column(r9Func("f", func(cx *Cx) float32 { return s.Get(cx) })).Style(NewStyle().Width(100).Height(20).Build())
			}).ID("lb").Style(NewStyle().Width(w.Get(cx)).Height(40).Build()),
		).Style(NewStyle().Width(240).Height(160).Build())
	})
	hc := newLBHeadless(t, root, 240, 160, true)
	r9RunChangingFrame(t, hc, "width and descendant", func() { w.Set(200); s.Set(40) })
	r9RunChangingFrame(t, hc, "descendant only", func() { s.Set(44) })
	if info, err := hc.Inspect("f"); err != nil || info.Bounds.Width != 44 {
		t.Fatalf("f = %+v err=%v, want width 44", info, err)
	}
}

// TestLayoutBuilderR9OracleCatchesPath2Divergence proves the reference tree is an
// independent full rebuild of the retained subtree: it must catch divergences
// that a copy of the main tree's incremental decisions would hide.
func TestLayoutBuilderR9OracleCatchesPath2Divergence(t *testing.T) {
	// diverge[id] is "main" or "ref": that Func then produces a different width
	// only when it runs in the main tree or only when it runs in the reference tree.
	build := func(diverge map[string]string, s1 *State[float32]) Element {
		builds := 0
		bonus := func(id string, cx *Cx) float32 {
			switch diverge[id] {
			case "main":
				if !IsVerifyReadOnly(cx) {
					return 100
				}
			case "ref":
				if IsVerifyReadOnly(cx) {
					return 100
				}
			}
			return 0
		}
		lb := r9LB(&builds, func(*Cx) Element {
			return Column(
				r9Func("f1", func(cx *Cx) float32 { return s1.Get(cx) + bonus("f1", cx) }),
				r9Func("f2", func(cx *Cx) float32 { return 20 + bonus("f2", cx) }),
			).Style(NewStyle().Width(200).Height(100).Build())
		})
		return Column(lb).Style(NewStyle().Width(240).Height(160).Build())
	}

	t.Run("dirty descendant diverges", func(t *testing.T) {
		diverge, s1 := map[string]string{}, NewState(float32(20))
		hc := newLBHeadless(t, build(diverge, s1), 240, 160, true)
		hc.Run(func(any) { diverge["f1"] = "main"; s1.Set(30) })
		mustOracleMismatch(t, "dirty descendant", hc.win.pipeline.lastVerifyErr, "geometry mismatch")
	})

	t.Run("clean descendant skipped by main but rebuilt by reference", func(t *testing.T) {
		diverge, s1 := map[string]string{}, NewState(float32(20))
		hc := newLBHeadless(t, build(diverge, s1), 240, 160, true)
		// f1 becomes dirty; f2 stays clean in main (skipped). The reference tree
		// re-runs f2 independently, which exposes the deliberately ref-only difference.
		hc.Run(func(any) { diverge["f2"] = "ref"; s1.Set(30) })
		mustOracleMismatch(t, "clean descendant", hc.win.pipeline.lastVerifyErr, "geometry mismatch")
	})

	t.Run("dropped dirty mark in main", func(t *testing.T) {
		s1 := NewState(float32(20))
		hc := newLBHeadless(t, build(map[string]string{}, s1), 240, 160, true)
		tok := pushActiveUIApp(hc.app)
		s1.Set(40)
		popActiveUIApp(tok)
		if !hc.win.drainAppWork() {
			t.Fatal("drainAppWork reported no work")
		}
		f1 := findNodeByID(hc.win.pipeline.tree.rootNode(), "f1")
		if f1 == nil || f1.parentPtr == nil || f1.parentPtr.kind != kindFunc || f1.parentPtr.cold == nil || f1.parentPtr.cold.buildSub == nil {
			t.Fatalf("f1 parent is not a Func node: %+v", f1)
		}
		fn := f1.parentPtr
		if fn.dirty&dirtyReconcile == 0 && fn.cold.buildSub.state == computedClean {
			t.Fatal("State.Set did not schedule the Func before sabotage")
		}
		// Simulate a main-tree bookkeeping bug: the Func is forgotten while its
		// ancestors still route Path 2 down to it.
		fn.dirty &^= dirtyReconcile | subDirtyReconcile
		fn.cold.buildSub.state = computedClean
		hc.win.pipeline.runFrame()
		mustOracleMismatch(t, "dropped dirty mark", hc.win.pipeline.lastVerifyErr, "geometry mismatch")
	})
}

type r9ColdClass uint8

const (
	// clonedInPreFrame: copied by clonePreFrameCold (or its post-walk ID remap)
	// for every reference node. Env scopes come from retainedLBCloner instead, so
	// only trees that contain a LayoutBuilder carry them over.
	r9ClonedInPreFrame r9ColdClass = iota + 1
	// clonedInRetainedLB: copied only for LayoutBuilder descendants. Outside a
	// retained builder the reference tree re-derives the field in its own Phase 1
	// reconcile, so copying would hide main-tree bugs.
	r9ClonedInRetainedLB
)

var r9NodeColdClasses = map[string]r9ColdClass{
	"slotIndex": r9ClonedInPreFrame, "hasSlotIndex": r9ClonedInPreFrame, "flowPath": r9ClonedInPreFrame,
	"key": r9ClonedInPreFrame, "hasKey": r9ClonedInPreFrame, "globalKey": r9ClonedInPreFrame,
	"inEachRow": r9ClonedInPreFrame, "eachRowKey": r9ClonedInPreFrame, "eachRowScopePos": r9ClonedInPreFrame,
	"virtualRowKind": r9ClonedInPreFrame, "virtualRowIdx": r9ClonedInPreFrame, "virtualRowKey": r9ClonedInPreFrame,
	"ref": r9ClonedInPreFrame, "styleChain": r9ClonedInPreFrame, "paintBindings": r9ClonedInPreFrame,
	"dynStyle": r9ClonedInPreFrame, "anim": r9ClonedInPreFrame, "textLink": r9ClonedInPreFrame,
	"editable": r9ClonedInPreFrame, "canvas": r9ClonedInPreFrame, "comp": r9ClonedInPreFrame,
	"compType": r9ClonedInPreFrame, "propsType": r9ClonedInPreFrame, "buildSub": r9ClonedInPreFrame,
	"theme": r9ClonedInPreFrame, "eachMap": r9ClonedInPreFrame, "boundary": r9ClonedInPreFrame,
	"overlay": r9ClonedInPreFrame, "roving": r9ClonedInPreFrame, "scroll": r9ClonedInPreFrame,
	"virtual": r9ClonedInPreFrame, "overflow": r9ClonedInPreFrame, "pinnedRow": r9ClonedInPreFrame,
	"layoutBuilder": r9ClonedInPreFrame, "envScopes": r9ClonedInPreFrame,

	"explicitID": r9ClonedInRetainedLB, "scopeIDs": r9ClonedInRetainedLB, "buildFn": r9ClonedInRetainedLB,
	"text": r9ClonedInRetainedLB, "interact": r9ClonedInRetainedLB,
	"semantics": r9ClonedInRetainedLB, "observer": r9ClonedInRetainedLB,
}

// r9SharedTypes are identity handles and immutable values that both trees must share.
var r9SharedTypes = map[reflect.Type]bool{
	reflect.TypeFor[*Ref]():              true,
	reflect.TypeFor[*Theme]():            true,
	reflect.TypeFor[*styleSpec]():        true,
	reflect.TypeFor[*semanticsSpec]():    true,
	reflect.TypeFor[*spanExtra]():        true,
	reflect.TypeFor[*actionMeta]():       true,
	reflect.TypeFor[*ScrollController](): true,
	reflect.TypeFor[*TextFieldState]():   true,
	reflect.TypeFor[*OverflowState]():    true,
	reflect.TypeFor[*time.Location]():    true,
}

// r9RebuiltTypes and r9RebuiltFields are per-tree objects, caches, and main-tree-only
// bookkeeping that the clone must not copy. Every other nested field of a retained
// LayoutBuilder descendant has to arrive as an equal, unaliased value.
var r9RebuiltTypes = map[reflect.Type]bool{
	reflect.TypeFor[*nodeSubscriber]():   true,
	reflect.TypeFor[*treeStore]():        true,
	reflect.TypeFor[*sourceCore]():       true,
	reflect.TypeFor[*effectNode]():       true,
	reflect.TypeFor[*Cx]():               true,
	reflect.TypeFor[*textLeaf]():         true,
	reflect.TypeFor[*editableLeaf]():     true,
	reflect.TypeFor[*text.Paragraph]():   true,
	reflect.TypeFor[*text.Blocks]():      true,
	reflect.TypeFor[[]scopedLifecycle](): true,
	reflect.TypeFor[Painter]():           true,
}

var r9RebuiltFields = map[string]bool{
	// Layout, style, and paint caches the reference tree recomputes every frame.
	"text.lastWidthMode": true, "text.layoutW": true, "text.lastScale": true, "text.lastMaxWidth": true,
	"text.lastWrap": true, "text.lastBreakWords": true, "text.lastRTL": true, "text.lastEnv": true,
	"text.rich.runsScratch": true, "textLink.hits": true,
	"editable.color": true, "editable.selectionColor": true, "editable.caretColor": true, "editable.placeholderColor": true,
	"editable.breakMap": true, "editable.layoutTextRev": true, "editable.layoutKey": true,
	"editable.placeholderKey": true, "editable.placeholderText": true, "editable.frameScrollX": true,
	"editable.resolved": true, "editable.resolvedSig": true,
	"editable.preedit.doc": true, "editable.preedit.preeditRev": true, "editable.preedit.layoutKey": true,
	"editable.preedit.breakMap": true, "editable.preedit.frameScrollX": true,
	"canvas.textStyle": true, "canvas.hasTextStyle": true,
	"scroll.contentLayoutID": true, "scroll.cachedContentInk": true, "scroll.cachedContentHit": true, "scroll.cachedContentBelow": true,
	"scroll.childrenGeomEpoch": true, "scroll.cachedGeomEpoch": true, "scroll.cachedContentValid": true,
	"overflow.frameCollapsed": true,
	"overlay.pendingInhMask":  true, "overlay.inheritedCtx": true, "overlay.hasInheritedCtx": true,
	"overlay.lastMatchSig": true, "overlay.layoutErr": true,

	// Main-tree lifecycle, delivery, and diagnostic bookkeeping.
	"comp.origin": true, "comp.ownerNodeID": true, "comp.effects": true,
	"comp.unmounted": true, "comp.discarded": true, "comp.dead": true,
	"boundary.retryFn": true, "editable.committedState": true, "semantics.diagSig": true,
	"overlay.nestedHiddenTickets": true, "overlay.dismissedEpoch": true, "overlay.dismissState": true,
	"overlay.lastDeliveredPlaced": true, "overlay.hasDeliveredPlaced": true, "overlay.lastDiagSig": true, "overlay.hasDiagSig": true,
	"scroll.inDirtyPrev": true, "scroll.lastDeliveredScroll": true, "scroll.hasDeliveredScroll": true,
	"virtual.diagSig": true, "virtual.freeRowSubs": true, "pinnedRow.inDirtyPrev": true,
	"observer.docOrder": true, "observer.invalidVisMask": true, "observer.sizeRegGen": true,
	"observer.hasCommittedSize": true, "observer.lastCommittedSize": true, "observer.visRegGen": true,
	"observer.committedVis": true, "observer.notifiedVis": true, "observer.lastVisReport": true,
	"observer.lastCommittedComp": true, "observer.lastBounds": true, "observer.lastBoundsValid": true,
}

// r9SharedFields keep the main tree's bits: reconcile replaces these slices instead
// of editing them, and Overlay specs name nodes by main-tree ID in both trees.
var r9SharedFields = map[string]bool{
	"interact.actionHandlers": true, "interact.wrapPointers": true, "interact.wrapContextMenus": true,
	"interact.wrapKeyDowns": true, "interact.wrapWheels": true, "interact.wrapActionHandlers": true,
	"semantics.spec.labelledBy.more": true, "semantics.spec.describedBy.more": true, "semantics.spec.options": true,
	"overlay.spec.anchorNode": true, "overlay.spec.triggerNode": true,
}

// r9Shared also covers unique.Handle, whose pointer is its value.
func r9Shared(typ reflect.Type, path string) bool {
	return r9SharedTypes[typ] || r9SharedFields[path] || typ.PkgPath() == "unique"
}

func r9Rebuilt(typ reflect.Type, path string) bool {
	return r9RebuiltTypes[typ] || r9RebuiltFields[path]
}

// r9ColdFiller makes every field of a cold payload non-zero. It follows a pointer
// only when the clone has to copy the pointee, so cyclic types terminate.
type r9ColdFiller struct {
	t      *testing.T
	nodeID NodeID
	next   int64
	depth  int
	open   map[reflect.Type]bool // pointee types being filled, so a self-referencing one ends in nil
}

func (f *r9ColdFiller) fillStruct(v reflect.Value, path string) {
	f.t.Helper()
	for i := range v.NumField() {
		field := v.Field(i)
		field = reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem()
		f.fill(field, strings.TrimPrefix(path+"."+v.Type().Field(i).Name, "."))
	}
}

func (f *r9ColdFiller) fill(v reflect.Value, path string) {
	f.t.Helper()
	if f.depth++; f.depth > 20 {
		f.t.Fatalf("nodeCold field %s: nested too deep; classify its owner in r9SharedTypes or r9RebuiltFields", path)
	}
	defer func() { f.depth-- }()
	f.next = f.next%100 + 1
	if v.Type() == reflect.TypeFor[NodeID]() {
		v.SetUint(uint64(f.nodeID))
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if f.open[v.Type()] {
			return
		}
		v.Set(reflect.New(v.Type().Elem()))
		if !r9Shared(v.Type(), path) && !r9Rebuilt(v.Type(), path) {
			f.open[v.Type()] = true
			f.fill(v.Elem(), path)
			delete(f.open, v.Type())
		}
	case reflect.String:
		v.SetString(fmt.Sprintf("s%d", f.next))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(f.next)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		v.SetUint(uint64(f.next))
	case reflect.Float32, reflect.Float64:
		v.SetFloat(float64(f.next))
	case reflect.Struct:
		if !r9RebuiltTypes[v.Type()] {
			f.fillStruct(v, path)
		}
	case reflect.Array:
		for i := range v.Len() {
			f.fill(v.Index(i), path+"[]")
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		if !r9Rebuilt(v.Type(), path) {
			f.fill(v.Index(0), path+"[]")
		}
	case reflect.Map:
		key, elem := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		f.fill(key, path+"[key]")
		f.fill(elem, path+"[]")
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(key, elem)
	case reflect.Func:
		v.Set(reflect.MakeFunc(v.Type(), func([]reflect.Value) []reflect.Value { panic("coverage stub called") }))
	case reflect.Interface:
		for _, impl := range []any{reflect.TypeFor[int](), errors.New("x"), 1, Div(), NewState(Color{}), NewState(float32(0)), (*Action)(nil), &r9Comp{}} {
			if val := reflect.ValueOf(impl); val.Type().AssignableTo(v.Type()) {
				v.Set(val)
				return
			}
		}
		f.t.Fatalf("nodeCold field %s: unsupported interface type %s; extend r9ColdFiller", path, v.Type())
	default:
		f.t.Fatalf("nodeCold field %s: unsupported kind %s; extend r9ColdFiller", path, v.Kind())
	}
}

// r9CloneDiff reports every nested field whose clone breaks the contract above.
type r9CloneDiff struct {
	idMap map[NodeID]NodeID
	used  map[string]bool
	diffs []string
}

func (d *r9CloneDiff) addf(path, format string, args ...any) {
	d.diffs = append(d.diffs, path+": "+fmt.Sprintf(format, args...))
}

func (d *r9CloneDiff) compare(path string, src, dst reflect.Value) {
	if r9Rebuilt(src.Type(), path) {
		d.used[path] = true
		if !src.IsZero() && r9SameValue(src, dst) {
			d.addf(path, "classified as rebuilt but copied")
		}
		return
	}
	if r9Shared(src.Type(), path) {
		d.used[path] = true
		if src.IsZero() || !r9SameValue(src, dst) {
			d.addf(path, "not shared with the main tree")
		}
		return
	}
	switch src.Kind() {
	case reflect.Pointer:
		if src.IsNil() && dst.IsNil() {
			return
		}
		if src.IsNil() || dst.IsNil() {
			d.addf(path, "not cloned (src nil=%v dst nil=%v)", src.IsNil(), dst.IsNil())
			return
		}
		if src.Pointer() == dst.Pointer() && src.Type().Elem().Size() > 0 {
			d.addf(path, "aliases the main tree")
			return
		}
		d.compare(path, src.Elem(), dst.Elem())
	case reflect.Struct:
		for i := range src.NumField() {
			d.compare(strings.TrimPrefix(path+"."+src.Type().Field(i).Name, "."), src.Field(i), dst.Field(i))
		}
	case reflect.Array:
		for i := range src.Len() {
			d.compare(path+"[]", src.Index(i), dst.Index(i))
		}
	case reflect.Slice:
		if src.Len() == 0 || src.Len() != dst.Len() {
			d.addf(path, "slice len src=%d dst=%d", src.Len(), dst.Len())
			return
		}
		if src.Pointer() == dst.Pointer() {
			d.addf(path, "aliases the main tree")
			return
		}
		for i := range src.Len() {
			d.compare(path+"[]", src.Index(i), dst.Index(i))
		}
	case reflect.Map:
		if src.Len() == 0 || src.Len() != dst.Len() {
			d.addf(path, "map len src=%d dst=%d", src.Len(), dst.Len())
			return
		}
		if src.Pointer() == dst.Pointer() {
			d.addf(path, "aliases the main tree")
			return
		}
		for iter := src.MapRange(); iter.Next(); {
			if elem := dst.MapIndex(iter.Key()); elem.IsValid() {
				d.compare(path+"[]", iter.Value(), elem)
			} else {
				d.addf(path, "lost a key")
			}
		}
	default:
		if src.Type() == reflect.TypeFor[NodeID]() {
			if want := d.idMap[NodeID(src.Uint())]; !want.Valid() || NodeID(dst.Uint()) != want {
				d.addf(path, "node ID %d, want %d", dst.Uint(), want)
			}
			return
		}
		if src.IsZero() {
			d.addf(path, "source is zero, the check proves nothing")
		}
		if !r9SameValue(src, dst) {
			d.addf(path, "value not copied")
		}
	}
}

// r9SameValue reports whether both values hold the same bits, which for reference
// kinds means the same referent.
func r9SameValue(a, b reflect.Value) bool {
	if a.CanAddr() && b.CanAddr() {
		size := a.Type().Size()
		return bytes.Equal(unsafe.Slice((*byte)(unsafe.Pointer(a.UnsafeAddr())), size), unsafe.Slice((*byte)(unsafe.Pointer(b.UnsafeAddr())), size))
	}
	return a.Equal(b)
}

// TestOracleRetainedLBNodeColdCoverage is the exhaustive guard behind the
// retained-LayoutBuilder Oracle clone. It fills every cold field, runs the real
// clonePreFrameTree, and requires each nested field of a retained descendant to be
// deep-copied with an equal value unless it is classified as shared or rebuilt.
func TestOracleRetainedLBNodeColdCoverage(t *testing.T) {
	typ := reflect.TypeFor[nodeCold]()
	var missing, dead []string
	for f := range typ.Fields() {
		if _, ok := r9NodeColdClasses[f.Name]; !ok {
			missing = append(missing, f.Name)
		}
	}
	for name := range r9NodeColdClasses {
		if _, ok := typ.FieldByName(name); !ok {
			dead = append(dead, name)
		}
	}
	slices.Sort(dead)
	if len(missing) > 0 || len(dead) > 0 {
		t.Fatalf("nodeCold classification out of sync: unclassified=%v dead=%v (classify new fields in clonePreFrameCold / cloneRetainedLBDescendantCold and r9NodeColdClasses)", missing, dead)
	}

	builds := 0
	root := Column(
		r9LB(&builds, func(*Cx) Element { return Div().ID("in") }),
		Div().ID("out"),
	).Style(NewStyle().Width(240).Height(160).Build())
	tree := newLBHeadless(t, root, 240, 160, false).win.pipeline.tree
	inside, outside := findNodeByID(tree.rootNode(), "in"), findNodeByID(tree.rootNode(), "out")
	filler := r9ColdFiller{t: t, nodeID: outside.id, open: make(map[reflect.Type]bool)}
	for _, n := range []*RenderNode{inside, outside} {
		n.cold = &nodeCold{}
		filler.fillStruct(reflect.ValueOf(n.cold).Elem(), "")
		n.cold.pinnedRow.prevProjection.ancCount = uint8(len(n.cold.pinnedRow.prevProjection.ancInline))
	}
	ref := clonePreFrameTree(tree)
	clonedCold := func(n *RenderNode) reflect.Value {
		return reflect.ValueOf(ref.arena.resolve(ref.verifyMainToRef[n.id]).cold).Elem()
	}

	diff := r9CloneDiff{idMap: ref.verifyMainToRef, used: make(map[string]bool)}
	diff.compare("", reflect.ValueOf(inside.cold).Elem(), clonedCold(inside))
	for _, d := range diff.diffs {
		t.Errorf("retained descendant nodeCold.%s", d)
	}
	for _, table := range []map[string]bool{r9RebuiltFields, r9SharedFields} {
		for path := range table {
			if !diff.used[path] {
				t.Errorf("field table entry %q names no cold field", path)
			}
		}
	}

	outVal := clonedCold(outside)
	for name, class := range r9NodeColdClasses {
		if isZero := outVal.FieldByName(name).IsZero(); isZero != (class == r9ClonedInRetainedLB) {
			t.Errorf("nodeCold.%s outside a builder: zero = %v contradicts its class", name, isZero)
		}
	}
}

type r9FlagClass uint8

const (
	// r9FlagPreserved: pre-frame interaction/presentation state carried for every node.
	r9FlagPreserved r9FlagClass = iota + 1
	// r9FlagRetainedOwn: own declarations a retained LayoutBuilder descendant keeps
	// because its builder (and therefore its reconcile) does not run again.
	r9FlagRetainedOwn
	// r9FlagDerived: effective or cached bits the reference tree re-derives in its
	// forced Phase 2 pass (or lifecycle bits that must never be cloned).
	r9FlagDerived
)

var r9NodeFlagClasses = map[string]struct {
	flag  nodeFlags
	class r9FlagClass
}{
	"flagMounted":            {flagMounted, r9FlagPreserved},
	"flagOwnPrivate":         {flagOwnPrivate, r9FlagRetainedOwn},
	"flagDead":               {flagDead, r9FlagDerived},
	"flagPrivate":            {flagPrivate, r9FlagDerived},
	"flagHidden":             {flagHidden, r9FlagDerived},
	"flagOwnHidden":          {flagOwnHidden, r9FlagRetainedOwn},
	"flagDisabled":           {flagDisabled, r9FlagDerived},
	"flagOwnDisabled":        {flagOwnDisabled, r9FlagRetainedOwn},
	"flagOpaque":             {flagOpaque, r9FlagDerived},
	"flagClips":              {flagClips, r9FlagDerived},
	"flagHasHover":           {flagHasHover, r9FlagPreserved},
	"flagHasFocus":           {flagHasFocus, r9FlagPreserved},
	"flagHasActive":          {flagHasActive, r9FlagPreserved},
	"flagRedacted":           {flagRedacted, r9FlagDerived},
	"flagInErrorFallback":    {flagInErrorFallback, r9FlagDerived},
	"flagFocusable":          {flagFocusable, r9FlagRetainedOwn},
	"flagScrollable":         {flagScrollable, r9FlagDerived},
	"flagStyleHidden":        {flagStyleHidden, r9FlagDerived},
	"flagCollapsed":          {flagCollapsed, r9FlagDerived},
	"flagHasDragging":        {flagHasDragging, r9FlagPreserved},
	"flagStylePresented":     {flagStylePresented, r9FlagPreserved},
	"flagIgnorePointer":      {flagIgnorePointer, r9FlagRetainedOwn},
	"flagRovingActive":       {flagRovingActive, r9FlagRetainedOwn},
	"flagInteractionScope":   {flagInteractionScope, r9FlagRetainedOwn},
	"flagInheritInteraction": {flagInheritInteraction, r9FlagRetainedOwn},
	"flagBlockActivation":    {flagBlockActivation, r9FlagRetainedOwn},
	"flagOwnFocusExcluded":   {flagOwnFocusExcluded, r9FlagRetainedOwn},
	"flagFocusExcluded":      {flagFocusExcluded, r9FlagDerived},
	"flagHasDragOver":        {flagHasDragOver, r9FlagPreserved},
	"flagSelectableText":     {flagSelectableText, r9FlagRetainedOwn},
	"flagSelectionScope":     {flagSelectionScope, r9FlagRetainedOwn},
	"flagSelectionExcluded":  {flagSelectionExcluded, r9FlagRetainedOwn},
	"flagHasFocusWithin":     {flagHasFocusWithin, r9FlagPreserved},
	"flagRovingExcluded":     {flagRovingExcluded, r9FlagRetainedOwn},
}

// r9DeclaredNodeFlagNames lists every nodeFlags constant declared in node.go so a
// newly added bit cannot escape classification.
func r9DeclaredNodeFlagNames(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "node.go", nil, 0)
	if err != nil {
		t.Fatalf("parse node.go: %v", err)
	}
	var names []string
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		inFlagBlock := false
		for _, spec := range gd.Specs {
			vs := spec.(*ast.ValueSpec)
			if vs.Type != nil {
				id, ok := vs.Type.(*ast.Ident)
				inFlagBlock = ok && id.Name == "nodeFlags"
			}
			if !inFlagBlock {
				continue
			}
			for _, n := range vs.Names {
				if strings.HasPrefix(n.Name, "flag") {
					names = append(names, n.Name)
				}
			}
		}
	}
	slices.Sort(names)
	return names
}

func TestOracleRetainedLBFlagCoverage(t *testing.T) {
	declared := r9DeclaredNodeFlagNames(t)
	var classified []string
	var all, preserved, retained nodeFlags
	for name, e := range r9NodeFlagClasses {
		classified = append(classified, name)
		if e.flag == 0 || e.flag&(e.flag-1) != 0 {
			t.Fatalf("%s = %#x is not a single bit", name, uint64(e.flag))
		}
		if all&e.flag != 0 {
			t.Fatalf("%s shares a bit with another classified flag", name)
		}
		all |= e.flag
		switch e.class {
		case r9FlagPreserved:
			preserved |= e.flag
		case r9FlagRetainedOwn:
			retained |= e.flag
		}
	}
	slices.Sort(classified)
	if !slices.Equal(declared, classified) {
		t.Fatalf("nodeFlags constants and classification differ:\n declared   = %v\n classified = %v", declared, classified)
	}
	if all != (nodeFlags(1)<<uint(len(declared)))-1 {
		t.Fatalf("nodeFlags bits are not contiguous: union = %#x for %d flags", uint64(all), len(declared))
	}
	if got, want := flagMounted|oraclePreservedFlags, preserved; got != want {
		t.Fatalf("oraclePreservedFlags drifted: got %#x want %#x", uint64(got), uint64(want))
	}
	if got, want := oracleRetainedLBReconcileFlags, retained; got != want {
		t.Fatalf("oracleRetainedLBReconcileFlags drifted: got %#x want %#x", uint64(got), uint64(want))
	}
}

// TestLayoutBuilderR9RetainedFlagsAreClonedWithDirtyBits checks that the
// reference clone of a retained LayoutBuilder descendant carries the own flags and
// exactly the reconcile bits that were pending before the frame, and that nodes
// outside a LayoutBuilder keep the pre-existing (clean, own-flag-free) clone.
func TestLayoutBuilderR9RetainedFlagsAreClonedWithDirtyBits(t *testing.T) {
	builds := 0
	val := NewState(float32(20))
	root := Column(
		r9LB(&builds, func(*Cx) Element {
			return Column(
				Div().ID("in-hidden").Style(NewStyle().Width(10).Height(10).Hidden(true).Build()),
				r9Func("in-func", func(cx *Cx) float32 { return val.Get(cx) }),
			)
		}),
		Div().ID("out-hidden").Style(NewStyle().Width(10).Height(10).Hidden(true).Build()),
		r9Func("out-func", func(cx *Cx) float32 { return val.Get(cx) }),
	).Style(NewStyle().Width(240).Height(160).Build())
	hc := newLBHeadless(t, root, 240, 160, true)
	tree := hc.win.pipeline.tree
	tok := pushActiveUIApp(hc.app)
	val.Set(40)
	popActiveUIApp(tok)
	if !hc.win.drainAppWork() {
		t.Fatal("drainAppWork reported no work")
	}
	ref := clonePreFrameTree(tree)

	const pendingBits = dirtyReconcile | subDirtyReconcile
	find := func(id string) *RenderNode {
		n := findNodeByID(tree.rootNode(), id)
		if n == nil {
			t.Fatalf("missing %s", id)
		}
		return n
	}
	inFunc, outFunc := find("in-func").parentPtr, find("out-func").parentPtr
	cases := []struct {
		name      string
		src       *RenderNode
		ownHidden bool
		pending   dirtyFlags
	}{
		{"clean retained node", find("in-hidden"), true, 0},
		{"pending retained Func", inFunc, false, dirtyReconcile},
		{"ancestor of pending retained Func", inFunc.parentPtr, false, subDirtyReconcile},
		{"node outside a builder", find("out-hidden"), false, 0},
		{"pending Func outside a builder", outFunc, false, 0},
	}
	if inFunc.dirty&pendingBits != dirtyReconcile || outFunc.dirty&pendingBits != dirtyReconcile {
		t.Fatalf("State.Set left in=%#x out=%#x, want both pending", uint64(inFunc.dirty), uint64(outFunc.dirty))
	}
	for _, tc := range cases {
		dst := ref.arena.resolve(ref.verifyMainToRef[tc.src.id])
		if dst == nil {
			t.Fatalf("%s: missing ref node", tc.name)
		}
		if got := dst.flags&flagOwnHidden != 0; got != tc.ownHidden {
			t.Errorf("%s: ref flagOwnHidden = %v, want %v", tc.name, got, tc.ownHidden)
		}
		if got := dst.dirty & pendingBits; got != tc.pending {
			t.Errorf("%s: ref reconcile bits = %#x, want %#x", tc.name, uint64(got), uint64(tc.pending))
		}
	}
}

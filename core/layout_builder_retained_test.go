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

func TestOracleRetainedLBKeepsEditableAndLinkState(t *testing.T) {
	edState := NewTextFieldState("line 1\nline 2 longer text\nline 3")
	edCtrl := NewScrollController()
	sibW := NewState(float32(30))
	onChangeCalls := 0
	onScrollCalls := 0
	linkClicks := 0

	root := Column(
		LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
			return Column(
				EditableText(EditableTextSpec{
					State:            edState,
					Placeholder:      "Type notes...",
					ReadOnly:         true,
					LineLimits:       MultiLine(2, 3),
					ScrollController: edCtrl,
					ScrollChain:      ScrollChainContain,
					OnChange:         func(*Cx, string) { onChangeCalls++ },
					OnScroll:         func(*Cx, ScrollInfo) { onScrollCalls++ },
				}).ID("ed").Style(NewStyle().Width(180).Height(50).Build()),
				Rich(
					Span("See "),
					Span("documentation").Href("https://example.com/docs").Link(func(*Cx) { linkClicks++ }),
				).ID("rich").Style(NewStyle().Width(180).Height(24).Build()),
			).Style(NewStyle().Width(200).Height(90).Build())
		}).ID("lb").Style(NewStyle().Width(200).Height(90).Build()),
		Func(func(cx *Cx) Element {
			return Div().ID("sib").Style(NewStyle().Width(sibW.Get(cx)).Height(20).Build())
		}),
	).Style(NewStyle().Width(240).Height(160).Build())

	hc := newLBHeadless(t, root, 240, 160, true)
	tree := hc.win.pipeline.tree
	edNode := findNodeByID(tree.rootNode(), "ed")
	if edNode == nil || edNode.cold == nil || edNode.cold.editable == nil {
		t.Fatal("missing ed editable cold")
	}
	edNode.cold.editable.preferredX = editablePreferredX{x: 42.5, valid: true}

	// Frame 2: dirty unrelated sibling so LB is retained untouched and cloneRetainedLBDescendantCold runs under Oracle.
	runLBFrames(t, hc, func(any) { sibW.Set(65) })
	if errs := hc.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors on retained LB cold clone frame: %v", errs)
	}

	// Direct assertion on clonePreFrameTree verifying editable spec/preferredX and textLink label/href survive.
	edNode.cold.editable.preferredX = editablePreferredX{x: 42.5, valid: true}
	cloned := clonePreFrameTree(tree)
	refEdID, ok := cloned.verifyMainToRef[edNode.id]
	if !ok {
		t.Fatal("cloned tree missing editable node mapping")
	}
	refEd := cloned.arena.resolve(refEdID)
	if refEd == nil || refEd.cold == nil || refEd.cold.editable == nil {
		t.Fatal("cloned editable node missing editableCold")
	}
	gotSpec := refEd.cold.editable.spec
	if gotSpec.Placeholder != "Type notes..." || !gotSpec.ReadOnly || gotSpec.ScrollController != edCtrl ||
		gotSpec.ScrollChain != ScrollChainContain || gotSpec.OnChange == nil || gotSpec.OnScroll == nil ||
		!refEd.cold.editable.preferredX.valid || refEd.cold.editable.preferredX.x != 42.5 {
		t.Fatalf("cloned editable cold mismatch: spec=%+v preferredX=%v", gotSpec, refEd.cold.editable.preferredX)
	}
	richNode := findNodeByID(tree.rootNode(), "rich")
	if richNode == nil || len(richNode.children) == 0 {
		t.Fatal("missing rich textLink child")
	}
	linkNode := richNode.children[0]
	refLink := cloned.arena.resolve(cloned.verifyMainToRef[linkNode.id])
	if refLink == nil || refLink.cold == nil || refLink.cold.textLink == nil {
		t.Fatal("cloned textLink node missing textLinkCold")
	}
	if refLink.cold.textLink.label != "documentation" || refLink.cold.textLink.href != "https://example.com/docs" {
		t.Fatalf("cloned textLink cold mismatch: label=%q href=%q", refLink.cold.textLink.label, refLink.cold.textLink.href)
	}
	_ = onChangeCalls
	_ = onScrollCalls
	_ = linkClicks
}

func TestOracleRetainedLBIsolatesEnvironment(t *testing.T) {
	outerKey := NewEnvironmentKey("outer-default")
	midKey := NewEnvironmentKey("mid-default")
	innerKey := NewEnvironmentKey("inner-default")
	innerVal := NewState("i1")
	hasInner := NewState(true)
	sibW := NewState(float32(20))
	lbBuilds := 0
	lastSeen := ""
	root := WithEnvironment(outerKey, "o1", Column(
		LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			if !IsVerifyReadOnly(cx) {
				lbBuilds++
			}
			leaf := Element(Div(Func(func(cx *Cx) Element {
				seen := ReadEnvironment(cx, outerKey) + "/" + ReadEnvironment(cx, midKey) + "/" + ReadEnvironment(cx, innerKey)
				if !IsVerifyReadOnly(cx) {
					lastSeen = seen
				}
				return Div().Style(NewStyle().Width(20).Height(10).Build())
			})).ID("env-inner"))
			val := innerVal.Get(cx)
			if hasInner.Get(cx) {
				leaf = WithEnvironment(innerKey, val, leaf)
			}
			return WithEnvironment(midKey, "m1", Div(leaf).ID("env-mid"))
		}).Style(NewStyle().Width(100).Height(40).Build()),
		Func(func(cx *Cx) Element {
			return Div().Style(NewStyle().Width(sibW.Get(cx)).Height(10).Build())
		}),
	).ID("env-outer"))

	hc := newLBHeadless(t, root, 120, 60, true)
	tree := hc.win.pipeline.tree
	scopeOf := func(id string) *envScope {
		t.Helper()
		node := findNodeByID(tree.rootNode(), id)
		if node == nil || node.cold == nil || len(node.cold.envScopes) != 1 {
			t.Fatalf("missing env scope on %s", id)
		}
		return node.cold.envScopes[0].scope
	}
	outer, mid, inner := scopeOf("env-outer"), scopeOf("env-mid"), scopeOf("env-inner")
	assertMainChain := func(stage string) {
		t.Helper()
		if inner.parent != mid || mid.parent != outer || outer.parent != nil {
			t.Fatalf("%s: oracle polluted main env parent chain", stage)
		}
	}
	assertMainChain("initial")

	cloned := clonePreFrameTree(tree)
	refScopeOf := func(id string) *envScope {
		t.Helper()
		mainNode := findNodeByID(tree.rootNode(), id)
		return cloned.arena.resolve(cloned.verifyMainToRef[mainNode.id]).cold.envScopes[0].scope
	}
	refMid, refInner := refScopeOf("env-mid"), refScopeOf("env-inner")
	if refMid == mid || refInner == inner || refInner.parent != refMid || refMid.parent == nil || refMid.parent == outer {
		t.Fatal("cloned env scopes must form an isolated parent chain")
	}
	if refMid.dep == nil || refInner.dep == nil || refMid.dep == mid.dep || refInner.dep == inner.dep || refMid.parent.dep == outer.dep {
		t.Fatal("cloned env scopes must own isolated deps")
	}

	runVerifiedFrame(t, hc, "sibling only", func() { sibW.Set(50) })
	assertMainChain("sibling only")
	if lbBuilds != 1 || inner.dep.version != 0 || mid.dep.version != 0 || outer.dep.version != 0 {
		t.Fatalf("sibling-only frame touched retained env: builds=%d inner=%d mid=%d outer=%d", lbBuilds, inner.dep.version, mid.dep.version, outer.dep.version)
	}

	runVerifiedFrame(t, hc, "value change", func() { innerVal.Set("i2") })
	assertMainChain("value change")
	if inner.dep.version != 1 || mid.dep.version != 0 || outer.dep.version != 0 {
		t.Fatalf("value change dep versions: inner=%d mid=%d outer=%d, want 1/0/0", inner.dep.version, mid.dep.version, outer.dep.version)
	}
	if lastSeen != "o1/m1/i2" {
		t.Fatalf("value change observed %q", lastSeen)
	}

	removedDep := inner.dep
	runVerifiedFrame(t, hc, "scope removal", func() { hasInner.Set(false) })
	if removedDep.version != 2 {
		t.Fatalf("removed scope dep version = %d, want 2", removedDep.version)
	}
	if mid.parent != outer || lastSeen != "o1/m1/inner-default" {
		t.Fatalf("scope removal: parent intact=%v observed=%q", mid.parent == outer, lastSeen)
	}
}

func TestOracleRetainedLBIsolatesThemeAndText(t *testing.T) {
	sibW := NewState(float32(20))
	dark := NewState(false)
	lbBuilds := 0
	root := Column(
		LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			if !IsVerifyReadOnly(cx) {
				lbBuilds++
			}
			th := LightTheme()
			if dark.Get(cx) {
				th = DarkTheme()
			}
			return WithTheme(th, Column(
				Text("styled text that is long enough to be truncated").ID("text").Style(
					NewStyle().Width(120).FontSize(18).LineHeight(1.5).FontWeight(Bold).TextColor(RGB(0x3366cc)).
						Underline(UnderlineSolid).TextAlign(Center).MaxLines(1).Truncate().Build()),
				Rich(
					Span("plain "),
					Span("bold").FontWeight(Bold).TextColor(RGB(0xcc3366)).SemanticRole(SpanRoleStrong),
					Span(" link").Link(func(*Cx) {}),
				).ID("rich").Style(NewStyle().Width(180).Height(24).Build()),
			).ID("theme"))
		}).Style(NewStyle().Width(200).Height(100).Build()),
		Func(func(cx *Cx) Element {
			return Div().Style(NewStyle().Width(sibW.Get(cx)).Height(10).Build())
		}),
	).Style(NewStyle().Width(220).Height(140).Build())

	hc := newLBHeadless(t, root, 220, 140, true)
	tree := hc.win.pipeline.tree
	themeCold := findNodeByID(tree.rootNode(), "theme").cold.theme
	if themeCold == nil || themeCold.presentedOverride == nil || themeCold.dep == nil {
		t.Fatalf("expected presented theme scope, got %+v", themeCold)
	}
	dep := themeCold.dep

	runVerifiedFrame(t, hc, "sibling only", func() { sibW.Set(50) })
	if lbBuilds != 1 || dep.version != 0 {
		t.Fatalf("sibling-only frame touched retained theme: builds=%d version=%d", lbBuilds, dep.version)
	}

	cloned := clonePreFrameTree(tree)
	refColdOf := func(id string) (*nodeCold, *nodeCold) {
		t.Helper()
		mainNode := findNodeByID(tree.rootNode(), id)
		return mainNode.cold, cloned.arena.resolve(cloned.verifyMainToRef[mainNode.id]).cold
	}
	mainTheme, refTheme := refColdOf("theme")
	if refTheme.theme.presentedOverride != mainTheme.theme.presentedOverride || refTheme.theme.dep == nil || refTheme.theme.dep == dep {
		t.Fatalf("cloned theme scope lost presentedOverride or shares dep: %+v", refTheme.theme)
	}
	mainText, refText := refColdOf("text")
	if mainText.text.para == nil || mainText.text.fontSize != 18 || mainText.text.maxLines != 1 || !mainText.text.truncate {
		t.Fatalf("main text style precondition failed: %+v", mainText.text)
	}
	want := *mainText.text
	want.para, want.leaf = nil, nil
	want.lastWidthMode, want.layoutW, want.lastScale, want.lastMaxWidth = 0, 0, 0, 0
	want.lastWrap, want.lastBreakWords, want.lastRTL = false, false, false
	want.lastEnv = textLayoutEnvSig{}
	if *refText.text != want {
		t.Fatalf("cloned text semantics = %+v, want %+v", *refText.text, want)
	}
	mainRich, refRich := refColdOf("rich")
	mr, rr := mainRich.text.rich, refRich.text.rich
	if mr == nil || rr == nil || mr == rr || len(mr.spans) != 3 || len(mr.resolved) != 3 || !richTextColdEqual(mr, rr) {
		t.Fatalf("cloned rich text must be an equal isolated copy: main=%+v ref=%+v", mr, rr)
	}
	if &mr.spans[0] == &rr.spans[0] || &mr.resolved[0] == &rr.resolved[0] || rr.runsScratch != nil {
		t.Fatal("cloned rich text shares mutable backing arrays")
	}
	if len(mr.inlineSemantics) == 0 || &mr.inlineSemantics[0] == &rr.inlineSemantics[0] {
		t.Fatal("cloned rich text must isolate inlineSemantics")
	}

	runVerifiedFrame(t, hc, "theme switch", func() { dark.Set(true) })
	if dep.version != 1 {
		t.Fatalf("theme dep version = %d after one switch, want 1", dep.version)
	}
}

func TestOracleRetainedLBReconcileFlags(t *testing.T) {
	sibW := NewState(float32(20))
	lbBuilds := 0
	boxStyle := NewStyle().Width(30).Height(10).Build()
	root := Column(
		LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			if !IsVerifyReadOnly(cx) {
				lbBuilds++
			}
			return Column(
				IgnorePointer(Div().ID("ignore").Style(boxStyle)),
				Div().BlockActivation(true).ID("block").Style(boxStyle),
				Div(
					Div().InheritInteractionState(true).ID("inherit").Style(boxStyle),
				).InteractionScope(true).ID("scope"),
				Div(Div().ID("private-child").Style(boxStyle)).Private().ID("private"),
				Div().Disabled(true).ID("disabled").Style(boxStyle),
				Div().ExcludeFocus(true).ID("exclude").Style(boxStyle),
				Div().ID("hidden").Style(boxStyle, NewStyle().Hidden(true).Build()),
				RovingGroup(RovingOptions{}, Row(
					RovingActive(Div().Focusable(true).ID("roving-active").Style(boxStyle)),
					RovingExclude(Div().Focusable(true).ID("roving-exclude").Style(boxStyle)),
				)),
				SelectionScope(Column(
					Text("scoped"),
					SelectionExcluded(Div(Text("excluded")).ID("sel-excluded")),
				).ID("sel-scope")),
				Text("selectable").Selectable().ID("selectable"),
			)
		}).Style(NewStyle().Width(200).Height(200).Build()),
		Func(func(cx *Cx) Element {
			return Div().Style(NewStyle().Width(sibW.Get(cx)).Height(10).Build())
		}),
	).Style(NewStyle().Width(220).Height(240).Build())

	hc := newLBHeadless(t, root, 220, 240, true, withNoAutoVerifyAssert())
	tree := hc.win.pipeline.tree
	cloned := clonePreFrameTree(tree)
	for _, tc := range []struct {
		id   string
		flag nodeFlags
	}{
		{"ignore", flagIgnorePointer},
		{"block", flagBlockActivation},
		{"scope", flagInteractionScope},
		{"inherit", flagInheritInteraction},
		{"private", flagOwnPrivate},
		{"disabled", flagOwnDisabled},
		{"exclude", flagOwnFocusExcluded},
		{"hidden", flagOwnHidden},
		{"roving-active", flagFocusable | flagRovingActive},
		{"roving-exclude", flagFocusable | flagRovingExcluded},
		{"sel-scope", flagSelectionScope},
		{"sel-excluded", flagSelectionExcluded},
		{"selectable", flagSelectableText},
	} {
		node := findNodeByID(tree.rootNode(), tc.id)
		if node == nil || node.flags&tc.flag != tc.flag {
			t.Fatalf("%s: main node missing flag %#x: %+v", tc.id, tc.flag, node)
		}
		if ref := cloned.arena.resolve(cloned.verifyMainToRef[node.id]); ref.flags&tc.flag != tc.flag {
			t.Fatalf("%s: clone dropped flag %#x: got %#x", tc.id, tc.flag, ref.flags)
		}
	}
	privateChild := findNodeByID(tree.rootNode(), "private-child")
	if privateChild.flags&flagPrivate == 0 || privateChild.flags&flagOwnPrivate != 0 {
		t.Fatalf("expected inherited-only private flag, got %#x", privateChild.flags)
	}

	runVerifiedFrame(t, hc, "sibling only", func() { sibW.Set(50) })
	if lbBuilds != 1 {
		t.Fatalf("LayoutBuilder must stay retained: builds=%d", lbBuilds)
	}

	privateChild.flags &^= flagPrivate
	hc.Run(func(any) { sibW.Set(60) })
	errs := hc.Errors()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "flags main=") {
		t.Fatalf("oracle must detect a corrupted effective flag on a retained descendant, got %v", errs)
	}
}

// TestOracleCatchesPath2Divergence proves the reference tree is an
// independent full rebuild of the retained subtree: it must catch divergences
// that a copy of the main tree's incremental decisions would hide.
func TestOracleCatchesPath2Divergence(t *testing.T) {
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
		lb := countingLB(&builds, func(*Cx) Element {
			return Column(
				lbTestFunc("f1", func(cx *Cx) float32 { return s1.Get(cx) + bonus("f1", cx) }),
				lbTestFunc("f2", func(cx *Cx) float32 { return 20 + bonus("f2", cx) }),
			).Style(NewStyle().Width(200).Height(100).Build())
		})
		return Column(lb).Style(NewStyle().Width(240).Height(160).Build())
	}

	t.Run("dirty descendant diverges", func(t *testing.T) {
		diverge, s1 := map[string]string{}, NewState(float32(20))
		hc := newLBHeadless(t, build(diverge, s1), 240, 160, true, withNoAutoVerifyAssert())
		hc.Run(func(any) { diverge["f1"] = "main"; s1.Set(30) })
		mustOracleMismatch(t, "dirty descendant", hc.win.pipeline.lastVerifyErr, "geometry mismatch")
	})

	t.Run("clean descendant skipped by main but rebuilt by reference", func(t *testing.T) {
		diverge, s1 := map[string]string{}, NewState(float32(20))
		hc := newLBHeadless(t, build(diverge, s1), 240, 160, true, withNoAutoVerifyAssert())
		// f1 becomes dirty; f2 stays clean in main (skipped). The reference tree
		// re-runs f2 independently, which exposes the deliberately ref-only difference.
		hc.Run(func(any) { diverge["f2"] = "ref"; s1.Set(30) })
		mustOracleMismatch(t, "clean descendant", hc.win.pipeline.lastVerifyErr, "geometry mismatch")
	})

	t.Run("dropped dirty mark in main", func(t *testing.T) {
		s1 := NewState(float32(20))
		hc := newLBHeadless(t, build(map[string]string{}, s1), 240, 160, true, withNoAutoVerifyAssert())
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

type nodeColdClass uint8

const (
	// clonedInPreFrame: copied by clonePreFrameCold (or its post-walk ID remap)
	// for every reference node. Env scopes come from retainedLBCloner instead, so
	// only trees that contain a LayoutBuilder carry them over.
	clonedInPreFrame nodeColdClass = iota + 1
	// clonedInRetainedLB: copied only for LayoutBuilder descendants. Outside a
	// retained builder the reference tree re-derives the field in its own Phase 1
	// reconcile, so copying would hide main-tree bugs.
	clonedInRetainedLB
)

var nodeColdClasses = map[string]nodeColdClass{
	"slotIndex": clonedInPreFrame, "hasSlotIndex": clonedInPreFrame, "flowPath": clonedInPreFrame,
	"key": clonedInPreFrame, "hasKey": clonedInPreFrame, "globalKey": clonedInPreFrame,
	"inEachRow": clonedInPreFrame, "eachRowKey": clonedInPreFrame, "eachRowScopePos": clonedInPreFrame,
	"virtualRowKind": clonedInPreFrame, "virtualRowIdx": clonedInPreFrame, "virtualRowKey": clonedInPreFrame,
	"ref": clonedInPreFrame, "styleChain": clonedInPreFrame, "paintBindings": clonedInPreFrame,
	"dynStyle": clonedInPreFrame, "anim": clonedInPreFrame, "textLink": clonedInPreFrame,
	"editable": clonedInPreFrame, "canvas": clonedInPreFrame, "comp": clonedInPreFrame,
	"compType": clonedInPreFrame, "propsType": clonedInPreFrame, "buildSub": clonedInPreFrame,
	"theme": clonedInPreFrame, "eachMap": clonedInPreFrame, "boundary": clonedInPreFrame,
	"overlay": clonedInPreFrame, "roving": clonedInPreFrame, "scroll": clonedInPreFrame,
	"virtual": clonedInPreFrame, "overflow": clonedInPreFrame, "pinnedRow": clonedInPreFrame,
	"layoutBuilder": clonedInPreFrame, "envScopes": clonedInPreFrame,

	"explicitID": clonedInRetainedLB, "scopeIDs": clonedInRetainedLB, "buildFn": clonedInRetainedLB,
	"text": clonedInRetainedLB, "interact": clonedInRetainedLB,
	"semantics": clonedInRetainedLB, "observer": clonedInRetainedLB,
}

// cloneSharedTypes are identity handles and immutable values that both trees must share.
var cloneSharedTypes = map[reflect.Type]bool{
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

// cloneRebuiltTypes and cloneRebuiltFields are per-tree objects, caches, and main-tree-only
// bookkeeping that the clone must not copy. Every other nested field of a retained
// LayoutBuilder descendant has to arrive as an equal, unaliased value.
var cloneRebuiltTypes = map[reflect.Type]bool{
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

var cloneRebuiltFields = map[string]bool{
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

// cloneSharedFields keep the main tree's bits: reconcile replaces these slices instead
// of editing them, and Overlay specs name nodes by main-tree ID in both trees.
var cloneSharedFields = map[string]bool{
	"interact.actionHandlers": true, "interact.wrapPointers": true, "interact.wrapContextMenus": true,
	"interact.wrapKeyDowns": true, "interact.wrapWheels": true, "interact.wrapActionHandlers": true,
	"semantics.spec.labelledBy.more": true, "semantics.spec.describedBy.more": true, "semantics.spec.options": true,
	"overlay.spec.anchorNode": true, "overlay.spec.triggerNode": true,
}

// isCloneShared also covers unique.Handle, whose pointer is its value.
func isCloneShared(typ reflect.Type, path string) bool {
	return cloneSharedTypes[typ] || cloneSharedFields[path] || typ.PkgPath() == "unique"
}

func isCloneRebuilt(typ reflect.Type, path string) bool {
	return cloneRebuiltTypes[typ] || cloneRebuiltFields[path]
}

// coldFiller makes every field of a cold payload non-zero. It follows a pointer
// only when the clone has to copy the pointee, so cyclic types terminate.
type coldFiller struct {
	t      *testing.T
	nodeID NodeID
	next   int64
	depth  int
	open   map[reflect.Type]bool // pointee types being filled, so a self-referencing one ends in nil
}

func (f *coldFiller) fillStruct(v reflect.Value, path string) {
	f.t.Helper()
	for i := range v.NumField() {
		field := v.Field(i)
		field = reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem()
		f.fill(field, strings.TrimPrefix(path+"."+v.Type().Field(i).Name, "."))
	}
}

func (f *coldFiller) fill(v reflect.Value, path string) {
	f.t.Helper()
	if f.depth++; f.depth > 20 {
		f.t.Fatalf("nodeCold field %s: nested too deep; classify its owner in cloneSharedTypes or cloneRebuiltFields", path)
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
		if !isCloneShared(v.Type(), path) && !isCloneRebuilt(v.Type(), path) {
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
		if !cloneRebuiltTypes[v.Type()] {
			f.fillStruct(v, path)
		}
	case reflect.Array:
		for i := range v.Len() {
			f.fill(v.Index(i), path+"[]")
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		if !isCloneRebuilt(v.Type(), path) {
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
		for _, impl := range []any{reflect.TypeFor[int](), errors.New("x"), 1, Div(), NewState(Color{}), NewState(float32(0)), (*Action)(nil), &lbTestComp{}} {
			if val := reflect.ValueOf(impl); val.Type().AssignableTo(v.Type()) {
				v.Set(val)
				return
			}
		}
		f.t.Fatalf("nodeCold field %s: unsupported interface type %s; extend coldFiller", path, v.Type())
	default:
		f.t.Fatalf("nodeCold field %s: unsupported kind %s; extend coldFiller", path, v.Kind())
	}
}

// cloneDiff reports every nested field whose clone breaks the contract above.
type cloneDiff struct {
	idMap map[NodeID]NodeID
	used  map[string]bool
	diffs []string
}

func (d *cloneDiff) addf(path, format string, args ...any) {
	d.diffs = append(d.diffs, path+": "+fmt.Sprintf(format, args...))
}

func (d *cloneDiff) compare(path string, src, dst reflect.Value) {
	if isCloneRebuilt(src.Type(), path) {
		d.used[path] = true
		if !src.IsZero() && sameCloneValue(src, dst) {
			d.addf(path, "classified as rebuilt but copied")
		}
		return
	}
	if isCloneShared(src.Type(), path) {
		d.used[path] = true
		if src.IsZero() || !sameCloneValue(src, dst) {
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
		if !sameCloneValue(src, dst) {
			d.addf(path, "value not copied")
		}
	}
}

// sameCloneValue reports whether both values hold the same bits, which for reference
// kinds means the same referent.
func sameCloneValue(a, b reflect.Value) bool {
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
		if _, ok := nodeColdClasses[f.Name]; !ok {
			missing = append(missing, f.Name)
		}
	}
	for name := range nodeColdClasses {
		if _, ok := typ.FieldByName(name); !ok {
			dead = append(dead, name)
		}
	}
	slices.Sort(dead)
	if len(missing) > 0 || len(dead) > 0 {
		t.Fatalf("nodeCold classification out of sync: unclassified=%v dead=%v (classify new fields in clonePreFrameCold / cloneRetainedLBDescendantCold and nodeColdClasses)", missing, dead)
	}

	builds := 0
	root := Column(
		countingLB(&builds, func(*Cx) Element { return Div().ID("in") }),
		Div().ID("out"),
	).Style(NewStyle().Width(240).Height(160).Build())
	tree := newLBHeadless(t, root, 240, 160, false).win.pipeline.tree
	inside, outside := findNodeByID(tree.rootNode(), "in"), findNodeByID(tree.rootNode(), "out")
	filler := coldFiller{t: t, nodeID: outside.id, open: make(map[reflect.Type]bool)}
	for _, n := range []*RenderNode{inside, outside} {
		n.cold = &nodeCold{}
		filler.fillStruct(reflect.ValueOf(n.cold).Elem(), "")
		n.cold.pinnedRow.prevProjection.ancCount = uint8(len(n.cold.pinnedRow.prevProjection.ancInline))
	}
	ref := clonePreFrameTree(tree)
	clonedCold := func(n *RenderNode) reflect.Value {
		return reflect.ValueOf(ref.arena.resolve(ref.verifyMainToRef[n.id]).cold).Elem()
	}

	diff := cloneDiff{idMap: ref.verifyMainToRef, used: make(map[string]bool)}
	diff.compare("", reflect.ValueOf(inside.cold).Elem(), clonedCold(inside))
	for _, d := range diff.diffs {
		t.Errorf("retained descendant nodeCold.%s", d)
	}
	for _, table := range []map[string]bool{cloneRebuiltFields, cloneSharedFields} {
		for path := range table {
			if !diff.used[path] {
				t.Errorf("field table entry %q names no cold field", path)
			}
		}
	}

	outVal := clonedCold(outside)
	for name, class := range nodeColdClasses {
		if isZero := outVal.FieldByName(name).IsZero(); isZero != (class == clonedInRetainedLB) {
			t.Errorf("nodeCold.%s outside a builder: zero = %v contradicts its class", name, isZero)
		}
	}
}

type nodeFlagClass uint8

const (
	// nodeFlagPreserved: pre-frame interaction/presentation state carried for every node.
	nodeFlagPreserved nodeFlagClass = iota + 1
	// nodeFlagRetainedOwn: own declarations a retained LayoutBuilder descendant keeps
	// because its builder (and therefore its reconcile) does not run again.
	nodeFlagRetainedOwn
	// nodeFlagDerived: effective or cached bits the reference tree re-derives in its
	// forced Phase 2 pass (or lifecycle bits that must never be cloned).
	nodeFlagDerived
)

var nodeFlagClasses = map[string]struct {
	flag  nodeFlags
	class nodeFlagClass
}{
	"flagMounted":            {flagMounted, nodeFlagPreserved},
	"flagOwnPrivate":         {flagOwnPrivate, nodeFlagRetainedOwn},
	"flagDead":               {flagDead, nodeFlagDerived},
	"flagPrivate":            {flagPrivate, nodeFlagDerived},
	"flagHidden":             {flagHidden, nodeFlagDerived},
	"flagOwnHidden":          {flagOwnHidden, nodeFlagRetainedOwn},
	"flagDisabled":           {flagDisabled, nodeFlagDerived},
	"flagOwnDisabled":        {flagOwnDisabled, nodeFlagRetainedOwn},
	"flagOpaque":             {flagOpaque, nodeFlagDerived},
	"flagClips":              {flagClips, nodeFlagDerived},
	"flagHasHover":           {flagHasHover, nodeFlagPreserved},
	"flagHasFocus":           {flagHasFocus, nodeFlagPreserved},
	"flagHasActive":          {flagHasActive, nodeFlagPreserved},
	"flagRedacted":           {flagRedacted, nodeFlagDerived},
	"flagInErrorFallback":    {flagInErrorFallback, nodeFlagDerived},
	"flagFocusable":          {flagFocusable, nodeFlagRetainedOwn},
	"flagScrollable":         {flagScrollable, nodeFlagDerived},
	"flagStyleHidden":        {flagStyleHidden, nodeFlagDerived},
	"flagCollapsed":          {flagCollapsed, nodeFlagDerived},
	"flagHasDragging":        {flagHasDragging, nodeFlagPreserved},
	"flagStylePresented":     {flagStylePresented, nodeFlagPreserved},
	"flagIgnorePointer":      {flagIgnorePointer, nodeFlagRetainedOwn},
	"flagRovingActive":       {flagRovingActive, nodeFlagRetainedOwn},
	"flagInteractionScope":   {flagInteractionScope, nodeFlagRetainedOwn},
	"flagInheritInteraction": {flagInheritInteraction, nodeFlagRetainedOwn},
	"flagBlockActivation":    {flagBlockActivation, nodeFlagRetainedOwn},
	"flagOwnFocusExcluded":   {flagOwnFocusExcluded, nodeFlagRetainedOwn},
	"flagFocusExcluded":      {flagFocusExcluded, nodeFlagDerived},
	"flagHasDragOver":        {flagHasDragOver, nodeFlagPreserved},
	"flagSelectableText":     {flagSelectableText, nodeFlagRetainedOwn},
	"flagSelectionScope":     {flagSelectionScope, nodeFlagRetainedOwn},
	"flagSelectionExcluded":  {flagSelectionExcluded, nodeFlagRetainedOwn},
	"flagHasFocusWithin":     {flagHasFocusWithin, nodeFlagPreserved},
	"flagRovingExcluded":     {flagRovingExcluded, nodeFlagRetainedOwn},
}

// declaredNodeFlagNames lists every nodeFlags constant declared in node.go so a
// newly added bit cannot escape classification.
func declaredNodeFlagNames(t *testing.T) []string {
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
	declared := declaredNodeFlagNames(t)
	var classified []string
	var all, preserved, retained nodeFlags
	for name, e := range nodeFlagClasses {
		classified = append(classified, name)
		if e.flag == 0 || e.flag&(e.flag-1) != 0 {
			t.Fatalf("%s = %#x is not a single bit", name, uint64(e.flag))
		}
		if all&e.flag != 0 {
			t.Fatalf("%s shares a bit with another classified flag", name)
		}
		all |= e.flag
		switch e.class {
		case nodeFlagPreserved:
			preserved |= e.flag
		case nodeFlagRetainedOwn:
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

// TestOracleRetainedLBClonesFlagsWithDirtyBits checks that the
// reference clone of a retained LayoutBuilder descendant carries the own flags and
// exactly the reconcile bits that were pending before the frame, and that nodes
// outside a LayoutBuilder keep the pre-existing (clean, own-flag-free) clone.
func TestOracleRetainedLBClonesFlagsWithDirtyBits(t *testing.T) {
	builds := 0
	val := NewState(float32(20))
	root := Column(
		countingLB(&builds, func(*Cx) Element {
			return Column(
				Div().ID("in-hidden").Style(NewStyle().Width(10).Height(10).Hidden(true).Build()),
				lbTestFunc("in-func", func(cx *Cx) float32 { return val.Get(cx) }),
			)
		}),
		Div().ID("out-hidden").Style(NewStyle().Width(10).Height(10).Hidden(true).Build()),
		lbTestFunc("out-func", func(cx *Cx) float32 { return val.Get(cx) }),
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

// The Oracle replays Path 2 on its own copy of retained content, so the callbacks
// left on the main tree must come from the main build.
func TestOracleRetainedLBKeepsMainExternalDropSpec(t *testing.T) {
	val, fromReplay := NewState(1), false
	builds := 0
	root := countingLB(&builds, func(*Cx) Element {
		return Func(func(cx *Cx) Element {
			_ = val.Get(cx)
			replay := IsVerifyReadOnly(cx)
			return lbTestBox("drop", 20).(*DivElement).OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool {
				fromReplay = replay
				return true
			})
		})
	})
	hc := newLBHeadless(t, root, 240, 160, true)
	requireSettled(t, hc, "mount")
	runSettled(t, hc, "Path 2 rebuild", func() { val.Set(2) })
	findNodeByID(hc.win.pipeline.tree.rootNode(), "drop").cold.interact.extDnd.onDrop(nil, ExternalDropEvent{})
	if fromReplay {
		t.Fatal("the reference tree replaced the main tree's drop handler")
	}
}

// Content that re-runs inside a frame subscribes to what it read last. A provider that
// changes later in that frame must reach the same readers in both trees.
func TestOracleRetainedLBResubscribesWithinFrame(t *testing.T) {
	for _, tc := range providerCases() {
		for name, readsAt := range map[string]int{"stops reading": 0, "starts reading": 1} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				step := NewState(0)
				reader := lbTestFunc("leaf", func(cx *Cx) float32 {
					if step.Get(cx) == readsAt {
						return tc.read(cx)
					}
					return 50
				})
				deep := shielded(LayoutBuilder(func(*Cx, BoxConstraints) Element { return reader }).
					Style(NewStyle().Width(80).Height(20).Build()))
				root := Row(
					LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element { return lbTestBox("", float32(20+60*step.Get(cx))) }).
						Style(NewStyle().Shrink(0).Height(20).Build()),
					LayoutBuilder(func(_ *Cx, constraints BoxConstraints) Element {
						return tc.wrap(constraints.MaxWidth < 150, deep)
					}).Style(NewStyle().Flex1().Height(20).Build()),
				).Style(NewStyle().Width(200).Height(20).Build())
				hc := newLBHeadless(t, root, 200, 20, true)
				requireSettled(t, hc, "mount")
				runSettled(t, hc, "step", func() { step.Set(1) })
				want := float32(50)
				if readsAt == 1 {
					want = tc.want
				}
				if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != want {
					t.Fatalf("leaf = %+v, err=%v, want width %v", info.Bounds, err, want)
				}
			})
		}
	}
}

// A frame that mounts the first builder clones no provider stand-ins. The reference tree
// must still track what the builder reads, on a source of its own.
func TestOracleTracksAppProviderReadsOnFirstLBMount(t *testing.T) {
	for _, tc := range []struct {
		name   string
		keyID  uint32
		read   func(cx *Cx)
		shared func(app *App) *sourceCore
	}{
		{"control size", controlSizeEnvKey.id, func(cx *Cx) { cx.ControlSize() }, (*App).ensureControlSizeDep},
		{"component styles", componentStylesEnvKey.id, func(cx *Cx) { cx.ComponentStyles() }, (*App).ensureComponentStylesDep},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tracks := func(cx *Cx, dep *sourceCore) bool {
				return slices.ContainsFunc(cx.readTarget.reads, func(rec depRecord) bool { return rec.dep == depNode(dep) })
			}
			mounted := NewState(false)
			var refCx *Cx
			hc := newLBHeadless(t, Func(func(cx *Cx) Element {
				if !mounted.Get(cx) {
					return lbTestBox("before", 10)
				}
				return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					tc.read(cx)
					shared := tc.shared(cx.app)
					if !cx.inReferenceTree() {
						if !tracks(cx, shared) {
							t.Error("the main tree does not track the App source")
						}
						return lbTestBox("leaf", 20)
					}
					refCx = cx
					standIn := cx.defaultEnvDeps[tc.keyID]
					if standIn == nil || standIn == shared || !tracks(cx, standIn) {
						t.Errorf("the reference tree does not track its stand-in %p", standIn)
					}
					if tracks(cx, shared) {
						t.Error("the reference tree subscribed to the App source")
					}
					return lbTestBox("leaf", 20)
				}).Style(NewStyle().Width(80).Height(20).Build())
			}), 200, 20, true)
			runSettled(t, hc, "first builder mount", func() { mounted.Set(true) })
			if refCx == nil {
				t.Fatal("the reference tree did not run the builder")
			}
			// Only virtual rows give a Cx an expiry.
			delete(refCx.defaultEnvDeps, tc.keyID)
			refCx.liveness = &ctxLiveness{}
			tc.read(refCx)
			if refCx.defaultEnvDeps[tc.keyID] != nil {
				t.Fatal("an expired Cx created a stand-in")
			}
		})
	}
}

// A diagnostic code left over from an earlier block would silence the next report, so
// both trees have to agree on it.
func TestOracleCatchesStaleLayoutBuilderDiagnosticCode(t *testing.T) {
	width := NewState[float32](20)
	hc := newLBHeadless(t, plainLB(func(cx *Cx) Element { return lbTestBox("leaf", width.Get(cx)) }), 100, 40, true, withNoAutoVerifyAssert())
	requireSettled(t, hc, "mount")
	pipe := hc.win.pipeline
	pipe.beforePublishStepHook = func(step int) {
		if step == 4 {
			findFirstKind(pipe.tree.rootNode(), kindLayoutBuilder).layoutBuilderCold().lastDiagCode = lbDiagCycle
		}
	}
	hc.Run(func(any) { width.Set(30) })
	pipe.beforePublishStepHook = nil
	mustOracleMismatch(t, "stale diagnostic code", pipe.lastVerifyErr, "layoutBuilderCold mismatch")
}

// A provider key without a source has nothing to subscribe to in either tree.
func TestRetainedLBClonerSkipsMissingProviderSource(t *testing.T) {
	app := NewApp()
	t.Cleanup(app.closeApp)
	refTree := newTreeStore(app)
	cloner := newRetainedLBCloner(newTreeStore(app), refTree)
	const keyID = 1 << 30
	cloner.cloneDefaultDep(keyID, nil)
	if _, cloned := refTree.defaultEnvDeps[keyID]; cloned || cloner.deps[nil] != nil {
		t.Fatalf("missing source was cloned: env=%v dep=%v", cloned, cloner.deps[nil])
	}
}

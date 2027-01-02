//go:build ambi_layoutcheck

package layout

import (
	"fmt"
	"math"
)

// layoutCheckEnabled reports whether this build verifies cache hits and leaf
// measurement purity (ADR-097).
const layoutCheckEnabled = true

type checkNodePair struct {
	orig NodeID
	copy NodeID
}

// treeCheck holds reusable scratch state for ambi_layoutcheck verification so
// that differential checks neither mutate the verified Tree nor allocate a
// fresh Tree on every cache hit.
type treeCheck struct {
	queryDepth         int
	noBaselineMemo     bool
	active             bool
	purityActive       bool
	forceEagerAutoMin  bool
	forceRawParentSize bool
	scratch            *Tree
	pairs              []checkNodePair
	childScratch       []NodeID
}

func (t *Tree) checkActive() bool        { return t.check.active }
func (t *Tree) forceEagerAutoMin() bool  { return t.check.forceEagerAutoMin }
func (t *Tree) forceRawParentSize() bool { return t.check.forceRawParentSize }

func (t *Tree) beginQuery()               { t.check.queryDepth++ }
func (t *Tree) endQuery()                 { t.check.queryDepth-- }
func (t *Tree) disableBaselineMemo() bool { return t.check.noBaselineMemo }

func (t *Tree) checkGeometryWrite() {
	if t.check.queryDepth != 0 {
		panic("layoutcheck: geometry write during a size or baseline query")
	}
}

type flexItemCheck struct {
	hasEagerAutoMin bool
	eagerAutoMin    float64
}

// verifyLeafMeasurePurity checks that calling Leaf.Measure a second time with
// identical arguments inside the same Compute produces bit-identical output.
func (t *Tree) verifyLeafMeasurePurity(n *node, known Size[float32], available Size[AvailableSpace], first Size[float32]) {
	if t.check.purityActive {
		return
	}
	t.check.purityActive = true
	defer func() { t.check.purityActive = false }()
	second := n.leaf.Measure(known, available)
	if !sizeBitEq(first, second) {
		panic(fmt.Sprintf(
			"layoutcheck: impure Leaf.Measure(known=%+v [0x%08x,0x%08x], avail=%+v): first=%+v [0x%08x,0x%08x], second=%+v [0x%08x,0x%08x]",
			known, math.Float32bits(known.Width), math.Float32bits(known.Height), available,
			first, math.Float32bits(first.Width), math.Float32bits(first.Height),
			second, math.Float32bits(second.Width), math.Float32bits(second.Height),
		))
	}
}

func (t *Tree) prepareCheckScratch() *Tree {
	s := t.check.scratch
	if s == nil {
		s = &Tree{check: treeCheck{active: true, forceEagerAutoMin: true}}
		t.check.scratch = s
	}
	s.check.active = true
	s.check.forceEagerAutoMin = true
	s.check.forceRawParentSize = false
	s.nodes = s.nodes[:0]
	s.live = 0
	s.leafCount = 0
	s.layoutWrites = 0
	if s.baselines != nil {
		s.baselines.memo.reset()
	}
	s.roundAll = true
	s.activeRoundingScale = t.activeRoundingScale
	s.physGeoms = s.physGeoms[:0]
	s.physBorders = s.physBorders[:0]
	s.physEnds = s.physEnds[:0]
	s.err = nil
	t.check.pairs = t.check.pairs[:0]
	t.check.childScratch = t.check.childScratch[:0]
	return s
}

func (t *Tree) verifyLeafMeasureFreshMatch(n *node, knownF Size[float32], available Size[AvailableSpace], want Size[float64], known Size[optF64], effScale float64, label string) {
	if t.check.active {
		return
	}
	t.check.active = true
	defer func() { t.check.active = false }()
	raw := n.leaf.Measure(knownF, available)
	t.verifyLeafMeasurePurity(n, knownF, available, raw)
	got := applyLeafKnownAndSanitize64(raw, known, effScale)
	if !size64BitEq(want, got) {
		panic(fmt.Sprintf(
			"layoutcheck: %s (known=%+v [0x%08x,0x%08x], avail=%+v): cached=%+v [0x%016x,0x%016x], fresh=%+v [0x%016x,0x%016x]",
			label,
			knownF, math.Float32bits(knownF.Width), math.Float32bits(knownF.Height), available,
			want, math.Float64bits(want.Width), math.Float64bits(want.Height),
			got, math.Float64bits(got.Width), math.Float64bits(got.Height),
		))
	}
}

// verifyLeafMeasureHit verifies that a cached leaf measurement (canonical or
// exact) matches a fresh non-cached Measure call with the original arguments.
func (t *Tree) verifyLeafMeasureHit(n *node, knownF Size[float32], available Size[AvailableSpace], cachedOut Size[float64], known Size[optF64], effScale float64, canonical bool) {
	label := "general leaf memo hit mismatch"
	if canonical {
		label = "canonical leaf memo hit mismatch"
	}
	t.verifyLeafMeasureFreshMatch(n, knownF, available, cachedOut, known, effScale, label)
}

// verifyCanonicalLeafMiss verifies that a canonical leaf query whose original
// arguments differed from the canonical call produces the same output after
// known-dimension overrides.
func (t *Tree) verifyCanonicalLeafMiss(n *node, knownF Size[float32], available Size[AvailableSpace], normKnown Size[float32], normAvail Size[AvailableSpace], cachedOut Size[float64], known Size[optF64], effScale float64) {
	if newMeasureKey(knownF, available) == newMeasureKey(normKnown, normAvail) {
		return
	}
	t.verifyLeafMeasureFreshMatch(n, knownF, available, cachedOut, known, effScale, "canonical leaf miss mismatch")
}

// verifyCacheHit recomputes a cache hit from empty caches without mutating t's
// caches or stored layouts, and panics if any bit differs.
func (t *Tree) verifyCacheHit(id NodeID, inputs *layoutInput, cached layoutOutput) {
	if t.check.active {
		return
	}
	if t.nodes[id].isLeaf() {
		var got layoutOutput
		func() {
			t.check.active = true
			defer func() { t.check.active = false }()
			got = t.computeLeafLayout(id, &t.nodes[id], *inputs)
		}()
		compareVerifiedOutput("cache hit", "cached", "fresh", id, inputs, cached, got)
		return
	}

	var got layoutOutput
	var s *Tree
	func() {
		t.check.active = true
		defer func() { t.check.active = false }()
		s = t.prepareCheckScratch()
		copyRoot := t.cloneSubtreeForCheck(s, id)
		got = s.computeChildLayout(copyRoot, *inputs)
	}()
	compareVerifiedOutput("cache hit", "cached", "fresh", id, inputs, cached, got)
	if inputs.runMode == runModePerformLayout {
		t.verifyDescendantLayouts("cached PerformLayout", "cached", "fresh", id, s, inputs)
	}
}

// verifyParentSizeNorm recomputes a node whose parentSize was normalized by
// L3a using the raw unnormalized parentSize in an isolated scratch state
// and panics if any output bit or PerformLayout descendant layout differs.
func (t *Tree) verifyParentSizeNorm(id NodeID, inputs *layoutInput, rawParentSize Size[optF64], got layoutOutput) {
	if t.check.active {
		return
	}
	normalized := !optBitEq(rawParentSize.Width, inputs.parentSize.Width) ||
		!optBitEq(rawParentSize.Height, inputs.parentSize.Height)
	if !normalized && inputs.runMode != runModeBaseline {
		return
	}

	rawInputs := *inputs
	rawInputs.parentSize = rawParentSize
	// Every summary, including memo hits, must match the projection of a
	// full layout with the original parent size, even if L3a was a no-op.
	if inputs.runMode == runModeBaseline {
		rawInputs.runMode = runModePerformLayout
	}

	if t.nodes[id].isLeaf() {
		var want layoutOutput
		func() {
			t.check.active = true
			defer func() { t.check.active = false }()
			want = t.computeLeafLayout(id, &t.nodes[id], rawInputs)
		}()
		compareVerifiedOutput("L3a parentSize normalization", "normalized", "raw", id, inputs, got, want)
		return
	}

	var want layoutOutput
	var s *Tree
	func() {
		t.check.active = true
		defer func() { t.check.active = false }()
		s = t.prepareCheckScratch()
		s.check.forceRawParentSize = true
		defer func() { s.check.forceRawParentSize = false }()
		copyRoot := t.cloneSubtreeForCheck(s, id)
		want = s.computeChildLayout(copyRoot, rawInputs)
	}()
	compareVerifiedOutput("L3a parentSize normalization", "normalized", "raw", id, inputs, got, want)
	if inputs.runMode == runModePerformLayout {
		t.verifyDescendantLayouts("L3a normalized PerformLayout", "normalized", "raw", id, s, &rawInputs)
	}
}

func (t *Tree) verifyDescendantLayouts(checkName, actualLabel, expectedLabel string, rootID NodeID, s *Tree, inputs *layoutInput) {
	for _, p := range t.check.pairs[1:] {
		origL := t.nodes[p.orig].unrounded
		copyL := s.nodes[p.copy].unrounded
		origC := t.nodes[p.orig].unroundedCollapsed
		copyC := s.nodes[p.copy].unroundedCollapsed
		if !nodeLayout64BitEq(&origL, &copyL) || origC != copyC {
			panic(fmt.Sprintf(
				"layoutcheck: %s descendant %d (under %d) layout differs (inputs=%+v):\n  %s: collapsed=%v %+v\n  %s:  collapsed=%v %+v",
				checkName, p.orig, rootID, *inputs, actualLabel, origC, origL, expectedLabel, copyC, copyL,
			))
		}
		if t.activeRoundingScale > 0 {
			if origEnd, copyEnd := t.physEnd(p.orig), s.physEnd(p.copy); !point64BitEq(origEnd, copyEnd) {
				panic(fmt.Sprintf(
					"layoutcheck: %s descendant %d (under %d) physEnd differs (inputs=%+v):\n  %s: %+v\n  %s:  %+v",
					checkName, p.orig, rootID, *inputs, actualLabel, origEnd, expectedLabel, copyEnd,
				))
			}
			var origB, copyB Rect[int32]
			if int(p.orig) < len(t.physBorders) {
				origB = t.physBorders[p.orig]
			}
			if int(p.copy) < len(s.physBorders) {
				copyB = s.physBorders[p.copy]
			}
			if origB != copyB {
				panic(fmt.Sprintf(
					"layoutcheck: %s descendant %d (under %d) physBorder differs (inputs=%+v):\n  %s: %+v\n  %s:  %+v",
					checkName, p.orig, rootID, *inputs, actualLabel, origB, expectedLabel, copyB,
				))
			}
		}
	}
}

func (t *Tree) cloneSubtreeForCheck(s *Tree, orig NodeID) NodeID {
	copyID := NodeID(len(s.nodes))
	if int(copyID) < cap(s.nodes) {
		s.nodes = s.nodes[:len(s.nodes)+1]
	} else {
		s.nodes = append(s.nodes, node{})
	}
	s.cacheSeq++
	s.live++

	on := &t.nodes[orig]
	cn := &s.nodes[copyID]
	cn.style = on.style
	cn.leaf = on.leaf
	if cn.leaf != nil {
		s.leafCount++
	}
	cn.children = cn.children[:0]
	cn.parent = 0
	cn.hasParent = false
	cn.alive = true
	cn.pending = false
	cn.parentSizeDeps = on.parentSizeDeps
	cn.childMark = 0
	cn.cacheGen = s.cacheSeq
	cn.evictedGen = 0
	cn.cache.clear()
	cn.unrounded = nodeLayout64{}
	cn.final = nodeLayout{}
	cn.changed = 0
	cn.layoutChanged = false
	cn.subtreeChanged = false
	cn.unroundedCollapsed = false
	cn.collapsed = false
	cn.roundRTL = false
	cn.observed = on.observed & (nodeObserved | nodeHasObserved)
	cn.roundOrigin = Point[float64]{}
	cn.roundScale = 0

	t.check.pairs = append(t.check.pairs, checkNodePair{orig: orig, copy: copyID})

	origChildren := on.children
	if len(origChildren) > 0 {
		start := len(t.check.childScratch)
		for _, c := range origChildren {
			t.check.childScratch = append(t.check.childScratch, t.cloneSubtreeForCheck(s, c))
		}
		kids := t.check.childScratch[start:]
		cn = &s.nodes[copyID]
		cn.children = append(cn.children[:0], kids...)
		for _, ck := range kids {
			s.nodes[ck].parent = copyID
			s.nodes[ck].hasParent = true
		}
		t.check.childScratch = t.check.childScratch[:start]
	}
	return copyID
}

func compareVerifiedOutput(checkName, actualLabel, expectedLabel string, id NodeID, inputs *layoutInput, actual, expected layoutOutput) {
	switch inputs.runMode {
	case runModeComputeSize:
		switch inputs.axis {
		case requestedAxisHorizontal:
			if !f64BitEq(actual.size.Width, expected.size.Width) {
				panic(fmt.Sprintf(
					"layoutcheck: %s width mismatch on node %d (inputs=%+v): %s=%v (0x%016x), %s=%v (0x%016x)",
					checkName, id, *inputs,
					actualLabel, actual.size.Width, math.Float64bits(actual.size.Width),
					expectedLabel, expected.size.Width, math.Float64bits(expected.size.Width),
				))
			}
		case requestedAxisVertical:
			if !f64BitEq(actual.size.Height, expected.size.Height) {
				panic(fmt.Sprintf(
					"layoutcheck: %s height mismatch on node %d (inputs=%+v): %s=%v (0x%016x), %s=%v (0x%016x)",
					checkName, id, *inputs,
					actualLabel, actual.size.Height, math.Float64bits(actual.size.Height),
					expectedLabel, expected.size.Height, math.Float64bits(expected.size.Height),
				))
			}
		default:
			if !size64BitEq(actual.size, expected.size) {
				panic(fmt.Sprintf(
					"layoutcheck: %s size mismatch on node %d (inputs=%+v): %s=%+v [0x%016x,0x%016x], %s=%+v [0x%016x,0x%016x]",
					checkName, id, *inputs,
					actualLabel, actual.size, math.Float64bits(actual.size.Width), math.Float64bits(actual.size.Height),
					expectedLabel, expected.size, math.Float64bits(expected.size.Width), math.Float64bits(expected.size.Height),
				))
			}
		}
	case runModeBaseline:
		if !size64BitEq(actual.size, expected.size) || !optBitEq(actual.firstBaseline, expected.firstBaseline) {
			panic(fmt.Sprintf("layoutcheck: baseline projection mismatch on node %d (inputs=%+v): size=%+v baseline=%v, full size=%+v baseline=%v",
				id, *inputs, actual.size, actual.firstBaseline, expected.size, expected.firstBaseline))
		}
	case runModePerformLayout:
		if !size64BitEq(actual.size, expected.size) ||
			!rect64BitEq(actual.scrollableOverflowRect, expected.scrollableOverflowRect) ||
			!optBitEq(actual.firstBaseline, expected.firstBaseline) {
			panic(fmt.Sprintf(
				"layoutcheck: %s final layout mismatch on node %d (inputs=%+v):\n  %s: size=%+v overflow=%+v baseline=%v\n  %s:  size=%+v overflow=%+v baseline=%v",
				checkName, id, *inputs,
				actualLabel, actual.size, actual.scrollableOverflowRect, actual.firstBaseline,
				expectedLabel, expected.size, expected.scrollableOverflowRect, expected.firstBaseline,
			))
		}
	}
}

func (t *Tree) measureChildSizeNoSideEffects(
	id NodeID,
	known Size[optF64],
	parentSize Size[optF64],
	available Size[availableSpace64],
	axis absoluteAxis,
	ctx layoutCtx,
) float64 {
	in := layoutInput{
		knownDimensions:            known,
		knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
		parentSize:                 parentSize,
		availableSpace:             available,
		sizingMode:                 sizingModeContentSize,
		axis:                       axis.requested(),
		runMode:                    runModeComputeSize,
	}
	if t.nodes[id].isLeaf() {
		t.check.active = true
		defer func() { t.check.active = false }()
		out := t.computeLeafLayout(id, &t.nodes[id], in)
		return out.size.getAbs(axis)
	}

	var out float64
	func() {
		t.check.active = true
		defer func() { t.check.active = false }()
		s := t.prepareCheckScratch()
		copyRoot := t.cloneSubtreeForCheck(s, id)
		out = s.measureChildSize(copyRoot, known, parentSize, available, sizingModeContentSize, axis, ctx)
	}()
	return out
}

func (t *Tree) recordFlexAutoMinCheck(
	child *flexItem,
	childParentSize Size[optF64],
	crossAxisAvailableSpace availableSpace64,
	childKnownDimensions Size[optF64],
	transferredMaxMain optF64,
	pbMain float64,
	dir FlexDirection,
) {
	if t.check.active {
		return
	}
	childAvailableSpace := minContentSize64.withCross(dir, crossAxisAvailableSpace)
	minContent := t.measureChildSizeNoSideEffects(child.node, childKnownDimensions, childParentSize, childAvailableSpace, dir.mainAxis(), child.ctx)
	clamped := maybeMinF(maybeMinF(minContent, child.size.main(dir)), transferredMaxMain)
	eagerR := f64Max(clamped, pbMain)

	if !child.autoMinPending {
		if !f64BitEq(child.resolvedMinimumMainSize, eagerR) {
			panic(fmt.Sprintf(
				"layoutcheck: flex L2 eager auto-min shortcut mismatch on node %d: got=%v (0x%016x), eager=%v (0x%016x)",
				child.node,
				child.resolvedMinimumMainSize, math.Float64bits(child.resolvedMinimumMainSize),
				eagerR, math.Float64bits(eagerR),
			))
		}
		return
	}

	if !(eagerR >= pbMain && eagerR <= child.autoMinUpperBound) {
		panic(fmt.Sprintf(
			"layoutcheck: flex L2 auto-min upper bound violated on node %d: pbMain=%v eager=%v upper=%v",
			child.node, pbMain, eagerR, child.autoMinUpperBound,
		))
	}
	child.check = flexItemCheck{hasEagerAutoMin: true, eagerAutoMin: eagerR}
}

func (t *Tree) verifyFlexAutoMinResolvedCheck(child *flexItem) {
	if t.check.active || !child.check.hasEagerAutoMin {
		return
	}
	if !f64BitEq(child.resolvedMinimumMainSize, child.check.eagerAutoMin) {
		panic(fmt.Sprintf(
			"layoutcheck: flex L2 deferred auto-min mismatch on node %d: deferred=%v (0x%016x), eager=%v (0x%016x)",
			child.node,
			child.resolvedMinimumMainSize, math.Float64bits(child.resolvedMinimumMainSize),
			child.check.eagerAutoMin, math.Float64bits(child.check.eagerAutoMin),
		))
	}
}

func (t *Tree) verifyFlexHypotheticalMainCheck(child *flexItem, pbMain float64, tMin, transferredMaxMain optF64, got float64) {
	if t.check.active || !child.check.hasEagerAutoMin {
		return
	}
	eagerMinMain := f64Max(maybeMaxF(child.check.eagerAutoMin, tMin), pbMain)
	want := maybeClampF(child.flexBasis, some(eagerMinMain), transferredMaxMain)
	if !f64BitEq(got, want) {
		panic(fmt.Sprintf(
			"layoutcheck: flex L2 hypothetical main mismatch on node %d: lazy=%v (0x%016x), eager=%v (0x%016x)",
			child.node, got, math.Float64bits(got), want, math.Float64bits(want),
		))
	}
}

func (t *Tree) verifyFlexContainerMinMainCheck(item *flexItem, knownMin optF64, got float64) {
	if t.check.active || !item.check.hasEagerAutoMin {
		return
	}
	eagerR := item.check.eagerAutoMin
	want := f64Max(knownMin.unwrapOr(eagerR), eagerR)
	if !f64BitEq(got, want) {
		panic(fmt.Sprintf(
			"layoutcheck: flex L2 container minMainSize mismatch on node %d: lazy=%v (0x%016x), eager=%v (0x%016x)",
			item.node, got, math.Float64bits(got), want, math.Float64bits(want),
		))
	}
}

func (t *Tree) verifyFlexContainerBranch1Check(item *flexItem, knownMin, stylePreferred optF64, maxMainSize, marginSum, got float64) {
	if t.check.active || !item.check.hasEagerAutoMin {
		return
	}
	eagerR := item.check.eagerAutoMin
	eagerMinMain := f64Max(knownMin.unwrapOr(eagerR), eagerR)
	if !(stylePreferred.isSome() && (maxMainSize <= eagerMinMain || maxMainSize <= float64(stylePreferred))) {
		panic(fmt.Sprintf(
			"layoutcheck: flex L2 container branch1 condition mismatch on node %d: maxMain=%v eagerMin=%v preferred=%v",
			item.node, maxMainSize, eagerMinMain, stylePreferred,
		))
	}
	want := f64Max(f64Min(float64(stylePreferred), maxMainSize), eagerMinMain) + marginSum
	if !f64BitEq(got, want) {
		panic(fmt.Sprintf(
			"layoutcheck: flex L2 container branch1 contribution mismatch on node %d: lazy=%v (0x%016x), eager=%v (0x%016x)",
			item.node, got, math.Float64bits(got), want, math.Float64bits(want),
		))
	}
}

func (t *Tree) verifyFlexContainerSkipCheck(item *flexItem, knownMin, stylePreferred optF64, maxMainSize float64) {
	if t.check.active || !item.check.hasEagerAutoMin {
		return
	}
	eagerR := item.check.eagerAutoMin
	eagerMinMain := f64Max(knownMin.unwrapOr(eagerR), eagerR)
	if (stylePreferred.isSome() && (maxMainSize <= eagerMinMain || maxMainSize <= float64(stylePreferred))) ||
		maxMainSize <= eagerMinMain {
		panic(fmt.Sprintf(
			"layoutcheck: flex L2 container skip check mismatch on node %d: maxMain=%v eagerMin=%v preferred=%v",
			item.node, maxMainSize, eagerMinMain, stylePreferred,
		))
	}
}

func (t *Tree) verifyFlexResolveClampCheck(child *flexItem, target float64, maxMain optF64, got float64) {
	if t.check.active || !child.check.hasEagerAutoMin {
		return
	}
	want := f64Max(maybeClampF(target, some(child.check.eagerAutoMin), maxMain), 0)
	if !f64BitEq(got, want) {
		panic(fmt.Sprintf(
			"layoutcheck: flex L2 resolve clamp mismatch on node %d: lazy=%v (0x%016x), eager=%v (0x%016x)",
			child.node, got, math.Float64bits(got), want, math.Float64bits(want),
		))
	}
}

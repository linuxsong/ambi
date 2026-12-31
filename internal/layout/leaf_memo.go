package layout

import "math"

// A Compute can measure a leaf several times with the same arguments or with
// different constraints that share the same intrinsic query: the layout cache
// (cache.go) keys a node's results by its parent size and full layout input, so
// passes that differ only in parent size, known overrides, or ignored axes miss
// it and reach the leaf again.
//
// Within one Compute a leaf's Measure is a pure function of its arguments (see
// Leaf), and leaves implementing SizingLeaf declare which parameters can affect
// their raw intrinsic output. measureLeaf keeps canonical (or exact, for
// LeafSizingGeneral) records in Tree-owned slices for the rest of the Compute,
// lazily preallocated from leafCount on the first recorded measurement so
// leaf-free trees perform zero allocations (D3653).

// measureRecallDepth is how many of a node's latest Measure records
// recallMeasure compares. It bounds the cost of a lookup for a leaf measured
// with many different arguments in one Compute.
const measureRecallDepth = 16

// initialMeasureCapacityFactor sizes the initial t.measured buffer relative to
// t.leafCount (up to ~3 canonical/exact queries per leaf) so newly created
// window trees do not reallocate through growslice on wrap/flex-probe pages.
const initialMeasureCapacityFactor = 3

// measureKey holds the bits of either a canonical sizing query (for
// LeafSizingConstant or LeafSizingHeightForWidth) or exact Measure arguments
// (for LeafSizingGeneral), keyed by the logical float32 arguments actually
// passed to Leaf.Measure. Floats are compared bit-for-bit so NaN matches NaN
// and -0 differs from +0.
type measureKey struct {
	knownWidth, knownHeight         uint32
	availableWidth, availableHeight uint32
	widthKind, heightKind           AvailableKind
	sizing                          LeafSizing
}

func newMeasureKey(known Size[float32], available Size[AvailableSpace]) measureKey {
	return measureKey{
		knownWidth:      math.Float32bits(known.Width),
		knownHeight:     math.Float32bits(known.Height),
		availableWidth:  math.Float32bits(available.Width.Value),
		availableHeight: math.Float32bits(available.Height.Value),
		widthKind:       available.Width.Kind,
		heightKind:      available.Height.Kind,
		sizing:          LeafSizingGeneral,
	}
}

func leafSizingOf(leaf Leaf) LeafSizing {
	if sl, ok := leaf.(SizingLeaf); ok {
		switch sl.Sizing() {
		case LeafSizingConstant:
			return LeafSizingConstant
		case LeafSizingHeightForWidth:
			return LeafSizingHeightForWidth
		}
	}
	return LeafSizingGeneral
}

func canonicalLeafQuery(sizing LeafSizing, known Size[optF64], available Size[availableSpace64], effScale float64) (measureKey, Size[AvailableSpace]) {
	if sizing == LeafSizingConstant {
		return measureKey{sizing: LeafSizingConstant}, maxContentSize
	}
	var availW AvailableSpace
	var availWidthBits uint32
	switch {
	case known.Width.isSome():
		w := float32(float64(known.Width) / effScale)
		availW = Definite(w)
		availWidthBits = math.Float32bits(w)
	case available.Width.Kind == AvailableDefinite:
		w := float32(available.Width.Value / effScale)
		availW = Definite(w)
		availWidthBits = math.Float32bits(w)
	case available.Width.Kind == AvailableMinContent:
		availW = MinContent()
	default:
		availW = MaxContent()
	}
	key := measureKey{
		availableWidth: availWidthBits,
		widthKind:      availW.Kind,
		sizing:         LeafSizingHeightForWidth,
	}
	return key, Size[AvailableSpace]{Width: availW, Height: MaxContent()}
}

func sanitizeNonNegFinite(v float32) float32 {
	if !isFinite(v) || v < 0 {
		return 0
	}
	return v
}

// applyLeafKnownAndSanitize64 applies high-precision float64 known dimensions
// over a cached raw logical float32 Leaf.Measure result and scales unoverridden
// measured axes by effScale into the solver's continuous domain.
func applyLeafKnownAndSanitize64(r Size[float32], known Size[optF64], effScale float64) Size[float64] {
	var out Size[float64]
	if known.Width.isSome() {
		out.Width = float64(known.Width)
	} else {
		out.Width = float64(sanitizeNonNegFinite(r.Width)) * effScale
	}
	if known.Height.isSome() {
		out.Height = float64(known.Height)
	} else {
		out.Height = float64(sanitizeNonNegFinite(r.Height)) * effScale
	}
	return out
}

// leafMeasure is a raw logical Measure result recorded during the current Compute.
type leafMeasure struct {
	key    measureKey
	result Size[float32]
	node   NodeID
	// prev is index+1 of the node's previous record, 0 if none.
	prev uint32
}

// recallMeasure returns the result of node id's latest Measure call in this
// Compute whose key matches key, comparing at most measureRecallDepth records.
func (t *Tree) recallMeasure(id NodeID, key measureKey) (Size[float32], bool) {
	if int(id) >= len(t.lastMeasured) {
		return Size[float32]{}, false
	}
	for i, depth := t.lastMeasured[id], 0; i != 0; i, depth = t.measured[i-1].prev, depth+1 {
		if depth == measureRecallDepth {
			return Size[float32]{}, false
		}
		if m := &t.measured[i-1]; m.key == key {
			return m.result, true
		}
	}
	return Size[float32]{}, false
}

// ensureMeasureStorage lazily allocates t.measured and extends t.lastMeasured
// on the first recorded leaf measurement when t.leafCount > 0.
func (t *Tree) ensureMeasureStorage(id NodeID) {
	if len(t.measured) == 0 && t.leafCount > 0 {
		if want := t.leafCount * initialMeasureCapacityFactor; cap(t.measured) < want {
			t.measured = make([]leafMeasure, 0, want)
		}
	}
	if int(id) >= len(t.lastMeasured) {
		if cap(t.lastMeasured) >= len(t.nodes) {
			old := len(t.lastMeasured)
			t.lastMeasured = t.lastMeasured[:len(t.nodes)]
			clear(t.lastMeasured[old:])
		} else {
			grown := make([]uint32, len(t.nodes))
			copy(grown, t.lastMeasured)
			t.lastMeasured = grown
		}
	}
}

// recordMeasure records the raw logical result of a Measure call on node id.
func (t *Tree) recordMeasure(id NodeID, key measureKey, result Size[float32]) {
	t.ensureMeasureStorage(id)
	t.measured = append(t.measured, leafMeasure{key: key, result: result, node: id, prev: t.lastMeasured[id]})
	t.lastMeasured[id] = uint32(len(t.measured))
}

// forgetMeasures drops the previous Compute's records: a leaf's Measure may
// return a different result in a new Compute.
func (t *Tree) forgetMeasures() {
	for _, m := range t.measured {
		t.lastMeasured[m.node] = 0
	}
	t.measured = t.measured[:0]
}

// resetMeasures clears per-Compute records and resets lastMeasured length
// while preserving allocated backing capacity for reuse across Reset.
func (t *Tree) resetMeasures() {
	t.forgetMeasures()
	t.lastMeasured = t.lastMeasured[:0]
}

//go:build !ambi_layoutcheck

package layout

// layoutCheckEnabled reports whether this build verifies cache hits and leaf
// measurement purity: only ambi_layoutcheck builds do, so the default build
// pays nothing (ADR-097).
const layoutCheckEnabled = false

type treeCheck struct{}
type flexItemCheck struct{}

func (*Tree) beginQuery()               {}
func (*Tree) endQuery()                 {}
func (*Tree) checkGeometryWrite()       {}
func (*Tree) disableBaselineMemo() bool { return false }

func (*Tree) checkActive() bool        { return false }
func (*Tree) forceEagerAutoMin() bool  { return false }
func (*Tree) forceRawParentSize() bool { return false }

func (*Tree) verifyCacheHit(NodeID, *layoutInput, layoutOutput) {}

func (*Tree) verifyParentSizeNorm(NodeID, *layoutInput, Size[optF64], layoutOutput) {}

func (*Tree) verifyLeafMeasurePurity(*node, Size[float32], Size[AvailableSpace], Size[float32]) {}

func (*Tree) verifyLeafMeasureHit(*node, Size[float32], Size[AvailableSpace], Size[float64], Size[optF64], float64, bool) {
}

func (*Tree) verifyCanonicalLeafMiss(*node, Size[float32], Size[AvailableSpace], Size[float32], Size[AvailableSpace], Size[float64], Size[optF64], float64) {
}

func (*Tree) recordFlexAutoMinCheck(*flexItem, Size[optF64], availableSpace64, Size[optF64], optF64, float64, FlexDirection) {
}
func (*Tree) verifyFlexAutoMinResolvedCheck(*flexItem) {}
func (*Tree) verifyFlexHypotheticalMainCheck(*flexItem, float64, optF64, optF64, float64) {
}
func (*Tree) verifyFlexContainerMinMainCheck(*flexItem, optF64, float64) {}
func (*Tree) verifyFlexContainerBranch1Check(*flexItem, optF64, optF64, float64, float64, float64) {
}
func (*Tree) verifyFlexContainerSkipCheck(*flexItem, optF64, optF64, float64) {}
func (*Tree) verifyFlexResolveClampCheck(*flexItem, float64, optF64, float64) {}

// Compile-time references keeping zero-sized build-tag stub types and fields alive.
var _ = func(t *Tree, item *flexItem) {
	_ = t.check
	_ = item.check
}

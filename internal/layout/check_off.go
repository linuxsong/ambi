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
func (*Tree) allowCheckPhysPlan() bool { return false }
func (*Tree) forceEagerAutoMin() bool  { return false }
func (*Tree) forceRawParentSize() bool { return false }

func (*Tree) verifyCacheHit(NodeID, *layoutInput, layoutOutput) {}

func (*Tree) verifyParentSizeNorm(NodeID, *layoutInput, Size[optF32], layoutOutput) {}

func (*Tree) verifyPhysicalGeometry(NodeID, Size[AvailableSpace], Options) {}

func (*Tree) verifyLeafMeasurePurity(*node, Size[float32], Size[AvailableSpace], Size[float32]) {}

func (*Tree) verifyLeafMeasureHit(*node, Size[float32], Size[AvailableSpace], Size[float32], Size[optF32], bool) {
}

func (*Tree) verifyCanonicalLeafMiss(*node, Size[float32], Size[AvailableSpace], Size[float32], Size[AvailableSpace], Size[float32], Size[optF32]) {
}

func (*Tree) recordFlexAutoMinCheck(*flexItem, Size[optF32], AvailableSpace, Size[optF32], optF32, float32, FlexDirection) {
}
func (*Tree) verifyFlexAutoMinResolvedCheck(*flexItem) {}
func (*Tree) verifyFlexHypotheticalMainCheck(*flexItem, float32, optF32, optF32, float32) {
}
func (*Tree) verifyFlexContainerMinMainCheck(*flexItem, optF32, float32) {}
func (*Tree) verifyFlexContainerBranch1Check(*flexItem, optF32, optF32, float32, float32, float32) {
}
func (*Tree) verifyFlexContainerSkipCheck(*flexItem, optF32, optF32, float32) {}
func (*Tree) verifyFlexResolveClampCheck(*flexItem, float32, optF32, float32) {}

// Compile-time references keeping zero-sized build-tag stub types and fields alive.
var _ = func(t *Tree, item *flexItem) {
	_ = t.check
	_ = item.check
}

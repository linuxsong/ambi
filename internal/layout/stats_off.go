//go:build !ambi_metrics

package layout

// statsEnabled reports whether this build can count layout runs: only
// ambi_metrics builds can, so the default build pays nothing (D3521).
const statsEnabled = false

type treeStats struct{}

func (*Tree) startStats()                      {}
func (*Tree) noteLayout(NodeID, runMode, bool) {}
func (*Tree) nodeStats(NodeID) (s nodeStat)    { return s }

// Compile-time references keeping build-tag stub types and fields alive.
var _ = func(t *Tree, s nodeStat) {
	_ = t.stats
	_ = s.sizeRuns
	_ = s.sizeHits
	_ = s.baselineRuns
	_ = s.baselineHits
	_ = s.layoutRuns
	_ = s.layoutHits
}

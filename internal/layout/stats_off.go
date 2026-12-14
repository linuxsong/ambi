//go:build !ambi_metrics

package layout

// statsEnabled reports whether this build can count layout runs: only
// ambi_metrics builds can, so the default build pays nothing (D3521).
const statsEnabled = false

type treeStats struct{}

func (*Tree) startStats()                      {}
func (*Tree) noteLayout(NodeID, runMode, bool) {}
func (*Tree) nodeStats(NodeID) (s nodeStat)    { return s }

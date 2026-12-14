//go:build ambi_metrics

package layout

// statsEnabled reports whether this build can count layout runs (D3521).
const statsEnabled = true

// treeStats counts computeChildLayout runs per node. Counting starts only
// with startStats, so an ambi_metrics application that never asks for counts
// pays one branch per run.
type treeStats struct {
	on    bool
	nodes []nodeStat
}

// startStats zeroes the counts and starts counting.
func (t *Tree) startStats() {
	t.stats.on = true
	clear(t.stats.nodes)
}

func (t *Tree) noteLayout(id NodeID, mode runMode, hit bool) {
	s := &t.stats
	if !s.on {
		return
	}
	if int(id) >= len(s.nodes) {
		s.nodes = append(s.nodes, make([]nodeStat, int(id)+1-len(s.nodes))...)
	}
	n := &s.nodes[id]
	switch mode {
	case runModeComputeSize:
		n.sizeRuns++
		if hit {
			n.sizeHits++
		}
	case runModeBaseline:
		n.baselineRuns++
		if hit {
			n.baselineHits++
		}
	case runModePerformLayout:
		n.layoutRuns++
		if hit {
			n.layoutHits++
		}
	}
}

// nodeStats returns node id's counts since startStats.
func (t *Tree) nodeStats(id NodeID) nodeStat {
	if int(id) < len(t.stats.nodes) {
		return t.stats.nodes[id]
	}
	return nodeStat{}
}

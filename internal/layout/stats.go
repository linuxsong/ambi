package layout

// nodeStat counts one node's computeChildLayout runs since startStats, in
// ambi_metrics builds only (stats_on.go; D3521). Size runs answer a parent's
// measurement, baseline runs project size and first baseline, and layout
// runs place the node. Hits come from the node cache or the per-run memo.
type nodeStat struct {
	sizeRuns, sizeHits         uint32
	baselineRuns, baselineHits uint32
	layoutRuns, layoutHits     uint32
}

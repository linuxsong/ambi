package layout

const toolbarFitEpsilon float64 = 1e-3

type toolbarBudgetKind uint8

const (
	toolbarBudgetMin toolbarBudgetKind = iota
	toolbarBudgetMax
	toolbarBudgetDefinite
)

// partitionToolbarItems applies single-line priority overflow collapsing to
// flexItems when the container enables ToolbarOverflow. During queries
// it keeps collapsedNodes nil so probing never mutates child layouts.
func (t *Tree) partitionToolbarItems(
	node NodeID,
	constants *algoConstants,
	availableSpace Size[availableSpace64],
	items []flexItem,
	mode runMode,
) ([]flexItem, []NodeID) {
	if len(items) == 0 {
		return items, nil
	}

	dir := constants.dir
	gap := constants.gap.main(dir)
	alwaysShowOverflow := t.nodes[node].style.ToolbarAlwaysShowOverflow
	eps := toolbarFitEpsilon * t.effScale()

	var collCount, overflowCount int
	hasNegSpan := gap < 0
	for i := range items {
		switch items[i].tbKind {
		case ToolbarItemCollapsible:
			collCount++
		case ToolbarItemOverflow:
			overflowCount++
		}
		if items[i].hypotheticalOuterSize.main(dir) < 0 {
			hasNegSpan = true
		}
	}
	hasOverflow := overflowCount > 0

	budgetKind, limit := resolveToolbarBudget(constants, availableSpace)

	keep := t.getToolbarKeep(len(items))
	defer t.putToolbarKeep(keep)

	switch budgetKind {
	case toolbarBudgetMin:
		showMoreAll := hasOverflow && alwaysShowOverflow
		resolveToolbarKeep(items, nil, -1, showMoreAll, keep)
		if collCount > 0 {
			allMain := measureToolbarKeptMain(items, keep, dir, gap)
			showMoreCollapsed := hasOverflow && (collCount > 0 || alwaysShowOverflow)
			resolveToolbarKeep(items, nil, 0, showMoreCollapsed, keep)
			collapsedMain := measureToolbarKeptMain(items, keep, dir, gap)
			if allMain <= collapsedMain {
				resolveToolbarKeep(items, nil, -1, showMoreAll, keep)
			}
		}

	case toolbarBudgetMax:
		showMore := hasOverflow && alwaysShowOverflow
		resolveToolbarKeep(items, nil, -1, showMore, keep)

	case toolbarBudgetDefinite:
		showMoreAll := hasOverflow && alwaysShowOverflow
		resolveToolbarKeep(items, nil, -1, showMoreAll, keep)
		if collCount > 0 && measureToolbarKeptMain(items, keep, dir, gap) > limit+eps {
			order := t.getToolbarOrder(collCount)
			defer t.putToolbarOrder(order)
			oi := 0
			for i := range items {
				if items[i].tbKind == ToolbarItemCollapsible {
					order[oi] = i
					oi++
				}
			}
			sortToolbarOrder(order, items)

			best := 0
			if !hasNegSpan {
				lo, hi := 0, collCount-1
				for lo <= hi {
					mid := lo + (hi-lo)/2
					resolveToolbarKeep(items, order, mid, hasOverflow, keep)
					if measureToolbarKeptMain(items, keep, dir, gap) <= limit+eps {
						best = mid
						lo = mid + 1
					} else {
						hi = mid - 1
					}
				}
			} else {
				for k := collCount - 1; k >= 0; k-- {
					resolveToolbarKeep(items, order, k, hasOverflow, keep)
					if measureToolbarKeptMain(items, keep, dir, gap) <= limit+eps {
						best = k
						break
					}
				}
			}
			resolveToolbarKeep(items, order, best, hasOverflow, keep)
		}
	}

	var collapsedNodes []NodeID
	if mode == runModePerformLayout {
		for i := range items {
			if !keep[i] {
				if collapsedNodes == nil {
					collapsedNodes = t.getToolbarNodes()
				}
				collapsedNodes = append(collapsedNodes, items[i].node)
			}
		}
	}

	kept := 0
	for i := range items {
		if keep[i] {
			if kept != i {
				items[kept] = items[i]
			}
			kept++
		}
	}
	return items[:kept], collapsedNodes
}

func resolveToolbarBudget(constants *algoConstants, availableSpace Size[availableSpace64]) (toolbarBudgetKind, float64) {
	dir := constants.dir
	if inner := constants.nodeInnerSize.main(dir); inner.isSome() {
		return toolbarBudgetDefinite, f64Max(float64(inner), 0)
	}

	minInner, maxInner := constants.innerMainLimits()
	avail := availableSpace.main(dir)
	switch avail.Kind {
	case AvailableMinContent:
		if minInner.isSome() && float64(minInner) > 0 {
			return toolbarBudgetDefinite, float64(minInner)
		}
		return toolbarBudgetMin, 0
	case AvailableMaxContent:
		if !maxInner.isSome() || !isFinite64(float64(maxInner)) {
			return toolbarBudgetMax, 0
		}
		limit := float64(maxInner)
		if minInner.isSome() {
			limit = f64Max(limit, float64(minInner))
		}
		return toolbarBudgetDefinite, f64Max(limit, 0)
	default: // AvailableDefinite
		limit := f64Max(avail.Value, 0)
		if !isFinite64(limit) {
			return toolbarBudgetMax, 0
		}
		if maxInner.isSome() {
			limit = f64Min(limit, float64(maxInner))
		}
		if minInner.isSome() {
			limit = f64Max(limit, float64(minInner))
		}
		return toolbarBudgetDefinite, f64Max(limit, 0)
	}
}

func resolveToolbarKeep(items []flexItem, order []int, keepCount int, showOverflow bool, keep []bool) {
	clear(keep)
	remContent := 0
	if keepCount < 0 {
		for i := range items {
			if items[i].tbKind == ToolbarItemFixed || items[i].tbKind == ToolbarItemCollapsible {
				keep[i] = true
				remContent++
			}
		}
	} else {
		for i := range items {
			if items[i].tbKind == ToolbarItemFixed {
				keep[i] = true
				remContent++
			}
		}
		for j := range keepCount {
			keep[order[j]] = true
			remContent++
		}
	}

	seenContent := false
	lastDivider := false
	lastSpacer := false
	for i := range items {
		switch items[i].tbKind {
		case ToolbarItemFixed, ToolbarItemCollapsible:
			if keep[i] {
				seenContent = true
				remContent--
				lastDivider = false
				lastSpacer = false
			}
		case ToolbarItemDivider:
			if seenContent && remContent > 0 && !lastDivider {
				keep[i] = true
				lastDivider = true
			} else {
				keep[i] = false
			}
		case ToolbarItemSpacer:
			if keepCount < 0 || (seenContent && remContent > 0 && !lastSpacer) {
				keep[i] = true
				lastSpacer = true
			} else {
				keep[i] = false
			}
		case ToolbarItemOverflow:
			keep[i] = showOverflow
			if showOverflow {
				lastDivider = false
				lastSpacer = false
			}
		}
	}
}

func measureToolbarKeptMain(items []flexItem, keep []bool, dir FlexDirection, gap float64) float64 {
	var total float64
	keptCount := 0
	for i := range items {
		if !keep[i] {
			continue
		}
		total += items[i].hypotheticalOuterSize.main(dir)
		keptCount++
	}
	return total + sumAxisGaps(gap, keptCount)
}

func measureToolbarLinesMain(lines []flexLine, dir FlexDirection, gap float64) float64 {
	if len(lines) == 0 {
		return 0
	}
	items := lines[0].items
	var total float64
	for i := range items {
		total += items[i].hypotheticalOuterSize.main(dir)
	}
	return total + sumAxisGaps(gap, len(items))
}

func lessToolbarOrder(items []flexItem, a, b int) bool {
	if items[a].tbPriority != items[b].tbPriority {
		return items[a].tbPriority > items[b].tbPriority
	}
	return a < b
}

func sortToolbarOrder(order []int, items []flexItem) {
	if len(order) <= 24 {
		for i := 1; i < len(order); i++ {
			v := order[i]
			j := i
			for j > 0 && lessToolbarOrder(items, v, order[j-1]) {
				order[j] = order[j-1]
				j--
			}
			order[j] = v
		}
		return
	}
	n := len(order)
	for i := n/2 - 1; i >= 0; i-- {
		siftDownToolbarOrder(order, items, i, n)
	}
	for i := n - 1; i > 0; i-- {
		order[0], order[i] = order[i], order[0]
		siftDownToolbarOrder(order, items, 0, i)
	}
}

func siftDownToolbarOrder(order []int, items []flexItem, lo, hi int) {
	root := lo
	for {
		child := 2*root + 1
		if child >= hi {
			break
		}
		if child+1 < hi && lessToolbarOrder(items, order[child], order[child+1]) {
			child++
		}
		if !lessToolbarOrder(items, order[root], order[child]) {
			break
		}
		order[root], order[child] = order[child], order[root]
		root = child
	}
}

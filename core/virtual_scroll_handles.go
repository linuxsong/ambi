package core

func nodeHasAnyHandle(n *RenderNode) bool {
	if n == nil || n.flags&flagDead != 0 {
		return false
	}
	return n.globalKey().Valid() ||
		nodeRef(n) != nil ||
		nodeOverflowState(n) != nil ||
		nodeTextFieldState(n) != nil ||
		nodeScrollController(n) != nil
}

func subtreeHasAnyHandle(roots []*RenderNode) bool {
	for _, r := range roots {
		if r == nil || r.flags&flagDead != 0 {
			continue
		}
		if nodeHasAnyHandle(r) {
			return true
		}
		if !r.isOverlayHost() && subtreeHasAnyHandle(r.children) {
			return true
		}
	}
	return false
}

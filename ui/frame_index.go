package ui

// nodeIndex maps element IDs to a frame's nodes (ADR-016 §6.1, 2.3c). A frame
// that shares subtrees of the presented frame without visiting them inherits
// the presented frame's index: base is a map shared by both and never
// changed once published, and over holds the frame's own entries, a nil node
// marking an ID of base the frame no longer has. Every frame's index is still
// a snapshot of that frame alone.
type nodeIndex struct {
	base map[string]*node
	over map[string]*node
	n    int // entries when over != nil
	// dropped counts the nodes frames dropped since base was built.
	dropped int
}

func (x *nodeIndex) get(id string) *node {
	if x.over != nil {
		if n, ok := x.over[id]; ok {
			return n
		}
	}
	return x.base[id]
}

func (x *nodeIndex) len() int {
	if x.over == nil {
		return len(x.base)
	}
	return x.n
}

// each calls fn for every entry, in no particular order.
func (x *nodeIndex) each(fn func(id string, n *node)) {
	for id, n := range x.over {
		if n != nil {
			fn(id, n)
		}
	}
	for id, n := range x.base {
		if _, ok := x.over[id]; !ok {
			fn(id, n)
		}
	}
}

package ui

import "fmt"

// testSlot returns the slot of a hand-built node, giving it one of its own.
func testSlot(n *node) *nodeSlot {
	if n.slot == nil {
		n.slot = &nodeSlot{cur: n}
	}
	return n.slot
}

// linkTestTree links a hand-built tree's children to their parents.
func linkTestTree(n *node) {
	for _, c := range n.children {
		c.up = testSlot(n)
		linkTestTree(c)
	}
}

// checkSlots verifies the slots against the presented frame between builds:
// every child resolves to its parent (a layer root to its anchor), every node
// is its slot's current version, and no slot outlives the frame's nodes.
func checkSlots(w *windowRuntime) error {
	f := w.presented
	if f == nil {
		return nil
	}
	if f.work || len(w.changed) != 0 {
		return fmt.Errorf("presented frame is a work frame (%v) or %d versions are pending", f.work, len(w.changed))
	}
	used := map[*nodeSlot]bool{}
	var walk func(n *node) error
	walk = func(n *node) error {
		if s := n.slot; s != nil {
			if s.cur != n || s.alt != nil || w.slots[s.key] != s {
				return fmt.Errorf("node %s: slot %+v does not hold it (cur %p, alt %p)", testDescribe(n), s.key, s.cur, s.alt)
			}
			if used[s] {
				return fmt.Errorf("node %s: slot %+v bound twice", testDescribe(n), s.key)
			}
			used[s] = true
		}
		for _, c := range n.children {
			want := n
			if c.layer != nil {
				want = nil // checked by its anchor below
			}
			if p := f.parent(c); want != nil && p != want {
				return fmt.Errorf("node %s: parent resolves to %s, not %s", testDescribe(c), testDescribe(p), testDescribe(n))
			}
			if err := walk(c); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(f.root); err != nil {
		return err
	}
	for _, c := range f.root.children {
		if c.layer != nil && (f.parent(c) == nil || !used[f.parent(c).slot]) {
			return fmt.Errorf("layer %s: anchor is not in the frame", testDescribe(c))
		}
	}
	for key, s := range w.slots {
		if !used[s] {
			return fmt.Errorf("slot %+v (cur %s) is not used by the presented frame", key, testDescribe(s.cur))
		}
	}
	return nil
}

func testDescribe(n *node) string {
	if n == nil {
		return "nil"
	}
	return describeNode(n)
}

package ui

import (
	"fmt"
	"os"
)

type anonymousWarnings struct {
	counts map[layoutKey]int
	warned map[layoutKey]bool
	emit   func(string)
}

// warnAnonymousChanges runs only in verification mode. Production frames do
// not create a warning table or traverse the tree for this diagnostic.
func (w *windowRuntime) warnAnonymousChanges(f *frame) {
	if w.verifying() {
		return
	}
	if w.anonymousWarnings == nil {
		w.anonymousWarnings = &anonymousWarnings{warned: make(map[layoutKey]bool)}
	}
	d := w.anonymousWarnings
	counts := make(map[layoutKey]int)
	var walk func(*node)
	walk = func(n *node) {
		anonymous := true
		children := 0
		for _, c := range n.children {
			if c.decoration == decorationWindowBorder || c.decoration == decorationButtonSpinner {
				continue // the framework's paint-only leaf has no data identity
			}
			children++
			if c.id != "" {
				anonymous = false
			}
			walk(c)
		}
		if !anonymous {
			return
		}
		if parent := f.parent(n); parent != nil && parent.list != nil && parent.list.grid != nil {
			// Framework-generated virtual rows have no public ID. The
			// model keys identify the cells below them, visited above.
			return
		}
		key := n.layoutIdentity()
		counts[key] = children
		if old, ok := d.counts[key]; ok && old != children && !d.warned[key] {
			d.warned[key] = true
			message := fmt.Sprintf("ambi: anonymous children under %q changed count (%d -> %d); use stable data IDs for dynamic children; see docs/GUIDE.md#dynamic-child-ids", key.id+key.path, old, children)
			if d.emit != nil {
				d.emit(message)
			} else {
				fmt.Fprintln(os.Stderr, message)
			}
		}
	}
	walk(f.root)
	d.counts = counts
}

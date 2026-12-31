package widgets

import (
	"github.com/linuxsong/ambi/core"
)

// ToolbarOverflowMode controls how a Toolbar handles items that exceed main-axis space.
type ToolbarOverflowMode uint8

const (
	// ToolbarOverflowMenu collapses overflowing items into a trailing menu (default).
	ToolbarOverflowMenu ToolbarOverflowMode = iota
	// ToolbarOverflowNone keeps all regular items visible without collapsing them.
	ToolbarOverflowNone
)

// ToolbarPriority controls the order in which toolbar items collapse when space
// is tight. Higher values remain visible longer; lower values collapse first.
type ToolbarPriority int

const (
	// ToolbarPriorityLow collapses before default-priority items.
	ToolbarPriorityLow ToolbarPriority = -100
	// ToolbarPriorityDefault is the default priority for collapsible items.
	ToolbarPriorityDefault ToolbarPriority = 0
	// ToolbarPriorityHigh stays visible longer than default-priority items.
	ToolbarPriorityHigh ToolbarPriority = 100
	// ToolbarPriorityAlways pins an item so it never collapses into the overflow menu.
	ToolbarPriorityAlways ToolbarPriority = 1 << 30
)

type toolbarEntryKind uint8

const (
	toolbarEntryItem toolbarEntryKind = iota
	toolbarEntrySeparator
	toolbarEntrySpacer
)

// ToolbarItemElement declares one logical slot inside a Toolbar with optional
// overflow priority, pinning, or overflow MenuItem projections.
type ToolbarItemElement struct {
	kind     toolbarEntryKind
	child    core.Element
	priority ToolbarPriority
	pinned   bool
	overflow []MenuItem
}

// ToolbarItem wraps child so a Toolbar can configure its overflow priority,
// pin it permanently, or project MenuItem entries into the overflow menu when
// it collapses. Items that are neither pinned nor given Overflow entries stay
// pinned so interactive actions are never silently dropped.
func ToolbarItem(child core.Element) *ToolbarItemElement {
	resolved, _ := core.SingleSlot(child)
	return &ToolbarItemElement{
		kind:  toolbarEntryItem,
		child: resolved,
	}
}

// ToolbarSeparator returns a divider slot that collapses leading, trailing, and
// consecutive duplicates automatically inside a Toolbar and its overflow menu.
func ToolbarSeparator() *ToolbarItemElement {
	return &ToolbarItemElement{kind: toolbarEntrySeparator}
}

// ToolbarSpacer returns a flexible spacer slot that distributes main-axis space
// inside a Toolbar and collapses automatically when overflowing.
func ToolbarSpacer() *ToolbarItemElement {
	return &ToolbarItemElement{kind: toolbarEntrySpacer}
}

// Priority sets the item's collapse priority (higher stays visible longer).
func (i *ToolbarItemElement) Priority(p ToolbarPriority) *ToolbarItemElement {
	if i == nil {
		return nil
	}
	i.priority = p
	return i
}

// Pin keeps the item visible on the primary toolbar axis.
func (i *ToolbarItemElement) Pin() *ToolbarItemElement {
	if i == nil {
		return nil
	}
	i.pinned = true
	return i
}

// Overflow appends MenuItem entries shown in the trailing overflow menu when
// this item collapses off the primary bar.
func (i *ToolbarItemElement) Overflow(items ...MenuItem) *ToolbarItemElement {
	if i == nil {
		return nil
	}
	i.overflow = append(i.overflow, cloneMenuItems(items)...)
	return i
}

type toolbarEntry struct {
	kind     toolbarEntryKind
	child    core.Element
	priority ToolbarPriority
	pinned   bool
	overflow []MenuItem
}

func snapshotToolbarEntry(e *ToolbarItemElement) (toolbarEntry, bool) {
	if e == nil {
		return toolbarEntry{}, false
	}
	switch e.kind {
	case toolbarEntrySeparator, toolbarEntrySpacer:
		return toolbarEntry{kind: e.kind}, true
	default:
		if e.child == nil {
			return toolbarEntry{}, false
		}
		return toolbarEntry{
			kind:     toolbarEntryItem,
			child:    e.child,
			priority: e.priority,
			pinned:   e.pinned || e.priority >= ToolbarPriorityAlways,
			overflow: cloneMenuItems(e.overflow),
		}, true
	}
}

func buildToolbarOverflowItems(
	entries []toolbarEntry,
	collapsed []int,
	staticOverflow []MenuItem,
	disabled bool,
) []MenuItem {
	var out []MenuItem
	seenItem := false
	pendingSep := false

	appendEntryItems := func(items []MenuItem) {
		for i := range items {
			mi := items[i]
			if mi.Separator {
				if seenItem {
					pendingSep = true
				}
				continue
			}
			if pendingSep && seenItem {
				out = append(out, MenuSeparator)
				pendingSep = false
			}
			if disabled {
				mi.Disabled = true
			}
			out = append(out, mi)
			seenItem = true
		}
	}

	valid := make([]int, 0, len(collapsed))
	for _, idx := range collapsed {
		if idx < 0 || idx >= len(entries) {
			continue
		}
		e := entries[idx]
		if e.kind == toolbarEntryItem && !e.pinned {
			valid = append(valid, idx)
		}
	}
	if len(valid) > 0 {
		first := valid[0]
		last := valid[len(valid)-1]
		collapsedPos := 0
		for i := first; i <= last && collapsedPos < len(valid); i++ {
			e := entries[i]
			if e.kind == toolbarEntrySeparator {
				if seenItem {
					pendingSep = true
				}
				continue
			}
			if i != valid[collapsedPos] {
				continue
			}
			collapsedPos++
			if len(e.overflow) == 0 {
				continue
			}
			appendEntryItems(e.overflow)
		}
	}

	if len(staticOverflow) > 0 {
		staticCopy := cloneMenuItems(staticOverflow)
		if seenItem && !staticCopy[0].Separator {
			pendingSep = true
		}
		appendEntryItems(staticCopy)
	}
	return out
}

func overflowMoreCanvas(size float32, vertical bool) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		cx, cy := sz.Width/2, sz.Height/2
		step := min(sz.Width, sz.Height) * 0.28
		r := max(float32(1.2), min(sz.Width, sz.Height)*0.085)
		col := p.TextColor().Color()
		if vertical {
			p.FillCircle(cx, cy-step, r, col)
			p.FillCircle(cx, cy, r, col)
			p.FillCircle(cx, cy+step, r, col)
			return
		}
		p.FillCircle(cx-step, cy, r, col)
		p.FillCircle(cx, cy, r, col)
		p.FillCircle(cx+step, cy, r, col)
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

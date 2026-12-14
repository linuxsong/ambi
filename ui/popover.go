package ui

import "fmt"

// PopoverElement is a non-modal popup card anchored to its trigger (or parent
// element, or a window rectangle). Create it with Popover().
type PopoverElement struct {
	base
	content     Element
	trigger     *Ref
	onDismiss   func(cx *Cx)
	anchorRect  *Rect
	gap         float32
	focusOnOpen bool
	above       bool
	beside      bool
}

func (*PopoverElement) isElement() {}

// Popover returns a non-modal popup card with the given ID. Render it while it
// is open; its semantic role is RoleDialog (non-modal), so set Label for
// accessibility and Agents.
//
// Placement defaults to below the trigger element (when Trigger is set and
// resolves in the frame) or the declaring parent element, aligned to its start
// edge; AnchorRect takes precedence over both. Tab and Shift+Tab move into and
// out of the popover in tree order (after the trigger element when set, else at
// the declaration position) without closing it. Clicks outside, Escape,
// pressing the trigger, and non-pointer activation/value changes outside call
// OnDismiss. Use Dialog for modal focus trapping.
func Popover(id string) *PopoverElement {
	return &PopoverElement{base: base{id: id}, gap: 4}
}

// Content sets the element displayed inside the popover card. Each call
// replaces any previous content; passing nil (or a typed nil) clears it.
func (p *PopoverElement) Content(content Element) *PopoverElement {
	if isNilElement(content) {
		content = nil
	}
	p.content = content
	return p
}

// Label sets the semantic label of the popover dialog for Agents and
// accessibility. Applications should provide a label.
func (p *PopoverElement) Label(label string) *PopoverElement {
	p.label, p.hasLabel = label, true
	return p
}

// Trigger declares the element that opened the popover. While open, the popover
// anchors to that element (unless AnchorRect is set), follows it in Tab order,
// closes without re-activating the trigger on click or keyboard activation, and
// returns focus to it on Escape or programmatic dismissal. Trigger requires
// OnDismiss.
func (p *PopoverElement) Trigger(r *Ref) *PopoverElement {
	p.trigger = r
	return p
}

// OnDismiss sets the callback invoked when the user clicks outside the popover,
// presses Escape, clicks or activates its Trigger, or performs a non-pointer
// activation or value change outside it. Leaving the popover via Tab, cx.Focus
// or Agent/accessibility focus does not call OnDismiss.
func (p *PopoverElement) OnDismiss(fn func(cx *Cx)) *PopoverElement {
	p.onDismiss = fn
	return p
}

// FocusOnOpen requests moving focus into the popover when it first opens: to its
// first focusable descendant, or to the popover card itself when it contains
// none. When false (the default), focus stays where it is.
func (p *PopoverElement) FocusOnOpen(v bool) *PopoverElement {
	p.focusOnOpen = v
	return p
}

// Above prefers placing the popover above its anchor element.
func (p *PopoverElement) Above() *PopoverElement {
	p.above = true
	return p
}

// Beside places the popover Gap pixels from the end edge of its anchor
// (to the right in LTR, to the left in RTL), flipping to the start side when
// there is not enough room.
func (p *PopoverElement) Beside() *PopoverElement {
	p.beside = true
	return p
}

// Gap sets the distance in logical pixels from the anchor (default 4).
func (p *PopoverElement) Gap(px float32) *PopoverElement {
	p.gap = px
	return p
}

// AnchorRect places the popover relative to r in window coordinates instead of
// its trigger or declaring element.
func (p *PopoverElement) AnchorRect(r Rect) *PopoverElement {
	p.anchorRect = &r
	return p
}

func (p *PopoverElement) layer(b *builder, parent *node) *AnchoredElement {
	th := b.th
	card := &DivElement{base: p.base}
	card.role = RoleDialog
	def := &Style{}
	def.Column().Background(th.Surface).Border(1, th.Border).Radius(th.Radius).Padding(12).Shadow(shadowMdPreset).
		TextColor(th.Text).applyBodyDefaults(th)
	if p.id != "" {
		popupMotionStyle(def, th)
	}
	card.defaults = def
	if p.content != nil {
		card.children = append(card.children, p.content)
	}
	a := Anchored(card)
	a.gap = p.gap
	a.above = p.above
	a.beside = p.beside
	a.anchorRect = p.anchorRect
	a.trigger = p.trigger
	a.onDismiss = p.onDismiss
	a.popup = p.id != ""
	a.popover = true
	a.focusOnOpen = p.focusOnOpen
	a.declareIndex = int32(len(parent.children))
	return a
}

// resolveTriggerForLayer returns the frame node for Ref r during buildLayers,
// including triggers inside kept or path-rebuilt subtrees not yet in f.refs.
func (b *builder) resolveTriggerForLayer(r *Ref) *node {
	if r == nil {
		return nil
	}
	if n := b.f.refs[r]; n != nil {
		return n
	}
	if b.w.presented == nil || (len(b.kept) == 0 && len(b.pathBuilt) == 0) {
		return nil
	}
	o := b.w.presented.refs[r]
	if o == nil {
		return nil
	}
	pass := b.w.passSeq
	var child *node
	// Layer roots are never kept; stop at x.layer != nil so a closed overlay's
	// node cannot walk across its anchor onto a kept outer subtree.
	for x := o; x != nil && x.layer == nil; child, x = x, x.up.cur {
		if s := x.slot; s != nil && s.seen == pass {
			if s.alt == nil {
				return o
			}
			if child != nil && b.pathCopies[x] == s.alt {
				if _, out := b.pathOut[child]; !out {
					return o
				}
			}
			return nil
		}
		if x.up == nil {
			break
		}
	}
	return nil
}

// hasFocusableDescendant reports whether any visible descendant of n takes Tab
// focus. Used for Popover cards so text-only popovers remain focusable.
func hasFocusableDescendant(n *node) bool {
	for _, c := range n.children {
		if c.isHidden() {
			continue
		}
		if c.takesFocus() || hasFocusableDescendant(c) {
			return true
		}
	}
	return false
}

type popoverWarnKind uint8

const (
	popoverWarnEmptyID popoverWarnKind = 1 + iota
	popoverWarnTriggerNoDismiss
)

type popoverWarnEntry struct {
	id       string
	anchor   layoutKey
	kind     popoverWarnKind
	seenPass uint64
}

func popoverAnchorKey(f *frame, l *node) layoutKey {
	if l.id != "" {
		return layoutKey{}
	}
	if p := f.parent(l); p != nil {
		return p.layoutIdentity()
	}
	return layoutKey{}
}

func (w *windowRuntime) markPopoverWarning(id string, anchor layoutKey, kind popoverWarnKind, pass uint64) bool {
	for i := range w.popoverWarned {
		e := &w.popoverWarned[i]
		if e.kind == kind && e.id == id && e.anchor == anchor {
			e.seenPass = pass
			return false
		}
	}
	w.popoverWarned = append(w.popoverWarned, popoverWarnEntry{
		id: id, anchor: anchor, kind: kind, seenPass: pass,
	})
	return true
}

func (w *windowRuntime) commitPopoverWarnings(f *frame) {
	if len(f.root.children) <= 1 && len(w.popoverWarned) == 0 {
		return
	}
	for _, l := range f.root.children[1:] {
		if l.layer == nil || !l.layer.popover {
			continue
		}
		anchor := popoverAnchorKey(f, l)
		if l.id == "" && w.markPopoverWarning("", anchor, popoverWarnEmptyID, f.pass) {
			w.reportOrEnqueueCommitError(fmt.Errorf("ui: Popover requires a non-empty ID"))
		}
		if l.layer.trigger != nil && l.layer.onDismiss == nil && w.markPopoverWarning(l.id, anchor, popoverWarnTriggerNoDismiss, f.pass) {
			if l.id == "" {
				w.reportOrEnqueueCommitError(fmt.Errorf("ui: Popover with Trigger requires OnDismiss"))
			} else {
				w.reportOrEnqueueCommitError(fmt.Errorf("ui: Popover %q with Trigger requires OnDismiss", l.id))
			}
		}
	}
	n := 0
	for i := range w.popoverWarned {
		if w.popoverWarned[i].seenPass == f.pass {
			w.popoverWarned[n] = w.popoverWarned[i]
			n++
		}
	}
	clear(w.popoverWarned[n:])
	w.popoverWarned = w.popoverWarned[:n]
}

type popoverDismissKind uint8

const (
	popoverDismissNone popoverDismissKind = iota
	popoverDismissEsc
	popoverDismissPointer
)

type popoverFocusEntry struct {
	id            string
	trigger       *Ref
	triggerID     string
	returnFocus   string
	returnVisible bool
	dismissKind   popoverDismissKind
	seenPass      uint64
}

func (w *windowRuntime) markPopoverDismiss(id string, kind popoverDismissKind) {
	for i := range w.popoverFocus {
		if w.popoverFocus[i].id == id {
			w.popoverFocus[i].dismissKind = kind
		}
	}
}

func firstPopoverFocus(f *frame, root *node) *node {
	return firstPopoverFocusWith(f, root, nil)
}

func firstPopoverFocusWith(f *frame, root *node, toolbarFocus map[string]string) *node {
	var first, secondary *node
	f.eachFocusIn(root, rovingFilter{}, toolbarFocus, func(n *node) bool {
		if n.dialogButton == 1 {
			if secondary == nil {
				secondary = n
			}
			return true
		}
		first = n
		return false
	})
	if first != nil {
		return first
	}
	return secondary
}

func isOpenPopoverLayerNode(l *node) bool {
	return l != nil && l.layer != nil && l.layer.usesPopoverFocus() && !l.isHidden() && l.id != ""
}

func (f *frame) hasOpenPopover(id string) bool {
	if f == nil || id == "" || f.root == nil {
		return false
	}
	for _, l := range f.root.children[1:] {
		if l.id == id && isOpenPopoverLayerNode(l) {
			return true
		}
	}
	return false
}

func (w *windowRuntime) commitPopoverFocus(prev, f *frame, at focusState) {
	if len(f.root.children) <= 1 && len(w.popoverFocus) == 0 {
		return
	}
	hasNew := false
	for _, l := range f.root.children[1:] {
		if !isOpenPopoverLayerNode(l) {
			continue
		}
		trigID := ""
		if t := f.layerTrigger(l.layer); t != nil {
			trigID = t.id
		}
		found := false
		for i := range w.popoverFocus {
			if w.popoverFocus[i].id == l.id {
				e := &w.popoverFocus[i]
				e.trigger = l.layer.trigger
				e.triggerID = trigID
				e.dismissKind = popoverDismissNone
				e.seenPass = f.pass
				found = true
				break
			}
		}
		if !found {
			hasNew = true
		}
	}

	var prevFocus *node
	if prev != nil && at.focus != "" {
		prevFocus = prev.byID.get(at.focus)
	}
	returned := false
	fallback := ""
	var closed []string
	for i := len(w.popoverFocus) - 1; i >= 0; i-- {
		e := w.popoverFocus[i]
		if e.seenPass == f.pass {
			continue
		}
		closed = append(closed, e.id)
		if !returned && e.dismissKind != popoverDismissPointer && w.focus == "" && !w.composing && prevFocus != nil {
			prevLayer := prev.byID.get(e.id)
			if prevLayer != nil && prev.contains(prevLayer, prevFocus) {
				var target *node
				if e.trigger != nil {
					if t := f.refs[e.trigger]; t != nil && t.takesFocus() && !t.isHidden() && !f.blocked(t) {
						target = t
					}
				}
				if target == nil && e.triggerID != "" {
					if t := f.byID.get(e.triggerID); t != nil && t.takesFocus() && !t.isHidden() && !f.blocked(t) {
						target = t
					}
				}
				if target == nil && e.returnFocus != "" {
					if r := f.byID.get(e.returnFocus); r != nil && r.takesFocus() && !r.isHidden() && !f.blocked(r) {
						target = r
					}
				}
				if target != nil {
					fallback = target.id
					w.setFocusID(target.id)
					if e.dismissKind == popoverDismissEsc {
						w.focusVisible = true
						w.scrollIntoView(target)
					} else {
						w.focusVisible = e.returnVisible
					}
					w.markDirty()
					returned = true
				}
			}
		}
		w.popoverFocus = append(w.popoverFocus[:i], w.popoverFocus[i+1:]...)
	}

	if !hasNew {
		return
	}
	inClosed := func(id string) bool {
		for _, c := range closed {
			if onOrIn(id, c) {
				return true
			}
		}
		return false
	}
	for _, l := range f.root.children[1:] {
		if !isOpenPopoverLayerNode(l) {
			continue
		}
		alreadyOpen := false
		for i := range w.popoverFocus {
			if w.popoverFocus[i].id == l.id {
				alreadyOpen = true
				break
			}
		}
		if alreadyOpen {
			continue
		}
		trigID := ""
		if t := f.layerTrigger(l.layer); t != nil {
			trigID = t.id
		}
		saved := ""
		for _, id := range [...]string{w.focus, at.focus, at.before, fallback} {
			if id == "" || inClosed(id) {
				continue
			}
			if n := f.byID.get(id); n == nil || !f.contains(l, n) {
				saved = id
				break
			}
		}
		w.popoverFocus = append(w.popoverFocus, popoverFocusEntry{
			id:            l.id,
			trigger:       l.layer.trigger,
			triggerID:     trigID,
			returnFocus:   saved,
			returnVisible: at.visible,
			seenPass:      f.pass,
		})
		if l.layer.focusOnOpen && !w.composing {
			inLayer := false
			if w.focus != "" {
				if fn := f.byID.get(w.focus); fn != nil && f.contains(l, fn) {
					inLayer = true
				}
			}
			if !inLayer {
				if target := firstPopoverFocusWith(f, l, w.toolbarFocus); target != nil && !f.blocked(target) {
					w.setFocusID(target.id)
					if w.focusVisible {
						w.scrollIntoView(target)
					}
					w.markDirty()
				}
			}
		}
	}
}

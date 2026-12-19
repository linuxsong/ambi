package ui

import "slices"

type rovingKind uint8

const (
	rovingNone rovingKind = iota
	rovingRadio
	rovingToolbar
)

type rovingFilter struct {
	kind rovingKind
	stop *node
}

func (n *node) rovingMode() uint8 {
	if n == nil || n.attrs == nil {
		return 0
	}
	return n.attrs.roving
}

func isRovingAttrHeader(n *node) bool {
	return n != nil && n.role == RoleRow && n.rovingMode() == rovingAttrHeader
}

func isRovingAttrGroup(n *node) bool {
	return n != nil && (n.role == RoleGroup && n.rovingMode() == rovingAttrGroup || isRovingAttrHeader(n))
}

func isRovingActionGroup(n *node) bool {
	return n != nil && (n.role == RoleToolbar || isRovingAttrGroup(n))
}

// enclosingRovingActionParent returns the nearest RoleToolbar or roving
// RoleGroup ancestor of n without crossing an anchored layer or modal
// boundary, using raw roles rather than active status to avoid recursion.
func (f *frame) enclosingRovingActionParent(n *node) *node {
	for cur := n; cur != nil && cur.layer == nil; {
		p := f.parent(cur)
		if p == nil || f.blocked(p) {
			break
		}
		if isRovingActionGroup(p) {
			return p
		}
		cur = p
	}
	return nil
}

func (f *frame) isActiveRovingActionGroup(n *node) bool {
	if n == nil {
		return false
	}
	if n.role == RoleToolbar || isRovingAttrHeader(n) {
		return true
	}
	if !isRovingAttrGroup(n) {
		return false
	}
	p := f.enclosingRovingActionParent(n)
	return p == nil || isToolbarVertical(p) != isToolbarVertical(n)
}

func isRovingGroup(n *node) bool {
	return n != nil && (n.role == RoleRadioGroup || isRovingActionGroup(n))
}

func isToolbarVertical(g *node) bool {
	if g == nil {
		return false
	}
	if g.attrs != nil && g.attrs.orientation != semanticOrientationUnset {
		return g.attrs.orientation == semanticOrientationVertical
	}
	return g.style.direction == dirColumn || g.style.direction == dirColumnReverse
}

// eachRadio calls fn with the radios of group g that take focus, in Tab
// order, until fn returns false. Radios in a nested group are its own, and
// anchored layers belong to their own scope.
func eachRadio(g *node, fn func(*node) bool) bool {
	for _, c := range g.children {
		switch {
		case c.layer != nil || c.sub&subFocus == 0 || isRovingGroup(c):
		case c.role == RoleRadio:
			if !c.radioExcluded() && c.takesFocus() && !fn(c) {
				return false
			}
		default:
			if !eachRadio(c, fn) {
				return false
			}
		}
	}
	return true
}

// radioStop returns the radio of group g that Tab focuses: the checked
// one, else the first; nil when none takes focus.
func radioStop(g *node) *node {
	var first, checked *node
	eachRadio(g, func(r *node) bool {
		if first == nil {
			first = r
		}
		if r.checked == 1 {
			checked = r
		}
		return checked == nil
	})
	if checked != nil {
		return checked
	}
	return first
}

// radioGroup returns the radio group of radio n without crossing an anchored
// layer or modal boundary, or nil.
func (f *frame) radioGroup(n *node) *node {
	if n == nil || n.role != RoleRadio || n.radioUngrouped() {
		return nil
	}
	for cur := n; cur != nil && cur.layer == nil; {
		p := f.parent(cur)
		if p == nil || f.blocked(p) {
			break
		}
		if p.role == RoleRadioGroup {
			return p
		}
		cur = p
	}
	return nil
}

// enclosingToolbar returns the nearest RoleToolbar ancestor of n without
// crossing an anchored layer or modal boundary, or nil.
func (f *frame) enclosingToolbar(n *node) *node {
	for cur := n; cur != nil && cur.layer == nil; {
		p := f.parent(cur)
		if p == nil || f.blocked(p) {
			break
		}
		if p.role == RoleToolbar {
			return p
		}
		cur = p
	}
	return nil
}

func (f *frame) enclosingRovingActionGroup(n *node) *node {
	for cur := n; cur != nil && cur.layer == nil; {
		p := f.parent(cur)
		if p == nil || f.blocked(p) {
			break
		}
		if f.isActiveRovingActionGroup(p) {
			return p
		}
		cur = p
	}
	return nil
}

// rovingTabOwner returns the outermost roving group that owns n's single Tab
// stop (the outermost enclosing RoleToolbar or roving RoleGroup, else the
// enclosing RoleRadioGroup for a grouped radio), stopping at layer and modal
// boundaries.
func (f *frame) rovingTabOwner(n *node) *node {
	if n == nil {
		return nil
	}
	var actionGrp, radioGrp *node
	wantRadio := n.role == RoleRadio && !n.radioUngrouped()
	for cur := n; cur != nil && cur.layer == nil; {
		p := f.parent(cur)
		if p == nil || f.blocked(p) {
			break
		}
		switch {
		case f.isActiveRovingActionGroup(p):
			actionGrp = p
		case p.role == RoleRadioGroup:
			if wantRadio && radioGrp == nil {
				radioGrp = p
			}
			wantRadio = false
		}
		cur = p
	}
	if actionGrp != nil {
		return actionGrp
	}
	return radioGrp
}

func (f *frame) syntheticPinnedRowClip(p *node) bool {
	if content := f.parent(p); content != nil && p.style.overflowX == overflowHidden && p.style.overflowY == overflowHidden {
		col := f.parent(content)
		return col != nil && col.list != nil && col.list.grid == nil && len(col.children) > 0 && col.children[0] == content
	}
	return false
}

// toolbarItemClipped reports whether item is completely clipped along an axis
// that has no enclosing scroll container (stopping at layer boundaries).
func (f *frame) toolbarItemClipped(item *node) bool {
	if item == nil || (item.bounds.Width <= 0 && item.bounds.Height <= 0) {
		return false
	}
	x0, x1 := item.bounds.X, item.bounds.X+item.bounds.Width
	y0, y1 := item.bounds.Y, item.bounds.Y+item.bounds.Height
	scrollX, scrollY := false, false
	for cur := item; ; {
		p := f.spaceParent(cur)
		if p == nil {
			break
		}
		if d := p.scrollShift(); d != (Point{}) {
			// From p's content space to its own (ADR-096).
			x0, x1, y0, y1 = x0+d.X, x1+d.X, y0+d.Y, y1+d.Y
		}
		if p.style.overflowX == overflowScroll {
			scrollX = true
		}
		if p.style.overflowY == overflowScroll {
			scrollY = true
		}
		skipClip := f.syntheticPinnedRowClip(p)
		if p.style.overflowX == overflowHidden && !scrollX && !skipClip {
			pb := p.paddingBox()
			x0 = max(x0, pb.X)
			x1 = min(x1, pb.X+pb.Width)
		}
		if p.style.overflowY == overflowHidden && !scrollY && !skipClip {
			pb := p.paddingBox()
			y0 = max(y0, pb.Y)
			y1 = min(y1, pb.Y+pb.Height)
		}
		cur = p
	}
	if !scrollX && f.width > 0 {
		x0 = max(x0, 0)
		x1 = min(x1, f.width)
	}
	if !scrollY && f.height > 0 {
		y0 = max(y0, 0)
		y1 = min(y1, f.height)
	}
	return x1 <= x0 || y1 <= y0
}

// eachToolbarItem calls fn with each unclipped focusable logical item in tb,
// collapsing nested roving groups into a single slot (slotGroup != nil) and
// ignoring anchored layers.
func (f *frame) eachToolbarItem(tb *node, toolbarFocus map[string]string, fn func(item, slotGroup *node) bool) bool {
	return f.eachRovingActionItems(tb, tb != nil && tb.role == RoleToolbar, toolbarFocus, fn)
}

func (f *frame) eachRovingActionItems(n *node, checkClip bool, toolbarFocus map[string]string, fn func(item, slotGroup *node) bool) bool {
	for _, c := range n.children {
		if c.layer != nil || c.sub&subFocus == 0 {
			continue
		}
		if c.role == RoleRadioGroup || f.isActiveRovingActionGroup(c) {
			if sub := f.rovingStop(c, toolbarFocus); sub != nil && (!checkClip || !f.toolbarItemClipped(sub)) {
				if !fn(sub, c) {
					return false
				}
			}
			continue
		}
		if c.list != nil && c.list.grid != nil {
			if c.takesFocus() && (!checkClip || !f.toolbarItemClipped(c)) && !fn(c, nil) {
				return false
			}
			continue
		}
		if c.takesFocus() && (!checkClip || !f.toolbarItemClipped(c)) {
			if !fn(c, nil) {
				return false
			}
		}
		if c.below&subFocus != 0 && !f.eachRovingActionItems(c, checkClip, toolbarFocus, fn) {
			return false
		}
	}
	return true
}

// rovingStop returns the single Tab stop node for roving group g, or nil when
// g has no eligible item.
func (f *frame) rovingStop(g *node, toolbarFocus map[string]string) *node {
	if g == nil {
		return nil
	}
	switch {
	case g.role == RoleRadioGroup:
		return radioStop(g)
	case f.isActiveRovingActionGroup(g):
		memID := ""
		var memNode *node
		if g.id != "" && len(toolbarFocus) > 0 {
			memID = toolbarFocus[g.id]
			if memID != "" {
				memNode = f.byID.get(memID)
			}
		}
		var first, exact, groupMatch *node
		f.eachToolbarItem(g, toolbarFocus, func(item, slotGroup *node) bool {
			if first == nil {
				first = item
			}
			if memID != "" {
				if item.id == memID {
					exact = item
					return false
				}
				if groupMatch == nil && slotGroup != nil && memNode != nil && f.contains(slotGroup, memNode) {
					groupMatch = item
				}
			}
			return true
		})
		if exact != nil {
			return exact
		}
		if groupMatch != nil {
			return groupMatch
		}
		return first
	}
	return nil
}

// rovingArrow handles arrow and Home/End navigation from focused node fn within
// its enclosing roving groups (innermost to outermost), stopping at layer and
// modal boundaries.
func (w *windowRuntime) rovingArrow(fn *node, key KeyName) bool {
	if fn == nil || fn.disabled {
		return false
	}
	f := w.presented
	for cur := fn; cur != nil && cur.layer == nil; {
		p := f.parent(cur)
		if p == nil || f.blocked(p) {
			break
		}
		switch {
		case p.role == RoleRadioGroup:
			if w.radioGroupArrow(p, fn, key) {
				return true
			}
		case f.isActiveRovingActionGroup(p):
			if w.toolbarArrow(p, fn, key) {
				return true
			}
		}
		cur = p
	}
	return false
}

func (w *windowRuntime) radioGroupArrow(g, fn *node, key KeyName) bool {
	if fn.role != RoleRadio || fn.radioExcluded() || w.presented.radioGroup(fn) != g {
		return false
	}
	var delta int
	switch g.ts.layoutDirection.logicalHorizontalKey(key) {
	case KeyUp, KeyLeft:
		delta = -1
	case KeyDown, KeyRight:
		delta = 1
	default:
		return false
	}
	var buf [8]*node
	radios := buf[:0]
	eachRadio(g, func(r *node) bool {
		radios = append(radios, r)
		return true
	})
	i := slices.Index(radios, fn)
	if i < 0 {
		return true
	}
	next := radios[(i+delta+len(radios))%len(radios)]
	if next == fn || !w.setFocus(next.id, true) {
		return true
	}
	w.dismissFrom(next)
	if next.activatable() {
		w.activate(next)
	}
	return true
}

func (w *windowRuntime) toolbarArrow(tb, fn *node, key KeyName) bool {
	mode := 0 // -1 prev, +1 next, -2 first, +2 last
	switch {
	case key == KeyHome:
		mode = -2
	case key == KeyEnd:
		mode = 2
	case isToolbarVertical(tb):
		switch key {
		case KeyUp:
			mode = -1
		case KeyDown:
			mode = 1
		default:
			return false
		}
	default:
		switch tb.ts.layoutDirection.logicalHorizontalKey(key) {
		case KeyLeft:
			mode = -1
		case KeyRight:
			mode = 1
		default:
			return false
		}
	}
	f := w.presented
	var first, prev, after, last *node
	matched := false
	f.eachToolbarItem(tb, w.toolbarFocus, func(item, slotGroup *node) bool {
		if first == nil {
			first = item
		}
		if matched && after == nil {
			after = item
			if mode == 1 {
				return false
			}
		}
		if !matched && (item == fn || (slotGroup != nil && f.contains(slotGroup, fn))) {
			matched = true
			prev = last
			if mode == -2 {
				return false
			}
		}
		last = item
		return true
	})
	if first == nil || !matched {
		return false
	}
	var next *node
	switch mode {
	case -2:
		next = first
	case 2:
		next = last
	case -1:
		next = prev
		if next == nil {
			next = last
		}
	case 1:
		next = after
		if next == nil {
			next = first
		}
	}
	if next == fn {
		return true
	}
	if w.setFocus(next.id, true) {
		w.scrollIntoView(next)
	}
	return true
}

func (w *windowRuntime) recordToolbarFocus(f *frame, id string) {
	if f == nil || id == "" {
		return
	}
	n := f.byID.get(id)
	for cur := n; cur != nil && cur.layer == nil; {
		p := f.parent(cur)
		if p == nil || f.blocked(p) {
			break
		}
		if f.isActiveRovingActionGroup(p) && p.id != "" {
			if w.toolbarFocus == nil {
				w.toolbarFocus = make(map[string]string)
			}
			w.toolbarFocus[p.id] = id
		}
		cur = p
	}
}

func (w *windowRuntime) pruneToolbarFocus(f *frame) {
	if len(w.toolbarFocus) == 0 {
		return
	}
	for id := range w.toolbarFocus {
		if f == nil {
			delete(w.toolbarFocus, id)
			continue
		}
		n := f.byID.get(id)
		if n == nil || !f.isActiveRovingActionGroup(n) {
			delete(w.toolbarFocus, id)
		}
	}
}

type toolbarClippedScan struct {
	first  *node
	before *node
	seen   bool
}

func (f *frame) scanClippedRelocate(cur, target *node, st *toolbarClippedScan) {
	for _, c := range cur.children {
		if c.layer != nil || c.sub&subFocus == 0 {
			continue
		}
		if c.role == RoleRadioGroup || f.isActiveRovingActionGroup(c) {
			if c == target || f.contains(c, target) {
				st.seen = true
				continue
			}
			if sub := f.rovingStop(c, nil); sub != nil && !f.toolbarItemClipped(sub) {
				if st.first == nil {
					st.first = sub
				}
				if !st.seen {
					st.before = sub
				}
			}
			continue
		}
		if c == target {
			st.seen = true
			continue
		}
		if c.list != nil && c.list.grid != nil {
			if c.takesFocus() && !f.toolbarItemClipped(c) {
				if st.first == nil {
					st.first = c
				}
				if !st.seen {
					st.before = c
				}
			}
			continue
		}
		if c.takesFocus() && !f.toolbarItemClipped(c) {
			if st.first == nil {
				st.first = c
			}
			if !st.seen {
				st.before = c
			}
		}
		if c.below&subFocus != 0 {
			f.scanClippedRelocate(c, target, st)
		}
	}
}

// relocateClippedToolbarFocus moves focus off a toolbar item that has been
// completely clipped by non-scroll bounds in f, picking the nearest unclipped
// item before it (else the first unclipped item, else clearing focus).
func (w *windowRuntime) relocateClippedToolbarFocus(f *frame, n *node) {
	if w.composing || n == nil || f.blocked(n) || !f.toolbarItemClipped(n) {
		return
	}
	tb := f.enclosingToolbar(n)
	if tb == nil {
		return
	}
	var st toolbarClippedScan
	f.scanClippedRelocate(tb, n, &st)
	target := ""
	if st.before != nil {
		target = st.before.id
	} else if st.first != nil {
		target = st.first.id
	}
	w.setFocusID(target)
	w.markDirty()
}

func scanLostToolbarBefore(prev, next *frame, cur, old, tb *node, before **node) bool {
	checkClip := tb != nil && tb.role == RoleToolbar
	for _, c := range cur.children {
		if c.layer != nil || c.sub&subFocus == 0 {
			continue
		}
		if c == old || ((c.role == RoleRadioGroup || prev.isActiveRovingActionGroup(c)) && prev.contains(c, old)) {
			return false
		}
		if c.role == RoleRadioGroup || prev.isActiveRovingActionGroup(c) {
			if c.id != "" {
				if ng := next.byID.get(c.id); ng != nil && ng.sub&subFocus != 0 && next.enclosingRovingActionGroup(ng) == tb {
					if cand := next.rovingStop(ng, nil); cand != nil && !cand.isHidden() && (!checkClip || !next.toolbarItemClipped(cand)) {
						*before = cand
					}
				}
			}
			continue
		}
		if c.list != nil && c.list.grid != nil {
			if c.takesFocus() && c.id != "" {
				if cand := next.byID.get(c.id); cand != nil && cand.takesFocus() && !cand.isHidden() && next.enclosingRovingActionGroup(cand) == tb && (!checkClip || !next.toolbarItemClipped(cand)) {
					*before = cand
				}
			}
			continue
		}
		if c.takesFocus() && c.id != "" {
			if cand := next.byID.get(c.id); cand != nil && cand.takesFocus() && !cand.isHidden() && next.enclosingRovingActionGroup(cand) == tb && (!checkClip || !next.toolbarItemClipped(cand)) {
				*before = cand
			}
		}
		if c.below&subFocus != 0 && !scanLostToolbarBefore(prev, next, c, old, tb, before) {
			return false
		}
	}
	return true
}

func recoverInRovingGroup(prev, f *frame, p, anchor *node) string {
	if prev.isActiveRovingActionGroup(p) && p.id != "" {
		if tb := f.byID.get(p.id); tb != nil && !tb.isHidden() && !tb.disabled && !f.blocked(tb) && f.isActiveRovingActionGroup(tb) {
			if anchor != nil {
				var before *node
				scanLostToolbarBefore(prev, f, p, anchor, tb, &before)
				if before != nil {
					return before.id
				}
			}
			if first := f.rovingStop(tb, nil); first != nil {
				return first.id
			}
		}
	}
	return ""
}

func recoverInRovingAncestors(prev, f *frame, start, anchor *node) string {
	for cur := start; cur != nil && cur.layer == nil; {
		p := prev.parent(cur)
		if p == nil || prev.blocked(p) {
			break
		}
		if id := recoverInRovingGroup(prev, f, p, anchor); id != "" {
			return id
		}
		cur = p
	}
	return ""
}

// lostToolbarFocus finds the nearest surviving unclipped item when the
// previously focused toolbar item disappears or becomes unavailable in f.
// If the immediate enclosing roving group has no surviving stops (e.g., an
// inner Segmented was disabled or removed), recovery walks up the ancestor
// roving chain to outer RoleToolbar containers. If lostID belonged to an open
// overflow menu layer whose toolbar survives, focus moves back to that
// toolbar's roving stop.
func (w *windowRuntime) lostToolbarFocus(prev, f *frame, lostID string) string {
	if prev == nil || lostID == "" || w.composing {
		return ""
	}
	old := prev.byID.get(lostID)
	if id := recoverInRovingAncestors(prev, f, old, old); id != "" {
		return id
	}
	for p := old; p != nil; p = prev.parent(p) {
		if p.layer == nil {
			continue
		}
		if p.layer.usesPopoverFocus() {
			// Leave trigger restoration to commitPopoverFocus.
			return ""
		}
		if opener := prev.parent(p); opener != nil {
			for cur := opener; cur != nil && cur.layer == nil; {
				anc := prev.parent(cur)
				if anc == nil || prev.blocked(anc) {
					break
				}
				if prev.isActiveRovingActionGroup(anc) && anc.id != "" {
					if tb := f.byID.get(anc.id); tb != nil && !tb.isHidden() && !tb.disabled && !f.blocked(tb) && f.isActiveRovingActionGroup(tb) {
						if stop := f.rovingStop(tb, w.toolbarFocus); stop != nil {
							return stop.id
						}
					}
				}
				cur = anc
			}
		}
		break
	}
	return ""
}

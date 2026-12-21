package ui

import (
	"fmt"
	"math"
)

// Subtree summaries (D112). After place, every node records which kinds of
// nodes its subtree contains and the region its visible nodes can be hit in.
// Hit testing, tab order, OnScroll notification and the repaint gates walk
// down only where a summary says there is something to find, instead of the
// frame keeping lists of all nodes; so does keepsPlacement for the elements
// with OnSizeChange. A node shared with the presented frame
// keeps its summary: its subtree and geometry are those it was summarized
// with (a node whose geometry changes is copied, see placeShared).

// subtreeFlags summarizes a node's subtree (node.sub) or its descendants
// (node.below, which the walks use to skip a node's children without visiting
// each). Nodes that neither hit nor take focus (hidden subtrees, pass-through
// layers) add no subModal or subFocus.
type subtreeFlags uint8

const (
	subModal  subtreeFlags = 1 << iota // a modal scope
	subFocus                           // a node that takes Tab focus
	subScroll                          // a scroll container, hidden ones included
	subWatch                           // an element with OnSizeChange or OnVisibilityChange, hidden ones included
	subLive                            // a paint-live source (see recordPaintLiveSource)
	subUnsafe                          // a node color repaint cannot handle (colorUnsafe)
	subMotion                          // an AnimateLayout or Enter element, hidden ones included (see motionPass)
	// subDone marks a computed summary. A new version of a node (reborn)
	// starts without one, including copies made in a pass that ended before
	// summarize: a later pass can still share them.
	subDone
)

// hitExtent bounds the points that hit a node of a subtree, as the edges of
// the union of their visible hit rectangles. The zero value is empty. Edges
// are computed as Rect.Contains computes them, so the bound is exact.
type hitExtent struct{ x0, y0, x1, y1 float32 }

// unboundedExtent is a live WebView's: it hits its platform clip, which is
// computed after the summaries (computeHostSpecs).
var unboundedExtent = hitExtent{
	float32(math.Inf(-1)), float32(math.Inf(-1)), float32(math.Inf(1)), float32(math.Inf(1)),
}

func (e hitExtent) contains(p Point) bool {
	return p.X >= e.x0 && p.X < e.x1 && p.Y >= e.y0 && p.Y < e.y1
}

// empty also holds for NaN edges, which contain no point.
func (e hitExtent) empty() bool { return !(e.x1 > e.x0 && e.y1 > e.y0) }

func (e *hitExtent) union(o hitExtent) {
	switch {
	case o.empty():
	case e.empty():
		*e = o
	default:
		if o.x0 < e.x0 {
			e.x0 = o.x0
		}
		if o.y0 < e.y0 {
			e.y0 = o.y0
		}
		if o.x1 > e.x1 {
			e.x1 = o.x1
		}
		if o.y1 > e.y1 {
			e.y1 = o.y1
		}
	}
}

func (e *hitExtent) add(r Rect) {
	e.union(hitExtent{r.X, r.Y, r.X + r.Width, r.Y + r.Height})
}

// ownHitExtent bounds the points hitBy accepts.
func (n *node) ownHitExtent() hitExtent {
	if n.kind == kindWebView {
		return unboundedExtent
	}
	if n.hits == nil {
		r := n.bounds.Intersect(n.clip)
		return hitExtent{r.X, r.Y, r.X + r.Width, r.Y + r.Height}
	}
	var e hitExtent
	for _, r := range n.hits {
		e.add(r.Intersect(n.clip))
	}
	return e
}

// ownSub is the summary of n alone, before the rules for hidden nodes and
// pass-through layers.
func (n *node) ownSub() subtreeFlags {
	var s subtreeFlags
	if n.modal {
		s |= subModal
	}
	if n.takesFocus() {
		s |= subFocus
	}
	if n.scrollable {
		s |= subScroll
	}
	if n.observer.active() {
		s |= subWatch
	}
	if n.kind == kindImage && n.img != nil && !n.sourceImage {
		s |= subLive
	}
	if n.canvas != nil || n.kind == kindWebView || n.fading || n.style.set[0]&(sLayoutAnim|sEnter|sExit) != 0 {
		s |= subUnsafe
	}
	if n.motionElement() {
		s |= subMotion
	}
	return s
}

// takesFocus reports whether Tab can focus n when it is shown.
func (n *node) takesFocus() bool {
	return n.focusable && n.id != "" && !n.disabled && n.menuOpener != menuOpenerBarTitle
}

// reborn makes n a new version, allocated in pass: one to summarize and
// describe (semOut).
func (n *node) reborn(pass uint64) {
	n.born, n.sub, n.below, n.sem = pass, 0, 0, nil
}

// summarize computes the summaries of n's subtree that have none, after
// place and the layers. The children of a hidden node add only their scroll
// containers, OnSizeChange elements and motion elements (place updates and
// lists hidden ones too, motionPass resets them); a pass-through layer's add no focus, modal or hit region, but do
// paint. states holds the plain scroll containers' children summaries
// (childSummary); nil uses none.
func (f *frame) summarize(n *node, states map[string]*elemState) {
	if n.sub&subDone != 0 {
		return
	}
	if frameMetricsEnabled {
		f.metricCount(metricSummarized, 1)
	}
	var kids subtreeFlags
	var ext, ink hitExtent
	free := false
	cs := n.childSummary(states)
	if cs != nil {
		kids, ext, free = cs.sub, cs.extent, cs.free
	} else if cs = n.summaryCache(states); cs != nil {
		// The loop below, also collecting the effects, so that the other
		// nodes do not pay for them (D3592).
		effects := cs.effects[:0]
		for i, c := range n.children {
			if c.sub&subDone == 0 {
				f.summarize(c, states)
			}
			kids |= c.sub
			ext.union(c.extent)
			ink.union(c.ink)
			free = free || c.order&orderFree != 0
			if c.sub&(subScroll|subWatch) != 0 || c.role == RoleToolbar && !c.isHidden() && c.id != "" {
				effects = append(effects, int32(i))
			}
		}
		*cs = childSummary{children: n.children, sub: kids &^ subDone, free: free, order: childOrder(n.children), extent: ext, effects: effects}
	} else {
		for _, c := range n.children {
			if c.sub&subDone == 0 {
				f.summarize(c, states)
			}
			kids |= c.sub
			ext.union(c.extent)
			ink.union(c.ink)
			free = free || c.order&orderFree != 0
		}
	}
	ext = n.contentExtent(ext)
	kids &^= subDone
	own := n.ownSub()
	order := orderNone
	switch {
	case n.isHidden():
		own &^= subModal | subFocus
		kids &= subScroll | subWatch | subMotion
		ext, ink = hitExtent{}, hitExtent{}
	case n.layer != nil && n.layer.passThrough:
		own &^= subModal | subFocus
		kids &= subScroll | subWatch | subLive | subUnsafe | subMotion
		ext = hitExtent{}
		ink, order = n.subtreeInk(ink, free, f.scale, f.textScale, cs)
	default:
		ext.union(n.ownHitExtent())
		ink, order = n.subtreeInk(ink, free, f.scale, f.textScale, cs)
	}
	n.sub, n.below, n.extent, n.ink, n.order = own|kids|subDone, kids, ext, ink, order
}

// childSummary is what summarize gathers from a plain scroll container's
// children, cached in its state for the children slice it was computed for
// (ADR-096, D3585). Its children keep their content coordinates and their
// summaries when only its offset changes, and its copies share the slice
// (lend), so the copy's summary and placement (keepChildren) use the cache
// instead of visiting every child. A slice a version or this cache holds is
// never written in place (D3586).
type childSummary struct {
	children []*node
	sub      subtreeFlags // the union of their summaries, without subDone
	free     bool         // one of them is order-free
	order    uint8        // childOrder(children)
	extent   hitExtent    // the union of their hit extents, in content space
	// effects are the indexes, in order, of the children place does more
	// for than keep their geometry: those with scroll containers or
	// OnSizeChange elements, and visible toolbars (see placeShared).
	effects []int32
}

// childSummary returns n's cached children summary, if n is a plain scroll
// container whose state holds one for its children.
func (n *node) childSummary(states map[string]*elemState) *childSummary {
	if states == nil || len(n.children) == 0 || !n.plainScroller() {
		return nil
	}
	if st := states[n.id]; st != nil {
		return st.scroller.summaryOf(n.children)
	}
	return nil
}

// summaryOf returns the children summary sc holds if it summarizes
// children, which are not empty, and nil otherwise.
func (sc *scrollerCache) summaryOf(children []*node) *childSummary {
	if sc == nil || len(children) == 0 || !sameSlice(sc.summary.children, children) {
		return nil
	}
	return &sc.summary
}

// summaryCache returns where to cache the summary of n's children, which
// summarize overwrites, or nil if n caches none.
func (n *node) summaryCache(states map[string]*elemState) *childSummary {
	if states == nil || len(n.children) == 0 || !n.plainScroller() {
		return nil
	}
	st := states[n.id]
	if st == nil {
		return nil // a hidden container that was never shown
	}
	return &st.scrollerCache().summary
}

// sameSlice reports whether a and b are the same slice: the same elements
// in the same backing array.
func sameSlice(a, b []*node) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

// summaryStates returns the states that hold the children summaries:
// none for the verifier's reference builds, which share and cache nothing.
func (b *builder) summaryStates() map[string]*elemState {
	if b.f.reference {
		return nil
	}
	return b.w.states
}

// indexSummaries derives the frame's entries from its summaries.
func (f *frame) indexSummaries(win *node) {
	f.modal = lastModal(win)
	f.addScrollers(win)
	f.addPaintLiveSources(win)
	if win.sub&subUnsafe != 0 {
		f.colorUnsafe = true
		if frameMetricsEnabled {
			f.addMetricHazards(win)
		}
	}
}

// lastModal returns the last modal scope in paint order: the topmost.
func lastModal(n *node) *node {
	if n.sub&subModal == 0 {
		return nil
	}
	for i := len(n.children) - 1; i >= 0 && n.below&subModal != 0; i-- {
		if m := lastModal(n.children[i]); m != nil {
			return m
		}
	}
	if n.modal {
		return n
	}
	return nil
}

func (f *frame) addScrollers(n *node) {
	if n.scrollable && n.onScroll != nil {
		f.scrollers = append(f.scrollers, n)
	}
	if n.below&subScroll != 0 {
		for _, c := range n.children {
			if c.sub&subScroll != 0 {
				f.addScrollers(c)
			}
		}
	}
}

// appendMotion appends the motion elements of n's subtree to out in tree
// order, hidden ones included.
func appendMotion(out []*node, n *node) []*node {
	if n.motionElement() {
		out = append(out, n)
	}
	if n.below&subMotion != 0 {
		for _, c := range n.children {
			if c.sub&subMotion != 0 {
				out = appendMotion(out, c)
			}
		}
	}
	return out
}

func (f *frame) addPaintLiveSources(n *node) {
	f.recordPaintLiveSource(n)
	if n.below&subLive != 0 {
		for _, c := range n.children {
			if c.sub&subLive != 0 {
				f.addPaintLiveSources(c)
			}
		}
	}
}

func (f *frame) addMetricHazards(n *node) {
	f.metricNodeHazards(n)
	if n.below&subUnsafe != 0 {
		for _, c := range n.children {
			if c.sub&subUnsafe != 0 {
				f.addMetricHazards(c)
			}
		}
	}
}

// hitTest returns the topmost node containing p (reverse paint order).
// While a modal is shown, only it, toasts and window controls take input.
func (f *frame) hitTest(p Point) *node {
	var timer metricsHitTimer
	if frameMetricsEnabled {
		timer = f.metricHitStart()
	}
	var hit *node
	if f.root != nil {
		hit = hitInWithPins(f.root, p, f.tablePins, timer)
	}
	if f.blocked(hit) {
		hit = f.hitPlacedWindowControls(p, timer)
	}
	if frameMetricsEnabled {
		timer.finish()
	}
	return hit
}

// hitIn visits the nodes whose subtree's extent contains p, topmost first.
func hitIn(n *node, p Point, timer metricsHitTimer) *node {
	return hitInWithPins(n, p, nil, timer)
}

func hitInWithPins(n *node, p Point, tablePins map[*nodeBuild]*tablePinLayout, timer metricsHitTimer) *node {
	if !n.extent.contains(p) {
		return nil
	}
	if frameMetricsEnabled {
		timer.candidate()
	}
	visitChildren := true
	if len(n.children) > 0 &&
		(n.style.overflowX != overflowVisible || n.style.overflowY != overflowVisible) &&
		n.style.radii != ([4]float32{}) {
		visitChildren = n.hitInnerRounded(p)
	}
	q := p
	if visitChildren && n.plainScroller() {
		// The children are in n's content space, shown in its viewport.
		visitChildren = n.viewportClip().Contains(p)
		d := n.scrollShift()
		q = Point{p.X - d.X, p.Y - d.Y}
	}
	if visitChildren && tablePins != nil {
		if pin := tablePins[n.nodeBuild]; pin.active() {
			if hit := hitPinnedChildren(n, pin, q, tablePins, timer); hit != nil {
				return hit
			}
			visitChildren = false
		}
	}
	if visitChildren {
		lo, hi := 0, len(n.children)
		if order := n.order & orderMask; order != orderNone {
			lo, hi = searchInk(n.children, order, hitExtent{q.X, q.Y, q.X, q.Y})
		}
		for i := hi - 1; i >= lo; i-- {
			if hit := hitInWithPins(n.children[i], q, tablePins, timer); hit != nil {
				return hit
			}
		}
	}
	if n.hitBy(p) {
		return n
	}
	return nil
}

// eachFocusWith calls fn with the nodes that take Tab focus, in tab order
// (paint order, with non-modal Popovers spliced after their trigger or at
// their declaration position), until fn returns false. While a modal is shown,
// only those inside it take part (anchored layers belong to their anchor's
// scope).
func (f *frame) eachFocusWith(toolbarFocus map[string]string, fn func(*node) bool) {
	if f.root == nil || f.root.sub&subFocus == 0 {
		return
	}
	if !f.hasVisiblePopover() {
		f.eachFocusIn(f.root, rovingFilter{}, toolbarFocus, fn)
		return
	}
	plan := f.buildPopoverFocusPlan()
	if len(plan.reordered) == 0 {
		f.eachFocusIn(f.root, rovingFilter{}, toolbarFocus, fn)
		return
	}
	visited := make(map[*node]bool, len(plan.reordered))
	f.eachFocusWithPopovers(f.root, true, rovingFilter{}, toolbarFocus, plan, visited, fn)
}

func (f *frame) hasVisiblePopover() bool {
	for i := 1; i < len(f.root.children); i++ {
		c := f.root.children[i]
		if c.layer != nil && c.layer.usesPopoverFocus() && !c.isHidden() {
			return true
		}
	}
	return false
}

type popoverFocusPlan struct {
	reordered map[*node]bool
	afterNode map[*node][]*node
	atSlot    map[*node][]*node
	mustVisit map[*node]bool
}

func (f *frame) buildPopoverFocusPlan() *popoverFocusPlan {
	plan := &popoverFocusPlan{
		reordered: make(map[*node]bool),
		afterNode: make(map[*node][]*node),
		atSlot:    make(map[*node][]*node),
		mustVisit: make(map[*node]bool),
	}
	enclosingPopover := func(n *node) *node {
		for p := n; p != nil; p = f.parent(p) {
			if p.layer != nil && p.layer.usesPopoverFocus() {
				return p
			}
		}
		return nil
	}
	isInFrame := func(layer, n *node) bool {
		for p := n; p != nil; p = f.parent(p) {
			if p == layer {
				return false
			}
			if p == f.root {
				return true
			}
		}
		return false
	}
	hostOf := make(map[*node]*node)
	createsCycle := func(layer, host *node) bool {
		for cur := host; cur != nil; {
			if cur == layer {
				return true
			}
			if enc := enclosingPopover(cur); enc != nil {
				if enc == layer {
					return true
				}
				cur = hostOf[enc]
				continue
			}
			break
		}
		return false
	}
	markPath := func(n *node) {
		for p := n; p != nil; p = f.parent(p) {
			if plan.mustVisit[p] {
				break
			}
			plan.mustVisit[p] = true
		}
	}
	for i := 1; i < len(f.root.children); i++ {
		l := f.root.children[i]
		if l.layer == nil || !l.layer.usesPopoverFocus() || l.isHidden() {
			continue
		}
		if t := f.layerTrigger(l.layer); t != nil && !f.contains(l, t) && isInFrame(l, t) && !createsCycle(l, t) {
			plan.reordered[l] = true
			hostOf[l] = t
			plan.afterNode[t] = append(plan.afterNode[t], l)
			markPath(l)
			markPath(t)
			continue
		}
		if p := f.parent(l); p != nil && p != f.root && !f.contains(l, p) && isInFrame(l, p) && !createsCycle(l, p) {
			plan.reordered[l] = true
			hostOf[l] = p
			plan.atSlot[p] = append(plan.atSlot[p], l)
			markPath(l)
			markPath(p)
		}
	}
	return plan
}

func (f *frame) eachFocusWithPopovers(n *node, interactive bool, filter rovingFilter, toolbarFocus map[string]string, plan *popoverFocusPlan, visited map[*node]bool, fn func(*node) bool) bool {
	// mustVisit preserves insertion points even through non-interactive
	// subtrees. Only a separately mounted layer starts a new hit/focus scope.
	interactive = interactive && !n.isHidden() && (n.layer == nil || !n.layer.passThrough)
	allowed := true
	switch filter.kind {
	case rovingRadio:
		allowed = n.role != RoleRadio || n.radioUngrouped() || n == filter.stop
	case rovingToolbar:
		allowed = n == filter.stop
	}
	if interactive && n.takesFocus() && (f.modal == nil || f.contains(f.modal, n)) && allowed && !fn(n) {
		return false
	}
	visitLayer := func(l *node) bool {
		if visited[l] {
			return true
		}
		visited[l] = true
		if l.sub&subFocus != 0 || plan.mustVisit[l] {
			return f.eachFocusWithPopovers(l, true, rovingFilter{}, toolbarFocus, plan, visited, fn)
		}
		return true
	}
	visitAfter := func(host *node) bool {
		for _, l := range plan.afterNode[host] {
			if !visitLayer(l) {
				return false
			}
		}
		return true
	}
	slots := plan.atSlot[n]
	if n.list != nil && n.list.grid != nil {
		for _, l := range slots {
			if !visitLayer(l) {
				return false
			}
		}
		return visitAfter(n)
	}
	if n.below&subFocus != 0 || plan.mustVisit[n] {
		if filter.kind != rovingToolbar {
			switch {
			case f.isActiveRovingActionGroup(n):
				filter = rovingFilter{kind: rovingToolbar, stop: f.rovingStop(n, toolbarFocus)}
			case n.role == RoleRadioGroup:
				filter = rovingFilter{kind: rovingRadio, stop: radioStop(n)}
			}
		}
		if n == f.root {
			for _, c := range n.children {
				if plan.reordered[c] {
					continue
				}
				if (c.sub&subFocus != 0 || plan.mustVisit[c]) && !f.eachFocusWithPopovers(c, interactive, filter, toolbarFocus, plan, visited, fn) {
					return false
				}
			}
			return true
		}
		for i, c := range n.children {
			for _, l := range slots {
				if l.layer.declareIndex == int32(i) {
					if !visitLayer(l) {
						return false
					}
				}
			}
			if (c.sub&subFocus != 0 || plan.mustVisit[c]) && !f.eachFocusWithPopovers(c, interactive, filter, toolbarFocus, plan, visited, fn) {
				return false
			}
		}
		for _, l := range slots {
			idx := int(l.layer.declareIndex)
			if idx < 0 || idx >= len(n.children) {
				if !visitLayer(l) {
					return false
				}
			}
		}
	}
	return visitAfter(n)
}

// eachFocusIn visits n's subtree; n.sub has subFocus. Inside a roving group
// only its Tab stop takes part; arrow keys navigate the rest (rovingArrow).
func (f *frame) eachFocusIn(n *node, filter rovingFilter, toolbarFocus map[string]string, fn func(*node) bool) bool {
	if f.isActiveRovingActionGroup(n) && filter.kind != rovingToolbar && (f.modal == nil || f.contains(f.modal, n)) {
		if stop := f.rovingStop(n, toolbarFocus); stop != nil {
			return fn(stop)
		}
		return true
	}
	allowed := true
	switch filter.kind {
	case rovingRadio:
		allowed = n.role != RoleRadio || n.radioUngrouped() || n == filter.stop
	case rovingToolbar:
		allowed = n == filter.stop
	}
	if n.takesFocus() && (f.modal == nil || f.contains(f.modal, n)) && allowed && !fn(n) {
		return false
	}
	if n.list != nil && n.list.grid != nil {
		return true // the grid is one stop; cell interaction traverses its own subtree
	}
	if n.below&subFocus != 0 {
		if n.role == RoleRadioGroup && filter.kind != rovingToolbar {
			filter = rovingFilter{kind: rovingRadio, stop: radioStop(n)}
		}
		for _, c := range n.children {
			if c.sub&subFocus != 0 && !f.eachFocusIn(c, filter, toolbarFocus, fn) {
				return false
			}
		}
	}
	return true
}

// focusOrder returns the tab order (see eachFocusWith).
func (f *frame) focusOrder() []*node {
	return f.focusOrderWith(nil)
}

func (f *frame) focusOrderWith(toolbarFocus map[string]string) []*node {
	var out []*node
	f.eachFocusWith(toolbarFocus, func(n *node) bool {
		out = append(out, n)
		return true
	})
	return out
}

// verifySummaries checks, in the verification mode, that every node of f has
// the summaries computed from scratch from its subtree.
func verifySummaries(f *frame) error {
	if f.root == nil {
		return nil
	}
	var err error
	var walk func(n *node)
	walk = func(n *node) {
		if err != nil {
			return
		}
		sub, below, ext := referenceSummary(n)
		if n.sub != sub|subDone || n.below != below || n.extent != ext {
			err = fmt.Errorf("ui: incremental verification: summary of %s: %08b below %08b %v, recomputed %08b below %08b %v",
				describeNode(n), n.sub, n.below, n.extent, sub|subDone, below, ext)
			return
		}
		if ink, order := referenceInkWithTextScale(n, f.scale, f.textScale); n.ink != ink || n.order != order {
			err = fmt.Errorf("ui: incremental verification: ink of %s: %v order %d, recomputed %v order %d",
				describeNode(n), n.ink, n.order, ink, order)
			return
		}
		if e := n.extent; !e.empty() && (e.x0 < n.ink.x0 || e.y0 < n.ink.y0 || e.x1 > n.ink.x1 || e.y1 > n.ink.y1) {
			err = fmt.Errorf("ui: incremental verification: hit extent of %s %v outside its ink %v", describeNode(n), e, n.ink)
			return
		}
		for _, c := range n.children {
			walk(c)
		}
	}
	walk(f.root)
	return err
}

// referenceSummary computes n's summaries by visiting its subtree: subScroll,
// subWatch and subMotion for any scroll container, geometry observer element
// and motion element, subLive and
// subUnsafe for nodes no hidden node above them (in the subtree) hides, and
// the rest for nodes on a path from n without hidden nodes or pass-through
// layers. below has the flags of the nodes other than n.
func referenceSummary(top *node) (sub, below subtreeFlags, ext hitExtent) {
	var visit func(n *node, shown, interactive bool) hitExtent
	visit = func(n *node, shown, interactive bool) hitExtent {
		var flags subtreeFlags
		var e hitExtent
		own := n.ownSub()
		flags |= own & (subScroll | subWatch | subMotion)
		if shown {
			flags |= own & (subLive | subUnsafe)
		}
		interactive = interactive && !n.isHidden() && (n.layer == nil || !n.layer.passThrough)
		if interactive {
			flags |= own & (subModal | subFocus)
			e.union(n.ownHitExtent())
		}
		if sub |= flags; n != top {
			below |= flags
		}
		var kids hitExtent
		for _, c := range n.children {
			kids.union(visit(c, shown && !n.isHidden(), interactive))
		}
		e.union(n.contentExtent(kids))
		return e
	}
	ext = visit(top, true, true)
	return sub, below, ext
}

// contentExtent maps the extent e of a plain scroll container n's children
// from its content space to its own and clips it to its viewport. It
// returns e for other nodes.
func (n *node) contentExtent(e hitExtent) hitExtent {
	if !n.plainScroller() || e.empty() {
		return e
	}
	d := n.scrollShift()
	e = hitExtent{e.x0 + d.X, e.y0 + d.Y, e.x1 + d.X, e.y1 + d.Y}
	if !e.bounded() {
		return e // a WebView's, clipped later (computeHostSpecs)
	}
	r := n.viewportClip()
	e = hitExtent{max(e.x0, r.X), max(e.y0, r.Y), min(e.x1, r.X+r.Width), min(e.y1, r.Y+r.Height)}
	if e.empty() {
		return hitExtent{}
	}
	return e
}

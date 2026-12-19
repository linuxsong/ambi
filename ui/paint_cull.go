package ui

import (
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// Paint culling (stage 3a of the retained node tree). A node's ink bounds
// where painting its subtree can add primitives under any clip; paint skips
// children whose ink misses the current clip, and finds the ones it can
// reach by binary search when the children's inks are ordered along an
// axis. Hit testing searches them the same way: hit extents lie inside ink.

// Bits of node.order.
const (
	orderNone uint8 = iota
	// orderY and orderX: the children's inks are nonempty and bounded,
	// and their low and high edges along the axis never decrease.
	orderY
	orderX
)

const (
	orderMask uint8 = 3
	// orderFree marks a subtree whose painting has effects beyond
	// primitives (WebView hosts).
	orderFree uint8 = 1 << 6
	// orderForced marks, while painting, the nodes on the path to a node
	// that is painted for its effects whatever its ink (see markForced).
	orderForced uint8 = 1 << 7
)

// orderMin is the fewest children worth a binary search.
const orderMin = 16

var inf = float32(math.Inf(1))

// noInk is the cull rectangle of an empty clip: it overlaps nothing.
var noInk = hitExtent{inf, inf, -inf, -inf}

// overlaps reports whether e and o intersect or touch: paint's tests are
// closed (addGlyphs) and its rounding is covered by ink's margin.
func (e hitExtent) overlaps(o hitExtent) bool {
	return e.x0 <= o.x1 && o.x0 <= e.x1 && e.y0 <= o.y1 && o.y0 <= e.y1
}

func (e hitExtent) bounded() bool {
	return e.x0 > -inf && e.y0 > -inf && e.x1 < inf && e.y1 < inf
}

// cover grows e to include o, even when either has no area.
func (e *hitExtent) cover(x0, y0, x1, y1 float32) {
	e.x0, e.y0, e.x1, e.y1 = min(e.x0, x0), min(e.y0, y0), max(e.x1, x1), max(e.y1, y1)
}

func (e *hitExtent) coverRect(r Rect) { e.cover(r.X, r.Y, r.X+r.Width, r.Y+r.Height) }

// subtreeInk computes n's ink and order bits from its children's: kids is
// the union of their inks and free whether one is free. A clipping node's
// children paint inside its padding box, which its own ink covers. The
// children's inks and order are in n's coordinates, before its effects.
// Effects move paint but not hits (ADR-023 §2.1), so the ink covers the
// subtree both before and after them: hit testing searches it too. cs, if
// not nil, is n's children summary, which holds their order.
func (n *node) subtreeInk(kids hitExtent, free bool, scale, textScale float32, cs *childSummary) (hitExtent, uint8) {
	if free || n.kind == kindWebView {
		return unboundedExtent, orderFree
	}
	if n.hasDynamicEffect() {
		// Unbounded inside this subtree without setting orderFree, so clipping
		// ancestors still contain it and siblings without dynamic effects stay
		// ordered under scrolling parents.
		return unboundedExtent, orderNone
	}
	ink := n.ownInkWithTextScale(scale, textScale)
	if n.style.overflowX == overflowVisible && n.style.overflowY == overflowVisible {
		ink.union(kids)
	}
	out := n.effectInk(ink)
	out.union(ink)
	if cs != nil {
		return out, cs.order
	}
	return out, childOrder(n.children)
}

// effectInk returns the bounding box of where n's ScaleEffect and
// RotationEffect paint ink, grown by a pixel for rounding. A subtree
// scaled to nothing keeps its ink: it paints nothing either way.
func (n *node) effectInk(ink hitExtent) hitExtent {
	k, r := n.style.effectTransform()
	if k == 1 && r == 0 || !(k > 0) || ink.empty() {
		return ink
	}
	o := effectPoint(n.bounds, &n.style)
	if r == 0 {
		return hitExtent{o.X + (ink.x0-o.X)*k - 1, o.Y + (ink.y0-o.Y)*k - 1, o.X + (ink.x1-o.X)*k + 1, o.Y + (ink.y1-o.Y)*k + 1}
	}
	if !ink.bounded() {
		return unboundedExtent
	}
	l := scene.Layer{Scale: k, Rotation: r, Origin: scene.Point{X: o.X, Y: o.Y}}
	e := hitExtent{inf, inf, -inf, -inf}
	for _, c := range [4]scene.Point{{X: ink.x0, Y: ink.y0}, {X: ink.x1, Y: ink.y0}, {X: ink.x0, Y: ink.y1}, {X: ink.x1, Y: ink.y1}} {
		p := l.Map(c)
		e.cover(p.X, p.Y, p.X, p.Y)
	}
	return hitExtent{e.x0 - 1, e.y0 - 1, e.x1 + 1, e.y1 + 1}
}

// ownInk bounds what n adds outside its own clip, grown by a pixel: its
// box, hit rectangles, shadow, spinner, and glyphs as far from the clip as
// addGlyphs and paintIcon still add them. Style lengths are scaled by the
// node's zoom, as paintNode does. A focus ring is not ink: the focused
// node is always painted (markForced), as is a fading focus ring.
func (n *node) ownInk(scale float32) hitExtent {
	return n.ownInkWithTextScale(scale, 1)
}

func (n *node) ownInkWithTextScale(scale, textScale float32) hitExtent {
	b, k := n.bounds, n.zoom
	e := hitExtent{b.X, b.Y, b.X + b.Width, b.Y + b.Height}
	for _, r := range n.hits {
		e.coverRect(r)
	}
	s := &n.style
	if s.set[1]&sShadow != 0 {
		coverBoxShadowInk(&e, b, k, scale, s.shadowValue())
	} else if elev := s.elevationValue(); elev != ElevationNone {
		coverBoxShadowInk(&e, b, k, scale, elevationLightShadow(elev))
		coverBoxShadowInk(&e, b, k, scale, elevationDarkShadow(elev))
	}
	if n.ind != nil && n.ind.spinner {
		o, size := n.paddingBox(), k*n.ind.size
		e.cover(o.X, o.Y, o.X+size, o.Y+size)
	}
	if n.decoration == decorationSwitchTrack {
		// The knob stays inside the track, but its shadow can extend below it.
		e.cover(b.X-k, b.Y-k, b.X+b.Width+k, b.Y+b.Height+2*k)
	}
	switch n.kind {
	case kindText:
		if n.para == nil && !n.isHidden() {
			return unboundedExtent
		}
		n.textInkWithScale(&e, scale, textScale)
	case kindCaptionIcon:
		// Custom title bars can be shorter than the symbol. Include its
		// centered square plus the physical pixel used for snapping.
		half := k*text.CaptionIconLogicalSize(text.Icon(n.icon))/2 + 1.5/scale
		x, y := b.X+b.Width/2, b.Y+b.Height/2
		e.cover(x-half, y-half, x+half, y+half)
	case kindIcon:
		cb, size := n.contentBox(), k*n.ts.size
		e.cover(cb.X-2, cb.Y-2, cb.X+cb.Width+2, cb.Y+cb.Height+2)
		x, y := cb.X+(cb.Width-size)/2, cb.Y+(cb.Height-size)/2
		e.cover(x-size, y-size, x+2*size, y+2*size)
	}
	return hitExtent{e.x0 - 1, e.y0 - 1, e.x1 + 1, e.y1 + 1}
}

// textInkWithScale covers the line boxes of a text node (selections) and the
// region in which addGlyphs adds its glyphs (within m of a glyph origin) and
// addTextLines its decorations, with the lines scaled by the node's zoom as
// paintText does.
func (n *node) textInkWithScale(e *hitExtent, scale, textScale float32) {
	p := n.para
	if p == nil {
		return
	}
	cb, k := n.contentBox(), n.zoom
	ox, oy := cb.X*scale, cb.Y*scale
	size := n.ts.size * scale * n.ts.effectiveScale(textScale)
	var boxPadY float32
	hasBoxes := false
	for i := range n.spans {
		if bx := n.spans[i].box(); bx.visible() {
			hasBoxes = true
			boxPadY = max(boxPadY, bx.padY)
		}
	}
	t := hitExtent{inf, inf, -inf, -inf}
	for i := range p.Lines {
		line := &p.Lines[i]
		lx := ox + lineOffset(n, cb.Width*scale, k*line.Width, line.RightToLeft)
		t.cover(lx, oy+k*line.Top(), lx+k*line.Width, oy+k*(line.Top()+line.Height))
		if hasBoxes {
			padY := k * boxPadY * scale
			t.cover(lx-1, oy+k*line.Top()-padY-1, lx+k*line.Width+1, oy+k*(line.Top()+line.Height)+padY+1)
		}
		if len(line.Glyphs) == 0 {
			continue
		}
		m := 2 * k * max(size, line.Ascent+line.Descent)
		baseline := oy + k*line.Baseline
		t.cover(lx+k*line.GlyphLeft-m, baseline-m, lx+k*line.GlyphRight+m, baseline+m)
	}
	if t.x0 <= t.x1 {
		e.cover(t.x0/scale, t.y0/scale, t.x1/scale, t.y1/scale)
	}
}

// childOrder reports whether kids' inks are ordered along an axis.
func childOrder(kids []*node) uint8 {
	if len(kids) < orderMin {
		return orderNone
	}
	y, x := true, true
	prev := kids[0].ink
	if prev.empty() || !prev.bounded() {
		return orderNone
	}
	for _, c := range kids[1:] {
		e := c.ink
		if e.empty() || !e.bounded() {
			return orderNone
		}
		y = y && e.y0 >= prev.y0 && e.y1 >= prev.y1
		x = x && e.x0 >= prev.x0 && e.x1 >= prev.x1
		if !y && !x {
			return orderNone
		}
		prev = e
	}
	if y {
		return orderY
	}
	return orderX
}

// searchInk returns the range of ordered kids whose inks can overlap r
// along the order's axis: before lo they end before r, from hi on they
// start after it.
func searchInk(kids []*node, order uint8, r hitExtent) (lo, hi int) {
	lo, hi = 0, len(kids)
	if order == orderY {
		for lo < hi {
			if m := int(uint(lo+hi) >> 1); kids[m].ink.y1 < r.y0 {
				lo = m + 1
			} else {
				hi = m
			}
		}
		hi = len(kids)
		for i := lo; i < hi; {
			if m := int(uint(i+hi) >> 1); kids[m].ink.y0 > r.y1 {
				hi = m
			} else {
				i = m + 1
			}
		}
		return lo, hi
	}
	for lo < hi {
		if m := int(uint(lo+hi) >> 1); kids[m].ink.x1 < r.x0 {
			lo = m + 1
		} else {
			hi = m
		}
	}
	hi = len(kids)
	for i := lo; i < hi; {
		if m := int(uint(i+hi) >> 1); kids[m].ink.x0 > r.x1 {
			hi = m
		} else {
			i = m + 1
		}
	}
	return lo, hi
}

// inkBefore and inkAfter place an ordered child outside the range that
// searchInk returns for r.
func inkBefore(c *node, order uint8, r hitExtent) bool {
	if order == orderY {
		return c.ink.y1 < r.y0
	}
	return c.ink.x1 < r.x0
}

func inkAfter(c *node, order uint8, r hitExtent) bool {
	if order == orderY {
		return c.ink.y0 > r.y1
	}
	return c.ink.x0 > r.x1
}

// cullRect is the current clip in logical coordinates of the current
// offset.
func (b *builder) cullRect(sc *scene.Scene) hitExtent {
	c := sc.CurrentClip()
	if c.Empty() {
		return noInk
	}
	// A shrinking ScaleEffect leaves the minimum shadow fringe fixed
	// in device pixels. Cover the extra reach in the inverse-mapped clip.
	if k := sc.Transform().Scale; k < 1 {
		c = c.Inset(-1.5 * minBoxShadowBlur * (1/k - 1))
	}
	s := b.scale
	return hitExtent{c.X / s, c.Y / s, (c.X + c.W) / s, (c.Y + c.H) / s}
}

// forcedEdge links a node painted whatever its ink to its parent.
type forcedEdge struct{ parent, child *node }

// markForced marks the paths to the nodes whose painting has effects
// beyond their primitives or is away from their ink: the focused node
// (field scrolling, caret and paragraph for editing, focus ring), the drag
// source (the drag preview copies its range), exit ghost anchors (ghosts
// paint after their children) and motion elements painted away from their
// layout (their ink is where layout put them; lifted ones are painted
// last). unmarkForced clears the marks after painting.
func (b *builder) markForced() {
	f, w := b.f, b.w
	b.forced = b.forcedBuf[:0]
	if w.focus != "" {
		b.force(f.byID.get(w.focus))
	}
	if old := f.focusRings.fading; old != nil {
		b.force(f.byID.get(old.rings.focus))
		b.force(f.byID.get(old.rings.cursor))
	}
	if d := w.interact.dnd; d != nil && d.active && !d.external {
		b.force(f.byID.get(d.src))
	}
	for key := range b.ghosts {
		if key != "" {
			b.force(f.byID.get(key))
		}
	}
	if len(f.motion) != 0 {
		for _, n := range b.motion {
			if fx, ok := f.motion[n]; ok && fx.moves() {
				b.force(n)
			}
		}
		// Exit-only returns are sampled separately from the motion index.
		if f.exiting != nil {
			for id := range f.exiting.returning {
				n := f.byID.get(id)
				if fx, ok := f.motion[n]; ok && fx.moves() {
					b.force(n)
				}
			}
		}
	}
}

func (b *builder) force(n *node) {
	for n != nil && n.order&orderForced == 0 {
		n.order |= orderForced
		p := b.f.spaceParent(n)
		if p == nil && n != b.f.root {
			// Layer roots paint under the window, not under their anchors.
			p = b.f.root
		}
		b.forced = append(b.forced, forcedEdge{p, n})
		n = p
	}
}

func (b *builder) unmarkForced() {
	for _, e := range b.forced {
		e.child.order &^= orderForced
	}
	clear(b.forced)
	b.forced = b.forced[:0]
}

// paintChildren paints the children of n whose ink overlaps the clip, and
// the forced ones, in order.
func (b *builder) paintChildren(sc *scene.Scene, n *node, opacity float32) {
	if pin := b.f.activeTablePinFor(n); pin != nil {
		b.paintPinnedChildren(sc, n, pin, opacity, b.uncull || n.order&orderForced != 0)
		return
	}
	if b.uncull || n.order&orderForced != 0 {
		b.paintChildrenSlow(sc, n, opacity)
		return
	}
	// No child is forced: n is not on a forced path.
	kids := n.children
	clip := b.cullRect(sc)
	lo, hi := 0, len(kids)
	if order := n.order & orderMask; order != orderNone {
		lo, hi = searchInk(kids, order, clip)
	}
	for _, c := range kids[lo:hi] {
		if clip.overlaps(c.ink) {
			b.paintNode(sc, c, opacity)
			if b.styleEffectRestart {
				return
			}
		}
	}
	if b.w.verifyIncremental {
		b.checkCulled(sc, n, lo, hi, clip, opacity, nil, false)
	}
}

// paintPopupStack paints each closing popup just above its closest surviving
// owner layer, or above the main content when that stack has closed. Other
// active overlays, including replacements, keep their normal paint order.
func (b *builder) paintPopupStack(sc *scene.Scene, win *node, opacity float32) bool {
	var layers map[*node][]*exitGhost
	for _, g := range b.ghosts[""] {
		if !g.popup {
			continue
		}
		var owner *node
		for _, id := range g.owners {
			if n := b.f.byID.get(id); n != nil && !n.isHidden() {
				if root := b.f.layerRoot(n); root != nil && !root.isHidden() {
					owner = root
					break
				}
			}
		}
		if layers == nil {
			layers = make(map[*node][]*exitGhost)
		}
		layers[owner] = append(layers[owner], g)
	}
	if len(layers) == 0 {
		return false
	}
	clip := b.cullRect(sc)
	check := b.w.verifyIncremental && !b.uncull
	var painted []*node
	kids := win.children
	if len(kids) != 0 && kids[0].layer == nil {
		main := kids[0]
		if b.uncull || main.order&orderForced != 0 || clip.overlaps(main.ink) {
			painted = b.paintChecked(sc, main, opacity, check, painted)
			if b.styleEffectRestart {
				return true
			}
		}
		kids = kids[1:]
	}
	border := slices.IndexFunc(kids, func(c *node) bool { return c.decoration == decorationWindowBorder })
	if border < 0 {
		b.paintExitGhosts(sc, layers[nil], Point{}, true)
	}
	for i, c := range kids {
		if b.uncull || c.order&orderForced != 0 || clip.overlaps(c.ink) {
			painted = b.paintChecked(sc, c, opacity, check, painted)
			if b.styleEffectRestart {
				return true
			}
		}
		if i == border {
			// Popups fading out over the main content or a modal still
			// paint above the window border.
			b.paintExitGhosts(sc, layers[nil], Point{}, true)
			for _, below := range kids[:border] {
				b.paintExitGhosts(sc, layers[below], Point{}, true)
			}
		} else if i > border {
			b.paintExitGhosts(sc, layers[c], Point{}, true)
		}
	}
	if check {
		b.checkCulled(sc, win, 0, len(win.children), clip, opacity, painted, true)
	}
	return true
}

// paintChildrenSlow is paintChildren without culling or on a forced path.
func (b *builder) paintChildrenSlow(sc *scene.Scene, n *node, opacity float32) {
	if pin := b.f.activeTablePinFor(n); pin != nil {
		b.paintPinnedChildren(sc, n, pin, opacity, true)
		return
	}
	kids := n.children
	if b.uncull {
		for _, c := range kids {
			b.paintNode(sc, c, opacity)
		}
		return
	}
	clip := b.cullRect(sc)
	order := n.order & orderMask
	lo, hi := 0, len(kids)
	if order != orderNone {
		lo, hi = searchInk(kids, order, clip)
	}
	var painted []*node // verification only
	check := b.w.verifyIncremental
	if order == orderNone {
		for _, c := range kids {
			if c.order&orderForced != 0 || clip.overlaps(c.ink) {
				painted = b.paintChecked(sc, c, opacity, check, painted)
				if b.styleEffectRestart {
					return
				}
			}
		}
	} else {
		painted = b.paintForcedChildren(sc, n, order, lo, hi, clip, opacity, check)
	}
	if check && !b.styleEffectRestart {
		b.checkCulled(sc, n, lo, hi, clip, opacity, painted, true)
	}
}

// paintForcedChildren paints ordered children of a node on a forced path:
// forced children outside the searched range go before or after it.
func (b *builder) paintForcedChildren(sc *scene.Scene, n *node, order uint8, lo, hi int, clip hitExtent, opacity float32, check bool) []*node {
	var before, after *node
	outside := 0
	for _, e := range b.forced {
		if e.parent != n {
			continue
		}
		switch c := e.child; {
		case inkBefore(c, order, clip):
			before = c
			outside++
		case inkAfter(c, order, clip):
			after = c
			outside++
		}
	}
	kids := n.children
	if outside > 1 {
		lo, hi = 0, len(kids) // their order is their index order
		before, after = nil, nil
	}
	var painted []*node
	if before != nil {
		painted = b.paintChecked(sc, before, opacity, check, painted)
		if b.styleEffectRestart {
			return painted
		}
	}
	for _, c := range kids[lo:hi] {
		if c.order&orderForced != 0 || clip.overlaps(c.ink) {
			painted = b.paintChecked(sc, c, opacity, check, painted)
			if b.styleEffectRestart {
				return painted
			}
		}
	}
	if after != nil {
		painted = b.paintChecked(sc, after, opacity, check, painted)
	}
	return painted
}

func (b *builder) paintChecked(sc *scene.Scene, c *node, opacity float32, check bool, painted []*node) []*node {
	if check {
		painted = append(painted, c)
	}
	b.paintNode(sc, c, opacity)
	return painted
}

// checkCulled verifies, in the verification mode, that n's children were
// painted in order exactly when forced or reachable (when listed: painted
// lists them), and that painting each skipped child without culling adds
// nothing to the scene.
func (b *builder) checkCulled(sc *scene.Scene, n *node, lo, hi int, clip hitExtent, opacity float32, painted []*node, listed bool) {
	if pin := b.f.activeTablePinFor(n); pin != nil {
		b.checkPinnedCulled(sc, n, pin, opacity, painted, listed)
		return
	}
	j := 0
	for i, c := range n.children {
		if c.order&orderForced != 0 || clip.overlaps(c.ink) {
			if c.order&orderForced == 0 && (i < lo || i >= hi) {
				b.errorf("incremental verification: paint of %s: reachable child %d outside search range", describeNode(n), i)
				return
			}
			if listed && (j >= len(painted) || painted[j] != c) {
				b.errorf("incremental verification: paint of %s: child %d skipped or out of order", describeNode(n), i)
				return
			}
			j++
			continue
		}
		m := sc.Mark()
		b.verifyCulledChild(sc, c, opacity)
		if sc.Drawn(m.Pos()) {
			b.errorf("incremental verification: paint of %s: culled child %d (%s) paints", describeNode(n), i, describeNode(c))
		}
		sc.Rewind(m)
	}
	if listed && j != len(painted) {
		b.errorf("incremental verification: paint of %s: %d children painted, %d expected", describeNode(n), len(painted), j)
	}
}

// referenceInkWithTextScale recomputes n's ink and order bits from its subtree.
func referenceInkWithTextScale(n *node, scale, textScale float32) (hitExtent, uint8) {
	if n.isHidden() {
		return hitExtent{}, orderNone
	}
	var kids hitExtent
	free := false
	for _, c := range n.children {
		ink, order := referenceInkWithTextScale(c, scale, textScale)
		kids.union(ink)
		free = free || order&orderFree != 0
	}
	return n.subtreeInk(kids, free, scale, textScale, nil)
}

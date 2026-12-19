package ui

import (
	"github.com/linuxsong/ambi/internal/scene"
)

// tablePinMinCenterWidth is the minimum logical width kept for the scrollable
// middle band before pinned columns automatically suspend on narrow viewports.
const tablePinMinCenterWidth float32 = 80

// tablePinEdgeShadowWidth controls the width of the soft gradient shadow drawn
// on the scrolling side of a pinned column boundary.
const tablePinEdgeShadowWidth float32 = 6

// tablePinPass identifies one traversal pass over a table header or row's
// children partitioned as [start..., center..., end...].
type tablePinPass uint8

const (
	tablePinPassCenter tablePinPass = iota
	tablePinPassStart
	tablePinPassEnd
)

// tablePinLayout holds per-frame placement, clipping, and edge-indicator state
// for tables with at least one pinned column. One immutable layout is shared by
// the header row and all visible body row containers of a table in a frame.
type tablePinLayout struct {
	table         *node
	startCount    int
	endCount      int
	startW        float32
	endW          float32
	scrollX       float32
	scrollMinX    float32
	scrollMaxX    float32
	vpW           float32
	rtl           bool
	suspended     bool
	hasOverflow   bool
	showStartEdge bool
	showEndEdge   bool
	dxStart       float32
	dxEnd         float32
	centerClip    Rect // in the owning table's content space
}

type tablePinContext struct {
	table  *node
	header *node
	rows   *node
	pin    *tablePinLayout
}

func (p *tablePinLayout) equalValues(q *tablePinLayout) bool {
	if p == nil || q == nil {
		return p == q
	}
	return p.startCount == q.startCount &&
		p.endCount == q.endCount &&
		p.startW == q.startW &&
		p.endW == q.endW &&
		p.scrollX == q.scrollX &&
		p.scrollMinX == q.scrollMinX &&
		p.scrollMaxX == q.scrollMaxX &&
		p.vpW == q.vpW &&
		p.rtl == q.rtl &&
		p.suspended == q.suspended &&
		p.hasOverflow == q.hasOverflow &&
		p.showStartEdge == q.showStartEdge &&
		p.showEndEdge == q.showEndEdge &&
		p.dxStart == q.dxStart &&
		p.dxEnd == q.dxEnd &&
		p.centerClip == q.centerClip
}

// passRange returns the [lo, hi) child index slice belonging to pass.
func (p *tablePinLayout) passRange(childCount int, pass tablePinPass) (lo, hi int) {
	start := min(p.startCount, childCount)
	end := min(p.endCount, childCount-start)
	centerEnd := childCount - end
	switch pass {
	case tablePinPassCenter:
		return start, centerEnd
	case tablePinPassStart:
		return 0, start
	case tablePinPassEnd:
		return centerEnd, childCount
	default:
		return 0, 0
	}
}

// visitPasses walks the pinned partitions in paint order (center, start, end)
// or reverse hit-test order (end, start, center) using one shared partition.
func (p *tablePinLayout) visitPasses(childCount int, reverse bool, fn func(pass tablePinPass, lo, hi int) bool) {
	order := [3]tablePinPass{tablePinPassCenter, tablePinPassStart, tablePinPassEnd}
	if reverse {
		order = [3]tablePinPass{tablePinPassEnd, tablePinPassStart, tablePinPassCenter}
	}
	for _, pass := range order {
		lo, hi := p.passRange(childCount, pass)
		if lo >= hi {
			continue
		}
		if !fn(pass, lo, hi) {
			return
		}
	}
}

func (p *tablePinLayout) active() bool {
	return p != nil && !p.suspended && p.hasOverflow
}

func (n *node) stickyPinMode() ColumnPin {
	if n == nil || n.attrs == nil {
		return ColumnPinNone
	}
	return ColumnPin(n.attrs.stickyPin)
}

func tableStructureNodes(n *node) (header, rows *node, ok bool) {
	if n == nil || len(n.children) != 1 {
		return nil, nil, false
	}
	inner := n.children[0]
	if len(inner.children) < 3 {
		return nil, nil, false
	}
	rows = inner.children[2]
	if rows.list == nil || !rows.list.tableRows {
		return nil, nil, false
	}
	header = inner.children[0]
	if len(header.children) == 0 {
		return nil, nil, false
	}
	if header.children[0].stickyPinMode() == ColumnPinNone &&
		header.children[len(header.children)-1].stickyPinMode() == ColumnPinNone {
		return nil, nil, false
	}
	return header, rows, true
}

func (b *builder) enterTablePinContext(n *node) *tablePinContext {
	saved := b.activeTablePin
	if !n.plainScroller() || n.isHidden() {
		return saved
	}
	header, rows, ok := tableStructureNodes(n)
	if !ok {
		return saved
	}
	pin := b.computeTablePinLayout(n, header)
	if pin == nil {
		return saved
	}
	b.activeTablePin = &tablePinContext{table: n, header: header, rows: rows, pin: pin}
	return saved
}

func (b *builder) computeTablePinLayout(table, header *node) *tablePinLayout {
	kids := header.children
	startCount, endCount := 0, 0
	for startCount < len(kids) && kids[startCount].stickyPinMode() == ColumnPinStart {
		startCount++
	}
	for endCount < len(kids)-startCount && kids[len(kids)-1-endCount].stickyPinMode() == ColumnPinEnd {
		endCount++
	}
	if startCount == 0 && endCount == 0 {
		return nil
	}
	var startW, endW float32
	for i := range startCount {
		startW += b.tree.Layout(kids[i].lid).Size.Width
	}
	for i := len(kids) - endCount; i < len(kids); i++ {
		endW += b.tree.Layout(kids[i].lid).Size.Width
	}
	pb := table.paddingBox()
	k := table.zoom
	vpW := pb.Width / k
	rtl := header.ts.layoutDirection == LayoutDirectionRightToLeft
	sx, minSX, maxSX := table.scroll.X, table.scrollMin.X, table.scrollMax.X
	hasOverflow := maxSX-minSX > 0.001
	suspended := startW+endW+tablePinMinCenterWidth > vpW
	pin := &tablePinLayout{
		table:       table,
		startCount:  startCount,
		endCount:    endCount,
		startW:      startW,
		endW:        endW,
		scrollX:     sx,
		scrollMinX:  minSX,
		scrollMaxX:  maxSX,
		vpW:         vpW,
		rtl:         rtl,
		suspended:   suspended,
		hasOverflow: hasOverflow,
	}
	if suspended || !hasOverflow {
		return pin
	}
	leftInset, rightInset := startW*k, endW*k
	if rtl {
		leftInset, rightInset = endW*k, startW*k
		pin.dxStart = (sx - maxSX) * k
		pin.dxEnd = (sx - minSX) * k
		pin.showStartEdge = startCount > 0 && sx < maxSX-0.01
		pin.showEndEdge = endCount > 0 && sx > minSX+0.01
	} else {
		pin.dxStart = (sx - minSX) * k
		pin.dxEnd = -(maxSX - sx) * k
		pin.showStartEdge = startCount > 0 && sx > minSX+0.01
		pin.showEndEdge = endCount > 0 && sx < maxSX-0.01
	}
	left := pb.X + leftInset
	right := pb.X + pb.Width - rightInset
	pin.centerClip = Rect{X: left + sx*k, Y: pb.Y, Width: max(0, right-left), Height: pb.Height}
	return pin
}

func (c *tablePinContext) matchesRowContainer(f *frame, n *node) bool {
	if n == c.header {
		return true
	}
	row := f.parent(n)
	if row == nil || row.role != RoleRow {
		return false
	}
	content := f.parent(row)
	return content != nil && f.parent(content) == c.rows
}

func intersectRectX(r Rect, x0, x1 float32) Rect {
	l := max(r.X, x0)
	hi := min(r.X+r.Width, x1)
	if hi <= l || r.Height <= 0 {
		return Rect{}
	}
	return Rect{X: l, Y: r.Y, Width: hi - l, Height: r.Height}
}

func (b *builder) placeTablePinRow(n *node, co Point, cz float32, childClip Rect, collapsed bool) bool {
	ctx := b.activeTablePin
	if ctx == nil || !ctx.matchesRowContainer(b.f, n) {
		return false
	}
	if b.f.tablePins == nil {
		b.f.tablePins = make(map[*nodeBuild]*tablePinLayout)
	}
	b.f.tablePins[n.nodeBuild] = ctx.pin
	// Clear active context before placing cells so nested containers or tables stay isolated.
	b.activeTablePin = nil
	defer func() { b.activeTablePin = ctx }()
	pin := ctx.pin
	if !pin.active() {
		b.placeChildren(n, co, cz, childClip, collapsed)
		return true
	}
	centerClip := intersectRectX(childClip, pin.centerClip.X, pin.centerClip.X+pin.centerClip.Width)
	pin.visitPasses(len(n.children), false, func(pass tablePinPass, lo, hi int) bool {
		origin, clip := co, childClip
		switch pass {
		case tablePinPassCenter:
			clip = centerClip
		case tablePinPassStart:
			origin.X += pin.dxStart
		case tablePinPassEnd:
			origin.X += pin.dxEnd
		}
		for i := lo; i < hi; i++ {
			b.placeChildAt(n, i, origin, cz, clip, collapsed)
		}
		return true
	})
	return true
}

func (b *builder) placeChildren(n *node, co Point, cz float32, childClip Rect, collapsed bool) {
	for i := range n.children {
		b.placeChildAt(n, i, co, cz, childClip, collapsed)
	}
}

func (b *builder) placeChildAt(parent *node, i int, co Point, cz float32, childClip Rect, collapsed bool) {
	c := parent.children[i]
	if c.born != b.w.passSeq {
		b.placeShared(parent, i, co, cz, childClip, collapsed)
		return
	}
	b.placeNode(c, co, cz, childClip, collapsed)
}

func (f *frame) activeTablePinFor(n *node) *tablePinLayout {
	if f == nil || f.tablePins == nil || n == nil {
		return nil
	}
	pin := f.tablePins[n.nodeBuild]
	if !pin.active() {
		return nil
	}
	return pin
}

func (f *frame) hasPinnedTable(n *node) bool {
	if f == nil || f.tablePins == nil || n == nil {
		return false
	}
	header, _, ok := tableStructureNodes(n)
	if !ok {
		return false
	}
	_, exists := f.tablePins[header.nodeBuild]
	return exists
}

// tablePinRevealInsets returns the physical left and right logical widths
// occupied by active pinned columns on table, and reports skipX when target
// itself lies inside a pinned column (so horizontal scrolling is unnecessary).
func (f *frame) tablePinRevealInsets(table, target *node) (leftInset, rightInset float32, skipX bool) {
	if f == nil || f.tablePins == nil || table == nil {
		return 0, 0, false
	}
	header, _, ok := tableStructureNodes(table)
	if !ok {
		return 0, 0, false
	}
	pin := f.activeTablePinFor(header)
	if pin == nil {
		return 0, 0, false
	}
	for c := target; c != nil && c != table; c = f.parent(c) {
		if c.stickyPinMode() != ColumnPinNone {
			return 0, 0, true
		}
	}
	if pin.rtl {
		return pin.endW, pin.startW, false
	}
	return pin.startW, pin.endW, false
}

func (b *builder) effectiveNodeBg(n *node) Color {
	if n == nil {
		return Transparent
	}
	s := &n.style
	if b.f.paintOverrides != nil {
		if override, ok := b.f.paintOverrides[n]; ok {
			s = &override
		}
	}
	if s.set[0]&(sBg|sDefaultBg) == 0 {
		return Transparent
	}
	return s.bg
}

// resolvePinnedRowBg computes the opaque fallback background for pinned cells
// matching the effective row backdrop (table bg + row selection/hover/bg, or
// header bg over table bg, anchored on opaque th.Surface).
func (b *builder) resolvePinnedRowBg(n *node, pin *tablePinLayout) Color {
	th := b.f.effectiveTheme(pin.table, b.th)
	base := th.Surface
	if base.A < 1 {
		base = blendColorOver(base, th.Background)
	}
	base.A = 1
	if tb := b.effectiveNodeBg(pin.table); tb.A > 0 {
		base = blendColorOver(tb, base)
	}
	if row := b.f.parent(n); row != nil && row.role == RoleRow {
		if rb := b.effectiveNodeBg(row); rb.A > 0 {
			base = blendColorOver(rb, base)
		}
		if eb := b.effectiveNodeBg(n); eb.A > 0 {
			base = blendColorOver(eb, base)
		}
	} else if hb := b.effectiveNodeBg(n); hb.A > 0 {
		base = blendColorOver(hb, base)
	}
	base.A = 1
	return base
}

func (b *builder) paintPinnedCellBackdrop(sc *scene.Scene, c *node, base Color, opacity float32) {
	if c.isHidden() || opacity <= 0 || base.A <= 0 {
		return
	}
	if c.fading && c.fade <= 0 {
		return
	}
	if c.style.set[0]&sOpacity != 0 && c.style.opacity <= 0 {
		return
	}
	if b.effectiveNodeBg(c).A >= 1 {
		return
	}
	sc.AddQuad(scene.Quad{
		Bounds: b.phys(c.bounds),
		Fill:   toSceneColor(base, opacity),
		Radii:  scaleStyleRadii(c.style.radii, b.scale*c.zoom),
	})
}

func (b *builder) paintPinnedEdgeDecorations(sc *scene.Scene, n *node, pin *tablePinLayout, opacity float32) {
	if (!pin.showStartEdge && !pin.showEndEdge) || opacity <= 0 || b.styleEffectRestart {
		return
	}
	rowBox := Rect{X: pin.centerClip.X, Y: n.bounds.Y, Width: pin.centerClip.Width, Height: n.bounds.Height}
	if !b.cullRect(sc).overlaps(hitExtent{rowBox.X, rowBox.Y, rowBox.X + rowBox.Width, rowBox.Y + rowBox.Height}) {
		return
	}
	th := b.f.effectiveTheme(pin.table, b.th)
	k := pin.table.zoom
	leftEdge, rightEdge := pin.centerClip.X, pin.centerClip.X+pin.centerClip.Width
	if pin.showStartEdge {
		edgeX, towardRight := leftEdge, true
		if pin.rtl {
			edgeX, towardRight = rightEdge, false
		}
		b.paintPinnedEdge(sc, edgeX, n.bounds.Y, n.bounds.Height, k, towardRight, th.Border, opacity)
	}
	if pin.showEndEdge {
		edgeX, towardRight := rightEdge, false
		if pin.rtl {
			edgeX, towardRight = leftEdge, true
		}
		b.paintPinnedEdge(sc, edgeX, n.bounds.Y, n.bounds.Height, k, towardRight, th.Border, opacity)
	}
}

func (b *builder) paintPinnedEdge(sc *scene.Scene, edgeX, y, h, k float32, towardRight bool, border Color, opacity float32) {
	lineX := edgeX
	if towardRight {
		lineX = edgeX - k
	}
	sc.AddQuad(scene.Quad{
		Bounds: b.phys(Rect{X: lineX, Y: y, Width: k, Height: h}),
		Fill:   toSceneColor(border, opacity),
	})
	alphas := [4]float32{0.10, 0.06, 0.03, 0.015}
	step := (tablePinEdgeShadowWidth / float32(len(alphas))) * k
	for i, a := range alphas {
		sx := edgeX - float32(i+1)*step
		if towardRight {
			sx = edgeX + float32(i)*step
		}
		sc.AddQuad(scene.Quad{
			Bounds: b.phys(Rect{X: sx, Y: y, Width: step, Height: h}),
			Fill:   scene.Color{A: a * opacity},
		})
	}
}

func (b *builder) paintPinnedChildren(sc *scene.Scene, n *node, pin *tablePinLayout, opacity float32, slow bool) {
	kids := n.children
	outerClip := b.cullRect(sc)
	check := slow && b.w.verifyIncremental
	var painted []*node
	var baseBg Color
	baseReady := false
	pin.visitPasses(len(kids), false, func(pass tablePinPass, lo, hi int) bool {
		passClip := outerClip
		pushed := false
		if pass == tablePinPassCenter {
			sc.PushClip(b.phys(pin.centerClip))
			pushed = true
			passClip = b.cullRect(sc)
		}
		for _, c := range kids[lo:hi] {
			if !b.uncull && !(slow && c.order&orderForced != 0) && !passClip.overlaps(c.ink) {
				continue
			}
			if pass != tablePinPassCenter && !b.uncull {
				if !baseReady {
					baseBg = b.resolvePinnedRowBg(n, pin)
					baseReady = true
				}
				b.paintPinnedCellBackdrop(sc, c, baseBg, opacity)
			}
			painted = b.paintChecked(sc, c, opacity, check, painted)
			if b.styleEffectRestart {
				if pushed {
					sc.PopClip()
				}
				return false
			}
		}
		if pushed {
			sc.PopClip()
		}
		return true
	})
	if b.styleEffectRestart {
		return
	}
	b.paintPinnedEdgeDecorations(sc, n, pin, opacity)
	if !b.uncull && b.w.verifyIncremental {
		b.checkPinnedCulled(sc, n, pin, opacity, painted, slow)
	}
}

func (b *builder) checkPinnedCulled(sc *scene.Scene, n *node, pin *tablePinLayout, opacity float32, painted []*node, listed bool) {
	kids := n.children
	outerClip := b.cullRect(sc)
	j := 0
	var mismatch bool
	pin.visitPasses(len(kids), false, func(pass tablePinPass, lo, hi int) bool {
		passClip := outerClip
		if pass == tablePinPassCenter {
			passClip = intersectClipExtent(outerClip, pin.centerClip)
		}
		for i := lo; i < hi; i++ {
			c := kids[i]
			if c.order&orderForced != 0 || passClip.overlaps(c.ink) {
				if listed && (j >= len(painted) || painted[j] != c) {
					b.errorf("incremental verification: paint of %s: child %d skipped or out of order", describeNode(n), i)
					mismatch = true
					return false
				}
				j++
				continue
			}
			m := sc.Mark()
			if pass == tablePinPassCenter {
				sc.PushClip(b.phys(pin.centerClip))
			}
			b.verifyCulledChild(sc, c, opacity)
			if pass == tablePinPassCenter {
				sc.PopClip()
			}
			if sc.Drawn(m.Pos()) {
				b.errorf("incremental verification: paint of %s: culled child %d (%s) paints", describeNode(n), i, describeNode(c))
			}
			sc.Rewind(m)
		}
		return true
	})
	if !mismatch && listed && j != len(painted) {
		b.errorf("incremental verification: paint of %s: %d children painted, %d expected", describeNode(n), len(painted), j)
	}
}

func intersectClipExtent(outer hitExtent, r Rect) hitExtent {
	if r.Empty() || outer.empty() {
		return noInk
	}
	e := hitExtent{
		x0: max(outer.x0, r.X),
		y0: max(outer.y0, r.Y),
		x1: min(outer.x1, r.X+r.Width),
		y1: min(outer.y1, r.Y+r.Height),
	}
	if e.x0 > e.x1 || e.y0 > e.y1 {
		return noInk
	}
	return e
}

func hitPinnedChildren(n *node, pin *tablePinLayout, q Point, tablePins map[*nodeBuild]*tablePinLayout, timer metricsHitTimer) *node {
	var hit *node
	pin.visitPasses(len(n.children), true, func(pass tablePinPass, lo, hi int) bool {
		if pass == tablePinPassCenter && !pin.centerClip.Contains(q) {
			return true
		}
		for i := hi - 1; i >= lo; i-- {
			if h := hitInWithPins(n.children[i], q, tablePins, timer); h != nil {
				hit = h
				return false
			}
		}
		return true
	})
	return hit
}

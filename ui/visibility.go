package ui

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// EdgeMargins holds per-edge expansion (positive) or contraction (negative)
// distances in logical pixels. Unlike non-negative padding or inset types,
// positive values expand outward from the effective viewport clip rectangles,
// matching Web IntersectionObserver rootMargin semantics.
type EdgeMargins struct {
	Top, Right, Bottom, Left float32
}

// UniformMargins returns an EdgeMargins with all four edges set to v.
func UniformMargins(v float32) EdgeMargins {
	return EdgeMargins{Top: v, Right: v, Bottom: v, Left: v}
}

// VisibilityOptions configures when OnVisibilityChange fires.
type VisibilityOptions struct {
	// Threshold is the minimum visible area ratio in [0, 1] required for
	// Visible to become true. Zero triggers as soon as any positive area
	// intersects the expanded viewport (or when a zero-area sentinel touches
	// it, edges inclusive). Values outside [0, 1] or NaN report a build error.
	Threshold float32

	// Margin expands (positive) or shrinks (negative) each side of the
	// effective viewport clip rectangles (window and scroll containers)
	// independently in logical pixels, useful for directional preloading
	// (for example EdgeMargins{Bottom: 400}). Non-scrolling OverflowHidden
	// clips are not expanded or shrunk by Margin. All four edges must be finite.
	Margin EdgeMargins
}

// VisibilityInfo reports an element's intersection with its visible viewport
// at the moment of notification (initial observation, Visible flip, or unmount
// cleanup). Ratio is a snapshot at that notification and is not streamed
// continuously on every scroll frame.
type VisibilityInfo struct {
	Visible bool
	Ratio   float32 // in [0, 1]
}

// OnVisibilityChange registers a callback invoked asynchronously after frame
// commit when the element's visibility state is first observed, flips between
// visible and hidden, or when an element that was previously visible unmounts,
// removes its observer, or changes owning view or slot (window close stays
// silent). Multiple observers notified or unmounted in the same frame fire in
// document order.
//
// Passing a nil fn clears the visibility observer without disturbing
// OnSizeChange on the same element. The element requires an explicit ID.
//
// Visibility is derived from layout bounds, scroll offsets, ancestor/window
// clips (separating viewport clips from non-scrolling clips), pinned table
// column clips, ContentTransform, and Hidden/collapsed state. Opacity(0) and
// pure repaint frames are excluded.
func (d *DivElement) OnVisibilityChange(opts VisibilityOptions, fn func(cx *Cx, info VisibilityInfo)) *DivElement {
	if fn == nil {
		if d.observer != nil {
			d.observer.vis = nil
			if d.observer.size == nil {
				d.observer = nil
			}
		}
		return d
	}
	if d.observer == nil {
		d.observer = &geometryObserver{}
	}
	d.observer.vis = &visibilityObserver{
		opts:   opts,
		report: fn,
	}
	return d
}

// geometryObserver shares the single cold pointer slot on DivElement and
// nodeBuild so adding visibility observation grows no hot struct.
type geometryObserver struct {
	size *sizeObserver
	vis  *visibilityObserver
}

func (o *geometryObserver) hasSize() bool { return o != nil && o.size != nil }
func (o *geometryObserver) hasVis() bool  { return o != nil && o.vis != nil }
func (o *geometryObserver) active() bool  { return o != nil && (o.size != nil || o.vis != nil) }

func visibilityOptsOf(n *node) VisibilityOptions {
	if n.observer.hasVis() {
		return n.observer.vis.opts
	}
	return VisibilityOptions{}
}

type visibilityObserver struct {
	opts   VisibilityOptions
	report func(*Cx, VisibilityInfo)
}

type visState struct {
	owner   View
	slot    *nodeSlot
	th      *Theme
	report  func(*Cx, VisibilityInfo)
	seenGen uint64
	order   uint32
	dir     LayoutDirection
	visible bool
}

type visRemoval struct {
	id    string
	order uint32
	st    *visState
}

type visWalkState struct {
	rootTheme  *Theme
	gen        uint64
	seen       int
	seq        uint32
	vpBuf      [8]Rect // inline stack storage for up to 8 nested scroll containers
	vpOverflow []Rect  // slow path when nesting depth exceeds len(vpBuf)
}

func (s *visWalkState) pushVP(idx int, vp Rect) int {
	if idx < len(s.vpBuf) {
		s.vpBuf[idx] = vp
		return idx + 1
	}
	// Slow path when nested scroll containers exceed inline stack capacity.
	oi := idx - len(s.vpBuf)
	if oi < len(s.vpOverflow) {
		s.vpOverflow[oi] = vp
	} else {
		s.vpOverflow = append(s.vpOverflow, vp)
	}
	return idx + 1
}

func (s *visWalkState) viewportAt(idx int) Rect {
	if idx < len(s.vpBuf) {
		return s.vpBuf[idx]
	}
	return s.vpOverflow[idx-len(s.vpBuf)]
}

type visWalkCtx struct {
	shift      Point
	staticClip Rect
	rootClip   Rect
	theme      *Theme
	vpStart    int
	vpEnd      int
	hidden     bool
}

func (o VisibilityOptions) validate() error {
	if math.IsNaN(float64(o.Threshold)) || o.Threshold < 0 || o.Threshold > 1 {
		return fmt.Errorf("threshold %g must be in [0, 1]", o.Threshold)
	}
	if !allFinite(o.Margin.Top, o.Margin.Right, o.Margin.Bottom, o.Margin.Left) {
		return fmt.Errorf("margin %+v edges must be finite", o.Margin)
	}
	return nil
}

// clipBounds stores rectangle edges in float64 so large finite EdgeMargins
// expansions cannot overflow float32 into -Inf/+Inf arithmetic.
type clipBounds struct {
	x0, y0, x1, y1 float64
}

func expandClip(r Rect, m EdgeMargins) (clipBounds, bool) {
	if r.Empty() {
		return clipBounds{}, false
	}
	x0 := float64(r.X) - float64(m.Left)
	y0 := float64(r.Y) - float64(m.Top)
	x1 := float64(r.X) + float64(r.Width) + float64(m.Right)
	y1 := float64(r.Y) + float64(r.Height) + float64(m.Bottom)
	if !(x1 > x0 && y1 > y0) {
		return clipBounds{}, false
	}
	return clipBounds{x0: x0, y0: y0, x1: x1, y1: y1}, true
}

func intersectExpandedViewports(rootClip Rect, s *visWalkState, vpStart, vpEnd int, m EdgeMargins) (clipBounds, bool) {
	eff, ok := expandClip(rootClip, m)
	if !ok {
		return clipBounds{}, false
	}
	for i := vpStart; i < vpEnd; i++ {
		vp := s.viewportAt(i)
		if vp.Empty() {
			return clipBounds{}, false
		}
		vx0, vy0 := float64(vp.X), float64(vp.Y)
		vx1, vy1 := vx0+float64(vp.Width), vy0+float64(vp.Height)
		if !(min(vx1, eff.x1) > max(vx0, eff.x0) && min(vy1, eff.y1) > max(vy0, eff.y0)) {
			return clipBounds{}, false
		}
		exp, ok := expandClip(vp, m)
		if !ok {
			return clipBounds{}, false
		}
		eff.x0 = max(eff.x0, exp.x0)
		eff.y0 = max(eff.y0, exp.y0)
		eff.x1 = min(eff.x1, exp.x1)
		eff.y1 = min(eff.y1, exp.y1)
		if !(eff.x1 > eff.x0 && eff.y1 > eff.y0) {
			return clipBounds{}, false
		}
	}
	return eff, true
}

func (n *node) clipsStatic() bool {
	return !n.scrollable && (n.style.overflowX != overflowVisible || n.style.overflowY != overflowVisible || n.kind == kindTextField)
}

func computeVisibility(elem, staticClip, rootClip Rect, viewports []Rect, opts VisibilityOptions) VisibilityInfo {
	var s visWalkState
	vpEnd := 0
	for _, vp := range viewports {
		vpEnd = s.pushVP(vpEnd, vp)
	}
	return computeVisibilityIn(elem, staticClip, rootClip, &s, 0, vpEnd, opts)
}

func computeVisibilityIn(elem, staticClip, rootClip Rect, s *visWalkState, vpStart, vpEnd int, opts VisibilityOptions) VisibilityInfo {
	if !allFinite(elem.X, elem.Y, elem.Width, elem.Height) || elem.Width < 0 || elem.Height < 0 {
		return VisibilityInfo{}
	}
	ex0, ey0 := float64(elem.X), float64(elem.Y)
	ex1, ey1 := ex0+float64(elem.Width), ey0+float64(elem.Height)
	degenerate := elem.Width == 0 || elem.Height == 0
	if degenerate && opts.Threshold != 0 {
		return VisibilityInfo{}
	}
	// Apply non-viewport static clips first; EdgeMargins never expands or shrinks them.
	if staticClip != contentClip {
		if staticClip.Empty() {
			return VisibilityInfo{}
		}
		ex0 = max(ex0, float64(staticClip.X))
		ey0 = max(ey0, float64(staticClip.Y))
		ex1 = min(ex1, float64(staticClip.X)+float64(staticClip.Width))
		ey1 = min(ey1, float64(staticClip.Y)+float64(staticClip.Height))
		if degenerate && (ex1 < ex0 || ey1 < ey0) {
			return VisibilityInfo{}
		}
		if !degenerate && !(ex1 > ex0 && ey1 > ey0) {
			return VisibilityInfo{}
		}
	}
	effVP, ok := intersectExpandedViewports(rootClip, s, vpStart, vpEnd, opts.Margin)
	if !ok {
		return VisibilityInfo{}
	}
	// Zero-area sentinel (e.g. Height(0) or Width(0)): avoid division by zero
	// and report Visible=true, Ratio=1 at Threshold==0 when touching effVP.
	if degenerate {
		if ex1 >= effVP.x0 && ex0 <= effVP.x1 && ey1 >= effVP.y0 && ey0 <= effVP.y1 {
			return VisibilityInfo{Visible: true, Ratio: 1}
		}
		return VisibilityInfo{}
	}
	ix0, iy0 := max(ex0, effVP.x0), max(ey0, effVP.y0)
	ix1, iy1 := min(ex1, effVP.x1), min(ey1, effVP.y1)
	if !(ix1 > ix0 && iy1 > iy0) {
		return VisibilityInfo{}
	}
	elemArea := float64(elem.Width) * float64(elem.Height)
	interArea := (ix1 - ix0) * (iy1 - iy0)
	if elemArea <= 0 || interArea <= 0 {
		return VisibilityInfo{}
	}
	ratio := float32(interArea / elemArea)
	if ratio > 1 {
		ratio = 1
	} else if ratio < 0 {
		ratio = 0
	}
	if opts.Threshold == 0 {
		return VisibilityInfo{Visible: true, Ratio: ratio}
	}
	if opts.Threshold == 1 {
		// Tolerate tiny floating-point rounding when zoomed/scrolled edges align.
		const eps = 1e-6
		if interArea >= elemArea*(1-eps) {
			return VisibilityInfo{Visible: true, Ratio: 1}
		}
		return VisibilityInfo{Visible: false, Ratio: ratio}
	}
	return VisibilityInfo{Visible: ratio >= opts.Threshold, Ratio: ratio}
}

// reconcileVisibility walks only subWatch subtrees after commit (never pure
// repaint frames) and enqueues initial observations, Visible flips, and unmount
// notifications onto postCommit. Steady-state scrolling without transitions
// allocates nothing (up to 8 nested scroll containers per stack frame).
func (w *windowRuntime) reconcileVisibility(f *frame) {
	if w.closed {
		w.visStates = nil
		return
	}
	if f == nil || f.root == nil || (f.root.sub&subWatch == 0 && len(w.visStates) == 0) {
		return
	}
	w.visGen++
	if w.visGen == 0 {
		w.visGen = 1
	}
	rootTheme := f.effectiveRootTheme(w.app.theme)
	s := visWalkState{rootTheme: rootTheme, gen: w.visGen}
	if f.root.sub&subWatch != 0 {
		ctx := visWalkCtx{
			staticClip: contentClip,
			rootClip:   f.root.clip,
			theme:      rootTheme,
		}
		w.visitVisibility(f, f.root, ctx, &s)
	}
	if s.seen < len(w.visStates) {
		w.sweepUnmountedVisibility(s.gen)
	}
}

func (w *windowRuntime) visitVisibility(f *frame, n *node, ctx visWalkCtx, s *visWalkState) {
	if n.windowSpace() {
		ctx = visWalkCtx{
			staticClip: contentClip,
			rootClip:   n.clip,
			theme:      f.effectiveTheme(n, s.rootTheme),
			vpStart:    ctx.vpEnd,
			vpEnd:      ctx.vpEnd,
		}
	} else if len(f.themeScopes) > 0 {
		if scoped := f.themeScopes[n.nodeBuild]; scoped != nil {
			ctx.theme = scoped
		}
	}
	ctx.hidden = ctx.hidden || n.isHidden()
	if n.observer.hasVis() {
		vis := n.observer.vis
		var info VisibilityInfo
		if !ctx.hidden {
			info = computeVisibilityIn(n.bounds.translate(ctx.shift), ctx.staticClip, ctx.rootClip, s, ctx.vpStart, ctx.vpEnd, vis.opts)
		}
		w.recordVisibility(n, vis, info, ctx.theme, s.gen, &s.seen, &s.seq)
	}
	if n.below&subWatch == 0 {
		return
	}
	childCtx := w.visibilityChildCtx(n, ctx, s)
	var pin *tablePinLayout
	if len(f.tablePins) > 0 {
		pin = f.activeTablePinFor(n)
	}
	if pin != nil {
		centerLo, centerHi := pin.passRange(len(n.children), tablePinPassCenter)
		x0 := pin.centerClip.X + childCtx.shift.X
		x1 := x0 + pin.centerClip.Width
		centerStatic := intersectRectX(childCtx.staticClip, x0, x1)
		for i, c := range n.children {
			if c.sub&subWatch == 0 {
				continue
			}
			cc := childCtx
			if i >= centerLo && i < centerHi {
				cc.staticClip = centerStatic
			}
			w.visitVisibility(f, c, cc, s)
		}
		return
	}
	for _, c := range n.children {
		if c.sub&subWatch != 0 {
			w.visitVisibility(f, c, childCtx, s)
		}
	}
}

func (w *windowRuntime) visibilityChildCtx(n *node, ctx visWalkCtx, s *visWalkState) visWalkCtx {
	if ctx.hidden {
		return ctx
	}
	if n.scrollable {
		vp := n.paddingBox().translate(ctx.shift)
		if ctx.staticClip != contentClip {
			vp = vp.Intersect(ctx.staticClip)
		}
		ctx.vpEnd = s.pushVP(ctx.vpEnd, vp)
		ctx.staticClip = contentClip
		if n.plainScroller() {
			ctx.shift = ctx.shift.add(n.scrollShift())
		}
		return ctx
	}
	if n.clipsStatic() {
		pb := n.paddingBox().translate(ctx.shift)
		if ctx.staticClip == contentClip {
			ctx.staticClip = pb
		} else {
			ctx.staticClip = ctx.staticClip.Intersect(pb)
		}
	}
	return ctx
}

func (w *windowRuntime) recordVisibility(n *node, vis *visibilityObserver, info VisibilityInfo, th *Theme, gen uint64, seen *int, seq *uint32) {
	order := *seq
	*seq++
	st := w.visStates[n.id]
	if st == nil {
		if w.visStates == nil {
			w.visStates = make(map[string]*visState)
		}
		st = &visState{
			owner:   n.owner,
			slot:    n.slot,
			th:      th,
			report:  vis.report,
			seenGen: gen,
			order:   order,
			dir:     n.ts.layoutDirection,
			visible: info.Visible,
		}
		w.visStates[n.id] = st
		*seen++
		w.enqueueVisibility(n.id, st, info)
		return
	}
	if st.owner != n.owner || (n.slot != nil && st.slot != nil && st.slot != n.slot) {
		if st.visible && st.report != nil {
			w.enqueueVisibility(n.id, st, VisibilityInfo{})
		}
		st.owner = n.owner
		st.slot = n.slot
		st.th = th
		st.report = vis.report
		st.order = order
		st.dir = n.ts.layoutDirection
		st.visible = info.Visible
		if st.seenGen != gen {
			st.seenGen = gen
			*seen++
		}
		w.enqueueVisibility(n.id, st, info)
		return
	}
	if n.slot != nil {
		st.slot = n.slot
	}
	st.th = th
	st.report = vis.report
	st.order = order
	st.dir = n.ts.layoutDirection
	if st.seenGen != gen {
		st.seenGen = gen
		*seen++
	}
	if st.visible != info.Visible {
		st.visible = info.Visible
		w.enqueueVisibility(n.id, st, info)
	}
}

func (w *windowRuntime) sweepUnmountedVisibility(gen uint64) {
	var removed []visRemoval
	for id, st := range w.visStates {
		if st.seenGen == gen {
			continue
		}
		delete(w.visStates, id)
		if st.visible && st.report != nil {
			removed = append(removed, visRemoval{id: id, order: st.order, st: st})
		}
	}
	if len(removed) > 1 {
		slices.SortFunc(removed, func(a, b visRemoval) int {
			if a.order != b.order {
				if a.order < b.order {
					return -1
				}
				return 1
			}
			return strings.Compare(a.id, b.id)
		})
	}
	for _, r := range removed {
		w.enqueueVisibility(r.id, r.st, VisibilityInfo{})
	}
	if len(w.visStates) == 0 {
		w.visStates = nil
	}
}

func (w *windowRuntime) enqueueVisibility(id string, st *visState, info VisibilityInfo) {
	w.postCommit = append(w.postCommit, postCommitEvent{
		kind:         postCommitVisibility,
		id:           id,
		owner:        st.owner,
		dir:          st.dir,
		th:           st.th,
		visibility:   info,
		onVisibility: st.report,
	})
}

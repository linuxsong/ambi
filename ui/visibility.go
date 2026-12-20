package ui

import (
	"fmt"
	"math"
)

// EdgeMargins holds per-edge expansion (positive) or contraction (negative)
// distances in logical pixels. Unlike non-negative padding or inset types,
// positive values expand outward from the effective viewport clip rectangle,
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
	// effective viewport clip rectangle independently in logical pixels,
	// useful for directional preloading (for example EdgeMargins{Bottom: 400}).
	// All four edges must be finite.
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
// visible and hidden, or when an element that was previously visible unmounts
// or removes its observer (window close stays silent).
//
// Passing a nil fn clears the visibility observer without disturbing
// OnSizeChange on the same element. The element requires an explicit ID.
//
// Visibility is derived from layout bounds, scroll offsets, ancestor/window
// clips, ContentTransform, and Hidden/collapsed state. Opacity(0) and pure
// repaint frames are excluded.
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

type visibilityObserver struct {
	opts   VisibilityOptions
	report func(*Cx, VisibilityInfo)
}

type visState struct {
	owner   View
	dir     LayoutDirection
	th      *Theme
	report  func(*Cx, VisibilityInfo)
	seenGen uint64
	visible bool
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

func computeVisibility(elem, clip Rect, hidden bool, opts VisibilityOptions) VisibilityInfo {
	if hidden || clip.Empty() {
		return VisibilityInfo{}
	}
	expanded, ok := expandClip(clip, opts.Margin)
	if !ok {
		return VisibilityInfo{}
	}
	ex0, ey0 := float64(elem.X), float64(elem.Y)
	ex1, ey1 := ex0+float64(elem.Width), ey0+float64(elem.Height)
	// Zero-area sentinel (e.g. Height(0) or Width(0)): avoid division by zero
	// and report Visible=true, Ratio=1 only at Threshold==0 when touching the
	// expanded viewport (edges inclusive).
	if elem.Width <= 0 || elem.Height <= 0 {
		if elem.Width < 0 || elem.Height < 0 || opts.Threshold != 0 {
			return VisibilityInfo{}
		}
		if ex1 >= expanded.x0 && ex0 <= expanded.x1 && ey1 >= expanded.y0 && ey0 <= expanded.y1 {
			return VisibilityInfo{Visible: true, Ratio: 1}
		}
		return VisibilityInfo{}
	}
	ix0, iy0 := max(ex0, expanded.x0), max(ey0, expanded.y0)
	ix1, iy1 := min(ex1, expanded.x1), min(ey1, expanded.y1)
	if !(ix1 > ix0 && iy1 > iy0) {
		return VisibilityInfo{}
	}
	elemArea := (ex1 - ex0) * (ey1 - ey0)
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
// allocates nothing.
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
	gen := w.visGen
	seen := 0
	if f.root.sub&subWatch != 0 {
		w.visitVisibility(f.root, Point{}, f.root.clip, false, gen, &seen)
	}
	if seen < len(w.visStates) {
		w.sweepUnmountedVisibility(gen)
	}
}

func (w *windowRuntime) visitVisibility(n *node, shift Point, clip Rect, hidden bool, gen uint64, seen *int) {
	if n.windowSpace() {
		shift, clip = Point{}, n.clip
	}
	hidden = hidden || n.isHidden()
	if n.observer.hasVis() {
		vis := n.observer.vis
		var info VisibilityInfo
		if !hidden {
			effClip := clip
			if n.clip != contentClip {
				effClip = clip.Intersect(n.clip.translate(shift))
			}
			info = computeVisibility(n.bounds.translate(shift), effClip, false, vis.opts)
		}
		w.recordVisibility(n, vis, info, gen, seen)
	}
	if n.below&subWatch == 0 {
		return
	}
	childShift, childClip := shift, clip
	if !hidden && n.plainScroller() {
		childClip = clip.Intersect(n.viewportClip().translate(shift))
		childShift = shift.add(n.scrollShift())
	}
	for _, c := range n.children {
		if c.sub&subWatch != 0 {
			w.visitVisibility(c, childShift, childClip, hidden, gen, seen)
		}
	}
}

func (w *windowRuntime) recordVisibility(n *node, vis *visibilityObserver, info VisibilityInfo, gen uint64, seen *int) {
	th := w.nodeTheme(n)
	st := w.visStates[n.id]
	if st == nil {
		if w.visStates == nil {
			w.visStates = make(map[string]*visState)
		}
		st = &visState{
			owner:   n.owner,
			dir:     n.ts.layoutDirection,
			th:      th,
			report:  vis.report,
			seenGen: gen,
			visible: info.Visible,
		}
		w.visStates[n.id] = st
		*seen++
		w.enqueueVisibility(n.id, st, info)
		return
	}
	st.owner = n.owner
	st.dir = n.ts.layoutDirection
	st.th = th
	st.report = vis.report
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
	for id, st := range w.visStates {
		if st.seenGen == gen {
			continue
		}
		delete(w.visStates, id)
		if st.visible && st.report != nil {
			w.enqueueVisibility(id, st, VisibilityInfo{})
		}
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

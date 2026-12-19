package ui

import (
	"fmt"
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

const scrollbarIdle = 800 * time.Millisecond

type scrollbarAxis uint8

const (
	scrollbarVertical scrollbarAxis = iota
	scrollbarHorizontal
)

type scrollbarTarget struct {
	id   string
	axis scrollbarAxis
}

type scrollbarFlash struct {
	id  string
	ref *Ref
}

// FlashScrollbars briefly shows the scrollbars of the scroll container or
// multi-line text field with the given full ID at the next frame, then hides them again after
// the usual idle delay. Use it when new content can be scrolled into
// view, for example after switching to a tab. It has no visible effect
// where scrollbars are always visible or hidden, or on an axis without
// overflow.
func (cx *Cx) FlashScrollbars(id string) {
	cx.w.requestScrollbarFlash(scrollbarFlash{id: id})
}

// FlashScrollbars flashes the scrollbars of the scroll container with
// the Ref, like Cx.FlashScrollbars.
func (r *Ref) FlashScrollbars(cx *Cx) {
	cx.w.requestScrollbarFlash(scrollbarFlash{ref: r})
}

func (w *windowRuntime) requestScrollbarFlash(q scrollbarFlash) {
	if w.rechecking {
		return
	}
	w.verifyMutation()
	// Frames that are not drawn (hidden or occluded) keep requests queued;
	// repeating one before it is drawn must not grow the queue.
	if !slices.Contains(w.scrollbarFlashes, q) {
		w.scrollbarFlashes = append(w.scrollbarFlashes, q)
	}
	if w.presented == nil {
		w.markDirty()
		return
	}
	w.requestScrollbarFrame()
}

// targets resolves the request in the frame that accepts it. Table rows
// carry the Table's Ref and share their flash with the outer container.
func (q scrollbarFlash) targets(f *frame) (n, other *node) {
	if q.ref != nil {
		n = f.refs[q.ref]
	} else {
		n = f.byID.get(q.id)
	}
	if n == nil {
		return nil, nil
	}
	if n.list != nil && n.list.tableRows {
		return n, f.parent(f.parent(n))
	}
	if rows := f.byID.get(joinID(n.id, "rows")); rows != nil && rows.list != nil && rows.list.tableRows {
		return n, rows
	}
	return n, nil
}

type scrollbarAxisFrame struct {
	fade     channel
	deadline time.Time
	opacity  float32
	held     bool
}

type scrollbarPair struct {
	vertical, horizontal scrollbarAxisFrame
}

// scrollbarFrame contains the visibility and width state for one
// presentation. Always-visible axes need only the held targets and no
// snapshot while idle. Reusable nodes contain no scrollbar samples.
type scrollbarFrame struct {
	axes        map[string]scrollbarPair
	hover, drag scrollbarTarget
	next        time.Time
	auto        bool
	moving      bool
	epoch       uint64 // visual requests sampled by this frame
	flashCount  int    // queued flashes consumed only on commit
}

func (s *scrollbarFrame) held(id string, axis scrollbarAxis) bool {
	at := scrollbarTarget{id, axis}
	return s != nil && (s.hover == at || s.drag == at)
}

func (f *frame) autoHideScrollbars() bool {
	return f != nil && f.scrollbars != nil && f.scrollbars.auto
}

func (f *frame) scrollbarVisible(n *node, axis scrollbarAxis) bool {
	switch n.style.scrollbarVisibilityAt(axis) {
	case ScrollbarVisibilityHidden:
		return false
	case ScrollbarVisibilityVisible:
		return true
	}
	if !f.autoHideScrollbars() {
		return true
	}
	state := f.scrollbars.axes[n.id]
	if axis == scrollbarHorizontal {
		return state.horizontal.opacity > 0
	}
	return state.vertical.opacity > 0
}

func (n *node) scrollbarTrack(axis scrollbarAxis, vis Rect) (Rect, bool) {
	if axis == scrollbarHorizontal {
		return n.hScrollbar(vis)
	}
	return n.scrollbar(vis)
}

// scrollbarAt honors the same layer, modal and corner ordering as the
// normal press path. Proximity can find a track in a transparent frame.
func (f *frame) scrollbarAt(hit *node, p Point, visibleOnly bool) (*node, scrollbarAxis) {
	var best *node
	var axis scrollbarAxis
	if hit != nil {
		p = f.window(hit).unmap(p) // to hit's space, then each n's
	}
	// The walk ends at a layer root: below it is the anchor's content.
	for n := hit; n != nil && !f.blocked(n); n = f.spaceParent(n) {
		if n != hit {
			p = p.add(n.scrollShift())
		}
		// A disabled multi-line field paints its scrollbar, inert.
		if n.scrollable && (!n.multilineField() || !n.disabled) && (n.style.radii == ([4]float32{}) || n.hitInnerRounded(p)) {
			vis := f.visible(n)
			// Keep the innermost track unless a thumb covers it. Ancestor
			// thumbs paint last, including the horizontal one over Table rows.
			if track, ok := n.scrollbar(vis); ok && track.Contains(p) {
				visible := f.scrollbarVisible(n, scrollbarVertical)
				if best == nil && (!visibleOnly || visible) || visible && n.thumb(vis).Contains(p) {
					best, axis = n, scrollbarVertical
				}
			} else if track, ok := n.hScrollbar(vis); ok && track.Contains(p) {
				visible := f.scrollbarVisible(n, scrollbarHorizontal)
				if best == nil && (!visibleOnly || visible) || visible && n.hThumb(vis).Contains(p) {
					best, axis = n, scrollbarHorizontal
				}
			}
		}
		if n.modal {
			break
		}
	}
	return best, axis
}

func (w *windowRuntime) scrollbarHover(f *frame) scrollbarTarget {
	if !w.interact.pointerIn || f.root == nil || f.root.sub&subScroll == 0 {
		return scrollbarTarget{}
	}
	// All currently supported PointerEvents come from hover-capable desktop
	// devices. A touch host should keep contact events off this path.
	if hit, region, _ := f.windowHit(w.interact.pointerPos); region == windowContent {
		if n, axis := f.scrollbarAt(hit, w.interact.pointerPos, false); n != nil {
			return scrollbarTarget{n.id, axis}
		}
	}
	return scrollbarTarget{}
}

func (w *windowRuntime) scrollbarDrag(f *frame) scrollbarTarget {
	if w.interact.scroll.id == "" {
		return scrollbarTarget{}
	}
	n := f.byID.get(w.interact.scroll.id)
	if n == nil || n.isHidden() || n.isBusy() || n.multilineField() && n.disabled || f.blocked(n) {
		return scrollbarTarget{}
	}
	if prior := w.presentedNode(n.id); prior != nil && prior.ts.layoutDirection != n.ts.layoutDirection {
		return scrollbarTarget{} // the grab belonged to the old physical track
	}
	axis := scrollbarVertical
	if w.interact.scroll.horizontal {
		axis = scrollbarHorizontal
	}
	g := f.window(n)
	if track, ok := n.scrollbarTrack(axis, g.visible()); ok && g.shows(track) {
		return scrollbarTarget{n.id, axis}
	}
	return scrollbarTarget{}
}

func (b *builder) prepareScrollbars() {
	b.f.scrollbars = nil
	w := b.w
	auto := w.app.scrollbarPreference == platform.ScrollbarAutoHide
	count := len(w.scrollbarFlashes)
	if count == 0 && !auto && (!w.app.scrollbarPolicyKnown || !w.interact.pointerIn && w.interact.scroll.id == "") {
		return
	}
	var hover, drag scrollbarTarget
	if auto || w.app.scrollbarPolicyKnown {
		hover, drag = w.scrollbarHover(b.f), w.scrollbarDrag(b.f)
	}
	if count == 0 && !auto && hover.id == "" && drag.id == "" {
		return
	}
	s := &scrollbarFrame{auto: auto, hover: hover, drag: drag, epoch: w.scrollbarVisualEpoch, flashCount: count}
	b.f.scrollbars = s
	if !auto {
		return
	}
	var flashes map[string]bool
	if count != 0 {
		flashes = make(map[string]bool)
		for _, q := range w.scrollbarFlashes {
			if n, other := q.targets(b.f); n != nil {
				flashes[n.id] = true
				if other != nil {
					flashes[other.id] = true
				}
			}
		}
	}
	b.gatherScrollbars(b.f.root, w.presented, flashes, w.frameWallNow())
	if s.moving && !w.platHidden && !verifyPureValue(w, "scrollbar occlusion", w.occluded) {
		b.paintMoving = true
	}
}

func (b *builder) gatherScrollbars(n *node, prev *frame, flashes map[string]bool, wallNow time.Time) {
	if n == nil || n.isHidden() || n.sub&subScroll == 0 {
		return
	}
	if len(b.f.themeScopes) > 0 {
		if scopedTh, ok := b.f.themeScopes[n.nodeBuild]; ok && b.th != scopedTh {
			prevTh := b.th
			b.th = scopedTh
			defer func() { b.th = prevTh }()
		}
	}
	if n.scrollable {
		b.sampleScrollbars(n, prev, flashes[n.id], wallNow)
	}
	if n.below&subScroll != 0 {
		for _, ch := range n.children {
			b.gatherScrollbars(ch, prev, flashes, wallNow)
		}
	}
}

func (b *builder) sampleScrollbars(n *node, prev *frame, flash bool, wallNow time.Time) {
	s := b.f.scrollbars
	delta, old := b.f.scrollDelta(prev, n)
	var previous scrollbarPair
	if old != nil && prev.autoHideScrollbars() {
		previous = prev.scrollbars.axes[n.id]
	}
	var pair scrollbarPair
	g := b.f.window(n)
	if n.scrollSpanY() > 0 && n.style.scrollbarVisibilityAt(scrollbarVertical) == ScrollbarVisibilityAutomatic {
		track, ok := n.scrollbar(g.visible())
		drawable := ok && g.shows(track)
		pair.vertical = b.sampleScrollbar(previous.vertical, delta.Y != 0 || flash && drawable, s.held(n.id, scrollbarVertical), drawable, wallNow)
	}
	if n.scrollSpanX() > 0 && n.style.scrollbarVisibilityAt(scrollbarHorizontal) == ScrollbarVisibilityAutomatic {
		track, ok := n.hScrollbar(g.visible())
		drawable := ok && g.shows(track)
		pair.horizontal = b.sampleScrollbar(previous.horizontal, delta.X != 0 || flash && drawable, s.held(n.id, scrollbarHorizontal), drawable, wallNow)
	}
	if pair != (scrollbarPair{}) {
		if s.axes == nil {
			s.axes = make(map[string]scrollbarPair)
		}
		s.axes[n.id] = pair
	}
}

func (b *builder) sampleScrollbar(s scrollbarAxisFrame, moved, held, drawable bool, wallNow time.Time) scrollbarAxisFrame {
	now, instant := b.now, b.motionMode == platform.MotionInstant
	if !s.fade.init {
		// Newly overflowing and previously always-visible axes flash at
		// full opacity, then begin the normal idle wait on the wall clock.
		s.fade.snap(vec4{1}, now)
		s.deadline = wallNow.Add(scrollbarIdle)
	} else if held || moved {
		if s.fade.to[0] != 1 {
			if current, _, _ := s.fade.value(now); current[0] == 1 {
				s.fade.snap(vec4{1}, now)
			} else {
				s.fade.update(vec4{1}, now, timing{curve: curve{ease: b.th.EasingEnter, dur: b.th.durationFast()}}, colorEps)
			}
		}
		if !held {
			s.deadline = wallNow.Add(scrollbarIdle)
		}
	} else if s.held {
		s.deadline = wallNow.Add(scrollbarIdle)
	} else if !s.deadline.IsZero() && !wallNow.Before(s.deadline) {
		// Anchor the fade to its actual wall-clock cutoff shifted into the
		// presentation clock domain so the first fade frame does not jump ahead.
		var tm timing
		tm.ease = b.th.EasingExit
		tm.dur = b.th.durationSlow()
		s.fade.update(vec4{}, now.Add(s.deadline.Sub(wallNow)), tm, colorEps)
		s.deadline = time.Time{}
	}
	s.held = held
	if held {
		s.deadline = time.Time{}
	}
	if instant {
		s.fade.snap(s.fade.to, now)
	}
	if !drawable {
		// Keep logical overflow history while an ancestor clips the track.
		// There is no visible sample or deadline to drive the window clock.
		s.opacity = 0
		return s
	}
	v, _, st := s.fade.value(now)
	s.opacity = clamp01(v[0])
	b.f.scrollbars.moving = b.f.scrollbars.moving || st == channelMoving
	if next := b.f.scrollbars.next; !s.deadline.IsZero() && (next.IsZero() || s.deadline.Before(next)) {
		b.f.scrollbars.next = s.deadline
	}
	return s
}

func (b *builder) paintScrollbars(sc *scene.Scene, n *node, opacity float32) {
	vis := b.f.visible(n)
	if !b.f.autoHideScrollbars() {
		if _, ok := n.hScrollbar(vis); ok {
			b.paintScrollbarThumb(sc, n, vis, scrollbarHorizontal, opacity, b.f.scrollbars.held(n.id, scrollbarHorizontal))
		}
		if _, ok := n.scrollbar(vis); ok {
			b.paintScrollbarThumb(sc, n, vis, scrollbarVertical, opacity, b.f.scrollbars.held(n.id, scrollbarVertical))
		}
		return
	}
	s := b.f.scrollbars.axes[n.id]
	if n.style.scrollbarVisibilityAt(scrollbarHorizontal) == ScrollbarVisibilityVisible {
		if _, ok := n.hScrollbar(vis); ok {
			b.paintScrollbarThumb(sc, n, vis, scrollbarHorizontal, opacity, b.f.scrollbars.held(n.id, scrollbarHorizontal))
		}
	} else if s.horizontal.opacity > 0 {
		b.paintScrollbarThumb(sc, n, vis, scrollbarHorizontal, opacity*s.horizontal.opacity, s.horizontal.held)
	}
	if n.style.scrollbarVisibilityAt(scrollbarVertical) == ScrollbarVisibilityVisible {
		if _, ok := n.scrollbar(vis); ok {
			b.paintScrollbarThumb(sc, n, vis, scrollbarVertical, opacity, b.f.scrollbars.held(n.id, scrollbarVertical))
		}
	} else if s.vertical.opacity > 0 {
		b.paintScrollbarThumb(sc, n, vis, scrollbarVertical, opacity*s.vertical.opacity, s.vertical.held)
	}
}

func (b *builder) paintScrollbarThumb(sc *scene.Scene, n *node, vis Rect, axis scrollbarAxis, opacity float32, wide bool) {
	k := n.zoom
	width, inset := 5*k, 3*k
	if wide {
		width, inset = 8*k, k
	}
	var r Rect
	radius := float32(2.5) * b.scale * k
	if axis == scrollbarHorizontal {
		t := n.hThumb(vis)
		r = Rect{t.X + 2*k, t.Y + inset, t.Width - 4*k, width}
		radius = 2.5 * (b.scale * k)
	} else {
		t := n.thumb(vis)
		r = Rect{t.X + inset, t.Y + 2*k, width, t.Height - 4*k}
	}
	if wide {
		radius = 4 * b.scale * k
	}
	sc.AddQuad(scene.Quad{Bounds: b.phys(r), Fill: toSceneColor(b.th.BorderStrong, opacity*0.8), Radii: scene.UniformRadii(radius)})
}

func (w *windowRuntime) scrollbarPreferenceChanged() {
	if w.app.scrollbarPreference != platform.ScrollbarAutoHide {
		w.stopScrollbarTimer()
	}
	w.requestScrollbarFrame()
}

func (w *windowRuntime) requestScrollbarFrame() {
	if w.closed || w.presented == nil {
		return
	}
	w.scrollbarVisualPending = true
	w.scrollbarVisualEpoch++
	if !w.needsFrame {
		w.stepAnimation()
	}
}

func (w *windowRuntime) scrollbarPointerChanged(f *frame) {
	var priorHover, priorDrag scrollbarTarget
	if s := f.scrollbars; s != nil {
		priorHover, priorDrag = s.hover, s.drag
	}
	if priorHover != w.scrollbarHover(f) || priorDrag != w.scrollbarDrag(f) {
		w.requestScrollbarFrame()
	}
}

func (w *windowRuntime) commitScrollbars(f *frame) {
	if w.interact.scroll.id != "" && w.scrollbarDrag(f).id == "" {
		w.interact.scroll = scrollbarDragState{}
	}
	if f.autoHideScrollbars() || w.scrollbarTimer != nil {
		w.armScrollbarTimer()
	}
}

// A skipped or covered frame publishes its hit regions but leaves visual
// flash requests pending until a frame that samples them is handed off
// (async executor) or reaches the surface (inline executor).
func (w *windowRuntime) presentScrollbars(f *frame) {
	if f.autoHideScrollbars() == (w.app.scrollbarPreference == platform.ScrollbarAutoHide) &&
		(f.scrollbars == nil || f.scrollbars.epoch == w.scrollbarVisualEpoch) {
		w.scrollbarVisualPending = false
	}
	w.consumeScrollbarFlashes(f)
}

func (w *windowRuntime) consumeScrollbarFlashes(f *frame) {
	if f == nil || w.scrollbarFlashesGen == f.gen {
		return
	}
	s := f.scrollbars
	if s == nil || s.flashCount == 0 {
		return
	}
	w.scrollbarFlashesGen = f.gen
	n := min(s.flashCount, len(w.scrollbarFlashes))
	accepted := w.scrollbarFlashes[:n]
	w.scrollbarFlashes = w.scrollbarFlashes[n:]
	if len(w.scrollbarFlashes) == 0 {
		w.scrollbarFlashes = nil
	}
	for _, q := range accepted {
		switch target, other := q.targets(f); {
		case target == nil && q.ref != nil:
			w.reportOrEnqueueCommitError(fmt.Errorf("ui: FlashScrollbars: %s", q.ref.missing()))
		case target == nil:
			w.reportOrEnqueueCommitError(fmt.Errorf("ui: FlashScrollbars: %s", f.noElement(q.id)))
		case !target.scrollable && other == nil:
			w.reportOrEnqueueCommitError(fmt.Errorf("ui: FlashScrollbars: %q is not a scroll container", target.id))
		}
	}
	clear(accepted)
}

func (w *windowRuntime) stopScrollbarTimer() {
	if w.scrollbarTimer != nil {
		w.scrollbarTimer()
		w.scrollbarTimer, w.scrollbarAt = nil, time.Time{}
	}
}

func (w *windowRuntime) armScrollbarTimer() {
	f := w.presented
	if w.closed || w.platHidden || w.occluded() || w.app.scrollbarPreference != platform.ScrollbarAutoHide || !f.autoHideScrollbars() || f.scrollbars.next.IsZero() {
		w.stopScrollbarTimer()
		return
	}
	next := f.scrollbars.next
	if w.scrollbarTimer != nil && !next.Before(w.scrollbarAt) {
		return // a deadline moved later: check once at the existing wake
	}
	w.stopScrollbarTimer()
	w.scrollbarAt = next
	w.scrollbarTimer = w.app.after(next.Sub(w.app.now()), w.scrollbarDeadline)
}

func (w *windowRuntime) scrollbarDeadline() {
	w.scrollbarTimer, w.scrollbarAt = nil, time.Time{}
	if w.closed || w.platHidden || w.occluded() || w.app.scrollbarPreference != platform.ScrollbarAutoHide {
		return
	}
	f := w.presented
	if !f.autoHideScrollbars() || f.scrollbars.next.IsZero() {
		return
	}
	if w.app.now().Before(f.scrollbars.next) {
		w.armScrollbarTimer()
		return
	}
	w.requestScrollbarFrame()
}

func (w *windowRuntime) resumeScrollbars() {
	if w.platHidden || w.closed || w.occluded() {
		return
	}
	if len(w.scrollbarFlashes) != 0 {
		if !w.needsFrame {
			w.requestScrollbarFrame()
		}
		return
	}
	if w.app.scrollbarPreference != platform.ScrollbarAutoHide {
		return
	}
	if f := w.presented; f.autoHideScrollbars() {
		s := f.scrollbars
		if s.moving || !s.next.IsZero() && !w.app.now().Before(s.next) {
			w.requestScrollbarFrame()
			return
		}
	}
	w.armScrollbarTimer()
}

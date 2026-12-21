package ui

import (
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/platform"
)

// AnchoredElement shows its child in a layer above the whole window, positioned
// next to the element it is placed in (or at a window position). Use it
// for menus, popovers, dropdowns and tooltips. It does not take part in
// its parent's layout and is not clipped by its ancestors; actions from
// inside it still bubble through its parent.
type AnchoredElement struct {
	child          Element
	at             *Point
	anchorRect     *Rect
	above          bool
	gap            float32
	matchWidth     bool
	onDismiss      func(cx *Cx)
	onDismissByKey func(cx *Cx, keyboard bool)
	trigger        *Ref
	triggerID      string // full ID of a framework popup's trigger
	// passThrough layers (tooltips) are painted but take no pointer input.
	passThrough       bool
	beside            bool
	atContextMenu     bool  // align the menu's start edge with the pointer
	sheetEdge         uint8 // 0: not a sheet; 1..4: SheetEdge + 1
	noBackdropDismiss bool  // do not dismiss on pointer outside / external activation
	noEscapeDismiss   bool  // do not dismiss on Escape
	// Built-in layers may animate an anonymous wrapper while preserving
	// the public IDs and semantic tree of its children.
	motionID     string
	popup        bool  // flip an anchored entry and layer popup exit ghosts
	scrim        bool  // dialog backdrop: fade background alone, dismiss only on direct primary press
	popover      bool  // non-modal Popover layer (placement, focus order, warnings)
	focusOnOpen  bool  // focus first focusable descendant (or card) when popover opens
	declareIndex int32 // child index in parent where a triggerless popover was declared
	menuHook     *menuLayerHook
}

func (*AnchoredElement) isElement() {}

// Anchored returns a layer showing child below its parent element,
// aligned with the parent's start edge.
func Anchored(child Element) *AnchoredElement { return &AnchoredElement{child: child, gap: 4} }

// usesPopoverFocus reports whether a participates in non-modal popover focus
// order, open focus, and Esc/outside-focus behavior (Popover and non-modal Sheet).
// Floating popup elevation (ADR-087) checks a.popover directly instead so
// edge-docked non-modal Sheets remain inside the host window canvas.
func (a *AnchoredElement) usesPopoverFocus() bool {
	return a != nil && (a.popover || a.sheetEdge != 0 && !a.scrim)
}

// Position places the layer's top-left corner at a window position
// (logical pixels), independent of the parent's layout direction. If the
// layer does not fit to its right, it tries the left side before clamping
// to the window.
func (a *AnchoredElement) Position(x, y float32) *AnchoredElement {
	a.at, a.anchorRect, a.beside = &Point{x, y}, nil, false
	return a
}

// AnchorRect anchors the layer to r in window coordinates. Placement
// defaults to below its start edge and can be changed with Above or Beside.
// It tries the opposite side on each axis when needed
// and then clamps to the window. A press on its declaring element
// dismisses it, as with Position. Declare the element that opened it
// with Trigger.
func (a *AnchoredElement) AnchorRect(r Rect) *AnchoredElement {
	a.at, a.anchorRect = nil, &r
	return a
}

// Above prefers placing the layer above its parent element.
func (a *AnchoredElement) Above() *AnchoredElement { a.above = true; return a }

// Gap sets the distance from the parent element (default 4).
func (a *AnchoredElement) Gap(px float32) *AnchoredElement { a.gap = px; return a }

// Beside places the layer Gap pixels from its anchor's end edge, on the
// right in LTR and on the left in RTL. It tries the start side if there
// is not enough room. The layer's top is Gap pixels above the anchor's
// top and moves up to fit when needed.
func (a *AnchoredElement) Beside() *AnchoredElement {
	a.at, a.beside = nil, true
	return a
}

// MatchWidth makes the layer at least as wide as its anchor.
func (a *AnchoredElement) MatchWidth() *AnchoredElement { a.matchWidth = true; return a }

// PassThrough makes the layer display only: it takes no pointer input, so
// clicks and hover reach what is below it (tooltips, chart hover
// details). Its contents cannot take focus.
func (a *AnchoredElement) PassThrough() *AnchoredElement { a.passThrough = true; return a }

// Trigger declares the element that opened the layer. A primary press on
// the trigger or its descendants dismisses the layer through OnDismiss and
// suppresses activation. Keyboard, Agent and accessibility activation of
// the trigger also dismisses the layer without running its click action.
// A press elsewhere dismisses the layer and still reaches its target.
// An unattached Ref declares no trigger. Trigger needs OnDismiss.
func (a *AnchoredElement) Trigger(r *Ref) *AnchoredElement { a.trigger = r; return a }

// OnDismiss is called when the user clicks outside the layer or presses
// Escape. A primary press on the layer's Trigger dismisses it without
// activating the trigger. Without a Trigger, a click on the parent keeps
// a layer placed next to it open, but dismisses a layer placed with
// Position or AnchorRect. The owning view re-renders.
func (a *AnchoredElement) OnDismiss(fn func(cx *Cx)) *AnchoredElement { a.onDismiss = fn; return a }

// popupMotion is shared by Menu, Select and Popover, including their nested layers.
func popupMotion(d *DivElement, th *Theme) {
	popupMotionStyle(&d.style, th)
}

func popupMotionStyle(s *Style, th *Theme) {
	s.Enter(popupEnter).EffectOrigin(0.5, 0).
		EnterTiming(Timing{Duration: th.durationFast(), Easing: th.EasingEnter}).
		Exit(Fade).ExitTiming(Timing{Duration: th.durationFast(), Easing: th.EasingExit})
}

// layerRoot finds a popup surface's layer, including the anonymous box
// around a width-matched surface.
func (f *frame) layerRoot(n *node) *node {
	if n.layer != nil {
		return n
	}
	if p := f.parent(n); p != nil && p.layer != nil && p.layer.matchWidth {
		return p
	}
	return nil
}

// layerID identifies a layer that can survive a child popup's dismissal.
func (n *node) layerID() string {
	if n.id == "" && n.layer.matchWidth && len(n.children) == 1 {
		return n.children[0].id
	}
	return n.id
}

type deferredLayer struct {
	el             *AnchoredElement
	anchor         *node
	owner          View
	scope          string
	ts             textStyle
	ctx            *buildContext // captured enclosing buildContext (or resolved anchor context)
	theme          *Theme        // captured enclosing Theme (nil falls back to builder theme)
	disabled       bool
	atCaret        bool // placed next to the caret of the anchor (an Editor) instead of its bounds
	inDynamicLower bool
	declFlags      uint8
	declPeak       uint64
	declLocal      uint64
	boundaries     []fieldBoundary
}

func (l deferredLayer) declScope() outputScope {
	return outputScope{peak: l.declPeak, local: l.declLocal, flags: l.declFlags}
}

func (l *deferredLayer) setDeclScope(decl outputScope) {
	l.declPeak, l.declLocal, l.declFlags = decl.peak, decl.local, decl.flags
}

// layerBounds returns the window area layers are placed in: the part of
// the window on screen when the platform knows it (a window dragged partly
// off the screen), else the whole window.
func (b *builder) layerBounds() Rect {
	if b.hasLayerBound {
		return b.layerBound
	}
	w := b.w
	full := Rect{0, 0, w.width, w.height}
	if t := w.titleBar; t != nil && t.standardHeight > 0 {
		full.Y = min(t.standardHeight, w.height)
		full.Height -= full.Y
	}
	bound := full
	va := w.visible
	if va == nil {
		va, _ = w.plat.(platform.VisibleArea)
	}
	if va != nil {
		bound = verifyPureValue(w, "layer bounds", func() Rect {
			if x, y, vw, vh, ok := va.VisibleRect(); ok {
				if r := full.Intersect(Rect{x, y, vw, vh}); !r.Empty() {
					return r
				}
			}
			return full
		})
	}
	b.layerBound, b.hasLayerBound = bound, true
	return bound
}

// buildLayers lays out anchored layers after the main layout, appending
// them to the window node so they paint and hit-test on top.
func (b *builder) buildLayers(win *node, final bool) error {
	hostCursor := 0
	enqueueBeforeScrim := func(startIdx int) {
		origLen := len(b.layers)
		b.enqueueWebPopupLayers(&hostCursor)
		if startIdx <= origLen && len(b.layers) > origLen {
			if relIdx := slices.IndexFunc(b.layers[startIdx:origLen], func(l deferredLayer) bool {
				return l.el != nil && l.el.scrim
			}); relIdx >= 0 {
				scrimIdx := startIdx + relIdx
				popups := slices.Clone(b.layers[origLen:])
				copy(b.layers[scrimIdx+len(popups):], b.layers[scrimIdx:origLen])
				copy(b.layers[scrimIdx:], popups)
			}
		}
	}
	b.enqueueOpenToolbarOverflowLayers(0, 0)
	enqueueBeforeScrim(0)
	if len(b.layers) == 0 && !b.w.hasPendingBuiltinTextMenus() {
		return nil
	}
	if b.w.layerTree == nil {
		b.w.layerTree = layout.NewTree()
	}
	main := b.tree
	defer func() { b.tree = main }()
	b.tree = b.w.layerTree
	full := Rect{0, 0, b.w.width, b.w.height}
	// Fits and flips are judged, and layers clamped, within bound; they
	// are still clipped by (and painted in) the whole window.
	bound := b.layerBounds()
	bottom, right := bound.Y+bound.Height, bound.X+bound.Width
	// Layers may contain anchored elements themselves; process until done,
	// then resolve any lazily attached built-in selectable text menus on top
	// (including those declared inside overlays) with a bounded round cap.
	const maxSelectableMenuRounds = 8
	start := len(win.children)
	var mounted []string
	i := 0
	for round := 0; ; round++ {
		for ; i < len(b.layers); i++ {
			L := b.layers[i]
			if b.w.verifying() {
				b.tree.Reset()
			}
			anchorNode := L.anchor
			if L.el.popover && L.el.anchorRect == nil && L.el.trigger != nil {
				if t := b.resolveTriggerForLayer(L.el.trigger); t != nil && !t.isHidden() {
					anchorNode = t
				}
			}
			anchor := b.f.windowBounds(anchorNode)
			if L.el.anchorRect != nil {
				anchor = *L.el.anchorRect
			}
			child := L.el.child
			if L.el.matchWidth {
				child = Div().Column().MinWidth(anchor.Width).Child(child)
			}
			anchorKey := L.anchor.layoutIdentity()
			b.layoutAnchor = L.anchor
			b.layerKey = layoutKey{id: anchorKey.id, path: anchorKey.path + "@layer" + strconv.Itoa(i)}
			L.ts.layoutDirection = anchorNode.ts.layoutDirection
			prevCtx, prevTh := b.ctx, b.th
			prevNoShrink := b.toolbarNoShrink
			prevScope := b.restoreDeclaredOutput(L.declScope())
			layerBounds := b.enterLayerBoundaries(L)
			tbStart := len(b.toolbars)
			rcStart := len(b.rangeCalendars)
			flStart := b.formLayoutCount()
			listStart := len(b.lists)
			tabsStart := b.tabsMeasureLen()
			b.ctx = L.ctx
			if L.theme != nil {
				b.th = L.theme
			}
			b.ctx = b.withToolbar(toolbarNone)
			b.toolbarNoShrink = false
			root := b.build(child, L.anchor, L.owner, L.scope, L.ts, L.disabled)
			b.ctx, b.th = prevCtx, prevTh
			b.toolbarNoShrink = prevNoShrink
			b.restoreOutputScope(prevScope)
			b.leaveLayerBoundaries(layerBounds)
			b.layoutAnchor = nil
			if len(b.errs) > 0 {
				return b.errs[0]
			}
			if root == nil {
				clear(b.toolbars[tbStart:])
				b.toolbars = b.toolbars[:tbStart]
				clear(b.rangeCalendars[rcStart:])
				b.rangeCalendars = b.rangeCalendars[:rcStart]
				b.truncateFormLayouts(flStart)
				clear(b.lists[listStart:])
				b.lists = b.lists[:listStart]
				b.resetTabsMeasures(tabsStart)
				continue
			}
			root.layer = L.el
			focusHost := root
			if L.el.sheetEdge != 0 && L.el.scrim && len(root.children) == 1 {
				focusHost = root.children[0]
			}
			if (L.el.popover || L.el.sheetEdge != 0) && focusHost.id != "" && !hasFocusableDescendant(focusHost) &&
				!(L.el.usesPopoverFocus() && hasPopupModeList(focusHost)) {
				focusHost.focusable = true
			}
			rootTheme := b.f.effectiveRootTheme(nil)
			if L.theme != nil && (!themesEqual(L.theme, rootTheme) || !themesEqual(L.theme, b.f.effectiveTheme(L.anchor, rootTheme))) {
				b.f.setThemeScope(root.nodeBuild, L.theme)
			}
			var upper bool
			if b.f.textColorLayers == nil {
				b.f.textColorLayers = make(map[*node]textColorLayer)
			}
			if _, exists := b.f.textColorLayers[root]; !exists {
				b.f.textColorLayers[root] = textColorLayer{base: L.ts.color, inherited: !L.atCaret}
			}
			avail := layout.Size[layout.AvailableSpace]{Width: layout.MaxContent(), Height: layout.MaxContent()}
			if L.el.sheetEdge != 0 && !L.el.scrim {
				avail = layout.Size[layout.AvailableSpace]{
					Width:  layout.Definite(bound.Width),
					Height: layout.Definite(bound.Height),
				}
			}
			if frameMetricsEnabled {
				b.w.metricCount(metricComputes, 1)
			}
			b.prepareToolbarsForLayout(tbStart, b.layers[i+1:])
			if err := b.computeLayout(root.lid, avail); err != nil {
				return err
			}
			l := b.tree.Layout(root.lid)
			w, h := l.Size.Width, l.Size.Height
			rtl := L.ts.layoutDirection == LayoutDirectionRightToLeft
			var x, y float32
			var flipped bool
			if L.el.sheetEdge != 0 && !L.el.scrim {
				sheetRTL := root.ts.layoutDirection == LayoutDirectionRightToLeft
				switch resolveSheetPhysicalEdge(SheetEdge(L.el.sheetEdge-1), sheetRTL) {
				case sheetPhysicalLeft:
					x, y = bound.X, bound.Y
				case sheetPhysicalRight:
					x, y = right-w, bound.Y
				case sheetPhysicalBottom:
					x, y = bound.X, bottom-h
				case sheetPhysicalTop:
					x, y = bound.X, bound.Y
				}
			} else if L.el.at != nil {
				x, y = L.el.at.X, L.el.at.Y
				x, flipped = layerHorizontalEdge(x, x-w, w, bound.X, right, L.el.atContextMenu && rtl, false)
				if y+h > bottom && y-h >= bound.Y {
					y -= h
				}
			} else if L.el.beside {
				a := anchor
				preferOpposite := L.el.menuHook.parentFlipped()
				x, flipped = layerHorizontalEdge(a.X+a.Width+L.el.gap, a.X-w-L.el.gap, w, bound.X, right, rtl, preferOpposite)
				y = a.Y - L.el.gap
			} else {
				a := anchor
				if L.atCaret {
					a = b.editorCaretRect(L.anchor)
				}
				if L.atCaret || L.el.anchorRect != nil {
					x = layerHorizontal(a.X, a.X+a.Width-w, w, bound.X, right, rtl)
				} else if rtl {
					x = a.X + a.Width - w
				} else {
					x = a.X
				}
				below, above := a.Y+a.Height+L.el.gap, a.Y-h-L.el.gap
				y = below
				if (L.el.above || below+h > bottom) && above >= bound.Y {
					y, upper = above, true
				}
			}
			if L.el.motionID != "" || L.el.popup && upper {
				body := root
				if L.el.matchWidth {
					body = root.children[0] // the popup inside the width-matching box
				}
				if L.el.motionID != "" {
					// An empty path segment is reserved to motion and cannot
					// collide with the public IDs below the wrapper.
					body.id = L.scope + "//" + L.el.motionID
					b.ids[body.id] = body
					b.trackMotion(body)
				}
				if L.el.popup && upper {
					if body.style.set[0]&sEnter != 0 {
						m := body.style.enterMotion()
						m.Y = -m.Y
						body.style.Enter(m)
					}
					body.style.EffectOrigin(0.5, 1)
				}
			}
			// Too large: the top left stays in bound.
			x = clampf(x, bound.X, max(bound.X, right-w))
			y = clampf(y, bound.Y, max(bound.Y, bottom-h))
			if mh := L.el.menuHook; mh != nil {
				if lvl := mh.ms.level(mh.depth); lvl != nil {
					lvl.triggerRect = anchor
					lvl.panelRect = Rect{x, y, w, h}
					lvl.flipped = flipped
				}
			}
			b.placeNode(root, Point{x - l.Location.X, y - l.Location.Y}, 1, full, false)
			// Layer lists and grids missed the main tree's viewport and
			// row-measurement pass.
			b.flushTabReveals()
			b.measureLayerLists(listStart, final)
			b.enqueueOpenToolbarOverflowLayers(tbStart, i+1)
			clear(b.toolbars[tbStart:])
			b.toolbars = b.toolbars[:tbStart]
			b.measureRangeCalendarsRange(rcStart, final)
			b.rangeCalendars = b.rangeCalendars[:rcStart]
			b.measureFormLayoutsRange(flStart, final)
			b.truncateFormLayouts(flStart)
			b.measureTabsOverflowRange(tabsStart, final)
			b.resetTabsMeasures(tabsStart)
			win.children = append(win.children, root)
			enqueueBeforeScrim(i + 1)
		}
		if !b.w.hasPendingBuiltinTextMenus() {
			break
		}
		if round >= maxSelectableMenuRounds {
			b.closeUnmountedBuiltinTextMenus(mounted)
			break
		}
		var added bool
		mounted, added = b.appendSelectableTextMenuLayers(mounted)
		if !added {
			break
		}
	}
	b.f.orderModalLayers(win.children[start:])
	return nil
}

// measureLayerLists synchronizes viewports (using exact physical matching for
// HiDPI grids) and measures variable-height rows for lists inside this layer.
func (b *builder) measureLayerLists(start int, final bool) {
	for _, l := range b.lists[start:] {
		if l.isHidden() {
			continue
		}
		if l.list.rows != nil {
			b.measureRows(l)
		}
		st, vp := b.state(l.id), l.viewport(b.scale)
		if absDiff(st.viewport.Height, vp.Height) > 0.5 || absDiff(st.viewport.Width, vp.Width) > 0.5 ||
			l.list.grid != nil && st.viewport != vp {
			st.setViewport(vp)
			b.relayout = true
		}
	}
}

// A layer built from inside an earlier modal can be queued after a later
// one. Keep FIFO order within each scope, below the next modal. Window
// controls and toasts are appended separately after this pass.
func (f *frame) orderModalLayers(layers []*node) {
	last := -1
	for i, l := range layers {
		if l.layer.scrim || l.modal {
			last = i
			continue
		}
		if last < 0 || f.contains(layers[last], l) {
			continue
		}
		at := last
		for j := last - 1; j >= 0; j-- {
			if m := layers[j]; m.layer.scrim || m.modal {
				if f.contains(m, l) {
					break
				}
				at = j
			}
		}
		copy(layers[at+1:i+1], layers[at:i])
		layers[at] = l
		last++
	}
}

// layerHorizontal chooses the preferred edge, using the opposite edge
// when it fits and the preferred one does not. The caller clamps the result.
func layerHorizontal(ltr, rtl, width, left, right float32, rightToLeft bool) float32 {
	x, _ := layerHorizontalEdge(ltr, rtl, width, left, right, rightToLeft, false)
	return x
}

// layerHorizontalEdge chooses the horizontal edge and reports whether it
// flipped relative to the logical trailing side.
func layerHorizontalEdge(ltr, rtl, width, left, right float32, rightToLeft, preferOpposite bool) (x float32, flipped bool) {
	first, second := ltr, rtl
	if rightToLeft {
		first, second = rtl, ltr
	}
	if preferOpposite {
		if second >= left && second+width <= right {
			return second, true
		}
		if first >= left && first+width <= right {
			return first, false
		}
		return second, true
	}
	if (first < left || first+width > right) && second >= left && second+width <= right {
		return second, true
	}
	return first, false
}

func (w *windowRuntime) canContinueLayerDismiss(f *frame, btn platform.PointerButton) bool {
	return f != nil && w.presented == f && !w.inputRevoked() && !w.buttonCanceled(btn)
}

// dismissLayers handles a pointer press and reports whether it dismissed
// a layer whose trigger contains hit, or a dialog backdrop scrim.
func (w *windowRuntime) dismissLayers(hit *node, p Point, btn platform.PointerButton) (suppress bool) {
	f := w.presented
	if !w.canContinueLayerDismiss(f, btn) {
		return false
	}
	dismissedAny := false
	for i := len(f.root.children) - 1; i >= 1; i-- {
		if !w.canContinueLayerDismiss(f, btn) {
			break
		}
		dismissed, trigger := w.dismissLayer(f, f.root.children[i], hit, p, btn, dismissedAny)
		if !dismissed {
			continue
		}
		dismissedAny = true
		suppress = suppress || trigger
	}
	return suppress
}

func (w *windowRuntime) dismissLayer(f *frame, l, hit *node, p Point, btn platform.PointerButton, dismissedAny bool) (dismissed, suppress bool) {
	if l.isHidden() {
		return false, false
	}
	if l.layer != nil && l.layer.scrim {
		if btn == platform.PointerButtonPrimary && !dismissedAny && f.scrimPress(l, hit, p) && w.runDismiss(l) {
			return true, true
		}
		return false, false
	}
	if l.layer != nil && l.layer.sheetEdge != 0 && dismissedAny {
		return false, false
	}
	dismiss, trigger := f.layerPress(l, hit)
	if !dismiss || !w.runDismiss(l) {
		return false, false
	}
	if !w.closed && l.layer != nil && l.layer.usesPopoverFocus() && l.id != "" {
		w.markPopoverDismiss(l.id, popoverDismissPointer)
	}
	return true, trigger
}

type dismissSource uint8

const (
	dismissAction dismissSource = iota
	dismissActivation
	dismissFocus
)

// dismissFrom handles a value change, selection, menu open or targeted invoke
// from the keyboard, Agent or accessibility (D057). A layer keeps input
// within its trigger or, when no trigger resolves, within the element that
// declared it.
func (w *windowRuntime) dismissFrom(n *node) {
	w.dismissFromInput(n, dismissAction)
}

// dismissForActivation also closes application layers triggered by n.
// Their activation is consumed; built-in triggers handle their own toggle.
func (w *windowRuntime) dismissForActivation(n *node) bool {
	return w.dismissFromInput(n, dismissActivation)
}

// dismissFromFocus handles a focus move from Tab, cx.Focus, Agent focus or
// accessibility focus (D057). Non-modal Popovers stay open on focus moves.
func (w *windowRuntime) dismissFromFocus(n *node) {
	w.dismissFromInputTo(n, dismissFocus, nil)
}

func (w *windowRuntime) enqueueDismissFromFocus(n *node, dst *[]postCommitEvent) {
	w.dismissFromInputTo(n, dismissFocus, dst)
}

func (w *windowRuntime) dismissFromInput(n *node, source dismissSource) (consumed bool) {
	return w.dismissFromInputTo(n, source, nil)
}

func (w *windowRuntime) dismissFromInputTo(n *node, source dismissSource, dst *[]postCommitEvent) (consumed bool) {
	f := w.presented
	if f == nil || n == nil {
		return false
	}
	activation := source == dismissActivation
	for i := len(f.root.children) - 1; i >= 1; i-- {
		l := f.root.children[i]
		if l.isHidden() || l.layer == nil || l.layer.onDismiss == nil || l.layer.scrim || l.layer.noBackdropDismiss || f.contains(l, n) {
			continue
		}
		if source == dismissFocus && l.layer.usesPopoverFocus() {
			continue
		}
		if trigger := f.layerTrigger(l.layer); trigger != nil {
			if f.contains(trigger, n) {
				if activation && l.layer.trigger != nil && w.enqueueOrRunDismiss(l, dst, false) {
					consumed = true
				}
				continue
			}
		} else if f.contains(f.parent(l), n) {
			continue
		}
		w.enqueueOrRunDismiss(l, dst, false)
	}
	return consumed
}

func (f *frame) layerTrigger(a *AnchoredElement) *node {
	if a.trigger != nil {
		return f.refs[a.trigger]
	}
	if a.triggerID != "" {
		return f.byID.get(a.triggerID)
	}
	return nil
}

// scrimPress reports whether a primary press at p lands on the dismissible
// backdrop scrim l of the topmost modal dialog (outside the dialog card,
// toasts and window controls).
func (f *frame) scrimPress(l, hit *node, p Point) bool {
	return hit == nil && l.layer != nil && l.layer.scrim && l.layer.onDismiss != nil &&
		!l.layer.noBackdropDismiss && f.modal != nil && f.parent(f.modal) == l && l.hitBy(p) && !f.modal.hitBy(p)
}

// layerPress reports whether a press on hit dismisses l and whether it
// lands in the trigger of a layer it dismisses.
func (f *frame) layerPress(l, hit *node) (dismiss, onTrigger bool) {
	a := l.layer
	if a == nil || a.onDismiss == nil || a.noBackdropDismiss || f.contains(l, hit) {
		return false, false
	}
	if trigger := f.layerTrigger(a); trigger != nil {
		onTrigger := f.contains(trigger, hit)
		if onTrigger && f.selectTriggerAction(trigger, hit) {
			return false, false
		}
		return true, onTrigger
	}
	return a.at != nil || a.anchorRect != nil || a.sheetEdge != 0 || !f.contains(f.parent(l), hit), false
}

// selectTriggerAction reports whether hit (known to be inside trigger) lands
// on an interactive sub-control inside a Select trigger (such as the clear
// button) so layer dismissal does not suppress its click handler.
func (f *frame) selectTriggerAction(trigger, hit *node) bool {
	if trigger == nil || trigger.sel == nil || hit == nil || hit == trigger {
		return false
	}
	for p := hit; p != nil && p != trigger; p = f.parent(p) {
		if p.activatable() {
			return true
		}
	}
	return false
}

// pressDismissesLayer reports, without side effects, whether a pointer
// press on hit at p would dismiss a layer of the presented frame.
func (w *windowRuntime) pressDismissesLayer(hit *node, p Point) bool {
	f := w.presented
	for i := len(f.root.children) - 1; i >= 1; i-- {
		l := f.root.children[i]
		if l.isHidden() {
			continue
		}
		if l.layer != nil && l.layer.scrim {
			if f.scrimPress(l, hit, p) && (w.dismissedIn != f || !w.dismissed[l]) {
				return true
			}
			continue
		}
		if dismiss, _ := f.layerPress(l, hit); dismiss && (w.dismissedIn != f || !w.dismissed[l]) {
			return true
		}
	}
	return false
}

// runDismiss calls the OnDismiss of layer root l once per presented frame
// (dismissals may nest: closing a menu moves focus).
func (w *windowRuntime) runDismiss(l *node) bool {
	return w.enqueueOrRunDismiss(l, nil, false)
}

func (w *windowRuntime) runDismissKey(l *node, keyboard bool) bool {
	return w.enqueueOrRunDismiss(l, nil, keyboard)
}

func (w *windowRuntime) enqueueOrRunDismiss(l *node, dst *[]postCommitEvent, keyboard bool) bool {
	if tx := w.activeFrameTx(); tx != nil && w.building && dst != nil {
		if (w.dismissedIn == w.presented && w.dismissed[l]) || slices.Contains(tx.focus.addedDismiss, l) {
			return false
		}
		tx.focus.addedDismiss = append(tx.focus.addedDismiss, l)
		*dst = append(*dst, postCommitEvent{
			kind:  postCommitFocusDismiss,
			id:    l.id,
			owner: l.owner,
			dir:   l.ts.layoutDirection,
			th:    w.nodeTheme(l),
			layer: l,
		})
		return true
	}
	if w.dismissedIn != w.presented {
		w.dismissed, w.dismissedIn = map[*node]bool{}, w.presented
	}
	if w.dismissed[l] {
		return false
	}
	w.dismissed[l] = true
	if dst == nil {
		if l.layer.onDismissByKey != nil {
			l.layer.onDismissByKey(w.nodeContext(l), keyboard)
		} else {
			l.layer.onDismiss(w.nodeContext(l))
		}
		w.afterHandler(l.owner, causeEvent, l.id)
		return true
	}
	*dst = append(*dst, postCommitEvent{
		kind:  postCommitFocusDismiss,
		id:    l.id,
		owner: l.owner,
		dir:   l.ts.layoutDirection,
		th:    w.nodeTheme(l),
		layer: l,
	})
	return true
}

// dismissTopLayer dismisses the topmost dismissible layer (Escape).
func (w *windowRuntime) dismissTopLayer() bool {
	f := w.presented
	for i := len(f.root.children) - 1; i >= 1; i-- {
		l := f.root.children[i]
		if !l.isHidden() && l.layer != nil && l.layer.onDismiss != nil && !l.layer.scrim && !l.layer.noEscapeDismiss && !f.blocked(l) && w.runDismissKey(l, true) {
			if mh := l.layer.menuHook; mh != nil && mh.depth > 0 && mh.ms != nil && mh.ms.open {
				mh.ms.keyAt = &Point{w.interact.pointerPos.X, w.interact.pointerPos.Y}
			}
			if l.layer.usesPopoverFocus() && l.id != "" {
				w.markPopoverDismiss(l.id, popoverDismissEsc)
			}
			return true
		}
	}
	return false
}

// dismissAllLayers dismisses all open dismissible layers when resetting a tray
// popup panel on close.
func (w *windowRuntime) dismissAllLayers() bool {
	if w.closed {
		return false
	}
	var keepGoing func() bool
	if p := w.trayPanel; p != nil {
		closeGen := p.closeGen
		if !w.trayPanelClosingGen(closeGen) {
			return false
		}
		keepGoing = func() bool { return w.trayPanelClosingGen(closeGen) }
	}
	return w.dismissAllLayersWhile(keepGoing)
}

func (w *windowRuntime) dismissAllLayersWhile(keepGoing func() bool) bool {
	if w.closed || (keepGoing != nil && !keepGoing()) {
		return false
	}
	f := w.presented
	if f == nil {
		return false
	}
	dismissed := false
	for i := len(f.root.children) - 1; i >= 1; i-- {
		if w.closed || (keepGoing != nil && !keepGoing()) {
			break
		}
		l := f.root.children[i]
		if !l.isHidden() && l.layer != nil && l.layer.onDismiss != nil && !l.layer.scrim && w.runDismiss(l) {
			if !w.closed && l.layer.usesPopoverFocus() && l.id != "" {
				w.markPopoverDismiss(l.id, popoverDismissPointer)
			}
			dismissed = true
			if w.closed || (keepGoing != nil && !keepGoing()) {
				break
			}
		}
	}
	return dismissed
}

func hasPopupModeList(n *node) bool {
	if n == nil || n.isHidden() {
		return false
	}
	if n.list != nil && n.list.popupMode {
		return true
	}
	for _, c := range n.children {
		if c.layer == nil && hasPopupModeList(c) {
			return true
		}
	}
	return false
}

func isPopupInputOwner(n *node) bool {
	return n.kind == kindTextField || n.role == RoleComboBox || n.role == RoleSearchBox
}

func (f *frame) sameLayerContains(layer, n *node) bool {
	for p := n; p != nil; p = f.parent(p) {
		if p == layer {
			return true
		}
		if p.layer != nil {
			return false
		}
	}
	return false
}

// enclosingLayer returns the innermost overlay layer root containing hit.
func (f *frame) enclosingLayer(hit *node) *node {
	for n := hit; n != nil; n = f.parent(n) {
		if n.layer != nil {
			return n
		}
	}
	return nil
}

// layerHasOwnedPopupList reports whether layer contains any visible popup-mode
// list owned by focusNode, stopping before nested child layers.
func (f *frame) layerHasOwnedPopupList(layer, focusNode *node, includeLayerControls bool) bool {
	if layer == nil || layer.isHidden() || layer.layer == nil || focusNode == nil {
		return false
	}
	var walk func(*node) bool
	walk = func(n *node) bool {
		if n == nil || n.isHidden() || (n != layer && n.layer != nil) {
			return false
		}
		if n.list != nil && n.list.popupMode && f.popupListOwnedBy(layer, n, focusNode, includeLayerControls) {
			return true
		}
		return slices.ContainsFunc(n.children, walk)
	}
	return walk(layer)
}

// popupListOwnedBy reports whether focusNode owns the popup-mode list inside
// layer. When includeLayerControls is true, same-layer sibling controls and the
// layer's trigger also qualify so clicking anywhere on the overlay keeps focus
// even when popupOwner names a single target for ActiveDescendantID.
func (f *frame) popupListOwnedBy(layer, listNode, focusNode *node, includeLayerControls bool) bool {
	if layer == nil || layer.layer == nil || listNode == nil || listNode.list == nil || focusNode == nil {
		return false
	}
	ownerID := listNode.list.popupOwnerID()
	if ownerID != "" && focusNode.id == ownerID {
		return true
	}
	if !includeLayerControls && ownerID != "" {
		return false
	}
	if f.sameLayerContains(layer, focusNode) {
		return includeLayerControls || isPopupInputOwner(focusNode)
	}
	a := layer.layer
	if trigger := f.layerTrigger(a); trigger != nil {
		return f.sameLayerContains(trigger, focusNode)
	}
	if !a.popover && a.at == nil && a.anchorRect == nil && a.sheetEdge == 0 {
		return f.parent(layer) == focusNode
	}
	return false
}

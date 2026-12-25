package core

import (
	"errors"
	"fmt"
	"math"
)

// OverlayPlacement selects the preferred side of an overlay relative to its anchor.
type OverlayPlacement uint8

const (
	// OverlayBelow places the overlay below its anchor, flipping above if needed.
	OverlayBelow OverlayPlacement = iota
	// OverlayAbove places the overlay above its anchor, flipping below if needed.
	OverlayAbove
	// OverlayBeside places the overlay to the trailing side of its anchor
	// (right in LTR, left in RTL), flipping horizontally if needed.
	OverlayBeside
)

// OverlaySurfacePolicy selects how an overlay is hosted by the windowing layer.
type OverlaySurfacePolicy uint8

const (
	// OverlayInWindow renders the overlay inside the owning window scene.
	OverlayInWindow OverlaySurfacePolicy = iota
	// OverlayNativeIfAvailable requests a native popup surface when supported.
	OverlayNativeIfAvailable
)

// PlacedOverlay reports the resolved placement geometry of an active overlay.
type PlacedOverlay struct {
	PanelRect   Rect
	TriggerRect Rect
	Flipped     bool
}

// OverlaySpec declares an overlay layer positioned relative to an anchor.
// In M1.3b-2a only pure geometry, placement, flipping, layered reconciliation,
// top-layer rendering, and passive/PassThrough semantics are active; the nine
// deferred modal/dismiss/focus/native-surface fields are fail-closed rejected.
type OverlaySpec struct {
	Content     func(*Cx) Element
	AnchorNode  NodeID
	AnchorRef   *Ref
	AnchorRect  *Rect
	Position    *Point
	Placement   OverlayPlacement
	Gap         float32
	MatchWidth  bool
	PassThrough bool
	OnPlaced    func(PlacedOverlay)

	// Deferred fields rejected fail-closed in M1.3b-2a.
	Modal                 bool
	Scrim                 bool
	DismissOnOutsideClick bool
	DismissOnEscape       bool
	TrapFocus             bool
	FocusOnOpen           bool
	RestoreFocus          bool
	SurfacePolicy         OverlaySurfacePolicy
	OnDismiss             func(*Cx)
}

type overlayElement struct {
	spec overlaySnapshot
}

func (*overlayElement) isElement() {}

func (e *overlayElement) isNilElem() bool { return e == nil }

// Overlay declares a floating layer positioned outside normal flow.
// Pointer/key/action/context-menu wrappers placed directly around Overlay are
// ignored on the host slot; attach interaction handlers inside Content instead.
func Overlay(spec OverlaySpec) Element {
	return &overlayElement{spec: snapshotOverlaySpec(spec)}
}

type overlayState uint8

const (
	overlayInactive overlayState = iota
	overlayActive
	overlayRejected
)

type overlayDirtyFlags uint8

const (
	ovDirtySpec overlayDirtyFlags = 1 << iota
	ovDirtyContent
	ovDirtySubReconcile
	ovDirtyStyle
	ovDirtyLayout
	ovDirtySummary
	ovDirtyPaint
)

type overlayRejectCode uint8

const (
	ovRejectNone overlayRejectCode = iota
	ovRejectDeferredField
	ovRejectInvalidPlacement
	ovRejectInvalidSurfacePolicy
	ovRejectInvalidPosition
	ovRejectInvalidAnchorRect
	ovRejectSelfAnchor
	ovRejectMaxRounds
	ovRejectAnchorCycle
	ovRejectMaxLayers
)

type overlayDiagSig struct {
	code   overlayRejectCode
	detail uint64
}

const (
	ovFieldModal uint64 = 1 << iota
	ovFieldScrim
	ovFieldDismissOutside
	ovFieldDismissEscape
	ovFieldTrapFocus
	ovFieldFocusOnOpen
	ovFieldRestoreFocus
	ovFieldSurfacePolicy
	ovFieldOnDismiss
)

type overlaySnapshot struct {
	content               func(*Cx) Element
	anchorNode            NodeID
	anchorRef             *Ref
	anchorRect            Rect
	hasAnchorRect         bool
	position              Point
	hasPosition           bool
	placement             OverlayPlacement
	gap                   float32
	matchWidth            bool
	passThrough           bool
	onPlaced              func(PlacedOverlay)
	modal                 bool
	scrim                 bool
	dismissOnOutsideClick bool
	dismissOnEscape       bool
	trapFocus             bool
	focusOnOpen           bool
	restoreFocus          bool
	surfacePolicy         OverlaySurfacePolicy
	hasOnDismiss          bool
}

func snapshotOverlaySpec(spec OverlaySpec) overlaySnapshot {
	snap := overlaySnapshot{
		content:               spec.Content,
		anchorNode:            spec.AnchorNode,
		anchorRef:             spec.AnchorRef,
		placement:             spec.Placement,
		gap:                   spec.Gap,
		matchWidth:            spec.MatchWidth,
		passThrough:           spec.PassThrough,
		onPlaced:              spec.OnPlaced,
		modal:                 spec.Modal,
		scrim:                 spec.Scrim,
		dismissOnOutsideClick: spec.DismissOnOutsideClick,
		dismissOnEscape:       spec.DismissOnEscape,
		trapFocus:             spec.TrapFocus,
		focusOnOpen:           spec.FocusOnOpen,
		restoreFocus:          spec.RestoreFocus,
		surfacePolicy:         spec.SurfacePolicy,
		hasOnDismiss:          spec.OnDismiss != nil,
	}
	if spec.AnchorRect != nil {
		snap.anchorRect = *spec.AnchorRect
		snap.hasAnchorRect = true
	}
	if spec.Position != nil {
		snap.position = *spec.Position
		snap.hasPosition = true
	}
	return snap
}

func (s overlaySnapshot) deferredFieldMask() uint64 {
	var mask uint64
	if s.modal {
		mask |= ovFieldModal
	}
	if s.scrim {
		mask |= ovFieldScrim
	}
	if s.dismissOnOutsideClick {
		mask |= ovFieldDismissOutside
	}
	if s.dismissOnEscape {
		mask |= ovFieldDismissEscape
	}
	if s.trapFocus {
		mask |= ovFieldTrapFocus
	}
	if s.focusOnOpen {
		mask |= ovFieldFocusOnOpen
	}
	if s.restoreFocus {
		mask |= ovFieldRestoreFocus
	}
	if s.surfacePolicy != OverlayInWindow {
		mask |= ovFieldSurfacePolicy
	}
	if s.hasOnDismiss {
		mask |= ovFieldOnDismiss
	}
	return mask
}

func overlaySpecEqual(a, b overlaySnapshot) bool {
	return (a.content != nil) == (b.content != nil) &&
		a.anchorNode == b.anchorNode &&
		a.anchorRef == b.anchorRef &&
		a.hasAnchorRect == b.hasAnchorRect &&
		(!a.hasAnchorRect || rectBitsEqual(a.anchorRect, b.anchorRect)) &&
		a.hasPosition == b.hasPosition &&
		(!a.hasPosition || pointBitsEqual(a.position, b.position)) &&
		a.placement == b.placement &&
		float32Equal(a.gap, b.gap) &&
		a.matchWidth == b.matchWidth &&
		a.passThrough == b.passThrough &&
		(a.onPlaced != nil) == (b.onPlaced != nil) &&
		a.modal == b.modal &&
		a.scrim == b.scrim &&
		a.dismissOnOutsideClick == b.dismissOnOutsideClick &&
		a.dismissOnEscape == b.dismissOnEscape &&
		a.trapFocus == b.trapFocus &&
		a.focusOnOpen == b.focusOnOpen &&
		a.restoreFocus == b.restoreFocus &&
		a.surfacePolicy == b.surfacePolicy &&
		a.hasOnDismiss == b.hasOnDismiss
}

func pointBitsEqual(a, b Point) bool {
	return float32Equal(a.X, b.X) && float32Equal(a.Y, b.Y)
}

func rectBitsEqual(a, b Rect) bool {
	return float32Equal(a.X, b.X) &&
		float32Equal(a.Y, b.Y) &&
		float32Equal(a.Width, b.Width) &&
		float32Equal(a.Height, b.Height)
}

var (
	errOverlayDeferredField        = errors.New("core: overlay field is not supported in this phase")
	errOverlayInvalidPlacement     = errors.New("core: overlay placement is out of range")
	errOverlayInvalidSurfacePolicy = errors.New("core: overlay surface policy is out of range")
	errOverlayInvalidPosition      = errors.New("core: overlay position must be finite")
	errOverlayInvalidAnchorRect    = errors.New("core: overlay anchor rect must be finite")
	errOverlaySelfAnchor           = errors.New("core: overlay cannot anchor to itself or a descendant")
	errOverlayMaxRoundsExceeded    = errors.New("core: overlay anchor resolution exceeded maximum rounds")
	errOverlayAnchorCycle          = errors.New("core: overlay anchor dependency cycle detected")
	errOverlayMaxLayersExceeded    = errors.New("core: active overlay count exceeded maximum limit")
	errOverlayTopologyRestart      = errors.New("core: overlay topology restart")
)

func isOverlayTopologyRestart(v any) bool {
	if v == nil {
		return false
	}
	err, ok := v.(error)
	return ok && errors.Is(err, errOverlayTopologyRestart)
}

func validateOverlaySpec(s overlaySnapshot) (overlayDiagSig, error) {
	if s.placement > OverlayBeside {
		return overlayDiagSig{code: ovRejectInvalidPlacement, detail: uint64(s.placement)},
			fmt.Errorf("%w: %d", errOverlayInvalidPlacement, s.placement)
	}
	if s.surfacePolicy > OverlayNativeIfAvailable {
		return overlayDiagSig{code: ovRejectInvalidSurfacePolicy, detail: uint64(s.surfacePolicy)},
			fmt.Errorf("%w: %d", errOverlayInvalidSurfacePolicy, s.surfacePolicy)
	}
	if mask := s.deferredFieldMask(); mask != 0 {
		return overlayDiagSig{code: ovRejectDeferredField, detail: mask},
			fmt.Errorf("%w: mask=0x%x", errOverlayDeferredField, mask)
	}
	if s.hasPosition && (!isFinite(s.position.X) || !isFinite(s.position.Y)) {
		return overlayDiagSig{code: ovRejectInvalidPosition}, errOverlayInvalidPosition
	}
	if s.hasAnchorRect && (!isFinite(s.anchorRect.X) || !isFinite(s.anchorRect.Y) || !isFinite(s.anchorRect.Width) || !isFinite(s.anchorRect.Height)) {
		return overlayDiagSig{code: ovRejectInvalidAnchorRect}, errOverlayInvalidAnchorRect
	}
	return overlayDiagSig{}, nil
}

func clampOverlayGap(gap float32) float32 {
	if !isFinite(gap) || gap < 0 {
		return 0
	}
	return gap
}

func clampAnchorRect(r Rect) Rect {
	if r.Width < 0 {
		r.Width = 0
	}
	if r.Height < 0 {
		r.Height = 0
	}
	return r
}

type anchorKind uint8

const (
	anchorInvalid anchorKind = iota
	anchorResolved
	anchorRootFallback
	anchorDeferKnown
	anchorDeferUnbound
	anchorSelfRejected
)

type anchorGeometry struct {
	kind        anchorKind
	rect        Rect
	dir         LayoutDirection
	hostOverlay NodeID
}

func firstVisibleVisualChild(n *RenderNode) *RenderNode {
	if n == nil || n.flags&(flagDead|flagHidden) != 0 || n.isOverlayHost() {
		return nil
	}
	if !n.isTransparentHost() {
		return n
	}
	for _, ch := range n.children {
		if vis := firstVisibleVisualChild(ch); vis != nil {
			return vis
		}
	}
	return nil
}

func snapOverlayCoord(v, scale float32) float32 {
	s := float64(normalizeScale(scale))
	return float32(math.Round(float64(v)*s) / s)
}

func computeOverlayPlacement(
	placement OverlayPlacement,
	trigger Rect,
	panel Size,
	gap float32,
	dir LayoutDirection,
	viewW, viewH float32,
	inheritBesideFlip bool,
	scale float32,
) (panelRect Rect, flippedH, flippedV bool) {
	gap = clampOverlayGap(gap)
	rtl := dir == LayoutDirectionRightToLeft
	var x, y float32
	switch placement {
	case OverlayBelow:
		x = alignHorizontalForDir(trigger, panel.Width, viewW, rtl)
		y, flippedV = placeVerticalWithFlip(trigger.Y+trigger.Height+gap, trigger.Y-gap-panel.Height, panel.Height, viewH, true)
	case OverlayAbove:
		x = alignHorizontalForDir(trigger, panel.Width, viewW, rtl)
		y, flippedV = placeVerticalWithFlip(trigger.Y-gap-panel.Height, trigger.Y+trigger.Height+gap, panel.Height, viewH, false)
	case OverlayBeside:
		x, flippedH = placeBesideWithFlip(trigger, panel.Width, gap, viewW, rtl, inheritBesideFlip)
		y = clampAxis(trigger.Y, panel.Height, viewH)
	default:
		x = alignHorizontalForDir(trigger, panel.Width, viewW, rtl)
		y = clampAxis(trigger.Y+trigger.Height+gap, panel.Height, viewH)
	}
	x = snapOverlayCoord(x, scale)
	y = snapOverlayCoord(y, scale)
	panelRect = Rect{X: x, Y: y, Width: panel.Width, Height: panel.Height}
	return panelRect, flippedH, flippedV
}

func alignHorizontalForDir(trigger Rect, panelW, viewW float32, rtl bool) float32 {
	x := trigger.X
	if rtl {
		x = trigger.X + trigger.Width - panelW
	}
	return clampAxis(x, panelW, viewW)
}

func placeVerticalWithFlip(primaryY, flipY, panelH, viewH float32, preferBelow bool) (y float32, flipped bool) {
	primaryFits := fitsAxis(primaryY, panelH, viewH, preferBelow)
	flipFits := fitsAxis(flipY, panelH, viewH, !preferBelow)
	if !primaryFits && flipFits {
		return flipY, true
	}
	return clampAxis(primaryY, panelH, viewH), false
}

func placeBesideWithFlip(trigger Rect, panelW, gap, viewW float32, rtl, inheritFlip bool) (x float32, flipped bool) {
	rightX := trigger.X + trigger.Width + gap
	leftX := trigger.X - gap - panelW
	normalX, flipX := rightX, leftX
	normalIsEnd, flipIsEnd := true, false
	if rtl {
		normalX, flipX = leftX, rightX
		normalIsEnd, flipIsEnd = false, true
	}
	normalFits := fitsAxis(normalX, panelW, viewW, normalIsEnd)
	flipFits := fitsAxis(flipX, panelW, viewW, flipIsEnd)
	if inheritFlip {
		if flipFits {
			return flipX, true
		}
		return clampAxis(normalX, panelW, viewW), false
	}
	if !normalFits && flipFits {
		return flipX, true
	}
	return clampAxis(normalX, panelW, viewW), false
}

func fitsAxis(pos, size, limit float32, checkMax bool) bool {
	if checkMax {
		return pos+size <= limit
	}
	return pos >= 0
}

func clampAxis(pos, size, limit float32) float32 {
	maxPos := max(float32(0), limit-size)
	if pos < 0 {
		return 0
	}
	if pos > maxPos {
		return maxPos
	}
	return pos
}

func (t *treeStore) reconcileOverlay(st *phase1State, elem *overlayElement, rc reconcileContext) *RenderNode {
	// Per 2a-Q6=A, direct interaction wrappers around Overlay(...) are ignored on the host slot.
	rc.meta.pointerHandlers = nil
	rc.meta.contextMenuHandlers = nil
	rc.meta.keyDownHandlers = nil
	rc.meta.actionHandlers = nil

	node, migrated := t.matchCandidate(st, &rc, kindOverlay, nil, nil)
	created := node == nil
	if created {
		node = st.allocNode(kindOverlay)
		c := node.ensureCold()
		c.buildSub = &nodeSubscriber{
			tree:   t,
			nodeID: node.id,
			state:  computedDirty,
		}
		c.overlay = &overlayCold{}
	}
	c := node.ensureCold()
	if c.buildSub == nil {
		c.buildSub = &nodeSubscriber{
			tree:   t,
			nodeID: node.id,
			state:  computedDirty,
		}
	}
	if c.overlay == nil {
		c.overlay = &overlayCold{}
	}
	ov := c.overlay
	prevSpec := ov.spec
	ov.spec = elem.spec

	t.applyNodeCommon(st, node, rc, nil, false, false, false, nil, migrated)
	ov.pendingParentMigrated = ov.pendingParentMigrated || migrated || rc.parentMigrated

	specChanged := created || !overlaySpecEqual(prevSpec, ov.spec)
	if specChanged {
		ov.ovDirty |= ovDirtySpec
	}
	// Re-evaluating the parent declaration always refreshes overlay content,
	// matching Func semantics so closures capturing updated locals stay current.
	if ov.spec.content != nil || prevSpec.content != nil {
		ov.ovDirty |= ovDirtyContent
	}
	if created {
		t.markDirty(node, dirtyStyle|dirtySemantics)
	}
	t.markOverlaySubDirty(node)
	return node
}

var (
	_ Element      = (*overlayElement)(nil)
	_ nilCheckable = (*overlayElement)(nil)
)

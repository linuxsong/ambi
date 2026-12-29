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
// Non-default SurfacePolicy remains rejected fail-closed until M1.7 / ADR-087.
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
	OnPlaced    func(*Cx, PlacedOverlay)

	// Interactive dismiss and focus lifecycle fields.
	DismissOnOutsideClick bool
	ConsumeOutsideClick   bool
	DismissOnEscape       bool
	DismissOnHidden       bool
	FocusOnOpen           bool
	RestoreFocus          bool
	TriggerRef            *Ref
	TriggerNode           NodeID
	OnDismiss             func(*Cx)

	// Modal and surface fields. SurfacePolicy != OverlayInWindow remains rejected fail-closed.
	Modal         bool
	Scrim         bool
	SurfacePolicy OverlaySurfacePolicy
}

type overlayElement struct {
	spec            overlaySnapshot
	ownPrivate      bool
	faultBoundaryID NodeID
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

type overlayDismissState uint8

const (
	overlayDismissIdle overlayDismissState = iota
	overlayDismissReserved
	overlayDismissInFlight
)

type faultDismissPhase uint8

const (
	faultDismissIdle faultDismissPhase = iota
	faultDismissPending
	faultDismissRetrying
	faultDismissForced
)

func (p faultDismissPhase) isPendingOrRetrying() bool {
	return p == faultDismissPending || p == faultDismissRetrying
}

type overlayDirtyFlags uint16

const (
	ovDirtySpec overlayDirtyFlags = 1 << iota
	ovDirtyContent
	ovDirtySubReconcile
	ovDirtyStyle
	ovDirtyLayout
	ovDirtySummary
	ovDirtyPaint
	ovDirtySemantics
	ovDirtySubPaint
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
	ovRejectConflictingTrigger
	ovRejectMissingOnDismiss
	ovRejectPassThroughConflict
	ovRejectInvalidConsumeOutsideClick
	ovRejectScrimRequiresModal
)

type overlayDiagSig struct {
	code   overlayRejectCode
	detail uint64
}

const (
	ovFieldSurfacePolicy uint64 = 1 << iota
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
	onPlaced              func(*Cx, PlacedOverlay)
	dismissOnOutsideClick bool
	consumeOutsideClick   bool
	dismissOnEscape       bool
	dismissOnHidden       bool
	focusOnOpen           bool
	restoreFocus          bool
	triggerRef            *Ref
	triggerNode           NodeID
	onDismiss             func(*Cx)
	modal                 bool
	scrim                 bool
	surfacePolicy         OverlaySurfacePolicy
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
		dismissOnOutsideClick: spec.DismissOnOutsideClick,
		consumeOutsideClick:   spec.ConsumeOutsideClick,
		dismissOnEscape:       spec.DismissOnEscape,
		dismissOnHidden:       spec.DismissOnHidden,
		focusOnOpen:           spec.FocusOnOpen,
		restoreFocus:          spec.RestoreFocus,
		triggerRef:            spec.TriggerRef,
		triggerNode:           spec.TriggerNode,
		onDismiss:             spec.OnDismiss,
		modal:                 spec.Modal,
		scrim:                 spec.Scrim,
		surfacePolicy:         spec.SurfacePolicy,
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
	if s.surfacePolicy != OverlayInWindow {
		mask |= ovFieldSurfacePolicy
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
		a.dismissOnOutsideClick == b.dismissOnOutsideClick &&
		a.consumeOutsideClick == b.consumeOutsideClick &&
		a.dismissOnEscape == b.dismissOnEscape &&
		a.dismissOnHidden == b.dismissOnHidden &&
		a.focusOnOpen == b.focusOnOpen &&
		a.restoreFocus == b.restoreFocus &&
		a.triggerRef == b.triggerRef &&
		a.triggerNode == b.triggerNode &&
		(a.onDismiss != nil) == (b.onDismiss != nil) &&
		a.modal == b.modal &&
		a.scrim == b.scrim &&
		a.surfacePolicy == b.surfacePolicy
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
	errOverlayDeferredField              = errors.New("core: overlay field is not supported in this phase")
	errOverlayInvalidPlacement           = errors.New("core: overlay placement is out of range")
	errOverlayInvalidSurfacePolicy       = errors.New("core: overlay surface policy is out of range")
	errOverlayInvalidPosition            = errors.New("core: overlay position must be finite")
	errOverlayInvalidAnchorRect          = errors.New("core: overlay anchor rect must be finite")
	errOverlaySelfAnchor                 = errors.New("core: overlay cannot anchor to itself or a descendant")
	errOverlayMaxRoundsExceeded          = errors.New("core: overlay anchor resolution exceeded maximum rounds")
	errOverlayAnchorCycle                = errors.New("core: overlay anchor dependency cycle detected")
	errOverlayMaxLayersExceeded          = errors.New("core: active overlay count exceeded maximum limit")
	errOverlayConflictingTrigger         = errors.New("core: overlay cannot set both TriggerRef and TriggerNode")
	errOverlayMissingOnDismiss           = errors.New("core: overlay dismiss options require OnDismiss")
	errOverlayPassThroughConflict        = errors.New("core: pass-through overlay cannot enable Modal, FocusOnOpen, RestoreFocus, or ConsumeOutsideClick")
	errOverlayInvalidConsumeOutsideClick = errors.New("core: ConsumeOutsideClick requires DismissOnOutsideClick or Modal")
	errOverlayScrimRequiresModal         = errors.New("core: overlay Scrim requires Modal")
	errOverlayTopologyRestart            = errors.New("core: overlay topology restart")
)

func isOverlayTopologyRestart(v any) bool {
	if v == nil {
		return false
	}
	err, ok := v.(error)
	return ok && errors.Is(err, errOverlayTopologyRestart)
}

func (s overlaySnapshot) missingOnDismissMask() uint64 {
	var mask uint64
	if s.dismissOnOutsideClick {
		mask |= 1 << 0
	}
	if s.dismissOnEscape {
		mask |= 1 << 1
	}
	if s.consumeOutsideClick && !s.modal {
		mask |= 1 << 2
	}
	if s.dismissOnHidden {
		mask |= 1 << 3
	}
	return mask
}

func (s overlaySnapshot) passThroughConflictMask() uint64 {
	var mask uint64
	if s.focusOnOpen {
		mask |= 1 << 0
	}
	if s.restoreFocus {
		mask |= 1 << 1
	}
	if s.consumeOutsideClick {
		mask |= 1 << 2
	}
	if s.modal {
		mask |= 1 << 3
	}
	return mask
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
	if s.scrim && !s.modal {
		return overlayDiagSig{code: ovRejectScrimRequiresModal}, errOverlayScrimRequiresModal
	}
	if s.hasPosition && (!isFinite(s.position.X) || !isFinite(s.position.Y)) {
		return overlayDiagSig{code: ovRejectInvalidPosition}, errOverlayInvalidPosition
	}
	if s.hasAnchorRect && (!isFinite(s.anchorRect.X) || !isFinite(s.anchorRect.Y) || !isFinite(s.anchorRect.Width) || !isFinite(s.anchorRect.Height)) {
		return overlayDiagSig{code: ovRejectInvalidAnchorRect}, errOverlayInvalidAnchorRect
	}
	if s.triggerRef != nil && s.triggerNode != 0 {
		return overlayDiagSig{code: ovRejectConflictingTrigger}, errOverlayConflictingTrigger
	}
	if s.onDismiss == nil {
		if mask := s.missingOnDismissMask(); mask != 0 {
			return overlayDiagSig{code: ovRejectMissingOnDismiss, detail: mask},
				fmt.Errorf("%w: mask=0x%x", errOverlayMissingOnDismiss, mask)
		}
	}
	if s.passThrough {
		if mask := s.passThroughConflictMask(); mask != 0 {
			return overlayDiagSig{code: ovRejectPassThroughConflict, detail: mask},
				fmt.Errorf("%w: mask=0x%x", errOverlayPassThroughConflict, mask)
		}
	}
	if s.consumeOutsideClick && !s.dismissOnOutsideClick && !s.modal {
		return overlayDiagSig{code: ovRejectInvalidConsumeOutsideClick}, errOverlayInvalidConsumeOutsideClick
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
	anchorModalViewportCenter
	anchorDeferKnown
	anchorDeferUnbound
	anchorSelfRejected
)

func (k anchorKind) isResolved() bool {
	return k == anchorResolved || k == anchorRootFallback || k == anchorModalViewportCenter
}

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

func placeVerticalWithFlip(primaryY, flipY, panelH, viewH float32, _ bool) (y float32, flipped bool) {
	primaryFits := fitsAxis(primaryY, panelH, viewH)
	flipFits := fitsAxis(flipY, panelH, viewH)
	if !primaryFits && flipFits {
		return flipY, true
	}
	return clampAxis(primaryY, panelH, viewH), false
}

func placeBesideWithFlip(trigger Rect, panelW, gap, viewW float32, rtl, inheritFlip bool) (x float32, flipped bool) {
	rightX := trigger.X + trigger.Width + gap
	leftX := trigger.X - gap - panelW
	normalX, flipX := rightX, leftX
	if rtl {
		normalX, flipX = leftX, rightX
	}
	normalFits := fitsAxis(normalX, panelW, viewW)
	flipFits := fitsAxis(flipX, panelW, viewW)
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

func fitsAxis(pos, size, limit float32) bool {
	return pos >= 0 && pos+size <= limit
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
	rc.meta.wheelHandlers = nil
	rc.meta.contextMenuHandlers = nil
	rc.meta.keyDownHandlers = nil
	rc.meta.actionHandlers = nil
	rc.meta.hasRoving = false
	rc.meta.roving = RovingOptions{}
	rc.meta.ignorePointer = false
	rc.meta.rovingActive = false
	rc.meta.selWrap = selWrapMeta{}
	rc.meta.semantics = nil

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
	ov.faultBoundaryID = elem.faultBoundaryID

	t.applyNodeCommon(st, node, rc, nil, elem.ownPrivate, false, false, nil, migrated)
	ov.pendingParentMigrated = ov.pendingParentMigrated || migrated || rc.parentMigrated

	specChanged := created || !overlaySpecEqual(prevSpec, ov.spec)
	if specChanged {
		ov.ovDirty |= ovDirtySpec
		if prevSpec.passThrough != ov.spec.passThrough {
			t.sem.dirty = true
		}
	}
	if prevSpec.scrim != ov.spec.scrim || prevSpec.modal != ov.spec.modal {
		ov.ovDirty |= ovDirtyPaint
	}
	if prevSpec.modal != ov.spec.modal {
		t.markDirty(node, dirtyStyle)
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

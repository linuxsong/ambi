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

// OverlayLayer selects the in-window stacking band of an overlay.
type OverlayLayer uint8

const (
	// OverlayLayerDefault participates in modal ownership and ordinary overlay
	// ordering. It is the zero value.
	OverlayLayerDefault OverlayLayer = iota

	// OverlayLayerTop places the overlay above every default-layer overlay,
	// including modals. A top-layer overlay is never owned by a modal: it stays
	// interactive while a modal is active, is not dismissed together with that
	// modal, and does not absorb the modal's outside-click dismissal.
	//
	// The band applies only to the overlay that declares it; nested overlays
	// must declare it themselves. Use OverlayLayerDefault for submenus that
	// should follow a modal's lifecycle. The close button of a failed modal
	// remains above this layer.
	OverlayLayerTop
)

// OverlayViewportAlign selects how an overlay is aligned inside the viewport
// safe area instead of anchoring to a trigger element.
type OverlayViewportAlign uint8

const (
	// OverlayViewportUnset keeps standard anchor or modal-center placement.
	OverlayViewportUnset OverlayViewportAlign = iota
	// OverlayViewportCenter centers the overlay in the safe viewport area.
	OverlayViewportCenter
	// OverlayViewportTopStart aligns to the top-start corner (top-left in LTR, top-right in RTL).
	OverlayViewportTopStart
	// OverlayViewportTopCenter aligns to the top edge, horizontally centered.
	OverlayViewportTopCenter
	// OverlayViewportTopEnd aligns to the top-end corner (top-right in LTR, top-left in RTL).
	OverlayViewportTopEnd
	// OverlayViewportCenterStart aligns to the start edge, vertically centered.
	OverlayViewportCenterStart
	// OverlayViewportCenterEnd aligns to the end edge, vertically centered.
	OverlayViewportCenterEnd
	// OverlayViewportBottomStart aligns to the bottom-start corner.
	OverlayViewportBottomStart
	// OverlayViewportBottomCenter aligns to the bottom edge, horizontally centered.
	OverlayViewportBottomCenter
	// OverlayViewportBottomEnd aligns to the bottom-end corner.
	OverlayViewportBottomEnd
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
	// DismissOnDisabled deactivates the overlay in the same frame when its host
	// acquires effective flagDisabled and invokes OnDismiss once during
	// phaseDraining in overlayPriorityKey LIFO order. Requires a non-nil
	// OnDismiss and cannot be combined with Modal.
	DismissOnDisabled bool
	FocusOnOpen       bool
	RestoreFocus      bool
	// PreserveFocus keeps the window's current focus unchanged while the user
	// interacts with this overlay. The overlay and its descendants cannot
	// receive focus and are skipped by Tab navigation (stopping at any nested
	// Modal overlay barrier, which restores focus eligibility for its own
	// subtree); pointer clicks, read-only selection, and Ref.Activate remain
	// available. Editable text inside the overlay cannot enter an editing session.
	//
	// Enabling it while focus is inside the overlay moves focus out on the next
	// committed frame. An in-progress IME composition is still settled by the
	// window's normal pointer-down policy. PreserveFocus cannot be combined
	// with Modal, FocusOnOpen, or RestoreFocus.
	PreserveFocus bool
	TriggerRef    *Ref
	TriggerNode   NodeID
	OnDismiss     func(*Cx)

	// Modal and surface fields. SurfacePolicy != OverlayInWindow remains rejected fail-closed.
	Modal         bool
	Scrim         bool
	SurfacePolicy OverlaySurfacePolicy
	// Layer selects the stacking band. OverlayLayerTop cannot be combined with
	// Modal.
	Layer         OverlayLayer
	ViewportAlign OverlayViewportAlign
	ViewportInset EdgeInsets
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
	ovDirtyPostLayout

	ovDirtyLayoutGroup    = ovDirtyLayout | ovDirtyPostLayout
	ovDirtyFaultProbeMask = ovDirtySpec | ovDirtyContent | ovDirtySubReconcile | ovDirtyPostLayout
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
	ovRejectInvalidViewportAlign
	ovRejectInvalidViewportInset
	ovRejectViewportAnchorConflict
	ovRejectViewportPlacementConflict
	ovRejectInvalidLayer
	ovRejectLayerModalConflict
	ovRejectPreserveFocusConflict
	ovRejectDismissOnDisabledModalConflict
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
	dismissOnDisabled     bool
	focusOnOpen           bool
	restoreFocus          bool
	preserveFocus         bool
	triggerRef            *Ref
	triggerNode           NodeID
	onDismiss             func(*Cx)
	modal                 bool
	scrim                 bool
	surfacePolicy         OverlaySurfacePolicy
	layer                 OverlayLayer
	viewportAlign         OverlayViewportAlign
	viewportInset         EdgeInsets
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
		dismissOnDisabled:     spec.DismissOnDisabled,
		focusOnOpen:           spec.FocusOnOpen,
		restoreFocus:          spec.RestoreFocus,
		preserveFocus:         spec.PreserveFocus,
		triggerRef:            spec.TriggerRef,
		triggerNode:           spec.TriggerNode,
		onDismiss:             spec.OnDismiss,
		modal:                 spec.Modal,
		scrim:                 spec.Scrim,
		surfacePolicy:         spec.SurfacePolicy,
		layer:                 spec.Layer,
		viewportAlign:         spec.ViewportAlign,
		viewportInset:         spec.ViewportInset,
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
		a.dismissOnDisabled == b.dismissOnDisabled &&
		a.focusOnOpen == b.focusOnOpen &&
		a.restoreFocus == b.restoreFocus &&
		a.preserveFocus == b.preserveFocus &&
		a.triggerRef == b.triggerRef &&
		a.triggerNode == b.triggerNode &&
		(a.onDismiss != nil) == (b.onDismiss != nil) &&
		a.modal == b.modal &&
		a.scrim == b.scrim &&
		a.surfacePolicy == b.surfacePolicy &&
		a.layer == b.layer &&
		a.viewportAlign == b.viewportAlign &&
		edgeInsetsBitsEqual(a.viewportInset, b.viewportInset)
}

func edgeInsetsBitsEqual(a, b EdgeInsets) bool {
	return float32Equal(a.Top, b.Top) &&
		float32Equal(a.Right, b.Right) &&
		float32Equal(a.Bottom, b.Bottom) &&
		float32Equal(a.Left, b.Left)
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
	errOverlayDeferredField                  = errors.New("core: overlay field is not supported in this phase")
	errOverlayInvalidPlacement               = errors.New("core: overlay placement is out of range")
	errOverlayInvalidSurfacePolicy           = errors.New("core: overlay surface policy is out of range")
	errOverlayInvalidPosition                = errors.New("core: overlay position must be finite")
	errOverlayInvalidAnchorRect              = errors.New("core: overlay anchor rect must be finite")
	errOverlaySelfAnchor                     = errors.New("core: overlay cannot anchor to itself or a descendant")
	errOverlayMaxRoundsExceeded              = errors.New("core: overlay anchor resolution exceeded maximum rounds")
	errOverlayAnchorCycle                    = errors.New("core: overlay anchor dependency cycle detected")
	errOverlayMaxLayersExceeded              = errors.New("core: active overlay count exceeded maximum limit")
	errOverlayConflictingTrigger             = errors.New("core: overlay cannot set both TriggerRef and TriggerNode")
	errOverlayMissingOnDismiss               = errors.New("core: overlay dismiss options require OnDismiss")
	errOverlayPassThroughConflict            = errors.New("core: pass-through overlay cannot enable Modal, FocusOnOpen, RestoreFocus, or ConsumeOutsideClick")
	errOverlayInvalidConsumeOutsideClick     = errors.New("core: ConsumeOutsideClick requires DismissOnOutsideClick or Modal")
	errOverlayScrimRequiresModal             = errors.New("core: overlay Scrim requires Modal")
	errOverlayInvalidViewportAlign           = errors.New("core: overlay viewport align is out of range")
	errOverlayInvalidViewportInset           = errors.New("core: overlay viewport inset edges must be finite and non-negative")
	errOverlayViewportAnchorConflict         = errors.New("core: overlay ViewportAlign cannot be combined with explicit anchor or position")
	errOverlayViewportPlacementConflict      = errors.New("core: overlay ViewportAlign cannot be combined with MatchWidth, Placement, or Gap")
	errOverlayInvalidLayer                   = errors.New("core: overlay layer is out of range")
	errOverlayLayerModalConflict             = errors.New("core: OverlayLayerTop cannot be combined with Modal")
	errOverlayPreserveFocusConflict          = errors.New("core: PreserveFocus cannot be combined with Modal, FocusOnOpen, or RestoreFocus")
	errOverlayDismissOnDisabledModalConflict = errors.New("core: DismissOnDisabled cannot be combined with Modal")
	errOverlayTopologyRestart                = errors.New("core: overlay topology restart")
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
	if s.dismissOnDisabled {
		mask |= 1 << 4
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

func (s overlaySnapshot) preserveFocusConflictMask() uint64 {
	var mask uint64
	if s.focusOnOpen {
		mask |= 1 << 0
	}
	if s.restoreFocus {
		mask |= 1 << 1
	}
	if s.modal {
		mask |= 1 << 2
	}
	return mask
}

func (s overlaySnapshot) viewportAnchorConflictMask() uint64 {
	var mask uint64
	if s.anchorNode != 0 {
		mask |= 1 << 0
	}
	if s.anchorRef != nil {
		mask |= 1 << 1
	}
	if s.hasAnchorRect {
		mask |= 1 << 2
	}
	if s.hasPosition {
		mask |= 1 << 3
	}
	return mask
}

func (s overlaySnapshot) viewportPlacementConflictMask() uint64 {
	var mask uint64
	if s.matchWidth {
		mask |= 1 << 0
	}
	if s.placement != OverlayBelow {
		mask |= 1 << 1
	}
	if s.gap != 0 {
		mask |= 1 << 2
	}
	return mask
}

func isValidViewportInset(in EdgeInsets) bool {
	return isFinite(in.Top) && in.Top >= 0 &&
		isFinite(in.Right) && in.Right >= 0 &&
		isFinite(in.Bottom) && in.Bottom >= 0 &&
		isFinite(in.Left) && in.Left >= 0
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
	if s.layer > OverlayLayerTop {
		return overlayDiagSig{code: ovRejectInvalidLayer, detail: uint64(s.layer)},
			fmt.Errorf("%w: %d", errOverlayInvalidLayer, s.layer)
	}
	if s.viewportAlign > OverlayViewportBottomEnd {
		return overlayDiagSig{code: ovRejectInvalidViewportAlign, detail: uint64(s.viewportAlign)},
			fmt.Errorf("%w: %d", errOverlayInvalidViewportAlign, s.viewportAlign)
	}
	if !isValidViewportInset(s.viewportInset) {
		return overlayDiagSig{code: ovRejectInvalidViewportInset}, errOverlayInvalidViewportInset
	}
	if mask := s.deferredFieldMask(); mask != 0 {
		return overlayDiagSig{code: ovRejectDeferredField, detail: mask},
			fmt.Errorf("%w: mask=0x%x", errOverlayDeferredField, mask)
	}
	if s.layer == OverlayLayerTop && s.modal {
		return overlayDiagSig{code: ovRejectLayerModalConflict}, errOverlayLayerModalConflict
	}
	if s.scrim && !s.modal {
		return overlayDiagSig{code: ovRejectScrimRequiresModal}, errOverlayScrimRequiresModal
	}
	if s.modal && s.dismissOnDisabled {
		return overlayDiagSig{code: ovRejectDismissOnDisabledModalConflict}, errOverlayDismissOnDisabledModalConflict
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
	if s.viewportAlign != OverlayViewportUnset {
		if mask := s.viewportAnchorConflictMask(); mask != 0 {
			return overlayDiagSig{code: ovRejectViewportAnchorConflict, detail: mask},
				fmt.Errorf("%w: mask=0x%x", errOverlayViewportAnchorConflict, mask)
		}
		if mask := s.viewportPlacementConflictMask(); mask != 0 {
			return overlayDiagSig{code: ovRejectViewportPlacementConflict, detail: mask},
				fmt.Errorf("%w: mask=0x%x", errOverlayViewportPlacementConflict, mask)
		}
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
	if s.preserveFocus {
		if mask := s.preserveFocusConflictMask(); mask != 0 {
			return overlayDiagSig{code: ovRejectPreserveFocusConflict, detail: mask},
				fmt.Errorf("%w: mask=0x%x", errOverlayPreserveFocusConflict, mask)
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
	anchorViewportAlign
	anchorDeferKnown
	anchorDeferUnbound
	anchorSelfRejected
)

func (k anchorKind) isResolved() bool {
	return k == anchorResolved || k == anchorRootFallback || k == anchorModalViewportCenter || k == anchorViewportAlign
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

type snapBias uint8

const (
	snapStart snapBias = iota
	snapCenter
	snapEnd
)

type overlaySafeAxis struct {
	safeMin     float32
	safeMax     float32
	layoutAvail float32
	viewLimit   float32
}

type overlaySafeBox struct {
	x overlaySafeAxis
	y overlaySafeAxis
}

func roundLayoutExtent(v, scale float32) float32 {
	// Matches internal/layout's roundInto/roundf for a root node at origin 0.
	return float32(math.Floor(float64(v*scale+0.5))) / scale
}

func fitLayoutAvail(safeMin, safeMax, avail, sf float32) (float32, bool) {
	// IEEE-754 round-to-nearest-even bounds subtraction error to <= 0.5 ULP;
	// when safeMin <= safeMax/2, avail >= safeMin so one Nextafter32 step ensures
	// safeMin+avail <= safeMax (and for safeMin > safeMax/2, safeMax-safeMin is exact).
	if safeMin+avail > safeMax {
		avail = math.Nextafter32(avail, 0)
	}
	s := float64(sf)
	// Ensure a root panel sized to 100% of avail still fits inside [safeMin, safeMax]
	// after layout.Compute applies RoundingScale quantization.
	for range 4 {
		if !(avail > 0) {
			return 0, false
		}
		if safeMin+avail <= safeMax && safeMin+roundLayoutExtent(avail, sf) <= safeMax {
			return avail, true
		}
		next := math.Nextafter32(avail, 0)
		if px := math.Floor(float64(avail) * s); px >= 1 && px < float64(1<<24) {
			if cand := float32(px / s); cand < next {
				next = cand
			} else if px >= 2 {
				if cand := float32((px - 1) / s); cand < next {
					next = cand
				}
			}
		}
		avail = next
	}
	if avail > 0 && safeMin+avail <= safeMax && safeMin+roundLayoutExtent(avail, sf) <= safeMax {
		return avail, true
	}
	return 0, false
}

func safeAxisRange(viewDim, lowInset, highInset float32, physDim int, scale float32) overlaySafeAxis {
	view := clampNonNegFloat32(viewDim)
	if view == 0 {
		return overlaySafeAxis{}
	}
	sf := normalizeScale(scale)
	fullAvail, ok := fitLayoutAvail(0, view, view, sf)
	if !ok {
		fullAvail = view
	}
	full := overlaySafeAxis{safeMin: 0, safeMax: view, layoutAvail: fullAvail, viewLimit: view}
	low := clampNonNegFloat32(lowInset)
	high := clampNonNegFloat32(highInset)
	if low == 0 && high == 0 {
		return full
	}
	if physDim <= 0 {
		return full
	}
	s := float64(sf)
	lowNeed := math.Ceil(float64(low) * s)
	highNeed := math.Ceil(float64(high) * s)
	if math.IsNaN(lowNeed) || math.IsInf(lowNeed, 0) ||
		math.IsNaN(highNeed) || math.IsInf(highNeed, 0) ||
		math.IsInf(lowNeed+highNeed, 0) ||
		lowNeed+highNeed >= float64(physDim) {
		return full
	}
	loPx := int(lowNeed)
	hiPx := physDim - int(highNeed)
	safeMin := max(float32(0), float32(float64(loPx)/s))
	safeMax := min(view, float32(float64(hiPx)/s))
	avail, ok := fitLayoutAvail(safeMin, safeMax, safeMax-safeMin, sf)
	if !ok {
		return full
	}
	return overlaySafeAxis{safeMin: safeMin, safeMax: safeMax, layoutAvail: avail, viewLimit: view}
}

func resolveBoundSpan(lo, hi, size float32) (minP, maxP float32, ok bool) {
	if !isFinite(lo) || !isFinite(hi) || !isFinite(size) || size < 0 || lo >= hi {
		return 0, 0, false
	}
	if lo+size > hi {
		return 0, 0, false
	}
	maxP = hi - size
	if maxP+size > hi {
		maxP = math.Nextafter32(maxP, lo)
	}
	if maxP < lo {
		maxP = lo
	}
	return lo, maxP, true
}

func resolveTargetAxisBounds(axis overlaySafeAxis, size float32) (lo, hi float32) {
	if _, _, ok := resolveBoundSpan(axis.safeMin, axis.safeMax, size); ok {
		return axis.safeMin, axis.safeMax
	}
	return 0, axis.viewLimit
}

func targetSnapGrid(v float32, s float64, bias snapBias) int64 {
	scaled := float64(v) * s
	switch bias {
	case snapStart:
		return int64(math.Ceil(scaled))
	case snapEnd:
		return int64(math.Floor(scaled))
	default:
		return int64(math.Round(scaled))
	}
}

func findMinValidGrid(lo, hi int64, minPos float32, s float64) (int64, bool) {
	if lo > hi || float32(float64(hi)/s) < minPos {
		return 0, false
	}
	for lo < hi {
		mid := lo + (hi-lo)/2
		if float32(float64(mid)/s) >= minPos {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return lo, true
}

func findMaxValidGrid(lo, hi int64, maxPos, size, hiLimit float32, s float64) (int64, bool) {
	if lo > hi {
		return 0, false
	}
	if x := float32(float64(lo) / s); x > maxPos || x+size > hiLimit {
		return 0, false
	}
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		if x := float32(float64(mid) / s); x <= maxPos && x+size <= hiLimit {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo, true
}

func snapAxisInBounds(pos, size float32, axis overlaySafeAxis, scale float32, bias snapBias) float32 {
	minPos, maxPos, ok := resolveBoundSpan(axis.safeMin, axis.safeMax, size)
	hiLimit := axis.safeMax
	if !ok {
		minPos, maxPos, ok = resolveBoundSpan(0, axis.viewLimit, size)
		hiLimit = axis.viewLimit
		if !ok {
			return 0
		}
	}
	clamped := pos
	if !isFinite(clamped) || clamped < minPos {
		clamped = minPos
	} else if clamped > maxPos {
		clamped = maxPos
	}
	if clamped == 0 {
		clamped = 0
	}
	s := float64(normalizeScale(scale))
	const maxSafeGrid = float64(1 << 52)
	maxScaled := float64(maxPos) * s
	if maxScaled > maxSafeGrid || math.IsInf(maxScaled, 0) || math.IsNaN(maxScaled) {
		return clamped
	}
	loRaw := int64(math.Floor(float64(minPos) * s))
	hiRaw := int64(math.Ceil(float64(maxPos) * s))
	loG, okLo := findMinValidGrid(loRaw, hiRaw, minPos, s)
	hiG, okHi := findMaxValidGrid(loRaw, hiRaw, maxPos, size, hiLimit, s)
	if !okLo || !okHi || loG > hiG {
		return clamped
	}
	g0 := targetSnapGrid(clamped, s, bias)
	if g0 < loG {
		g0 = loG
	} else if g0 > hiG {
		g0 = hiG
	}
	return float32(float64(g0) / s)
}

func alignAxisPos(lo, hi, size float32, slot int8) (pos float32, bias snapBias) {
	switch slot {
	case -1:
		return lo, snapStart
	case 1:
		return hi - size, snapEnd
	default:
		return lo + (hi-lo-size)/2, snapCenter
	}
}

func viewportAlignSlots(align OverlayViewportAlign, rtl bool) (hSlot, vSlot int8) {
	switch align {
	case OverlayViewportTopStart:
		hSlot, vSlot = -1, -1
	case OverlayViewportTopCenter:
		hSlot, vSlot = 0, -1
	case OverlayViewportTopEnd:
		hSlot, vSlot = 1, -1
	case OverlayViewportCenterStart:
		hSlot, vSlot = -1, 0
	case OverlayViewportCenterEnd:
		hSlot, vSlot = 1, 0
	case OverlayViewportBottomStart:
		hSlot, vSlot = -1, 1
	case OverlayViewportBottomCenter:
		hSlot, vSlot = 0, 1
	case OverlayViewportBottomEnd:
		hSlot, vSlot = 1, 1
	default:
		hSlot, vSlot = 0, 0
	}
	if rtl {
		hSlot = -hSlot
	}
	return hSlot, vSlot
}

func computeViewportAlignedPlacement(
	align OverlayViewportAlign,
	panel Size,
	box overlaySafeBox,
	dir LayoutDirection,
	scale float32,
) Rect {
	xLo, xHi := resolveTargetAxisBounds(box.x, panel.Width)
	yLo, yHi := resolveTargetAxisBounds(box.y, panel.Height)
	hSlot, vSlot := viewportAlignSlots(align, dir == LayoutDirectionRightToLeft)
	rawX, biasX := alignAxisPos(xLo, xHi, panel.Width, hSlot)
	rawY, biasY := alignAxisPos(yLo, yHi, panel.Height, vSlot)
	return Rect{
		X:      snapAxisInBounds(rawX, panel.Width, box.x, scale, biasX),
		Y:      snapAxisInBounds(rawY, panel.Height, box.y, scale, biasY),
		Width:  panel.Width,
		Height: panel.Height,
	}
}

func computeOverlayPlacement(
	placement OverlayPlacement,
	trigger Rect,
	panel Size,
	gap float32,
	dir LayoutDirection,
	box overlaySafeBox,
	inheritBesideFlip bool,
	scale float32,
) (panelRect Rect, flippedH, flippedV bool) {
	gap = clampOverlayGap(gap)
	rtl := dir == LayoutDirectionRightToLeft
	xLo, xHi := resolveTargetAxisBounds(box.x, panel.Width)
	yLo, yHi := resolveTargetAxisBounds(box.y, panel.Height)
	var x, y float32
	switch placement {
	case OverlayBelow:
		x = alignHorizontalForDir(trigger, panel.Width, xLo, xHi, rtl)
		y, flippedV = placeVerticalWithFlip(trigger.Y+trigger.Height+gap, trigger.Y-gap-panel.Height, panel.Height, yLo, yHi)
	case OverlayAbove:
		x = alignHorizontalForDir(trigger, panel.Width, xLo, xHi, rtl)
		y, flippedV = placeVerticalWithFlip(trigger.Y-gap-panel.Height, trigger.Y+trigger.Height+gap, panel.Height, yLo, yHi)
	case OverlayBeside:
		x, flippedH = placeBesideWithFlip(trigger, panel.Width, gap, xLo, xHi, rtl, inheritBesideFlip)
		y = clampAxisInBounds(trigger.Y, panel.Height, yLo, yHi)
	default:
		x = alignHorizontalForDir(trigger, panel.Width, xLo, xHi, rtl)
		y = clampAxisInBounds(trigger.Y+trigger.Height+gap, panel.Height, yLo, yHi)
	}
	x = snapAxisInBounds(x, panel.Width, box.x, scale, snapCenter)
	y = snapAxisInBounds(y, panel.Height, box.y, scale, snapCenter)
	panelRect = Rect{X: x, Y: y, Width: panel.Width, Height: panel.Height}
	return panelRect, flippedH, flippedV
}

func alignHorizontalForDir(trigger Rect, panelW, lo, hi float32, rtl bool) float32 {
	x := trigger.X
	if rtl {
		x = trigger.X + trigger.Width - panelW
	}
	return clampAxisInBounds(x, panelW, lo, hi)
}

func placeVerticalWithFlip(primaryY, flipY, panelH, lo, hi float32) (y float32, flipped bool) {
	primaryFits := fitsAxisInBounds(primaryY, panelH, lo, hi)
	flipFits := fitsAxisInBounds(flipY, panelH, lo, hi)
	if !primaryFits && flipFits {
		return flipY, true
	}
	return clampAxisInBounds(primaryY, panelH, lo, hi), false
}

func placeBesideWithFlip(trigger Rect, panelW, gap, lo, hi float32, rtl, inheritFlip bool) (x float32, flipped bool) {
	rightX := trigger.X + trigger.Width + gap
	leftX := trigger.X - gap - panelW
	normalX, flipX := rightX, leftX
	if rtl {
		normalX, flipX = leftX, rightX
	}
	normalFits := fitsAxisInBounds(normalX, panelW, lo, hi)
	flipFits := fitsAxisInBounds(flipX, panelW, lo, hi)
	if inheritFlip && flipFits {
		return flipX, true
	}
	if normalFits {
		return normalX, false
	}
	if flipFits {
		return flipX, true
	}
	return clampAxisInBounds(normalX, panelW, lo, hi), false
}

func fitsAxisInBounds(pos, size, lo, hi float32) bool {
	return isFinite(pos) && isFinite(size) && size >= 0 && pos >= lo && pos+size <= hi
}

func clampAxisInBounds(pos, size, lo, hi float32) float32 {
	minP, maxP, ok := resolveBoundSpan(lo, hi, size)
	if !ok {
		return 0
	}
	if !isFinite(pos) || pos < minP {
		return minP
	}
	if pos > maxP {
		return maxP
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
	rc.meta.rovingExcluded = false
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

	t.applyNodeCommon(st, node, rc, nil, false, false, false, nil, migrated)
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
	if prevSpec.preserveFocus != ov.spec.preserveFocus {
		t.markDirty(node, dirtyStyle|dirtySemantics)
		t.actionsDirty = true
	}
	if prevSpec.layer != ov.spec.layer {
		t.sem.dirty = true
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

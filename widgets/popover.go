package widgets

import (
	"math"

	"github.com/linuxsong/ambi/core"
)

const defaultPopoverGap float32 = 4

// PopoverElement configures a non-modal anchored popup card backed by core.Overlay.
type PopoverElement struct {
	common                   commonConfig
	open                     bool
	content                  core.Element
	label                    string
	hasLabel                 bool
	description              string
	trigger                  *core.Ref
	anchorRef                *core.Ref
	anchorNode               core.NodeID
	anchorRect               core.Rect
	hasAnchorRect            bool
	position                 core.Point
	hasPosition              bool
	placement                core.OverlayPlacement
	gap                      float32
	hasGap                   bool
	matchWidth               bool
	dismissOnOutsideClick    bool
	hasDismissOnOutsideClick bool
	consumeOutsideClick      bool
	dismissOnEscape          bool
	hasDismissOnEscape       bool
	dismissOnHidden          bool
	dismissOnDisabled        bool
	focusOnOpen              bool
	restoreFocus             bool
	hasRestoreFocus          bool
	onDismiss                func(*core.Cx)
	onPlaced                 func(*core.Cx, core.PlacedOverlay)
}

type popoverProps struct {
	common                commonConfig
	open                  bool
	content               core.Element
	hasContent            bool
	label                 string
	hasLabel              bool
	description           string
	trigger               *core.Ref
	anchorRef             *core.Ref
	anchorNode            core.NodeID
	anchorRect            core.Rect
	hasAnchorRect         bool
	position              core.Point
	hasPosition           bool
	placement             core.OverlayPlacement
	gap                   float32
	matchWidth            bool
	dismissOnOutsideClick bool
	consumeOutsideClick   bool
	dismissOnEscape       bool
	dismissOnHidden       bool
	dismissOnDisabled     bool
	focusOnOpen           bool
	restoreFocus          bool
	onDismiss             func(*core.Cx)
	onPlaced              func(*core.Cx, core.PlacedOverlay)
}

// Popover returns a non-modal popup card builder.
//
// By default a Popover opens when rendered (use Open to control visibility),
// sits below its anchor with a 4 px gap, exposes RoleDialog (non-modal), and
// enables DismissOnOutsideClick and DismissOnEscape when OnDismiss is set.
func Popover() *PopoverElement {
	return &PopoverElement{
		open:      true,
		placement: core.OverlayBelow,
	}
}

// Open controls whether the popover overlay is mounted (default true).
func (e *PopoverElement) Open(open bool) *PopoverElement {
	if e == nil {
		return nil
	}
	e.open = open
	return e
}

// Content sets the element rendered inside the popover card.
func (e *PopoverElement) Content(content core.Element) *PopoverElement {
	if e == nil {
		return nil
	}
	e.content = content
	return e
}

// Label sets the explicit accessible label for the popover dialog.
func (e *PopoverElement) Label(label string) *PopoverElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Description sets the accessible description for the popover dialog.
func (e *PopoverElement) Description(description string) *PopoverElement {
	if e == nil {
		return nil
	}
	e.description = description
	return e
}

// Trigger binds the opening control reference for trigger-click suppression,
// focus restoration, and default anchoring when no explicit anchor is set.
func (e *PopoverElement) Trigger(r *core.Ref) *PopoverElement {
	if e == nil {
		return nil
	}
	e.trigger = r
	return e
}

func (e *PopoverElement) clearAnchor() {
	e.anchorRef = nil
	e.anchorNode = 0
	e.anchorRect = core.Rect{}
	e.hasAnchorRect = false
	e.position = core.Point{}
	e.hasPosition = false
}

// AnchorRef anchors the popover to the node bound to r, replacing any prior anchor.
func (e *PopoverElement) AnchorRef(r *core.Ref) *PopoverElement {
	if e == nil {
		return nil
	}
	e.clearAnchor()
	e.anchorRef = r
	return e
}

// AnchorNode anchors the popover to an explicit live NodeID, replacing any prior anchor.
func (e *PopoverElement) AnchorNode(id core.NodeID) *PopoverElement {
	if e == nil {
		return nil
	}
	e.clearAnchor()
	e.anchorNode = id
	return e
}

// AnchorRect places the popover relative to r in window coordinates, replacing any prior anchor.
func (e *PopoverElement) AnchorRect(r core.Rect) *PopoverElement {
	if e == nil {
		return nil
	}
	e.clearAnchor()
	e.anchorRect = r
	e.hasAnchorRect = true
	return e
}

// Position places the popover at a window-coordinate point, replacing any prior anchor.
func (e *PopoverElement) Position(p core.Point) *PopoverElement {
	if e == nil {
		return nil
	}
	e.clearAnchor()
	e.position = p
	e.hasPosition = true
	return e
}

// Placement selects the preferred side of the popover relative to its anchor.
func (e *PopoverElement) Placement(p core.OverlayPlacement) *PopoverElement {
	if e == nil {
		return nil
	}
	if p > core.OverlayBeside {
		p = core.OverlayBelow
	}
	e.placement = p
	return e
}

// Below prefers placing the popover below its anchor (default).
func (e *PopoverElement) Below() *PopoverElement {
	return e.Placement(core.OverlayBelow)
}

// Above prefers placing the popover above its anchor.
func (e *PopoverElement) Above() *PopoverElement {
	return e.Placement(core.OverlayAbove)
}

// Beside prefers placing the popover along the trailing edge of its anchor
// (right in LTR, left in RTL), flipping horizontally when needed.
func (e *PopoverElement) Beside() *PopoverElement {
	return e.Placement(core.OverlayBeside)
}

// Gap sets the logical pixel distance from the anchor (default 4).
func (e *PopoverElement) Gap(px float32) *PopoverElement {
	if e == nil {
		return nil
	}
	if math.IsNaN(float64(px)) || math.IsInf(float64(px), 0) || px < 0 {
		px = 0
	}
	e.gap = px
	e.hasGap = true
	return e
}

// MatchWidth constrains the popover minimum width to match its anchor width.
func (e *PopoverElement) MatchWidth(match bool) *PopoverElement {
	if e == nil {
		return nil
	}
	e.matchWidth = match
	return e
}

// DismissOnOutsideClick configures whether clicking outside invokes OnDismiss.
// Defaults to true when OnDismiss is non-nil.
func (e *PopoverElement) DismissOnOutsideClick(dismiss bool) *PopoverElement {
	if e == nil {
		return nil
	}
	e.dismissOnOutsideClick = dismiss
	e.hasDismissOnOutsideClick = true
	return e
}

// ConsumeOutsideClick configures whether an outside click is consumed rather
// than forwarded to the underlying element.
func (e *PopoverElement) ConsumeOutsideClick(consume bool) *PopoverElement {
	if e == nil {
		return nil
	}
	e.consumeOutsideClick = consume
	return e
}

// DismissOnEscape configures whether pressing Escape invokes OnDismiss.
// Defaults to true when OnDismiss is non-nil.
func (e *PopoverElement) DismissOnEscape(dismiss bool) *PopoverElement {
	if e == nil {
		return nil
	}
	e.dismissOnEscape = dismiss
	e.hasDismissOnEscape = true
	return e
}

// DismissOnHidden configures whether hiding the popover's anchor subtree
// invokes OnDismiss.
func (e *PopoverElement) DismissOnHidden(dismiss bool) *PopoverElement {
	if e == nil {
		return nil
	}
	e.dismissOnHidden = dismiss
	return e
}

// DismissOnDisabled configures whether disabling the popover's ancestor subtree
// invokes OnDismiss (default false). Ignored when OnDismiss is nil.
func (e *PopoverElement) DismissOnDisabled(dismiss bool) *PopoverElement {
	if e == nil {
		return nil
	}
	e.dismissOnDisabled = dismiss
	return e
}

// FocusOnOpen moves focus into the popover when it first opens. When true, it
// focuses the first focusable descendant in the popover (leaving focus
// unchanged if none exists).
func (e *PopoverElement) FocusOnOpen(focus bool) *PopoverElement {
	if e == nil {
		return nil
	}
	e.focusOnOpen = focus
	return e
}

// RestoreFocus controls whether focus returns to the trigger or prior node
// when the popover closes. Defaults to true when FocusOnOpen or Trigger is set.
func (e *PopoverElement) RestoreFocus(restore bool) *PopoverElement {
	if e == nil {
		return nil
	}
	e.restoreFocus = restore
	e.hasRestoreFocus = true
	return e
}

// OnDismiss sets the dismissal callback invoked by configured dismiss triggers.
func (e *PopoverElement) OnDismiss(fn func(*core.Cx)) *PopoverElement {
	if e == nil {
		return nil
	}
	e.onDismiss = fn
	return e
}

// OnPlaced observes the resolved overlay placement geometry after layout.
func (e *PopoverElement) OnPlaced(fn func(*core.Cx, core.PlacedOverlay)) *PopoverElement {
	if e == nil {
		return nil
	}
	e.onPlaced = fn
	return e
}

// Style appends custom styles onto the popover card.
func (e *PopoverElement) Style(styles ...core.Style) *PopoverElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the popover card.
func (e *PopoverElement) Paint(b core.PaintBindings) *PopoverElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the popover card node.
func (e *PopoverElement) Ref(r *core.Ref) *PopoverElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the popover card as privacy-sensitive.
func (e *PopoverElement) Private() *PopoverElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the popover card.
func (e *PopoverElement) ID(id string) *PopoverElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the popover shell.
func (e *PopoverElement) ScopeID(scope string) *PopoverElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the popover shell.
func (e *PopoverElement) Key(key string) *PopoverElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the popover shell.
func (e *PopoverElement) GlobalKey(key core.GlobalKey) *PopoverElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

func buildPopoverCardStyle(th *core.Theme) core.Style {
	return core.NewStyle().
		Column().
		Padding(12).
		DefaultBackground(core.ColorSurface).
		Border(1, core.ColorBorder).
		Radius(th.Radius).
		Elevation(core.ElevationFloating).
		TextColor(core.ColorText).
		FontSize(th.FontSize).
		Build()
}

func (e *PopoverElement) freezeProps() popoverProps {
	content, hasContent := core.SingleSlot(e.content)
	gap := defaultPopoverGap
	if e.hasPosition && !e.hasGap {
		gap = 0
	} else if e.hasGap {
		gap = sanitizeFinite(e.gap)
	}
	dismissOutside := e.onDismiss != nil
	if e.hasDismissOnOutsideClick {
		dismissOutside = e.dismissOnOutsideClick
	}
	dismissEsc := e.onDismiss != nil
	if e.hasDismissOnEscape {
		dismissEsc = e.dismissOnEscape
	}
	dismissHidden := e.dismissOnHidden
	dismissDisabled := e.dismissOnDisabled
	if e.onDismiss == nil {
		dismissOutside = false
		dismissEsc = false
		dismissHidden = false
		dismissDisabled = false
	}
	consumeOutside := e.consumeOutsideClick
	if !dismissOutside {
		consumeOutside = false
	}
	restoreFocus := e.focusOnOpen || e.trigger != nil
	if e.hasRestoreFocus {
		restoreFocus = e.restoreFocus
	}
	anchorRect := e.anchorRect
	if e.hasAnchorRect {
		anchorRect.X = sanitizeFinite(anchorRect.X)
		anchorRect.Y = sanitizeFinite(anchorRect.Y)
		anchorRect.Width = max(float32(0), sanitizeFinite(anchorRect.Width))
		anchorRect.Height = max(float32(0), sanitizeFinite(anchorRect.Height))
	}
	position := e.position
	if e.hasPosition {
		position.X = sanitizeFinite(position.X)
		position.Y = sanitizeFinite(position.Y)
	}
	anchorRef := e.anchorRef
	if anchorRef == nil && e.anchorNode == 0 && !e.hasAnchorRect && !e.hasPosition {
		anchorRef = e.trigger
	}
	return popoverProps{
		common:                e.common.freeze(),
		open:                  e.open,
		content:               content,
		hasContent:            hasContent,
		label:                 e.label,
		hasLabel:              e.hasLabel,
		description:           e.description,
		trigger:               e.trigger,
		anchorRef:             anchorRef,
		anchorNode:            e.anchorNode,
		anchorRect:            anchorRect,
		hasAnchorRect:         e.hasAnchorRect,
		position:              position,
		hasPosition:           e.hasPosition,
		placement:             e.placement,
		gap:                   gap,
		matchWidth:            e.matchWidth,
		dismissOnOutsideClick: dismissOutside,
		consumeOutsideClick:   consumeOutside,
		dismissOnEscape:       dismissEsc,
		dismissOnHidden:       dismissHidden,
		dismissOnDisabled:     dismissDisabled,
		focusOnOpen:           e.focusOnOpen,
		restoreFocus:          restoreFocus,
		onDismiss:             e.onDismiss,
		onPlaced:              e.onPlaced,
	}
}

// Element freezes the Popover builder into an immutable core.Element.
func (e *PopoverElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := e.freezeProps()
	if !p.open {
		return nil
	}
	spec := core.OverlaySpec{
		AnchorNode:            p.anchorNode,
		AnchorRef:             p.anchorRef,
		Placement:             p.placement,
		Gap:                   p.gap,
		MatchWidth:            p.matchWidth,
		OnPlaced:              p.onPlaced,
		DismissOnOutsideClick: p.dismissOnOutsideClick,
		ConsumeOutsideClick:   p.consumeOutsideClick,
		DismissOnEscape:       p.dismissOnEscape,
		DismissOnHidden:       p.dismissOnHidden,
		DismissOnDisabled:     p.dismissOnDisabled,
		FocusOnOpen:           p.focusOnOpen,
		RestoreFocus:          p.restoreFocus,
		TriggerRef:            p.trigger,
		OnDismiss:             p.onDismiss,
		Content: func(ocx *core.Cx) core.Element {
			var card *core.DivElement
			if p.hasContent {
				card = core.Div(p.content)
			} else {
				card = core.Div()
			}
			applyRootVisual(card, buildPopoverCardStyle(ocx.Theme()), p.common)
			sem := core.NewSemantics().Role(core.RoleDialog).Modal(false)
			if p.hasLabel {
				sem.Label(p.label)
			}
			if p.description != "" {
				sem.Description(p.description)
			}
			return core.WithSemantics(sem.Build(), card)
		},
	}
	if p.hasAnchorRect {
		r := p.anchorRect
		spec.AnchorRect = &r
	}
	if p.hasPosition {
		pt := p.position
		spec.Position = &pt
	}
	return applyShellIdentity(core.Overlay(spec), p.common.ident)
}

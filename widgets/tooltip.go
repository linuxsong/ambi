package widgets

import (
	"math"
	"time"

	"github.com/linuxsong/ambi/core"
)

const (
	defaultTooltipDelay         = 600 * time.Millisecond
	defaultTooltipGap   float32 = 6
)

var tooltipWrapStyle = core.NewStyle().Row().Shrink(0).AlignSelf(core.Start).Build()

// TooltipElement configures a hover-triggered passive tooltip anchored to child.
type TooltipElement struct {
	common    commonConfig
	text      string
	shortcut  string
	child     core.Element
	placement core.OverlayPlacement
	gap       float32
	hasGap    bool
	delay     time.Duration
	hasDelay  bool
	disabled  bool
}

type tooltipProps struct {
	common    commonConfig
	text      string
	shortcut  string
	child     core.Element
	placement core.OverlayPlacement
	gap       float32
	delay     time.Duration
	hasDelay  bool
	disabled  bool
}

// Tooltip returns a passive tooltip builder wrapping child.
//
// Tooltips are currently pointer-hover triggered via core.Overlay with
// PassThrough enabled; keyboard focus-triggered tooltips will attach later
// without changing this constructor signature (D4725). The wrapper container
// never steals focus or intercepts child interactions.
//
// An already-open tooltip closes reliably even when clicking a child control
// that consumes PointerDown (returning true), via OverlaySpec.DismissOnOutsideClick.
// Cancelling a pending hover delay when a child consumes PointerDown and
// passive hover tooltips over disabled children require core pointer-routing
// primitives not present in this phase and are deferred.
func Tooltip(text string, child core.Element) *TooltipElement {
	return &TooltipElement{
		text:      text,
		child:     child,
		placement: core.OverlayAbove,
	}
}

// Shortcut sets an optional keyboard shortcut hint formatted alongside text
// using the active Widget StringSet's TooltipShortcut formatter.
func (e *TooltipElement) Shortcut(shortcut string) *TooltipElement {
	if e == nil {
		return nil
	}
	e.shortcut = shortcut
	return e
}

// Placement selects the preferred side of the tooltip relative to child.
// Out-of-range values normalize to core.OverlayAbove.
func (e *TooltipElement) Placement(p core.OverlayPlacement) *TooltipElement {
	if e == nil {
		return nil
	}
	if p > core.OverlayBeside {
		p = core.OverlayAbove
	}
	e.placement = p
	return e
}

// Gap sets the logical pixel distance between child and the tooltip bubble
// (default 6). Negative or non-finite values clamp to 0.
func (e *TooltipElement) Gap(px float32) *TooltipElement {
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

// Delay sets how long the pointer must rest over child before the tooltip
// appears (default 600ms). Values <= 0 show the tooltip immediately on hover.
func (e *TooltipElement) Delay(d time.Duration) *TooltipElement {
	if e == nil {
		return nil
	}
	if d < 0 {
		d = 0
	}
	e.delay = d
	e.hasDelay = true
	return e
}

// Disabled suppresses the tooltip while leaving child interactive.
func (e *TooltipElement) Disabled(disabled bool) *TooltipElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// Style appends custom styles onto the tooltip bubble.
func (e *TooltipElement) Style(styles ...core.Style) *TooltipElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the tooltip bubble.
func (e *TooltipElement) Paint(b core.PaintBindings) *TooltipElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the tooltip bubble node while it is visible.
func (e *TooltipElement) Ref(r *core.Ref) *TooltipElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the tooltip bubble as privacy-sensitive.
func (e *TooltipElement) Private() *TooltipElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the tooltip bubble.
func (e *TooltipElement) ID(id string) *TooltipElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the tooltip shell.
func (e *TooltipElement) ScopeID(scope string) *TooltipElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the tooltip shell.
func (e *TooltipElement) Key(key string) *TooltipElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the tooltip shell.
func (e *TooltipElement) GlobalKey(key core.GlobalKey) *TooltipElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

type tooltipComp struct {
	props     core.ReadSource[tooltipProps]
	open      *core.State[bool]
	enabled   *core.Computed[bool]
	hovered   bool
	unmounted bool
	gen       uint64
	timer     core.TimerHandle
}

func newTooltipComp(ic *core.InitContext, props core.ReadSource[tooltipProps]) *tooltipComp {
	c := &tooltipComp{
		props: props,
		open:  core.NewState(false),
		enabled: core.NewComputed(func(rc core.ReadContext) bool {
			p := props.Get(rc)
			return !p.disabled && (p.text != "" || p.shortcut != "")
		}),
	}
	core.Effect(ic, func(cx *core.Cx) func() {
		if !c.enabled.Get(cx) {
			c.hovered = false
			c.cancelAndHide()
		}
		return nil
	})
	return c
}

func (c *tooltipComp) OnUnmount() {
	c.unmounted = true
	c.hovered = false
	c.gen++
	// core cancels owner-scoped Cx.After timers automatically on node teardown.
	c.timer = core.TimerHandle{}
}

func (c *tooltipComp) cancelPending() {
	c.gen++
	c.timer.Stop()
	c.timer = core.TimerHandle{}
}

func (c *tooltipComp) cancelAndHide() {
	c.cancelPending()
	if c.open.Peek() {
		c.open.Set(false)
	}
}

func (c *tooltipComp) scheduleOpen(cx *core.Cx) {
	p := c.props.Peek()
	if c.unmounted || !c.enabled.Peek() {
		return
	}
	c.cancelPending()
	if p.hasDelay && p.delay <= 0 {
		c.open.Set(true)
		return
	}
	delay := defaultTooltipDelay
	if p.hasDelay {
		delay = p.delay
	}
	gen := c.gen
	c.timer = cx.After(delay, func(*core.Cx) {
		if c.unmounted || c.gen != gen || !c.hovered || !c.enabled.Peek() {
			return
		}
		c.timer = core.TimerHandle{}
		c.open.Set(true)
	})
}

func (c *tooltipComp) handlePointer(cx *core.Cx, ev core.PointerEvent) bool {
	switch ev.Phase {
	case core.PointerEnter:
		if ev.Type != core.PointerTouch && ev.Buttons == 0 {
			c.hovered = true
			c.scheduleOpen(cx)
		}
	case core.PointerLeave, core.PointerDown, core.PointerCancel:
		c.hovered = false
		c.cancelAndHide()
	default:
	}
	return false
}

func buildTooltipBubbleStyle(th *core.Theme) core.Style {
	fontSize := max(th.FontSize-2, float32(11))
	return core.NewStyle().
		Row().AlignItems(core.Center).
		PaddingX(8).PaddingY(4).
		MaxWidth(320).
		DefaultBackground(core.ColorSurface).
		Border(1, core.ColorBorder).
		Radius(th.RadiusSmall).
		Elevation(core.ElevationFloating).
		TextColor(core.ColorText).
		FontSize(fontSize).
		Build()
}

func formatTooltipLabel(s *stringSetData, text, shortcut string) string {
	if shortcut == "" {
		return text
	}
	if s != nil && s.tooltipShortcut != nil {
		if out := s.tooltipShortcut(text, shortcut); out != "" {
			return out
		}
	}
	return defaultTooltipShortcut(text, shortcut)
}

func (c *tooltipComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	var ov core.Element
	if c.open.Get(cx) && c.enabled.Get(cx) {
		ov = core.Overlay(core.OverlaySpec{
			Placement:             p.placement,
			Gap:                   p.gap,
			PassThrough:           true,
			DismissOnOutsideClick: true,
			ConsumeOutsideClick:   false,
			DismissOnHidden:       true,
			DismissOnDisabled:     true,
			OnDismiss: func(*core.Cx) {
				c.hovered = false
				c.cancelAndHide()
			},
			Content: func(ocx *core.Cx) core.Element {
				formatted := formatTooltipLabel(readStrings(ocx), p.text, p.shortcut)
				if formatted == "" {
					return nil
				}
				bubble := core.Div(core.Text(formatted))
				applyRootVisual(bubble, buildTooltipBubbleStyle(ocx.Theme()), p.common)
				sem := core.NewSemantics().Role(core.RoleTooltip).Label(formatted).Build()
				return core.WithSemantics(sem, bubble)
			},
		})
	}
	return core.Div(p.child, ov).Style(tooltipWrapStyle).OnPointer(c.handlePointer)
}

// Element freezes the Tooltip builder into an immutable core.Element.
func (e *TooltipElement) Element() core.Element {
	if e == nil {
		return nil
	}
	child, ok := core.SingleSlot(e.child)
	if !ok {
		return child
	}
	gap := defaultTooltipGap
	if e.hasGap {
		gap = sanitizeFinite(e.gap)
	}
	p := tooltipProps{
		common:    e.common.freeze(),
		text:      e.text,
		shortcut:  e.shortcut,
		child:     child,
		placement: e.placement,
		gap:       gap,
		delay:     e.delay,
		hasDelay:  e.hasDelay,
		disabled:  e.disabled,
	}
	el := core.MountWith(p, newTooltipComp)
	return applyShellIdentity(el, p.common.ident)
}

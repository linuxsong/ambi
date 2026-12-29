package widgets

import (
	"strconv"

	"github.com/linuxsong/ambi/core"
)

// BadgeTone selects the semantic fill and foreground color pair of a Badge.
type BadgeTone uint8

const (
	// BadgeDanger draws a high-contrast danger badge (default).
	BadgeDanger BadgeTone = iota
	// BadgeAccent draws an accent-colored badge.
	BadgeAccent
	// BadgeSuccess draws a positive/success badge.
	BadgeSuccess
	// BadgeWarning draws a cautionary/warning badge.
	BadgeWarning
	// BadgeNeutral draws a subdued neutral badge.
	BadgeNeutral
)

// BadgePlacement selects which logical corner of Badged's target receives the badge.
type BadgePlacement uint8

const (
	// BadgeTopEnd anchors the badge to the top logical-end corner (default).
	BadgeTopEnd BadgePlacement = iota
	// BadgeTopStart anchors the badge to the top logical-start corner.
	BadgeTopStart
	// BadgeBottomEnd anchors the badge to the bottom logical-end corner.
	BadgeBottomEnd
	// BadgeBottomStart anchors the badge to the bottom logical-start corner.
	BadgeBottomStart
)

type badgeKind uint8

const (
	badgeKindDot badgeKind = iota
	badgeKindCount
	badgeKindText
)

var (
	badgeDotBaseStyle   = core.NewStyle().Width(8).Height(8).Radius(4).Shrink(0).Build()
	badgedRootBaseStyle = core.NewStyle().AlignSelf(core.Start).Build()
)

// BadgeElement configures a dot, count, or short text badge.
type BadgeElement struct {
	common   commonConfig
	kind     badgeKind
	count    int
	maxVal   int
	showZero bool
	text     string
	tone     BadgeTone
	label    string
	hasLabel bool
}

type badgeProps struct {
	common   commonConfig
	kind     badgeKind
	count    int
	maxVal   int
	showZero bool
	text     string
	tone     BadgeTone
	label    string
	hasLabel bool
}

// Badge returns a small decorative dot badge builder.
func Badge() *BadgeElement {
	return &BadgeElement{kind: badgeKindDot}
}

// BadgeCount returns a numeric pill badge builder. It always returns a non-nil
// builder; visibility (hidden when count < 0, or count == 0 unless ShowZero)
// is evaluated at Element().
func BadgeCount(count int) *BadgeElement {
	return &BadgeElement{kind: badgeKindCount, count: count}
}

// BadgeText returns a short text pill badge builder (defaults to BadgeNeutral).
func BadgeText(text string) *BadgeElement {
	return &BadgeElement{kind: badgeKindText, text: text, tone: BadgeNeutral}
}

// Tone sets the badge semantic color tone; unknown tones fall back to BadgeDanger.
func (e *BadgeElement) Tone(tone BadgeTone) *BadgeElement {
	if e == nil {
		return nil
	}
	if tone > BadgeNeutral {
		tone = BadgeDanger
	}
	e.tone = tone
	return e
}

// Max sets the maximum displayed count before overflowing (<= 0 defaults to 99).
func (e *BadgeElement) Max(limit int) *BadgeElement {
	if e == nil {
		return nil
	}
	e.maxVal = limit
	return e
}

// ShowZero controls whether BadgeCount(0) renders instead of hiding.
func (e *BadgeElement) ShowZero(show bool) *BadgeElement {
	if e == nil {
		return nil
	}
	e.showZero = show
	return e
}

// Label sets the explicit accessible label for the badge.
func (e *BadgeElement) Label(label string) *BadgeElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Style appends custom styles onto the badge root.
func (e *BadgeElement) Style(styles ...core.Style) *BadgeElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the badge root.
func (e *BadgeElement) Paint(b core.PaintBindings) *BadgeElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the badge root node.
func (e *BadgeElement) Ref(r *core.Ref) *BadgeElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the badge root as privacy-sensitive.
func (e *BadgeElement) Private() *BadgeElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the badge root.
func (e *BadgeElement) ID(id string) *BadgeElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the badge shell.
func (e *BadgeElement) ScopeID(scope string) *BadgeElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the badge shell.
func (e *BadgeElement) Key(key string) *BadgeElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the badge shell.
func (e *BadgeElement) GlobalKey(key core.GlobalKey) *BadgeElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

func (e *BadgeElement) freeze() badgeProps {
	return badgeProps{
		common:   e.common.freeze(),
		kind:     e.kind,
		count:    e.count,
		maxVal:   e.maxVal,
		showZero: e.showZero,
		text:     e.text,
		tone:     e.tone,
		label:    e.label,
		hasLabel: e.hasLabel,
	}
}

func badgeVisible(p *badgeProps) bool {
	if p.kind != badgeKindCount {
		return true
	}
	return p.count > 0 || (p.count == 0 && p.showZero)
}

func badgeToneColors(tone BadgeTone) (bg, fg core.Color) {
	switch tone {
	case BadgeAccent:
		return core.ColorAccentFill, core.ColorAccentText
	case BadgeSuccess:
		return core.ColorSuccessFill, core.White
	case BadgeWarning:
		return core.ColorWarningFill, core.White
	case BadgeNeutral:
		return core.ColorSurfaceActive, core.ColorText
	default:
		return core.ColorDangerFill, core.ColorDangerText
	}
}

func badgeDisplayText(cx *core.Cx, p *badgeProps) string {
	switch p.kind {
	case badgeKindCount:
		limit := p.maxVal
		if limit <= 0 {
			limit = 99
		}
		if p.count > limit {
			return formatBadgeOverflow(readStrings(cx), limit)
		}
		return strconv.Itoa(p.count)
	case badgeKindText:
		return p.text
	default:
		return ""
	}
}

func buildBadgeVisualStyle(cx *core.Cx, p *badgeProps, displayText string, attached bool, placement BadgePlacement, dx, dy float32) core.Style {
	bg, fg := badgeToneColors(p.tone)
	sb := core.NewStyle()
	if attached {
		applyBadgePlacement(sb.Absolute(), placement, dx, dy)
	}
	if p.kind == badgeKindDot {
		sb.Apply(badgeDotBaseStyle).Background(bg)
		return sb.Build()
	}
	m := resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale())
	fontSize := max(m.fontSize-3, 11)
	padX := float32(5)
	if p.kind == badgeKindText {
		padX = 6
	}
	if displayText == "" {
		padX = 0
	}
	sb.Row().AlignItems(core.Center).JustifyContent(core.Center).
		MinHeight(m.badgeMinSize).MinWidth(m.badgeMinSize).PaddingX(padX).Radius(999).Shrink(0).
		Background(bg).TextColor(fg).FontSize(fontSize).Bold()
	return sb.Build()
}

func applyBadgePlacement(sb *core.StyleBuilder, placement BadgePlacement, dx, dy float32) {
	const cornerOutset float32 = -4
	switch placement {
	case BadgeTopStart:
		sb.Top(cornerOutset + dy).InsetStart(cornerOutset + dx)
	case BadgeBottomEnd:
		sb.Bottom(cornerOutset - dy).InsetEnd(cornerOutset - dx)
	case BadgeBottomStart:
		sb.Bottom(cornerOutset - dy).InsetStart(cornerOutset + dx)
	default:
		sb.Top(cornerOutset + dy).InsetEnd(cornerOutset - dx)
	}
}

func buildBadgeElement(cx *core.Cx, p *badgeProps, attached bool, placement BadgePlacement, dx, dy float32) core.Element {
	displayText := badgeDisplayText(cx, p)
	defStyle := buildBadgeVisualStyle(cx, p, displayText, attached, placement, dx, dy)
	var d *core.DivElement
	if displayText != "" {
		d = core.Div(core.Text(displayText))
	} else {
		d = core.Div()
	}
	applyRootVisual(d, defStyle, p.common)

	if attached {
		if p.label != "" {
			sem := core.NewSemantics().Role(core.RoleText).Label(p.label).ExcludeDescendants(true).Build()
			return core.IgnorePointer(core.WithSemantics(sem, d))
		}
		return core.IgnorePointer(core.WithSemantics(hiddenSem, d))
	}

	if p.hasLabel && p.label == "" {
		return core.WithSemantics(hiddenSem, d)
	}
	if p.label != "" {
		sem := core.NewSemantics().Role(core.RoleText).Label(p.label).ExcludeDescendants(true).Build()
		return core.WithSemantics(sem, d)
	}
	if displayText == "" {
		return core.WithSemantics(hiddenSem, d)
	}
	if p.common.ident.id != "" {
		sem := core.NewSemantics().Role(core.RoleText).Label(displayText).ExcludeDescendants(true).Build()
		return core.WithSemantics(sem, d)
	}
	// Anonymous badge with visible text relies on transparent Div splicing to export a single RoleText node.
	return d
}

// Element freezes the badge builder into an immutable core.Element, returning
// nil when a count badge is hidden.
func (e *BadgeElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := e.freeze()
	if !badgeVisible(&p) {
		return nil
	}
	el := core.Func(func(cx *core.Cx) core.Element {
		return buildBadgeElement(cx, &p, false, BadgeTopEnd, 0, 0)
	})
	return applyShellIdentity(el, p.common.ident)
}

// BadgedElement overlays a Badge onto a logical corner of a target element.
type BadgedElement struct {
	common    commonConfig
	target    core.Element
	badge     *BadgeElement
	placement BadgePlacement
	offsetX   float32
	offsetY   float32
}

type badgedProps struct {
	common    commonConfig
	target    core.Element
	badge     badgeProps
	hasBadge  bool
	placement BadgePlacement
	offsetX   float32
	offsetY   float32
}

// Badged attaches badge onto target without clipping or unmounting target when
// badge visibility toggles.
func Badged(target core.Element, badge *BadgeElement) *BadgedElement {
	return &BadgedElement{
		target: target,
		badge:  badge,
	}
}

// Placement selects which logical corner receives the badge; unknown values
// normalize to BadgeTopEnd.
func (e *BadgedElement) Placement(p BadgePlacement) *BadgedElement {
	if e == nil {
		return nil
	}
	if p > BadgeBottomStart {
		p = BadgeTopEnd
	}
	e.placement = p
	return e
}

// Offset shifts the attached badge in logical pixels (non-finite values normalize to 0).
func (e *BadgedElement) Offset(dx, dy float32) *BadgedElement {
	if e == nil {
		return nil
	}
	e.offsetX = sanitizeFinite(dx)
	e.offsetY = sanitizeFinite(dy)
	return e
}

// Style appends custom styles onto the Badged wrapper root.
func (e *BadgedElement) Style(styles ...core.Style) *BadgedElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the Badged wrapper root.
func (e *BadgedElement) Paint(b core.PaintBindings) *BadgedElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the Badged wrapper root node.
func (e *BadgedElement) Ref(r *core.Ref) *BadgedElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the Badged wrapper root as privacy-sensitive.
func (e *BadgedElement) Private() *BadgedElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the Badged wrapper root.
func (e *BadgedElement) ID(id string) *BadgedElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the Badged shell.
func (e *BadgedElement) ScopeID(scope string) *BadgedElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the Badged shell.
func (e *BadgedElement) Key(key string) *BadgedElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the Badged shell.
func (e *BadgedElement) GlobalKey(key core.GlobalKey) *BadgedElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

// Element freezes the Badged builder into an immutable core.Element, returning
// nil when target is empty.
func (e *BadgedElement) Element() core.Element {
	if e == nil {
		return nil
	}
	target, ok := core.SingleSlot(e.target)
	if !ok {
		return nil
	}
	var bp badgeProps
	hasBadge := false
	if e.badge != nil {
		bp = e.badge.freeze()
		hasBadge = badgeVisible(&bp)
	}
	p := badgedProps{
		common:    e.common.freeze(),
		target:    target,
		badge:     bp,
		hasBadge:  hasBadge,
		placement: e.placement,
		offsetX:   e.offsetX,
		offsetY:   e.offsetY,
	}
	el := core.Func(func(cx *core.Cx) core.Element {
		var attached core.Element
		if p.hasBadge {
			attached = applyShellIdentity(
				buildBadgeElement(cx, &p.badge, true, p.placement, p.offsetX, p.offsetY),
				p.badge.common.ident,
			)
		}
		d := core.Div(p.target, attached)
		return applyRootVisual(d, badgedRootBaseStyle, p.common)
	})
	return applyShellIdentity(el, p.common.ident)
}

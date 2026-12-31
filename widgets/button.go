package widgets

import "github.com/linuxsong/ambi/core"

type buttonEmphasis uint8

const (
	buttonEmphasisDefault buttonEmphasis = iota
	buttonEmphasisSubtle
	buttonEmphasisPrimary
)

type buttonState uint8

const (
	buttonStatePlain buttonState = iota
	buttonStateToggleOff
	buttonStateToggleOn
)

var (
	btnTextTruncateStyle = core.NewStyle().Truncate().Build()
	loadingOverlayStyle  = core.NewStyle().Absolute().Inset(0).Row().AlignItems(core.Center).JustifyContent(core.Center).Build()
)

// ButtonElement configures a push, toggle, or icon button.
type ButtonElement struct {
	common      commonConfig
	text        string
	leading     core.Element
	content     core.Element
	iconOnly    bool
	emphasis    buttonEmphasis
	state       buttonState
	destructive bool
	loading     bool
	disabled    bool
	onClick     func(*core.Cx)
	onToggle    func(*core.Cx, bool)
	action      core.ActionCall
	label       string
	hasLabel    bool
}

type buttonProps struct {
	common      commonConfig
	text        string
	leading     core.Element
	hasLeading  bool
	content     core.Element
	hasContent  bool
	iconOnly    bool
	emphasis    buttonEmphasis
	state       buttonState
	destructive bool
	loading     bool
	disabled    bool
	onClick     func(*core.Cx)
	onToggle    func(*core.Cx, bool)
	action      core.ActionCall
	label       string
	hasLabel    bool
}

// Button returns a push button builder displaying text.
func Button(text string) *ButtonElement {
	return &ButtonElement{text: text}
}

// IconButton returns a square icon-only button builder with an explicit accessible label.
func IconButton(icon core.Element, label string) *ButtonElement {
	return &ButtonElement{
		leading:  icon,
		iconOnly: true,
		label:    label,
		hasLabel: true,
	}
}

// Leading sets a single leading element (such as an icon) placed before the text or content.
func (e *ButtonElement) Leading(el core.Element) *ButtonElement {
	if e == nil {
		return nil
	}
	e.leading = el
	return e
}

// Content sets a custom single-slot body element replacing default text.
func (e *ButtonElement) Content(el core.Element) *ButtonElement {
	if e == nil {
		return nil
	}
	e.content = el
	return e
}

// Primary selects high-emphasis primary styling (last-wins with Subtle).
func (e *ButtonElement) Primary() *ButtonElement {
	if e == nil {
		return nil
	}
	e.emphasis = buttonEmphasisPrimary
	return e
}

// Subtle selects borderless low-emphasis styling (last-wins with Primary).
func (e *ButtonElement) Subtle() *ButtonElement {
	if e == nil {
		return nil
	}
	e.emphasis = buttonEmphasisSubtle
	return e
}

// Destructive marks the button as performing a destructive action (orthogonal to Primary/Subtle).
func (e *ButtonElement) Destructive() *ButtonElement {
	if e == nil {
		return nil
	}
	e.destructive = true
	return e
}

// Loading toggles loading mode: preserves exact button dimensions with an
// invisible non-interactive ghost body, centers an off-flow foreground Spinner,
// publishes Busy(true), excludes descendants, and blocks activation.
func (e *ButtonElement) Loading(loading bool) *ButtonElement {
	if e == nil {
		return nil
	}
	e.loading = loading
	return e
}

// Disabled disables the button and removes it from focus order.
func (e *ButtonElement) Disabled(disabled bool) *ButtonElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// Checked turns the button into a controlled toggle button reflecting checked.
func (e *ButtonElement) Checked(checked bool) *ButtonElement {
	if e == nil {
		return nil
	}
	if checked {
		e.state = buttonStateToggleOn
	} else {
		e.state = buttonStateToggleOff
	}
	return e
}

// OnClick sets the primary click callback (runs before OnToggle and Action).
func (e *ButtonElement) OnClick(fn func(*core.Cx)) *ButtonElement {
	if e == nil {
		return nil
	}
	e.onClick = fn
	return e
}

// OnToggle sets the toggle callback receiving the requested next checked state.
func (e *ButtonElement) OnToggle(fn func(*core.Cx, bool)) *ButtonElement {
	if e == nil {
		return nil
	}
	e.onToggle = fn
	return e
}

// Action attaches a trigger ActionCall (runs after OnClick and OnToggle).
func (e *ButtonElement) Action(call core.ActionCall) *ButtonElement {
	if e == nil {
		return nil
	}
	e.action = call
	return e
}

// Label sets the explicit accessible label, suppressing collectText fallback even when empty.
func (e *ButtonElement) Label(label string) *ButtonElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Style appends custom styles onto the button root.
func (e *ButtonElement) Style(styles ...core.Style) *ButtonElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the button root.
func (e *ButtonElement) Paint(b core.PaintBindings) *ButtonElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the button root node.
func (e *ButtonElement) Ref(r *core.Ref) *ButtonElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the button root as privacy-sensitive.
func (e *ButtonElement) Private() *ButtonElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the button root.
func (e *ButtonElement) ID(id string) *ButtonElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the button shell.
func (e *ButtonElement) ScopeID(scope string) *ButtonElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the button shell.
func (e *ButtonElement) Key(key string) *ButtonElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the button shell.
func (e *ButtonElement) GlobalKey(key core.GlobalKey) *ButtonElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

func buttonPalette(th *core.Theme, p *buttonProps, subtle bool, sb *core.StyleBuilder) (hover, active core.Color) {
	hover, active = core.ColorSurfaceHover, core.ColorSurfaceActive
	switch {
	case p.destructive && !subtle:
		sb.Background(core.ColorDangerFill).BorderColor(core.ColorDangerFill).TextColor(core.ColorDangerText)
		hover, active = core.ColorDangerHover, core.ColorDangerActive
	case p.destructive && subtle:
		sb.TextColor(core.ColorDanger)
	case p.emphasis == buttonEmphasisPrimary:
		sb.Background(core.ColorAccentFill).BorderColor(core.ColorAccentFill).TextColor(core.ColorAccentText)
		hover, active = core.ColorAccentHover, core.ColorAccentActive
	}
	if p.state != buttonStateToggleOn {
		return hover, active
	}
	if p.destructive {
		baseSurface := blendOver(th.Surface.Resolve(th), th.Background.Resolve(th))
		if baseSurface.A == 0 {
			baseSurface = core.White.Resolve(th)
		}
		danger := th.Danger.Resolve(th)
		sb.Background(blendOver(danger.WithAlpha(0.12), baseSurface).Color()).TextColor(core.ColorDanger)
		if !subtle {
			sb.BorderColor(core.ColorDanger)
		}
		return blendOver(danger.WithAlpha(0.16), baseSurface).Color(), core.ColorSurfaceActive
	}
	sb.Background(core.ColorSelection).TextColor(core.ColorText)
	if !subtle {
		sb.BorderColor(core.ColorAccent)
	}
	return core.ColorSelection, core.ColorSurfaceActive
}

func buildButtonStyle(th *core.Theme, m controlMetrics, p *buttonProps) core.Style {
	subtle := p.emphasis == buttonEmphasisSubtle
	isIconSquare := p.iconOnly && !p.hasContent && p.text == ""

	sb := core.NewStyle().
		Row().AlignItems(core.Center).JustifyContent(core.Center).
		MinHeight(m.minHeight).Radius(m.radius).
		TextColor(core.ColorText).FontSize(m.fontSize).Shrink(0)
	if isIconSquare {
		sb.Width(m.minHeight).PaddingX(0)
	} else if subtle {
		sb.PaddingX(m.subtlePadX)
	} else {
		sb.PaddingX(m.buttonPadX)
	}
	if !subtle {
		sb.Border(1, core.ColorBorder).DefaultBackground(core.ColorSurface)
	}
	if p.hasLeading && (p.hasContent || p.text != "") {
		sb.Gap(m.gap)
	}

	hover, active := buttonPalette(th, p, subtle, sb)
	if p.loading || p.disabled {
		sb.Cursor(core.CursorDefault)
	} else {
		sb.Cursor(core.CursorPointer)
	}
	if !p.loading {
		sb.HoverFunc(func(s *core.StyleBuilder) { s.Background(hover) }).
			ActiveFunc(func(s *core.StyleBuilder) { s.Background(active) })
	}
	sb.FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
		DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5).Cursor(core.CursorDefault) })
	return sb.Build()
}

func buildButtonBody(p *buttonProps) []core.Element {
	var body []core.Element
	if p.hasLeading {
		body = append(body, p.leading)
	}
	if p.hasContent {
		body = append(body, p.content)
		return body
	}
	if p.text != "" {
		body = append(body, core.Text(p.text).Style(btnTextTruncateStyle))
	}
	return body
}

func buildButtonSemantics(cx *core.Cx, p *buttonProps) core.Semantics {
	sem := core.NewSemantics().Role(core.RoleButton)
	switch p.state {
	case buttonStatePlain:
	case buttonStateToggleOff:
		sem.Checked(core.TriStateFalse)
	case buttonStateToggleOn:
		sem.Checked(core.TriStateTrue)
	}
	if p.loading {
		sem.Busy(true).ExcludeDescendants(true)
	}
	switch {
	case p.hasLabel:
		sem.Label(p.label)
	case p.text != "":
		sem.Label(p.text)
	case p.loading && p.hasContent:
		sem.Label(readStrings(cx).loading)
	}
	return sem.Build()
}

// Element freezes the Button builder into an immutable core.Element.
func (e *ButtonElement) Element() core.Element {
	if e == nil {
		return nil
	}
	leading, hasLeading := core.SingleSlot(e.leading)
	content, hasContent := core.SingleSlot(e.content)
	p := buttonProps{
		common:      e.common.freeze(),
		text:        e.text,
		leading:     leading,
		hasLeading:  hasLeading,
		content:     content,
		hasContent:  hasContent,
		iconOnly:    e.iconOnly,
		emphasis:    e.emphasis,
		state:       e.state,
		destructive: e.destructive,
		loading:     e.loading,
		disabled:    e.disabled,
		onClick:     e.onClick,
		onToggle:    e.onToggle,
		action:      e.action,
		label:       e.label,
		hasLabel:    e.hasLabel,
	}
	el := core.Func(func(cx *core.Cx) core.Element {
		th := cx.Theme()
		m := resolveControlMetrics(th, cx.ControlSize(), cx.TextScale())
		body := buildButtonBody(&p)

		var d *core.DivElement
		if p.loading {
			ghostSB := core.NewStyle().Row().AlignItems(core.Center).JustifyContent(core.Center).
				Opacity(0).Shrink(1).MinWidth(0)
			if len(body) > 1 {
				ghostSB.Gap(m.gap)
			}
			ghost := core.IgnorePointer(core.Div(body...).ExcludeFocus(true).Style(ghostSB.Build()))
			overlay := core.IgnorePointer(core.WithSemantics(hiddenSem,
				core.Div(spinnerInheritTextColor(m.spinnerSize)).Style(loadingOverlayStyle)))
			d = core.Div(ghost, overlay).BlockActivation(true)
		} else {
			d = core.Div(body...)
		}

		d.Disabled(p.disabled).Focusable(!p.disabled)
		if p.onClick != nil || p.onToggle != nil {
			nextChecked := p.state != buttonStateToggleOn
			d.OnClick(func(ecx *core.Cx) {
				if p.onClick != nil {
					p.onClick(ecx)
				}
				if p.onToggle != nil {
					p.onToggle(ecx, nextChecked)
				}
			})
		}
		if hasActionCall(p.action) {
			d.Action(p.action)
		}
		defStyle := buildButtonStyle(th, m, &p)
		if p.loading && len(p.common.styles) > 0 {
			userStyle := core.NewStyle().Apply(p.common.styles...).Build()
			stripped := core.PreparePartStyle(
				core.PartStyle{Base: defStyle},
				core.PartStyle{Base: userStyle},
				core.PartSkipHoverActive,
			)
			d.Style(stripped)
			if p.common.hasPaint {
				d.Paint(p.common.paint)
			}
			applyRootIdentity(d, p.common.ident)
		} else {
			applyRootVisual(d, defStyle, p.common)
		}
		return core.WithSemantics(buildButtonSemantics(cx, &p), d)
	})
	return applyShellIdentity(el, p.common.ident)
}

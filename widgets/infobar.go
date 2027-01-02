package widgets

import "github.com/linuxsong/ambi/core"

// InfoBarSeverity selects an InfoBar's semantic role, live politeness, accent
// color token, and leading vector glyph.
type InfoBarSeverity uint8

const (
	// InfoBarInformational displays a neutral notice (RoleStatus / LivePolite, ColorAccent).
	InfoBarInformational InfoBarSeverity = iota
	// InfoBarSuccess displays a positive notice (RoleStatus / LivePolite, ColorSuccess).
	InfoBarSuccess
	// InfoBarWarning displays a cautionary notice (RoleStatus / LivePolite, ColorWarning).
	InfoBarWarning
	// InfoBarError displays an error notice (RoleAlert / LiveAssertive, ColorDanger).
	InfoBarError
)

type infoBarButton struct {
	text string
	fn   func(*core.Cx)
	call core.ActionCall
}

// InfoBarElement configures an inline page notification bar with a leading
// severity stripe, vector glyph, title/message text, optional custom content,
// optional action button, and optional dismiss button.
type InfoBarElement struct {
	common   commonConfig
	severity InfoBarSeverity
	title    string
	message  string
	content  core.Element
	button   infoBarButton
	onClose  func(*core.Cx)
	disabled bool
	label    string
	hasLabel bool
}

type infoBarProps struct {
	common     commonConfig
	severity   InfoBarSeverity
	title      string
	message    string
	content    core.Element
	hasContent bool
	button     infoBarButton
	onClose    func(*core.Cx)
	disabled   bool
	label      string
	hasLabel   bool
}

// InfoBar returns an inline notification bar builder with the given severity.
// Unknown severity values normalize to InfoBarInformational.
func InfoBar(severity InfoBarSeverity) *InfoBarElement {
	return &InfoBarElement{severity: severity}
}

// Title sets the bold heading shown before the message.
func (e *InfoBarElement) Title(text string) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.title = text
	return e
}

// Message sets the wrapping body text shown after the title.
func (e *InfoBarElement) Message(text string) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.message = text
	return e
}

// Content sets an optional single-slot custom element placed after the text
// area and before the buttons. Setting it replaces any previous content; nil or
// empty elements clear it.
func (e *InfoBarElement) Content(content core.Element) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.content = content
	return e
}

// Button configures an action button that runs fn when activated. Calling
// Button or ButtonAction replaces any previous action button; empty text clears it.
func (e *InfoBarElement) Button(text string, fn func(*core.Cx)) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.button = infoBarButton{text: text, fn: fn}
	return e
}

// ButtonAction configures an action button that dispatches call when activated.
// Calling Button or ButtonAction replaces any previous action button; empty text clears it.
func (e *InfoBarElement) ButtonAction(text string, call core.ActionCall) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.button = infoBarButton{text: text, call: call}
	return e
}

// OnClose adds a focusable dismiss button that invokes fn when activated.
func (e *InfoBarElement) OnClose(fn func(*core.Cx)) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.onClose = fn
	return e
}

// Disabled disables the entire InfoBar and its interactive buttons/content.
func (e *InfoBarElement) Disabled(disabled bool) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// Label sets an explicit accessible label on the InfoBar root. Passing ""
// suppresses the Title/Message fallback.
func (e *InfoBarElement) Label(label string) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Style appends custom styles onto the InfoBar root.
func (e *InfoBarElement) Style(styles ...core.Style) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the InfoBar root.
func (e *InfoBarElement) Paint(b core.PaintBindings) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the InfoBar root node.
func (e *InfoBarElement) Ref(r *core.Ref) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the InfoBar root as privacy-sensitive.
func (e *InfoBarElement) Private() *InfoBarElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the InfoBar root and establishes
// the descendant path namespace for its action, close, and content children.
func (e *InfoBarElement) ID(id string) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the InfoBar shell.
func (e *InfoBarElement) ScopeID(scope string) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the InfoBar shell.
func (e *InfoBarElement) Key(key string) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the InfoBar shell.
func (e *InfoBarElement) GlobalKey(key core.GlobalKey) *InfoBarElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

func resolveInfoBarSeverity(sev InfoBarSeverity) (core.SemanticRole, core.Color, core.Element) {
	switch sev {
	case InfoBarSuccess:
		return core.RoleStatus, core.ColorSuccess, checkmarkCanvas(16)
	case InfoBarWarning:
		return core.RoleStatus, core.ColorWarning, warningGlyphCanvas(16)
	case InfoBarError:
		return core.RoleAlert, core.ColorDanger, errorGlyphCanvas(16)
	default:
		return core.RoleStatus, core.ColorAccent, infoGlyphCanvas(16)
	}
}

func buildInfoBarBody(cx *core.Cx, p *infoBarProps, accent core.Color, glyph core.Element, idScope string) core.Element {
	iconWrap := core.Div(glyph).Style(
		core.NewStyle().Row().AlignItems(core.Center).TextColor(accent).Shrink(0).
			DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5) }).Build(),
	)

	children := make([]core.Element, 0, 5)
	children = append(children, iconWrap)

	contentEl := p.content
	if p.hasContent && idScope != "" {
		contentEl = core.WithScopeID("content", p.content)
	}

	if p.title != "" || p.message != "" {
		textChildren := make([]core.Element, 0, 2)
		if p.title != "" {
			textChildren = append(textChildren, core.Text(p.title).Style(
				core.NewStyle().Bold().OverflowWrap(core.OverflowWrapBreakWord).Shrink(1).MinWidth(0).Build(),
			))
		}
		if p.message != "" {
			textChildren = append(textChildren, core.Text(p.message).Style(
				core.NewStyle().OverflowWrap(core.OverflowWrapBreakWord).Shrink(1).MinWidth(0).Build(),
			))
		}
		textBox := core.Div(textChildren...).Style(
			core.NewStyle().Row().FlexWrap().AlignItems(core.Center).GapX(8).GapY(2).
				Grow(1).Shrink(1).MinWidth(0).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5) }).Build(),
		)
		children = append(children, textBox)
		if p.hasContent {
			children = append(children, contentEl)
		}
	} else {
		slot := core.Div().Style(
			core.NewStyle().Row().AlignItems(core.Center).Grow(1).Shrink(1).MinWidth(0).Build(),
		)
		if p.hasContent {
			slot.Child(contentEl)
		}
		children = append(children, slot)
	}

	if p.button.text != "" {
		btn := Button(p.button.text)
		if hasActionCall(p.button.call) {
			btn.Action(p.button.call)
		} else if p.button.fn != nil {
			btn.OnClick(p.button.fn)
		}
		if idScope != "" {
			btn.ID("action")
		}
		children = append(children, btn.Element())
	}

	if p.onClose != nil {
		closeBtn := IconButton(closeGlyphCanvas(14), readStrings(cx).dismissToast).
			Subtle().
			OnClick(p.onClose)
		if idScope != "" {
			closeBtn.ID("close")
		}
		children = append(children, closeBtn.Element())
	}

	padEnd := float32(12)
	if p.onClose != nil {
		padEnd = 8
	}
	bodyStyle := core.NewStyle().
		Row().AlignItems(core.Center).Gap(10).
		Grow(1).Shrink(1).MinWidth(0).
		PaddingY(8).PaddingStart(12).PaddingEnd(padEnd).
		Build()
	var bodyEl core.Element = core.Div(children...).Style(bodyStyle)
	if idScope != "" {
		bodyEl = core.WithScopeID(idScope, bodyEl)
	}
	return bodyEl
}

// Element freezes the InfoBar builder into an immutable core.Element.
func (e *InfoBarElement) Element() core.Element {
	if e == nil {
		return nil
	}
	content, hasContent := core.SingleSlot(e.content)
	p := infoBarProps{
		common:     e.common.freeze(),
		severity:   e.severity,
		title:      e.title,
		message:    e.message,
		content:    content,
		hasContent: hasContent,
		button:     e.button,
		onClose:    e.onClose,
		disabled:   e.disabled,
		label:      e.label,
		hasLabel:   e.hasLabel,
	}
	el := core.Func(func(cx *core.Cx) core.Element {
		th := cx.Theme()
		m := resolveControlMetrics(th, cx.ControlSize(), cx.TextScale())
		role, accent, glyph := resolveInfoBarSeverity(p.severity)
		idScope := p.common.ident.id

		stripe := core.WithSemantics(hiddenSem, core.IgnorePointer(
			core.Div().Style(
				core.NewStyle().Width(3).Shrink(0).Background(accent).
					DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5) }).Build(),
			),
		))
		bodyEl := buildInfoBarBody(cx, &p, accent, glyph, idScope)

		rootStyle := core.NewStyle().
			Row().AlignItems(core.Stretch).OverflowHidden().
			DefaultBackground(core.ColorSurface).
			Border(1, core.ColorBorder).Radius(th.Radius).
			TextColor(core.ColorText).FontSize(m.fontSize).
			Enter(core.Fade).EnterTiming(core.Timing{}.Duration(th.DurationFast).Ease(th.EasingEnter)).
			Exit(core.Fade).ExitTiming(core.Timing{}.Duration(th.DurationFast).Ease(th.EasingExit)).
			Build()
		root := core.Div(stripe, bodyEl).Disabled(p.disabled).Focusable(false)
		applyRootVisual(root, rootStyle, p.common)

		sem := core.NewSemantics().Role(role)
		switch {
		case p.hasLabel:
			sem.Label(p.label)
		case p.title != "":
			sem.Label(p.title)
		case p.message != "":
			sem.Label(p.message)
		}
		return core.WithSemantics(sem.Build(), root)
	})
	return applyShellIdentity(el, p.common.ident)
}

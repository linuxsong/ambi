package ui

// InfoBarSeverity selects an InfoBar's stripe color, icon and semantic role.
type InfoBarSeverity uint8

// InfoBar severity levels.
const (
	InfoBarInformational InfoBarSeverity = iota // neutral notice (role "status", Accent color)
	InfoBarSuccess                              // positive notice (role "status", Success color)
	InfoBarWarning                              // cautionary notice (role "status", Warning color)
	InfoBarError                                // error notice (role "alert", Danger color)
)

// InfoBarElement is an inline banner inside a page layout that displays a
// persistent status message with an optional content slot, action button and
// close button. Create it with InfoBar().
type InfoBarElement struct {
	base
	severity InfoBarSeverity
	title    string
	message  string
	content  Element
	button   infoBarButton
	onClose  func(cx *Cx)
}

type infoBarButton struct {
	text string
	fn   func(cx *Cx)
	call ActionCall
}

func (*InfoBarElement) isElement() {}

// InfoBar returns an inline notification bar with the given ID and severity.
// Unlike Cx.Toast, an InfoBar stays in the layout flow until the application
// stops rendering it, its buttons participate in Tab order, and Escape does
// not dismiss it.
//
// Its semantic role is RoleAlert for InfoBarError and RoleStatus otherwise,
// named by Title (falling back to Message when Title is empty). Optional
// action and close buttons have IDs "action" and "close" under the InfoBar's ID.
func InfoBar(id string, severity InfoBarSeverity) *InfoBarElement {
	return &InfoBarElement{base: base{id: id}, severity: severity}
}

// Title sets the bold heading shown before the message, which also names the
// InfoBar for accessibility and Agents.
func (e *InfoBarElement) Title(text string) *InfoBarElement { e.title = text; return e }

// Message sets the body text shown after the title (wrapping when needed).
// It names the InfoBar when Title is empty.
func (e *InfoBarElement) Message(text string) *InfoBarElement { e.message = text; return e }

// Content sets an optional custom element shown after the message and before
// the buttons. Each call replaces the previous content; pass nil to clear it.
func (e *InfoBarElement) Content(content Element) *InfoBarElement {
	if isNilElement(content) {
		content = nil
	}
	e.content = content
	return e
}

// Button adds an action button (ID "action") with text that runs fn when
// activated. Calling Button or ButtonAction replaces any previous button.
func (e *InfoBarElement) Button(text string, fn func(cx *Cx)) *InfoBarElement {
	e.button = infoBarButton{text: text, fn: fn}
	return e
}

// ButtonAction adds an action button (ID "action") with text that dispatches
// call when activated. Calling Button or ButtonAction replaces any previous
// button.
func (e *InfoBarElement) ButtonAction(text string, call ActionCall) *InfoBarElement {
	e.button = infoBarButton{text: text, call: call}
	return e
}

// OnClose adds a focusable dismiss button (ID "close", label "Dismiss") that
// runs fn when activated. The application controls visibility by removing the
// InfoBar in response to fn.
func (e *InfoBarElement) OnClose(fn func(cx *Cx)) *InfoBarElement {
	e.onClose = fn
	return e
}

func (e *InfoBarElement) lowerInfoBar(th *Theme, str *Strings) *DivElement {
	role, icon, accent := RoleStatus, IconInfo, th.Accent
	switch e.severity {
	case InfoBarSuccess:
		icon, accent = IconCheck, th.Success
	case InfoBarWarning:
		icon, accent = IconWarning, th.Warning
	case InfoBarError:
		role, icon, accent = RoleAlert, IconError, th.Danger
	}

	d := &DivElement{base: e.base}
	d.role = role
	if !d.hasLabel {
		switch {
		case e.title != "":
			d.label, d.hasLabel = e.title, true
		case e.message != "":
			d.label, d.hasLabel = e.message, true
		}
	}

	def := &Style{}
	def.Row().AlignItems(Stretch).OverflowHidden().
		Background(th.Surface).Border(1, th.Border).Radius(th.Radius).
		TextColor(th.Text).applyBodyDefaults(th).
		Enter(Fade).EnterTiming(Timing{Duration: th.durationFast(), Easing: th.EasingEnter}).
		Exit(Fade).ExitTiming(Timing{Duration: th.durationFast(), Easing: th.EasingExit})
	d.defaults = def

	stripe := Div().Width(3).Shrink(0).Background(accent)

	padEnd := float32(12)
	if e.onClose != nil {
		padEnd = 8
	}
	body := Div().Row().AlignItems(Center).Gap(10).Grow(1).Shrink(1).MinWidth(0).
		PaddingY(8).PaddingStart(12).PaddingEnd(padEnd).
		Child(Icon(icon).FontSize(16).TextColor(accent).Shrink(0))

	if e.title != "" || e.message != "" {
		textBox := Div().Row().FlexWrap().AlignItems(Center).GapX(8).GapY(2).Grow(1).Shrink(1).MinWidth(0)
		if e.title != "" {
			textBox.Child(Text(e.title).Bold().Shrink(1).MinWidth(0))
		}
		if e.message != "" {
			textBox.Child(Text(e.message).Shrink(1).MinWidth(0))
		}
		body.Child(textBox)
		if e.content != nil {
			body.Child(e.content)
		}
	} else {
		slot := Div().Row().AlignItems(Center).Grow(1).Shrink(1).MinWidth(0)
		if e.content != nil {
			slot.Child(e.content)
		}
		body.Child(slot)
	}

	if e.button.text != "" {
		btn := Button("action", e.button.text)
		if e.button.call != nil {
			btn.Action(e.button.call)
		} else if e.button.fn != nil {
			btn.OnClick(e.button.fn)
		}
		body.Child(btn)
	}

	if e.onClose != nil {
		closeBtn := Div().ID("close").Role(RoleButton).Label(str.DismissToast).
			Focusable().Size(28).Shrink(0).Radius(th.RadiusSmall).
			AlignItems(Center).JustifyContent(Center).Cursor(CursorPointer).
			HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
			ActiveStyle(func(s *Style) { s.Background(th.SurfaceActive) }).
			OnClick(e.onClose).
			Child(Icon(IconClose).FontSize(14).TextColor(th.TextMuted))
		closeBtn.selectRow = true // dismissing changes no data: Agents need Interact only
		body.Child(closeBtn)
	}

	d.children = []Element{stripe, body}
	return d
}

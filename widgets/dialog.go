package widgets

import "github.com/linuxsong/ambi/core"

const defaultDialogWidth float32 = 400

type dialogChoice struct {
	configured bool
	text       string
	fn         func(*core.Cx)
	call       core.ActionCall
	disabled   bool
}

// DialogElement configures a modal dialog or alert dialog backed by core.Overlay.
type DialogElement struct {
	common               commonConfig
	open                 bool
	alert                bool
	title                string
	message              string
	label                string
	hasLabel             bool
	description          string
	hasDescription       bool
	content              core.Element
	confirm              dialogChoice
	secondary            dialogChoice
	cancel               dialogChoice
	destructive          bool
	secondaryDestructive bool
	showCloseButton      bool
	dismissOnBackdrop    bool
	dismissOnEscape      bool
	onDismiss            func(*core.Cx)
}

type dialogProps struct {
	common               commonConfig
	open                 bool
	alert                bool
	title                string
	message              string
	label                string
	hasLabel             bool
	description          string
	hasDescription       bool
	content              core.Element
	hasContent           bool
	confirm              dialogChoice
	secondary            dialogChoice
	cancel               dialogChoice
	destructive          bool
	secondaryDestructive bool
	showCloseButton      bool
	dismissOnBackdrop    bool
	dismissOnEscape      bool
	onDismiss            func(*core.Cx)
}

// Dialog returns a modal dialog builder (RoleDialog, Modal: true, Scrim: true).
//
// Buttons follow a single cross-platform order (Secondary, Cancel, Confirm)
// with SecondaryDestructive separated to the start edge when another button is
// present. Default button labels read localized OK, Cancel, and Close strings
// from the active Widget StringSet when a configured choice passes an empty text.
func Dialog() *DialogElement {
	return &DialogElement{
		open:            true,
		dismissOnEscape: true,
	}
}

// AlertDialog returns a modal dialog builder with role core.RoleAlertDialog.
func AlertDialog() *DialogElement {
	return &DialogElement{
		open:            true,
		alert:           true,
		dismissOnEscape: true,
	}
}

// Open controls whether the modal dialog is mounted (default true).
func (e *DialogElement) Open(open bool) *DialogElement {
	if e == nil {
		return nil
	}
	e.open = open
	return e
}

// Title sets the dialog heading and default accessible label.
func (e *DialogElement) Title(text string) *DialogElement {
	if e == nil {
		return nil
	}
	e.title = text
	return e
}

// Message sets the body message and default accessible description.
func (e *DialogElement) Message(text string) *DialogElement {
	if e == nil {
		return nil
	}
	e.message = text
	return e
}

// Label sets an explicit accessible label overriding Title.
func (e *DialogElement) Label(label string) *DialogElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Description sets an explicit accessible description overriding Message.
func (e *DialogElement) Description(description string) *DialogElement {
	if e == nil {
		return nil
	}
	e.description = description
	e.hasDescription = true
	return e
}

// Content sets a custom element placed in the scrollable body below Message.
func (e *DialogElement) Content(content core.Element) *DialogElement {
	if e == nil {
		return nil
	}
	e.content = content
	return e
}

// Confirm configures the confirm button. Passing an empty text falls back to
// the active StringSet's OK string.
func (e *DialogElement) Confirm(text string, fn func(*core.Cx)) *DialogElement {
	if e == nil {
		return nil
	}
	e.confirm = dialogChoice{configured: true, text: text, fn: fn, disabled: e.confirm.disabled}
	return e
}

// ConfirmAction configures the confirm button to dispatch call and invoke
// OnDismiss only if Dispatch returns nil error.
func (e *DialogElement) ConfirmAction(text string, call core.ActionCall) *DialogElement {
	if e == nil {
		return nil
	}
	e.confirm = dialogChoice{configured: true, text: text, call: call, disabled: e.confirm.disabled}
	return e
}

// ConfirmDisabled disables the confirm button and blocks Enter confirmation.
func (e *DialogElement) ConfirmDisabled(disabled bool) *DialogElement {
	if e == nil {
		return nil
	}
	e.confirm.disabled = disabled
	return e
}

// Secondary configures an alternate middle/secondary action button.
func (e *DialogElement) Secondary(text string, fn func(*core.Cx)) *DialogElement {
	if e == nil {
		return nil
	}
	e.secondary = dialogChoice{configured: true, text: text, fn: fn, disabled: e.secondary.disabled}
	return e
}

// SecondaryAction configures the secondary button to dispatch call and invoke
// OnDismiss only if Dispatch returns nil error.
func (e *DialogElement) SecondaryAction(text string, call core.ActionCall) *DialogElement {
	if e == nil {
		return nil
	}
	e.secondary = dialogChoice{configured: true, text: text, call: call, disabled: e.secondary.disabled}
	return e
}

// SecondaryDisabled disables the secondary button.
func (e *DialogElement) SecondaryDisabled(disabled bool) *DialogElement {
	if e == nil {
		return nil
	}
	e.secondary.disabled = disabled
	return e
}

// SecondaryDestructive styles the secondary button in danger colors and
// separates it to the start edge when another button is present.
func (e *DialogElement) SecondaryDestructive() *DialogElement {
	if e == nil {
		return nil
	}
	e.secondaryDestructive = true
	return e
}

// Cancel configures the cancel button. Passing an empty text falls back to the
// active StringSet's Cancel string.
func (e *DialogElement) Cancel(text string, fn func(*core.Cx)) *DialogElement {
	if e == nil {
		return nil
	}
	e.cancel = dialogChoice{configured: true, text: text, fn: fn}
	return e
}

// CancelAction configures the cancel button to dispatch call and invoke
// OnDismiss only if Dispatch returns nil error.
func (e *DialogElement) CancelAction(text string, call core.ActionCall) *DialogElement {
	if e == nil {
		return nil
	}
	e.cancel = dialogChoice{configured: true, text: text, call: call}
	return e
}

// Destructive marks the confirm action as destructive: styles it in danger
// colors, disables Enter confirmation, and prefers initial focus on Cancel when
// there is no custom body content.
func (e *DialogElement) Destructive() *DialogElement {
	if e == nil {
		return nil
	}
	e.destructive = true
	return e
}

// ShowCloseButton displays a header close icon button (ID "close") labeled
// with the active StringSet's Close string.
func (e *DialogElement) ShowCloseButton(show bool) *DialogElement {
	if e == nil {
		return nil
	}
	e.showCloseButton = show
	return e
}

// DismissOnBackdrop controls whether clicking the modal scrim dismisses the
// dialog (default false).
func (e *DialogElement) DismissOnBackdrop(dismiss bool) *DialogElement {
	if e == nil {
		return nil
	}
	e.dismissOnBackdrop = dismiss
	return e
}

// DismissOnEscape controls whether pressing Escape dismisses the dialog
// (default true).
func (e *DialogElement) DismissOnEscape(dismiss bool) *DialogElement {
	if e == nil {
		return nil
	}
	e.dismissOnEscape = dismiss
	return e
}

// OnDismiss sets the dismissal callback invoked after button actions succeed,
// on Escape, on the header close button, or on scrim click when enabled.
func (e *DialogElement) OnDismiss(fn func(*core.Cx)) *DialogElement {
	if e == nil {
		return nil
	}
	e.onDismiss = fn
	return e
}

// Style appends custom styles onto the dialog card.
func (e *DialogElement) Style(styles ...core.Style) *DialogElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the dialog card.
func (e *DialogElement) Paint(b core.PaintBindings) *DialogElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the dialog card node.
func (e *DialogElement) Ref(r *core.Ref) *DialogElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the dialog card as privacy-sensitive.
func (e *DialogElement) Private() *DialogElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the dialog card.
func (e *DialogElement) ID(id string) *DialogElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the dialog shell.
func (e *DialogElement) ScopeID(scope string) *DialogElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the dialog shell.
func (e *DialogElement) Key(key string) *DialogElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the dialog shell.
func (e *DialogElement) GlobalKey(key core.GlobalKey) *DialogElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

func closeGlyphCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		stroke := core.Stroke{
			Width: max(float32(1.5), min(w, h)*0.12),
			Cap:   core.CapRound,
		}
		col := p.TextColor().Color()
		p.StrokeLine(w*0.24, h*0.24, w*0.76, h*0.76, stroke, col)
		p.StrokeLine(w*0.76, h*0.24, w*0.24, h*0.76, stroke, col)
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

func invokeDialogChoice(cx *core.Cx, c dialogChoice, onDismiss func(*core.Cx)) {
	if c.disabled {
		return
	}
	if hasActionCall(c.call) {
		if err := cx.Dispatch(c.call); err != nil {
			return
		}
	} else if c.fn != nil {
		c.fn(cx)
	}
	if onDismiss != nil {
		onDismiss(cx)
	}
}

func buildDialogCardStyle(th *core.Theme) core.Style {
	return core.NewStyle().
		Column().
		Gap(16).
		Padding(20).
		Shrink(0).
		WidthFull().
		MaxWidth(defaultDialogWidth).
		Background(core.ColorSurface).
		Radius(th.RadiusExtraLarge).
		Elevation(core.ElevationModal).
		TextColor(core.ColorText).
		FontSize(th.FontSize).
		Build()
}

type dialogComp struct {
	props      core.ReadSource[dialogProps]
	titleRef   *core.Ref
	messageRef *core.Ref
	confirmRef *core.Ref
	cancelRef  *core.Ref
}

func newDialogComp(_ *core.InitContext, props core.ReadSource[dialogProps]) *dialogComp {
	return &dialogComp{
		props:      props,
		titleRef:   core.NewRef(),
		messageRef: core.NewRef(),
		confirmRef: core.NewRef(),
		cancelRef:  core.NewRef(),
	}
}

func (c *dialogComp) OnMount(cx *core.Cx) {
	p := c.props.Peek()
	if p.hasContent {
		return
	}
	var target core.NodeID
	switch {
	case p.destructive && p.cancel.configured:
		target = c.cancelRef.NodeID()
	case !p.destructive && p.confirm.configured && !p.confirm.disabled:
		target = c.confirmRef.NodeID()
	}
	if target.Valid() {
		cx.Focus(target)
	}
}

func (c *dialogComp) buildHeader(p *dialogProps, strs *stringSetData) core.Element {
	if p.title == "" && !p.showCloseButton {
		return nil
	}
	row := core.Div().Style(core.NewStyle().Row().AlignItems(core.Center).Gap(8).Shrink(0).Build())
	if p.title != "" {
		titleEl := core.Text(p.title).Ref(c.titleRef).Style(
			core.NewStyle().TextRole(core.TextRoleTitle).Grow(1).Shrink(1).MinWidth(0).Build(),
		)
		row.Child(titleEl)
	} else {
		row.Child(Spacer())
	}
	if p.showCloseButton {
		closeBtn := IconButton(closeGlyphCanvas(14), strs.close).
			ID("close").
			Subtle().
			OnClick(func(ecx *core.Cx) {
				if p.cancel.configured {
					invokeDialogChoice(ecx, p.cancel, p.onDismiss)
					return
				}
				if p.onDismiss != nil {
					p.onDismiss(ecx)
				}
			}).Element()
		row.Child(closeBtn)
	}
	return row
}

func (c *dialogComp) buildBody(p *dialogProps) core.Element {
	if p.message == "" && !p.hasContent {
		return nil
	}
	body := core.Div().ID("body").Style(
		core.NewStyle().Column().Gap(12).OverflowYScroll().Shrink(1).MinHeight(0).Build(),
	)
	if p.message != "" {
		body.Child(core.Text(p.message).Ref(c.messageRef).Style(
			core.NewStyle().TextColor(core.ColorTextMuted).Build(),
		))
	}
	if p.hasContent {
		body.Child(p.content)
	}
	return body
}

func (c *dialogComp) buildButtons(p *dialogProps, strs *stringSetData) core.Element {
	var confirmEl, secondaryEl, cancelEl core.Element
	if ch := p.confirm; ch.configured {
		label := fillString(ch.text, strs.ok)
		btn := Button(label).ID("confirm").Ref(c.confirmRef).Disabled(ch.disabled).
			OnClick(func(ecx *core.Cx) { invokeDialogChoice(ecx, ch, p.onDismiss) })
		if p.destructive {
			btn.Destructive()
		} else {
			btn.Primary()
		}
		confirmEl = btn.Element()
	}
	if ch := p.secondary; ch.configured {
		btn := Button(ch.text).ID("secondary").Disabled(ch.disabled).
			OnClick(func(ecx *core.Cx) { invokeDialogChoice(ecx, ch, p.onDismiss) })
		if p.secondaryDestructive {
			btn.Style(core.NewStyle().TextColor(core.ColorDanger).Build())
		}
		secondaryEl = btn.Element()
	}
	if ch := p.cancel; ch.configured {
		label := fillString(ch.text, strs.cancel)
		btn := Button(label).ID("cancel").Ref(c.cancelRef).
			OnClick(func(ecx *core.Cx) { invokeDialogChoice(ecx, ch, p.onDismiss) })
		cancelEl = btn.Element()
	}
	if confirmEl == nil && secondaryEl == nil && cancelEl == nil {
		return nil
	}
	row := core.Div().Style(core.NewStyle().Row().Gap(8).JustifyContent(core.End).Shrink(0).Build())
	separateSecondary := secondaryEl != nil && p.secondaryDestructive && (cancelEl != nil || confirmEl != nil)
	if separateSecondary {
		row.Child(secondaryEl)
		row.Child(Spacer())
	} else if secondaryEl != nil {
		row.Child(secondaryEl)
	}
	if cancelEl != nil {
		row.Child(cancelEl)
	}
	if confirmEl != nil {
		row.Child(confirmEl)
	}
	return row
}

func (c *dialogComp) buildSemantics(p *dialogProps) core.Semantics {
	role := core.RoleDialog
	if p.alert {
		role = core.RoleAlertDialog
	}
	sem := core.NewSemantics().Role(role).Modal(true)
	switch {
	case p.hasLabel:
		sem.Label(p.label)
	case p.title != "":
		sem.Label(p.title)
	}
	switch {
	case p.hasDescription:
		sem.Description(p.description)
	case p.message != "":
		sem.Description(p.message)
	}
	if p.title != "" {
		sem.LabelledBy(c.titleRef)
	}
	if p.message != "" {
		sem.DescribedBy(c.messageRef)
	}
	return sem.Build()
}

func (c *dialogComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	strs := readStrings(cx)
	card := core.Div()
	if hdr := c.buildHeader(&p, strs); hdr != nil {
		card.Child(hdr)
	}
	if body := c.buildBody(&p); body != nil {
		card.Child(body)
	}
	if btns := c.buildButtons(&p, strs); btns != nil {
		card.Child(btns)
	}
	card.OnKeyDown(func(kcx *core.Cx, ev core.KeyEvent) bool {
		if ev.Modifiers != core.ModifierNone || ev.Key != core.KeyEnter {
			return false
		}
		if p.destructive || !p.confirm.configured || p.confirm.disabled {
			return false
		}
		invokeDialogChoice(kcx, p.confirm, p.onDismiss)
		return true
	})
	applyRootVisual(card, buildDialogCardStyle(cx.Theme()), p.common)
	return core.WithSemantics(c.buildSemantics(&p), card)
}

func (e *DialogElement) freezeProps() dialogProps {
	content, hasContent := core.SingleSlot(e.content)
	return dialogProps{
		common:               e.common.freeze(),
		open:                 e.open,
		alert:                e.alert,
		title:                e.title,
		message:              e.message,
		label:                e.label,
		hasLabel:             e.hasLabel,
		description:          e.description,
		hasDescription:       e.hasDescription,
		content:              content,
		hasContent:           hasContent,
		confirm:              e.confirm,
		secondary:            e.secondary,
		cancel:               e.cancel,
		destructive:          e.destructive,
		secondaryDestructive: e.secondaryDestructive,
		showCloseButton:      e.showCloseButton,
		dismissOnBackdrop:    e.dismissOnBackdrop,
		dismissOnEscape:      e.dismissOnEscape,
		onDismiss:            e.onDismiss,
	}
}

// Element freezes the Dialog builder into an immutable core.Element.
func (e *DialogElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := e.freezeProps()
	if !p.open {
		return nil
	}
	canDismiss := p.cancel.configured || p.onDismiss != nil
	dismissEsc := p.dismissOnEscape && canDismiss
	dismissBackdrop := p.dismissOnBackdrop && canDismiss
	var onDismiss func(*core.Cx)
	if dismissEsc || dismissBackdrop {
		onDismiss = func(dcx *core.Cx) {
			if p.cancel.configured {
				invokeDialogChoice(dcx, p.cancel, p.onDismiss)
				return
			}
			if p.onDismiss != nil {
				p.onDismiss(dcx)
			}
		}
	}
	spec := core.OverlaySpec{
		Modal:                 true,
		Scrim:                 true,
		FocusOnOpen:           true,
		RestoreFocus:          true,
		DismissOnEscape:       dismissEsc,
		DismissOnOutsideClick: dismissBackdrop,
		ConsumeOutsideClick:   true,
		OnDismiss:             onDismiss,
		Content: func(*core.Cx) core.Element {
			return core.MountWith(p, newDialogComp)
		},
	}
	return applyShellIdentity(core.Overlay(spec), p.common.ident)
}

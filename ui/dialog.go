package ui

import "runtime"

// RoleAlertDialog is a dialog that needs an immediate response (see
// AlertDialog).
const RoleAlertDialog Role = "alertdialog"

// dialogConfirmFirst puts the confirm button before the cancel button, as
// Windows does; macOS and Linux desktops put it last (rightmost).
var dialogConfirmFirst = runtime.GOOS == "windows"

// Keep this button in the Tab order, but never give it focus automatically.
const dialogExplicitFocus int8 = -1

// DialogElement is a modal dialog: a card with a title, a message, optional
// content and buttons, centered over a scrim that covers the window. Create
// it with Dialog or AlertDialog.
type DialogElement struct {
	base
	title, message             string
	content                    Element
	confirm, secondary, cancel dialogChoice
	destructive                bool
	secondaryDestructive       bool
	dismissOnBackdrop          bool
	alert                      bool
	onDismiss                  func(cx *Cx)
}

// dialogChoice is a Dialog button: its text and what it runs.
type dialogChoice struct {
	text     string
	fn       func(cx *Cx)
	call     ActionCall
	disabled bool
}

func (*DialogElement) isElement() {}

// Dialog returns a modal dialog with the given ID. Render it while it is
// open, anywhere in the view (next to the button that opens it is
// natural): it is drawn on top of the window, wherever it is declared, and
// confines pointer input, keyboard focus and Agent actions to itself until
// it is no longer rendered. The application closes it by changing its state,
// typically in OnDismiss.
//
// Keyboard: Escape runs the cancel button, or OnDismiss when there is none;
// Enter runs the confirm button unless the focus is on a button (which Enter
// presses) or in a multi-line field, or the dialog is Destructive. Neither
// Enter nor Escape triggers the secondary button. The focus moves to the
// first focusable element of the content, else to the confirm button (the
// cancel button when Destructive), and returns to where it was when the
// dialog closes. Buttons follow the platform order in the layout direction:
// "Secondary, Cancel, Confirm" on macOS and Linux (with a SecondaryDestructive
// button separated to the start edge when another button is present), and
// "Confirm, Secondary, Cancel" on Windows. Clicking the scrim does nothing
// unless DismissOnBackdrop(true) is set.
//
// The card is 400 px wide at most the window's width; the style setters
// style it. It is reported to Agents and accessibility as a dialog with the
// title as its label, the message as its description, and modal set. Its
// buttons have the IDs "confirm", "secondary" and "cancel" under the
// dialog's ID, and the content is under "body" (the scrolling part): a field
// "name" in Dialog("rename") is "rename/body/name".
func Dialog(id string) *DialogElement { return &DialogElement{base: base{id: id}} }

// AlertDialog returns a Dialog with the role RoleAlertDialog: one that
// interrupts to ask for an immediate response (a confirmation, an error).
func AlertDialog(id string) *DialogElement { return &DialogElement{base: base{id: id}, alert: true} }

// Title sets the heading, which is also the dialog's label.
func (e *DialogElement) Title(text string) *DialogElement { e.title = text; return e }

// Message sets the text below the title, which is also the dialog's
// description.
func (e *DialogElement) Message(text string) *DialogElement { e.message = text; return e }

// Content sets the element shown below the message. It replaces any previous
// content. Pass nil to clear it. The body scrolls when the dialog is too tall
// for the window.
func (e *DialogElement) Content(content Element) *DialogElement {
	if isNilElement(content) {
		content = nil
	}
	e.content = content
	return e
}

// Confirm adds the confirm button with the given text, which runs fn (may
// be nil) and then OnDismiss.
func (e *DialogElement) Confirm(text string, fn func(cx *Cx)) *DialogElement {
	e.confirm = dialogChoice{text: text, fn: fn, disabled: e.confirm.disabled}
	return e
}

// ConfirmAction adds the confirm button with the given text, which
// dispatches call from the button (like Button.Action) and then, if the
// handler returned no error, runs OnDismiss: a failed save keeps the dialog
// open.
func (e *DialogElement) ConfirmAction(text string, call ActionCall) *DialogElement {
	e.confirm = dialogChoice{text: text, call: call, disabled: e.confirm.disabled}
	return e
}

// ConfirmDisabled disables the confirm button (and Enter), for example
// while a required field is empty.
func (e *DialogElement) ConfirmDisabled(disabled bool) *DialogElement {
	e.confirm.disabled = disabled
	return e
}

// Secondary adds a middle/alternate dialog button (for example "Don't Save"),
// which runs fn (may be nil) and then OnDismiss. Its element ID is "secondary"
// under the dialog's ID.
func (e *DialogElement) Secondary(text string, fn func(cx *Cx)) *DialogElement {
	e.secondary = dialogChoice{text: text, fn: fn, disabled: e.secondary.disabled}
	return e
}

// SecondaryAction adds the secondary dialog button with the given text, which
// dispatches call from the button (like Button.Action) and then, if the
// handler returned no error, runs OnDismiss.
func (e *DialogElement) SecondaryAction(text string, call ActionCall) *DialogElement {
	e.secondary = dialogChoice{text: text, call: call, disabled: e.secondary.disabled}
	return e
}

// SecondaryDisabled disables the secondary button.
func (e *DialogElement) SecondaryDisabled(disabled bool) *DialogElement {
	e.secondary.disabled = disabled
	return e
}

// SecondaryDestructive marks the secondary action as destructive (such as
// "Don't Save"): the button is drawn in the danger color and, on macOS and
// Linux when another button is present, placed at the start edge separated
// from Cancel and Confirm. It never takes initial focus automatically.
func (e *DialogElement) SecondaryDestructive() *DialogElement {
	e.secondaryDestructive = true
	return e
}

// Cancel adds the cancel button with the given text, which runs fn (may be
// nil) and then OnDismiss. Escape does the same.
func (e *DialogElement) Cancel(text string, fn func(cx *Cx)) *DialogElement {
	e.cancel = dialogChoice{text: text, fn: fn}
	return e
}

// CancelAction adds the cancel button with the given text, which
// dispatches call from the button and then, if the handler returned no
// error, runs OnDismiss. Escape does the same.
func (e *DialogElement) CancelAction(text string, call ActionCall) *DialogElement {
	e.cancel = dialogChoice{text: text, call: call}
	return e
}

// Destructive marks the confirm action as destructive (deleting,
// discarding): the confirm button is drawn in the danger color, Enter does
// not run it, and the cancel button takes the focus first (APG
// alertdialog, macOS HIG).
func (e *DialogElement) Destructive() *DialogElement { e.destructive = true; return e }

// DismissOnBackdrop controls whether a primary click on the dimmed scrim
// outside the dialog card dismisses the dialog (running Cancel if present,
// else OnDismiss). The default is false.
func (e *DialogElement) DismissOnBackdrop(dismiss bool) *DialogElement {
	e.dismissOnBackdrop = dismiss
	return e
}

// OnDismiss runs fn after any button, on Escape, and on backdrop click when
// DismissOnBackdrop is enabled: close the dialog there. Leave it unset and
// close the dialog in the button handlers to keep it open, for example on
// invalid input.
func (e *DialogElement) OnDismiss(fn func(cx *Cx)) *DialogElement { e.onDismiss = fn; return e }

// layer returns the anchored layer that shows the dialog over the part of
// the window on screen. scope is the scope the dialog is declared in.
func (e *DialogElement) layer(b *builder, scope string) *AnchoredElement {
	th := b.th
	bound := b.layerBounds()
	full := scope
	if e.id != "" {
		full = joinID(scope, e.id)
	}
	confirmID, cancelID := joinID(full, "confirm"), joinID(full, "cancel")
	dismiss := func(cx *Cx) bool {
		if e.cancel.text != "" {
			choose(cx, cancelID)
			return true
		}
		if e.onDismiss != nil {
			e.onDismiss(cx)
			return true
		}
		return false
	}

	card := &DivElement{base: e.base, modal: true}
	card.role = RoleDialog
	if e.alert {
		card.role = RoleAlertDialog
	}
	if !card.hasLabel && e.title != "" {
		card.label, card.hasLabel = e.title, true
	}
	if e.message != "" && (card.sem == nil || card.sem.description == "") {
		card.ownAttrs().description = e.message
	}
	def := &Style{}
	def.Column().Gap(16).Padding(20).Shrink(0).Width(400).MaxWidth(max(0, bound.Width-32)).MaxHeight(max(0, bound.Height-32)).
		Background(th.Surface).Radius(th.RadiusExtraLarge).Shadow(shadowLgPreset).TextColor(th.Text).applyBodyDefaults(th).
		Ease(th.EasingEnter).Enter(Motion{Scale: 0.96}) // The app's style wins.
	card.defaults = def
	card.onKeyDown = func(cx *Cx, ev KeyEvent) bool {
		if ev.Mods != 0 {
			return false
		}
		switch ev.Key {
		case "escape":
			if dismiss(cx) {
				return true
			}
		case "enter":
			if fn := cx.w.focusedNode(); fn != nil && (fn.keyActivatable() || fn.isBusy()) {
				return false // the focused control handles it
			}
			if e.confirm.text != "" && !e.confirm.disabled && !e.destructive {
				choose(cx, confirmID)
				return true
			}
		}
		return false
	}

	if e.title != "" {
		card.children = append(card.children, Text(e.title).TextRole(TextRoleTitle))
	}
	if e.message != "" || e.content != nil {
		body := Div().ID("body").Column().Gap(12).OverflowYScroll().Shrink(1).MinHeight(0)
		if e.message != "" {
			body.Child(Text(e.message).TextColor(th.TextMuted))
		}
		body.Child(e.content)
		card.children = append(card.children, body)
	}
	var confirmBtn, secondaryBtn, cancelBtn Element
	if c := e.confirm; c.text != "" {
		btn := e.button("confirm", c).Disabled(c.disabled)
		if e.destructive {
			btn.Destructive()
		} else {
			btn.Primary()
		}
		d := btn.lowerButtonScaled(th, false, b.controlHeightScale(&btn.style))
		d.dialogButton = 1
		if !e.destructive {
			d.dialogButton = 2
		}
		confirmBtn = d
	}
	if c := e.secondary; c.text != "" {
		btn := e.button("secondary", c).Disabled(c.disabled)
		if e.secondaryDestructive {
			btn.TextColor(th.Danger)
		}
		d := btn.lowerButtonScaled(th, false, b.controlHeightScale(&btn.style))
		d.dialogButton = 1
		if e.secondaryDestructive {
			d.dialogButton = dialogExplicitFocus
		}
		secondaryBtn = d
	}
	if c := e.cancel; c.text != "" {
		btn := e.button("cancel", c)
		d := btn.lowerButtonScaled(th, false, b.controlHeightScale(&btn.style))
		d.dialogButton = 1
		if e.destructive {
			d.dialogButton = 2
		}
		cancelBtn = d
	}
	var buttons []Element
	addButton := func(el Element) {
		if el != nil {
			buttons = append(buttons, el)
		}
	}
	if dialogConfirmFirst {
		addButton(confirmBtn)
		addButton(secondaryBtn)
		addButton(cancelBtn)
	} else if secondaryBtn != nil && e.secondaryDestructive && (confirmBtn != nil || cancelBtn != nil) {
		addButton(secondaryBtn)
		buttons = append(buttons, Spacer())
		addButton(cancelBtn)
		addButton(confirmBtn)
	} else {
		addButton(secondaryBtn)
		addButton(cancelBtn)
		addButton(confirmBtn)
	}
	if len(buttons) > 0 {
		card.children = append(card.children, Div().Row().Gap(8).JustifyContent(End).Shrink(0).Child(buttons...))
	}
	scrim := Div().Width(bound.Width).Height(bound.Height).Padding(16).Background(th.Scrim).
		AlignItems(Center).JustifyContent(Center).Child(card)
	if card.style.set[0]&sOpacity != 0 {
		// The whole dialog fades: a transparent card over an opaque
		// scrim would leave a dimmed window that takes no clicks.
		scrim.Opacity(card.style.opacity)
		card.style.set[0] &^= sOpacity
	}
	layer := Anchored(scrim).Position(bound.X, bound.Y)
	if e.id != "" {
		scrim.Enter(Fade).EnterTiming(Timing{Duration: th.durationFast(), Easing: th.EasingEnter})
		scrim.attrs().exposure = semanticChildrenOnly
		layer.motionID = "dialog-scrim-" + e.id
		layer.scrim = true
	}
	if e.dismissOnBackdrop && (e.cancel.text != "" || e.onDismiss != nil) {
		layer.scrim = true
		layer.onDismiss = func(cx *Cx) { dismiss(cx) }
	}
	return layer
}

// button returns the button for choice c: it runs the handler, or
// dispatches the action, then OnDismiss.
func (e *DialogElement) button(id string, c dialogChoice) *ButtonElement {
	b := Button(id, c.text)
	switch {
	case c.call != nil:
		// A real action button, so the modal exposes the action to
		// shortcuts and Agents (boundIn), and Agents get its error.
		b.Action(thenCall{c.call, e.onDismiss})
	case c.fn != nil || e.onDismiss != nil:
		fn, dismiss := c.fn, e.onDismiss
		b.OnClick(func(cx *Cx) {
			if fn != nil {
				fn(cx)
			}
			if dismiss != nil {
				dismiss(cx)
			}
		})
	}
	return b
}

// choose presses the dialog button with the full ID id, as a click does.
func choose(cx *Cx, id string) {
	if n := cx.w.presented.byID.get(id); n != nil && !n.disabled {
		_ = cx.w.activate(n)
	}
}

// thenCall is an action call that runs then after the action succeeded
// (see activate).
type thenCall struct {
	ActionCall
	then func(cx *Cx)
}

func (c thenCall) actionMeta() *actionMeta {
	if c.ActionCall == nil {
		return nil
	}
	return c.ActionCall.actionMeta()
}

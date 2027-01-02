package widgets

import (
	"math"

	"github.com/linuxsong/ambi/core"
)

const (
	fieldGap             float32 = 4
	fieldHorizontalGap   float32 = 12
	fieldDefaultLabelPx  float32 = 120
	fieldRequiredMarkStr         = " *"
)

// FieldElement configures a labelled form field wrapping one control. See [Field].
type FieldElement struct {
	common        commonConfig
	label         string
	control       core.Element
	note          string
	errText       string
	required      bool
	invalid       bool
	disabled      bool
	readOnly      bool
	horizontal    bool
	hasHorizontal bool
	labelWidth    float32
	hasLabelWidth bool
}

type fieldProps struct {
	common        commonConfig
	label         string
	control       core.Element
	note          string
	errText       string
	required      bool
	invalid       bool
	disabled      bool
	readOnly      bool
	horizontal    bool
	hasHorizontal bool
	labelWidth    float32
	hasLabelWidth bool
}

// Field returns a form field that shows label above (or, with Horizontal, beside)
// control and publishes a [FieldContext] plus inherited read-only state to the
// control's subtree. A nil control is valid and renders only the label and the
// note or error text.
//
// The layout is always Root[LabelSlot, Body[Control, NoteSlot]], so switching
// Horizontal never remounts the control. Error text implies Invalid and replaces
// the note text in the same node. Disabled is applied to the field container and
// flows to the control through the core node tree; it is not part of the context.
func Field(label string, control core.Element) *FieldElement {
	return &FieldElement{label: label, control: control}
}

// Label replaces the field label. An empty label renders no label node and no
// label relation.
func (e *FieldElement) Label(text string) *FieldElement {
	if e == nil {
		return nil
	}
	e.label = text
	return e
}

// Note sets the helper text shown below the control while no error is set.
func (e *FieldElement) Note(text string) *FieldElement {
	if e == nil {
		return nil
	}
	e.note = text
	return e
}

// Error sets the error text. A non-empty error is shown in place of the note and
// implies Invalid.
func (e *FieldElement) Error(text string) *FieldElement {
	if e == nil {
		return nil
	}
	e.errText = text
	return e
}

// Required marks the field as requiring a value and appends a decorative marker
// to a non-empty label.
func (e *FieldElement) Required(required bool) *FieldElement {
	if e == nil {
		return nil
	}
	e.required = required
	return e
}

// Invalid marks the field as failing validation without showing error text.
func (e *FieldElement) Invalid(invalid bool) *FieldElement {
	if e == nil {
		return nil
	}
	e.invalid = invalid
	return e
}

// Disabled physically disables the field container and therefore its whole subtree.
func (e *FieldElement) Disabled(disabled bool) *FieldElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// ReadOnly makes the control subtree read-only. It is combined with any
// read-only state inherited from an enclosing field.
func (e *FieldElement) ReadOnly(readOnly bool) *FieldElement {
	if e == nil {
		return nil
	}
	e.readOnly = readOnly
	return e
}

// Horizontal places the label beside the control when true and above it when false.
func (e *FieldElement) Horizontal(horizontal bool) *FieldElement {
	if e == nil {
		return nil
	}
	e.horizontal = horizontal
	e.hasHorizontal = true
	return e
}

// LabelWidth sets the label column width in pixels for the horizontal layout.
// Non-positive and non-finite values fall back to the 120px default.
func (e *FieldElement) LabelWidth(px float32) *FieldElement {
	if e == nil {
		return nil
	}
	e.labelWidth = px
	e.hasLabelWidth = true
	return e
}

// Style appends custom styles onto the field container.
func (e *FieldElement) Style(styles ...core.Style) *FieldElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the field container.
func (e *FieldElement) Paint(b core.PaintBindings) *FieldElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the field container node.
func (e *FieldElement) Ref(r *core.Ref) *FieldElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the field container as privacy-sensitive.
func (e *FieldElement) Private() *FieldElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the field container.
func (e *FieldElement) ID(id string) *FieldElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the field shell.
func (e *FieldElement) ScopeID(scope string) *FieldElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the field shell.
func (e *FieldElement) Key(key string) *FieldElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the field shell.
func (e *FieldElement) GlobalKey(key core.GlobalKey) *FieldElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

// Element freezes the Field builder into an immutable core.Element.
func (e *FieldElement) Element() core.Element {
	if e == nil {
		return nil
	}
	control, _ := core.SingleSlot(e.control)
	p := fieldProps{
		common:        e.common.freeze(),
		label:         e.label,
		control:       control,
		note:          e.note,
		errText:       e.errText,
		required:      e.required,
		invalid:       e.invalid,
		disabled:      e.disabled,
		readOnly:      e.readOnly,
		horizontal:    e.horizontal,
		hasHorizontal: e.hasHorizontal,
		labelWidth:    e.labelWidth,
		hasLabelWidth: e.hasLabelWidth,
	}
	el := core.MountWith(p, newFieldComp)
	return applyShellIdentity(el, p.common.ident)
}

// fieldComp keeps only its props and the two relation targets. The refs are
// created once per mounted instance so keyed moves keep the relations stable.
type fieldComp struct {
	props    core.ReadSource[fieldProps]
	labelRef *core.Ref
	noteRef  *core.Ref
}

func newFieldComp(_ *core.InitContext, props core.ReadSource[fieldProps]) *fieldComp {
	return &fieldComp{props: props, labelRef: core.NewRef(), noteRef: core.NewRef()}
}

func fieldLabelWidth(px float32, explicit bool) float32 {
	f := float64(px)
	if !explicit || math.IsNaN(f) || math.IsInf(f, 0) || px <= 0 {
		return fieldDefaultLabelPx
	}
	return px
}

// context derives the FieldContext this field publishes to its control.
func (c *fieldComp) context(p *fieldProps) FieldContext {
	fc := FieldContext{
		Invalid:  p.invalid || p.errText != "",
		Required: p.required,
	}
	if p.label != "" {
		fc.LabelRef = c.labelRef
	}
	if p.errText != "" || p.note != "" {
		fc.NoteRef = c.noteRef
	}
	return fc
}

func (c *fieldComp) buildLabel(p *fieldProps, m controlMetrics) core.Element {
	if p.label == "" {
		if p.horizontal {
			return core.Row().Style(core.NewStyle().
				Width(fieldLabelWidth(p.labelWidth, p.hasLabelWidth)).Shrink(0).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5) }).Build())
		}
		return nil
	}
	text := core.Text(p.label).Ref(c.labelRef).Style(
		core.NewStyle().TextColor(core.ColorText).FontSize(m.fontSize).Build())
	var mark core.Element
	if p.required {
		mark = core.WithSemantics(hiddenSem, core.Text(fieldRequiredMarkStr).Style(
			core.NewStyle().TextColor(core.ColorDanger).FontSize(m.fontSize).Build()))
	}
	labelStyle := core.NewStyle().DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5) })
	if p.horizontal {
		labelStyle.Width(fieldLabelWidth(p.labelWidth, p.hasLabelWidth)).Shrink(0)
	}
	return core.Row(text, mark).Style(labelStyle.Build())
}

func (c *fieldComp) buildNote(p *fieldProps) core.Element {
	msg, color := p.note, core.ColorTextMuted
	if p.errText != "" {
		msg, color = p.errText, core.ColorDanger
	}
	if msg == "" {
		return nil
	}
	return core.Text(msg).Ref(c.noteRef).Style(
		core.NewStyle().TextColor(color).TextRole(core.TextRoleCaption).
			DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5) }).Build())
}

// Build renders Root[LabelSlot, Body[Control, NoteSlot]] in both orientations so
// switching Horizontal only changes styles and never moves the control node.
func (c *fieldComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	m := resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale())

	control := core.WithEnvironment(inheritedReadOnlyEnvKey, fieldReadOnly(cx, p.readOnly), p.control)
	control = core.WithEnvironment(fieldContextEnvKey, c.context(&p), control)

	label := c.buildLabel(&p, m)
	bodySB := core.NewStyle().Column().Gap(fieldGap)
	rootSB := core.NewStyle()
	if p.horizontal {
		rootSB.Row().AlignItems(core.Start).Gap(fieldHorizontalGap)
		bodySB.Grow(1).MinWidth(0)
	} else {
		rootSB.Column().Gap(fieldGap)
	}
	body := core.Column(control, c.buildNote(&p)).Style(bodySB.Build())

	d := core.Div(label, body).Disabled(p.disabled)
	return applyRootVisual(d, rootSB.Build(), p.common)
}

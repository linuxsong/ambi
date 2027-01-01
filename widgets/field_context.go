package widgets

import "github.com/linuxsong/ambi/core"

// FieldContext is the form-field association that the nearest [Field] publishes
// to its control subtree. It carries exactly the facts a control cannot know on
// its own: which nodes name and describe it, and whether the field is invalid or
// required.
//
// Physical disabling is deliberately not part of the context: it is owned by the
// core node tree (an ancestor's Disabled flag is inherited). Read-only is
// propagated through its own environment key, see [InheritedReadOnly]. The
// nearest Field replaces the whole value; nested fields never merge their
// fields.
type FieldContext struct {
	// LabelRef binds the text node that names the control, or nil.
	LabelRef *core.Ref
	// NoteRef binds the note or error text node that describes the control, or nil.
	NoteRef *core.Ref
	// Invalid reports that the field is currently invalid.
	Invalid bool
	// Required reports that the field requires a value.
	Required bool
}

var (
	fieldContextEnvKey      = core.NewEnvironmentKey(FieldContext{})
	inheritedReadOnlyEnvKey = core.NewEnvironmentKey(false)
)

// ReadFieldContext returns the FieldContext published by the nearest enclosing
// [Field], or the zero value when ec is nil or no Field encloses it. Reading
// through a tracked context subscribes to later changes.
func ReadFieldContext(ec core.EnvironmentContext) FieldContext {
	return core.ReadEnvironment(ec, fieldContextEnvKey)
}

// InheritedReadOnly reports whether an enclosing [Field] (or a future form) marks
// the subtree read-only. Controls combine it with their own setting as
// own || InheritedReadOnly(cx). It is independent of [ClearFieldContext].
func InheritedReadOnly(ec core.EnvironmentContext) bool {
	return core.ReadEnvironment(ec, inheritedReadOnlyEnvKey)
}

// ApplyTo publishes the field association on a control's root semantics. Call it
// after the control has written its own semantics.
//
// LabelledBy is written only when hasOwnLabel is false and a label exists. A
// true hasOwnLabel includes an explicit empty own label, which blocks the Field
// label from overriding it. LabelledBy replaces any earlier relation.
// DescribedBy is always written when a note
// exists and replaces any earlier DescribedBy; a control that keeps its own
// descriptions should call ApplyTo first and then b.DescribedBy(own, f.NoteRef).
// Invalid and Required are written only when true, so a false value never
// overrides a control's own true. ApplyTo never writes Disabled or ReadOnly.
// A nil b is ignored.
func (f FieldContext) ApplyTo(b *core.SemanticsBuilder, hasOwnLabel bool) {
	if b == nil {
		return
	}
	if !hasOwnLabel && f.LabelRef != nil {
		b.LabelledBy(f.LabelRef)
	}
	if f.NoteRef != nil {
		b.DescribedBy(f.NoteRef)
	}
	if f.Invalid {
		b.Invalid(true)
	}
	if f.Required {
		b.Required(true)
	}
}

// ClearFieldContext resets the [FieldContext] for child's subtree to the zero
// value, so controls nested inside a composite control do not inherit the
// enclosing field's label, note, invalid or required state. It does not affect
// [InheritedReadOnly], physical disabling, or any control-private environment.
func ClearFieldContext(child core.Element) core.Element {
	return core.WithEnvironment(fieldContextEnvKey, FieldContext{}, child)
}

// fieldReadOnly returns own || InheritedReadOnly(ec). It is the single read path
// for effective read-only state in controls, used from Build, event handlers and
// effects alike so the value is never cached as component state.
func fieldReadOnly(ec core.EnvironmentContext, own bool) bool {
	return InheritedReadOnly(ec) || own
}

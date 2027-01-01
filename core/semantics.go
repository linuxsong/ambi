package core

import (
	"fmt"
	"math"
	"slices"
)

const maxAnnouncementsCap = 256

// setMask bits on semanticsSpec track which fields were explicitly specified on
// a Semantics declaration so nested WithSemantics wrappers merge field-by-field.
const (
	semSetRole uint64 = 1 << iota
	semSetLabel
	semSetDescription
	semSetPlaceholder
	semSetValue
	semSetValueText
	semSetRange
	semSetChecked
	semSetHasPopup
	semSetOrientation
	semSetSortDirection
	semSetLive
	semSetSelected
	semSetExpanded
	semSetActiveDescendant
	semSetLiveAtomic
	semSetInvalid
	semSetRequired
	semSetReadOnly
	semSetSecure
	semSetBusy
	semSetModal
	semSetMultiselectable
	semSetHidden
	semSetExcludeDescendants
	semSetHeadingLevel
	semSetLevel
	semSetIndex
	semSetCount
	semSetRowIndex
	semSetColumnIndex
	semSetRowCount
	semSetColumnCount
	semSetOnActivate
	semSetOnIncrement
	semSetOnDecrement
	semSetOnSetValue
	semSetOnExpand
	semSetEditable
	semSetHighlightableSuggestion
	semSetGridView
	semSetLabelledBy
	semSetDescribedBy
	semSetOnSelect
	semSetOptions
	semSetPresentationalDescendants
	semSetDisabled
)

// invalidMask bits record rejected caller inputs on a SemanticsBuilder so
// syncNodeSemantics emits deduplicated ErrInvalidInput diagnostics when
// reconciled, and later valid writes or outer overrides clear the stale bit.
const (
	semInvalidRange uint16 = 1 << iota
	semInvalidChecked
	semInvalidHasPopup
	semInvalidOrientation
	semInvalidSortDirection
	semInvalidLive
	semInvalidHeadingLevel
	semInvalidLevel
	semInvalidHeadingRoleConflict
)

type semanticsSpec struct {
	setMask     uint64
	invalidMask uint16

	role        SemanticRole
	label       string
	description string
	placeholder string
	value       string
	valueText   string

	minVal   float64
	maxVal   float64
	hasRange bool

	checked       TriState
	hasPopup      PopupKind
	orientation   SemanticOrientation
	sortDirection SortDirection
	live          LivePoliteness

	selected                  bool
	expanded                  bool
	hasExpanded               bool
	liveAtomic                bool
	invalid                   bool
	required                  bool
	readOnly                  bool
	secure                    bool
	busy                      bool
	disabled                  bool
	modal                     bool
	multiselectable           bool
	hidden                    bool
	excludeDescendants        bool
	presentationalDescendants bool
	editable                  bool
	highlightableSuggestion   bool
	gridView                  bool

	level int

	index        int
	count        int
	hasIndex     bool
	hasCount     bool
	headingLevel uint8

	rowIndex       int
	columnIndex    int
	rowCount       int
	columnCount    int
	hasRowIndex    bool
	hasColumnIndex bool
	hasRowCount    bool
	hasColumnCount bool

	activeDescendant *Ref
	labelledBy       semRefList
	describedBy      semRefList

	options     []string
	onActivate  func(*Cx)
	onIncrement func(*Cx)
	onDecrement func(*Cx)
	onSetValue  func(*Cx, string) bool
	onExpand    func(*Cx, bool)
	onSelect    func(*Cx, bool)
}

// semRefList stores deduplicated non-nil *Ref targets inline for 0/1 targets
// (zero heap allocations) and spills extra targets into more (len >= 1).
type semRefList struct {
	one  *Ref
	more []*Ref
}

func makeSemRefList(targets []*Ref) semRefList {
	var out semRefList
	for _, r := range targets {
		if r == nil {
			continue
		}
		if out.one == nil {
			out.one = r
			continue
		}
		if r == out.one {
			continue
		}
		if slices.Contains(out.more, r) {
			continue
		}
		out.more = append(out.more, r)
	}
	return out
}

func (l semRefList) empty() bool {
	return l.one == nil
}

func (l semRefList) len() int {
	if l.one == nil {
		return 0
	}
	return 1 + len(l.more)
}

func (l semRefList) at(i int) *Ref {
	if i == 0 {
		return l.one
	}
	return l.more[i-1]
}

func (l semRefList) equalRefs(other semRefList) bool {
	if l.one != other.one {
		return false
	}
	return slices.Equal(l.more, other.more)
}

type semanticsCold struct {
	spec    semanticsSpec
	diagSig uint16
}

// Semantics is an immutable 8-byte semantic declaration value handle.
type Semantics struct {
	spec *semanticsSpec
}

// IsZero reports whether s carries no semantic declarations.
func (s Semantics) IsZero() bool {
	return s.spec == nil || s.spec.setMask == 0
}

// SemanticsBuilder is a 16-byte copy-on-write builder matching StyleBuilder
// ergonomics. All mutating methods are nil-receiver safe (returning nil) and
// clone internal storage if mutated after Build.
type SemanticsBuilder struct {
	spec  *semanticsSpec
	built bool
}

// NewSemantics creates a new SemanticsBuilder.
func NewSemantics() *SemanticsBuilder {
	return &SemanticsBuilder{}
}

func (b *SemanticsBuilder) mutate() *semanticsSpec {
	if b.spec == nil {
		b.spec = &semanticsSpec{}
		b.built = false
		return b.spec
	}
	if b.built {
		cp := *b.spec
		b.spec = &cp
		b.built = false
	}
	return b.spec
}

// Build finalizes b into an immutable Semantics handle. Unmutated or nil
// builders return the zero Semantics value with zero allocations.
func (b *SemanticsBuilder) Build() Semantics {
	if b == nil || b.spec == nil || b.spec.setMask == 0 {
		return Semantics{}
	}
	b.built = true
	return Semantics{spec: b.spec}
}

func normFiniteFloat64Zero(v float64) float64 {
	if v == 0 {
		return 0
	}
	return v
}

// Role sets the explicit semantic role.
func (b *SemanticsBuilder) Role(role SemanticRole) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetRole
	s.role = role
	return b
}

// Label sets the explicit accessible label.
func (b *SemanticsBuilder) Label(label string) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetLabel
	s.label = label
	return b
}

// Description sets the accessible description / help text.
func (b *SemanticsBuilder) Description(description string) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetDescription
	s.description = description
	return b
}

// Placeholder sets the accessible placeholder text.
func (b *SemanticsBuilder) Placeholder(placeholder string) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetPlaceholder
	s.placeholder = placeholder
	return b
}

// Value sets the accessible value string.
func (b *SemanticsBuilder) Value(value string) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetValue
	s.value = value
	return b
}

// ValueText sets the localized human-readable value text.
func (b *SemanticsBuilder) ValueText(valueText string) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetValueText
	s.valueText = valueText
	return b
}

// Range sets the numeric value bounds [minVal, maxVal]. Non-finite values or
// minVal > maxVal clear the range and record an ErrInvalidInput diagnostic when
// reconciled; subsequent valid Range or ClearRange calls clear the diagnostic.
func (b *SemanticsBuilder) Range(minVal, maxVal float64) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetRange
	if math.IsNaN(minVal) || math.IsInf(minVal, 0) || math.IsNaN(maxVal) || math.IsInf(maxVal, 0) || minVal > maxVal {
		s.hasRange = false
		s.minVal = 0
		s.maxVal = 0
		s.invalidMask |= semInvalidRange
		return b
	}
	s.hasRange = true
	s.minVal = normFiniteFloat64Zero(minVal)
	s.maxVal = normFiniteFloat64Zero(maxVal)
	s.invalidMask &^= semInvalidRange
	return b
}

// ClearRange explicitly clears any inherited or inner numeric range bounds and
// any stale range validation error.
func (b *SemanticsBuilder) ClearRange() *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetRange
	s.hasRange = false
	s.minVal = 0
	s.maxVal = 0
	s.invalidMask &^= semInvalidRange
	return b
}

// Checked sets the three-valued checkable state.
func (b *SemanticsBuilder) Checked(state TriState) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetChecked
	if !state.valid() {
		s.checked = TriStateUnset
		s.invalidMask |= semInvalidChecked
		return b
	}
	s.checked = state
	s.invalidMask &^= semInvalidChecked
	return b
}

// HasPopup sets the associated popup kind.
func (b *SemanticsBuilder) HasPopup(kind PopupKind) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetHasPopup
	if !kind.valid() {
		s.hasPopup = PopupNone
		s.invalidMask |= semInvalidHasPopup
		return b
	}
	s.hasPopup = kind
	s.invalidMask &^= semInvalidHasPopup
	return b
}

// Orientation sets the widget orientation.
func (b *SemanticsBuilder) Orientation(orientation SemanticOrientation) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetOrientation
	if !orientation.valid() {
		s.orientation = OrientationUnset
		s.invalidMask |= semInvalidOrientation
		return b
	}
	s.orientation = orientation
	s.invalidMask &^= semInvalidOrientation
	return b
}

// SortDirection sets the sort direction for a column header or grid column.
func (b *SemanticsBuilder) SortDirection(dir SortDirection) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetSortDirection
	if !dir.valid() {
		s.sortDirection = SortNone
		s.invalidMask |= semInvalidSortDirection
		return b
	}
	s.sortDirection = dir
	s.invalidMask &^= semInvalidSortDirection
	return b
}

// Live sets the live region politeness level.
func (b *SemanticsBuilder) Live(politeness LivePoliteness) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetLive
	if !politeness.valid() {
		s.live = LiveUnset
		s.invalidMask |= semInvalidLive
		return b
	}
	s.live = politeness
	s.invalidMask &^= semInvalidLive
	return b
}

// Selected sets whether the node is selected.
func (b *SemanticsBuilder) Selected(selected bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetSelected
	s.selected = selected
	return b
}

// Expanded marks the node as expandable with the given open state.
func (b *SemanticsBuilder) Expanded(expanded bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetExpanded
	s.hasExpanded = true
	s.expanded = expanded
	return b
}

// ClearExpanded explicitly clears any expandable state on the node.
func (b *SemanticsBuilder) ClearExpanded() *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetExpanded
	s.hasExpanded = false
	s.expanded = false
	return b
}

// ActiveDescendant binds the active descendant relation to target.
func (b *SemanticsBuilder) ActiveDescendant(target *Ref) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetActiveDescendant
	s.activeDescendant = target
	return b
}

// LabelledBy replaces the LabelledBy relation target list on b. Passing no
// arguments (or only nil targets) clears the relation. Nil targets are ignored
// and duplicate *Ref pointers are deduplicated while preserving first-seen order.
// Targets may be explicit-ID or anonymous mounted nodes bound via Ref, provided
// the target actually exports to the semantic tree (e.g. Text, TextLink, controls,
// explicit-ID nodes, or containers carrying semantics such as RoleGroup; bare
// unsemantic layout Div/Row nodes are spliced out and skipped).
func (b *SemanticsBuilder) LabelledBy(targets ...*Ref) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetLabelledBy
	s.labelledBy = makeSemRefList(targets)
	return b
}

// DescribedBy replaces the DescribedBy relation target list on b. Passing no
// arguments (or only nil targets) clears the relation. Nil targets are ignored
// and duplicate *Ref pointers are deduplicated while preserving first-seen order.
// Target export eligibility follows the same contract as LabelledBy.
func (b *SemanticsBuilder) DescribedBy(targets ...*Ref) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetDescribedBy
	s.describedBy = makeSemRefList(targets)
	return b
}

// LiveAtomic controls whether the entire live region is announced on updates.
func (b *SemanticsBuilder) LiveAtomic(atomic bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetLiveAtomic
	s.liveAtomic = atomic
	return b
}

// Invalid marks whether the node's current value is invalid.
func (b *SemanticsBuilder) Invalid(invalid bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetInvalid
	s.invalid = invalid
	return b
}

// Required marks whether the form control requires a value.
func (b *SemanticsBuilder) Required(required bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetRequired
	s.required = required
	return b
}

// ReadOnly marks whether the control cannot be edited or toggled by the user.
func (b *SemanticsBuilder) ReadOnly(readOnly bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetReadOnly
	s.readOnly = readOnly
	return b
}

// Secure marks a password or secret input whose value and valueText are always
// redacted across semantic trees and accessibility trees.
func (b *SemanticsBuilder) Secure(secure bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetSecure
	s.secure = secure
	return b
}

// Busy marks only this node as busy (never inherited by descendants).
func (b *SemanticsBuilder) Busy(busy bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetBusy
	s.busy = busy
	return b
}

// Disabled marks only this node as semantically disabled (never inherited by
// descendants, never sets flagDisabled, and never prunes keyboard focus).
// Exported semantics report the logical OR of physical and semantic disabled
// state; focus eligibility continues to be signaled by HasAction("focus").
//
// It affects only exported semantics and non-focus accessibility/agent actions;
// pointer, keyboard, shortcut, paste, and IME input keep their physical behavior.
// To also block physical activation or text editing while staying focusable,
// pair it with BlockActivation(true) or EditableTextSpec.ReadOnly respectively.
func (b *SemanticsBuilder) Disabled(disabled bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetDisabled
	s.disabled = disabled
	return b
}

// Modal marks a dialog's modal scope.
func (b *SemanticsBuilder) Modal(modal bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetModal
	s.modal = modal
	return b
}

// Multiselectable marks a collection that supports selecting multiple items.
func (b *SemanticsBuilder) Multiselectable(multi bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetMultiselectable
	s.multiselectable = multi
	return b
}

// Editable marks a control (such as an editable combobox) as directly text-editable.
func (b *SemanticsBuilder) Editable(editable bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetEditable
	s.editable = editable
	return b
}

// HighlightableSuggestion marks an option as a highlightable autocomplete/completion suggestion.
func (b *SemanticsBuilder) HighlightableSuggestion(highlightable bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetHighlightableSuggestion
	s.highlightableSuggestion = highlightable
	return b
}

// GridView marks a collection or cell as using grid-view layout semantics.
func (b *SemanticsBuilder) GridView(gridView bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetGridView
	s.gridView = gridView
	return b
}

// Hidden excludes the node and its same-layer descendants from the semantic
// and accessibility trees without affecting visual layout or hit testing.
func (b *SemanticsBuilder) Hidden(hidden bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetHidden
	s.hidden = hidden
	return b
}

// ExcludeDescendants excludes same-layer descendants from the semantic and
// accessibility trees while keeping this node exported.
func (b *SemanticsBuilder) ExcludeDescendants(exclude bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetExcludeDescendants
	s.excludeDescendants = exclude
	return b
}

// PresentationalDescendants prunes same-layer semantic descendants (nodes,
// states, and actions) while still allowing collectText to derive plain text
// labels from visible presentational descendants (WAI-ARIA 1.2 §5.2.9).
func (b *SemanticsBuilder) PresentationalDescendants(presentational bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetPresentationalDescendants
	s.presentationalDescendants = presentational
	return b
}

// HeadingLevel sets the heading level (1..6). Values <= 0 clear the heading
// level; values > 6 clear it and record an ErrInvalidInput diagnostic. When no
// explicit Role is set, a valid heading level implies RoleHeading. When both
// HeadingLevel(1..6) and Level are set on a RoleHeading, HeadingLevel takes
// precedence.
func (b *SemanticsBuilder) HeadingLevel(level int) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetHeadingLevel
	if level <= 0 {
		s.headingLevel = 0
		s.invalidMask &^= semInvalidHeadingLevel
		return b
	}
	if level > 6 {
		s.headingLevel = 0
		s.invalidMask |= semInvalidHeadingLevel
		return b
	}
	s.headingLevel = uint8(level)
	s.invalidMask &^= semInvalidHeadingLevel
	return b
}

// Level sets the 1-based hierarchical depth (e.g. tree item level). Values == 0
// clear the level; negative values clear it and record an ErrInvalidInput
// diagnostic.
func (b *SemanticsBuilder) Level(level int) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetLevel
	if level < 0 {
		s.level = 0
		s.invalidMask |= semInvalidLevel
		return b
	}
	s.level = level
	s.invalidMask &^= semInvalidLevel
	return b
}

// Index sets the 0-based position in set. Negative values clear the coordinate.
func (b *SemanticsBuilder) Index(index int) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetIndex
	if index < 0 {
		s.hasIndex = false
		s.index = 0
		return b
	}
	s.hasIndex = true
	s.index = index
	return b
}

// Count sets the 0-based collection size. Negative values clear the coordinate.
func (b *SemanticsBuilder) Count(count int) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetCount
	if count < 0 {
		s.hasCount = false
		s.count = 0
		return b
	}
	s.hasCount = true
	s.count = count
	return b
}

// RowIndex sets the 0-based row index. Negative values clear the coordinate.
func (b *SemanticsBuilder) RowIndex(index int) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetRowIndex
	if index < 0 {
		s.hasRowIndex = false
		s.rowIndex = 0
		return b
	}
	s.hasRowIndex = true
	s.rowIndex = index
	return b
}

// ColumnIndex sets the 0-based column index. Negative values clear the coordinate.
func (b *SemanticsBuilder) ColumnIndex(index int) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetColumnIndex
	if index < 0 {
		s.hasColumnIndex = false
		s.columnIndex = 0
		return b
	}
	s.hasColumnIndex = true
	s.columnIndex = index
	return b
}

// RowCount sets the row count. Negative values clear the coordinate.
func (b *SemanticsBuilder) RowCount(count int) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetRowCount
	if count < 0 {
		s.hasRowCount = false
		s.rowCount = 0
		return b
	}
	s.hasRowCount = true
	s.rowCount = count
	return b
}

// ColumnCount sets the column count. Negative values clear the coordinate.
func (b *SemanticsBuilder) ColumnCount(count int) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetColumnCount
	if count < 0 {
		s.hasColumnCount = false
		s.columnCount = 0
		return b
	}
	s.hasColumnCount = true
	s.columnCount = count
	return b
}

// OnActivate attaches a semantic activate/toggle handler. Passing nil explicitly
// clears any inner OnActivate handler when merged.
func (b *SemanticsBuilder) OnActivate(fn func(*Cx)) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetOnActivate
	s.onActivate = fn
	return b
}

// OnIncrement attaches a semantic increment handler. Passing nil clears any
// inner OnIncrement handler when merged.
func (b *SemanticsBuilder) OnIncrement(fn func(*Cx)) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetOnIncrement
	s.onIncrement = fn
	return b
}

// OnDecrement attaches a semantic decrement handler. Passing nil clears any
// inner OnDecrement handler when merged.
func (b *SemanticsBuilder) OnDecrement(fn func(*Cx)) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetOnDecrement
	s.onDecrement = fn
	return b
}

// OnSetValue attaches a semantic set_value handler. Returning true accepts the
// value; returning false rejects it with semActionInvalidValue (unless dispatch
// was revoked). Passing nil clears any inner OnSetValue handler when merged.
func (b *SemanticsBuilder) OnSetValue(fn func(cx *Cx, value string) bool) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetOnSetValue
	s.onSetValue = fn
	return b
}

// OnExpand attaches a semantic expand/collapse handler. Passing nil clears any
// inner OnExpand handler when merged.
func (b *SemanticsBuilder) OnExpand(fn func(*Cx, bool)) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetOnExpand
	s.onExpand = fn
	return b
}

// OnSelect registers a semantic selection callback (selected=true for select,
// selected=false for deselect inside multiselectable containers). Passing nil
// explicitly clears any inner OnSelect handler when merged.
func (b *SemanticsBuilder) OnSelect(fn func(cx *Cx, selected bool)) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetOnSelect
	s.onSelect = fn
	return b
}

// Options sets selectable choices or search suggestions on the semantic node.
// Canonical three-state semantics: nil omits/clears (clears inner options on merge),
// non-nil empty []string{} exports "options":[], non-empty exports cloned items.
func (b *SemanticsBuilder) Options(options []string) *SemanticsBuilder {
	if b == nil {
		return nil
	}
	s := b.mutate()
	s.setMask |= semSetOptions
	s.options = slices.Clone(options)
	return b
}

type semanticsWrapperElement struct {
	sem   Semantics
	child Element
}

func (*semanticsWrapperElement) isElement() {}

func (w *semanticsWrapperElement) isNilElem() bool { return w == nil }

func (w *semanticsWrapperElement) wrappedChild() Element {
	if w == nil {
		return nil
	}
	return w.child
}

// WithSemantics attaches immutable semantic declarations to a 0/1-root child
// without creating a RenderNode. Nested WithSemantics wrappers merge
// field-by-field with outer fields overriding inner fields. Valid empty
// single-slot subtrees return emptySlotSingleton with zero allocation;
// multi-element control flow is rejected during reconciliation via
// reconcileSingleRoot.
func WithSemantics(sem Semantics, child Element) Element {
	if isEmptyElement(child) {
		return emptySlotSingleton
	}
	_, hasContent, err := unwrapSingleSlot(child)
	if err == nil && !hasContent {
		return emptySlotSingleton
	}
	return &semanticsWrapperElement{
		sem:   sem,
		child: child,
	}
}

func replaceInvalidBit(dst uint16, outer uint16, bit uint16) uint16 {
	return (dst &^ bit) | (outer & bit)
}

// mergeSemanticsSpecs merges outer over inner field-by-field based on
// outer.setMask. Whenever outer overrides a validated field, its corresponding
// invalidMask bit replaces inner's bit so a valid outer override clears stale
// inner diagnostics.
func mergeSemanticsSpecs(outer, inner *semanticsSpec) semanticsSpec {
	if inner == nil {
		if outer == nil {
			return semanticsSpec{}
		}
		return *outer
	}
	if outer == nil {
		return *inner
	}
	out := *inner
	m := outer.setMask
	out.setMask |= m
	mergeSemanticsTextAndRange(&out, outer, m)
	mergeSemanticsEnumsAndFlags(&out, outer, m)
	mergeSemanticsCoordsAndHandlers(&out, outer, m)
	return out
}

func mergeSemanticsTextAndRange(out, outer *semanticsSpec, m uint64) {
	if m&semSetRole != 0 {
		out.role = outer.role
	}
	if m&semSetLabel != 0 {
		out.label = outer.label
	}
	if m&semSetDescription != 0 {
		out.description = outer.description
	}
	if m&semSetPlaceholder != 0 {
		out.placeholder = outer.placeholder
	}
	if m&semSetValue != 0 {
		out.value = outer.value
	}
	if m&semSetValueText != 0 {
		out.valueText = outer.valueText
	}
	if m&semSetRange != 0 {
		out.hasRange = outer.hasRange
		out.minVal = outer.minVal
		out.maxVal = outer.maxVal
		out.invalidMask = replaceInvalidBit(out.invalidMask, outer.invalidMask, semInvalidRange)
	}
	if m&semSetOptions != 0 {
		out.options = outer.options
	}
}

func mergeSemanticsEnumsAndFlags(out, outer *semanticsSpec, m uint64) {
	if m&semSetChecked != 0 {
		out.checked = outer.checked
		out.invalidMask = replaceInvalidBit(out.invalidMask, outer.invalidMask, semInvalidChecked)
	}
	if m&semSetHasPopup != 0 {
		out.hasPopup = outer.hasPopup
		out.invalidMask = replaceInvalidBit(out.invalidMask, outer.invalidMask, semInvalidHasPopup)
	}
	if m&semSetOrientation != 0 {
		out.orientation = outer.orientation
		out.invalidMask = replaceInvalidBit(out.invalidMask, outer.invalidMask, semInvalidOrientation)
	}
	if m&semSetSortDirection != 0 {
		out.sortDirection = outer.sortDirection
		out.invalidMask = replaceInvalidBit(out.invalidMask, outer.invalidMask, semInvalidSortDirection)
	}
	if m&semSetLive != 0 {
		out.live = outer.live
		out.invalidMask = replaceInvalidBit(out.invalidMask, outer.invalidMask, semInvalidLive)
	}
	if m&semSetSelected != 0 {
		out.selected = outer.selected
	}
	if m&semSetExpanded != 0 {
		out.hasExpanded = outer.hasExpanded
		out.expanded = outer.expanded
	}
	if m&semSetActiveDescendant != 0 {
		out.activeDescendant = outer.activeDescendant
	}
	if m&semSetLabelledBy != 0 {
		out.labelledBy = outer.labelledBy
	}
	if m&semSetDescribedBy != 0 {
		out.describedBy = outer.describedBy
	}
	mergeSemanticsBoolFlags(out, outer, m)
}

func mergeSemanticsBoolFlags(out, outer *semanticsSpec, m uint64) {
	if m&semSetLiveAtomic != 0 {
		out.liveAtomic = outer.liveAtomic
	}
	if m&semSetInvalid != 0 {
		out.invalid = outer.invalid
	}
	if m&semSetRequired != 0 {
		out.required = outer.required
	}
	if m&semSetReadOnly != 0 {
		out.readOnly = outer.readOnly
	}
	if m&semSetSecure != 0 {
		out.secure = outer.secure
	}
	if m&semSetBusy != 0 {
		out.busy = outer.busy
	}
	if m&semSetDisabled != 0 {
		out.disabled = outer.disabled
	}
	if m&semSetModal != 0 {
		out.modal = outer.modal
	}
	if m&semSetMultiselectable != 0 {
		out.multiselectable = outer.multiselectable
	}
	if m&semSetHidden != 0 {
		out.hidden = outer.hidden
	}
	if m&semSetExcludeDescendants != 0 {
		out.excludeDescendants = outer.excludeDescendants
	}
	if m&semSetPresentationalDescendants != 0 {
		out.presentationalDescendants = outer.presentationalDescendants
	}
	if m&semSetEditable != 0 {
		out.editable = outer.editable
	}
	if m&semSetHighlightableSuggestion != 0 {
		out.highlightableSuggestion = outer.highlightableSuggestion
	}
	if m&semSetGridView != 0 {
		out.gridView = outer.gridView
	}
}

func mergeSemanticsCoordsAndHandlers(out, outer *semanticsSpec, m uint64) {
	if m&semSetHeadingLevel != 0 {
		out.headingLevel = outer.headingLevel
		out.invalidMask = replaceInvalidBit(out.invalidMask, outer.invalidMask, semInvalidHeadingLevel)
	}
	if m&semSetLevel != 0 {
		out.level = outer.level
		out.invalidMask = replaceInvalidBit(out.invalidMask, outer.invalidMask, semInvalidLevel)
	}
	if m&semSetIndex != 0 {
		out.hasIndex = outer.hasIndex
		out.index = outer.index
	}
	if m&semSetCount != 0 {
		out.hasCount = outer.hasCount
		out.count = outer.count
	}
	if m&semSetRowIndex != 0 {
		out.hasRowIndex = outer.hasRowIndex
		out.rowIndex = outer.rowIndex
	}
	if m&semSetColumnIndex != 0 {
		out.hasColumnIndex = outer.hasColumnIndex
		out.columnIndex = outer.columnIndex
	}
	if m&semSetRowCount != 0 {
		out.hasRowCount = outer.hasRowCount
		out.rowCount = outer.rowCount
	}
	if m&semSetColumnCount != 0 {
		out.hasColumnCount = outer.hasColumnCount
		out.columnCount = outer.columnCount
	}
	if m&semSetOnActivate != 0 {
		out.onActivate = outer.onActivate
	}
	if m&semSetOnIncrement != 0 {
		out.onIncrement = outer.onIncrement
	}
	if m&semSetOnDecrement != 0 {
		out.onDecrement = outer.onDecrement
	}
	if m&semSetOnSetValue != 0 {
		out.onSetValue = outer.onSetValue
	}
	if m&semSetOnExpand != 0 {
		out.onExpand = outer.onExpand
	}
	if m&semSetOnSelect != 0 {
		out.onSelect = outer.onSelect
	}
}

func normalizeSemanticsSpec(raw semanticsSpec) (semanticsSpec, uint16) {
	diag := raw.invalidMask
	if raw.headingLevel > 0 && raw.role != RoleNone && raw.role != RoleHeading {
		raw.headingLevel = 0
		diag |= semInvalidHeadingRoleConflict
	}
	return raw, diag
}

func reportSemanticsInvalidDiag(t *treeStore, mask uint16) {
	if t == nil || mask == 0 || t.arena.isVerifyArena || (t.app != nil && t.app.isVerifyReadOnly()) {
		return
	}
	emit := func(err error) {
		if t.win != nil {
			t.win.reportWindowError(err)
			return
		}
		if t.app != nil {
			t.app.recordAppError(err)
		}
	}
	if mask&semInvalidRange != 0 {
		emit(fmt.Errorf("core: semantics Range requires finite min <= max: %w", ErrInvalidInput))
	}
	if mask&semInvalidChecked != 0 {
		emit(fmt.Errorf("core: semantics Checked value out of range: %w", ErrInvalidInput))
	}
	if mask&semInvalidHasPopup != 0 {
		emit(fmt.Errorf("core: semantics HasPopup value out of range: %w", ErrInvalidInput))
	}
	if mask&semInvalidOrientation != 0 {
		emit(fmt.Errorf("core: semantics Orientation value out of range: %w", ErrInvalidInput))
	}
	if mask&semInvalidSortDirection != 0 {
		emit(fmt.Errorf("core: semantics SortDirection value out of range: %w", ErrInvalidInput))
	}
	if mask&semInvalidLive != 0 {
		emit(fmt.Errorf("core: semantics Live value out of range: %w", ErrInvalidInput))
	}
	if mask&semInvalidHeadingLevel != 0 {
		emit(fmt.Errorf("core: semantics HeadingLevel must be in 1..6: %w", ErrInvalidInput))
	}
	if mask&semInvalidLevel != 0 {
		emit(fmt.Errorf("core: semantics Level must be non-negative: %w", ErrInvalidInput))
	}
	if mask&semInvalidHeadingRoleConflict != 0 {
		emit(fmt.Errorf("core: semantics HeadingLevel conflicts with non-heading Role: %w", ErrInvalidInput))
	}
}

// semanticsSpecEquivalent is the sole semantic specification equivalence
// predicate shared by syncNodeSemantics and Oracle compareNodeSemantics. It
// compares normalized scalar/presence fields, callback nil/non-nil presence,
// and resolved ActiveDescendant target NodeIDs.
func semanticsSpecEquivalent(a, b *semanticsSpec, aActiveTarget, bActiveTarget NodeID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return semanticsScalarsEqual(a, b) &&
		semanticsCoordsEqual(a, b) &&
		semanticsCallbacksPresentEqual(a, b) &&
		aActiveTarget == bActiveTarget
}

func specHasSignificantSemantics(sp *semanticsSpec) bool {
	return sp != nil && sp.setMask&^semSetHidden != 0
}

func semanticsOptionsEqual(a, b []string) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	return slices.Equal(a, b)
}

func semanticsScalarsEqual(a, b *semanticsSpec) bool {
	return a.role == b.role &&
		specHasSignificantSemantics(a) == specHasSignificantSemantics(b) &&
		(a.setMask&semSetLabel != 0) == (b.setMask&semSetLabel != 0) &&
		a.label == b.label &&
		(a.setMask&semSetDescription != 0) == (b.setMask&semSetDescription != 0) &&
		a.description == b.description &&
		(a.setMask&semSetPlaceholder != 0) == (b.setMask&semSetPlaceholder != 0) &&
		a.placeholder == b.placeholder &&
		(a.setMask&semSetValue != 0) == (b.setMask&semSetValue != 0) &&
		a.value == b.value &&
		a.valueText == b.valueText &&
		a.hasRange == b.hasRange &&
		(!a.hasRange || (math.Float64bits(a.minVal) == math.Float64bits(b.minVal) && math.Float64bits(a.maxVal) == math.Float64bits(b.maxVal))) &&
		a.checked == b.checked &&
		a.hasPopup == b.hasPopup &&
		a.orientation == b.orientation &&
		a.sortDirection == b.sortDirection &&
		a.live == b.live &&
		a.selected == b.selected &&
		a.hasExpanded == b.hasExpanded &&
		(!a.hasExpanded || a.expanded == b.expanded) &&
		a.liveAtomic == b.liveAtomic &&
		a.invalid == b.invalid &&
		a.required == b.required &&
		a.readOnly == b.readOnly &&
		a.secure == b.secure &&
		a.busy == b.busy &&
		a.disabled == b.disabled &&
		a.modal == b.modal &&
		(a.setMask&semSetMultiselectable != 0) == (b.setMask&semSetMultiselectable != 0) &&
		a.multiselectable == b.multiselectable &&
		a.hidden == b.hidden &&
		a.excludeDescendants == b.excludeDescendants &&
		a.presentationalDescendants == b.presentationalDescendants &&
		a.editable == b.editable &&
		a.highlightableSuggestion == b.highlightableSuggestion &&
		a.gridView == b.gridView &&
		semanticsOptionsEqual(a.options, b.options)
}

func semanticsCoordsEqual(a, b *semanticsSpec) bool {
	return a.headingLevel == b.headingLevel &&
		a.level == b.level &&
		a.hasIndex == b.hasIndex &&
		(!a.hasIndex || a.index == b.index) &&
		a.hasCount == b.hasCount &&
		(!a.hasCount || a.count == b.count) &&
		a.hasRowIndex == b.hasRowIndex &&
		(!a.hasRowIndex || a.rowIndex == b.rowIndex) &&
		a.hasColumnIndex == b.hasColumnIndex &&
		(!a.hasColumnIndex || a.columnIndex == b.columnIndex) &&
		a.hasRowCount == b.hasRowCount &&
		(!a.hasRowCount || a.rowCount == b.rowCount) &&
		a.hasColumnCount == b.hasColumnCount &&
		(!a.hasColumnCount || a.columnCount == b.columnCount)
}

func semanticsCallbacksPresentEqual(a, b *semanticsSpec) bool {
	return (a.onActivate != nil) == (b.onActivate != nil) &&
		(a.onIncrement != nil) == (b.onIncrement != nil) &&
		(a.onDecrement != nil) == (b.onDecrement != nil) &&
		(a.onSetValue != nil) == (b.onSetValue != nil) &&
		(a.onExpand != nil) == (b.onExpand != nil) &&
		(a.onSelect != nil) == (b.onSelect != nil)
}

func resolveRawRefTarget(t *treeStore, r *Ref) NodeID {
	if t == nil || r == nil || len(t.refs) == 0 {
		return 0
	}
	return t.refs[r]
}

func semRefListsTargetEqual(aTree, bTree *treeStore, a, b *semRefList, mainToRef map[NodeID]NodeID) bool {
	n := a.len()
	if n != b.len() {
		return false
	}
	for i := range n {
		aid := resolveRawRefTarget(aTree, a.at(i))
		if mainToRef != nil && aid.Valid() {
			aid = mainToRef[aid]
		}
		if aid != resolveRawRefTarget(bTree, b.at(i)) {
			return false
		}
	}
	return true
}

// specHasExternalRelationRefs reports whether sp declares LabelledBy or
// DescribedBy refs (orthogonal to activeDescendant for semOut propagation).
func specHasExternalRelationRefs(sp *semanticsSpec) bool {
	if sp == nil {
		return false
	}
	if !sp.labelledBy.empty() {
		return true
	}
	return !sp.describedBy.empty()
}

func specHasRelationRefs(sp *semanticsSpec) bool {
	if sp == nil {
		return false
	}
	if sp.activeDescendant != nil {
		return true
	}
	return specHasExternalRelationRefs(sp)
}

func syncNodeSemantics(t *treeStore, n *RenderNode, c *nodeCold, nextRaw *semanticsSpec) {
	oldCold := c.semantics
	if nextRaw == nil || nextRaw.setMask == 0 {
		if oldCold == nil {
			return
		}
		visChanged := oldCold.spec.hidden || oldCold.spec.excludeDescendants || oldCold.spec.presentationalDescendants
		c.semantics = nil
		t.setRelationHost(n.id, false)
		t.markDirty(n, dirtySemantics)
		if visChanged {
			t.ids.dirty = true
		}
		return
	}

	norm, diagMask := normalizeSemanticsSpec(*nextRaw)
	if oldCold == nil {
		c.semantics = &semanticsCold{
			spec:    norm,
			diagSig: diagMask,
		}
		t.setRelationHost(n.id, specHasRelationRefs(&norm))
		reportSemanticsInvalidDiag(t, diagMask)
		t.markDirty(n, dirtySemantics)
		if norm.hidden || norm.excludeDescendants || norm.presentationalDescendants {
			t.ids.dirty = true
		}
		return
	}

	if newBits := diagMask &^ oldCold.diagSig; newBits != 0 {
		reportSemanticsInvalidDiag(t, newBits)
	}
	oldCold.diagSig = diagMask
	oldSpec := oldCold.spec
	oldTarget := resolveRawRefTarget(t, oldSpec.activeDescendant)
	nextTarget := resolveRawRefTarget(t, norm.activeDescendant)
	visChanged := oldSpec.hidden != norm.hidden ||
		oldSpec.excludeDescendants != norm.excludeDescendants ||
		oldSpec.presentationalDescendants != norm.presentationalDescendants
	changed := !semanticsSpecEquivalent(&oldSpec, &norm, oldTarget, nextTarget) ||
		oldSpec.activeDescendant != norm.activeDescendant ||
		!oldSpec.labelledBy.equalRefs(norm.labelledBy) ||
		!oldSpec.describedBy.equalRefs(norm.describedBy)
	// Always store the latest spec so closure pointers and relation refs stay fresh.
	oldCold.spec = norm
	t.setRelationHost(n.id, specHasRelationRefs(&norm))
	if changed {
		t.markDirty(n, dirtySemantics)
	}
	if visChanged {
		t.ids.dirty = true
	}
}

// Announcement records an imperative accessibility announcement submitted via
// Cx.Announce or Window.Announce.
type Announcement struct {
	Text       string
	Politeness LivePoliteness
}

// Announce records an imperative accessibility announcement on cx's window.
// It is silently ignored during VerifyReadOnly, panics with lifecyclePhaseError
// during protected frame phases, and ignores offline, hidden, closed, empty, or
// non-polite/non-assertive calls.
func (cx *Cx) Announce(text string, politeness LivePoliteness) {
	if cx == nil {
		return
	}
	app := cx.app
	if app == nil && cx.win != nil {
		app = cx.win.app
	}
	if app != nil {
		if app.isVerifyReadOnly() {
			return
		}
		var pipe *framePipeline
		if cx.win != nil {
			pipe = cx.win.pipeline
		}
		checkWindowStateWriteAllowed(app, pipe, "Cx.Announce")
	}
	if cx.offline != nil || cx.win == nil || cx.win.closed || cx.win.hidden {
		return
	}
	cx.win.recordAnnouncement(text, politeness)
}

// Announce records an imperative accessibility announcement on w.
// It is silently ignored on nil/closed windows or during VerifyReadOnly, panics
// with lifecyclePhaseError during protected frame phases, and ignores hidden,
// empty, or non-polite/non-assertive calls.
func (w *Window) Announce(text string, politeness LivePoliteness) {
	if w == nil || w.closed {
		return
	}
	if w.app != nil && w.app.isVerifyReadOnly() {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.Announce")
	if w.hidden {
		return
	}
	w.recordAnnouncement(text, politeness)
}

func (w *Window) recordAnnouncement(text string, politeness LivePoliteness) {
	if text == "" || (politeness != LivePolite && politeness != LiveAssertive) {
		return
	}
	if len(w.announcements) >= maxAnnouncementsCap {
		copy(w.announcements, w.announcements[1:])
		w.announcements[len(w.announcements)-1] = Announcement{
			Text:       text,
			Politeness: politeness,
		}
		return
	}
	w.announcements = append(w.announcements, Announcement{
		Text:       text,
		Politeness: politeness,
	})
}

func (w *Window) clearAnnouncements() {
	if w == nil || w.closed {
		return
	}
	if w.app != nil && w.app.isVerifyReadOnly() {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.ClearAnnouncements")
	clear(w.announcements)
	w.announcements = w.announcements[:0]
}

var (
	_ Element            = (*semanticsWrapperElement)(nil)
	_ nilCheckable       = (*semanticsWrapperElement)(nil)
	_ transparentWrapper = (*semanticsWrapperElement)(nil)
)

package core

import "time"

// Style is an immutable, concurrency-safe 8-byte style value handle.
// Its zero value represents an empty no-op style.
type Style struct {
	spec *styleSpec
}

// IsZero reports whether s carries no style declarations or interaction states.
func (s Style) IsZero() bool {
	return s.spec == nil
}

type styleSpec struct {
	core   resolvedStyle
	states *stateStyleTable
}

type stateStyleTable struct {
	hover, focusWithin, focus, active, disabled, dragging, dragOver *resolvedStyle
}

func (t *stateStyleTable) isEmpty() bool {
	return t == nil ||
		(t.hover == nil && t.focusWithin == nil && t.focus == nil && t.active == nil &&
			t.disabled == nil && t.dragging == nil && t.dragOver == nil)
}

func cloneStateTable(src *stateStyleTable) *stateStyleTable {
	if src == nil {
		return nil
	}
	dst := &stateStyleTable{}
	cloneSlot := func(p *resolvedStyle) *resolvedStyle {
		if p == nil {
			return nil
		}
		cp := *p
		return &cp
	}
	dst.hover = cloneSlot(src.hover)
	dst.focusWithin = cloneSlot(src.focusWithin)
	dst.focus = cloneSlot(src.focus)
	dst.active = cloneSlot(src.active)
	dst.disabled = cloneSlot(src.disabled)
	dst.dragging = cloneSlot(src.dragging)
	dst.dragOver = cloneSlot(src.dragOver)
	return dst
}

// Preset immutable style specs for Row, Column, and Grid containers.
var (
	rowSpec = &styleSpec{
		core: resolvedStyle{
			set:        [2]uint64{sDirection | sAlignItems, 0},
			direction:  dirRow,
			alignItems: Center,
		},
	}
	colSpec = &styleSpec{
		core: resolvedStyle{
			set:        [2]uint64{sDirection | sAlignItems, 0},
			direction:  dirColumn,
			alignItems: Stretch,
		},
	}
	gridSpec = &styleSpec{
		core: resolvedStyle{
			set:       [2]uint64{sDirection, 0},
			direction: dirGrid,
		},
	}
	pinnedRowSpec = &styleSpec{
		core: resolvedStyle{
			set:       [2]uint64{sDirection, 0},
			direction: dirRow,
		},
	}
)

type builderFlags uint8

const (
	flagBuilt        builderFlags = 1 << iota // spec already handed to Build(); further mutation COW-clones spec
	flagInState                               // inside *Func callback: forbids Build, state methods, Apply(withStates)
	flagSealed                                // *Func callback returned: any further call panics immediately
	flagCopyActive                            // sub.active aliases an existing state slot; first write clones it
	flagEditingState                          // parent builder has an active *Func callback: forbids re-entrant calls
)

type stateSlotKind uint8

const (
	stateSlotHover stateSlotKind = iota
	stateSlotFocusWithin
	stateSlotFocus
	stateSlotActive
	stateSlotDisabled
	stateSlotDragging
	stateSlotDragOver
)

func stateSlotPtr(t *stateStyleTable, kind stateSlotKind) **resolvedStyle {
	switch kind {
	case stateSlotHover:
		return &t.hover
	case stateSlotFocusWithin:
		return &t.focusWithin
	case stateSlotFocus:
		return &t.focus
	case stateSlotActive:
		return &t.active
	case stateSlotDisabled:
		return &t.disabled
	case stateSlotDragging:
		return &t.dragging
	case stateSlotDragOver:
		return &t.dragOver
	default:
		panic("core: invalid state slot")
	}
}

// StyleBuilder is a 24-byte control handle that lazily allocates its backing
// *styleSpec on the first mutation. Build hands it out as an immutable Style.
type StyleBuilder struct {
	spec   *styleSpec
	active *resolvedStyle
	flags  builderFlags
}

// NewStyle returns a fresh lazy StyleBuilder.
// Calling NewStyle().Build() without mutations returns Style{} with zero allocations.
func NewStyle() *StyleBuilder {
	return &StyleBuilder{}
}

// StyleWhen returns style when cond is true, or zero Style{} with zero allocations otherwise.
func StyleWhen(cond bool, style Style) Style {
	if !cond {
		return Style{}
	}
	return style
}

func (b *StyleBuilder) checkUsable() {
	if b == nil {
		panic("core: StyleBuilder is nil")
	}
	if b.flags&(flagSealed|flagEditingState) != 0 {
		b.panicUnavailable()
	}
}

func (b *StyleBuilder) panicUnavailable() {
	if b.flags&flagSealed != 0 {
		panic("core: StyleBuilder used after state callback returned")
	}
	panic("core: parent StyleBuilder cannot be used while state callback is active")
}

func (b *StyleBuilder) checkCanMutateState(op string) {
	b.checkUsable()
	if b.flags&flagInState != 0 {
		panic("core: " + op + " is forbidden inside state style callback")
	}
}

func (b *StyleBuilder) cloneSpecIfBuilt() {
	if b.flags&flagBuilt == 0 {
		return
	}
	cp := &styleSpec{
		core:   b.spec.core,
		states: cloneStateTable(b.spec.states),
	}
	b.spec = cp
	b.flags &^= flagBuilt
}

func (b *StyleBuilder) ensureWritable() *resolvedStyle {
	b.checkUsable()
	if b.flags&flagInState != 0 {
		if b.active == nil {
			b.active = &resolvedStyle{}
			return b.active
		}
		if b.flags&flagCopyActive != 0 {
			cp := *b.active
			b.active = &cp
			b.flags &^= flagCopyActive
		}
		return b.active
	}
	if b.spec == nil {
		b.spec = &styleSpec{}
		return &b.spec.core
	}
	b.cloneSpecIfBuilt()
	return &b.spec.core
}

func (b *StyleBuilder) ensureStates() *stateStyleTable {
	if b.spec == nil {
		b.spec = &styleSpec{}
	} else {
		b.cloneSpecIfBuilt()
	}
	if b.spec.states == nil {
		b.spec.states = &stateStyleTable{}
	}
	return b.spec.states
}

// Build freezes and returns the constructed Style.
// Empty builders return the zero Style{} without allocating.
// Mutating b after Build triggers copy-on-write so previously built Styles remain immutable.
func (b *StyleBuilder) Build() Style {
	b.checkCanMutateState("Build")
	if b.spec == nil {
		return Style{}
	}
	if b.spec.core.set == ([2]uint64{}) && b.spec.states.isEmpty() {
		return Style{}
	}
	b.flags |= flagBuilt
	return Style{spec: b.spec}
}

// Apply merges styles left-to-right onto b.
// Inside a *Func state callback, applying a Style that carries interaction states panics.
func (b *StyleBuilder) Apply(styles ...Style) *StyleBuilder {
	b.checkUsable()
	for _, st := range styles {
		if st.spec == nil {
			continue
		}
		if b.flags&flagInState != 0 && !st.spec.states.isEmpty() {
			panic("core: Apply with state styles is forbidden inside state style callback")
		}
		if st.spec.core.set != ([2]uint64{}) {
			b.ensureWritable().apply(&st.spec.core)
		}
		if !st.spec.states.isEmpty() {
			b.mergeStateTable(st.spec.states)
		}
	}
	return b
}

func (b *StyleBuilder) mergeStateTable(src *stateStyleTable) {
	dst := b.ensureStates()
	mergeStateSlot(&dst.hover, src.hover)
	mergeStateSlot(&dst.focusWithin, src.focusWithin)
	mergeStateSlot(&dst.focus, src.focus)
	mergeStateSlot(&dst.active, src.active)
	mergeStateSlot(&dst.disabled, src.disabled)
	mergeStateSlot(&dst.dragging, src.dragging)
	mergeStateSlot(&dst.dragOver, src.dragOver)
}

func mergeStateSlot(dst **resolvedStyle, src *resolvedStyle) {
	if src == nil || src.set == ([2]uint64{}) {
		return
	}
	if *dst == nil {
		cp := *src
		*dst = &cp
		return
	}
	(*dst).apply(src)
}

func (b *StyleBuilder) applyStateStyle(op string, kind stateSlotKind, style Style) *StyleBuilder {
	b.checkCanMutateState(op)
	if style.spec == nil || style.spec.core.set == ([2]uint64{}) {
		return b
	}
	mergeStateSlot(stateSlotPtr(b.ensureStates(), kind), &style.spec.core)
	return b
}

func (b *StyleBuilder) applyStateFunc(op string, kind stateSlotKind, fn func(*StyleBuilder)) *StyleBuilder {
	b.checkCanMutateState(op)
	if fn == nil {
		return b
	}
	sub := StyleBuilder{flags: flagInState}
	if b.spec != nil && b.spec.states != nil {
		if existing := *stateSlotPtr(b.spec.states, kind); existing != nil {
			sub.active = existing
			sub.flags |= flagCopyActive
		}
	}
	b.flags |= flagEditingState
	defer func() {
		b.flags &^= flagEditingState
		sub.flags |= flagSealed
		sub.active = nil
	}()
	fn(&sub)
	return b.commitStateFunc(kind, &sub)
}

func (b *StyleBuilder) commitStateFunc(kind stateSlotKind, sub *StyleBuilder) *StyleBuilder {
	if sub.active == nil || sub.flags&flagCopyActive != 0 {
		return b
	}
	var cur *resolvedStyle
	if b.spec != nil && b.spec.states != nil {
		cur = *stateSlotPtr(b.spec.states, kind)
	}
	if sub.active.set == ([2]uint64{}) {
		if cur != nil {
			b.cloneSpecIfBuilt()
			*stateSlotPtr(b.spec.states, kind) = nil
			if b.spec.states.isEmpty() {
				b.spec.states = nil
			}
		}
		return b
	}
	if cur != nil && *sub.active == *cur {
		return b
	}
	*stateSlotPtr(b.ensureStates(), kind) = sub.active
	return b
}

// Interaction state methods. Resolved precedence order:
// Hover < FocusWithin < Focus < Active < Disabled < Dragging < DragOver.

// Hover merges style.core into the hover interaction state.
func (b *StyleBuilder) Hover(style Style) *StyleBuilder {
	return b.applyStateStyle("Hover", stateSlotHover, style)
}

// HoverFunc edits the hover interaction state inline using a sealed sub-builder.
func (b *StyleBuilder) HoverFunc(fn func(*StyleBuilder)) *StyleBuilder {
	return b.applyStateFunc("HoverFunc", stateSlotHover, fn)
}

// FocusWithin merges style.core into the :focus-within interaction state.
func (b *StyleBuilder) FocusWithin(style Style) *StyleBuilder {
	return b.applyStateStyle("FocusWithin", stateSlotFocusWithin, style)
}

// FocusWithinFunc edits the :focus-within interaction state inline using a sealed sub-builder.
func (b *StyleBuilder) FocusWithinFunc(fn func(*StyleBuilder)) *StyleBuilder {
	return b.applyStateFunc("FocusWithinFunc", stateSlotFocusWithin, fn)
}

// Focus merges style.core into the focus interaction state.
func (b *StyleBuilder) Focus(style Style) *StyleBuilder {
	return b.applyStateStyle("Focus", stateSlotFocus, style)
}

// FocusFunc edits the focus interaction state inline using a sealed sub-builder.
func (b *StyleBuilder) FocusFunc(fn func(*StyleBuilder)) *StyleBuilder {
	return b.applyStateFunc("FocusFunc", stateSlotFocus, fn)
}

// Active merges style.core into the pressed/active interaction state.
func (b *StyleBuilder) Active(style Style) *StyleBuilder {
	return b.applyStateStyle("Active", stateSlotActive, style)
}

// ActiveFunc edits the pressed/active interaction state inline using a sealed sub-builder.
func (b *StyleBuilder) ActiveFunc(fn func(*StyleBuilder)) *StyleBuilder {
	return b.applyStateFunc("ActiveFunc", stateSlotActive, fn)
}

// Disabled merges style.core into the disabled interaction state.
func (b *StyleBuilder) Disabled(style Style) *StyleBuilder {
	return b.applyStateStyle("Disabled", stateSlotDisabled, style)
}

// DisabledFunc edits the disabled interaction state inline using a sealed sub-builder.
func (b *StyleBuilder) DisabledFunc(fn func(*StyleBuilder)) *StyleBuilder {
	return b.applyStateFunc("DisabledFunc", stateSlotDisabled, fn)
}

// Dragging merges style.core into the dragging interaction state.
func (b *StyleBuilder) Dragging(style Style) *StyleBuilder {
	return b.applyStateStyle("Dragging", stateSlotDragging, style)
}

// DraggingFunc edits the dragging interaction state inline using a sealed sub-builder.
func (b *StyleBuilder) DraggingFunc(fn func(*StyleBuilder)) *StyleBuilder {
	return b.applyStateFunc("DraggingFunc", stateSlotDragging, fn)
}

// DragOver merges style.core into the drag-over interaction state.
func (b *StyleBuilder) DragOver(style Style) *StyleBuilder {
	return b.applyStateStyle("DragOver", stateSlotDragOver, style)
}

// DragOverFunc edits the drag-over interaction state inline using a sealed sub-builder.
func (b *StyleBuilder) DragOverFunc(fn func(*StyleBuilder)) *StyleBuilder {
	return b.applyStateFunc("DragOverFunc", stateSlotDragOver, fn)
}

// --- Orthogonal style property setters (140 methods) ---

// Hidden removes the element from layout and painting (display: none).
func (b *StyleBuilder) Hidden(hidden bool) *StyleBuilder {
	s := b.ensureWritable()
	s.hidden = hidden
	s.set[0] |= sDisplay
	return b
}

// Row lays children out horizontally (flex-direction: row).
func (b *StyleBuilder) Row() *StyleBuilder {
	s := b.ensureWritable()
	s.direction = dirRow
	s.set[0] |= sDirection
	return b
}

// Column lays children out vertically (flex-direction: column).
func (b *StyleBuilder) Column() *StyleBuilder {
	s := b.ensureWritable()
	s.direction = dirColumn
	s.set[0] |= sDirection
	return b
}

// RowReverse is flex-direction: row-reverse.
func (b *StyleBuilder) RowReverse() *StyleBuilder {
	s := b.ensureWritable()
	s.direction = dirRowReverse
	s.set[0] |= sDirection
	return b
}

// ColumnReverse is flex-direction: column-reverse.
func (b *StyleBuilder) ColumnReverse() *StyleBuilder {
	s := b.ensureWritable()
	s.direction = dirColumnReverse
	s.set[0] |= sDirection
	return b
}

// Grid lays children out with CSS Grid.
func (b *StyleBuilder) Grid() *StyleBuilder {
	s := b.ensureWritable()
	s.direction = dirGrid
	s.set[0] |= sDirection
	return b
}

// GridColumns sets the explicit column tracks of a grid container.
func (b *StyleBuilder) GridColumns(tracks ...GridTrack) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.gridColumns = buildGridTemplateTracks("GridColumns", tracks)
	s.setLayoutRare(l)
	s.set[1] |= sGridColumns
	return b
}

// GridRows sets the explicit row tracks of a grid container.
func (b *StyleBuilder) GridRows(tracks ...GridTrack) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.gridRows = buildGridTemplateTracks("GridRows", tracks)
	s.setLayoutRare(l)
	s.set[1] |= sGridRows
	return b
}

// GridColumnCount sets n equal-width columns (n x minmax(0, 1fr)).
func (b *StyleBuilder) GridColumnCount(n int) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.gridColumns = buildGridColumnCount(n)
	s.setLayoutRare(l)
	s.set[1] |= sGridColumns
	return b
}

// GridAutoRows sets the track size for implicitly created grid rows.
func (b *StyleBuilder) GridAutoRows(track GridTrack) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.gridAutoRows = buildGridAutoTrack("GridAutoRows", track)
	s.setLayoutRare(l)
	s.set[1] |= sGridAutoRows
	return b
}

// GridAutoColumns sets the track size for implicitly created grid columns.
func (b *StyleBuilder) GridAutoColumns(track GridTrack) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.gridAutoColumns = buildGridAutoTrack("GridAutoColumns", track)
	s.setLayoutRare(l)
	s.set[1] |= sGridAutoColumns
	return b
}

// GridAutoFlow sets how auto-placed items fill a grid container.
func (b *StyleBuilder) GridAutoFlow(flow GridAutoFlow) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.gridAutoFlow = flow
	s.setLayoutRare(l)
	s.set[1] |= sGridAutoFlow
	return b
}

// JustifyItems sets how children of a grid container align on the inline axis.
func (b *StyleBuilder) JustifyItems(a Align) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.justifyItems = a
	s.setLayoutRare(l)
	s.set[1] |= sJustifyItems
	return b
}

// GridColumn places the element at 0-based column index from the start edge.
func (b *StyleBuilder) GridColumn(index int) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.gridColumn = encodeGridLine(index)
	s.setLayoutRare(l)
	s.set[1] |= sGridColumn
	return b
}

// GridRow places the element at 0-based row index from the top edge.
func (b *StyleBuilder) GridRow(index int) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.gridRow = encodeGridLine(index)
	s.setLayoutRare(l)
	s.set[1] |= sGridRow
	return b
}

// GridColumnAuto restores automatic column placement.
func (b *StyleBuilder) GridColumnAuto() *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.gridColumn = 0
	s.setLayoutRare(l)
	s.set[1] |= sGridColumn
	return b
}

// GridRowAuto restores automatic row placement.
func (b *StyleBuilder) GridRowAuto() *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.gridRow = 0
	s.setLayoutRare(l)
	s.set[1] |= sGridRow
	return b
}

// GridColumnSpan makes the element span n columns in its grid container.
func (b *StyleBuilder) GridColumnSpan(n int) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.gridColumnSpan = encodeGridSpan(n)
	s.setLayoutRare(l)
	s.set[1] |= sGridColumnSpan
	return b
}

// GridRowSpan makes the element span n rows in its grid container.
func (b *StyleBuilder) GridRowSpan(n int) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.gridRowSpan = encodeGridSpan(n)
	s.setLayoutRare(l)
	s.set[1] |= sGridRowSpan
	return b
}

// JustifySelf overrides the grid container's JustifyItems on the inline axis.
func (b *StyleBuilder) JustifySelf(a Align) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.justifySelf = a
	s.setLayoutRare(l)
	s.set[1] |= sJustifySelf
	return b
}

// LayoutDirection sets the writing direction of this box and its children.
func (b *StyleBuilder) LayoutDirection(d LayoutDirection) *StyleBuilder {
	s := b.ensureWritable()
	s.layoutDirection = d
	s.set[0] |= sLayoutDirection
	return b
}

// FlexWrap lets children wrap onto multiple lines.
func (b *StyleBuilder) FlexWrap() *StyleBuilder {
	s := b.ensureWritable()
	s.wrap = true
	s.set[0] |= sWrap
	return b
}

// Gap sets the spacing between children in both directions.
func (b *StyleBuilder) Gap(v float32) *StyleBuilder {
	v = sanitizeNonNegative(v)
	s := b.ensureWritable()
	s.gapX, s.gapY = v, v
	s.set[0] |= sGapX | sGapY
	return b
}

// GapX sets the horizontal spacing between children.
func (b *StyleBuilder) GapX(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.gapX = sanitizeNonNegative(v)
	s.set[0] |= sGapX
	return b
}

// GapY sets the vertical spacing between children.
func (b *StyleBuilder) GapY(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.gapY = sanitizeNonNegative(v)
	s.set[0] |= sGapY
	return b
}

// Padding sets padding on all four sides.
func (b *StyleBuilder) Padding(v float32) *StyleBuilder {
	v = sanitizeNonNegative(v)
	s := b.ensureWritable()
	s.padding = [4]float32{v, v, v, v}
	s.set[0] |= sPadding
	return b
}

// PaddingX sets left and right padding.
func (b *StyleBuilder) PaddingX(v float32) *StyleBuilder {
	v = sanitizeNonNegative(v)
	s := b.ensureWritable()
	s.padding[1], s.padding[3] = v, v
	s.set[0] |= sPadRight | sPadLeft
	return b
}

// PaddingY sets top and bottom padding.
func (b *StyleBuilder) PaddingY(v float32) *StyleBuilder {
	v = sanitizeNonNegative(v)
	s := b.ensureWritable()
	s.padding[0], s.padding[2] = v, v
	s.set[0] |= sPadTop | sPadBottom
	return b
}

// PaddingTop sets top padding.
func (b *StyleBuilder) PaddingTop(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.padding[0] = sanitizeNonNegative(v)
	s.set[0] |= sPadTop
	return b
}

// PaddingRight sets right padding.
func (b *StyleBuilder) PaddingRight(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.padding[1] = sanitizeNonNegative(v)
	s.set[0] |= sPadRight
	return b
}

// PaddingBottom sets bottom padding.
func (b *StyleBuilder) PaddingBottom(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.padding[2] = sanitizeNonNegative(v)
	s.set[0] |= sPadBottom
	return b
}

// PaddingLeft sets left padding.
func (b *StyleBuilder) PaddingLeft(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.padding[3] = sanitizeNonNegative(v)
	s.set[0] |= sPadLeft
	return b
}

// PaddingStart sets padding on the logical start side.
func (b *StyleBuilder) PaddingStart(v float32) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.paddingLogical[0] = sanitizeNonNegative(v)
	s.setLayoutRare(l)
	s.set[1] |= sPadStart
	return b
}

// PaddingEnd sets padding on the logical end side.
func (b *StyleBuilder) PaddingEnd(v float32) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.paddingLogical[1] = sanitizeNonNegative(v)
	s.setLayoutRare(l)
	s.set[1] |= sPadEnd
	return b
}

// Margin sets margin on all four sides.
func (b *StyleBuilder) Margin(v float32) *StyleBuilder {
	v = normFiniteZero(v)
	s := b.ensureWritable()
	s.margin = [4]float32{v, v, v, v}
	s.set[0] |= sMargin
	return b
}

// MarginX sets left and right margin.
func (b *StyleBuilder) MarginX(v float32) *StyleBuilder {
	v = normFiniteZero(v)
	s := b.ensureWritable()
	s.margin[1], s.margin[3] = v, v
	s.set[0] |= sMarRight | sMarLeft
	return b
}

// MarginY sets top and bottom margin.
func (b *StyleBuilder) MarginY(v float32) *StyleBuilder {
	v = normFiniteZero(v)
	s := b.ensureWritable()
	s.margin[0], s.margin[2] = v, v
	s.set[0] |= sMarTop | sMarBottom
	return b
}

// MarginTop sets top margin.
func (b *StyleBuilder) MarginTop(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.margin[0] = normFiniteZero(v)
	s.set[0] |= sMarTop
	return b
}

// MarginRight sets right margin.
func (b *StyleBuilder) MarginRight(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.margin[1] = normFiniteZero(v)
	s.set[0] |= sMarRight
	return b
}

// MarginBottom sets bottom margin.
func (b *StyleBuilder) MarginBottom(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.margin[2] = normFiniteZero(v)
	s.set[0] |= sMarBottom
	return b
}

// MarginLeft sets left margin.
func (b *StyleBuilder) MarginLeft(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.margin[3] = normFiniteZero(v)
	s.set[0] |= sMarLeft
	return b
}

// MarginStart sets margin on the logical start side.
func (b *StyleBuilder) MarginStart(v float32) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.marginLogical[0] = normFiniteZero(v)
	s.setLayoutRare(l)
	s.set[1] |= sMarStart
	return b
}

// MarginEnd sets margin on the logical end side.
func (b *StyleBuilder) MarginEnd(v float32) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.marginLogical[1] = normFiniteZero(v)
	s.setLayoutRare(l)
	s.set[1] |= sMarEnd
	return b
}

// Width sets a fixed logical width.
func (b *StyleBuilder) Width(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.width = nonNegPx(v)
	s.set[0] |= sWidth
	return b
}

// Height sets a fixed logical height.
func (b *StyleBuilder) Height(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.height = nonNegPx(v)
	s.set[0] |= sHeight
	return b
}

// WidthAuto restores automatic width sizing.
func (b *StyleBuilder) WidthAuto() *StyleBuilder {
	s := b.ensureWritable()
	s.width = length{}
	s.set[0] |= sWidth
	return b
}

// HeightAuto restores automatic height sizing.
func (b *StyleBuilder) HeightAuto() *StyleBuilder {
	s := b.ensureWritable()
	s.height = length{}
	s.set[0] |= sHeight
	return b
}

// Size sets a fixed logical width and height.
func (b *StyleBuilder) Size(v float32) *StyleBuilder {
	lv := nonNegPx(v)
	s := b.ensureWritable()
	s.width, s.height = lv, lv
	s.set[0] |= sWidth | sHeight
	return b
}

// WidthPercent sets the width as a percentage (0..100) of the parent.
func (b *StyleBuilder) WidthPercent(p float32) *StyleBuilder {
	s := b.ensureWritable()
	s.width = sanitizeNonNegPercent(p)
	s.set[0] |= sWidth
	return b
}

// HeightPercent sets the height as a percentage (0..100) of the parent.
func (b *StyleBuilder) HeightPercent(p float32) *StyleBuilder {
	s := b.ensureWritable()
	s.height = sanitizeNonNegPercent(p)
	s.set[0] |= sHeight
	return b
}

// WidthFull sets the width to 100% of the parent's content box.
func (b *StyleBuilder) WidthFull() *StyleBuilder { return b.WidthPercent(100) }

// HeightFull sets the height to 100% of the parent's content box.
func (b *StyleBuilder) HeightFull() *StyleBuilder { return b.HeightPercent(100) }

// SizeFull fills the parent's content box.
func (b *StyleBuilder) SizeFull() *StyleBuilder { return b.WidthPercent(100).HeightPercent(100) }

// MinWidth sets the minimum logical width.
func (b *StyleBuilder) MinWidth(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.minW = nonNegPx(v)
	s.set[0] |= sMinW
	return b
}

// MinHeight sets the minimum logical height.
func (b *StyleBuilder) MinHeight(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.minH = nonNegPx(v)
	s.set[0] |= sMinH
	return b
}

// MaxWidth sets the maximum logical width.
func (b *StyleBuilder) MaxWidth(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.maxW = nonNegPx(v)
	s.set[0] |= sMaxW
	return b
}

// MaxHeight sets the maximum logical height.
func (b *StyleBuilder) MaxHeight(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.maxH = nonNegPx(v)
	s.set[0] |= sMaxH
	return b
}

// MinWidthPercent sets the minimum width as a percentage (0..100) of the parent.
func (b *StyleBuilder) MinWidthPercent(p float32) *StyleBuilder {
	s := b.ensureWritable()
	s.minW = sanitizeNonNegPercent(p)
	s.set[0] |= sMinW
	return b
}

// MinHeightPercent sets the minimum height as a percentage (0..100) of the parent.
func (b *StyleBuilder) MinHeightPercent(p float32) *StyleBuilder {
	s := b.ensureWritable()
	s.minH = sanitizeNonNegPercent(p)
	s.set[0] |= sMinH
	return b
}

// MaxWidthPercent sets the maximum width as a percentage (0..100) of the parent.
func (b *StyleBuilder) MaxWidthPercent(p float32) *StyleBuilder {
	s := b.ensureWritable()
	s.maxW = sanitizeNonNegPercent(p)
	s.set[0] |= sMaxW
	return b
}

// MaxHeightPercent sets the maximum height as a percentage (0..100) of the parent.
func (b *StyleBuilder) MaxHeightPercent(p float32) *StyleBuilder {
	s := b.ensureWritable()
	s.maxH = sanitizeNonNegPercent(p)
	s.set[0] |= sMaxH
	return b
}

// MaxWidthNone removes any maximum width limit.
func (b *StyleBuilder) MaxWidthNone() *StyleBuilder {
	s := b.ensureWritable()
	s.maxW = length{}
	s.set[0] |= sMaxW
	return b
}

// MaxHeightNone removes any maximum height limit.
func (b *StyleBuilder) MaxHeightNone() *StyleBuilder {
	s := b.ensureWritable()
	s.maxH = length{}
	s.set[0] |= sMaxH
	return b
}

// Grow sets flex-grow.
func (b *StyleBuilder) Grow(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.grow = sanitizeNonNegative(v)
	s.set[0] |= sGrow
	return b
}

// Shrink sets flex-shrink.
func (b *StyleBuilder) Shrink(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.shrink = sanitizeNonNegative(v)
	s.set[0] |= sShrink
	return b
}

// Basis sets flex-basis in logical pixels.
func (b *StyleBuilder) Basis(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.basis = nonNegPx(v)
	s.set[0] |= sBasis
	return b
}

// Flex1 sets flex: 1 1 0.
func (b *StyleBuilder) Flex1() *StyleBuilder {
	s := b.ensureWritable()
	s.grow, s.shrink, s.basis = 1, 1, px(0)
	s.set[0] |= sGrow | sShrink | sBasis
	return b
}

// AlignItems sets cross-axis alignment for children.
func (b *StyleBuilder) AlignItems(a Align) *StyleBuilder {
	s := b.ensureWritable()
	s.alignItems = a
	s.set[0] |= sAlignItems
	return b
}

// AlignSelf overrides the parent's AlignItems for this element.
func (b *StyleBuilder) AlignSelf(a Align) *StyleBuilder {
	s := b.ensureWritable()
	s.alignSelf = a
	s.set[0] |= sAlignSelf
	return b
}

// AlignContent distributes wrapped lines on the cross axis.
func (b *StyleBuilder) AlignContent(a Align) *StyleBuilder {
	s := b.ensureWritable()
	s.alignCont = a
	s.set[0] |= sAlignContent
	return b
}

// JustifyContent distributes children on the main axis.
func (b *StyleBuilder) JustifyContent(a Align) *StyleBuilder {
	s := b.ensureWritable()
	s.justify = a
	s.set[0] |= sJustify
	return b
}

// Absolute takes the element out of normal layout flow.
func (b *StyleBuilder) Absolute() *StyleBuilder {
	s := b.ensureWritable()
	s.absolute = true
	s.set[0] |= sAbsolute
	return b
}

// Inset sets top, right, bottom, and left offsets in logical pixels.
func (b *StyleBuilder) Inset(v float32) *StyleBuilder {
	lv := px(v)
	s := b.ensureWritable()
	s.inset = [4]length{lv, lv, lv, lv}
	s.set[0] |= sInset
	return b
}

// Top sets the top offset.
func (b *StyleBuilder) Top(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.inset[0] = px(v)
	s.set[0] |= sInsetTop
	return b
}

// Right sets the right offset.
func (b *StyleBuilder) Right(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.inset[1] = px(v)
	s.set[0] |= sInsetRight
	return b
}

// Bottom sets the bottom offset.
func (b *StyleBuilder) Bottom(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.inset[2] = px(v)
	s.set[0] |= sInsetBottom
	return b
}

// Left sets the left offset.
func (b *StyleBuilder) Left(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.inset[3] = px(v)
	s.set[0] |= sInsetLeft
	return b
}

// TopPercent sets the top offset as a percentage (0..100).
func (b *StyleBuilder) TopPercent(p float32) *StyleBuilder {
	s := b.ensureWritable()
	s.inset[0] = sanitizePercent(p)
	s.set[0] |= sInsetTop
	return b
}

// RightPercent sets the right offset as a percentage (0..100).
func (b *StyleBuilder) RightPercent(p float32) *StyleBuilder {
	s := b.ensureWritable()
	s.inset[1] = sanitizePercent(p)
	s.set[0] |= sInsetRight
	return b
}

// BottomPercent sets the bottom offset as a percentage (0..100).
func (b *StyleBuilder) BottomPercent(p float32) *StyleBuilder {
	s := b.ensureWritable()
	s.inset[2] = sanitizePercent(p)
	s.set[0] |= sInsetBottom
	return b
}

// LeftPercent sets the left offset as a percentage (0..100).
func (b *StyleBuilder) LeftPercent(p float32) *StyleBuilder {
	s := b.ensureWritable()
	s.inset[3] = sanitizePercent(p)
	s.set[0] |= sInsetLeft
	return b
}

// InsetStart sets the offset from the logical start side.
func (b *StyleBuilder) InsetStart(v float32) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.insetLogical[0] = px(v)
	s.setLayoutRare(l)
	s.set[1] |= sInsetStart
	return b
}

// InsetStartPercent sets the logical start offset as a percentage (0..100).
func (b *StyleBuilder) InsetStartPercent(v float32) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.insetLogical[0] = sanitizePercent(v)
	s.setLayoutRare(l)
	s.set[1] |= sInsetStart
	return b
}

// InsetEnd sets the offset from the logical end side.
func (b *StyleBuilder) InsetEnd(v float32) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.insetLogical[1] = px(v)
	s.setLayoutRare(l)
	s.set[1] |= sInsetEnd
	return b
}

// InsetEndPercent sets the logical end offset as a percentage (0..100).
func (b *StyleBuilder) InsetEndPercent(v float32) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.insetLogical[1] = sanitizePercent(v)
	s.setLayoutRare(l)
	s.set[1] |= sInsetEnd
	return b
}

// OverflowHidden clips overflowing content to the padding box.
func (b *StyleBuilder) OverflowHidden() *StyleBuilder {
	s := b.ensureWritable()
	s.overflowX, s.overflowY = overflowHidden, overflowHidden
	s.set[0] |= sOverflowX | sOverflowY
	return b
}

// OverflowYScroll clips children and enables vertical scrolling.
func (b *StyleBuilder) OverflowYScroll() *StyleBuilder {
	s := b.ensureWritable()
	s.overflowX, s.overflowY = overflowHidden, overflowScroll
	s.set[0] |= sOverflowX | sOverflowY
	return b
}

// OverflowXScroll clips children and enables horizontal scrolling.
func (b *StyleBuilder) OverflowXScroll() *StyleBuilder {
	s := b.ensureWritable()
	s.overflowX, s.overflowY = overflowScroll, overflowHidden
	s.set[0] |= sOverflowX | sOverflowY
	return b
}

// OverflowScroll clips children and enables scrolling on both axes.
func (b *StyleBuilder) OverflowScroll() *StyleBuilder {
	s := b.ensureWritable()
	s.overflowX, s.overflowY = overflowScroll, overflowScroll
	s.set[0] |= sOverflowX | sOverflowY
	return b
}

// ScrollbarVisibility sets scrollbar visibility on both axes.
func (b *StyleBuilder) ScrollbarVisibility(v ScrollbarVisibility) *StyleBuilder {
	return b.ScrollbarVisibilityX(v).ScrollbarVisibilityY(v)
}

// ScrollbarVisibilityX sets horizontal scrollbar visibility.
func (b *StyleBuilder) ScrollbarVisibilityX(v ScrollbarVisibility) *StyleBuilder {
	return b.setScrollbarVisibility(scrollbarHorizontal, v)
}

// ScrollbarVisibilityY sets vertical scrollbar visibility.
func (b *StyleBuilder) ScrollbarVisibilityY(v ScrollbarVisibility) *StyleBuilder {
	return b.setScrollbarVisibility(scrollbarVertical, v)
}

func (b *StyleBuilder) setScrollbarVisibility(axis scrollbarAxis, v ScrollbarVisibility) *StyleBuilder {
	if v > ScrollbarVisibilityVisible {
		v = ScrollbarVisibilityAutomatic
	}
	s := b.ensureWritable()
	shift := 2 * axis
	s.scrollbarVisibility = s.scrollbarVisibility&^(3<<shift) | uint8(v+1)<<shift
	s.set[0] |= sScrollbarVisibility
	return b
}

// Background sets the background color (literal or semantic Theme Color).
func (b *StyleBuilder) Background(c Color) *StyleBuilder {
	b.ensureWritable().setBg(c)
	return b
}

// DefaultBackground sets an internal flat surface fallback color when no
// explicit Background declaration has been set on the builder (sBg == 0),
// preserving ADR-101 three-tier precedence (explicit Background > Elevation
// surface > DefaultBackground). Explicit Background (including transparent
// Color{}) is never overwritten, and sBg and sDefaultBg remain mutually exclusive.
func (b *StyleBuilder) DefaultBackground(c Color) *StyleBuilder {
	b.ensureWritable().setDefaultBg(c)
	return b
}

// Border sets a uniform inside border width and color.
func (b *StyleBuilder) Border(width float32, c Color) *StyleBuilder {
	return b.BorderWidth(width).BorderColor(c)
}

// BorderColor sets the border color (literal or semantic Theme Color).
func (b *StyleBuilder) BorderColor(c Color) *StyleBuilder {
	b.ensureWritable().setBorderColor(c)
	return b
}

// BorderWidth sets a uniform border width on all four sides.
func (b *StyleBuilder) BorderWidth(w float32) *StyleBuilder {
	w = sanitizeNonNegative(w)
	s := b.ensureWritable()
	s.borderW = [4]float32{w, w, w, w}
	s.set[1] |= sBorderSides
	return b
}

// BorderTopWidth sets the top border width.
func (b *StyleBuilder) BorderTopWidth(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.borderW[0] = sanitizeNonNegative(v)
	s.set[1] |= sBorderTop
	return b
}

// BorderRightWidth sets the right border width.
func (b *StyleBuilder) BorderRightWidth(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.borderW[1] = sanitizeNonNegative(v)
	s.set[1] |= sBorderRight
	return b
}

// BorderBottomWidth sets the bottom border width.
func (b *StyleBuilder) BorderBottomWidth(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.borderW[2] = sanitizeNonNegative(v)
	s.set[1] |= sBorderBottom
	return b
}

// BorderLeftWidth sets the left border width.
func (b *StyleBuilder) BorderLeftWidth(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.borderW[3] = sanitizeNonNegative(v)
	s.set[1] |= sBorderLeft
	return b
}

// BorderStartWidth sets the logical start border width.
func (b *StyleBuilder) BorderStartWidth(v float32) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.borderLogical[0] = sanitizeNonNegative(v)
	s.setLayoutRare(l)
	s.set[1] |= sBorderStart
	return b
}

// BorderEndWidth sets the logical end border width.
func (b *StyleBuilder) BorderEndWidth(v float32) *StyleBuilder {
	s := b.ensureWritable()
	l := s.layoutRareValues()
	l.borderLogical[1] = sanitizeNonNegative(v)
	s.setLayoutRare(l)
	s.set[1] |= sBorderEnd
	return b
}

// Radius sets a uniform corner radius on all four physical corners.
// Negative and NaN values normalize to 0; +Inf produces a pill or circle.
func (b *StyleBuilder) Radius(r float32) *StyleBuilder {
	r = sanitizeRadius(r)
	s := b.ensureWritable()
	s.radii = [4]float32{r, r, r, r}
	s.set[1] |= sRadiusPhys
	return b
}

// RadiusTopLeft sets the top-left corner radius.
func (b *StyleBuilder) RadiusTopLeft(r float32) *StyleBuilder {
	s := b.ensureWritable()
	s.radii[0] = sanitizeRadius(r)
	s.set[1] |= sRadiusTopLeft
	return b
}

// RadiusTopRight sets the top-right corner radius.
func (b *StyleBuilder) RadiusTopRight(r float32) *StyleBuilder {
	s := b.ensureWritable()
	s.radii[1] = sanitizeRadius(r)
	s.set[1] |= sRadiusTopRight
	return b
}

// RadiusBottomRight sets the bottom-right corner radius.
func (b *StyleBuilder) RadiusBottomRight(r float32) *StyleBuilder {
	s := b.ensureWritable()
	s.radii[2] = sanitizeRadius(r)
	s.set[1] |= sRadiusBottomRight
	return b
}

// RadiusBottomLeft sets the bottom-left corner radius.
func (b *StyleBuilder) RadiusBottomLeft(r float32) *StyleBuilder {
	s := b.ensureWritable()
	s.radii[3] = sanitizeRadius(r)
	s.set[1] |= sRadiusBottomLeft
	return b
}

// RadiusTopStart sets the logical top-start corner radius.
func (b *StyleBuilder) RadiusTopStart(r float32) *StyleBuilder {
	s := b.ensureWritable()
	p := s.paintRareValues()
	p.radiiLogical[0] = sanitizeRadius(r)
	s.setPaintRare(p)
	s.set[1] |= sRadiusTopStart
	return b
}

// RadiusTopEnd sets the logical top-end corner radius.
func (b *StyleBuilder) RadiusTopEnd(r float32) *StyleBuilder {
	s := b.ensureWritable()
	p := s.paintRareValues()
	p.radiiLogical[1] = sanitizeRadius(r)
	s.setPaintRare(p)
	s.set[1] |= sRadiusTopEnd
	return b
}

// RadiusBottomEnd sets the logical bottom-end corner radius.
func (b *StyleBuilder) RadiusBottomEnd(r float32) *StyleBuilder {
	s := b.ensureWritable()
	p := s.paintRareValues()
	p.radiiLogical[2] = sanitizeRadius(r)
	s.setPaintRare(p)
	s.set[1] |= sRadiusBottomEnd
	return b
}

// RadiusBottomStart sets the logical bottom-start corner radius.
func (b *StyleBuilder) RadiusBottomStart(r float32) *StyleBuilder {
	s := b.ensureWritable()
	p := s.paintRareValues()
	p.radiiLogical[3] = sanitizeRadius(r)
	s.setPaintRare(p)
	s.set[1] |= sRadiusBottomStart
	return b
}

// Opacity fades the element and its descendants as one composited group.
func (b *StyleBuilder) Opacity(a float32) *StyleBuilder {
	s := b.ensureWritable()
	s.opacity = clamp01Finite(a)
	s.set[0] |= sOpacity
	return b
}

// ScaleEffect draws the element and its descendants scaled by scale about EffectOrigin.
// Non-finite values are normalized to 1; negative values clamp to 0.
func (b *StyleBuilder) ScaleEffect(scale float32) *StyleBuilder {
	s := b.ensureWritable()
	e := s.effects()
	e.scale = max(finiteOr(scale, 1), 0)
	s.setEffects(e)
	s.set[0] |= sScaleEffect
	return b
}

// RotationEffect draws the element and its descendants turned clockwise by radians about EffectOrigin.
// Non-finite values are normalized to 0.
func (b *StyleBuilder) RotationEffect(radians float32) *StyleBuilder {
	s := b.ensureWritable()
	e := s.effects()
	e.rotation = finiteOr(radians, 0)
	s.setEffects(e)
	s.set[0] |= sRotationEffect
	return b
}

// EffectOrigin sets the origin fraction for ScaleEffect, RotationEffect, and Motion.Scale.
// Non-finite values are normalized to 0.5.
func (b *StyleBuilder) EffectOrigin(x, y float32) *StyleBuilder {
	s := b.ensureWritable()
	e := s.effects()
	e.originX, e.originY = finiteOr(x, 0.5), finiteOr(y, 0.5)
	s.setEffects(e)
	s.set[0] |= sEffectOrigin
	return b
}

// TextColor sets the text color (literal or semantic Theme Color, inherited).
func (b *StyleBuilder) TextColor(c Color) *StyleBuilder {
	b.ensureWritable().setTextColor(c)
	return b
}

// FontSize sets the logical font size (inherited).
func (b *StyleBuilder) FontSize(v float32) *StyleBuilder {
	s := b.ensureWritable()
	s.fontSize = sanitizeNonNegative(v)
	s.set[0] |= sFontSize
	return b
}

// FontWeight sets the numeric font weight (inherited).
func (b *StyleBuilder) FontWeight(w Weight) *StyleBuilder {
	s := b.ensureWritable()
	s.weight = w
	s.set[0] |= sWeight
	return b
}

// Bold is FontWeight(Bold).
func (b *StyleBuilder) Bold() *StyleBuilder { return b.FontWeight(Bold) }

// FontFamily sets the ordered font family list (inherited).
// Passing the zero FontFamily clears any earlier FontFamily or Mono on b.
func (b *StyleBuilder) FontFamily(f FontFamily) *StyleBuilder {
	s := b.ensureWritable()
	s.fontFamily = f.id
	if f.id == 0 {
		s.set[1] &^= sFontFamily
	} else {
		s.set[1] |= sFontFamily
	}
	return b
}

// Mono selects the monospace generic font family (inherited).
func (b *StyleBuilder) Mono() *StyleBuilder {
	s := b.ensureWritable()
	s.fontFamily = monoFamilyID()
	s.set[1] |= sFontFamily
	return b
}

// OverflowWrap controls wrapping of otherwise unbreakable overflowing words (inherited).
func (b *StyleBuilder) OverflowWrap(w OverflowWrap) *StyleBuilder {
	if w > OverflowWrapBreakWord {
		w = OverflowWrapNormal
	}
	s := b.ensureWritable()
	s.overflowWrap = w
	s.set[1] |= sOverflowWrap
	return b
}

// TextScaleFixed controls whether text ignores (true) or follows (false) system text scaling.
func (b *StyleBuilder) TextScaleFixed(fixed bool) *StyleBuilder {
	s := b.ensureWritable()
	s.textScaleFixed = fixed
	s.set[1] |= sTextScaleFixed
	return b
}

// TextRole sets the semantic typographic role resolved from Theme (inherited).
// Setting a non-inherit role acts like a CSS font shorthand and clears any
// earlier FontSize, LineHeight, and FontWeight declarations on this builder
// (and earlier merged style layers); subsequent FontSize/LineHeight/FontWeight
// calls override individual properties.
func (b *StyleBuilder) TextRole(r TextRole) *StyleBuilder {
	if r > TextRoleCaption {
		r = TextRoleInherit
	}
	s := b.ensureWritable()
	s.textRole = r
	s.set[1] |= sTextRole
	if r != TextRoleInherit {
		s.set[0] &^= sFontSize | sLineHeight | sWeight
		s.fontSize = 0
		s.lineHeight = 0
		s.weight = 0
	}
	return b
}

// TextAlign aligns lines of text (inherited).
func (b *StyleBuilder) TextAlign(a Align) *StyleBuilder {
	s := b.ensureWritable()
	s.textAlign = a
	s.set[0] |= sTextAlign
	return b
}

// LineHeight sets the line height as a multiple of font size (inherited).
func (b *StyleBuilder) LineHeight(multiple float32) *StyleBuilder {
	s := b.ensureWritable()
	s.lineHeight = sanitizeNonNegative(multiple)
	s.set[0] |= sLineHeight
	return b
}

// MaxLines limits wrapped text to n lines with an ellipsis (inherited).
func (b *StyleBuilder) MaxLines(n int) *StyleBuilder {
	if n < 0 {
		n = 0
	}
	s := b.ensureWritable()
	s.maxLines = n
	s.set[0] |= sMaxLines
	return b
}

// Truncate keeps text on one line ending with an ellipsis when overflowing (inherited).
func (b *StyleBuilder) Truncate() *StyleBuilder {
	s := b.ensureWritable()
	s.truncate = true
	s.set[0] |= sTruncate
	return b
}

// Lang sets the text language as a BCP 47 tag (inherited).
func (b *StyleBuilder) Lang(tag string) *StyleBuilder {
	s := b.ensureWritable()
	s.lang = internLang(tag)
	s.set[0] |= sLang
	return b
}

// Underline draws u below each line of text.
func (b *StyleBuilder) Underline(u UnderlineStyle) *StyleBuilder {
	s := b.ensureWritable()
	s.underline = u
	s.set[0] |= sUnderline
	return b
}

// Cursor sets the pointer shape shown while hovering.
func (b *StyleBuilder) Cursor(c Cursor) *StyleBuilder {
	s := b.ensureWritable()
	s.cursor = c
	s.set[0] |= sCursor
	return b
}

// Transition animates property changes over d; d <= 0 disables transitions explicitly.
func (b *StyleBuilder) Transition(d time.Duration) *StyleBuilder {
	s := b.ensureWritable()
	if d <= 0 {
		s.transition = 0
	} else {
		s.transition = normFiniteZero(float32(d.Seconds()))
	}
	s.set[0] |= sTransition
	return b
}

// Delay postpones the start of animations by d; negative durations normalize to 0.
func (b *StyleBuilder) Delay(d time.Duration) *StyleBuilder {
	s := b.ensureWritable()
	if d <= 0 {
		s.delay = 0
	} else {
		s.delay = normFiniteZero(float32(d.Seconds()))
	}
	s.set[0] |= sDelay
	return b
}

// Ease selects the curve for animations.
func (b *StyleBuilder) Ease(curve Easing) *StyleBuilder {
	s := b.ensureWritable()
	p := curve.preset()
	if p == easeCustom || s.ease == easeCustom {
		m := s.motionValues()
		m.ease = Easing{}
		if p == easeCustom {
			m.ease = curve
		}
		s.setMotion(m)
	}
	s.ease = p
	s.set[0] |= sEase
	return b
}

// EnterTiming sets the complete timing configuration for Enter animations.
func (b *StyleBuilder) EnterTiming(t Timing) *StyleBuilder {
	s := b.ensureWritable()
	m := s.motionValues()
	m.enter = t
	s.setMotion(m)
	s.set[0] |= sEnterTiming
	return b
}

// ExitTiming sets the complete timing configuration for Exit animations.
func (b *StyleBuilder) ExitTiming(t Timing) *StyleBuilder {
	s := b.ensureWritable()
	m := s.motionValues()
	m.exit = t
	s.setMotion(m)
	s.set[0] |= sExitTiming
	return b
}

// AnimateLayout animates layout position and size changes.
func (b *StyleBuilder) AnimateLayout() *StyleBuilder {
	s := b.ensureWritable()
	s.set[0] |= sLayoutAnim
	return b
}

// AnimateLayoutAs enables shared-element layout animation keyed by key.
func (b *StyleBuilder) AnimateLayoutAs(key string) *StyleBuilder {
	s := b.ensureWritable()
	m := s.motionValues()
	m.layoutKey = key
	s.setMotion(m)
	s.set[0] |= sLayoutAnim | sLayoutKey
	return b
}

// Enter configures the entry animation pose.
func (b *StyleBuilder) Enter(m Motion) *StyleBuilder {
	s := b.ensureWritable()
	mv := s.motionValues()
	mv.enterMotion = sanitizeMotion(m)
	s.setMotion(mv)
	s.set[0] |= sEnter
	return b
}

// Exit configures the exit animation pose.
func (b *StyleBuilder) Exit(m Motion) *StyleBuilder {
	s := b.ensureWritable()
	mv := s.motionValues()
	mv.exitMotion = sanitizeMotion(m)
	s.setMotion(mv)
	s.set[0] |= sExit
	return b
}

// Shadow draws a box shadow with unified literal or semantic Color.
func (b *StyleBuilder) Shadow(sh BoxShadow) *StyleBuilder {
	s := b.ensureWritable()
	p := s.paintRareValues()
	p.shadow = sanitizeBoxShadow(sh)
	s.setPaintRare(p)
	s.set[1] |= sShadow
	return b
}

// Elevation sets the semantic visual depth of a surface above its backdrop.
func (b *StyleBuilder) Elevation(level Elevation) *StyleBuilder {
	if level > ElevationModal {
		level = ElevationNone
	}
	s := b.ensureWritable()
	p := s.paintRareValues()
	p.elevation = level
	s.setPaintRare(p)
	s.set[1] |= sElevation
	return b
}

// FocusRing controls how the system focus ring is drawn when this element or a
// descendant holds visible keyboard focus (D4726 #2). Unknown values normalize
// to FocusRingAuto.
func (b *StyleBuilder) FocusRing(mode FocusRingMode) *StyleBuilder {
	s := b.ensureWritable()
	p := s.paintRareValues()
	p.focusRingMode = normalizeFocusRingMode(mode)
	s.setPaintRare(p)
	s.set[1] |= sFocusRing
	return b
}

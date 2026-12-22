package core

// PartStyle holds immutable 4-slot styles for a named internal part of a built-in control (32 B).
type PartStyle struct {
	Base        Style
	Checked     Style
	Selected    Style
	Highlighted Style
}

// ComponentStylesOptions configures scoped visual customization for built-in controls and overlays.
type ComponentStylesOptions struct {
	Tooltip             Style
	Toast               Style
	ToastAction         PartStyle
	ToastClose          PartStyle
	DialogScrim         Style
	DialogCard          Style
	SheetCard           Style
	PopoverCard         Style
	MenuPopup           Style
	MenuItem            PartStyle
	MenuItemDestructive PartStyle
	SelectPopup         Style
	SelectOption        PartStyle
	ComboboxPopup       Style
	ComboboxItem        PartStyle
	CompletionPopup     Style
	CompletionItem      PartStyle
	Tab                 PartStyle
	TabClose            PartStyle
	Segment             PartStyle
	CheckboxBox         PartStyle
	RadioCircle         PartStyle
}

// ComponentStyles is an immutable handle carrying ComponentStylesOptions for O(1) scope sharing.
type ComponentStyles struct {
	opts ComponentStylesOptions
}

// NewComponentStyles wraps opts in an immutable ComponentStyles handle.
func NewComponentStyles(opts ComponentStylesOptions) *ComponentStyles {
	return &ComponentStyles{opts: opts}
}

// Options returns a copy of the stored options, or the zero value when c is nil.
func (c *ComponentStyles) Options() ComponentStylesOptions {
	if c == nil {
		return ComponentStylesOptions{}
	}
	return c.opts
}

// PartStyleFlags describes active semantic state and merging rules for PreparePartStyle.
type PartStyleFlags uint8

const (
	// PartChecked activates the Checked slot.
	PartChecked PartStyleFlags = 1 << iota
	// PartSelected activates the Selected slot.
	PartSelected
	// PartHighlighted activates the Highlighted slot.
	PartHighlighted
	// PartNoSelectedBaseHover skips Base.Hover while keeping Selected.Hover when PartSelected is set.
	PartNoSelectedBaseHover
	// PartSkipDisabled skips user Disabled interaction styles (e.g., bar-disabled Tabs).
	PartSkipDisabled
)

// PreparePartStyle merges scope and instance PartStyle layers for flags into a single immutable Style.
// Returning zero Style{} performs zero heap allocations when no effective properties are present.
func PreparePartStyle(scope, inst PartStyle, flags PartStyleFlags) Style {
	spec := preparePartSpec(scope, inst, flags)
	if spec == nil {
		return Style{}
	}
	return Style{spec: spec}
}

func preparePartSpec(scope, inst PartStyle, flags PartStyleFlags) *styleSpec {
	var layers [8]*styleSpec
	var layerIsBase [8]bool
	n := 0
	push := func(st Style, isBase bool) {
		if st.spec == nil {
			return
		}
		layers[n] = st.spec
		layerIsBase[n] = isBase
		n++
	}
	push(scope.Base, true)
	push(inst.Base, true)
	if flags&PartChecked != 0 {
		push(scope.Checked, false)
		push(inst.Checked, false)
	}
	if flags&PartSelected != 0 {
		push(scope.Selected, false)
		push(inst.Selected, false)
	}
	if flags&PartHighlighted != 0 {
		push(scope.Highlighted, false)
		push(inst.Highlighted, false)
	}
	if n == 0 {
		return nil
	}

	skipBaseHover := flags&(PartSelected|PartNoSelectedBaseHover) == (PartSelected | PartNoSelectedBaseHover)
	skipDisabled := flags&PartSkipDisabled != 0

	var core resolvedStyle
	var states stateStyleTable
	hasStates := false
	for i := range n {
		sp := layers[i]
		if sp.core.set != ([2]uint64{}) {
			core.apply(&sp.core)
		}
		if sp.states == nil {
			continue
		}
		if mergePartStates(&states, sp.states, skipBaseHover && layerIsBase[i], skipDisabled) {
			hasStates = true
		}
	}

	if core.set == ([2]uint64{}) && !hasStates {
		return nil
	}
	out := &styleSpec{core: core}
	if hasStates {
		st := states
		out.states = &st
	}
	return out
}

func mergePartStates(dst, src *stateStyleTable, skipHover, skipDisabled bool) bool {
	merged := !skipHover && mergePartSlot(&dst.hover, src.hover)
	if mergePartSlot(&dst.focus, src.focus) {
		merged = true
	}
	if mergePartSlot(&dst.active, src.active) {
		merged = true
	}
	if !skipDisabled && mergePartSlot(&dst.disabled, src.disabled) {
		merged = true
	}
	if mergePartSlot(&dst.dragging, src.dragging) {
		merged = true
	}
	if mergePartSlot(&dst.dragOver, src.dragOver) {
		merged = true
	}
	return merged
}

func mergePartSlot(dst **resolvedStyle, src *resolvedStyle) bool {
	if src == nil || src.set == ([2]uint64{}) {
		return false
	}
	mergeStateSlot(dst, src)
	return true
}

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
// It returns nil when all 58 leaf Style slots in opts are zero.
func NewComponentStyles(opts ComponentStylesOptions) *ComponentStyles {
	if isZeroComponentStylesOptions(&opts) {
		return nil
	}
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
	// PartSkipHoverActive skips Hover and Active interaction styles across all layers.
	PartSkipHoverActive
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

	skipAllHoverActive := flags&PartSkipHoverActive != 0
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
		skipHover := skipAllHoverActive || (skipBaseHover && layerIsBase[i])
		if mergePartStates(&states, sp.states, skipHover, skipAllHoverActive, skipDisabled) {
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

func mergePartStates(dst, src *stateStyleTable, skipHover, skipActive, skipDisabled bool) bool {
	merged := !skipHover && mergePartSlot(&dst.hover, src.hover)
	if mergePartSlot(&dst.focus, src.focus) {
		merged = true
	}
	if !skipActive && mergePartSlot(&dst.active, src.active) {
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

type componentStylesScopeVal struct {
	styles  *ComponentStyles
	replace bool
}

var (
	controlSizeEnvKey     = NewEnvironmentKey(ControlSizeInherit)
	componentStylesEnvKey = NewCustomEnvironmentKey(componentStylesScopeVal{}, componentStylesScopeEqual)
)

func controlSizeEnvEqual(a, b any) bool {
	va, okA := a.(ControlSize)
	vb, okB := b.(ControlSize)
	return okA && okB && va == vb
}

func componentStylesScopeEqual(a, b componentStylesScopeVal) bool {
	return a.replace == b.replace && componentStylesEqual(a.styles, b.styles)
}

func componentStylesEnvEqual(a, b any) bool {
	va, okA := a.(componentStylesScopeVal)
	vb, okB := b.(componentStylesScopeVal)
	return okA && okB && componentStylesScopeEqual(va, vb)
}

func isZeroPartStyle(p *PartStyle) bool {
	return p.Base.IsZero() && p.Checked.IsZero() && p.Selected.IsZero() && p.Highlighted.IsZero()
}

func isZeroComponentStylesOptions(o *ComponentStylesOptions) bool {
	return o.Tooltip.IsZero() &&
		o.Toast.IsZero() &&
		isZeroPartStyle(&o.ToastAction) &&
		isZeroPartStyle(&o.ToastClose) &&
		o.DialogScrim.IsZero() &&
		o.DialogCard.IsZero() &&
		o.SheetCard.IsZero() &&
		o.PopoverCard.IsZero() &&
		o.MenuPopup.IsZero() &&
		isZeroPartStyle(&o.MenuItem) &&
		isZeroPartStyle(&o.MenuItemDestructive) &&
		o.SelectPopup.IsZero() &&
		isZeroPartStyle(&o.SelectOption) &&
		o.ComboboxPopup.IsZero() &&
		isZeroPartStyle(&o.ComboboxItem) &&
		o.CompletionPopup.IsZero() &&
		isZeroPartStyle(&o.CompletionItem) &&
		isZeroPartStyle(&o.Tab) &&
		isZeroPartStyle(&o.TabClose) &&
		isZeroPartStyle(&o.Segment) &&
		isZeroPartStyle(&o.CheckboxBox) &&
		isZeroPartStyle(&o.RadioCircle)
}

func normalizeComponentStyles(c *ComponentStyles) *ComponentStyles {
	if c == nil || isZeroComponentStylesOptions(&c.opts) {
		return nil
	}
	return c
}

func partStyleEqual(a, b PartStyle) bool {
	return styleSpecEqual(a.Base.spec, b.Base.spec) &&
		styleSpecEqual(a.Checked.spec, b.Checked.spec) &&
		styleSpecEqual(a.Selected.spec, b.Selected.spec) &&
		styleSpecEqual(a.Highlighted.spec, b.Highlighted.spec)
}

func componentStylesEqual(a, b *ComponentStyles) bool {
	a = normalizeComponentStyles(a)
	b = normalizeComponentStyles(b)
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	ao, bo := &a.opts, &b.opts
	return styleSpecEqual(ao.Tooltip.spec, bo.Tooltip.spec) &&
		styleSpecEqual(ao.Toast.spec, bo.Toast.spec) &&
		partStyleEqual(ao.ToastAction, bo.ToastAction) &&
		partStyleEqual(ao.ToastClose, bo.ToastClose) &&
		styleSpecEqual(ao.DialogScrim.spec, bo.DialogScrim.spec) &&
		styleSpecEqual(ao.DialogCard.spec, bo.DialogCard.spec) &&
		styleSpecEqual(ao.SheetCard.spec, bo.SheetCard.spec) &&
		styleSpecEqual(ao.PopoverCard.spec, bo.PopoverCard.spec) &&
		styleSpecEqual(ao.MenuPopup.spec, bo.MenuPopup.spec) &&
		partStyleEqual(ao.MenuItem, bo.MenuItem) &&
		partStyleEqual(ao.MenuItemDestructive, bo.MenuItemDestructive) &&
		styleSpecEqual(ao.SelectPopup.spec, bo.SelectPopup.spec) &&
		partStyleEqual(ao.SelectOption, bo.SelectOption) &&
		styleSpecEqual(ao.ComboboxPopup.spec, bo.ComboboxPopup.spec) &&
		partStyleEqual(ao.ComboboxItem, bo.ComboboxItem) &&
		styleSpecEqual(ao.CompletionPopup.spec, bo.CompletionPopup.spec) &&
		partStyleEqual(ao.CompletionItem, bo.CompletionItem) &&
		partStyleEqual(ao.Tab, bo.Tab) &&
		partStyleEqual(ao.TabClose, bo.TabClose) &&
		partStyleEqual(ao.Segment, bo.Segment) &&
		partStyleEqual(ao.CheckboxBox, bo.CheckboxBox) &&
		partStyleEqual(ao.RadioCircle, bo.RadioCircle)
}

func overrideStyleSlot(dst *Style, src Style) {
	if !src.IsZero() {
		*dst = src
	}
}

func overridePartStyleSlots(dst, src *PartStyle) {
	overrideStyleSlot(&dst.Base, src.Base)
	overrideStyleSlot(&dst.Checked, src.Checked)
	overrideStyleSlot(&dst.Selected, src.Selected)
	overrideStyleSlot(&dst.Highlighted, src.Highlighted)
}

func mergeComponentStylesOptions(dst, src *ComponentStylesOptions) {
	overrideStyleSlot(&dst.Tooltip, src.Tooltip)
	overrideStyleSlot(&dst.Toast, src.Toast)
	overridePartStyleSlots(&dst.ToastAction, &src.ToastAction)
	overridePartStyleSlots(&dst.ToastClose, &src.ToastClose)
	overrideStyleSlot(&dst.DialogScrim, src.DialogScrim)
	overrideStyleSlot(&dst.DialogCard, src.DialogCard)
	overrideStyleSlot(&dst.SheetCard, src.SheetCard)
	overrideStyleSlot(&dst.PopoverCard, src.PopoverCard)
	overrideStyleSlot(&dst.MenuPopup, src.MenuPopup)
	overridePartStyleSlots(&dst.MenuItem, &src.MenuItem)
	overridePartStyleSlots(&dst.MenuItemDestructive, &src.MenuItemDestructive)
	overrideStyleSlot(&dst.SelectPopup, src.SelectPopup)
	overridePartStyleSlots(&dst.SelectOption, &src.SelectOption)
	overrideStyleSlot(&dst.ComboboxPopup, src.ComboboxPopup)
	overridePartStyleSlots(&dst.ComboboxItem, &src.ComboboxItem)
	overrideStyleSlot(&dst.CompletionPopup, src.CompletionPopup)
	overridePartStyleSlots(&dst.CompletionItem, &src.CompletionItem)
	overridePartStyleSlots(&dst.Tab, &src.Tab)
	overridePartStyleSlots(&dst.TabClose, &src.TabClose)
	overridePartStyleSlots(&dst.Segment, &src.Segment)
	overridePartStyleSlots(&dst.CheckboxBox, &src.CheckboxBox)
	overridePartStyleSlots(&dst.RadioCircle, &src.RadioCircle)
}

const componentStylesStackCap = 8

type componentStylesLayerBuf struct {
	inline [componentStylesStackCap]*ComponentStyles
	n      int
	heap   []*ComponentStyles
}

func (b *componentStylesLayerBuf) push(cs *ComponentStyles) {
	if cs == nil {
		return
	}
	if b.heap != nil {
		b.heap = append(b.heap, cs)
		return
	}
	if b.n < len(b.inline) {
		b.inline[b.n] = cs
		b.n++
		return
	}
	b.heap = make([]*ComponentStyles, b.n+1, b.n*2)
	copy(b.heap, b.inline[:b.n])
	b.heap[b.n] = cs
}

func (b *componentStylesLayerBuf) slice() []*ComponentStyles {
	if b.heap != nil {
		return b.heap
	}
	return b.inline[:b.n]
}

func unwrapNoopSingleSlot(child Element) Element {
	if isEmptyElement(child) {
		return emptySlotSingleton
	}
	resolved, hasContent, err := unwrapSingleSlot(child)
	if err != nil {
		return &singleSlotGuard{child: child}
	}
	if !hasContent {
		return emptySlotSingleton
	}
	return resolved
}

func isEmptySingleSlot(child Element) bool {
	if isEmptyElement(child) {
		return true
	}
	_, hasContent, err := unwrapSingleSlot(child)
	return err == nil && !hasContent
}

// WithControlSize overrides the active ControlSize for descendants of child without creating a RenderNode.
// ControlSizeInherit and out-of-range values act as a zero-allocation pass-through for valid single slots
// while preserving single-slot validation errors for multi-element children.
func WithControlSize(size ControlSize, child Element) Element {
	if size == ControlSizeInherit || size > ControlSizeLarge {
		return unwrapNoopSingleSlot(child)
	}
	if isEmptySingleSlot(child) {
		return emptySlotSingleton
	}
	return &envElement{
		keyID: controlSizeEnvKey.id,
		val:   size,
		equal: controlSizeEnvEqual,
		child: child,
	}
}

// WithComponentStyles layers non-zero leaf Style slots from styles over enclosing scopes
// for descendants of child without creating a RenderNode.
// A nil or all-zero handle acts as a zero-allocation pass-through for valid single slots
// while preserving single-slot validation errors for multi-element children.
func WithComponentStyles(styles *ComponentStyles, child Element) Element {
	norm := normalizeComponentStyles(styles)
	if norm == nil {
		return unwrapNoopSingleSlot(child)
	}
	if isEmptySingleSlot(child) {
		return emptySlotSingleton
	}
	return &envElement{
		keyID: componentStylesEnvKey.id,
		val:   componentStylesScopeVal{styles: norm, replace: false},
		equal: componentStylesEnvEqual,
		child: child,
	}
}

// WithComponentStylesReplace establishes a replacement ComponentStyles barrier for descendants of child,
// blocking inheritance from outer WithComponentStyles scopes and App.ComponentStyles.
// Passing nil clears all inherited component styles within the subtree.
func WithComponentStylesReplace(styles *ComponentStyles, child Element) Element {
	if isEmptySingleSlot(child) {
		return emptySlotSingleton
	}
	return &envElement{
		keyID: componentStylesEnvKey.id,
		val:   componentStylesScopeVal{styles: normalizeComponentStyles(styles), replace: true},
		equal: componentStylesEnvEqual,
		child: child,
	}
}

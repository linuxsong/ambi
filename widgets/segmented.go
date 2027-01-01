package widgets

import (
	"slices"

	"github.com/linuxsong/ambi/core"
)

// SegmentElement configures one option inside a SegmentedControl.
type SegmentElement struct {
	key      string
	title    string
	id       string
	icon     core.Element
	label    string
	hasLabel bool
	disabled bool
}

type segmentProps struct {
	key      string
	refKey   string
	title    string
	id       string
	icon     core.Element
	hasIcon  bool
	label    string
	hasLabel bool
	disabled bool
}

// Segment returns a segment builder identified by key with visible title.
func Segment(key, title string) *SegmentElement {
	return &SegmentElement{key: key, title: title}
}

// ID sets an explicit external node ID on the segment element.
func (s *SegmentElement) ID(id string) *SegmentElement {
	if s == nil {
		return nil
	}
	s.id = id
	return s
}

// Icon sets a leading icon element (or centered icon when title is empty),
// matching IconButton's core.Element slot contract.
func (s *SegmentElement) Icon(icon core.Element) *SegmentElement {
	if s == nil {
		return nil
	}
	s.icon = icon
	return s
}

// Label sets the explicit accessible label for the segment, suppressing the
// title fallback even when empty.
func (s *SegmentElement) Label(label string) *SegmentElement {
	if s == nil {
		return nil
	}
	s.label = label
	s.hasLabel = true
	return s
}

// Disabled makes this individual segment non-interactive and excluded from
// keyboard roving traversal.
func (s *SegmentElement) Disabled(disabled bool) *SegmentElement {
	if s == nil {
		return nil
	}
	s.disabled = disabled
	return s
}

func (s *SegmentElement) freeze() segmentProps {
	icon, hasIcon := core.SingleSlot(s.icon)
	return segmentProps{
		key:      s.key,
		title:    s.title,
		id:       s.id,
		icon:     icon,
		hasIcon:  hasIcon,
		label:    s.label,
		hasLabel: s.hasLabel,
		disabled: s.disabled,
	}
}

// SegmentedControlElement configures a joined row of segments operating in
// single-select radio mode or multi-select toggle mode.
type SegmentedControlElement struct {
	common        commonConfig
	selected      string
	selectedKeys  []string
	options       []segmentProps
	onSelect      func(*core.Cx, string)
	onToggle      func(*core.Cx, string, bool)
	multi         bool
	allowEmpty    bool
	hasAllowEmpty bool
	disabled      bool
	readOnly      bool
	label         string
	hasLabel      bool
}

type segmentedControlProps struct {
	common        commonConfig
	selected      string
	selectedKeys  []string
	options       []segmentProps
	onSelect      func(*core.Cx, string)
	onToggle      func(*core.Cx, string, bool)
	multi         bool
	allowEmpty    bool
	hasAllowEmpty bool
	disabled      bool
	readOnly      bool
	label         string
	hasLabel      bool
}

// SegmentedControl returns a single-select segmented control builder with
// selected initially highlighted. Switch to multi-select mode with SelectedKeys
// or OnToggle.
func SegmentedControl(selected string) *SegmentedControlElement {
	return &SegmentedControlElement{selected: selected}
}

// Option appends a text segment option identified by key.
func (e *SegmentedControlElement) Option(key, title string) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.options = append(e.options, segmentProps{key: key, title: title})
	return e
}

// Add appends segment descriptions in order, skipping nil entries.
func (e *SegmentedControlElement) Add(segments ...*SegmentElement) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	for _, seg := range segments {
		if seg != nil {
			e.options = append(e.options, seg.freeze())
		}
	}
	return e
}

// OnSelect sets the callback invoked when the user chooses a segment in
// single-select mode.
func (e *SegmentedControlElement) OnSelect(fn func(*core.Cx, string)) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.onSelect = fn
	return e
}

// SelectedKeys switches the control into multi-select mode and marks the given
// keys as active.
func (e *SegmentedControlElement) SelectedKeys(keys []string) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.selectedKeys = slices.Clone(keys)
	e.multi = true
	return e
}

// OnToggle switches the control into multi-select mode and runs fn when a
// segment is toggled on or off.
func (e *SegmentedControlElement) OnToggle(fn func(*core.Cx, string, bool)) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.onToggle = fn
	e.multi = true
	return e
}

// AllowEmpty controls whether the last active segment can be toggled off in
// multi-select mode (defaults to true in multi-select mode).
func (e *SegmentedControlElement) AllowEmpty(allow bool) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.allowEmpty = allow
	e.hasAllowEmpty = true
	return e
}

// Disabled disables the entire control and removes it from focus order.
func (e *SegmentedControlElement) Disabled(disabled bool) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// ReadOnly keeps segments focusable while blocking user selection changes.
func (e *SegmentedControlElement) ReadOnly(readOnly bool) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.readOnly = readOnly
	return e
}

// Label sets the explicit accessible label for the segmented group.
func (e *SegmentedControlElement) Label(label string) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Style appends custom styles onto the segmented control root.
func (e *SegmentedControlElement) Style(styles ...core.Style) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the segmented control root.
func (e *SegmentedControlElement) Paint(b core.PaintBindings) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the segmented control root node.
func (e *SegmentedControlElement) Ref(r *core.Ref) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the segmented control root as privacy-sensitive.
func (e *SegmentedControlElement) Private() *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the segmented control root.
func (e *SegmentedControlElement) ID(id string) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the control shell.
func (e *SegmentedControlElement) ScopeID(scope string) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the control shell.
func (e *SegmentedControlElement) Key(key string) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the control shell.
func (e *SegmentedControlElement) GlobalKey(key core.GlobalKey) *SegmentedControlElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

func resolveMultiSelection(p *segmentedControlProps) (active map[string]struct{}, count int) {
	if !p.multi || len(p.selectedKeys) == 0 {
		return nil, 0
	}
	active = make(map[string]struct{}, len(p.selectedKeys))
	for _, k := range p.selectedKeys {
		active[k] = struct{}{}
	}
	counted := make(map[string]struct{}, len(active))
	for i := range p.options {
		k := p.options[i].key
		if _, ok := active[k]; !ok {
			continue
		}
		if _, dup := counted[k]; !dup {
			counted[k] = struct{}{}
			count++
		}
	}
	return active, count
}

func segmentAccessibleLabel(opt segmentProps) string {
	if opt.hasLabel {
		return opt.label
	}
	return opt.title
}

func buildSegmentItem(
	cx *core.Cx,
	th *core.Theme,
	m controlMetrics,
	p *segmentedControlProps,
	opt segmentProps,
	isSelected bool,
	activeCount int,
	allowEmpty bool,
) core.Element {
	segDisabled := p.disabled || opt.disabled
	iconOnly := opt.hasIcon && opt.title == ""
	sb := core.NewStyle().
		Row().AlignItems(core.Center).JustifyContent(core.Center).Shrink(0).
		Radius(th.RadiusSmall).TextColor(core.ColorText).FocusRing(core.FocusRingAuto)
	if iconOnly {
		sb.PaddingX(m.gap).MinWidth(max(m.minHeight-4, 22))
	} else {
		sb.PaddingX(m.buttonPadX)
		if opt.hasIcon {
			sb.Gap(m.gap)
		}
	}
	if segDisabled || p.readOnly {
		sb.Cursor(core.CursorDefault)
	} else {
		sb.Cursor(core.CursorPointer)
	}
	if isSelected {
		sb.Background(core.ColorAccentFill).TextColor(core.ColorAccentText)
	} else if !segDisabled && !p.readOnly {
		sb.HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) })
	}
	if opt.disabled && !p.disabled {
		sb.DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5).Cursor(core.CursorDefault) })
	} else {
		sb.DisabledFunc(func(s *core.StyleBuilder) { s.Cursor(core.CursorDefault) })
	}

	var partFlags core.PartStyleFlags
	if isSelected {
		partFlags |= core.PartSelected | core.PartChecked | core.PartNoSelectedBaseHover
	}
	if p.readOnly || segDisabled {
		partFlags |= core.PartSkipHoverActive
	}
	if p.disabled {
		partFlags |= core.PartSkipDisabled
	}
	partStyle := core.PreparePartStyle(cx.ComponentStyles().Options().Segment, core.PartStyle{}, partFlags)

	var body []core.Element
	if opt.hasIcon {
		body = append(body, buildDecorativeIcon(opt.icon))
	}
	if !iconOnly {
		body = append(body, core.Text(opt.title).Style(btnTextTruncateStyle))
	}

	d := core.Div(body...).
		Disabled(segDisabled).
		Focusable(!segDisabled).
		BlockActivation(p.readOnly)
	if p.readOnly || segDisabled {
		d.Style(sb.Build(), partStyle, defaultCursorStyle)
	} else {
		d.Style(sb.Build(), partStyle)
	}
	if opt.id != "" {
		d.ID(opt.id)
	}
	wireSegmentActivation(d, p, opt.key, segDisabled, isSelected, activeCount, allowEmpty)

	role := core.RoleRadio
	if p.multi {
		role = core.RoleButton
	}
	tri := core.TriStateFalse
	if isSelected {
		tri = core.TriStateTrue
	}
	sem := core.NewSemantics().
		Role(role).
		Label(segmentAccessibleLabel(opt)).
		Checked(tri).
		ReadOnly(p.readOnly)
	if !p.multi {
		sem.Selected(isSelected)
	}
	if opt.hasIcon && iconOnly {
		sem.PresentationalDescendants(true)
	}
	out := core.WithSemantics(sem.Build(), d)
	if !p.multi && isSelected {
		out = core.RovingActive(out)
	}
	return core.Keyed(opt.refKey, out)
}

func wireSegmentActivation(
	d *core.DivElement,
	p *segmentedControlProps,
	key string,
	segDisabled bool,
	isSelected bool,
	activeCount int,
	allowEmpty bool,
) {
	if segDisabled || p.readOnly {
		return
	}
	if p.multi {
		if p.onToggle == nil {
			return
		}
		onToggle := p.onToggle
		canTurnOff := allowEmpty || activeCount > 1
		d.OnClick(func(ecx *core.Cx) {
			if isSelected && !canTurnOff {
				return
			}
			onToggle(ecx, key, !isSelected)
		})
		return
	}
	if p.onSelect == nil {
		return
	}
	onSelect := p.onSelect
	selected := p.selected
	d.OnClick(func(ecx *core.Cx) {
		if key != selected {
			onSelect(ecx, key)
		}
	})
}

// Element freezes the SegmentedControl builder into an immutable core.Element.
func (e *SegmentedControlElement) Element() core.Element {
	if e == nil {
		return nil
	}
	opts := slices.Clone(e.options)
	rawKeys := make([]string, len(opts))
	for i := range opts {
		rawKeys[i] = opts[i].key
	}
	refKeys := disambiguateKeys(rawKeys)
	for i := range opts {
		opts[i].refKey = refKeys[i]
	}
	p := segmentedControlProps{
		common:        e.common.freeze(),
		selected:      e.selected,
		selectedKeys:  slices.Clone(e.selectedKeys),
		options:       opts,
		onSelect:      e.onSelect,
		onToggle:      e.onToggle,
		multi:         e.multi,
		allowEmpty:    e.allowEmpty,
		hasAllowEmpty: e.hasAllowEmpty,
		disabled:      e.disabled,
		readOnly:      e.readOnly,
		label:         e.label,
		hasLabel:      e.hasLabel,
	}
	el := core.Func(func(cx *core.Cx) core.Element {
		// Work on a per-build copy: the effective state derived from the Field
		// environment must never leak into the frozen props captured by closures.
		p := p
		fc := ReadFieldContext(cx)
		p.readOnly = fieldReadOnly(cx, p.readOnly)
		th := cx.Theme()
		m := resolveControlMetrics(th, cx.ControlSize(), cx.TextScale())
		allowEmpty := p.multi
		if p.hasAllowEmpty {
			allowEmpty = p.allowEmpty
		}
		activeSet, activeCount := resolveMultiSelection(&p)
		selectedIdx := -1
		if !p.multi {
			for i := range p.options {
				if p.options[i].key == p.selected {
					selectedIdx = i
					break
				}
			}
		}

		children := make([]core.Element, len(p.options))
		for i, opt := range p.options {
			isSelected := i == selectedIdx
			if p.multi {
				_, isSelected = activeSet[opt.key]
			}
			children[i] = buildSegmentItem(cx, th, m, &p, opt, isSelected, activeCount, allowEmpty)
		}

		rootSB := core.NewStyle().
			Row().AlignItems(core.Stretch).Gap(2).Padding(2).Shrink(0).
			MinHeight(m.minHeight).Radius(m.radius).
			Border(1, core.ColorBorder).DefaultBackground(core.ColorSurface).
			TextColor(core.ColorText).FontSize(m.fontSize).
			DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5) })
		d := core.Div(children...).Disabled(p.disabled)
		applyRootVisual(d, rootSB.Build(), p.common)

		role := core.RoleRadioGroup
		if p.multi {
			role = core.RoleGroup
		}
		sem := core.NewSemantics().
			Role(role).
			ReadOnly(p.readOnly)
		if p.multi {
			sem.Multiselectable(true)
		}
		if p.hasLabel {
			sem.Label(p.label)
		}
		fc.ApplyTo(sem, p.hasLabel)
		orientation := core.RovingHorizontal
		if !p.multi {
			orientation = core.RovingBoth
		}
		rovingOpts := core.RovingOptions{
			Orientation:    orientation,
			Boundary:       core.RovingWrap,
			HomeEnd:        core.RovingHomeEndEnabled,
			ActivateOnMove: !p.multi,
		}
		// Segment icons accept arbitrary elements; the root owns the Field
		// association and clears it once for the whole subtree.
		return ClearFieldContext(core.RovingGroup(rovingOpts, core.WithSemantics(sem.Build(), d)))
	})
	return applyShellIdentity(el, p.common.ident)
}

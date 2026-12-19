package ui

// SegmentedElement is a row of joined buttons choosing one option (single-select)
// or toggling several options independently (multi-select). Create it with Segmented().
type SegmentedElement struct {
	base
	selected      string
	selectedKeys  []string
	options       []segment
	onSelect      func(cx *Cx, key string)
	onToggle      func(cx *Cx, key string, selected bool)
	multi         bool
	allowEmpty    bool
	hasAllowEmpty bool
}

type segment struct {
	key, title string
	icon       IconSource
	tooltip    string
	label      string
	hasLabel   bool
	disabled   bool
}

// SegmentElement describes one option in a Segmented control.
// Create it with Segment() and pass it to SegmentedElement.Add.
type SegmentElement struct {
	key, title string
	icon       IconSource
	tooltip    string
	label      string
	hasLabel   bool
	disabled   bool
}

// Segment returns a segment description for SegmentedElement.Add.
// The key is its ID within the control (no '/'); title is the visible text
// (leave empty with Icon for an icon-only compact segment).
func Segment(key, title string) *SegmentElement {
	return &SegmentElement{key: key, title: title}
}

// Icon shows a vector icon (built-in IconName, SVGIcon, or PathIcon) before
// the title, or centered alone when title is empty. Pass nil (or a zero value)
// to remove it.
func (s *SegmentElement) Icon(src IconSource) *SegmentElement {
	s.icon = normalizeIconSource(src)
	return s
}

// Tooltip shows text after the pointer rests on the segment. For icon-only
// segments without an explicit Label, Tooltip also provides the accessible label.
func (s *SegmentElement) Tooltip(text string) *SegmentElement {
	s.tooltip = text
	return s
}

// Label sets the semantic label (defaults to title, or Tooltip for icon-only
// segments).
func (s *SegmentElement) Label(label string) *SegmentElement {
	s.label, s.hasLabel = label, true
	return s
}

// Disabled makes this segment non-interactive.
func (s *SegmentElement) Disabled(disabled bool) *SegmentElement {
	s.disabled = disabled
	return s
}

func (*SegmentedElement) isElement() {}

// Segmented returns a segmented control showing the option with key selected
// as chosen in single-select mode, or configured with SelectedKeys/OnToggle
// for multi-select mode.
//
// In single-select mode (the default), Agents and accessibility see a
// RoleRadioGroup of RoleRadio options: Tab focuses the selected option and arrow
// keys move to the previous or next enabled option and select it.
//
// In multi-select mode (when SelectedKeys or OnToggle is called), Agents and
// accessibility see a RoleGroup of toggle RoleButton segments with a single Tab
// stop: arrow keys and Home/End move focus without toggling, and Space/Enter
// toggle the focused segment.
func Segmented(id, selected string) *SegmentedElement {
	return &SegmentedElement{base: base{id: id}, selected: selected}
}

// Option appends a text option. The key is its ID within the control (no '/'),
// passed to OnSelect or OnToggle; title is the visible text.
func (s *SegmentedElement) Option(key, title string) *SegmentedElement {
	s.options = append(s.options, segment{key: key, title: title})
	return s
}

// Add appends segment descriptions in order (skipping nil elements).
func (s *SegmentedElement) Add(segments ...*SegmentElement) *SegmentedElement {
	for _, seg := range segments {
		if seg != nil {
			s.options = append(s.options, segment{
				key:      seg.key,
				title:    seg.title,
				icon:     seg.icon,
				tooltip:  seg.tooltip,
				label:    seg.label,
				hasLabel: seg.hasLabel,
				disabled: seg.disabled,
			})
		}
	}
	return s
}

// OnSelect runs fn with the key of the option the user picks in single-select mode.
func (s *SegmentedElement) OnSelect(fn func(cx *Cx, key string)) *SegmentedElement {
	s.onSelect = fn
	return s
}

// SelectedKeys switches the control to multi-select mode and marks the given
// segment keys as selected.
func (s *SegmentedElement) SelectedKeys(keys []string) *SegmentedElement {
	s.selectedKeys = keys
	s.multi = true
	return s
}

// OnToggle switches the control to multi-select mode and runs fn when a segment
// is toggled on or off.
func (s *SegmentedElement) OnToggle(fn func(cx *Cx, key string, selected bool)) *SegmentedElement {
	s.onToggle = fn
	s.multi = true
	return s
}

// AllowEmpty controls whether the last selected segment can be toggled off in
// multi-select mode (default true in multi-select mode; single-select always
// keeps one selection).
func (s *SegmentedElement) AllowEmpty(allow bool) *SegmentedElement {
	s.allowEmpty = allow
	s.hasAllowEmpty = true
	return s
}

// Disabled makes the control non-interactive.
func (s *SegmentedElement) Disabled(disabled bool) *SegmentedElement { s.disabled = disabled; return s }

// Label sets the semantic label of the group.
func (s *SegmentedElement) Label(label string) *SegmentedElement {
	s.label, s.hasLabel = label, true
	return s
}

var (
	segDisabledOwnStyles       = []func(*Style){func(s *Style) { s.Opacity(0.5).Cursor(CursorDefault) }}
	segDisabledInheritedStyles = []func(*Style){func(s *Style) { s.Cursor(CursorDefault) }}
)

func (s *SegmentedElement) lowerSegmentedMetrics(th *Theme, inherited, readOnly bool, m controlMetrics) *DivElement {
	d := &DivElement{base: s.base}
	if s.multi {
		d.role = RoleGroup
		d.ownAttrs().roving = rovingAttrGroup
	} else {
		d.role = RoleRadioGroup
	}
	if readOnly {
		d.ownAttrs().semReadOnly = true
	}
	def := &Style{}
	def.Row().AlignItems(Stretch).Gap(2).Padding(2).Shrink(0).Height(m.minHeight).
		Radius(m.radius).Border(1, th.Border).Background(th.Surface).TextColor(th.Text).applyControlBodyDefaults(m.fontSize)
	d.defaults = def
	d.flags |= divSingleLineTextControl
	d.defStates = stateStyles{disabled: []func(*Style){func(s *Style) { s.Opacity(0.5) }}}

	controlDisabled := inherited || s.disabled
	allowEmpty := s.multi
	if s.hasAllowEmpty {
		allowEmpty = s.allowEmpty
	}

	var active map[string]bool
	if s.multi && len(s.selectedKeys) > 0 {
		selectedSet := make(map[string]struct{}, len(s.selectedKeys))
		for _, k := range s.selectedKeys {
			selectedSet[k] = struct{}{}
		}
		active = make(map[string]bool, len(selectedSet))
		for _, o := range s.options {
			if _, ok := selectedSet[o.key]; ok {
				active[o.key] = true
			}
		}
	}

	hover := []func(*Style){func(s *Style) { s.Background(th.SurfaceHover) }}
	selected, onSelect, onToggle := s.selected, s.onSelect, s.onToggle
	segCursor := CursorPointer
	if readOnly {
		segCursor = CursorDefault
	}
	for _, o := range s.options {
		key := o.key
		label := o.title
		if o.hasLabel {
			label = o.label
		} else if label == "" {
			label = o.tooltip
		}
		iconOnly := o.icon != nil && o.title == ""
		seg := Div().ID(key).Row().AlignItems(Center).JustifyContent(Center).Shrink(0).
			Radius(th.RadiusSmall).Cursor(segCursor).Label(label)
		if iconOnly {
			seg.PaddingX(m.gap).MinWidth(m.baseHeight)
		} else {
			seg.PaddingX(m.buttonPadX)
			if o.icon != nil {
				seg.Gap(m.gap)
			}
		}
		if o.tooltip != "" {
			seg.Tooltip(o.tooltip)
		}
		if o.icon != nil {
			seg.Child(Icon(o.icon).FontSize(m.fontSize + 2).Shrink(0))
		}
		if !iconOnly {
			seg.Child(Text(o.title).Truncate())
		}

		segDisabled := controlDisabled || o.disabled
		seg.defStates.disabled = segDisabledInheritedStyles
		if o.disabled {
			seg.disabled = true
			if !controlDisabled {
				seg.defStates.disabled = segDisabledOwnStyles
			}
		}
		seg.focusable, seg.presentational = true, true
		seg.checkState = 1
		if readOnly {
			seg.ownAttrs().semReadOnly = true
		}
		var isSelected bool
		if s.multi {
			seg.role = RoleButton
			isSelected = active[key]
			if onToggle != nil && !segDisabled && !readOnly {
				// Read-only snapshot keeps nodeBuild immutable when an Observed/Memo view refuses an update.
				cur := isSelected
				canTurnOff := allowEmpty || len(active) > 1
				seg.toggle = func(cx *Cx) {
					if cur && !canTurnOff {
						return
					}
					onToggle(cx, key, !cur)
				}
			}
		} else {
			seg.role = RoleRadio
			isSelected = key == selected
			if onSelect != nil && !segDisabled && !readOnly {
				seg.onClick = func(cx *Cx) {
					if key != selected {
						onSelect(cx, key)
					}
				}
			}
		}

		if isSelected {
			seg.checkState = 2
			seg.Background(th.AccentFill).TextColor(th.AccentText)
		} else if !segDisabled && !readOnly {
			seg.defStates.hover = hover
		}

		d.children = append(d.children, seg)
	}
	return d
}

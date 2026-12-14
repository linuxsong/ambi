package ui

// divStyleState contains the element state read while resolving a Div's target
// style. Animation is applied separately, after the target has been resolved.
type divStyleState struct {
	Disabled, Focused, Hovered, Pressed, TouchActive, Dragging, DragOver bool
}

type preparedPaintStyle struct {
	source         *nodeBuild
	outputs        uint64
	theme          *Theme
	state          divStyleState
	base           Style
	style          Style
	stateMask      uint64
	explicitHeight bool
}

// Control lowering creates a fresh Div on each layout pass. Its defaults
// and the caller's state callback slices identify the original declaration.
func samePaintDiv(a, b *DivElement) bool {
	if a == b {
		return true
	}
	if a == nil || a.defaults == nil || b.defaults == nil || *a.defaults != *b.defaults || noStateStyles(&a.st) {
		return false
	}
	same := func(x, y []func(*Style)) bool {
		return len(x) == len(y) && (len(x) == 0 || &x[0] == &y[0])
	}
	return same(a.st.hover, b.st.hover) && same(a.st.active, b.st.active) &&
		same(a.st.focus, b.st.focus) && same(a.st.disabled, b.st.disabled) &&
		same(a.st.dragging, b.st.dragging) && same(a.st.dragOver, b.st.dragOver)
}

func (b *builder) reusePaintStyle(id string, p *preparedPaintStyle, sameSource bool, base *Style, state divStyleState) bool {
	// Render and component outputs advance independently within a frame.
	// An unrelated view rendering again must not invalidate this callback.
	owner := b.w.views[p.source.owner]
	if sameSource && p.base == *base && p.state == state && themesEqual(p.theme, b.th) &&
		(owner == nil || owner.output <= p.outputs) && b.componentOutputID <= p.outputs &&
		(len(b.viewBuilds) == 0 || b.output() <= p.outputs) {
		b.w.replayPreparedStyle(id)
		return true
	}
	delete(b.w.paintStyles, id)
	delete(b.w.verifyPaintFallback, id)
	return false
}

type rootSizing uint8

const (
	rootSizingNone rootSizing = iota
	rootSizingFill
	rootSizingFitHeight
)

// resolveDivStyle combines a Div's defaults, explicit style, state styles and
// inherited layout context. evaluate supplies each state callback's independent
// partial style, allowing verification to replay it without calling it again.
func resolveDivStyle(d *DivElement, parentStyle *Style, rootFill bool, th *Theme, state divStyleState, evaluate func(func(*Style)) Style) Style {
	sizing := rootSizingNone
	if rootFill {
		sizing = rootSizingFill
	}
	s, _ := resolveDivStyleWithMask(d, parentStyle, sizing, th, state, evaluate)
	return s
}

func resolveDivStyleWithMask(d *DivElement, parentStyle *Style, sizing rootSizing, th *Theme, state divStyleState, evaluate func(func(*Style)) Style) (Style, uint64) {
	s, mask, _ := resolveDivStyleFull(d, parentStyle, sizing, th, state, evaluate)
	return s, mask
}

func resolveDivStyleFull(d *DivElement, parentStyle *Style, sizing rootSizing, th *Theme, state divStyleState, evaluate func(func(*Style)) Style) (Style, uint64, bool) {
	var s Style
	var stateMask uint64
	explicitHeight := d.style.set[0]&(sHeight|sMaxH) != 0
	if d.defaults != nil {
		s.apply(d.defaults)
		if s.set[0]&sMinW != 0 && d.style.set[0]&sMinW == 0 {
			if d.style.set[0]&sWidth != 0 && d.style.width.kind != lenAuto {
				s.minW, s.set[0] = length{}, s.set[0]&^sMinW
			} else if d.style.set[0]&sMaxW != 0 && s.minW.kind == lenPx && d.style.maxW.kind == lenPx && s.minW.v > d.style.maxW.v {
				s.minW = d.style.maxW
			}
		}
		if s.set[0]&sMinH != 0 && d.style.set[0]&sMinH == 0 {
			if d.style.set[0]&sHeight != 0 && d.style.height.kind != lenAuto {
				s.minH, s.set[0] = length{}, s.set[0]&^sMinH
			} else if d.style.set[0]&sMaxH != 0 && s.minH.kind == lenPx && d.style.maxH.kind == lenPx && s.minH.v > d.style.maxH.v {
				s.minH = d.style.maxH
			}
		}
	}
	switch d.preset {
	case divPresetSectionHeader:
		s.Row().AlignItems(Center).Shrink(0).MarginTop(12).
			TextColor(th.TextMuted).TextRole(TextRoleBodyStrong).Bold()
	case divPresetListSectionHeader:
		s.Row().AlignItems(Center).Shrink(0).
			TextColor(th.TextMuted).TextRole(TextRoleBodyStrong).Bold()
	case divPresetOverlay:
		s.Background(th.Scrim)
	}
	s.apply(&d.style)
	const callerTypoMask = sFontSize | sWeight | sLineHeight
	callerTypoBits := d.style.set[0] & callerTypoMask
	callerRoleSet := d.style.set[1]&sTextRole != 0
	callerRole := d.style.textRole
	tabWidth := d.defaults != nil && d.role == RoleTab && d.selectRow
	explicitWidth := d.style.set[0] & (sWidth | sMaxW)
	if d.preset == divPresetDivider {
		s.Background(th.Border).Shrink(0)
		if parentStyle != nil && (parentStyle.direction == dirRow || parentStyle.direction == dirRowReverse) {
			s.Width(1).AlignSelf(Stretch)
		} else {
			s.Height(1).AlignSelf(Stretch)
		}
	}
	applyStateList := func(list []func(*Style), isCaller bool) {
		for _, fn := range list {
			if fn != nil {
				r := evaluate(fn)
				stateMask |= r.set[0] & paintBindingAllowed
				if r.set[0]&(sHeight|sMaxH) != 0 {
					explicitHeight = true
				}
				if tabWidth {
					explicitWidth |= r.set[0] & (sWidth | sMaxW)
				}
				if isCaller {
					callerTypoBits |= r.set[0] & callerTypoMask
					if r.set[1]&sTextRole != 0 {
						callerRoleSet = true
						callerRole = r.textRole
					}
				}
				s.apply(&r)
			}
		}
	}
	refine := func(on bool, defList, userList []func(*Style)) {
		if !on {
			return
		}
		applyStateList(defList, false)
		applyStateList(userList, true)
	}
	refine(!state.Disabled && state.Hovered, d.defStates.hover, d.st.hover)
	refine(state.Focused, d.defStates.focus, d.st.focus)
	refine(!state.Disabled && state.Pressed && (state.Hovered || state.TouchActive), d.defStates.active, d.st.active)
	refine(state.Disabled, d.defStates.disabled, d.st.disabled)
	refine(state.Dragging, nil, d.st.dragging)
	refine(state.DragOver, nil, d.st.dragOver)
	if callerRoleSet && callerRole != TextRoleInherit && s.textRole != TextRoleInherit {
		// Clear typography fields from defaults/preset layers so a caller's
		// winning TextRole resolves cleanly without dropping caller overrides.
		clearBits := (s.set[0] & callerTypoMask) &^ callerTypoBits
		if clearBits&sFontSize != 0 {
			s.fontSize = 0
		}
		if clearBits&sWeight != 0 {
			s.weight = 0
		}
		if clearBits&sLineHeight != 0 {
			s.lineHeight = 0
		}
		s.set[0] &^= clearBits
	}
	if tabWidth && explicitWidth == sWidth && s.width.kind != lenAuto {
		s.maxW, s.set[0] = length{}, s.set[0]&^sMaxW
	}
	switch sizing {
	case rootSizingFill:
		if s.set[0]&sGrow == 0 {
			s.Grow(1) // the root element fills the window (and panes fill a split)
		}
		if s.grow > 0 && s.set[0]&sBasis == 0 && (s.overflowX == overflowScroll || s.overflowY == overflowScroll) {
			// Growing scrollers fill free space instead of using their content size.
			s.Basis(0)
		}
	case rootSizingFitHeight:
		if s.set[0]&sGrow == 0 {
			s.Grow(1) // fill MinHeight or an externally constrained height
		}
		if s.set[0]&sMinH == 0 {
			// Allow FitContent panels clamped to MaxHeight to shrink the root
			// so inner scroll containers can scroll instead of overflowing.
			s.MinHeight(0)
		}
		// Do not set Basis(0): the FitContent window measures its root under
		// MaxContent height, so scroll roots must retain auto flex-basis.
	default:
		if s.grow > 0 && s.set[0]&sBasis == 0 && (s.overflowX == overflowScroll || s.overflowY == overflowScroll) {
			// Growing scrollers fill free space instead of using their content size.
			s.Basis(0)
		}
	}
	return s, stateMask, explicitHeight
}

// stateStyleFull resolves the target style of p's node for its element states,
// also reporting whether the node or its active state styles set an explicit
// height or max-height. A Div built in an element memo has no state styles or
// defaults (memoDiv), so its resolved style is the one it was built with, which
// p paints toward: its color target while a transition animates (colorTargets
// hold resolved styles), otherwise its painted style. A transition that ended
// in a repaint frame left the target as a paint override and n.style where it
// started.
func (b *builder) stateStyleFull(p *frame, n *node, st *elemState) (Style, uint64, bool) {
	if len(p.themeScopes) > 0 {
		prevTh := b.th
		b.th = p.effectiveTheme(n, prevTh)
		defer func() { b.th = prevTh }()
	}
	if n.sourceDiv != nil {
		return b.divStyleFull(n.sourceDiv, n, st)
	}
	if e := n.textStyleSource(); e != nil {
		s, mask := b.resolveTextStyleWithMask(e, n, st)
		return s, mask, false
	}
	if s, ok := p.colorTargets[n]; ok {
		return s, p.paintStateMask(n), false
	}
	if s, ok := p.paintOverrides[n]; ok {
		return s, p.paintStateMask(n), false
	}
	return n.style, p.paintStateMask(n), false
}

func (b *builder) divStyle(d *DivElement, n *node, st *elemState) Style {
	s, _ := b.divStyleWithMask(d, n, st)
	return s
}

func (b *builder) divStyleWithMaskFor(d *DivElement, parent *node, id string, disabled bool, st *elemState) (Style, uint64, bool) {
	state := divStyleState{Disabled: disabled, Focused: id != "" && b.w.focus == id}
	source := d.numberRowStyleID()
	if !disabled && source != "" {
		state.Focused = b.w.focus == source
		st = b.readState(source, d.buildStateFields(false))
	}
	activeID := id
	if source != "" {
		activeID = source
	}
	if st != nil {
		state.Hovered, state.Pressed = st.hovered, st.pressed
		if !disabled && b.w.touchActive(activeID) {
			state.TouchActive = true
		}
		state.Dragging, state.DragOver = st.dragging, st.dragOver
		// Press/release targets the field ID. A paint-only frame cannot
		// update its anonymous row while the pointer can activate it.
		if source != "" && (state.Hovered || state.TouchActive) && len(d.st.active) != 0 {
			b.f.colorUnsafe = true
		}
	}
	if b.w.paintStyles != nil && id != "" {
		if p, ok := b.w.paintStyles[id]; ok && b.reusePaintStyle(id, &p, samePaintDiv(p.source.sourceDiv, d), &d.style, state) {
			return p.style, p.stateMask, p.explicitHeight
		}
	}
	var parentStyle *Style
	sizing := rootSizingNone
	if parent != nil {
		parentStyle = &parent.style
		switch {
		case parent.up == nil && b.w.fitPanel.enabled:
			sizing = rootSizingFitHeight
		case parent.up == nil || parent.fillChild:
			sizing = rootSizingFill
		}
	}
	s, stateMask, explicitHeight := resolveDivStyleFull(d, parentStyle, sizing, b.th, state, func(fn func(*Style)) Style {
		return verifyPureValue(b.w, "state style:"+id, func() Style {
			var r Style
			fn(&r)
			return r
		})
	})
	if d.list != nil && d.list.tableRows && parent != nil {
		// The rows List sits in the Table's horizontally scrollable content.
		table := b.f.parent(parent)
		if vertical := table.style.scrollbarVisibility & scrollbarVisibilityYMask; vertical != 0 {
			s.scrollbarVisibility = s.scrollbarVisibility&^scrollbarVisibilityYMask | vertical
			s.set[0] |= sScrollbarVisibility
		}
	}
	return s, stateMask, explicitHeight
}

func (b *builder) divStyleWithMask(d *DivElement, n *node, st *elemState) (Style, uint64) {
	s, mask, _ := b.divStyleFull(d, n, st)
	return s, mask
}

func (b *builder) divStyleFull(d *DivElement, n *node, st *elemState) (Style, uint64, bool) {
	return b.divStyleWithMaskFor(d, b.f.parent(n), n.id, n.disabled, st)
}

// textStyleSource is retained in cold data only for text with state callbacks.
func (n *node) textStyleSource() *TextElement {
	if n.attrs != nil && n.attrs.textSource != nil && !noStateStyles(&n.attrs.textSource.st) {
		return n.attrs.textSource
	}
	return nil
}

func textStyleFields(e *TextElement, disabled bool) stateFields {
	var fields stateFields
	if !disabled {
		if len(e.st.hover) != 0 {
			fields |= stateHover
		}
		if len(e.st.active) != 0 {
			fields |= stateHover | statePress
		}
	}
	if len(e.st.focus) != 0 {
		fields |= stateFocus
	}
	return fields
}

func (b *builder) resolveTextStyle(e *TextElement, n *node, st *elemState) Style {
	s, _ := b.resolveTextStyleWithMask(e, n, st)
	return s
}

func (b *builder) resolveTextStyleWithMask(e *TextElement, n *node, st *elemState) (Style, uint64) {
	if p, ok := b.w.paintStyles[n.id]; ok {
		same := p.source.attrs != nil && p.source.attrs.textSource == e
		if b.reusePaintStyle(n.id, &p, same, &e.style, b.w.verifyStyleState(n)) {
			return p.style, p.stateMask
		}
	}
	s := e.style
	e.setDefaultTextCursor(&s)
	var stateMask uint64
	refine := func(list []func(*Style)) {
		for _, fn := range list {
			if fn != nil {
				r := verifyPureValue(b.w, "state style:"+n.id, func() Style {
					var r Style
					fn(&r)
					return r
				})
				stateMask |= r.set[0] & paintBindingAllowed
				s.apply(&r)
			}
		}
	}
	if st != nil && st.hovered && !n.disabled {
		refine(e.st.hover)
	}
	if st != nil && b.w.focus == n.id {
		refine(e.st.focus)
	}
	if st != nil && st.pressed && (st.hovered || b.w.touchActive(n.id)) && !n.disabled {
		refine(e.st.active)
	}
	if n.disabled {
		refine(e.st.disabled)
	}
	return s, stateMask
}

func (e *TextElement) setDefaultTextCursor(s *Style) {
	if !e.selectable || s.set[0]&sCursor != 0 {
		return
	}
	if e.hasClick() {
		s.Cursor(CursorPointer)
	} else {
		s.Cursor(CursorText)
	}
}

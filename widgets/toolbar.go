package widgets

import (
	"slices"

	"github.com/linuxsong/ambi/core"
)

var (
	toolbarSepHorizStyle = core.NewStyle().Width(1).Height(16).Background(core.ColorBorder).Shrink(0).MarginX(2).Build()
	toolbarSepVertStyle  = core.NewStyle().Height(1).Width(16).Background(core.ColorBorder).Shrink(0).MarginY(2).Build()
)

// ToolbarElement configures a single-pass priority overflow toolbar with
// roving keyboard focus and RoleToolbar semantics.
type ToolbarElement struct {
	common        commonConfig
	entries       []toolbarEntry
	vertical      bool
	disabled      bool
	label         string
	hasLabel      bool
	overflowMode  ToolbarOverflowMode
	overflowItems []MenuItem
}

type toolbarProps struct {
	common        commonConfig
	entries       []toolbarEntry
	vertical      bool
	disabled      bool
	label         string
	hasLabel      bool
	overflowMode  ToolbarOverflowMode
	overflowItems []MenuItem
}

// Toolbar returns a horizontal action bar builder containing any provided
// elements as pinned toolbar items.
func Toolbar(children ...core.Element) *ToolbarElement {
	t := &ToolbarElement{}
	t.Child(children...)
	return t
}

// Horizontal lays the toolbar out horizontally (default).
func (e *ToolbarElement) Horizontal() *ToolbarElement {
	if e == nil {
		return nil
	}
	e.vertical = false
	return e
}

// Vertical lays the toolbar out vertically and switches roving arrow keys and
// separators to match.
func (e *ToolbarElement) Vertical() *ToolbarElement {
	if e == nil {
		return nil
	}
	e.vertical = true
	return e
}

// Label sets the accessible label of the RoleToolbar container.
func (e *ToolbarElement) Label(label string) *ToolbarElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Disabled disables the toolbar, its items, and its overflow trigger.
func (e *ToolbarElement) Disabled(disabled bool) *ToolbarElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// Child appends elements as pinned toolbar items (nil and empty slots are skipped).
func (e *ToolbarElement) Child(children ...core.Element) *ToolbarElement {
	if e == nil {
		return nil
	}
	for _, ch := range children {
		resolved, ok := core.SingleSlot(ch)
		if !ok {
			continue
		}
		e.entries = append(e.entries, toolbarEntry{
			kind:   toolbarEntryItem,
			child:  resolved,
			pinned: true,
		})
	}
	return e
}

// Item appends a configured ToolbarItemElement, ToolbarSeparator, or ToolbarSpacer.
func (e *ToolbarElement) Item(item *ToolbarItemElement) *ToolbarElement {
	if e == nil {
		return nil
	}
	if snap, ok := snapshotToolbarEntry(item); ok {
		e.entries = append(e.entries, snap)
	}
	return e
}

// Items appends multiple configured ToolbarItemElement entries in order.
func (e *ToolbarElement) Items(items ...*ToolbarItemElement) *ToolbarElement {
	if e == nil {
		return nil
	}
	for _, item := range items {
		e.Item(item)
	}
	return e
}

// Separator appends a collapsible toolbar separator slot.
func (e *ToolbarElement) Separator() *ToolbarElement {
	if e == nil {
		return nil
	}
	e.entries = append(e.entries, toolbarEntry{kind: toolbarEntrySeparator})
	return e
}

// Spacer appends a collapsible flexible spacer slot.
func (e *ToolbarElement) Spacer() *ToolbarElement {
	if e == nil {
		return nil
	}
	e.entries = append(e.entries, toolbarEntry{kind: toolbarEntrySpacer})
	return e
}

// OverflowMode selects whether overflowing items collapse into the trailing menu.
func (e *ToolbarElement) OverflowMode(mode ToolbarOverflowMode) *ToolbarElement {
	if e == nil {
		return nil
	}
	e.overflowMode = mode
	return e
}

// OverflowItems appends secondary MenuItem entries placed at the end of the
// trailing overflow menu. Supplying static overflow items keeps the overflow
// trigger visible even when all primary items fit.
func (e *ToolbarElement) OverflowItems(items ...MenuItem) *ToolbarElement {
	if e == nil {
		return nil
	}
	e.overflowItems = append(e.overflowItems, cloneMenuItems(items)...)
	return e
}

// Style appends custom styles onto the toolbar root.
func (e *ToolbarElement) Style(styles ...core.Style) *ToolbarElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the toolbar root.
func (e *ToolbarElement) Paint(b core.PaintBindings) *ToolbarElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the toolbar root node.
func (e *ToolbarElement) Ref(r *core.Ref) *ToolbarElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the toolbar and its overflow menu as privacy-sensitive.
func (e *ToolbarElement) Private() *ToolbarElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the toolbar root.
func (e *ToolbarElement) ID(id string) *ToolbarElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the shell.
func (e *ToolbarElement) ScopeID(scope string) *ToolbarElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the shell.
func (e *ToolbarElement) Key(key string) *ToolbarElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the shell.
func (e *ToolbarElement) GlobalKey(key core.GlobalKey) *ToolbarElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

type toolbarComp struct {
	props   core.ReadSource[toolbarProps]
	ovState *core.OverflowState
	mc      *menuController
	moreRef *core.Ref
}

func newToolbarComp(ic *core.InitContext, props core.ReadSource[toolbarProps]) *toolbarComp {
	c := &toolbarComp{
		props:   props,
		ovState: core.NewOverflowState(),
		mc:      newMenuController(),
		moreRef: core.NewRef(),
	}
	core.Effect(ic, func(ecx *core.Cx) func() {
		_ = c.mc.rev.Get(ecx)
		p := c.props.Get(ecx)
		_ = c.ovState.Collapsed(ecx)
		hasStaticOverflow := hasUsableMenuItems(p.overflowItems)
		hasTrigger := p.overflowMode == ToolbarOverflowMenu || hasStaticOverflow
		if p.disabled || !hasTrigger {
			c.mc.syncItems(nil)
			c.mc.closeAll()
			return nil
		}
		items, ok := usableMenuItems(c.buildOverflowItems(ecx, &p))
		if !ok {
			c.mc.syncItems(nil)
			c.mc.closeAll()
			return nil
		}
		c.mc.syncItems(items)
		return nil
	})
	core.Effect(ic, func(*core.Cx) func() {
		return c.mc.dispose
	})
	return c
}

func (c *toolbarComp) buildOverflowItems(rc core.ReadContext, p *toolbarProps) []MenuItem {
	var collapsed []int
	if p.overflowMode == ToolbarOverflowMenu {
		collapsed = c.ovState.Collapsed(rc)
	}
	raw := buildToolbarOverflowItems(p.entries, collapsed, p.overflowItems, p.disabled)
	return normalizeMenuItems(raw)
}

func (c *toolbarComp) buildRowItems(p *toolbarProps) []core.OverflowItemSpec {
	items := make([]core.OverflowItemSpec, 0, len(p.entries))
	sepStyle := toolbarSepHorizStyle
	if p.vertical {
		sepStyle = toolbarSepVertStyle
	}
	for _, entry := range p.entries {
		switch entry.kind {
		case toolbarEntrySeparator:
			items = append(items, core.OverflowItemSpec{
				Kind:  core.OverflowItemSeparator,
				Child: core.WithSemantics(hiddenSem, core.Div().Style(sepStyle)),
			})
		case toolbarEntrySpacer:
			items = append(items, core.OverflowItemSpec{
				Kind:  core.OverflowItemSpacer,
				Child: core.Div().Style(spacerStyle),
			})
		default:
			pinned := entry.pinned || p.overflowMode == ToolbarOverflowNone || len(entry.overflow) == 0
			items = append(items, core.OverflowItemSpec{
				Kind:     core.OverflowItemNormal,
				Priority: int(entry.priority),
				Pinned:   pinned,
				Child:    entry.child,
			})
		}
	}
	return items
}

func (c *toolbarComp) buildOverflowTrigger(
	m controlMetrics,
	p *toolbarProps,
	moreLabel string,
	isOpen bool,
	menuItems []MenuItem,
	validLevels int,
) core.Element {
	// Keep the trigger square and fixed along the main axis so overflow updates
	// never resize the trigger and perturb the next frame's partition.
	trigSB := core.NewStyle().
		Row().AlignItems(core.Center).JustifyContent(core.Center).
		Width(m.minHeight).Height(m.minHeight).MinWidth(m.minHeight).MinHeight(m.minHeight).
		Radius(m.radius).TextColor(core.ColorText).Shrink(0)
	if p.disabled {
		trigSB.Opacity(0.5).Cursor(core.CursorDefault)
	} else {
		trigSB.Cursor(core.CursorPointer).
			HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
			ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
			FocusFunc(func(s *core.StyleBuilder) { s.Border(1, core.ColorFocus) })
	}
	emitIDs := p.common.ident.id != ""
	more := core.Div(overflowMoreCanvas(16, p.vertical)).
		Ref(c.moreRef).
		Disabled(p.disabled).
		Focusable(!p.disabled).
		Style(trigSB.Build())
	if emitIDs {
		more.ID("overflow")
	}
	if !p.disabled {
		more.OnClick(func(*core.Cx) {
			if c.mc.open {
				c.mc.closeAll()
				return
			}
			if len(menuItems) == 0 {
				return
			}
			c.mc.openRoot(menuTriggerAnchor, core.Point{}, core.Rect{}, 0, false, menuItems, -1)
		})
		more.OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
			if isRepeatActivationKey(ev) {
				return true
			}
			if c.mc.open || ev.Modifiers != core.ModifierNone || len(menuItems) == 0 {
				return false
			}
			switch ev.Key {
			case core.KeyEnter, core.KeySpace:
				openMenuByKey(c.mc, menuItems, false)
				return true
			case core.KeyDown:
				if p.vertical {
					return false
				}
				openMenuByKey(c.mc, menuItems, false)
				return true
			case core.KeyUp:
				if p.vertical {
					return false
				}
				openMenuByKey(c.mc, menuItems, true)
				return true
			default:
				return false
			}
		})
	}
	if isOpen {
		placement := core.OverlayBelow
		if p.vertical {
			placement = core.OverlayBeside
		}
		opts := menuRenderOpts{
			emitIDs:   emitIDs,
			scopeID:   "overflow",
			menuLabel: moreLabel,
			private:   p.common.ident.private,
			placement: placement,
		}
		more.Child(renderRootMenuOverlay(c.mc, menuItems, c.moreRef, false, validLevels, opts))
	}
	sem := core.NewSemantics().
		Role(core.RoleButton).
		Label(moreLabel).
		HasPopup(core.PopupMenu).
		Expanded(isOpen).
		Build()
	el := core.WithSemantics(sem, more)
	if emitIDs {
		return core.WithScopeID(p.common.ident.id, el)
	}
	return el
}

func (c *toolbarComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	_ = c.mc.rev.Get(cx)

	th := cx.Theme()
	m := resolveControlMetrics(th, cx.ControlSize(), cx.TextScale())
	moreLabel := readStrings(cx).moreOptions

	hasStaticOverflow := hasUsableMenuItems(p.overflowItems)
	hasTrigger := p.overflowMode == ToolbarOverflowMenu || hasStaticOverflow
	var menuItems []MenuItem
	var usable bool
	if hasTrigger && !p.disabled {
		menuItems, usable = usableMenuItems(c.buildOverflowItems(cx, &p))
	}
	isOpen := c.mc.open && !p.disabled && hasTrigger && usable
	validLevels := 0
	if isOpen {
		validLevels = c.mc.validLevelCount(menuItems)
	}

	var trigger core.Element
	if hasTrigger {
		trigger = c.buildOverflowTrigger(m, &p, moreLabel, isOpen, menuItems, validLevels)
	}
	row := core.OverflowRow(core.OverflowRowSpec{
		Items:              c.buildRowItems(&p),
		OverflowTrigger:    trigger,
		State:              c.ovState,
		AlwaysShowOverflow: hasStaticOverflow,
	}).Disabled(p.disabled)

	defSB := core.NewStyle().AlignItems(core.Center).Gap(4).TextColor(core.ColorText)
	rovingOrient := core.RovingHorizontal
	semOrient := core.OrientationHorizontal
	if p.vertical {
		defSB.Column()
		rovingOrient = core.RovingVertical
		semOrient = core.OrientationVertical
	} else {
		defSB.Row()
	}
	row.Style(defSB.Build())
	if len(p.common.styles) > 0 {
		row.Style(p.common.styles...)
	}
	if p.common.hasPaint {
		row.Paint(p.common.paint)
	}
	if p.common.ident.id != "" {
		row.ID(p.common.ident.id)
	}
	if p.common.ident.private {
		row.Private()
	}
	if p.common.ident.ref != nil {
		row.Ref(p.common.ident.ref)
	}

	sem := core.NewSemantics().Role(core.RoleToolbar).Orientation(semOrient)
	if p.hasLabel {
		sem.Label(p.label)
	}
	return core.RovingGroup(core.RovingOptions{
		Orientation: rovingOrient,
		Boundary:    core.RovingWrap,
		HomeEnd:     core.RovingHomeEndEnabled,
	}, core.WithSemantics(sem.Build(), row))
}

// Element freezes the Toolbar builder into a stateful core.Element.
func (e *ToolbarElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := toolbarProps{
		common:        e.common.freeze(),
		entries:       slices.Clone(e.entries),
		vertical:      e.vertical,
		disabled:      e.disabled,
		label:         e.label,
		hasLabel:      e.hasLabel,
		overflowMode:  e.overflowMode,
		overflowItems: cloneMenuItems(e.overflowItems),
	}
	return applyMountedIdentity(core.MountWith(p, newToolbarComp), p.common.ident)
}

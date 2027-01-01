package core

type divFlag uint8

const (
	divFlagInteractionScope   divFlag = 1 << iota // bit 0 -> flagInteractionScope (bit 23)
	divFlagInheritInteraction                     // bit 1 -> flagInheritInteraction (bit 24)
	divFlagBlockActivation                        // bit 2 -> flagBlockActivation (bit 25)
	divFlagExcludeFocus                           // bit 3 -> flagOwnFocusExcluded (bit 26)
)

// DivElement describes a flex or grid container node produced by Div, Row, Column, or Grid.
type DivElement struct {
	children  []Element
	style     styleChain
	paint     *PaintBindings
	ref       *Ref
	id        string
	scopeID   string
	key       string
	hasKey    bool
	globalKey GlobalKey
	private   bool
	disabled  bool
	focusable bool
	flags     divFlag
	interact  *divInteract
}

func (*DivElement) isElement() {}

func (d *DivElement) isNilElem() bool { return d == nil }

// Div constructs a container element preserving all logical child slots including nil entries.
func Div(children ...Element) *DivElement {
	return &DivElement{children: children}
}

// Row constructs a horizontal flex container centered on the cross axis.
func Row(children ...Element) *DivElement {
	return &DivElement{
		children: children,
		style:    styleChain{s0: rowSpec},
	}
}

// Column constructs a vertical flex container stretched on the cross axis.
func Column(children ...Element) *DivElement {
	return &DivElement{
		children: children,
		style:    styleChain{s0: colSpec},
	}
}

// Grid constructs a CSS Grid container element.
func Grid(children ...Element) *DivElement {
	return &DivElement{
		children: children,
		style:    styleChain{s0: gridSpec},
	}
}

// Style appends immutable styles left-to-right onto d, skipping zero styles.
func (d *DivElement) Style(styles ...Style) *DivElement {
	if d == nil {
		return nil
	}
	for _, s := range styles {
		d.style.appendStyle(s)
	}
	return d
}

// Paint attaches dynamic paint-only bindings; an empty PaintBindings clears them.
func (d *DivElement) Paint(b PaintBindings) *DivElement {
	if d == nil {
		return nil
	}
	if b.isEmpty() {
		d.paint = nil
		return d
	}
	cp := b
	d.paint = &cp
	return d
}

// Ref binds r to the reconciled NodeID of this container.
func (d *DivElement) Ref(r *Ref) *DivElement {
	if d == nil {
		return nil
	}
	d.ref = r
	return d
}

// Private marks this container and its descendants as privacy-sensitive.
func (d *DivElement) Private() *DivElement {
	if d == nil {
		return nil
	}
	d.private = true
	return d
}

// Disabled sets whether this container and its descendants are explicitly disabled.
func (d *DivElement) Disabled(disabled bool) *DivElement {
	if d == nil {
		return nil
	}
	d.disabled = disabled
	return d
}

// Focusable sets whether this container opts into keyboard focus.
func (d *DivElement) Focusable(v bool) *DivElement {
	if d == nil {
		return nil
	}
	d.focusable = v
	return d
}

func (d *DivElement) setDivFlag(bit divFlag, v bool) *DivElement {
	if d == nil {
		return nil
	}
	if v {
		d.flags |= bit
	} else {
		d.flags &^= bit
	}
	return d
}

// InteractionScope publishes this container's effective interaction flags
// (hover/focus/active/dragging) to descendants opting in via InheritInteractionState.
func (d *DivElement) InteractionScope(v bool) *DivElement {
	return d.setDivFlag(divFlagInteractionScope, v)
}

// InheritInteractionState merges the enclosing InteractionScope's effective
// interaction flags into this container's dynamic state style resolution.
func (d *DivElement) InheritInteractionState(v bool) *DivElement {
	return d.setDivFlag(divFlagInheritInteraction, v)
}

// BlockActivation stops click, keyboard L2, and semantic activate/toggle
// triggers on this container without blocking focus, hover, or context menus.
func (d *DivElement) BlockActivation(v bool) *DivElement {
	return d.setDivFlag(divFlagBlockActivation, v)
}

// ExcludeFocus excludes this container and its descendants (except modal
// overlays) from keyboard focus traversal, programmatic focus, and semActFocus.
func (d *DivElement) ExcludeFocus(v bool) *DivElement {
	return d.setDivFlag(divFlagExcludeFocus, v)
}

// FocusDelegate forwards focus requests for this container to target when the
// container itself cannot receive focus. target must be bound to a strict
// descendant in the same overlay layer. Programmatic focus, overlay focus
// restoration, and agent focus keep the current focus when delegation fails.
// When a delegate target is missing or unmounted, the framework does not retain
// its historical roving-group ownership. Components unmounting a delegate target
// should update FocusDelegate to a target that remains mounted in the same frame.
// A failed delegate on a primary pointer press continues searching outward and
// falls back to default blur semantics. Delegation applies to primary pointer
// presses on non-focusable content and does not add a Tab stop. Passing nil
// clears the delegate.
func (d *DivElement) FocusDelegate(target *Ref) *DivElement {
	if d == nil {
		return nil
	}
	if target == nil && d.interact == nil {
		return d
	}
	d.ensureInteract().focusDelegate = target
	if target == nil {
		d.pruneInteract()
	}
	return d
}

func (d *DivElement) ensureInteract() *divInteract {
	if d.interact == nil {
		d.interact = &divInteract{}
	}
	return d.interact
}

func (d *DivElement) pruneInteract() {
	if d.interact.isEmpty() {
		d.interact = nil
	}
}

// OnClick sets the primary click callback for this container; passing nil clears it.
func (d *DivElement) OnClick(fn func(cx *Cx)) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil && d.interact == nil {
		return d
	}
	d.ensureInteract().onClick = fn
	if fn == nil {
		d.pruneInteract()
	}
	return d
}

// OnDoubleClick sets the primary double-click callback for this container; passing nil clears it.
func (d *DivElement) OnDoubleClick(fn func(cx *Cx)) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil && d.interact == nil {
		return d
	}
	d.ensureInteract().onDoubleClick = fn
	if fn == nil {
		d.pruneInteract()
	}
	return d
}

// OnPointer sets the pointer event callback for this container; passing nil clears it.
func (d *DivElement) OnPointer(fn PointerHandler) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil && d.interact == nil {
		return d
	}
	d.ensureInteract().onPointer = fn
	if fn == nil {
		d.pruneInteract()
	}
	return d
}

// OnDrag sets the semantic drag callback for this container; passing nil clears it.
func (d *DivElement) OnDrag(fn DragHandler) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil && d.interact == nil {
		return d
	}
	d.ensureInteract().onDrag = fn
	if fn == nil {
		d.pruneInteract()
	}
	return d
}

// OnContextMenu sets the context-menu callback for this container; passing nil clears it.
func (d *DivElement) OnContextMenu(fn ContextMenuHandler) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil && d.interact == nil {
		return d
	}
	d.ensureInteract().onContextMenu = fn
	if fn == nil {
		d.pruneInteract()
	}
	return d
}

// OnKeyDown sets the key-down callback for this container; passing nil clears it.
func (d *DivElement) OnKeyDown(fn KeyHandler) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil && d.interact == nil {
		return d
	}
	d.ensureInteract().onKeyDown = fn
	if fn == nil {
		d.pruneInteract()
	}
	return d
}

// OnFocus sets the focus-gained callback for this container; passing nil clears it.
func (d *DivElement) OnFocus(fn func(cx *Cx)) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil && d.interact == nil {
		return d
	}
	d.ensureInteract().onFocus = fn
	if fn == nil {
		d.pruneInteract()
	}
	return d
}

// OnBlur sets the focus-lost callback for this container; passing nil clears it.
// Disabling or unmounting the node while focused suppresses OnBlur.
func (d *DivElement) OnBlur(fn func(cx *Cx)) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil && d.interact == nil {
		return d
	}
	d.ensureInteract().onBlur = fn
	if fn == nil {
		d.pruneInteract()
	}
	return d
}

// OnTextInput sets the committed text input callback for this container; passing nil clears it.
func (d *DivElement) OnTextInput(fn func(cx *Cx, text string)) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil && d.interact == nil {
		return d
	}
	d.ensureInteract().onTextInput = fn
	if fn == nil {
		d.pruneInteract()
	}
	return d
}

// OnPaste sets the paste event callback for this container; passing nil clears it.
func (d *DivElement) OnPaste(fn func(cx *Cx, ev PasteEvent) bool) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil && d.interact == nil {
		return d
	}
	d.ensureInteract().onPaste = fn
	if fn == nil {
		d.pruneInteract()
	}
	return d
}

// OnWheel sets the wheel event callback for this container; passing nil clears it.
func (d *DivElement) OnWheel(fn WheelHandler) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil && d.interact == nil {
		return d
	}
	d.ensureInteract().onWheel = fn
	if fn == nil {
		d.pruneInteract()
	}
	return d
}

func (d *DivElement) ensureExtDnd() *externalDnDSpec {
	di := d.ensureInteract()
	if di.extDnd == nil {
		di.extDnd = &externalDnDSpec{}
	}
	return di.extDnd
}

func (d *DivElement) pruneExtDnd() {
	if d.interact != nil && d.interact.extDnd != nil && d.interact.extDnd.isEmpty() {
		d.interact.extDnd = nil
	}
	d.pruneInteract()
}

// OnExternalDrop registers an inbound external drop handler for the accepted formats.
// Returning true transfers ownership of e.Data.Files to the caller; returning false
// or panicking closes e.Data.Files and reports DropNone back to the host OS.
// Passing nil clears the handler and accepted formats.
func (d *DivElement) OnExternalDrop(accept DataFormat, fn func(cx *Cx, e ExternalDropEvent) bool) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil {
		if d.interact != nil && d.interact.extDnd != nil {
			d.interact.extDnd.accept = 0
			d.interact.extDnd.onDrop = nil
			d.pruneExtDnd()
		}
		return d
	}
	ext := d.ensureExtDnd()
	ext.accept = accept
	ext.onDrop = fn
	return d
}

// OnExternalDragOver registers an inbound external hover negotiation and Leave callback.
// Passing nil clears the callback.
func (d *DivElement) OnExternalDragOver(fn func(cx *Cx, e ExternalDropEvent) DropOperation) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil {
		if d.interact != nil && d.interact.extDnd != nil {
			d.interact.extDnd.onDragOver = nil
			d.pruneExtDnd()
		}
		return d
	}
	d.ensureExtDnd().onDragOver = fn
	return d
}

// ExternalDraggable marks this container as an outbound OS drag source.
// Returned DataPackage files are Framework-Owned until the OS drag session finishes
// (or App closes), then closed before onEnd runs. Passing nil provider clears both
// provider and onEnd. Cannot be combined with OnDrag on the same node.
func (d *DivElement) ExternalDraggable(
	provider func(cx *Cx) (DataPackage, DropOperation),
	onEnd func(cx *Cx, chosen DropOperation),
) *DivElement {
	if d == nil {
		return nil
	}
	if provider == nil {
		if d.interact != nil && d.interact.extDnd != nil {
			d.interact.extDnd.dragProvider = nil
			d.interact.extDnd.dragOnEnd = nil
			d.pruneExtDnd()
		}
		return d
	}
	ext := d.ensureExtDnd()
	ext.dragProvider = provider
	ext.dragOnEnd = onEnd
	return d
}

func (d *DivElement) ensureScrollConfig() *divScrollConfig {
	di := d.ensureInteract()
	if di.scroll == nil {
		di.scroll = &divScrollConfig{}
	}
	return di.scroll
}

func (d *DivElement) pruneScrollConfig() {
	if d.interact == nil {
		return
	}
	if d.interact.scroll.isEmpty() {
		d.interact.scroll = nil
	}
	d.pruneInteract()
}

// ScrollController binds c 1:1 to this container; passing nil clears it.
func (d *DivElement) ScrollController(c *ScrollController) *DivElement {
	if d == nil {
		return nil
	}
	if c == nil && (d.interact == nil || d.interact.scroll == nil) {
		return d
	}
	d.ensureScrollConfig().controller = c
	if c == nil {
		d.pruneScrollConfig()
	}
	return d
}

// OnScroll sets the scroll observation callback for this container; passing nil clears it.
func (d *DivElement) OnScroll(fn func(cx *Cx, info ScrollInfo)) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil && (d.interact == nil || d.interact.scroll == nil) {
		return d
	}
	d.ensureScrollConfig().onScroll = fn
	if fn == nil {
		d.pruneScrollConfig()
	}
	return d
}

// StickToBottom enables automatic bottom-anchoring when content grows while already at the bottom.
func (d *DivElement) StickToBottom(v bool) *DivElement {
	if d == nil {
		return nil
	}
	if !v && (d.interact == nil || d.interact.scroll == nil) {
		return d
	}
	d.ensureScrollConfig().stickToBottom = v
	if !v {
		d.pruneScrollConfig()
	}
	return d
}

// ScrollChain sets the scroll chaining behavior at this container's boundaries.
func (d *DivElement) ScrollChain(behavior ScrollChainBehavior) *DivElement {
	if d == nil {
		return nil
	}
	sc := d.ensureScrollConfig()
	sc.chain = behavior
	sc.hasScrollChain = true
	return d
}

func (d *DivElement) ensureObserverConfig() *divObserverConfig {
	di := d.ensureInteract()
	if di.observer == nil {
		di.observer = &divObserverConfig{}
	}
	return di.observer
}

func (d *DivElement) pruneObserverConfig() {
	if d.interact == nil {
		return
	}
	if d.interact.observer.isEmpty() {
		d.interact.observer = nil
	}
	d.pruneInteract()
}

// OnSizeChange registers a post-commit border-box size observer on d (no .ID required).
// Passing fn == nil clears the size observer without affecting OnVisibilityChange.
//
// The *Cx passed to fn is valid only during that callback invocation and must
// not be retained or reused after fn returns.
func (d *DivElement) OnSizeChange(fn func(cx *Cx, size Size)) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil && (d.interact == nil || d.interact.observer == nil) {
		return d
	}
	d.ensureObserverConfig().onSizeChange = fn
	if fn == nil {
		d.pruneObserverConfig()
	}
	return d
}

// OnVisibilityChange registers a post-commit viewport visibility observer on d.
// Passing fn == nil clears the visibility observer, ignores opts (no allocation,
// no ErrInvalidInput), and does not affect OnSizeChange.
//
// The *Cx passed to fn is valid only during that callback invocation and must
// not be retained or reused after fn returns.
func (d *DivElement) OnVisibilityChange(opts VisibilityOptions, fn func(cx *Cx, info VisibilityInfo)) *DivElement {
	if d == nil {
		return nil
	}
	if fn == nil {
		if d.interact == nil || d.interact.observer == nil {
			return d
		}
		d.interact.observer.onVisibility = nil
		d.interact.observer.visOpts = VisibilityOptions{}
		d.pruneObserverConfig()
		return d
	}
	oc := d.ensureObserverConfig()
	oc.onVisibility = fn
	oc.visOpts = opts
	return d
}

// On appends a valid action handler to this container in declaration order.
// When multiple handlers are attached for the same Action on one container,
// the later declaration wins (matching OnClick, OnKeyDown, Style, and App.On).
// Invalid handlers are ignored without allocating interaction storage.
func (d *DivElement) On(h ActionHandler) *DivElement {
	if d == nil || !h.valid() {
		return d
	}
	di := d.ensureInteract()
	di.actionHandlers = append(di.actionHandlers, h)
	return d
}

// Action attaches a single trigger ActionCall to this container; passing nil or
// an unnamed ActionCall clears it.
func (d *DivElement) Action(call ActionCall) *DivElement {
	if d == nil {
		return nil
	}
	if isEmptyActionCall(call) {
		if d.interact != nil {
			d.interact.actionCall = nil
			d.pruneInteract()
		}
		return d
	}
	d.ensureInteract().actionCall = call
	return d
}

// ID sets the explicit external node ID of this container.
func (d *DivElement) ID(id string) *DivElement {
	if d == nil {
		return nil
	}
	d.id = id
	return d
}

// ScopeID establishes a descendant semantic path namespace on this container.
func (d *DivElement) ScopeID(scope string) *DivElement {
	if d == nil {
		return nil
	}
	d.scopeID = scope
	return d
}

// Key sets the explicit reconciliation key (allowing '/') of this container.
func (d *DivElement) Key(key string) *DivElement {
	if d == nil {
		return nil
	}
	d.key = key
	d.hasKey = true
	return d
}

// GlobalKey sets the cross-parent migration key of this container.
func (d *DivElement) GlobalKey(key GlobalKey) *DivElement {
	if d == nil {
		return nil
	}
	d.globalKey = key
	return d
}

// Child appends el to d while preserving nil and emptySlotSingleton logical slots.
func (d *DivElement) Child(el Element) *DivElement {
	if d == nil {
		return nil
	}
	d.children = append(d.children, el)
	return d
}

// Children appends children to d while preserving nil and emptySlotSingleton logical slots.
func (d *DivElement) Children(children ...Element) *DivElement {
	if d == nil {
		return nil
	}
	d.children = append(d.children, children...)
	return d
}

var (
	_ Element      = (*DivElement)(nil)
	_ nilCheckable = (*DivElement)(nil)
)

// DeclareAction registers desc in the window/App action catalog while this
// container is mounted and visible, without wiring click, keyboard, modal,
// press, or semantic activate capabilities. Passing nil or an unnamed
// descriptor clears any earlier DeclareAction on this builder.
func (d *DivElement) DeclareAction(desc ActionDescriptor) *DivElement {
	if d == nil {
		return nil
	}
	meta := actionDescriptorMeta(desc)
	if meta == nil {
		if d.interact != nil {
			d.interact.declaredAction = nil
			d.pruneInteract()
		}
		return d
	}
	d.ensureInteract().declaredAction = meta
	return d
}

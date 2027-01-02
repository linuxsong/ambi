package core

// Modifiers encodes keyboard modifier keys held during an input event.
type Modifiers uint8

// Explicit bit values (avoid mixing non-iota and iota in one const block per golangci-lint iotamixing).
const (
	ModifierNone    Modifiers = 0
	ModifierShift   Modifiers = 1 << 0 // 1
	ModifierControl Modifiers = 1 << 1 // 2
	ModifierAlt     Modifiers = 1 << 2 // 4
	ModifierCommand Modifiers = 1 << 3 // 8
)

// Contains reports whether m contains every modifier bit in mask (m&mask == mask).
// Contains(ModifierNone) is always true; use == for exact modifier matching.
func (m Modifiers) Contains(mask Modifiers) bool { return m&mask == mask }

// Shift reports whether the Shift modifier is active.
func (m Modifiers) Shift() bool { return m&ModifierShift != 0 }

// Control reports whether the Control modifier is active.
func (m Modifiers) Control() bool { return m&ModifierControl != 0 }

// Alt reports whether the Alt/Option modifier is active.
func (m Modifiers) Alt() bool { return m&ModifierAlt != 0 }

// Command reports whether the Command/Meta/Super modifier is active.
func (m Modifiers) Command() bool { return m&ModifierCommand != 0 }

const modifierKnownMask = ModifierShift | ModifierControl | ModifierAlt | ModifierCommand

// CaptureHandle identifies an explicit pointer capture held by a target node
// within a specific window (32 B, ptrdata == 0).
type CaptureHandle struct {
	winID     uint64
	pointerID PointerID
	target    NodeID
	gen       uint64
}

// Valid reports whether h carries a non-zero window ID, target NodeID, and
// generation. MousePointerID (0) is a valid pointer ID.
func (h CaptureHandle) Valid() bool {
	return h.winID != 0 && h.target.Valid() && h.gen != 0
}

// PointerID uniquely identifies an active pointer stream within a window.
type PointerID int

// MousePointerID identifies the primary mouse pointer stream.
const MousePointerID PointerID = 0

// PointerPhase identifies the lifecycle phase of a PointerEvent.
type PointerPhase uint8

const (
	// PointerMove reports pointer movement.
	PointerMove PointerPhase = iota + 1
	// PointerDown reports a pointer button or contact press.
	PointerDown
	// PointerUp reports a pointer button or contact release.
	PointerUp
	// PointerEnter reports pointer entry into a node's bounds.
	PointerEnter
	// PointerLeave reports pointer exit from a node's bounds.
	PointerLeave
	// PointerCancel reports cancellation of an active pointer stream.
	PointerCancel
)

// PointerType identifies the physical input device kind for a pointer stream.
type PointerType uint8

const (
	// PointerMouse represents a mouse or trackpad pointer.
	PointerMouse PointerType = iota
	// PointerTouch represents a direct touch contact.
	PointerTouch
	// PointerPen represents a stylus or pen input device.
	PointerPen
)

// PointerButton identifies a single pointer button.
type PointerButton uint8

const (
	// PointerButtonNone represents no specific button.
	PointerButtonNone PointerButton = iota
	// PointerButtonPrimary represents the primary (typically left) button.
	PointerButtonPrimary
	// PointerButtonSecondary represents the secondary (typically right) button.
	PointerButtonSecondary
	// PointerButtonMiddle represents the middle or wheel button.
	PointerButtonMiddle
	// PointerButtonBack represents the back navigation button.
	PointerButtonBack
	// PointerButtonForward represents the forward navigation button.
	PointerButtonForward
)

// Mask returns the single-button bitmask for b, or (PointerButtonsNone, false) for
// PointerButtonNone and any out-of-range button value.
func (b PointerButton) Mask() (PointerButtons, bool) {
	switch b {
	case PointerButtonPrimary:
		return PointerButtonsPrimary, true
	case PointerButtonSecondary:
		return PointerButtonsSecondary, true
	case PointerButtonMiddle:
		return PointerButtonsMiddle, true
	case PointerButtonBack:
		return PointerButtonsBack, true
	case PointerButtonForward:
		return PointerButtonsForward, true
	default:
		return PointerButtonsNone, false
	}
}

// PointerButtons encodes the bitmask of currently pressed pointer buttons.
type PointerButtons uint8

const (
	// PointerButtonsNone indicates no pointer buttons are pressed.
	PointerButtonsNone PointerButtons = 0
	// PointerButtonsPrimary indicates the primary button is pressed.
	PointerButtonsPrimary PointerButtons = 1 << (PointerButtonPrimary - 1)
	// PointerButtonsSecondary indicates the secondary button is pressed.
	PointerButtonsSecondary PointerButtons = 1 << (PointerButtonSecondary - 1)
	// PointerButtonsMiddle indicates the middle button is pressed.
	PointerButtonsMiddle PointerButtons = 1 << (PointerButtonMiddle - 1)
	// PointerButtonsBack indicates the back button is pressed.
	PointerButtonsBack PointerButtons = 1 << (PointerButtonBack - 1)
	// PointerButtonsForward indicates the forward button is pressed.
	PointerButtonsForward PointerButtons = 1 << (PointerButtonForward - 1)
)

// Has reports whether m includes b. Always returns false for PointerButtonNone or
// out-of-range values.
func (m PointerButtons) Has(b PointerButton) bool {
	mask, ok := b.Mask()
	return ok && m&mask != 0
}

// PointerEvent carries unified mouse, touch, and pen input in logical pixels (88 B, ptrdata == 0).
type PointerEvent struct {
	Phase         PointerPhase
	Type          PointerType
	Primary       bool
	Button        PointerButton
	Buttons       PointerButtons
	Eraser        bool
	Modifiers     Modifiers
	PointerID     PointerID
	Clicks        int
	Target        NodeID
	Position      Point
	LocalPosition Point
	Delta         Point
	TargetSize    Size
	Pressure      float32
	TiltX         float32
	TiltY         float32
	Twist         float32
	ContactSize   Size
}

// PointerHandler handles a PointerEvent and returns true to stop propagation.
type PointerHandler func(cx *Cx, ev PointerEvent) bool

// DragPhase identifies the lifecycle phase of a DragEvent.
type DragPhase uint8

const (
	// DragStart fires once movement crosses the drag threshold.
	DragStart DragPhase = iota + 1
	// DragMove reports updates during an active semantic drag.
	DragMove
	// DragEnd reports normal completion of an active semantic drag.
	DragEnd
	// DragCancel reports interruption of an active semantic drag.
	DragCancel
)

// DragEvent carries threshold-confirmed semantic drag updates (80 B, ptrdata == 0).
type DragEvent struct {
	Phase         DragPhase
	PointerType   PointerType
	Modifiers     Modifiers
	PointerID     PointerID
	Target        NodeID
	Position      Point
	LocalPosition Point
	Start         Point
	LocalStart    Point
	Delta         Point
	Translation   Point
	TargetSize    Size
}

// DragHandler receives semantic drag lifecycle events.
type DragHandler func(cx *Cx, ev DragEvent)

// ContextMenuSource identifies what triggered a context-menu request.
type ContextMenuSource uint8

const (
	// ContextMenuPointer indicates a pointer trigger (such as right click).
	ContextMenuPointer ContextMenuSource = iota + 1
	// ContextMenuKeyboard indicates a keyboard trigger (such as Shift+F10 or Menu key).
	ContextMenuKeyboard
	// ContextMenuSemantic indicates an accessibility or automation trigger.
	ContextMenuSemantic
)

// ContextMenuEvent carries semantic context-menu trigger source and anchor geometry (48 B, ptrdata == 0).
type ContextMenuEvent struct {
	Source        ContextMenuSource
	Modifiers     Modifiers
	AnchorNode    NodeID
	AnchorRect    Rect
	Position      Point
	LocalPosition Point
}

// ContextMenuHandler handles a ContextMenuEvent and returns true to stop propagation.
type ContextMenuHandler func(cx *Cx, ev ContextMenuEvent) bool

type externalDnDSpec struct {
	accept           DataFormat
	onDrop           func(cx *Cx, e ExternalDropEvent) bool
	onDragOver       func(cx *Cx, e ExternalDropEvent) DropOperation
	dragProvider     func(cx *Cx) (DataPackage, DropOperation)
	dragOnEnd        func(cx *Cx, chosen DropOperation)
	conflictReported bool
}

func (s *externalDnDSpec) isEmpty() bool {
	return s == nil || (s.onDrop == nil && s.onDragOver == nil && s.dragProvider == nil)
}

// divInteract stores optional interaction callbacks behind a single cold pointer
// on DivElement so static layout containers pay zero extra per-callback slots.
type divInteract struct {
	onClick        func(cx *Cx)
	onDoubleClick  func(cx *Cx)
	onPointer      PointerHandler
	onDrag         DragHandler
	onContextMenu  ContextMenuHandler
	onKeyDown      KeyHandler
	onWheel        WheelHandler
	onFocus        func(cx *Cx)
	onBlur         func(cx *Cx)
	focusDelegate  *Ref
	onTextInput    func(cx *Cx, text string)
	onPaste        func(cx *Cx, ev PasteEvent) bool
	actionHandlers []ActionHandler
	actionCall     ActionCall
	declaredAction *actionMeta
	scroll         *divScrollConfig
	observer       *divObserverConfig
	extDnd         *externalDnDSpec
}

func (di *divInteract) hasInteractCallbacks() bool {
	return di != nil &&
		(di.onClick != nil ||
			di.onDoubleClick != nil ||
			di.onPointer != nil ||
			di.onDrag != nil ||
			di.onContextMenu != nil ||
			di.onKeyDown != nil ||
			di.onWheel != nil ||
			di.onFocus != nil ||
			di.onBlur != nil ||
			di.focusDelegate != nil ||
			di.onTextInput != nil ||
			di.onPaste != nil ||
			len(di.actionHandlers) > 0 ||
			!isEmptyActionCall(di.actionCall) ||
			di.declaredAction != nil ||
			(di.extDnd != nil && !di.extDnd.isEmpty()))
}

func (di *divInteract) hasScrollConfig() bool {
	return di != nil && !di.scroll.isEmpty()
}

func (di *divInteract) hasObserverConfig() bool {
	return di != nil && !di.observer.isEmpty()
}

func (di *divInteract) isEmpty() bool {
	return !di.hasInteractCallbacks() && !di.hasScrollConfig() && !di.hasObserverConfig()
}

// interactCold holds reconciled node interaction callbacks and enclosing
// transparent wrapper chains stored outer-to-inner for innermost-first dispatch.
type interactCold struct {
	onClick            func(cx *Cx)
	onDoubleClick      func(cx *Cx)
	onPointer          PointerHandler
	onDrag             DragHandler
	onContextMenu      ContextMenuHandler
	onKeyDown          KeyHandler
	onWheel            WheelHandler
	onFocus            func(cx *Cx)
	onBlur             func(cx *Cx)
	focusDelegate      *Ref
	onTextInput        func(cx *Cx, text string)
	onPaste            func(cx *Cx, ev PasteEvent) bool
	actionHandlers     []ActionHandler
	actionCall         ActionCall
	declaredAction     *actionMeta
	wrapPointers       []PointerHandler
	wrapContextMenus   []ContextMenuHandler
	wrapKeyDowns       []KeyHandler
	wrapWheels         []WheelHandler
	wrapActionHandlers []ActionHandler
	extDnd             *externalDnDSpec
}

type pointerWrapperElement struct {
	handler PointerHandler
	child   Element
}

func (*pointerWrapperElement) isElement() {}

func (w *pointerWrapperElement) isNilElem() bool { return w == nil }

func (w *pointerWrapperElement) wrappedChild() Element {
	if w == nil {
		return nil
	}
	return w.child
}

type contextMenuWrapperElement struct {
	handler ContextMenuHandler
	child   Element
}

func (*contextMenuWrapperElement) isElement() {}

func (w *contextMenuWrapperElement) isNilElem() bool { return w == nil }

func (w *contextMenuWrapperElement) wrappedChild() Element {
	if w == nil {
		return nil
	}
	return w.child
}

type keyDownWrapperElement struct {
	handler KeyHandler
	child   Element
}

func (*keyDownWrapperElement) isElement() {}

func (w *keyDownWrapperElement) isNilElem() bool { return w == nil }

func (w *keyDownWrapperElement) wrappedChild() Element {
	if w == nil {
		return nil
	}
	return w.child
}

type actionWrapperElement struct {
	handler ActionHandler
	child   Element
}

func (*actionWrapperElement) isElement() {}

func (w *actionWrapperElement) isNilElem() bool { return w == nil }

func (w *actionWrapperElement) wrappedChild() Element {
	if w == nil {
		return nil
	}
	return w.child
}

// OnPointer attaches a transparent pointer handler around a 0/1-root child without creating a RenderNode.
// Multiple nested OnPointer wrappers on the same node chain innermost-first.
// Valid empty single-slot subtrees return emptySlotSingleton with zero allocation;
// multi-element control flow is rejected during reconciliation via reconcileSingleRoot.
func OnPointer(handler PointerHandler, child Element) Element {
	if isEmptyElement(child) {
		return emptySlotSingleton
	}
	_, hasContent, err := unwrapSingleSlot(child)
	if err == nil && !hasContent {
		return emptySlotSingleton
	}
	return &pointerWrapperElement{
		handler: handler,
		child:   child,
	}
}

// OnContextMenu attaches a transparent context-menu handler around a 0/1-root child without creating a RenderNode.
// Multiple nested OnContextMenu wrappers on the same node chain innermost-first.
// Valid empty single-slot subtrees return emptySlotSingleton with zero allocation;
// multi-element control flow is rejected during reconciliation via reconcileSingleRoot.
func OnContextMenu(handler ContextMenuHandler, child Element) Element {
	if isEmptyElement(child) {
		return emptySlotSingleton
	}
	_, hasContent, err := unwrapSingleSlot(child)
	if err == nil && !hasContent {
		return emptySlotSingleton
	}
	return &contextMenuWrapperElement{
		handler: handler,
		child:   child,
	}
}

// OnKeyDown attaches a transparent key-down handler around a 0/1-root child without creating a RenderNode.
// Multiple nested OnKeyDown wrappers on the same node chain innermost-first.
// Valid empty single-slot subtrees return emptySlotSingleton with zero allocation;
// multi-element control flow is rejected during reconciliation via reconcileSingleRoot.
func OnKeyDown(handler KeyHandler, child Element) Element {
	if isEmptyElement(child) {
		return emptySlotSingleton
	}
	_, hasContent, err := unwrapSingleSlot(child)
	if err == nil && !hasContent {
		return emptySlotSingleton
	}
	return &keyDownWrapperElement{
		handler: handler,
		child:   child,
	}
}

// OnAction attaches a transparent action handler around a 0/1-root child without creating a RenderNode.
// Multiple nested OnAction wrappers on the same node chain innermost-first.
// Invalid handlers still preserve single-slot validation and skip attaching during reconciliation.
func OnAction(handler ActionHandler, child Element) Element {
	if isEmptyElement(child) {
		return emptySlotSingleton
	}
	_, hasContent, err := unwrapSingleSlot(child)
	if err == nil && !hasContent {
		return emptySlotSingleton
	}
	return &actionWrapperElement{
		handler: handler,
		child:   child,
	}
}

type ignorePointerElement struct {
	child Element
}

func (*ignorePointerElement) isElement() {}

func (e *ignorePointerElement) isNilElem() bool { return e == nil }

func (e *ignorePointerElement) wrappedChild() Element {
	if e == nil {
		return nil
	}
	return e.child
}

// IgnorePointer wraps child so pointer hit-testing skips child and its entire
// subtree without creating an extra layout box or affecting layout, paint,
// focus, or semantics. Empty single-slot subtrees return emptySlotSingleton.
func IgnorePointer(child Element) Element {
	if isEmptySingleSlot(child) {
		return emptySlotSingleton
	}
	return &ignorePointerElement{child: child}
}

var (
	_ Element            = (*ignorePointerElement)(nil)
	_ nilCheckable       = (*ignorePointerElement)(nil)
	_ transparentWrapper = (*ignorePointerElement)(nil)

	_ Element            = (*pointerWrapperElement)(nil)
	_ nilCheckable       = (*pointerWrapperElement)(nil)
	_ transparentWrapper = (*pointerWrapperElement)(nil)

	_ Element            = (*contextMenuWrapperElement)(nil)
	_ nilCheckable       = (*contextMenuWrapperElement)(nil)
	_ transparentWrapper = (*contextMenuWrapperElement)(nil)

	_ Element            = (*keyDownWrapperElement)(nil)
	_ nilCheckable       = (*keyDownWrapperElement)(nil)
	_ transparentWrapper = (*keyDownWrapperElement)(nil)

	_ Element            = (*actionWrapperElement)(nil)
	_ nilCheckable       = (*actionWrapperElement)(nil)
	_ transparentWrapper = (*actionWrapperElement)(nil)

	_ Element            = (*wheelWrapperElement)(nil)
	_ nilCheckable       = (*wheelWrapperElement)(nil)
	_ transparentWrapper = (*wheelWrapperElement)(nil)
)

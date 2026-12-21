package ui

import "reflect"

// Element is a description of UI produced by Render. Elements are plain data
// built fresh on every render; they hold no state between frames. The set of
// element types is closed: use Div, Text, the controls and Embed.
type Element interface {
	isElement()
}

// Role is the semantic role reported to Agents and accessibility. Controls
// set their own role; set one on a Div with DivElement.Role.
type Role string

// Semantic roles. RoleNone (the default for a Div) is reported as
// RoleGroup if the element appears in the semantic tree at all.
const (
	RoleNone       Role = ""
	RoleGroup      Role = "group"
	RoleButton     Role = "button"
	RoleCheckbox   Role = "checkbox"
	RoleTextField  Role = "textfield"
	RoleText       Role = "statictext"
	RoleHeading    Role = "heading"
	RoleList       Role = "list"
	RoleListBox    Role = "listbox"
	RoleRow        Role = "row"
	RoleOption     Role = "option"
	RoleScrollArea Role = "scrollarea"
	RoleWindow     Role = "window"
	RoleDialog     Role = "dialog"
	RoleTree       Role = "tree"
	RoleTreeItem   Role = "treeitem"
)

// WAI-ARIA 1.2 landmark roles. Set on a Div with DivElement.Role.
// RoleRegion and RoleForm are exposed to accessibility as landmarks only when
// they also have a non-empty Label.
const (
	RoleBanner        Role = "banner"
	RoleNavigation    Role = "navigation"
	RoleMain          Role = "main"
	RoleComplementary Role = "complementary"
	RoleContentInfo   Role = "contentinfo"
	RoleRegion        Role = "region"
	RoleForm          Role = "form"
	RoleSearch        Role = "search"
)

// RoleDateRangeField identifies a segmented date range input.
const RoleDateRangeField Role = "daterangefield"

// Document structure roles mark non-interactive document regions. Unlike control roles, they
// never join automatic descendant text collection into Label, and remain
// semantic nodes without an explicit ID when visible and not semantically hidden.
//
// Static document lists use RoleList containing RoleListItem children (even
// when list items contain links, buttons or checkboxes); virtualized selectable
// lists and tables continue using RoleRow.
const (
	RoleDocument   Role = "document"
	RoleArticle    Role = "article"
	RoleParagraph  Role = "paragraph"
	RoleBlockquote Role = "blockquote"
	RoleListItem   Role = "listitem"
	RoleCode       Role = "code"
)

type stateStyles struct {
	hover, active, focus, disabled []func(*Style)
	dragging, dragOver             []func(*Style)
}

// base holds what every element type shares.
type base struct {
	id         string
	style      Style
	st         stateStyles
	disabled   bool
	role       Role
	label      string
	hasLabel   bool
	focusesRow bool // semantic focus on a passive table cell moves to its row
	private    bool // see Private (generated for every element type)
	ref        *Ref // see Ref (generated for every element type)
	sem        *semAttrs
}

// semAttrs holds the less common semantic attributes of an element,
// allocated when one is set. Control lowering copies base, and with it
// these attributes, to the lowered Div (a Field describing its control).
type semAttrs struct {
	value       string // DivElement.Value: progress bars, chart summaries
	valueText   string // Human-readable value of a range control.
	description string
	// labelFor is the full ID of the control a Field's label labels: a
	// click on the label focuses it, as on an HTML label.
	labelFor          string
	dateSegment       *dateSegmentInput
	valueActions      *valueActions
	semReadOnly       bool
	required, invalid bool // Field and standalone Invalid
	exposure          semanticExposure
	live              semanticLive // accessibility announcement level
	// Collection items retain their frame's list and model position.
	row, multi, selectable, expandable bool
	unavailable                        bool // focusable, with no default semantic action
	// [90] stickyPin; [91] sortDir; [92] headingLevel; [93] liveAtomic; [94..95] 2B padding.
	stickyPin      uint8 // ColumnPinNone, ColumnPinStart, ColumnPinEnd
	sortDir        uint8 // semanticSortUnset, semanticSortAscending, semanticSortDescending
	headingLevel   uint8 // 0 unset, 1..6 heading level, headingLevelInvalid (> 6)
	liveAtomic     bool
	collection     *listSpec
	grid           *gridSemantics
	index, level   int // level is a tree item's depth from 1
	suggestionFor  string
	textSource     *TextElement
	textBind       *textBinding // TextFrom / TextFunc local text update boundary
	paint          *paintBindings
	paintStateMask uint8 // packed paintBindingAllowed bits set by active state styles at build time
	// Set position and size for non-collection grouped items (menu radio groups).
	hasSetIndex, hasSetCount bool
	radioFlags               uint8 // radioFlagUngrouped, radioFlagDuplicate
	roving                   uint8 // stage 3 table header roving, rovingAttrGroup
	orientation              semanticOrientation
	busy                     bool
	// [175] 1B alignment gap reserved for ADR-070 (current).
	setIndex, setCount int
}

// gridSemantics holds the immutable coordinates of a fixed grid. A nil
// value leaves the corresponding coordinate absent.
type gridSemantics struct {
	rowCount, columnCount, rowIndex, columnIndex *int
}

// A control may omit its entire subtree from semantics (step buttons) or
// expose only its children (an unlabeled split pane with a layout ID).
type semanticExposure uint8

const (
	semanticHidden semanticExposure = iota + 1
	semanticChildrenOnly
)

type semanticLive uint8

const (
	semanticLiveUnset semanticLive = iota
	semanticLiveOff
	semanticLivePolite
	semanticLiveAssertive
)

type semanticOrientation uint8

const (
	semanticOrientationUnset semanticOrientation = iota
	semanticOrientationHorizontal
	semanticOrientationVertical
)

// Roving focus modes stored in semAttrs.roving (0 bytes added to semAttrs).
const (
	rovingAttrNone   uint8 = iota
	rovingAttrHeader       // ADR-061 stage 3 table header roving
	rovingAttrGroup        // roving RoleGroup (e.g. multi-select Segmented)
)

func semLiveString(l semanticLive) string {
	switch l {
	case semanticLiveOff:
		return "off"
	case semanticLivePolite:
		return "polite"
	case semanticLiveAssertive:
		return "assertive"
	default:
		return ""
	}
}

const (
	semanticSortUnset uint8 = iota
	semanticSortAscending
	semanticSortDescending
)

func semSortDirectionString(d uint8) string {
	switch d {
	case semanticSortAscending:
		return "ascending"
	case semanticSortDescending:
		return "descending"
	default:
		return ""
	}
}

func semOrientString(o semanticOrientation) string {
	switch o {
	case semanticOrientationHorizontal:
		return "horizontal"
	case semanticOrientationVertical:
		return "vertical"
	default:
		return ""
	}
}

func effectiveLive(role, explicit string) string {
	if explicit != "" {
		return explicit
	}
	switch role {
	case string(RoleAlert):
		return "assertive"
	case string(RoleStatus):
		return "polite"
	default:
		return ""
	}
}

func (b *base) setInvalid(invalid bool) {
	if !invalid && b.sem == nil {
		return
	}
	b.attrs().invalid = invalid
}

func (b *base) isInvalid() bool {
	return b.sem != nil && b.sem.invalid
}

// attrs returns b's semantic attributes for a setter, allocating them.
func (b *base) attrs() *semAttrs {
	if b.sem == nil {
		b.sem = &semAttrs{}
	}
	return b.sem
}

// ownAttrs returns b's semantic attributes as a copy b owns, for lowering:
// the lowered Div shares them with the element it lowers.
func (b *base) ownAttrs() *semAttrs {
	c := semAttrs{}
	if b.sem != nil {
		c = *b.sem
	}
	b.sem = &c
	return b.sem
}

func (b *base) styleRef() *Style     { return &b.style }
func (b *base) states() *stateStyles { return &b.st }
func (b *base) markPrivate()         { b.private = true }

type divPreset uint8

const (
	divPresetNone divPreset = iota
	divPresetDivider
	divPresetSectionHeader
	divPresetListSectionHeader
	divPresetMenuSectionHeader
	divPresetOverlay
)

type divFlags uint8

const (
	divDragSource divFlags = 1 << iota
	divMovesWindow
	divHoverFullFrame
	divSingleLineTextControl
	divSingleLineInnerBorder
	divLocalChildren
	divDragIgnore
	divBuiltInPointer
)

// DivElement is the general-purpose container element. Create it with Div().
type DivElement struct {
	// Every Div allocates a DivElement. Go puts an 8-byte header before objects
	// over 512 bytes that hold pointers, so DivElement stays in the 1024-byte
	// size class only up to 1016 bytes; at 1024 each element costs 128
	// more (D155). It is 1016 bytes now: new fields go behind a pointer
	// (ADR-023 §2.2). Reorder only within a group (ADR-009 §2.9).
	base
	children      []Element
	onClick       func(cx *Cx)
	action        ActionCall
	handlers      []ActionHandler
	onKeyDown     func(cx *Cx, e KeyEvent) bool
	recordKeys    func(cx *Cx, k Keystroke)
	onDrag        func(cx *Cx, e DragEvent)
	onDrop        func(cx *Cx, e DropEvent)
	onDragOver    func(cx *Cx, e DropEvent)
	onDoubleClick func(cx *Cx)
	onScroll      func(cx *Cx, s ScrollInfo)
	onSizeChange  *sizeObserver
	slider        *sliderSpec
	dragData      any
	extDnd        *externalDnDSpec
	flags         divFlags
	focusable     bool
	selected      bool
	selectRow     bool // selection-like activation (List rows, sortable table headers, tabs): Agents need only Interact
	modal         bool
	stickBottom   bool
	expanded      int8 // 0 unset, 1 collapsed, 2 expanded
	dialogButton  int8 // see nodeBuild.dialogButton

	// Set by control lowering.
	defaults  *Style
	defStates stateStyles
	toggle    func(cx *Cx)
	tf        *textFieldSpec
	list      *listSpec
	sel       *selectSpec
	tooltip   string
	onContext func(cx *Cx, x, y float32)
	menu      *menuSpec    // ContextMenu or ButtonElement.Menu (see menu.go)
	onMiddle  func(cx *Cx) // middle click (closing tabs)
	fillChild bool         // child Divs grow to fill this element (split panes)
	preset    divPreset
	// presentational children are shown but are not semantic nodes and
	// must not take input (radio button content).
	presentational bool
	checkState     int8 // 0 not checkable, 1 unchecked, 2 checked, 3 mixed

	transform      Transform        // ContentTransform; the zero value sets none
	canvas         func(p *Painter) // Canvas: draws the element (canvas.go)
	onPointerMove  func(cx *Cx, e PointerEvent)
	onPointerLeave func(cx *Cx)
	onWheel        func(cx *Cx, e WheelEvent) bool
	ind            *indicator // Spinner or indeterminate bar (progress.go)
}

func (*DivElement) isElement() {}

// Div returns a new container. Children are laid out with flexbox (row by
// default); style it with the chained setters.
func Div() *DivElement { return &DivElement{} }

// Row returns a horizontal Div with its children centered vertically and
// no default gap.
func Row(children ...Element) *DivElement {
	return Div().Row().AlignItems(Center).Child(children...)
}

// Column returns a vertical Div with its children stretched horizontally
// by default and no default gap.
func Column(children ...Element) *DivElement {
	return Div().Column().Child(children...)
}

// Grid returns a Div laid out with CSS Grid and no default gap.
// Children stretch in both axes by default; configure tracks with GridColumns,
// GridRows or GridColumnCount.
func Grid(children ...Element) *DivElement {
	return Div().Grid().Child(children...)
}

// ID names the element. IDs are required for anything interactive and must
// be unique among siblings under the nearest ancestor with an ID; the full
// ID is the slash-separated path (for example "todo/items/42/done").
func (d *DivElement) ID(id string) *DivElement { d.id = id; return d }

// Child appends children; nil elements are skipped.
func (d *DivElement) Child(children ...Element) *DivElement {
	for _, c := range children {
		if c != nil && !isNilElement(c) {
			d.children = append(d.children, c)
		}
	}
	return d
}

// localChild attaches a non-nil element produced by a control's local content
// callback and marks this container's children as a local output boundary.
func (d *DivElement) localChild(el Element) *DivElement {
	if el == nil || isNilElement(el) {
		return d
	}
	d.flags |= divLocalChildren
	d.children = append(d.children, el)
	return d
}

// OnClick runs fn when the element is activated by a click, Enter/Space
// while focused, an Agent or accessibility. The owning view re-renders.
func (d *DivElement) OnClick(fn func(cx *Cx)) *DivElement { d.onClick = fn; return d }

// Action dispatches call when the element is activated (like OnClick).
func (d *DivElement) Action(call ActionCall) *DivElement { d.action = call; return d }

// On registers an action handler on this element; actions dispatched from
// this element or any focused descendant reach it.
func (d *DivElement) On(h ActionHandler) *DivElement { d.handlers = append(d.handlers, h); return d }

// OnKeyDown handles key presses while this element or a descendant has
// focus; return true to stop propagation. Handlers run from the focused
// element outwards, before the application's key bindings (BindKeys, menu
// shortcuts), and not beyond a modal dialog.
func (d *DivElement) OnKeyDown(fn func(cx *Cx, e KeyEvent) bool) *DivElement {
	d.onKeyDown = fn
	return d
}

// RecordKeys records keystrokes, for a shortcut setting: while the element
// (made focusable) or a descendant has focus, each key press goes to fn
// and to nothing else, neither text fields, OnKeyDown handlers, key
// bindings and menu shortcuts (including macOS standard menu items such
// as Quit) nor framework keys like Tab and Escape. Presses of modifier
// keys alone and auto-repeats are dropped; shortcuts the system keeps
// (switching applications or input sources) never arrive. Set it only
// while recording and let fn decide when recording ends, for example on
// Escape.
func (d *DivElement) RecordKeys(fn func(cx *Cx, k Keystroke)) *DivElement {
	d.recordKeys = fn
	if fn != nil {
		d.focusable = true
	}
	return d
}

// DragPhase is the stage of a drag gesture.
type DragPhase uint8

// Drag phases: one DragStart on pointer down, DragMove for each move while
// held, and one DragEnd on release (or when the drag is cancelled).
const (
	DragStart DragPhase = iota
	DragMove
	DragEnd
)

// DragEvent reports pointer dragging that started on an element. X/Y are
// window coordinates; DX/DY are the offset from where the drag started,
// in window pixels too; LocalX/LocalY are the pointer relative to the
// element's top-left corner and Width/Height the element's size, in its
// layout units (unscaled by ContentTransforms around it: divide DX/DY by
// their scale to move content with the pointer).
type DragEvent struct {
	Phase          DragPhase
	X, Y           float32
	DX, DY         float32
	LocalX, LocalY float32
	Width, Height  float32
}

// OnDrag receives drag gestures that start on this element (pointer down,
// moves while held, release). Use it for splitters, sliders and canvases.
func (d *DivElement) OnDrag(fn func(cx *Cx, e DragEvent)) *DivElement { d.onDrag = fn; return d }

// Tooltip shows text in a small bubble after the pointer rests on the
// element. The element needs an ID.
func (d *DivElement) Tooltip(text string) *DivElement { d.tooltip = text; return d }

// OnContextMenu runs fn on a right click with the window position. Use
// ContextMenu for a menu placed according to the element's layout direction.
func (d *DivElement) OnContextMenu(fn func(cx *Cx, x, y float32)) *DivElement {
	d.onContext = fn
	return d
}

// Focusable lets the element take keyboard focus (Tab order follows the tree).
func (d *DivElement) Focusable() *DivElement { d.focusable = true; return d }

// Modal makes the element a modal scope: while it is shown, pointer input
// and keyboard focus are confined to its subtree, and focus moves into it.
// Key bindings, menu items and Agent invokes then run an action only if it
// is handled inside the modal or bound to one of its elements (a Save
// button's action may still be handled by the root view). The topmost
// modal wins. Overlay returns a modal element.
func (d *DivElement) Modal() *DivElement { d.modal = true; return d }

// Disabled marks the element and its subtree as not interactive.
func (d *DivElement) Disabled(disabled bool) *DivElement { d.disabled = disabled; return d }

// Expanded reports the element as expanded or collapsed (tree items,
// disclosure buttons) to Agents and accessibility.
func (d *DivElement) Expanded(expanded bool) *DivElement {
	d.expanded = 1
	if expanded {
		d.expanded = 2
	}
	return d
}

// OnDoubleClick runs fn on a double click (after the second click's
// OnClick). Agents and the keyboard cannot double-click: offer the same
// operation as an action too. The element needs an ID.
func (d *DivElement) OnDoubleClick(fn func(cx *Cx)) *DivElement { d.onDoubleClick = fn; return d }

// Checked marks the element as checkable or pressed (for example a custom
// toggle button or chart legend entry) for Agents and accessibility.
func (d *DivElement) Checked(checked bool) *DivElement {
	d.checkState = 1
	if checked {
		d.checkState = 2
	}
	return d
}

// Selected marks the element as selected (for example a list row).
func (d *DivElement) Selected(selected bool) *DivElement { d.selected = selected; return d }

// Role sets the semantic role.
func (d *DivElement) Role(r Role) *DivElement { d.role = r; return d }

const headingLevelInvalid uint8 = 7

// HeadingLevel sets the heading level (1..6) reported to Agents and
// accessibility. With level in 1..6 and a final role of RoleNone, the element
// implicitly receives RoleHeading; combining 1..6 with any other explicit
// non-heading role reports a build error regardless of call order. Passing
// level <= 0 clears the heading level (withdrawing an implicit RoleHeading while
// preserving an explicit Role(RoleHeading)). Passing level > 6 reports a build
// error.
func (d *DivElement) HeadingLevel(level int) *DivElement {
	if level <= 0 {
		if d.sem != nil {
			d.sem.headingLevel = 0
		}
		return d
	}
	if level > 6 {
		d.attrs().headingLevel = headingLevelInvalid
		return d
	}
	d.attrs().headingLevel = uint8(level)
	return d
}

func (d *DivElement) headingLevel() uint8 {
	if d.sem == nil {
		return 0
	}
	return d.sem.headingLevel
}

// LiveRegion controls how assistive technologies announce dynamic updates in a
// subtree (DivElement.Live) or imperative announcement (Cx.Announce,
// Window.Announce).
type LiveRegion uint8

const (
	// LiveOff explicitly disables live-region announcements, blocking
	// inheritance from an ancestor live region and overriding RoleStatus or
	// RoleAlert defaults.
	LiveOff LiveRegion = iota + 1
	// LivePolite announces updates when the user is idle.
	LivePolite
	// LiveAssertive interrupts the user to announce urgent updates immediately.
	LiveAssertive
)

// Live sets how assistive technologies announce dynamic changes within the
// element's subtree. Passing 0 (or an unrecognized value) clears any explicit
// live setting back to the role's default. Live applies only to elements that
// enter the semantic tree (elements with a non-empty Role or explicit ID).
func (d *DivElement) Live(mode LiveRegion) *DivElement {
	var l semanticLive
	switch mode {
	case LiveOff:
		l = semanticLiveOff
	case LivePolite:
		l = semanticLivePolite
	case LiveAssertive:
		l = semanticLiveAssertive
	default:
		if d.sem == nil {
			return d
		}
		d.sem.live = semanticLiveUnset
		return d
	}
	d.attrs().live = l
	return d
}

// LiveAtomic controls whether assistive technologies should present the entire
// live region as a whole when any descendant changes. LiveAtomic applies only
// to elements that enter the semantic tree (elements with a non-empty Role or
// explicit ID).
func (d *DivElement) LiveAtomic(atomic bool) *DivElement {
	if !atomic {
		if d.sem != nil {
			d.sem.liveAtomic = false
		}
		return d
	}
	d.attrs().liveAtomic = true
	return d
}

// Label sets the semantic label (defaults to the text content).
func (d *DivElement) Label(label string) *DivElement { d.label, d.hasLabel = label, true; return d }

// Value sets the semantic value reported to Agents and accessibility, for
// elements that show a reading of their own (a chart's summary, a gauge).
// Controls (sliders, selects, text fields) report their own values.
func (d *DivElement) Value(v string) *DivElement { d.attrs().value = v; return d }

// Description sets supplementary text reported to Agents and accessibility
// with the label (macOS reads it as help): what the element does or what
// its value means. Field sets it on its control.
func (d *DivElement) Description(text string) *DivElement { d.attrs().description = text; return d }

// Invalid marks the element as having failed validation for Agents and
// accessibility. Enclosing Field.Error combines with it via logical OR.
func (d *DivElement) Invalid(invalid bool) *DivElement { d.setInvalid(invalid); return d }

// TextElement displays a string. Create it with Text().
type TextElement struct {
	base
	text       string
	spans      []TextSpan // rich text (Rich)
	onClick    func(*Cx, TextClickEvent)
	menu       *menuSpec
	selectable bool
}

func (*TextElement) isElement() {}

// Text returns a text element. Text wraps within its container by default;
// use Truncate or MaxLines to limit it.
func Text(s string) *TextElement { return &TextElement{text: s} }

// ID names the text so tests and Agents can find it.
func (t *TextElement) ID(id string) *TextElement { t.id = id; return t }

// Label sets the text reported to Agents and accessibility instead of the
// visible text.
func (t *TextElement) Label(label string) *TextElement { t.label, t.hasLabel = label, true; return t }

// Selectable lets the user select the text with the pointer and copy it
// (mod-c; mod-a selects all). A double click selects a word, and a triple
// click selects a paragraph including its line break. Holding and dragging
// after either press extends the selection by the same unit. A selection
// remains visible after focus moves away, until a new selection starts
// in another text or an input field is pressed. The text needs an ID.
func (t *TextElement) Selectable() *TextElement { t.selectable = true; return t }

// embedEl renders a child view.
type embedEl struct{ view View }

func (*embedEl) isElement() {}

// failEl fails the frame when built (Fail).
type failEl struct{ err error }

func (*failEl) isElement() {}

// Fail returns an element that fails the frame with err when it is built:
// like the framework's own build errors (a duplicate ID), the frame is not
// shown, the previous frame stays on screen and err is reported to
// App.OnError (Headless.Errors in tests). Reusable components return it
// from Build to reject invalid options. A nil err builds nothing.
func Fail(err error) Element { return &failEl{err: err} }

// Embed places a child view. The child re-renders only when it is
// invalidated; otherwise its previous element tree is reused.
func Embed(v View) Element { return &embedEl{view: v} }

func isNilElement(e Element) bool {
	if e == nil {
		return true
	}
	switch v := e.(type) {
	case *DivElement:
		return v == nil
	case *TextElement:
		return v == nil
	case *ButtonElement:
		return v == nil
	case *CheckboxElement:
		return v == nil
	case *TextFieldElement:
		return v == nil
	case *TextAreaElement:
		return v == nil
	case *WebViewElement:
		return v == nil
	case *embedEl:
		return v == nil
	}
	// Other element types (Select, Image, Anchored, List[T], ...).
	rv := reflect.ValueOf(e)
	return rv.Kind() == reflect.Pointer && rv.IsNil()
}

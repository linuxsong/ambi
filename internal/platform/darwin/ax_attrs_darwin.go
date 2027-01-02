//go:build darwin && !ios && arm64

package darwin

import (
	"math"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

// axClassKind selects the Objective-C class backing an accessibility element.
type axClassKind uint8

const (
	axClassPlain axClassKind = iota
	axClassElement
	axClassSlider
	axClassSliderValue
	axClassSelectable
	axClassExpandable
	axClassDisclosable
	axClassSelectableExpand
	axClassSelectableDisclose
	axClassValue
	axClassExpandableValue
	axClassTextField
	axClassEditableText
)

func (k axClassKind) isActionable() bool { return k != axClassPlain }

func (k axClassKind) hasText() bool {
	return k == axClassTextField || k == axClassEditableText
}

func (k axClassKind) isEditable() bool { return k == axClassEditableText }

func (k axClassKind) hasSetValue() bool {
	return k == axClassEditableText || k == axClassSliderValue ||
		k == axClassExpandableValue || k == axClassValue
}

func (k axClassKind) objcClass() objc.ID {
	switch k {
	case axClassEditableText:
		return objc.ID(clsAXEditableText)
	case axClassTextField:
		return objc.ID(clsAXTextField)
	case axClassSliderValue:
		return objc.ID(clsAXSliderValue)
	case axClassSlider:
		return objc.ID(clsAXSlider)
	case axClassSelectableExpand:
		return objc.ID(clsAXSelectableExpand)
	case axClassSelectableDisclose:
		return objc.ID(clsAXSelectableDisclose)
	case axClassExpandableValue:
		return objc.ID(clsAXExpandableValue)
	case axClassSelectable:
		return objc.ID(clsAXSelectable)
	case axClassExpandable:
		return objc.ID(clsAXExpandable)
	case axClassDisclosable:
		return objc.ID(clsAXDisclosable)
	case axClassValue:
		return objc.ID(clsAXValue)
	case axClassElement:
		return objc.ID(clsAXElement)
	default:
		return objc.ID(clsAXBase)
	}
}

// axCollectionCtx tracks the enclosing table or treegrid semantics for its
// row descendants; retained table wrappers forward tableCtx.ctx to their
// children, while ordinary non-wrapper child containers reset it to none.
type axCollectionCtx uint8

const (
	axCtxNone axCollectionCtx = iota
	axCtxTable
	axCtxTreeGrid
)

func nextAXCollectionCtx(n *platform.AXNode) axCollectionCtx {
	if n == nil {
		return axCtxNone
	}
	switch n.Role {
	case "table":
		return axCtxTable
	case "grid":
		if !n.GridView {
			return axCtxTable
		}
		return axCtxNone
	case "treegrid":
		return axCtxTreeGrid
	default:
		return axCtxNone
	}
}

// axClip represents an active scroll-container clip rectangle in the current
// node's coordinate space. Non-scroller containers never restrict axClip so
// overlays drawn outside their parent bounds remain visible and hit-testable.
type axClip struct {
	x, y, w, h float32
	active     bool
}

func isFinite32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func (c axClip) clipRect(rx, ry, rw, rh float32) (x, y, w, h float32, visible bool) {
	if !c.active {
		return rx, ry, rw, rh, rw > 0 && rh > 0
	}
	if !isFinite32(rx) || !isFinite32(ry) || !isFinite32(rw) || !isFinite32(rh) ||
		!isFinite32(c.x) || !isFinite32(c.y) || !isFinite32(c.w) || !isFinite32(c.h) {
		return 0, 0, 0, 0, false
	}
	if c.w <= 0 || c.h <= 0 || rw <= 0 || rh <= 0 {
		return 0, 0, 0, 0, false
	}
	left := max(rx, c.x)
	top := max(ry, c.y)
	right := min(rx+rw, c.x+c.w)
	bottom := min(ry+rh, c.y+c.h)
	if right <= left || bottom <= top {
		return 0, 0, 0, 0, false
	}
	return left, top, right - left, bottom - top, true
}

func (c axClip) childClipFor(n *platform.AXNode) axClip {
	if !n.Scroller {
		return c
	}
	x, y, w, h, vis := c.clipRect(n.X, n.Y, n.W, n.H)
	if !vis || !isFinite32(n.ShiftX) || !isFinite32(n.ShiftY) {
		return axClip{active: true}
	}
	return axClip{
		x:      x - n.ShiftX,
		y:      y - n.ShiftY,
		w:      w,
		h:      h,
		active: true,
	}
}

// axCollection is a node's place in a list or tree and its expanded state.
// The zero value is a new element's: index and count hold the value plus one,
// so that 0 is none.
type axCollection struct {
	expanded            int8 // 0 none, 1 collapsed, 2 expanded
	level, index, count int
}

func axCollectionOf(n *platform.AXNode, staticDocList bool) axCollection {
	c := axCollection{level: n.Level}
	if n.Expanded != nil {
		c.expanded = 1
		if *n.Expanded {
			c.expanded = 2
		}
	}
	if n.Index != nil {
		c.index = *n.Index + 1
	}
	if n.Count != nil && !n.GridView && !staticDocList && isRowCountAXRole(n.Role) {
		c.count = *n.Count + 1
	}
	return c
}

func isRowCountAXRole(role string) bool {
	switch role {
	case "list", "listbox", "tree", "table", "treegrid", "grid":
		return true
	default:
		return false
	}
}

// axExtAttrs is a pure-Go snapshot of ARIA and heading attributes exposed by
// AmbiPlatformAXBase. It is safe to read off the main thread after copying
// from axRegistry.
type axExtAttrs struct {
	busy         bool
	invalid      bool
	live         string
	liveAtomic   bool
	hasPopup     string
	posInSet     int // 1-based; 0 means unset
	setSizePlus1 int // count+1 so 0 means unset and 1 means empty set
	headingLevel int // 1-based; 0 means unset
}

func (e axExtAttrs) hasAny() bool {
	return e.busy || e.invalid || e.live != "" || e.liveAtomic ||
		e.hasPopup != "" || e.posInSet > 0 || e.setSizePlus1 > 0 || e.headingLevel > 0
}

func axExtAttrsOf(n *platform.AXNode) axExtAttrs {
	ext := axExtAttrs{
		busy:       n.Busy,
		invalid:    n.Invalid,
		live:       n.Live,
		liveAtomic: n.LiveAtomic,
		hasPopup:   n.HasPopup,
	}
	if n.Index != nil && *n.Index >= 0 {
		ext.posInSet = *n.Index + 1
	}
	if n.Count != nil && *n.Count >= 0 {
		ext.setSizePlus1 = *n.Count + 1
	}
	if n.Role == "heading" && n.Level > 0 {
		ext.headingLevel = n.Level
	}
	return ext
}

type axExtAttrEntry struct {
	name    string
	nameID  objc.ID
	present func(axExtAttrs) bool
	value   func(axExtAttrs) objc.ID
}

var (
	axExtAttrOnce  sync.Once
	axExtAttrTable = []axExtAttrEntry{
		{
			name:    "AXElementBusy",
			present: func(e axExtAttrs) bool { return e.busy },
			value:   func(e axExtAttrs) objc.ID { return send(class("NSNumber"), "numberWithBool:", e.busy) },
		},
		{
			name:    "AXInvalid",
			present: func(e axExtAttrs) bool { return e.invalid },
			value:   func(axExtAttrs) objc.ID { return nsString("true") },
		},
		{
			name:    "AXARIALive",
			present: func(e axExtAttrs) bool { return e.live != "" },
			value:   func(e axExtAttrs) objc.ID { return nsString(e.live) },
		},
		{
			name:    "AXARIAAtomic",
			present: func(e axExtAttrs) bool { return e.live != "" || e.liveAtomic },
			value:   func(e axExtAttrs) objc.ID { return send(class("NSNumber"), "numberWithBool:", e.liveAtomic) },
		},
		{
			name:    "AXHasPopup",
			present: func(e axExtAttrs) bool { return e.hasPopup != "" },
			value:   func(axExtAttrs) objc.ID { return send(class("NSNumber"), "numberWithBool:", true) },
		},
		{
			name:    "AXPopupValue",
			present: func(e axExtAttrs) bool { return e.hasPopup != "" },
			value:   func(e axExtAttrs) objc.ID { return nsString(e.hasPopup) },
		},
		{
			name:    "AXARIAPosInSet",
			present: func(e axExtAttrs) bool { return e.posInSet > 0 },
			value:   func(e axExtAttrs) objc.ID { return send(class("NSNumber"), "numberWithInteger:", int64(e.posInSet)) },
		},
		{
			name:    "AXARIASetSize",
			present: func(e axExtAttrs) bool { return e.setSizePlus1 > 0 },
			value: func(e axExtAttrs) objc.ID {
				return send(class("NSNumber"), "numberWithInteger:", int64(e.setSizePlus1-1))
			},
		},
		{
			name:    "AXHeadingLevel",
			present: func(e axExtAttrs) bool { return e.headingLevel > 0 },
			value: func(e axExtAttrs) objc.ID {
				return send(class("NSNumber"), "numberWithInteger:", int64(e.headingLevel))
			},
		},
	}
)

// permanentNSString allocates a retained, immortal NSString without relying
// on a caller autorelease pool.
func permanentNSString(s string) objc.ID {
	b := []byte(s)
	var p unsafe.Pointer
	if len(b) > 0 {
		p = unsafe.Pointer(&b[0])
	}
	id := send(send(class("NSString"), "alloc"), "initWithBytes:length:encoding:", p, uint64(len(b)), nsUTF8Encoding)
	runtime.KeepAlive(b)
	return id
}

func initAXExtAttrNames() {
	axExtAttrOnce.Do(func() {
		for i := range axExtAttrTable {
			axExtAttrTable[i].nameID = permanentNSString(axExtAttrTable[i].name)
		}
	})
}

func lookupAXExtAttr(key string, ext axExtAttrs) (objc.ID, bool) {
	for i := range axExtAttrTable {
		entry := &axExtAttrTable[i]
		if entry.name == key && entry.present(ext) {
			return entry.value(ext), true
		}
	}
	return 0, false
}

// axBaseAttributeNames and axBaseAttributeValue implement AmbiPlatformAXBase.
// Both may run off the main thread: they read only pure-Go snapshots from
// axRegistry, never hold axRegistry.Mutex across ObjC calls, and never wrap
// returns in withPool so autoreleased objects survive back to AppKit.
func axBaseAttributeNames(self objc.ID, cmd objc.SEL) objc.ID {
	sup := msgSuperRetID(&objcSuper{receiver: self, class: clsAXBase}, cmd)
	r, ok := axLookup(self)
	if !ok || !r.ext.hasAny() {
		return sup
	}
	initAXExtAttrNames()
	var arr objc.ID
	if sup != 0 {
		arr = send(class("NSMutableArray"), "arrayWithArray:", sup)
	} else {
		arr = send(class("NSMutableArray"), "array")
	}
	for i := range axExtAttrTable {
		entry := &axExtAttrTable[i]
		if entry.nameID != 0 && entry.present(r.ext) && !sendBool(arr, "containsObject:", entry.nameID) {
			send(arr, "addObject:", entry.nameID)
		}
	}
	return arr
}

func axBaseAttributeValue(self objc.ID, cmd objc.SEL, name objc.ID) objc.ID {
	if name != 0 && sendBool(name, "isKindOfClass:", class("NSString")) {
		key := goString(name)
		r, ok := axLookup(self)
		// Answer AXElementBusy directly even for unregistered elements or after
		// Busy clears back to false without widening accessibilityAttributeNames.
		if key == "AXElementBusy" {
			return send(class("NSNumber"), "numberWithBool:", ok && r.ext.busy)
		}
		if ok && r.ext.hasAny() {
			if v, handled := lookupAXExtAttr(key, r.ext); handled {
				return v
			}
		}
	}
	return msgSuperIDRetID(&objcSuper{receiver: self, class: clsAXBase}, cmd, name)
}

var axRoles = map[string]string{
	"button":       "AXButton",
	"checkbox":     "AXCheckBox",
	"textfield":    "AXTextField",
	"searchbox":    "AXTextField",
	"statictext":   "AXStaticText",
	"text":         "AXStaticText",
	"heading":      "AXHeading",
	"list":         "AXList",
	"listbox":      "AXList",
	"row":          "AXRow",
	"option":       "AXRow",
	"table":        "AXTable",
	"treegrid":     "AXOutline",
	"grid":         "AXTable",
	"cell":         "AXCell",
	"gridcell":     "AXCell",
	"columnheader": "AXCell",
	"tree":         "AXOutline",
	"treeitem":     "AXRow",
	"group":        "AXGroup",
	"rowgroup":     "AXGroup",
	"scrollarea":   "AXScrollArea",
	"window":       "AXGroup",
	"switch":       "AXCheckBox",
	"radio":        "AXRadioButton",
	"radiogroup":   "AXRadioGroup",
	"slider":       "AXSlider",
	"spinbutton":   "AXIncrementor",
	"image":        "AXImage",
	"combobox":     "AXPopUpButton",
	"link":         "AXLink",
	"toolbar":      "AXToolbar",
	"menubar":      "AXMenuBar",
	"tabpanel":     "AXGroup",
	"status":       "AXGroup",
	"alert":        "AXGroup",
	"dialog":       "AXGroup",
	"alertdialog":  "AXGroup",

	// Form controls.
	"colorwell":      "AXColorWell",
	"datefield":      "AXDateField",
	"timefield":      "AXTimeField",
	"daterangefield": "AXGroup",

	// Document structure.
	"document":   "AXGroup",
	"article":    "AXGroup",
	"paragraph":  "AXGroup",
	"blockquote": "AXGroup",
	"code":       "AXGroup",
	"listitem":   "AXGroup",

	// WAI-ARIA landmarks.
	"banner":        "AXGroup",
	"navigation":    "AXGroup",
	"main":          "AXGroup",
	"complementary": "AXGroup",
	"contentinfo":   "AXGroup",
	"search":        "AXGroup",
	"region":        "AXGroup",
	"form":          "AXGroup",

	// Tabs, split dividers, progress bars and spinners.
	"tablist":     "AXTabGroup",
	"tab":         "AXRadioButton",
	"separator":   "AXSplitter",
	"progressbar": "AXProgressIndicator",

	// Popup menus (ui.ContextMenu, ui.ButtonElement.Menu).
	"menu":             "AXMenu",
	"menuitem":         "AXMenuItem",
	"menuitemcheckbox": "AXMenuItem",
	"menuitemradio":    "AXMenuItem",
}

// axSubroles are the subroles of roles that share an AX role (Core-AAM:
// dialogs, landmarks, and document containers are AXGroup with a subrole).
var axSubroles = map[string]string{
	"searchbox":     "AXSearchField",
	"switch":        "AXSwitch",
	"tab":           "AXTabButton",
	"tabpanel":      "AXTabPanel",
	"status":        "AXApplicationStatus",
	"alert":         "AXApplicationAlert",
	"dialog":        "AXApplicationDialog",
	"alertdialog":   "AXApplicationAlertDialog",
	"treeitem":      "AXOutlineRow",
	"document":      "AXDocument",
	"article":       "AXDocumentArticle",
	"blockquote":    "AXBlockQuote",
	"code":          "AXCodeStyleGroup",
	"banner":        "AXLandmarkBanner",
	"navigation":    "AXLandmarkNavigation",
	"main":          "AXLandmarkMain",
	"complementary": "AXLandmarkComplementary",
	"contentinfo":   "AXLandmarkContentInfo",
	"search":        "AXLandmarkSearch",
}

// axNodeSpec is the resolved native representation of one AXNode.
type axNodeSpec struct {
	role, subrole string
	title, desc   string
	value         string
	valueText     string
	orientation   int64
	sortDirection int64
	ranged        bool
	press, toggle bool
	focus, adjust bool
	highlightable bool
	hasSelect     bool
	hasDeselect   bool
	hasSetValue   bool
	classKind     axClassKind
	collection    axCollection
	ext           axExtAttrs
}

func isTextInputRole(role string) bool {
	return role == "textfield" || role == "searchbox"
}

func (s axNodeSpec) needsRegistry() bool {
	return s.classKind.isActionable() || s.ext.hasAny()
}

type axClassFlags struct {
	baseActionable bool
	text           bool
	editable       bool
	adjust         bool
	selectable     bool
	expandable     bool
	disclosed      bool
	setValue       bool
}

func resolveAXClassKind(f axClassFlags) axClassKind {
	switch {
	case f.editable:
		return axClassEditableText
	case f.text:
		return axClassTextField
	case f.adjust && f.setValue:
		return axClassSliderValue
	case f.adjust:
		return axClassSlider
	case f.expandable && f.setValue && !f.disclosed:
		return axClassExpandableValue
	case f.selectable && f.disclosed:
		return axClassSelectableDisclose
	case f.selectable && f.expandable:
		return axClassSelectableExpand
	case f.disclosed:
		return axClassDisclosable
	case f.expandable:
		return axClassExpandable
	case f.setValue:
		return axClassValue
	case f.selectable:
		return axClassSelectable
	case f.baseActionable:
		return axClassElement
	default:
		return axClassPlain
	}
}

func resolveAXSpec(n *platform.AXNode, ctx axCollectionCtx) axNodeSpec {
	press, toggle, focus := hasAction(n, "press"), hasAction(n, "toggle"), hasAction(n, "focus")
	adjust := hasAction(n, "increment") || hasAction(n, "decrement")
	hasSelect, hasDeselect := hasAction(n, "select"), hasAction(n, "deselect")
	selectable := n.HighlightableSuggestion || hasSelect || hasDeselect
	expandable := n.Expanded != nil && (hasAction(n, "expand") || hasAction(n, "collapse"))
	baseActionable := press || toggle || focus || adjust
	isTextRole := isTextInputRole(n.Role)
	canExposeSetValue := n.ID != "" && n.Role != "progressbar" && !n.Secure &&
		!axplan.IsDerivedReadOnly(n) && axplan.HasAction(n, "set_value")
	text := isTextRole && !n.Secure && (baseActionable || canExposeSetValue) && !adjust
	editable := text && canExposeSetValue
	setValue := !text && canExposeSetValue

	staticDocList := isStaticDocList(n)
	role, subrole := resolveAXRole(n, ctx, staticDocList)
	classKind := resolveAXClassKind(axClassFlags{
		baseActionable: baseActionable,
		text:           text,
		editable:       editable,
		adjust:         adjust,
		selectable:     selectable,
		expandable:     expandable,
		disclosed:      expandable && subrole == "AXOutlineRow",
		setValue:       setValue,
	})
	title, desc, value := resolveAXNameAndValue(n)
	valueText := n.ValueText
	if n.Secure {
		valueText = ""
	}
	return axNodeSpec{
		role:          role,
		subrole:       subrole,
		title:         title,
		desc:          desc,
		value:         value,
		valueText:     valueText,
		orientation:   axOrientation(n.Orientation),
		sortDirection: axSortDirection(n.SortDirection),
		ranged:        n.Min != nil || n.Max != nil,
		press:         press,
		toggle:        toggle,
		focus:         focus,
		adjust:        adjust,
		highlightable: n.HighlightableSuggestion,
		hasSelect:     hasSelect,
		hasDeselect:   hasDeselect,
		hasSetValue:   classKind.hasSetValue(),
		classKind:     classKind,
		collection:    axCollectionOf(n, staticDocList),
		ext:           axExtAttrsOf(n),
	}
}

func resolveAXNameAndValue(n *platform.AXNode) (title, desc, value string) {
	if !n.Secure {
		value = n.Value
	}
	if axUsesTitle(n.Role) {
		return n.Label, "", value
	}
	if n.Role == "statictext" || n.Role == "text" {
		if value == "" {
			// Avoid duplicating the fallback text in AXDescription so
			// VoiceOver does not read static text twice.
			return "", "", n.Label
		}
		if n.Label != "" && n.Label != value {
			desc = n.Label
		}
		return "", desc, value
	}
	return "", n.Label, value
}

func axUsesTitle(role string) bool {
	switch role {
	case "button", "checkbox", "switch", "radio", "tab",
		"menuitem", "menuitemcheckbox", "menuitemradio",
		"link", "heading", "dialog", "alertdialog":
		return true
	default:
		return false
	}
}

func isStaticDocList(n *platform.AXNode) bool {
	if n.Role != "list" {
		return false
	}
	for _, c := range n.Children {
		if c != nil && c.Role == "listitem" {
			return true
		}
	}
	return false
}

func resolveAXRole(n *platform.AXNode, ctx axCollectionCtx, staticDocList bool) (role, subrole string) {
	role = axRoles[n.Role]
	if role == "" {
		role = "AXGroup"
	}
	subrole = axSubroles[n.Role]
	switch n.Role {
	case "region":
		if n.Label != "" {
			subrole = "AXLandmarkRegion"
		}
	case "form":
		if n.Label != "" {
			subrole = "AXLandmarkForm"
		}
	case "list":
		if staticDocList {
			subrole = "AXContentList"
		}
	case "row":
		switch ctx {
		case axCtxTable:
			subrole = "AXTableRow"
		case axCtxTreeGrid:
			subrole = "AXOutlineRow"
		case axCtxNone:
		}
	case "grid":
		if n.GridView {
			role, subrole = "AXList", "AXCollectionList"
		}
	case "gridcell":
		if n.GridView {
			role = "AXGroup"
		}
	case "button":
		if n.Checked >= 0 {
			// A toggle button, like AppKit's push on/push off NSButton.
			role, subrole = "AXCheckBox", "AXToggle"
		}
	case "combobox":
		if n.Editable {
			role = "AXComboBox" // like NSComboBox; a Select is an AXPopUpButton
		}
	case "textfield":
		if n.Multiline {
			role = "AXTextArea" // like NSTextView
		}
	}
	return role, subrole
}

func axOrientation(s string) int64 {
	switch s {
	case "vertical":
		return 1 // NSAccessibilityOrientationVertical
	case "horizontal":
		return 2 // NSAccessibilityOrientationHorizontal
	default:
		return 0 // NSAccessibilityOrientationUnknown
	}
}

func axSortDirection(s string) int64 {
	switch s {
	case "ascending":
		return 1 // NSAccessibilitySortDirectionAscending
	case "descending":
		return 2 // NSAccessibilitySortDirectionDescending
	default:
		return 0 // NSAccessibilitySortDirectionUnknown
	}
}

func axNeedsRebuild(prev axInfo, spec axNodeSpec, secure, isTable bool, tablePos axplan.CellPos) bool {
	return prev.role != spec.role || prev.subrole != spec.subrole ||
		prev.secure != secure || prev.classKind != spec.classKind ||
		(prev.table != nil) != isTable ||
		(prev.tablePos.HasRow && !tablePos.HasRow) ||
		(prev.tablePos.HasCol && !tablePos.HasCol)
}

func createAXElement(w *window, n *platform.AXNode, spec axNodeSpec) objc.ID {
	// Elements without actions use the base class so they do not advertise
	// AXPress, only adjustable ones advertise AXIncrement and AXDecrement, and
	// only text fields the text attributes.
	el := send(spec.classKind.objcClass(), "new")
	send(el, "setAccessibilityElement:", true)
	send(el, "setAccessibilityIdentifier:", nsString(n.ID))
	send(el, "setAccessibilityRole:", nsString(spec.role))
	if n.Secure {
		// Like NSSecureTextField: assistive technologies announce a secure
		// text field and get no value (the ui reports none).
		send(el, "setAccessibilitySubrole:", nsString("AXSecureTextField"))
	} else if spec.subrole != "" {
		send(el, "setAccessibilitySubrole:", nsString(spec.subrole))
	}
	send(el, "setAccessibilityWindow:", w.nsWindow)
	send(el, "setAccessibilityTopLevelUIElement:", w.nsWindow)
	if spec.classKind.hasText() {
		// Stored once so AppKit lists these attributes however it derives the
		// list; AmbiPlatformAXTextField's getters answer. The settable ones are
		// stored by NSAccessibilityElement's setters: an editable field's own
		// are an assistive technology's.
		sup := &objcSuper{receiver: el, class: clsAXTextField}
		send(el, "setAccessibilityNumberOfCharacters:", int64(0))
		msgSuperRange(sup, sel("setAccessibilitySelectedTextRange:"), nsRange{})
		msgSuperID(sup, sel("setAccessibilitySelectedTextRanges:"), send(class("NSArray"), "arrayWithObject:", axRangeValue(nsRange{})))
		send(el, "setAccessibilityVisibleCharacterRange:", nsRange{})
		send(el, "setAccessibilityInsertionPointLineNumber:", int64(0))
	}
	return el
}

func syncAXElementName(info *axInfo, wantTitle, wantDesc string) {
	if info == nil {
		return
	}
	if info.el == 0 {
		return
	}
	if info.titleUI.appliedTitle != wantTitle {
		send(info.el, "setAccessibilityTitle:", nsNullableString(wantTitle))
		info.titleUI.appliedTitle = wantTitle
	}
	if info.titleUI.appliedDesc != wantDesc {
		send(info.el, "setAccessibilityLabel:", nsNullableString(wantDesc))
		info.titleUI.appliedDesc = wantDesc
	}
}

func syncAXElementAttrs(w *window, el objc.ID, n *platform.AXNode, spec axNodeSpec, ctx axCollectionCtx, prev axInfo, existed bool, info *axInfo, contentH float64, manageTitleUI bool) {
	send(el, "setAccessibilityParent:", info.parent)
	if !manageTitleUI {
		syncAXElementName(info, spec.title, spec.desc)
	}
	if (!existed && n.Description != "") || (existed && prev.help != n.Description) {
		send(el, "setAccessibilityHelp:", nsNullableString(n.Description))
	}
	if (!existed && n.Placeholder != "") || (existed && prev.placeholder != n.Placeholder) {
		send(el, "setAccessibilityPlaceholderValue:", nsNullableString(n.Placeholder))
	}
	if (!existed && spec.valueText != "") || (existed && prev.valueText != spec.valueText) {
		send(el, "setAccessibilityValueDescription:", nsNullableString(spec.valueText))
	}
	if (!existed && spec.orientation != 0) || (existed && prev.orientation != spec.orientation) {
		send(el, "setAccessibilityOrientation:", spec.orientation)
	}
	if (!existed && spec.sortDirection != 0) || (existed && prev.sortDirection != spec.sortDirection) {
		send(el, "setAccessibilitySortDirection:", spec.sortDirection)
	}
	if !existed || prev.modal != n.Modal {
		send(el, "setAccessibilityModal:", n.Modal)
	}
	if !existed || prev.required != n.Required {
		send(el, "setAccessibilityRequired:", n.Required)
	}
	syncAXElementValue(el, n, spec, prev, existed)
	if spec.ranged || prev.ranged {
		send(el, "setAccessibilityMinValue:", axNumber(n.Min))
		send(el, "setAccessibilityMaxValue:", axNumber(n.Max))
	}
	var was axCollection
	if existed {
		was = prev.collection
	}
	syncAXCollectionAttrs(el, n, spec.subrole, ctx, info.tablePos, info.collection, was)
	send(el, "setAccessibilityEnabled:", !n.Disabled)
	msgSuperSetBool(&objcSuper{receiver: el, class: clsAXBase}, sel("setAccessibilitySelected:"), n.Selected)
	send(el, "setAccessibilityFrame:", w.screenRect(info.x, info.y, info.w, info.h, contentH))
}

// setAXElementFocused updates AXFocused from the single focus-resolution pass.
// Only AmbiPlatformAXElement subclasses override isAccessibilityFocused, so
// dispatch strictly follows classKind.isActionable rather than registry membership.
func setAXElementFocused(info *axInfo, focused bool) {
	if info == nil || info.el == 0 {
		return
	}
	if info.classKind.isActionable() {
		axRegistry.Lock()
		if r, ok := axRegistry.m[info.el]; ok {
			r.focused = focused
			axRegistry.m[info.el] = r
		}
		axRegistry.Unlock()
		return
	}
	send(info.el, "setAccessibilityFocused:", focused)
}

func setAXElementValue(el objc.ID, _ bool, v objc.ID) {
	// Bypass writable subclass setters so publishing never fabricates external
	// accessibility actions.
	msgSuperID(&objcSuper{receiver: el, class: clsAXBase}, sel("setAccessibilityValue:"), v)
}

func syncAXElementValue(el objc.ID, n *platform.AXNode, spec axNodeSpec, prev axInfo, existed bool) {
	isText := spec.classKind.hasText()
	switch {
	case isCheckableAXRole(n.Role) && n.Checked >= 0:
		if !existed || prev.checked != n.Checked {
			setAXElementValue(el, isText, send(class("NSNumber"), "numberWithInteger:", int64(n.Checked)))
		}
	case n.Role == "tab":
		if !existed || prev.selected != n.Selected {
			var v int64
			if n.Selected {
				v = 1
			}
			setAXElementValue(el, isText, send(class("NSNumber"), "numberWithInteger:", v))
		}
	case n.Role == "heading":
		syncAXHeadingValue(el, isText, spec.collection.level, prev.collection.level, existed)
	case spec.ranged:
		// Like NSSlider: a number between the bounds, which assistive
		// technologies may show as a percentage.
		if !existed || prev.value != spec.value || !prev.ranged {
			setAXElementValue(el, isText, axNumberValue(spec.value))
		}
	case spec.value != "" || prev.value != "" || isText:
		if !existed || prev.value != spec.value || prev.ranged {
			setAXElementValue(el, isText, nsString(spec.value))
		}
	case existed && isCheckableAXRole(n.Role) && prev.checked >= 0:
		setAXElementValue(el, isText, 0)
	}
}

func syncAXHeadingValue(el objc.ID, isText bool, level, prevLevel int, existed bool) {
	if level > 0 {
		if !existed || prevLevel != level {
			setAXElementValue(el, isText, send(class("NSNumber"), "numberWithInteger:", int64(level)))
		}
		return
	}
	if existed && prevLevel > 0 {
		setAXElementValue(el, isText, 0)
	}
}

func isCheckableAXRole(role string) bool {
	switch role {
	case "checkbox", "switch", "radio", "button", "menuitemcheckbox", "menuitemradio":
		return true
	default:
		return false
	}
}

func syncAXCollectionAttrs(el objc.ID, n *platform.AXNode, subrole string, ctx axCollectionCtx, tablePos axplan.CellPos, cur, was axCollection) {
	if cur == was {
		return
	}
	// Headings report level through AXValue and AXHeadingLevel, never
	// AXDisclosureLevel.
	if n.Role != "heading" && cur.level != was.level {
		send(el, "setAccessibilityDisclosureLevel:", int64(max(cur.level-1, 0)))
	}
	if cur.expanded != was.expanded {
		sup := &objcSuper{receiver: el, class: clsAXBase}
		if subrole == "AXOutlineRow" {
			msgSuperSetBool(sup, sel("setAccessibilityDisclosed:"), cur.expanded == 2)
		} else {
			msgSuperSetBool(sup, sel("setAccessibilityExpanded:"), cur.expanded == 2)
		}
	}
	tableRow := n.Role == "row" && ctx != axCtxNone && tablePos.HasRow
	if !tableRow && cur.index != was.index {
		send(el, "setAccessibilityIndex:", int64(max(cur.index-1, 0)))
	}
	if !isDarwinTableContainer(n) && cur.count != was.count {
		send(el, "setAccessibilityRowCount:", int64(max(cur.count-1, 0)))
	}
}

func syncAXRegistry(w *window, key axKey, el objc.ID, elemID uint64, n *platform.AXNode, spec axNodeSpec, existed bool, wasRegistered bool) bool {
	if !spec.needsRegistry() {
		if existed && wasRegistered {
			axRegistry.Lock()
			delete(axRegistry.m, el)
			axRegistry.Unlock()
		}
		return false
	}
	var actions []string
	if len(n.Actions) > 0 {
		actions = slices.Clone(n.Actions)
	}
	fp := axActionTarget{
		key:           key,
		el:            el,
		elemID:        elemID,
		id:            n.ID,
		role:          n.Role,
		disabled:      n.Disabled,
		readOnly:      n.ReadOnly,
		busy:          n.Busy,
		editable:      n.Editable,
		secure:        n.Secure,
		modal:         n.Modal,
		multiline:     n.Multiline,
		highlightable: n.HighlightableSuggestion,
		actions:       actions,
	}
	axRegistry.Lock()
	// Preserve the resolved focus flag on existing records so off-main readers
	// never observe a transient false before resolveAXFocus completes.
	var focused bool
	if prevRec, ok := axRegistry.m[el]; ok {
		focused = prevRec.focused
	}
	axRegistry.m[el] = axRecord{
		win:           w,
		id:            n.ID,
		target:        fp,
		press:         spec.press,
		toggle:        spec.toggle,
		focus:         spec.focus,
		adjust:        spec.adjust,
		highlightable: spec.highlightable,
		hasSelect:     spec.hasSelect,
		hasDeselect:   spec.hasDeselect,
		hasSetValue:   spec.hasSetValue,
		disabled:      n.Disabled,
		focused:       focused,
		selected:      n.Selected,
		expanded:      spec.collection.expanded,
		text:          spec.classKind.hasText(),
		editable:      spec.classKind.isEditable(),
		value:         spec.value,
		ext:           spec.ext,
	}
	axRegistry.Unlock()
	return true
}

func syncAXTabGroupTabs(el objc.ID, n *platform.AXNode, children []*platform.AXNode, kids []axKid, existed, kidsChanged bool) {
	if n.Role != "tablist" || (existed && !kidsChanged) {
		return
	}
	tabs := send(class("NSMutableArray"), "array")
	for i, c := range children {
		if k := kids[i]; c != nil && c.Role == "tab" && k.el != 0 && !k.standIn {
			send(tabs, "addObject:", k.el)
		}
	}
	send(el, "setAccessibilityTabs:", tabs)
}

func syncAXSelectedChildren(el objc.ID, n *platform.AXNode, children []*platform.AXNode, kids []axKid, prevSelected []axKey, existed bool, pub *axPublish) []axKey {
	if n.Role != "list" && n.Role != "listbox" && n.Role != "tree" && n.Role != "scrollarea" && !(n.GridView && n.Role == "grid") && len(prevSelected) == 0 {
		return nil
	}
	selected := send(class("NSMutableArray"), "array")
	var keys []axKey
	for i, c := range children {
		if k := kids[i]; c != nil && c.Selected && c.ID != "" && k.el != 0 && !k.standIn {
			send(selected, "addObject:", k.el)
			keys = append(keys, k.key)
		}
	}
	send(el, "setAccessibilitySelectedChildren:", selected)
	if existed && !slices.Equal(prevSelected, keys) {
		note := "AXSelectedChildrenChanged"
		if n.Role == "tree" {
			note = "AXSelectedRowsChanged"
		}
		pub.notes = append(pub.notes, axNote{el, note})
	}
	return keys
}

func isActiveLiveRegion(live string) bool {
	return live != "" && live != "off"
}

func axSemanticValueChanged(prev axInfo, n *platform.AXNode, spec axNodeSpec) bool {
	return prev.title != spec.title || prev.desc != spec.desc ||
		prev.value != spec.value || prev.valueText != spec.valueText ||
		prev.checked != n.Checked || (n.Role == "tab" && prev.selected != n.Selected)
}

func collectAXNotes(pub *axPublish, el objc.ID, existed bool, prev axInfo, spec axNodeSpec, valueChanged, subtreeChanged bool) {
	liveNow := isActiveLiveRegion(spec.ext.live)
	liveBefore := existed && isActiveLiveRegion(prev.ext.live)
	if liveNow && !liveBefore {
		pub.notes = append(pub.notes, axNote{el, "AXLiveRegionCreated"})
	}
	if !existed {
		return
	}
	if valueChanged {
		pub.notes = append(pub.notes, axNote{el, "AXValueChanged"})
	}
	if prev.ext.busy != spec.ext.busy {
		pub.notes = append(pub.notes, axNote{el, "AXElementBusyChanged"})
	}
	if spec.subrole == "AXOutlineRow" && prev.collection.expanded != 0 && spec.collection.expanded != 0 &&
		prev.collection.expanded != spec.collection.expanded {
		if spec.collection.expanded == 2 {
			pub.notes = append(pub.notes, axNote{el, "AXRowExpanded"})
		} else {
			pub.notes = append(pub.notes, axNote{el, "AXRowCollapsed"})
		}
	}
	if liveNow && liveBefore && (valueChanged || prev.ext.live != spec.ext.live || subtreeChanged) {
		pub.notes = append(pub.notes, axNote{el, "AXLiveRegionChanged"})
	}
}

// axElementChildren flattens a GridView's semantic row groups. AppKit
// collection lists expose their items directly, including selected items.
func axElementChildren(n *platform.AXNode) []*platform.AXNode {
	if n == nil {
		return nil
	}
	if !n.GridView || n.Role != "grid" {
		return n.Children
	}
	var cells []*platform.AXNode
	for _, row := range n.Children {
		if row == nil {
			continue
		}
		if row.Role == "row" {
			cells = append(cells, row.Children...)
		} else {
			cells = append(cells, row)
		}
	}
	return cells
}

// nsNullableString returns nil for an empty string so clearing attributes
// matches their unset state instead of masking fallback values.
func nsNullableString(s string) objc.ID {
	if s == "" {
		return 0
	}
	return nsString(s)
}

// axNumber returns an autoreleased NSNumber of v, or nil.
func axNumber(v *float64) objc.ID {
	if v == nil {
		return 0
	}
	return send(class("NSNumber"), "numberWithDouble:", *v)
}

// axNumberValue returns a range control's value: an autoreleased NSNumber,
// or nil if it is not a finite number.
func axNumberValue(value string) objc.ID {
	f, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return send(class("NSNumber"), "numberWithDouble:", f)
}

func hasAction(n *platform.AXNode, action string) bool {
	return slices.Contains(n.Actions, action)
}

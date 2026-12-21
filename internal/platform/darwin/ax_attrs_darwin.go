//go:build darwin && !ios && arm64

package darwin

import (
	"slices"
	"strconv"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// axClassKind selects the Objective-C class backing an accessibility element.
type axClassKind uint8

const (
	axClassPlain axClassKind = iota
	axClassElement
	axClassSlider
	axClassTextField
	axClassEditableText
)

func (k axClassKind) isActionable() bool { return k != axClassPlain }

func (k axClassKind) hasText() bool {
	return k == axClassTextField || k == axClassEditableText
}

func (k axClassKind) isEditable() bool { return k == axClassEditableText }

func (k axClassKind) objcClass() objc.ID {
	switch k {
	case axClassEditableText:
		return objc.ID(clsAXEditableText)
	case axClassTextField:
		return objc.ID(clsAXTextField)
	case axClassSlider:
		return objc.ID(clsAXSlider)
	case axClassElement:
		return objc.ID(clsAXElement)
	default:
		return class("NSAccessibilityElement")
	}
}

// axCollection is a node's place in a list or tree and its expanded state.
// The zero value is a new element's: index and count hold the value plus one,
// so that 0 is none.
type axCollection struct {
	expanded            int8 // 0 none, 1 collapsed, 2 expanded
	level, index, count int
}

func axCollectionOf(n *platform.AXNode) axCollection {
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
	if n.Count != nil && !n.GridView && (n.Role == "list" || n.Role == "listbox" || n.Role == "tree" || n.Role == "table" || n.Role == "grid") { // AXCollectionList uses linear item indices
		c.count = *n.Count + 1
	}
	return c
}

var axRoles = map[string]string{
	"button":     "AXButton",
	"checkbox":   "AXCheckBox",
	"textfield":  "AXTextField",
	"searchbox":  "AXTextField",
	"statictext": "AXStaticText",
	"heading":    "AXHeading",
	"list":       "AXList",
	"listbox":    "AXList",
	"row":        "AXRow",
	"option":     "AXRow",
	"grid":       "AXTable",
	"gridcell":   "AXCell",
	"tree":       "AXOutline",
	"treeitem":   "AXRow",
	"group":      "AXGroup",
	"scrollarea": "AXScrollArea",
	"window":     "AXGroup",
	"switch":     "AXCheckBox",
	"radio":      "AXRadioButton",
	"radiogroup": "AXRadioGroup",
	"slider":     "AXSlider",
	"spinbutton": "AXIncrementor",
	"image":      "AXImage",
	"combobox":   "AXPopUpButton",
	"link":       "AXLink",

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
// dialogs are AXGroup with an application dialog subrole).
var axSubroles = map[string]string{
	"searchbox":   "AXSearchField",
	"dialog":      "AXApplicationDialog",
	"alertdialog": "AXApplicationAlertDialog",
	"treeitem":    "AXOutlineRow",
}

// axNodeSpec is the resolved native representation of one AXNode.
type axNodeSpec struct {
	role, subrole string
	value         string
	ranged        bool
	press, toggle bool
	focus, adjust bool
	classKind     axClassKind
	collection    axCollection
}

func resolveAXSpec(n *platform.AXNode) axNodeSpec {
	press, toggle, focus := hasAction(n, "press"), hasAction(n, "toggle"), hasAction(n, "focus")
	adjust := hasAction(n, "increment") || hasAction(n, "decrement")
	actionable := press || toggle || focus || adjust
	text := (n.Role == "textfield" || n.Role == "searchbox") && !n.Secure && actionable && !adjust
	editable := text && hasAction(n, "set_value")

	classKind := axClassPlain
	switch {
	case editable:
		classKind = axClassEditableText
	case text:
		classKind = axClassTextField
	case adjust:
		classKind = axClassSlider
	case actionable:
		classKind = axClassElement
	}

	role, subrole := resolveAXRole(n)
	value := n.Value
	if n.Role == "statictext" && value == "" {
		value = n.Label
	}
	return axNodeSpec{
		role:       role,
		subrole:    subrole,
		value:      value,
		ranged:     n.Min != nil || n.Max != nil,
		press:      press,
		toggle:     toggle,
		focus:      focus,
		adjust:     adjust,
		classKind:  classKind,
		collection: axCollectionOf(n),
	}
}

func resolveAXRole(n *platform.AXNode) (role, subrole string) {
	role = axRoles[n.Role]
	if role == "" {
		role = "AXGroup"
	}
	subrole = axSubroles[n.Role]
	if n.GridView {
		switch n.Role {
		case "grid":
			role, subrole = "AXList", "AXCollectionList"
		case "gridcell":
			role = "AXGroup"
		}
	}
	if n.Role == "button" && n.Checked >= 0 {
		// A toggle button, like AppKit's push on/push off NSButton.
		role, subrole = "AXCheckBox", "AXToggle"
	}
	if n.Role == "combobox" && n.Editable {
		role = "AXComboBox" // like NSComboBox; a Select is an AXPopUpButton
	}
	if n.Role == "textfield" && n.Multiline {
		role = "AXTextArea" // like NSTextView
	}
	return role, subrole
}

func axNeedsRebuild(prev axInfo, spec axNodeSpec, secure bool) bool {
	return prev.role != spec.role || prev.subrole != spec.subrole ||
		prev.secure != secure || prev.classKind != spec.classKind
}

func createAXElement(w *window, n *platform.AXNode, spec axNodeSpec) objc.ID {
	// Elements without actions use the plain class so they do not advertise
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

func syncAXElementAttrs(w *window, el objc.ID, n *platform.AXNode, spec axNodeSpec, prev axInfo, existed bool, info *axInfo, contentH float64) {
	send(el, "setAccessibilityParent:", info.parent)
	if !existed || prev.label != n.Label {
		send(el, "setAccessibilityLabel:", nsString(n.Label))
	}
	if !existed || prev.help != n.Description {
		send(el, "setAccessibilityHelp:", nsString(n.Description))
	}
	if !existed || prev.placeholder != n.Placeholder {
		send(el, "setAccessibilityPlaceholderValue:", nsString(n.Placeholder))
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
	syncAXCollectionAttrs(el, n, info.collection, was)
	send(el, "setAccessibilityEnabled:", !n.Disabled)
	send(el, "setAccessibilitySelected:", n.Selected)
	if !spec.classKind.isActionable() {
		send(el, "setAccessibilityFocused:", n.Focused)
	}
	send(el, "setAccessibilityFrame:", w.screenRect(info.x, info.y, n.W, n.H, contentH))
}

func setAXElementValue(el objc.ID, isText bool, v objc.ID) {
	if isText {
		// AmbiPlatformAXEditableTextField's setter is an assistive
		// technology's edit.
		msgSuperID(&objcSuper{receiver: el, class: clsAXTextField}, sel("setAccessibilityValue:"), v)
		return
	}
	send(el, "setAccessibilityValue:", v)
}

func syncAXElementValue(el objc.ID, n *platform.AXNode, spec axNodeSpec, prev axInfo, existed bool) {
	isText := spec.classKind.hasText()
	switch {
	case isCheckableAXRole(n.Role) && n.Checked >= 0:
		if !existed || prev.checked != n.Checked {
			setAXElementValue(el, isText, send(class("NSNumber"), "numberWithInteger:", int64(n.Checked)))
		}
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

func syncAXCollectionAttrs(el objc.ID, n *platform.AXNode, cur, was axCollection) {
	if cur == was {
		return
	}
	// Like NSOutlineView rows: a level from 0, disclosed; other nodes (menu
	// buttons) are expanded.
	if cur.level != was.level {
		send(el, "setAccessibilityDisclosureLevel:", int64(max(cur.level-1, 0)))
	}
	if cur.expanded != was.expanded {
		if n.Role == "treeitem" {
			send(el, "setAccessibilityDisclosed:", cur.expanded == 2)
		} else {
			send(el, "setAccessibilityExpanded:", cur.expanded == 2)
		}
	}
	if cur.index != was.index {
		send(el, "setAccessibilityIndex:", int64(max(cur.index-1, 0)))
	}
	if cur.count != was.count {
		send(el, "setAccessibilityRowCount:", int64(max(cur.count-1, 0)))
	}
}

func syncAXRegistry(w *window, el objc.ID, n *platform.AXNode, spec axNodeSpec) {
	if !spec.classKind.isActionable() {
		return
	}
	axRegistry.Lock()
	axRegistry.m[el] = axRecord{
		win:      w,
		id:       n.ID,
		press:    spec.press,
		toggle:   spec.toggle,
		focus:    spec.focus,
		adjust:   spec.adjust,
		disabled: n.Disabled,
		focused:  n.Focused,
		text:     spec.classKind.hasText(),
		editable: spec.classKind.isEditable(),
		value:    spec.value,
	}
	axRegistry.Unlock()
}

func syncAXSelectedChildren(el objc.ID, n *platform.AXNode, children []*platform.AXNode, kids []axKid, prevSelected bool) bool {
	if n.Role != "list" && n.Role != "listbox" && n.Role != "tree" && n.Role != "scrollarea" && !(n.GridView && n.Role == "grid") && !prevSelected {
		return false
	}
	selected := send(class("NSMutableArray"), "array")
	for i, c := range children {
		if k := kids[i]; c != nil && c.Selected && c.ID != "" && k.el != 0 && !k.standIn {
			send(selected, "addObject:", k.el)
		}
	}
	send(el, "setAccessibilitySelectedChildren:", selected)
	return send(selected, "count") != 0
}

func collectAXNotes(pub *axPublish, el objc.ID, existed bool, prev axInfo, n *platform.AXNode, value string) {
	if !existed {
		return
	}
	if prev.label != n.Label || prev.value != value || prev.checked != n.Checked {
		pub.notes = append(pub.notes, axNote{el, "AXValueChanged"})
	}
	if n.Focused && !prev.focused {
		pub.notes = append(pub.notes, axNote{el, "AXFocusedUIElementChanged"})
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
		if row.Role == "row" {
			cells = append(cells, row.Children...)
		} else {
			cells = append(cells, row)
		}
	}
	return cells
}

// axNumber returns an autoreleased NSNumber of v, or nil.
func axNumber(v *float64) objc.ID {
	if v == nil {
		return 0
	}
	return send(class("NSNumber"), "numberWithDouble:", *v)
}

// axNumberValue returns a range control's value: an autoreleased NSNumber,
// or the string if it is not a number.
func axNumberValue(value string) objc.ID {
	f, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return nsString(value)
	}
	return send(class("NSNumber"), "numberWithDouble:", f)
}

func hasAction(n *platform.AXNode, action string) bool {
	return slices.Contains(n.Actions, action)
}

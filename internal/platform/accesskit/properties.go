package accesskit

import (
	"math"
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/internal/platform"
)

var roles = map[string]role{
	"window":           roleWindow,
	"button":           roleButton,
	"checkbox":         roleCheckBox,
	"switch":           roleSwitch,
	"radio":            roleRadioButton,
	"radiogroup":       roleRadioGroup,
	"statictext":       roleLabel,
	"text":             roleLabel,
	"heading":          roleHeading,
	"document":         roleDocument,
	"article":          roleArticle,
	"paragraph":        roleParagraph,
	"blockquote":       roleBlockquote,
	"code":             roleCode,
	"listbox":          roleListBox,
	"option":           roleListBoxOption,
	"listitem":         roleListItem,
	"tree":             roleTree,
	"treeitem":         roleTreeItem,
	"table":            roleTable,
	"treegrid":         roleTreeGrid,
	"grid":             roleGrid,
	"gridcell":         roleGridCell,
	"searchbox":        roleSearchInput,
	"datefield":        roleDateInput,
	"timefield":        roleTimeInput,
	"daterangefield":   roleGroup,
	"colorwell":        roleColorWell,
	"cell":             roleCell,
	"columnheader":     roleColumnHeader,
	"scrollarea":       roleScrollView,
	"slider":           roleSlider,
	"spinbutton":       roleSpinButton,
	"progressbar":      roleProgressIndicator,
	"image":            roleImage,
	"link":             roleLink,
	"tablist":          roleTabList,
	"tab":              roleTab,
	"tabpanel":         roleTabPanel,
	"toolbar":          roleToolbar,
	"separator":        roleSplitter,
	"menu":             roleMenu,
	"menuitem":         roleMenuItem,
	"menuitemcheckbox": roleMenuItemCheckBox,
	"menuitemradio":    roleMenuItemRadio,
	"menubar":          roleMenuBar,
	"dialog":           roleDialog,
	"alertdialog":      roleAlertDialog,
	"alert":            roleAlert,
	"status":           roleStatus,
	"banner":           roleBanner,
	"navigation":       roleNavigation,
	"main":             roleMain,
	"complementary":    roleComplementary,
	"contentinfo":      roleContentInfo,
	"search":           roleSearch,
}

func isTextInput(role string) bool {
	return role == "textfield" || role == "searchbox"
}

func isTableCollectionRole(r role) bool {
	return r == roleTable || r == roleTreeGrid
}

func isTableCellRole(r string) bool {
	return r == "cell" || r == "gridcell" || r == "columnheader"
}

func nodeRole(n *platform.AXNode, collection role) role {
	switch n.Role {
	case "textfield":
		switch {
		case n.Secure:
			return rolePasswordInput
		case n.Multiline:
			return roleMultilineTextInput
		default:
			return roleTextInput
		}
	case "combobox":
		if n.Editable {
			return roleEditableComboBox
		}
		return roleComboBox
	case "list":
		if isTableCollectionRole(collection) {
			return roleGenericContainer
		}
		for _, c := range n.Children {
			// Virtualized collections expose their rows directly. A
			// selectable row supports press through the UI's row click.
			// Static document lists use RoleListItem ("listitem"), which must
			// never promote the enclosing list to roleListBox even when an
			// item contains interactive controls.
			if c != nil && c.Role == "row" && (c.Selected || hasAction(c, "press") || hasAction(c, "select")) {
				return roleListBox
			}
		}
		return roleList
	case "row":
		switch collection {
		case roleList:
			return roleListItem
		case roleListBox:
			return roleListBoxOption
		default:
			return roleRow
		}
	case "group":
		if n.Label != "" || n.Count != nil {
			return roleGroup
		}
	case "region":
		if n.Label != "" {
			return roleRegion
		}
	case "form":
		if n.Label != "" {
			return roleForm
		}
	}
	if r, ok := roles[n.Role]; ok {
		return r
	}
	return roleGenericContainer
}

var (
	boolValues   = [...]*bool{new(false), new(true)}
	toggleValues = [...]uint8{0, 1, 2}
	popupValues  = map[string]*popupKind{
		"menu": new(popupMenu), "listbox": new(popupListbox), "dialog": new(popupDialog),
	}
	orientationValues = map[string]*orientation{
		"horizontal": new(orientationHorizontal),
		"vertical":   new(orientationVertical),
	}
	sortDirectionValues = map[string]*sortDirection{
		"ascending":  new(sortDirectionAscending),
		"descending": new(sortDirectionDescending),
	}
	liveValues = map[string]*live{
		"off":       new(liveOff),
		"polite":    new(livePolite),
		"assertive": new(liveAssertive),
	}
)

func describe(id uint64, source *platform.AXNode, b rect, collection collectionContext) node {
	n := node{
		id: id, role: nodeRole(source, collection.role), bounds: b,
		label: source.Label, description: source.Description, placeholder: source.Placeholder,
		disabled: source.Disabled, busy: source.Busy, modal: source.Modal, required: source.Required, invalid: source.Invalid,
		expanded: source.Expanded, level: source.Level, setSize: source.Count,
		multiselectable: source.Multiselectable, live: liveValues[source.Live], liveAtomic: source.LiveAtomic,
	}
	if source.Orientation != "" {
		n.orientation = orientationValues[source.Orientation]
	}
	if source.SortDirection != "" {
		n.sortDirection = sortDirectionValues[source.SortDirection]
	}
	if source.HasPopup != "" {
		n.hasPopup = popupValues[source.HasPopup]
	}
	if id == rootID {
		n.role = roleWindow
	}
	// AccessKit's position_in_set is zero-based; platform adapters convert it to
	// 1-based ARIA/UIA/AT-SPI indices.
	n.positionInSet = explicitCoordinate(source.Index)
	if source.Checked >= 0 && int(source.Checked) < len(toggleValues) {
		n.toggled = &toggleValues[source.Checked]
	}
	if source.Selected {
		n.selected = boolValues[1]
	} else {
		switch n.role {
		case roleListBoxOption, roleRow, roleTreeItem, roleTab:
			n.selected = boolValues[0]
		case roleGridCell:
			if collection.role == roleGrid || source.GridView {
				n.selected = boolValues[0]
			}
		}
	}
	numeric := numberRole(n.role, source)
	if numeric {
		n.minNumericValue, n.maxNumericValue = source.Min, source.Max
	}
	if !source.Secure {
		n.value = source.ValueText
		if numeric {
			if value, err := strconv.ParseFloat(source.Value, 64); err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) {
				n.numericValue = &value
			}
		} else if n.value == "" {
			n.value = source.Value
		}
	}
	n.readOnly = source.ReadOnly || ((isTextInput(source.Role) || n.role == roleSpinButton || n.role == roleDateInput ||
		n.role == roleTimeInput || n.role == roleColorWell || source.Role == "daterangefield") && !hasAction(source, "set_value"))
	if !source.Disabled {
		n.actions = nodeActions(source)
	} else if hasAction(source, "focus") {
		n.actions = []action{actionFocus}
	}
	return n
}

func numberRole(r role, n *platform.AXNode) bool {
	switch r {
	case roleSlider, roleSpinButton, roleProgressIndicator:
		return true
	case roleSplitter:
		return n.Min != nil || n.Max != nil
	}
	return false
}

func hasAction(n *platform.AXNode, name string) bool {
	return slices.Contains(n.Actions, name)
}

func nodeActions(n *platform.AXNode) []action {
	var actions []action
	for _, a := range n.Actions {
		switch a {
		case "press", "toggle", "select":
			if !slices.Contains(actions, actionClick) {
				actions = append(actions, actionClick)
			}
		case "focus":
			actions = append(actions, actionFocus)
		case "increment":
			actions = append(actions, actionIncrement)
		case "decrement":
			actions = append(actions, actionDecrement)
		case "set_value":
			if !isTextInput(n.Role) && !n.Secure {
				actions = append(actions, actionSetValue)
			}
		case "expand", "collapse":
			// Both directions must be understood by callers. Only the
			// request that would change the state will reach the handler.
			if n.Expanded != nil && !slices.Contains(actions, actionExpand) {
				actions = append(actions, actionExpand, actionCollapse)
			}
		}
	}
	return actions
}

package core

// SemanticRole identifies the accessibility and inspection role of a node.
type SemanticRole string

const (
	// RoleNone indicates no explicit semantic role.
	RoleNone SemanticRole = ""
	// RoleGroup identifies a generic container group.
	RoleGroup SemanticRole = "group"
	// RoleText identifies static text content.
	RoleText SemanticRole = "statictext"
	// RoleWindow identifies a top-level window.
	RoleWindow SemanticRole = "window"

	// Interactive and form control roles.
	RoleButton         SemanticRole = "button"
	RoleCheckbox       SemanticRole = "checkbox"
	RoleSwitch         SemanticRole = "switch"
	RoleRadio          SemanticRole = "radio"
	RoleRadioGroup     SemanticRole = "radiogroup"
	RoleTextField      SemanticRole = "textfield"
	RoleSearchBox      SemanticRole = "searchbox"
	RoleComboBox       SemanticRole = "combobox"
	RoleSlider         SemanticRole = "slider"
	RoleSpinButton     SemanticRole = "spinbutton"
	RoleProgressBar    SemanticRole = "progressbar"
	RoleLink           SemanticRole = "link"
	RoleDateField      SemanticRole = "datefield"
	RoleTimeField      SemanticRole = "timefield"
	RoleDateRangeField SemanticRole = "daterangefield"
	RoleColorWell      SemanticRole = "colorwell"

	// Collection, table, and tree roles.
	RoleList         SemanticRole = "list"
	RoleListBox      SemanticRole = "listbox"
	RoleListItem     SemanticRole = "listitem"
	RoleRow          SemanticRole = "row"
	RoleOption       SemanticRole = "option"
	RoleTree         SemanticRole = "tree"
	RoleTreeItem     SemanticRole = "treeitem"
	RoleTable        SemanticRole = "table"
	RoleTreeGrid     SemanticRole = "treegrid"
	RoleGrid         SemanticRole = "grid"
	RoleGridCell     SemanticRole = "gridcell"
	RoleCell         SemanticRole = "cell"
	RoleColumnHeader SemanticRole = "columnheader"
	RoleScrollArea   SemanticRole = "scrollarea"

	// Navigation, menu, tab, toolbar, overlay, and status roles.
	RoleTabList          SemanticRole = "tablist"
	RoleTab              SemanticRole = "tab"
	RoleTabPanel         SemanticRole = "tabpanel"
	RoleToolbar          SemanticRole = "toolbar"
	RoleSeparator        SemanticRole = "separator"
	RoleMenu             SemanticRole = "menu"
	RoleMenuItem         SemanticRole = "menuitem"
	RoleMenuItemCheckbox SemanticRole = "menuitemcheckbox"
	RoleMenuItemRadio    SemanticRole = "menuitemradio"
	RoleMenuBar          SemanticRole = "menubar"
	RoleDialog           SemanticRole = "dialog"
	RoleAlertDialog      SemanticRole = "alertdialog"
	RoleAlert            SemanticRole = "alert"
	RoleStatus           SemanticRole = "status"
	RoleTooltip          SemanticRole = "tooltip"
	RoleImage            SemanticRole = "image"
	RoleWebView          SemanticRole = "webview"

	// Document and WAI-ARIA 1.2 landmark roles.
	RoleHeading       SemanticRole = "heading"
	RoleDocument      SemanticRole = "document"
	RoleArticle       SemanticRole = "article"
	RoleParagraph     SemanticRole = "paragraph"
	RoleBlockquote    SemanticRole = "blockquote"
	RoleCode          SemanticRole = "code"
	RoleBanner        SemanticRole = "banner"
	RoleNavigation    SemanticRole = "navigation"
	RoleMain          SemanticRole = "main"
	RoleComplementary SemanticRole = "complementary"
	RoleContentInfo   SemanticRole = "contentinfo"
	RoleRegion        SemanticRole = "region"
	RoleForm          SemanticRole = "form"
	RoleSearch        SemanticRole = "search"
)

// TriState encodes a three-valued checkable state (false, true, mixed) or unset.
type TriState uint8

const (
	// TriStateUnset indicates the node is not checkable.
	TriStateUnset TriState = iota
	// TriStateFalse indicates an unchecked state.
	TriStateFalse
	// TriStateTrue indicates a checked state.
	TriStateTrue
	// TriStateMixed indicates an indeterminate / mixed checked state.
	TriStateMixed
)

// String returns the canonical string name of s.
func (s TriState) String() string {
	switch s {
	case TriStateUnset:
		return ""
	case TriStateFalse:
		return "false"
	case TriStateTrue:
		return "true"
	case TriStateMixed:
		return "mixed"
	default:
		return ""
	}
}

func (s TriState) valid() bool {
	return s <= TriStateMixed
}

func (s TriState) axChecked() int8 {
	switch s {
	case TriStateFalse:
		return 0
	case TriStateTrue:
		return 1
	case TriStateMixed:
		return 2
	default:
		return -1
	}
}

// PopupKind identifies the kind of popup opened by a trigger control.
type PopupKind uint8

const (
	// PopupNone indicates no popup is associated with the node.
	PopupNone PopupKind = iota
	// PopupMenu indicates a menu popup.
	PopupMenu
	// PopupListbox indicates a listbox popup.
	PopupListbox
	// PopupDialog indicates a dialog popup.
	PopupDialog
)

// String returns the canonical ARIA popup token for k.
func (k PopupKind) String() string {
	switch k {
	case PopupNone:
		return ""
	case PopupMenu:
		return "menu"
	case PopupListbox:
		return "listbox"
	case PopupDialog:
		return "dialog"
	default:
		return ""
	}
}

func (k PopupKind) valid() bool {
	return k <= PopupDialog
}

// SortDirection identifies the sort order of a column header or grid column.
type SortDirection uint8

const (
	// SortNone indicates no active sort direction.
	SortNone SortDirection = iota
	// SortAscending indicates ascending sort order.
	SortAscending
	// SortDescending indicates descending sort order.
	SortDescending
)

// String returns the canonical ARIA sort token for d.
func (d SortDirection) String() string {
	switch d {
	case SortNone:
		return ""
	case SortAscending:
		return "ascending"
	case SortDescending:
		return "descending"
	default:
		return ""
	}
}

func (d SortDirection) valid() bool {
	return d <= SortDescending
}

// LivePoliteness controls how assistive technologies announce live region updates
// and imperative announcements.
type LivePoliteness uint8

const (
	// LiveUnset inherits role default politeness (or none).
	LiveUnset LivePoliteness = iota
	// LiveOff suppresses live announcements for the region.
	LiveOff
	// LivePolite queues announcements until speech is idle.
	LivePolite
	// LiveAssertive interrupts ongoing speech for urgent updates.
	LiveAssertive
)

// String returns the canonical ARIA live token for l.
func (l LivePoliteness) String() string {
	switch l {
	case LiveUnset:
		return ""
	case LiveOff:
		return "off"
	case LivePolite:
		return "polite"
	case LiveAssertive:
		return "assertive"
	default:
		return ""
	}
}

func (l LivePoliteness) valid() bool {
	return l <= LiveAssertive
}

// SemanticOrientation identifies the layout orientation of a widget such as a
// slider, toolbar, tablist, or separator.
type SemanticOrientation uint8

const (
	// OrientationUnset indicates no explicit orientation.
	OrientationUnset SemanticOrientation = iota
	// OrientationHorizontal indicates horizontal orientation.
	OrientationHorizontal
	// OrientationVertical indicates vertical orientation.
	OrientationVertical
)

// String returns the canonical ARIA orientation token for o.
func (o SemanticOrientation) String() string {
	switch o {
	case OrientationUnset:
		return ""
	case OrientationHorizontal:
		return "horizontal"
	case OrientationVertical:
		return "vertical"
	default:
		return ""
	}
}

func (o SemanticOrientation) valid() bool {
	return o <= OrientationVertical
}

func isToggleSemanticRole(role SemanticRole) bool {
	switch role {
	case RoleCheckbox, RoleSwitch, RoleRadio, RoleMenuItemCheckbox, RoleMenuItemRadio:
		return true
	default:
		return false
	}
}

// isFormToggleSemanticRole identifies form toggle controls whose Enter key
// must bubble to enclosing Form/L3 handlers instead of toggling via L2 (DE-1=A).
// Menu item checkboxes/radios intentionally remain activatable by both Enter and Space.
func isFormToggleSemanticRole(role SemanticRole) bool {
	switch role {
	case RoleCheckbox, RoleSwitch, RoleRadio:
		return true
	default:
		return false
	}
}

func isLabelTextControlRole(role SemanticRole) bool {
	switch role {
	case RoleButton,
		RoleCheckbox,
		RoleSwitch,
		RoleRadio,
		RoleLink,
		RoleTab,
		RoleMenuItem,
		RoleMenuItemCheckbox,
		RoleMenuItemRadio,
		RoleCell,
		RoleGridCell,
		RoleColumnHeader,
		RoleHeading,
		RoleTreeItem,
		RoleOption,
		RoleRow:
		return true
	default:
		return false
	}
}

func effectiveLivePoliteness(role SemanticRole, declared LivePoliteness) LivePoliteness {
	if declared != LiveUnset {
		return declared
	}
	switch role {
	case RoleAlert:
		return LiveAssertive
	case RoleStatus:
		return LivePolite
	default:
		return LiveUnset
	}
}

func defaultSemanticRole(kind nodeKind) SemanticRole {
	switch kind {
	case kindText:
		return RoleText
	case kindTextLink:
		return RoleLink
	case kindEditableText:
		return RoleTextField
	case kindDiv, kindOverflowRow, kindPinnedRow, kindComponent, kindFunc, kindScrollView, kindVirtualScroll, kindCanvas, kindLayoutBuilder:
		return RoleGroup
	case kindErrorBoundary, kindOverlay:
		return RoleNone
	default:
		return RoleNone
	}
}

func declaredSemanticRole(n *RenderNode) SemanticRole {
	if n == nil || n.cold == nil || n.cold.semantics == nil {
		return RoleNone
	}
	sp := &n.cold.semantics.spec
	if sp.role != RoleNone {
		return sp.role
	}
	if sp.headingLevel >= 1 && sp.headingLevel <= 6 {
		return RoleHeading
	}
	return RoleNone
}

// exportSemanticRole returns the role used by Phase 4b semantic export and
// anonymous container splicing. Anonymous Div and transparent hosts without
// explicit semantics return RoleNone so they can be spliced.
func exportSemanticRole(n *RenderNode) SemanticRole {
	if n == nil {
		return RoleNone
	}
	if r := declaredSemanticRole(n); r != RoleNone {
		return r
	}
	switch n.kind {
	case kindText:
		return RoleText
	case kindTextLink:
		return RoleLink
	case kindEditableText:
		return RoleTextField
	default:
		return RoleNone
	}
}

// inspectSemanticRole returns the role reported by Window.inspectNode,
// preserving defaultSemanticRole(geomNode.kind) fallback when no explicit
// semantics role is declared on either the target or its geometry node.
func inspectSemanticRole(n, geomNode *RenderNode) SemanticRole {
	if r := declaredSemanticRole(n); r != RoleNone {
		return r
	}
	if geomNode != nil && geomNode != n {
		if r := declaredSemanticRole(geomNode); r != RoleNone {
			return r
		}
	}
	if geomNode != nil {
		return defaultSemanticRole(geomNode.kind)
	}
	if n != nil {
		return defaultSemanticRole(n.kind)
	}
	return RoleNone
}

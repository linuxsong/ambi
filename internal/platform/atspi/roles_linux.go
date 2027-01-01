//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

const maxTreeDepth = 256

type treeParentCtx struct {
	collectionRole Role
	rawRole        string
	inTable        bool
	inGrid         bool
	tableNodeID    uint64
	tablePlan      *axplan.TablePlan
	headerRows     map[*platform.AXNode]bool
	inTableRow     bool
	rowPos         axplan.CellPos
	tableBuilder   *pubTable
	colSeq         *int
	setSize        *int
	live           liveContext
}

type liveContext struct {
	hasLive bool
	mode    string // "polite" or "assertive"
	atomic  bool
}

// shouldFlattenGroup reports whether a non-root anonymous group may be elided
// from the AT-SPI2 tree. All six semantic preservation guards must be clear.
func shouldFlattenGroup(n *platform.AXNode, isRoot bool) bool {
	if isRoot || n == nil || n.Role != "group" || n.Label != "" || n.Count != nil {
		return false
	}
	if n.Focused || n.ActiveDescendantID != "" {
		return false
	}
	if n.Live != "" || n.LiveAtomic {
		return false
	}
	if n.Scroller || n.Description != "" {
		return false
	}
	if (!n.Disabled && len(n.Actions) > 0) || axplan.HasAction(n, "focus") {
		return false
	}
	if n.Modal || n.Busy || n.Invalid {
		return false
	}
	return true
}

func isTablePassthrough(tp *axplan.TablePlan, n *platform.AXNode) bool {
	if tp == nil || n == nil {
		return false
	}
	if n == tp.DataList {
		return true
	}
	if _, ok := tp.Wrappers[n]; !ok {
		return false
	}
	return n.Role != "group" || shouldFlattenGroup(n, false)
}

func isRetainedTableWrapper(tp *axplan.TablePlan, n *platform.AXNode) bool {
	if tp == nil || n == nil || n.Role != "group" {
		return false
	}
	if _, ok := tp.Wrappers[n]; !ok {
		return false
	}
	return !shouldFlattenGroup(n, false)
}

func planTablePtr(n *platform.AXNode) *axplan.TablePlan {
	if n == nil || !axplan.IsTableContainerRole(n.Role) {
		return nil
	}
	plan := axplan.PlanTable(n)
	return &plan
}

var staticRoleMap = map[string]struct {
	role    Role
	xmlRole string
}{
	"window":           {role: RoleFrame},
	"group":            {role: RolePanel},
	"scrollarea":       {role: RoleScrollPane},
	"tablist":          {role: RolePageTabList},
	"tab":              {role: RolePageTab},
	"tabpanel":         {role: RolePanel, xmlRole: "tabpanel"},
	"checkbox":         {role: RoleCheckBox},
	"switch":           {role: RoleToggleButton, xmlRole: "switch"},
	"radio":            {role: RoleRadioButton},
	"radiogroup":       {role: RolePanel, xmlRole: "radiogroup"},
	"link":             {role: RoleLink},
	"image":            {role: RoleImage},
	"statictext":       {role: RoleLabel},
	"text":             {role: RoleLabel},
	"combobox":         {role: RoleComboBox},
	"datefield":        {role: RoleEntry, xmlRole: "datefield"},
	"timefield":        {role: RoleEntry, xmlRole: "timefield"},
	"daterangefield":   {role: RolePanel},
	"colorwell":        {role: RoleButton, xmlRole: "colorwell"},
	"slider":           {role: RoleSlider},
	"spinbutton":       {role: RoleSpinButton},
	"progressbar":      {role: RoleProgressBar},
	"separator":        {role: RoleSeparator},
	"listbox":          {role: RoleListBox},
	"option":           {role: RoleListItem},
	"tree":             {role: RoleTree},
	"treeitem":         {role: RoleTreeItem},
	"table":            {role: RoleTable},
	"treegrid":         {role: RoleTreeTable},
	"grid":             {role: RoleTable},
	"cell":             {role: RoleTableCell},
	"gridcell":         {role: RoleTableCell},
	"columnheader":     {role: RoleColumnHeader},
	"menubar":          {role: RoleMenuBar},
	"menu":             {role: RoleMenu},
	"menuitem":         {role: RoleMenuItem},
	"menuitemcheckbox": {role: RoleCheckMenuItem},
	"menuitemradio":    {role: RoleRadioMenuItem},
	"toolbar":          {role: RoleToolBar},
	"dialog":           {role: RoleDialog},
	"alertdialog":      {role: RoleDialog, xmlRole: "alertdialog"},
	"alert":            {role: RoleNotification},
	"status":           {role: RoleStatusBar, xmlRole: "status"},
	"heading":          {role: RoleHeading},
	"document":         {role: RoleDocumentFrame},
	"article":          {role: RoleArticle},
	"paragraph":        {role: RoleParagraph},
	"blockquote":       {role: RoleBlockQuote},
	"code":             {role: RoleStatic, xmlRole: "code"},
	"listitem":         {role: RoleListItem},
	"banner":           {role: RoleLandmark, xmlRole: "banner"},
	"navigation":       {role: RoleLandmark, xmlRole: "navigation"},
	"main":             {role: RoleLandmark, xmlRole: "main"},
	"complementary":    {role: RoleLandmark, xmlRole: "complementary"},
	"contentinfo":      {role: RoleLandmark, xmlRole: "contentinfo"},
	"search":           {role: RoleLandmark, xmlRole: "search"},
}

// mapRole maps an AXNode to its fixed at-spi2-core 2.52 baseline Role and
// optional xml-roles attribute value (ADR-135 §3.4, D4603).
func mapRole(n *platform.AXNode, isRoot bool, pctx treeParentCtx) (Role, string) {
	if isRoot {
		return RoleFrame, ""
	}
	switch n.Role {
	case "button":
		if axplan.NormalizeChecked("button", n.Checked) >= 0 {
			return RoleToggleButton, ""
		}
		return RoleButton, ""
	case "textfield":
		if n.Secure {
			return RolePasswordText, ""
		}
		return RoleEntry, ""
	case "searchbox":
		if n.Secure {
			return RolePasswordText, ""
		}
		return RoleEntry, "searchbox"
	case "list":
		if axplan.IsInteractiveList(n) {
			return RoleListBox, ""
		}
		return RoleList, ""
	case "row":
		if pctx.inTable {
			return RoleTableRow, ""
		}
		return RoleListItem, ""
	case "region", "form":
		if n.Label != "" {
			return RoleLandmark, n.Role
		}
		return RolePanel, ""
	}
	if entry, ok := staticRoleMap[n.Role]; ok {
		return entry.role, entry.xmlRole
	}
	return RolePanel, ""
}

// roleName returns the at-spi2-core 2.52 baseline role name for all 47 locked
// Role constants (e.g. RoleButton reports "push button").
func roleName(r Role) string {
	if name, ok := roleNames[r]; ok {
		return name
	}
	return "unknown"
}

var roleNames = map[Role]string{
	RoleInvalid:       "invalid",
	RoleCheckBox:      "check box",
	RoleCheckMenuItem: "check menu item",
	RoleColumnHeader:  "column header",
	RoleComboBox:      "combo box",
	RoleDialog:        "dialog",
	RoleFrame:         "frame",
	RoleImage:         "image",
	RoleLabel:         "label",
	RoleList:          "list",
	RoleListItem:      "list item",
	RoleMenu:          "menu",
	RoleMenuBar:       "menu bar",
	RoleMenuItem:      "menu item",
	RolePageTab:       "page tab",
	RolePageTabList:   "page tab list",
	RolePanel:         "panel",
	RolePasswordText:  "password text",
	RoleProgressBar:   "progress bar",
	RoleButton:        "push button",
	RoleRadioButton:   "radio button",
	RoleRadioMenuItem: "radio menu item",
	RoleScrollPane:    "scroll pane",
	RoleSeparator:     "separator",
	RoleSlider:        "slider",
	RoleSpinButton:    "spin button",
	RoleStatusBar:     "status bar",
	RoleTable:         "table",
	RoleTableCell:     "table cell",
	RoleToggleButton:  "toggle button",
	RoleToolBar:       "tool bar",
	RoleTree:          "tree",
	RoleTreeTable:     "tree table",
	RoleParagraph:     "paragraph",
	RoleApplication:   "application",
	RoleEntry:         "entry",
	RoleDocumentFrame: "document frame",
	RoleHeading:       "heading",
	RoleLink:          "link",
	RoleTableRow:      "table row",
	RoleTreeItem:      "tree item",
	RoleListBox:       "list box",
	RoleNotification:  "notification",
	RoleBlockQuote:    "block quote",
	RoleArticle:       "article",
	RoleLandmark:      "landmark",
	RoleStatic:        "static",
}

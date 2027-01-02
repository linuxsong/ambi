package web

import (
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

type axCtx uint8

const (
	axCtxNone axCtx = iota
	axCtxList
	axCtxListbox
	axCtxTable
	axCtxTreeGrid
	axCtxGrid
)

func isTableCtx(ctx axCtx) bool {
	return ctx == axCtxTable || ctx == axCtxTreeGrid || ctx == axCtxGrid
}

func isInteractiveGridCtx(ctx axCtx, tableElevated bool) bool {
	return ctx == axCtxTreeGrid || ctx == axCtxGrid || (ctx == axCtxTable && tableElevated)
}

type axKey struct {
	semanticID string
	parentID   uint32
	idx        int
}

type axClip struct {
	rect   axplan.Rect
	active bool
}

type axTablePlan struct {
	dataList                 *platform.AXNode
	wrappers                 map[*platform.AXNode]axplan.TableWrapperKind
	rowPos                   map[*platform.AXNode]axplan.CellPos
	rowCount                 int
	colCount                 int
	elevated                 bool
	focusActiveID            string
	dataListFocused          bool
	dataListMultiselectable  bool
	dataListActiveDescendant string
}

type axActionFP struct {
	role          string
	origRole      string
	tableElevated bool
	listElevated  bool
	actionsKey    string
	semanticID    string
	secure        bool
	readOnly      bool
	disabled      bool
	busy          bool
	editable      bool
	multiline     bool
	checked       int8
	selected      bool
	expanded      uint8 // 0=nil, 1=false, 2=true
	highlightable bool
	isModal       bool
	hasMin        bool
	minVal        float64
	hasMax        bool
	maxVal        float64
	focusProxyID  string
	hasChildren   bool
}

type axRenderSpec struct {
	role               string
	tag                string // "div" or "input"
	text               string
	textTruncated      bool
	scroller           bool
	proxyActiveDescID  string
	focusable          bool
	useRangeInput      bool
	rangeMin           float64
	rangeMax           float64
	rangeValue         float64
	attrs              map[string]string
	winX, winY         float32
	w, h               float32
	isModal            bool
	isFocused          bool
	disabled           bool
	canSetValue        bool
	textBridgeEligible bool
	focusProxyID       string
	actionFP           axActionFP
}

type axEntry struct {
	id                   uint32
	key                  axKey
	source               *platform.AXNode
	semanticID           string
	parentID             uint32
	origRole             string
	role                 string
	tag                  string
	scroller             bool
	dx, dy               float32
	clip                 axClip
	collection           axCtx
	tablePos             axplan.CellPos
	isDataList           bool
	tableWrap            axplan.TableWrapperKind
	tableElevated        bool
	depth                int
	winX, winY, w, h     float32
	childIDs             []uint32
	activeDescSemanticID string
	activeDescNodeID     uint32
	ownsIDs              []uint32
	controlsIDs          []uint32
	focusProxyID         string
	actions              []string
	highlightable        bool
	selected             bool
	expanded             *bool
	disabled             bool
	canSetValue          bool
	textBridgeEligible   bool
	isModal              bool
	focusable            bool
	useRangeInput        bool
	rangeMin             float64
	rangeMax             float64
	rangeValue           float64
	text                 string
	attrs                map[string]string
	rel                  axRelState
	actionFP             axActionFP
	actionEpoch          uint32
	gen                  uint64
	skippedAtGen         uint64
	subtreeCount         uint32
	subtreeComplete      bool
	subtreeFocusID       uint32
	subtreeModalID       uint32
	lastSentSig          string
}

type axRelState struct {
	// Input snapshot written strictly by applyEntrySpec (immutable during post-pass):
	labelledBySemanticIDs  []string
	describedBySemanticIDs []string
	rawLabel               string
	rawDesc                string
	labelFromRelation      bool // exact copy of AXNode.LabelFromRelation (NEVER cleared for statictext/text)
	descFromRelation       bool
	textTruncated          bool
	hasDOMChildren         bool // exact copy of len(childIDs) > 0

	// Resolved DOM ID output written EXCLUSIVELY by resolveLabelDescRelations (PS1 == 0):
	labelledByIDs  []uint32
	describedByIDs []uint32
}

type axPatchUpsert struct {
	id               uint32
	parentID         uint32
	tag              string
	role             string
	text             string
	scroller         bool
	actionEpoch      uint32
	winX, winY, w, h float32
	focusable        bool
	disabled         bool
	isModal          bool
	useRangeInput    bool
	rangeMin         float64
	rangeMax         float64
	rangeValue       float64
	attrs            map[string]string
	childIDs         []uint32
	ownsIDs          []uint32
	controlsIDs      []uint32
	activeDescID     uint32
	labelledByIDs    []uint32
	describedByIDs   []uint32
}

type axPatch struct {
	patchSeq          uint64
	fullReset         bool
	focusNodeID       uint32
	modalNodeID       uint32
	textBridgeNodeID  uint32
	textBridgeLinkSeq uint64
	upserts           []axPatchUpsert
	removes           []uint32
}

// webAXState owns the Worker-side incremental semantic mirror for a Web window
// (ADR-084 stage 4A-1/4A-2, SSOT rows 1 & 2). It has zero dependency on syscall/js.
type webAXState struct {
	active         bool
	activating     bool
	needsFullReset bool
	pendingClear   bool

	root                   *platform.AXNode
	byKey                  map[axKey]*axEntry
	byID                   map[uint32]*axEntry
	bySemanticID           map[string]*axEntry
	activeDescOwners       map[uint32]struct{}
	relationOwners         map[uint32]struct{}
	nextNodeID             uint32
	patchSeq               uint64
	textBridgeLinkSeq      uint64
	lastSentTextLinkNodeID uint32
	curGen                 uint64
	focusNodeID            uint32
	modalNodeID            uint32
	lastSentFocusID        uint32
	lastSentModalID        uint32
}

func (s *webAXState) ensureMaps() {
	if s.byKey == nil {
		s.byKey = make(map[axKey]*axEntry)
		s.byID = make(map[uint32]*axEntry)
		s.bySemanticID = make(map[string]*axEntry)
		s.activeDescOwners = make(map[uint32]struct{})
		s.relationOwners = make(map[uint32]struct{})
	}
}

func (s *webAXState) clearTree() {
	s.byKey = nil
	s.byID = nil
	s.bySemanticID = nil
	s.activeDescOwners = nil
	s.relationOwners = nil
	s.focusNodeID = 0
	s.modalNodeID = 0
	s.lastSentFocusID = 0
	s.lastSentModalID = 0
}

// deactivate clears the semantic mirror without resetting monotonic watermarks
// (patchSeq, textBridgeLinkSeq, lastSentTextLinkNodeID, curGen, nextNodeID)
// across deactivate/reactivate cycles.
func (s *webAXState) deactivate() {
	s.clearTree()
	s.root = nil
	s.active = false
	s.activating = false
	s.needsFullReset = false
	s.pendingClear = false
}

func (s *webAXState) beginActivate() bool {
	if s.active || s.activating || s.patchSeq >= maxSafeJSInt || s.textBridgeLinkSeq >= maxSafeJSInt {
		return false
	}
	s.activating = true
	s.active = true
	s.needsFullReset = true
	return true
}

func (s *webAXState) finishActivate() {
	s.activating = false
}

func (s *webAXState) stageRoot(root *platform.AXNode, presentable bool) bool {
	s.root = root
	if !presentable {
		s.needsFullReset = root != nil
		s.pendingClear = root == nil
		return false
	}
	return true
}

func (s *webAXState) stageReset() {
	s.needsFullReset = s.root != nil
	s.pendingClear = s.root == nil
}

func (s *webAXState) consumePendingClear() bool {
	if !s.pendingClear {
		return false
	}
	s.pendingClear = false
	s.clearTree()
	return true
}

func (s *webAXState) allocNodeID() (uint32, bool) {
	if s.nextNodeID >= math.MaxUint32-1 {
		return 0, false
	}
	s.nextNodeID++
	return s.nextNodeID, true
}

func (s *webAXState) nextPatchSeq() (uint64, bool) {
	if s.patchSeq >= maxSafeJSInt-1 {
		return 0, false
	}
	s.patchSeq++
	return s.patchSeq, true
}

func (s *webAXState) terminalPatchSeq() (uint64, bool) {
	if s.patchSeq >= maxSafeJSInt {
		return 0, false
	}
	s.patchSeq = maxSafeJSInt
	return s.patchSeq, true
}

func (s *webAXState) peekTextBridgeLink(wantID uint32) (nodeID uint32, linkSeq uint64, overflow bool) {
	if wantID == s.lastSentTextLinkNodeID {
		return wantID, s.textBridgeLinkSeq, false
	}
	if s.textBridgeLinkSeq >= maxSafeJSInt-1 {
		return 0, maxSafeJSInt, true
	}
	return wantID, s.textBridgeLinkSeq + 1, false
}

func (s *webAXState) advanceTextBridgeLink(wantID uint32) (uint64, bool) {
	if wantID == s.lastSentTextLinkNodeID {
		return s.textBridgeLinkSeq, true
	}
	if s.textBridgeLinkSeq >= maxSafeJSInt-1 {
		return 0, false
	}
	s.textBridgeLinkSeq++
	s.lastSentTextLinkNodeID = wantID
	return s.textBridgeLinkSeq, true
}

func (s *webAXState) commitTextBridgeLink(wantID uint32, linkSeq uint64) {
	if linkSeq > s.textBridgeLinkSeq {
		s.textBridgeLinkSeq = linkSeq
	}
	s.lastSentTextLinkNodeID = wantID
}

func (s *webAXState) commitTerminalTextBridgeLink() uint64 {
	s.textBridgeLinkSeq = maxSafeJSInt
	s.lastSentTextLinkNodeID = 0
	return maxSafeJSInt
}

func (s *webAXState) markAncestorsDirty(dirty map[uint32]struct{}, parentID uint32) {
	for pid := parentID; pid != 0; {
		if _, already := dirty[pid]; already {
			return
		}
		dirty[pid] = struct{}{}
		e := s.byID[pid]
		if e == nil {
			return
		}
		pid = e.parentID
	}
}

func isFinite64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func hasAnyAXAction(n *platform.AXNode, names ...string) bool {
	if n == nil {
		return false
	}
	for _, name := range names {
		if axplan.HasAction(n, name) {
			return true
		}
	}
	return false
}

func isRangeARIARole(role string, n *platform.AXNode) bool {
	switch role {
	case "slider", "progressbar", "spinbutton", "meter", "scrollbar":
		return true
	case "separator":
		return n.Min != nil || n.Max != nil
	default:
		return false
	}
}

func isPopupContainerRole(role string) bool {
	switch role {
	case "listbox", "menu", "tree", "grid", "treegrid", "dialog":
		return true
	default:
		return false
	}
}

func isFocusableARIARole(role string) bool {
	switch role {
	case "button", "link", "checkbox", "switch", "radio", "tab",
		"menuitem", "menuitemcheckbox", "menuitemradio",
		"textbox", "searchbox", "combobox", "slider", "spinbutton":
		return true
	default:
		return false
	}
}

func clipNodeBounds(n *platform.AXNode, dx, dy float32, clip axClip) (x, y, w, h float32) {
	if !clip.active {
		return cleanFinite32(n.X + dx), cleanFinite32(n.Y + dy), cleanNonNegFinite32(n.W), cleanNonNegFinite32(n.H)
	}
	vis, visible := axplan.ClipRect(axplan.Rect{X: n.X, Y: n.Y, W: n.W, H: n.H}, clip.rect)
	if !visible {
		return 0, 0, 0, 0
	}
	return cleanFinite32(vis.X + dx), cleanFinite32(vis.Y + dy), vis.W, vis.H
}

func rowHasInteractiveCells(row *platform.AXNode) bool {
	if hasAnyAXAction(row, "select", "deselect", "press", "focus") {
		return true
	}
	for _, cell := range row.Children {
		if cell != nil && hasAnyAXAction(cell, "select", "deselect", "press", "focus") {
			return true
		}
	}
	return false
}

func buildWebTablePlan(table *platform.AXNode) axTablePlan {
	tp := axplan.PlanTable(table)
	interactive := table.Multiselectable || tp.DataListMultiselectable || axplan.HasAction(table, "focus")
	if tp.DataList != nil && axplan.HasAction(tp.DataList, "focus") {
		interactive = true
	}
	if !interactive {
		for i := range tp.Children {
			tc := &tp.Children[i]
			if tc.Node != nil && tc.Node.Role == "row" && rowHasInteractiveCells(tc.Node) {
				interactive = true
				break
			}
		}
	}
	return axTablePlan{
		dataList:                 tp.DataList,
		wrappers:                 tp.Wrappers,
		rowPos:                   tp.RowPos,
		rowCount:                 tp.RowCount,
		colCount:                 tp.ColumnCount,
		elevated:                 table.Role == "table" && interactive,
		focusActiveID:            tp.FocusActiveID,
		dataListFocused:          tp.DataListFocused,
		dataListMultiselectable:  tp.DataListMultiselectable,
		dataListActiveDescendant: tp.DataListActiveDescendant,
	}
}

var webARIARoles = map[string]string{
	"window":           "",
	"scrollarea":       "",
	"statictext":       "",
	"text":             "",
	"button":           "button",
	"checkbox":         "checkbox",
	"switch":           "switch",
	"radio":            "radio",
	"radiogroup":       "radiogroup",
	"heading":          "heading",
	"document":         "document",
	"article":          "article",
	"paragraph":        "paragraph",
	"blockquote":       "blockquote",
	"code":             "code",
	"listbox":          "listbox",
	"option":           "option",
	"listitem":         "listitem",
	"tree":             "tree",
	"treeitem":         "treeitem",
	"table":            "table",
	"treegrid":         "treegrid",
	"grid":             "grid",
	"rowgroup":         "rowgroup",
	"gridcell":         "gridcell",
	"cell":             "cell",
	"columnheader":     "columnheader",
	"textfield":        "textbox",
	"searchbox":        "searchbox",
	"combobox":         "combobox",
	"slider":           "slider",
	"spinbutton":       "spinbutton",
	"progressbar":      "progressbar",
	"meter":            "meter",
	"scrollbar":        "scrollbar",
	"image":            "img",
	"link":             "link",
	"tablist":          "tablist",
	"tab":              "tab",
	"tabpanel":         "tabpanel",
	"toolbar":          "toolbar",
	"separator":        "separator",
	"menu":             "menu",
	"menuitem":         "menuitem",
	"menuitemcheckbox": "menuitemcheckbox",
	"menuitemradio":    "menuitemradio",
	"menubar":          "menubar",
	"dialog":           "dialog",
	"alertdialog":      "alertdialog",
	"alert":            "alert",
	"status":           "status",
	"banner":           "banner",
	"navigation":       "navigation",
	"main":             "main",
	"complementary":    "complementary",
	"contentinfo":      "contentinfo",
	"search":           "search",
}

func dateColorRoleDesc(role string) string {
	switch role {
	case "datefield":
		return "date field"
	case "timefield":
		return "time field"
	case "daterangefield":
		return "date range field"
	case "colorwell":
		return "color well"
	default:
		return ""
	}
}

func resolveWebARIARole(n *platform.AXNode, ctx axCtx, isDataList bool, tableWrap axplan.TableWrapperKind, tableElevated bool) (role string, roleDesc string, listElevated bool, elevatedTable bool) {
	if isDataList || tableWrap == axplan.TableWrapperNeutral {
		return "none", "", false, false
	}
	if tableWrap == axplan.TableWrapperRetained {
		return "rowgroup", "", false, false
	}
	switch n.Role {
	case "list":
		if axplan.IsInteractiveList(n) {
			return "listbox", "", true, false
		}
		return "list", "", false, false
	case "row":
		return resolveRowARIARole(ctx), "", false, false
	case "table":
		if tableElevated {
			return "grid", "", false, true
		}
		return "table", "", false, false
	case "treegrid":
		return "treegrid", "", false, false
	case "cell":
		if isInteractiveGridCtx(ctx, tableElevated) {
			return "gridcell", "", false, false
		}
		return "cell", "", false, false
	case "region":
		if n.Label != "" {
			return "region", "", false, false
		}
		return "", "", false, false
	case "form":
		if n.Label != "" {
			return "form", "", false, false
		}
		return "", "", false, false
	case "group":
		if n.Label != "" || n.Count != nil || n.Description != "" {
			return "group", "", false, false
		}
		return "", "", false, false
	case "datefield", "timefield", "daterangefield", "colorwell":
		desc := dateColorRoleDesc(n.Role)
		if axplan.HasAction(n, "set_value") || n.Editable {
			return "textbox", desc, false, false
		}
		return "group", desc, false, false
	case "textfield":
		if n.Secure {
			return "textbox", "password", false, false
		}
		return "textbox", "", false, false
	default:
		r, ok := webARIARoles[n.Role]
		if !ok {
			return "", "", false, false
		}
		return r, "", false, false
	}
}

func resolveRowARIARole(ctx axCtx) string {
	switch ctx {
	case axCtxList:
		return "listitem"
	case axCtxListbox:
		return "option"
	default:
		return "row"
	}
}

func setAttrIfNonEmpty(attrs map[string]string, k, v string) {
	if v != "" {
		attrs[k] = v
	}
}

func setBoolAttr(attrs map[string]string, k string, v bool) {
	if v {
		attrs[k] = "true"
	} else {
		attrs[k] = "false"
	}
}

func resolveCheckedAttr(role string, checked int8) (key, val string) {
	checked = axplan.NormalizeChecked(role, checked)
	if checked < 0 || checked > 2 {
		return "", ""
	}
	if role == "button" {
		switch checked {
		case 0:
			return "aria-pressed", "false"
		case 1:
			return "aria-pressed", "true"
		default:
			return "aria-pressed", "mixed"
		}
	}
	if role == "switch" || role == "radio" || role == "menuitemradio" {
		if checked == 1 {
			return "aria-checked", "true"
		}
		return "aria-checked", "false"
	}
	if role == "checkbox" || role == "menuitemcheckbox" {
		switch checked {
		case 0:
			return "aria-checked", "false"
		case 1:
			return "aria-checked", "true"
		default:
			return "aria-checked", "mixed"
		}
	}
	return "", ""
}

func resolveStaticTextContent(n *platform.AXNode) string {
	if n.Secure {
		return ""
	}
	if n.Value == "" {
		return n.Label
	}
	if n.Label != "" && n.Label != n.Value {
		return n.Label + " " + n.Value
	}
	return n.Value
}

func supportsARIAReadOnly(role string) bool {
	switch role {
	case "checkbox", "combobox", "grid", "gridcell", "listbox", "radiogroup",
		"slider", "spinbutton", "textbox", "searchbox", "switch", "treegrid":
		return true
	default:
		return false
	}
}

func supportsARIARequired(role string) bool {
	switch role {
	case "checkbox", "combobox", "gridcell", "listbox", "radiogroup",
		"spinbutton", "textbox", "searchbox", "tree", "treegrid":
		return true
	default:
		return false
	}
}

func supportsARIASelected(role string) bool {
	switch role {
	case "gridcell", "option", "row", "tab", "treeitem":
		return true
	default:
		return false
	}
}

func supportsARIAMultiselectable(role string) bool {
	switch role {
	case "grid", "listbox", "tablist", "tree", "treegrid":
		return true
	default:
		return false
	}
}

func isSelectedRole(role string, n *platform.AXNode, ctx axCtx, tableElevated bool) bool {
	switch role {
	case "option", "row", "treeitem", "tab":
		return true
	case "gridcell":
		return isInteractiveGridCtx(ctx, tableElevated) || n.GridView
	default:
		return false
	}
}

func resolveRangeSpec(n *platform.AXNode, role string, hasChildren bool, readOnly bool) (useInput bool, rMin, rMax, rVal float64, attrs map[string]string) {
	if !isRangeARIARole(role, n) {
		return false, 0, 0, 0, nil
	}
	attrs = make(map[string]string, 4)
	hasMin := n.Min != nil && isFinite64(*n.Min)
	hasMax := n.Max != nil && isFinite64(*n.Max)
	if hasMin {
		rMin = *n.Min
		attrs["aria-valuemin"] = strconv.FormatFloat(rMin, 'f', -1, 64)
	}
	if hasMax {
		rMax = *n.Max
		attrs["aria-valuemax"] = strconv.FormatFloat(rMax, 'f', -1, 64)
	}
	hasVal := false
	if !n.Secure && n.Value != "" {
		if parsed, ok := axplan.ParseFiniteNumber(n.Value); ok {
			rVal = parsed
			hasVal = true
			attrs["aria-valuenow"] = strconv.FormatFloat(rVal, 'f', -1, 64)
		}
	}
	if !n.Secure && n.ValueText != "" {
		attrs["aria-valuetext"] = n.ValueText
	}
	if role == "slider" && axplan.HasAction(n, "set_value") && !n.Disabled && !readOnly && !n.Secure && !n.Busy &&
		axplan.IsRangedControl(n) && *n.Min < *n.Max && !hasChildren {
		if !hasVal {
			rVal = rMin
		} else {
			rVal = max(rMin, min(rMax, rVal))
		}
		return true, rMin, rMax, rVal, attrs
	}
	return false, rMin, rMax, rVal, attrs
}

type axNodeContext struct {
	ctx                  axCtx
	isDataList           bool
	tableWrap            axplan.TableWrapperKind
	tableElevated        bool
	tablePos             axplan.CellPos
	tableRowCount        int
	tableColCount        int
	hasTablePlan         bool
	focusProxyID         string
	proxyFocused         bool
	proxyCanFocus        bool
	proxyActiveDescID    string
	proxyMultiselectable bool
	hasChildren          bool
	winX, winY           float32
	w, h                 float32
}

func makeActionFP(n *platform.AXNode, role string, tableElevated, listElevated, readOnly bool, focusProxyID string, hasChildren bool) axActionFP {
	actions := slices.Clone(n.Actions)
	slices.Sort(actions)
	exp := uint8(0)
	if n.Expanded != nil {
		if *n.Expanded {
			exp = 2
		} else {
			exp = 1
		}
	}
	fp := axActionFP{
		role:          role,
		origRole:      n.Role,
		tableElevated: tableElevated,
		listElevated:  listElevated,
		actionsKey:    strings.Join(actions, "\x00"),
		semanticID:    n.ID,
		secure:        n.Secure,
		readOnly:      readOnly,
		disabled:      n.Disabled,
		busy:          n.Busy,
		editable:      n.Editable,
		multiline:     n.Multiline,
		checked:       axplan.NormalizeChecked(role, n.Checked),
		selected:      n.Selected,
		expanded:      exp,
		highlightable: n.HighlightableSuggestion,
		isModal:       n.Modal,
		focusProxyID:  focusProxyID,
		hasChildren:   hasChildren,
	}
	if n.Min != nil && isFinite64(*n.Min) {
		fp.hasMin = true
		fp.minVal = *n.Min
	}
	if n.Max != nil && isFinite64(*n.Max) {
		fp.hasMax = true
		fp.maxVal = *n.Max
	}
	return fp
}

func buildAXRenderSpec(n *platform.AXNode, nc axNodeContext) axRenderSpec {
	role, roleDesc, listElevated, tableElevated := resolveWebARIARole(n, nc.ctx, nc.isDataList, nc.tableWrap, nc.tableElevated)
	readOnly := axplan.IsDerivedReadOnly(n)
	spec := axRenderSpec{
		role:               role,
		tag:                "div",
		scroller:           n.Scroller && role != "none",
		proxyActiveDescID:  nc.proxyActiveDescID,
		winX:               nc.winX,
		winY:               nc.winY,
		w:                  nc.w,
		h:                  nc.h,
		isModal:            n.Modal && role != "none",
		isFocused:          (n.Focused || nc.proxyFocused) && role != "none",
		disabled:           n.Disabled,
		canSetValue:        role != "none" && axplan.CanAXSetValue(n),
		textBridgeEligible: role != "none" && axplan.IsTextFieldLike(n) && !n.Secure,
		focusProxyID:       nc.focusProxyID,
		attrs:              make(map[string]string),
	}
	spec.actionFP = makeActionFP(n, role, tableElevated, listElevated, readOnly, nc.focusProxyID, nc.hasChildren)

	// Presentational Roles Conflict Resolution: role="none" strips tabindex and
	// every global ARIA attribute.
	if role == "none" {
		return spec
	}

	applyTextAndLabelAttrs(&spec, n, role, roleDesc, nc.hasChildren)
	rawText := spec.text
	spec.text = truncateUTF8Bytes(rawText, MaxAXValueBytes)
	spec.textTruncated = spec.text != rawText
	applyStateAttrs(&spec, n, role, nc, readOnly)
	applyCollectionAttrs(&spec, n, role, nc)

	useRange, rMin, rMax, rVal, rangeAttrs := resolveRangeSpec(n, role, nc.hasChildren, readOnly)
	maps.Copy(spec.attrs, rangeAttrs)
	if useRange {
		spec.tag = "input"
		spec.useRangeInput = true
		spec.rangeMin = rMin
		spec.rangeMax = rMax
		spec.rangeValue = rVal
	}
	if axplan.HasAction(n, "focus") || nc.proxyCanFocus || (!n.Disabled && (spec.isFocused || isFocusableARIARole(role))) {
		spec.focusable = true
	}
	return spec
}

func applyTextAndLabelAttrs(spec *axRenderSpec, n *platform.AXNode, role, roleDesc string, hasChildren bool) {
	if n.Role == "statictext" || n.Role == "text" {
		if !hasChildren {
			spec.text = resolveStaticTextContent(n)
		}
		setAttrIfNonEmpty(spec.attrs, "aria-description", n.Description)
		return
	}
	setAttrIfNonEmpty(spec.attrs, "aria-label", n.Label)
	setAttrIfNonEmpty(spec.attrs, "aria-description", n.Description)
	setAttrIfNonEmpty(spec.attrs, "aria-roledescription", roleDesc)
	if role == "textbox" || role == "searchbox" {
		setBoolAttr(spec.attrs, "aria-multiline", n.Multiline)
		setAttrIfNonEmpty(spec.attrs, "aria-placeholder", n.Placeholder)
		if !hasChildren && !n.Secure && n.Value != "" {
			spec.text = n.Value
		}
		return
	}
	if role == "combobox" {
		setAttrIfNonEmpty(spec.attrs, "aria-placeholder", n.Placeholder)
		if n.Editable {
			spec.attrs["aria-autocomplete"] = "list"
		}
	}
}

func applyStateAttrs(spec *axRenderSpec, n *platform.AXNode, role string, nc axNodeContext, readOnly bool) {
	if ck, cv := resolveCheckedAttr(role, n.Checked); ck != "" {
		spec.attrs[ck] = cv
	}
	if supportsARIASelected(role) && (n.Selected || isSelectedRole(role, n, nc.ctx, nc.tableElevated)) {
		setBoolAttr(spec.attrs, "aria-selected", n.Selected)
	}
	if n.Disabled {
		spec.attrs["aria-disabled"] = "true"
	}
	if readOnly && supportsARIAReadOnly(role) {
		spec.attrs["aria-readonly"] = "true"
	}
	if n.Required && supportsARIARequired(role) {
		spec.attrs["aria-required"] = "true"
	}
	if n.Invalid {
		spec.attrs["aria-invalid"] = "true"
	}
	if n.Busy {
		spec.attrs["aria-busy"] = "true"
	}
	if n.Modal {
		spec.attrs["aria-modal"] = "true"
	}
	if n.Expanded != nil {
		setBoolAttr(spec.attrs, "aria-expanded", *n.Expanded)
	}
	setAttrIfNonEmpty(spec.attrs, "aria-haspopup", n.HasPopup)
	setAttrIfNonEmpty(spec.attrs, "aria-orientation", n.Orientation)
	setAttrIfNonEmpty(spec.attrs, "aria-sort", n.SortDirection)
	if live := axplan.EffectiveLive(n); live != "" {
		spec.attrs["aria-live"] = live
	} else if n.Live == "off" {
		spec.attrs["aria-live"] = "off"
	}
	if n.LiveAtomic {
		spec.attrs["aria-atomic"] = "true"
	}
	if (n.Multiselectable || nc.proxyMultiselectable) && supportsARIAMultiselectable(role) {
		spec.attrs["aria-multiselectable"] = "true"
	}
	if role == "heading" && n.Level > 0 {
		spec.attrs["aria-level"] = strconv.Itoa(n.Level)
	} else if role == "treeitem" && n.Level > 0 {
		spec.attrs["aria-level"] = strconv.Itoa(n.Level)
	}
}

func applyCollectionAttrs(spec *axRenderSpec, n *platform.AXNode, role string, nc axNodeContext) {
	// 0-based indices convert to 1-based ARIA positions; counts remain totals.
	if n.Index != nil && *n.Index >= 0 {
		spec.attrs["aria-posinset"] = strconv.Itoa(*n.Index + 1)
	}
	if n.Count != nil && *n.Count >= 0 {
		spec.attrs["aria-setsize"] = strconv.Itoa(*n.Count)
	}
	if axplan.IsTableContainerRole(role) {
		if nc.hasTablePlan {
			if nc.tableRowCount >= 0 {
				spec.attrs["aria-rowcount"] = strconv.Itoa(nc.tableRowCount)
			}
			if nc.tableColCount >= 0 {
				spec.attrs["aria-colcount"] = strconv.Itoa(nc.tableColCount)
			}
		} else {
			if n.RowCount != nil && *n.RowCount >= 0 {
				spec.attrs["aria-rowcount"] = strconv.Itoa(*n.RowCount)
			}
			if n.ColumnCount != nil && *n.ColumnCount >= 0 {
				spec.attrs["aria-colcount"] = strconv.Itoa(*n.ColumnCount)
			}
		}
		return
	}
	if nc.tablePos.HasRow {
		spec.attrs["aria-rowindex"] = strconv.Itoa(nc.tablePos.Row + 1)
	} else if n.RowIndex != nil && *n.RowIndex >= 0 {
		spec.attrs["aria-rowindex"] = strconv.Itoa(*n.RowIndex + 1)
	}
	if nc.tablePos.HasCol {
		spec.attrs["aria-colindex"] = strconv.Itoa(nc.tablePos.Col + 1)
	} else if n.ColumnIndex != nil && *n.ColumnIndex >= 0 {
		spec.attrs["aria-colindex"] = strconv.Itoa(*n.ColumnIndex + 1)
	}
}

func formatUintSlice(ids []uint32) string {
	if len(ids) == 0 {
		return ""
	}
	var b strings.Builder
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatUint(uint64(id), 10))
	}
	return b.String()
}

func computeEntrySig(e *axEntry) string {
	var b strings.Builder
	b.WriteString(e.tag)
	b.WriteByte('|')
	b.WriteString(e.role)
	b.WriteByte('|')
	b.WriteString(strconv.FormatUint(uint64(e.parentID), 10))
	b.WriteByte('|')
	b.WriteString(strconv.FormatUint(uint64(e.actionEpoch), 10))
	b.WriteByte('|')
	b.WriteString(strconv.FormatFloat(float64(e.winX), 'f', 2, 32))
	b.WriteByte(',')
	b.WriteString(strconv.FormatFloat(float64(e.winY), 'f', 2, 32))
	b.WriteByte(',')
	b.WriteString(strconv.FormatFloat(float64(e.w), 'f', 2, 32))
	b.WriteByte(',')
	b.WriteString(strconv.FormatFloat(float64(e.h), 'f', 2, 32))
	b.WriteByte('|')
	b.WriteString(boolBit(e.focusable))
	b.WriteString(boolBit(e.disabled))
	b.WriteString(boolBit(e.isModal))
	b.WriteString(boolBit(e.scroller))
	b.WriteString(boolBit(e.useRangeInput))
	if e.useRangeInput {
		b.WriteByte('|')
		b.WriteString(strconv.FormatFloat(e.rangeMin, 'g', -1, 64))
		b.WriteByte(',')
		b.WriteString(strconv.FormatFloat(e.rangeMax, 'g', -1, 64))
		b.WriteByte(',')
		b.WriteString(strconv.FormatFloat(e.rangeValue, 'g', -1, 64))
	}
	b.WriteByte('|')
	b.WriteString(e.text)
	b.WriteByte('|')
	b.WriteString(strconv.FormatUint(uint64(e.activeDescNodeID), 10))
	b.WriteByte('|')
	b.WriteString(formatUintSlice(e.childIDs))
	b.WriteByte('|')
	b.WriteString(formatUintSlice(e.ownsIDs))
	b.WriteByte('|')
	b.WriteString(formatUintSlice(e.controlsIDs))
	b.WriteByte('|')
	b.WriteString(formatUintSlice(e.rel.labelledByIDs))
	b.WriteByte('|')
	b.WriteString(formatUintSlice(e.rel.describedByIDs))
	if len(e.attrs) > 0 {
		keys := make([]string, 0, len(e.attrs))
		for k := range e.attrs {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			b.WriteByte(';')
			b.WriteString(k)
			b.WriteByte('=')
			b.WriteString(e.attrs[k])
		}
	}
	return b.String()
}

func boolBit(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

type axWalkState struct {
	ax            *webAXState
	gen           uint64
	fullReset     bool
	dirtyParents  map[uint32]struct{}
	visiting      map[*platform.AXNode]bool
	pinned        map[*platform.AXNode]struct{}
	pinnedClaimed map[*platform.AXNode]struct{}
	regularUsed   int
	regularBudget int
	pinnedUsed    int
	truncated     bool
	overflow      bool
	visited       map[uint32]struct{}
	visitedPtrs   map[*platform.AXNode]struct{}
}

type axWalkFrame struct {
	parentID      uint32
	dx, dy        float32
	clip          axClip
	ctx           axCtx
	tablePlan     *axTablePlan
	tableElevated bool
	tablePos      axplan.CellPos
	depth         int
	idx           int
	isDataList    bool
	tableWrap     axplan.TableWrapperKind
}

func (s *webAXState) emitEmptyReset(fullReset bool) (axPatch, bool, bool) {
	if len(s.byID) == 0 && !fullReset {
		return axPatch{}, false, false
	}
	seq, ok := s.nextPatchSeq()
	if !ok {
		return axPatch{}, false, true
	}
	removes := make([]uint32, 0, len(s.byID))
	for id := range s.byID {
		removes = append(removes, id)
	}
	s.clearTree()
	s.needsFullReset = false
	return axPatch{patchSeq: seq, fullReset: true, removes: removes}, true, false
}

func (s *webAXState) sync(root *platform.AXNode) (axPatch, bool, bool) {
	if !s.active {
		return axPatch{}, false, false
	}
	s.ensureMaps()
	fullReset := s.needsFullReset
	if root == nil {
		return s.emitEmptyReset(fullReset)
	}

	s.curGen++
	ws := s.newWalkState(fullReset, nil)
	rootID, ok := s.walkRoot(root, ws)
	if ws.overflow {
		return axPatch{}, false, true
	}
	if ws.truncated {
		pinned, missing := s.collectMissingCriticalPaths(root, ws.visited, ws.visitedPtrs)
		if missing {
			s.curGen++
			ws = s.newWalkState(true, pinned)
			fullReset = true
			rootID, ok = s.walkRoot(root, ws)
			if ws.overflow {
				return axPatch{}, false, true
			}
		}
	}

	if !ok {
		return s.emitEmptyReset(fullReset)
	}

	return s.finalizePatch(rootID, ws, fullReset)
}

func (s *webAXState) newWalkState(fullReset bool, pinned map[*platform.AXNode]struct{}) *axWalkState {
	budget := max(0, MaxAXNodes-len(pinned))
	var claimed map[*platform.AXNode]struct{}
	if len(pinned) > 0 {
		claimed = make(map[*platform.AXNode]struct{}, len(pinned))
	}
	return &axWalkState{
		ax:            s,
		gen:           s.curGen,
		fullReset:     fullReset,
		dirtyParents:  make(map[uint32]struct{}),
		visiting:      make(map[*platform.AXNode]bool),
		pinned:        pinned,
		pinnedClaimed: claimed,
		regularBudget: budget,
		visited:       make(map[uint32]struct{}),
		visitedPtrs:   make(map[*platform.AXNode]struct{}),
	}
}

func (s *webAXState) walkRoot(root *platform.AXNode, ws *axWalkState) (uint32, bool) {
	if root.Role == "webview" {
		return 0, false
	}
	entry := s.walkNode(root, axWalkFrame{depth: 0, idx: 0}, ws)
	if entry == nil {
		return 0, false
	}
	s.focusNodeID = entry.subtreeFocusID
	s.modalNodeID = entry.subtreeModalID
	return entry.id, true
}

const (
	budgetNone uint8 = iota
	budgetRegular
	budgetPinned
)

func (ws *axWalkState) reserveBudget(n *platform.AXNode) (uint8, bool) {
	if ws.pinned != nil {
		if _, isPinned := ws.pinned[n]; isPinned {
			if _, claimed := ws.pinnedClaimed[n]; claimed {
				return budgetNone, true
			}
			if ws.pinnedUsed >= len(ws.pinned) || ws.regularUsed+ws.pinnedUsed >= MaxAXNodes {
				ws.truncated = true
				return budgetNone, false
			}
			ws.pinnedClaimed[n] = struct{}{}
			ws.pinnedUsed++
			return budgetPinned, true
		}
	}
	if ws.regularUsed >= ws.regularBudget {
		ws.truncated = true
		return budgetNone, false
	}
	ws.regularUsed++
	return budgetRegular, true
}

func (ws *axWalkState) releaseBudget(n *platform.AXNode, kind uint8) {
	switch kind {
	case budgetRegular:
		ws.regularUsed--
	case budgetPinned:
		delete(ws.pinnedClaimed, n)
		ws.pinnedUsed--
	}
}

func isEntryClaimed(e *axEntry, ws *axWalkState) bool {
	if e == nil {
		return false
	}
	if e.gen == ws.gen {
		return true
	}
	_, visited := ws.visited[e.id]
	return visited
}

func (s *webAXState) lookupOrAllocEntry(n *platform.AXNode, frame axWalkFrame, ws *axWalkState) (*axEntry, bool) {
	key := axKey{parentID: frame.parentID, idx: frame.idx}
	if n.ID != "" {
		key = axKey{semanticID: n.ID}
	}
	existing := s.byKey[key]
	if isEntryClaimed(existing, ws) {
		// Prevent duplicate semanticID usurpation (and ancestor-descendant self-cycles)
		// within the same frame; fallback duplicate keeps key.semanticID == "" so
		// bySemanticID stays authoritative.
		if n.ID == "" {
			return nil, false
		}
		key = axKey{parentID: frame.parentID, idx: frame.idx}
		existing = s.byKey[key]
		if isEntryClaimed(existing, ws) {
			return nil, false
		}
	}
	if existing != nil {
		if existing.parentID != frame.parentID {
			s.markAncestorsDirty(ws.dirtyParents, existing.parentID)
			s.markAncestorsDirty(ws.dirtyParents, frame.parentID)
		}
		existing.key = key
		return existing, false
	}
	id, ok := s.allocNodeID()
	if !ok {
		ws.overflow = true
		return nil, false
	}
	e := &axEntry{id: id, key: key, actionEpoch: 1}
	s.byID[id] = e
	s.byKey[key] = e
	s.markAncestorsDirty(ws.dirtyParents, frame.parentID)
	return e, true
}

func (s *webAXState) canSkipSubtree(e *axEntry, n *platform.AXNode, frame axWalkFrame, ws *axWalkState) bool {
	if e == nil || ws.fullReset || !e.subtreeComplete || e.source != n || isEntryClaimed(e, ws) {
		return false
	}
	if frame.tablePlan != nil && (frame.isDataList || frame.tableWrap != axplan.TableWrapperNone) {
		return false
	}
	if e.parentID != frame.parentID || e.dx != frame.dx || e.dy != frame.dy ||
		e.clip != frame.clip || e.collection != frame.ctx || e.tablePos != frame.tablePos ||
		e.isDataList != frame.isDataList || e.tableWrap != frame.tableWrap ||
		e.tableElevated != frame.tableElevated || e.depth != frame.depth {
		return false
	}
	if _, dirty := ws.dirtyParents[e.id]; dirty {
		return false
	}
	return ws.regularUsed+int(e.subtreeCount) <= ws.regularBudget && ws.pinned == nil
}

func (s *webAXState) walkNode(n *platform.AXNode, frame axWalkFrame, ws *axWalkState) *axEntry {
	if n == nil || n.Role == "webview" || frame.depth > MaxAXDepth || ws.visiting[n] {
		return nil
	}
	if prev := s.peekReusableEntry(n, frame); s.canSkipSubtree(prev, n, frame, ws) {
		ws.regularUsed += int(prev.subtreeCount)
		s.markSubtreeVisited(prev, ws)
		return prev
	}
	bKind, ok := ws.reserveBudget(n)
	if !ok {
		return nil
	}
	if bKind == budgetNone {
		// Repeated DAG visit to an already-claimed pinned node needs a regular
		// slot if it materializes a separate entry; never exceed MaxAXNodes.
		if ws.regularUsed >= ws.regularBudget || ws.regularUsed+ws.pinnedUsed >= MaxAXNodes {
			ws.truncated = true
			return nil
		}
		bKind = budgetRegular
		ws.regularUsed++
	}
	e, isNew := s.lookupOrAllocEntry(n, frame, ws)
	if e == nil {
		ws.releaseBudget(n, bKind)
		return nil
	}
	ws.visiting[n] = true
	defer delete(ws.visiting, n)

	ws.visited[e.id] = struct{}{}
	ws.visitedPtrs[n] = struct{}{}
	childDX, childDY, childClip := frame.dx, frame.dy, frame.clip
	if n.Scroller {
		nextClip, childVisible, nextDX, nextDY := axplan.EnterScroller(
			axplan.Rect{X: n.X, Y: n.Y, W: n.W, H: n.H},
			n.ShiftX,
			n.ShiftY,
			frame.clip.rect,
			frame.clip.active,
			frame.dx,
			frame.dy,
		)
		childDX, childDY = nextDX, nextDY
		if childVisible {
			childClip = axClip{rect: nextClip, active: true}
		} else {
			// Keep active=true with an empty clip so nested scrollers cannot resurrect visibility.
			childClip = axClip{active: true}
		}
	}

	childCtx, nextTablePlan, nextTableElevated := s.resolveChildContext(n, frame)
	childIDs, childSummary, complete := s.walkChildren(n, e.id, childDX, childDY, childClip, childCtx, nextTablePlan, nextTableElevated, frame, ws)

	selfTableElevated := frame.tableElevated
	if axplan.IsTableContainerRole(n.Role) {
		selfTableElevated = nextTableElevated
	}
	nc := s.buildNodeContext(n, frame, nextTablePlan, selfTableElevated, len(childIDs) > 0)
	spec := buildAXRenderSpec(n, nc)
	s.applyEntrySpec(e, n, frame, spec, childIDs, childSummary, complete, isNew, ws)
	return e
}

func (s *webAXState) peekReusableEntry(n *platform.AXNode, frame axWalkFrame) *axEntry {
	if n.ID != "" {
		return s.byKey[axKey{semanticID: n.ID}]
	}
	return s.byKey[axKey{parentID: frame.parentID, idx: frame.idx}]
}

func (s *webAXState) markSubtreeVisited(e *axEntry, ws *axWalkState) {
	if e == nil {
		return
	}
	if _, seen := ws.visited[e.id]; seen {
		return
	}
	e.gen = ws.gen
	e.skippedAtGen = ws.gen
	ws.visited[e.id] = struct{}{}
	if e.source != nil {
		ws.visitedPtrs[e.source] = struct{}{}
	}
	for _, cid := range e.childIDs {
		s.markSubtreeVisited(s.byID[cid], ws)
	}
}

func (s *webAXState) resolveChildContext(n *platform.AXNode, frame axWalkFrame) (axCtx, *axTablePlan, bool) {
	if axplan.IsTableContainerRole(n.Role) {
		plan := buildWebTablePlan(n)
		ctx := axCtxTable
		switch n.Role {
		case "treegrid":
			ctx = axCtxTreeGrid
		case "grid":
			ctx = axCtxGrid
		}
		return ctx, &plan, plan.elevated
	}
	if frame.isDataList || frame.tableWrap != axplan.TableWrapperNone {
		return frame.ctx, frame.tablePlan, frame.tableElevated
	}
	if n.Role == "row" && isTableCtx(frame.ctx) {
		return frame.ctx, nil, frame.tableElevated
	}
	if n.Role == "listbox" {
		return axCtxListbox, nil, false
	}
	if n.Role == "list" {
		if axplan.IsInteractiveList(n) {
			return axCtxListbox, nil, false
		}
		return axCtxList, nil, false
	}
	return axCtxNone, nil, false
}

type axSubtreeSummary struct {
	count   uint32
	focusID uint32
	modalID uint32
}

func (s *webAXState) walkChildren(
	n *platform.AXNode,
	parentID uint32,
	childDX, childDY float32,
	childClip axClip,
	childCtx axCtx,
	tablePlan *axTablePlan,
	tableElevated bool,
	parentFrame axWalkFrame,
	ws *axWalkState,
) ([]uint32, axSubtreeSummary, bool) {
	var ids []uint32
	sum := axSubtreeSummary{count: 1}
	complete := true
	colSeq := 0
	isTableRow := n.Role == "row" && isTableCtx(parentFrame.ctx)
	for i, c := range n.Children {
		if c == nil || c.Role == "webview" {
			continue
		}
		cf := axWalkFrame{
			parentID:      parentID,
			dx:            childDX,
			dy:            childDY,
			clip:          childClip,
			ctx:           childCtx,
			tablePlan:     tablePlan,
			tableElevated: tableElevated,
			depth:         parentFrame.depth + 1,
			idx:           i,
		}
		if tablePlan != nil {
			if c == tablePlan.dataList {
				cf.isDataList = true
			} else if kind := tablePlan.wrappers[c]; kind != axplan.TableWrapperNone {
				cf.tableWrap = kind
			} else if pos, ok := tablePlan.rowPos[c]; ok {
				cf.tablePos = pos
			}
		}
		if isTableRow && axplan.IsTableCellRole(c.Role) {
			cf.tablePos = axplan.NextCellPos(parentFrame.tablePos, c, &colSeq, 1, 1, nil)
		}
		child := s.walkNode(c, cf, ws)
		if ws.overflow {
			return nil, sum, false
		}
		if child == nil {
			complete = false
			continue
		}
		ids = append(ids, child.id)
		sum.count += child.subtreeCount
		if !child.subtreeComplete {
			complete = false
		}
		if sum.focusID == 0 && child.subtreeFocusID != 0 {
			sum.focusID = child.subtreeFocusID
		}
		// DE-1 (Last in Preorder DFS): later sibling modals unconditionally win.
		if child.subtreeModalID != 0 {
			sum.modalID = child.subtreeModalID
		}
	}
	return ids, sum, complete
}

func (s *webAXState) buildNodeContext(
	n *platform.AXNode,
	frame axWalkFrame,
	tablePlan *axTablePlan,
	tableElevated bool,
	hasChildren bool,
) axNodeContext {
	wx, wy, cw, ch := clipNodeBounds(n, frame.dx, frame.dy, frame.clip)
	nc := axNodeContext{
		ctx:           frame.ctx,
		isDataList:    frame.isDataList,
		tableWrap:     frame.tableWrap,
		tableElevated: tableElevated,
		tablePos:      frame.tablePos,
		hasChildren:   hasChildren,
		winX:          wx,
		winY:          wy,
		w:             cw,
		h:             ch,
	}
	if axplan.IsTableContainerRole(n.Role) && tablePlan != nil {
		nc.hasTablePlan = true
		nc.tableRowCount = tablePlan.rowCount
		nc.tableColCount = tablePlan.colCount
		if !n.Focused && tablePlan.dataListFocused {
			nc.proxyFocused = true
		}
		if (tableElevated || n.Role == "treegrid" || n.Role == "grid") && n.ActiveDescendantID == "" {
			proxyAD := tablePlan.focusActiveID
			if proxyAD == "" {
				proxyAD = tablePlan.dataListActiveDescendant
			}
			nc.proxyActiveDescID = proxyAD
		}
		if !n.Multiselectable && tablePlan.dataListMultiselectable {
			nc.proxyMultiselectable = true
		}
		if dl := tablePlan.dataList; dl != nil && dl.ID != "" && !axplan.HasAction(n, "focus") && (axplan.HasAction(dl, "focus") || dl.Focused) {
			nc.focusProxyID = dl.ID
			nc.proxyCanFocus = axplan.HasAction(dl, "focus")
		}
	}
	return nc
}

func (s *webAXState) applyEntrySpec(
	e *axEntry,
	n *platform.AXNode,
	frame axWalkFrame,
	spec axRenderSpec,
	childIDs []uint32,
	sum axSubtreeSummary,
	complete bool,
	isNew bool,
	ws *axWalkState,
) {
	if !isNew && e.actionFP != spec.actionFP {
		if e.actionEpoch < math.MaxUint32 {
			e.actionEpoch++
		}
	}
	if e.semanticID != "" && (e.semanticID != n.ID || e.key.semanticID == "") && s.bySemanticID[e.semanticID] == e {
		delete(s.bySemanticID, e.semanticID)
	}
	e.source = n
	e.semanticID = n.ID
	if n.ID != "" && e.key.semanticID != "" {
		s.bySemanticID[n.ID] = e
	}
	e.parentID = frame.parentID
	e.origRole = n.Role
	e.role = spec.role
	e.tag = spec.tag
	e.scroller = spec.scroller
	e.dx = frame.dx
	e.dy = frame.dy
	e.clip = frame.clip
	e.collection = frame.ctx
	e.tablePos = frame.tablePos
	e.isDataList = frame.isDataList
	e.tableWrap = frame.tableWrap
	e.tableElevated = frame.tableElevated
	e.depth = frame.depth
	e.winX = spec.winX
	e.winY = spec.winY
	e.w = spec.w
	e.h = spec.h
	e.childIDs = childIDs
	e.focusProxyID = spec.focusProxyID
	e.actions = slices.Clone(n.Actions)
	e.highlightable = n.HighlightableSuggestion
	e.selected = n.Selected
	e.expanded = n.Expanded
	e.disabled = spec.disabled
	e.canSetValue = spec.canSetValue
	e.textBridgeEligible = spec.textBridgeEligible
	e.isModal = spec.isModal
	e.focusable = spec.focusable
	e.useRangeInput = spec.useRangeInput
	e.rangeMin = spec.rangeMin
	e.rangeMax = spec.rangeMax
	e.rangeValue = spec.rangeValue
	e.text = spec.text
	e.attrs = spec.attrs
	e.rel.rawLabel = n.Label
	e.rel.rawDesc = n.Description
	e.rel.labelFromRelation = n.LabelFromRelation
	e.rel.descFromRelation = n.DescFromRelation
	e.rel.textTruncated = spec.textTruncated
	e.rel.hasDOMChildren = len(childIDs) > 0

	wantLabelRel := wantsWebNativeLabelledBy(n, spec.role)
	wantDescRel := wantsWebNativeDescribedBy(n, spec.role)
	if wantLabelRel {
		e.rel.labelledBySemanticIDs = slices.Clone(n.LabelledByIDs)
	} else {
		e.rel.labelledBySemanticIDs = nil
	}
	if wantDescRel {
		e.rel.describedBySemanticIDs = slices.Clone(n.DescribedByIDs)
	} else {
		e.rel.describedBySemanticIDs = nil
	}
	if wantLabelRel || wantDescRel {
		s.relationOwners[e.id] = struct{}{}
	}
	e.actionFP = spec.actionFP
	e.gen = ws.gen
	e.skippedAtGen = 0
	e.subtreeCount = sum.count
	e.subtreeComplete = complete
	e.subtreeFocusID = sum.focusID
	if spec.isFocused && e.subtreeFocusID == 0 {
		e.subtreeFocusID = e.id
	}
	// DE-1 (Last in Preorder DFS): descendant modal overrides ancestor modal.
	if sum.modalID != 0 {
		e.subtreeModalID = sum.modalID
	} else if spec.isModal {
		e.subtreeModalID = e.id
	} else {
		e.subtreeModalID = 0
	}
	activeDescID := n.ActiveDescendantID
	if activeDescID == "" {
		activeDescID = spec.proxyActiveDescID
	}
	if activeDescID != "" && e.role != "none" {
		e.activeDescSemanticID = activeDescID
		s.activeDescOwners[e.id] = struct{}{}
	} else {
		e.activeDescSemanticID = ""
		e.activeDescNodeID = 0
		e.ownsIDs = nil
		e.controlsIDs = nil
		delete(s.activeDescOwners, e.id)
	}
	s.markAncestorsDirty(ws.dirtyParents, frame.parentID)
}

type axCritChain struct {
	path    []*platform.AXNode
	missing bool
}

func tryAddPinChain(pinned map[*platform.AXNode]struct{}, chain axCritChain) bool {
	add := 0
	for _, anc := range chain.path {
		if _, exists := pinned[anc]; !exists {
			add++
		}
	}
	if len(pinned)+add > MaxAXPinnedNodes {
		return false
	}
	for _, anc := range chain.path {
		pinned[anc] = struct{}{}
	}
	return true
}

func shouldSkipCriticalScan(n *platform.AXNode, depth int, seen map[*platform.AXNode]bool) bool {
	return n == nil || n.Role == "webview" || depth > MaxAXDepth || seen[n]
}

func findActiveModalNode(root *platform.AXNode) *platform.AXNode {
	var active *platform.AXNode
	seen := make(map[*platform.AXNode]bool)
	var walk func(n *platform.AXNode, depth int)
	walk = func(n *platform.AXNode, depth int) {
		if shouldSkipCriticalScan(n, depth, seen) {
			return
		}
		seen[n] = true
		// DE-1 (Last in Preorder DFS): mirror walkRoot/applyEntrySpec strictly.
		if n.Modal {
			active = n
		}
		for _, c := range n.Children {
			walk(c, depth+1)
		}
	}
	walk(root, 0)
	return active
}

func recordProxyActiveDesc(n *platform.AXNode, nowInModal bool, allTargets, highTargets map[string]struct{}, highProxyOwners map[*platform.AXNode]struct{}) {
	if !axplan.IsTableContainerRole(n.Role) || n.ActiveDescendantID != "" {
		return
	}
	plan := buildWebTablePlan(n)
	if !plan.elevated && n.Role != "treegrid" && n.Role != "grid" {
		return
	}
	ad := plan.focusActiveID
	if ad == "" {
		ad = plan.dataListActiveDescendant
	}
	if ad == "" {
		return
	}
	allTargets[ad] = struct{}{}
	if n.Focused || plan.dataListFocused || nowInModal {
		highTargets[ad] = struct{}{}
		highProxyOwners[n] = struct{}{}
	}
}

func collectActiveDescTargetSets(root, activeModal *platform.AXNode) (allTargets, highTargets map[string]struct{}, highProxyOwners map[*platform.AXNode]struct{}) {
	allTargets = make(map[string]struct{})
	highTargets = make(map[string]struct{})
	highProxyOwners = make(map[*platform.AXNode]struct{})
	seen := make(map[*platform.AXNode]bool)
	var walk func(n *platform.AXNode, depth int, inModal bool)
	walk = func(n *platform.AXNode, depth int, inModal bool) {
		if shouldSkipCriticalScan(n, depth, seen) {
			return
		}
		seen[n] = true
		nowInModal := inModal || (activeModal != nil && n == activeModal)
		if n.ActiveDescendantID != "" {
			allTargets[n.ActiveDescendantID] = struct{}{}
			if n.Focused || nowInModal {
				highTargets[n.ActiveDescendantID] = struct{}{}
			}
		} else {
			recordProxyActiveDesc(n, nowInModal, allTargets, highTargets, highProxyOwners)
		}
		if n.LabelFromRelation {
			for _, sid := range n.LabelledByIDs {
				if sid == "" {
					continue
				}
				allTargets[sid] = struct{}{}
				if n.Focused || nowInModal {
					highTargets[sid] = struct{}{}
				}
			}
		}
		if n.DescFromRelation {
			for _, sid := range n.DescribedByIDs {
				if sid == "" {
					continue
				}
				allTargets[sid] = struct{}{}
				if n.Focused || nowInModal {
					highTargets[sid] = struct{}{}
				}
			}
		}
		for _, c := range n.Children {
			walk(c, depth+1, nowInModal)
		}
	}
	walk(root, 0, false)
	return allTargets, highTargets, highProxyOwners
}

func appendTiered(dstMissing, dstVisited *[]axCritChain, ch axCritChain) {
	if ch.missing {
		*dstMissing = append(*dstMissing, ch)
		return
	}
	*dstVisited = append(*dstVisited, ch)
}

func (s *webAXState) collectMissingCriticalPaths(root *platform.AXNode, visited map[uint32]struct{}, visitedPtrs map[*platform.AXNode]struct{}) (map[*platform.AXNode]struct{}, bool) {
	activeModal := findActiveModalNode(root)
	allTargets, highTargets, highProxyOwners := collectActiveDescTargetSets(root, activeModal)

	var t1Focused, t2Modal []axCritChain
	var t3Missing, t3Visited []axCritChain
	var t4Missing, t4Visited []axCritChain
	path := make([]*platform.AXNode, 0, 32)
	seen := make(map[*platform.AXNode]bool)

	var scan func(n *platform.AXNode, depth int, inActiveModal bool)
	scan = func(n *platform.AXNode, depth int, inActiveModal bool) {
		if shouldSkipCriticalScan(n, depth, seen) {
			return
		}
		seen[n] = true
		path = append(path, n)
		defer func() { path = path[:len(path)-1] }()

		isMissing := !s.isNodeVisited(n, visited, visitedPtrs)
		nowInModal := inActiveModal || (activeModal != nil && n == activeModal)
		if n.Focused {
			t1Focused = append(t1Focused, axCritChain{path: slices.Clone(path), missing: isMissing})
		}
		if n.Modal {
			ch := axCritChain{path: slices.Clone(path), missing: isMissing}
			if n == activeModal {
				t2Modal = append(t2Modal, ch)
			} else {
				appendTiered(&t4Missing, &t4Visited, ch)
			}
		}
		if _, isTarget := allTargets[n.ID]; isTarget && n.ID != "" {
			ch := axCritChain{path: slices.Clone(path), missing: isMissing}
			if _, isHigh := highTargets[n.ID]; isHigh {
				appendTiered(&t3Missing, &t3Visited, ch)
			} else {
				appendTiered(&t4Missing, &t4Visited, ch)
			}
		}
		_, isProxyOwner := highProxyOwners[n]
		if !n.Focused && nowInModal && (n.ActiveDescendantID != "" || isProxyOwner) {
			appendTiered(&t3Missing, &t3Visited, axCritChain{path: slices.Clone(path), missing: isMissing})
		}
		for _, c := range n.Children {
			scan(c, depth+1, nowInModal)
		}
	}
	scan(root, 0, false)

	pinned := make(map[*platform.AXNode]struct{})
	addedMissing := 0
	for _, tier := range [][]axCritChain{t1Focused, t2Modal, t3Missing, t3Visited, t4Missing, t4Visited} {
		for _, ch := range tier {
			if tryAddPinChain(pinned, ch) && ch.missing {
				addedMissing++
			}
		}
	}
	return pinned, addedMissing > 0
}

func (s *webAXState) isNodeVisited(n *platform.AXNode, _ map[uint32]struct{}, visitedPtrs map[*platform.AXNode]struct{}) bool {
	_, ok := visitedPtrs[n]
	return ok
}

func (s *webAXState) resolveOwnerRelations(owner *axEntry, gen uint64) {
	target := s.bySemanticID[owner.activeDescSemanticID]
	if target == nil || target.gen != gen {
		return
	}
	owner.activeDescNodeID = target.id
	if s.isDescendantOrSelf(target.id, owner.id) {
		return
	}
	popupID := s.findIndependentPopup(target.id, owner.id)
	if popupID == 0 {
		owner.ownsIDs = []uint32{target.id}
		return
	}
	owner.ownsIDs = []uint32{popupID}
	if owner.role == "combobox" {
		owner.controlsIDs = []uint32{popupID}
	}
}

func (s *webAXState) resolveActiveDescendants(gen uint64) map[uint32]struct{} {
	var relDirty map[uint32]struct{}
	for ownerID := range s.activeDescOwners {
		owner := s.byID[ownerID]
		if owner == nil || owner.gen != gen {
			delete(s.activeDescOwners, ownerID)
			continue
		}
		prevAD := owner.activeDescNodeID
		prevOwns := owner.ownsIDs
		prevCtrls := owner.controlsIDs
		owner.activeDescNodeID = 0
		owner.ownsIDs = nil
		owner.controlsIDs = nil
		s.resolveOwnerRelations(owner, gen)
		if prevAD != owner.activeDescNodeID || !slices.Equal(prevOwns, owner.ownsIDs) || !slices.Equal(prevCtrls, owner.controlsIDs) {
			if relDirty == nil {
				relDirty = make(map[uint32]struct{})
			}
			s.markAncestorsDirty(relDirty, owner.id)
		}
	}
	return relDirty
}

func (s *webAXState) isDescendantOrSelf(nodeID, ancestorID uint32) bool {
	seen := make(map[uint32]struct{})
	for cur := nodeID; cur != 0; {
		if cur == ancestorID {
			return true
		}
		if _, dup := seen[cur]; dup {
			return false
		}
		seen[cur] = struct{}{}
		e := s.byID[cur]
		if e == nil {
			return false
		}
		cur = e.parentID
	}
	return false
}

func (s *webAXState) findIndependentPopup(targetID, ownerID uint32) uint32 {
	ownerAnc := make(map[uint32]struct{})
	for cur := ownerID; cur != 0; {
		if _, dup := ownerAnc[cur]; dup {
			break
		}
		ownerAnc[cur] = struct{}{}
		e := s.byID[cur]
		if e == nil {
			break
		}
		cur = e.parentID
	}
	seen := make(map[uint32]struct{})
	for cur := targetID; cur != 0; {
		if _, dup := seen[cur]; dup {
			return 0
		}
		seen[cur] = struct{}{}
		e := s.byID[cur]
		if e == nil {
			return 0
		}
		if _, onOwnerAnc := ownerAnc[cur]; !onOwnerAnc && isPopupContainerRole(e.role) {
			return cur
		}
		cur = e.parentID
	}
	return 0
}

func (s *webAXState) promoteDuplicateEntries(promoBySem map[string]*axEntry) {
	for semID, cand := range promoBySem {
		semKey := axKey{semanticID: semID}
		if s.bySemanticID[semID] != nil || s.byKey[semKey] != nil {
			continue
		}
		if s.byKey[cand.key] == cand {
			delete(s.byKey, cand.key)
		}
		cand.key = semKey
		s.byKey[semKey] = cand
		s.bySemanticID[semID] = cand
	}
}

func (s *webAXState) finalizePatch(rootID uint32, ws *axWalkState, fullReset bool) (axPatch, bool, bool) {
	// Retire entries not seen in this generation and collect fallback-key duplicates for atomic promotion.
	var promoBySem map[string]*axEntry
	var removes []uint32
	for id, e := range s.byID {
		if e.gen == ws.gen {
			if e.semanticID != "" && e.key.semanticID == "" {
				if promoBySem == nil {
					promoBySem = make(map[string]*axEntry)
				}
				if prev := promoBySem[e.semanticID]; prev == nil || e.id < prev.id {
					promoBySem[e.semanticID] = e
				}
			}
			continue
		}
		removes = append(removes, id)
		delete(s.byID, id)
		if s.byKey[e.key] == e {
			delete(s.byKey, e.key)
		}
		if e.semanticID != "" && s.bySemanticID[e.semanticID] == e {
			delete(s.bySemanticID, e.semanticID)
		}
		delete(s.activeDescOwners, id)
		delete(s.relationOwners, id)
	}
	if promoBySem != nil {
		s.promoteDuplicateEntries(promoBySem)
	}
	relDirty := s.resolveActiveDescendants(ws.gen)
	relDirty = s.resolveLabelDescRelations(ws.gen, relDirty)

	var upserts []axPatchUpsert
	upsertVisited := make(map[uint32]struct{}, len(s.byID))
	s.collectUpserts(rootID, ws.gen, fullReset, relDirty, upsertVisited, &upserts)
	focusOrModalChanged := s.focusNodeID != s.lastSentFocusID || s.modalNodeID != s.lastSentModalID
	if !fullReset && len(upserts) == 0 && len(removes) == 0 && !focusOrModalChanged {
		return axPatch{}, false, false
	}
	seq, ok := s.nextPatchSeq()
	if !ok {
		return axPatch{}, false, true
	}
	s.needsFullReset = false
	s.lastSentFocusID = s.focusNodeID
	s.lastSentModalID = s.modalNodeID
	return axPatch{
		patchSeq:    seq,
		fullReset:   fullReset,
		focusNodeID: s.focusNodeID,
		modalNodeID: s.modalNodeID,
		upserts:     upserts,
		removes:     removes,
	}, true, false
}

func (s *webAXState) collectUpserts(nodeID uint32, gen uint64, fullReset bool, relDirty, visited map[uint32]struct{}, out *[]axPatchUpsert) {
	if _, seen := visited[nodeID]; seen {
		return
	}
	e := s.byID[nodeID]
	if e == nil || e.gen != gen {
		return
	}
	visited[nodeID] = struct{}{}
	if !fullReset && e.skippedAtGen == gen {
		if _, dirty := relDirty[e.id]; !dirty {
			return
		}
	}
	sig := computeEntrySig(e)
	if fullReset || sig != e.lastSentSig {
		e.lastSentSig = sig
		attrsCopy := make(map[string]string, len(e.attrs))
		maps.Copy(attrsCopy, e.attrs)
		*out = append(*out, axPatchUpsert{
			id:             e.id,
			parentID:       e.parentID,
			tag:            e.tag,
			role:           e.role,
			text:           e.text,
			scroller:       e.scroller,
			actionEpoch:    e.actionEpoch,
			winX:           e.winX,
			winY:           e.winY,
			w:              e.w,
			h:              e.h,
			focusable:      e.focusable,
			disabled:       e.disabled,
			isModal:        e.isModal,
			useRangeInput:  e.useRangeInput,
			rangeMin:       e.rangeMin,
			rangeMax:       e.rangeMax,
			rangeValue:     e.rangeValue,
			attrs:          attrsCopy,
			childIDs:       slices.Clone(e.childIDs),
			ownsIDs:        slices.Clone(e.ownsIDs),
			controlsIDs:    slices.Clone(e.controlsIDs),
			activeDescID:   e.activeDescNodeID,
			labelledByIDs:  slices.Clone(e.rel.labelledByIDs),
			describedByIDs: slices.Clone(e.rel.describedByIDs),
		})
	}
	for _, cid := range e.childIDs {
		s.collectUpserts(cid, gen, fullReset, relDirty, visited, out)
	}
}

func (s *webAXState) isAllowedByModal(targetID uint32) bool {
	if s.modalNodeID == 0 {
		return true
	}
	if s.isDescendantOrSelf(targetID, s.modalNodeID) {
		return true
	}
	for ownerID := range s.activeDescOwners {
		if !s.isDescendantOrSelf(ownerID, s.modalNodeID) {
			continue
		}
		owner := s.byID[ownerID]
		if owner == nil {
			continue
		}
		for _, oid := range owner.ownsIDs {
			if s.isDescendantOrSelf(targetID, oid) {
				return true
			}
		}
	}
	return false
}

func (s *webAXState) resolveAction(nodeID, epoch uint32, code uint8) (targetID, action string, ok bool) {
	e := s.byID[nodeID]
	if e == nil || e.actionEpoch != epoch || !s.isAllowedByModal(nodeID) {
		return "", "", false
	}
	if code == AXActionFocus {
		if e.semanticID != "" && slices.Contains(e.actions, "focus") {
			return e.semanticID, "focus", true
		}
		if e.focusProxyID != "" {
			proxy := s.bySemanticID[e.focusProxyID]
			if proxy != nil && slices.Contains(proxy.actions, "focus") {
				return proxy.semanticID, "focus", true
			}
		}
		return "", "", false
	}
	if e.disabled || e.semanticID == "" {
		return "", "", false
	}
	switch code {
	case AXActionClick:
		act, allowed := resolveWebClickAction(e)
		return e.semanticID, act, allowed
	case AXActionExpand:
		allowed := e.expanded != nil && !*e.expanded && (slices.Contains(e.actions, "expand") || slices.Contains(e.actions, "collapse"))
		return e.semanticID, "expand", allowed
	case AXActionCollapse:
		allowed := e.expanded != nil && *e.expanded && (slices.Contains(e.actions, "expand") || slices.Contains(e.actions, "collapse"))
		return e.semanticID, "collapse", allowed
	case AXActionIncrement:
		return e.semanticID, "increment", slices.Contains(e.actions, "increment")
	case AXActionDecrement:
		return e.semanticID, "decrement", slices.Contains(e.actions, "decrement")
	default:
		return "", "", false
	}
}

func resolveWebClickAction(e *axEntry) (string, bool) {
	switch {
	case e.highlightable:
		return "highlight_suggestion", true
	case slices.Contains(e.actions, "select"):
		if !e.selected {
			return "select", true
		}
		if slices.Contains(e.actions, "deselect") {
			return "deselect", true
		}
		return "", false
	case slices.Contains(e.actions, "toggle"):
		return "toggle", true
	case slices.Contains(e.actions, "press"):
		return "press", true
	default:
		if e.expanded != nil && (slices.Contains(e.actions, "expand") || slices.Contains(e.actions, "collapse")) {
			if *e.expanded {
				return "collapse", true
			}
			return "expand", true
		}
		return "", false
	}
}

func isAXTextComposing(targetID string, handler platform.Handler, knownFocusedFieldID string, workerComposing bool) bool {
	if targetID == "" {
		return false
	}
	focused := knownFocusedFieldID == targetID
	if fh, ok := handler.(platform.TextInputFocusHandler); ok {
		focused = fh.TextInputFocused(targetID)
	}
	if !focused {
		return false
	}
	if workerComposing && knownFocusedFieldID == targetID {
		return true
	}
	if handler == nil {
		return false
	}
	st, ok := handler.TextState()
	return ok && st.MarkStart >= 0
}

func (s *webAXState) resolveSetValueStatic(nodeID, epoch uint32, val string) (semanticID string, ok bool) {
	e := s.byID[nodeID]
	if e == nil || e.actionEpoch != epoch || !e.canSetValue || e.semanticID == "" {
		return "", false
	}
	if !s.isAllowedByModal(nodeID) {
		return "", false
	}
	if e.source != nil && isRangeARIARole(e.role, e.source) {
		if _, valid := axplan.ParseFiniteNumber(val); !valid {
			return "", false
		}
	}
	return e.semanticID, true
}

func (s *webAXState) resolveSetValue(nodeID, epoch uint32, val string, handler platform.Handler, knownFocusedFieldID string, workerComposing bool) (semanticID string, ok bool) {
	semanticID, ok = s.resolveSetValueStatic(nodeID, epoch, val)
	if !ok {
		return "", false
	}
	if isAXTextComposing(semanticID, handler, knownFocusedFieldID, workerComposing) {
		return "", false
	}
	return semanticID, true
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) == 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	for end > 0 && !utf8.ValidString(s[:end]) {
		end--
	}
	return s[:end]
}

// isWebNamingProhibitedRole reports whether the projected ARIA role cannot
// receive an author-supplied accessible name (W3C ARIA 1.2 naming prohibited,
// unmapped/generic empty role, and presentational roles; closing Codex P2-1).
func isWebNamingProhibitedRole(role string) bool {
	switch role {
	case "", "none", "presentation", "generic", "paragraph", "code", "blockquote":
		return true
	default:
		return false
	}
}

func wantsWebNativeLabelledBy(n *platform.AXNode, role string) bool {
	if isWebNamingProhibitedRole(role) {
		return false
	}
	if n.Role == "statictext" || n.Role == "text" {
		return false
	}
	if !n.LabelFromRelation {
		return false
	}
	return len(n.LabelledByIDs) > 0
}

func wantsWebNativeDescribedBy(n *platform.AXNode, role string) bool {
	if role == "none" {
		return false
	}
	if !n.DescFromRelation {
		return false
	}
	return len(n.DescribedByIDs) > 0
}

func setEntryAttrIfNonEmpty(e *axEntry, key, val string) {
	if val == "" {
		delete(e.attrs, key)
		return
	}
	if e.attrs == nil {
		e.attrs = make(map[string]string)
	}
	e.attrs[key] = val
}

func isAccNameWhitespaceNormalized(s string) bool {
	if s == "" {
		return false
	}
	prevSpace := true
	for _, r := range s {
		if r == ' ' {
			if prevSpace {
				return false
			}
			prevSpace = true
			continue
		}
		if unicode.IsSpace(r) {
			return false
		}
		prevSpace = false
	}
	return !prevSpace
}

func isWebContentRelationTarget(target *axEntry) bool {
	switch target.role {
	case "paragraph", "code", "blockquote", "group", "listitem":
		return true
	case "":
		return target.origRole == "group"
	default:
		return false
	}
}

// isWebContentWrapperDescendant positively allowlists transparent containers
// by origRole (matching Core collectText) and rejects unmapped semantic
// boundaries such as RoleTooltip even when projected role == "" (Codex P2-3).
func isWebContentWrapperDescendant(ch *axEntry) bool {
	if ch.role != "" && ch.role != "none" && ch.role != "group" {
		return false
	}
	switch ch.origRole {
	case "", "group", "scrollarea":
		return true
	default:
		return false
	}
}

func (s *webAXState) collectWebSubtreeLeafText(ch *axEntry) (string, bool, bool) {
	isLeafText := (ch.origRole == "statictext" || ch.origRole == "text") && ch.role != "none" && !ch.rel.hasDOMChildren
	if !isLeafText {
		return "", false, false
	}
	if ch.text == "" {
		return "", true, true
	}
	if ch.text != ch.rel.rawLabel {
		return "", true, false
	}
	if !isAccNameWhitespaceNormalized(ch.text) {
		return "", true, false
	}
	return ch.text, true, true
}

func (s *webAXState) walkWebContentChild(ch *axEntry, gen uint64, parts *[]string) bool {
	if ch == nil || ch.gen != gen || !ch.subtreeComplete || ch.rel.textTruncated || ch.rel.labelFromRelation {
		return false
	}
	if txt, handled, ok := s.collectWebSubtreeLeafText(ch); handled {
		if !ok {
			return false
		}
		if txt != "" {
			*parts = append(*parts, txt)
		}
		return true
	}
	if len(ch.ownsIDs) > 0 || !isWebContentWrapperDescendant(ch) {
		return false
	}
	if ch.attrs["aria-label"] != "" || ch.attrs["aria-live"] != "" {
		return false
	}
	return s.walkWebContentIDs(ch.childIDs, gen, parts)
}

func (s *webAXState) walkWebContentIDs(ids []uint32, gen uint64, parts *[]string) bool {
	for _, id := range ids {
		if !s.walkWebContentChild(s.byID[id], gen, parts) {
			return false
		}
	}
	return true
}

func (s *webAXState) collectWebTargetSubtreeText(target *axEntry, gen uint64) (string, bool) {
	if !target.subtreeComplete {
		return "", false
	}
	if len(target.ownsIDs) > 0 {
		return "", false
	}
	if len(target.childIDs) == 0 {
		return "", false
	}
	var parts []string
	if !s.walkWebContentIDs(target.childIDs, gen, &parts) {
		return "", false
	}
	if len(parts) == 0 {
		return "", false
	}
	if len(parts) == 1 {
		return parts[0], true
	}
	return strings.Join(parts, " "), true
}

func (s *webAXState) webTargetDirectText(target *axEntry, gen uint64) (string, bool) {
	if target.role == "none" {
		return "", false
	}
	if target.rel.labelFromRelation {
		return "", false
	}
	if target.rel.textTruncated {
		return "", false
	}
	switch target.origRole {
	case "statictext", "text":
		if target.rel.hasDOMChildren {
			return "", false
		}
		if target.text == "" {
			return "", false
		}
		if target.text != target.rel.rawLabel {
			return "", false
		}
		if !isAccNameWhitespaceNormalized(target.text) {
			return "", false
		}
		return target.text, true
	}
	if target.useRangeInput {
		return "", false
	}
	if target.source != nil && isRangeARIARole(target.role, target.source) {
		return "", false
	}
	if target.rel.rawLabel == "" {
		if !isWebContentRelationTarget(target) {
			return "", false
		}
		return s.collectWebTargetSubtreeText(target, gen)
	}
	if !isAccNameWhitespaceNormalized(target.rel.rawLabel) {
		return "", false
	}
	if target.attrs["aria-label"] != target.rel.rawLabel {
		return "", false
	}
	if isWebNamingProhibitedRole(target.role) {
		return "", false
	}
	switch target.role {
	case "textbox", "searchbox", "combobox", "listbox", "slider", "spinbutton", "separator":
		return "", false
	}
	return target.rel.rawLabel, true
}

func (s *webAXState) resolveWebRelationList(owner *axEntry, semanticIDs []string, expectedText string, gen uint64) ([]uint32, bool) {
	domIDs := make([]uint32, 0, len(semanticIDs))
	parts := make([]string, 0, len(semanticIDs))
	for _, sid := range semanticIDs {
		if sid == "" {
			return nil, false
		}
		target := s.bySemanticID[sid]
		if target == nil || target.gen != gen || target.id == owner.id {
			return nil, false
		}
		txt, ok := s.webTargetDirectText(target, gen)
		if !ok {
			return nil, false
		}
		if slices.Contains(domIDs, target.id) {
			return nil, false
		}
		domIDs = append(domIDs, target.id)
		if txt != "" {
			parts = append(parts, txt)
		}
	}
	if len(domIDs) == 0 {
		return nil, false
	}
	joined := ""
	if len(parts) == 1 {
		joined = parts[0]
	} else if len(parts) > 1 {
		joined = strings.Join(parts, " ")
	}
	if joined != expectedText {
		return nil, false
	}
	return domIDs, true
}

func (s *webAXState) resolveLabelDescRelations(gen uint64, relDirty map[uint32]struct{}) map[uint32]struct{} {
	for ownerID := range s.relationOwners {
		owner := s.byID[ownerID]
		if owner == nil || owner.gen != gen {
			delete(s.relationOwners, ownerID)
			continue
		}
		prevLbl := owner.rel.labelledByIDs
		prevDesc := owner.rel.describedByIDs
		prevAriaLabel := owner.attrs["aria-label"]
		prevAriaDesc := owner.attrs["aria-description"]

		if len(owner.rel.labelledBySemanticIDs) > 0 {
			if domIDs, ok := s.resolveWebRelationList(owner, owner.rel.labelledBySemanticIDs, owner.rel.rawLabel, gen); ok {
				owner.rel.labelledByIDs = domIDs
				delete(owner.attrs, "aria-label")
			} else {
				owner.rel.labelledByIDs = nil
				setEntryAttrIfNonEmpty(owner, "aria-label", owner.rel.rawLabel)
			}
		} else {
			owner.rel.labelledByIDs = nil
		}

		if len(owner.rel.describedBySemanticIDs) > 0 {
			if domIDs, ok := s.resolveWebRelationList(owner, owner.rel.describedBySemanticIDs, owner.rel.rawDesc, gen); ok {
				owner.rel.describedByIDs = domIDs
				delete(owner.attrs, "aria-description")
			} else {
				owner.rel.describedByIDs = nil
				setEntryAttrIfNonEmpty(owner, "aria-description", owner.rel.rawDesc)
			}
		} else {
			owner.rel.describedByIDs = nil
		}

		if len(owner.rel.labelledBySemanticIDs) == 0 && len(owner.rel.describedBySemanticIDs) == 0 {
			delete(s.relationOwners, ownerID)
		}

		changed := !slices.Equal(prevLbl, owner.rel.labelledByIDs) ||
			!slices.Equal(prevDesc, owner.rel.describedByIDs) ||
			prevAriaLabel != owner.attrs["aria-label"] ||
			prevAriaDesc != owner.attrs["aria-description"]
		if changed {
			if relDirty == nil {
				relDirty = make(map[uint32]struct{})
			}
			s.markAncestorsDirty(relDirty, owner.id)
		}
	}
	return relDirty
}

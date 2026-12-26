package web

import (
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

type axCtx uint8

const (
	axCtxNone axCtx = iota
	axCtxList
	axCtxListbox
	axCtxTable
	axCtxTreeGrid
)

type axKey struct {
	semanticID string
	parentID   uint32
	idx        int
}

type axClip struct {
	x, y, w, h float32
	active     bool
}

type axTablePos struct {
	hasRow, hasCol bool
	rowIdx, colIdx int
}

type axTablePlan struct {
	dataList    *platform.AXNode
	wrappers    map[*platform.AXNode]struct{}
	rowInfo     map[*platform.AXNode]axPlannedRow
	headerCount int
	rowCount    int
	colCount    int
	elevated    bool
}

type axPlannedRow struct {
	pos      axTablePos
	isHeader bool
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
	role          string
	tag           string // "div" or "input"
	text          string
	focusable     bool
	useRangeInput bool
	rangeMin      float64
	rangeMax      float64
	rangeValue    float64
	attrs         map[string]string
	winX, winY    float32
	w, h          float32
	isModal       bool
	isFocused     bool
	disabled      bool
	readOnly      bool
	secure        bool
	isNumeric     bool
	isTextRole    bool
	hasSetValue   bool
	focusProxyID  string
	actionFP      axActionFP
	tableElevated bool
	listElevated  bool
}

type axEntry struct {
	id                    uint32
	key                   axKey
	source                *platform.AXNode
	semanticID            string
	parentID              uint32
	origRole              string
	role                  string
	tag                   string
	dx, dy                float32
	clip                  axClip
	collection            axCtx
	tablePos              axTablePos
	isDataList            bool
	isWrapper             bool
	tableElevated         bool
	depth                 int
	winX, winY, w, h      float32
	childIDs              []uint32
	activeDescSemanticID  string
	activeDescNodeID      uint32
	ownsIDs               []uint32
	controlsIDs           []uint32
	focusProxyID          string
	actions               []string
	highlightable         bool
	selected              bool
	expanded              *bool
	disabled              bool
	readOnly              bool
	secure                bool
	isNumeric             bool
	isTextRole            bool
	isModal               bool
	isFocused             bool
	focusable             bool
	useRangeInput         bool
	rangeMin              float64
	rangeMax              float64
	rangeValue            float64
	text                  string
	attrs                 map[string]string
	actionFP              axActionFP
	actionEpoch           uint32
	gen                   uint64
	skippedAtGen          uint64
	subtreeCount          uint32
	subtreeComplete       bool
	subtreeFocusID        uint32
	subtreeFocusedModalID uint32
	subtreeModalID        uint32
	lastSentSig           string
}

type axPatchUpsert struct {
	id               uint32
	parentID         uint32
	tag              string
	role             string
	text             string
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
}

type axPatch struct {
	patchSeq    uint64
	fullReset   bool
	focusNodeID uint32
	modalNodeID uint32
	upserts     []axPatchUpsert
	removes     []uint32
}

// webAXState owns the Worker-side incremental semantic mirror for a Web window
// (ADR-084 stage 4A-1, SSOT rows 1 & 2). It has zero dependency on syscall/js.
type webAXState struct {
	active         bool
	activating     bool
	needsFullReset bool
	pendingClear   bool

	root             *platform.AXNode
	byKey            map[axKey]*axEntry
	byID             map[uint32]*axEntry
	bySemanticID     map[string]*axEntry
	activeDescOwners map[uint32]struct{}
	rootChildIDs     []uint32
	nextNodeID       uint32
	patchSeq         uint64
	curGen           uint64
	focusNodeID      uint32
	modalNodeID      uint32
	lastSentFocusID  uint32
	lastSentModalID  uint32
}

func (s *webAXState) ensureMaps() {
	if s.byKey == nil {
		s.byKey = make(map[axKey]*axEntry)
		s.byID = make(map[uint32]*axEntry)
		s.bySemanticID = make(map[string]*axEntry)
		s.activeDescOwners = make(map[uint32]struct{})
	}
}

func (s *webAXState) clearTree() {
	s.byKey = nil
	s.byID = nil
	s.bySemanticID = nil
	s.activeDescOwners = nil
	s.rootChildIDs = nil
	s.focusNodeID = 0
	s.modalNodeID = 0
	s.lastSentFocusID = 0
	s.lastSentModalID = 0
}

func (s *webAXState) beginActivate() bool {
	if s.active || s.activating {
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
	if s.patchSeq >= maxSafeJSInt {
		return 0, false
	}
	s.patchSeq++
	return s.patchSeq, true
}

func (s *webAXState) markAncestorsDirty(dirty map[uint32]struct{}, parentID uint32) {
	seen := make(map[uint32]struct{})
	for pid := parentID; pid != 0; {
		if _, dup := seen[pid]; dup {
			return
		}
		seen[pid] = struct{}{}
		dirty[pid] = struct{}{}
		e := s.byID[pid]
		if e == nil {
			return
		}
		pid = e.parentID
	}
}

func (s *webAXState) isAncestorSkippedAtGen(e *axEntry, gen uint64) bool {
	seen := make(map[uint32]struct{})
	for pid := e.parentID; pid != 0; {
		if _, dup := seen[pid]; dup {
			return false
		}
		seen[pid] = struct{}{}
		p := s.byID[pid]
		if p == nil {
			return false
		}
		if p.skippedAtGen == gen {
			return true
		}
		pid = p.parentID
	}
	return false
}

func isFinite64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func sanitizeAXNodeGeom(n *platform.AXNode) (x, y, w, h, sx, sy float32) {
	return cleanFinite32(n.X),
		cleanFinite32(n.Y),
		cleanNonNegFinite32(n.W),
		cleanNonNegFinite32(n.H),
		cleanFinite32(n.ShiftX),
		cleanFinite32(n.ShiftY)
}

func (c axClip) clipRect(rx, ry, rw, rh float32) (x, y, w, h float32, visible bool) {
	if !c.active {
		return rx, ry, rw, rh, rw > 0 && rh > 0
	}
	if !isFinite64(float64(rx)) || !isFinite64(float64(ry)) ||
		!isFinite64(float64(rw)) || !isFinite64(float64(rh)) ||
		!isFinite64(float64(c.x)) || !isFinite64(float64(c.y)) ||
		!isFinite64(float64(c.w)) || !isFinite64(float64(c.h)) {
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
	nx, ny, nw, nh, sx, sy := sanitizeAXNodeGeom(n)
	x, y, w, h, vis := c.clipRect(nx, ny, nw, nh)
	if !vis {
		return axClip{active: true}
	}
	return axClip{x: x - sx, y: y - sy, w: w, h: h, active: true}
}

func hasAXAction(n *platform.AXNode, name string) bool {
	return n != nil && slices.Contains(n.Actions, name)
}

func hasAnyAXAction(n *platform.AXNode, names ...string) bool {
	if n == nil {
		return false
	}
	for _, name := range names {
		if slices.Contains(n.Actions, name) {
			return true
		}
	}
	return false
}

func isTableContainerRole(role string) bool {
	return role == "table" || role == "treegrid"
}

func isTextInputRole(role string) bool {
	return role == "textfield" || role == "searchbox"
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

// isInteractiveList checks the pure static predicate for non-table lists
// (excluding dynamic Selected state to avoid role churn).
func isInteractiveList(n *platform.AXNode) bool {
	if n.Multiselectable {
		return true
	}
	for _, c := range n.Children {
		if c == nil || c.Role != "row" {
			continue
		}
		if c.HighlightableSuggestion || hasAnyAXAction(c, "select", "deselect", "press") {
			return true
		}
	}
	return false
}

func hasTableContent(n *platform.AXNode, allowList bool) bool {
	for _, c := range n.Children {
		if c == nil {
			continue
		}
		switch c.Role {
		case "row":
			return true
		case "list":
			if allowList {
				return true
			}
		case "group", "scrollarea":
			if hasTableContent(c, allowList) {
				return true
			}
		}
	}
	return false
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

func tableCellCounts(row *platform.AXNode) (headers, cells int) {
	for _, part := range row.Children {
		if part == nil {
			continue
		}
		switch part.Role {
		case "columnheader":
			headers++
		case "cell", "gridcell":
			cells++
		}
	}
	return headers, cells
}

type axTableBuilder struct {
	plan          axTablePlan
	rows          []*platform.AXNode
	headerCols    int
	realizedCols  int
	isInteractive bool
}

func (b *axTableBuilder) scan(nodes []*platform.AXNode, inDataList bool, depth int) {
	if depth > MaxAXDepth {
		return
	}
	for _, c := range nodes {
		if c == nil {
			continue
		}
		b.visitChild(c, inDataList, depth)
	}
}

func (b *axTableBuilder) visitChild(c *platform.AXNode, inDataList bool, depth int) {
	switch c.Role {
	case "list":
		if b.plan.dataList != nil {
			return
		}
		b.plan.dataList = c
		if c.Multiselectable || hasAXAction(c, "focus") {
			b.isInteractive = true
		}
		b.scan(c.Children, true, depth+1)
	case "group", "scrollarea":
		if !hasTableContent(c, b.plan.dataList == nil) {
			return
		}
		b.plan.wrappers[c] = struct{}{}
		b.scan(c.Children, inDataList, depth+1)
	case "row":
		b.addRow(c)
	}
}

func (b *axTableBuilder) addRow(row *platform.AXNode) {
	headers, cells := tableCellCounts(row)
	isHeader := b.plan.dataList == nil && headers > 0
	if rowHasInteractiveCells(row) {
		b.isInteractive = true
	}
	if isHeader {
		b.plan.rowInfo[row] = axPlannedRow{
			pos:      axTablePos{hasRow: true, rowIdx: b.plan.headerCount},
			isHeader: true,
		}
		b.plan.headerCount++
		b.headerCols = max(b.headerCols, headers)
		return
	}
	b.realizedCols = max(b.realizedCols, cells)
	b.plan.rowInfo[row] = axPlannedRow{isHeader: false}
	b.rows = append(b.rows, row)
}

func buildWebTablePlan(table *platform.AXNode) axTablePlan {
	b := axTableBuilder{
		plan: axTablePlan{
			wrappers: make(map[*platform.AXNode]struct{}),
			rowInfo:  make(map[*platform.AXNode]axPlannedRow),
		},
	}
	if table.Multiselectable || hasAXAction(table, "focus") {
		b.isInteractive = true
	}
	b.scan(table.Children, false, 0)
	dataSeq := 0
	for _, r := range b.rows {
		rowIdx := b.plan.headerCount + dataSeq
		if r.RowIndex != nil && *r.RowIndex >= 0 {
			rowIdx = *r.RowIndex
		} else if r.Index != nil && *r.Index >= 0 {
			rowIdx = b.plan.headerCount + *r.Index
		}
		b.plan.rowInfo[r] = axPlannedRow{pos: axTablePos{hasRow: true, rowIdx: rowIdx}}
		dataSeq++
	}
	b.plan.colCount = resolveTableColCount(table, b.headerCols, b.realizedCols)
	b.plan.rowCount = resolveTableRowCount(table, b.plan.dataList, b.plan.headerCount, dataSeq)
	b.plan.elevated = table.Role == "table" && b.isInteractive
	return b.plan
}

func resolveTableColCount(table *platform.AXNode, headerCols, realizedCols int) int {
	if table.ColumnCount != nil && *table.ColumnCount >= 0 {
		return *table.ColumnCount
	}
	if headerCols > 0 {
		return headerCols
	}
	return realizedCols
}

func resolveTableRowCount(table, dataList *platform.AXNode, headerCount, dataSeq int) int {
	if table.RowCount != nil && *table.RowCount >= 0 {
		return *table.RowCount
	}
	if table.Count != nil && *table.Count >= 0 {
		return *table.Count
	}
	if dataList != nil && dataList.Count != nil && *dataList.Count >= 0 {
		return headerCount + *dataList.Count
	}
	return headerCount + dataSeq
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

func resolveWebARIARole(n *platform.AXNode, ctx axCtx, isDataList, isWrapper bool, tableElevated bool) (role string, roleDesc string, listElevated bool, elevatedTable bool) {
	if isDataList || isWrapper {
		return "none", "", false, false
	}
	switch n.Role {
	case "list":
		if isInteractiveList(n) {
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
		if ctx == axCtxTreeGrid || tableElevated {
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
		if hasAXAction(n, "set_value") || n.Editable {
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

func isSelectedRole(role string, n *platform.AXNode, ctx axCtx, tableElevated bool) bool {
	switch role {
	case "option", "row", "treeitem", "tab":
		return true
	case "gridcell":
		return ctx == axCtxTreeGrid || tableElevated || n.GridView
	default:
		return false
	}
}

func isDerivedReadOnly(n *platform.AXNode) bool {
	if n.ReadOnly {
		return true
	}
	switch n.Role {
	case "textfield", "searchbox", "spinbutton", "datefield", "timefield", "colorwell", "daterangefield":
		return !hasAXAction(n, "set_value")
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
		if parsed, err := strconv.ParseFloat(n.Value, 64); err == nil && isFinite64(parsed) {
			rVal = parsed
			hasVal = true
			attrs["aria-valuenow"] = strconv.FormatFloat(rVal, 'f', -1, 64)
		}
	}
	if !n.Secure && n.ValueText != "" {
		attrs["aria-valuetext"] = n.ValueText
	}
	if role == "slider" && hasAXAction(n, "set_value") && !n.Disabled && !readOnly && hasMin && hasMax && rMin < rMax && !hasChildren {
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
	parentRole    string
	ctx           axCtx
	isDataList    bool
	isWrapper     bool
	tableElevated bool
	tablePos      axTablePos
	tableRowCount int
	tableColCount int
	hasTablePlan  bool
	focusProxyID  string
	proxyFocused  bool
	proxyCanFocus bool
	hasChildren   bool
	winX, winY    float32
	w, h          float32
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
		editable:      n.Editable,
		multiline:     n.Multiline,
		checked:       n.Checked,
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
	role, roleDesc, listElevated, tableElevated := resolveWebARIARole(n, nc.ctx, nc.isDataList, nc.isWrapper, nc.tableElevated)
	readOnly := isDerivedReadOnly(n)
	spec := axRenderSpec{
		role:          role,
		tag:           "div",
		winX:          nc.winX,
		winY:          nc.winY,
		w:             nc.w,
		h:             nc.h,
		isModal:       n.Modal && role != "none",
		isFocused:     (n.Focused || nc.proxyFocused) && role != "none",
		disabled:      n.Disabled,
		readOnly:      readOnly,
		secure:        n.Secure,
		hasSetValue:   hasAXAction(n, "set_value") && !n.Secure,
		focusProxyID:  nc.focusProxyID,
		tableElevated: tableElevated,
		listElevated:  listElevated,
		attrs:         make(map[string]string),
	}
	spec.isNumeric = isRangeARIARole(role, n)
	spec.isTextRole = isTextInputRole(n.Role) || role == "textbox" || role == "searchbox" || role == "combobox"
	spec.actionFP = makeActionFP(n, role, tableElevated, listElevated, readOnly, nc.focusProxyID, nc.hasChildren)

	// Presentational Roles Conflict Resolution: role="none" strips tabindex and
	// every global ARIA attribute.
	if role == "none" {
		return spec
	}

	applyTextAndLabelAttrs(&spec, n, role, roleDesc, nc.hasChildren)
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
	if !n.Disabled && (spec.isFocused || hasAXAction(n, "focus") || nc.proxyCanFocus || isFocusableARIARole(role)) {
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
	}
}

func applyStateAttrs(spec *axRenderSpec, n *platform.AXNode, role string, nc axNodeContext, readOnly bool) {
	if ck, cv := resolveCheckedAttr(role, n.Checked); ck != "" {
		spec.attrs[ck] = cv
	}
	if n.Selected || isSelectedRole(role, n, nc.ctx, nc.tableElevated) {
		setBoolAttr(spec.attrs, "aria-selected", n.Selected)
	}
	if n.Disabled {
		spec.attrs["aria-disabled"] = "true"
	}
	if readOnly {
		spec.attrs["aria-readonly"] = "true"
	}
	if n.Required {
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
	setAttrIfNonEmpty(spec.attrs, "aria-live", n.Live)
	if n.LiveAtomic {
		spec.attrs["aria-atomic"] = "true"
	}
	if n.Multiselectable {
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
	if isTableContainerRole(role) || role == "grid" {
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
	if nc.tablePos.hasRow {
		spec.attrs["aria-rowindex"] = strconv.Itoa(nc.tablePos.rowIdx + 1)
	} else if n.RowIndex != nil && *n.RowIndex >= 0 {
		spec.attrs["aria-rowindex"] = strconv.Itoa(*n.RowIndex + 1)
	}
	if nc.tablePos.hasCol {
		spec.attrs["aria-colindex"] = strconv.Itoa(nc.tablePos.colIdx + 1)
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
	parentRole    string
	dx, dy        float32
	clip          axClip
	ctx           axCtx
	tablePlan     *axTablePlan
	tableElevated bool
	tablePos      axTablePos
	depth         int
	idx           int
	isDataList    bool
	isWrapper     bool
}

func (s *webAXState) sync(root *platform.AXNode) (axPatch, bool, bool) {
	if !s.active {
		return axPatch{}, false, false
	}
	s.ensureMaps()
	fullReset := s.needsFullReset
	if root == nil {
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
		s.clearTree()
		seq, seqOK := s.nextPatchSeq()
		if !seqOK {
			return axPatch{}, false, true
		}
		s.needsFullReset = false
		return axPatch{patchSeq: seq, fullReset: true}, true, false
	}

	return s.finalizePatch(rootID, ws, fullReset)
}

func (s *webAXState) newWalkState(fullReset bool, pinned map[*platform.AXNode]struct{}) *axWalkState {
	budget := max(0, MaxAXNodes-len(pinned))
	return &axWalkState{
		ax:            s,
		gen:           s.curGen,
		fullReset:     fullReset,
		dirtyParents:  make(map[uint32]struct{}),
		visiting:      make(map[*platform.AXNode]bool),
		pinned:        pinned,
		regularBudget: budget,
		visited:       make(map[uint32]struct{}),
		visitedPtrs:   make(map[*platform.AXNode]struct{}),
	}
}

func (s *webAXState) walkRoot(root *platform.AXNode, ws *axWalkState) (uint32, bool) {
	if root.Role == "webview" {
		s.rootChildIDs = nil
		return 0, false
	}
	entry := s.walkNode(root, axWalkFrame{depth: 0, idx: 0}, ws)
	if entry == nil {
		s.rootChildIDs = nil
		return 0, false
	}
	s.rootChildIDs = []uint32{entry.id}
	s.focusNodeID = entry.subtreeFocusID
	if entry.subtreeFocusedModalID != 0 {
		s.modalNodeID = entry.subtreeFocusedModalID
	} else {
		s.modalNodeID = entry.subtreeModalID
	}
	return entry.id, true
}

func (ws *axWalkState) consumeBudget(n *platform.AXNode) bool {
	if ws.pinned != nil {
		if _, isPinned := ws.pinned[n]; isPinned {
			if ws.pinnedUsed >= len(ws.pinned) || ws.regularUsed+ws.pinnedUsed >= MaxAXNodes {
				ws.truncated = true
				return false
			}
			ws.pinnedUsed++
			return true
		}
	}
	if ws.regularUsed >= ws.regularBudget {
		ws.truncated = true
		return false
	}
	ws.regularUsed++
	return true
}

func (s *webAXState) lookupOrAllocEntry(n *platform.AXNode, frame axWalkFrame, ws *axWalkState) (*axEntry, bool) {
	key := axKey{parentID: frame.parentID, idx: frame.idx}
	if n.ID != "" {
		key = axKey{semanticID: n.ID}
	}
	existing := s.byKey[key]
	if existing != nil && existing.gen == ws.gen {
		// Prevent duplicate semanticID usurpation within the same frame.
		if n.ID == "" {
			return nil, false
		}
		key = axKey{parentID: frame.parentID, idx: frame.idx}
		existing = s.byKey[key]
		if existing != nil && existing.gen == ws.gen {
			return nil, false
		}
	}
	if existing != nil && n.ID != "" && existing.parentID != frame.parentID && s.isAncestorSkippedAtGen(existing, ws.gen) {
		// SemanticID already lives inside an O(1)-skipped subtree this frame.
		return nil, false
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
	if e == nil || ws.fullReset || !e.subtreeComplete || e.source != n {
		return false
	}
	if e.parentID != frame.parentID || e.dx != frame.dx || e.dy != frame.dy ||
		e.clip != frame.clip || e.collection != frame.ctx || e.tablePos != frame.tablePos ||
		e.isDataList != frame.isDataList || e.isWrapper != frame.isWrapper ||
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
	if !ws.consumeBudget(n) {
		return nil
	}
	e, isNew := s.lookupOrAllocEntry(n, frame, ws)
	if e == nil {
		return nil
	}
	ws.visiting[n] = true
	defer delete(ws.visiting, n)

	ws.visited[e.id] = struct{}{}
	ws.visitedPtrs[n] = struct{}{}
	nx, ny, nw, nh, sx, sy := sanitizeAXNodeGeom(n)
	childDX, childDY, childClip := frame.dx, frame.dy, frame.clip
	if n.Scroller {
		childDX += sx
		childDY += sy
		childClip = frame.clip.childClipFor(n)
	}

	childCtx, nextTablePlan, nextTableElevated := s.resolveChildContext(n, frame)
	childIDs, childSummary, complete := s.walkChildren(n, e.id, childDX, childDY, childClip, childCtx, nextTablePlan, nextTableElevated, frame, ws)

	selfTableElevated := frame.tableElevated
	if isTableContainerRole(n.Role) {
		selfTableElevated = nextTableElevated
	}
	nc := s.buildNodeContext(n, frame, nextTablePlan, selfTableElevated, nx, ny, nw, nh, len(childIDs) > 0)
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
	e.gen = ws.gen
	e.skippedAtGen = ws.gen
	ws.visited[e.id] = struct{}{}
	if e.source != nil {
		ws.visitedPtrs[e.source] = struct{}{}
	}
	for _, cid := range e.childIDs {
		if child := s.byID[cid]; child != nil {
			s.markSubtreeVisited(child, ws)
		}
	}
}

func (s *webAXState) resolveChildContext(n *platform.AXNode, frame axWalkFrame) (axCtx, *axTablePlan, bool) {
	if isTableContainerRole(n.Role) {
		plan := buildWebTablePlan(n)
		ctx := axCtxTable
		if n.Role == "treegrid" {
			ctx = axCtxTreeGrid
		}
		return ctx, &plan, plan.elevated
	}
	if frame.isDataList || frame.isWrapper {
		return frame.ctx, frame.tablePlan, frame.tableElevated
	}
	if n.Role == "row" && (frame.ctx == axCtxTable || frame.ctx == axCtxTreeGrid) {
		return frame.ctx, nil, frame.tableElevated
	}
	if n.Role == "listbox" {
		return axCtxListbox, nil, false
	}
	if n.Role == "list" {
		if isInteractiveList(n) {
			return axCtxListbox, nil, false
		}
		return axCtxList, nil, false
	}
	return axCtxNone, nil, false
}

type axSubtreeSummary struct {
	count          uint32
	focusID        uint32
	focusedModalID uint32
	modalID        uint32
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
	isTableRow := n.Role == "row" && (parentFrame.ctx == axCtxTable || parentFrame.ctx == axCtxTreeGrid)
	for i, c := range n.Children {
		if c == nil || c.Role == "webview" {
			continue
		}
		cf := axWalkFrame{
			parentID:      parentID,
			parentRole:    n.Role,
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
			} else if _, ok := tablePlan.wrappers[c]; ok {
				cf.isWrapper = true
			} else if ri, ok := tablePlan.rowInfo[c]; ok {
				cf.tablePos = ri.pos
			}
		}
		if isTableRow && isTableCell(c.Role) {
			cf.tablePos = nextCellTablePos(parentFrame.tablePos, c, &colSeq)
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
		if sum.focusedModalID == 0 && child.subtreeFocusedModalID != 0 {
			sum.focusedModalID = child.subtreeFocusedModalID
		}
		if sum.modalID == 0 && child.subtreeModalID != 0 {
			sum.modalID = child.subtreeModalID
		}
	}
	return ids, sum, complete
}

func isTableCell(role string) bool {
	return role == "cell" || role == "gridcell" || role == "columnheader"
}

func nextCellTablePos(rowPos axTablePos, cell *platform.AXNode, colSeq *int) axTablePos {
	rowIdx := rowPos.rowIdx
	hasRow := rowPos.hasRow
	if cell.RowIndex != nil && *cell.RowIndex >= 0 {
		rowIdx = *cell.RowIndex
		hasRow = true
	}
	colIdx := *colSeq
	if cell.ColumnIndex != nil && *cell.ColumnIndex >= 0 {
		colIdx = *cell.ColumnIndex
	}
	*colSeq = colIdx + 1
	return axTablePos{hasRow: hasRow, hasCol: true, rowIdx: rowIdx, colIdx: colIdx}
}

func (s *webAXState) buildNodeContext(
	n *platform.AXNode,
	frame axWalkFrame,
	tablePlan *axTablePlan,
	tableElevated bool,
	nx, ny, nw, nh float32,
	hasChildren bool,
) axNodeContext {
	nc := axNodeContext{
		parentRole:    frame.parentRole,
		ctx:           frame.ctx,
		isDataList:    frame.isDataList,
		isWrapper:     frame.isWrapper,
		tableElevated: tableElevated,
		tablePos:      frame.tablePos,
		hasChildren:   hasChildren,
		winX:          cleanFinite32(nx + frame.dx),
		winY:          cleanFinite32(ny + frame.dy),
		w:             nw,
		h:             nh,
	}
	if isTableContainerRole(n.Role) && tablePlan != nil {
		nc.hasTablePlan = true
		nc.tableRowCount = tablePlan.rowCount
		nc.tableColCount = tablePlan.colCount
		if tablePlan.dataList != nil && tablePlan.dataList.ID != "" {
			if !n.Focused && tablePlan.dataList.Focused {
				nc.proxyFocused = true
			}
			if !hasAXAction(n, "focus") && (hasAXAction(tablePlan.dataList, "focus") || tablePlan.dataList.Focused) {
				nc.focusProxyID = tablePlan.dataList.ID
				nc.proxyCanFocus = hasAXAction(tablePlan.dataList, "focus")
			}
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
	if e.semanticID != "" && e.semanticID != n.ID {
		delete(s.bySemanticID, e.semanticID)
	}
	e.source = n
	e.semanticID = n.ID
	if n.ID != "" {
		s.bySemanticID[n.ID] = e
	}
	e.parentID = frame.parentID
	e.origRole = n.Role
	e.role = spec.role
	e.tag = spec.tag
	e.dx = frame.dx
	e.dy = frame.dy
	e.clip = frame.clip
	e.collection = frame.ctx
	e.tablePos = frame.tablePos
	e.isDataList = frame.isDataList
	e.isWrapper = frame.isWrapper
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
	e.readOnly = spec.readOnly
	e.secure = spec.secure
	e.isNumeric = spec.isNumeric
	e.isTextRole = spec.isTextRole
	e.isModal = spec.isModal
	e.isFocused = spec.isFocused
	e.focusable = spec.focusable
	e.useRangeInput = spec.useRangeInput
	e.rangeMin = spec.rangeMin
	e.rangeMax = spec.rangeMax
	e.rangeValue = spec.rangeValue
	e.text = spec.text
	e.attrs = spec.attrs
	e.actionFP = spec.actionFP
	e.gen = ws.gen
	e.skippedAtGen = 0
	e.subtreeCount = sum.count
	e.subtreeComplete = complete
	e.subtreeFocusID = sum.focusID
	if spec.isFocused && e.subtreeFocusID == 0 {
		e.subtreeFocusID = e.id
	}
	e.subtreeFocusedModalID = sum.focusedModalID
	if spec.isModal && e.subtreeFocusID != 0 {
		e.subtreeFocusedModalID = e.id
	}
	e.subtreeModalID = sum.modalID
	if spec.isModal {
		e.subtreeModalID = e.id
	}
	if n.ActiveDescendantID != "" && e.role != "none" {
		e.activeDescSemanticID = n.ActiveDescendantID
		s.activeDescOwners[e.id] = struct{}{}
	} else {
		e.activeDescSemanticID = ""
		delete(s.activeDescOwners, e.id)
	}
	s.markAncestorsDirty(ws.dirtyParents, frame.parentID)
}

func (s *webAXState) collectMissingCriticalPaths(root *platform.AXNode, visited map[uint32]struct{}, visitedPtrs map[*platform.AXNode]struct{}) (map[*platform.AXNode]struct{}, bool) {
	activeIDs := make(map[string]struct{})
	var collectActive func(n *platform.AXNode, depth int, seen map[*platform.AXNode]bool)
	collectActive = func(n *platform.AXNode, depth int, seen map[*platform.AXNode]bool) {
		if n == nil || depth > MaxAXDepth || seen[n] {
			return
		}
		seen[n] = true
		if n.ActiveDescendantID != "" {
			activeIDs[n.ActiveDescendantID] = struct{}{}
		}
		for _, c := range n.Children {
			collectActive(c, depth+1, seen)
		}
	}
	collectActive(root, 0, make(map[*platform.AXNode]bool))

	pinned := make(map[*platform.AXNode]struct{})
	missing := false
	path := make([]*platform.AXNode, 0, 32)
	seen := make(map[*platform.AXNode]bool)

	var scan func(n *platform.AXNode, depth int)
	scan = func(n *platform.AXNode, depth int) {
		if n == nil || n.Role == "webview" || depth > MaxAXDepth || seen[n] {
			return
		}
		seen[n] = true
		path = append(path, n)
		_, isTarget := activeIDs[n.ID]
		isCrit := n.Focused || n.Modal || isTarget
		if isCrit {
			if !s.isNodeVisited(n, visited, visitedPtrs) {
				missing = true
			}
			for _, anc := range path {
				if _, ok := pinned[anc]; ok {
					continue
				}
				if len(pinned) >= MaxAXPinnedNodes {
					break
				}
				pinned[anc] = struct{}{}
			}
		}
		for _, c := range n.Children {
			scan(c, depth+1)
		}
		path = path[:len(path)-1]
	}
	scan(root, 0)
	return pinned, missing
}

func (s *webAXState) isNodeVisited(n *platform.AXNode, visited map[uint32]struct{}, visitedPtrs map[*platform.AXNode]struct{}) bool {
	if _, ok := visitedPtrs[n]; ok {
		return true
	}
	if n.ID != "" {
		if e := s.bySemanticID[n.ID]; e != nil {
			_, ok := visited[e.id]
			return ok
		}
	}
	return false
}

func (s *webAXState) resolveActiveDescendants(gen uint64) {
	for ownerID := range s.activeDescOwners {
		owner := s.byID[ownerID]
		if owner == nil || owner.gen != gen {
			delete(s.activeDescOwners, ownerID)
			continue
		}
		owner.activeDescNodeID = 0
		owner.ownsIDs = nil
		owner.controlsIDs = nil
		target := s.bySemanticID[owner.activeDescSemanticID]
		if target == nil || target.gen != gen {
			continue
		}
		owner.activeDescNodeID = target.id
		if s.isDescendantOrSelf(target.id, owner.id) {
			continue
		}
		popupID := s.findIndependentPopup(target.id, owner.id)
		if popupID != 0 {
			owner.ownsIDs = []uint32{popupID}
			if owner.role == "combobox" {
				owner.controlsIDs = []uint32{popupID}
			}
		} else {
			owner.ownsIDs = []uint32{target.id}
		}
	}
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

func (s *webAXState) finalizePatch(rootID uint32, ws *axWalkState, fullReset bool) (axPatch, bool, bool) {
	// Retire entries not seen in this generation.
	var removes []uint32
	for id, e := range s.byID {
		if e.gen == ws.gen {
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
	}
	s.resolveActiveDescendants(ws.gen)

	var upserts []axPatchUpsert
	s.collectUpserts(rootID, ws.gen, fullReset, &upserts)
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

func (s *webAXState) collectUpserts(nodeID uint32, gen uint64, fullReset bool, out *[]axPatchUpsert) {
	e := s.byID[nodeID]
	if e == nil || e.gen != gen {
		return
	}
	sig := computeEntrySig(e)
	if fullReset || sig != e.lastSentSig {
		e.lastSentSig = sig
		attrsCopy := make(map[string]string, len(e.attrs))
		maps.Copy(attrsCopy, e.attrs)
		*out = append(*out, axPatchUpsert{
			id:            e.id,
			parentID:      e.parentID,
			tag:           e.tag,
			role:          e.role,
			text:          e.text,
			actionEpoch:   e.actionEpoch,
			winX:          e.winX,
			winY:          e.winY,
			w:             e.w,
			h:             e.h,
			focusable:     e.focusable,
			disabled:      e.disabled,
			isModal:       e.isModal,
			useRangeInput: e.useRangeInput,
			rangeMin:      e.rangeMin,
			rangeMax:      e.rangeMax,
			rangeValue:    e.rangeValue,
			attrs:         attrsCopy,
			childIDs:      slices.Clone(e.childIDs),
			ownsIDs:       slices.Clone(e.ownsIDs),
			controlsIDs:   slices.Clone(e.controlsIDs),
			activeDescID:  e.activeDescNodeID,
		})
	}
	for _, cid := range e.childIDs {
		s.collectUpserts(cid, gen, fullReset, out)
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
			if s.isDescendantOrSelf(targetID, oid) || s.isDescendantOrSelf(oid, targetID) {
				return true
			}
		}
	}
	return false
}

func (s *webAXState) resolveAction(nodeID, epoch uint32, code uint8) (targetID, action string, ok bool) {
	e := s.byID[nodeID]
	if e == nil || e.actionEpoch != epoch || e.disabled || !s.isAllowedByModal(nodeID) {
		return "", "", false
	}
	if code == AXActionFocus {
		if e.semanticID != "" && slices.Contains(e.actions, "focus") {
			return e.semanticID, "focus", true
		}
		if e.focusProxyID != "" {
			proxy := s.bySemanticID[e.focusProxyID]
			if proxy != nil && !proxy.disabled && slices.Contains(proxy.actions, "focus") {
				return proxy.semanticID, "focus", true
			}
		}
		return "", "", false
	}
	if e.semanticID == "" {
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
		return "", false
	}
}

func (s *webAXState) resolveSetValue(nodeID, epoch uint32, val string, textComposing bool) (semanticID string, isNumeric bool, isText bool, ok bool) {
	e := s.byID[nodeID]
	if e == nil || e.actionEpoch != epoch || e.disabled || e.secure || e.readOnly || e.semanticID == "" {
		return "", false, false, false
	}
	if !s.isAllowedByModal(nodeID) || !slices.Contains(e.actions, "set_value") {
		return "", false, false, false
	}
	if e.isNumeric {
		parsed, err := strconv.ParseFloat(val, 64)
		if err != nil || !isFinite64(parsed) {
			return "", false, false, false
		}
		return e.semanticID, true, false, true
	}
	if e.isTextRole {
		if textComposing {
			return "", false, false, false
		}
		return e.semanticID, false, true, true
	}
	return e.semanticID, false, false, true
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

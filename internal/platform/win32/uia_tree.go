package win32

import (
	"math"
	"slices"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

const (
	uiaMaxTreeDepth = 256

	uiaControlTypeButton      int32 = 50000
	uiaControlTypeCheckBox    int32 = 50002
	uiaControlTypeComboBox    int32 = 50003
	uiaControlTypeEdit        int32 = 50004
	uiaControlTypeHyperlink   int32 = 50005
	uiaControlTypeImage       int32 = 50006
	uiaControlTypeListItem    int32 = 50007
	uiaControlTypeList        int32 = 50008
	uiaControlTypeMenu        int32 = 50009
	uiaControlTypeMenuBar     int32 = 50010
	uiaControlTypeMenuItem    int32 = 50011
	uiaControlTypeProgressBar int32 = 50012
	uiaControlTypeRadioButton int32 = 50013
	uiaControlTypeSlider      int32 = 50015
	uiaControlTypeSpinner     int32 = 50016
	uiaControlTypeTab         int32 = 50018
	uiaControlTypeTabItem     int32 = 50019
	uiaControlTypeText        int32 = 50020
	uiaControlTypeToolBar     int32 = 50021
	uiaControlTypeTree        int32 = 50023
	uiaControlTypeTreeItem    int32 = 50024
	uiaControlTypeGroup       int32 = 50026
	uiaControlTypeDataGrid    int32 = 50028
	uiaControlTypeDataItem    int32 = 50029
	uiaControlTypeDocument    int32 = 50030
	uiaControlTypeWindow      int32 = 50032
	uiaControlTypePane        int32 = 50033
	uiaControlTypeHeaderItem  int32 = 50035
	uiaControlTypeTable       int32 = 50036
	uiaControlTypeSeparator   int32 = 50038

	uiaPropProcessID             int32 = 30002
	uiaPropControlType           int32 = 30003
	uiaPropName                  int32 = 30005
	uiaPropHasKeyboardFocus      int32 = 30008
	uiaPropIsKeyboardFocusable   int32 = 30009
	uiaPropIsEnabled             int32 = 30010
	uiaPropAutomationID          int32 = 30011
	uiaPropHelpText              int32 = 30013
	uiaPropIsControlElement      int32 = 30016
	uiaPropIsContentElement      int32 = 30017
	uiaPropIsPassword            int32 = 30019
	uiaPropIsOffscreen           int32 = 30022
	uiaPropOrientation           int32 = 30023
	uiaPropFrameworkID           int32 = 30024
	uiaPropIsRequiredForForm     int32 = 30025
	uiaPropAriaRole              int32 = 30101
	uiaPropAriaProperties        int32 = 30102
	uiaPropIsDataValidForForm    int32 = 30103
	uiaPropLiveSetting           int32 = 30135
	uiaPropPositionInSet         int32 = 30152
	uiaPropSizeOfSet             int32 = 30153
	uiaPropLevel                 int32 = 30154
	uiaPropLandmarkType          int32 = 30157
	uiaPropLocalizedLandmarkType int32 = 30158
	uiaPropFullDescription       int32 = 30159
	uiaPropHeadingLevel          int32 = 30173
	uiaPropIsDialog              int32 = 30174

	uiaLandmarkCustom        int32 = 80000
	uiaLandmarkForm          int32 = 80001
	uiaLandmarkMain          int32 = 80002
	uiaLandmarkNavigation    int32 = 80003
	uiaLandmarkSearch        int32 = 80004
	uiaHeadingLevelNone      int32 = 80050
	uiaOrientationNone       int32 = 0
	uiaOrientationHorizontal int32 = 1
	uiaOrientationVertical   int32 = 2
	uiaLiveSettingOff        int32 = 0
	uiaLiveSettingPolite     int32 = 1
	uiaLiveSettingAssertive  int32 = 2

	uiaNavParent          int32 = 0
	uiaNavNextSibling     int32 = 1
	uiaNavPreviousSibling int32 = 2
	uiaNavFirstChild      int32 = 3
	uiaNavLastChild       int32 = 4

	uiaStructChildAdded          int32 = 0
	uiaStructChildRemoved        int32 = 1
	uiaStructChildrenInvalidated int32 = 2
	uiaStructChildrenReordered   int32 = 5

	uiaAppendRuntimeID int32 = 3 //nolint:unused // Used by uia_bridge_windows.go.
)

type uiaPropKind uint8

const (
	uiaPropEmpty uiaPropKind = iota
	uiaPropI4
	uiaPropBool
	uiaPropBSTR
	uiaPropR8
)

type uiaPropValue struct {
	kind uiaPropKind
	i4   int32
	b    bool
	str  string
	r8   float64
}

func uiaEmptyProp() uiaPropValue      { return uiaPropValue{} }
func uiaI4Prop(v int32) uiaPropValue  { return uiaPropValue{kind: uiaPropI4, i4: v} }
func uiaBoolProp(v bool) uiaPropValue { return uiaPropValue{kind: uiaPropBool, b: v} }
func uiaBSTRProp(s string) uiaPropValue {
	return uiaPropValue{kind: uiaPropBSTR, str: s}
}
func uiaOptionalBSTRProp(s string) uiaPropValue {
	if s == "" {
		return uiaEmptyProp()
	}
	return uiaBSTRProp(s)
}
func uiaR8Prop(v float64) uiaPropValue { return uiaPropValue{kind: uiaPropR8, r8: v} }

type uiaRectF struct {
	x, y, w, h float64
}

func (r uiaRectF) finite() bool {
	return !math.IsNaN(r.x) && !math.IsNaN(r.y) && !math.IsNaN(r.w) && !math.IsNaN(r.h) &&
		!math.IsInf(r.x, 0) && !math.IsInf(r.y, 0) && !math.IsInf(r.w, 0) && !math.IsInf(r.h, 0)
}

func (r uiaRectF) empty() bool {
	return !r.finite() || r.w <= 0 || r.h <= 0
}

func (r uiaRectF) intersect(clip uiaRectF) uiaRectF {
	if r.empty() || clip.empty() {
		return uiaRectF{}
	}
	left := max(r.x, clip.x)
	top := max(r.y, clip.y)
	right := min(r.x+r.w, clip.x+clip.w)
	bottom := min(r.y+r.h, clip.y+clip.h)
	if right <= left || bottom <= top {
		return uiaRectF{}
	}
	return uiaRectF{x: left, y: top, w: right - left, h: bottom - top}
}

// uiaNodeKey uniquely identifies a semantic node in one window tree.
// Root uses parentRuntimeID == -1; unique explicit IDs use {id: id};
// anonymous and duplicate-ID nodes use {parentRuntimeID, childIndex}.
type uiaNodeKey struct {
	id              string
	parentRuntimeID int32
	childIndex      int
}

var uiaRootKey = uiaNodeKey{parentRuntimeID: -1}

type uiaCollectionKind uint8

const (
	uiaCollNone uiaCollectionKind = iota
	uiaCollList
	uiaCollListBox
	uiaCollTable
	uiaCollTreeGrid
	uiaCollGrid
	uiaCollTree
	uiaCollTabList
	uiaCollRadioGroup
	uiaCollMenu
	uiaCollTableRow
)

func (k uiaCollectionKind) isTableLike() bool {
	return k == uiaCollTable || k == uiaCollTreeGrid || k == uiaCollGrid
}

func (k uiaCollectionKind) isNonTableSelectContainer() bool {
	switch k {
	case uiaCollListBox, uiaCollTree, uiaCollTabList, uiaCollRadioGroup, uiaCollMenu:
		return true
	default:
		return false
	}
}

type uiaCollectionContext struct {
	kind            uiaCollectionKind
	container       *uiaNodeRecord
	setSize         int
	multiselectable bool
}

type uiaAnonEntry struct {
	slot        int
	role        string
	controlType int32
}

type uiaNodeProps struct {
	role                  string
	controlType           int32
	name                  string
	automationID          string
	helpText              string
	fullDescription       string
	ariaRole              string
	ariaProperties        string
	localizedLandmarkType string

	isControl   bool
	isContent   bool
	isEnabled   bool
	isFocusable bool
	isPassword  bool
	isRequired  bool
	isDataValid bool
	isDialog    bool
	offscreen   bool

	hasOrientation bool
	orientation    int32
	hasLiveSetting bool
	liveSetting    int32
	hasPosInSet    bool
	posInSet       int32
	hasSizeOfSet   bool
	sizeOfSet      int32
	hasLevel       bool
	level          int32
	hasLandmark    bool
	landmarkType   int32
	hasHeadingLvl  bool
	headingLevel   int32
}

type uiaNodeRecord struct {
	key       uiaNodeKey
	runtimeID int32
	treeGen   uint64
	retired   bool

	parent   *uiaNodeRecord
	children []*uiaNodeRecord
	anonSig  []uiaAnonEntry

	props        uiaNodeProps
	clientBounds uiaRectF

	patternMask            uint32
	pat                    uiaPatternState
	source                 *platform.AXNode
	selContainer           *uiaNodeRecord
	selectedCount          int
	inflightFallbackIntent uiaPendingIntent
	inflightFallbackGen    uint64

	comBase uintptr //nolint:unused // Used by uia_bridge_windows.go.
	comSlot int32   //nolint:unused // Used by uia_bridge_windows.go.
	comGen  uint32  //nolint:unused // Used by uia_bridge_windows.go.
}

type uiaRoleSpec struct {
	controlType int32
	ariaRole    string
}

// uiaRoleTable covers all 63 AccessKit-mapped roles plus native webview (64).
var uiaRoleTable = map[string]uiaRoleSpec{
	"window":           {uiaControlTypeWindow, ""},
	"dialog":           {uiaControlTypeWindow, ""},
	"alertdialog":      {uiaControlTypeWindow, "alertdialog"},
	"button":           {uiaControlTypeButton, ""},
	"checkbox":         {uiaControlTypeCheckBox, ""},
	"switch":           {uiaControlTypeButton, "switch"},
	"radio":            {uiaControlTypeRadioButton, ""},
	"textfield":        {uiaControlTypeEdit, ""},
	"searchbox":        {uiaControlTypeEdit, "searchbox"},
	"combobox":         {uiaControlTypeComboBox, ""},
	"datefield":        {uiaControlTypeEdit, "datefield"},
	"timefield":        {uiaControlTypeEdit, "timefield"},
	"daterangefield":   {uiaControlTypeGroup, ""},
	"colorwell":        {uiaControlTypeButton, "colorwell"},
	"statictext":       {uiaControlTypeText, ""},
	"text":             {uiaControlTypeText, ""},
	"heading":          {uiaControlTypeText, "heading"},
	"document":         {uiaControlTypeDocument, "document"},
	"article":          {uiaControlTypeGroup, "article"},
	"paragraph":        {uiaControlTypeText, "paragraph"},
	"blockquote":       {uiaControlTypeGroup, "blockquote"},
	"code":             {uiaControlTypeGroup, "code"},
	"listitem":         {uiaControlTypeListItem, ""},
	"image":            {uiaControlTypeImage, ""},
	"link":             {uiaControlTypeHyperlink, ""},
	"list":             {uiaControlTypeList, ""},
	"listbox":          {uiaControlTypeList, "listbox"},
	"option":           {uiaControlTypeListItem, ""},
	"tree":             {uiaControlTypeTree, ""},
	"treeitem":         {uiaControlTypeTreeItem, ""},
	"table":            {uiaControlTypeTable, "table"},
	"treegrid":         {uiaControlTypeDataGrid, "treegrid"},
	"grid":             {uiaControlTypeDataGrid, ""},
	"row":              {uiaControlTypeListItem, ""},
	"cell":             {uiaControlTypeDataItem, ""},
	"gridcell":         {uiaControlTypeDataItem, ""},
	"columnheader":     {uiaControlTypeHeaderItem, ""},
	"group":            {uiaControlTypeGroup, ""},
	"radiogroup":       {uiaControlTypeGroup, ""},
	"scrollarea":       {uiaControlTypePane, ""},
	"tablist":          {uiaControlTypeTab, ""},
	"tab":              {uiaControlTypeTabItem, ""},
	"tabpanel":         {uiaControlTypePane, "tabpanel"},
	"toolbar":          {uiaControlTypeToolBar, ""},
	"separator":        {uiaControlTypeSeparator, ""},
	"webview":          {uiaControlTypePane, ""},
	"slider":           {uiaControlTypeSlider, ""},
	"spinbutton":       {uiaControlTypeSpinner, ""},
	"progressbar":      {uiaControlTypeProgressBar, ""},
	"menubar":          {uiaControlTypeMenuBar, ""},
	"menu":             {uiaControlTypeMenu, ""},
	"menuitem":         {uiaControlTypeMenuItem, ""},
	"menuitemcheckbox": {uiaControlTypeMenuItem, ""},
	"menuitemradio":    {uiaControlTypeMenuItem, ""},
	"status":           {uiaControlTypeGroup, "status"},
	"alert":            {uiaControlTypeGroup, "alert"},
	"banner":           {uiaControlTypeGroup, ""},
	"navigation":       {uiaControlTypeGroup, ""},
	"main":             {uiaControlTypeGroup, ""},
	"complementary":    {uiaControlTypeGroup, ""},
	"contentinfo":      {uiaControlTypeGroup, ""},
	"search":           {uiaControlTypeGroup, ""},
	"region":           {uiaControlTypeGroup, ""},
	"form":             {uiaControlTypeGroup, ""},
}

func uiaResolveControlType(src *platform.AXNode, isRoot bool, parentCtx uiaCollectionContext) (int32, bool) {
	if isRoot {
		return uiaControlTypeWindow, true
	}
	if src.Role == "row" && parentCtx.kind.isTableLike() {
		return uiaControlTypeDataItem, true
	}
	spec, known := uiaRoleTable[src.Role]
	if !known {
		return uiaControlTypeGroup, false
	}
	return spec.controlType, true
}

func uiaIsControlAndContent(src *platform.AXNode, isRoot, known, passthroughList bool) (isControl, isContent bool) {
	if isRoot {
		return true, true
	}
	if !known || passthroughList {
		return false, false
	}
	switch src.Role {
	case "group":
		isControl = src.Label != "" || src.Count != nil
	case "region", "form":
		isControl = src.Label != ""
	default:
		isControl = true
	}
	if !isControl {
		return false, false
	}
	switch src.Role {
	case "separator", "scrollarea", "toolbar", "menubar", "menu":
		return true, false
	default:
		return true, true
	}
}

func uiaIsCollectionMemberRole(role string) bool {
	switch role {
	case "row", "option", "listitem", "treeitem", "tab", "radio",
		"menuitem", "menuitemcheckbox", "menuitemradio":
		return true
	default:
		return false
	}
}

func uiaSupportsOrientation(role string) bool {
	switch role {
	case "scrollbar", "slider", "splitter", "separator", "tablist",
		"toolbar", "listbox", "menu", "menubar", "radiogroup", "progressbar":
		return true
	default:
		return false
	}
}

func uiaIsSelectableAriaRole(role string) bool {
	switch role {
	case "tab", "option", "treeitem", "row", "gridcell":
		return true
	default:
		return false
	}
}

func uiaIsPassthroughList(role string, parentCtx uiaCollectionContext) bool {
	return parentCtx.kind.isTableLike() && role == "list"
}

func uiaIsDialogRole(role string) bool {
	return role == "dialog" || role == "alertdialog"
}

func uiaPositiveInt(p *int) int {
	if p == nil || *p <= 0 {
		return 0
	}
	return *p
}

func uiaAdvanceCollection(src *platform.AXNode, parentCtx uiaCollectionContext) (next uiaCollectionContext, isNewContainer bool) {
	if parentCtx.kind.isTableLike() {
		switch src.Role {
		case "list", "group", "scrollarea":
			next = parentCtx
			next.multiselectable = next.multiselectable || src.Multiselectable
			if n := uiaPositiveInt(src.Count); n > 0 {
				next.setSize = n
			}
			return next, false
		case "row":
			return uiaCollectionContext{
				kind:            uiaCollTableRow,
				container:       parentCtx.container,
				multiselectable: parentCtx.multiselectable,
			}, false
		}
	}
	if parentCtx.kind.isNonTableSelectContainer() && (src.Role == "group" || src.Role == "scrollarea") {
		next = parentCtx
		next.multiselectable = next.multiselectable || src.Multiselectable
		if n := uiaPositiveInt(src.Count); n > 0 {
			next.setSize = n
		}
		return next, false
	}
	if parentCtx.kind == uiaCollTree && src.Role == "treeitem" {
		return uiaCollectionContext{
			kind:            uiaCollTree,
			container:       parentCtx.container,
			multiselectable: parentCtx.multiselectable,
		}, false
	}
	if uiaIsCollectionMemberRole(src.Role) || src.Role == "cell" || src.Role == "gridcell" || src.Role == "columnheader" {
		return uiaCollectionContext{}, false
	}
	var kind uiaCollectionKind
	switch src.Role {
	case "table":
		kind = uiaCollTable
	case "treegrid":
		kind = uiaCollTreeGrid
	case "grid":
		kind = uiaCollGrid
	case "listbox":
		kind = uiaCollListBox
	case "list":
		kind = uiaCollList
		if axplan.IsInteractiveList(src) {
			kind = uiaCollListBox
		}
	case "tree":
		kind = uiaCollTree
	case "tablist":
		kind = uiaCollTabList
	case "radiogroup":
		kind = uiaCollRadioGroup
	case "menu", "menubar":
		kind = uiaCollMenu
	default:
		return uiaCollectionContext{}, false
	}
	return uiaCollectionContext{kind: kind, setSize: uiaPositiveInt(src.Count), multiselectable: src.Multiselectable}, true
}

func uiaNextCollectionContext(src *platform.AXNode, parent *uiaNodeRecord, parentCtx uiaCollectionContext) uiaCollectionContext {
	next, isNew := uiaAdvanceCollection(src, parentCtx)
	if isNew {
		next.container = parent
	}
	return next
}

func escapeUIAAriaValue(s string) string {
	if !strings.ContainsAny(s, `\;=`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i := range len(s) {
		switch c := s[i]; c {
		case '\\', ';', '=':
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func formatUIAAriaProperties(n *platform.AXNode) string {
	var parts []string
	add := func(k, v string) {
		parts = append(parts, k+"="+escapeUIAAriaValue(v))
	}
	// Deterministic alphabetical key order.
	if n.LiveAtomic {
		add("atomic", "true")
	}
	if n.Busy {
		add("busy", "true")
	}
	switch axplan.NormalizeChecked(n.Role, n.Checked) {
	case 0:
		add("checked", "false")
	case 1:
		add("checked", "true")
	case 2:
		add("checked", "mixed")
	}
	if n.Expanded != nil {
		if *n.Expanded {
			add("expanded", "true")
		} else {
			add("expanded", "false")
		}
	}
	switch n.HasPopup {
	case "menu", "listbox", "dialog":
		add("haspopup", n.HasPopup)
	}
	if uiaIsDialogRole(n.Role) && n.Modal {
		add("modal", "true")
	}
	if n.Multiline {
		add("multiline", "true")
	}
	if n.Multiselectable {
		add("multiselectable", "true")
	}
	if n.ReadOnly {
		add("readonly", "true")
	}
	if n.Selected {
		add("selected", "true")
	} else if uiaIsSelectableAriaRole(n.Role) {
		add("selected", "false")
	}
	switch n.SortDirection {
	case "ascending", "descending":
		add("sort", n.SortDirection)
	}
	return strings.Join(parts, ";")
}

func uiaResolveOrientation(n *platform.AXNode) (int32, bool) {
	switch n.Orientation {
	case "horizontal":
		return uiaOrientationHorizontal, true
	case "vertical":
		return uiaOrientationVertical, true
	}
	if uiaSupportsOrientation(n.Role) {
		return uiaOrientationNone, true
	}
	return 0, false
}

func uiaResolveLiveSetting(n *platform.AXNode) (int32, bool) {
	// Keep explicit Live=="off" as UIA LiveSetting Off (0) per D4622.
	if n.Live == "off" {
		return uiaLiveSettingOff, true
	}
	switch axplan.EffectiveLive(n) {
	case "polite":
		return uiaLiveSettingPolite, true
	case "assertive":
		return uiaLiveSettingAssertive, true
	default:
		return 0, false
	}
}

func uiaResolveLandmark(n *platform.AXNode) (landmark int32, localized string, ok bool) {
	switch n.Role {
	case "main":
		return uiaLandmarkMain, "", true
	case "navigation":
		return uiaLandmarkNavigation, "", true
	case "search":
		return uiaLandmarkSearch, "", true
	case "form":
		if n.Label != "" {
			return uiaLandmarkForm, "", true
		}
	case "banner", "complementary", "contentinfo":
		return uiaLandmarkCustom, n.Role, true
	case "region":
		if n.Label != "" {
			return uiaLandmarkCustom, "region", true
		}
	}
	return 0, "", false
}

func uiaResolveName(n *platform.AXNode) string {
	if n.Role == "statictext" || n.Role == "text" {
		if n.Label != "" {
			return n.Label
		}
		return n.Value
	}
	return n.Label
}

func uiaBuildNodeProps(src *platform.AXNode, isRoot bool, parentCtx uiaCollectionContext, offscreen bool) uiaNodeProps {
	ct, known := uiaResolveControlType(src, isRoot, parentCtx)
	isControl, isContent := uiaIsControlAndContent(src, isRoot, known, uiaIsPassthroughList(src.Role, parentCtx))

	props := uiaNodeProps{
		role:            src.Role,
		controlType:     ct,
		name:            uiaResolveName(src),
		automationID:    src.ID,
		helpText:        src.Placeholder,
		fullDescription: src.Description,
		ariaRole:        uiaRoleTable[src.Role].ariaRole,
		ariaProperties:  formatUIAAriaProperties(src),
		isControl:       isControl,
		isContent:       isContent,
		isEnabled:       !src.Disabled,
		isFocusable:     !src.Disabled && (axplan.HasAction(src, "focus") || src.Focused),
		isPassword:      src.Secure,
		isRequired:      src.Required,
		isDataValid:     !src.Invalid,
		isDialog:        uiaIsDialogRole(src.Role),
		offscreen:       offscreen,
	}
	if v, ok := uiaResolveOrientation(src); ok {
		props.hasOrientation, props.orientation = true, v
	}
	if v, ok := uiaResolveLiveSetting(src); ok {
		props.hasLiveSetting, props.liveSetting = true, v
	}
	if uiaIsCollectionMemberRole(src.Role) {
		if src.Index != nil && *src.Index >= 0 && *src.Index < math.MaxInt32 {
			props.hasPosInSet, props.posInSet = true, int32(*src.Index+1)
		}
		size := uiaPositiveInt(src.Count)
		if size == 0 {
			size = parentCtx.setSize
		}
		if size > 0 && size <= math.MaxInt32 {
			props.hasSizeOfSet, props.sizeOfSet = true, int32(size)
		}
	}
	if src.Role == "heading" {
		if src.Level > 0 {
			lvl := min(src.Level, 9)
			props.hasHeadingLvl, props.headingLevel = true, uiaHeadingLevelNone+int32(lvl)
			props.hasLevel, props.level = true, int32(lvl)
		} else {
			props.hasHeadingLvl, props.headingLevel = true, uiaHeadingLevelNone
		}
	} else if src.Level > 0 && src.Level <= math.MaxInt32 {
		props.hasLevel, props.level = true, int32(src.Level)
	}
	if lm, loc, ok := uiaResolveLandmark(src); ok {
		props.hasLandmark, props.landmarkType, props.localizedLandmarkType = true, lm, loc
	}
	return props
}

func (p *uiaNodeProps) lookup(propID int32, pid int32, windowFocused, isFocusTarget, forceOffscreen bool) uiaPropValue {
	switch propID {
	case uiaPropProcessID:
		return uiaI4Prop(pid)
	case uiaPropControlType:
		return uiaI4Prop(p.controlType)
	case uiaPropName:
		if p.name == "" {
			return uiaEmptyProp()
		}
		return uiaBSTRProp(p.name)
	case uiaPropHasKeyboardFocus:
		return uiaBoolProp(windowFocused && isFocusTarget)
	case uiaPropIsKeyboardFocusable:
		return uiaBoolProp(p.isFocusable || (p.isEnabled && isFocusTarget))
	case uiaPropIsEnabled:
		return uiaBoolProp(p.isEnabled)
	case uiaPropAutomationID:
		if p.automationID == "" {
			return uiaEmptyProp()
		}
		return uiaBSTRProp(p.automationID)
	case uiaPropHelpText:
		if p.helpText == "" {
			return uiaEmptyProp()
		}
		return uiaBSTRProp(p.helpText)
	case uiaPropIsControlElement:
		return uiaBoolProp(p.isControl)
	case uiaPropIsContentElement:
		return uiaBoolProp(p.isContent)
	case uiaPropIsPassword:
		return uiaBoolProp(p.isPassword)
	case uiaPropIsOffscreen:
		return uiaBoolProp(forceOffscreen || p.offscreen)
	case uiaPropOrientation:
		if !p.hasOrientation {
			return uiaEmptyProp()
		}
		return uiaI4Prop(p.orientation)
	case uiaPropFrameworkID:
		return uiaBSTRProp("ambi")
	case uiaPropIsRequiredForForm:
		return uiaBoolProp(p.isRequired)
	case uiaPropAriaRole:
		if p.ariaRole == "" {
			return uiaEmptyProp()
		}
		return uiaBSTRProp(p.ariaRole)
	case uiaPropAriaProperties:
		if p.ariaProperties == "" {
			return uiaEmptyProp()
		}
		return uiaBSTRProp(p.ariaProperties)
	case uiaPropIsDataValidForForm:
		return uiaBoolProp(p.isDataValid)
	case uiaPropLiveSetting:
		if !p.hasLiveSetting {
			return uiaEmptyProp()
		}
		return uiaI4Prop(p.liveSetting)
	case uiaPropPositionInSet:
		if !p.hasPosInSet {
			return uiaEmptyProp()
		}
		return uiaI4Prop(p.posInSet)
	case uiaPropSizeOfSet:
		if !p.hasSizeOfSet {
			return uiaEmptyProp()
		}
		return uiaI4Prop(p.sizeOfSet)
	case uiaPropLevel:
		if !p.hasLevel {
			return uiaEmptyProp()
		}
		return uiaI4Prop(p.level)
	case uiaPropLandmarkType:
		if !p.hasLandmark {
			return uiaEmptyProp()
		}
		return uiaI4Prop(p.landmarkType)
	case uiaPropLocalizedLandmarkType:
		if p.localizedLandmarkType == "" {
			return uiaEmptyProp()
		}
		return uiaBSTRProp(p.localizedLandmarkType)
	case uiaPropFullDescription:
		if p.fullDescription == "" {
			return uiaEmptyProp()
		}
		return uiaBSTRProp(p.fullDescription)
	case uiaPropHeadingLevel:
		if !p.hasHeadingLvl {
			return uiaEmptyProp()
		}
		return uiaI4Prop(p.headingLevel)
	case uiaPropIsDialog:
		if !p.isDialog {
			return uiaEmptyProp()
		}
		return uiaBoolProp(true)
	default:
		return uiaEmptyProp()
	}
}

// uiaTree holds a window's semantic node index and plans StructureChanged events.
type uiaTree struct {
	nodes         map[uiaNodeKey]*uiaNodeRecord
	root          *uiaNodeRecord
	rootSourceID  string
	focusKey      uiaNodeKey
	nextRuntimeID int32
	treeGen       uint64
	hasContent    bool
}

func defaultUIARootProps() uiaNodeProps {
	return uiaNodeProps{
		role:        "window",
		controlType: uiaControlTypeWindow,
		isControl:   true,
		isContent:   true,
		isEnabled:   true,
		isDataValid: true,
	}
}

func newUIATree() uiaTree {
	root := &uiaNodeRecord{
		key:         uiaRootKey,
		runtimeID:   0,
		props:       defaultUIARootProps(),
		patternMask: uiaNodeRootMask,
	}
	return uiaTree{
		nodes:         map[uiaNodeKey]*uiaNodeRecord{uiaRootKey: root},
		root:          root,
		focusKey:      uiaRootKey,
		nextRuntimeID: 1,
	}
}

func (t *uiaTree) allocNode(key uiaNodeKey) *uiaNodeRecord {
	rid := t.nextRuntimeID
	if rid < math.MaxInt32 {
		t.nextRuntimeID++
	}
	rec := &uiaNodeRecord{
		key:       key,
		runtimeID: rid,
		treeGen:   t.treeGen,
	}
	t.nodes[key] = rec
	return rec
}

func (t *uiaTree) focusTarget() *uiaNodeRecord {
	if rec, ok := t.nodes[t.focusKey]; ok && !rec.retired {
		return rec
	}
	t.focusKey = uiaRootKey
	return t.root
}

func (t *uiaTree) navigate(rec *uiaNodeRecord, direction int32) *uiaNodeRecord {
	if rec == nil || rec.retired {
		return nil
	}
	switch direction {
	case uiaNavParent:
		if rec == t.root || rec.parent == nil || rec.parent.retired {
			return nil
		}
		return rec.parent
	case uiaNavFirstChild:
		if len(rec.children) == 0 {
			return nil
		}
		return rec.children[0]
	case uiaNavLastChild:
		if len(rec.children) == 0 {
			return nil
		}
		return rec.children[len(rec.children)-1]
	case uiaNavNextSibling:
		return uiaFindSibling(rec, 1)
	case uiaNavPreviousSibling:
		return uiaFindSibling(rec, -1)
	default:
		return nil
	}
}

func uiaFindSibling(rec *uiaNodeRecord, delta int) *uiaNodeRecord {
	p := rec.parent
	if p == nil || p.retired {
		return nil
	}
	idx := slices.Index(p.children, rec)
	if idx < 0 {
		return nil
	}
	target := idx + delta
	if target < 0 || target >= len(p.children) {
		return nil
	}
	return p.children[target]
}

type uiaBuildState struct {
	tree       *uiaTree
	idCounts   map[string]int
	seenBuild  map[*platform.AXNode]bool
	clientRect uiaRectF

	prevChildren      map[*uiaNodeRecord][]*uiaNodeRecord
	prevParents       map[*uiaNodeRecord]*uiaNodeRecord
	prevIsControl     map[*uiaNodeRecord]bool
	prevProps         map[*uiaNodeRecord]uiaNodeProps
	prevPat           map[*uiaNodeRecord]uiaPatternState
	prevSelectedCount map[*uiaNodeRecord]int
	prevAnon          map[*uiaNodeRecord][]uiaAnonEntry

	replaced      []*uiaNodeRecord
	replacedSet   map[*uiaNodeRecord]bool
	newNodes      []*uiaNodeRecord
	newNodeSet    map[*uiaNodeRecord]bool
	movedNodes    []uiaMoveRecord
	invalidated   map[*uiaNodeRecord]bool
	focusedRec    *uiaNodeRecord
	focusedActive string
}

type uiaMoveRecord struct {
	node      *uiaNodeRecord
	oldParent *uiaNodeRecord
}

func uiaScanUniqueIDs(root *platform.AXNode) map[string]int {
	counts := make(map[string]int)
	seen := make(map[*platform.AXNode]bool)
	var walk func(n *platform.AXNode, depth int)
	walk = func(n *platform.AXNode, depth int) {
		if n == nil || depth > uiaMaxTreeDepth || seen[n] {
			return
		}
		seen[n] = true
		if n.ID != "" {
			counts[n.ID]++
		}
		for _, c := range n.Children {
			walk(c, depth+1)
		}
	}
	walk(root, 0)
	return counts
}

func (s *uiaBuildState) isUniqueID(id string) bool {
	return id != "" && s.idCounts[id] == 1
}

func (s *uiaBuildState) childKey(src *platform.AXNode, parent *uiaNodeRecord, slot int) (uiaNodeKey, bool) {
	if s.isUniqueID(src.ID) {
		return uiaNodeKey{id: src.ID}, false
	}
	return uiaNodeKey{parentRuntimeID: parent.runtimeID, childIndex: slot}, true
}

func (s *uiaBuildState) anonShape(srcChildren []*platform.AXNode, parentCtx uiaCollectionContext) []uiaAnonEntry {
	var sig []uiaAnonEntry
	for slot, c := range srcChildren {
		if c == nil || s.isUniqueID(c.ID) {
			continue
		}
		ct, _ := uiaResolveControlType(c, false, parentCtx)
		sig = append(sig, uiaAnonEntry{slot: slot, role: c.Role, controlType: ct})
	}
	return sig
}

func (s *uiaBuildState) capturePrevious() {
	for _, rec := range s.tree.nodes {
		if len(rec.children) > 0 {
			s.prevChildren[rec] = slices.Clone(rec.children)
		}
		s.prevParents[rec] = rec.parent
		s.prevIsControl[rec] = rec.props.isControl
		s.prevProps[rec] = rec.props
		s.prevPat[rec] = rec.pat
		s.prevSelectedCount[rec] = rec.selectedCount
		if len(rec.anonSig) > 0 {
			s.prevAnon[rec] = slices.Clone(rec.anonSig)
		}
	}
}

type uiaClip struct {
	rect   uiaRectF
	active bool
}

func (s *uiaBuildState) computeGeom(src *platform.AXNode, isRoot bool, clip uiaClip, dx, dy float64) (clientBounds uiaRectF, offscreen bool, childClip uiaClip, childDX, childDY float64) {
	raw := uiaRectF{x: float64(src.X), y: float64(src.Y), w: float64(src.W), h: float64(src.H)}
	if isRoot && raw.empty() {
		raw = s.clientRect
	}
	clipped := raw
	if clip.active {
		clipped = raw.intersect(clip.rect)
	}
	if clipped.empty() {
		offscreen = true
	} else {
		clientBounds = uiaRectF{x: clipped.x + dx, y: clipped.y + dy, w: clipped.w, h: clipped.h}
		if !s.clientRect.empty() && clientBounds.intersect(s.clientRect).empty() {
			offscreen = true
		}
	}
	if !src.Scroller {
		return clientBounds, offscreen, clip, dx, dy
	}
	sx, sy := float64(src.ShiftX), float64(src.ShiftY)
	if math.IsNaN(sx) || math.IsNaN(sy) || math.IsInf(sx, 0) || math.IsInf(sy, 0) || clipped.empty() {
		return clientBounds, offscreen, uiaClip{active: true}, dx, dy
	}
	return clientBounds, offscreen, uiaClip{rect: uiaRectF{x: clipped.x - sx, y: clipped.y - sy, w: clipped.w, h: clipped.h}, active: true}, dx + sx, dy + sy
}

func (s *uiaBuildState) markReplaced(old *uiaNodeRecord) {
	if old == nil || old == s.tree.root || s.replacedSet[old] {
		return
	}
	s.replacedSet[old] = true
	s.replaced = append(s.replaced, old)
	delete(s.tree.nodes, old.key)
}

func (s *uiaBuildState) claimChild(key uiaNodeKey, isAnon, anonChanged bool, newCT int32, newMask uint32, parent *uiaNodeRecord) *uiaNodeRecord {
	old, existed := s.tree.nodes[key]
	if isAnon && anonChanged {
		if existed && old.treeGen < s.tree.treeGen {
			s.markReplaced(old)
		}
		existed = false
	}
	if existed && old != s.tree.root && (old.props.controlType != newCT || old.patternMask != newMask) {
		if old.treeGen < s.tree.treeGen {
			s.markReplaced(old)
		}
		existed = false
	}
	if existed && old != s.tree.root && old.treeGen < s.tree.treeGen {
		old.treeGen = s.tree.treeGen
		old.parent = parent
		old.children = old.children[:0]
		old.selContainer = nil
		old.selectedCount = 0
		old.inflightFallbackIntent = 0
		old.inflightFallbackGen = 0
		if prevP := s.prevParents[old]; prevP != nil && prevP != parent {
			s.movedNodes = append(s.movedNodes, uiaMoveRecord{node: old, oldParent: prevP})
		}
		return old
	}
	rec := s.tree.allocNode(key)
	rec.parent = parent
	s.newNodeSet[rec] = true
	s.newNodes = append(s.newNodes, rec)
	return rec
}

func (s *uiaBuildState) visitChildren(srcChildren []*platform.AXNode, parent *uiaNodeRecord, parentCtx uiaCollectionContext, clip uiaClip, dx, dy float64, depth int) {
	if depth >= uiaMaxTreeDepth {
		parent.anonSig = nil
		return
	}
	newAnon := s.anonShape(srcChildren, parentCtx)
	prevAnon := s.prevAnon[parent]
	anonChanged := len(prevAnon) > 0 && !slices.Equal(prevAnon, newAnon)
	if anonChanged {
		s.invalidated[parent] = true
	}
	parent.anonSig = newAnon
	for slot, childSrc := range srcChildren {
		if childSrc == nil || s.seenBuild[childSrc] {
			continue
		}
		s.seenBuild[childSrc] = true
		key, isAnon := s.childKey(childSrc, parent, slot)
		newCT, _ := uiaResolveControlType(childSrc, false, parentCtx)
		newMask := uiaComputePatternMask(childSrc, false, parentCtx)
		rec := s.claimChild(key, isAnon, anonChanged, newCT, newMask, parent)
		clientBounds, offscreen, nextClip, nextDX, nextDY := s.computeGeom(childSrc, false, clip, dx, dy)
		rec.clientBounds = clientBounds
		rec.props = uiaBuildNodeProps(childSrc, false, parentCtx, offscreen)
		rec.patternMask = newMask
		rec.pat = uiaBuildPatternState(childSrc)
		rec.source = childSrc
		if newMask&(1<<uiaSlotSelectionItem) != 0 && parentCtx.container != nil && uiaRoleMatchesCollectionContainer(childSrc.Role, parentCtx.kind) {
			rec.selContainer = parentCtx.container
			rec.pat.inMultiselectable = parentCtx.multiselectable
			if rec.pat.isSelected() {
				parentCtx.container.selectedCount++
			}
		}
		if !s.newNodeSet[rec] && !s.invalidated[parent] && s.prevIsControl[rec] != rec.props.isControl {
			s.invalidated[parent] = true
		}
		if childSrc.Focused && (s.focusedRec == nil || s.focusedRec == s.tree.root) {
			s.focusedRec = rec
			s.focusedActive = childSrc.ActiveDescendantID
		}
		parent.children = append(parent.children, rec)
		nextCtx := uiaNextCollectionContext(childSrc, rec, parentCtx)
		s.visitChildren(childSrc.Children, rec, nextCtx, nextClip, nextDX, nextDY, depth+1)
	}
}

func uiaResetNodeLinks(rec *uiaNodeRecord) {
	rec.source = nil
	rec.selContainer = nil
	rec.selectedCount = 0
	rec.inflightFallbackIntent = 0
	rec.inflightFallbackGen = 0
}

func (s *uiaBuildState) collectRetired() []*uiaNodeRecord {
	retired := make([]*uiaNodeRecord, 0, len(s.replaced))
	for _, old := range s.replaced {
		if old.treeGen < s.tree.treeGen && !old.retired {
			old.retired = true
			uiaResetNodeLinks(old)
			retired = append(retired, old)
		}
	}
	for key, rec := range s.tree.nodes {
		if rec == s.tree.root || rec.treeGen >= s.tree.treeGen {
			continue
		}
		delete(s.tree.nodes, key)
		if !rec.retired {
			rec.retired = true
			uiaResetNodeLinks(rec)
			retired = append(retired, rec)
		}
	}
	slices.SortFunc(retired, func(a, b *uiaNodeRecord) int {
		return int(a.runtimeID - b.runtimeID)
	})
	return retired
}

func (s *uiaBuildState) resolveFocus() {
	if s.focusedRec == nil {
		s.tree.focusKey = uiaRootKey
		return
	}
	target := s.focusedRec.key
	if activeID := s.focusedActive; activeID != "" && s.isUniqueID(activeID) {
		if activeID == s.tree.rootSourceID {
			target = uiaRootKey
		} else {
			k := uiaNodeKey{id: activeID}
			if rec, ok := s.tree.nodes[k]; ok && !rec.retired {
				target = k
			}
		}
	}
	s.tree.focusKey = target
}

func (s *uiaBuildState) parentAliveNotInvalidated(p *uiaNodeRecord) bool {
	return p != nil && !p.retired && !s.replacedSet[p] && !s.invalidated[p]
}

func (s *uiaBuildState) planEvents(retired []*uiaNodeRecord, promoteInvalidate, hadContent bool) []uiaQueuedEvent {
	var events []uiaQueuedEvent
	if promoteInvalidate {
		s.invalidated[s.tree.root] = true
	}
	// 1. Removals (including old-parent side of cross-parent moves) precede additions.
	for _, mv := range s.movedNodes {
		if s.parentAliveNotInvalidated(mv.oldParent) {
			events = append(events, uiaQueuedEvent{
				kind:            uiaEventStruct,
				structKind:      uiaStructChildRemoved,
				sender:          mv.oldParent,
				senderRuntimeID: mv.oldParent.runtimeID,
				removedRID:      mv.node.runtimeID,
			})
		}
	}
	for _, old := range retired {
		oldP := s.prevParents[old]
		if s.parentAliveNotInvalidated(oldP) {
			events = append(events, uiaQueuedEvent{
				kind:            uiaEventStruct,
				structKind:      uiaStructChildRemoved,
				sender:          oldP,
				senderRuntimeID: oldP.runtimeID,
				removedRID:      old.runtimeID,
			})
		}
	}
	// 2. Additions: only topmost new nodes and cross-parent move destinations.
	for _, mv := range s.movedNodes {
		if !s.newNodeSet[mv.node.parent] && s.parentAliveNotInvalidated(mv.node.parent) {
			events = append(events, uiaQueuedEvent{
				kind:            uiaEventStruct,
				structKind:      uiaStructChildAdded,
				sender:          mv.node,
				senderRuntimeID: mv.node.runtimeID,
			})
		}
	}
	for _, rec := range s.newNodes {
		if s.newNodeSet[rec.parent] || !s.parentAliveNotInvalidated(rec.parent) {
			continue
		}
		events = append(events, uiaQueuedEvent{
			kind:            uiaEventStruct,
			structKind:      uiaStructChildAdded,
			sender:          rec,
			senderRuntimeID: rec.runtimeID,
		})
	}
	// 3. Reorders among stable surviving children of non-invalidated parents.
	var reorderedParents []*uiaNodeRecord
	for parent, prevKids := range s.prevChildren {
		if !s.parentAliveNotInvalidated(parent) {
			continue
		}
		if uiaCommonOrderChanged(prevKids, parent.children) {
			reorderedParents = append(reorderedParents, parent)
		}
	}
	slices.SortFunc(reorderedParents, func(a, b *uiaNodeRecord) int {
		return int(a.runtimeID - b.runtimeID)
	})
	for _, parent := range reorderedParents {
		events = append(events, uiaQueuedEvent{
			kind:            uiaEventStruct,
			structKind:      uiaStructChildrenReordered,
			sender:          parent,
			senderRuntimeID: parent.runtimeID,
		})
	}
	// 4. Invalidations (anon sibling rebuild, IsControl flip, Placeholder->Active).
	var invalidatedParents []*uiaNodeRecord
	for parent := range s.invalidated {
		if parent != nil && !parent.retired && !s.replacedSet[parent] {
			invalidatedParents = append(invalidatedParents, parent)
		}
	}
	slices.SortFunc(invalidatedParents, func(a, b *uiaNodeRecord) int {
		return int(a.runtimeID - b.runtimeID)
	})
	for _, parent := range invalidatedParents {
		events = append(events, uiaQueuedEvent{
			kind:            uiaEventStruct,
			structKind:      uiaStructChildrenInvalidated,
			sender:          parent,
			senderRuntimeID: parent.runtimeID,
		})
	}
	// 5. Post-DFS PropertyChanged and SelectionItem automation events after all
	// selectedCount aggregates are final and structural events are queued.
	if hadContent {
		events = s.appendValueAndSelectionEvents(events)
	}
	return events
}

func (s *uiaBuildState) isNewSelectedInStableContainer(rec *uiaNodeRecord) bool {
	return s.newNodeSet[rec] &&
		rec.patternMask&(1<<uiaSlotSelectionItem) != 0 &&
		rec.selContainer != nil &&
		!s.newNodeSet[rec.selContainer] &&
		rec.pat.isSelected()
}

func (s *uiaBuildState) appendValueAndSelectionEvents(events []uiaQueuedEvent) []uiaQueuedEvent {
	var ordered []*uiaNodeRecord
	changedContainers := make(map[*uiaNodeRecord]bool)
	for _, rec := range s.tree.nodes {
		if rec == nil || rec.retired {
			continue
		}
		isNewSelected := s.isNewSelectedInStableContainer(rec)
		if s.newNodeSet[rec] && !isNewSelected {
			continue
		}
		ordered = append(ordered, rec)
		if c := rec.selContainer; c != nil {
			prevSel := false
			if !isNewSelected {
				prevPat := s.prevPat[rec]
				prevSel = prevPat.isSelected()
			}
			if prevSel != rec.pat.isSelected() || s.prevSelectedCount[c] != c.selectedCount {
				changedContainers[c] = true
			}
		}
	}
	slices.SortFunc(ordered, func(a, b *uiaNodeRecord) int {
		return int(a.runtimeID - b.runtimeID)
	})
	for _, rec := range ordered {
		if s.newNodeSet[rec] {
			events = appendSelectionAutomationEvent(events, rec, false, rec.pat.isSelected(), rec.pat.inMultiselectable, changedContainers[rec.selContainer])
			continue
		}
		prevPat := s.prevPat[rec]
		events = appendNodePropEvents(events, rec, s.prevProps[rec], prevPat)
		if rec.patternMask&(1<<uiaSlotSelectionItem) != 0 {
			events = appendSelectionAutomationEvent(events, rec, prevPat.isSelected(), rec.pat.isSelected(), rec.pat.inMultiselectable, changedContainers[rec.selContainer])
		}
	}
	return events
}

func appendPropChangedEvent(events []uiaQueuedEvent, rec *uiaNodeRecord, propID int32, oldVal, newVal uiaPropValue) []uiaQueuedEvent {
	return append(events, uiaQueuedEvent{
		kind:            uiaEventProperty,
		propID:          propID,
		sender:          rec,
		senderRuntimeID: rec.runtimeID,
		oldVal:          oldVal,
		newVal:          newVal,
	})
}

func appendAutomationEvent(events []uiaQueuedEvent, rec *uiaNodeRecord, eventID int32) []uiaQueuedEvent {
	return append(events, uiaQueuedEvent{
		kind:            uiaEventAutomation,
		eventID:         eventID,
		sender:          rec,
		senderRuntimeID: rec.runtimeID,
	})
}

func appendNodePropEvents(events []uiaQueuedEvent, rec *uiaNodeRecord, prevProps uiaNodeProps, prevPat uiaPatternState) []uiaQueuedEvent {
	newProps := rec.props
	newPat := rec.pat
	mask := rec.patternMask
	if prevProps.name != newProps.name {
		events = appendPropChangedEvent(events, rec, uiaPropName, uiaOptionalBSTRProp(prevProps.name), uiaOptionalBSTRProp(newProps.name))
	}
	if prevProps.isEnabled != newProps.isEnabled {
		events = appendPropChangedEvent(events, rec, uiaPropIsEnabled, uiaBoolProp(prevProps.isEnabled), uiaBoolProp(newProps.isEnabled))
	}
	if mask&(1<<uiaSlotValue) != 0 {
		if !prevPat.secure && !newPat.secure {
			prevVal, newVal := prevPat.effectiveValue(), newPat.effectiveValue()
			if prevVal != newVal {
				events = appendPropChangedEvent(events, rec, uiaPropValueValue, uiaBSTRProp(prevVal), uiaBSTRProp(newVal))
			}
		}
		if prevRO, newRO := prevPat.valueIsReadOnly(), newPat.valueIsReadOnly(); prevRO != newRO {
			events = appendPropChangedEvent(events, rec, uiaPropValueIsReadOnly, uiaBoolProp(prevRO), uiaBoolProp(newRO))
		}
	}
	if mask&(1<<uiaSlotRangeValue) != 0 {
		if prevPat.numVal != newPat.numVal {
			events = appendPropChangedEvent(events, rec, uiaPropRangeValueValue, uiaR8Prop(prevPat.numVal), uiaR8Prop(newPat.numVal))
		}
		if prevRO, newRO := prevPat.rangeIsReadOnly(), newPat.rangeIsReadOnly(); prevRO != newRO {
			events = appendPropChangedEvent(events, rec, uiaPropRangeValueIsReadOnly, uiaBoolProp(prevRO), uiaBoolProp(newRO))
		}
		if prevPat.maxVal != newPat.maxVal {
			events = appendPropChangedEvent(events, rec, uiaPropRangeValueMaximum, uiaR8Prop(prevPat.maxVal), uiaR8Prop(newPat.maxVal))
		}
		if prevPat.minVal != newPat.minVal {
			events = appendPropChangedEvent(events, rec, uiaPropRangeValueMinimum, uiaR8Prop(prevPat.minVal), uiaR8Prop(newPat.minVal))
		}
	}
	if mask&(1<<uiaSlotToggle) != 0 {
		if prevTS, newTS := prevPat.toggleState(), newPat.toggleState(); prevTS != newTS {
			events = appendPropChangedEvent(events, rec, uiaPropToggleState, uiaI4Prop(prevTS), uiaI4Prop(newTS))
		}
	}
	if mask&(1<<uiaSlotExpandCollapse) != 0 {
		if prevEC, newEC := prevPat.expandCollapseState(), newPat.expandCollapseState(); prevEC != newEC {
			events = appendPropChangedEvent(events, rec, uiaPropExpandCollapseState, uiaI4Prop(prevEC), uiaI4Prop(newEC))
		}
	}
	if mask&(1<<uiaSlotSelectionItem) != 0 {
		if prevSel, newSel := prevPat.isSelected(), newPat.isSelected(); prevSel != newSel {
			events = appendPropChangedEvent(events, rec, uiaPropSelectionItemIsSelect, uiaBoolProp(prevSel), uiaBoolProp(newSel))
		}
	}
	return events
}

// appendSelectionAutomationEvent classifies SelectionItem automation events by
// the container's final selected set: when selectedCount == 1, only the sole
// final selected item emits ElementSelected and same-frame Added/Removed events
// are suppressed regardless of Multiselectable.
func appendSelectionAutomationEvent(events []uiaQueuedEvent, rec *uiaNodeRecord, prevSel, newSel, inMulti, containerChanged bool) []uiaQueuedEvent {
	c := rec.selContainer
	if c == nil {
		if prevSel == newSel {
			return events
		}
		if newSel {
			if inMulti {
				return appendAutomationEvent(events, rec, uiaEventIDElementAddedToSelection)
			}
			return appendAutomationEvent(events, rec, uiaEventIDElementSelected)
		}
		if inMulti {
			return appendAutomationEvent(events, rec, uiaEventIDElementRemovedFromSelected)
		}
		return events
	}
	switch c.selectedCount {
	case 0:
		if prevSel && !newSel {
			return appendAutomationEvent(events, rec, uiaEventIDElementRemovedFromSelected)
		}
		return events
	case 1:
		if newSel && (prevSel != newSel || containerChanged) {
			return appendAutomationEvent(events, rec, uiaEventIDElementSelected)
		}
		return events
	default:
		if !prevSel && newSel {
			return appendAutomationEvent(events, rec, uiaEventIDElementAddedToSelection)
		}
		if prevSel && !newSel {
			return appendAutomationEvent(events, rec, uiaEventIDElementRemovedFromSelected)
		}
		return events
	}
}

func uiaCommonOrderChanged(prevKids, newKids []*uiaNodeRecord) bool {
	if len(prevKids) < 2 || len(newKids) < 2 {
		return false
	}
	inNew := make(map[*uiaNodeRecord]int, len(newKids))
	for i, r := range newKids {
		inNew[r] = i
	}
	lastIdx := -1
	for _, r := range prevKids {
		idx, ok := inNew[r]
		if !ok {
			continue
		}
		if idx < lastIdx {
			return true
		}
		lastIdx = idx
	}
	return false
}

// clearSubtree retires all semantic descendants while retaining the stable root
// shell. Used when an Active window receives SetRoot(nil).
func (t *uiaTree) clearSubtree() (retired []*uiaNodeRecord, events []uiaQueuedEvent) {
	t.treeGen++
	t.root.treeGen = t.treeGen
	hadContent := t.hasContent || len(t.root.children) > 0
	for key, rec := range t.nodes {
		if rec == t.root {
			continue
		}
		delete(t.nodes, key)
		if !rec.retired {
			rec.retired = true
			uiaResetNodeLinks(rec)
			retired = append(retired, rec)
		}
	}
	t.root.children = t.root.children[:0]
	t.root.anonSig = nil
	t.root.clientBounds = uiaRectF{}
	t.root.props = defaultUIARootProps()
	t.root.patternMask = uiaNodeRootMask
	t.root.pat = uiaPatternState{}
	uiaResetNodeLinks(t.root)
	t.rootSourceID = ""
	t.focusKey = uiaRootKey
	t.hasContent = false
	if hadContent {
		events = append(events, uiaQueuedEvent{
			kind:            uiaEventStruct,
			structKind:      uiaStructChildrenInvalidated,
			sender:          t.root,
			senderRuntimeID: t.root.runtimeID,
		})
	}
	return retired, events
}

// apply builds or diffs the semantic tree against root, returns newly retired
// non-root records, and plans StructureChanged, PropertyChanged, and SelectionItem
// events without COM side effects.
// When suppressEvents is true (initial synchronous build before the root shell
// has been exposed to UIA), no events are emitted.
func (t *uiaTree) apply(root *platform.AXNode, clientW, clientH float64, promoteInvalidate, suppressEvents bool) (retired []*uiaNodeRecord, events []uiaQueuedEvent) {
	if root == nil {
		return t.clearSubtree()
	}
	hadContent := t.hasContent
	t.treeGen++
	s := uiaBuildState{
		tree:              t,
		idCounts:          uiaScanUniqueIDs(root),
		seenBuild:         map[*platform.AXNode]bool{root: true},
		clientRect:        uiaRectF{w: max(0, clientW), h: max(0, clientH)},
		prevChildren:      make(map[*uiaNodeRecord][]*uiaNodeRecord, len(t.nodes)),
		prevParents:       make(map[*uiaNodeRecord]*uiaNodeRecord, len(t.nodes)),
		prevIsControl:     make(map[*uiaNodeRecord]bool, len(t.nodes)),
		prevProps:         make(map[*uiaNodeRecord]uiaNodeProps, len(t.nodes)),
		prevPat:           make(map[*uiaNodeRecord]uiaPatternState, len(t.nodes)),
		prevSelectedCount: make(map[*uiaNodeRecord]int, len(t.nodes)),
		prevAnon:          make(map[*uiaNodeRecord][]uiaAnonEntry),
		replacedSet:       make(map[*uiaNodeRecord]bool),
		newNodeSet:        make(map[*uiaNodeRecord]bool),
		invalidated:       make(map[*uiaNodeRecord]bool),
	}
	s.capturePrevious()

	t.rootSourceID = root.ID
	t.root.treeGen = t.treeGen
	t.root.children = t.root.children[:0]
	uiaResetNodeLinks(t.root)
	clientBounds, offscreen, nextClip, nextDX, nextDY := s.computeGeom(root, true, uiaClip{}, 0, 0)
	t.root.clientBounds = clientBounds
	t.root.props = uiaBuildNodeProps(root, true, uiaCollectionContext{}, offscreen)
	t.root.patternMask = uiaNodeRootMask
	t.root.pat = uiaBuildPatternState(root)
	t.root.source = root
	if root.Focused {
		s.focusedRec = t.root
		s.focusedActive = root.ActiveDescendantID
	}
	nextCtx := uiaNextCollectionContext(root, t.root, uiaCollectionContext{})
	s.visitChildren(root.Children, t.root, nextCtx, nextClip, nextDX, nextDY, 0)

	retired = s.collectRetired()
	s.resolveFocus()
	t.hasContent = true
	if !suppressEvents {
		events = s.planEvents(retired, promoteInvalidate, hadContent)
	}
	return retired, events
}

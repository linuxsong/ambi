package win32

import (
	"math"
	"strconv"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

// Shared UIA COM slot indices and base masks kept in cross-platform Go so
// tree/pattern logic compiles and tests under -race on non-Windows hosts.
const (
	uiaNodeSlotCount = 18 //nolint:unused // Used by Windows COM shell files.

	uiaSlotSimple                = 0
	uiaSlotFragment              = 1
	uiaSlotFragmentRoot          = 2
	uiaSlotInvoke                = 3
	uiaSlotToggle                = 4
	uiaSlotSelection             = 5
	uiaSlotSelectionItem         = 6
	uiaSlotExpandCollapse        = 7
	uiaSlotValue                 = 8
	uiaSlotRangeValue            = 9
	uiaSlotScrollPlaceholder     = 10
	uiaSlotScrollItemPlaceholder = 11
	uiaSlotGrid                  = 12
	uiaSlotGridItem              = 13
	uiaSlotTable                 = 14
	uiaSlotTableItem             = 15
	uiaSlotWindow                = 16
	uiaSlotTextProvider2         = 17

	uiaNodeRootMask  uint32 = (1 << uiaSlotSimple) | (1 << uiaSlotFragment) | (1 << uiaSlotFragmentRoot)
	uiaNodeChildMask uint32 = (1 << uiaSlotSimple) | (1 << uiaSlotFragment)

	uiaEInvalidArg         uint32 = 0x80070057
	hrUIAElementNotEnabled uint32 = 0x80040200
	uiaEInvalidOperation   uint32 = 0x80131509

	uiaEventIDFocusChanged               int32 = 20005
	uiaEventIDInvokeInvoked              int32 = 20009
	uiaEventIDElementAddedToSelection    int32 = 20010
	uiaEventIDElementRemovedFromSelected int32 = 20011
	uiaEventIDElementSelected            int32 = 20012
	uiaEventIDTextSelectionChanged       int32 = 20014
	uiaEventIDTextChanged                int32 = 20015

	uiaPropValueValue                 int32 = 30045
	uiaPropValueIsReadOnly            int32 = 30046
	uiaPropRangeValueValue            int32 = 30047
	uiaPropRangeValueIsReadOnly       int32 = 30048
	uiaPropRangeValueMinimum          int32 = 30049
	uiaPropRangeValueMaximum          int32 = 30050
	uiaPropSelectionCanSelectMultiple int32 = 30060
	uiaPropGridRowCount               int32 = 30062
	uiaPropGridColumnCount            int32 = 30063
	uiaPropGridItemRow                int32 = 30064
	uiaPropGridItemColumn             int32 = 30065
	uiaPropExpandCollapseState        int32 = 30070
	uiaPropWindowVisualState          int32 = 30075
	uiaPropWindowInteractionState     int32 = 30076
	uiaPropSelectionItemIsSelect      int32 = 30079
	uiaPropToggleState                int32 = 30086

	uiaTextAttrIsHidden      int32 = 40013
	uiaTextAttrIsReadOnly    int32 = 40015
	uiaTextAttrCaretPosition int32 = 40038

	uiaCaretPositionUnknown         int32 = 0
	uiaCaretPositionEndOfLine       int32 = 1
	uiaCaretPositionBeginningOfLine int32 = 2

	uiaTextUnitCharacter int32 = 0
	uiaTextUnitFormat    int32 = 1
	uiaTextUnitWord      int32 = 2
	uiaTextUnitLine      int32 = 3
	uiaTextUnitParagraph int32 = 4
	uiaTextUnitPage      int32 = 5
	uiaTextUnitDocument  int32 = 6

	uiaTextEndpointStart int32 = 0
	uiaTextEndpointEnd   int32 = 1

	uiaExpandStateCollapsed int32 = 0
	uiaExpandStateExpanded  int32 = 1
	uiaExpandStateLeafNode  int32 = 3
)

type uiaActionMask uint16

const (
	uiaActPress uiaActionMask = 1 << iota
	uiaActToggle
	uiaActSelect
	uiaActDeselect
	uiaActExpand
	uiaActCollapse
	uiaActFocus
	uiaActSetValue
)

func uiaBuildActionMask(actions []string) uiaActionMask {
	var mask uiaActionMask
	for _, a := range actions {
		switch a {
		case "press":
			mask |= uiaActPress
		case "toggle":
			mask |= uiaActToggle
		case "select":
			mask |= uiaActSelect
		case "deselect":
			mask |= uiaActDeselect
		case "expand":
			mask |= uiaActExpand
		case "collapse":
			mask |= uiaActCollapse
		case "focus":
			mask |= uiaActFocus
		case "set_value":
			mask |= uiaActSetValue
		}
	}
	return mask
}

// uiaPatternState stores the immutable per-frame snapshot backing the six
// Stage 2A interaction patterns and post-DFS PropertyChanged/Automation diffs.
type uiaPatternState struct {
	role                    string
	actions                 uiaActionMask
	checked                 int8
	disabled                bool
	busy                    bool
	readOnly                bool
	derivedReadOnly         bool
	selected                bool
	inMultiselectable       bool
	secure                  bool
	highlightableSuggestion bool
	isTextFieldLike         bool
	hasExpanded             bool
	expanded                bool
	value                   string
	valueText               string
	hasRange                bool
	numVal                  float64
	minVal                  float64
	maxVal                  float64
}

func uiaBuildPatternState(src *platform.AXNode) uiaPatternState {
	pat := uiaPatternState{
		role:                    src.Role,
		actions:                 uiaBuildActionMask(src.Actions),
		checked:                 axplan.NormalizeChecked(src.Role, src.Checked),
		disabled:                src.Disabled,
		busy:                    src.Busy,
		readOnly:                src.ReadOnly,
		derivedReadOnly:         axplan.IsDerivedReadOnly(src),
		selected:                src.Selected,
		secure:                  src.Secure,
		highlightableSuggestion: src.HighlightableSuggestion,
		isTextFieldLike:         axplan.IsTextFieldLike(src),
	}
	if src.Expanded != nil {
		pat.hasExpanded = true
		pat.expanded = *src.Expanded
	}
	// Never retain plaintext secrets in pattern snapshots.
	if !src.Secure {
		pat.value = src.Value
		pat.valueText = src.ValueText
	}
	if axplan.IsRangedControl(src) {
		if num, ok := axplan.ParseFiniteNumber(src.Value); ok {
			pat.hasRange = true
			pat.numVal = num
			pat.minVal = *src.Min
			pat.maxVal = *src.Max
		}
	}
	return pat
}

func (p *uiaPatternState) hasAction(bit uiaActionMask) bool {
	return p.actions&bit != 0
}

func (p *uiaPatternState) isSelected() bool {
	if p.role == "radio" || p.role == "menuitemradio" {
		return p.checked == 1
	}
	return p.selected
}

func (p *uiaPatternState) effectiveValue() string {
	if p.secure {
		return ""
	}
	if p.valueText != "" {
		return p.valueText
	}
	return p.value
}

func (p *uiaPatternState) valueIsReadOnly() bool {
	return p.secure || p.derivedReadOnly || !p.hasAction(uiaActSetValue)
}

func (p *uiaPatternState) rangeIsReadOnly() bool {
	return p.secure || p.role == "progressbar" || p.derivedReadOnly || !p.hasAction(uiaActSetValue)
}

func (p *uiaPatternState) canSetValue() bool {
	return !p.disabled && !p.busy && !p.secure && !p.derivedReadOnly && p.hasAction(uiaActSetValue)
}

func (p *uiaPatternState) toggleState() int32 {
	if p.checked < 0 {
		return 0
	}
	return int32(p.checked)
}

func (p *uiaPatternState) expandCollapseState() int32 {
	if !p.hasExpanded {
		return uiaExpandStateLeafNode
	}
	if p.expanded {
		return uiaExpandStateExpanded
	}
	return uiaExpandStateCollapsed
}

func uiaRangeSteps(role string, minVal, maxVal float64) (small, large float64) {
	if role == "progressbar" || maxVal <= minVal {
		return 0, 0
	}
	span := maxVal - minVal
	if math.IsInf(span, 0) {
		return 1.0, 10.0
	}
	tenth := span / 10.0
	small = 1.0
	if span < 1.0 {
		small = tenth
	}
	large = max(small, tenth)
	return small, large
}

func uiaIsPureHeaderRow(src *platform.AXNode) bool {
	hasHeader := false
	for _, c := range src.Children {
		if c == nil {
			continue
		}
		if c.Role == "cell" || c.Role == "gridcell" {
			return false
		}
		if c.Role == "columnheader" {
			hasHeader = true
		}
	}
	return hasHeader
}

func uiaRoleMatchesCollectionContainer(role string, kind uiaCollectionKind) bool {
	switch kind {
	case uiaCollTree:
		return role == "treeitem"
	case uiaCollTabList:
		return role == "tab"
	case uiaCollRadioGroup:
		return role == "radio"
	case uiaCollMenu:
		return role == "menuitemradio"
	case uiaCollListBox:
		return role == "option" || role == "row"
	case uiaCollTable, uiaCollTreeGrid, uiaCollGrid:
		return role == "row"
	case uiaCollTableRow:
		return role == "gridcell"
	default:
		return false
	}
}

func uiaComputePatternMask(src *platform.AXNode, isRoot bool, parentCtx uiaCollectionContext) uint32 {
	if isRoot {
		return uiaNodeRootMask
	}
	mask := uiaNodeChildMask
	if uiaRoleHasInvoke(src) {
		mask |= 1 << uiaSlotInvoke
	}
	if uiaRoleHasToggle(src) {
		mask |= 1 << uiaSlotToggle
	}
	if uiaRoleHasSelection(src, parentCtx) {
		mask |= 1 << uiaSlotSelection
	}
	if uiaRoleHasSelectionItem(src, parentCtx) {
		mask |= 1 << uiaSlotSelectionItem
	}
	if uiaRoleHasExpandCollapse(src) {
		mask |= 1 << uiaSlotExpandCollapse
	}
	if uiaRoleHasValue(src.Role) {
		mask |= 1 << uiaSlotValue
	}
	if axplan.IsTextFieldLike(src) {
		mask |= 1 << uiaSlotTextProvider2
	}
	if uiaRoleHasRangeValue(src) {
		mask |= 1 << uiaSlotRangeValue
	}
	if axplan.IsTableContainerRole(src.Role) {
		mask |= (1 << uiaSlotGrid) | (1 << uiaSlotTable)
	}
	return mask
}

func uiaRoleHasSelection(src *platform.AXNode, parentCtx uiaCollectionContext) bool {
	switch src.Role {
	case "listbox", "tree", "tablist", "table", "treegrid", "grid":
		return true
	case "list":
		return !uiaIsPassthroughList(src, parentCtx) && axplan.IsInteractiveList(src)
	default:
		return false
	}
}

func uiaRoleHasInvoke(src *platform.AXNode) bool {
	switch src.Role {
	case "button", "link", "colorwell", "menuitem", "menuitemcheckbox", "menuitemradio":
		return true
	case "columnheader":
		return src.SortDirection == "ascending" || src.SortDirection == "descending" || axplan.HasAction(src, "press")
	default:
		return false
	}
}

func uiaRoleHasToggle(src *platform.AXNode) bool {
	switch src.Role {
	case "checkbox", "switch", "menuitemcheckbox":
		return true
	case "button":
		return axplan.NormalizeChecked(src.Role, src.Checked) >= 0
	default:
		return false
	}
}

func uiaRoleHasSelectionItem(src *platform.AXNode, parentCtx uiaCollectionContext) bool {
	switch src.Role {
	case "radio", "menuitemradio", "option", "tab", "treeitem":
		return true
	case "row":
		inSelectParent := parentCtx.kind == uiaCollListBox || parentCtx.kind.isTableLike()
		if inSelectParent && !uiaIsPureHeaderRow(src) {
			return true
		}
		return src.HighlightableSuggestion || axplan.HasAction(src, "select") || axplan.HasAction(src, "deselect")
	case "gridcell":
		return src.GridView || axplan.HasAction(src, "select") || axplan.HasAction(src, "deselect")
	default:
		return false
	}
}

func uiaRoleHasExpandCollapse(src *platform.AXNode) bool {
	if src.Expanded == nil {
		return false
	}
	switch src.Role {
	case "combobox", "datefield", "timefield", "daterangefield", "treeitem", "row", "button", "menuitem", "menuitemcheckbox", "menuitemradio":
		return true
	default:
		return false
	}
}

func uiaRoleHasValue(role string) bool {
	switch role {
	case "textfield", "searchbox", "combobox", "datefield", "timefield", "daterangefield", "colorwell", "spinbutton":
		return true
	default:
		return false
	}
}

func uiaRoleHasRangeValue(src *platform.AXNode) bool {
	switch src.Role {
	case "slider", "spinbutton", "progressbar", "separator":
		if !axplan.IsRangedControl(src) {
			return false
		}
		_, ok := axplan.ParseFiniteNumber(src.Value)
		return ok
	default:
		return false
	}
}

type uiaEventKind uint8

const (
	uiaEventStruct uiaEventKind = iota
	uiaEventProperty
	uiaEventAutomation
)

// uiaQueuedEvent holds deferred StructureChanged, PropertyChanged, or
// Automation events using pure Go values; VARIANT/BSTR allocation happens only
// right before outbound emission when UIA clients are listening.
type uiaQueuedEvent struct {
	kind            uiaEventKind
	structKind      int32
	removedRID      int32
	propID          int32
	eventID         int32
	sender          *uiaNodeRecord
	senderRuntimeID int32
	oldVal          uiaPropValue
	newVal          uiaPropValue
}

func uiaPlanInvoke(pat *uiaPatternState, keyID string) (action string, hr uint32) {
	if pat.disabled {
		return "", hrUIAElementNotEnabled
	}
	if pat.busy || keyID == "" {
		return "", uiaEInvalidOperation
	}
	switch {
	case pat.hasAction(uiaActPress):
		return "press", 0
	case pat.hasAction(uiaActToggle):
		return "toggle", 0
	case pat.hasAction(uiaActSelect):
		return "select", 0
	default:
		return "", uiaEInvalidOperation
	}
}

func uiaPlanToggle(pat *uiaPatternState, keyID string) (action string, hr uint32) {
	if pat.disabled {
		return "", hrUIAElementNotEnabled
	}
	if pat.busy || pat.readOnly || keyID == "" {
		return "", uiaEInvalidOperation
	}
	switch {
	case pat.hasAction(uiaActToggle):
		return "toggle", 0
	case pat.hasAction(uiaActPress):
		return "press", 0
	default:
		return "", uiaEInvalidOperation
	}
}

func uiaPickSelectAction(pat *uiaPatternState) string {
	switch {
	case pat.highlightableSuggestion:
		return "highlight_suggestion"
	case pat.hasAction(uiaActSelect):
		return "select"
	case pat.hasAction(uiaActToggle):
		return "toggle"
	case pat.hasAction(uiaActPress):
		return "press"
	default:
		return ""
	}
}

func uiaPlanSelect(pat *uiaPatternState, keyID string) (action string, noop bool, hr uint32) {
	if pat.disabled {
		return "", false, hrUIAElementNotEnabled
	}
	if pat.busy {
		return "", false, uiaEInvalidOperation
	}
	if pat.isSelected() {
		return "", true, 0
	}
	act := uiaPickSelectAction(pat)
	if act == "" || keyID == "" {
		return "", false, uiaEInvalidOperation
	}
	return act, false, 0
}

func uiaPlanAddToSelection(pat *uiaPatternState, keyID string, hasContainer bool, containerSelectedCount int) (action string, noop bool, hr uint32) {
	if pat.disabled {
		return "", false, hrUIAElementNotEnabled
	}
	if pat.busy {
		return "", false, uiaEInvalidOperation
	}
	if !pat.inMultiselectable && hasContainer && (containerSelectedCount > 1 || (containerSelectedCount == 1 && !pat.isSelected())) {
		return "", false, uiaEInvalidOperation
	}
	return uiaPlanSelect(pat, keyID)
}

func uiaPlanRemoveFromSelection(pat *uiaPatternState, keyID string) (action string, noop bool, hr uint32) {
	if pat.disabled {
		return "", false, hrUIAElementNotEnabled
	}
	if pat.busy || pat.role == "radio" || pat.role == "menuitemradio" {
		return "", false, uiaEInvalidOperation
	}
	if !pat.isSelected() {
		return "", true, 0
	}
	if keyID == "" || !pat.hasAction(uiaActDeselect) {
		return "", false, uiaEInvalidOperation
	}
	return "deselect", false, 0
}

func uiaPlanExpandCollapse(pat *uiaPatternState, keyID string, expand bool) (action string, noop bool, hr uint32) {
	if pat.disabled {
		return "", false, hrUIAElementNotEnabled
	}
	if pat.busy || !pat.hasExpanded {
		return "", false, uiaEInvalidOperation
	}
	if expand == pat.expanded {
		return "", true, 0
	}
	if keyID == "" {
		return "", false, uiaEInvalidOperation
	}
	if expand {
		if !pat.hasAction(uiaActExpand) {
			return "", false, uiaEInvalidOperation
		}
		return "expand", false, 0
	}
	if !pat.hasAction(uiaActCollapse) {
		return "", false, uiaEInvalidOperation
	}
	return "collapse", false, 0
}

func uiaPlanSetValue(pat *uiaPatternState, keyID string, valid, hasHandler bool) uint32 {
	if !valid {
		return uiaEInvalidArg
	}
	if pat.disabled {
		return hrUIAElementNotEnabled
	}
	if pat.busy || keyID == "" || !pat.canSetValue() || !hasHandler {
		return uiaEInvalidOperation
	}
	return 0
}

func uiaPlanRangeSetValue(pat *uiaPatternState, keyID string, val float64, hasHandler bool) (normalized float64, formatted string, hr uint32) {
	if math.IsNaN(val) || math.IsInf(val, 0) || !pat.hasRange || val < pat.minVal || val > pat.maxVal {
		return 0, "", uiaEInvalidArg
	}
	if pat.disabled {
		return 0, "", hrUIAElementNotEnabled
	}
	if pat.role == "progressbar" || pat.busy || keyID == "" || pat.rangeIsReadOnly() || !hasHandler {
		return 0, "", uiaEInvalidOperation
	}
	if val == 0 {
		val = 0 // Normalize -0.0 to +0.0.
	}
	return val, strconv.FormatFloat(val, 'g', -1, 64), 0
}

func uiaPlanSetFocus(pat *uiaPatternState, keyID string, windowFocused, isFocusTarget bool) (dispatchFocus, noop bool, hr uint32) {
	if pat.disabled && !pat.hasAction(uiaActFocus) {
		return false, false, hrUIAElementNotEnabled
	}
	if pat.busy {
		return false, false, uiaEInvalidOperation
	}
	if windowFocused && isFocusTarget {
		return false, true, 0
	}
	if keyID != "" && pat.hasAction(uiaActFocus) {
		return true, false, 0
	}
	return false, false, uiaEInvalidOperation
}

func uiaSkipNodeWalk(n *platform.AXNode, depth int, seen map[*platform.AXNode]bool) bool {
	return n == nil || depth > uiaMaxTreeDepth || seen[n]
}

// uiaFindUniqueNodeByID scans the entire tree without early exit so duplicate
// IDs anywhere in the tree are always rejected.
func uiaFindUniqueNodeByID(root *platform.AXNode, id string) *platform.AXNode {
	if root == nil || id == "" {
		return nil
	}
	var match *platform.AXNode
	dup := false
	seen := make(map[*platform.AXNode]bool)
	var walk func(n *platform.AXNode, depth int)
	walk = func(n *platform.AXNode, depth int) {
		if uiaSkipNodeWalk(n, depth, seen) {
			return
		}
		seen[n] = true
		if n.ID == id {
			if match != nil {
				dup = true
			} else {
				match = n
			}
		}
		if n.Role == "webview" {
			return
		}
		for _, c := range n.Children {
			walk(c, depth+1)
		}
	}
	walk(root, 0)
	if dup {
		return nil
	}
	return match
}

// uiaResolvePendingSource validates an async action target against the freshest
// pending tree (w.ax.root if rootChanged, else b.stagedRoot if rootDirty, else
// the materialized rec.source) using full-tree uniqueness and SameActionTarget.
func uiaResolvePendingSource(
	id string,
	captured *platform.AXNode,
	materialized *platform.AXNode,
	winRootChanged bool,
	winRoot *platform.AXNode,
	bridgeRootDirty bool,
	bridgeStagedRoot *platform.AXNode,
) (*platform.AXNode, bool) {
	return uiaResolvePendingSourceForIntent(
		0,
		id,
		captured,
		materialized,
		winRootChanged,
		winRoot,
		bridgeRootDirty,
		bridgeStagedRoot,
	)
}

// uiaResolvePendingSourceForIntent validates an async action target using
// axplan.SameFocusTarget for uiaIntentFocus and axplan.SameActionTarget otherwise.
func uiaResolvePendingSourceForIntent(
	intent uiaPendingIntent,
	id string,
	captured *platform.AXNode,
	materialized *platform.AXNode,
	winRootChanged bool,
	winRoot *platform.AXNode,
	bridgeRootDirty bool,
	bridgeStagedRoot *platform.AXNode,
) (*platform.AXNode, bool) {
	var live *platform.AXNode
	switch {
	case winRootChanged:
		live = uiaFindUniqueNodeByID(winRoot, id)
	case bridgeRootDirty:
		live = uiaFindUniqueNodeByID(bridgeStagedRoot, id)
	default:
		live = materialized
	}
	matched := axplan.SameActionTarget(captured, live)
	if intent == uiaIntentFocus {
		matched = axplan.SameFocusTarget(captured, live)
	}
	if !matched {
		return nil, false
	}
	return live, true
}

// uiaPendingIntent captures the semantic UIA request queued across thread/post
// boundaries so dequeue replans against live node state instead of replaying a
// stale fallback action name (such as calling "toggle" twice for two Select calls).
type uiaPendingIntent uint8

const (
	uiaIntentInvoke uiaPendingIntent = iota + 1
	uiaIntentToggle
	uiaIntentSelect
	uiaIntentAddSelection
	uiaIntentRemoveSelection
	uiaIntentExpand
	uiaIntentCollapse
	uiaIntentFocus
	uiaIntentSetValue
)

func uiaReplanIntentAction(
	intent uiaPendingIntent,
	liveSrc *platform.AXNode,
	keyID string,
	inMultiselectable bool,
	hasContainer bool,
	containerSelectedCount int,
	windowFocused bool,
	isFocusTarget bool,
) (action string, dispatch bool) {
	pat := uiaBuildPatternState(liveSrc)
	pat.inMultiselectable = inMultiselectable
	switch intent {
	case uiaIntentInvoke:
		act, hr := uiaPlanInvoke(&pat, keyID)
		return act, hr == 0 && act != ""
	case uiaIntentToggle:
		act, hr := uiaPlanToggle(&pat, keyID)
		return act, hr == 0 && act != ""
	case uiaIntentSelect:
		act, noop, hr := uiaPlanSelect(&pat, keyID)
		return act, hr == 0 && !noop && act != ""
	case uiaIntentAddSelection:
		act, noop, hr := uiaPlanAddToSelection(&pat, keyID, hasContainer, containerSelectedCount)
		return act, hr == 0 && !noop && act != ""
	case uiaIntentRemoveSelection:
		act, noop, hr := uiaPlanRemoveFromSelection(&pat, keyID)
		return act, hr == 0 && !noop && act != ""
	case uiaIntentExpand:
		act, noop, hr := uiaPlanExpandCollapse(&pat, keyID, true)
		return act, hr == 0 && !noop && act != ""
	case uiaIntentCollapse:
		act, noop, hr := uiaPlanExpandCollapse(&pat, keyID, false)
		return act, hr == 0 && !noop && act != ""
	case uiaIntentFocus:
		disp, noop, hr := uiaPlanSetFocus(&pat, keyID, windowFocused, isFocusTarget)
		if hr == 0 && disp && !noop {
			return "focus", true
		}
		return "", false
	default:
		return "", false
	}
}

func uiaSlotForIntent(intent uiaPendingIntent, fromRange bool) (slot int, ok bool) {
	switch intent {
	case uiaIntentInvoke:
		return uiaSlotInvoke, true
	case uiaIntentToggle:
		return uiaSlotToggle, true
	case uiaIntentSelect, uiaIntentAddSelection, uiaIntentRemoveSelection:
		return uiaSlotSelectionItem, true
	case uiaIntentExpand, uiaIntentCollapse:
		return uiaSlotExpandCollapse, true
	case uiaIntentFocus:
		return uiaSlotFragment, true
	case uiaIntentSetValue:
		if fromRange {
			return uiaSlotRangeValue, true
		}
		return uiaSlotValue, true
	default:
		return -1, false
	}
}

func uiaIsInflightFallback(intent uiaPendingIntent, action string) bool {
	if action != "toggle" && action != "press" {
		return false
	}
	switch intent {
	case uiaIntentSelect, uiaIntentAddSelection:
		return true
	default:
		return false
	}
}

func uiaSameDirectedIntent(a, b uiaPendingIntent) bool {
	if a == 0 || b == 0 {
		return false
	}
	if a == b {
		return true
	}
	selA := a == uiaIntentSelect || a == uiaIntentAddSelection
	selB := b == uiaIntentSelect || b == uiaIntentAddSelection
	return selA && selB
}

// uiaPendingContext captures the live tree context for targetNode in an
// unmaterialized AXNode tree (used for pattern-slot checks, container counts,
// and focus resolution during dequeue replanning).
type uiaPendingContext struct {
	found         bool
	isRoot        bool
	parentCtx     uiaCollectionContext
	hasContainer  bool
	selectedCount int
	targetIsFocus bool
}

func uiaPendingTargetContext(root, targetNode *platform.AXNode) uiaPendingContext {
	var out uiaPendingContext
	if root == nil || targetNode == nil {
		return out
	}
	var targetContainer *platform.AXNode
	var focusedNode *platform.AXNode
	var focusedActive string
	counts := make(map[*platform.AXNode]int)
	containerMulti := make(map[*platform.AXNode]bool)
	seen := make(map[*platform.AXNode]bool)
	var walk func(n *platform.AXNode, parentCtx uiaCollectionContext, container *platform.AXNode, depth int)
	walk = func(n *platform.AXNode, parentCtx uiaCollectionContext, container *platform.AXNode, depth int) {
		if uiaSkipNodeWalk(n, depth, seen) {
			return
		}
		seen[n] = true
		if n.Focused && (focusedNode == nil || focusedNode == root) {
			focusedNode = n
			focusedActive = n.ActiveDescendantID
		}
		if n == targetNode {
			out.found = true
			out.isRoot = depth == 0
			out.parentCtx = parentCtx
		}
		if depth > 0 && container != nil && n.Multiselectable &&
			(uiaIsTablePassthroughWrapper(n, parentCtx) || uiaIsNonTablePassthroughWrapper(n, parentCtx)) {
			containerMulti[container] = true
		}
		if depth > 0 && container != nil && uiaRoleMatchesCollectionContainer(n.Role, parentCtx.kind) {
			mask := uiaComputePatternMask(n, false, parentCtx)
			if mask&(1<<uiaSlotSelectionItem) != 0 {
				pat := uiaBuildPatternState(n)
				if pat.isSelected() {
					counts[container]++
				}
				if n == targetNode {
					targetContainer = container
					out.hasContainer = true
				}
			}
		}
		if n.Role == "webview" {
			return
		}
		nextCtx, isNew := uiaAdvanceCollection(n, parentCtx)
		nextContainer := container
		if isNew {
			nextContainer = n
		} else if nextCtx.kind == uiaCollNone {
			nextContainer = nil
		}
		for _, c := range n.Children {
			walk(c, nextCtx, nextContainer, depth+1)
		}
	}
	walk(root, uiaCollectionContext{}, nil, 0)
	if !out.found {
		return uiaPendingContext{}
	}
	if out.hasContainer {
		out.selectedCount = counts[targetContainer]
		if containerMulti[targetContainer] {
			out.parentCtx.multiselectable = true
		}
	}
	finalFocus := focusedNode
	if finalFocus == nil {
		finalFocus = root
	} else if focusedActive != "" {
		if activeTarget := uiaFindUniqueNodeByID(root, focusedActive); activeTarget != nil {
			finalFocus = activeTarget
		}
	}
	out.targetIsFocus = finalFocus == targetNode
	return out
}

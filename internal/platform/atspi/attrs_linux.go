//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"math"
	"strconv"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

type attrKV struct {
	key   string
	value string
}

func attrsMap(attrs []attrKV) map[string]string {
	if len(attrs) == 0 {
		return map[string]string{}
	}
	out := make(map[string]string, len(attrs))
	for _, kv := range attrs {
		out[kv.key] = kv.value
	}
	return out
}

func isSetMemberRole(role string) bool {
	switch role {
	case "option", "listitem", "tab", "treeitem", "row", "menuitemradio":
		return true
	default:
		return false
	}
}

func isTableCellOrMember(role string) bool {
	return isSetMemberRole(role) || axplan.IsTableCellRole(role)
}

func isSelectableMember(n *platform.AXNode, pctx treeParentCtx) bool {
	if n.Selected {
		return true
	}
	switch n.Role {
	case "option", "tab", "treeitem":
		return true
	case "row":
		return pctx.collectionRole == RoleListBox || pctx.inTable
	case "gridcell":
		return pctx.inGrid || n.GridView
	default:
		return false
	}
}

func resolveNodeLive(n *platform.AXNode, parent liveContext) liveContext {
	atomic := parent.atomic || n.LiveAtomic
	if n.Live == "off" {
		return liveContext{hasLive: true, mode: "off", atomic: atomic}
	}
	if eff := axplan.EffectiveLive(n); eff != "" {
		return liveContext{hasLive: true, mode: eff, atomic: atomic}
	}
	return liveContext{
		hasLive: parent.hasLive,
		mode:    parent.mode,
		atomic:  atomic,
	}
}

func ownSetSize(n *platform.AXNode) *int {
	if isTableCellOrMember(n.Role) || n.Count == nil || *n.Count < 0 {
		return nil
	}
	return n.Count
}

func nextParentCtx(
	n *platform.AXNode,
	isRoot bool,
	mappedRole Role,
	tableNodeID uint64,
	tp *axplan.TablePlan,
	headerRows map[*platform.AXNode]bool,
	tableBuilder *pubTable,
	pctx treeParentCtx,
	nodeLive liveContext,
) treeParentCtx {
	child := treeParentCtx{
		rawRole: n.Role,
		live:    nodeLive,
		setSize: ownSetSize(n),
	}
	if isRoot {
		return child
	}
	if axplan.IsTableContainerRole(n.Role) {
		child.collectionRole = mappedRole
		child.inTable = true
		child.inGrid = n.Role == "grid"
		child.tableNodeID = tableNodeID
		child.tablePlan = tp
		child.headerRows = headerRows
		child.tableBuilder = tableBuilder
		if tp != nil && tp.DataList != nil && tp.DataList.Count != nil && *tp.DataList.Count >= 0 {
			child.setSize = tp.DataList.Count
		}
		return child
	}
	switch n.Role {
	case "row":
		if pctx.inTableRow {
			// Isolate malformed nested row -> row from the enclosing table.
			return child
		}
		child.collectionRole = pctx.collectionRole
		child.inTable = pctx.inTable
		child.inGrid = pctx.inGrid
		if pctx.tableBuilder != nil {
			child.tableNodeID = pctx.tableNodeID
			child.tablePlan = pctx.tablePlan
			child.headerRows = pctx.headerRows
			child.tableBuilder = pctx.tableBuilder
			child.inTableRow = true
			if pctx.tablePlan != nil {
				child.rowPos = pctx.tablePlan.RowPos[n]
			}
			child.colSeq = new(int)
		}
	case "list", "listbox", "tree", "tablist", "menu", "menubar":
		child.collectionRole = mappedRole
	}
	return child
}

type nodeStateInput struct {
	node            *platform.AXNode
	isRoot          bool
	winFocused      bool
	showing         bool
	focusable       bool
	focused         bool
	multiselectable bool
	parentCtx       treeParentCtx
	isHeaderRow     bool
}

func setStateBit(mask *[2]uint32, s State) {
	if s == 0 || s >= 64 {
		return
	}
	mask[s/32] |= 1 << (s % 32)
}

func buildStates(in nodeStateInput) [2]uint32 {
	n := in.node
	var mask [2]uint32
	add := func(s State) {
		setStateBit(&mask, s)
	}
	add(StateVisible)
	if in.showing {
		add(StateShowing)
	}
	if !n.Disabled {
		add(StateEnabled)
		add(StateSensitive)
	}
	readOnly := axplan.IsDerivedReadOnly(n)
	if readOnly {
		add(StateReadOnly)
	}
	if axplan.IsTextFieldLike(n) {
		add(StateSelectableText)
		if !n.Disabled && !readOnly {
			add(StateEditable)
		}
	}
	if in.isRoot && in.winFocused {
		add(StateActive)
	}
	if in.focusable {
		add(StateFocusable)
	}
	if in.focused {
		add(StateFocused)
	}
	if n.Required {
		add(StateRequired)
	}
	if n.HasPopup != "" {
		add(StateHasPopup)
	}
	if n.Expanded != nil {
		add(StateExpandable)
		if *n.Expanded {
			add(StateExpanded)
		}
	}
	if n.Modal {
		add(StateModal)
	}
	if n.Busy {
		add(StateBusy)
	}
	if n.Invalid {
		add(StateInvalidEntry)
	}
	if n.Role == "textfield" || n.Role == "searchbox" {
		if n.Multiline {
			add(StateMultiLine)
		} else {
			add(StateSingleLine)
		}
	}
	if in.multiselectable {
		add(StateMultiselectable)
	}
	switch n.Orientation {
	case "horizontal":
		add(StateHorizontal)
	case "vertical":
		add(StateVertical)
	}
	if !in.isHeaderRow && isSelectableMember(n, in.parentCtx) {
		add(StateSelectable)
	}
	if !in.isHeaderRow && n.Selected {
		add(StateSelected)
	}
	addCheckedStates(&mask, n)
	return mask
}

func addCheckedStates(mask *[2]uint32, n *platform.AXNode) {
	checked := axplan.NormalizeChecked(n.Role, n.Checked)
	if checked < 0 {
		return
	}
	if n.Role == "button" {
		switch checked {
		case 1:
			setStateBit(mask, StatePressed)
		case 2:
			setStateBit(mask, StateIndeterminate)
		}
		return
	}
	setStateBit(mask, StateCheckable)
	if checked == 1 {
		setStateBit(mask, StateChecked)
	}
	if checked == 2 && n.Role != "switch" && n.Role != "radio" && n.Role != "menuitemradio" {
		setStateBit(mask, StateIndeterminate)
	}
}

func buildAttrs(n *platform.AXNode, xmlRole string, pctx treeParentCtx, nodeLive liveContext) []attrKV {
	var attrs []attrKV
	appendKV := func(k, v string) {
		if v == "" {
			return
		}
		attrs = append(attrs, attrKV{key: k, value: sanitizeText(v)})
	}
	appendKV("xml-roles", xmlRole)
	if n.Level > 0 {
		attrs = append(attrs, attrKV{key: "level", value: strconv.Itoa(n.Level)})
	}
	hasValidIndex := n.Index != nil && *n.Index >= 0
	if hasValidIndex && *n.Index < math.MaxInt {
		attrs = append(attrs, attrKV{key: "posinset", value: strconv.Itoa(*n.Index + 1)})
	}
	if isSetMemberRole(n.Role) || hasValidIndex {
		if sz := resolveSetSize(n, pctx.setSize); sz != nil {
			attrs = append(attrs, attrKV{key: "setsize", value: strconv.Itoa(*sz)})
		}
	}
	appendKV("sort", n.SortDirection)
	appendKV("haspopup", n.HasPopup)
	appendKV("placeholder-text", n.Placeholder)
	if !n.Secure {
		appendKV("valuetext", n.ValueText)
	}
	return appendLiveAttrs(attrs, n, nodeLive)
}

func appendLiveAttrs(attrs []attrKV, n *platform.AXNode, nodeLive liveContext) []attrKV {
	if n.Live == "off" {
		attrs = append(attrs, attrKV{key: "live", value: "off"})
	} else if eff := axplan.EffectiveLive(n); eff != "" {
		attrs = append(attrs, attrKV{key: "live", value: eff})
	}
	if nodeLive.hasLive {
		attrs = append(attrs, attrKV{key: "container-live", value: nodeLive.mode})
	}
	if n.LiveAtomic {
		attrs = append(attrs, attrKV{key: "atomic", value: "true"})
	}
	if nodeLive.atomic {
		attrs = append(attrs, attrKV{key: "container-atomic", value: "true"})
	}
	return attrs
}

func resolveSetSize(n *platform.AXNode, parentSize *int) *int {
	if n.Count != nil && *n.Count >= 0 {
		return n.Count
	}
	if parentSize != nil && *parentSize >= 0 {
		return parentSize
	}
	return nil
}

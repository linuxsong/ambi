package core

import (
	"cmp"
	"encoding/binary"
	"hash/maphash"
	"iter"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

// semHashSeed is shared across all semantic and accessibility Merkle hashes in
// this process so incremental and full-rebuild oracle trees produce identical
// hashes for identical semantic snapshots.
var semHashSeed = maphash.MakeSeed()

var (
	semBoolFalse = false
	semBoolTrue  = true
)

type semFieldPresence uint16

const (
	semHasRange semFieldPresence = 1 << iota
	semHasExpanded
	semHasIndex
	semHasCount
	semHasRowIndex
	semHasColumnIndex
	semHasRowCount
	semHasColumnCount
	semHasLabelledBy
	semHasDescribedBy
)

const semRarePresentMask = semHasRange | semHasIndex | semHasCount |
	semHasRowIndex | semHasColumnIndex | semHasRowCount | semHasColumnCount |
	semHasLabelledBy | semHasDescribedBy

const (
	anonActiveDescPrefix = "__ambi_ad:"
	anonRelationPrefix   = "__ambi_rel:"
)

type semNodeFlags uint32

const (
	semFlagDisabled semNodeFlags = 1 << iota
	semFlagReadOnly
	semFlagRequired
	semFlagInvalid
	semFlagFocused
	semFlagSelected
	semFlagSecure
	semFlagModal
	semFlagBusy
	semFlagPrivate
	semFlagMultiselectable
	semFlagLiveAtomic
	semFlagExpandedVal
	semFlagEditable
	semFlagMultiline // reserved; always false in M1.6-prep-a
	semFlagScroller  // reserved; always false in M1.6-prep-a
	semFlagHighlightableSuggestion
	semFlagGridView
	semFlagLabelFromRelation
	semFlagDescFromRelation
	semFlagLabelDerivedPrivate
	semFlagDescDerivedPrivate
)

const (
	semRelationFlagsMask = semFlagLabelFromRelation | semFlagDescFromRelation |
		semFlagLabelDerivedPrivate | semFlagDescDerivedPrivate
	semHashExcludedFlags = semFlagScroller | semFlagLabelFromRelation | semFlagDescFromRelation
)

type semActionMask uint16

const (
	semActActivate semActionMask = 1 << iota
	semActToggle
	semActFocus
	semActSetValue
	semActIncrement
	semActDecrement
	semActExpand
	semActCollapse
	semActContextMenu
	semActSelect
	semActDeselect
	semActFocusEligible
)

const semBusyBlockedActions = semActActivate | semActToggle | semActSetValue |
	semActIncrement | semActDecrement | semActExpand | semActCollapse |
	semActSelect | semActDeselect

var semActionNames = [...]string{
	"activate",
	"toggle",
	"focus",
	"set_value",
	"increment",
	"decrement",
	"expand",
	"collapse",
	"context_menu",
	"select",
	"deselect",
}

// axActionNames defines the 8-bit AX action wire order.
// Context menu is intentionally omitted at the AX layer (downgraded in
// semMaskToAXMask) because platform AX layers have no context_menu primitive,
// and activate maps to wire name "press".
var axActionNames = [...]string{
	"press",
	"toggle",
	"focus",
	"set_value",
	"increment",
	"decrement",
	"expand",
	"collapse",
}

// axActionSets holds the 256 prebuilt read-only AX action slices shared across
// exported *platform.AXNode instances.
var axActionSets [1 << len(axActionNames)][]string

func init() {
	for m := range axActionSets {
		if m == 0 {
			continue
		}
		acts := make([]string, 0, len(axActionNames))
		for i, name := range axActionNames {
			if m&(1<<i) != 0 {
				acts = append(acts, name)
			}
		}
		axActionSets[m] = acts
	}
}

func semVisibleActionMask(m semActionMask) semActionMask {
	if m&semActFocusEligible != 0 {
		m = (m &^ semActFocusEligible) | semActFocus
	}
	return m
}

func semMaskToAXMask(m semActionMask) uint8 {
	// Bits 0..7 align 1:1 with axActionNames (activate->press, toggle, focus,
	// set_value, increment, decrement, expand, collapse). Higher bits
	// (context_menu, select, deselect, focus_eligible) are explicitly omitted from AX.
	return uint8(m & 0xff)
}

func parseSemanticActionOp(op string) (semActionMask, bool) {
	switch op {
	case "activate", "press":
		return semActActivate, true
	case "toggle":
		return semActToggle, true
	case "focus":
		return semActFocus, true
	case "set_value":
		return semActSetValue, true
	case "increment":
		return semActIncrement, true
	case "decrement":
		return semActDecrement, true
	case "expand":
		return semActExpand, true
	case "collapse":
		return semActCollapse, true
	case "context_menu":
		return semActContextMenu, true
	case "select":
		return semActSelect, true
	case "deselect":
		return semActDeselect, true
	default:
		return 0, false
	}
}

func editableColdOf(n *RenderNode) *editableCold {
	if n == nil || n.kind != kindEditableText || n.cold == nil {
		return nil
	}
	return n.cold.editable
}

func nodeReadOnly(n *RenderNode) bool {
	if n == nil || n.cold == nil {
		return false
	}
	if n.cold.semantics != nil && n.cold.semantics.spec.readOnly {
		return true
	}
	if ec := editableColdOf(n); ec != nil && ec.spec.ReadOnly {
		return true
	}
	return false
}

func nodeEditableWritable(n *RenderNode) bool {
	ec := editableColdOf(n)
	return ec != nil && ec.state != nil && !nodeReadOnly(n)
}

func isSelectableCollectionRole(role SemanticRole) bool {
	switch role {
	case RoleList, RoleListBox, RoleTable, RoleTree, RoleTreeGrid,
		RoleGrid, RoleTabList, RoleRadioGroup, RoleMenu, RoleMenuBar:
		return true
	default:
		return false
	}
}

func nodeMultiselectableEffect(n *RenderNode, expRole SemanticRole) (val bool, override bool) {
	if n == nil {
		return false, false
	}
	if n.cold != nil && n.cold.semantics != nil {
		spec := &n.cold.semantics.spec
		if spec.setMask&semSetMultiselectable != 0 {
			return spec.multiselectable, true
		}
	}
	if isSelectableCollectionRole(expRole) {
		return false, true
	}
	return false, false
}

func nodeInMultiselectableContainer(n *RenderNode) bool {
	if n == nil {
		return false
	}
	for cur := n.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			return false
		}
		if val, ok := nodeMultiselectableEffect(cur, exportSemanticRole(cur)); ok {
			return val
		}
	}
	return false
}

// nodeActivationBlocked is the single source of truth for activation blocking
// across pointer click/press retirement, keyboard L2 activation, Ref.Activate,
// async RovingOptions.ActivateOnMove, and semantic activate/toggle actions.
// Semantic ReadOnly is intentionally pure semantic and does not block physical
// activation (D4664 #Y2); controls enforce physical read-only via BlockActivation.
func nodeActivationBlocked(n *RenderNode) bool {
	if n == nil {
		return false
	}
	if n.flags&flagBlockActivation != 0 {
		return true
	}
	if n.cold == nil || n.cold.semantics == nil {
		return false
	}
	spec := &n.cold.semantics.spec
	if spec.busy {
		return true
	}
	role := exportSemanticRole(n)
	return role == RoleRadio && spec.checked == TriStateTrue
}

// semanticActionAllowed is the sole action-level eligibility source of truth
// shared by computeNodeSemanticActions, SemNode.Actions, AXNode.Actions, and
// performSemanticAction/dispatchSemanticAction (D4469, ADR-004:47,54).
func semanticActionAllowed(t *treeStore, n *RenderNode, op semActionMask) bool {
	if n == nil || op == 0 || n.flags&(flagDead|flagHidden|flagDisabled) != 0 || nodeBlockedByOverlay(t, n) {
		return false
	}
	if nodeSemDisabled(n) && op&(semActFocus|semActFocusEligible) == 0 {
		return false
	}
	if op&(semActFocus|semActFocusEligible) != 0 && n.flags&flagFocusExcluded != 0 {
		return false
	}
	if op&(semActActivate|semActToggle) != 0 && nodeActivationBlocked(n) {
		return false
	}
	if n.flags&flagBlockActivation != 0 && op&(semActExpand|semActCollapse) != 0 && !hasExplicitOnExpand(n) {
		return false
	}
	readOnly := nodeReadOnly(n)
	var busy bool
	if n.cold != nil && n.cold.semantics != nil {
		busy = n.cold.semantics.spec.busy
	}
	if readOnly && (op&(semActSetValue|semActIncrement|semActDecrement|semActToggle) != 0 ||
		(op&semActActivate != 0 && isToggleSemanticRole(exportSemanticRole(n)))) {
		return false
	}
	if busy && op&semBusyBlockedActions != 0 {
		return false
	}
	return true
}

func hasActivateHandler(n *RenderNode) bool {
	if n == nil || n.cold == nil {
		return false
	}
	if n.cold.semantics != nil && n.cold.semantics.spec.onActivate != nil {
		return true
	}
	if ic := n.cold.interact; ic != nil {
		return ic.onClick != nil || !isEmptyActionCall(ic.actionCall)
	}
	return false
}

func computeNodeSemanticActions(t *treeStore, n *RenderNode, role SemanticRole) semActionMask {
	return computeNodeSemanticActionsWithCtx(t, n, role, nodeInMultiselectableContainer(n))
}

func computeNodeSemanticActionsWithCtx(t *treeStore, n *RenderNode, role SemanticRole, inMultiselectable bool) semActionMask {
	if n == nil {
		return 0
	}
	var spec *semanticsSpec
	if n.cold != nil && n.cold.semantics != nil {
		spec = &n.cold.semantics.spec
	}
	var raw semActionMask
	hasAct := hasActivateHandler(n)
	if hasAct {
		if isToggleSemanticRole(role) {
			raw |= semActToggle
		} else {
			raw |= semActActivate
		}
	}
	if n.flags&flagFocusable != 0 {
		raw |= semActFocus
	} else if isFocusEligibleNode(n) || nodeFocusDelegate(n) != nil {
		raw |= semActFocusEligible
	}
	if (spec != nil && spec.onSetValue != nil) || nodeEditableWritable(n) {
		raw |= semActSetValue
	}
	if spec != nil {
		if spec.onIncrement != nil {
			raw |= semActIncrement
		}
		if spec.onDecrement != nil {
			raw |= semActDecrement
		}
		expandedCapable := spec.hasExpanded && (spec.onExpand != nil || (!isToggleSemanticRole(role) && hasAct))
		if expandedCapable {
			raw |= semActExpand | semActCollapse
		}
		if spec.onSelect != nil {
			raw |= semActSelect
			if inMultiselectable {
				raw |= semActDeselect
			}
		}
	}
	if nodeHasContextMenuHandler(n) {
		raw |= semActContextMenu
	}
	if raw == 0 {
		return 0
	}
	var out semActionMask
	for bit := semActionMask(1); bit <= semActFocusEligible; bit <<= 1 {
		if raw&bit != 0 && semanticActionAllowed(t, n, bit) {
			out |= bit
		}
	}
	return out
}

type semNodeRare struct {
	minVal          float64
	maxVal          float64
	level           int
	index           int
	count           int
	rowIndex        int
	columnIndex     int
	rowCount        int
	columnCount     int
	inlineSemantics []InlineSemanticSpan
	labelledByIDs   []string
	describedByIDs  []string
	options         []string
	namedActions    []*actionMeta
	hasOptions      bool
}

// semNode is the immutable exported semantic tree node (200 B / ptrdata 184 B on 64-bit).
type semNode struct {
	nodeID             NodeID
	id                 string
	role               SemanticRole
	label              string
	value              string
	valueText          string
	description        string
	placeholder        string
	activeDescendantID string

	bounds Rect
	rare   *semNodeRare

	flags      semNodeFlags
	present    semFieldPresence
	actionMask semActionMask

	checked       TriState
	hasPopup      PopupKind
	orientation   SemanticOrientation
	sortDirection SortDirection
	live          LivePoliteness
	agentMeta     uint8 // internal read-only agent preflight projection; fits in existing 3 B pad, excluded from hashes

	children []*semNode
}

const (
	semAgentMetaBlockedByOverlay uint8 = 1 << 0
	semAgentMetaHasOnExpand      uint8 = 1 << 1
	semAgentMetaActivateCapShift       = 2
	semAgentMetaActivateCapMask  uint8 = 0x3 << semAgentMetaActivateCapShift
	semAgentMetaPhysDisabled     uint8 = 1 << 4
)

func packSemAgentMeta(n *RenderNode, spec *semanticsSpec, anc semAncCtx) uint8 {
	var meta uint8
	if anc.blockedByOverlay {
		meta |= semAgentMetaBlockedByOverlay
	}
	if spec != nil && spec.onExpand != nil {
		meta |= semAgentMetaHasOnExpand
	}
	if n.flags&flagDisabled != 0 {
		meta |= semAgentMetaPhysDisabled
	}
	meta |= (nodeActivateCap(n) & 0x3) << semAgentMetaActivateCapShift
	return meta
}

func (n *semNode) ensureRare() *semNodeRare {
	if n.rare == nil {
		n.rare = &semNodeRare{}
	}
	return n.rare
}

func (n *semNode) isPrivate() bool {
	return n != nil && n.flags&semFlagPrivate != 0
}

func semNodeNeedsRedaction(n *semNode) bool {
	if n == nil {
		return false
	}
	if n.isPrivate() {
		return true
	}
	if n.flags&(semFlagLabelDerivedPrivate|semFlagDescDerivedPrivate) != 0 {
		return true
	}
	return n.role == RoleWebView
}

// SemNode is an immutable, 8-byte comparable read-only handle to a node in an
// exported SemanticTree. Zero values are safe to query and never panic.
// Value equality (a == b) tests pointer identity across unchanged subtrees.
type SemNode struct {
	n *semNode
}

// Valid reports whether s refers to a live exported semantic node.
func (s SemNode) Valid() bool { return s.n != nil }

// NodeID returns the backing RenderNode handle (0 for the synthetic RoleWindow root).
func (s SemNode) NodeID() NodeID {
	if s.n == nil {
		return 0
	}
	return s.n.nodeID
}

// ID returns the disambiguated semantic ID of s, or "" if anonymous.
func (s SemNode) ID() string {
	if s.n == nil {
		return ""
	}
	return s.n.id
}

// Role returns the semantic role of s.
func (s SemNode) Role() SemanticRole {
	if s.n == nil {
		return RoleNone
	}
	return s.n.role
}

// Label returns the accessible label of s.
func (s SemNode) Label() string {
	if s.n == nil {
		return ""
	}
	return s.n.label
}

// Value returns the accessible value of s.
func (s SemNode) Value() string {
	if s.n == nil {
		return ""
	}
	return s.n.value
}

// ValueText returns the localized value text of s.
func (s SemNode) ValueText() string {
	if s.n == nil {
		return ""
	}
	return s.n.valueText
}

// Description returns the accessible description of s.
func (s SemNode) Description() string {
	if s.n == nil {
		return ""
	}
	return s.n.description
}

// Placeholder returns the accessible placeholder text of s.
func (s SemNode) Placeholder() string {
	if s.n == nil {
		return ""
	}
	return s.n.placeholder
}

// Range returns the numeric [min, max] range bounds and whether a range is set.
func (s SemNode) Range() (minVal, maxVal float64, ok bool) {
	if s.n == nil || s.n.rare == nil || s.n.present&semHasRange == 0 {
		return 0, 0, false
	}
	return s.n.rare.minVal, s.n.rare.maxVal, true
}

// Bounds returns the logical window-space bounds of s.
func (s SemNode) Bounds() Rect {
	if s.n == nil {
		return Rect{}
	}
	return s.n.bounds
}

// Checked returns the checkable TriState of s.
func (s SemNode) Checked() TriState {
	if s.n == nil {
		return TriStateUnset
	}
	return s.n.checked
}

// Expanded returns the expanded state and whether the node is expandable.
func (s SemNode) Expanded() (bool, bool) {
	if s.n == nil || s.n.present&semHasExpanded == 0 {
		return false, false
	}
	return s.n.flags&semFlagExpandedVal != 0, true
}

// HasPopup returns the associated popup kind of s.
func (s SemNode) HasPopup() PopupKind {
	if s.n == nil {
		return PopupNone
	}
	return s.n.hasPopup
}

// ActiveDescendantID returns the exported semantic ID of the active descendant,
// or "" when unset or unexported. Explicit targets return their public
// SemNode.ID() (resolvable via SemanticTree.Find), whereas anonymous targets
// return a process-local framework-assigned opaque alias ("__ambi_ad:...")
// that is NOT indexed by SemanticTree.Find and may renumber across sibling
// insertions/removals, while matching platform.AXNode and dev.AccessibilityNode
// target IDs 1:1 (D4478 A'-4).
func (s SemNode) ActiveDescendantID() string {
	if s.n == nil {
		return ""
	}
	return s.n.activeDescendantID
}

// LabelledByIDCount returns the number of exported LabelledBy target IDs on s.
func (s SemNode) LabelledByIDCount() int {
	if s.n == nil || s.n.rare == nil {
		return 0
	}
	return len(s.n.rare.labelledByIDs)
}

// LabelledByID returns the i-th exported LabelledBy target ID on s, or "" if
// out of range. Explicit targets return their public SemNode.ID(), whereas
// anonymous targets return process-local opaque AX aliases ("__ambi_ad:..." or
// "__ambi_rel:...") not indexed by SemanticTree.Find.
func (s SemNode) LabelledByID(i int) string {
	if s.n == nil || s.n.rare == nil || i < 0 || i >= len(s.n.rare.labelledByIDs) {
		return ""
	}
	return s.n.rare.labelledByIDs[i]
}

// LabelledByIDs returns an iterator over exported LabelledBy target IDs on s.
func (s SemNode) LabelledByIDs() iter.Seq[string] {
	return func(yield func(string) bool) {
		if s.n == nil || s.n.rare == nil {
			return
		}
		for _, id := range s.n.rare.labelledByIDs {
			if !yield(id) {
				return
			}
		}
	}
}

// DescribedByIDCount returns the number of exported DescribedBy target IDs on s.
func (s SemNode) DescribedByIDCount() int {
	if s.n == nil || s.n.rare == nil {
		return 0
	}
	return len(s.n.rare.describedByIDs)
}

// DescribedByID returns the i-th exported DescribedBy target ID on s, or "" if
// out of range. Explicit targets return their public SemNode.ID(), whereas
// anonymous targets return process-local opaque AX aliases ("__ambi_ad:..." or
// "__ambi_rel:...") not indexed by SemanticTree.Find.
func (s SemNode) DescribedByID(i int) string {
	if s.n == nil || s.n.rare == nil || i < 0 || i >= len(s.n.rare.describedByIDs) {
		return ""
	}
	return s.n.rare.describedByIDs[i]
}

// DescribedByIDs returns an iterator over exported DescribedBy target IDs on s.
func (s SemNode) DescribedByIDs() iter.Seq[string] {
	return func(yield func(string) bool) {
		if s.n == nil || s.n.rare == nil {
			return
		}
		for _, id := range s.n.rare.describedByIDs {
			if !yield(id) {
				return
			}
		}
	}
}

// Orientation returns the widget orientation of s.
func (s SemNode) Orientation() SemanticOrientation {
	if s.n == nil {
		return OrientationUnset
	}
	return s.n.orientation
}

// SortDirection returns the sort direction of s.
func (s SemNode) SortDirection() SortDirection {
	if s.n == nil {
		return SortNone
	}
	return s.n.sortDirection
}

// Live returns the effective live region politeness of s.
func (s SemNode) Live() LivePoliteness {
	if s.n == nil {
		return LiveUnset
	}
	return s.n.live
}

// LiveAtomic reports whether updates announce the entire live region.
func (s SemNode) LiveAtomic() bool {
	return s.n != nil && s.n.flags&semFlagLiveAtomic != 0
}

// Level returns the 1-based heading or hierarchy depth (0 when unset).
func (s SemNode) Level() int {
	if s.n == nil || s.n.rare == nil {
		return 0
	}
	return s.n.rare.level
}

// Disabled reports the combined physical OR semantic disabled state of s.
// Focusability is signaled solely by HasAction("focus").
func (s SemNode) Disabled() bool { return s.n != nil && s.n.flags&semFlagDisabled != 0 }

// ReadOnly reports whether s is read-only.
func (s SemNode) ReadOnly() bool { return s.n != nil && s.n.flags&semFlagReadOnly != 0 }

// Required reports whether s is required.
func (s SemNode) Required() bool { return s.n != nil && s.n.flags&semFlagRequired != 0 }

// Invalid reports whether s is invalid.
func (s SemNode) Invalid() bool { return s.n != nil && s.n.flags&semFlagInvalid != 0 }

// Focused reports whether s holds keyboard focus.
func (s SemNode) Focused() bool { return s.n != nil && s.n.flags&semFlagFocused != 0 }

// Selected reports whether s is selected.
func (s SemNode) Selected() bool { return s.n != nil && s.n.flags&semFlagSelected != 0 }

// Secure reports whether s is a password/secret control.
func (s SemNode) Secure() bool { return s.n != nil && s.n.flags&semFlagSecure != 0 }

// Modal reports whether s defines a modal scope.
func (s SemNode) Modal() bool { return s.n != nil && s.n.flags&semFlagModal != 0 }

// Busy reports whether s is currently busy.
func (s SemNode) Busy() bool { return s.n != nil && s.n.flags&semFlagBusy != 0 }

// Private reports whether s itself (or an inline text descendant collected into s)
// carries privacy-sensitive content (semFlagPrivate). It does NOT become true
// merely because Label or Description was derived via LabelledBy/DescribedBy from
// another Private node; SemanticTree.Redacted() and Agent low-privilege redaction
// clear those relation-derived text fields precisely using internal provenance
// bits while preserving the host's own non-private fields (Value, Range, etc.)
// per D4478 A'-3.
func (s SemNode) Private() bool { return s.n != nil && s.n.flags&semFlagPrivate != 0 }

// Multiselectable reports whether s supports selecting multiple items.
func (s SemNode) Multiselectable() bool {
	return s.n != nil && s.n.flags&semFlagMultiselectable != 0
}

// Editable reports whether s is directly text-editable.
func (s SemNode) Editable() bool {
	return s.n != nil && s.n.flags&semFlagEditable != 0
}

// Multiline reports whether s is a multiline text input.
// Reserved in M1.6-prep-a; always returns false until multiline editable wiring lands.
func (s SemNode) Multiline() bool {
	return s.n != nil && s.n.flags&semFlagMultiline != 0
}

// HighlightableSuggestion reports whether s is a highlightable completion/combobox suggestion.
func (s SemNode) HighlightableSuggestion() bool {
	return s.n != nil && s.n.flags&semFlagHighlightableSuggestion != 0
}

// GridView reports whether s participates in grid-view layout semantics.
func (s SemNode) GridView() bool {
	return s.n != nil && s.n.flags&semFlagGridView != 0
}

// Index returns the 0-based position in set and whether it is present.
func (s SemNode) Index() (int, bool) {
	if s.n == nil || s.n.rare == nil || s.n.present&semHasIndex == 0 {
		return 0, false
	}
	return s.n.rare.index, true
}

// Count returns the collection size and whether it is present.
func (s SemNode) Count() (int, bool) {
	if s.n == nil || s.n.rare == nil || s.n.present&semHasCount == 0 {
		return 0, false
	}
	return s.n.rare.count, true
}

// RowIndex returns the 0-based row index and whether it is present.
func (s SemNode) RowIndex() (int, bool) {
	if s.n == nil || s.n.rare == nil || s.n.present&semHasRowIndex == 0 {
		return 0, false
	}
	return s.n.rare.rowIndex, true
}

// ColumnIndex returns the 0-based column index and whether it is present.
func (s SemNode) ColumnIndex() (int, bool) {
	if s.n == nil || s.n.rare == nil || s.n.present&semHasColumnIndex == 0 {
		return 0, false
	}
	return s.n.rare.columnIndex, true
}

// RowCount returns the row count and whether it is present.
func (s SemNode) RowCount() (int, bool) {
	if s.n == nil || s.n.rare == nil || s.n.present&semHasRowCount == 0 {
		return 0, false
	}
	return s.n.rare.rowCount, true
}

// ColumnCount returns the column count and whether it is present.
func (s SemNode) ColumnCount() (int, bool) {
	if s.n == nil || s.n.rare == nil || s.n.present&semHasColumnCount == 0 {
		return 0, false
	}
	return s.n.rare.columnCount, true
}

// ActionCount returns the number of enabled semantic actions on s.
func (s SemNode) ActionCount() int {
	if s.n == nil || s.n.actionMask == 0 {
		return 0
	}
	mask := semVisibleActionMask(s.n.actionMask)
	count := 0
	for i := range semActionNames {
		if mask&(1<<i) != 0 {
			count++
		}
	}
	return count
}

// Action returns the i-th enabled semantic action name in canonical order, or
// "" if i is out of range.
func (s SemNode) Action(i int) string {
	if s.n == nil || i < 0 || s.n.actionMask == 0 {
		return ""
	}
	mask := semVisibleActionMask(s.n.actionMask)
	idx := 0
	for bit, name := range semActionNames {
		if mask&(1<<bit) == 0 {
			continue
		}
		if idx == i {
			return name
		}
		idx++
	}
	return ""
}

// HasAction reports whether action is enabled on s.
func (s SemNode) HasAction(action string) bool {
	if s.n == nil || s.n.actionMask == 0 {
		return false
	}
	mask := semVisibleActionMask(s.n.actionMask)
	for bit, name := range semActionNames {
		if name == action {
			return mask&(1<<bit) != 0
		}
	}
	return false
}

// Actions returns an iterator over the enabled semantic action names on s.
func (s SemNode) Actions() iter.Seq[string] {
	return func(yield func(string) bool) {
		if s.n == nil || s.n.actionMask == 0 {
			return
		}
		mask := semVisibleActionMask(s.n.actionMask)
		for bit, name := range semActionNames {
			if mask&(1<<bit) != 0 {
				if !yield(name) {
					return
				}
			}
		}
	}
}

// ChildCount returns the number of direct semantic children of s.
func (s SemNode) ChildCount() int {
	if s.n == nil {
		return 0
	}
	return len(s.n.children)
}

// Child returns the i-th semantic child of s, or the zero SemNode if i is out
// of range.
func (s SemNode) Child(i int) SemNode {
	if s.n == nil || i < 0 || i >= len(s.n.children) {
		return SemNode{}
	}
	return SemNode{n: s.n.children[i]}
}

// Children returns an iterator over the direct semantic children of s.
func (s SemNode) Children() iter.Seq[SemNode] {
	return func(yield func(SemNode) bool) {
		if s.n == nil {
			return
		}
		for _, ch := range s.n.children {
			if !yield(SemNode{n: ch}) {
				return
			}
		}
	}
}

// InlineSemanticCount returns the number of inline semantic spans projected on s.
func (s SemNode) InlineSemanticCount() int {
	if s.n == nil || s.n.rare == nil {
		return 0
	}
	return len(s.n.rare.inlineSemantics)
}

// InlineSemantic returns the i-th inline semantic span on s, or the zero value if out of range.
func (s SemNode) InlineSemantic(i int) InlineSemanticSpan {
	if s.n == nil || s.n.rare == nil || i < 0 || i >= len(s.n.rare.inlineSemantics) {
		return InlineSemanticSpan{}
	}
	return s.n.rare.inlineSemantics[i]
}

// InlineSemantics returns an iterator over the inline semantic spans projected on s.
func (s SemNode) InlineSemantics() iter.Seq[InlineSemanticSpan] {
	return func(yield func(InlineSemanticSpan) bool) {
		if s.n == nil || s.n.rare == nil {
			return
		}
		for _, sp := range s.n.rare.inlineSemantics {
			if !yield(sp) {
				return
			}
		}
	}
}

// Options returns a freshly cloned copy of exported options and whether non-nil
// options were exported (distinguishing absent/nil from non-nil empty []string{}).
func (s SemNode) Options() ([]string, bool) {
	if s.n == nil || s.n.rare == nil || !s.n.rare.hasOptions {
		return nil, false
	}
	if len(s.n.rare.options) == 0 {
		return []string{}, true
	}
	return slices.Clone(s.n.rare.options), true
}

// Descendants returns a preorder DFS iterator over all strict descendants of s.
func (s SemNode) Descendants() iter.Seq[SemNode] {
	return func(yield func(SemNode) bool) {
		if s.n == nil {
			return
		}
		var walk func(*semNode) bool
		walk = func(cur *semNode) bool {
			for _, ch := range cur.children {
				if !yield(SemNode{n: ch}) {
					return false
				}
				if !walk(ch) {
					return false
				}
			}
			return true
		}
		walk(s.n)
	}
}

// Find searches s and its descendants in preorder DFS for the node with id.
// An empty id always returns (SemNode{}, false).
func (s SemNode) Find(id string) (SemNode, bool) {
	if s.n == nil || id == "" {
		return SemNode{}, false
	}
	if s.n.id == id {
		return s, true
	}
	for d := range s.Descendants() {
		if d.n.id == id {
			return d, true
		}
	}
	return SemNode{}, false
}

// String formats s and its subtree as a human-readable indented summary.
func (s SemNode) String() string {
	if s.n == nil {
		return ""
	}
	var sb strings.Builder
	writeSemNodeString(&sb, s.n, 0)
	return sb.String()
}

func writeSemNodeString(sb *strings.Builder, n *semNode, depth int) {
	for range depth {
		sb.WriteString("  ")
	}
	sb.WriteString(string(n.role))
	if n.id != "" {
		sb.WriteByte('#')
		sb.WriteString(n.id)
	}
	if n.label != "" {
		sb.WriteByte(' ')
		sb.WriteString(strconv.Quote(n.label))
	}
	if n.value != "" {
		sb.WriteString(" value=")
		sb.WriteString(strconv.Quote(n.value))
	}
	if n.flags&semFlagDisabled != 0 {
		sb.WriteString(" disabled")
	}
	if n.flags&semFlagFocused != 0 {
		sb.WriteString(" focused")
	}
	if n.flags&semFlagPrivate != 0 {
		sb.WriteString(" private")
	}
	for _, ch := range n.children {
		sb.WriteByte('\n')
		writeSemNodeString(sb, ch, depth+1)
	}
}

type semanticTextSelection struct {
	scopeNodeID     NodeID
	scopeSemanticID string
	anchor          TextSelectionEndpoint
	anchorPrivate   bool
	focus           TextSelectionEndpoint
	focusPrivate    bool
	plainText       string
	segments        []SelectedTextSegment
	hasPrivate      bool
	redacted        bool
}

func semanticSelectionNeedsRedaction(s *semanticTextSelection) bool {
	return s != nil && (s.hasPrivate || s.anchorPrivate || s.focusPrivate)
}

func redactSemanticTextSelection(s *semanticTextSelection) *semanticTextSelection {
	if s == nil || !semanticSelectionNeedsRedaction(s) {
		return s
	}
	redAnchor := s.anchor
	if s.anchorPrivate {
		redAnchor.Offset = 0
		redAnchor.Redacted = true
	}
	redFocus := s.focus
	if s.focusPrivate {
		redFocus.Offset = 0
		redFocus.Redacted = true
	}
	redSegs := make([]SelectedTextSegment, len(s.segments))
	var redPlain strings.Builder
	for i := range s.segments {
		seg := s.segments[i]
		if seg.Private {
			redSegs[i] = SelectedTextSegment{
				NodeID:           seg.NodeID,
				SemanticID:       seg.SemanticID,
				ParticipantIndex: seg.ParticipantIndex,
				Start:            0,
				End:              0,
				Text:             "",
				Full:             false,
				Private:          true,
				Redacted:         true,
			}
			continue
		}
		redSegs[i] = seg
		if seg.Text != "" {
			if redPlain.Len() > 0 {
				redPlain.WriteByte('\n')
			}
			redPlain.WriteString(seg.Text)
		}
	}
	return &semanticTextSelection{
		scopeNodeID:     s.scopeNodeID,
		scopeSemanticID: s.scopeSemanticID,
		anchor:          redAnchor,
		anchorPrivate:   s.anchorPrivate,
		focus:           redFocus,
		focusPrivate:    s.focusPrivate,
		plainText:       redPlain.String(),
		segments:        redSegs,
		hasPrivate:      s.hasPrivate,
		redacted:        true,
	}
}

func buildSemanticTextSelection(activeIDs *idIndex, resolved *resolvedFrameTextSelection) (sel *semanticTextSelection, selHash, nodeSig uint64) {
	if resolved == nil || !resolved.active {
		return nil, 0, 0
	}
	var semIDByNode map[NodeID]string
	if activeIDs != nil {
		semIDByNode = activeIDs.semIDByNode
	}
	segs := make([]SelectedTextSegment, len(resolved.segments))
	for i := range resolved.segments {
		s := &resolved.segments[i]
		segs[i] = SelectedTextSegment{
			NodeID:           s.nodeID,
			SemanticID:       semIDByNode[s.nodeID],
			ParticipantIndex: s.participantIndex,
			Start:            s.start,
			End:              s.end,
			Text:             s.text,
			Full:             s.full,
			Private:          s.private,
		}
	}
	sel = &semanticTextSelection{
		scopeNodeID:     resolved.scopeID,
		scopeSemanticID: semIDByNode[resolved.scopeID],
		anchor: TextSelectionEndpoint{
			NodeID:           resolved.anchor.nodeID,
			SemanticID:       semIDByNode[resolved.anchor.nodeID],
			ParticipantIndex: resolved.anchorPartIdx,
			Offset:           resolved.anchor.offset,
		},
		anchorPrivate: resolved.anchorPrivate,
		focus: TextSelectionEndpoint{
			NodeID:           resolved.focus.nodeID,
			SemanticID:       semIDByNode[resolved.focus.nodeID],
			ParticipantIndex: resolved.focusPartIdx,
			Offset:           resolved.focus.offset,
		},
		focusPrivate: resolved.focusPrivate,
		plainText:    resolved.plainText,
		segments:     segs,
		hasPrivate:   resolved.hasPrivate,
	}
	selHash, nodeSig = hashSemanticTextSelection(sel)
	return sel, selHash, nodeSig
}

func appendBoolByte(buf []byte, v bool) []byte {
	if v {
		return append(buf, 1)
	}
	return append(buf, 0)
}

func hashSemanticTextSelection(s *semanticTextSelection) (selHash, nodeSig uint64) {
	if s == nil {
		return 0, 0
	}
	var buf [256]byte
	b := buf[:0]
	b = appendHashString(b, s.scopeSemanticID)
	b = appendHashString(b, s.anchor.SemanticID)
	b = binary.AppendVarint(b, int64(s.anchor.ParticipantIndex))
	b = binary.AppendVarint(b, int64(s.anchor.Offset))
	b = appendBoolByte(b, s.anchor.Redacted)
	b = appendBoolByte(b, s.anchorPrivate)
	b = appendHashString(b, s.focus.SemanticID)
	b = binary.AppendVarint(b, int64(s.focus.ParticipantIndex))
	b = binary.AppendVarint(b, int64(s.focus.Offset))
	b = appendBoolByte(b, s.focus.Redacted)
	b = appendBoolByte(b, s.focusPrivate)
	b = appendHashString(b, s.plainText)
	b = appendBoolByte(b, s.hasPrivate)
	b = appendBoolByte(b, s.redacted)
	b = binary.AppendUvarint(b, uint64(len(s.segments)))
	for i := range s.segments {
		seg := &s.segments[i]
		b = appendHashString(b, seg.SemanticID)
		b = binary.AppendVarint(b, int64(seg.ParticipantIndex))
		b = binary.AppendVarint(b, int64(seg.Start))
		b = binary.AppendVarint(b, int64(seg.End))
		b = appendHashString(b, seg.Text)
		b = appendBoolByte(b, seg.Full)
		b = appendBoolByte(b, seg.Private)
		b = appendBoolByte(b, seg.Redacted)
	}
	selHash = maphash.Bytes(semHashSeed, b)
	if selHash == 0 {
		selHash = 1
	}

	var nbBuf [64]byte
	nb := nbBuf[:0]
	nb = binary.LittleEndian.AppendUint64(nb, uint64(s.scopeNodeID))
	nb = binary.LittleEndian.AppendUint64(nb, uint64(s.anchor.NodeID))
	nb = binary.LittleEndian.AppendUint64(nb, uint64(s.focus.NodeID))
	for i := range s.segments {
		nb = binary.LittleEndian.AppendUint64(nb, uint64(s.segments[i].NodeID))
	}
	nodeSig = maphash.Bytes(semHashSeed, nb)
	if nodeSig == 0 {
		nodeSig = 1
	}
	return selHash, nodeSig
}

// SemanticTree is an immutable, pointer-shared exported semantic snapshot.
// All methods are nil-receiver safe.
type SemanticTree struct {
	root           *semNode
	rev            uint64
	byID           map[string]*semNode
	anonAXIDByNode map[NodeID]string
	textSelection  *semanticTextSelection
	needsRedaction bool
	redactedOnce   sync.Once
	redacted       *SemanticTree
}

// TextSelection returns a cloned value snapshot of the active read-only text
// selection exported with t, or (zero, false) when no selection is active
// (D4663 #S5, D4665 #S4, D4473 #RICH-1).
func (t *SemanticTree) TextSelection() (TextSelectionSnapshot, bool) {
	if t == nil || t.textSelection == nil {
		return TextSelectionSnapshot{}, false
	}
	s := t.textSelection
	return TextSelectionSnapshot{
		ScopeNodeID:     s.scopeNodeID,
		ScopeSemanticID: s.scopeSemanticID,
		Anchor:          s.anchor,
		Focus:           s.focus,
		PlainText:       s.plainText,
		Segments:        slices.Clone(s.segments),
		HasPrivate:      s.hasPrivate,
		Redacted:        s.redacted,
	}, true
}

func cloneSemanticTreeForSelection(prev *SemanticTree, rev uint64, treeNeedsRed bool, nextSel *semanticTextSelection) *SemanticTree {
	return &SemanticTree{
		root:           prev.root,
		rev:            rev,
		byID:           prev.byID,
		anonAXIDByNode: prev.anonAXIDByNode,
		textSelection:  nextSel,
		needsRedaction: treeNeedsRed || semanticSelectionNeedsRedaction(nextSel),
	}
}

// Root returns the root SemNode of t, or the zero SemNode when t is nil.
func (t *SemanticTree) Root() SemNode {
	if t == nil {
		return SemNode{}
	}
	return SemNode{n: t.root}
}

// Rev returns the monotonic semantic revision number of t (0 when t is nil).
func (t *SemanticTree) Rev() uint64 {
	if t == nil {
		return 0
	}
	return t.rev
}

// Find returns the SemNode with the given exported ID, or (SemNode{}, false)
// when t is nil, id is empty, or no node matches.
func (t *SemanticTree) Find(id string) (SemNode, bool) {
	if t == nil || id == "" || len(t.byID) == 0 {
		return SemNode{}, false
	}
	if n := t.byID[id]; n != nil {
		return SemNode{n: n}, true
	}
	return SemNode{}, false
}

// Redacted returns an immutable redacted projection of t where Private nodes
// have protected text/value/range fields cleared and RoleWebView nodes have
// Value cleared, backed by an independent redacted ID index while sharing
// unchanged non-private, non-webview sibling subtrees by pointer.
func (t *SemanticTree) Redacted() *SemanticTree {
	if t == nil || !t.needsRedaction {
		return t
	}
	t.redactedOnce.Do(func() {
		redRoot := redactSemNode(t.root)
		var redByID map[string]*semNode
		if len(t.byID) > 0 {
			redByID = make(map[string]*semNode, len(t.byID))
			indexSemTreeByID(redRoot, redByID)
		}
		t.redacted = &SemanticTree{
			root:           redRoot,
			rev:            t.rev,
			byID:           redByID,
			anonAXIDByNode: t.anonAXIDByNode,
			textSelection:  redactSemanticTextSelection(t.textSelection),
			needsRedaction: false,
		}
	})
	return t.redacted
}

// String formats t's root subtree as a human-readable indented summary.
func (t *SemanticTree) String() string {
	if t == nil || t.root == nil {
		return ""
	}
	return SemNode{n: t.root}.String()
}

func cloneRareForRedaction(r *semNodeRare, present semFieldPresence) *semNodeRare {
	if r == nil {
		return nil
	}
	cloned := *r
	cloned.minVal = 0
	cloned.maxVal = 0
	cloned.inlineSemantics = nil
	cloned.options = nil
	cloned.hasOptions = false
	if present&(semRarePresentMask&^semHasRange) == 0 && cloned.level == 0 && len(cloned.namedActions) == 0 {
		return nil
	}
	return &cloned
}

func redactSemNode(n *semNode) *semNode {
	if n == nil {
		return nil
	}
	var kids []*semNode
	for i, ch := range n.children {
		rc := redactSemNode(ch)
		if rc != ch && kids == nil {
			kids = make([]*semNode, len(n.children))
			copy(kids, n.children[:i])
		}
		if kids != nil {
			kids[i] = rc
		}
	}
	needsSelf := semNodeNeedsRedaction(n)
	if !needsSelf && kids == nil {
		return n
	}
	cp := *n
	if kids != nil {
		cp.children = kids
	}
	if cp.isPrivate() {
		cp.label = ""
		cp.value = ""
		cp.valueText = ""
		cp.description = ""
		cp.placeholder = ""
		cp.flags &^= semFlagLabelDerivedPrivate | semFlagDescDerivedPrivate
		cp.rare = cloneRareForRedaction(n.rare, cp.present)
		cp.present &^= semHasRange
	} else {
		if cp.flags&semFlagLabelDerivedPrivate != 0 {
			cp.label = ""
			cp.flags &^= semFlagLabelDerivedPrivate
		}
		if cp.flags&semFlagDescDerivedPrivate != 0 {
			cp.description = ""
			cp.flags &^= semFlagDescDerivedPrivate
		}
	}
	if cp.role == RoleWebView {
		cp.value = ""
	}
	return &cp
}

func indexSemTreeByID(n *semNode, dst map[string]*semNode) {
	if n == nil {
		return
	}
	if n.id != "" {
		dst[n.id] = n
	}
	for _, ch := range n.children {
		indexSemTreeByID(ch, dst)
	}
}

type semAncCtx struct {
	opacityZero       bool
	semHidden         bool
	excludeDesc       bool
	inLabelScope      bool
	blockedByOverlay  bool
	inMultiselectable bool
	hasPinnedProj     bool
	pinnedDisplaced   bool
	pinnedShiftX      float32
	pinnedShiftY      float32
	pinnedInnerX      float32
	pinnedScale       float32
}

type semEntry struct {
	sem     *semNode
	ax      *platform.AXNode
	semHash uint64
	axHash  uint64
}

type semOut struct {
	anc            semAncCtx
	items          []semEntry
	one            [1]semEntry
	hasAX          bool
	hasActiveDesc  bool
	hasExternalRef bool
	spliced        bool
}

type semExportState struct {
	dirty               bool
	pinnedScrollPending bool
	axEnabled           bool
	cache               map[NodeID]*semOut
	tree                *SemanticTree
	preCommitTree       *SemanticTree
	axRoot              *platform.AXNode
	semHash             uint64
	axHash              uint64
	rev                 uint64
	lastIDRev           uint64
	lastViewW           float32
	lastViewH           float32
	lastSelHash         uint64
	lastSelNodeSig      uint64
	treeNeedsRed        bool
	relationHosts       map[NodeID]struct{}
	anonAXIDByNode      map[NodeID]string
	publishSeq          uint64
}

type semPublishSnapshot struct {
	tree                *SemanticTree
	axRoot              *platform.AXNode
	semHash             uint64
	axHash              uint64
	rev                 uint64
	lastIDRev           uint64
	lastViewW           float32
	lastViewH           float32
	lastSelHash         uint64
	lastSelNodeSig      uint64
	treeNeedsRed        bool
	anonAXIDByNode      map[NodeID]string
	publishSeq          uint64
	dirty               bool
	pinnedScrollPending bool
}

func (s *semExportState) capturePublishSnapshot() semPublishSnapshot {
	return semPublishSnapshot{
		tree:                s.tree,
		axRoot:              s.axRoot,
		semHash:             s.semHash,
		axHash:              s.axHash,
		rev:                 s.rev,
		lastIDRev:           s.lastIDRev,
		lastViewW:           s.lastViewW,
		lastViewH:           s.lastViewH,
		lastSelHash:         s.lastSelHash,
		lastSelNodeSig:      s.lastSelNodeSig,
		treeNeedsRed:        s.treeNeedsRed,
		anonAXIDByNode:      s.anonAXIDByNode,
		publishSeq:          s.publishSeq,
		dirty:               s.dirty,
		pinnedScrollPending: s.pinnedScrollPending,
	}
}

func (s *semExportState) restorePublishSnapshot(snap semPublishSnapshot) {
	exported := s.tree != snap.tree || s.rev != snap.rev || s.semHash != snap.semHash || s.publishSeq != snap.publishSeq
	s.tree = snap.tree
	s.axRoot = snap.axRoot
	s.semHash = snap.semHash
	s.axHash = snap.axHash
	s.rev = snap.rev
	s.lastIDRev = snap.lastIDRev
	s.lastViewW = snap.lastViewW
	s.lastViewH = snap.lastViewH
	s.lastSelHash = snap.lastSelHash
	s.lastSelNodeSig = snap.lastSelNodeSig
	s.treeNeedsRed = snap.treeNeedsRed
	s.anonAXIDByNode = snap.anonAXIDByNode
	s.publishSeq = snap.publishSeq
	s.dirty = s.dirty || snap.dirty || exported
	s.pinnedScrollPending = snap.pinnedScrollPending
}

func (s *semExportState) reset() {
	if s == nil {
		return
	}
	s.dirty = false
	s.pinnedScrollPending = false
	s.axEnabled = false
	clear(s.cache)
	s.cache = nil
	s.tree = nil
	s.preCommitTree = nil
	s.axRoot = nil
	s.semHash = 0
	s.axHash = 0
	s.rev = 0
	s.lastIDRev = 0
	s.lastViewW = 0
	s.lastViewH = 0
	s.lastSelHash = 0
	s.lastSelNodeSig = 0
	s.treeNeedsRed = false
	s.publishSeq = 0
	clear(s.relationHosts)
	s.relationHosts = nil
	s.anonAXIDByNode = nil
}

func (t *treeStore) setRelationHost(id NodeID, has bool) {
	if t == nil || !id.Valid() {
		return
	}
	if has {
		if t.sem.relationHosts == nil {
			t.sem.relationHosts = make(map[NodeID]struct{})
		}
		t.sem.relationHosts[id] = struct{}{}
		return
	}
	delete(t.sem.relationHosts, id)
}

type semPruneReason uint8

const (
	semPruneLocal semPruneReason = iota
	semPruneHidden
)

// advanceOpacityZero computes effective opacity-zero visibility across the three
// node classes: overlay hosts start a fresh layer (false), transparent hosts
// preserve their parent's opacity state (Phase 2 does not write n.opacity), and
// visual nodes combine parent state with n.opacity <= 0.
func advanceOpacityZero(n *RenderNode, parentOpacityZero bool) bool {
	if n == nil || n.isOverlayHost() {
		return false
	}
	if n.isTransparentHost() {
		return parentOpacityZero
	}
	return parentOpacityZero || n.opacity <= 0
}

func nodeSemSpec(n *RenderNode) *semanticsSpec {
	if n == nil || n.cold == nil || n.cold.semantics == nil {
		return nil
	}
	return &n.cold.semantics.spec
}

func nodeSemHidden(n *RenderNode) bool {
	sp := nodeSemSpec(n)
	return sp != nil && sp.hidden
}

func nodeSemDisabled(n *RenderNode) bool {
	sp := nodeSemSpec(n)
	return sp != nil && sp.disabled
}

func nodeSemExcludeDescendants(n *RenderNode) bool {
	sp := nodeSemSpec(n)
	return sp != nil && sp.excludeDescendants
}

func nodeSemPresentationalDescendants(n *RenderNode) bool {
	sp := nodeSemSpec(n)
	return sp != nil && sp.presentationalDescendants
}

func nodeSemPrunesDescendants(n *RenderNode) bool {
	sp := nodeSemSpec(n)
	return sp != nil && (sp.excludeDescendants || sp.presentationalDescendants)
}

func nodeUsesPresentationalCollectText(n *RenderNode) bool {
	sp := nodeSemSpec(n)
	return sp != nil && sp.presentationalDescendants && !sp.excludeDescendants
}

type semExportStage uint8

const (
	semStageNone semExportStage = iota
	semStageSkipRevOnly
	semStageSelectionOnly
	semStageFull
)

type semCacheOp struct {
	out     *semOut
	deleted bool
}

type semExportScratch struct {
	cacheOps      map[NodeID]semCacheOp
	anonSelfDirty map[NodeID]struct{}
	anonSubDirty  map[NodeID]struct{}
	clearedNodes  []*RenderNode
	clearedOvs    []*overlayCold
}

func (s *semExportScratch) reset() {
	if s == nil {
		return
	}
	clear(s.cacheOps)
	clear(s.anonSelfDirty)
	clear(s.anonSubDirty)
	clear(s.clearedNodes)
	s.clearedNodes = s.clearedNodes[:0]
	clear(s.clearedOvs)
	s.clearedOvs = s.clearedOvs[:0]
}

func (s *semExportScratch) recordAnonDirtyNode(t *treeStore, n *RenderNode) {
	if s == nil || t == nil || n == nil || n.flags&flagDead != 0 {
		return
	}
	if n.isOverlayHost() {
		return
	}
	if s.anonSelfDirty == nil {
		s.anonSelfDirty = make(map[NodeID]struct{}, 8)
	}
	s.anonSelfDirty[n.id] = struct{}{}
	for p := n.parentPtr; p != nil; p = p.parentPtr {
		if p.isOverlayHost() {
			return
		}
		if p.dirty&subDirtySemantics != 0 {
			return
		}
		if _, seen := s.anonSubDirty[p.id]; seen {
			return
		}
		if s.anonSubDirty == nil {
			s.anonSubDirty = make(map[NodeID]struct{}, 8)
		}
		s.anonSubDirty[p.id] = struct{}{}
	}
}

type stagedSemExport struct {
	stage              semExportStage
	lastIDRev          uint64
	nextAnon           map[NodeID]string
	nextTree           *SemanticTree
	nextAXRoot         *platform.AXNode
	nextSemH           uint64
	nextAXH            uint64
	nextSelH           uint64
	nextSelNodeSig     uint64
	nextTreeNeedsRed   bool
	nextRev            uint64
	nextViewW          float32
	nextViewH          float32
	nextPinnedSemScale float32
	hasPinnedSemScale  bool
	wantAX             bool
}

func clearPrunedSemanticsDirty(b *semBuilder, n *RenderNode, reason semPruneReason) {
	if b == nil || b.tree == nil || n == nil || n.flags&flagDead != 0 {
		return
	}
	if n.isOverlayHost() {
		if reason == semPruneLocal {
			return
		}
		ov := n.overlayCold()
		if ov != nil && ov.state == overlayActive && n.flags&flagHidden == 0 {
			return
		}
		if ov != nil {
			b.recordClearedOverlay(ov)
		}
		b.recordClearedNode(n)
		b.deleteCache(n.id)
		for _, ch := range n.children {
			clearPrunedSemanticsDirty(b, ch, reason)
		}
		return
	}
	if !b.nodeSelfDirty(n) && !b.nodeSubDirty(n) && b.lookupCache(n.id) == nil && (reason != semPruneHidden || len(b.tree.overlayHostIDs) == 0) {
		return
	}
	b.recordClearedNode(n)
	b.deleteCache(n.id)
	for _, ch := range n.children {
		clearPrunedSemanticsDirty(b, ch, reason)
	}
}

func resolveActiveDescendantIDWith(t *treeStore, refs map[*Ref]NodeID, ids *idIndex, anon map[NodeID]string, ref *Ref) string {
	if t == nil || ref == nil || len(refs) == 0 || ids == nil {
		return ""
	}
	targetID := refs[ref]
	if !targetID.Valid() {
		return ""
	}
	target := t.arena.resolve(targetID)
	if target == nil || target.flags&flagDead != 0 {
		return ""
	}
	if id := ids.semIDByNode[target.id]; id != "" {
		return id
	}
	return anon[target.id]
}

func effectiveAXID(sn *semNode, anonMap map[NodeID]string) string {
	if sn == nil {
		return ""
	}
	if sn.id != "" {
		return sn.id
	}
	if len(anonMap) == 0 || !sn.nodeID.Valid() {
		return ""
	}
	return anonMap[sn.nodeID]
}

func overlaySemAncCtx(t *treeStore, ovNode *RenderNode) semAncCtx {
	return semAncCtx{
		blockedByOverlay: nodeBlockedByOverlay(t, ovNode),
	}
}

func semanticLabelBoundary(n *RenderNode) bool {
	role := exportSemanticRole(n)
	switch role {
	case RoleDocument, RoleArticle, RoleParagraph, RoleBlockquote, RoleListItem, RoleCode, RoleStatus, RoleAlert, RoleList, RoleTooltip:
		return true
	default:
	}
	if n.cold == nil || n.cold.semantics == nil {
		return false
	}
	sp := &n.cold.semantics.spec
	return sp.live != LiveUnset
}

func nodeShouldSkipCollectText(c, root *RenderNode, inPresentational bool) bool {
	if c == nil || c.flags&flagDead != 0 || c.isOverlayHost() || c.kind == kindTextLink {
		return true
	}
	if c == root {
		return false
	}
	if c.flags&(flagHidden|flagRedacted) != 0 || nodeSemHidden(c) {
		return true
	}
	if !c.isTransparentHost() && c.opacity <= 0 {
		return true
	}
	if c.kind == kindText && c.cold != nil && c.cold.text != nil && c.cold.text.redacted {
		return true
	}
	if inPresentational {
		return false
	}
	return semanticLabelBoundary(c)
}

func textNodeSemanticText(c *RenderNode) (text string, hasExplicit bool, isRedacted bool) {
	if c.flags&flagRedacted != 0 {
		return "", false, true
	}
	if c.cold != nil && c.cold.text != nil && c.cold.text.redacted {
		return "", false, true
	}
	if c.cold != nil && c.cold.semantics != nil && c.cold.semantics.spec.setMask&semSetLabel != 0 {
		return c.cold.semantics.spec.label, true, false
	}
	if c.cold != nil && c.cold.text != nil {
		if c.cold.text.rich != nil {
			return c.cold.text.rich.semLabel, false, false
		}
		return c.cold.text.content, false, false
	}
	return "", false, false
}

// collectText joins visible descendant text for label-bearing control roles
// and PresentationalDescendants hosts, skipping overlay hosts,
// hidden/zero-opacity/semHidden/redacted subtrees, independent document/live
// boundaries (unless inside PresentationalDescendants), and children of
// excludeDescendants.
func collectText(root *RenderNode) (label string, private bool) {
	var first string
	var parts []string
	var walk func(c *RenderNode, inPresentational bool)
	walk = func(c *RenderNode, inPresentational bool) {
		if nodeShouldSkipCollectText(c, root, inPresentational) {
			return
		}
		if c.kind == kindText {
			txt, hasExplicit, isRedacted := textNodeSemanticText(c)
			if !isRedacted && (hasExplicit || txt != "") {
				private = private || (c.flags&flagPrivate != 0)
			}
			if !isRedacted && txt != "" {
				switch {
				case parts != nil:
					parts = append(parts, txt)
				case first == "":
					first = txt
				default:
					parts = []string{first, txt}
				}
			}
		}
		if nodeSemExcludeDescendants(c) {
			return
		}
		childPresentational := inPresentational || nodeSemPresentationalDescendants(c)
		for _, ch := range c.children {
			walk(ch, childPresentational)
		}
	}
	walk(root, false)
	if parts != nil {
		return strings.Join(parts, " "), private
	}
	return first, private
}

func nodeHasSignificantSemantics(n *RenderNode) bool {
	return specHasSignificantSemantics(nodeSemSpec(n))
}

func nodeShouldExportToSem(n *RenderNode, semID string, role SemanticRole, anc semAncCtx) bool {
	if n.kind == kindText {
		if !anc.inLabelScope {
			return true
		}
		return semID != "" ||
			declaredSemanticRole(n) != RoleNone ||
			nodeHasSignificantSemantics(n) ||
			n.flags&flagFocusable != 0 ||
			hasActivateHandler(n) ||
			nodeHasContextMenuHandler(n)
	}
	return role != RoleNone ||
		semID != "" ||
		nodeHasSignificantSemantics(n) ||
		n.flags&flagFocusable != 0 ||
		hasActivateHandler(n) ||
		nodeHasContextMenuHandler(n)
}

func advanceSemAncCtx(tree *treeStore, n *RenderNode, anc semAncCtx, exportSelf bool, expRole SemanticRole) semAncCtx {
	childAnc := semAncCtx{
		opacityZero:       advanceOpacityZero(n, anc.opacityZero),
		semHidden:         anc.semHidden || nodeSemHidden(n),
		excludeDesc:       false,
		inLabelScope:      anc.inLabelScope,
		blockedByOverlay:  anc.blockedByOverlay,
		inMultiselectable: anc.inMultiselectable,
		hasPinnedProj:     anc.hasPinnedProj,
		pinnedDisplaced:   anc.pinnedDisplaced,
		pinnedShiftX:      anc.pinnedShiftX,
		pinnedShiftY:      anc.pinnedShiftY,
		pinnedInnerX:      anc.pinnedInnerX,
		pinnedScale:       anc.pinnedScale,
	}
	if val, ok := nodeMultiselectableEffect(n, expRole); ok {
		childAnc.inMultiselectable = val
	}
	if anc.hasPinnedProj && n.flags&flagScrollable != 0 {
		if sc := n.scrollCold(); sc != nil {
			var scale float32 = 1
			if tree != nil {
				scale = normalizeScale(tree.presentedScale)
			}
			sh := sc.presentedScrollShift(scale)
			childAnc.pinnedInnerX = normFiniteZero(childAnc.pinnedInnerX - sh.X)
			childAnc.pinnedShiftY = normFiniteZero(childAnc.pinnedShiftY - sh.Y)
		}
	}
	if exportSelf {
		effRole := expRole
		if effRole == RoleNone {
			effRole = RoleGroup
		}
		if isLabelTextControlRole(effRole) {
			childAnc.inLabelScope = true
		} else if semanticLabelBoundary(n) {
			childAnc.inLabelScope = false
		}
	}
	return childAnc
}

// canExportSemNodeWithIDs checks whether n will be exported by exportNode using
// the exact same layer-boundary, visibility, label-scope, and strict-ancestor
// ExcludeDescendants/PresentationalDescendants rules (allowing n itself to set
// ExcludeDescendants(true) or PresentationalDescendants(true)).
func canExportSemNodeWithIDs(t *treeStore, ids *idIndex, n *RenderNode) bool {
	if t == nil || ids == nil || n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return false
	}
	if ids.pathByID[n.id] == "" {
		return false
	}
	var chainBuf [16]*RenderNode
	chain := chainBuf[:0]
	var anc semAncCtx
	reachedLayerTop := false
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur.flags&flagDead != 0 {
			return false
		}
		if cur.isOverlayHost() {
			if _, ok := isActiveVisibleOverlayHost(cur); !ok || !slices.Contains(t.overlays, cur.id) {
				return false
			}
			anc = overlaySemAncCtx(t, cur)
			reachedLayerTop = true
			break
		}
		chain = append(chain, cur)
	}
	if !reachedLayerTop {
		if len(chain) == 0 || chain[len(chain)-1] != t.rootNode() {
			return false
		}
		anc = semAncCtx{blockedByOverlay: activeModalNode(t) != nil}
	}
	for i, node := range slices.Backward(chain) {
		if node.flags&(flagDead|flagHidden) != 0 {
			return false
		}
		if advanceOpacityZero(node, anc.opacityZero) || anc.semHidden || nodeSemHidden(node) {
			return false
		}
		semID := ids.semIDByNode[node.id]
		expRole := exportSemanticRole(node)
		exportSelf := nodeShouldExportToSem(node, semID, expRole, anc)
		if i == 0 {
			return exportSelf
		}
		if nodeSemPrunesDescendants(node) {
			return false
		}
		anc = advanceSemAncCtx(t, node, anc, exportSelf, expRole)
	}
	return false
}

func nodeIsSemRedacted(n *RenderNode) bool {
	if n == nil {
		return false
	}
	if n.flags&flagRedacted != 0 {
		return true
	}
	if n.cold == nil {
		return false
	}
	if n.kind == kindText && n.cold.text != nil {
		return n.cold.text.redacted
	}
	if n.kind == kindEditableText && n.cold.editable != nil {
		return n.cold.editable.redacted
	}
	return false
}

type anonRelationTarget struct {
	id   NodeID
	path string
}

func appendAnonTarget(t *treeStore, target *RenderNode, seen *map[NodeID]struct{}, dst *[]anonRelationTarget) {
	appendAnonTargetWith(t, &t.ids, target, seen, dst)
}

func appendAnonTargetWith(t *treeStore, ids *idIndex, target *RenderNode, seen *map[NodeID]struct{}, dst *[]anonRelationTarget) {
	if !canExportSemNodeWithIDs(t, ids, target) {
		return
	}
	if ids.semIDByNode[target.id] != "" {
		return
	}
	path := ids.pathByID[target.id]
	if *seen == nil {
		*seen = make(map[NodeID]struct{})
	}
	if _, dup := (*seen)[target.id]; dup {
		return
	}
	(*seen)[target.id] = struct{}{}
	*dst = append(*dst, anonRelationTarget{id: target.id, path: path})
}

func hasResolvableRelations(t *treeStore, refs map[*Ref]NodeID, ids *idIndex) bool {
	return len(t.sem.relationHosts) > 0 && len(refs) > 0 && ids != nil
}

func collectAnonActiveDescTargetsWith(t *treeStore, refs map[*Ref]NodeID, ids *idIndex) []anonRelationTarget {
	if !hasResolvableRelations(t, refs, ids) {
		return nil
	}
	var targets []anonRelationTarget
	var seen map[NodeID]struct{}
	for hostID := range t.sem.relationHosts {
		host := t.arena.resolve(hostID)
		if !canExportSemNodeWithIDs(t, ids, host) || host.cold == nil || host.cold.semantics == nil {
			continue
		}
		ref := host.cold.semantics.spec.activeDescendant
		if ref == nil {
			continue
		}
		target := t.arena.resolve(refs[ref])
		appendAnonTargetWith(t, ids, target, &seen, &targets)
	}
	return targets
}

func collectAnonFromRefListWith(t *treeStore, refs map[*Ref]NodeID, ids *idIndex, hostID NodeID, list *semRefList, pass1 map[NodeID]string, seen *map[NodeID]struct{}, dst *[]anonRelationTarget) {
	n := list.len()
	for i := range n {
		ref := list.at(i)
		target := t.arena.resolve(refs[ref])
		if target == nil || target.id == hostID {
			continue
		}
		if _, reused := pass1[target.id]; reused {
			continue
		}
		appendAnonTargetWith(t, ids, target, seen, dst)
	}
}

func collectAnonRelationOnlyTargetsWith(t *treeStore, refs map[*Ref]NodeID, ids *idIndex, pass1 map[NodeID]string) []anonRelationTarget {
	if !hasResolvableRelations(t, refs, ids) {
		return nil
	}
	var targets []anonRelationTarget
	var seen map[NodeID]struct{}
	for hostID := range t.sem.relationHosts {
		host := t.arena.resolve(hostID)
		if !canExportSemNodeWithIDs(t, ids, host) || nodeIsSemRedacted(host) || host.cold == nil || host.cold.semantics == nil {
			continue
		}
		sp := &host.cold.semantics.spec
		collectAnonFromRefListWith(t, refs, ids, hostID, &sp.labelledBy, pass1, &seen, &targets)
		collectAnonFromRefListWith(t, refs, ids, hostID, &sp.describedBy, pass1, &seen, &targets)
	}
	return targets
}

func assignAnonAliases(t *treeStore, targets []anonRelationTarget, prefix string, taken map[string]struct{}, nextAnon map[NodeID]string) {
	assignAnonAliasesWith(&t.ids, targets, prefix, taken, nextAnon)
}

func assignAnonAliasesWith(ids *idIndex, targets []anonRelationTarget, prefix string, taken map[string]struct{}, nextAnon map[NodeID]string) {
	slices.SortFunc(targets, func(a, b anonRelationTarget) int {
		if c := strings.Compare(a.path, b.path); c != 0 {
			return c
		}
		return cmp.Compare(a.id, b.id)
	})
	reservedBase := make(map[string]struct{}, len(targets))
	for _, tg := range targets {
		reservedBase[prefix+tg.path] = struct{}{}
	}
	for _, tg := range targets {
		base := prefix + tg.path
		_, inExplicit := ids.semNodeByID[base]
		_, inTaken := taken[base]
		if !inExplicit && !inTaken {
			taken[base] = struct{}{}
			nextAnon[tg.id] = base
			continue
		}
		for n := 2; ; n++ {
			cand := base + "#" + strconv.Itoa(n)
			if _, ok := ids.semNodeByID[cand]; ok {
				continue
			}
			if _, ok := taken[cand]; ok {
				continue
			}
			if _, ok := reservedBase[cand]; ok {
				continue
			}
			taken[cand] = struct{}{}
			nextAnon[tg.id] = cand
			break
		}
	}
}

func computeAnonRelationAliasMap(t *treeStore) map[NodeID]string {
	if t == nil {
		return nil
	}
	return computeAnonRelationAliasMapWith(t, t.refs, &t.ids)
}

func computeAnonRelationAliasMapWith(t *treeStore, refs map[*Ref]NodeID, ids *idIndex) map[NodeID]string {
	adTargets := collectAnonActiveDescTargetsWith(t, refs, ids)
	var taken map[string]struct{}
	var nextAnon map[NodeID]string
	if len(adTargets) > 0 {
		taken = make(map[string]struct{}, len(adTargets))
		nextAnon = make(map[NodeID]string, len(adTargets))
		assignAnonAliasesWith(ids, adTargets, anonActiveDescPrefix, taken, nextAnon)
	}
	relTargets := collectAnonRelationOnlyTargetsWith(t, refs, ids, nextAnon)
	if len(relTargets) > 0 {
		if taken == nil {
			taken = make(map[string]struct{}, len(relTargets))
			nextAnon = make(map[NodeID]string, len(relTargets))
		}
		assignAnonAliasesWith(ids, relTargets, anonRelationPrefix, taken, nextAnon)
	}
	return nextAnon
}

type resolvedRelTarget struct {
	axID    string
	text    string
	private bool
}

func extractDirectRelationText(n *RenderNode) (string, bool) {
	if n == nil || n.flags&flagDead != 0 || nodeIsSemRedacted(n) {
		return "", false
	}
	if n.cold != nil && n.cold.semantics != nil && n.cold.semantics.spec.setMask&semSetLabel != 0 {
		lbl := n.cold.semantics.spec.label
		return lbl, lbl != "" && n.flags&flagPrivate != 0
	}
	if n.kind == kindText {
		txt, _, isRedacted := textNodeSemanticText(n)
		if !isRedacted && txt != "" {
			return txt, n.flags&flagPrivate != 0
		}
		return "", false
	}
	if n.kind == kindTextLink {
		if n.cold != nil && n.cold.textLink != nil && n.cold.textLink.label != "" {
			return n.cold.textLink.label, n.flags&flagPrivate != 0
		}
		return "", false
	}
	lbl, fromPriv := collectText(n)
	if lbl == "" {
		return "", false
	}
	return lbl, fromPriv || n.flags&flagPrivate != 0
}

func resolveRefListTargets(t *treeStore, hostID NodeID, list *semRefList, anonMap map[NodeID]string, dst *map[NodeID]resolvedRelTarget) {
	resolveRefListTargetsWith(t, t.refs, &t.ids, hostID, list, anonMap, dst)
}

func resolveRefListTargetsWith(t *treeStore, refs map[*Ref]NodeID, ids *idIndex, hostID NodeID, list *semRefList, anonMap map[NodeID]string, dst *map[NodeID]resolvedRelTarget) {
	n := list.len()
	for i := range n {
		targetID := refs[list.at(i)]
		if !targetID.Valid() || targetID == hostID {
			continue
		}
		if _, cached := (*dst)[targetID]; cached {
			continue
		}
		target := t.arena.resolve(targetID)
		if !canExportSemNodeWithIDs(t, ids, target) {
			continue
		}
		axID := ids.semIDByNode[targetID]
		if axID == "" {
			axID = anonMap[targetID]
		}
		if axID == "" {
			continue
		}
		txt, priv := extractDirectRelationText(target)
		if *dst == nil {
			*dst = make(map[NodeID]resolvedRelTarget)
		}
		(*dst)[targetID] = resolvedRelTarget{axID: axID, text: txt, private: priv}
	}
}

func resolveRelationTargetsWith(t *treeStore, refs map[*Ref]NodeID, ids *idIndex, anonMap map[NodeID]string) map[NodeID]resolvedRelTarget {
	if !hasResolvableRelations(t, refs, ids) {
		return nil
	}
	var targets map[NodeID]resolvedRelTarget
	for hostID := range t.sem.relationHosts {
		host := t.arena.resolve(hostID)
		if !canExportSemNodeWithIDs(t, ids, host) || nodeIsSemRedacted(host) || host.cold == nil || host.cold.semantics == nil {
			continue
		}
		sp := &host.cold.semantics.spec
		if !specHasExternalRelationRefs(sp) {
			continue
		}
		resolveRefListTargetsWith(t, refs, ids, hostID, &sp.labelledBy, anonMap, &targets)
		resolveRefListTargetsWith(t, refs, ids, hostID, &sp.describedBy, anonMap, &targets)
	}
	return targets
}

type resolvedHostRel struct {
	labelBuf         [4]string
	descBuf          [4]string
	labelledByIDs    []string
	describedByIDs   []string
	derivedLabel     string
	derivedDesc      string
	derivedLabelPriv bool
	derivedDescPriv  bool
}

func evalRefListWith(refs map[*Ref]NodeID, hostID NodeID, list *semRefList, relTargets map[NodeID]resolvedRelTarget, buf []string) ([]string, string, bool) {
	ids := buf[:0]
	var first string
	hasText := false
	var sb strings.Builder
	useBuilder := false
	priv := false
	n := list.len()
	for i := range n {
		targetID := refs[list.at(i)]
		if !targetID.Valid() || targetID == hostID {
			continue
		}
		rt, ok := relTargets[targetID]
		if !ok || slices.Contains(ids, rt.axID) {
			continue
		}
		ids = append(ids, rt.axID)
		if rt.text == "" {
			continue
		}
		if !hasText {
			first = rt.text
			hasText = true
			priv = rt.private
			continue
		}
		if !useBuilder {
			sb.Grow(len(first) + 1 + len(rt.text))
			sb.WriteString(first)
			useBuilder = true
		}
		sb.WriteByte(' ')
		sb.WriteString(rt.text)
		if rt.private {
			priv = true
		}
	}
	if useBuilder {
		return ids, sb.String(), priv
	}
	return ids, first, priv
}

func evalHostRelations(t *treeStore, host *RenderNode, spec *semanticsSpec, relTargets map[NodeID]resolvedRelTarget, out *resolvedHostRel) {
	if t == nil {
		return
	}
	evalHostRelationsWith(t.refs, host, spec, relTargets, out)
}

func evalHostRelationsWith(refs map[*Ref]NodeID, host *RenderNode, spec *semanticsSpec, relTargets map[NodeID]resolvedRelTarget, out *resolvedHostRel) {
	if host == nil {
		return
	}
	if nodeIsSemRedacted(host) {
		return
	}
	if spec == nil {
		return
	}
	if len(relTargets) == 0 {
		return
	}
	if !spec.labelledBy.empty() {
		out.labelledByIDs, out.derivedLabel, out.derivedLabelPriv =
			evalRefListWith(refs, host.id, &spec.labelledBy, relTargets, out.labelBuf[:0])
	}
	if !spec.describedBy.empty() {
		out.describedByIDs, out.derivedDesc, out.derivedDescPriv =
			evalRefListWith(refs, host.id, &spec.describedBy, relTargets, out.descBuf[:0])
	}
}

func markAnonAXIDDiffDirty(scratch *semExportScratch, t *treeStore, prevAnon, nextAnon map[NodeID]string) {
	for nid, nextID := range nextAnon {
		if prevID, ok := prevAnon[nid]; !ok || prevID != nextID {
			if n := t.arena.resolve(nid); n != nil {
				scratch.recordAnonDirtyNode(t, n)
			}
		}
	}
	for nid := range prevAnon {
		if _, still := nextAnon[nid]; !still {
			if n := t.arena.resolve(nid); n != nil {
				scratch.recordAnonDirtyNode(t, n)
			}
		}
	}
}

type semBuilder struct {
	tree           *treeStore
	ids            *idIndex
	refs           map[*Ref]NodeID
	idScratch      *idIndexScratch
	scratch        *semExportScratch
	wantAX         bool
	force          bool
	anonAXIDByNode map[NodeID]string
	relTargets     map[NodeID]resolvedRelTarget
	buf            []byte
}

func (b *semBuilder) lookupCache(id NodeID) *semOut {
	if b.scratch != nil && len(b.scratch.cacheOps) > 0 {
		if op, ok := b.scratch.cacheOps[id]; ok {
			if op.deleted {
				return nil
			}
			return op.out
		}
	}
	return b.tree.sem.cache[id]
}

func (b *semBuilder) putCache(id NodeID, out *semOut) {
	if b.scratch.cacheOps == nil {
		b.scratch.cacheOps = make(map[NodeID]semCacheOp, 16)
	}
	b.scratch.cacheOps[id] = semCacheOp{out: out}
}

func (b *semBuilder) deleteCache(id NodeID) {
	if b.scratch.cacheOps == nil {
		b.scratch.cacheOps = make(map[NodeID]semCacheOp, 8)
	}
	b.scratch.cacheOps[id] = semCacheOp{deleted: true}
}

func (b *semBuilder) nodeSelfDirty(n *RenderNode) bool {
	if n.dirty&dirtySemantics != 0 || b.idScratch.hasNodeSelfDirty(n.id) {
		return true
	}
	if b.scratch != nil && len(b.scratch.anonSelfDirty) > 0 {
		_, ok := b.scratch.anonSelfDirty[n.id]
		return ok
	}
	return false
}

func (b *semBuilder) nodeSubDirty(n *RenderNode) bool {
	if n.dirty&subDirtySemantics != 0 || b.idScratch.hasNodeSubDirty(n.id) {
		return true
	}
	if b.scratch != nil && len(b.scratch.anonSubDirty) > 0 {
		_, ok := b.scratch.anonSubDirty[n.id]
		return ok
	}
	return false
}

func (b *semBuilder) recordClearedNode(n *RenderNode) {
	if n != nil {
		b.scratch.clearedNodes = append(b.scratch.clearedNodes, n)
	}
}

func (b *semBuilder) recordClearedOverlay(ov *overlayCold) {
	if ov != nil {
		b.scratch.clearedOvs = append(b.scratch.clearedOvs, ov)
	}
}

func (b *semBuilder) exportOverlayLayer(ovNode *RenderNode, dst *[]semEntry) {
	if ovNode == nil || ovNode.flags&flagDead != 0 {
		return
	}
	ov := ovNode.overlayCold()
	if ov == nil || ov.state != overlayActive || ovNode.flags&flagHidden != 0 {
		clearPrunedSemanticsDirty(b, ovNode, semPruneHidden)
		return
	}
	anc := overlaySemAncCtx(b.tree, ovNode)
	for _, ch := range ovNode.children {
		out := b.exportNode(ch, anc)
		if out != nil && len(out.items) > 0 {
			*dst = append(*dst, out.items...)
		}
	}
	b.recordClearedOverlay(ov)
	b.recordClearedNode(ovNode)
}

func (b *semBuilder) exportNode(n *RenderNode, anc semAncCtx) *semOut {
	if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return nil
	}
	if n.flags&flagHidden != 0 {
		clearPrunedSemanticsDirty(b, n, semPruneHidden)
		return nil
	}
	effOpacityZero := advanceOpacityZero(n, anc.opacityZero)
	effSemHidden := anc.semHidden || nodeSemHidden(n)
	if effOpacityZero || effSemHidden || anc.excludeDesc {
		clearPrunedSemanticsDirty(b, n, semPruneLocal)
		return nil
	}

	cached := b.lookupCache(n.id)
	if !b.force &&
		!b.nodeSelfDirty(n) &&
		!b.nodeSubDirty(n) &&
		cached != nil &&
		cached.anc == anc &&
		(!b.wantAX || cached.hasAX) &&
		!cached.hasActiveDesc &&
		!cached.hasExternalRef {
		return cached
	}

	semID := b.ids.semIDByNode[n.id]
	expRole := exportSemanticRole(n)
	exportSelf := nodeShouldExportToSem(n, semID, expRole, anc)
	pruneDesc := nodeSemPrunesDescendants(n)

	childAnc := advanceSemAncCtx(b.tree, n, anc, exportSelf, expRole)

	var childEntries []semEntry
	anyChildActiveDesc := false
	anyChildExternalRef := false
	if pruneDesc {
		for _, ch := range n.children {
			clearPrunedSemanticsDirty(b, ch, semPruneLocal)
		}
	} else if n.kind == kindPinnedRow {
		b.exportPinnedRowChildren(n, anc, childAnc, &childEntries, &anyChildActiveDesc, &anyChildExternalRef)
	} else {
		for _, ch := range n.children {
			co := b.exportNode(ch, childAnc)
			if co == nil {
				continue
			}
			if co.hasActiveDesc {
				anyChildActiveDesc = true
			}
			if co.hasExternalRef {
				anyChildExternalRef = true
			}
			if len(co.items) > 0 {
				childEntries = append(childEntries, co.items...)
			}
		}
	}

	var out *semOut
	if !exportSelf {
		out = b.buildSplicedOut(anc, childEntries, anyChildActiveDesc, anyChildExternalRef)
	} else {
		out = b.buildExportedOut(n, semID, expRole, anc, cached, childEntries, anyChildActiveDesc, anyChildExternalRef)
	}

	b.putCache(n.id, out)
	b.recordClearedNode(n)
	return out
}

func (b *semBuilder) buildSplicedOut(anc semAncCtx, childEntries []semEntry, hasActiveDesc, hasExternalRef bool) *semOut {
	out := &semOut{
		anc:            anc,
		hasAX:          b.wantAX,
		hasActiveDesc:  hasActiveDesc,
		hasExternalRef: hasExternalRef,
		spliced:        true,
	}
	switch len(childEntries) {
	case 0:
	case 1:
		out.one[0] = childEntries[0]
		out.items = out.one[:]
	default:
		out.items = childEntries
	}
	return out
}

func (b *semBuilder) exportPinnedRowChildren(
	n *RenderNode,
	anc, childAnc semAncCtx,
	childEntries *[]semEntry,
	anyChildActiveDesc, anyChildExternalRef *bool,
) {
	rowShiftX, rowShiftY := pinnedRowWindowShift(b.tree, n, anc)
	scale := normalizeScale(b.tree.presentedScale)
	m := computePinnedRowMetrics(b.tree, n, scale)
	var selfShift Point
	if !anc.hasPinnedProj && n.flags&flagScrollable != 0 {
		if sc := n.scrollCold(); sc != nil {
			selfShift = sc.presentedScrollShift(scale)
		}
	}
	for idx, ch := range n.children {
		itemAnc := childAnc
		if !anc.hasPinnedProj {
			itemAnc.hasPinnedProj = true
			itemAnc.pinnedDisplaced = false
			itemAnc.pinnedShiftX = rowShiftX
			itemAnc.pinnedShiftY = normFiniteZero(rowShiftY - selfShift.Y)
			itemAnc.pinnedInnerX = normFiniteZero(-selfShift.X)
			itemAnc.pinnedScale = scale
		}
		if m.active {
			if zone := pinnedChildZoneAt(m.geom, idx); zone != pinnedZoneCenter && m.zoneNextXF(zone) != m.baseXFX {
				itemAnc.hasPinnedProj = true
				itemAnc.pinnedDisplaced = true
				itemAnc.pinnedShiftX = normFiniteZero(m.zoneNextXF(zone))
				itemAnc.pinnedShiftY = rowShiftY
				itemAnc.pinnedInnerX = 0
				itemAnc.pinnedScale = scale
			}
		}
		co := b.exportNode(ch, itemAnc)
		if co == nil {
			continue
		}
		if co.hasActiveDesc {
			*anyChildActiveDesc = true
		}
		if co.hasExternalRef {
			*anyChildExternalRef = true
		}
		if len(co.items) > 0 {
			*childEntries = append(*childEntries, co.items...)
		}
	}
}

func (b *semBuilder) buildExportedOut(
	n *RenderNode,
	semID string,
	expRole SemanticRole,
	anc semAncCtx,
	cached *semOut,
	childEntries []semEntry,
	anyChildActiveDesc bool,
	anyChildExternalRef bool,
) *semOut {
	var spec *semanticsSpec
	if n.cold != nil && n.cold.semantics != nil {
		spec = &n.cold.semantics.spec
	}
	selfHasActiveDesc := spec != nil && spec.activeDescendant != nil
	hasActiveDesc := selfHasActiveDesc || anyChildActiveDesc
	selfHasExternalRef := specHasExternalRelationRefs(spec)
	hasExternalRef := selfHasExternalRef || anyChildExternalRef

	activeDescID := ""
	if selfHasActiveDesc {
		activeDescID = resolveActiveDescendantIDWith(b.tree, b.refs, b.ids, b.anonAXIDByNode, spec.activeDescendant)
	}

	hostRedacted := nodeIsSemRedacted(n)
	hasExplicitLabel := spec != nil && spec.setMask&semSetLabel != 0
	hasExplicitDesc := spec != nil && spec.setMask&semSetDescription != 0
	var rel resolvedHostRel
	evalHostRelationsWith(b.refs, n, spec, b.relTargets, &rel)
	projBounds := semNodeProjectedBounds(b.tree, n, anc)

	canReuseCached := !b.force &&
		!b.nodeSelfDirty(n) &&
		(!b.nodeSubDirty(n) || !nodeUsesCollectText(n, expRole)) &&
		cached != nil &&
		!cached.spliced &&
		cached.anc == anc &&
		len(cached.items) == 1 &&
		rectBitsEqual(cached.items[0].sem.bounds, projBounds) &&
		cached.items[0].sem.id == semID &&
		(!b.wantAX || (cached.hasAX && cached.items[0].ax != nil && cached.items[0].ax.ID == effectiveAXID(cached.items[0].sem, b.anonAXIDByNode))) &&
		cached.items[0].sem.activeDescendantID == activeDescID &&
		semNodeRelationsMatch(cached.items[0].sem, hostRedacted, hasExplicitLabel, hasExplicitDesc, &rel) &&
		semChildrenMatch(cached.items[0].sem.children, cached.items[0].ax, childEntries, b.wantAX)
	if canReuseCached {
		out := &semOut{
			anc:            anc,
			hasAX:          cached.hasAX,
			hasActiveDesc:  hasActiveDesc,
			hasExternalRef: hasExternalRef,
		}
		out.one[0] = cached.items[0]
		out.items = out.one[:]
		return out
	}

	sn := buildSemNode(b.tree, n, semID, expRole, anc, projBounds, activeDescID, &rel, childEntries)
	semH := b.computeSemHash(sn, childEntries)
	axH := b.computeAXHash(sn, childEntries)
	var ax *platform.AXNode
	if b.wantAX {
		ax = buildAXNodeFromSem(sn, b.anonAXIDByNode, childEntries)
	}
	out := &semOut{
		anc:            anc,
		hasAX:          b.wantAX,
		hasActiveDesc:  hasActiveDesc,
		hasExternalRef: hasExternalRef,
	}
	out.one[0] = semEntry{
		sem:     sn,
		ax:      ax,
		semHash: semH,
		axHash:  axH,
	}
	out.items = out.one[:]
	return out
}

func nodeUsesCollectText(n *RenderNode, expRole SemanticRole) bool {
	if n == nil || n.kind == kindText || n.kind == kindTextLink {
		return false
	}
	if n.cold != nil && n.cold.semantics != nil && n.cold.semantics.spec.setMask&semSetLabel != 0 {
		return false
	}
	role := expRole
	if role == RoleNone {
		role = RoleGroup
	}
	return isLabelTextControlRole(role) || nodeUsesPresentationalCollectText(n)
}

func semChildrenMatch(oldSem []*semNode, oldAX *platform.AXNode, next []semEntry, wantAX bool) bool {
	if len(oldSem) != len(next) {
		return false
	}
	if wantAX {
		if oldAX == nil || len(oldAX.Children) != len(next) {
			return false
		}
	}
	for i, e := range next {
		if oldSem[i] != e.sem {
			return false
		}
		if wantAX && oldAX.Children[i] != e.ax {
			return false
		}
	}
	return true
}

func buildSemNode(t *treeStore, n *RenderNode, semID string, expRole SemanticRole, anc semAncCtx, projBounds Rect, activeDescID string, rel *resolvedHostRel, childEntries []semEntry) *semNode {
	role := expRole
	if role == RoleNone {
		role = RoleGroup
	}
	var spec *semanticsSpec
	if n.cold != nil && n.cold.semantics != nil {
		spec = &n.cold.semantics.spec
	}

	sn := &semNode{
		nodeID:             n.id,
		id:                 semID,
		role:               role,
		bounds:             projBounds,
		activeDescendantID: activeDescID,
		actionMask:         computeNodeSemanticActionsWithCtx(t, n, role, anc.inMultiselectable),
		agentMeta:          packSemAgentMeta(n, spec, anc),
	}
	applySemNodeBaseFlags(sn, n, spec)
	applySemNodeNamedActions(sn, n, anc)
	applySemNodeTextAndProps(sn, n, spec, role, rel)
	applySemNodeRedactionAndSecure(sn, n)

	if len(childEntries) > 0 {
		kids := make([]*semNode, len(childEntries))
		for i, e := range childEntries {
			kids[i] = e.sem
		}
		sn.children = kids
	}
	return sn
}

func applySemNodeBaseFlags(sn *semNode, n *RenderNode, spec *semanticsSpec) {
	if n.flags&flagDisabled != 0 || (spec != nil && spec.disabled) {
		sn.flags |= semFlagDisabled
	}
	if n.flags&flagHasFocus != 0 {
		sn.flags |= semFlagFocused
	}
	if n.flags&flagPrivate != 0 {
		sn.flags |= semFlagPrivate
	}
	if nodeReadOnly(n) {
		sn.flags |= semFlagReadOnly
	}
	if ec := editableColdOf(n); ec != nil && ec.state != nil {
		sn.flags |= semFlagEditable
	}
	if editableDeclaredSecure(n) {
		sn.flags |= semFlagSecure
	}
	if spec == nil {
		return
	}
	if spec.required {
		sn.flags |= semFlagRequired
	}
	if spec.invalid {
		sn.flags |= semFlagInvalid
	}
	if spec.selected {
		sn.flags |= semFlagSelected
	}
	if spec.modal {
		sn.flags |= semFlagModal
	}
	if spec.busy {
		sn.flags |= semFlagBusy
	}
	if spec.multiselectable {
		sn.flags |= semFlagMultiselectable
	}
	if spec.liveAtomic {
		sn.flags |= semFlagLiveAtomic
	}
	if spec.hasExpanded {
		sn.present |= semHasExpanded
		if spec.expanded {
			sn.flags |= semFlagExpandedVal
		}
	}
	if spec.editable {
		sn.flags |= semFlagEditable
	}
	if spec.highlightableSuggestion {
		sn.flags |= semFlagHighlightableSuggestion
	}
	if spec.gridView {
		sn.flags |= semFlagGridView
	}
}

func appendValidNamedActionMetas(dst []*actionMeta, handlers []ActionHandler) []*actionMeta {
	for _, h := range handlers {
		if !h.valid() {
			continue
		}
		if !slices.Contains(dst, h.meta) {
			dst = append(dst, h.meta)
		}
	}
	return dst
}

func applySemNodeNamedActions(sn *semNode, n *RenderNode, anc semAncCtx) {
	if anc.blockedByOverlay || n.flags&flagDisabled != 0 || nodeSemDisabled(n) || n.cold == nil || n.cold.interact == nil {
		return
	}
	ic := n.cold.interact
	if len(ic.actionHandlers) == 0 && len(ic.wrapActionHandlers) == 0 {
		return
	}
	var metas []*actionMeta
	metas = appendValidNamedActionMetas(metas, ic.actionHandlers)
	metas = appendValidNamedActionMetas(metas, ic.wrapActionHandlers)
	if len(metas) == 0 {
		return
	}
	if len(metas) > 1 {
		slices.SortStableFunc(metas, func(a, b *actionMeta) int {
			return strings.Compare(a.name, b.name)
		})
	}
	sn.ensureRare().namedActions = metas
}

func applySemNodeRelations(sn *semNode, n *RenderNode, spec *semanticsSpec, rel *resolvedHostRel) {
	if rel == nil || nodeIsSemRedacted(n) {
		return
	}
	if len(rel.labelledByIDs) > 0 {
		sn.present |= semHasLabelledBy
		sn.ensureRare().labelledByIDs = slices.Clone(rel.labelledByIDs)
	}
	if len(rel.describedByIDs) > 0 {
		sn.present |= semHasDescribedBy
		sn.ensureRare().describedByIDs = slices.Clone(rel.describedByIDs)
	}
	hasExplicitDesc := spec != nil && spec.setMask&semSetDescription != 0
	if !hasExplicitDesc && rel.derivedDesc != "" {
		sn.description = rel.derivedDesc
		sn.flags |= semFlagDescFromRelation
		if rel.derivedDescPriv {
			sn.flags |= semFlagDescDerivedPrivate
		}
	}
}

func applySemNodeTextAndProps(sn *semNode, n *RenderNode, spec *semanticsSpec, role SemanticRole, rel *resolvedHostRel) {
	hasExplicitLabel := spec != nil && spec.setMask&semSetLabel != 0
	if spec != nil {
		sn.label = spec.label
		sn.description = spec.description
		sn.placeholder = spec.placeholder
		sn.value = spec.value
		sn.valueText = spec.valueText
		if spec.hasRange {
			sn.present |= semHasRange
			r := sn.ensureRare()
			r.minVal = spec.minVal
			r.maxVal = spec.maxVal
		}
		sn.checked = spec.checked
		sn.hasPopup = spec.hasPopup
		sn.orientation = spec.orientation
		sn.sortDirection = spec.sortDirection
		sn.live = effectiveLivePoliteness(role, spec.live)
		// HeadingLevel(1..6) takes precedence over Level when role is RoleHeading.
		level := spec.level
		if role == RoleHeading && spec.headingLevel >= 1 && spec.headingLevel <= 6 {
			level = int(spec.headingLevel)
		}
		if level != 0 {
			sn.ensureRare().level = level
		}
		if spec.setMask&semSetOptions != 0 && spec.options != nil {
			r := sn.ensureRare()
			r.options = slices.Clone(spec.options)
			r.hasOptions = true
		}
		applySemNodeCoords(sn, spec)
	} else {
		sn.live = effectiveLivePoliteness(role, LiveUnset)
	}
	applySemNodeRelations(sn, n, spec, rel)
	if ec := editableColdOf(n); ec != nil && !nodeIsSemRedacted(n) {
		if (spec == nil || spec.setMask&semSetValue == 0) && ec.state != nil {
			sn.value = ec.frameDocView().text
		}
		if spec == nil || spec.setMask&semSetPlaceholder == 0 {
			sn.placeholder = ec.spec.Placeholder
		}
	}

	if hasExplicitLabel {
		return
	}
	if n.kind == kindTextLink && n.cold != nil && n.cold.textLink != nil {
		if spec == nil || spec.setMask&semSetValue == 0 {
			sn.value = n.cold.textLink.href
		}
	}
	if rel != nil && rel.derivedLabel != "" {
		sn.label = rel.derivedLabel
		sn.flags |= semFlagLabelFromRelation
		if rel.derivedLabelPriv {
			sn.flags |= semFlagLabelDerivedPrivate
		}
		return
	}
	if n.kind == kindText {
		txt, _, isRedacted := textNodeSemanticText(n)
		if !isRedacted {
			sn.label = txt
			if n.cold != nil && n.cold.text != nil && n.cold.text.rich != nil && len(n.cold.text.rich.inlineSemantics) > 0 {
				sn.ensureRare().inlineSemantics = n.cold.text.rich.inlineSemantics
			}
		}
		return
	}
	if n.kind == kindTextLink {
		if n.cold != nil && n.cold.textLink != nil {
			sn.label = n.cold.textLink.label
		}
		return
	}
	if isLabelTextControlRole(role) || nodeUsesPresentationalCollectText(n) {
		lbl, fromPriv := collectText(n)
		sn.label = lbl
		if fromPriv {
			sn.flags |= semFlagPrivate
		}
	}
}

func applySemNodeCoords(sn *semNode, spec *semanticsSpec) {
	if spec.hasIndex {
		sn.present |= semHasIndex
		sn.ensureRare().index = spec.index
	}
	if spec.hasCount {
		sn.present |= semHasCount
		sn.ensureRare().count = spec.count
	}
	if spec.hasRowIndex {
		sn.present |= semHasRowIndex
		sn.ensureRare().rowIndex = spec.rowIndex
	}
	if spec.hasColumnIndex {
		sn.present |= semHasColumnIndex
		sn.ensureRare().columnIndex = spec.columnIndex
	}
	if spec.hasRowCount {
		sn.present |= semHasRowCount
		sn.ensureRare().rowCount = spec.rowCount
	}
	if spec.hasColumnCount {
		sn.present |= semHasColumnCount
		sn.ensureRare().columnCount = spec.columnCount
	}
}

func applySemNodeRedactionAndSecure(sn *semNode, n *RenderNode) {
	if sn.flags&semFlagSecure != 0 {
		sn.value = ""
		sn.valueText = ""
	}
	if nodeIsSemRedacted(n) {
		sn.label = ""
		sn.value = ""
		sn.valueText = ""
		sn.description = ""
		sn.placeholder = ""
		sn.flags &^= semRelationFlagsMask
		sn.present &^= semHasRange | semHasLabelledBy | semHasDescribedBy
		if sn.rare != nil {
			sn.rare.minVal = 0
			sn.rare.maxVal = 0
			sn.rare.inlineSemantics = nil
			sn.rare.labelledByIDs = nil
			sn.rare.describedByIDs = nil
			sn.rare.options = nil
			sn.rare.hasOptions = false
			if sn.present&semRarePresentMask == 0 && sn.rare.level == 0 && len(sn.rare.namedActions) == 0 {
				sn.rare = nil
			}
		}
	}
}

// Single-condition guards give every operand its own Go 1.27 cover block (D3612).
func semNodeMatchesFullRedaction(sn *semNode) bool {
	if sn == nil {
		return false
	}
	if sn.label != "" {
		return false
	}
	if sn.value != "" {
		return false
	}
	if sn.valueText != "" {
		return false
	}
	if sn.description != "" {
		return false
	}
	if sn.placeholder != "" {
		return false
	}
	if sn.present&(semHasRange|semHasLabelledBy|semHasDescribedBy) != 0 {
		return false
	}
	if sn.flags&semRelationFlagsMask != 0 {
		return false
	}
	if sn.rare == nil {
		return true
	}
	if sn.present&semRarePresentMask == 0 && sn.rare.level == 0 {
		if len(sn.rare.namedActions) == 0 {
			return false
		}
	}
	if math.Float64bits(sn.rare.minVal) != 0 {
		return false
	}
	if math.Float64bits(sn.rare.maxVal) != 0 {
		return false
	}
	if len(sn.rare.inlineSemantics) != 0 {
		return false
	}
	if len(sn.rare.labelledByIDs) != 0 {
		return false
	}
	if len(sn.rare.describedByIDs) != 0 {
		return false
	}
	if sn.rare.hasOptions {
		return false
	}
	if len(sn.rare.options) != 0 {
		return false
	}
	return true
}

func semNodeRelationsMatch(cachedSem *semNode, hostRedacted, hasExplicitLabel, hasExplicitDesc bool, rel *resolvedHostRel) bool {
	if hostRedacted {
		return semNodeMatchesFullRedaction(cachedSem)
	}
	if cachedSem == nil {
		return false
	}
	if rel == nil {
		return false
	}
	var oldLblIDs, oldDescIDs []string
	if cachedSem.rare != nil {
		oldLblIDs = cachedSem.rare.labelledByIDs
		oldDescIDs = cachedSem.rare.describedByIDs
	}
	if (cachedSem.present&semHasLabelledBy != 0) != (len(rel.labelledByIDs) > 0) {
		return false
	}
	if (cachedSem.present&semHasDescribedBy != 0) != (len(rel.describedByIDs) > 0) {
		return false
	}
	if !slices.Equal(oldLblIDs, rel.labelledByIDs) {
		return false
	}
	if !slices.Equal(oldDescIDs, rel.describedByIDs) {
		return false
	}
	wantLabelFromRel := !hasExplicitLabel && rel.derivedLabel != ""
	wantDescFromRel := !hasExplicitDesc && rel.derivedDesc != ""
	var wantFlags semNodeFlags
	if wantLabelFromRel {
		wantFlags |= semFlagLabelFromRelation
		if rel.derivedLabelPriv {
			wantFlags |= semFlagLabelDerivedPrivate
		}
	}
	if wantDescFromRel {
		wantFlags |= semFlagDescFromRelation
		if rel.derivedDescPriv {
			wantFlags |= semFlagDescDerivedPrivate
		}
	}
	if cachedSem.flags&semRelationFlagsMask != wantFlags {
		return false
	}
	if wantLabelFromRel {
		if cachedSem.label != rel.derivedLabel {
			return false
		}
	}
	if wantDescFromRel {
		if cachedSem.description != rel.derivedDesc {
			return false
		}
	}
	return true
}

func buildAXNodeFromSem(sn *semNode, anonMap map[NodeID]string, childEntries []semEntry) *platform.AXNode {
	var kids []*platform.AXNode
	if len(childEntries) > 0 {
		kids = make([]*platform.AXNode, len(childEntries))
		for i, e := range childEntries {
			kids[i] = e.ax
		}
	}
	return buildAXNodeWithChildren(sn, anonMap, kids)
}

func buildAXNodeWithChildren(sn *semNode, anonMap map[NodeID]string, kids []*platform.AXNode) *platform.AXNode {
	level := 0
	if sn.rare != nil {
		level = sn.rare.level
	}
	ax := &platform.AXNode{
		ID:                      effectiveAXID(sn, anonMap),
		Role:                    string(sn.role),
		Label:                   sn.label,
		Value:                   sn.value,
		ValueText:               sn.valueText,
		X:                       sn.bounds.X,
		Y:                       sn.bounds.Y,
		W:                       sn.bounds.Width,
		H:                       sn.bounds.Height,
		Scroller:                sn.flags&semFlagScroller != 0,
		Checked:                 sn.checked.axChecked(),
		Disabled:                sn.flags&semFlagDisabled != 0,
		ReadOnly:                sn.flags&semFlagReadOnly != 0,
		Focused:                 sn.flags&semFlagFocused != 0,
		Selected:                sn.flags&semFlagSelected != 0,
		Secure:                  sn.flags&semFlagSecure != 0,
		Description:             sn.description,
		Modal:                   sn.flags&semFlagModal != 0,
		Busy:                    sn.flags&semFlagBusy != 0,
		Placeholder:             sn.placeholder,
		Required:                sn.flags&semFlagRequired != 0,
		Invalid:                 sn.flags&semFlagInvalid != 0,
		Orientation:             sn.orientation.String(),
		SortDirection:           sn.sortDirection.String(),
		Editable:                sn.flags&semFlagEditable != 0,
		Multiline:               sn.flags&semFlagMultiline != 0,
		HighlightableSuggestion: sn.flags&semFlagHighlightableSuggestion != 0,
		Live:                    sn.live.String(),
		LiveAtomic:              sn.flags&semFlagLiveAtomic != 0,
		ActiveDescendantID:      sn.activeDescendantID,
		LabelFromRelation:       sn.flags&semFlagLabelFromRelation != 0,
		DescFromRelation:        sn.flags&semFlagDescFromRelation != 0,
		HasPopup:                sn.hasPopup.String(),
		Level:                   level,
		GridView:                sn.flags&semFlagGridView != 0,
		Multiselectable:         sn.flags&semFlagMultiselectable != 0,
		Actions:                 axActionSets[semMaskToAXMask(sn.actionMask)],
		Children:                kids,
	}
	if sn.present&semHasExpanded != 0 {
		if sn.flags&semFlagExpandedVal != 0 {
			ax.Expanded = &semBoolTrue
		} else {
			ax.Expanded = &semBoolFalse
		}
	}
	if r := sn.rare; r != nil {
		if sn.present&semHasRange != 0 {
			ax.Min = &r.minVal
			ax.Max = &r.maxVal
		}
		if sn.present&semHasIndex != 0 {
			ax.Index = &r.index
		}
		if sn.present&semHasCount != 0 {
			ax.Count = &r.count
		}
		if sn.present&semHasRowIndex != 0 {
			ax.RowIndex = &r.rowIndex
		}
		if sn.present&semHasColumnIndex != 0 {
			ax.ColumnIndex = &r.columnIndex
		}
		if sn.present&semHasRowCount != 0 {
			ax.RowCount = &r.rowCount
		}
		if sn.present&semHasColumnCount != 0 {
			ax.ColumnCount = &r.columnCount
		}
		if sn.present&semHasLabelledBy != 0 {
			ax.LabelledByIDs = r.labelledByIDs
		}
		if sn.present&semHasDescribedBy != 0 {
			ax.DescribedByIDs = r.describedByIDs
		}
	}
	return ax
}

func appendHashString(buf []byte, s string) []byte {
	buf = binary.AppendUvarint(buf, uint64(len(s)))
	return append(buf, s...)
}

func appendSemNodeCommonHash(buf []byte, sn *semNode, flags semNodeFlags, id string, actionMask uint16) []byte {
	buf = appendHashString(buf, id)
	buf = appendHashString(buf, string(sn.role))
	buf = appendHashString(buf, sn.label)
	buf = appendHashString(buf, sn.value)
	buf = appendHashString(buf, sn.valueText)
	buf = appendHashString(buf, sn.description)
	buf = appendHashString(buf, sn.placeholder)
	buf = appendHashString(buf, sn.activeDescendantID)
	buf = binary.LittleEndian.AppendUint16(buf, uint16(sn.present))
	buf = binary.LittleEndian.AppendUint32(buf, uint32(flags))
	buf = binary.LittleEndian.AppendUint16(buf, actionMask)
	buf = append(buf, byte(sn.checked), byte(sn.hasPopup), byte(sn.orientation), byte(sn.sortDirection), byte(sn.live))
	r := sn.rare
	if sn.present&semHasRange != 0 && r != nil {
		buf = binary.LittleEndian.AppendUint64(buf, math.Float64bits(r.minVal))
		buf = binary.LittleEndian.AppendUint64(buf, math.Float64bits(r.maxVal))
	}
	level := 0
	if r != nil {
		level = r.level
	}
	buf = binary.AppendVarint(buf, int64(level))
	if r != nil {
		if sn.present&semHasIndex != 0 {
			buf = binary.AppendVarint(buf, int64(r.index))
		}
		if sn.present&semHasCount != 0 {
			buf = binary.AppendVarint(buf, int64(r.count))
		}
		if sn.present&semHasRowIndex != 0 {
			buf = binary.AppendVarint(buf, int64(r.rowIndex))
		}
		if sn.present&semHasColumnIndex != 0 {
			buf = binary.AppendVarint(buf, int64(r.columnIndex))
		}
		if sn.present&semHasRowCount != 0 {
			buf = binary.AppendVarint(buf, int64(r.rowCount))
		}
		if sn.present&semHasColumnCount != 0 {
			buf = binary.AppendVarint(buf, int64(r.columnCount))
		}
		if sn.present&semHasLabelledBy != 0 {
			buf = binary.AppendUvarint(buf, uint64(len(r.labelledByIDs)))
			for _, rid := range r.labelledByIDs {
				buf = appendHashString(buf, rid)
			}
		}
		if sn.present&semHasDescribedBy != 0 {
			buf = binary.AppendUvarint(buf, uint64(len(r.describedByIDs)))
			for _, rid := range r.describedByIDs {
				buf = appendHashString(buf, rid)
			}
		}
	}
	return buf
}

func (b *semBuilder) computeSemHash(sn *semNode, kids []semEntry) uint64 {
	buf := appendSemNodeCommonHash(b.buf[:0], sn, sn.flags&^semHashExcludedFlags, sn.id, uint16(semVisibleActionMask(sn.actionMask)))
	var inlineSpans []InlineSemanticSpan
	if sn.rare != nil {
		inlineSpans = sn.rare.inlineSemantics
	}
	buf = binary.AppendUvarint(buf, uint64(len(inlineSpans)))
	for _, sp := range inlineSpans {
		buf = binary.AppendVarint(buf, int64(sp.Start))
		buf = binary.AppendVarint(buf, int64(sp.End))
		buf = append(buf, byte(sp.Role))
	}
	if sn.rare != nil && sn.rare.hasOptions {
		buf = append(buf, 1)
		buf = binary.AppendUvarint(buf, uint64(len(sn.rare.options)))
		for _, opt := range sn.rare.options {
			buf = appendHashString(buf, opt)
		}
	} else {
		buf = append(buf, 0)
	}
	if sn.rare != nil && len(sn.rare.namedActions) > 0 {
		buf = binary.AppendUvarint(buf, uint64(len(sn.rare.namedActions)))
		for _, meta := range sn.rare.namedActions {
			buf = appendHashString(buf, meta.name)
			buf = append(buf, mapCoreCapabilityToBridge(meta.cap))
		}
	} else {
		buf = append(buf, 0)
	}
	buf = binary.AppendUvarint(buf, uint64(len(kids)))
	for _, k := range kids {
		buf = binary.LittleEndian.AppendUint64(buf, k.semHash)
	}
	b.buf = buf
	return maphash.Bytes(semHashSeed, buf)
}

func (b *semBuilder) computeAXHash(sn *semNode, kids []semEntry) uint64 {
	buf := appendSemNodeCommonHash(b.buf[:0], sn, sn.flags, effectiveAXID(sn, b.anonAXIDByNode), uint16(semMaskToAXMask(sn.actionMask)))
	buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(normFiniteZero(sn.bounds.X)))
	buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(normFiniteZero(sn.bounds.Y)))
	buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(normFiniteZero(sn.bounds.Width)))
	buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(normFiniteZero(sn.bounds.Height)))
	buf = binary.AppendUvarint(buf, uint64(len(kids)))
	for _, k := range kids {
		buf = binary.LittleEndian.AppendUint64(buf, k.axHash)
	}
	b.buf = buf
	return maphash.Bytes(semHashSeed, buf)
}

func computeAXHashStandalone(buf []byte, sn *semNode, anonMap map[NodeID]string, childAXHashes []uint64) (uint64, []byte) {
	buf = appendSemNodeCommonHash(buf[:0], sn, sn.flags, effectiveAXID(sn, anonMap), uint16(semMaskToAXMask(sn.actionMask)))
	buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(normFiniteZero(sn.bounds.X)))
	buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(normFiniteZero(sn.bounds.Y)))
	buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(normFiniteZero(sn.bounds.Width)))
	buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(normFiniteZero(sn.bounds.Height)))
	buf = binary.AppendUvarint(buf, uint64(len(childAXHashes)))
	for _, h := range childAXHashes {
		buf = binary.LittleEndian.AppendUint64(buf, h)
	}
	return maphash.Bytes(semHashSeed, buf), buf
}

func collectSemTreeMeta(n *semNode, byID map[string]*semNode, needsRed *bool) {
	if n == nil {
		return
	}
	if n.id != "" {
		byID[n.id] = n
	}
	if semNodeNeedsRedaction(n) {
		*needsRed = true
	}
	for _, ch := range n.children {
		collectSemTreeMeta(ch, byID, needsRed)
	}
}

func (s *semExportState) commitSemanticExport(
	nextTree *SemanticTree,
	semHash, selHash, selNodeSig uint64,
	treeNeedsRed bool,
	width, height float32,
) {
	s.semHash = semHash
	s.lastSelHash = selHash
	s.lastSelNodeSig = selNodeSig
	s.treeNeedsRed = treeNeedsRed
	s.lastViewW = width
	s.lastViewH = height
	s.tree = nextTree
	s.publishSeq++
}

func (p *framePipeline) runSemanticsExportPhase(root *RenderNode, width, height float32, forceAX bool) {
	p.runSemanticsExportPhaseWithSelection(root, width, height, forceAX, nil)
}

func (p *framePipeline) runSemanticsExportPhaseWithSelection(root *RenderNode, width, height float32, forceAX bool, resolvedSel *resolvedFrameTextSelection) {
	if p == nil || p.tree == nil {
		return
	}
	t := p.tree
	if t.ids.dirty {
		t.rebuildIDIndex()
	}
	sc := &p.publishScratch
	sc.semScratch.reset()
	p.stageSemanticsExportPhaseWithSelection(root, width, height, forceAX, t.refs, &t.ids, nil, &sc.semScratch, resolvedSel)
	p.commitSemanticsExport(&sc.stagedSem, &sc.semScratch)
	sc.semScratch.reset()
	sc.stagedSem = stagedSemExport{}
}

func (p *framePipeline) stageSemanticsExportPhase(
	root *RenderNode,
	width, height float32,
	forceAX bool,
	activeRefs map[*Ref]NodeID,
	activeIDs *idIndex,
	idScratch *idIndexScratch,
	semScratch *semExportScratch,
) {
	p.stageSemanticsExportPhaseWithSelection(root, width, height, forceAX, activeRefs, activeIDs, idScratch, semScratch, nil)
}

func (p *framePipeline) stageSemanticsExportPhaseWithSelection(
	root *RenderNode,
	width, height float32,
	forceAX bool,
	activeRefs map[*Ref]NodeID,
	activeIDs *idIndex,
	idScratch *idIndexScratch,
	semScratch *semExportScratch,
	resolvedSel *resolvedFrameTextSelection,
) {
	if p == nil || p.tree == nil {
		return
	}
	p.publishScratch.stagedSem = stagedSemExport{}
	t := p.tree
	if activeIDs == nil {
		activeIDs = &t.ids
	}
	if semScratch == nil {
		semScratch = &p.publishScratch.semScratch
	}
	semScratch.reset()
	pinnedSemDirty, nextPinnedSemScale, hasPinnedSemScale := p.stagePinnedSemanticsDirtyForScroll(semScratch)

	nextSel, nextSelHash, nextSelNodeSig := buildSemanticTextSelection(activeIDs, resolvedSel)
	selectionDirty := nextSelHash != t.sem.lastSelHash || nextSelNodeSig != t.sem.lastSelNodeSig

	idIndexChanged := activeIDs.rev != t.sem.lastIDRev
	hasRelationWork := len(t.sem.relationHosts) > 0 || len(t.sem.anonAXIDByNode) > 0
	wantAX := forceAX || t.sem.axEnabled
	force := p.verifyOnly
	viewChanged := t.sem.lastViewW != width || t.sem.lastViewH != height
	rootDirty := root != nil && (root.dirty&(dirtySemantics|subDirtySemantics) != 0 ||
		idScratch.hasNodeSelfDirty(root.id) ||
		idScratch.hasNodeSubDirty(root.id))
	ovDirty := t.hasDirtyOverlaySemantics() || (idScratch != nil && len(idScratch.semDirtyOvs) > 0)
	emptyRootNeedsExport := root == nil && (len(t.overlays) > 0 || (t.sem.tree != nil && t.sem.tree.root != nil && len(t.sem.tree.root.children) > 0))
	treeDirty := force ||
		t.sem.dirty ||
		pinnedSemDirty ||
		emptyRootNeedsExport ||
		t.sem.tree == nil ||
		viewChanged ||
		rootDirty ||
		ovDirty ||
		(wantAX && t.sem.axRoot == nil) ||
		(idIndexChanged && hasRelationWork)
	if !treeDirty && !selectionDirty {
		p.publishScratch.stagedSem = stagedSemExport{
			stage:              semStageSkipRevOnly,
			lastIDRev:          activeIDs.rev,
			nextPinnedSemScale: nextPinnedSemScale,
			hasPinnedSemScale:  hasPinnedSemScale,
		}
		return
	}
	if !treeDirty && selectionDirty {
		nextRev := t.sem.rev
		if nextSelHash != t.sem.lastSelHash {
			nextRev++
		}
		cloned := cloneSemanticTreeForSelection(t.sem.tree, nextRev, t.sem.treeNeedsRed, nextSel)
		p.publishScratch.stagedSem = stagedSemExport{
			stage:              semStageSelectionOnly,
			lastIDRev:          activeIDs.rev,
			nextTree:           cloned,
			nextSelH:           nextSelHash,
			nextSelNodeSig:     nextSelNodeSig,
			nextTreeNeedsRed:   t.sem.treeNeedsRed,
			nextRev:            nextRev,
			nextViewW:          width,
			nextViewH:          height,
			nextPinnedSemScale: nextPinnedSemScale,
			hasPinnedSemScale:  hasPinnedSemScale,
		}
		return
	}

	prevAnon := t.sem.anonAXIDByNode
	var nextAnon map[NodeID]string
	var relTargets map[NodeID]resolvedRelTarget
	if hasRelationWork && root != nil {
		nextAnon = computeAnonRelationAliasMapWith(t, activeRefs, activeIDs)
		if maps.Equal(prevAnon, nextAnon) {
			nextAnon = prevAnon
		} else {
			markAnonAXIDDiffDirty(semScratch, t, prevAnon, nextAnon)
		}
		relTargets = resolveRelationTargetsWith(t, activeRefs, activeIDs, nextAnon)
	}

	b := semBuilder{
		tree:           t,
		ids:            activeIDs,
		refs:           activeRefs,
		idScratch:      idScratch,
		scratch:        semScratch,
		wantAX:         wantAX,
		force:          force,
		anonAXIDByNode: nextAnon,
		relTargets:     relTargets,
	}
	var topEntries []semEntry
	if root != nil {
		if rootOut := b.exportNode(root, semAncCtx{blockedByOverlay: activeModalNode(t) != nil}); rootOut != nil && len(rootOut.items) > 0 {
			topEntries = append(topEntries, rootOut.items...)
		}
		for _, ovID := range t.overlays {
			b.exportOverlayLayer(t.arena.resolve(ovID), &topEntries)
		}
	}

	winSem := &semNode{
		role:   RoleWindow,
		bounds: Rect{Width: width, Height: height},
	}
	if len(topEntries) > 0 {
		kids := make([]*semNode, len(topEntries))
		for i, e := range topEntries {
			kids[i] = e.sem
		}
		winSem.children = kids
	}
	nextSemHash := b.computeSemHash(winSem, topEntries)
	nextAXHash := b.computeAXHash(winSem, topEntries)

	var byID map[string]*semNode
	if root != nil && len(activeIDs.semNodeByID) > 0 {
		byID = make(map[string]*semNode, len(activeIDs.semNodeByID))
	}
	treeNeedsRed := false
	if byID != nil {
		collectSemTreeMeta(winSem, byID, &treeNeedsRed)
	} else {
		collectSemTreeNeedsRedaction(winSem, &treeNeedsRed)
	}

	nextRev := t.sem.rev
	if t.sem.tree == nil || nextSemHash != t.sem.semHash || nextSelHash != t.sem.lastSelHash {
		nextRev++
	}
	nextTree := &SemanticTree{
		root:           winSem,
		rev:            nextRev,
		byID:           byID,
		anonAXIDByNode: nextAnon,
		textSelection:  nextSel,
		needsRedaction: treeNeedsRed || semanticSelectionNeedsRedaction(nextSel),
	}
	var nextAXRoot *platform.AXNode
	var nextAXH uint64
	if wantAX {
		nextAXRoot = buildAXNodeFromSem(winSem, nextAnon, topEntries)
		nextAXH = nextAXHash
	}
	p.publishScratch.stagedSem = stagedSemExport{
		stage:              semStageFull,
		lastIDRev:          activeIDs.rev,
		nextAnon:           nextAnon,
		nextTree:           nextTree,
		nextAXRoot:         nextAXRoot,
		nextSemH:           nextSemHash,
		nextAXH:            nextAXH,
		nextSelH:           nextSelHash,
		nextSelNodeSig:     nextSelNodeSig,
		nextTreeNeedsRed:   treeNeedsRed,
		nextRev:            nextRev,
		nextViewW:          width,
		nextViewH:          height,
		nextPinnedSemScale: nextPinnedSemScale,
		hasPinnedSemScale:  hasPinnedSemScale,
		wantAX:             wantAX,
	}
}

func applySemExportScratch(t *treeStore, scratch *semExportScratch) {
	if scratch == nil {
		return
	}
	if len(scratch.cacheOps) > 0 {
		if t.sem.cache == nil {
			t.sem.cache = make(map[NodeID]*semOut, len(scratch.cacheOps))
		}
		for id, op := range scratch.cacheOps {
			if op.deleted {
				delete(t.sem.cache, id)
			} else {
				t.sem.cache[id] = op.out
			}
		}
	}
	for _, n := range scratch.clearedNodes {
		if n != nil {
			n.dirty &^= dirtySemantics | subDirtySemantics
		}
	}
	for _, ov := range scratch.clearedOvs {
		if ov != nil {
			ov.ovDirty &^= ovDirtySemantics
		}
	}
}

// commitSemanticsExport atomically commits staged semantics after PONR using
// an explicit three-arm write set.
func (p *framePipeline) commitSemanticsExport(staged *stagedSemExport, scratch *semExportScratch) {
	if p == nil || p.tree == nil || staged == nil {
		return
	}
	t := p.tree
	switch staged.stage {
	case semStageNone:
		return
	case semStageSkipRevOnly:
		t.sem.lastIDRev = staged.lastIDRev
		if staged.hasPinnedSemScale {
			p.lastPinnedSemScale = staged.nextPinnedSemScale
		}
		return
	case semStageSelectionOnly:
		t.sem.lastIDRev = staged.lastIDRev
		t.sem.rev = staged.nextRev
		t.sem.commitSemanticExport(staged.nextTree, t.sem.semHash, staged.nextSelH, staged.nextSelNodeSig, staged.nextTreeNeedsRed, staged.nextViewW, staged.nextViewH)
		if staged.hasPinnedSemScale {
			p.lastPinnedSemScale = staged.nextPinnedSemScale
		}
		return
	case semStageFull:
		applySemExportScratch(t, scratch)
		t.sem.anonAXIDByNode = staged.nextAnon
		t.sem.lastIDRev = staged.lastIDRev
		t.sem.axHash = staged.nextAXH
		t.sem.rev = staged.nextRev
		t.sem.commitSemanticExport(staged.nextTree, staged.nextSemH, staged.nextSelH, staged.nextSelNodeSig, staged.nextTreeNeedsRed, staged.nextViewW, staged.nextViewH)
		if staged.wantAX {
			t.sem.axRoot = staged.nextAXRoot
		} else {
			t.sem.axRoot = nil
		}
		if staged.hasPinnedSemScale {
			p.lastPinnedSemScale = staged.nextPinnedSemScale
		}
		t.sem.pinnedScrollPending = false
		t.sem.dirty = false
	}
}

func collectSemTreeNeedsRedaction(n *semNode, needsRed *bool) {
	if n == nil || *needsRed {
		return
	}
	if semNodeNeedsRedaction(n) {
		*needsRed = true
		return
	}
	for _, ch := range n.children {
		collectSemTreeNeedsRedaction(ch, needsRed)
	}
}

type semAXPair struct {
	ax     *platform.AXNode
	axHash uint64
}

func projectSemTreeToAX(root *semNode, anonMap map[NodeID]string, cache map[NodeID]*semOut) (*platform.AXNode, uint64) {
	if root == nil {
		return nil, 0
	}
	var axBySem map[*semNode]semAXPair
	if len(cache) > 0 {
		axBySem = make(map[*semNode]semAXPair)
	}
	var buf []byte
	var walk func(sn *semNode) (*platform.AXNode, uint64)
	walk = func(sn *semNode) (*platform.AXNode, uint64) {
		var childAX []*platform.AXNode
		var childHashes []uint64
		if len(sn.children) > 0 {
			childAX = make([]*platform.AXNode, len(sn.children))
			childHashes = make([]uint64, len(sn.children))
			for i, ch := range sn.children {
				childAX[i], childHashes[i] = walk(ch)
			}
		}
		ax := buildAXNodeWithChildren(sn, anonMap, childAX)
		var h uint64
		h, buf = computeAXHashStandalone(buf, sn, anonMap, childHashes)
		if axBySem != nil {
			axBySem[sn] = semAXPair{ax: ax, axHash: h}
		}
		return ax, h
	}
	axRoot, axHash := walk(root)
	if len(axBySem) > 0 {
		backfillAXCacheEntries(cache, axBySem)
	}
	return axRoot, axHash
}

func backfillAXCacheEntries(cache map[NodeID]*semOut, axBySem map[*semNode]semAXPair) {
	for _, entry := range cache {
		if entry == nil || entry.hasAX {
			continue
		}
		if len(entry.items) == 0 {
			entry.hasAX = true
			continue
		}
		allMatched := true
		for i := range entry.items {
			if _, ok := axBySem[entry.items[i].sem]; !ok {
				allMatched = false
				break
			}
		}
		if !allMatched {
			continue
		}
		for i := range entry.items {
			pair := axBySem[entry.items[i].sem]
			entry.items[i].ax = pair.ax
			entry.items[i].axHash = pair.axHash
		}
		entry.hasAX = true
	}
}

// ensureAXExported returns the accessibility tree for the latest committed
// SemanticTree. Under VerifyReadOnly it performs a pure read-only temporary
// projection without mutating any field on t.sem. On normal calls it enables
// incremental AX export, projects from the committed sem.tree without touching
// dirty flags, and backfills axRoot, axHash, and strictly matched cache entries.
func (t *treeStore) ensureAXExported() *platform.AXNode {
	if t == nil {
		return nil
	}
	if t.app != nil && t.app.isVerifyReadOnly() {
		if t.sem.axRoot != nil {
			return t.sem.axRoot
		}
		if t.sem.tree == nil || t.sem.tree.root == nil {
			return nil
		}
		axRoot, _ := projectSemTreeToAX(t.sem.tree.root, t.sem.tree.anonAXIDByNode, nil)
		return axRoot
	}
	t.sem.axEnabled = true
	if t.sem.axRoot != nil {
		return t.sem.axRoot
	}
	if t.sem.tree == nil || t.sem.tree.root == nil {
		return nil
	}
	axRoot, axHash := projectSemTreeToAX(t.sem.tree.root, t.sem.tree.anonAXIDByNode, t.sem.cache)
	t.sem.axRoot = axRoot
	t.sem.axHash = axHash
	return axRoot
}

func cloneFloat64Ptr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func mapAXCheckedToBridge(v int8) uint8 {
	switch v {
	case 0:
		return corebridge.TriStateFalse
	case 1:
		return corebridge.TriStateTrue
	case 2:
		return corebridge.TriStateMixed
	default:
		return corebridge.TriStateUnset
	}
}

func mapAXPopupToBridge(s string) uint8 {
	switch s {
	case "menu":
		return corebridge.PopupMenu
	case "listbox":
		return corebridge.PopupListbox
	case "dialog":
		return corebridge.PopupDialog
	default:
		return corebridge.PopupNone
	}
}

func mapAXSortToBridge(s string) uint8 {
	switch s {
	case "ascending":
		return corebridge.SortAscending
	case "descending":
		return corebridge.SortDescending
	default:
		return corebridge.SortNone
	}
}

func mapAXLiveToBridge(s string) uint8 {
	switch s {
	case "off":
		return corebridge.LiveOff
	case "polite":
		return corebridge.LivePolite
	case "assertive":
		return corebridge.LiveAssertive
	default:
		return corebridge.LiveUnset
	}
}

func mapAXOrientationToBridge(s string) uint8 {
	switch s {
	case "horizontal":
		return corebridge.OrientationHorizontal
	case "vertical":
		return corebridge.OrientationVertical
	default:
		return corebridge.OrientationUnset
	}
}

func mapLivePolitenessToBridge(p LivePoliteness) uint8 {
	switch p {
	case LiveOff:
		return corebridge.LiveOff
	case LivePolite:
		return corebridge.LivePolite
	case LiveAssertive:
		return corebridge.LiveAssertive
	default:
		return corebridge.LiveUnset
	}
}

// projectAXToBridge converts an internal *platform.AXNode tree into an
// independent pure-value *corebridge.AccessibilityNode snapshot, explicitly
// cloning Actions and all optional pointer fields so caller mutations can never
// corrupt treeStore.sem.axRoot or shared axActionSets.
func projectAXToBridge(n *platform.AXNode) *corebridge.AccessibilityNode {
	if n == nil {
		return nil
	}
	out := &corebridge.AccessibilityNode{
		ID:                      n.ID,
		Role:                    n.Role,
		Label:                   n.Label,
		Value:                   n.Value,
		ValueText:               n.ValueText,
		Min:                     cloneFloat64Ptr(n.Min),
		Max:                     cloneFloat64Ptr(n.Max),
		Bounds:                  corebridge.Rect{X: n.X, Y: n.Y, Width: n.W, Height: n.H},
		ShiftX:                  n.ShiftX,
		ShiftY:                  n.ShiftY,
		Scroller:                n.Scroller,
		Checked:                 mapAXCheckedToBridge(n.Checked),
		Disabled:                n.Disabled,
		ReadOnly:                n.ReadOnly,
		Focused:                 n.Focused,
		Selected:                n.Selected,
		Secure:                  n.Secure,
		Description:             n.Description,
		Modal:                   n.Modal,
		Busy:                    n.Busy,
		Placeholder:             n.Placeholder,
		Required:                n.Required,
		Invalid:                 n.Invalid,
		Orientation:             mapAXOrientationToBridge(n.Orientation),
		SortDirection:           mapAXSortToBridge(n.SortDirection),
		Editable:                n.Editable,
		Multiline:               n.Multiline,
		HighlightableSuggestion: n.HighlightableSuggestion,
		Live:                    mapAXLiveToBridge(n.Live),
		LiveAtomic:              n.LiveAtomic,
		ActiveDescendantID:      n.ActiveDescendantID,
		LabelledBy:              slices.Clone(n.LabelledByIDs),
		DescribedBy:             slices.Clone(n.DescribedByIDs),
		Expanded:                cloneBoolPtr(n.Expanded),
		HasPopup:                mapAXPopupToBridge(n.HasPopup),
		Level:                   n.Level,
		Index:                   cloneIntPtr(n.Index),
		Count:                   cloneIntPtr(n.Count),
		GridView:                n.GridView,
		Multiselectable:         n.Multiselectable,
		RowCount:                cloneIntPtr(n.RowCount),
		ColumnCount:             cloneIntPtr(n.ColumnCount),
		RowIndex:                cloneIntPtr(n.RowIndex),
		ColumnIndex:             cloneIntPtr(n.ColumnIndex),
		Actions:                 slices.Clone(n.Actions),
	}
	if len(n.Children) > 0 {
		out.Children = make([]*corebridge.AccessibilityNode, len(n.Children))
		for i, ch := range n.Children {
			out.Children[i] = projectAXToBridge(ch)
		}
	}
	return out
}

// projectSemNodeRelations projects relation IDs and privacy provenance from n
// onto dst for AgentWindow.Observe (M1.8b-2), filtering strictly against the
// tree's authoritative public ID index (st.byID) per D4478 A'-1.
func projectSemNodeRelations(n *semNode, publicByID map[string]*semNode, dst *corebridge.AgentNodeSnapshot) {
	if n == nil {
		return
	}
	if dst == nil {
		return
	}
	var rawLabelledBy, rawDescribedBy []string
	if n.rare != nil {
		rawLabelledBy = n.rare.labelledByIDs
		rawDescribedBy = n.rare.describedByIDs
	}
	isPublic := func(id string) bool {
		_, ok := publicByID[id]
		return ok
	}
	dst.LabelledBy = corebridge.FilterPublicRelationIDs(rawLabelledBy, isPublic)
	dst.DescribedBy = corebridge.FilterPublicRelationIDs(rawDescribedBy, isPublic)
	dst.LabelDerivedPrivate = n.flags&semFlagLabelDerivedPrivate != 0
	dst.DescriptionDerivedPrivate = n.flags&semFlagDescDerivedPrivate != 0
}

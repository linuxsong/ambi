package core

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/maphash"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/text"
)

var (
	errInvalidSelectionScope    = fmt.Errorf("core: invalid read-only text selection scope: %w", ErrInvalidInput)
	errInvalidSelectionBoundary = fmt.Errorf("core: invalid read-only text selection boundary: %w", ErrInvalidInput)
)

const (
	selectionParticipantsInlineCap = 32
	selectionSegmentsInlineCap     = 16
)

var textSelHashSeed = maphash.MakeSeed()

// SelectionScopeElement is a zero-RenderNode transparent wrapper that enables
// continuous read-only text selection across participating descendants of child.
// It introduces no layout box and intentionally exposes no concrete node methods
// (no Style/ID/Key/Ref). Opting a scope host into Tab order is done on the
// wrapped concrete element (e.g. SelectionScope(Div(...).Focusable(true))).
type SelectionScopeElement struct {
	child Element
}

// SelectionScope wraps child in a read-only text selection scope without
// creating an extra RenderNode (D4663 #S6, D4665 #S6-entry).
// Always returns a non-nil *SelectionScopeElement so ADR-131 empty-slot
// occupancy is preserved.
func SelectionScope(child Element) *SelectionScopeElement {
	return &SelectionScopeElement{child: child}
}

func (*SelectionScopeElement) isElement() {}

func (s *SelectionScopeElement) isNilElem() bool { return s == nil }

func (s *SelectionScopeElement) wrappedChild() Element {
	if s == nil {
		return nil
	}
	return s.child
}

type selectionExcludedElement struct {
	child Element
}

func (*selectionExcludedElement) isElement() {}

func (e *selectionExcludedElement) isNilElem() bool { return e == nil }

func (e *selectionExcludedElement) wrappedChild() Element {
	if e == nil {
		return nil
	}
	return e.child
}

// SelectionExcluded excludes child and its subtree from any enclosing
// SelectionScope without creating a RenderNode. Empty single-slot subtrees
// return emptySlotSingleton with zero allocations (D4663 #S6, D4665 #S6-entry).
func SelectionExcluded(child Element) Element {
	if isEmptySingleSlot(child) {
		return emptySlotSingleton
	}
	return &selectionExcludedElement{child: child}
}

var (
	_ Element            = (*SelectionScopeElement)(nil)
	_ nilCheckable       = (*SelectionScopeElement)(nil)
	_ transparentWrapper = (*SelectionScopeElement)(nil)

	_ Element            = (*selectionExcludedElement)(nil)
	_ nilCheckable       = (*selectionExcludedElement)(nil)
	_ transparentWrapper = (*selectionExcludedElement)(nil)
)

// TextSelectionBoundary addresses a UTF-8 byte offset inside a participating node (D4663 #S3).
type TextSelectionBoundary struct {
	NodeID NodeID
	Offset int
}

// TextSelectionEndpoint identifies one directed endpoint (Anchor or Focus) of a
// read-only text selection in UTF-8 byte offsets (D4665 #S5-naming, D4663 #S5).
type TextSelectionEndpoint struct {
	NodeID           NodeID
	SemanticID       string
	ParticipantIndex int
	Offset           int
	Redacted         bool
}

// SelectedTextSegment describes the selected slice of one participating text node (D4663 #S5).
type SelectedTextSegment struct {
	NodeID           NodeID
	SemanticID       string
	ParticipantIndex int
	Start            int    // inclusive source UTF-8 byte offset (0 when Redacted)
	End              int    // exclusive source UTF-8 byte offset (0 when Redacted)
	Text             string // projected text with ADR-105 AlternativeText ("" when Redacted)
	Full             bool
	Private          bool
	Redacted         bool
}

// TextSelectionSnapshot is a value snapshot of the active read-only text selection.
// Redacted and HasPrivate coexist orthogonally (D4663 #S5). Public accessors
// always clone Segments via slices.Clone (D4473 #RICH-1).
type TextSelectionSnapshot struct {
	ScopeNodeID     NodeID
	ScopeSemanticID string
	Anchor          TextSelectionEndpoint
	Focus           TextSelectionEndpoint
	PlainText       string
	Segments        []SelectedTextSegment
	HasPrivate      bool
	Redacted        bool
}

// --- Window-level persistent read-only selection state (SSOT #2, #6, #7, #10) ---

type readOnlySelectUnit uint8

const (
	roSelectChar readOnlySelectUnit = iota
	roSelectWord
	roSelectParagraph
)

type readOnlySelectionPoint struct {
	nodeID  NodeID
	offset  int
	text    string
	embedFP uint64
}

type readOnlySelectionDrag struct {
	active           bool
	gen              uint64
	pointerID        PointerID
	pointerType      PointerType
	scopeID          NodeID
	unit             readOnlySelectUnit
	anchorUnitStart  readOnlySelectionPoint
	anchorUnitEnd    readOnlySelectionPoint
	stale            bool
	lastWinPos       Point
	crossedThreshold bool
	clickKey         NodeID
	clicks           int
	startPos         Point
}

func (d readOnlySelectionDrag) ownedBy(id PointerID, typ PointerType, gen uint64) bool {
	return d.active && d.pointerID == id && d.pointerType == typ && d.gen == gen
}

type readOnlyTextSelectionState struct {
	active           bool
	scopeID          NodeID
	anchor           readOnlySelectionPoint
	focus            readOnlySelectionPoint
	focusAffinity    text.Affinity
	focusSoftLineEnd bool
	strictMidIDs     []NodeID
	strictMidHash    uint64
	hasGoalX         bool
	goalXPx          float32
	copyInFlight     bool
	drag             readOnlySelectionDrag
}

func (s *readOnlyTextSelectionState) resetActive() {
	s.active = false
	s.scopeID = 0
	s.anchor = readOnlySelectionPoint{}
	s.focus = readOnlySelectionPoint{}
	s.focusAffinity = text.AffinityStrong
	s.focusSoftLineEnd = false
	s.strictMidIDs = nil
	s.strictMidHash = 0
	s.hasGoalX = false
	s.goalXPx = 0
}

func (w *Window) hasLiveReadOnlySelectionDrag() bool {
	return w != nil && w.textSel.drag.active && !w.textSel.drag.stale
}

func (w *Window) hasActiveSelectionOrDragForScope(scopeID NodeID) bool {
	if w == nil || !scopeID.Valid() {
		return false
	}
	if w.textSel.active && w.textSel.scopeID == scopeID {
		return true
	}
	return w.hasLiveReadOnlySelectionDrag() && w.textSel.drag.scopeID == scopeID
}

type pendingReadOnlyLink struct {
	active           bool
	owningBtn        PointerButton
	scopeID          NodeID
	linkID           NodeID
	startPos         Point
	clicks           int
	crossedThreshold bool
	preserveFocus    bool
}

type resolvedTextSelectionNodeRange struct {
	nodeID           NodeID
	participantIndex int
	start            int
	end              int
	full             bool
	private          bool
	text             string
}

type resolvedFrameTextSelection struct {
	active           bool
	scopeID          NodeID
	anchor           readOnlySelectionPoint
	anchorPartIdx    int
	anchorPrivate    bool
	focus            readOnlySelectionPoint
	focusPartIdx     int
	focusPrivate     bool
	strictMidIDs     []NodeID
	strictMidHash    uint64
	segments         []resolvedTextSelectionNodeRange
	plainText        string
	hasPrivate       bool
	paintActive      bool
	paintSig         uint64
	clearedFromPrior bool
	evolvedBaseline  bool
}

// --- Scope, visibility, and participant collection ---

func treeHasSelectionScope(t *treeStore) bool {
	if t == nil {
		return false
	}
	if root := t.rootNode(); root != nil && root.sub&subHasSelectionScope != 0 {
		return true
	}
	for _, ovID := range t.overlays {
		ov := t.arena.resolve(ovID)
		if ov != nil && ov.flags&(flagDead|flagHidden) == 0 && ov.sub&subHasSelectionScope != 0 {
			return true
		}
	}
	return false
}

// nodeHasZeroOpacityInLayer is the sole visibility arbiter (Q6=A):
// checks n itself and every non-transparent ancestor up to the enclosing overlay host.
func nodeHasZeroOpacityInLayer(n *RenderNode) bool {
	for cur := n; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if !cur.isTransparentHost() && cur.opacity <= 0 {
			return true
		}
	}
	return false
}

func nodeHasSemHiddenInLayer(n *RenderNode) bool {
	for cur := n; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if nodeSemHidden(cur) {
			return true
		}
	}
	return false
}

func isSelectionExcludedInteractiveRole(role SemanticRole) bool {
	switch role {
	case RoleButton, RoleCheckbox, RoleRadio, RoleSwitch, RoleSlider,
		RoleSpinButton, RoleTab, RoleMenuItem, RoleMenuItemCheckbox,
		RoleMenuItemRadio, RoleOption, RoleComboBox, RoleTextField,
		RoleSearchBox, RoleLink, RoleTreeItem, RoleWebView,
		RoleDateField, RoleTimeField, RoleDateRangeField, RoleColorWell:
		return true
	default:
		return false
	}
}

func nodeHasSelectionBlockingInteraction(n *RenderNode) bool {
	if n.cold != nil && n.cold.interact != nil {
		ic := n.cold.interact
		if ic.onClick != nil || ic.onDoubleClick != nil || ic.onDrag != nil || !isEmptyActionCall(ic.actionCall) {
			return true
		}
	}
	if nodeHasExternalDragProvider(n) {
		return true
	}
	if n.cold != nil && n.cold.semantics != nil {
		if isSelectionExcludedInteractiveRole(exportSemanticRole(n)) {
			return true
		}
	}
	return false
}

type selectionBoundary uint8

const (
	selBoundaryAllow selectionBoundary = iota
	selBoundaryPrune
)

func selectionBoundaryKind(n, scopeRoot *RenderNode) selectionBoundary {
	if n == nil || n.flags&(flagDead|flagHidden|flagDisabled|flagRedacted) != 0 || n.isOverlayHost() {
		return selBoundaryPrune
	}
	if nodeSemHidden(n) || (!n.isTransparentHost() && n.opacity <= 0) {
		return selBoundaryPrune
	}
	if n == scopeRoot {
		return selBoundaryAllow
	}
	if n.flags&(flagSelectionScope|flagSelectionExcluded) != 0 {
		return selBoundaryPrune
	}
	if n.kind == kindEditableText || n.kind == kindCanvas || n.kind == kindTextLink {
		return selBoundaryPrune
	}
	if nodeHasSelectionBlockingInteraction(n) {
		return selBoundaryPrune
	}
	return selBoundaryAllow
}

func isValidSelectionScopeRootBase(t *treeStore, n *RenderNode) bool {
	if t == nil || n == nil || n.isOverlayHost() {
		return false
	}
	if n.flags&(flagDead|flagHidden|flagDisabled|flagRedacted) != 0 {
		return false
	}
	if nodeBlockedByOverlay(t, n) || nodeHasZeroOpacityInLayer(n) || nodeHasSemHiddenInLayer(n) {
		return false
	}
	if n.flags&flagSelectionScope != 0 {
		return true
	}
	return n.kind == kindText && n.flags&flagSelectableText != 0 && n.cold != nil && n.cold.text != nil
}

func isValidSelectionScopeRoot(t *treeStore, n *RenderNode) bool {
	if !isValidSelectionScopeRootBase(t, n) {
		return false
	}
	if n.flags&flagSelectionScope != 0 {
		return true
	}
	return enclosingSelectionScopeRoot(t, n) == n
}

func appendSelectionParticipant(dst []*RenderNode, n *RenderNode) []*RenderNode {
	if len(dst) >= cap(dst) {
		nextCap := max(cap(dst)*2, selectionParticipantsInlineCap*2)
		grown := make([]*RenderNode, len(dst), nextCap)
		copy(grown, dst)
		dst = grown
	}
	return append(dst, n)
}

func collectScopeParticipants(t *treeStore, scopeRoot *RenderNode, dst []*RenderNode) []*RenderNode {
	if !isValidSelectionScopeRoot(t, scopeRoot) {
		return dst
	}
	if scopeRoot.kind == kindText {
		if scopeRoot.cold != nil && scopeRoot.cold.text != nil {
			dst = appendSelectionParticipant(dst, scopeRoot)
		}
		return dst
	}
	return walkScopeParticipants(scopeRoot, scopeRoot, dst)
}

func walkScopeParticipants(cur, scopeRoot *RenderNode, dst []*RenderNode) []*RenderNode {
	if selectionBoundaryKind(cur, scopeRoot) == selBoundaryPrune {
		return dst
	}
	if cur.kind == kindText && cur.cold != nil && cur.cold.text != nil {
		return appendSelectionParticipant(dst, cur)
	}
	for _, ch := range cur.children {
		dst = walkScopeParticipants(ch, scopeRoot, dst)
	}
	return dst
}

// enclosingSelectionScopeRoot resolves the active read-only selection scope root
// that owns textNode (a kindText or kindTextLink node). Returns nil if textNode
// does not participate in any live selection scope.
func enclosingSelectionScopeRoot(t *treeStore, n *RenderNode) *RenderNode {
	if t == nil || n == nil || n.isOverlayHost() {
		return nil
	}
	textNode := n
	if textNode.kind == kindTextLink {
		textNode = textNode.parentPtr
	}
	if textNode == nil || textNode.kind != kindText || textNode.cold == nil || textNode.cold.text == nil {
		return nil
	}
	if textNode.flags&(flagDead|flagHidden|flagDisabled|flagRedacted) != 0 ||
		nodeBlockedByOverlay(t, textNode) ||
		nodeHasZeroOpacityInLayer(textNode) ||
		nodeHasSemHiddenInLayer(textNode) {
		return nil
	}
	standalone := textNode.flags&flagSelectableText != 0
	for cur := textNode; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.flags&(flagDead|flagHidden|flagDisabled|flagRedacted) != 0 || nodeSemHidden(cur) {
			break
		}
		if cur.flags&flagSelectionScope != 0 {
			if isValidSelectionScopeRootBase(t, cur) {
				return cur
			}
			return nil
		}
		if cur.flags&flagSelectionExcluded != 0 {
			break
		}
		if cur.kind == kindEditableText || cur.kind == kindCanvas || nodeHasSelectionBlockingInteraction(cur) {
			break
		}
	}
	if standalone && isValidSelectionScopeRootBase(t, textNode) {
		return textNode
	}
	return nil
}

// resolveSelectionScopeForFocus returns the read-only selection scope root
// associated with focused (scope root itself, same-scope kindTextLink, or
// same-scope participating flagSelectableText). Shared by paintActive, L16, and L5 Escape.
func resolveSelectionScopeForFocus(t *treeStore, focused *RenderNode) *RenderNode {
	if t == nil || focused == nil || focused.flags&(flagDead|flagHidden|flagDisabled|flagRedacted) != 0 {
		return nil
	}
	if focused.flags&flagSelectionScope != 0 {
		if isValidSelectionScopeRoot(t, focused) {
			return focused
		}
		return nil
	}
	if focused.kind == kindTextLink || (focused.kind == kindText && focused.flags&flagSelectableText != 0) {
		return enclosingSelectionScopeRoot(t, focused)
	}
	return nil
}

func isTextSelectionActiveForPaint(t *treeStore, scopeID, committedFocusID NodeID, winActive bool) bool {
	if !winActive || !scopeID.Valid() || !committedFocusID.Valid() || t == nil {
		return false
	}
	scope := resolveSelectionScopeForFocus(t, t.arena.resolve(committedFocusID))
	return scope != nil && scope.id == scopeID
}

func (p *framePipeline) stage1ScopeParticipants(scopeRoot *RenderNode, st *presentRestartState) []*RenderNode {
	if p == nil || p.tree == nil || scopeRoot == nil || st == nil {
		return nil
	}
	if st.attemptScopeCache != nil {
		if cached, ok := st.attemptScopeCache[scopeRoot.id]; ok {
			return cached
		}
	}
	var buf [selectionParticipantsInlineCap]*RenderNode
	parts := collectScopeParticipants(p.tree, scopeRoot, buf[:0])
	cloned := slices.Clone(parts)
	if st.attemptScopeCache == nil {
		st.attemptScopeCache = make(map[NodeID][]*RenderNode)
	}
	st.attemptScopeCache[scopeRoot.id] = cloned
	return cloned
}

// --- Text projection, embed fingerprint, and grapheme snapping ---

func richAltTextFingerprint(tc *textCold, uptoEnd int) uint64 {
	if tc == nil || tc.rich == nil || !tc.rich.hasAltText || uptoEnd <= 0 {
		return 0
	}
	var h maphash.Hash
	h.SetSeed(textSelHashSeed)
	off := 0
	matched := false
	var tmp [16]byte
	for i := range tc.rich.spans {
		sp := tc.rich.spans[i]
		start := off
		end := off + len(sp.text)
		off = end
		if start >= uptoEnd {
			break
		}
		if !sp.hasAltText() {
			continue
		}
		matched = true
		binary.LittleEndian.PutUint64(tmp[0:8], uint64(start))
		binary.LittleEndian.PutUint64(tmp[8:16], uint64(end))
		_, _ = h.Write(tmp[:])
		_, _ = h.WriteString(sp.altText())
		_ = h.WriteByte(0)
	}
	if !matched {
		return 0
	}
	sig := h.Sum64()
	if sig == 0 {
		sig = 1
	}
	return sig
}

func projectTextSelectionSlice(tc *textCold, sa, sb int) string {
	if tc == nil || sa >= sb || sa < 0 || sb > len(tc.content) {
		return ""
	}
	if tc.rich == nil || !tc.rich.hasAltText {
		return tc.content[sa:sb]
	}
	var sbOut strings.Builder
	sbOut.Grow(sb - sa)
	off := 0
	for i := range tc.rich.spans {
		sp := tc.rich.spans[i]
		start := off
		end := off + len(sp.text)
		off = end
		if end <= sa {
			continue
		}
		if start >= sb {
			break
		}
		lo := max(sa, start)
		hi := min(sb, end)
		if lo >= hi {
			continue
		}
		if sp.hasAltText() && sa <= start && end <= sb {
			sbOut.WriteString(sp.altText())
		} else {
			sbOut.WriteString(tc.content[lo:hi])
		}
	}
	return sbOut.String()
}

func makeReadOnlySelectionPoint(n *RenderNode, offset int) readOnlySelectionPoint {
	if n == nil || n.cold == nil || n.cold.text == nil {
		return readOnlySelectionPoint{}
	}
	tc := n.cold.text
	offset = max(0, min(offset, len(tc.content)))
	return readOnlySelectionPoint{
		nodeID:  n.id,
		offset:  offset,
		text:    tc.content,
		embedFP: richAltTextFingerprint(tc, len(tc.content)),
	}
}

func snapOffsetInwardLeft(s string, off int) int {
	off = max(0, min(off, len(s)))
	if off == 0 || off == len(s) {
		return off
	}
	for off > 0 && !utf8.RuneStart(s[off]) {
		off--
	}
	prev := text.PrevGrapheme(s, off)
	next := text.NextGrapheme(s, prev)
	if next == off {
		return off
	}
	return prev
}

func snapOffsetInwardRight(s string, off int) int {
	off = max(0, min(off, len(s)))
	if off == 0 || off == len(s) {
		return off
	}
	for off > 0 && !utf8.RuneStart(s[off]) {
		off--
	}
	prev := text.PrevGrapheme(s, off)
	next := text.NextGrapheme(s, prev)
	if next == off {
		return off
	}
	return next
}

func computeStrictMidMeta(parts []*RenderNode, loIdx, hiIdx int) (ids []NodeID, hash uint64) {
	if loIdx+1 >= hiIdx {
		return nil, 0
	}
	count := hiIdx - loIdx - 1
	ids = make([]NodeID, count)
	var h maphash.Hash
	h.SetSeed(textSelHashSeed)
	var tmp [16]byte
	for i := range count {
		p := parts[loIdx+1+i]
		ids[i] = p.id
		tc := p.cold.text
		binary.LittleEndian.PutUint64(tmp[0:8], uint64(len(tc.content)))
		binary.LittleEndian.PutUint64(tmp[8:16], richAltTextFingerprint(tc, len(tc.content)))
		_, _ = h.Write(tmp[:])
		if p.flags&flagPrivate != 0 {
			_ = h.WriteByte(1)
		} else {
			_ = h.WriteByte(0)
		}
		_, _ = h.WriteString(tc.content)
	}
	return ids, h.Sum64()
}

func strictMidMatches(parts []*RenderNode, loIdx, hiIdx int, prevIDs []NodeID, prevHash uint64) bool {
	if loIdx+1 >= hiIdx {
		return len(prevIDs) == 0
	}
	count := hiIdx - loIdx - 1
	if len(prevIDs) != count {
		return false
	}
	var h maphash.Hash
	h.SetSeed(textSelHashSeed)
	var tmp [16]byte
	for i := range count {
		p := parts[loIdx+1+i]
		if p.id != prevIDs[i] {
			return false
		}
		tc := p.cold.text
		binary.LittleEndian.PutUint64(tmp[0:8], uint64(len(tc.content)))
		binary.LittleEndian.PutUint64(tmp[8:16], richAltTextFingerprint(tc, len(tc.content)))
		_, _ = h.Write(tmp[:])
		if p.flags&flagPrivate != 0 {
			_ = h.WriteByte(1)
		} else {
			_ = h.WriteByte(0)
		}
		_, _ = h.WriteString(tc.content)
	}
	return h.Sum64() == prevHash
}

// --- Stage 1 pure resolution and paint signature ---

type frameTextSelectionInput struct {
	active        bool
	scopeID       NodeID
	anchor        readOnlySelectionPoint
	focus         readOnlySelectionPoint
	strictMidIDs  []NodeID
	strictMidHash uint64
}

func frameTextSelInputFromState(s *readOnlyTextSelectionState) frameTextSelectionInput {
	if s == nil || !s.active {
		return frameTextSelectionInput{}
	}
	return frameTextSelectionInput{
		active:        true,
		scopeID:       s.scopeID,
		anchor:        s.anchor,
		focus:         s.focus,
		strictMidIDs:  s.strictMidIDs,
		strictMidHash: s.strictMidHash,
	}
}

var emptyResolvedTextSelection resolvedFrameTextSelection

func resolveEmptyFrameTextSelection(in frameTextSelectionInput) *resolvedFrameTextSelection {
	if !in.active {
		return &emptyResolvedTextSelection
	}
	return &resolvedFrameTextSelection{
		clearedFromPrior: true,
	}
}

func (p *framePipeline) predictWillFocusEditable(root *RenderNode) bool {
	if p == nil || p.tree == nil || root == nil {
		return false
	}
	if p.verifyOnly {
		if !p.tree.verifyTextSel.active {
			return false
		}
	} else {
		if p.win == nil || p.win.closed {
			return false
		}
		hasLiveDrag := p.win.textSel.drag.active && !p.win.textSel.drag.stale
		if !p.win.textSel.active && !hasLiveDrag {
			return false
		}
	}
	nextFocus, _ := p.predictSettledFocusState(root)
	if !nextFocus.Valid() {
		return false
	}
	n := p.tree.arena.resolve(nextFocus)
	return n != nil && n.flags&flagDead == 0 && n.kind == kindEditableText
}

func (p *framePipeline) predictSettledFocusState(root *RenderNode) (NodeID, bool) {
	if p == nil || p.tree == nil || root == nil {
		return 0, false
	}
	var stackBuf [maxActiveOverlays]overlayFocusEntry
	if p.verifyOnly {
		in := &p.tree.verifyFocusInput
		workStack := append(stackBuf[:0], in.overlayStack...)
		plan := computeFocusSettlementPlan(p.tree, root, in, workStack, p.frameRefID, nil)
		return plan.nextFocus, plan.nextVisible
	}
	if p.win == nil || p.win.closed {
		return 0, false
	}
	in := p.win.focusSettlementInput(p.win.focus.pending)
	workStack := append(stackBuf[:0], in.overlayStack...)
	plan := computeFocusSettlementPlan(p.tree, root, &in, workStack, p.frameRefID, nil)
	return plan.nextFocus, plan.nextVisible
}

func (p *framePipeline) currentStage1TextSelectionInput() (in frameTextSelectionInput, committedFocus NodeID, winActive bool) {
	if p == nil || p.tree == nil {
		return frameTextSelectionInput{}, 0, false
	}
	if p.verifyOnly {
		return p.tree.verifyTextSel, p.tree.verifyFocusInput.startFocus, p.tree.verifyWindowActive
	}
	if p.win == nil {
		return frameTextSelectionInput{}, 0, false
	}
	return frameTextSelInputFromState(&p.win.textSel), p.win.focus.nodeID, p.win.active
}

func (p *framePipeline) resolveFrameTextSelectionForStage1(root *RenderNode, st *presentRestartState) *resolvedFrameTextSelection {
	in, committedFocus, winActive := p.currentStage1TextSelectionInput()
	if root == nil {
		return resolveEmptyFrameTextSelection(in)
	}
	return p.resolveFrameTextSelection(in, st.willFocusEditable, committedFocus, winActive, st)
}

func (p *framePipeline) resolveIdleMainTextSelection() *resolvedFrameTextSelection {
	if p == nil || p.tree == nil {
		return &emptyResolvedTextSelection
	}
	in, committedFocus, winActive := p.currentStage1TextSelectionInput()
	return p.resolveFrameTextSelection(in, false, committedFocus, winActive, nil)
}

func selectionRangeHasSourceBytes(parts []*RenderNode, aIdx, aOff, fIdx, fOff int) bool {
	if aIdx < 0 || fIdx < 0 || aIdx >= len(parts) || fIdx >= len(parts) {
		return false
	}
	if aIdx == fIdx {
		return aOff != fOff
	}
	loIdx, loOff, hiIdx, hiOff := aIdx, aOff, fIdx, fOff
	if aIdx > fIdx {
		loIdx, loOff, hiIdx, hiOff = fIdx, fOff, aIdx, aOff
	}
	if loOff < len(parts[loIdx].cold.text.content) {
		return true
	}
	for i := loIdx + 1; i < hiIdx; i++ {
		if len(parts[i].cold.text.content) > 0 {
			return true
		}
	}
	return hiOff > 0
}

func findParticipantIndex(parts []*RenderNode, id NodeID) int {
	for i, n := range parts {
		if n.id == id {
			return i
		}
	}
	return -1
}

func evolveSingleNodeSelection(
	n *RenderNode,
	anchor, focus readOnlySelectionPoint,
) (nextAnchor, nextFocus readOnlySelectionPoint, evolved, ok bool) {
	tc := n.cold.text
	curText := tc.content
	curFP := richAltTextFingerprint(tc, len(curText))
	if anchor.text != curText || anchor.embedFP != curFP {
		if !strings.HasPrefix(curText, anchor.text) {
			return readOnlySelectionPoint{}, readOnlySelectionPoint{}, false, false
		}
		oldHi := max(anchor.offset, focus.offset)
		if richAltTextFingerprint(tc, len(anchor.text)) != anchor.embedFP {
			return readOnlySelectionPoint{}, readOnlySelectionPoint{}, false, false
		}
		if oldHi > len(curText) {
			return readOnlySelectionPoint{}, readOnlySelectionPoint{}, false, false
		}
		evolved = true
	}
	aOff := anchor.offset
	fOff := focus.offset
	if aOff <= fOff {
		fOff = snapOffsetInwardLeft(curText, fOff)
		aOff = snapOffsetInwardRight(curText, aOff)
		if aOff >= fOff {
			return readOnlySelectionPoint{}, readOnlySelectionPoint{}, false, false
		}
	} else {
		aOff = snapOffsetInwardLeft(curText, aOff)
		fOff = snapOffsetInwardRight(curText, fOff)
		if fOff >= aOff {
			return readOnlySelectionPoint{}, readOnlySelectionPoint{}, false, false
		}
	}
	if aOff != anchor.offset || fOff != focus.offset {
		evolved = true
	}
	nextAnchor = readOnlySelectionPoint{nodeID: n.id, offset: aOff, text: curText, embedFP: curFP}
	nextFocus = readOnlySelectionPoint{nodeID: n.id, offset: fOff, text: curText, embedFP: curFP}
	return nextAnchor, nextFocus, evolved, true
}

func evolveMultiNodeSelection(
	loNode, hiNode *RenderNode,
	loPt, hiPt readOnlySelectionPoint,
) (nextLo, nextHi readOnlySelectionPoint, evolved, ok bool) {
	loTC := loNode.cold.text
	loFP := richAltTextFingerprint(loTC, len(loTC.content))
	if loTC.content != loPt.text || loFP != loPt.embedFP {
		return readOnlySelectionPoint{}, readOnlySelectionPoint{}, false, false
	}
	if loPt.offset < 0 || loPt.offset > len(loTC.content) {
		return readOnlySelectionPoint{}, readOnlySelectionPoint{}, false, false
	}

	hiTC := hiNode.cold.text
	hiCur := hiTC.content
	hiFP := richAltTextFingerprint(hiTC, len(hiCur))
	if hiCur != hiPt.text || hiFP != hiPt.embedFP {
		if !strings.HasPrefix(hiCur, hiPt.text) {
			return readOnlySelectionPoint{}, readOnlySelectionPoint{}, false, false
		}
		if richAltTextFingerprint(hiTC, len(hiPt.text)) != hiPt.embedFP {
			return readOnlySelectionPoint{}, readOnlySelectionPoint{}, false, false
		}
		evolved = true
	}
	hiOff := snapOffsetInwardLeft(hiCur, hiPt.offset)
	if hiOff != hiPt.offset {
		evolved = true
	}
	nextLo = readOnlySelectionPoint{nodeID: loNode.id, offset: loPt.offset, text: loTC.content, embedFP: loFP}
	nextHi = readOnlySelectionPoint{nodeID: hiNode.id, offset: hiOff, text: hiCur, embedFP: hiFP}
	return nextLo, nextHi, evolved, true
}

func appendResolvedSegment(dst []resolvedTextSelectionNodeRange, seg resolvedTextSelectionNodeRange) []resolvedTextSelectionNodeRange {
	if len(dst) >= cap(dst) {
		nextCap := max(cap(dst)*2, selectionSegmentsInlineCap*2)
		grown := make([]resolvedTextSelectionNodeRange, len(dst), nextCap)
		copy(grown, dst)
		dst = grown
	}
	return append(dst, seg)
}

func computeSelectionPaintSig(scopeID NodeID, paintActive bool, segs []resolvedTextSelectionNodeRange) uint64 {
	var h maphash.Hash
	h.SetSeed(textSelHashSeed)
	var tmp [24]byte
	binary.LittleEndian.PutUint64(tmp[0:8], uint64(scopeID))
	if paintActive {
		tmp[8] = 1
	}
	_, _ = h.Write(tmp[:9])
	for i := range segs {
		s := &segs[i]
		if s.start >= s.end {
			continue
		}
		binary.LittleEndian.PutUint64(tmp[0:8], uint64(s.nodeID))
		binary.LittleEndian.PutUint64(tmp[8:16], uint64(s.start))
		binary.LittleEndian.PutUint64(tmp[16:24], uint64(s.end))
		_, _ = h.Write(tmp[:24])
	}
	sig := h.Sum64()
	if sig == 0 {
		sig = 1
	}
	return sig
}

func (p *framePipeline) resolveFrameTextSelection(
	in frameTextSelectionInput,
	willFocusEditable bool,
	committedFocus NodeID,
	winActive bool,
	st *presentRestartState,
) *resolvedFrameTextSelection {
	if !in.active {
		return &emptyResolvedTextSelection
	}
	if willFocusEditable || p == nil || p.tree == nil || !treeHasSelectionScope(p.tree) {
		return &resolvedFrameTextSelection{clearedFromPrior: true}
	}
	scopeRoot := p.tree.arena.resolve(in.scopeID)
	var partBuf [selectionParticipantsInlineCap]*RenderNode
	var parts []*RenderNode
	if st != nil {
		parts = p.stage1ScopeParticipants(scopeRoot, st)
	} else {
		parts = collectScopeParticipants(p.tree, scopeRoot, partBuf[:0])
	}
	if len(parts) == 0 {
		return &resolvedFrameTextSelection{clearedFromPrior: true}
	}
	aIdx := findParticipantIndex(parts, in.anchor.nodeID)
	fIdx := findParticipantIndex(parts, in.focus.nodeID)
	if aIdx < 0 || fIdx < 0 {
		return &resolvedFrameTextSelection{clearedFromPrior: true}
	}

	var nextAnchor, nextFocus readOnlySelectionPoint
	var evolved bool
	loIdx, hiIdx := aIdx, fIdx
	if aIdx == fIdx {
		if len(in.strictMidIDs) != 0 {
			return &resolvedFrameTextSelection{clearedFromPrior: true}
		}
		var ok bool
		nextAnchor, nextFocus, evolved, ok = evolveSingleNodeSelection(parts[aIdx], in.anchor, in.focus)
		if !ok {
			return &resolvedFrameTextSelection{clearedFromPrior: true}
		}
	} else {
		reversed := aIdx > fIdx
		if reversed {
			loIdx, hiIdx = fIdx, aIdx
		}
		if !strictMidMatches(parts, loIdx, hiIdx, in.strictMidIDs, in.strictMidHash) {
			return &resolvedFrameTextSelection{clearedFromPrior: true}
		}
		loPt, hiPt := in.anchor, in.focus
		if reversed {
			loPt, hiPt = in.focus, in.anchor
		}
		nextLo, nextHi, ev, ok := evolveMultiNodeSelection(parts[loIdx], parts[hiIdx], loPt, hiPt)
		if !ok {
			return &resolvedFrameTextSelection{clearedFromPrior: true}
		}
		evolved = ev
		if reversed {
			nextFocus, nextAnchor = nextLo, nextHi
		} else {
			nextAnchor, nextFocus = nextLo, nextHi
		}
	}

	var segBuf [selectionSegmentsInlineCap]resolvedTextSelectionNodeRange
	segs := segBuf[:0]
	var plain strings.Builder
	hasPrivate := false
	for i := loIdx; i <= hiIdx; i++ {
		n := parts[i]
		tc := n.cold.text
		sa, sb := 0, len(tc.content)
		if aIdx == fIdx {
			sa = min(nextAnchor.offset, nextFocus.offset)
			sb = max(nextAnchor.offset, nextFocus.offset)
		} else if i == loIdx {
			if aIdx < fIdx {
				sa = nextAnchor.offset
			} else {
				sa = nextFocus.offset
			}
		} else if i == hiIdx {
			if aIdx < fIdx {
				sb = nextFocus.offset
			} else {
				sb = nextAnchor.offset
			}
		}
		if sa >= sb {
			continue
		}
		priv := n.flags&flagPrivate != 0
		if priv {
			hasPrivate = true
		}
		proj := projectTextSelectionSlice(tc, sa, sb)
		if proj != "" {
			if plain.Len() > 0 {
				plain.WriteByte('\n')
			}
			plain.WriteString(proj)
		}
		segs = appendResolvedSegment(segs, resolvedTextSelectionNodeRange{
			nodeID:           n.id,
			participantIndex: i,
			start:            sa,
			end:              sb,
			full:             sa == 0 && sb == len(tc.content),
			private:          priv,
			text:             proj,
		})
	}
	if len(segs) == 0 {
		return &resolvedFrameTextSelection{clearedFromPrior: true}
	}
	outSegs := slices.Clone(segs)
	paintActive := isTextSelectionActiveForPaint(p.tree, in.scopeID, committedFocus, winActive)
	midIDs, midHash := computeStrictMidMeta(parts, loIdx, hiIdx)
	return &resolvedFrameTextSelection{
		active:          true,
		scopeID:         in.scopeID,
		anchor:          nextAnchor,
		anchorPartIdx:   aIdx,
		anchorPrivate:   parts[aIdx].flags&flagPrivate != 0,
		focus:           nextFocus,
		focusPartIdx:    fIdx,
		focusPrivate:    parts[fIdx].flags&flagPrivate != 0,
		strictMidIDs:    midIDs,
		strictMidHash:   midHash,
		segments:        outSegs,
		plainText:       plain.String(),
		hasPrivate:      hasPrivate,
		paintActive:     paintActive,
		paintSig:        computeSelectionPaintSig(in.scopeID, paintActive, outSegs),
		evolvedBaseline: evolved,
	}
}

func (r *resolvedFrameTextSelection) rangeForNode(id NodeID) (start, end int, paintActive, ok bool) {
	if r == nil || !r.active || !id.Valid() {
		return 0, 0, false, false
	}
	for i := range r.segments {
		s := &r.segments[i]
		if s.nodeID == id && s.start < s.end {
			return s.start, s.end, r.paintActive, true
		}
	}
	return 0, 0, false, false
}

// --- Stage 3 commit & clear (SSOT #2, #6) ---

func (w *Window) clearTextSelection() {
	if w == nil {
		return
	}
	hadActive := w.textSel.active
	hadDrag := w.textSel.drag.active
	w.textSel.resetActive()
	if hadDrag {
		w.textSel.drag.stale = true
	}
	w.input.clearActiveReadOnlySelectionCapture()
	if (hadActive || hadDrag) && w.pipeline != nil {
		w.pipeline.render.visualStale = true
		w.markCursorDirty()
		w.wakeIfNeedsNextFrame()
	}
}

func (w *Window) invalidateLiveReadOnlySelectionDrag() {
	w.textSel.drag.stale = true
	w.input.clearActiveReadOnlySelectionCapture()
}

func (w *Window) evolveLiveReadOnlySelectionDrag() {
	if !w.hasLiveSelectionTree() || !w.textSel.drag.active || w.textSel.drag.stale {
		return
	}
	t := w.pipeline.tree
	d := &w.textSel.drag
	scopeRoot := t.arena.resolve(d.scopeID)
	anchorNode := t.arena.resolve(d.anchorUnitStart.nodeID)
	if !isValidSelectionScopeRoot(t, scopeRoot) || enclosingSelectionScopeRoot(t, anchorNode) != scopeRoot {
		w.invalidateLiveReadOnlySelectionDrag()
		return
	}
	tc := anchorNode.cold.text
	curText := tc.content
	curFP := richAltTextFingerprint(tc, len(curText))
	if d.anchorUnitStart.text == curText && d.anchorUnitStart.embedFP == curFP &&
		d.anchorUnitEnd.text == curText && d.anchorUnitEnd.embedFP == curFP {
		return
	}
	if !strings.HasPrefix(curText, d.anchorUnitStart.text) ||
		richAltTextFingerprint(tc, len(d.anchorUnitStart.text)) != d.anchorUnitStart.embedFP ||
		d.anchorUnitStart.offset < 0 || d.anchorUnitEnd.offset < d.anchorUnitStart.offset || d.anchorUnitEnd.offset > len(curText) {
		w.invalidateLiveReadOnlySelectionDrag()
		return
	}
	if d.anchorUnitStart.offset == d.anchorUnitEnd.offset {
		off := snapOffsetInwardLeft(curText, d.anchorUnitStart.offset)
		if w.textSel.active && w.textSel.scopeID == d.scopeID && w.textSel.anchor.nodeID == anchorNode.id {
			off = w.textSel.anchor.offset
		}
		pt := readOnlySelectionPoint{nodeID: anchorNode.id, offset: off, text: curText, embedFP: curFP}
		d.anchorUnitStart = pt
		d.anchorUnitEnd = pt
		return
	}
	sOff := snapOffsetInwardRight(curText, d.anchorUnitStart.offset)
	eOff := snapOffsetInwardLeft(curText, d.anchorUnitEnd.offset)
	if sOff >= eOff {
		w.invalidateLiveReadOnlySelectionDrag()
		return
	}
	d.anchorUnitStart = readOnlySelectionPoint{nodeID: anchorNode.id, offset: sOff, text: curText, embedFP: curFP}
	d.anchorUnitEnd = readOnlySelectionPoint{nodeID: anchorNode.id, offset: eOff, text: curText, embedFP: curFP}
}

func (w *Window) commitTextSelectionAfterOracle(resolved *resolvedFrameTextSelection, willFocusEditable bool) {
	if w == nil || resolved == nil {
		return
	}
	if resolved.clearedFromPrior {
		w.textSel.resetActive()
		if w.textSel.drag.active {
			w.textSel.drag.stale = true
		}
		w.input.clearActiveReadOnlySelectionCapture()
		return
	}
	if willFocusEditable && w.textSel.drag.active && !w.textSel.drag.stale {
		w.invalidateLiveReadOnlySelectionDrag()
		return
	}
	if resolved.active && resolved.evolvedBaseline && w.textSel.active && w.textSel.scopeID == resolved.scopeID {
		w.textSel.anchor = resolved.anchor
		w.textSel.focus = resolved.focus
		w.textSel.strictMidIDs = resolved.strictMidIDs
		w.textSel.strictMidHash = resolved.strictMidHash
	}
	w.evolveLiveReadOnlySelectionDrag()
}

// --- Public snapshot builder and Cx / Ref programmatic APIs (D4663, D4665) ---

func buildTextSelectionSnapshotFromResolved(t *treeStore, res *resolvedFrameTextSelection) (TextSelectionSnapshot, bool) {
	if res == nil || !res.active {
		return TextSelectionSnapshot{}, false
	}
	var semIDByNode map[NodeID]string
	if t != nil {
		if t.ids.dirty {
			t.rebuildIDIndex()
		}
		semIDByNode = t.ids.semIDByNode
	}
	segs := make([]SelectedTextSegment, len(res.segments))
	for i := range res.segments {
		s := &res.segments[i]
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
	return TextSelectionSnapshot{
		ScopeNodeID:     res.scopeID,
		ScopeSemanticID: semIDByNode[res.scopeID],
		Anchor: TextSelectionEndpoint{
			NodeID:           res.anchor.nodeID,
			SemanticID:       semIDByNode[res.anchor.nodeID],
			ParticipantIndex: res.anchorPartIdx,
			Offset:           res.anchor.offset,
		},
		Focus: TextSelectionEndpoint{
			NodeID:           res.focus.nodeID,
			SemanticID:       semIDByNode[res.focus.nodeID],
			ParticipantIndex: res.focusPartIdx,
			Offset:           res.focus.offset,
		},
		PlainText:  res.plainText,
		Segments:   segs,
		HasPrivate: res.hasPrivate,
	}, true
}

func selectedTextFromSnapshot(snap TextSelectionSnapshot, ok bool, nodeID NodeID) string {
	if !ok || !nodeID.Valid() {
		return ""
	}
	for i := range snap.Segments {
		if snap.Segments[i].NodeID == nodeID {
			return snap.Segments[i].Text
		}
	}
	if snap.ScopeNodeID == nodeID {
		return snap.PlainText
	}
	return ""
}

func validateUTF8Boundary(s string, offset int) error {
	if offset < 0 || offset > len(s) {
		return fmt.Errorf("%w: offset %d out of range [0,%d]", errInvalidSelectionBoundary, offset, len(s))
	}
	if offset > 0 && offset < len(s) && !utf8.RuneStart(s[offset]) {
		return fmt.Errorf("%w: offset %d is not a UTF-8 rune boundary", errInvalidSelectionBoundary, offset)
	}
	return nil
}

func (w *Window) setReadOnlyTextSelectionProgrammatic(scopeNodeID NodeID, anchor, focus TextSelectionBoundary) {
	if !w.hasLiveSelectionTree() {
		return
	}
	t := w.pipeline.tree
	if !scopeNodeID.Valid() {
		w.reportWindowError(fmt.Errorf("%w: zero NodeID", errInvalidSelectionScope))
		return
	}
	scopeRoot := t.arena.resolve(scopeNodeID)
	if !isValidSelectionScopeRoot(t, scopeRoot) {
		w.reportWindowError(fmt.Errorf("%w: node %d", errInvalidSelectionScope, scopeNodeID))
		return
	}
	var partBuf [selectionParticipantsInlineCap]*RenderNode
	parts := collectScopeParticipants(t, scopeRoot, partBuf[:0])
	aIdx := findParticipantIndex(parts, anchor.NodeID)
	fIdx := findParticipantIndex(parts, focus.NodeID)
	if aIdx < 0 || fIdx < 0 {
		w.reportWindowError(fmt.Errorf("%w: endpoint not participating in scope %d", errInvalidSelectionBoundary, scopeNodeID))
		return
	}
	aText := parts[aIdx].cold.text.content
	fText := parts[fIdx].cold.text.content
	if err := validateUTF8Boundary(aText, anchor.Offset); err != nil {
		w.reportWindowError(err)
		return
	}
	if err := validateUTF8Boundary(fText, focus.Offset); err != nil {
		w.reportWindowError(err)
		return
	}
	aSnap := snapToGraphemeBoundary(aText, anchor.Offset)
	fSnap := snapToGraphemeBoundary(fText, focus.Offset)
	if !selectionRangeHasSourceBytes(parts, aIdx, aSnap, fIdx, fSnap) {
		w.clearTextSelection()
		return
	}
	aPt := makeReadOnlySelectionPoint(parts[aIdx], aSnap)
	fPt := makeReadOnlySelectionPoint(parts[fIdx], fSnap)
	w.input.clearActiveReadOnlySelectionCapture()
	w.applyReadOnlySelectionEndpointsWithParts(scopeRoot, parts, aPt, fPt, text.AffinityStrong, false)
}

func (w *Window) selectAllTextProgrammatic(scopeNodeID NodeID) {
	if !w.hasLiveSelectionTree() {
		return
	}
	t := w.pipeline.tree
	if !scopeNodeID.Valid() {
		w.reportWindowError(fmt.Errorf("%w: zero NodeID", errInvalidSelectionScope))
		return
	}
	scopeRoot := t.arena.resolve(scopeNodeID)
	if !isValidSelectionScopeRoot(t, scopeRoot) {
		w.reportWindowError(fmt.Errorf("%w: node %d", errInvalidSelectionScope, scopeNodeID))
		return
	}
	var partBuf [selectionParticipantsInlineCap]*RenderNode
	parts := collectScopeParticipants(t, scopeRoot, partBuf[:0])
	if len(parts) == 0 {
		w.reportWindowError(fmt.Errorf("%w: scope %d has no selectable text", errInvalidSelectionScope, scopeNodeID))
		return
	}
	w.input.clearActiveReadOnlySelectionCapture()
	w.selectAllInScopeWithParts(scopeRoot, parts)
}

func lookupRefInWindow(w *Window, r *Ref) (NodeID, error) {
	if r == nil {
		return 0, fmt.Errorf("%w: nil Ref", errInvalidSelectionScope)
	}
	if w == nil || w.pipeline == nil || w.pipeline.tree == nil {
		return 0, errors.New("core: window has no tree")
	}
	id := w.pipeline.tree.refs[r]
	if !id.Valid() {
		return 0, fmt.Errorf("%w: unbound Ref", errInvalidSelectionScope)
	}
	return id, nil
}

// TextSelectionSnapshot returns a cloned snapshot of the active read-only text
// selection for cx's window, or (zero, false) when no selection is active.
func (cx *Cx) TextSelectionSnapshot() (TextSelectionSnapshot, bool) {
	if !checkFocusQueryAllowed(cx, "Cx.TextSelectionSnapshot") {
		return TextSelectionSnapshot{}, false
	}
	if cx.win.pipeline == nil {
		return TextSelectionSnapshot{}, false
	}
	res := cx.win.pipeline.resolveIdleMainTextSelection()
	return buildTextSelectionSnapshotFromResolved(cx.win.pipeline.tree, res)
}

// SelectedText returns the projected selected text for nodeID (either a
// participating text node's selected slice or the active scope root's full
// PlainText), or "" when nodeID is not part of the active selection.
func (cx *Cx) SelectedText(nodeID NodeID) string {
	if !checkFocusQueryAllowed(cx, "Cx.SelectedText") || !nodeID.Valid() || cx.win.pipeline == nil {
		return ""
	}
	res := cx.win.pipeline.resolveIdleMainTextSelection()
	snap, ok := buildTextSelectionSnapshotFromResolved(cx.win.pipeline.tree, res)
	return selectedTextFromSnapshot(snap, ok, nodeID)
}

// SelectAllText selects all participating text inside scopeNodeID.
func (cx *Cx) SelectAllText(scopeNodeID NodeID) {
	if w := resolveFocusWriteWindow(cx, "Cx.SelectAllText"); w != nil {
		w.selectAllTextProgrammatic(scopeNodeID)
	}
}

// ClearTextSelection clears the active read-only text selection on cx's window.
func (cx *Cx) ClearTextSelection() {
	if w := resolveFocusWriteWindow(cx, "Cx.ClearTextSelection"); w != nil {
		w.clearTextSelection()
	}
}

// SetReadOnlyTextSelection sets the active read-only text selection within
// scopeNodeID using structured UTF-8 byte endpoints (D4663 #S3).
func (cx *Cx) SetReadOnlyTextSelection(scopeNodeID NodeID, anchor, focus TextSelectionBoundary) {
	if w := resolveFocusWriteWindow(cx, "Cx.SetReadOnlyTextSelection"); w != nil {
		w.setReadOnlyTextSelectionProgrammatic(scopeNodeID, anchor, focus)
	}
}

// SelectedText returns the projected selected text for the node bound to r.
func (r *Ref) SelectedText(cx *Cx) string {
	if !checkFocusQueryAllowed(cx, "Ref.SelectedText") || r == nil || cx.win.pipeline == nil || cx.win.pipeline.tree == nil {
		return ""
	}
	id := cx.win.pipeline.tree.refs[r]
	if !id.Valid() {
		return ""
	}
	res := cx.win.pipeline.resolveIdleMainTextSelection()
	snap, ok := buildTextSelectionSnapshotFromResolved(cx.win.pipeline.tree, res)
	return selectedTextFromSnapshot(snap, ok, id)
}

// SelectAllText selects all participating text inside the scope bound to r.
func (r *Ref) SelectAllText(cx *Cx) {
	w := resolveFocusWriteWindow(cx, "Ref.SelectAllText")
	if w == nil {
		return
	}
	id, err := lookupRefInWindow(w, r)
	if err != nil {
		w.reportWindowError(err)
		return
	}
	w.selectAllTextProgrammatic(id)
}

// ClearTextSelection clears the active read-only text selection (or live drag)
// ONLY if it belongs to the scope bound to r; cross-scope calls are a no-op.
func (r *Ref) ClearTextSelection(cx *Cx) {
	w := resolveFocusWriteWindow(cx, "Ref.ClearTextSelection")
	if w == nil || r == nil || w.pipeline == nil || w.pipeline.tree == nil {
		return
	}
	id := w.pipeline.tree.refs[r]
	if !id.Valid() || !w.hasActiveSelectionOrDragForScope(id) {
		return
	}
	w.clearTextSelection()
}

// SetReadOnlyTextSelection sets the active read-only text selection within the
// scope bound to r using structured UTF-8 byte endpoints (D4663 #S3).
func (r *Ref) SetReadOnlyTextSelection(cx *Cx, anchor, focus TextSelectionBoundary) {
	w := resolveFocusWriteWindow(cx, "Ref.SetReadOnlyTextSelection")
	if w == nil {
		return
	}
	id, err := lookupRefInWindow(w, r)
	if err != nil {
		w.reportWindowError(err)
		return
	}
	w.setReadOnlyTextSelectionProgrammatic(id, anchor, focus)
}

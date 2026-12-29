package core

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/maphash"
	"math"
	"runtime"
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
	active        bool
	scopeID       NodeID
	anchor        readOnlySelectionPoint
	focus         readOnlySelectionPoint
	strictMidIDs  []NodeID
	strictMidHash uint64
	hasGoalX      bool
	goalXPx       float32
	copyInFlight  bool
	drag          readOnlySelectionDrag
}

type pendingReadOnlyLink struct {
	active           bool
	owningBtn        PointerButton
	scopeID          NodeID
	linkID           NodeID
	startPos         Point
	clicks           int
	crossedThreshold bool
}

type selScopeCacheEntry struct {
	scopeID       NodeID
	selTopoGen    uint64
	scrollGeomGen uint64
	participants  []*RenderNode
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
		if ic.onClick != nil || ic.onDrag != nil || !isEmptyActionCall(ic.actionCall) {
			return true
		}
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

func isValidSelectionScopeRoot(t *treeStore, n *RenderNode) bool {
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
			if isValidSelectionScopeRoot(t, cur) {
				return cur
			}
			return nil
		}
		if cur.flags&flagSelectionExcluded != 0 {
			break
		}
		if cur != textNode && (cur.kind == kindEditableText || cur.kind == kindCanvas || nodeHasSelectionBlockingInteraction(cur)) {
			break
		}
	}
	if standalone && isValidSelectionScopeRoot(t, textNode) {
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

func (p *framePipeline) cachedScopeParticipants(scopeRoot *RenderNode, st *presentRestartState) []*RenderNode {
	if p == nil || p.tree == nil || scopeRoot == nil {
		return nil
	}
	if st != nil {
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
	c := &p.selScopeCache
	if c.scopeID == scopeRoot.id &&
		c.selTopoGen == p.tree.selTopoGen &&
		c.scrollGeomGen == p.tree.scrollGeomGen {
		return c.participants
	}
	var buf [selectionParticipantsInlineCap]*RenderNode
	parts := collectScopeParticipants(p.tree, scopeRoot, buf[:0])
	cloned := slices.Clone(parts)
	*c = selScopeCacheEntry{
		scopeID:       scopeRoot.id,
		selTopoGen:    p.tree.selTopoGen,
		scrollGeomGen: p.tree.scrollGeomGen,
		participants:  cloned,
	}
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
		binary.LittleEndian.PutUint64(tmp[0:8], uint64(start))
		binary.LittleEndian.PutUint64(tmp[8:16], uint64(end))
		_, _ = h.Write(tmp[:])
		_, _ = h.WriteString(sp.altText())
		_ = h.WriteByte(0)
	}
	return h.Sum64()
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

func (p *framePipeline) predictWillFocusEditable(root *RenderNode, st *presentRestartState) bool {
	if p == nil || p.tree == nil || root == nil {
		return false
	}
	var nextFocus NodeID
	if p.verifyOnly {
		if !p.tree.verifyTextSel.active {
			return false
		}
		resolveRef := func(r *Ref) NodeID {
			return p.resolvePendingRef(r, st, nil)
		}
		var stackBuf [maxActiveOverlays]overlayFocusEntry
		workStack := append(stackBuf[:0], p.tree.verifyFocusInput.overlayStack...)
		plan := computeFocusSettlementPlan(p.tree, root, &p.tree.verifyFocusInput, workStack, resolveRef, nil)
		nextFocus = plan.nextFocus
	} else {
		if p.win == nil || p.win.closed || !p.win.textSel.active {
			return false
		}
		nextFocus = p.predictSettledFocus(root, st)
	}
	if !nextFocus.Valid() {
		return false
	}
	n := p.tree.arena.resolve(nextFocus)
	return n != nil && n.flags&flagDead == 0 && n.kind == kindEditableText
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
	parts := p.cachedScopeParticipants(scopeRoot, st)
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
	w.textSel.active = false
	w.textSel.scopeID = 0
	w.textSel.anchor = readOnlySelectionPoint{}
	w.textSel.focus = readOnlySelectionPoint{}
	w.textSel.strictMidIDs = nil
	w.textSel.strictMidHash = 0
	w.textSel.hasGoalX = false
	w.textSel.goalXPx = 0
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

func (w *Window) commitTextSelectionAfterOracle(resolved *resolvedFrameTextSelection) {
	if w == nil || resolved == nil {
		return
	}
	if resolved.clearedFromPrior {
		w.textSel.active = false
		w.textSel.scopeID = 0
		w.textSel.anchor = readOnlySelectionPoint{}
		w.textSel.focus = readOnlySelectionPoint{}
		w.textSel.strictMidIDs = nil
		w.textSel.strictMidHash = 0
		w.textSel.hasGoalX = false
		w.textSel.goalXPx = 0
		if w.textSel.drag.active {
			w.textSel.drag.stale = true
		}
		w.input.clearActiveReadOnlySelectionCapture()
		return
	}
	if resolved.active && resolved.evolvedBaseline && w.textSel.active && w.textSel.scopeID == resolved.scopeID {
		w.textSel.anchor = resolved.anchor
		w.textSel.focus = resolved.focus
		w.textSel.strictMidIDs = resolved.strictMidIDs
		w.textSel.strictMidHash = resolved.strictMidHash
	}
}

// --- Content coordinate geometry, clip checks, and continuous hit-testing ---

func nodeScrollShiftFromAncestors(t *treeStore, n *RenderNode, scale float32) Point {
	if t == nil || n == nil {
		return Point{}
	}
	s := normalizeScale(scale)
	var shift Point
	for cur := n.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.flags&flagScrollable != 0 {
			if sc := cur.scrollCold(); sc != nil {
				shift = shift.Add(sc.presentedScrollShift(s))
			}
		}
	}
	return shift
}

func pointInNodeRoundedAndClips(t *treeStore, target *RenderNode, winPos Point, scale float32) (contentPt Point, inside bool) {
	if t == nil || target == nil {
		return Point{}, false
	}
	var pathBuf [16]*RenderNode
	path := pathBuf[:0]
	for cur := target; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		path = append(path, cur)
	}
	s := normalizeScale(scale)
	curPt := winPos
	for i := len(path) - 1; i >= 0; i-- {
		cur := path[i]
		if cur != target {
			if cur.flags&flagClips != 0 && !hitInnerClip(cur, curPt) {
				return Point{}, false
			}
			if cur.flags&flagScrollable != 0 {
				if sc := cur.scrollCold(); sc != nil {
					curPt = curPt.Add(sc.presentedScrollShift(s))
				}
			}
			continue
		}
		rs, _ := cur.effectiveResolvedStyle()
		radii := resolvedRadii(rs, cur.effectiveLayoutDir())
		if !pointInRoundedRect(cur.bounds, radii, curPt) {
			return curPt, false
		}
		return curPt, true
	}
	return curPt, false
}

func textSelectionLineRectsInContentCoords(n *RenderNode, sa, sb int, scale float32, dst []Rect) []Rect {
	if n == nil || n.cold == nil || n.cold.text == nil || sa >= sb {
		return dst
	}
	tc := n.cold.text
	if tc.para == nil || tc.redacted {
		return dst
	}
	scale = normalizeScale(scale)
	invScale := 1 / scale
	contentX, contentY, availW := textContentBox(n)
	var extBuf [8]text.Extent
	for li := range tc.para.Lines {
		line := &tc.para.Lines[li]
		if line.End <= sa || line.Start >= sb {
			continue
		}
		ls := max(sa, line.Start)
		le := min(sb, line.End)
		if ls >= le {
			continue
		}
		originX, lineTop, lineH, _ := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
		exts := line.AppendRangeExtents(extBuf[:0], ls, le)
		for _, ex := range exts {
			w := (ex.Right - ex.Left) * invScale
			if w <= 0 || lineH <= 0 {
				continue
			}
			dst = append(dst, Rect{
				X:      originX + ex.Left*invScale,
				Y:      lineTop,
				Width:  w,
				Height: lineH,
			})
		}
	}
	return dst
}

type textLineHitResult struct {
	node   *RenderNode
	offset int
	found  bool
}

func hitTestTextNodeLines(
	p *framePipeline,
	n *RenderNode,
	contentPt Point,
	visContentBox Rect,
	scale float32,
) (offset int, dy, dx float32, ok bool) {
	if n == nil || n.cold == nil || n.cold.text == nil || n.cold.text.redacted {
		return 0, 0, 0, false
	}
	tc := n.cold.text
	if tc.para == nil {
		p.ensureTextParagraphForBounds(n, scale)
	}
	para := tc.para
	if para == nil {
		return 0, 0, 0, false
	}
	scale = normalizeScale(scale)
	invScale := 1 / scale
	contentX, contentY, availW := textContentBox(n)
	if len(para.Lines) == 0 {
		dy = axisDist(contentPt.Y, visContentBox.Y, visContentBox.Y+visContentBox.Height)
		dx = axisDist(contentPt.X, visContentBox.X, visContentBox.X+visContentBox.Width)
		return 0, dy, dx, true
	}
	bestDY := float32(math.Inf(1))
	bestDX := float32(math.Inf(1))
	bestLineIdx := -1
	var bestOriginX float32
	for li := range para.Lines {
		line := &para.Lines[li]
		originX, lineTop, lineH, _ := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
		lineW := line.Width * invScale
		lineRect := Rect{X: originX, Y: lineTop, Width: max(lineW, 1), Height: max(lineH, 1)}
		if !visContentBox.Empty() && lineRect.Intersect(visContentBox).Empty() {
			continue
		}
		curDY := axisDist(contentPt.Y, lineTop, lineTop+lineH)
		curDX := axisDist(contentPt.X, originX, originX+lineW)
		if curDY < bestDY || (curDY == bestDY && curDX < bestDX) {
			bestDY = curDY
			bestDX = curDX
			bestLineIdx = li
			bestOriginX = originX
		}
	}
	if bestLineIdx < 0 {
		return 0, 0, 0, false
	}
	line := &para.Lines[bestLineIdx]
	lineLocalPhysX := (contentPt.X - bestOriginX) * scale
	off, _ := line.IndexAtX(lineLocalPhysX)
	return off, bestDY, bestDX, true
}

func axisDist(v, lo, hi float32) float32 {
	if v < lo {
		return lo - v
	}
	if v > hi {
		return v - hi
	}
	return 0
}

func (p *framePipeline) hitTestScopeParticipants(scopeRoot *RenderNode, winPos Point) textLineHitResult {
	if p == nil || p.tree == nil || scopeRoot == nil {
		return textLineHitResult{}
	}
	t := p.tree
	parts := p.cachedScopeParticipants(scopeRoot, nil)
	if len(parts) == 0 {
		return textLineHitResult{}
	}
	scale := normalizeScale(t.presentedScale)

	// Pass 1: direct hit inside a participant's rounded bounds and all ancestor clips.
	for _, part := range parts {
		contentPt, inside := pointInNodeRoundedAndClips(t, part, winPos, scale)
		if !inside {
			continue
		}
		shift := nodeScrollShiftFromAncestors(t, part, scale)
		visWin := nodeWindowVisibleRect(t, part)
		if visWin.Empty() {
			continue
		}
		visContent := shiftRect(visWin, shift.X, shift.Y)
		if off, _, _, ok := hitTestTextNodeLines(p, part, contentPt, visContent, scale); ok {
			return textLineHitResult{node: part, offset: off, found: true}
		}
	}

	// Pass 2: continuous nearest visible line projection across gaps and margins.
	bestDY := float32(math.Inf(1))
	bestDX := float32(math.Inf(1))
	var best textLineHitResult
	for _, part := range parts {
		visWin := nodeWindowVisibleRect(t, part)
		if visWin.Empty() {
			continue
		}
		shift := nodeScrollShiftFromAncestors(t, part, scale)
		contentPt := winPos.Add(shift)
		visContent := shiftRect(visWin, shift.X, shift.Y)
		off, dy, dx, ok := hitTestTextNodeLines(p, part, contentPt, visContent, scale)
		if !ok {
			continue
		}
		if !best.found || dy < bestDY || (dy == bestDY && dx < bestDX) {
			bestDY = dy
			bestDX = dx
			best = textLineHitResult{node: part, offset: off, found: true}
		}
	}
	return best
}

// --- Unit selection helpers (UAX #29 word & paragraph) ---

func wordBoundsAtOffset(s string, off int) (start, end int) {
	if len(s) == 0 {
		return 0, 0
	}
	off = max(0, min(off, len(s)))
	if off == len(s) {
		off = text.PrevGrapheme(s, off)
	}
	ws, we, _ := text.WordAround(s, off)
	return ws, we
}

func paragraphBoundsAtOffset(s string, off int) (start, end int) {
	if len(s) == 0 {
		return 0, 0
	}
	off = max(0, min(off, len(s)))
	start = off
	for start > 0 && s[start-1] != '\n' {
		start--
	}
	end = off
	for end < len(s) && s[end] != '\n' {
		end++
	}
	return start, end
}

func selectionUnitBounds(n *RenderNode, off int, unit readOnlySelectUnit) (start, end int) {
	if n == nil || n.cold == nil || n.cold.text == nil {
		return 0, 0
	}
	s := n.cold.text.content
	switch unit {
	case roSelectWord:
		return wordBoundsAtOffset(s, off)
	case roSelectParagraph:
		return paragraphBoundsAtOffset(s, off)
	default:
		off = max(0, min(off, len(s)))
		return off, off
	}
}

func compareParticipantOrder(parts []*RenderNode, aID NodeID, aOff int, bID NodeID, bOff int) int {
	ai := findParticipantIndex(parts, aID)
	bi := findParticipantIndex(parts, bID)
	if ai != bi {
		if ai < bi {
			return -1
		}
		return 1
	}
	if aOff < bOff {
		return -1
	}
	if aOff > bOff {
		return 1
	}
	return 0
}

func (w *Window) applyReadOnlySelectionEndpoints(scopeRoot *RenderNode, anchor, focus readOnlySelectionPoint) {
	if w == nil || w.pipeline == nil || w.pipeline.tree == nil || scopeRoot == nil {
		return
	}
	parts := w.pipeline.cachedScopeParticipants(scopeRoot, nil)
	aIdx := findParticipantIndex(parts, anchor.nodeID)
	fIdx := findParticipantIndex(parts, focus.nodeID)
	if aIdx < 0 || fIdx < 0 {
		w.clearTextSelection()
		return
	}
	if aIdx == fIdx && anchor.offset == focus.offset {
		w.textSel.active = false
		w.textSel.scopeID = 0
		w.textSel.anchor = readOnlySelectionPoint{}
		w.textSel.focus = readOnlySelectionPoint{}
		w.textSel.strictMidIDs = nil
		w.textSel.strictMidHash = 0
		w.textSel.hasGoalX = false
		w.textSel.goalXPx = 0
		w.pipeline.render.visualStale = true
		w.wakeIfNeedsNextFrame()
		return
	}
	loIdx, hiIdx := min(aIdx, fIdx), max(aIdx, fIdx)
	midIDs, midHash := computeStrictMidMeta(parts, loIdx, hiIdx)
	w.textSel.active = true
	w.textSel.scopeID = scopeRoot.id
	w.textSel.anchor = anchor
	w.textSel.focus = focus
	w.textSel.strictMidIDs = midIDs
	w.textSel.strictMidHash = midHash
	w.textSel.hasGoalX = false
	w.textSel.goalXPx = 0
	w.pipeline.render.visualStale = true
	w.wakeIfNeedsNextFrame()
}

func (w *Window) updateReadOnlySelectionDragAt(winPos Point) {
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil {
		return
	}
	d := &w.textSel.drag
	if !d.active || d.stale {
		return
	}
	d.lastWinPos = winPos
	scopeRoot := w.pipeline.tree.arena.resolve(d.scopeID)
	if !isValidSelectionScopeRoot(w.pipeline.tree, scopeRoot) {
		d.stale = true
		w.clearTextSelection()
		return
	}
	hit := w.pipeline.hitTestScopeParticipants(scopeRoot, winPos)
	if !hit.found {
		return
	}
	parts := w.pipeline.cachedScopeParticipants(scopeRoot, nil)
	if d.unit == roSelectChar {
		focus := makeReadOnlySelectionPoint(hit.node, hit.offset)
		w.applyReadOnlySelectionEndpoints(scopeRoot, d.anchorUnitStart, focus)
		return
	}
	uStart, uEnd := selectionUnitBounds(hit.node, hit.offset, d.unit)
	cmpStart := compareParticipantOrder(parts, hit.node.id, uStart, d.anchorUnitStart.nodeID, d.anchorUnitStart.offset)
	cmpEnd := compareParticipantOrder(parts, hit.node.id, uEnd, d.anchorUnitEnd.nodeID, d.anchorUnitEnd.offset)
	if cmpStart < 0 {
		focus := makeReadOnlySelectionPoint(hit.node, uStart)
		w.applyReadOnlySelectionEndpoints(scopeRoot, d.anchorUnitEnd, focus)
		return
	}
	if cmpEnd > 0 {
		focus := makeReadOnlySelectionPoint(hit.node, uEnd)
		w.applyReadOnlySelectionEndpoints(scopeRoot, d.anchorUnitStart, focus)
		return
	}
	w.applyReadOnlySelectionEndpoints(scopeRoot, d.anchorUnitStart, d.anchorUnitEnd)
}

// --- Pointer arbitration & cursor participation ---

type readOnlyDownProbe struct {
	won       bool
	isLink    bool
	blankHit  bool
	scopeID   NodeID
	linkID    NodeID
	textID    NodeID
	clickKey  NodeID
	scopeNode *RenderNode
}

func (r *inputRouter) probeReadOnlySelectionDown(chain []NodeID, ev PointerEvent) readOnlyDownProbe {
	t := r.tree()
	if t == nil || len(chain) == 0 || !treeHasSelectionScope(t) {
		return readOnlyDownProbe{}
	}
	leaf := t.arena.resolve(chain[len(chain)-1])
	if leaf == nil {
		return readOnlyDownProbe{}
	}
	if leaf.kind == kindTextLink {
		scope := enclosingSelectionScopeRoot(t, leaf)
		if scope == nil {
			return readOnlyDownProbe{}
		}
		return readOnlyDownProbe{
			won:       true,
			isLink:    true,
			scopeID:   scope.id,
			linkID:    leaf.id,
			textID:    leaf.parentPtr.id,
			clickKey:  leaf.id,
			scopeNode: scope,
		}
	}
	if leaf.kind == kindText {
		scope := enclosingSelectionScopeRoot(t, leaf)
		if scope == nil {
			return readOnlyDownProbe{}
		}
		return readOnlyDownProbe{
			won:       true,
			scopeID:   scope.id,
			textID:    leaf.id,
			clickKey:  scope.id,
			scopeNode: scope,
		}
	}
	// Check whether the click landed on blank background inside a SelectionScope.
	for _, id := range slices.Backward(chain) {
		n := t.arena.resolve(id)
		if n == nil || n.isOverlayHost() {
			break
		}
		if n.flags&flagSelectionScope != 0 {
			if isValidSelectionScopeRoot(t, n) {
				return readOnlyDownProbe{
					blankHit:  true,
					scopeID:   n.id,
					clickKey:  n.id,
					scopeNode: n,
				}
			}
			return readOnlyDownProbe{}
		}
		if n.flags&flagSelectionExcluded != 0 || n.kind == kindEditableText || n.kind == kindCanvas || nodeHasSelectionBlockingInteraction(n) {
			return readOnlyDownProbe{}
		}
	}
	return readOnlyDownProbe{}
}

func (r *inputRouter) redirectDefaultPointerFocusToScope(scopeID NodeID, seqBefore uint64) {
	if r == nil || r.win == nil || !scopeID.Valid() {
		return
	}
	t := r.tree()
	if t == nil || !canReceiveFocus(t, t.arena.resolve(scopeID)) {
		return
	}
	f := &r.win.focus
	// Only override if no programmatic focus ran before or during pointer down,
	// or if applyDefaultPointerFocus just queued a pointer focus on a descendant.
	if f.pendingSeq == seqBefore {
		if f.nodeID == scopeID && !f.focusVisible {
			return
		}
		r.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourcePointer, nodeID: scopeID, visible: false})
		return
	}
	if f.pending.source == focusSourcePointer && f.pending.kind == focusIntentNode && f.pending.nodeID != scopeID {
		r.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourcePointer, nodeID: scopeID, visible: false})
	}
}

func (r *inputRouter) beginReadOnlySelectionCapture(
	sess *pointerSession,
	btnIdx int,
	ev PointerEvent,
	ro readOnlyDownProbe,
	seqBefore uint64,
) {
	r.redirectDefaultPointerFocusToScope(ro.scopeID, seqBefore)
	r.cancelDownNotifiedForReadOnlyCapture(sess, btnIdx, ev.Button, ev.Position)
	if r.win.textSel.drag.active {
		return
	}
	if sess.drag.state == dragPending {
		sess.drag = pointerDrag{}
	}
	r.nextCaptureGen++
	gen := r.nextCaptureGen
	sess.capture = pointerCapture{
		kind:      captureReadOnlySelection,
		targetID:  ro.scopeID,
		owningBtn: ev.Button,
		gen:       gen,
	}
	r.win.markCursorDirty()
	if r.win.scroll.hover.matchesPointer(sess.id, sess.typ) {
		r.clearScrollbarHover(r.tree(), true)
	}

	hit := r.win.pipeline.hitTestScopeParticipants(ro.scopeNode, ev.Position)
	unit := roSelectChar
	if !ev.Modifiers.Shift() {
		switch {
		case ev.Clicks >= 3:
			unit = roSelectParagraph
		case ev.Clicks == 2:
			unit = roSelectWord
		default:
			unit = roSelectChar
		}
	}
	drag := readOnlySelectionDrag{
		active:      true,
		gen:         gen,
		pointerID:   sess.id,
		pointerType: sess.typ,
		scopeID:     ro.scopeID,
		unit:        unit,
		lastWinPos:  ev.Position,
		clickKey:    ro.clickKey,
		clicks:      ev.Clicks,
		startPos:    ev.Position,
	}
	if !hit.found {
		r.win.textSel.drag = drag
		return
	}
	if ev.Modifiers.Shift() && r.win.textSel.active && r.win.textSel.scopeID == ro.scopeID {
		drag.unit = roSelectChar
		drag.anchorUnitStart = r.win.textSel.anchor
		drag.anchorUnitEnd = r.win.textSel.anchor
		r.win.textSel.drag = drag
		focus := makeReadOnlySelectionPoint(hit.node, hit.offset)
		r.win.applyReadOnlySelectionEndpoints(ro.scopeNode, drag.anchorUnitStart, focus)
		return
	}
	uStart, uEnd := selectionUnitBounds(hit.node, hit.offset, unit)
	drag.anchorUnitStart = makeReadOnlySelectionPoint(hit.node, uStart)
	drag.anchorUnitEnd = makeReadOnlySelectionPoint(hit.node, uEnd)
	r.win.textSel.drag = drag
	r.win.applyReadOnlySelectionEndpoints(ro.scopeNode, drag.anchorUnitStart, drag.anchorUnitEnd)
}

func (r *inputRouter) promotePendingReadOnlyLink(sess *pointerSession, ev PointerEvent) bool {
	if sess == nil || !sess.pendingReadOnlyLink.active {
		return false
	}
	pl := sess.pendingReadOnlyLink
	sess.pendingReadOnlyLink = pendingReadOnlyLink{}
	mask, ok := pl.owningBtn.Mask()
	if !ok || sess.downButtons&mask == 0 || r.win.textSel.drag.active {
		return false
	}
	t := r.tree()
	if t == nil {
		return false
	}
	scopeNode := t.arena.resolve(pl.scopeID)
	if !isValidSelectionScopeRoot(t, scopeNode) {
		return false
	}
	btnIdx, validBtn := buttonIndex(pl.owningBtn)
	if validBtn {
		press := &sess.presses[btnIdx]
		oldTarget := press.targetID
		press.active = false
		press.targetID = 0
		press.clickKey = 0
		press.startPos = Point{}
		press.clicks = 0
		press.clickEligible = false
		if oldTarget.Valid() {
			r.syncInteractionFlags(oldTarget)
		}
		r.cancelDownNotifiedForReadOnlyCapture(sess, btnIdx, pl.owningBtn, ev.Position)
	}
	if sess.drag.state == dragPending {
		sess.drag = pointerDrag{}
	}
	if canReceiveFocus(t, scopeNode) {
		r.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourcePointer, nodeID: scopeNode.id, visible: false})
	}
	r.nextCaptureGen++
	gen := r.nextCaptureGen
	sess.capture = pointerCapture{
		kind:      captureReadOnlySelection,
		targetID:  pl.scopeID,
		owningBtn: pl.owningBtn,
		gen:       gen,
	}
	r.win.markCursorDirty()
	if r.win.scroll.hover.matchesPointer(sess.id, sess.typ) {
		r.clearScrollbarHover(t, true)
	}
	hit := r.win.pipeline.hitTestScopeParticipants(scopeNode, pl.startPos)
	if !hit.found {
		hit = r.win.pipeline.hitTestScopeParticipants(scopeNode, ev.Position)
	}
	var anchorPt readOnlySelectionPoint
	if hit.found {
		anchorPt = makeReadOnlySelectionPoint(hit.node, hit.offset)
	}
	r.win.textSel.drag = readOnlySelectionDrag{
		active:           true,
		gen:              gen,
		pointerID:        sess.id,
		pointerType:      sess.typ,
		scopeID:          pl.scopeID,
		unit:             roSelectChar,
		anchorUnitStart:  anchorPt,
		anchorUnitEnd:    anchorPt,
		lastWinPos:       ev.Position,
		crossedThreshold: true,
		clickKey:         pl.linkID,
		clicks:           pl.clicks,
		startPos:         pl.startPos,
	}
	if hit.found {
		r.win.updateReadOnlySelectionDragAt(ev.Position)
	}
	return true
}

func (r *inputRouter) hasMultiClickTarget(t *treeStore, n *RenderNode) bool {
	if nodeClickPressStillActive(t, n) {
		return true
	}
	if t == nil || n == nil {
		return false
	}
	if isValidSelectionScopeRoot(t, n) {
		return true
	}
	return n.kind == kindTextLink && nodeEligibleForPointer(t, n)
}

func nodeParticipatesInReadOnlySelection(t *treeStore, n *RenderNode) bool {
	if t == nil || n == nil || n.kind != kindText || !treeHasSelectionScope(t) {
		return false
	}
	return enclosingSelectionScopeRoot(t, n) != nil
}

// --- Soft-line geometry for semantic scroll reveal and keyboard navigation ---

func textSoftLineIndexForOffset(para *text.Paragraph, offset int, affinity text.Affinity) int {
	if para == nil || len(para.Lines) == 0 {
		return -1
	}
	for i := range para.Lines {
		line := &para.Lines[i]
		if offset < line.Start {
			return i
		}
		if offset < line.End {
			return i
		}
		if offset == line.End && (affinity == text.AffinityBefore || i == len(para.Lines)-1) {
			return i
		}
	}
	return len(para.Lines) - 1
}

func (p *framePipeline) textOffsetLineRectInContentCoords(
	n *RenderNode,
	offset int,
	affinity text.Affinity,
	scale float32,
) (Rect, bool) {
	if p == nil || n == nil || n.kind != kindText || n.cold == nil || n.cold.text == nil {
		return Rect{}, false
	}
	tc := n.cold.text
	if tc.redacted {
		return Rect{}, false
	}
	scale = normalizeScale(scale)
	invScale := 1 / scale
	p.ensureTextParagraphForBounds(n, scale)
	contentX, contentY, availW := textContentBox(n)
	if tc.para == nil || len(tc.para.Lines) == 0 {
		lineH := fallbackEmptyTextLineHeight(p, n, tc, scale)
		return Rect{X: contentX, Y: contentY, Width: 0, Height: lineH}, true
	}
	offset = max(0, min(offset, len(tc.content)))
	li := textSoftLineIndexForOffset(tc.para, offset, affinity)
	line := &tc.para.Lines[li]
	originX, lineTop, lineH, _ := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
	cx := line.CaretXAffinity(offset, affinity) * invScale
	if lineH <= 0 {
		lineH = fallbackEmptyTextLineHeight(p, n, tc, scale)
	}
	return Rect{X: originX + cx, Y: lineTop, Width: 0, Height: lineH}, true
}

func fallbackEmptyTextLineHeight(p *framePipeline, n *RenderNode, tc *textCold, scale float32) float32 {
	if tc.lineHeight > 0 && isFinite(tc.lineHeight) && tc.fontSize > 0 && isFinite(tc.fontSize) {
		return tc.fontSize * tc.lineHeight
	}
	if p != nil && p.fonts != nil {
		rtl := n.effectiveLayoutDir() == LayoutDirectionRightToLeft
		m := p.fonts.Metrics(tc.buildTextStyle(scale, rtl))
		if m.LineHeight > 0 {
			return m.LineHeight / normalizeScale(scale)
		}
	}
	if n.bounds.Height > 0 {
		return n.bounds.Height
	}
	if tc.fontSize > 0 && isFinite(tc.fontSize) {
		return tc.fontSize
	}
	return defaultFontSize
}

// --- Keyboard L16 read-only selection navigation, Mod+A, and Mod+C ---

func (w *Window) dispatchKeyL16ReadOnlySelection(t *treeStore, focusedID NodeID, focusSeqBefore uint64, ev KeyEvent) bool {
	return w.dispatchKeyL16ReadOnlySelectionForOS(t, focusedID, focusSeqBefore, ev, runtime.GOOS)
}

func (w *Window) dispatchKeyL16ReadOnlySelectionForOS(t *treeStore, focusedID NodeID, focusSeqBefore uint64, ev KeyEvent, goos string) bool {
	if w.input.dispatchRevoked() || w.focus.pendingSeq != focusSeqBefore {
		return false
	}
	focused := w.input.resolveLiveKeyTarget(focusedID)
	scopeRoot := resolveSelectionScopeForFocus(t, focused)
	if scopeRoot == nil {
		return false
	}
	mod := modKeyForOS(goos)
	word := wordModForOS(goos)

	if ev.Modifiers == mod {
		switch ev.Key {
		case "a", "A":
			if !ev.Repeat {
				w.selectAllInScope(scopeRoot)
			}
			return true
		case "c", "C":
			if !w.textSel.active || w.textSel.scopeID != scopeRoot.id {
				return false
			}
			if !ev.Repeat {
				w.executeReadOnlyCopy()
			}
			return true
		default:
			return false
		}
	}
	if ev.Modifiers&ModifierShift == 0 {
		return false
	}
	return w.handleReadOnlySelectionExtendKey(scopeRoot, ev, mod, word, goos)
}

func (w *Window) selectAllInScope(scopeRoot *RenderNode) bool {
	if w == nil || w.pipeline == nil || scopeRoot == nil {
		return false
	}
	parts := w.pipeline.cachedScopeParticipants(scopeRoot, nil)
	if len(parts) == 0 {
		return false
	}
	first := parts[0]
	last := parts[len(parts)-1]
	anchor := makeReadOnlySelectionPoint(first, 0)
	focus := makeReadOnlySelectionPoint(last, len(last.cold.text.content))
	w.applyReadOnlySelectionEndpoints(scopeRoot, anchor, focus)
	return true
}

func (w *Window) executeReadOnlyCopy() {
	if w == nil || w.closed || w.app == nil || w.pipeline == nil || w.textSel.copyInFlight {
		return
	}
	w.textSel.copyInFlight = true
	defer func() {
		w.textSel.copyInFlight = false
	}()
	res := w.pipeline.resolveIdleMainTextSelection()
	if !res.active || res.plainText == "" {
		return
	}
	pkg := TextPackage(res.plainText)
	pkg.Sensitive = res.hasPrivate
	if err := w.app.writeClipboardInternal(pkg); err != nil {
		w.reportWindowError(err)
	}
}

type roKeyMoveKind uint8

const (
	roKeyMoveNone roKeyMoveKind = iota
	roKeyMoveCharLeft
	roKeyMoveCharRight
	roKeyMoveWordLeft
	roKeyMoveWordRight
	roKeyMoveLineStart
	roKeyMoveLineEnd
	roKeyMoveDocStart
	roKeyMoveDocEnd
	roKeyMoveLineUp
	roKeyMoveLineDown
)

func classifyReadOnlyExtendKey(ev KeyEvent, mod, word Modifiers, goos string) roKeyMoveKind {
	nonShift := ev.Modifiers &^ ModifierShift
	switch nonShift {
	case ModifierNone:
		switch ev.Key {
		case KeyLeft:
			return roKeyMoveCharLeft
		case KeyRight:
			return roKeyMoveCharRight
		case KeyUp:
			return roKeyMoveLineUp
		case KeyDown:
			return roKeyMoveLineDown
		case KeyHome:
			return roKeyMoveLineStart
		case KeyEnd:
			return roKeyMoveLineEnd
		default:
			return roKeyMoveNone
		}
	case word:
		switch ev.Key {
		case KeyLeft:
			return roKeyMoveWordLeft
		case KeyRight:
			return roKeyMoveWordRight
		case KeyHome:
			if word == mod {
				return roKeyMoveDocStart
			}
		case KeyEnd:
			if word == mod {
				return roKeyMoveDocEnd
			}
		default:
		}
		return roKeyMoveNone
	case mod:
		switch ev.Key {
		case KeyHome:
			return roKeyMoveDocStart
		case KeyEnd:
			return roKeyMoveDocEnd
		case KeyLeft:
			if goos == "darwin" {
				return roKeyMoveLineStart
			}
		case KeyRight:
			if goos == "darwin" {
				return roKeyMoveLineEnd
			}
		case KeyUp:
			if goos == "darwin" {
				return roKeyMoveDocStart
			}
		case KeyDown:
			if goos == "darwin" {
				return roKeyMoveDocEnd
			}
		default:
		}
		return roKeyMoveNone
	default:
		return roKeyMoveNone
	}
}

func (w *Window) handleReadOnlySelectionExtendKey(scopeRoot *RenderNode, ev KeyEvent, mod, word Modifiers, goos string) bool {
	move := classifyReadOnlyExtendKey(ev, mod, word, goos)
	if move == roKeyMoveNone {
		return false
	}
	parts := w.pipeline.cachedScopeParticipants(scopeRoot, nil)
	if len(parts) == 0 {
		return true
	}

	var anchor readOnlySelectionPoint
	var focusIdx int
	var focusOff int
	if w.textSel.active && w.textSel.scopeID == scopeRoot.id {
		anchor = w.textSel.anchor
		focusIdx = findParticipantIndex(parts, w.textSel.focus.nodeID)
		focusOff = w.textSel.focus.offset
	}
	if !anchor.nodeID.Valid() || focusIdx < 0 {
		anchor = makeReadOnlySelectionPoint(parts[0], 0)
		focusIdx = 0
		focusOff = 0
	}

	keepGoal := false
	goalX := w.textSel.goalXPx
	nextIdx, nextOff, aff := focusIdx, focusOff, text.AffinityStrong
	switch move {
	case roKeyMoveCharLeft:
		nextIdx, nextOff = stepReadOnlyChar(parts, focusIdx, focusOff, -1)
	case roKeyMoveCharRight:
		nextIdx, nextOff = stepReadOnlyChar(parts, focusIdx, focusOff, 1)
	case roKeyMoveWordLeft:
		nextIdx, nextOff = stepReadOnlyWord(parts, focusIdx, focusOff, -1)
	case roKeyMoveWordRight:
		nextIdx, nextOff = stepReadOnlyWord(parts, focusIdx, focusOff, 1)
	case roKeyMoveLineStart:
		nextOff, aff = w.pipeline.readOnlyLineEdge(parts[focusIdx], focusOff, false)
	case roKeyMoveLineEnd:
		nextOff, aff = w.pipeline.readOnlyLineEdge(parts[focusIdx], focusOff, true)
	case roKeyMoveDocStart:
		nextIdx, nextOff = 0, 0
	case roKeyMoveDocEnd:
		nextIdx = len(parts) - 1
		nextOff = len(parts[nextIdx].cold.text.content)
	case roKeyMoveLineUp, roKeyMoveLineDown:
		keepGoal = true
		if !w.textSel.hasGoalX {
			goalX = w.pipeline.readOnlyCaretContentX(parts[focusIdx], focusOff)
		}
		dir := 1
		if move == roKeyMoveLineUp {
			dir = -1
		}
		nextIdx, nextOff, aff = w.pipeline.stepReadOnlyVerticalLine(parts, focusIdx, focusOff, goalX, dir)
	default:
		return false
	}

	nextFocus := makeReadOnlySelectionPoint(parts[nextIdx], nextOff)
	w.applyReadOnlySelectionEndpoints(scopeRoot, anchor, nextFocus)
	if keepGoal {
		w.textSel.hasGoalX = true
		w.textSel.goalXPx = goalX
	}
	w.enqueueRevealTextSelectionFocusRect(nextFocus.nodeID, nextFocus.offset, aff)
	return true
}

func stepReadOnlyChar(parts []*RenderNode, idx, off, dir int) (int, int) {
	s := parts[idx].cold.text.content
	off = max(0, min(off, len(s)))
	if dir < 0 {
		if off > 0 {
			return idx, text.PrevGrapheme(s, off)
		}
		if idx > 0 {
			prev := parts[idx-1].cold.text.content
			return idx - 1, len(prev)
		}
		return idx, 0
	}
	if off < len(s) {
		return idx, text.NextGrapheme(s, off)
	}
	if idx+1 < len(parts) {
		return idx + 1, 0
	}
	return idx, len(s)
}

func stepReadOnlyWord(parts []*RenderNode, idx, off, dir int) (int, int) {
	s := parts[idx].cold.text.content
	off = max(0, min(off, len(s)))
	if dir < 0 {
		if off > 0 {
			return idx, text.PrevWordStart(s, off)
		}
		if idx > 0 {
			prev := parts[idx-1].cold.text.content
			return idx - 1, text.PrevWordStart(prev, len(prev))
		}
		return idx, 0
	}
	if off < len(s) {
		return idx, text.NextWordEnd(s, off)
	}
	if idx+1 < len(parts) {
		next := parts[idx+1].cold.text.content
		return idx + 1, text.NextWordEnd(next, 0)
	}
	return idx, len(s)
}

func (p *framePipeline) readOnlyLineEdge(n *RenderNode, off int, end bool) (int, text.Affinity) {
	scale := normalizeScale(p.tree.presentedScale)
	p.ensureTextParagraphForBounds(n, scale)
	tc := n.cold.text
	if tc.para == nil || len(tc.para.Lines) == 0 {
		if end {
			return len(tc.content), text.AffinityBefore
		}
		return 0, text.AffinityStrong
	}
	li := textSoftLineIndexForOffset(tc.para, max(0, min(off, len(tc.content))), text.AffinityStrong)
	line := &tc.para.Lines[li]
	if end {
		return line.End, text.AffinityBefore
	}
	return line.Start, text.AffinityStrong
}

func (p *framePipeline) readOnlyCaretContentX(n *RenderNode, off int) float32 {
	scale := normalizeScale(p.tree.presentedScale)
	p.ensureTextParagraphForBounds(n, scale)
	tc := n.cold.text
	contentX, contentY, availW := textContentBox(n)
	if tc.para == nil || len(tc.para.Lines) == 0 {
		return contentX
	}
	invScale := 1 / scale
	li := textSoftLineIndexForOffset(tc.para, max(0, min(off, len(tc.content))), text.AffinityStrong)
	line := &tc.para.Lines[li]
	originX, _, _, _ := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
	return originX + line.CaretXAffinity(off, text.AffinityStrong)*invScale
}

func (p *framePipeline) readOnlyLineOffsetAtContentX(n *RenderNode, lineIdx int, goalContentX float32) (int, text.Affinity) {
	scale := normalizeScale(p.tree.presentedScale)
	p.ensureTextParagraphForBounds(n, scale)
	tc := n.cold.text
	if tc.para == nil || lineIdx < 0 || lineIdx >= len(tc.para.Lines) {
		return 0, text.AffinityStrong
	}
	invScale := 1 / scale
	contentX, contentY, availW := textContentBox(n)
	line := &tc.para.Lines[lineIdx]
	originX, _, _, _ := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
	return line.IndexAtX((goalContentX - originX) * scale)
}

func (p *framePipeline) stepReadOnlyVerticalLine(parts []*RenderNode, idx, off int, goalX float32, dir int) (int, int, text.Affinity) {
	scale := normalizeScale(p.tree.presentedScale)
	cur := parts[idx]
	p.ensureTextParagraphForBounds(cur, scale)
	tc := cur.cold.text
	if tc.para != nil && len(tc.para.Lines) > 0 {
		li := textSoftLineIndexForOffset(tc.para, max(0, min(off, len(tc.content))), text.AffinityStrong)
		nextLine := li + dir
		if nextLine >= 0 && nextLine < len(tc.para.Lines) {
			nextOff, aff := p.readOnlyLineOffsetAtContentX(cur, nextLine, goalX)
			return idx, nextOff, aff
		}
	}
	nextIdx := idx + dir
	if nextIdx < 0 {
		return 0, 0, text.AffinityStrong
	}
	if nextIdx >= len(parts) {
		last := parts[len(parts)-1]
		return len(parts) - 1, len(last.cold.text.content), text.AffinityBefore
	}
	target := parts[nextIdx]
	p.ensureTextParagraphForBounds(target, scale)
	targetTC := target.cold.text
	if targetTC.para == nil || len(targetTC.para.Lines) == 0 {
		return nextIdx, 0, text.AffinityStrong
	}
	lineIdx := 0
	if dir < 0 {
		lineIdx = len(targetTC.para.Lines) - 1
	}
	nextOff, aff := p.readOnlyLineOffsetAtContentX(target, lineIdx, goalX)
	return nextIdx, nextOff, aff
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
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil {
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
	parts := w.pipeline.cachedScopeParticipants(scopeRoot, nil)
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
	if aIdx == fIdx && aSnap == fSnap {
		w.clearTextSelection()
		return
	}
	aPt := makeReadOnlySelectionPoint(parts[aIdx], aSnap)
	fPt := makeReadOnlySelectionPoint(parts[fIdx], fSnap)
	w.input.clearActiveReadOnlySelectionCapture()
	w.applyReadOnlySelectionEndpoints(scopeRoot, aPt, fPt)
}

func (w *Window) selectAllTextProgrammatic(scopeNodeID NodeID) {
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil {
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
	parts := w.pipeline.cachedScopeParticipants(scopeRoot, nil)
	if len(parts) == 0 {
		w.reportWindowError(fmt.Errorf("%w: scope %d has no selectable text", errInvalidSelectionScope, scopeNodeID))
		return
	}
	w.input.clearActiveReadOnlySelectionCapture()
	w.selectAllInScope(scopeRoot)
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

// ClearTextSelection clears the active read-only text selection ONLY if it
// belongs to the scope bound to r; cross-scope calls are a no-op.
func (r *Ref) ClearTextSelection(cx *Cx) {
	w := resolveFocusWriteWindow(cx, "Ref.ClearTextSelection")
	if w == nil || r == nil || w.pipeline == nil || w.pipeline.tree == nil {
		return
	}
	id := w.pipeline.tree.refs[r]
	if !id.Valid() || !w.textSel.active || w.textSel.scopeID != id {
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

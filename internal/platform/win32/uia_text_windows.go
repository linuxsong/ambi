//go:build windows && (amd64 || arm64)

package win32

import (
	"math"
	"slices"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

type uiaTextDirtyFlags uint8

const (
	uiaTextDirtyFocused uiaTextDirtyFlags = 1 << iota
	uiaTextDirtyFull
)

// uiaTextBridgeState groups all per-bridge Stage 3B text state into a single
// value field on uiaBridge.
type uiaTextBridgeState struct {
	store        uiaTextStore
	handles      map[int32]*uiaTextFieldHandle
	dirty        uiaTextDirtyFlags
	lastFocusRID int32
	epoch        uint64
	focusEpoch   uint64
}

// uiaTextFieldHandle decouples ITextRangeProvider objects from *uiaBridge and
// *window. Retiring the field or closing the window clears bridge in place so
// stale ranges fail with UIA_E_ELEMENTNOTAVAILABLE without pinning closed windows.
type uiaTextFieldHandle struct {
	bridge       *uiaBridge
	key          uiaNodeKey
	fieldRID     int32
	richReady    bool
	hasUnfocused bool
	pendingDelta uiaTextSyncDelta
}

func (h *uiaTextFieldHandle) resolve() (*uiaBridge, *uiaNodeRecord, bool) {
	if h == nil {
		return nil, nil, false
	}
	b := h.bridge
	if b == nil || b.w == nil || b.w.closed || (b.state != uiaBridgePlaceholder && b.state != uiaBridgeActive) {
		return nil, nil, false
	}
	rec := b.tree.nodes[h.key]
	if rec == nil || rec.retired || rec.runtimeID != h.fieldRID {
		return nil, nil, false
	}
	if rec.patternMask&(1<<uiaSlotTextProvider2) == 0 || b.text.handles[h.fieldRID] != h {
		return nil, nil, false
	}
	if _, ok := b.text.store.Field(h.fieldRID); !ok {
		return nil, nil, false
	}
	return b, rec, true
}

func (b *uiaBridge) markFocusedTextDirty() {
	b.text.dirty |= uiaTextDirtyFocused
	b.text.epoch++
}

func (b *uiaBridge) markFullTextDirty() {
	b.text.dirty |= uiaTextDirtyFull
	b.text.epoch++
}

func (b *uiaBridge) isTextFieldRecord(rec *uiaNodeRecord) bool {
	return rec != nil && !rec.retired && rec != b.tree.root && rec.patternMask&(1<<uiaSlotTextProvider2) != 0
}

func (b *uiaBridge) canSelectTextForRecord(rec *uiaNodeRecord) bool {
	return rec != nil && rec.pat.isTextFieldLike && rec.key.id != "" &&
		!rec.pat.disabled && !rec.pat.busy && !rec.pat.derivedReadOnly
}

func (b *uiaBridge) textFieldMeta(rec *uiaNodeRecord) uiaTextFieldMeta {
	return uiaTextFieldMeta{
		Secure:        rec.pat.secure,
		ReadOnly:      rec.pat.derivedReadOnly,
		Disabled:      rec.pat.disabled,
		Busy:          rec.pat.busy,
		CanSelectText: b.canSelectTextForRecord(rec),
		Geom:          rec.textGeom,
	}
}

func (b *uiaBridge) currentTextFocusRID() int32 {
	if b == nil || b.state != uiaBridgeActive || !b.effectiveFocused() {
		return -1
	}
	ft := b.tree.focusTarget()
	if !b.isTextFieldRecord(ft) {
		return -1
	}
	return ft.runtimeID
}

func (b *uiaBridge) retireTextField(rid int32) {
	if h := b.text.handles[rid]; h != nil {
		h.bridge = nil
		delete(b.text.handles, rid)
	}
	b.text.store.Remove(rid)
	if b.text.lastFocusRID == rid {
		b.text.lastFocusRID = -1
	}
}

func (b *uiaBridge) clearTextFields() {
	for rid, h := range b.text.handles {
		if h != nil {
			h.bridge = nil
		}
		delete(b.text.handles, rid)
	}
	b.text.handles = nil
	b.text.store.Clear()
	b.text.dirty = 0
	b.text.lastFocusRID = -1
}

// syncTextFieldsOnTreeApply runs synchronously inside applyStagedRoot so
// WM_GETOBJECT never invokes user TextLines callbacks. New text fields get a
// pure-memory safe baseline (effectiveValue or empty masked snapshot for Secure).
// Any tree publish with live text fields marks full text dirty so dynamic
// unfocused/Secure updates are never missed; unchanged unfocused fields are
// still skipped cheaply via uiaCanSkipUnfocusedSync.
func (b *uiaBridge) syncTextFieldsOnTreeApply(retired []*uiaNodeRecord) {
	for _, rec := range retired {
		b.retireTextField(rec.runtimeID)
	}
	if b.tree.root == nil || !b.tree.hasContent {
		b.text.dirty = 0
		b.text.lastFocusRID = -1
		return
	}
	for _, rec := range b.tree.nodes {
		if !b.isTextFieldRecord(rec) {
			continue
		}
		rid := rec.runtimeID
		meta := b.textFieldMeta(rec)
		fallback := rec.pat.effectiveValue()
		if h := b.text.handles[rid]; h != nil && h.key == rec.key {
			b.refreshExistingTextFieldBaseline(rid, h, fallback, meta)
			continue
		}
		if b.text.handles == nil {
			b.text.handles = make(map[int32]*uiaTextFieldHandle)
		}
		b.text.handles[rid] = &uiaTextFieldHandle{
			bridge:   b,
			key:      rec.key,
			fieldRID: rid,
		}
		b.text.store.SyncStatic(rid, fallback, meta)
	}
	if len(b.text.handles) == 0 {
		b.text.dirty = 0
		b.text.lastFocusRID = -1
		return
	}
	b.markFullTextDirty()
}

func (b *uiaBridge) refreshExistingTextFieldBaseline(rid int32, h *uiaTextFieldHandle, fallback string, meta uiaTextFieldMeta) {
	if st, ok := b.text.store.Field(rid); ok && st.snap.secure != meta.Secure {
		// Drop any previous plaintext immediately on Secure transitions while
		// retaining its delta for the next safe-point event flush.
		delta := b.text.store.SyncStatic(rid, fallback, meta)
		h.hasUnfocused = false
		if h.richReady {
			h.pendingDelta.TextChanged = h.pendingDelta.TextChanged || delta.TextChanged
			h.pendingDelta.SelectionChanged = h.pendingDelta.SelectionChanged || delta.SelectionChanged
		}
		return
	}
	b.text.store.SyncGeom(rid, meta.Geom)
}

type uiaTextSyncGuard struct {
	kit       *accessKitWindow
	seq       uint64
	textEpoch uint64
	focusEp   uint64
	focused   bool
}

func (b *uiaBridge) captureTextSyncGuard() uiaTextSyncGuard {
	return uiaTextSyncGuard{
		kit:       b.w.ax,
		seq:       b.appliedSeq,
		textEpoch: b.text.epoch,
		focusEp:   b.text.focusEpoch,
		focused:   b.effectiveFocused(),
	}
}

func (b *uiaBridge) textSyncValid(g uiaTextSyncGuard) bool {
	w := b.w
	if w == nil || w.closed || w.ax != g.kit || g.kit == nil || g.kit.adapter != b {
		return false
	}
	if b.state != uiaBridgeActive || g.kit.rootChanged || g.kit.focusChanged || b.rootDirty {
		return false
	}
	if b.appliedSeq != g.seq || b.text.epoch != g.textEpoch || b.text.focusEpoch != g.focusEp || b.effectiveFocused() != g.focused {
		return false
	}
	return w.p == nil || (!w.p.shuttingDown && !w.p.dead && !w.p.ffiTripped())
}

type uiaTextCandidateKind uint8

const (
	uiaTextCandSkipUnfocused uiaTextCandidateKind = iota
	uiaTextCandFocused
	uiaTextCandUnfocused
	uiaTextCandStatic
)

type uiaTextSyncCandidate struct {
	rec       *uiaNodeRecord
	handle    *uiaTextFieldHandle
	meta      uiaTextFieldMeta
	kind      uiaTextCandidateKind
	focusedAt platform.AccessibleText
	unfocused platform.UnfocusedText
	fallback  string
}

func (b *uiaBridge) collectTextSyncTargets(curFocusRID int32, isFull bool) []*uiaNodeRecord {
	var targets []*uiaNodeRecord
	if isFull {
		for _, rec := range b.tree.nodes {
			if b.isTextFieldRecord(rec) {
				targets = append(targets, rec)
			}
		}
		slices.SortFunc(targets, func(a, b *uiaNodeRecord) int {
			return int(a.runtimeID - b.runtimeID)
		})
		return targets
	}
	appendByRID := func(rid int32) {
		if rid <= 0 {
			return
		}
		h := b.text.handles[rid]
		if h == nil {
			return
		}
		rec := b.tree.nodes[h.key]
		if b.isTextFieldRecord(rec) && rec.runtimeID == rid {
			targets = append(targets, rec)
		}
	}
	appendByRID(curFocusRID)
	if b.text.lastFocusRID > 0 && b.text.lastFocusRID != curFocusRID {
		appendByRID(b.text.lastFocusRID)
	}
	slices.SortFunc(targets, func(a, b *uiaNodeRecord) int {
		return int(a.runtimeID - b.runtimeID)
	})
	return targets
}

// uiaCanSkipUnfocusedSync avoids deep-copying unchanged unfocused line sources.
// It deliberately never compares UnfocusedText.Layout (any) with ==.
func uiaCanSkipUnfocusedSync(h *uiaTextFieldHandle, st *uiaTextFieldState, read platform.UnfocusedText, meta uiaTextFieldMeta) bool {
	if h == nil || !h.hasUnfocused || st == nil || st.snap == nil || st.snap.interactive {
		return false
	}
	snap := st.snap
	if snap.secure != meta.Secure || snap.readOnly != meta.ReadOnly || snap.disabled != meta.Disabled || snap.busy != meta.Busy {
		return false
	}
	if meta.Secure {
		maskedLen := max(0, read.MaskedLength)
		return maskedLen == st.unfocusedPrev.MaskedLength && snap.u16Len == maskedLen && !snap.hasDocHash
	}
	wantCanSelect := meta.CanSelectText && snap.cleanDoc
	return snap.canSelectText == wantCanSelect &&
		read.Text == st.unfocusedPrev.Text &&
		read.Source == st.unfocusedPrev.Source
}

func (b *uiaBridge) queryTextCandidate(rec *uiaNodeRecord, curFocusRID int32, g uiaTextSyncGuard) (uiaTextSyncCandidate, bool) {
	rid := rec.runtimeID
	h := b.text.handles[rid]
	meta := b.textFieldMeta(rec)
	cand := uiaTextSyncCandidate{
		rec:    rec,
		handle: h,
		meta:   meta,
	}
	w := b.w
	p := w.p
	if rid == curFocusRID && rec.key.id != "" {
		if tlh, ok := w.h.(platform.TextLinesHandler); ok {
			p.enterUI()
			at, okAt := tlh.TextLines(rec.key.id)
			p.leaveUI()
			if !b.textSyncValid(g) {
				return uiaTextSyncCandidate{}, false
			}
			if okAt && at.ID == rec.key.id {
				cand.kind = uiaTextCandFocused
				cand.focusedAt = at
				return cand, true
			}
		}
	}
	if rec.key.id != "" {
		if utlh, ok := w.h.(platform.UnfocusedTextLinesHandler); ok {
			prev := b.text.store.UnfocusedPrev(rid)
			p.enterUI()
			read, okRead := utlh.UnfocusedTextLines(rec.key.id, prev)
			p.leaveUI()
			if !b.textSyncValid(g) {
				return uiaTextSyncCandidate{}, false
			}
			if okRead {
				st, _ := b.text.store.Field(rid)
				if uiaCanSkipUnfocusedSync(h, st, read, meta) {
					cand.kind = uiaTextCandSkipUnfocused
					return cand, true
				}
				cand.kind = uiaTextCandUnfocused
				cand.unfocused = read
				return cand, true
			}
		}
	}
	cand.kind = uiaTextCandStatic
	cand.fallback = rec.pat.effectiveValue()
	return cand, true
}

func (b *uiaBridge) syncTextFields() {
	w := b.w
	if w == nil || w.closed || b.state != uiaBridgeActive || w.h == nil || w.p == nil {
		return
	}
	if w.p.shuttingDown || w.p.dead || w.p.ffiTripped() || w.inFrame || w.p.uiBusy != 0 {
		return
	}
	curFocusRID := b.currentTextFocusRID()
	isFull := b.text.dirty&uiaTextDirtyFull != 0
	targets := b.collectTextSyncTargets(curFocusRID, isFull)
	if len(targets) == 0 {
		b.text.lastFocusRID = curFocusRID
		b.text.dirty = 0
		return
	}
	g := b.captureTextSyncGuard()
	candidates := make([]uiaTextSyncCandidate, 0, len(targets))
	for _, rec := range targets {
		cand, ok := b.queryTextCandidate(rec, curFocusRID, g)
		if !ok {
			// Abort the entire batch without clearing text.dirty so the next
			// safe point retries cleanly with zero partial commits or events.
			return
		}
		candidates = append(candidates, cand)
	}
	if !b.textSyncValid(g) {
		return
	}
	for i := range candidates {
		b.commitTextCandidate(&candidates[i])
	}
	b.text.lastFocusRID = curFocusRID
	b.text.dirty = 0
}

func (b *uiaBridge) commitTextCandidate(c *uiaTextSyncCandidate) {
	rid := c.rec.runtimeID
	var delta uiaTextSyncDelta
	switch c.kind {
	case uiaTextCandSkipUnfocused:
		b.text.store.SyncGeom(rid, c.meta.Geom)
	case uiaTextCandFocused:
		delta = b.text.store.SyncFocused(rid, c.focusedAt, c.meta)
		c.handle.hasUnfocused = false
	case uiaTextCandUnfocused:
		delta = b.text.store.SyncUnfocused(rid, c.unfocused, c.meta)
		c.handle.hasUnfocused = true
	case uiaTextCandStatic:
		delta = b.text.store.SyncStatic(rid, c.fallback, c.meta)
		c.handle.hasUnfocused = false
	}
	delta.TextChanged = delta.TextChanged || c.handle.pendingDelta.TextChanged
	delta.SelectionChanged = delta.SelectionChanged || c.handle.pendingDelta.SelectionChanged
	c.handle.pendingDelta = uiaTextSyncDelta{}
	if !c.handle.richReady {
		// Suppress baseline -> first rich snapshot transitions to avoid false edit events.
		c.handle.richReady = true
		return
	}
	if delta.TextChanged {
		b.eventQueue = appendAutomationEvent(b.eventQueue, c.rec, uiaEventIDTextChanged)
	}
	if delta.SelectionChanged {
		b.eventQueue = appendAutomationEvent(b.eventQueue, c.rec, uiaEventIDTextSelectionChanged)
	}
}

func (n *uiaBridgeNode) liveTextHandle() (*uiaBridge, *uiaNodeRecord, *uiaTextFieldHandle, bool) {
	b, rec, ok := n.liveReady()
	if !ok || !b.isTextFieldRecord(rec) {
		return nil, nil, nil, false
	}
	h := b.text.handles[rec.runtimeID]
	if _, _, hok := h.resolve(); !hok {
		return nil, nil, nil, false
	}
	return b, rec, h, true
}

var uiaNewTextRangeCOMFn = newUIATextRangeCOM // optional test seam

func uiaReturnNewTextRange(h *uiaTextFieldHandle, state uiaTextRangeState, out *uintptr) uint32 {
	base, err := uiaNewTextRangeCOMFn(&uiaTextRangeObj{handle: h, state: state})
	if err != nil {
		return uiaEOutOfMemory
	}
	*out = base
	return 0
}

func uiaAllocRangeSafeArray(h *uiaTextFieldHandle, states []uiaTextRangeState) (uintptr, uint32) {
	return uiaAllocVectorSafeArray(uiaVariantTypeUnknown, len(states), func(dataPtr uintptr) uint32 {
		dst := unsafe.Slice((*uintptr)(addrPointer(dataPtr)), len(states))
		for i, st := range states {
			// Each new range starts with refs == 1 and transfers ownership directly
			// into the SAFEARRAY; SafeArrayDestroy releases already-written slots on failure.
			base, err := uiaNewTextRangeCOMFn(&uiaTextRangeObj{handle: h, state: st})
			if err != nil {
				return uiaEOutOfMemory
			}
			dst[i] = base
		}
		return 0
	})
}

func uiaIsStrictDescendant(ancestor, node *uiaNodeRecord) bool {
	if ancestor == nil || node == nil || ancestor == node {
		return false
	}
	p := node.parent
	for depth := 0; p != nil && depth <= uiaMaxTreeDepth; p, depth = p.parent, depth+1 {
		if p == ancestor {
			return true
		}
	}
	return false
}

func uiaFallbackRangeFromClientPoint(st *uiaTextFieldState, fieldRID int32, cx, cy float64) uiaTextRangeState {
	if st.snap.u16Len == 0 {
		return st.normalizeRange(fieldRID, 0, 0, true)
	}
	if fieldVis, hasFieldVis := uiaFieldVisibleRect(st.geom); hasFieldVis && uiaHasAnyLineRect(st.snap.lines) {
		if bestLine, bestVis, found := uiaPickNearestLine(st.snap.lines, fieldVis, st.geom.dx, st.geom.dy, cy); found {
			pos := uiaOffsetInLineClient(st.snap, bestLine, bestVis, st.geom.dx, st.geom.dy, cx)
			return st.normalizeRange(fieldRID, pos, pos, true)
		}
	}
	ref := st.geom.clientBounds
	if ref.empty() {
		return st.normalizeRange(fieldRID, 0, 0, true)
	}
	// Four-way outside clamp: above/left -> 0, below/right -> u16Len.
	// Inside a non-empty field without line geometry: split by horizontal midpoint.
	if cy < ref.y || (cy < ref.y+ref.h && cx < ref.x) {
		return st.normalizeRange(fieldRID, 0, 0, true)
	}
	if cy >= ref.y+ref.h || cx >= ref.x+ref.w {
		return st.normalizeRange(fieldRID, st.snap.u16Len, st.snap.u16Len, true)
	}
	if cx < ref.x+ref.w/2 {
		return st.normalizeRange(fieldRID, 0, 0, true)
	}
	return st.normalizeRange(fieldRID, st.snap.u16Len, st.snap.u16Len, true)
}

// --- ITextProvider / ITextProvider2 on *uiaBridgeNode ---

func (n *uiaBridgeNode) textGetSelection(out *uintptr) uint32 {
	b, _, h, ok := n.liveTextHandle()
	if !ok {
		return hrUIAElementNotAvailable
	}
	ranges, hr := b.text.store.SelectionRanges(h.fieldRID)
	if failed(hr) {
		return hr
	}
	sa, hr := uiaAllocRangeSafeArray(h, ranges)
	if failed(hr) {
		return hr
	}
	*out = sa
	return 0
}

func (n *uiaBridgeNode) textGetVisibleRanges(out *uintptr) uint32 {
	b, _, h, ok := n.liveTextHandle()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if !b.geometryVisible() {
		sa, hr := uiaAllocEmptySafeArray(uiaVariantTypeUnknown)
		if failed(hr) {
			return hr
		}
		*out = sa
		return 0
	}
	ranges, hr := b.text.store.VisibleRanges(h.fieldRID)
	if failed(hr) {
		return hr
	}
	sa, hr := uiaAllocRangeSafeArray(h, ranges)
	if failed(hr) {
		return hr
	}
	*out = sa
	return 0
}

func (n *uiaBridgeNode) textRangeFromChild(child uintptr, out *uintptr) uint32 {
	b, rec, h, ok := n.liveTextHandle()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if child == 0 || *(*uintptr)(addrPointer(child)) != nativeUIAVtables().nodes[uiaSlotSimple] {
		return uiaEInvalidArg
	}
	_, ch, cok := uiaLookupLiveNode(child)
	if !cok {
		return uiaEInvalidArg
	}
	cn, isBridge := ch.(*uiaBridgeNode)
	if !isBridge || cn.bridge != b || !uiaIsStrictDescendant(rec, cn.rec) {
		return uiaEInvalidArg
	}
	rng, hr := b.text.store.DocumentRange(h.fieldRID)
	if failed(hr) {
		return hr
	}
	return uiaReturnNewTextRange(h, rng, out)
}

func (n *uiaBridgeNode) textRangeFromPoint(x, y float64, out *uintptr) uint32 {
	b, _, h, ok := n.liveTextHandle()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if !uiaFiniteFloat64(x) || !uiaFiniteFloat64(y) {
		return uiaEInvalidArg
	}
	st, ok := b.text.store.Field(h.fieldRID)
	if !ok {
		return hrUIAElementNotAvailable
	}
	if !b.geometryVisible() {
		return uiaReturnNewTextRange(h, st.normalizeRange(h.fieldRID, 0, 0, true), out)
	}
	var origin point
	if call(procClientToScreen, b.w.hwnd, uintptr(unsafe.Pointer(&origin))) == 0 {
		return uiaReturnNewTextRange(h, st.normalizeRange(h.fieldRID, 0, 0, true), out)
	}
	cx, cy, ok := uiaScreenToClientPoint(x, y, origin.x, origin.y, b.scale)
	if !ok {
		return uiaEInvalidArg
	}
	if st.snap.u16Len > 0 && !uiaHasAnyLineRect(st.snap.lines) {
		return uiaReturnNewTextRange(h, uiaFallbackRangeFromClientPoint(st, h.fieldRID, cx, cy), out)
	}
	rng, found, hr := b.text.store.RangeFromClientPoint(h.fieldRID, cx, cy)
	if failed(hr) {
		return hr
	}
	if !found {
		rng = uiaFallbackRangeFromClientPoint(st, h.fieldRID, cx, cy)
	}
	return uiaReturnNewTextRange(h, rng, out)
}

func (n *uiaBridgeNode) textGetDocumentRange(out *uintptr) uint32 {
	b, _, h, ok := n.liveTextHandle()
	if !ok {
		return hrUIAElementNotAvailable
	}
	rng, hr := b.text.store.DocumentRange(h.fieldRID)
	if failed(hr) {
		return hr
	}
	return uiaReturnNewTextRange(h, rng, out)
}

func (n *uiaBridgeNode) textSupportedTextSelection(out *int32) uint32 {
	b, rec, _, ok := n.liveTextHandle()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if b.canSelectTextForRecord(rec) {
		*out = uiaSupportedTextSelectionSingle
	} else {
		*out = uiaSupportedTextSelectionNone
	}
	return 0
}

func (n *uiaBridgeNode) textRangeFromAnnotation(_ uintptr, _ *uintptr) uint32 {
	if _, _, _, ok := n.liveTextHandle(); !ok {
		return hrUIAElementNotAvailable
	}
	return uiaENotImpl
}

func (n *uiaBridgeNode) textGetCaretRange(isActive *int32, out *uintptr) uint32 {
	b, _, h, ok := n.liveTextHandle()
	if !ok {
		return hrUIAElementNotAvailable
	}
	rng, active, hr := b.text.store.CaretRange(h.fieldRID)
	if failed(hr) {
		return hr
	}
	if hr = uiaReturnNewTextRange(h, rng, out); failed(hr) {
		return hr
	}
	*isActive = boolToCOM(active)
	return 0
}

// --- ITextRangeProvider adapter ---

type uiaTextRangeObj struct {
	handle *uiaTextFieldHandle
	state  uiaTextRangeState
}

var (
	_ uiaTextProviderExtHandler = (*uiaBridgeNode)(nil)
	_ uiaTextRangeHandler       = (*uiaTextRangeObj)(nil)
	_ uiaTextRangeExtHandler    = (*uiaTextRangeObj)(nil)
)

func (r *uiaTextRangeObj) isLive() bool {
	_, _, ok := r.handle.resolve()
	return ok
}

func (r *uiaTextRangeObj) resolve() (*uiaBridge, *uiaNodeRecord, *uiaTextFieldHandle, bool) {
	b, rec, ok := r.handle.resolve()
	if !ok {
		return nil, nil, nil, false
	}
	_, remapped, hr := b.text.store.resolveRange(r.state)
	if hr != hrUIASOK {
		return nil, nil, nil, false
	}
	// Persist the remapped revision so long-lived ranges do not fall behind the
	// 64-edit ring buffer between read-only queries.
	r.state = remapped
	return b, rec, r.handle, true
}

func uiaResolveTargetTextRange(targetRange uintptr) (*uiaTextRangeObj, uint32) {
	// Accept-only vtable guard: reject foreign/proxy pointers with E_INVALIDARG
	// without dereferencing past the vtable slot; retired native ranges return L1.
	if targetRange == 0 || *(*uintptr)(addrPointer(targetRange)) != nativeTextRangeVtable() {
		return nil, uiaEInvalidArg
	}
	otherH, ok := uiaLookupRange(targetRange)
	if !ok || otherH == nil {
		return nil, hrUIAElementNotAvailable
	}
	other, isNative := otherH.(*uiaTextRangeObj)
	if !isNative {
		return nil, uiaEInvalidArg
	}
	if _, _, _, live := other.resolve(); !live {
		return nil, hrUIAElementNotAvailable
	}
	return other, 0
}

func uiaVariantToPropValue(v uiaVariant) uiaPropValue {
	switch v.vt {
	case uiaVariantTypeBool:
		return uiaBoolProp(int16(uint16(v.data[0])) != 0)
	case uiaVariantTypeI4:
		return uiaI4Prop(int32(uint32(v.data[0])))
	case uiaVariantTypeR8:
		return uiaR8Prop(math.Float64frombits(v.data[0]))
	default:
		return uiaEmptyProp()
	}
}

func (r *uiaTextRangeObj) cloneRange(out *uintptr) uint32 {
	b, _, h, ok := r.resolve()
	if !ok {
		return hrUIAElementNotAvailable
	}
	cloned, hr := b.text.store.Clone(r.state)
	if failed(hr) {
		return hr
	}
	return uiaReturnNewTextRange(h, cloned, out)
}

func (r *uiaTextRangeObj) compare(targetRange uintptr, out *int32) uint32 {
	b, _, h, ok := r.resolve()
	if !ok {
		return hrUIAElementNotAvailable
	}
	other, hr := uiaResolveTargetTextRange(targetRange)
	if failed(hr) {
		return hr
	}
	if h != other.handle {
		*out = 0
		return 0
	}
	eq, hr := b.text.store.Compare(r.state, other.state)
	if failed(hr) {
		return hr
	}
	*out = boolToCOM(eq)
	return 0
}

func (r *uiaTextRangeObj) compareEndpoints(endpoint int32, targetRange uintptr, targetEndpoint int32, out *int32) uint32 {
	b, _, h, ok := r.resolve()
	if !ok {
		return hrUIAElementNotAvailable
	}
	other, hr := uiaResolveTargetTextRange(targetRange)
	if failed(hr) {
		return hr
	}
	if !uiaValidTextEndpoint(endpoint) || !uiaValidTextEndpoint(targetEndpoint) {
		return uiaEInvalidArg
	}
	if h != other.handle {
		return uiaEInvalidArg
	}
	cmp, hr := b.text.store.CompareEndpoints(r.state, endpoint, other.state, targetEndpoint)
	if failed(hr) {
		return hr
	}
	*out = cmp
	return 0
}

func (r *uiaTextRangeObj) expandToEnclosingUnit(unit int32) uint32 {
	b, _, _, ok := r.resolve()
	if !ok {
		return hrUIAElementNotAvailable
	}
	next, hr := b.text.store.ExpandToEnclosingUnit(r.state, unit)
	if failed(hr) {
		return hr
	}
	r.state = next
	return 0
}

func (r *uiaTextRangeObj) findAttribute(attrID int32, val uiaVariant, backward bool, out *uintptr) uint32 {
	b, _, h, ok := r.resolve()
	if !ok {
		return hrUIAElementNotAvailable
	}
	match, found, hr := b.text.store.FindAttribute(r.state, attrID, uiaVariantToPropValue(val), backward)
	if failed(hr) {
		return hr
	}
	if !found {
		*out = 0
		return 0
	}
	return uiaReturnNewTextRange(h, match, out)
}

func (r *uiaTextRangeObj) findText(text string, backward, ignoreCase bool, out *uintptr) uint32 {
	b, _, h, ok := r.resolve()
	if !ok {
		return hrUIAElementNotAvailable
	}
	match, found, hr := b.text.store.FindText(r.state, text, backward, ignoreCase)
	if failed(hr) {
		return hr
	}
	if !found {
		*out = 0
		return 0
	}
	return uiaReturnNewTextRange(h, match, out)
}

func (r *uiaTextRangeObj) getAttributeValue(attrID int32, out *uiaVariant) uint32 {
	b, _, _, ok := r.resolve()
	if !ok {
		return hrUIAElementNotAvailable
	}
	val, supported, hr := b.text.store.GetAttributeValue(r.state, attrID)
	if failed(hr) {
		return hr
	}
	if !supported {
		return uiaFillNotSupportedVariant(out)
	}
	return uiaFillVariant(val, out)
}

func (r *uiaTextRangeObj) getBoundingRectangles(out *uintptr) uint32 {
	b, _, _, ok := r.resolve()
	if !ok {
		return hrUIAElementNotAvailable
	}
	clientRects, hr := b.text.store.GetBoundingClientRects(r.state)
	if failed(hr) {
		return hr
	}
	var vals []float64
	if len(clientRects) > 0 && b.geometryVisible() {
		var origin point
		if call(procClientToScreen, b.w.hwnd, uintptr(unsafe.Pointer(&origin))) != 0 {
			vals = make([]float64, 0, len(clientRects)*4)
			for _, cb := range clientRects {
				l, t, w, h, vis := uiaClientToScreenRect(cb, origin.x, origin.y, b.scale)
				if !vis {
					continue
				}
				vals = append(vals, l, t, w, h)
			}
		}
	}
	sa, hr := uiaAllocR8SafeArray(vals)
	if failed(hr) {
		return hr
	}
	*out = sa
	return 0
}

func (r *uiaTextRangeObj) getEnclosingElement(out *uintptr) uint32 {
	b, rec, _, ok := r.resolve()
	if !ok {
		return hrUIAElementNotAvailable
	}
	base, err := b.ensureCOM(rec)
	if err != nil {
		return uiaEOutOfMemory
	}
	if uiaNodeAddRefBase(base) == 0 {
		return hrUIAElementNotAvailable
	}
	*out = base
	return 0
}

func (r *uiaTextRangeObj) getText(maxLength int32, out *uintptr) uint32 {
	b, _, _, ok := r.resolve()
	if !ok {
		return hrUIAElementNotAvailable
	}
	text, hr := b.text.store.GetText(r.state, maxLength)
	if failed(hr) {
		return hr
	}
	bstr := uiaAllocBSTR(text)
	if bstr == 0 {
		return uiaEOutOfMemory
	}
	*out = bstr
	return 0
}

func (r *uiaTextRangeObj) move(unit, count int32, moved *int32) uint32 {
	b, _, _, ok := r.resolve()
	if !ok {
		return hrUIAElementNotAvailable
	}
	next, movedCount, hr := b.text.store.Move(r.state, unit, count)
	if failed(hr) {
		return hr
	}
	r.state = next
	*moved = movedCount
	return 0
}

func (r *uiaTextRangeObj) moveEndpointByUnit(endpoint, unit, count int32, moved *int32) uint32 {
	b, _, _, ok := r.resolve()
	if !ok {
		return hrUIAElementNotAvailable
	}
	next, movedCount, hr := b.text.store.MoveEndpointByUnit(r.state, endpoint, unit, count)
	if failed(hr) {
		return hr
	}
	r.state = next
	*moved = movedCount
	return 0
}

func (r *uiaTextRangeObj) moveEndpointByRange(endpoint int32, targetRange uintptr, targetEndpoint int32) uint32 {
	b, _, h, ok := r.resolve()
	if !ok {
		return hrUIAElementNotAvailable
	}
	other, hr := uiaResolveTargetTextRange(targetRange)
	if failed(hr) {
		return hr
	}
	if !uiaValidTextEndpoint(endpoint) || !uiaValidTextEndpoint(targetEndpoint) {
		return uiaEInvalidArg
	}
	if h != other.handle {
		return uiaEInvalidArg
	}
	next, hr := b.text.store.MoveEndpointByRange(r.state, endpoint, other.state, targetEndpoint)
	if failed(hr) {
		return hr
	}
	r.state = next
	return 0
}

// uiaPendingTextSelect is posted separately from uiaPendingAction so offset
// selection checks never interact with action vocabularies or fallback guards.
type uiaPendingTextSelect struct {
	key        uiaNodeKey
	fieldRID   int32
	comGen     uint32
	source     *platform.AXNode
	appliedSeq uint64
	plan       uiaTextSelectPlan
}

func (b *uiaBridge) syncSelectPrecheck(rec *uiaNodeRecord) uint32 {
	w := b.w
	if w == nil || w.h == nil || w.p == nil {
		return uiaEInvalidOperation
	}
	if !b.effectiveFocused() || b.tree.focusKey != rec.key {
		return uiaEInvalidOperation
	}
	if _, hasTH := w.h.(platform.AXTextTargetHandler); !hasTH {
		return uiaEInvalidOperation
	}
	if w.isIMETargetComposing(rec.key.id) {
		return uiaEInvalidOperation
	}
	return 0
}

func (b *uiaBridge) planSelectLive(rec *uiaNodeRecord, state uiaTextRangeState) (uiaTextSelectPlan, uint32) {
	if rec.pat.disabled {
		return uiaTextSelectPlan{}, hrUIAElementNotEnabled
	}
	return b.text.store.PlanSelect(state)
}

func (r *uiaTextRangeObj) selectRange() uint32 {
	b, rec, h, ok := r.resolve()
	if !ok {
		return hrUIAElementNotAvailable
	}
	plan, hr := b.planSelectLive(rec, r.state)
	if failed(hr) {
		return hr
	}
	if preHR := b.syncSelectPrecheck(rec); failed(preHR) {
		return preHR
	}
	w, p := b.w, b.w.p
	if !w.closed && !p.shuttingDown && !p.dead && !p.ffiTripped() &&
		!w.inFrame && p.uiBusy == 0 && !p.axFlushing {
		startSeq, startTextEp, startFocusEp := b.appliedSeq, b.text.epoch, b.text.focusEpoch
		startFocused := b.effectiveFocused()
		p.enterUI()
		composing := axplan.TargetIsComposing(rec.key.id, w.h, b.knownFocusedFieldIDFor(startFocused))
		p.leaveUI()
		b, rec, h, ok = r.resolve()
		if !ok || b.state != uiaBridgeActive {
			return hrUIAElementNotAvailable
		}
		if b.appliedSeq != startSeq || b.text.epoch != startTextEp || b.text.focusEpoch != startFocusEp || b.effectiveFocused() != startFocused {
			plan, hr = b.planSelectLive(rec, r.state)
			if failed(hr) {
				return hr
			}
			if preHR := b.syncSelectPrecheck(rec); failed(preHR) {
				return preHR
			}
		}
		if composing {
			return uiaEInvalidOperation
		}
	}
	if w.closed || b.state != uiaBridgeActive {
		return hrUIAElementNotAvailable
	}
	req := uiaPendingTextSelect{
		key:        rec.key,
		fieldRID:   h.fieldRID,
		comGen:     rec.comGen,
		source:     rec.source,
		appliedSeq: b.appliedSeq,
		plan:       plan,
	}
	p.Post(func() {
		b.executePostedTextSelect(req)
	})
	return 0
}

func (b *uiaBridge) textSelectTargetLive(kit *accessKitWindow, rec *uiaNodeRecord, req uiaPendingTextSelect) bool {
	w := b.w
	if w == nil || w.closed || w.ax != kit || kit.adapter != b || b.state != uiaBridgeActive {
		return false
	}
	if kit.rootChanged || b.rootDirty || b.appliedSeq != req.appliedSeq {
		return false
	}
	if b.tree.nodes[req.key] != rec || rec == nil || rec.retired || rec.runtimeID != req.fieldRID {
		return false
	}
	return b.effectiveFocused() && b.tree.focusKey == req.key
}

func (b *uiaBridge) executePostedTextSelect(req uiaPendingTextSelect) {
	w := b.w
	if w == nil || w.closed || w.ax == nil || w.h == nil {
		return
	}
	kit := w.ax
	rec := b.tree.nodes[req.key]
	if !b.textSelectTargetLive(kit, rec, req) || rec.comGen != req.comGen || rec.source != req.source {
		return
	}
	if !axplan.IsTextFieldLike(rec.source) || rec.pat.disabled || rec.pat.busy || rec.pat.derivedReadOnly || rec.key.id == "" {
		return
	}
	if w.isIMETargetComposing(req.key.id) {
		return
	}
	th, ok := w.h.(platform.AXTextTargetHandler)
	if !ok || !th.AXTextTarget(req.key.id) {
		return
	}
	st, ok := w.h.TextState()
	if !ok || st.MarkStart >= 0 || !uiaMatchesTextDocument(st, req.plan) {
		return
	}
	if req.plan.StartByte < 0 || req.plan.EndByte < req.plan.StartByte || req.plan.EndByte > len(st.Text) {
		return
	}
	w.h.SelectText(req.plan.StartByte, req.plan.EndByte)
	if !b.textSelectTargetLive(kit, rec, req) {
		return
	}
	b.Invalidate()
	w.scheduleAccessibilityFlush()
}

func (r *uiaTextRangeObj) addToSelection() uint32 {
	if _, _, _, ok := r.resolve(); !ok {
		return hrUIAElementNotAvailable
	}
	return uiaEInvalidOperation
}

func (r *uiaTextRangeObj) removeFromSelection() uint32 {
	if _, _, _, ok := r.resolve(); !ok {
		return hrUIAElementNotAvailable
	}
	return uiaEInvalidOperation
}

func (r *uiaTextRangeObj) scrollIntoView(_ bool) uint32 {
	if _, _, _, ok := r.resolve(); !ok {
		return hrUIAElementNotAvailable
	}
	return uiaEInvalidOperation
}

func (r *uiaTextRangeObj) getChildren(out *uintptr) uint32 {
	if _, _, _, ok := r.resolve(); !ok {
		return hrUIAElementNotAvailable
	}
	sa, hr := uiaAllocEmptySafeArray(uiaVariantTypeUnknown)
	if failed(hr) {
		return hr
	}
	*out = sa
	return 0
}

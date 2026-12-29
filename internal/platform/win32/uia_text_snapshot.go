package win32

import (
	"crypto/rand"
	"crypto/sha256"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

const (
	uiaPasswordBullet     = "\u2022"
	uiaPasswordBulletRune = '\u2022'
	uiaTextCheckpointStep = 64
	uiaTextEditRingCap    = 64
)

var (
	uiaDocHashKeyOnce sync.Once
	uiaDocHashKey     [32]byte
)

func uiaKeyedDocHash(text string) [32]byte {
	uiaDocHashKeyOnce.Do(func() {
		_, _ = rand.Read(uiaDocHashKey[:])
	})
	h := sha256.New()
	_, _ = h.Write(uiaDocHashKey[:])
	_, _ = h.Write([]byte(text))
	var sum [32]byte
	h.Sum(sum[:0])
	return sum
}

// uiaTextGeomCtx is a value-copied one-way geometry projection captured during
// tree building to map line and cluster rectangles from field content space
// into window client logical coordinates.
type uiaTextGeomCtx struct {
	fieldRaw     axplan.Rect
	hasFieldRaw  bool
	clip         uiaClip
	dx           float32
	dy           float32
	clientBounds uiaRectF
}

func uiaFieldVisibleRect(g uiaTextGeomCtx) (axplan.Rect, bool) {
	if !g.hasFieldRaw {
		return axplan.Rect{}, false
	}
	if g.clip.active {
		return axplan.ClipRect(g.fieldRaw, g.clip.rect)
	}
	return axplan.CleanRect(g.fieldRaw.X, g.fieldRaw.Y, g.fieldRaw.W, g.fieldRaw.H)
}

func uiaIsFinite32(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

func uiaTextLineClientRect(l *uiaTextLine, fieldVis axplan.Rect, dx, dy float32) (uiaRectF, axplan.Rect, bool) {
	if !l.hasRect {
		return uiaRectF{}, axplan.Rect{}, false
	}
	vis, ok := axplan.ClipRect(l.rawRect, fieldVis)
	if !ok {
		return uiaRectF{}, axplan.Rect{}, false
	}
	cb, ok := axplan.CleanRect(vis.X+dx, vis.Y+dy, vis.W, vis.H)
	if !ok {
		return uiaRectF{}, axplan.Rect{}, false
	}
	return uiaRectF{x: float64(cb.X), y: float64(cb.Y), w: float64(cb.W), h: float64(cb.H)}, vis, true
}

func uiaTextClusterClientRect(c uiaTextClusterRaw, lineVis axplan.Rect, dx, dy float32) (uiaRectF, bool) {
	if !uiaIsFinite32(c.x) || !uiaIsFinite32(c.width) {
		return uiaRectF{}, false
	}
	if c.width > 0 {
		raw := axplan.Rect{X: c.x, Y: lineVis.Y, W: c.width, H: lineVis.H}
		clipped, ok := axplan.ClipRect(raw, lineVis)
		if !ok {
			return uiaRectF{}, false
		}
		cb, ok := axplan.CleanRect(clipped.X+dx, clipped.Y+dy, clipped.W, clipped.H)
		if !ok {
			return uiaRectF{}, false
		}
		return uiaRectF{x: float64(cb.X), y: float64(cb.Y), w: float64(cb.W), h: float64(cb.H)}, true
	}
	if c.width != 0 || c.x < lineVis.X || c.x > lineVis.X+lineVis.W {
		return uiaRectF{}, false
	}
	sx := c.x + dx
	if !uiaIsFinite32(sx) {
		return uiaRectF{}, false
	}
	// Zero-width cluster stays logically visible for caret/range visibility
	// checks without contributing area to bounding rectangles.
	return uiaRectF{x: float64(sx), y: float64(lineVis.Y + dy), w: 0, h: float64(lineVis.H)}, true
}

type uiaTextCheckpoint struct {
	byteOff int
	u16Off  int
}

type uiaTextClusterRaw struct {
	startU16 int
	endU16   int
	x        float32
	width    float32
}

type uiaTextLine struct {
	startU16    int
	endU16      int
	rawRect     axplan.Rect
	hasRect     bool
	rightToLeft bool
	hasClusters bool
	clusters    []uiaTextClusterRaw
}

// uiaTextFieldMeta supplies read-only control metadata and geometry for a
// field text sync call. ReadOnly reflects derived read-only state and must
// never be set solely because Secure is true.
type uiaTextFieldMeta struct {
	Secure        bool
	ReadOnly      bool
	Disabled      bool
	Busy          bool
	CanSelectText bool
	Geom          uiaTextGeomCtx
}

// uiaTextSyncDelta reports semantic text or selection changes produced by a
// Sync* call so callers can queue TextChanged and TextSelectionChanged events.
type uiaTextSyncDelta struct {
	TextChanged      bool
	SelectionChanged bool
}

// uiaTextSnapshot is an immutable, deep-copied text snapshot owned by
// uiaTextFieldState. For Secure fields, text is always empty, wordStartsU16 is
// always nil, and no plaintext is retained anywhere in the snapshot or state.
type uiaTextSnapshot struct {
	secure               bool
	interactive          bool
	cleanDoc             bool
	text                 string
	u16Len               int
	checkpoints          []uiaTextCheckpoint
	clusterStartsU16     []int
	hasCustomClusters    bool
	wordStartsU16        []int
	lines                []uiaTextLine
	hasTrailingEmptyLine bool
	hasSelection         bool
	anchorU16            int
	caretU16             int

	// Focused secure metadata only (zero plaintext).
	origClusterBytes []int
	origByteLen      int
	docHash          [32]byte
	hasDocHash       bool

	readOnly      bool
	disabled      bool
	busy          bool
	canSelectText bool
}

// uiaTextEdit records a minimal UTF-16 delta transforming fromRev to fromRev+1.
// When clampOnly is true (used for Secure edits and Secure transitions to avoid
// leaking edit positions), endpoints are conservatively clamped to newEnd.
type uiaTextEdit struct {
	fromRev   uint64
	prefix    int
	oldEnd    int
	newEnd    int
	clampOnly bool
}

// uiaTextEditRing is a fixed-capacity ring buffer of recent text edit deltas.
type uiaTextEditRing struct {
	buf   [uiaTextEditRingCap]uiaTextEdit
	head  int
	count int
}

func (r *uiaTextEditRing) push(edit uiaTextEdit) {
	if r.count < uiaTextEditRingCap {
		idx := (r.head + r.count) % uiaTextEditRingCap
		r.buf[idx] = edit
		r.count++
		return
	}
	r.buf[r.head] = edit
	r.head = (r.head + 1) % uiaTextEditRingCap
}

func (r *uiaTextEditRing) oldestRev() (uint64, bool) {
	if r.count == 0 {
		return 0, false
	}
	return r.buf[r.head].fromRev, true
}

func (r *uiaTextEditRing) findStart(fromRev uint64) (int, bool) {
	oldest, ok := r.oldestRev()
	if !ok || fromRev < oldest {
		return 0, false
	}
	delta := fromRev - oldest
	if delta >= uint64(r.count) {
		return 0, false
	}
	return int(delta), true
}

func uiaMapEditEndpoint(pos int, isEnd, wasDegenerate bool, e uiaTextEdit) int {
	if e.clampOnly {
		return min(max(pos, 0), e.newEnd)
	}
	if pos <= e.prefix {
		return pos
	}
	if pos >= e.oldEnd {
		return pos + (e.newEnd - e.oldEnd)
	}
	if isEnd && !wasDegenerate {
		return e.newEnd
	}
	return e.prefix
}

func uiaComputePlainEdit(fromRev uint64, oldSnap, newSnap *uiaTextSnapshot) uiaTextEdit {
	oldText, newText := oldSnap.text, newSnap.text
	prefixBytes, prefixU16 := 0, 0
	for prefixBytes < len(oldText) && prefixBytes < len(newText) {
		r1, sz1 := utf8.DecodeRuneInString(oldText[prefixBytes:])
		r2, sz2 := utf8.DecodeRuneInString(newText[prefixBytes:])
		if r1 != r2 || sz1 != sz2 {
			break
		}
		prefixBytes += sz1
		prefixU16 += uiaRuneUTF16Len(r1)
	}
	oldEnd := len(oldText)
	newEnd := len(newText)
	suffixU16 := 0
	for oldEnd > prefixBytes && newEnd > prefixBytes {
		r1, sz1 := utf8.DecodeLastRuneInString(oldText[prefixBytes:oldEnd])
		r2, sz2 := utf8.DecodeLastRuneInString(newText[prefixBytes:newEnd])
		if r1 != r2 || sz1 != sz2 {
			break
		}
		oldEnd -= sz1
		newEnd -= sz2
		suffixU16 += uiaRuneUTF16Len(r1)
	}
	return uiaTextEdit{
		fromRev: fromRev,
		prefix:  prefixU16,
		oldEnd:  max(prefixU16, oldSnap.u16Len-suffixU16),
		newEnd:  max(prefixU16, newSnap.u16Len-suffixU16),
	}
}

type uiaTextFieldState struct {
	rev            uint64
	snap           *uiaTextSnapshot
	geom           uiaTextGeomCtx
	unfocusedPrev  platform.UnfocusedText
	lastAnchorByte int
	lastCaretByte  int
	hasLastSel     bool
	edits          uiaTextEditRing
}

// uiaTextStore owns per-field text snapshots, geometry contexts, and edit
// rings exclusively on the UI/STA thread (zero locks).
type uiaTextStore struct {
	fields map[int32]*uiaTextFieldState
}

func newUIATextStore() uiaTextStore {
	return uiaTextStore{fields: make(map[int32]*uiaTextFieldState)}
}

func (s *uiaTextStore) ensureFields() {
	if s.fields == nil {
		s.fields = make(map[int32]*uiaTextFieldState)
	}
}

func (s *uiaTextStore) Field(fieldRID int32) (*uiaTextFieldState, bool) {
	if s == nil || s.fields == nil {
		return nil, false
	}
	st, ok := s.fields[fieldRID]
	return st, ok && st != nil && st.snap != nil
}

func (s *uiaTextStore) UnfocusedPrev(fieldRID int32) platform.UnfocusedText {
	st, ok := s.Field(fieldRID)
	if !ok {
		return platform.UnfocusedText{}
	}
	return st.unfocusedPrev
}

func (s *uiaTextStore) Remove(fieldRID int32) {
	if s == nil || s.fields == nil {
		return
	}
	delete(s.fields, fieldRID)
}

func (s *uiaTextStore) Clear() {
	if s == nil || s.fields == nil {
		return
	}
	clear(s.fields)
}

// SyncGeom updates only the field's geometry projection without advancing rev,
// recording an edit entry, or reporting text/selection deltas.
func (s *uiaTextStore) SyncGeom(fieldRID int32, geom uiaTextGeomCtx) {
	if st, ok := s.Field(fieldRID); ok {
		st.geom = geom
	}
}

// SyncFocused deep-copies a focused field's text and line slices into an
// immutable snapshot. It never retains TextLineSource or plaintext for Secure fields.
func (s *uiaTextStore) SyncFocused(fieldRID int32, at platform.AccessibleText, meta uiaTextFieldMeta) uiaTextSyncDelta {
	s.ensureFields()
	prev := s.fields[fieldRID]
	snap, anchorByte, caretByte, hasSel := uiaBuildFocusedSnapshot(at, meta, prev)
	delta := s.commit(fieldRID, prev, snap, meta.Geom)
	st := s.fields[fieldRID]
	st.unfocusedPrev = platform.UnfocusedText{}
	if at.Selecting && prev != nil {
		st.lastAnchorByte = prev.lastAnchorByte
		st.lastCaretByte = prev.lastCaretByte
		st.hasLastSel = prev.hasLastSel
		return delta
	}
	if !snap.hasSelection {
		st.lastAnchorByte = -1
		st.lastCaretByte = -1
		st.hasLastSel = false
		return delta
	}
	st.lastAnchorByte = anchorByte
	st.lastCaretByte = caretByte
	st.hasLastSel = hasSel
	return delta
}

// SyncUnfocused deep-copies an unfocused field's text and line slices into an
// immutable read-only snapshot. Secure fields only consume MaskedLength.
func (s *uiaTextStore) SyncUnfocused(fieldRID int32, read platform.UnfocusedText, meta uiaTextFieldMeta) uiaTextSyncDelta {
	s.ensureFields()
	prev := s.fields[fieldRID]
	var snap *uiaTextSnapshot
	var storedPrev platform.UnfocusedText
	if meta.Secure {
		maskedLen := max(0, read.MaskedLength)
		snap = uiaBuildUnfocusedSecureSnapshot(maskedLen, meta)
		storedPrev = platform.UnfocusedText{MaskedLength: maskedLen}
	} else {
		at := platform.AccessibleText{Text: read.Text, Source: read.Source, Anchor: -1, Caret: -1}
		snap, _, _, _ = uiaBuildPlainSnapshot(at, meta, false, nil)
		storedPrev = read
	}
	delta := s.commit(fieldRID, prev, snap, meta.Geom)
	st := s.fields[fieldRID]
	st.unfocusedPrev = storedPrev
	st.lastAnchorByte = -1
	st.lastCaretByte = -1
	st.hasLastSel = false
	return delta
}

// SyncStatic installs a static fallback snapshot when no line provider exists.
// For Secure fields, fallback is ignored to preserve the zero-plaintext invariant.
func (s *uiaTextStore) SyncStatic(fieldRID int32, fallback string, meta uiaTextFieldMeta) uiaTextSyncDelta {
	s.ensureFields()
	prev := s.fields[fieldRID]
	var snap *uiaTextSnapshot
	if meta.Secure {
		snap = uiaBuildUnfocusedSecureSnapshot(0, meta)
	} else {
		snap = uiaBuildStaticPlainSnapshot(fallback, meta)
	}
	delta := s.commit(fieldRID, prev, snap, meta.Geom)
	st := s.fields[fieldRID]
	st.unfocusedPrev = platform.UnfocusedText{}
	st.lastAnchorByte = -1
	st.lastCaretByte = -1
	st.hasLastSel = false
	return delta
}

func (s *uiaTextStore) commit(fieldRID int32, prev *uiaTextFieldState, next *uiaTextSnapshot, geom uiaTextGeomCtx) uiaTextSyncDelta {
	if prev == nil || prev.snap == nil {
		s.fields[fieldRID] = &uiaTextFieldState{
			rev:            1,
			snap:           next,
			geom:           geom,
			lastAnchorByte: -1,
			lastCaretByte:  -1,
		}
		return uiaTextSyncDelta{}
	}
	textChanged := uiaTextContentChanged(prev.snap, next)
	selChanged := uiaSelectionChanged(prev.snap, next)
	if textChanged {
		edit := uiaTextEdit{fromRev: prev.rev, newEnd: next.u16Len, clampOnly: true}
		if !prev.snap.secure && !next.secure {
			edit = uiaComputePlainEdit(prev.rev, prev.snap, next)
		}
		prev.edits.push(edit)
		prev.rev++
	}
	prev.snap = next
	prev.geom = geom
	return uiaTextSyncDelta{TextChanged: textChanged, SelectionChanged: selChanged}
}

func uiaTextContentChanged(prev, next *uiaTextSnapshot) bool {
	if prev.secure != next.secure || prev.u16Len != next.u16Len {
		return true
	}
	if prev.secure {
		return prev.hasDocHash && next.hasDocHash && prev.docHash != next.docHash
	}
	return prev.text != next.text
}

func uiaSelectionChanged(prev, next *uiaTextSnapshot) bool {
	if prev.hasSelection != next.hasSelection {
		return true
	}
	if !prev.hasSelection {
		return false
	}
	return prev.anchorU16 != next.anchorU16 || prev.caretU16 != next.caretU16
}

func (st *uiaTextFieldState) remapRange(r uiaTextRangeState) uiaTextRangeState {
	start, end := r.startU16, r.endU16
	if r.rev == st.rev {
		return st.normalizeRange(r.fieldRID, start, end, start == end)
	}
	wasDeg := start == end
	if offset, ok := st.edits.findStart(r.rev); ok {
		for i := offset; i < st.edits.count; i++ {
			e := st.edits.buf[(st.edits.head+i)%uiaTextEditRingCap]
			start = uiaMapEditEndpoint(start, false, wasDeg, e)
			end = uiaMapEditEndpoint(end, true, wasDeg, e)
			end = max(end, start)
			wasDeg = start == end
		}
	}
	return st.normalizeRange(r.fieldRID, start, end, wasDeg)
}

func (st *uiaTextFieldState) normalizeRange(fieldRID int32, start, end int, keepDegenerate bool) uiaTextRangeState {
	snap := st.snap
	start = min(max(start, 0), snap.u16Len)
	end = min(max(end, 0), snap.u16Len)
	if end < start {
		start, end = end, start
	}
	if keepDegenerate || start == end {
		pos := snap.alignDownU16(start)
		return uiaTextRangeState{fieldRID: fieldRID, startU16: pos, endU16: pos, rev: st.rev}
	}
	ns := snap.alignDownU16(start)
	ne := snap.alignUpU16(end)
	ne = max(ne, ns)
	return uiaTextRangeState{fieldRID: fieldRID, startU16: ns, endU16: ne, rev: st.rev}
}

func uiaRuneUTF16Len(r rune) int {
	if n := utf16.RuneLen(r); n > 0 {
		return n
	}
	return 1
}

func uiaSanitizeText(s string) string {
	if s == "" {
		return ""
	}
	hasNUL := strings.IndexByte(s, 0) >= 0
	if !hasNUL && utf8.ValidString(s) {
		return s
	}
	valid := strings.ToValidUTF8(s, "\uFFFD")
	if !hasNUL {
		return valid
	}
	return strings.ReplaceAll(valid, "\x00", "")
}

func uiaIsCleanPlainText(s string) bool {
	return strings.IndexByte(s, 0) < 0 && utf8.ValidString(s)
}

func uiaBuildUTF16Checkpoints(text string) ([]uiaTextCheckpoint, int) {
	if text == "" {
		return nil, 0
	}
	cps := make([]uiaTextCheckpoint, 1, 1+len(text)/uiaTextCheckpointStep)
	u16Off := 0
	runeCount := 0
	for i, r := range text {
		if runeCount > 0 && runeCount%uiaTextCheckpointStep == 0 {
			cps = append(cps, uiaTextCheckpoint{byteOff: i, u16Off: u16Off})
		}
		u16Off += uiaRuneUTF16Len(r)
		runeCount++
	}
	return cps, u16Off
}

func (t *uiaTextSnapshot) u16ToByte(u16 int) int {
	if t == nil || t.secure || u16 <= 0 {
		return 0
	}
	if u16 >= t.u16Len {
		return len(t.text)
	}
	cpIdx := max(sort.Search(len(t.checkpoints), func(i int) bool {
		return t.checkpoints[i].u16Off > u16
	})-1, 0)
	byteOff := t.checkpoints[cpIdx].byteOff
	curU16 := t.checkpoints[cpIdx].u16Off
	for curU16 < u16 && byteOff < len(t.text) {
		r, sz := utf8.DecodeRuneInString(t.text[byteOff:])
		w := uiaRuneUTF16Len(r)
		if curU16+w > u16 {
			// Avoid splitting a UTF-16 surrogate pair.
			break
		}
		byteOff += sz
		curU16 += w
	}
	return byteOff
}

func (t *uiaTextSnapshot) byteToU16(b int) int {
	if t == nil || t.secure || b <= 0 {
		return 0
	}
	if b >= len(t.text) {
		return t.u16Len
	}
	cpIdx := max(sort.Search(len(t.checkpoints), func(i int) bool {
		return t.checkpoints[i].byteOff > b
	})-1, 0)
	byteOff := t.checkpoints[cpIdx].byteOff
	curU16 := t.checkpoints[cpIdx].u16Off
	for byteOff < b && byteOff < len(t.text) {
		r, sz := utf8.DecodeRuneInString(t.text[byteOff:])
		if byteOff+sz > b {
			break
		}
		byteOff += sz
		curU16 += uiaRuneUTF16Len(r)
	}
	return curU16
}

func (t *uiaTextSnapshot) alignDownU16(u16 int) int {
	if t == nil || u16 <= 0 {
		return 0
	}
	if u16 >= t.u16Len {
		return t.u16Len
	}
	if t.secure {
		return u16
	}
	if !t.hasCustomClusters {
		return t.byteToU16(t.u16ToByte(u16))
	}
	idx := sort.SearchInts(t.clusterStartsU16, u16)
	if idx < len(t.clusterStartsU16) && t.clusterStartsU16[idx] == u16 {
		return u16
	}
	if idx == 0 {
		return 0
	}
	return t.clusterStartsU16[idx-1]
}

func (t *uiaTextSnapshot) alignUpU16(u16 int) int {
	if t == nil || u16 <= 0 {
		return 0
	}
	if u16 >= t.u16Len {
		return t.u16Len
	}
	if t.secure {
		return u16
	}
	if !t.hasCustomClusters {
		b := t.u16ToByte(u16)
		aligned := t.byteToU16(b)
		if aligned == u16 {
			return u16
		}
		r, _ := utf8.DecodeRuneInString(t.text[b:])
		return min(aligned+uiaRuneUTF16Len(r), t.u16Len)
	}
	idx := sort.SearchInts(t.clusterStartsU16, u16)
	if idx >= len(t.clusterStartsU16) {
		return t.u16Len
	}
	return t.clusterStartsU16[idx]
}

func (t *uiaTextSnapshot) isClusterBoundary(u16 int) bool {
	if t == nil || u16 < 0 || u16 > t.u16Len {
		return false
	}
	if u16 == 0 || u16 == t.u16Len || t.secure {
		return true
	}
	if !t.hasCustomClusters {
		return t.alignDownU16(u16) == u16
	}
	idx := sort.SearchInts(t.clusterStartsU16, u16)
	return idx < len(t.clusterStartsU16) && t.clusterStartsU16[idx] == u16
}

func uiaClusterToOrigByte(clusterBytes []int, off int) (int, bool) {
	if off < 0 || off > len(clusterBytes) {
		return 0, false
	}
	sum := 0
	for i := range off {
		sum += clusterBytes[i]
	}
	return sum, true
}

func uiaOrigByteToCluster(clusterBytes []int, byteOff int) int {
	if byteOff <= 0 {
		return 0
	}
	pos := 0
	for i, sz := range clusterBytes {
		if pos+sz > byteOff {
			return i
		}
		pos += sz
	}
	return len(clusterBytes)
}

func uiaResolveSelectionBytes(at platform.AccessibleText, prev *uiaTextFieldState) (anchorByte, caretByte int, hasSel bool) {
	if at.Anchor == -1 && at.Caret == -1 {
		return -1, -1, false
	}
	maxLen := len(at.Text)
	if at.Selecting {
		if prev == nil || !prev.hasLastSel {
			return -1, -1, false
		}
		return min(max(prev.lastAnchorByte, 0), maxLen), min(max(prev.lastCaretByte, 0), maxLen), true
	}
	return min(max(at.Anchor, 0), maxLen), min(max(at.Caret, 0), maxLen), true
}

func uiaBuildFocusedSnapshot(at platform.AccessibleText, meta uiaTextFieldMeta, prev *uiaTextFieldState) (snap *uiaTextSnapshot, anchorByte, caretByte int, hasSel bool) {
	if meta.Secure {
		anchorByte, caretByte, hasSel = uiaResolveSelectionBytes(at, prev)
		snap = uiaBuildFocusedSecureSnapshot(at, meta, anchorByte, caretByte, hasSel)
		return snap, anchorByte, caretByte, hasSel
	}
	return uiaBuildPlainSnapshot(at, meta, true, prev)
}

func uiaBuildStaticPlainSnapshot(raw string, meta uiaTextFieldMeta) *uiaTextSnapshot {
	cleanDoc := uiaIsCleanPlainText(raw)
	text := uiaSanitizeText(raw)
	cps, u16Len := uiaBuildUTF16Checkpoints(text)
	snap := &uiaTextSnapshot{
		cleanDoc:             cleanDoc,
		text:                 text,
		u16Len:               u16Len,
		checkpoints:          cps,
		hasTrailingEmptyLine: strings.HasSuffix(text, "\n"),
		readOnly:             meta.ReadOnly,
		disabled:             meta.Disabled,
		busy:                 meta.Busy,
		canSelectText:        meta.CanSelectText && cleanDoc,
	}
	snap.wordStartsU16 = uiaFallbackWordStartsU16(snap)
	return snap
}

func uiaBuildPlainSnapshot(at platform.AccessibleText, meta uiaTextFieldMeta, interactive bool, prev *uiaTextFieldState) (snap *uiaTextSnapshot, anchorByte, caretByte int, hasSel bool) {
	cleanDoc := uiaIsCleanPlainText(at.Text)
	text := uiaSanitizeText(at.Text)
	cps, u16Len := uiaBuildUTF16Checkpoints(text)
	snap = &uiaTextSnapshot{
		interactive:          interactive,
		cleanDoc:             cleanDoc,
		text:                 text,
		u16Len:               u16Len,
		checkpoints:          cps,
		hasTrailingEmptyLine: strings.HasSuffix(text, "\n"),
		readOnly:             meta.ReadOnly,
		disabled:             meta.Disabled,
		busy:                 meta.Busy,
		canSelectText:        meta.CanSelectText && cleanDoc,
	}
	if interactive {
		anchorByte, caretByte, hasSel = uiaResolveSelectionBytes(at, prev)
	} else {
		anchorByte, caretByte, hasSel = -1, -1, false
	}
	if cleanDoc {
		if vlines, ok := uiaValidateAndCloneLines(at, false); ok && len(vlines) > 0 {
			uiaAttachPlainLines(snap, vlines)
		}
	}
	snap.wordStartsU16 = uiaResolveWordStartsU16(snap, cleanDoc)
	if interactive && hasSel && cleanDoc {
		snap.hasSelection = true
		snap.anchorU16 = snap.alignDownU16(snap.byteToU16(anchorByte))
		snap.caretU16 = snap.alignDownU16(snap.byteToU16(caretByte))
	}
	return snap, anchorByte, caretByte, hasSel
}

func uiaBuildUnfocusedSecureSnapshot(maskedLen int, meta uiaTextFieldMeta) *uiaTextSnapshot {
	return &uiaTextSnapshot{
		secure:   true,
		u16Len:   max(0, maskedLen),
		readOnly: meta.ReadOnly,
		disabled: meta.Disabled,
		busy:     meta.Busy,
	}
}

func uiaBuildFocusedSecureSnapshot(at platform.AccessibleText, meta uiaTextFieldMeta, anchorByte, caretByte int, hasSel bool) *uiaTextSnapshot {
	snap := &uiaTextSnapshot{
		secure:        true,
		interactive:   true,
		readOnly:      meta.ReadOnly,
		disabled:      meta.Disabled,
		busy:          meta.Busy,
		canSelectText: meta.CanSelectText,
	}
	vlines, ok := uiaValidateAndCloneLines(at, true)
	if !ok {
		snap.canSelectText = false
		return snap
	}
	if len(vlines) > 0 {
		uiaAttachSecureLines(snap, vlines, at.Text)
	} else {
		snap.origByteLen = 0
		snap.docHash = uiaKeyedDocHash("")
		snap.hasDocHash = true
	}
	if hasSel {
		snap.hasSelection = true
		snap.anchorU16 = uiaOrigByteToCluster(snap.origClusterBytes, anchorByte)
		snap.caretU16 = uiaOrigByteToCluster(snap.origClusterBytes, caretByte)
	}
	return snap
}

func uiaValidateAndCloneLines(at platform.AccessibleText, secure bool) ([]platform.TextLine, bool) {
	if !utf8.ValidString(at.Text) {
		return nil, false
	}
	if at.Source != nil && (at.Source.Count < 0 || (at.Source.Count > 0 && at.Source.At == nil)) {
		return nil, false
	}
	count := at.LineCount()
	if count < 0 || count > len(at.Text)+1 {
		return nil, false
	}
	if count == 0 {
		return nil, at.Text == ""
	}
	lines := make([]platform.TextLine, 0, count)
	expectedStart := 0
	for i := range count {
		src := at.Line(i)
		if !uiaValidateSingleLine(src, at.Text, expectedStart, i == count-1, secure) {
			return nil, false
		}
		cloned := platform.TextLine{
			ID:           src.ID,
			WrapIndex:    src.WrapIndex,
			Start:        src.Start,
			End:          src.End,
			X:            src.X,
			Y:            src.Y,
			Width:        src.Width,
			Height:       src.Height,
			RightToLeft:  src.RightToLeft,
			Clusters:     slices.Clone(src.Clusters),
			ClusterX:     slices.Clone(src.ClusterX),
			ClusterWidth: slices.Clone(src.ClusterWidth),
		}
		if !secure {
			cloned.WordStarts = slices.Clone(src.WordStarts)
		}
		lines = append(lines, cloned)
		expectedStart = cloned.End
	}
	if expectedStart != len(at.Text) {
		return nil, false
	}
	return lines, true
}

func uiaValidateSingleLine(l platform.TextLine, text string, expectedStart int, isLast, secure bool) bool {
	if l.Start != expectedStart || l.End < l.Start || l.End > len(text) {
		return false
	}
	if l.Start == l.End && text != "" && (!isLast || l.Start != len(text) || text[len(text)-1] != '\n') {
		return false
	}
	if l.Start < len(text) && !utf8.RuneStart(text[l.Start]) {
		return false
	}
	if l.End < len(text) && !utf8.RuneStart(text[l.End]) {
		return false
	}
	seg := text[l.Start:l.End]
	pos := 0
	for _, sz := range l.Clusters {
		if sz <= 0 || sz > len(seg)-pos {
			return false
		}
		pos += sz
		if pos < len(seg) && !utf8.RuneStart(seg[pos]) {
			return false
		}
	}
	if pos != len(seg) {
		return false
	}
	if secure {
		return true
	}
	prevWord := -1
	for _, wi := range l.WordStarts {
		if wi < 0 || wi >= len(l.Clusters) || wi <= prevWord {
			return false
		}
		prevWord = wi
	}
	return true
}

func uiaHasClusterGeom(l *platform.TextLine) bool {
	return len(l.Clusters) > 0 && len(l.ClusterX) == len(l.Clusters) && len(l.ClusterWidth) == len(l.Clusters)
}

func uiaAttachPlainLines(snap *uiaTextSnapshot, vlines []platform.TextLine) {
	totalClusters := 0
	for i := range vlines {
		totalClusters += len(vlines[i].Clusters)
	}
	clusterStarts := make([]int, 0, totalClusters+1)
	clusterStarts = append(clusterStarts, 0)
	lines := make([]uiaTextLine, len(vlines))
	wordStarts := make([]int, 0)
	anyWordStarts := false

	for i := range vlines {
		l := &vlines[i]
		startU16 := snap.byteToU16(l.Start)
		endU16 := snap.byteToU16(l.End)
		rawRect, hasRect := axplan.CleanRect(l.X, l.Y, l.Width, l.Height)
		pl := uiaTextLine{
			startU16:    startU16,
			endU16:      endU16,
			rawRect:     rawRect,
			hasRect:     hasRect,
			rightToLeft: l.RightToLeft,
		}
		hasGeom := uiaHasClusterGeom(l)
		if hasGeom {
			pl.hasClusters = true
			pl.clusters = make([]uiaTextClusterRaw, len(l.Clusters))
		}
		bytePos := l.Start
		wordIdx := 0
		for ci, sz := range l.Clusters {
			cs := snap.byteToU16(bytePos)
			bytePos += sz
			ce := snap.byteToU16(bytePos)
			if clusterStarts[len(clusterStarts)-1] != ce {
				clusterStarts = append(clusterStarts, ce)
			}
			if hasGeom {
				pl.clusters[ci] = uiaTextClusterRaw{
					startU16: cs,
					endU16:   ce,
					x:        l.ClusterX[ci],
					width:    l.ClusterWidth[ci],
				}
			}
			if wordIdx < len(l.WordStarts) && l.WordStarts[wordIdx] == ci {
				anyWordStarts = true
				wordStarts = append(wordStarts, cs)
				wordIdx++
			}
		}
		lines[i] = pl
	}
	if clusterStarts[len(clusterStarts)-1] != snap.u16Len {
		clusterStarts = append(clusterStarts, snap.u16Len)
	}
	snap.lines = lines
	snap.clusterStartsU16 = clusterStarts
	snap.hasCustomClusters = len(clusterStarts) > 1
	if anyWordStarts {
		snap.wordStartsU16 = uiaNormalizeStartsU16(wordStarts, snap.u16Len)
	}
}

func uiaAttachSecureLines(snap *uiaTextSnapshot, vlines []platform.TextLine, rawText string) {
	totalClusters := 0
	for i := range vlines {
		totalClusters += len(vlines[i].Clusters)
	}
	origClusters := make([]int, 0, totalClusters)
	lines := make([]uiaTextLine, len(vlines))
	for i := range vlines {
		l := &vlines[i]
		startCluster := len(origClusters)
		origClusters = append(origClusters, l.Clusters...)
		rawRect, hasRect := axplan.CleanRect(l.X, l.Y, l.Width, l.Height)
		pl := uiaTextLine{
			startU16:    startCluster,
			endU16:      len(origClusters),
			rawRect:     rawRect,
			hasRect:     hasRect,
			rightToLeft: l.RightToLeft,
		}
		if uiaHasClusterGeom(l) {
			pl.hasClusters = true
			pl.clusters = make([]uiaTextClusterRaw, len(l.Clusters))
			for ci := range l.Clusters {
				idx := startCluster + ci
				pl.clusters[ci] = uiaTextClusterRaw{
					startU16: idx,
					endU16:   idx + 1,
					x:        l.ClusterX[ci],
					width:    l.ClusterWidth[ci],
				}
			}
		}
		lines[i] = pl
	}
	snap.u16Len = len(origClusters)
	snap.origClusterBytes = origClusters
	snap.origByteLen = len(rawText)
	snap.docHash = uiaKeyedDocHash(rawText)
	snap.hasDocHash = true
	snap.lines = lines
	// Explicitly discard WordStarts and trailing newline signal for Secure fields.
	snap.wordStartsU16 = nil
	snap.hasTrailingEmptyLine = false
}

func uiaResolveWordStartsU16(snap *uiaTextSnapshot, cleanDoc bool) []int {
	if snap.secure || snap.u16Len == 0 {
		return nil
	}
	if cleanDoc && len(snap.wordStartsU16) > 0 {
		return snap.wordStartsU16
	}
	return uiaFallbackWordStartsU16(snap)
}

func uiaIsWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func uiaFallbackWordStartsU16(snap *uiaTextSnapshot) []int {
	if snap.u16Len == 0 {
		return nil
	}
	var out []int
	u16Off := 0
	prevKind := 0 // 0=start/space, 1=word, 2=punct
	for _, r := range snap.text {
		kind := 2
		if unicode.IsMark(r) && prevKind != 0 {
			kind = prevKind
		} else if unicode.IsSpace(r) {
			kind = 0
		} else if uiaIsWordRune(r) {
			kind = 1
		}
		if kind != 0 && kind != prevKind {
			out = append(out, snap.alignDownU16(u16Off))
		}
		prevKind = kind
		u16Off += uiaRuneUTF16Len(r)
	}
	return uiaNormalizeStartsU16(out, snap.u16Len)
}

func uiaNormalizeStartsU16(starts []int, u16Len int) []int {
	if u16Len == 0 {
		return nil
	}
	slices.Sort(starts)
	out := make([]int, 0, len(starts)+1)
	out = append(out, 0)
	for _, s := range starts {
		if s <= 0 || s >= u16Len {
			continue
		}
		if out[len(out)-1] != s {
			out = append(out, s)
		}
	}
	return out
}

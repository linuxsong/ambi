package text

import (
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	// Inline stack buffer capacities for DirectWrite fallback UTF-16 encoding.
	// Graphemes or locale tags exceeding these sizes fall back to a heap slice.
	dwFallbackInlineUTF16Cap  = 16
	dwFallbackInlineLocaleCap = 32

	// Default capacities for bounded DirectWrite fallback caches.
	defaultDWFallbackHitsCap   = 1024
	defaultDWFallbackMissesCap = 1024
	defaultDWFallbackFacesCap  = 256

	dwReadingDirectionLeftToRight uint32 = 0
)

// trimLeadingIgnorables returns the subslice of g starting at its first
// non-ignorable rune, or nil when every rune is ignorable. Non-leading
// variation selectors (U+FE0E/U+FE0F/IVS) and joiners (ZWJ/ZWNJ) are preserved
// so DirectWrite sees exact presentation and ligature context.
func trimLeadingIgnorables(g []rune) []rune {
	for i, r := range g {
		if !ignorable(r) {
			return g[i:]
		}
	}
	return nil
}

// encodeFallbackRunesUTF16 encodes g starting at its first non-ignorable rune
// into dst as UTF-16 code units, preserving non-leading variation selectors
// and joiners. When the encoded sequence fits in dst, it returns a subslice of
// dst with usedHeap=false; otherwise it allocates a heap slice and returns
// usedHeap=true.
func encodeFallbackRunesUTF16(dst []uint16, g []rune) (buf []uint16, usedHeap bool) {
	trimmed := trimLeadingIgnorables(g)
	if len(trimmed) == 0 {
		return nil, false
	}
	need := 0
	for _, r := range trimmed {
		need += utf16RuneLen(r)
	}
	out := dst[:0]
	if need > len(dst) {
		out = make([]uint16, 0, need)
		usedHeap = true
	}
	for _, r := range trimmed {
		out = utf16.AppendRune(out, r)
	}
	return out, usedHeap
}

func utf16RuneLen(r rune) int {
	if r >= 0x10000 && r <= utf8.MaxRune {
		return 2
	}
	return 1
}

// encodeLocaleUTF16NUL encodes locale into a NUL-terminated UTF-16 slice. Any
// embedded NUL code points terminate the tag early. Empty locale encodes to a
// single NUL code unit so COM callbacks always expose a valid non-NULL pointer.
func encodeLocaleUTF16NUL(dst []uint16, locale string) (buf []uint16, usedHeap bool) {
	need := 1 // trailing NUL
	for _, r := range locale {
		if r == 0 {
			break
		}
		need += utf16RuneLen(r)
	}
	out := dst[:0]
	if need > len(dst) {
		out = make([]uint16, 0, need)
		usedHeap = true
	}
	for _, r := range locale {
		if r == 0 {
			break
		}
		out = utf16.AppendRune(out, r)
	}
	out = append(out, 0)
	return out, usedHeap
}

// fallbackQueryKeyText builds the DirectWrite fallback cache key for g,
// skipping only leading ignorables while preserving trailing variation
// selectors and joiners so distinct presentation sequences do not collide.
func fallbackQueryKeyText(g []rune) string {
	trimmed := trimLeadingIgnorables(g)
	if len(trimmed) == 0 {
		return ""
	}
	return string(trimmed)
}

func isHighSurrogate(u uint16) bool { return u >= 0xD800 && u <= 0xDBFF }
func isLowSurrogate(u uint16) bool  { return u >= 0xDC00 && u <= 0xDFFF }

// dwMappedCoversQuery reports whether a DirectWrite MapCharacters result of
// mappedLen UTF-16 code units covers the entire query cluster. Trailing
// unmapped code units are accepted only when mappedLen does not bisect a
// UTF-16 surrogate pair and every remaining code point is ignorable.
func dwMappedCoversQuery(utf16Units []uint16, mappedLen uint32) bool {
	total := len(utf16Units)
	if mappedLen == 0 || uint64(mappedLen) > uint64(total) {
		return false
	}
	n := int(mappedLen)
	if n == total {
		return true
	}
	if isHighSurrogate(utf16Units[n-1]) && isLowSurrogate(utf16Units[n]) {
		return false
	}
	for _, r := range utf16.Decode(utf16Units[n:]) {
		if !ignorable(r) {
			return false
		}
	}
	return true
}

// dwFallbackScaleValid reports whether the scale output from MapCharacters is a
// finite positive float32.
func dwFallbackScaleValid(scale float32) bool {
	f := float64(scale)
	return scale > 0 && !math.IsNaN(f) && !math.IsInf(f, 0)
}

// dwAtomicAddRef increments a COM reference count without resurrecting a
// zero/released object or overflowing int32.
func dwAtomicAddRef(refs *atomic.Int32) uint32 {
	if refs == nil {
		return 0
	}
	for {
		n := refs.Load()
		if n <= 0 {
			return 0
		}
		if n == math.MaxInt32 {
			return uint32(n)
		}
		if refs.CompareAndSwap(n, n+1) {
			return uint32(n + 1)
		}
	}
}

// dwAtomicRelease decrements a COM reference count without underflowing below
// zero. freed is true for the single transition from 1 to 0.
func dwAtomicRelease(refs *atomic.Int32) (remaining uint32, freed bool) {
	if refs == nil {
		return 0, false
	}
	for {
		n := refs.Load()
		if n <= 0 {
			return 0, false
		}
		next := n - 1
		if refs.CompareAndSwap(n, next) {
			return uint32(next), next == 0
		}
	}
}

// dwTextRangeAt implements IDWriteTextAnalysisSource::GetTextAtPosition range
// arithmetic in UTF-16 code units. Positions at or beyond textLen report ok=false
// (signaling NULL textString, 0 textLength, and S_OK to DirectWrite).
func dwTextRangeAt(textLen, pos uint32) (offset, length uint32, ok bool) {
	if pos >= textLen {
		return 0, 0, false
	}
	return pos, textLen - pos, true
}

// dwTextRangeBefore implements IDWriteTextAnalysisSource::GetTextBeforePosition
// range arithmetic in UTF-16 code units (always returning the contiguous prefix
// starting at offset 0). Position 0 or positions past textLen report ok=false
// (NULL textString, 0 textLength, S_OK).
func dwTextRangeBefore(textLen, pos uint32) (length uint32, ok bool) {
	if pos == 0 || pos > textLen {
		return 0, false
	}
	return pos, true
}

// dwAttrLengthAt returns the remaining UTF-16 code unit span covered by a
// uniform locale or number-substitution run starting at pos.
func dwAttrLengthAt(textLen, pos uint32) uint32 {
	if pos >= textLen {
		return 0
	}
	return textLen - pos
}

// dwTextSourceState mirrors the pure-Go state machine of the native Windows
// IDWriteTextAnalysisSource COM server so all refcount and text-slice rules are
// unit-tested across platforms.
type dwTextSourceState struct {
	refs       atomic.Int32
	text       []uint16
	locale     []uint16
	readingDir uint32
}

func newDWTextSourceState(runes []rune, locale string) *dwTextSourceState {
	var textInline [dwFallbackInlineUTF16Cap]uint16
	var locInline [dwFallbackInlineLocaleCap]uint16
	text, _ := encodeFallbackRunesUTF16(textInline[:], runes)
	loc, _ := encodeLocaleUTF16NUL(locInline[:], locale)
	st := &dwTextSourceState{
		text:       slices.Clone(text),
		locale:     slices.Clone(loc),
		readingDir: dwReadingDirectionLeftToRight,
	}
	st.refs.Store(1)
	return st
}

func (s *dwTextSourceState) addRef() uint32 {
	if s == nil {
		return 0
	}
	return dwAtomicAddRef(&s.refs)
}

func (s *dwTextSourceState) release() (uint32, bool) {
	if s == nil {
		return 0, false
	}
	return dwAtomicRelease(&s.refs)
}

func (s *dwTextSourceState) textAtPosition(pos uint32) ([]uint16, bool) {
	if s == nil {
		return nil, false
	}
	off, n, ok := dwTextRangeAt(uint32(len(s.text)), pos)
	if !ok {
		return nil, false
	}
	return s.text[off : off+n], true
}

func (s *dwTextSourceState) textBeforePosition(pos uint32) ([]uint16, bool) {
	if s == nil {
		return nil, false
	}
	n, ok := dwTextRangeBefore(uint32(len(s.text)), pos)
	if !ok {
		return nil, false
	}
	return s.text[:n], true
}

func (s *dwTextSourceState) localeAtPosition(pos uint32) (uint32, []uint16) {
	if s == nil {
		return 0, nil
	}
	return dwAttrLengthAt(uint32(len(s.text)), pos), s.locale
}

func (s *dwTextSourceState) numberSubstitutionAtPosition(pos uint32) uint32 {
	if s == nil {
		return 0
	}
	return dwAttrLengthAt(uint32(len(s.text)), pos)
}

// boundedKeySet is an O(1) bounded FIFO set used for negative fallback caches.
type boundedKeySet[K comparable] struct {
	cap   int
	ring  []K
	head  int
	items map[K]struct{}
}

func newBoundedKeySet[K comparable](capacity int) boundedKeySet[K] {
	if capacity <= 0 {
		return boundedKeySet[K]{}
	}
	return boundedKeySet[K]{
		cap:   capacity,
		items: make(map[K]struct{}),
	}
}

func (s *boundedKeySet[K]) len() int {
	return len(s.items)
}

func (s *boundedKeySet[K]) has(k K) bool {
	if len(s.items) == 0 {
		return false
	}
	_, ok := s.items[k]
	return ok
}

// add inserts k into s. When s is at capacity, the oldest entry is evicted and
// returned with evicted=true.
func (s *boundedKeySet[K]) add(k K) (oldest K, evicted bool) {
	if s.cap <= 0 {
		return oldest, false
	}
	if _, exists := s.items[k]; exists {
		return oldest, false
	}
	if s.items == nil {
		s.items = make(map[K]struct{})
	}
	if len(s.ring) < s.cap {
		s.ring = append(s.ring, k)
		s.items[k] = struct{}{}
		return oldest, false
	}
	oldest = s.ring[s.head]
	delete(s.items, oldest)
	s.ring[s.head] = k
	s.head++
	if s.head == s.cap {
		s.head = 0
	}
	s.items[k] = struct{}{}
	return oldest, true
}

// boundedMap is an O(1) bounded FIFO map used for positive fallback query and
// font metadata caches.
type boundedMap[K comparable, V any] struct {
	cap   int
	ring  []K
	head  int
	items map[K]V
}

func newBoundedMap[K comparable, V any](capacity int) boundedMap[K, V] {
	if capacity <= 0 {
		return boundedMap[K, V]{}
	}
	return boundedMap[K, V]{
		cap:   capacity,
		items: make(map[K]V),
	}
}

func (m *boundedMap[K, V]) len() int {
	return len(m.items)
}

func (m *boundedMap[K, V]) get(k K) (V, bool) {
	if len(m.items) == 0 {
		var zero V
		return zero, false
	}
	v, ok := m.items[k]
	return v, ok
}

// put stores k->v in m. Updating an existing key keeps its slot without
// eviction; inserting past capacity evicts the oldest key.
func (m *boundedMap[K, V]) put(k K, v V) (evictK K, evictV V, evicted bool) {
	if m.cap <= 0 {
		return evictK, evictV, false
	}
	if m.items == nil {
		m.items = make(map[K]V)
	}
	if _, exists := m.items[k]; exists {
		m.items[k] = v
		return evictK, evictV, false
	}
	if len(m.ring) < m.cap {
		m.ring = append(m.ring, k)
		m.items[k] = v
		return evictK, evictV, false
	}
	evictK = m.ring[m.head]
	evictV = m.items[evictK]
	delete(m.items, evictK)
	m.ring[m.head] = k
	m.head++
	if m.head == m.cap {
		m.head = 0
	}
	m.items[k] = v
	return evictK, evictV, true
}

// canonicalWinFontPath normalizes a Windows font file path for case- and
// separator-insensitive deduplication across static discovery and DirectWrite.
func canonicalWinFontPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	path = strings.ReplaceAll(path, "/", `\`)
	prefix := ""
	if strings.HasPrefix(path, `\\`) {
		prefix = `\\`
		path = strings.TrimLeft(path, `\`)
	}
	for strings.Contains(path, `\\`) {
		path = strings.ReplaceAll(path, `\\`, `\`)
	}
	return strings.ToLower(prefix + path)
}

type dwFontKey struct {
	normPath string
	index    int
}

type dwFallbackQueryKey struct {
	text       string
	locale     string
	weight     Weight
	italic     bool
	allowEmoji bool
}

type dwFallbackQuery struct {
	utf16  []uint16
	locale string
	weight Weight
	italic bool
}

type dwFallbackResult struct {
	path  string
	index int
}

type dwFontMeta struct {
	normPath string
	path     string
	index    int
	desc     faceDesc
	color    ColorFormat
	ok       bool
}

type dwFallbackCache struct {
	hits      boundedMap[dwFallbackQueryKey, dwFallbackResult]
	misses    boundedKeySet[dwFallbackQueryKey]
	faces     boundedMap[dwFontKey, *dwFontMeta]
	comCalls  uint64
	fileLoads uint64
}

func newDWFallbackCache(hitsCap, missesCap, facesCap int) *dwFallbackCache {
	return &dwFallbackCache{
		hits:   newBoundedMap[dwFallbackQueryKey, dwFallbackResult](hitsCap),
		misses: newBoundedKeySet[dwFallbackQueryKey](missesCap),
		faces:  newBoundedMap[dwFontKey, *dwFontMeta](facesCap),
	}
}

// dwFallbackState holds the lazy DirectWrite system font fallback handle and
// bounded deduplication caches for one FontSystem (accessed under fs.mu).
type dwFallbackState struct {
	engine    *dwFontFallback
	initTried bool
	cache     *dwFallbackCache
	queryFn   func(dwFallbackQuery) (dwFallbackResult, bool)
}

func newDWFallbackState() *dwFallbackState {
	return &dwFallbackState{
		cache: newDWFallbackCache(defaultDWFallbackHitsCap, defaultDWFallbackMissesCap, defaultDWFallbackFacesCap),
	}
}

func (s *dwFallbackState) close() {
	if s == nil {
		return
	}
	if s.engine != nil {
		s.engine.close()
		s.engine = nil
	}
	s.initTried = true
}

func (s *dwFallbackState) query(q dwFallbackQuery) (dwFallbackResult, bool) {
	if s.queryFn != nil {
		s.cache.comCalls++
		return s.queryFn(q)
	}
	if !s.initTried {
		s.initTried = true
		s.engine = newDWFontFallback()
	}
	if s.engine == nil {
		return dwFallbackResult{}, false
	}
	s.cache.comCalls++
	return s.engine.mapCharacters(q)
}

func (fs *FontSystem) ensureDWFallback() *dwFallbackState {
	if fs.dwFallback == nil {
		fs.dwFallback = newDWFallbackState()
	}
	return fs.dwFallback
}

func (fs *FontSystem) fallbackLocaleDW(ch *chain, g []rune) string {
	return fs.scriptLocaleTag(graphemeScript(g), ch.key.lang)
}

// fallbackFaceDW queries DirectWrite's system font fallback when the static
// fallback chain fails to cover g, deduplicating hits by canonical (path,
// faceIndex), enforcing cmap coverage before loading, and bounding negative
// cache memory.
func (fs *FontSystem) fallbackFaceDW(ch *chain, g []rune, allowEmoji bool) *faceRec {
	if !fs.directWrite || len(g) == 0 {
		return nil
	}
	queryText := fallbackQueryKeyText(g)
	if queryText == "" {
		return nil
	}
	w := ch.key.w
	if w == 0 {
		w = WeightRegular
	}
	locale := fs.fallbackLocaleDW(ch, g)
	qk := dwFallbackQueryKey{
		text:       queryText,
		locale:     locale,
		weight:     w,
		italic:     ch.key.italic,
		allowEmoji: allowEmoji,
	}
	st := fs.ensureDWFallback()
	if st.cache.misses.has(qk) {
		return nil
	}

	res, cachedHit := st.cache.hits.get(qk)
	if !cachedHit {
		var u16Inline [dwFallbackInlineUTF16Cap]uint16
		u16, _ := encodeFallbackRunesUTF16(u16Inline[:], g)
		if len(u16) == 0 {
			return nil
		}
		var ok bool
		res, ok = st.query(dwFallbackQuery{
			utf16:  u16,
			locale: locale,
			weight: w,
			italic: ch.key.italic,
		})
		if !ok || res.path == "" || res.index < 0 {
			st.cache.misses.add(qk)
			return nil
		}
	}

	meta := fs.resolveDWFallbackMeta(st, res.path, res.index)
	if meta == nil || !meta.ok || (meta.color != NoColor && !allowEmoji) {
		st.cache.misses.add(qk)
		return nil
	}
	if !fs.cmapCoversKey(fontKey{meta.path, meta.index}, g) {
		if !cachedHit {
			st.cache.misses.add(qk)
		}
		return nil
	}

	r := fs.instantiateFallbackFace(meta.path, meta.index, meta.desc, meta.color, w, ch.key.italic)
	if r == nil || containsFace(ch.faces, r) || !fs.coversAll(r, g) {
		if !cachedHit {
			st.cache.misses.add(qk)
		}
		return nil
	}
	if !cachedHit {
		st.cache.hits.put(qk, dwFallbackResult{path: meta.path, index: meta.index})
	}
	ch.faces = slices.Insert(ch.faces, ch.fallbackAt, r)
	ch.fallbackAt++
	return r
}

// cmapCoversKey applies the read-only cmap gate before registering or loading
// a fallback face. When no standalone cmap is cached, it returns true so
// coversAll performs the authoritative check.
func (fs *FontSystem) cmapCoversKey(k fontKey, g []rune) bool {
	ent := fs.cmaps[k]
	if ent == nil || ent.cm == nil {
		return true
	}
	for _, r := range g {
		if ignorable(r) {
			continue
		}
		if _, ok := ent.cm.Lookup(r); !ok {
			return false
		}
	}
	return true
}

func (fs *FontSystem) resolveDWFallbackMeta(st *dwFallbackState, path string, index int) *dwFontMeta {
	norm := canonicalWinFontPath(path)
	if norm == "" || index < 0 {
		return nil
	}
	fk := dwFontKey{normPath: norm, index: index}
	if meta, ok := st.cache.faces.get(fk); ok {
		return meta
	}

	canonPath := fs.matchRegisteredPath(norm, path)
	meta := &dwFontMeta{normPath: norm, path: canonPath, index: index}
	st.cache.fileLoads++

	desc, col, cmEnt, ok := describeFallbackFile(canonPath, index)
	if ok {
		meta.desc = desc
		meta.color = col
		meta.ok = true
		k := fontKey{canonPath, index}
		if cmEnt != nil && fs.cmaps[k] == nil {
			fs.cmaps[k] = cmEnt
		}
	}
	st.cache.faces.put(fk, meta)
	return meta
}

// matchRegisteredPath aligns path with any already-registered font file whose
// canonical Windows path matches norm so fs.recs, fs.fonts, and fs.cmaps share
// one key regardless of path casing or slash style.
func (fs *FontSystem) matchRegisteredPath(norm, fallback string) string {
	for _, r := range fs.faces {
		if r != nil && r.path != "" && !strings.HasPrefix(r.path, "go:") && canonicalWinFontPath(r.path) == norm {
			return r.path
		}
	}
	return fallback
}

func describeFallbackFile(path string, index int) (faceDesc, ColorFormat, *cmapEntry, bool) {
	f, ld, err := openFace(path, index)
	if err != nil {
		return faceDesc{}, NoColor, nil, false
	}
	defer f.Close()
	desc, _ := describeLoader(ld, nil)
	col := detectColorFormat(ld)
	var cmEnt *cmapEntry
	if cm, err := readCmapFromLoader(ld); err == nil {
		cmEnt = &cmapEntry{cm: cm}
	}
	return desc, col, cmEnt, true
}

func (fs *FontSystem) instantiateFallbackFace(path string, index int, desc faceDesc, color ColorFormat, w Weight, wantItalic bool) *faceRec {
	recs := expandFaceRecs(desc, path, index)
	if len(recs) == 0 {
		return nil
	}
	picked := pickCSSWeight(recs, w)
	if picked == nil {
		return nil
	}
	picked.color = color
	reg := fs.register(picked)
	if reg == nil || reg.id == 0 {
		return nil
	}
	if wantItalic && !reg.italic && reg.slant == slantNormal && reg.color == NoColor {
		reg = fs.obliqueTwin(reg)
	}
	return fs.withSyntheticBold(reg, w)
}

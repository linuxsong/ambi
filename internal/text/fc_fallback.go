package text

import (
	"math"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// Inline stack buffer capacity for unique non-ignorable runes sent to
	// Fontconfig FcCharSet. Clusters exceeding this size fall back to the heap.
	fcFallbackInlineRunesCap = 16

	// Default capacities for bounded Fontconfig fallback caches.
	defaultFCFallbackHitsCap   = 1024
	defaultFCFallbackMissesCap = 1024
	defaultFCFallbackFacesCap  = 256

	// Fontconfig integer constants from <fontconfig/fontconfig.h>.
	fcWeightThin       int32 = 0
	fcWeightExtraLight int32 = 40
	fcWeightLight      int32 = 50
	fcWeightRegular    int32 = 80
	fcWeightMedium     int32 = 100
	fcWeightSemiBold   int32 = 180
	fcWeightBold       int32 = 200
	fcWeightExtraBold  int32 = 205
	fcWeightBlack      int32 = 210

	fcSlantRoman  int32 = 0
	fcSlantItalic int32 = 100
)

type fcWeightStop struct {
	css Weight
	fc  int32
}

var fcWeightStops = [9]fcWeightStop{
	{WeightThin, fcWeightThin},
	{WeightExtraLight, fcWeightExtraLight},
	{WeightLight, fcWeightLight},
	{WeightRegular, fcWeightRegular},
	{WeightMedium, fcWeightMedium},
	{WeightSemiBold, fcWeightSemiBold},
	{WeightBold, fcWeightBold},
	{WeightExtraBold, fcWeightExtraBold},
	{WeightHeavy, fcWeightBlack},
}

// fcFontWeight maps CSS font weights (100..900) to Fontconfig FC_WEIGHT_* values.
// Zero defaults to regular; intermediate weights interpolate linearly between stops.
func fcFontWeight(w Weight) int32 {
	if w == 0 {
		w = WeightRegular
	}
	if w <= fcWeightStops[0].css {
		return fcWeightStops[0].fc
	}
	last := fcWeightStops[len(fcWeightStops)-1]
	if w >= last.css {
		return last.fc
	}
	for i := 1; i < len(fcWeightStops); i++ {
		lo, hi := fcWeightStops[i-1], fcWeightStops[i]
		if w == hi.css {
			return hi.fc
		}
		if w < hi.css {
			frac := float64(w-lo.css) / float64(hi.css-lo.css)
			return lo.fc + int32(math.Round(frac*float64(hi.fc-lo.fc)))
		}
	}
	return fcWeightRegular
}

// fcFontSlant maps an italic preference to Fontconfig FC_SLANT_* values.
func fcFontSlant(italic bool) int32 {
	if italic {
		return fcSlantItalic
	}
	return fcSlantRoman
}

// fcLangTag converts a BCP 47 tag into the lowercase orth language format
// understood by Fontconfig. Script subtags are not recognized by Fontconfig, so
// Chinese variants map explicitly to zh-cn, zh-tw, or zh-hk to avoid falling
// back to the first TTC face (often Japanese), and non-CJK tags drop script
// subtags while preserving region.
func fcLangTag(tag string) string {
	if i := strings.IndexByte(tag, 0); i >= 0 {
		tag = tag[:i]
	}
	canon := canonLang(strings.TrimSpace(tag))
	if canon == "" {
		return ""
	}
	switch cjkOf(canon) {
	case cjkSC:
		return "zh-cn"
	case cjkTC:
		return "zh-tw"
	case cjkHK:
		return "zh-hk"
	case cjkJP:
		return "ja"
	case cjkKR:
		return "ko"
	case cjkNone, numCJK:
	}
	lang, _, region := langParts(canon)
	if region != "" {
		return strings.ToLower(lang + "-" + region)
	}
	return lang
}

// isSFNTFontPath reports whether path names a supported SFNT disk font file.
func isSFNTFontPath(path string) bool {
	if path == "" {
		return false
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".ttf", ".ttc", ".otf", ".otc":
		return true
	default:
		return false
	}
}

// normalizeFCFaceIndex unpacks the TTC face index from the lower 16 bits of
// Fontconfig's FC_INDEX (the upper 16 bits encode named variable instances).
func normalizeFCFaceIndex(idx int32) int {
	return int(uint32(idx) & 0xffff)
}

// extractFCFallbackRunes collects unique, valid, non-ignorable runes from g
// into dst. When the result fits in dst, it returns a subslice of dst with
// usedHeap=false; otherwise it allocates a heap slice and returns usedHeap=true.
func extractFCFallbackRunes(dst []rune, g []rune) (buf []rune, usedHeap bool) {
	trimmed := trimLeadingIgnorables(g)
	if len(trimmed) == 0 {
		return nil, false
	}
	out := dst[:0]
	for _, r := range trimmed {
		if r < 0 || r > utf8.MaxRune || ignorable(r) || slices.Contains(out, r) {
			continue
		}
		if len(out) == len(dst) && !usedHeap {
			grown := make([]rune, len(out), max(len(out)*2, len(out)+1))
			copy(grown, out)
			out = grown
			usedHeap = true
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, usedHeap
}

type fcFallbackQueryKey struct {
	text       string
	locale     string
	weight     Weight
	italic     bool
	allowEmoji bool
}

type fcFallbackQuery struct {
	runes      []rune
	locale     string
	weight     Weight
	italic     bool
	allowEmoji bool
}

type fcFallbackCandidate struct {
	path       string
	index      int
	color      bool
	hasCharset bool
	coversAll  bool
}

type fcFontMeta struct {
	path  string
	index int
	desc  faceDesc
	color ColorFormat
	ok    bool
}

type fcFallbackCache struct {
	hits      boundedMap[fcFallbackQueryKey, fcFallbackCandidate]
	misses    boundedKeySet[fcFallbackQueryKey]
	faces     boundedMap[fontKey, *fcFontMeta]
	fcCalls   uint64
	fileLoads uint64
}

func newFCFallbackCache(hitsCap, missesCap, facesCap int) *fcFallbackCache {
	return &fcFallbackCache{
		hits:   newBoundedMap[fcFallbackQueryKey, fcFallbackCandidate](hitsCap),
		misses: newBoundedKeySet[fcFallbackQueryKey](missesCap),
		faces:  newBoundedMap[fontKey, *fcFontMeta](facesCap),
	}
}

// fcFallbackState holds bounded deduplication caches and an optional test
// query hook for Fontconfig per-character fallback on one FontSystem. All
// fields except queryFn snapshots are accessed strictly under FontSystem.mu.
type fcFallbackState struct {
	cache    *fcFallbackCache
	queryFn  func(fcFallbackQuery) ([]fcFallbackCandidate, bool)
	disabled bool
	closed   bool
}

func newFCFallbackState() *fcFallbackState {
	return &fcFallbackState{
		cache: newFCFallbackCache(defaultFCFallbackHitsCap, defaultFCFallbackMissesCap, defaultFCFallbackFacesCap),
	}
}

func (s *fcFallbackState) close() {
	if s == nil {
		return
	}
	s.closed = true
	s.disabled = true
}

func (fs *FontSystem) ensureFCFallback() *fcFallbackState {
	if fs.fcFallback == nil {
		fs.fcFallback = newFCFallbackState()
	}
	return fs.fcFallback
}

func (fs *FontSystem) fcFallbackEnabled() bool {
	if fs.closed || !fs.system || fs.coreText || fs.directWrite {
		return false
	}
	if fs.fcFallback != nil {
		if fs.fcFallback.closed || fs.fcFallback.disabled {
			return false
		}
		if fs.fcFallback.queryFn != nil {
			return true
		}
	}
	return fontconfigFallbackAvailable()
}

func (fs *FontSystem) fcStateValidLocked(st *fcFallbackState) bool {
	return !fs.closed && fs.fcFallback == st && !st.closed
}

func (fs *FontSystem) fallbackLocaleFC(ch *chain, g []rune) string {
	return fcLangTag(fs.scriptLocaleTag(graphemeScript(g), ch.key.lang))
}

func fcCanAttemptCandidate(cand fcFallbackCandidate, allowEmoji bool) (int, bool) {
	if cand.path == "" || cand.index < 0 || int64(cand.index) > math.MaxInt32 || !isSFNTFontPath(cand.path) {
		return 0, false
	}
	if cand.color && !allowEmoji {
		return 0, false
	}
	if cand.hasCharset && !cand.coversAll {
		return 0, false
	}
	return normalizeFCFaceIndex(int32(cand.index)), true
}

func runFCFallbackQuery(queryFn func(fcFallbackQuery) ([]fcFallbackCandidate, bool), q fcFallbackQuery) ([]fcFallbackCandidate, bool) {
	if queryFn != nil {
		return queryFn(q)
	}
	return fcFontSortQuery(q)
}

// fallbackFaceFC queries Fontconfig's FcFontSort when the static fallback chain
// fails to cover g. Fontconfig C calls and disk metadata reads execute with
// FontSystem.mu released; after reacquiring mu every path checks fs.closed
// before mutating state or publishing faces.
func (fs *FontSystem) fallbackFaceFC(ch *chain, g []rune, allowEmoji bool) *faceRec {
	if !fs.fcFallbackEnabled() || len(g) == 0 {
		return nil
	}
	queryText := fallbackQueryKeyText(g)
	if queryText == "" {
		return nil
	}
	var runeInline [fcFallbackInlineRunesCap]rune
	queryRunes, _ := extractFCFallbackRunes(runeInline[:], g)
	if len(queryRunes) == 0 {
		return nil
	}
	w := ch.key.w
	if w == 0 {
		w = WeightRegular
	}
	locale := fs.fallbackLocaleFC(ch, g)
	qk := fcFallbackQueryKey{
		text:       queryText,
		locale:     locale,
		weight:     w,
		italic:     ch.key.italic,
		allowEmoji: allowEmoji,
	}
	st := fs.ensureFCFallback()
	if st.cache.misses.has(qk) {
		return nil
	}

	var one [1]fcFallbackCandidate
	cands, cachedHit := fs.loadFCFallbackCandidatesLocked(st, qk, fcFallbackQuery{
		runes:      queryRunes,
		locale:     locale,
		weight:     w,
		italic:     ch.key.italic,
		allowEmoji: allowEmoji,
	}, &one)
	if !fs.fcStateValidLocked(st) {
		return nil
	}
	if len(cands) == 0 {
		st.cache.misses.add(qk)
		return nil
	}

	return fs.pickFCFallbackCandidateLocked(st, ch, qk, g, w, allowEmoji, cands, cachedHit)
}

func (fs *FontSystem) queryFCFallbackUnlocked(
	queryFn func(fcFallbackQuery) ([]fcFallbackCandidate, bool),
	q fcFallbackQuery,
) ([]fcFallbackCandidate, bool) {
	fs.mu.Unlock()
	defer fs.mu.Lock()
	return runFCFallbackQuery(queryFn, q)
}

func (fs *FontSystem) describeFCFallbackUnlocked(path string, index int) (faceDesc, ColorFormat, *cmapEntry, bool) {
	fs.mu.Unlock()
	defer fs.mu.Lock()
	return describeFallbackFile(path, index)
}

func (fs *FontSystem) loadFCFallbackCandidatesLocked(
	st *fcFallbackState,
	qk fcFallbackQueryKey,
	q fcFallbackQuery,
	one *[1]fcFallbackCandidate,
) (cands []fcFallbackCandidate, cachedHit bool) {
	if cand, ok := st.cache.hits.get(qk); ok {
		one[0] = cand
		return one[:], true
	}
	queryFn := st.queryFn
	st.cache.fcCalls++
	res, ok := fs.queryFCFallbackUnlocked(queryFn, q)
	if !fs.fcStateValidLocked(st) || !ok {
		return nil, false
	}
	return res, false
}

func (fs *FontSystem) pickFCFallbackCandidateLocked(
	st *fcFallbackState,
	ch *chain,
	qk fcFallbackQueryKey,
	g []rune,
	w Weight,
	allowEmoji bool,
	cands []fcFallbackCandidate,
	cachedHit bool,
) *faceRec {
	for _, cand := range cands {
		faceIdx, ok := fcCanAttemptCandidate(cand, allowEmoji)
		if !ok {
			continue
		}
		meta := fs.resolveFCFallbackMetaLocked(st, cand.path, faceIdx)
		if !fs.fcStateValidLocked(st) {
			return nil
		}
		if meta == nil || !meta.ok || (meta.color != NoColor && !allowEmoji) {
			continue
		}
		if !fs.cmapCoversKey(fontKey{meta.path, meta.index}, g) {
			continue
		}
		r := fs.instantiateFallbackFace(meta.path, meta.index, meta.desc, meta.color, w, ch.key.italic)
		if !fs.fcStateValidLocked(st) {
			return nil
		}
		if r == nil || !fs.coversAll(r, g) {
			if !fs.fcStateValidLocked(st) {
				return nil
			}
			continue
		}
		if !cachedHit {
			st.cache.hits.put(qk, fcFallbackCandidate{
				path:       meta.path,
				index:      meta.index,
				color:      meta.color != NoColor,
				hasCharset: true,
				coversAll:  true,
			})
		}
		if !containsFace(ch.faces, r) {
			ch.faces = slices.Insert(ch.faces, ch.fallbackAt, r)
			ch.fallbackAt++
		}
		return r
	}
	st.cache.misses.add(qk)
	return nil
}

func (fs *FontSystem) resolveFCFallbackMetaLocked(st *fcFallbackState, path string, index int) *fcFontMeta {
	if path == "" || index < 0 {
		return nil
	}
	fk := fontKey{path: path, index: index}
	if meta, ok := st.cache.faces.get(fk); ok {
		return meta
	}

	st.cache.fileLoads++
	desc, col, cmEnt, ok := fs.describeFCFallbackUnlocked(path, index)
	if !fs.fcStateValidLocked(st) {
		return nil
	}
	meta := &fcFontMeta{
		path:  path,
		index: index,
		desc:  desc,
		color: col,
		ok:    ok,
	}
	if ok && cmEnt != nil && fs.cmaps[fk] == nil {
		fs.cmaps[fk] = cmEnt
	}
	st.cache.faces.put(fk, meta)
	return meta
}

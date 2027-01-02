package text

import (
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/language"
	"github.com/linuxsong/ambi/internal/webglyph"
)

// emojiPresentation lists the code points with the UTS #51 Emoji_Presentation
// property (Unicode 18.0.0 emoji-data.txt): they are drawn in color without
// U+FE0F.
var emojiPresentation = &unicode.RangeTable{
	R16: []unicode.Range16{
		{0x231A, 0x231B, 1},
		{0x23E9, 0x23EC, 1},
		{0x23F0, 0x23F0, 1},
		{0x23F3, 0x23F3, 1},
		{0x25FD, 0x25FE, 1},
		{0x2614, 0x2615, 1},
		{0x2648, 0x2653, 1},
		{0x267F, 0x267F, 1},
		{0x2693, 0x2693, 1},
		{0x26A1, 0x26A1, 1},
		{0x26AA, 0x26AB, 1},
		{0x26BD, 0x26BE, 1},
		{0x26C4, 0x26C5, 1},
		{0x26CE, 0x26CE, 1},
		{0x26D4, 0x26D4, 1},
		{0x26EA, 0x26EA, 1},
		{0x26F2, 0x26F3, 1},
		{0x26F5, 0x26F5, 1},
		{0x26FA, 0x26FA, 1},
		{0x26FD, 0x26FD, 1},
		{0x2705, 0x2705, 1},
		{0x270A, 0x270B, 1},
		{0x2728, 0x2728, 1},
		{0x274C, 0x274C, 1},
		{0x274E, 0x274E, 1},
		{0x2753, 0x2755, 1},
		{0x2757, 0x2757, 1},
		{0x2795, 0x2797, 1},
		{0x27B0, 0x27B0, 1},
		{0x27BF, 0x27BF, 1},
		{0x2B1B, 0x2B1C, 1},
		{0x2B50, 0x2B50, 1},
		{0x2B55, 0x2B55, 1},
	},
	R32: []unicode.Range32{
		{0x1F004, 0x1F004, 1},
		{0x1F0CF, 0x1F0CF, 1},
		{0x1F18E, 0x1F18E, 1},
		{0x1F191, 0x1F19A, 1},
		{0x1F1E6, 0x1F1FF, 1},
		{0x1F201, 0x1F201, 1},
		{0x1F21A, 0x1F21A, 1},
		{0x1F22F, 0x1F22F, 1},
		{0x1F232, 0x1F236, 1},
		{0x1F238, 0x1F23A, 1},
		{0x1F250, 0x1F251, 1},
		{0x1F300, 0x1F320, 1},
		{0x1F32D, 0x1F335, 1},
		{0x1F337, 0x1F37C, 1},
		{0x1F37E, 0x1F393, 1},
		{0x1F3A0, 0x1F3CA, 1},
		{0x1F3CF, 0x1F3D3, 1},
		{0x1F3E0, 0x1F3F0, 1},
		{0x1F3F4, 0x1F3F4, 1},
		{0x1F3F8, 0x1F43E, 1},
		{0x1F440, 0x1F440, 1},
		{0x1F442, 0x1F4FC, 1},
		{0x1F4FF, 0x1F53D, 1},
		{0x1F54B, 0x1F54E, 1},
		{0x1F550, 0x1F567, 1},
		{0x1F57A, 0x1F57A, 1},
		{0x1F595, 0x1F596, 1},
		{0x1F5A4, 0x1F5A4, 1},
		{0x1F5FB, 0x1F64F, 1},
		{0x1F680, 0x1F6C5, 1},
		{0x1F6CC, 0x1F6CC, 1},
		{0x1F6D0, 0x1F6D2, 1},
		{0x1F6D5, 0x1F6D9, 1},
		{0x1F6DC, 0x1F6DF, 1},
		{0x1F6EB, 0x1F6EC, 1},
		{0x1F6F4, 0x1F6FC, 1},
		{0x1F7E0, 0x1F7EB, 1},
		{0x1F7F0, 0x1F7F0, 1},
		{0x1F90C, 0x1F93A, 1},
		{0x1F93C, 0x1F945, 1},
		{0x1F947, 0x1F9FF, 1},
		{0x1FA70, 0x1FA7C, 1},
		{0x1FA80, 0x1FAC6, 1},
		{0x1FAC8, 0x1FAC8, 1},
		{0x1FACC, 0x1FADD, 1},
		{0x1FADF, 0x1FAEB, 1},
		{0x1FAEF, 0x1FAFA, 1},
	},
}

// webClass tells how a grapheme may use the web glyph provider.
type webClass uint8

const (
	webNone    webClass = iota // never: Latin, joining and other scripts
	webNeutral                 // monochrome, only next to CJK or emoji
	webMono
	webColor
)

// classifyWeb classifies one UAX #29 grapheme. Every strong script of the
// grapheme must be a non-joining CJK script, so complex scripts never reach
// the provider, whatever they are combined with.
func classifyWeb(g []rune) webClass {
	base, cjk := g[0], false
	for _, r := range g {
		if ignorable(base) {
			base = r
		}
		switch s := language.LookupScript(r); {
		case isCJKScript(s) || isCJKForm(r):
			cjk = true
		case strong(s):
			return webNone // before emoji, which marks of any script can follow
		}
	}
	if color, ok := webEmoji(g); ok {
		if color {
			return webColor
		}
		return webMono
	}
	if cjk {
		return webMono
	}
	if base >= 0x0590 && base < 0x2000 || base >= 0xFB50 && base <= 0xFDFF {
		// Common characters of these blocks, such as the Arabic comma,
		// tatweel and ornate parentheses or the Devanagari danda, belong to
		// complex scripts.
		return webNone
	}
	return webNeutral
}

func isCJKScript(s language.Script) bool {
	switch s {
	case language.Han, language.Hiragana, language.Katakana, language.Hangul, language.Bopomofo:
		return true
	default:
		return false
	}
}

// isCJKForm reports whether r is in a block of CJK punctuation or
// compatibility forms. Most of them have the script Common, and fullwidth
// letters are Latin, but only CJK fonts have them.
func isCJKForm(r rune) bool {
	return r >= 0x3000 && r <= 0x33FF || // punctuation, kana marks, enclosed and squared forms
		r >= 0xFE10 && r <= 0xFE1F || // vertical forms
		r >= 0xFE30 && r <= 0xFE6F || // compatibility and small forms
		r >= 0xFF00 && r <= 0xFFEF // halfwidth and fullwidth forms
}

// webEmoji reports whether g is an emoji sequence, and whether it is drawn in
// color: U+FE0E forces text presentation; otherwise U+FE0F, a keycap, a skin
// tone, a ZWJ sequence, or a character presented as emoji by default selects
// color.
func webEmoji(g []rune) (color, ok bool) {
	base := rune(0)
	text, keycap := false, false
	for _, r := range g {
		switch {
		case r == 0xFE0E:
			text = true
		case r == 0xFE0F || r >= 0x1F3FB && r <= 0x1F3FF:
			color = true
		case r == 0x20E3:
			keycap = true
		case base != 0 && lookupGraphemeProp(r) == gpExtPic:
			color = true // only a ZWJ joins it to the base (GB11)
		}
		if base == 0 && !ignorable(r) {
			base = r
		}
	}
	switch {
	case base == '#' || base == '*' || base >= '0' && base <= '9':
		color, ok = true, keycap
	case base >= 0x1F000 && base <= 0x1FAFF:
		p := lookupGraphemeProp(base)
		color = color || unicode.Is(emojiPresentation, base)
		ok = p == gpExtPic || p == gpRI || base >= 0x1F3FB && base <= 0x1F3FF
	case unicode.Is(nonASCIIBMPEmoji, base):
		color, ok = color || unicode.Is(emojiPresentation, base), true
	}
	return color && !text, ok
}

// nearCJK reports for every grapheme start whether the nearest grapheme that
// is not neutral before or after it, between hard line breaks, is CJK or
// emoji.
func nearCJK(raw []rune, graph []bool) []bool {
	near := make([]bool, len(raw))
	start, cjk := 0, false // neutral graphemes seen from start follow cjk
	for a := 0; a < len(raw); {
		b := a + 1
		for b < len(raw) && !graph[b] {
			b++
		}
		class := webNone
		if !IsLineBreak(raw[a]) {
			class = classifyWeb(raw[a:b])
		}
		switch class {
		case webNeutral:
			near[a] = cjk
		case webNone:
			start, cjk = b, false
		default:
			for i := start; i < b; i++ {
				near[i] = true
			}
			start, cjk = b, true
		}
		a = b
	}
	return near
}

type webReqKey struct {
	style      uint32
	color, rtl bool
	lang, text string
}

// webOutcome is the part of a resolved request that layout uses.
type webOutcome struct {
	status        webglyph.Status
	face, gid     uint32
	adv, asc, dsc float32
	x0, width     int // pixel columns of the bitmap from the pen
}

// webPlan collects the graphemes of one shape call that the web glyph
// provider draws: one request per distinct grapheme, each with a single
// cluster. Graphemes are planned under fs.mu, resolved by resolveLocked and
// then turned into glyphs under fs.mu again.
type webPlan struct {
	fs     *FontSystem
	store  *webGlyphStore
	chains []*chain
	styles []styleInfo
	dpr    float32
	stacks [][]string // font stacks by style index, set on first use

	raw   []rune
	graph []bool
	near  []bool // see nearCJK; computed on first use

	reqs   []webglyph.Request
	index  map[webReqKey]int32 // 1-based index into reqs
	out    []webOutcome        // results of reqs
	pinned []*webGlyphEpoch    // hot epochs pinned while this plan is active
	// faces are the faces of the glyphs: they carry only an ID and metrics
	// and are never registered.
	faces []*faceRec
}

// hasWebGlyphProviderLocked reports whether a web glyph provider is set.
func (fs *FontSystem) hasWebGlyphProviderLocked() bool {
	s := fs.webGlyph
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.provider != nil
}

// webPlanLocked returns a plan for text in the given styles, or nil without a
// provider.
func (fs *FontSystem) webPlanLocked(chains []*chain, styles []styleInfo, dpr float32) *webPlan {
	if !fs.hasWebGlyphProviderLocked() {
		return nil
	}
	// Without a provider short chains and graph (see itemize) live on the
	// caller's stack; keeping them here instead of copies would move them to
	// the heap on every call.
	return &webPlan{fs: fs, store: fs.webGlyph, chains: slices.Clone(chains), styles: styles, dpr: dpr,
		stacks: make([][]string, len(styles)), index: map[webReqKey]int32{}}
}

func (w *webPlan) unpin() {
	if w == nil {
		return
	}
	w.store.unpinEpochs(w.pinned)
	w.pinned = nil
}

// route plans the grapheme g at rune a for the provider when face, the one
// faceFor chose, cannot draw it, and returns its request number (0: shape it
// with face). Emoji that prefer color also leave a monochrome face.
func (w *webPlan) route(face *faceRec, g []rune, a int, style uint32, level int8) int32 {
	class := classifyWeb(g)
	if class == webNone {
		return 0
	}
	if face != nil && w.fs.coversAll(face, g) {
		prefer, _ := classifyEmoji(g)
		if !prefer || class != webColor || face.color != NoColor {
			return 0
		}
	}
	if class == webNeutral && !(face == nil && standsAlone(g)) {
		if w.near == nil {
			w.near = nearCJK(w.raw, w.graph)
		}
		if !w.near[a] {
			return 0
		}
	}
	return w.add(style, g, class == webColor, level&1 != 0)
}

// standsAlone reports whether a neutral grapheme is measured without any CJK
// text around it when no font is registered: white space (controls are shaped
// as spaces), and the ellipsis, which is shaped on its own.
func standsAlone(g []rune) bool {
	return len(g) == 1 && (g[0] == '\u2026' || unicode.IsSpace(g[0]))
}

// add returns the number of the request for g, adding it if it is new.
func (w *webPlan) add(style uint32, g []rune, color, rtl bool) int32 {
	mode, script := webglyph.ColorModeMono, graphemeScript(g)
	if color {
		mode = webglyph.ColorModeColor
	} else if !isCJKScript(script) {
		script = language.Han // punctuation follows the Han convention
	}
	k := webReqKey{style: style, color: color, rtl: rtl, text: string(g),
		lang: w.fs.scriptLocaleTag(script, w.styles[style].lang)}
	if i, ok := w.index[k]; ok {
		return i
	}
	ck := w.chains[style].key
	if w.stacks[style] == nil && ck.family != "" {
		w.stacks[style] = strings.Split(ck.family, familySep)
	}
	w.reqs = append(w.reqs, webglyph.Request{
		Style: webglyph.Style{
			FontStack: w.stacks[style],
			SizePx:    quantizeWebGlyphSize(float32(w.styles[style].size)),
			Weight:    uint16(min(max(ck.w, 1), 1000)),
			Italic:    ck.italic,
			Lang:      k.lang,
			DPR:       quantizeWebGlyphDPR(w.dpr),
		},
		Text:          k.text,
		ClusterStarts: singleClusterStart,
		RightToLeft:   rtl,
		ColorMode:     mode,
	})
	i := int32(len(w.reqs))
	w.index[k] = i
	return i
}

// resolveLocked fills w.out. Cached results are read and their epochs pinned
// under fs.mu, which is released only to call the provider, with no shaping
// scratch in use. It returns false when this shaping attempt must be given up:
// a result is pending, or fs was closed or its configuration generation changed
// meanwhile. Cold web-epoch evictions do not bump configGen and never evict
// epochs pinned by this plan. The caller must not retry then, as that may
// happen on every call.
func (w *webPlan) resolveLocked() bool {
	w.out = make([]webOutcome, len(w.reqs))
	misses := w.store.peekAndPin(w.reqs, w.out, &w.pinned)
	if len(misses) == 0 {
		return true
	}
	cgen := w.fs.configGen.Load()
	ready := w.callProvider(misses, cgen)
	return ready && !w.fs.closed && w.fs.configGen.Load() == cgen
}

// callProvider resolves the missing requests, each once, without fs.mu. It
// stops when the configuration generation changes, as the results are dropped
// then.
func (w *webPlan) callProvider(misses []int32, cgen uint64) (ready bool) {
	fs := w.fs
	fs.mu.Unlock()
	defer fs.mu.Lock()
	ready = true
	for _, i := range misses {
		if fs.configGen.Load() != cgen {
			return false
		}
		entry, res := fs.resolveWebGlyph(w.reqs[i], &w.pinned)
		w.out[i] = webOutcome{
			status: res.Status, face: entry.Face, gid: entry.Glyph,
			adv: res.Advance, asc: res.Ascent, dsc: res.Descent,
			x0: int(math.Floor(float64(res.BearingX))), width: res.Width,
		}
		ready = ready && res.Status != webglyph.StatusPending
	}
	return ready
}

// resolveRuns resolves the planned runs and the metrics of every style
// without a font. Runs the provider refuses go back to their face. It returns
// false when the text cannot be shaped now: see resolveLocked, or a run has
// neither a glyph nor a face.
func (w *webPlan) resolveRuns(sh *shaped, runs []run) bool {
	for _, r := range runs {
		if r.web == 0 && r.face == nil {
			return false // before any provider call
		}
	}
	var struts []int32 // request of the space of every style, 0: it has a font; nil when all have one
	for i := range w.styles {
		if w.styles[i].primary == nil {
			if struts == nil {
				struts = make([]int32, len(w.styles))
			}
			struts[i] = w.add(uint32(i), []rune{' '}, false, false)
		}
	}
	if len(w.reqs) > 0 && !w.resolveLocked() {
		return false
	}
	for i := range runs {
		r := &runs[i]
		if r.web == 0 || w.drawn(r.web) {
			continue
		}
		if r.face == nil {
			return false
		}
		r.web = 0
	}
	if len(struts) > 0 {
		w.setPrimaries(sh, runs, struts)
	}
	return sh.primary != nil
}

// setPrimaries gives the styles without a font the metrics of their space,
// requested as struts, and the base style of sh those of any other style when
// it has none. Styles with a font keep it.
func (w *webPlan) setPrimaries(sh *shaped, runs []run, struts []int32) {
	for i, n := range struts {
		if n != 0 {
			w.styles[i].primary = w.metricsFace(n)
		}
	}
	// A space may have no metrics: take those of the glyphs of the style,
	// monochrome ones first.
	for _, mode := range []webglyph.ColorMode{webglyph.ColorModeMono, webglyph.ColorModeColor} {
		for _, r := range runs {
			if st := &w.styles[r.style]; st.primary == nil && r.web != 0 && w.reqs[r.web-1].ColorMode == mode {
				st.primary = w.metricsFace(r.web)
			}
		}
	}
	if sh.primary == nil {
		sh.primary = w.styles[sh.base].primary
	}
	for i := 0; i < len(w.styles) && sh.primary == nil; i++ {
		sh.primary = w.styles[i].primary
	}
}

func (w *webPlan) drawn(n int32) bool {
	s := w.out[n-1].status
	return s == webglyph.StatusReady || s == webglyph.StatusNoInk
}

// metricsFace returns a face with the font metrics of request n, or nil when
// it has none.
func (w *webPlan) metricsFace(n int32) *faceRec {
	if o := &w.out[n-1]; !w.drawn(n) || o.asc+o.dsc <= 0 {
		return nil
	}
	return w.face(n)
}

// face returns the face of the glyph of request n. Its em is the requested
// size, so that faceRec.metrics gives the provider's metrics unchanged.
func (w *webPlan) face(n int32) *faceRec {
	o := &w.out[n-1]
	upem, asc, desc := float64(w.reqs[n-1].Style.SizePx), float64(o.asc), float64(o.dsc)
	for _, f := range w.faces {
		if f.id == o.face && f.upem == upem && f.asc == asc && f.desc == desc {
			return f
		}
	}
	f := &faceRec{id: o.face, upem: upem, asc: asc, desc: desc}
	w.faces = append(w.faces, f)
	return f
}

// glyph returns the glyph of a planned run at pen. Without ink its face and
// glyph IDs are 0, which draw nothing.
func (w *webPlan) glyph(r run, pen int64, tab bool) sglyph {
	o := &w.out[r.web-1]
	adv := int32(math.Round(float64(o.adv) * 64))
	if tab {
		adv *= tabWidth
	}
	g := sglyph{face: w.face(r.web), id: o.gid, cluster: int32(r.start), adv: adv, run: r.style, pen: pen, inkR: noInk}
	if o.width > 0 {
		if req := &w.reqs[r.web-1]; req.ColorMode == webglyph.ColorModeColor {
			if x, _, bw, _, _, _, _, _, ok := scaledColorRect(
				font.GlyphExtents{XBearing: float32(o.x0), Width: float32(o.width), Height: -1},
				req.Style.SizePx,
				float32(w.styles[r.style].size),
			); ok {
				g.inkL = pen + int64(math.Floor(float64(x)*64)) - 32
				g.inkR = pen + int64(math.Ceil(max(float64(x)+float64(bw), float64(x+bw))*64)) + 32
			}
		} else {
			// Fixed-bitmap web glyphs snap to whole pixels via scene.SnapGlyphWholeX,
			// which shifts the bitmap at most 0.5 px left or right of the pen.
			g.inkL = pen + int64(o.x0)*64 - 32
			g.inkR = pen + int64(o.x0+o.width)*64 + 32
		}
	}
	return g
}

// webMetricsLocked returns the metrics of a style when no font is registered,
// from the provider's space. They are zero while it is pending.
func (fs *FontSystem) webMetricsLocked(ch *chain, st Style) Metrics {
	size := float64(normSize(st.Size))
	w := fs.webPlanLocked([]*chain{ch}, []styleInfo{{size: size, lang: st.Lang}}, st.Scale)
	if w == nil {
		return Metrics{}
	}
	defer w.unpin()
	n := w.add(0, []rune{' '}, false, false)
	if !w.resolveLocked() {
		return Metrics{}
	}
	face := w.metricsFace(n)
	if face == nil {
		return Metrics{}
	}
	return face.metrics(size)
}

// peekAndPin fills out with the cached results of reqs, touches and pins their
// epochs into pinned, and returns the indexes of misses.
func (s *webGlyphStore) peekAndPin(reqs []webglyph.Request, out []webOutcome, pinned *[]*webGlyphEpoch) (misses []int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, req := range reqs {
		key := encodeWebGlyphKey(req)
		if hit, ok := s.selection[key]; ok {
			s.touchEpochLocked(hit.ep)
			pinEpochLocked(hit.ep, pinned)
			d := hit.desc
			out[i] = webOutcome{
				status: webglyph.StatusReady, face: hit.face, gid: uint32(hit.gid),
				adv: d.advance, asc: d.ascent, dsc: d.descent, x0: d.offsetX, width: d.width,
			}
		} else if neg, ok := s.negCache[key]; ok {
			out[i] = webOutcome{status: neg.status, adv: neg.advance, asc: neg.ascent, dsc: neg.descent}
		} else {
			misses = append(misses, int32(i))
		}
	}
	return misses
}

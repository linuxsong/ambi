// Package text implements font discovery, fallback, shaping, measurement,
// line breaking, ellipsis, caret mapping and glyph rasterization.
//
// All sizes and positions are physical pixels: the ui layer multiplies
// logical sizes by the window scale factor before calling this package.
// Font sizes may be fractional; they are rounded to 1/64 px (the shaper's
// 26.6 precision) and never truncated, so measurements scale with the size.
//
// Geometry contract of a Paragraph: line i has its origin at the left edge of
// the paragraph and its baseline at Lines[i].Baseline from the paragraph top
// (Baseline + i*LineHeight unless style runs of other sizes make some lines
// taller). Glyph X/Y are pen positions relative to that line origin (y grows
// down). A glyph is painted with scene.GlyphKey{Face, ID, Glyph.Size} at the
// pen position; the renderer picks GlyphKey.SubX from the pen's fraction
// of a pixel (scene.SnapGlyphX) and RasterizeGlyph returns the mask offset
// from the whole-pixel part of the pen position. Measuring and painting use
// the same shaped glyphs.
package text

import (
	"encoding/binary"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unsafe"

	"github.com/go-text/typesetting/bidi"
	"github.com/go-text/typesetting/harfbuzz"
	"github.com/go-text/typesetting/language"
	"github.com/go-text/typesetting/segmenter"
)

// Options configures a FontSystem.
type Options struct {
	// System discovers platform fonts (latin UI font, CJK, symbols). When
	// false only the bundled Go fonts are used (omitted on js/wasm when built
	// with -tags ambi_web_no_gofont), which keeps measurements identical on
	// every machine (decision D008).
	System bool
	// Languages are the preferred languages, most preferred first, as BCP
	// 47 tags. Text without a language (Style.Lang "") uses them to pick
	// fonts and glyph variants (ADR-010). Nil with System uses
	// SystemLanguages(); nil without System means none (Han characters then
	// default to Simplified Chinese), which keeps tests deterministic.
	Languages []string
}

// Generic font family names recognized by Style.Family and Run.Family.
const (
	FontSansSerif = "sans-serif"
	FontSerif     = "serif"
	FontMonospace = "monospace"
	FontSystemUI  = "system-ui"
)

const familySep = "\n"

// FormatFamilies canonicalizes an ordered list of font family names into the
// newline-separated string accepted by Style.Family and Run.Family. Each
// argument is exactly one family name, normalized by familyName and matched
// case-insensitively; commas and quotes stay part of the name. Blank entries
// are omitted.
func FormatFamilies(names ...string) string {
	if len(names) == 0 {
		return ""
	}
	var b strings.Builder
	for _, n := range names {
		appendFamilyName(&b, n)
	}
	return b.String()
}

// familyName normalizes one font family or face name for display and
// matching: control characters, which name records may carry (go-text keeps
// a trailing NUL), become spaces, and surrounding white space is trimmed.
// Registered names, names returned to the application, system index keys and
// family list queries all go through it, so they agree.
func familyName(name string) string {
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		name = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, name)
	}
	return strings.TrimSpace(name)
}

// familyKey is the case-insensitive lookup key of a family or face name.
func familyKey(name string) string {
	return strings.ToLower(familyName(name))
}

// isCanonicalFamilies reports whether s is already trimmed, lowercased ASCII,
// non-empty names separated by single '\n' bytes, without other control
// characters. When true, canonFamily returns s with zero allocations.
func isCanonicalFamilies(s string) bool {
	if s == "" {
		return true
	}
	segStart := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x80 || (c >= 'A' && c <= 'Z') || (c < 0x20 && c != '\n') || c == 0x7f {
			return false
		}
		if c == '\n' {
			if i == segStart || s[segStart] == ' ' || s[i-1] == ' ' {
				return false
			}
			segStart = i + 1
		}
	}
	if segStart == len(s) || s[segStart] == ' ' || s[len(s)-1] == ' ' {
		return false
	}
	return true
}

func appendFamilyName(b *strings.Builder, name string) {
	name = familyKey(name)
	if name == "" {
		return
	}
	if b.Len() > 0 {
		b.WriteByte('\n')
	}
	b.WriteString(name)
}

// canonFamily normalizes a newline-separated family list.
func canonFamily(s string) string {
	if isCanonicalFamilies(s) {
		return s
	}
	var b strings.Builder
	for name := range strings.SplitSeq(s, familySep) {
		appendFamilyName(&b, name)
	}
	out := b.String()
	if out == s {
		return s
	}
	return out
}

func isGenericFamily(name string) bool {
	switch name {
	case FontSansSerif, FontSerif, FontMonospace, FontSystemUI:
		return true
	}
	return false
}

// Weight is a CSS-style font weight (100..900). Faces are matched according to
// CSS Fonts 4; when a requested weight >= 600 (or BoldText is enabled) resolves
// to a non-color face with weight <= 500, synthetic bold is applied.
type Weight uint16

// CSS font weights.
const (
	WeightThin       Weight = 100
	WeightExtraLight Weight = 200
	WeightLight      Weight = 300
	WeightRegular    Weight = 400
	WeightMedium     Weight = 500
	WeightSemiBold   Weight = 600
	WeightBold       Weight = 700
	WeightExtraBold  Weight = 800
	WeightHeavy      Weight = 900
)

// Style selects a font. Size is in physical pixels per em.
type Style struct {
	Size   float32
	Weight Weight // 0 means regular
	Mono   bool
	// Italic selects italic faces; families without one use oblique faces
	// or synthetic obliques, except color emoji.
	Italic bool
	// BoldText reflects the system accessibility bold-text preference
	// (ADR-086): weights below WeightBold promote to WeightBold when
	// matching and trigger synthetic bold if no heavy face is available.
	BoldText bool
	// FallbackRightToLeft sets the base direction only for paragraphs
	// without a strong character outside isolates (UAX #9 HL1).
	FallbackRightToLeft bool
	// Scale is the number of physical pixels per logical pixel (the
	// window's backing scale; not positive means 1). Sizes stay physical;
	// the typographic size, Size/Scale, picks size-dependent font features
	// (ADR-008), so layouts scale linearly with Scale.
	Scale float32
	// Lang is the language of the text as a BCP 47 tag ("ja", "zh-Hant",
	// "zh-HK", "ko", "en-US"...); "" means the preferred languages (see
	// Options.Languages). It selects fallback fonts and glyph variants:
	// Han characters shared by Chinese, Japanese and Korean are drawn in
	// the convention of the language (ADR-010).
	Lang string
	// Family is the ordered, newline-separated list of font family names
	// produced by FormatFamilies. Empty inherits the default sans-serif
	// family (or monospace when Mono is true).
	Family string
}

// Metrics are the vertical metrics of the primary face of a style.
// Descent is positive (distance below the baseline).
type Metrics struct {
	Ascent, Descent, LineGap, LineHeight float32
}

// Glyph is one positioned glyph. X/Y are the pen position relative to the
// line origin (left edge, baseline; y down). Cluster is the byte offset in
// the source string of the first character shaped into this glyph.
type Glyph struct {
	Face    uint32
	ID      uint32
	X, Y    float32
	Advance float32
	rtl     bool // the glyph's cluster runs right to left (odd bidi level)
	Cluster int
	// Run is the index of the style Run the glyph belongs to (LayoutRuns;
	// len(runs), or 0 for Layout, means the base style).
	Run int
	// Size is the font size of the glyph (its run's size), physical px.
	Size float32
}

// Line is one laid out line. Start/End is its byte range in the source
// string; line terminators are excluded. When the line was truncated with an
// ellipsis, End is where the visible source text stops and the ellipsis
// glyphs have Cluster == End.
//
// Glyphs are in visual order, left to right (UAX #9): in bidirectional text
// Cluster does not grow monotonically, and the ellipsis is at the end edge
// of the line's paragraph (the left for right-to-left paragraphs).
type Line struct {
	Glyphs     []Glyph
	Start, End int
	// RightToLeft reports that the line's paragraph has a right-to-left
	// base direction (its first strong character is right to left): the
	// line starts on the right, and trailing spaces hang on the left.
	RightToLeft  bool
	hangingSpace bool   // true when trailing whitespace at [contentEnd(), End) hangs without width
	ellipsis     uint16 // number of ellipsis glyphs
	// Width is the advance width. With Wrap, trailing spaces hang and are
	// not counted (CSS behavior); without Wrap every character counts.
	Width float32
	// InkLeft/InkRight bound the glyph masks horizontally relative to the
	// line origin, padded by 0.5px on each side (1.5px for DirectWrite or
	// FreeType grid-fitted faces) to allow the renderer to move glyph
	// origins: masks drawn at whole-pixel origins stay inside, and with
	// quarter-pixel phases (scene.SnapGlyphX) every mask pixel center stays
	// at least 1/8 px inside. Both are 0 for lines without ink.
	InkLeft, InkRight float32
	// GlyphLeft is the smallest Glyph.X and GlyphRight the largest X or
	// X+Advance: they let painting bound where it places glyphs and
	// decorations without visiting them. Both are 0 for lines without
	// glyphs.
	GlyphLeft, GlyphRight float32
	// Ascent/Descent are the largest font ascent/descent of the faces used
	// on this line at their sizes (at least those of the primary face).
	Ascent, Descent float32
	// Top(), Height and Baseline place the line box from the paragraph top.
	// Lines are LineHeight tall unless they hold runs of another size: the
	// line box then grows to the largest run's ascent and descent (each run
	// with its own half-leading), and all runs share the baseline.
	//
	// top is the float64 sum of the heights of the lines above, which Top
	// rounds once: Blocks adds it to the paragraph top to place the line
	// from the text top as Layout does (D3483).
	top              float64
	Height, Baseline float32
	// above is the baseline below the line top. Baseline is Top()+above
	// rounded, so Baseline-Top() need not give it back exactly; Blocks adds
	// it to tops from the text top as Layout does (D3483).
	above float32
	// startPen is the pen position of the first glyph: negative when
	// trailing spaces hang on the left of a right-to-left line.
	startPen float32

	src   string     // source of the paragraph, for grapheme lookups
	extra *lineExtra // non-nil only for lines with PaddingX > 0
}

type lineGlyphAdv struct {
	left, right       float32 // visual advance interval including outer edge padding
	rawLeft, rawRight float32 // glyph-body interval excluding edge padding
}

type lineExtra struct {
	glyphAdv []lineGlyphAdv // per-glyph advance intervals when PaddingX > 0
}

// LayoutOptions control line breaking and truncation.
//
// To measure the CSS min-content width call Layout with Wrap, a tiny
// MaxWidth (for example 1), BreakWords false and no MaxLines/Ellipsis: the
// result Width is the widest unbreakable word.
type LayoutOptions struct {
	MaxWidth float32 // <= 0: unbounded
	// Wrap breaks lines at UAX#14 opportunities to fit MaxWidth. Hard line
	// breaks (\n, \r\n, ...) always start a new line.
	Wrap bool
	// BreakWords splits a word wider than MaxWidth at grapheme boundaries
	// (CSS overflow-wrap: anywhere). When false such a word stays whole on
	// its own line and that line may be wider than MaxWidth.
	BreakWords bool
	// NoHangTrailingSpace disables wrapping when MaxWidth <= 0 so trailing
	// whitespace keeps its advance width instead of hanging. Placed in the
	// existing padding byte after BreakWords to keep LayoutOptions at 24 B.
	NoHangTrailingSpace bool
	MaxLines            int // 0: unlimited
	// Ellipsis appends "…" to the last kept line when MaxLines drops text,
	// and, without Wrap, cuts every line wider than MaxWidth so that it
	// Fits. Lines wrapped with Wrap are not cut for width.
	Ellipsis   bool
	LineHeight float32 // 0: font default
}

// Paragraph is a laid out text. Values returned by Layout are shared with
// the cache and must be treated as read-only.
type Paragraph struct {
	Lines []Line
	// Width is the smallest width in which every line Fits: the maximum of
	// each line's Width and InkRight.
	Width, Height float32
	LineHeight    float32
	// Truncated reports that source text is not displayed (MaxLines dropped
	// lines or an ellipsis cut a line).
	Truncated bool
	// EmptyRightToLeft is the direction of a virtual empty final line.
	// A paragraph separator starts a new neutral paragraph. A hard line
	// break within a paragraph retains that paragraph’s direction.
	EmptyRightToLeft bool
	// Baseline is the first line's baseline from the paragraph top. Line i
	// has its baseline at Lines[i].Baseline (Baseline + i*LineHeight when
	// all lines have the base height). LineHeight is the base line height.
	Baseline float32

	truncHeadMask uint64  // runs <= 63 whose logical first glyph was dropped by truncation
	truncMask     uint64  // runs <= 63 whose logical last glyph was dropped by truncation
	truncSlow     []uint8 // per-run bitmask (bit 0 = tail, bit 1 = head) for runs >= 64
}

// Top returns the top of the line box from the paragraph top.
func (l *Line) Top() float32 { return float32(l.top) }

// LineAt returns the index of the line whose box contains y (from the
// paragraph top): -1 above the first line, len(Lines) below the last. Line
// boxes tile the paragraph: a line ends where the next one starts (its
// Top()+Height may round to a different float32), the last one at Height.
func (p *Paragraph) LineAt(y float32) int {
	if len(p.Lines) == 0 || y < 0 {
		return -1
	}
	for i := 1; i < len(p.Lines); i++ {
		if y < p.Lines[i].Top() {
			return i - 1
		}
	}
	if y < p.Height {
		return len(p.Lines) - 1
	}
	return len(p.Lines)
}

// Fits reports whether the line's advance and ink both fit in width. The
// ink check matters at fractional scales, where the last glyph's mask can
// extend past the advance.
func Fits(l *Line, width float32) bool {
	if l == nil {
		return true
	}
	return l.Width <= width && l.InkRight <= width
}

const (
	layoutCacheSize = 4096
	shapeCacheSize  = 1024
	// Hard limits of the caches when they grow to hold the text of recent
	// frames (see lru), and how many frames count as recent. Several
	// windows each advance the frame, so keep spans a few of them.
	layoutCacheHard = 1 << 16
	shapeCacheHard  = 1 << 15
	cacheKeepFrames = 4
	maxFontSize     = 4096 // px; larger sizes are clamped
	textEngineEnv   = "AMBI_TEXT_ENGINE"
)

// textEngineDisabledByEnv reports whether AMBI_TEXT_ENGINE forces the pure-Go
// text engine fallback across macOS, Linux, and Windows.
func textEngineDisabledByEnv() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(textEngineEnv)), "gotext")
}

// FontSystem owns the font faces and the shaping/layout caches. It is safe
// for concurrent use; shaping and layout are serialized by one mutex because
// go-text faces are not safe for concurrent use, while NewGlyphRasterizer
// returns a lock-free rasterizer that reads published immutable descriptors.
type FontSystem struct {
	mu sync.Mutex

	faces         []*faceRec // index = Face ID - 1; nil slots belong to web glyph epochs
	sfntFaceCount int        // number of non-nil SFNT faceRec entries registered in faces
	nextFaceID    uint32     // strictly monotonic global Face ID allocator
	rasterSpecs   rasterSpecTable
	colorTable    colorFormatTable
	webGlyph      *webGlyphStore
	recs          map[recKey]*faceRec
	fonts         map[fontKey]*parsedFont
	// cmaps holds the character maps of files checked for coverage (see
	// coverage).
	cmaps map[fontKey]*cmapEntry

	sans, serif, mono, korean, emoji, symbols family // discovered system families
	goSans, goMono                            family // bundled Go fonts (omitted under js/wasm && ambi_web_no_gofont)
	scripts                                   []family
	// cjk holds the CJK family of each Han convention (index cjkLocale;
	// cjkNone is unused). Locales without a family of their own use
	// another one's (see discoverWith).
	cjk [numCJK]family
	// Italic families of the slots above: real italics where found, else
	// synthetic obliques of the upright faces (see italicOr).
	sansI, serifI, monoI, koreanI, symbolsI family
	cjkI                                    [numCJK]family
	scriptsI                                []family
	goSansI, goMonoI                        family
	chains                                  map[chainKey]*chain

	system           bool
	serifDiscovered  bool
	closed           bool          // guarded by mu; prevents use after Close
	gen              atomic.Uint64 // incremented on registration/language/provider changes and web cold-epoch eviction
	configGen        atomic.Uint64 // incremented only on registration/language/provider changes (not web cold-epoch eviction)
	nextAppID        uint64
	shapeCalls       uint64 // number of HarfBuzz shaping passes run by this FontSystem
	appFamilies      map[string][]*faceRec
	registeredBlobs  map[[32]byte][]registeredBlob
	sysFamilies      map[string]sysFamilyEntry
	sysFallbackDone  bool
	sysFallback      map[string][]*faceRec
	lookupSysFamily  func(string) ([]sysFontCandidate, bool)
	fallbackDirs     []string
	fallbackMaxFiles int

	// langs are the canonical preferred languages (Options.Languages);
	// hbLangs memoizes HarfBuzz languages by tag.
	langs   []string
	hbLangs map[string]language.Language

	seg   segmenter.Segmenter
	hbBuf *harfbuzz.Buffer // reused by shapeRun (under mu)
	// bidiPara and bidiText are reused by paragraphLevels (under mu).
	bidiPara bidi.Paragraph
	bidiText []rune
	// coreText loads system font faces through CoreText (ADR-005, macOS).
	coreText bool
	// directWrite loads system disk font faces through DirectWrite on Windows.
	directWrite bool
	// dwFallback lazily caches DirectWrite per-character fallback state (under mu).
	dwFallback *dwFallbackState
	// fcFallback lazily caches Fontconfig per-character fallback state (under mu).
	fcFallback *fcFallbackState
	// freeType loads system disk font faces through libfreetype.so.6 on LP64 Linux.
	freeType bool
	// ftLib lazily owns FontSystem's private FreeType library (under mu).
	ftLib *ftLibrary

	shapes  *lru[shapeKey, *shaped]
	layouts *lru[layoutKey, *Paragraph]
	colors  map[colorKey]*ColorGlyph // decoded color bitmaps (nil: none)
	runBuf  []byte                   // reused run-key scratch buffer (under mu)
}

// NewFontSystem creates a font system. The Go fonts are bundled as the last
// fallback unless built for js/wasm with -tags ambi_web_no_gofont; with
// opts.System, platform fonts found on disk are placed before them. Missing
// system fonts only shorten the fallback chain.
func NewFontSystem(opts Options) (*FontSystem, error) {
	fs := &FontSystem{
		recs:            map[recKey]*faceRec{},
		fonts:           map[fontKey]*parsedFont{},
		cmaps:           map[fontKey]*cmapEntry{},
		chains:          map[chainKey]*chain{},
		system:          opts.System,
		appFamilies:     map[string][]*faceRec{},
		registeredBlobs: map[[32]byte][]registeredBlob{},
		sysFamilies:     map[string]sysFamilyEntry{},
		shapes:          newByteLRU[shapeKey, *shaped](shapeCacheSize, shapeCacheHard, cacheKeepFrames, shapeCacheBytes, shapeCacheBytesHard, shapeCacheMaxEntry),
		layouts:         newByteLRU[layoutKey, *Paragraph](layoutCacheSize, layoutCacheHard, cacheKeepFrames, layoutCacheBytes, layoutCacheBytesHard, layoutCacheMaxEntry),
		colors:          map[colorKey]*ColorGlyph{},
	}
	fs.gen.Store(1)
	fs.configGen.Store(1)
	if err := fs.registerGoFonts(); err != nil {
		return nil, err
	}
	fs.langs = canonLangs(opts.Languages)
	if opts.System {
		if opts.Languages == nil {
			fs.langs = SystemLanguages()
		}
		fs.coreText = coreTextAvailable()
		fs.directWrite = dwriteAvailable()
		fs.freeType = freeTypeAvailable()
		fs.discoverSystem()
	}
	fs.sansI = fs.italicOr(fs.sansI, fs.sans)
	fs.serifI = fs.italicOr(fs.serifI, fs.serif)
	fs.monoI = fs.italicOr(fs.monoI, fs.mono)
	for i := range fs.cjk {
		fs.cjkI[i] = fs.obliques(fs.cjk[i])
	}
	fs.koreanI = fs.obliques(fs.korean)
	fs.symbolsI = fs.obliques(fs.symbols)
	return fs, nil
}

func closeSpecNative(spec *rasterFaceSpec) {
	if spec == nil {
		return
	}
	if spec.ct != nil {
		spec.ct.close()
	}
	if spec.dw != nil {
		spec.dw.close()
	}
}

func closeFaceRec(r *faceRec) {
	if r == nil {
		return
	}
	if r.ct != nil {
		r.ct.close()
		r.ct = nil
	}
	if r.dw != nil {
		r.dw.close()
		r.dw = nil
	}
	if r.ft != nil {
		r.ft.close()
		r.ft = nil
	}
}

// Close releases system resources owned by fs (such as CoreText font
// handles on macOS, DirectWrite font faces on Windows, and the private
// FreeType library on Linux). Calling Close more than once is safe; fs must
// not be used after Close.
func (fs *FontSystem) Close() {
	if fs == nil {
		return
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed {
		return
	}
	fs.closed = true
	// Detach published tables before releasing native handles so concurrent
	// lock-free readers stop observing specs prior to teardown.
	psPtr := fs.rasterSpecs.pages.Swap(nil)
	fs.colorTable.pages.Swap(nil)
	fs.webGlyph.close()
	fs.webGlyph = nil
	if psPtr != nil {
		for _, page := range *psPtr {
			if page == nil {
				continue
			}
			for i := range page.specs {
				closeSpecNative(page.specs[i].Load())
			}
		}
	}
	for _, r := range fs.faces {
		closeFaceRec(r)
	}
	for _, r := range fs.recs {
		closeFaceRec(r)
	}
	for _, ch := range fs.chains {
		if ch != nil && ch.query != nil {
			ch.query.close()
			ch.query = nil
		}
	}
	if fs.dwFallback != nil {
		fs.dwFallback.close()
		fs.dwFallback = nil
	}
	if fs.fcFallback != nil {
		fs.fcFallback.close()
		fs.fcFallback = nil
	}
	if fs.ftLib != nil {
		fs.ftLib.close()
		fs.ftLib = nil
	}
	fs.faces = nil
	fs.sfntFaceCount = 0
	fs.recs = nil
	fs.fonts = nil
	fs.cmaps = nil
	fs.chains = nil
	fs.appFamilies = nil
	fs.registeredBlobs = nil
	fs.sysFamilies = nil
	fs.sysFallback = nil
	fs.hbLangs = nil
	fs.colors = nil
	fs.runBuf = nil
	fs.shapes = newLRU[shapeKey, *shaped](0, 0, 0)
	fs.layouts = newLRU[layoutKey, *Paragraph](0, 0, 0)
}

// Metrics returns the vertical metrics of the style's primary face (its
// optical-size instance for the logical size), or those of the web glyph
// provider when no font is registered.
func (fs *FontSystem) Metrics(st Style) Metrics {
	st = st.normalize()
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed {
		return Metrics{}
	}
	ch := fs.chainFor(effectiveWeight(st.Weight, st.BoldText), effectiveFamily(st), st.Italic, st.Lang)
	if fs.closed {
		return Metrics{}
	}
	if ch.primary == nil {
		return fs.webMetricsLocked(ch, st)
	}
	face := fs.instance(ch.primary, float64(st.Size)/float64(st.Scale))
	if fs.closed || face == nil {
		return Metrics{}
	}
	return face.metrics(float64(normSize(st.Size)))
}

// ShapeCalls returns the number of full paragraph shaping passes performed
// since fs was created, for tests and benchmarks.
func (fs *FontSystem) ShapeCalls() uint64 {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.shapeCalls
}

type layoutKey struct {
	s    string
	st   Style
	opt  LayoutOptions
	runs string
}

// Run styles part of a paragraph for LayoutRuns: the source bytes from the
// previous run's End (or 0) up to End, with a weight (0: the paragraph's),
// the monospace or proportional family, italics and a size (0: the
// paragraph's); text after the last run uses the paragraph style. End
// should be at a grapheme boundary.
type Run struct {
	End    int
	Weight Weight
	Mono   bool
	Italic bool
	Size   float32
	// Lang is the run's language (see Style.Lang); "" means the
	// paragraph's.
	Lang string
	// Family is the run's normalized font family list (see Style.Family);
	// "" inherits the paragraph's Family (unless Mono is true).
	Family string
	// PadStart and PadEnd add horizontal padding in physical pixels once at
	// the run's logical first and last non-linebreak clusters (CSS
	// box-decoration-break: slice).
	PadStart float32
	PadEnd   float32
}

const maxRunPadPx = 1 << 20 // keeps cumulative 26.6 positions well below int64 overflow

func normPad(v float32) float32 {
	pad := float64(v)
	if !(pad > 0) || math.IsInf(pad, 0) {
		return 0
	}
	if pad > maxRunPadPx {
		pad = maxRunPadPx
	}
	return float32(math.Round(pad*64) / 64)
}

func encodeRuns(dst []byte, runs []Run) []byte {
	for _, r := range runs {
		var flags byte
		if r.Mono {
			flags |= 1 << 0
		}
		if r.Italic {
			flags |= 1 << 1
		}
		padStart := normPad(r.PadStart)
		padEnd := normPad(r.PadEnd)
		if padStart > 0 {
			flags |= 1 << 2
		}
		if padEnd > 0 {
			flags |= 1 << 3
		}
		// shape tests inheritance before normalization. An explicit value
		// can round to zero or canonicalize to the empty string.
		if r.Size > 0 {
			flags |= 1 << 4
		}
		if r.Lang != "" {
			flags |= 1 << 5
		}
		if r.Family != "" {
			flags |= 1 << 6
		}
		lang := canonLang(r.Lang)
		fam := canonFamily(r.Family)
		dst = binary.LittleEndian.AppendUint64(dst, uint64(r.End))
		dst = binary.LittleEndian.AppendUint32(dst, uint32(r.Weight))
		dst = binary.LittleEndian.AppendUint32(dst, math.Float32bits(clampSize(r.Size)))
		dst = append(dst, flags)
		dst = binary.LittleEndian.AppendUint32(dst, uint32(len(lang)))
		dst = append(dst, lang...)
		dst = binary.LittleEndian.AppendUint32(dst, uint32(len(fam)))
		dst = append(dst, fam...)
		if padStart > 0 {
			dst = binary.LittleEndian.AppendUint32(dst, math.Float32bits(padStart))
		}
		if padEnd > 0 {
			dst = binary.LittleEndian.AppendUint32(dst, math.Float32bits(padEnd))
		}
	}
	return dst
}

// LayoutRuns is Layout for text with style runs (rich text). Glyph.Run
// tells which run each glyph belongs to, for colors and decorations.
func (fs *FontSystem) LayoutRuns(s string, runs []Run, st Style, opt LayoutOptions) *Paragraph {
	if len(runs) == 0 {
		return fs.Layout(s, st, opt)
	}
	st, opt = st.normalize(), opt.normalize()
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed {
		return &Paragraph{}
	}
	fs.runBuf = encodeRuns(fs.runBuf[:0], runs)
	// Lookup uses a transient zero-copy view of fs.runBuf while fs.mu is held.
	// On a miss, enc is copied to an owned string before writing either cache.
	encView := unsafe.String(unsafe.SliceData(fs.runBuf), len(fs.runBuf))
	if p, ok := fs.layouts.get(layoutKey{s, st, opt, encView}); ok {
		return p
	}
	return fs.layoutMiss(layoutKey{s, st, opt, string(fs.runBuf)}, runs)
}

// NextFrame tells the caches that a frame was drawn: text laid out in the
// last few frames stays cached even beyond the usual capacity, and text no
// longer drawn is dropped. Call it once per frame produced.
func (fs *FontSystem) NextFrame() {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed {
		return
	}
	fs.shapes.advance()
	fs.layouts.advance()
}

// Layout shapes and lays out s. Results are cached by (text, style,
// options), so calling it every frame for the same strings is cheap; the
// returned Paragraph is shared and read-only.
func (fs *FontSystem) Layout(s string, st Style, opt LayoutOptions) *Paragraph {
	st, opt = st.normalize(), opt.normalize()
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed {
		return &Paragraph{}
	}
	// The bundled fonts have no size-dependent features, so equivalent
	// 26.6 sizes can still share their layouts.
	if !fs.system && len(fs.appFamilies) == 0 {
		st.Size = normSize(st.Size)
	}
	key := layoutKey{s: s, st: st, opt: opt}
	if p, ok := fs.layouts.get(key); ok {
		return p
	}
	return fs.layoutMiss(key, nil)
}

// A lazy file read can reenter registration while shaping the text or
// the ellipsis. Only cache layouts from one configuration generation, and
// guard against cold web-epoch eviction during ellipsis shaping (at most one
// retry so layout cannot livelock). Text or an ellipsis that cannot be shaped
// now (see webPlan.resolveLocked) gives an empty paragraph, neither cached nor
// retried here: a web glyph provider may change configuration on every call.
func (fs *FontSystem) layoutMiss(key layoutKey, runs []Run) *Paragraph {
	evictRetries := 0
	for {
		if fs.closed {
			return &Paragraph{}
		}
		cgen := fs.configGen.Load()
		sh := fs.shapeRunsCached(key.s, runs, key.runs, key.st)
		if fs.closed || sh == nil {
			return &Paragraph{}
		}
		genBeforeLayout := fs.gen.Load()
		p := fs.layoutShaped(sh, key.st, key.opt)
		if fs.closed || len(p.Lines) == 0 {
			return &Paragraph{}
		}
		if cgen != fs.configGen.Load() {
			continue
		}
		if genBeforeLayout == fs.gen.Load() {
			key.s = sh.src
			fs.layouts.putSized(key, p, p.approxBytes()+len(key.runs))
			return p
		}
		if evictRetries >= 1 {
			return p
		}
		evictRetries++
	}
}

func (p *Paragraph) approxBytes() int {
	if p == nil {
		return 0
	}
	n := int(unsafe.Sizeof(*p)) + cap(p.Lines)*int(unsafe.Sizeof(Line{})) + cap(p.truncSlow)
	if len(p.Lines) > 0 {
		// Lines in a Paragraph share one backing source string.
		n += len(p.Lines[0].src)
	}
	for i := range p.Lines {
		n += cap(p.Lines[i].Glyphs) * int(unsafe.Sizeof(Glyph{}))
		if e := p.Lines[i].extra; e != nil {
			n += int(unsafe.Sizeof(*e)) + cap(e.glyphAdv)*int(unsafe.Sizeof(lineGlyphAdv{}))
		}
	}
	return n
}

// normalize keeps the unrounded size for optical sizing, tracking and
// fallback selection. Only physical glyph geometry uses 26.6 precision.
func (st Style) normalize() Style {
	st.Size = clampSize(st.Size)
	if st.Weight == 0 {
		st.Weight = WeightRegular
	}
	if !(st.Scale > 0) || math.IsInf(float64(st.Scale), 0) {
		st.Scale = 1
	}
	st.Lang = canonLang(st.Lang)
	st.Family = canonFamily(st.Family)
	return st
}

func effectiveFamily(st Style) string {
	if st.Family != "" {
		return st.Family
	}
	if st.Mono {
		return FontMonospace
	}
	return ""
}

func effectiveWeight(w Weight, boldText bool) Weight {
	if w == 0 {
		w = WeightRegular
	}
	if boldText && w < WeightBold {
		return WeightBold
	}
	return w
}

func clampSize(v float32) float32 {
	if !(v > 0) { // also catches NaN
		return 0
	}
	return min(v, maxFontSize)
}

// normSize rounds a size to 1/64 px and clamps it to [0, maxFontSize].
func normSize(v float32) float32 {
	return float32(math.Round(float64(clampSize(v))*64) / 64)
}

func (o LayoutOptions) normalize() LayoutOptions {
	if !(o.MaxWidth > 0) {
		o.MaxWidth = 0
	}
	if o.NoHangTrailingSpace && o.MaxWidth <= 0 {
		o.Wrap = false
	}
	o.NoHangTrailingSpace = false
	if o.MaxLines < 0 {
		o.MaxLines = 0
	}
	if !(o.LineHeight > 0) || math.IsInf(float64(o.LineHeight), 0) {
		o.LineHeight = 0
	}
	return o
}

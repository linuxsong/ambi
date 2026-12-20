package text

import (
	"crypto/sha256"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/font/opentype/tables"
	"github.com/go-text/typesetting/harfbuzz"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gobolditalic"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/gofont/gomonobolditalic"
	"golang.org/x/image/font/gofont/gomonoitalic"
	"golang.org/x/image/font/gofont/goregular"
)

var (
	tagWght = ot.MustNewTag("wght")
	tagOpsz = ot.MustNewTag("opsz")
	tagFvar = ot.MustNewTag("fvar")
	tagMorx = ot.MustNewTag("morx")
	tagOS2  = ot.MustNewTag("OS/2")
	tagCmap = ot.MustNewTag("cmap")
)

// textOpticalSize is the optical size of a face's default instance: text of
// this logical size or smaller uses the text design of fonts with an opsz
// axis (SF on macOS), as CoreText does. Larger text uses instances at its
// logical size (ADR-008); the logical size does not depend on the scale
// factor, so widths still scale linearly with it.
const textOpticalSize = 17

// maxInstances bounds the hot optical-size and fallback-chain LRUs.
// Published face IDs survive eviction for existing layouts and renderers.
const maxInstances = 32

// maxQuerySize caps the size of fallback queries: CoreText picks the same
// fallback fonts for all larger sizes.
const maxQuerySize = 96

type lruSlot[K comparable, V any] struct {
	k K
	v V
}

// fixedLRU is a small bounded LRU cache (used with capacity maxInstances = 32
// for per-face optical-size instances and size-specific fallback chains).
type fixedLRU[K comparable, V any] struct {
	cap   int
	slots []lruSlot[K, V]
}

func (c *fixedLRU[K, V]) len() int {
	if c == nil {
		return 0
	}
	return len(c.slots)
}

func (c *fixedLRU[K, V]) get(k K) (V, bool) {
	if c == nil {
		var zero V
		return zero, false
	}
	for i := range c.slots {
		if c.slots[i].k == k {
			if i > 0 {
				s := c.slots[i]
				copy(c.slots[1:i+1], c.slots[:i])
				c.slots[0] = s
			}
			return c.slots[0].v, true
		}
	}
	var zero V
	return zero, false
}

func (c *fixedLRU[K, V]) put(k K, v V) (evictK K, evictV V, evicted bool) {
	if c.cap <= 0 {
		return evictK, evictV, false
	}
	for i := range c.slots {
		if c.slots[i].k == k {
			s := c.slots[i]
			s.v = v
			if i > 0 {
				copy(c.slots[1:i+1], c.slots[:i])
			}
			c.slots[0] = s
			return evictK, evictV, false
		}
	}
	if len(c.slots) < c.cap {
		c.slots = append(c.slots, lruSlot[K, V]{})
		if len(c.slots) > 1 {
			copy(c.slots[1:], c.slots[:len(c.slots)-1])
		}
		c.slots[0] = lruSlot[K, V]{k: k, v: v}
		return evictK, evictV, false
	}
	last := c.slots[len(c.slots)-1]
	if len(c.slots) > 1 {
		copy(c.slots[1:], c.slots[:len(c.slots)-1])
	}
	c.slots[0] = lruSlot[K, V]{k: k, v: v}
	return last.k, last.v, true
}

// faceRec is one registered face: a face of a font file (or collection),
// optionally a variable-font instance. It is loaded lazily on first use.
type faceRec struct {
	id     uint32
	family string
	psName string
	weight Weight
	width  uint8
	slant  faceSlant
	path   string      // file path, "go:<name>", or "app:<n>" / "appfs:<n>"
	source *fontSource // shared registration version for lazy application files
	data   []byte      // bundled or registered font data
	index  int         // face index inside a collection
	wght   float32
	// variable is true for variable-font instances (wght or opsz axis applied).
	variable bool
	// omin, omax is the opsz axis range of a variable face (equal when it
	// has none); opsz is the optical size of an instance made by instance
	// (0: the default, see opszValue).
	omin, omax, opsz float32
	// origin is the face an optical-size instance was made from; inst holds
	// the bounded LRU of instances of a face by optical size.
	origin *faceRec
	inst   *fixedLRU[float32, *faceRec]
	// color marks emoji fonts with color bitmaps or outline layers.
	color ColorFormat
	// italic marks a real italic (or oblique) face; oblique marks an
	// upright face slanted when rasterizing (synthetic italic).
	italic, oblique bool
	// syntheticBold marks an outline face widened on rasterization while
	// keeping its shaping advances unchanged (ADR-059 §4.4).
	syntheticBold bool

	obliqueTwin *faceRec
	boldTwin    *faceRec

	loaded bool
	err    error
	face   *font.Face
	spec   *rasterFaceSpec // published to rasterSpecs on successful load
	cmap   *cmapEntry      // character map of the file for coverage checks (see coverage)
	colr   *colrTable      // COLRv0 data, loaded with the face
	ct     *ctFace         // CoreText face of a macOS font; nil for Go fonts and other platforms
	dw     *dwFace         // DirectWrite face of a Windows system disk font; nil elsewhere
	ft     *ftFace         // FreeType face of a Linux system disk font; nil elsewhere
	ink    inkCache        // ink extents from ct, dw, or ft (see extents; under fs.mu)
	hb     *harfbuzz.Font  // created on first use (see shapeRun)
	upem   float64
	// asc, desc, gap are font units; desc is positive.
	asc, desc, gap float64
}

type recKey struct {
	path          string
	index         int
	wght          float32
	opsz          float32
	oblique       bool
	syntheticBold bool
}

// ctFontRef identifies a font CoreText chose (ADR-005): its file and face,
// the wght coordinate and opsz axis range of variable fonts, and its
// traits.
type ctFontRef struct {
	path, family, ps string
	index            int
	variable         bool
	wght             float32
	omin, omax       float32
	color, italic    bool
}

type fontKey struct {
	path  string
	index int
}

type parsedFont struct {
	ft         *font.Font
	colr       *colrTable
	err        error
	shapingFt  *font.Font
	shapingErr error
}

// cmapEntry holds the character map shared by the faces of one file face:
// read alone until the font is parsed, then the parsed font's. A nil cm means
// it could not be read alone, or the font failed to parse.
type cmapEntry struct {
	cm font.Cmap
}

// family holds faces of one family sorted by ascending, unique weight.
type family []*faceRec

// pick returns the face matching w according to the CSS Fonts 4 weight
// matching algorithm (ADR-059 §4.4).
func (f family) pick(w Weight) *faceRec {
	return pickCSSWeight(f, w)
}

func pickCSSWeight(faces []*faceRec, w Weight) *faceRec {
	if len(faces) == 0 {
		return nil
	}
	if w == 0 {
		w = WeightRegular
	}
	var (
		exact      *faceRec
		up400_500  *faceRec // smallest weight in [w, 500]
		downBelow  *faceRec // largest weight < w
		upAbove500 *faceRec // smallest weight > 500
		upAboveW   *faceRec // smallest weight > w
	)
	for _, r := range faces {
		if r.weight == w {
			exact = r
			break
		}
		if r.weight >= w && r.weight <= 500 {
			if up400_500 == nil || r.weight < up400_500.weight {
				up400_500 = r
			}
		}
		if r.weight < w {
			if downBelow == nil || r.weight > downBelow.weight {
				downBelow = r
			}
		}
		if r.weight > 500 {
			if upAbove500 == nil || r.weight < upAbove500.weight {
				upAbove500 = r
			}
		}
		if r.weight > w {
			if upAboveW == nil || r.weight < upAboveW.weight {
				upAboveW = r
			}
		}
	}
	if exact != nil {
		return exact
	}
	switch {
	case w >= 400 && w <= 500:
		if up400_500 != nil {
			return up400_500
		}
		if downBelow != nil {
			return downBelow
		}
		return upAbove500
	case w < 400:
		if downBelow != nil {
			return downBelow
		}
		return upAboveW
	default: // w > 500
		if upAboveW != nil {
			return upAboveW
		}
		return downBelow
	}
}

// add inserts r keeping weights sorted and unique (first one wins, preferring
// normal usWidthClass = 5 on ties).
func (f family) add(r *faceRec) family {
	i := 0
	for i < len(f) && f[i].weight < r.weight {
		i++
	}
	if i < len(f) && f[i].weight == r.weight {
		if f[i].width != 5 && r.width == 5 {
			f[i] = r
		}
		return f
	}
	f = append(f, nil)
	copy(f[i+1:], f[i:])
	f[i] = r
	return f
}

// register assigns a stable Face ID, deduplicating identical faces when
// path is non-empty. Anonymous memory faces (path == "") stay isolated so
// distinct test/in-memory buffers never collide.
func (fs *FontSystem) register(r *faceRec) *faceRec {
	if fs.closed || r == nil {
		return r
	}
	// Dynamic CoreText fallbacks arrive without an OpenType descriptor
	// (no width class). Their weight is the query, not the selected face.
	var requested Weight
	if r.path != "" {
		fallback := fs.coreText && r.width == 0 && r.data == nil && r.source == nil && r.color == NoColor
		if fallback {
			requested = r.weight
		}
		k := recKey{r.path, r.index, r.wght, r.opsz, r.oblique, r.syntheticBold}
		if old, ok := fs.recs[k]; ok {
			return fs.withSyntheticBold(old, requested)
		}
		if fallback {
			r.weight = WeightRegular
			if r.wght >= 100 && r.wght <= 1000 {
				r.weight = Weight(r.wght)
			} else if f, ld, err := openFace(r.path, r.index); err == nil {
				d, _ := describeLoader(ld, nil)
				f.Close()
				r.weight, r.width = d.weight, d.width
			}
		}
		fs.recs[k] = r
	}
	if r.width == 0 {
		r.width = 5
	}
	r.id = uint32(len(fs.faces) + 1)
	fs.faces = append(fs.faces, r)
	fs.colorTable.publish(r.id, r.color)
	return fs.withSyntheticBold(r, requested)
}

func (fs *FontSystem) registerGoFonts() error {
	add := func(fam *family, name string, data []byte, w Weight) {
		italic := strings.HasSuffix(name, "Italic")
		slant := slantNormal
		if italic {
			slant = slantItalic
		}
		*fam = fam.add(fs.register(&faceRec{family: name, weight: w, width: 5, slant: slant, path: "go:" + name, data: data, italic: italic}))
	}
	add(&fs.goSans, "Go", goregular.TTF, WeightRegular)
	add(&fs.goSans, "Go Bold", gobold.TTF, WeightBold)
	add(&fs.goSansI, "Go Italic", goitalic.TTF, WeightRegular)
	add(&fs.goSansI, "Go Bold Italic", gobolditalic.TTF, WeightBold)
	add(&fs.goMono, "Go Mono", gomono.TTF, WeightRegular)
	add(&fs.goMono, "Go Mono Bold", gomonobold.TTF, WeightBold)
	add(&fs.goMonoI, "Go Mono Italic", gomonoitalic.TTF, WeightRegular)
	add(&fs.goMonoI, "Go Mono Bold Italic", gomonobolditalic.TTF, WeightBold)
	// The last fallback must always load.
	for _, r := range slices.Concat(fs.goSans, fs.goSansI, fs.goMono, fs.goMonoI) {
		if fs.load(r) == nil {
			return fmt.Errorf("text: bundled font %s: %w", r.family, r.err)
		}
	}
	return nil
}

func isSystemDiskMonoFace(r *faceRec) bool {
	return r.data == nil && r.source == nil &&
		r.path != "" && !strings.HasPrefix(r.path, "go:") && r.color == NoColor
}

func (fs *FontSystem) canUseDirectWrite(r *faceRec) bool {
	return fs.directWrite && isSystemDiskMonoFace(r)
}

func (fs *FontSystem) canUseFreeType(r *faceRec) bool {
	return fs.freeType && isSystemDiskMonoFace(r)
}

func (fs *FontSystem) openFTFace(path string, index int, variable bool, wght, opsz float32) (*ftFace, error) {
	if fs.ftLib == nil {
		lib, err := newFTLibrary()
		if err != nil {
			return nil, err
		}
		fs.ftLib = lib
	}
	return fs.ftLib.openFontFace(path, index, variable, wght, opsz)
}

// load parses the face on first use. It returns nil when the face cannot be
// loaded; such faces are skipped by the fallback chain.
func (fs *FontSystem) load(r *faceRec) *font.Face {
	if fs.closed || r == nil {
		return nil
	}
	if r.loaded {
		return r.face
	}
	data := r.data
	if r.source != nil {
		// Validate even when another instance already populated fs.fonts.
		key := fontKey{r.path, r.index}
		cached := fs.fonts[key]
		useCT := fs.coreText && r.color != ColorLayers
		raw, parsed, digest, err := fs.readSourceLocked(r.source, r.index, r.color, useCT, cached != nil)
		if fs.closed {
			return nil
		}
		if digest != nil && r.source.digest == nil {
			r.source.digest = digest
		}
		if r.loaded { // a concurrent or reentrant caller won publication
			return r.face
		}
		if err != nil {
			r.loaded, r.err = true, err
			return nil
		}
		if parsed != nil && fs.fonts[key] == nil {
			fs.fonts[key] = parsed
		}
		data = raw
	}
	r.loaded = true
	if fs.coreText && !strings.HasPrefix(r.path, "go:") && r.color != ColorLayers {
		switch {
		case data != nil:
			if !isWOFF1Magic(data) {
				if ct, err := newCTFaceFromDataPS(data, r.index, r.psName, r.variable, r.wght, r.opszValue(), r.oblique); err == nil {
					r.ct = ct
				}
			}
		case r.path != "":
			ct, err := newCTFacePS(r.path, r.index, r.psName, r.variable, r.wght, r.opszValue(), r.oblique)
			if err != nil {
				r.err = err
				return nil
			}
			r.ct = ct
		}
	}
	if fs.canUseDirectWrite(r) {
		if dw, err := newDWFace(r.path, r.index, r.variable, r.wght, r.opszValue()); err == nil {
			r.dw = dw
		}
	}
	if fs.canUseFreeType(r) {
		if ftFace, err := fs.openFTFace(r.path, r.index, r.variable, r.wght, r.opszValue()); err == nil {
			r.ft = ftFace
		}
	}
	ft, err := fs.parse(r, data)
	if err != nil {
		closeFaceRec(r)
		r.err = err
		return nil
	}
	face := font.NewFace(ft)
	if r.variable {
		vars := make([]font.Variation, 0, 2)
		if r.wght > 0 {
			vars = append(vars, font.Variation{Tag: tagWght, Value: r.wght})
		}
		vars = append(vars, font.Variation{Tag: tagOpsz, Value: r.opszValue()})
		face.SetVariations(vars)
	}
	r.upem = float64(ft.Upem())
	if r.upem <= 0 {
		r.upem = 1000
	}
	if r.ct != nil {
		asc, desc, gap, upem := r.ct.metrics()
		s := r.upem / upem
		r.asc, r.desc, r.gap = asc*s, desc*s, gap*s
	} else if ext, ok := face.FontHExtents(); ok && ext.Ascender > 0 {
		r.asc, r.desc, r.gap = float64(ext.Ascender), -float64(ext.Descender), float64(ext.LineGap)
	} else {
		r.asc, r.desc = 0.8*r.upem, 0.2*r.upem
	}
	r.face = face
	var ftSpec *ftFaceSpec
	if r.ft != nil {
		ftSpec = r.ft.spec
	}
	spec := &rasterFaceSpec{
		ft:            face.Font,
		ct:            r.ct,
		dw:            r.dw,
		ftSpec:        ftSpec,
		colr:          r.colr,
		upem:          r.upem,
		wght:          r.wght,
		opsz:          r.opszValue(),
		variable:      r.variable,
		oblique:       r.oblique,
		syntheticBold: r.syntheticBold,
		color:         r.color,
	}
	r.spec = spec
	fs.rasterSpecs.publish(r.id, spec)
	return face
}

// readSourceLocked drops mu for all calls into the application filesystem.
// Use the same handle for verification and table reads. No shared face or
// cache is touched until mu is reacquired, including on a callback panic.
func (fs *FontSystem) readSourceLocked(src *fontSource, index int, color ColorFormat, useCT, cached bool) ([]byte, *parsedFont, *[32]byte, error) {
	modTime := src.modTime
	needDigest := src.digest == nil
	fs.mu.Unlock()
	defer fs.mu.Lock()
	f, err := src.fsys.Open(src.path)
	if err != nil {
		return nil, nil, nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, nil, nil, err
	}
	ra, ok := f.(io.ReaderAt)
	if !ok || fi.Size() != src.size || !fi.ModTime().Equal(modTime) {
		return nil, nil, nil, errFontChanged
	}
	res := io.NewSectionReader(ra, 0, src.size)
	var data []byte
	var resource ot.Resource = res
	var digest *[32]byte
	if useCT {
		// Check the exact snapshot passed to CoreText and its Go fallback.
		data = make([]byte, src.size)
		if _, err := readFullAt(res, data, 0); err != nil {
			return nil, nil, nil, err
		}
		if fingerprintFontBytes(data) != src.fingerprint {
			return nil, nil, nil, errFontChanged
		}
		if needDigest {
			sum := sha256.Sum256(data)
			digest = &sum
		}
		resource = ot.NewSlicedResource(data)
	} else if fp, ok := fingerprintReaderAt(res); !ok || fp != src.fingerprint {
		return nil, nil, nil, errFontChanged
	}
	lds, err := ot.NewLoaders(resource)
	if err != nil || computeLoadersMetaDigest(lds) != src.metadata {
		return nil, nil, nil, errFontChanged
	}
	if !useCT && needDigest {
		digest = digestReaderAt(ra, src.size)
	}
	if useCT || cached {
		return data, nil, digest, nil
	}
	ft, colr, err := parseSFNTResource(res, src.size, nil, src.path, index, color == ColorLayers)
	if err != nil {
		return nil, nil, nil, err
	}
	return nil, &parsedFont{ft: ft, colr: colr}, digest, nil
}

func quantizeHalfPt(v float64) float32 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= math.MaxFloat32/2 {
		return math.MaxFloat32
	}
	return float32(math.Round(v*2) / 2)
}

// opszValue is the optical size the face is loaded with: its instance
// value, or textOpticalSize within the opsz axis range.
func (r *faceRec) opszValue() float32 {
	if r.opsz > 0 {
		return r.opsz
	}
	if r.omax > r.omin {
		return min(max(textOpticalSize, r.omin), r.omax)
	}
	return textOpticalSize
}

// instance selects the exact half-point optical size, clamped to the axis.
// The LRU is per base face. The registry owns each published ID and CTFont
// so cycling through more than maxInstances sizes never republishes a face.
func (fs *FontSystem) instance(r *faceRec, logical float64) *faceRec {
	if fs.closed || r == nil {
		return r
	}
	if r.origin != nil {
		r = r.origin
	}
	if !r.variable || !(r.omax > r.omin) || r.color != NoColor || !(logical > 0) {
		return r
	}
	v := min(max(quantizeHalfPt(logical), r.omin), r.omax)
	if v == r.opszValue() {
		return r
	}
	if i, ok := r.inst.get(v); ok {
		return i
	}
	i := fs.recs[recKey{r.path, r.index, r.wght, v, r.oblique, r.syntheticBold}]
	if i == nil {
		i = fs.register(&faceRec{
			family: r.family, psName: r.psName, weight: r.weight, width: r.width, slant: r.slant,
			path: r.path, source: r.source, data: r.data, index: r.index,
			wght: r.wght, variable: true, omin: r.omin, omax: r.omax, opsz: v, origin: r,
			italic: r.italic, oblique: r.oblique, syntheticBold: r.syntheticBold, cmap: r.cmap,
		})
	}
	if fs.load(i) == nil {
		return r
	}
	if r.inst == nil {
		r.inst = &fixedLRU[float32, *faceRec]{cap: maxInstances}
	}
	r.inst.put(v, i)
	return i
}

// parse returns the parsed font shared by all instances of a face source,
// separating CoreText shaping-only faces (outlines stripped) from full-outline
// faces and preserving COLRv0 data when needed.
func (fs *FontSystem) parse(r *faceRec, tempData []byte) (*font.Font, error) {
	if r.path == "" {
		ft, err := parseFontWithTemp(r, tempData)
		if r.cmap != nil {
			r.cmap.cm = nil
			if ft != nil {
				r.cmap.cm = ft.Cmap
			}
		}
		return ft, err
	}
	k := fontKey{r.path, r.index}
	p := fs.fonts[k]
	if r.ct != nil || r.dw != nil || r.ft != nil {
		if p != nil && (p.shapingFt != nil || p.shapingErr != nil) {
			return p.shapingFt, p.shapingErr
		}
		ft, err := parseFontWithTemp(r, tempData)
		if p == nil {
			p = &parsedFont{}
			fs.fonts[k] = p
		}
		p.shapingFt, p.shapingErr = ft, err
		if e := fs.cmaps[k]; e != nil {
			e.cm = nil
			if ft != nil {
				e.cm = ft.Cmap
			}
		}
		return ft, err
	}
	if p != nil && (p.ft != nil || p.err != nil) {
		if p.err == nil && r.color == ColorLayers && p.colr == nil {
			if _, colrErr := parseFontWithTemp(r, tempData); colrErr == nil && r.colr != nil {
				p.colr = r.colr
			}
		}
		if r.colr == nil && p.colr != nil {
			r.colr = p.colr
		}
		return p.ft, p.err
	}
	ft, err := parseFontWithTemp(r, tempData)
	if p == nil {
		p = &parsedFont{}
		fs.fonts[k] = p
	}
	p.ft, p.colr, p.err = ft, r.colr, err
	if e := fs.cmaps[k]; e != nil {
		e.cm = nil // drop the map read alone
		if ft != nil {
			e.cm = ft.Cmap
		}
	}
	return ft, err
}

func parseFont(r *faceRec) (*font.Font, error) {
	return parseFontWithTemp(r, nil)
}

func parseFontWithTemp(r *faceRec, tempData []byte) (*font.Font, error) {
	if r.ct != nil {
		return r.ct.shapingFont()
	}
	if r.dw != nil {
		return r.dw.shapingFont()
	}
	if r.ft != nil {
		return r.ft.shapingFont()
	}
	data := r.data
	if tempData != nil {
		data = tempData
	}
	if data != nil {
		ft, colr, err := parseSFNTBytes(data, r.index, r.color == ColorLayers)
		if err != nil {
			return nil, err
		}
		r.colr = colr
		return ft, nil
	}
	if r.source != nil {
		return nil, errFontChanged
	}
	// shapingResource reads each needed table into an independent slice, so
	// the file can be closed as soon as parsing completes.
	file, err := os.Open(r.path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	ft, colr, err := parseSFNTFile(file, r.path, r.index, r.color == ColorLayers)
	if err != nil {
		return nil, err
	}
	r.colr = colr
	return ft, nil
}

// openFace opens a font file and returns the loader of face index. The
// caller closes the file.
func openFace(path string, index int) (*os.File, *ot.Loader, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	lds, err := ot.NewLoaders(file)
	if err == nil && (index < 0 || index >= len(lds)) {
		err = fmt.Errorf("text: face index %d out of range in %s", index, path)
	}
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	return file, lds[index], nil
}

// readCmapFromResource reads only the character map of face index in res,
// selected as font.NewFont does so lookups match NominalGlyph.
func readCmapFromResource(res ot.Resource, index int) (font.Cmap, error) {
	var hdr [4]byte
	if _, err := res.Seek(0, io.SeekStart); err == nil {
		if _, err := io.ReadFull(res, hdr[:]); err == nil && isWOFF2Magic(hdr[:]) {
			return nil, errWOFF2Unsupported
		}
		_, _ = res.Seek(0, io.SeekStart)
	}
	lds, err := ot.NewLoaders(res)
	if err != nil {
		return nil, err
	}
	if index < 0 || index >= len(lds) {
		return nil, fmt.Errorf("text: face index %d out of range", index)
	}
	return readCmapFromLoader(lds[index])
}

func readCmapFromLoader(ld *ot.Loader) (font.Cmap, error) {
	raw, _ := ld.RawTable(tagOS2)
	os2, _, _ := tables.ParseOs2(raw)
	raw, err := ld.RawTable(tagCmap)
	if err != nil {
		return nil, err
	}
	cmap, _, err := tables.ParseCmap(raw)
	if err != nil {
		return nil, err
	}
	cm, _, err := font.ProcessCmap(cmap, os2.FontPage())
	return cm, err
}

// readCmap reads only the character map of a file face, selected as
// font.NewFont does, so lookups agree with the loaded face's NominalGlyph.
func readCmap(path string, index int) (font.Cmap, error) {
	file, ld, err := openFace(path, index)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readCmapFromLoader(ld)
}

// hasRune reports whether the face loads and maps r to a glyph.
func (fs *FontSystem) hasRune(rec *faceRec, r rune) bool {
	return fs.mapsRune(rec, r) && fs.load(rec) != nil
}

// mapsRune reports whether the character map of the face maps r to a glyph.
// A face is not loaded for that: a grapheme no face covers would otherwise
// load the whole fallback chain (D1345). It loads the face only when its
// character map cannot be read alone. Loaded faces answer through
// NominalGlyph, which caches lookups.
func (fs *FontSystem) mapsRune(rec *faceRec, r rune) bool {
	if fs.closed || rec == nil {
		return false
	}
	if !rec.loaded {
		if cm := fs.coverage(rec); cm != nil {
			_, ok := cm.Lookup(r)
			return ok
		}
	}
	f := fs.load(rec)
	if f == nil {
		return false
	}
	_, ok := f.NominalGlyph(r)
	return ok
}

// coverage returns the character map of an unloaded face without marking it
// loaded or publishing raster specs (ADR-053 stage 1): shared by fontKey
// across file, CoreText file-backed, and identified in-memory faces under
// fs.mu; anonymous in-memory faces (path == "") stay per-faceRec. Nil means
// the map could not be read alone and the face must be loaded instead.
func (fs *FontSystem) coverage(rec *faceRec) font.Cmap {
	if fs.closed || rec == nil {
		return nil
	}
	if rec.cmap != nil {
		return rec.cmap.cm
	}
	if rec.path == "" {
		if rec.data == nil {
			return nil
		}
		cm, _ := readCmapFromResource(ot.NewSlicedResource(rec.data), rec.index)
		rec.cmap = &cmapEntry{cm: cm}
		return cm
	}
	k := fontKey{rec.path, rec.index}
	e := fs.cmaps[k]
	if e == nil {
		e = &cmapEntry{}
		if p, ok := fs.fonts[k]; ok {
			if p.ft != nil {
				e.cm = p.ft.Cmap
			} else if p.shapingFt != nil {
				e.cm = p.shapingFt.Cmap
			}
		} else if rec.data != nil {
			e.cm, _ = readCmapFromResource(ot.NewSlicedResource(rec.data), rec.index)
		} else if rec.source == nil {
			e.cm, _ = readCmap(rec.path, rec.index) // nil: load the face instead
		}
		fs.cmaps[k] = e
	}
	rec.cmap = e
	return e.cm
}

func (r *faceRec) metrics(size float64) Metrics {
	s := size / r.upem
	m := Metrics{Ascent: float32(r.asc * s), Descent: float32(r.desc * s), LineGap: float32(r.gap * s)}
	m.LineHeight = float32((r.asc + r.desc + r.gap) * s)
	return m
}

type chainKey struct {
	w      Weight
	family string // canonical family list ("" = default sans-serif)
	italic bool
	// query is the logical size of the fallback queries of a size-specific
	// chain (0: the base chain, which queries at textOpticalSize).
	query float32
	// lang is the language the chain picks fonts for, reduced by chainLang
	// ("": the preferred languages).
	lang string
}

// chain is the fallback order for one weight/family/italic combination, and
// for sizes above textOpticalSize also one query size (chainForSize).
type chain struct {
	key     chainKey
	faces   []*faceRec // may contain faces that fail to load
	primary *faceRec   // first available face containing U+0020
	// fallbackAt is where CoreText fallback faces are inserted: before the
	// bundled Go fonts. misses holds graphemes CoreText found no face for;
	// query is the font fallback queries start from (created on first use).
	fallbackAt int
	misses     map[string]bool
	query      *ctQuery
	// sized bounds the size-specific chains derived from a base chain.
	sized *fixedLRU[float32, *chain]
}

// chainFor returns family list -> (sans-serif if no generic family) -> CJK ->
// Korean -> scripts -> emoji -> symbols -> Go fonts for text of a canonical
// language tag (ADR-010, ADR-059 §4.1).
func (fs *FontSystem) chainFor(w Weight, fam string, italic bool, lang string) *chain {
	return fs.chain(chainKey{w: w, family: canonFamily(fam), italic: italic, lang: fs.chainLang(lang)})
}

// chainForSize returns the chain for text of a logical size. With CoreText,
// sizes above textOpticalSize get size-specific chains in a bounded 32-slot LRU
// after 0.5 pt quantization (ADR-008, ADR-059 §4.7). Sizes above maxQuerySize
// share one chain.
func (fs *FontSystem) chainForSize(w Weight, fam string, italic bool, lang string, logical float64) *chain {
	if fs.closed {
		return &chain{}
	}
	base := fs.chainFor(w, fam, italic, lang)
	if fs.closed || !fs.coreText || !(logical > textOpticalSize) {
		return base
	}
	q := min(quantizeHalfPt(logical), maxQuerySize)
	if q <= textOpticalSize {
		return base
	}
	if base.sized != nil {
		if c, ok := base.sized.get(q); ok {
			return c
		}
	}
	k := base.key
	k.query = q
	c := fs.chain(k)
	if fs.closed {
		return c
	}
	if base.sized == nil {
		base.sized = &fixedLRU[float32, *chain]{cap: maxInstances}
	}
	if _, evicted, ok := base.sized.put(q, c); ok && evicted != nil && evicted != c {
		if fs.chains[evicted.key] == evicted {
			delete(fs.chains, evicted.key)
		}
		if evicted.query != nil {
			evicted.query.close()
			evicted.query = nil
		}
	}
	return c
}

// matchFamilyFaces selects a single face from candidates using the three-step
// ADR-059 §4.4 filter: width (prefer usWidthClass=5, else closest), style
// (italic/oblique/synthetic-oblique or normal/oblique/italic), CSS Fonts 4
// weight, and optional synthetic bold when w >= 600 and selected weight <= 500.
func (fs *FontSystem) matchFamilyFaces(candidates []*faceRec, w Weight, wantItalic bool) *faceRec {
	if len(candidates) == 0 {
		return nil
	}
	if w == 0 {
		w = WeightRegular
	}

	// Step 1: width class (prefer usWidthClass = 5, else smallest |width - 5|;
	// on equal distance prefer narrower width <= 5).
	bestDist := 255
	bestWidth := uint8(0)
	for _, r := range candidates {
		rw := r.width
		if rw == 0 {
			rw = 5
		}
		d := int(rw) - 5
		if d < 0 {
			d = -d
		}
		if d < bestDist || (d == bestDist && rw < bestWidth) {
			bestDist = d
			bestWidth = rw
		}
	}
	var widthMatched []*faceRec
	for _, r := range candidates {
		rw := r.width
		if rw == 0 {
			rw = 5
		}
		if rw == bestWidth {
			widthMatched = append(widthMatched, r)
		}
	}

	// Step 2: style (italic -> oblique -> synthetic oblique; upright -> normal -> oblique -> italic).
	var normals, obliques, italics []*faceRec
	for _, r := range widthMatched {
		switch {
		case r.slant == slantOblique || r.oblique:
			obliques = append(obliques, r)
		case r.slant == slantItalic || r.italic:
			italics = append(italics, r)
		default:
			normals = append(normals, r)
		}
	}

	var bucket []*faceRec
	needSynthOblique := false
	if wantItalic {
		switch {
		case len(italics) > 0:
			bucket = italics
		case len(obliques) > 0:
			bucket = obliques
		default:
			bucket = normals
			needSynthOblique = true
		}
	} else {
		switch {
		case len(normals) > 0:
			bucket = normals
		case len(obliques) > 0:
			bucket = obliques
		default:
			bucket = italics
		}
	}

	// Step 3: CSS Fonts 4 weight matching.
	picked := pickCSSWeight(bucket, w)
	if picked == nil {
		return nil
	}
	if needSynthOblique {
		picked = fs.obliqueTwin(picked)
	}
	// Step 4: synthetic bold when requested weight >= 600, matched face <= 500, and non-color.
	return fs.withSyntheticBold(picked, w)
}

func (fs *FontSystem) withSyntheticBold(picked *faceRec, w Weight) *faceRec {
	if w >= WeightSemiBold && picked.weight <= WeightMedium && picked.color == NoColor {
		picked = fs.boldTwin(picked)
	}
	return picked
}

func (fs *FontSystem) familyFaces(up, it family) []*faceRec {
	if len(up) == 0 && len(it) == 0 {
		return nil
	}
	out := make([]*faceRec, 0, len(up)+len(it))
	out = append(out, up...)
	out = append(out, it...)
	return out
}

func (fs *FontSystem) chain(k chainKey) *chain {
	k.family = canonFamily(k.family)
	if fs.closed {
		return &chain{key: k}
	}
	if c, ok := fs.chains[k]; ok {
		return c
	}
	gen := fs.gen
	w, italic := k.w, k.italic
	han := fs.hanLocale(k.lang)

	c := &chain{key: k}
	var firstLoaded *faceRec
	appendFace := func(r *faceRec) {
		if fs.closed || r == nil || containsFace(c.faces, r) {
			return
		}
		c.faces = append(c.faces, r)
		if c.primary == nil && r.color == NoColor && fs.hasRune(r, ' ') {
			c.primary = r
		}
		if fs.closed {
			return
		}
		if firstLoaded == nil && r.color == NoColor && r.loaded && r.face != nil {
			firstLoaded = r
		}
	}

	names := []string{FontSansSerif}
	if k.family != "" {
		names = strings.Split(k.family, familySep)
	}

	sansPool := fs.familyFaces(fs.sans, fs.sansI)
	monoPool := fs.familyFaces(fs.mono, fs.monoI)

	var shadowed []string
	hasGeneric := false
	firstGeneric := ""
	for _, name := range names {
		if fs.closed {
			return &chain{key: k}
		}
		switch name {
		case FontSansSerif, FontSystemUI:
			hasGeneric = true
			if firstGeneric == "" {
				firstGeneric = name
			}
			appendFace(fs.matchFamilyFaces(sansPool, w, italic))
		case FontSerif:
			hasGeneric = true
			if firstGeneric == "" {
				firstGeneric = name
			}
			fs.ensureSerif()
			if fs.closed {
				return &chain{key: k}
			}
			appendFace(fs.matchFamilyFaces(fs.familyFaces(fs.serif, fs.serifI), w, italic))
		case FontMonospace:
			hasGeneric = true
			if firstGeneric == "" {
				firstGeneric = name
			}
			appendFace(fs.matchFamilyFaces(monoPool, w, italic))
		default:
			if faces := fs.appFamilies[name]; len(faces) > 0 {
				shadowed = append(shadowed, name)
				appendFace(fs.matchFamilyFaces(faces, w, italic))
				continue
			}
			if faces := fs.resolveSystemFamily(name); len(faces) > 0 {
				if fs.closed {
					return &chain{key: k}
				}
				appendFace(fs.matchFamilyFaces(faces, w, italic))
			}
		}
	}
	if fs.closed {
		return &chain{key: k}
	}
	// Only explicitly requested application families shadow system
	// fallbacks. Never remove faces from the shared family slices.
	appendFallback := func(f family, wantItalic bool) {
		if fs.closed {
			return
		}
		if len(shadowed) > 0 {
			f = slices.DeleteFunc(slices.Clone(f), func(r *faceRec) bool {
				return slices.Contains(shadowed, familyKey(r.family))
			})
		}
		appendFace(fs.matchFamilyFaces(f, w, wantItalic))
	}
	if !hasGeneric {
		appendFallback(sansPool, italic)
	}

	if italic {
		appendFallback(fs.cjkI[han], true)
		appendFallback(fs.koreanI, true)
		for _, f := range fs.scriptsI {
			if fs.closed {
				return &chain{key: k}
			}
			appendFallback(f, true)
		}
	} else {
		appendFallback(fs.cjk[han], false)
		appendFallback(fs.korean, false)
		for _, f := range fs.scripts {
			if fs.closed {
				return &chain{key: k}
			}
			appendFallback(f, false)
		}
	}
	appendFallback(fs.emoji, false)
	if italic {
		appendFallback(fs.symbolsI, true)
	} else {
		appendFallback(fs.symbols, false)
	}
	if fs.closed {
		return &chain{key: k}
	}

	c.fallbackAt = len(c.faces)
	if firstGeneric == FontMonospace {
		appendFace(fs.matchFamilyFaces(fs.familyFaces(fs.goMono, fs.goMonoI), w, italic))
	} else {
		appendFace(fs.matchFamilyFaces(fs.familyFaces(fs.goSans, fs.goSansI), w, italic))
	}
	if fs.closed {
		return &chain{key: k}
	}

	if c.primary == nil {
		if firstLoaded != nil {
			c.primary = firstLoaded
		} else {
			for _, r := range c.faces {
				if fs.closed {
					return &chain{key: k}
				}
				if r.color == NoColor && fs.load(r) != nil {
					c.primary = r
					break
				}
			}
		}
	}
	// Loading an application file can reenter the registry or close fs. Do not
	// publish an obsolete chain or overwrite one built in the meantime.
	if fs.closed {
		return &chain{key: k}
	}
	if gen != fs.gen {
		return fs.chain(k)
	}
	if existing := fs.chains[k]; existing != nil {
		return existing
	}
	fs.chains[k] = c
	return c
}

func containsFace(fs []*faceRec, r *faceRec) bool {
	for _, x := range fs {
		if x == r {
			return true
		}
	}
	return false
}

func (fs *FontSystem) obliqueTwin(r *faceRec) *faceRec {
	if fs.closed || r == nil || r.oblique || r.italic || r.color != NoColor {
		return r
	}
	if r.obliqueTwin != nil {
		return r.obliqueTwin
	}
	width := r.width
	if width == 0 {
		width = 5
	}
	t := fs.register(&faceRec{
		family: r.family, psName: r.psName, weight: r.weight, width: width, slant: slantOblique,
		path: r.path, source: r.source, data: r.data, index: r.index,
		wght: r.wght, variable: r.variable, omin: r.omin, omax: r.omax, opsz: r.opsz, origin: r.origin,
		oblique: true, syntheticBold: r.syntheticBold, cmap: r.cmap,
	})
	r.obliqueTwin = t
	return t
}

func (fs *FontSystem) boldTwin(r *faceRec) *faceRec {
	if fs.closed || r == nil || r.syntheticBold || r.color != NoColor {
		return r
	}
	if r.boldTwin != nil {
		return r.boldTwin
	}
	width := r.width
	if width == 0 {
		width = 5
	}
	t := fs.register(&faceRec{
		family: r.family, psName: r.psName, weight: r.weight, width: width, slant: r.slant,
		path: r.path, source: r.source, data: r.data, index: r.index,
		wght: r.wght, variable: r.variable, omin: r.omin, omax: r.omax, opsz: r.opsz, origin: r.origin,
		italic: r.italic, oblique: r.oblique, syntheticBold: true, cmap: r.cmap,
	})
	r.boldTwin = t
	return t
}

// obliques returns synthetic oblique twins of an upright family: the same
// faces slanted by obliqueSkew when rasterized.
func (fs *FontSystem) obliques(f family) family {
	var out family
	for _, r := range f {
		out = out.add(fs.obliqueTwin(r))
	}
	return out
}

// italicOr returns italic if it has faces, else synthetic obliques of
// upright.
func (fs *FontSystem) italicOr(italic, upright family) family {
	if len(italic) > 0 {
		return italic
	}
	return fs.obliques(upright)
}

// describeChain lists the chain for diagnostics and tests.
func (fs *FontSystem) describeChain(w Weight, fam string, italic bool) []string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed {
		return nil
	}
	var out []string
	for _, r := range fs.chainFor(w, fam, italic, "").faces {
		s := fmt.Sprintf("#%d %q w%d %s[%d]", r.id, r.family, r.weight, r.path, r.index)
		if r.variable {
			s += fmt.Sprintf(" wght=%g", r.wght)
		}
		if r.italic {
			s += " italic"
		}
		if r.oblique {
			s += " oblique"
		}
		if r.syntheticBold {
			s += " synth-bold"
		}
		if r.err != nil {
			s += " (load error: " + r.err.Error() + ")"
		} else if !r.loaded {
			s += " (not loaded yet)"
		}
		out = append(out, s)
	}
	return out
}

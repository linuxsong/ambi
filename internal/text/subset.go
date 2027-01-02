package text

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/font/opentype/tables"
)

const (
	// inlineTableCap is the fixed inline capacity of shapingResource's table
	// directory and header buffer. Typical fonts (<= 27 shaping tables on
	// CoreText, <= 32 tables on most full fonts) stay completely inline without
	// heap allocation; larger fonts transparently spill to heap slices.
	inlineTableCap = 32

	// inlineMorxChainCap and inlineMorxSubCap bound the inline storage used when
	// inspecting a 'morx' table for pre-parse ligature subtable isolation.
	inlineMorxChainCap = 4
	inlineMorxSubCap   = 16
)

var (
	tagGDEF = ot.MustNewTag("GDEF")
	tagGPOS = ot.MustNewTag("GPOS")
	tagGSUB = ot.MustNewTag("GSUB")
	tagHVAR = ot.MustNewTag("HVAR")
	tagMVAR = ot.MustNewTag("MVAR")
	tagSTAT = ot.MustNewTag("STAT")
	tagAnkr = ot.MustNewTag("ankr")
	tagAvar = ot.MustNewTag("avar")
	tagBhed = ot.MustNewTag("bhed")
	tagFeat = ot.MustNewTag("feat")
	tagHead = ot.MustNewTag("head")
	tagHhea = ot.MustNewTag("hhea")
	tagHmtx = ot.MustNewTag("hmtx")
	tagKern = ot.MustNewTag("kern")
	tagKerx = ot.MustNewTag("kerx")
	tagMaxp = ot.MustNewTag("maxp")
	tagName = ot.MustNewTag("name")
	tagPost = ot.MustNewTag("post")
	tagTrak = ot.MustNewTag("trak")

	tagCFF  = ot.MustNewTag("CFF ")
	tagCFF2 = ot.MustNewTag("CFF2")
	tagEBDT = ot.MustNewTag("EBDT")
	tagEBLC = ot.MustNewTag("EBLC")
	tagBdat = ot.MustNewTag("bdat")
	tagBloc = ot.MustNewTag("bloc")
	tagGlyf = ot.MustNewTag("glyf")
	tagGvar = ot.MustNewTag("gvar")
	tagLoca = ot.MustNewTag("loca")

	tagTTCF  = ot.MustNewTag("ttcf")
	tagWOFF  = ot.MustNewTag("wOFF")
	tagWOFF2 = ot.MustNewTag("wOF2")
	tagDfont = ot.Tag(0x00000100)

	errNonSFNT             = errors.New("text: non-SFNT container")
	errWOFF2Unsupported    = errors.New("text: WOFF2 is not supported directly; pass TTF, OTF, TTC or WOFF 1.0")
	errVirtualOffsetBounds = errors.New("text: virtual SFNT offset exceeds uint32")
)

func isWOFF1Magic(data []byte) bool {
	return len(data) >= 4 && data[0] == 'w' && data[1] == 'O' && data[2] == 'F' && data[3] == 'F'
}

func isWOFF2Magic(data []byte) bool {
	return len(data) >= 4 && data[0] == 'w' && data[1] == 'O' && data[2] == 'F' && data[3] == '2'
}

// coreShapingTags are the shaping tables always fetched from a CoreText face
// when present (ADR-005, ADR-053 §7.2). STAT is probed for presence only and
// never copied; trak is fetched only when STAT is present; avar/HVAR/MVAR are
// fetched only when fvar is present. Outlines and color bitmaps stay with
// CoreText unless HarfBuzz needs outline fallback.
var coreShapingTags = [...]ot.Tag{
	tagOS2, tagGDEF, tagGPOS, tagGSUB, tagAnkr, tagCmap, tagFeat, tagFvar,
	tagHead, tagHhea, tagHmtx, tagKern, tagKerx, tagMaxp, tagMorx, tagName, tagPost,
}

// varShapingTags are read only when the face has an fvar table.
var varShapingTags = [...]ot.Tag{tagAvar, tagHVAR, tagMVAR}

// coreOutlineTags are added for CoreText faces only when HarfBuzz needs glyph
// outlines: fonts without GPOS and kerx (fallback mark positioning reads glyph
// extents) or variable fonts without HVAR (advances come from glyph variations).
var coreOutlineTags = [...]ot.Tag{tagCFF, tagCFF2, tagGlyf, tagLoca}

// minimalCmap is a valid 22-byte empty format-6 cmap (Microsoft Unicode BMP)
// used solely when parsing isolated 'morx' chunks via font.NewFont.
var minimalCmap = [...]byte{
	0, 0, // version = 0
	0, 1, // numTables = 1
	0, 3, // platformID = 3 (Microsoft)
	0, 1, // encodingID = 1 (Unicode BMP)
	0, 0, 0, 12, // offset = 12
	0, 6, // format = 6
	0, 10, // length = 10
	0, 0, // language = 0
	0, 0, // firstCode = 0
	0, 0, // entryCount = 0
}

// minimalHead is a 54-byte fallback 'head' table used only if a font lacks a
// raw 'head'/'bhed' slice while parsing isolated 'morx' chunks.
var minimalHead = [54]byte{
	0, 1, 0, 0, // version 1.0
	0, 0, 0, 0, // fontRevision
	0, 0, 0, 0, // checkSumAdjustment
	0x5F, 0x0F, 0x3C, 0xF5, // magicNumber
	0, 0, // flags
	0x03, 0xE8, // unitsPerEm = 1000
}

var _ ot.ResourceSlicer = (*shapingResource)(nil)

type shapingTableEntry struct {
	tag     ot.Tag
	vOffset uint32 // virtual offset inside shapingResource
	length  uint32 // table byte length
	srcOff  int64  // backing offset for raw/file sources
	data    []byte // cached or preloaded read-only table bytes (cap == len when set)
}

// shapingResource presents a filtered, zero-copy virtual SFNT view implementing
// ot.ResourceSlicer (ADR-053 §7.2). Only the compact SFNT header and filtered
// table directory are synthesized; table bodies are served directly on demand
// via Slice without concatenating an intermediate SFNT buffer or triggering
// Loader.findTableBuffer copies.
//
// Once parseFont finishes, any returned slices from Slice remain read-only and
// independent of the shapingResource header so the resulting *font.Font is
// deeply immutable for lock-free GlyphRasterizer reads (ADR-040 stage 2).
type shapingResource struct {
	flavor ot.Tag
	pos    int64
	total  int64
	hdrLen int

	hdrBuf    [12 + 16*inlineTableCap]byte
	hdr       []byte
	inlineEnt [inlineTableCap]shapingTableEntry
	entries   []shapingTableEntry

	raw      []byte
	file     io.ReaderAt
	fileSize int64 // >= 0 when known; bounds disk allocations before make([]byte, length)
}

func (r *shapingResource) init(flavor ot.Tag) {
	r.flavor = flavor
	r.pos = 0
	r.total = 0
	r.hdrLen = 0
	r.hdr = nil
	r.entries = r.inlineEnt[:0]
	r.raw = nil
	r.file = nil
	r.fileSize = -1
}

func (r *shapingResource) appendEntry(e shapingTableEntry) {
	if e.length == 0 {
		return
	}
	if r.entries == nil {
		r.entries = r.inlineEnt[:0]
	}
	if len(r.entries) == inlineTableCap && cap(r.entries) == inlineTableCap {
		grown := make([]shapingTableEntry, inlineTableCap, inlineTableCap*2)
		copy(grown, r.entries)
		r.entries = grown
	}
	r.entries = append(r.entries, e)
}

func (r *shapingResource) addData(tag ot.Tag, data []byte) {
	if len(data) == 0 || uint64(len(data)) > math.MaxUint32 {
		return
	}
	r.appendEntry(shapingTableEntry{
		tag:    tag,
		length: uint32(len(data)),
		data:   data[:len(data):len(data)],
	})
}

func (r *shapingResource) addBacking(tag ot.Tag, srcOff int64, length uint32, preloaded []byte) {
	if length == 0 {
		return
	}
	var data []byte
	if uint64(len(preloaded)) == uint64(length) {
		data = preloaded[:len(preloaded):len(preloaded)]
	}
	r.appendEntry(shapingTableEntry{
		tag:    tag,
		length: length,
		srcOff: srcOff,
		data:   data,
	})
}

func (r *shapingResource) finalize() error {
	if len(r.entries) > 1 {
		// Preserve insertion order for duplicates (first one wins, matching ot.Loader),
		// then sort ascending by tag so virtual offsets and tags are both monotonic.
		sorted := true
		for i := 1; i < len(r.entries); i++ {
			if r.entries[i].tag <= r.entries[i-1].tag {
				sorted = false
				break
			}
		}
		if !sorted {
			slices.SortStableFunc(r.entries, func(a, b shapingTableEntry) int {
				if a.tag < b.tag {
					return -1
				}
				if a.tag > b.tag {
					return 1
				}
				return 0
			})
			w := 1
			for i := 1; i < len(r.entries); i++ {
				if r.entries[i].tag != r.entries[w-1].tag {
					r.entries[w] = r.entries[i]
					w++
				}
			}
			r.entries = r.entries[:w]
		}
	}

	n := len(r.entries)
	if n > math.MaxUint16 {
		return fmt.Errorf("text: too many font tables (%d)", n)
	}
	hdrLen := 12 + 16*n
	if n <= inlineTableCap {
		r.hdr = r.hdrBuf[:hdrLen]
	} else {
		r.hdr = make([]byte, hdrLen)
	}

	be := binary.BigEndian
	be.PutUint32(r.hdr[0:4], uint32(r.flavor))
	be.PutUint16(r.hdr[4:6], uint16(n))
	var sr, sel, rs uint16
	if n > 0 {
		for 2<<sel <= n {
			sel++
		}
		sr = uint16(16 << sel)
		rs = uint16(16*n - int(sr))
	}
	be.PutUint16(r.hdr[6:8], sr)
	be.PutUint16(r.hdr[8:10], sel)
	be.PutUint16(r.hdr[10:12], rs)

	off := uint64(hdrLen)
	for i := range r.entries {
		e := &r.entries[i]
		if off > math.MaxUint32 || off+uint64(e.length) > math.MaxUint32 {
			return errVirtualOffsetBounds
		}
		e.vOffset = uint32(off)
		rec := r.hdr[12+16*i:]
		be.PutUint32(rec[0:4], uint32(e.tag))
		be.PutUint32(rec[4:8], 0) // checksum not verified by go-text
		be.PutUint32(rec[8:12], e.vOffset)
		be.PutUint32(rec[12:16], e.length)
		off = (off + uint64(e.length) + 3) &^ 3
	}

	r.hdrLen = hdrLen
	r.total = int64(off)
	r.pos = 0
	return nil
}

func (r *shapingResource) cached(tag ot.Tag) []byte {
	lo, hi := 0, len(r.entries)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if r.entries[mid].tag < tag {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo < len(r.entries) && r.entries[lo].tag == tag {
		return r.entries[lo].data
	}
	return nil
}

func (r *shapingResource) loadEntry(i int) ([]byte, error) {
	e := &r.entries[i]
	if e.data != nil {
		return e.data[:len(e.data):len(e.data)], nil
	}
	switch {
	case r.raw != nil:
		end := e.srcOff + int64(e.length)
		if e.srcOff < 0 || end < e.srcOff || end > int64(len(r.raw)) {
			return nil, io.ErrUnexpectedEOF
		}
		b := r.raw[e.srcOff:end:end]
		e.data = b
		return b, nil
	case r.file != nil:
		end := e.srcOff + int64(e.length)
		if e.srcOff < 0 || end < e.srcOff || (r.fileSize >= 0 && end > r.fileSize) {
			return nil, io.ErrUnexpectedEOF
		}
		b := make([]byte, e.length)
		if err := readAtExact(r.file, b, e.srcOff); err != nil {
			return nil, err
		}
		b = b[:len(b):len(b)]
		e.data = b
		return b, nil
	default:
		return nil, fmt.Errorf("text: missing backing store for table %s", e.tag)
	}
}

// entryAt returns the largest index i whose vOffset <= off, or -1 if off is in
// the header.
func (r *shapingResource) entryAt(off int64) int {
	if off < int64(r.hdrLen) || len(r.entries) == 0 {
		return -1
	}
	lo, hi := 0, len(r.entries)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if int64(r.entries[mid].vOffset) <= off {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo - 1
}

// Slice implements ot.ResourceSlicer, returning a read-only slice with cap == len
// covering [start, end) without copying whole tables.
func (r *shapingResource) Slice(start, end int64) ([]byte, error) {
	if start < 0 || end < start || end > r.total || start >= r.total {
		return nil, fmt.Errorf("text: invalid slice range [%d, %d) for size %d", start, end, r.total)
	}
	if end <= int64(r.hdrLen) {
		return r.hdr[start:end:end], nil
	}
	if i := r.entryAt(start); i >= 0 {
		e := &r.entries[i]
		eStart := int64(e.vOffset)
		eEnd := eStart + int64(e.length)
		if start >= eStart && end <= eEnd {
			data, err := r.loadEntry(i)
			if err != nil {
				return nil, err
			}
			s, t := start-eStart, end-eStart
			return data[s:t:t], nil
		}
	}
	// Cross-region or padding slice fallback.
	buf := make([]byte, end-start)
	n, err := r.ReadAt(buf, start)
	if err != nil {
		return nil, err
	}
	if n != len(buf) {
		return nil, io.ErrUnexpectedEOF
	}
	return buf[:len(buf):len(buf)], nil
}

func (r *shapingResource) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("text: negative offset")
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= r.total {
		return 0, io.EOF
	}
	written := 0
	for written < len(p) && off < r.total {
		if off < int64(r.hdrLen) {
			n := copy(p[written:], r.hdr[off:])
			written += n
			off += int64(n)
			continue
		}
		i := r.entryAt(off)
		if i < 0 {
			break
		}
		e := &r.entries[i]
		eStart := int64(e.vOffset)
		eEnd := eStart + int64(e.length)
		if off < eEnd {
			data, err := r.loadEntry(i)
			if err != nil {
				return written, err
			}
			n := copy(p[written:], data[off-eStart:])
			written += n
			off += int64(n)
			continue
		}
		// 4-byte alignment padding between tables (zero bytes).
		nextOff := r.total
		if i+1 < len(r.entries) {
			nextOff = int64(r.entries[i+1].vOffset)
		}
		pad := int(min(int64(len(p)-written), nextOff-off))
		clear(p[written : written+pad])
		written += pad
		off += int64(pad)
	}
	if written < len(p) {
		return written, io.EOF
	}
	return written, nil
}

func (r *shapingResource) Read(p []byte) (int, error) {
	if r.pos >= r.total {
		return 0, io.EOF
	}
	n, err := r.ReadAt(p, r.pos)
	r.pos += int64(n)
	return n, err
}

func (r *shapingResource) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = r.pos + offset
	case io.SeekEnd:
		next = r.total + offset
	default:
		return 0, errors.New("text: invalid whence")
	}
	if next < 0 {
		return 0, errors.New("text: negative seek position")
	}
	r.pos = next
	return next, nil
}

func readAtExact(r io.ReaderAt, buf []byte, off int64) error {
	if len(buf) == 0 {
		return nil
	}
	n, err := r.ReadAt(buf, off)
	if n == len(buf) && (err == nil || errors.Is(err, io.EOF)) {
		return nil
	}
	if err == nil || errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// shapingFont parses a CoreText face from on-demand shaping tables using a
// zero-copy shapingResource and pre-parse 'morx' ligature isolation (ADR-053
// §7.2). STAT is probed for presence only (never copied or exposed); trak is
// read only when STAT is present; outlines are added only when HarfBuzz needs
// them (no GPOS/kerx or fvar without HVAR).
func shapingFont(table func(ot.Tag) []byte, hasTable func(ot.Tag) bool) (*font.Font, error) {
	return buildShapingFont(table, hasTable, true)
}

func buildShapingFont(table func(ot.Tag) []byte, hasTable func(ot.Tag) bool, allowOutlines bool) (*font.Font, error) {
	var hasSTAT bool
	if hasTable != nil {
		hasSTAT = hasTable(tagSTAT)
	} else {
		hasSTAT = len(table(tagSTAT)) > 0
	}

	var res shapingResource
	res.init(ot.TrueType)

	var (
		hasGPOS, hasKerx, hasFvar, hasHVAR bool
		headRaw, maxpRaw, morxRaw          []byte
	)
	for _, tag := range coreShapingTags {
		d := table(tag)
		if len(d) == 0 {
			continue
		}
		switch tag {
		case tagGPOS:
			hasGPOS = true
		case tagKerx:
			hasKerx = true
		case tagFvar:
			hasFvar = true
		case tagHead:
			headRaw = d
		case tagMaxp:
			maxpRaw = d
		case tagMorx:
			morxRaw = d
			continue // decided below after inspectMorx
		}
		res.addData(tag, d)
	}
	if hasSTAT {
		if d := table(tagTrak); len(d) > 0 {
			res.addData(tagTrak, d)
		}
	}
	if hasFvar {
		for _, tag := range varShapingTags {
			if d := table(tag); len(d) > 0 {
				if tag == tagHVAR {
					hasHVAR = true
				}
				res.addData(tag, d)
			}
		}
	}
	if allowOutlines && ((!hasGPOS && !hasKerx) || (hasFvar && !hasHVAR)) {
		for _, tag := range coreOutlineTags {
			if d := table(tag); len(d) > 0 {
				res.addData(tag, d)
			}
		}
		if hasFvar {
			if d := table(tagGvar); len(d) > 0 {
				res.addData(tagGvar, d)
			}
		}
	}

	var (
		plan       morxPlan
		needsSplit bool
	)
	if len(morxRaw) > 0 {
		needsSplit = plan.inspect(morxRaw)
		if !needsSplit {
			res.addData(tagMorx, morxRaw)
		}
	}

	if err := res.finalize(); err != nil {
		return nil, err
	}
	ld, err := ot.NewLoader(&res)
	if err != nil {
		return nil, err
	}
	ft, err := font.NewFont(ld)
	if err != nil {
		return nil, err
	}
	if needsSplit {
		ft.Morx = parseMorxSplit(&plan, morxRaw, headRaw, maxpRaw)
	}
	return ft, nil
}

type parsedSFNT struct {
	ft      *font.Font
	colr    *colrTable
	hasFvar bool
}

func hasValidFvarTable(raw []byte) bool {
	if len(raw) < 16 {
		return false
	}
	fv, _, err := tables.ParseFvar(raw)
	return err == nil && len(fv.FvarRecords.Axis) > 0
}

func loaderHasValidFvar(ld *ot.Loader) bool {
	if !ld.HasTable(tagFvar) {
		return false
	}
	raw, err := ld.RawTable(tagFvar)
	return err == nil && hasValidFvarTable(raw)
}

// parseSFNTBytes parses an in-memory font (single face, collection, or WOFF)
// keeping outlines and color bitmaps for non-CoreText rasterization, while
// excluding STAT (and trak without STAT), excluding COLR for ColorLayers faces,
// and isolating non-trailing 'morx' ligature subtables before font.NewFont.
func parseSFNTBytes(data []byte, index int, colrLayers bool) (parsedSFNT, error) {
	return parseSFNTResource(nil, -1, data, "", index, colrLayers)
}

// parseSFNTFile parses an on-disk font file on demand via shapingResource,
// keeping outlines and color bitmaps for non-CoreText rasterization and
// replacing the legacy withoutCOLR/hiddenTag and trimMorx paths.
func parseSFNTFile(file *os.File, path string, index int, colrLayers bool) (parsedSFNT, error) {
	fileSize := int64(-1)
	if fi, err := file.Stat(); err == nil && fi.Size() >= 0 {
		fileSize = fi.Size()
	}
	return parseSFNTResource(file, fileSize, nil, path, index, colrLayers)
}

func parseSFNTResource(r io.ReaderAt, fileSize int64, raw []byte, path string, index int, colrLayers bool) (parsedSFNT, error) {
	var dir sfntDir
	var err error
	if raw != nil {
		err = dir.readBytes(raw, index, true)
	} else {
		err = dir.read(r, index, true)
	}
	if errors.Is(err, errNonSFNT) {
		var src ot.Resource
		if raw != nil {
			src = ot.NewSlicedResource(raw)
		} else if f, ok := r.(ot.Resource); ok {
			src = f
		} else {
			return parsedSFNT{}, err
		}
		return parseNonSFNT(src, path, index, colrLayers)
	}
	if err != nil {
		return parsedSFNT{}, err
	}

	var hasOutline, hasMonoBitmap, hasColorBitmap bool
	var (
		hasSTAT   bool
		hasTrak   bool
		colrEntry sfntDirEntry
		cpalEntry sfntDirEntry
		fvarEntry sfntDirEntry
		morxEntry sfntDirEntry
	)
	for _, e := range dir.entries {
		switch e.tag {
		case tagSTAT:
			hasSTAT = true
		case tagTrak:
			hasTrak = true
		case tagGlyf, tagCFF, tagCFF2:
			hasOutline = true
		case tagEBDT, tagBdat:
			hasMonoBitmap = true
		case tagCBDT, tagSbix:
			hasColorBitmap = true
		case tagCOLR:
			colrEntry = e
		case tagCPAL:
			cpalEntry = e
		case tagFvar:
			fvarEntry = e
		case tagMorx:
			morxEntry = e
		}
	}

	readEntry := func(e sfntDirEntry) ([]byte, error) {
		if e.length == 0 {
			return nil, nil
		}
		start := int64(e.offset)
		end := start + int64(e.length)
		if raw != nil {
			if start < 0 || end < start || end > int64(len(raw)) {
				return nil, io.ErrUnexpectedEOF
			}
			return raw[start:end:end], nil
		}
		if start < 0 || end < start || (fileSize >= 0 && end > fileSize) {
			return nil, io.ErrUnexpectedEOF
		}
		b := make([]byte, e.length)
		if err := readAtExact(r, b, start); err != nil {
			return nil, err
		}
		return b[:len(b):len(b)], nil
	}

	var colr *colrTable
	if colrLayers {
		colrRaw, _ := readEntry(colrEntry)
		cpalRaw, _ := readEntry(cpalEntry)
		colr = parseCOLRv0(colrRaw, cpalRaw)
		if colr == nil {
			return parsedSFNT{}, fmt.Errorf("text: no usable COLRv0 layers in %s", path)
		}
	}

	var (
		fvarRaw []byte
		hasFvar bool
	)
	if fvarEntry.length >= 16 {
		if b, err := readEntry(fvarEntry); err == nil {
			fvarRaw = b
			hasFvar = hasValidFvarTable(fvarRaw)
		}
	}

	var (
		morxRaw    []byte
		plan       morxPlan
		needsSplit bool
	)
	if morxEntry.length > 0 {
		if b, err := readEntry(morxEntry); err == nil {
			morxRaw = b
			needsSplit = plan.inspect(morxRaw)
		}
	}

	// go-text's GlyphExtents prefers bitmap strikes, even at zero ppem.
	// Grayscale masks use outlines, so measure those same outlines.
	hideMonoBitmap := hasOutline && hasMonoBitmap && !hasColorBitmap

	// Fast path for in-memory fonts requiring no table hiding or morx split:
	// pass raw directly via ot.NewSlicedResource without synthesizing a virtual
	// shapingResource directory.
	if raw != nil && !hasSTAT && !hasTrak && !colrLayers && !needsSplit && !hideMonoBitmap {
		lds, err := ot.NewLoaders(ot.NewSlicedResource(raw))
		if err != nil {
			return parsedSFNT{}, err
		}
		if index < 0 || index >= len(lds) {
			return parsedSFNT{}, fmt.Errorf("text: face index %d out of range in %s", index, path)
		}
		ft, err := font.NewFont(lds[index])
		if err != nil {
			return parsedSFNT{}, err
		}
		return parsedSFNT{ft: ft, hasFvar: hasFvar}, nil
	}

	var res shapingResource
	res.init(dir.flavor)
	res.raw = raw
	if raw == nil {
		res.file = r
		res.fileSize = fileSize
	}
	for _, e := range dir.entries {
		switch e.tag {
		case tagEBDT, tagEBLC, tagBdat, tagBloc:
			if hideMonoBitmap {
				continue
			}
		case tagSTAT:
			continue
		case tagTrak:
			if !hasSTAT {
				continue
			}
		case tagCOLR:
			if colrLayers {
				continue
			}
		case tagFvar:
			res.addBacking(e.tag, int64(e.offset), e.length, fvarRaw)
			continue
		case tagMorx:
			if needsSplit {
				continue
			}
			res.addBacking(e.tag, int64(e.offset), e.length, morxRaw)
			continue
		}
		res.addBacking(e.tag, int64(e.offset), e.length, nil)
	}

	if err := res.finalize(); err != nil {
		return parsedSFNT{}, err
	}
	ld, err := ot.NewLoader(&res)
	if err != nil {
		return parsedSFNT{}, err
	}
	ft, err := font.NewFont(ld)
	if err != nil {
		return parsedSFNT{}, err
	}
	if needsSplit {
		headRaw := res.cached(tagBhed)
		if len(headRaw) == 0 {
			headRaw = res.cached(tagHead)
		}
		maxpRaw := res.cached(tagMaxp)
		ft.Morx = parseMorxSplit(&plan, morxRaw, headRaw, maxpRaw)
	}
	return parsedSFNT{ft: ft, colr: colr, hasFvar: hasFvar}, nil
}

// parseNonSFNT handles WOFF and dfont containers through ot.NewLoaders while
// applying the exact same pre-parse STAT/trak/COLR/morx filtering.
func parseNonSFNT(src ot.Resource, path string, index int, colrLayers bool) (parsedSFNT, error) {
	lds, err := ot.NewLoaders(src)
	if err != nil {
		return parsedSFNT{}, err
	}
	if index < 0 || index >= len(lds) {
		return parsedSFNT{}, fmt.Errorf("text: face index %d out of range in %s", index, path)
	}
	ld := lds[index]
	if !isSFNTFlavor(ld.Type) {
		return parsedSFNT{}, fmt.Errorf("text: unsupported font flavor %s in %s", ld.Type, path)
	}
	hasSTAT := ld.HasTable(tagSTAT)
	hasFvar := loaderHasValidFvar(ld)
	hideMonoBitmap := !ld.HasTable(tagCBDT) && !ld.HasTable(tagSbix) &&
		(ld.HasTable(tagGlyf) || ld.HasTable(tagCFF) || ld.HasTable(tagCFF2))

	var colr *colrTable
	if colrLayers {
		colrRaw, _ := ld.RawTable(tagCOLR)
		cpalRaw, _ := ld.RawTable(tagCPAL)
		colr = parseCOLRv0(colrRaw, cpalRaw)
		if colr == nil {
			return parsedSFNT{}, fmt.Errorf("text: no usable COLRv0 layers in %s", path)
		}
	}

	var (
		morxRaw    []byte
		plan       morxPlan
		needsSplit bool
	)
	if ld.HasTable(tagMorx) {
		if b, err := ld.RawTable(tagMorx); err == nil {
			morxRaw = b
			needsSplit = plan.inspect(morxRaw)
		}
	}

	var res shapingResource
	res.init(ld.Type)
	for _, tag := range ld.Tables() {
		switch tag {
		case tagEBDT, tagEBLC, tagBdat, tagBloc:
			if hideMonoBitmap {
				continue
			}
		case tagSTAT:
			continue
		case tagTrak:
			if !hasSTAT {
				continue
			}
		case tagCOLR:
			if colrLayers {
				continue
			}
		case tagMorx:
			if needsSplit {
				continue
			}
			res.addData(tag, morxRaw)
			continue
		}
		if d, err := ld.RawTable(tag); err == nil && len(d) > 0 {
			res.addData(tag, d)
		}
	}
	if err := res.finalize(); err != nil {
		return parsedSFNT{}, err
	}
	filtered, err := ot.NewLoader(&res)
	if err != nil {
		return parsedSFNT{}, err
	}
	ft, err := font.NewFont(filtered)
	if err != nil {
		return parsedSFNT{}, err
	}
	if needsSplit {
		headRaw := res.cached(tagBhed)
		if len(headRaw) == 0 {
			headRaw = res.cached(tagHead)
		}
		maxpRaw := res.cached(tagMaxp)
		ft.Morx = parseMorxSplit(&plan, morxRaw, headRaw, maxpRaw)
	}
	return parsedSFNT{ft: ft, colr: colr, hasFvar: hasFvar}, nil
}

type sfntDirEntry struct {
	tag    ot.Tag
	offset uint32
	length uint32
}

type sfntDir struct {
	flavor    ot.Tag
	inlineEnt [inlineTableCap]sfntDirEntry
	entries   []sfntDirEntry
}

func isSFNTFlavor(tag ot.Tag) bool {
	return tag == ot.TrueType || tag == ot.OpenType || tag == ot.AppleTrueType || tag == ot.PostScript1
}

// readBytes parses the SFNT table directory directly from an in-memory slice
// without allocating an io.ReaderAt wrapper or header buffers.
func (dir *sfntDir) readBytes(raw []byte, index int, strictIndex bool) error {
	*dir = sfntDir{}
	if len(raw) < 12 {
		return io.ErrUnexpectedEOF
	}
	be := binary.BigEndian
	magic := ot.NewTag(raw[0], raw[1], raw[2], raw[3])
	base := int64(0)
	if magic == tagTTCF {
		nFaces := int(be.Uint32(raw[8:12]))
		if nFaces <= 0 {
			return errors.New("text: empty font collection")
		}
		if index < 0 {
			if strictIndex {
				return errors.New("text: face index out of range")
			}
			index = 0
		}
		if index >= nFaces {
			return errors.New("text: face index out of range")
		}
		offPos := 12 + 4*int64(index)
		if offPos+4 > int64(len(raw)) {
			return io.ErrUnexpectedEOF
		}
		base = int64(be.Uint32(raw[offPos : offPos+4]))
		if base < 0 || base+12 > int64(len(raw)) {
			return io.ErrUnexpectedEOF
		}
		magic = ot.NewTag(raw[base], raw[base+1], raw[base+2], raw[base+3])
	} else {
		if magic == tagWOFF2 {
			return errWOFF2Unsupported
		}
		if magic == tagWOFF || magic == tagDfont {
			return errNonSFNT
		}
		if strictIndex && index != 0 {
			return errors.New("text: face index out of range")
		}
	}
	if !isSFNTFlavor(magic) {
		return fmt.Errorf("text: unsupported font format %v", raw[base:base+4])
	}
	dir.flavor = magic

	nTables := int(be.Uint16(raw[base+4 : base+6]))
	recsStart := base + 12
	recsEnd := recsStart + 16*int64(nTables)
	if recsEnd > int64(len(raw)) {
		return io.ErrUnexpectedEOF
	}
	dir.parseRecords(raw[recsStart:recsEnd], nTables)
	return nil
}

// read reads the SFNT table directory of face index from a plain OpenType file
// or TTC collection using inline stack storage for up to inlineTableCap tables
// and falling back to heap allocation for larger fonts.
func (dir *sfntDir) read(f io.ReaderAt, index int, strictIndex bool) error {
	*dir = sfntDir{}
	var hdr [12]byte
	if err := readAtExact(f, hdr[:], 0); err != nil {
		return err
	}
	be := binary.BigEndian
	magic := ot.NewTag(hdr[0], hdr[1], hdr[2], hdr[3])
	base := int64(0)
	if magic == tagTTCF {
		nFaces := int(be.Uint32(hdr[8:12]))
		if nFaces <= 0 {
			return errors.New("text: empty font collection")
		}
		if index < 0 {
			if strictIndex {
				return errors.New("text: face index out of range")
			}
			index = 0
		}
		if index >= nFaces {
			return errors.New("text: face index out of range")
		}
		var off [4]byte
		if err := readAtExact(f, off[:], 12+4*int64(index)); err != nil {
			return err
		}
		base = int64(be.Uint32(off[:]))
		if err := readAtExact(f, hdr[:], base); err != nil {
			return err
		}
		magic = ot.NewTag(hdr[0], hdr[1], hdr[2], hdr[3])
	} else {
		if magic == tagWOFF2 {
			return errWOFF2Unsupported
		}
		if magic == tagWOFF || magic == tagDfont {
			return errNonSFNT
		}
		if strictIndex && index != 0 {
			return errors.New("text: face index out of range")
		}
	}
	if !isSFNTFlavor(magic) {
		return fmt.Errorf("text: unsupported font format %v", hdr[:4])
	}
	dir.flavor = magic

	nTables := int(be.Uint16(hdr[4:6]))
	var inlineRecs [16 * inlineTableCap]byte
	var recs []byte
	if nTables <= inlineTableCap {
		recs = inlineRecs[:16*nTables]
	} else {
		recs = make([]byte, 16*nTables)
	}
	if err := readAtExact(f, recs, base+12); err != nil {
		return err
	}
	dir.parseRecords(recs, nTables)
	return nil
}

func (dir *sfntDir) parseRecords(recs []byte, nTables int) {
	if nTables <= inlineTableCap {
		dir.entries = dir.inlineEnt[:0]
	} else {
		dir.entries = make([]sfntDirEntry, 0, nTables)
	}
	be := binary.BigEndian
	// Preserve first-entry-wins semantics for duplicate tags (matching ot.Loader).
	// Most OpenType directories are strictly ascending, checked in O(1); unsorted
	// directories fall back to inline linear scan or a map for > inlineTableCap.
	var seen map[ot.Tag]struct{}
	strictlyAscending := true
	for i := range nTables {
		rec := recs[16*i:]
		tag := ot.Tag(be.Uint32(rec[0:4]))
		if len(dir.entries) > 0 {
			if strictlyAscending && tag > dir.entries[len(dir.entries)-1].tag {
				// fast path: strictly increasing, guaranteed unique
			} else {
				strictlyAscending = false
				if seen == nil && nTables > inlineTableCap {
					seen = make(map[ot.Tag]struct{}, nTables)
					for _, prev := range dir.entries {
						seen[prev.tag] = struct{}{}
					}
				}
				if seen != nil {
					if _, dup := seen[tag]; dup {
						continue
					}
				} else {
					dup := false
					for _, prev := range dir.entries {
						if prev.tag == tag {
							dup = true
							break
						}
					}
					if dup {
						continue
					}
				}
			}
		}
		if seen != nil {
			seen[tag] = struct{}{}
		}
		dir.entries = append(dir.entries, sfntDirEntry{
			tag:    tag,
			offset: be.Uint32(rec[8:12]),
			length: be.Uint32(rec[12:16]),
		})
	}
}

type tableRec struct {
	offset, length uint32
}

// readTableDir reads the table directory of face index (collections) or of
// a single font (index < 0 or a plain OpenType file).
func readTableDir(f io.ReaderAt, index int) (map[string]tableRec, error) {
	var dir sfntDir
	if err := dir.read(f, index, false); err != nil {
		return nil, err
	}
	out := make(map[string]tableRec, len(dir.entries))
	for _, e := range dir.entries {
		out[e.tag.String()] = tableRec{offset: e.offset, length: e.length}
	}
	return out, nil
}

type morxSubPlan struct {
	start int
	end   int
	isLig bool
}

type morxChainPlan struct {
	flags       uint32
	featStart   int
	featEnd     int
	nFeatures   uint32
	subStartIdx int
	subCount    int
}

type morxPlan struct {
	version      uint16
	inlineChains [inlineMorxChainCap]morxChainPlan
	chains       []morxChainPlan
	inlineSubs   [inlineMorxSubCap]morxSubPlan
	subs         []morxSubPlan
}

// inspect validates the chain and subtable boundaries of a 'morx' table and
// reports whether pre-parse subtable isolation is needed (i.e. at least one
// Ligature subtable does not end at len(raw), which would cause go-text's
// ParseMorxSubtableLigature to allocate ligature slices all the way to EOF).
// Malformed tables return false so the native go-text parser handles them
// identically.
func (plan *morxPlan) inspect(raw []byte) bool {
	*plan = morxPlan{}
	be := binary.BigEndian
	if len(raw) < 8 {
		return false
	}
	ver := be.Uint16(raw[0:2])
	if ver < 2 {
		return false
	}
	nChains := be.Uint32(raw[4:8])
	if nChains == 0 || uint64(nChains)*16 > uint64(len(raw)-8) {
		return false
	}
	plan.version = ver
	if int(nChains) <= inlineMorxChainCap {
		plan.chains = plan.inlineChains[:0]
	} else {
		plan.chains = make([]morxChainPlan, 0, nChains)
	}
	plan.subs = plan.inlineSubs[:0]

	off := 8
	needsSplit := false
	for ci := range nChains {
		if off+16 > len(raw) {
			return false
		}
		flags := be.Uint32(raw[off : off+4])
		chainLen := be.Uint32(raw[off+4 : off+8])
		nFeatures := be.Uint32(raw[off+8 : off+12])
		nSubtables := be.Uint32(raw[off+12 : off+16])
		if chainLen < 16 || uint64(off)+uint64(chainLen) > uint64(len(raw)) {
			return false
		}
		chainEnd := off + int(chainLen)
		if 16+uint64(nFeatures)*12 > uint64(chainLen) {
			return false
		}
		featStart := off + 16
		featEnd := featStart + int(nFeatures)*12
		p := featEnd
		if uint64(nSubtables)*12 > uint64(chainEnd-p) {
			return false
		}
		subStartIdx := len(plan.subs)
		for range nSubtables {
			if p+12 > chainEnd {
				return false
			}
			length := be.Uint32(raw[p : p+4])
			if length < 12 || uint64(p)+uint64(length) > uint64(chainEnd) {
				return false
			}
			subEnd := p + int(length)
			// The low byte of coverage is the subtable type; 2 is a Ligature subtable,
			// whose ligature list offset (from the state table header after the 12-byte
			// subtable header) sits at byte 24.
			isLig := raw[p+7] == 2
			if isLig {
				if length < 12+28 {
					return false
				}
				ligOff := be.Uint32(raw[p+12+24 : p+12+28])
				if 12+uint64(ligOff) > uint64(length) {
					return false
				}
				if subEnd < len(raw) {
					needsSplit = true
				}
			}
			if len(plan.subs) == inlineMorxSubCap && cap(plan.subs) == inlineMorxSubCap {
				grown := make([]morxSubPlan, inlineMorxSubCap, inlineMorxSubCap*2)
				copy(grown, plan.subs)
				plan.subs = grown
			}
			plan.subs = append(plan.subs, morxSubPlan{start: p, end: subEnd, isLig: isLig})
			p = subEnd
		}
		if ci+1 < nChains && p != chainEnd {
			return false
		}
		plan.chains = append(plan.chains, morxChainPlan{
			flags:       flags,
			featStart:   featStart,
			featEnd:     featEnd,
			nFeatures:   nFeatures,
			subStartIdx: subStartIdx,
			subCount:    int(nSubtables),
		})
		off = p
	}
	return needsSplit
}

// parseMorxSplit parses a 'morx' table in isolated chunks so that every
// Ligature subtable terminates its synthetic morx buffer (len(src) == length).
// Adjacent non-ligature subtables plus a trailing ligature subtable share one
// chunk; a single reusable scratch buffer avoids quadratic over-allocation and
// produces a deeply immutable font.Morx before rasterFaceSpec publication.
func parseMorxSplit(plan *morxPlan, raw, headRaw, maxpRaw []byte) font.Morx {
	if len(maxpRaw) == 0 {
		return nil
	}
	if len(headRaw) == 0 {
		headRaw = minimalHead[:]
	}

	// Compute the peak single-chunk size once so scratch never reallocates.
	maxChunk := 24
	for _, ch := range plan.chains {
		featLen := ch.featEnd - ch.featStart
		subs := plan.subs[ch.subStartIdx : ch.subStartIdx+ch.subCount]
		if len(subs) == 0 {
			if n := 24 + featLen; n > maxChunk {
				maxChunk = n
			}
			continue
		}
		first := true
		for i := 0; i < len(subs); {
			j := i
			for j < len(subs) {
				isLig := subs[j].isLig
				j++
				if isLig {
					break
				}
			}
			n := 24 + (subs[j-1].end - subs[i].start)
			if first {
				n += featLen
				first = false
			}
			if n > maxChunk {
				maxChunk = n
			}
			i = j
		}
	}

	scratch := make([]byte, maxChunk)
	be := binary.BigEndian
	out := make(font.Morx, 0, len(plan.chains))
	// Reuse one shapingResource across chunks: font.Morx copies every value out
	// of the synthetic chunk buffer during font.NewFont, so reusing res/scratch
	// leaves zero references behind once parseMorxSplit returns.
	var res shapingResource

	parseChunk := func(flags, nFeat, nSub uint32, featRaw, subsRaw []byte) (font.MorxChain, bool) {
		total := 24 + len(featRaw) + len(subsRaw)
		chunk := scratch[:total]
		be.PutUint16(chunk[0:2], plan.version)
		be.PutUint16(chunk[2:4], 0)
		be.PutUint32(chunk[4:8], 1) // nChains = 1
		be.PutUint32(chunk[8:12], flags)
		be.PutUint32(chunk[12:16], uint32(16+len(featRaw)+len(subsRaw)))
		be.PutUint32(chunk[16:20], nFeat)
		be.PutUint32(chunk[20:24], nSub)
		copy(chunk[24:], featRaw)
		copy(chunk[24+len(featRaw):], subsRaw)

		res.init(ot.TrueType)
		res.addData(tagCmap, minimalCmap[:])
		res.addData(tagHead, headRaw)
		res.addData(tagMaxp, maxpRaw)
		res.addData(tagMorx, chunk)
		if err := res.finalize(); err != nil {
			return font.MorxChain{}, false
		}
		ld, err := ot.NewLoader(&res)
		if err != nil {
			return font.MorxChain{}, false
		}
		ft, err := font.NewFont(ld)
		if err != nil || len(ft.Morx) != 1 || len(ft.Morx[0].Subtables) != int(nSub) {
			return font.MorxChain{}, false
		}
		return ft.Morx[0], true
	}

	for _, ch := range plan.chains {
		subs := plan.subs[ch.subStartIdx : ch.subStartIdx+ch.subCount]
		if len(subs) == 0 {
			parsed, ok := parseChunk(ch.flags, ch.nFeatures, 0, raw[ch.featStart:ch.featEnd], nil)
			if !ok {
				if len(out) == 0 {
					return nil
				}
				return out
			}
			out = append(out, parsed)
			continue
		}

		built := font.MorxChain{
			Subtables: make([]font.MorxSubtable, 0, len(subs)),
		}
		first := true
		for i := 0; i < len(subs); {
			j := i
			for j < len(subs) {
				isLig := subs[j].isLig
				j++
				if isLig {
					break
				}
			}
			var featRaw []byte
			var nFeat uint32
			if first {
				featRaw = raw[ch.featStart:ch.featEnd]
				nFeat = ch.nFeatures
			}
			parsed, ok := parseChunk(ch.flags, nFeat, uint32(j-i), featRaw, raw[subs[i].start:subs[j-1].end])
			if !ok {
				if len(out) == 0 {
					return nil
				}
				return out
			}
			if first {
				built.DefaultFlags = parsed.DefaultFlags
				built.Features = parsed.Features
				first = false
			}
			built.Subtables = append(built.Subtables, parsed.Subtables...)
			i = j
		}
		out = append(out, built)
	}
	return out
}

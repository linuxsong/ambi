package text

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io"
	iofs "io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomedium"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/vector"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/testexcl"
)

func unpackSFNTTables(t testing.TB, src []byte) map[string][]byte {
	t.Helper()
	lds, err := ot.NewLoaders(ot.NewSlicedResource(src))
	if err != nil || len(lds) == 0 {
		t.Fatalf("unpackSFNTTables: %v", err)
	}
	ld := lds[0]
	tabs := make(map[string][]byte)
	for _, tag := range ld.Tables() {
		raw, err := ld.RawTable(tag)
		if err == nil {
			tabs[tag.String()] = slices.Clone(raw)
		}
	}
	return tabs
}

func buildNameTable(name1, name16, subfam string) []byte {
	return buildNameTableExtra(name1, name16, subfam, "", nil)
}

func buildNameTableExtra(name1, name16, subfam, psName string, extra []struct {
	id  uint16
	str string
}) []byte {
	type rec struct {
		id  uint16
		str string
	}
	var recs []rec
	if name1 != "" {
		recs = append(recs, rec{1, name1})
	}
	if subfam != "" {
		recs = append(recs, rec{2, subfam})
	}
	if psName != "" {
		recs = append(recs, rec{6, psName})
	}
	if name16 != "" {
		recs = append(recs, rec{16, name16})
	}
	if subfam != "" {
		recs = append(recs, rec{17, subfam})
	}
	for _, e := range extra {
		recs = append(recs, rec{e.id, e.str})
	}
	slices.SortFunc(recs, func(a, b rec) int {
		return int(a.id) - int(b.id)
	})
	storageOff := 6 + len(recs)*12
	var strBuf bytes.Buffer
	be := binary.BigEndian
	hdr := make([]byte, storageOff)
	be.PutUint16(hdr[0:], 0)
	be.PutUint16(hdr[2:], uint16(len(recs)))
	be.PutUint16(hdr[4:], uint16(storageOff))
	for i, r := range recs {
		u16 := utf16.Encode([]rune(r.str))
		off := strBuf.Len()
		for _, ch := range u16 {
			_ = binary.Write(&strBuf, be, ch)
		}
		bLen := strBuf.Len() - off
		base := 6 + i*12
		be.PutUint16(hdr[base:], 3)        // Windows
		be.PutUint16(hdr[base+2:], 1)      // Unicode BMP
		be.PutUint16(hdr[base+4:], 0x0409) // en-US
		be.PutUint16(hdr[base+6:], r.id)
		be.PutUint16(hdr[base+8:], uint16(bLen))
		be.PutUint16(hdr[base+10:], uint16(off))
	}
	return slices.Concat(hdr, strBuf.Bytes())
}

// buildFormat4CmapNoSpace constructs a minimal Format 4 cmap mapping only r to gid
// (specifically excluding U+0020 space).
func buildFormat4CmapNoSpace(r rune, gid uint16) []byte {
	be := binary.BigEndian
	const segCount = 2
	subLen := 16 + 4*segCount*2
	out := make([]byte, 12+subLen)
	// cmap header (4 B) + encoding record (8 B)
	be.PutUint16(out[0:], 0)
	be.PutUint16(out[2:], 1)
	be.PutUint16(out[4:], 3)
	be.PutUint16(out[6:], 1)
	be.PutUint32(out[8:], 12)

	// format 4 subtable
	sub := out[12:]
	be.PutUint16(sub[0:], 4)
	be.PutUint16(sub[2:], uint16(subLen))
	be.PutUint16(sub[4:], 0)
	be.PutUint16(sub[6:], segCount*2)
	be.PutUint16(sub[8:], 4)
	be.PutUint16(sub[10:], 1)
	be.PutUint16(sub[12:], 0)

	off := 14
	// endCode
	be.PutUint16(sub[off:], uint16(r))
	be.PutUint16(sub[off+2:], 0xffff)
	off += 4
	// reservedPad
	be.PutUint16(sub[off:], 0)
	off += 2
	// startCode
	be.PutUint16(sub[off:], uint16(r))
	be.PutUint16(sub[off+2:], 0xffff)
	off += 4
	// idDelta
	delta := int32(gid) - int32(r)
	be.PutUint16(sub[off:], uint16(int16(delta)))
	be.PutUint16(sub[off+2:], 1) // maps 0xffff -> 0
	// idRangeOffset = 0, 0
	return out
}

func fixed1616(v float32) uint32 {
	return uint32(int32(math.Round(float64(v) * 65536)))
}

func buildFvarTable(wmin, wdef, wmax, omin, odef, omax float32) []byte {
	type axis struct {
		tag           string
		min, def, max float32
	}
	var axes []axis
	if wmax > wmin {
		axes = append(axes, axis{"wght", wmin, wdef, wmax})
	}
	if omax > omin {
		axes = append(axes, axis{"opsz", omin, odef, omax})
	}
	hdrSize := 16
	axisSize := 20
	out := make([]byte, hdrSize+len(axes)*axisSize)
	be := binary.BigEndian
	be.PutUint16(out[0:], 1) // major
	be.PutUint16(out[2:], 0) // minor
	be.PutUint16(out[4:], uint16(hdrSize))
	be.PutUint16(out[6:], 2) // reserved
	be.PutUint16(out[8:], uint16(len(axes)))
	be.PutUint16(out[10:], uint16(axisSize))
	be.PutUint16(out[12:], 0) // instanceCount
	be.PutUint16(out[14:], uint16(4+len(axes)*4))
	for i, a := range axes {
		b := out[hdrSize+i*axisSize:]
		copy(b[0:4], a.tag)
		be.PutUint32(b[4:], fixed1616(a.min))
		be.PutUint32(b[8:], fixed1616(a.def))
		be.PutUint32(b[12:], fixed1616(a.max))
		be.PutUint16(b[16:], 0)
		be.PutUint16(b[18:], 256)
	}
	return out
}

type fontOverride struct {
	name1      string
	name16     string
	psName     string
	subfam     string
	weight     uint16
	width      uint16
	fsSel      uint16
	macStyle   uint16
	noSpaceFor rune // if > 0, replace cmap to ONLY map this rune (omitting U+0020)
	extraTabs  map[string][]byte
	extraNames []struct {
		id  uint16
		str string
	}
}

func cloneSFNTWithOverrides(t testing.TB, src []byte, o fontOverride) []byte {
	t.Helper()
	tabs := unpackSFNTTables(t, src)
	n1 := o.name1
	if n1 == "" {
		n1 = o.name16
	}
	sub := o.subfam
	if sub == "" {
		sub = "Regular"
	}
	if n1 != "" || o.name16 != "" || o.subfam != "" || o.psName != "" || len(o.extraNames) > 0 {
		tabs["name"] = buildNameTableExtra(n1, o.name16, sub, o.psName, o.extraNames)
	}
	if os2, ok := tabs["OS/2"]; ok && len(os2) >= 64 {
		c := slices.Clone(os2)
		if o.weight > 0 {
			binary.BigEndian.PutUint16(c[4:], o.weight)
		}
		if o.width > 0 {
			binary.BigEndian.PutUint16(c[6:], o.width)
		}
		if o.fsSel != 0xffff {
			binary.BigEndian.PutUint16(c[62:], o.fsSel)
		}
		tabs["OS/2"] = c
	}
	if hd, ok := tabs["head"]; ok && len(hd) >= 46 && o.macStyle != 0xffff {
		c := slices.Clone(hd)
		binary.BigEndian.PutUint16(c[44:], o.macStyle)
		tabs["head"] = c
	}
	if o.noSpaceFor > 0 {
		// Pick a valid non-zero glyph ID (glyph 36 in Go fonts is 'A'/'B' range).
		tabs["cmap"] = buildFormat4CmapNoSpace(o.noSpaceFor, 36)
	}
	for k, v := range o.extraTabs {
		if v == nil {
			delete(tabs, k)
		} else {
			tabs[k] = v
		}
	}
	return buildTestSFNT(tabs)
}

func buildTestWOFF1(t testing.TB, ttf []byte) []byte {
	t.Helper()
	be := binary.BigEndian
	if len(ttf) < 12 {
		t.Fatalf("ttf too short: %d", len(ttf))
	}
	numTabs := int(be.Uint16(ttf[4:6]))
	flavor := be.Uint32(ttf[0:4])
	dirStart := 44
	dataStart := dirStart + numTabs*20
	out := make([]byte, dataStart)
	var dataBuf bytes.Buffer
	for i := range numTabs {
		rec := ttf[12+i*16 : 12+(i+1)*16]
		tag := rec[0:4]
		origOff := int(be.Uint32(rec[8:12]))
		origLen := int(be.Uint32(rec[12:16]))
		origSum := be.Uint32(rec[4:8])
		raw := ttf[origOff : origOff+origLen]

		var zbuf bytes.Buffer
		zw := zlib.NewWriter(&zbuf)
		_, _ = zw.Write(raw)
		_ = zw.Close()
		payload := zbuf.Bytes()
		if len(payload) >= len(raw) {
			payload = raw
		}

		for dataBuf.Len()%4 != 0 {
			dataBuf.WriteByte(0)
		}
		woffOff := dataStart + dataBuf.Len()
		dataBuf.Write(payload)

		wrec := out[dirStart+i*20 : dirStart+(i+1)*20]
		copy(wrec[0:4], tag)
		be.PutUint32(wrec[4:8], uint32(woffOff))
		be.PutUint32(wrec[8:12], uint32(len(payload)))
		be.PutUint32(wrec[12:16], uint32(origLen))
		be.PutUint32(wrec[16:20], origSum)
	}
	for dataBuf.Len()%4 != 0 {
		dataBuf.WriteByte(0)
	}
	out = slices.Concat(out, dataBuf.Bytes())
	copy(out[0:4], "wOFF")
	be.PutUint32(out[4:8], flavor)
	be.PutUint32(out[8:12], uint32(len(out)))
	be.PutUint16(out[12:14], uint16(numTabs))
	be.PutUint16(out[14:16], 0)
	be.PutUint32(out[16:20], uint32(len(ttf)))
	be.PutUint16(out[20:22], 1)
	be.PutUint16(out[22:24], 0)
	return out
}

func buildFakeWOFF2() []byte {
	b := make([]byte, 48)
	copy(b[0:4], "wOF2")
	binary.BigEndian.PutUint32(b[4:8], 0x00010000)
	binary.BigEndian.PutUint32(b[8:12], uint32(len(b)))
	return b
}

func testBoldRenderInkBounds(m *image.Alpha, ox, oy int) (minX, minY, maxX, maxY int, nonZero bool, total uint64) {
	b := m.Bounds()
	minX, minY = math.MaxInt, math.MaxInt
	maxX, maxY = math.MinInt, math.MinInt
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			a := m.AlphaAt(x, y).A
			if a > 0 {
				nonZero = true
				total += uint64(a)
				gx, gy := ox+x, oy+y
				minX = min(minX, gx)
				minY = min(minY, gy)
				maxX = max(maxX, gx)
				maxY = max(maxY, gy)
			}
		}
	}
	return minX, minY, maxX, maxY, nonZero, total
}

// trackingFS wraps an underlying fstest.MapFS to count ReaderAt bytes read
// while confirming metadata+cmap registration avoids full-file ReadAll.
type trackingFS struct {
	inner fstest.MapFS
	bytes *int
}

type trackingFile struct {
	iofs.File
	ra    io.ReaderAt
	sk    io.Seeker
	bytes *int
}

func (f *trackingFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	*f.bytes += n
	return n, err
}

func (f *trackingFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.ra.ReadAt(p, off)
	*f.bytes += n
	return n, err
}

func (f *trackingFile) Seek(off int64, whence int) (int64, error) {
	return f.sk.Seek(off, whence)
}

func (t trackingFS) Open(name string) (iofs.File, error) {
	f, err := t.inner.Open(name)
	if err != nil {
		return nil, err
	}
	if ra, ok := f.(io.ReaderAt); ok {
		if sk, ok := f.(io.Seeker); ok {
			return &trackingFile{File: f, ra: ra, sk: sk, bytes: t.bytes}, nil
		}
	}
	return f, nil
}

func (t trackingFS) Stat(name string) (iofs.FileInfo, error) {
	return t.inner.Stat(name)
}

func (t trackingFS) Glob(pattern string) ([]string, error) {
	return iofs.Glob(t.inner, pattern)
}

type streamingOnlyFile struct {
	data []byte
	off  int
	name string
	size int64
}

func (s *streamingOnlyFile) Read(p []byte) (int, error) {
	if s.off >= len(s.data) {
		return 0, io.EOF
	}
	n := copy(p, s.data[s.off:])
	s.off += n
	return n, nil
}
func (s *streamingOnlyFile) Close() error { return nil }
func (s *streamingOnlyFile) Stat() (iofs.FileInfo, error) {
	return fstest.MapFS{s.name: &fstest.MapFile{Data: s.data}}.Stat(s.name)
}

type streamingOnlyFS struct {
	files map[string][]byte
}

func (s streamingOnlyFS) Open(name string) (iofs.File, error) {
	d, ok := s.files[name]
	if !ok {
		return nil, iofs.ErrNotExist
	}
	return &streamingOnlyFile{data: d, name: name, size: int64(len(d))}, nil
}

func (s streamingOnlyFS) Stat(name string) (iofs.FileInfo, error) {
	d, ok := s.files[name]
	if !ok {
		return nil, iofs.ErrNotExist
	}
	return fstest.MapFS{name: &fstest.MapFile{Data: d}}.Stat(name)
}

func (s streamingOnlyFS) Glob(pattern string) ([]string, error) {
	m := fstest.MapFS{}
	for k, v := range s.files {
		m[k] = &fstest.MapFile{Data: v}
	}
	return iofs.Glob(m, pattern)
}

func TestFamilyChainOrder(t *testing.T) {
	fs := newGoFS(t)
	arabicData, err := os.ReadFile(filepath.Join("testdata", "NotoSansArabic-subset.ttf"))
	if err != nil {
		t.Fatal(err)
	}
	arabFams, err := fs.RegisterFont(arabicData)
	if err != nil {
		t.Fatalf("RegisterFont arabic: %v", err)
	}
	if len(arabFams) == 0 {
		t.Fatal("expected arabic family name")
	}
	brandData := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16: "BrandSans",
		weight: 400,
		fsSel:  0x0040,
	})
	if _, err := fs.RegisterFont(brandData); err != nil {
		t.Fatalf("RegisterFont BrandSans: %v", err)
	}

	fs.mu.Lock()
	chNoGen := fs.chainFor(WeightRegular, FormatFamilies("BrandSans"), false, "")
	chWithGen := fs.chainFor(WeightRegular, FormatFamilies(arabFams[0], FontMonospace), false, "")
	fs.mu.Unlock()

	if chNoGen.faces[0].family != "BrandSans" {
		t.Fatalf("first face = %q, want BrandSans", chNoGen.faces[0].family)
	}
	if got := chNoGen.faces[len(chNoGen.faces)-1]; got != fs.goSans[0] {
		t.Fatalf("without generic family: last face = %+v, want goSans", got)
	}
	if chWithGen.faces[0].family != arabFams[0] {
		t.Fatalf("first face = %q, want %q", chWithGen.faces[0].family, arabFams[0])
	}
	if got := chWithGen.faces[len(chWithGen.faces)-1]; got != fs.goMono[0] {
		t.Fatalf("with monospace generic family: last face = %+v, want goMono", got)
	}

	// Arabic subset covers Arabic while falling back to Go sans-serif for Latin.
	hebrewData, err := os.ReadFile(filepath.Join("testdata", "NotoSansHebrew-subset.ttf"))
	if err != nil {
		t.Fatal(err)
	}
	hebFams, err := fs.RegisterFont(hebrewData)
	if err != nil {
		t.Fatalf("RegisterFont hebrew: %v", err)
	}
	p := fs.Layout("שלום Hello", Style{Size: 16, Family: FormatFamilies(hebFams[0])}, LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) < 6 {
		t.Fatalf("unexpected layout lines: %+v", p.Lines)
	}
	usedHeb := false
	usedGo := false
	fs.mu.Lock()
	for _, g := range p.Lines[0].Glyphs {
		rec := fs.faces[g.Face-1]
		if rec.family == hebFams[0] {
			usedHeb = true
		} else if rec.family == "Go" {
			usedGo = true
		}
	}
	fs.mu.Unlock()
	if !usedHeb || !usedGo {
		t.Fatalf("expected Hebrew app face + Go sans fallback, usedHeb=%v usedGo=%v", usedHeb, usedGo)
	}
}

func TestRegisterFontNameControlCharacters(t *testing.T) {
	fs := newGoFS(t)
	// go-text keeps a trailing NUL in a name record; TrimSpace does not drop it.
	font := cloneSFNTWithOverrides(t, gobold.TTF, fontOverride{name1: "Ctl\tFace\x00", name16: "Ctl\tFace\x00", weight: 400})
	fams, err := fs.RegisterFont(font)
	if err != nil {
		t.Fatal(err)
	}
	if len(fams) != 1 || fams[0] != "Ctl Face" {
		t.Fatalf("RegisterFont returned %q, want [\"Ctl Face\"]", fams)
	}
	fs.mu.Lock()
	n := len(fs.appFamilies["ctl face"])
	fs.mu.Unlock()
	if n == 0 {
		t.Fatal("registered face is not indexed under the normalized key")
	}
	if got := FormatFamilies(fams[0]); got != "ctl face" {
		t.Fatalf("FormatFamilies(%q) = %q", fams[0], got)
	}
	for _, q := range []string{fams[0], "Ctl\tFace\x00"} {
		ch := fs.chainFor(WeightRegular, FormatFamilies(q), false, "")
		if ch.primary == nil || ch.primary.family != "Ctl Face" {
			t.Fatalf("query %q resolved primary %+v, want the registered face", q, ch.primary)
		}
	}
}

func TestGenericFamilyMapping(t *testing.T) {
	if got := FormatFamilies(" Inter ", "", "Monospace"); got != "inter\nmonospace" {
		t.Fatalf("FormatFamilies got %q", got)
	}
	if got := FormatFamilies("  ", "Helvetica", FontSerif); got != "helvetica\nserif" {
		t.Fatalf("FormatFamilies got %q", got)
	}
	// Each argument is exactly one family name: commas and quotes are part of it.
	if got := FormatFamilies("Acme, Inc.", ` 'Gill Sans' `); got != "acme, inc.\n'gill sans'" {
		t.Fatalf("FormatFamilies kept names apart wrongly: %q", got)
	}
	if got := FormatFamilies("Two\nLines", "Tab\tName", "Nul\x00"); got != "two lines\ntab name\nnul" {
		t.Fatalf("FormatFamilies control characters: %q", got)
	}
	if got := canonFamily(` "Inter" , MONOSPACE ` + "\n Serif"); got != `"inter" , monospace`+"\nserif" {
		t.Fatalf("canonFamily got %q", got)
	}
	for _, s := range []string{"Foo", " foo", "foo ", "a\n\nb", "bar\v", "inter\nMono"} {
		c := canonFamily(s)
		if isCanonicalFamilies(s) {
			t.Errorf("isCanonicalFamilies(%q) = true, want false", s)
		}
		if canonFamily(strings.ToLower(s)) != c || canonFamily(c) != c {
			t.Errorf("canonFamily not idempotent for %q: got %q", s, c)
		}
	}
	for _, s := range []string{"acme, inc.", "'foo'\nsans-serif"} {
		if !isCanonicalFamilies(s) || canonFamily(s) != s {
			t.Errorf("canonical list %q was rewritten to %q", s, canonFamily(s))
		}
	}
	if allocs := testing.AllocsPerRun(100, func() {
		if canonFamily("inter\nsans-serif") != "inter\nsans-serif" {
			t.Fatal("mismatch")
		}
	}); allocs != 0 {
		t.Fatalf("canonFamily allocated %v times on already-canonical input", allocs)
	}

	// Registering a font literally named "serif" or "sans-serif" must not hijack
	// generic families and must be omitted from the returned families slice.
	fs := newGoFS(t)
	g0 := fs.Generation()
	hijack := cloneSFNTWithOverrides(t, gobold.TTF, fontOverride{name16: "Serif", weight: 400})
	fams, err := fs.RegisterFont(hijack)
	if err != nil {
		t.Fatal(err)
	}
	if len(fams) != 0 || fs.Generation() != g0 {
		t.Fatalf("reserved generic family should be skipped: fams=%v gen=%d (want %d)", fams, fs.Generation(), g0)
	}
	fs.mu.Lock()
	if len(fs.appFamilies[FontSerif]) != 0 {
		fs.mu.Unlock()
		t.Fatal("app font with reserved generic name entered appFamilies")
	}
	chSerif := fs.chainFor(WeightRegular, "SERIF", false, "")
	chSysUI := fs.chainFor(WeightRegular, FontSystemUI, false, "")
	chSans := fs.chainFor(WeightRegular, FontSansSerif, false, "")
	chMono := fs.chainFor(WeightRegular, "", false, "")
	fs.mu.Unlock()
	if chSerif.primary != fs.goSans[0] {
		t.Fatalf("generic serif primary = %+v, want goSans", chSerif.primary)
	}
	if chSysUI.primary != chSans.primary {
		t.Fatalf("system-ui primary %+v != sans-serif primary %+v", chSysUI.primary, chSans.primary)
	}
	if eff := effectiveFamily(Style{Mono: true}); eff != FontMonospace {
		t.Fatalf("effectiveFamily(Mono: true) = %q, want %q", eff, FontMonospace)
	}
	if chMono.primary == nil {
		t.Fatal("default primary missing")
	}
}

func TestFamilyPrimaryMetrics(t *testing.T) {
	fs := newGoFS(t)
	// First font maps only '★' and omits U+0020 space.
	noSpaceFont := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16:     "NoSpaceDingbat",
		weight:     400,
		noSpaceFor: '★',
	})
	if _, err := fs.RegisterFont(noSpaceFont); err != nil {
		t.Fatalf("RegisterFont NoSpaceDingbat: %v", err)
	}

	bigSpaceFont := cloneSFNTWithOverrides(t, gomedium.TTF, fontOverride{
		name16: "CustomBody",
		weight: 400,
	})
	// Scale CustomBody upem/ascent artificially? Check goRegular vs goMedium distinct asc/metrics,
	// or inflate hhea/OS/2 directly to assert primary switches strut deterministically.
	tabs := unpackSFNTTables(t, bigSpaceFont)
	hhea := slices.Clone(tabs["hhea"])
	binary.BigEndian.PutUint16(hhea[4:], uint16(2600)) // bigger ascent than Go Regular (1935)
	tabs["hhea"] = hhea
	customTall := buildTestSFNT(tabs)
	customTall = cloneSFNTWithOverrides(t, customTall, fontOverride{name16: "TallPrimary", weight: 400})
	if _, err := fs.RegisterFont(customTall); err != nil {
		t.Fatalf("RegisterFont TallPrimary: %v", err)
	}

	mGo := fs.Metrics(Style{Size: 16, Family: FontSansSerif})
	mTall := fs.Metrics(Style{Size: 16, Family: FormatFamilies("NoSpaceDingbat", "TallPrimary", FontSansSerif)})
	if mTall.Ascent <= mGo.Ascent {
		t.Fatalf("primary skipped TallPrimary? mTall=%+v, mGo=%+v", mTall, mGo)
	}
	// Verify '★' still shapes with NoSpaceDingbat while 'A' uses TallPrimary.
	p := fs.Layout("★A", Style{Size: 16, Family: FormatFamilies("NoSpaceDingbat", "TallPrimary")}, LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 2 {
		t.Fatalf("unexpected glyphs: %+v", p.Lines)
	}
	fs.mu.Lock()
	g0Fam := fs.faces[p.Lines[0].Glyphs[0].Face-1].family
	g1Fam := fs.faces[p.Lines[0].Glyphs[1].Face-1].family
	fs.mu.Unlock()
	if g0Fam != "NoSpaceDingbat" || g1Fam != "TallPrimary" {
		t.Fatalf("faces used = (%q, %q), want (NoSpaceDingbat, TallPrimary)", g0Fam, g1Fam)
	}

	// Test Run.Family inherits style's family when empty, and switches when specified.
	pr := fs.LayoutRuns("AB", []Run{
		{End: 1, Family: FontMonospace},
		{End: 2},
	}, Style{Size: 16, Family: FormatFamilies("TallPrimary")}, LayoutOptions{})
	fs.mu.Lock()
	r0Fam := fs.faces[pr.Lines[0].Glyphs[0].Face-1].family
	r1Fam := fs.faces[pr.Lines[0].Glyphs[1].Face-1].family
	fs.mu.Unlock()
	if r0Fam != "Go Mono" || r1Fam != "TallPrimary" {
		t.Fatalf("Run.Family faces = (%q, %q), want (Go Mono, TallPrimary)", r0Fam, r1Fam)
	}
}

func TestFamilyListSkipsUnknown(t *testing.T) {
	fs := newGoFS(t)
	known := cloneSFNTWithOverrides(t, gomedium.TTF, fontOverride{name16: "KnownSecondary", weight: 400})
	if _, err := fs.RegisterFont(known); err != nil {
		t.Fatal(err)
	}
	p := fs.Layout("abc", Style{Size: 16, Family: FormatFamilies("TotallyMissingFont", "AnotherMissing", "KnownSecondary")}, LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 3 {
		t.Fatalf("unexpected layout: %+v", p.Lines)
	}
	fs.mu.Lock()
	fam := fs.faces[p.Lines[0].Glyphs[0].Face-1].family
	fs.mu.Unlock()
	if fam != "KnownSecondary" {
		t.Fatalf("got family %q, want KnownSecondary", fam)
	}

	// All unknown and no generic family falls back cleanly to sans-serif / Go Regular.
	p2 := fs.Layout("abc", Style{Size: 16, Family: FormatFamilies("NoSuchA", "NoSuchB")}, LayoutOptions{})
	fs.mu.Lock()
	fam2 := fs.faces[p2.Lines[0].Glyphs[0].Face-1].family
	fs.mu.Unlock()
	if fam2 != "Go" {
		t.Fatalf("got family %q, want Go", fam2)
	}
}

func TestRegisterFontBytes(t *testing.T) {
	fs := newGoFS(t)
	g0 := fs.Generation()
	// Prefers name ID 16 ("PreferredFamily") over name ID 1 ("LegacyFamily").
	fontBytes := cloneSFNTWithOverrides(t, gomedium.TTF, fontOverride{
		name1:  "LegacyFamily",
		name16: "PreferredFamily",
		weight: 400,
	})
	fams, err := fs.RegisterFont(fontBytes)
	if err != nil {
		t.Fatalf("RegisterFont: %v", err)
	}
	if !slices.Equal(fams, []string{"PreferredFamily"}) {
		t.Fatalf("families = %v, want [PreferredFamily]", fams)
	}
	g1 := fs.Generation()
	if g1 != g0+1 {
		t.Fatalf("generation = %d, want %d", g1, g0+1)
	}

	// Idempotent with identical slice pointer AND distinct slice copy.
	fams2, err := fs.RegisterFont(fontBytes)
	if err != nil || !slices.Equal(fams2, fams) || fs.Generation() != g1 {
		t.Fatalf("same-slice dedup failed: fams=%v err=%v gen=%d", fams2, err, fs.Generation())
	}
	cloned := slices.Clone(fontBytes)
	fams3, err := fs.RegisterFont(cloned)
	if err != nil || !slices.Equal(fams3, fams) || fs.Generation() != g1 {
		t.Fatalf("equal-bytes dedup failed: fams=%v err=%v gen=%d", fams3, err, fs.Generation())
	}

	// Empty data / corrupt bytes error cleanly.
	if _, err := fs.RegisterFont(nil); err == nil {
		t.Error("expected error on nil data")
	}
	if _, err := fs.RegisterFont([]byte("not a font")); err == nil {
		t.Error("expected error on garbage data")
	}
}

func TestRegisterFontCollection(t *testing.T) {
	fs := newGoFS(t)
	f1 := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "CollOne", weight: 400})
	f2 := cloneSFNTWithOverrides(t, gomedium.TTF, fontOverride{name16: "CollTwo", weight: 700})
	ttc := buildTestTTC(t, f1, f2)

	fams, err := fs.RegisterFont(ttc)
	if err != nil {
		t.Fatalf("RegisterFont TTC: %v", err)
	}
	if !slices.Equal(fams, []string{"CollOne", "CollTwo"}) {
		t.Fatalf("TTC families = %v, want [CollOne CollTwo]", fams)
	}
	p1 := fs.Layout("A", Style{Size: 16, Family: "collone"}, LayoutOptions{})
	p2 := fs.Layout("A", Style{Size: 16, Family: "colltwo", Weight: WeightBold}, LayoutOptions{})
	if p1.Lines[0].Glyphs[0].Face == p2.Lines[0].Glyphs[0].Face {
		t.Fatal("expected distinct faces from TTC")
	}
}

func TestRegisterFontShadowsSystem(t *testing.T) {
	fs := newGoFS(t)
	sysCalls := 0
	// Simulate an installed system family "HybridFam" having Regular (400).
	sysReg := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "HybridFam", weight: 400})
	sysPath := filepath.Join(t.TempDir(), "hybridsys.ttf")
	if err := os.WriteFile(sysPath, sysReg, 0o644); err != nil {
		t.Fatal(err)
	}
	fs.system = true
	fs.lookupSysFamily = func(fam string) ([]sysFontCandidate, bool) {
		sysCalls++
		if strings.EqualFold(fam, "HybridFam") {
			return []sysFontCandidate{{path: sysPath, index: 0, family: "HybridFam"}}, true
		}
		return nil, true
	}

	// Before registering app font: Regular resolves from system candidate.
	pSys := fs.Layout("Ag", Style{Size: 16, Family: "HybridFam", Weight: WeightRegular}, LayoutOptions{})
	fs.mu.Lock()
	fSys := fs.faces[pSys.Lines[0].Glyphs[0].Face-1]
	fs.mu.Unlock()
	if fSys.path != sysPath || sysCalls != 1 {
		t.Fatalf("before shadow: path=%q sysCalls=%d", fSys.path, sysCalls)
	}

	// Register app font for the SAME family containing ONLY Bold (700) -> shadows entire system family!
	appBold := cloneSFNTWithOverrides(t, gobold.TTF, fontOverride{name16: "HybridFam", weight: 700})
	if _, err := fs.RegisterFont(appBold); err != nil {
		t.Fatal(err)
	}
	pApp := fs.Layout("Ag", Style{Size: 16, Family: "HybridFam", Weight: WeightRegular}, LayoutOptions{})
	fs.mu.Lock()
	fApp := fs.faces[pApp.Lines[0].Glyphs[0].Face-1]
	fs.mu.Unlock()
	if fApp.weight != 700 || fApp.path == sysPath {
		t.Fatalf("expected app family to shadow whole system family, got face weight=%d path=%q", fApp.weight, fApp.path)
	}
}

func TestRegisterFontReplace(t *testing.T) {
	fs := newGoFS(t)
	v1 := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "Replaceable", weight: 400})
	v2 := cloneSFNTWithOverrides(t, gomedium.TTF, fontOverride{name16: "Replaceable", weight: 400})
	bFace := cloneSFNTWithOverrides(t, gobold.TTF, fontOverride{name16: "Replaceable", weight: 700})

	if _, err := fs.RegisterFont(v1); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.RegisterFont(bFace); err != nil {
		t.Fatal(err)
	}
	p1 := fs.Layout("Test", Style{Size: 20, Family: "Replaceable"}, LayoutOptions{})
	face1 := p1.Lines[0].Glyphs[0].Face

	if _, err := fs.RegisterFont(v2); err != nil {
		t.Fatal(err)
	}
	p2 := fs.Layout("Test", Style{Size: 20, Family: "Replaceable"}, LayoutOptions{})
	face2 := p2.Lines[0].Glyphs[0].Face
	if face1 == face2 {
		t.Fatal("second registration with same family/weight/style/width did not replace first")
	}
	// Bold (700) in same family must still remain available alongside the replaced 400.
	pB := fs.Layout("Test", Style{Size: 20, Family: "Replaceable", Weight: WeightBold}, LayoutOptions{})
	fs.mu.Lock()
	wB := fs.faces[pB.Lines[0].Glyphs[0].Face-1].weight
	fs.mu.Unlock()
	if wB != 700 {
		t.Fatalf("bold sibling weight = %d, want 700", wB)
	}
	// Old face spec remains usable in lock-free GlyphRasterizer.
	rast := fs.NewGlyphRasterizer()
	if m, _, _, ok := rast.RasterizeGlyph(scene.GlyphKey{Face: face1, Glyph: p1.Lines[0].Glyphs[0].ID, Size: 20}); !ok || m == nil {
		t.Fatal("old raster spec ceased to work after replacement")
	}

	// Switching A -> B -> A must restore v1 instead of silently ignoring identical bytes!
	gBeforeRestore := fs.Generation()
	if _, err := fs.RegisterFont(v1); err != nil {
		t.Fatal(err)
	}
	if fs.Generation() != gBeforeRestore+1 {
		t.Fatalf("A->B->A restore did not bump generation: got %d, want %d", fs.Generation(), gBeforeRestore+1)
	}
	p3 := fs.Layout("Test", Style{Size: 20, Family: "Replaceable"}, LayoutOptions{})
	if p3.Lines[0].Glyphs[0].Face != face1 {
		t.Fatalf("A->B->A restore face = %d, want %d", p3.Lines[0].Glyphs[0].Face, face1)
	}
	// Repeating A immediately while active remains an idempotent no-op.
	gAfterRestore := fs.Generation()
	if _, err := fs.RegisterFont(v1); err != nil || fs.Generation() != gAfterRestore {
		t.Fatalf("active repeat mutated generation: err=%v gen=%d", err, fs.Generation())
	}
}

func TestRegisterFontFS(t *testing.T) {
	fs := newGoFS(t)
	f1 := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "FSOne", weight: 400})
	f2 := cloneSFNTWithOverrides(t, gomedium.TTF, fontOverride{name16: "FSTwo", weight: 500})

	// 1. ReaderAt partial-read check + directory skipping.
	readCount := 0
	tfs := trackingFS{
		inner: fstest.MapFS{
			"fonts":           &fstest.MapFile{Mode: iofs.ModeDir},
			"fonts/one.ttf":   &fstest.MapFile{Data: f1},
			"fonts/two.ttf":   &fstest.MapFile{Data: f2},
			"fonts/bad.woff2": &fstest.MapFile{Data: buildFakeWOFF2()},
		},
		bytes: &readCount,
	}
	fams, err := fs.RegisterFontFS(tfs, "fonts", "fonts/*.ttf", "fonts/*.woff2", "fonts/one.ttf")
	if err == nil || !errors.Is(err, errWOFF2Unsupported) {
		t.Fatalf("expected joined WOFF2 error on partial failure, got %v", err)
	}
	if !slices.Equal(fams, []string{"FSOne", "FSTwo"}) {
		t.Fatalf("partial success families = %v, want [FSOne FSTwo]", fams)
	}
	totalFontBytes := len(f1) + len(f2)
	if readCount >= totalFontBytes/2 {
		t.Fatalf("expected ReaderAt registration to read well below half (%d bytes read vs total %d)", readCount, totalFontBytes)
	}
	// Layout must load on demand via fs.FS without error.
	p := fs.Layout("Hi", Style{Size: 16, Family: "fstwo"}, LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 2 {
		t.Fatalf("unexpected layout from FS font: %+v", p.Lines)
	}

	// Re-registering the same ReaderAt FS file while active is idempotent.
	gDedup := fs.Generation()
	facesBeforeDedup := len(fs.faces)
	if famsDup, err := fs.RegisterFontFS(tfs, "fonts/one.ttf"); err != nil || !slices.Equal(famsDup, []string{"FSOne"}) || fs.Generation() != gDedup || len(fs.faces) != facesBeforeDedup {
		t.Fatalf("ReaderAt FS dedup failed: fams=%v err=%v gen=%d/%d faces=%d/%d",
			famsDup, err, fs.Generation(), gDedup, len(fs.faces), facesBeforeDedup)
	}
	// Replacing FSOne via RegisterFont and re-calling RegisterFontFS reactivates FSOne.
	overrideFSOne := cloneSFNTWithOverrides(t, gobold.TTF, fontOverride{name16: "FSOne", weight: 400})
	if _, err := fs.RegisterFont(overrideFSOne); err != nil {
		t.Fatal(err)
	}
	gReactivate := fs.Generation()
	if _, err := fs.RegisterFontFS(tfs, "fonts/one.ttf"); err != nil || fs.Generation() != gReactivate+1 {
		t.Fatalf("ReaderAt FS reactivation failed: err=%v gen=%d", err, fs.Generation())
	}

	// 2. Non-ReaderAt streaming FS fallback branch.
	streamFam := cloneSFNTWithOverrides(t, gobold.TTF, fontOverride{name16: "StreamOnlyFam", weight: 700})
	sfs := streamingOnlyFS{files: map[string][]byte{"s.ttf": streamFam}}
	famsStream, err := fs.RegisterFontFS(sfs, "*.ttf")
	if err != nil || !slices.Equal(famsStream, []string{"StreamOnlyFam"}) {
		t.Fatalf("streaming FS: fams=%v err=%v", famsStream, err)
	}

	// 2b. Exercise FS on-demand CoreText path when System is enabled (macOS).
	if runtime.GOOS == "darwin" {
		fsCT, err := NewFontSystem(Options{System: true})
		if err != nil {
			t.Fatal(err)
		}
		defer fsCT.Close()
		if _, err := fsCT.RegisterFontFS(tfs, "fonts/*.ttf"); err != nil {
			t.Fatalf("CT RegisterFontFS: %v", err)
		}
		pCT := fsCT.Layout("Hi", Style{Size: 16, Family: "fsone"}, LayoutOptions{})
		if len(pCT.Lines) != 1 || len(pCT.Lines[0].Glyphs) != 2 {
			t.Fatalf("CT FS layout failed: %+v", pCT.Lines)
		}
	}

	// 3. No files matched returns error.
	if _, err := fs.RegisterFontFS(tfs, "*.none"); err == nil {
		t.Fatal("expected error when no files match patterns")
	}
	if _, err := fs.RegisterFontFS(nil, "*.ttf"); err == nil {
		t.Fatal("expected error on nil FS")
	}
	if _, err := fs.RegisterFontFS(tfs); err == nil {
		t.Fatal("expected error on empty patterns")
	}
}

func TestCoverageFromBytes(t *testing.T) {
	fs := newGoFS(t)
	arabicData, err := os.ReadFile(filepath.Join("testdata", "NotoSansArabic-subset.ttf"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.RegisterFont(arabicData); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.RegisterFontFS(fstest.MapFS{"one.ttf": &fstest.MapFile{Data: goregular.TTF}}, "one.ttf"); err != nil {
		t.Fatal(err)
	}
	anon := fs.register(&faceRec{family: "AnonMem", weight: WeightRegular, data: goregular.TTF})

	fs.mu.Lock()
	defer fs.mu.Unlock()
	arab := fs.appFamilies["noto sans arabic"][0]
	if arab.loaded {
		t.Fatal("registered font was eagerly full-loaded on RegisterFont")
	}
	// Check uncovered Latin rune -> must use cmap without loading!
	if fs.mapsRune(arab, 'Q') {
		t.Fatal("arabic subset unexpectedly mapped 'Q'")
	}
	if arab.loaded {
		t.Fatal("mapsRune loaded memory font for uncovered rune")
	}
	// Check anonymous in-memory face (path == "") reads cmap without loading.
	if !fs.mapsRune(anon, 'A') || fs.mapsRune(anon, '世') {
		t.Fatal("anonymous memory face cmap check failed")
	}
	if anon.loaded {
		t.Fatal("mapsRune loaded anonymous memory face on coverage check")
	}
	// Registered files provide their cmap before any face is loaded.
	fsRec := fs.appFamilies["go"][0]
	if !fs.mapsRune(fsRec, 'A') || fs.mapsRune(fsRec, '世') {
		t.Fatal("fs.FS cmap coverage check failed")
	}
	if fsRec.loaded {
		t.Fatal("mapsRune eagerly loaded fs.FS font")
	}
}

func TestWOFF1AndWOFF2Rejection(t *testing.T) {
	fs := newGoFS(t)
	woffSrc := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "WoffOneFamily", weight: 400})
	woff1 := buildTestWOFF1(t, woffSrc)

	// 1. Register via RegisterFont(bytes) and shape + rasterize.
	fams, err := fs.RegisterFont(woff1)
	if err != nil {
		t.Fatalf("RegisterFont WOFF 1.0: %v", err)
	}
	if !slices.Equal(fams, []string{"WoffOneFamily"}) {
		t.Fatalf("families = %v", fams)
	}
	p := fs.Layout("WOFF", Style{Size: 20, Family: "woffonefamily"}, LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 4 {
		t.Fatalf("WOFF1 layout lines: %+v", p.Lines)
	}
	for _, g := range p.Lines[0].Glyphs {
		if m, _, _, ok := fs.RasterizeGlyph(sceneKey(g, 20)); !ok || m == nil {
			t.Fatalf("WOFF1 glyph %d failed to rasterize", g.ID)
		}
	}

	// 2. Register via RegisterFontFS(ReaderAt) for WOFF 1.0.
	woffFSSrc := cloneSFNTWithOverrides(t, gomedium.TTF, fontOverride{name16: "WoffFSFam", weight: 500})
	woff1FS := buildTestWOFF1(t, woffFSSrc)
	mfs := fstest.MapFS{"f.woff": &fstest.MapFile{Data: woff1FS}}
	famsFS, err := fs.RegisterFontFS(mfs, "*.woff")
	if err != nil || !slices.Equal(famsFS, []string{"WoffFSFam"}) {
		t.Fatalf("RegisterFontFS WOFF1: fams=%v err=%v", famsFS, err)
	}

	// 3. Explicit rejection of WOFF2 from bytes, RegisterFontFS, parseNonSFNT, and readCmapFromResource.
	fakeWOFF2 := buildFakeWOFF2()
	if _, err := fs.RegisterFont(fakeWOFF2); !errors.Is(err, errWOFF2Unsupported) {
		t.Fatalf("RegisterFont WOFF2 err = %v, want errWOFF2Unsupported", err)
	}
	if _, err := readCmapFromResource(ot.NewSlicedResource(fakeWOFF2), 0); !errors.Is(err, errWOFF2Unsupported) {
		t.Fatalf("readCmapFromResource WOFF2 err = %v, want errWOFF2Unsupported", err)
	}
	var dir sfntDir
	if err := dir.readBytes(fakeWOFF2, 0, true); !errors.Is(err, errWOFF2Unsupported) {
		t.Fatalf("sfntDir.readBytes WOFF2 err = %v, want errWOFF2Unsupported", err)
	}
	if err := dir.read(bytes.NewReader(fakeWOFF2), 0, true); !errors.Is(err, errWOFF2Unsupported) {
		t.Fatalf("sfntDir.read WOFF2 err = %v, want errWOFF2Unsupported", err)
	}
	if _, err := fs.RegisterFontFS(fstest.MapFS{"b.woff2": &fstest.MapFile{Data: fakeWOFF2}}, "*.woff2"); !errors.Is(err, errWOFF2Unsupported) {
		t.Fatalf("RegisterFontFS WOFF2 err = %v, want errWOFF2Unsupported", err)
	}
}

func TestVariableFontNoGvarExplosion(t *testing.T) {
	// Include a corrupted/huge synthetic 'gvar' table. Registration and system
	// directory indexing only inspect 'fvar' and must never parse 'gvar'.
	poisonGvar := bytes.Repeat([]byte{0xDE, 0xAD, 0xBE, 0xEF}, 64*1024) // 256 KB
	varData := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16:    "VarAxisTest",
		weight:    400,
		extraTabs: map[string][]byte{"fvar": buildFvarTable(100, 400, 900, 12, 17, 72), "gvar": poisonGvar},
	})
	fs := newGoFS(t)
	start := time.Now()
	fams, err := fs.RegisterFont(varData)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("RegisterFont variable font: %v", err)
	}
	if !slices.Equal(fams, []string{"VarAxisTest"}) {
		t.Fatalf("families = %v", fams)
	}
	fs.mu.Lock()
	recs := fs.appFamilies["varaxistest"]
	fs.mu.Unlock()
	if len(recs) != 9 {
		t.Fatalf("variable wght 100..900 expanded %d records, want 9", len(recs))
	}
	for _, r := range recs {
		if r.loaded {
			t.Fatalf("variable record %v eagerly loaded during registration", r.weight)
		}
		if r.omin != 12 || r.omax != 72 || !r.variable {
			t.Fatalf("variable axes wrong: %+v", r)
		}
	}
	t.Logf("variable font registration with 256KB gvar took %v", elapsed)

	// Negative or non-CSS fvar wght axis range must keep weight in [1, 1000] without wrapping uint16.
	negVar := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16:    "NegVarAxis",
		weight:    400,
		extraTabs: map[string][]byte{"fvar": buildFvarTable(-500, -200, -100, 0, 0, 0)},
	})
	if _, err := fs.RegisterFont(negVar); err != nil {
		t.Fatal(err)
	}
	fs.mu.Lock()
	negRecs := fs.appFamilies["negvaraxis"]
	fs.mu.Unlock()
	if len(negRecs) != 1 || negRecs[0].weight < 1 || negRecs[0].weight > 1000 {
		t.Fatalf("negative fvar weight wrapped or invalid: %+v", negRecs)
	}
}

func TestChainLRUAndInstanceLRUBoundaries(t *testing.T) {
	fs := newGoFS(t)
	varData := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16:    "VarOpszLRU",
		weight:    400,
		extraTabs: map[string][]byte{"fvar": buildFvarTable(100, 400, 900, 12, 17, 96)},
	})
	if _, err := fs.RegisterFont(varData); err != nil {
		t.Fatal(err)
	}

	// Quantization boundaries (0.5 pt step).
	if got := quantizeHalfPt(17.24); got != 17.0 {
		t.Fatalf("quantizeHalfPt(17.24) = %v, want 17.0", got)
	}
	if got := quantizeHalfPt(17.26); got != 17.5 {
		t.Fatalf("quantizeHalfPt(17.26) = %v, want 17.5", got)
	}
	if got := quantizeHalfPt(24.75); got != 25.0 {
		t.Fatalf("quantizeHalfPt(24.75) = %v, want 25.0", got)
	}

	fs.mu.Lock()
	baseFace := fs.appFamilies["varopszlru"][3] // weight 400
	fs.mu.Unlock()
	rast := fs.NewGlyphRasterizer()

	fs.mu.Lock()
	// Verify <= textOpticalSize (17) stays on base face.
	if r := fs.instance(baseFace, 17.24); r != baseFace {
		fs.mu.Unlock()
		t.Fatalf("17.24 quantized to <= 17 should return baseFace, got opsz=%v", r.opsz)
	}
	// Fill inst cache to exact cap = maxInstances (32): 18.0 .. 33.5 by 0.5.
	var created []*faceRec
	for i := range maxInstances {
		sz := 18.0 + float64(i)*0.5
		r := fs.instance(baseFace, sz)
		created = append(created, r)
	}
	if baseFace.inst.len() != maxInstances {
		fs.mu.Unlock()
		t.Fatalf("inst.len = %d, want %d", baseFace.inst.len(), maxInstances)
	}
	facesAfter32 := len(fs.faces)
	// Promote 18.0 and insert 34.0. The least recently used 18.5
	// leaves the hot set but its published ID must remain usable.
	fs.instance(baseFace, 18)
	overflow := fs.instance(baseFace, 34)
	if baseFace.inst.len() != maxInstances || len(fs.faces) != facesAfter32+1 || overflow.opsz != 34 {
		fs.mu.Unlock()
		t.Fatalf("cap+1: inst=%d faces=%d opsz=%v", baseFace.inst.len(), len(fs.faces), overflow.opsz)
	}
	if _, ok := baseFace.inst.get(18.5); ok {
		fs.mu.Unlock()
		t.Fatal("least recently used size survived eviction")
	}
	if r, ok := baseFace.inst.get(18); !ok || r != created[0] {
		fs.mu.Unlock()
		t.Fatal("recently used size was evicted")
	}
	created = append(created, overflow)
	// A 33-size working set misses the 32-slot LRU on every turn.
	// Even those misses should reuse the original registry entries.
	allocs := testing.AllocsPerRun(100, func() {
		for i, want := range created {
			if got := fs.instance(baseFace, 18+float64(i)*0.5); got != want {
				t.Fatalf("size %v: face %d, want %d", want.opsz, got.id, want.id)
			}
		}
	})
	if allocs != 0 || len(fs.faces) != facesAfter32+1 || baseFace.inst.len() != maxInstances {
		fs.mu.Unlock()
		t.Fatalf("33-size churn: allocs=%v inst=%d faces=%d", allocs, baseFace.inst.len(), len(fs.faces))
	}
	sampleFace := created[1]
	if got := fs.instance(baseFace, 96); got.opsz != 96 {
		fs.mu.Unlock()
		t.Fatalf("axis endpoint mapped to historical size %v", got.opsz)
	}

	// Verify chainForSize 32-slot LRU eviction (enable coreText flag for chain pool test).
	fsCT := newGoFS(t)
	fsCT.coreText = true
	fsCT.mu.Lock()
	baseCh := fsCT.chainFor(WeightRegular, FontSansSerif, false, "")
	for i := range maxInstances {
		fsCT.chainForSize(WeightRegular, FontSansSerif, false, "", 18.0+float64(i)*0.5)
	}
	if baseCh.sized.len() != maxInstances {
		fsCT.mu.Unlock()
		fs.mu.Unlock()
		t.Fatalf("baseCh.sized.len = %d, want %d", baseCh.sized.len(), maxInstances)
	}
	// Touch 18.0 (becomes MRU), then insert cap+1 = 34.0 -> 18.5 chain must be evicted from both sized and fsCT.chains!
	_ = fsCT.chainForSize(WeightRegular, FontSansSerif, false, "", 18.0)
	ch34 := fsCT.chainForSize(WeightRegular, FontSansSerif, false, "", 34.0)
	if baseCh.sized.len() != maxInstances || ch34.key.query != 34.0 {
		fsCT.mu.Unlock()
		fs.mu.Unlock()
		t.Fatalf("sized LRU cap+1 invariant broken: len=%d query=%v", baseCh.sized.len(), ch34.key.query)
	}
	if _, ok := baseCh.sized.get(18.0); !ok {
		fsCT.mu.Unlock()
		fs.mu.Unlock()
		t.Fatal("promoted MRU chain 18.0 evicted")
	}
	k185 := baseCh.key
	k185.query = 18.5
	if _, stillInMap := fsCT.chains[k185]; stillInMap {
		fsCT.mu.Unlock()
		fs.mu.Unlock()
		t.Fatal("evicted chain 18.5 still present in fsCT.chains")
	}
	fsCT.mu.Unlock()
	fs.mu.Unlock()

	// Evicted face IDs still rasterize via the published spec.
	gid, _ := overflow.face.NominalGlyph('A')
	if m, _, _, ok := rast.RasterizeGlyph(scene.GlyphKey{Face: sampleFace.id, Glyph: uint32(gid), Size: 20}); !ok || m == nil {
		t.Fatal("cached instance ID failed lock-free rasterization via rasterSpecs")
	}
	if m, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: sampleFace.id, Glyph: uint32(gid), Size: 20}); !ok || m == nil {
		t.Fatal("cached instance ID failed FontSystem.RasterizeGlyph")
	}

	// On macOS CoreText, verify 100 rounds over 33 optical sizes leak 0 Face IDs and 0 ctFaces.
	if runtime.GOOS == "darwin" && coreTextAvailable() {
		fsCTReal, err := NewFontSystem(Options{System: true})
		if err != nil {
			t.Fatal(err)
		}
		defer fsCTReal.Close()
		fsCTReal.mu.Lock()
		sansCh := fsCTReal.chainFor(WeightRegular, FontSansSerif, false, "")
		sf := sansCh.primary
		if sf != nil && sf.variable && sf.omax > sf.omin {
			for s := range maxInstances + 1 {
				fsCTReal.instance(sf, 20.0+float64(s)*0.5)
			}
			facesCap := len(fsCTReal.faces)
			instCap := sf.inst.len()
			if instCap != maxInstances {
				fsCTReal.mu.Unlock()
				t.Fatalf("expected full %d-slot instance cache, got %d", maxInstances, instCap)
			}
			ctSnap := map[*ctFace]bool{}
			for _, r := range fsCTReal.faces {
				if r != nil && r.ct != nil {
					ctSnap[r.ct] = true
				}
			}
			for round := range 100 {
				for s := range maxInstances + 1 {
					got := fsCTReal.instance(sf, 20.0+float64(s)*0.5)
					if got.ct == nil || !ctSnap[got.ct] {
						fsCTReal.mu.Unlock()
						t.Fatalf("round %d allocated fresh ctFace after 32 cap", round)
					}
				}
			}
			if len(fsCTReal.faces) != facesCap || sf.inst.len() != instCap || sf.inst.len() > maxInstances {
				fsCTReal.mu.Unlock()
				t.Fatalf("CoreText 33-size churn grew: faces=%d/%d inst=%d/%d", len(fsCTReal.faces), facesCap, sf.inst.len(), instCap)
			}
		}
		fsCTReal.mu.Unlock()
	}
}

func TestWeightMatchingCSS(t *testing.T) {
	mk := func(w Weight, width uint8, slant faceSlant) *faceRec {
		return &faceRec{
			family: "WTest", weight: w, width: width, slant: slant,
			italic:  slant == slantItalic || slant == slantOblique,
			oblique: slant == slantOblique,
			path:    fmt.Sprintf("test:%d:%d:%d", w, width, slant),
		}
	}

	// Table-driven CSS Fonts 4 weight matching checks.
	weightsSet := func(ws ...Weight) []*faceRec {
		var out []*faceRec
		for _, w := range ws {
			out = append(out, mk(w, 5, slantNormal))
		}
		return out
	}
	cases := []struct {
		avail []Weight
		req   Weight
		want  Weight
	}{
		// 400..500: ascending [req..500], then descending [<req], then ascending [>500].
		{[]Weight{300, 600}, 500, 300},
		{[]Weight{300, 600}, 450, 300},
		{[]Weight{200, 800}, 400, 200},
		{[]Weight{450, 500, 700}, 400, 450},
		{[]Weight{700, 900}, 450, 700},
		// < 400: descending [<=req], then ascending [>req].
		{[]Weight{200, 500}, 300, 200},
		{[]Weight{500, 700}, 300, 500},
		// > 500: ascending [>=req], then descending [<req].
		{[]Weight{400, 600, 800}, 700, 800},
		{[]Weight{400, 500}, 700, 500},
		{[]Weight{100, 300, 700}, 900, 700},
	}
	for _, tc := range cases {
		got := pickCSSWeight(weightsSet(tc.avail...), tc.req)
		if got == nil || got.weight != tc.want {
			t.Errorf("pickCSSWeight(%v, %d) = %v, want %d", tc.avail, tc.req, got, tc.want)
		}
	}

	// Width priority (usWidthClass=5 first, else closest), then style order, then CSS weight + synth bold.
	fs := newGoFS(t)
	pool := []*faceRec{
		fs.register(mk(700, 3, slantNormal)), // Condensed Bold
		fs.register(mk(400, 5, slantNormal)), // Normal Regular
	}
	fs.mu.Lock()
	picked := fs.matchFamilyFaces(pool, WeightBold, false)
	fs.mu.Unlock()
	if picked.width != 5 || !picked.syntheticBold {
		t.Fatalf("expected usWidthClass=5 Regular+synthBold over Condensed Bold, got %+v", picked)
	}

	// Style order: want italic -> italic -> oblique -> synthetic oblique.
	noWidth5 := []*faceRec{
		fs.register(mk(400, 7, slantNormal)),
		fs.register(mk(400, 4, slantOblique)),
	}
	fs.mu.Lock()
	pCloseWidth := fs.matchFamilyFaces(noWidth5, WeightRegular, true)
	// Want upright when only italic/oblique exist -> prefers oblique before italic.
	uprightPrefOblique := fs.matchFamilyFaces([]*faceRec{
		fs.register(mk(400, 5, slantItalic)),
		fs.register(mk(400, 5, slantOblique)),
	}, WeightRegular, false)
	// Want italic when only normal exists -> synthetic oblique.
	synthOb := fs.matchFamilyFaces([]*faceRec{fs.register(mk(400, 5, slantNormal))}, WeightRegular, true)
	fs.mu.Unlock()
	if pCloseWidth.width != 4 {
		t.Fatalf("expected closest width 4 over 7, got %d", pCloseWidth.width)
	}
	if uprightPrefOblique.slant != slantOblique {
		t.Fatalf("upright fallback expected oblique before italic, got %v", uprightPrefOblique.slant)
	}
	if !synthOb.oblique || synthOb.color != NoColor {
		t.Fatalf("expected synthetic oblique, got %+v", synthOb)
	}
}

func TestSyntheticBold(t *testing.T) {
	// Test both outline path (Go Regular app font on Go FS) and platform path (System FS / CoreText on macOS).
	checkOutlinePath := func(t *testing.T, useCT bool) {
		t.Helper()
		var fs *FontSystem
		var err error
		if useCT {
			fs, err = NewFontSystem(Options{System: true})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(fs.Close)
		} else {
			fs = newGoFS(t)
		}

		regOnly := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "RegOnly", weight: 400})
		// Note: for non-CT path, RegisterFont wraps go-text; on macOS System:true, CoreText loads from bytes!
		if _, err := fs.RegisterFont(regOnly); err != nil {
			t.Fatal(err)
		}
		medOnly := cloneSFNTWithOverrides(t, gomedium.TTF, fontOverride{name16: "MedOnly", weight: 500})
		if _, err := fs.RegisterFont(medOnly); err != nil {
			t.Fatal(err)
		}
		semiOnly := cloneSFNTWithOverrides(t, gobold.TTF, fontOverride{name16: "SemiOnly", weight: 600})
		if _, err := fs.RegisterFont(semiOnly); err != nil {
			t.Fatal(err)
		}

		// Trigger condition boundary checks.
		pReg := fs.Layout("AWMVZ", Style{Size: 24, Family: "RegOnly", Weight: WeightRegular}, LayoutOptions{})
		pSemiReq := fs.Layout("AWMVZ", Style{Size: 24, Family: "RegOnly", Weight: WeightSemiBold}, LayoutOptions{})
		pMedBoldReq := fs.Layout("AWMVZ", Style{Size: 24, Family: "MedOnly", Weight: WeightBold}, LayoutOptions{})
		pBoldText := fs.Layout("AWMVZ", Style{Size: 24, Family: "RegOnly", BoldText: true}, LayoutOptions{})
		pSemiNoSynth := fs.Layout("AWMVZ", Style{Size: 24, Family: "SemiOnly", Weight: WeightBold}, LayoutOptions{})

		fs.mu.Lock()
		rReg := fs.faces[pReg.Lines[0].Glyphs[0].Face-1]
		rSemiReq := fs.faces[pSemiReq.Lines[0].Glyphs[0].Face-1]
		rMedBold := fs.faces[pMedBoldReq.Lines[0].Glyphs[0].Face-1]
		rBoldText := fs.faces[pBoldText.Lines[0].Glyphs[0].Face-1]
		rSemiFace := fs.faces[pSemiNoSynth.Lines[0].Glyphs[0].Face-1]
		fs.mu.Unlock()

		if rReg.syntheticBold {
			t.Fatal("Regular weight should not set syntheticBold")
		}
		if !rSemiReq.syntheticBold || !rMedBold.syntheticBold || !rBoldText.syntheticBold {
			t.Fatalf("expected syntheticBold: semi=%v med=%v boldText=%v", rSemiReq.syntheticBold, rMedBold.syntheticBold, rBoldText.syntheticBold)
		}
		if rSemiFace.syntheticBold {
			t.Fatal("600 face selected for 700 request must not trigger syntheticBold")
		}
		// Advance width must be invariant under synthetic bold.
		for i := range pReg.Lines[0].Glyphs {
			if pReg.Lines[0].Glyphs[i].Advance != pBoldText.Lines[0].Glyphs[i].Advance {
				t.Fatalf("glyph %d advance changed by syntheticBold: %v != %v",
					i, pReg.Lines[0].Glyphs[i].Advance, pBoldText.Lines[0].Glyphs[i].Advance)
			}
		}

		// Pixel-level checks on sharp angular letters across small and large sizes:
		// 1. Total coverage increases;
		// 2. glyphBoxFromExtents expands and no right/bottom stroke ink is clipped;
		// 3. Sharp apex / inner solid core of A/W/M/V never gets hollowed by winding cancellation;
		// 4. Lock-free GlyphRasterizer matches FontSystem.RasterizeGlyph bit-for-bit.
		rast := fs.NewGlyphRasterizer()
		for _, sz := range []float32{12, 16, 24, 48} {
			pr := fs.Layout("AWMV", Style{Size: sz, Family: "RegOnly", Weight: WeightRegular}, LayoutOptions{})
			pb := fs.Layout("AWMV", Style{Size: sz, Family: "RegOnly", Weight: WeightBold}, LayoutOptions{})
			for gi := range pr.Lines[0].Glyphs {
				gr := pr.Lines[0].Glyphs[gi]
				gb := pb.Lines[0].Glyphs[gi]
				kReg := sceneKey(gr, sz)
				kBold := sceneKey(gb, sz)

				mr, oxr, oyr, okr := fs.RasterizeGlyph(kReg)
				mb, oxb, oyb, okb := fs.RasterizeGlyph(kBold)
				mLockFree, oxLF, oyLF, okLF := rast.RasterizeGlyph(kBold)
				if !okr || !okb || !okLF {
					t.Fatalf("size %v glyph %d: rasterize failed okr=%v okb=%v okLF=%v", sz, gi, okr, okb, okLF)
				}
				if oxb != oxLF || oyb != oyLF || !bytes.Equal(mb.Pix, mLockFree.Pix) {
					t.Fatalf("size %v glyph %d: lock-free GlyphRasterizer diverged from FontSystem", sz, gi)
				}
				minXR, minYR, maxXR, maxYR, _, totR := testBoldRenderInkBounds(mr, oxr, oyr)
				minXB, minYB, maxXB, maxYB, _, totB := testBoldRenderInkBounds(mb, oxb, oyb)
				if totB <= totR {
					t.Fatalf("ct=%v size %v glyph %d: bold coverage %d <= reg %d", useCT, sz, gi, totB, totR)
				}
				// Verify no core stroke pixel inverted into white hole (where regular had solid >=200).
				hollows := 0
				for y := minYR; y <= maxYR; y++ {
					for x := minXR; x <= maxXR; x++ {
						rx, ry := x-oxr, y-oyr
						bx, by := x-oxb, y-oyb
						if !image.Pt(rx, ry).In(mr.Rect) || !image.Pt(bx, by).In(mb.Rect) {
							continue
						}
						if mr.AlphaAt(rx, ry).A >= 200 && mb.AlphaAt(bx, by).A < 120 {
							hollows++
						}
					}
				}
				if hollows > 0 {
					t.Fatalf("ct=%v size %v glyph %d: detected %d hollowed-out interior pixels (self-intersection artifact)",
						useCT, sz, gi, hollows)
				}

				// Verify box expansion avoids right/bottom clipping on padded canvas.
				fs.mu.Lock()
				recBold := fs.faces[gb.Face-1]
				ext, _ := recBold.extents(font.GID(gb.ID))
				b, _ := glyphBoxFromExtents(ext, recBold.upem, recBold.oblique, true, float64(sz), 0)
				fs.mu.Unlock()
				if minXB < b.x0 || minYB < b.y0 || maxXB >= b.x1 || maxYB >= b.y1 {
					t.Fatalf("ct=%v size %v glyph %d clipped: ink=[%d,%d]x[%d,%d] box=[%d,%d)x[%d,%d)",
						useCT, sz, gi, minXB, maxXB, minYB, maxYB, b.x0, b.x1, b.y0, b.y1)
				}
				// Verify on non-CT path that padded draw1 (pad=3) has 0 ink outside b.
				_ = maxXR
				if useCT {
					fs.mu.Lock()
					recCT := fs.faces[gb.Face-1]
					const pad = 3
					w, h := b.x1-b.x0, b.y1-b.y0
					padded := recCT.ct.rasterize(font.GID(gb.ID), float64(sz)/recCT.upem, -float64(b.x0)+pad, float64(b.y1)+pad, w+2*pad, h+2*pad, true)
					fs.mu.Unlock()
					if padded != nil {
						var leaked int
						for y := range h + 2*pad {
							for x := range w + 2*pad {
								if (x < pad || x >= pad+w || y < pad || y >= pad+h) && padded.AlphaAt(x, y).A > 0 {
									leaked++
								}
							}
						}
						if leaked > 0 {
							t.Fatalf("macOS CoreText size %v glyph %d: %d pixels clipped outside expanded box!", sz, gi, leaked)
						}
					}
				}
			}
		}

		// Oblique + synthetic bold orthogonal composition must both activate cleanly and stay inside glyph box.
		pBoldOb := fs.Layout("AW", Style{Size: 24, Family: "RegOnly", Weight: WeightBold, Italic: true}, LayoutOptions{})
		fs.mu.Lock()
		rBoldOb := fs.faces[pBoldOb.Lines[0].Glyphs[0].Face-1]
		extOb, _ := rBoldOb.extents(font.GID(pBoldOb.Lines[0].Glyphs[0].ID))
		boxOb, okBoxOb := glyphBoxFromExtents(extOb, rBoldOb.upem, true, true, 24, 0)
		fs.mu.Unlock()
		if !rBoldOb.oblique || !rBoldOb.syntheticBold || !okBoxOb {
			t.Fatalf("combined oblique+syntheticBold not active: oblique=%v bold=%v box=%v", rBoldOb.oblique, rBoldOb.syntheticBold, okBoxOb)
		}
		if mOb, oxOb, oyOb, okOb := rast.RasterizeGlyph(sceneKey(pBoldOb.Lines[0].Glyphs[0], 24)); !okOb || mOb == nil {
			t.Fatal("combined oblique+syntheticBold failed to rasterize")
		} else {
			minX, minY, maxX, maxY, nonZ, _ := testBoldRenderInkBounds(mOb, oxOb, oyOb)
			if !nonZ || minX < boxOb.x0 || minY < boxOb.y0 || maxX >= boxOb.x1 || maxY >= boxOb.y1 {
				t.Fatalf("combined oblique+syntheticBold clipped: ink=[%d,%d]x[%d,%d] box=[%d,%d)x[%d,%d)",
					minX, maxX, minY, maxY, boxOb.x0, boxOb.x1, boxOb.y0, boxOb.y1)
			}
		}

		// Color font must NEVER get synthetic bold.
		aGID := uint16(10)
		colr, cpal := testColorTables(0, aGID, aGID)
		colBytes := cloneSFNTWithOverrides(t, testColorFont(t, colr, cpal), fontOverride{name16: "ColorNoSynthBold", weight: 400})
		if _, err := fs.RegisterFont(colBytes); err != nil {
			t.Fatal(err)
		}
		fs.mu.Lock()
		chCol := fs.chainFor(WeightBold, "colornosynthbold", false, "")
		if chCol.faces[0].syntheticBold {
			fs.mu.Unlock()
			t.Fatal("color font erroneously received syntheticBold")
		}
		fs.mu.Unlock()
	}

	t.Run("CPU_PaintStroke", func(t *testing.T) { checkOutlinePath(t, false) })
	if runtime.GOOS == "darwin" {
		t.Run("macOS_CoreText", func(t *testing.T) { checkOutlinePath(t, true) })
	}
}

func newSyntheticBoldCPUFS(tb testing.TB, family string) (*FontSystem, *GlyphRasterizer) {
	tb.Helper()
	fs, err := NewFontSystem(Options{})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(fs.Close)
	regOnly := cloneSFNTWithOverrides(tb, goregular.TTF, fontOverride{name16: family, weight: 400})
	if _, err := fs.RegisterFont(regOnly); err != nil {
		tb.Fatal(err)
	}
	rast := fs.NewGlyphRasterizer()
	return fs, rast
}

func requireCPUSyntheticBoldFace(tb testing.TB, fs *FontSystem, faceID uint32) *faceRec {
	tb.Helper()
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if faceID == 0 || int(faceID) > len(fs.faces) {
		tb.Fatalf("invalid face ID %d", faceID)
	}
	rec := fs.faces[faceID-1]
	if rec == nil || !rec.syntheticBold || rec.ct != nil || rec.dw != nil || rec.ft != nil {
		tb.Fatalf("expected pure CPU syntheticBold face, got %+v", rec)
	}
	return rec
}

func writeMaskFingerprint(h io.Writer, ox, oy int, m *image.Alpha) {
	var hdr [16]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(int32(ox)))
	binary.BigEndian.PutUint32(hdr[4:8], uint32(int32(oy)))
	binary.BigEndian.PutUint32(hdr[8:12], uint32(int32(m.Rect.Dx())))
	binary.BigEndian.PutUint32(hdr[12:16], uint32(int32(m.Rect.Dy())))
	_, _ = h.Write(hdr[:])
	_, _ = h.Write(m.Pix)
}

func rasterizeOutlineFill(w, h int, segs []ot.Segment, pt func(ot.SegmentPoint) (float32, float32)) *image.Alpha {
	z := vector.NewRasterizer(w, h)
	open := false
	for _, seg := range segs {
		switch seg.Op {
		case ot.SegmentOpMoveTo:
			if open {
				z.ClosePath()
			}
			z.MoveTo(pt(seg.Args[0]))
			open = true
		case ot.SegmentOpLineTo:
			z.LineTo(pt(seg.Args[0]))
		case ot.SegmentOpQuadTo:
			x1, y1 := pt(seg.Args[0])
			x2, y2 := pt(seg.Args[1])
			z.QuadTo(x1, y1, x2, y2)
		case ot.SegmentOpCubeTo:
			x1, y1 := pt(seg.Args[0])
			x2, y2 := pt(seg.Args[1])
			x3, y3 := pt(seg.Args[2])
			z.CubeTo(x1, y1, x2, y2, x3, y3)
		}
	}
	if open {
		z.ClosePath()
	}
	mask := image.NewAlpha(image.Rect(0, 0, w, h))
	z.Draw(mask, mask.Bounds(), image.Opaque, image.Point{})
	return mask
}

func referenceSyntheticBoldStrokeMask(bounds image.Rectangle, segs []ot.Segment, pt func(ot.SegmentPoint) (float32, float32), size float64) *image.Alpha {
	var p paint.Path
	open := false
	for _, seg := range segs {
		switch seg.Op {
		case ot.SegmentOpMoveTo:
			if open {
				p.Close()
			}
			p.MoveTo(pt(seg.Args[0]))
			open = true
		case ot.SegmentOpLineTo:
			p.LineTo(pt(seg.Args[0]))
		case ot.SegmentOpQuadTo:
			x1, y1 := pt(seg.Args[0])
			x2, y2 := pt(seg.Args[1])
			p.QuadTo(x1, y1, x2, y2)
		case ot.SegmentOpCubeTo:
			x1, y1 := pt(seg.Args[0])
			x2, y2 := pt(seg.Args[1])
			x3, y3 := pt(seg.Args[2])
			p.CubicTo(x1, y1, x2, y2, x3, y3)
		}
	}
	if open {
		p.Close()
	}
	cs, ok := paint.Flatten(&p, paint.Transform{Scale: 1}, 0.15)
	if !ok || len(cs) == 0 {
		return nil
	}
	st := paint.Stroke(cs, paint.StrokeStyle{
		Width: size / 24,
		Cap:   paint.CapRound,
		Join:  paint.JoinRound,
	}, 0.15)
	return paint.Coverage(st, bounds)
}

func expectedSrcOverAlpha(dst, src uint8) uint8 {
	if src == 0 {
		return dst
	}
	if src == 255 || dst == 0 {
		return src
	}
	m, d := uint32(src), uint32(dst)
	return uint8(m + (d*(255-m)+127)/255)
}

// TestSyntheticBoldFingerprints locks exact SHA-256 digests of representative
// CPU synthetic-bold glyph masks (sharp and self-intersecting outlines across
// multiple pixel sizes, subpixel phases, and oblique+bold composition) so
// arm64, amd64, and js/wasm produce bit-identical output and stroke/union
// rasterization cannot drift silently.
func TestSyntheticBoldFingerprints(t *testing.T) {
	fs, rast := newSyntheticBoldCPUFS(t, "SynthBoldFingerprints")
	sizes := []float32{16, 24, 32}
	phases := []uint8{0, 2}
	cases := []struct {
		name    string
		glyph   string
		oblique bool
		hash    string
	}{
		{"A", "A", false, "079701d0aebadd8c55b0ceb0b05b6cf2dda4d51272f944dacbfa9469e5a6d9e3"},
		{"W", "W", false, "6ac7d2b9ef580908257fec167f1db74b3a9ca1fec13f25f6ae19e86a29eafa84"},
		{"M", "M", false, "1861668638cf559e2f5bb5a5f1220e86975d9bf5d356f3d136397516419ec814"},
		{"8", "8", false, "5f4ebdbcc6cea71e6102966759d1c45fd6cf0017446148fe528f0c125805e13b"},
		{"@", "@", false, "600211e3b27899fe5bdfe43dae562ce0612bd2222547683cd203b1c596f93ce6"},
		{"A_oblique", "A", true, "9fcf4fd69dc261ad6ad3459d5cfb3c570947623d56c95976ae1f2582883b328f"},
		{"W_oblique", "W", true, "8b631eb518517d7e4e011d1a0de2f49159211e5ab29b19bbf60121f13f39099b"},
	}
	for _, tc := range cases {
		h := sha256.New()
		for _, sz := range sizes {
			st := Style{Size: sz, Family: "SynthBoldFingerprints", Weight: WeightBold, Italic: tc.oblique}
			p := fs.Layout(tc.glyph, st, LayoutOptions{})
			if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 1 {
				t.Fatalf("%s size %v: unexpected layout %+v", tc.name, sz, p.Lines)
			}
			g := p.Lines[0].Glyphs[0]
			rec := requireCPUSyntheticBoldFace(t, fs, g.Face)
			if rec.oblique != tc.oblique {
				t.Fatalf("%s size %v: oblique = %v, want %v", tc.name, sz, rec.oblique, tc.oblique)
			}
			for _, phase := range phases {
				key := sceneKey(g, sz)
				key.SubX = phase
				m, ox, oy, ok := fs.RasterizeGlyph(key)
				mLF, oxLF, oyLF, okLF := rast.RasterizeGlyph(key)
				if !ok || !okLF || m == nil || m.Rect.Empty() {
					t.Fatalf("%s size %v phase %d: rasterize failed ok=%v okLF=%v", tc.name, sz, phase, ok, okLF)
				}
				if ox != oxLF || oy != oyLF || m.Rect != mLF.Rect || !bytes.Equal(m.Pix, mLF.Pix) {
					t.Fatalf("%s size %v phase %d: GlyphRasterizer diverged from FontSystem", tc.name, sz, phase)
				}
				writeMaskFingerprint(h, ox, oy, m)
			}
		}
		got := hex.EncodeToString(h.Sum(nil))
		if got != tc.hash {
			t.Errorf("%s fingerprint (%s/%s) = %s, want %s", tc.name, runtime.GOOS, runtime.GOARCH, got, tc.hash)
		}
	}
}

// TestSyntheticBoldOverlapCoverage verifies that SVG-semantics stroke union
// compositing over glyph fills is pixelwise monotonic, matches explicit
// paint.Stroke+paint.Coverage SrcOver compositing, leaves no interior hollows
// or out-of-box ink bleed, and safely ignores degenerate or non-finite inputs.
func TestSyntheticBoldOverlapCoverage(t *testing.T) {
	t.Run("MonotonicUnionAndBounds", func(t *testing.T) {
		fs, _ := newSyntheticBoldCPUFS(t, "SynthBoldOverlap")
		const pad = 4
		for _, sz := range []float32{12, 16, 24, 32, 48} {
			p := fs.Layout("AWM8@", Style{Size: sz, Family: "SynthBoldOverlap", Weight: WeightBold}, LayoutOptions{})
			if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 5 {
				t.Fatalf("size %v: unexpected glyph count %+v", sz, p.Lines)
			}
			for gi, g := range p.Lines[0].Glyphs {
				rec := requireCPUSyntheticBoldFace(t, fs, g.Face)
				face := fs.load(rec)
				if face == nil {
					t.Fatalf("size %v glyph %d: nil face", sz, gi)
				}
				gid := font.GID(g.ID)
				ext, ok := face.GlyphExtents(gid)
				if !ok {
					t.Fatalf("size %v glyph %d: missing extents", sz, gi)
				}
				b, ok := glyphBoxFromExtents(ext, rec.upem, false, true, float64(sz), 0)
				w, h := b.x1-b.x0, b.y1-b.y0
				if !ok || w <= 0 || h <= 0 {
					t.Fatalf("size %v glyph %d: invalid box %+v ok=%v", sz, gi, b, ok)
				}
				outline, ok := face.GlyphDataOutline(gid)
				if !ok || len(outline.Segments) == 0 {
					t.Fatalf("size %v glyph %d: missing outline", sz, gi)
				}

				scale := float32(float64(sz) / rec.upem)
				ox, dy := -float32(b.x0), float32(b.y0)
				pt := func(p ot.SegmentPoint) (float32, float32) { return p.X*scale + ox, -p.Y*scale - dy }

				mask := rasterizeOutlineFill(w, h, outline.Segments, pt)
				before := slices.Clone(mask.Pix)
				blendSyntheticBoldStroke(mask, outline.Segments, pt, float64(sz))
				strokeRef := referenceSyntheticBoldStrokeMask(mask.Bounds(), outline.Segments, pt, float64(sz))
				if strokeRef == nil {
					t.Fatalf("size %v glyph %d: nil reference stroke mask", sz, gi)
				}
				assertMonotonicSrcOver(t, fmt.Sprintf("size=%v glyph=%d", sz, gi), before, mask.Pix, strokeRef.Pix)

				// Render on a padded canvas to prove no stroke ink bleeds past glyphBoxFromExtents.
				ptPad := func(p ot.SegmentPoint) (float32, float32) {
					return p.X*scale + ox + pad, -p.Y*scale - dy + pad
				}
				padded := rasterizeOutlineFill(w+2*pad, h+2*pad, outline.Segments, ptPad)
				blendSyntheticBoldStroke(padded, outline.Segments, ptPad, float64(sz))
				assertNoPaddingBleed(t, fmt.Sprintf("size=%v glyph=%d", sz, gi), padded, w, h, pad)
			}
		}
	})

	t.Run("CubicAndMultiSubpathOverlap", func(t *testing.T) {
		const w, h = 48, 48
		segs := []ot.Segment{
			// Sharp acute wedge with self-adjacent corner.
			{Op: ot.SegmentOpMoveTo, Args: [3]ot.SegmentPoint{{X: 8, Y: 40}}},
			{Op: ot.SegmentOpLineTo, Args: [3]ot.SegmentPoint{{X: 24, Y: 8}}},
			{Op: ot.SegmentOpLineTo, Args: [3]ot.SegmentPoint{{X: 40, Y: 40}}},
			{Op: ot.SegmentOpQuadTo, Args: [3]ot.SegmentPoint{{X: 24, Y: 28}, {X: 8, Y: 40}}},
			// Overlapping cubic loop crossing the apex.
			{Op: ot.SegmentOpMoveTo, Args: [3]ot.SegmentPoint{{X: 12, Y: 18}}},
			{Op: ot.SegmentOpCubeTo, Args: [3]ot.SegmentPoint{{X: 18, Y: 4}, {X: 30, Y: 4}, {X: 36, Y: 18}}},
			{Op: ot.SegmentOpCubeTo, Args: [3]ot.SegmentPoint{{X: 30, Y: 32}, {X: 18, Y: 32}, {X: 12, Y: 18}}},
		}
		pt := func(p ot.SegmentPoint) (float32, float32) { return p.X, p.Y }
		mask := rasterizeOutlineFill(w, h, segs, pt)
		before := slices.Clone(mask.Pix)
		blendSyntheticBoldStroke(mask, segs, pt, 36)
		strokeRef := referenceSyntheticBoldStrokeMask(mask.Bounds(), segs, pt, 36)
		if strokeRef == nil {
			t.Fatal("nil reference stroke mask for cubic/multi-subpath outline")
		}
		assertMonotonicSrcOver(t, "cubic-overlap", before, mask.Pix, strokeRef.Pix)

		// Union semantics must count overlapping strokes once: duplicating the
		// exact outline onto an empty mask must match a single copy pixel-for-pixel
		// instead of darkening antialiased edges by additive coverage accumulation.
		single := image.NewAlpha(image.Rect(0, 0, w, h))
		blendSyntheticBoldStroke(single, segs, pt, 36)
		doubleSegs := append(slices.Clone(segs), segs...)
		doubled := image.NewAlpha(image.Rect(0, 0, w, h))
		blendSyntheticBoldStroke(doubled, doubleSegs, pt, 36)
		if !bytes.Equal(single.Pix, doubled.Pix) {
			t.Fatal("overlapping duplicate stroke outline altered coverage (expected union idempotence)")
		}
	})

	t.Run("DegenerateAndNonFiniteInputs", func(t *testing.T) {
		seed := image.NewAlpha(image.Rect(0, 0, 16, 16))
		for i := range seed.Pix {
			seed.Pix[i] = uint8((i*37 + 13) & 0xff)
		}
		validSegs := []ot.Segment{
			{Op: ot.SegmentOpMoveTo, Args: [3]ot.SegmentPoint{{X: 2, Y: 2}}},
			{Op: ot.SegmentOpLineTo, Args: [3]ot.SegmentPoint{{X: 12, Y: 12}}},
			{Op: ot.SegmentOpLineTo, Args: [3]ot.SegmentPoint{{X: 2, Y: 12}}},
		}
		pt := func(p ot.SegmentPoint) (float32, float32) { return p.X, p.Y }
		nan32 := float32(math.NaN())
		inf32 := float32(math.Inf(1))

		noOpCases := []struct {
			name string
			segs []ot.Segment
			size float64
		}{
			{"empty-segs", nil, 24},
			{"zero-size", validSegs, 0},
			{"neg-size", validSegs, -24},
			{"nan-size", validSegs, math.NaN()},
			{"pos-inf-size", validSegs, math.Inf(1)},
			{"neg-inf-size", validSegs, math.Inf(-1)},
			{"nan-coord", []ot.Segment{
				{Op: ot.SegmentOpMoveTo, Args: [3]ot.SegmentPoint{{X: nan32, Y: 4}}},
				{Op: ot.SegmentOpLineTo, Args: [3]ot.SegmentPoint{{X: 10, Y: 10}}},
			}, 24},
			{"inf-coord", []ot.Segment{
				{Op: ot.SegmentOpMoveTo, Args: [3]ot.SegmentPoint{{X: 4, Y: 4}}},
				{Op: ot.SegmentOpLineTo, Args: [3]ot.SegmentPoint{{X: inf32, Y: 10}}},
			}, 24},
		}
		for _, tc := range noOpCases {
			m := image.NewAlpha(seed.Rect)
			copy(m.Pix, seed.Pix)
			blendSyntheticBoldStroke(m, tc.segs, pt, tc.size)
			if !bytes.Equal(m.Pix, seed.Pix) {
				t.Errorf("%s: mask mutated unexpectedly on degenerate/non-finite input", tc.name)
			}
		}

		// Public rasterization entry points must reject non-positive / NaN / -Inf
		// sizes cleanly and clamp +Inf within maxMask without panicking or diverging
		// between FontSystem and GlyphRasterizer.
		fs, rast := newSyntheticBoldCPUFS(t, "SynthBoldBadSizes")
		p := fs.Layout("A", Style{Size: 24, Family: "SynthBoldBadSizes", Weight: WeightBold}, LayoutOptions{})
		g := p.Lines[0].Glyphs[0]
		requireCPUSyntheticBoldFace(t, fs, g.Face)
		for _, badSize := range []float32{0, -16, float32(math.NaN()), float32(math.Inf(-1))} {
			key := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: badSize}
			m1, _, _, ok1 := fs.RasterizeGlyph(key)
			m2, _, _, ok2 := rast.RasterizeGlyph(key)
			if ok1 || ok2 || m1 != nil || m2 != nil {
				t.Errorf("size %v: want (nil, false), got ok=(%v,%v)", badSize, ok1, ok2)
			}
		}
		infKey := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: float32(math.Inf(1))}
		m1, ox1, oy1, ok1 := fs.RasterizeGlyph(infKey)
		m2, ox2, oy2, ok2 := rast.RasterizeGlyph(infKey)
		if !ok1 || !ok2 || m1 == nil || m2 == nil || ox1 != ox2 || oy1 != oy2 || m1.Rect != m2.Rect ||
			m1.Rect.Dx() > maxMask || m1.Rect.Dy() > maxMask || !bytes.Equal(m1.Pix, m2.Pix) {
			t.Errorf("size +Inf: unexpected clamped rasterization result ok=(%v,%v)", ok1, ok2)
		}
	})
}

func assertMonotonicSrcOver(t *testing.T, label string, before, after, stroke []uint8) {
	t.Helper()
	var sumBefore, sumAfter uint64
	for i := range before {
		sumBefore += uint64(before[i])
		sumAfter += uint64(after[i])
		if after[i] < before[i] {
			t.Fatalf("%s pixel %d decreased: before=%d after=%d", label, i, before[i], after[i])
		}
		if want := expectedSrcOverAlpha(before[i], stroke[i]); after[i] != want {
			t.Fatalf("%s pixel %d = %d, want SrcOver(%d, %d)=%d", label, i, after[i], before[i], stroke[i], want)
		}
		if before[i] >= 200 && after[i] < 200 {
			t.Fatalf("%s pixel %d hollowed out: before=%d after=%d", label, i, before[i], after[i])
		}
	}
	if sumAfter <= sumBefore {
		t.Fatalf("%s total coverage did not grow: before=%d after=%d", label, sumBefore, sumAfter)
	}
}

func assertNoPaddingBleed(t *testing.T, label string, padded *image.Alpha, w, h, pad int) {
	t.Helper()
	for y := range h + 2*pad {
		for x := range w + 2*pad {
			outside := x < pad || x >= pad+w || y < pad || y >= pad+h
			if outside && padded.AlphaAt(x, y).A > 0 {
				t.Fatalf("%s: ink leaked outside glyphBoxFromExtents at padded (%d,%d) alpha=%d",
					label, x, y, padded.AlphaAt(x, y).A)
			}
		}
	}
}

func BenchmarkSyntheticBoldRasterize(b *testing.B) {
	fs, rast := newSyntheticBoldCPUFS(b, "BenchSynthBold")
	const sample = "AWM8@Heg"
	for _, tc := range []struct {
		name string
		size float32
	}{
		{"16px", 16},
		{"24px", 24},
		{"32px", 32},
	} {
		b.Run(tc.name, func(b *testing.B) {
			p := fs.Layout(sample, Style{Size: tc.size, Family: "BenchSynthBold", Weight: WeightBold}, LayoutOptions{})
			if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) == 0 {
				b.Fatalf("empty layout for %q", sample)
			}
			keys := make([]scene.GlyphKey, len(p.Lines[0].Glyphs))
			for i, g := range p.Lines[0].Glyphs {
				requireCPUSyntheticBoldFace(b, fs, g.Face)
				keys[i] = sceneKey(g, tc.size)
			}
			// Warm face/spec once so the timed loop measures steady-state CPU synthetic-bold rasterization.
			for _, k := range keys {
				if _, _, _, ok := rast.RasterizeGlyph(k); !ok {
					b.Fatalf("warmup rasterize failed for %+v", k)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				for _, k := range keys {
					if _, _, _, ok := rast.RasterizeGlyph(k); !ok {
						b.Fatalf("rasterize failed for %+v", k)
					}
				}
			}
		})
	}
}

func TestCoreTextFallbackNotCutOffByByteFont(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("CoreText fallback check runs on macOS")
	}
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	if !fs.coreText {
		t.Skip("CoreText unavailable")
	}

	// Register a WOFF 1.0 primary font so r.ct == nil on primary face.
	// Previously shape.go fallbackFace returned nil on ch.primary.ct == nil and broke CJK fallback!
	woffSrc := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "ByteWoffPrimary", weight: 400})
	if _, err := fs.RegisterFont(buildTestWOFF1(t, woffSrc)); err != nil {
		t.Fatal(err)
	}
	p := fs.Layout("Hello 世界", Style{Size: 16, Family: "bytewoffprimary"}, LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 8 {
		t.Fatalf("unexpected glyphs: %+v", p.Lines)
	}
	fs.mu.Lock()
	gHello := fs.faces[p.Lines[0].Glyphs[0].Face-1]
	gWorld := fs.faces[p.Lines[0].Glyphs[6].Face-1]
	fs.mu.Unlock()
	if gHello.family != "ByteWoffPrimary" || gHello.ct != nil {
		t.Fatalf("expected WOFF1 primary with ct==nil, got family=%q ct=%v", gHello.family, gHello.ct)
	}
	if gWorld.family == "Go" || gWorld.id == gHello.id || gWorld.ct == nil {
		t.Fatalf("CJK fallback was cut off! world glyph picked %+v", gWorld)
	}
}

func TestSystemFamilyIndexAndBoundedFallback(t *testing.T) {
	testexcl.Exclusive(t)
	// 1. Platform index lazy lookup & caching (hit once, cached hit, cached miss).
	regA := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "MockSys", weight: 400})
	dir := t.TempDir()
	pathA := filepath.Join(dir, "mock.ttf")
	if err := os.WriteFile(pathA, regA, 0o644); err != nil {
		t.Fatal(err)
	}

	fs := newGoFS(t)
	fs.system = true
	lookups := map[string]int{}
	fs.lookupSysFamily = func(family string) ([]sysFontCandidate, bool) {
		lookups[family]++
		if family == "mocksys" {
			return []sysFontCandidate{{path: pathA, index: 0, family: "MockSys"}}, true
		}
		return nil, true
	}

	p1 := fs.Layout("ok", Style{Size: 16, Family: "MockSys"}, LayoutOptions{})
	p2 := fs.Layout("ok2", Style{Size: 16, Family: "mocksys"}, LayoutOptions{})
	pMiss1 := fs.Layout("miss", Style{Size: 16, Family: "AbsentFam"}, LayoutOptions{})
	pMiss2 := fs.Layout("miss2", Style{Size: 16, Family: "AbsentFam"}, LayoutOptions{})
	_ = pMiss1
	_ = pMiss2
	if lookups["mocksys"] != 1 || lookups["absentfam"] != 1 {
		t.Fatalf("expected 1 lookup each, got %+v", lookups)
	}
	fs.mu.Lock()
	if fs.faces[p1.Lines[0].Glyphs[0].Face-1].family != "MockSys" ||
		fs.faces[p2.Lines[0].Glyphs[0].Face-1].family != "MockSys" {
		fs.mu.Unlock()
		t.Fatal("mock system lookup did not resolve")
	}
	fs.mu.Unlock()

	// 2. Index unavailable -> bounded fallback directory scan (cap & cap+1 boundary).
	scanRoot := t.TempDir()
	writeFontFile := func(rel string, data []byte) {
		full := filepath.Join(scanRoot, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Create 4 font files (lexical order 01..04) + 1 non-font file + 1 too-deep file.
	writeFontFile("01.ttf", cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "Bound1", weight: 400}))
	writeFontFile("02.ttf", cloneSFNTWithOverrides(t, gomedium.TTF, fontOverride{name16: "Bound2", weight: 500}))
	writeFontFile("03.ttf", cloneSFNTWithOverrides(t, gobold.TTF, fontOverride{name16: "Bound3", weight: 700}))
	writeFontFile("04.ttf", cloneSFNTWithOverrides(t, goitalic.TTF, fontOverride{name16: "Bound4", weight: 400}))
	writeFontFile("skip.txt", []byte("ignored"))
	deepRel := filepath.Join("d1", "d2", "d3", "d4", "d5", "d6", "d7", "d8", "deep.ttf")
	writeFontFile(deepRel, cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "TooDeep", weight: 400}))

	// cap = 3 -> Bound1..3 indexed, Bound4 (cap+1) & TooDeep skipped.
	fsBound := newGoFS(t)
	fsBound.system = true
	fsBound.lookupSysFamily = func(string) ([]sysFontCandidate, bool) { return nil, false }
	fsBound.fallbackDirs = []string{scanRoot}
	fsBound.fallbackMaxFiles = 3
	fsBound.mu.Lock()
	if got := fsBound.resolveSystemFamily("bound3"); len(got) == 0 {
		fsBound.mu.Unlock()
		t.Fatal("cap boundary file 03.ttf should have been scanned")
	}
	if got := fsBound.resolveSystemFamily("bound4"); len(got) != 0 {
		fsBound.mu.Unlock()
		t.Fatal("cap+1 file 04.ttf should have been cut off by fallbackMaxFiles=3")
	}
	if got := fsBound.resolveSystemFamily("toodeep"); len(got) != 0 {
		fsBound.mu.Unlock()
		t.Fatal("depth > 8 file should have been skipped")
	}
	fsBound.mu.Unlock()

	// 3. Real platform system index + lazy serif check (headless, System: true).
	fsReal := newSystemFS(t)
	fsReal.mu.Lock()
	if runtime.GOOS == "darwin" && fsReal.serifDiscovered {
		fsReal.mu.Unlock()
		t.Fatal("darwin should defer serif discovery until FontSerif is requested")
	}
	fsReal.mu.Unlock()
	mSans := fsReal.Metrics(Style{Size: 16, Family: FontSansSerif})
	mSerif := fsReal.Metrics(Style{Size: 16, Family: FontSerif})
	_ = mSans
	_ = mSerif
	switch runtime.GOOS {
	case "darwin":
		fsReal.mu.Lock()
		discovered := fsReal.serifDiscovered && len(fsReal.serif) > 0
		fsReal.mu.Unlock()
		if !discovered {
			t.Error("darwin FontSerif metrics did not lazily discover serif font")
		}
		pSerif := fsReal.Layout("Times", Style{Size: 16, Family: FontSerif}, LayoutOptions{})
		fsReal.mu.Lock()
		serifFam := fsReal.faces[pSerif.Lines[0].Glyphs[0].Face-1].family
		fsReal.mu.Unlock()
		if serifFam == "Go" || serifFam == "" {
			t.Errorf("darwin FontSerif picked unexpected family %q", serifFam)
		} else {
			t.Logf("darwin FontSerif lazily resolved to %q", serifFam)
		}
		pHelv := fsReal.Layout("Helvetica", Style{Size: 16, Family: "Helvetica"}, LayoutOptions{})
		fsReal.mu.Lock()
		fam := fsReal.faces[pHelv.Lines[0].Glyphs[0].Face-1].family
		fsReal.mu.Unlock()
		if !strings.EqualFold(fam, "Helvetica") {
			t.Errorf("macOS lookup(\"Helvetica\") picked %q", fam)
		}
		// Ensure unknown family queries stay on CoreText (no directory fallback scan)
		// and return fast misses. Take the best of three distinct uncached names so a
		// single cross-process fontd XPC scheduling hiccup on busy CI runners does not
		// cause a false failure, while any regression to full-library enumeration still
		// fails every sample.
		fsReal.Layout("missing", Style{Size: 16, Family: "NonExistentAmbiFontXYZ_99999"}, LayoutOptions{})
		fsReal.mu.Lock()
		fallbackTriggered := fsReal.sysFallbackDone
		negCached, hasNeg := fsReal.sysFamilies["nonexistentambifontxyz_99999"]
		fsReal.mu.Unlock()
		if fallbackTriggered {
			t.Error("macOS unknown family query unexpectedly triggered fallback directory scan")
		}
		if !hasNeg || len(negCached.faces) != 0 {
			t.Errorf("macOS unknown family negative cache missing or non-empty: ok=%v faces=%d", hasNeg, len(negCached.faces))
		}
		var bestMiss time.Duration
		for i := range 3 {
			name := fmt.Sprintf("NonExistentAmbiFontXYZ_99999_%d", i)
			t0 := time.Now()
			cands, avail := lookupSystemFamily(name)
			dt := time.Since(t0)
			if !avail || len(cands) != 0 {
				t.Errorf("macOS unknown family query %q: avail=%v len=%d", name, avail, len(cands))
			}
			if i == 0 || dt < bestMiss {
				bestMiss = dt
			}
		}
		if bestMiss > 50*time.Millisecond {
			t.Errorf("macOS unknown family query too slow (best of 3): %v", bestMiss)
		}
	case "linux":
		if _, avail := lookupSystemFamily(""); avail {
			pDJ := fsReal.Layout("DejaVu", Style{Size: 16, Family: "DejaVu Sans"}, LayoutOptions{})
			fsReal.mu.Lock()
			fam := fsReal.faces[pDJ.Lines[0].Glyphs[0].Face-1].family
			fsReal.mu.Unlock()
			t.Logf("linux DejaVu Sans resolved to %q", fam)
		}
	case "windows":
		pWin := fsReal.Layout("Arial", Style{Size: 16, Family: "Arial"}, LayoutOptions{})
		fsReal.mu.Lock()
		fam := fsReal.faces[pWin.Lines[0].Glyphs[0].Face-1].family
		fsReal.mu.Unlock()
		if !strings.EqualFold(fam, "Arial") {
			t.Errorf("windows lookup(\"Arial\") picked %q", fam)
		}
	}
}

func TestConcurrentRegisterFontLRUEvictionAndGlyphRasterizer(t *testing.T) {
	fs := newGoFS(t)
	varData := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16:    "ConcVar",
		weight:    400,
		extraTabs: map[string][]byte{"fvar": buildFvarTable(100, 400, 900, 12, 17, 96)},
	})
	colr, cpal := testColorTables(0, 36, 37)
	colData := cloneSFNTWithOverrides(t, testColorFont(t, colr, cpal), fontOverride{name16: "ConcColor", weight: 400})

	if _, err := fs.RegisterFont(varData); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.RegisterFont(colData); err != nil {
		t.Fatal(err)
	}

	rast := fs.NewGlyphRasterizer()
	stop := make(chan struct{})
	var wg sync.WaitGroup

	// Lock-free render-thread goroutine: continuously calls IsColorFace, ColorFormat, RasterizeGlyph.
	wg.Add(1)
	go func() {
		defer wg.Done()
		var id uint32 = 1
		for {
			select {
			case <-stop:
				return
			default:
				_ = fs.IsColorFace(id)
				_ = fs.ColorFormat(id)
				_, _, _, _ = rast.RasterizeGlyph(scene.GlyphKey{Face: id, Glyph: 36, Size: 24, SubX: 0})
				id++
				if id > 96 {
					id = 1
				}
				// Yield so single-threaded cooperative runtimes (js/wasm) can
				// run the mutator goroutines and wake the stop timer.
				runtime.Gosched()
			}
		}
	}()

	// Mutator goroutine 1: churns 45 distinct optical sizes (> 32 LRU cap) to force constant evictions.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 90 {
			sz := float32(18) + float32(i%45)*0.5
			_ = fs.Layout("ConcTest", Style{Size: sz, Family: "ConcVar"}, LayoutOptions{})
		}
	}()

	// Mutator goroutine 2: registers new & replacement fonts dynamically while rendering.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 8 {
			d := cloneSFNTWithOverrides(t, gomedium.TTF, fontOverride{
				name16: "ConcVar",
				weight: 400,
			})
			_, _ = fs.RegisterFont(d)
			if i%2 == 0 {
				dCol := cloneSFNTWithOverrides(t, testColorFont(t, colr, cpal), fontOverride{
					name16: fmt.Sprintf("DynCol%d", i),
					weight: 400,
				})
				_, _ = fs.RegisterFont(dCol)
			}
			_ = fs.Generation()
		}
	}()

	time.Sleep(30 * time.Millisecond)
	close(stop)
	wg.Wait()
}

func BenchmarkLayoutHitFamily(b *testing.B) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		b.Fatal(err)
	}
	defer fs.Close()
	st := Style{Size: 16, Family: FormatFamilies("Inter", FontSansSerif)}
	_ = fs.Layout("Hello world, benchmark cache hit", st, LayoutOptions{})
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = fs.Layout("Hello world, benchmark cache hit", st, LayoutOptions{})
	}
}

func BenchmarkLayoutMissFamily(b *testing.B) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		b.Fatal(err)
	}
	defer fs.Close()
	st := Style{Size: 16, Family: FormatFamilies("Missing", FontSansSerif)}
	strs := make([]string, 64)
	for i := range strs {
		strs[i] = fmt.Sprintf("Family layout miss sample line #%d", i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	i := 0
	for b.Loop() {
		_ = fs.Layout(strs[i%len(strs)], st, LayoutOptions{})
		i++
	}
}

func BenchmarkFamilyChain(b *testing.B) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		b.Fatal(err)
	}
	defer fs.Close()
	fam := FormatFamilies("MissingOne", "MissingTwo", FontSansSerif)
	ck := chainKey{w: WeightRegular, family: fam}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		fs.mu.Lock()
		delete(fs.chains, ck)
		_ = fs.chainFor(WeightRegular, fam, false, "")
		fs.mu.Unlock()
	}
}

func BenchmarkRegisterFont(b *testing.B) {
	arabicData, err := os.ReadFile(filepath.Join("testdata", "NotoSansArabic-subset.ttf"))
	if err != nil {
		b.Fatal(err)
	}
	fs, err := NewFontSystem(Options{})
	if err != nil {
		b.Fatal(err)
	}
	defer fs.Close()
	fs.mu.Lock()
	baseFaces := len(fs.faces)
	baseNextFaceID := fs.nextFaceID
	baseSFNT := fs.sfntFaceCount
	fs.mu.Unlock()

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		b.StopTimer()
		fs.mu.Lock()
		for _, rec := range fs.faces[baseFaces:] {
			if rec != nil {
				delete(fs.recs, recKey{rec.path, rec.index, rec.wght, rec.opsz, rec.oblique, rec.syntheticBold})
			}
		}
		fs.faces = fs.faces[:baseFaces]
		fs.nextFaceID = baseNextFaceID
		fs.sfntFaceCount = baseSFNT
		fs.nextAppID = 0
		clear(fs.appFamilies)
		clear(fs.registeredBlobs)
		clear(fs.chains)
		fs.mu.Unlock()
		b.StartTimer()

		if _, err := fs.RegisterFont(goregular.TTF); err != nil {
			b.Fatal(err)
		}
		if _, err := fs.RegisterFont(arabicData); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSystemFamilyIndex(b *testing.B) {
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		b.Fatal(err)
	}
	defer fs.Close()
	if !fs.system {
		b.Skip("requires system fonts")
	}
	target := "Helvetica"
	if runtime.GOOS == "linux" {
		target = "DejaVu Sans"
	} else if runtime.GOOS == "windows" {
		target = "Arial"
	}
	canon := strings.ToLower(target)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		fs.mu.Lock()
		delete(fs.sysFamilies, canon)
		_ = fs.resolveSystemFamily(canon)
		fs.mu.Unlock()
	}
}

func TestNaNAndInfSafety(t *testing.T) {
	if got := quantizeHalfPt(math.NaN()); got != 0 {
		t.Fatalf("quantizeHalfPt(NaN) = %v, want 0", got)
	}
	if got := quantizeHalfPt(-10); got != 0 {
		t.Fatalf("quantizeHalfPt(-10) = %v, want 0", got)
	}
	if got := quantizeHalfPt(math.Inf(1)); got != math.MaxFloat32 {
		t.Fatalf("quantizeHalfPt(+Inf) = %v, want MaxFloat32", got)
	}
	normInf := (Style{Size: 16, Scale: float32(math.Inf(1))}).normalize()
	if normInf.Scale != 1 {
		t.Fatalf("normalize(+Inf Scale) = %v, want 1", normInf.Scale)
	}
	normNaN := (Style{Size: float32(math.NaN()), Scale: float32(math.NaN())}).normalize()
	if normNaN.Size != 0 || normNaN.Scale != 1 {
		t.Fatalf("normalize(NaN) = %+v", normNaN)
	}

	fs := newGoFS(t)
	varData := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16:    "NaNVar",
		weight:    400,
		extraTabs: map[string][]byte{"fvar": buildFvarTable(100, 400, 900, 12, 17, 96)},
	})
	if _, err := fs.RegisterFont(varData); err != nil {
		t.Fatal(err)
	}
	fs.mu.Lock()
	vr := fs.appFamilies["nanvar"][3]
	beforeFaces := len(fs.faces)
	if got := fs.instance(vr, math.NaN()); got != vr {
		fs.mu.Unlock()
		t.Fatalf("instance(NaN) = %+v, want origin %+v", got, vr)
	}
	if got := fs.instance(vr, 0); got != vr {
		fs.mu.Unlock()
		t.Fatalf("instance(0) = %+v, want origin %+v", got, vr)
	}
	if len(fs.faces) != beforeFaces || vr.inst.len() != 0 {
		fs.mu.Unlock()
		t.Fatalf("NaN/0 instance allocated: faces=%d/%d inst=%d", len(fs.faces), beforeFaces, vr.inst.len())
	}
	fsCT := fs
	fsCT.coreText = true
	baseCh := fsCT.chainForSize(WeightRegular, "nanvar", false, "", math.NaN())
	if baseCh.key.query != 0 {
		fsCT.mu.Unlock()
		t.Fatalf("chainForSize(NaN) query = %v, want 0", baseCh.key.query)
	}
	fs.mu.Unlock()
}

func TestHighBitFaceIDNoPanic(t *testing.T) {
	fs := newGoFS(t)
	rast := fs.NewGlyphRasterizer()
	for _, highID := range []uint32{math.MaxUint32, 0x80000001, math.MaxUint32 - 10} {
		if cf := fs.ColorFormat(highID); cf != NoColor {
			t.Fatalf("ColorFormat(%#x) = %v, want NoColor", highID, cf)
		}
		if fs.IsColorFace(highID) {
			t.Fatalf("IsColorFace(%#x) = true, want false", highID)
		}
		if cg, ok := fs.ColorGlyph(highID, 1, 16); ok || cg.Image != nil {
			t.Fatalf("ColorGlyph(%#x) = (%+v, %v), want zero", highID, cg, ok)
		}
		if ls := fs.GlyphLayers(highID, 1); ls != nil {
			t.Fatalf("GlyphLayers(%#x) = %v, want nil", highID, ls)
		}
		if highID != IconFace {
			if m, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: highID, Glyph: 1, Size: 16}); ok || m != nil {
				t.Fatalf("FontSystem.RasterizeGlyph(%#x) ok=%v", highID, ok)
			}
			if m, _, _, ok := rast.RasterizeGlyph(scene.GlyphKey{Face: highID, Glyph: 1, Size: 16}); ok || m != nil {
				t.Fatalf("GlyphRasterizer.RasterizeGlyph(%#x) ok=%v", highID, ok)
			}
		} else {
			_, _, _, _ = fs.RasterizeGlyph(scene.GlyphKey{Face: highID, Glyph: 1, Size: 16})
			_, _, _, _ = rast.RasterizeGlyph(scene.GlyphKey{Face: highID, Glyph: 1, Size: 16})
		}
	}
	var nilColr *colrTable
	if nilColr.glyphLayers(1) != nil {
		t.Fatal("(*colrTable)(nil).glyphLayers returned non-nil")
	}
}

func TestSystemDiscoveryColorEmojiAndColorFallback(t *testing.T) {
	colr, cpal := testColorTables(0, 36, 37)
	colBytes := cloneSFNTWithOverrides(t, testColorFont(t, colr, cpal), fontOverride{
		name16: "SysColorLayers",
		weight: 400,
	})
	dir := t.TempDir()
	colPath := filepath.Join(dir, "syscolor.ttf")
	if err := os.WriteFile(colPath, colBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. resolveSystemFamily must detect color format, publish colorFormatTable,
	//    exempt from syntheticBold on WeightBold, and populate COLR layers cleanly.
	fs := newGoFS(t)
	fs.system = true
	fs.lookupSysFamily = func(fam string) ([]sysFontCandidate, bool) {
		if fam == "syscolorlayers" {
			return []sysFontCandidate{{path: colPath, index: 0, family: "SysColorLayers"}}, true
		}
		return nil, true
	}
	fs.mu.Lock()
	recs := fs.resolveSystemFamily("syscolorlayers")
	ch := fs.chainFor(WeightBold, "syscolorlayers", false, "")
	fs.mu.Unlock()
	if len(recs) != 1 || recs[0].color != ColorLayers {
		t.Fatalf("resolveSystemFamily color = %+v, want ColorLayers", recs)
	}
	if fs.ColorFormat(recs[0].id) != ColorLayers || !fs.IsColorFace(recs[0].id) {
		t.Fatalf("colorTable missing ColorLayers for resolved sys family id=%d", recs[0].id)
	}
	if ch.faces[0].syntheticBold {
		t.Fatal("color system family incorrectly got syntheticBold on WeightBold")
	}
	// Load first as NoColor on same fontKey, then load ColorLayers -> COLR must still parse!
	noColRec := fs.register(&faceRec{family: "PlainAlias", weight: WeightRegular, path: colPath, index: 0, oblique: true})
	fs.mu.Lock()
	_ = fs.load(noColRec)
	fs.mu.Unlock()
	if ls := fs.GlyphLayers(recs[0].id, 36); len(ls) != 2 {
		t.Fatalf("GlyphLayers after NoColor share = %+v, want 2 layers", ls)
	}

	// 2. Bounded directory fallback scan (lookup available == false) must detect color format too.
	fsWalk := newGoFS(t)
	fsWalk.system = true
	fsWalk.lookupSysFamily = func(string) ([]sysFontCandidate, bool) { return nil, false }
	fsWalk.fallbackDirs = []string{dir}
	fsWalk.mu.Lock()
	walkRecs := fsWalk.resolveSystemFamily("syscolorlayers")
	fsWalk.mu.Unlock()
	if len(walkRecs) == 0 || !fsWalk.IsColorFace(walkRecs[0].id) || fsWalk.ColorFormat(walkRecs[0].id) != ColorLayers {
		t.Fatalf("fallback scan color detection failed: recs=%+v", walkRecs)
	}

	// 3. CBDT discovery simulation (Linux path where colrEmoji == false) publishes ColorBitmap.
	cbdtBytes := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16:    "Noto Color Emoji",
		weight:    400,
		extraTabs: map[string][]byte{"CBDT": []byte("CBDT")},
	})
	emDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(emDir, "NotoColorEmoji.ttf"), cbdtBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	fsLinuxEm := newGoFS(t)
	fsLinuxEm.discoverWith(linuxFonts(), walkFinder([]string{emDir}))
	if len(fsLinuxEm.emoji) != 1 || fsLinuxEm.ColorFormat(fsLinuxEm.emoji[0].id) != ColorBitmap || !fsLinuxEm.IsColorFace(fsLinuxEm.emoji[0].id) {
		t.Fatalf("Linux CBDT emoji not published to colorTable: %+v", fsLinuxEm.emoji)
	}
}

func TestCoreTextAndOutlineParseIsolation(t *testing.T) {
	// Verify that cached shaping-only parse (ct != nil) and outline parse (ct == nil)
	// for the same (path, index) stay isolated and outline extents remain available.
	dir := t.TempDir()
	path := filepath.Join(dir, "shared.ttf")
	if err := os.WriteFile(path, goregular.TTF, 0o644); err != nil {
		t.Fatal(err)
	}
	fs := newGoFS(t)
	k := fontKey{path: path, index: 0}
	rShape := fs.register(&faceRec{family: "Shared", weight: WeightRegular, path: path, index: 0})
	fs.mu.Lock()
	ftShape, _, _ := parseFontWithTemp(rShape, nil)
	fs.fonts[k] = &parsedFont{shapingFt: ftShape}
	fs.mu.Unlock()

	rOutline := fs.register(&faceRec{family: "Shared", weight: WeightRegular, path: path, index: 0, oblique: true})
	fs.mu.Lock()
	faceOut := fs.load(rOutline)
	fs.mu.Unlock()
	if faceOut == nil {
		t.Fatalf("outline load failed: %v", rOutline.err)
	}
	if _, ok := faceOut.GlyphExtents(36); !ok {
		t.Fatal("outline parse reused shaping-only entry and lost GlyphExtents")
	}
}

func buildFvarWithNamedInstances(wmin, wdef, wmax float32, instances []struct {
	nameID uint16
	psID   uint16
	val    float32
}) []byte {
	hdrSize := 16
	axisSize := 20
	instSize := 4 + 4 + 2 // flags+subfam + 1 axis + psNameID
	out := make([]byte, hdrSize+axisSize+len(instances)*instSize)
	be := binary.BigEndian
	be.PutUint16(out[0:], 1)
	be.PutUint16(out[2:], 0)
	be.PutUint16(out[4:], uint16(hdrSize))
	be.PutUint16(out[6:], 2)
	be.PutUint16(out[8:], 1)
	be.PutUint16(out[10:], uint16(axisSize))
	be.PutUint16(out[12:], uint16(len(instances)))
	be.PutUint16(out[14:], uint16(instSize))

	ab := out[hdrSize:]
	copy(ab[0:4], "wght")
	be.PutUint32(ab[4:], fixed1616(wmin))
	be.PutUint32(ab[8:], fixed1616(wdef))
	be.PutUint32(ab[12:], fixed1616(wmax))
	be.PutUint16(ab[16:], 0)
	be.PutUint16(ab[18:], 256)

	for i, inst := range instances {
		ib := out[hdrSize+axisSize+i*instSize:]
		be.PutUint16(ib[0:], inst.nameID)
		be.PutUint16(ib[2:], 0)
		be.PutUint32(ib[4:], fixed1616(inst.val))
		be.PutUint16(ib[8:], inst.psID)
	}
	return out
}

func TestMultiFaceVariableTTCDecoupling(t *testing.T) {
	// Face 0 is a variable font with 3 named instances (so CoreText emits multiple
	// descriptors for face 0); Face 1 is a static family ("TTCFamTwo"). On macOS,
	// CT descriptor indices differ from OpenType TTC indices, so opening TTCFamTwo
	// must resolve to its matching PostScript name rather than descs[1].
	f0 := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16: "TTCFamOne",
		psName: "TTCFamOne-Regular",
		weight: 400,
		extraNames: []struct {
			id  uint16
			str string
		}{
			{257, "Light"},
			{258, "TTCFamOne-Light"},
			{259, "Regular"},
			{260, "TTCFamOne-Regular"},
			{261, "Bold"},
			{262, "TTCFamOne-Bold"},
		},
		extraTabs: map[string][]byte{
			"fvar": buildFvarWithNamedInstances(300, 400, 700, []struct {
				nameID uint16
				psID   uint16
				val    float32
			}{
				{257, 258, 300},
				{259, 260, 400},
				{261, 262, 700},
			}),
		},
	})
	f1 := cloneSFNTWithOverrides(t, gomedium.TTF, fontOverride{
		name16: "TTCFamTwo",
		psName: "TTCFamTwo-Regular",
		weight: 500,
	})
	ttc := buildTestTTC(t, f0, f1)

	fs, err := NewFontSystem(Options{System: runtime.GOOS == "darwin"})
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	fams, err := fs.RegisterFont(ttc)
	if err != nil {
		t.Fatalf("RegisterFont multi-face var TTC: %v", err)
	}
	if !slices.Equal(fams, []string{"TTCFamOne", "TTCFamTwo"}) {
		t.Fatalf("TTC fams = %v, want [TTCFamOne TTCFamTwo]", fams)
	}
	p2 := fs.Layout("Hello", Style{Size: 20, Family: "ttcfamtwo"}, LayoutOptions{})
	if len(p2.Lines) != 1 || len(p2.Lines[0].Glyphs) != 5 {
		t.Fatalf("TTCFamTwo layout failed: %+v", p2.Lines)
	}
	fs.mu.Lock()
	r2 := fs.faces[p2.Lines[0].Glyphs[0].Face-1]
	fs.mu.Unlock()
	if r2.family != "TTCFamTwo" || r2.index != 1 || r2.psName != "TTCFamTwo-Regular" {
		t.Fatalf("wrong face resolved for TTCFamTwo: %+v", r2)
	}
}

func TestRegisterFontFSEqualSizeMultiFaceTTCDedup(t *testing.T) {
	// Construct two equal-length 2-face TTCs with identical head/mid/tail 256B
	// windows so both hash into the exact same dedup fingerprint bucket while
	// Face 1 defines distinct families ("CollFamOneA" vs "CollFamOneB").
	midPad := bytes.Repeat([]byte{0x42}, 4096)
	tailPad := bytes.Repeat([]byte{0x2a}, 512)

	f0 := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16:    "CollBaseFam",
		psName:    "CollBaseFam-Regular",
		weight:    400,
		extraTabs: map[string][]byte{"zzz0": midPad},
	})
	f1A := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16:    "CollFamOneA",
		psName:    "CollFamOneA-Regular",
		weight:    400,
		extraTabs: map[string][]byte{"zzzz": tailPad},
	})
	f1B := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16:    "CollFamOneB",
		psName:    "CollFamOneB-Regular",
		weight:    400,
		extraTabs: map[string][]byte{"zzzz": tailPad},
	})
	ttcA := buildTestTTC(t, f0, f1A)
	ttcB := buildTestTTC(t, f0, f1B)
	if len(ttcA) != len(ttcB) {
		t.Fatalf("test setup error: len(ttcA)=%d != len(ttcB)=%d", len(ttcA), len(ttcB))
	}
	if fingerprintFontBytes(ttcA) != fingerprintFontBytes(ttcB) {
		t.Fatal("test setup error: ttcA and ttcB did not collide on fingerprint bucket")
	}

	// 1. Register both colliding TTCs via value-type fstest.MapFS (non-comparable
	// map FS must not panic in sameFS).
	fs := newGoFS(t)
	mfs := fstest.MapFS{
		"a.ttc": &fstest.MapFile{Data: ttcA},
		"b.ttc": &fstest.MapFile{Data: ttcB},
	}
	fams, err := fs.RegisterFontFS(mfs, "*.ttc")
	if err != nil {
		t.Fatalf("RegisterFontFS colliding TTCs: %v", err)
	}
	for _, want := range []string{"CollBaseFam", "CollFamOneA", "CollFamOneB"} {
		if !slices.Contains(fams, want) {
			t.Fatalf("missing family %q in %v (bucket collision wrongly dropped distinct TTC)", want, fams)
		}
		p := fs.Layout("Hello", Style{Size: 18, Family: want}, LayoutOptions{})
		if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 5 {
			t.Fatalf("layout failed for %q: %+v", want, p.Lines)
		}
	}

	// "b.ttc" was registered after "a.ttc" and shares Face 0 ("CollBaseFam"), so "b.ttc"
	// is currently active on both CollBaseFam and CollFamOneB: re-registering "b.ttc" is
	// idempotent, whereas re-registering "a.ttc" reactivates "a.ttc" on CollBaseFam.
	g0 := fs.Generation()
	if dupFams, err := fs.RegisterFontFS(mfs, "b.ttc"); err != nil || !slices.Contains(dupFams, "CollFamOneB") || fs.Generation() != g0 {
		t.Fatalf("unchanged MapFS re-registration of active b.ttc changed gen (%d -> %d) or families (%v, err=%v)", g0, fs.Generation(), dupFams, err)
	}

	// 2. Re-registering a.ttc reactivates its CollBaseFam ownership (gen +1); then a
	// different path with byte-identical ttcA is deduplicated cleanly (gen unchanged).
	if reactFams, err := fs.RegisterFontFS(mfs, "a.ttc"); err != nil || !slices.Contains(reactFams, "CollFamOneA") || fs.Generation() != g0+1 {
		t.Fatalf("reactivating a.ttc failed: fams=%v gen=%d->%d err=%v", reactFams, g0, fs.Generation(), err)
	}
	g1 := fs.Generation()
	mfs["a_copy.ttc"] = &fstest.MapFile{Data: slices.Clone(ttcA)}
	if copyFams, err := fs.RegisterFontFS(mfs, "a_copy.ttc"); err != nil || !slices.Contains(copyFams, "CollFamOneA") || fs.Generation() != g1 {
		t.Fatalf("byte-identical copy at new path changed gen (%d -> %d): fams=%v err=%v", g1, fs.Generation(), copyFams, err)
	}

	// 3. In-place overwrite at same path (even with equal zero ModTime) detects metadata change.
	mfs["b.ttc"].Data = buildTestTTC(t, f0, cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16:    "CollFamOneC",
		psName:    "CollFamOneC-Regular",
		weight:    400,
		extraTabs: map[string][]byte{"zzzz": tailPad},
	}))
	overFams, err := fs.RegisterFontFS(mfs, "b.ttc")
	if err != nil || !slices.Contains(overFams, "CollFamOneC") || fs.Generation() != g1+1 {
		t.Fatalf("same-path metadata overwrite not detected: fams=%v gen=%d->%d err=%v", overFams, g1, fs.Generation(), err)
	}

	// 4. Non-zero ModTime change on same path invalidates dedup cache immediately.
	t1 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	mfs["m.ttc"] = &fstest.MapFile{Data: ttcA, ModTime: t1}
	fsMod := newGoFS(t)
	if _, err := fsMod.RegisterFontFS(mfs, "m.ttc"); err != nil {
		t.Fatal(err)
	}
	gMod := fsMod.Generation()
	mfs["m.ttc"] = &fstest.MapFile{Data: ttcB, ModTime: t1.Add(time.Second)}
	famsMod, err := fsMod.RegisterFontFS(mfs, "m.ttc")
	if err != nil || !slices.Contains(famsMod, "CollFamOneB") || fsMod.Generation() != gMod+1 {
		t.Fatalf("ModTime change did not invalidate cache: fams=%v gen=%d->%d err=%v", famsMod, gMod, fsMod.Generation(), err)
	}

	// 5. Cross-path RegisterFont(bytes) <-> RegisterFontFS(ReaderAt) bucket collision & dedup.
	fsCross := newGoFS(t)
	if _, err := fsCross.RegisterFont(ttcA); err != nil {
		t.Fatal(err)
	}
	gCross := fsCross.Generation()
	crossFS := fstest.MapFS{
		"same.ttc": &fstest.MapFile{Data: slices.Clone(ttcA)},
		"diff.ttc": &fstest.MapFile{Data: ttcB},
	}
	if got, err := fsCross.RegisterFontFS(crossFS, "same.ttc"); err != nil || !slices.Contains(got, "CollFamOneA") || fsCross.Generation() != gCross {
		t.Fatalf("RegisterFont -> RegisterFontFS same-bytes should dedup: got=%v gen=%d->%d err=%v", got, gCross, fsCross.Generation(), err)
	}
	if got, err := fsCross.RegisterFontFS(crossFS, "diff.ttc"); err != nil || !slices.Contains(got, "CollFamOneB") || fsCross.Generation() != gCross+1 {
		t.Fatalf("RegisterFont -> RegisterFontFS bucket-collision should register diff.ttc: got=%v gen=%d->%d err=%v", got, gCross, fsCross.Generation(), err)
	}
	if _, err := fsCross.RegisterFont(ttcB); err != nil || fsCross.Generation() != gCross+1 {
		t.Fatalf("RegisterFontFS -> RegisterFont same-bytes should dedup: gen=%d err=%v", fsCross.Generation(), err)
	}

	// RegisterFontFS first, then RegisterFont with same-bucket DIFFERENT bytes must miss
	// streamEqualFSBytes and register cleanly.
	fsCrossRev := newGoFS(t)
	if _, err := fsCrossRev.RegisterFontFS(fstest.MapFS{"a.ttc": &fstest.MapFile{Data: ttcA}}, "a.ttc"); err != nil {
		t.Fatal(err)
	}
	gRev := fsCrossRev.Generation()
	if got, err := fsCrossRev.RegisterFont(ttcB); err != nil || !slices.Contains(got, "CollFamOneB") || fsCrossRev.Generation() != gRev+1 {
		t.Fatalf("RegisterFontFS -> RegisterFont bucket-collision should register ttcB: got=%v gen=%d->%d err=%v", got, gRev, fsCrossRev.Generation(), err)
	}
	if got, err := fsCrossRev.RegisterFont(ttcB); err != nil || !slices.Contains(got, "CollFamOneB") || fsCrossRev.Generation() != gRev+1 {
		t.Fatalf("repeat RegisterFont(ttcB) should dedup: got=%v gen=%d->%d err=%v", got, gRev+1, fsCrossRev.Generation(), err)
	}
}

type wrapFS struct{ iofs.FS }

func makeCollidingDualTTCs(t *testing.T) (ttcA, ttcB []byte) {
	t.Helper()
	midPad := bytes.Repeat([]byte{0x42}, 4096)
	tailPad := bytes.Repeat([]byte{0x2a}, 512)
	f0 := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16:    "CollBaseFam",
		psName:    "CollBaseFam-Regular",
		weight:    400,
		extraTabs: map[string][]byte{"zzz0": midPad},
	})
	f1A := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16:    "CollFamOneA",
		psName:    "CollFamOneA-Regular",
		weight:    400,
		extraTabs: map[string][]byte{"zzzz": tailPad},
	})
	f1B := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16:    "CollFamOneB",
		psName:    "CollFamOneB-Regular",
		weight:    400,
		extraTabs: map[string][]byte{"zzzz": tailPad},
	})
	ttcA = buildTestTTC(t, f0, f1A)
	ttcB = buildTestTTC(t, f0, f1B)
	if len(ttcA) != len(ttcB) || fingerprintFontBytes(ttcA) != fingerprintFontBytes(ttcB) {
		t.Fatalf("expected equal-size colliding TTCs")
	}
	return ttcA, ttcB
}

func TestRegisterFontFSWrapFSZeroPanic(t *testing.T) {
	ttcA, ttcB := makeCollidingDualTTCs(t)
	mfsSame := fstest.MapFS{"a.ttc": &fstest.MapFile{Data: ttcA}}
	mfsDiff := fstest.MapFS{"a.ttc": &fstest.MapFile{Data: ttcB}}

	fs := newGoFS(t)
	w1 := wrapFS{mfsSame}
	w2 := wrapFS{mfsSame}
	wDiff := wrapFS{mfsDiff}

	fams1, err := fs.RegisterFontFS(w1, "a.ttc")
	if err != nil || !slices.Contains(fams1, "CollFamOneA") {
		t.Fatalf("w1 RegisterFontFS failed: fams=%v err=%v", fams1, err)
	}
	g1 := fs.Generation()

	// Comparing two value wrappers over uncomparable fstest.MapFS must never panic
	// and must deduplicate identical content cleanly.
	fams2, err := fs.RegisterFontFS(w2, "a.ttc")
	if err != nil || !slices.Contains(fams2, "CollFamOneA") || fs.Generation() != g1 {
		t.Fatalf("w2 RegisterFontFS dedup failed: fams=%v gen=%d->%d err=%v", fams2, g1, fs.Generation(), err)
	}

	// Wrapper over different underlying MapFS at identical path & bucket must distinguish
	// and register CollFamOneB cleanly without panicking.
	fams3, err := fs.RegisterFontFS(wDiff, "a.ttc")
	if err != nil || !slices.Contains(fams3, "CollFamOneB") || fs.Generation() != g1+1 {
		t.Fatalf("wDiff RegisterFontFS failed: fams=%v gen=%d->%d err=%v", fams3, g1, fs.Generation(), err)
	}
}

func TestRegisterFontFSHotOverwriteAndCrossPathSafety(t *testing.T) {
	ttcA, ttcB := makeCollidingDualTTCs(t)
	t0 := time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)

	// Path A: hot overwrite + re-register m.ttc replaces stale bucket entry in place,
	// so subsequent RegisterFont(ttcB) and RegisterFontFS(mfs, "m_copy.ttc") stay on
	// CollFamOneB and never resurrect stale CollFamOneA.
	mfsA := fstest.MapFS{"m.ttc": &fstest.MapFile{Data: ttcA, ModTime: t0}}
	fsA := newGoFS(t)
	if fams, err := fsA.RegisterFontFS(mfsA, "m.ttc"); err != nil || !slices.Contains(fams, "CollFamOneA") {
		t.Fatalf("Path A initial registration failed: %v %v", fams, err)
	}
	mfsA["m.ttc"] = &fstest.MapFile{Data: ttcB, ModTime: t1}
	if fams, err := fsA.RegisterFontFS(mfsA, "m.ttc"); err != nil || !slices.Contains(fams, "CollFamOneB") {
		t.Fatalf("Path A hot re-registration failed: %v %v", fams, err)
	}
	gA := fsA.Generation()
	if got, err := fsA.RegisterFont(ttcB); err != nil || slices.Contains(got, "CollFamOneA") || !slices.Contains(got, "CollFamOneB") || fsA.Generation() != gA {
		t.Fatalf("Path A RegisterFont(ttcB) hit stale entry or bumped gen: got=%v gen=%d->%d err=%v", got, gA, fsA.Generation(), err)
	}
	mfsA["m_copy.ttc"] = &fstest.MapFile{Data: slices.Clone(ttcB), ModTime: t1}
	if got, err := fsA.RegisterFontFS(mfsA, "m_copy.ttc"); err != nil || slices.Contains(got, "CollFamOneA") || !slices.Contains(got, "CollFamOneB") || fsA.Generation() != gA {
		t.Fatalf("Path A m_copy.ttc hit stale entry or bumped gen: got=%v gen=%d->%d err=%v", got, gA, fsA.Generation(), err)
	}

	// Path B1 (ModTime changes): overwrite a.ttc in-place WITHOUT re-registering a.ttc,
	// then call RegisterFont(ttcB) or RegisterFontFS(mfs, "b.ttc"). Neither may swallow CollFamOneB.
	for _, viaBytes := range []bool{true, false} {
		mfsB := fstest.MapFS{"a.ttc": &fstest.MapFile{Data: ttcA, ModTime: t0}}
		fsB := newGoFS(t)
		if _, err := fsB.RegisterFontFS(mfsB, "a.ttc"); err != nil {
			t.Fatal(err)
		}
		gB := fsB.Generation()
		mfsB["a.ttc"] = &fstest.MapFile{Data: ttcB, ModTime: t1}
		var got []string
		var err error
		if viaBytes {
			got, err = fsB.RegisterFont(ttcB)
		} else {
			mfsB["b.ttc"] = &fstest.MapFile{Data: ttcB, ModTime: t1}
			got, err = fsB.RegisterFontFS(mfsB, "b.ttc")
		}
		if err != nil || slices.Contains(got, "CollFamOneA") || !slices.Contains(got, "CollFamOneB") || fsB.Generation() != gB+1 {
			t.Fatalf("Path B1 (viaBytes=%v): swallowed CollFamOneB: got=%v gen=%d->%d err=%v", viaBytes, got, gB, fsB.Generation(), err)
		}
		p := fsB.Layout("Hi", Style{Size: 18, Family: "CollFamOneB"}, LayoutOptions{})
		if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 2 {
			t.Fatalf("Path B1 layout CollFamOneB failed: %+v", p.Lines)
		}
	}

	// Path B2 (zero ModTime unchanged): overwrite a.ttc in-place keeping zero ModTime,
	// without re-registering a.ttc. metaDigest guard must reject stale blob and register CollFamOneB.
	for _, viaBytes := range []bool{true, false} {
		mfsZ := fstest.MapFS{"a.ttc": &fstest.MapFile{Data: ttcA}}
		fsZ := newGoFS(t)
		if _, err := fsZ.RegisterFontFS(mfsZ, "a.ttc"); err != nil {
			t.Fatal(err)
		}
		gZ := fsZ.Generation()
		mfsZ["a.ttc"] = &fstest.MapFile{Data: ttcB}
		var got []string
		var err error
		if viaBytes {
			got, err = fsZ.RegisterFont(ttcB)
		} else {
			mfsZ["b.ttc"] = &fstest.MapFile{Data: ttcB}
			got, err = fsZ.RegisterFontFS(mfsZ, "b.ttc")
		}
		if err != nil || slices.Contains(got, "CollFamOneA") || !slices.Contains(got, "CollFamOneB") || fsZ.Generation() != gZ+1 {
			t.Fatalf("Path B2 zero-ModTime (viaBytes=%v): swallowed CollFamOneB: got=%v gen=%d->%d err=%v", viaBytes, got, gZ, fsZ.Generation(), err)
		}
		p := fsZ.Layout("Hi", Style{Size: 18, Family: "CollFamOneB"}, LayoutOptions{})
		if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 2 {
			t.Fatalf("Path B2 layout CollFamOneB failed: %+v", p.Lines)
		}
	}
}

func TestRegisterFontFSVersion(t *testing.T) {
	a, b := makeCollidingDualTTCs(t)
	for _, reregister := range []bool{false, true} {
		fs := newGoFS(t)
		files := fstest.MapFS{"face.ttc": {Data: a}}
		if _, err := fs.RegisterFontFS(files, "face.ttc"); err != nil {
			t.Fatal(err)
		}
		old := fs.appFamilies["collfamonea"][0]
		files["face.ttc"] = &fstest.MapFile{Data: b}
		if reregister {
			if _, err := fs.RegisterFontFS(files, "face.ttc"); err != nil {
				t.Fatal(err)
			}
			if len(fs.appFamilies["collfamonea"]) != 0 {
				t.Fatal("missing unloaded face still shadows its family")
			}
		}
		st := Style{Family: "CollFamOneA", Size: 17}
		got := fs.Layout("A", st, LayoutOptions{}).Lines[0].Glyphs[0]
		if got.Face != fs.goSans.pick(WeightRegular).id || old.face != nil || fs.rasterSpecs.get(old.id) != nil {
			t.Fatalf("reregister=%v: stale face %d loaded from another TTC, got %+v", reregister, old.id, got)
		}
		if !reregister && !errors.Is(old.err, errFontChanged) {
			t.Fatalf("expected source mismatch, got %v", old.err)
		}
		files["face.ttc"] = &fstest.MapFile{Data: a}
		if _, err := fs.RegisterFontFS(files, "face.ttc"); err != nil {
			t.Fatal(err)
		}
		if restored := fs.Layout("A", st, LayoutOptions{}).Lines[0].Glyphs[0]; restored.Face != fs.appFamilies["collfamonea"][0].id {
			t.Fatal("restored file still falls back")
		}
	}
}

func TestRegisterFontFSLoadedAndOpticalSizes(t *testing.T) {
	data := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16: "Optical", extraTabs: map[string][]byte{"fvar": buildFvarTable(100, 400, 900, 12, 17, 72)},
	})
	backends := []bool{false}
	if coreTextAvailable() {
		backends = append(backends, true)
	}
	for _, ct := range backends {
		func() {
			fs := newGoFS(t)
			defer fs.Close()
			fs.coreText = ct
			files := fstest.MapFS{"face.ttf": {Data: data}}
			if _, err := fs.RegisterFontFS(files, "face.ttf"); err != nil {
				t.Fatal(err)
			}
			faceAt := func(size float32) Glyph {
				return fs.Layout("A", Style{Family: "Optical", Size: size}, LayoutOptions{}).Lines[0].Glyphs[0]
			}
			base, sized := faceAt(17), faceAt(24)
			rec := fs.faces[base.Face-1]
			if rec.family != "Optical" || base.Face == sized.Face || rec.inst.len() != 1 {
				t.Fatalf("expected loaded base and optical instance, got %+v and %+v", base, sized)
			}
			key := scene.GlyphKey{Face: sized.Face, Glyph: sized.ID, Size: sized.Size}
			want, x, y, ok := fs.RasterizeGlyph(key)
			if !ok {
				t.Fatal("missing original ink")
			}
			files["face.ttf"] = &fstest.MapFile{Data: gomedium.TTF}
			if _, err := fs.RegisterFontFS(files, "face.ttf"); err != nil {
				t.Fatal(err)
			}
			if list := fs.appFamilies["optical"]; len(list) != 1 || list[0] != rec {
				t.Fatalf("expected only the already loaded weight, got %d faces", len(list))
			}
			if faceAt(24).Face != sized.Face || faceAt(32).Face != base.Face || rec.inst.len() != 1 {
				t.Fatal("changed file replaced an existing instance or supplied a new one")
			}
			got, ox, oy, ok := fs.NewGlyphRasterizer().RasterizeGlyph(key)
			assertRasterMatch(t, "old instance", key, got, want, ox, oy, x, y, ok, true)
		}()
	}
}

type reentrantFontFS struct {
	fstest.MapFS
	callback func()
}

func (f *reentrantFontFS) Open(name string) (iofs.File, error) {
	f.callback()
	file, err := f.MapFS.Open(name)
	if err != nil {
		return nil, err
	}
	return reentrantFontFile{file, f.callback}, nil
}

type reentrantFontFile struct {
	iofs.File
	callback func()
}

func (f reentrantFontFile) ReadAt(p []byte, off int64) (int, error) {
	f.callback()
	return f.File.(io.ReaderAt).ReadAt(p, off)
}

func (f reentrantFontFile) Close() error {
	f.callback()
	return f.File.Close()
}

func TestRegisterFontFSReentry(t *testing.T) {
	data := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "Reentrant"})
	override := cloneSFNTWithOverrides(t, gomedium.TTF, fontOverride{name16: "Reentrant", weight: 400})
	for _, blocks := range []bool{false, true} {
		fs := newGoFS(t)
		replace := false
		files := &reentrantFontFS{MapFS: fstest.MapFS{"a.ttf": {Data: data}, "b.ttf": {Data: data}}}
		files.callback = func() {
			// Fail immediately rather than hanging on a recursive mutex.
			if !fs.mu.TryLock() {
				t.Fatal("filesystem called with the font mutex held")
			}
			fs.mu.Unlock()
			_ = fs.Generation()
			if replace {
				replace = false
				fs.LayoutRuns("nested", []Run{{End: 6}}, Style{Size: 12}, LayoutOptions{})
				if _, err := fs.RegisterFont(override); err != nil {
					t.Fatal(err)
				}
			}
		}
		if _, err := fs.RegisterFontFS(files, "*.ttf"); err != nil {
			t.Fatal(err)
		}
		old := fs.appFamilies["reentrant"][0]
		if _, err := fs.RegisterFont(data); err != nil || old.loaded {
			t.Fatalf("expected lazy cross-source deduplication: %v", err)
		}
		replace = true
		st := Style{Size: 17}
		runs := []Run{{End: 1}, {End: 3, Family: "Reentrant"}}
		const s = "A\nB"
		var got *Paragraph
		if blocks {
			b := fs.NewBlocks(s, runs, st, LayoutOptions{})
			got, _, _ = b.Paragraph(1)
			if b.gen != fs.Generation() {
				t.Fatal("blocks still contain a stale generation")
			}
		} else {
			got = fs.LayoutRuns(s, runs, st, LayoutOptions{})
			if hot := fs.LayoutRuns(s, runs, st, LayoutOptions{}); hot != got {
				t.Fatal("reentrant call corrupted the layout key")
			}
		}
		current := fs.appFamilies["reentrant"][0]
		if replace || current == old || got.Lines[len(got.Lines)-1].Glyphs[0].Face != current.id {
			t.Fatalf("blocks=%v: stale selection after reentrant registration", blocks)
		}
	}
}

func TestRegisterFontIntraTTCShadowingIdempotent(t *testing.T) {
	// A single TTC containing two faces with identical (family, weight, width, slant):
	// Face 1 shadows Face 0 cleanly and repeated RegisterFont calls remain idempotent.
	f0 := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16: "DupTTCSlot",
		psName: "DupTTCSlot-Face0",
		weight: 400,
	})
	f1 := cloneSFNTWithOverrides(t, gomedium.TTF, fontOverride{
		name16: "DupTTCSlot",
		psName: "DupTTCSlot-Face1",
		weight: 400,
	})
	ttc := buildTestTTC(t, f0, f1)

	fs := newGoFS(t)
	fams, err := fs.RegisterFont(ttc)
	if err != nil {
		t.Fatalf("RegisterFont intra-TTC: %v", err)
	}
	if !slices.Equal(fams, []string{"DupTTCSlot"}) {
		t.Fatalf("families = %v, want [DupTTCSlot]", fams)
	}
	g1 := fs.Generation()

	p := fs.Layout("H", Style{Size: 20, Family: "DupTTCSlot"}, LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 1 {
		t.Fatalf("layout failed: %+v", p.Lines)
	}
	fs.mu.Lock()
	winRec := fs.faces[p.Lines[0].Glyphs[0].Face-1]
	fs.mu.Unlock()
	if winRec.index != 1 || winRec.psName != "DupTTCSlot-Face1" {
		t.Fatalf("expected Face 1 winner, got index=%d ps=%q", winRec.index, winRec.psName)
	}

	// Second call with identical TTC bytes must NOT toggle Face 0 <-> Face 1 or bump generation.
	if _, err := fs.RegisterFont(ttc); err != nil {
		t.Fatal(err)
	}
	if fs.Generation() != g1 {
		t.Fatalf("duplicate RegisterFont bumped generation from %d to %d", g1, fs.Generation())
	}

	// External replacement followed by reactivation of TTC restores Face 1 and stays idempotent afterwards.
	ext := cloneSFNTWithOverrides(t, gobold.TTF, fontOverride{
		name16: "DupTTCSlot",
		psName: "DupTTCSlot-Ext",
		weight: 400,
	})
	if _, err := fs.RegisterFont(ext); err != nil {
		t.Fatal(err)
	}
	g2 := fs.Generation()
	if g2 != g1+1 {
		t.Fatalf("external override gen = %d, want %d", g2, g1+1)
	}
	if _, err := fs.RegisterFont(ttc); err != nil {
		t.Fatal(err)
	}
	if fs.Generation() != g2+1 {
		t.Fatalf("reactivation gen = %d, want %d", fs.Generation(), g2+1)
	}
	if _, err := fs.RegisterFont(ttc); err != nil {
		t.Fatal(err)
	}
	if fs.Generation() != g2+1 {
		t.Fatalf("post-reactivation dedup bumped gen from %d to %d", g2+1, fs.Generation())
	}
}

func TestTextStyleAndShapeKeySizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("size guard targets 64-bit targets")
	}
	if got := unsafe.Sizeof(Style{}); got > 48 {
		t.Fatalf("unsafe.Sizeof(Style{}) = %d, want <= 48", got)
	}
	if got := unsafe.Sizeof(shapeKey{}); got > 80 {
		t.Fatalf("unsafe.Sizeof(shapeKey{}) = %d, want <= 80", got)
	}
	if got := unsafe.Sizeof(layoutKey{}); got > 104 {
		t.Fatalf("unsafe.Sizeof(layoutKey{}) = %d, want <= 104", got)
	}
	if got := unsafe.Sizeof(lruEntry[layoutKey, *Paragraph]{}); got > 128 {
		t.Fatalf("unsafe.Sizeof(lruEntry[layoutKey, *Paragraph]{}) = %d, want <= 128", got)
	}
	// The float64 line top fills the padding after startPen (D3483).
	if got := unsafe.Sizeof(Line{}); got != 120 {
		t.Fatalf("unsafe.Sizeof(Line{}) = %d, want 120", got)
	}
}

func TestRegisterFontFSRetryFailedLazyLoad(t *testing.T) {
	fs := newGoFS(t)
	file := &fstest.MapFile{Data: cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "RetryFont", weight: 400})}
	files := fstest.MapFS{"retry.ttf": file}
	register := func() {
		t.Helper()
		if _, err := fs.RegisterFontFS(files, "retry.ttf"); err != nil {
			t.Fatal(err)
		}
	}
	register()
	gen := fs.Generation()
	base := fs.appFamilies["retryfont"][0]
	delete(files, "retry.ttf")
	draw := func(italic bool) uint32 {
		return fs.Layout("A", Style{Family: "retryfont", Size: 16, Italic: italic}, LayoutOptions{}).Lines[0].Glyphs[0].Face
	}
	if draw(false) == base.id || !base.loaded || base.err == nil {
		t.Fatal("missing file did not cache a lazy load failure")
	}
	if draw(true) == base.obliqueTwin.id || base.obliqueTwin.err == nil {
		t.Fatal("synthetic style did not fall back")
	}
	files["retry.ttf"] = file
	register()
	recovered := fs.appFamilies["retryfont"][0]
	if fs.Generation() != gen+1 || recovered == base || recovered.loaded || recovered.err != nil {
		t.Fatal("re-registration did not replace failed faces")
	}
	if draw(false) != recovered.id || draw(true) != recovered.obliqueTwin.id {
		t.Fatal("recovered file still used cached fallback")
	}
	register()
	if fs.Generation() != gen+1 || !recovered.loaded || !recovered.obliqueTwin.loaded {
		t.Fatal("healthy registration lost idempotence")
	}
}

func TestOpticalSizeBeforePhysicalRounding(t *testing.T) {
	fs := newGoFS(t)
	data := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16: "SizeAxis", weight: 400,
		extraTabs: map[string][]byte{"fvar": buildFvarTable(100, 400, 900, 12, 17, 96)},
	})
	if _, err := fs.RegisterFont(data); err != nil {
		t.Fatal(err)
	}
	base := fs.appFamilies["sizeaxis"][3]
	for _, scale := range []float32{1, 1.25, 1.5, 2} {
		for _, tc := range []struct{ size, want float32 }{
			{19.745, 19.5}, {19.75, 20}, {19.755, 20},
		} {
			st := Style{Family: "sizeaxis", Scale: scale, Size: tc.size * scale}
			// At 1x the three inputs have identical physical geometry.
			fs.Metrics(st)
			if got := base.inst.slots[0].k; got != tc.want {
				t.Fatalf("Metrics(%v at %vx) opsz = %v, want %v", tc.size, scale, got, tc.want)
			}
			check := func(path string, p *Paragraph) {
				t.Helper()
				g := p.Lines[0].Glyphs[0]
				if got := fs.faces[g.Face-1].opsz; got != tc.want || g.Size != normSize(st.Size) {
					t.Fatalf("%s(%v at %vx) opsz=%v size=%v, want %v and %v", path, tc.size, scale, got, g.Size, tc.want, normSize(st.Size))
				}
			}
			check("Layout", fs.Layout("A", st, LayoutOptions{}))
			check("inherited", fs.LayoutRuns("A", []Run{{End: 1}}, st, LayoutOptions{}))
			runs := []Run{{End: 1, Size: st.Size}}
			main := Style{Family: st.Family, Scale: scale, Size: 14 * scale}
			check("LayoutRuns", fs.LayoutRuns("A", runs, main, LayoutOptions{}))
			check("Blocks", fs.NewBlocks("A", nil, st, LayoutOptions{}).paras[0].p)
			check("Blocks run", fs.NewBlocks("A", runs, main, LayoutOptions{}).paras[0].p)
		}
	}
}

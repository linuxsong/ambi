package text

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"golang.org/x/image/font/gofont/goregular"
)

func buildTestFvarTable(axes []struct {
	tag              ot.Tag
	min, def, maxVal float32
}) []byte {
	const headerSize = 16
	const axisSize = 20
	buf := make([]byte, headerSize+len(axes)*axisSize)
	be := binary.BigEndian
	be.PutUint16(buf[0:2], 1)          // majorVersion
	be.PutUint16(buf[2:4], 0)          // minorVersion
	be.PutUint16(buf[4:6], headerSize) // axesArrayOffset
	be.PutUint16(buf[6:8], 2)          // countSizePairs
	be.PutUint16(buf[8:10], uint16(len(axes)))
	be.PutUint16(buf[10:12], axisSize)
	be.PutUint16(buf[12:14], 0)                     // instanceCount
	be.PutUint16(buf[14:16], uint16(len(axes)*4+4)) // instanceSize (OpenType 1.8)
	for i, a := range axes {
		off := headerSize + i*axisSize
		be.PutUint32(buf[off:off+4], uint32(a.tag))
		be.PutUint32(buf[off+4:off+8], uint32(int32(math.Round(float64(a.min)*65536))))
		be.PutUint32(buf[off+8:off+12], uint32(int32(math.Round(float64(a.def)*65536))))
		be.PutUint32(buf[off+12:off+16], uint32(int32(math.Round(float64(a.maxVal)*65536))))
		be.PutUint16(buf[off+16:off+18], 0)   // flags
		be.PutUint16(buf[off+18:off+20], 256) // axisNameID
	}
	return buf
}

func TestTextEngineDisabledByEnv(t *testing.T) {
	cases := []struct {
		val  string
		want bool
	}{
		{"", false},
		{"auto", false},
		{"native", false},
		{"freetype", false},
		{"gotext", true},
		{"GOTEXT", true},
		{"  GoText  ", true},
	}
	for _, tc := range cases {
		t.Setenv(textEngineEnv, tc.val)
		if got := textEngineDisabledByEnv(); got != tc.want {
			t.Fatalf("AMBI_TEXT_ENGINE=%q: got %v, want %v", tc.val, got, tc.want)
		}
	}
	t.Setenv(textEngineEnv, "gotext")
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	if fs.coreText || fs.directWrite || fs.freeType {
		t.Fatalf("AMBI_TEXT_ENGINE=gotext left native engine enabled: ct=%v dw=%v ft=%v", fs.coreText, fs.directWrite, fs.freeType)
	}
}

func TestFreeTypeVersionAndIndexGuards(t *testing.T) {
	for _, tc := range []struct {
		major, minor int32
		want         bool
	}{
		{2, 9, false},
		{2, 10, true},
		{2, 13, true},
		{1, 10, false},
		{3, 0, false},
	} {
		if got := ftVersionSupported(tc.major, tc.minor); got != tc.want {
			t.Fatalf("ftVersionSupported(%d, %d) = %v, want %v", tc.major, tc.minor, got, tc.want)
		}
	}
	for _, tc := range []struct {
		index int
		want  bool
	}{
		{-1, false},
		{0, true},
		{0xffff, true},
		{0x10000, false},
	} {
		if got := validFTFaceIndex(tc.index); got != tc.want {
			t.Fatalf("validFTFaceIndex(%d) = %v, want %v", tc.index, got, tc.want)
		}
	}
}

func TestFreeTypeFaceSpecImmutableAndKey(t *testing.T) {
	raw := []int64{400 << 16, 17 << 16}
	spec := newFTFaceSpec("/tmp/font.ttf", 1, raw)
	raw[0] = 900 << 16
	if spec.varCoords[0] != 400<<16 {
		t.Fatalf("newFTFaceSpec aliased caller slice: got %d", spec.varCoords[0])
	}
	same := newFTFaceSpec("/tmp/font.ttf", 1, []int64{400 << 16, 17 << 16})
	diffCoord := newFTFaceSpec("/tmp/font.ttf", 1, []int64{700 << 16, 17 << 16})
	diffIdx := newFTFaceSpec("/tmp/font.ttf", 2, []int64{400 << 16, 17 << 16})
	if spec.cacheKey() != same.cacheKey() {
		t.Fatal("equivalent specs produced different cache keys")
	}
	if spec.cacheKey() == diffCoord.cacheKey() || spec.cacheKey() == diffIdx.cacheKey() {
		t.Fatal("distinct specs collided on cache key")
	}
	var nilSpec *ftFaceSpec
	if nilSpec.cacheKey() != (ftFaceCacheKey{}) {
		t.Fatal("nil spec did not yield zero cache key")
	}
}

func TestFreeTypeFaceCacheLRUEviction(t *testing.T) {
	type fakeHandle struct {
		id     int
		closed int
	}
	var closedOrder []int
	var cache ftFaceCache[*fakeHandle]
	cache.init(func(h *fakeHandle) {
		h.closed++
		closedOrder = append(closedOrder, h.id)
	})
	makeSpec := func(id int) *ftFaceSpec {
		return newFTFaceSpec("/fonts/f.ttf", id, nil)
	}

	// Fill exactly to capacity (64): zero evictions.
	handles := make([]*fakeHandle, 66)
	for i := range ftFaceCacheCap {
		h := &fakeHandle{id: i}
		handles[i] = h
		cache.put(makeSpec(i), h)
	}
	if cache.len() != ftFaceCacheCap {
		t.Fatalf("cache len = %d, want %d", cache.len(), ftFaceCacheCap)
	}
	if len(closedOrder) != 0 {
		t.Fatalf("unexpected eviction at cap=%d: %v", ftFaceCacheCap, closedOrder)
	}

	// Touch slot 0 so slot 1 becomes the least recently used entry.
	if got, ok := cache.get(makeSpec(0)); !ok || got != handles[0] {
		t.Fatalf("cache.get(0) = (%v, %v), want slot 0", got, ok)
	}

	// Update existing slot 2 with a distinct handle: old handle must be closed once,
	// without evicting any other slot or growing cache capacity.
	old2 := handles[2]
	updated2 := &fakeHandle{id: 2}
	cache.put(makeSpec(2), updated2)
	if cache.len() != ftFaceCacheCap {
		t.Fatalf("updating existing entry changed cache len: %d", cache.len())
	}
	if old2.closed != 1 || updated2.closed != 0 || len(closedOrder) != 1 || closedOrder[0] != 2 {
		t.Fatalf("replacing slot 2: old.closed=%d new.closed=%d closed=%v", old2.closed, updated2.closed, closedOrder)
	}
	// Replacing with the identical handle pointer must not close it.
	cache.put(makeSpec(2), updated2)
	if updated2.closed != 0 || len(closedOrder) != 1 {
		t.Fatalf("re-putting identical handle closed it: new.closed=%d closed=%v", updated2.closed, closedOrder)
	}

	// Insert 65th entry: slot 1 must be evicted and closed.
	h64 := &fakeHandle{id: 64}
	handles[64] = h64
	cache.put(makeSpec(64), h64)
	if cache.len() != ftFaceCacheCap {
		t.Fatalf("cache len after 65th insert = %d, want %d", cache.len(), ftFaceCacheCap)
	}
	if len(closedOrder) != 2 || closedOrder[1] != 1 || handles[1].closed != 1 {
		t.Fatalf("evicted = %v, slot1.closed=%d, want [2, 1]", closedOrder, handles[1].closed)
	}
	if _, ok := cache.get(makeSpec(1)); ok {
		t.Fatal("evicted slot 1 remained in cache")
	}
	if got, ok := cache.get(makeSpec(0)); !ok || got != handles[0] {
		t.Fatal("refreshed slot 0 was unexpectedly evicted")
	}

	// Insert 66th entry: slot 3 (next LRU after 0, 2, 64) must be evicted.
	h65 := &fakeHandle{id: 65}
	handles[65] = h65
	cache.put(makeSpec(65), h65)
	if len(closedOrder) != 3 || closedOrder[2] != 3 {
		t.Fatalf("second eviction = %v, want [2, 1, 3]", closedOrder)
	}

	// closeAll releases all 64 remaining entries and is idempotent:
	// all 67 distinct handles (0..65 plus replacement for slot 2) close exactly once.
	cache.closeAll()
	if cache.len() != 0 || len(closedOrder) != 67 {
		t.Fatalf("after closeAll: len=%d closed=%d, want 0 and 67", cache.len(), len(closedOrder))
	}
	for i, h := range handles {
		if h.closed != 1 {
			t.Fatalf("handles[%d].closed = %d, want 1", i, h.closed)
		}
	}
	if updated2.closed != 1 {
		t.Fatalf("updated2.closed = %d, want 1", updated2.closed)
	}
	cache.closeAll()
	if len(closedOrder) != 67 {
		t.Fatalf("second closeAll closed entries again: %d", len(closedOrder))
	}
}

func TestFreeTypeVarCoordsFromFvar(t *testing.T) {
	tagWdth := ot.MustNewTag("wdth")
	raw := buildTestFvarTable([]struct {
		tag              ot.Tag
		min, def, maxVal float32
	}{
		{tag: tagWdth, min: 75, def: 100, maxVal: 125},
		{tag: tagWght, min: 300, def: 400, maxVal: 700},
		{tag: tagOpsz, min: 8, def: 14, maxVal: 72},
	})
	coords, applied, err := varCoordsFromFvar(raw, 900, 6)
	if err != nil || !applied {
		t.Fatalf("varCoordsFromFvar failed: applied=%v err=%v", applied, err)
	}
	want := []int64{100 << 16, 700 << 16, 8 << 16}
	if len(coords) != len(want) {
		t.Fatalf("coords len = %d, want %d", len(coords), len(want))
	}
	for i := range want {
		if coords[i] != want[i] {
			t.Fatalf("coords[%d] = %d, want %d", i, coords[i], want[i])
		}
	}

	// Non-positive or non-finite requests without matching axes do not apply.
	if coords, applied, err := varCoordsFromFvar(raw, float32(math.NaN()), -1); err != nil || applied || coords != nil {
		t.Fatalf("expected no-op for invalid requests, got coords=%v applied=%v err=%v", coords, applied, err)
	}

	// Fvar without wght/opsz stays unapplied.
	otherOnly := buildTestFvarTable([]struct {
		tag              ot.Tag
		min, def, maxVal float32
	}{{tag: tagWdth, min: 75, def: 100, maxVal: 125}})
	if coords, applied, err := varCoordsFromFvar(otherOnly, 700, 20); err != nil || applied || coords != nil {
		t.Fatalf("unexpected apply on unrelated axes: coords=%v applied=%v err=%v", coords, applied, err)
	}

	// Malformed fvar returns an error.
	if _, _, err := varCoordsFromFvar([]byte{0, 1}, 400, 16); err == nil {
		t.Fatal("expected error for truncated fvar table")
	}

	// Excessive axis count (> ftMaxVarAxes) is rejected.
	tooMany := make([]struct {
		tag              ot.Tag
		min, def, maxVal float32
	}, ftMaxVarAxes+1)
	for i := range tooMany {
		tooMany[i] = struct {
			tag              ot.Tag
			min, def, maxVal float32
		}{tag: tagWdth, min: 50, def: 100, maxVal: 150}
	}
	if _, _, err := varCoordsFromFvar(buildTestFvarTable(tooMany), 400, 16); err == nil {
		t.Fatal("expected error for excessive fvar axis count")
	}
}

func TestFreeTypeSizeAndMatrix(t *testing.T) {
	// Fractional size >= 1.0 preserves 26.6 precision without transform matrix.
	sz, mat, useMat, ok := ftSizeAndMatrix(13.25, false)
	if !ok || sz != 848 || useMat || mat != (ftMatrix{}) {
		t.Fatalf("13.25 upright: sz=%d mat=%+v useMat=%v ok=%v", sz, mat, useMat, ok)
	}
	// Oblique uses positive xy shear (FreeType y-axis points up).
	sz, mat, useMat, ok = ftSizeAndMatrix(16, true)
	if !ok || sz != 1024 || !useMat || mat.xx != 65536 || mat.yy != 65536 || mat.yx != 0 ||
		mat.xy != int64(math.Round(obliqueSkew*65536.0)) {
		t.Fatalf("16 oblique: sz=%d mat=%+v useMat=%v ok=%v", sz, mat, useMat, ok)
	}
	// Sub-pixel size (< 1.0) avoids FreeType's 1 pt clamp by scaling in matrix.
	sz, mat, useMat, ok = ftSizeAndMatrix(0.5, false)
	if !ok || sz != ftMinCharSize26_6 || !useMat || mat.xx != 32768 || mat.yy != 32768 || mat.xy != 0 {
		t.Fatalf("0.5 upright: sz=%d mat=%+v useMat=%v ok=%v", sz, mat, useMat, ok)
	}
	sz, mat, useMat, ok = ftSizeAndMatrix(0.5, true)
	if !ok || sz != ftMinCharSize26_6 || !useMat || mat.xy <= 0 {
		t.Fatalf("0.5 oblique: sz=%d mat=%+v useMat=%v ok=%v", sz, mat, useMat, ok)
	}
	// Reject invalid/tiny sizes.
	for _, bad := range []float32{0, -4, float32(math.NaN()), float32(math.Inf(1)), maxFontSize + 1, 1e-6} {
		if _, _, _, ok := ftSizeAndMatrix(bad, false); ok {
			t.Fatalf("expected failure for emSize=%v", bad)
		}
	}
}

func TestFreeTypeCopyBitmapRows(t *testing.T) {
	// Tight positive pitch.
	srcPos := []byte{1, 2, 3, 4, 5, 6}
	dst := make([]byte, 6)
	if !ftCopyBitmapRows(dst, srcPos, 3, 2, 3) || !bytes.Equal(dst, srcPos) {
		t.Fatalf("positive tight pitch copy failed: %v", dst)
	}
	// Padded positive pitch.
	srcPad := []byte{1, 2, 3, 99, 98, 4, 5, 6, 97, 96}
	dst = make([]byte, 6)
	if !ftCopyBitmapRows(dst, srcPad, 3, 2, 5) || !bytes.Equal(dst, []byte{1, 2, 3, 4, 5, 6}) {
		t.Fatalf("positive padded pitch copy failed: %v", dst)
	}
	// Negative padded pitch (bottom row stored at offset 0).
	srcNeg := []byte{7, 8, 9, 90, 4, 5, 6, 91, 1, 2, 3, 92}
	dst = make([]byte, 9)
	if !ftCopyBitmapRows(dst, srcNeg, 3, 3, -4) || !bytes.Equal(dst, []byte{1, 2, 3, 4, 5, 6, 7, 8, 9}) {
		t.Fatalf("negative padded pitch copy failed: %v", dst)
	}
	// Invalid parameters.
	for _, tc := range []struct {
		name  string
		w, h  int
		pitch int32
		srcN  int
		dstN  int
	}{
		{"zero_pitch", 3, 2, 0, 6, 6},
		{"narrow_pos_pitch", 3, 2, 2, 6, 6},
		{"narrow_neg_pitch", 3, 2, -2, 6, 6},
		{"min_int32_pitch", 3, 2, math.MinInt32, 6, 6},
		{"short_src", 3, 2, 3, 5, 6},
		{"short_dst", 3, 2, 3, 6, 5},
		{"zero_dims", 0, 2, 3, 6, 6},
	} {
		if ftCopyBitmapRows(make([]byte, tc.dstN), make([]byte, tc.srcN), tc.w, tc.h, tc.pitch) {
			t.Fatalf("%s: expected false", tc.name)
		}
	}
}

func TestFreeTypeCanUseGuardAndGoRegularSanity(t *testing.T) {
	fs := &FontSystem{freeType: true}
	if !fs.canUseFreeType(&faceRec{path: "/usr/share/fonts/test.ttf", color: NoColor}) {
		t.Fatal("expected disk monochrome face to be eligible for FreeType")
	}
	for name, rec := range map[string]*faceRec{
		"disabled":     {path: "/usr/share/fonts/test.ttf"},
		"empty_path":   {path: ""},
		"bundled_go":   {path: "go:Go"},
		"memory_data":  {path: "app:1", data: goregular.TTF},
		"source_lazy":  {path: "appfs:1", source: &fontSource{}},
		"color_bitmap": {path: "/usr/share/fonts/emoji.ttf", color: ColorBitmap},
		"color_layers": {path: "/usr/share/fonts/emoji.ttf", color: ColorLayers},
	} {
		target := fs
		if name == "disabled" {
			target = &FontSystem{freeType: false}
		}
		if target.canUseFreeType(rec) {
			t.Fatalf("%s: unexpectedly accepted for FreeType", name)
		}
	}

	// Verify the bundled probe font matches the ABI sentinel invariants.
	face, err := font.ParseTTF(bytes.NewReader(goregular.TTF))
	if err != nil {
		t.Fatal(err)
	}
	if face.Upem() != 2048 {
		t.Fatalf("goregular.TTF upem = %d, want 2048", face.Upem())
	}
	gid, ok := face.NominalGlyph('H')
	if !ok || gid == 0 {
		t.Fatal("goregular.TTF missing glyph 'H'")
	}
	ext, ok := face.GlyphExtents(gid)
	if !ok || ext.Width <= 0 || ext.Width > 2048 || -ext.Height <= 0 || -ext.Height > 2048 || ext.YBearing <= 0 || ext.YBearing > 2048 {
		t.Fatalf("unexpected goregular.TTF 'H' extents: ok=%v ext=%+v", ok, ext)
	}
}

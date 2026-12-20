//go:build linux && !android && (amd64 || arm64)

package text

import (
	"errors"
	"fmt"
	"image"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"golang.org/x/image/font/gofont/goregular"
)

// FreeType engine on Linux (LP64 amd64/arm64): lazily loads libfreetype.so.6
// via purego with zero CGO or packaging dependencies, verifies version >= 2.10
// and struct offsets via an in-memory probe against the bundled Go Regular TTF,
// extracts shaping tables on demand (FT_Load_Sfnt_Table -> shapingFont), and
// rasterizes with FT_LOAD_TARGET_LIGHT grayscale anti-aliasing. FontSystem and
// each GlyphRasterizer own separate private FT_Library instances so C handles
// are never shared across threads. Set AMBI_TEXT_ENGINE=gotext to force the
// pure-Go fallback.

const (
	ftLibName = "libfreetype.so.6"

	ftFaceFlagScalable = 1 << 0
	ftFaceFlagSFNT     = 1 << 3
	ftFaceFlagTricky   = 1 << 13

	ftLoadNoScale         = 1 << 0
	ftLoadRender          = 1 << 2
	ftLoadNoBitmap        = 1 << 3
	ftLoadIgnoreTransform = 1 << 11
	ftLoadTargetLight     = 1 << 16 // FT_RENDER_MODE_LIGHT == 1

	ftGlyphFormatBitmap = 0x62697473 // 'bits'
	ftPixelModeGray     = 2

	ftMaxTableSize = 256 << 20

	// Frozen Linux LP64 struct offsets for FreeType >= 2.10.
	ftFaceOffFlags      = 16
	ftFaceOffUnitsPerEM = 136
	ftFaceOffGlyph      = 152

	ftSlotOffLibrary    = 0
	ftSlotOffFace       = 8
	ftSlotOffGlyphIndex = 24
	ftSlotOffMetrics    = 48
	ftSlotOffFormat     = 144
	ftSlotOffBitmap     = 152
	ftSlotOffBitmapLeft = 192
	ftSlotOffBitmapTop  = 196

	ftMetricOffWidth        = 0
	ftMetricOffHeight       = 8
	ftMetricOffHoriBearingX = 16
	ftMetricOffHoriBearingY = 24

	ftBitmapOffRows      = 0
	ftBitmapOffWidth     = 4
	ftBitmapOffPitch     = 8
	ftBitmapOffBuffer    = 16
	ftBitmapOffNumGrays  = 24
	ftBitmapOffPixelMode = 26
)

var (
	ftOnce sync.Once
	ftErr  error

	errNoFreeType = errors.New("text: FreeType is not available")

	ftInitFreeType            func(lib *uintptr) int32
	ftDoneFreeType            func(lib uintptr) int32
	ftLibraryVersion          func(lib uintptr, major, minor, patch *int32)
	ftNewFace                 func(lib uintptr, path *byte, faceIndex int64, face *uintptr) int32
	ftNewMemoryFace           func(lib uintptr, base *byte, size, faceIndex int64, face *uintptr) int32
	ftDoneFace                func(face uintptr) int32
	ftSetCharSize             func(face uintptr, width, height int64, horzRes, vertRes uint32) int32
	ftSetTransform            func(face uintptr, matrix *ftMatrix, delta *ftVector)
	ftGetCharIndex            func(face uintptr, charcode uint64) uint32
	ftLoadGlyph               func(face uintptr, glyphIndex uint32, loadFlags int32) int32
	ftLoadSfntTable           func(face uintptr, tag uint64, offset int64, buffer *byte, length *uint64) int32
	ftSetVarDesignCoordinates func(face uintptr, numCoords uint32, coords *int64) int32
)

// ftVector mirrors FreeType's FT_Vector on Linux LP64 (26.6 fixed-point).
type ftVector struct {
	x, y int64
}

type ftLibFuncs struct {
	initFreeType            func(lib *uintptr) int32
	doneFreeType            func(lib uintptr) int32
	libraryVersion          func(lib uintptr, major, minor, patch *int32)
	newFace                 func(lib uintptr, path *byte, faceIndex int64, face *uintptr) int32
	newMemoryFace           func(lib uintptr, base *byte, size, faceIndex int64, face *uintptr) int32
	doneFace                func(face uintptr) int32
	setCharSize             func(face uintptr, width, height int64, horzRes, vertRes uint32) int32
	setTransform            func(face uintptr, matrix *ftMatrix, delta *ftVector)
	getCharIndex            func(face uintptr, charcode uint64) uint32
	loadGlyph               func(face uintptr, glyphIndex uint32, loadFlags int32) int32
	loadSfntTable           func(face uintptr, tag uint64, offset int64, buffer *byte, length *uint64) int32
	setVarDesignCoordinates func(face uintptr, numCoords uint32, coords *int64) int32
}

func freeTypeAvailable() bool {
	if textEngineDisabledByEnv() {
		return false
	}
	ftOnce.Do(func() { ftErr = loadFreeType() })
	return ftErr == nil
}

func loadFreeType() error {
	fns, lib, err := loadFreeTypeFrom(ftLibName)
	if err != nil {
		return err
	}
	if err := probeFreeTypeABI(&fns); err != nil {
		_ = purego.Dlclose(lib)
		return err
	}
	ftInitFreeType = fns.initFreeType
	ftDoneFreeType = fns.doneFreeType
	ftLibraryVersion = fns.libraryVersion
	ftNewFace = fns.newFace
	ftNewMemoryFace = fns.newMemoryFace
	ftDoneFace = fns.doneFace
	ftSetCharSize = fns.setCharSize
	ftSetTransform = fns.setTransform
	ftGetCharIndex = fns.getCharIndex
	ftLoadGlyph = fns.loadGlyph
	ftLoadSfntTable = fns.loadSfntTable
	ftSetVarDesignCoordinates = fns.setVarDesignCoordinates
	return nil
}

func loadFreeTypeFrom(path string) (ftLibFuncs, uintptr, error) {
	var fns ftLibFuncs
	lib, err := purego.Dlopen(path, purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return fns, 0, err
	}
	if lib == 0 {
		return fns, 0, fmt.Errorf("text: FreeType library %s not found", path)
	}
	syms := []struct {
		dst  any
		name string
	}{
		{&fns.initFreeType, "FT_Init_FreeType"},
		{&fns.doneFreeType, "FT_Done_FreeType"},
		{&fns.libraryVersion, "FT_Library_Version"},
		{&fns.newFace, "FT_New_Face"},
		{&fns.newMemoryFace, "FT_New_Memory_Face"},
		{&fns.doneFace, "FT_Done_Face"},
		{&fns.setCharSize, "FT_Set_Char_Size"},
		{&fns.setTransform, "FT_Set_Transform"},
		{&fns.getCharIndex, "FT_Get_Char_Index"},
		{&fns.loadGlyph, "FT_Load_Glyph"},
		{&fns.loadSfntTable, "FT_Load_Sfnt_Table"},
		{&fns.setVarDesignCoordinates, "FT_Set_Var_Design_Coordinates"},
	}
	for _, s := range syms {
		if _, err := purego.Dlsym(lib, s.name); err != nil {
			_ = purego.Dlclose(lib)
			return ftLibFuncs{}, 0, err
		}
		purego.RegisterLibFunc(s.dst, lib, s.name)
	}
	return fns, lib, nil
}

func probeFreeTypeABI(fns *ftLibFuncs) error {
	var lib uintptr
	if rc := fns.initFreeType(&lib); rc != 0 || lib == 0 {
		return fmt.Errorf("text: FreeType FT_Init_FreeType failed: %d", rc)
	}
	defer fns.doneFreeType(lib)

	var major, minor, patch int32
	fns.libraryVersion(lib, &major, &minor, &patch)
	if !ftVersionSupported(major, minor) {
		return fmt.Errorf("text: FreeType %d.%d.%d unsupported (need >= 2.10)", major, minor, patch)
	}

	ttf := goregular.TTF
	var face uintptr
	rc := fns.newMemoryFace(lib, &ttf[0], int64(len(ttf)), 0, &face)
	if rc != 0 || face == 0 {
		runtime.KeepAlive(ttf)
		return fmt.Errorf("text: FreeType ABI probe FT_New_Memory_Face failed: %d", rc)
	}
	// LIFO defers: release face before allowing ttf backing bytes to be collected.
	defer runtime.KeepAlive(ttf)
	defer fns.doneFace(face)

	flags := ftReadI64(face, ftFaceOffFlags)
	if flags&ftFaceFlagTricky != 0 || flags&(ftFaceFlagScalable|ftFaceFlagSFNT) != (ftFaceFlagScalable|ftFaceFlagSFNT) {
		return fmt.Errorf("text: FreeType ABI probe unexpected face_flags=0x%x", flags)
	}
	if upem := ftReadU16(face, ftFaceOffUnitsPerEM); upem != 2048 {
		return fmt.Errorf("text: FreeType ABI probe units_per_EM=%d, want 2048", upem)
	}
	var headLen uint64
	if rc := fns.loadSfntTable(face, uint64(tagHead), 0, nil, &headLen); rc != 0 || headLen < 54 {
		return fmt.Errorf("text: FreeType ABI probe head table rc=%d len=%d", rc, headLen)
	}
	slot := ftReadPtr(face, ftFaceOffGlyph)
	if slot == 0 {
		return errors.New("text: FreeType ABI probe nil glyph slot")
	}
	gid := fns.getCharIndex(face, 'H')
	if gid == 0 {
		return errors.New("text: FreeType ABI probe missing glyph 'H'")
	}
	if rc := fns.loadGlyph(face, gid, ftLoadNoScale|ftLoadIgnoreTransform); rc != 0 {
		return fmt.Errorf("text: FreeType ABI probe unscaled load failed: %d", rc)
	}
	if err := verifyFTProbeMetrics(lib, face, slot, gid); err != nil {
		return err
	}
	if rc := fns.setCharSize(face, 0, 16*64, 72, 72); rc != 0 {
		return fmt.Errorf("text: FreeType ABI probe FT_Set_Char_Size failed: %d", rc)
	}
	fns.setTransform(face, nil, nil)
	if rc := fns.loadGlyph(face, gid, ftLoadRender|ftLoadNoBitmap|ftLoadTargetLight); rc != 0 {
		return fmt.Errorf("text: FreeType ABI probe render failed: %d", rc)
	}
	return verifyFTProbeBitmap(slot)
}

func verifyFTProbeMetrics(lib, face, slot uintptr, gid uint32) error {
	if ftReadPtr(slot, ftSlotOffLibrary) != lib {
		return errors.New("text: FreeType ABI probe slot.library mismatch")
	}
	if ftReadPtr(slot, ftSlotOffFace) != face {
		return errors.New("text: FreeType ABI probe slot.face mismatch")
	}
	if ftReadU32(slot, ftSlotOffGlyphIndex) != gid {
		return errors.New("text: FreeType ABI probe slot.glyph_index mismatch")
	}
	w := ftReadI64(slot, ftSlotOffMetrics+ftMetricOffWidth)
	h := ftReadI64(slot, ftSlotOffMetrics+ftMetricOffHeight)
	by := ftReadI64(slot, ftSlotOffMetrics+ftMetricOffHoriBearingY)
	if w <= 0 || w > 2048 || h <= 0 || h > 2048 || by <= 0 || by > 2048 {
		return fmt.Errorf("text: FreeType ABI probe unexpected metrics w=%d h=%d by=%d", w, h, by)
	}
	return nil
}

func verifyFTProbeBitmap(slot uintptr) error {
	if format := ftReadU32(slot, ftSlotOffFormat); format != ftGlyphFormatBitmap {
		return fmt.Errorf("text: FreeType ABI probe format=0x%08x, want bitmap", format)
	}
	bmp := slot + ftSlotOffBitmap
	rows := ftReadU32(bmp, ftBitmapOffRows)
	width := ftReadU32(bmp, ftBitmapOffWidth)
	pitch := ftReadI32(bmp, ftBitmapOffPitch)
	buf := ftReadPtr(bmp, ftBitmapOffBuffer)
	numGrays := ftReadU16(bmp, ftBitmapOffNumGrays)
	pixelMode := ftReadU8(bmp, ftBitmapOffPixelMode)
	left := ftReadI32(slot, ftSlotOffBitmapLeft)
	top := ftReadI32(slot, ftSlotOffBitmapTop)

	if pixelMode != ftPixelModeGray || numGrays != 256 {
		return fmt.Errorf("text: FreeType ABI probe pixel_mode=%d num_grays=%d", pixelMode, numGrays)
	}
	if width == 0 || width > 32 || rows == 0 || rows > 32 || ftAbsPitch(pitch) < int64(width) || buf == 0 {
		return fmt.Errorf("text: FreeType ABI probe bitmap w=%d h=%d pitch=%d buf=%x", width, rows, pitch, buf)
	}
	if left < -4 || left > 16 || top <= 0 || top > 24 {
		return fmt.Errorf("text: FreeType ABI probe offsets left=%d top=%d", left, top)
	}
	return nil
}

// ftLibHandle owns one FT_Library pointer and tracks every open FT_Face created
// from it so faces are always closed before FT_Done_FreeType. It never points
// back to FontSystem, ftLibrary, or GlyphRasterizer.
type ftLibHandle struct {
	lib    uintptr
	faces  map[uintptr]struct{}
	closed atomic.Bool
	done   atomic.Bool
}

func newFTLibHandle() (*ftLibHandle, error) {
	if !freeTypeAvailable() {
		return nil, errNoFreeType
	}
	var lib uintptr
	if rc := ftInitFreeType(&lib); rc != 0 || lib == 0 {
		return nil, fmt.Errorf("text: FreeType FT_Init_FreeType failed: %d", rc)
	}
	return &ftLibHandle{
		lib:   lib,
		faces: make(map[uintptr]struct{}),
	}, nil
}

func (h *ftLibHandle) openFace(spec *ftFaceSpec) (*ftFace, error) {
	if h == nil || h.closed.Load() || h.lib == 0 {
		return nil, errNoFreeType
	}
	if spec == nil || spec.path == "" || !validFTFaceIndex(spec.index) {
		return nil, errors.New("text: FreeType: invalid font path or face index")
	}
	pathC := append([]byte(spec.path), 0)
	var facePtr uintptr
	rc := ftNewFace(h.lib, &pathC[0], int64(spec.index), &facePtr)
	runtime.KeepAlive(pathC)
	if rc != 0 || facePtr == 0 {
		return nil, fmt.Errorf("text: FreeType FT_New_Face(%s[%d]): %d", spec.path, spec.index, rc)
	}
	if ftReadI64(facePtr, ftFaceOffFlags)&ftFaceFlagTricky != 0 {
		ftDoneFace(facePtr)
		return nil, fmt.Errorf("text: FreeType: tricky font %s[%d] unsupported", spec.path, spec.index)
	}
	if ftReadU16(facePtr, ftFaceOffUnitsPerEM) == 0 || ftReadPtr(facePtr, ftFaceOffGlyph) == 0 {
		ftDoneFace(facePtr)
		return nil, fmt.Errorf("text: FreeType: invalid face header for %s[%d]", spec.path, spec.index)
	}
	if len(spec.varCoords) > 0 {
		coords := spec.varCoords
		rc := ftSetVarDesignCoordinates(facePtr, uint32(len(coords)), &coords[0])
		runtime.KeepAlive(coords)
		if rc != 0 {
			ftDoneFace(facePtr)
			return nil, fmt.Errorf("text: FreeType FT_Set_Var_Design_Coordinates(%s[%d]): %d", spec.path, spec.index, rc)
		}
	}
	h.faces[facePtr] = struct{}{}
	return &ftFace{
		owner: h,
		ptr:   facePtr,
		spec:  spec,
	}, nil
}

func (h *ftLibHandle) closeFacePtr(ptr uintptr) {
	if h == nil || h.closed.Load() || ptr == 0 {
		return
	}
	if _, ok := h.faces[ptr]; ok {
		delete(h.faces, ptr)
		ftDoneFace(ptr)
	}
}

func (h *ftLibHandle) close() {
	if h == nil || !h.closed.CompareAndSwap(false, true) {
		return
	}
	for ptr := range h.faces {
		delete(h.faces, ptr)
		ftDoneFace(ptr)
	}
	h.faces = nil
	if h.lib != 0 {
		ftDoneFreeType(h.lib)
		h.lib = 0
	}
	h.done.Store(true)
}

func (h *ftLibHandle) released() bool {
	return h == nil || h.done.Load()
}

// ftLibrary is FontSystem's private FreeType library, guarded by FontSystem.mu
// and reclaimed deterministically on Close or by runtime.AddCleanup.
type ftLibrary struct {
	handle  *ftLibHandle
	scratch []byte
	cleanup runtime.Cleanup
}

func newFTLibrary() (*ftLibrary, error) {
	handle, err := newFTLibHandle()
	if err != nil {
		return nil, err
	}
	l := &ftLibrary{handle: handle}
	l.cleanup = runtime.AddCleanup(l, (*ftLibHandle).close, handle)
	return l, nil
}

func (l *ftLibrary) openFontFace(path string, index int, variable bool, wght, opsz float32) (*ftFace, error) {
	if l == nil || l.handle == nil {
		return nil, errNoFreeType
	}
	defer runtime.KeepAlive(l)
	baseSpec := newFTFaceSpec(path, index, nil)
	face, err := l.handle.openFace(baseSpec)
	if err != nil {
		return nil, err
	}
	if !variable || (!isPositiveFinite(wght) && !isPositiveFinite(opsz)) {
		return face, nil
	}
	fvarRaw := face.table(tagFvar)
	if len(fvarRaw) == 0 {
		return face, nil
	}
	coords, apply, err := varCoordsFromFvar(fvarRaw, wght, opsz)
	if err != nil {
		face.close()
		return nil, err
	}
	if !apply || len(coords) == 0 {
		return face, nil
	}
	rc := ftSetVarDesignCoordinates(face.ptr, uint32(len(coords)), &coords[0])
	runtime.KeepAlive(coords)
	if rc != 0 {
		face.close()
		return nil, fmt.Errorf("text: FreeType FT_Set_Var_Design_Coordinates(%s[%d]): %d", path, index, rc)
	}
	face.spec = newFTFaceSpec(path, index, coords)
	return face, nil
}

func (l *ftLibrary) rasterizeSpecTemp(spec *ftFaceSpec, oblique, bold bool, key sceneGlyphArgs) (*image.Alpha, int, int, bool) {
	if l == nil || l.handle == nil || spec == nil {
		return nil, 0, 0, false
	}
	defer runtime.KeepAlive(l)
	face, err := l.handle.openFace(spec)
	if err != nil {
		return nil, 0, 0, false
	}
	defer face.close()
	return rasterizeFTFace(face, key.gid, key.emSize, key.shift, oblique, bold, key.tone, &l.scratch)
}

func (l *ftLibrary) close() {
	if l == nil || l.handle == nil {
		return
	}
	l.cleanup.Stop()
	l.handle.close()
	l.scratch = nil
}

// ftFace wraps one FT_Face owned by an ftLibHandle.
type ftFace struct {
	owner        *ftLibHandle
	ptr          uintptr
	spec         *ftFaceSpec
	lastSize26_6 int64
	closed       bool
}

func (f *ftFace) close() {
	if f == nil || f.closed {
		return
	}
	f.closed = true
	if f.ptr != 0 {
		ptr := f.ptr
		f.ptr = 0
		if f.owner != nil {
			f.owner.closeFacePtr(ptr)
		}
	}
}

func (f *ftFace) isOpen() bool {
	return f != nil && !f.closed && f.ptr != 0
}

func (f *ftFace) hasTable(tag ot.Tag) bool {
	if !f.isOpen() {
		return false
	}
	var length uint64
	// FreeType expects OpenType tags in big-endian order (same as ot.Tag).
	if ftLoadSfntTable(f.ptr, uint64(tag), 0, nil, &length) != 0 {
		return false
	}
	return length > 0
}

func (f *ftFace) table(tag ot.Tag) []byte {
	if !f.isOpen() {
		return nil
	}
	var length uint64
	// FreeType expects OpenType tags in big-endian order (same as ot.Tag).
	if ftLoadSfntTable(f.ptr, uint64(tag), 0, nil, &length) != 0 || length == 0 || length > ftMaxTableSize {
		return nil
	}
	out := make([]byte, int(length))
	got := length
	if ftLoadSfntTable(f.ptr, uint64(tag), 0, &out[0], &got) != 0 || got == 0 {
		return nil
	}
	if got > length {
		got = length
	}
	return out[:int(got)]
}

func (f *ftFace) shapingFont() (*font.Font, error) {
	if !f.isOpen() {
		return nil, errNoFreeType
	}
	return shapingFont(f.table, f.hasTable)
}

func (f *ftFace) extents(gid font.GID) (font.GlyphExtents, bool) {
	if !f.isOpen() || gid > math.MaxUint16 {
		return font.GlyphExtents{}, false
	}
	if ftLoadGlyph(f.ptr, uint32(gid), ftLoadNoScale|ftLoadIgnoreTransform) != 0 {
		return font.GlyphExtents{}, false
	}
	slot := ftReadPtr(f.ptr, ftFaceOffGlyph)
	if slot == 0 {
		return font.GlyphExtents{}, false
	}
	w := ftReadI64(slot, ftSlotOffMetrics+ftMetricOffWidth)
	h := ftReadI64(slot, ftSlotOffMetrics+ftMetricOffHeight)
	bx := ftReadI64(slot, ftSlotOffMetrics+ftMetricOffHoriBearingX)
	by := ftReadI64(slot, ftSlotOffMetrics+ftMetricOffHoriBearingY)
	if w <= 0 || h <= 0 {
		return font.GlyphExtents{}, false
	}
	return font.GlyphExtents{
		XBearing: float32(bx),
		YBearing: float32(by),
		Width:    float32(w),
		Height:   float32(-h),
	}, true
}

// ftRasterizer is owned exclusively by one GlyphRasterizer (single render
// thread, zero locks) and caches up to ftFaceCacheCap private FT_Face handles.
// It holds no reference back to GlyphRasterizer so runtime.AddCleanup can run.
type ftRasterizer struct {
	handle *ftLibHandle
	cache  ftFaceCache[*ftFace]
}

func newFTRasterizer() (*ftRasterizer, error) {
	handle, err := newFTLibHandle()
	if err != nil {
		return nil, err
	}
	fr := &ftRasterizer{handle: handle}
	fr.cache.init((*ftFace).close)
	return fr, nil
}

func (fr *ftRasterizer) getOrOpen(spec *ftFaceSpec) (*ftFace, error) {
	if fr == nil || fr.handle == nil || fr.handle.closed.Load() {
		return nil, errNoFreeType
	}
	if f, ok := fr.cache.get(spec); ok && f != nil && !f.closed {
		return f, nil
	}
	f, err := fr.handle.openFace(spec)
	if err != nil {
		return nil, err
	}
	fr.cache.put(spec, f)
	return f, nil
}

func (fr *ftRasterizer) rasterize(spec *ftFaceSpec, gid font.GID, emSize, shift float32, oblique, bold bool, tone uint8, scratch *[]byte) (*image.Alpha, int, int, bool) {
	face, err := fr.getOrOpen(spec)
	if err != nil {
		return nil, 0, 0, false
	}
	return rasterizeFTFace(face, gid, emSize, shift, oblique, bold, tone, scratch)
}

func (fr *ftRasterizer) close() {
	if fr == nil {
		return
	}
	fr.cache.closeAll()
	if fr.handle != nil {
		fr.handle.close()
	}
}

func rasterizeFTFace(f *ftFace, gid font.GID, emSize, shift float32, oblique, bold bool, tone uint8, scratch *[]byte) (*image.Alpha, int, int, bool) {
	if !f.isOpen() || gid > math.MaxUint16 ||
		math.IsNaN(float64(shift)) || math.IsInf(float64(shift), 0) {
		return nil, 0, 0, false
	}
	charSize, mat, useMat, ok := ftSizeAndMatrix(emSize, oblique)
	if !ok {
		return nil, 0, 0, false
	}
	if f.lastSize26_6 != charSize {
		if ftSetCharSize(f.ptr, 0, charSize, 72, 72) != 0 {
			f.lastSize26_6 = 0
			return nil, 0, 0, false
		}
		f.lastSize26_6 = charSize
	}
	delta := ftVector{x: int64(math.Round(float64(shift) * 64.0))}
	if useMat {
		ftSetTransform(f.ptr, &mat, &delta)
	} else {
		ftSetTransform(f.ptr, nil, &delta)
	}
	runtime.KeepAlive(&mat)
	runtime.KeepAlive(&delta)

	if ftLoadGlyph(f.ptr, uint32(gid), ftLoadRender|ftLoadNoBitmap|ftLoadTargetLight) != 0 {
		return nil, 0, 0, false
	}
	slot := ftReadPtr(f.ptr, ftFaceOffGlyph)
	if slot == 0 || ftReadU32(slot, ftSlotOffFormat) != ftGlyphFormatBitmap {
		return nil, 0, 0, false
	}
	bmp := slot + ftSlotOffBitmap
	if ftReadU8(bmp, ftBitmapOffPixelMode) != ftPixelModeGray || ftReadU16(bmp, ftBitmapOffNumGrays) != 256 {
		return nil, 0, 0, false
	}
	rows := ftReadU32(bmp, ftBitmapOffRows)
	width := ftReadU32(bmp, ftBitmapOffWidth)
	pitch := ftReadI32(bmp, ftBitmapOffPitch)
	bufPtr := ftReadPtr(bmp, ftBitmapOffBuffer)
	if width == 0 || rows == 0 || width > maxMask || rows > maxMask || bufPtr == 0 {
		return nil, 0, 0, false
	}
	stride64 := ftAbsPitch(pitch)
	if stride64 < int64(width) {
		return nil, 0, 0, false
	}
	srcLen := (int64(rows)-1)*stride64 + int64(width)
	if srcLen <= 0 || srcLen > ftMaxTableSize {
		return nil, 0, 0, false
	}
	src := unsafe.Slice((*byte)(nativePtr(bufPtr)), int(srcLen))
	w, h := int(width), int(rows)
	left := int(ftReadI32(slot, ftSlotOffBitmapLeft))
	top := int(ftReadI32(slot, ftSlotOffBitmapTop))

	if !bold {
		mask := image.NewAlpha(image.Rect(0, 0, w, h))
		if !ftCopyBitmapRows(mask.Pix, src, w, h, pitch) {
			return nil, 0, 0, false
		}
		applyGlyphTone(mask.Pix, tone)
		return mask, left, -top, true
	}

	var localScratch []byte
	if scratch == nil {
		scratch = &localScratch
	}
	need := w * h
	if cap(*scratch) < need {
		*scratch = make([]byte, need)
	}
	tmp := (*scratch)[:need]
	if !ftCopyBitmapRows(tmp, src, w, h, pitch) {
		return nil, 0, 0, false
	}
	radius := emSize / 48
	pad := int(math.Ceil(float64(radius)))
	outW64 := int64(w) + 2*int64(pad)
	outH64 := int64(h) + 2*int64(pad)
	if pad < 0 || outW64 <= 0 || outH64 <= 0 || outW64 > maxMask || outH64 > maxMask {
		return nil, 0, 0, false
	}
	mask := image.NewAlpha(image.Rect(0, 0, int(outW64), int(outH64)))
	dilateMask(mask.Pix, tmp, w, h, int(outW64), radius, pad)
	applyGlyphTone(mask.Pix, tone)
	return mask, left - pad, -top - pad, true
}

func ftReadPtr(base uintptr, off uintptr) uintptr {
	return *(*uintptr)(nativePtr(base + off))
}

func ftReadU8(base uintptr, off uintptr) uint8 {
	return *(*uint8)(nativePtr(base + off))
}

func ftReadU16(base uintptr, off uintptr) uint16 {
	return *(*uint16)(nativePtr(base + off))
}

func ftReadU32(base uintptr, off uintptr) uint32 {
	return *(*uint32)(nativePtr(base + off))
}

func ftReadI32(base uintptr, off uintptr) int32 {
	return *(*int32)(nativePtr(base + off))
}

func ftReadI64(base uintptr, off uintptr) int64 {
	return *(*int64)(nativePtr(base + off))
}

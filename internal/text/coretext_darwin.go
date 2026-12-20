//go:build darwin && !ios && arm64

package text

import (
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/font/opentype/tables"
)

// CoreText engine (ADR-005): system font faces are CTFonts. CoreText
// provides their metrics, ink bounds and glyph images and chooses fallback
// fonts; the shaper parses only the shaping tables copied from them
// (shapingFont). Only C APIs are used, so no Objective-C runtime and no
// particular thread is needed: discovery, fallback queries and table copies run
// under FontSystem.mu, while ctFace's immutable CTFontRef handles concurrent
// extents and bitmap rasterization (with local CGBitmapContext) from
// GlyphRasterizer.

const (
	pathLibSystem      = "/usr/lib/libSystem.B.dylib"
	pathCoreFoundation = "/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation"
	pathCoreGraphics   = "/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics"
	pathCoreText       = "/System/Library/Frameworks/CoreText.framework/CoreText"

	cfNumberSInt32Type            = 3
	cfNumberFloat64Type           = 6
	cfStringEncodingUTF8          = 0x08000100
	cgImageAlphaOnly              = 7
	cgImageAlphaPremultipliedLast = 1
	cgTextFillStroke              = 2
	cgLineCapRound                = 1
	cgLineJoinRound               = 1
	ctFontUIFontSystem            = 2
	ctTraitItalic                 = 1 << 0
	ctTraitColorGlyphs            = 1 << 13
)

type cgPoint struct{ x, y float64 }

type cgRect struct{ x, y, w, h float64 }

type cfRange struct{ location, length int }

var (
	ctOnce sync.Once
	ctErr  error

	ctMemcpy func(dst unsafe.Pointer, src uintptr, n uintptr) uintptr

	cfRelease                                func(cf uintptr)
	cfArrayGetCount                          func(a uintptr) int
	cfArrayGetValueAtIndex                   func(a uintptr, i int) uintptr
	cfDataCreate                             func(alloc uintptr, bytes *byte, length int) uintptr
	cfDataGetLength                          func(d uintptr) int
	cfDataGetBytePtr                         func(d uintptr) uintptr
	cfNumberCreate                           func(alloc uintptr, typ int, value unsafe.Pointer) uintptr
	cfNumberGetValue                         func(n uintptr, typ int, value unsafe.Pointer) bool
	cfDictionaryCreate                       func(alloc uintptr, keys, values *uintptr, n int, keyCB, valueCB uintptr) uintptr
	cfDictionaryGetValue                     func(d, key uintptr) uintptr
	cfSetCreate                              func(alloc uintptr, values *uintptr, n int, callBacks uintptr) uintptr
	cfURLCreateFromFileSystemRepresentation  func(alloc uintptr, path *byte, n int, dir bool) uintptr
	cfURLGetFileSystemRepresentation         func(url uintptr, resolve bool, buf *byte, n int) bool
	cfStringCreateWithCharacters             func(alloc uintptr, chars *uint16, n int) uintptr
	cfStringGetCString                       func(s uintptr, buf *byte, n int, encoding uint32) bool
	cfLocaleCopyPreferredLanguages           func() uintptr
	cfLocaleCopyCurrent                      func() uintptr
	cfLocaleGetIdentifier                    func(l uintptr) uintptr
	cfPreferencesCopyAppValue                func(key, app uintptr) uintptr
	cfGetTypeID                              func(cf uintptr) uintptr
	cfStringGetTypeID                        func() uintptr
	cfPreferencesCurrentApplication          uintptr // kCFPreferencesCurrentApplication
	cfDictKeyCallBacks, cfDictValueCallBacks uintptr // addresses of the kCFType callback structs
	cfSetCallBacks                           uintptr // address of kCFTypeSetCallBacks

	ctFontManagerCreateFontDescriptorsFromURL     func(url uintptr) uintptr
	ctFontManagerCreateFontDescriptorsFromData    func(data uintptr) uintptr
	ctFontDescriptorCreateWithAttributes          func(attrs uintptr) uintptr
	ctFontDescriptorCreateCopyWithAttributes      func(desc, attrs uintptr) uintptr
	ctFontDescriptorCreateMatchingFontDescriptors func(desc, mandatoryAttrs uintptr) uintptr
	ctFontDescriptorCopyAttribute                 func(desc, attr uintptr) uintptr
	ctFontCreateWithFontDescriptor                func(desc uintptr, size float64, matrix *[6]float64) uintptr
	ctFontCreateUIFontForLanguage                 func(uiType uint32, size float64, language uintptr) uintptr
	ctFontCreateCopyWithAttributes                func(font uintptr, size float64, matrix *[6]float64, desc uintptr) uintptr
	ctFontCreateCopyWithSymbolicTraits            func(font uintptr, size float64, matrix *[6]float64, value, mask uint32) uintptr
	ctFontCreateForString                         func(font, str uintptr, r cfRange) uintptr
	// ctFontCreateForStringWithLanguage (macOS 10.15) is nil when missing.
	ctFontCreateForStringWithLanguage func(font, str uintptr, r cfRange, language uintptr) uintptr
	ctFontCopyAttribute               func(font, attr uintptr) uintptr
	ctFontCopyPostScriptName          func(font uintptr) uintptr
	ctFontCopyFamilyName              func(font uintptr) uintptr
	ctFontGetSymbolicTraits           func(font uintptr) uint32
	ctFontCopyVariation               func(font uintptr) uintptr
	ctFontCopyVariationAxes           func(font uintptr) uintptr
	ctFontGetUnitsPerEm               func(font uintptr) uint32
	ctFontGetAscent                   func(font uintptr) float64
	ctFontGetDescent                  func(font uintptr) float64
	ctFontGetLeading                  func(font uintptr) float64
	ctFontCopyTable                   func(font uintptr, tag uint32, options uint32) uintptr
	// The CGRect result (the union of the rects) is ignored: on arm64 it is
	// returned in registers, so leaving it out of the signature is safe.
	ctFontGetBoundingRectsForGlyphs func(font uintptr, orientation uint32, glyphs *uint16, rects *cgRect, n int)
	ctFontDrawGlyphs                func(font uintptr, glyphs *uint16, positions *cgPoint, n int, ctx uintptr)
	// CFString constants.
	ctFontVariationAttribute, ctFontURLAttribute, ctFontNameAttribute uintptr
	ctFontFamilyNameAttribute                                         uintptr
	ctFamilyNameMandatorySet                                          uintptr // immutable CFSet{kCTFontFamilyNameAttribute}
	ctFontTraitsAttribute, ctFontWeightTrait                          uintptr
	ctAxisIdentifierKey, ctAxisDefaultValueKey                        uintptr
	ctAxisMinimumValueKey, ctAxisMaximumValueKey                      uintptr
	cgColorSpaceSRGB                                                  uintptr // created once

	cgBitmapContextCreate                      func(data unsafe.Pointer, w, h, bitsPerComponent, bytesPerRow int, space uintptr, info uint32) uintptr
	cgBitmapContextGetData                     func(ctx uintptr) uintptr
	cgBitmapContextGetBytesPerRow              func(ctx uintptr) int
	cgContextRelease                           func(ctx uintptr)
	cgContextSetShouldAntialias                func(ctx uintptr, on bool)
	cgContextSetAllowsFontSmoothing            func(ctx uintptr, on bool)
	cgContextSetShouldSmoothFonts              func(ctx uintptr, on bool)
	cgContextSetAllowsFontSubpixelPositioning  func(ctx uintptr, on bool)
	cgContextSetShouldSubpixelPositionFonts    func(ctx uintptr, on bool)
	cgContextSetAllowsFontSubpixelQuantization func(ctx uintptr, on bool)
	cgContextSetShouldSubpixelQuantizeFonts    func(ctx uintptr, on bool)
	cgContextSetGrayFillColor                  func(ctx uintptr, gray, alpha float64)
	cgContextSetGrayStrokeColor                func(ctx uintptr, gray, alpha float64)
	cgContextSetTextDrawingMode                func(ctx uintptr, mode int32)
	cgContextSetLineWidth                      func(ctx uintptr, width float64)
	cgContextSetLineJoin                       func(ctx uintptr, join int32)
	cgContextSetLineCap                        func(ctx uintptr, cap int32)
	cgContextScaleCTM                          func(ctx uintptr, sx, sy float64)

	// faceIndex caches OpenType TTC face index resolution by PostScript name.
	faceIndexMu sync.Mutex
	faceIndex   = map[string]otFileFaces{}
)

type otFileFaces struct {
	psOf     []string
	facePS   [][]string
	italicOf []bool
	byPS     map[string]int
}

// coreTextAvailable loads the frameworks once and reports success.
func coreTextAvailable() bool {
	if textEngineDisabledByEnv() {
		return false
	}
	ctOnce.Do(func() { ctErr = loadCoreText() })
	return ctErr == nil
}

func loadCoreText() error {
	open := func(path string) (uintptr, error) {
		h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return 0, fmt.Errorf("text: dlopen %s: %w", path, err)
		}
		return h, nil
	}
	sys, err := open(pathLibSystem)
	if err != nil {
		return err
	}
	cf, err := open(pathCoreFoundation)
	if err != nil {
		return err
	}
	cg, err := open(pathCoreGraphics)
	if err != nil {
		return err
	}
	ct, err := open(pathCoreText)
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&ctMemcpy, sys, "memcpy")

	purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")
	purego.RegisterLibFunc(&cfArrayGetCount, cf, "CFArrayGetCount")
	purego.RegisterLibFunc(&cfArrayGetValueAtIndex, cf, "CFArrayGetValueAtIndex")
	purego.RegisterLibFunc(&cfDataCreate, cf, "CFDataCreate")
	purego.RegisterLibFunc(&cfDataGetLength, cf, "CFDataGetLength")
	purego.RegisterLibFunc(&cfDataGetBytePtr, cf, "CFDataGetBytePtr")
	purego.RegisterLibFunc(&cfNumberCreate, cf, "CFNumberCreate")
	purego.RegisterLibFunc(&cfNumberGetValue, cf, "CFNumberGetValue")
	purego.RegisterLibFunc(&cfDictionaryCreate, cf, "CFDictionaryCreate")
	purego.RegisterLibFunc(&cfDictionaryGetValue, cf, "CFDictionaryGetValue")
	purego.RegisterLibFunc(&cfSetCreate, cf, "CFSetCreate")
	purego.RegisterLibFunc(&cfURLCreateFromFileSystemRepresentation, cf, "CFURLCreateFromFileSystemRepresentation")
	purego.RegisterLibFunc(&cfURLGetFileSystemRepresentation, cf, "CFURLGetFileSystemRepresentation")
	purego.RegisterLibFunc(&cfStringCreateWithCharacters, cf, "CFStringCreateWithCharacters")
	purego.RegisterLibFunc(&cfStringGetCString, cf, "CFStringGetCString")
	purego.RegisterLibFunc(&cfLocaleCopyPreferredLanguages, cf, "CFLocaleCopyPreferredLanguages")
	purego.RegisterLibFunc(&cfLocaleCopyCurrent, cf, "CFLocaleCopyCurrent")
	purego.RegisterLibFunc(&cfLocaleGetIdentifier, cf, "CFLocaleGetIdentifier")
	purego.RegisterLibFunc(&cfPreferencesCopyAppValue, cf, "CFPreferencesCopyAppValue")
	purego.RegisterLibFunc(&cfGetTypeID, cf, "CFGetTypeID")
	purego.RegisterLibFunc(&cfStringGetTypeID, cf, "CFStringGetTypeID")
	if cfDictKeyCallBacks, err = purego.Dlsym(cf, "kCFTypeDictionaryKeyCallBacks"); err != nil {
		return err
	}
	if cfDictValueCallBacks, err = purego.Dlsym(cf, "kCFTypeDictionaryValueCallBacks"); err != nil {
		return err
	}
	if cfSetCallBacks, err = purego.Dlsym(cf, "kCFTypeSetCallBacks"); err != nil {
		return err
	}

	purego.RegisterLibFunc(&ctFontManagerCreateFontDescriptorsFromURL, ct, "CTFontManagerCreateFontDescriptorsFromURL")
	if _, err := purego.Dlsym(ct, "CTFontManagerCreateFontDescriptorsFromData"); err == nil {
		purego.RegisterLibFunc(&ctFontManagerCreateFontDescriptorsFromData, ct, "CTFontManagerCreateFontDescriptorsFromData")
	}
	purego.RegisterLibFunc(&ctFontDescriptorCreateWithAttributes, ct, "CTFontDescriptorCreateWithAttributes")
	purego.RegisterLibFunc(&ctFontDescriptorCreateCopyWithAttributes, ct, "CTFontDescriptorCreateCopyWithAttributes")
	purego.RegisterLibFunc(&ctFontDescriptorCreateMatchingFontDescriptors, ct, "CTFontDescriptorCreateMatchingFontDescriptors")
	purego.RegisterLibFunc(&ctFontDescriptorCopyAttribute, ct, "CTFontDescriptorCopyAttribute")
	purego.RegisterLibFunc(&ctFontCreateWithFontDescriptor, ct, "CTFontCreateWithFontDescriptor")
	purego.RegisterLibFunc(&ctFontCreateUIFontForLanguage, ct, "CTFontCreateUIFontForLanguage")
	purego.RegisterLibFunc(&ctFontCreateCopyWithAttributes, ct, "CTFontCreateCopyWithAttributes")
	purego.RegisterLibFunc(&ctFontCreateCopyWithSymbolicTraits, ct, "CTFontCreateCopyWithSymbolicTraits")
	purego.RegisterLibFunc(&ctFontCreateForString, ct, "CTFontCreateForString")
	if _, err := purego.Dlsym(ct, "CTFontCreateForStringWithLanguage"); err == nil {
		purego.RegisterLibFunc(&ctFontCreateForStringWithLanguage, ct, "CTFontCreateForStringWithLanguage")
	}
	purego.RegisterLibFunc(&ctFontCopyAttribute, ct, "CTFontCopyAttribute")
	purego.RegisterLibFunc(&ctFontCopyPostScriptName, ct, "CTFontCopyPostScriptName")
	purego.RegisterLibFunc(&ctFontCopyFamilyName, ct, "CTFontCopyFamilyName")
	purego.RegisterLibFunc(&ctFontGetSymbolicTraits, ct, "CTFontGetSymbolicTraits")
	purego.RegisterLibFunc(&ctFontCopyVariation, ct, "CTFontCopyVariation")
	purego.RegisterLibFunc(&ctFontCopyVariationAxes, ct, "CTFontCopyVariationAxes")
	purego.RegisterLibFunc(&ctFontGetUnitsPerEm, ct, "CTFontGetUnitsPerEm")
	purego.RegisterLibFunc(&ctFontGetAscent, ct, "CTFontGetAscent")
	purego.RegisterLibFunc(&ctFontGetDescent, ct, "CTFontGetDescent")
	purego.RegisterLibFunc(&ctFontGetLeading, ct, "CTFontGetLeading")
	purego.RegisterLibFunc(&ctFontCopyTable, ct, "CTFontCopyTable")
	purego.RegisterLibFunc(&ctFontGetBoundingRectsForGlyphs, ct, "CTFontGetBoundingRectsForGlyphs")
	purego.RegisterLibFunc(&ctFontDrawGlyphs, ct, "CTFontDrawGlyphs")
	for _, c := range []struct {
		lib  uintptr
		name string
		dst  *uintptr
	}{
		{cf, "kCFPreferencesCurrentApplication", &cfPreferencesCurrentApplication},
		{ct, "kCTFontVariationAttribute", &ctFontVariationAttribute},
		{ct, "kCTFontURLAttribute", &ctFontURLAttribute},
		{ct, "kCTFontNameAttribute", &ctFontNameAttribute},
		{ct, "kCTFontFamilyNameAttribute", &ctFontFamilyNameAttribute},
		{ct, "kCTFontTraitsAttribute", &ctFontTraitsAttribute},
		{ct, "kCTFontWeightTrait", &ctFontWeightTrait},
		{ct, "kCTFontVariationAxisIdentifierKey", &ctAxisIdentifierKey},
		{ct, "kCTFontVariationAxisDefaultValueKey", &ctAxisDefaultValueKey},
		{ct, "kCTFontVariationAxisMinimumValueKey", &ctAxisMinimumValueKey},
		{ct, "kCTFontVariationAxisMaximumValueKey", &ctAxisMaximumValueKey},
	} {
		addr, err := purego.Dlsym(c.lib, c.name)
		if err != nil {
			return err
		}
		ctMemcpy(unsafe.Pointer(c.dst), addr, unsafe.Sizeof(*c.dst))
		if *c.dst == 0 {
			return errors.New("text: " + c.name + " is nil")
		}
	}
	if ctFamilyNameMandatorySet = cfSetCreate(0, &ctFontFamilyNameAttribute, 1, cfSetCallBacks); ctFamilyNameMandatorySet == 0 {
		return errors.New("text: CFSetCreate failed for kCTFontFamilyNameAttribute")
	}

	purego.RegisterLibFunc(&cgBitmapContextCreate, cg, "CGBitmapContextCreate")
	purego.RegisterLibFunc(&cgBitmapContextGetData, cg, "CGBitmapContextGetData")
	purego.RegisterLibFunc(&cgBitmapContextGetBytesPerRow, cg, "CGBitmapContextGetBytesPerRow")
	purego.RegisterLibFunc(&cgContextRelease, cg, "CGContextRelease")
	purego.RegisterLibFunc(&cgContextSetShouldAntialias, cg, "CGContextSetShouldAntialias")
	purego.RegisterLibFunc(&cgContextSetAllowsFontSmoothing, cg, "CGContextSetAllowsFontSmoothing")
	purego.RegisterLibFunc(&cgContextSetShouldSmoothFonts, cg, "CGContextSetShouldSmoothFonts")
	purego.RegisterLibFunc(&cgContextSetAllowsFontSubpixelPositioning, cg, "CGContextSetAllowsFontSubpixelPositioning")
	purego.RegisterLibFunc(&cgContextSetShouldSubpixelPositionFonts, cg, "CGContextSetShouldSubpixelPositionFonts")
	purego.RegisterLibFunc(&cgContextSetAllowsFontSubpixelQuantization, cg, "CGContextSetAllowsFontSubpixelQuantization")
	purego.RegisterLibFunc(&cgContextSetShouldSubpixelQuantizeFonts, cg, "CGContextSetShouldSubpixelQuantizeFonts")
	purego.RegisterLibFunc(&cgContextSetGrayFillColor, cg, "CGContextSetGrayFillColor")
	purego.RegisterLibFunc(&cgContextSetGrayStrokeColor, cg, "CGContextSetGrayStrokeColor")
	purego.RegisterLibFunc(&cgContextSetTextDrawingMode, cg, "CGContextSetTextDrawingMode")
	purego.RegisterLibFunc(&cgContextSetLineWidth, cg, "CGContextSetLineWidth")
	purego.RegisterLibFunc(&cgContextSetLineJoin, cg, "CGContextSetLineJoin")
	purego.RegisterLibFunc(&cgContextSetLineCap, cg, "CGContextSetLineCap")
	purego.RegisterLibFunc(&cgContextScaleCTM, cg, "CGContextScaleCTM")
	var cgColorSpaceCreateWithName func(name uintptr) uintptr
	purego.RegisterLibFunc(&cgColorSpaceCreateWithName, cg, "CGColorSpaceCreateWithName")
	addr, err := purego.Dlsym(cg, "kCGColorSpaceSRGB")
	if err != nil {
		return err
	}
	var name uintptr
	ctMemcpy(unsafe.Pointer(&name), addr, unsafe.Sizeof(name))
	if cgColorSpaceSRGB = cgColorSpaceCreateWithName(name); cgColorSpaceSRGB == 0 {
		return errors.New("text: no sRGB color space")
	}
	return nil
}

func releaseCF(cf uintptr) {
	if cf != 0 {
		cfRelease(cf)
	}
}

func cfNumberValue(n uintptr, typ int, dst unsafe.Pointer) bool {
	return n != 0 && cfNumberGetValue(n, typ, dst)
}

type cfReleaseRefs struct {
	once sync.Once
	done atomic.Bool
	a, b uintptr
}

func (r *cfReleaseRefs) release() {
	r.once.Do(func() {
		releaseCF(r.a)
		if r.b != r.a {
			releaseCF(r.b)
		}
		r.a, r.b = 0, 0
		r.done.Store(true)
	})
}

func (r *cfReleaseRefs) released() bool { return r.done.Load() }

// ctReleaseRefs owns the CoreFoundation retain counts for one immutable pair
// of CTFontRef handles (font and draw) shared by FontSystem and any lock-free
// GlyphRasterizer instances that have retained it. It must not point back to
// ctFace or GlyphRasterizer.
type ctReleaseRefs struct {
	refCount atomic.Int64
	font     atomic.Uintptr
	draw     atomic.Uintptr
	upem     float64
	done     atomic.Bool
}

func newCTReleaseRefs(fontRef, drawRef uintptr, upem float64) *ctReleaseRefs {
	refs := &ctReleaseRefs{upem: upem}
	refs.refCount.Store(1)
	refs.font.Store(fontRef)
	refs.draw.Store(drawRef)
	return refs
}

func (r *ctReleaseRefs) tryRetain() bool {
	if r == nil {
		return false
	}
	for {
		n := r.refCount.Load()
		if n <= 0 {
			return false
		}
		if r.refCount.CompareAndSwap(n, n+1) {
			return true
		}
	}
}

func (r *ctReleaseRefs) release() {
	if r == nil {
		return
	}
	if r.refCount.Add(-1) == 0 {
		f := r.font.Swap(0)
		d := r.draw.Swap(0)
		releaseCF(f)
		if d != f {
			releaseCF(d)
		}
		r.done.Store(true)
	}
}

func (r *ctReleaseRefs) released() bool { return r == nil || r.done.Load() }

// ctRasterRefs collects references retained by one GlyphRasterizer without
// pointing back to the rasterizer so runtime.AddCleanup can reclaim them if
// Close is omitted.
type ctRasterRefs struct {
	refs []*ctReleaseRefs
}

func (c *ctRasterRefs) add(r *ctReleaseRefs) bool {
	if c == nil || r == nil {
		return false
	}
	first := len(c.refs) == 0
	c.refs = append(c.refs, r)
	return first
}

func (c *ctRasterRefs) releaseAll() {
	if c == nil {
		return
	}
	for i, r := range c.refs {
		r.release()
		c.refs[i] = nil
	}
	c.refs = nil
}

// ctFace is a face backed by CoreText. font is the face at size upem, so
// CoreText's metrics and bounds are font units; draw is font, or for
// synthetic obliques the same face with the slant in its matrix. All native
// calls acquire a retained reference from refs rather than reading raw handles.
type ctFace struct {
	upem    float64
	refs    *ctReleaseRefs
	closed  atomic.Bool
	cleanup runtime.Cleanup
}

func (c *ctFace) close() {
	if c == nil || c.refs == nil {
		return
	}
	if c.closed.CompareAndSwap(false, true) {
		c.cleanup.Stop()
		c.refs.release()
	}
}

func (c *ctFace) tryRetain() *ctReleaseRefs {
	if c == nil || c.refs == nil || c.closed.Load() {
		return nil
	}
	if !c.refs.tryRetain() {
		return nil
	}
	return c.refs
}

// newCTFace opens face index of the font file at path. Variable faces get
// explicit wght and opsz coordinates, the same ones the shaper uses, so
// CoreText does not pick an optical size from the point size.
func newCTFace(path string, index int, variable bool, wght, opsz float32, oblique bool) (*ctFace, error) {
	return newCTFacePS(path, index, "", variable, wght, opsz, oblique)
}

func newCTFacePS(path string, index int, psName string, variable bool, wght, opsz float32, oblique bool) (*ctFace, error) {
	if path == "" {
		return nil, errors.New("text: CoreText: empty path")
	}
	p := []byte(path)
	url := cfURLCreateFromFileSystemRepresentation(0, &p[0], len(p), false)
	if url == 0 {
		return nil, fmt.Errorf("text: CoreText: bad path %s", path)
	}
	defer releaseCF(url)
	descs := ctFontManagerCreateFontDescriptorsFromURL(url)
	if descs == 0 {
		return nil, fmt.Errorf("text: CoreText cannot read %s", path)
	}
	defer releaseCF(descs)
	var altPS []string
	if cfArrayGetCount(descs) > 1 {
		info := loadOTFileFaces(path)
		if index >= 0 && index < len(info.facePS) {
			altPS = info.facePS[index]
		}
		if psName == "" && index >= 0 && index < len(info.psOf) {
			psName = info.psOf[index]
		}
	}
	desc, err := matchCTDescriptor(descs, psName, altPS, path, index)
	if err != nil {
		return nil, err
	}
	return newCTFaceFromDescriptor(desc, path, index, variable, wght, opsz, oblique)
}

// newCTFaceFromData creates a non-process-global CoreText face from in-memory
// font bytes via CTFontManagerCreateFontDescriptorsFromData (ADR-059 §4.3).
func newCTFaceFromData(data []byte, index int, variable bool, wght, opsz float32, oblique bool) (*ctFace, error) {
	return newCTFaceFromDataPS(data, index, "", variable, wght, opsz, oblique)
}

func newCTFaceFromDataPS(data []byte, index int, psName string, variable bool, wght, opsz float32, oblique bool) (*ctFace, error) {
	if len(data) == 0 || ctFontManagerCreateFontDescriptorsFromData == nil {
		return nil, errors.New("text: CoreText is not available")
	}
	cfData := cfDataCreate(0, &data[0], len(data))
	if cfData == 0 {
		return nil, errors.New("text: CoreText: CFDataCreate failed")
	}
	defer releaseCF(cfData)
	descs := ctFontManagerCreateFontDescriptorsFromData(cfData)
	if descs == 0 {
		return nil, errors.New("text: CoreText cannot read font data")
	}
	defer releaseCF(descs)
	var altPS []string
	if cfArrayGetCount(descs) > 1 {
		if lds, err := ot.NewLoaders(ot.NewSlicedResource(data)); err == nil && index >= 0 && index < len(lds) {
			basePS, instPS := loaderAllPSNames(lds[index])
			if psName == "" {
				psName = basePS
			}
			altPS = append(altPS, basePS)
			altPS = append(altPS, instPS...)
		}
	}
	desc, err := matchCTDescriptor(descs, psName, altPS, "<memory>", index)
	if err != nil {
		return nil, err
	}
	return newCTFaceFromDescriptor(desc, "<memory>", index, variable, wght, opsz, oblique)
}

func matchCTDescriptor(descs uintptr, psName string, altPS []string, source string, index int) (uintptr, error) {
	n := cfArrayGetCount(descs)
	if n <= 0 {
		return 0, fmt.Errorf("text: CoreText: no descriptors in %s", source)
	}
	if n == 1 && psName == "" && len(altPS) == 0 {
		return cfArrayGetValueAtIndex(descs, 0), nil
	}

	descPS := make([]string, n)
	descHandles := make([]uintptr, n)
	for i := range n {
		d := cfArrayGetValueAtIndex(descs, i)
		descHandles[i] = d
		if d != 0 {
			descPS[i] = cfString(ctFontDescriptorCopyAttribute(d, ctFontNameAttribute))
		}
	}

	// 1. Exact PostScript name match.
	if psName != "" {
		for i := range n {
			if descHandles[i] != 0 && descPS[i] == psName {
				return descHandles[i], nil
			}
		}
	}

	// 2. Match any PostScript name associated with the target OpenType face
	// (base name ID 6 first, then fvar named-instance PostScript names).
	for _, cand := range altPS {
		if cand == "" {
			continue
		}
		for i := range n {
			if descHandles[i] != 0 && descPS[i] == cand {
				return descHandles[i], nil
			}
		}
	}

	// 3. Stem + italic-polarity match (never crossing Upright <-> Italic).
	target := psName
	if target == "" {
		for _, cand := range altPS {
			if cand != "" {
				target = cand
				break
			}
		}
	}
	if stem := stripPSVariant(target); stem != "" {
		wantItalic := isPSItalic(target)
		best := -1
		bestScore := -1
		for i := range n {
			if descHandles[i] == 0 || descPS[i] == "" {
				continue
			}
			if stripPSVariant(descPS[i]) != stem || isPSItalic(descPS[i]) != wantItalic {
				continue
			}
			score := psFallbackWeightScore(descPS[i])
			if score > bestScore {
				best = i
				bestScore = score
			}
		}
		if best >= 0 {
			return descHandles[best], nil
		}
	}

	if index < 0 || index >= n {
		return 0, fmt.Errorf("text: CoreText: face index %d out of range in %s", index, source)
	}
	return descHandles[index], nil
}

func newCTFaceFromDescriptor(desc uintptr, source string, index int, variable bool, wght, opsz float32, oblique bool) (*ctFace, error) {
	if variable {
		var keys, values []uintptr
		if wght > 0 {
			keys = append(keys, cfInt32(int32(tagWght)))
			values = append(values, cfFloat64(float64(wght)))
		}
		if opsz > 0 {
			keys = append(keys, cfInt32(int32(tagOpsz)))
			values = append(values, cfFloat64(float64(opsz)))
		}
		if len(keys) > 0 {
			vars := cfDictionary(keys, values)
			if vars == 0 {
				return nil, fmt.Errorf("text: CoreText: cannot create variation dict of %s", source)
			}
			attrs := cfDictionary([]uintptr{ctFontVariationAttribute}, []uintptr{vars})
			if attrs == 0 {
				return nil, fmt.Errorf("text: CoreText: cannot create variation attrs of %s", source)
			}
			desc = ctFontDescriptorCreateCopyWithAttributes(desc, attrs)
			releaseCF(attrs)
			if desc == 0 {
				return nil, fmt.Errorf("text: CoreText: cannot set variations of %s", source)
			}
			defer releaseCF(desc)
		}
	}
	probe := ctFontCreateWithFontDescriptor(desc, 12, nil)
	if probe == 0 {
		return nil, fmt.Errorf("text: CoreText cannot open face %d of %s", index, source)
	}
	upem := float64(ctFontGetUnitsPerEm(probe))
	releaseCF(probe)
	if upem <= 0 {
		return nil, fmt.Errorf("text: CoreText: no units per em in %s", source)
	}
	fontRef := ctFontCreateWithFontDescriptor(desc, upem, nil)
	drawRef := fontRef
	if oblique {
		m := [6]float64{1, 0, obliqueSkew, 1, 0, 0}
		drawRef = ctFontCreateWithFontDescriptor(desc, upem, &m)
	}
	if fontRef == 0 || drawRef == 0 {
		releaseCF(fontRef)
		if drawRef != fontRef {
			releaseCF(drawRef)
		}
		return nil, fmt.Errorf("text: CoreText cannot open face %d of %s", index, source)
	}
	refs := newCTReleaseRefs(fontRef, drawRef, upem)
	c := &ctFace{upem: upem, refs: refs}
	c.cleanup = runtime.AddCleanup(c, (*ctReleaseRefs).release, refs)
	return c, nil
}

func cfInt32(v int32) uintptr { return cfNumberCreate(0, cfNumberSInt32Type, unsafe.Pointer(&v)) }

func cfFloat64(v float64) uintptr { return cfNumberCreate(0, cfNumberFloat64Type, unsafe.Pointer(&v)) }

// cfDictionary creates a CFDictionary and releases keys and values (the
// dictionary retains them).
func cfDictionary(keys, values []uintptr) uintptr {
	if len(keys) == 0 || len(keys) != len(values) {
		return 0
	}
	for i := range keys {
		if keys[i] == 0 || values[i] == 0 {
			for _, v := range values {
				if v != 0 {
					cfRelease(v)
				}
			}
			for _, k := range keys {
				if k != 0 && k != ctFontVariationAttribute {
					cfRelease(k)
				}
			}
			return 0
		}
	}
	d := cfDictionaryCreate(0, &keys[0], &values[0], len(keys), cfDictKeyCallBacks, cfDictValueCallBacks)
	for _, v := range values {
		if v != 0 {
			cfRelease(v)
		}
	}
	for _, k := range keys {
		if k != 0 && k != ctFontVariationAttribute {
			cfRelease(k)
		}
	}
	return d
}

// hasTable reports whether the face contains the given OpenType table without
// copying its payload into Go memory.
func (c *ctFace) hasTable(tag ot.Tag) bool {
	ref := c.tryRetain()
	if ref == nil {
		return false
	}
	defer ref.release()
	f := ref.font.Load()
	if f == 0 {
		return false
	}
	d := ctFontCopyTable(f, uint32(tag), 0)
	if d == 0 {
		return false
	}
	releaseCF(d)
	return true
}

// table copies one font table; nil when the font has none.
func (c *ctFace) table(tag ot.Tag) []byte {
	ref := c.tryRetain()
	if ref == nil {
		return nil
	}
	defer ref.release()
	f := ref.font.Load()
	if f == 0 {
		return nil
	}
	d := ctFontCopyTable(f, uint32(tag), 0)
	if d == 0 {
		return nil
	}
	defer releaseCF(d)
	n := cfDataGetLength(d)
	if n <= 0 {
		return nil
	}
	b := make([]byte, n)
	ctMemcpy(unsafe.Pointer(&b[0]), cfDataGetBytePtr(d), uintptr(n))
	return b
}

func (c *ctFace) shapingFont() (*font.Font, error) { return shapingFont(c.table, c.hasTable) }

// metrics returns the ascent, descent (positive) and line gap in font units.
func (c *ctFace) metrics() (asc, desc, gap, upem float64) {
	ref := c.tryRetain()
	if ref == nil {
		return 0, 0, 0, 0
	}
	defer ref.release()
	f := ref.font.Load()
	if f == 0 {
		return 0, 0, 0, 0
	}
	return ctFontGetAscent(f), ctFontGetDescent(f), ctFontGetLeading(f), ref.upem
}

// extents returns the ink bounds of an upright glyph in font units, in
// go-text's convention (YBearing is the top, Height is negative).
func (c *ctFace) extents(gid font.GID) (font.GlyphExtents, bool) {
	ref := c.tryRetain()
	if ref == nil {
		return font.GlyphExtents{}, false
	}
	defer ref.release()
	return ref.extents(gid)
}

func (r *ctReleaseRefs) extents(gid font.GID) (font.GlyphExtents, bool) {
	defer runtime.KeepAlive(r)
	if r == nil || gid > math.MaxUint16 {
		return font.GlyphExtents{}, false
	}
	f := r.font.Load()
	if f == 0 {
		return font.GlyphExtents{}, false
	}
	g := uint16(gid)
	var rect cgRect
	ctFontGetBoundingRectsForGlyphs(f, 0, &g, &rect, 1)
	if rect.w <= 0 || rect.h <= 0 {
		return font.GlyphExtents{}, false
	}
	return font.GlyphExtents{XBearing: float32(rect.x), YBearing: float32(rect.y + rect.h), Width: float32(rect.w), Height: float32(-rect.h)}, true
}

// rasterize renders a w×h coverage mask of gid at k pixels per font unit,
// with the pen at (ox, baseline) pixels from the mask's left and bottom
// edges. When bold is true, CoreGraphics draws fill+stroke with a rounded
// stroke width of upem/24 in user space (= size/24 px).
func (c *ctFace) rasterize(gid font.GID, k, ox, baseline float64, w, h int, bold bool) *image.Alpha {
	ref := c.tryRetain()
	if ref == nil {
		return nil
	}
	defer ref.release()
	return ref.rasterize(gid, k, ox, baseline, w, h, bold)
}

func (r *ctReleaseRefs) rasterize(gid font.GID, k, ox, baseline float64, w, h int, bold bool) *image.Alpha {
	if r == nil || w <= 0 || h <= 0 {
		return nil
	}
	m := image.NewAlpha(image.Rect(0, 0, w, h))
	if !r.draw1(gid, k, ox, baseline, h, 0, cgImageAlphaOnly, m.Pix, m.Stride, bold) {
		return nil
	}
	return m
}

// rasterizeColor renders gid in color (premultiplied sRGB), placed as in
// rasterize.
func (c *ctFace) rasterizeColor(gid font.GID, k, ox, baseline float64, w, h int) *image.RGBA {
	ref := c.tryRetain()
	if ref == nil {
		return nil
	}
	defer ref.release()
	return ref.rasterizeColor(gid, k, ox, baseline, w, h)
}

func (r *ctReleaseRefs) rasterizeColor(gid font.GID, k, ox, baseline float64, w, h int) *image.RGBA {
	if r == nil || w <= 0 || h <= 0 {
		return nil
	}
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	if !r.draw1(gid, k, ox, baseline, h, cgColorSpaceSRGB, cgImageAlphaPremultipliedLast, m.Pix, m.Stride, false) {
		return nil
	}
	return m
}

// draw1 draws one glyph into a new bitmap context with the given color
// space and pixel format, and copies its h rows of stride bytes to pix (top
// row first).
func (r *ctReleaseRefs) draw1(gid font.GID, k, ox, baseline float64, h int, space uintptr, info uint32, pix []byte, stride int, bold bool) bool {
	if r == nil || gid > math.MaxUint16 || h <= 0 || stride <= 0 || len(pix) < h*stride {
		return false
	}
	drawRef := r.draw.Load()
	if drawRef == 0 {
		return false
	}
	w := stride
	if info == cgImageAlphaPremultipliedLast {
		w = stride / 4
	}
	if w <= 0 {
		return false
	}
	ctx := cgBitmapContextCreate(nil, w, h, 8, 0, space, info)
	if ctx == 0 {
		return false
	}
	defer cgContextRelease(ctx)
	cgContextSetShouldAntialias(ctx, true)
	cgContextSetAllowsFontSmoothing(ctx, false)
	cgContextSetShouldSmoothFonts(ctx, false)
	cgContextSetAllowsFontSubpixelPositioning(ctx, true)
	cgContextSetShouldSubpixelPositionFonts(ctx, true)
	cgContextSetAllowsFontSubpixelQuantization(ctx, false)
	cgContextSetShouldSubpixelQuantizeFonts(ctx, false)
	cgContextSetGrayFillColor(ctx, 1, 1)
	if bold {
		cgContextSetGrayStrokeColor(ctx, 1, 1)
		cgContextSetTextDrawingMode(ctx, cgTextFillStroke)
		cgContextSetLineJoin(ctx, cgLineJoinRound)
		cgContextSetLineCap(ctx, cgLineCapRound)
		cgContextSetLineWidth(ctx, r.upem/24)
	}
	cgContextScaleCTM(ctx, k, k)
	g := uint16(gid)
	pos := cgPoint{ox / k, baseline / k}
	ctFontDrawGlyphs(drawRef, &g, &pos, 1, ctx)
	runtime.KeepAlive(r)
	data, src := cgBitmapContextGetData(ctx), cgBitmapContextGetBytesPerRow(ctx)
	if data == 0 || src < stride {
		return false
	}
	for y := range h {
		ctMemcpy(unsafe.Pointer(&pix[y*stride]), data+uintptr(y*src), uintptr(stride))
	}
	return true
}

// ctQuery is the font fallback queries start from: the system UI font at a
// weight, logical size and slant. AppKit text in the system font
// (systemFontOfSize:weight:, its italic and its monospaced variant) falls
// back the way this font does (ADR-008).
type ctQuery struct {
	font    uintptr
	refs    *cfReleaseRefs
	cleanup runtime.Cleanup
}

func (q *ctQuery) close() {
	if q == nil || q.refs == nil {
		return
	}
	q.cleanup.Stop()
	q.refs.release()
	q.font = 0
}

// newCTQuery creates the query font; nil if CoreText fails.
func newCTQuery(w Weight, italic bool, size float64) *ctQuery {
	ui := ctFontCreateUIFontForLanguage(ctFontUIFontSystem, size, 0)
	if ui == 0 {
		return nil
	}
	defer releaseCF(ui)
	// cfDictionary would release the constant keys.
	weight := cfFloat64(nsWeight(w))
	if weight == 0 {
		return nil
	}
	traits := cfDictionaryCreate(0, &ctFontWeightTrait, &weight, 1, cfDictKeyCallBacks, cfDictValueCallBacks)
	releaseCF(weight)
	if traits == 0 {
		return nil
	}
	attrs := cfDictionaryCreate(0, &ctFontTraitsAttribute, &traits, 1, cfDictKeyCallBacks, cfDictValueCallBacks)
	releaseCF(traits)
	if attrs == 0 {
		return nil
	}
	desc := ctFontDescriptorCreateWithAttributes(attrs)
	releaseCF(attrs)
	if desc == 0 {
		return nil
	}
	defer releaseCF(desc)
	f := ctFontCreateCopyWithAttributes(ui, 0, nil, desc)
	if f == 0 {
		return nil
	}
	if italic {
		if it := ctFontCreateCopyWithSymbolicTraits(f, 0, nil, ctTraitItalic, ctTraitItalic); it != 0 {
			releaseCF(f)
			f = it
		}
	}
	refs := &cfReleaseRefs{a: f}
	q := &ctQuery{font: f, refs: refs}
	q.cleanup = runtime.AddCleanup(q, (*cfReleaseRefs).release, refs)
	return q
}

// fallback asks CoreText which font draws s after the query font, the way
// its own text layout falls back, for text in language lang (a BCP 47 tag;
// "": the system's preferred languages). ok is false when that font has no
// file.
func (q *ctQuery) fallback(s []rune, lang string) (ctFontRef, bool) {
	defer runtime.KeepAlive(q)
	return ctFallback(q.font, s, lang)
}

// nsWeights are the NSFontWeight values of CSS weights 100, 200, ... 900.
var nsWeights = [...]float64{-0.8, -0.6, -0.4, 0, 0.23, 0.3, 0.4, 0.56, 0.62}

// nsWeight converts a CSS weight to the weight trait CoreText matches
// system fonts by, interpolating between the standard weights.
func nsWeight(w Weight) float64 {
	x := min(max(float64(w), 100), 900)/100 - 1
	i := min(int(x), len(nsWeights)-2)
	return nsWeights[i] + (x-float64(i))*(nsWeights[i+1]-nsWeights[i])
}

func ctFallback(base uintptr, s []rune, lang string) (ctFontRef, bool) {
	u := utf16.Encode(s)
	if len(u) == 0 {
		return ctFontRef{}, false
	}
	str := cfStringCreateWithCharacters(0, &u[0], len(u))
	if str == 0 {
		return ctFontRef{}, false
	}
	defer cfRelease(str)
	var f uintptr
	if lang != "" && ctFontCreateForStringWithLanguage != nil {
		if l := cfStringFrom(lang); l != 0 {
			f = ctFontCreateForStringWithLanguage(base, str, cfRange{0, len(u)}, l)
			cfRelease(l)
		}
	}
	if f == 0 {
		f = ctFontCreateForString(base, str, cfRange{0, len(u)})
	}
	if f == 0 {
		return ctFontRef{}, false
	}
	defer cfRelease(f)
	return ctResolve(f)
}

// ctEmojiFont returns the font CoreText draws color emoji with.
func ctEmojiFont() (ctFontRef, bool) {
	ui := ctFontCreateUIFontForLanguage(ctFontUIFontSystem, textOpticalSize, 0)
	if ui == 0 {
		return ctFontRef{}, false
	}
	defer cfRelease(ui)
	return ctFallback(ui, []rune{0x1F600}, "")
}

// ctResolve describes a CTFont.
func ctResolve(f uintptr) (ctFontRef, bool) {
	url := ctFontCopyAttribute(f, ctFontURLAttribute)
	if url == 0 {
		return ctFontRef{}, false
	}
	var buf [1024]byte
	ok := cfURLGetFileSystemRepresentation(url, true, &buf[0], len(buf))
	cfRelease(url)
	if !ok {
		return ctFontRef{}, false
	}
	ps := cfString(ctFontCopyPostScriptName(f))
	ref := ctFontRef{path: cString(buf[:]), family: cfString(ctFontCopyFamilyName(f)), ps: ps}
	if ref.index, ok = otFaceIndex(ref.path, ps); !ok {
		return ctFontRef{}, false
	}
	traits := ctFontGetSymbolicTraits(f)
	ref.color, ref.italic = traits&ctTraitColorGlyphs != 0, traits&ctTraitItalic != 0
	ref.variable, ref.wght, ref.omin, ref.omax = ctAxes(f)
	return ref, true
}

func loaderAllPSNames(ld *ot.Loader) (base string, instances []string) {
	raw, err := ld.RawTable(tagName)
	if err != nil {
		return "", nil
	}
	names, _, err := tables.ParseName(raw)
	if err != nil {
		return "", nil
	}
	base = strings.TrimSpace(names.Name(6))
	if ld.HasTable(tagFvar) {
		if fraw, err := ld.RawTable(tagFvar); err == nil {
			if fv, _, err := tables.ParseFvar(fraw); err == nil {
				for _, inst := range fv.FvarRecords.Instances {
					id := inst.PostScriptNameID
					// Per OpenType fvar specification, PostScriptNameID must be 6 or in [256, 32767].
					if (id < 256 && id != 6) || id >= 32768 {
						continue
					}
					if ips := strings.TrimSpace(names.Name(tables.NameID(id))); ips != "" && ips != base {
						instances = append(instances, ips)
					}
				}
			}
		}
	}
	return base, instances
}

func stripPSVariant(ps string) string {
	if i := strings.IndexAny(ps, "-_"); i > 0 {
		return ps[:i]
	}
	return ps
}

func psVariant(ps string) string {
	if i := strings.IndexAny(ps, "-_"); i >= 0 && i+1 < len(ps) {
		return ps[i+1:]
	}
	return ps
}

func isPSItalic(ps string) bool {
	v := strings.ToLower(psVariant(ps))
	return strings.Contains(v, "italic") ||
		strings.Contains(v, "oblique") ||
		strings.Contains(v, "slanted") ||
		strings.Contains(v, "kursiv") ||
		strings.HasSuffix(v, "-it") ||
		strings.HasSuffix(v, "_it") ||
		v == "it" ||
		strings.HasSuffix(v, "-obl") ||
		strings.HasSuffix(v, "_obl") ||
		v == "obl"
}

func psFallbackWeightScore(ps string) int {
	v := strings.ToLower(psVariant(ps))
	hasSep := strings.ContainsAny(ps, "-_")
	extreme := strings.Contains(v, "thin") || strings.Contains(v, "light") ||
		strings.Contains(v, "black") || strings.Contains(v, "heavy") ||
		strings.Contains(v, "ultra") || strings.Contains(v, "extra")
	switch {
	case strings.Contains(v, "regular"), strings.Contains(v, "roman"), strings.Contains(v, "book"), strings.Contains(v, "normal"):
		return 4
	case v == "italic" || v == "oblique" || v == "slanted" || v == "kursiv" || v == "it" || v == "obl":
		return 3
	case !hasSep && !extreme && !strings.Contains(v, "bold"):
		return 3
	case !extreme && !strings.Contains(v, "bold"):
		return 2
	case !extreme:
		return 1
	default:
		return 0
	}
}

func isLoaderItalic(ld *ot.Loader, ps string) bool {
	if raw, err := ld.RawTable(tagOS2); err == nil {
		if os2, _, err := tables.ParseOs2(raw); err == nil {
			if os2.FsSelection&((1<<0)|(1<<9)) != 0 {
				return true
			}
		}
	}
	if hd, _, err := font.LoadHeadTable(ld, nil); err == nil && hd.MacStyle&2 != 0 {
		return true
	}
	return isPSItalic(ps)
}

func loadOTFileFaces(path string) otFileFaces {
	if path == "" {
		return otFileFaces{}
	}
	faceIndexMu.Lock()
	info, ok := faceIndex[path]
	faceIndexMu.Unlock()
	if ok {
		return info
	}

	var parsed otFileFaces
	if f, err := os.Open(path); err == nil {
		if lds, err := ot.NewLoaders(f); err == nil {
			parsed.psOf = make([]string, len(lds))
			parsed.facePS = make([][]string, len(lds))
			parsed.italicOf = make([]bool, len(lds))
			parsed.byPS = make(map[string]int, len(lds))
			instsPerFace := make([][]string, len(lds))
			for i, ld := range lds {
				base, insts := loaderAllPSNames(ld)
				parsed.psOf[i] = base
				parsed.italicOf[i] = isLoaderItalic(ld, base)
				instsPerFace[i] = insts
				if base != "" {
					parsed.facePS[i] = append(parsed.facePS[i], base)
					if _, dup := parsed.byPS[base]; !dup {
						parsed.byPS[base] = i
					}
				}
				parsed.facePS[i] = append(parsed.facePS[i], insts...)
			}
			// Register named instance PostScript names after all base names ID 6
			// so a named instance never shadows another face's primary base name.
			for i, insts := range instsPerFace {
				for _, ips := range insts {
					if _, dup := parsed.byPS[ips]; !dup {
						parsed.byPS[ips] = i
					}
				}
			}
		}
		f.Close()
	}

	faceIndexMu.Lock()
	if existing, ok := faceIndex[path]; ok {
		faceIndexMu.Unlock()
		return existing
	}
	faceIndex[path] = parsed
	faceIndexMu.Unlock()
	return parsed
}

func otFacePS(path string, index int) string {
	info := loadOTFileFaces(path)
	if index < 0 || index >= len(info.psOf) {
		return ""
	}
	return info.psOf[index]
}

// otFaceIndex resolves the OpenType TTC face index (into ot.NewLoaders) for ps
// in path, decoupling CoreText descriptor array positions from OpenType offsets.
func otFaceIndex(path, ps string) (int, bool) {
	info := loadOTFileFaces(path)
	if len(info.psOf) == 0 {
		return 0, false
	}
	if ps != "" {
		if i, ok := info.byPS[ps]; ok {
			return i, true
		}
	}
	if len(info.psOf) == 1 {
		return 0, true
	}
	if stem := stripPSVariant(ps); stem != "" {
		wantItalic := isPSItalic(ps)
		for i, otPS := range info.psOf {
			if otPS != "" && stripPSVariant(otPS) == stem && info.italicOf[i] == wantItalic {
				return i, true
			}
		}
		for i, otPS := range info.psOf {
			if otPS != "" && stripPSVariant(otPS) == stem {
				return i, true
			}
		}
	}
	return 0, false
}

func ctVariationValue(f uintptr, id int32, fallback float64) float64 {
	vars := ctFontCopyVariation(f)
	if vars == 0 {
		return fallback
	}
	defer releaseCF(vars)
	key := cfInt32(id)
	if key == 0 {
		return fallback
	}
	defer releaseCF(key)
	var v float64
	if cfNumberValue(cfDictionaryGetValue(vars, key), cfNumberFloat64Type, unsafe.Pointer(&v)) {
		return v
	}
	return fallback
}

// ctAxes returns whether f varies by weight or optical size, its wght coordinate, and its
// opsz axis range (zero when it has none).
func ctAxes(f uintptr) (variable bool, wght, omin, omax float32) {
	axes := ctFontCopyVariationAxes(f)
	if axes == 0 {
		return false, 0, 0, 0
	}
	defer releaseCF(axes)
	num := func(n uintptr) (v float64) {
		cfNumberValue(n, cfNumberFloat64Type, unsafe.Pointer(&v))
		return v
	}
	for i := range cfArrayGetCount(axes) {
		axis := cfArrayGetValueAtIndex(axes, i)
		if axis == 0 {
			continue
		}
		var id int32
		if !cfNumberValue(cfDictionaryGetValue(axis, ctAxisIdentifierKey), cfNumberSInt32Type, unsafe.Pointer(&id)) {
			continue
		}
		switch id {
		case int32(tagOpsz):
			omin, omax = float32(num(cfDictionaryGetValue(axis, ctAxisMinimumValueKey))), float32(num(cfDictionaryGetValue(axis, ctAxisMaximumValueKey)))
		case int32(tagWght):
			v := ctVariationValue(f, id, num(cfDictionaryGetValue(axis, ctAxisDefaultValueKey)))
			variable, wght = true, float32(math.Round(v))
		}
	}
	return variable || omax > omin, wght, omin, omax
}

// cfStringFrom creates a CFString (0 on failure); the caller releases it.
func cfStringFrom(s string) uintptr {
	u := utf16.Encode([]rune(s))
	if len(u) == 0 {
		return 0
	}
	return cfStringCreateWithCharacters(0, &u[0], len(u))
}

// ctPreferredLanguages returns the user's preferred languages (BCP 47
// tags, most preferred first); nil without CoreFoundation.
func ctPreferredLanguages() []string {
	if !coreTextAvailable() {
		return nil
	}
	a := cfLocaleCopyPreferredLanguages()
	if a == 0 {
		return nil
	}
	defer cfRelease(a)
	var out []string
	for i := range cfArrayGetCount(a) {
		if s := cfStringBorrowed(cfArrayGetValueAtIndex(a, i)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// cfPrefString reads a string preference value for the current application.
func cfPrefString(keyName string) string {
	key := cfStringFrom(keyName)
	if key == 0 {
		return ""
	}
	defer releaseCF(key)
	v := cfPreferencesCopyAppValue(key, cfPreferencesCurrentApplication)
	if v == 0 {
		return ""
	}
	defer releaseCF(v)
	if cfGetTypeID(v) != cfStringGetTypeID() {
		return ""
	}
	return cfStringBorrowed(v)
}

// ctRegionalFormat returns the user's region setting as a locale
// identifier ("en_GB", "zh-Hans_CN@calendar=chinese"); "" without
// CoreFoundation. It reads the AppleLocale preference rather than
// CFLocaleCopyCurrent, whose language follows the localizations of the
// main bundle (an English-only bundle gives "en_CN" to a Chinese user),
// so packaged and unpackaged apps agree; CFLocaleCopyCurrent is the
// fallback when the preference is not set.
func ctRegionalFormat() string {
	if !coreTextAvailable() {
		return ""
	}
	if s := cfPrefString("AppleLocale"); s != "" {
		return s
	}
	l := cfLocaleCopyCurrent()
	if l == 0 {
		return ""
	}
	defer releaseCF(l)
	return cfStringBorrowed(cfLocaleGetIdentifier(l))
}

// cfString converts and releases a CFString (0 gives "").
func cfString(s uintptr) string {
	if s == 0 {
		return ""
	}
	defer cfRelease(s)
	return cfStringBorrowed(s)
}

// cfStringBorrowed converts a CFString without releasing it.
func cfStringBorrowed(s uintptr) string {
	if s == 0 {
		return ""
	}
	var buf [512]byte
	if !cfStringGetCString(s, &buf[0], len(buf), cfStringEncodingUTF8) {
		return ""
	}
	return cString(buf[:])
}

func cString(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}

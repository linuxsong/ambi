package text

import (
	"encoding/binary"
	"errors"
	"image"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"github.com/go-text/typesetting/font"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/webglyph"
)

var errFaceIDExhausted = errors.New("text: font face ID space exhausted")

const (
	// maxGlobalFaceID reserves the top built-in icon face IDs and stays within
	// the 23-bit face field of colorGlyphKey (bits 40..62) so normal faces and
	// web glyph epochs never collide with built-in icons or wrap color keys.
	maxGlobalFaceID = (1 << 23) - 1

	// webGlyphMaxGID is the maximum dense 16-bit glyph ID inside one web glyph
	// epoch (1..0xFFFE). It keeps every glyph ID <= 0xFFFF so inkCache caches
	// extents without truncation while avoiding 0 and 0xFFFF.
	webGlyphMaxGID = 0xFFFE

	// defaultMaxWebGlyphEpochs bounds the immutable lightweight descriptors
	// retained permanently in rasterSpecTable across all web glyph epochs.
	// Exhaustion fails closed by refusing new epochs without evicting old ones.
	defaultMaxWebGlyphEpochs = 4096

	// defaultWebGlyphBitmapBytes bounds resident alpha/RGBA pixel and entry
	// metadata bytes in the web glyph bitmap LRU. Evicted bitmaps are
	// re-rasterized on demand from the permanently archived epoch descriptor.
	defaultWebGlyphBitmapBytes = 8 << 20

	// defaultMaxWebGlyphBitmapEntries bounds bitmap LRU entry count so many
	// tiny 1x1 bitmaps cannot bloat the map and doubly linked list.
	defaultMaxWebGlyphBitmapEntries = 4096

	// webGlyphBitmapEntryOverhead accounts for map/list node and image header
	// bytes per cached bitmap entry.
	webGlyphBitmapEntryOverhead = 192

	// maxWebGlyphRequestBytes bounds the serialized size of a single request
	// accepted into caches or forwarded to a provider.
	maxWebGlyphRequestBytes = 64 << 10

	// maxWebGlyphNegEntries and maxWebGlyphNegBytes bound non-pending terminal
	// cache entries per provider generation (StatusNoInk, StatusTooLarge,
	// StatusRejected).
	maxWebGlyphNegEntries    = 4096
	maxWebGlyphNegBytes      = 1 << 20
	webGlyphNegEntryOverhead = 64

	// maxWebGlyphArchiveBytes bounds the cumulative lightweight descriptor and
	// epoch metadata retained permanently across all web glyph epochs until
	// FontSystem.Close. Provider switches do not reset this counter.
	maxWebGlyphArchiveBytes = 32 << 20
	webGlyphDescOverhead    = 256
	webGlyphEpochOverhead   = 256
	webGlyphInkPageBytes    = int(unsafe.Sizeof([256]inkEntry{}))
	webGlyphPtrBytes        = int(unsafe.Sizeof((*webGlyphDesc)(nil)))
)

// WebGlyphEntry holds the allocated Face/Glyph ID pair returned by
// ResolveWebGlyph. When Result.Status is not webglyph.StatusReady, Face and
// Glyph are zero and must not be committed to a scene.
type WebGlyphEntry struct {
	Face  uint32
	Glyph uint32
	Color bool
}

type webBitmapKey struct {
	face uint32
	gid  uint16
}

type webBitmapVal struct {
	alpha *image.Alpha
	rgba  *image.RGBA
}

type webGlyphNegEntry struct {
	status          webglyph.Status
	ascent          float32
	descent         float32
	advance         float32
	clusterPrefixes []float32
	color           bool
}

type webGlyphDesc struct {
	req             webglyph.Request
	clusterPrefixes []float32
	width, height   int
	offsetX         int
	offsetY         int
	bearingX        float32
	bearingY        float32
	ascent          float32
	descent         float32
	advance         float32
	color           bool
}

func newWebGlyphDesc(req webglyph.Request, res webglyph.Result) *webGlyphDesc {
	return &webGlyphDesc{
		req:             cloneWebRequest(req),
		clusterPrefixes: slices.Clone(res.ClusterPrefixes),
		width:           res.Width,
		height:          res.Height,
		offsetX:         int(math.Floor(float64(res.BearingX))),
		offsetY:         int(math.Floor(-float64(res.BearingY))),
		bearingX:        res.BearingX,
		bearingY:        res.BearingY,
		ascent:          res.Ascent,
		descent:         res.Descent,
		advance:         res.Advance,
		color:           res.Color,
	}
}

func (d *webGlyphDesc) extents() font.GlyphExtents {
	return font.GlyphExtents{
		XBearing: d.bearingX,
		YBearing: d.bearingY,
		Width:    float32(d.width),
		Height:   float32(-d.height),
	}
}

func (d *webGlyphDesc) publicResult() webglyph.Result {
	return webglyph.Result{
		Width:           d.width,
		Height:          d.height,
		BearingX:        d.bearingX,
		BearingY:        d.bearingY,
		Ascent:          d.ascent,
		Descent:         d.descent,
		Advance:         d.advance,
		ClusterPrefixes: slices.Clone(d.clusterPrefixes),
		Color:           d.color,
		Status:          webglyph.StatusReady,
	}
}

func sameWebGlyphDesc(desc *webGlyphDesc, res webglyph.Result) bool {
	return res.Color == desc.color &&
		res.Width == desc.width &&
		res.Height == desc.height &&
		res.BearingX == desc.bearingX &&
		res.BearingY == desc.bearingY &&
		res.Ascent == desc.ascent &&
		res.Descent == desc.descent &&
		res.Advance == desc.advance &&
		slices.Equal(res.ClusterPrefixes, desc.clusterPrefixes)
}

type webGlyphResolved struct {
	face uint32
	gid  uint16
	desc *webGlyphDesc
}

// webGlyphEpoch owns the immutable descriptor archive for one permanent faceID
// in either the monochrome (NoColor) or color (ColorBitmap) channel.
type webGlyphEpoch struct {
	faceID   uint32
	color    ColorFormat
	provider webglyph.Provider
	store    *webGlyphStore

	// Guarded by store.mu.
	nextGID uint32
	descs   []*webGlyphDesc // indexed by gid - 1
	ink     inkCache
}

func (ep *webGlyphEpoch) descLocked(gid uint16) *webGlyphDesc {
	if gid == 0 || int(gid) > len(ep.descs) {
		return nil
	}
	return ep.descs[gid-1]
}

func (ep *webGlyphEpoch) rerasterize(desc *webGlyphDesc) (webBitmapVal, bool) {
	res := ep.provider.Rasterize(cloneWebRequest(desc.req))
	if !webglyph.ValidateResult(desc.req, res) || !sameWebGlyphDesc(desc, res) {
		return webBitmapVal{}, false
	}
	return copyWebBitmap(res), true
}

func (ep *webGlyphEpoch) inkBounds(key scene.GlyphKey) (x0, y0, x1, y1 int, ok bool) {
	if !isValidWebGlyphLookup(key.Size, key.Glyph) {
		return 0, 0, 0, 0, false
	}
	gid := uint16(key.Glyph)
	s := ep.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, 0, 0, 0, false
	}
	desc := ep.descLocked(gid)
	if desc == nil {
		return 0, 0, 0, 0, false
	}
	ext := desc.extents()
	if e := ep.ink.get(font.GID(gid)); e != nil {
		ext = e.ext
	}
	if ep.color == ColorBitmap {
		return scaledColorInkBounds(ext, desc.req.Style.SizePx, key.Size)
	}
	if normSize(key.Size) != normSize(desc.req.Style.SizePx) {
		return 0, 0, 0, 0, false
	}
	x0 = int(math.Floor(float64(ext.XBearing)))
	y0 = int(math.Floor(-float64(ext.YBearing)))
	return x0, y0, x0 + int(ext.Width), y0 + int(-ext.Height), true
}

func (ep *webGlyphEpoch) rasterizeMono(key scene.GlyphKey, localInk *inkCache) (*image.Alpha, int, int, bool) {
	if ep.color != NoColor || !isValidWebGlyphLookup(key.Size, key.Glyph) {
		return nil, 0, 0, false
	}
	gid := uint16(key.Glyph)
	bKey := webBitmapKey{face: ep.faceID, gid: gid}
	s := ep.store
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, 0, 0, false
	}
	desc := ep.descLocked(gid)
	if desc == nil || normSize(key.Size) != normSize(desc.req.Style.SizePx) {
		s.mu.Unlock()
		return nil, 0, 0, false
	}
	cacheLocalInkExtents(gid, desc, localInk)
	if bmp, hit := s.bitmaps.get(bKey); hit && bmp.alpha != nil {
		s.mu.Unlock()
		return bmp.alpha, desc.offsetX, desc.offsetY, true
	}
	s.mu.Unlock()

	bmp, ok := ep.rerasterize(desc)
	if !ok || bmp.alpha == nil {
		return nil, 0, 0, false
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, 0, 0, false
	}
	s.putBitmapLocked(bKey, bmp, len(bmp.alpha.Pix))
	s.mu.Unlock()
	return bmp.alpha, desc.offsetX, desc.offsetY, true
}

func (ep *webGlyphEpoch) colorGlyph(face, glyph uint32, size float32) (ColorGlyph, bool) {
	if ep.color != ColorBitmap || !isValidWebGlyphLookup(size, glyph) {
		return ColorGlyph{}, false
	}
	gid := uint16(glyph)
	bKey := webBitmapKey{face: ep.faceID, gid: gid}
	s := ep.store
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ColorGlyph{}, false
	}
	desc := ep.descLocked(gid)
	if desc == nil {
		s.mu.Unlock()
		return ColorGlyph{}, false
	}
	if bmp, hit := s.bitmaps.get(bKey); hit && bmp.rgba != nil {
		s.mu.Unlock()
		return buildWebColorGlyph(face, glyph, size, desc, bmp.rgba)
	}
	s.mu.Unlock()

	bmp, ok := ep.rerasterize(desc)
	if !ok || bmp.rgba == nil {
		return ColorGlyph{}, false
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ColorGlyph{}, false
	}
	s.putBitmapLocked(bKey, bmp, len(bmp.rgba.Pix))
	s.mu.Unlock()
	return buildWebColorGlyph(face, glyph, size, desc, bmp.rgba)
}

func cacheLocalInkExtents(gid uint16, desc *webGlyphDesc, localInk *inkCache) {
	if localInk == nil {
		return
	}
	fg := font.GID(gid)
	if localInk.get(fg) == nil {
		localInk.set(fg, desc.extents(), true)
	}
}

// scaledColorRect computes the float32 placement rectangle and its conservative
// integer pixel bounds shared by buildWebColorGlyph and scaledColorInkBounds
// so ColorGlyph and GlyphInkBounds share an identical domain and the bounds
// always wrap the drawn endpoints even after float32 rounding.
func scaledColorRect(ext font.GlyphExtents, baseSize, size float32) (x, y, w, h float32, ix0, iy0, ix1, iy1 int, ok bool) {
	scale := float64(size) / float64(baseSize)
	if !isPositiveFinite64(scale) {
		return 0, 0, 0, 0, 0, 0, 0, 0, false
	}
	ox := math.Floor(float64(ext.XBearing))
	oy := math.Floor(-float64(ext.YBearing))
	fx, fy := ox*scale, oy*scale
	fw, fh := float64(ext.Width)*scale, float64(-ext.Height)*scale
	if !isFinite64(fx) || !isFinite64(fy) || !isFinite64(fw) || !isFinite64(fh) {
		return 0, 0, 0, 0, 0, 0, 0, 0, false
	}
	x, y, w, h = float32(fx), float32(fy), float32(fw), float32(fh)
	if !isFinite64(float64(x)) || !isFinite64(float64(y)) || !isFinite64(float64(w)) || !isFinite64(float64(h)) {
		return 0, 0, 0, 0, 0, 0, 0, 0, false
	}
	if !(w > 0 && h > 0) {
		return 0, 0, 0, 0, 0, 0, 0, 0, false
	}
	fx0 := math.Floor(float64(x))
	fy0 := math.Floor(float64(y))
	fx1 := math.Ceil(max(float64(x)+float64(w), float64(x+w)))
	fy1 := math.Ceil(max(float64(y)+float64(h), float64(y+h)))
	if !isSafeIntCoord(fx0) || !isSafeIntCoord(fy0) || !isSafeIntCoord(fx1) || !isSafeIntCoord(fy1) {
		return 0, 0, 0, 0, 0, 0, 0, 0, false
	}
	return x, y, w, h, int(fx0), int(fy0), int(fx1), int(fy1), true
}

func scaledColorInkBounds(ext font.GlyphExtents, baseSize, size float32) (x0, y0, x1, y1 int, ok bool) {
	_, _, _, _, x0, y0, x1, y1, ok = scaledColorRect(ext, baseSize, size)
	return x0, y0, x1, y1, ok
}

func buildWebColorGlyph(face, glyph uint32, size float32, desc *webGlyphDesc, rgba *image.RGBA) (ColorGlyph, bool) {
	x, y, w, h, _, _, _, _, ok := scaledColorRect(desc.extents(), desc.req.Style.SizePx, size)
	if !ok {
		return ColorGlyph{}, false
	}
	return ColorGlyph{
		Image: rgba,
		Key:   colorGlyphKey(face, glyph, colorPpem(float64(desc.req.Style.SizePx))),
		X:     x,
		Y:     y,
		W:     w,
		H:     h,
	}, true
}

// webGlyphStore owns the active provider selection, dual-channel epochs, and
// bounded bitmap LRU for one FontSystem. Lock order is strictly FontSystem.mu
// before store.mu; Provider.Rasterize is always invoked with no lock held.
type webGlyphStore struct {
	maxEpochs       int
	bitmapBudget    int
	maxNegBytes     int
	maxArchiveBytes int

	mu           sync.Mutex
	closed       bool
	provider     webglyph.Provider
	providerGen  uint64
	active       [2]*webGlyphEpoch // 0: NoColor, 1: ColorBitmap
	selection    map[string]webGlyphResolved
	negCache     map[string]webGlyphNegEntry
	negBytes     int
	archiveBytes int
	epochCount   int
	bitmaps      *lru[webBitmapKey, webBitmapVal]
}

func newWebGlyphStore() *webGlyphStore {
	budget := defaultWebGlyphBitmapBytes
	maxEnt := defaultMaxWebGlyphBitmapEntries
	return &webGlyphStore{
		maxEpochs:       defaultMaxWebGlyphEpochs,
		bitmapBudget:    budget,
		maxNegBytes:     maxWebGlyphNegBytes,
		maxArchiveBytes: maxWebGlyphArchiveBytes,
		selection:       map[string]webGlyphResolved{},
		negCache:        map[string]webGlyphNegEntry{},
		bitmaps:         newByteLRU[webBitmapKey, webBitmapVal](maxEnt, maxEnt, 0, budget, budget, budget),
	}
}

func (s *webGlyphStore) putBitmapLocked(k webBitmapKey, bmp webBitmapVal, pixBytes int) {
	charge := pixBytes + webGlyphBitmapEntryOverhead
	if s.bitmapBudget <= 0 || pixBytes <= 0 || charge > s.bitmapBudget {
		return
	}
	s.bitmaps.putSized(k, bmp, charge)
}

func (s *webGlyphStore) recordNegative(pGen uint64, key string, ent webGlyphNegEntry) {
	charge := webGlyphNegEntryOverhead + len(key) + len(ent.clusterPrefixes)*4
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.providerGen != pGen || s.maxNegBytes <= 0 || charge > s.maxNegBytes {
		return
	}
	if len(s.negCache) >= maxWebGlyphNegEntries || s.negBytes+charge > s.maxNegBytes {
		clear(s.negCache)
		s.negBytes = 0
	}
	if prev, exists := s.negCache[key]; exists {
		s.negBytes -= webGlyphNegEntryOverhead + len(key) + len(prev.clusterPrefixes)*4
	}
	s.negCache[key] = webGlyphNegEntry{
		status:          ent.status,
		ascent:          ent.ascent,
		descent:         ent.descent,
		advance:         ent.advance,
		clusterPrefixes: slices.Clone(ent.clusterPrefixes),
		color:           ent.color,
	}
	s.negBytes += charge
}

func (s *webGlyphStore) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.provider = nil
	s.active = [2]*webGlyphEpoch{}
	clear(s.selection)
	clear(s.negCache)
	s.negBytes = 0
	s.archiveBytes = 0
	s.bitmaps.clear()
}

// allocFaceIDLocked assigns the next strictly monotonic, never-reused global
// Face ID shared by registered fonts and web glyph epochs. Callers must append
// one corresponding slot (a *faceRec or nil placeholder) to fs.faces.
func (fs *FontSystem) allocFaceIDLocked() (uint32, bool) {
	if fs.closed || fs.nextFaceID >= maxGlobalFaceID || uint64(fs.nextFaceID) >= uint64(math.MaxInt) {
		return 0, false
	}
	fs.nextFaceID++
	return fs.nextFaceID, true
}

// SetWebGlyphProvider installs or clears (when nil) the webglyph.Provider used
// by fs. Switching or clearing the provider seals the current active epochs,
// clears the active selection and negative caches, and increments Generation.
// Previously allocated epoch face IDs remain permanently archived in
// rasterSpecTable with their original provider until fs.Close so in-flight
// scenes stay renderable.
func (fs *FontSystem) SetWebGlyphProvider(p webglyph.Provider) {
	if fs == nil {
		return
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed {
		return
	}
	if fs.webGlyph == nil {
		if p == nil {
			return
		}
		fs.webGlyph = newWebGlyphStore()
	}
	s := fs.webGlyph
	s.mu.Lock()
	if sameWebProvider(s.provider, p) {
		s.mu.Unlock()
		return
	}
	s.provider = p
	s.providerGen++
	s.active = [2]*webGlyphEpoch{}
	clear(s.selection)
	clear(s.negCache)
	s.negBytes = 0
	s.mu.Unlock()
	fs.invalidateAfterRegisterLocked()
}

// WebGlyphProvider returns the currently configured webglyph.Provider, or nil
// when disabled or closed.
func (fs *FontSystem) WebGlyphProvider() webglyph.Provider {
	if fs == nil {
		return nil
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed || fs.webGlyph == nil {
		return nil
	}
	s := fs.webGlyph
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.provider
}

// ResolveWebGlyph resolves req through the configured webglyph.Provider. On
// StatusReady it allocates (or reuses) a dense 16-bit glyph ID inside the
// active monochrome or color epoch and returns validated metadata (pixels are
// fetched lazily via RasterizeGlyph or ColorGlyph; returned pixel buffers are
// shared read-only and must not be mutated by callers). StatusPending is never
// negatively cached and never yields a Face or Glyph ID. StatusNoInk preserves
// validated Advance and ClusterPrefixes across cache hits.
func (fs *FontSystem) ResolveWebGlyph(req webglyph.Request) (WebGlyphEntry, webglyph.Result) {
	if fs == nil || !webglyph.ValidRequest(req) || req.Style.SizePx > maxFontSize || normSize(req.Style.SizePx) == 0 {
		return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusRejected}
	}
	if webGlyphRequestBytes(req) > maxWebGlyphRequestBytes {
		return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusRejected}
	}
	fs.mu.Lock()
	if fs.closed || fs.webGlyph == nil {
		fs.mu.Unlock()
		return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusRejected}
	}
	s := fs.webGlyph
	fs.mu.Unlock()

	key := encodeWebGlyphKey(req)
	s.mu.Lock()
	if s.closed || s.provider == nil {
		s.mu.Unlock()
		return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusRejected}
	}
	if prev, ok := s.selection[key]; ok {
		entry := WebGlyphEntry{Face: prev.face, Glyph: uint32(prev.gid), Color: prev.desc.color}
		res := prev.desc.publicResult()
		s.mu.Unlock()
		return entry, res
	}
	if ent, ok := s.negCache[key]; ok {
		res := webglyph.Result{
			Status:          ent.status,
			Ascent:          ent.ascent,
			Descent:         ent.descent,
			Advance:         ent.advance,
			ClusterPrefixes: slices.Clone(ent.clusterPrefixes),
			Color:           ent.color,
		}
		s.mu.Unlock()
		return WebGlyphEntry{}, res
	}
	provider, pGen := s.provider, s.providerGen
	s.mu.Unlock()

	res := provider.Rasterize(cloneWebRequest(req))
	status := classifyWebResponse(req, res)
	if status == webglyph.StatusPending {
		return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusPending}
	}
	if status != webglyph.StatusReady {
		neg := webGlyphNegEntry{status: status}
		if status == webglyph.StatusNoInk {
			neg.ascent = res.Ascent
			neg.descent = res.Descent
			neg.advance = res.Advance
			neg.clusterPrefixes = slices.Clone(res.ClusterPrefixes)
			neg.color = res.Color
		}
		s.recordNegative(pGen, key, neg)
		return WebGlyphEntry{}, webglyph.Result{
			Status:          neg.status,
			Ascent:          neg.ascent,
			Descent:         neg.descent,
			Advance:         neg.advance,
			ClusterPrefixes: slices.Clone(neg.clusterPrefixes),
			Color:           neg.color,
		}
	}

	desc := newWebGlyphDesc(req, res)
	bmp := copyWebBitmap(res)
	return fs.commitWebGlyph(s, provider, pGen, key, desc, bmp, len(res.Pixels))
}

func (fs *FontSystem) commitWebGlyph(
	s *webGlyphStore,
	provider webglyph.Provider,
	pGen uint64,
	key string,
	desc *webGlyphDesc,
	bmp webBitmapVal,
	pixBytes int,
) (WebGlyphEntry, webglyph.Result) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if fs.closed || s.closed {
		return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusRejected}
	}
	if s.providerGen != pGen {
		if s.provider == nil {
			return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusRejected}
		}
		return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusPending}
	}
	if prev, ok := s.selection[key]; ok {
		return WebGlyphEntry{Face: prev.face, Glyph: uint32(prev.gid), Color: prev.desc.color}, prev.desc.publicResult()
	}

	chIdx := webChannelIndex(desc.color)
	charge := webGlyphArchiveChargeLocked(s, chIdx, key, desc)
	if s.maxArchiveBytes <= 0 || charge > s.maxArchiveBytes || s.archiveBytes > s.maxArchiveBytes-charge {
		return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusRejected}
	}

	ep, ok := fs.activeWebEpochLocked(s, provider, desc.color)
	if !ok {
		return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusRejected}
	}
	gid := uint16(ep.nextGID)
	ep.nextGID++
	ep.descs = append(ep.descs, desc)
	ep.ink.set(font.GID(gid), desc.extents(), true)
	s.selection[key] = webGlyphResolved{face: ep.faceID, gid: gid, desc: desc}
	s.archiveBytes += charge
	s.putBitmapLocked(webBitmapKey{face: ep.faceID, gid: gid}, bmp, pixBytes)
	return WebGlyphEntry{Face: ep.faceID, Glyph: uint32(gid), Color: desc.color}, desc.publicResult()
}

func webChannelIndex(color bool) int {
	if color {
		return 1
	}
	return 0
}

func webGlyphArchiveChargeLocked(s *webGlyphStore, chIdx int, key string, desc *webGlyphDesc) int {
	total := webGlyphDescBytes(key, desc)
	ep := s.active[chIdx]
	if ep == nil || ep.nextGID > webGlyphMaxGID {
		// New epoch allocates the epoch/spec shell, its first inkCache page,
		// the first ink.pages pointer slot, and the initial descs slot.
		return total + webGlyphEpochOverhead + webGlyphInkPageBytes + webGlyphPtrBytes*2
	}
	pageIdx := int(ep.nextGID >> 8)
	if pageIdx >= len(ep.ink.pages) {
		total += (pageIdx + 1 - len(ep.ink.pages)) * webGlyphPtrBytes
	}
	if pageIdx >= len(ep.ink.pages) || ep.ink.pages[pageIdx] == nil {
		total += webGlyphInkPageBytes
	}
	if len(ep.descs) == cap(ep.descs) {
		total += max(1, cap(ep.descs)) * webGlyphPtrBytes
	}
	return total
}

func webGlyphDescBytes(key string, desc *webGlyphDesc) int {
	total := webGlyphDescOverhead + len(key) + len(desc.req.Text) + len(desc.req.Style.Lang)
	total += len(desc.req.ClusterStarts)*4 + len(desc.clusterPrefixes)*4
	for _, fam := range desc.req.Style.FontStack {
		total += 16 + len(fam)
	}
	return total
}

func (fs *FontSystem) activeWebEpochLocked(s *webGlyphStore, provider webglyph.Provider, color bool) (*webGlyphEpoch, bool) {
	chIdx := webChannelIndex(color)
	chFormat := NoColor
	if color {
		chFormat = ColorBitmap
	}
	if ep := s.active[chIdx]; ep != nil && ep.nextGID <= webGlyphMaxGID {
		return ep, true
	}
	if s.epochCount >= s.maxEpochs {
		return nil, false
	}
	id, ok := fs.allocFaceIDLocked()
	if !ok {
		return nil, false
	}
	// Keep fs.faces strictly indexed by faceID - 1; nil marks an epoch backed
	// permanently by rasterSpecs rather than an SFNT faceRec.
	fs.faces = append(fs.faces, nil)
	ep := &webGlyphEpoch{
		faceID:   id,
		color:    chFormat,
		provider: provider,
		store:    s,
		nextGID:  1,
	}
	// Publish the immutable descriptor before exposing its color format so
	// concurrent ColorGlyph callers never observe ColorBitmap without a spec.
	fs.rasterSpecs.publish(id, &rasterFaceSpec{web: ep, color: chFormat})
	fs.colorTable.publish(id, chFormat)
	s.epochCount++
	s.active[chIdx] = ep
	return ep, true
}

func classifyWebResponse(req webglyph.Request, res webglyph.Result) webglyph.Status {
	switch res.Status {
	case webglyph.StatusReady:
		if webglyph.ValidateResult(req, res) {
			return webglyph.StatusReady
		}
		return webglyph.StatusRejected
	case webglyph.StatusPending:
		return webglyph.StatusPending
	case webglyph.StatusNoInk:
		if validNoInkResult(req, res) {
			return webglyph.StatusNoInk
		}
		return webglyph.StatusRejected
	case webglyph.StatusTooLarge:
		return webglyph.StatusTooLarge
	case webglyph.StatusRejected:
		return webglyph.StatusRejected
	default:
		return webglyph.StatusRejected
	}
}

func validNoInkResult(req webglyph.Request, res webglyph.Result) bool {
	if res.Width != 0 || res.Height != 0 || len(res.Pixels) != 0 || res.Color != (req.ColorMode == webglyph.ColorModeColor) {
		return false
	}
	if !isSafeWebCoord(res.BearingX) || !isSafeWebCoord(res.BearingY) || !isSafeWebCoord(res.Advance) || res.Advance < 0 {
		return false
	}
	if !isSafeWebCoord(res.Ascent) || !isSafeWebCoord(res.Descent) || res.Ascent < 0 || res.Descent < 0 {
		return false
	}
	if len(res.ClusterPrefixes) != len(req.ClusterStarts)+1 || !isFinite64(float64(res.ClusterPrefixes[0])) || res.ClusterPrefixes[0] != 0 {
		return false
	}
	for i := 1; i < len(res.ClusterPrefixes); i++ {
		if !isSafeWebCoord(res.ClusterPrefixes[i]) || res.ClusterPrefixes[i] < res.ClusterPrefixes[i-1] {
			return false
		}
	}
	return res.ClusterPrefixes[len(res.ClusterPrefixes)-1] == res.Advance
}

func isFinite64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func isPositiveFinite64(v float64) bool {
	return v > 0 && isFinite64(v)
}

func isSafeWebCoord(v float32) bool {
	f := float64(v)
	return isFinite64(f) && math.Abs(f) <= webglyph.MaxCoordPx
}

func isSafeIntCoord(v float64) bool {
	return isFinite64(v) && math.Abs(v) <= math.MaxInt32
}

func isValidWebGlyphLookup(size float32, glyph uint32) bool {
	return isPositiveFinite(size) && size <= maxFontSize && glyph != 0 && glyph <= webGlyphMaxGID
}

func webGlyphRequestBytes(req webglyph.Request) int {
	total := 32 + len(req.Style.Lang) + len(req.Text) + len(req.ClusterStarts)*4
	for _, fam := range req.Style.FontStack {
		total += 4 + len(fam)
		if total > maxWebGlyphRequestBytes {
			return total
		}
	}
	return total
}

func copyWebBitmap(res webglyph.Result) webBitmapVal {
	rect := image.Rect(0, 0, res.Width, res.Height)
	pix := slices.Clone(res.Pixels)
	if res.Color {
		return webBitmapVal{rgba: &image.RGBA{Pix: pix, Stride: res.Width * 4, Rect: rect}}
	}
	return webBitmapVal{alpha: &image.Alpha{Pix: pix, Stride: res.Width, Rect: rect}}
}

func cloneWebRequest(req webglyph.Request) webglyph.Request {
	req.Text = strings.Clone(req.Text)
	req.Style.Lang = strings.Clone(req.Style.Lang)
	if len(req.Style.FontStack) > 0 {
		stack := make([]string, len(req.Style.FontStack))
		for i, fam := range req.Style.FontStack {
			stack[i] = strings.Clone(fam)
		}
		req.Style.FontStack = stack
	} else {
		req.Style.FontStack = nil
	}
	req.ClusterStarts = slices.Clone(req.ClusterStarts)
	return req
}

func encodeWebGlyphKey(req webglyph.Request) string {
	var flags byte
	if req.Style.Italic {
		flags |= 1 << 0
	}
	if req.RightToLeft {
		flags |= 1 << 1
	}
	sizePx := normZeroFloat32(req.Style.SizePx)
	dpr := normZeroFloat32(req.Style.DPR)
	buf := make([]byte, 0, 32+len(req.Style.Lang)+len(req.Text)+len(req.ClusterStarts)*4)
	buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(sizePx))
	buf = binary.LittleEndian.AppendUint16(buf, req.Style.Weight)
	buf = append(buf, flags)
	buf = append(buf, byte(req.ColorMode))
	buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(dpr))
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(req.Style.Lang)))
	buf = append(buf, req.Style.Lang...)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(req.Style.FontStack)))
	for _, fam := range req.Style.FontStack {
		buf = binary.LittleEndian.AppendUint32(buf, uint32(len(fam)))
		buf = append(buf, fam...)
	}
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(req.Text)))
	buf = append(buf, req.Text...)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(req.ClusterStarts)))
	for _, off := range req.ClusterStarts {
		buf = binary.LittleEndian.AppendUint32(buf, off)
	}
	return string(buf)
}

func normZeroFloat32(v float32) float32 {
	if v == 0 {
		return 0
	}
	return v
}

func sameWebProvider(a, b webglyph.Provider) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Type() != vb.Type() {
		return false
	}
	if va.Comparable() && vb.Comparable() {
		return a == b
	}
	if va.Kind() == reflect.Map {
		return va.Pointer() == vb.Pointer()
	}
	return false
}

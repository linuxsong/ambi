package text

import (
	"encoding/binary"
	"image"
	"math"
	"reflect"
	"slices"
	"sync"

	"github.com/go-text/typesetting/font"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/webglyph"
)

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

	// defaultWebGlyphBitmapBytes bounds resident alpha/RGBA pixel bytes in the
	// web glyph bitmap LRU. Evicted bitmaps are re-rasterized on demand from
	// the permanently archived epoch descriptor.
	defaultWebGlyphBitmapBytes = 8 << 20

	// maxWebGlyphNegEntries caps non-pending terminal cache entries per
	// provider generation (StatusNoInk, StatusTooLarge, StatusRejected).
	maxWebGlyphNegEntries = 4096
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

type webGlyphDesc struct {
	req             webglyph.Request
	clusterPrefixes []float32
	width, height   int
	offsetX         int
	offsetY         int
	bearingX        float32
	bearingY        float32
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
		Advance:         d.advance,
		ClusterPrefixes: slices.Clone(d.clusterPrefixes),
		Color:           d.color,
		Status:          webglyph.StatusReady,
	}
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
	if ep.provider == nil {
		return webBitmapVal{}, false
	}
	res := ep.provider.Rasterize(cloneWebRequest(desc.req))
	if !webglyph.ValidateResult(desc.req, res) {
		return webBitmapVal{}, false
	}
	if res.Color != desc.color || res.Width != desc.width || res.Height != desc.height {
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
	e := ep.ink.get(font.GID(gid))
	if e == nil || !e.cached {
		ext := desc.extents()
		ep.ink.set(font.GID(gid), ext, true)
		e = ep.ink.get(font.GID(gid))
	}
	if e == nil || !e.ok {
		return 0, 0, 0, 0, false
	}
	x0 = int(math.Floor(float64(e.ext.XBearing)))
	y0 = int(math.Floor(-float64(e.ext.YBearing)))
	return x0, y0, x0 + int(e.ext.Width), y0 + int(-e.ext.Height), true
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
	if desc == nil {
		s.mu.Unlock()
		return nil, 0, 0, false
	}
	cacheInkExtents(gid, desc, &ep.ink, localInk)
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
	cacheInkExtents(gid, desc, &ep.ink, nil)
	if bmp, hit := s.bitmaps.get(bKey); hit && bmp.rgba != nil {
		s.mu.Unlock()
		return buildWebColorGlyph(face, glyph, size, desc, bmp.rgba), true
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
	return buildWebColorGlyph(face, glyph, size, desc, bmp.rgba), true
}

func cacheInkExtents(gid uint16, desc *webGlyphDesc, epochInk, localInk *inkCache) {
	fg := font.GID(gid)
	if epochInk.get(fg) == nil {
		epochInk.set(fg, desc.extents(), true)
	}
	if localInk != nil && localInk.get(fg) == nil {
		localInk.set(fg, desc.extents(), true)
	}
}

func buildWebColorGlyph(face, glyph uint32, size float32, desc *webGlyphDesc, rgba *image.RGBA) ColorGlyph {
	scale := size / desc.req.Style.SizePx
	return ColorGlyph{
		Image: rgba,
		Key:   colorGlyphKey(face, glyph, colorPpem(float64(desc.req.Style.SizePx))),
		X:     float32(desc.offsetX) * scale,
		Y:     float32(desc.offsetY) * scale,
		W:     float32(desc.width) * scale,
		H:     float32(desc.height) * scale,
	}
}

// webGlyphStore owns the active provider selection, dual-channel epochs, and
// bounded bitmap LRU for one FontSystem. Lock order is strictly FontSystem.mu
// before store.mu; Provider.Rasterize is always invoked with no lock held.
type webGlyphStore struct {
	maxEpochs    int
	bitmapBudget int

	mu          sync.Mutex
	closed      bool
	provider    webglyph.Provider
	providerGen uint64
	active      [2]*webGlyphEpoch // 0: NoColor, 1: ColorBitmap
	selection   map[string]webGlyphResolved
	negCache    map[string]webglyph.Status
	epochCount  int
	bitmaps     *lru[webBitmapKey, webBitmapVal]
}

func newWebGlyphStore() *webGlyphStore {
	budget := defaultWebGlyphBitmapBytes
	return &webGlyphStore{
		maxEpochs:    defaultMaxWebGlyphEpochs,
		bitmapBudget: budget,
		selection:    map[string]webGlyphResolved{},
		negCache:     map[string]webglyph.Status{},
		bitmaps:      newByteLRU[webBitmapKey, webBitmapVal](math.MaxInt, math.MaxInt, 0, budget, budget, budget),
	}
}

func (s *webGlyphStore) ensureBitmapLRULocked() {
	if s.bitmaps == nil || s.bitmaps.byteCap != s.bitmapBudget {
		b := s.bitmapBudget
		s.bitmaps = newByteLRU[webBitmapKey, webBitmapVal](math.MaxInt, math.MaxInt, 0, b, b, b)
	}
}

func (s *webGlyphStore) putBitmapLocked(k webBitmapKey, bmp webBitmapVal, size int) {
	if s.bitmapBudget <= 0 || size <= 0 || size > s.bitmapBudget {
		return
	}
	s.ensureBitmapLRULocked()
	s.bitmaps.putSized(k, bmp, size)
}

func (s *webGlyphStore) recordNegative(pGen uint64, key string, status webglyph.Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.providerGen != pGen {
		return
	}
	if len(s.negCache) >= maxWebGlyphNegEntries {
		clear(s.negCache)
	}
	s.negCache[key] = status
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
// fetched lazily via RasterizeGlyph or ColorGlyph). StatusPending is never
// negatively cached and never yields a Face or Glyph ID.
func (fs *FontSystem) ResolveWebGlyph(req webglyph.Request) (WebGlyphEntry, webglyph.Result) {
	if fs == nil || !webglyph.ValidRequest(req) || req.Style.SizePx > maxFontSize {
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
	if st, ok := s.negCache[key]; ok {
		s.mu.Unlock()
		return WebGlyphEntry{}, webglyph.Result{Status: st}
	}
	provider, pGen := s.provider, s.providerGen
	s.mu.Unlock()

	res := provider.Rasterize(cloneWebRequest(req))
	status := classifyWebResponse(req, res)
	if status == webglyph.StatusPending {
		return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusPending}
	}
	if status != webglyph.StatusReady {
		s.recordNegative(pGen, key, status)
		return WebGlyphEntry{}, webglyph.Result{Status: status}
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
		return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusPending}
	}
	if prev, ok := s.selection[key]; ok {
		s.putBitmapLocked(webBitmapKey{face: prev.face, gid: prev.gid}, bmp, pixBytes)
		return WebGlyphEntry{Face: prev.face, Glyph: uint32(prev.gid), Color: prev.desc.color}, prev.desc.publicResult()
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
	s.putBitmapLocked(webBitmapKey{face: ep.faceID, gid: gid}, bmp, pixBytes)
	return WebGlyphEntry{Face: ep.faceID, Glyph: uint32(gid), Color: desc.color}, desc.publicResult()
}

func (fs *FontSystem) activeWebEpochLocked(s *webGlyphStore, provider webglyph.Provider, color bool) (*webGlyphEpoch, bool) {
	chIdx := 0
	chFormat := NoColor
	if color {
		chIdx = 1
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
	fs.colorTable.publish(id, chFormat)
	ep := &webGlyphEpoch{
		faceID:   id,
		color:    chFormat,
		provider: provider,
		store:    s,
		nextGID:  1,
	}
	fs.rasterSpecs.publish(id, &rasterFaceSpec{web: ep, color: chFormat})
	s.epochCount++
	s.active[chIdx] = ep
	fs.invalidateAfterRegisterLocked()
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
	if res.Width != 0 || res.Height != 0 || len(res.Pixels) != 0 {
		return false
	}
	if !isNonNegativeFinite(res.Advance) {
		return false
	}
	if len(res.ClusterPrefixes) == 0 {
		return true
	}
	if len(res.ClusterPrefixes) != len(req.ClusterStarts)+1 || res.ClusterPrefixes[0] != 0 {
		return false
	}
	for i := 1; i < len(res.ClusterPrefixes); i++ {
		if !isNonNegativeFinite(res.ClusterPrefixes[i]) || res.ClusterPrefixes[i] < res.ClusterPrefixes[i-1] {
			return false
		}
	}
	return res.ClusterPrefixes[len(res.ClusterPrefixes)-1] == res.Advance
}

func isNonNegativeFinite(v float32) bool {
	f := float64(v)
	return v >= 0 && !math.IsNaN(f) && !math.IsInf(f, 0)
}

func isValidWebGlyphLookup(size float32, glyph uint32) bool {
	return isPositiveFinite(size) && size <= maxFontSize && glyph != 0 && glyph <= webGlyphMaxGID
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
	req.Style.FontStack = slices.Clone(req.Style.FontStack)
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
	return false
}

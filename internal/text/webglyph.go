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

// singleClusterStart is the shared read-only cluster offset slice for single-
// cluster web glyph requests. Never hand it out to callers or providers.
var singleClusterStart = []uint32{0}

const (
	// maxGlobalFaceID reserves the top built-in icon face IDs and stays within
	// the 23-bit face field of colorGlyphKey (bits 40..62) so normal faces and
	// web glyph epochs never collide with built-in icons or wrap color keys.
	maxGlobalFaceID = (1 << 23) - 1

	// webGlyphMaxGID is the hard maximum dense 16-bit glyph ID inside one web
	// glyph epoch (1..0xFFFE). It keeps every glyph ID <= 0xFFFF so inkCache
	// caches extents without truncation while avoiding 0 and 0xFFFF.
	webGlyphMaxGID = 0xFFFE

	// defaultMaxGIDPerEpoch is the soft per-epoch glyph cap used to keep cold
	// epochs granular enough for LRU eviction without violating the 16-bit
	// hard limit webGlyphMaxGID.
	defaultMaxGIDPerEpoch = 4096

	// defaultMaxWebGlyphEpochs bounds live (non-evicted) web glyph epochs.
	// When reached, cold unpinned epochs are evicted via LRU; if none can be
	// reclaimed, new epochs fail closed.
	defaultMaxWebGlyphEpochs = 4096

	// defaultWebGlyphBitmapBytes bounds resident alpha/RGBA pixel and entry
	// metadata bytes in the web glyph bitmap LRU. Evicted bitmaps are
	// re-rasterized on demand from live epoch descriptors.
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

	// maxWebGlyphArchiveBytes bounds the cumulative lightweight descriptor,
	// shared style, and epoch metadata retained across all live web glyph
	// epochs. Exceeding it triggers cold-epoch LRU eviction down to a 75% low
	// watermark (24 MiB) before failing closed when no cold bytes can be freed.
	// Retired epochs retain only ~20 B per monotonic faceID slot across
	// FontSystem's append-only index tables (fs.faces, rasterSpecs, colorTable)
	// for the FontSystem's lifetime, accounted separately from this budget.
	maxWebGlyphArchiveBytes = 32 << 20
	webGlyphDescOverhead    = 256
	webGlyphStyleOverhead   = 96
	webGlyphEpochOverhead   = 256
	webGlyphInkPageBytes    = int(unsafe.Sizeof([256]inkEntry{}))
	webGlyphPtrBytes        = int(unsafe.Sizeof((*webGlyphDesc)(nil)))
)

// quantizeWebGlyphSize quantizes a physical font size onto piecewise grid steps
// (<=32: 0.25 px, 32..64: 0.5 px, 64..128: 1 px, >128: 2 px, clamped at
// maxFontSize). Non-positive, NaN, and infinite inputs return 0.
func quantizeWebGlyphSize(size float32) float32 {
	if !(size > 0) || math.IsInf(float64(size), 0) {
		return 0
	}
	f := min(float64(size), maxFontSize)
	switch {
	case f <= 32:
		return float32(math.Round(f*4) / 4)
	case f <= 64:
		return float32(math.Round(f*2) / 2)
	case f <= 128:
		return float32(math.Round(f))
	default:
		return float32(math.Round(f/2) * 2)
	}
}

// quantizeWebGlyphDPR normalizes DPR onto a 1/64 grid and collapses -0.0 to +0.0.
func quantizeWebGlyphDPR(dpr float32) float32 {
	if !(dpr > 0) || math.IsInf(float64(dpr), 0) {
		return 0
	}
	if dpr >= 1<<24 {
		return dpr
	}
	q := float32(math.Round(float64(dpr)*64) / 64)
	if q == 0 {
		return 0
	}
	return q
}

func webSizeBand(qSize float32) uint16 {
	f := math.Floor(float64(qSize))
	if !(f > 0) {
		return 0
	}
	if f > 65535 {
		return 65535
	}
	return uint16(f)
}

func isSingleCluster(starts []uint32) bool {
	return len(starts) == 1 && starts[0] == 0
}

// WebGlyphEntry holds the allocated Face/Glyph ID pair returned by
// ResolveWebGlyph. When Result.Status is not webglyph.StatusReady, Face and
// Glyph are zero and must not be committed to a scene.
type WebGlyphEntry struct {
	Face  uint32
	Glyph uint32
	Color bool
}

type webEpochBucket struct {
	channel  uint8
	sizeBand uint16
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

// webGlyphStyle is an immutable style shared across all descriptors of an epoch
// that share the same font stack, language, quantized size, DPR, weight, and
// italic flag.
type webGlyphStyle struct {
	fontStack []string
	lang      string
	sizePx    float32
	dpr       float32
	weight    uint16
	italic    bool
}

func newWebGlyphStyle(st webglyph.Style) *webGlyphStyle {
	var stack []string
	if len(st.FontStack) > 0 {
		stack = make([]string, len(st.FontStack))
		for i, fam := range st.FontStack {
			stack[i] = strings.Clone(fam)
		}
	}
	return &webGlyphStyle{
		fontStack: stack,
		lang:      strings.Clone(st.Lang),
		sizePx:    st.SizePx,
		dpr:       st.DPR,
		weight:    st.Weight,
		italic:    st.Italic,
	}
}

type webGlyphDesc struct {
	selKey          string // shares backing string with webGlyphStore.selection key
	style           *webGlyphStyle
	text            string
	clusterStarts   []uint32  // singleClusterStart for single-cluster requests
	clusterPrefixes []float32 // nil for single-cluster [0, advance]
	width, height   int
	offsetX         int
	offsetY         int
	bearingX        float32
	bearingY        float32
	ascent          float32
	descent         float32
	advance         float32
	rtl             bool
	color           bool
}

func newWebGlyphDesc(selKey string, style *webGlyphStyle, req webglyph.Request, res webglyph.Result) *webGlyphDesc {
	starts := singleClusterStart
	var prefixes []float32
	if !isSingleCluster(req.ClusterStarts) {
		starts = slices.Clone(req.ClusterStarts)
		prefixes = slices.Clone(res.ClusterPrefixes)
	}
	return &webGlyphDesc{
		selKey:          selKey,
		style:           style,
		text:            strings.Clone(req.Text),
		clusterStarts:   starts,
		clusterPrefixes: prefixes,
		width:           res.Width,
		height:          res.Height,
		offsetX:         int(math.Floor(float64(res.BearingX))),
		offsetY:         int(math.Floor(-float64(res.BearingY))),
		bearingX:        res.BearingX,
		bearingY:        res.BearingY,
		ascent:          res.Ascent,
		descent:         res.Descent,
		advance:         res.Advance,
		rtl:             req.RightToLeft,
		color:           res.Color,
	}
}

func (d *webGlyphDesc) buildRequest() webglyph.Request {
	mode := webglyph.ColorModeMono
	if d.color {
		mode = webglyph.ColorModeColor
	}
	starts := []uint32{0}
	if !isSingleCluster(d.clusterStarts) {
		starts = slices.Clone(d.clusterStarts)
	}
	return webglyph.Request{
		Style: webglyph.Style{
			FontStack: slices.Clone(d.style.fontStack),
			SizePx:    d.style.sizePx,
			Weight:    d.style.weight,
			Italic:    d.style.italic,
			Lang:      d.style.lang,
			DPR:       d.style.dpr,
		},
		Text:          d.text,
		ClusterStarts: starts,
		RightToLeft:   d.rtl,
		ColorMode:     mode,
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
	var prefixes []float32
	if d.clusterPrefixes == nil {
		prefixes = []float32{0, d.advance}
	} else {
		prefixes = slices.Clone(d.clusterPrefixes)
	}
	return webglyph.Result{
		Width:           d.width,
		Height:          d.height,
		BearingX:        d.bearingX,
		BearingY:        d.bearingY,
		Ascent:          d.ascent,
		Descent:         d.descent,
		Advance:         d.advance,
		ClusterPrefixes: prefixes,
		Color:           d.color,
		Status:          webglyph.StatusReady,
	}
}

func sameWebGlyphDesc(desc *webGlyphDesc, res webglyph.Result) bool {
	if res.Color != desc.color ||
		res.Width != desc.width ||
		res.Height != desc.height ||
		res.BearingX != desc.bearingX ||
		res.BearingY != desc.bearingY ||
		res.Ascent != desc.ascent ||
		res.Descent != desc.descent ||
		res.Advance != desc.advance {
		return false
	}
	if desc.clusterPrefixes == nil {
		return len(res.ClusterPrefixes) == 2 && res.ClusterPrefixes[0] == 0 && res.ClusterPrefixes[1] == desc.advance
	}
	return slices.Equal(res.ClusterPrefixes, desc.clusterPrefixes)
}

type webGlyphResolved struct {
	face uint32
	gid  uint16
	ep   *webGlyphEpoch
	desc *webGlyphDesc
}

// webGlyphEpoch owns the descriptor archive for one monotonic faceID in one
// (channel, sizeBand) bucket. Once evicted by cold-epoch LRU, evicted is set,
// its payload is released, and its rasterSpecTable slot is atomically swapped
// to the shared read-only evictedWebSpec sentinel so the epoch becomes
// GC-eligible while faceID is never reused and retired ColorFormat semantics
// remain intact.
type webGlyphEpoch struct {
	faceID uint32
	color  ColorFormat
	bucket webEpochBucket
	store  *webGlyphStore

	// Guarded by store.mu.
	provider     webglyph.Provider
	nextGID      uint32
	descs        []*webGlyphDesc // indexed by gid - 1
	styles       map[string]*webGlyphStyle
	ink          inkCache
	archiveBytes int

	lruPrev *webGlyphEpoch
	lruNext *webGlyphEpoch
	inLRU   bool
	evicted bool
	pin     int32
}

func (ep *webGlyphEpoch) descLocked(gid uint16) *webGlyphDesc {
	if gid == 0 || int(gid) > len(ep.descs) {
		return nil
	}
	return ep.descs[gid-1]
}

func rerasterizeWebGlyph(provider webglyph.Provider, req webglyph.Request, desc *webGlyphDesc) (webBitmapVal, bool) {
	res := provider.Rasterize(cloneWebRequest(req))
	if !webglyph.ValidateResult(req, res) || !sameWebGlyphDesc(desc, res) {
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
	if s.closed || ep.evicted {
		return 0, 0, 0, 0, false
	}
	desc := ep.descLocked(gid)
	if desc == nil {
		return 0, 0, 0, 0, false
	}
	s.touchEpochLocked(ep)
	ext := desc.extents()
	if e := ep.ink.get(font.GID(gid)); e != nil {
		ext = e.ext
	}
	if ep.color == ColorBitmap {
		return scaledColorInkBounds(ext, desc.style.sizePx, key.Size)
	}
	if quantizeWebGlyphSize(key.Size) != desc.style.sizePx {
		return 0, 0, 0, 0, false
	}
	x0 = int(math.Floor(float64(ext.XBearing)))
	y0 = int(math.Floor(-float64(ext.YBearing)))
	return x0, y0, x0 + int(ext.Width), y0 + int(-ext.Height), true
}

func (ep *webGlyphEpoch) rasterizeMono(key scene.GlyphKey) (*image.Alpha, int, int, bool) {
	if ep.color != NoColor || !isValidWebGlyphLookup(key.Size, key.Glyph) {
		return nil, 0, 0, false
	}
	gid := uint16(key.Glyph)
	bKey := webBitmapKey{face: ep.faceID, gid: gid}
	s := ep.store
	s.mu.Lock()
	if s.closed || ep.evicted {
		s.mu.Unlock()
		return nil, 0, 0, false
	}
	desc := ep.descLocked(gid)
	if desc == nil || quantizeWebGlyphSize(key.Size) != desc.style.sizePx {
		s.mu.Unlock()
		return nil, 0, 0, false
	}
	s.touchEpochLocked(ep)
	if bmp, hit := s.bitmaps.get(bKey); hit && bmp.alpha != nil {
		s.mu.Unlock()
		return bmp.alpha, desc.offsetX, desc.offsetY, true
	}
	provider := ep.provider
	req := desc.buildRequest()
	s.mu.Unlock()

	bmp, ok := rerasterizeWebGlyph(provider, req, desc)
	if !ok || bmp.alpha == nil {
		return nil, 0, 0, false
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, 0, 0, false
	}
	if !ep.evicted {
		s.putBitmapLocked(bKey, bmp, len(bmp.alpha.Pix))
	}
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
	if s.closed || ep.evicted {
		s.mu.Unlock()
		return ColorGlyph{}, false
	}
	desc := ep.descLocked(gid)
	if desc == nil {
		s.mu.Unlock()
		return ColorGlyph{}, false
	}
	s.touchEpochLocked(ep)
	if bmp, hit := s.bitmaps.get(bKey); hit && bmp.rgba != nil {
		s.mu.Unlock()
		return buildWebColorGlyph(face, glyph, size, desc, bmp.rgba)
	}
	provider := ep.provider
	req := desc.buildRequest()
	s.mu.Unlock()

	bmp, ok := rerasterizeWebGlyph(provider, req, desc)
	if !ok || bmp.rgba == nil {
		return ColorGlyph{}, false
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ColorGlyph{}, false
	}
	if !ep.evicted {
		s.putBitmapLocked(bKey, bmp, len(bmp.rgba.Pix))
	}
	s.mu.Unlock()
	return buildWebColorGlyph(face, glyph, size, desc, bmp.rgba)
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
	x, y, w, h, _, _, _, _, ok := scaledColorRect(desc.extents(), desc.style.sizePx, size)
	if !ok {
		return ColorGlyph{}, false
	}
	return ColorGlyph{
		Image: rgba,
		Key:   colorGlyphKey(face, glyph, colorPpem(float64(desc.style.sizePx))),
		X:     x,
		Y:     y,
		W:     w,
		H:     h,
	}, true
}

// webGlyphStore owns the active provider selection, size-banded dual-channel
// epochs with intrusive LRU eviction, and bounded bitmap LRU for one
// FontSystem. Lock order is strictly FontSystem.mu before store.mu;
// Provider.Rasterize is always invoked with no lock held.
type webGlyphStore struct {
	maxEpochs       int
	maxGIDPerEpoch  uint32
	bitmapBudget    int
	maxNegBytes     int
	maxArchiveBytes int

	mu           sync.Mutex
	closed       bool
	provider     webglyph.Provider
	providerGen  uint64
	active       map[webEpochBucket]*webGlyphEpoch
	selection    map[string]webGlyphResolved
	negCache     map[string]webGlyphNegEntry
	negBytes     int
	archiveBytes int
	liveEpochs   int
	lruHead      *webGlyphEpoch // MRU
	lruTail      *webGlyphEpoch // LRU
	bitmaps      *lru[webBitmapKey, webBitmapVal]
	styleKeyBuf  []byte
}

func newWebGlyphStore() *webGlyphStore {
	budget := defaultWebGlyphBitmapBytes
	maxEnt := defaultMaxWebGlyphBitmapEntries
	return &webGlyphStore{
		maxEpochs:       defaultMaxWebGlyphEpochs,
		maxGIDPerEpoch:  defaultMaxGIDPerEpoch,
		bitmapBudget:    budget,
		maxNegBytes:     maxWebGlyphNegBytes,
		maxArchiveBytes: maxWebGlyphArchiveBytes,
		active:          map[webEpochBucket]*webGlyphEpoch{},
		selection:       map[string]webGlyphResolved{},
		negCache:        map[string]webGlyphNegEntry{},
		bitmaps:         newByteLRU[webBitmapKey, webBitmapVal](maxEnt, maxEnt, 0, budget, budget, budget),
	}
}

func (s *webGlyphStore) effectiveMaxGIDLocked() uint32 {
	if s.maxGIDPerEpoch == 0 || s.maxGIDPerEpoch > webGlyphMaxGID {
		return webGlyphMaxGID
	}
	return s.maxGIDPerEpoch
}

func (s *webGlyphStore) linkHeadLocked(ep *webGlyphEpoch) {
	ep.lruPrev = nil
	ep.lruNext = s.lruHead
	if s.lruHead != nil {
		s.lruHead.lruPrev = ep
	} else {
		s.lruTail = ep
	}
	s.lruHead = ep
	ep.inLRU = true
}

func (s *webGlyphStore) unlinkLocked(ep *webGlyphEpoch) {
	if !ep.inLRU {
		return
	}
	if ep.lruPrev != nil {
		ep.lruPrev.lruNext = ep.lruNext
	} else {
		s.lruHead = ep.lruNext
	}
	if ep.lruNext != nil {
		ep.lruNext.lruPrev = ep.lruPrev
	} else {
		s.lruTail = ep.lruPrev
	}
	ep.lruPrev = nil
	ep.lruNext = nil
	ep.inLRU = false
}

func (s *webGlyphStore) touchEpochLocked(ep *webGlyphEpoch) {
	if ep == nil || ep.evicted || !ep.inLRU || s.lruHead == ep {
		return
	}
	s.unlinkLocked(ep)
	s.linkHeadLocked(ep)
}

func pinEpochLocked(ep *webGlyphEpoch, pinned *[]*webGlyphEpoch) {
	if ep == nil || pinned == nil || ep.evicted {
		return
	}
	if slices.Contains(*pinned, ep) {
		return
	}
	ep.pin++
	*pinned = append(*pinned, ep)
}

func (s *webGlyphStore) unpinEpochs(pinned []*webGlyphEpoch) {
	if s == nil || len(pinned) == 0 {
		return
	}
	s.mu.Lock()
	for _, ep := range pinned {
		if ep != nil && ep.pin > 0 {
			ep.pin--
		}
	}
	s.mu.Unlock()
}

func (ep *webGlyphEpoch) isEvictableLocked(skipTarget *webGlyphEpoch) bool {
	return ep != skipTarget && ep.pin == 0 && !ep.evicted
}

func (s *webGlyphStore) evictEpochLocked(specs *rasterSpecTable, ep *webGlyphEpoch) {
	s.unlinkLocked(ep)
	ep.evicted = true
	if s.active[ep.bucket] == ep {
		delete(s.active, ep.bucket)
	}
	for i, d := range ep.descs {
		if d != nil {
			if cur, ok := s.selection[d.selKey]; ok && cur.face == ep.faceID {
				delete(s.selection, d.selKey)
			}
		}
		s.bitmaps.delete(webBitmapKey{face: ep.faceID, gid: uint16(i + 1)})
	}
	ep.descs = nil
	ep.ink = inkCache{}
	ep.styles = nil
	ep.provider = nil
	s.archiveBytes -= ep.archiveBytes
	ep.archiveBytes = 0
	s.liveEpochs--
	// Replace rasterSpecTable slot with the shared evicted sentinel while
	// FontSystem.mu is held so ep and its original rasterFaceSpec can be GC'd.
	specs.retireWeb(ep.faceID)
}

// evictForChargeLocked checks from lruTail whether cold unpinned epochs (other
// than skipTarget) can free enough bytes and epoch slots to admit charge. If
// not, it returns (0, false) with zero side effects. Otherwise it evicts cold
// epochs down to the 75% archive low watermark (when byte-triggered) and
// satisfies the epoch slot requirement.
func (s *webGlyphStore) evictForChargeLocked(specs *rasterSpecTable, skipTarget *webGlyphEpoch, charge int, needEpochSlot bool) (int, bool) {
	minFreeBytes := 0
	if maxBefore := s.maxArchiveBytes - charge; s.archiveBytes > maxBefore {
		minFreeBytes = s.archiveBytes - maxBefore
	}
	minFreeEpochs := 0
	if needEpochSlot {
		minFreeEpochs = s.liveEpochs - s.maxEpochs + 1
	}
	availBytes := 0
	availEpochs := 0
	for ep := s.lruTail; ep != nil; ep = ep.lruPrev {
		if !ep.isEvictableLocked(skipTarget) {
			continue
		}
		availBytes += ep.archiveBytes
		availEpochs++
		if availBytes >= minFreeBytes && availEpochs >= minFreeEpochs {
			break
		}
	}
	if availBytes < minFreeBytes || availEpochs < minFreeEpochs {
		return 0, false
	}

	wantFreeBytes := minFreeBytes
	if minFreeBytes > 0 {
		lowWater := (s.maxArchiveBytes / 4) * 3
		if lowWater >= charge && s.archiveBytes > lowWater-charge {
			wantFreeBytes = max(minFreeBytes, s.archiveBytes-(lowWater-charge))
		}
	}
	freedBytes := 0
	freedEpochs := 0
	for ep := s.lruTail; ep != nil && (freedBytes < wantFreeBytes || freedEpochs < minFreeEpochs); {
		prev := ep.lruPrev
		if !ep.isEvictableLocked(skipTarget) {
			ep = prev
			continue
		}
		freedBytes += ep.archiveBytes
		freedEpochs++
		s.evictEpochLocked(specs, ep)
		ep = prev
	}
	return freedEpochs, true
}

func (s *webGlyphStore) putBitmapLocked(k webBitmapKey, bmp webBitmapVal, pixBytes int) {
	charge := pixBytes + webGlyphBitmapEntryOverhead
	if s.bitmapBudget <= 0 || pixBytes <= 0 || charge > s.bitmapBudget {
		return
	}
	s.bitmaps.putSized(k, bmp, charge)
}

func (s *webGlyphStore) deleteNegEntryLocked(key string) {
	if prev, exists := s.negCache[key]; exists {
		s.negBytes -= webGlyphNegEntryOverhead + len(key) + len(prev.clusterPrefixes)*4
		delete(s.negCache, key)
	}
}

func (s *webGlyphStore) recordNegative(pGen uint64, key string, ent webGlyphNegEntry) {
	charge := webGlyphNegEntryOverhead + len(key) + len(ent.clusterPrefixes)*4
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.providerGen != pGen || s.maxNegBytes <= 0 || charge > s.maxNegBytes {
		return
	}
	if _, exists := s.selection[key]; exists {
		return
	}
	if len(s.negCache) >= maxWebGlyphNegEntries || s.negBytes+charge > s.maxNegBytes {
		clear(s.negCache)
		s.negBytes = 0
	}
	s.deleteNegEntryLocked(key)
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
	for ep := s.lruHead; ep != nil; {
		next := ep.lruNext
		ep.evicted = true
		ep.provider = nil
		ep.descs = nil
		ep.styles = nil
		ep.ink = inkCache{}
		ep.archiveBytes = 0
		ep.lruPrev = nil
		ep.lruNext = nil
		ep.inLRU = false
		ep = next
	}
	s.lruHead = nil
	s.lruTail = nil
	s.liveEpochs = 0
	clear(s.active)
	clear(s.selection)
	clear(s.negCache)
	s.negBytes = 0
	s.archiveBytes = 0
	s.bitmaps.clear()
}

func (fs *FontSystem) canAllocFaceIDLocked() bool {
	return !fs.closed && fs.nextFaceID < maxGlobalFaceID && uint64(fs.nextFaceID) < uint64(math.MaxInt)
}

// allocFaceIDLocked assigns the next strictly monotonic, never-reused global
// Face ID shared by registered fonts and web glyph epochs. Callers must append
// one corresponding slot (a *faceRec or nil placeholder) to fs.faces.
func (fs *FontSystem) allocFaceIDLocked() (uint32, bool) {
	if !fs.canAllocFaceIDLocked() {
		return 0, false
	}
	fs.nextFaceID++
	return fs.nextFaceID, true
}

// SetWebGlyphProvider installs or clears (when nil) the webglyph.Provider used
// by fs. Switching or clearing the provider seals the current active epochs,
// clears the active selection and negative caches, and increments Generation
// and configGen. Previously allocated epochs remain archived with their
// original provider until evicted as cold epochs or fs.Close.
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
	clear(s.active)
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
// active size-banded monochrome or color epoch and returns validated metadata
// (pixels are fetched lazily via RasterizeGlyph or ColorGlyph; returned pixel
// buffers are shared read-only and must not be mutated by callers).
// StatusPending is never negatively cached and never yields a Face or Glyph ID.
// StatusNoInk preserves validated Advance and ClusterPrefixes across cache hits.
func (fs *FontSystem) ResolveWebGlyph(req webglyph.Request) (WebGlyphEntry, webglyph.Result) {
	return fs.resolveWebGlyph(req, nil)
}

func (fs *FontSystem) resolveWebGlyph(req webglyph.Request, pinned *[]*webGlyphEpoch) (WebGlyphEntry, webglyph.Result) {
	if fs == nil || !webglyph.ValidRequest(req) || req.Style.SizePx > maxFontSize {
		return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusRejected}
	}
	qSize := quantizeWebGlyphSize(req.Style.SizePx)
	if qSize == 0 || webGlyphRequestBytes(req) > maxWebGlyphRequestBytes {
		return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusRejected}
	}
	req.Style.SizePx = qSize
	req.Style.DPR = quantizeWebGlyphDPR(req.Style.DPR)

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
		s.touchEpochLocked(prev.ep)
		pinEpochLocked(prev.ep, pinned)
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

	bmp := copyWebBitmap(res)
	return fs.commitWebGlyph(s, provider, pGen, key, req, res, bmp, len(res.Pixels), pinned)
}

func (fs *FontSystem) commitWebGlyph(
	s *webGlyphStore,
	provider webglyph.Provider,
	pGen uint64,
	key string,
	req webglyph.Request,
	res webglyph.Result,
	bmp webBitmapVal,
	pixBytes int,
	pinned *[]*webGlyphEpoch,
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
		s.touchEpochLocked(prev.ep)
		pinEpochLocked(prev.ep, pinned)
		return WebGlyphEntry{Face: prev.face, Glyph: uint32(prev.gid), Color: prev.desc.color}, prev.desc.publicResult()
	}

	bucket := webEpochBucket{
		channel:  uint8(webChannelIndex(res.Color)),
		sizeBand: webSizeBand(req.Style.SizePx),
	}
	target := s.active[bucket]
	needNewEpoch := target == nil || target.evicted || target.nextGID > s.effectiveMaxGIDLocked()

	s.styleKeyBuf = appendWebStyleKey(s.styleKeyBuf[:0], req.Style)
	var sharedStyle *webGlyphStyle
	if !needNewEpoch {
		sharedStyle = target.styles[string(s.styleKeyBuf)]
	}
	styleCharge := 0
	if sharedStyle == nil {
		styleCharge = webGlyphStyleBytes(len(s.styleKeyBuf), req.Style)
	}
	desc := newWebGlyphDesc(key, sharedStyle, req, res)
	charge := webGlyphArchiveChargeLocked(target, needNewEpoch, styleCharge, webGlyphDescBytes(key, desc))
	if s.maxArchiveBytes <= 0 || charge > s.maxArchiveBytes || (needNewEpoch && (s.maxEpochs <= 0 || !fs.canAllocFaceIDLocked())) {
		return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusRejected}
	}

	needBytes := s.archiveBytes > s.maxArchiveBytes-charge
	needEpochSlot := needNewEpoch && s.liveEpochs >= s.maxEpochs
	if needBytes || needEpochSlot {
		var skipTarget *webGlyphEpoch
		if !needNewEpoch {
			skipTarget = target
		}
		freedEpochs, ok := s.evictForChargeLocked(&fs.rasterSpecs, skipTarget, charge, needEpochSlot)
		if !ok {
			return WebGlyphEntry{}, webglyph.Result{Status: webglyph.StatusRejected}
		}
		if freedEpochs > 0 {
			fs.invalidateAfterWebEvictLocked()
		}
	}

	ep := target
	if needNewEpoch {
		ep = fs.newWebEpochLocked(s, provider, res.Color, bucket)
	} else {
		s.touchEpochLocked(ep)
	}
	if sharedStyle == nil {
		sharedStyle = newWebGlyphStyle(req.Style)
		ep.styles[string(s.styleKeyBuf)] = sharedStyle
		desc.style = sharedStyle
	}
	gid := uint16(ep.nextGID)
	ep.nextGID++
	ep.descs = append(ep.descs, desc)
	ep.ink.set(font.GID(gid), desc.extents(), true)
	s.selection[key] = webGlyphResolved{face: ep.faceID, gid: gid, ep: ep, desc: desc}
	s.deleteNegEntryLocked(key)
	ep.archiveBytes += charge
	s.archiveBytes += charge
	s.putBitmapLocked(webBitmapKey{face: ep.faceID, gid: gid}, bmp, pixBytes)
	pinEpochLocked(ep, pinned)
	return WebGlyphEntry{Face: ep.faceID, Glyph: uint32(gid), Color: desc.color}, desc.publicResult()
}

func webChannelIndex(color bool) int {
	if color {
		return 1
	}
	return 0
}

func webGlyphArchiveChargeLocked(target *webGlyphEpoch, needNewEpoch bool, styleCharge, descCharge int) int {
	total := styleCharge + descCharge
	if needNewEpoch {
		// New epoch allocates the epoch/spec shell, its first inkCache page,
		// the first ink.pages pointer slot, and the initial descs slot.
		return total + webGlyphEpochOverhead + webGlyphInkPageBytes + webGlyphPtrBytes*2
	}
	pageIdx := int(target.nextGID >> 8)
	if pageIdx >= len(target.ink.pages) {
		total += (pageIdx + 1 - len(target.ink.pages)) * webGlyphPtrBytes
	}
	if pageIdx >= len(target.ink.pages) || target.ink.pages[pageIdx] == nil {
		total += webGlyphInkPageBytes
	}
	if len(target.descs) == cap(target.descs) {
		total += max(1, cap(target.descs)) * webGlyphPtrBytes
	}
	return total
}

func webGlyphStyleBytes(styleKeyLen int, st webglyph.Style) int {
	total := webGlyphStyleOverhead + styleKeyLen + len(st.Lang)
	for _, fam := range st.FontStack {
		total += 16 + len(fam)
	}
	return total
}

func webGlyphDescBytes(selKey string, desc *webGlyphDesc) int {
	total := webGlyphDescOverhead + len(selKey) + len(desc.text)
	if !isSingleCluster(desc.clusterStarts) {
		total += len(desc.clusterStarts) * 4
	}
	total += len(desc.clusterPrefixes) * 4
	return total
}

func (fs *FontSystem) newWebEpochLocked(s *webGlyphStore, provider webglyph.Provider, color bool, bucket webEpochBucket) *webGlyphEpoch {
	chFormat := NoColor
	if color {
		chFormat = ColorBitmap
	}
	id, _ := fs.allocFaceIDLocked()
	// Keep fs.faces strictly indexed by faceID - 1; nil marks an epoch backed
	// by rasterSpecs rather than an SFNT faceRec. Each epoch permanently
	// occupies ~20 B across the monotonic faceID tables (fs.faces, rasterSpecs,
	// colorTable) for FontSystem's lifetime, independent of the 32 MiB active
	// descriptor archive budget.
	fs.faces = append(fs.faces, nil)
	ep := &webGlyphEpoch{
		faceID:   id,
		color:    chFormat,
		bucket:   bucket,
		store:    s,
		provider: provider,
		nextGID:  1,
		styles:   map[string]*webGlyphStyle{},
	}
	// Publish the immutable descriptor before exposing its color format so
	// concurrent ColorGlyph callers never observe ColorBitmap without a spec.
	fs.rasterSpecs.publish(id, &rasterFaceSpec{web: ep, color: chFormat})
	fs.colorTable.publish(id, chFormat)
	s.linkHeadLocked(ep)
	s.liveEpochs++
	s.active[bucket] = ep
	return ep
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

func appendWebStyleKey(dst []byte, st webglyph.Style) []byte {
	var flags byte
	if st.Italic {
		flags |= 1 << 0
	}
	sizePx := quantizeWebGlyphSize(st.SizePx)
	dpr := quantizeWebGlyphDPR(st.DPR)
	dst = binary.LittleEndian.AppendUint32(dst, math.Float32bits(sizePx))
	dst = binary.LittleEndian.AppendUint16(dst, st.Weight)
	dst = append(dst, flags)
	dst = binary.LittleEndian.AppendUint32(dst, math.Float32bits(dpr))
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(st.Lang)))
	dst = append(dst, st.Lang...)
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(st.FontStack)))
	for _, fam := range st.FontStack {
		dst = binary.LittleEndian.AppendUint32(dst, uint32(len(fam)))
		dst = append(dst, fam...)
	}
	return dst
}

func encodeWebGlyphKey(req webglyph.Request) string {
	var flags byte
	if req.Style.Italic {
		flags |= 1 << 0
	}
	if req.RightToLeft {
		flags |= 1 << 1
	}
	sizePx := quantizeWebGlyphSize(req.Style.SizePx)
	dpr := quantizeWebGlyphDPR(req.Style.DPR)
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

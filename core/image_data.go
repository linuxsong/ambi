package core

import (
	"image"
	"image/draw"
	"sync"
	"sync/atomic"
	"unsafe"
)

const (
	imageDataLockStripes  = 64
	activeUIAppsInlineCap = 16
	inlineCanvasImageCap  = 4
	maxImageDataDim       = 8192
	maxImageDataBytes     = 256 << 20
)

var (
	imageKeys     atomic.Uint64
	imageVersions atomic.Uint64

	imageDataLocks [imageDataLockStripes]struct {
		mu sync.Mutex
		_  [64]byte // pad across cache lines to prevent false sharing
	}
)

// imageSubSet stores subscribing windows for a specific *ImageBuffer identity so
// shallow copies never alias mutable subscription maps.
type imageSubSet struct {
	owner   *ImageBuffer
	windows map[*Window]struct{}
}

// ImageData holds immutable RGBA pixels for Painter.DrawImage.
// Safe for concurrent creation, Size queries, and drawing from any goroutine
// with zero locking and zero window subscriptions.
type ImageData struct {
	rgba    *image.RGBA
	key     uint64
	version uint64
}

// ImageBuffer holds mutable RGBA pixels for Painter.DrawImageBuffer.
// Safe for concurrent creation, Size queries, and Update calls from any goroutine.
type ImageBuffer struct {
	rgba    *image.RGBA
	subs    *imageSubSet
	key     uint64
	version uint64
}

// validImageBounds enforces the ADR-045/D4472 GPU pixel primitive ceiling
// (8192 px per side, 256 MiB total RGBA bytes), independent of the 32 MP
// clipboard/drag-drop codec limit in core/data_package.go.
func validImageBounds(b image.Rectangle) (w, h int, ok bool) {
	if b.Empty() {
		return 0, 0, false
	}
	w64 := uint64(int64(b.Max.X)) - uint64(int64(b.Min.X))
	h64 := uint64(int64(b.Max.Y)) - uint64(int64(b.Min.Y))
	if w64 == 0 || h64 == 0 || w64 > maxImageDataDim || h64 > maxImageDataDim {
		return 0, 0, false
	}
	if w64*h64*4 > maxImageDataBytes {
		return 0, 0, false
	}
	return int(w64), int(h64), true
}

func validStridedPix(pixLen, stride, w, h, bpp int) bool {
	if w <= 0 || h <= 0 || bpp <= 0 {
		return false
	}
	rowBytes := w * bpp
	if stride < rowBytes || pixLen < rowBytes {
		return false
	}
	if h > 1 && stride > (pixLen-rowBytes)/(h-1) {
		return false
	}
	return true
}

func ycbcrSubsampleDivisors(r image.YCbCrSubsampleRatio) (dx, dy int) {
	switch r {
	case image.YCbCrSubsampleRatio444:
		return 1, 1
	case image.YCbCrSubsampleRatio422:
		return 2, 1
	case image.YCbCrSubsampleRatio420:
		return 2, 2
	case image.YCbCrSubsampleRatio440:
		return 1, 2
	case image.YCbCrSubsampleRatio410:
		return 4, 2
	case image.YCbCrSubsampleRatio411:
		return 4, 1
	default:
		return 1, 1
	}
}

func validYCbCrBacking(y *image.YCbCr, b image.Rectangle, w, h int) bool {
	if !validStridedPix(len(y.Y), y.YStride, w, h, 1) {
		return false
	}
	dx, dy := ycbcrSubsampleDivisors(y.SubsampleRatio)
	cw := (b.Max.X-1)/dx - b.Min.X/dx + 1
	ch := (b.Max.Y-1)/dy - b.Min.Y/dy + 1
	return validStridedPix(len(y.Cb), y.CStride, cw, ch, 1) &&
		validStridedPix(len(y.Cr), y.CStride, cw, ch, 1)
}

func validateStdlibImageBacking(img image.Image, b image.Rectangle, w, h int) (stdlib, ok bool) {
	switch s := img.(type) {
	case *image.RGBA:
		return true, validStridedPix(len(s.Pix), s.Stride, w, h, 4)
	case *image.NRGBA:
		return true, validStridedPix(len(s.Pix), s.Stride, w, h, 4)
	case *image.CMYK:
		return true, validStridedPix(len(s.Pix), s.Stride, w, h, 4)
	case *image.RGBA64:
		return true, validStridedPix(len(s.Pix), s.Stride, w, h, 8)
	case *image.NRGBA64:
		return true, validStridedPix(len(s.Pix), s.Stride, w, h, 8)
	case *image.Gray16:
		return true, validStridedPix(len(s.Pix), s.Stride, w, h, 2)
	case *image.Alpha16:
		return true, validStridedPix(len(s.Pix), s.Stride, w, h, 2)
	case *image.Gray:
		return true, validStridedPix(len(s.Pix), s.Stride, w, h, 1)
	case *image.Alpha:
		return true, validStridedPix(len(s.Pix), s.Stride, w, h, 1)
	case *image.Paletted:
		return true, len(s.Palette) > 0 && validStridedPix(len(s.Pix), s.Stride, w, h, 1)
	case *image.YCbCr:
		return true, validYCbCrBacking(s, b, w, h)
	case *image.NYCbCrA:
		return true, validYCbCrBacking(&s.YCbCr, b, w, h) && validStridedPix(len(s.A), s.AStride, w, h, 1)
	default:
		return false, true
	}
}

func safeImageBounds(img image.Image) (b image.Rectangle, ok bool) {
	defer func() {
		if recover() != nil {
			b = image.Rectangle{}
			ok = false
		}
	}()
	return img.Bounds(), true
}

func drawToPrivateRGBA(img image.Image, b image.Rectangle, w, h int) (dst *image.RGBA) {
	defer func() {
		if recover() != nil {
			dst = nil
		}
	}()
	dst = image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	return dst
}

func copyToPrivateRGBA(img image.Image) *image.RGBA {
	if isTypedNilImage(img) {
		return nil
	}
	b, ok := safeImageBounds(img)
	if !ok {
		return nil
	}
	w, h, ok := validImageBounds(b)
	if !ok {
		return nil
	}
	isStdlib, backingOK := validateStdlibImageBacking(img, b, w, h)
	if !backingOK {
		return nil
	}
	if src, ok := img.(*image.RGBA); ok {
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		rowBytes := w * 4
		for y := range h {
			srcOff := src.PixOffset(b.Min.X, b.Min.Y+y)
			dstOff := y * dst.Stride
			copy(dst.Pix[dstOff:dstOff+rowBytes], src.Pix[srcOff:srcOff+rowBytes])
		}
		return dst
	}
	if isStdlib {
		return drawToPrivateRGBA(img, b, w, h)
	}
	return drawToPrivateRGBA(fixedBoundsImage{Image: img, b: b}, b, w, h)
}

func canAdoptRGBAZeroCopy(rgba *image.RGBA) (int, bool) {
	if rgba == nil {
		return 0, false
	}
	b := rgba.Rect
	if b.Min != (image.Point{}) {
		return 0, false
	}
	w, h, ok := validImageBounds(b)
	if !ok {
		return 0, false
	}
	if rgba.Stride != w*4 {
		return 0, false
	}
	need := h * rgba.Stride // <= maxImageDataBytes (256 MiB), overflow-free on 32/64-bit
	if len(rgba.Pix) < need {
		return 0, false
	}
	return need, true
}

// NewImage creates an immutable ImageData containing a private RGBA copy of img.
// A nil, empty, oversized, or malformed img creates a valid empty ImageData.
func NewImage(img image.Image) *ImageData {
	return &ImageData{
		rgba:    copyToPrivateRGBA(img),
		key:     imageKeys.Add(1),
		version: imageVersions.Add(1),
	}
}

// NewImageFromRGBA creates an immutable ImageData that adopts rgba's backing
// pixel buffer without copying when rgba has zero origin, valid bounded
// dimensions, contiguous stride (4*width), and len(rgba.Pix) >= height*stride
// (retaining rgba.Pix[:need:need]). Callers transfer ownership and must not
// mutate rgba or rgba.Pix afterward. Non-canonical inputs fall back to a
// private copy via NewImage semantics.
func NewImageFromRGBA(rgba *image.RGBA) *ImageData {
	if need, ok := canAdoptRGBAZeroCopy(rgba); ok {
		adopted := &image.RGBA{
			Pix:    rgba.Pix[:need:need],
			Stride: rgba.Stride,
			Rect:   rgba.Rect,
		}
		return &ImageData{
			rgba:    adopted,
			key:     imageKeys.Add(1),
			version: imageVersions.Add(1),
		}
	}
	return &ImageData{
		rgba:    copyToPrivateRGBA(rgba),
		key:     imageKeys.Add(1),
		version: imageVersions.Add(1),
	}
}

// Size returns the pixel dimensions of d, or (0, 0) when d is nil or empty.
func (d *ImageData) Size() (width, height int) {
	if d == nil || d.rgba == nil {
		return 0, 0
	}
	return d.rgba.Rect.Dx(), d.rgba.Rect.Dy()
}

// NewImageBuffer creates a mutable ImageBuffer containing a private RGBA copy of img.
// A nil, empty, oversized, or malformed img creates a valid empty ImageBuffer.
func NewImageBuffer(img image.Image) *ImageBuffer {
	return &ImageBuffer{
		rgba:    copyToPrivateRGBA(img),
		key:     imageKeys.Add(1),
		version: imageVersions.Add(1),
	}
}

func (b *ImageBuffer) lock() *sync.Mutex {
	p := uintptr(unsafe.Pointer(b))
	idx := ((p >> 4) ^ (p >> 12)) & (imageDataLockStripes - 1)
	mu := &imageDataLocks[idx].mu
	mu.Lock()
	return mu
}

// Size returns the pixel dimensions of b, or (0, 0) when b is nil or empty.
func (b *ImageBuffer) Size() (width, height int) {
	if b == nil {
		return 0, 0
	}
	mu := b.lock()
	rgba := b.rgba
	mu.Unlock()
	if rgba == nil {
		return 0, 0
	}
	return rgba.Rect.Dx(), rgba.Rect.Dy()
}

// Update replaces b's pixels with a private RGBA copy of img, preserving b's
// stable GPU texture key while advancing its version and notifying subscribed
// windows. Safe to call from any goroutine.
func (b *ImageBuffer) Update(img image.Image) {
	if b == nil {
		return
	}
	next := copyToPrivateRGBA(img)

	var stackSubs [4]*Window
	var heapSubs []*Window
	nSubs := 0

	mu := b.lock()
	b.rgba = next
	if b.key == 0 {
		b.key = imageKeys.Add(1)
	}
	ver := imageVersions.Add(1)
	b.version = ver
	if b.subs != nil && b.subs.owner == b && len(b.subs.windows) > 0 {
		if len(b.subs.windows) <= len(stackSubs) {
			for w := range b.subs.windows {
				stackSubs[nSubs] = w
				nSubs++
			}
		} else {
			heapSubs = make([]*Window, 0, len(b.subs.windows))
			for w := range b.subs.windows {
				heapSubs = append(heapSubs, w)
			}
			nSubs = len(heapSubs)
		}
	}
	mu.Unlock()

	if nSubs == 0 {
		return
	}
	callerGID := currentGoroutineID()
	if heapSubs != nil {
		for _, w := range heapSubs {
			w.notifyCanvasImageUpdate(b, ver, callerGID)
		}
		return
	}
	for i := range nSubs {
		stackSubs[i].notifyCanvasImageUpdate(b, ver, callerGID)
	}
}

func (b *ImageBuffer) snapshot() (rgba *image.RGBA, key, ver uint64) {
	if b == nil {
		return nil, 0, 0
	}
	mu := b.lock()
	rgba, key, ver = b.rgba, b.key, b.version
	mu.Unlock()
	return rgba, key, ver
}

func (b *ImageBuffer) ensureSubscriberAndCheckVersion(w *Window) uint64 {
	if b == nil || w == nil {
		return 0
	}
	mu := b.lock()
	if b.subs == nil || b.subs.owner != b {
		b.subs = &imageSubSet{
			owner:   b,
			windows: make(map[*Window]struct{}, 2),
		}
	}
	b.subs.windows[w] = struct{}{}
	curVer := b.version
	mu.Unlock()
	return curVer
}

func (b *ImageBuffer) removeSubscriber(w *Window) {
	if b == nil || w == nil {
		return
	}
	mu := b.lock()
	if b.subs != nil && b.subs.owner == b {
		delete(b.subs.windows, w)
		if len(b.subs.windows) == 0 {
			b.subs = nil
		}
	}
	mu.Unlock()
}

func (b *ImageBuffer) subCount() int {
	if b == nil {
		return 0
	}
	mu := b.lock()
	n := 0
	if b.subs != nil && b.subs.owner == b {
		n = len(b.subs.windows)
	}
	mu.Unlock()
	return n
}

type canvasImageNode struct {
	id          NodeID
	minDrawnVer uint64
}

type canvasImageEntry struct {
	inline       [inlineCanvasImageCap]canvasImageNode
	n            int
	extra        []canvasImageNode
	deliveredVer uint64
}

type staleImageVer struct {
	buf *ImageBuffer
	ver uint64
}

func (e *canvasImageEntry) addOrMin(id NodeID, ver uint64) {
	for i := range e.n {
		if e.inline[i].id == id {
			if ver < e.inline[i].minDrawnVer {
				e.inline[i].minDrawnVer = ver
			}
			return
		}
	}
	for i := range e.extra {
		if e.extra[i].id == id {
			if ver < e.extra[i].minDrawnVer {
				e.extra[i].minDrawnVer = ver
			}
			return
		}
	}
	if e.n < inlineCanvasImageCap {
		e.inline[e.n] = canvasImageNode{id: id, minDrawnVer: ver}
		e.n++
		return
	}
	e.extra = append(e.extra, canvasImageNode{id: id, minDrawnVer: ver})
}

func (e *canvasImageEntry) forEach(fn func(canvasImageNode)) {
	for i := range e.n {
		fn(e.inline[i])
	}
	for i := range e.extra {
		fn(e.extra[i])
	}
}

type canvasImageRecord struct {
	nodeID NodeID
	buf    *ImageBuffer
	ver    uint64
}

type canvasImageTracker struct {
	committed      map[*ImageBuffer]canvasImageEntry
	staging        map[*ImageBuffer]canvasImageEntry
	pendingLog     []canvasImageRecord
	staleNodes     []NodeID
	staleDelivered []staleImageVer
}

func (t *canvasImageTracker) begin() {
	clear(t.pendingLog)
	t.pendingLog = t.pendingLog[:0]
	t.staleNodes = t.staleNodes[:0]
	clear(t.staleDelivered)
	t.staleDelivered = t.staleDelivered[:0]
}

func (t *canvasImageTracker) mark() int {
	return len(t.pendingLog)
}

func (t *canvasImageTracker) rewind(m int) {
	if m < 0 {
		m = 0
	}
	if m < len(t.pendingLog) {
		clear(t.pendingLog[m:])
		t.pendingLog = t.pendingLog[:m]
	}
}

func (t *canvasImageTracker) record(nodeID NodeID, buf *ImageBuffer, ver uint64) {
	if nodeID == 0 || buf == nil {
		return
	}
	t.pendingLog = append(t.pendingLog, canvasImageRecord{
		nodeID: nodeID,
		buf:    buf,
		ver:    ver,
	})
}

func (t *canvasImageTracker) rollback() {
	clear(t.pendingLog)
	t.pendingLog = t.pendingLog[:0]
}

func (t *canvasImageTracker) commit(win *Window) {
	if len(t.pendingLog) == 0 && len(t.committed) == 0 {
		return
	}
	if t.staging == nil && len(t.pendingLog) > 0 {
		t.staging = make(map[*ImageBuffer]canvasImageEntry, max(len(t.committed), 4))
	} else {
		clear(t.staging)
	}
	for _, rec := range t.pendingLog {
		entry := t.staging[rec.buf]
		entry.addOrMin(rec.nodeID, rec.ver)
		if rec.ver > entry.deliveredVer {
			entry.deliveredVer = rec.ver
		}
		t.staging[rec.buf] = entry
	}
	for buf, entry := range t.staging {
		if old, ok := t.committed[buf]; ok && old.deliveredVer > entry.deliveredVer {
			entry.deliveredVer = old.deliveredVer
			t.staging[buf] = entry
		}
	}
	if win != nil {
		for buf := range t.committed {
			if _, keep := t.staging[buf]; !keep {
				buf.removeSubscriber(win)
			}
		}
		for buf, entry := range t.staging {
			curVer := buf.ensureSubscriberAndCheckVersion(win)
			hasStale := false
			entry.forEach(func(node canvasImageNode) {
				if node.minDrawnVer != curVer {
					t.staleNodes = append(t.staleNodes, node.id)
					hasStale = true
				}
			})
			if hasStale {
				t.staleDelivered = append(t.staleDelivered, staleImageVer{buf: buf, ver: curVer})
			}
		}
	}
	clear(t.committed)
	t.committed, t.staging = t.staging, t.committed
	clear(t.pendingLog)
	t.pendingLog = t.pendingLog[:0]
}

func (t *canvasImageTracker) flushStale(tree *treeStore, win *Window) {
	if len(t.staleNodes) == 0 || tree == nil {
		if len(t.staleDelivered) > 0 {
			clear(t.staleDelivered)
			t.staleDelivered = t.staleDelivered[:0]
		}
		return
	}
	var stackBuf [8]NodeID
	var stale []NodeID
	if len(t.staleNodes) > len(stackBuf) {
		stale = make([]NodeID, len(t.staleNodes))
		copy(stale, t.staleNodes)
	} else {
		stale = append(stackBuf[:0], t.staleNodes...)
	}
	t.staleNodes = t.staleNodes[:0]

	marked := false
	for _, id := range stale {
		if n := tree.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
			tree.markDirty(n, dirtyPaint)
			marked = true
		}
	}
	if len(t.staleDelivered) > 0 {
		for _, sv := range t.staleDelivered {
			if entry, ok := t.committed[sv.buf]; ok && sv.ver > entry.deliveredVer {
				entry.deliveredVer = sv.ver
				t.committed[sv.buf] = entry
			}
		}
		clear(t.staleDelivered)
		t.staleDelivered = t.staleDelivered[:0]
	}
	if marked && win != nil {
		win.wakeIfNeedsNextFrame()
	}
}

func (t *canvasImageTracker) clearAll(win *Window) {
	clear(t.pendingLog)
	t.pendingLog = t.pendingLog[:0]
	t.staleNodes = t.staleNodes[:0]
	clear(t.staleDelivered)
	t.staleDelivered = t.staleDelivered[:0]
	if win != nil {
		for buf := range t.committed {
			buf.removeSubscriber(win)
		}
	}
	clear(t.committed)
	clear(t.staging)
	t.committed = nil
	t.staging = nil
}

type pendingImageUpdate struct {
	win *Window
	buf *ImageBuffer
	ver uint64
}

type activeUIAppSlot struct {
	gid   uint64
	app   *App
	depth int
}

type activeUIAppEntry struct {
	app   *App
	depth int
}

type activeUIAppToken struct {
	prevApp                  *App
	actionScopeApp           *App
	gid                      uint64
	prevDepth                int
	actionReportMark         int
	prevAppActionReportMark  int
	prevActionReportDepth    uint32
	prevAppActionReportDepth uint32
	pushed                   bool
}

type activeUIAppsState struct {
	mu       sync.Mutex
	inline   [activeUIAppsInlineCap]activeUIAppSlot
	overflow map[uint64]activeUIAppEntry
}

var activeUIApps activeUIAppsState

func pushActiveUIApp(a *App) activeUIAppToken {
	return pushActiveUIAppWithActionScope(a, true)
}

func pushActiveUIAppKeepActionScope(a *App) activeUIAppToken {
	return pushActiveUIAppWithActionScope(a, false)
}

func pushActiveUIAppWithActionScope(a *App, resetActionScope bool) activeUIAppToken {
	if a == nil {
		return activeUIAppToken{}
	}
	var tok activeUIAppToken
	if gid := a.uiGID.Load(); gid != 0 {
		tok = pushActiveUIAppForGID(gid, a)
	}
	if resetActionScope {
		if a.actionReportDepth > 0 {
			tok.actionScopeApp = a
			tok.prevActionReportDepth = a.actionReportDepth
			tok.actionReportMark = a.reportedErrMark()
			a.actionReportDepth = 0
		}
		if tok.pushed && tok.prevApp != nil && tok.prevApp != a && tok.prevApp.actionReportDepth > 0 {
			tok.prevAppActionReportDepth = tok.prevApp.actionReportDepth
			tok.prevAppActionReportMark = tok.prevApp.reportedErrMark()
			tok.prevApp.actionReportDepth = 0
		}
	}
	return tok
}

func pushActiveUIAppForGID(gid uint64, a *App) activeUIAppToken {
	if gid == 0 || a == nil {
		return activeUIAppToken{}
	}
	activeUIApps.mu.Lock()
	defer activeUIApps.mu.Unlock()

	freeIdx := -1
	for i := range activeUIApps.inline {
		slot := &activeUIApps.inline[i]
		if slot.gid == gid {
			if slot.app == a {
				slot.depth++
				return activeUIAppToken{gid: gid, pushed: true}
			}
			tok := activeUIAppToken{
				gid:       gid,
				prevApp:   slot.app,
				prevDepth: slot.depth,
				pushed:    true,
			}
			slot.app = a
			slot.depth = 1
			return tok
		}
		if slot.gid == 0 && freeIdx < 0 {
			freeIdx = i
		}
	}
	if activeUIApps.overflow != nil {
		if entry, ok := activeUIApps.overflow[gid]; ok {
			if entry.app == a {
				entry.depth++
				activeUIApps.overflow[gid] = entry
				return activeUIAppToken{gid: gid, pushed: true}
			}
			tok := activeUIAppToken{
				gid:       gid,
				prevApp:   entry.app,
				prevDepth: entry.depth,
				pushed:    true,
			}
			activeUIApps.overflow[gid] = activeUIAppEntry{app: a, depth: 1}
			return tok
		}
	}
	if freeIdx >= 0 {
		activeUIApps.inline[freeIdx] = activeUIAppSlot{gid: gid, app: a, depth: 1}
		return activeUIAppToken{gid: gid, pushed: true}
	}
	if activeUIApps.overflow == nil {
		activeUIApps.overflow = make(map[uint64]activeUIAppEntry)
	}
	activeUIApps.overflow[gid] = activeUIAppEntry{app: a, depth: 1}
	return activeUIAppToken{gid: gid, pushed: true}
}

func popActiveUIApp(tok activeUIAppToken) {
	if tok.prevAppActionReportDepth > 0 {
		tok.prevApp.truncateActionReportedErrs(tok.prevAppActionReportMark)
		tok.prevApp.actionReportDepth = tok.prevAppActionReportDepth
	}
	if a := tok.actionScopeApp; a != nil {
		a.truncateActionReportedErrs(tok.actionReportMark)
		a.actionReportDepth = tok.prevActionReportDepth
	}
	if !tok.pushed {
		return
	}
	activeUIApps.mu.Lock()
	defer activeUIApps.mu.Unlock()

	for i := range activeUIApps.inline {
		slot := &activeUIApps.inline[i]
		if slot.gid != tok.gid {
			continue
		}
		if tok.prevApp != nil {
			slot.app = tok.prevApp
			slot.depth = tok.prevDepth
			return
		}
		slot.depth--
		if slot.depth <= 0 {
			*slot = activeUIAppSlot{}
		}
		return
	}
	if activeUIApps.overflow == nil {
		return
	}
	entry, ok := activeUIApps.overflow[tok.gid]
	if !ok {
		return
	}
	if tok.prevApp != nil {
		activeUIApps.overflow[tok.gid] = activeUIAppEntry{app: tok.prevApp, depth: tok.prevDepth}
		return
	}
	entry.depth--
	if entry.depth <= 0 {
		delete(activeUIApps.overflow, tok.gid)
		return
	}
	activeUIApps.overflow[tok.gid] = entry
}

func currentActiveUIApp(gid uint64) (*App, bool) {
	if gid == 0 {
		return nil, false
	}
	activeUIApps.mu.Lock()
	defer activeUIApps.mu.Unlock()

	for i := range activeUIApps.inline {
		if activeUIApps.inline[i].gid == gid {
			return activeUIApps.inline[i].app, true
		}
	}
	if activeUIApps.overflow != nil {
		if entry, ok := activeUIApps.overflow[gid]; ok {
			return entry.app, true
		}
	}
	return nil, false
}

func (w *Window) notifyCanvasImageUpdate(b *ImageBuffer, ver, callerGID uint64) {
	if w == nil || w.app == nil || w.async.closedAtomic.Load() || !w.app.isAlive() {
		return
	}
	sameThread := callerGID != 0 && callerGID == w.app.uiGID.Load()
	if sameThread {
		if act, found := currentActiveUIApp(callerGID); found && act != w.app {
			sameThread = false
		}
	}
	if !sameThread {
		w.app.postExternalForWindow(w, func() { w.deliverCanvasImageUpdateOnUI(b, ver) }, nil)
		return
	}
	w.deliverCanvasImageUpdateOnUI(b, ver)
}

func (w *Window) deliverCanvasImageUpdateOnUI(b *ImageBuffer, ver uint64) {
	if w == nil || w.closed || w.app == nil || !w.app.isAlive() || w.pipeline == nil {
		return
	}
	if w.app.isVerifyReadOnly() {
		w.app.pendingImageUpdates = append(w.app.pendingImageUpdates, pendingImageUpdate{
			win: w,
			buf: b,
			ver: ver,
		})
		return
	}
	if !phaseAllowsImmediateFlush(w.app.effectivePhase()) || w.app.hasAnyWindowProducingFrame() {
		w.app.postExternalForWindow(w, func() { w.deliverCanvasImageUpdateOnUI(b, ver) }, nil)
		return
	}
	w.markSubscribedCanvasNodesDirty(b, ver)
}

func (w *Window) markSubscribedCanvasNodesDirty(b *ImageBuffer, ver uint64) {
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil || b == nil {
		return
	}
	entry, ok := w.pipeline.canvasImages.committed[b]
	if !ok {
		return
	}
	if ver > entry.deliveredVer {
		entry.deliveredVer = ver
		w.pipeline.canvasImages.committed[b] = entry
	}
	marked := false
	tree := w.pipeline.tree
	entry.forEach(func(node canvasImageNode) {
		if node.minDrawnVer >= ver {
			return
		}
		if n := tree.arena.resolve(node.id); n != nil && n.flags&flagDead == 0 {
			tree.markDirty(n, dirtyPaint)
			marked = true
		}
	})
	if marked {
		w.wakeIfNeedsNextFrame()
	}
}

func (a *App) flushPendingImageUpdatesIfWritable() {
	if a == nil || len(a.pendingImageUpdates) == 0 || a.isVerifyReadOnly() {
		return
	}
	if !a.isAlive() {
		clear(a.pendingImageUpdates)
		a.pendingImageUpdates = nil
		return
	}
	pending := a.pendingImageUpdates
	a.pendingImageUpdates = nil
	for i := range pending {
		u := pending[i]
		pending[i] = pendingImageUpdate{}
		if u.win != nil {
			u.win.deliverCanvasImageUpdateOnUI(u.buf, u.ver)
		}
	}
}

func (w *Window) closeCanvasResources() {
	if w == nil || w.pipeline == nil {
		return
	}
	w.pipeline.clearEmptyCanvasState()
	if w.pipeline.paths != nil {
		w.pipeline.paths.discardAll()
		w.pipeline.paths = nil
	}
}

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
)

var (
	imageKeys     atomic.Uint64
	imageVersions atomic.Uint64

	imageDataLocks [imageDataLockStripes]struct {
		mu sync.Mutex
		_  [64]byte // pad across cache lines to prevent false sharing
	}
)

// imageSubSet stores subscribing windows for a specific *ImageData identity so
// shallow copies never alias mutable subscription maps.
type imageSubSet struct {
	owner   *ImageData
	windows map[*Window]struct{}
}

// ImageData holds immutable RGBA pixels for Painter.DrawImage.
// Safe for concurrent creation, Size queries, and Update calls from any goroutine.
type ImageData struct {
	rgba    *image.RGBA
	key     uint64
	version uint64
	subs    *imageSubSet
}

// NewImage creates an ImageData containing a private RGBA copy of img.
// A nil or empty img creates a valid empty ImageData.
func NewImage(img image.Image) *ImageData {
	return &ImageData{
		rgba:    copyToPrivateRGBA(img),
		key:     imageKeys.Add(1),
		version: imageVersions.Add(1),
	}
}

func copyToPrivateRGBA(img image.Image) *image.RGBA {
	if img == nil {
		return nil
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if src, ok := img.(*image.RGBA); ok {
		rowBytes := w * 4
		for y := range h {
			srcOff := src.PixOffset(b.Min.X, b.Min.Y+y)
			dstOff := y * dst.Stride
			copy(dst.Pix[dstOff:dstOff+rowBytes], src.Pix[srcOff:srcOff+rowBytes])
		}
		return dst
	}
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	return dst
}

func (d *ImageData) lock() *sync.Mutex {
	p := uintptr(unsafe.Pointer(d))
	idx := ((p >> 4) ^ (p >> 12)) & (imageDataLockStripes - 1)
	mu := &imageDataLocks[idx].mu
	mu.Lock()
	return mu
}

// Size returns the pixel dimensions of d, or (0, 0) when d is nil or empty.
func (d *ImageData) Size() (width, height int) {
	if d == nil {
		return 0, 0
	}
	mu := d.lock()
	rgba := d.rgba
	mu.Unlock()
	if rgba == nil {
		return 0, 0
	}
	return rgba.Rect.Dx(), rgba.Rect.Dy()
}

// Update replaces d's pixels with a private RGBA copy of img, preserving d's
// stable GPU texture key while advancing its version and notifying subscribed
// windows. Safe to call from any goroutine.
func (d *ImageData) Update(img image.Image) {
	if d == nil {
		return
	}
	next := copyToPrivateRGBA(img)

	var stackSubs [4]*Window
	var heapSubs []*Window
	nSubs := 0

	mu := d.lock()
	d.rgba = next
	if d.key == 0 {
		d.key = imageKeys.Add(1)
	}
	ver := imageVersions.Add(1)
	d.version = ver
	if d.subs != nil && d.subs.owner == d && len(d.subs.windows) > 0 {
		if len(d.subs.windows) <= len(stackSubs) {
			for w := range d.subs.windows {
				stackSubs[nSubs] = w
				nSubs++
			}
		} else {
			heapSubs = make([]*Window, 0, len(d.subs.windows))
			for w := range d.subs.windows {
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
			w.notifyCanvasImageUpdate(d, ver, callerGID)
		}
		return
	}
	for i := range nSubs {
		stackSubs[i].notifyCanvasImageUpdate(d, ver, callerGID)
	}
}

func (d *ImageData) snapshot() (rgba *image.RGBA, key, ver uint64) {
	if d == nil {
		return nil, 0, 0
	}
	mu := d.lock()
	rgba, key, ver = d.rgba, d.key, d.version
	mu.Unlock()
	return rgba, key, ver
}

func (d *ImageData) ensureSubscriberAndCheckVersion(w *Window) uint64 {
	if d == nil || w == nil {
		return 0
	}
	mu := d.lock()
	if d.subs == nil || d.subs.owner != d {
		d.subs = &imageSubSet{
			owner:   d,
			windows: make(map[*Window]struct{}, 2),
		}
	}
	d.subs.windows[w] = struct{}{}
	curVer := d.version
	mu.Unlock()
	return curVer
}

func (d *ImageData) removeSubscriber(w *Window) {
	if d == nil || w == nil {
		return
	}
	mu := d.lock()
	if d.subs != nil && d.subs.owner == d {
		delete(d.subs.windows, w)
		if len(d.subs.windows) == 0 {
			d.subs = nil
		}
	}
	mu.Unlock()
}

func (d *ImageData) subCount() int {
	if d == nil {
		return 0
	}
	mu := d.lock()
	n := 0
	if d.subs != nil && d.subs.owner == d {
		n = len(d.subs.windows)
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
	img *ImageData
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
	img    *ImageData
	ver    uint64
}

type canvasImageTracker struct {
	committed      map[*ImageData]canvasImageEntry
	staging        map[*ImageData]canvasImageEntry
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

func (t *canvasImageTracker) record(nodeID NodeID, img *ImageData, ver uint64) {
	if nodeID == 0 || img == nil {
		return
	}
	t.pendingLog = append(t.pendingLog, canvasImageRecord{
		nodeID: nodeID,
		img:    img,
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
		t.staging = make(map[*ImageData]canvasImageEntry, max(len(t.committed), 4))
	} else {
		clear(t.staging)
	}
	for _, rec := range t.pendingLog {
		entry := t.staging[rec.img]
		entry.addOrMin(rec.nodeID, rec.ver)
		if rec.ver > entry.deliveredVer {
			entry.deliveredVer = rec.ver
		}
		t.staging[rec.img] = entry
	}
	for img, entry := range t.staging {
		if old, ok := t.committed[img]; ok && old.deliveredVer > entry.deliveredVer {
			entry.deliveredVer = old.deliveredVer
			t.staging[img] = entry
		}
	}
	if win != nil {
		for img := range t.committed {
			if _, keep := t.staging[img]; !keep {
				img.removeSubscriber(win)
			}
		}
		for img, entry := range t.staging {
			curVer := img.ensureSubscriberAndCheckVersion(win)
			hasStale := false
			entry.forEach(func(node canvasImageNode) {
				if node.minDrawnVer != curVer {
					t.staleNodes = append(t.staleNodes, node.id)
					hasStale = true
				}
			})
			if hasStale {
				t.staleDelivered = append(t.staleDelivered, staleImageVer{img: img, ver: curVer})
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
			if entry, ok := t.committed[sv.img]; ok && sv.ver > entry.deliveredVer {
				entry.deliveredVer = sv.ver
				t.committed[sv.img] = entry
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
		for img := range t.committed {
			img.removeSubscriber(win)
		}
	}
	clear(t.committed)
	clear(t.staging)
	t.committed = nil
	t.staging = nil
}

type pendingImageUpdate struct {
	win *Window
	img *ImageData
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
	gid       uint64
	prevApp   *App
	prevDepth int
	pushed    bool
}

type activeUIAppsState struct {
	mu       sync.Mutex
	inline   [activeUIAppsInlineCap]activeUIAppSlot
	overflow map[uint64]activeUIAppEntry
}

var activeUIApps activeUIAppsState

func pushActiveUIApp(a *App) activeUIAppToken {
	if a == nil {
		return activeUIAppToken{}
	}
	gid := a.uiGID.Load()
	if gid == 0 {
		return activeUIAppToken{}
	}
	return pushActiveUIAppForGID(gid, a)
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

func (w *Window) notifyCanvasImageUpdate(d *ImageData, ver, callerGID uint64) {
	if w == nil || w.app == nil || w.extClosed.Load() || !w.app.isAlive() {
		return
	}
	sameThread := callerGID != 0 && callerGID == w.app.uiGID.Load()
	if sameThread {
		if act, found := currentActiveUIApp(callerGID); found && act != w.app {
			sameThread = false
		}
	}
	if !sameThread {
		if w.app.postExternalForWindow(w, func() { w.deliverCanvasImageUpdateOnUI(d, ver) }) {
			w.wakeOnNeedsFrame()
		}
		return
	}
	w.deliverCanvasImageUpdateOnUI(d, ver)
}

func (w *Window) deliverCanvasImageUpdateOnUI(d *ImageData, ver uint64) {
	if w == nil || w.closed || w.app == nil || !w.app.isAlive() || w.pipeline == nil {
		return
	}
	if w.app.isVerifyReadOnly() {
		w.app.pendingImageUpdates = append(w.app.pendingImageUpdates, pendingImageUpdate{
			win: w,
			img: d,
			ver: ver,
		})
		return
	}
	if !phaseAllowsImmediateFlush(w.app.effectivePhase()) || w.app.hasAnyWindowProducingFrame() {
		if w.app.postExternalForWindow(w, func() { w.deliverCanvasImageUpdateOnUI(d, ver) }) {
			w.wakeOnNeedsFrame()
		}
		return
	}
	w.markSubscribedCanvasNodesDirty(d, ver)
}

func (w *Window) markSubscribedCanvasNodesDirty(d *ImageData, ver uint64) {
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil || d == nil {
		return
	}
	entry, ok := w.pipeline.canvasImages.committed[d]
	if !ok {
		return
	}
	if ver > entry.deliveredVer {
		entry.deliveredVer = ver
		w.pipeline.canvasImages.committed[d] = entry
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
			u.win.deliverCanvasImageUpdateOnUI(u.img, u.ver)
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

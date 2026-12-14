package ui

import (
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"
)

const imageDataLockStripes = 64

var imageDataLocks [imageDataLockStripes]struct {
	mu sync.Mutex
	_  [64]byte // pad to avoid false sharing across cache lines
}

// imageSubSet holds a window subscription set owned by a specific *ImageData so
// shallow value copies of an unsubscribed or subscribed ImageData never share
// mutable map state across identities.
type imageSubSet struct {
	owner   *ImageData
	windows map[*windowRuntime]struct{}
}

func (d *ImageData) lock() *sync.Mutex {
	p := uintptr(unsafe.Pointer(d))
	idx := ((p >> 4) ^ (p >> 12)) & (imageDataLockStripes - 1)
	mu := &imageDataLocks[idx].mu
	mu.Lock()
	return mu
}

type canvasImageSlot struct {
	minVer uint64
}

// canvasImageTracker tracks a window's ImageData subscriptions across candidate
// frames on the window's UI thread. committed is the single source of truth for
// which ImageData instances hold a subscription entry for this window.
type canvasImageTracker struct {
	committed map[*ImageData]canvasImageSlot
	pending   map[*ImageData]canvasImageSlot
	active    bool
}

const gidScratchSlots = 32

var gidScratch [gidScratchSlots]struct {
	busy atomic.Bool
	buf  [32]byte
	_    [32]byte // pad past 64B cache line to prevent cross-core false sharing
}

func acquireGIDScratch() int {
	for i := range gidScratch {
		if !gidScratch[i].busy.Load() && gidScratch[i].busy.CompareAndSwap(false, true) {
			return i
		}
	}
	return -1
}

func parseGoroutineID(b []byte) uint64 {
	const prefix = "goroutine "
	if len(b) <= len(prefix) || string(b[:len(prefix)]) != prefix {
		return 0
	}
	var id uint64
	for i := len(prefix); i < len(b); i++ {
		c := b[i]
		if c < '0' || c > '9' {
			if i == len(prefix) {
				return 0
			}
			return id
		}
		id = id*10 + uint64(c-'0')
	}
	return 0
}

func currentGoroutineID() uint64 {
	if slot := acquireGIDScratch(); slot >= 0 {
		buf := gidScratch[slot].buf[:]
		n := runtime.Stack(buf, false)
		id := parseGoroutineID(buf[:n])
		gidScratch[slot].busy.Store(false)
		return id
	}
	var fallback [32]byte
	n := runtime.Stack(fallback[:], false)
	return parseGoroutineID(fallback[:n])
}

func (a *App) enterUIThread() uint64 {
	if a == nil {
		return 0
	}
	gid := currentGoroutineID()
	if gid == 0 {
		return a.uiGoroutine.Load()
	}
	return a.uiGoroutine.Swap(gid)
}

func (a *App) leaveUIThread(prev uint64) {
	if a != nil {
		a.uiGoroutine.Store(prev)
	}
}

func (d *ImageData) ensureSubscriberAndCheckStale(w *windowRuntime, drawnVer uint64) bool {
	if d == nil || w == nil {
		return false
	}
	mu := d.lock()
	if d.subs == nil || d.subs.owner != d {
		d.subs = &imageSubSet{
			owner:   d,
			windows: make(map[*windowRuntime]struct{}),
		}
	}
	d.subs.windows[w] = struct{}{}
	stale := d.version != drawnVer
	mu.Unlock()
	return stale
}

func (d *ImageData) removeSubscriber(w *windowRuntime) {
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

func (w *windowRuntime) beginCanvasImages() {
	if w == nil || w.verifying() || w.rechecking {
		return
	}
	if w.closed {
		w.canvasImages.active = false
		clear(w.canvasImages.pending)
		return
	}
	if w.canvasImages.pending == nil && len(w.canvasImages.committed) > 0 {
		w.canvasImages.pending = make(map[*ImageData]canvasImageSlot, len(w.canvasImages.committed))
	} else {
		clear(w.canvasImages.pending)
	}
	w.canvasImages.active = true
}

func (w *windowRuntime) recordCanvasImage(img *ImageData, ver uint64) {
	if w == nil || w.closed || !w.canvasImages.active || img == nil {
		return
	}
	if w.canvasImages.pending == nil {
		w.canvasImages.pending = make(map[*ImageData]canvasImageSlot, 4)
	}
	if slot, exists := w.canvasImages.pending[img]; exists {
		if ver < slot.minVer {
			slot.minVer = ver
			w.canvasImages.pending[img] = slot
		}
		return
	}
	w.canvasImages.pending[img] = canvasImageSlot{minVer: ver}
}

func (w *windowRuntime) commitCanvasImages() {
	if w == nil || w.verifying() {
		return
	}
	if w.closed {
		w.closeCanvasImages()
		return
	}
	if !w.canvasImages.active {
		return
	}
	w.canvasImages.active = false
	pending := w.canvasImages.pending
	committed := w.canvasImages.committed
	if len(pending) == 0 && len(committed) == 0 {
		return
	}

	for img := range committed {
		if _, keep := pending[img]; !keep {
			img.removeSubscriber(w)
		}
	}

	stale := false
	for img, slot := range pending {
		if img.ensureSubscriberAndCheckStale(w, slot.minVer) {
			stale = true
		}
	}

	clear(committed)
	w.canvasImages.committed = pending
	w.canvasImages.pending = committed

	if stale && !w.closed {
		w.invalidateCanvasRepaint()
	}
}

func (w *windowRuntime) rollbackCanvasImages() {
	if w == nil || w.verifying() || !w.canvasImages.active {
		return
	}
	w.canvasImages.active = false
	clear(w.canvasImages.pending)
}

func (w *windowRuntime) closeCanvasImages() {
	if w == nil || w.verifying() {
		return
	}
	w.canvasImages.active = false
	clear(w.canvasImages.pending)
	for img := range w.canvasImages.committed {
		img.removeSubscriber(w)
	}
	clear(w.canvasImages.committed)
	w.canvasImages.committed = nil
	w.canvasImages.pending = nil
}

func (w *windowRuntime) invalidateCanvasImageIfSubscribed(img *ImageData, targetVer uint64) {
	if w == nil || w.closed || w.rechecking {
		return
	}
	slot, ok := w.canvasImages.committed[img]
	if !ok || targetVer <= slot.minVer {
		return
	}
	w.invalidateCanvasRepaint()
}

func (w *windowRuntime) notifyCanvasImageUpdate(img *ImageData, ver, callerGID uint64) {
	a := w.app
	if a == nil {
		return
	}
	if callerGID != 0 && a.uiGoroutine.Load() == callerGID {
		w.invalidateCanvasImageIfSubscribed(img, ver)
		return
	}
	a.post(func() {
		w.invalidateCanvasImageIfSubscribed(img, ver)
	})
}

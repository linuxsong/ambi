package ui

import (
	"container/list"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"io/fs"
	"math"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/svg"
)

const (
	defaultVectorMaskBudget = 16 << 20 // 16 MiB LRU limit for rasterized vector mask tiles
	defaultVectorRGBABudget = 16 << 20 // 16 MiB LRU limit for rasterized original-mode RGBA icons
	maxIconRasterCacheSide  = 512      // larger vectors bypass cache and stream directly
	iconReadQuota           = 8
	defaultIdleVectorJobs   = 256
	iconMaskAlphaHeader     = 64
	iconRGBAHeader          = 64
	iconMaskKeyNamespace    = uint64(0x4943) << 48
	iconSlowKeyNamespace    = uint64(0x4954) << 48
	// High bits 63 (colorGlyphKey) and 62 (pathKeyBit) are reserved; use bit 61
	// ("IR"/"IS" masked into bits 48..61) so original-mode icon keys never
	// collide with ImageData, canvas paths, or color glyphs.
	iconRGBAKeyNamespace     = uint64(0x2952) << 48
	iconRGBASlowKeyNamespace = uint64(0x2953) << 48
)

var vectorLoaderIDs atomic.Uint64

type vectorIconKeyKind uint8

const (
	vectorKeyNone vectorIconKeyKind = iota
	vectorKeySVGFile
	vectorKeySVGResource
	vectorKeySVGBytes
	vectorKeyPath
)

type vectorIconKey struct {
	kind       vectorIconKeyKind
	name       string
	version    string
	filesystem fs.FS
	identity   uint64
}

type pathVectorEntry struct {
	viewBoxWidth  float32
	viewBoxHeight float32
	hasStroke     bool
	input         *pathIconInput
}

func vectorKeyOf(src IconSource) (vectorIconKey, *svgIconInput, *pathVectorEntry, iconSourceProblem) {
	switch v := src.(type) {
	case SVGIcon:
		if v.Zero() {
			return vectorIconKey{}, nil, nil, iconProblemNone
		}
		var kind vectorIconKeyKind
		switch v.key.kind {
		case svgIconFile:
			kind = vectorKeySVGFile
		case svgIconResource:
			kind = vectorKeySVGResource
		case svgIconBytes:
			kind = vectorKeySVGBytes
		}
		key := vectorIconKey{
			kind:       kind,
			name:       v.key.name,
			version:    v.key.version,
			filesystem: v.key.filesystem,
			identity:   v.key.identity,
		}
		return key, v.input, nil, v.problem
	case PathIcon:
		if v.Zero() {
			return vectorIconKey{}, nil, nil, iconProblemNone
		}
		key := vectorIconKey{
			kind:     vectorKeyPath,
			identity: v.key.identity,
		}
		var entry *pathVectorEntry
		if v.problem == iconProblemNone && v.input != nil {
			entry = &pathVectorEntry{
				viewBoxWidth:  v.key.viewBoxWidth,
				viewBoxHeight: v.key.viewBoxHeight,
				hasStroke:     v.key.hasStroke,
				input:         v.input,
			}
		}
		return key, nil, entry, v.problem
	default:
		return vectorIconKey{}, nil, nil, iconProblemNone
	}
}

type vectorIconSnapshot struct {
	vector *svg.Vector
	err    error
}

func (s vectorIconSnapshot) ready() bool {
	return s.vector != nil || s.err != nil
}

type vectorSubscriber struct {
	ready func(vectorIconKey)
}

type vectorJob struct {
	key       vectorIconKey
	id        uint64
	ctx       context.Context
	cancel    context.CancelFunc
	listeners map[*vectorSubscriber]int
	fsys      fs.FS
	queue     *list.Element
	idleElem  *list.Element
	result    vectorIconSnapshot
}

type vectorCompletion struct {
	key    vectorIconKey
	id     uint64
	vector *svg.Vector
	err    error
}

type vectorMailbox struct {
	mu      sync.Mutex
	wake    func()
	results []vectorCompletion
}

func (box *vectorMailbox) deliver(c vectorCompletion) {
	box.mu.Lock()
	wake := box.wake
	first := len(box.results) == 0
	if wake != nil {
		box.results = append(box.results, c)
	}
	box.mu.Unlock()
	if first && wake != nil {
		wake()
	}
}

func (box *vectorMailbox) take() []vectorCompletion {
	box.mu.Lock()
	out := box.results
	box.results = nil
	box.mu.Unlock()
	return out
}

func (box *vectorMailbox) close() {
	box.mu.Lock()
	box.wake, box.results = nil, nil
	box.mu.Unlock()
}

type iconRasterKey struct {
	handle   uint32
	physW    uint16
	physH    uint16
	mirrored bool
}

type iconMaskTile struct {
	offsetX, offsetY int16
	key              uint64
	mask             *image.Alpha
}

type iconMaskCacheEntry struct {
	key   iconRasterKey
	tiles []iconMaskTile
	bytes int
	elem  *list.Element
}

type iconRGBAKey struct {
	handle   uint32
	physW    uint16
	physH    uint16
	mirrored bool
	color    uint32 // packed RGBA8 of currentColor when UsesCurrentColor; 0 otherwise
}

type iconRGBACacheEntry struct {
	key    iconRGBAKey
	imgKey uint64
	img    *image.RGBA
	bytes  int
	elem   *list.Element
}

type vectorIconLoader struct {
	id           uint64
	mailbox      *vectorMailbox
	jobs         map[vectorIconKey]*vectorJob
	readQ        list.List
	idleJobs     list.List // LRU of unsubscribed ready jobs (back = oldest)
	idleJobLimit int
	activeReads  int
	maxReads     int
	nextJobID    uint64

	// Handle registration maps custom keys to stable uint32 handles carrying
	// customIconHandleBit. UI-thread only.
	nextSeq      uint32
	nextHandleID uint64
	handles      map[vectorIconKey]uint32
	byHandle     map[uint32]vectorIconKey
	handleIDs    map[uint32]uint64
	syncVectors  map[uint32]*svg.Vector
	syncPaths    map[uint32]*pathVectorEntry
	syncRefs     map[vectorIconKey]int
	syncIdle     list.List // LRU of zero-ref sync vectorIconKey (back = oldest)
	syncIdleIdx  map[vectorIconKey]*list.Element

	// LRU pixel-mask cache for vectors <= maxIconRasterCacheSide per side.
	maskBudget  int
	maskBytes   int
	maskSeq     uint64
	maskEntries map[iconRasterKey]*iconMaskCacheEntry
	maskLRU     list.List // front = MRU, back = LRU

	// LRU premultiplied RGBA cache for IconRenderingOriginal vectors <= maxIconRasterCacheSide per side.
	rgbaBudget  int
	rgbaBytes   int
	rgbaEntries map[iconRGBAKey]*iconRGBACacheEntry
	rgbaLRU     list.List // front = MRU, back = LRU

	// Test/telemetry counters (UI-thread only).
	rasterCount       uint64
	cacheHits         uint64
	slowPathCount     uint64
	rgbaRasterCount   uint64
	rgbaCacheHits     uint64
	rgbaSlowPathCount uint64
}

func (a *App) iconLoader() *vectorIconLoader {
	if a.icons == nil {
		loader := &vectorIconLoader{
			id:           vectorLoaderIDs.Add(1),
			mailbox:      &vectorMailbox{},
			jobs:         make(map[vectorIconKey]*vectorJob),
			maxReads:     iconReadQuota,
			idleJobLimit: defaultIdleVectorJobs,
			handles:      make(map[vectorIconKey]uint32),
			byHandle:     make(map[uint32]vectorIconKey),
			handleIDs:    make(map[uint32]uint64),
			syncVectors:  make(map[uint32]*svg.Vector),
			syncPaths:    make(map[uint32]*pathVectorEntry),
			syncRefs:     make(map[vectorIconKey]int),
			syncIdleIdx:  make(map[vectorIconKey]*list.Element),
			maskBudget:   defaultVectorMaskBudget,
			maskEntries:  make(map[iconRasterKey]*iconMaskCacheEntry),
			rgbaBudget:   defaultVectorRGBABudget,
			rgbaEntries:  make(map[iconRGBAKey]*iconRGBACacheEntry),
		}
		loader.mailbox.wake = func() { a.post(a.receiveIcons) }
		a.icons = loader
	}
	return a.icons
}

func (a *App) receiveIcons() {
	if l := a.icons; l != nil {
		l.receive()
	}
}

func (a *App) stopIcons() {
	if l := a.icons; l != nil {
		l.mailbox.close()
		for _, job := range l.jobs {
			if job.cancel != nil {
				job.cancel()
			}
		}
		l.jobs = nil
		l.handles = nil
		l.byHandle = nil
		l.handleIDs = nil
		l.syncVectors = nil
		l.syncPaths = nil
		l.syncRefs = nil
		l.syncIdle.Init()
		l.syncIdleIdx = nil
		l.maskEntries = nil
		l.maskLRU.Init()
		l.maskBytes = 0
		l.rgbaEntries = nil
		l.rgbaLRU.Init()
		l.rgbaBytes = 0
		a.icons = nil
	}
	a.eachRuntime(func(w *windowRuntime) {
		w.dropVectorIcons()
	})
}

func (l *vectorIconLoader) registerHandle(key vectorIconKey, svgIn *svgIconInput, pathEntry *pathVectorEntry) uint32 {
	if key.kind == vectorKeyNone {
		return 0
	}
	if h, ok := l.handles[key]; ok {
		return h
	}
	l.nextSeq++
	if l.nextSeq == 0 || l.nextSeq > customIconSeqMask {
		l.nextSeq = 1
	}
	h := customIconHandleBit | l.nextSeq
	for _, exists := l.byHandle[h]; exists; _, exists = l.byHandle[h] {
		l.nextSeq++
		if l.nextSeq == 0 || l.nextSeq > customIconSeqMask {
			l.nextSeq = 1
		}
		h = customIconHandleBit | l.nextSeq
	}
	l.handles[key] = h
	l.byHandle[h] = key
	l.nextHandleID++
	l.handleIDs[h] = l.nextHandleID
	if key.kind == vectorKeySVGBytes && svgIn != nil && svgIn.compiled != nil {
		l.syncVectors[h] = svgIn.compiled
	} else if key.kind == vectorKeyPath && pathEntry != nil {
		l.syncPaths[h] = pathEntry
	}
	return h
}

func (l *vectorIconLoader) snapshot(key vectorIconKey) vectorIconSnapshot {
	if l == nil || key.kind == vectorKeyNone {
		return vectorIconSnapshot{}
	}
	if job := l.jobs[key]; job != nil {
		return job.result
	}
	return vectorIconSnapshot{}
}

func (l *vectorIconLoader) subscribe(key vectorIconKey, fsys fs.FS, listener *vectorSubscriber) {
	if key.kind != vectorKeySVGFile && key.kind != vectorKeySVGResource {
		return
	}
	job := l.jobs[key]
	if job == nil {
		l.nextJobID++
		ctx, cancel := context.WithCancel(context.Background())
		job = &vectorJob{
			key:       key,
			id:        l.nextJobID,
			ctx:       ctx,
			cancel:    cancel,
			listeners: make(map[*vectorSubscriber]int),
			fsys:      fsys,
		}
		l.jobs[key] = job
		job.queue = l.readQ.PushBack(job)
	} else if job.idleElem != nil {
		l.idleJobs.Remove(job.idleElem)
		job.idleElem = nil
	}
	job.listeners[listener]++
}

func (l *vectorIconLoader) unsubscribe(key vectorIconKey, listener *vectorSubscriber) {
	job := l.jobs[key]
	if job == nil {
		return
	}
	if n := job.listeners[listener]; n <= 1 {
		delete(job.listeners, listener)
	} else {
		job.listeners[listener] = n - 1
	}
	if len(job.listeners) > 0 {
		return
	}
	if !job.result.ready() {
		if job.queue != nil {
			l.readQ.Remove(job.queue)
			job.queue = nil
		}
		if job.cancel != nil {
			job.cancel()
		}
		delete(l.jobs, key)
		l.releaseHandle(key)
		return
	}
	if job.idleElem == nil {
		job.idleElem = l.idleJobs.PushFront(job)
		l.trimIdleJobs()
	}
}

func (l *vectorIconLoader) retainSync(key vectorIconKey) {
	if key.kind != vectorKeySVGBytes && key.kind != vectorKeyPath {
		return
	}
	l.syncRefs[key]++
	if elem := l.syncIdleIdx[key]; elem != nil {
		l.syncIdle.Remove(elem)
		delete(l.syncIdleIdx, key)
	}
}

func (l *vectorIconLoader) releaseSync(key vectorIconKey) {
	if key.kind != vectorKeySVGBytes && key.kind != vectorKeyPath {
		return
	}
	n := l.syncRefs[key]
	if n > 1 {
		l.syncRefs[key] = n - 1
		return
	}
	delete(l.syncRefs, key)
	if l.syncIdleIdx[key] == nil {
		l.syncIdleIdx[key] = l.syncIdle.PushFront(key)
		l.trimIdleSync()
	}
}

func (l *vectorIconLoader) trimIdleSync() {
	for l.idleJobLimit >= 0 && l.syncIdle.Len() > l.idleJobLimit {
		back := l.syncIdle.Back()
		if back == nil {
			return
		}
		key := back.Value.(vectorIconKey)
		l.syncIdle.Remove(back)
		delete(l.syncIdleIdx, key)
		l.releaseHandle(key)
	}
}

func (l *vectorIconLoader) trimIdleJobs() {
	for l.idleJobLimit >= 0 && l.idleJobs.Len() > l.idleJobLimit {
		back := l.idleJobs.Back()
		if back == nil {
			return
		}
		job := back.Value.(*vectorJob)
		l.idleJobs.Remove(back)
		job.idleElem = nil
		delete(l.jobs, job.key)
		l.releaseHandle(job.key)
	}
}

func (l *vectorIconLoader) releaseHandle(key vectorIconKey) {
	if h, ok := l.handles[key]; ok {
		l.evictHandleMasks(h)
		l.evictHandleRGBA(h)
		delete(l.handles, key)
		delete(l.byHandle, h)
		delete(l.handleIDs, h)
		delete(l.syncVectors, h)
		delete(l.syncPaths, h)
	}
}

func (l *vectorIconLoader) advance() {
	for l.activeReads < l.maxReads && l.readQ.Len() > 0 {
		front := l.readQ.Front()
		l.readQ.Remove(front)
		job := front.Value.(*vectorJob)
		job.queue = nil
		l.activeReads++
		go runVectorRead(l.mailbox, job.ctx, job.key, job.id, job.fsys)
	}
}

func (l *vectorIconLoader) receive() {
	completions := l.mailbox.take()
	for _, c := range completions {
		// Each started read delivers exactly once, even after its job was
		// removed or replaced by a new subscription for the same key.
		l.activeReads--
		job := l.jobs[c.key]
		if job == nil || job.id != c.id {
			continue
		}
		job.result = vectorIconSnapshot{vector: c.vector, err: c.err}
		for listener := range job.listeners {
			listener.ready(c.key)
		}
	}
	l.advance()
}

func runVectorRead(box *vectorMailbox, ctx context.Context, key vectorIconKey, id uint64, fallbackFS fs.FS) {
	done := vectorCompletion{key: key, id: id}
	defer func() {
		if r := recover(); r != nil {
			done.err = fmt.Errorf("ui: SVG icon read panic: %v", r)
		}
		if err := ctx.Err(); err != nil {
			done.vector, done.err = nil, err
		}
		box.deliver(done)
	}()

	if err := ctx.Err(); err != nil {
		done.err = err
		return
	}
	var data []byte
	var err error
	switch key.kind {
	case vectorKeySVGFile:
		data, err = readSVGFileBytes(ctx, key.name)
	case vectorKeySVGResource:
		fsys := key.filesystem
		if fsys == nil {
			fsys = fallbackFS
		}
		if fsys == nil {
			err = fmt.Errorf("ui: nil SVG resource filesystem: %w", fs.ErrInvalid)
		} else {
			var f fs.File
			f, err = fsys.Open(key.name)
			if err == nil {
				func() {
					defer f.Close()
					data, err = readBoundedSVG(ctx, f)
				}()
			}
		}
	default:
		err = fmt.Errorf("ui: unsupported vector load kind: %w", fs.ErrInvalid)
	}
	if err != nil {
		done.err = err
		return
	}
	if err := ctx.Err(); err != nil {
		done.err = err
		return
	}
	done.vector, done.err = svg.Parse(data)
}

func (l *vectorIconLoader) resolveDrawSource(handle uint32) (*svg.Vector, *pathVectorEntry) {
	if l == nil || handle == 0 {
		return nil, nil
	}
	if v := l.syncVectors[handle]; v != nil {
		return v, nil
	}
	if p := l.syncPaths[handle]; p != nil {
		return nil, p
	}
	if key, ok := l.byHandle[handle]; ok {
		if job := l.jobs[key]; job != nil {
			return job.result.vector, nil
		}
	}
	return nil, nil
}

func (l *vectorIconLoader) nextMaskKey() uint64 {
	l.maskSeq++
	return iconMaskKeyNamespace ^ (l.maskSeq * 0x9e3779b97f4a7c15)
}

func (l *vectorIconLoader) setMaskBudget(budget int) {
	l.maskBudget = budget
	l.trimMasks()
}

func (l *vectorIconLoader) trimMasks() {
	for l.maskBudget >= 0 && l.maskBytes > l.maskBudget {
		back := l.maskLRU.Back()
		if back == nil {
			return
		}
		e := back.Value.(*iconMaskCacheEntry)
		l.deleteMaskEntry(e)
	}
}

func (l *vectorIconLoader) deleteMaskEntry(e *iconMaskCacheEntry) {
	l.maskLRU.Remove(e.elem)
	delete(l.maskEntries, e.key)
	l.maskBytes -= e.bytes
}

func (l *vectorIconLoader) evictHandleMasks(handle uint32) {
	for k, e := range l.maskEntries {
		if k.handle == handle {
			l.deleteMaskEntry(e)
		}
	}
}

// mix64 applies one full SplitMix64 avalanche round so chained per-field
// mixing cannot suffer linear bit-field cancellations across adjacent fields.
func mix64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

// iconRGBAImageKey derives a deterministic scene.Image key from the immutable
// raster inputs so incremental and reference rebuilds emit identical keys even
// when an oversized entry bypasses the CPU LRU cache.
func iconRGBAImageKey(loaderID, handleID uint64, w, h int, mirrored bool, colorKey uint32) uint64 {
	x := mix64(loaderID)
	x = mix64(x ^ handleID)
	x = mix64(x ^ uint64(w))
	x = mix64(x ^ uint64(h))
	x = mix64(x ^ uint64(colorKey))
	if mirrored {
		x = mix64(x ^ 1)
	} else {
		x = mix64(x)
	}
	return iconRGBAKeyNamespace | (x & ((uint64(1) << 48) - 1))
}

func packSceneColor8(c scene.Color) uint32 {
	toByte := func(v float32) uint32 {
		if !(v > 0) {
			return 0
		}
		if v >= 1 {
			return 255
		}
		return uint32(float64(v)*255 + 0.5)
	}
	return toByte(c.R)<<24 | toByte(c.G)<<16 | toByte(c.B)<<8 | toByte(c.A)
}

func (l *vectorIconLoader) setRGBABudget(budget int) {
	l.rgbaBudget = budget
	l.trimRGBA()
}

func (l *vectorIconLoader) trimRGBA() {
	for l.rgbaBudget >= 0 && l.rgbaBytes > l.rgbaBudget {
		back := l.rgbaLRU.Back()
		if back == nil {
			return
		}
		e := back.Value.(*iconRGBACacheEntry)
		l.deleteRGBAEntry(e)
	}
}

func (l *vectorIconLoader) deleteRGBAEntry(e *iconRGBACacheEntry) {
	l.rgbaLRU.Remove(e.elem)
	delete(l.rgbaEntries, e.key)
	l.rgbaBytes -= e.bytes
}

func (l *vectorIconLoader) evictHandleRGBA(handle uint32) {
	for k, e := range l.rgbaEntries {
		if k.handle == handle {
			l.deleteRGBAEntry(e)
		}
	}
}

func (l *vectorIconLoader) emitOriginal(sc *scene.Scene, handle uint32, origin scene.Point, physW, physH int, mirrored bool, cull scene.Rect, currentColor scene.Color, opacity float32) {
	if l == nil || !(opacity > 0) || physW <= 0 || physH <= 0 || physW > paint.MaxSize || physH > paint.MaxSize {
		return
	}
	svgVec, pathEntry := l.resolveDrawSource(handle)
	if svgVec == nil {
		if pathEntry != nil {
			// PathIcon has no embedded colors; tint its template mask with TextColor.
			col := currentColor
			col.A *= opacity
			l.emitMasks(sc, handle, origin, physW, physH, mirrored, cull, col)
		}
		return
	}

	var colorKey uint32
	if svgVec.UsesCurrentColor {
		colorKey = packSceneColor8(currentColor)
	}

	bounds := scene.Rect{X: origin.X, Y: origin.Y, W: float32(physW), H: float32(physH)}
	vis := bounds.Intersect(cull)
	if vis.Empty() {
		return
	}

	if physW <= maxIconRasterCacheSide && physH <= maxIconRasterCacheSide {
		rkey := iconRGBAKey{
			handle:   handle,
			physW:    uint16(physW),
			physH:    uint16(physH),
			mirrored: mirrored,
			color:    colorKey,
		}
		entry := l.rgbaEntries[rkey]
		if entry != nil {
			l.rgbaCacheHits++
			l.rgbaLRU.MoveToFront(entry.elem)
		} else {
			l.rgbaRasterCount++
			img := svgVec.RasterizeRGBA(physW, physH, mirrored, currentColor)
			if img != nil && isBlankAlpha(img.Pix) {
				img = nil
			}
			byteCost := iconRGBAHeader
			var imgKey uint64
			if img != nil {
				byteCost += len(img.Pix)
				imgKey = iconRGBAImageKey(l.id, l.handleIDs[handle], physW, physH, mirrored, colorKey)
			}
			entry = &iconRGBACacheEntry{
				key:    rkey,
				imgKey: imgKey,
				img:    img,
				bytes:  byteCost,
			}
			if l.rgbaBudget > 0 && entry.bytes <= l.rgbaBudget {
				entry.elem = l.rgbaLRU.PushFront(entry)
				l.rgbaEntries[rkey] = entry
				l.rgbaBytes += entry.bytes
				l.trimRGBA()
			}
		}
		if entry.img != nil {
			// Leave Radii zero; original-mode icons are unrounded.
			sc.AddImage(scene.Image{
				Bounds:  bounds,
				Src:     entry.img,
				Key:     entry.imgKey,
				Opacity: opacity,
			})
		}
		return
	}

	// Slow path for original-mode vectors larger than maxIconRasterCacheSide (512 px):
	// bypass the 16 MiB RGBA cache and rasterize only the visible clipped region.
	l.rgbaSlowPathCount++
	l.rgbaRasterCount++
	l.emitSlowPathRGBA(sc, svgVec, handle, origin, physW, physH, mirrored, colorKey, currentColor, vis, opacity)
}

func (l *vectorIconLoader) emitSlowPathRGBA(
	sc *scene.Scene,
	svgVec *svg.Vector,
	handle uint32,
	origin scene.Point,
	physW, physH int,
	mirrored bool,
	colorKey uint32,
	currentColor scene.Color,
	vis scene.Rect,
	opacity float32,
) {
	x0 := max(0, int(math.Floor(float64(vis.X-origin.X))))
	y0 := max(0, int(math.Floor(float64(vis.Y-origin.Y))))
	x1 := min(physW, int(math.Ceil(float64(vis.X+vis.W-origin.X))))
	y1 := min(physH, int(math.Ceil(float64(vis.Y+vis.H-origin.Y))))
	if x1 <= x0 || y1 <= y0 {
		return
	}
	sub := image.Rect(x0, y0, x1, y1)
	img := svgVec.RasterizeRGBARegion(physW, physH, mirrored, currentColor, sub)
	if img == nil || isBlankAlpha(img.Pix) {
		return
	}
	key := transientRGBAKey(l.id, l.handleIDs[handle], physW, physH, mirrored, colorKey, sub)
	// Leave Radii zero; original-mode icons are unrounded.
	sc.AddImage(scene.Image{
		Bounds: scene.Rect{
			X: origin.X + float32(sub.Min.X),
			Y: origin.Y + float32(sub.Min.Y),
			W: float32(sub.Dx()),
			H: float32(sub.Dy()),
		},
		Src:     img,
		Key:     key,
		Opacity: opacity,
	})
}

func transientRGBAKey(loaderID, handleID uint64, w, h int, mirrored bool, colorKey uint32, sub image.Rectangle) uint64 {
	x := mix64(loaderID)
	x = mix64(x ^ handleID)
	x = mix64(x ^ uint64(w))
	x = mix64(x ^ uint64(h))
	x = mix64(x ^ uint64(colorKey))
	if mirrored {
		x = mix64(x ^ 1)
	} else {
		x = mix64(x)
	}
	x = mix64(x ^ uint64(sub.Min.X))
	x = mix64(x ^ uint64(sub.Min.Y))
	x = mix64(x ^ uint64(sub.Max.X))
	x = mix64(x ^ uint64(sub.Max.Y))
	return iconRGBASlowKeyNamespace | (x & ((uint64(1) << 48) - 1))
}

func (l *vectorIconLoader) emitMasks(sc *scene.Scene, handle uint32, origin scene.Point, physW, physH int, mirrored bool, cull scene.Rect, col scene.Color) {
	if l == nil || !(col.A > 0) || physW <= 0 || physH <= 0 || physW > paint.MaxSize || physH > paint.MaxSize {
		return
	}
	svgVec, pathEntry := l.resolveDrawSource(handle)
	if svgVec == nil && pathEntry == nil {
		return
	}

	if physW <= maxIconRasterCacheSide && physH <= maxIconRasterCacheSide {
		rkey := iconRasterKey{
			handle:   handle,
			physW:    uint16(physW),
			physH:    uint16(physH),
			mirrored: mirrored,
		}
		entry := l.maskEntries[rkey]
		if entry != nil {
			l.cacheHits++
			l.maskLRU.MoveToFront(entry.elem)
		} else {
			l.rasterCount++
			full := rasterizeVectorTemplate(svgVec, pathEntry, physW, physH, mirrored, image.Rect(0, 0, physW, physH))
			tiles, byteCost := splitAlphaToTiles(full, physW, physH, l.nextMaskKey)
			entry = &iconMaskCacheEntry{
				key:   rkey,
				tiles: tiles,
				bytes: byteCost,
			}
			if l.maskBudget > 0 {
				entry.elem = l.maskLRU.PushFront(entry)
				l.maskEntries[rkey] = entry
				l.maskBytes += entry.bytes
				l.trimMasks()
			}
		}
		for _, tl := range entry.tiles {
			tw, th := tl.mask.Rect.Dx(), tl.mask.Rect.Dy()
			mx, my := origin.X+float32(tl.offsetX), origin.Y+float32(tl.offsetY)
			if !(scene.Rect{X: mx, Y: my, W: float32(tw), H: float32(th)}).Intersect(cull).Empty() {
				sc.AddMask(scene.Mask{X: mx, Y: my, Src: tl.mask, Key: tl.key, Color: col})
			}
		}
		return
	}

	// Slow path for vectors larger than maxIconRasterCacheSide (512 px):
	// bypass the 16 MiB mask cache and stream only visible 64×64 tiles.
	l.slowPathCount++
	l.rasterCount++
	emitSlowPathTiles(sc, l, svgVec, pathEntry, handle, origin, physW, physH, mirrored, cull, col)
}

func emitSlowPathTiles(
	sc *scene.Scene,
	l *vectorIconLoader,
	svgVec *svg.Vector,
	pathEntry *pathVectorEntry,
	handle uint32,
	origin scene.Point,
	physW, physH int,
	mirrored bool,
	cull scene.Rect,
	col scene.Color,
) {
	vis := scene.Rect{X: origin.X, Y: origin.Y, W: float32(physW), H: float32(physH)}.Intersect(cull)
	if vis.Empty() {
		return
	}
	x0 := max(0, int(vis.X-origin.X))
	y0 := max(0, int(vis.Y-origin.Y))
	x1 := min(physW, int(vis.X+vis.W-origin.X+1))
	y1 := min(physH, int(vis.Y+vis.H-origin.Y+1))
	if x1 <= x0 || y1 <= y0 {
		return
	}
	cols := (physW + scene.MaskSize - 1) / scene.MaskSize
	for ty := (y0 / scene.MaskSize) * scene.MaskSize; ty < y1; ty += scene.MaskSize {
		th := min(scene.MaskSize, physH-ty)
		for tx := (x0 / scene.MaskSize) * scene.MaskSize; tx < x1; tx += scene.MaskSize {
			tw := min(scene.MaskSize, physW-tx)
			sub := image.Rect(tx, ty, tx+tw, ty+th)
			m := rasterizeVectorTemplate(svgVec, pathEntry, physW, physH, mirrored, sub)
			if m == nil || isBlankAlpha(m.Pix) {
				continue
			}
			tileIdx := (ty/scene.MaskSize)*cols + (tx / scene.MaskSize)
			sc.AddMask(scene.Mask{
				X:     origin.X + float32(tx),
				Y:     origin.Y + float32(ty),
				Src:   m,
				Key:   transientMaskKey(handle, physW, physH, mirrored, tileIdx),
				Color: col,
			})
		}
	}
}

func transientMaskKey(handle uint32, w, h int, mirrored bool, tileIdx int) uint64 {
	x := mix64(uint64(handle))
	x = mix64(x ^ uint64(w))
	x = mix64(x ^ uint64(h))
	x = mix64(x ^ uint64(tileIdx))
	if mirrored {
		x = mix64(x ^ 1)
	} else {
		x = mix64(x)
	}
	return iconSlowKeyNamespace | (x & ((uint64(1) << 48) - 1))
}

func rasterizeVectorTemplate(svgVec *svg.Vector, pathEntry *pathVectorEntry, physW, physH int, mirrored bool, region image.Rectangle) *image.Alpha {
	if svgVec != nil {
		return svgVec.RasterizeTemplateRegion(physW, physH, mirrored, region)
	}
	if pathEntry != nil {
		return rasterizePathTemplateRegion(pathEntry, physW, physH, mirrored, region)
	}
	return nil
}

func rasterizePathTemplateRegion(entry *pathVectorEntry, physW, physH int, mirrored bool, region image.Rectangle) *image.Alpha {
	if entry == nil || entry.input == nil || physW <= 0 || physH <= 0 || physW > paint.MaxSize || physH > paint.MaxSize {
		return nil
	}
	region = region.Intersect(image.Rect(0, 0, physW, physH))
	if region.Empty() || region.Dx() > paint.MaxSize || region.Dy() > paint.MaxSize {
		return nil
	}
	vbW, vbH := float64(entry.viewBoxWidth), float64(entry.viewBoxHeight)
	if !(vbW > 0 && vbH > 0) {
		return nil
	}
	scale := min(float64(physW)/vbW, float64(physH)/vbH)
	dx := (float64(physW) - vbW*scale) * 0.5
	dy := (float64(physH) - vbH*scale) * 0.5
	cs, ok := paint.Flatten(&entry.input.path, paint.Transform{Scale: scale, DX: dx, DY: dy}, flattenTolerance)
	if !ok || len(cs) == 0 {
		return image.NewAlpha(image.Rect(0, 0, region.Dx(), region.Dy()))
	}
	if mirrored {
		for ci := range cs {
			for pi := range cs[ci].Pts {
				cs[ci].Pts[pi].X = float64(physW) - cs[ci].Pts[pi].X
			}
		}
	}
	var sh *paint.Shape
	if entry.hasStroke {
		st := entry.input.stroke
		st.Width *= scale
		if len(st.Dash) > 0 {
			scaled := make([]float64, len(st.Dash))
			for i, d := range st.Dash {
				scaled[i] = d * scale
			}
			st.Dash = scaled
		}
		sh = paint.Stroke(cs, st, flattenTolerance)
	} else {
		sh = paint.FillShape(cs)
	}
	return paint.Coverage(sh, region)
}

func splitAlphaToTiles(full *image.Alpha, physW, physH int, allocKey func() uint64) ([]iconMaskTile, int) {
	if full == nil || physW <= 0 || physH <= 0 {
		return nil, iconMaskAlphaHeader
	}
	if physW <= scene.MaskSize && physH <= scene.MaskSize {
		if isBlankAlpha(full.Pix) {
			return nil, iconMaskAlphaHeader
		}
		return []iconMaskTile{{
			offsetX: 0,
			offsetY: 0,
			key:     allocKey(),
			mask:    full,
		}}, len(full.Pix) + iconMaskAlphaHeader
	}

	var tiles []iconMaskTile
	totalBytes := iconMaskAlphaHeader
	for y0 := 0; y0 < physH; y0 += scene.MaskSize {
		th := min(scene.MaskSize, physH-y0)
		for x0 := 0; x0 < physW; x0 += scene.MaskSize {
			tw := min(scene.MaskSize, physW-x0)
			if alphaSubrectBlank(full, x0, y0, tw, th) {
				continue
			}
			pix := make([]byte, tw*th)
			for row := range th {
				src := full.Pix[(y0+row)*full.Stride+x0 : (y0+row)*full.Stride+x0+tw]
				copy(pix[row*tw:row*tw+tw], src)
			}
			tiles = append(tiles, iconMaskTile{
				offsetX: int16(x0),
				offsetY: int16(y0),
				key:     allocKey(),
				mask:    &image.Alpha{Pix: pix, Stride: tw, Rect: image.Rect(0, 0, tw, th)},
			})
			totalBytes += len(pix) + iconMaskAlphaHeader
		}
	}
	return tiles, totalBytes
}

func alphaSubrectBlank(img *image.Alpha, x0, y0, w, h int) bool {
	for row := range h {
		line := img.Pix[(y0+row)*img.Stride+x0 : (y0+row)*img.Stride+x0+w]
		if !isBlankAlpha(line) {
			return false
		}
	}
	return true
}

func isBlankAlpha(pix []byte) bool {
	for len(pix) >= 8 {
		if binary.LittleEndian.Uint64(pix) != 0 {
			return false
		}
		pix = pix[8:]
	}
	return !slices.ContainsFunc(pix, func(v byte) bool { return v != 0 })
}

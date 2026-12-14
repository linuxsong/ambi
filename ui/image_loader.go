package ui

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	imageReadQuota       = 2
	imageCustomReadQuota = 4
	imageDecodeMax       = 2
	imageIdleCacheSize   = 64 << 20
)

// imageDecodeLimit leaves one Go execution slot for UI work when possible.
// With GOMAXPROCS=1, UI work shares the only slot and relies on Go's
// asynchronous preemption (roughly 10 ms). On small machines this favors
// input responsiveness over cold-list and multi-image decode throughput.
func imageDecodeLimit() int {
	return max(1, min(imageDecodeMax, runtime.GOMAXPROCS(0)-1))
}

// imagePathBases captures the only environment used to normalize file keys.
type imagePathBases struct {
	directory string
	drives    map[string]string
}

func startupImagePaths() imagePathBases {
	directory, _ := os.Getwd()
	bases := imagePathBases{directory: directory}
	if runtime.GOOS == "windows" {
		// A drive-relative path uses that drive's current directory.
		bases.drives = make(map[string]string, 26)
		for drive := 'A'; drive <= 'Z'; drive++ {
			volume := string(drive) + ":"
			if path, err := filepath.Abs(volume + "."); err == nil {
				bases.drives[volume] = path
			}
		}
	}
	return bases
}

func (bases imagePathBases) resolve(path string) (string, bool) {
	if filepath.IsAbs(path) {
		return filepath.Clean(path), true
	}
	directory := bases.directory
	if runtime.GOOS == "windows" {
		if volume := filepath.VolumeName(path); volume != "" {
			directory = bases.drives[strings.ToUpper(volume)]
			path = path[len(volume):]
		} else if os.IsPathSeparator(path[0]) && directory != "" {
			return filepath.Clean(filepath.VolumeName(directory) + path), true
		}
	}
	if directory == "" {
		return "", false
	}
	return filepath.Join(directory, path), true
}

type imageSnapshot struct {
	data *ImageData
	err  error
}

func (s imageSnapshot) ready() bool { return s.data != nil || s.err != nil }

type imageReadClass uint8

const (
	imageReadLocal imageReadClass = iota + 1
	imageReadNetwork
	imageReadCustom
)

type imageReadLane struct {
	max     int
	perHost int
	active  int
	byHost  map[string]int
	queue   list.List // *imageJob
}

func (l *imageReadLane) enqueue(job *imageJob) *list.Element {
	return l.queue.PushBack(job)
}

func (l *imageReadLane) remove(elem *list.Element) {
	if elem != nil {
		l.queue.Remove(elem)
	}
}

func (l *imageReadLane) popReady() *imageJob {
	if l.active >= l.max {
		return nil
	}
	if l.perHost <= 0 {
		front := l.queue.Front()
		if front == nil {
			return nil
		}
		return l.queue.Remove(front).(*imageJob)
	}
	for elem := l.queue.Front(); elem != nil; elem = elem.Next() {
		job := elem.Value.(*imageJob)
		if job.host == "" || l.byHost[job.host] < l.perHost {
			l.queue.Remove(elem)
			return job
		}
	}
	return nil
}

func (l *imageReadLane) acquire(job *imageJob) {
	l.active++
	if l.perHost > 0 && job.host != "" {
		if l.byHost == nil {
			l.byHost = make(map[string]int)
		}
		l.byHost[job.host]++
	}
}

func (l *imageReadLane) release(job *imageJob) {
	l.active--
	if l.perHost > 0 && job.host != "" {
		if count := l.byHost[job.host] - 1; count <= 0 {
			delete(l.byHost, job.host)
		} else {
			l.byHost[job.host] = count
		}
	}
}

type imageEncodedKey struct {
	url     string
	version string
}

type imageEncodedEntry struct {
	key       imageEncodedKey
	bytes     []byte
	expiresAt time.Time
	elem      *list.Element
}

type imageEncodedCache struct {
	budget  int
	bytes   int
	entries map[imageEncodedKey]*imageEncodedEntry
	lru     list.List
}

func (c *imageEncodedCache) setBudget(budget int) {
	c.budget = max(0, budget)
	c.trim()
}

func (c *imageEncodedCache) clear() {
	c.entries = nil
	c.lru.Init()
	c.bytes = 0
}

func (c *imageEncodedCache) get(key imageEncodedKey, now time.Time) ([]byte, bool) {
	if c.budget <= 0 || c.entries == nil {
		return nil, false
	}
	entry := c.entries[key]
	if entry == nil {
		return nil, false
	}
	if !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
		c.delete(entry)
		return nil, false
	}
	c.lru.MoveToFront(entry.elem)
	return entry.bytes, true
}

func (c *imageEncodedCache) put(key imageEncodedKey, data []byte, expiresAt time.Time) {
	if c.budget <= 0 || len(data) == 0 || len(data) > c.budget {
		return
	}
	if c.entries == nil {
		c.entries = make(map[imageEncodedKey]*imageEncodedEntry)
	}
	if entry := c.entries[key]; entry != nil {
		c.bytes -= len(entry.bytes)
		entry.bytes = data
		entry.expiresAt = expiresAt
		c.bytes += len(data)
		c.lru.MoveToFront(entry.elem)
	} else {
		entry = &imageEncodedEntry{key: key, bytes: data, expiresAt: expiresAt}
		entry.elem = c.lru.PushFront(entry)
		c.entries[key] = entry
		c.bytes += len(data)
	}
	c.trim()
}

func (c *imageEncodedCache) delete(entry *imageEncodedEntry) {
	c.lru.Remove(entry.elem)
	delete(c.entries, entry.key)
	c.bytes -= len(entry.bytes)
}

func (c *imageEncodedCache) trim() {
	for c.bytes > c.budget {
		back := c.lru.Back()
		if back == nil {
			break
		}
		c.delete(back.Value.(*imageEncodedEntry))
	}
}

type imageReadResult struct {
	bytes      []byte
	noStore    bool
	skipEncLRU bool
	hasMaxAge  bool
	maxAge     time.Duration
}

// Only the UI thread reads or writes loader state. Workers report independent
// values through the mailbox and do not retain jobs, subscribers or frames.
type imageLoader struct {
	mailbox    *imageMailbox
	nextID     uint64
	jobs       map[imageRequestKey]*imageJob
	local      imageReadLane
	network    imageReadLane
	custom     imageReadLane
	decodes    int
	decodeQ    list.List // *imageDecodeItem
	idle       list.List // *imageJob or *svgScaleVariant, least recently used at the back
	bytes      int
	idleBudget int // 0 uses imageIdleCacheSize
	encoded    imageEncodedCache
	http       imageHTTPSettings
	now        func() time.Time

	read         func(context.Context, ImageSource) ([]byte, error)
	decode       func(context.Context, []byte, bool, float32) (*image.RGBA, error)
	recordDecode func(imageCompletion, bool)
}

func (l *imageLoader) maxIdleBytes() int {
	if l.idleBudget > 0 {
		return l.idleBudget
	}
	return imageIdleCacheSize
}

type imageSubscriber struct {
	ready func(imageRequestKey)
}

type imageDecodeItem struct {
	job       *imageJob
	scale     float32
	variantID uint64
	extra     bool
}

type svgScaleVariant struct {
	job      *imageJob
	id       uint64
	scale    float32
	ctx      context.Context
	cancel   context.CancelFunc
	queue    *list.Element
	idleElem *list.Element
	idleSize int
	result   imageSnapshot
	done     bool
}

type imageJob struct {
	key            imageRequestKey
	id             uint64
	ctx            context.Context
	cancel         context.CancelFunc
	listeners      map[*imageSubscriber]int
	scaleRefs      map[float32]int
	input          *imageSourceInput
	encoded        []byte
	pendingEncoded []byte
	phase          imageJobPhase
	queue          *list.Element // queued read, queued decode, or idle LRU entry
	readClass      imageReadClass
	host           string
	holdsLane      imageReadClass
	noStore        bool
	skipEncLRU     bool
	hasMaxAge      bool
	maxAge         time.Duration
	fetchedAt      time.Time
	result         imageSnapshot
	scale          float32
	isSVG          bool
	svgEncoded     []byte
	variants       map[float32]*svgScaleVariant
	idleSize       int
}

func normalizeImageScale(scale float32) float32 {
	if !(scale > 0) || math.IsInf(float64(scale), 0) {
		return 1
	}
	return scale
}

func (j *imageJob) baseIdleBytes() int {
	total := 0
	if j.result.data != nil && j.result.data.rgba != nil {
		total += len(j.result.data.rgba.Pix)
	}
	if j.isSVG {
		total += len(j.svgEncoded)
	}
	return total
}

func (j *imageJob) addScaleRef(scale float32) {
	if j.scaleRefs == nil {
		j.scaleRefs = make(map[float32]int, 1)
	}
	j.scaleRefs[scale]++
}

func (j *imageJob) removeScaleRef(scale float32) bool {
	if j.scaleRefs == nil {
		return false
	}
	n := j.scaleRefs[scale]
	if n <= 1 {
		delete(j.scaleRefs, scale)
		return n == 1
	}
	j.scaleRefs[scale] = n - 1
	return false
}

type imageJobPhase uint8

const (
	imageQueuedRead imageJobPhase = iota
	imageReading
	imageQueuedDecode
	imageDecoding
	imageComplete
)

type imageCompletion struct {
	key        imageRequestKey
	id         uint64
	variantID  uint64
	decode     bool
	extra      bool
	scale      float32
	bytes      []byte
	noStore    bool
	skipEncLRU bool
	hasMaxAge  bool
	maxAge     time.Duration
	pixels     *image.RGBA
	err        error
	duration   time.Duration
}

// A queued UI notification holds only the mailbox, never a result. Closing
// the mailbox releases all results even if that notification cannot run.
type imageMailbox struct {
	mu      sync.Mutex
	wake    func()
	results []imageCompletion
}

func (box *imageMailbox) deliver(result imageCompletion) {
	box.mu.Lock()
	wake := box.wake
	first := len(box.results) == 0
	if wake != nil {
		box.results = append(box.results, result)
	}
	box.mu.Unlock()
	if first && wake != nil {
		wake()
	}
}

func (box *imageMailbox) take() []imageCompletion {
	box.mu.Lock()
	results := box.results
	box.results = nil
	box.mu.Unlock()
	return results
}

func (box *imageMailbox) close() {
	box.mu.Lock()
	box.wake, box.results = nil, nil
	box.mu.Unlock()
}

func (a *App) imageLoader() *imageLoader {
	if a.images == nil {
		loader := &imageLoader{
			mailbox: &imageMailbox{},
			jobs:    make(map[imageRequestKey]*imageJob),
			local:   imageReadLane{max: imageReadQuota},
			network: imageReadLane{max: defaultImageHTTPMaxConcurrent, perHost: defaultImageHTTPMaxPerHost},
			custom:  imageReadLane{max: imageCustomReadQuota},
			now:     a.now,
			decode:  decodeSourceImage,
		}
		loader.setHTTPOptions(a.imageHTTP)
		if frameMetricsEnabled {
			loader.recordDecode = a.profileImageDecode
		}
		loader.mailbox.wake = func() { a.post(a.receiveImages) }
		a.images = loader
	}
	return a.images
}

func (l *imageLoader) currentTime() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

func (l *imageLoader) setHTTPOptions(options ImageHTTPOptions) {
	norm := l.http.configure(options)
	l.network.max = norm.maxConcurrent
	l.network.perHost = norm.maxPerHost
	l.encoded.setBudget(norm.encodedCacheBytes)
	l.advance()
}

func (l *imageLoader) lane(class imageReadClass) *imageReadLane {
	switch class {
	case imageReadNetwork:
		return &l.network
	case imageReadCustom:
		return &l.custom
	default:
		return &l.local
	}
}

func (a *App) receiveImages() {
	if loader := a.images; loader != nil {
		loader.receive()
	}
}

func (a *App) stopImages() {
	if loader := a.images; loader != nil {
		loader.mailbox.close()
		for _, job := range loader.jobs {
			job.cancel()
			for _, v := range job.variants {
				if v.cancel != nil {
					v.cancel()
				}
			}
		}
		loader.encoded.clear()
		loader.http.closeIdleOwned()
		// Only the mailbox can outlive the UI state.
		a.images = nil
	}
	a.eachRuntime(func(w *windowRuntime) {
		w.dropSourceImages()
	})
}

// snapshot is read-only, including for reference builds.
func (l *imageLoader) snapshot(key imageRequestKey) imageSnapshot {
	return l.snapshotFor(key, 0)
}

func (l *imageLoader) snapshotFor(key imageRequestKey, scale float32) imageSnapshot {
	if l != nil {
		if job := l.jobs[key]; job != nil {
			if !job.isSVG {
				return job.result
			}
			s := normalizeImageScale(scale)
			if s == job.scale {
				return job.result
			}
			if v := job.variants[s]; v != nil && v.done {
				return v.result
			}
		}
	}
	return imageSnapshot{}
}

func (l *imageLoader) subscribe(source ImageSource, listener *imageSubscriber) {
	key := source.key
	scale := normalizeImageScale(source.scale)
	job := l.jobs[key]
	if job == nil {
		l.nextID++
		ctx, cancel := context.WithCancel(context.Background())
		job = &imageJob{
			key:       key,
			id:        l.nextID,
			ctx:       ctx,
			cancel:    cancel,
			input:     source.input,
			listeners: make(map[*imageSubscriber]int),
			scaleRefs: map[float32]int{scale: 1},
			scale:     scale,
		}
		l.jobs[key] = job
		switch key.kind {
		case imageSourceBytes:
			job.encoded, job.input = source.input.data, nil
			if looksLikeSVG(job.encoded) {
				job.isSVG = true
				job.svgEncoded = job.encoded
			}
			job.phase, job.queue = imageQueuedDecode, l.decodeQ.PushBack(&imageDecodeItem{job: job, scale: job.scale})
		case imageSourceURL:
			if cached, ok := l.encoded.get(imageEncodedKey{url: key.name, version: key.version}, l.currentTime()); ok {
				job.encoded = cached
				if looksLikeSVG(job.encoded) {
					job.isSVG = true
					job.svgEncoded = job.encoded
				}
				job.skipEncLRU = true
				job.phase, job.queue = imageQueuedDecode, l.decodeQ.PushBack(&imageDecodeItem{job: job, scale: job.scale})
			} else {
				job.readClass = imageReadNetwork
				job.host = imageURLOrigin(key.name)
				job.queue = l.network.enqueue(job)
			}
		case imageSourceFetch:
			job.readClass = imageReadCustom
			job.queue = l.custom.enqueue(job)
		default:
			job.readClass = imageReadLocal
			job.queue = l.local.enqueue(job)
		}
	} else {
		if job.phase == imageComplete && job.queue != nil {
			l.removeIdle(job)
		}
		job.addScaleRef(scale)
		l.ensureSVGScaleJob(job, scale)
	}
	job.listeners[listener]++
	if job.isSVG && job.phase == imageComplete && job.scaleRefs[job.scale] == 0 {
		l.promoteActiveSVGPrimary(job)
	}
}

func (l *imageLoader) isSVGJob(key imageRequestKey) bool {
	if l == nil {
		return false
	}
	if job := l.jobs[key]; job != nil {
		return job.isSVG
	}
	return false
}

func (l *imageLoader) ensureSVGScaleJob(job *imageJob, scale float32) {
	if scale == job.scale || !job.isSVG || len(job.svgEncoded) == 0 {
		return
	}
	if job.variants == nil {
		job.variants = make(map[float32]*svgScaleVariant)
	}
	if existing := job.variants[scale]; existing != nil {
		l.removeIdleVariant(existing)
		return
	}
	l.nextID++
	ctx, cancel := context.WithCancel(context.Background())
	v := &svgScaleVariant{
		job:    job,
		id:     l.nextID,
		scale:  scale,
		ctx:    ctx,
		cancel: cancel,
	}
	v.queue = l.decodeQ.PushBack(&imageDecodeItem{job: job, scale: scale, variantID: v.id, extra: true})
	job.variants[scale] = v
}

func (l *imageLoader) removeIdleVariant(v *svgScaleVariant) {
	if v != nil && v.idleElem != nil {
		l.idle.Remove(v.idleElem)
		v.idleElem = nil
		l.bytes -= v.idleSize
		v.idleSize = 0
	}
}

func (l *imageLoader) enqueueIdleVariant(v *svgScaleVariant) {
	if v == nil || v.job == nil {
		return
	}
	if v.idleElem != nil {
		l.idle.MoveToFront(v.idleElem)
		return
	}
	if v.job.noStore || v.result.data == nil || v.result.data.rgba == nil {
		delete(v.job.variants, v.scale)
		return
	}
	size := len(v.result.data.rgba.Pix)
	if size > l.maxIdleBytes() {
		// An oversized variant must not evict cacheable neighbors before it is discarded.
		delete(v.job.variants, v.scale)
		return
	}
	v.idleSize = size
	v.idleElem = l.idle.PushFront(v)
	l.bytes += size
}

func (l *imageLoader) cancelAndDeleteVariant(job *imageJob, scale float32, v *svgScaleVariant) {
	if v == nil {
		return
	}
	l.removeIdleVariant(v)
	if v.queue != nil {
		l.decodeQ.Remove(v.queue)
		v.queue = nil
	}
	if v.cancel != nil {
		v.cancel()
	}
	delete(job.variants, scale)
}

func (l *imageLoader) cancelPendingVariants(job *imageJob) {
	for s, v := range job.variants {
		if !v.done {
			l.cancelAndDeleteVariant(job, s, v)
		}
	}
}

func (l *imageLoader) promoteActiveSVGPrimary(job *imageJob) {
	if !job.isSVG || job.phase != imageComplete || job.scaleRefs[job.scale] > 0 || len(job.listeners) == 0 || len(job.variants) == 0 {
		return
	}
	var bestScale float32
	var best *svgScaleVariant
	for s, v := range job.variants {
		if job.scaleRefs[s] > 0 && v.done && v.result.data != nil && (best == nil || s < bestScale) {
			bestScale = s
			best = v
		}
	}
	if best == nil {
		return
	}
	l.removeIdleVariant(best)
	oldScale := job.scale
	oldResult := job.result
	delete(job.variants, bestScale)
	job.scale = bestScale
	job.result = best.result

	if !job.noStore && oldResult.data != nil && oldResult.data.rgba != nil {
		l.nextID++
		demoted := &svgScaleVariant{
			job:    job,
			id:     l.nextID,
			scale:  oldScale,
			result: oldResult,
			done:   true,
		}
		job.variants[oldScale] = demoted
		l.enqueueIdleVariant(demoted)
	}
}

func (l *imageLoader) releaseInactiveScale(job *imageJob, scale float32) {
	if !job.isSVG {
		return
	}
	if scale == job.scale {
		l.promoteActiveSVGPrimary(job)
		return
	}
	v := job.variants[scale]
	if v == nil {
		return
	}
	if !v.done {
		l.cancelAndDeleteVariant(job, scale, v)
		return
	}
	l.enqueueIdleVariant(v)
}

func (l *imageLoader) destroyJob(job *imageJob) {
	if job.cancel != nil {
		job.cancel()
	}
	for s, v := range job.variants {
		l.cancelAndDeleteVariant(job, s, v)
	}
	delete(l.jobs, job.key)
	switch job.phase {
	case imageQueuedRead:
		l.lane(job.readClass).remove(job.queue)
	case imageQueuedDecode:
		l.decodeQ.Remove(job.queue)
		if job.holdsLane != 0 {
			l.lane(job.holdsLane).release(job)
			job.holdsLane = 0
		}
	}
	job.queue = nil
}

func (l *imageLoader) unsubscribe(key imageRequestKey, listener *imageSubscriber) {
	l.unsubscribeScale(key, 0, listener)
}

func (l *imageLoader) unsubscribeScale(key imageRequestKey, scale float32, listener *imageSubscriber) {
	job := l.jobs[key]
	if job == nil {
		return
	}
	if scale > 0 {
		scale = normalizeImageScale(scale)
	} else if job.scaleRefs[job.scale] > 0 {
		scale = job.scale
	}
	if job.listeners[listener] > 1 {
		job.listeners[listener]--
	} else {
		delete(job.listeners, listener)
	}
	if len(job.listeners) != 0 {
		if scale > 0 && job.removeScaleRef(scale) {
			l.releaseInactiveScale(job, scale)
		}
		return
	}

	job.scaleRefs = nil
	l.cancelPendingVariants(job)
	if job.phase == imageComplete && job.result.data != nil && !job.noStore {
		size := job.baseIdleBytes()
		// An image that cannot stay in the LRU must not evict its
		// neighbors before it is discarded.
		if size <= l.maxIdleBytes() {
			// Put newly-unsubscribed completed variants into the shared LRU
			// before the job itself so older secondary scales evict ahead of
			// the primary job.
			var newlyIdle []*svgScaleVariant
			for _, v := range job.variants {
				if v.done && v.idleElem == nil {
					newlyIdle = append(newlyIdle, v)
				}
			}
			slices.SortFunc(newlyIdle, func(a, b *svgScaleVariant) int {
				switch {
				case a.scale < b.scale:
					return -1
				case a.scale > b.scale:
					return 1
				default:
					return 0
				}
			})
			for _, v := range newlyIdle {
				l.enqueueIdleVariant(v)
			}
			job.idleSize = size
			job.queue = l.idle.PushFront(job)
			l.bytes += size
			return
		}
	}
	l.destroyJob(job)
}

func (l *imageLoader) removeIdle(job *imageJob) {
	l.idle.Remove(job.queue)
	job.queue = nil
	if job.idleSize > 0 {
		l.bytes -= job.idleSize
		job.idleSize = 0
	} else if job.result.data != nil && job.result.data.rgba != nil {
		l.bytes -= len(job.result.data.rgba.Pix)
	}
}

func (l *imageLoader) trimIdle() {
	limit := l.maxIdleBytes()
	for l.bytes > limit {
		back := l.idle.Back()
		if back == nil {
			break
		}
		switch entry := back.Value.(type) {
		case *svgScaleVariant:
			l.removeIdleVariant(entry)
			if entry.job != nil {
				delete(entry.job.variants, entry.scale)
			}
		case *imageJob:
			l.removeIdle(entry)
			for s, v := range entry.variants {
				l.cancelAndDeleteVariant(entry, s, v)
			}
			delete(l.jobs, entry.key)
		}
	}
}

// advance is called after reconciliation and after consuming completed work.
// Reads waiting to hand off their bytes still occupy their original slots.
func (l *imageLoader) advance() {
	l.trimIdle()
	for l.decodeQ.Len() != 0 && l.decodes < imageDecodeLimit() {
		item := l.decodeQ.Remove(l.decodeQ.Front()).(*imageDecodeItem)
		job := item.job
		if item.extra {
			v := job.variants[item.scale]
			if v == nil || v.id != item.variantID || v.ctx.Err() != nil {
				continue
			}
			v.queue = nil
			l.decodes++
			go runImageDecode(l.mailbox, v.ctx, job.key, job.id, v.id, item.scale, true, job.svgEncoded, l.decode)
			continue
		}
		job.phase, job.queue = imageDecoding, nil
		if job.holdsLane != 0 {
			l.lane(job.holdsLane).release(job)
			job.holdsLane = 0
		}
		l.decodes++
		if job.key.kind == imageSourceURL && !job.skipEncLRU && !job.noStore {
			job.pendingEncoded = job.encoded
		}
		go runImageDecode(l.mailbox, job.ctx, job.key, job.id, 0, job.scale, false, job.encoded, l.decode)
		job.encoded = nil
	}
	readFn := l.read
	for _, class := range [...]imageReadClass{imageReadLocal, imageReadNetwork, imageReadCustom} {
		lane := l.lane(class)
		for {
			job := lane.popReady()
			if job == nil {
				break
			}
			job.phase, job.queue = imageReading, nil
			lane.acquire(job)
			source := ImageSource{key: job.key, input: job.input}
			httpCfg := l.http.cfg
			go runImageRead(l.mailbox, job.ctx, source, job.id, readFn, httpCfg)
			job.input = nil
		}
	}
}

func (l *imageLoader) receive() {
	for _, done := range l.mailbox.take() {
		job := l.jobs[done.key]
		current := job != nil && job.id == done.id
		switch {
		case done.decode && done.extra:
			l.decodes--
			var variant *svgScaleVariant
			if current && job.variants != nil {
				variant = job.variants[done.scale]
			}
			valid := variant != nil && variant.id == done.variantID && !variant.done && variant.ctx.Err() == nil
			if frameMetricsEnabled && l.recordDecode != nil {
				l.recordDecode(done, valid)
			}
			if !valid {
				continue
			}
			variant.done = true
			if variant.cancel != nil {
				variant.cancel()
			}
			variant.result.err = done.err
			if done.pixels != nil {
				variant.result.data = &ImageData{
					rgba: done.pixels, key: imageKeys.Add(1), version: imageVersions.Add(1),
				}
			}
			if job.scaleRefs[done.scale] == 0 {
				l.enqueueIdleVariant(variant)
			} else if job.scaleRefs[job.scale] == 0 {
				l.promoteActiveSVGPrimary(job)
			}
			for listener := range job.listeners {
				listener.ready(job.key)
			}
			continue
		case done.decode:
			l.decodes--
			// Cancellation releases the permit without publishing a result.
			current = current && job.ctx.Err() == nil
			if frameMetricsEnabled && l.recordDecode != nil {
				l.recordDecode(done, current)
			}
			if job != nil && job.id == done.id {
				pending := job.pendingEncoded
				job.pendingEncoded = nil
				if current && done.err == nil && done.pixels != nil &&
					job.key.kind == imageSourceURL && !job.skipEncLRU && !job.noStore && len(pending) > 0 {
					var expiresAt time.Time
					if job.hasMaxAge {
						expiresAt = job.fetchedAt.Add(job.maxAge)
					}
					l.encoded.put(imageEncodedKey{url: job.key.name, version: job.key.version}, pending, expiresAt)
				}
			}
		case current && done.err == nil:
			job.encoded, job.holdsLane = done.bytes, job.readClass
			job.noStore = done.noStore
			job.skipEncLRU = done.skipEncLRU
			job.hasMaxAge = done.hasMaxAge
			job.maxAge = done.maxAge
			job.fetchedAt = l.currentTime()
			if looksLikeSVG(done.bytes) {
				job.isSVG = true
				job.svgEncoded = done.bytes
				if job.scaleRefs[job.scale] == 0 && len(job.scaleRefs) > 0 {
					var nextPrimary float32
					for s, n := range job.scaleRefs {
						if n > 0 && (nextPrimary == 0 || s < nextPrimary) {
							nextPrimary = s
						}
					}
					if nextPrimary > 0 {
						job.scale = nextPrimary
					}
				}
			}
			job.phase, job.queue = imageQueuedDecode, l.decodeQ.PushBack(&imageDecodeItem{job: job, scale: job.scale})
			if job.isSVG && len(job.scaleRefs) > 0 {
				var extraScales []float32
				for s, n := range job.scaleRefs {
					if n > 0 && s != job.scale {
						extraScales = append(extraScales, s)
					}
				}
				slices.Sort(extraScales)
				for _, ps := range extraScales {
					l.ensureSVGScaleJob(job, ps)
				}
			}
			continue
		default:
			class := imageReadLocal
			switch done.key.kind {
			case imageSourceURL:
				class = imageReadNetwork
			case imageSourceFetch:
				class = imageReadCustom
			}
			if job != nil && job.readClass != 0 {
				l.lane(job.readClass).release(job)
			} else {
				l.lane(class).release(&imageJob{host: imageURLOrigin(done.key.name)})
			}
		}
		if !current {
			continue
		}
		job.phase = imageComplete
		job.cancel()
		job.result.err = done.err
		if done.pixels != nil {
			// These pixels are immutable. In contrast to ImageData.Update,
			// publishing a new resource cannot resize an existing leaf.
			job.result.data = &ImageData{
				rgba: done.pixels, key: imageKeys.Add(1), version: imageVersions.Add(1),
			}
		}
		if job.isSVG && job.scaleRefs[job.scale] == 0 {
			l.promoteActiveSVGPrimary(job)
		}
		for listener := range job.listeners {
			listener.ready(job.key)
		}
	}
	l.advance()
}

func runImageRead(
	box *imageMailbox,
	ctx context.Context,
	source ImageSource,
	id uint64,
	readOverride func(context.Context, ImageSource) ([]byte, error),
	httpCfg *imageHTTPConfig,
) {
	done := imageCompletion{key: source.key, id: id}
	defer func() {
		if value := recover(); value != nil {
			done.err = fmt.Errorf("ui: image read panic: %v", value)
		}
		box.deliver(done)
	}()
	var res imageReadResult
	var err error
	if readOverride != nil {
		res.bytes, err = readOverride(ctx, source)
	} else {
		switch source.key.kind {
		case imageSourceURL:
			if httpCfg == nil {
				var tmp imageHTTPSettings
				tmp.configure(ImageHTTPOptions{})
				defer tmp.closeIdleOwned()
				httpCfg = tmp.cfg
			}
			res, err = readHTTPImage(ctx, httpCfg, source.key.name)
		case imageSourceFetch:
			res, err = readFetchImage(ctx, source)
		default:
			var b []byte
			b, err = readSourceImage(ctx, source)
			res.bytes = b
		}
	}
	done.bytes = res.bytes
	done.noStore = res.noStore
	done.skipEncLRU = res.skipEncLRU
	done.hasMaxAge = res.hasMaxAge
	done.maxAge = res.maxAge
	done.err = err
	if ctx.Err() != nil {
		done.bytes = nil
	}
}

func runImageDecode(box *imageMailbox, ctx context.Context, key imageRequestKey, id, variantID uint64, scale float32, extra bool, data []byte, decode func(context.Context, []byte, bool, float32) (*image.RGBA, error)) {
	done := imageCompletion{key: key, id: id, variantID: variantID, decode: true, extra: extra, scale: scale}
	var started time.Time
	defer func() {
		if frameMetricsEnabled && !started.IsZero() {
			done.duration = time.Since(started)
		}
		if value := recover(); value != nil {
			done.err = fmt.Errorf("ui: image decode panic: %v", value)
		}
		if err := ctx.Err(); err != nil {
			done.pixels, done.err = nil, err
		}
		box.deliver(done)
	}()
	if done.err = ctx.Err(); done.err == nil {
		if frameMetricsEnabled {
			started = time.Now()
		}
		done.pixels, done.err = decode(ctx, data, key.ignoreOrientation, scale)
	}
}

func readSourceImage(ctx context.Context, source ImageSource) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := source.key
	var file fs.File
	var err error
	switch key.kind {
	case imageSourceFile:
		file, err = statAndOpenImageFile(key.name)
	case imageSourceResource:
		filesystem := key.filesystem
		if source.input != nil {
			filesystem = source.input.filesystem
		}
		file, err = filesystem.Open(key.name)
	default:
		return nil, fmt.Errorf("ui: image source: %w", fs.ErrInvalid)
	}
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			return nil, err
		}
		return nil, fmt.Errorf("ui: open image %q: %w", key.name, err)
	}
	defer file.Close()
	info, err := file.Stat()
	switch {
	case err != nil:
		return nil, fmt.Errorf("ui: stat image %q: %w", key.name, err)
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("ui: image file %q: %w", key.name, fs.ErrInvalid)
	case info.Size() > maxImageEncodedBytes:
		return nil, ErrImageTooLarge
	}
	data, err := readBoundedImageStream(ctx, file, info.Size(), 4<<20)
	if err != nil {
		if errors.Is(err, ErrImageTooLarge) {
			return nil, ErrImageTooLarge
		}
		if errors.Is(err, image.ErrFormat) {
			return nil, err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("ui: read image %q: %w", key.name, err)
	}
	return data, nil
}

type imageReadContext struct {
	ctx        context.Context
	src        io.Reader
	emptyReads int
}

func (r *imageReadContext) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.src.Read(data)
	if n > 0 {
		r.emptyReads = 0
		return n, err
	}
	if err == nil && len(data) > 0 {
		r.emptyReads++
		if r.emptyReads >= maxConsecutiveEmptyReads {
			return 0, io.ErrNoProgress
		}
	}
	return n, err
}

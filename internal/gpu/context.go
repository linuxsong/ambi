package gpu

import (
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"

	"github.com/linuxsong/ambi/internal/scene"
)

// ErrClosed is returned by operations on a closed Context or Surface.
var ErrClosed = errors.New("gpu: closed")

// ErrSceneContent marks deterministic scene content or capacity errors (such as
// oversized images, exceeded layer/mask/glyph limits, or malformed scene
// commands) when the GPU device itself is healthy.
var ErrSceneContent = errors.New("gpu: scene content error")

type sceneContentError struct {
	err error
}

func (e sceneContentError) Error() string { return e.err.Error() }
func (e sceneContentError) Unwrap() error { return e.err }
func (e sceneContentError) Is(target error) bool {
	return target == ErrSceneContent
}

func sceneContentErr(err error) error {
	if err == nil || errors.Is(err, ErrSceneContent) {
		return err
	}
	return sceneContentError{err: err}
}

// MaxAbandonedSurfaces is the upper bound on abandoned surfaces retained before
// the runtime escalates to a full device reset/recovery to try a replacement
// device or adapter (ADR-056 §4.5, D3146).
const MaxAbandonedSurfaces = 8

// MaxProcessAbandonedSurfaces is the process-wide upper bound on uncollected
// abandoned surfaces (and any retained native textures) across all device
// generations. Because abandoned WGPUSurface and WGPUTexture handles keep strong
// native references alive across device/instance recreation, exceeding this
// limit blocks further device reconstruction and triggers unrecoverable GPU
// shutdown.
const MaxProcessAbandonedSurfaces = MaxAbandonedSurfaces * 2

// AbandonedQuota tracks uncollected abandoned surface handles across device
// generations in a concurrency-safe manner.
type AbandonedQuota struct {
	count atomic.Int64
}

// NewAbandonedQuota creates an isolated AbandonedQuota starting at zero.
func NewAbandonedQuota() *AbandonedQuota {
	return &AbandonedQuota{}
}

// Count returns the cumulative number of abandoned surfaces recorded on q.
func (q *AbandonedQuota) Count() int {
	if q == nil {
		return 0
	}
	return int(q.count.Load())
}

// Overflow reports whether q has exceeded MaxAbandonedSurfaces.
func (q *AbandonedQuota) Overflow() bool {
	return q != nil && q.count.Load() > MaxAbandonedSurfaces
}

// Exhausted reports whether q has exceeded MaxProcessAbandonedSurfaces.
func (q *AbandonedQuota) Exhausted() bool {
	return q != nil && q.count.Load() > MaxProcessAbandonedSurfaces
}

// Add increments q by delta and returns the updated count.
func (q *AbandonedQuota) Add(delta int) int {
	if q == nil {
		return 0
	}
	if delta == 0 {
		return q.Count()
	}
	return int(q.count.Add(int64(delta)))
}

var processAbandonedQuota AbandonedQuota

// ProcessAbandonedSurfaces returns the cumulative count of uncollected
// abandoned surfaces on the process-wide quota.
func ProcessAbandonedSurfaces() int {
	return processAbandonedQuota.Count()
}

// ProcessAbandonedOverflow reports whether the process-wide quota has
// exceeded MaxAbandonedSurfaces.
func ProcessAbandonedOverflow() bool {
	return processAbandonedQuota.Overflow()
}

// ProcessAbandonedExhausted reports whether the process-wide quota has
// exceeded MaxProcessAbandonedSurfaces.
func ProcessAbandonedExhausted() bool {
	return processAbandonedQuota.Exhausted()
}

const maxUploadSlots = 4

type multiSlotDevice interface {
	MaxInFlight() int
}

// frameUploadSlot owns the per-frame writable GPU buffers, clip mask table
// texture, and @group(0) bind groups bound to them for one FIFO submission slot.
// Slot rotation spreads CPU writes across independent resources without inferring
// GPU completion from slotIdx or frame number; writable safety remains owned by
// the backend's submission sequence tracking.
type frameUploadSlot struct {
	mainGroup     webgpu.BindGroup // shared @group(0) bind group for the main target
	mainGen       uint64           // maskTexGen mainGroup was built for
	slots         []slotGroup      // shared @group(0) bind groups of page passes, by page index
	slotBuffer    webgpu.Buffer    // layerViews buffer slots were built for
	viewport      webgpu.Buffer    // 16-byte uniform: target (or atlas, while evicting) size in pixels
	quads         growBuffer
	glyphs        growBuffer
	shadows       growBuffer
	images        growBuffer
	masks         growBuffer
	gradMasks     growBuffer
	layers        growBuffer // composite instances
	layerViews    growBuffer // page viewports, one layerSlotSize slot per page
	maskTex       webgpu.Texture
	maskTexView   webgpu.TextureView
	maskTexHeight int    // allocated rows in maskTex (64 masks/row)
	maskTexGen    uint64 // bumped whenever maskTex/maskTexView are replaced
}

// Context owns its device and the rendering resources shared by its surfaces.
// A Context and its device objects must only be accessed by its single owning
// thread (UI thread in inline mode, or the dedicated OS-locked render thread in
// threaded mode).
type Context struct {
	draw    webgpu.RenderDevice
	surface webgpu.SurfaceDevice

	shader                 webgpu.ShaderModule
	group0Layout           webgpu.BindGroupLayout
	group0ViewportLayout   webgpu.BindGroupLayout
	group1TexLayout        webgpu.BindGroupLayout
	group1TexSamplerLayout webgpu.BindGroupLayout
	layout0                webgpu.PipelineLayout
	layout01Tex            webgpu.PipelineLayout
	layout01TexSamp        webgpu.PipelineLayout
	layoutAtlasCopy        webgpu.PipelineLayout
	glyphTex               webgpu.BindGroup // shared @group(1) bind group for the glyph atlas
	glyphGen               uint64           // atlas generation glyphTex was built for
	sets                   map[webgpu.TextureFormat]*pipelineSet
	atlasCopy              webgpu.RenderPipeline // R8 pipeline that copies glyphs into a new atlas on eviction
	viewportData           [4]float32            // reused for queue writes
	mainClear              scene.Color           // clear color converted into the frame's working space
	uploadSlots            [maxUploadSlots]frameUploadSlot
	slotCount              int
	slotIdx                int
	atlas                  glyphAtlas
	cache                  imageCache
	maskCache              maskCache

	// Per-frame scratch, reused to avoid allocations.
	quadData         []quadInstance
	glyphData        []glyphInstance
	shadowData       []shadowInstance
	imageData        []imageInstance
	imageRefs        []imageRef         // texture and filter of each imageData instance
	imageGroups      []webgpu.BindGroup // @group(1) bind group of each imageData instance
	maskData         []glyphInstance
	maskRefs         []*maskPage        // page of each maskData instance
	maskGroups       []webgpu.BindGroup // @group(1) bind group of each maskData instance
	gradMaskData     []gradMaskInstance
	gradMaskRefs     []*maskPage                  // page of each gradMaskData instance
	gradMaskGroups   []webgpu.BindGroup           // @group(1) bind group of each gradMaskData instance
	clipMasks        []clipMaskGPU                // the frame's clip mask table; see clip.go
	clipMaskData     []float32                    // staging floats uploaded into maskTex
	clipElems        []clipElement                // clip chains selected in the open targets
	clipNodes        map[clipNodeKey]int32        // clipMasks entry of each unclamped (target, mask, parent)
	clampedClipNodes map[clampedClipNodeKey]int32 // clipMasks entry of scissor-clamped large masks (allocated on demand)
	clipChains       map[clipChainKey]float32     // chain index of each (target, head, kept masks)
	ranges           []cmdRange
	batch            batcher

	// Compositing layers; see layer.go.
	layerPlans  []layerPlan // placement of each scene layer
	layerOrder  []layerRef
	pages       []layerPage
	pageGroups  []webgpu.BindGroup // @group(0) bind group of each page pass
	targets     []drawTarget       // targets enclosing the one buildCommands draws into
	scissors    [][4]uint32        // page pass scissors
	layerData   []layerInstance
	layerRefs   []int32            // page of each layerData instance
	layerGroups []webgpu.BindGroup // @group(1) bind group of each layerData instance
	layerPool   []*layerTexture
	slotData    []float32

	surfaces  map[*Surface]struct{}
	readbacks []*ReadbackQueue
	abandoned *AbandonedQuota
	watch     *RenderWatch
	stats     Stats
	closed    bool
}

// Stats are cumulative counters since the Context was created; subtract two
// snapshots for per-frame values. They count native calls issued, not GPU
// completion.
type Stats struct {
	Frames          uint64 // scenes encoded and submitted (surface and offscreen)
	Draws           uint64 // draw calls issued across all render passes (after spatial batching and culling)
	GlyphUploads    uint64 // glyph masks written to the atlas (one QueueWriteTexture each)
	GlyphBytes      uint64 // mask bytes written to the atlas
	ImageUploads    uint64 // image uploads (one QueueWriteTexture each)
	ImageBytes      uint64 // texture bytes of uploaded images (width*height*4)
	ImageEvictions  uint64 // cached image textures released by the budget or idle policy
	MaskUploads     uint64 // masks written to mask pages (one QueueWriteTexture each)
	MaskBytes       uint64 // coverage bytes of uploaded masks (width*height)
	MaskEvictions   uint64 // cached masks dropped by the page budget or idle policy
	InstanceBytes   uint64 // quad, glyph, shadow, image, mask, gradient mask and layer instance bytes written with QueueWriteBuffer
	WriteFlushes    uint64 // empty submissions running the writes of surface frames prepared but not presented
	AtlasGrowths    uint64 // atlas texture reallocations to a larger size
	AtlasEvictions  uint64 // rebuilds of the full maximum-size atlas keeping only the frame's and recently used glyphs
	AtlasResets     uint64 // atlas clears because a frame's glyphs did not fit even after an eviction
	GlyphEvictions  uint64 // glyph masks dropped from the atlas by evictions and resets
	AtlasSize       int    // current atlas edge length in texels (0 before the first glyph)
	ImagesCached    int    // image textures currently cached
	ImageCacheBytes uint64 // texture bytes of the images currently cached
	MasksCached     int    // masks currently cached
	MaskPages       int    // mask page textures, maskPageBytes each

	Layers            uint64 // compositing layers composited
	LayerPasses       uint64 // render passes drawing layer pages
	LayerTextures     int    // pooled layer page textures
	LayerTextureBytes uint64 // format-aware texture bytes of the pooled layer pages
}

// NewContext takes ownership of device, closing it if initialization fails.
// It attaches to the process-wide abandoned surface quota so uncollected native
// handles remain accounted for across device generations.
func NewContext(device webgpu.Device) (*Context, error) {
	return NewContextWithQuota(device, nil)
}

// NewContextWithQuota is like NewContext, binding the Context to quota when
// non-nil (or the process-wide quota otherwise).
func NewContextWithQuota(device webgpu.Device, quota *AbandonedQuota) (*Context, error) {
	if device == nil {
		return nil, webgpu.WrapStage(webgpu.StageDevice, errors.New("gpu: nil device"))
	}
	return newContext(device, device, quota)
}

func newContext(draw webgpu.RenderDevice, surface webgpu.SurfaceDevice, quota *AbandonedQuota) (*Context, error) {
	if draw == nil {
		return nil, webgpu.WrapStage(webgpu.StageDevice, errors.New("gpu: nil device"))
	}
	if quota == nil {
		quota = &processAbandonedQuota
	}
	if quota.Exhausted() {
		draw.Close()
		return nil, webgpu.ForceStage(webgpu.StageDeviceLost, fmt.Errorf("gpu: abandoned surfaces (%d) exceeded process limit (%d)", quota.Count(), MaxProcessAbandonedSurfaces))
	}
	c := &Context{
		draw:      draw,
		surface:   surface,
		slotCount: resolveUploadSlotCount(draw),
		sets:      map[webgpu.TextureFormat]*pipelineSet{},
		surfaces:  map[*Surface]struct{}{},
		abandoned: quota,
	}
	c.atlas.initial, c.atlas.max = atlasInitialSize, atlasMaxSize
	c.atlas.entries = map[scene.GlyphKey]atlasEntry{}
	c.cache.budget, c.cache.maxIdle = imageCacheBudget, imageMaxIdleFrames
	c.cache.maxTexDim = int(draw.AdapterInfo().MaxTextureDimension2D)
	if c.cache.maxTexDim <= 0 {
		c.cache.maxTexDim = maxImageSize
	}
	c.cache.entries = map[uint64]*imageEntry{}
	c.maskCache.budget, c.maskCache.max, c.maskCache.maxIdle = maskPageBudget, maskMaxPages, maskMaxIdleFrames
	c.maskCache.entries = map[uint64]*maskEntry{}
	ok := false
	defer func() {
		if !ok {
			c.Close()
		}
	}()

	if err := c.initUploadSlots(); err != nil {
		return nil, err
	}
	ok = true
	return c, nil
}

func resolveUploadSlotCount(draw webgpu.RenderDevice) int {
	ms, ok := draw.(multiSlotDevice)
	if !ok {
		return 1
	}
	n := ms.MaxInFlight()
	if n <= 1 {
		return 1
	}
	if n > maxUploadSlots {
		return maxUploadSlots
	}
	return n
}

func (c *Context) activeSlot() *frameUploadSlot {
	return &c.uploadSlots[c.slotIdx]
}

// advanceUploadSlot rotates to the next FIFO upload slot. Call only after
// successfully submitting a non-empty command buffer referencing the active slot.
func (c *Context) advanceUploadSlot() {
	if c.slotCount > 1 {
		c.slotIdx = (c.slotIdx + 1) % c.slotCount
	}
}

func (c *Context) initUploadSlots() error {
	for i := range c.slotCount {
		s := &c.uploadSlots[i]
		vp := c.draw.CreateBuffer(webgpu.BufferDescriptor{
			Label: "viewport", Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16,
		})
		if vp == 0 {
			return c.stageDeviceErr(c.faultOr("gpu: viewport buffer creation failed"))
		}
		if err := c.fault(); err != nil {
			c.draw.ReleaseBuffer(vp)
			return c.stageDeviceErr(err)
		}
		s.viewport = vp
		s.quads = growBuffer{label: "quads", usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination}
		s.glyphs = growBuffer{label: "glyphs", usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination}
		s.shadows = growBuffer{label: "shadows", usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination}
		s.images = growBuffer{label: "images", usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination}
		s.masks = growBuffer{label: "masks", usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination}
		s.gradMasks = growBuffer{label: "gradMasks", usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination}
		s.layers = growBuffer{label: "layers", usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination}
		s.layerViews = growBuffer{label: "layer viewports", usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination}
	}
	return nil
}

func (c *Context) releaseUploadSlotBindGroups() {
	for i := range c.slotCount {
		s := &c.uploadSlots[i]
		s.releaseSlots(c)
		if s.mainGroup != 0 {
			c.draw.ReleaseBindGroup(s.mainGroup)
			s.mainGroup = 0
		}
		s.mainGen = 0
	}
}

func (c *Context) releaseUploadSlotResources() {
	for i := range c.slotCount {
		s := &c.uploadSlots[i]
		s.quads.release(c)
		s.glyphs.release(c)
		s.shadows.release(c)
		s.images.release(c)
		s.masks.release(c)
		s.gradMasks.release(c)
		s.layers.release(c)
		s.layerViews.release(c)
		s.releaseMaskTexture(c)
		if s.viewport != 0 {
			c.draw.ReleaseBuffer(s.viewport)
			s.viewport = 0
		}
	}
}

// Adapter describes the selected adapter.
func (c *Context) Adapter() webgpu.AdapterInfo { return c.draw.AdapterInfo() }

// PresentMode returns the surface presentation mode used by this context.
func (c *Context) PresentMode() string { return "FIFO" }

// SetRenderWatch attaches an optional atomic watchdog tracker to record entry
// and exit timestamps around blocking driver calls.
func (c *Context) SetRenderWatch(w *RenderWatch) {
	if c != nil {
		c.watch = w
	}
}

func (c *Context) enterWatch(stage CallStage) {
	if c != nil && c.watch != nil {
		c.watch.Enter(stage)
	}
}

func (c *Context) leaveWatch() {
	if c != nil && c.watch != nil {
		c.watch.Leave()
	}
}

// Stats returns cumulative renderer counters.
func (c *Context) Stats() Stats {
	s := c.stats
	s.AtlasSize = c.atlas.size
	s.ImagesCached, s.ImageCacheBytes = c.cache.lru.Len(), c.cache.bytes
	s.MasksCached, s.MaskPages = c.maskCache.lru.Len(), len(c.maskCache.pages)
	s.LayerTextures = len(c.layerPool)
	for _, t := range c.layerPool {
		s.LayerTextureBytes += t.bytes()
	}
	return s
}

// DeviceError returns the first uncaptured device error or device loss, if
// any. Once set, the Context is unusable and should be recreated.
func (c *Context) DeviceError() error { return c.draw.Fault() }

// AbandonedSurfaces returns the cumulative count of abandoned surfaces tracked
// across device generations on this Context's quota.
func (c *Context) AbandonedSurfaces() int {
	if c == nil || c.abandoned == nil {
		return 0
	}
	return c.abandoned.Count()
}

// AbandonedOverflow reports whether the tracked abandoned surface count has
// exceeded MaxAbandonedSurfaces and requires a device recovery escalation.
func (c *Context) AbandonedOverflow() bool {
	return c != nil && c.abandoned != nil && c.abandoned.Overflow()
}

// AbandonedExhausted reports whether the tracked abandoned surface count has
// exceeded MaxProcessAbandonedSurfaces and blocks further device creation.
func (c *Context) AbandonedExhausted() bool {
	return c != nil && c.abandoned != nil && c.abandoned.Exhausted()
}

func (c *Context) stageDeviceErr(err error) error {
	if err == nil || errors.Is(err, ErrClosed) {
		return err
	}
	if c != nil && c.draw != nil {
		if c.draw.DeviceLost() {
			return webgpu.ForceStage(webgpu.StageDeviceLost, err)
		}
		if c.draw.Fault() != nil {
			return webgpu.WrapStage(webgpu.StageDevice, err)
		}
	}
	return webgpu.WrapStage(webgpu.StageDevice, err)
}

func (c *Context) stageSurfaceErr(err error) error {
	if err == nil || errors.Is(err, ErrClosed) || errors.Is(err, ErrSkipped) || errors.Is(err, ErrOccluded) || errors.Is(err, ErrRevoked) {
		return err
	}
	if c != nil && c.draw != nil {
		if c.draw.DeviceLost() {
			return webgpu.ForceStage(webgpu.StageDeviceLost, err)
		}
		if c.draw.Fault() != nil {
			return webgpu.WrapStage(webgpu.StageDevice, err)
		}
	}
	if errors.Is(err, ErrSceneContent) {
		return err
	}
	return webgpu.WrapStage(webgpu.StageSurface, err)
}

func (c *Context) fault() error {
	if c.closed {
		return ErrClosed
	}
	return c.draw.Fault()
}

func (c *Context) registerReadback(q *ReadbackQueue) {
	c.readbacks = append(c.readbacks, q)
}

func (c *Context) unregisterReadback(q *ReadbackQueue) {
	for i, cur := range c.readbacks {
		if cur != q {
			continue
		}
		last := len(c.readbacks) - 1
		c.readbacks[i] = c.readbacks[last]
		c.readbacks[last] = nil
		c.readbacks = c.readbacks[:last]
		return
	}
}

// ReadbackWakeup returns the shared backend completion notification channel for
// all ReadbackQueues attached to c, or nil if c is nil, closed, or backed by a
// device without asynchronous submission tracking. Because the underlying
// channel is a single-consumer buffered(1) channel, callers running multiple
// ReadbackQueues on one Context should wait on ReadbackWakeup and fan out via
// PollReadbacks rather than reading individual queue Wakeup channels.
func (c *Context) ReadbackWakeup() <-chan struct{} {
	if c == nil || c.closed || c.draw == nil {
		return nil
	}
	tracker, ok := c.draw.(webgpu.SubmissionTracker)
	if !ok {
		return nil
	}
	return tracker.Wakeup()
}

func (c *Context) pumpCallbacks() {
	if c == nil || c.closed || c.draw == nil {
		return
	}
	if p, ok := c.draw.(webgpu.CallbackPumper); ok {
		p.PollCallbacks()
	}
}

// PollReadbacks polls every ReadbackQueue currently attached to c in a snapshot
// order and returns the total number of delivered results. Snapshotting ensures
// callbacks that close or register queues cannot cause skipped entries.
func (c *Context) PollReadbacks() int {
	if c == nil || c.closed {
		return 0
	}
	c.pumpCallbacks()
	if c.closed || len(c.readbacks) == 0 {
		return 0
	}
	var stack [defaultReadbackInlineCap]*ReadbackQueue
	var snapshot []*ReadbackQueue
	if len(c.readbacks) <= len(stack) {
		snapshot = stack[:len(c.readbacks)]
	} else {
		snapshot = make([]*ReadbackQueue, len(c.readbacks))
	}
	copy(snapshot, c.readbacks)

	delivered := 0
	for _, q := range snapshot {
		if c.closed {
			break
		}
		delivered += q.Poll()
	}
	return delivered
}

// Close releases every readback queue, surface created from c, and all GPU
// objects. It waits for submitted work first. Close is idempotent.
func (c *Context) Close() {
	if c == nil || c.closed {
		return
	}
	c.closed = true
	for len(c.readbacks) > 0 {
		c.readbacks[len(c.readbacks)-1].Close()
	}
	for s := range c.surfaces {
		s.Close()
	}
	c.draw.WaitIdle()
	c.releaseLayers()
	c.releaseImages()
	c.releaseMasks()
	c.releaseUploadSlotBindGroups()
	if c.glyphTex != 0 {
		c.draw.ReleaseBindGroup(c.glyphTex)
		c.glyphTex = 0
	}
	for _, p := range c.sets {
		c.releaseSet(p)
	}
	clear(c.sets)
	if c.atlasCopy != 0 {
		c.draw.ReleaseRenderPipeline(c.atlasCopy)
	}
	c.releaseLayouts()
	c.releaseAtlas()
	c.releaseUploadSlotResources()
	if c.shader != 0 {
		c.draw.ReleaseShaderModule(c.shader)
	}
	c.draw.Close()
	*c = Context{closed: true, draw: c.draw, surface: c.surface, stats: c.stats, abandoned: c.abandoned}
}

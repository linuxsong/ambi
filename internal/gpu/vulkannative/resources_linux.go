//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"fmt"
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

const (
	allBufferUsageMask = webgpu.BufferUsageMapRead |
		webgpu.BufferUsageCopyDestination |
		webgpu.BufferUsageVertex |
		webgpu.BufferUsageUniform |
		webgpu.BufferUsageStorage

	allTextureUsageMask = webgpu.TextureUsageCopySource |
		webgpu.TextureUsageCopyDestination |
		webgpu.TextureUsageTextureBinding |
		webgpu.TextureUsageRenderAttachment

	maxBindGroupEntries = 4
	inlineEncRefsCap    = 64
)

type bufferRes struct {
	vkBuf         uint64
	block         *memBlock
	size          uint64
	usage         webgpu.BufferUsage
	lastSubmitSeq uint64
	mappedCount   uint32
	refs          uint32
}

func (b *bufferRes) refsPtr() *uint32 { return &b.refs }
func (b *bufferRes) destroyLocked(d *Device) {
	if b.vkBuf != 0 && d.devFn != nil && d.device != 0 {
		d.devFn.destroyBuffer(d.device, b.vkBuf)
		b.vkBuf = 0
	}
	if b.block != nil && d.memAlloc != nil {
		d.memAlloc.free(b.block)
		b.block = nil
	}
}

type imageRes struct {
	vkImg           uint64
	block           *memBlock
	width, height   uint32
	format          webgpu.TextureFormat
	vkFormat        uint32
	bpp             uint64
	usage           webgpu.TextureUsage
	steadyLayout    uint32
	execLayout      uint32
	isSwapchain     bool
	detached        bool
	surface         *surfaceRes
	swapchainBundle *swapchainBundle
	refs            uint32
}

func (img *imageRes) detachSwapchain() {
	img.detached = true
	img.vkImg = 0
	img.surface = nil
	img.swapchainBundle = nil
}

func (img *imageRes) refsPtr() *uint32 { return &img.refs }
func (img *imageRes) destroyLocked(d *Device) {
	if !img.isSwapchain && img.vkImg != 0 && d.devFn != nil && d.device != 0 {
		d.devFn.destroyImage(d.device, img.vkImg)
	}
	img.vkImg = 0
	if img.block != nil && d.memAlloc != nil {
		d.memAlloc.free(img.block)
		img.block = nil
	}
}

type imageViewRes struct {
	vkView          uint64
	tex             *imageRes
	swapchainBundle *swapchainBundle
	refs            uint32
}

func (v *imageViewRes) refsPtr() *uint32 { return &v.refs }
func (v *imageViewRes) destroyLocked(d *Device) {
	if v.swapchainBundle != nil {
		delete(v.swapchainBundle.views, v)
		v.swapchainBundle = nil
	}
	if v.vkView != 0 {
		d.destroyFramebuffersForViewLocked(v.vkView)
		if d.devFn != nil && d.device != 0 {
			d.devFn.destroyImageView(d.device, v.vkView)
		}
		v.vkView = 0
	}
	if v.tex != nil {
		tex := v.tex
		v.tex = nil
		d.releaseRefLocked(tex)
	}
}

type samplerRes struct {
	vkSampler uint64
	refs      uint32
}

func (s *samplerRes) refsPtr() *uint32 { return &s.refs }
func (s *samplerRes) destroyLocked(d *Device) {
	if s.vkSampler != 0 && d.devFn != nil && d.device != 0 {
		d.devFn.destroySampler(d.device, s.vkSampler)
		s.vkSampler = 0
	}
}

// shaderModuleRes holds only the validated precompiled SPIR-V spec. Native
// VkShaderModule handles are created transiently inside CreateRenderPipeline.
type shaderModuleRes struct {
	spec shaderModuleSpec
}

type bindGroupLayoutRes struct {
	vkLayout uint64
	entries  []webgpu.BindGroupLayoutEntry
	refs     uint32
}

func (l *bindGroupLayoutRes) refsPtr() *uint32 { return &l.refs }
func (l *bindGroupLayoutRes) destroyLocked(d *Device) {
	if l.vkLayout != 0 && d.hasNativeDeviceLocked() {
		d.devFn.destroyDescriptorSetLayout(d.device, l.vkLayout)
		l.vkLayout = 0
	}
}

type pipelineLayoutRes struct {
	vkLayout uint64
	groups   []*bindGroupLayoutRes
	refs     uint32
}

func (l *pipelineLayoutRes) refsPtr() *uint32 { return &l.refs }
func (l *pipelineLayoutRes) destroyLocked(d *Device) {
	if l.vkLayout != 0 && d.hasNativeDeviceLocked() {
		d.devFn.destroyPipelineLayout(d.device, l.vkLayout)
		l.vkLayout = 0
	}
	for i, g := range l.groups {
		l.groups[i] = nil
		d.releaseRefLocked(g)
	}
	l.groups = nil
}

type boundEntry struct {
	binding    uint32
	kind       bindingKind
	visibility webgpu.ShaderStage
	buf        *bufferRes
	view       *imageViewRes
	sampler    *samplerRes
	offset     uint64
	size       uint64
}

type bindGroupRes struct {
	vkSet   uint64
	pool    *descPoolChunk
	layout  *bindGroupLayoutRes
	entries []boundEntry
	refs    uint32
}

func (bg *bindGroupRes) refsPtr() *uint32 { return &bg.refs }
func (bg *bindGroupRes) destroyLocked(d *Device) {
	if bg.vkSet != 0 && bg.pool != nil && bg.pool.vkPool != 0 && d.devFn != nil && d.device != 0 {
		d.vkFreeOneDescriptorSetLocked(bg.pool.vkPool, bg.vkSet)
	}
	bg.vkSet = 0
	bg.pool = nil
	for i := range bg.entries {
		e := &bg.entries[i]
		if e.buf != nil {
			b := e.buf
			e.buf = nil
			d.releaseRefLocked(b)
		}
		if e.view != nil {
			v := e.view
			e.view = nil
			d.releaseRefLocked(v)
		}
		if e.sampler != nil {
			s := e.sampler
			e.sampler = nil
			d.releaseRefLocked(s)
		}
	}
	bg.entries = nil
	if bg.layout != nil {
		l := bg.layout
		bg.layout = nil
		d.releaseRefLocked(l)
	}
}

type pipelineRes struct {
	vkPipe            uint64
	layout            *pipelineLayoutRes
	bindings          []vkBindingTarget
	arrayStride       uint64
	needsVertexBuffer bool
	maxVertexEnd      uint32
	colorFormat       webgpu.TextureFormat
	refs              uint32
}

func (p *pipelineRes) refsPtr() *uint32 { return &p.refs }
func (p *pipelineRes) destroyLocked(d *Device) {
	if p.vkPipe != 0 && d.devFn != nil && d.device != 0 {
		d.devFn.destroyPipeline(d.device, p.vkPipe)
		p.vkPipe = 0
	}
	if p.layout != nil {
		l := p.layout
		p.layout = nil
		d.releaseRefLocked(l)
	}
}

type cmdBufRes struct {
	vkCB                  uintptr
	submitted             bool
	refs                  []refCountedRes
	rtTouched             []*imageRes
	swapchainNeedsPreInit *imageRes
	refsCount             uint32
}

func (c *cmdBufRes) refsPtr() *uint32 { return &c.refsCount }
func (c *cmdBufRes) destroyLocked(d *Device) {
	if c.vkCB != 0 {
		d.vkFreeOneCommandBufferLocked(c.vkCB)
		c.vkCB = 0
	}
	for i, r := range c.refs {
		c.refs[i] = nil
		d.releaseRefLocked(r)
	}
	c.refs = nil
	clear(c.rtTouched)
	c.rtTouched = nil
	c.swapchainNeedsPreInit = nil
}

type encoderRes struct {
	vkCB                  uintptr
	activePass            *renderPassRes
	activePassID          uint64
	ended                 bool
	failed                bool
	inlineRefs            [inlineEncRefsCap]refCountedRes
	refs                  []refCountedRes
	refsSet               map[refCountedRes]struct{}
	rtTouched             []*imageRes
	swapchainNeedsPreInit *imageRes
}

func (e *encoderRes) addRefLocked(d *Device, r refCountedRes) {
	if r == nil {
		return
	}
	if e.refsSet != nil {
		if _, ok := e.refsSet[r]; ok {
			return
		}
		e.refsSet[r] = struct{}{}
		d.retainRefLocked(r)
		e.refs = append(e.refs, r)
		return
	}
	if slices.Contains(e.refs, r) {
		return
	}
	if len(e.refs) == len(e.inlineRefs) {
		e.refsSet = make(map[refCountedRes]struct{}, len(e.refs)+16)
		for _, prev := range e.refs {
			e.refsSet[prev] = struct{}{}
		}
		e.refsSet[r] = struct{}{}
	}
	d.retainRefLocked(r)
	e.refs = append(e.refs, r)
}

func (e *encoderRes) releaseAllRefsLocked(d *Device) {
	for i, r := range e.refs {
		e.refs[i] = nil
		d.releaseRefLocked(r)
	}
	clear(e.inlineRefs[:])
	e.refs = nil
	e.refsSet = nil
	clear(e.rtTouched)
	e.rtTouched = nil
	e.swapchainNeedsPreInit = nil
}

func (e *encoderRes) closeActivePassLocked(d *Device, endPass bool) {
	rp := e.activePass
	if rp == nil {
		return
	}
	passID := e.activePassID
	e.activePass = nil
	e.activePassID = 0
	if passID != 0 {
		delete(d.handles, passID)
	}
	rp.enc = nil
	if endPass && !e.ended && e.vkCB != 0 && d.devFn != nil && d.device != 0 {
		d.devFn.cmdEndRenderPass(e.vkCB)
	}
}

type renderPassRes struct {
	enc    *encoderRes
	rtView *imageViewRes
	rtTex  *imageRes

	curPipeline     *pipelineRes
	appliedPipeline *pipelineRes
	appliedLayout   *pipelineLayoutRes

	sets        [2]*bindGroupRes
	appliedSets [2]*bindGroupRes
	dirtyMask   uint8

	curVBuf        *bufferRes
	curVBufOff     uint64
	curVBufSize    uint64
	appliedVBuf    *bufferRes
	appliedVBufOff uint64
	vbufBound      bool

	pendingScissor    vkRect2D
	hasPendingScissor bool
	appliedScissor    vkRect2D
	hasAppliedScissor bool
}

func toVKTextureFormat(f webgpu.TextureFormat) (vkFmt uint32, bpp uint64, ok bool) {
	switch f {
	case webgpu.TextureFormatR8Unorm:
		return vkFormatR8Unorm, 1, true
	case webgpu.TextureFormatRGBA8Unorm:
		return vkFormatR8G8B8A8Unorm, 4, true
	case webgpu.TextureFormatBGRA8Unorm:
		return vkFormatB8G8R8A8Unorm, 4, true
	case webgpu.TextureFormatRGBA16Float:
		return vkFormatR16G16B16A16Sfloat, 8, true
	case webgpu.TextureFormatRGBA32Float:
		return vkFormatR32G32B32A32Float, 16, true
	default:
		return 0, 0, false
	}
}

func toVKBlendFactor(f webgpu.BlendFactor) (uint32, bool) {
	switch f {
	case webgpu.BlendFactorOne:
		return vkBlendFactorOne, true
	case webgpu.BlendFactorSourceAlpha:
		return vkBlendFactorSrcAlpha, true
	case webgpu.BlendFactorOneMinusSourceAlpha:
		return vkBlendFactorOneMinusSrcAlpha, true
	default:
		return 0, false
	}
}

func toVKBufferUsage(u webgpu.BufferUsage) uint32 {
	var out uint32
	if u&webgpu.BufferUsageMapRead != 0 {
		out |= vkBufferUsageTransferDstBit
	}
	if u&webgpu.BufferUsageCopyDestination != 0 {
		out |= vkBufferUsageTransferDstBit
	}
	if u&webgpu.BufferUsageVertex != 0 {
		out |= vkBufferUsageVertexBufferBit
	}
	if u&webgpu.BufferUsageUniform != 0 {
		out |= vkBufferUsageUniformBufferBit
	}
	if u&webgpu.BufferUsageStorage != 0 {
		out |= vkBufferUsageStorageBufferBit
	}
	return out
}

func bufferMemPolicy(u webgpu.BufferUsage) memBucketPolicy {
	if u&webgpu.BufferUsageMapRead != 0 {
		return memPolicyHostReadback
	}
	if u&webgpu.BufferUsageCopyDestination != 0 {
		return memPolicyHostUpload
	}
	return memPolicyDeviceLocal
}

func toVKImageUsage(u webgpu.TextureUsage) uint32 {
	var out uint32
	if u&webgpu.TextureUsageCopySource != 0 {
		out |= vkImageUsageTransferSrcBit
	}
	if u&webgpu.TextureUsageCopyDestination != 0 {
		out |= vkImageUsageTransferDstBit
	}
	if u&webgpu.TextureUsageTextureBinding != 0 {
		out |= vkImageUsageSampledBit
	}
	if u&webgpu.TextureUsageRenderAttachment != 0 {
		out |= vkImageUsageColorAttachmentBit
	}
	return out
}

func steadyLayoutForUsage(u webgpu.TextureUsage) uint32 {
	switch {
	case u&webgpu.TextureUsageTextureBinding != 0:
		return vkImageLayoutShaderReadOnlyOptimal
	case u&webgpu.TextureUsageRenderAttachment != 0:
		return vkImageLayoutColorAttachmentOptimal
	case u&webgpu.TextureUsageCopyDestination != 0:
		return vkImageLayoutTransferDstOptimal
	default:
		return vkImageLayoutTransferSrcOptimal
	}
}

func usageSrcSync(u webgpu.TextureUsage) (stage, access uint32) {
	if u&webgpu.TextureUsageRenderAttachment != 0 {
		stage |= vkPipelineStageColorAttachOut
		access |= vkAccessColorAttachmentWrite
	}
	if u&webgpu.TextureUsageCopyDestination != 0 {
		stage |= vkPipelineStageTransferBit
		access |= vkAccessTransferWriteBit
	}
	if u&webgpu.TextureUsageTextureBinding != 0 {
		stage |= vkPipelineStageFragmentShaderBit
		access |= vkAccessShaderReadBit
	}
	if u&webgpu.TextureUsageCopySource != 0 {
		stage |= vkPipelineStageTransferBit
		access |= vkAccessTransferReadBit
	}
	if stage == 0 {
		return vkPipelineStageTopOfPipeBit, 0
	}
	return stage, access
}

func usageDstSync(u webgpu.TextureUsage) (stage, access uint32) {
	if u&webgpu.TextureUsageRenderAttachment != 0 {
		stage |= vkPipelineStageColorAttachOut
		access |= vkAccessColorAttachmentReadBit | vkAccessColorAttachmentWrite
	}
	if u&webgpu.TextureUsageCopyDestination != 0 {
		stage |= vkPipelineStageTransferBit
		access |= vkAccessTransferWriteBit
	}
	if u&webgpu.TextureUsageTextureBinding != 0 {
		stage |= vkPipelineStageFragmentShaderBit
		access |= vkAccessShaderReadBit
	}
	if u&webgpu.TextureUsageCopySource != 0 {
		stage |= vkPipelineStageTransferBit
		access |= vkAccessTransferReadBit
	}
	if stage == 0 {
		return vkPipelineStageTransferBit, 0
	}
	return stage, access
}

func dstBufPreCopySync(u webgpu.BufferUsage) (stage, access uint32) {
	if u&webgpu.BufferUsageMapRead != 0 {
		stage |= vkPipelineStageHostBit
		access |= vkAccessHostReadBit
	}
	if u&webgpu.BufferUsageCopyDestination != 0 {
		stage |= vkPipelineStageTransferBit | vkPipelineStageHostBit
		access |= vkAccessTransferWriteBit | vkAccessHostWriteBit
	}
	if u&webgpu.BufferUsageVertex != 0 {
		stage |= vkPipelineStageVertexInputBit
		access |= vkAccessVertexAttributeReadBit
	}
	if u&webgpu.BufferUsageUniform != 0 {
		stage |= vkPipelineStageVertexShaderBit | vkPipelineStageFragmentShaderBit
		access |= vkAccessUniformReadBit
	}
	if u&webgpu.BufferUsageStorage != 0 {
		stage |= vkPipelineStageVertexShaderBit | vkPipelineStageFragmentShaderBit
		access |= vkAccessShaderReadBit
	}
	if stage == 0 {
		return vkPipelineStageTopOfPipeBit, 0
	}
	return stage, access
}

func dstBufPostCopySync(u webgpu.BufferUsage) (stage, access uint32) {
	stage = vkPipelineStageTransferBit
	access = vkAccessTransferWriteBit
	if u&webgpu.BufferUsageMapRead != 0 {
		stage |= vkPipelineStageHostBit
		access |= vkAccessHostReadBit
	}
	if u&webgpu.BufferUsageVertex != 0 {
		stage |= vkPipelineStageVertexInputBit
		access |= vkAccessVertexAttributeReadBit
	}
	if u&webgpu.BufferUsageUniform != 0 {
		stage |= vkPipelineStageVertexShaderBit | vkPipelineStageFragmentShaderBit
		access |= vkAccessUniformReadBit
	}
	if u&webgpu.BufferUsageStorage != 0 {
		stage |= vkPipelineStageVertexShaderBit | vkPipelineStageFragmentShaderBit
		access |= vkAccessShaderReadBit
	}
	return stage, access
}

func toVKShaderStages(s webgpu.ShaderStage) uint32 {
	var out uint32
	if s&webgpu.ShaderStageVertex != 0 {
		out |= vkShaderStageVertexBit
	}
	if s&webgpu.ShaderStageFragment != 0 {
		out |= vkShaderStageFragmentBit
	}
	return out
}

func toVKDescriptorType(e webgpu.BindGroupLayoutEntry) uint32 {
	switch {
	case e.Buffer == webgpu.BufferBindingUniform:
		return vkDescriptorTypeUniformBuffer
	case e.Buffer == webgpu.BufferBindingReadOnlyStorage:
		return vkDescriptorTypeStorageBuffer
	case e.TextureSample != webgpu.TextureSampleNone:
		return vkDescriptorTypeSampledImage
	default:
		return vkDescriptorTypeSampler
	}
}

func (d *Device) releaseHandleValueLocked(v any) {
	switch r := v.(type) {
	case refCountedRes:
		d.releaseRefLocked(r)
	case *encoderRes:
		r.closeActivePassLocked(d, false)
		if r.vkCB != 0 {
			d.freeOrQuarantineCBLocked(r.vkCB)
			r.vkCB = 0
		}
		r.ended = true
		r.releaseAllRefsLocked(d)
	case *renderPassRes:
		if r.enc != nil {
			r.enc.closeActivePassLocked(d, false)
		}
	case *shaderModuleRes:
		// Pure Go metadata only; no native handle.
	}
}

func releaseTyped[T any](d *Device, id uint64) {
	if d == nil || id == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeState.Load() == uint32(deviceClosed) {
		return
	}
	v, ok := d.handles[id]
	if !ok {
		d.failValidation("release invalid or duplicate handle %d", id)
		return
	}
	if _, ok := v.(T); !ok {
		d.failValidation("release handle %d with wrong type", id)
		return
	}
	delete(d.handles, id)
	d.releaseHandleValueLocked(v)
}

func (d *Device) createBufferInternalLocked(size uint64, usage uint32, policy memBucketPolicy, logicalSize uint64, webUsage webgpu.BufferUsage) (*bufferRes, error) {
	vkBuf, res, err := d.vkCreateBufferLocked(size, usage)
	if err != nil {
		d.recordVKResult("vkCreateBuffer", res)
		return nil, err
	}
	req, err := d.vkGetBufferMemReq2Locked(vkBuf)
	if err != nil {
		d.devFn.destroyBuffer(d.device, vkBuf)
		d.recordFault(err)
		return nil, err
	}
	blk, res, err := d.memAlloc.alloc(req, policy, memKindBuffer)
	if err != nil {
		d.devFn.destroyBuffer(d.device, vkBuf)
		d.recordVKResult("vkAllocateMemory", res)
		return nil, err
	}
	if res := d.devFn.bindBufferMemory(d.device, vkBuf, blk.mem, blk.offset); res != vkSuccess {
		d.devFn.destroyBuffer(d.device, vkBuf)
		d.memAlloc.free(blk)
		d.recordVKResult("vkBindBufferMemory", res)
		return nil, fmt.Errorf("vulkannative: vkBindBufferMemory: VkResult %d", res)
	}
	return &bufferRes{
		vkBuf: vkBuf,
		block: blk,
		size:  logicalSize,
		usage: webUsage,
		refs:  1,
	}, nil
}

func (d *Device) createImageInternalLocked(width, height, vkFmt uint32, vkUsage uint32, webFmt webgpu.TextureFormat, bpp uint64, webUsage webgpu.TextureUsage) (*imageRes, error) {
	vkImg, res, err := d.vkCreateOptimalImageLocked(width, height, vkFmt, vkUsage)
	if err != nil {
		d.recordVKResult("vkCreateImage", res)
		return nil, err
	}
	req, err := d.vkGetImageMemReq2Locked(vkImg)
	if err != nil {
		d.devFn.destroyImage(d.device, vkImg)
		d.recordFault(err)
		return nil, err
	}
	blk, res, err := d.memAlloc.alloc(req, memPolicyDeviceLocal, memKindOptimalImage)
	if err != nil {
		d.devFn.destroyImage(d.device, vkImg)
		d.recordVKResult("vkAllocateMemory", res)
		return nil, err
	}
	if res := d.devFn.bindImageMemory(d.device, vkImg, blk.mem, blk.offset); res != vkSuccess {
		d.devFn.destroyImage(d.device, vkImg)
		d.memAlloc.free(blk)
		d.recordVKResult("vkBindImageMemory", res)
		return nil, fmt.Errorf("vulkannative: vkBindImageMemory: VkResult %d", res)
	}
	return &imageRes{
		vkImg:        vkImg,
		block:        blk,
		width:        width,
		height:       height,
		format:       webFmt,
		vkFormat:     vkFmt,
		bpp:          bpp,
		usage:        webUsage,
		steadyLayout: steadyLayoutForUsage(webUsage),
		execLayout:   vkImageLayoutUndefined,
		refs:         1,
	}, nil
}

// CreateBuffer creates a Vulkan buffer backed by the pure-Go memory allocator.
func (d *Device) CreateBuffer(desc webgpu.BufferDescriptor) webgpu.Buffer {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reapCompletedLocked()
	if d.unusableLocked() {
		return 0
	}
	if desc.Usage == 0 || desc.Usage&^allBufferUsageMask != 0 {
		d.failValidation("CreateBuffer invalid usage %#x", uint64(desc.Usage))
		return 0
	}
	if d.limits.maxMemoryAllocationSize > 0 && desc.Size > d.limits.maxMemoryAllocationSize {
		d.failValidation("CreateBuffer size %d exceeds maxMemoryAllocationSize %d", desc.Size, d.limits.maxMemoryAllocationSize)
		return 0
	}
	allocSize := desc.Size
	if allocSize == 0 {
		allocSize = 4
	}
	buf, err := d.createBufferInternalLocked(allocSize, toVKBufferUsage(desc.Usage), bufferMemPolicy(desc.Usage), desc.Size, desc.Usage)
	if err != nil {
		return 0
	}
	return webgpu.Buffer(d.registerLocked(buf))
}

// CreateTexture creates a 2D single-mip optimal-tiled Vulkan image.
func (d *Device) CreateTexture(desc webgpu.TextureDescriptor) webgpu.Texture {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reapCompletedLocked()
	if d.unusableLocked() {
		return 0
	}
	if desc.Usage == 0 || desc.Usage&^allTextureUsageMask != 0 {
		d.failValidation("CreateTexture invalid usage %#x", uint64(desc.Usage))
		return 0
	}
	if desc.Size.Width == 0 || desc.Size.Height == 0 || desc.Size.DepthOrArrayLayers != 1 {
		d.failValidation("CreateTexture invalid extent %+v", desc.Size)
		return 0
	}
	if maxDim := d.limits.maxImageDimension2D; maxDim > 0 && (desc.Size.Width > maxDim || desc.Size.Height > maxDim) {
		d.failValidation("CreateTexture extent %dx%d exceeds maxImageDimension2D %d", desc.Size.Width, desc.Size.Height, maxDim)
		return 0
	}
	if desc.Usage&webgpu.TextureUsageRenderAttachment != 0 {
		if desc.Format == webgpu.TextureFormatRGBA32Float {
			d.failValidation("CreateTexture RGBA32Float cannot have RenderAttachment usage")
			return 0
		}
		if (d.limits.maxFramebufferWidth > 0 && desc.Size.Width > d.limits.maxFramebufferWidth) ||
			(d.limits.maxFramebufferHeight > 0 && desc.Size.Height > d.limits.maxFramebufferHeight) {
			d.failValidation("CreateTexture render target %dx%d exceeds maxFramebuffer %dx%d",
				desc.Size.Width, desc.Size.Height, d.limits.maxFramebufferWidth, d.limits.maxFramebufferHeight)
			return 0
		}
	}
	if desc.Format == webgpu.TextureFormatRGBA16Float && !d.supportsRGBA16Float {
		return 0
	}
	vkFmt, bpp, ok := toVKTextureFormat(desc.Format)
	if !ok {
		d.failValidation("CreateTexture unsupported format %d", desc.Format)
		return 0
	}
	img, err := d.createImageInternalLocked(desc.Size.Width, desc.Size.Height, vkFmt, toVKImageUsage(desc.Usage), desc.Format, bpp, desc.Usage)
	if err != nil {
		return 0
	}
	return webgpu.Texture(d.registerLocked(img))
}

func (d *Device) validateLiveTextureLocked(op string, tex *imageRes) bool {
	if tex == nil || tex.detached || tex.vkImg == 0 {
		d.failValidation("%s texture is detached or destroyed", op)
		return false
	}
	return true
}

func (d *Device) validateLiveTextureViewLocked(op string, tv *imageViewRes) bool {
	if tv == nil || tv.vkView == 0 || tv.tex == nil || tv.tex.detached || tv.tex.vkImg == 0 {
		d.failValidation("%s texture view is detached or destroyed", op)
		return false
	}
	return true
}

// CreateTextureView creates a 2D color image view retaining the parent texture.
func (d *Device) CreateTextureView(texture webgpu.Texture) webgpu.TextureView {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	tex, ok := lookup[*imageRes](d, uint64(texture), "CreateTextureView")
	if !ok {
		return 0
	}
	if !d.validateLiveTextureLocked("CreateTextureView", tex) {
		return 0
	}
	var bundle *swapchainBundle
	if tex.isSwapchain {
		if tex.swapchainBundle == nil {
			d.failValidation("CreateTextureView swapchain texture has no active bundle")
			return 0
		}
		bundle = tex.swapchainBundle
	}
	view, res, err := d.vkCreateImageViewLocked(tex.vkImg, tex.vkFormat)
	if err != nil {
		d.recordVKResult("vkCreateImageView", res)
		return 0
	}
	d.retainRefLocked(tex)
	tv := &imageViewRes{vkView: view, tex: tex, swapchainBundle: bundle, refs: 1}
	if bundle != nil {
		bundle.views[tv] = struct{}{}
	}
	return webgpu.TextureView(d.registerLocked(tv))
}

// CreateSampler creates a clamp-to-edge nearest-mip Vulkan sampler.
func (d *Device) CreateSampler(desc webgpu.SamplerDescriptor) webgpu.Sampler {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	filter := vkFilterLinear
	if desc.Nearest {
		filter = vkFilterNearest
	}
	samp, res, err := d.vkCreateSamplerLocked(filter)
	if err != nil {
		d.recordVKResult("vkCreateSampler", res)
		return 0
	}
	return webgpu.Sampler(d.registerLocked(&samplerRes{vkSampler: samp, refs: 1}))
}

// CreateShaderModule validates WGSL against the precompiled SPIR-V digest table
// without keeping any persistent native VkShaderModule alive.
func (d *Device) CreateShaderModule(desc webgpu.ShaderModuleDescriptor) webgpu.ShaderModule {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	spec, err := lookupPrecompiledShader(desc.Code)
	if err != nil {
		d.recordFault(err)
		return 0
	}
	return webgpu.ShaderModule(d.registerLocked(&shaderModuleRes{spec: spec}))
}

func (d *Device) validateBGLEntriesLocked(entries []webgpu.BindGroupLayoutEntry) bool {
	for i, e := range entries {
		for _, dup := range entries[i+1:] {
			if e.Binding == dup.Binding {
				d.failValidation("bind group layout has duplicate binding %d", e.Binding)
				return false
			}
		}
		if e.Visibility&^(webgpu.ShaderStageVertex|webgpu.ShaderStageFragment) != 0 {
			d.failValidation("bind group layout entry %d has invalid visibility %#x", e.Binding, uint64(e.Visibility))
			return false
		}
		kinds, ok := countBindingKinds(e)
		if !ok || kinds != 1 {
			d.failValidation("bind group layout entry %d must specify exactly one valid binding kind", e.Binding)
			return false
		}
	}
	return true
}

func countBindingKinds(e webgpu.BindGroupLayoutEntry) (int, bool) {
	kinds := 0
	switch e.Buffer {
	case webgpu.BufferBindingNone:
	case webgpu.BufferBindingUniform, webgpu.BufferBindingReadOnlyStorage:
		kinds++
	default:
		return 0, false
	}
	switch e.TextureSample {
	case webgpu.TextureSampleNone:
	case webgpu.TextureSampleFloat, webgpu.TextureSampleUnfilterableFloat:
		kinds++
	default:
		return 0, false
	}
	switch e.Sampler {
	case webgpu.SamplerBindingNone:
	case webgpu.SamplerBindingFiltering:
		kinds++
	default:
		return 0, false
	}
	return kinds, true
}

// CreateBindGroupLayout creates a Vulkan descriptor set layout.
func (d *Device) CreateBindGroupLayout(desc webgpu.BindGroupLayoutDescriptor) webgpu.BindGroupLayout {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	if desc.EntryCount > uint32(len(desc.Entries)) {
		d.failValidation("bind group layout has %d entries (max %d)", desc.EntryCount, len(desc.Entries))
		return 0
	}
	entries := slices.Clone(desc.Entries[:desc.EntryCount])
	if !d.validateBGLEntriesLocked(entries) {
		return 0
	}
	layout, res, err := d.vkCreateDescriptorSetLayoutLocked(entries)
	if err != nil {
		d.recordVKResult("vkCreateDescriptorSetLayout", res)
		return 0
	}
	return webgpu.BindGroupLayout(d.registerLocked(&bindGroupLayoutRes{
		vkLayout: layout,
		entries:  entries,
		refs:     1,
	}))
}

// CreatePipelineLayout creates a Vulkan pipeline layout retaining its set layouts.
func (d *Device) CreatePipelineLayout(desc webgpu.PipelineLayoutDescriptor) webgpu.PipelineLayout {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	if desc.BindGroupLayoutCount > uint32(len(desc.BindGroupLayouts)) {
		d.failValidation("pipeline layout has %d bind group layouts (max %d)", desc.BindGroupLayoutCount, len(desc.BindGroupLayouts))
		return 0
	}
	groups := make([]*bindGroupLayoutRes, desc.BindGroupLayoutCount)
	vkSets := make([]uint64, desc.BindGroupLayoutCount)
	for i := range groups {
		g, ok := lookup[*bindGroupLayoutRes](d, uint64(desc.BindGroupLayouts[i]), "CreatePipelineLayout")
		if !ok {
			return 0
		}
		groups[i] = g
		vkSets[i] = g.vkLayout
	}
	pl, res, err := d.vkCreatePipelineLayoutLocked(vkSets)
	if err != nil {
		d.recordVKResult("vkCreatePipelineLayout", res)
		return 0
	}
	for _, g := range groups {
		d.retainRefLocked(g)
	}
	return webgpu.PipelineLayout(d.registerLocked(&pipelineLayoutRes{
		vkLayout: pl,
		groups:   groups,
		refs:     1,
	}))
}

func (d *Device) resolveBindGroupEntryLocked(le webgpu.BindGroupLayoutEntry, e webgpu.BindGroupEntry) (boundEntry, bool) {
	if boolInt(e.Buffer != 0)+boolInt(e.TextureView != 0)+boolInt(e.Sampler != 0) != 1 {
		d.failValidation("CreateBindGroup binding %d must specify exactly one resource", e.Binding)
		return boundEntry{}, false
	}
	be := boundEntry{binding: e.Binding, visibility: le.Visibility}
	switch {
	case le.Buffer != webgpu.BufferBindingNone:
		buf, ok := lookup[*bufferRes](d, uint64(e.Buffer), "CreateBindGroup")
		if !ok {
			return boundEntry{}, false
		}
		if !d.validateBindGroupBufferLocked(le.Buffer, buf, e.Binding, e.Offset, e.Size) {
			return boundEntry{}, false
		}
		boundSize, rok := d.validateBufferRangeLocked("CreateBindGroup", buf.size, e.Offset, e.Size, false)
		if !rok {
			return boundEntry{}, false
		}
		maxRange := d.limits.maxUniformBufferRange
		if le.Buffer == webgpu.BufferBindingReadOnlyStorage {
			maxRange = d.limits.maxStorageBufferRange
		}
		if maxRange > 0 && boundSize > uint64(maxRange) {
			d.failValidation("CreateBindGroup binding %d range %d exceeds device max %d", e.Binding, boundSize, maxRange)
			return boundEntry{}, false
		}
		be.kind, be.buf, be.offset, be.size = bindingBuffer, buf, e.Offset, boundSize
		return be, true

	case le.TextureSample != webgpu.TextureSampleNone:
		tv, ok := lookup[*imageViewRes](d, uint64(e.TextureView), "CreateBindGroup")
		if !ok {
			return boundEntry{}, false
		}
		if !d.validateLiveTextureViewLocked("CreateBindGroup", tv) {
			return boundEntry{}, false
		}
		if tv.tex.usage&webgpu.TextureUsageTextureBinding == 0 {
			d.failValidation("CreateBindGroup binding %d texture lacks TextureUsageTextureBinding", e.Binding)
			return boundEntry{}, false
		}
		if le.TextureSample == webgpu.TextureSampleFloat && tv.tex.format == webgpu.TextureFormatRGBA32Float {
			d.failValidation("CreateBindGroup binding %d RGBA32Float requires unfilterable float sampling", e.Binding)
			return boundEntry{}, false
		}
		be.kind, be.view = bindingTexture, tv
		return be, true

	default:
		samp, ok := lookup[*samplerRes](d, uint64(e.Sampler), "CreateBindGroup")
		if !ok {
			return boundEntry{}, false
		}
		be.kind, be.sampler = bindingSampler, samp
		return be, true
	}
}

func (d *Device) validateBindGroupBufferLocked(kind webgpu.BufferBindingType, buf *bufferRes, binding uint32, offset, _ uint64) bool {
	if buf.mappedCount > 0 {
		d.failValidation("CreateBindGroup binding %d buffer is currently mapped", binding)
		return false
	}
	wantUsage := webgpu.BufferUsageUniform
	minLimit := d.limits.minUniformBufferOffsetAlignment
	if kind == webgpu.BufferBindingReadOnlyStorage {
		wantUsage = webgpu.BufferUsageStorage
		minLimit = d.limits.minStorageBufferOffsetAlignment
	}
	if buf.usage&wantUsage == 0 {
		d.failValidation("CreateBindGroup binding %d missing required buffer usage %#x", binding, uint64(wantUsage))
		return false
	}
	if minLimit == 0 {
		minLimit = 1
	}
	align, ok := lcmChecked(256, minLimit)
	if !ok || offset%align != 0 {
		d.failValidation("CreateBindGroup binding %d offset %d must be aligned to %d", binding, offset, align)
		return false
	}
	return true
}

// CreateBindGroup allocates and writes a Vulkan descriptor set, expanding the
// device's descriptor pool list at most once per call on pool exhaustion.
func (d *Device) CreateBindGroup(desc webgpu.BindGroupDescriptor) webgpu.BindGroup {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reapCompletedLocked()
	if d.unusableLocked() {
		return 0
	}
	layout, ok := lookup[*bindGroupLayoutRes](d, uint64(desc.Layout), "CreateBindGroup")
	if !ok {
		return 0
	}
	if desc.EntryCount > uint32(len(desc.Entries)) || int(desc.EntryCount) != len(layout.entries) {
		d.failValidation("CreateBindGroup entry count %d does not match layout (%d)", desc.EntryCount, len(layout.entries))
		return 0
	}

	entries := desc.Entries[:desc.EntryCount]
	resolved := make([]boundEntry, 0, len(entries))
	for i, e := range entries {
		for _, dup := range entries[i+1:] {
			if e.Binding == dup.Binding {
				d.failValidation("CreateBindGroup duplicate binding %d", e.Binding)
				return 0
			}
		}
		leIdx := slices.IndexFunc(layout.entries, func(le webgpu.BindGroupLayoutEntry) bool { return le.Binding == e.Binding })
		if leIdx < 0 {
			d.failValidation("CreateBindGroup binding %d not present in layout", e.Binding)
			return 0
		}
		be, ok := d.resolveBindGroupEntryLocked(layout.entries[leIdx], e)
		if !ok {
			return 0
		}
		resolved = append(resolved, be)
	}

	vkSet, pool, res, err := d.allocDescriptorSetLocked(layout.vkLayout)
	if err != nil {
		d.recordVKResult("vkAllocateDescriptorSets", res)
		return 0
	}
	if len(resolved) > 0 {
		if err := d.vkUpdateBindGroupDescriptorsLocked(vkSet, layout.entries, resolved); err != nil {
			d.vkFreeOneDescriptorSetLocked(pool.vkPool, vkSet)
			d.recordFault(err)
			return 0
		}
	}

	d.retainRefLocked(layout)
	for i := range resolved {
		d.retainBoundEntryLocked(&resolved[i])
	}
	return webgpu.BindGroup(d.registerLocked(&bindGroupRes{
		vkSet:   vkSet,
		pool:    pool,
		layout:  layout,
		entries: resolved,
		refs:    1,
	}))
}

func (d *Device) retainBoundEntryLocked(e *boundEntry) {
	if e.buf != nil {
		d.retainRefLocked(e.buf)
	}
	if e.view != nil {
		d.retainRefLocked(e.view)
	}
	if e.sampler != nil {
		d.retainRefLocked(e.sampler)
	}
}

func (d *Device) validatePipelineVertexInputLocked(desc webgpu.RenderPipelineDescriptor) bool {
	if desc.ArrayStride == 0 || desc.ArrayStride%4 != 0 || desc.ArrayStride > math.MaxUint32 {
		d.failValidation("CreateRenderPipeline invalid array stride %d", desc.ArrayStride)
		return false
	}
	if maxStride := d.limits.maxVertexInputBindingStride; maxStride > 0 && desc.ArrayStride > uint64(maxStride) {
		d.failValidation("CreateRenderPipeline array stride %d exceeds device max %d", desc.ArrayStride, maxStride)
		return false
	}
	maxLoc := uint32(31)
	if maxAttr := d.limits.maxVertexInputAttributes; maxAttr > 0 && maxAttr < maxLoc {
		maxLoc = maxAttr
	}
	var seenLoc [32]bool
	for _, a := range desc.Attributes {
		if a.ShaderLocation >= maxLoc || seenLoc[a.ShaderLocation] || a.Offset%4 != 0 || desc.ArrayStride < 16 || a.Offset > desc.ArrayStride-16 || a.Offset > math.MaxUint32 {
			d.failValidation("CreateRenderPipeline invalid attribute loc=%d offset=%d stride=%d", a.ShaderLocation, a.Offset, desc.ArrayStride)
			return false
		}
		if maxOff := d.limits.maxVertexInputAttributeOffset; maxOff > 0 && a.Offset > uint64(maxOff) {
			d.failValidation("CreateRenderPipeline attribute offset %d exceeds device max %d", a.Offset, maxOff)
			return false
		}
		seenLoc[a.ShaderLocation] = true
	}
	return true
}

// CreateRenderPipeline validates pipeline state, compiles transient SPIR-V
// shader modules, creates a Vulkan graphics pipeline, and immediately destroys
// the temporary shader modules.
func (d *Device) CreateRenderPipeline(desc webgpu.RenderPipelineDescriptor) webgpu.RenderPipeline {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	shader, ok := lookup[*shaderModuleRes](d, uint64(desc.Module), "CreateRenderPipeline")
	if !ok {
		return 0
	}
	if desc.Layout == 0 {
		d.failValidation("CreateRenderPipeline requires explicit PipelineLayout")
		return 0
	}
	layout, ok := lookup[*pipelineLayoutRes](d, uint64(desc.Layout), "CreateRenderPipeline")
	if !ok {
		return 0
	}
	activeBindings, ok := shader.spec.activeBindings(desc.VertexEntry, desc.FragmentEntry)
	if !ok {
		d.failValidation("CreateRenderPipeline unknown entry points (%q, %q)", desc.VertexEntry, desc.FragmentEntry)
		return 0
	}
	if err := validateLayoutForBindings(layout.groups, activeBindings); err != nil {
		d.failValidation("%v", err)
		return 0
	}
	if desc.Format == webgpu.TextureFormatRGBA32Float {
		d.failValidation("CreateRenderPipeline RGBA32Float is not a supported render target format")
		return 0
	}
	if desc.Format == webgpu.TextureFormatRGBA16Float && !d.supportsRGBA16Float {
		return 0
	}
	vkFmt, _, ok := toVKTextureFormat(desc.Format)
	if !ok {
		d.failValidation("CreateRenderPipeline unsupported color format %d", desc.Format)
		return 0
	}
	srcRGB, ok := toVKBlendFactor(desc.SourceFactor)
	if !ok {
		d.failValidation("CreateRenderPipeline unsupported blend factor %d", desc.SourceFactor)
		return 0
	}
	if desc.WriteMask&^webgpu.ColorWriteAll != 0 {
		d.failValidation("CreateRenderPipeline invalid write mask %#x", uint64(desc.WriteMask))
		return 0
	}
	needsVBuf := desc.ArrayStride > 0 || len(desc.Attributes) > 0
	if needsVBuf && !d.validatePipelineVertexInputLocked(desc) {
		return 0
	}

	vsWords, vsOK := shader.spec.spirvWords(webgpu.ShaderStageVertex, desc.VertexEntry)
	fsWords, fsOK := shader.spec.spirvWords(webgpu.ShaderStageFragment, desc.FragmentEntry)
	if !vsOK || !fsOK {
		d.failValidation("CreateRenderPipeline missing SPIR-V for (%q, %q)", desc.VertexEntry, desc.FragmentEntry)
		return 0
	}
	rpTemplate := d.renderPasses[renderPassKey{format: vkFmt, finalLayout: vkImageLayoutShaderReadOnlyOptimal}]
	if rpTemplate == 0 {
		d.failValidation("CreateRenderPipeline missing render pass template for format %d", desc.Format)
		return 0
	}

	vsMod, res, err := d.vkCreateShaderModuleLocked(vsWords)
	if err != nil {
		d.recordVKResult("vkCreateShaderModule(vs)", res)
		return 0
	}
	defer d.devFn.destroyShaderModule(d.device, vsMod)

	fsMod, res, err := d.vkCreateShaderModuleLocked(fsWords)
	if err != nil {
		d.recordVKResult("vkCreateShaderModule(fs)", res)
		return 0
	}
	defer d.devFn.destroyShaderModule(d.device, fsMod)

	vkPipe, res, err := d.vkCreateGraphicsPipelineLocked(desc, vsMod, fsMod, layout.vkLayout, rpTemplate, srcRGB, needsVBuf)
	if err != nil {
		d.recordVKResult("vkCreateGraphicsPipelines", res)
		return 0
	}

	d.retainRefLocked(layout)
	return webgpu.RenderPipeline(d.registerLocked(&pipelineRes{
		vkPipe:            vkPipe,
		layout:            layout,
		bindings:          activeBindings,
		arrayStride:       desc.ArrayStride,
		needsVertexBuffer: needsVBuf,
		maxVertexEnd:      shader.spec.maxVertexEnd,
		colorFormat:       desc.Format,
		refs:              1,
	}))
}

func validateLayoutForBindings(groups []*bindGroupLayoutRes, targets []vkBindingTarget) error {
	for _, target := range targets {
		if int(target.group) >= len(groups) {
			return fmt.Errorf("CreateRenderPipeline layout missing @group(%d) for @binding(%d)", target.group, target.binding)
		}
		entries := groups[target.group].entries
		idx := slices.IndexFunc(entries, func(e webgpu.BindGroupLayoutEntry) bool { return e.Binding == target.binding })
		if idx < 0 {
			return fmt.Errorf("CreateRenderPipeline layout missing @group(%d) @binding(%d)", target.group, target.binding)
		}
		if err := validateLayoutEntryForTarget(entries[idx], target); err != nil {
			return err
		}
	}
	return nil
}

func validateLayoutEntryForTarget(got webgpu.BindGroupLayoutEntry, target vkBindingTarget) error {
	if layoutEntryKind(got) != target.kind {
		return fmt.Errorf("CreateRenderPipeline @group(%d) @binding(%d) kind mismatch with shader", target.group, target.binding)
	}
	if target.bufferType != webgpu.BufferBindingNone && got.Buffer != target.bufferType {
		return fmt.Errorf("CreateRenderPipeline @group(%d) @binding(%d) buffer binding type mismatch", target.group, target.binding)
	}
	if target.textureSample != webgpu.TextureSampleNone {
		texOK := got.TextureSample == target.textureSample ||
			(target.textureSample == webgpu.TextureSampleUnfilterableFloat && got.TextureSample == webgpu.TextureSampleFloat)
		if !texOK {
			return fmt.Errorf("CreateRenderPipeline @group(%d) @binding(%d) texture sample type mismatch", target.group, target.binding)
		}
	}
	if target.samplerType != webgpu.SamplerBindingNone && got.Sampler != target.samplerType {
		return fmt.Errorf("CreateRenderPipeline @group(%d) @binding(%d) sampler binding type mismatch", target.group, target.binding)
	}
	if got.Visibility&target.stages != target.stages {
		return fmt.Errorf("CreateRenderPipeline @group(%d) @binding(%d) visibility %#x missing shader stage %#x",
			target.group, target.binding, uint64(got.Visibility), uint64(target.stages))
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ReleaseBuffer drops only the caller's handle ownership. All Release*
// methods share this contract: underlying Vulkan resources stay alive until
// all parent DAG and in-flight references drop.
func (d *Device) ReleaseBuffer(h webgpu.Buffer)           { releaseTyped[*bufferRes](d, uint64(h)) }
func (d *Device) ReleaseTexture(h webgpu.Texture)         { d.releaseTextureHandle(h) }
func (d *Device) ReleaseTextureView(h webgpu.TextureView) { releaseTyped[*imageViewRes](d, uint64(h)) }
func (d *Device) ReleaseSampler(h webgpu.Sampler)         { releaseTyped[*samplerRes](d, uint64(h)) }
func (d *Device) ReleaseShaderModule(h webgpu.ShaderModule) {
	releaseTyped[*shaderModuleRes](d, uint64(h))
}
func (d *Device) ReleaseRenderPipeline(h webgpu.RenderPipeline) {
	releaseTyped[*pipelineRes](d, uint64(h))
}
func (d *Device) ReleaseBindGroupLayout(h webgpu.BindGroupLayout) {
	releaseTyped[*bindGroupLayoutRes](d, uint64(h))
}
func (d *Device) ReleasePipelineLayout(h webgpu.PipelineLayout) {
	releaseTyped[*pipelineLayoutRes](d, uint64(h))
}
func (d *Device) ReleaseBindGroup(h webgpu.BindGroup) { releaseTyped[*bindGroupRes](d, uint64(h)) }
func (d *Device) ReleaseCommandEncoder(h webgpu.CommandEncoder) {
	releaseTyped[*encoderRes](d, uint64(h))
}
func (d *Device) ReleaseCommandBuffer(h webgpu.CommandBuffer) {
	releaseTyped[*cmdBufRes](d, uint64(h))
}

func (d *Device) allocDescriptorSetLocked(vkLayout uint64) (uint64, *descPoolChunk, int32, error) {
	for _, chunk := range d.descPools {
		set, res := d.vkAllocOneDescriptorSetLocked(chunk.vkPool, vkLayout)
		if res == vkSuccess {
			return set, chunk, vkSuccess, nil
		}
		if res != vkErrorOutOfPoolMemory && res != vkErrorFragmentedPool {
			return 0, nil, res, fmt.Errorf("vulkannative: vkAllocateDescriptorSets: VkResult %d", res)
		}
	}
	// Expand at most one new pool chunk and retry once.
	chunk, res, err := d.vkCreateDescPoolChunkLocked()
	if err != nil {
		return 0, nil, res, err
	}
	d.descPools = append(d.descPools, chunk)
	set, res := d.vkAllocOneDescriptorSetLocked(chunk.vkPool, vkLayout)
	if res != vkSuccess {
		return 0, nil, res, fmt.Errorf("vulkannative: vkAllocateDescriptorSets(new pool): VkResult %d", res)
	}
	return set, chunk, vkSuccess, nil
}

func (d *Device) destroyDescPoolsLocked() {
	for i, chunk := range d.descPools {
		d.descPools[i] = nil
		if chunk != nil && chunk.vkPool != 0 && d.devFn != nil && d.device != 0 {
			d.devFn.destroyDescriptorPool(d.device, chunk.vkPool)
			chunk.vkPool = 0
		}
	}
	d.descPools = nil
}

func (d *Device) getOrCreateFramebufferLocked(view uint64, format, finalLayout, width, height uint32) (uint64, int32, error) {
	key := fbKey{view: view, format: format, finalLayout: finalLayout, width: width, height: height}
	if fb, ok := d.framebufferCache[key]; ok {
		return fb, vkSuccess, nil
	}
	rp := d.renderPasses[renderPassKey{format: format, finalLayout: finalLayout}]
	if rp == 0 {
		return 0, vkErrorUnknown, fmt.Errorf("vulkannative: missing render pass template (fmt=%d, layout=%d)", format, finalLayout)
	}
	fb, res, err := d.vkCreateFramebufferLocked(rp, view, width, height)
	if err != nil {
		return 0, res, err
	}
	d.framebufferCache[key] = fb
	return fb, vkSuccess, nil
}

func (d *Device) destroyFramebuffersForViewLocked(view uint64) {
	for key, fb := range d.framebufferCache {
		if key.view != view {
			continue
		}
		delete(d.framebufferCache, key)
		if fb != 0 && d.hasNativeDeviceLocked() {
			d.devFn.destroyFramebuffer(d.device, fb)
		}
	}
}

func (d *Device) destroyAllFramebuffersLocked() {
	for key, fb := range d.framebufferCache {
		delete(d.framebufferCache, key)
		if fb != 0 && d.hasNativeDeviceLocked() {
			d.devFn.destroyFramebuffer(d.device, fb)
		}
	}
}

func (d *Device) vkCreateBufferLocked(size uint64, usage uint32) (uint64, int32, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkBufferCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*info = vkBufferCreateInfo{
		sType:       vkStructureTypeBufferCreateInfo,
		size:        size,
		usage:       usage,
		sharingMode: vkSharingModeExclusive,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createBuffer(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreateBuffer: VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

func (d *Device) vkGetBufferMemReq2Locked(buf uint64) (memRequirements, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkBufferMemoryRequirementsInfo2](d.scratch)
	if err != nil {
		return memRequirements{}, err
	}
	*info = vkBufferMemoryRequirementsInfo2{
		sType:  vkStructureTypeBufferMemoryRequirementsInfo2,
		buffer: buf,
	}
	ded, dedAddr, err := allocStruct[vkMemoryDedicatedRequirements](d.scratch)
	if err != nil {
		return memRequirements{}, err
	}
	*ded = vkMemoryDedicatedRequirements{sType: vkStructureTypeMemoryDedicatedRequirements}
	req2, req2Addr, err := allocStruct[vkMemoryRequirements2](d.scratch)
	if err != nil {
		return memRequirements{}, err
	}
	*req2 = vkMemoryRequirements2{sType: vkStructureTypeMemoryRequirements2, pNext: dedAddr}
	d.devFn.getBufferMemoryRequirements2(d.device, infoAddr, req2Addr)
	return memRequirements{
		size:              req2.memoryRequirements.size,
		alignment:         req2.memoryRequirements.alignment,
		memoryTypeBits:    req2.memoryRequirements.memoryTypeBits,
		prefersDedicated:  ded.prefersDedicatedAllocation == vkTrue,
		requiresDedicated: ded.requiresDedicatedAllocation == vkTrue,
		dedicatedBuffer:   buf,
	}, nil
}

func (d *Device) vkCreateOptimalImageLocked(width, height, format, usage uint32) (uint64, int32, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkImageCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	// Lock tiling to VK_IMAGE_TILING_OPTIMAL so images placed in memKindOptimalImage
	// never alias linear tiling granularity requirements.
	*info = vkImageCreateInfo{
		sType:         vkStructureTypeImageCreateInfo,
		imageType:     vkImageType2D,
		format:        format,
		extent:        vkExtent3D{width: width, height: height, depth: 1},
		mipLevels:     1,
		arrayLayers:   1,
		samples:       vkSampleCount1Bit,
		tiling:        vkImageTilingOptimal,
		usage:         usage,
		sharingMode:   vkSharingModeExclusive,
		initialLayout: vkImageLayoutUndefined,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createImage(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreateImage: VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

func (d *Device) vkGetImageMemReq2Locked(img uint64) (memRequirements, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkImageMemoryRequirementsInfo2](d.scratch)
	if err != nil {
		return memRequirements{}, err
	}
	*info = vkImageMemoryRequirementsInfo2{sType: vkStructureTypeImageMemoryRequirementsInfo2, image: img}
	ded, dedAddr, err := allocStruct[vkMemoryDedicatedRequirements](d.scratch)
	if err != nil {
		return memRequirements{}, err
	}
	*ded = vkMemoryDedicatedRequirements{sType: vkStructureTypeMemoryDedicatedRequirements}
	req2, req2Addr, err := allocStruct[vkMemoryRequirements2](d.scratch)
	if err != nil {
		return memRequirements{}, err
	}
	*req2 = vkMemoryRequirements2{sType: vkStructureTypeMemoryRequirements2, pNext: dedAddr}
	d.devFn.getImageMemoryRequirements2(d.device, infoAddr, req2Addr)
	return memRequirements{
		size:              req2.memoryRequirements.size,
		alignment:         req2.memoryRequirements.alignment,
		memoryTypeBits:    req2.memoryRequirements.memoryTypeBits,
		prefersDedicated:  ded.prefersDedicatedAllocation == vkTrue,
		requiresDedicated: ded.requiresDedicatedAllocation == vkTrue,
		dedicatedImage:    img,
	}, nil
}

func (d *Device) vkCreateImageViewLocked(img uint64, format uint32) (uint64, int32, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkImageViewCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*info = vkImageViewCreateInfo{
		sType:    vkStructureTypeImageViewCreateInfo,
		image:    img,
		viewType: vkImageViewType2D,
		format:   format,
		components: vkComponentMapping{
			r: vkComponentSwizzleIdentity,
			g: vkComponentSwizzleIdentity,
			b: vkComponentSwizzleIdentity,
			a: vkComponentSwizzleIdentity,
		},
		subresourceRange: vkImageSubresourceRange{
			aspectMask:     vkImageAspectColorBit,
			baseMipLevel:   0,
			levelCount:     1,
			baseArrayLayer: 0,
			layerCount:     1,
		},
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createImageView(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreateImageView: VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

func (d *Device) vkCreateSamplerLocked(filter uint32) (uint64, int32, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkSamplerCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*info = vkSamplerCreateInfo{
		sType:        vkStructureTypeSamplerCreateInfo,
		magFilter:    filter,
		minFilter:    filter,
		mipmapMode:   vkSamplerMipmapModeNearest,
		addressModeU: vkSamplerAddressModeClampToEdge,
		addressModeV: vkSamplerAddressModeClampToEdge,
		addressModeW: vkSamplerAddressModeClampToEdge,
		borderColor:  vkBorderColorFloatTransparentBlack,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createSampler(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreateSampler: VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

func (d *Device) vkCreateDescriptorSetLayoutLocked(entries []webgpu.BindGroupLayoutEntry) (uint64, int32, error) {
	defer d.scratch.reset()
	var bindingsAddr uintptr
	if len(entries) > 0 {
		bindings, addr, err := allocSlice[vkDescriptorSetLayoutBinding](d.scratch, len(entries))
		if err != nil {
			return 0, vkErrorOutOfHostMemory, err
		}
		bindingsAddr = addr
		for i, e := range entries {
			bindings[i] = vkDescriptorSetLayoutBinding{
				binding:         e.Binding,
				descriptorType:  toVKDescriptorType(e),
				descriptorCount: 1,
				stageFlags:      toVKShaderStages(e.Visibility),
			}
		}
	}
	info, infoAddr, err := allocStruct[vkDescriptorSetLayoutCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*info = vkDescriptorSetLayoutCreateInfo{
		sType:        vkStructureTypeDescriptorSetLayoutCreateInfo,
		bindingCount: uint32(len(entries)),
		pBindings:    bindingsAddr,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createDescriptorSetLayout(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreateDescriptorSetLayout: VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

func (d *Device) vkCreatePipelineLayoutLocked(setLayouts []uint64) (uint64, int32, error) {
	defer d.scratch.reset()
	var setsAddr uintptr
	if len(setLayouts) > 0 {
		cSets, addr, err := allocSlice[uint64](d.scratch, len(setLayouts))
		if err != nil {
			return 0, vkErrorOutOfHostMemory, err
		}
		copy(cSets, setLayouts)
		setsAddr = addr
	}
	info, infoAddr, err := allocStruct[vkPipelineLayoutCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*info = vkPipelineLayoutCreateInfo{
		sType:          vkStructureTypePipelineLayoutCreateInfo,
		setLayoutCount: uint32(len(setLayouts)),
		pSetLayouts:    setsAddr,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createPipelineLayout(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreatePipelineLayout: VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

func (d *Device) vkCreateDescPoolChunkLocked() (*descPoolChunk, int32, error) {
	defer d.scratch.reset()
	q := d.descQuota
	sizes, sizesAddr, err := allocSlice[vkDescriptorPoolSize](d.scratch, 4)
	if err != nil {
		return nil, vkErrorOutOfHostMemory, err
	}
	sizes[0] = vkDescriptorPoolSize{descriptorType: vkDescriptorTypeUniformBuffer, descriptorCount: max(q.uniformBuffers, 4)}
	sizes[1] = vkDescriptorPoolSize{descriptorType: vkDescriptorTypeStorageBuffer, descriptorCount: max(q.storageBuffers, 4)}
	sizes[2] = vkDescriptorPoolSize{descriptorType: vkDescriptorTypeSampledImage, descriptorCount: max(q.sampledImages, 4)}
	sizes[3] = vkDescriptorPoolSize{descriptorType: vkDescriptorTypeSampler, descriptorCount: max(q.samplers, 4)}
	info, infoAddr, err := allocStruct[vkDescriptorPoolCreateInfo](d.scratch)
	if err != nil {
		return nil, vkErrorOutOfHostMemory, err
	}
	*info = vkDescriptorPoolCreateInfo{
		sType:         vkStructureTypeDescriptorPoolCreateInfo,
		flags:         vkDescriptorPoolCreateFreeDescriptorSetBit,
		maxSets:       max(q.maxSets, 1),
		poolSizeCount: 4,
		pPoolSizes:    sizesAddr,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return nil, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createDescriptorPool(d.device, infoAddr, outAddr); res != vkSuccess {
		return nil, res, fmt.Errorf("vulkannative: vkCreateDescriptorPool: VkResult %d", res)
	}
	return &descPoolChunk{vkPool: *out}, vkSuccess, nil
}

func (d *Device) vkAllocOneDescriptorSetLocked(pool, setLayout uint64) (uint64, int32) {
	defer d.scratch.reset()
	layoutPtr, layoutAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory
	}
	*layoutPtr = setLayout
	info, infoAddr, err := allocStruct[vkDescriptorSetAllocateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory
	}
	*info = vkDescriptorSetAllocateInfo{
		sType:              vkStructureTypeDescriptorSetAllocateInfo,
		descriptorPool:     pool,
		descriptorSetCount: 1,
		pSetLayouts:        layoutAddr,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory
	}
	res := d.devFn.allocateDescriptorSets(d.device, infoAddr, outAddr)
	if res != vkSuccess {
		return 0, res
	}
	return *out, vkSuccess
}

func (d *Device) vkFreeOneDescriptorSetLocked(pool, set uint64) {
	defer d.scratch.reset()
	setPtr, setAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return
	}
	*setPtr = set
	res := d.devFn.freeDescriptorSets(d.device, pool, 1, setAddr)
	d.recordVKResult("vkFreeDescriptorSets", res)
}

func (d *Device) vkUpdateBindGroupDescriptorsLocked(vkSet uint64, layoutEntries []webgpu.BindGroupLayoutEntry, resolved []boundEntry) error {
	defer d.scratch.reset()
	writes, writesAddr, err := allocSlice[vkWriteDescriptorSet](d.scratch, len(resolved))
	if err != nil {
		return err
	}
	for i := range resolved {
		e := &resolved[i]
		leIdx := slices.IndexFunc(layoutEntries, func(le webgpu.BindGroupLayoutEntry) bool { return le.Binding == e.binding })
		descType := toVKDescriptorType(layoutEntries[leIdx])
		w := &writes[i]
		*w = vkWriteDescriptorSet{
			sType:           vkStructureTypeWriteDescriptorSet,
			dstSet:          vkSet,
			dstBinding:      e.binding,
			descriptorCount: 1,
			descriptorType:  descType,
		}
		if e.kind == bindingBuffer {
			bi, biAddr, err := allocStruct[vkDescriptorBufferInfo](d.scratch)
			if err != nil {
				return err
			}
			*bi = vkDescriptorBufferInfo{buffer: e.buf.vkBuf, offset: e.offset, rng: e.size}
			w.pBufferInfo = biAddr
			continue
		}
		ii, iiAddr, err := allocStruct[vkDescriptorImageInfo](d.scratch)
		if err != nil {
			return err
		}
		if e.kind == bindingTexture {
			*ii = vkDescriptorImageInfo{
				imageView:   e.view.vkView,
				imageLayout: vkImageLayoutShaderReadOnlyOptimal,
			}
		} else {
			*ii = vkDescriptorImageInfo{sampler: e.sampler.vkSampler}
		}
		w.pImageInfo = iiAddr
	}
	d.devFn.updateDescriptorSets(d.device, uint32(len(resolved)), writesAddr, 0, 0)
	return nil
}

func (d *Device) vkCreateFramebufferLocked(rp, view uint64, width, height uint32) (uint64, int32, error) {
	defer d.scratch.reset()
	attPtr, attAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*attPtr = view
	info, infoAddr, err := allocStruct[vkFramebufferCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*info = vkFramebufferCreateInfo{
		sType:           vkStructureTypeFramebufferCreateInfo,
		renderPass:      rp,
		attachmentCount: 1,
		pAttachments:    attAddr,
		width:           width,
		height:          height,
		layers:          1,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createFramebuffer(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreateFramebuffer: VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

func (d *Device) vkCreateShaderModuleLocked(words []uint32) (uint64, int32, error) {
	defer d.scratch.reset()
	cWords, cWordsAddr, err := allocSlice[uint32](d.scratch, len(words))
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	copy(cWords, words)
	info, infoAddr, err := allocStruct[vkShaderModuleCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*info = vkShaderModuleCreateInfo{
		sType:    vkStructureTypeShaderModuleCreateInfo,
		codeSize: uint64(len(words) * 4),
		pCode:    cWordsAddr,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createShaderModule(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreateShaderModule: VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

func (d *Device) vkCreateGraphicsPipelineLocked(
	desc webgpu.RenderPipelineDescriptor,
	vsMod, fsMod, vkLayout, rpTemplate uint64,
	srcRGB uint32,
	needsVBuf bool,
) (uint64, int32, error) {
	defer d.scratch.reset()
	vsNameAddr, err := d.scratch.writeCString(desc.VertexEntry)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	fsNameAddr, err := d.scratch.writeCString(desc.FragmentEntry)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	stages, stagesAddr, err := allocSlice[vkPipelineShaderStageCreateInfo](d.scratch, 2)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	stages[0] = vkPipelineShaderStageCreateInfo{sType: vkStructureTypePipelineShaderStageCreateInfo, stage: vkShaderStageVertexBit, module: vsMod, pName: vsNameAddr}
	stages[1] = vkPipelineShaderStageCreateInfo{sType: vkStructureTypePipelineShaderStageCreateInfo, stage: vkShaderStageFragmentBit, module: fsMod, pName: fsNameAddr}

	vertexInput, vertexInputAddr, err := allocStruct[vkPipelineVertexInputStateCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*vertexInput = vkPipelineVertexInputStateCreateInfo{sType: vkStructureTypePipelineVertexInputStateCreateInfo}
	if needsVBuf {
		binding, bindingAddr, err := allocStruct[vkVertexInputBindingDescription](d.scratch)
		if err != nil {
			return 0, vkErrorOutOfHostMemory, err
		}
		*binding = vkVertexInputBindingDescription{binding: 0, stride: uint32(desc.ArrayStride), inputRate: vkVertexInputRateInstance}
		attrs, attrsAddr, err := allocSlice[vkVertexInputAttributeDescription](d.scratch, len(desc.Attributes))
		if err != nil {
			return 0, vkErrorOutOfHostMemory, err
		}
		for i, a := range desc.Attributes {
			attrs[i] = vkVertexInputAttributeDescription{location: a.ShaderLocation, binding: 0, format: vkFormatR32G32B32A32Float, offset: uint32(a.Offset)}
		}
		vertexInput.vertexBindingDescriptionCount = 1
		vertexInput.pVertexBindingDescriptions = bindingAddr
		vertexInput.vertexAttributeDescriptionCount = uint32(len(desc.Attributes))
		vertexInput.pVertexAttributeDescriptions = attrsAddr
	}

	inputAsm, inputAsmAddr, err := allocStruct[vkPipelineInputAssemblyStateCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*inputAsm = vkPipelineInputAssemblyStateCreateInfo{sType: vkStructureTypePipelineInputAssemblyStateCreateInfo, topology: vkPrimitiveTopologyTriangleList}

	vpState, vpStateAddr, err := allocStruct[vkPipelineViewportStateCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*vpState = vkPipelineViewportStateCreateInfo{sType: vkStructureTypePipelineViewportStateCreateInfo, viewportCount: 1, scissorCount: 1}

	raster, rasterAddr, err := allocStruct[vkPipelineRasterizationStateCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*raster = vkPipelineRasterizationStateCreateInfo{
		sType:       vkStructureTypePipelineRasterizationStateCreateInfo,
		polygonMode: vkPolygonModeFill,
		cullMode:    vkCullModeNone,
		frontFace:   vkFrontFaceClockwise,
		lineWidth:   1.0,
	}

	msaa, msaaAddr, err := allocStruct[vkPipelineMultisampleStateCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*msaa = vkPipelineMultisampleStateCreateInfo{sType: vkStructureTypePipelineMultisampleStateCreateInfo, rasterizationSamples: vkSampleCount1Bit}

	blendAttach, blendAttachAddr, err := allocStruct[vkPipelineColorBlendAttachmentState](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*blendAttach = vkPipelineColorBlendAttachmentState{
		blendEnable:         vkTrue,
		srcColorBlendFactor: srcRGB,
		dstColorBlendFactor: vkBlendFactorOneMinusSrcAlpha,
		colorBlendOp:        vkBlendOpAdd,
		srcAlphaBlendFactor: vkBlendFactorOne,
		dstAlphaBlendFactor: vkBlendFactorOneMinusSrcAlpha,
		alphaBlendOp:        vkBlendOpAdd,
		colorWriteMask:      uint32(desc.WriteMask),
	}
	colorBlend, colorBlendAddr, err := allocStruct[vkPipelineColorBlendStateCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*colorBlend = vkPipelineColorBlendStateCreateInfo{sType: vkStructureTypePipelineColorBlendStateCreateInfo, attachmentCount: 1, pAttachments: blendAttachAddr}

	dynStates, dynStatesAddr, err := allocSlice[uint32](d.scratch, 2)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	dynStates[0] = vkDynamicStateViewport
	dynStates[1] = vkDynamicStateScissor
	dynState, dynStateAddr, err := allocStruct[vkPipelineDynamicStateCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*dynState = vkPipelineDynamicStateCreateInfo{sType: vkStructureTypePipelineDynamicStateCreateInfo, dynamicStateCount: 2, pDynamicStates: dynStatesAddr}

	gpInfo, gpInfoAddr, err := allocStruct[vkGraphicsPipelineCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*gpInfo = vkGraphicsPipelineCreateInfo{
		sType:               vkStructureTypeGraphicsPipelineCreateInfo,
		stageCount:          2,
		pStages:             stagesAddr,
		pVertexInputState:   vertexInputAddr,
		pInputAssemblyState: inputAsmAddr,
		pViewportState:      vpStateAddr,
		pRasterizationState: rasterAddr,
		pMultisampleState:   msaaAddr,
		pColorBlendState:    colorBlendAddr,
		pDynamicState:       dynStateAddr,
		layout:              vkLayout,
		renderPass:          rpTemplate,
		basePipelineIndex:   -1,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createGraphicsPipelines(d.device, 0, 1, gpInfoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreateGraphicsPipelines: VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

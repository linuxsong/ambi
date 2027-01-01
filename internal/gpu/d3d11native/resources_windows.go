//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"errors"
	"fmt"
	"math"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

const (
	d3d11UsageDefault uint32 = 0
	d3d11UsageDynamic uint32 = 2
	d3d11UsageStaging uint32 = 3

	d3d11BindVertexBuf    uint32 = 0x1
	d3d11BindConstantBuf  uint32 = 0x4
	d3d11BindShaderRes    uint32 = 0x8
	d3d11BindRenderTarget uint32 = 0x20

	d3d11CPUAccessWrite uint32 = 0x10000
	d3d11CPUAccessRead  uint32 = 0x20000

	d3d11MiscAllowRawViews uint32 = 0x20

	d3d11MapRead         uint32 = 1
	d3d11MapWriteDiscard uint32 = 4

	d3d11InputPerInstance uint32 = 1
	d3d11TopoTriangleList uint32 = 4

	d3d11FilterNearest    uint32 = 0x00
	d3d11FilterLinear     uint32 = 0x15
	d3d11TexAddressClamp  uint32 = 3
	d3d11ComparisonNever  uint32 = 1
	d3d11ComparisonAlways uint32 = 8
	d3d11FillSolid        uint32 = 3
	d3d11CullNone         uint32 = 1
	d3d11BlendOne         uint32 = 2
	d3d11BlendSrcAlpha    uint32 = 5
	d3d11BlendInvSrcAlpha uint32 = 6
	d3d11BlendOpAdd       uint32 = 1
	d3d11StencilOpKeep    uint32 = 1
	d3d11SRVDimTexture2D  uint32 = 4
	d3d11RTVDimTexture2D  uint32 = 4

	dxgiFormatR32G32B32A32Float uint32 = 2
	dxgiFormatR16G16B16A16Float uint32 = 10
	dxgiFormatR8G8B8A8Unorm     uint32 = 28
	dxgiFormatR8Unorm           uint32 = 61
	dxgiFormatB8G8R8A8Unorm     uint32 = 87

	uniformChunkBytes     uint64 = 65536
	uniformOffsetAlign    uint64 = 256
	maxUniformBufferBytes uint64 = 256 * 1024 // 1024 layer pages * 256 B (4 chunks max)
	maxUniformChunks             = int(maxUniformBufferBytes / uniformChunkBytes)
	maxPendingReadbackOps        = 16
	readbackRowAlign      uint32 = 256
)

var (
	semanticTexCoord = [...]byte{'T', 'E', 'X', 'C', 'O', 'O', 'R', 'D', 0}
	nullTwoSRVs      = [2]uintptr{0, 0}
	zeroBlendFactor  = [4]float32{0, 0, 0, 0}
)

type bufferRole uint8

const (
	roleUniformDynamic bufferRole = iota + 1
	roleDefault
	roleReadbackTicket
)

type stagingMeta struct {
	width          uint32
	height         uint32
	format         webgpu.TextureFormat
	dxgiFormat     uint32
	dstOffset      uint64
	dstBytesPerRow uint32
	dstRowsPerImg  uint32
	rowBytes       uint32
	totalBytes     uint64
}

type fallbackCBKey struct {
	offset    uint32
	byteWidth uint32
}

type fallbackCBEntry struct {
	d3dBuf uintptr
	dirty  bool
}

type readbackOp struct {
	stagingTex uintptr
	meta       stagingMeta
	submitSeq  uint64
}

type bufferRes struct {
	role          bufferRole
	usage         webgpu.BufferUsage
	size          uint64
	byteWidth     uint32
	d3dBuf        uintptr // roleDefault only
	shadow        []byte  // roleUniformDynamic logical source of truth
	cbChunks      [maxUniformChunks]uintptr
	cbChunkWidths [maxUniformChunks]uint32
	cbChunkCount  uint8
	cbDirtyMask   uint8
	fallbackCBs   map[fallbackCBKey]*fallbackCBEntry
	readbackOps   []readbackOp
	cpuBacking    []byte
	mappedCount   uint32
	lastSubmitSeq uint64
	refs          uint32
}

func (r *bufferRes) addRef() { r.refs++ }
func (d *Device) releaseBufferCOMLocked(r *bufferRes) {
	for i := range r.readbackOps {
		d.deferReleaseCOMLocked(r.readbackOps[i].stagingTex, r.readbackOps[i].submitSeq)
		r.readbackOps[i] = readbackOp{}
	}
	r.readbackOps = nil
	r.cpuBacking = nil
	for k, e := range r.fallbackCBs {
		d.deferReleaseCOMLocked(e.d3dBuf, r.lastSubmitSeq)
		delete(r.fallbackCBs, k)
	}
	r.fallbackCBs = nil
	for i := range r.cbChunkCount {
		d.deferReleaseCOMLocked(r.cbChunks[i], r.lastSubmitSeq)
		r.cbChunks[i] = 0
		r.cbChunkWidths[i] = 0
	}
	r.cbChunkCount = 0
	r.cbDirtyMask = 0
	if r.d3dBuf != 0 {
		d.deferReleaseCOMLocked(r.d3dBuf, r.lastSubmitSeq)
		r.d3dBuf = 0
	}
	r.shadow = nil
}

type textureRes struct {
	usage         webgpu.TextureUsage
	format        webgpu.TextureFormat
	dxgiFormat    uint32
	width         uint32
	height        uint32
	d3dTex        uintptr
	handleID      webgpu.Texture
	ownerSurface  *surfaceRes
	swapchain     *swapchainBundle
	detached      bool
	lastSubmitSeq uint64
	refs          uint32
}

func (r *textureRes) addRef() { r.refs++ }
func (d *Device) releaseTextureCOMLocked(r *textureRes) {
	if r.d3dTex != 0 {
		d.deferReleaseBundleCOMLocked(r.d3dTex, r.lastSubmitSeq, r.swapchain)
		r.d3dTex = 0
	}
}

type textureViewRes struct {
	tex           *textureRes
	swapchain     *swapchainBundle
	detached      bool
	rtv           uintptr
	srv           uintptr
	lastSubmitSeq uint64
	refs          uint32
}

func (r *textureViewRes) addRef() { r.refs++ }

type samplerRes struct {
	d3dSampler uintptr
	nearest    bool
	refs       uint32
}

func (r *samplerRes) addRef() { r.refs++ }

type shaderModuleRes struct {
	refs uint32
}

type bglRes struct {
	desc webgpu.BindGroupLayoutDescriptor
	refs uint32
}

func (r *bglRes) addRef() { r.refs++ }

type pipelineLayoutRes struct {
	count  uint32
	groups [2]*bglRes
	refs   uint32
}

func (r *pipelineLayoutRes) addRef() { r.refs++ }

type resolvedBindEntry struct {
	binding      uint32
	buf          *bufferRes
	offset       uint64
	resolvedSize uint64
	alignedBound uint64
	crossesChunk bool
	view         *textureViewRes
	sampler      *samplerRes
}

type bindGroupRes struct {
	layout     *bglRes
	entryCount uint32
	entries    [4]resolvedBindEntry
	refs       uint32
}

func (r *bindGroupRes) addRef() { r.refs++ }

type blendKey struct {
	srcFactor webgpu.BlendFactor
	writeMask webgpu.ColorWriteMask
}

type renderPipelineRes struct {
	expect        pipelineExpectation
	layout        *pipelineLayoutRes
	format        webgpu.TextureFormat
	vs            uintptr
	ps            uintptr
	inputLayout   uintptr
	blendState    uintptr
	lastSubmitSeq uint64
	refs          uint32
}

func (r *renderPipelineRes) addRef() { r.refs++ }
func (d *Device) releasePipelineCOMLocked(r *renderPipelineRes) {
	if r.inputLayout != 0 {
		d.deferReleaseCOMLocked(r.inputLayout, r.lastSubmitSeq)
		r.inputLayout = 0
	}
	if r.ps != 0 {
		d.deferReleaseCOMLocked(r.ps, r.lastSubmitSeq)
		r.ps = 0
	}
	if r.vs != 0 {
		d.deferReleaseCOMLocked(r.vs, r.lastSubmitSeq)
		r.vs = 0
	}
}

func alignUp64(v, align uint64) (uint64, bool) {
	if align == 0 || v > math.MaxUint64-(align-1) {
		return 0, false
	}
	return (v + align - 1) &^ (align - 1), true
}

func dxgiFormatFor(f webgpu.TextureFormat) (uint32, uint32, bool) {
	switch f {
	case webgpu.TextureFormatR8Unorm:
		return dxgiFormatR8Unorm, 1, true
	case webgpu.TextureFormatRGBA8Unorm:
		return dxgiFormatR8G8B8A8Unorm, 4, true
	case webgpu.TextureFormatBGRA8Unorm:
		return dxgiFormatB8G8R8A8Unorm, 4, true
	case webgpu.TextureFormatRGBA16Float:
		return dxgiFormatR16G16B16A16Float, 8, true
	case webgpu.TextureFormatRGBA32Float:
		return dxgiFormatR32G32B32A32Float, 16, true
	default:
		return 0, 0, false
	}
}

func classifyBufferUsage(usage webgpu.BufferUsage) (role bufferRole, bindFlags, miscFlags uint32, err error) {
	const allowed = webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination |
		webgpu.BufferUsageVertex | webgpu.BufferUsageUniform | webgpu.BufferUsageStorage
	if usage == 0 || (usage&^allowed) != 0 {
		return 0, 0, 0, fmt.Errorf("d3d11native: invalid buffer usage %#x", usage)
	}
	isUniform := usage&webgpu.BufferUsageUniform != 0
	isReadback := usage&webgpu.BufferUsageMapRead != 0
	isVertex := usage&webgpu.BufferUsageVertex != 0
	isStorage := usage&webgpu.BufferUsageStorage != 0
	if isUniform {
		if isReadback || isVertex || isStorage {
			return 0, 0, 0, fmt.Errorf("d3d11native: incompatible Uniform buffer usage %#x", usage)
		}
		return roleUniformDynamic, d3d11BindConstantBuf, 0, nil
	}
	if isReadback {
		if isVertex || isStorage {
			return 0, 0, 0, fmt.Errorf("d3d11native: incompatible MapRead buffer usage %#x", usage)
		}
		return roleReadbackTicket, 0, 0, nil
	}
	if isVertex {
		bindFlags |= d3d11BindVertexBuf
	}
	if isStorage {
		bindFlags |= d3d11BindShaderRes
		miscFlags |= d3d11MiscAllowRawViews
	}
	return roleDefault, bindFlags, miscFlags, nil
}

func (d *Device) CreateBuffer(desc webgpu.BufferDescriptor) webgpu.Buffer {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("CreateBuffer") {
		return 0
	}
	role, bindFlags, miscFlags, err := classifyBufferUsage(desc.Usage)
	if err != nil {
		d.recordFault(err)
		return 0
	}
	if desc.Size == 0 {
		d.recordFault(fmt.Errorf("d3d11native: CreateBuffer(%q) size must be > 0", desc.Label))
		return 0
	}
	if desc.Size > math.MaxUint32 {
		d.recordFault(fmt.Errorf("d3d11native: CreateBuffer(%q) size %d exceeds uint32", desc.Label, desc.Size))
		return 0
	}
	if role == roleReadbackTicket {
		res := &bufferRes{role: roleReadbackTicket, usage: desc.Usage, size: desc.Size, refs: 1}
		return webgpu.Buffer(d.insertHandleLocked(res))
	}
	return d.createHardwareBufferLocked(desc, role, bindFlags, miscFlags)
}

func (d *Device) createHardwareBufferLocked(desc webgpu.BufferDescriptor, role bufferRole, bindFlags, miscFlags uint32) webgpu.Buffer {
	if role == roleUniformDynamic {
		return d.createUniformBufferLocked(desc)
	}
	d3dDesc := d3d11BufferDesc{
		ByteWidth: uint32(desc.Size),
		Usage:     d3d11UsageDefault,
		BindFlags: bindFlags,
		MiscFlags: miscFlags,
	}
	var buf uintptr
	if hr := devCreateBuffer(d.d3dDev, &d3dDesc, nil, &buf); int32(hr) < 0 || buf == 0 {
		d.recordHRFault("CreateBuffer", hr)
		return 0
	}
	res := &bufferRes{
		role:      role,
		usage:     desc.Usage,
		size:      desc.Size,
		byteWidth: uint32(desc.Size),
		d3dBuf:    buf,
		refs:      1,
	}
	return webgpu.Buffer(d.insertHandleLocked(res))
}

func (d *Device) createUniformBufferLocked(desc webgpu.BufferDescriptor) webgpu.Buffer {
	totalAligned, ok := alignUp64(desc.Size, uniformOffsetAlign)
	if !ok || totalAligned > maxUniformBufferBytes {
		d.recordFault(fmt.Errorf("d3d11native: uniform buffer size %d out of [1..%d]", desc.Size, maxUniformBufferBytes))
		return 0
	}
	res := &bufferRes{
		role:      roleUniformDynamic,
		usage:     desc.Usage,
		size:      desc.Size,
		byteWidth: uint32(totalAligned),
		shadow:    make([]byte, totalAligned),
		refs:      1,
	}
	if d.cbOffsetting {
		numChunks := int((totalAligned + uniformChunkBytes - 1) / uniformChunkBytes)
		for i := range numChunks {
			start := uint64(i) * uniformChunkBytes
			chunkW := uint32(min(uniformChunkBytes, totalAligned-start))
			cd := d3d11BufferDesc{
				ByteWidth:      chunkW,
				Usage:          d3d11UsageDynamic,
				BindFlags:      d3d11BindConstantBuf,
				CPUAccessFlags: d3d11CPUAccessWrite,
			}
			var cb uintptr
			var hr uint32
			if d.hooks != nil && d.hooks.createBuffer != nil {
				hr = d.hooks.createBuffer(d.d3dDev, &cd, nil, &cb)
			} else {
				hr = devCreateBuffer(d.d3dDev, &cd, nil, &cb)
			}
			if int32(hr) < 0 || cb == 0 {
				for j := range i {
					comRelease(res.cbChunks[j])
					res.cbChunks[j] = 0
				}
				d.recordHRFault("CreateBuffer(uniform chunk)", hr)
				return 0
			}
			res.cbChunks[i] = cb
			res.cbChunkWidths[i] = chunkW
		}
		res.cbChunkCount = uint8(numChunks)
		// Mark every chunk dirty so the zeroed shadow is uploaded before first draw.
		res.cbDirtyMask = uint8((1 << numChunks) - 1)
	}
	return webgpu.Buffer(d.insertHandleLocked(res))
}

func (d *Device) CreateTexture(desc webgpu.TextureDescriptor) webgpu.Texture {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("CreateTexture") {
		return 0
	}
	dxgiFmt, _, ok := dxgiFormatFor(desc.Format)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: unsupported texture format %d", desc.Format))
		return 0
	}
	if desc.Format == webgpu.TextureFormatRGBA16Float && !d.supportsRGBA16Float {
		return 0
	}
	if desc.Size.Width == 0 || desc.Size.Height == 0 || desc.Size.DepthOrArrayLayers != 1 {
		d.recordFault(fmt.Errorf("d3d11native: invalid texture extent %+v", desc.Size))
		return 0
	}
	if desc.Size.Width > d3d11MaxTextureDim2D || desc.Size.Height > d3d11MaxTextureDim2D {
		d.recordFault(fmt.Errorf("d3d11native: texture extent %dx%d exceeds %d", desc.Size.Width, desc.Size.Height, d3d11MaxTextureDim2D))
		return 0
	}
	const allowed = webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination |
		webgpu.TextureUsageTextureBinding | webgpu.TextureUsageRenderAttachment
	if desc.Usage == 0 || (desc.Usage&^allowed) != 0 {
		d.recordFault(fmt.Errorf("d3d11native: invalid texture usage %#x", desc.Usage))
		return 0
	}
	if desc.Format == webgpu.TextureFormatRGBA32Float && desc.Usage&webgpu.TextureUsageRenderAttachment != 0 {
		d.recordFault(errors.New("d3d11native: RGBA32Float does not support RenderAttachment"))
		return 0
	}
	var bindFlags uint32
	if desc.Usage&webgpu.TextureUsageTextureBinding != 0 {
		bindFlags |= d3d11BindShaderRes
	}
	if desc.Usage&webgpu.TextureUsageRenderAttachment != 0 {
		bindFlags |= d3d11BindRenderTarget
	}
	td := d3d11Texture2DDesc{
		Width:      desc.Size.Width,
		Height:     desc.Size.Height,
		MipLevels:  1,
		ArraySize:  1,
		Format:     dxgiFmt,
		SampleDesc: dxgiSampleDesc{Count: 1},
		Usage:      d3d11UsageDefault,
		BindFlags:  bindFlags,
	}
	var tex uintptr
	if hr := devCreateTexture2D(d.d3dDev, &td, nil, &tex); int32(hr) < 0 || tex == 0 {
		d.recordHRFault("CreateTexture2D", hr)
		return 0
	}
	res := &textureRes{
		usage:      desc.Usage,
		format:     desc.Format,
		dxgiFormat: dxgiFmt,
		width:      desc.Size.Width,
		height:     desc.Size.Height,
		d3dTex:     tex,
		refs:       1,
	}
	return webgpu.Texture(d.insertHandleLocked(res))
}

func (d *Device) CreateTextureView(handle webgpu.Texture) webgpu.TextureView {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("CreateTextureView") {
		return 0
	}
	tex, ok := d.lookupTextureLocked(handle)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: CreateTextureView invalid texture %d", handle))
		return 0
	}
	if texUnavailable(tex) {
		d.recordFault(fmt.Errorf("d3d11native: CreateTextureView texture %d unavailable", handle))
		return 0
	}
	var rtv, srv uintptr
	if tex.usage&webgpu.TextureUsageRenderAttachment != 0 {
		rd := d3d11RenderTargetViewDesc{Format: tex.dxgiFormat, ViewDimension: d3d11RTVDimTexture2D}
		if hr := devCreateRTV(d.d3dDev, tex.d3dTex, &rd, &rtv); int32(hr) < 0 || rtv == 0 {
			d.recordHRFault("CreateRenderTargetView", hr)
			return 0
		}
	}
	if tex.usage&webgpu.TextureUsageTextureBinding != 0 {
		sd := d3d11ShaderResourceViewDesc{Format: tex.dxgiFormat, ViewDimension: d3d11SRVDimTexture2D, MipLevels: 1}
		if hr := devCreateSRV(d.d3dDev, tex.d3dTex, &sd, &srv); int32(hr) < 0 || srv == 0 {
			if rtv != 0 {
				d.deferReleaseBundleCOMLocked(rtv, 0, tex.swapchain)
			}
			d.recordHRFault("CreateShaderResourceView", hr)
			return 0
		}
	}
	if rtv == 0 && srv == 0 {
		d.recordFault(fmt.Errorf("d3d11native: texture %d has neither RenderAttachment nor TextureBinding usage", handle))
		return 0
	}
	tex.addRef()
	view := &textureViewRes{tex: tex, swapchain: tex.swapchain, rtv: rtv, srv: srv, refs: 1}
	if tex.swapchain != nil {
		tex.swapchain.views[view] = struct{}{}
	}
	return webgpu.TextureView(d.insertHandleLocked(view))
}

func (d *Device) CreateSampler(desc webgpu.SamplerDescriptor) webgpu.Sampler {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("CreateSampler") {
		return 0
	}
	var samp uintptr
	if desc.Nearest {
		samp = d.nearestSampler
	} else {
		samp = d.linearSampler
	}
	res := &samplerRes{d3dSampler: samp, nearest: desc.Nearest, refs: 1}
	return webgpu.Sampler(d.insertHandleLocked(res))
}

func (d *Device) CreateShaderModule(desc webgpu.ShaderModuleDescriptor) webgpu.ShaderModule {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("CreateShaderModule") {
		return 0
	}
	if err := lookupPrecompiledShader(desc.Code); err != nil {
		d.recordFault(err)
		return 0
	}
	res := &shaderModuleRes{refs: 1}
	return webgpu.ShaderModule(d.insertHandleLocked(res))
}

func (d *Device) CreateBindGroupLayout(desc webgpu.BindGroupLayoutDescriptor) webgpu.BindGroupLayout {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("CreateBindGroupLayout") {
		return 0
	}
	if desc.EntryCount > uint32(len(desc.Entries)) {
		d.recordFault(fmt.Errorf("d3d11native: BindGroupLayout entry count %d > %d", desc.EntryCount, len(desc.Entries)))
		return 0
	}
	seen := make(map[uint32]bool, desc.EntryCount)
	for i := range desc.EntryCount {
		e := desc.Entries[i]
		if seen[e.Binding] {
			d.recordFault(fmt.Errorf("d3d11native: duplicate binding %d in BindGroupLayout", e.Binding))
			return 0
		}
		if layoutEntryKind(e) == 0 {
			d.recordFault(fmt.Errorf("d3d11native: empty binding %d in BindGroupLayout", e.Binding))
			return 0
		}
		seen[e.Binding] = true
	}
	res := &bglRes{desc: desc, refs: 1}
	return webgpu.BindGroupLayout(d.insertHandleLocked(res))
}

func (d *Device) CreatePipelineLayout(desc webgpu.PipelineLayoutDescriptor) webgpu.PipelineLayout {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("CreatePipelineLayout") {
		return 0
	}
	if desc.BindGroupLayoutCount == 0 || desc.BindGroupLayoutCount > uint32(len(desc.BindGroupLayouts)) {
		d.recordFault(fmt.Errorf("d3d11native: invalid PipelineLayout BGL count %d", desc.BindGroupLayoutCount))
		return 0
	}
	res := &pipelineLayoutRes{count: desc.BindGroupLayoutCount, refs: 1}
	for i := range desc.BindGroupLayoutCount {
		bgl, ok := d.lookupBGLLocked(desc.BindGroupLayouts[i])
		if !ok {
			for j := range i {
				d.releaseRefLocked(res.groups[j])
			}
			d.recordFault(fmt.Errorf("d3d11native: PipelineLayout invalid BGL %d", desc.BindGroupLayouts[i]))
			return 0
		}
		bgl.addRef()
		res.groups[i] = bgl
	}
	return webgpu.PipelineLayout(d.insertHandleLocked(res))
}

func (d *Device) CreateBindGroup(desc webgpu.BindGroupDescriptor) webgpu.BindGroup {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("CreateBindGroup") {
		return 0
	}
	layout, ok := d.lookupBGLLocked(desc.Layout)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: CreateBindGroup invalid layout %d", desc.Layout))
		return 0
	}
	if desc.EntryCount != layout.desc.EntryCount || desc.EntryCount > uint32(len(desc.Entries)) {
		d.recordFault(fmt.Errorf("d3d11native: CreateBindGroup entry count %d != layout %d", desc.EntryCount, layout.desc.EntryCount))
		return 0
	}
	bg := &bindGroupRes{layout: layout, entryCount: desc.EntryCount, refs: 1}
	layout.addRef()
	var seenMask uint64
	for i := range desc.EntryCount {
		b := desc.Entries[i].Binding
		if isDuplicateBindGroupEntry(desc.Entries[:i], b, &seenMask) {
			d.releaseRefLocked(bg)
			d.recordFault(fmt.Errorf("d3d11native: duplicate binding %d in CreateBindGroup", b))
			return 0
		}
		resolved, err := d.resolveBindGroupEntryLocked(layout.desc, desc.Entries[i])
		if err != nil {
			d.releaseRefLocked(bg)
			d.recordFault(err)
			return 0
		}
		bg.entries[i] = resolved
	}
	return webgpu.BindGroup(d.insertHandleLocked(bg))
}

func isDuplicateBindGroupEntry(prev []webgpu.BindGroupEntry, binding uint32, seenMask *uint64) bool {
	if binding < 64 {
		bit := uint64(1) << binding
		if *seenMask&bit != 0 {
			return true
		}
		*seenMask |= bit
		return false
	}
	for i := range prev {
		if prev[i].Binding == binding {
			return true
		}
	}
	return false
}

func (d *Device) resolveBindGroupEntryLocked(layout webgpu.BindGroupLayoutDescriptor, entry webgpu.BindGroupEntry) (resolvedBindEntry, error) {
	spec, ok := findBGLEntry(layout, entry.Binding)
	if !ok {
		return resolvedBindEntry{}, fmt.Errorf("d3d11native: binding %d not in layout", entry.Binding)
	}
	switch layoutEntryKind(spec) {
	case bindingBuffer:
		buf, ok := d.lookupBufferLocked(entry.Buffer)
		if !ok {
			return resolvedBindEntry{}, fmt.Errorf("d3d11native: binding %d invalid buffer %d", entry.Binding, entry.Buffer)
		}
		if entry.Offset > buf.size {
			return resolvedBindEntry{}, fmt.Errorf("d3d11native: binding %d offset %d > buffer size %d", entry.Binding, entry.Offset, buf.size)
		}
		resolved := entry.Size
		if resolved == webgpu.WholeSize {
			resolved = buf.size - entry.Offset
		} else if resolved > buf.size-entry.Offset {
			return resolvedBindEntry{}, fmt.Errorf("d3d11native: binding %d range [%d+%d] exceeds %d", entry.Binding, entry.Offset, resolved, buf.size)
		}
		if resolved == 0 {
			return resolvedBindEntry{}, fmt.Errorf("d3d11native: binding %d resolved buffer size is 0", entry.Binding)
		}
		var alignedBound uint64
		var crossesChunk bool
		if spec.Buffer == webgpu.BufferBindingUniform {
			if buf.role != roleUniformDynamic {
				return resolvedBindEntry{}, fmt.Errorf("d3d11native: binding %d requires uniform buffer (role=%d)", entry.Binding, buf.role)
			}
			if entry.Offset%uniformOffsetAlign != 0 {
				return resolvedBindEntry{}, fmt.Errorf("d3d11native: uniform binding %d offset %d must be multiple of %d",
					entry.Binding, entry.Offset, uniformOffsetAlign)
			}
			var alignOK bool
			alignedBound, alignOK = alignUp64(resolved, uniformOffsetAlign)
			if !alignOK || alignedBound > uniformChunkBytes {
				return resolvedBindEntry{}, fmt.Errorf("d3d11native: uniform binding %d aligned size %d exceeds %d",
					entry.Binding, alignedBound, uniformChunkBytes)
			}
			startChunk := entry.Offset / uniformChunkBytes
			endChunk := (entry.Offset + alignedBound - 1) / uniformChunkBytes
			crossesChunk = startChunk != endChunk
		}
		buf.addRef()
		return resolvedBindEntry{
			binding:      entry.Binding,
			buf:          buf,
			offset:       entry.Offset,
			resolvedSize: resolved,
			alignedBound: alignedBound,
			crossesChunk: crossesChunk,
		}, nil
	case bindingTexture:
		view, ok := d.lookupTextureViewLocked(entry.TextureView)
		if !ok || viewUnavailable(view) || view.srv == 0 {
			return resolvedBindEntry{}, fmt.Errorf("d3d11native: binding %d invalid SRV texture view %d", entry.Binding, entry.TextureView)
		}
		view.addRef()
		return resolvedBindEntry{binding: entry.Binding, view: view}, nil
	case bindingSampler:
		samp, ok := d.lookupSamplerLocked(entry.Sampler)
		if !ok {
			return resolvedBindEntry{}, fmt.Errorf("d3d11native: binding %d invalid sampler %d", entry.Binding, entry.Sampler)
		}
		samp.addRef()
		return resolvedBindEntry{binding: entry.Binding, sampler: samp}, nil
	default:
		return resolvedBindEntry{}, fmt.Errorf("d3d11native: unsupported binding kind for %d", entry.Binding)
	}
}

func findBGLEntry(desc webgpu.BindGroupLayoutDescriptor, binding uint32) (webgpu.BindGroupLayoutEntry, bool) {
	for i := range desc.EntryCount {
		if desc.Entries[i].Binding == binding {
			return desc.Entries[i], true
		}
	}
	return webgpu.BindGroupLayoutEntry{}, false
}

func (d *Device) CreateRenderPipeline(desc webgpu.RenderPipelineDescriptor) webgpu.RenderPipeline {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("CreateRenderPipeline") {
		return 0
	}
	if desc.Layout == 0 {
		d.recordFault(fmt.Errorf("d3d11native: CreateRenderPipeline(%q) requires non-zero Layout", desc.Label))
		return 0
	}
	pl, ok := d.lookupPipelineLayoutLocked(desc.Layout)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: CreateRenderPipeline(%q) invalid layout %d", desc.Label, desc.Layout))
		return 0
	}
	if _, ok := d.lookupShaderModuleLocked(desc.Module); !ok {
		d.recordFault(fmt.Errorf("d3d11native: CreateRenderPipeline(%q) invalid shader module %d", desc.Label, desc.Module))
		return 0
	}
	expect, ok := lookupPipelineExpectation(desc.VertexEntry, desc.FragmentEntry)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: unsupported pipeline %s/%s", desc.VertexEntry, desc.FragmentEntry))
		return 0
	}
	if desc.Format == webgpu.TextureFormatRGBA16Float && !d.supportsRGBA16Float {
		return 0
	}
	if err := validatePipelineDesc(desc, expect, pl); err != nil {
		d.recordFault(err)
		return 0
	}
	return d.buildPipelineLocked(desc, expect, pl)
}

func validatePipelineDesc(desc webgpu.RenderPipelineDescriptor, expect pipelineExpectation, pl *pipelineLayoutRes) error {
	if expect.isAtlasCopy {
		if desc.Format != webgpu.TextureFormatR8Unorm {
			return fmt.Errorf("d3d11native: atlasCopy requires R8Unorm format, got %d", desc.Format)
		}
	} else if desc.Format != webgpu.TextureFormatRGBA8Unorm && desc.Format != webgpu.TextureFormatBGRA8Unorm && desc.Format != webgpu.TextureFormatRGBA16Float {
		return fmt.Errorf("d3d11native: pipeline %s/%s unsupported target format %d", desc.VertexEntry, desc.FragmentEntry, desc.Format)
	}
	if desc.ArrayStride != expect.stride || len(desc.Attributes) != expect.attrCount {
		return fmt.Errorf("d3d11native: pipeline %s/%s vertex layout (stride=%d attrs=%d) != expected (%d, %d)",
			desc.VertexEntry, desc.FragmentEntry, desc.ArrayStride, len(desc.Attributes), expect.stride, expect.attrCount)
	}
	for i, attr := range desc.Attributes {
		if attr.ShaderLocation != uint32(i) || attr.Offset != uint64(i)*16 {
			return fmt.Errorf("d3d11native: pipeline %s/%s attribute[%d] = (loc=%d off=%d)",
				desc.VertexEntry, desc.FragmentEntry, i, attr.ShaderLocation, attr.Offset)
		}
	}
	if desc.SourceFactor != webgpu.BlendFactorOne && desc.SourceFactor != webgpu.BlendFactorSourceAlpha {
		return fmt.Errorf("d3d11native: unsupported SourceFactor %d", desc.SourceFactor)
	}
	if desc.WriteMask&^webgpu.ColorWriteAll != 0 {
		return fmt.Errorf("d3d11native: invalid WriteMask %#x", desc.WriteMask)
	}
	return validatePipelineLayoutMatches(pl, expect.bindings)
}

func textureSampleCompatible(got, want webgpu.TextureSampleType) bool {
	if got == want {
		return true
	}
	return want == webgpu.TextureSampleUnfilterableFloat && got == webgpu.TextureSampleFloat
}

func validatePipelineLayoutMatches(pl *pipelineLayoutRes, expect []bindingExpectation) error {
	for _, exp := range expect {
		if exp.group >= pl.count {
			return fmt.Errorf("d3d11native: pipeline layout missing group %d", exp.group)
		}
		entry, ok := findBGLEntry(pl.groups[exp.group].desc, exp.binding)
		if !ok {
			return fmt.Errorf("d3d11native: pipeline layout missing group %d binding %d", exp.group, exp.binding)
		}
		if layoutEntryKind(entry) != exp.kind || entry.Buffer != exp.bufferType ||
			!textureSampleCompatible(entry.TextureSample, exp.textureSample) || entry.Sampler != exp.samplerType {
			return fmt.Errorf("d3d11native: pipeline layout group %d binding %d mismatch", exp.group, exp.binding)
		}
		if entry.Visibility&exp.stages != exp.stages {
			return fmt.Errorf("d3d11native: pipeline layout group %d binding %d visibility %#x missing required stages %#x",
				exp.group, exp.binding, entry.Visibility, exp.stages)
		}
	}
	return nil
}

func (d *Device) buildPipelineLocked(desc webgpu.RenderPipelineDescriptor, expect pipelineExpectation, pl *pipelineLayoutRes) webgpu.RenderPipeline {
	vsBytes, vsAttrs, ok := loadEmbeddedDXBC("vertex", expect.vertexEntry)
	if !ok || vsAttrs != expect.attrCount {
		d.recordFault(fmt.Errorf("d3d11native: missing embedded VS DXBC %s", expect.vertexEntry))
		return 0
	}
	psBytes, _, ok := loadEmbeddedDXBC("fragment", expect.fragmentEntry)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: missing embedded PS DXBC %s", expect.fragmentEntry))
		return 0
	}
	blend, err := d.getOrCreateBlendStateLocked(desc.SourceFactor, desc.WriteMask)
	if err != nil {
		return 0
	}
	var vs, ps, il uintptr
	if hr := devCreateVertexShader(d.d3dDev, unsafe.Pointer(&vsBytes[0]), uintptr(len(vsBytes)), 0, &vs); int32(hr) < 0 || vs == 0 {
		d.recordHRFault("CreateVertexShader", hr)
		return 0
	}
	if hr := devCreatePixelShader(d.d3dDev, unsafe.Pointer(&psBytes[0]), uintptr(len(psBytes)), 0, &ps); int32(hr) < 0 || ps == 0 {
		comRelease(vs)
		d.recordHRFault("CreatePixelShader", hr)
		return 0
	}
	elems := make([]d3d11InputElementDesc, expect.attrCount)
	for i := range elems {
		elems[i] = d3d11InputElementDesc{
			SemanticName:         &semanticTexCoord[0],
			SemanticIndex:        uint32(i),
			Format:               dxgiFormatR32G32B32A32Float,
			InputSlot:            0,
			AlignedByteOffset:    uint32(i * 16),
			InputSlotClass:       d3d11InputPerInstance,
			InstanceDataStepRate: 1,
		}
	}
	if hr := devCreateInputLayout(d.d3dDev, &elems[0], uint32(len(elems)), unsafe.Pointer(&vsBytes[0]), uintptr(len(vsBytes)), &il); int32(hr) < 0 || il == 0 {
		comRelease(ps)
		comRelease(vs)
		d.recordHRFault("CreateInputLayout", hr)
		return 0
	}
	pl.addRef()
	pipe := &renderPipelineRes{
		expect:      expect,
		layout:      pl,
		format:      desc.Format,
		vs:          vs,
		ps:          ps,
		inputLayout: il,
		blendState:  blend,
		refs:        1,
	}
	return webgpu.RenderPipeline(d.insertHandleLocked(pipe))
}

func (d *Device) getOrCreateBlendStateLocked(src webgpu.BlendFactor, mask webgpu.ColorWriteMask) (uintptr, error) {
	key := blendKey{srcFactor: src, writeMask: mask}
	if bs, ok := d.blendStates[key]; ok {
		return bs, nil
	}
	srcBlend := d3d11BlendSrcAlpha
	if src == webgpu.BlendFactorOne {
		srcBlend = d3d11BlendOne
	}
	var bd d3d11BlendDesc
	bd.RenderTarget[0] = d3d11RenderTargetBlendDesc{
		BlendEnable:           1,
		SrcBlend:              srcBlend,
		DestBlend:             d3d11BlendInvSrcAlpha,
		BlendOp:               d3d11BlendOpAdd,
		SrcBlendAlpha:         d3d11BlendOne,
		DestBlendAlpha:        d3d11BlendInvSrcAlpha,
		BlendOpAlpha:          d3d11BlendOpAdd,
		RenderTargetWriteMask: uint8(mask & 0x0F),
	}
	var bs uintptr
	var hr uint32
	if d.hooks != nil && d.hooks.createBlendState != nil {
		hr = d.hooks.createBlendState(d.d3dDev, &bd, &bs)
	} else {
		hr = devCreateBlendState(d.d3dDev, &bd, &bs)
	}
	if int32(hr) < 0 || bs == 0 {
		d.recordHRFault("CreateBlendState", hr)
		return 0, d.Fault()
	}
	d.blendStates[key] = bs
	return bs, nil
}

func (d *Device) ReleaseBuffer(h webgpu.Buffer) { d.releaseHandle(uint64(h)) }

// ReleaseTexture detaches an active swapchain texture (preserving the waitable
// semaphore token when Present is skipped) without double-decrementing refs.
func (d *Device) ReleaseTexture(h webgpu.Texture) {
	if h == 0 {
		return
	}
	d.mu.Lock()
	d.reapCompletedLocked()
	obj, ok := d.handles[uint64(h)]
	if !ok {
		d.mu.Unlock()
		return
	}
	if tex, ok := obj.(*textureRes); ok && tex.ownerSurface != nil && !tex.detached {
		d.detachCurrentTexLocked(tex.ownerSurface)
		d.mu.Unlock()
		return
	}
	delete(d.handles, uint64(h))
	d.releaseRefLocked(obj)
	d.mu.Unlock()
}

// ReleaseTextureView delegates to releaseHandle; swapchain-owned view COM
// pointers are reaped outside d.mu at frame/surface boundaries (Present,
// next CurrentTexture, surface reconfiguration/teardown, or Close).
func (d *Device) ReleaseTextureView(h webgpu.TextureView)         { d.releaseHandle(uint64(h)) }
func (d *Device) ReleaseSampler(h webgpu.Sampler)                 { d.releaseHandle(uint64(h)) }
func (d *Device) ReleaseShaderModule(h webgpu.ShaderModule)       { d.releaseHandle(uint64(h)) }
func (d *Device) ReleaseRenderPipeline(h webgpu.RenderPipeline)   { d.releaseHandle(uint64(h)) }
func (d *Device) ReleaseBindGroupLayout(h webgpu.BindGroupLayout) { d.releaseHandle(uint64(h)) }
func (d *Device) ReleasePipelineLayout(h webgpu.PipelineLayout)   { d.releaseHandle(uint64(h)) }
func (d *Device) ReleaseBindGroup(h webgpu.BindGroup)             { d.releaseHandle(uint64(h)) }

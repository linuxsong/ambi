//go:build darwin && arm64 && !ios

package metalnative

import (
	"fmt"
	"slices"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func (d *Device) validateBufferRangeLocked(op string, bufSize, offset, size uint64, allowZero bool) (uint64, bool) {
	if !allowZero && size == 0 {
		d.failValidation("%s buffer size must be non-zero", op)
		return 0, false
	}
	if size == webgpu.WholeSize {
		if (!allowZero && offset >= bufSize) || (allowZero && offset > bufSize) {
			d.failValidation("%s offset %d exceeds buffer size %d", op, offset, bufSize)
			return 0, false
		}
		return bufSize - offset, true
	}
	if offset > bufSize || size > bufSize-offset {
		d.failValidation("%s range [%d, +%d) exceeds buffer size %d", op, offset, size, bufSize)
		return 0, false
	}
	return size, true
}

func (d *Device) CreateBuffer(desc webgpu.BufferDescriptor) webgpu.Buffer {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	if desc.Usage == 0 {
		d.failValidation("CreateBuffer requires non-zero usage")
		return 0
	}
	if d.maxBuf > 0 && desc.Size > d.maxBuf {
		d.failValidation("CreateBuffer size %d exceeds maxBufferLength %d", desc.Size, d.maxBuf)
		return 0
	}

	allocSize := desc.Size
	if allocSize == 0 {
		allocSize = 4
	}
	opts := mtlResourceStorageModePrivate
	if desc.Usage&(webgpu.BufferUsageMapRead|webgpu.BufferUsageCopyDestination) != 0 {
		opts = mtlResourceStorageModeShared
	}
	mtlBuf := d.rt.msgID2U64(d.device, d.rt.selNewBufferWithLengthOptions, allocSize, opts)
	if mtlBuf == 0 {
		d.recordFault(webgpu.StageDevice, fmt.Errorf("metal: newBufferWithLength(%d) returned nil", allocSize))
		return 0
	}
	b := &bufferRes{mtlBuf: mtlBuf, size: desc.Size, backingSize: allocSize, usage: desc.Usage}
	if opts == mtlResourceStorageModeShared {
		b.contents = d.rt.msgPtr(mtlBuf, d.rt.selContents)
	}
	return webgpu.Buffer(d.registerLocked(resBuffer, desc.Label, b))
}

func (d *Device) CreateTexture(desc webgpu.TextureDescriptor) webgpu.Texture {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	if desc.Usage == 0 {
		d.failValidation("CreateTexture requires non-zero usage")
		return 0
	}
	if desc.Size.Width == 0 || desc.Size.Height == 0 || desc.Size.DepthOrArrayLayers != 1 {
		d.failValidation("CreateTexture invalid extent %+v", desc.Size)
		return 0
	}
	if maxDim := d.info.MaxTextureDimension2D; maxDim > 0 && (desc.Size.Width > maxDim || desc.Size.Height > maxDim) {
		d.failValidation("CreateTexture extent %dx%d exceeds max %d", desc.Size.Width, desc.Size.Height, maxDim)
		return 0
	}
	mtlFmt, bpp, ok := toMetalPixelFormat(desc.Format)
	if !ok {
		d.failValidation("CreateTexture unsupported format %d", desc.Format)
		return 0
	}

	var mtlUsage uint64
	if desc.Usage&webgpu.TextureUsageTextureBinding != 0 {
		mtlUsage |= mtlTextureUsageShaderRead
	}
	if desc.Usage&webgpu.TextureUsageRenderAttachment != 0 {
		mtlUsage |= mtlTextureUsageRenderTarget
	}
	storageMode := mtlStorageModePrivate
	if desc.Usage&webgpu.TextureUsageCopyDestination != 0 {
		storageMode = mtlStorageModeShared
	}

	var mtlTex uintptr
	d.rt.withAutoreleasePool(func() {
		td := d.rt.msgIDTexDesc2D(d.rt.clsMTLTextureDescriptor, d.rt.selTex2DDescWithFmtWHMip,
			mtlFmt, uint64(desc.Size.Width), uint64(desc.Size.Height), false)
		if td == 0 {
			return
		}
		d.rt.msgVoidU64(td, d.rt.selSetUsage, mtlUsage)
		d.rt.msgVoidU64(td, d.rt.selSetStorageMode, storageMode)
		mtlTex = d.rt.msgIDPtr(d.device, d.rt.selNewTextureWithDescriptor, td)
	})
	if mtlTex == 0 {
		d.recordFault(webgpu.StageDevice, fmt.Errorf("metal: newTextureWithDescriptor(%dx%d, fmt=%d) returned nil",
			desc.Size.Width, desc.Size.Height, desc.Format))
		return 0
	}
	t := &textureRes{mtlTex: mtlTex, width: desc.Size.Width, height: desc.Size.Height, format: desc.Format, bpp: bpp, usage: desc.Usage}
	return webgpu.Texture(d.registerLocked(resTexture, desc.Label, t))
}

func (d *Device) CreateTextureView(texture webgpu.Texture) webgpu.TextureView {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	tex, ok := lookupRes[*textureRes](d, uint64(texture), resTexture, "CreateTextureView")
	if !ok {
		return 0
	}
	d.incRefLocked(tex)
	return webgpu.TextureView(d.registerLocked(resTextureView, tex.label, &textureViewRes{tex: tex}))
}

func (d *Device) CreateSampler(desc webgpu.SamplerDescriptor) webgpu.Sampler {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	filter := mtlSamplerMinMagFilterLinear
	if desc.Nearest {
		filter = mtlSamplerMinMagFilterNearest
	}
	var mtlSamp uintptr
	d.rt.withAutoreleasePool(func() {
		sd := d.rt.allocInit(d.rt.clsMTLSamplerDescriptor)
		if sd == 0 {
			return
		}
		defer d.rt.release(sd)
		d.rt.msgVoidU64(sd, d.rt.selSetMinFilter, filter)
		d.rt.msgVoidU64(sd, d.rt.selSetMagFilter, filter)
		d.rt.msgVoidU64(sd, d.rt.selSetMipFilter, mtlSamplerMipFilterNearest)
		d.rt.msgVoidU64(sd, d.rt.selSetSAddressMode, mtlSamplerAddressModeClampToEdge)
		d.rt.msgVoidU64(sd, d.rt.selSetTAddressMode, mtlSamplerAddressModeClampToEdge)
		d.rt.msgVoidU64(sd, d.rt.selSetRAddressMode, mtlSamplerAddressModeClampToEdge)
		mtlSamp = d.rt.msgIDPtr(d.device, d.rt.selNewSamplerStateWithDesc, sd)
	})
	if mtlSamp == 0 {
		d.recordFault(webgpu.StageDevice, fmt.Errorf("metal: newSamplerStateWithDescriptor failed"))
		return 0
	}
	return webgpu.Sampler(d.registerLocked(resSampler, desc.Label, &samplerRes{mtlSamp: mtlSamp, nearest: desc.Nearest}))
}

func (d *Device) CreateShaderModule(desc webgpu.ShaderModuleDescriptor) webgpu.ShaderModule {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	spec, err := lookupPrecompiledShader(desc.Code)
	if err != nil {
		d.recordFault(webgpu.StageDevice, err)
		return 0
	}
	var mtlLib uintptr
	var compileErr string
	d.rt.withAutoreleasePool(func() {
		nsSrc := d.rt.newNSString(spec.msl)
		defer d.rt.release(nsSrc)
		var nsErr uintptr
		mtlLib = d.rt.msgID2PtrOutErr(d.device, d.rt.selNewLibraryWithSourceOptErr, nsSrc, 0, &nsErr)
		if mtlLib == 0 && nsErr != 0 {
			compileErr = d.rt.nsErrorString(nsErr)
		}
	})
	if mtlLib == 0 {
		if compileErr == "" {
			compileErr = "newLibraryWithSource returned nil"
		}
		d.recordFault(webgpu.StageDevice, fmt.Errorf("metal: shader compilation failed: %s", compileErr))
		return 0
	}
	return webgpu.ShaderModule(d.registerLocked(resShaderModule, desc.Label, &shaderModuleRes{mtlLib: mtlLib, spec: spec}))
}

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
	entries := desc.Entries[:desc.EntryCount]
	for i, e := range entries {
		for _, dup := range entries[i+1:] {
			if e.Binding == dup.Binding {
				d.failValidation("bind group layout has duplicate binding %d", e.Binding)
				return 0
			}
		}
		if e.Visibility&^(webgpu.ShaderStageVertex|webgpu.ShaderStageFragment) != 0 {
			d.failValidation("bind group layout entry %d has invalid visibility %#x", e.Binding, uint64(e.Visibility))
			return 0
		}
		kinds := 0
		if e.Buffer == webgpu.BufferBindingUniform || e.Buffer == webgpu.BufferBindingReadOnlyStorage {
			kinds++
		} else if e.Buffer != webgpu.BufferBindingNone {
			d.failValidation("bind group layout entry %d has invalid buffer type %d", e.Binding, e.Buffer)
			return 0
		}
		if e.TextureSample == webgpu.TextureSampleFloat || e.TextureSample == webgpu.TextureSampleUnfilterableFloat {
			kinds++
		} else if e.TextureSample != webgpu.TextureSampleNone {
			d.failValidation("bind group layout entry %d has invalid texture sample type %d", e.Binding, e.TextureSample)
			return 0
		}
		if e.Sampler == webgpu.SamplerBindingFiltering {
			kinds++
		} else if e.Sampler != webgpu.SamplerBindingNone {
			d.failValidation("bind group layout entry %d has invalid sampler type %d", e.Binding, e.Sampler)
			return 0
		}
		if kinds != 1 {
			d.failValidation("bind group layout entry %d must specify exactly one binding kind", e.Binding)
			return 0
		}
	}
	return webgpu.BindGroupLayout(d.registerLocked(resBindGroupLayout, desc.Label, &bindGroupLayoutRes{entries: slices.Clone(entries)}))
}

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
	for i := range groups {
		g, ok := lookupRes[*bindGroupLayoutRes](d, uint64(desc.BindGroupLayouts[i]), resBindGroupLayout, "CreatePipelineLayout")
		if !ok {
			return 0
		}
		groups[i] = g
	}
	for _, g := range groups {
		d.incRefLocked(g)
	}
	return webgpu.PipelineLayout(d.registerLocked(resPipelineLayout, desc.Label, &pipelineLayoutRes{groups: groups}))
}

func (d *Device) CreateBindGroup(desc webgpu.BindGroupDescriptor) webgpu.BindGroup {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	layout, ok := lookupRes[*bindGroupLayoutRes](d, uint64(desc.Layout), resBindGroupLayout, "CreateBindGroup")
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
		le := layout.entries[leIdx]

		kinds := boolInt(e.Buffer != 0) + boolInt(e.TextureView != 0) + boolInt(e.Sampler != 0)
		if kinds != 1 {
			d.failValidation("CreateBindGroup binding %d must specify exactly one resource", e.Binding)
			return 0
		}

		be := boundEntry{binding: e.Binding, visibility: le.Visibility}
		switch {
		case le.Buffer != webgpu.BufferBindingNone:
			buf, bok := lookupRes[*bufferRes](d, uint64(e.Buffer), resBuffer, "CreateBindGroup")
			if !bok {
				return 0
			}
			wantUsage := webgpu.BufferUsageUniform
			if le.Buffer == webgpu.BufferBindingReadOnlyStorage {
				wantUsage = webgpu.BufferUsageStorage
			}
			if buf.usage&wantUsage == 0 {
				d.failValidation("CreateBindGroup binding %d missing required buffer usage %#x", e.Binding, uint64(wantUsage))
				return 0
			}
			bindSize, rok := d.validateBufferRangeLocked("CreateBindGroup", buf.size, e.Offset, e.Size, false)
			if !rok {
				return 0
			}
			be.buf, be.offset, be.size = buf, e.Offset, bindSize

		case le.TextureSample != webgpu.TextureSampleNone:
			tv, vok := lookupRes[*textureViewRes](d, uint64(e.TextureView), resTextureView, "CreateBindGroup")
			if !vok {
				return 0
			}
			if tv.tex == nil || tv.tex.usage&webgpu.TextureUsageTextureBinding == 0 {
				d.failValidation("CreateBindGroup binding %d texture lacks TextureUsageTextureBinding", e.Binding)
				return 0
			}
			be.texView = tv

		case le.Sampler != webgpu.SamplerBindingNone:
			s, sok := lookupRes[*samplerRes](d, uint64(e.Sampler), resSampler, "CreateBindGroup")
			if !sok {
				return 0
			}
			be.sampler = s
		}
		resolved = append(resolved, be)
	}

	d.incRefLocked(layout)
	for i := range resolved {
		if resolved[i].buf != nil {
			d.incRefLocked(resolved[i].buf)
		}
		if resolved[i].texView != nil {
			d.incRefLocked(resolved[i].texView)
		}
		if resolved[i].sampler != nil {
			d.incRefLocked(resolved[i].sampler)
		}
	}
	return webgpu.BindGroup(d.registerLocked(resBindGroup, desc.Label, &bindGroupRes{layout: layout, entries: resolved}))
}

func (d *Device) CreateRenderPipeline(desc webgpu.RenderPipelineDescriptor) webgpu.RenderPipeline {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	shader, ok := lookupRes[*shaderModuleRes](d, uint64(desc.Module), resShaderModule, "CreateRenderPipeline")
	if !ok {
		return 0
	}
	var layout *pipelineLayoutRes
	var inferredGroups [][]webgpu.BindGroupLayoutEntry
	if desc.Layout != 0 {
		layout, ok = lookupRes[*pipelineLayoutRes](d, uint64(desc.Layout), resPipelineLayout, "CreateRenderPipeline")
		if !ok {
			return 0
		}
	} else {
		if shader.spec.inferred == nil {
			d.failValidation("CreateRenderPipeline cannot infer layout for shader module %d", desc.Module)
			return 0
		}
		groups, iok := shader.spec.inferred(desc.VertexEntry, desc.FragmentEntry)
		if !iok {
			d.failValidation("CreateRenderPipeline unknown entry points (%q, %q)", desc.VertexEntry, desc.FragmentEntry)
			return 0
		}
		inferredGroups = groups
	}

	mtlFmt, _, ok := toMetalPixelFormat(desc.Format)
	if !ok {
		d.failValidation("CreateRenderPipeline unsupported color format %d", desc.Format)
		return 0
	}
	srcRGB, ok := toMetalBlendFactor(desc.SourceFactor)
	if !ok {
		d.failValidation("CreateRenderPipeline unsupported blend factor %d", desc.SourceFactor)
		return 0
	}
	if desc.WriteMask&^webgpu.ColorWriteAll != 0 {
		d.failValidation("CreateRenderPipeline invalid write mask %#x", uint64(desc.WriteMask))
		return 0
	}

	needsVBuf := desc.ArrayStride > 0 || len(desc.Attributes) > 0
	if needsVBuf {
		if desc.ArrayStride == 0 || desc.ArrayStride%4 != 0 {
			d.failValidation("CreateRenderPipeline invalid array stride %d", desc.ArrayStride)
			return 0
		}
		var seenLoc [32]bool
		for _, a := range desc.Attributes {
			if a.ShaderLocation >= 31 || seenLoc[a.ShaderLocation] || a.Offset%4 != 0 || a.Offset+16 > desc.ArrayStride {
				d.failValidation("CreateRenderPipeline invalid attribute loc=%d offset=%d stride=%d", a.ShaderLocation, a.Offset, desc.ArrayStride)
				return 0
			}
			seenLoc[a.ShaderLocation] = true
		}
	}

	var mtlPipe uintptr
	var pipeErr, missingEntry string
	d.rt.withAutoreleasePool(func() {
		loadFn := func(name string) uintptr {
			ns := d.rt.newNSString(name)
			defer d.rt.release(ns)
			return d.rt.msgIDPtr(shader.mtlLib, d.rt.selNewFunctionWithName, ns)
		}
		vsFn := loadFn(desc.VertexEntry)
		if vsFn == 0 {
			missingEntry = desc.VertexEntry
			return
		}
		defer d.rt.release(vsFn)
		fsFn := loadFn(desc.FragmentEntry)
		if fsFn == 0 {
			missingEntry = desc.FragmentEntry
			return
		}
		defer d.rt.release(fsFn)

		rpd := d.rt.allocInit(d.rt.clsMTLRenderPipelineDesc)
		if rpd == 0 {
			pipeErr = "alloc MTLRenderPipelineDescriptor returned nil"
			return
		}
		defer d.rt.release(rpd)
		d.rt.msgVoidPtr(rpd, d.rt.selSetVertexFunction, vsFn)
		d.rt.msgVoidPtr(rpd, d.rt.selSetFragmentFunction, fsFn)

		if needsVBuf {
			vd := d.rt.allocInit(d.rt.clsMTLVertexDescriptor)
			if vd == 0 {
				pipeErr = "alloc MTLVertexDescriptor returned nil"
				return
			}
			defer d.rt.release(vd)
			attrs := d.rt.msgID(vd, d.rt.selAttributes)
			for _, a := range desc.Attributes {
				ad := d.rt.msgIDU64(attrs, d.rt.selObjectAtSubscript, uint64(a.ShaderLocation))
				d.rt.msgVoidU64(ad, d.rt.selSetFormat, mtlVertexFormatFloat4)
				d.rt.msgVoidU64(ad, d.rt.selSetOffset, a.Offset)
				d.rt.msgVoidU64(ad, d.rt.selSetBufferIndex, uint64(shader.spec.vertexBufferIndex))
			}
			vLayout := d.rt.msgIDU64(d.rt.msgID(vd, d.rt.selLayouts), d.rt.selObjectAtSubscript, uint64(shader.spec.vertexBufferIndex))
			d.rt.msgVoidU64(vLayout, d.rt.selSetStride, desc.ArrayStride)
			d.rt.msgVoidU64(vLayout, d.rt.selSetStepFunction, mtlVertexStepFunctionPerInstance)
			d.rt.msgVoidU64(vLayout, d.rt.selSetStepRate, 1)
			d.rt.msgVoidPtr(rpd, d.rt.selSetVertexDescriptor, vd)
		}

		ca0 := d.rt.msgIDU64(d.rt.msgID(rpd, d.rt.selColorAttachments), d.rt.selObjectAtSubscript, 0)
		d.rt.msgVoidU64(ca0, d.rt.selSetPixelFormat, mtlFmt)
		d.rt.msgVoidU64(ca0, d.rt.selSetWriteMask, toMetalColorWriteMask(desc.WriteMask))
		d.rt.msgVoidBool(ca0, d.rt.selSetBlendingEnabled, true)
		d.rt.msgVoidU64(ca0, d.rt.selSetRgbBlendOperation, mtlBlendOperationAdd)
		d.rt.msgVoidU64(ca0, d.rt.selSetAlphaBlendOperation, mtlBlendOperationAdd)
		d.rt.msgVoidU64(ca0, d.rt.selSetSourceRGBBlendFactor, srcRGB)
		d.rt.msgVoidU64(ca0, d.rt.selSetDestinationRGBBlendFactor, mtlBlendFactorOneMinusSourceAlpha)
		d.rt.msgVoidU64(ca0, d.rt.selSetSourceAlphaBlendFactor, mtlBlendFactorOne)
		d.rt.msgVoidU64(ca0, d.rt.selSetDestinationAlphaBlendFactor, mtlBlendFactorOneMinusSourceAlpha)

		var nsErr uintptr
		mtlPipe = d.rt.msgIDPtrOutErr(d.device, d.rt.selNewRenderPipelineWithDescEr, rpd, &nsErr)
		if mtlPipe == 0 && nsErr != 0 {
			pipeErr = d.rt.nsErrorString(nsErr)
		}
	})

	if missingEntry != "" {
		d.failValidation("CreateRenderPipeline missing shader entry point %q", missingEntry)
		return 0
	}
	if mtlPipe == 0 {
		if pipeErr == "" {
			pipeErr = "newRenderPipelineStateWithDescriptor returned nil"
		}
		d.recordFault(webgpu.StageDevice, fmt.Errorf("metal: render pipeline creation failed: %s", pipeErr))
		return 0
	}

	d.incRefLocked(shader)
	if layout != nil {
		d.incRefLocked(layout)
	}
	p := &pipelineRes{
		mtlPipe: mtlPipe, layout: layout, inferredGroups: inferredGroups, shader: shader,
		arrayStride: desc.ArrayStride, needsVertexBuffer: needsVBuf,
		vertexBufferIndex: shader.spec.vertexBufferIndex, colorFormat: desc.Format,
	}
	return webgpu.RenderPipeline(d.registerLocked(resRenderPipeline, desc.Label, p))
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (d *Device) ReleaseBuffer(h webgpu.Buffer)           { d.releaseHandle(uint64(h), resBuffer) }
func (d *Device) ReleaseTexture(h webgpu.Texture)         { d.releaseHandle(uint64(h), resTexture) }
func (d *Device) ReleaseTextureView(h webgpu.TextureView) { d.releaseHandle(uint64(h), resTextureView) }
func (d *Device) ReleaseSampler(h webgpu.Sampler)         { d.releaseHandle(uint64(h), resSampler) }
func (d *Device) ReleaseShaderModule(h webgpu.ShaderModule) {
	d.releaseHandle(uint64(h), resShaderModule)
}
func (d *Device) ReleaseRenderPipeline(h webgpu.RenderPipeline) {
	d.releaseHandle(uint64(h), resRenderPipeline)
}
func (d *Device) ReleaseBindGroupLayout(h webgpu.BindGroupLayout) {
	d.releaseHandle(uint64(h), resBindGroupLayout)
}
func (d *Device) ReleasePipelineLayout(h webgpu.PipelineLayout) {
	d.releaseHandle(uint64(h), resPipelineLayout)
}
func (d *Device) ReleaseBindGroup(h webgpu.BindGroup) { d.releaseHandle(uint64(h), resBindGroup) }
func (d *Device) ReleaseCommandEncoder(h webgpu.CommandEncoder) {
	d.releaseHandle(uint64(h), resCommandEncoder)
}
func (d *Device) ReleaseCommandBuffer(h webgpu.CommandBuffer) {
	d.releaseHandle(uint64(h), resCommandBuffer)
}

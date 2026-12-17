//go:build darwin && arm64 && !ios

package metalnative

import (
	"fmt"
	"slices"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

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

	b := &bufferRes{
		mtlBuf:      mtlBuf,
		size:        desc.Size,
		backingSize: allocSize,
		usage:       desc.Usage,
	}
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
	if d.info.MaxTextureDimension2D > 0 && (desc.Size.Width > d.info.MaxTextureDimension2D || desc.Size.Height > d.info.MaxTextureDimension2D) {
		d.failValidation("CreateTexture extent %dx%d exceeds max %d", desc.Size.Width, desc.Size.Height, d.info.MaxTextureDimension2D)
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

	t := &textureRes{
		mtlTex: mtlTex,
		width:  desc.Size.Width,
		height: desc.Size.Height,
		format: desc.Format,
		bpp:    bpp,
		usage:  desc.Usage,
	}
	return webgpu.Texture(d.registerLocked(resTexture, desc.Label, t))
}

func (d *Device) CreateTextureView(texture webgpu.Texture) webgpu.TextureView {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	r, ok := d.lookupLocked(uint64(texture), resTexture)
	if !ok {
		d.failValidation("CreateTextureView invalid texture handle %d", texture)
		return 0
	}
	tex := r.(*textureRes)
	d.incRefLocked(tex)
	v := &textureViewRes{tex: tex}
	return webgpu.TextureView(d.registerLocked(resTextureView, tex.label, v))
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
		sd := d.rt.msgID(d.rt.msgID(d.rt.clsMTLSamplerDescriptor, d.rt.selAlloc), d.rt.selInit)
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
	return webgpu.ShaderModule(d.registerLocked(resShaderModule, desc.Label, &shaderModuleRes{
		mtlLib: mtlLib,
		spec:   spec,
	}))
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
	for i := range entries {
		for j := i + 1; j < len(entries); j++ {
			if entries[i].Binding == entries[j].Binding {
				d.failValidation("bind group layout has duplicate binding %d", entries[i].Binding)
				return 0
			}
		}
		e := entries[i]
		if e.Visibility&^(webgpu.ShaderStageVertex|webgpu.ShaderStageFragment) != 0 {
			d.failValidation("bind group layout entry %d has invalid visibility %#x", e.Binding, uint64(e.Visibility))
			return 0
		}
		kinds := 0
		switch e.Buffer {
		case webgpu.BufferBindingNone:
		case webgpu.BufferBindingUniform, webgpu.BufferBindingReadOnlyStorage:
			kinds++
		default:
			d.failValidation("bind group layout entry %d has invalid buffer type %d", e.Binding, e.Buffer)
			return 0
		}
		switch e.TextureSample {
		case webgpu.TextureSampleNone:
		case webgpu.TextureSampleFloat, webgpu.TextureSampleUnfilterableFloat:
			kinds++
		default:
			d.failValidation("bind group layout entry %d has invalid texture sample type %d", e.Binding, e.TextureSample)
			return 0
		}
		switch e.Sampler {
		case webgpu.SamplerBindingNone:
		case webgpu.SamplerBindingFiltering:
			kinds++
		default:
			d.failValidation("bind group layout entry %d has invalid sampler type %d", e.Binding, e.Sampler)
			return 0
		}
		if kinds != 1 {
			d.failValidation("bind group layout entry %d must specify exactly one binding kind", e.Binding)
			return 0
		}
	}
	l := &bindGroupLayoutRes{entries: slices.Clone(entries)}
	return webgpu.BindGroupLayout(d.registerLocked(resBindGroupLayout, desc.Label, l))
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
	for i := uint32(0); i < desc.BindGroupLayoutCount; i++ {
		r, ok := d.lookupLocked(uint64(desc.BindGroupLayouts[i]), resBindGroupLayout)
		if !ok {
			d.failValidation("CreatePipelineLayout invalid bind group layout %d", desc.BindGroupLayouts[i])
			return 0
		}
		groups[i] = r.(*bindGroupLayoutRes)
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
	lr, ok := d.lookupLocked(uint64(desc.Layout), resBindGroupLayout)
	if !ok {
		d.failValidation("CreateBindGroup invalid layout %d", desc.Layout)
		return 0
	}
	layout := lr.(*bindGroupLayoutRes)
	if desc.EntryCount > uint32(len(desc.Entries)) {
		d.failValidation("CreateBindGroup has %d entries (max %d)", desc.EntryCount, len(desc.Entries))
		return 0
	}
	entries := desc.Entries[:desc.EntryCount]
	if len(entries) != len(layout.entries) {
		d.failValidation("CreateBindGroup has %d entries, layout expects %d", len(entries), len(layout.entries))
		return 0
	}

	resolved := make([]boundEntry, 0, len(entries))
	for i := range entries {
		for j := i + 1; j < len(entries); j++ {
			if entries[i].Binding == entries[j].Binding {
				d.failValidation("CreateBindGroup duplicate binding %d", entries[i].Binding)
				return 0
			}
		}
		e := entries[i]
		leIdx := -1
		for j := range layout.entries {
			if layout.entries[j].Binding == e.Binding {
				leIdx = j
				break
			}
		}
		if leIdx < 0 {
			d.failValidation("CreateBindGroup binding %d not present in layout", e.Binding)
			return 0
		}
		le := layout.entries[leIdx]

		kinds := 0
		if e.Buffer != 0 {
			kinds++
		}
		if e.TextureView != 0 {
			kinds++
		}
		if e.Sampler != 0 {
			kinds++
		}
		if kinds != 1 {
			d.failValidation("CreateBindGroup binding %d must specify exactly one resource", e.Binding)
			return 0
		}

		be := boundEntry{binding: e.Binding, visibility: le.Visibility}
		switch {
		case le.Buffer != webgpu.BufferBindingNone:
			if e.Buffer == 0 {
				d.failValidation("CreateBindGroup binding %d expects buffer", e.Binding)
				return 0
			}
			br, bok := d.lookupLocked(uint64(e.Buffer), resBuffer)
			if !bok {
				d.failValidation("CreateBindGroup binding %d invalid buffer %d", e.Binding, e.Buffer)
				return 0
			}
			buf := br.(*bufferRes)
			if le.Buffer == webgpu.BufferBindingUniform && buf.usage&webgpu.BufferUsageUniform == 0 {
				d.failValidation("CreateBindGroup binding %d requires BufferUsageUniform", e.Binding)
				return 0
			}
			if le.Buffer == webgpu.BufferBindingReadOnlyStorage && buf.usage&webgpu.BufferUsageStorage == 0 {
				d.failValidation("CreateBindGroup binding %d requires BufferUsageStorage", e.Binding)
				return 0
			}
			if e.Size == 0 {
				d.failValidation("CreateBindGroup binding %d buffer size must be non-zero", e.Binding)
				return 0
			}
			bindSize := e.Size
			if e.Size == webgpu.WholeSize {
				if e.Offset >= buf.size {
					d.failValidation("CreateBindGroup binding %d offset %d out of range [0, %d)", e.Binding, e.Offset, buf.size)
					return 0
				}
				bindSize = buf.size - e.Offset
			} else if e.Offset > buf.size || e.Size > buf.size-e.Offset {
				d.failValidation("CreateBindGroup binding %d range [%d, +%d) exceeds size %d", e.Binding, e.Offset, e.Size, buf.size)
				return 0
			}
			be.buf = buf
			be.offset = e.Offset
			be.size = bindSize

		case le.TextureSample != webgpu.TextureSampleNone:
			if e.TextureView == 0 {
				d.failValidation("CreateBindGroup binding %d expects texture view", e.Binding)
				return 0
			}
			vr, vok := d.lookupLocked(uint64(e.TextureView), resTextureView)
			if !vok {
				d.failValidation("CreateBindGroup binding %d invalid texture view %d", e.Binding, e.TextureView)
				return 0
			}
			tv := vr.(*textureViewRes)
			if tv.tex == nil || tv.tex.usage&webgpu.TextureUsageTextureBinding == 0 {
				d.failValidation("CreateBindGroup binding %d texture lacks TextureUsageTextureBinding", e.Binding)
				return 0
			}
			be.texView = tv

		case le.Sampler != webgpu.SamplerBindingNone:
			if e.Sampler == 0 {
				d.failValidation("CreateBindGroup binding %d expects sampler", e.Binding)
				return 0
			}
			sr, sok := d.lookupLocked(uint64(e.Sampler), resSampler)
			if !sok {
				d.failValidation("CreateBindGroup binding %d invalid sampler %d", e.Binding, e.Sampler)
				return 0
			}
			be.sampler = sr.(*samplerRes)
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
	return webgpu.BindGroup(d.registerLocked(resBindGroup, desc.Label, &bindGroupRes{
		layout:  layout,
		entries: resolved,
	}))
}

func (d *Device) CreateRenderPipeline(desc webgpu.RenderPipelineDescriptor) webgpu.RenderPipeline {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}

	sr, sok := d.lookupLocked(uint64(desc.Module), resShaderModule)
	if !sok {
		d.failValidation("CreateRenderPipeline invalid shader module %d", desc.Module)
		return 0
	}
	shader := sr.(*shaderModuleRes)

	var layout *pipelineLayoutRes
	var inferredGroups [][]webgpu.BindGroupLayoutEntry
	if desc.Layout != 0 {
		pr, pok := d.lookupLocked(uint64(desc.Layout), resPipelineLayout)
		if !pok {
			d.failValidation("CreateRenderPipeline invalid pipeline layout %d", desc.Layout)
			return 0
		}
		layout = pr.(*pipelineLayoutRes)
	} else {
		if shader.spec.inferred == nil {
			d.failValidation("CreateRenderPipeline cannot infer layout for shader module %d", desc.Module)
			return 0
		}
		groups, ok := shader.spec.inferred(desc.VertexEntry, desc.FragmentEntry)
		if !ok {
			d.failValidation("CreateRenderPipeline unknown entry points (%q, %q) for inferred layout", desc.VertexEntry, desc.FragmentEntry)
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
			if a.ShaderLocation >= 31 {
				d.failValidation("CreateRenderPipeline attribute location %d out of range", a.ShaderLocation)
				return 0
			}
			if seenLoc[a.ShaderLocation] {
				d.failValidation("CreateRenderPipeline duplicate attribute location %d", a.ShaderLocation)
				return 0
			}
			seenLoc[a.ShaderLocation] = true
			if a.Offset%4 != 0 || a.Offset+16 > desc.ArrayStride {
				d.failValidation("CreateRenderPipeline attribute loc %d offset %d exceeds stride %d", a.ShaderLocation, a.Offset, desc.ArrayStride)
				return 0
			}
		}
	}

	var mtlPipe uintptr
	var pipeErr string
	var missingEntry string

	d.rt.withAutoreleasePool(func() {
		nsVS := d.rt.newNSString(desc.VertexEntry)
		defer d.rt.release(nsVS)
		vsFn := d.rt.msgIDPtr(shader.mtlLib, d.rt.selNewFunctionWithName, nsVS)
		if vsFn == 0 {
			missingEntry = desc.VertexEntry
			return
		}
		defer d.rt.release(vsFn)

		nsFS := d.rt.newNSString(desc.FragmentEntry)
		defer d.rt.release(nsFS)
		fsFn := d.rt.msgIDPtr(shader.mtlLib, d.rt.selNewFunctionWithName, nsFS)
		if fsFn == 0 {
			missingEntry = desc.FragmentEntry
			return
		}
		defer d.rt.release(fsFn)

		rpd := d.rt.msgID(d.rt.msgID(d.rt.clsMTLRenderPipelineDesc, d.rt.selAlloc), d.rt.selInit)
		if rpd == 0 {
			pipeErr = "alloc MTLRenderPipelineDescriptor returned nil"
			return
		}
		defer d.rt.release(rpd)

		d.rt.msgVoidPtr(rpd, d.rt.selSetVertexFunction, vsFn)
		d.rt.msgVoidPtr(rpd, d.rt.selSetFragmentFunction, fsFn)

		if needsVBuf {
			vd := d.rt.msgID(d.rt.msgID(d.rt.clsMTLVertexDescriptor, d.rt.selAlloc), d.rt.selInit)
			if vd == 0 {
				pipeErr = "alloc MTLVertexDescriptor returned nil"
				return
			}
			defer d.rt.release(vd)

			attrs := d.rt.msgID(vd, d.rt.selAttributes)
			for _, a := range desc.Attributes {
				attrDesc := d.rt.msgIDU64(attrs, d.rt.selObjectAtSubscript, uint64(a.ShaderLocation))
				d.rt.msgVoidU64(attrDesc, d.rt.selSetFormat, mtlVertexFormatFloat4)
				d.rt.msgVoidU64(attrDesc, d.rt.selSetOffset, a.Offset)
				d.rt.msgVoidU64(attrDesc, d.rt.selSetBufferIndex, uint64(shader.spec.vertexBufferIndex))
			}

			layouts := d.rt.msgID(vd, d.rt.selLayouts)
			vLayout := d.rt.msgIDU64(layouts, d.rt.selObjectAtSubscript, uint64(shader.spec.vertexBufferIndex))
			d.rt.msgVoidU64(vLayout, d.rt.selSetStride, desc.ArrayStride)
			d.rt.msgVoidU64(vLayout, d.rt.selSetStepFunction, mtlVertexStepFunctionPerInstance)
			d.rt.msgVoidU64(vLayout, d.rt.selSetStepRate, 1)

			d.rt.msgVoidPtr(rpd, d.rt.selSetVertexDescriptor, vd)
		}

		colorAttachments := d.rt.msgID(rpd, d.rt.selColorAttachments)
		ca0 := d.rt.msgIDU64(colorAttachments, d.rt.selObjectAtSubscript, 0)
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
		mtlPipe:           mtlPipe,
		layout:            layout,
		inferredGroups:    inferredGroups,
		shader:            shader,
		arrayStride:       desc.ArrayStride,
		needsVertexBuffer: needsVBuf,
		vertexBufferIndex: shader.spec.vertexBufferIndex,
		colorFormat:       desc.Format,
	}
	return webgpu.RenderPipeline(d.registerLocked(resRenderPipeline, desc.Label, p))
}

func (d *Device) ReleaseBuffer(h webgpu.Buffer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.releaseHandleLocked(uint64(h), resBuffer)
}

func (d *Device) ReleaseTexture(h webgpu.Texture) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.releaseHandleLocked(uint64(h), resTexture)
}

func (d *Device) ReleaseTextureView(h webgpu.TextureView) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.releaseHandleLocked(uint64(h), resTextureView)
}

func (d *Device) ReleaseSampler(h webgpu.Sampler) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.releaseHandleLocked(uint64(h), resSampler)
}

func (d *Device) ReleaseShaderModule(h webgpu.ShaderModule) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.releaseHandleLocked(uint64(h), resShaderModule)
}

func (d *Device) ReleaseRenderPipeline(h webgpu.RenderPipeline) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.releaseHandleLocked(uint64(h), resRenderPipeline)
}

func (d *Device) ReleaseBindGroupLayout(h webgpu.BindGroupLayout) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.releaseHandleLocked(uint64(h), resBindGroupLayout)
}

func (d *Device) ReleasePipelineLayout(h webgpu.PipelineLayout) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.releaseHandleLocked(uint64(h), resPipelineLayout)
}

func (d *Device) ReleaseBindGroup(h webgpu.BindGroup) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.releaseHandleLocked(uint64(h), resBindGroup)
}

func (d *Device) ReleaseCommandEncoder(h webgpu.CommandEncoder) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.releaseHandleLocked(uint64(h), resCommandEncoder)
}

func (d *Device) ReleaseCommandBuffer(h webgpu.CommandBuffer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.releaseHandleLocked(uint64(h), resCommandBuffer)
}

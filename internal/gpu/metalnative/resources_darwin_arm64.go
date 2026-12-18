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
	b := &bufferRes{mtlBuf: mtlBuf, size: desc.Size, usage: desc.Usage}
	if opts == mtlResourceStorageModeShared {
		b.contents = d.rt.msgPtr(mtlBuf, d.rt.selContents)
		if b.contents == nil {
			d.rt.release(mtlBuf)
			d.recordFault(webgpu.StageDevice, fmt.Errorf("metal: shared buffer contents() returned nil (size=%d)", allocSize))
			return 0
		}
	}
	return webgpu.Buffer(d.registerLocked(b))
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
	return webgpu.Texture(d.registerLocked(&textureRes{
		mtlTex: mtlTex, width: desc.Size.Width, height: desc.Size.Height, format: desc.Format, bpp: bpp, usage: desc.Usage,
	}))
}

func (d *Device) CreateTextureView(texture webgpu.Texture) webgpu.TextureView {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	tex, ok := lookup[*textureRes](d, uint64(texture), "CreateTextureView")
	if !ok {
		return 0
	}
	return webgpu.TextureView(d.registerLocked(&textureViewRes{tex: tex, mtlTex: d.rt.retain(tex.mtlTex)}))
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
	return webgpu.Sampler(d.registerLocked(&samplerRes{mtlSamp: mtlSamp}))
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
		if nsSrc == 0 {
			compileErr = "invalid UTF-8 MSL source"
			return
		}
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
	return webgpu.ShaderModule(d.registerLocked(&shaderModuleRes{mtlLib: mtlLib, spec: spec}))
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
	return webgpu.BindGroupLayout(d.registerLocked(&bindGroupLayoutRes{entries: slices.Clone(entries)}))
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
		g, ok := lookup[*bindGroupLayoutRes](d, uint64(desc.BindGroupLayouts[i]), "CreatePipelineLayout")
		if !ok {
			return 0
		}
		groups[i] = g
	}
	return webgpu.PipelineLayout(d.registerLocked(&pipelineLayoutRes{groups: groups}))
}

func (d *Device) CreateBindGroup(desc webgpu.BindGroupDescriptor) webgpu.BindGroup {
	d.mu.Lock()
	defer d.mu.Unlock()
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
		le := layout.entries[leIdx]

		if boolInt(e.Buffer != 0)+boolInt(e.TextureView != 0)+boolInt(e.Sampler != 0) != 1 {
			d.failValidation("CreateBindGroup binding %d must specify exactly one resource", e.Binding)
			return 0
		}

		be := boundEntry{binding: e.Binding, visibility: le.Visibility}
		switch {
		case le.Buffer != webgpu.BufferBindingNone:
			buf, bok := lookup[*bufferRes](d, uint64(e.Buffer), "CreateBindGroup")
			if !bok {
				return 0
			}
			if buf.mappedCount > 0 {
				d.failValidation("CreateBindGroup binding %d buffer is currently mapped", e.Binding)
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
			if _, rok := d.validateBufferRangeLocked("CreateBindGroup", buf.size, e.Offset, e.Size, false); !rok {
				return 0
			}
			be.kind = bindingBuffer
			be.mtlObj, be.offset, be.seqPtr = buf.mtlBuf, e.Offset, &buf.lastSubmitSeq

		case le.TextureSample != webgpu.TextureSampleNone:
			tv, vok := lookup[*textureViewRes](d, uint64(e.TextureView), "CreateBindGroup")
			if !vok {
				return 0
			}
			if tv.tex == nil || tv.tex.usage&webgpu.TextureUsageTextureBinding == 0 {
				d.failValidation("CreateBindGroup binding %d texture lacks TextureUsageTextureBinding", e.Binding)
				return 0
			}
			be.kind = bindingTexture
			be.mtlObj, be.seqPtr = tv.mtlTex, &tv.tex.lastSubmitSeq

		case le.Sampler != webgpu.SamplerBindingNone:
			s, sok := lookup[*samplerRes](d, uint64(e.Sampler), "CreateBindGroup")
			if !sok {
				return 0
			}
			be.kind = bindingSampler
			be.mtlObj, be.seqPtr = s.mtlSamp, &s.lastSubmitSeq
		}
		resolved = append(resolved, be)
	}

	// Retain underlying Metal objects only after every entry passes validation.
	for i := range resolved {
		d.rt.retain(resolved[i].mtlObj)
	}
	return webgpu.BindGroup(d.registerLocked(&bindGroupRes{layout: layout, entries: resolved}))
}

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
	if err := validateExplicitLayoutForShader(layout, &shader.spec, desc.VertexEntry, desc.FragmentEntry); err != nil {
		d.failValidation("%v", err)
		return 0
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
			if a.ShaderLocation >= 31 || seenLoc[a.ShaderLocation] || a.Offset%4 != 0 || desc.ArrayStride < 16 || a.Offset > desc.ArrayStride-16 {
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
			if ns == 0 {
				return 0
			}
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

	return webgpu.RenderPipeline(d.registerLocked(&pipelineRes{
		mtlPipe: mtlPipe, layout: layout, spec: shader.spec,
		arrayStride: desc.ArrayStride, needsVertexBuffer: needsVBuf,
		vertexBufferIndex: shader.spec.vertexBufferIndex, colorFormat: desc.Format,
	}))
}

func validateExplicitLayoutForShader(layout *pipelineLayoutRes, spec *shaderModuleSpec, vertexEntry, fragmentEntry string) error {
	if spec.required != nil {
		wantGroups, ok := spec.required(vertexEntry, fragmentEntry)
		if !ok {
			return fmt.Errorf("CreateRenderPipeline unknown entry points (%q, %q)", vertexEntry, fragmentEntry)
		}
		if err := validateRequiredGroups(layout.groups, wantGroups); err != nil {
			return err
		}
		return validateBindingsAgainstLayout(layout.groups, spec.bindings, false)
	}
	return validateBindingsAgainstLayout(layout.groups, spec.bindings, true)
}

func validateRequiredGroups(groups []*bindGroupLayoutRes, wantGroups [][]webgpu.BindGroupLayoutEntry) error {
	if len(groups) < len(wantGroups) {
		return fmt.Errorf("CreateRenderPipeline layout has %d bind groups, need at least %d", len(groups), len(wantGroups))
	}
	for g, wantEntries := range wantGroups {
		for _, want := range wantEntries {
			if err := validateRequiredEntry(g, groups[g].entries, want); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateRequiredEntry(group int, entries []webgpu.BindGroupLayoutEntry, want webgpu.BindGroupLayoutEntry) error {
	idx := slices.IndexFunc(entries, func(e webgpu.BindGroupLayoutEntry) bool { return e.Binding == want.Binding })
	if idx < 0 {
		return fmt.Errorf("CreateRenderPipeline layout missing @group(%d) @binding(%d)", group, want.Binding)
	}
	got := entries[idx]
	texOK := got.TextureSample == want.TextureSample ||
		(want.TextureSample == webgpu.TextureSampleUnfilterableFloat && got.TextureSample == webgpu.TextureSampleFloat)
	if got.Buffer != want.Buffer || !texOK || got.Sampler != want.Sampler {
		return fmt.Errorf("CreateRenderPipeline @group(%d) @binding(%d) binding type mismatch", group, want.Binding)
	}
	if got.Visibility&want.Visibility != want.Visibility {
		return fmt.Errorf("CreateRenderPipeline @group(%d) @binding(%d) visibility %#x missing required stage %#x",
			group, want.Binding, uint64(got.Visibility), uint64(want.Visibility))
	}
	return nil
}

func validateBindingsAgainstLayout(groups []*bindGroupLayoutRes, targets []metalBindingTarget, requireAll bool) error {
	for _, target := range targets {
		if int(target.group) >= len(groups) {
			if requireAll {
				return fmt.Errorf("CreateRenderPipeline layout missing @group(%d) for shader binding %d", target.group, target.binding)
			}
			continue
		}
		entries := groups[target.group].entries
		idx := slices.IndexFunc(entries, func(e webgpu.BindGroupLayoutEntry) bool { return e.Binding == target.binding })
		if idx < 0 {
			if requireAll {
				return fmt.Errorf("CreateRenderPipeline layout missing @group(%d) @binding(%d)", target.group, target.binding)
			}
			continue
		}
		got := entries[idx]
		if layoutEntryKind(got) != target.kind {
			return fmt.Errorf("CreateRenderPipeline @group(%d) @binding(%d) kind mismatch with shader", target.group, target.binding)
		}
		if requireAll && got.Visibility&target.stages != target.stages {
			return fmt.Errorf("CreateRenderPipeline @group(%d) @binding(%d) visibility %#x missing shader stage %#x",
				target.group, target.binding, uint64(got.Visibility), uint64(target.stages))
		}
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (d *Device) ReleaseBuffer(h webgpu.Buffer)   { releaseTyped[*bufferRes](d, uint64(h)) }
func (d *Device) ReleaseTexture(h webgpu.Texture) { releaseTyped[*textureRes](d, uint64(h)) }
func (d *Device) ReleaseTextureView(h webgpu.TextureView) {
	releaseTyped[*textureViewRes](d, uint64(h))
}
func (d *Device) ReleaseSampler(h webgpu.Sampler) { releaseTyped[*samplerRes](d, uint64(h)) }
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
func (d *Device) ReleaseCommandBuffer(h webgpu.CommandBuffer) { releaseTyped[*cmdBufRes](d, uint64(h)) }

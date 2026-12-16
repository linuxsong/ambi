//go:build !wasm && !android && !ios

package wgpunative

import (
	"runtime"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

var textureFormats = [...]uint32{
	webgpu.TextureFormatUndefined:   0,
	webgpu.TextureFormatR8Unorm:     formatR8Unorm,
	webgpu.TextureFormatRGBA8Unorm:  formatRGBA8Unorm,
	webgpu.TextureFormatBGRA8Unorm:  formatBGRA8Unorm,
	webgpu.TextureFormatRGBA32Float: formatRGBA32Float,
}

func (d *Device) CreateBuffer(b webgpu.BufferDescriptor) webgpu.Buffer {
	return webgpu.Buffer(d.fn.deviceCreateBuffer(d.device, &bufferDescriptor{
		label: goString(b.Label), usage: uint64(b.Usage), size: b.Size,
	}))
}

func nativeExtent(s webgpu.Extent3D) extent3D {
	return extent3D{s.Width, s.Height, s.DepthOrArrayLayers}
}

func (d *Device) CreateTexture(t webgpu.TextureDescriptor) webgpu.Texture {
	return webgpu.Texture(d.fn.deviceCreateTexture(d.device, &textureDescriptor{
		label: goString(t.Label), usage: uint64(t.Usage), size: nativeExtent(t.Size),
		format: textureFormats[t.Format], dimension: textureDimension2D, mipLevelCount: 1, sampleCount: 1,
	}))
}

func (d *Device) CreateTextureView(t webgpu.Texture) webgpu.TextureView {
	return webgpu.TextureView(d.fn.textureCreateView(uintptr(t), nil))
}

func (d *Device) CreateSampler(s webgpu.SamplerDescriptor) webgpu.Sampler {
	filter := uint32(filterModeLinear)
	if s.Nearest {
		filter = filterModeNearest
	}
	return webgpu.Sampler(d.fn.deviceCreateSampler(d.device, &samplerDescriptor{
		label: goString(s.Label), addressModeU: addressModeClampToEdge, addressModeV: addressModeClampToEdge, addressModeW: addressModeClampToEdge,
		magFilter: filter, minFilter: filter, mipmapFilter: mipmapFilterModeNearest, lodMaxClamp: 32, maxAnisotropy: 1,
	}))
}

func (d *Device) CreateShaderModule(s webgpu.ShaderModuleDescriptor) webgpu.ShaderModule {
	source := shaderSourceWGSL{chain: chainedStruct{sType: sTypeShaderSourceWGSL}, code: goString(s.Code)}
	module := d.fn.deviceCreateShader(d.device, &shaderModuleDescriptor{label: goString(s.Label), nextInChain: unsafe.Pointer(&source)})
	runtime.KeepAlive(source)
	return webgpu.ShaderModule(module)
}

var blendFactors = [...]uint32{
	webgpu.BlendFactorOne:                 blendFactorOne,
	webgpu.BlendFactorSourceAlpha:         blendFactorSrcAlpha,
	webgpu.BlendFactorOneMinusSourceAlpha: blendFactorOneMinusSrcA,
}

func (d *Device) CreateRenderPipeline(p webgpu.RenderPipelineDescriptor) webgpu.RenderPipeline {
	var (
		attributes  []vertexAttribute
		layout      vertexBufferLayout
		bufferCount uintptr
		buffers     *vertexBufferLayout
	)
	// When ArrayStride == 0 && len(Attributes) == 0, the pipeline has no
	// vertex buffer (e.g. vertex pulling from storage buffers via @builtin(vertex_index)).
	if p.ArrayStride != 0 || len(p.Attributes) != 0 {
		attributes = make([]vertexAttribute, len(p.Attributes))
		for i, a := range p.Attributes {
			attributes[i] = vertexAttribute{format: vertexFormatFloat32x4, offset: a.Offset, shaderLocation: a.ShaderLocation}
		}
		layout = vertexBufferLayout{
			stepMode:       vertexStepModeInstance,
			arrayStride:    p.ArrayStride,
			attributeCount: uintptr(len(attributes)),
			attributes:     unsafe.SliceData(attributes),
		}
		bufferCount = 1
		buffers = &layout
	}
	blend := blendState{
		color: blendComponent{operation: blendOpAdd, srcFactor: blendFactors[p.SourceFactor], dstFactor: blendFactorOneMinusSrcA},
		alpha: blendComponent{operation: blendOpAdd, srcFactor: blendFactorOne, dstFactor: blendFactorOneMinusSrcA},
	}
	target := colorTargetState{format: textureFormats[p.Format], blend: &blend, writeMask: uint64(p.WriteMask)}
	fragment := fragmentState{module: uintptr(p.Module), entryPoint: goString(p.FragmentEntry), targetCount: 1, targets: &target}
	descriptor := renderPipelineDescriptor{
		label:       goString(p.Label),
		layout:      uintptr(p.Layout),
		vertex:      vertexState{module: uintptr(p.Module), entryPoint: goString(p.VertexEntry), bufferCount: bufferCount, buffers: buffers},
		primitive:   primitiveState{topology: topologyTriangleList, frontFace: frontFaceCCW, cullMode: cullModeNone},
		multisample: multisampleState{count: 1, mask: ^uint32(0)}, fragment: &fragment,
	}
	pipeline := d.fn.deviceCreatePipeline(d.device, &descriptor)
	runtime.KeepAlive(attributes)
	runtime.KeepAlive(&layout)
	runtime.KeepAlive(&descriptor)
	return webgpu.RenderPipeline(pipeline)
}

func nativeShaderStage(s webgpu.ShaderStage) uint64 {
	var flags uint64
	if s&webgpu.ShaderStageVertex != 0 {
		flags |= shaderStageVertex
	}
	if s&webgpu.ShaderStageFragment != 0 {
		flags |= shaderStageFragment
	}
	return flags
}

func (d *Device) CreateBindGroupLayout(l webgpu.BindGroupLayoutDescriptor) webgpu.BindGroupLayout {
	if l.EntryCount > uint32(len(l.Entries)) {
		return 0
	}
	for i := 0; i < int(l.EntryCount); i++ {
		for j := i + 1; j < int(l.EntryCount); j++ {
			if l.Entries[i].Binding == l.Entries[j].Binding {
				return 0
			}
		}
	}
	var entries [4]bindGroupLayoutEntry
	for i, e := range l.Entries[:l.EntryCount] {
		if e.Visibility&^(webgpu.ShaderStageVertex|webgpu.ShaderStageFragment) != 0 {
			return 0
		}
		entry := bindGroupLayoutEntry{
			binding:    e.Binding,
			visibility: nativeShaderStage(e.Visibility),
		}
		kinds := 0
		switch e.Buffer {
		case webgpu.BufferBindingNone:
		case webgpu.BufferBindingUniform:
			kinds++
			entry.buffer = bufferBindingLayout{bindingType: bufferBindingTypeUniform}
		case webgpu.BufferBindingReadOnlyStorage:
			kinds++
			entry.buffer = bufferBindingLayout{bindingType: bufferBindingTypeReadOnlyStorage}
		default:
			return 0
		}
		switch e.TextureSample {
		case webgpu.TextureSampleNone:
		case webgpu.TextureSampleFloat:
			kinds++
			// wgpu-native v29.0.1.1 panics on WGPUTextureViewDimension_Undefined.
			entry.texture = textureBindingLayout{
				sampleType:    textureSampleTypeFloat,
				viewDimension: textureViewDimension2D,
			}
		case webgpu.TextureSampleUnfilterableFloat:
			kinds++
			entry.texture = textureBindingLayout{
				sampleType:    textureSampleTypeUnfilterableFloat,
				viewDimension: textureViewDimension2D,
			}
		default:
			return 0
		}
		switch e.Sampler {
		case webgpu.SamplerBindingNone:
		case webgpu.SamplerBindingFiltering:
			kinds++
			entry.sampler = samplerBindingLayout{bindingType: samplerBindingTypeFiltering}
		default:
			return 0
		}
		if kinds != 1 {
			return 0
		}
		entries[i] = entry
	}
	var entriesPtr *bindGroupLayoutEntry
	if l.EntryCount > 0 {
		entriesPtr = &entries[0]
	}
	desc := bindGroupLayoutDescriptor{
		label:      goString(l.Label),
		entryCount: uintptr(l.EntryCount),
		entries:    entriesPtr,
	}
	handle := d.fn.deviceCreateBindGroupLay(d.device, &desc)
	runtime.KeepAlive(&entries)
	runtime.KeepAlive(&desc)
	runtime.KeepAlive(l.Label)
	return webgpu.BindGroupLayout(handle)
}

func (d *Device) CreatePipelineLayout(l webgpu.PipelineLayoutDescriptor) webgpu.PipelineLayout {
	if l.BindGroupLayoutCount > uint32(len(l.BindGroupLayouts)) {
		return 0
	}
	var layouts [2]uintptr
	for i, bgl := range l.BindGroupLayouts[:l.BindGroupLayoutCount] {
		if bgl == 0 {
			return 0
		}
		layouts[i] = uintptr(bgl)
	}
	var layoutsPtr *uintptr
	if l.BindGroupLayoutCount > 0 {
		layoutsPtr = &layouts[0]
	}
	desc := pipelineLayoutDescriptor{
		label:                goString(l.Label),
		bindGroupLayoutCount: uintptr(l.BindGroupLayoutCount),
		bindGroupLayouts:     layoutsPtr,
	}
	handle := d.fn.deviceCreatePipelineLayout(d.device, &desc)
	runtime.KeepAlive(&layouts)
	runtime.KeepAlive(&desc)
	runtime.KeepAlive(l.Label)
	return webgpu.PipelineLayout(handle)
}

func (d *Device) BindGroupLayout(p webgpu.RenderPipeline, index uint32) webgpu.BindGroupLayout {
	return webgpu.BindGroupLayout(d.fn.pipelineGetBindGroupLay(uintptr(p), index))
}

func (d *Device) CreateBindGroup(g webgpu.BindGroupDescriptor) webgpu.BindGroup {
	if g.EntryCount > uint32(len(g.Entries)) {
		return 0
	}
	for i, e := range g.Entries[:g.EntryCount] {
		d.entries[i] = bindGroupEntry{binding: e.Binding, buffer: uintptr(e.Buffer), offset: e.Offset, size: e.Size,
			textureView: uintptr(e.TextureView), sampler: uintptr(e.Sampler)}
	}
	var entriesPtr *bindGroupEntry
	if g.EntryCount > 0 {
		entriesPtr = &d.entries[0]
	}
	d.group = bindGroupDescriptor{label: goString(g.Label), layout: uintptr(g.Layout), entryCount: uintptr(g.EntryCount), entries: entriesPtr}
	group := d.fn.deviceCreateBindGroup(d.device, &d.group)
	d.group.label = stringView{}
	return webgpu.BindGroup(group)
}

func (d *Device) ReleaseTexture(handle webgpu.Texture) {
	d.fn.textureRelease(uintptr(handle))
}

func (d *Device) ReleaseTextureView(handle webgpu.TextureView) {
	d.fn.textureViewRelease(uintptr(handle))
}

func (d *Device) ReleaseSampler(handle webgpu.Sampler) {
	d.fn.samplerRelease(uintptr(handle))
}

func (d *Device) ReleaseShaderModule(handle webgpu.ShaderModule) {
	d.fn.shaderModuleRelease(uintptr(handle))
}

func (d *Device) ReleaseRenderPipeline(handle webgpu.RenderPipeline) {
	d.fn.pipelineRelease(uintptr(handle))
}

func (d *Device) ReleaseBindGroupLayout(handle webgpu.BindGroupLayout) {
	d.fn.bindGroupLayoutRelease(uintptr(handle))
}

func (d *Device) ReleasePipelineLayout(handle webgpu.PipelineLayout) {
	d.fn.pipelineLayoutRelease(uintptr(handle))
}

func (d *Device) ReleaseBindGroup(handle webgpu.BindGroup) {
	d.fn.bindGroupRelease(uintptr(handle))
}

func (d *Device) ReleaseCommandEncoder(handle webgpu.CommandEncoder) {
	d.fn.encoderRelease(uintptr(handle))
}

func (d *Device) ReleaseCommandBuffer(handle webgpu.CommandBuffer) {
	d.fn.commandBufferRelease(uintptr(handle))
}

package webgputest

import (
	"slices"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func bppOf(format webgpu.TextureFormat) uint64 {
	switch format {
	case webgpu.TextureFormatR8Unorm:
		return 1
	case webgpu.TextureFormatRGBA8Unorm, webgpu.TextureFormatBGRA8Unorm:
		return 4
	case webgpu.TextureFormatRGBA16Float:
		return 8
	case webgpu.TextureFormatRGBA32Float:
		return 16
	default:
		return 0
	}
}

func (d *Device) CreateBuffer(b webgpu.BufferDescriptor) webgpu.Buffer {
	if d.Strict {
		if b.Usage == 0 || b.Size == 0 {
			d.violation("CreateBuffer requires non-zero usage and size (usage=%#x, size=%d)", uint64(b.Usage), b.Size)
			return 0
		}
		if b.Usage&webgpu.BufferUsageMapRead != 0 && b.Usage&^(webgpu.BufferUsageMapRead|webgpu.BufferUsageCopyDestination) != 0 {
			d.violation("CreateBuffer with MapRead allows only CopyDestination (usage=%#x)", uint64(b.Usage))
			return 0
		}
	}
	id := d.create("CreateBuffer", "Buffer", b)
	if id != 0 {
		d.live[id].size = b.Size
		d.live[id].bufferUsage = b.Usage
	}
	return webgpu.Buffer(id)
}

func (d *Device) CreateTextureView(texture webgpu.Texture) webgpu.TextureView {
	texRes := d.require(uint64(texture), "Texture")
	if d.Strict {
		if texRes == nil {
			return 0
		}
		if texRes.texRetired {
			d.violation("CreateTextureView on retired texture %d", texture)
			return 0
		}
	}
	id := d.create("CreateTextureView", "TextureView", nil, uint64(texture))
	if id != 0 && texRes != nil {
		vr := d.live[id]
		vr.texFormat = texRes.texFormat
		vr.texUsage = texRes.texUsage
		vr.texWidth = texRes.texWidth
		vr.texHeight = texRes.texHeight
		vr.viewTexRes = texRes
	}
	return webgpu.TextureView(id)
}

func (d *Device) CreateRenderPipeline(p webgpu.RenderPipelineDescriptor) webgpu.RenderPipeline {
	var plRes *resource
	if d.Strict {
		if p.Layout == 0 {
			d.violation("CreateRenderPipeline requires non-zero Layout")
			return 0
		}
		if p.Format == webgpu.TextureFormatUndefined {
			d.violation("CreateRenderPipeline requires defined color Format")
			return 0
		}
		plRes = d.require(uint64(p.Layout), "PipelineLayout")
		modRes := d.require(uint64(p.Module), "ShaderModule")
		if plRes == nil || modRes == nil {
			return 0
		}
	} else {
		if p.Layout != 0 {
			plRes = d.require(uint64(p.Layout), "PipelineLayout")
		}
		d.require(uint64(p.Module), "ShaderModule")
	}
	p.Attributes = slices.Clone(p.Attributes)
	id := d.create("CreateRenderPipeline", "RenderPipeline", p)
	if id != 0 {
		if r := d.live[id]; r != nil {
			r.pipelineLayout = p.Layout
			r.pipeColorFormat = p.Format
			r.pipeArrayStride = p.ArrayStride
			r.pipeNeedsVertex = p.ArrayStride > 0 || len(p.Attributes) > 0
			if plRes != nil {
				r.layoutCount = plRes.layoutCount
				r.layouts = plRes.layouts
			}
		}
	}
	return webgpu.RenderPipeline(id)
}

func (d *Device) CreateBindGroupLayout(desc webgpu.BindGroupLayoutDescriptor) webgpu.BindGroupLayout {
	if desc.EntryCount > uint32(len(desc.Entries)) {
		d.violation("bind group layout has %d entries", desc.EntryCount)
		return 0
	}
	for i := 0; i < int(desc.EntryCount); i++ {
		for j := i + 1; j < int(desc.EntryCount); j++ {
			if desc.Entries[i].Binding == desc.Entries[j].Binding {
				d.violation("bind group layout has duplicate binding %d", desc.Entries[i].Binding)
				return 0
			}
		}
	}
	for _, e := range desc.Entries[:desc.EntryCount] {
		if e.Visibility&^(webgpu.ShaderStageVertex|webgpu.ShaderStageFragment) != 0 {
			d.violation("bind group layout entry %d has invalid visibility %#x", e.Binding, uint64(e.Visibility))
			return 0
		}
		kinds := 0
		switch e.Buffer {
		case webgpu.BufferBindingNone:
		case webgpu.BufferBindingUniform, webgpu.BufferBindingReadOnlyStorage:
			kinds++
		default:
			d.violation("bind group layout entry %d has invalid buffer binding type %d", e.Binding, e.Buffer)
			return 0
		}
		switch e.TextureSample {
		case webgpu.TextureSampleNone:
		case webgpu.TextureSampleFloat, webgpu.TextureSampleUnfilterableFloat:
			kinds++
		default:
			d.violation("bind group layout entry %d has invalid texture sample type %d", e.Binding, e.TextureSample)
			return 0
		}
		switch e.Sampler {
		case webgpu.SamplerBindingNone:
		case webgpu.SamplerBindingFiltering:
			kinds++
		default:
			d.violation("bind group layout entry %d has invalid sampler binding type %d", e.Binding, e.Sampler)
			return 0
		}
		if kinds != 1 {
			d.violation("bind group layout entry %d must specify exactly one binding kind, got %d", e.Binding, kinds)
			return 0
		}
	}
	id := d.create("CreateBindGroupLayout", "BindGroupLayout", desc)
	if id != 0 {
		if r := d.live[id]; r != nil {
			r.bglKnown = true
			r.bglCount = desc.EntryCount
			r.bglEntries = desc.Entries
		}
	}
	return webgpu.BindGroupLayout(id)
}

func (d *Device) CreatePipelineLayout(desc webgpu.PipelineLayoutDescriptor) webgpu.PipelineLayout {
	if desc.BindGroupLayoutCount > uint32(len(desc.BindGroupLayouts)) {
		d.violation("pipeline layout has %d bind group layouts", desc.BindGroupLayoutCount)
		return 0
	}
	for _, bgl := range desc.BindGroupLayouts[:desc.BindGroupLayoutCount] {
		d.require(uint64(bgl), "BindGroupLayout")
	}
	id := d.create("CreatePipelineLayout", "PipelineLayout", desc)
	if id != 0 {
		if r := d.live[id]; r != nil {
			r.layoutCount = desc.BindGroupLayoutCount
			r.layouts = desc.BindGroupLayouts
		}
	}
	return webgpu.PipelineLayout(id)
}

func (d *Device) CreateBindGroup(g webgpu.BindGroupDescriptor) webgpu.BindGroup {
	layoutRes := d.require(uint64(g.Layout), "BindGroupLayout")
	if d.Strict && layoutRes == nil {
		return 0
	}
	if g.EntryCount > uint32(len(g.Entries)) {
		d.violation("bind group has %d entries", g.EntryCount)
		return 0
	}
	entries := g.Entries[:g.EntryCount]
	for i := range entries {
		for j := i + 1; j < len(entries); j++ {
			if entries[i].Binding == entries[j].Binding {
				d.violation("bind group has duplicate binding %d", entries[i].Binding)
				return 0
			}
		}
		e := entries[i]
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
		if kinds == 0 {
			d.violation("binding %d has no resource", e.Binding)
			return 0
		}
		if kinds > 1 {
			d.violation("binding %d specifies multiple resources", e.Binding)
			return 0
		}
		switch {
		case e.Buffer != 0:
			bufRes := d.require(uint64(e.Buffer), "Buffer")
			if bufRes == nil {
				return 0
			}
			if d.Strict && bufRes.mapped {
				d.violation("binding %d buffer %d is currently mapped", e.Binding, e.Buffer)
				return 0
			}
			if e.Size == 0 {
				d.violation("binding %d buffer size must be non-zero", e.Binding)
				return 0
			}
			if e.Size == webgpu.WholeSize {
				if e.Offset >= bufRes.size {
					d.violation("binding %d offset %d out of range for buffer size %d", e.Binding, e.Offset, bufRes.size)
					return 0
				}
			} else if e.Offset > bufRes.size || e.Size > bufRes.size-e.Offset {
				d.violation("binding %d range [%d, +%d) exceeds buffer size %d", e.Binding, e.Offset, e.Size, bufRes.size)
				return 0
			}
		case e.TextureView != 0:
			vr := d.require(uint64(e.TextureView), "TextureView")
			if vr == nil {
				return 0
			}
			if d.Strict && d.isViewRetired(vr) {
				d.violation("binding %d texture view %d is retired", e.Binding, e.TextureView)
				return 0
			}
			if d.Strict && vr.texUsage&webgpu.TextureUsageTextureBinding == 0 {
				d.violation("binding %d texture view %d lacks TextureUsageTextureBinding", e.Binding, e.TextureView)
				return 0
			}
		case e.Sampler != 0:
			if d.require(uint64(e.Sampler), "Sampler") == nil {
				return 0
			}
		}
	}
	if layoutRes != nil && layoutRes.bglKnown {
		if g.EntryCount != layoutRes.bglCount {
			d.violation("bind group has %d entries, layout expects %d", g.EntryCount, layoutRes.bglCount)
			return 0
		}
		if !d.validateBindGroupEntriesAgainstLayout(entries, layoutRes.bglEntries[:layoutRes.bglCount]) {
			return 0
		}
	}
	id := d.create("CreateBindGroup", "BindGroup", g)
	if id != 0 {
		if r := d.live[id]; r != nil {
			r.bindGroupLayout = g.Layout
		}
	}
	return webgpu.BindGroup(id)
}

func (d *Device) validateBindGroupEntriesAgainstLayout(entries []webgpu.BindGroupEntry, layoutEntries []webgpu.BindGroupLayoutEntry) bool {
	for _, e := range entries {
		idx := -1
		for j := range layoutEntries {
			if layoutEntries[j].Binding == e.Binding {
				idx = j
				break
			}
		}
		if idx < 0 {
			d.violation("bind group binding %d not present in layout", e.Binding)
			return false
		}
		le := layoutEntries[idx]
		if !d.validateBufferBinding(e, le) {
			return false
		}
		if le.TextureSample != webgpu.TextureSampleNone && e.TextureView == 0 {
			d.violation("binding %d expects texture view", e.Binding)
			return false
		}
		if le.Sampler != webgpu.SamplerBindingNone && e.Sampler == 0 {
			d.violation("binding %d expects sampler", e.Binding)
			return false
		}
	}
	return true
}

func (d *Device) validateBufferBinding(e webgpu.BindGroupEntry, le webgpu.BindGroupLayoutEntry) bool {
	var wantUsage webgpu.BufferUsage
	var label string
	switch le.Buffer {
	case webgpu.BufferBindingUniform:
		wantUsage, label = webgpu.BufferUsageUniform, "uniform buffer"
	case webgpu.BufferBindingReadOnlyStorage:
		wantUsage, label = webgpu.BufferUsageStorage, "read-only storage buffer"
	default:
		return true
	}
	if e.Buffer == 0 {
		d.violation("binding %d expects %s", e.Binding, label)
		return false
	}
	bufRes := d.live[uint64(e.Buffer)]
	if bufRes != nil && bufRes.bufferUsage&wantUsage == 0 {
		d.violation("binding %d requires usage %#x, got usage %#x", e.Binding, uint64(wantUsage), uint64(bufRes.bufferUsage))
		return false
	}
	if d.Strict && e.Offset%256 != 0 {
		d.violation("binding %d offset %d must be a multiple of 256", e.Binding, e.Offset)
		return false
	}
	return true
}

func (d *Device) ReleaseTexture(texture webgpu.Texture) {
	r := d.live[uint64(texture)]
	if r != nil && r.surface != 0 {
		s := d.live[uint64(r.surface)]
		if s != nil && s.current == texture {
			if d.Strict && s.abandoned {
				d.record("ReleaseTexture", uint64(texture))
				d.violation("discard of abandoned texture %d", texture)
				return
			}
			s.current = 0
		}
	}
	d.release(uint64(texture), "Texture")
}

func (d *Device) CreateTexture(descriptor webgpu.TextureDescriptor) webgpu.Texture {
	if d.Strict {
		if bppOf(descriptor.Format) == 0 {
			d.violation("CreateTexture has invalid or undefined format %d", descriptor.Format)
			return 0
		}
		if descriptor.Usage == 0 || descriptor.Size.Width == 0 || descriptor.Size.Height == 0 {
			d.violation("CreateTexture requires non-zero usage and extent (usage=%#x, size=%+v)", uint64(descriptor.Usage), descriptor.Size)
			return 0
		}
		if d.MaxTextureDimension2D > 0 && (descriptor.Size.Width > d.MaxTextureDimension2D || descriptor.Size.Height > d.MaxTextureDimension2D) {
			d.violation("CreateTexture extent %dx%d exceeds MaxTextureDimension2D %d", descriptor.Size.Width, descriptor.Size.Height, d.MaxTextureDimension2D)
			return 0
		}
	}
	id := d.create("CreateTexture", "Texture", descriptor)
	if id != 0 {
		tr := d.live[id]
		tr.texFormat = descriptor.Format
		tr.texUsage = descriptor.Usage
		tr.texWidth = descriptor.Size.Width
		tr.texHeight = descriptor.Size.Height
	}
	return webgpu.Texture(id)
}

func (d *Device) CreateSampler(descriptor webgpu.SamplerDescriptor) webgpu.Sampler {
	return webgpu.Sampler(d.create("CreateSampler", "Sampler", descriptor))
}

func (d *Device) CreateShaderModule(descriptor webgpu.ShaderModuleDescriptor) webgpu.ShaderModule {
	return webgpu.ShaderModule(d.create("CreateShaderModule", "ShaderModule", descriptor))
}

func (d *Device) CreateCommandEncoder() webgpu.CommandEncoder {
	return webgpu.CommandEncoder(d.create("CreateCommandEncoder", "CommandEncoder", nil))
}

func (d *Device) ReleaseBuffer(handle webgpu.Buffer) {
	d.release(uint64(handle), "Buffer")
}

func (d *Device) ReleaseTextureView(handle webgpu.TextureView) {
	d.release(uint64(handle), "TextureView")
}

func (d *Device) ReleaseSampler(handle webgpu.Sampler) {
	d.release(uint64(handle), "Sampler")
}

func (d *Device) ReleaseShaderModule(handle webgpu.ShaderModule) {
	d.release(uint64(handle), "ShaderModule")
}

func (d *Device) ReleaseRenderPipeline(handle webgpu.RenderPipeline) {
	d.release(uint64(handle), "RenderPipeline")
}

func (d *Device) ReleaseBindGroupLayout(handle webgpu.BindGroupLayout) {
	d.release(uint64(handle), "BindGroupLayout")
}

func (d *Device) ReleasePipelineLayout(handle webgpu.PipelineLayout) {
	d.release(uint64(handle), "PipelineLayout")
}

func (d *Device) ReleaseBindGroup(handle webgpu.BindGroup) {
	d.release(uint64(handle), "BindGroup")
}

func (d *Device) ReleaseCommandEncoder(handle webgpu.CommandEncoder) {
	if d.Strict {
		if enc := d.live[uint64(handle)]; enc != nil && enc.kind == "CommandEncoder" && enc.encActivePass != 0 {
			d.violation("ReleaseCommandEncoder %d while RenderPassEncoder %d is active", handle, enc.encActivePass)
		}
	}
	d.release(uint64(handle), "CommandEncoder")
}

func (d *Device) ReleaseCommandBuffer(handle webgpu.CommandBuffer) {
	d.release(uint64(handle), "CommandBuffer")
}

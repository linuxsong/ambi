package webgputest

import (
	"fmt"
	"slices"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func (d *Device) requireOpenEncoder(encoder webgpu.CommandEncoder, op string) *resource {
	enc := d.require(uint64(encoder), "CommandEncoder")
	if enc == nil || !d.Strict {
		return enc
	}
	if enc.encFinished {
		d.violation("%s on finished CommandEncoder %d", op, encoder)
		return nil
	}
	if enc.encActivePass != 0 {
		d.violation("%s while RenderPassEncoder %d is active", op, enc.encActivePass)
		return nil
	}
	return enc
}

func (d *Device) validateTexRegion(op string, orig webgpu.Origin3D, size webgpu.Extent3D, tex *resource) bool {
	if orig.Z != 0 || size.DepthOrArrayLayers != 1 ||
		uint64(orig.X)+uint64(size.Width) > uint64(tex.texWidth) ||
		uint64(orig.Y)+uint64(size.Height) > uint64(tex.texHeight) {
		d.violation("%s region origin=%+v size=%+v out of bounds %dx%d", op, orig, size, tex.texWidth, tex.texHeight)
		return false
	}
	return true
}

func (d *Device) validateTexLayout(op string, bpp uint64, size webgpu.Extent3D, layout webgpu.TextureDataLayout, totalBytes uint64, requireAlign256 bool) {
	rowBytes := uint64(size.Width) * bpp
	bpr := uint64(layout.BytesPerRow)
	if requireAlign256 && bpr%256 != 0 {
		d.violation("%s BytesPerRow %d must be a multiple of 256", op, bpr)
		return
	}
	if bpr == 0 {
		if size.Height > 1 {
			d.violation("%s requires non-zero BytesPerRow for height %d", op, size.Height)
			return
		}
		bpr = rowBytes
	}
	if bpr < rowBytes {
		d.violation("%s BytesPerRow %d < rowBytes %d", op, bpr, rowBytes)
		return
	}
	if layout.RowsPerImage != 0 && layout.RowsPerImage < size.Height {
		d.violation("%s RowsPerImage %d < height %d", op, layout.RowsPerImage, size.Height)
		return
	}
	if layout.Offset > totalBytes {
		d.violation("%s offset %d exceeds byte count %d", op, layout.Offset, totalBytes)
		return
	}
	if size.Width == 0 || size.Height == 0 {
		return
	}
	rem := totalBytes - layout.Offset
	if rem < rowBytes {
		d.violation("%s offset %d rowBytes %d exceeds byte count %d", op, layout.Offset, rowBytes, totalBytes)
		return
	}
	if size.Height > 1 && bpr > (rem-rowBytes)/uint64(size.Height-1) {
		d.violation("%s offset %d layout exceeds byte count %d", op, layout.Offset, totalBytes)
		return
	}
}

func (d *Device) Submit(command webgpu.CommandBuffer) {
	d.record("Submit", uint64(command))
	alreadyFaulted := d.fault != nil || d.closed
	if command != 0 {
		if cmd := d.require(uint64(command), "CommandBuffer"); cmd != nil && d.Strict {
			if cmd.cmdSubmitted {
				d.violation("duplicate Submit of CommandBuffer %d", command)
			} else {
				cmd.cmdSubmitted = true
			}
		}
	}
	if d.Strict && alreadyFaulted {
		d.violation("Submit after fault or Close")
	}
	d.Submissions++
	if d.Submissions == d.FailSubmission {
		d.InjectFault(fmt.Errorf("webgputest: injected submission %d failure", d.Submissions))
	}
}

func (d *Device) WriteBuffer(buffer webgpu.Buffer, offset uint64, data []byte) {
	d.record("WriteBuffer", uint64(buffer), offset, uint64(len(data)))
	if !d.DiscardCalls {
		d.Calls[len(d.Calls)-1].Data = slices.Clone(data)
	}
	bufRes := d.require(uint64(buffer), "Buffer")
	if !d.Strict || bufRes == nil {
		return
	}
	if bufRes.bufferUsage&webgpu.BufferUsageCopyDestination == 0 {
		d.violation("WriteBuffer buffer %d lacks BufferUsageCopyDestination", buffer)
		return
	}
	if bufRes.mapped {
		d.violation("WriteBuffer buffer %d is currently mapped", buffer)
		return
	}
	if offset%4 != 0 || len(data)%4 != 0 {
		d.violation("WriteBuffer offset %d and size %d must be multiples of 4", offset, len(data))
		return
	}
	if offset > bufRes.size || uint64(len(data)) > bufRes.size-offset {
		d.violation("WriteBuffer range [%d, +%d) exceeds buffer size %d", offset, len(data), bufRes.size)
	}
}

func (d *Device) WriteTexture(destination webgpu.TextureCopy, data []byte, layout webgpu.TextureDataLayout, size webgpu.Extent3D) {
	d.record("WriteTexture", uint64(destination.Texture), uint64(destination.Origin.X), uint64(destination.Origin.Y),
		uint64(size.Width), uint64(size.Height), uint64(len(data)))
	if !d.DiscardCalls {
		d.Calls[len(d.Calls)-1].Data = slices.Clone(data)
	}
	texRes := d.require(uint64(destination.Texture), "Texture")
	if !d.Strict || texRes == nil {
		return
	}
	if texRes.texRetired {
		d.violation("WriteTexture on retired texture %d", destination.Texture)
		return
	}
	if texRes.texUsage&webgpu.TextureUsageCopyDestination == 0 {
		d.violation("WriteTexture texture %d lacks TextureUsageCopyDestination", destination.Texture)
		return
	}
	bpp := bppOf(texRes.texFormat)
	if bpp == 0 {
		d.violation("WriteTexture texture %d has invalid format %d", destination.Texture, texRes.texFormat)
		return
	}
	if !d.validateTexRegion("WriteTexture", destination.Origin, size, texRes) {
		return
	}
	d.validateTexLayout("WriteTexture", bpp, size, layout, uint64(len(data)), false)
}

func (d *Device) CopyTextureToTexture(encoder webgpu.CommandEncoder, source, destination webgpu.TextureCopy, size webgpu.Extent3D) {
	d.record("CopyTextureToTexture", uint64(encoder), uint64(source.Texture), uint64(destination.Texture), uint64(size.Width), uint64(size.Height))
	enc := d.requireOpenEncoder(encoder, "CopyTextureToTexture")
	src := d.require(uint64(source.Texture), "Texture")
	dst := d.require(uint64(destination.Texture), "Texture")
	if !d.Strict || enc == nil || src == nil || dst == nil {
		return
	}
	if source.Texture == destination.Texture {
		d.violation("CopyTextureToTexture source and destination texture %d must differ", source.Texture)
		return
	}
	if src.texRetired || dst.texRetired {
		d.violation("CopyTextureToTexture on retired texture (src=%d, dst=%d)", source.Texture, destination.Texture)
		return
	}
	if src.texUsage&webgpu.TextureUsageCopySource == 0 || dst.texUsage&webgpu.TextureUsageCopyDestination == 0 {
		d.violation("CopyTextureToTexture missing CopySource/CopyDestination usage")
		return
	}
	if src.texFormat != dst.texFormat {
		d.violation("CopyTextureToTexture format mismatch %d vs %d", src.texFormat, dst.texFormat)
		return
	}
	if !d.validateTexRegion("CopyTextureToTexture source", source.Origin, size, src) {
		return
	}
	d.validateTexRegion("CopyTextureToTexture destination", destination.Origin, size, dst)
}

func (d *Device) CopyTextureToBuffer(encoder webgpu.CommandEncoder, source webgpu.TextureCopy, destination webgpu.BufferCopy, size webgpu.Extent3D) {
	d.record("CopyTextureToBuffer", uint64(encoder), uint64(source.Texture), uint64(destination.Buffer), uint64(size.Width), uint64(size.Height))
	enc := d.requireOpenEncoder(encoder, "CopyTextureToBuffer")
	src := d.require(uint64(source.Texture), "Texture")
	dst := d.require(uint64(destination.Buffer), "Buffer")
	if !d.Strict || enc == nil || src == nil || dst == nil {
		return
	}
	if src.texRetired {
		d.violation("CopyTextureToBuffer on retired texture %d", source.Texture)
		return
	}
	if src.texUsage&webgpu.TextureUsageCopySource == 0 {
		d.violation("CopyTextureToBuffer texture %d lacks TextureUsageCopySource", source.Texture)
		return
	}
	if dst.bufferUsage&webgpu.BufferUsageCopyDestination == 0 {
		d.violation("CopyTextureToBuffer buffer %d lacks BufferUsageCopyDestination", destination.Buffer)
		return
	}
	if dst.mapped {
		d.violation("CopyTextureToBuffer buffer %d is currently mapped", destination.Buffer)
		return
	}
	bpp := bppOf(src.texFormat)
	if bpp == 0 {
		d.violation("CopyTextureToBuffer texture %d has invalid format %d", source.Texture, src.texFormat)
		return
	}
	if !d.validateTexRegion("CopyTextureToBuffer", source.Origin, size, src) {
		return
	}
	if destination.Layout.Offset%4 != 0 {
		d.violation("CopyTextureToBuffer offset %d must be a multiple of 4", destination.Layout.Offset)
		return
	}
	d.validateTexLayout("CopyTextureToBuffer", bpp, size, destination.Layout, dst.size, true)
}

func (d *Device) BeginRenderPass(encoder webgpu.CommandEncoder, pass webgpu.RenderPassDescriptor) webgpu.RenderPassEncoder {
	enc := d.requireOpenEncoder(encoder, "BeginRenderPass")
	vr := d.require(uint64(pass.ColorAttachment.View), "TextureView")
	if d.Strict {
		if enc == nil || vr == nil {
			return 0
		}
		if d.isViewRetired(vr) {
			d.violation("BeginRenderPass color attachment view %d is retired", pass.ColorAttachment.View)
			return 0
		}
		if vr.texUsage&webgpu.TextureUsageRenderAttachment == 0 {
			d.violation("BeginRenderPass color attachment view %d lacks TextureUsageRenderAttachment", pass.ColorAttachment.View)
			return 0
		}
	}
	id := d.create("BeginRenderPass", "RenderPassEncoder", pass, uint64(encoder))
	if id != 0 {
		if enc != nil {
			enc.encActivePass = webgpu.RenderPassEncoder(id)
		}
		if rp := d.live[id]; rp != nil {
			rp.passEncoder = encoder
			if vr != nil {
				rp.passColorFmt = vr.texFormat
				rp.passWidth = vr.texWidth
				rp.passHeight = vr.texHeight
			}
		}
	}
	return webgpu.RenderPassEncoder(id)
}

func (d *Device) Finish(encoder webgpu.CommandEncoder) webgpu.CommandBuffer {
	enc := d.requireOpenEncoder(encoder, "Finish")
	if d.Strict && enc == nil {
		return 0
	}
	id := d.create("Finish", "CommandBuffer", nil, uint64(encoder))
	if id != 0 && enc != nil {
		enc.encFinished = true
	}
	return webgpu.CommandBuffer(id)
}

func (d *Device) SetPipeline(pass webgpu.RenderPassEncoder, pipeline webgpu.RenderPipeline) {
	d.record("SetPipeline", uint64(pass), uint64(pipeline))
	rp := d.require(uint64(pass), "RenderPassEncoder")
	pipeRes := d.require(uint64(pipeline), "RenderPipeline")
	if rp != nil {
		if d.Strict && pipeRes != nil && pipeRes.pipeColorFormat != webgpu.TextureFormatUndefined && rp.passColorFmt != pipeRes.pipeColorFormat {
			d.violation("SetPipeline color format %d mismatches render pass format %d", pipeRes.pipeColorFormat, rp.passColorFmt)
		}
		rp.boundPipeline = pipeline
	}
}

func (d *Device) SetBindGroup(pass webgpu.RenderPassEncoder, index uint32, group webgpu.BindGroup) {
	d.record("SetBindGroup", uint64(pass), uint64(index), uint64(group))
	rp := d.require(uint64(pass), "RenderPassEncoder")
	d.require(uint64(group), "BindGroup")
	if rp != nil {
		if index < uint32(len(rp.boundGroups)) {
			rp.boundGroups[index] = group
		} else if d.Strict {
			d.violation("SetBindGroup index %d out of range", index)
		}
	}
}

func (d *Device) SetVertexBuffer(pass webgpu.RenderPassEncoder, slot uint32, buffer webgpu.Buffer, offset, size uint64) {
	d.record("SetVertexBuffer", uint64(pass), uint64(slot), uint64(buffer), offset, size)
	rp := d.require(uint64(pass), "RenderPassEncoder")
	bufRes := d.require(uint64(buffer), "Buffer")
	if !d.Strict || rp == nil || bufRes == nil {
		return
	}
	if slot != 0 {
		d.violation("SetVertexBuffer slot %d unsupported (only 0)", slot)
		return
	}
	if bufRes.bufferUsage&webgpu.BufferUsageVertex == 0 {
		d.violation("SetVertexBuffer buffer %d lacks BufferUsageVertex", buffer)
		return
	}
	if bufRes.mapped {
		d.violation("SetVertexBuffer buffer %d is currently mapped", buffer)
		return
	}
	if offset%4 != 0 {
		d.violation("SetVertexBuffer offset %d must be a multiple of 4", offset)
		return
	}
	effSize := size
	if size == webgpu.WholeSize {
		if offset > bufRes.size {
			d.violation("SetVertexBuffer offset %d exceeds buffer size %d", offset, bufRes.size)
			return
		}
		effSize = bufRes.size - offset
	} else if offset > bufRes.size || size > bufRes.size-offset {
		d.violation("SetVertexBuffer range [%d, +%d) exceeds buffer size %d", offset, size, bufRes.size)
		return
	}
	rp.passVertexBuf = buffer
	rp.passVertexSize = effSize
}

func (d *Device) SetScissorRect(pass webgpu.RenderPassEncoder, x, y, width, height uint32) {
	d.record("SetScissorRect", uint64(pass), uint64(x), uint64(y), uint64(width), uint64(height))
	rp := d.require(uint64(pass), "RenderPassEncoder")
	if !d.Strict || rp == nil {
		return
	}
	if uint64(x)+uint64(width) > uint64(rp.passWidth) || uint64(y)+uint64(height) > uint64(rp.passHeight) {
		d.violation("SetScissorRect (%d,%d,%d,%d) out of render target bounds %dx%d", x, y, width, height, rp.passWidth, rp.passHeight)
	}
}

func (d *Device) Draw(pass webgpu.RenderPassEncoder, vertexCount, instanceCount, firstVertex, firstInstance uint32) {
	d.record("Draw", uint64(pass), uint64(vertexCount), uint64(instanceCount), uint64(firstVertex), uint64(firstInstance))
	rp := d.require(uint64(pass), "RenderPassEncoder")
	if !d.Strict || rp == nil {
		return
	}
	if rp.boundPipeline == 0 {
		d.violation("Draw without bound RenderPipeline")
		return
	}
	pipeRes := d.live[uint64(rp.boundPipeline)]
	if pipeRes == nil {
		return
	}
	if pipeRes.pipeNeedsVertex {
		if rp.passVertexBuf == 0 {
			d.violation("Draw requires bound vertex buffer for pipeline %d", rp.boundPipeline)
		} else if instanceCount > 0 && pipeRes.pipeArrayStride > 0 &&
			uint64(firstInstance)+uint64(instanceCount) > rp.passVertexSize/pipeRes.pipeArrayStride {
			d.violation("Draw instances [%d, +%d) exceed vertex buffer capacity %d (size %d, stride %d)",
				firstInstance, instanceCount, rp.passVertexSize/pipeRes.pipeArrayStride, rp.passVertexSize, pipeRes.pipeArrayStride)
		}
	}
	if pipeRes.pipelineLayout == 0 {
		return
	}
	for slot := uint32(0); slot < pipeRes.layoutCount; slot++ {
		bg := rp.boundGroups[slot]
		if bg == 0 {
			d.violation("Draw missing @group(%d) bind group for pipeline %d", slot, rp.boundPipeline)
			continue
		}
		bgRes := d.live[uint64(bg)]
		if bgRes == nil || bgRes.bindGroupLayout != pipeRes.layouts[slot] {
			d.violation("Draw @group(%d) layout mismatch for pipeline %d", slot, rp.boundPipeline)
		}
	}
}

func (d *Device) EndRenderPass(pass webgpu.RenderPassEncoder) {
	d.record("EndRenderPass", uint64(pass))
	if rp := d.require(uint64(pass), "RenderPassEncoder"); rp != nil {
		if enc := d.live[uint64(rp.passEncoder)]; enc != nil && enc.encActivePass == pass {
			enc.encActivePass = 0
		}
		delete(d.live, uint64(pass))
	}
}

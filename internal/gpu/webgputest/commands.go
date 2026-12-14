package webgputest

import (
	"fmt"
	"slices"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func (d *Device) Submit(command webgpu.CommandBuffer) {
	d.record("Submit", uint64(command))
	if command != 0 {
		d.require(uint64(command), "CommandBuffer")
	}
	if d.Strict && (d.fault != nil || d.closed) {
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
	d.require(uint64(buffer), "Buffer")
}

func (d *Device) WriteTexture(destination webgpu.TextureCopy, data []byte, layout webgpu.TextureDataLayout, size webgpu.Extent3D) {
	d.record("WriteTexture", uint64(destination.Texture), uint64(destination.Origin.X), uint64(destination.Origin.Y),
		uint64(size.Width), uint64(size.Height), uint64(len(data)))
	if !d.DiscardCalls {
		d.Calls[len(d.Calls)-1].Data = slices.Clone(data)
	}
	d.require(uint64(destination.Texture), "Texture")
}

func (d *Device) CopyTextureToTexture(encoder webgpu.CommandEncoder, source, destination webgpu.TextureCopy, size webgpu.Extent3D) {
	d.record("CopyTextureToTexture", uint64(encoder), uint64(source.Texture), uint64(destination.Texture), uint64(size.Width), uint64(size.Height))
	d.require(uint64(encoder), "CommandEncoder")
	d.require(uint64(source.Texture), "Texture")
	d.require(uint64(destination.Texture), "Texture")
}

func (d *Device) CopyTextureToBuffer(encoder webgpu.CommandEncoder, source webgpu.TextureCopy, destination webgpu.BufferCopy, size webgpu.Extent3D) {
	d.record("CopyTextureToBuffer", uint64(encoder), uint64(source.Texture), uint64(destination.Buffer), uint64(size.Width), uint64(size.Height))
	d.require(uint64(encoder), "CommandEncoder")
	d.require(uint64(source.Texture), "Texture")
	d.require(uint64(destination.Buffer), "Buffer")
}

func (d *Device) BeginRenderPass(encoder webgpu.CommandEncoder, pass webgpu.RenderPassDescriptor) webgpu.RenderPassEncoder {
	d.require(uint64(encoder), "CommandEncoder")
	d.require(uint64(pass.ColorAttachment.View), "TextureView")
	return webgpu.RenderPassEncoder(d.create("BeginRenderPass", "RenderPassEncoder", pass, uint64(encoder)))
}

func (d *Device) Finish(encoder webgpu.CommandEncoder) webgpu.CommandBuffer {
	d.require(uint64(encoder), "CommandEncoder")
	return webgpu.CommandBuffer(d.create("Finish", "CommandBuffer", nil, uint64(encoder)))
}

func (d *Device) SetPipeline(pass webgpu.RenderPassEncoder, pipeline webgpu.RenderPipeline) {
	d.record("SetPipeline", uint64(pass), uint64(pipeline))
	rp := d.require(uint64(pass), "RenderPassEncoder")
	d.require(uint64(pipeline), "RenderPipeline")
	if rp != nil {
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
	d.require(uint64(pass), "RenderPassEncoder")
	d.require(uint64(buffer), "Buffer")
}

func (d *Device) SetScissorRect(pass webgpu.RenderPassEncoder, x, y, width, height uint32) {
	d.record("SetScissorRect", uint64(pass), uint64(x), uint64(y), uint64(width), uint64(height))
	d.require(uint64(pass), "RenderPassEncoder")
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
	if pipeRes == nil || pipeRes.pipelineLayout == 0 {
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
	if d.require(uint64(pass), "RenderPassEncoder") != nil {
		delete(d.live, uint64(pass))
	}
}

//go:build darwin && arm64 && !ios

package metalnative

import (
	"errors"
	"runtime"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func (d *Device) lookupOpenEncoderLocked(encoder webgpu.CommandEncoder, op string) (*encoderRes, bool) {
	enc, ok := lookupRes[*encoderRes](d, uint64(encoder), resCommandEncoder, op)
	if !ok {
		return nil, false
	}
	if enc.finished || enc.activePass != nil {
		d.failValidation("%s encoder %d is finished or has an active render pass", op, encoder)
		return nil, false
	}
	return enc, true
}

func (d *Device) lookupActivePassLocked(pass webgpu.RenderPassEncoder, op string) (*renderPassRes, bool) {
	rp, ok := lookupRes[*renderPassRes](d, uint64(pass), resRenderPassEncoder, op)
	if !ok {
		return nil, false
	}
	if rp.enc == nil || rp.enc.activePass != rp {
		d.failValidation("%s pass %d is not active", op, pass)
		return nil, false
	}
	return rp, true
}

func (d *Device) validateTexRegionLocked(op string, tex *textureRes, orig webgpu.Origin3D, size webgpu.Extent3D) bool {
	if orig.Z != 0 || size.DepthOrArrayLayers != 1 ||
		uint64(orig.X)+uint64(size.Width) > uint64(tex.width) ||
		uint64(orig.Y)+uint64(size.Height) > uint64(tex.height) {
		d.failValidation("%s region origin=%+v size=%+v out of bounds %dx%d", op, orig, size, tex.width, tex.height)
		return false
	}
	return true
}

func (d *Device) validateTexLayoutLocked(op string, bpp uint64, size webgpu.Extent3D, layout webgpu.TextureDataLayout, totalBytes uint64) (uint64, bool) {
	rowBytes := uint64(size.Width) * bpp
	bpr := uint64(layout.BytesPerRow)
	if bpr == 0 {
		if size.Height != 1 {
			d.failValidation("%s requires non-zero BytesPerRow for height %d", op, size.Height)
			return 0, false
		}
		bpr = rowBytes
	}
	if bpr < rowBytes {
		d.failValidation("%s BytesPerRow %d < rowBytes %d", op, bpr, rowBytes)
		return 0, false
	}
	if layout.RowsPerImage != 0 && layout.RowsPerImage < size.Height {
		d.failValidation("%s RowsPerImage %d < height %d", op, layout.RowsPerImage, size.Height)
		return 0, false
	}
	needed := (uint64(size.Height)-1)*bpr + rowBytes
	if layout.Offset > totalBytes || totalBytes-layout.Offset < needed {
		d.failValidation("%s offset=%d needed=%d exceeds byte count %d", op, layout.Offset, needed, totalBytes)
		return 0, false
	}
	return bpr, true
}

func (d *Device) runBlitLocked(enc *encoderRes, fn func(blit uintptr)) {
	var failed bool
	d.rt.withAutoreleasePool(func() {
		blit := d.rt.msgID(enc.mtlCmdBuf, d.rt.selBlitCommandEncoder)
		if blit == 0 {
			failed = true
			return
		}
		fn(blit)
		d.rt.msgVoid(blit, d.rt.selEndEncoding)
	})
	if failed {
		d.recordFault(webgpu.StageDevice, errors.New("metal: blitCommandEncoder returned nil"))
	}
}

func (d *Device) WriteBuffer(buffer webgpu.Buffer, offset uint64, data []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	buf, ok := lookupRes[*bufferRes](d, uint64(buffer), resBuffer, "WriteBuffer")
	if !ok {
		return
	}
	if buf.usage&webgpu.BufferUsageCopyDestination == 0 {
		d.failValidation("WriteBuffer buffer %d lacks BufferUsageCopyDestination", buffer)
		return
	}
	n := uint64(len(data))
	if offset > buf.size || n > buf.size-offset {
		d.failValidation("WriteBuffer range [%d, +%d) exceeds buffer size %d", offset, n, buf.size)
		return
	}
	if n == 0 {
		return
	}
	if buf.lastSubmitSeq > d.completedSeq {
		d.drainPendingLocked()
		if d.unusableLocked() {
			return
		}
	}
	copy(unsafe.Slice((*byte)(buf.contents), buf.size)[offset:offset+n], data)
	runtime.KeepAlive(data)
}

func (d *Device) WriteTexture(destination webgpu.TextureCopy, data []byte, layout webgpu.TextureDataLayout, size webgpu.Extent3D) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	tex, ok := lookupRes[*textureRes](d, uint64(destination.Texture), resTexture, "WriteTexture")
	if !ok {
		return
	}
	if tex.usage&webgpu.TextureUsageCopyDestination == 0 {
		d.failValidation("WriteTexture texture %d lacks TextureUsageCopyDestination", destination.Texture)
		return
	}
	if !d.validateTexRegionLocked("WriteTexture", tex, destination.Origin, size) || size.Width == 0 || size.Height == 0 {
		return
	}
	bpr, ok := d.validateTexLayoutLocked("WriteTexture", tex.bpp, size, layout, uint64(len(data)))
	if !ok {
		return
	}
	if tex.lastSubmitSeq > d.completedSeq {
		d.drainPendingLocked()
		if d.unusableLocked() {
			return
		}
	}
	region := mtlRegion{
		Origin: mtlOrigin{X: uint64(destination.Origin.X), Y: uint64(destination.Origin.Y)},
		Size:   mtlSize{Width: uint64(size.Width), Height: uint64(size.Height), Depth: 1},
	}
	d.rt.msgVoidReplaceRegion(tex.mtlTex, d.rt.selReplaceRegionMipBytesBPR, &region, 0, unsafe.Pointer(unsafe.SliceData(data[layout.Offset:])), bpr)
	runtime.KeepAlive(&region)
	runtime.KeepAlive(data)
}

func (d *Device) CreateCommandEncoder() webgpu.CommandEncoder {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	var cb uintptr
	d.rt.withAutoreleasePool(func() {
		if cb = d.rt.msgID(d.queue, d.rt.selCommandBuffer); cb != 0 {
			d.rt.retain(cb)
		}
	})
	if cb == 0 {
		d.recordFault(webgpu.StageDevice, errors.New("metal: queue.commandBuffer returned nil"))
		return 0
	}
	enc := &encoderRes{mtlCmdBuf: cb}
	enc.refs = enc.inlineRefs[:0]
	return webgpu.CommandEncoder(d.registerLocked(resCommandEncoder, "encoder", enc))
}

func (d *Device) CopyTextureToTexture(encoder webgpu.CommandEncoder, source, destination webgpu.TextureCopy, size webgpu.Extent3D) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	enc, ok := d.lookupOpenEncoderLocked(encoder, "CopyTextureToTexture")
	if !ok {
		return
	}
	srcTex, ok := lookupRes[*textureRes](d, uint64(source.Texture), resTexture, "CopyTextureToTexture")
	if !ok {
		return
	}
	dstTex, ok := lookupRes[*textureRes](d, uint64(destination.Texture), resTexture, "CopyTextureToTexture")
	if !ok {
		return
	}
	if srcTex.usage&webgpu.TextureUsageCopySource == 0 || dstTex.usage&webgpu.TextureUsageCopyDestination == 0 {
		d.failValidation("CopyTextureToTexture missing CopySource/CopyDestination usage")
		return
	}
	if srcTex.format != dstTex.format {
		d.failValidation("CopyTextureToTexture format mismatch (%d vs %d)", srcTex.format, dstTex.format)
		return
	}
	if !d.validateTexRegionLocked("CopyTextureToTexture", srcTex, source.Origin, size) ||
		!d.validateTexRegionLocked("CopyTextureToTexture", dstTex, destination.Origin, size) {
		return
	}
	if srcTex == dstTex {
		overlapX := uint64(source.Origin.X) < uint64(destination.Origin.X)+uint64(size.Width) &&
			uint64(destination.Origin.X) < uint64(source.Origin.X)+uint64(size.Width)
		overlapY := uint64(source.Origin.Y) < uint64(destination.Origin.Y)+uint64(size.Height) &&
			uint64(destination.Origin.Y) < uint64(source.Origin.Y)+uint64(size.Height)
		if overlapX && overlapY {
			d.failValidation("CopyTextureToTexture overlapping copy on the same texture")
			return
		}
	}
	if size.Width == 0 || size.Height == 0 {
		return
	}

	enc.trackRef(d, srcTex)
	enc.trackRef(d, dstTex)
	d.runBlitLocked(enc, func(blit uintptr) {
		sOrig := mtlOrigin{X: uint64(source.Origin.X), Y: uint64(source.Origin.Y)}
		sSize := mtlSize{Width: uint64(size.Width), Height: uint64(size.Height), Depth: 1}
		dOrig := mtlOrigin{X: uint64(destination.Origin.X), Y: uint64(destination.Origin.Y)}
		d.rt.msgVoidCopyTexToTex(blit, d.rt.selCopyFromTexToTex,
			srcTex.mtlTex, 0, 0, &sOrig, &sSize, dstTex.mtlTex, 0, 0, &dOrig)
		runtime.KeepAlive(&sOrig)
		runtime.KeepAlive(&sSize)
		runtime.KeepAlive(&dOrig)
	})
}

func (d *Device) CopyTextureToBuffer(encoder webgpu.CommandEncoder, source webgpu.TextureCopy, destination webgpu.BufferCopy, size webgpu.Extent3D) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	enc, ok := d.lookupOpenEncoderLocked(encoder, "CopyTextureToBuffer")
	if !ok {
		return
	}
	srcTex, ok := lookupRes[*textureRes](d, uint64(source.Texture), resTexture, "CopyTextureToBuffer")
	if !ok {
		return
	}
	dstBuf, ok := lookupRes[*bufferRes](d, uint64(destination.Buffer), resBuffer, "CopyTextureToBuffer")
	if !ok {
		return
	}
	if srcTex.usage&webgpu.TextureUsageCopySource == 0 || dstBuf.usage&webgpu.BufferUsageCopyDestination == 0 {
		d.failValidation("CopyTextureToBuffer missing CopySource/CopyDestination usage")
		return
	}
	if !d.validateTexRegionLocked("CopyTextureToBuffer", srcTex, source.Origin, size) || size.Width == 0 || size.Height == 0 {
		return
	}
	bpr, ok := d.validateTexLayoutLocked("CopyTextureToBuffer", srcTex.bpp, size, destination.Layout, dstBuf.size)
	if !ok {
		return
	}

	enc.trackRef(d, srcTex)
	enc.trackRef(d, dstBuf)
	d.runBlitLocked(enc, func(blit uintptr) {
		sOrig := mtlOrigin{X: uint64(source.Origin.X), Y: uint64(source.Origin.Y)}
		sSize := mtlSize{Width: uint64(size.Width), Height: uint64(size.Height), Depth: 1}
		d.rt.msgVoidCopyTexToBuf(blit, d.rt.selCopyFromTexToBuf,
			srcTex.mtlTex, 0, 0, &sOrig, &sSize, dstBuf.mtlBuf, destination.Layout.Offset, bpr, bpr*uint64(size.Height))
		runtime.KeepAlive(&sOrig)
		runtime.KeepAlive(&sSize)
	})
}

func (d *Device) BeginRenderPass(encoder webgpu.CommandEncoder, pass webgpu.RenderPassDescriptor) webgpu.RenderPassEncoder {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	enc, ok := d.lookupOpenEncoderLocked(encoder, "BeginRenderPass")
	if !ok {
		return 0
	}
	tv, ok := lookupRes[*textureViewRes](d, uint64(pass.ColorAttachment.View), resTextureView, "BeginRenderPass")
	if !ok {
		return 0
	}
	if tv.tex == nil || tv.tex.usage&webgpu.TextureUsageRenderAttachment == 0 {
		d.failValidation("BeginRenderPass attachment texture lacks TextureUsageRenderAttachment")
		return 0
	}
	if pass.ColorAttachment.LoadOperation != webgpu.LoadOperationClear || pass.ColorAttachment.StoreOperation != webgpu.StoreOperationStore {
		d.failValidation("BeginRenderPass unsupported load/store operation (%d/%d)", pass.ColorAttachment.LoadOperation, pass.ColorAttachment.StoreOperation)
		return 0
	}

	var mtlEnc uintptr
	d.rt.withAutoreleasePool(func() {
		rpd := d.rt.msgID(d.rt.clsMTLRenderPassDesc, d.rt.selRenderPassDescriptor)
		if rpd == 0 {
			return
		}
		ca0 := d.rt.msgIDU64(d.rt.msgID(rpd, d.rt.selColorAttachments), d.rt.selObjectAtSubscript, 0)
		d.rt.msgVoidPtr(ca0, d.rt.selSetTexture, tv.tex.mtlTex)
		d.rt.msgVoidU64(ca0, d.rt.selSetLoadAction, mtlLoadActionClear)
		d.rt.msgVoidU64(ca0, d.rt.selSetStoreAction, mtlStoreActionStore)
		cv := pass.ColorAttachment.ClearValue
		d.rt.msgVoidClearColor(ca0, d.rt.selSetClearColor, mtlClearColor{cv.Red, cv.Green, cv.Blue, cv.Alpha})
		if mtlEnc = d.rt.msgIDPtr(enc.mtlCmdBuf, d.rt.selRenderCommandEncoderWithDesc, rpd); mtlEnc != 0 {
			d.rt.retain(mtlEnc)
		}
	})
	if mtlEnc == 0 {
		d.recordFault(webgpu.StageDevice, errors.New("metal: renderCommandEncoderWithDescriptor returned nil"))
		return 0
	}

	enc.trackRef(d, tv)
	enc.trackRef(d, tv.tex)
	d.incRefLocked(enc)
	d.incRefLocked(tv)
	rp := &renderPassRes{
		enc: enc, mtlEnc: mtlEnc, targetView: tv,
		rtWidth: tv.tex.width, rtHeight: tv.tex.height, rtFormat: tv.tex.format,
	}
	enc.activePass = rp
	return webgpu.RenderPassEncoder(d.registerLocked(resRenderPassEncoder, pass.Label, rp))
}

func (d *Device) SetPipeline(pass webgpu.RenderPassEncoder, pipeline webgpu.RenderPipeline) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	rp, ok := d.lookupActivePassLocked(pass, "SetPipeline")
	if !ok {
		return
	}
	p, ok := lookupRes[*pipelineRes](d, uint64(pipeline), resRenderPipeline, "SetPipeline")
	if !ok {
		return
	}
	if p.colorFormat != rp.rtFormat {
		d.failValidation("SetPipeline format %d does not match render target format %d", p.colorFormat, rp.rtFormat)
		return
	}
	rp.boundPipe = p
	rp.enc.trackRef(d, p)
}

func (d *Device) SetBindGroup(pass webgpu.RenderPassEncoder, index uint32, group webgpu.BindGroup) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	rp, ok := d.lookupActivePassLocked(pass, "SetBindGroup")
	if !ok {
		return
	}
	bg, ok := lookupRes[*bindGroupRes](d, uint64(group), resBindGroup, "SetBindGroup")
	if !ok {
		return
	}
	if int(index) >= len(rp.boundGroups) {
		d.failValidation("SetBindGroup index %d out of range", index)
		return
	}
	rp.boundGroups[index] = bg
	rp.appliedGroups[index] = nil
	rp.enc.trackRef(d, bg)
	for i := range bg.entries {
		e := &bg.entries[i]
		if e.buf != nil {
			rp.enc.trackRef(d, e.buf)
		}
		if e.texView != nil {
			rp.enc.trackRef(d, e.texView)
			if e.texView.tex != nil {
				rp.enc.trackRef(d, e.texView.tex)
			}
		}
		if e.sampler != nil {
			rp.enc.trackRef(d, e.sampler)
		}
	}
}

func (d *Device) SetVertexBuffer(pass webgpu.RenderPassEncoder, slot uint32, buffer webgpu.Buffer, offset, size uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	rp, ok := d.lookupActivePassLocked(pass, "SetVertexBuffer")
	if !ok {
		return
	}
	buf, ok := lookupRes[*bufferRes](d, uint64(buffer), resBuffer, "SetVertexBuffer")
	if !ok {
		return
	}
	if slot != 0 {
		d.failValidation("SetVertexBuffer slot %d unsupported (only slot 0 supported)", slot)
		return
	}
	if buf.usage&webgpu.BufferUsageVertex == 0 {
		d.failValidation("SetVertexBuffer buffer %d lacks BufferUsageVertex", buffer)
		return
	}
	boundSize, ok := d.validateBufferRangeLocked("SetVertexBuffer", buf.size, offset, size, true)
	if !ok {
		return
	}
	rp.boundVBuf, rp.vbufOffset, rp.vbufBoundSize = buf, offset, boundSize
	rp.enc.trackRef(d, buf)
}

func (d *Device) SetScissorRect(pass webgpu.RenderPassEncoder, x, y, width, height uint32) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	rp, ok := d.lookupActivePassLocked(pass, "SetScissorRect")
	if !ok {
		return
	}
	if uint64(x)+uint64(width) > uint64(rp.rtWidth) || uint64(y)+uint64(height) > uint64(rp.rtHeight) {
		d.failValidation("SetScissorRect (%d,%d,%d,%d) exceeds render target %dx%d", x, y, width, height, rp.rtWidth, rp.rtHeight)
		return
	}
	scissor := mtlScissorRect{X: uint64(x), Y: uint64(y), Width: uint64(width), Height: uint64(height)}
	d.rt.msgVoidScissor(rp.mtlEnc, d.rt.selSetScissorRect, &scissor)
	runtime.KeepAlive(&scissor)
}

func (d *Device) Draw(pass webgpu.RenderPassEncoder, vertexCount, instanceCount, firstVertex, firstInstance uint32) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	rp, ok := d.lookupActivePassLocked(pass, "Draw")
	if !ok {
		return
	}
	p := rp.boundPipe
	if p == nil {
		d.failValidation("Draw without bound RenderPipeline")
		return
	}

	groupCount := len(p.inferredGroups)
	if p.layout != nil {
		groupCount = len(p.layout.groups)
	}
	for g := 0; g < groupCount; g++ {
		bg := rp.boundGroups[g]
		if bg == nil {
			d.failValidation("Draw missing @group(%d) bind group", g)
			return
		}
		if p.layout != nil {
			if bg.layout != p.layout.groups[g] {
				d.failValidation("Draw @group(%d) bind group layout mismatch", g)
				return
			}
		} else if !entriesCompatible(bg.layout.entries, p.inferredGroups[g]) {
			d.failValidation("Draw @group(%d) bind group incompatible with inferred pipeline layout", g)
			return
		}
	}

	if p.needsVertexBuffer {
		if rp.boundVBuf == nil {
			d.failValidation("Draw requires vertex buffer on slot 0")
			return
		}
		if instanceCount > 0 {
			if needed := (uint64(firstInstance) + uint64(instanceCount)) * p.arrayStride; needed > rp.vbufBoundSize {
				d.failValidation("Draw instance range (%d+%d)*%d=%d exceeds bound vertex size %d",
					firstInstance, instanceCount, p.arrayStride, needed, rp.vbufBoundSize)
				return
			}
		}
	}

	pipeChanged := rp.appliedPipe != p
	if pipeChanged {
		d.rt.msgVoidPtr(rp.mtlEnc, d.rt.selSetRenderPipelineState, p.mtlPipe)
		rp.appliedPipe = p
	}
	for g := 0; g < groupCount; g++ {
		if bg := rp.boundGroups[g]; pipeChanged || rp.appliedGroups[g] != bg {
			d.applyBindGroupLocked(rp, p, uint32(g), bg)
			rp.appliedGroups[g] = bg
		}
	}
	if p.needsVertexBuffer && (pipeChanged || rp.appliedVBuf != rp.boundVBuf || rp.appliedVBufOff != rp.vbufOffset) {
		d.rt.msgVoidPtrU64U64(rp.mtlEnc, d.rt.selSetVertexBufferOffAt, rp.boundVBuf.mtlBuf, rp.vbufOffset, uint64(p.vertexBufferIndex))
		rp.appliedVBuf, rp.appliedVBufOff = rp.boundVBuf, rp.vbufOffset
	}
	if vertexCount == 0 || instanceCount == 0 {
		return
	}
	d.rt.msgVoidDrawInstanced(rp.mtlEnc, d.rt.selDrawPrimitivesInstanced,
		mtlPrimitiveTypeTriangle, uint64(firstVertex), uint64(vertexCount), uint64(instanceCount), uint64(firstInstance))
}

func (d *Device) applyBindGroupLocked(rp *renderPassRes, p *pipelineRes, group uint32, bg *bindGroupRes) {
	for i := range bg.entries {
		e := &bg.entries[i]
		target, ok := findMetalTarget(p.shader.spec.bindings, group, e.binding)
		if !ok {
			continue
		}
		idx := uint64(target.index)
		vs, fs := e.visibility&webgpu.ShaderStageVertex != 0, e.visibility&webgpu.ShaderStageFragment != 0
		switch target.kind {
		case bindingBuffer:
			if vs {
				d.rt.msgVoidPtrU64U64(rp.mtlEnc, d.rt.selSetVertexBufferOffAt, e.buf.mtlBuf, e.offset, idx)
			}
			if fs {
				d.rt.msgVoidPtrU64U64(rp.mtlEnc, d.rt.selSetFragmentBufferOffAt, e.buf.mtlBuf, e.offset, idx)
			}
		case bindingTexture:
			if vs {
				d.rt.msgVoidPtrU64(rp.mtlEnc, d.rt.selSetVertexTextureAt, e.texView.tex.mtlTex, idx)
			}
			if fs {
				d.rt.msgVoidPtrU64(rp.mtlEnc, d.rt.selSetFragmentTextureAt, e.texView.tex.mtlTex, idx)
			}
		case bindingSampler:
			if vs {
				d.rt.msgVoidPtrU64(rp.mtlEnc, d.rt.selSetVertexSamplerAt, e.sampler.mtlSamp, idx)
			}
			if fs {
				d.rt.msgVoidPtrU64(rp.mtlEnc, d.rt.selSetFragmentSamplerAt, e.sampler.mtlSamp, idx)
			}
		}
	}
}

func findMetalTarget(targets []metalBindingTarget, group, binding uint32) (metalBindingTarget, bool) {
	for _, t := range targets {
		if t.group == group && t.binding == binding {
			return t, true
		}
	}
	return metalBindingTarget{}, false
}

func entriesCompatible(actual, want []webgpu.BindGroupLayoutEntry) bool {
	if len(actual) != len(want) {
		return false
	}
	for _, w := range want {
		matched := false
		for _, a := range actual {
			if a == w {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func (d *Device) EndRenderPass(pass webgpu.RenderPassEncoder) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed && !d.closing {
		return
	}
	rpr, ok := d.lookupLocked(uint64(pass), resRenderPassEncoder)
	if !ok {
		if !d.unusableLocked() {
			d.failValidation("EndRenderPass invalid or duplicate pass %d", pass)
		}
		return
	}
	if rp := rpr.(*renderPassRes); rp.enc != nil {
		rp.enc.closeActivePassLocked(d)
	}
}

func (d *Device) Finish(encoder webgpu.CommandEncoder) webgpu.CommandBuffer {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed && !d.closing {
		return 0
	}
	er, ok := d.lookupLocked(uint64(encoder), resCommandEncoder)
	if !ok {
		if !d.unusableLocked() {
			d.failValidation("Finish invalid encoder %d", encoder)
		}
		return 0
	}
	enc := er.(*encoderRes)
	if enc.finished {
		if !d.unusableLocked() {
			d.failValidation("Finish encoder %d already finished", encoder)
		}
		return 0
	}
	if enc.activePass != nil {
		enc.closeActivePassLocked(d)
		enc.finished = true
		d.rt.release(enc.mtlCmdBuf)
		enc.mtlCmdBuf = 0
		enc.releaseAllRefsLocked(d)
		if !d.unusableLocked() {
			d.failValidation("Finish encoder %d while render pass still open", encoder)
		}
		return 0
	}
	enc.finished = true
	if d.unusableLocked() {
		d.rt.release(enc.mtlCmdBuf)
		enc.mtlCmdBuf = 0
		enc.releaseAllRefsLocked(d)
		return 0
	}

	cb := enc.mtlCmdBuf
	enc.mtlCmdBuf = 0
	var refs []managedRes
	if len(enc.refs) > 0 {
		refs = append([]managedRes(nil), enc.refs...)
	}
	enc.refs = enc.inlineRefs[:0]
	return webgpu.CommandBuffer(d.registerLocked(resCommandBuffer, "cmdbuf", &cmdBufRes{mtlCmdBuf: cb, refs: refs}))
}

func (d *Device) Submit(command webgpu.CommandBuffer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	cmd, ok := lookupRes[*cmdBufRes](d, uint64(command), resCommandBuffer, "Submit")
	if !ok {
		return
	}
	if cmd.submitted {
		d.failValidation("Submit command buffer %d more than once", command)
		return
	}
	d.drainPendingLocked()
	if d.unusableLocked() {
		return
	}

	cmd.submitted = true
	seq := d.nextSeq
	d.nextSeq++
	cmd.lastSubmitSeq = seq
	for _, r := range cmd.refs {
		if r != nil && seq > r.header().lastSubmitSeq {
			r.header().lastSubmitSeq = seq
		}
	}
	d.incRefLocked(cmd)
	d.pending, d.pendingSeq, d.pendingCmd, d.pendingRefs = cmd.mtlCmdBuf, seq, cmd, cmd.refs
	cmd.refs = nil
	d.rt.msgVoid(d.pending, d.rt.selCommit)
}

func (d *Device) MapRead(buffer webgpu.Buffer, offset, size uint64, done func([]byte, error)) {
	if done == nil {
		return
	}
	d.mu.Lock()
	failLocked := func(err error) {
		d.mu.Unlock()
		done(nil, err)
	}
	if d.closed || d.closing {
		failLocked(webgpu.WrapStage(webgpu.StageDevice, errors.New("metal: MapRead on closed device")))
		return
	}
	if err := d.Fault(); err != nil {
		failLocked(err)
		return
	}
	buf, ok := lookupRes[*bufferRes](d, uint64(buffer), resBuffer, "MapRead")
	if !ok {
		failLocked(d.Fault())
		return
	}
	if buf.usage&webgpu.BufferUsageMapRead == 0 {
		d.failValidation("MapRead buffer %d lacks BufferUsageMapRead", buffer)
		failLocked(d.Fault())
		return
	}
	if buf.mappedCount > 0 {
		d.failValidation("MapRead buffer %d is already mapped", buffer)
		failLocked(d.Fault())
		return
	}
	readLen, ok := d.validateBufferRangeLocked("MapRead", buf.size, offset, size, true)
	if !ok {
		failLocked(d.Fault())
		return
	}
	if buf.lastSubmitSeq > d.completedSeq {
		d.drainPendingLocked()
		if err := d.Fault(); err != nil {
			failLocked(err)
			return
		}
	}

	view := []byte{}
	if readLen > 0 {
		view = unsafe.Slice((*byte)(buf.contents), buf.size)[offset : offset+readLen]
	}
	buf.mappedCount++
	node := &mappedReadNode{buf: buf, prev: d.reading}
	d.reading = node
	d.mu.Unlock()

	done(view, nil)

	d.mu.Lock()
	d.removeMappedReadNodeLocked(node)
	buf.mappedCount--
	if buf.mappedCount == 0 && buf.releaseOnUnmap {
		buf.releaseOnUnmap = false
		if buf.refCount == 0 {
			d.finalizeZeroRefLocked(buf)
		}
	}
	if d.closing && d.reading == nil {
		d.finishCloseLocked()
	}
	d.mu.Unlock()
}

func (d *Device) removeMappedReadNodeLocked(target *mappedReadNode) {
	for pp := &d.reading; *pp != nil; pp = &(*pp).prev {
		if *pp == target {
			*pp = target.prev
			target.prev = nil
			return
		}
	}
}

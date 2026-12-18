//go:build darwin && arm64 && !ios

package metalnative

import (
	"errors"
	"math"
	"runtime"
	"slices"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func (d *Device) lookupOpenEncoderLocked(encoder webgpu.CommandEncoder, op string) (*encoderRes, bool) {
	enc, ok := lookup[*encoderRes](d, uint64(encoder), op)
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
	rp, ok := lookup[*renderPassRes](d, uint64(pass), op)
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
	buf, ok := lookup[*bufferRes](d, uint64(buffer), "WriteBuffer")
	if !ok {
		return
	}
	if buf.mappedCount > 0 {
		d.failValidation("WriteBuffer buffer %d is currently mapped", buffer)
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
	tex, ok := lookup[*textureRes](d, uint64(destination.Texture), "WriteTexture")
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
	rowBytes := uint64(size.Width) * tex.bpp
	if size.Height == 1 {
		region := mtlRegion{
			Origin: mtlOrigin{X: uint64(destination.Origin.X), Y: uint64(destination.Origin.Y)},
			Size:   mtlSize{Width: uint64(size.Width), Height: 1, Depth: 1},
		}
		d.rt.msgVoidReplaceRegion(tex.mtlTex, d.rt.selReplaceRegionMipBytesBPR, &region, 0, unsafe.Pointer(unsafe.SliceData(data[layout.Offset:])), rowBytes)
		runtime.KeepAlive(&region)
		runtime.KeepAlive(data)
		return
	}
	if bpr%tex.bpp != 0 {
		for y := uint64(0); y < uint64(size.Height); y++ {
			region := mtlRegion{
				Origin: mtlOrigin{X: uint64(destination.Origin.X), Y: uint64(destination.Origin.Y) + y},
				Size:   mtlSize{Width: uint64(size.Width), Height: 1, Depth: 1},
			}
			rowStart := layout.Offset + y*bpr
			d.rt.msgVoidReplaceRegion(tex.mtlTex, d.rt.selReplaceRegionMipBytesBPR, &region, 0, unsafe.Pointer(unsafe.SliceData(data[rowStart:])), rowBytes)
			runtime.KeepAlive(&region)
		}
		runtime.KeepAlive(data)
		return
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
	enc.touched = enc.inlineTouched[:0]
	return webgpu.CommandEncoder(d.registerLocked(enc))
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
	srcTex, ok := lookup[*textureRes](d, uint64(source.Texture), "CopyTextureToTexture")
	if !ok {
		return
	}
	dstTex, ok := lookup[*textureRes](d, uint64(destination.Texture), "CopyTextureToTexture")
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

	enc.touch(&srcTex.lastSubmitSeq)
	enc.touch(&dstTex.lastSubmitSeq)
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
	srcTex, ok := lookup[*textureRes](d, uint64(source.Texture), "CopyTextureToBuffer")
	if !ok {
		return
	}
	dstBuf, ok := lookup[*bufferRes](d, uint64(destination.Buffer), "CopyTextureToBuffer")
	if !ok {
		return
	}
	if dstBuf.mappedCount > 0 {
		d.failValidation("CopyTextureToBuffer buffer %d is currently mapped", destination.Buffer)
		return
	}
	if srcTex.usage&webgpu.TextureUsageCopySource == 0 || dstBuf.usage&webgpu.BufferUsageCopyDestination == 0 {
		d.failValidation("CopyTextureToBuffer missing CopySource/CopyDestination usage")
		return
	}
	if !d.validateTexRegionLocked("CopyTextureToBuffer", srcTex, source.Origin, size) {
		return
	}
	if destination.Layout.Offset%srcTex.bpp != 0 {
		d.failValidation("CopyTextureToBuffer offset %d must be aligned to texel size %d", destination.Layout.Offset, srcTex.bpp)
		return
	}
	if destination.Layout.BytesPerRow != 0 && destination.Layout.BytesPerRow%256 != 0 {
		d.failValidation("CopyTextureToBuffer BytesPerRow %d must be a multiple of 256", destination.Layout.BytesPerRow)
		return
	}
	if size.Width == 0 || size.Height == 0 {
		return
	}
	bpr, ok := d.validateTexLayoutLocked("CopyTextureToBuffer", srcTex.bpp, size, destination.Layout, dstBuf.size)
	if !ok {
		return
	}
	if bpr%srcTex.bpp != 0 {
		d.failValidation("CopyTextureToBuffer BytesPerRow %d must be aligned to texel size %d", bpr, srcTex.bpp)
		return
	}

	enc.touch(&srcTex.lastSubmitSeq)
	enc.touch(&dstBuf.lastSubmitSeq)
	const metalMaxBlitBytesPerRowPixels = 32768
	rowBytes := uint64(size.Width) * srcTex.bpp
	maxBlitBPR := metalMaxBlitBytesPerRowPixels * srcTex.bpp
	d.runBlitLocked(enc, func(blit uintptr) {
		if size.Height == 1 {
			sOrig := mtlOrigin{X: uint64(source.Origin.X), Y: uint64(source.Origin.Y)}
			sSize := mtlSize{Width: uint64(size.Width), Height: 1, Depth: 1}
			d.rt.msgVoidCopyTexToBuf(blit, d.rt.selCopyFromTexToBuf,
				srcTex.mtlTex, 0, 0, &sOrig, &sSize, dstBuf.mtlBuf, destination.Layout.Offset, rowBytes, 0)
			runtime.KeepAlive(&sOrig)
			runtime.KeepAlive(&sSize)
			return
		}
		if bpr > maxBlitBPR {
			sSize := mtlSize{Width: uint64(size.Width), Height: 1, Depth: 1}
			for y := uint64(0); y < uint64(size.Height); y++ {
				sOrig := mtlOrigin{X: uint64(source.Origin.X), Y: uint64(source.Origin.Y) + y}
				d.rt.msgVoidCopyTexToBuf(blit, d.rt.selCopyFromTexToBuf,
					srcTex.mtlTex, 0, 0, &sOrig, &sSize, dstBuf.mtlBuf, destination.Layout.Offset+y*bpr, rowBytes, 0)
				runtime.KeepAlive(&sOrig)
			}
			runtime.KeepAlive(&sSize)
			return
		}
		sOrig := mtlOrigin{X: uint64(source.Origin.X), Y: uint64(source.Origin.Y)}
		sSize := mtlSize{Width: uint64(size.Width), Height: uint64(size.Height), Depth: 1}
		d.rt.msgVoidCopyTexToBuf(blit, d.rt.selCopyFromTexToBuf,
			srcTex.mtlTex, 0, 0, &sOrig, &sSize, dstBuf.mtlBuf, destination.Layout.Offset, bpr, 0)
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
	tv, ok := lookup[*textureViewRes](d, uint64(pass.ColorAttachment.View), "BeginRenderPass")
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
		d.rt.msgVoidPtr(ca0, d.rt.selSetTexture, tv.mtlTex)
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

	enc.touch(&tv.tex.lastSubmitSeq)
	rp := &renderPassRes{
		enc: enc, mtlEnc: mtlEnc,
		rtWidth: tv.tex.width, rtHeight: tv.tex.height, rtFormat: tv.tex.format,
	}
	rp.id = d.registerLocked(rp)
	enc.activePass = rp
	return webgpu.RenderPassEncoder(rp.id)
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
	p, ok := lookup[*pipelineRes](d, uint64(pipeline), "SetPipeline")
	if !ok {
		return
	}
	if p.colorFormat != rp.rtFormat {
		d.failValidation("SetPipeline format %d does not match render target format %d", p.colorFormat, rp.rtFormat)
		return
	}
	rp.setPipelineLocked(d.rt, p)
	rp.enc.touch(&p.lastSubmitSeq)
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
	bg, ok := lookup[*bindGroupRes](d, uint64(group), "SetBindGroup")
	if !ok {
		return
	}
	if int(index) >= len(rp.boundGroups) {
		d.failValidation("SetBindGroup index %d out of range", index)
		return
	}
	rp.setBindGroupLocked(d.rt, index, bg)
	rp.enc.touch(&bg.lastSubmitSeq)
	for i := range bg.entries {
		rp.enc.touch(bg.entries[i].seqPtr)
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
	buf, ok := lookup[*bufferRes](d, uint64(buffer), "SetVertexBuffer")
	if !ok {
		return
	}
	if slot != 0 {
		d.failValidation("SetVertexBuffer slot %d unsupported (only slot 0 supported)", slot)
		return
	}
	if buf.mappedCount > 0 {
		d.failValidation("SetVertexBuffer buffer %d is currently mapped", buffer)
		return
	}
	if buf.usage&webgpu.BufferUsageVertex == 0 {
		d.failValidation("SetVertexBuffer buffer %d lacks BufferUsageVertex", buffer)
		return
	}
	if offset%4 != 0 {
		d.failValidation("SetVertexBuffer offset %d must be 4-byte aligned", offset)
		return
	}
	boundSize, ok := d.validateBufferRangeLocked("SetVertexBuffer", buf.size, offset, size, true)
	if !ok {
		return
	}
	rp.setVertexBufferLocked(d.rt, buf, offset, boundSize)
	rp.enc.touch(&buf.lastSubmitSeq)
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

	groupCount := len(p.layout.groups)
	for g := 0; g < groupCount; g++ {
		snap := &rp.boundGroups[g]
		if snap.group == nil {
			d.failValidation("Draw missing @group(%d) bind group", g)
			return
		}
		if snap.layout != p.layout.groups[g] {
			d.failValidation("Draw @group(%d) bind group layout mismatch", g)
			return
		}
	}

	if !d.validateDrawBindingSizesLocked(rp, p) {
		return
	}

	if vertexCount > 0 && uint64(firstVertex)+uint64(vertexCount) > math.MaxUint32 {
		d.failValidation("Draw vertex range (%d+%d) exceeds uint32 limit", firstVertex, vertexCount)
		return
	}
	if instanceCount > 0 && uint64(firstInstance)+uint64(instanceCount) > math.MaxUint32 {
		d.failValidation("Draw instance range (%d+%d) exceeds uint32 limit", firstInstance, instanceCount)
		return
	}

	if p.needsVertexBuffer {
		if rp.boundVBuf == nil {
			d.failValidation("Draw requires vertex buffer on slot 0")
			return
		}
		if instanceCount > 0 {
			total := uint64(firstInstance) + uint64(instanceCount)
			if total > rp.vbufBoundSize/p.arrayStride {
				d.failValidation("Draw instance range (%d+%d) with stride %d exceeds bound vertex size %d",
					firstInstance, instanceCount, p.arrayStride, rp.vbufBoundSize)
				return
			}
		}
	}

	if vertexCount == 0 || instanceCount == 0 {
		return
	}

	prevPipe := rp.appliedPipe
	pipeChanged := prevPipe != p
	if pipeChanged {
		d.rt.msgVoidPtr(rp.mtlEnc, d.rt.selSetRenderPipelineState, rp.boundPipeObj)
		rp.appliedPipe = p
	}
	for g := 0; g < groupCount; g++ {
		snap := &rp.boundGroups[g]
		sameGroup := rp.appliedGroups[g] == snap.group
		if !sameGroup || (pipeChanged && !bindingsMatchForGroup(prevPipe, p, uint32(g))) {
			var prevForGroup *pipelineRes
			if sameGroup {
				prevForGroup = prevPipe
			}
			d.applyBindGroupLocked(rp, prevForGroup, p, uint32(g), snap)
			rp.appliedGroups[g] = snap.group
		}
	}
	vbufSlotChanged := prevPipe == nil || !prevPipe.needsVertexBuffer || prevPipe.vertexBufferIndex != p.vertexBufferIndex
	if p.needsVertexBuffer && (vbufSlotChanged || rp.appliedVBuf != rp.boundVBuf || rp.appliedVBufOff != rp.vbufOffset) {
		d.rt.msgVoidPtrU64U64(rp.mtlEnc, d.rt.selSetVertexBufferOffAt, rp.boundVBufObj, rp.vbufOffset, uint64(p.vertexBufferIndex))
		rp.appliedVBuf, rp.appliedVBufOff = rp.boundVBuf, rp.vbufOffset
	}
	d.rt.msgVoidDrawInstanced(rp.mtlEnc, d.rt.selDrawPrimitivesInstanced,
		mtlPrimitiveTypeTriangle, uint64(firstVertex), uint64(vertexCount), uint64(instanceCount), uint64(firstInstance))
}

func (d *Device) validateDrawBindingSizesLocked(rp *renderPassRes, p *pipelineRes) bool {
	for _, target := range p.bindings {
		if target.kind != bindingBuffer || target.minSize == 0 {
			continue
		}
		e, ok := findBoundEntry(&rp.boundGroups[target.group], target.binding)
		if !ok || e.kind != bindingBuffer || e.size < target.minSize {
			var got uint64
			if ok {
				got = e.size
			}
			d.failValidation("Draw @group(%d) @binding(%d) buffer size %d < required minimum %d",
				target.group, target.binding, got, target.minSize)
			return false
		}
	}
	return true
}

func (d *Device) applyBindGroupLocked(rp *renderPassRes, prev, p *pipelineRes, group uint32, bg *boundGroupSnapshot) {
	for _, target := range p.bindings {
		if target.group != group {
			continue
		}
		e, ok := findBoundEntry(bg, target.binding)
		if !ok || e.kind != target.kind {
			continue
		}
		stages := (e.visibility & target.stages) &^ alreadyAppliedStages(prev, group, e.binding, target.kind, target.index, e.visibility)
		if stages == 0 {
			continue
		}
		idx := uint64(target.index)
		vs, fs := stages&webgpu.ShaderStageVertex != 0, stages&webgpu.ShaderStageFragment != 0
		switch target.kind {
		case bindingBuffer:
			if vs {
				d.rt.msgVoidPtrU64U64(rp.mtlEnc, d.rt.selSetVertexBufferOffAt, e.mtlObj, e.offset, idx)
			}
			if fs {
				d.rt.msgVoidPtrU64U64(rp.mtlEnc, d.rt.selSetFragmentBufferOffAt, e.mtlObj, e.offset, idx)
			}
		case bindingTexture:
			if vs {
				d.rt.msgVoidPtrU64(rp.mtlEnc, d.rt.selSetVertexTextureAt, e.mtlObj, idx)
			}
			if fs {
				d.rt.msgVoidPtrU64(rp.mtlEnc, d.rt.selSetFragmentTextureAt, e.mtlObj, idx)
			}
		case bindingSampler:
			if vs {
				d.rt.msgVoidPtrU64(rp.mtlEnc, d.rt.selSetVertexSamplerAt, e.mtlObj, idx)
			}
			if fs {
				d.rt.msgVoidPtrU64(rp.mtlEnc, d.rt.selSetFragmentSamplerAt, e.mtlObj, idx)
			}
		}
	}
}

func alreadyAppliedStages(prev *pipelineRes, group, binding uint32, kind bindingKind, index uint32, vis webgpu.ShaderStage) webgpu.ShaderStage {
	if prev == nil {
		return 0
	}
	var applied, overwritten webgpu.ShaderStage
	for _, t := range prev.bindings {
		if t.kind != kind || t.index != index {
			continue
		}
		if t.group == group && t.binding == binding {
			applied |= vis & t.stages
		} else {
			overwritten |= t.stages
		}
	}
	return applied &^ overwritten
}

func bindingsMatchForGroup(a, b *pipelineRes, group uint32) bool {
	if a == nil || b == nil {
		return false
	}
	var countA, countB int
	for _, ta := range a.bindings {
		if ta.group != group {
			continue
		}
		countA++
		if !slices.Contains(b.bindings, ta) {
			return false
		}
	}
	for _, tb := range b.bindings {
		if tb.group == group {
			countB++
		}
	}
	return countA == countB
}

func findBoundEntry(bg *boundGroupSnapshot, binding uint32) (*boundEntry, bool) {
	for i := 0; i < int(bg.count); i++ {
		if bg.entries[i].binding == binding {
			return &bg.entries[i], true
		}
	}
	return nil, false
}

func (d *Device) EndRenderPass(pass webgpu.RenderPassEncoder) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed && !d.closing {
		return
	}
	v, ok := d.handles[uint64(pass)]
	rp, tok := v.(*renderPassRes)
	if !ok || !tok {
		if !d.unusableLocked() {
			d.failValidation("EndRenderPass invalid or duplicate pass %d", pass)
		}
		return
	}
	if rp.enc != nil {
		rp.enc.closeActivePassLocked(d)
	}
}

func (d *Device) Finish(encoder webgpu.CommandEncoder) webgpu.CommandBuffer {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed && !d.closing {
		return 0
	}
	v, ok := d.handles[uint64(encoder)]
	enc, tok := v.(*encoderRes)
	if !ok || !tok {
		if !d.unusableLocked() {
			d.failValidation("Finish invalid encoder %d", encoder)
		}
		return 0
	}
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
		if !d.unusableLocked() {
			d.failValidation("Finish encoder %d while render pass still open", encoder)
		}
		return 0
	}
	enc.finished = true
	if d.unusableLocked() {
		d.rt.release(enc.mtlCmdBuf)
		enc.mtlCmdBuf = 0
		return 0
	}

	cb := enc.mtlCmdBuf
	enc.mtlCmdBuf = 0
	var touched []*uint64
	if len(enc.touched) > 0 {
		touched = append([]*uint64(nil), enc.touched...)
	}
	enc.touched, enc.touchedSet = enc.inlineTouched[:0], nil
	return webgpu.CommandBuffer(d.registerLocked(&cmdBufRes{mtlCmdBuf: cb, touched: touched}))
}

func (d *Device) Submit(command webgpu.CommandBuffer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	if command == 0 {
		return
	}
	cmd, ok := lookup[*cmdBufRes](d, uint64(command), "Submit")
	if !ok {
		return
	}
	if cmd.submitted {
		d.failValidation("Submit command buffer %d more than once", command)
		return
	}
	for node := d.reading; node != nil; node = node.prev {
		if slices.Contains(cmd.touched, &node.buf.lastSubmitSeq) {
			d.failValidation("Submit command buffer %d references currently mapped buffer", command)
			return
		}
	}
	d.drainPendingLocked()
	if d.unusableLocked() {
		return
	}

	cmd.submitted = true
	seq := d.nextSeq
	d.nextSeq++
	cmd.lastSubmitSeq = seq
	for _, p := range cmd.touched {
		if seq > *p {
			*p = seq
		}
	}
	cmd.touched = nil
	d.pending = d.rt.retain(cmd.mtlCmdBuf)
	d.pendingSeq = seq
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
	buf, ok := lookup[*bufferRes](d, uint64(buffer), "MapRead")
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

	defer func() {
		d.mu.Lock()
		d.removeMappedReadNodeLocked(node)
		buf.mappedCount--
		if buf.mappedCount == 0 && buf.released {
			d.deferReleaseLocked(buf.mtlBuf, buf.lastSubmitSeq)
			buf.mtlBuf, buf.contents = 0, nil
		}
		if d.closing && d.reading == nil {
			d.finishCloseLocked()
		}
		d.mu.Unlock()
	}()

	done(view, nil)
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

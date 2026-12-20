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
	if size.Width == 0 || size.Height == 0 {
		if layout.Offset > totalBytes {
			d.failValidation("%s offset=%d exceeds byte count %d", op, layout.Offset, totalBytes)
			return 0, false
		}
		return bpr, true
	}
	if layout.Offset > totalBytes || totalBytes-layout.Offset < rowBytes {
		d.failValidation("%s offset=%d rowBytes=%d exceeds byte count %d", op, layout.Offset, rowBytes, totalBytes)
		return 0, false
	}
	rem := totalBytes - layout.Offset - rowBytes
	if size.Height > 1 && bpr > rem/uint64(size.Height-1) {
		d.failValidation("%s offset=%d layout exceeds byte count %d", op, layout.Offset, totalBytes)
		return 0, false
	}
	return bpr, true
}

func (d *Device) beginBlitLocked(enc *encoderRes) (blit, pool uintptr, ok bool) {
	c := &d.abiScratch.caller
	pool = d.rt.pushAutoreleasePool()
	blit = d.rt.msgIDWith(c, enc.mtlCmdBuf, d.rt.selBlitCommandEncoder)
	if blit == 0 {
		d.rt.popAutoreleasePoolWith(c, pool)
		d.recordFault(webgpu.StageDevice, errors.New("metal: blitCommandEncoder returned nil"))
		return 0, 0, false
	}
	return blit, pool, true
}

func (d *Device) endBlitLocked(blit, pool uintptr) {
	c := &d.abiScratch.caller
	d.rt.msgVoidWith(c, blit, d.rt.selEndEncoding)
	d.rt.popAutoreleasePoolWith(c, pool)
}

func (d *Device) ensurePassDescLocked(c *objcCaller) (rpd, ca0 uintptr) {
	if d.pool.passDesc.rpd != 0 {
		return d.pool.passDesc.rpd, d.pool.passDesc.colorAtt0
	}
	rpd = d.rt.msgIDWith(c, d.rt.msgIDWith(c, d.rt.clsMTLRenderPassDesc, d.rt.selAlloc), d.rt.selInit)
	if rpd == 0 {
		return 0, 0
	}
	ca0 = d.rt.msgIDU64With(c, d.rt.msgIDWith(c, rpd, d.rt.selColorAttachments), d.rt.selObjectAtSubscript, 0)
	if ca0 == 0 {
		d.rt.releaseWith(c, rpd)
		return 0, 0
	}
	d.rt.msgVoidU64With(c, ca0, d.rt.selSetLoadAction, mtlLoadActionClear)
	d.rt.msgVoidU64With(c, ca0, d.rt.selSetStoreAction, mtlStoreActionStore)
	d.pool.passDesc.rpd = rpd
	d.pool.passDesc.colorAtt0 = ca0
	return rpd, ca0
}

func (d *Device) createRenderCommandEncoderLocked(cmdBuf, colorTex uintptr, clearColor webgpu.Color) uintptr {
	c := &d.abiScratch.caller
	pool := d.rt.pushAutoreleasePool()
	defer d.rt.popAutoreleasePoolWith(c, pool)
	rpd, ca0 := d.ensurePassDescLocked(c)
	if rpd == 0 {
		return 0
	}
	d.rt.msgVoidPtrWith(c, ca0, d.rt.selSetTexture, colorTex)
	if !d.pool.passDesc.hasClearColor || d.pool.passDesc.clearColor != clearColor {
		d.rt.msgVoidClearColor(ca0, d.rt.selSetClearColor, mtlClearColor{
			Red: clearColor.Red, Green: clearColor.Green, Blue: clearColor.Blue, Alpha: clearColor.Alpha,
		})
		d.pool.passDesc.clearColor = clearColor
		d.pool.passDesc.hasClearColor = true
	}
	mtlEnc := d.rt.msgIDPtrWith(c, cmdBuf, d.rt.selRenderCommandEncoderWithDesc, rpd)
	// Detach the target texture immediately so the cached descriptor never
	// retains a render target beyond this pass creation.
	d.rt.msgVoidPtrWith(c, ca0, d.rt.selSetTexture, 0)
	if mtlEnc != 0 {
		d.rt.retainWith(c, mtlEnc)
	}
	return mtlEnc
}

// waitSeqHealthyLocked enforces acquire-ordered validation after ensuring seq
// is no longer in flight. Fast paths (seq <= CompletedSeq()) never acquire
// inFlight.mu and always verify closeState and healthState after CompletedSeq().
func (d *Device) waitSeqHealthyLocked(seq uint64, closedErrMsg string) (waited bool, err error) {
	if seq > d.CompletedSeq() {
		d.mu.Unlock()
		_ = d.waitForSeq(seq)
		d.mu.Lock()
		waited = true
	}
	if d.closeStateValue() != deviceOpen {
		if closedErrMsg == "" {
			closedErrMsg = "metal: device closed"
		}
		return waited, webgpu.WrapStage(webgpu.StageDevice, errors.New(closedErrMsg))
	}
	if d.isFaulted() {
		return waited, d.Fault()
	}
	return waited, nil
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
	for {
		waited, err := d.waitSeqHealthyLocked(buf.lastSubmitSeq, "")
		if err != nil {
			return
		}
		if !waited {
			break
		}
		buf, ok = lookup[*bufferRes](d, uint64(buffer), "WriteBuffer")
		if !ok || buf.released || buf.mtlBuf == 0 {
			return
		}
		if buf.mappedCount > 0 {
			d.failValidation("WriteBuffer buffer %d is currently mapped", buffer)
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
	for {
		waited, err := d.waitSeqHealthyLocked(tex.lastSubmitSeq, "")
		if err != nil {
			return
		}
		if !waited {
			break
		}
		tex, ok = lookup[*textureRes](d, uint64(destination.Texture), "WriteTexture")
		if !ok || tex.mtlTex == 0 {
			return
		}
	}
	rowBytes := uint64(size.Width) * tex.bpp
	if size.Height == 1 || bpr%tex.bpp != 0 {
		d.abiScratch.region = mtlRegion{
			Origin: mtlOrigin{X: uint64(destination.Origin.X)},
			Size:   mtlSize{Width: uint64(size.Width), Height: 1, Depth: 1},
		}
		for y := uint64(0); y < uint64(size.Height); y++ {
			d.abiScratch.region.Origin.Y = uint64(destination.Origin.Y) + y
			rowStart := layout.Offset + y*bpr
			d.rt.replaceTextureRegion(tex.mtlTex, &d.abiScratch.region, unsafe.Pointer(unsafe.SliceData(data[rowStart:])), rowBytes)
		}
		runtime.KeepAlive(data)
		return
	}
	d.abiScratch.region = mtlRegion{
		Origin: mtlOrigin{X: uint64(destination.Origin.X), Y: uint64(destination.Origin.Y)},
		Size:   mtlSize{Width: uint64(size.Width), Height: uint64(size.Height), Depth: 1},
	}
	d.rt.replaceTextureRegion(tex.mtlTex, &d.abiScratch.region, unsafe.Pointer(unsafe.SliceData(data[layout.Offset:])), bpr)
	runtime.KeepAlive(data)
}

func (d *Device) CreateCommandEncoder() webgpu.CommandEncoder {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	c := &d.abiScratch.caller
	pool := d.rt.pushAutoreleasePool()
	// Shutdown cleanup drops Go-side deferred handles immediately on Close;
	// GPU safety relies on default retained-references commandBuffer (never
	// switch to commandBufferWithUnretainedReferences).
	cb := d.rt.msgIDWith(c, d.queue, d.rt.selCommandBuffer)
	if cb != 0 {
		d.rt.retainWith(c, cb)
	}
	d.rt.popAutoreleasePoolWith(c, pool)
	if cb == 0 {
		d.recordFault(webgpu.StageDevice, errors.New("metal: queue.commandBuffer returned nil"))
		return 0
	}
	enc := d.acquireEncoderLocked(cb)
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
	blit, pool, ok := d.beginBlitLocked(enc)
	if !ok {
		return
	}
	d.abiScratch.srcOrig = mtlOrigin{X: uint64(source.Origin.X), Y: uint64(source.Origin.Y)}
	d.abiScratch.srcSize = mtlSize{Width: uint64(size.Width), Height: uint64(size.Height), Depth: 1}
	d.abiScratch.dstOrig = mtlOrigin{X: uint64(destination.Origin.X), Y: uint64(destination.Origin.Y)}
	d.rt.copyTextureToTextureWith(&d.abiScratch.caller, blit, srcTex.mtlTex, &d.abiScratch.srcOrig, &d.abiScratch.srcSize, dstTex.mtlTex, &d.abiScratch.dstOrig)
	d.endBlitLocked(blit, pool)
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
	blit, pool, ok := d.beginBlitLocked(enc)
	if !ok {
		return
	}
	defer d.endBlitLocked(blit, pool)
	if size.Height == 1 || bpr > maxBlitBPR {
		d.abiScratch.srcOrig = mtlOrigin{X: uint64(source.Origin.X)}
		d.abiScratch.srcSize = mtlSize{Width: uint64(size.Width), Height: 1, Depth: 1}
		for y := uint64(0); y < uint64(size.Height); y++ {
			d.abiScratch.srcOrig.Y = uint64(source.Origin.Y) + y
			d.rt.copyTextureToBufferWith(&d.abiScratch.caller, blit, srcTex.mtlTex, &d.abiScratch.srcOrig, &d.abiScratch.srcSize,
				dstBuf.mtlBuf, destination.Layout.Offset+y*bpr, rowBytes)
		}
		return
	}
	d.abiScratch.srcOrig = mtlOrigin{X: uint64(source.Origin.X), Y: uint64(source.Origin.Y)}
	d.abiScratch.srcSize = mtlSize{Width: uint64(size.Width), Height: uint64(size.Height), Depth: 1}
	d.rt.copyTextureToBufferWith(&d.abiScratch.caller, blit, srcTex.mtlTex, &d.abiScratch.srcOrig, &d.abiScratch.srcSize,
		dstBuf.mtlBuf, destination.Layout.Offset, bpr)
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

	mtlEnc := d.createRenderCommandEncoderLocked(enc.mtlCmdBuf, tv.mtlTex, pass.ColorAttachment.ClearValue)
	if mtlEnc == 0 {
		d.recordFault(webgpu.StageDevice, errors.New("metal: renderCommandEncoderWithDescriptor returned nil"))
		return 0
	}

	enc.touch(&tv.tex.lastSubmitSeq)
	rp := d.acquireRenderPassLocked(enc, mtlEnc, tv)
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
	rp.setPipelineLocked(d.rt, &d.abiScratch.caller, p)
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
	rp.setBindGroupLocked(d.rt, &d.abiScratch.caller, index, bg)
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
	rp.setVertexBufferLocked(d.rt, &d.abiScratch.caller, buf, offset, boundSize)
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
	rp.pendingScissor = mtlScissorRect{X: uint64(x), Y: uint64(y), Width: uint64(width), Height: uint64(height)}
	rp.hasPendingScissor = true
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
	if p.maxVertexEnd > 0 && vertexCount > 0 && uint64(firstVertex)+uint64(vertexCount) > uint64(p.maxVertexEnd) {
		d.failValidation("Draw vertex range (%d+%d) exceeds shader vertex index limit %d", firstVertex, vertexCount, p.maxVertexEnd)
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

	c := &d.abiScratch.caller
	prevPipe := rp.appliedPipe
	pipeChanged := prevPipe != p
	if pipeChanged {
		d.rt.msgVoidPtrWith(c, rp.mtlEnc, d.rt.selSetRenderPipelineState, rp.boundPipeObj)
		rp.appliedPipe = p
	}
	for g := 0; g < groupCount; g++ {
		snap := &rp.boundGroups[g]
		sameGroup := rp.appliedGroups[g] == snap.group
		if !sameGroup || rp.vbufDirty || (pipeChanged && !bindingsMatchForGroup(prevPipe, p, uint32(g))) {
			d.applyBindGroupLocked(rp, p, uint32(g), snap)
			rp.appliedGroups[g] = snap.group
		}
	}
	rp.vbufDirty = false
	if p.needsVertexBuffer {
		d.bindVertexBufferSlotLocked(rp, prevPipe, p)
	}
	if rp.hasPendingScissor {
		if !rp.appliedSlots.hasScissor || rp.appliedSlots.scissor != rp.pendingScissor {
			d.abiScratch.scissor = rp.pendingScissor
			d.rt.setScissorRectWith(c, rp.mtlEnc, &d.abiScratch.scissor)
			rp.appliedSlots.scissor = d.abiScratch.scissor
			rp.appliedSlots.hasScissor = true
		}
		rp.hasPendingScissor = false
	}
	d.rt.drawPrimitivesInstancedWith(c, rp.mtlEnc, uint64(firstVertex), uint64(vertexCount), uint64(instanceCount), uint64(firstInstance))
}

func (d *Device) bindVertexBufferSlotLocked(rp *renderPassRes, prevPipe, p *pipelineRes) {
	idx := uint64(p.vertexBufferIndex)
	desired := appliedBufferSlot{obj: rp.boundVBufObj, off: rp.vbufOffset}
	if idx < uint64(len(rp.appliedSlots.vsBuf)) {
		if rp.appliedSlots.vsBuf[idx] == desired {
			return
		}
		if prevPipe == nil || !prevPipe.needsVertexBuffer || prevPipe.vertexBufferIndex != p.vertexBufferIndex {
			rp.vbufDirty = true
		}
		rp.appliedSlots.vsBuf[idx] = desired
	}
	d.rt.msgVoidPtrU64U64With(&d.abiScratch.caller, rp.mtlEnc, d.rt.selSetVertexBufferOffAt, desired.obj, desired.off, idx)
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

func (d *Device) applyBindGroupLocked(rp *renderPassRes, p *pipelineRes, group uint32, bg *boundGroupSnapshot) {
	for _, target := range p.bindings {
		if target.group != group {
			continue
		}
		e, ok := findBoundEntry(bg, target.binding)
		if !ok || e.kind != target.kind {
			continue
		}
		stages := e.visibility & target.stages
		if stages == 0 {
			continue
		}
		idx := uint64(target.index)
		vs, fs := stages&webgpu.ShaderStageVertex != 0, stages&webgpu.ShaderStageFragment != 0
		switch target.kind {
		case bindingBuffer:
			d.applyBufferSlotLocked(rp, idx, e.mtlObj, e.offset, vs, fs)
		case bindingTexture:
			d.applyObjectSlotLocked(rp, &rp.appliedSlots.vsTex, &rp.appliedSlots.fsTex, idx, e.mtlObj, vs, fs, d.rt.selSetVertexTextureAt, d.rt.selSetFragmentTextureAt)
		case bindingSampler:
			d.applySamplerSlotLocked(rp, idx, e.mtlObj, vs, fs)
		}
	}
}

func (d *Device) applyBufferSlotLocked(rp *renderPassRes, idx uint64, obj uintptr, off uint64, vs, fs bool) {
	c := &d.abiScratch.caller
	desired := appliedBufferSlot{obj: obj, off: off}
	if vs && (idx >= uint64(len(rp.appliedSlots.vsBuf)) || rp.appliedSlots.vsBuf[idx] != desired) {
		d.rt.msgVoidPtrU64U64With(c, rp.mtlEnc, d.rt.selSetVertexBufferOffAt, obj, off, idx)
		if idx < uint64(len(rp.appliedSlots.vsBuf)) {
			rp.appliedSlots.vsBuf[idx] = desired
		}
	}
	if fs && (idx >= uint64(len(rp.appliedSlots.fsBuf)) || rp.appliedSlots.fsBuf[idx] != desired) {
		d.rt.msgVoidPtrU64U64With(c, rp.mtlEnc, d.rt.selSetFragmentBufferOffAt, obj, off, idx)
		if idx < uint64(len(rp.appliedSlots.fsBuf)) {
			rp.appliedSlots.fsBuf[idx] = desired
		}
	}
}

func (d *Device) applyObjectSlotLocked(rp *renderPassRes, vsArr, fsArr *[32]uintptr, idx uint64, obj uintptr, vs, fs bool, vsSel, fsSel uintptr) {
	c := &d.abiScratch.caller
	if vs && (idx >= uint64(len(*vsArr)) || vsArr[idx] != obj) {
		d.rt.msgVoidPtrU64With(c, rp.mtlEnc, vsSel, obj, idx)
		if idx < uint64(len(*vsArr)) {
			vsArr[idx] = obj
		}
	}
	if fs && (idx >= uint64(len(*fsArr)) || fsArr[idx] != obj) {
		d.rt.msgVoidPtrU64With(c, rp.mtlEnc, fsSel, obj, idx)
		if idx < uint64(len(*fsArr)) {
			fsArr[idx] = obj
		}
	}
}

func (d *Device) applySamplerSlotLocked(rp *renderPassRes, idx uint64, obj uintptr, vs, fs bool) {
	c := &d.abiScratch.caller
	if vs && (idx >= uint64(len(rp.appliedSlots.vsSamp)) || rp.appliedSlots.vsSamp[idx] != obj) {
		d.rt.msgVoidPtrU64With(c, rp.mtlEnc, d.rt.selSetVertexSamplerAt, obj, idx)
		if idx < uint64(len(rp.appliedSlots.vsSamp)) {
			rp.appliedSlots.vsSamp[idx] = obj
		}
	}
	if fs && (idx >= uint64(len(rp.appliedSlots.fsSamp)) || rp.appliedSlots.fsSamp[idx] != obj) {
		d.rt.msgVoidPtrU64With(c, rp.mtlEnc, d.rt.selSetFragmentSamplerAt, obj, idx)
		if idx < uint64(len(rp.appliedSlots.fsSamp)) {
			rp.appliedSlots.fsSamp[idx] = obj
		}
	}
}

func metalBindingMatches(a, b metalBindingTarget) bool {
	return a.group == b.group &&
		a.binding == b.binding &&
		a.kind == b.kind &&
		a.index == b.index &&
		a.stages == b.stages
}

func groupBindingsSubset(src, dst []metalBindingTarget, group uint32) bool {
	for _, ta := range src {
		if ta.group != group {
			continue
		}
		found := false
		for _, tb := range dst {
			if metalBindingMatches(ta, tb) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func bindingsMatchForGroup(a, b *pipelineRes, group uint32) bool {
	if a == nil || b == nil {
		return false
	}
	if a == b {
		return true
	}
	return groupBindingsSubset(a.bindings, b.bindings, group) &&
		groupBindingsSubset(b.bindings, a.bindings, group)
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
	if d.closeStateValue() == deviceClosed {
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
	if d.closeStateValue() == deviceClosed {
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
		d.rt.releaseWith(&d.abiScratch.caller, enc.mtlCmdBuf)
		enc.mtlCmdBuf = 0
		clear(enc.touched)
		clear(enc.inlineTouched[:])
		enc.touched, enc.touchedSet = enc.inlineTouched[:0], nil
		if !d.unusableLocked() {
			d.failValidation("Finish encoder %d while render pass still open", encoder)
		}
		return 0
	}
	enc.finished = true
	if d.unusableLocked() {
		d.rt.releaseWith(&d.abiScratch.caller, enc.mtlCmdBuf)
		enc.mtlCmdBuf = 0
		clear(enc.touched)
		clear(enc.inlineTouched[:])
		enc.touched, enc.touchedSet = enc.inlineTouched[:0], nil
		return 0
	}

	cb := enc.mtlCmdBuf
	enc.mtlCmdBuf = 0
	cmd := d.acquireCmdBufLocked(cb, enc)
	return webgpu.CommandBuffer(d.registerLocked(cmd))
}

func (d *Device) cmdReferencesMappedBufferLocked(cmd *cmdBufRes) bool {
	for node := d.reading; node != nil; node = node.prev {
		if slices.Contains(cmd.touched, &node.buf.lastSubmitSeq) {
			return true
		}
	}
	return false
}

func (d *Device) Submit(command webgpu.CommandBuffer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() || command == 0 {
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
	if d.cmdReferencesMappedBufferLocked(cmd) {
		d.failValidation("Submit command buffer %d references currently mapped buffer", command)
		return
	}

	for {
		d.inFlight.mu.Lock()
		ringFull := d.inFlight.count >= d.inFlight.cap
		d.inFlight.mu.Unlock()
		if !ringFull {
			break
		}
		d.mu.Unlock()
		ok := d.waitForRingSlot()
		d.mu.Lock()
		if !ok || d.unusableLocked() {
			return
		}
		cmd, ok = lookup[*cmdBufRes](d, uint64(command), "Submit")
		if !ok {
			return
		}
		if cmd.submitted {
			d.failValidation("Submit command buffer %d more than once", command)
			return
		}
		if d.cmdReferencesMappedBufferLocked(cmd) {
			d.failValidation("Submit command buffer %d references currently mapped buffer", command)
			return
		}
	}

	c := &d.abiScratch.caller
	seq := d.nextSeq
	cb := d.rt.retainWith(c, cmd.mtlCmdBuf)
	slot := inFlightSlot{
		seq:        seq,
		cb:         cb,
		errCode:    d.testCmdErrCode,
		hasTestErr: d.testCmdErrCode != 0,
		dropped:    d.testDropNextCompletion,
	}
	if !slot.dropped && !d.rt.attachCompletionHandlerWith(c, cb, &d.abiScratch.completionBlock, d.id, d.epoch, seq) {
		d.rt.releaseWith(c, cb)
		d.failValidation("Submit command buffer %d failed to attach completion handler", command)
		return
	}

	d.inFlight.mu.Lock()
	if d.inFlight.closed || d.isFaulted() {
		d.inFlight.mu.Unlock()
		d.rt.releaseWith(c, cb)
		return
	}
	d.nextSeq++
	cmd.submitted = true
	cmd.lastSubmitSeq = seq
	for _, p := range cmd.touched {
		if seq > *p {
			*p = seq
		}
	}
	clear(cmd.touched)
	cmd.touched = nil
	d.testCmdErrCode = 0
	d.testDropNextCompletion = false
	d.inFlight.pushLocked(slot)
	d.lastSubSeq.Store(seq)
	d.inFlight.mu.Unlock()

	// Lock invariant: keep d.mu held through msgVoidWith(selCommit) so concurrent
	// Close/ReleaseCommandBuffer cannot release cb mid-commit, while releasing
	// inFlight.mu before selCommit to avoid synchronous-callback deadlocks.
	d.rt.msgVoidWith(c, cb, d.rt.selCommit)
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
	if d.closeStateValue() != deviceOpen {
		failLocked(webgpu.WrapStage(webgpu.StageDevice, errors.New("metal: MapRead on closed device")))
		return
	}
	if d.isFaulted() {
		failLocked(d.Fault())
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
	for {
		waited, err := d.waitSeqHealthyLocked(buf.lastSubmitSeq, "metal: MapRead on closed device")
		if err != nil {
			failLocked(err)
			return
		}
		if !waited {
			break
		}
		buf, ok = lookup[*bufferRes](d, uint64(buffer), "MapRead")
		if !ok {
			failLocked(d.Fault())
			return
		}
		if buf.mappedCount > 0 || buf.released || buf.contents == nil {
			d.failValidation("MapRead buffer %d became unavailable while waiting", buffer)
			failLocked(d.Fault())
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
		if d.closeStateValue() == deviceClosingAwaitingReads && d.reading == nil {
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

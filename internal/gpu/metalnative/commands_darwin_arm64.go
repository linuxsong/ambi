//go:build darwin && arm64 && !ios

package metalnative

import (
	"errors"
	"runtime"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func (d *Device) WriteBuffer(buffer webgpu.Buffer, offset uint64, data []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	r, ok := d.lookupLocked(uint64(buffer), resBuffer)
	if !ok {
		d.failValidation("WriteBuffer invalid buffer %d", buffer)
		return
	}
	buf := r.(*bufferRes)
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
	dst := unsafe.Slice((*byte)(buf.contents), buf.size)
	copy(dst[offset:offset+n], data)
	runtime.KeepAlive(data)
}

func (d *Device) WriteTexture(destination webgpu.TextureCopy, data []byte, layout webgpu.TextureDataLayout, size webgpu.Extent3D) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	r, ok := d.lookupLocked(uint64(destination.Texture), resTexture)
	if !ok {
		d.failValidation("WriteTexture invalid texture %d", destination.Texture)
		return
	}
	tex := r.(*textureRes)
	if tex.usage&webgpu.TextureUsageCopyDestination == 0 {
		d.failValidation("WriteTexture texture %d lacks TextureUsageCopyDestination", destination.Texture)
		return
	}
	if destination.Origin.Z != 0 || size.DepthOrArrayLayers != 1 ||
		uint64(destination.Origin.X)+uint64(size.Width) > uint64(tex.width) ||
		uint64(destination.Origin.Y)+uint64(size.Height) > uint64(tex.height) {
		d.failValidation("WriteTexture region origin=%+v size=%+v out of texture bounds %dx%d",
			destination.Origin, size, tex.width, tex.height)
		return
	}
	if size.Width == 0 || size.Height == 0 {
		return
	}

	rowBytes := uint64(size.Width) * tex.bpp
	bpr := uint64(layout.BytesPerRow)
	if bpr == 0 {
		if size.Height != 1 {
			d.failValidation("WriteTexture requires non-zero BytesPerRow for height %d", size.Height)
			return
		}
		bpr = rowBytes
	}
	if bpr < rowBytes {
		d.failValidation("WriteTexture BytesPerRow %d < rowBytes %d", bpr, rowBytes)
		return
	}
	if layout.RowsPerImage != 0 && layout.RowsPerImage < size.Height {
		d.failValidation("WriteTexture RowsPerImage %d < height %d", layout.RowsPerImage, size.Height)
		return
	}
	needed := (uint64(size.Height)-1)*bpr + rowBytes
	if layout.Offset > uint64(len(data)) || uint64(len(data))-layout.Offset < needed {
		d.failValidation("WriteTexture data len %d with offset %d < needed %d", len(data), layout.Offset, needed)
		return
	}

	if tex.lastSubmitSeq > d.completedSeq {
		d.drainPendingLocked()
		if d.unusableLocked() {
			return
		}
	}

	region := mtlRegion{
		Origin: mtlOrigin{X: uint64(destination.Origin.X), Y: uint64(destination.Origin.Y), Z: 0},
		Size:   mtlSize{Width: uint64(size.Width), Height: uint64(size.Height), Depth: 1},
	}
	ptr := unsafe.Pointer(unsafe.SliceData(data[layout.Offset:]))
	d.rt.msgVoidReplaceRegion(tex.mtlTex, d.rt.selReplaceRegionMipBytesBPR, &region, 0, ptr, bpr)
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
		cb = d.rt.msgID(d.queue, d.rt.selCommandBuffer)
		if cb != 0 {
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
	er, ok := d.lookupLocked(uint64(encoder), resCommandEncoder)
	if !ok {
		d.failValidation("CopyTextureToTexture invalid encoder %d", encoder)
		return
	}
	enc := er.(*encoderRes)
	if enc.finished || enc.activePass != nil {
		d.failValidation("CopyTextureToTexture encoder %d is finished or inside active render pass", encoder)
		return
	}
	sr, sok := d.lookupLocked(uint64(source.Texture), resTexture)
	dr, dok := d.lookupLocked(uint64(destination.Texture), resTexture)
	if !sok || !dok {
		d.failValidation("CopyTextureToTexture invalid source=%d or destination=%d", source.Texture, destination.Texture)
		return
	}
	srcTex := sr.(*textureRes)
	dstTex := dr.(*textureRes)
	if srcTex.usage&webgpu.TextureUsageCopySource == 0 {
		d.failValidation("CopyTextureToTexture source lacks TextureUsageCopySource")
		return
	}
	if dstTex.usage&webgpu.TextureUsageCopyDestination == 0 {
		d.failValidation("CopyTextureToTexture destination lacks TextureUsageCopyDestination")
		return
	}
	if srcTex.format != dstTex.format {
		d.failValidation("CopyTextureToTexture format mismatch (%d vs %d)", srcTex.format, dstTex.format)
		return
	}
	if source.Origin.Z != 0 || destination.Origin.Z != 0 || size.DepthOrArrayLayers != 1 ||
		uint64(source.Origin.X)+uint64(size.Width) > uint64(srcTex.width) ||
		uint64(source.Origin.Y)+uint64(size.Height) > uint64(srcTex.height) ||
		uint64(destination.Origin.X)+uint64(size.Width) > uint64(dstTex.width) ||
		uint64(destination.Origin.Y)+uint64(size.Height) > uint64(dstTex.height) {
		d.failValidation("CopyTextureToTexture region out of bounds")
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

	var blitFailed bool
	d.rt.withAutoreleasePool(func() {
		blit := d.rt.msgID(enc.mtlCmdBuf, d.rt.selBlitCommandEncoder)
		if blit == 0 {
			blitFailed = true
			return
		}
		sOrig := mtlOrigin{X: uint64(source.Origin.X), Y: uint64(source.Origin.Y), Z: 0}
		sSize := mtlSize{Width: uint64(size.Width), Height: uint64(size.Height), Depth: 1}
		dOrig := mtlOrigin{X: uint64(destination.Origin.X), Y: uint64(destination.Origin.Y), Z: 0}
		d.rt.msgVoidCopyTexToTex(
			blit, d.rt.selCopyFromTexToTex,
			srcTex.mtlTex, 0, 0,
			&sOrig,
			&sSize,
			dstTex.mtlTex, 0, 0,
			&dOrig,
		)
		runtime.KeepAlive(&sOrig)
		runtime.KeepAlive(&sSize)
		runtime.KeepAlive(&dOrig)
		d.rt.msgVoid(blit, d.rt.selEndEncoding)
	})
	if blitFailed {
		d.recordFault(webgpu.StageDevice, errors.New("metal: blitCommandEncoder returned nil"))
	}
}

func (d *Device) CopyTextureToBuffer(encoder webgpu.CommandEncoder, source webgpu.TextureCopy, destination webgpu.BufferCopy, size webgpu.Extent3D) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	er, ok := d.lookupLocked(uint64(encoder), resCommandEncoder)
	if !ok {
		d.failValidation("CopyTextureToBuffer invalid encoder %d", encoder)
		return
	}
	enc := er.(*encoderRes)
	if enc.finished || enc.activePass != nil {
		d.failValidation("CopyTextureToBuffer encoder %d is finished or inside active render pass", encoder)
		return
	}
	sr, sok := d.lookupLocked(uint64(source.Texture), resTexture)
	br, bok := d.lookupLocked(uint64(destination.Buffer), resBuffer)
	if !sok || !bok {
		d.failValidation("CopyTextureToBuffer invalid source=%d or buffer=%d", source.Texture, destination.Buffer)
		return
	}
	srcTex := sr.(*textureRes)
	dstBuf := br.(*bufferRes)
	if srcTex.usage&webgpu.TextureUsageCopySource == 0 {
		d.failValidation("CopyTextureToBuffer source texture lacks TextureUsageCopySource")
		return
	}
	if dstBuf.usage&webgpu.BufferUsageCopyDestination == 0 {
		d.failValidation("CopyTextureToBuffer buffer lacks BufferUsageCopyDestination")
		return
	}
	if source.Origin.Z != 0 || size.DepthOrArrayLayers != 1 ||
		uint64(source.Origin.X)+uint64(size.Width) > uint64(srcTex.width) ||
		uint64(source.Origin.Y)+uint64(size.Height) > uint64(srcTex.height) {
		d.failValidation("CopyTextureToBuffer region out of bounds")
		return
	}
	if size.Width == 0 || size.Height == 0 {
		return
	}

	rowBytes := uint64(size.Width) * srcTex.bpp
	bpr := uint64(destination.Layout.BytesPerRow)
	if bpr == 0 {
		if size.Height != 1 {
			d.failValidation("CopyTextureToBuffer requires non-zero BytesPerRow for height %d", size.Height)
			return
		}
		bpr = rowBytes
	}
	if bpr < rowBytes {
		d.failValidation("CopyTextureToBuffer BytesPerRow %d < rowBytes %d", bpr, rowBytes)
		return
	}
	if destination.Layout.RowsPerImage != 0 && destination.Layout.RowsPerImage < size.Height {
		d.failValidation("CopyTextureToBuffer RowsPerImage %d < height %d", destination.Layout.RowsPerImage, size.Height)
		return
	}
	needed := (uint64(size.Height)-1)*bpr + rowBytes
	if destination.Layout.Offset > dstBuf.size || needed > dstBuf.size-destination.Layout.Offset {
		d.failValidation("CopyTextureToBuffer offset=%d needed=%d exceeds buffer size %d",
			destination.Layout.Offset, needed, dstBuf.size)
		return
	}

	enc.trackRef(d, srcTex)
	enc.trackRef(d, dstBuf)

	var blitFailed bool
	d.rt.withAutoreleasePool(func() {
		blit := d.rt.msgID(enc.mtlCmdBuf, d.rt.selBlitCommandEncoder)
		if blit == 0 {
			blitFailed = true
			return
		}
		sOrig := mtlOrigin{X: uint64(source.Origin.X), Y: uint64(source.Origin.Y), Z: 0}
		sSize := mtlSize{Width: uint64(size.Width), Height: uint64(size.Height), Depth: 1}
		d.rt.msgVoidCopyTexToBuf(
			blit, d.rt.selCopyFromTexToBuf,
			srcTex.mtlTex, 0, 0,
			&sOrig,
			&sSize,
			dstBuf.mtlBuf, destination.Layout.Offset, bpr, bpr*uint64(size.Height),
		)
		runtime.KeepAlive(&sOrig)
		runtime.KeepAlive(&sSize)
		d.rt.msgVoid(blit, d.rt.selEndEncoding)
	})
	if blitFailed {
		d.recordFault(webgpu.StageDevice, errors.New("metal: blitCommandEncoder returned nil"))
	}
}

func (d *Device) BeginRenderPass(encoder webgpu.CommandEncoder, pass webgpu.RenderPassDescriptor) webgpu.RenderPassEncoder {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0
	}
	er, ok := d.lookupLocked(uint64(encoder), resCommandEncoder)
	if !ok {
		d.failValidation("BeginRenderPass invalid encoder %d", encoder)
		return 0
	}
	enc := er.(*encoderRes)
	if enc.finished || enc.activePass != nil {
		d.failValidation("BeginRenderPass encoder %d is finished or already has an active pass", encoder)
		return 0
	}
	vr, vok := d.lookupLocked(uint64(pass.ColorAttachment.View), resTextureView)
	if !vok {
		d.failValidation("BeginRenderPass invalid texture view %d", pass.ColorAttachment.View)
		return 0
	}
	tv := vr.(*textureViewRes)
	if tv.tex == nil || tv.tex.usage&webgpu.TextureUsageRenderAttachment == 0 {
		d.failValidation("BeginRenderPass attachment texture lacks TextureUsageRenderAttachment")
		return 0
	}
	if pass.ColorAttachment.LoadOperation != webgpu.LoadOperationClear {
		d.failValidation("BeginRenderPass unsupported load operation %d", pass.ColorAttachment.LoadOperation)
		return 0
	}
	if pass.ColorAttachment.StoreOperation != webgpu.StoreOperationStore {
		d.failValidation("BeginRenderPass unsupported store operation %d", pass.ColorAttachment.StoreOperation)
		return 0
	}

	var mtlEnc uintptr
	d.rt.withAutoreleasePool(func() {
		rpd := d.rt.msgID(d.rt.clsMTLRenderPassDesc, d.rt.selRenderPassDescriptor)
		if rpd == 0 {
			return
		}
		cas := d.rt.msgID(rpd, d.rt.selColorAttachments)
		ca0 := d.rt.msgIDU64(cas, d.rt.selObjectAtSubscript, 0)
		d.rt.msgVoidPtr(ca0, d.rt.selSetTexture, tv.tex.mtlTex)
		d.rt.msgVoidU64(ca0, d.rt.selSetLoadAction, mtlLoadActionClear)
		d.rt.msgVoidU64(ca0, d.rt.selSetStoreAction, mtlStoreActionStore)
		cv := pass.ColorAttachment.ClearValue
		d.rt.msgVoidClearColor(ca0, d.rt.selSetClearColor, mtlClearColor{cv.Red, cv.Green, cv.Blue, cv.Alpha})
		mtlEnc = d.rt.msgIDPtr(enc.mtlCmdBuf, d.rt.selRenderCommandEncoderWithDesc, rpd)
		if mtlEnc != 0 {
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
		enc:        enc,
		mtlEnc:     mtlEnc,
		targetView: tv,
		rtWidth:    tv.tex.width,
		rtHeight:   tv.tex.height,
		rtFormat:   tv.tex.format,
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
	rpr, pok := d.lookupLocked(uint64(pass), resRenderPassEncoder)
	pr, ok := d.lookupLocked(uint64(pipeline), resRenderPipeline)
	if !pok || !ok {
		d.failValidation("SetPipeline invalid pass=%d or pipeline=%d", pass, pipeline)
		return
	}
	rp := rpr.(*renderPassRes)
	p := pr.(*pipelineRes)
	if rp.enc == nil || rp.enc.activePass != rp {
		d.failValidation("SetPipeline pass %d is not active", pass)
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
	rpr, pok := d.lookupLocked(uint64(pass), resRenderPassEncoder)
	gr, gok := d.lookupLocked(uint64(group), resBindGroup)
	if !pok || !gok {
		d.failValidation("SetBindGroup invalid pass=%d or group=%d", pass, group)
		return
	}
	if int(index) >= len((&renderPassRes{}).boundGroups) {
		d.failValidation("SetBindGroup index %d out of range", index)
		return
	}
	rp := rpr.(*renderPassRes)
	if rp.enc == nil || rp.enc.activePass != rp {
		d.failValidation("SetBindGroup pass %d is not active", pass)
		return
	}
	bg := gr.(*bindGroupRes)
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
	rpr, pok := d.lookupLocked(uint64(pass), resRenderPassEncoder)
	br, bok := d.lookupLocked(uint64(buffer), resBuffer)
	if !pok || !bok {
		d.failValidation("SetVertexBuffer invalid pass=%d or buffer=%d", pass, buffer)
		return
	}
	if slot != 0 {
		d.failValidation("SetVertexBuffer slot %d unsupported (only slot 0 supported)", slot)
		return
	}
	rp := rpr.(*renderPassRes)
	if rp.enc == nil || rp.enc.activePass != rp {
		d.failValidation("SetVertexBuffer pass %d is not active", pass)
		return
	}
	buf := br.(*bufferRes)
	if buf.usage&webgpu.BufferUsageVertex == 0 {
		d.failValidation("SetVertexBuffer buffer %d lacks BufferUsageVertex", buffer)
		return
	}
	boundSize := size
	if size == webgpu.WholeSize {
		if offset > buf.size {
			d.failValidation("SetVertexBuffer offset %d exceeds buffer size %d", offset, buf.size)
			return
		}
		boundSize = buf.size - offset
	} else if offset > buf.size || size > buf.size-offset {
		d.failValidation("SetVertexBuffer range [%d, +%d) exceeds buffer size %d", offset, size, buf.size)
		return
	}
	rp.boundVBuf = buf
	rp.vbufOffset = offset
	rp.vbufBoundSize = boundSize
	rp.enc.trackRef(d, buf)
}

func (d *Device) SetScissorRect(pass webgpu.RenderPassEncoder, x, y, width, height uint32) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	rpr, pok := d.lookupLocked(uint64(pass), resRenderPassEncoder)
	if !pok {
		d.failValidation("SetScissorRect invalid pass %d", pass)
		return
	}
	rp := rpr.(*renderPassRes)
	if rp.enc == nil || rp.enc.activePass != rp {
		d.failValidation("SetScissorRect pass %d is not active", pass)
		return
	}
	if uint64(x)+uint64(width) > uint64(rp.rtWidth) || uint64(y)+uint64(height) > uint64(rp.rtHeight) {
		d.failValidation("SetScissorRect (%d,%d,%d,%d) exceeds render target %dx%d",
			x, y, width, height, rp.rtWidth, rp.rtHeight)
		return
	}
	scissor := mtlScissorRect{
		X: uint64(x), Y: uint64(y), Width: uint64(width), Height: uint64(height),
	}
	d.rt.msgVoidScissor(rp.mtlEnc, d.rt.selSetScissorRect, &scissor)
	runtime.KeepAlive(&scissor)
}

func (d *Device) Draw(pass webgpu.RenderPassEncoder, vertexCount, instanceCount, firstVertex, firstInstance uint32) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	rpr, pok := d.lookupLocked(uint64(pass), resRenderPassEncoder)
	if !pok {
		d.failValidation("Draw invalid pass %d", pass)
		return
	}
	rp := rpr.(*renderPassRes)
	if rp.enc == nil || rp.enc.activePass != rp {
		d.failValidation("Draw pass %d is not active", pass)
		return
	}
	p := rp.boundPipe
	if p == nil {
		d.failValidation("Draw without bound RenderPipeline")
		return
	}

	groupCount := 0
	if p.layout != nil {
		groupCount = len(p.layout.groups)
	} else {
		groupCount = len(p.inferredGroups)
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
			needed := (uint64(firstInstance) + uint64(instanceCount)) * p.arrayStride
			if needed > rp.vbufBoundSize {
				d.failValidation("Draw instance range (%d + %d)*%d=%d exceeds bound vertex size %d",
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
		bg := rp.boundGroups[g]
		if !pipeChanged && rp.appliedGroups[g] == bg {
			continue
		}
		d.applyBindGroupLocked(rp, p, uint32(g), bg)
		rp.appliedGroups[g] = bg
	}
	if p.needsVertexBuffer && (pipeChanged || rp.appliedVBuf != rp.boundVBuf || rp.appliedVBufOff != rp.vbufOffset) {
		d.rt.msgVoidPtrU64U64(rp.mtlEnc, d.rt.selSetVertexBufferOffAt, rp.boundVBuf.mtlBuf, rp.vbufOffset, uint64(p.vertexBufferIndex))
		rp.appliedVBuf = rp.boundVBuf
		rp.appliedVBufOff = rp.vbufOffset
	}

	if vertexCount == 0 || instanceCount == 0 {
		return
	}
	d.rt.msgVoidDrawInstanced(
		rp.mtlEnc, d.rt.selDrawPrimitivesInstanced,
		mtlPrimitiveTypeTriangle,
		uint64(firstVertex),
		uint64(vertexCount),
		uint64(instanceCount),
		uint64(firstInstance),
	)
}

func (d *Device) applyBindGroupLocked(rp *renderPassRes, p *pipelineRes, group uint32, bg *bindGroupRes) {
	bindings := p.shader.spec.bindings
	for i := range bg.entries {
		e := &bg.entries[i]
		target, ok := findMetalTarget(bindings, group, e.binding)
		if !ok {
			continue
		}
		switch target.kind {
		case bindingBuffer:
			if e.visibility&webgpu.ShaderStageVertex != 0 {
				d.rt.msgVoidPtrU64U64(rp.mtlEnc, d.rt.selSetVertexBufferOffAt, e.buf.mtlBuf, e.offset, uint64(target.index))
			}
			if e.visibility&webgpu.ShaderStageFragment != 0 {
				d.rt.msgVoidPtrU64U64(rp.mtlEnc, d.rt.selSetFragmentBufferOffAt, e.buf.mtlBuf, e.offset, uint64(target.index))
			}
		case bindingTexture:
			if e.visibility&webgpu.ShaderStageVertex != 0 {
				d.rt.msgVoidPtrU64(rp.mtlEnc, d.rt.selSetVertexTextureAt, e.texView.tex.mtlTex, uint64(target.index))
			}
			if e.visibility&webgpu.ShaderStageFragment != 0 {
				d.rt.msgVoidPtrU64(rp.mtlEnc, d.rt.selSetFragmentTextureAt, e.texView.tex.mtlTex, uint64(target.index))
			}
		case bindingSampler:
			if e.visibility&webgpu.ShaderStageVertex != 0 {
				d.rt.msgVoidPtrU64(rp.mtlEnc, d.rt.selSetVertexSamplerAt, e.sampler.mtlSamp, uint64(target.index))
			}
			if e.visibility&webgpu.ShaderStageFragment != 0 {
				d.rt.msgVoidPtrU64(rp.mtlEnc, d.rt.selSetFragmentSamplerAt, e.sampler.mtlSamp, uint64(target.index))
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
			if a.Binding == w.Binding && a.Visibility == w.Visibility &&
				a.Buffer == w.Buffer && a.TextureSample == w.TextureSample && a.Sampler == w.Sampler {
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
	rp := rpr.(*renderPassRes)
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
		refs = make([]managedRes, len(enc.refs))
		copy(refs, enc.refs)
	}
	enc.refs = enc.inlineRefs[:0]

	cmd := &cmdBufRes{mtlCmdBuf: cb, refs: refs}
	return webgpu.CommandBuffer(d.registerLocked(resCommandBuffer, "cmdbuf", cmd))
}

func (d *Device) Submit(command webgpu.CommandBuffer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return
	}
	cr, ok := d.lookupLocked(uint64(command), resCommandBuffer)
	if !ok {
		d.failValidation("Submit invalid command buffer %d", command)
		return
	}
	cmd := cr.(*cmdBufRes)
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
		if r != nil {
			h := r.header()
			if seq > h.lastSubmitSeq {
				h.lastSubmitSeq = seq
			}
		}
	}
	d.incRefLocked(cmd)
	d.pending = cmd.mtlCmdBuf
	d.pendingSeq = seq
	d.pendingCmd = cmd
	d.pendingRefs = cmd.refs
	cmd.refs = nil

	d.rt.msgVoid(d.pending, d.rt.selCommit)
}

func (d *Device) MapRead(buffer webgpu.Buffer, offset, size uint64, done func([]byte, error)) {
	if done == nil {
		return
	}
	d.mu.Lock()
	if d.closed || d.closing {
		d.mu.Unlock()
		done(nil, webgpu.WrapStage(webgpu.StageDevice, errors.New("metal: MapRead on closed device")))
		return
	}
	if err := d.Fault(); err != nil {
		d.mu.Unlock()
		done(nil, err)
		return
	}
	r, ok := d.lookupLocked(uint64(buffer), resBuffer)
	if !ok {
		d.failValidation("MapRead invalid buffer %d", buffer)
		err := d.Fault()
		d.mu.Unlock()
		done(nil, err)
		return
	}
	buf := r.(*bufferRes)
	if buf.usage&webgpu.BufferUsageMapRead == 0 {
		d.failValidation("MapRead buffer %d lacks BufferUsageMapRead", buffer)
		err := d.Fault()
		d.mu.Unlock()
		done(nil, err)
		return
	}
	if buf.mappedCount > 0 {
		d.failValidation("MapRead buffer %d is already mapped", buffer)
		err := d.Fault()
		d.mu.Unlock()
		done(nil, err)
		return
	}
	readLen := size
	if size == webgpu.WholeSize {
		if offset > buf.size {
			d.failValidation("MapRead offset %d exceeds buffer size %d", offset, buf.size)
			err := d.Fault()
			d.mu.Unlock()
			done(nil, err)
			return
		}
		readLen = buf.size - offset
	} else if offset > buf.size || size > buf.size-offset {
		d.failValidation("MapRead range [%d, +%d) exceeds buffer size %d", offset, size, buf.size)
		err := d.Fault()
		d.mu.Unlock()
		done(nil, err)
		return
	}

	if buf.lastSubmitSeq > d.completedSeq {
		d.drainPendingLocked()
		if err := d.Fault(); err != nil {
			d.mu.Unlock()
			done(nil, err)
			return
		}
	}

	var view []byte
	if readLen == 0 {
		view = []byte{}
	} else {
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
	if d.reading == target {
		d.reading = target.prev
		target.prev = nil
		return
	}
	for cur := d.reading; cur != nil; cur = cur.prev {
		if cur.prev == target {
			cur.prev = target.prev
			target.prev = nil
			return
		}
	}
}

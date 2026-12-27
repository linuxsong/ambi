//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"errors"
	"math"
	"runtime"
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

func (d *Device) validateTexRegionLocked(op string, tex *imageRes, orig webgpu.Origin3D, size webgpu.Extent3D) bool {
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

func (d *Device) lookupOpenEncoderLocked(encoder webgpu.CommandEncoder, op string) (*encoderRes, bool) {
	enc, ok := lookup[*encoderRes](d, uint64(encoder), op)
	if !ok {
		return nil, false
	}
	if enc.ended || enc.failed || enc.activePass != nil || enc.vkCB == 0 {
		d.failValidation("%s encoder %d is finished, failed, or has an active render pass", op, encoder)
		return nil, false
	}
	return enc, true
}

func (d *Device) lookupActivePassLocked(pass webgpu.RenderPassEncoder, op string) (*renderPassRes, bool) {
	rp, ok := lookup[*renderPassRes](d, uint64(pass), op)
	if !ok {
		return nil, false
	}
	if rp.enc == nil || rp.enc.activePass != rp || rp.enc.ended || rp.enc.failed {
		d.failValidation("%s pass %d is not active", op, pass)
		return nil, false
	}
	return rp, true
}

func (d *Device) ensurePendingTransferLocked() bool {
	pt := &d.pendingTransfer
	if pt.recording && pt.vkCB != 0 {
		return true
	}
	cb, res, err := d.acquireCommandBufferLocked()
	if err != nil {
		d.recordVKResult("vkAllocateCommandBuffers(transfer)", res)
		return false
	}
	if res := d.vkBeginOneTimeCBLocked(cb); res != vkSuccess {
		d.freeOrQuarantineCBLocked(cb)
		d.recordVKResult("vkBeginCommandBuffer(transfer)", res)
		return false
	}
	pt.vkCB = cb
	pt.recording = true
	if pt.dirtyDstTextures == nil {
		pt.dirtyDstTextures = make(map[*imageRes]struct{})
	}
	if pt.recordingLayouts == nil {
		pt.recordingLayouts = make(map[*imageRes]uint32)
	}
	return true
}

func (d *Device) addPendingRefUniqueLocked(r refCountedRes) {
	if slices.Contains(d.pendingTransfer.refs, r) {
		return
	}
	d.retainRefLocked(r)
	d.pendingTransfer.refs = append(d.pendingTransfer.refs, r)
}

func (d *Device) ensureTexSteadyInPendingLocked(tex *imageRes) bool {
	if tex.execLayout != vkImageLayoutUndefined {
		return true
	}
	if _, recorded := d.pendingTransfer.recordingLayouts[tex]; recorded {
		return true
	}
	if !d.ensurePendingTransferLocked() {
		return false
	}
	dstStage, dstAccess := usageDstSync(tex.usage)
	if !d.cmdImageBarrierLocked(
		d.pendingTransfer.vkCB,
		tex.vkImg,
		vkImageLayoutUndefined,
		tex.steadyLayout,
		vkPipelineStageTopOfPipeBit,
		0,
		dstStage,
		dstAccess,
	) {
		return false
	}
	d.pendingTransfer.recordingLayouts[tex] = tex.steadyLayout
	d.addPendingRefUniqueLocked(tex)
	return true
}

func (d *Device) discardPendingTransferLocked() {
	pt := &d.pendingTransfer
	if pt.vkCB != 0 {
		d.freeOrQuarantineCBLocked(pt.vkCB)
		pt.vkCB = 0
	}
	pt.recording = false
	clear(pt.dirtyDstTextures)
	clear(pt.recordingLayouts)
	for i, r := range pt.refs {
		pt.refs[i] = nil
		d.releaseRefLocked(r)
	}
	pt.refs = pt.refs[:0]
}

type sealedTransfer struct {
	vkCB uintptr
	refs []refCountedRes
}

func (d *Device) hasPendingTransferLocked() bool {
	return d.pendingTransfer.recording && d.pendingTransfer.vkCB != 0
}

func (d *Device) releaseSealedTransferLocked(tr sealedTransfer) {
	if tr.vkCB != 0 {
		d.freeOrQuarantineCBLocked(tr.vkCB)
	}
	for i, r := range tr.refs {
		tr.refs[i] = nil
		d.releaseRefLocked(r)
	}
}

func (d *Device) ensureTexReadyForEncoderLocked(enc *encoderRes, tex *imageRes) bool {
	if !tex.isSwapchain {
		return d.ensureTexSteadyInPendingLocked(tex)
	}
	if !d.validateLiveTextureLocked("encoder swapchain", tex) {
		return false
	}
	if slices.Contains(enc.rtTouched, tex) {
		return true
	}
	if enc.swapchainNeedsPreInit != nil && enc.swapchainNeedsPreInit != tex {
		d.failValidation("command encoder references multiple swapchain textures needing pre-init")
		return false
	}
	enc.swapchainNeedsPreInit = tex
	return true
}

func (d *Device) sealPendingTransferLocked(swapchainPreInit *imageRes, waitDstStage uint32) (sealed sealedTransfer, initTex []*imageRes, hasTransfer, ok bool) {
	pt := &d.pendingTransfer
	if swapchainPreInit != nil {
		if !d.ensurePendingTransferLocked() {
			return sealedTransfer{}, nil, false, false
		}
		dstStage, dstAccess := usageDstSync(swapchainPreInit.usage)
		if !d.cmdImageBarrierLocked(
			pt.vkCB,
			swapchainPreInit.vkImg,
			vkImageLayoutUndefined,
			swapchainPreInit.steadyLayout,
			waitDstStage,
			0,
			dstStage,
			dstAccess,
		) {
			d.discardPendingTransferLocked()
			return sealedTransfer{}, nil, false, false
		}
		pt.recordingLayouts[swapchainPreInit] = swapchainPreInit.steadyLayout
	}
	if !pt.recording || pt.vkCB == 0 {
		return sealedTransfer{}, nil, false, true
	}
	for tex := range pt.dirtyDstTextures {
		dstStage, dstAccess := usageDstSync(tex.usage)
		if !d.cmdImageBarrierLocked(
			pt.vkCB,
			tex.vkImg,
			vkImageLayoutTransferDstOptimal,
			tex.steadyLayout,
			vkPipelineStageTransferBit,
			vkAccessTransferWriteBit,
			dstStage,
			dstAccess,
		) {
			d.discardPendingTransferLocked()
			return sealedTransfer{}, nil, false, false
		}
	}
	if res := d.devFn.endCommandBuffer(pt.vkCB); res != vkSuccess {
		d.recordVKResult("vkEndCommandBuffer(transfer)", res)
		d.discardPendingTransferLocked()
		return sealedTransfer{}, nil, false, false
	}
	for tex := range pt.recordingLayouts {
		if tex.execLayout == vkImageLayoutUndefined {
			initTex = append(initTex, tex)
		}
	}
	sealed = sealedTransfer{
		vkCB: pt.vkCB,
		refs: slices.Clone(pt.refs),
	}
	// Ownership of pt.vkCB and pt.refs transfers into sealed.
	pt.vkCB = 0
	pt.recording = false
	clear(pt.dirtyDstTextures)
	clear(pt.recordingLayouts)
	clear(pt.refs)
	pt.refs = pt.refs[:0]
	return sealed, initTex, true, true
}

func (d *Device) validateWriteBufferArgsLocked(buffer webgpu.Buffer, offset, n uint64) (*bufferRes, bool) {
	buf, ok := lookup[*bufferRes](d, uint64(buffer), "WriteBuffer")
	if !ok {
		return nil, false
	}
	if buf.mappedCount > 0 {
		d.failValidation("WriteBuffer buffer %d is currently mapped", buffer)
		return nil, false
	}
	if buf.usage&webgpu.BufferUsageCopyDestination == 0 {
		d.failValidation("WriteBuffer buffer %d lacks BufferUsageCopyDestination", buffer)
		return nil, false
	}
	if offset > buf.size || n > buf.size-offset {
		d.failValidation("WriteBuffer range [%d, +%d) exceeds buffer size %d", offset, n, buf.size)
		return nil, false
	}
	return buf, true
}

// WriteBuffer waits outside d.mu until prior submissions referencing buffer
// retire, copies data into its host-mapped range, and flushes non-coherent pages.
func (d *Device) WriteBuffer(buffer webgpu.Buffer, offset uint64, data []byte) {
	n := uint64(len(data))
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reapCompletedLocked()
	if d.unusableLocked() {
		return
	}
	buf, ok := d.validateWriteBufferArgsLocked(buffer, offset, n)
	if !ok || n == 0 {
		return
	}
	for buf.lastSubmitSeq > d.CompletedSeq() {
		target := buf.lastSubmitSeq
		d.mu.Unlock()
		d.waitForSeq(target)
		d.mu.Lock()
		d.reapCompletedLocked()
		if d.unusableLocked() {
			return
		}
		buf, ok = d.validateWriteBufferArgsLocked(buffer, offset, n)
		if !ok {
			return
		}
	}
	if buf.block == nil || uint64(len(buf.block.mapped)) < offset+n {
		d.failValidation("WriteBuffer buffer %d is not host-mapped", buffer)
		return
	}
	copy(buf.block.mapped[offset:offset+n], data)
	runtime.KeepAlive(data)
	if !buf.block.coherent {
		res := d.memAlloc.flushRange(buf.block, offset, n)
		d.recordVKResult("vkFlushMappedMemoryRanges(WriteBuffer)", res)
	}
}

func (d *Device) computeStagingPitchLocked(tex *imageRes, width, height uint32) (rowBytes, pitch, stageSize uint64, ok bool) {
	baseAlign := max(uint64(4), d.limits.optimalBufferCopyOffsetAlignment, d.limits.optimalBufferCopyRowPitchAlignment)
	rowAlign, lcmOK := lcmChecked(tex.bpp, baseAlign)
	if !lcmOK {
		return 0, 0, 0, false
	}
	rowBytes = uint64(width) * tex.bpp
	pitch, ok = alignUpChecked(rowBytes, rowAlign)
	if !ok {
		return 0, 0, 0, false
	}
	if height == 1 {
		return rowBytes, pitch, rowBytes, true
	}
	span := pitch
	rows := uint64(height - 1)
	if span > 0 && rows > math.MaxUint64/span {
		return 0, 0, 0, false
	}
	stageSize, ok = addChecked(span*rows, rowBytes)
	if !ok {
		return 0, 0, 0, false
	}
	return rowBytes, pitch, stageSize, true
}

// WriteTexture stages tightly packed texel rows into a temporary HostUpload
// buffer and records the upload into pendingTransfer for the next Submit.
func (d *Device) WriteTexture(destination webgpu.TextureCopy, data []byte, layout webgpu.TextureDataLayout, size webgpu.Extent3D) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reapCompletedLocked()
	if d.unusableLocked() {
		return
	}
	tex, ok := lookup[*imageRes](d, uint64(destination.Texture), "WriteTexture")
	if !ok {
		return
	}
	if !d.validateLiveTextureLocked("WriteTexture", tex) {
		return
	}
	if tex.usage&webgpu.TextureUsageCopyDestination == 0 {
		d.failValidation("WriteTexture texture %d lacks TextureUsageCopyDestination", destination.Texture)
		return
	}
	if !d.validateTexRegionLocked("WriteTexture", tex, destination.Origin, size) {
		return
	}
	if size.Width == 0 || size.Height == 0 {
		if layout.Offset > uint64(len(data)) {
			d.failValidation("WriteTexture offset=%d exceeds byte count %d", layout.Offset, len(data))
		}
		return
	}
	srcBPR, ok := d.validateTexLayoutLocked("WriteTexture", tex.bpp, size, layout, uint64(len(data)))
	if !ok {
		return
	}
	rowBytes, dstPitch, stageSize, ok := d.computeStagingPitchLocked(tex, size.Width, size.Height)
	if !ok || stageSize > uint64(math.MaxInt) {
		d.failValidation("WriteTexture staging size overflow")
		return
	}
	staging, err := d.createBufferInternalLocked(stageSize, vkBufferUsageTransferSrcBit, memPolicyHostUpload, stageSize, 0)
	if err != nil {
		return
	}
	if !d.fillStagingRowsLocked(staging, data, layout.Offset, srcBPR, rowBytes, dstPitch, size.Height) {
		d.releaseRefLocked(staging)
		return
	}
	if !d.ensurePendingTransferLocked() {
		d.releaseRefLocked(staging)
		return
	}

	oldLayout, recorded := d.pendingTransfer.recordingLayouts[tex]
	if !recorded {
		oldLayout = tex.execLayout
	}
	srcStage, srcAccess := vkPipelineStageTopOfPipeBit, uint32(0)
	if oldLayout != vkImageLayoutUndefined {
		srcStage, srcAccess = usageSrcSync(tex.usage)
	}
	if _, dirty := d.pendingTransfer.dirtyDstTextures[tex]; dirty {
		srcStage |= vkPipelineStageTransferBit
		srcAccess |= vkAccessTransferWriteBit
	}
	if !d.cmdImageBarrierLocked(
		d.pendingTransfer.vkCB,
		tex.vkImg,
		oldLayout,
		vkImageLayoutTransferDstOptimal,
		srcStage,
		srcAccess,
		vkPipelineStageTransferBit,
		vkAccessTransferWriteBit,
	) {
		d.releaseRefLocked(staging)
		return
	}
	bufRowLen := uint32(0)
	if size.Height > 1 {
		bufRowLen = uint32(dstPitch / tex.bpp)
	}
	if !d.cmdCopyBufferToImageLocked(d.pendingTransfer.vkCB, staging.vkBuf, tex.vkImg, bufRowLen, destination.Origin, size) {
		d.releaseRefLocked(staging)
		return
	}
	d.pendingTransfer.recordingLayouts[tex] = vkImageLayoutTransferDstOptimal
	d.pendingTransfer.dirtyDstTextures[tex] = struct{}{}
	// Transfer ownership of staging (already refs=1) directly into pendingTransfer.refs.
	d.pendingTransfer.refs = append(d.pendingTransfer.refs, staging)
	d.addPendingRefUniqueLocked(tex)
}

func (d *Device) fillStagingRowsLocked(staging *bufferRes, data []byte, offset, srcBPR, rowBytes, dstPitch uint64, height uint32) bool {
	if staging.block == nil || uint64(len(staging.block.mapped)) < staging.size {
		d.failValidation("WriteTexture staging buffer is not host-mapped")
		return false
	}
	dst := staging.block.mapped[:staging.size]
	if height == 1 || srcBPR == dstPitch {
		copy(dst, data[offset:offset+staging.size])
	} else {
		for y := range uint64(height) {
			srcOff := offset + y*srcBPR
			dstOff := y * dstPitch
			copy(dst[dstOff:dstOff+rowBytes], data[srcOff:srcOff+rowBytes])
		}
	}
	runtime.KeepAlive(data)
	if !staging.block.coherent {
		res := d.memAlloc.flushRange(staging.block, 0, staging.size)
		if res != vkSuccess {
			d.recordVKResult("vkFlushMappedMemoryRanges(WriteTexture)", res)
			return false
		}
	}
	return true
}

// CreateCommandEncoder allocates (or reuses a retired healthy CB) and begins
// a primary one-time Vulkan command buffer.
func (d *Device) CreateCommandEncoder() webgpu.CommandEncoder {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reapCompletedLocked()
	if d.unusableLocked() {
		return 0
	}
	cb, res, err := d.acquireCommandBufferLocked()
	if err != nil {
		d.recordVKResult("vkAllocateCommandBuffers", res)
		return 0
	}
	if res := d.vkBeginOneTimeCBLocked(cb); res != vkSuccess {
		d.freeOrQuarantineCBLocked(cb)
		d.recordVKResult("vkBeginCommandBuffer", res)
		return 0
	}
	enc := &encoderRes{vkCB: cb}
	enc.refs = enc.inlineRefs[:0]
	return webgpu.CommandEncoder(d.registerLocked(enc))
}

func rectsOverlap(a, b webgpu.Origin3D, size webgpu.Extent3D) bool {
	overlapX := uint64(a.X) < uint64(b.X)+uint64(size.Width) && uint64(b.X) < uint64(a.X)+uint64(size.Width)
	overlapY := uint64(a.Y) < uint64(b.Y)+uint64(size.Height) && uint64(b.Y) < uint64(a.Y)+uint64(size.Height)
	return overlapX && overlapY
}

// CopyTextureToTexture records an image-to-image copy with full entry/exit
// layout and SyncVal barriers (using VK_IMAGE_LAYOUT_GENERAL for same-texture copies).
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
	srcTex, ok := lookup[*imageRes](d, uint64(source.Texture), "CopyTextureToTexture")
	if !ok {
		enc.failed = true
		return
	}
	dstTex, ok := lookup[*imageRes](d, uint64(destination.Texture), "CopyTextureToTexture")
	if !ok {
		enc.failed = true
		return
	}
	if !d.validateLiveTextureLocked("CopyTextureToTexture(src)", srcTex) ||
		!d.validateLiveTextureLocked("CopyTextureToTexture(dst)", dstTex) {
		enc.failed = true
		return
	}
	if srcTex.usage&webgpu.TextureUsageCopySource == 0 || dstTex.usage&webgpu.TextureUsageCopyDestination == 0 {
		enc.failed = true
		d.failValidation("CopyTextureToTexture missing CopySource/CopyDestination usage")
		return
	}
	if srcTex.format != dstTex.format {
		enc.failed = true
		d.failValidation("CopyTextureToTexture format mismatch (%d vs %d)", srcTex.format, dstTex.format)
		return
	}
	if !d.validateTexRegionLocked("CopyTextureToTexture", srcTex, source.Origin, size) ||
		!d.validateTexRegionLocked("CopyTextureToTexture", dstTex, destination.Origin, size) {
		enc.failed = true
		return
	}
	if srcTex == dstTex && rectsOverlap(source.Origin, destination.Origin, size) {
		enc.failed = true
		d.failValidation("CopyTextureToTexture overlapping copy on the same texture")
		return
	}
	if size.Width == 0 || size.Height == 0 {
		return
	}
	if !d.ensureTexReadyForEncoderLocked(enc, srcTex) || !d.ensureTexReadyForEncoderLocked(enc, dstTex) {
		enc.failed = true
		return
	}
	enc.addRefLocked(d, srcTex)
	enc.addRefLocked(d, dstTex)

	if srcTex == dstTex {
		if !d.recordSameTexCopyLocked(enc.vkCB, srcTex, source.Origin, destination.Origin, size) {
			enc.failed = true
		}
		return
	}
	if !d.recordCrossTexCopyLocked(enc.vkCB, srcTex, dstTex, source.Origin, destination.Origin, size) {
		enc.failed = true
	}
}

func (d *Device) recordSameTexCopyLocked(cb uintptr, tex *imageRes, srcOrig, dstOrig webgpu.Origin3D, size webgpu.Extent3D) bool {
	srcStage, srcAccess := usageSrcSync(tex.usage)
	if !d.cmdImageBarrierLocked(cb, tex.vkImg, tex.steadyLayout, vkImageLayoutGeneral, srcStage, srcAccess, vkPipelineStageTransferBit, vkAccessTransferReadBit|vkAccessTransferWriteBit) {
		return false
	}
	if !d.cmdCopyImageLocked(cb, tex.vkImg, vkImageLayoutGeneral, tex.vkImg, vkImageLayoutGeneral, srcOrig, dstOrig, size) {
		return false
	}
	dstStage, dstAccess := usageDstSync(tex.usage)
	return d.cmdImageBarrierLocked(cb, tex.vkImg, vkImageLayoutGeneral, tex.steadyLayout, vkPipelineStageTransferBit, vkAccessTransferReadBit|vkAccessTransferWriteBit, dstStage, dstAccess)
}

func (d *Device) recordCrossTexCopyLocked(cb uintptr, srcTex, dstTex *imageRes, srcOrig, dstOrig webgpu.Origin3D, size webgpu.Extent3D) bool {
	sStage, sAccess := usageSrcSync(srcTex.usage)
	dStage, dAccess := usageSrcSync(dstTex.usage)
	if !d.cmdImageBarrierPairLocked(
		cb,
		srcTex.vkImg, srcTex.steadyLayout, vkImageLayoutTransferSrcOptimal, sStage, sAccess, vkPipelineStageTransferBit, vkAccessTransferReadBit,
		dstTex.vkImg, dstTex.steadyLayout, vkImageLayoutTransferDstOptimal, dStage, dAccess, vkPipelineStageTransferBit, vkAccessTransferWriteBit,
	) {
		return false
	}
	if !d.cmdCopyImageLocked(cb, srcTex.vkImg, vkImageLayoutTransferSrcOptimal, dstTex.vkImg, vkImageLayoutTransferDstOptimal, srcOrig, dstOrig, size) {
		return false
	}
	sDstStage, sDstAccess := usageDstSync(srcTex.usage)
	dDstStage, dDstAccess := usageDstSync(dstTex.usage)
	return d.cmdImageBarrierPairLocked(
		cb,
		srcTex.vkImg, vkImageLayoutTransferSrcOptimal, srcTex.steadyLayout, vkPipelineStageTransferBit, 0, sDstStage, sDstAccess,
		dstTex.vkImg, vkImageLayoutTransferDstOptimal, dstTex.steadyLayout, vkPipelineStageTransferBit, vkAccessTransferWriteBit, dDstStage, dDstAccess,
	)
}

// CopyTextureToBuffer validates WebGPU copy alignment rules (mirroring metalnative)
// and wraps the copy with bidirectional image and buffer synchronization barriers.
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
	srcTex, ok := lookup[*imageRes](d, uint64(source.Texture), "CopyTextureToBuffer")
	if !ok {
		enc.failed = true
		return
	}
	if !d.validateLiveTextureLocked("CopyTextureToBuffer", srcTex) {
		enc.failed = true
		return
	}
	dstBuf, ok := lookup[*bufferRes](d, uint64(destination.Buffer), "CopyTextureToBuffer")
	if !ok {
		enc.failed = true
		return
	}
	bufRowLen, earlyExit, ok := d.validateCopyTexToBufLocked(srcTex, dstBuf, source.Origin, destination.Layout, size)
	if !ok {
		enc.failed = true
		return
	}
	if earlyExit {
		return
	}
	if !d.ensureTexReadyForEncoderLocked(enc, srcTex) {
		enc.failed = true
		return
	}
	enc.addRefLocked(d, srcTex)
	enc.addRefLocked(d, dstBuf)

	sStage, sAccess := usageSrcSync(srcTex.usage)
	if !d.cmdImageBarrierLocked(enc.vkCB, srcTex.vkImg, srcTex.steadyLayout, vkImageLayoutTransferSrcOptimal, sStage, sAccess, vkPipelineStageTransferBit, vkAccessTransferReadBit) {
		enc.failed = true
		return
	}
	bPreStage, bPreAccess := dstBufPreCopySync(dstBuf.usage)
	if !d.cmdBufferBarrierLocked(enc.vkCB, dstBuf.vkBuf, bPreStage, bPreAccess, vkPipelineStageTransferBit, vkAccessTransferWriteBit) {
		enc.failed = true
		return
	}
	if !d.cmdCopyImageToBufferLocked(enc.vkCB, srcTex.vkImg, dstBuf.vkBuf, destination.Layout.Offset, bufRowLen, source.Origin, size) {
		enc.failed = true
		return
	}
	sDstStage, sDstAccess := usageDstSync(srcTex.usage)
	if !d.cmdImageBarrierLocked(enc.vkCB, srcTex.vkImg, vkImageLayoutTransferSrcOptimal, srcTex.steadyLayout, vkPipelineStageTransferBit, 0, sDstStage, sDstAccess) {
		enc.failed = true
		return
	}
	bPostStage, bPostAccess := dstBufPostCopySync(dstBuf.usage)
	if !d.cmdBufferBarrierLocked(enc.vkCB, dstBuf.vkBuf, vkPipelineStageTransferBit, vkAccessTransferWriteBit, bPostStage, bPostAccess) {
		enc.failed = true
	}
}

func (d *Device) validateCopyTexToBufLocked(srcTex *imageRes, dstBuf *bufferRes, orig webgpu.Origin3D, layout webgpu.TextureDataLayout, size webgpu.Extent3D) (bufRowLen uint32, earlyExit, ok bool) {
	if dstBuf.mappedCount > 0 {
		d.failValidation("CopyTextureToBuffer destination buffer is currently mapped")
		return 0, false, false
	}
	if srcTex.usage&webgpu.TextureUsageCopySource == 0 || dstBuf.usage&webgpu.BufferUsageCopyDestination == 0 {
		d.failValidation("CopyTextureToBuffer missing CopySource/CopyDestination usage")
		return 0, false, false
	}
	if !d.validateTexRegionLocked("CopyTextureToBuffer", srcTex, orig, size) {
		return 0, false, false
	}
	if layout.Offset%srcTex.bpp != 0 {
		d.failValidation("CopyTextureToBuffer offset %d must be aligned to texel size %d", layout.Offset, srcTex.bpp)
		return 0, false, false
	}
	if optOff := d.limits.optimalBufferCopyOffsetAlignment; optOff > 1 && layout.Offset%optOff != 0 {
		d.failValidation("CopyTextureToBuffer offset %d must be aligned to device optimal %d", layout.Offset, optOff)
		return 0, false, false
	}
	if layout.BytesPerRow != 0 && layout.BytesPerRow%256 != 0 {
		d.failValidation("CopyTextureToBuffer BytesPerRow %d must be a multiple of 256", layout.BytesPerRow)
		return 0, false, false
	}
	if size.Width == 0 || size.Height == 0 {
		return 0, true, true
	}
	bpr, valid := d.validateTexLayoutLocked("CopyTextureToBuffer", srcTex.bpp, size, layout, dstBuf.size)
	if !valid {
		return 0, false, false
	}
	if bpr%srcTex.bpp != 0 {
		d.failValidation("CopyTextureToBuffer BytesPerRow %d must be aligned to texel size %d", bpr, srcTex.bpp)
		return 0, false, false
	}
	if size.Height > 1 {
		if bpr > math.MaxInt32 {
			d.failValidation("CopyTextureToBuffer BytesPerRow %d exceeds MaxInt32", bpr)
			return 0, false, false
		}
		if optPitch := d.limits.optimalBufferCopyRowPitchAlignment; optPitch > 1 && bpr%optPitch != 0 {
			d.failValidation("CopyTextureToBuffer BytesPerRow %d must be aligned to device optimal %d", bpr, optPitch)
			return 0, false, false
		}
		rowTexels := bpr / srcTex.bpp
		if rowTexels > math.MaxUint32 {
			d.failValidation("CopyTextureToBuffer row texels %d exceeds uint32", rowTexels)
			return 0, false, false
		}
		bufRowLen = uint32(rowTexels)
	}
	return bufRowLen, false, true
}

// BeginRenderPass opens an inline render pass using the cached RenderPass
// template and Framebuffer matching (view, format, steadyLayout, w, h).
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
	tv, ok := lookup[*imageViewRes](d, uint64(pass.ColorAttachment.View), "BeginRenderPass")
	if !ok {
		enc.failed = true
		return 0
	}
	if !d.validateLiveTextureViewLocked("BeginRenderPass", tv) {
		enc.failed = true
		return 0
	}
	if tv.tex.usage&webgpu.TextureUsageRenderAttachment == 0 || tv.tex.format == webgpu.TextureFormatRGBA32Float {
		enc.failed = true
		d.failValidation("BeginRenderPass attachment texture invalid or lacks RenderAttachment usage")
		return 0
	}
	if pass.ColorAttachment.LoadOperation != webgpu.LoadOperationClear || pass.ColorAttachment.StoreOperation != webgpu.StoreOperationStore {
		enc.failed = true
		d.failValidation("BeginRenderPass unsupported load/store operation (%d/%d)", pass.ColorAttachment.LoadOperation, pass.ColorAttachment.StoreOperation)
		return 0
	}
	tex := tv.tex
	rpHandle := d.renderPasses[renderPassKey{format: tex.vkFormat, finalLayout: tex.steadyLayout}]
	if rpHandle == 0 {
		enc.failed = true
		d.failValidation("BeginRenderPass missing render pass template for format %d layout %d", tex.format, tex.steadyLayout)
		return 0
	}
	fb, res, err := d.getOrCreateFramebufferLocked(tv.vkView, tex.vkFormat, tex.steadyLayout, tex.width, tex.height)
	if err != nil {
		enc.failed = true
		d.recordVKResult("vkCreateFramebuffer", res)
		return 0
	}
	if !d.cmdBeginRenderPassLocked(enc.vkCB, rpHandle, fb, tex.width, tex.height, pass.ColorAttachment.ClearValue) {
		enc.failed = true
		return 0
	}
	// Apply negative-height viewport to match WebGPU/Metal top-down NDC Y axis,
	// and initialize dynamic scissor to the full render target.
	if !d.cmdSetViewportLocked(enc.vkCB, tex.width, tex.height) {
		d.devFn.cmdEndRenderPass(enc.vkCB)
		enc.failed = true
		return 0
	}
	fullScissor := vkRect2D{extent: vkExtent2D{width: tex.width, height: tex.height}}
	if !d.cmdSetScissorLocked(enc.vkCB, fullScissor) {
		d.devFn.cmdEndRenderPass(enc.vkCB)
		enc.failed = true
		return 0
	}

	enc.addRefLocked(d, tv)
	enc.addRefLocked(d, tex)
	if !slices.Contains(enc.rtTouched, tex) {
		enc.rtTouched = append(enc.rtTouched, tex)
	}
	rp := &renderPassRes{
		enc:               enc,
		rtView:            tv,
		rtTex:             tex,
		appliedScissor:    fullScissor,
		hasAppliedScissor: true,
	}
	id := d.registerLocked(rp)
	enc.activePass = rp
	enc.activePassID = id
	return webgpu.RenderPassEncoder(id)
}

// SetPipeline records the pending pipeline for subsequent Draw calls.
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
		rp.enc.failed = true
		return
	}
	if p.colorFormat != rp.rtTex.format {
		rp.enc.failed = true
		d.failValidation("SetPipeline format %d does not match render target format %d", p.colorFormat, rp.rtTex.format)
		return
	}
	rp.enc.addRefLocked(d, p)
	rp.curPipeline = p
}

// SetBindGroup records the pending bind group for slot index (0 or 1).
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
		rp.enc.failed = true
		return
	}
	for i := range bg.entries {
		if bg.entries[i].kind == bindingTexture && !d.validateLiveTextureViewLocked("SetBindGroup", bg.entries[i].view) {
			rp.enc.failed = true
			return
		}
	}
	if int(index) >= len(rp.sets) {
		rp.enc.failed = true
		d.failValidation("SetBindGroup index %d out of range", index)
		return
	}
	rp.enc.addRefLocked(d, bg)
	rp.sets[index] = bg
	rp.dirtyMask |= 1 << index
}

// SetVertexBuffer records the pending instanced vertex buffer on slot 0.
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
		rp.enc.failed = true
		return
	}
	if slot != 0 {
		rp.enc.failed = true
		d.failValidation("SetVertexBuffer slot %d unsupported (only slot 0 supported)", slot)
		return
	}
	if buf.mappedCount > 0 {
		rp.enc.failed = true
		d.failValidation("SetVertexBuffer buffer %d is currently mapped", buffer)
		return
	}
	if buf.usage&webgpu.BufferUsageVertex == 0 {
		rp.enc.failed = true
		d.failValidation("SetVertexBuffer buffer %d lacks BufferUsageVertex", buffer)
		return
	}
	if offset%4 != 0 {
		rp.enc.failed = true
		d.failValidation("SetVertexBuffer offset %d must be 4-byte aligned", offset)
		return
	}
	boundSize, ok := d.validateBufferRangeLocked("SetVertexBuffer", buf.size, offset, size, true)
	if !ok {
		rp.enc.failed = true
		return
	}
	rp.enc.addRefLocked(d, buf)
	rp.curVBuf = buf
	rp.curVBufOff = offset
	rp.curVBufSize = boundSize
}

// SetScissorRect validates bounds strictly (no clamping) and defers vkCmdSetScissor until Draw.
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
	if uint64(x)+uint64(width) > uint64(rp.rtTex.width) || uint64(y)+uint64(height) > uint64(rp.rtTex.height) {
		rp.enc.failed = true
		d.failValidation("SetScissorRect (%d,%d,%d,%d) exceeds render target %dx%d", x, y, width, height, rp.rtTex.width, rp.rtTex.height)
		return
	}
	rp.pendingScissor = vkRect2D{
		offset: vkOffset2D{x: int32(x), y: int32(y)},
		extent: vkExtent2D{width: width, height: height},
	}
	rp.hasPendingScissor = true
}

func (d *Device) validateDrawLocked(rp *renderPassRes, vertexCount, instanceCount, firstVertex, firstInstance uint32) bool {
	p := rp.curPipeline
	if p == nil {
		d.failValidation("Draw without bound RenderPipeline")
		return false
	}
	for g, wantLayout := range p.layout.groups {
		bg := rp.sets[g]
		if bg == nil {
			d.failValidation("Draw missing @group(%d) bind group", g)
			return false
		}
		if bg.layout != wantLayout {
			d.failValidation("Draw @group(%d) bind group layout mismatch", g)
			return false
		}
	}
	if !d.validateDrawBindingsLocked(rp, p) {
		return false
	}
	if vertexCount > 0 && uint64(firstVertex)+uint64(vertexCount) > math.MaxUint32 {
		d.failValidation("Draw vertex range (%d+%d) exceeds uint32 limit", firstVertex, vertexCount)
		return false
	}
	if p.maxVertexEnd > 0 && vertexCount > 0 && uint64(firstVertex)+uint64(vertexCount) > uint64(p.maxVertexEnd) {
		d.failValidation("Draw vertex range (%d+%d) exceeds shader vertex index limit %d", firstVertex, vertexCount, p.maxVertexEnd)
		return false
	}
	if instanceCount > 0 && uint64(firstInstance)+uint64(instanceCount) > math.MaxUint32 {
		d.failValidation("Draw instance range (%d+%d) exceeds uint32 limit", firstInstance, instanceCount)
		return false
	}
	if !p.needsVertexBuffer {
		return true
	}
	if rp.curVBuf == nil {
		d.failValidation("Draw requires vertex buffer on slot 0")
		return false
	}
	if instanceCount > 0 && uint64(firstInstance)+uint64(instanceCount) > rp.curVBufSize/p.arrayStride {
		d.failValidation("Draw instance range (%d+%d) with stride %d exceeds bound vertex size %d",
			firstInstance, instanceCount, p.arrayStride, rp.curVBufSize)
		return false
	}
	return true
}

func (d *Device) validateDrawBindingsLocked(rp *renderPassRes, p *pipelineRes) bool {
	for _, target := range p.bindings {
		bg := rp.sets[target.group]
		e, ok := findVKBoundEntry(bg, target.binding)
		if !ok || e.kind != target.kind {
			d.failValidation("Draw missing @group(%d) @binding(%d)", target.group, target.binding)
			return false
		}
		if target.kind == bindingBuffer && target.minSize > 0 && e.size < target.minSize {
			d.failValidation("Draw @group(%d) @binding(%d) buffer size %d < required minimum %d",
				target.group, target.binding, e.size, target.minSize)
			return false
		}
		if target.kind == bindingTexture {
			if !d.validateLiveTextureViewLocked("Draw", e.view) {
				return false
			}
			if e.view.tex == rp.rtTex {
				d.failValidation("Draw @group(%d) @binding(%d) samples the active render target (feedback loop)", target.group, target.binding)
				return false
			}
		}
	}
	return true
}

func findVKBoundEntry(bg *bindGroupRes, binding uint32) (*boundEntry, bool) {
	for i := range bg.entries {
		if bg.entries[i].binding == binding {
			return &bg.entries[i], true
		}
	}
	return nil, false
}

func layoutsCompatibleUpTo(a, b *pipelineLayoutRes, maxSet int) bool {
	if a == nil || b == nil {
		return false
	}
	if a == b {
		return true
	}
	if maxSet >= len(a.groups) || maxSet >= len(b.groups) {
		return false
	}
	for g := range maxSet + 1 {
		if !bglEntriesEqual(a.groups[g].entries, b.groups[g].entries) {
			return false
		}
	}
	return true
}

func bglEntriesEqual(a, b []webgpu.BindGroupLayoutEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for _, ea := range a {
		idx := slices.IndexFunc(b, func(eb webgpu.BindGroupLayoutEntry) bool { return eb.Binding == ea.Binding })
		if idx < 0 || b[idx] != ea {
			return false
		}
	}
	return true
}

// Draw strictly separates validation, zero-count early exit, and side effects.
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
	if !d.validateDrawLocked(rp, vertexCount, instanceCount, firstVertex, firstInstance) {
		rp.enc.failed = true
		return
	}
	if vertexCount == 0 || instanceCount == 0 {
		return
	}
	if !d.emitDrawSideEffectsLocked(rp, vertexCount, instanceCount, firstVertex, firstInstance) {
		rp.enc.failed = true
	}
}

func (d *Device) emitDrawSideEffectsLocked(rp *renderPassRes, vertexCount, instanceCount, firstVertex, firstInstance uint32) bool {
	p := rp.curPipeline
	for _, target := range p.bindings {
		if target.kind != bindingTexture {
			continue
		}
		e, ok := findVKBoundEntry(rp.sets[target.group], target.binding)
		if ok && e.view != nil && e.view.tex != nil {
			if !d.ensureTexReadyForEncoderLocked(rp.enc, e.view.tex) {
				return false
			}
		}
	}

	if rp.appliedPipeline != p {
		d.devFn.cmdBindPipeline(rp.enc.vkCB, vkPipelineBindPointGraphics, p.vkPipe)
		rp.appliedPipeline = p
	}
	for g := range len(p.layout.groups) {
		bg := rp.sets[g]
		needBind := rp.dirtyMask&(1<<g) != 0 || rp.appliedSets[g] != bg || !layoutsCompatibleUpTo(rp.appliedLayout, p.layout, g)
		if !needBind {
			continue
		}
		if !d.cmdBindOneDescriptorSetLocked(rp.enc.vkCB, p.layout.vkLayout, uint32(g), bg.vkSet) {
			return false
		}
		rp.appliedSets[g] = bg
		// Per Vulkan spec §14.2.2, binding set g perturbs all higher sets.
		for j := g + 1; j < len(rp.appliedSets); j++ {
			rp.appliedSets[j] = nil
			rp.dirtyMask |= 1 << j
		}
		rp.appliedLayout = p.layout
		rp.dirtyMask &^= 1 << g
	}
	if p.needsVertexBuffer && (!rp.vbufBound || rp.appliedVBuf != rp.curVBuf || rp.appliedVBufOff != rp.curVBufOff) {
		if !d.cmdBindOneVertexBufferLocked(rp.enc.vkCB, rp.curVBuf.vkBuf, rp.curVBufOff) {
			return false
		}
		rp.appliedVBuf = rp.curVBuf
		rp.appliedVBufOff = rp.curVBufOff
		rp.vbufBound = true
	}
	if rp.hasPendingScissor {
		if !rp.hasAppliedScissor || rp.appliedScissor != rp.pendingScissor {
			if !d.cmdSetScissorLocked(rp.enc.vkCB, rp.pendingScissor) {
				return false
			}
			rp.appliedScissor = rp.pendingScissor
			rp.hasAppliedScissor = true
		}
		rp.hasPendingScissor = false
	}
	d.devFn.cmdDraw(rp.enc.vkCB, vertexCount, instanceCount, firstVertex, firstInstance)
	return true
}

// EndRenderPass ends the active render pass and releases its handle.
func (d *Device) EndRenderPass(pass webgpu.RenderPassEncoder) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeState.Load() == uint32(deviceClosed) {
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
		rp.enc.closeActivePassLocked(d, true)
	}
}

// Finish ends the command encoder and transfers its command buffer and retained
// resource references into a CommandBuffer handle.
func (d *Device) Finish(encoder webgpu.CommandEncoder) webgpu.CommandBuffer {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeState.Load() == uint32(deviceClosed) {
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
	if enc.ended {
		if !d.unusableLocked() {
			d.failValidation("Finish encoder %d already finished", encoder)
		}
		return 0
	}
	if enc.activePass != nil {
		enc.closeActivePassLocked(d, false)
		d.abortEncoderLocked(enc)
		if !d.unusableLocked() {
			d.failValidation("Finish encoder %d while render pass still open", encoder)
		}
		return 0
	}
	if enc.failed || d.unusableLocked() {
		d.abortEncoderLocked(enc)
		return 0
	}
	if res := d.devFn.endCommandBuffer(enc.vkCB); res != vkSuccess {
		d.abortEncoderLocked(enc)
		d.recordVKResult("vkEndCommandBuffer", res)
		return 0
	}
	enc.ended = true
	cmd := &cmdBufRes{
		vkCB:                  enc.vkCB,
		refs:                  slices.Clone(enc.refs),
		rtTouched:             slices.Clone(enc.rtTouched),
		swapchainNeedsPreInit: enc.swapchainNeedsPreInit,
		refsCount:             1,
	}
	enc.vkCB = 0
	clear(enc.refs)
	clear(enc.inlineRefs[:])
	enc.refs = nil
	enc.refsSet = nil
	clear(enc.rtTouched)
	enc.rtTouched = nil
	enc.swapchainNeedsPreInit = nil
	return webgpu.CommandBuffer(d.registerLocked(cmd))
}

func (d *Device) abortEncoderLocked(enc *encoderRes) {
	enc.ended = true
	if enc.vkCB != 0 {
		d.freeOrQuarantineCBLocked(enc.vkCB)
		enc.vkCB = 0
	}
	enc.releaseAllRefsLocked(d)
	enc.swapchainNeedsPreInit = nil
}

func (d *Device) cmdReferencesMappedBufferLocked(cmd *cmdBufRes) bool {
	if d.reading == nil {
		return false
	}
	for _, r := range cmd.refs {
		switch res := r.(type) {
		case *bufferRes:
			if res.mappedCount > 0 {
				return true
			}
		case *bindGroupRes:
			for i := range res.entries {
				if res.entries[i].buf != nil && res.entries[i].buf.mappedCount > 0 {
					return true
				}
			}
		}
	}
	return false
}

func (d *Device) validateSubmitCommandLocked(command webgpu.CommandBuffer) (*cmdBufRes, *submitWSITarget, bool) {
	cmd, ok := lookup[*cmdBufRes](d, uint64(command), "Submit")
	if !ok {
		return nil, nil, false
	}
	if cmd.submitted {
		d.failValidation("Submit command buffer %d more than once", command)
		return nil, nil, false
	}
	if d.cmdReferencesMappedBufferLocked(cmd) {
		d.failValidation("Submit command buffer %d references currently mapped buffer", command)
		return nil, nil, false
	}
	wsiTarget, ok := d.collectSubmitSwapchainTargetLocked(cmd)
	if !ok {
		return nil, nil, false
	}
	return cmd, wsiTarget, true
}

func markSubmittedBuffers(refs []refCountedRes, seq uint64) {
	for _, r := range refs {
		switch res := r.(type) {
		case *bufferRes:
			if seq > res.lastSubmitSeq {
				res.lastSubmitSeq = seq
			}
		case *bindGroupRes:
			for i := range res.entries {
				if b := res.entries[i].buf; b != nil && seq > b.lastSubmitSeq {
					b.lastSubmitSeq = seq
				}
			}
		}
	}
}

type submitWSITarget struct {
	surface      *surfaceRes
	bundle       *swapchainBundle
	tex          *imageRes
	imageIndex   uint32
	slotIndex    int
	waitDstStage uint32
}

func (d *Device) submitSealedLocked(tr sealedTransfer, hasTransfer bool, cmd *cmdBufRes, initTex []*imageRes, wsiTarget *submitWSITarget, presentCB uintptr) {
	var cbsBuf [3]uintptr
	cbs := cbsBuf[:0]
	if hasTransfer {
		cbs = append(cbs, tr.vkCB)
	}
	if cmd != nil {
		cbs = append(cbs, cmd.vkCB)
	}
	if presentCB != 0 {
		cbs = append(cbs, presentCB)
	}

	nextSeq := d.timeline.lastSubmitSeq.Load() + 1
	var res int32
	if wsiTarget != nil {
		acqSlot := &wsiTarget.bundle.acquireSlots[wsiTarget.slotIndex]
		renderDone := wsiTarget.bundle.renderFinished[wsiTarget.imageIndex]
		res = d.vkQueueSubmitTimelineWSILocked(cbs, d.timeline.timelineSem, nextSeq, acqSlot.sem, wsiTarget.waitDstStage, renderDone)
	} else {
		res = d.vkQueueSubmitTimelineLocked(cbs, d.timeline.timelineSem, nextSeq)
	}
	if res != vkSuccess {
		if wsiTarget != nil && wsiTarget.surface.state != surfaceLost {
			wsiTarget.surface.state = surfaceNeedRecreate
		}
		if hasTransfer {
			d.releaseSealedTransferLocked(tr)
		}
		if presentCB != 0 {
			d.freeOrQuarantineCBLocked(presentCB)
		}
		d.recordVKResult("vkQueueSubmit", res)
		// User cmdBufRes stays unsubmitted with its original vkCB and refs ownership.
		return
	}

	slot := inFlightSlot{seq: nextSeq, presentCB: presentCB}
	if hasTransfer {
		slot.transferCB = tr.vkCB
		slot.refs = append(slot.refs, tr.refs...)
		clear(tr.refs)
	}
	if cmd != nil {
		// Transfer single CB and reference ownership to the in-flight slot and
		// demote cmdBufRes into an ownerless submitted tombstone.
		slot.userCB = cmd.vkCB
		cmd.vkCB = 0
		slot.refs = append(slot.refs, cmd.refs...)
		clear(cmd.refs)
		cmd.refs = nil
		for _, tex := range cmd.rtTouched {
			if tex.execLayout == vkImageLayoutUndefined {
				initTex = append(initTex, tex)
			}
		}
		clear(cmd.rtTouched)
		cmd.rtTouched = nil
		cmd.swapchainNeedsPreInit = nil
		cmd.submitted = true
	}
	if wsiTarget != nil {
		acqSlot := &wsiTarget.bundle.acquireSlots[wsiTarget.slotIndex]
		acqSlot.waitSeq = nextSeq
		wsiTarget.bundle.lastDrawSeq = nextSeq
		if af := wsiTarget.surface.acquired; af != nil && af.tex == wsiTarget.tex {
			af.disposition = acquireSubmitted
			af.submitSeq = nextSeq
		}
	}

	markSubmittedBuffers(slot.refs, nextSeq)
	// Per D4584, image layouts transition in single-queue submission order once
	// vkQueueSubmit succeeds so later frames in flight never emit oldLayout=UNDEFINED.
	for _, tex := range initTex {
		if tex != nil && tex.execLayout == vkImageLayoutUndefined {
			tex.execLayout = tex.steadyLayout
		}
	}

	d.submitRing.inFlight.push(slot)
	if d.timeline.afterQueueSubmitHook != nil {
		d.timeline.afterQueueSubmitHook(nextSeq)
	}
	d.timeline.lastSubmitSeq.Store(nextSeq)
	// Wake the completer only; Wakeup() is signaled once CompletedSeq advances.
	d.broadcastWaiters()
}

// Submit waits outside d.mu if all in-flight slots are full, seals
// pendingTransfer, submits [transferCB, userCB, presentCB] signaling timelineSem = nextSeq
// (plus binary WSI semaphores when referencing an acquired swapchain texture),
// transfers CB/ref ownership into the ring on success, and leaves user
// cmdBufRes untouched on failure.
func (d *Device) Submit(command webgpu.CommandBuffer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reapCompletedLocked()
	if d.unusableLocked() {
		return
	}
	if command == 0 && !d.hasPendingTransferLocked() {
		return
	}
	var cmd *cmdBufRes
	var wsiTarget *submitWSITarget
	if command != 0 {
		var ok bool
		cmd, wsiTarget, ok = d.validateSubmitCommandLocked(command)
		if !ok {
			return
		}
	}
	for d.submitRing.inFlight.count >= d.submitRing.inFlight.cap {
		oldestSeq := d.submitRing.inFlight.oldestSeq()
		d.mu.Unlock()
		d.waitForSeq(oldestSeq)
		d.mu.Lock()
		d.reapCompletedLocked()
		if d.unusableLocked() {
			return
		}
		if command == 0 && !d.hasPendingTransferLocked() {
			return
		}
		if command != 0 {
			var ok bool
			cmd, wsiTarget, ok = d.validateSubmitCommandLocked(command)
			if !ok {
				return
			}
		}
	}

	var swapchainPreInit *imageRes
	var waitDstStage uint32
	if wsiTarget != nil {
		waitDstStage = wsiTarget.waitDstStage
		if cmd.swapchainNeedsPreInit == wsiTarget.tex {
			swapchainPreInit = wsiTarget.tex
		}
	}
	sealed, initTex, hasTransfer, ok := d.sealPendingTransferLocked(swapchainPreInit, waitDstStage)
	if !ok {
		if wsiTarget != nil && wsiTarget.surface.state != surfaceLost {
			wsiTarget.surface.state = surfaceNeedRecreate
		}
		return
	}
	var presentCB uintptr
	if wsiTarget != nil && wsiTarget.tex.steadyLayout != vkImageLayoutPresentSrcKHR {
		var pok bool
		presentCB, pok = d.recordSwapchainPresentTransitionLocked(cmd, wsiTarget)
		if !pok {
			if hasTransfer {
				d.releaseSealedTransferLocked(sealed)
			}
			if wsiTarget.surface.state != surfaceLost {
				wsiTarget.surface.state = surfaceNeedRecreate
			}
			return
		}
	}
	if !hasTransfer && cmd == nil {
		return
	}
	d.submitSealedLocked(sealed, hasTransfer, cmd, initTex, wsiTarget, presentCB)
}

func (d *Device) validateMapReadLocked(buffer webgpu.Buffer, offset, size uint64) (*bufferRes, uint64, error) {
	if d.closeState.Load() != uint32(deviceOpen) {
		return nil, 0, webgpu.WrapStage(webgpu.StageDevice, errors.New("vulkannative: MapRead on closed device"))
	}
	if d.isQuarantinedLocked() {
		if err := d.Fault(); err != nil {
			return nil, 0, err
		}
		return nil, 0, webgpu.WrapStage(webgpu.StageDevice, errors.New("vulkannative: MapRead blocked while submission is quarantined"))
	}
	if d.isFaulted() {
		return nil, 0, d.Fault()
	}
	buf, ok := lookup[*bufferRes](d, uint64(buffer), "MapRead")
	if !ok {
		return nil, 0, d.Fault()
	}
	if buf.usage&webgpu.BufferUsageMapRead == 0 {
		d.failValidation("MapRead buffer %d lacks BufferUsageMapRead", buffer)
		return nil, 0, d.Fault()
	}
	if buf.mappedCount > 0 {
		d.failValidation("MapRead buffer %d is already mapped", buffer)
		return nil, 0, d.Fault()
	}
	readLen, ok := d.validateBufferRangeLocked("MapRead", buf.size, offset, size, true)
	if !ok {
		return nil, 0, d.Fault()
	}
	return buf, readLen, nil
}

// MapRead waits outside d.mu until prior submissions referencing buffer retire,
// invalidates non-coherent ranges, and invokes done exactly once outside d.mu
// while holding a strong reference until done exits (including panic).
func (d *Device) MapRead(buffer webgpu.Buffer, offset, size uint64, done func([]byte, error)) {
	if done == nil {
		return
	}
	d.mu.Lock()
	failLocked := func(err error) {
		d.mu.Unlock()
		done(nil, err)
	}
	d.reapCompletedLocked()
	buf, readLen, err := d.validateMapReadLocked(buffer, offset, size)
	if err != nil {
		failLocked(err)
		return
	}
	for buf.lastSubmitSeq > d.CompletedSeq() {
		target := buf.lastSubmitSeq
		d.mu.Unlock()
		d.waitForSeq(target)
		d.mu.Lock()
		d.reapCompletedLocked()
		buf, readLen, err = d.validateMapReadLocked(buffer, offset, size)
		if err != nil {
			failLocked(err)
			return
		}
	}

	view := []byte{}
	if readLen > 0 {
		if buf.block == nil || uint64(len(buf.block.mapped)) < offset+readLen {
			d.failValidation("MapRead buffer %d is not host-mapped", buffer)
			failLocked(d.Fault())
			return
		}
		if !buf.block.coherent {
			res := d.memAlloc.invalidateRange(buf.block, offset, readLen)
			if res != vkSuccess {
				d.recordVKResult("vkInvalidateMappedMemoryRanges(MapRead)", res)
				failLocked(d.Fault())
				return
			}
		}
		view = buf.block.mapped[offset : offset+readLen]
	}

	buf.mappedCount++
	d.retainRefLocked(buf)
	node := &mappedReadNode{buf: buf, prev: d.reading}
	d.reading = node
	d.mu.Unlock()

	defer func() {
		d.mu.Lock()
		d.removeMappedReadNodeLocked(node)
		buf.mappedCount--
		d.releaseRefLocked(buf)
		if d.closeState.Load() == uint32(deviceClosingAwaitingReads) && d.reading == nil {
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

func (d *Device) cmdImageBarrierLocked(cb uintptr, img uint64, oldLayout, newLayout, srcStage, srcAccess, dstStage, dstAccess uint32) bool {
	defer d.scratch.reset()
	b, addr, err := allocStruct[vkImageMemoryBarrier](d.scratch)
	if err != nil {
		d.recordFault(err)
		return false
	}
	*b = vkImageMemoryBarrier{
		sType:               vkStructureTypeImageMemoryBarrier,
		srcAccessMask:       srcAccess,
		dstAccessMask:       dstAccess,
		oldLayout:           oldLayout,
		newLayout:           newLayout,
		srcQueueFamilyIndex: vkQueueFamilyIgnored,
		dstQueueFamilyIndex: vkQueueFamilyIgnored,
		image:               img,
		subresourceRange: vkImageSubresourceRange{
			aspectMask: vkImageAspectColorBit, levelCount: 1, layerCount: 1,
		},
	}
	d.devFn.cmdPipelineBarrier(cb, srcStage, dstStage, 0, 0, 0, 0, 0, 1, addr)
	return true
}

func (d *Device) cmdImageBarrierPairLocked(
	cb uintptr,
	img0 uint64, old0, new0, ss0, sa0, ds0, da0 uint32,
	img1 uint64, old1, new1, ss1, sa1, ds1, da1 uint32,
) bool {
	defer d.scratch.reset()
	bs, addr, err := allocSlice[vkImageMemoryBarrier](d.scratch, 2)
	if err != nil {
		d.recordFault(err)
		return false
	}
	sr := vkImageSubresourceRange{aspectMask: vkImageAspectColorBit, levelCount: 1, layerCount: 1}
	bs[0] = vkImageMemoryBarrier{
		sType: vkStructureTypeImageMemoryBarrier, srcAccessMask: sa0, dstAccessMask: da0,
		oldLayout: old0, newLayout: new0, srcQueueFamilyIndex: vkQueueFamilyIgnored, dstQueueFamilyIndex: vkQueueFamilyIgnored,
		image: img0, subresourceRange: sr,
	}
	bs[1] = vkImageMemoryBarrier{
		sType: vkStructureTypeImageMemoryBarrier, srcAccessMask: sa1, dstAccessMask: da1,
		oldLayout: old1, newLayout: new1, srcQueueFamilyIndex: vkQueueFamilyIgnored, dstQueueFamilyIndex: vkQueueFamilyIgnored,
		image: img1, subresourceRange: sr,
	}
	d.devFn.cmdPipelineBarrier(cb, ss0|ss1, ds0|ds1, 0, 0, 0, 0, 0, 2, addr)
	return true
}

func (d *Device) cmdBufferBarrierLocked(cb uintptr, buf uint64, srcStage, srcAccess, dstStage, dstAccess uint32) bool {
	defer d.scratch.reset()
	b, addr, err := allocStruct[vkBufferMemoryBarrier](d.scratch)
	if err != nil {
		d.recordFault(err)
		return false
	}
	*b = vkBufferMemoryBarrier{
		sType:               vkStructureTypeBufferMemoryBarrier,
		srcAccessMask:       srcAccess,
		dstAccessMask:       dstAccess,
		srcQueueFamilyIndex: vkQueueFamilyIgnored,
		dstQueueFamilyIndex: vkQueueFamilyIgnored,
		buffer:              buf,
		offset:              0,
		size:                vkWholeSize,
	}
	d.devFn.cmdPipelineBarrier(cb, srcStage, dstStage, 0, 0, 0, 1, addr, 0, 0)
	return true
}

func (d *Device) cmdCopyBufferToImageLocked(cb uintptr, srcBuf, dstImg uint64, bufRowLen uint32, orig webgpu.Origin3D, size webgpu.Extent3D) bool {
	defer d.scratch.reset()
	reg, addr, err := allocStruct[vkBufferImageCopy](d.scratch)
	if err != nil {
		d.recordFault(err)
		return false
	}
	*reg = vkBufferImageCopy{
		bufferOffset:      0,
		bufferRowLength:   bufRowLen,
		bufferImageHeight: 0,
		imageSubresource:  vkImageSubresourceLayers{aspectMask: vkImageAspectColorBit, layerCount: 1},
		imageOffset:       vkOffset3D{x: int32(orig.X), y: int32(orig.Y), z: 0},
		imageExtent:       vkExtent3D{width: size.Width, height: size.Height, depth: 1},
	}
	d.devFn.cmdCopyBufferToImage(cb, srcBuf, dstImg, vkImageLayoutTransferDstOptimal, 1, addr)
	return true
}

func (d *Device) cmdCopyImageToBufferLocked(cb uintptr, srcImg, dstBuf, bufOffset uint64, bufRowLen uint32, orig webgpu.Origin3D, size webgpu.Extent3D) bool {
	defer d.scratch.reset()
	reg, addr, err := allocStruct[vkBufferImageCopy](d.scratch)
	if err != nil {
		d.recordFault(err)
		return false
	}
	*reg = vkBufferImageCopy{
		bufferOffset:      bufOffset,
		bufferRowLength:   bufRowLen,
		bufferImageHeight: 0,
		imageSubresource:  vkImageSubresourceLayers{aspectMask: vkImageAspectColorBit, layerCount: 1},
		imageOffset:       vkOffset3D{x: int32(orig.X), y: int32(orig.Y), z: 0},
		imageExtent:       vkExtent3D{width: size.Width, height: size.Height, depth: 1},
	}
	d.devFn.cmdCopyImageToBuffer(cb, srcImg, vkImageLayoutTransferSrcOptimal, dstBuf, 1, addr)
	return true
}

func (d *Device) cmdCopyImageLocked(cb uintptr, srcImg uint64, srcLayout uint32, dstImg uint64, dstLayout uint32, srcOrig, dstOrig webgpu.Origin3D, size webgpu.Extent3D) bool {
	defer d.scratch.reset()
	reg, addr, err := allocStruct[vkImageCopy](d.scratch)
	if err != nil {
		d.recordFault(err)
		return false
	}
	sr := vkImageSubresourceLayers{aspectMask: vkImageAspectColorBit, layerCount: 1}
	*reg = vkImageCopy{
		srcSubresource: sr,
		srcOffset:      vkOffset3D{x: int32(srcOrig.X), y: int32(srcOrig.Y), z: 0},
		dstSubresource: sr,
		dstOffset:      vkOffset3D{x: int32(dstOrig.X), y: int32(dstOrig.Y), z: 0},
		extent:         vkExtent3D{width: size.Width, height: size.Height, depth: 1},
	}
	d.devFn.cmdCopyImage(cb, srcImg, srcLayout, dstImg, dstLayout, 1, addr)
	return true
}

func (d *Device) cmdBeginRenderPassLocked(cb uintptr, rp, fb uint64, width, height uint32, clearColor webgpu.Color) bool {
	defer d.scratch.reset()
	cv, cvAddr, err := allocStruct[vkClearValue](d.scratch)
	if err != nil {
		d.recordFault(err)
		return false
	}
	*cv = vkClearValue{color: [4]float32{
		float32(clearColor.Red),
		float32(clearColor.Green),
		float32(clearColor.Blue),
		float32(clearColor.Alpha),
	}}
	bi, biAddr, err := allocStruct[vkRenderPassBeginInfo](d.scratch)
	if err != nil {
		d.recordFault(err)
		return false
	}
	*bi = vkRenderPassBeginInfo{
		sType:       vkStructureTypeRenderPassBeginInfo,
		renderPass:  rp,
		framebuffer: fb,
		renderArea:  vkRect2D{extent: vkExtent2D{width: width, height: height}},
		clearCount:  1,
		pClearVals:  cvAddr,
	}
	d.devFn.cmdBeginRenderPass(cb, biAddr, vkSubpassContentsInline)
	return true
}

func (d *Device) cmdSetViewportLocked(cb uintptr, width, height uint32) bool {
	defer d.scratch.reset()
	vp, addr, err := allocStruct[vkViewport](d.scratch)
	if err != nil {
		d.recordFault(err)
		return false
	}
	*vp = vkViewport{
		x: 0, y: float32(height), width: float32(width), height: -float32(height), minDepth: 0, maxDepth: 1,
	}
	d.devFn.cmdSetViewport(cb, 0, 1, addr)
	return true
}

func (d *Device) cmdSetScissorLocked(cb uintptr, rect vkRect2D) bool {
	defer d.scratch.reset()
	sc, addr, err := allocStruct[vkRect2D](d.scratch)
	if err != nil {
		d.recordFault(err)
		return false
	}
	*sc = rect
	d.devFn.cmdSetScissor(cb, 0, 1, addr)
	return true
}

func (d *Device) cmdBindOneDescriptorSetLocked(cb uintptr, layout uint64, setIdx uint32, vkSet uint64) bool {
	defer d.scratch.reset()
	setPtr, addr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		d.recordFault(err)
		return false
	}
	*setPtr = vkSet
	d.devFn.cmdBindDescriptorSets(cb, vkPipelineBindPointGraphics, layout, setIdx, 1, addr, 0, 0)
	return true
}

func (d *Device) cmdBindOneVertexBufferLocked(cb uintptr, buf, offset uint64) bool {
	defer d.scratch.reset()
	bufPtr, bufAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		d.recordFault(err)
		return false
	}
	*bufPtr = buf
	offPtr, offAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		d.recordFault(err)
		return false
	}
	*offPtr = offset
	d.devFn.cmdBindVertexBuffers(cb, 0, 1, bufAddr, offAddr)
	return true
}

func (d *Device) vkQueueSubmitTimelineLocked(cbs []uintptr, timelineSem, signalVal uint64) int32 {
	defer d.scratch.reset()
	cCBs, cbsAddr, err := allocSlice[uintptr](d.scratch, len(cbs))
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	copy(cCBs, cbs)
	semPtr, semAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*semPtr = timelineSem
	valPtr, valAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*valPtr = signalVal
	tlInfo, tlInfoAddr, err := allocStruct[vkTimelineSemaphoreSubmitInfo](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*tlInfo = vkTimelineSemaphoreSubmitInfo{
		sType:                     vkStructureTypeTimelineSemaphoreSubmitInfo,
		signalSemaphoreValueCount: 1,
		pSignalSemaphoreValues:    valAddr,
	}
	si, siAddr, err := allocStruct[vkSubmitInfo](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*si = vkSubmitInfo{
		sType:                vkStructureTypeSubmitInfo,
		pNext:                tlInfoAddr,
		commandBufferCount:   uint32(len(cbs)),
		pCommandBuffers:      cbsAddr,
		signalSemaphoreCount: 1,
		pSignalSemaphores:    semAddr,
	}
	return d.devFn.queueSubmit(d.queue, 1, siAddr, 0)
}

func (d *Device) vkQueueSubmitLocked(cbs []uintptr, fence uint64) int32 {
	defer d.scratch.reset()
	cCBs, cbsAddr, err := allocSlice[uintptr](d.scratch, len(cbs))
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	copy(cCBs, cbs)
	si, siAddr, err := allocStruct[vkSubmitInfo](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*si = vkSubmitInfo{
		sType:              vkStructureTypeSubmitInfo,
		commandBufferCount: uint32(len(cbs)),
		pCommandBuffers:    cbsAddr,
	}
	return d.devFn.queueSubmit(d.queue, 1, siAddr, fence)
}

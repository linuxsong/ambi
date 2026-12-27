//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"errors"
	"fmt"
	"math"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

type cmdKind uint8

const (
	cmdRenderPass cmdKind = iota + 1
	cmdCopyTexToBuf
)

type passOpKind uint8

const (
	passOpSetPipeline passOpKind = iota + 1
	passOpSetBindGroup
	passOpSetVertexBuffer
	passOpSetScissor
	passOpDraw
)

type passOp struct {
	kind          passOpKind
	pipe          *renderPipelineRes
	groupIndex    uint32
	group         *bindGroupRes
	vbSlot        uint32
	vb            *bufferRes
	vbOffset      uint64
	vbSize        uint64
	scissor       d3d11Rect
	vertexCount   uint32
	instanceCount uint32
	firstVertex   uint32
	firstInstance uint32
}

type copyTexToBufCmd struct {
	srcTex   *textureRes
	dstBuf   *bufferRes
	origin   webgpu.Origin3D
	extent   webgpu.Extent3D
	layout   webgpu.TextureDataLayout
	rowBytes uint32
}

type recordedCmd struct {
	kind cmdKind
	pass *renderPassRes
	copy copyTexToBufCmd
}

type encoderRes struct {
	cmds         []recordedCmd
	activePass   *renderPassRes
	failed       bool
	hasCopyToBuf bool
	refs         uint32
}

type renderPassRes struct {
	enc       *encoderRes
	rtvView   *textureViewRes
	loadClear bool
	clearRGBA [4]float32
	ops       []passOp

	// Logical state tracked strictly during recording for upfront validation.
	curPipe   *renderPipelineRes
	curGroups [2]*bindGroupRes
	curVB     *bufferRes
	curVBOff  uint64
	curVBSize uint64
}

type cmdBufRes struct {
	cmds []recordedCmd
	refs uint32
}

func (d *Device) CreateCommandEncoder() webgpu.CommandEncoder {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("CreateCommandEncoder") {
		return 0
	}
	var enc *encoderRes
	if n := len(d.encoderPool); n > 0 {
		enc = d.encoderPool[n-1]
		d.encoderPool = d.encoderPool[:n-1]
	} else {
		enc = &encoderRes{}
	}
	enc.cmds = enc.cmds[:0]
	enc.activePass = nil
	enc.failed = false
	enc.hasCopyToBuf = false
	enc.refs = 1
	return webgpu.CommandEncoder(d.insertHandleLocked(enc))
}

func (d *Device) BeginRenderPass(handle webgpu.CommandEncoder, desc webgpu.RenderPassDescriptor) webgpu.RenderPassEncoder {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("BeginRenderPass") {
		return 0
	}
	enc, ok := d.lookupEncoderLocked(handle)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: BeginRenderPass invalid encoder %d", handle))
		return 0
	}
	if enc.activePass != nil {
		d.failEncoderLocked(enc, errors.New("d3d11native: nested BeginRenderPass"))
		return 0
	}
	view, ok := d.lookupTextureViewLocked(desc.ColorAttachment.View)
	if !ok || view.rtv == 0 {
		d.failEncoderLocked(enc, fmt.Errorf("d3d11native: BeginRenderPass invalid RTV view %d", desc.ColorAttachment.View))
		return 0
	}
	if desc.ColorAttachment.LoadOperation != webgpu.LoadOperationClear || desc.ColorAttachment.StoreOperation != webgpu.StoreOperationStore {
		d.failEncoderLocked(enc, errors.New("d3d11native: unsupported render pass load/store op"))
		return 0
	}
	var pass *renderPassRes
	if n := len(d.passPool); n > 0 {
		pass = d.passPool[n-1]
		d.passPool = d.passPool[:n-1]
	} else {
		pass = &renderPassRes{}
	}
	view.addRef()
	pass.enc = enc
	pass.rtvView = view
	pass.loadClear = desc.ColorAttachment.LoadOperation == webgpu.LoadOperationClear
	c := desc.ColorAttachment.ClearValue
	pass.clearRGBA = [4]float32{float32(c.Red), float32(c.Green), float32(c.Blue), float32(c.Alpha)}
	pass.ops = pass.ops[:0]
	pass.curPipe = nil
	pass.curGroups = [2]*bindGroupRes{}
	pass.curVB = nil
	pass.curVBOff = 0
	pass.curVBSize = 0
	enc.activePass = pass
	return webgpu.RenderPassEncoder(d.insertHandleLocked(pass))
}

func (d *Device) failEncoderLocked(enc *encoderRes, err error) {
	enc.failed = true
	d.recordFault(err)
}

func (d *Device) SetPipeline(handle webgpu.RenderPassEncoder, pipeHandle webgpu.RenderPipeline) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("SetPipeline") {
		return
	}
	pass, ok := d.lookupPassLocked(handle)
	if !ok || pass.enc == nil {
		d.recordFault(fmt.Errorf("d3d11native: SetPipeline invalid pass %d", handle))
		return
	}
	pipe, ok := d.lookupPipelineLocked(pipeHandle)
	if !ok {
		d.failEncoderLocked(pass.enc, fmt.Errorf("d3d11native: SetPipeline invalid pipeline %d", pipeHandle))
		return
	}
	if pipe.format != pass.rtvView.tex.format {
		d.failEncoderLocked(pass.enc, fmt.Errorf("d3d11native: pipeline format %d != pass RTV format %d", pipe.format, pass.rtvView.tex.format))
		return
	}
	pipe.addRef()
	pass.curPipe = pipe
	pass.ops = append(pass.ops, passOp{kind: passOpSetPipeline, pipe: pipe})
}

func (d *Device) SetBindGroup(handle webgpu.RenderPassEncoder, index uint32, groupHandle webgpu.BindGroup) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("SetBindGroup") {
		return
	}
	pass, ok := d.lookupPassLocked(handle)
	if !ok || pass.enc == nil {
		d.recordFault(fmt.Errorf("d3d11native: SetBindGroup invalid pass %d", handle))
		return
	}
	if index >= 2 {
		d.failEncoderLocked(pass.enc, fmt.Errorf("d3d11native: SetBindGroup index %d >= 2", index))
		return
	}
	bg, ok := d.lookupBindGroupLocked(groupHandle)
	if !ok {
		d.failEncoderLocked(pass.enc, fmt.Errorf("d3d11native: SetBindGroup invalid group %d", groupHandle))
		return
	}
	bg.addRef()
	pass.curGroups[index] = bg
	pass.ops = append(pass.ops, passOp{kind: passOpSetBindGroup, groupIndex: index, group: bg})
}

func (d *Device) SetVertexBuffer(handle webgpu.RenderPassEncoder, slot uint32, bufHandle webgpu.Buffer, offset, size uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("SetVertexBuffer") {
		return
	}
	pass, ok := d.lookupPassLocked(handle)
	if !ok || pass.enc == nil {
		d.recordFault(fmt.Errorf("d3d11native: SetVertexBuffer invalid pass %d", handle))
		return
	}
	if slot != 0 {
		d.failEncoderLocked(pass.enc, fmt.Errorf("d3d11native: SetVertexBuffer slot %d != 0", slot))
		return
	}
	buf, ok := d.lookupBufferLocked(bufHandle)
	if !ok || buf.role != roleDefault || buf.usage&webgpu.BufferUsageVertex == 0 {
		d.failEncoderLocked(pass.enc, fmt.Errorf("d3d11native: SetVertexBuffer invalid vertex buffer %d", bufHandle))
		return
	}
	if offset%4 != 0 || offset > buf.size || offset > math.MaxUint32 {
		d.failEncoderLocked(pass.enc, fmt.Errorf("d3d11native: SetVertexBuffer invalid offset %d", offset))
		return
	}
	resolved := size
	if resolved == webgpu.WholeSize {
		resolved = buf.size - offset
	} else if resolved > buf.size-offset {
		d.failEncoderLocked(pass.enc, fmt.Errorf("d3d11native: SetVertexBuffer range [%d+%d] exceeds %d", offset, resolved, buf.size))
		return
	}
	buf.addRef()
	pass.curVB = buf
	pass.curVBOff = offset
	pass.curVBSize = resolved
	pass.ops = append(pass.ops, passOp{kind: passOpSetVertexBuffer, vbSlot: slot, vb: buf, vbOffset: offset, vbSize: resolved})
}

func (d *Device) SetScissorRect(handle webgpu.RenderPassEncoder, x, y, width, height uint32) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("SetScissorRect") {
		return
	}
	pass, ok := d.lookupPassLocked(handle)
	if !ok || pass.enc == nil {
		d.recordFault(fmt.Errorf("d3d11native: SetScissorRect invalid pass %d", handle))
		return
	}
	tw := pass.rtvView.tex.width
	th := pass.rtvView.tex.height
	if uint64(x) > uint64(tw) || uint64(width) > uint64(tw)-uint64(x) ||
		uint64(y) > uint64(th) || uint64(height) > uint64(th)-uint64(y) {
		d.failEncoderLocked(pass.enc, fmt.Errorf("d3d11native: SetScissorRect (%d,%d,%d,%d) exceeds %dx%d", x, y, width, height, tw, th))
		return
	}
	rect := d3d11Rect{
		Left: int32(x), Top: int32(y),
		Right: int32(x + width), Bottom: int32(y + height),
	}
	pass.ops = append(pass.ops, passOp{kind: passOpSetScissor, scissor: rect})
}

func (d *Device) Draw(handle webgpu.RenderPassEncoder, vertexCount, instanceCount, firstVertex, firstInstance uint32) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("Draw") {
		return
	}
	pass, ok := d.lookupPassLocked(handle)
	if !ok || pass.enc == nil {
		d.recordFault(fmt.Errorf("d3d11native: Draw invalid pass %d", handle))
		return
	}
	// Validate all metadata and contracts BEFORE zero-count early return.
	if err := validateDrawState(pass, vertexCount, instanceCount, firstVertex, firstInstance); err != nil {
		d.failEncoderLocked(pass.enc, err)
		return
	}
	if vertexCount == 0 || instanceCount == 0 {
		return
	}
	pass.ops = append(pass.ops, passOp{
		kind:          passOpDraw,
		vertexCount:   vertexCount,
		instanceCount: instanceCount,
		firstVertex:   firstVertex,
		firstInstance: firstInstance,
	})
}

func validateDrawState(pass *renderPassRes, vertexCount, instanceCount, firstVertex, firstInstance uint32) error {
	pipe := pass.curPipe
	if pipe == nil {
		return errors.New("d3d11native: Draw without active pipeline")
	}
	if pipe.format != pass.rtvView.tex.format {
		return fmt.Errorf("d3d11native: Draw pipeline format %d != RTV format %d", pipe.format, pass.rtvView.tex.format)
	}
	if firstVertex != 0 || uint64(firstVertex)+uint64(vertexCount) > uint64(pipe.expect.maxVertexEnd) {
		return fmt.Errorf("d3d11native: Draw invalid vertex range [%d+%d]", firstVertex, vertexCount)
	}
	if pipe.expect.usesInstanceIndex && firstInstance != 0 {
		return errors.New("d3d11native: Draw non-zero firstInstance with SV_InstanceID shader")
	}
	if err := validateDrawBindGroups(pass, pipe); err != nil {
		return err
	}
	if pass.curVB == nil {
		return errors.New("d3d11native: Draw without vertex buffer")
	}
	stride := pipe.expect.stride
	if pass.curVBOff%4 != 0 || stride == 0 {
		return errors.New("d3d11native: Draw invalid vertex buffer alignment/stride")
	}
	maxInstances := pass.curVBSize / stride
	if uint64(firstInstance)+uint64(instanceCount) > maxInstances {
		return fmt.Errorf("d3d11native: Draw instances [%d+%d] exceed VB capacity %d", firstInstance, instanceCount, maxInstances)
	}
	return nil
}

func validateDrawBindGroups(pass *renderPassRes, pipe *renderPipelineRes) error {
	rtvTex := pass.rtvView.tex
	for g := range pipe.layout.count {
		bg := pass.curGroups[g]
		if bg == nil {
			return fmt.Errorf("d3d11native: Draw missing bind group %d", g)
		}
		if bg.layout != pipe.layout.groups[g] {
			return fmt.Errorf("d3d11native: Draw bind group %d layout mismatch", g)
		}
		for i := range bg.entryCount {
			e := &bg.entries[i]
			if e.view != nil && e.view.tex == rtvTex {
				return errors.New("d3d11native: Draw RTV==SRV texture hazard")
			}
			if e.buf != nil && e.buf.role == roleUniformDynamic && e.resolvedSize < pipe.expect.minCBBytes {
				return fmt.Errorf("d3d11native: Draw CB size %d < min %d", e.resolvedSize, pipe.expect.minCBBytes)
			}
		}
	}
	return nil
}

func (d *Device) EndRenderPass(handle webgpu.RenderPassEncoder) {
	d.mu.Lock()
	defer d.mu.Unlock()
	pass, ok := d.lookupPassLocked(handle)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: EndRenderPass invalid pass %d", handle))
		return
	}
	delete(d.handles, uint64(handle))
	enc := pass.enc
	pass.enc = nil
	if enc == nil {
		d.releasePassContentsLocked(pass)
		d.passPool = append(d.passPool, pass)
		return
	}
	enc.activePass = nil
	enc.cmds = append(enc.cmds, recordedCmd{kind: cmdRenderPass, pass: pass})
}

func (d *Device) CopyTextureToTexture(encHandle webgpu.CommandEncoder, _, _ webgpu.TextureCopy, _ webgpu.Extent3D) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("CopyTextureToTexture") {
		return
	}
	enc, ok := d.lookupEncoderLocked(encHandle)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: CopyTextureToTexture invalid encoder %d", encHandle))
		return
	}
	// Deferred to Stage 1B; fail explicitly rather than silently no-op.
	d.failEncoderLocked(enc, errors.New("d3d11native: CopyTextureToTexture is not implemented in Stage 1A"))
}

func (d *Device) CopyTextureToBuffer(encHandle webgpu.CommandEncoder, src webgpu.TextureCopy, dst webgpu.BufferCopy, size webgpu.Extent3D) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("CopyTextureToBuffer") {
		return
	}
	enc, ok := d.lookupEncoderLocked(encHandle)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: CopyTextureToBuffer invalid encoder %d", encHandle))
		return
	}
	if enc.activePass != nil {
		d.failEncoderLocked(enc, errors.New("d3d11native: CopyTextureToBuffer inside render pass"))
		return
	}
	srcTex, ok := d.lookupTextureLocked(src.Texture)
	if !ok || srcTex.usage&webgpu.TextureUsageCopySource == 0 {
		d.failEncoderLocked(enc, errors.New("d3d11native: CopyTextureToBuffer invalid source texture"))
		return
	}
	dstBuf, ok := d.lookupBufferLocked(dst.Buffer)
	if !ok || dstBuf.role != roleReadbackTicket || dstBuf.usage&webgpu.BufferUsageCopyDestination == 0 {
		d.failEncoderLocked(enc, errors.New("d3d11native: CopyTextureToBuffer invalid destination buffer"))
		return
	}
	if enc.hasCopyToBuf {
		d.failEncoderLocked(enc, errors.New("d3d11native: Stage 1A does not support multiple CopyTextureToBuffer per encoder"))
		return
	}
	rowBytes, err := validateCopyTexToBuf(srcTex, src.Origin, dstBuf, dst.Layout, size)
	if err != nil {
		d.failEncoderLocked(enc, err)
		return
	}
	enc.hasCopyToBuf = true
	srcTex.addRef()
	dstBuf.addRef()
	enc.cmds = append(enc.cmds, recordedCmd{
		kind: cmdCopyTexToBuf,
		copy: copyTexToBufCmd{
			srcTex: srcTex, dstBuf: dstBuf, origin: src.Origin, extent: size, layout: dst.Layout, rowBytes: rowBytes,
		},
	})
}

func validateCopyTexToBuf(src *textureRes, origin webgpu.Origin3D, dst *bufferRes, layout webgpu.TextureDataLayout, size webgpu.Extent3D) (uint32, error) {
	_, bpp, ok := dxgiFormatFor(src.format)
	if !ok {
		return 0, fmt.Errorf("d3d11native: CopyTextureToBuffer unsupported format %d", src.format)
	}
	if size.Width == 0 || size.Height == 0 || size.DepthOrArrayLayers != 1 || origin.Z != 0 {
		return 0, fmt.Errorf("d3d11native: CopyTextureToBuffer invalid extent/origin %+v %+v", origin, size)
	}
	if origin.X > src.width || size.Width > src.width-origin.X ||
		origin.Y > src.height || size.Height > src.height-origin.Y {
		return 0, errors.New("d3d11native: CopyTextureToBuffer region out of bounds")
	}
	if layout.BytesPerRow == 0 || layout.BytesPerRow%readbackRowAlign != 0 {
		return 0, fmt.Errorf("d3d11native: CopyTextureToBuffer BytesPerRow=%d must be non-zero multiple of 256", layout.BytesPerRow)
	}
	rowBytes64 := uint64(size.Width) * uint64(bpp)
	if uint64(layout.BytesPerRow) < rowBytes64 {
		return 0, fmt.Errorf("d3d11native: CopyTextureToBuffer BytesPerRow=%d < rowBytes=%d", layout.BytesPerRow, rowBytes64)
	}
	if layout.RowsPerImage != 0 && layout.RowsPerImage < size.Height {
		return 0, fmt.Errorf("d3d11native: CopyTextureToBuffer RowsPerImage=%d < Height=%d", layout.RowsPerImage, size.Height)
	}
	if layout.Offset > dst.size {
		return 0, errors.New("d3d11native: CopyTextureToBuffer offset exceeds destination buffer")
	}
	avail := dst.size - layout.Offset
	prevRows := uint64(size.Height - 1)
	bpr := uint64(layout.BytesPerRow)
	if prevRows > 0 && bpr > math.MaxUint64/prevRows {
		return 0, errors.New("d3d11native: CopyTextureToBuffer stride overflow")
	}
	need := prevRows*bpr + rowBytes64
	if need > avail {
		return 0, fmt.Errorf("d3d11native: CopyTextureToBuffer destination too small (%d < %d)", avail, need)
	}
	return uint32(rowBytes64), nil
}

func (d *Device) Finish(handle webgpu.CommandEncoder) webgpu.CommandBuffer {
	d.mu.Lock()
	defer d.mu.Unlock()
	enc, ok := d.lookupEncoderLocked(handle)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: Finish invalid encoder %d", handle))
		return 0
	}
	delete(d.handles, uint64(handle))
	if enc.activePass != nil {
		d.failEncoderLocked(enc, errors.New("d3d11native: Finish called with open render pass"))
	}
	if enc.failed || !d.canOperateLocked("Finish") {
		d.releaseEncoderContentsLocked(enc)
		d.encoderPool = append(d.encoderPool, enc)
		return 0
	}
	var cb *cmdBufRes
	if n := len(d.cmdBufPool); n > 0 {
		cb = d.cmdBufPool[n-1]
		d.cmdBufPool = d.cmdBufPool[:n-1]
	} else {
		cb = &cmdBufRes{}
	}
	cb.cmds = append(cb.cmds[:0], enc.cmds...)
	cb.refs = 1
	enc.cmds = enc.cmds[:0]
	enc.activePass = nil
	d.encoderPool = append(d.encoderPool, enc)
	return webgpu.CommandBuffer(d.insertHandleLocked(cb))
}

func (d *Device) ReleaseCommandEncoder(h webgpu.CommandEncoder) { d.releaseHandle(uint64(h)) }
func (d *Device) ReleaseCommandBuffer(h webgpu.CommandBuffer)   { d.releaseHandle(uint64(h)) }

func (d *Device) Submit(handle webgpu.CommandBuffer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("Submit") {
		return
	}
	// Submit(0) flushes pending immediate writes without clearing immediatePending.
	if handle == 0 {
		ctxFlush(d.d3dCtx)
		return
	}
	cb, ok := d.lookupCmdBufLocked(handle)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: Submit invalid command buffer %d", handle))
		return
	}
	delete(d.handles, uint64(handle))
	defer d.releaseRefLocked(cb)

	if err := checkCmdBufNoMappedBuffers(cb); err != nil {
		d.recordFault(err)
		return
	}
	for i := range cb.cmds {
		cmd := &cb.cmds[i]
		switch cmd.kind {
		case cmdRenderPass:
			d.replayRenderPassLocked(cmd.pass)
		case cmdCopyTexToBuf:
			if err := d.replayCopyTexToBufLocked(&cmd.copy); err != nil {
				if i > 0 {
					d.immediatePending = true
				}
				return
			}
		}
	}
	if len(cb.cmds) > 0 {
		d.immediatePending = true
	}
	_ = d.signalAndWaitFenceLocked()
}

func checkCmdBufNoMappedBuffers(cb *cmdBufRes) error {
	for i := range cb.cmds {
		cmd := &cb.cmds[i]
		if cmd.kind == cmdCopyTexToBuf && cmd.copy.dstBuf != nil && cmd.copy.dstBuf.mappedCount > 0 {
			return errors.New("d3d11native: Submit references mapped readback buffer")
		}
		if cmd.kind == cmdRenderPass && cmd.pass != nil {
			if err := checkPassNoMappedBuffers(cmd.pass); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkPassNoMappedBuffers(pass *renderPassRes) error {
	for _, op := range pass.ops {
		if op.vb != nil && op.vb.mappedCount > 0 {
			return errors.New("d3d11native: Submit references mapped vertex buffer")
		}
		if op.group == nil {
			continue
		}
		if groupHasMappedBuffer(op.group) {
			return errors.New("d3d11native: Submit references mapped bound buffer")
		}
	}
	return nil
}

func groupHasMappedBuffer(group *bindGroupRes) bool {
	for j := range group.entryCount {
		if b := group.entries[j].buf; b != nil && b.mappedCount > 0 {
			return true
		}
	}
	return false
}

type passReplayState struct {
	pipe     *renderPipelineRes
	blend    uintptr
	scissor  d3d11Rect
	vsCB0    uintptr
	psSRV0   uintptr
	psSRV1   uintptr
	psSamp1  uintptr
	vb       uintptr
	vbStride uint32
	vbOffset uint32
}

func (d *Device) replayRenderPassLocked(pass *renderPassRes) {
	tex := pass.rtvView.tex
	rtv := pass.rtvView.rtv
	ctxOMSetRenderTargets(d.d3dCtx, 1, &rtv, 0)
	// Always unbind RTV and both SRV slots on every exit path.
	defer func() {
		ctxOMSetRenderTargets(d.d3dCtx, 0, nil, 0)
		ctxPSSetShaderResources(d.d3dCtx, 0, 2, &nullTwoSRVs[0])
	}()

	if pass.loadClear {
		ctxClearRenderTargetView(d.d3dCtx, rtv, &pass.clearRGBA)
	}
	vp := d3d11Viewport{Width: float32(tex.width), Height: float32(tex.height), MinDepth: 0, MaxDepth: 1}
	fullScissor := d3d11Rect{Right: int32(tex.width), Bottom: int32(tex.height)}
	ctxIASetPrimitiveTopology(d.d3dCtx, d3d11TopoTriangleList)
	ctxRSSetState(d.d3dCtx, d.rasterizerState)
	ctxOMSetDepthStencilState(d.d3dCtx, d.depthStencilState, 0)
	ctxRSSetViewports(d.d3dCtx, 1, &vp)
	ctxRSSetScissorRects(d.d3dCtx, 1, &fullScissor)

	state := passReplayState{scissor: fullScissor}
	var desiredPipe *renderPipelineRes
	var desiredGroups [2]*bindGroupRes
	var desiredVB *bufferRes
	var desiredVBOff uint32
	desiredScissor := fullScissor

	for i := range pass.ops {
		op := &pass.ops[i]
		switch op.kind {
		case passOpSetPipeline:
			desiredPipe = op.pipe
		case passOpSetBindGroup:
			desiredGroups[op.groupIndex] = op.group
		case passOpSetVertexBuffer:
			desiredVB = op.vb
			desiredVBOff = uint32(op.vbOffset)
		case passOpSetScissor:
			desiredScissor = op.scissor
		case passOpDraw:
			d.flushDrawState(&state, desiredPipe, desiredGroups, desiredVB, desiredVBOff, desiredScissor)
			ctxDrawInstanced(d.d3dCtx, op.vertexCount, op.instanceCount, op.firstVertex, op.firstInstance)
		}
	}
}

func (d *Device) flushDrawState(state *passReplayState, pipe *renderPipelineRes, groups [2]*bindGroupRes, vb *bufferRes, vbOff uint32, scissor d3d11Rect) {
	if state.pipe != pipe {
		ctxVSSetShader(d.d3dCtx, pipe.vs)
		ctxPSSetShader(d.d3dCtx, pipe.ps)
		ctxIASetInputLayout(d.d3dCtx, pipe.inputLayout)
		if state.blend != pipe.blendState {
			ctxOMSetBlendState(d.d3dCtx, pipe.blendState, &zeroBlendFactor, 0xFFFFFFFF)
			state.blend = pipe.blendState
		}
		state.pipe = pipe
	}
	if state.scissor != scissor {
		ctxRSSetScissorRects(d.d3dCtx, 1, &scissor)
		state.scissor = scissor
	}
	var cb0, srv0, srv1, samp1 uintptr
	for g, bg := range groups {
		if uint32(g) >= pipe.layout.count || bg == nil {
			break
		}
		for i := range bg.entryCount {
			e := &bg.entries[i]
			switch {
			case g == 0 && e.binding == 0 && e.buf != nil:
				cb0 = e.buf.d3dBuf
			case g == 0 && e.binding == 1 && e.view != nil:
				srv1 = e.view.srv
			case g == 1 && e.binding == 0 && e.view != nil:
				srv0 = e.view.srv
			case g == 1 && e.binding == 1 && e.sampler != nil:
				samp1 = e.sampler.d3dSampler
			}
		}
	}
	if state.vsCB0 != cb0 {
		ctxVSSetConstantBuffers(d.d3dCtx, 0, 1, &cb0)
		state.vsCB0 = cb0
	}
	if state.psSRV0 != srv0 || state.psSRV1 != srv1 {
		srvs := [2]uintptr{srv0, srv1}
		ctxPSSetShaderResources(d.d3dCtx, 0, 2, &srvs[0])
		state.psSRV0, state.psSRV1 = srv0, srv1
	}
	if state.psSamp1 != samp1 {
		ctxPSSetSamplers(d.d3dCtx, 1, 1, &samp1)
		state.psSamp1 = samp1
	}
	// Full vertex-buffer dirty key tuple: (buf, stride, uint32(offset)).
	stride := uint32(pipe.expect.stride)
	vbHandle := vb.d3dBuf
	if state.vb != vbHandle || state.vbStride != stride || state.vbOffset != vbOff {
		ctxIASetVertexBuffers(d.d3dCtx, 0, 1, &vbHandle, &stride, &vbOff)
		state.vb, state.vbStride, state.vbOffset = vbHandle, stride, vbOff
	}
}

func (d *Device) replayCopyTexToBufLocked(cp *copyTexToBufCmd) error {
	dst := cp.dstBuf
	src := cp.srcTex
	if dst.stagingTex != 0 && (dst.stagingMeta.width != cp.extent.Width ||
		dst.stagingMeta.height != cp.extent.Height ||
		dst.stagingMeta.dxgiFormat != src.dxgiFormat) {
		comRelease(dst.stagingTex)
		dst.stagingTex = 0
	}
	if dst.stagingTex == 0 {
		td := d3d11Texture2DDesc{
			Width: cp.extent.Width, Height: cp.extent.Height,
			MipLevels: 1, ArraySize: 1, Format: src.dxgiFormat,
			SampleDesc: dxgiSampleDesc{Count: 1}, Usage: d3d11UsageStaging, CPUAccessFlags: d3d11CPUAccessRead,
		}
		var st uintptr
		var hr uint32
		if d.hooks != nil && d.hooks.createTexture2D != nil {
			hr = d.hooks.createTexture2D(d.d3dDev, &td, nil, &st)
		} else {
			hr = devCreateTexture2D(d.d3dDev, &td, nil, &st)
		}
		if int32(hr) < 0 || st == 0 {
			d.recordHRFault("CreateTexture2D(staging)", hr)
			return d.Fault()
		}
		dst.stagingTex = st
	}
	box := d3d11Box{
		Left: cp.origin.X, Top: cp.origin.Y,
		Right: cp.origin.X + cp.extent.Width, Bottom: cp.origin.Y + cp.extent.Height, Back: 1,
	}
	ctxCopySubresourceRegion(d.d3dCtx, dst.stagingTex, 0, 0, 0, 0, src.d3dTex, 0, &box)
	dst.stagingMeta = stagingMeta{
		width:          cp.extent.Width,
		height:         cp.extent.Height,
		format:         src.format,
		dxgiFormat:     src.dxgiFormat,
		dstOffset:      cp.layout.Offset,
		dstBytesPerRow: cp.layout.BytesPerRow,
		dstRowsPerImg:  cp.layout.RowsPerImage,
		rowBytes:       cp.rowBytes,
		totalBytes:     dst.size,
	}
	return nil
}

func (d *Device) dropOpenPassLocked(enc *encoderRes) {
	pass := enc.activePass
	if pass == nil {
		return
	}
	for h, obj := range d.handles {
		if obj == pass {
			delete(d.handles, h)
			break
		}
	}
	enc.activePass = nil
	pass.enc = nil
	d.releasePassContentsLocked(pass)
	d.passPool = append(d.passPool, pass)
}

func (d *Device) releaseEncoderContentsLocked(enc *encoderRes) {
	if enc == nil {
		return
	}
	d.dropOpenPassLocked(enc)
	for i := range enc.cmds {
		d.releaseCmdContentsLocked(&enc.cmds[i])
	}
	enc.cmds = enc.cmds[:0]
	enc.failed = false
	enc.hasCopyToBuf = false
}

func (d *Device) releasePassContentsLocked(pass *renderPassRes) {
	if pass == nil {
		return
	}
	for i := range pass.ops {
		op := &pass.ops[i]
		d.releaseRefLocked(op.pipe)
		d.releaseRefLocked(op.group)
		d.releaseRefLocked(op.vb)
		*op = passOp{}
	}
	pass.ops = pass.ops[:0]
	d.releaseRefLocked(pass.rtvView)
	pass.rtvView = nil
	pass.curPipe = nil
	pass.curGroups = [2]*bindGroupRes{}
	pass.curVB = nil
}

func (d *Device) releaseCmdBufContentsLocked(cb *cmdBufRes) {
	if cb == nil {
		return
	}
	for i := range cb.cmds {
		d.releaseCmdContentsLocked(&cb.cmds[i])
	}
	cb.cmds = cb.cmds[:0]
}

func (d *Device) releaseCmdContentsLocked(cmd *recordedCmd) {
	switch cmd.kind {
	case cmdRenderPass:
		d.releasePassContentsLocked(cmd.pass)
		d.passPool = append(d.passPool, cmd.pass)
	case cmdCopyTexToBuf:
		d.releaseRefLocked(cmd.copy.srcTex)
		d.releaseRefLocked(cmd.copy.dstBuf)
	}
	*cmd = recordedCmd{}
}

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
	cmdCopyTexToTex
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

type copyTexToTexCmd struct {
	srcTex    *textureRes
	dstTex    *textureRes
	srcOrigin webgpu.Origin3D
	dstOrigin webgpu.Origin3D
	extent    webgpu.Extent3D
}

type copyTexToBufCmd struct {
	srcTex       *textureRes
	dstBuf       *bufferRes
	origin       webgpu.Origin3D
	extent       webgpu.Extent3D
	layout       webgpu.TextureDataLayout
	rowBytes     uint32
	effectiveBPR uint32
}

type recordedCmd struct {
	kind    cmdKind
	pass    *renderPassRes
	texCopy copyTexToTexCmd
	copy    copyTexToBufCmd
}

type encoderRes struct {
	cmds       []recordedCmd
	activePass *renderPassRes
	failed     bool
	refs       uint32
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
	cmds      []recordedCmd
	submitted bool
	refs      uint32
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
	if !ok || viewUnavailable(view) || view.rtv == 0 {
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
	if viewUnavailable(pass.rtvView) {
		d.failEncoderLocked(pass.enc, errors.New("d3d11native: SetPipeline pass RTV view unavailable"))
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
	for i := range bg.entryCount {
		if e := &bg.entries[i]; e.view != nil && viewUnavailable(e.view) {
			d.failEncoderLocked(pass.enc, fmt.Errorf("d3d11native: SetBindGroup group %d binding %d references unavailable view", groupHandle, e.binding))
			return
		}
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
	if viewUnavailable(pass.rtvView) {
		return errors.New("d3d11native: Draw pass RTV view unavailable")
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

func findBoundEntry(bg *bindGroupRes, binding uint32) (*resolvedBindEntry, bool) {
	for i := range bg.entryCount {
		if bg.entries[i].binding == binding {
			return &bg.entries[i], true
		}
	}
	return nil, false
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
	}
	for i := range pipe.expect.bindings {
		exp := &pipe.expect.bindings[i]
		e, ok := findBoundEntry(pass.curGroups[exp.group], exp.binding)
		if !ok {
			return fmt.Errorf("d3d11native: Draw missing group %d binding %d", exp.group, exp.binding)
		}
		switch exp.kind {
		case bindingTexture:
			if e.view == nil || e.view.srv == 0 {
				return fmt.Errorf("d3d11native: Draw group %d binding %d missing SRV", exp.group, exp.binding)
			}
			if e.view.tex == rtvTex {
				return errors.New("d3d11native: Draw RTV==SRV texture hazard")
			}
		case bindingBuffer:
			if e.buf == nil {
				return fmt.Errorf("d3d11native: Draw group %d binding %d missing buffer", exp.group, exp.binding)
			}
			if exp.minSize > 0 && e.resolvedSize < exp.minSize {
				return fmt.Errorf("d3d11native: Draw CB size %d < min %d", e.resolvedSize, exp.minSize)
			}
		case bindingSampler:
			if e.sampler == nil {
				return fmt.Errorf("d3d11native: Draw group %d binding %d missing sampler", exp.group, exp.binding)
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

func validateTexRegion(op string, tex *textureRes, orig webgpu.Origin3D, size webgpu.Extent3D) error {
	if orig.Z != 0 || size.DepthOrArrayLayers != 1 {
		return fmt.Errorf("d3d11native: %s invalid depth/origin %+v %+v", op, orig, size)
	}
	if uint64(orig.X)+uint64(size.Width) > uint64(tex.width) ||
		uint64(orig.Y)+uint64(size.Height) > uint64(tex.height) {
		return fmt.Errorf("d3d11native: %s region out of bounds", op)
	}
	return nil
}

func rectsOverlap(a, b webgpu.Origin3D, size webgpu.Extent3D) bool {
	overlapX := uint64(a.X) < uint64(b.X)+uint64(size.Width) && uint64(b.X) < uint64(a.X)+uint64(size.Width)
	overlapY := uint64(a.Y) < uint64(b.Y)+uint64(size.Height) && uint64(b.Y) < uint64(a.Y)+uint64(size.Height)
	return overlapX && overlapY
}

func (d *Device) CopyTextureToTexture(encHandle webgpu.CommandEncoder, src, dst webgpu.TextureCopy, size webgpu.Extent3D) {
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
	if enc.activePass != nil {
		d.failEncoderLocked(enc, errors.New("d3d11native: CopyTextureToTexture inside render pass"))
		return
	}
	srcTex, ok := d.lookupTextureLocked(src.Texture)
	if !ok || texUnavailable(srcTex) || srcTex.usage&webgpu.TextureUsageCopySource == 0 {
		d.failEncoderLocked(enc, errors.New("d3d11native: CopyTextureToTexture invalid source texture"))
		return
	}
	dstTex, ok := d.lookupTextureLocked(dst.Texture)
	if !ok || texUnavailable(dstTex) || dstTex.usage&webgpu.TextureUsageCopyDestination == 0 {
		d.failEncoderLocked(enc, errors.New("d3d11native: CopyTextureToTexture invalid destination texture"))
		return
	}
	if srcTex.format != dstTex.format {
		d.failEncoderLocked(enc, fmt.Errorf("d3d11native: CopyTextureToTexture format mismatch (%d vs %d)", srcTex.format, dstTex.format))
		return
	}
	if err := validateTexRegion("CopyTextureToTexture", srcTex, src.Origin, size); err != nil {
		d.failEncoderLocked(enc, err)
		return
	}
	if err := validateTexRegion("CopyTextureToTexture", dstTex, dst.Origin, size); err != nil {
		d.failEncoderLocked(enc, err)
		return
	}
	if srcTex == dstTex && rectsOverlap(src.Origin, dst.Origin, size) {
		d.failEncoderLocked(enc, errors.New("d3d11native: CopyTextureToTexture overlapping copy on same texture"))
		return
	}
	if size.Width == 0 || size.Height == 0 {
		return
	}
	srcTex.addRef()
	dstTex.addRef()
	enc.cmds = append(enc.cmds, recordedCmd{
		kind: cmdCopyTexToTex,
		texCopy: copyTexToTexCmd{
			srcTex: srcTex, dstTex: dstTex, srcOrigin: src.Origin, dstOrigin: dst.Origin, extent: size,
		},
	})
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
	if !ok || texUnavailable(srcTex) || srcTex.usage&webgpu.TextureUsageCopySource == 0 {
		d.failEncoderLocked(enc, errors.New("d3d11native: CopyTextureToBuffer invalid source texture"))
		return
	}
	dstBuf, ok := d.lookupBufferLocked(dst.Buffer)
	if !ok || dstBuf.role != roleReadbackTicket || dstBuf.usage&webgpu.BufferUsageCopyDestination == 0 {
		d.failEncoderLocked(enc, errors.New("d3d11native: CopyTextureToBuffer invalid destination buffer"))
		return
	}
	if dstBuf.mappedCount > 0 {
		d.failEncoderLocked(enc, errors.New("d3d11native: CopyTextureToBuffer destination buffer is currently mapped"))
		return
	}
	rowBytes, effectiveBPR, empty, err := validateCopyTexToBuf(srcTex, src.Origin, dstBuf, dst.Layout, size)
	if err != nil {
		d.failEncoderLocked(enc, err)
		return
	}
	if empty {
		return
	}
	srcTex.addRef()
	dstBuf.addRef()
	enc.cmds = append(enc.cmds, recordedCmd{
		kind: cmdCopyTexToBuf,
		copy: copyTexToBufCmd{
			srcTex: srcTex, dstBuf: dstBuf, origin: src.Origin, extent: size,
			layout: dst.Layout, rowBytes: rowBytes, effectiveBPR: effectiveBPR,
		},
	})
}

func validateCopyTexToBuf(src *textureRes, origin webgpu.Origin3D, dst *bufferRes, layout webgpu.TextureDataLayout, size webgpu.Extent3D) (rowBytes, effectiveBPR uint32, empty bool, err error) {
	_, bpp, ok := dxgiFormatFor(src.format)
	if !ok {
		return 0, 0, false, fmt.Errorf("d3d11native: CopyTextureToBuffer unsupported format %d", src.format)
	}
	if err := validateTexRegion("CopyTextureToBuffer", src, origin, size); err != nil {
		return 0, 0, false, err
	}
	if layout.Offset%uint64(bpp) != 0 {
		return 0, 0, false, fmt.Errorf("d3d11native: CopyTextureToBuffer offset %d must align to texel size %d", layout.Offset, bpp)
	}
	if layout.BytesPerRow != 0 && layout.BytesPerRow%readbackRowAlign != 0 {
		return 0, 0, false, fmt.Errorf("d3d11native: CopyTextureToBuffer BytesPerRow=%d must be multiple of 256", layout.BytesPerRow)
	}
	if layout.RowsPerImage != 0 && layout.RowsPerImage < size.Height {
		return 0, 0, false, fmt.Errorf("d3d11native: CopyTextureToBuffer RowsPerImage=%d < Height=%d", layout.RowsPerImage, size.Height)
	}
	if layout.Offset > dst.size {
		return 0, 0, false, errors.New("d3d11native: CopyTextureToBuffer offset exceeds destination buffer")
	}
	if size.Width == 0 || size.Height == 0 {
		return 0, 0, true, nil
	}
	rowBytes64 := uint64(size.Width) * uint64(bpp)
	bpr := uint64(layout.BytesPerRow)
	if bpr == 0 {
		if size.Height != 1 {
			return 0, 0, false, fmt.Errorf("d3d11native: CopyTextureToBuffer BytesPerRow=0 requires Height==1 (got %d)", size.Height)
		}
		bpr = rowBytes64
	}
	if bpr < rowBytes64 {
		return 0, 0, false, fmt.Errorf("d3d11native: CopyTextureToBuffer BytesPerRow=%d < rowBytes=%d", bpr, rowBytes64)
	}
	if bpr%uint64(bpp) != 0 {
		return 0, 0, false, fmt.Errorf("d3d11native: CopyTextureToBuffer BytesPerRow=%d must align to texel size %d", bpr, bpp)
	}
	if bpr > math.MaxUint32 {
		return 0, 0, false, fmt.Errorf("d3d11native: CopyTextureToBuffer BytesPerRow=%d exceeds uint32", bpr)
	}
	avail := dst.size - layout.Offset
	prevRows := uint64(size.Height - 1)
	if prevRows > 0 && bpr > math.MaxUint64/prevRows {
		return 0, 0, false, errors.New("d3d11native: CopyTextureToBuffer stride overflow")
	}
	need := prevRows*bpr + rowBytes64
	if need > avail {
		return 0, 0, false, fmt.Errorf("d3d11native: CopyTextureToBuffer destination too small (%d < %d)", avail, need)
	}
	return uint32(rowBytes64), uint32(bpr), false, nil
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
	cb.submitted = false
	cb.refs = 1
	enc.cmds = enc.cmds[:0]
	enc.activePass = nil
	d.encoderPool = append(d.encoderPool, enc)
	return webgpu.CommandBuffer(d.insertHandleLocked(cb))
}

func (d *Device) ReleaseCommandEncoder(h webgpu.CommandEncoder) { d.releaseHandle(uint64(h)) }
func (d *Device) ReleaseCommandBuffer(h webgpu.CommandBuffer)   { d.releaseHandle(uint64(h)) }

func (d *Device) validateSubmitCmdBufLocked(handle webgpu.CommandBuffer) (*cmdBufRes, bool) {
	if !d.canOperateLocked("Submit") {
		return nil, false
	}
	cb, ok := d.lookupCmdBufLocked(handle)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: Submit invalid command buffer %d", handle))
		return nil, false
	}
	if cb.submitted {
		d.recordFault(fmt.Errorf("d3d11native: Submit command buffer %d already submitted", handle))
		return nil, false
	}
	if err := checkCmdBufNoMappedBuffers(cb); err != nil {
		d.recordFault(err)
		return nil, false
	}
	if err := checkCmdBufSwapchainLocked(cb); err != nil {
		d.recordFault(err)
		return nil, false
	}
	return cb, true
}

func recordSwapchainBundle(seen **swapchainBundle, b *swapchainBundle) error {
	if b == nil {
		return nil
	}
	if *seen == nil {
		*seen = b
		return nil
	}
	if *seen != b {
		return errors.New("d3d11native: Submit spans multiple surfaces or swapchain generations")
	}
	return nil
}

func checkCmdBufSwapchainLocked(cb *cmdBufRes) error {
	var seen *swapchainBundle
	for i := range cb.cmds {
		cmd := &cb.cmds[i]
		switch cmd.kind {
		case cmdRenderPass:
			if err := checkPassSwapchainLocked(cmd.pass, &seen); err != nil {
				return err
			}
		case cmdCopyTexToTex:
			if texUnavailable(cmd.texCopy.srcTex) || texUnavailable(cmd.texCopy.dstTex) {
				return errors.New("d3d11native: Submit CopyTextureToTexture references unavailable texture")
			}
			if err := recordSwapchainBundle(&seen, cmd.texCopy.srcTex.swapchain); err != nil {
				return err
			}
			if err := recordSwapchainBundle(&seen, cmd.texCopy.dstTex.swapchain); err != nil {
				return err
			}
		case cmdCopyTexToBuf:
			if texUnavailable(cmd.copy.srcTex) {
				return errors.New("d3d11native: Submit CopyTextureToBuffer references unavailable texture")
			}
			if err := recordSwapchainBundle(&seen, cmd.copy.srcTex.swapchain); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkPassSwapchainLocked(pass *renderPassRes, seen **swapchainBundle) error {
	if pass == nil {
		return nil
	}
	if viewUnavailable(pass.rtvView) {
		return errors.New("d3d11native: Submit render pass RTV view unavailable")
	}
	if err := recordSwapchainBundle(seen, pass.rtvView.swapchain); err != nil {
		return err
	}
	for i := range pass.ops {
		group := pass.ops[i].group
		if group == nil {
			continue
		}
		for j := range group.entryCount {
			v := group.entries[j].view
			if v == nil {
				continue
			}
			if viewUnavailable(v) {
				return errors.New("d3d11native: Submit bind group references unavailable texture view")
			}
			if err := recordSwapchainBundle(seen, v.swapchain); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *Device) Submit(handle webgpu.CommandBuffer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("Submit") {
		return
	}
	// Submit(0) flushes pending immediate writes without occupying a slot or clearing immediatePending.
	if handle == 0 {
		ctxFlush(d.d3dCtx)
		return
	}
	d.reapCompletedLocked()
	cb, ok := d.validateSubmitCmdBufLocked(handle)
	if !ok {
		return
	}
	for d.inFlight.full() {
		oldestSeq := d.inFlight.oldestSeq()
		d.mu.Unlock()
		d.waitForSeq(oldestSeq)
		d.mu.Lock()
		d.reapCompletedLocked()
		cb, ok = d.validateSubmitCmdBufLocked(handle)
		if !ok {
			return
		}
	}

	curLast := d.waiter.lastSubmittedSeq.Load()
	if curLast >= math.MaxUint64-1 {
		d.recordDeviceLost(errors.New("d3d11native: fence sequence exhausted"), d.queryRemovedReason())
		return
	}
	targetSeq := curLast + 1
	for i := range cb.cmds {
		cmd := &cb.cmds[i]
		switch cmd.kind {
		case cmdRenderPass:
			if !d.replayRenderPassLocked(cmd.pass) {
				d.immediatePending = true
				markCmdBufResourcesSeqLocked(cb.cmds[:i+1], targetSeq)
				return
			}
		case cmdCopyTexToTex:
			if err := d.replayCopyTexToTexLocked(&cmd.texCopy); err != nil {
				if i > 0 {
					d.immediatePending = true
					markCmdBufResourcesSeqLocked(cb.cmds[:i], targetSeq)
				}
				return
			}
		case cmdCopyTexToBuf:
			if err := d.replayCopyTexToBufLocked(&cmd.copy, targetSeq); err != nil {
				if i > 0 {
					d.immediatePending = true
					markCmdBufResourcesSeqLocked(cb.cmds[:i], targetSeq)
				}
				return
			}
		}
	}
	if len(cb.cmds) > 0 {
		d.immediatePending = true
	}
	seq, committed, _ := d.signalFenceAsyncLocked()
	if !committed {
		if len(cb.cmds) > 0 {
			markCmdBufResourcesSeqLocked(cb.cmds, targetSeq)
		}
		return
	}
	// Mark every referenced resource with seq before releasing command-buffer contents into pools.
	markCmdBufResourcesSeqLocked(cb.cmds, seq)
	d.inFlight.push(seq)
	d.releaseCmdBufContentsLocked(cb)
	cb.submitted = true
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
	pipe      *renderPipelineRes
	blend     uintptr
	scissor   d3d11Rect
	vsCB0     uintptr
	vsCBFirst uint32
	vsCBNum   uint32
	psSRV0    uintptr
	psSRV1    uintptr
	psSamp1   uintptr
	vb        uintptr
	vbStride  uint32
	vbOffset  uint32
}

func (d *Device) replayRenderPassLocked(pass *renderPassRes) bool {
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
			if !d.flushDrawState(&state, desiredPipe, desiredGroups, desiredVB, desiredVBOff, desiredScissor) {
				return false
			}
			ctxDrawInstanced(d.d3dCtx, op.vertexCount, op.instanceCount, op.firstVertex, op.firstInstance)
		}
	}
	return true
}

func (d *Device) flushDrawState(state *passReplayState, pipe *renderPipelineRes, groups [2]*bindGroupRes, vb *bufferRes, vbOff uint32, scissor d3d11Rect) bool {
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
	var cbFirst, cbNum, cbWidth uint32
	for i := range pipe.expect.bindings {
		exp := &pipe.expect.bindings[i]
		e, ok := findBoundEntry(groups[exp.group], exp.binding)
		if !ok {
			continue
		}
		switch {
		case exp.group == 0 && exp.binding == 0 && e.buf != nil:
			var bindOK bool
			cb0, cbFirst, cbNum, cbWidth, bindOK = d.resolveUniformBindingTargetLocked(e)
			if !bindOK {
				return false
			}
		case exp.group == 0 && exp.binding == 1 && e.view != nil:
			srv1 = e.view.srv
		case exp.group == 1 && exp.binding == 0 && e.view != nil:
			srv0 = e.view.srv
		case exp.group == 1 && exp.binding == 1 && e.sampler != nil:
			samp1 = e.sampler.d3dSampler
		}
	}
	if state.vsCB0 != cb0 || state.vsCBFirst != cbFirst || state.vsCBNum != cbNum {
		if cbFirst == 0 && cbNum*16 == cbWidth {
			ctxVSSetConstantBuffers(d.d3dCtx, 0, 1, &cb0)
		} else {
			ctx1VSSetConstantBuffers1(d.d3dCtx4, 0, 1, &cb0, &cbFirst, &cbNum)
		}
		state.vsCB0, state.vsCBFirst, state.vsCBNum = cb0, cbFirst, cbNum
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
	return true
}

func (d *Device) replayCopyTexToTexLocked(cp *copyTexToTexCmd) error {
	srcBox := d3d11Box{
		Left: cp.srcOrigin.X, Top: cp.srcOrigin.Y,
		Right: cp.srcOrigin.X + cp.extent.Width, Bottom: cp.srcOrigin.Y + cp.extent.Height, Back: 1,
	}
	if cp.srcTex.d3dTex != cp.dstTex.d3dTex {
		ctxCopySubresourceRegion(d.d3dCtx, cp.dstTex.d3dTex, 0, cp.dstOrigin.X, cp.dstOrigin.Y, 0, cp.srcTex.d3dTex, 0, &srcBox)
		return nil
	}
	tmp, err := d.createTempCopyTexLocked(cp.extent.Width, cp.extent.Height, cp.srcTex.dxgiFormat)
	if err != nil {
		return err
	}
	// D3D11 deferred destruction keeps tmp alive for the queued copies after our COM ref is released.
	defer d.releaseCOMObj(tmp)
	ctxCopySubresourceRegion(d.d3dCtx, tmp, 0, 0, 0, 0, cp.srcTex.d3dTex, 0, &srcBox)
	tmpBox := d3d11Box{
		Right: cp.extent.Width, Bottom: cp.extent.Height, Back: 1,
	}
	ctxCopySubresourceRegion(d.d3dCtx, cp.dstTex.d3dTex, 0, cp.dstOrigin.X, cp.dstOrigin.Y, 0, tmp, 0, &tmpBox)
	return nil
}

func (d *Device) createTempCopyTexLocked(w, h, dxgiFmt uint32) (uintptr, error) {
	if w == 0 || h == 0 || w > d3d11MaxTextureDim2D || h > d3d11MaxTextureDim2D {
		d.recordFault(fmt.Errorf("d3d11native: invalid temporary copy texture extent %dx%d", w, h))
		return 0, d.Fault()
	}
	td := d3d11Texture2DDesc{
		Width: w, Height: h,
		MipLevels: 1, ArraySize: 1, Format: dxgiFmt,
		SampleDesc: dxgiSampleDesc{Count: 1}, Usage: d3d11UsageDefault,
		BindFlags: 0, CPUAccessFlags: 0, MiscFlags: 0,
	}
	var tmp uintptr
	var hr uint32
	if d.hooks != nil && d.hooks.createTexture2D != nil {
		hr = d.hooks.createTexture2D(d.d3dDev, &td, nil, &tmp)
	} else {
		hr = devCreateTexture2D(d.d3dDev, &td, nil, &tmp)
	}
	if int32(hr) < 0 || tmp == 0 {
		d.recordHRFault("CreateTexture2D(copyTemp)", hr)
		return 0, d.Fault()
	}
	return tmp, nil
}

func sameStagingLayout(old stagingMeta, cp *copyTexToBufCmd, dxgiFmt uint32) bool {
	return old.dstOffset == cp.layout.Offset &&
		old.dstBytesPerRow == cp.effectiveBPR &&
		old.width == cp.extent.Width &&
		old.height == cp.extent.Height &&
		old.dxgiFormat == dxgiFmt
}

func coversPrevStaging(old stagingMeta, cp *copyTexToBufCmd) bool {
	return cp.layout.Offset == old.dstOffset &&
		cp.effectiveBPR == old.dstBytesPerRow &&
		cp.rowBytes >= old.rowBytes &&
		cp.extent.Height >= old.height
}

func allReadbackOpsCompleted(ops []readbackOp, completedSeq uint64) bool {
	for i := range ops {
		if ops[i].submitSeq > completedSeq {
			return false
		}
	}
	return true
}

func (d *Device) replayCopyTexToBufLocked(cp *copyTexToBufCmd, submitSeq uint64) error {
	dst := cp.dstBuf
	src := cp.srcTex
	newMeta := stagingMeta{
		width:          cp.extent.Width,
		height:         cp.extent.Height,
		format:         src.format,
		dxgiFormat:     src.dxgiFormat,
		dstOffset:      cp.layout.Offset,
		dstBytesPerRow: cp.effectiveBPR,
		dstRowsPerImg:  cp.layout.RowsPerImage,
		rowBytes:       cp.rowBytes,
		totalBytes:     dst.size,
	}
	box := d3d11Box{
		Left: cp.origin.X, Top: cp.origin.Y,
		Right: cp.origin.X + cp.extent.Width, Bottom: cp.origin.Y + cp.extent.Height, Back: 1,
	}

	// Steady-state single-op fast paths (only when no folded cpuBacking exists).
	if len(dst.cpuBacking) == 0 && len(dst.readbackOps) == 1 {
		op := &dst.readbackOps[0]
		if sameStagingLayout(op.meta, cp, src.dxgiFormat) {
			if op.submitSeq <= d.CompletedSeq() {
				ctxCopySubresourceRegion(d.d3dCtx, op.stagingTex, 0, 0, 0, 0, src.d3dTex, 0, &box)
				op.meta = newMeta
				op.submitSeq = submitSeq
				return nil
			}
			st, err := d.createStagingTexLocked(cp.extent.Width, cp.extent.Height, src.dxgiFormat)
			if err != nil {
				return err
			}
			d.deferReleaseCOMLocked(op.stagingTex, op.submitSeq)
			ctxCopySubresourceRegion(d.d3dCtx, st, 0, 0, 0, 0, src.d3dTex, 0, &box)
			op.stagingTex = st
			op.meta = newMeta
			op.submitSeq = submitSeq
			return nil
		}
		if coversPrevStaging(op.meta, cp) {
			st, err := d.createStagingTexLocked(cp.extent.Width, cp.extent.Height, src.dxgiFormat)
			if err != nil {
				return err
			}
			d.deferReleaseCOMLocked(op.stagingTex, op.submitSeq)
			ctxCopySubresourceRegion(d.d3dCtx, st, 0, 0, 0, 0, src.d3dTex, 0, &box)
			op.stagingTex = st
			op.meta = newMeta
			op.submitSeq = submitSeq
			return nil
		}
	}

	if len(dst.readbackOps) >= maxPendingReadbackOps && allReadbackOpsCompleted(dst.readbackOps, d.CompletedSeq()) {
		if err := d.collapseReadbackOpsLocked(dst); err != nil {
			return err
		}
	}
	st, err := d.createStagingTexLocked(cp.extent.Width, cp.extent.Height, src.dxgiFormat)
	if err != nil {
		return err
	}
	ctxCopySubresourceRegion(d.d3dCtx, st, 0, 0, 0, 0, src.d3dTex, 0, &box)
	dst.readbackOps = append(dst.readbackOps, readbackOp{
		stagingTex: st,
		meta:       newMeta,
		submitSeq:  submitSeq,
	})
	return nil
}

func (d *Device) createStagingTexLocked(w, h, dxgiFmt uint32) (uintptr, error) {
	td := d3d11Texture2DDesc{
		Width: w, Height: h,
		MipLevels: 1, ArraySize: 1, Format: dxgiFmt,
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
		return 0, d.Fault()
	}
	return st, nil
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
	case cmdCopyTexToTex:
		d.releaseRefLocked(cmd.texCopy.srcTex)
		d.releaseRefLocked(cmd.texCopy.dstTex)
	case cmdCopyTexToBuf:
		d.releaseRefLocked(cmd.copy.srcTex)
		d.releaseRefLocked(cmd.copy.dstBuf)
	}
	*cmd = recordedCmd{}
}

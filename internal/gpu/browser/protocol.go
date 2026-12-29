package browser

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

const (
	// MaxStagingBytes is the strict upper bound on cmdEncoder.stagingBuf capacity
	// (4 MiB) to prevent wasm32 linear-memory bloat and int overflows.
	MaxStagingBytes = 4 << 20

	defaultCmdBufCap     = 64 << 10
	defaultStagingBufCap = 64 << 10

	maxJSSafeInt uint64 = (1 << 53) - 1

	// writeTextureMetaSize is the fixed little-endian byte size of WriteTexture
	// metadata passed to executor.writeDirect(kind=1, ...):
	// originX/Y/Z (12 B) + bytesPerRow (4 B) + rowsPerImage (4 B) +
	// width/height/depth (12 B) + layoutOffset (8 B) = 40 B.
	writeTextureMetaSize = 40

	// syncSurfaceConfigSize is the fixed little-endian byte size of
	// syncOpConfigureSurface arguments: handle (8 B) + format (4 B) +
	// alphaMode (4 B) + usage (8 B) + width (4 B) + height (4 B) +
	// colorSpace (4 B) = 36 B.
	syncSurfaceConfigSize = 36

	// Non-fatal status codes returned in syncOutBuf[0:4] by syncOpConfigureSurface.
	syncSurfaceConfigRejected       uint32 = 1
	syncSurfaceConfigRecoveryFailed uint32 = 2
)

// Async command stream opcodes encoded into cmdBuf (all little-endian).
const (
	opCreateBuffer uint8 = iota + 1
	opCreateTexture
	opCreateTextureView
	opCreateSampler
	opCreateShaderModule
	opCreateBindGroupLayout
	opCreatePipelineLayout
	opCreateBindGroup
	opCreateRenderPipeline
	opCreateCommandEncoder
	opReleaseBuffer
	opReleaseTexture
	opReleaseTextureView
	opReleaseSampler
	opReleaseShaderModule
	opReleaseBindGroupLayout
	opReleasePipelineLayout
	opReleaseBindGroup
	opReleaseRenderPipeline
	opReleaseCommandEncoder
	opReleaseCommandBuffer
	opWriteBuffer
	opWriteTexture
	opCopyTextureToTexture
	opCopyTextureToBuffer
	opBeginRenderPass
	opSetPipeline
	opSetBindGroup
	opSetVertexBuffer
	opSetScissorRect
	opDraw
	opEndRenderPass
	opFinish
	opSubmit
	opFlushWrites
)

// Synchronous control-plane operations routed through executor.syncCall.
const (
	syncOpCreateSurface uint32 = iota + 1
	syncOpSurfaceCapabilities
	syncOpConfigureSurface
	syncOpUnconfigureSurface
	syncOpCurrentTexture
	syncOpPresent
	syncOpReleaseSurface
)

// writeDirect kinds.
const (
	writeDirectBuffer  uint32 = 0
	writeDirectTexture uint32 = 1
)

var (
	errInvalidOffset     = errors.New("gpu/browser: offset exceeds JS safe integer range")
	errInvalidEntryCount = errors.New("gpu/browser: descriptor entry count exceeds limit")
	errInvalidLayoutCnt  = errors.New("gpu/browser: pipeline layout count exceeds limit")
	errShortSyncResponse = errors.New("gpu/browser: truncated syncCall response")
	errInvalidCanvasID   = errors.New("gpu/browser: invalid canvas ID")
)

// cmdEncoder encodes webgpu.RenderDevice calls into a reusable little-endian
// command buffer and bounded staging buffer (<= MaxStagingBytes). It is pure Go
// and compiles across all target platforms.
type cmdEncoder struct {
	cmdBuf     []byte
	stagingBuf []byte
	nextHandle uint64
}

func newCmdEncoder() cmdEncoder {
	return cmdEncoder{
		cmdBuf:     make([]byte, 0, defaultCmdBufCap),
		stagingBuf: make([]byte, 0, defaultStagingBufCap),
		nextHandle: 1,
	}
}

func (e *cmdEncoder) allocHandle() uint64 {
	h := e.nextHandle
	if h == 0 {
		h = 1
	}
	e.nextHandle = h + 1
	return h
}

func (e *cmdEncoder) reset() {
	e.cmdBuf = e.cmdBuf[:0]
	e.stagingBuf = e.stagingBuf[:0]
}

func (e *cmdEncoder) releaseBuffers() {
	e.cmdBuf = nil
	e.stagingBuf = nil
}

func (e *cmdEncoder) hasPending() bool {
	return len(e.cmdBuf) > 0 || len(e.stagingBuf) > 0
}

func (e *cmdEncoder) putU8(v uint8) {
	e.cmdBuf = append(e.cmdBuf, v)
}

func (e *cmdEncoder) putU32(v uint32) {
	e.cmdBuf = binary.LittleEndian.AppendUint32(e.cmdBuf, v)
}

func (e *cmdEncoder) putU64(v uint64) {
	e.cmdBuf = binary.LittleEndian.AppendUint64(e.cmdBuf, v)
}

func (e *cmdEncoder) putF64(v float64) {
	e.cmdBuf = binary.LittleEndian.AppendUint64(e.cmdBuf, mathFloat64bits(v))
}

func (e *cmdEncoder) putString(s string) {
	e.putU32(uint32(len(s)))
	e.cmdBuf = append(e.cmdBuf, s...)
}

func (e *cmdEncoder) stageBytes(data []byte, flushFn func() error, directFn func([]byte) error) (off, length uint32, staged bool, err error) {
	if len(data) == 0 {
		return 0, 0, true, nil
	}
	if len(data) > MaxStagingBytes {
		if e.hasPending() {
			if err := flushFn(); err != nil {
				return 0, 0, false, err
			}
		}
		if err := directFn(data); err != nil {
			return 0, 0, false, err
		}
		return 0, uint32(len(data)), false, nil
	}
	if len(data) > MaxStagingBytes-len(e.stagingBuf) {
		if err := flushFn(); err != nil {
			return 0, 0, false, err
		}
	}
	n := len(e.stagingBuf)
	need := n + len(data)
	if cap(e.stagingBuf) < need {
		newCap := min(max(cap(e.stagingBuf)*2, need), MaxStagingBytes)
		grown := make([]byte, need, newCap)
		copy(grown, e.stagingBuf)
		copy(grown[n:], data)
		e.stagingBuf = grown
	} else {
		e.stagingBuf = e.stagingBuf[:need]
		copy(e.stagingBuf[n:], data)
	}
	return uint32(n), uint32(len(data)), true, nil
}

func (e *cmdEncoder) encodeCreateBuffer(handle uint64, desc webgpu.BufferDescriptor) {
	e.putU8(opCreateBuffer)
	e.putU64(handle)
	e.putU64(desc.Size)
	e.putU64(uint64(desc.Usage))
	e.putString(desc.Label)
}

func (e *cmdEncoder) encodeCreateTexture(handle uint64, desc webgpu.TextureDescriptor) {
	e.putU8(opCreateTexture)
	e.putU64(handle)
	e.putU32(uint32(desc.Format))
	e.putU64(uint64(desc.Usage))
	e.putU32(desc.Size.Width)
	e.putU32(desc.Size.Height)
	e.putU32(desc.Size.DepthOrArrayLayers)
	e.putString(desc.Label)
}

func (e *cmdEncoder) encodeCreateTextureView(handle uint64, tex webgpu.Texture) {
	e.putU8(opCreateTextureView)
	e.putU64(handle)
	e.putU64(uint64(tex))
}

func (e *cmdEncoder) encodeCreateSampler(handle uint64, desc webgpu.SamplerDescriptor) {
	var nearest uint8
	if desc.Nearest {
		nearest = 1
	}
	e.putU8(opCreateSampler)
	e.putU64(handle)
	e.putU8(nearest)
	e.putString(desc.Label)
}

func (e *cmdEncoder) encodeCreateShaderModule(handle uint64, desc webgpu.ShaderModuleDescriptor) {
	e.putU8(opCreateShaderModule)
	e.putU64(handle)
	e.putString(desc.Label)
	e.putString(desc.Code)
}

func (e *cmdEncoder) encodeCreateBindGroupLayout(handle uint64, desc webgpu.BindGroupLayoutDescriptor) error {
	if desc.EntryCount > uint32(len(desc.Entries)) {
		return errInvalidEntryCount
	}
	e.putU8(opCreateBindGroupLayout)
	e.putU64(handle)
	e.putU32(desc.EntryCount)
	e.putString(desc.Label)
	for i := range desc.EntryCount {
		entry := desc.Entries[i]
		e.putU32(entry.Binding)
		e.putU64(uint64(entry.Visibility))
		e.putU8(uint8(entry.Buffer))
		e.putU8(uint8(entry.TextureSample))
		e.putU8(uint8(entry.Sampler))
	}
	return nil
}

func (e *cmdEncoder) encodeCreatePipelineLayout(handle uint64, desc webgpu.PipelineLayoutDescriptor) error {
	if desc.BindGroupLayoutCount > uint32(len(desc.BindGroupLayouts)) {
		return errInvalidLayoutCnt
	}
	e.putU8(opCreatePipelineLayout)
	e.putU64(handle)
	e.putU32(desc.BindGroupLayoutCount)
	e.putString(desc.Label)
	for i := range desc.BindGroupLayoutCount {
		e.putU64(uint64(desc.BindGroupLayouts[i]))
	}
	return nil
}

func (e *cmdEncoder) encodeCreateBindGroup(handle uint64, desc webgpu.BindGroupDescriptor) error {
	if desc.EntryCount > uint32(len(desc.Entries)) {
		return errInvalidEntryCount
	}
	e.putU8(opCreateBindGroup)
	e.putU64(handle)
	e.putU64(uint64(desc.Layout))
	e.putU32(desc.EntryCount)
	e.putString(desc.Label)
	for i := range desc.EntryCount {
		entry := desc.Entries[i]
		e.putU32(entry.Binding)
		e.putU64(uint64(entry.Buffer))
		e.putU64(entry.Offset)
		e.putU64(entry.Size)
		e.putU64(uint64(entry.TextureView))
		e.putU64(uint64(entry.Sampler))
	}
	return nil
}

func (e *cmdEncoder) encodeCreateRenderPipeline(handle uint64, desc webgpu.RenderPipelineDescriptor) {
	e.putU8(opCreateRenderPipeline)
	e.putU64(handle)
	e.putU64(uint64(desc.Layout))
	e.putU64(uint64(desc.Module))
	e.putU32(uint32(desc.Format))
	e.putU8(uint8(desc.SourceFactor))
	e.putU64(uint64(desc.WriteMask))
	e.putU64(desc.ArrayStride)
	e.putU32(uint32(len(desc.Attributes)))
	e.putString(desc.Label)
	e.putString(desc.VertexEntry)
	e.putString(desc.FragmentEntry)
	for _, attr := range desc.Attributes {
		e.putU64(attr.Offset)
		e.putU32(attr.ShaderLocation)
	}
}

func (e *cmdEncoder) encodeHandleOp(op uint8, handle uint64) {
	e.putU8(op)
	e.putU64(handle)
}

func (e *cmdEncoder) encodeWriteBuffer(buf webgpu.Buffer, offset uint64, stagingOff, dataLen uint32) {
	e.putU8(opWriteBuffer)
	e.putU64(uint64(buf))
	e.putU64(offset)
	e.putU32(stagingOff)
	e.putU32(dataLen)
}

func (e *cmdEncoder) encodeWriteTexture(dst webgpu.TextureCopy, layout webgpu.TextureDataLayout, size webgpu.Extent3D, stagingOff, dataLen uint32) {
	e.putU8(opWriteTexture)
	e.putU64(uint64(dst.Texture))
	e.putU32(dst.Origin.X)
	e.putU32(dst.Origin.Y)
	e.putU32(dst.Origin.Z)
	e.putU64(layout.Offset)
	e.putU32(layout.BytesPerRow)
	e.putU32(layout.RowsPerImage)
	e.putU32(size.Width)
	e.putU32(size.Height)
	e.putU32(size.DepthOrArrayLayers)
	e.putU32(stagingOff)
	e.putU32(dataLen)
}

func (e *cmdEncoder) encodeCopyTextureToTexture(enc webgpu.CommandEncoder, src, dst webgpu.TextureCopy, size webgpu.Extent3D) {
	e.putU8(opCopyTextureToTexture)
	e.putU64(uint64(enc))
	e.putU64(uint64(src.Texture))
	e.putU32(src.Origin.X)
	e.putU32(src.Origin.Y)
	e.putU32(src.Origin.Z)
	e.putU64(uint64(dst.Texture))
	e.putU32(dst.Origin.X)
	e.putU32(dst.Origin.Y)
	e.putU32(dst.Origin.Z)
	e.putU32(size.Width)
	e.putU32(size.Height)
	e.putU32(size.DepthOrArrayLayers)
}

func (e *cmdEncoder) encodeCopyTextureToBuffer(enc webgpu.CommandEncoder, src webgpu.TextureCopy, dst webgpu.BufferCopy, size webgpu.Extent3D) {
	e.putU8(opCopyTextureToBuffer)
	e.putU64(uint64(enc))
	e.putU64(uint64(src.Texture))
	e.putU32(src.Origin.X)
	e.putU32(src.Origin.Y)
	e.putU32(src.Origin.Z)
	e.putU64(uint64(dst.Buffer))
	e.putU64(dst.Layout.Offset)
	e.putU32(dst.Layout.BytesPerRow)
	e.putU32(dst.Layout.RowsPerImage)
	e.putU32(size.Width)
	e.putU32(size.Height)
	e.putU32(size.DepthOrArrayLayers)
}

func (e *cmdEncoder) encodeBeginRenderPass(passHandle uint64, enc webgpu.CommandEncoder, desc webgpu.RenderPassDescriptor) {
	att := desc.ColorAttachment
	e.putU8(opBeginRenderPass)
	e.putU64(passHandle)
	e.putU64(uint64(enc))
	e.putU64(uint64(att.View))
	e.putU8(uint8(att.LoadOperation))
	e.putU8(uint8(att.StoreOperation))
	e.putF64(att.ClearValue.Red)
	e.putF64(att.ClearValue.Green)
	e.putF64(att.ClearValue.Blue)
	e.putF64(att.ClearValue.Alpha)
	e.putString(desc.Label)
}

func (e *cmdEncoder) encodeSetPipeline(pass webgpu.RenderPassEncoder, pipe webgpu.RenderPipeline) {
	e.putU8(opSetPipeline)
	e.putU64(uint64(pass))
	e.putU64(uint64(pipe))
}

func (e *cmdEncoder) encodeSetBindGroup(pass webgpu.RenderPassEncoder, index uint32, group webgpu.BindGroup) {
	e.putU8(opSetBindGroup)
	e.putU64(uint64(pass))
	e.putU32(index)
	e.putU64(uint64(group))
}

func (e *cmdEncoder) encodeSetVertexBuffer(pass webgpu.RenderPassEncoder, slot uint32, buf webgpu.Buffer, offset, size uint64) {
	e.putU8(opSetVertexBuffer)
	e.putU64(uint64(pass))
	e.putU32(slot)
	e.putU64(uint64(buf))
	e.putU64(offset)
	e.putU64(size)
}

func (e *cmdEncoder) encodeSetScissorRect(pass webgpu.RenderPassEncoder, x, y, width, height uint32) {
	e.putU8(opSetScissorRect)
	e.putU64(uint64(pass))
	e.putU32(x)
	e.putU32(y)
	e.putU32(width)
	e.putU32(height)
}

func (e *cmdEncoder) encodeDraw(pass webgpu.RenderPassEncoder, vertexCount, instanceCount, firstVertex, firstInstance uint32) {
	e.putU8(opDraw)
	e.putU64(uint64(pass))
	e.putU32(vertexCount)
	e.putU32(instanceCount)
	e.putU32(firstVertex)
	e.putU32(firstInstance)
}

func (e *cmdEncoder) encodeFinish(cmdHandle uint64, enc webgpu.CommandEncoder) {
	e.putU8(opFinish)
	e.putU64(cmdHandle)
	e.putU64(uint64(enc))
}

func (e *cmdEncoder) encodeSubmit(cmd webgpu.CommandBuffer, seq uint64) {
	e.putU8(opSubmit)
	e.putU64(uint64(cmd))
	e.putU64(seq)
}

func (e *cmdEncoder) encodeFlushWrites() {
	e.putU8(opFlushWrites)
}

func encodeWriteTextureMeta(dst *[writeTextureMetaSize]byte, origin webgpu.Origin3D, layout webgpu.TextureDataLayout, size webgpu.Extent3D) {
	binary.LittleEndian.PutUint32(dst[0:4], origin.X)
	binary.LittleEndian.PutUint32(dst[4:8], origin.Y)
	binary.LittleEndian.PutUint32(dst[8:12], origin.Z)
	binary.LittleEndian.PutUint32(dst[12:16], layout.BytesPerRow)
	binary.LittleEndian.PutUint32(dst[16:20], layout.RowsPerImage)
	binary.LittleEndian.PutUint32(dst[20:24], size.Width)
	binary.LittleEndian.PutUint32(dst[24:28], size.Height)
	binary.LittleEndian.PutUint32(dst[28:32], size.DepthOrArrayLayers)
	binary.LittleEndian.PutUint64(dst[32:40], layout.Offset)
}

func validateCanvasID(id uint64) error {
	if id == 0 || id > maxJSSafeInt {
		return fmt.Errorf("%w: %d", errInvalidCanvasID, id)
	}
	return nil
}

func encodeSyncHandle(dst *[8]byte, handle uint64) int {
	binary.LittleEndian.PutUint64(dst[0:8], handle)
	return 8
}

func encodeSyncTwoU64(dst *[16]byte, a, b uint64) int {
	binary.LittleEndian.PutUint64(dst[0:8], a)
	binary.LittleEndian.PutUint64(dst[8:16], b)
	return 16
}

func encodeSyncConfigureSurface(dst *[syncSurfaceConfigSize]byte, handle webgpu.Surface, cfg webgpu.SurfaceConfiguration) int {
	binary.LittleEndian.PutUint64(dst[0:8], uint64(handle))
	binary.LittleEndian.PutUint32(dst[8:12], uint32(cfg.Format))
	binary.LittleEndian.PutUint32(dst[12:16], uint32(cfg.AlphaMode))
	binary.LittleEndian.PutUint64(dst[16:24], uint64(cfg.Usage))
	binary.LittleEndian.PutUint32(dst[24:28], cfg.Width)
	binary.LittleEndian.PutUint32(dst[28:32], cfg.Height)
	binary.LittleEndian.PutUint32(dst[32:36], uint32(cfg.ColorSpace))
	return syncSurfaceConfigSize
}

func decodeSyncConfigureResult(raw []byte) error {
	if len(raw) == 0 {
		return nil
	}
	if len(raw) < 4 {
		return errShortSyncResponse
	}
	status := binary.LittleEndian.Uint32(raw[0:4])
	reason := string(raw[4:])
	switch status {
	case syncSurfaceConfigRejected:
		if reason == "" {
			return webgpu.ErrSurfaceConfigRejected
		}
		return fmt.Errorf("%w: %s", webgpu.ErrSurfaceConfigRejected, reason)
	case syncSurfaceConfigRecoveryFailed:
		if reason == "" {
			return webgpu.ErrSurfaceConfigRecoveryFailed
		}
		return fmt.Errorf("%w: %s", webgpu.ErrSurfaceConfigRecoveryFailed, reason)
	default:
		if reason == "" {
			return fmt.Errorf("gpu/browser: unknown configure status %d", status)
		}
		return fmt.Errorf("gpu/browser: unknown configure status %d: %s", status, reason)
	}
}

func decodeSyncStatus(raw []byte) (webgpu.SurfaceStatus, error) {
	if len(raw) < 4 {
		return webgpu.SurfaceStatusError, errShortSyncResponse
	}
	return webgpu.SurfaceStatus(binary.LittleEndian.Uint32(raw[0:4])), nil
}

func decodeSurfaceCapabilities(raw []byte) (webgpu.SurfaceCapabilities, error) {
	if len(raw) < 4 {
		return webgpu.SurfaceCapabilities{}, errShortSyncResponse
	}
	fmtCount := binary.LittleEndian.Uint32(raw[0:4])
	pos := uint64(4)
	rem := uint64(len(raw)) - pos
	if rem < 4 || uint64(fmtCount) > (rem-4)/4 {
		return webgpu.SurfaceCapabilities{}, errShortSyncResponse
	}
	fmts := make([]webgpu.TextureFormat, fmtCount)
	for i := range fmtCount {
		fmts[i] = webgpu.TextureFormat(binary.LittleEndian.Uint32(raw[pos : pos+4]))
		pos += 4
	}
	alphaCount := binary.LittleEndian.Uint32(raw[pos : pos+4])
	pos += 4
	rem = uint64(len(raw)) - pos
	if uint64(alphaCount) > rem/4 {
		return webgpu.SurfaceCapabilities{}, errShortSyncResponse
	}
	alphas := make([]webgpu.AlphaMode, alphaCount)
	for i := range alphaCount {
		alphas[i] = webgpu.AlphaMode(binary.LittleEndian.Uint32(raw[pos : pos+4]))
		pos += 4
	}
	var colorSpaces []webgpu.SurfaceColorSpace
	if pos == uint64(len(raw)) {
		colorSpaces = []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB}
	} else {
		rem = uint64(len(raw)) - pos
		if rem < 4 {
			return webgpu.SurfaceCapabilities{}, errShortSyncResponse
		}
		csCount := binary.LittleEndian.Uint32(raw[pos : pos+4])
		pos += 4
		rem = uint64(len(raw)) - pos
		if uint64(csCount) > rem/4 {
			return webgpu.SurfaceCapabilities{}, errShortSyncResponse
		}
		colorSpaces = make([]webgpu.SurfaceColorSpace, csCount)
		for i := range csCount {
			colorSpaces[i] = webgpu.SurfaceColorSpace(binary.LittleEndian.Uint32(raw[pos : pos+4]))
			pos += 4
		}
	}
	return webgpu.SurfaceCapabilities{Formats: fmts, AlphaModes: alphas, ColorSpaces: colorSpaces}, nil
}

func decodeSyncErrResult(code int32, out []byte) (int, error) {
	if code >= 0 {
		if int(code) > len(out) {
			return 0, errShortSyncResponse
		}
		return int(code), nil
	}
	errLen := -int64(code) - 1
	copyLen := int(min(errLen, int64(len(out))))
	msg := string(out[:copyLen])
	if errLen > int64(len(out)) {
		msg += " (truncated)"
	}
	if msg == "" {
		msg = "gpu/browser: syncCall failed"
	}
	return 0, errors.New(msg)
}

func mapReadSizeParam(size uint64) (float64, error) {
	if size == webgpu.WholeSize {
		return -1, nil
	}
	if size > maxJSSafeInt {
		return 0, errInvalidOffset
	}
	return float64(size), nil
}

func mathFloat64bits(f float64) uint64 {
	return math.Float64bits(f)
}

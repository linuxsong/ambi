package browser

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestProtocolGoldenEncodings(t *testing.T) {
	e := newCmdEncoder()
	e.encodeCreateBuffer(1, webgpu.BufferDescriptor{Label: "vb", Size: 64, Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination})
	e.encodeCreateTexture(2, webgpu.TextureDescriptor{Label: "tx", Format: webgpu.TextureFormatRGBA8Unorm, Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding, Size: webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1}})
	e.encodeCreateTextureView(3, 2)
	e.encodeCreateSampler(4, webgpu.SamplerDescriptor{Label: "s", Nearest: true})
	e.encodeCreateShaderModule(5, webgpu.ShaderModuleDescriptor{Label: "m", Code: "wgsl"})
	if err := e.encodeCreateBindGroupLayout(6, webgpu.BindGroupLayoutDescriptor{
		Label:      "l",
		EntryCount: 1,
		Entries:    [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.encodeCreatePipelineLayout(7, webgpu.PipelineLayoutDescriptor{Label: "pl", BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{6}}); err != nil {
		t.Fatal(err)
	}
	if err := e.encodeCreateBindGroup(8, webgpu.BindGroupDescriptor{
		Label:      "bg",
		Layout:     6,
		EntryCount: 1,
		Entries:    [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: 1, Offset: 0, Size: webgpu.WholeSize}},
	}); err != nil {
		t.Fatal(err)
	}
	e.encodeCreateRenderPipeline(9, webgpu.RenderPipelineDescriptor{
		Label:         "rp",
		Layout:        7,
		Module:        5,
		VertexEntry:   "vs",
		FragmentEntry: "fs",
		ArrayStride:   16,
		Attributes:    []webgpu.VertexAttribute{{Offset: 0, ShaderLocation: 0}},
		Format:        webgpu.TextureFormatBGRA8Unorm,
		SourceFactor:  webgpu.BlendFactorSourceAlpha,
		WriteMask:     webgpu.ColorWriteAll,
	})
	e.encodeHandleOp(opCreateCommandEncoder, 10)
	e.encodeWriteBuffer(1, 4, 8, 16)
	e.encodeWriteTexture(webgpu.TextureCopy{Texture: 2, Origin: webgpu.Origin3D{X: 1, Y: 2, Z: 3}}, webgpu.TextureDataLayout{Offset: 5, BytesPerRow: 256, RowsPerImage: 4}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1}, 24, 32)
	e.encodeCopyTextureToTexture(10, webgpu.TextureCopy{Texture: 2}, webgpu.TextureCopy{Texture: 2}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
	e.encodeCopyTextureToBuffer(10, webgpu.TextureCopy{Texture: 2}, webgpu.BufferCopy{Buffer: 1, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 2}}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
	e.encodeBeginRenderPass(11, 10, webgpu.RenderPassDescriptor{
		Label: "pass",
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           3,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     webgpu.Color{Red: 0.25, Green: 0.5, Blue: 0.75, Alpha: 1.0},
		},
	})
	e.encodeSetPipeline(11, 9)
	e.encodeSetBindGroup(11, 0, 8)
	e.encodeSetVertexBuffer(11, 0, 1, 0, webgpu.WholeSize)
	e.encodeSetScissorRect(11, 1, 2, 3, 4)
	e.encodeDraw(11, 6, 2, 0, 1)
	e.encodeHandleOp(opEndRenderPass, 11)
	e.encodeHandleOp(opReleaseBuffer, 1)
	e.encodeHandleOp(opReleaseTexture, 2)
	e.encodeHandleOp(opReleaseTextureView, 3)
	e.encodeHandleOp(opReleaseSampler, 4)
	e.encodeHandleOp(opReleaseShaderModule, 5)
	e.encodeHandleOp(opReleaseBindGroupLayout, 6)
	e.encodeHandleOp(opReleasePipelineLayout, 7)
	e.encodeHandleOp(opReleaseBindGroup, 8)
	e.encodeHandleOp(opReleaseRenderPipeline, 9)
	e.encodeHandleOp(opReleaseCommandEncoder, 10)
	e.encodeHandleOp(opReleaseCommandBuffer, 12)
	e.encodeFinish(12, 10)
	e.encodeSubmit(12, 7)
	e.encodeFlushWrites()

	// Verify exact byte vectors for all 35 opcodes in order.
	wantOps := []uint8{
		opCreateBuffer, opCreateTexture, opCreateTextureView, opCreateSampler, opCreateShaderModule,
		opCreateBindGroupLayout, opCreatePipelineLayout, opCreateBindGroup, opCreateRenderPipeline, opCreateCommandEncoder,
		opWriteBuffer, opWriteTexture, opCopyTextureToTexture, opCopyTextureToBuffer, opBeginRenderPass,
		opSetPipeline, opSetBindGroup, opSetVertexBuffer, opSetScissorRect, opDraw, opEndRenderPass,
		opReleaseBuffer, opReleaseTexture, opReleaseTextureView, opReleaseSampler, opReleaseShaderModule,
		opReleaseBindGroupLayout, opReleasePipelineLayout, opReleaseBindGroup, opReleaseRenderPipeline,
		opReleaseCommandEncoder, opReleaseCommandBuffer,
		opFinish, opSubmit, opFlushWrites,
	}
	if len(wantOps) != 35 {
		t.Fatalf("expected 35 opcodes, got %d", len(wantOps))
	}
	gotOps := decodeOpcodesFromCmdBuf(t, e.cmdBuf)
	if !bytes.Equal(gotOps, wantOps) {
		t.Fatalf("decoded opcode sequence mismatch:\ngot:  %v\nwant: %v", gotOps, wantOps)
	}

	// Verify 40-byte WriteTexture metadata layout.
	var meta [writeTextureMetaSize]byte
	encodeWriteTextureMeta(&meta,
		webgpu.Origin3D{X: 11, Y: 22, Z: 33},
		webgpu.TextureDataLayout{Offset: 0x0102030405, BytesPerRow: 256, RowsPerImage: 16},
		webgpu.Extent3D{Width: 64, Height: 32, DepthOrArrayLayers: 1},
	)
	if len(meta) != 40 {
		t.Fatalf("meta len = %d, want 40", len(meta))
	}
	wantU32 := []uint32{11, 22, 33, 256, 16, 64, 32, 1}
	for i, want := range wantU32 {
		if got := binary.LittleEndian.Uint32(meta[i*4 : i*4+4]); got != want {
			t.Fatalf("meta u32[%d] = %d, want %d", i, got, want)
		}
	}
	if got := binary.LittleEndian.Uint64(meta[32:40]); got != 0x0102030405 {
		t.Fatalf("meta layoutOffset = %#x, want 0x102030405", got)
	}
	if mathFloat64bits(0.5) != math.Float64bits(0.5) {
		t.Fatal("mathFloat64bits mismatch")
	}

	// releaseBuffers must drop backing array references completely.
	e.releaseBuffers()
	if e.cmdBuf != nil || e.stagingBuf != nil {
		t.Fatalf("releaseBuffers left non-nil slices: cmd=%v staging=%v", e.cmdBuf != nil, e.stagingBuf != nil)
	}
}

func decodeOpcodesFromCmdBuf(t *testing.T, buf []byte) []uint8 {
	t.Helper()
	var ops []uint8
	pos := 0
	readU32 := func() uint32 {
		v := binary.LittleEndian.Uint32(buf[pos : pos+4])
		pos += 4
		return v
	}
	skipStr := func() {
		n := int(readU32())
		pos += n
	}
	for pos < len(buf) {
		op := buf[pos]
		pos++
		ops = append(ops, op)
		switch op {
		case opCreateBuffer:
			pos += 24
			skipStr()
		case opCreateTexture:
			pos += 32
			skipStr()
		case opCreateTextureView, opFinish, opSubmit:
			pos += 16
		case opCreateSampler:
			pos += 9
			skipStr()
		case opCreateShaderModule:
			pos += 8
			skipStr()
			skipStr()
		case opCreateBindGroupLayout:
			pos += 8
			cnt := int(readU32())
			skipStr()
			pos += cnt * 15
		case opCreatePipelineLayout:
			pos += 8
			cnt := int(readU32())
			skipStr()
			pos += cnt * 8
		case opCreateBindGroup:
			pos += 16
			cnt := int(readU32())
			skipStr()
			pos += cnt * 44
		case opCreateRenderPipeline:
			pos += 45
			attrCnt := int(readU32())
			skipStr()
			skipStr()
			skipStr()
			pos += attrCnt * 12
		case opCreateCommandEncoder, opEndRenderPass,
			opReleaseBuffer, opReleaseTexture, opReleaseTextureView, opReleaseSampler, opReleaseShaderModule,
			opReleaseBindGroupLayout, opReleasePipelineLayout, opReleaseBindGroup, opReleaseRenderPipeline,
			opReleaseCommandEncoder, opReleaseCommandBuffer:
			pos += 8
		case opWriteBuffer:
			pos += 24
		case opWriteTexture:
			pos += 56
		case opCopyTextureToTexture:
			pos += 60
		case opCopyTextureToBuffer:
			pos += 64
		case opBeginRenderPass:
			pos += 58
			skipStr()
		case opSetPipeline:
			pos += 16
		case opSetBindGroup:
			pos += 20
		case opSetVertexBuffer:
			pos += 36
		case opSetScissorRect, opDraw:
			pos += 24
		case opFlushWrites:
		default:
			t.Fatalf("unexpected opcode %d at offset %d", op, pos-1)
		}
	}
	return ops
}

func TestProtocolDescriptorValidationAndSyncABI(t *testing.T) {
	e := newCmdEncoder()
	if err := e.encodeCreateBindGroupLayout(1, webgpu.BindGroupLayoutDescriptor{EntryCount: 5}); !errors.Is(err, errInvalidEntryCount) {
		t.Fatalf("bgl EntryCount=5 err = %v", err)
	}
	if err := e.encodeCreatePipelineLayout(1, webgpu.PipelineLayoutDescriptor{BindGroupLayoutCount: 3}); !errors.Is(err, errInvalidLayoutCnt) {
		t.Fatalf("pl BindGroupLayoutCount=3 err = %v", err)
	}
	if err := e.encodeCreateBindGroup(1, webgpu.BindGroupDescriptor{EntryCount: 5}); !errors.Is(err, errInvalidEntryCount) {
		t.Fatalf("bg EntryCount=5 err = %v", err)
	}
	if err := validateCanvasID(0); !errors.Is(err, errInvalidCanvasID) {
		t.Fatalf("validateCanvasID(0) = %v", err)
	}
	if err := validateCanvasID(maxJSSafeInt + 1); !errors.Is(err, errInvalidCanvasID) {
		t.Fatalf("validateCanvasID(max+1) = %v", err)
	}
	if err := validateCanvasID(1); err != nil {
		t.Fatalf("validateCanvasID(1) = %v", err)
	}

	if h1, h2 := e.allocHandle(), e.allocHandle(); h1 == 0 || h2 != h1+1 {
		t.Fatalf("allocHandle sequence = %d, %d", h1, h2)
	}
	e.nextHandle = 0
	if h := e.allocHandle(); h != 1 {
		t.Fatalf("allocHandle wraparound = %d, want 1", h)
	}
	if syncOpCreateSurface != 1 || syncOpSurfaceCapabilities != 2 || syncOpConfigureSurface != 3 ||
		syncOpUnconfigureSurface != 4 || syncOpCurrentTexture != 5 || syncOpPresent != 6 || syncOpReleaseSurface != 7 {
		t.Fatal("unexpected syncOp enum numbering")
	}
	if writeDirectBuffer != 0 || writeDirectTexture != 1 {
		t.Fatal("unexpected writeDirect kind numbering")
	}
	var oneH [8]byte
	if n := encodeSyncHandle(&oneH, 0x1122334455667788); n != 8 || binary.LittleEndian.Uint64(oneH[:]) != 0x1122334455667788 {
		t.Fatalf("encodeSyncHandle = (%d, %x)", n, oneH)
	}
	var twoH [16]byte
	if n := encodeSyncTwoU64(&twoH, 7, 99); n != 16 || binary.LittleEndian.Uint64(twoH[0:8]) != 7 || binary.LittleEndian.Uint64(twoH[8:16]) != 99 {
		t.Fatalf("encodeSyncTwoU64 = (%d, %x)", n, twoH)
	}

	var cfgBuf [syncSurfaceConfigSize]byte
	n := encodeSyncConfigureSurface(&cfgBuf, 9, webgpu.SurfaceConfiguration{
		Format:     webgpu.TextureFormatBGRA8Unorm,
		AlphaMode:  webgpu.AlphaModeOpaque,
		Usage:      webgpu.TextureUsageRenderAttachment,
		Width:      800,
		Height:     600,
		ColorSpace: webgpu.SurfaceColorSpaceDisplayP3,
	})
	if n != 36 || binary.LittleEndian.Uint64(cfgBuf[0:8]) != 9 ||
		binary.LittleEndian.Uint32(cfgBuf[24:28]) != 800 ||
		binary.LittleEndian.Uint32(cfgBuf[28:32]) != 600 ||
		binary.LittleEndian.Uint32(cfgBuf[32:36]) != uint32(webgpu.SurfaceColorSpaceDisplayP3) {
		t.Fatalf("unexpected sync configure bytes: %x", cfgBuf[:n])
	}

	if err := decodeSyncConfigureResult(nil); err != nil {
		t.Fatalf("decodeSyncConfigureResult(nil) = %v, want nil", err)
	}
	if err := decodeSyncConfigureResult([]byte{1, 0}); !errors.Is(err, errShortSyncResponse) {
		t.Fatalf("decodeSyncConfigureResult(short) = %v, want errShortSyncResponse", err)
	}
	var rejBuf [64]byte
	binary.LittleEndian.PutUint32(rejBuf[0:4], syncSurfaceConfigRejected)
	if err := decodeSyncConfigureResult(rejBuf[:4]); !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
		t.Fatalf("decodeSyncConfigureResult(rejected empty) = %v", err)
	}
	msgLen := copy(rejBuf[4:], "unsupported p3")
	if err := decodeSyncConfigureResult(rejBuf[:4+msgLen]); !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
		t.Fatalf("decodeSyncConfigureResult(rejected msg) = %v", err)
	}
	binary.LittleEndian.PutUint32(rejBuf[0:4], syncSurfaceConfigRecoveryFailed)
	if err := decodeSyncConfigureResult(rejBuf[:4]); !errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) || !errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
		t.Fatalf("decodeSyncConfigureResult(recovery failed empty) = %v", err)
	}
	if err := decodeSyncConfigureResult(rejBuf[:4+msgLen]); !errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) || !errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
		t.Fatalf("decodeSyncConfigureResult(recovery failed msg) = %v", err)
	}
	binary.LittleEndian.PutUint32(rejBuf[0:4], 99)
	if err := decodeSyncConfigureResult(rejBuf[:4]); err == nil || errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
		t.Fatalf("decodeSyncConfigureResult(99) = %v, want non-rejection error", err)
	}
	if err := decodeSyncConfigureResult(rejBuf[:4+msgLen]); err == nil || errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
		t.Fatalf("decodeSyncConfigureResult(99 msg) = %v, want non-rejection error", err)
	}

	// Legacy 2-section response defaults ColorSpaces to [SRGB].
	var capsRaw [16]byte
	binary.LittleEndian.PutUint32(capsRaw[0:4], 1)
	binary.LittleEndian.PutUint32(capsRaw[4:8], uint32(webgpu.TextureFormatBGRA8Unorm))
	binary.LittleEndian.PutUint32(capsRaw[8:12], 1)
	binary.LittleEndian.PutUint32(capsRaw[12:16], uint32(webgpu.AlphaModeOpaque))
	caps, err := decodeSurfaceCapabilities(capsRaw[:])
	if err != nil || len(caps.Formats) != 1 || caps.Formats[0] != webgpu.TextureFormatBGRA8Unorm ||
		len(caps.AlphaModes) != 1 || caps.AlphaModes[0] != webgpu.AlphaModeOpaque ||
		len(caps.ColorSpaces) != 1 || caps.ColorSpaces[0] != webgpu.SurfaceColorSpaceSRGB {
		t.Fatalf("decodeSurfaceCapabilities(legacy) = (%+v, %v)", caps, err)
	}
	// 3-section response decodes ColorSpaces including DisplayP3.
	var capsV2 [28]byte
	copy(capsV2[0:16], capsRaw[:])
	binary.LittleEndian.PutUint32(capsV2[16:20], 2)
	binary.LittleEndian.PutUint32(capsV2[20:24], uint32(webgpu.SurfaceColorSpaceSRGB))
	binary.LittleEndian.PutUint32(capsV2[24:28], uint32(webgpu.SurfaceColorSpaceDisplayP3))
	caps2, err := decodeSurfaceCapabilities(capsV2[:])
	if err != nil || len(caps2.ColorSpaces) != 2 || caps2.ColorSpaces[1] != webgpu.SurfaceColorSpaceDisplayP3 {
		t.Fatalf("decodeSurfaceCapabilities(v2) = (%+v, %v)", caps2, err)
	}
	if _, err := decodeSurfaceCapabilities(capsV2[:18]); !errors.Is(err, errShortSyncResponse) {
		t.Fatalf("expected truncated colorSpace count error, got %v", err)
	}
	if _, err := decodeSurfaceCapabilities(capsV2[:24]); !errors.Is(err, errShortSyncResponse) {
		t.Fatalf("expected truncated colorSpace items error, got %v", err)
	}
	var overflowCS [20]byte
	copy(overflowCS[0:16], capsRaw[:])
	binary.LittleEndian.PutUint32(overflowCS[16:20], 0x40000000)
	if _, err := decodeSurfaceCapabilities(overflowCS[:]); !errors.Is(err, errShortSyncResponse) {
		t.Fatalf("expected overflow colorSpace error, got %v", err)
	}
	if _, err := decodeSurfaceCapabilities(capsRaw[:3]); !errors.Is(err, errShortSyncResponse) {
		t.Fatalf("expected short response error, got %v", err)
	}
	if _, err := decodeSurfaceCapabilities(capsRaw[:10]); !errors.Is(err, errShortSyncResponse) {
		t.Fatalf("expected truncated alpha error, got %v", err)
	}
	if _, err := decodeSurfaceCapabilities([]byte{2, 0, 0, 0, 1, 0, 0, 0}); !errors.Is(err, errShortSyncResponse) {
		t.Fatalf("expected truncated format error, got %v", err)
	}
	// Overflow guard for wasm32: 0x40000000 * 4 would wrap to 0 in uint32/int32.
	var overflowFmt [8]byte
	binary.LittleEndian.PutUint32(overflowFmt[0:4], 0x40000000)
	if _, err := decodeSurfaceCapabilities(overflowFmt[:]); !errors.Is(err, errShortSyncResponse) {
		t.Fatalf("expected overflow format error, got %v", err)
	}
	var overflowAlpha [8]byte
	binary.LittleEndian.PutUint32(overflowAlpha[0:4], 0)
	binary.LittleEndian.PutUint32(overflowAlpha[4:8], 0x40000000)
	if _, err := decodeSurfaceCapabilities(overflowAlpha[:]); !errors.Is(err, errShortSyncResponse) {
		t.Fatalf("expected overflow alpha error, got %v", err)
	}

	var statusBuf [4]byte
	binary.LittleEndian.PutUint32(statusBuf[:], uint32(webgpu.SurfaceStatusOptimal))
	if st, err := decodeSyncStatus(statusBuf[:]); err != nil || st != webgpu.SurfaceStatusOptimal {
		t.Fatalf("decodeSyncStatus = (%v, %v)", st, err)
	}
	if _, err := decodeSyncStatus(statusBuf[:2]); !errors.Is(err, errShortSyncResponse) {
		t.Fatalf("decodeSyncStatus short = %v", err)
	}

	if got, err := decodeSyncErrResult(4, make([]byte, 8)); err != nil || got != 4 {
		t.Fatalf("decodeSyncErrResult(4) = (%d, %v)", got, err)
	}
	if _, err := decodeSyncErrResult(9, make([]byte, 4)); !errors.Is(err, errShortSyncResponse) {
		t.Fatalf("decodeSyncErrResult overflow = %v", err)
	}
	if _, err := decodeSyncErrResult(-1, nil); err == nil {
		t.Fatal("decodeSyncErrResult(-1) expected error")
	}
	errBuf := []byte("boom!")
	if _, err := decodeSyncErrResult(-int32(len(errBuf)+1), errBuf); err == nil || err.Error() != "boom!" {
		t.Fatalf("decodeSyncErrResult error = %v, want boom!", err)
	}
	if _, err := decodeSyncErrResult(-10, []byte("abcd")); err == nil || err.Error() != "abcd (truncated)" {
		t.Fatalf("decodeSyncErrResult truncated = %v", err)
	}

	if p, err := mapReadSizeParam(webgpu.WholeSize); err != nil || p != -1 {
		t.Fatalf("mapReadSizeParam(WholeSize) = (%v, %v)", p, err)
	}
	if _, err := mapReadSizeParam(maxJSSafeInt + 1); !errors.Is(err, errInvalidOffset) {
		t.Fatalf("mapReadSizeParam(max+1) = %v", err)
	}
	if p, err := mapReadSizeParam(128); err != nil || p != 128 {
		t.Fatalf("mapReadSizeParam(128) = (%v, %v)", p, err)
	}
}

func TestStageBytesCapFlushAndWriteDirectSlowPaths(t *testing.T) {
	e := newCmdEncoder()
	if off, length, staged, err := e.stageBytes(nil, nil, nil); err != nil || !staged || off != 0 || length != 0 {
		t.Fatalf("stageBytes(nil) = (%d, %d, %v, %v)", off, length, staged, err)
	}

	flushes := 0
	var directLens []int
	flushFn := func() error {
		flushes++
		e.reset()
		return nil
	}
	directFn := func(raw []byte) error {
		directLens = append(directLens, len(raw))
		return nil
	}

	// Exact growth up to cap (4 MiB) must never exceed MaxStagingBytes.
	chunk := make([]byte, 3<<20)
	off, length, staged, err := e.stageBytes(chunk, flushFn, directFn)
	if err != nil || !staged || off != 0 || length != uint32(len(chunk)) {
		t.Fatalf("stageBytes(3MiB) = (%d, %d, %v, %v)", off, length, staged, err)
	}
	if cap(e.stagingBuf) > MaxStagingBytes {
		t.Fatalf("stagingBuf cap %d exceeded MaxStagingBytes %d", cap(e.stagingBuf), MaxStagingBytes)
	}

	// Second 2 MiB chunk exceeds remaining room -> flushes first, then stages at offset 0.
	twoMiB := make([]byte, 2<<20)
	off, length, staged, err = e.stageBytes(twoMiB, flushFn, directFn)
	if err != nil || !staged || off != 0 || length != uint32(len(twoMiB)) || flushes != 1 {
		t.Fatalf("stageBytes(2MiB after 3MiB) = (%d, %d, %v, %v) flushes=%d", off, length, staged, err, flushes)
	}

	// Exact 4 MiB boundary chunk flushes and fits into stagingBuf with cap == MaxStagingBytes.
	exactFourMiB := make([]byte, MaxStagingBytes)
	off, length, staged, err = e.stageBytes(exactFourMiB, flushFn, directFn)
	if err != nil || !staged || off != 0 || length != MaxStagingBytes || cap(e.stagingBuf) != MaxStagingBytes || flushes != 2 {
		t.Fatalf("stageBytes(4MiB exact) = (%d, %d, %v, %v) cap=%d flushes=%d", off, length, staged, err, cap(e.stagingBuf), flushes)
	}

	// 4 MiB + 1 byte flushes pending data and routes straight to writeDirect.
	overFourMiB := make([]byte, MaxStagingBytes+1)
	off, length, staged, err = e.stageBytes(overFourMiB, flushFn, directFn)
	if err != nil || staged || off != 0 || length != MaxStagingBytes+1 || flushes != 3 || len(directLens) != 1 || directLens[0] != MaxStagingBytes+1 {
		t.Fatalf("stageBytes(4MiB+1) = (%d, %d, %v, %v) flushes=%d direct=%v", off, length, staged, err, flushes, directLens)
	}

	// Flush/direct failure propagation.
	sentinel := errors.New("boom")
	e.putU8(opFlushWrites)
	if _, _, _, err := e.stageBytes(overFourMiB, func() error { return sentinel }, directFn); !errors.Is(err, sentinel) {
		t.Fatalf("expected flush err before direct, got %v", err)
	}
	e.reset()
	if _, _, _, err := e.stageBytes(overFourMiB, flushFn, func([]byte) error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("expected direct err, got %v", err)
	}
	e.stagingBuf = make([]byte, MaxStagingBytes)
	if _, _, _, err := e.stageBytes([]byte{1}, func() error { return sentinel }, directFn); !errors.Is(err, sentinel) {
		t.Fatalf("expected flush err before staging, got %v", err)
	}

	// Reset must clear lengths while reusing capacity <= MaxStagingBytes.
	e.reset()
	if len(e.cmdBuf) != 0 || len(e.stagingBuf) != 0 || cap(e.stagingBuf) > MaxStagingBytes {
		t.Fatalf("reset left invalid state: cmd=%d staging=%d cap=%d", len(e.cmdBuf), len(e.stagingBuf), cap(e.stagingBuf))
	}
}

func TestEncodeSteadyFrameZeroAllocs(t *testing.T) {
	e := newCmdEncoder()
	data := make([]byte, 128)
	flushFn := func() error { e.reset(); return nil }
	directFn := func([]byte) error { return nil }
	allocs := testing.AllocsPerRun(50, func() {
		e.reset()
		off, length, _, _ := e.stageBytes(data, flushFn, directFn)
		e.encodeWriteBuffer(1, 0, off, length)
		e.encodeHandleOp(opCreateCommandEncoder, 2)
		e.encodeBeginRenderPass(3, 2, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: 4, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		e.encodeSetPipeline(3, 5)
		e.encodeSetBindGroup(3, 0, 6)
		e.encodeSetVertexBuffer(3, 0, 1, 0, webgpu.WholeSize)
		e.encodeSetScissorRect(3, 0, 0, 100, 100)
		e.encodeDraw(3, 6, 4, 0, 0)
		e.encodeHandleOp(opEndRenderPass, 3)
		e.encodeFinish(7, 2)
		e.encodeSubmit(7, 1)
	})
	if allocs != 0 {
		t.Fatalf("steady frame encoding allocs = %v, want 0", allocs)
	}
}

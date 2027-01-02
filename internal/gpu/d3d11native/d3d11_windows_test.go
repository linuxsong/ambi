//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"golang.org/x/sys/windows"
)

func TestMain(m *testing.M) {
	if artDir := os.Getenv("AMBI_VM_ARTIFACTS"); artDir != "" {
		_ = os.MkdirAll(artDir, 0o755)
	}
	os.Exit(m.Run())
}

func openTestDevice(t *testing.T, hooks *testRuntimeHooks) (*Device, *OpenReport) {
	t.Helper()
	opts := OpenOptions{SuppressDiagnosticPrint: true}
	dev, rep, err := openWithOptionsHooks(opts, hooks)
	if err != nil {
		if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, ErrUnsupported) {
			if os.Getenv("AMBI_REQUIRE_GPU") == "1" || os.Getenv("AMBI_GUI_TESTS") == "1" {
				t.Fatalf("D3D11 required but OpenWithOptions failed: %v", err)
			}
			t.Skipf("D3D11 unavailable: %v", err)
		}
		t.Fatalf("openWithOptionsHooks failed: %v", err)
	}
	t.Cleanup(func() { dev.Close() })
	return dev, rep
}

func createQuadPipelineForFormat(t *testing.T, dev *Device, format webgpu.TextureFormat) webgpu.RenderPipeline {
	t.Helper()
	pipelineGo, err := os.ReadFile("../pipeline.go")
	if err != nil {
		t.Fatal(err)
	}
	const marker = "const shaderSource = `"
	start := bytes.Index(pipelineGo, []byte(marker))
	if start < 0 {
		t.Fatal("pipeline shader source marker not found")
	}
	start += len(marker)
	end := bytes.IndexByte(pipelineGo[start:], '`')
	if end < 0 {
		t.Fatal("pipeline shader source terminator not found")
	}
	shader := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: string(pipelineGo[start : start+end])})
	if shader == 0 {
		t.Fatalf("CreateShaderModule failed: %v", dev.Fault())
	}
	t.Cleanup(func() { dev.ReleaseShaderModule(shader) })
	bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	if bgl == 0 {
		t.Fatalf("CreateBindGroupLayout failed: %v", dev.Fault())
	}
	t.Cleanup(func() { dev.ReleaseBindGroupLayout(bgl) })
	layout := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
		BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl},
	})
	if layout == 0 {
		t.Fatalf("CreatePipelineLayout failed: %v", dev.Fault())
	}
	t.Cleanup(func() { dev.ReleasePipelineLayout(layout) })
	expect, ok := lookupPipelineExpectation("vs_quad", "fs_quad")
	if !ok {
		t.Fatal("quad pipeline expectation not found")
	}
	attrs := make([]webgpu.VertexAttribute, expect.attrCount)
	for i := range attrs {
		attrs[i] = webgpu.VertexAttribute{Offset: uint64(i * 16), ShaderLocation: uint32(i)}
	}
	pipeline := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Layout: layout, Module: shader, VertexEntry: "vs_quad", FragmentEntry: "fs_quad",
		ArrayStride: expect.stride, Attributes: attrs, Format: format,
		SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
	})
	if pipeline != 0 {
		t.Cleanup(func() { dev.ReleaseRenderPipeline(pipeline) })
	}
	return pipeline
}

func TestOpenFallbackFactory1AndMissingBlendableRejected(t *testing.T) {
	// Factory6 unavailable -> cleanly falls back to Factory1 EnumAdapters1.
	dev, rep := openTestDevice(t, &testRuntimeHooks{
		queryFactory6: func(_ uintptr) (uintptr, uint32) {
			return 0, 0x80004002 // E_NOINTERFACE
		},
	})
	if rep.AdapterEnumPath != "factory1_enum_adapters1" {
		t.Fatalf("AdapterEnumPath = %q, want factory1_enum_adapters1", rep.AdapterEnumPath)
	}
	if rep.Selected == nil || rep.MaxInFlight != 1 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if dev.AdapterInfo().Backend != webgpu.BackendD3D11 {
		t.Fatalf("Backend = %v, want D3D11", dev.AdapterInfo().Backend)
	}

	// Missing D3D11_FORMAT_SUPPORT_BLENDABLE must reject opening.
	_, badRep, err := openWithOptionsHooks(OpenOptions{SuppressDiagnosticPrint: true}, &testRuntimeHooks{
		checkFormatSupport: func(d3dDev uintptr, format uint32, support *uint32) uint32 {
			hr := devCheckFormatSupport(d3dDev, format, support)
			if format == dxgiFormatB8G8R8A8Unorm {
				*support &^= d3d11FmtSupBlendable
			}
			return hr
		},
	})
	if err == nil {
		t.Fatal("expected OpenWithOptions failure when BLENDABLE flag is absent")
	}
	if badRep == nil || len(badRep.FormatProbes) == 0 || badRep.FormatProbes[0].OK {
		t.Fatalf("expected failed BGRA8 format probe in report, got %+v", badRep)
	}
}

func TestRGBA16FloatDisplayProbe(t *testing.T) {
	for _, tc := range []struct {
		name            string
		support         uint32
		render, display bool
	}{
		{"display_only", d3d11FmtSupDisplay, false, false},
		{"offscreen", ^d3d11FmtSupDisplay, true, false},
		{"both", ^uint32(0), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dev, _ := openTestDevice(t, &testRuntimeHooks{
				checkFormatSupport: func(dev uintptr, format uint32, support *uint32) uint32 {
					if format == dxgiFormatR16G16B16A16Float {
						*support = tc.support
						return 0
					}
					return devCheckFormatSupport(dev, format, support)
				},
			})
			if dev.supportsRGBA16Float != tc.render || dev.supportsRGBA16FloatDisplay != tc.display {
				t.Fatalf("render=%v display=%v", dev.supportsRGBA16Float, dev.supportsRGBA16FloatDisplay)
			}
		})
	}
}

func TestOpenAllowsMissingRGBA16Float(t *testing.T) {
	dev, rep := openTestDevice(t, &testRuntimeHooks{
		checkFormatSupport: func(d3dDev uintptr, format uint32, support *uint32) uint32 {
			hr := devCheckFormatSupport(d3dDev, format, support)
			if format == dxgiFormatR16G16B16A16Float {
				*support = 0
			}
			return hr
		},
	})
	if dev.supportsRGBA16Float || formatProbe(rep.FormatProbes, dxgiFormatR16G16B16A16Float).OK {
		t.Fatal("missing RGBA16Float was reported as supported")
	}
	format, bpp, ok := dxgiFormatFor(webgpu.TextureFormatRGBA16Float)
	if !ok || format != 10 || bpp != 8 {
		t.Fatalf("dxgiFormatFor=(%d,%d,%v), want (10,8,true)", format, bpp, ok)
	}
	texture := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment,
		Size:   webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA16Float,
	})
	if texture != 0 || dev.Fault() != nil {
		t.Fatalf("unsupported RGBA16Float CreateTexture=(%d,%v), want non-destructive rejection", texture, dev.Fault())
	}
	byteTexture := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment,
		Size:   webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	if byteTexture == 0 || dev.Fault() != nil {
		t.Fatalf("8-bit texture after RGBA16Float rejection=(%d,%v)", byteTexture, dev.Fault())
	}
	dev.ReleaseTexture(byteTexture)
}

func TestOpenFailsWhenOptionalRGBA16FloatProbeLosesDevice(t *testing.T) {
	dev, _, err := openWithOptionsHooks(OpenOptions{SuppressDiagnosticPrint: true}, &testRuntimeHooks{
		checkFormatSupport: func(d3dDev uintptr, format uint32, support *uint32) uint32 {
			if format == dxgiFormatR16G16B16A16Float {
				return dxgiErrorDeviceRemoved
			}
			return devCheckFormatSupport(d3dDev, format, support)
		},
	})
	if dev != nil {
		dev.Close()
		t.Fatal("optional RGBA16Float device removal returned a device")
	}
	if err == nil || !strings.Contains(err.Error(), "CheckFormatSupport(RGBA16_FLOAT)") {
		t.Fatalf("optional RGBA16Float device removal error = %v", err)
	}
}

func TestOpenAllowsRGBA16FloatProbeEFailAndRejectsPipeline(t *testing.T) {
	dev, rep := openTestDevice(t, &testRuntimeHooks{
		checkFormatSupport: func(d3dDev uintptr, format uint32, support *uint32) uint32 {
			if format == dxgiFormatR16G16B16A16Float {
				return 0x80004005
			}
			return devCheckFormatSupport(d3dDev, format, support)
		},
	})
	if dev.supportsRGBA16Float || formatProbe(rep.FormatProbes, dxgiFormatR16G16B16A16Float).OK {
		t.Fatal("E_FAIL RGBA16Float probe was reported as supported")
	}
	if pipeline := createQuadPipelineForFormat(t, dev, webgpu.TextureFormatRGBA16Float); pipeline != 0 || dev.Fault() != nil {
		t.Fatalf("unsupported RGBA16Float pipeline=(%d,%v), want non-destructive rejection", pipeline, dev.Fault())
	}
	if pipeline := createQuadPipelineForFormat(t, dev, webgpu.TextureFormatRGBA8Unorm); pipeline == 0 || dev.Fault() != nil {
		t.Fatalf("8-bit pipeline after RGBA16Float rejection=(%d,%v)", pipeline, dev.Fault())
	}
}

func TestCreateBufferThreeWayDispatchWriteBufferAndSubmitZero(t *testing.T) {
	// Invalid usages, zero size, and > uint32 sizes must each fail cleanly on a fresh device.
	for _, tc := range []webgpu.BufferDescriptor{
		{Label: "zero_usage", Usage: 0, Size: 16},
		{Label: "zero_size", Usage: webgpu.BufferUsageUniform, Size: 0},
		{Label: "uniform_too_big", Usage: webgpu.BufferUsageUniform, Size: maxUniformBufferBytes + 16},
		{Label: "uniform_with_vertex", Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageVertex, Size: 16},
		{Label: "readback_with_vertex", Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageVertex, Size: 16},
		{Label: "readback_over_uint32", Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: uint64(math.MaxUint32) + 1},
		{Label: "readback_uint64_max", Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: math.MaxUint64},
		{Label: "default_over_uint32", Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: uint64(math.MaxUint32) + 1},
	} {
		t.Run("invalid_"+tc.Label, func(t *testing.T) {
			dev, _ := openTestDevice(t, nil)
			if h := dev.CreateBuffer(tc); h != 0 {
				t.Fatalf("CreateBuffer(%s) = %d, want 0", tc.Label, h)
			}
			if dev.Fault() == nil {
				t.Fatalf("expected Fault() after invalid CreateBuffer(%s)", tc.Label)
			}
		})
	}

	dev, _ := openTestDevice(t, nil)

	// UniformDynamic buffer with shadow update + partial write + zero-length no-op.
	uBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
		Label: "cb", Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 20,
	})
	if uBuf == 0 {
		t.Fatalf("CreateBuffer(uniform) failed: %v", dev.Fault())
	}
	defer dev.ReleaseBuffer(uBuf)
	initData := make([]byte, 16)
	binary.LittleEndian.PutUint32(initData[0:], 0x3F800000)
	dev.WriteBuffer(uBuf, 0, initData)
	// Partial write at offset 16 must preserve shadow[0:16].
	tail := []byte{1, 2, 3, 4}
	dev.WriteBuffer(uBuf, 16, tail)
	dev.WriteBuffer(uBuf, 0, nil) // valid zero-length no-op
	if !dev.immediatePending {
		t.Fatal("immediatePending must be true after WriteBuffer")
	}
	// Submit(0) must only Flush and MUST NOT clear immediatePending.
	dev.Submit(0)
	if !dev.immediatePending {
		t.Fatal("Submit(0) must preserve immediatePending")
	}
	// WaitIdle must advance fence and clear immediatePending.
	dev.WaitIdle()
	if dev.immediatePending || dev.CompletedSeq() == 0 {
		t.Fatalf("WaitIdle failed to flush fence: pending=%v completed=%d", dev.immediatePending, dev.CompletedSeq())
	}

	// Default buffer: pure CopyDestination (BindFlags=0), Vertex, Storage.
	for _, usage := range []webgpu.BufferUsage{
		webgpu.BufferUsageCopyDestination,
		webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination,
		webgpu.BufferUsageStorage | webgpu.BufferUsageCopyDestination,
	} {
		b := dev.CreateBuffer(webgpu.BufferDescriptor{Label: "def", Usage: usage, Size: 64})
		if b == 0 {
			t.Fatalf("CreateBuffer(usage=%#x) failed", usage)
		}
		dev.WriteBuffer(b, 4, []byte{9, 8, 7, 6})
		dev.ReleaseBuffer(b)
	}

	// ReadbackTicket must explicitly reject WriteBuffer (even for empty slice).
	t.Run("readback_rejects_write_buffer", func(t *testing.T) {
		rbDev, _ := openTestDevice(t, nil)
		rb := rbDev.CreateBuffer(webgpu.BufferDescriptor{
			Label: "rb", Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 256,
		})
		if rb == 0 {
			t.Fatal("CreateBuffer(readback) failed")
		}
		defer rbDev.ReleaseBuffer(rb)
		rbDev.WriteBuffer(rb, 0, nil)
		if rbDev.Fault() == nil {
			t.Fatal("WriteBuffer must reject ReadbackTicket even for empty data")
		}
	})
}

func TestWriteTextureThreeBranchesAndBounds(t *testing.T) {
	// Invalid calls: origin.Z != 0, RowsPerImage < Height, offset > len, insufficient data, depth > 1.
	badCases := []struct {
		name   string
		origin webgpu.Origin3D
		layout webgpu.TextureDataLayout
		size   webgpu.Extent3D
		data   []byte
	}{
		{"origin_z", webgpu.Origin3D{Z: 1}, webgpu.TextureDataLayout{BytesPerRow: 16}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}, make([]byte, 16)},
		{"depth_2", webgpu.Origin3D{}, webgpu.TextureDataLayout{BytesPerRow: 16}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 2}, make([]byte, 32)},
		{"rows_per_img", webgpu.Origin3D{}, webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 1}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1}, make([]byte, 32)},
		{"offset_oob", webgpu.Origin3D{}, webgpu.TextureDataLayout{Offset: 100, BytesPerRow: 16}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}, make([]byte, 16)},
		{"short_data", webgpu.Origin3D{}, webgpu.TextureDataLayout{BytesPerRow: 24}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1}, make([]byte, 30)},
	}
	for _, tc := range badCases {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			badDev, _ := openTestDevice(t, nil)
			badTex := badDev.CreateTexture(webgpu.TextureDescriptor{
				Label: "wt", Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
				Size: webgpu.Extent3D{Width: 4, Height: 3, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
			})
			defer badDev.ReleaseTexture(badTex)
			badDev.WriteTexture(webgpu.TextureCopy{Texture: badTex, Origin: tc.origin}, tc.data, tc.layout, tc.size)
			if badDev.Fault() == nil {
				t.Fatalf("WriteTexture(%s) should record fault", tc.name)
			}
		})
	}

	dev, _ := openTestDevice(t, nil)
	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Label: "wt", Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
		Size: webgpu.Extent3D{Width: 4, Height: 3, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	if tex == 0 {
		t.Fatalf("CreateTexture failed: %v", dev.Fault())
	}
	defer dev.ReleaseTexture(tex)

	readPixel := func(ox, oy, w, h uint32) []byte {
		bpr := uint32(256)
		rb := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: uint64(bpr * h),
		})
		defer dev.ReleaseBuffer(rb)
		enc := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(enc,
			webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: ox, Y: oy}},
			webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: bpr, RowsPerImage: h}},
			webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1})
		cmd := dev.Finish(enc)
		if cmd == 0 {
			t.Fatalf("Finish failed: %v", dev.Fault())
		}
		dev.Submit(cmd)
		var out []byte
		dev.MapRead(rb, 0, uint64(bpr*h), func(data []byte, err error) {
			if err != nil {
				t.Fatalf("MapRead failed: %v", err)
			}
			out = append([]byte(nil), data...)
		})
		return out
	}

	// Branch 1: single row (height == 1) with BytesPerRow=0.
	row1 := []byte{10, 20, 30, 255, 40, 50, 60, 255}
	dev.WriteTexture(webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: 1, Y: 0}}, row1, webgpu.TextureDataLayout{}, webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1})
	got1 := readPixel(1, 0, 2, 1)
	if !bytes.Equal(got1[:8], row1) {
		t.Fatalf("branch 1 mismatch: got %v want %v", got1[:8], row1)
	}

	// Branch 2: multi-row with full trailing padding (bpr=24, h=2, len=48).
	pad2 := make([]byte, 48)
	copy(pad2[0:8], []byte{1, 2, 3, 255, 4, 5, 6, 255})
	copy(pad2[24:32], []byte{7, 8, 9, 255, 11, 12, 13, 255})
	dev.WriteTexture(webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: 0, Y: 1}}, pad2, webgpu.TextureDataLayout{BytesPerRow: 24, RowsPerImage: 2}, webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1})
	got2 := readPixel(0, 1, 2, 2)
	if !bytes.Equal(got2[:8], pad2[0:8]) || !bytes.Equal(got2[256:264], pad2[24:32]) {
		t.Fatalf("branch 2 mismatch: row0=%v row1=%v", got2[:8], got2[256:264])
	}

	// Branch 3: multi-row with truncated final row (no trailing padding: bpr=24, h=2, len=32).
	trunc := make([]byte, 32)
	copy(trunc[0:8], []byte{21, 22, 23, 255, 24, 25, 26, 255})
	copy(trunc[24:32], []byte{31, 32, 33, 255, 34, 35, 36, 255})
	dev.WriteTexture(webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: 2, Y: 1}}, trunc, webgpu.TextureDataLayout{BytesPerRow: 24, RowsPerImage: 2}, webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1})
	got3 := readPixel(2, 1, 2, 2)
	if !bytes.Equal(got3[:8], trunc[0:8]) || !bytes.Equal(got3[256:264], trunc[24:32]) {
		t.Fatalf("branch 3 mismatch: row0=%v row1=%v", got3[:8], got3[256:264])
	}
}

func TestRecordingValidationMapReadReentryAndCloseAwaitingReads(t *testing.T) {
	dev, _ := openTestDevice(t, nil)
	rb := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 256,
	})
	if rb == 0 {
		t.Fatal("CreateBuffer(rb) failed")
	}

	// MapRead on stagingTex==0 must still link into Device.reading, return zeroed bytes,
	// reject re-entrant MapRead on same buffer, and defer finishCloseLocked until return.
	var gotZeros []byte
	var reentryErr error
	dev.MapRead(rb, 0, 12, func(data []byte, err error) {
		if err != nil {
			t.Fatalf("MapRead(stagingTex==0) err: %v", err)
		}
		gotZeros = append([]byte(nil), data...)
		if dev.reading == nil {
			t.Fatal("stagingTex==0 MapRead must be linked into Device.reading during callback")
		}
		dev.MapRead(rb, 0, 4, func(_ []byte, err error) {
			reentryErr = err
		})
		dev.Close()
		if deviceCloseState(dev.closeState.Load()) != deviceClosingAwaitingReads {
			t.Fatalf("closeState during active MapRead = %d, want ClosingAwaitingReads", dev.closeState.Load())
		}
	})
	if len(gotZeros) != 12 || !bytes.Equal(gotZeros, make([]byte, 12)) {
		t.Fatalf("expected 12 zero bytes, got %v", gotZeros)
	}
	if reentryErr == nil {
		t.Fatal("expected re-entrant MapRead error on same buffer")
	}
	if deviceCloseState(dev.closeState.Load()) != deviceClosed {
		t.Fatalf("closeState after callback return = %d, want Closed", dev.closeState.Load())
	}
}

func TestMapReadUnpackNonZeroOffsetAndCopyValidation(t *testing.T) {
	// Unaligned CopyTextureToBuffer must fail at recording time and return CommandBuffer 0.
	t.Run("unaligned_bpr", func(t *testing.T) {
		badDev, _ := openTestDevice(t, nil)
		badTex := badDev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer badDev.ReleaseTexture(badTex)
		badRB := badDev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 1024})
		defer badDev.ReleaseBuffer(badRB)
		badEnc := badDev.CreateCommandEncoder()
		badDev.CopyTextureToBuffer(badEnc,
			webgpu.TextureCopy{Texture: badTex},
			webgpu.BufferCopy{Buffer: badRB, Layout: webgpu.TextureDataLayout{BytesPerRow: 128}},
			webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
		if badDev.Finish(badEnc) != 0 {
			t.Fatal("expected Finish()==0 for unaligned BytesPerRow")
		}
		if badDev.Fault() == nil {
			t.Fatal("expected Fault() for unaligned BytesPerRow")
		}
	})

	// Multiple CopyTextureToBuffer calls on one encoder are now supported in Stage 1B.
	t.Run("multi_copy_per_encoder_allowed", func(t *testing.T) {
		mDev, _ := openTestDevice(t, nil)
		mTex := mDev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer mDev.ReleaseTexture(mTex)
		mRB := mDev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 1024})
		defer mDev.ReleaseBuffer(mRB)
		mEnc := mDev.CreateCommandEncoder()
		mDev.CopyTextureToBuffer(mEnc,
			webgpu.TextureCopy{Texture: mTex, Origin: webgpu.Origin3D{X: 0, Y: 0}},
			webgpu.BufferCopy{Buffer: mRB, Layout: webgpu.TextureDataLayout{Offset: 0, BytesPerRow: 256}},
			webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1})
		mDev.CopyTextureToBuffer(mEnc,
			webgpu.TextureCopy{Texture: mTex, Origin: webgpu.Origin3D{X: 2, Y: 1}},
			webgpu.BufferCopy{Buffer: mRB, Layout: webgpu.TextureDataLayout{Offset: 256, BytesPerRow: 256}},
			webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1})
		cb := mDev.Finish(mEnc)
		if cb == 0 {
			t.Fatalf("expected multi CopyTextureToBuffer Finish()!=0, got fault=%v", mDev.Fault())
		}
		mDev.ReleaseCommandBuffer(cb)
	})

	dev, _ := openTestDevice(t, nil)
	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
		Size:  webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer dev.ReleaseTexture(tex)
	pixels := make([]byte, 4*2*4)
	for i := range pixels {
		pixels[i] = byte(i + 1)
	}
	dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, pixels, webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 2}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})

	rb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 1024})
	defer dev.ReleaseBuffer(rb)

	// Non-zero dstOffset forces unpack path + scratch buffer and preserves pixel order.
	enc := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{Offset: 16, BytesPerRow: 256, RowsPerImage: 2}},
		webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
	cmd := dev.Finish(enc)
	if cmd == 0 {
		t.Fatalf("Finish failed: %v", dev.Fault())
	}
	dev.Submit(cmd)

	// Nested MapRead across two buffers exercises readbackScratchInUse fallback slice.
	rb2 := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 512})
	defer dev.ReleaseBuffer(rb2)
	enc2 := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(enc2,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: rb2, Layout: webgpu.TextureDataLayout{Offset: 8, BytesPerRow: 256, RowsPerImage: 2}},
		webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
	cmd2 := dev.Finish(enc2)
	dev.Submit(cmd2)

	var got1, got2 []byte
	dev.MapRead(rb, 16, 256+16, func(data []byte, err error) {
		if err != nil {
			t.Fatalf("outer MapRead failed: %v", err)
		}
		dev.MapRead(rb2, 8, 256+16, func(d2 []byte, err2 error) {
			if err2 != nil {
				t.Fatalf("nested MapRead failed: %v", err2)
			}
			got2 = append([]byte(nil), d2...)
		})
		got1 = append([]byte(nil), data...)
	})
	if !bytes.Equal(got1[:16], pixels[:16]) || !bytes.Equal(got1[256:272], pixels[16:32]) {
		t.Fatalf("outer unpack mismatch: row0=%v row1=%v", got1[:16], got1[256:272])
	}
	if !bytes.Equal(got2[:16], pixels[:16]) || !bytes.Equal(got2[256:272], pixels[16:32]) {
		t.Fatalf("nested unpack mismatch: row0=%v row1=%v", got2[:16], got2[256:272])
	}
}

func TestFenceErrorClassificationSeamHooks(t *testing.T) {
	cases := []struct {
		name              string
		hooks             testRuntimeHooks
		asyncWaiter       bool
		wantLost          bool
		wantWaiterFaulted bool
	}{
		{
			name: "signal_oom_fault_only",
			hooks: testRuntimeHooks{
				fenceSignal: func(_, _ uintptr, _ uint64) uint32 { return hrOutOfMemory },
			},
			wantLost: false,
		},
		{
			name: "signal_device_removed_lost",
			hooks: testRuntimeHooks{
				fenceSignal:      func(_, _ uintptr, _ uint64) uint32 { return dxgiErrorDeviceRemoved },
				getRemovedReason: func(_ uintptr) uint32 { return dxgiErrorDeviceReset },
			},
			wantLost: true,
		},
		{
			name: "set_event_oom_fault_only",
			hooks: testRuntimeHooks{
				fenceSetEvent: func(_ uintptr, _ uint64, _ uintptr) uint32 { return hrOutOfMemory },
			},
			asyncWaiter:       true,
			wantLost:          false,
			wantWaiterFaulted: true,
		},
		{
			name: "set_event_removed_lost",
			hooks: testRuntimeHooks{
				fenceSetEvent:    func(_ uintptr, _ uint64, _ uintptr) uint32 { return dxgiErrorDeviceHung },
				getRemovedReason: func(_ uintptr) uint32 { return dxgiErrorDeviceHung },
			},
			asyncWaiter: true,
			wantLost:    true,
		},
		{
			name: "wait_non_object0_fault_only",
			hooks: testRuntimeHooks{
				waitForMultiple: func(_ []windows.Handle, _ uint32) (uint32, error) { return 0x102, nil }, // WAIT_TIMEOUT
			},
			asyncWaiter:       true,
			wantLost:          false,
			wantWaiterFaulted: true,
		},
		{
			name: "completed_uint64_max_lost",
			hooks: testRuntimeHooks{
				fenceCompleted:   func(_ uintptr) uint64 { return math.MaxUint64 },
				getRemovedReason: func(_ uintptr) uint32 { return dxgiErrorDriverIntern },
			},
			asyncWaiter: true,
			wantLost:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dev, _ := openTestDevice(t, &tc.hooks)
			if tc.asyncWaiter {
				enc := dev.CreateCommandEncoder()
				cmd := dev.Finish(enc)
				dev.Submit(cmd)
				dev.ReleaseCommandBuffer(cmd)
				dev.WaitIdle()
				dev.waiter.waiterWG.Wait()
			} else {
				dev.mu.Lock()
				_, _, err := dev.signalFenceAsyncLocked()
				dev.mu.Unlock()
				if err == nil {
					t.Fatal("expected error from injected fence fault")
				}
			}
			if dev.DeviceLost() != tc.wantLost {
				t.Fatalf("DeviceLost() = %v, want %v (fault=%v)", dev.DeviceLost(), tc.wantLost, dev.Fault())
			}
			if dev.waiter.waiterFaulted.Load() != tc.wantWaiterFaulted {
				t.Fatalf("waiterFaulted = %v, want %v (fault=%v)", dev.waiter.waiterFaulted.Load(), tc.wantWaiterFaulted, dev.Fault())
			}
			if dev.Fault() == nil {
				t.Fatal("expected Fault() to be latched")
			}
		})
	}
}

func TestVertexBufferDirtyKeyAndRecordingZeroCountValidation(t *testing.T) {
	dev, _ := openTestDevice(t, nil)
	rt := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:  webgpu.Extent3D{Width: 16, Height: 16, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm,
	})
	rtView := dev.CreateTextureView(rt)
	defer dev.ReleaseTextureView(rtView)
	defer dev.ReleaseTexture(rt)

	// [P1-8] Test invalid SetScissorRect and zero-count Draw without pipeline on separate devices/encoders.
	t.Run("invalid_scissor", func(t *testing.T) {
		sDev, _ := openTestDevice(t, nil)
		sRT := sDev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 16, Height: 16, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm,
		})
		sView := sDev.CreateTextureView(sRT)
		defer sDev.ReleaseTextureView(sView)
		defer sDev.ReleaseTexture(sRT)
		enc := sDev.CreateCommandEncoder()
		pass := sDev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: sView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		sDev.SetScissorRect(pass, 10, 10, 10, 10) // exceeds 16x16
		sDev.EndRenderPass(pass)
		if sDev.Finish(enc) != 0 {
			t.Fatal("expected Finish()==0 when SetScissorRect exceeds render target")
		}
		if sDev.Fault() == nil {
			t.Fatal("expected Fault() after invalid SetScissorRect")
		}
	})
	t.Run("zero_count_draw_without_pipeline", func(t *testing.T) {
		dDev, _ := openTestDevice(t, nil)
		dRT := dDev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 16, Height: 16, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm,
		})
		dView := dDev.CreateTextureView(dRT)
		defer dDev.ReleaseTextureView(dView)
		defer dDev.ReleaseTexture(dRT)
		enc := dDev.CreateCommandEncoder()
		pass := dDev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: dView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		// Draw without pipeline with zero counts MUST STILL fail validation first.
		dDev.Draw(pass, 0, 0, 0, 0)
		dDev.EndRenderPass(pass)
		if dDev.Finish(enc) != 0 {
			t.Fatal("expected Finish()==0 when Draw without pipeline fails validation before zero-count early exit")
		}
		if dDev.Fault() == nil {
			t.Fatal("expected Fault() after Draw without pipeline")
		}
	})

	// Verify zero-alloc steady-state COM wrapper call (comVtableFn + syscall.SyscallN).
	// Under -cover -gcflags=all=-d=checkptr=2 instrumentation, checkptr=2 forces &addr
	// in foreignPtr onto the heap (2 allocs/op), so assert 0 allocs/op on uninstrumented runs.
	allocs := testing.AllocsPerRun(20, func() {
		_ = devGetFeatureLevel(dev.d3dDev)
	})
	if testing.CoverMode() == "" && allocs != 0 {
		t.Fatalf("devGetFeatureLevel allocated %v times/op, want 0", allocs)
	}
	t.Logf("devGetFeatureLevel allocs/op=%v (coverMode=%q)", allocs, testing.CoverMode())
	var dummy uint32
	_ = unsafe.Sizeof(dummy)
}

func TestMapReadDirectBorrowAndDrawZeroCountVBOffset(t *testing.T) {
	dev, _ := openTestDevice(t, nil)

	// 1. Hit MapRead directOK path: dstOffset==0, height==1, offset+size <= stagingRowPitch*height.
	srcTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
		Size:  webgpu.Extent3D{Width: 64, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer dev.ReleaseTexture(srcTex)
	wantRow := make([]byte, 256)
	for i := range wantRow {
		wantRow[i] = byte(i)
	}
	dev.WriteTexture(webgpu.TextureCopy{Texture: srcTex}, wantRow, webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 1}, webgpu.Extent3D{Width: 64, Height: 1, DepthOrArrayLayers: 1})
	rb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 256})
	defer dev.ReleaseBuffer(rb)
	copyEnc := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(copyEnc,
		webgpu.TextureCopy{Texture: srcTex},
		webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{Offset: 0, BytesPerRow: 256, RowsPerImage: 1}},
		webgpu.Extent3D{Width: 64, Height: 1, DepthOrArrayLayers: 1})
	copyCmd := dev.Finish(copyEnc)
	if copyCmd == 0 {
		t.Fatalf("copy Finish failed: %v", dev.Fault())
	}
	dev.Submit(copyCmd)
	var gotRow []byte
	dev.MapRead(rb, 0, 256, func(data []byte, err error) {
		if err != nil {
			t.Fatalf("direct MapRead failed: %v", err)
		}
		gotRow = append([]byte(nil), data...)
	})
	if !bytes.Equal(gotRow, wantRow) {
		t.Fatalf("direct MapRead mismatch")
	}

	// [DE-1][P2-2] Non-256B-aligned multi-row width (3x2 RGBA8 -> rowBytes=12, bpr=256)
	// must take the unpack path and keep trailing padding zeroed even when the staging
	// backing memory is actively poisoned with 0xCC (via VirtualAlloc copy, never writing
	// into D3D11's possibly read-only MAP_READ pages).
	t.Run("narrow_unpack_poisoned_padding", func(t *testing.T) {
		var poisonPage uintptr
		poisoned := false
		t.Cleanup(func() {
			if poisonPage != 0 {
				_ = windows.VirtualFree(poisonPage, 0, windows.MEM_RELEASE)
				poisonPage = 0
			}
		})
		narrowDev, _ := openTestDevice(t, &testRuntimeHooks{
			mapResource: func(ctx, res uintptr, subres, mapType, mapFlags uint32, mapped *d3d11MappedSubresource) uint32 {
				hr := ctxMap(ctx, res, subres, mapType, mapFlags, mapped)
				if int32(hr) < 0 || mapped.PData == 0 {
					return hr
				}
				const rows = 2
				const rowBytes = 12
				total := uintptr(mapped.RowPitch) * rows
				page, err := windows.VirtualAlloc(0, total, windows.MEM_COMMIT|windows.MEM_RESERVE, windows.PAGE_READWRITE)
				if err != nil {
					t.Fatalf("VirtualAlloc(%d): %v", total, err)
				}
				poisonPage = page
				dst := unsafe.Slice((*byte)(foreignPtr(page)), int(total))
				for i := range dst {
					dst[i] = 0xCC
				}
				src := unsafe.Slice((*byte)(foreignPtr(mapped.PData)), int(total))
				for r := range rows {
					off := r * int(mapped.RowPitch)
					copy(dst[off:off+rowBytes], src[off:off+rowBytes])
				}
				mapped.PData = page
				poisoned = true
				return hr
			},
			unmapResource: func(ctx, res uintptr, subres uint32) {
				ctxUnmap(ctx, res, subres)
				if poisonPage != 0 {
					_ = windows.VirtualFree(poisonPage, 0, windows.MEM_RELEASE)
					poisonPage = 0
				}
			},
		})
		narrowTex := narrowDev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 3, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer narrowDev.ReleaseTexture(narrowTex)
		narrowPx := make([]byte, 24)
		for i := range narrowPx {
			narrowPx[i] = byte(0xA0 + i)
		}
		narrowDev.WriteTexture(webgpu.TextureCopy{Texture: narrowTex}, narrowPx, webgpu.TextureDataLayout{BytesPerRow: 12, RowsPerImage: 2}, webgpu.Extent3D{Width: 3, Height: 2, DepthOrArrayLayers: 1})
		narrowRB := narrowDev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 512})
		defer narrowDev.ReleaseBuffer(narrowRB)
		narrowEnc := narrowDev.CreateCommandEncoder()
		narrowDev.CopyTextureToBuffer(narrowEnc,
			webgpu.TextureCopy{Texture: narrowTex},
			webgpu.BufferCopy{Buffer: narrowRB, Layout: webgpu.TextureDataLayout{Offset: 0, BytesPerRow: 256, RowsPerImage: 2}},
			webgpu.Extent3D{Width: 3, Height: 2, DepthOrArrayLayers: 1})
		narrowCmd := narrowDev.Finish(narrowEnc)
		if narrowCmd == 0 {
			t.Fatalf("narrow Finish failed: %v", narrowDev.Fault())
		}
		narrowDev.Submit(narrowCmd)
		var narrowGot []byte
		narrowDev.MapRead(narrowRB, 0, 512, func(data []byte, err error) {
			if err != nil {
				t.Fatalf("narrow MapRead failed: %v", err)
			}
			narrowGot = append([]byte(nil), data...)
		})
		if !poisoned {
			t.Fatal("DE-1: mapResource hook did not poison staging padding")
		}
		if !bytes.Equal(narrowGot[:12], narrowPx[:12]) || !bytes.Equal(narrowGot[256:268], narrowPx[12:24]) {
			t.Fatalf("narrow MapRead pixel mismatch: row0=%v row1=%v", narrowGot[:12], narrowGot[256:268])
		}
		zeros244 := make([]byte, 244)
		if !bytes.Equal(narrowGot[12:256], zeros244) || !bytes.Equal(narrowGot[268:512], zeros244) {
			t.Fatal("DE-1: narrow MapRead leaked non-zero bytes in trailing row padding")
		}
	})

	// 2. Build quad pipeline via internal helper to hit valid Draw zero-count early exit
	// and real replayRenderPassLocked / flushDrawState VB offset dirty-key switching on arm64 too.
	bgl0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	defer dev.ReleaseBindGroupLayout(bgl0)
	plHandle := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
		BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0},
	})
	defer dev.ReleasePipelineLayout(plHandle)
	expect, ok := lookupPipelineExpectation("vs_quad", "fs_quad")
	if !ok {
		t.Fatal("missing vs_quad/fs_quad expectation")
	}
	attrs := make([]webgpu.VertexAttribute, expect.attrCount)
	for i := range attrs {
		attrs[i] = webgpu.VertexAttribute{Offset: uint64(i * 16), ShaderLocation: uint32(i)}
	}
	dev.mu.Lock()
	pl, _ := dev.lookupPipelineLayoutLocked(plHandle)
	pipeHandle := dev.buildPipelineLocked(webgpu.RenderPipelineDescriptor{
		Label: "quad", Layout: plHandle, VertexEntry: "vs_quad", FragmentEntry: "fs_quad",
		ArrayStride: expect.stride, Attributes: attrs,
		Format: webgpu.TextureFormatBGRA8Unorm, SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
	}, expect, pl)
	dev.mu.Unlock()
	if pipeHandle == 0 {
		t.Fatalf("buildPipelineLocked(quad) failed: %v", dev.Fault())
	}
	defer dev.ReleaseRenderPipeline(pipeHandle)

	vp := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
	defer dev.ReleaseBuffer(vp)
	var vpBytes [16]byte
	binary.LittleEndian.PutUint32(vpBytes[0:4], math.Float32bits(16))
	binary.LittleEndian.PutUint32(vpBytes[4:8], math.Float32bits(16))
	dev.WriteBuffer(vp, 0, vpBytes[:])

	mask := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopyDestination,
		Size:  webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA32Float,
	})
	defer dev.ReleaseTexture(mask)
	maskView := dev.CreateTextureView(mask)
	defer dev.ReleaseTextureView(maskView)
	bg0 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl0, EntryCount: 2,
		Entries: [4]webgpu.BindGroupEntry{
			{Binding: 0, Buffer: vp, Size: webgpu.WholeSize},
			{Binding: 1, TextureView: maskView},
		},
	})
	defer dev.ReleaseBindGroup(bg0)

	vb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 192})
	defer dev.ReleaseBuffer(vb)
	inst := make([]byte, 192)
	binary.LittleEndian.PutUint32(inst[8:12], math.Float32bits(8))
	binary.LittleEndian.PutUint32(inst[12:16], math.Float32bits(8))
	binary.LittleEndian.PutUint32(inst[16:20], math.Float32bits(1))
	binary.LittleEndian.PutUint32(inst[28:32], math.Float32bits(1))
	binary.LittleEndian.PutUint32(inst[68:72], math.Float32bits(-1))
	copy(inst[96:], inst[:96])
	dev.WriteBuffer(vb, 0, inst)

	rt := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:  webgpu.Extent3D{Width: 16, Height: 16, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm,
	})
	defer dev.ReleaseTexture(rt)
	rtView := dev.CreateTextureView(rt)
	defer dev.ReleaseTextureView(rtView)

	enc := dev.CreateCommandEncoder()
	pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
	})
	dev.SetPipeline(pass, pipeHandle)
	dev.SetBindGroup(pass, 0, bg0)
	dev.SetVertexBuffer(pass, 0, vb, 0, webgpu.WholeSize)
	// Valid zero-count early return (after validation passes).
	dev.Draw(pass, 0, 0, 0, 0)
	dev.Draw(pass, 6, 1, 0, 0)
	// Switch only offset with identical VB handle and stride.
	dev.SetVertexBuffer(pass, 0, vb, 96, 96)
	dev.Draw(pass, 6, 1, 0, 0)
	dev.EndRenderPass(pass)
	cmd := dev.Finish(enc)
	if cmd == 0 {
		t.Fatalf("quad Finish failed: %v", dev.Fault())
	}
	dev.Submit(cmd)
	if dev.Fault() != nil {
		t.Fatalf("unexpected fault after quad Submit: %v", dev.Fault())
	}
}

func TestR1FaultedBlocksOpsWaitIdleAndSignalPreservesPending(t *testing.T) {
	signalCalls := 0
	dev, _ := openTestDevice(t, &testRuntimeHooks{
		fenceSignal: func(_, _ uintptr, _ uint64) uint32 {
			signalCalls++
			return hrOutOfMemory
		},
	})
	rt := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:  webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm,
	})
	rtView := dev.CreateTextureView(rt)
	defer dev.ReleaseTextureView(rtView)
	defer dev.ReleaseTexture(rt)

	// Pre-build valid pipeline, bind group, vertex buffer, and a pre-recorded cmd
	// so removing any canOperateLocked guard mutates observable state or calls Signal.
	bgl0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	defer dev.ReleaseBindGroupLayout(bgl0)
	plH := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
		BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0},
	})
	defer dev.ReleasePipelineLayout(plH)
	expect, _ := lookupPipelineExpectation("vs_quad", "fs_quad")
	attrs := make([]webgpu.VertexAttribute, expect.attrCount)
	for i := range attrs {
		attrs[i] = webgpu.VertexAttribute{Offset: uint64(i * 16), ShaderLocation: uint32(i)}
	}
	dev.mu.Lock()
	pl, _ := dev.lookupPipelineLayoutLocked(plH)
	pipeH := dev.buildPipelineLocked(webgpu.RenderPipelineDescriptor{
		Label: "quad", Layout: plH, VertexEntry: "vs_quad", FragmentEntry: "fs_quad",
		ArrayStride: expect.stride, Attributes: attrs,
		Format: webgpu.TextureFormatBGRA8Unorm, SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
	}, expect, pl)
	dev.mu.Unlock()
	if pipeH == 0 {
		t.Fatalf("buildPipelineLocked(quad) failed: %v", dev.Fault())
	}
	defer dev.ReleaseRenderPipeline(pipeH)

	uBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16,
	})
	defer dev.ReleaseBuffer(uBuf)
	mask := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageTextureBinding, Size: webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA32Float,
	})
	defer dev.ReleaseTexture(mask)
	maskView := dev.CreateTextureView(mask)
	defer dev.ReleaseTextureView(maskView)
	bg0 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl0, EntryCount: 2,
		Entries: [4]webgpu.BindGroupEntry{
			{Binding: 0, Buffer: uBuf, Size: webgpu.WholeSize},
			{Binding: 1, TextureView: maskView},
		},
	})
	defer dev.ReleaseBindGroup(bg0)
	vb := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 96,
	})
	defer dev.ReleaseBuffer(vb)

	preEnc := dev.CreateCommandEncoder()
	prePass := dev.BeginRenderPass(preEnc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
	})
	dev.EndRenderPass(prePass)
	preCmd := dev.Finish(preEnc)
	if preCmd == 0 {
		t.Fatalf("preCmd Finish failed: %v", dev.Fault())
	}
	defer dev.ReleaseCommandBuffer(preCmd)

	enc := dev.CreateCommandEncoder()
	pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
	})
	var data [16]byte
	dev.WriteBuffer(uBuf, 0, data[:])
	if !dev.immediatePending {
		t.Fatal("expected immediatePending=true after WriteBuffer")
	}
	// Trigger a non-lost healthFaulted state via invalid CreateBuffer.
	if h := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 0}); h != 0 {
		t.Fatalf("expected CreateBuffer(size=0)=0, got %d", h)
	}
	if dev.DeviceLost() || deviceHealthState(dev.healthState.Load()) != healthFaulted {
		t.Fatalf("expected healthFaulted without DeviceLost, state=%d", dev.healthState.Load())
	}

	type passSnapshot struct {
		opsLen  int
		curPipe *renderPipelineRes
		groups  [2]*bindGroupRes
		curVB   *bufferRes
		vbOff   uint64
		vbSize  uint64
		failed  bool
		cmdsLen int
		nextSeq uint64
		doneSeq uint64
	}
	snap := func() passSnapshot {
		dev.mu.Lock()
		defer dev.mu.Unlock()
		p, _ := dev.lookupPassLocked(pass)
		e, _ := dev.lookupEncoderLocked(enc)
		return passSnapshot{
			opsLen: len(p.ops), curPipe: p.curPipe, groups: p.curGroups,
			curVB: p.curVB, vbOff: p.curVBOff, vbSize: p.curVBSize,
			failed: e.failed, cmdsLen: len(e.cmds),
			nextSeq: dev.LastSubmittedSeq(), doneSeq: dev.CompletedSeq(),
		}
	}
	before := snap()
	guardChecks := []struct {
		name string
		call func()
	}{
		{"SetPipeline", func() { dev.SetPipeline(pass, pipeH) }},
		{"SetBindGroup", func() { dev.SetBindGroup(pass, 0, bg0) }},
		{"SetVertexBuffer", func() { dev.SetVertexBuffer(pass, 0, vb, 0, webgpu.WholeSize) }},
		{"SetScissorRect", func() { dev.SetScissorRect(pass, 0, 0, 4, 4) }},
		{"Draw", func() { dev.Draw(pass, 6, 1, 0, 0) }},
		{"CopyTextureToTexture", func() {
			dev.CopyTextureToTexture(enc, webgpu.TextureCopy{Texture: rt}, webgpu.TextureCopy{Texture: rt}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
		}},
		{"Submit", func() { dev.Submit(preCmd) }},
	}
	for _, gc := range guardChecks {
		gc.call()
		if after := snap(); after != before {
			t.Fatalf("%s bypassed canOperateLocked: before=%+v after=%+v", gc.name, before, after)
		}
		if signalCalls != 0 {
			t.Fatalf("%s unexpectedly invoked fenceSignal (calls=%d)", gc.name, signalCalls)
		}
	}
	dev.mu.Lock()
	_, preCmdStillHeld := dev.handles[uint64(preCmd)]
	dev.mu.Unlock()
	if !preCmdStillHeld {
		t.Fatal("Submit on faulted device must not consume preCmd handle")
	}

	dev.EndRenderPass(pass)
	if dev.Finish(enc) != 0 {
		t.Fatal("expected Finish()==0 on faulted device")
	}
	// WaitIdle must still attempt fence draining; failed Signal must preserve immediatePending.
	dev.WaitIdle()
	if signalCalls != 1 {
		t.Fatalf("expected WaitIdle to attempt 1 fenceSignal, got %d", signalCalls)
	}
	if !dev.immediatePending {
		t.Fatal("failed fence Signal during WaitIdle must preserve immediatePending")
	}
}

func TestR1DropOpenPassOnFinishReleaseAndClose(t *testing.T) {
	// Path A: Finish with open pass drops pass handle and avoids polluting next pass.
	t.Run("finish_drops_open_pass", func(t *testing.T) {
		dev, _ := openTestDevice(t, nil)
		rt := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm,
		})
		view := dev.CreateTextureView(rt)
		defer dev.ReleaseTextureView(view)
		defer dev.ReleaseTexture(rt)
		enc := dev.CreateCommandEncoder()
		pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		if dev.Finish(enc) != 0 {
			t.Fatal("expected Finish()==0 with open pass")
		}
		dev.mu.Lock()
		_, stillPresent := dev.handles[uint64(pass)]
		dev.mu.Unlock()
		if stillPresent {
			t.Fatal("open pass handle remained in Device.handles after Finish")
		}
	})

	// Path B: ReleaseCommandEncoder with open pass drops pass handle and lets a fresh pass work.
	t.Run("release_encoder_drops_open_pass", func(t *testing.T) {
		dev, _ := openTestDevice(t, nil)
		rt := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm,
		})
		view := dev.CreateTextureView(rt)
		defer dev.ReleaseTextureView(view)
		defer dev.ReleaseTexture(rt)
		enc := dev.CreateCommandEncoder()
		oldPass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.ReleaseCommandEncoder(enc)
		dev.mu.Lock()
		_, stillPresent := dev.handles[uint64(oldPass)]
		dev.mu.Unlock()
		if stillPresent {
			t.Fatal("open pass handle remained in Device.handles after ReleaseCommandEncoder")
		}
		// New encoder + pass must work without dangling state.
		enc2 := dev.CreateCommandEncoder()
		pass2 := dev.BeginRenderPass(enc2, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.EndRenderPass(pass2)
		cmd := dev.Finish(enc2)
		if cmd == 0 {
			t.Fatalf("subsequent pass Finish failed: %v", dev.Fault())
		}
		dev.ReleaseCommandBuffer(cmd)
	})

	// Path C: Releasing *renderPassRes before encoder (as Close map iteration can do) clears both pointers.
	t.Run("release_pass_ref_clears_encoder_link_and_close", func(t *testing.T) {
		dev, _ := openTestDevice(t, nil)
		rt := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm,
		})
		view := dev.CreateTextureView(rt)
		enc := dev.CreateCommandEncoder()
		passH := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.mu.Lock()
		encObj, _ := dev.lookupEncoderLocked(enc)
		passObj, _ := dev.lookupPassLocked(passH)
		delete(dev.handles, uint64(passH))
		dev.releaseRefLocked(passObj)
		activeCleared := encObj.activePass == nil && passObj.enc == nil
		dev.mu.Unlock()
		if !activeCleared {
			t.Fatal("releaseRefLocked(*renderPassRes) failed to clear bidirectional links")
		}
		dev.ReleaseCommandEncoder(enc)
		dev.ReleaseTextureView(view)
		dev.ReleaseTexture(rt)
		dev.Close()
		if deviceCloseState(dev.closeState.Load()) != deviceClosed {
			t.Fatalf("expected deviceClosed, got %d", dev.closeState.Load())
		}
	})
}

func TestR1CreateBindGroupRejectsDuplicateBindings(t *testing.T) {
	t.Run("dup_below_64", func(t *testing.T) {
		dev, _ := openTestDevice(t, nil)
		vp := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
		defer dev.ReleaseBuffer(vp)
		bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 2,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
				{Binding: 1, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			},
		})
		defer dev.ReleaseBindGroupLayout(bgl)
		bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl, EntryCount: 2,
			Entries: [4]webgpu.BindGroupEntry{
				{Binding: 0, Buffer: vp, Size: webgpu.WholeSize},
				{Binding: 0, Buffer: vp, Size: webgpu.WholeSize},
			},
		})
		if bg != 0 || dev.Fault() == nil {
			t.Fatalf("expected duplicate binding 0 rejection, got bg=%d fault=%v", bg, dev.Fault())
		}
	})

	t.Run("high_binding_fallback_distinct_and_dup", func(t *testing.T) {
		dev, _ := openTestDevice(t, nil)
		vp := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
		defer dev.ReleaseBuffer(vp)
		bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 2,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 70, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
				{Binding: 71, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			},
		})
		defer dev.ReleaseBindGroupLayout(bgl)
		okBG := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl, EntryCount: 2,
			Entries: [4]webgpu.BindGroupEntry{
				{Binding: 70, Buffer: vp, Size: webgpu.WholeSize},
				{Binding: 71, Buffer: vp, Size: webgpu.WholeSize},
			},
		})
		if okBG == 0 {
			t.Fatalf("expected distinct high bindings (70,71) to succeed: %v", dev.Fault())
		}
		dev.ReleaseBindGroup(okBG)
		dupBG := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl, EntryCount: 2,
			Entries: [4]webgpu.BindGroupEntry{
				{Binding: 70, Buffer: vp, Size: webgpu.WholeSize},
				{Binding: 70, Buffer: vp, Size: webgpu.WholeSize},
			},
		})
		if dupBG != 0 || dev.Fault() == nil {
			t.Fatalf("expected duplicate binding 70 rejection, got bg=%d fault=%v", dupBG, dev.Fault())
		}
	})
}

func TestR1RuntimeFaultHooksBlendStagingSubmitAndNullMap(t *testing.T) {
	buildQuad := func(t *testing.T, dev *Device) webgpu.RenderPipeline {
		t.Helper()
		bgl0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 2,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
				{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
			},
		})
		defer dev.ReleaseBindGroupLayout(bgl0)
		plH := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0},
		})
		defer dev.ReleasePipelineLayout(plH)
		expect, _ := lookupPipelineExpectation("vs_quad", "fs_quad")
		attrs := make([]webgpu.VertexAttribute, expect.attrCount)
		for i := range attrs {
			attrs[i] = webgpu.VertexAttribute{Offset: uint64(i * 16), ShaderLocation: uint32(i)}
		}
		dev.mu.Lock()
		pl, _ := dev.lookupPipelineLayoutLocked(plH)
		p := dev.buildPipelineLocked(webgpu.RenderPipelineDescriptor{
			Label: "quad", Layout: plH, VertexEntry: "vs_quad", FragmentEntry: "fs_quad",
			ArrayStride: expect.stride, Attributes: attrs,
			Format: webgpu.TextureFormatBGRA8Unorm, SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
		}, expect, pl)
		dev.mu.Unlock()
		return p
	}

	t.Run("blend_oom_fault_only", func(t *testing.T) {
		dev, _ := openTestDevice(t, &testRuntimeHooks{
			createBlendState: func(_ uintptr, _ *d3d11BlendDesc, _ *uintptr) uint32 { return hrOutOfMemory },
		})
		if p := buildQuad(t, dev); p != 0 {
			t.Fatalf("expected pipeline 0 on blend OOM, got %d", p)
		}
		if dev.Fault() == nil || dev.DeviceLost() {
			t.Fatalf("want fault-only, got fault=%v lost=%v", dev.Fault(), dev.DeviceLost())
		}
	})

	t.Run("blend_device_removed_lost", func(t *testing.T) {
		dev, _ := openTestDevice(t, &testRuntimeHooks{
			createBlendState: func(_ uintptr, _ *d3d11BlendDesc, _ *uintptr) uint32 { return dxgiErrorDeviceRemoved },
			getRemovedReason: func(_ uintptr) uint32 { return dxgiErrorDeviceReset },
		})
		if p := buildQuad(t, dev); p != 0 {
			t.Fatalf("expected pipeline 0 on blend DEVICE_REMOVED, got %d", p)
		}
		if !dev.DeviceLost() {
			t.Fatal("expected DeviceLost() after blend DEVICE_REMOVED")
		}
	})

	t.Run("staging_removed_and_submit_mid_failure_sets_pending", func(t *testing.T) {
		dev, _ := openTestDevice(t, &testRuntimeHooks{
			createTexture2D: func(_ uintptr, desc *d3d11Texture2DDesc, _ *d3d11SubresourceData, _ *uintptr) uint32 {
				if desc.Usage == d3d11UsageStaging {
					return dxgiErrorDeviceRemoved
				}
				return hrOutOfMemory
			},
			getRemovedReason: func(_ uintptr) uint32 { return dxgiErrorDeviceHung },
		})
		rt := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm,
		})
		rtView := dev.CreateTextureView(rt)
		rb := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 256 * 4,
		})
		defer dev.ReleaseBuffer(rb)
		defer dev.ReleaseTextureView(rtView)
		defer dev.ReleaseTexture(rt)

		// Put a render pass before CopyTextureToBuffer so i > 0 when staging creation fails.
		enc := dev.CreateCommandEncoder()
		pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.EndRenderPass(pass)
		dev.CopyTextureToBuffer(enc,
			webgpu.TextureCopy{Texture: rt},
			webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 4}},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		cmd := dev.Finish(enc)
		if cmd == 0 {
			t.Fatalf("Finish failed: %v", dev.Fault())
		}
		dev.Submit(cmd)
		if !dev.DeviceLost() {
			t.Fatal("expected DeviceLost() after staging CreateTexture2D DEVICE_REMOVED")
		}
		if !dev.immediatePending {
			t.Fatal("expected immediatePending=true after Submit failed at cmd index > 0")
		}
	})

	t.Run("map_ok_with_null_pdata_unmaps_and_errors", func(t *testing.T) {
		var events []string
		dev, _ := openTestDevice(t, &testRuntimeHooks{
			mapResource: func(_, _ uintptr, _, _, _ uint32, mapped *d3d11MappedSubresource) uint32 {
				mapped.PData = 0
				mapped.RowPitch = 256
				return 0 // S_OK with NULL pData
			},
			unmapResource: func(_, _ uintptr, _ uint32) {
				events = append(events, "unmap")
			},
		})
		src := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer dev.ReleaseTexture(src)
		rb := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 256,
		})
		defer dev.ReleaseBuffer(rb)
		enc := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(enc,
			webgpu.TextureCopy{Texture: src},
			webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 1}},
			webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
		cmd := dev.Finish(enc)
		if cmd == 0 {
			t.Fatalf("Finish failed: %v", dev.Fault())
		}
		dev.Submit(cmd)
		var mapErr error
		dev.MapRead(rb, 0, 16, func(_ []byte, err error) {
			events = append(events, "done")
			mapErr = err
		})
		if mapErr == nil || !strings.Contains(mapErr.Error(), "NULL pData") {
			t.Fatalf("expected NULL pData error, got %v", mapErr)
		}
		if !slices.Equal(events, []string{"unmap", "done"}) {
			t.Fatalf("expected callback sequence [unmap done], got %v", events)
		}
	})
}

func TestSubmitRenderPassSignalFailureRetainsDrainPending(t *testing.T) {
	signalCalls := 0
	dev, _ := openTestDevice(t, &testRuntimeHooks{
		fenceSignal: func(ctx4, fence uintptr, val uint64) uint32 {
			signalCalls++
			if signalCalls == 1 {
				return hrOutOfMemory
			}
			return ctx4Signal(ctx4, fence, val)
		},
	})
	rt := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm,
	})
	view := dev.CreateTextureView(rt)
	defer dev.ReleaseTextureView(view)
	defer dev.ReleaseTexture(rt)

	// Record only a render pass (no WriteBuffer) so immediatePending starts false.
	if dev.immediatePending {
		t.Fatal("expected immediatePending=false before Submit")
	}
	enc := dev.CreateCommandEncoder()
	pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
	})
	dev.EndRenderPass(pass)
	cmd := dev.Finish(enc)
	if cmd == 0 {
		t.Fatalf("Finish failed: %v", dev.Fault())
	}
	dev.Submit(cmd)
	if signalCalls != 1 || !dev.immediatePending || dev.CompletedSeq() != 0 || dev.Fault() == nil {
		t.Fatalf("after failed render-pass Submit: calls=%d pending=%v completed=%d fault=%v",
			signalCalls, dev.immediatePending, dev.CompletedSeq(), dev.Fault())
	}
	dev.WaitIdle()
	if signalCalls != 2 || dev.immediatePending || dev.CompletedSeq() != 1 {
		t.Fatalf("after WaitIdle drain: calls=%d pending=%v completed=%d",
			signalCalls, dev.immediatePending, dev.CompletedSeq())
	}
	dev.ReleaseCommandBuffer(cmd)
}

func TestCreateRenderPipelineRejectsWrongBindingVisibility(t *testing.T) {
	expect, _ := lookupPipelineExpectation("vs_quad", "fs_quad")
	cases := []struct {
		name   string
		vis0   webgpu.ShaderStage
		wantOK bool
	}{
		{"fragment_only_rejected", webgpu.ShaderStageFragment, false},
		{"zero_visibility_rejected", 0, false},
		{"superset_accepted", webgpu.ShaderStageVertex | webgpu.ShaderStageFragment, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dev, _ := openTestDevice(t, nil)
			bgl0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
				EntryCount: 2,
				Entries: [4]webgpu.BindGroupLayoutEntry{
					{Binding: 0, Visibility: tc.vis0, Buffer: webgpu.BufferBindingUniform},
					{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
				},
			})
			defer dev.ReleaseBindGroupLayout(bgl0)
			plH := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
				BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0},
			})
			defer dev.ReleasePipelineLayout(plH)
			dev.mu.Lock()
			pl, _ := dev.lookupPipelineLayoutLocked(plH)
			err := validatePipelineLayoutMatches(pl, expect.bindings)
			dev.mu.Unlock()
			if tc.wantOK && err != nil {
				t.Fatalf("expected visibility %#x accepted, got %v", tc.vis0, err)
			}
			if !tc.wantOK && (err == nil || !strings.Contains(err.Error(), "visibility")) {
				t.Fatalf("expected visibility error for %#x, got %v", tc.vis0, err)
			}
		})
	}
}

func TestOpenMissingDevice5ReturnsStageDevice(t *testing.T) {
	_, _, err := openWithOptionsHooks(OpenOptions{SuppressDiagnosticPrint: true}, &testRuntimeHooks{
		queryDevice5: func(_ uintptr, _ *windows.GUID, _ *uintptr) uint32 {
			return 0x80004002 // E_NOINTERFACE
		},
	})
	if err == nil {
		t.Fatal("expected error when ID3D11Device5 is unavailable")
	}
	if got, ok := webgpu.StageOf(err); !ok || got != webgpu.StageDevice {
		t.Fatalf("StageOf(err) = (%v, %v), want (StageDevice, true) (err=%v)", got, ok, err)
	}
	if !strings.Contains(err.Error(), "ID3D11Device5") {
		t.Fatalf("expected ID3D11Device5 context in error, got %v", err)
	}
}

func buildQuadTestPipeline(t *testing.T, dev *Device, fmt webgpu.TextureFormat) (webgpu.BindGroupLayout, webgpu.RenderPipeline) {
	t.Helper()
	bgl0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	plH := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
		BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0},
	})
	defer dev.ReleasePipelineLayout(plH)
	expect, ok := lookupPipelineExpectation("vs_quad", "fs_quad")
	if !ok {
		t.Fatal("missing vs_quad/fs_quad expectation")
	}
	attrs := make([]webgpu.VertexAttribute, expect.attrCount)
	for i := range attrs {
		attrs[i] = webgpu.VertexAttribute{Offset: uint64(i * 16), ShaderLocation: uint32(i)}
	}
	dev.mu.Lock()
	pl, _ := dev.lookupPipelineLayoutLocked(plH)
	pipeH := dev.buildPipelineLocked(webgpu.RenderPipelineDescriptor{
		Label: "quad", Layout: plH, VertexEntry: "vs_quad", FragmentEntry: "fs_quad",
		ArrayStride: expect.stride, Attributes: attrs,
		Format: fmt, SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
	}, expect, pl)
	dev.mu.Unlock()
	if pipeH == 0 {
		t.Fatalf("buildPipelineLocked(quad) failed: %v", dev.Fault())
	}
	return bgl0, pipeH
}

func makeTestQuad8x8(x, r, g, b float32) []byte {
	var inst [96]byte
	vals := [6][4]float32{
		{x, 0, 8, 8},
		{r, g, b, 1},
		{0, 0, 0, 0},
		{0, 0, 0, 0},
		{0, -1, 0, 0},
		{0, 0, 0, 0},
	}
	for i := range vals {
		for j := range 4 {
			binary.LittleEndian.PutUint32(inst[(i*4+j)*4:], math.Float32bits(vals[i][j]))
		}
	}
	return inst[:]
}

func readTexBytesSync(t *testing.T, dev *Device, tex webgpu.Texture, ox, oy, w, h uint32, bpr uint32) []byte {
	t.Helper()
	rbSize := uint64(bpr) * uint64(h)
	if bpr == 0 {
		rbSize = uint64(w) * 4
	}
	rb := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: rbSize,
	})
	defer dev.ReleaseBuffer(rb)
	enc := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: ox, Y: oy}},
		webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: bpr, RowsPerImage: h}},
		webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1})
	cmd := dev.Finish(enc)
	if cmd == 0 {
		t.Fatalf("readTexBytesSync Finish failed: %v", dev.Fault())
	}
	dev.Submit(cmd)
	var out []byte
	dev.MapRead(rb, 0, rbSize, func(data []byte, err error) {
		if err != nil {
			t.Fatalf("readTexBytesSync MapRead failed: %v", err)
		}
		out = append([]byte(nil), data...)
	})
	return out
}

func TestUniformChunkingFallbackAndCrossChunkBindings(t *testing.T) {
	runRenderWithUniform := func(t *testing.T, dev *Device, uBuf webgpu.Buffer, uSize uint64, offset, bindSize uint64, vpW, vpH float32) (px22, px66 [4]byte) {
		t.Helper()
		bgl0, pipe := buildQuadTestPipeline(t, dev, webgpu.TextureFormatRGBA8Unorm)
		defer dev.ReleaseBindGroupLayout(bgl0)
		defer dev.ReleaseRenderPipeline(pipe)

		var vp [16]byte
		binary.LittleEndian.PutUint32(vp[0:4], math.Float32bits(vpW))
		binary.LittleEndian.PutUint32(vp[4:8], math.Float32bits(vpH))
		dev.WriteBuffer(uBuf, offset, vp[:])

		mask := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageTextureBinding, Size: webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA32Float,
		})
		defer dev.ReleaseTexture(mask)
		maskView := dev.CreateTextureView(mask)
		defer dev.ReleaseTextureView(maskView)

		bg0 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl0, EntryCount: 2,
			Entries: [4]webgpu.BindGroupEntry{
				{Binding: 0, Buffer: uBuf, Offset: offset, Size: bindSize},
				{Binding: 1, TextureView: maskView},
			},
		})
		if bg0 == 0 {
			t.Fatalf("CreateBindGroup(off=%d size=%d uSize=%d) failed: %v", offset, bindSize, uSize, dev.Fault())
		}
		defer dev.ReleaseBindGroup(bg0)

		vb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 96})
		defer dev.ReleaseBuffer(vb)
		// Quad occupies [0, 8]x[0, 8]; when vp is (8,8) it fills the entire 8x8 RT,
		// when vp is (16,16) it fills only the top-left 4x4 quadrant of the 8x8 RT.
		dev.WriteBuffer(vb, 0, makeTestQuad8x8(0, 1, 0, 0))

		rt := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer dev.ReleaseTexture(rt)
		rtView := dev.CreateTextureView(rt)
		defer dev.ReleaseTextureView(rtView)

		enc := dev.CreateCommandEncoder()
		pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.SetPipeline(pass, pipe)
		dev.SetBindGroup(pass, 0, bg0)
		dev.SetVertexBuffer(pass, 0, vb, 0, webgpu.WholeSize)
		dev.Draw(pass, 6, 1, 0, 0)
		dev.EndRenderPass(pass)
		cmd := dev.Finish(enc)
		if cmd == 0 {
			t.Fatalf("Finish failed: %v", dev.Fault())
		}
		dev.Submit(cmd)
		if dev.Fault() != nil {
			t.Fatalf("Submit fault: %v", dev.Fault())
		}
		raw := readTexBytesSync(t, dev, rt, 0, 0, 8, 8, 256)
		at := func(x, y int) [4]byte {
			off := y*256 + x*4
			return [4]byte{raw[off], raw[off+1], raw[off+2], raw[off+3]}
		}
		return at(2, 2), at(6, 6)
	}

	// C1/C2: cbOffsetting==true chunked buffer (65556 B -> 2 chunks with 256 B aligned tail chunk).
	t.Run("chunked_and_tail_alignment_and_dirty_mask", func(t *testing.T) {
		dev, rep := openTestDevice(t, nil)
		if !dev.cbOffsetting {
			t.Skip("host WARP lacks ConstantBufferOffsetting")
		}
		if !rep.ConstantBufferOffsetting {
			t.Fatal("report.ConstantBufferOffsetting must match dev.cbOffsetting")
		}
		const tailSize = uniformChunkBytes + 20 // aligns to 65536 + 256
		uBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Label: "layerViewsTail", Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: tailSize,
		})
		defer dev.ReleaseBuffer(uBuf)
		dev.mu.Lock()
		res, _ := dev.lookupBufferLocked(uBuf)
		if res.cbChunkCount != 2 || res.cbChunkWidths[0] != 65536 || res.cbChunkWidths[1] != 256 || res.cbDirtyMask != 0b11 {
			dev.mu.Unlock()
			t.Fatalf("unexpected chunk layout: count=%d widths=%v dirty=%b", res.cbChunkCount, res.cbChunkWidths, res.cbDirtyMask)
		}
		dev.mu.Unlock()

		// Offset 256 inside chunk 0 (cbWidth=65536, cbFirst=16, cbNum=16) exercises
		// flushDrawState -> ctx1VSSetConstantBuffers1 directly in package coverage.
		if p22, p66 := runRenderWithUniform(t, dev, uBuf, tailSize, 256, 16, 8, 8); p22[0] < 250 || p66[0] < 250 {
			t.Fatalf("chunk 0 offset=256 vp=(8,8) pixels (2,2)=%v (6,6)=%v, want both red", p22, p66)
		}
		dev.mu.Lock()
		if res.cbDirtyMask != 0b10 {
			dev.mu.Unlock()
			t.Fatalf("expected only chunk 1 still dirty (0b10), got %b", res.cbDirtyMask)
		}
		dev.mu.Unlock()

		// Offset 65536 (chunk 1, cbWidth=256, cbFirst=0, cbNum=16) exercises full-chunk
		// ctxVSSetConstantBuffers fast path and clears chunk 1 dirty bit.
		if p22, p66 := runRenderWithUniform(t, dev, uBuf, tailSize, 65536, 16, 8, 8); p22[0] < 250 || p66[0] < 250 {
			t.Fatalf("chunk 1 vp=(8,8) pixels (2,2)=%v (6,6)=%v, want both red", p22, p66)
		}
		dev.mu.Lock()
		if res.cbDirtyMask != 0b00 {
			dev.mu.Unlock()
			t.Fatalf("expected both chunks clean (0b00), got %b", res.cbDirtyMask)
		}
		dev.mu.Unlock()

		// Cross-chunk binding: offset=65280, Size=257 -> alignedBound=512, crosses chunk 0/1 -> fallbackCBs.
		// Verify full coverage at vp=(8,8) first, then quadrant shrink at vp=(16,16) with positive+negative pixels.
		if p22, p66 := runRenderWithUniform(t, dev, uBuf, tailSize, 65280, 257, 8, 8); p22[0] < 250 || p66[0] < 250 {
			t.Fatalf("cross-chunk vp=(8,8) pixels (2,2)=%v (6,6)=%v, want both red", p22, p66)
		}
		if p22, p66 := runRenderWithUniform(t, dev, uBuf, tailSize, 65280, 257, 16, 16); p22[0] < 250 || p66[0] != 0 {
			t.Fatalf("cross-chunk vp=(16,16) pixels (2,2)=%v (6,6)=%v, want red at (2,2) and empty at (6,6)", p22, p66)
		}
		dev.mu.Lock()
		fbKey := fallbackCBKey{offset: 65280, byteWidth: 512}
		fbEntry := res.fallbackCBs[fbKey]
		if fbEntry == nil || fbEntry.dirty {
			dev.mu.Unlock()
			t.Fatalf("expected clean fallbackCB entry for cross-chunk key %+v, got %+v", fbKey, fbEntry)
		}
		dev.mu.Unlock()

		// Partial WriteBuffer inside chunk 0 only (before 65280) must mark chunk 0 dirty, not fallbackCB.
		var sixteen [16]byte
		dev.WriteBuffer(uBuf, 0, sixteen[:])
		dev.mu.Lock()
		if res.cbDirtyMask != 0b01 || fbEntry.dirty {
			dev.mu.Unlock()
			t.Fatalf("non-overlapping write corrupted dirty flags: mask=%b fbDirty=%v", res.cbDirtyMask, fbEntry.dirty)
		}
		dev.mu.Unlock()

		// Write overlapping cross-chunk fallbackCB must mark both chunk 1 and fallbackCB dirty.
		dev.WriteBuffer(uBuf, 65536, sixteen[:])
		dev.mu.Lock()
		if res.cbDirtyMask != 0b11 || !fbEntry.dirty {
			dev.mu.Unlock()
			t.Fatalf("overlapping write failed to mark chunk1+fallbackCB dirty: mask=%b fbDirty=%v", res.cbDirtyMask, fbEntry.dirty)
		}
		dev.mu.Unlock()

		// C10: verify zero allocations for ctx1VSSetConstantBuffers1 direct SyscallN wrapper.
		dev.mu.Lock()
		cb := res.cbChunks[0]
		firstC, numC := uint32(16), uint32(16)
		dev.mu.Unlock()
		allocs := testing.AllocsPerRun(50, func() {
			ctx1VSSetConstantBuffers1(dev.d3dCtx4, 0, 1, &cb, &firstC, &numC)
		})
		if testing.CoverMode() == "" && allocs != 0 {
			t.Fatalf("ctx1VSSetConstantBuffers1 allocated %v times/op, want 0", allocs)
		}
		t.Logf("ctx1VSSetConstantBuffers1 allocs/op=%v (coverMode=%q)", allocs, testing.CoverMode())
	})

	// P2: Single RenderPass switching between VSSetConstantBuffers1 (chunk 0 offsets) and
	// VSSetConstantBuffers (full chunk 1) in one pass.
	t.Run("single_pass_cb_offset_and_full_chunk_switch", func(t *testing.T) {
		dev, _ := openTestDevice(t, nil)
		if !dev.cbOffsetting {
			t.Skip("host WARP lacks ConstantBufferOffsetting")
		}
		bgl0, pipe := buildQuadTestPipeline(t, dev, webgpu.TextureFormatRGBA8Unorm)
		defer dev.ReleaseBindGroupLayout(bgl0)
		defer dev.ReleaseRenderPipeline(pipe)

		uBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Label: "singlePassSwitch", Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: uniformChunkBytes + 256,
		})
		defer dev.ReleaseBuffer(uBuf)
		putVP := func(off uint64, w, h float32) {
			var vp [16]byte
			binary.LittleEndian.PutUint32(vp[0:4], math.Float32bits(w))
			binary.LittleEndian.PutUint32(vp[4:8], math.Float32bits(h))
			dev.WriteBuffer(uBuf, off, vp[:])
		}
		putVP(256, 32, 8)
		putVP(512, 32, 16)
		putVP(65536, 32, 16)

		mask := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageTextureBinding, Size: webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA32Float,
		})
		defer dev.ReleaseTexture(mask)
		maskView := dev.CreateTextureView(mask)
		defer dev.ReleaseTextureView(maskView)
		makeBG := func(off uint64) webgpu.BindGroup {
			bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
				Layout: bgl0, EntryCount: 2,
				Entries: [4]webgpu.BindGroupEntry{
					{Binding: 0, Buffer: uBuf, Offset: off, Size: 16},
					{Binding: 1, TextureView: maskView},
				},
			})
			if bg == 0 {
				t.Fatalf("CreateBindGroup(off=%d) failed: %v", off, dev.Fault())
			}
			return bg
		}
		bgC0Off256 := makeBG(256)
		bgC1Full := makeBG(65536)
		bgC0Off512 := makeBG(512)
		defer dev.ReleaseBindGroup(bgC0Off256)
		defer dev.ReleaseBindGroup(bgC1Full)
		defer dev.ReleaseBindGroup(bgC0Off512)

		vb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 4 * 96})
		defer dev.ReleaseBuffer(vb)
		var quads []byte
		quads = append(quads, makeTestQuad8x8(0, 1, 0, 0)...)  // draw 1: red, full height (vp 32x8)
		quads = append(quads, makeTestQuad8x8(8, 0, 1, 0)...)  // draw 2: green, top half (vp 32x16)
		quads = append(quads, makeTestQuad8x8(16, 0, 0, 1)...) // draw 3: blue, top half (vp 32x16)
		quads = append(quads, makeTestQuad8x8(24, 1, 1, 1)...) // draw 4: white, full height (vp 32x8)
		dev.WriteBuffer(vb, 0, quads)

		rt := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 32, Height: 8, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer dev.ReleaseTexture(rt)
		rtView := dev.CreateTextureView(rt)
		defer dev.ReleaseTextureView(rtView)

		enc := dev.CreateCommandEncoder()
		pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.SetPipeline(pass, pipe)
		// CB1(chunk0, off=256) -> CB(chunk1, full) -> CB1(chunk0, off=512) -> CB1(chunk0, off=256).
		draws := []struct {
			bg    webgpu.BindGroup
			vbOff uint64
		}{
			{bgC0Off256, 0},
			{bgC1Full, 96},
			{bgC0Off512, 192},
			{bgC0Off256, 288},
		}
		for _, dr := range draws {
			dev.SetBindGroup(pass, 0, dr.bg)
			dev.SetVertexBuffer(pass, 0, vb, dr.vbOff, 96)
			dev.Draw(pass, 6, 1, 0, 0)
		}
		dev.EndRenderPass(pass)
		cmd := dev.Finish(enc)
		if cmd == 0 {
			t.Fatalf("single pass Finish failed: %v", dev.Fault())
		}
		dev.Submit(cmd)

		raw := readTexBytesSync(t, dev, rt, 0, 0, 32, 8, 256)
		pxAt := func(x, y int) [4]byte {
			off := y*256 + x*4
			return [4]byte{raw[off], raw[off+1], raw[off+2], raw[off+3]}
		}
		if p := pxAt(4, 6); p[0] < 250 || p[1] != 0 || p[2] != 0 {
			t.Fatalf("draw 1 (CB1 off=256) pixel (4,6)=%v, want red", p)
		}
		if top, bot := pxAt(12, 2), pxAt(12, 6); top[1] < 250 || bot[1] != 0 {
			t.Fatalf("draw 2 (CB chunk1 full) pixels (12,2)=%v (12,6)=%v, want green top & empty bottom", top, bot)
		}
		if top, bot := pxAt(20, 2), pxAt(20, 6); top[2] < 250 || bot[2] != 0 {
			t.Fatalf("draw 3 (CB1 off=512) pixels (20,2)=%v (20,6)=%v, want blue top & empty bottom", top, bot)
		}
		if p := pxAt(28, 6); p[0] < 250 || p[1] < 250 || p[2] < 250 {
			t.Fatalf("draw 4 (CB1 back to off=256) pixel (28,6)=%v, want white", p)
		}
	})

	// C3: cbOffsetting==false fallback CB pool path via checkFeatureSupport hook.
	t.Run("cb_offsetting_false_fallback_pool", func(t *testing.T) {
		dev, rep := openTestDevice(t, &testRuntimeHooks{
			checkFeatureSupport: func(d3dDev uintptr, feature uint32, data unsafe.Pointer, size uint32) uint32 {
				hr := devCheckFeatureSupport(d3dDev, feature, data, size)
				if feature == d3d11FeatureOptions && int32(hr) >= 0 {
					opts := (*d3d11FeatureDataOptions)(data)
					opts.ConstantBufferOffsetting = 0
				}
				return hr
			},
		})
		if dev.cbOffsetting || rep.ConstantBufferOffsetting {
			t.Fatal("expected cbOffsetting==false from checkFeatureSupport hook")
		}
		uBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Label: "layerViewsFallback", Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: maxUniformBufferBytes,
		})
		defer dev.ReleaseBuffer(uBuf)
		dev.mu.Lock()
		res, _ := dev.lookupBufferLocked(uBuf)
		if res.cbChunkCount != 0 {
			dev.mu.Unlock()
			t.Fatalf("expected 0 chunk CBs when cbOffsetting==false, got %d", res.cbChunkCount)
		}
		dev.mu.Unlock()

		// Render at offset 196608 (chunk 3 range) via lazy fallbackCB pool.
		if p22, p66 := runRenderWithUniform(t, dev, uBuf, maxUniformBufferBytes, 196608, 16, 8, 8); p22[0] < 250 || p66[0] < 250 {
			t.Fatalf("fallbackCB offset=196608 vp=(8,8) pixels (2,2)=%v (6,6)=%v, want both red", p22, p66)
		}
		// Update same offset to (16,16) and confirm dirty re-upload updates both positive & negative pixels.
		if p22, p66 := runRenderWithUniform(t, dev, uBuf, maxUniformBufferBytes, 196608, 16, 16, 16); p22[0] < 250 || p66[0] != 0 {
			t.Fatalf("fallbackCB re-upload vp=(16,16) pixels (2,2)=%v (6,6)=%v, want red at (2,2) and empty at (6,6)", p22, p66)
		}
	})

	// C4: CreateBindGroup(Uniform) rejects unaligned Offset and alignedBound > 65536.
	for _, tc := range []struct {
		name   string
		offset uint64
		size   uint64
	}{
		{"unaligned_offset_16", 16, 16},
		{"aligned_bound_over_64k", 0, 65536 + 1},
		{"whole_size_over_64k", 0, webgpu.WholeSize},
	} {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			dev, _ := openTestDevice(t, nil)
			uBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
				Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 128 * 1024,
			})
			defer dev.ReleaseBuffer(uBuf)
			bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
				EntryCount: 1,
				Entries:    [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform}},
			})
			defer dev.ReleaseBindGroupLayout(bgl)
			if bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
				Layout: bgl, EntryCount: 1,
				Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: uBuf, Offset: tc.offset, Size: tc.size}},
			}); bg != 0 {
				t.Fatalf("CreateBindGroup(%s) succeeded (%d), want rejection", tc.name, bg)
			}
			if dev.Fault() == nil {
				t.Fatalf("expected Fault() after rejected %s", tc.name)
			}
		})
	}

	// Uniform chunk creation failure releases prior chunks cleanly; fallbackCB creation/map failures fault cleanly.
	t.Run("chunk_and_fallback_create_failure_and_map_failure", func(t *testing.T) {
		var calls int
		failChunkDev, _ := openTestDevice(t, &testRuntimeHooks{
			createBuffer: func(d3dDev uintptr, desc *d3d11BufferDesc, initData *d3d11SubresourceData, out *uintptr) uint32 {
				calls++
				if calls == 2 {
					return hrOutOfMemory
				}
				return devCreateBuffer(d3dDev, desc, initData, out)
			},
		})
		if failChunkDev.cbOffsetting {
			if h := failChunkDev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 128 * 1024}); h != 0 {
				t.Fatalf("expected chunk 1 failure to return 0, got %d", h)
			}
			if failChunkDev.Fault() == nil {
				t.Fatal("expected Fault() after chunk 1 creation failure")
			}
		}

		failFBDev, _ := openTestDevice(t, &testRuntimeHooks{
			checkFeatureSupport: func(d3dDev uintptr, feature uint32, data unsafe.Pointer, size uint32) uint32 {
				hr := devCheckFeatureSupport(d3dDev, feature, data, size)
				if feature == d3d11FeatureOptions && int32(hr) >= 0 {
					(*d3d11FeatureDataOptions)(data).ConstantBufferOffsetting = 0
				}
				return hr
			},
			createBuffer: func(_ uintptr, _ *d3d11BufferDesc, _ *d3d11SubresourceData, _ *uintptr) uint32 {
				return hrOutOfMemory
			},
		})
		uBuf := failFBDev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 256})
		defer failFBDev.ReleaseBuffer(uBuf)
		var entry resolvedBindEntry
		failFBDev.mu.Lock()
		res, _ := failFBDev.lookupBufferLocked(uBuf)
		entry = resolvedBindEntry{buf: res, offset: 0, alignedBound: 256}
		_, _, _, _, ok := failFBDev.resolveUniformBindingTargetLocked(&entry)
		failFBDev.mu.Unlock()
		if ok || failFBDev.Fault() == nil {
			t.Fatal("expected fallbackCB CreateBuffer OOM to fail cleanly")
		}

		failMapDev, _ := openTestDevice(t, &testRuntimeHooks{
			mapResource: func(_, _ uintptr, _, _, _ uint32, mapped *d3d11MappedSubresource) uint32 {
				mapped.PData = 0
				return 0 // S_OK + NULL pData on WRITE_DISCARD
			},
		})
		u2 := failMapDev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 256})
		defer failMapDev.ReleaseBuffer(u2)
		failMapDev.mu.Lock()
		r2, _ := failMapDev.lookupBufferLocked(u2)
		e2 := resolvedBindEntry{buf: r2, offset: 0, alignedBound: 256}
		_, _, _, _, ok2 := failMapDev.resolveUniformBindingTargetLocked(&e2)
		failMapDev.mu.Unlock()
		if ok2 || failMapDev.Fault() == nil {
			t.Fatal("expected NULL pData on WRITE_DISCARD to fail cleanly")
		}
	})
}

func TestCopyTexToBufValidationAndMultiRegionReadback(t *testing.T) {
	// C5: recording-time validation rules matching Metal/Vulkan.
	badCases := []struct {
		name   string
		origin webgpu.Origin3D
		layout webgpu.TextureDataLayout
		size   webgpu.Extent3D
	}{
		{"offset_unaligned_bpp", webgpu.Origin3D{}, webgpu.TextureDataLayout{Offset: 2, BytesPerRow: 256}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}},
		{"bpr_not_256", webgpu.Origin3D{}, webgpu.TextureDataLayout{BytesPerRow: 128}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}},
		{"bpr_zero_height_2", webgpu.Origin3D{}, webgpu.TextureDataLayout{BytesPerRow: 0}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1}},
		{"bpr_less_than_row", webgpu.Origin3D{}, webgpu.TextureDataLayout{BytesPerRow: 256}, webgpu.Extent3D{Width: 80, Height: 1, DepthOrArrayLayers: 1}},
		{"rows_per_img_small", webgpu.Origin3D{}, webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 1}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1}},
		{"offset_gt_dst", webgpu.Origin3D{}, webgpu.TextureDataLayout{Offset: 2048, BytesPerRow: 256}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}},
		{"dst_too_small", webgpu.Origin3D{}, webgpu.TextureDataLayout{Offset: 512, BytesPerRow: 256}, webgpu.Extent3D{Width: 4, Height: 3, DepthOrArrayLayers: 1}},
	}
	for _, tc := range badCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			dev, _ := openTestDevice(t, nil)
			tex := dev.CreateTexture(webgpu.TextureDescriptor{
				Usage: webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
				Size:  webgpu.Extent3D{Width: 96, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
			})
			defer dev.ReleaseTexture(tex)
			rb := dev.CreateBuffer(webgpu.BufferDescriptor{
				Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 1024,
			})
			defer dev.ReleaseBuffer(rb)
			enc := dev.CreateCommandEncoder()
			dev.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tex, Origin: tc.origin}, webgpu.BufferCopy{Buffer: rb, Layout: tc.layout}, tc.size)
			if dev.Finish(enc) != 0 || dev.Fault() == nil {
				t.Fatalf("expected CopyTextureToBuffer(%s) rejection", tc.name)
			}
		})
	}

	// Recording CopyTextureToBuffer onto a currently mapped buffer must fail.
	t.Run("reject_mapped_dst", func(t *testing.T) {
		dev, _ := openTestDevice(t, nil)
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopySource, Size: webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer dev.ReleaseTexture(tex)
		rb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 256})
		defer dev.ReleaseBuffer(rb)
		var finishRes webgpu.CommandBuffer
		dev.MapRead(rb, 0, 16, func(_ []byte, err error) {
			if err != nil {
				t.Fatalf("outer MapRead: %v", err)
			}
			enc := dev.CreateCommandEncoder()
			dev.CopyTextureToBuffer(enc,
				webgpu.TextureCopy{Texture: tex},
				webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}},
				webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
			finishRes = dev.Finish(enc)
		})
		if finishRes != 0 || dev.Fault() == nil {
			t.Fatalf("expected CopyTextureToBuffer on mapped dst to fail, finishRes=%d fault=%v", finishRes, dev.Fault())
		}
	})

	// C5/C6/C7: Height==1 && BytesPerRow==0 fallback, empty no-op, single-op reuse,
	// full-cover replacement, multi-region merge, and >=16 completed collapse into cpuBacking.
	dev, _ := openTestDevice(t, nil)
	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
		Size:  webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer dev.ReleaseTexture(tex)
	px := make([]byte, 8*4*4)
	for i := range px {
		px[i] = byte(1 + (i % 251))
	}
	dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, px, webgpu.TextureDataLayout{BytesPerRow: 32, RowsPerImage: 4}, webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1})

	// 1. Height==1 && BytesPerRow==0 falls back to rowBytes and direct-borrows accurately.
	rbSingle := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 1024})
	defer dev.ReleaseBuffer(rbSingle)
	enc := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: 0, Y: 0}},
		webgpu.BufferCopy{Buffer: rbSingle, Layout: webgpu.TextureDataLayout{Offset: 0, BytesPerRow: 0}},
		webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
	dev.Submit(dev.Finish(enc))
	dev.WaitIdle()
	dev.mu.Lock()
	rbSingleRes, _ := dev.lookupBufferLocked(rbSingle)
	firstStaging := rbSingleRes.readbackOps[0].stagingTex
	dev.mu.Unlock()

	// Empty extent no-op after passing validations must leave readbackOps untouched.
	encEmpty := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(encEmpty,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: rbSingle, Layout: webgpu.TextureDataLayout{Offset: 0, BytesPerRow: 0}},
		webgpu.Extent3D{Width: 0, Height: 1, DepthOrArrayLayers: 1})
	dev.Submit(dev.Finish(encEmpty))
	dev.WaitIdle()
	dev.mu.Lock()
	if len(rbSingleRes.readbackOps) != 1 || rbSingleRes.readbackOps[0].stagingTex != firstStaging {
		dev.mu.Unlock()
		t.Fatal("empty CopyTextureToBuffer mutated readbackOps")
	}
	dev.mu.Unlock()

	// 2. Single-op same-layout inplace reuse preserves stagingTex handle.
	encReuse := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(encReuse,
		webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: 4, Y: 0}},
		webgpu.BufferCopy{Buffer: rbSingle, Layout: webgpu.TextureDataLayout{Offset: 0, BytesPerRow: 0}},
		webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
	dev.Submit(dev.Finish(encReuse))
	dev.mu.Lock()
	if len(rbSingleRes.readbackOps) != 1 || rbSingleRes.readbackOps[0].stagingTex != firstStaging {
		dev.mu.Unlock()
		t.Fatal("expected single-op same-layout inplace reuse")
	}
	dev.mu.Unlock()
	dev.MapRead(rbSingle, 0, 16, func(data []byte, err error) {
		if err != nil || !bytes.Equal(data, px[16:32]) {
			t.Fatalf("Height==1 BPR==0 reuse mismatch: err=%v got=%v want=%v", err, data, px[16:32])
		}
	})

	// 3. Single-op full-cover replacement (same offset/bpr, wider & taller) keeps len(readbackOps)==1.
	rbCov := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 1024})
	defer dev.ReleaseBuffer(rbCov)
	encCov1 := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(encCov1,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: rbCov, Layout: webgpu.TextureDataLayout{Offset: 0, BytesPerRow: 256}},
		webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1})
	dev.Submit(dev.Finish(encCov1))
	dev.mu.Lock()
	rbCovRes, _ := dev.lookupBufferLocked(rbCov)
	prevCov := rbCovRes.readbackOps[0].stagingTex
	dev.mu.Unlock()
	encCov2 := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(encCov2,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: rbCov, Layout: webgpu.TextureDataLayout{Offset: 0, BytesPerRow: 256}},
		webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
	dev.Submit(dev.Finish(encCov2))
	dev.mu.Lock()
	if len(rbCovRes.readbackOps) != 1 || rbCovRes.readbackOps[0].stagingTex == prevCov {
		dev.mu.Unlock()
		t.Fatalf("expected full-cover replacement to keep 1 new stagingTex, len=%d", len(rbCovRes.readbackOps))
	}
	dev.mu.Unlock()
	dev.MapRead(rbCov, 0, 256+16, func(data []byte, err error) {
		if err != nil {
			t.Fatalf("rbCov MapRead failed: %v", err)
		}
		if !bytes.Equal(data[0:16], px[0:16]) || !bytes.Equal(data[256:272], px[32:48]) {
			t.Fatalf("rbCov pixel mismatch: row0=%v row1=%v", data[0:16], data[256:272])
		}
		zeros := make([]byte, 240)
		if !bytes.Equal(data[16:256], zeros) {
			t.Fatal("rbCov leaked non-zero bytes in row 0 trailing padding")
		}
	})

	// 4. Multi-region merge + >=16 completed collapse into cpuBacking.
	const rbMultiSize = 18 * 256
	rbMulti := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: rbMultiSize})
	defer dev.ReleaseBuffer(rbMulti)
	wantBuf := make([]byte, rbMultiSize)
	for i := range 17 {
		off := uint64(i * 256)
		sy := uint32(i % 4)
		sx := uint32((i % 2) * 4)
		encM := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(encM,
			webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: sx, Y: sy}},
			webgpu.BufferCopy{Buffer: rbMulti, Layout: webgpu.TextureDataLayout{Offset: off, BytesPerRow: 256}},
			webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1})
		dev.Submit(dev.Finish(encM))
		dev.WaitIdle()
		srcOff := sy*32 + sx*4
		copy(wantBuf[off:off+8], px[srcOff:srcOff+8])
	}
	// Also append an overlapping partial overwrite at offset 0 (width 1) to verify order preservation.
	encOv := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(encOv,
		webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: 7, Y: 3}},
		webgpu.BufferCopy{Buffer: rbMulti, Layout: webgpu.TextureDataLayout{Offset: 0, BytesPerRow: 256}},
		webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	dev.Submit(dev.Finish(encOv))
	copy(wantBuf[0:4], px[3*32+7*4:3*32+8*4])

	dev.mu.Lock()
	rbMultiRes, _ := dev.lookupBufferLocked(rbMulti)
	if len(rbMultiRes.cpuBacking) != rbMultiSize || len(rbMultiRes.readbackOps) != 2 {
		dev.mu.Unlock()
		t.Fatalf("expected collapsed cpuBacking (%d) + 2 ops, got backing=%d ops=%d",
			rbMultiSize, len(rbMultiRes.cpuBacking), len(rbMultiRes.readbackOps))
	}
	dev.mu.Unlock()

	dev.MapRead(rbMulti, 0, rbMultiSize, func(data []byte, err error) {
		if err != nil {
			t.Fatalf("multi-region MapRead failed: %v", err)
		}
		if !bytes.Equal(data, wantBuf) {
			t.Fatalf("multi-region + collapsed cpuBacking mismatch")
		}
	})

	// P1-1: Single Submit recording 18 CopyTextureToBuffer ops must defer collapse (allReadbackOpsCompleted==false),
	// then a second Submit recording the 19th op collapses the 18 completed ops into cpuBacking.
	t.Run("same_submit_18_copies_defers_collapse_until_next_submit", func(t *testing.T) {
		var mapReadCalls int
		sDev, _ := openTestDevice(t, &testRuntimeHooks{
			mapResource: func(ctx, res uintptr, subres, mapType, mapFlags uint32, mapped *d3d11MappedSubresource) uint32 {
				if mapType == d3d11MapRead {
					mapReadCalls++
				}
				return ctxMap(ctx, res, subres, mapType, mapFlags, mapped)
			},
		})
		sTex := sDev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
			Size:  webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer sDev.ReleaseTexture(sTex)
		sDev.WriteTexture(webgpu.TextureCopy{Texture: sTex}, px, webgpu.TextureDataLayout{BytesPerRow: 32, RowsPerImage: 4}, webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1})
		const totalOps = 19
		sRB := sDev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: totalOps * 256})
		defer sDev.ReleaseBuffer(sRB)
		want := make([]byte, totalOps*256)

		enc1 := sDev.CreateCommandEncoder()
		for i := range 18 {
			sx, sy := uint32(i%8), uint32((i/8)%4)
			off := uint64(i * 256)
			sDev.CopyTextureToBuffer(enc1,
				webgpu.TextureCopy{Texture: sTex, Origin: webgpu.Origin3D{X: sx, Y: sy}},
				webgpu.BufferCopy{Buffer: sRB, Layout: webgpu.TextureDataLayout{Offset: off, BytesPerRow: 256}},
				webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
			srcOff := sy*32 + sx*4
			copy(want[off:off+4], px[srcOff:srcOff+4])
		}
		sDev.Submit(sDev.Finish(enc1))
		sDev.WaitIdle()
		if mapReadCalls != 0 {
			t.Fatalf("single Submit of 18 copies prematurely triggered %d Map(READ) calls", mapReadCalls)
		}
		sDev.mu.Lock()
		sRBRes, _ := sDev.lookupBufferLocked(sRB)
		if len(sRBRes.cpuBacking) != 0 || len(sRBRes.readbackOps) != 18 {
			sDev.mu.Unlock()
			t.Fatalf("after 18-op Submit: backing=%d ops=%d, want 0/18", len(sRBRes.cpuBacking), len(sRBRes.readbackOps))
		}
		sDev.mu.Unlock()

		// Second Submit with 19th copy must collapse the 18 completed ops.
		enc2 := sDev.CreateCommandEncoder()
		sDev.CopyTextureToBuffer(enc2,
			webgpu.TextureCopy{Texture: sTex, Origin: webgpu.Origin3D{X: 7, Y: 3}},
			webgpu.BufferCopy{Buffer: sRB, Layout: webgpu.TextureDataLayout{Offset: 18 * 256, BytesPerRow: 256}},
			webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
		copy(want[18*256:18*256+4], px[3*32+7*4:3*32+8*4])
		sDev.Submit(sDev.Finish(enc2))
		if mapReadCalls != 18 {
			t.Fatalf("second Submit collapsed %d ops, want 18", mapReadCalls)
		}
		sDev.mu.Lock()
		if len(sRBRes.cpuBacking) != totalOps*256 || len(sRBRes.readbackOps) != 1 {
			sDev.mu.Unlock()
			t.Fatalf("after collapse Submit: backing=%d ops=%d, want %d/1", len(sRBRes.cpuBacking), len(sRBRes.readbackOps), totalOps*256)
		}
		sDev.mu.Unlock()

		sDev.MapRead(sRB, 0, totalOps*256, func(data []byte, err error) {
			if err != nil || !bytes.Equal(data, want) {
				t.Fatalf("19-op deferred-collapse MapRead mismatch: err=%v", err)
			}
		})
	})

	// P2: Multi-op mid-iteration Map failure keeps Map/Unmap balanced and clears scratch/reading state.
	t.Run("multi_region_map_mid_iteration_balance", func(t *testing.T) {
		var mapCalls, mapOK, unmapCalls int
		mDev, _ := openTestDevice(t, &testRuntimeHooks{
			mapResource: func(ctx, res uintptr, subres, mapType, mapFlags uint32, mapped *d3d11MappedSubresource) uint32 {
				if mapType != d3d11MapRead {
					return ctxMap(ctx, res, subres, mapType, mapFlags, mapped)
				}
				mapCalls++
				if mapCalls == 3 {
					return hrOutOfMemory
				}
				hr := ctxMap(ctx, res, subres, mapType, mapFlags, mapped)
				if int32(hr) >= 0 {
					mapOK++
				}
				return hr
			},
			unmapResource: func(ctx, res uintptr, subres uint32) {
				unmapCalls++
				ctxUnmap(ctx, res, subres)
			},
		})
		mTex := mDev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopySource, Size: webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer mDev.ReleaseTexture(mTex)
		mRB := mDev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 4 * 256})
		defer mDev.ReleaseBuffer(mRB)
		for i := range 4 {
			e := mDev.CreateCommandEncoder()
			mDev.CopyTextureToBuffer(e,
				webgpu.TextureCopy{Texture: mTex},
				webgpu.BufferCopy{Buffer: mRB, Layout: webgpu.TextureDataLayout{Offset: uint64(i * 256), BytesPerRow: 256}},
				webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
			mDev.Submit(mDev.Finish(e))
		}
		var readErr error
		mDev.MapRead(mRB, 0, 4*256, func(_ []byte, err error) { readErr = err })
		if readErr == nil || mapCalls != 3 || mapOK != 2 || unmapCalls != 2 {
			t.Fatalf("mid-iteration failure imbalance: err=%v mapCalls=%d mapOK=%d unmapCalls=%d", readErr, mapCalls, mapOK, unmapCalls)
		}
		if mDev.readbackScratchInUse || mDev.reading != nil || mDev.DeviceLost() {
			t.Fatalf("leaked state after mid-iteration failure: scratch=%v reading=%v lost=%v",
				mDev.readbackScratchInUse, mDev.reading != nil, mDev.DeviceLost())
		}
	})

	// P2: RowPitch < minRowBytes must unmap immediately and latch a StageDevice fault.
	t.Run("map_staging_read_short_rowpitch", func(t *testing.T) {
		var unmapped bool
		pDev, _ := openTestDevice(t, &testRuntimeHooks{
			mapResource: func(ctx, res uintptr, subres, mapType, mapFlags uint32, mapped *d3d11MappedSubresource) uint32 {
				hr := ctxMap(ctx, res, subres, mapType, mapFlags, mapped)
				if mapType == d3d11MapRead && int32(hr) >= 0 {
					mapped.RowPitch = 4 // smaller than 4px * 4B = 16B rowBytes
				}
				return hr
			},
			unmapResource: func(ctx, res uintptr, subres uint32) {
				unmapped = true
				ctxUnmap(ctx, res, subres)
			},
		})
		pTex := pDev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopySource, Size: webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer pDev.ReleaseTexture(pTex)
		pRB := pDev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 256})
		defer pDev.ReleaseBuffer(pRB)
		e := pDev.CreateCommandEncoder()
		pDev.CopyTextureToBuffer(e,
			webgpu.TextureCopy{Texture: pTex},
			webgpu.BufferCopy{Buffer: pRB, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}},
			webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
		pDev.Submit(pDev.Finish(e))
		var mapErr error
		pDev.MapRead(pRB, 0, 16, func(_ []byte, err error) { mapErr = err })
		if mapErr == nil || !strings.Contains(mapErr.Error(), "RowPitch") || !unmapped {
			t.Fatalf("expected short RowPitch error with unmap, err=%v unmapped=%v", mapErr, unmapped)
		}
		if st, ok := webgpu.StageOf(mapErr); !ok || st != webgpu.StageDevice {
			t.Fatalf("expected StageDevice on short RowPitch error, got (%v, %v)", st, ok)
		}
	})

	// Fault paths: multi-region MapRead failure and >=16 collapse failure release locks/handles cleanly.
	t.Run("multi_region_map_and_collapse_failure", func(t *testing.T) {
		var failMap bool
		fDev, _ := openTestDevice(t, &testRuntimeHooks{
			mapResource: func(ctx, res uintptr, subres, mapType, mapFlags uint32, mapped *d3d11MappedSubresource) uint32 {
				if failMap && mapType == d3d11MapRead {
					return hrOutOfMemory
				}
				return ctxMap(ctx, res, subres, mapType, mapFlags, mapped)
			},
		})
		fTex := fDev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopySource, Size: webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer fDev.ReleaseTexture(fTex)
		fRB := fDev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 16 * 256})
		defer fDev.ReleaseBuffer(fRB)
		for i := range 16 {
			e := fDev.CreateCommandEncoder()
			fDev.CopyTextureToBuffer(e,
				webgpu.TextureCopy{Texture: fTex},
				webgpu.BufferCopy{Buffer: fRB, Layout: webgpu.TextureDataLayout{Offset: uint64(i * 256), BytesPerRow: 256}},
				webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
			fDev.Submit(fDev.Finish(e))
		}
		failMap = true
		var readErr error
		fDev.MapRead(fRB, 0, 512, func(_ []byte, err error) { readErr = err })
		if readErr == nil {
			t.Fatal("expected multi-region MapRead failure")
		}
		// Reset device fault on a fresh device to exercise collapseReadbackOpsLocked failure.
		cDev, _ := openTestDevice(t, &testRuntimeHooks{
			mapResource: func(ctx, res uintptr, subres, mapType, mapFlags uint32, mapped *d3d11MappedSubresource) uint32 {
				if mapType == d3d11MapRead {
					return hrOutOfMemory
				}
				return ctxMap(ctx, res, subres, mapType, mapFlags, mapped)
			},
		})
		cTex := cDev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopySource, Size: webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer cDev.ReleaseTexture(cTex)
		cRB := cDev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 17 * 256})
		defer cDev.ReleaseBuffer(cRB)
		for i := range 17 {
			e := cDev.CreateCommandEncoder()
			cDev.CopyTextureToBuffer(e,
				webgpu.TextureCopy{Texture: cTex},
				webgpu.BufferCopy{Buffer: cRB, Layout: webgpu.TextureDataLayout{Offset: uint64(i * 256), BytesPerRow: 256}},
				webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
			cDev.Submit(cDev.Finish(e))
		}
		if cDev.Fault() == nil {
			t.Fatal("expected collapseReadbackOpsLocked failure on 17th copy")
		}
	})
}

func TestCopyTextureToTextureValidationAndCopy(t *testing.T) {
	dev, _ := openTestDevice(t, nil)
	rgbaSrc := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
		Size:  webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer dev.ReleaseTexture(rgbaSrc)
	rgbaDst := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
		Size:  webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer dev.ReleaseTexture(rgbaDst)

	srcPx := make([]byte, 8*4*4)
	for i := range srcPx {
		srcPx[i] = byte(i + 10)
	}
	dev.WriteTexture(webgpu.TextureCopy{Texture: rgbaSrc}, srcPx, webgpu.TextureDataLayout{BytesPerRow: 32, RowsPerImage: 4}, webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1})

	// Cross-texture sub-region copy + same-texture non-overlapping copy + empty no-op.
	enc := dev.CreateCommandEncoder()
	dev.CopyTextureToTexture(enc,
		webgpu.TextureCopy{Texture: rgbaSrc, Origin: webgpu.Origin3D{X: 1, Y: 1}},
		webgpu.TextureCopy{Texture: rgbaDst, Origin: webgpu.Origin3D{X: 2, Y: 0}},
		webgpu.Extent3D{Width: 3, Height: 2, DepthOrArrayLayers: 1})
	dev.CopyTextureToTexture(enc,
		webgpu.TextureCopy{Texture: rgbaDst, Origin: webgpu.Origin3D{X: 2, Y: 0}},
		webgpu.TextureCopy{Texture: rgbaDst, Origin: webgpu.Origin3D{X: 5, Y: 2}},
		webgpu.Extent3D{Width: 3, Height: 2, DepthOrArrayLayers: 1})
	dev.CopyTextureToTexture(enc,
		webgpu.TextureCopy{Texture: rgbaDst, Origin: webgpu.Origin3D{X: 0, Y: 0}},
		webgpu.TextureCopy{Texture: rgbaDst, Origin: webgpu.Origin3D{X: 0, Y: 0}},
		webgpu.Extent3D{Width: 0, Height: 2, DepthOrArrayLayers: 1})
	cmd := dev.Finish(enc)
	if cmd == 0 {
		t.Fatalf("CopyTextureToTexture Finish failed: %v", dev.Fault())
	}
	dev.Submit(cmd)

	got := readTexBytesSync(t, dev, rgbaDst, 0, 0, 8, 4, 256)
	for y := range uint32(2) {
		wantRow := srcPx[(1+y)*32+1*4 : (1+y)*32+4*4]
		gotCross := got[y*256+2*4 : y*256+5*4]
		gotSame := got[(2+y)*256+5*4 : (2+y)*256+8*4]
		if !bytes.Equal(gotCross, wantRow) || !bytes.Equal(gotSame, wantRow) {
			t.Fatalf("row %d copy mismatch: cross=%v same=%v want=%v", y, gotCross, gotSame, wantRow)
		}
	}

	// Dropping an unsubmitted encoder holding CopyTextureToTexture must release both refs.
	dev.mu.Lock()
	sRes, _ := dev.lookupTextureLocked(rgbaSrc)
	dRes, _ := dev.lookupTextureLocked(rgbaDst)
	sBefore, dBefore := sRes.refs, dRes.refs
	dev.mu.Unlock()
	dropEnc := dev.CreateCommandEncoder()
	dev.CopyTextureToTexture(dropEnc,
		webgpu.TextureCopy{Texture: rgbaSrc}, webgpu.TextureCopy{Texture: rgbaDst},
		webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1})
	dev.ReleaseCommandEncoder(dropEnc)
	dev.mu.Lock()
	if sRes.refs != sBefore || dRes.refs != dBefore {
		dev.mu.Unlock()
		t.Fatalf("dropped encoder leaked texture refs: src %d->%d dst %d->%d", sBefore, sRes.refs, dBefore, dRes.refs)
	}
	dev.mu.Unlock()

	// P2: Dropping an unsubmitted encoder holding a same-texture non-overlapping copy
	// must increment refs by 2 during recording and restore refs exactly on release.
	dropSameEnc := dev.CreateCommandEncoder()
	dev.CopyTextureToTexture(dropSameEnc,
		webgpu.TextureCopy{Texture: rgbaDst, Origin: webgpu.Origin3D{X: 0, Y: 0}},
		webgpu.TextureCopy{Texture: rgbaDst, Origin: webgpu.Origin3D{X: 4, Y: 0}},
		webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1})
	dev.mu.Lock()
	midRefs := dRes.refs
	dev.mu.Unlock()
	if midRefs != dBefore+2 {
		dev.ReleaseCommandEncoder(dropSameEnc)
		t.Fatalf("same-texture CopyTextureToTexture refs=%d, want %d", midRefs, dBefore+2)
	}
	dev.ReleaseCommandEncoder(dropSameEnc)
	dev.mu.Lock()
	if dRes.refs != dBefore {
		dev.mu.Unlock()
		t.Fatalf("dropped same-texture encoder leaked refs: %d->%d", dBefore, dRes.refs)
	}
	dev.mu.Unlock()

	// Fail-closed validation cases.
	for _, name := range []string{"format_mismatch", "missing_usage", "src_oob", "dst_oob", "same_tex_overlap", "inside_pass"} {
		t.Run("reject_"+name, func(t *testing.T) {
			fDev, _ := openTestDevice(t, nil)
			tRGBA := fDev.CreateTexture(webgpu.TextureDescriptor{
				Usage: webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination | webgpu.TextureUsageRenderAttachment,
				Size:  webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
			})
			tR8 := fDev.CreateTexture(webgpu.TextureDescriptor{
				Usage: webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
				Size:  webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatR8Unorm,
			})
			tNoCopy := fDev.CreateTexture(webgpu.TextureDescriptor{
				Usage: webgpu.TextureUsageTextureBinding,
				Size:  webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
			})
			defer fDev.ReleaseTexture(tRGBA)
			defer fDev.ReleaseTexture(tR8)
			defer fDev.ReleaseTexture(tNoCopy)
			fEnc := fDev.CreateCommandEncoder()
			switch name {
			case "format_mismatch":
				fDev.CopyTextureToTexture(fEnc, webgpu.TextureCopy{Texture: tRGBA}, webgpu.TextureCopy{Texture: tR8}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
			case "missing_usage":
				fDev.CopyTextureToTexture(fEnc, webgpu.TextureCopy{Texture: tNoCopy}, webgpu.TextureCopy{Texture: tRGBA}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
			case "src_oob":
				fDev.CopyTextureToTexture(fEnc, webgpu.TextureCopy{Texture: tRGBA, Origin: webgpu.Origin3D{X: math.MaxUint32}}, webgpu.TextureCopy{Texture: tRGBA}, webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1})
			case "dst_oob":
				fDev.CopyTextureToTexture(fEnc, webgpu.TextureCopy{Texture: tRGBA}, webgpu.TextureCopy{Texture: tRGBA, Origin: webgpu.Origin3D{Y: 3}}, webgpu.Extent3D{Width: 1, Height: 2, DepthOrArrayLayers: 1})
			case "same_tex_overlap":
				fDev.CopyTextureToTexture(fEnc, webgpu.TextureCopy{Texture: tRGBA, Origin: webgpu.Origin3D{X: 1, Y: 1}}, webgpu.TextureCopy{Texture: tRGBA, Origin: webgpu.Origin3D{X: 2, Y: 1}}, webgpu.Extent3D{Width: 3, Height: 2, DepthOrArrayLayers: 1})
			case "inside_pass":
				v := fDev.CreateTextureView(tRGBA)
				defer fDev.ReleaseTextureView(v)
				rp := fDev.BeginRenderPass(fEnc, webgpu.RenderPassDescriptor{
					ColorAttachment: webgpu.RenderPassColorAttachment{View: v, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
				})
				fDev.CopyTextureToTexture(fEnc, webgpu.TextureCopy{Texture: tRGBA}, webgpu.TextureCopy{Texture: tRGBA}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
				fDev.EndRenderPass(rp)
			}
			if fDev.Finish(fEnc) != 0 || fDev.Fault() == nil {
				t.Fatalf("expected CopyTextureToTexture(%s) rejection", name)
			}
		})
	}

	t.Run("same_texture_two_hop_formats", func(t *testing.T) {
		cases := []struct {
			name     string
			format   webgpu.TextureFormat
			dxgiFmt  uint32
			bpp      uint32
			optional bool
		}{
			{"rgba8_unorm", webgpu.TextureFormatRGBA8Unorm, dxgiFormatR8G8B8A8Unorm, 4, false},
			{"r8_unorm", webgpu.TextureFormatR8Unorm, dxgiFormatR8Unorm, 1, false},
			{"rgba32_float", webgpu.TextureFormatRGBA32Float, dxgiFormatR32G32B32A32Float, 16, false},
			{"rgba16_float", webgpu.TextureFormatRGBA16Float, dxgiFormatR16G16B16A16Float, 8, true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var (
					tracking      bool
					tempDescs     []d3d11Texture2DDesc
					tempPtrs      []uintptr
					releasedCount int
				)
				fDev, _ := openTestDevice(t, &testRuntimeHooks{
					createTexture2D: func(d3dDev uintptr, desc *d3d11Texture2DDesc, initData *d3d11SubresourceData, out *uintptr) uint32 {
						hr := devCreateTexture2D(d3dDev, desc, initData, out)
						if tracking && desc.Usage == d3d11UsageDefault && int32(hr) >= 0 && *out != 0 {
							tempDescs = append(tempDescs, *desc)
							tempPtrs = append(tempPtrs, *out)
						}
						return hr
					},
					releaseCOM: func(ptr uintptr) {
						if tracking && slices.Contains(tempPtrs, ptr) {
							releasedCount++
						}
						comRelease(ptr)
					},
				})
				if tc.optional && !fDev.supportsRGBA16Float {
					t.Skipf("device does not support %s", tc.name)
				}

				const (
					texW, texH = uint32(8), uint32(4)
					srcX, srcY = uint32(1), uint32(1)
					dstX, dstY = uint32(4), uint32(2)
					cpW, cpH   = uint32(3), uint32(2)
				)
				tex := fDev.CreateTexture(webgpu.TextureDescriptor{
					Usage:  webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
					Size:   webgpu.Extent3D{Width: texW, Height: texH, DepthOrArrayLayers: 1},
					Format: tc.format,
				})
				if tex == 0 {
					t.Fatalf("CreateTexture(%s) failed: %v", tc.name, fDev.Fault())
				}
				defer fDev.ReleaseTexture(tex)

				rowBytes := texW * tc.bpp
				initPx := make([]byte, texH*rowBytes)
				for y := range texH {
					for x := range texW {
						base := y*rowBytes + x*tc.bpp
						for b := range tc.bpp {
							// Keep byte values in [0x10..0x70] so float16/float32 bit patterns stay normal finite non-NaN.
							initPx[base+b] = byte(0x10 + (int(y)*37+int(x)*13+int(b)*5)%0x61)
						}
					}
				}
				fDev.WriteTexture(
					webgpu.TextureCopy{Texture: tex},
					initPx,
					webgpu.TextureDataLayout{BytesPerRow: rowBytes, RowsPerImage: texH},
					webgpu.Extent3D{Width: texW, Height: texH, DepthOrArrayLayers: 1},
				)

				enc := fDev.CreateCommandEncoder()
				fDev.CopyTextureToTexture(
					enc,
					webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: srcX, Y: srcY}},
					webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: dstX, Y: dstY}},
					webgpu.Extent3D{Width: cpW, Height: cpH, DepthOrArrayLayers: 1},
				)
				cmd := fDev.Finish(enc)
				if cmd == 0 {
					t.Fatalf("Finish(%s) failed: %v", tc.name, fDev.Fault())
				}
				defer fDev.ReleaseCommandBuffer(cmd)

				tracking = true
				fDev.Submit(cmd)
				tracking = false
				if fDev.Fault() != nil {
					t.Fatalf("Submit(%s) fault: %v", tc.name, fDev.Fault())
				}

				wantDesc := d3d11Texture2DDesc{
					Width:      cpW,
					Height:     cpH,
					MipLevels:  1,
					ArraySize:  1,
					Format:     tc.dxgiFmt,
					SampleDesc: dxgiSampleDesc{Count: 1},
					Usage:      d3d11UsageDefault,
				}
				if len(tempDescs) != 1 || tempDescs[0] != wantDesc {
					t.Fatalf("temp copy desc = %+v, want single %+v", tempDescs, wantDesc)
				}
				if releasedCount != 1 {
					t.Fatalf("temp copy COM release count = %d, want 1", releasedCount)
				}
				fDev.mu.Lock()
				deferredLen := len(fDev.inFlight.deferred)
				fDev.mu.Unlock()
				if deferredLen != 0 {
					t.Fatalf("inFlight.deferred len = %d after two-hop copy, want 0", deferredLen)
				}

				wantPx := append([]byte(nil), initPx...)
				for y := range cpH {
					srcOff := (srcY+y)*rowBytes + srcX*tc.bpp
					dstOff := (dstY+y)*rowBytes + dstX*tc.bpp
					copy(wantPx[dstOff:dstOff+cpW*tc.bpp], initPx[srcOff:srcOff+cpW*tc.bpp])
				}

				const bpr = uint32(256)
				got := readTexBytesSync(t, fDev, tex, 0, 0, texW, texH, bpr)
				for y := range texH {
					gotRow := got[y*bpr : y*bpr+rowBytes]
					wantRow := wantPx[y*rowBytes : (y+1)*rowBytes]
					if !bytes.Equal(gotRow, wantRow) {
						t.Fatalf("format %s row %d mismatch:\n got=%x\nwant=%x", tc.name, y, gotRow, wantRow)
					}
				}
			})
		}
	})

	t.Run("same_texture_aliased_d3d_handle_uses_two_hop", func(t *testing.T) {
		var (
			tracking      bool
			tempPtrs      []uintptr
			releasedCount int
		)
		aDev, _ := openTestDevice(t, &testRuntimeHooks{
			createTexture2D: func(d3dDev uintptr, desc *d3d11Texture2DDesc, initData *d3d11SubresourceData, out *uintptr) uint32 {
				hr := devCreateTexture2D(d3dDev, desc, initData, out)
				if tracking && desc.Usage == d3d11UsageDefault && int32(hr) >= 0 && *out != 0 {
					tempPtrs = append(tempPtrs, *out)
				}
				return hr
			},
			releaseCOM: func(ptr uintptr) {
				if tracking && slices.Contains(tempPtrs, ptr) {
					releasedCount++
				}
				comRelease(ptr)
			},
		})
		tex := aDev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
			Size:   webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer aDev.ReleaseTexture(tex)

		initPx := make([]byte, 8*4*4)
		for i := range initPx {
			initPx[i] = byte(1 + i%200)
		}
		aDev.WriteTexture(webgpu.TextureCopy{Texture: tex}, initPx, webgpu.TextureDataLayout{BytesPerRow: 32, RowsPerImage: 4}, webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1})

		aDev.mu.Lock()
		realTex, _ := aDev.lookupTextureLocked(tex)
		aliasSrc := *realTex
		aliasDst := *realTex
		cp := copyTexToTexCmd{
			srcTex:    &aliasSrc,
			dstTex:    &aliasDst,
			srcOrigin: webgpu.Origin3D{X: 0, Y: 0},
			dstOrigin: webgpu.Origin3D{X: 4, Y: 2},
			extent:    webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1},
		}
		tracking = true
		err := aDev.replayCopyTexToTexLocked(&cp)
		tracking = false
		aDev.mu.Unlock()
		if err != nil {
			t.Fatalf("aliased replayCopyTexToTexLocked failed: %v", err)
		}
		if len(tempPtrs) != 1 || releasedCount != 1 {
			t.Fatalf("aliased same-d3dTex copy created=%d released=%d, want 1/1", len(tempPtrs), releasedCount)
		}

		got := readTexBytesSync(t, aDev, tex, 0, 0, 8, 4, 256)
		for y := range uint32(2) {
			wantRow := initPx[y*32 : y*32+16]
			gotSrc := got[y*256 : y*256+16]
			gotDst := got[(2+y)*256+16 : (2+y)*256+32]
			if !bytes.Equal(gotSrc, wantRow) || !bytes.Equal(gotDst, wantRow) {
				t.Fatalf("aliased copy row %d mismatch: src=%x dst=%x want=%x", y, gotSrc, gotDst, wantRow)
			}
		}
	})

	t.Run("same_texture_temp_create_faults", func(t *testing.T) {
		cases := []struct {
			name        string
			priorPass   bool
			injectHR    uint32
			removedCode uint32
			wantLost    bool
			wantStage   webgpu.Stage
		}{
			{"oom_at_first_cmd", false, hrOutOfMemory, 0, false, webgpu.StageDevice},
			{"oom_after_render_pass", true, hrOutOfMemory, 0, false, webgpu.StageDevice},
			{"device_removed_after_render_pass", true, dxgiErrorDeviceRemoved, dxgiErrorDeviceHung, true, webgpu.StageDeviceLost},
			{"null_texture_at_first_cmd", false, 0, 0, false, webgpu.StageDevice},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var createCalls, releaseCalls int
				releasedPtrs := make(map[uintptr]int)
				hooks := &testRuntimeHooks{
					createTexture2D: func(_ uintptr, desc *d3d11Texture2DDesc, _ *d3d11SubresourceData, out *uintptr) uint32 {
						if desc.Usage == d3d11UsageDefault {
							createCalls++
							*out = 0
							return tc.injectHR
						}
						return hrOutOfMemory
					},
					releaseCOM: func(ptr uintptr) {
						releaseCalls++
						releasedPtrs[ptr]++
						comRelease(ptr)
					},
				}
				if tc.removedCode != 0 {
					hooks.getRemovedReason = func(_ uintptr) uint32 { return tc.removedCode }
				}
				fDev, _ := openTestDevice(t, hooks)

				rt := fDev.CreateTexture(webgpu.TextureDescriptor{
					Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
					Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
					Format: webgpu.TextureFormatBGRA8Unorm,
				})
				rtView := fDev.CreateTextureView(rt)
				copyTex := fDev.CreateTexture(webgpu.TextureDescriptor{
					Usage:  webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
					Size:   webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1},
					Format: webgpu.TextureFormatRGBA8Unorm,
				})
				defer fDev.ReleaseTexture(copyTex)
				defer fDev.ReleaseTextureView(rtView)
				defer fDev.ReleaseTexture(rt)

				enc := fDev.CreateCommandEncoder()
				if tc.priorPass {
					pass := fDev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
						ColorAttachment: webgpu.RenderPassColorAttachment{
							View:           rtView,
							LoadOperation:  webgpu.LoadOperationClear,
							StoreOperation: webgpu.StoreOperationStore,
						},
					})
					fDev.EndRenderPass(pass)
				}
				fDev.CopyTextureToTexture(
					enc,
					webgpu.TextureCopy{Texture: copyTex, Origin: webgpu.Origin3D{X: 0, Y: 0}},
					webgpu.TextureCopy{Texture: copyTex, Origin: webgpu.Origin3D{X: 4, Y: 0}},
					webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
				)
				cmd := fDev.Finish(enc)
				if cmd == 0 {
					t.Fatalf("Finish failed: %v", fDev.Fault())
				}
				defer fDev.ReleaseCommandBuffer(cmd)

				releaseBefore := releaseCalls
				fDev.Submit(cmd)

				if createCalls != 1 {
					t.Fatalf("temp CreateTexture2D calls = %d, want 1", createCalls)
				}
				if releaseCalls != releaseBefore {
					t.Fatalf("unexpected COM release during failed temp creation: %d -> %d", releaseBefore, releaseCalls)
				}
				fault := fDev.Fault()
				if fault == nil || !strings.Contains(fault.Error(), "CreateTexture2D(copyTemp)") {
					t.Fatalf("Fault() = %v, want CreateTexture2D(copyTemp)", fault)
				}
				if st, ok := webgpu.StageOf(fault); !ok || st != tc.wantStage {
					t.Fatalf("StageOf(Fault()) = (%v, %v), want (%v, true)", st, ok, tc.wantStage)
				}
				if fDev.DeviceLost() != tc.wantLost {
					t.Fatalf("DeviceLost() = %v, want %v", fDev.DeviceLost(), tc.wantLost)
				}

				fDev.mu.Lock()
				cbObj, cbOK := fDev.lookupCmdBufLocked(cmd)
				rtObj, _ := fDev.lookupTextureLocked(rt)
				rtViewObj, _ := fDev.lookupTextureViewLocked(rtView)
				copyObj, _ := fDev.lookupTextureLocked(copyTex)
				pending := fDev.immediatePending
				inFlightCount := fDev.inFlight.count
				submitted := cbOK && cbObj.submitted
				rtSeq := rtObj.lastSubmitSeq
				rtViewSeq := rtViewObj.lastSubmitSeq
				copySeq := copyObj.lastSubmitSeq
				rtCOM := rtObj.d3dTex
				rtViewRTV := rtViewObj.rtv
				copyTexCOM := copyObj.d3dTex
				fDev.mu.Unlock()

				if pending != tc.priorPass {
					t.Fatalf("immediatePending = %v, want %v", pending, tc.priorPass)
				}
				if submitted || inFlightCount != 0 {
					t.Fatalf("failed Submit advanced state: submitted=%v inFlight=%d", submitted, inFlightCount)
				}
				wantPriorSeq := uint64(0)
				if tc.priorPass {
					wantPriorSeq = 1
				}
				if rtSeq != wantPriorSeq || rtViewSeq != wantPriorSeq || copySeq != 0 {
					t.Fatalf("resource seqs rt=%d rtView=%d copyTex=%d, want %d/%d/0",
						rtSeq, rtViewSeq, copySeq, wantPriorSeq, wantPriorSeq)
				}

				if tc.priorPass && !tc.wantLost {
					// Release handles before WaitIdle: copyTex (seq 0) releases immediately while
					// prior-pass rt/rtView (seq 1) stay deferred until WaitIdle drains the GPU.
					fDev.ReleaseCommandBuffer(cmd)
					fDev.ReleaseTexture(copyTex)
					fDev.ReleaseTextureView(rtView)
					fDev.ReleaseTexture(rt)
					if releasedPtrs[copyTexCOM] != 1 {
						t.Fatalf("copyTex COM release count = %d, want 1", releasedPtrs[copyTexCOM])
					}
					if releasedPtrs[rtCOM] != 0 || releasedPtrs[rtViewRTV] != 0 {
						t.Fatalf("prior-pass COM released prematurely before WaitIdle: rt=%d rtv=%d",
							releasedPtrs[rtCOM], releasedPtrs[rtViewRTV])
					}
					fDev.WaitIdle()
					fDev.mu.Lock()
					deferredAfter := len(fDev.inFlight.deferred)
					fDev.mu.Unlock()
					if fDev.immediatePending || fDev.CompletedSeq() != 1 || deferredAfter != 0 {
						t.Fatalf("WaitIdle failed to drain prior pass after OOM: pending=%v completed=%d deferred=%d",
							fDev.immediatePending, fDev.CompletedSeq(), deferredAfter)
					}
					if releasedPtrs[rtCOM] != 1 || releasedPtrs[rtViewRTV] != 1 {
						t.Fatalf("prior-pass COM release counts after WaitIdle: rt=%d rtv=%d, want 1/1",
							releasedPtrs[rtCOM], releasedPtrs[rtViewRTV])
					}
				}
			})
		}
	})

	t.Run("same_texture_temp_invalid_extents", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			w, h uint32
		}{
			{"zero_width", 0, 4},
			{"zero_height", 4, 0},
			{"width_over_limit", d3d11MaxTextureDim2D + 1, 4},
			{"height_over_limit", 4, d3d11MaxTextureDim2D + 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var createCalls int
				eDev, _ := openTestDevice(t, &testRuntimeHooks{
					createTexture2D: func(_ uintptr, _ *d3d11Texture2DDesc, _ *d3d11SubresourceData, _ *uintptr) uint32 {
						createCalls++
						return 0
					},
				})
				eDev.mu.Lock()
				tmp, err := eDev.createTempCopyTexLocked(tc.w, tc.h, dxgiFormatR8G8B8A8Unorm)
				eDev.mu.Unlock()
				if tmp != 0 || err == nil || eDev.Fault() == nil || eDev.DeviceLost() {
					t.Fatalf("createTempCopyTexLocked(%d,%d) = (%#x, %v) fault=%v lost=%v",
						tc.w, tc.h, tmp, err, eDev.Fault(), eDev.DeviceLost())
				}
				if createCalls != 0 {
					t.Fatalf("invalid extent %dx%d unexpectedly invoked CreateTexture2D (%d calls)", tc.w, tc.h, createCalls)
				}
			})
		}
	})

	t.Run("cross_texture_single_hop_no_temp_alloc", func(t *testing.T) {
		var tempCreateCalls int
		cDev, _ := openTestDevice(t, &testRuntimeHooks{
			createTexture2D: func(d3dDev uintptr, desc *d3d11Texture2DDesc, initData *d3d11SubresourceData, out *uintptr) uint32 {
				if desc.Usage == d3d11UsageDefault {
					tempCreateCalls++
				}
				return devCreateTexture2D(d3dDev, desc, initData, out)
			},
		})
		srcTex := cDev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
			Size:   webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		dstTex := cDev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
			Size:   webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer cDev.ReleaseTexture(dstTex)
		defer cDev.ReleaseTexture(srcTex)

		srcPx := make([]byte, 8*4*4)
		for i := range srcPx {
			srcPx[i] = byte(3 + i%211)
		}
		cDev.WriteTexture(webgpu.TextureCopy{Texture: srcTex}, srcPx, webgpu.TextureDataLayout{BytesPerRow: 32, RowsPerImage: 4}, webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1})

		enc := cDev.CreateCommandEncoder()
		cDev.CopyTextureToTexture(
			enc,
			webgpu.TextureCopy{Texture: srcTex, Origin: webgpu.Origin3D{X: 1, Y: 1}},
			webgpu.TextureCopy{Texture: dstTex, Origin: webgpu.Origin3D{X: 3, Y: 2}},
			webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1},
		)
		cmd := cDev.Finish(enc)
		if cmd == 0 {
			t.Fatalf("cross-texture Finish failed: %v", cDev.Fault())
		}
		defer cDev.ReleaseCommandBuffer(cmd)
		cDev.Submit(cmd)
		if cDev.Fault() != nil {
			t.Fatalf("cross-texture Submit fault: %v", cDev.Fault())
		}
		if tempCreateCalls != 0 {
			t.Fatalf("cross-texture copy invoked CreateTexture2D %d times, want 0", tempCreateCalls)
		}

		got := readTexBytesSync(t, cDev, dstTex, 0, 0, 8, 4, 256)
		for y := range uint32(2) {
			wantRow := srcPx[(1+y)*32+1*4 : (1+y)*32+5*4]
			gotRow := got[(2+y)*256+3*4 : (2+y)*256+7*4]
			if !bytes.Equal(gotRow, wantRow) {
				t.Fatalf("cross-texture row %d mismatch: got=%x want=%x", y, gotRow, wantRow)
			}
		}
	})
}

func TestPipelineValidationFixesAndUnusedSlot(t *testing.T) {
	dev, _ := openTestDevice(t, nil)

	// C9: TextureSampleFloat satisfies TextureSampleUnfilterableFloat, and extra unused slots pass.
	if !textureSampleCompatible(webgpu.TextureSampleFloat, webgpu.TextureSampleUnfilterableFloat) {
		t.Fatal("TextureSampleFloat must satisfy TextureSampleUnfilterableFloat")
	}
	if textureSampleCompatible(webgpu.TextureSampleUnfilterableFloat, webgpu.TextureSampleFloat) {
		t.Fatal("TextureSampleUnfilterableFloat must not satisfy TextureSampleFloat")
	}
	expectAtlas, _ := lookupPipelineExpectation("vs_glyph", "fs_atlas")
	attrs := make([]webgpu.VertexAttribute, expectAtlas.attrCount)
	for i := range attrs {
		attrs[i] = webgpu.VertexAttribute{Offset: uint64(i * 16), ShaderLocation: uint32(i)}
	}
	bgl0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat}, // unused by fs_atlas
		},
	})
	defer dev.ReleaseBindGroupLayout(bgl0)
	bgl1 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
		},
	})
	defer dev.ReleaseBindGroupLayout(bgl1)
	plH := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
		BindGroupLayoutCount: 2, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0, bgl1},
	})
	defer dev.ReleasePipelineLayout(plH)

	// Reject high WriteMask bits.
	dev.mu.Lock()
	pl, _ := dev.lookupPipelineLayoutLocked(plH)
	badMaskErr := validatePipelineDesc(webgpu.RenderPipelineDescriptor{
		VertexEntry: "vs_glyph", FragmentEntry: "fs_atlas",
		ArrayStride: expectAtlas.stride, Attributes: attrs,
		Format: webgpu.TextureFormatR8Unorm, SourceFactor: webgpu.BlendFactorSourceAlpha,
		WriteMask: webgpu.ColorWriteAll | 0x10,
	}, expectAtlas, pl)
	okDescErr := validatePipelineDesc(webgpu.RenderPipelineDescriptor{
		VertexEntry: "vs_glyph", FragmentEntry: "fs_atlas",
		ArrayStride: expectAtlas.stride, Attributes: attrs,
		Format: webgpu.TextureFormatR8Unorm, SourceFactor: webgpu.BlendFactorSourceAlpha,
		WriteMask: webgpu.ColorWriteAll,
	}, expectAtlas, pl)
	pipe := dev.buildPipelineLocked(webgpu.RenderPipelineDescriptor{
		Label: "atlas_unused_rtv", Layout: plH, VertexEntry: "vs_glyph", FragmentEntry: "fs_atlas",
		ArrayStride: expectAtlas.stride, Attributes: attrs,
		Format: webgpu.TextureFormatR8Unorm, SourceFactor: webgpu.BlendFactorSourceAlpha,
		WriteMask: webgpu.ColorWriteAll,
	}, expectAtlas, pl)
	dev.mu.Unlock()
	if badMaskErr == nil || !strings.Contains(badMaskErr.Error(), "WriteMask") {
		t.Fatalf("expected WriteMask high-bit error, got %v", badMaskErr)
	}
	if okDescErr != nil {
		t.Fatalf("expected valid WriteMask validatePipelineDesc ok, got %v", okDescErr)
	}
	if pipe == 0 {
		t.Fatalf("buildPipelineLocked(fs_atlas with extra unused (0,1) + Float tex) failed: %v", dev.Fault())
	}
	defer dev.ReleaseRenderPipeline(pipe)

	// Deliberately place the active RTV view in unused (0,1): Draw MUST succeed without RTV==SRV false positive.
	dst := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopySource,
		Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatR8Unorm,
	})
	defer dev.ReleaseTexture(dst)
	dstView := dev.CreateTextureView(dst)
	defer dev.ReleaseTextureView(dstView)
	src := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopyDestination,
		Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatR8Unorm,
	})
	defer dev.ReleaseTexture(src)
	srcView := dev.CreateTextureView(src)
	defer dev.ReleaseTextureView(srcView)
	vp := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
	defer dev.ReleaseBuffer(vp)
	var vpData [16]byte
	binary.LittleEndian.PutUint32(vpData[0:4], math.Float32bits(4))
	binary.LittleEndian.PutUint32(vpData[4:8], math.Float32bits(4))
	dev.WriteBuffer(vp, 0, vpData[:])
	bg0 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl0, EntryCount: 2,
		Entries: [4]webgpu.BindGroupEntry{
			{Binding: 0, Buffer: vp, Size: 16},
			{Binding: 1, TextureView: dstView}, // active RTV in UNUSED slot
		},
	})
	defer dev.ReleaseBindGroup(bg0)
	bg1 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl1, EntryCount: 1,
		Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: srcView}},
	})
	defer dev.ReleaseBindGroup(bg1)
	vb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 48})
	defer dev.ReleaseBuffer(vb)
	enc := dev.CreateCommandEncoder()
	rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{View: dstView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
	})
	dev.SetPipeline(rp, pipe)
	dev.SetBindGroup(rp, 0, bg0)
	dev.SetBindGroup(rp, 1, bg1)
	dev.SetVertexBuffer(rp, 0, vb, 0, 48)
	dev.Draw(rp, 6, 1, 0, 0)
	dev.EndRenderPass(rp)
	cmd := dev.Finish(enc)
	if cmd == 0 {
		t.Fatalf("fs_atlas with RTV in unused (0,1) failed: %v", dev.Fault())
	}
	dev.Submit(cmd)
	if dev.Fault() != nil {
		t.Fatalf("unexpected fault after fs_atlas unused slot draw: %v", dev.Fault())
	}
}

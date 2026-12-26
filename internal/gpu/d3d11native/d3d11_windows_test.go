//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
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

func TestCreateBufferThreeWayDispatchWriteBufferAndSubmitZero(t *testing.T) {
	dev, _ := openTestDevice(t, nil)

	// Invalid usages and zero size must return 0 and record fault.
	for _, tc := range []webgpu.BufferDescriptor{
		{Label: "zero_usage", Usage: 0, Size: 16},
		{Label: "zero_size", Usage: webgpu.BufferUsageUniform, Size: 0},
		{Label: "uniform_too_big", Usage: webgpu.BufferUsageUniform, Size: maxConstantBufferBytes + 16},
		{Label: "uniform_with_vertex", Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageVertex, Size: 16},
		{Label: "readback_with_vertex", Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageVertex, Size: 16},
	} {
		if h := dev.CreateBuffer(tc); h != 0 {
			t.Fatalf("CreateBuffer(%s) = %d, want 0", tc.Label, h)
		}
	}
	if dev.Fault() == nil {
		t.Fatal("expected Fault() after invalid CreateBuffer calls")
	}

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
	if dev.immediatePending || dev.completedSeq == 0 {
		t.Fatalf("WaitIdle failed to flush fence: pending=%v completed=%d", dev.immediatePending, dev.completedSeq)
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
	rb := dev.CreateBuffer(webgpu.BufferDescriptor{
		Label: "rb", Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 256,
	})
	if rb == 0 {
		t.Fatal("CreateBuffer(readback) failed")
	}
	defer dev.ReleaseBuffer(rb)
	dev.faultMu.Lock()
	dev.fault = nil
	dev.faultMu.Unlock()
	dev.WriteBuffer(rb, 0, nil)
	if dev.Fault() == nil {
		t.Fatal("WriteBuffer must reject ReadbackTicket even for empty data")
	}
}

func TestWriteTextureThreeBranchesAndBounds(t *testing.T) {
	dev, _ := openTestDevice(t, nil)
	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Label: "wt", Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
		Size: webgpu.Extent3D{Width: 4, Height: 3, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	if tex == 0 {
		t.Fatalf("CreateTexture failed: %v", dev.Fault())
	}
	defer dev.ReleaseTexture(tex)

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
		dev.faultMu.Lock()
		dev.fault = nil
		dev.faultMu.Unlock()
		dev.WriteTexture(webgpu.TextureCopy{Texture: tex, Origin: tc.origin}, tc.data, tc.layout, tc.size)
		if dev.Fault() == nil {
			t.Fatalf("WriteTexture(%s) should record fault", tc.name)
		}
	}

	readPixel := func(ox, oy, w, h uint32) []byte {
		dev.faultMu.Lock()
		dev.fault = nil
		dev.faultMu.Unlock()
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

	// Unaligned CopyTextureToBuffer must fail at recording time and return CommandBuffer 0.
	rb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 1024})
	defer dev.ReleaseBuffer(rb)
	badEnc := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(badEnc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: 128}},
		webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
	if dev.Finish(badEnc) != 0 {
		t.Fatal("expected Finish()==0 for unaligned BytesPerRow")
	}

	// CopyTextureToTexture must fail explicitly in Stage 1A (never silent no-op).
	cttEnc := dev.CreateCommandEncoder()
	dev.CopyTextureToTexture(cttEnc, webgpu.TextureCopy{Texture: tex}, webgpu.TextureCopy{Texture: tex}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	if dev.Finish(cttEnc) != 0 {
		t.Fatal("expected Finish()==0 for unimplemented CopyTextureToTexture")
	}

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
		name     string
		hooks    testRuntimeHooks
		wantLost bool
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
			wantLost: false,
		},
		{
			name: "set_event_removed_lost",
			hooks: testRuntimeHooks{
				fenceSetEvent:    func(_ uintptr, _ uint64, _ uintptr) uint32 { return dxgiErrorDeviceHung },
				getRemovedReason: func(_ uintptr) uint32 { return dxgiErrorDeviceHung },
			},
			wantLost: true,
		},
		{
			name: "wait_non_object0_fault_only",
			hooks: testRuntimeHooks{
				waitForEvent: func(_ uintptr, _ uint32) (uint32, error) { return 0x102, nil }, // WAIT_TIMEOUT
			},
			wantLost: false,
		},
		{
			name: "completed_uint64_max_lost",
			hooks: testRuntimeHooks{
				fenceCompleted:   func(_ uintptr) uint64 { return math.MaxUint64 },
				getRemovedReason: func(_ uintptr) uint32 { return dxgiErrorDriverIntern },
			},
			wantLost: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dev, _ := openTestDevice(t, &tc.hooks)
			dev.mu.Lock()
			err := dev.signalAndWaitFenceLocked()
			dev.mu.Unlock()
			if err == nil {
				t.Fatal("expected error from injected fence fault")
			}
			if dev.DeviceLost() != tc.wantLost {
				t.Fatalf("DeviceLost() = %v, want %v (err=%v)", dev.DeviceLost(), tc.wantLost, err)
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

	// Draw without pipeline with zero counts MUST STILL fail validation first.
	enc := dev.CreateCommandEncoder()
	pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
	})
	dev.SetScissorRect(pass, 10, 10, 10, 10) // exceeds 16x16
	dev.Draw(pass, 0, 0, 0, 0)
	dev.EndRenderPass(pass)
	if dev.Finish(enc) != 0 {
		t.Fatal("expected Finish()==0 when SetScissorRect/Draw validation fails before zero-count early exit")
	}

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

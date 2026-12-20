//go:build darwin && arm64 && !ios

package metalnative

import (
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestSteadyStateEncodingZeroAllocs(t *testing.T) {
	const testWGSL = `// steady-state alloc test shader`
	const testMSL = `
#include <metal_stdlib>
using namespace metal;
struct Uniforms { float4 color; };
struct VIn { float4 pos [[attribute(0)]]; };
struct VOut { float4 pos [[position]]; };
vertex VOut vs_alloc(VIn in [[stage_in]], constant Uniforms& u [[buffer(0)]]) {
	VOut out;
	out.pos = in.pos + u.color * 0.0;
	return out;
}
fragment float4 fs_alloc(VOut in [[stage_in]], texture2d<float> t [[texture(0)]], sampler s [[sampler(0)]]) {
	return t.sample(s, float2(0.5, 0.5));
}
`
	registerTestShader(t, testWGSL, shaderModuleSpec{
		msl:               testMSL,
		vertexBufferIndex: 1,
		bindings: []metalBindingTarget{
			{group: 0, binding: 0, kind: bindingBuffer, index: 0, stages: webgpu.ShaderStageVertex, minSize: 16, bufferType: webgpu.BufferBindingUniform},
			{group: 1, binding: 0, kind: bindingTexture, index: 0, stages: webgpu.ShaderStageFragment, textureSample: webgpu.TextureSampleFloat},
			{group: 1, binding: 1, kind: bindingSampler, index: 0, stages: webgpu.ShaderStageFragment, samplerType: webgpu.SamplerBindingFiltering},
		},
	})

	dev := openDeviceWithInFlight(t, 3)
	defer dev.Close()

	sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: testWGSL})
	defer dev.ReleaseShaderModule(sm)

	bgl0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
		},
	})
	defer dev.ReleaseBindGroupLayout(bgl0)

	bgl1 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
		},
	})
	defer dev.ReleaseBindGroupLayout(bgl1)

	pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
		BindGroupLayoutCount: 2,
		BindGroupLayouts:     [2]webgpu.BindGroupLayout{bgl0, bgl1},
	})
	defer dev.ReleasePipelineLayout(pl)

	pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Layout:        pl,
		Module:        sm,
		VertexEntry:   "vs_alloc",
		FragmentEntry: "fs_alloc",
		ArrayStride:   16,
		Attributes:    []webgpu.VertexAttribute{{Offset: 0, ShaderLocation: 0}},
		Format:        webgpu.TextureFormatRGBA8Unorm,
		SourceFactor:  webgpu.BlendFactorOne,
		WriteMask:     webgpu.ColorWriteAll,
	})
	defer dev.ReleaseRenderPipeline(pipe)

	ubuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 256})
	defer dev.ReleaseBuffer(ubuf)
	vbuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 256})
	defer dev.ReleaseBuffer(vbuf)
	rbuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 4 * 256})
	defer dev.ReleaseBuffer(rbuf)

	srcTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
		Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer dev.ReleaseTexture(srcTex)
	srcView := dev.CreateTextureView(srcTex)
	defer dev.ReleaseTextureView(srcView)

	dstTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
		Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer dev.ReleaseTexture(dstTex)
	dstView := dev.CreateTextureView(dstTex)
	defer dev.ReleaseTextureView(dstView)

	samp := dev.CreateSampler(webgpu.SamplerDescriptor{})
	defer dev.ReleaseSampler(samp)

	bg0 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout:     bgl0,
		EntryCount: 1,
		Entries:    [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: ubuf, Size: 16}},
	})
	defer dev.ReleaseBindGroup(bg0)

	bg1 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout:     bgl1,
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupEntry{
			{Binding: 0, TextureView: srcView},
			{Binding: 1, Sampler: samp},
		},
	})
	defer dev.ReleaseBindGroup(bg1)

	passDesc := webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           dstView,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     webgpu.Color{Red: 0.1, Green: 0.2, Blue: 0.3, Alpha: 1.0},
		},
	}

	encodeRenderPass := func() {
		enc := dev.CreateCommandEncoder()
		rp := dev.BeginRenderPass(enc, passDesc)
		dev.SetPipeline(rp, pipe)
		dev.SetBindGroup(rp, 0, bg0)
		dev.SetBindGroup(rp, 1, bg1)
		dev.SetVertexBuffer(rp, 0, vbuf, 0, 64)
		dev.SetScissorRect(rp, 0, 0, 4, 4)
		dev.Draw(rp, 3, 1, 0, 0)
		dev.EndRenderPass(rp)
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.ReleaseCommandBuffer(cb)
	}

	encodeBlit := func() {
		enc := dev.CreateCommandEncoder()
		dev.CopyTextureToTexture(enc,
			webgpu.TextureCopy{Texture: srcTex},
			webgpu.TextureCopy{Texture: dstTex},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		dev.CopyTextureToBuffer(enc,
			webgpu.TextureCopy{Texture: dstTex},
			webgpu.BufferCopy{Buffer: rbuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 4}},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.ReleaseCommandBuffer(cb)
	}

	// Warm up pools and cached render pass descriptor.
	for range 4 {
		encodeRenderPass()
		encodeBlit()
	}

	t.Run("RenderPassEncodeZeroAllocs", func(t *testing.T) {
		allocs := testing.AllocsPerRun(50, encodeRenderPass)
		// Under -race, Go's sync.Pool randomly drops ~25% of entries inside purego.SyscallN's internal pool.
		if !raceDetectorEnabled && allocs != 0 {
			t.Fatalf("steady-state render pass encoding allocs/run = %.2f, want 0", allocs)
		}
		if dev.Fault() != nil {
			t.Fatalf("unexpected fault: %v", dev.Fault())
		}
		dev.mu.Lock()
		gotEnc, gotPass, gotCmd := len(dev.pool.encoders), len(dev.pool.passes), len(dev.pool.cmdBufs)
		dev.mu.Unlock()
		if gotEnc == 0 || gotPass == 0 || gotCmd == 0 {
			t.Fatalf("expected pooled objects after steady-state render pass: enc=%d pass=%d cmd=%d", gotEnc, gotPass, gotCmd)
		}
	})

	t.Run("BlitEncodeZeroAllocs", func(t *testing.T) {
		allocs := testing.AllocsPerRun(50, encodeBlit)
		if !raceDetectorEnabled && allocs != 0 {
			t.Fatalf("steady-state 11-arg blit encoding allocs/run = %.2f, want 0", allocs)
		}
		if dev.Fault() != nil {
			t.Fatalf("unexpected fault: %v", dev.Fault())
		}
	})
}

func TestEncodingPoolCapAndOverflowSlowPath(t *testing.T) {
	// Independent literal expectation so mutating production cap constants cannot cause a false green.
	const wantPoolCap = 8
	const totalConcurrent = 16

	dev := openRequiredDevice(t)

	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	view := dev.CreateTextureView(tex)
	passDesc := webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           view,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     webgpu.Color{Alpha: 1},
		},
	}

	// Open 16 concurrent encoders and render passes to exercise both cap (8)
	// retention and overflow discard paths for all three object pools.
	encs := make([]webgpu.CommandEncoder, totalConcurrent)
	passes := make([]webgpu.RenderPassEncoder, totalConcurrent)
	cmds := make([]webgpu.CommandBuffer, totalConcurrent)

	for i := range totalConcurrent {
		encs[i] = dev.CreateCommandEncoder()
		passes[i] = dev.BeginRenderPass(encs[i], passDesc)
	}
	for i := range totalConcurrent {
		dev.EndRenderPass(passes[i])
	}
	dev.mu.Lock()
	if got := len(dev.pool.passes); got != wantPoolCap {
		dev.mu.Unlock()
		t.Fatalf("pooled render passes = %d, want capped at %d", got, wantPoolCap)
	}
	dev.mu.Unlock()

	for i := range totalConcurrent {
		cmds[i] = dev.Finish(encs[i])
	}
	for i := range totalConcurrent {
		dev.ReleaseCommandEncoder(encs[i])
		dev.ReleaseCommandBuffer(cmds[i])
	}
	dev.mu.Lock()
	if len(dev.pool.encoders) != wantPoolCap || len(dev.pool.cmdBufs) != wantPoolCap {
		gotEnc, gotCmd := len(dev.pool.encoders), len(dev.pool.cmdBufs)
		dev.mu.Unlock()
		t.Fatalf("pooled encoders=%d cmdBufs=%d, want both capped at %d", gotEnc, gotCmd, wantPoolCap)
	}
	dev.mu.Unlock()

	dev.ReleaseTextureView(view)
	dev.ReleaseTexture(tex)

	// Observe actual ObjC release calls on Close (cached passDesc.rpd + queue + device = 3).
	origRT := dev.rt
	rtCopy := *origRT
	var closeReleases int
	rtCopy.traceMsgSend = func(sel uintptr) {
		if sel == origRT.selRelease {
			closeReleases++
		}
	}
	dev.rt = &rtCopy
	dev.Close()
	dev.rt = origRT

	if closeReleases != 3 {
		t.Fatalf("Close ObjC release count = %d, want 3 (cached passDesc + queue + device)", closeReleases)
	}

	dev.mu.Lock()
	poolCleared := dev.pool.encoders == nil &&
		dev.pool.passes == nil &&
		dev.pool.cmdBufs == nil &&
		dev.pool.passDesc == (passDescCache{})
	scratchCleared := dev.ffi.scratch == (abiScratchBlock{})
	dev.mu.Unlock()
	if !poolCleared || !scratchCleared {
		t.Fatalf("Close did not fully zero pool/scratch: poolCleared=%v scratchCleared=%v", poolCleared, scratchCleared)
	}
}

func TestFinishInlineTouchedCapOverflowAndPoolReuse(t *testing.T) {
	// Independent literal expectation so mutating production inlineTouchedCap cannot hide regressions.
	const wantInlineCap = 64
	const totalBuffers = 65 // 1 srcTex + 65 buffers = 66 distinct resources

	dev := openDeviceWithInFlight(t, 2)
	defer dev.Close()

	srcTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
		Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer dev.ReleaseTexture(srcTex)

	// One srcTex + 63 buffers = exact 64; one more buffer reaches 65 to trigger heap-slice handoff.
	bufs := make([]webgpu.Buffer, totalBuffers)
	for i := range bufs {
		bufs[i] = dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination,
			Size:  4 * 256,
		})
	}
	defer func() {
		for _, b := range bufs {
			dev.ReleaseBuffer(b)
		}
	}()

	encodeTouches := func(nBufs int) (webgpu.CommandEncoder, webgpu.CommandBuffer) {
		enc := dev.CreateCommandEncoder()
		for i := range nBufs {
			dev.CopyTextureToBuffer(enc,
				webgpu.TextureCopy{Texture: srcTex},
				webgpu.BufferCopy{Buffer: bufs[i], Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 4}},
				webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		}
		cb := dev.Finish(enc)
		return enc, cb
	}

	// Pass 1: exact cap (1 srcTex + 63 buffers = 64 touched entries) stays inline.
	enc1, cb1 := encodeTouches(wantInlineCap - 1)
	dev.mu.Lock()
	encRes1 := dev.handles[uint64(enc1)].(*encoderRes)
	cmdRes1 := dev.handles[uint64(cb1)].(*cmdBufRes)
	if len(cmdRes1.touched) != wantInlineCap {
		dev.mu.Unlock()
		t.Fatalf("cap pass touched=%d, want %d", len(cmdRes1.touched), wantInlineCap)
	}
	if &cmdRes1.touched[0] != &cmdRes1.inlineTouched[0] {
		dev.mu.Unlock()
		t.Fatal("exact inline cap pass allocated heap touched slice instead of using cmdBufRes.inlineTouched")
	}
	if encRes1.touchedSet != nil || encRes1.inlineTouched[0] != nil {
		dev.mu.Unlock()
		t.Fatal("encoder touched state was not cleared after Finish")
	}
	dev.mu.Unlock()

	dev.ReleaseCommandEncoder(enc1)
	dev.Submit(cb1)
	dev.ReleaseCommandBuffer(cb1)
	dev.WaitIdle()

	// Pass 2: cap+1 (1 srcTex + 64 buffers = 65 touched entries) spills to heap slice
	// and transfers ownership without re-copying while reusing pooled objects.
	enc2, cb2 := encodeTouches(wantInlineCap)
	dev.mu.Lock()
	encRes2 := dev.handles[uint64(enc2)].(*encoderRes)
	cmdRes2 := dev.handles[uint64(cb2)].(*cmdBufRes)
	if len(cmdRes2.touched) != wantInlineCap+1 {
		dev.mu.Unlock()
		t.Fatalf("cap+1 pass touched=%d, want %d", len(cmdRes2.touched), wantInlineCap+1)
	}
	if &cmdRes2.touched[0] == &cmdRes2.inlineTouched[0] {
		dev.mu.Unlock()
		t.Fatal("cap+1 pass unexpectedly pointed into inlineTouched")
	}
	if encRes2.touchedSet != nil || encRes2.inlineTouched[0] != nil {
		dev.mu.Unlock()
		t.Fatal("encoder touchedSet/inlineTouched not cleared after slow-path Finish")
	}
	dev.mu.Unlock()

	dev.ReleaseCommandEncoder(enc2)
	dev.Submit(cb2)
	dev.ReleaseCommandBuffer(cb2)
	dev.WaitIdle()

	dev.mu.Lock()
	for i := range wantInlineCap {
		if seq := dev.handles[uint64(bufs[i])].(*bufferRes).lastSubmitSeq; seq != 2 {
			dev.mu.Unlock()
			t.Fatalf("buffer[%d].lastSubmitSeq = %d, want 2", i, seq)
		}
	}
	dev.mu.Unlock()

	// Pass 3: small follow-up reusing the same pooled encoder & command buffer
	// returns cleanly to the zero-alloc inline fast path.
	enc3, cb3 := encodeTouches(2)
	dev.mu.Lock()
	cmdRes3 := dev.handles[uint64(cb3)].(*cmdBufRes)
	if len(cmdRes3.touched) != 3 || &cmdRes3.touched[0] != &cmdRes3.inlineTouched[0] {
		dev.mu.Unlock()
		t.Fatalf("reuse pass len=%d inline=%v, want len=3 inline=true",
			len(cmdRes3.touched), len(cmdRes3.touched) > 0 && &cmdRes3.touched[0] == &cmdRes3.inlineTouched[0])
	}
	dev.mu.Unlock()

	dev.ReleaseCommandEncoder(enc3)
	dev.Submit(cb3)
	dev.ReleaseCommandBuffer(cb3)
	dev.WaitIdle()
	if dev.Fault() != nil {
		t.Fatalf("unexpected fault: %v", dev.Fault())
	}
}

func TestStackRel16CapAndOverflowSlowPaths(t *testing.T) {
	t.Run("DrainCompletedSlotsCap16AndOverflow18", func(t *testing.T) {
		for _, numBufs := range []int{15, 18} { // +1 command buffer = 16 (cap) and 19 (cap+3)
			dev := openDeviceWithInFlight(t, 2)
			gate := make(chan struct{})
			arrived := make(chan struct{}, 1)
			setCompletionGateForTest(t, func(devID, _ uint64, seq uint64, abort <-chan struct{}) {
				if devID != dev.id || seq != 1 {
					return
				}
				select {
				case arrived <- struct{}{}:
				default:
				}
				select {
				case <-gate:
				case <-abort:
				}
			})

			srcTex := dev.CreateTexture(webgpu.TextureDescriptor{
				Usage:  webgpu.TextureUsageCopySource,
				Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
				Format: webgpu.TextureFormatRGBA8Unorm,
			})
			bufs := make([]webgpu.Buffer, numBufs)
			enc := dev.CreateCommandEncoder()
			for i := range bufs {
				bufs[i] = dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 4 * 256})
				dev.CopyTextureToBuffer(enc,
					webgpu.TextureCopy{Texture: srcTex},
					webgpu.BufferCopy{Buffer: bufs[i], Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 4}},
					webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
			}
			cb := dev.Finish(enc)
			dev.ReleaseCommandEncoder(enc)
			dev.Submit(cb)
			dev.ReleaseCommandBuffer(cb)

			// Release all buffers while seq=1 is gated so all defer into inFlight.deferred.
			for _, b := range bufs {
				dev.ReleaseBuffer(b)
			}
			dev.ReleaseTexture(srcTex)
			<-arrived

			if snap := dev.snapshot(); snap.deferred < numBufs {
				close(gate)
				dev.Close()
				t.Fatalf("numBufs=%d: expected >=%d deferred releases, got %+v", numBufs, numBufs, snap)
			}

			close(gate)
			dev.WaitIdle()
			if snap := dev.snapshot(); snap.inFlight != 0 || snap.deferred != 0 || snap.liveHandles != 0 {
				dev.Close()
				t.Fatalf("numBufs=%d: leaked after drainCompletedSlots: %+v", numBufs, snap)
			}
			dev.Close()
		}
	})

	t.Run("FlushDeferredCap16AndOverflow18", func(t *testing.T) {
		for _, force := range []bool{false, true} {
			for _, count := range []int{16, 18} {
				dev := openRequiredDevice(t)
				baseBuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 16})
				dev.mu.Lock()
				mtlObj := dev.handles[uint64(baseBuf)].(*bufferRes).mtlBuf
				dev.mu.Unlock()

				seq := uint64(0)
				if force {
					seq = 99
				}
				dev.inFlight.mu.Lock()
				for range count {
					dev.inFlight.deferred = append(dev.inFlight.deferred, deferredObj{seq: seq, obj: dev.rt.retain(mtlObj)})
				}
				dev.inFlight.mu.Unlock()

				dev.flushDeferred(force)
				if snap := dev.snapshot(); snap.deferred != 0 {
					dev.ReleaseBuffer(baseBuf)
					dev.Close()
					t.Fatalf("force=%v count=%d: remaining deferred=%d, want 0", force, count, snap.deferred)
				}
				dev.ReleaseBuffer(baseBuf)
				dev.Close()
			}
		}
	})

	t.Run("DrainInFlightCloseOverflow18AndWaitIdleAbortOverflow17", func(t *testing.T) {
		// 1) drainInFlight(true) via Close with 18 pending deferred releases (> stackRel cap 16).
		devClose := openDeviceWithInFlight(t, 2)
		gate := make(chan struct{})
		defer close(gate)
		arrived := make(chan struct{}, 1)
		setCompletionGateForTest(t, func(devID, _ uint64, seq uint64, abort <-chan struct{}) {
			if devID != devClose.id || seq != 1 {
				return
			}
			select {
			case arrived <- struct{}{}:
			default:
			}
			select {
			case <-gate:
			case <-abort:
			}
		})
		srcTex := devClose.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		enc := devClose.CreateCommandEncoder()
		bufs := make([]webgpu.Buffer, 18)
		for i := range bufs {
			bufs[i] = devClose.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 4 * 256})
			devClose.CopyTextureToBuffer(enc,
				webgpu.TextureCopy{Texture: srcTex},
				webgpu.BufferCopy{Buffer: bufs[i], Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 4}},
				webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		}
		cb := devClose.Finish(enc)
		devClose.ReleaseCommandEncoder(enc)
		devClose.Submit(cb)
		devClose.ReleaseCommandBuffer(cb)
		for _, b := range bufs {
			devClose.ReleaseBuffer(b)
		}
		devClose.ReleaseTexture(srcTex)
		<-arrived
		devClose.Close()
		if snap := devClose.snapshot(); snap.deferred != 0 || snap.inFlight != 0 || snap.liveHandles != 0 {
			t.Fatalf("Close overflow left residue: %+v", snap)
		}

		// 2) drainInFlight(false) via WaitIdle abort with 17 completed deferred releases (> stackRel cap 16).
		devWait := openDeviceWithInFlight(t, 2)
		defer devWait.Close()
		baseBuf := devWait.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 16})
		devWait.mu.Lock()
		mtlObj := devWait.handles[uint64(baseBuf)].(*bufferRes).mtlBuf
		devWait.mu.Unlock()
		devWait.inFlight.mu.Lock()
		for range 17 {
			devWait.inFlight.deferred = append(devWait.inFlight.deferred, deferredObj{seq: 0, obj: devWait.rt.retain(mtlObj)})
		}
		devWait.inFlight.mu.Unlock()
		devWait.LoseDevice()
		devWait.WaitIdle()
		if snap := devWait.snapshot(); snap.deferred != 0 {
			t.Fatalf("WaitIdle overflow left deferred=%d, want 0", snap.deferred)
		}
		devWait.ReleaseBuffer(baseBuf)
	})
}

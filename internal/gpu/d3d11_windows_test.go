//go:build windows && (amd64 || arm64)

package gpu

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/d3d11native"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func openD3D11TestDevice(tb testing.TB) *d3d11native.Device {
	tb.Helper()
	dev, err := d3d11native.Open()
	if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, d3d11native.ErrUnsupported) {
		if os.Getenv("AMBI_REQUIRE_GPU") == "1" || os.Getenv("AMBI_GUI_TESTS") == "1" {
			tb.Fatalf("D3D11 required but Open failed: %v", err)
		}
		tb.Skipf("D3D11 unavailable: %v", err)
	}
	if err != nil {
		tb.Fatalf("d3d11native.Open failed: %v", err)
	}
	tb.Cleanup(func() {
		if ferr := dev.Fault(); ferr != nil {
			tb.Errorf("d3d11native device fault: %v", ferr)
		}
		dev.Close()
	})
	return dev
}

func makeQuadInstanceBytes(x, y, w, h float32, fill, border, radii, params, edges [4]float32) []byte {
	var buf [96]byte
	vals := [6][4]float32{
		{x, y, w, h},
		fill,
		border,
		radii,
		params,
		edges,
	}
	for i := range vals {
		for j := range 4 {
			binary.LittleEndian.PutUint32(buf[(i*4+j)*4:], math.Float32bits(vals[i][j]))
		}
	}
	return buf[:]
}

func renderSingleQuadScene(t *testing.T, dev webgpu.RenderDevice, w, h uint32, fmt webgpu.TextureFormat, instances []byte, scissor [4]uint32, subMaskData []byte, maskLayout webgpu.TextureDataLayout, maskOrigin webgpu.Origin3D, maskExtent webgpu.Extent3D, secondDrawOffset uint64) []byte {
	t.Helper()
	mod := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Label: "ambi", Code: shaderSource})
	if mod == 0 {
		t.Fatalf("CreateShaderModule failed: %v", dev.Fault())
	}
	defer dev.ReleaseShaderModule(mod)

	bgl0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		Label:      "group0",
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	if bgl0 == 0 {
		t.Fatalf("CreateBindGroupLayout failed: %v", dev.Fault())
	}
	defer dev.ReleaseBindGroupLayout(bgl0)

	pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
		Label: "layout0", BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0},
	})
	if pl == 0 {
		t.Fatalf("CreatePipelineLayout failed: %v", dev.Fault())
	}
	defer dev.ReleasePipelineLayout(pl)

	attrs := make([]webgpu.VertexAttribute, 6)
	for i := range attrs {
		attrs[i] = webgpu.VertexAttribute{Offset: uint64(i * 16), ShaderLocation: uint32(i)}
	}
	pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Label: "quad", Layout: pl, Module: mod,
		VertexEntry: "vs_quad", FragmentEntry: "fs_quad",
		ArrayStride: 96, Attributes: attrs,
		Format: fmt, SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
	})
	if pipe == 0 {
		t.Fatalf("CreateRenderPipeline(quad) failed: %v", dev.Fault())
	}
	defer dev.ReleaseRenderPipeline(pipe)

	vpBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
		Label: "vp", Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16,
	})
	defer dev.ReleaseBuffer(vpBuf)
	var vpBytes [16]byte
	binary.LittleEndian.PutUint32(vpBytes[0:4], math.Float32bits(float32(w)))
	binary.LittleEndian.PutUint32(vpBytes[4:8], math.Float32bits(float32(h)))
	dev.WriteBuffer(vpBuf, 0, vpBytes[:])

	maskTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Label:  "mask",
		Usage:  webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopyDestination,
		Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA32Float,
	})
	defer dev.ReleaseTexture(maskTex)
	if len(subMaskData) > 0 {
		dev.WriteTexture(webgpu.TextureCopy{Texture: maskTex, Origin: maskOrigin}, subMaskData, maskLayout, maskExtent)
	}
	maskView := dev.CreateTextureView(maskTex)
	defer dev.ReleaseTextureView(maskView)

	bg0 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Label: "bg0", Layout: bgl0, EntryCount: 2,
		Entries: [4]webgpu.BindGroupEntry{
			{Binding: 0, Buffer: vpBuf, Offset: 0, Size: webgpu.WholeSize},
			{Binding: 1, TextureView: maskView},
		},
	})
	if bg0 == 0 {
		t.Fatalf("CreateBindGroup failed: %v", dev.Fault())
	}
	defer dev.ReleaseBindGroup(bg0)

	vb := dev.CreateBuffer(webgpu.BufferDescriptor{
		Label: "vb", Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: uint64(len(instances)),
	})
	defer dev.ReleaseBuffer(vb)
	dev.WriteBuffer(vb, 0, instances)

	rt := dev.CreateTexture(webgpu.TextureDescriptor{
		Label: "rt", Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size: webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1}, Format: fmt,
	})
	defer dev.ReleaseTexture(rt)
	rtView := dev.CreateTextureView(rt)
	defer dev.ReleaseTextureView(rtView)

	bpr := uint32(readbackStride(int(w)))
	rb := dev.CreateBuffer(webgpu.BufferDescriptor{
		Label: "rb", Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: uint64(bpr * h),
	})
	defer dev.ReleaseBuffer(rb)

	enc := dev.CreateCommandEncoder()
	pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
			ClearValue: webgpu.Color{Red: 0.1, Green: 0.15, Blue: 0.2, Alpha: 1.0},
		},
	})
	dev.SetPipeline(pass, pipe)
	dev.SetBindGroup(pass, 0, bg0)
	dev.SetVertexBuffer(pass, 0, vb, 0, webgpu.WholeSize)
	dev.SetScissorRect(pass, scissor[0], scissor[1], scissor[2], scissor[3])
	dev.Draw(pass, 6, 1, 0, 0)
	if secondDrawOffset > 0 {
		// Exercise VB dirty-key offset change (same buffer handle and stride, different offset).
		dev.SetVertexBuffer(pass, 0, vb, secondDrawOffset, uint64(len(instances))-secondDrawOffset)
		dev.Draw(pass, 6, 1, 0, 0)
	}
	dev.EndRenderPass(pass)
	dev.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: rt},
		webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: bpr, RowsPerImage: h}},
		webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1})
	cmd := dev.Finish(enc)
	if cmd == 0 {
		t.Fatalf("Finish failed: %v", dev.Fault())
	}
	dev.Submit(cmd)

	pixels := make([]byte, w*h*4)
	var readErr error
	dev.MapRead(rb, 0, uint64(bpr*h), func(data []byte, err error) {
		readErr = err
		if err != nil {
			return
		}
		for y := range h {
			copy(pixels[y*w*4:(y+1)*w*4], data[y*bpr:y*bpr+w*4])
		}
	})
	if readErr != nil {
		t.Fatalf("MapRead failed: %v", readErr)
	}
	return pixels
}

func TestD3D11QuadOffscreenAndParityAgainstWGPU(t *testing.T) {
	d3d := openD3D11TestDevice(t)
	wgpuDev := openWGPU(t)
	defer wgpuDev.Close()

	// Two overlapping quads: opaque rounded rect + translucent blend rect drawn via VB offset switch.
	q1 := makeQuadInstanceBytes(
		4, 4, 24, 16,
		[4]float32{0.9, 0.25, 0.2, 1.0},
		[4]float32{1.0, 0.9, 0.2, 1.0},
		[4]float32{4, 4, 4, 4},
		[4]float32{0, -1, 0, 0},
		[4]float32{2, 2, 2, 2},
	)
	q2 := makeQuadInstanceBytes(
		12, 8, 20, 18,
		[4]float32{0.2, 0.6, 0.95, 0.5},
		[4]float32{0, 0, 0, 0},
		[4]float32{2, 2, 2, 2},
		[4]float32{0, -1, 0, 0},
		[4]float32{0, 0, 0, 0},
	)
	instances := append(append([]byte(nil), q1...), q2...)

	// Upload a 2x2 sub-region at non-zero origin (1,1) with truncated last row (no trailing padding).
	subMask := make([]byte, 80+32) // row0 (32B) + 48B pad + row1 (32B, no trailing pad)
	for i := range 32 {
		subMask[i] = 0
		subMask[80+i] = 0
	}
	maskLayout := webgpu.TextureDataLayout{BytesPerRow: 80, RowsPerImage: 2}
	maskOrigin := webgpu.Origin3D{X: 1, Y: 1}
	maskExtent := webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1}

	const w, h = 40, 32
	// Narrow scissor clips the right edge of q1/q2 and the bottom edge of q2.
	scissor := [4]uint32{2, 2, 18, 16}
	gotD3D := renderSingleQuadScene(t, d3d, w, h, webgpu.TextureFormatBGRA8Unorm, instances, scissor, subMask, maskLayout, maskOrigin, maskExtent, 96)
	gotWGPU := renderSingleQuadScene(t, wgpuDev, w, h, webgpu.TextureFormatBGRA8Unorm, instances, scissor, subMask, maskLayout, maskOrigin, maskExtent, 96)

	maxDiff := 0
	for i := range gotD3D {
		d := int(gotD3D[i]) - int(gotWGPU[i])
		if d < 0 {
			d = -d
		}
		if d > maxDiff {
			maxDiff = d
		}
	}
	t.Logf("quad parity D3D11(%s) vs WGPU(%s): max channel diff = %d LSB",
		d3d.AdapterInfo().Name, wgpuDev.AdapterInfo().Name, maxDiff)
	if maxDiff > 1 {
		t.Fatalf("quad pixel diff %d LSB exceeds <= 1 LSB threshold", maxDiff)
	}
	pixelAt := func(px, py uint32) [4]byte {
		off := (py*w + px) * 4
		return [4]byte{gotD3D[off], gotD3D[off+1], gotD3D[off+2], gotD3D[off+3]}
	}
	clearPx := pixelAt(0, 0)
	insideQ1 := pixelAt(10, 10)
	insideOverlap := pixelAt(16, 12)
	clippedRight := pixelAt(24, 12)
	clippedBottom := pixelAt(14, 22)
	if insideQ1 == clearPx {
		t.Fatalf("inside scissor q1 pixel (10,10)=%v equals clear pixel %v", insideQ1, clearPx)
	}
	if insideOverlap == clearPx || insideOverlap == insideQ1 {
		t.Fatalf("inside scissor overlap pixel (16,12)=%v did not blend q2 over q1=%v (clear=%v)", insideOverlap, insideQ1, clearPx)
	}
	if clippedRight != clearPx {
		t.Fatalf("right-clipped pixel (24,12)=%v escaped scissor [2,2,18,16], want clear=%v", clippedRight, clearPx)
	}
	if clippedBottom != clearPx {
		t.Fatalf("bottom-clipped pixel (14,22)=%v escaped scissor [2,2,18,16], want clear=%v", clippedBottom, clearPx)
	}
}

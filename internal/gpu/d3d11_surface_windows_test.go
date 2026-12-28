//go:build windows && (amd64 || arm64)

package gpu

import (
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"golang.org/x/sys/windows"
)

var gpuSwapchainEverCreated atomic.Bool

func loadedD3D11RuntimeDLLs(t *testing.T) map[string]bool {
	t.Helper()
	proc := windows.CurrentProcess()
	mods := make([]windows.Handle, 512)
	var needed uint32
	ptrSize := uint32(unsafe.Sizeof(mods[0]))
	for range 8 {
		cb := uint32(len(mods)) * ptrSize
		if err := windows.EnumProcessModules(proc, &mods[0], cb, &needed); err != nil {
			t.Fatalf("EnumProcessModules: %v", err)
		}
		if needed <= cb {
			break
		}
		mods = make([]windows.Handle, int(needed/ptrSize)+64)
	}
	if needed > uint32(len(mods))*ptrSize {
		t.Fatalf("EnumProcessModules buffer remained too small (needed=%d cap=%d)", needed, uint32(len(mods))*ptrSize)
	}
	count := int(needed / ptrSize)
	out := make(map[string]bool, count)
	var nameBuf [260]uint16
	for i := range count {
		if err := windows.GetModuleBaseName(proc, mods[i], &nameBuf[0], uint32(len(nameBuf))); err != nil {
			t.Fatalf("GetModuleBaseName(%#x): %v", mods[i], err)
		}
		out[strings.ToLower(windows.UTF16ToString(nameBuf[:]))] = true
	}
	return out
}

func assertNoForbiddenPreSwapchainDLLs(t *testing.T, stage string) {
	t.Helper()
	mods := loadedD3D11RuntimeDLLs(t)
	banned := []string{"d3dcompiler_47.dll", "wgpu_native.dll"}
	if !gpuSwapchainEverCreated.Load() {
		banned = append([]string{"dcomp.dll"}, banned...)
	}
	for _, name := range banned {
		if mods[name] {
			t.Fatalf("forbidden runtime DLL loaded at %s: %s", stage, name)
		}
	}
}

// assertNoForbiddenPostSwapchainDLLs enforces zero d3dcompiler_47.dll and zero
// wgpu_native.dll after CreateSwapChainForHwnd. Windows 11 Build 26300's
// dxgi.dll implicitly loads system dcomp.dll for Flip-Model presentation (D4565 W3-1-A).
func assertNoForbiddenPostSwapchainDLLs(t *testing.T) {
	t.Helper()
	mods := loadedD3D11RuntimeDLLs(t)
	for _, name := range []string{"d3dcompiler_47.dll", "wgpu_native.dll"} {
		if mods[name] {
			t.Fatalf("forbidden runtime DLL loaded after ConfigureSurface: %s", name)
		}
	}
}

func TestD3D11SurfaceQuadPresentAndResize(t *testing.T) {
	win, target := newWin32Window(t, 128, 96)
	rawDev := openD3D11TestDevice(t)
	var dev webgpu.Device = rawDev
	assertNoForbiddenPreSwapchainDLLs(t, "after Open")

	surf, err := dev.CreateSurface(target)
	if err != nil {
		t.Fatalf("CreateSurface: %v", err)
	}
	defer dev.ReleaseSurface(surf)
	assertNoForbiddenPreSwapchainDLLs(t, "after CreateSurface")

	caps := dev.SurfaceCapabilities(surf)
	if len(caps.Formats) == 0 {
		t.Fatal("SurfaceCapabilities returned empty Formats")
	}
	format := caps.Formats[0]
	cfg := webgpu.SurfaceConfiguration{
		Format:    format,
		Usage:     webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Width:     128,
		Height:    96,
		AlphaMode: webgpu.AlphaModeOpaque,
	}
	gpuSwapchainEverCreated.Store(true)
	dev.ConfigureSurface(surf, cfg)
	if ferr := dev.Fault(); ferr != nil {
		t.Fatalf("ConfigureSurface fault: %v", ferr)
	}

	mod := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Label: "ambi", Code: shaderSource})
	if mod == 0 {
		t.Fatalf("CreateShaderModule failed: %v", dev.Fault())
	}
	defer dev.ReleaseShaderModule(mod)

	bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		Label:      "group0",
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	defer dev.ReleaseBindGroupLayout(bgl)
	pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
		Label: "layout0", BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl},
	})
	defer dev.ReleasePipelineLayout(pl)
	attrs := make([]webgpu.VertexAttribute, 6)
	for i := range attrs {
		attrs[i] = webgpu.VertexAttribute{Offset: uint64(i * 16), ShaderLocation: uint32(i)}
	}
	pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Label: "quad", Layout: pl, Module: mod,
		VertexEntry: "vs_quad", FragmentEntry: "fs_quad",
		ArrayStride: 96, Attributes: attrs,
		Format: format, SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
	})
	if pipe == 0 {
		t.Fatalf("CreateRenderPipeline(quad) failed: %v", dev.Fault())
	}
	defer dev.ReleaseRenderPipeline(pipe)

	vpBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination,
		Size:  256,
	})
	defer dev.ReleaseBuffer(vpBuf)
	maskTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopyDestination,
		Size:   webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatR8Unorm,
	})
	defer dev.ReleaseTexture(maskTex)
	dev.WriteTexture(
		webgpu.TextureCopy{Texture: maskTex},
		[]byte{255},
		webgpu.TextureDataLayout{BytesPerRow: 1},
		webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1},
	)
	maskView := dev.CreateTextureView(maskTex)
	defer dev.ReleaseTextureView(maskView)
	bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl, EntryCount: 2,
		Entries: [4]webgpu.BindGroupEntry{
			{Binding: 0, Buffer: vpBuf, Offset: 0, Size: 16},
			{Binding: 1, TextureView: maskView},
		},
	})
	defer dev.ReleaseBindGroup(bg)
	vbData := makeQuadInstanceBytes(16, 16, 64, 48, [4]float32{0.2, 0.7, 0.9, 1}, [4]float32{}, [4]float32{}, [4]float32{0, 0, 0, 0}, [4]float32{0, 0, 128, 96})
	vb := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination,
		Size:  uint64(len(vbData)),
	})
	defer dev.ReleaseBuffer(vb)
	dev.WriteBuffer(vb, 0, vbData)

	readback := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination,
		Size:  256,
	})
	defer dev.ReleaseBuffer(readback)

	renderFrame := func(w, h uint32) {
		var vpBytes [16]byte
		binary.LittleEndian.PutUint32(vpBytes[0:], math.Float32bits(float32(w)))
		binary.LittleEndian.PutUint32(vpBytes[4:], math.Float32bits(float32(h)))
		dev.WriteBuffer(vpBuf, 0, vpBytes[:])
		tex, st := dev.CurrentTexture(surf)
		if st != webgpu.SurfaceStatusOptimal || tex == 0 {
			t.Fatalf("CurrentTexture = (%d, %v)", tex, st)
		}
		view := dev.CreateTextureView(tex)
		enc := dev.CreateCommandEncoder()
		pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{
				View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
				ClearValue: webgpu.Color{Red: 0.05, Green: 0.08, Blue: 0.12, Alpha: 1},
			},
		})
		dev.SetPipeline(pass, pipe)
		dev.SetBindGroup(pass, 0, bg)
		dev.SetVertexBuffer(pass, 0, vb, 0, webgpu.WholeSize)
		dev.SetScissorRect(pass, 0, 0, w, h)
		dev.Draw(pass, 6, 1, 0, 0)
		dev.EndRenderPass(pass)
		dev.CopyTextureToBuffer(
			enc,
			webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: 32, Y: 32}},
			webgpu.BufferCopy{Buffer: readback, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}},
			webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1},
		)
		cmd := dev.Finish(enc)
		dev.Submit(cmd)
		dev.ReleaseCommandBuffer(cmd)
		var px [4]byte
		var mapErr error
		dev.MapRead(readback, 0, 4, func(data []byte, err error) {
			mapErr = err
			copy(px[:], data)
		})
		if mapErr != nil {
			t.Fatalf("MapRead(%dx%d): %v", w, h, mapErr)
		}
		var r, g, b uint8
		if format == webgpu.TextureFormatBGRA8Unorm {
			b, g, r = px[0], px[1], px[2]
		} else {
			r, g, b = px[0], px[1], px[2]
		}
		// Quad covers [16..80, 16..64] filled with (0.2, 0.7, 0.9); clear is (0.05, 0.08, 0.12).
		if r < 30 || g < 140 || b < 190 {
			t.Fatalf("%s", fmt.Sprintf("quad center pixel mismatch at %dx%d (fmt=%d): got RGB=(%d,%d,%d), want non-clear near (51,179,230)", w, h, format, r, g, b))
		}
		if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOptimal {
			t.Fatalf("Present(%dx%d) = %v, want Optimal", w, h, pst)
		}
		dev.ReleaseTextureView(view)
		win.pump()
	}

	renderFrame(128, 96)
	win.resize(192, 144)
	cfg.Width, cfg.Height = 192, 144
	gpuSwapchainEverCreated.Store(true)
	dev.ConfigureSurface(surf, cfg)
	renderFrame(192, 144)
	assertNoForbiddenPostSwapchainDLLs(t)
}

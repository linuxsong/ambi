//go:build ambimetalbench && darwin && arm64 && !ios

package metalprobe

import (
	"os"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

// Only the offscreen subset is supported. No surfaces, atlas migration or
// multiple submissions in flight. Handles for Metal resources are ObjC IDs.
// Layouts are implicit in the generated MSL and the fixed binding map.
type nativeDevice struct {
	metal
	t             testing.TB
	pool, pending objc.ID
	groups        map[webgpu.BindGroup]webgpu.BindGroupDescriptor
	next          uint64
}

func openNative(t testing.TB, init *startup) *nativeDevice {
	start := time.Now()
	var lib uintptr
	for _, name := range []string{"Foundation", "Metal"} {
		var err error
		lib, err = purego.Dlopen("/System/Library/Frameworks/"+name+".framework/"+name, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			t.Fatal(err)
		}
		// Frameworks remain loaded, as does the wgpu library. Balance the
		// extra dlopen references on subsequent cycles in this process.
		if old := frameworks[name]; old != 0 {
			purego.Dlclose(lib)
			lib = old
		} else {
			frameworks[name] = lib
		}
	}
	var create func() objc.ID
	purego.RegisterLibFunc(&create, lib, "MTLCreateSystemDefaultDevice")
	init.Load = time.Since(start)
	start = time.Now()
	d := &nativeDevice{t: t, groups: make(map[webgpu.BindGroup]webgpu.BindGroupDescriptor)}
	d.pool = newPool(t)
	d.device = require(t, create(), "Metal device")
	d.queue = require(t, send(d.device, "newCommandQueue"), "queue")
	init.Device = time.Since(start)
	return d
}

var frameworks = map[string]uintptr{}

func newPool(t testing.TB) objc.ID {
	return require(t, send(objc.ID(objc.GetClass("NSAutoreleasePool")), "new"), "pool")
}
func (d *nativeDevice) AdapterInfo() webgpu.AdapterInfo {
	return webgpu.AdapterInfo{Name: description(send(d.device, "name")), Backend: webgpu.BackendMetal}
}
func (d *nativeDevice) Fault() error     { return nil }
func (d *nativeDevice) DeviceLost() bool { return false }
func (d *nativeDevice) Close() {
	d.WaitIdle()
	if len(d.groups) != 0 {
		d.t.Errorf("live bind groups: %d", len(d.groups))
	}
	send(d.queue, "release")
	send(d.device, "release")
	send(d.pool, "drain")
}

func (d *nativeDevice) CreateShaderModule(s webgpu.ShaderModuleDescriptor) webgpu.ShaderModule {
	var err objc.ID
	d.library = send(d.device, "newLibraryWithSource:options:error:", text(msl), objc.ID(0), &err)
	if d.library == 0 {
		d.t.Fatalf("compile MSL: %s", description(err))
	}
	return webgpu.ShaderModule(d.library)
}
func (d *nativeDevice) CreateRenderPipeline(p webgpu.RenderPipelineDescriptor) webgpu.RenderPipeline {
	return webgpu.RenderPipeline(d.newPipeline(d.t, p, rgba8Unorm))
}
func (d *nativeDevice) CreateSampler(s webgpu.SamplerDescriptor) webgpu.Sampler {
	return webgpu.Sampler(d.newSampler(d.t, s))
}
func (d *nativeDevice) CreateTexture(s webgpu.TextureDescriptor) webgpu.Texture {
	return webgpu.Texture(d.newTexture(d.t, s))
}
func (d *nativeDevice) CreateTextureView(v webgpu.Texture) webgpu.TextureView {
	return webgpu.TextureView(send(objc.ID(v), "retain"))
}
func (d *nativeDevice) CreateBuffer(s webgpu.BufferDescriptor) webgpu.Buffer {
	return webgpu.Buffer(require(d.t, send(d.device, "newBufferWithLength:options:", s.Size, uint64(0)), s.Label))
}
func (d *nativeDevice) CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor) webgpu.BindGroupLayout {
	d.next++
	return webgpu.BindGroupLayout(d.next)
}
func (d *nativeDevice) CreatePipelineLayout(webgpu.PipelineLayoutDescriptor) webgpu.PipelineLayout {
	d.next++
	return webgpu.PipelineLayout(d.next)
}
func (d *nativeDevice) BindGroupLayout(webgpu.RenderPipeline, uint32) webgpu.BindGroupLayout {
	panic("inferred layout outside probe")
}
func (d *nativeDevice) CreateBindGroup(s webgpu.BindGroupDescriptor) webgpu.BindGroup {
	d.next++
	h := webgpu.BindGroup(d.next)
	d.groups[h] = s
	return h
}
func (d *nativeDevice) ReleaseBindGroup(h webgpu.BindGroup)           { delete(d.groups, h) }
func (d *nativeDevice) ReleaseBindGroupLayout(webgpu.BindGroupLayout) {}
func (d *nativeDevice) ReleasePipelineLayout(webgpu.PipelineLayout)   {}
func (d *nativeDevice) ReleaseBuffer(h webgpu.Buffer)                 { send(objc.ID(h), "release") }
func (d *nativeDevice) ReleaseTexture(h webgpu.Texture)               { send(objc.ID(h), "release") }
func (d *nativeDevice) ReleaseTextureView(h webgpu.TextureView)       { send(objc.ID(h), "release") }
func (d *nativeDevice) ReleaseSampler(h webgpu.Sampler)               { send(objc.ID(h), "release") }
func (d *nativeDevice) ReleaseShaderModule(h webgpu.ShaderModule)     { send(objc.ID(h), "release") }
func (d *nativeDevice) ReleaseRenderPipeline(h webgpu.RenderPipeline) { send(objc.ID(h), "release") }

func contents(b webgpu.Buffer, offset, n uint64) []byte {
	size := uint64(send(objc.ID(b), "length"))
	if offset > size || n > size-offset {
		panic("Metal buffer range")
	}
	ptr := objc.Send[unsafe.Pointer](objc.ID(b), objc.RegisterName("contents"))
	return unsafe.Slice((*byte)(unsafe.Add(ptr, offset)), n)
}
func (d *nativeDevice) WriteBuffer(b webgpu.Buffer, off uint64, data []byte) {
	copy(contents(b, off, uint64(len(data))), data)
}
func (d *nativeDevice) MapRead(b webgpu.Buffer, off, n uint64, done func([]byte, error)) {
	d.WaitIdle()
	done(contents(b, off, n), nil)
}
func (d *nativeDevice) WriteTexture(dst webgpu.TextureCopy, data []byte, l webgpu.TextureDataLayout, s webgpu.Extent3D) {
	r := region{X: uint64(dst.Origin.X), Y: uint64(dst.Origin.Y), Width: uint64(s.Width), Height: uint64(s.Height), Depth: 1}
	send(objc.ID(dst.Texture), "replaceRegion:mipmapLevel:withBytes:bytesPerRow:", r, uint64(0), &data[l.Offset], uint64(l.BytesPerRow))
}
func (d *nativeDevice) CopyTextureToBuffer(c webgpu.CommandEncoder, src webgpu.TextureCopy, dst webgpu.BufferCopy, s webgpu.Extent3D) {
	type triple struct{ X, Y, Z uint64 }
	b := require(d.t, send(objc.ID(c), "blitCommandEncoder"), "blit")
	row := uint64(dst.Layout.BytesPerRow)
	send(b, "copyFromTexture:sourceSlice:sourceLevel:sourceOrigin:sourceSize:toBuffer:destinationOffset:destinationBytesPerRow:destinationBytesPerImage:",
		objc.ID(src.Texture), uint64(0), uint64(0), triple{}, triple{uint64(s.Width), uint64(s.Height), 1}, objc.ID(dst.Buffer), dst.Layout.Offset, row, row*uint64(s.Height))
	send(b, "endEncoding")
}
func (d *nativeDevice) CopyTextureToTexture(webgpu.CommandEncoder, webgpu.TextureCopy, webgpu.TextureCopy, webgpu.Extent3D) {
	panic("atlas migration outside probe")
}

func (d *nativeDevice) CreateCommandEncoder() webgpu.CommandEncoder {
	return webgpu.CommandEncoder(require(d.t, send(d.queue, "commandBuffer"), "command buffer"))
}
func (d *nativeDevice) BeginRenderPass(c webgpu.CommandEncoder, desc webgpu.RenderPassDescriptor) webgpu.RenderPassEncoder {
	ca := desc.ColorAttachment
	if ca.LoadOperation != webgpu.LoadOperationClear || ca.StoreOperation != webgpu.StoreOperationStore {
		d.t.Fatal("unsupported pass")
	}
	pass := send(objc.ID(objc.GetClass("MTLRenderPassDescriptor")), "renderPassDescriptor")
	color := send(send(pass, "colorAttachments"), "objectAtIndexedSubscript:", uint64(0))
	send(color, "setTexture:", objc.ID(ca.View))
	send(color, "setLoadAction:", uint64(2))
	send(color, "setClearColor:", ca.ClearValue)
	send(color, "setStoreAction:", uint64(1))
	return webgpu.RenderPassEncoder(require(d.t, send(objc.ID(c), "renderCommandEncoderWithDescriptor:", pass), "render pass"))
}
func (d *nativeDevice) SetPipeline(p webgpu.RenderPassEncoder, h webgpu.RenderPipeline) {
	send(objc.ID(p), "setRenderPipelineState:", objc.ID(h))
}
func (d *nativeDevice) SetBindGroup(p webgpu.RenderPassEncoder, index uint32, h webgpu.BindGroup) {
	g, ok := d.groups[h]
	if !ok {
		d.t.Fatal("missing bind group")
	}
	for _, e := range g.Entries[:g.EntryCount] {
		switch {
		case index == 0 && e.Binding == 0 && e.Buffer != 0:
			send(objc.ID(p), "setVertexBuffer:offset:atIndex:", objc.ID(e.Buffer), e.Offset, uint64(0))
		case (index == 0 && e.Binding == 1 || index == 1 && e.Binding == 0) && e.TextureView != 0:
			send(objc.ID(p), "setFragmentTexture:atIndex:", objc.ID(e.TextureView), uint64(index))
		case index == 1 && e.Binding == 1 && e.Sampler != 0:
			send(objc.ID(p), "setFragmentSamplerState:atIndex:", objc.ID(e.Sampler), uint64(0))
		default:
			d.t.Fatalf("unsupported binding %d: %+v", index, e)
		}
	}
}
func (d *nativeDevice) SetVertexBuffer(p webgpu.RenderPassEncoder, slot uint32, b webgpu.Buffer, offset, size uint64) {
	if slot != 0 {
		d.t.Fatal("unexpected vertex slot")
	}
	send(objc.ID(p), "setVertexBuffer:offset:atIndex:", objc.ID(b), offset, uint64(1))
}
func (d *nativeDevice) SetScissorRect(p webgpu.RenderPassEncoder, x, y, w, h uint32) {
	send(objc.ID(p), "setScissorRect:", struct{ X, Y, W, H uint64 }{uint64(x), uint64(y), uint64(w), uint64(h)})
}
func (d *nativeDevice) Draw(p webgpu.RenderPassEncoder, n, count, first, base uint32) {
	send(objc.ID(p), "drawPrimitives:vertexStart:vertexCount:instanceCount:baseInstance:", uint64(3), uint64(first), uint64(n), uint64(count), uint64(base))
}
func (d *nativeDevice) EndRenderPass(p webgpu.RenderPassEncoder) { send(objc.ID(p), "endEncoding") }
func (d *nativeDevice) Finish(c webgpu.CommandEncoder) webgpu.CommandBuffer {
	return webgpu.CommandBuffer(c)
}

// These handles alias a single autoreleased MTLCommandBuffer.
func (d *nativeDevice) ReleaseCommandEncoder(webgpu.CommandEncoder) {}
func (d *nativeDevice) ReleaseCommandBuffer(webgpu.CommandBuffer)   {}
func (d *nativeDevice) Submit(c webgpu.CommandBuffer) {
	if c == 0 {
		return
	}
	if d.pending != 0 {
		d.t.Fatal("more than one frame in flight")
	}
	d.pending = objc.ID(c)
	send(d.pending, "commit")
}
func (d *nativeDevice) WaitIdle() {
	if d.pending == 0 {
		return
	}
	send(d.pending, "waitUntilCompleted")
	if send(d.pending, "status") != 4 {
		d.t.Fatalf("Metal: %s", description(send(d.pending, "error")))
	}
	d.pending = 0
}

func (*nativeDevice) CreateSurface(platform.SurfaceTarget) (webgpu.Surface, error) { panic("headless") }
func (*nativeDevice) SurfaceCapabilities(webgpu.Surface) webgpu.SurfaceCapabilities {
	panic("headless")
}
func (*nativeDevice) ConfigureSurface(webgpu.Surface, webgpu.SurfaceConfiguration) { panic("headless") }
func (*nativeDevice) UnconfigureSurface(webgpu.Surface)                            { panic("headless") }
func (*nativeDevice) CurrentTexture(webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	panic("headless")
}
func (*nativeDevice) Present(webgpu.Surface) webgpu.SurfaceStatus { panic("headless") }
func (*nativeDevice) ReleaseSurface(webgpu.Surface)               { panic("headless") }

func init() {
	openers["metal"] = func(t testing.TB, s *startup) webgpu.Device { return openNative(t, s) }
	framePool = func(t testing.TB) func() { pool := newPool(t); return func() { send(pool, "drain") } }
	readMemory = darwinMemory
}

// Darwin's proc_pid_rusage(RUSAGE_INFO_V0) reports physical footprint in
// bytes, including memory outside Go. Do not add the GPU or Go counters.
func darwinMemory(t testing.TB, d webgpu.Device, m *memory) {
	var rusage func(int32, int32, *[12]uint64) int32
	purego.RegisterLibFunc(&rusage, purego.RTLD_DEFAULT, "proc_pid_rusage")
	// UUID (16 bytes), user/system, wakeups (2), pageins, wired, resident,
	// physical footprint, start and exit timestamps.
	var usage [12]uint64
	if rusage(int32(os.Getpid()), 0, &usage) != 0 || usage[9] == 0 {
		t.Fatal("proc_pid_rusage failed")
	}
	m.PhysicalBytes = usage[9]
	if dev, ok := d.(*nativeDevice); ok {
		n := uint64(send(dev.device, "currentAllocatedSize"))
		m.GPUBytes = &n
	}
}

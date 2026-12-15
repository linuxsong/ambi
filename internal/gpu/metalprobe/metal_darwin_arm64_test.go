//go:build darwin && arm64 && !ios

package metalprobe

import (
	"image"
	"runtime"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/scene"
)

// A probe-only shader, not a second implementation of Ambi's WGSL system.
// Position and color occupy two float4s per instance. Convert the straight
// source alpha exactly once before premultiplied source-over blending.
const msl = `
#include <metal_stdlib>
using namespace metal;
struct Quad { float4 rect; float4 fill; };
struct Out { float4 position [[position]]; float4 color; };
vertex Out probeVS(uint v [[vertex_id]], uint i [[instance_id]],
                   device const Quad *items [[buffer(0)]],
                   constant float2 &size [[buffer(1)]]) {
    float2 corner = float2(float(v & 1u), float(v >> 1u));
    Quad q = items[i];
    float2 pixel = q.rect.xy + corner * q.rect.zw;
    float2 clip = pixel / size * float2(2, -2) + float2(-1, 1);
    return {float4(clip, 0, 1), float4(q.fill.rgb * q.fill.a, q.fill.a)};
}
fragment float4 probeFS(Out in [[stage_in]]) { return in.color; }
`

func send(id objc.ID, name string, args ...any) objc.ID {
	return id.Send(objc.RegisterName(name), args...)
}

func text(s string) objc.ID {
	return send(objc.ID(objc.GetClass("NSString")), "stringWithUTF8String:", s)
}

func description(id objc.ID) string {
	if id == 0 {
		return "(no diagnostic)"
	}
	return objc.Send[string](send(id, "description"), objc.RegisterName("UTF8String"))
}

func require(t *testing.T, id objc.ID, op string) objc.ID {
	t.Helper()
	if id == 0 {
		t.Fatalf("%s returned nil", op)
	}
	return id
}

const (
	rgba8Unorm          = uint64(70)
	blendOne            = uint64(1)
	oneMinusSourceAlpha = uint64(5)
)

type metal struct{ device, queue, pipeline objc.ID }

// Keep ownership, command completion and pool draining on a single thread.
// All +new/+create results are released even when a comparison fails.
func withMetal(t *testing.T, run func(m metal)) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// Frameworks own Objective-C classes for the life of this process.
	framework := func(name string) uintptr {
		lib, err := purego.Dlopen("/System/Library/Frameworks/"+name+".framework/"+name, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			t.Fatal(err)
		}
		return lib
	}
	framework("Foundation")
	lib := framework("Metal")
	var create func() objc.ID
	purego.RegisterLibFunc(&create, lib, "MTLCreateSystemDefaultDevice")
	pool := require(t, send(objc.ID(objc.GetClass("NSAutoreleasePool")), "new"), "pool")
	defer send(pool, "drain")
	device := require(t, create(), "MTLCreateSystemDefaultDevice")
	defer send(device, "release")
	t.Logf("Metal device=%s", description(send(device, "name")))
	queue := require(t, send(device, "newCommandQueue"), "newCommandQueue")
	defer send(queue, "release")
	pipeline := newPipeline(t, device)
	defer send(pipeline, "release")
	run(metal{device, queue, pipeline})
}

func newPipeline(t *testing.T, device objc.ID) objc.ID {
	var err objc.ID
	lib := send(device, "newLibraryWithSource:options:error:", text(msl), objc.ID(0), &err)
	if lib == 0 {
		t.Fatalf("compile MSL: %s", description(err))
	}
	defer send(lib, "release")
	desc := require(t, send(objc.ID(objc.GetClass("MTLRenderPipelineDescriptor")), "new"), "pipeline descriptor")
	defer send(desc, "release")
	for setter, name := range map[string]string{"setVertexFunction:": "probeVS", "setFragmentFunction:": "probeFS"} {
		fn := require(t, send(lib, "newFunctionWithName:", text(name)), name)
		send(desc, setter, fn)
		send(fn, "release")
	}
	attachment := send(send(desc, "colorAttachments"), "objectAtIndexedSubscript:", uint64(0))
	send(attachment, "setPixelFormat:", rgba8Unorm)
	send(attachment, "setBlendingEnabled:", true)
	send(attachment, "setSourceRGBBlendFactor:", blendOne)
	send(attachment, "setSourceAlphaBlendFactor:", blendOne)
	send(attachment, "setDestinationRGBBlendFactor:", oneMinusSourceAlpha)
	send(attachment, "setDestinationAlphaBlendFactor:", oneMinusSourceAlpha)
	pipeline := send(device, "newRenderPipelineStateWithDescriptor:error:", desc, &err)
	if pipeline == 0 {
		t.Fatalf("create pipeline: %s", description(err))
	}
	return pipeline
}

func (m metal) render(t *testing.T, sc *scene.Scene) *image.RGBA {
	pool := require(t, send(objc.ID(objc.GetClass("NSAutoreleasePool")), "new"), "frame pool")
	defer send(pool, "drain")
	w, h := uint64(sc.Width), uint64(sc.Height)
	td := send(objc.ID(objc.GetClass("MTLTextureDescriptor")), "texture2DDescriptorWithPixelFormat:width:height:mipmapped:", rgba8Unorm, w, h, false)
	send(td, "setStorageMode:", uint64(0)) // shared on Apple silicon
	send(td, "setUsage:", uint64(4))       // render target
	tex := require(t, send(m.device, "newTextureWithDescriptor:", td), "newTexture")
	defer send(tex, "release")
	pass := send(objc.ID(objc.GetClass("MTLRenderPassDescriptor")), "renderPassDescriptor")
	color := send(send(pass, "colorAttachments"), "objectAtIndexedSubscript:", uint64(0))
	send(color, "setTexture:", tex)
	send(color, "setLoadAction:", uint64(2)) // clear to transparent black
	send(color, "setClearColor:", struct{ R, G, B, A float64 }{})
	send(color, "setStoreAction:", uint64(1)) // store
	cmd := require(t, send(m.queue, "commandBuffer"), "commandBuffer")
	enc := require(t, send(cmd, "renderCommandEncoderWithDescriptor:", pass), "render encoder")
	if len(sc.Quads) > 0 {
		instances := make([][8]float32, len(sc.Quads))
		for i, q := range sc.Quads {
			r, c := q.Bounds, q.Fill
			instances[i] = [8]float32{r.X, r.Y, r.W, r.H, c.R, c.G, c.B, c.A}
		}
		size := [2]float32{float32(w), float32(h)}
		buf := require(t, send(m.device, "newBufferWithBytes:length:options:", &instances[0], uintptr(len(instances))*unsafe.Sizeof(instances[0]), uint64(0)), "instance buffer")
		defer send(buf, "release")
		send(enc, "setRenderPipelineState:", m.pipeline)
		send(enc, "setVertexBuffer:offset:atIndex:", buf, uint64(0), uint64(0))
		send(enc, "setVertexBytes:length:atIndex:", &size, unsafe.Sizeof(size), uint64(1))
		// MTLPrimitiveTypeTriangleStrip, four vertices per quad.
		send(enc, "drawPrimitives:vertexStart:vertexCount:instanceCount:", uint64(4), uint64(0), uint64(4), uint64(len(instances)))
	}
	send(enc, "endEncoding")
	send(cmd, "commit")
	send(cmd, "waitUntilCompleted")
	if status := send(cmd, "status"); status != 4 {
		t.Fatalf("command status %d: %s", status, description(send(cmd, "error")))
	}
	out := image.NewRGBA(image.Rect(0, 0, sc.Width, sc.Height))
	// MTLRegion = MTLOrigin followed by MTLSize, each three NSUIntegers.
	region := struct{ X, Y, Z, Width, Height, Depth uint64 }{Width: w, Height: h, Depth: 1}
	send(tex, "getBytes:bytesPerRow:fromRegion:mipmapLevel:", &out.Pix[0], uintptr(out.Stride), region, uint64(0))
	return out
}

func TestMetalNative(t *testing.T) {
	withMetal(t, func(m metal) {
		for name, sc := range fixtures() {
			compare(t, name+"/metal-cpu", m.render(t, sc), reference(sc))
		}
	})
}

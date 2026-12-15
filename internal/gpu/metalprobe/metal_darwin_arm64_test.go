//go:build darwin && arm64 && !ios

package metalprobe

import (
	"image"
	"runtime"
	"testing"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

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
	bgra8Unorm          = uint64(80)
	rgba8Unorm          = uint64(70)
	blendOne            = uint64(1)
	oneMinusSourceAlpha = uint64(5)
)

type metal struct{ device, queue, library objc.ID }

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
	var err objc.ID
	shader := send(device, "newLibraryWithSource:options:error:", text(msl), objc.ID(0), &err)
	if shader == 0 {
		t.Fatalf("compile MSL: %s", description(err))
	}
	defer send(shader, "release")
	run(metal{device, queue, shader})
}

func (m metal) newPipeline(t *testing.T, p webgpu.RenderPipelineDescriptor, targetFormat uint64) objc.ID {
	var err objc.ID
	if p.Format != webgpu.TextureFormatRGBA8Unorm || p.WriteMask != webgpu.ColorWriteAll {
		t.Fatalf("unsupported pipeline %v", p)
	}
	attrs := require(t, send(objc.ID(objc.GetClass("MTLVertexDescriptor")), "new"), "vertex descriptor")
	defer send(attrs, "release")
	layout := send(send(attrs, "layouts"), "objectAtIndexedSubscript:", uint64(1))
	send(layout, "setStride:", p.ArrayStride)
	send(layout, "setStepFunction:", uint64(2)) // MTLVertexStepFunctionPerInstance
	send(layout, "setStepRate:", uint64(1))
	for _, a := range p.Attributes {
		attr := send(send(attrs, "attributes"), "objectAtIndexedSubscript:", uint64(a.ShaderLocation))
		send(attr, "setFormat:", uint64(31)) // MTLVertexFormatFloat4
		send(attr, "setBufferIndex:", uint64(1))
		send(attr, "setOffset:", a.Offset)
	}
	desc := require(t, send(objc.ID(objc.GetClass("MTLRenderPipelineDescriptor")), "new"), "pipeline descriptor")
	defer send(desc, "release")
	send(desc, "setVertexDescriptor:", attrs)
	for setter, name := range map[string]string{"setVertexFunction:": p.VertexEntry, "setFragmentFunction:": p.FragmentEntry} {
		fn := require(t, send(m.library, "newFunctionWithName:", text(name)), name)
		send(desc, setter, fn)
		send(fn, "release")
	}
	attachment := send(send(desc, "colorAttachments"), "objectAtIndexedSubscript:", uint64(0))
	send(attachment, "setPixelFormat:", targetFormat)
	send(attachment, "setBlendingEnabled:", true)
	factor := blendOne
	switch p.SourceFactor {
	case webgpu.BlendFactorSourceAlpha:
		factor = 4
	case webgpu.BlendFactorOne:
	default:
		t.Fatalf("unsupported source blend factor %v", p.SourceFactor)
	}
	send(attachment, "setSourceRGBBlendFactor:", factor)
	send(attachment, "setSourceAlphaBlendFactor:", blendOne)
	send(attachment, "setDestinationRGBBlendFactor:", oneMinusSourceAlpha)
	send(attachment, "setDestinationAlphaBlendFactor:", oneMinusSourceAlpha)
	pipeline := send(m.device, "newRenderPipelineStateWithDescriptor:error:", desc, &err)
	if pipeline == 0 {
		t.Fatalf("create pipeline: %s", description(err))
	}
	return pipeline
}

// MTLRegion is a pair of three-NSUInteger structs on arm64.
type region struct{ X, Y, Z, Width, Height, Depth uint64 }

func (m metal) newTexture(t *testing.T, d webgpu.TextureDescriptor) objc.ID {
	format := map[webgpu.TextureFormat]uint64{webgpu.TextureFormatRGBA8Unorm: rgba8Unorm, webgpu.TextureFormatR8Unorm: 10, webgpu.TextureFormatRGBA32Float: 125}[d.Format]
	if format == 0 || d.Size.DepthOrArrayLayers != 1 {
		t.Fatalf("unsupported texture %v", d)
	}
	td := send(objc.ID(objc.GetClass("MTLTextureDescriptor")), "texture2DDescriptorWithPixelFormat:width:height:mipmapped:", format, uint64(d.Size.Width), uint64(d.Size.Height), false)
	send(td, "setStorageMode:", uint64(0)) // shared on Apple silicon
	var usage uint64
	if d.Usage&webgpu.TextureUsageTextureBinding != 0 {
		usage |= 1
	}
	if d.Usage&webgpu.TextureUsageRenderAttachment != 0 {
		usage |= 4
	}
	send(td, "setUsage:", usage)
	return require(t, send(m.device, "newTextureWithDescriptor:", td), d.Label)
}

func (m metal) newSampler(t *testing.T, d webgpu.SamplerDescriptor) objc.ID {
	sd := require(t, send(objc.ID(objc.GetClass("MTLSamplerDescriptor")), "new"), "sampler descriptor")
	defer send(sd, "release")
	if !d.Nearest {
		send(sd, "setMinFilter:", uint64(1))
		send(sd, "setMagFilter:", uint64(1))
	}
	return require(t, send(m.device, "newSamplerStateWithDescriptor:", sd), d.Label)
}

// Replays one independent frame. Retain resources through completion even
// when the recorder released its handles immediately after encoding.
func (m metal) render(t *testing.T, sc *scene.Scene) *image.RGBA {
	t.Helper()
	return m.replay(t, sc, 0)
}

func (m metal) replay(t *testing.T, sc *scene.Scene, drawable objc.ID) *image.RGBA {
	t.Helper()
	ops := capture(t, sc)
	format := rgba8Unorm
	if drawable != 0 {
		format = bgra8Unorm
	}
	pool := require(t, send(objc.ID(objc.GetClass("NSAutoreleasePool")), "new"), "frame pool")
	defer send(pool, "drain")
	objects := map[uint64]objc.ID{}
	object := func(id uint64) objc.ID {
		if objects[id] == 0 {
			t.Fatalf("missing Metal resource %d", id)
		}
		return objects[id]
	}
	groups := map[uint64]webgpu.BindGroupDescriptor{}
	var cmd, enc, target objc.ID
	for _, op := range ops {
		h, a := op.Handle, op.Arguments
		switch op.Method {
		case "CreateTexture":
			desc := op.Descriptor.(webgpu.TextureDescriptor)
			if drawable != 0 && desc.Usage&webgpu.TextureUsageRenderAttachment != 0 {
				if desc.Label != "offscreen" {
					t.Fatal("window probe only accepts single-pass scenes")
				}
				tex := require(t, send(drawable, "texture"), "drawable texture")
				if int(send(tex, "width")) != sc.Width || int(send(tex, "height")) != sc.Height {
					t.Fatal("drawable size mismatch")
				}
				objects[h] = tex
				continue
			}
			objects[h] = m.newTexture(t, desc)
			defer send(objects[h], "release")
		case "CreateTextureView":
			objects[h] = object(a[0])
		case "CreateRenderPipeline":
			objects[h] = m.newPipeline(t, op.Descriptor.(webgpu.RenderPipelineDescriptor), format)
			defer send(objects[h], "release")
		case "CreateSampler":
			objects[h] = m.newSampler(t, op.Descriptor.(webgpu.SamplerDescriptor))
			defer send(objects[h], "release")
		case "CreateBindGroup":
			groups[h] = op.Descriptor.(webgpu.BindGroupDescriptor)
		case "WriteBuffer":
			if a[0] != 0 || objects[h] != 0 || len(op.Data) == 0 {
				t.Fatalf("expected one full upload to buffer %d", h)
			}
			objects[h] = require(t, send(m.device, "newBufferWithBytes:length:options:", &op.Data[0], uint64(len(op.Data)), uint64(0)), "buffer")
			defer send(objects[h], "release")
		case "WriteTexture":
			layout := op.Descriptor.(webgpu.TextureDataLayout)
			r := region{X: a[0], Y: a[1], Width: a[2], Height: a[3], Depth: 1}
			send(object(h), "replaceRegion:mipmapLevel:withBytes:bytesPerRow:", r, uint64(0), &op.Data[layout.Offset], uint64(layout.BytesPerRow))
		case "CreateCommandEncoder":
			if cmd != 0 {
				t.Fatal("expected a single submission")
			}
			cmd = require(t, send(m.queue, "commandBuffer"), "command buffer")
		case "BeginRenderPass":
			ca := op.Descriptor.(webgpu.RenderPassDescriptor).ColorAttachment
			if ca.LoadOperation != webgpu.LoadOperationClear || ca.StoreOperation != webgpu.StoreOperationStore {
				t.Fatal("unsupported load/store")
			}
			pass := send(objc.ID(objc.GetClass("MTLRenderPassDescriptor")), "renderPassDescriptor")
			color := send(send(pass, "colorAttachments"), "objectAtIndexedSubscript:", uint64(0))
			send(color, "setTexture:", object(uint64(ca.View)))
			send(color, "setLoadAction:", uint64(2))
			send(color, "setClearColor:", ca.ClearValue)
			send(color, "setStoreAction:", uint64(1))
			enc = require(t, send(cmd, "renderCommandEncoderWithDescriptor:", pass), "encoder")
		case "SetPipeline":
			send(enc, "setRenderPipelineState:", object(a[0]))
		case "SetBindGroup":
			group := groups[a[1]]
			if group.EntryCount == 0 {
				t.Fatal("missing bind group")
			}
			for _, e := range group.Entries[:group.EntryCount] {
				// Match the resource map in generate/src/main.rs.
				switch {
				case a[0] == 0 && e.Binding == 0 && e.Buffer != 0:
					send(enc, "setVertexBuffer:offset:atIndex:", object(uint64(e.Buffer)), e.Offset, uint64(0))
				case (a[0] == 0 && e.Binding == 1 || a[0] == 1 && e.Binding == 0) && e.TextureView != 0:
					send(enc, "setFragmentTexture:atIndex:", object(uint64(e.TextureView)), a[0])
				case a[0] == 1 && e.Binding == 1 && e.Sampler != 0:
					send(enc, "setFragmentSamplerState:atIndex:", object(uint64(e.Sampler)), uint64(0))
				default:
					t.Fatalf("unknown binding %d: %+v", a[0], e)
				}
			}
		case "SetVertexBuffer":
			if a[0] != 0 {
				t.Fatalf("unknown vertex slot %d", a[0])
			}
			send(enc, "setVertexBuffer:offset:atIndex:", object(a[1]), a[2], uint64(1))
		case "SetScissorRect":
			send(enc, "setScissorRect:", struct{ X, Y, W, H uint64 }{a[0], a[1], a[2], a[3]})
		case "Draw":
			// MTLPrimitiveTypeTriangle. Preserve firstInstance for reordered batches.
			send(enc, "drawPrimitives:vertexStart:vertexCount:instanceCount:baseInstance:", uint64(3), a[2], a[0], a[1], a[3])
		case "EndRenderPass":
			send(enc, "endEncoding")
			enc = 0
		case "CopyTextureToBuffer":
			target = object(a[0])
		case "CopyTextureToTexture":
			t.Fatal("atlas migration not covered")
		}
	}
	if cmd == 0 || target == 0 || enc != 0 {
		t.Fatal("incomplete offscreen recording")
	}
	// The AppKit host presents a completed drawable on the main thread
	// in an explicit transaction, outside the command buffer.
	send(cmd, "commit")
	send(cmd, "waitUntilCompleted")
	if status := send(cmd, "status"); status != 4 {
		t.Fatalf("command status %d: %s", status, description(send(cmd, "error")))
	}
	if drawable != 0 {
		return nil
	}
	out := image.NewRGBA(image.Rect(0, 0, sc.Width, sc.Height))
	r := region{Width: uint64(sc.Width), Height: uint64(sc.Height), Depth: 1}
	send(target, "getBytes:bytesPerRow:fromRegion:mipmapLevel:", &out.Pix[0], uintptr(out.Stride), r, uint64(0))
	return out
}

func TestMetalNative(t *testing.T) {
	withMetal(t, func(m metal) {
		simple := fixtures()
		for name, sc := range scenes() {
			got := m.render(t, sc)
			if simple[name] != nil {
				compare(t, name+"/metal-cpu", got, reference(sc))
			} else {
				checkCoverage(t, name, got)
			}
		}
	})
}

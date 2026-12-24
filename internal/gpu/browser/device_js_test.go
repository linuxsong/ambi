//go:build js && wasm

package browser

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"sync/atomic"
	"syscall/js"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

var (
	harnessReady bool
	harnessSetup atomic.Bool
)

func installNodeExecutorHarness(t *testing.T) {
	t.Helper()
	if harnessSetup.CompareAndSwap(false, true) {
		b64 := base64.StdEncoding.EncodeToString([]byte(ExecutorJS))
		script := `
(function(b64) {
  const g = globalThis;
  if (!g.__ambiOrigGetRandomValues && g.crypto && typeof g.crypto.getRandomValues === 'function') {
    const orig = g.crypto.getRandomValues.bind(g.crypto);
    g.__ambiOrigGetRandomValues = orig;
    g.__ambiCapturedBuf = null;
    g.crypto.getRandomValues = function(arr) {
      if (arr && arr.buffer && arr.buffer.byteLength > 0) {
        g.__ambiCapturedBuf = arr.buffer;
      }
      return orig(arr);
    };
  }
  g.__ambiTestMemDetached = function() {
    return !g.__ambiCapturedBuf || g.__ambiCapturedBuf.byteLength === 0;
  };
  g.__ambiLoadRealExecutor = async function() {
    const mod = await import('data:text/javascript;base64,' + b64);
    g.__ambiRealCreateGPUExecutor = mod.createGPUExecutor;
  };
  g.__ambiMakeMockWebGPU = function(opts) {
    opts = opts || {};
    const stats = {
      destroyedDevices: 0,
      destroyedBuffers: 0,
      destroyedTextures: 0,
      destroyedCanvasTextures: 0,
      submitCalls: 0,
      emptySubmitCalls: 0,
      endedPasses: 0,
      writeBufferCalls: 0,
      writeTextureCalls: 0,
      unmapCalls: 0,
      mapCalls: 0,
      errorScopePushes: [],
      unconfigureCalls: 0,
      configureCalls: 0,
      lastWriteTextureMeta: null,
      liveBuffers: [],
      liveTextures: [],
    };
    const makeBuf = (desc) => {
      const b = {
        label: desc.label || '',
        size: desc.size || 0,
        usage: desc.usage || 0,
        mapped: false,
        destroyed: false,
        data: new Uint8Array(Math.min(desc.size || 0, 1024 * 1024)),
        mapAsync(mode, offset, size) {
          stats.mapCalls++;
          if (b.mapped) return Promise.reject(new Error('Buffer is already mapped'));
          b.mapped = true;
          if (opts.onMapAsync) return opts.onMapAsync(b, mode, offset, size);
          return Promise.resolve();
        },
        getMappedRange(offset, size) {
          if (opts.throwOnGetMappedRange) throw new Error('getMappedRange boom');
          if (!b.mapped) throw new Error('Buffer is not mapped');
          const off = offset || 0;
          const len = size === undefined ? b.data.byteLength - off : size;
          return b.data.slice(off, off + len).buffer;
        },
        unmap() {
          stats.unmapCalls++;
          b.mapped = false;
        },
        destroy() {
          if (!b.destroyed) {
            b.destroyed = true;
            stats.destroyedBuffers++;
          }
        },
      };
      stats.liveBuffers.push(b);
      return b;
    };
    const makeTex = (desc, isCanvas) => {
      const tx = {
        label: (desc && desc.label) || '',
        isCanvas: Boolean(isCanvas),
        destroyed: false,
        createView() { return { tex: tx }; },
        destroy() {
          if (tx.isCanvas) {
            stats.destroyedCanvasTextures++;
            throw new Error('canvas texture must never be destroyed');
          }
          if (!tx.destroyed) {
            tx.destroyed = true;
            stats.destroyedTextures++;
          }
        },
      };
      if (!isCanvas) stats.liveTextures.push(tx);
      return tx;
    };
    const canvases = new Map();
    const makeCanvas = (id) => {
      const c = {
        width: 0,
        height: 0,
        configured: false,
        getContext(type) {
          if (type !== 'webgpu') return null;
          return {
            configure(cfg) {
              stats.configureCalls++;
              if (opts.failConfigure) throw new Error('configure failed');
              c.configured = true;
              c.lastCfg = cfg;
            },
            unconfigure() {
              stats.unconfigureCalls++;
              c.configured = false;
            },
            getCurrentTexture() {
              if (!c.configured) throw new Error('canvas not configured');
              return makeTex({ label: 'canvas' }, true);
            },
          };
        },
      };
      canvases.set(id, c);
      return c;
    };
    makeCanvas(1);
    makeCanvas(2);

    const pendingWork = [];
    const queue = {
      writeBuffer(buf, offset, data) {
        stats.writeBufferCalls++;
        if (buf.mapped) throw new Error('Buffer is mapped on writeBuffer');
        const u8 = new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
        if (offset + u8.byteLength <= buf.data.byteLength) {
          buf.data.set(u8, offset);
        }
      },
      writeTexture(dst, data, layout, size) {
        stats.writeTextureCalls++;
        stats.lastWriteTextureMeta = { dst, layout, size, dataLen: data.byteLength };
      },
      copyExternalImageToTexture() {},
      submit(cmds) {
        stats.submitCalls++;
        if (cmds.length === 0) stats.emptySubmitCalls++;
        if (opts.failSubmit && cmds.length > 0) {
          opts.failSubmit = false;
          throw new Error('submit exploded');
        }
      },
      onSubmittedWorkDone() {
        if (opts.failOnSubmittedWorkDone) {
          return Promise.reject(new Error('workDone failed'));
        }
        if (opts.deferWorkDone) {
          return new Promise((resolve) => { pendingWork.push(resolve); });
        }
        return Promise.resolve();
      },
    };
    const flushWorkDone = () => {
      while (pendingWork.length > 0) {
        pendingWork.shift()();
      }
    };

    const listeners = new Map();
    let triggerLost;
    const lostPromise = new Promise((resolve) => { triggerLost = resolve; });
    const device = {
      queue,
      limits: { maxTextureDimension2D: 8192 },
      lost: lostPromise,
      destroyed: false,
      createBuffer: (d) => makeBuf(d),
      createTexture: (d) => makeTex(d, false),
      createSampler: (d) => ({ kind: 'sampler', d }),
      createShaderModule: (d) => ({ kind: 'shader', d }),
      createBindGroupLayout: (d) => ({ kind: 'bgl', d }),
      createPipelineLayout: (d) => ({ kind: 'pl', d }),
      createBindGroup: (d) => ({ kind: 'bg', d }),
      createRenderPipeline: (d) => ({ kind: 'pipe', d }),
      createCommandEncoder() {
        return {
          copyTextureToTexture() {},
          copyTextureToBuffer() {},
          beginRenderPass() {
            return {
              setPipeline() {},
              setBindGroup() {},
              setVertexBuffer() {},
              setScissorRect() {},
              draw() {},
              end() { stats.endedPasses++; },
            };
          },
          finish() { return { kind: 'cmdBuf' }; },
        };
      },
      pushErrorScope(f) { stats.errorScopePushes.push(f); },
      popErrorScope() {
        if (opts.popScopeErr) return Promise.resolve({ message: opts.popScopeErr });
        return Promise.resolve(null);
      },
      addEventListener(name, fn) {
        if (!listeners.has(name)) listeners.set(name, new Set());
        listeners.get(name).add(fn);
      },
      removeEventListener(name, fn) {
        if (listeners.has(name)) listeners.get(name).delete(fn);
      },
      destroy() {
        if (!device.destroyed) {
          device.destroyed = true;
          stats.destroyedDevices++;
        }
      },
    };
    const emitUncaptured = (msg) => {
      const set = listeners.get('uncapturederror');
      if (!set) return;
      for (const fn of set) fn({ error: { message: msg } });
    };
    const emitLost = (msg) => triggerLost({ message: msg });

    const adapter = {
      info: { device: 'MockGPU', architecture: 'MockArch', description: 'Node mock WebGPU' },
      isFallbackAdapter: false,
      requestDevice() {
        if (opts.rejectDevice) return Promise.reject(new Error('device rejected'));
        if (opts.delayDevice) {
          return new Promise((resolve) => {
            setTimeout(() => resolve(device), opts.delayDevice);
          });
        }
        return Promise.resolve(device);
      },
    };
    const mockGPU = {
      getPreferredCanvasFormat: () => opts.preferredFormat || 'rgba8unorm',
      requestAdapter() {
        if (opts.nullAdapter) return Promise.resolve(null);
        if (opts.rejectAdapter) return Promise.reject(new Error('adapter rejected'));
        return Promise.resolve(adapter);
      },
    };
    if (opts.noNavigatorGPU) {
      g.__ambiMockGPU = undefined;
      Object.defineProperty(g, 'navigator', { value: {}, configurable: true });
    } else {
      Object.defineProperty(g, 'navigator', { value: { gpu: mockGPU }, configurable: true });
    }
    let lastExec = null;
    g.__ambiCreateGPUExecutor = function() {
      lastExec = g.__ambiRealCreateGPUExecutor({
        canvases,
        getWasmMemory: () => ({ buffer: g.__ambiCapturedBuf }),
      });
      if (opts.throwOnDispose) {
        const origDispose = lastExec.dispose;
        lastExec.dispose = function() {
          origDispose();
          throw new Error('dispose boom');
        };
      }
      return lastExec;
    };
    return { stats, canvases, device, flushWorkDone, emitUncaptured, emitLost, getLastExec: () => lastExec };
  };
})(` + "'" + b64 + "'" + `);
`
		js.Global().Call("eval", script)
		done := make(chan struct{})
		thenFn := js.FuncOf(func(_ js.Value, _ []js.Value) any {
			close(done)
			return nil
		})
		defer thenFn.Release()
		js.Global().Call("__ambiLoadRealExecutor").Call("then", thenFn)
		<-done
		harnessReady = true
	}
	ensureLiveWasmMem()
	if !harnessReady {
		t.Fatal("failed to load real gpu_executor.mjs")
	}
}

func ensureLiveWasmMem() {
	if js.Global().Call("__ambiTestMemDetached").Bool() {
		var b [1]byte
		_, _ = rand.Read(b[:])
	}
}

func waitMicrotasks(d time.Duration) {
	time.Sleep(d)
}

func newMockEnv(t *testing.T, opts map[string]any) js.Value {
	t.Helper()
	installNodeExecutorHarness(t)
	obj := js.Global().Get("Object").New()
	for k, v := range opts {
		obj.Set(k, v)
	}
	ensureLiveWasmMem()
	return js.Global().Call("__ambiMakeMockWebGPU", obj)
}

func TestOpenCloseErrorsAndEpoch(t *testing.T) {
	// Missing navigator.gpu.
	newMockEnv(t, map[string]any{"noNavigatorGPU": true})
	if _, err := Open(context.Background()); err == nil {
		t.Fatal("expected error without navigator.gpu")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageAdapter || !errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("noNavigatorGPU err = %v (stage %v, ok=%v)", err, st, ok)
	}

	// Null adapter.
	newMockEnv(t, map[string]any{"nullAdapter": true})
	if _, err := Open(context.Background()); err == nil || !errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("nullAdapter err = %v, want ErrNoAdapter", err)
	}

	// Rejected adapter.
	newMockEnv(t, map[string]any{"rejectAdapter": true})
	if _, err := Open(context.Background()); err == nil {
		t.Fatal("expected rejectAdapter err")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageAdapter {
		t.Fatalf("rejectAdapter stage = (%v, %v), want StageAdapter", st, ok)
	}

	// Rejected device.
	newMockEnv(t, map[string]any{"rejectDevice": true})
	if _, err := Open(context.Background()); err == nil {
		t.Fatal("expected rejectDevice err")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
		t.Fatalf("rejectDevice stage = (%v, %v), want StageDevice", st, ok)
	}

	// Open -> Close -> Open increments Epoch and releases all js.Func.
	env := newMockEnv(t, nil)
	d1, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if d1.MaxInFlight() != 2 || d1.SupportsSyncMapRead() || d1.LiveJSFuncs() != 4 {
		t.Fatalf("unexpected device properties: inflight=%d sync=%v funcs=%d", d1.MaxInFlight(), d1.SupportsSyncMapRead(), d1.LiveJSFuncs())
	}
	if d1.AdapterInfo().Name != "MockGPU" {
		t.Fatalf("AdapterInfo = %+v", d1.AdapterInfo())
	}
	ep1 := d1.Epoch()
	d1.Close()
	if d1.LiveJSFuncs() != 0 {
		t.Fatalf("LiveJSFuncs after Close = %d, want 0", d1.LiveJSFuncs())
	}
	d1.Close() // idempotent

	d2, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if d2.Epoch() <= ep1 {
		t.Fatalf("Epoch did not increase: %d -> %d", ep1, d2.Epoch())
	}
	if env.Get("stats").Get("destroyedDevices").Int() != 1 {
		t.Fatalf("expected first device destroyed once, got %d", env.Get("stats").Get("destroyedDevices").Int())
	}

	// Pre-canceled and in-flight canceled Open destroy late GPUDevice.
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	if _, err := Open(preCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled Open err = %v", err)
	}
	envLate := newMockEnv(t, map[string]any{"delayDevice": 30})
	cancelCtx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(5 * time.Millisecond)
		cancel()
	}()
	if _, err := Open(cancelCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("in-flight canceled Open err = %v", err)
	}
	waitMicrotasks(60 * time.Millisecond)
	if envLate.Get("stats").Get("destroyedDevices").Int() != 1 {
		t.Fatalf("late GPUDevice not destroyed on canceled Open: %d", envLate.Get("stats").Get("destroyedDevices").Int())
	}
}

func TestSurfaceSyncCallIsolationAndRebuild(t *testing.T) {
	env := newMockEnv(t, map[string]any{"preferredFormat": "rgba8unorm"})
	d, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	// Invalid kind and CanvasID fail without poisoning healthy device.
	if _, err := d.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer}); err == nil || d.Fault() != nil {
		t.Fatalf("wrong kind err=%v fault=%v", err, d.Fault())
	}
	if _, err := d.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 0}); err == nil || d.Fault() != nil {
		t.Fatalf("zero CanvasID err=%v fault=%v", err, d.Fault())
	}

	s, err := d.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 1})
	if err != nil {
		t.Fatal(err)
	}
	// Duplicate active CanvasID fails cleanly without poisoning device.
	if _, err := d.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 1}); err == nil || d.Fault() != nil {
		t.Fatalf("dup CanvasID err=%v fault=%v", err, d.Fault())
	}
	// Preferred rgba8unorm returns single-element slice matching surface zero-copy path.
	caps := d.SurfaceCapabilities(s)
	if len(caps.Formats) != 1 || caps.Formats[0] != webgpu.TextureFormatRGBA8Unorm {
		t.Fatalf("caps = %+v, want [RGBA8Unorm]", caps)
	}

	d.ConfigureSurface(s, webgpu.SurfaceConfiguration{
		Format: webgpu.TextureFormatRGBA8Unorm, Usage: webgpu.TextureUsageRenderAttachment,
		Width: 160, Height: 120, AlphaMode: webgpu.AlphaModeOpaque,
	})
	if d.Fault() != nil {
		t.Fatalf("unexpected fault after configure: %v", d.Fault())
	}
	tex, status := d.CurrentTexture(s)
	if tex == 0 || status != webgpu.SurfaceStatusOptimal {
		t.Fatalf("CurrentTexture = (%d, %v)", tex, status)
	}
	// Releasing canvas-owned texture must delete slot without calling destroy().
	d.ReleaseTexture(tex)
	d.Submit(0)
	if env.Get("stats").Get("destroyedCanvasTextures").Int() != 0 {
		t.Fatal("canvas texture was destroyed")
	}
	if st := d.Present(s); st != webgpu.SurfaceStatusOptimal {
		t.Fatalf("Present = %v", st)
	}

	// Unconfigure -> Present fails with SurfaceStatusError without poisoning device.
	d.UnconfigureSurface(s)
	if st := d.Present(s); st != webgpu.SurfaceStatusError || d.Fault() != nil {
		t.Fatalf("Present after unconfigure = %v fault=%v", st, d.Fault())
	}
	if tx, st := d.CurrentTexture(s); tx != 0 || st != webgpu.SurfaceStatusError || d.Fault() != nil {
		t.Fatalf("CurrentTexture after unconfigure = (%d, %v) fault=%v", tx, st, d.Fault())
	}

	// ReleaseSurface allows rebuilding same CanvasID.
	d.ReleaseSurface(s)
	s2, err := d.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 1})
	if err != nil || s2 == 0 {
		t.Fatalf("recreate CanvasID=1 failed: %d %v", s2, err)
	}
	d.ReleaseSurface(s2)

	// ConfigureSurface failure records StageSurface fault.
	envFail := newMockEnv(t, map[string]any{"failConfigure": true})
	_ = envFail
	dFail, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer dFail.Close()
	sf, err := dFail.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 1})
	if err != nil {
		t.Fatal(err)
	}
	dFail.ConfigureSurface(sf, webgpu.SurfaceConfiguration{
		Format: webgpu.TextureFormatRGBA8Unorm, Usage: webgpu.TextureUsageRenderAttachment,
		Width: 64, Height: 64, AlphaMode: webgpu.AlphaModeOpaque,
	})
	if st, ok := webgpu.StageOf(dFail.Fault()); !ok || st != webgpu.StageSurface {
		t.Fatalf("ConfigureSurface failure stage = (%v, %v), want StageSurface", st, ok)
	}
}

func TestWriteBarriersSubmitFailureAndRootLifecycle(t *testing.T) {
	// Write -> Release (unsubmitted) triggers automatic empty barrier submit & destroy.
	env := newMockEnv(t, map[string]any{"deferWorkDone": true})
	d, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	buf := d.CreateBuffer(webgpu.BufferDescriptor{Label: "wonly", Size: 32, Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead})
	d.WriteBuffer(buf, 0, []byte("hello"))
	d.ReleaseBuffer(buf)
	d.PollCallbacks()
	if env.Get("stats").Get("emptySubmitCalls").Int() != 1 {
		t.Fatalf("emptySubmitCalls = %d, want 1", env.Get("stats").Get("emptySubmitCalls").Int())
	}
	if env.Get("stats").Get("destroyedBuffers").Int() != 0 {
		t.Fatal("buffer destroyed before write barrier completed")
	}
	env.Call("flushWorkDone")
	waitMicrotasks(10 * time.Millisecond)
	if env.Get("stats").Get("destroyedBuffers").Int() != 1 {
		t.Fatalf("buffer not destroyed after barrier completion: %d", env.Get("stats").Get("destroyedBuffers").Int())
	}
	if d.LastSubmittedSeq() != 0 || d.CompletedSeq() != 0 {
		t.Fatalf("write barrier must not bump submit seq: last=%d completed=%d", d.LastSubmittedSeq(), d.CompletedSeq())
	}

	// Write -> Submit -> Release hot path issues zero extra empty submits.
	stats := env.Get("stats")
	emptyBefore := stats.Get("emptySubmitCalls").Int()
	tex := d.CreateTexture(webgpu.TextureDescriptor{Label: "t1", Format: webgpu.TextureFormatRGBA8Unorm, Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource | webgpu.TextureUsageTextureBinding | webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}})
	tex2 := d.CreateTexture(webgpu.TextureDescriptor{Label: "t2", Format: webgpu.TextureFormatRGBA8Unorm, Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource | webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}})
	view := d.CreateTextureView(tex)
	samp := d.CreateSampler(webgpu.SamplerDescriptor{Label: "s"})
	sh := d.CreateShaderModule(webgpu.ShaderModuleDescriptor{Label: "m", Code: ""})
	bgl := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{EntryCount: 2, Entries: [4]webgpu.BindGroupLayoutEntry{
		{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
		{Binding: 1, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
	}})
	pl := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl}})
	bg := d.CreateBindGroup(webgpu.BindGroupDescriptor{Layout: bgl, EntryCount: 2, Entries: [4]webgpu.BindGroupEntry{
		{Binding: 0, TextureView: view},
		{Binding: 1, Sampler: samp},
	}})
	pipe := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Layout: pl, Module: sh, VertexEntry: "vs", FragmentEntry: "fs", Format: webgpu.TextureFormatRGBA8Unorm, WriteMask: webgpu.ColorWriteAll})
	dstBuf := d.CreateBuffer(webgpu.BufferDescriptor{Label: "dst", Size: 256, Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead})
	vbuf := d.CreateBuffer(webgpu.BufferDescriptor{Label: "vb", Size: 64, Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination})
	d.WriteTexture(webgpu.TextureCopy{Texture: tex}, make([]byte, 64), webgpu.TextureDataLayout{BytesPerRow: 16}, webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
	d.WriteBuffer(vbuf, 0, make([]byte, 64))
	enc := d.CreateCommandEncoder()
	d.CopyTextureToTexture(enc, webgpu.TextureCopy{Texture: tex}, webgpu.TextureCopy{Texture: tex2}, webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
	d.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tex2}, webgpu.BufferCopy{Buffer: dstBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
	pass := d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: view}})
	d.SetPipeline(pass, pipe)
	d.SetBindGroup(pass, 0, bg)
	d.SetVertexBuffer(pass, 0, vbuf, 0, webgpu.WholeSize)
	d.SetScissorRect(pass, 0, 0, 4, 4)
	d.Draw(pass, 3, 1, 0, 0)
	d.EndRenderPass(pass)
	cmd := d.Finish(enc)
	d.ReleaseCommandEncoder(enc)
	d.ReleaseTextureView(view)
	d.ReleaseBindGroup(bg)
	d.ReleaseTexture(tex)
	d.ReleaseTexture(tex2)
	d.ReleaseBuffer(vbuf)
	d.ReleaseBuffer(dstBuf)
	d.ReleaseRenderPipeline(pipe)
	d.ReleasePipelineLayout(pl)
	d.ReleaseBindGroupLayout(bgl)
	d.ReleaseSampler(samp)
	d.ReleaseShaderModule(sh)
	d.Submit(cmd)
	d.ReleaseCommandBuffer(cmd)
	if stats.Get("emptySubmitCalls").Int() != emptyBefore {
		t.Fatalf("hot path issued unexpected empty submits: %d -> %d", emptyBefore, stats.Get("emptySubmitCalls").Int())
	}
	if d.LastSubmittedSeq() != 1 {
		t.Fatalf("LastSubmittedSeq = %d, want 1", d.LastSubmittedSeq())
	}
	env.Call("flushWorkDone")
	waitMicrotasks(10 * time.Millisecond)
	if d.CompletedSeq() != 1 {
		t.Fatalf("CompletedSeq = %d, want 1", d.CompletedSeq())
	}
	if stats.Get("destroyedTextures").Int() != 2 {
		t.Fatalf("expected both textures reclaimed after submit completion, got %d", stats.Get("destroyedTextures").Int())
	}

	// Unended render pass is closed by ReleaseCommandEncoder.
	tPass := d.CreateTexture(webgpu.TextureDescriptor{Label: "tp", Format: webgpu.TextureFormatRGBA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}})
	vPass := d.CreateTextureView(tPass)
	enc2 := d.CreateCommandEncoder()
	_ = d.BeginRenderPass(enc2, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: vPass}})
	passesBefore := stats.Get("endedPasses").Int()
	d.ReleaseCommandEncoder(enc2)
	d.ReleaseTextureView(vPass)
	d.ReleaseTexture(tPass)
	d.Submit(0)
	if stats.Get("endedPasses").Int() != passesBefore+1 {
		t.Fatalf("ReleaseCommandEncoder did not end active pass: %d -> %d", passesBefore, stats.Get("endedPasses").Int())
	}

	// Submit failure does not advance LastSubmittedSeq and resets encoder buffers.
	envFail := newMockEnv(t, map[string]any{"failSubmit": true})
	_ = envFail
	dFail, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer dFail.Close()
	encF := dFail.CreateCommandEncoder()
	cmdF := dFail.Finish(encF)
	dFail.ReleaseCommandEncoder(encF)
	dFail.Submit(cmdF)
	if dFail.LastSubmittedSeq() != 0 || dFail.Fault() == nil {
		t.Fatalf("failed Submit advanced seq=%d or missed fault=%v", dFail.LastSubmittedSeq(), dFail.Fault())
	}
	if len(dFail.enc.cmdBuf) != 0 || len(dFail.enc.stagingBuf) != 0 {
		t.Fatal("failed flush did not reset encoder buffers")
	}
}

func TestMapReadReentrancyErrorAndWaitIdleRace(t *testing.T) {
	// Write -> MapRead -> Release + reentrant reuse of same buffer in done callback.
	env := newMockEnv(t, nil)
	d, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	payload := []byte("0123456789abcdef")
	buf := d.CreateBuffer(webgpu.BufferDescriptor{Label: "mr", Size: uint64(len(payload)), Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination})
	d.WriteBuffer(buf, 0, payload)

	var first, second []byte
	var err1, err2 error
	d.MapRead(buf, 0, webgpu.WholeSize, func(data []byte, err error) {
		err1 = err
		first = append([]byte(nil), data...)
		// Reentrantly start a second MapRead on the same buffer; must succeed
		// because JS already called slice() + unmap() + state="Live".
		d.MapRead(buf, 0, 8, func(d2 []byte, e2 error) {
			err2 = e2
			second = append([]byte(nil), d2...)
		})
	})
	waitMicrotasks(15 * time.Millisecond)
	d.PollCallbacks()
	waitMicrotasks(15 * time.Millisecond)
	d.PollCallbacks()
	if err1 != nil || !bytes.Equal(first, payload) {
		t.Fatalf("first MapRead = (%q, %v)", first, err1)
	}
	if err2 != nil || !bytes.Equal(second, payload[:8]) {
		t.Fatalf("reentrant MapRead = (%q, %v)", second, err2)
	}
	d.ReleaseBuffer(buf)
	d.PollCallbacks()
	waitMicrotasks(10 * time.Millisecond)
	if env.Get("stats").Get("destroyedBuffers").Int() != 1 {
		t.Fatalf("buffer not destroyed after MapRead release: %d", env.Get("stats").Get("destroyedBuffers").Int())
	}

	// getMappedRange throwing does not hang and allows reclamation.
	envThrow := newMockEnv(t, map[string]any{"throwOnGetMappedRange": true})
	dThrow, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer dThrow.Close()
	bThrow := dThrow.CreateBuffer(webgpu.BufferDescriptor{Label: "mt", Size: 16, Usage: webgpu.BufferUsageMapRead})
	var throwErr error
	called := false
	dThrow.MapRead(bThrow, 0, 16, func(_ []byte, err error) {
		called = true
		throwErr = err
	})
	waitMicrotasks(15 * time.Millisecond)
	dThrow.PollCallbacks()
	if !called || throwErr == nil || !strings.Contains(throwErr.Error(), "getMappedRange boom") {
		t.Fatalf("throwOnGetMappedRange callback = (called=%v, err=%v)", called, throwErr)
	}
	dThrow.ReleaseBuffer(bThrow)
	dThrow.Submit(0)
	if envThrow.Get("stats").Get("destroyedBuffers").Int() != 1 {
		t.Fatal("buffer leaked after getMappedRange throw")
	}

	// WaitIdle race: closing device inside wakeup handler after onSubmitDone
	// must not panic or deliver a second async callback.
	envRace := newMockEnv(t, map[string]any{"deferWorkDone": true})
	dRace, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	encR := dRace.CreateCommandEncoder()
	cmdR := dRace.Finish(encR)
	dRace.ReleaseCommandEncoder(encR)
	dRace.Submit(cmdR)
	dRace.ReleaseCommandBuffer(cmdR)
	waitDone := make(chan struct{})
	go func() {
		dRace.WaitIdle()
		close(waitDone)
	}()
	go func() {
		<-dRace.Wakeup()
		dRace.Close()
	}()
	waitMicrotasks(10 * time.Millisecond)
	envRace.Call("flushWorkDone")
	<-waitDone
	if dRace.LiveJSFuncs() != 0 {
		t.Fatalf("LiveJSFuncs after WaitIdle close race = %d", dRace.LiveJSFuncs())
	}
}

func TestPanicsCloseDisposeErrorScopesAndWriteDirect(t *testing.T) {
	// PollCallbacks panic preserves remaining queued completions.
	newMockEnv(t, nil)
	d, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var seen []int
	d.completedMaps = append(d.completedMaps,
		mapCompletion{done: func([]byte, error) { seen = append(seen, 1); panic("cb1") }},
		mapCompletion{done: func([]byte, error) { seen = append(seen, 2) }},
	)
	func() {
		defer func() { _ = recover() }()
		d.PollCallbacks()
	}()
	d.PollCallbacks()
	if len(seen) != 2 || seen[0] != 1 || seen[1] != 2 {
		t.Fatalf("PollCallbacks panic dropped remaining items: seen=%v", seen)
	}

	// Close delivers every remaining pending MapRead even when dispose() throws and one callback panics.
	newMockEnv(t, map[string]any{"throwOnDispose": true})
	dClose, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	delivered := 0
	dClose.pendingMaps[10] = func(_ []byte, err error) {
		delivered++
		if !errors.Is(err, ErrDeviceClosed) {
			t.Errorf("want ErrDeviceClosed, got %v", err)
		}
		panic("close-cb-panic")
	}
	dClose.pendingMaps[11] = func(_ []byte, err error) {
		delivered++
		if !errors.Is(err, ErrDeviceClosed) {
			t.Errorf("want ErrDeviceClosed, got %v", err)
		}
	}
	var gotPanic any
	func() {
		defer func() { gotPanic = recover() }()
		dClose.Close()
	}()
	if gotPanic == nil || delivered != 2 || dClose.LiveJSFuncs() != 0 {
		t.Fatalf("Close panic recovery failed: panic=%v delivered=%d live=%d", gotPanic, delivered, dClose.LiveJSFuncs())
	}

	// Error scopes + writeDirect (>4 MiB) + 40-byte WriteTexture meta + detached memory refresh.
	envDirect := newMockEnv(t, map[string]any{"popScopeErr": "validation oops"})
	dDirect, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer dDirect.Close()
	if err := dDirect.PushErrorScope("validation"); err != nil {
		t.Fatal(err)
	}
	if err := dDirect.PopErrorScope(context.Background()); err == nil || !strings.Contains(err.Error(), "validation oops") {
		t.Fatalf("PopErrorScope err = %v", err)
	}

	big := make([]byte, MaxStagingBytes+1)
	ensureLiveWasmMem()
	tex := dDirect.CreateTexture(webgpu.TextureDescriptor{Label: "bigtex", Format: webgpu.TextureFormatRGBA8Unorm, Usage: webgpu.TextureUsageCopyDestination, Size: webgpu.Extent3D{Width: 1024, Height: 1025, DepthOrArrayLayers: 1}})
	dDirect.WriteTexture(webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: 3, Y: 4, Z: 0}}, big, webgpu.TextureDataLayout{Offset: 8, BytesPerRow: 4096, RowsPerImage: 1025}, webgpu.Extent3D{Width: 1024, Height: 1025, DepthOrArrayLayers: 1})
	if dDirect.Fault() != nil {
		t.Fatalf("WriteTexture >4MiB faulted: %v", dDirect.Fault())
	}
	meta := envDirect.Get("stats").Get("lastWriteTextureMeta")
	if meta.Get("dataLen").Int() != len(big) || meta.Get("layout").Get("offset").Int() != 8 || meta.Get("layout").Get("bytesPerRow").Int() != 4096 || meta.Get("dst").Get("origin").Get("x").Int() != 3 {
		t.Fatalf("unexpected writeDirect texture meta: len=%d off=%d", meta.Get("dataLen").Int(), meta.Get("layout").Get("offset").Int())
	}

	// Verify onSubmittedWorkDone rejection and device.lost route to Fault / DeviceLost.
	envErr := newMockEnv(t, map[string]any{"failOnSubmittedWorkDone": true})
	dErr, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer dErr.Close()
	bErr := dErr.CreateBuffer(webgpu.BufferDescriptor{Label: "errbuf", Size: 16, Usage: webgpu.BufferUsageCopyDestination})
	dErr.WriteBuffer(bErr, 0, []byte{1, 2, 3, 4})
	dErr.Submit(0)
	waitMicrotasks(15 * time.Millisecond)
	if dErr.Fault() == nil || dErr.DeviceLost() {
		t.Fatalf("expected non-lost fault from workDone reject: fault=%v lost=%v", dErr.Fault(), dErr.DeviceLost())
	}
	envErr.Call("emitLost", "gpu reset")
	waitMicrotasks(15 * time.Millisecond)
	if !dErr.DeviceLost() {
		t.Fatal("expected DeviceLost after device.lost event")
	}

	// Verify 40-byte meta helper stays consistent with JS reader.
	var raw [writeTextureMetaSize]byte
	encodeWriteTextureMeta(&raw, webgpu.Origin3D{X: 1, Y: 2, Z: 3}, webgpu.TextureDataLayout{Offset: 99, BytesPerRow: 256, RowsPerImage: 8}, webgpu.Extent3D{Width: 64, Height: 8, DepthOrArrayLayers: 1})
	if binary.LittleEndian.Uint64(raw[32:40]) != 99 {
		t.Fatal("meta offset mismatch")
	}

	// Verify FlushCount, WriteBuffer > 4 MiB direct path, invalid offset fault,
	// detached linear-memory refresh, and closedOrFaultErr paths.
	envBuf := newMockEnv(t, nil)
	dBuf, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if dBuf.FlushCount() != 0 {
		t.Fatalf("initial FlushCount = %d, want 0", dBuf.FlushCount())
	}
	bigBuf := dBuf.CreateBuffer(webgpu.BufferDescriptor{Label: "bigbuf", Size: MaxStagingBytes + 16, Usage: webgpu.BufferUsageCopyDestination})
	dBuf.WriteBuffer(bigBuf, 0, big)
	if dBuf.Fault() != nil || envBuf.Get("stats").Get("writeBufferCalls").Int() != 1 {
		t.Fatalf("WriteBuffer >4MiB failed: fault=%v writes=%d", dBuf.Fault(), envBuf.Get("stats").Get("writeBufferCalls").Int())
	}
	if dBuf.FlushCount() == 0 {
		t.Fatal("expected FlushCount > 0 after flushing CreateBuffer before writeDirect")
	}

	// Trigger wasm memory.grow if possible and confirm ensureLiveWasmMem recovers.
	growSink := make([]byte, 16<<20)
	growSink[0] = 7
	_ = growSink[0]
	if js.Global().Call("__ambiTestMemDetached").Bool() {
		ensureLiveWasmMem()
		if js.Global().Call("__ambiTestMemDetached").Bool() {
			t.Fatal("ensureLiveWasmMem failed to refresh detached ArrayBuffer")
		}
	}
	dBuf.WriteBuffer(bigBuf, 0, []byte{1, 2, 3, 4})
	dBuf.Submit(0)
	if dBuf.Fault() != nil {
		t.Fatalf("flush after memory refresh faulted: %v", dBuf.Fault())
	}

	// Invalid offset records fault; closed/faulted calls surface closedOrFaultErr.
	dBuf.WriteBuffer(bigBuf, maxJSSafeInt+1, []byte{1})
	if dBuf.Fault() == nil {
		t.Fatal("expected fault for offset > maxJSSafeInt")
	}
	var mapErr error
	dBuf.MapRead(bigBuf, 0, 4, func(_ []byte, err error) { mapErr = err })
	if mapErr == nil {
		t.Fatal("expected MapRead error on faulted device")
	}
	if err := dBuf.PushErrorScope("validation"); err == nil {
		t.Fatal("expected PushErrorScope error on faulted device")
	}
	dBuf.Close()
	if err := dBuf.PopErrorScope(context.Background()); !errors.Is(err, ErrDeviceClosed) {
		t.Fatalf("PopErrorScope after Close = %v, want ErrDeviceClosed", err)
	}
	if _, err := dBuf.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 1}); !errors.Is(err, ErrDeviceClosed) {
		t.Fatalf("CreateSurface after Close = %v, want ErrDeviceClosed", err)
	}
}

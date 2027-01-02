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
      opTrace: [],
      errorScopePushes: [],
      unconfigureCalls: 0,
      configureCalls: 0,
      lastWriteTextureMeta: null,
      liveBuffers: [],
      liveTextures: [],
      mappedAtCallback: [],
      asyncCallbacksAfterClose: 0,
      cancelOpenCalls: 0,
      disposeCalls: 0,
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
              if (opts.failP3Configure && cfg.colorSpace === 'display-p3') {
                c.sawP3Fail = true;
                c.configured = false;
                c.lastCfg = null;
                throw new Error('p3 configure failed');
              }
              if (opts.failRestoreConfigure && c.sawP3Fail && cfg.colorSpace === 'srgb') {
                c.configured = false;
                c.lastCfg = null;
                throw new Error('restore configure failed');
              }
              c.configured = true;
              c.lastCfg = { ...cfg };
            },
            getConfiguration() {
              if (!c.configured || !c.lastCfg) return null;
              return { ...c.lastCfg };
            },
            unconfigure() {
              stats.unconfigureCalls++;
              c.configured = false;
              c.lastCfg = null;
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
        if (opts.syncThrowOnWorkDone) {
          throw new Error('sync workDone boom');
        }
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
    const flushLastWorkDone = () => {
      if (pendingWork.length > 0) {
        pendingWork.pop()();
      }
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
      createBuffer: (d) => { stats.opTrace.push('createBuffer:' + (d.label || '')); return makeBuf(d); },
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
      pushErrorScope(f) { stats.opTrace.push('pushErrorScope:' + f); stats.errorScopePushes.push(f); },
      popErrorScope() {
        stats.opTrace.push('popErrorScope');
        if (opts.deferPopScope) return new Promise(() => {});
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

    let triggerAdapterInfo;
    const adapter = {
      info: opts.asyncAdapterInfo ? undefined : { device: 'MockGPU', architecture: 'MockArch', description: 'Node mock WebGPU' },
      isFallbackAdapter: false,
      requestAdapterInfo: opts.asyncAdapterInfo
        ? () => new Promise((resolve) => { triggerAdapterInfo = resolve; })
        : undefined,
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
      const memGetter = opts.useFakeMemory
        ? () => opts.fakeMemoryObj
        : () => ({ buffer: g.__ambiCapturedBuf });
      const execOpts = {
        canvases,
        getWasmMemory: memGetter,
      };
      if (opts.supportsDisplayP3 !== undefined) {
        execOpts.supportsDisplayP3 = opts.supportsDisplayP3;
      } else if (opts.failP3Configure) {
        execOpts.supportsDisplayP3 = true;
      }
      if (opts.supportsExtendedLinearSRGB !== undefined) {
        execOpts.supportsExtendedLinearSRGB = opts.supportsExtendedLinearSRGB;
      }
      lastExec = g.__ambiRealCreateGPUExecutor(execOpts);
      if (opts.rgba16FloatSupported !== undefined) {
        const origOpen = lastExec.open;
        lastExec.open = function(reqID, cb) {
          return origOpen(reqID, {
            ...cb,
            onAsyncResult(id, ok, payload) {
              if (ok && payload && typeof payload === 'object') {
                payload.rgba16FloatSupported = Boolean(opts.rgba16FloatSupported);
              }
              return cb.onAsyncResult(id, ok, payload);
            },
          });
        };
      }
      const origCancelOpen = lastExec.cancelOpen;
      lastExec.cancelOpen = function() {
        stats.cancelOpenCalls++;
        return origCancelOpen();
      };
      const origDispose = lastExec.dispose;
      lastExec.dispose = function() {
        stats.disposeCalls++;
        origDispose();
        if (opts.throwOnDispose) {
          throw new Error('dispose boom');
        }
      };
      if (opts.throwOnOpen) {
        lastExec.open = function() {
          throw new Error('open sync throw');
        };
      }
      return lastExec;
    };
    const resolveAdapterInfo = (info) => {
      if (triggerAdapterInfo) triggerAdapterInfo(info);
    };
    return { stats, canvases, device, flushWorkDone, flushLastWorkDone, emitUncaptured, emitLost, resolveAdapterInfo, getLastExec: () => lastExec };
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

func openMockDevice(t *testing.T) *Device {
	t.Helper()
	d, err := Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ensureLiveWasmMem()
	return d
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
	d1 := openMockDevice(t)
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

	d2 := openMockDevice(t)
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

	// [P1-1] device.lost during async adapter.requestAdapterInfo() must preserve
	// StageDeviceLost and original message instead of parseOpenError(undefined).
	envLostOpen := newMockEnv(t, map[string]any{"asyncAdapterInfo": true})
	openErrCh := make(chan error, 1)
	go func() {
		_, err := Open(context.Background())
		openErrCh <- err
	}()
	waitMicrotasks(15 * time.Millisecond)
	envLostOpen.Call("emitLost", "open lost")
	openLostErr := <-openErrCh
	if st, ok := webgpu.StageOf(openLostErr); !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("Open during asyncAdapterInfo lost stage = (%v, %v), err=%v", st, ok, openLostErr)
	}
	if !strings.Contains(openLostErr.Error(), "open lost") || strings.Contains(openLostErr.Error(), "<undefined>") {
		t.Fatalf("Open during asyncAdapterInfo lost err = %v", openLostErr)
	}
	if envLostOpen.Get("stats").Get("destroyedDevices").Int() != 1 || envLostOpen.Get("stats").Get("cancelOpenCalls").Int() != 1 || envLostOpen.Get("stats").Get("disposeCalls").Int() != 1 {
		t.Fatalf("abortOpen cleanup stats unexpected: destroyed=%d cancel=%d dispose=%d",
			envLostOpen.Get("stats").Get("destroyedDevices").Int(),
			envLostOpen.Get("stats").Get("cancelOpenCalls").Int(),
			envLostOpen.Get("stats").Get("disposeCalls").Int())
	}
}

func TestRGBA16FloatRejectionKeepsDeviceHealthy(t *testing.T) {
	legacyPayload := js.Global().Get("Object").New()
	if !parseRGBA16FloatSupport(js.Null()) || !parseRGBA16FloatSupport(legacyPayload) {
		t.Fatal("legacy open payload must default to RGBA16Float support")
	}
	legacyPayload.Set("rgba16FloatSupported", true)
	if !parseRGBA16FloatSupport(legacyPayload) {
		t.Fatal("explicit RGBA16Float support was not preserved")
	}
	env := newMockEnv(t, map[string]any{"rgba16FloatSupported": false})
	d := openMockDevice(t)
	defer d.Close()
	if d.supportsRGBA16Float {
		t.Fatal("RGBA16Float was reported as supported")
	}
	shader := d.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: ""})
	layout := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{})
	if shader == 0 || layout == 0 || d.Fault() != nil {
		t.Fatalf("pipeline prerequisites=(%d,%d,%v)", shader, layout, d.Fault())
	}
	defer d.ReleaseShaderModule(shader)
	defer d.ReleasePipelineLayout(layout)
	pipelineDesc := webgpu.RenderPipelineDescriptor{
		Layout: layout, Module: shader, VertexEntry: "vs", FragmentEntry: "fs",
		Format: webgpu.TextureFormatRGBA16Float, WriteMask: webgpu.ColorWriteAll,
	}
	texture16 := d.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA16Float,
	})
	pipeline16 := d.CreateRenderPipeline(pipelineDesc)
	if texture16 != 0 || pipeline16 != 0 || d.Fault() != nil {
		t.Fatalf("RGBA16Float rejection=(%d,%d,%v), want non-destructive rejection", texture16, pipeline16, d.Fault())
	}
	texture8 := d.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	pipelineDesc.Format = webgpu.TextureFormatRGBA8Unorm
	pipeline8 := d.CreateRenderPipeline(pipelineDesc)
	if texture8 == 0 || pipeline8 == 0 || d.Fault() != nil {
		t.Fatalf("8-bit creation after rejection=(%d,%d,%v)", texture8, pipeline8, d.Fault())
	}
	d.Submit(0)
	if err := d.flush(); err != nil || d.Fault() != nil {
		t.Fatalf("Submit/Flush after rejection failed: flush=%v fault=%v", err, d.Fault())
	}
	if got := env.Get("stats").Get("liveTextures").Length(); got != 1 {
		t.Fatalf("live textures = %d, want only the 8-bit texture", got)
	}
	d.ReleaseRenderPipeline(pipeline8)
	d.ReleaseTexture(texture8)
}

func TestSurfaceSyncCallIsolationAndRebuild(t *testing.T) {
	env := newMockEnv(t, map[string]any{"preferredFormat": "rgba8unorm"})
	d := openMockDevice(t)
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
	// Duplicate active CanvasID fails cleanly without poisoning device or truncating error text.
	if _, err := d.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 1}); err == nil || d.Fault() != nil ||
		!strings.Contains(err.Error(), "already has an active surface") || strings.Contains(err.Error(), "(truncated)") {
		t.Fatalf("dup CanvasID err=%v fault=%v", err, d.Fault())
	}
	if _, err := d.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 999}); err == nil || d.Fault() != nil ||
		!strings.Contains(err.Error(), "999 not found") || strings.Contains(err.Error(), "(truncated)") {
		t.Fatalf("unknown CanvasID err=%v fault=%v", err, d.Fault())
	}
	// Preferred rgba8unorm returns single-element slice matching surface zero-copy path.
	caps := d.SurfaceCapabilities(s)
	if len(caps.Formats) != 1 || caps.Formats[0] != webgpu.TextureFormatRGBA8Unorm {
		t.Fatalf("caps = %+v, want [RGBA8Unorm]", caps)
	}
	if len(caps.ColorSpaces) != 1 || caps.ColorSpaces[0] != webgpu.SurfaceColorSpaceSRGB {
		t.Fatalf("caps.ColorSpaces = %v, want [srgb]", caps.ColorSpaces)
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
	dFail := openMockDevice(t)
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
	if !strings.Contains(dFail.Fault().Error(), "configure failed") || strings.Contains(dFail.Fault().Error(), "(truncated)") {
		t.Fatalf("ConfigureSurface error truncated or missing detail: %v", dFail.Fault())
	}

	// Non-fatal DisplayP3 rejection rolls back without poisoning the shared Device.
	_ = newMockEnv(t, map[string]any{"failP3Configure": true})
	dP3 := openMockDevice(t)
	defer dP3.Close()
	sp, err := dP3.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 1})
	if err != nil {
		t.Fatal(err)
	}
	srgbCfg := webgpu.SurfaceConfiguration{
		Format: webgpu.TextureFormatRGBA8Unorm, Usage: webgpu.TextureUsageRenderAttachment,
		Width: 64, Height: 64, AlphaMode: webgpu.AlphaModeOpaque, ColorSpace: webgpu.SurfaceColorSpaceSRGB,
	}
	if err := dP3.ConfigureSurfaceColor(sp, srgbCfg); err != nil {
		t.Fatalf("initial sRGB configure failed: %v", err)
	}
	p3Cfg := srgbCfg
	p3Cfg.ColorSpace = webgpu.SurfaceColorSpaceDisplayP3
	err = dP3.ConfigureSurfaceColor(sp, p3Cfg)
	if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
		t.Fatalf("P3 rejection err = %v, want ErrSurfaceConfigRejected", err)
	}
	if dP3.Fault() != nil || dP3.DeviceLost() {
		t.Fatalf("P3 rejection poisoned shared device: fault=%v lost=%v", dP3.Fault(), dP3.DeviceLost())
	}
	if tx, st := dP3.CurrentTexture(sp); tx == 0 || st != webgpu.SurfaceStatusOptimal {
		t.Fatalf("CurrentTexture after P3 rollback = (%d, %v), want Optimal", tx, st)
	}

	// Double failure (P3 fails AND restore fails) returns ErrSurfaceConfigRecoveryFailed without poisoning Device.
	_ = newMockEnv(t, map[string]any{"failP3Configure": true, "failRestoreConfigure": true})
	dRec := openMockDevice(t)
	defer dRec.Close()
	sr, err := dRec.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := dRec.ConfigureSurfaceColor(sr, srgbCfg); err != nil {
		t.Fatalf("initial sRGB configure failed: %v", err)
	}
	err = dRec.ConfigureSurfaceColor(sr, p3Cfg)
	if !errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) || !errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
		t.Fatalf("double failure err = %v, want ErrSurfaceConfigRecoveryFailed", err)
	}
	if dRec.Fault() != nil || dRec.DeviceLost() {
		t.Fatalf("double failure poisoned shared device: fault=%v lost=%v", dRec.Fault(), dRec.DeviceLost())
	}
}

func TestWriteBarriersSubmitFailureAndRootLifecycle(t *testing.T) {
	// Write -> Release (unsubmitted) triggers automatic empty barrier submit & destroy.
	env := newMockEnv(t, map[string]any{"deferWorkDone": true})
	d := openMockDevice(t)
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
	// Before workDone completes, submitted textures must still be alive.
	if stats.Get("destroyedTextures").Int() != 0 || stats.Get("destroyedBuffers").Int() != 1 {
		t.Fatalf("resources destroyed before submit completion: textures=%d buffers=%d",
			stats.Get("destroyedTextures").Int(), stats.Get("destroyedBuffers").Int())
	}
	env.Call("flushWorkDone")
	waitMicrotasks(10 * time.Millisecond)
	if d.CompletedSeq() != 1 {
		t.Fatalf("CompletedSeq = %d, want 1", d.CompletedSeq())
	}
	if stats.Get("destroyedTextures").Int() != 2 {
		t.Fatalf("expected both textures reclaimed after submit completion, got %d", stats.Get("destroyedTextures").Int())
	}

	// Derived root retention chain: Texture -> TextureView -> BindGroup keeps
	// Texture alive until BindGroup is released (even after Texture/View release).
	texChain := d.CreateTexture(webgpu.TextureDescriptor{Label: "chain", Format: webgpu.TextureFormatRGBA8Unorm, Usage: webgpu.TextureUsageTextureBinding, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}})
	viewChain := d.CreateTextureView(texChain)
	bglChain := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{EntryCount: 1, Entries: [4]webgpu.BindGroupLayoutEntry{
		{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
	}})
	bgChain := d.CreateBindGroup(webgpu.BindGroupDescriptor{Layout: bglChain, EntryCount: 1, Entries: [4]webgpu.BindGroupEntry{
		{Binding: 0, TextureView: viewChain},
	}})
	d.ReleaseTexture(texChain)
	d.ReleaseTextureView(viewChain)
	d.Submit(0)
	if stats.Get("destroyedTextures").Int() != 2 {
		t.Fatalf("Texture destroyed while BindGroup still holds derived ref: %d", stats.Get("destroyedTextures").Int())
	}
	d.ReleaseBindGroup(bgChain)
	d.ReleaseBindGroupLayout(bglChain)
	d.Submit(0)
	if stats.Get("destroyedTextures").Int() != 3 {
		t.Fatalf("Texture not reclaimed after BindGroup release: %d", stats.Get("destroyedTextures").Int())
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
	dFail := openMockDevice(t)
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
	d := openMockDevice(t)
	defer d.Close()

	payload := []byte("0123456789abcdef")
	buf := d.CreateBuffer(webgpu.BufferDescriptor{Label: "mr", Size: uint64(len(payload)), Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination})
	d.WriteBuffer(buf, 0, payload)

	var first, second []byte
	var err1, err2 error
	mapDone := make(chan struct{}, 2)
	d.MapRead(buf, 0, webgpu.WholeSize, func(data []byte, err error) {
		err1 = err
		if err != nil {
			mapDone <- struct{}{}
			return
		}
		first = append([]byte(nil), data...)
		// Confirm JS unmapped the buffer before invoking onMapDone.
		mapped := env.Get("stats").Get("liveBuffers").Index(0).Get("mapped").Bool()
		if mapped {
			t.Errorf("buffer still mapped inside MapRead callback")
		}
		// Reentrantly start a second MapRead on the same buffer; must succeed
		// because JS already called slice() + unmap() + state="Live".
		d.MapRead(buf, 0, 8, func(d2 []byte, e2 error) {
			err2 = e2
			second = append([]byte(nil), d2...)
			mapDone <- struct{}{}
		})
		mapDone <- struct{}{}
	})
	<-d.Wakeup()
	d.PollCallbacks()
	<-mapDone
	<-d.Wakeup()
	d.PollCallbacks()
	<-mapDone
	if err1 != nil || !bytes.Equal(first, payload) {
		t.Fatalf("first MapRead = (%q, %v)", first, err1)
	}
	if err2 != nil || !bytes.Equal(second, payload[:8]) {
		t.Fatalf("reentrant MapRead = (%q, %v)", second, err2)
	}
	// Empty queue must drop backing array reference.
	if d.completedMaps != nil {
		t.Fatalf("completedMaps retained backing slice after drain: len=%d cap=%d", len(d.completedMaps), cap(d.completedMaps))
	}
	d.ReleaseBuffer(buf)
	d.PollCallbacks()
	waitMicrotasks(10 * time.Millisecond)
	if env.Get("stats").Get("destroyedBuffers").Int() != 1 {
		t.Fatalf("buffer not destroyed after MapRead release: %d", env.Get("stats").Get("destroyedBuffers").Int())
	}

	// getMappedRange throwing does not hang and allows reclamation.
	envThrow := newMockEnv(t, map[string]any{"throwOnGetMappedRange": true})
	dThrow := openMockDevice(t)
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

	// WaitIdle race: waitIdle's own onSubmittedWorkDone resolves, emits
	// onSubmitDone which wakes Close(), and waitIdle rechecks the fence before
	// invoking onAsyncResult.
	envRace := newMockEnv(t, map[string]any{"deferWorkDone": true})
	dRace := openMockDevice(t)
	encR := dRace.CreateCommandEncoder()
	cmdR := dRace.Finish(encR)
	dRace.ReleaseCommandEncoder(encR)
	dRace.Submit(cmdR)
	if err := dRace.Fault(); err != nil {
		t.Fatalf("dRace.Submit faulted unexpectedly: %v", err)
	}
	dRace.ReleaseCommandBuffer(cmdR)
	// Drain any earlier wakeup before starting WaitIdle.
	select {
	case <-dRace.Wakeup():
	default:
	}
	waitDone := make(chan struct{})
	closeDone := make(chan struct{})
	go func() {
		dRace.WaitIdle()
		close(waitDone)
	}()
	go func() {
		<-dRace.Wakeup()
		dRace.Close()
		close(closeDone)
	}()
	waitMicrotasks(10 * time.Millisecond)
	envRace.Call("flushLastWorkDone")
	<-waitDone
	<-closeDone
	if dRace.LiveJSFuncs() != 0 {
		t.Fatalf("LiveJSFuncs after WaitIdle close race = %d", dRace.LiveJSFuncs())
	}

	// [P0] Regression: MapRead must not self-deadlock when d.flush() returns ""
	// while reclaim -> flushWriteBarrier -> onSubmittedWorkDone() synchronously
	// throws and latches a fault via onDeviceEvent.
	newMockEnv(t, map[string]any{"syncThrowOnWorkDone": true})
	dDeadlock := openMockDevice(t)
	defer dDeadlock.Close()
	bBarrier := dDeadlock.CreateBuffer(webgpu.BufferDescriptor{Label: "wb", Size: 16, Usage: webgpu.BufferUsageCopyDestination})
	bTarget := dDeadlock.CreateBuffer(webgpu.BufferDescriptor{Label: "tgt", Size: 16, Usage: webgpu.BufferUsageMapRead})
	dDeadlock.WriteBuffer(bBarrier, 0, []byte{1, 2, 3, 4})
	dDeadlock.ReleaseBuffer(bBarrier)
	var dlErr error
	dlCalled := false
	dDeadlock.MapRead(bTarget, 0, 16, func(_ []byte, err error) {
		dlCalled = true
		dlErr = err
	})
	if !dlCalled || dlErr == nil || !strings.Contains(dlErr.Error(), "sync workDone boom") {
		t.Fatalf("MapRead syncThrowOnWorkDone = (called=%v, err=%v)", dlCalled, dlErr)
	}
	if _, _, regErr := dDeadlock.registerAsyncIfOpen(); regErr == nil {
		t.Fatal("registerAsyncIfOpen succeeded on faulted device")
	} else if st, ok := webgpu.StageOf(regErr); !ok || st != webgpu.StageDevice {
		t.Fatalf("registerAsyncIfOpen fault stage = (%v, %v), want StageDevice", st, ok)
	}

	// [P2-1] Regression: PushErrorScope rechecks openAndOK() after d.flush() returns nil.
	newMockEnv(t, map[string]any{"syncThrowOnWorkDone": true})
	dScopeFlush := openMockDevice(t)
	defer dScopeFlush.Close()
	bScopeBarrier := dScopeFlush.CreateBuffer(webgpu.BufferDescriptor{Label: "swb", Size: 16, Usage: webgpu.BufferUsageCopyDestination})
	dScopeFlush.WriteBuffer(bScopeBarrier, 0, []byte{1, 2, 3, 4})
	dScopeFlush.ReleaseBuffer(bScopeBarrier)
	if err := dScopeFlush.PushErrorScope("validation"); err == nil || !strings.Contains(err.Error(), "sync workDone boom") {
		t.Fatalf("PushErrorScope after sync fault in flush = %v, want sync workDone boom", err)
	}
}

func TestPanicsCloseDisposeErrorScopesAndWriteDirect(t *testing.T) {
	// PollCallbacks panic preserves remaining queued completions.
	newMockEnv(t, nil)
	d := openMockDevice(t)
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
	dClose := openMockDevice(t)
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

	// Error scopes flush pending encoder commands before Push/PopErrorScope.
	envDirect := newMockEnv(t, map[string]any{"popScopeErr": "validation oops"})
	dDirect := openMockDevice(t)
	defer dDirect.Close()
	_ = dDirect.CreateBuffer(webgpu.BufferDescriptor{Label: "pre", Size: 16, Usage: webgpu.BufferUsageUniform})
	if err := dDirect.PushErrorScope("validation"); err != nil {
		t.Fatal(err)
	}
	_ = dDirect.CreateBuffer(webgpu.BufferDescriptor{Label: "scoped", Size: 16, Usage: webgpu.BufferUsageUniform})
	if err := dDirect.PopErrorScope(context.Background()); err == nil || !strings.Contains(err.Error(), "validation oops") {
		t.Fatalf("PopErrorScope err = %v", err)
	}
	trace := envDirect.Get("stats").Get("opTrace")
	traceStr := make([]string, trace.Length())
	for i := range trace.Length() {
		traceStr[i] = trace.Index(i).String()
	}
	joinedTrace := strings.Join(traceStr, ",")
	if joinedTrace != "createBuffer:pre,pushErrorScope:validation,createBuffer:scoped,popErrorScope" {
		t.Fatalf("error scope flush order = %s, want createBuffer:pre,pushErrorScope:validation,createBuffer:scoped,popErrorScope", joinedTrace)
	}

	// Closing while PopErrorScope is suspended returns ErrDeviceClosed.
	newMockEnv(t, map[string]any{"deferPopScope": true})
	dScopeClose := openMockDevice(t)
	scopeErrCh := make(chan error, 1)
	go func() {
		scopeErrCh <- dScopeClose.PopErrorScope(context.Background())
	}()
	waitMicrotasks(10 * time.Millisecond)
	dScopeClose.Close()
	if err := <-scopeErrCh; !errors.Is(err, ErrDeviceClosed) {
		t.Fatalf("suspended PopErrorScope after Close = %v, want ErrDeviceClosed", err)
	}

	// Open with synchronous throw inside exec.open must rethrow and clean up callbacks via defer.
	envThrowOpen := newMockEnv(t, map[string]any{"throwOnOpen": true})
	var openPanic any
	func() {
		defer func() { openPanic = recover() }()
		_, _ = Open(context.Background())
	}()
	if openPanic == nil {
		t.Fatal("expected Open to propagate synchronous panic from exec.open")
	}
	if envThrowOpen.Get("stats").Get("cancelOpenCalls").Int() != 1 || envThrowOpen.Get("stats").Get("disposeCalls").Int() != 1 {
		t.Fatalf("throwOnOpen did not run abortOpen cleanup: cancel=%d dispose=%d",
			envThrowOpen.Get("stats").Get("cancelOpenCalls").Int(),
			envThrowOpen.Get("stats").Get("disposeCalls").Int())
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
	dErr := openMockDevice(t)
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
	dBuf := openMockDevice(t)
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
	// Verify deterministic refreshMemory() on executor when wasmMemory.buffer swaps.
	fakeMem := js.Global().Get("Object").New()
	buf1 := js.Global().Get("ArrayBuffer").New(128)
	buf2 := js.Global().Get("ArrayBuffer").New(128)
	fakeMem.Set("buffer", buf1)
	envSwap := newMockEnv(t, map[string]any{"useFakeMemory": true, "fakeMemoryObj": fakeMem})
	swapExec := js.Global().Get("__ambiCreateGPUExecutor").Invoke()
	u8v1 := js.Global().Get("Uint8Array").New(buf1)
	u8v1.SetIndex(0, opFlushWrites)
	swapExec.Call("open", 1, js.Global().Call("eval", "({ onSubmitDone() {}, onMapDone() {}, onDeviceEvent() {}, onAsyncResult() {} })"))
	waitMicrotasks(10 * time.Millisecond)
	// First non-empty flush executes refreshMemory() and caches buf1.
	if msg := swapExec.Call("flush", 0, 1, 0, 0).String(); msg != "" {
		t.Fatalf("first fake flush failed: %s", msg)
	}
	// Poison buf1 with invalid opcode 0xff so reading stale cachedBuf would fail.
	u8v1.SetIndex(0, 0xff)
	u8v2 := js.Global().Get("Uint8Array").New(buf2)
	u8v2.SetIndex(0, opFlushWrites)
	fakeMem.Set("buffer", buf2)
	if msg := swapExec.Call("flush", 0, 1, 0, 0).String(); msg != "" {
		t.Fatalf("flush after buffer swap failed: %s", msg)
	}
	swapExec.Call("dispose")
	_ = envSwap

	// Verify Close releases cmdEncoder backing buffers and parseOpenError handles missing props.
	dBuf.Close()
	if dBuf.enc.cmdBuf != nil || dBuf.enc.stagingBuf != nil {
		t.Fatal("Close did not release encoder backing buffers")
	}
	emptyObj := js.Global().Get("Object").New()
	if err := parseOpenError(emptyObj); err == nil {
		t.Fatal("parseOpenError({}) returned nil")
	}
	if err := dBuf.PopErrorScope(context.Background()); !errors.Is(err, ErrDeviceClosed) {
		t.Fatalf("PopErrorScope after Close = %v, want ErrDeviceClosed", err)
	}
	if _, err := dBuf.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 1}); !errors.Is(err, ErrDeviceClosed) {
		t.Fatalf("CreateSurface after Close = %v, want ErrDeviceClosed", err)
	}
}

func TestSurfaceHDRAndInvalidColorPairGuard(t *testing.T) {
	// 1. Default device (extended linear sRGB unsupported):
	//    - Invalid (format, colorSpace) pairs fail before syncCall (0 IPC, 0 Fault).
	//    - SurfaceCapabilities omits RGBA16Float and ExtendedLinearSRGB.
	//    - Valid HDR pair on unsupported device returns non-fatal ErrSurfaceConfigRejected.
	envNoHDR := newMockEnv(t, map[string]any{
		"preferredFormat":            "rgba8unorm",
		"supportsDisplayP3":          true,
		"supportsExtendedLinearSRGB": false,
	})
	dNoHDR := openMockDevice(t)
	defer dNoHDR.Close()

	sNoHDR, err := dNoHDR.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 1})
	if err != nil {
		t.Fatal(err)
	}
	capsNoHDR := dNoHDR.SurfaceCapabilities(sNoHDR)
	for _, f := range capsNoHDR.Formats {
		if f == webgpu.TextureFormatRGBA16Float {
			t.Fatalf("unsupported HDR device advertised RGBA16Float: %+v", capsNoHDR)
		}
	}
	for _, cs := range capsNoHDR.ColorSpaces {
		if cs == webgpu.SurfaceColorSpaceExtendedLinearSRGB {
			t.Fatalf("unsupported HDR device advertised ExtendedLinearSRGB: %+v", capsNoHDR)
		}
	}

	invalidPairs := []struct {
		format webgpu.TextureFormat
		cs     webgpu.SurfaceColorSpace
	}{
		{webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceExtendedLinearSRGB},
		{webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceExtendedLinearSRGB},
		{webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceSRGB},
		{webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceDisplayP3},
		{webgpu.TextureFormatR8Unorm, webgpu.SurfaceColorSpaceSRGB},
	}
	for _, pair := range invalidPairs {
		err := dNoHDR.ConfigureSurfaceColor(sNoHDR, webgpu.SurfaceConfiguration{
			Format:     pair.format,
			Usage:      webgpu.TextureUsageRenderAttachment,
			Width:      64,
			Height:     64,
			AlphaMode:  webgpu.AlphaModeOpaque,
			ColorSpace: pair.cs,
		})
		if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
			t.Fatalf("invalid pair (%v, %v) err = %v, want ErrSurfaceConfigRejected", pair.format, pair.cs, err)
		}
		if dNoHDR.Fault() != nil || dNoHDR.DeviceLost() {
			t.Fatalf("invalid pair (%v, %v) poisoned device: fault=%v lost=%v", pair.format, pair.cs, dNoHDR.Fault(), dNoHDR.DeviceLost())
		}
	}
	if calls := envNoHDR.Get("stats").Get("configureCalls").Int(); calls != 0 {
		t.Fatalf("invalid pairs issued %d configureCalls, want 0 (zero IPC)", calls)
	}

	// Valid HDR pair on device without srgb-linear returns non-fatal rejection with 0 configureCalls.
	err = dNoHDR.ConfigureSurfaceColor(sNoHDR, webgpu.SurfaceConfiguration{
		Format:     webgpu.TextureFormatRGBA16Float,
		Usage:      webgpu.TextureUsageRenderAttachment,
		Width:      64,
		Height:     64,
		AlphaMode:  webgpu.AlphaModeOpaque,
		ColorSpace: webgpu.SurfaceColorSpaceExtendedLinearSRGB,
	})
	if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || dNoHDR.Fault() != nil {
		t.Fatalf("unsupported HDR err=%v fault=%v", err, dNoHDR.Fault())
	}
	if calls := envNoHDR.Get("stats").Get("configureCalls").Int(); calls != 0 {
		t.Fatalf("unsupported HDR issued %d configureCalls, want 0", calls)
	}

	// 2. HDR-capable device advertises RGBA16Float + ExtendedLinearSRGB, configures
	//    toneMapping:"extended" for HDR and toneMapping:"standard" when switching back to SDR.
	envHDR := newMockEnv(t, map[string]any{
		"preferredFormat":            "rgba8unorm",
		"supportsDisplayP3":          true,
		"supportsExtendedLinearSRGB": true,
	})
	dHDR := openMockDevice(t)
	defer dHDR.Close()

	sHDR, err := dHDR.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 1})
	if err != nil {
		t.Fatal(err)
	}
	capsHDR := dHDR.SurfaceCapabilities(sHDR)
	if len(capsHDR.Formats) != 2 || capsHDR.Formats[0] != webgpu.TextureFormatRGBA8Unorm || capsHDR.Formats[1] != webgpu.TextureFormatRGBA16Float {
		t.Fatalf("HDR caps.Formats = %v, want [RGBA8Unorm, RGBA16Float]", capsHDR.Formats)
	}
	if len(capsHDR.ColorSpaces) != 3 ||
		capsHDR.ColorSpaces[0] != webgpu.SurfaceColorSpaceSRGB ||
		capsHDR.ColorSpaces[1] != webgpu.SurfaceColorSpaceDisplayP3 ||
		capsHDR.ColorSpaces[2] != webgpu.SurfaceColorSpaceExtendedLinearSRGB {
		t.Fatalf("HDR caps.ColorSpaces = %v, want [srgb, display-p3, extended-linear-srgb]", capsHDR.ColorSpaces)
	}

	hdrCfg := webgpu.SurfaceConfiguration{
		Format:     webgpu.TextureFormatRGBA16Float,
		Usage:      webgpu.TextureUsageRenderAttachment,
		Width:      128,
		Height:     96,
		AlphaMode:  webgpu.AlphaModeOpaque,
		ColorSpace: webgpu.SurfaceColorSpaceExtendedLinearSRGB,
	}
	if err := dHDR.ConfigureSurfaceColor(sHDR, hdrCfg); err != nil {
		t.Fatalf("HDR ConfigureSurfaceColor failed: %v", err)
	}
	if dHDR.Fault() != nil {
		t.Fatalf("unexpected fault after HDR configure: %v", dHDR.Fault())
	}
	if envHDR.Get("stats").Get("configureCalls").Int() != 1 {
		t.Fatalf("configureCalls = %d, want 1", envHDR.Get("stats").Get("configureCalls").Int())
	}

	sdrCfg := webgpu.SurfaceConfiguration{
		Format:     webgpu.TextureFormatRGBA8Unorm,
		Usage:      webgpu.TextureUsageRenderAttachment,
		Width:      128,
		Height:     96,
		AlphaMode:  webgpu.AlphaModeOpaque,
		ColorSpace: webgpu.SurfaceColorSpaceSRGB,
	}
	if err := dHDR.ConfigureSurfaceColor(sHDR, sdrCfg); err != nil {
		t.Fatalf("SDR fallback ConfigureSurfaceColor failed: %v", err)
	}
	if dHDR.Fault() != nil {
		t.Fatalf("unexpected fault after SDR fallback configure: %v", dHDR.Fault())
	}
}

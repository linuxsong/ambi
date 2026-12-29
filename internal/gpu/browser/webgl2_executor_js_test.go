//go:build js && wasm

package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"syscall/js"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

func installMockWebGL2Harness(t *testing.T) {
	t.Helper()
	execB64 := base64.StdEncoding.EncodeToString([]byte(ExecutorJS))
	gl2B64 := base64.StdEncoding.EncodeToString([]byte(WebGL2ExecutorJS))
	shB64 := base64.StdEncoding.EncodeToString([]byte(WebGL2ShadersJS))
	script := `
(function(execB64, gl2B64, shB64) {
  const g = globalThis;
  g.__ambiLoadWebGL2Bundle = async function() {
    if (!g.__ambiGL2Bundle) {
      const [execMod, gl2Mod, shMod] = await Promise.all([
        import('data:text/javascript;base64,' + execB64),
        import('data:text/javascript;base64,' + gl2B64),
        import('data:text/javascript;base64,' + shB64),
      ]);
      g.__ambiGL2Bundle = { execMod, gl2Mod, shMod };
    }
    return g.__ambiGL2Bundle;
  };
  g.__ambiMakeMockWebGL2Env = function(opts) {
    opts = opts || {};
    const stats = {
      contextAttrs: null,
      deletedBuffers: 0,
      deletedTextures: 0,
      deletedFramebuffers: 0,
      deletedSamplers: 0,
      deletedPrograms: 0,
      deletedVAOs: 0,
      bufferSubDataCalls: 0,
      texSubImageCalls: 0,
      blitCalls: [],
      readPixelsCalls: 0,
      scissorCalls: [],
      drawCalls: 0,
      flushCalls: 0,
      finishCalls: 0,
      boundBuffers: [],
      boundRangeOffsets: [],
      unbindTexCalls: 0,
      lastClearColor: null,
      lastBlendFunc: null,
      lastColorMask: null,
      preventedDefault: 0,
      webgl2LoadCount: 0,
      shaderLoadCount: 0,
    };
    const errQueue = Array.isArray(opts.errorQueue) ? opts.errorQueue.slice() : [];
    let lost = Boolean(opts.initiallyLost);
    let loseOnClear = Boolean(opts.loseOnClear);
    let nextID = 1;
    const listeners = new Map();
    const textures = new Map();
    const fboAttachments = new Map();
    const buffers = new Map();
    let readFB = null;
    let drawFB = null;
    let boundFB = null;
    let boundArrayBuf = null;
    let boundUniformBuf = null;
    let activeTexUnit = 0;

    const gl = {
      NO_ERROR: 0,
      INVALID_ENUM: 0x0500,
      INVALID_VALUE: 0x0501,
      INVALID_OPERATION: 0x0502,
      OUT_OF_MEMORY: 0x0505,
      CONTEXT_LOST_WEBGL: 0x9242,
      ARRAY_BUFFER: 0x8892,
      UNIFORM_BUFFER: 0x8a11,
      DYNAMIC_DRAW: 0x88e8,
      TEXTURE_2D: 0x0de1,
      TEXTURE0: 0x84c0,
      TEXTURE_MIN_FILTER: 0x2801,
      TEXTURE_MAG_FILTER: 0x2800,
      TEXTURE_WRAP_S: 0x2802,
      TEXTURE_WRAP_T: 0x2803,
      NEAREST: 0x2600,
      LINEAR: 0x2601,
      CLAMP_TO_EDGE: 0x812f,
      R8: 0x8229,
      RED: 0x1903,
      RGBA8: 0x8058,
      RGBA: 0x1908,
      RGBA32F: 0x8814,
      UNSIGNED_BYTE: 0x1401,
      FLOAT: 0x1406,
      FRAMEBUFFER: 0x8d40,
      READ_FRAMEBUFFER: 0x8ca8,
      DRAW_FRAMEBUFFER: 0x8ca9,
      COLOR_ATTACHMENT0: 0x8ce0,
      FRAMEBUFFER_COMPLETE: 0x8cd5,
      COLOR_BUFFER_BIT: 0x4000,
      SCISSOR_TEST: 0x0c11,
      CULL_FACE: 0x0b44,
      DEPTH_TEST: 0x0b71,
      STENCIL_TEST: 0x0be2,
      BLEND: 0x0be2 + 1,
      FUNC_ADD: 0x8006,
      ONE: 1,
      SRC_ALPHA: 0x0302,
      ONE_MINUS_SRC_ALPHA: 0x0303,
      TRIANGLES: 4,
      VERTEX_SHADER: 0x8b31,
      FRAGMENT_SHADER: 0x8b30,
      COMPILE_STATUS: 0x8b81,
      LINK_STATUS: 0x8b82,
      INVALID_INDEX: 0xffffffff,
      MAX_TEXTURE_SIZE: 0x0d33,
      UNIFORM_BUFFER_OFFSET_ALIGNMENT: 0x8a34,
      RENDERER: 0x1f01,
      VERSION: 0x1f02,
      UNPACK_ALIGNMENT: 0x0cf5,
      PACK_ALIGNMENT: 0x0d05,

      isContextLost: () => lost,
      getError: () => (errQueue.length > 0 ? errQueue.shift() : 0),
      getParameter(p) {
        if (p === gl.MAX_TEXTURE_SIZE) return opts.maxTextureSize || 4096;
        if (p === gl.UNIFORM_BUFFER_OFFSET_ALIGNMENT) return opts.uboAlign || 256;
        if (p === gl.RENDERER) return 'MockWebGL2';
        if (p === gl.VERSION) return 'WebGL 2.0 Mock';
        if (p === 0x9246) return 'MockWebGL2Renderer';
        if (p === 0x9245) return 'MockVendor';
        return 0;
      },
      getExtension(name) {
        if (name === 'WEBGL_debug_renderer_info') {
          return { UNMASKED_RENDERER_WEBGL: 0x9246, UNMASKED_VENDOR_WEBGL: 0x9245 };
        }
        return null;
      },
      createVertexArray: () => ({ id: nextID++ }),
      bindVertexArray() {},
      deleteVertexArray() { stats.deletedVAOs++; },
      createBuffer() {
        const b = { id: nextID++, data: new Uint8Array(0) };
        buffers.set(b.id, b);
        return b;
      },
      bindBuffer(target, b) {
        if (target === gl.ARRAY_BUFFER) boundArrayBuf = b;
        if (target === gl.UNIFORM_BUFFER) boundUniformBuf = b;
        if (b) stats.boundBuffers.push({ target, id: b.id });
      },
      bufferData(target, sizeOrData) {
        const b = target === gl.ARRAY_BUFFER ? boundArrayBuf : boundUniformBuf;
        if (!b) return;
        const n = typeof sizeOrData === 'number' ? sizeOrData : sizeOrData.byteLength;
        b.data = new Uint8Array(n);
      },
      bufferSubData(target, offset, src) {
        stats.bufferSubDataCalls++;
        const b = target === gl.ARRAY_BUFFER ? boundArrayBuf : boundUniformBuf;
        if (!b) return;
        const u8 = src instanceof Uint8Array ? src : new Uint8Array(src.buffer, src.byteOffset, src.byteLength);
        b.data.set(u8, offset);
      },
      bindBufferRange(target, bp, b, off, size) {
        stats.boundRangeOffsets.push({ target, bp, id: b.id, off, size });
      },
      deleteBuffer() { stats.deletedBuffers++; },
      createTexture() {
        const tx = { id: nextID++, format: 0, w: 0, h: 0, pixels: null };
        textures.set(tx.id, tx);
        return tx;
      },
      bindTexture(target, tx) {
        if (tx === null) stats.unbindTexCalls++;
        gl._curTex = tx;
      },
      texStorage2D(target, levels, internalFormat, w, h) {
        if (!gl._curTex) return;
        gl._curTex.format = internalFormat;
        gl._curTex.w = w;
        gl._curTex.h = h;
        gl._curTex.pixels = new Uint8Array(w * h * 4);
      },
      texParameteri() {},
      pixelStorei() {},
      texSubImage2D(target, level, x, y, w, h, fmt, type, src) {
        stats.texSubImageCalls++;
        const tx = gl._curTex;
        if (!tx || !tx.pixels) return;
        const u8 = src instanceof Uint8Array ? src : new Uint8Array(src.buffer, src.byteOffset, src.byteLength);
        const bpp = fmt === gl.RED ? 1 : 4;
        for (let row = 0; row < h; row++) {
          for (let col = 0; col < w; col++) {
            const dst = ((y + row) * tx.w + (x + col)) * 4;
            const s = (row * w + col) * bpp;
            tx.pixels[dst] = u8[s];
            tx.pixels[dst + 1] = bpp === 1 ? 0 : u8[s + 1];
            tx.pixels[dst + 2] = bpp === 1 ? 0 : u8[s + 2];
            tx.pixels[dst + 3] = bpp === 1 ? 255 : u8[s + 3];
          }
        }
      },
      deleteTexture() { stats.deletedTextures++; },
      createSampler: () => ({ id: nextID++ }),
      samplerParameteri() {},
      bindSampler() {},
      deleteSampler() { stats.deletedSamplers++; },
      activeTexture(unit) { activeTexUnit = unit - gl.TEXTURE0; },
      createFramebuffer: () => ({ id: nextID++ }),
      bindFramebuffer(target, fb) {
        if (target === gl.FRAMEBUFFER) { boundFB = fb; readFB = fb; drawFB = fb; }
        else if (target === gl.READ_FRAMEBUFFER) readFB = fb;
        else if (target === gl.DRAW_FRAMEBUFFER) drawFB = fb;
      },
      framebufferTexture2D(target, att, textarget, tx) {
        if (boundFB) fboAttachments.set(boundFB.id, tx);
      },
      checkFramebufferStatus: () => gl.FRAMEBUFFER_COMPLETE,
      deleteFramebuffer() { stats.deletedFramebuffers++; },
      blitFramebuffer(sx0, sy0, sx1, sy1, dx0, dy0, dx1, dy1) {
        stats.blitCalls.push([sx0, sy0, sx1, sy1, dx0, dy0, dx1, dy1]);
      },
      readPixels(sx, sy, w, h, fmt, type, dst) {
        stats.readPixelsCalls++;
        const tx = readFB ? fboAttachments.get(readFB.id) : null;
        for (let row = 0; row < h; row++) {
          for (let col = 0; col < w; col++) {
            const d = (row * w + col) * 4;
            if (tx && tx.pixels) {
              const s = ((sy + row) * tx.w + (sx + col)) * 4;
              dst[d] = tx.pixels[s];
              dst[d + 1] = tx.pixels[s + 1];
              dst[d + 2] = tx.pixels[s + 2];
              dst[d + 3] = tx.pixels[s + 3];
            } else {
              dst[d] = 10 + col;
              dst[d + 1] = 20 + sy + row;
              dst[d + 2] = 30;
              dst[d + 3] = 255;
            }
          }
        }
      },
      viewport() {},
      scissor(x, y, w, h) { stats.scissorCalls.push([x, y, w, h]); },
      enable() {},
      disable() {},
      colorMask(r, g, b, a) { stats.lastColorMask = [r, g, b, a]; },
      blendEquationSeparate() {},
      blendFuncSeparate(a, b, c, d) { stats.lastBlendFunc = [a, b, c, d]; },
      clearColor(r, g, b, a) { stats.lastClearColor = [r, g, b, a]; },
      clear() {
        if (loseOnClear) {
          loseOnClear = false;
          lost = true;
        }
      },
      createShader: () => ({ id: nextID++ }),
      shaderSource() {},
      compileShader() {},
      getShaderParameter: () => true,
      getShaderInfoLog: () => '',
      deleteShader() {},
      createProgram: () => ({ id: nextID++ }),
      attachShader() {},
      linkProgram() {},
      getProgramParameter: () => true,
      getProgramInfoLog: () => '',
      deleteProgram() { stats.deletedPrograms++; },
      getUniformBlockIndex: () => 0,
      uniformBlockBinding() {},
      useProgram() {},
      getUniformLocation: () => ({ id: nextID++ }),
      uniform1i() {},
      uniform2f() {},
      vertexAttribPointer() {},
      vertexAttribDivisor() {},
      enableVertexAttribArray() {},
      disableVertexAttribArray() {},
      drawArraysInstanced() { stats.drawCalls++; },
      flush() { stats.flushCalls++; },
      finish() { stats.finishCalls++; },
    };

    const canvas = {
      width: 1,
      height: 1,
      getContext(kind, attrs) {
        if (kind !== 'webgl2') return null;
        stats.contextAttrs = attrs ? { ...attrs } : null;
        if (opts.noWebGL2) return null;
        return gl;
      },
      addEventListener(type, fn) {
        let set = listeners.get(type);
        if (!set) { set = new Set(); listeners.set(type, set); }
        set.add(fn);
      },
      removeEventListener(type, fn) {
        const set = listeners.get(type);
        if (set) set.delete(fn);
      },
    };
    const emit = (type, ev) => {
      const set = listeners.get(type);
      if (!set) return;
      for (const fn of Array.from(set)) fn(ev);
    };
    const canvases = new Map([[1, canvas]]);
    const bundle = g.__ambiGL2Bundle;
    g.__ambiCreateGPUExecutor = () =>
      bundle.execMod.createGPUExecutor({
        canvases,
        getWasmMemory: () => ({ buffer: g.__ambiCapturedBuf }),
        forceWebGL2: opts.forceWebGL2 !== false,
        preserveDrawingBuffer: Boolean(opts.preserveDrawingBuffer),
        loadWebGL2Executor: async () => { stats.webgl2LoadCount++; return bundle.gl2Mod; },
        loadWebGL2Shaders: async () => { stats.shaderLoadCount++; return bundle.shMod; },
        createWebGPU: opts.createWebGPU,
      });
    return {
      stats,
      canvas,
      gl,
      buffers,
      textures,
      setLost(v) { lost = Boolean(v); },
      setLoseOnClear(v) { loseOnClear = Boolean(v); },
      pushError(code) { errQueue.push(code); },
      emitLost() {
        lost = true;
        emit('webglcontextlost', { preventDefault() { stats.preventedDefault++; } });
      },
      emitRestored() {
        lost = false;
        emit('webglcontextrestored', {});
      },
    };
  };
})('` + execB64 + `', '` + gl2B64 + `', '` + shB64 + `');
`
	js.Global().Call("eval", script)
	if !js.Global().Get("__ambiLoadWebGL2Bundle").Truthy() {
		t.Fatal("failed to register WebGL2 harness")
	}
	done := make(chan string, 1)
	thenFn := js.FuncOf(func(_ js.Value, _ []js.Value) any { done <- ""; return nil })
	catchFn := js.FuncOf(func(_ js.Value, args []js.Value) any {
		done <- args[0].String()
		return nil
	})
	defer thenFn.Release()
	defer catchFn.Release()
	js.Global().Call("__ambiLoadWebGL2Bundle").Call("then", thenFn, catchFn)
	if msg := <-done; msg != "" {
		t.Fatalf("failed loading WebGL2 bundle: %s", msg)
	}
	ensureLiveWasmMem()
}

func TestWebGL2ExecutorSurfaceLifecycleAndBoundaries(t *testing.T) {
	installNodeExecutorHarness(t)
	installMockWebGL2Harness(t)

	env := js.Global().Call("__ambiMakeMockWebGL2Env", map[string]any{"forceWebGL2": true})
	d, err := Open(context.Background())
	if err != nil {
		t.Fatalf("Open(WebGL2) failed: %v", err)
	}
	defer func() {
		d.Close()
		if live := d.LiveJSFuncs(); live != 0 {
			t.Fatalf("LiveJSFuncs after Close = %d, want 0", live)
		}
	}()

	// Context attributes match default preserveDrawingBuffer=false, antialias=false.
	attrs := env.Get("stats").Get("contextAttrs")
	if attrs.Get("preserveDrawingBuffer").Bool() || attrs.Get("antialias").Bool() || attrs.Get("alpha").Bool() {
		t.Fatalf("unexpected default WebGL2 context attrs: %+v", attrs)
	}

	// Only canvasID=1 is allowed.
	if _, err := d.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 2}); err == nil {
		t.Fatal("expected canvasID=2 rejection on WebGL2")
	}
	if d.Fault() != nil {
		t.Fatalf("CreateSurface validation failure should not poison device: %v", d.Fault())
	}

	surf, err := d.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 1})
	if err != nil {
		t.Fatalf("CreateSurface(1) failed: %v", err)
	}
	caps := d.SurfaceCapabilities(surf)
	if len(caps.Formats) != 1 || caps.Formats[0] != webgpu.TextureFormatRGBA8Unorm {
		t.Fatalf("SurfaceCapabilities.Formats = %v, want [RGBA8Unorm]", caps.Formats)
	}
	if len(caps.ColorSpaces) != 1 || caps.ColorSpaces[0] != webgpu.SurfaceColorSpaceSRGB {
		t.Fatalf("SurfaceCapabilities.ColorSpaces = %v, want [srgb]", caps.ColorSpaces)
	}

	// Before ConfigureSurface: CurrentTexture and Present return SurfaceStatusError without poisoning Fault().
	if tx, st := d.CurrentTexture(surf); tx != 0 || st != webgpu.SurfaceStatusError || d.Fault() != nil {
		t.Fatalf("CurrentTexture before Configure = (%d, %v, fault=%v), want (0, Error, nil)", tx, st, d.Fault())
	}
	if st := d.Present(surf); st != webgpu.SurfaceStatusError || d.Fault() != nil {
		t.Fatalf("Present before Configure = (%v, fault=%v), want (Error, nil)", st, d.Fault())
	}

	d.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
		Format:    webgpu.TextureFormatRGBA8Unorm,
		AlphaMode: webgpu.AlphaModeOpaque,
		Width:     64,
		Height:    32,
	})
	if d.Fault() != nil {
		t.Fatalf("ConfigureSurface failed: %v", d.Fault())
	}
	tex, st := d.CurrentTexture(surf)
	if tex == 0 || st != webgpu.SurfaceStatusOptimal {
		t.Fatalf("CurrentTexture after Configure = (%d, %v), want non-zero Optimal", tex, st)
	}
	view := d.CreateTextureView(tex)
	if view == 0 {
		t.Fatal("expected non-zero defaultTexture view")
	}

	// Render pass against defaultTexture sets flipped scissor (y=fbH-(y+h)) and clears.
	enc := d.CreateCommandEncoder()
	pass := d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           view,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     webgpu.Color{Red: 0.2, Green: 0.4, Blue: 0.6, Alpha: 1},
		},
	})
	d.SetScissorRect(pass, 4, 6, 10, 8)
	d.EndRenderPass(pass)
	cmd := d.Finish(enc)
	d.ReleaseCommandEncoder(enc)
	d.Submit(cmd)
	d.ReleaseCommandBuffer(cmd)
	d.ReleaseTextureView(view)
	d.ReleaseTexture(tex)
	if d.Fault() != nil {
		t.Fatalf("defaultTexture pass failed: %v", d.Fault())
	}
	sciss := env.Get("stats").Get("scissorCalls")
	if sciss.Length() != 1 || sciss.Index(0).Index(1).Int() != 32-(6+8) {
		t.Fatalf("defaultTexture scissor Y flip mismatch: len=%d got=%v", sciss.Length(), sciss)
	}

	// Unconfigure must not zero canvas width/height.
	d.UnconfigureSurface(surf)
	if env.Get("canvas").Get("width").Int() != 64 || env.Get("canvas").Get("height").Int() != 32 {
		t.Fatalf("UnconfigureSurface modified canvas dimensions")
	}
	d.ReleaseSurface(surf)
	if env.Get("stats").Get("deletedVAOs").Int() != 0 {
		t.Fatal("ReleaseSurface must not destroy GL context")
	}
}

func TestWebGL2ExecutorFailClosedSubsetsReadbackAndMapRead(t *testing.T) {
	installNodeExecutorHarness(t)
	installMockWebGL2Harness(t)

	// 1. Fail-closed buffer usage combinations (D2926).
	for _, usage := range []webgpu.BufferUsage{
		webgpu.BufferUsageStorage,
		webgpu.BufferUsageVertex | webgpu.BufferUsageUniform,
		webgpu.BufferUsageMapRead | webgpu.BufferUsageVertex,
		webgpu.BufferUsageMapRead | webgpu.BufferUsageUniform,
	} {
		js.Global().Call("__ambiMakeMockWebGL2Env", map[string]any{"forceWebGL2": true})
		d, err := Open(context.Background())
		if err != nil {
			t.Fatalf("Open failed: %v", err)
		}
		d.CreateBuffer(webgpu.BufferDescriptor{Label: "bad", Size: 64, Usage: usage})
		d.Submit(0)
		if d.Fault() == nil {
			d.Close()
			t.Fatalf("expected Fail-Closed fault for usage=0x%x", usage)
		}
		d.Close()
	}

	// 2. BGRA8 readback, MapRead WholeSize + deferred delete.
	js.Global().Call("__ambiMakeMockWebGL2Env", map[string]any{"forceWebGL2": true})
	d, err := Open(context.Background())
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer d.Close()

	bgraTex := d.CreateTexture(webgpu.TextureDescriptor{
		Label:  "bgra",
		Format: webgpu.TextureFormatBGRA8Unorm,
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1},
	})
	bgraIn := []byte{10, 20, 30, 255, 40, 50, 60, 255} // [B,G,R,A]
	d.WriteTexture(
		webgpu.TextureCopy{Texture: bgraTex},
		bgraIn,
		webgpu.TextureDataLayout{BytesPerRow: 0, RowsPerImage: 1},
		webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1},
	)
	dstBuf := d.CreateBuffer(webgpu.BufferDescriptor{
		Label: "rb",
		Size:  16,
		Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination,
	})
	enc := d.CreateCommandEncoder()
	d.CopyTextureToBuffer(
		enc,
		webgpu.TextureCopy{Texture: bgraTex},
		webgpu.BufferCopy{Buffer: dstBuf, Layout: webgpu.TextureDataLayout{Offset: 4, BytesPerRow: 0}},
		webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1},
	)
	cmd := d.Finish(enc)
	d.ReleaseCommandEncoder(enc)
	d.Submit(cmd)
	d.ReleaseCommandBuffer(cmd)

	var mapped []byte
	var mapErr error
	d.MapRead(dstBuf, 4, webgpu.WholeSize, func(data []byte, err error) {
		mapped = data
		mapErr = err
	})
	d.ReleaseBuffer(dstBuf)
	waitMicrotasks(20 * time.Millisecond)
	d.PollCallbacks()
	if mapErr != nil || len(mapped) != 12 || !bytes.Equal(mapped[:8], bgraIn) || !bytes.Equal(mapped[8:], []byte{0, 0, 0, 0}) {
		t.Fatalf("BGRA8 WholeSize roundtrip = (%v, %v), want %v + 4 zero bytes", mapped, mapErr, bgraIn)
	}
	if d.Fault() != nil {
		t.Fatalf("unexpected fault: %v", d.Fault())
	}

	// OP_FLUSH_WRITES does not advance SubmittedSeq.
	seqBefore := d.LastSubmittedSeq()
	d.Submit(0)
	if d.LastSubmittedSeq() != seqBefore {
		t.Fatalf("OP_FLUSH_WRITES advanced seq %d -> %d", seqBefore, d.LastSubmittedSeq())
	}

	// RGBA32Float rejected for FBO attach and CopyTextureToBuffer.
	f32Tex := d.CreateTexture(webgpu.TextureDescriptor{
		Label:  "f32",
		Format: webgpu.TextureFormatRGBA32Float,
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
		Size:   webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1},
	})
	rbBuf := d.CreateBuffer(webgpu.BufferDescriptor{Label: "rb2", Size: 64, Usage: webgpu.BufferUsageMapRead})
	encBad := d.CreateCommandEncoder()
	d.CopyTextureToBuffer(encBad, webgpu.TextureCopy{Texture: f32Tex}, webgpu.BufferCopy{Buffer: rbBuf}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	d.Submit(0)
	if d.Fault() == nil || !strings.Contains(d.Fault().Error(), "rgba32float") {
		t.Fatalf("expected rgba32float readback rejection, got fault=%v", d.Fault())
	}
}

func TestWebGL2ExecutorContextLostAndErrorScopes(t *testing.T) {
	installNodeExecutorHarness(t)
	installMockWebGL2Harness(t)

	// Initially lost context must Fail-Closed immediately.
	js.Global().Call("__ambiMakeMockWebGL2Env", map[string]any{"forceWebGL2": true, "initiallyLost": true})
	if _, err := Open(context.Background()); err == nil {
		t.Fatal("expected Open to Fail-Closed on initially lost WebGL2 context")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
		t.Fatalf("initiallyLost stage = (%v, %v), want StageDevice", st, ok)
	}

	// Runtime lost prevents CompletedSeq advancement, calls preventDefault once, and WaitIdle finishes cleanly.
	env := js.Global().Call("__ambiMakeMockWebGL2Env", map[string]any{"forceWebGL2": true})
	d, err := Open(context.Background())
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer d.Close()

	if err := d.PushErrorScope("validation"); err != nil {
		t.Fatalf("PushErrorScope failed: %v", err)
	}
	env.Call("pushError", env.Get("gl").Get("INVALID_OPERATION").Int())
	if err := d.PopErrorScope(context.Background()); err == nil || !strings.Contains(err.Error(), "0x502") {
		t.Fatalf("PopErrorScope = %v, want 0x502 validation error", err)
	}

	// Empty error scope returns explicit error.
	if err := d.PopErrorScope(context.Background()); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty PopErrorScope = %v, want empty stack error", err)
	}

	// Context lost during runtime marks DeviceLost and blocks CompletedSeq.
	completedBefore := d.CompletedSeq()
	env.Call("emitLost")
	env.Call("emitLost") // idempotent
	waitMicrotasks(15 * time.Millisecond)
	if env.Get("stats").Get("preventedDefault").Int() < 1 {
		t.Fatalf("expected preventDefault called at least once, got %d", env.Get("stats").Get("preventedDefault").Int())
	}
	if !d.DeviceLost() {
		t.Fatal("expected DeviceLost() == true after webglcontextlost")
	}
	if d.CompletedSeq() != completedBefore {
		t.Fatalf("CompletedSeq advanced across context loss: %d -> %d", completedBefore, d.CompletedSeq())
	}
	d.WaitIdle()
	if d.Fault() == nil {
		t.Fatal("expected non-nil Fault after runtime context loss")
	}
	if st, ok := webgpu.StageOf(d.Fault()); !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("Fault stage after context loss = (%v, %v), want StageDeviceLost", st, ok)
	}

	// Regression 1: silent context loss without webglcontextlost event is detected by WaitIdle.
	silentEnv := js.Global().Call("__ambiMakeMockWebGL2Env", map[string]any{"forceWebGL2": true})
	dSilent, err := Open(context.Background())
	if err != nil {
		t.Fatalf("Open(silent) failed: %v", err)
	}
	defer dSilent.Close()
	silentEnv.Call("setLost", true)
	dSilent.WaitIdle()
	if !dSilent.DeviceLost() {
		t.Fatal("expected DeviceLost() == true after silent loss + WaitIdle")
	}
	if st, ok := webgpu.StageOf(dSilent.Fault()); !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("silent loss Fault stage = (%v, %v), want StageDeviceLost", st, ok)
	}

	// Regression 2: mid-batch context loss during Submit does not advance LastSubmittedSeq.
	midEnv := js.Global().Call("__ambiMakeMockWebGL2Env", map[string]any{"forceWebGL2": true})
	dMid, err := Open(context.Background())
	if err != nil {
		t.Fatalf("Open(mid-batch) failed: %v", err)
	}
	defer dMid.Close()
	surf, err := dMid.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 1})
	if err != nil {
		t.Fatalf("CreateSurface(mid-batch) failed: %v", err)
	}
	dMid.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
		Format:    webgpu.TextureFormatRGBA8Unorm,
		AlphaMode: webgpu.AlphaModeOpaque,
		Width:     16,
		Height:    16,
	})
	tex, status := dMid.CurrentTexture(surf)
	if tex == 0 || status != webgpu.SurfaceStatusOptimal {
		t.Fatalf("CurrentTexture(mid-batch) = (%d, %v), want non-zero Optimal", tex, status)
	}
	view := dMid.CreateTextureView(tex)
	seqBefore := dMid.LastSubmittedSeq()
	midEnv.Call("setLoseOnClear", true)
	enc := dMid.CreateCommandEncoder()
	pass := dMid.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           view,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     webgpu.Color{Red: 0, Green: 0, Blue: 0, Alpha: 1},
		},
	})
	dMid.SetScissorRect(pass, 0, 0, 8, 8)
	dMid.EndRenderPass(pass)
	cmd := dMid.Finish(enc)
	dMid.ReleaseCommandEncoder(enc)
	dMid.Submit(cmd)
	dMid.ReleaseCommandBuffer(cmd)
	dMid.ReleaseTextureView(view)
	dMid.ReleaseTexture(tex)
	dMid.ReleaseSurface(surf)
	if dMid.LastSubmittedSeq() != seqBefore {
		t.Fatalf("LastSubmittedSeq advanced across mid-batch loss: %d -> %d", seqBefore, dMid.LastSubmittedSeq())
	}
	if !dMid.DeviceLost() {
		t.Fatal("expected DeviceLost() == true after mid-batch loss")
	}
	if st, ok := webgpu.StageOf(dMid.Fault()); !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("mid-batch loss Fault stage = (%v, %v), want StageDeviceLost", st, ok)
	}

	// Regression 3 (R2): when [INVALID_OPERATION, CONTEXT_LOST_WEBGL] drain together,
	// kind=2 (StageDeviceLost) must be delivered ahead of kind=1 so Fault() locks StageDeviceLost.
	orderEnv := js.Global().Call("__ambiMakeMockWebGL2Env", map[string]any{"forceWebGL2": true})
	dOrder, err := Open(context.Background())
	if err != nil {
		t.Fatalf("Open(order) failed: %v", err)
	}
	defer dOrder.Close()
	orderEnv.Call("pushError", orderEnv.Get("gl").Get("INVALID_OPERATION").Int())
	orderEnv.Call("pushError", orderEnv.Get("gl").Get("CONTEXT_LOST_WEBGL").Int())
	if err := dOrder.PushErrorScope("validation"); err == nil {
		t.Fatal("expected PushErrorScope to fail on CONTEXT_LOST_WEBGL during pre-drain")
	}
	if !dOrder.DeviceLost() {
		t.Fatal("expected DeviceLost() == true when CONTEXT_LOST_WEBGL drained with INVALID_OPERATION")
	}
	if st, ok := webgpu.StageOf(dOrder.Fault()); !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("co-drained loss Fault stage = (%v, %v), want StageDeviceLost", st, ok)
	}
}

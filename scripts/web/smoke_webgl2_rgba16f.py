#!/usr/bin/env python3
"""Cross-browser RGBA16Float linear-light raw-half smoke gate (0 SKIP).

The WebGPU baseline compiles the repository WGSL directly. Each WebGL2 engine
compiles the generated GLSL, renders signed HDR clear, linear GradMask,
two Layer passes, and image color opcodes 3 and 4 into RGBA16F attachments,
and checks exact fp16 readback bit patterns. Every WebGL2 run also blocks
float color-buffer extensions on a separate executor and verifies that the
rejected 16F texture does not poison 8-bit GL.
"""

from __future__ import annotations

import contextlib
import functools
import http.server
import io
import json
import os
import re
import sys
import tempfile
import threading
import traceback
from concurrent.futures import ProcessPoolExecutor
from pathlib import Path

from playwright.sync_api import sync_playwright

sys.dont_write_bytecode = True
os.environ.setdefault("PYTHONDONTWRITEBYTECODE", "1")

REPO_ROOT = Path(__file__).resolve().parents[2]
PIPELINE_GO = REPO_ROOT / "internal" / "gpu" / "pipeline.go"
EXECUTOR_JS = REPO_ROOT / "internal" / "gpu" / "browser" / "js" / "gpu_executor.mjs"
WEBGL2_EXECUTOR_JS = REPO_ROOT / "internal" / "gpu" / "browser" / "js" / "webgl2_executor.mjs"
WEBGL2_SHADERS_JS = REPO_ROOT / "internal" / "gpu" / "browser" / "js" / "webgl2_shaders_gen.mjs"
ENGINES = ("chromium-hw", "chromium-swiftshader", "firefox-nightly", "webkit")


def shader_source() -> str:
    text = PIPELINE_GO.read_text(encoding="utf-8")
    match = re.search(r"const shaderSource = `\n(?P<source>.*?)`\n", text, re.DOTALL)
    if match is None:
        raise RuntimeError("cannot extract shaderSource from internal/gpu/pipeline.go")
    source = match.group("source")
    if "extended_srgb_eotf_ch" not in source or "extended_srgb_oetf_ch" in source:
        raise RuntimeError("linear-light WGSL helper contract is missing or contains a dead OETF")
    return source


INDEX_HTML = r"""<!doctype html>
<html><head><meta charset="utf-8"><link rel="icon" href="data:,">
<title>ADR-137 RGBA16Float linear-light smoke</title></head>
<body><canvas id="c" width="1" height="1"></canvas><script type="module">
import { createGPUExecutor } from "/gpu_executor.mjs";
import { PROGRAMS } from "/webgl2_shaders_gen.mjs";

const expected = {
  srgb: [0x2ee0, 0x2689, 0x3432, 0x3804],
  p3: [0x3ce6, 0xa962, 0xa507, 0x3c00],
};
const out = { ok: false, backend: "", half: {}, negative: null };
globalThis.__rgba16fResult = out;
globalThis.__rgba16fDone = false;

function assert(ok, message) { if (!ok) throw new Error(message); }

function f32ToF16(value) {
  const f32 = new Float32Array(1);
  const u32 = new Uint32Array(f32.buffer);
  f32[0] = value;
  const bits = u32[0];
  const sign = (bits >>> 16) & 0x8000;
  let exponent = ((bits >>> 23) & 0xff) - 127 + 15;
  let mantissa = bits & 0x7fffff;
  if (exponent <= 0) {
    if (exponent < -10) return sign;
    mantissa = (mantissa | 0x800000) >>> (1 - exponent);
    return sign + ((mantissa + 0x1000) >> 13);
  }
  if (exponent >= 31) return sign | 0x7c00 | (mantissa ? 1 : 0);
  let half = mantissa >> 13;
  const remainder = mantissa & 0x1fff;
  if (remainder > 0x1000 || (remainder === 0x1000 && (half & 1) !== 0)) half += 1;
  if (half === 0x400) { half = 0; exponent += 1; }
  if (exponent >= 31) return sign | 0x7c00;
  return sign | (exponent << 10) | half;
}

function checkHalf(actual, want, label, tolerance = 0) {
  assert(actual.length === 4, `${label}: expected four channels`);
  for (let channel = 0; channel < 4; channel += 1) {
    assert(Math.abs(actual[channel] - want[channel]) <= tolerance,
      `${label}: channel ${channel} half=0x${actual[channel].toString(16).padStart(4, "0")} want 0x${want[channel].toString(16).padStart(4, "0")} +/- ${tolerance}`);
  }
}

function compileShader(gl, type, source) {
  const shader = gl.createShader(type);
  gl.shaderSource(shader, source);
  gl.compileShader(shader);
  if (!gl.getShaderParameter(shader, gl.COMPILE_STATUS)) {
    const log = gl.getShaderInfoLog(shader);
    gl.deleteShader(shader);
    throw new Error(`GLSL compile failed: ${log}`);
  }
  return shader;
}

function makeGLProgram(gl, meta) {
  const vs = compileShader(gl, gl.VERTEX_SHADER, meta.vertexGLSL);
  const fs = compileShader(gl, gl.FRAGMENT_SHADER, meta.fragmentGLSL);
  const program = gl.createProgram();
  gl.attachShader(program, vs);
  gl.attachShader(program, fs);
  gl.linkProgram(program);
  gl.deleteShader(vs);
  gl.deleteShader(fs);
  if (!gl.getProgramParameter(program, gl.LINK_STATUS)) {
    const log = gl.getProgramInfoLog(program);
    gl.deleteProgram(program);
    throw new Error(`GLSL link failed: ${log}`);
  }
  return program;
}

function makeImageInstance(opcode) {
  const data = new Float32Array(36);
  data.set([0, 0, 1, 1], 0);
  data.set([1, -1, opcode << 6, 0], 20);
  data.set([0, 0, 1, 1], 24);
  data.set([0, 0, 1, 1], 28);
  return data;
}

function makeGLTexture(gl, internalFormat, format, type, pixel) {
  const texture = gl.createTexture();
  gl.bindTexture(gl.TEXTURE_2D, texture);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.NEAREST);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.NEAREST);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
  gl.texImage2D(gl.TEXTURE_2D, 0, internalFormat, 1, 1, 0, format, type, pixel);
  return texture;
}

function makeGLTarget(gl) {
  const texture = makeGLTexture(gl, gl.RGBA16F, gl.RGBA, gl.HALF_FLOAT, null);
  const framebuffer = gl.createFramebuffer();
  gl.bindFramebuffer(gl.FRAMEBUFFER, framebuffer);
  gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, texture, 0);
  assert(gl.checkFramebufferStatus(gl.FRAMEBUFFER) === gl.FRAMEBUFFER_COMPLETE, "RGBA16F framebuffer incomplete");
  return { texture, framebuffer };
}

function runWebGL2LinearFixtures(gl) {
  const target = makeGLTarget(gl);
  const pixels = new Float32Array(4);
  const read = (label, want, tolerance = 0) => {
    gl.readPixels(0, 0, 1, 1, gl.RGBA, gl.FLOAT, pixels);
    const actual = Array.from(pixels, f32ToF16);
    checkHalf(actual, want, label, tolerance);
    return actual;
  };
  gl.bindFramebuffer(gl.FRAMEBUFFER, target.framebuffer);
  gl.viewport(0, 0, 1, 1);
  gl.disable(gl.BLEND);
  gl.clearColor(-0.214041140482, 4.95384575, 0.05087609, 1);
  gl.clear(gl.COLOR_BUFFER_BIT);
  read("WebGL2 signed HDR clear", [0xb2d9, 0x44f4, 0x2a83, 0x3c00]);

  const viewport = gl.createBuffer();
  gl.bindBuffer(gl.UNIFORM_BUFFER, viewport);
  gl.bufferData(gl.UNIFORM_BUFFER, new Float32Array([1, 1, 0, 0]), gl.STATIC_DRAW);
  const clipMask = makeGLTexture(gl, gl.RGBA32F, gl.RGBA, gl.FLOAT, new Float32Array([0, 0, 0, 0]));
  const instances = gl.createBuffer();
  const vao = gl.createVertexArray();
  gl.bindVertexArray(vao);

  function prepare(meta) {
    const program = makeGLProgram(gl, meta);
    gl.useProgram(program);
    gl.uniform2f(gl.getUniformLocation(program, meta.fbFlipUniform), 1, 0);
    const blockIndex = gl.getUniformBlockIndex(program, "Viewport_block_0Vertex");
    gl.uniformBlockBinding(program, blockIndex, 0);
    gl.bindBufferBase(gl.UNIFORM_BUFFER, 0, viewport);
    gl.activeTexture(gl.TEXTURE0);
    gl.bindTexture(gl.TEXTURE_2D, clipMask);
    gl.uniform1i(gl.getUniformLocation(program, "_group_0_binding_1_fs"), 0);
    gl.uniform1i(gl.getUniformLocation(program, "_group_1_binding_0_fs"), 1);
    gl.bindBuffer(gl.ARRAY_BUFFER, instances);
    for (const attr of meta.vertexAttribs) {
      gl.enableVertexAttribArray(attr.location);
      gl.vertexAttribPointer(attr.location, 4, gl.FLOAT, false, attr.stride, attr.offset);
      gl.vertexAttribDivisor(attr.location, attr.divisor);
    }
    return program;
  }

  const coverage = makeGLTexture(gl, gl.R8, gl.RED, gl.UNSIGNED_BYTE, new Uint8Array([255]));
  gl.activeTexture(gl.TEXTURE1);
  gl.bindTexture(gl.TEXTURE_2D, coverage);
  const gradProgram = prepare(PROGRAMS["vs_grad_mask:fs_grad_mask"]);
  const grad = new Float32Array(20);
  grad.set([0, 0, 1, 1], 0);
  grad.set([0, 0, -1, 0], 4);
  grad.set([0, 1, 0, 1], 8);
  grad.set([0, 0, 0, 1], 12);
  grad.set([1, 1, 1, 1], 16);
  gl.bufferData(gl.ARRAY_BUFFER, grad, gl.STREAM_DRAW);
  gl.clearColor(0, 0, 0, 0);
  gl.clear(gl.COLOR_BUFFER_BIT);
  gl.drawArrays(gl.TRIANGLES, 0, 6);
  read("WebGL2 linear GradMask midpoint", [0x3800, 0x3800, 0x3800, 0x3c00], 1);
  grad.set([0, 0, 0, 1], 8);
  grad.set([1.26857762, 0, 0, 0.5], 12);
  grad.set([1.26857762, 0, 0, 0.5], 16);
  gl.bufferData(gl.ARRAY_BUFFER, grad, gl.STREAM_DRAW);
  gl.clear(gl.COLOR_BUFFER_BIT);
  gl.drawArrays(gl.TRIANGLES, 0, 6);
  read("WebGL2 HDR premultiplied GradMask", [0x3d13, 0, 0, 0x3800], 1);
  gl.deleteProgram(gradProgram);
  gl.deleteTexture(coverage);

  const pageA = makeGLTarget(gl);
  const pageB = makeGLTarget(gl);
  gl.bindFramebuffer(gl.FRAMEBUFFER, pageA.framebuffer);
  gl.clearColor(0.214041140482, 0.214041140482, 0.214041140482, 1);
  gl.clear(gl.COLOR_BUFFER_BIT);
  const layerProgram = prepare(PROGRAMS["vs_layer:fs_layer"]);
  const sampler = gl.createSampler();
  gl.samplerParameteri(sampler, gl.TEXTURE_MIN_FILTER, gl.NEAREST);
  gl.samplerParameteri(sampler, gl.TEXTURE_MAG_FILTER, gl.NEAREST);
  gl.bindSampler(1, sampler);
  const layer = new Float32Array(20);
  layer.set([0, 0, 1, 1], 0);
  layer.set([0, 0, 0, 0], 4);
  layer.set([1, 0, 0, 1], 8);
  layer.set([0, 0, 1, -1], 12);
  gl.bufferData(gl.ARRAY_BUFFER, layer, gl.STREAM_DRAW);
  for (const [source, destination] of [[pageA, pageB], [pageB, target]]) {
    gl.activeTexture(gl.TEXTURE1);
    gl.bindTexture(gl.TEXTURE_2D, source.texture);
    gl.bindFramebuffer(gl.FRAMEBUFFER, destination.framebuffer);
    gl.clearColor(0, 0, 0, 0);
    gl.clear(gl.COLOR_BUFFER_BIT);
    gl.drawArrays(gl.TRIANGLES, 0, 6);
  }
  read("WebGL2 nested Layer passthrough", [0x32d9, 0x32d9, 0x32d9, 0x3c00]);
  assert(gl.getError() === gl.NO_ERROR, "WebGL2 linear fixture failed");
  gl.bindSampler(1, null);
  gl.deleteSampler(sampler);
  gl.deleteProgram(layerProgram);
  for (const page of [pageA, pageB, target]) {
    gl.deleteTexture(page.texture);
    gl.deleteFramebuffer(page.framebuffer);
  }
  gl.deleteTexture(clipMask);
  gl.deleteBuffer(instances);
  gl.deleteBuffer(viewport);
  gl.deleteVertexArray(vao);
}

async function runWebGL2() {
  const canvas = document.getElementById("c");
  const gl = canvas.getContext("webgl2", { alpha: false, antialias: false, preserveDrawingBuffer: true });
  assert(gl, "WebGL2 unavailable");
  assert(gl.getExtension("EXT_color_buffer_float") || gl.getExtension("EXT_color_buffer_half_float"),
    "RGBA16F color attachment extension unavailable");
  const meta = PROGRAMS["vs_image:fs_image"];
  assert(meta.fragmentGLSL.includes("extended_srgb_eotf_ch"), "generated GLSL lacks signed extended EOTF");
  const program = makeGLProgram(gl, meta);
  const target = makeGLTexture(gl, gl.RGBA16F, gl.RGBA, gl.HALF_FLOAT, null);
  const fbo = gl.createFramebuffer();
  gl.bindFramebuffer(gl.FRAMEBUFFER, fbo);
  gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, target, 0);
  assert(gl.checkFramebufferStatus(gl.FRAMEBUFFER) === gl.FRAMEBUFFER_COMPLETE, "RGBA16F framebuffer incomplete");
  gl.disable(gl.BLEND);
  gl.disable(gl.CULL_FACE);
  gl.viewport(0, 0, 1, 1);
  gl.useProgram(program);
  gl.uniform2f(gl.getUniformLocation(program, meta.fbFlipUniform), 1, 0);

  const viewport = gl.createBuffer();
  gl.bindBuffer(gl.UNIFORM_BUFFER, viewport);
  gl.bufferData(gl.UNIFORM_BUFFER, new Float32Array([1, 1, 0, 0]), gl.STATIC_DRAW);
  const blockIndex = gl.getUniformBlockIndex(program, "Viewport_block_0Vertex");
  gl.uniformBlockBinding(program, blockIndex, 0);
  gl.bindBufferBase(gl.UNIFORM_BUFFER, 0, viewport);

  const mask = makeGLTexture(gl, gl.RGBA32F, gl.RGBA, gl.FLOAT, new Float32Array([0, 0, 0, 0]));
  gl.activeTexture(gl.TEXTURE0);
  gl.bindTexture(gl.TEXTURE_2D, mask);
  gl.uniform1i(gl.getUniformLocation(program, "_group_0_binding_1_fs"), 0);
  gl.uniform1i(gl.getUniformLocation(program, "_group_1_binding_0_fs"), 1);
  const vao = gl.createVertexArray();
  gl.bindVertexArray(vao);
  const instances = gl.createBuffer();
  gl.bindBuffer(gl.ARRAY_BUFFER, instances);
  for (const attr of meta.vertexAttribs) {
    gl.enableVertexAttribArray(attr.location);
    gl.vertexAttribPointer(attr.location, 4, gl.FLOAT, false, attr.stride, attr.offset);
    gl.vertexAttribDivisor(attr.location, attr.divisor);
  }
  const pixels = new Float32Array(4);

  function draw(opcode, rgba) {
    const source = makeGLTexture(gl, gl.RGBA8, gl.RGBA, gl.UNSIGNED_BYTE, new Uint8Array(rgba));
    gl.activeTexture(gl.TEXTURE1);
    gl.bindTexture(gl.TEXTURE_2D, source);
    gl.bindBuffer(gl.ARRAY_BUFFER, instances);
    gl.bufferData(gl.ARRAY_BUFFER, makeImageInstance(opcode), gl.STREAM_DRAW);
    gl.clearColor(0, 0, 0, 0);
    gl.clear(gl.COLOR_BUFFER_BIT);
    gl.drawArrays(gl.TRIANGLES, 0, 6);
    gl.readPixels(0, 0, 1, 1, gl.RGBA, gl.FLOAT, pixels);
    assert(gl.getError() === gl.NO_ERROR, "WebGL2 linear-light draw/readback failed");
    gl.deleteTexture(source);
    return Array.from(pixels, f32ToF16);
  }

  out.half.srgb = draw(3, [64, 32, 96, 128]);
  out.half.p3 = draw(4, [255, 0, 0, 255]);
  checkHalf(out.half.srgb, expected.srgb, "WebGL2 opcode 3", 1);
  checkHalf(out.half.p3, expected.p3, "WebGL2 opcode 4", 1);
  runWebGL2LinearFixtures(gl);
  gl.deleteBuffer(instances);
  gl.deleteBuffer(viewport);
  gl.deleteVertexArray(vao);
  gl.deleteTexture(mask);
  gl.deleteTexture(target);
  gl.deleteFramebuffer(fbo);
  gl.deleteProgram(program);
}

function commandWriter(mem) {
  let pos = 0;
  const dv = () => new DataView(mem.buffer);
  const enc = new TextEncoder();
  return {
    reset() { pos = 0; },
    get len() { return pos; },
    u8(v) { dv().setUint8(pos, v); pos += 1; },
    u32(v) { dv().setUint32(pos, v, true); pos += 4; },
    u64(v) { dv().setUint32(pos, v >>> 0, true); dv().setUint32(pos + 4, Math.floor(v / 4294967296), true); pos += 8; },
    str(s) { const bytes = enc.encode(s); this.u32(bytes.length); new Uint8Array(mem.buffer, pos, bytes.length).set(bytes); pos += bytes.length; },
  };
}

async function runNoExtensionNegative() {
  const original = WebGL2RenderingContext.prototype.getExtension;
  WebGL2RenderingContext.prototype.getExtension = function(name) {
    if (name === "EXT_color_buffer_float" || name === "EXT_color_buffer_half_float") return null;
    return original.call(this, name);
  };
  let exec;
  try {
    const canvas = document.createElement("canvas");
    const mem = { buffer: new ArrayBuffer(4096) };
    exec = createGPUExecutor({
      canvases: new Map([[2, canvas]]), getWasmMemory: () => mem, forceWebGL2: true,
    });
    const opened = new Promise((resolve, reject) => {
      exec.open(1, {
        onSubmitDone() {}, onMapDone() {}, onDeviceEvent(kind, msg) { reject(new Error(`${kind}: ${msg}`)); },
        onAsyncResult(id, ok, payload) { if (id === 1) ok ? resolve() : reject(new Error(JSON.stringify(payload))); },
      });
    });
    await opened;
    const cmd = commandWriter(mem);
    cmd.u8(2); cmd.u64(1); cmd.u32(5); cmd.u64(0x11); cmd.u32(1); cmd.u32(1); cmd.u32(1); cmd.str("rejected-half");
    const rejection = exec.flush(0, cmd.len, 0, 0);
    assert(rejection.includes("requires EXT_color_buffer_float"), `16F rejection missing: ${rejection}`);
    cmd.reset();
    cmd.u8(2); cmd.u64(2); cmd.u32(2); cmd.u64(0x11); cmd.u32(1); cmd.u32(1); cmd.u32(1); cmd.str("healthy-rgba8");
    assert(exec.flush(0, cmd.len, 0, 0) === "", "8-bit texture creation failed after 16F rejection");
    const gl = canvas.getContext("webgl2");
    const tex = makeGLTexture(gl, gl.RGBA8, gl.RGBA, gl.UNSIGNED_BYTE, new Uint8Array([1, 2, 3, 255]));
    const fbo = gl.createFramebuffer();
    gl.bindFramebuffer(gl.FRAMEBUFFER, fbo);
    gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, tex, 0);
    assert(gl.checkFramebufferStatus(gl.FRAMEBUFFER) === gl.FRAMEBUFFER_COMPLETE, "8-bit FBO poisoned");
    const vs = compileShader(gl, gl.VERTEX_SHADER, `#version 300 es
      const vec2 p[3] = vec2[3](vec2(-1.0, -1.0), vec2(3.0, -1.0), vec2(-1.0, 3.0));
      void main() { gl_Position = vec4(p[gl_VertexID], 0.0, 1.0); }`);
    const fs = compileShader(gl, gl.FRAGMENT_SHADER, `#version 300 es
      precision highp float;
      out vec4 outColor;
      void main() { outColor = vec4(1.0 / 255.0, 2.0 / 255.0, 3.0 / 255.0, 1.0); }`);
    const program = gl.createProgram();
    gl.attachShader(program, vs);
    gl.attachShader(program, fs);
    gl.linkProgram(program);
    gl.deleteShader(vs);
    gl.deleteShader(fs);
    assert(gl.getProgramParameter(program, gl.LINK_STATUS), `8-bit program link failed: ${gl.getProgramInfoLog(program)}`);
    gl.useProgram(program);
    gl.viewport(0, 0, 1, 1);
    gl.drawArrays(gl.TRIANGLES, 0, 3);
    const pixel = new Uint8Array(4);
    gl.readPixels(0, 0, 1, 1, gl.RGBA, gl.UNSIGNED_BYTE, pixel);
    assert(Array.from(pixel).join(",") === "1,2,3,255", `8-bit readback poisoned: ${pixel}`);
    gl.deleteProgram(program);
    gl.deleteFramebuffer(fbo);
    gl.deleteTexture(tex);
    out.negative = "PASS";
  } finally {
    WebGL2RenderingContext.prototype.getExtension = original;
    if (exec) exec.dispose();
  }
}

async function runWebGPU() {
  assert(navigator.gpu, "WebGPU unavailable");
  const adapter = await navigator.gpu.requestAdapter();
  assert(adapter, "WebGPU adapter unavailable");
  const device = await adapter.requestDevice();
  const response = await fetch("/shader.wgsl");
  const module = device.createShaderModule({ code: await response.text() });
  const group0 = device.createBindGroupLayout({ entries: [
    { binding: 0, visibility: GPUShaderStage.VERTEX, buffer: { type: "uniform" } },
    { binding: 1, visibility: GPUShaderStage.FRAGMENT, texture: { sampleType: "unfilterable-float" } },
  ] });
  const group1 = device.createBindGroupLayout({ entries: [
    { binding: 0, visibility: GPUShaderStage.FRAGMENT, texture: { sampleType: "float" } },
    { binding: 1, visibility: GPUShaderStage.FRAGMENT, sampler: { type: "filtering" } },
  ] });
  const attributes = Array.from({ length: 9 }, (_, i) => ({ shaderLocation: i, offset: i * 16, format: "float32x4" }));
  const pipeline = device.createRenderPipeline({
    layout: device.createPipelineLayout({ bindGroupLayouts: [group0, group1] }),
    vertex: { module, entryPoint: "vs_image", buffers: [{ arrayStride: 144, stepMode: "instance", attributes }] },
    fragment: { module, entryPoint: "fs_image", targets: [{ format: "rgba16float" }] },
    primitive: { topology: "triangle-list" },
  });
  const target = device.createTexture({ size: [1, 1], format: "rgba16float", usage: GPUTextureUsage.RENDER_ATTACHMENT | GPUTextureUsage.COPY_SRC });
  const viewport = device.createBuffer({ size: 16, usage: GPUBufferUsage.UNIFORM | GPUBufferUsage.COPY_DST });
  device.queue.writeBuffer(viewport, 0, new Float32Array([1, 1, 0, 0]));
  const mask = device.createTexture({ size: [1, 1], format: "rgba32float", usage: GPUTextureUsage.TEXTURE_BINDING | GPUTextureUsage.COPY_DST });
  device.queue.writeTexture({ texture: mask }, new Float32Array([0, 0, 0, 0]), { bytesPerRow: 256 }, [1, 1]);
  const sampler = device.createSampler({ magFilter: "nearest", minFilter: "nearest" });
  const instances = device.createBuffer({ size: 144, usage: GPUBufferUsage.VERTEX | GPUBufferUsage.COPY_DST });
  const bind0 = device.createBindGroup({ layout: group0, entries: [
    { binding: 0, resource: { buffer: viewport } }, { binding: 1, resource: mask.createView() },
  ] });
  const readback = device.createBuffer({ size: 256, usage: GPUBufferUsage.MAP_READ | GPUBufferUsage.COPY_DST });

  async function draw(opcode, rgba) {
    const source = device.createTexture({ size: [1, 1], format: "rgba8unorm", usage: GPUTextureUsage.TEXTURE_BINDING | GPUTextureUsage.COPY_DST });
    device.queue.writeTexture({ texture: source }, new Uint8Array(rgba), { bytesPerRow: 256 }, [1, 1]);
    device.queue.writeBuffer(instances, 0, makeImageInstance(opcode));
    const bind1 = device.createBindGroup({ layout: group1, entries: [
      { binding: 0, resource: source.createView() }, { binding: 1, resource: sampler },
    ] });
    const encoder = device.createCommandEncoder();
    const pass = encoder.beginRenderPass({ colorAttachments: [{ view: target.createView(), loadOp: "clear", storeOp: "store", clearValue: { r: 0, g: 0, b: 0, a: 0 } }] });
    pass.setPipeline(pipeline); pass.setBindGroup(0, bind0); pass.setBindGroup(1, bind1);
    pass.setVertexBuffer(0, instances); pass.draw(6, 1); pass.end();
    encoder.copyTextureToBuffer({ texture: target }, { buffer: readback, bytesPerRow: 256 }, [1, 1]);
    device.queue.submit([encoder.finish()]);
    await readback.mapAsync(GPUMapMode.READ);
    const words = new Uint16Array(readback.getMappedRange().slice(0, 8));
    readback.unmap();
    source.destroy();
    return Array.from(words);
  }

  out.half.srgb = await draw(3, [64, 32, 96, 128]);
  out.half.p3 = await draw(4, [255, 0, 0, 255]);
  checkHalf(out.half.srgb, expected.srgb, "WebGPU opcode 3", 1);
  checkHalf(out.half.p3, expected.p3, "WebGPU opcode 4", 1);

  async function readTarget(texture) {
    const encoder = device.createCommandEncoder();
    encoder.copyTextureToBuffer({ texture }, { buffer: readback, bytesPerRow: 256 }, [1, 1]);
    device.queue.submit([encoder.finish()]);
    await readback.mapAsync(GPUMapMode.READ);
    const words = new Uint16Array(readback.getMappedRange().slice(0, 8));
    readback.unmap();
    return Array.from(words);
  }

  {
    const encoder = device.createCommandEncoder();
    const pass = encoder.beginRenderPass({ colorAttachments: [{
      view: target.createView(), loadOp: "clear", storeOp: "store",
      clearValue: { r: -0.214041140482, g: 4.95384575, b: 0.05087609, a: 1 },
    }] });
    pass.end();
    device.queue.submit([encoder.finish()]);
  }
  checkHalf(await readTarget(target), [0xb2d9, 0x44f4, 0x2a83, 0x3c00], "WebGPU signed HDR clear");

  const fixturePipeline = (vertex, fragment, stride, layout1) => device.createRenderPipeline({
    layout: device.createPipelineLayout({ bindGroupLayouts: [group0, layout1] }),
    vertex: { module, entryPoint: vertex, buffers: [{
      arrayStride: stride, stepMode: "instance",
      attributes: Array.from({ length: stride / 16 }, (_, i) => ({ shaderLocation: i, offset: i * 16, format: "float32x4" })),
    }] },
    fragment: { module, entryPoint: fragment, targets: [{ format: "rgba16float" }] },
    primitive: { topology: "triangle-list" },
  });
  async function drawFixture(pipeline, bind1, data, destination) {
    device.queue.writeBuffer(instances, 0, data);
    const encoder = device.createCommandEncoder();
    const pass = encoder.beginRenderPass({ colorAttachments: [{
      view: destination.createView(), loadOp: "clear", storeOp: "store", clearValue: { r: 0, g: 0, b: 0, a: 0 },
    }] });
    pass.setPipeline(pipeline);
    pass.setBindGroup(0, bind0);
    pass.setBindGroup(1, bind1);
    pass.setVertexBuffer(0, instances);
    pass.draw(6, 1);
    pass.end();
    encoder.copyTextureToBuffer({ texture: destination }, { buffer: readback, bytesPerRow: 256 }, [1, 1]);
    device.queue.submit([encoder.finish()]);
    await readback.mapAsync(GPUMapMode.READ);
    const words = new Uint16Array(readback.getMappedRange().slice(0, 8));
    readback.unmap();
    return Array.from(words);
  }

  const group1Tex = device.createBindGroupLayout({ entries: [
    { binding: 0, visibility: GPUShaderStage.FRAGMENT, texture: { sampleType: "unfilterable-float" } },
  ] });
  const coverage = device.createTexture({ size: [1, 1], format: "r8unorm", usage: GPUTextureUsage.TEXTURE_BINDING | GPUTextureUsage.COPY_DST });
  device.queue.writeTexture({ texture: coverage }, new Uint8Array([255]), { bytesPerRow: 256 }, [1, 1]);
  const coverageGroup = device.createBindGroup({ layout: group1Tex, entries: [{ binding: 0, resource: coverage.createView() }] });
  const gradPipeline = fixturePipeline("vs_grad_mask", "fs_grad_mask", 80, group1Tex);
  const grad = new Float32Array(20);
  grad.set([0, 0, 1, 1], 0);
  grad.set([0, 0, -1, 0], 4);
  grad.set([0, 1, 0, 1], 8);
  grad.set([0, 0, 0, 1], 12);
  grad.set([1, 1, 1, 1], 16);
  checkHalf(await drawFixture(gradPipeline, coverageGroup, grad, target), [0x3800, 0x3800, 0x3800, 0x3c00], "WebGPU linear GradMask midpoint", 1);
  grad.set([0, 0, 0, 1], 8);
  grad.set([1.26857762, 0, 0, 0.5], 12);
  grad.set([1.26857762, 0, 0, 0.5], 16);
  checkHalf(await drawFixture(gradPipeline, coverageGroup, grad, target), [0x3d13, 0, 0, 0x3800], "WebGPU HDR premultiplied GradMask", 1);
  coverage.destroy();

  const pageA = device.createTexture({ size: [1, 1], format: "rgba16float", usage: GPUTextureUsage.RENDER_ATTACHMENT | GPUTextureUsage.TEXTURE_BINDING | GPUTextureUsage.COPY_SRC });
  const pageB = device.createTexture({ size: [1, 1], format: "rgba16float", usage: GPUTextureUsage.RENDER_ATTACHMENT | GPUTextureUsage.TEXTURE_BINDING | GPUTextureUsage.COPY_SRC });
  {
    const encoder = device.createCommandEncoder();
    const pass = encoder.beginRenderPass({ colorAttachments: [{
      view: pageA.createView(), loadOp: "clear", storeOp: "store",
      clearValue: { r: 0.214041140482, g: 0.214041140482, b: 0.214041140482, a: 1 },
    }] });
    pass.end();
    device.queue.submit([encoder.finish()]);
  }
  const layerPipeline = fixturePipeline("vs_layer", "fs_layer", 80, group1);
  const layer = new Float32Array(20);
  layer.set([0, 0, 1, 1], 0);
  layer.set([0, 0, 0, 0], 4);
  layer.set([1, 0, 0, 1], 8);
  layer.set([0, 0, 1, -1], 12);
  const layerGroupA = device.createBindGroup({ layout: group1, entries: [
    { binding: 0, resource: pageA.createView() }, { binding: 1, resource: sampler },
  ] });
  await drawFixture(layerPipeline, layerGroupA, layer, pageB);
  const layerGroupB = device.createBindGroup({ layout: group1, entries: [
    { binding: 0, resource: pageB.createView() }, { binding: 1, resource: sampler },
  ] });
  checkHalf(await drawFixture(layerPipeline, layerGroupB, layer, target), [0x32d9, 0x32d9, 0x32d9, 0x3c00], "WebGPU nested Layer passthrough");
  pageA.destroy();
  pageB.destroy();
  readback.destroy(); instances.destroy(); viewport.destroy(); mask.destroy(); target.destroy(); device.destroy();
}

try {
  const backend = new URLSearchParams(location.search).get("backend") || "webgpu";
  out.backend = backend;
  if (backend === "webgpu") await runWebGPU();
  else { await runWebGL2(); await runNoExtensionNegative(); }
  out.ok = true;
} catch (error) {
  out.error = error && error.stack ? error.stack : String(error);
} finally {
  globalThis.__rgba16fDone = true;
}
</script></body></html>
"""


class Handler(http.server.BaseHTTPRequestHandler):
    def __init__(self, *args, routes=None, **kwargs):
        self.routes = routes or {}
        super().__init__(*args, **kwargs)

    def do_GET(self):
        entry = self.routes.get(self.path.split("?", 1)[0])
        if entry is None:
            self.send_response(404)
            self.end_headers()
            return
        content_type, data = entry
        self.send_response(200)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(data)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, format, *args):  # noqa: A002
        return


def launch_browser(playwright, engine: str, tmp: Path):
    if engine == "webgpu":
        angle = "metal" if sys.platform == "darwin" else ("d3d11" if sys.platform == "win32" else "vulkan")
        return playwright.chromium.launch(headless=True, args=["--enable-unsafe-webgpu", f"--use-angle={angle}"])
    if engine == "chromium-hw":
        angle = "metal" if sys.platform == "darwin" else ("d3d11" if sys.platform == "win32" else "vulkan")
        return playwright.chromium.launch(headless=True, channel="chromium", args=["--use-gl=angle", f"--use-angle={angle}"])
    if engine == "chromium-swiftshader":
        return playwright.chromium.launch(headless=True, channel="chromium", args=["--use-gl=angle", "--use-angle=swiftshader", "--enable-unsafe-swiftshader"])
    if engine == "firefox-nightly":
        ff_app = tmp / "firefox-app-data"
        ff_local = tmp / "firefox-local-data"
        ff_app.mkdir(parents=True, exist_ok=True)
        ff_local.mkdir(parents=True, exist_ok=True)
        env = os.environ.copy()
        env["MOZ_HEADLESS"] = "1"
        env["MOZ_APP_DATA"] = str(ff_app)
        env["MOZ_LOCAL_APP_DATA"] = str(ff_local)
        return playwright.firefox.launch(headless=True, env=env)
    if engine == "webkit":
        return playwright.webkit.launch(headless=True)
    raise ValueError(f"unsupported engine: {engine}")


def run_engine(task: tuple[str, str, str]) -> dict:
    engine, url, tmp_string = task
    tmp = Path(tmp_string)
    tmp.mkdir(parents=True, exist_ok=True)
    output = io.StringIO()
    try:
        with contextlib.redirect_stdout(output), sync_playwright() as playwright:
            browser = launch_browser(playwright, engine, tmp)
            try:
                page = browser.new_page()
                errors: list[str] = []
                page.on("pageerror", lambda error: errors.append(str(error)))
                query = "" if engine == "webgpu" else "?backend=webgl2"
                page.goto(url + query, wait_until="load", timeout=30000)
                page.wait_for_function("() => globalThis.__rgba16fDone === true", timeout=30000)
                result = page.evaluate("() => globalThis.__rgba16fResult")
                if errors:
                    raise AssertionError(f"browser errors: {errors}")
                if not result.get("ok"):
                    raise AssertionError(result.get("error", "unknown browser failure"))
                if engine != "webgpu" and result.get("negative") != "PASS":
                    raise AssertionError(f"no-extension negative did not pass: {result}")
                print(f"[{engine}] PASS {json.dumps(result, sort_keys=True)}", flush=True)
                return {"engine": engine, "result": result, "stdout": output.getvalue(), "error": ""}
            finally:
                browser.close()
    except BaseException:
        return {"engine": engine, "result": None, "stdout": output.getvalue(), "error": traceback.format_exc()}


def main() -> int:
    routes = {
        "/": ("text/html; charset=utf-8", INDEX_HTML.encode()),
        "/shader.wgsl": ("text/plain; charset=utf-8", shader_source().encode()),
        "/gpu_executor.mjs": ("text/javascript; charset=utf-8", EXECUTOR_JS.read_bytes()),
        "/webgl2_executor.mjs": ("text/javascript; charset=utf-8", WEBGL2_EXECUTOR_JS.read_bytes()),
        "/webgl2_shaders_gen.mjs": ("text/javascript; charset=utf-8", WEBGL2_SHADERS_JS.read_bytes()),
    }
    handler = functools.partial(Handler, routes=routes)
    with tempfile.TemporaryDirectory(prefix="ambi-rgba16f-linear-smoke-") as tmp_string:
        tmp = Path(tmp_string)
        with http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler) as httpd:
            thread = threading.Thread(target=httpd.serve_forever, daemon=True)
            thread.start()
            url = f"http://127.0.0.1:{httpd.server_address[1]}/"
            tasks = [("webgpu", url, str(tmp / "webgpu"))]
            tasks.extend((engine, url, str(tmp / engine)) for engine in ENGINES)
            try:
                with ProcessPoolExecutor(max_workers=min(5, os.cpu_count() or 2)) as pool:
                    results = list(pool.map(run_engine, tasks))
            finally:
                httpd.shutdown()
                thread.join(timeout=5)
    failed = False
    for result in results:
        if result["stdout"]:
            sys.stdout.write(result["stdout"])
        if result["error"]:
            sys.stderr.write(f"[{result['engine']}] FAILED:\n{result['error']}\n")
            failed = True
    if failed:
        return 1
    if {result["engine"] for result in results} != {"webgpu", *ENGINES}:
        raise AssertionError("engine coverage mismatch")
    print(json.dumps({"status": "PASS", "skipped": 0, "engines": [result["engine"] for result in results]}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

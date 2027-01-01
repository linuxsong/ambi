#!/usr/bin/env python3
"""Real Dedicated Worker OffscreenCanvas 2D glyph smoke across browsers.

The layout scenario runs Go FontSystem.Layout and Blocks as js/wasm in the
Worker with its real glyph provider, with and without the bundled Go fonts.
Its driver is compiled from this file with go build -overlay, as no package of
the repository may import both internal/text and internal/platform/web.
"""

from __future__ import annotations

import argparse
import http.server
import json
import os
import subprocess
import sys
import tempfile
import threading
import traceback
from pathlib import Path

from playwright.sync_api import sync_playwright

sys.dont_write_bytecode = True
os.environ.setdefault("PYTHONDONTWRITEBYTECODE", "1")

REPO_ROOT = Path(__file__).resolve().parents[2]
WORKER_SOURCE = REPO_ROOT / "internal" / "platform" / "web" / "js" / "worker.mjs"

INDEX_HTML = """<!doctype html>
<html><head><meta charset="utf-8"><link rel="icon" href="data:,">
<title>ADR-084 Stage 3A-2a Web Glyph Smoke</title></head>
<body><script type="module" src="/smoke.mjs"></script></body></html>
"""

GLYPH_WORKER_MJS = """import { createWorkerRuntime } from "/worker.mjs";

const fontAssignments = [];
const capturedContexts = new WeakSet();
const nativeGetContext = OffscreenCanvas.prototype.getContext;
OffscreenCanvas.prototype.getContext = function(type, ...args) {
  const context = nativeGetContext.call(this, type, ...args);
  if (type !== "2d" || !context || capturedContexts.has(context)) return context;
  let owner = context;
  let descriptor = null;
  while (owner && !descriptor) {
    descriptor = Object.getOwnPropertyDescriptor(owner, "font");
    owner = Object.getPrototypeOf(owner);
  }
  if (!descriptor?.get || !descriptor?.set) throw new Error("Canvas font accessor unavailable");
  Object.defineProperty(context, "font", {
    configurable: true,
    enumerable: descriptor.enumerable,
    get() { return descriptor.get.call(this); },
    set(value) {
      fontAssignments.push(String(value));
      descriptor.set.call(this, value);
    },
  });
  capturedContexts.add(context);
  return context;
};

const runtime = createWorkerRuntime({ globalObj: self });
self.onmessage = (event) => {
  try {
    const fontsByRequest = [];
    const results = event.data.requests.map((request) => {
      const firstFont = fontAssignments.length;
      const result = runtime.host.webGlyphRasterize(request);
      fontsByRequest.push(fontAssignments.slice(firstFont));
      return result;
    });
    const before = runtime.getState().glyph;
    const capability = runtime.host.webGlyphCapability();
    runtime.host.dispose();
    const after = runtime.getState().glyph;
    const lateStatus = runtime.host.webGlyphRasterize(event.data.requests[0]).status;
    runtime.host.dispose();
    const afterSecondDispose = runtime.getState().glyph;
    postMessage({ results, fontsByRequest, before, after, afterSecondDispose, capability, lateStatus });
  } catch (error) {
    postMessage({ fatal: String(error?.stack || error) });
  }
};
"""

SMOKE_MJS = r"""import { packGlyphPixels } from "/worker.mjs";

const MAX_DIMENSION = 1024;
const PAD = 8;
const RETRY_PAD = 32;
const GENERIC = new Set([
  "serif", "sans-serif", "monospace", "cursive", "fantasy", "system-ui",
  "ui-serif", "ui-sans-serif", "ui-monospace", "ui-rounded", "emoji", "math",
  "fangsong", "-apple-system", "BlinkMacSystemFont",
]);
const LANGUAGE_FAMILIES = {
  hans: ["PingFang SC", "Hiragino Sans GB", "Microsoft YaHei UI", "Noto Sans CJK SC"],
  hant: ["PingFang TC", "Microsoft JhengHei UI", "Noto Sans CJK TC"],
  hk: ["PingFang HK", "Noto Sans CJK HK"],
  ja: ["Hiragino Kaku Gothic ProN", "Yu Gothic UI", "Noto Sans CJK JP"],
  ko: ["Apple SD Gothic Neo", "Malgun Gothic", "Noto Sans CJK KR"],
};
const EMOJI = ["Apple Color Emoji", "Segoe UI Emoji", "Noto Color Emoji"];

globalThis.__webGlyphExitCode = -1;
globalThis.__webGlyphReport = null;

function assert(condition, message) {
  if (!condition) throw new Error(message);
}

function assertPremultiplicationVectors() {
  const image = {
    width: 4,
    height: 1,
    data: new Uint8Array([
      200, 100, 50, 0,
      255, 128, 64, 255,
      200, 100, 50, 128,
      1, 2, 3, 128,
    ]),
  };
  const expected = [
    0, 0, 0, 0,
    255, 128, 64, 255,
    100, 50, 25, 128,
    1, 1, 2, 128,
  ];
  const actual = packGlyphPixels(image, { minX: 0, minY: 0, maxX: 3, maxY: 0 }, 1);
  assert(actual.width === 4 && actual.height === 1, "premultiplication vector dimensions");
  assert(JSON.stringify(Array.from(actual.pixels)) === JSON.stringify(expected), `premultiplication vectors: ${actual.pixels} !== ${expected}`);
}

function utf8Length(text) {
  return new TextEncoder().encode(text).length;
}

function cssFamily(family) {
  if (GENERIC.has(family)) return family;
  let escaped = "";
  for (let index = 0; index < family.length; index += 1) {
    const code = family.charCodeAt(index);
    const char = family[index];
    if (code === 0) escaped += "\ufffd";
    else if (code < 32 || code === 127) escaped += `\\${code.toString(16)} `;
    else if (char === "\\" || char === '"') escaped += `\\${char}`;
    else escaped += char;
  }
  return `"${escaped}"`;
}

function languageKey(lang) {
  const normalized = lang.toLowerCase();
  if (normalized === "zh-hk" || normalized.startsWith("zh-hk-")) return "hk";
  if (normalized === "zh-hant" || normalized.startsWith("zh-hant-") || normalized === "zh-tw" || normalized.startsWith("zh-tw-")) return "hant";
  if (normalized === "ja" || normalized.startsWith("ja-")) return "ja";
  if (normalized === "ko" || normalized.startsWith("ko-")) return "ko";
  if (normalized === "zh" || normalized.startsWith("zh-")) return "hans";
  return "";
}

function fontString(request) {
  const families = [];
  const seen = new Set();
  const append = (family) => {
    if (!family || seen.has(family)) return;
    seen.add(family);
    families.push(family);
  };
  request.style.fontStack.forEach(append);
  (LANGUAGE_FAMILIES[languageKey(request.style.lang)] || []).forEach(append);
  if (request.colorMode === 1) EMOJI.forEach(append);
  append("sans-serif");
  const weight = request.style.weight === 0 ? 400 : Math.min(1000, Math.max(1, Math.round(request.style.weight)));
  const rawSize = String(request.style.sizePx);
  let size = rawSize;
  if (rawSize.includes("e")) {
    const [mantissa, exponentText] = rawSize.split("e");
    size = `0.${"0".repeat(-Number(exponentText) - 1)}${mantissa.replace(".", "")}`;
  }
  return `${request.style.italic ? "italic " : ""}${weight} ${size}px ${families.map(cssFamily).join(", ")}`;
}

function stringOffsets(text, starts) {
  const mapping = new Map([[0, 0]]);
  let bytes = 0;
  let offset = 0;
  for (const char of text) {
    bytes += utf8Length(char);
    offset += char.length;
    mapping.set(bytes, offset);
  }
  return starts.map((start) => mapping.get(start));
}

function configure(context, request, fillStyle) {
  context.setTransform(1, 0, 0, 1, 0, 0);
  context.font = fontString(request);
  if ("lang" in context) context.lang = request.style.lang;
  context.textBaseline = "alphabetic";
  context.textAlign = "left";
  context.direction = request.rightToLeft ? "rtl" : "ltr";
  context.fillStyle = fillStyle;
  context.globalAlpha = 1;
  context.globalCompositeOperation = "source-over";
  context.shadowColor = "rgba(0,0,0,0)";
  context.shadowBlur = 0;
  context.shadowOffsetX = 0;
  context.shadowOffsetY = 0;
  context.filter = "none";
  context.imageSmoothingEnabled = false;
}

function metrics(context, request) {
  const measured = context.measureText(request.text);
  let ascent = measured.fontBoundingBoxAscent;
  let descent = measured.fontBoundingBoxDescent;
  if (!Number.isFinite(ascent) || !Number.isFinite(descent) || ascent < 0 || descent < 0 || (ascent === 0 && descent === 0)) {
    ascent = Math.max(measured.actualBoundingBoxAscent, 0.8 * request.style.sizePx);
    descent = Math.max(measured.actualBoundingBoxDescent, 0.2 * request.style.sizePx);
  }
  return {
    advance: measured.width,
    left: measured.actualBoundingBoxLeft,
    right: measured.actualBoundingBoxRight,
    actualAscent: measured.actualBoundingBoxAscent,
    actualDescent: measured.actualBoundingBoxDescent,
    ascent,
    descent,
  };
}

function prefixes(context, request, offsets, advance) {
  if (offsets.length === 1) return [0, advance];
  const result = [0];
  for (let index = 1; index < offsets.length; index += 1) {
    const width = context.measureText(request.text.slice(0, offsets[index])).width;
    result.push(Math.min(advance, Math.max(result[index - 1], width)));
  }
  result.push(advance);
  return result;
}

function layout(measured, pad) {
  const drawX = Math.ceil(Math.max(0, measured.left)) + pad;
  const drawY = Math.ceil(Math.max(0, measured.actualAscent)) + pad;
  return {
    drawX,
    drawY,
    width: drawX + Math.ceil(Math.max(measured.advance, measured.right)) + pad,
    height: drawY + Math.ceil(Math.max(0, measured.actualDescent)) + pad,
  };
}

function draw(canvas, context, request, measured, pad, fillStyle) {
  const box = layout(measured, pad);
  if (box.width > MAX_DIMENSION || box.height > MAX_DIMENSION) return { tooLarge: true };
  canvas.width = box.width;
  canvas.height = box.height;
  configure(context, request, fillStyle);
  context.fillText(request.text, box.drawX, box.drawY);
  const image = context.getImageData(0, 0, box.width, box.height);
  let minX = box.width;
  let minY = box.height;
  let maxX = -1;
  let maxY = -1;
  for (let y = 0; y < box.height; y += 1) {
    for (let x = 0; x < box.width; x += 1) {
      if (image.data[(y * box.width + x) * 4 + 3] === 0) continue;
      minX = Math.min(minX, x);
      minY = Math.min(minY, y);
      maxX = Math.max(maxX, x);
      maxY = Math.max(maxY, y);
    }
  }
  return { image, box, minX, minY, maxX, maxY, tooLarge: false };
}

function referenceRasterize(request, fillStyle = "#000000") {
  const canvas = new OffscreenCanvas(1, 1);
  const context = canvas.getContext("2d", { willReadFrequently: true, colorSpace: "srgb" });
  assert(context, "main-thread Canvas 2D unavailable");
  configure(context, request, fillStyle);
  const measured = metrics(context, request);
  const offsets = stringOffsets(request.text, request.clusterStarts);
  const clusterPrefixes = prefixes(context, request, offsets, measured.advance);
  const base = {
    ascent: measured.ascent,
    descent: measured.descent,
    advance: measured.advance,
    clusterPrefixes,
    color: request.colorMode === 1,
  };
  let drawn = draw(canvas, context, request, measured, PAD, fillStyle);
  if (drawn.tooLarge) return { status: 3 };
  const touching = drawn.maxX >= 0 && (drawn.minX === 0 || drawn.minY === 0 || drawn.maxX === drawn.box.width - 1 || drawn.maxY === drawn.box.height - 1);
  if (touching) drawn = draw(canvas, context, request, measured, RETRY_PAD, fillStyle);
  if (drawn.tooLarge) return { status: 3 };
  if (drawn.maxX < 0) return { ...base, status: 2, width: 0, height: 0, pixels: new Uint8Array(0), sourcePixels: new Uint8Array(0) };
  const width = drawn.maxX - drawn.minX + 1;
  const height = drawn.maxY - drawn.minY + 1;
  const sourcePixels = new Uint8Array(width * height * 4);
  const pixels = new Uint8Array(width * height * (request.colorMode === 1 ? 4 : 1));
  for (let y = 0; y < height; y += 1) {
    for (let x = 0; x < width; x += 1) {
      const source = ((drawn.minY + y) * drawn.image.width + drawn.minX + x) * 4;
      const cropped = (y * width + x) * 4;
      const alpha = drawn.image.data[source + 3];
      for (let channel = 0; channel < 4; channel += 1) sourcePixels[cropped + channel] = drawn.image.data[source + channel];
      if (request.colorMode === 0) {
        pixels[y * width + x] = alpha;
      } else {
        for (let channel = 0; channel < 3; channel += 1) {
          pixels[cropped + channel] = alpha === 0 ? 0 : Math.floor((drawn.image.data[source + channel] * alpha + 127) / 255);
        }
        pixels[cropped + 3] = alpha;
      }
    }
  }
  return {
    ...base,
    status: 0,
    width,
    height,
    bearingX: drawn.minX - drawn.box.drawX,
    bearingY: drawn.box.drawY - drawn.minY,
    pixels,
    sourcePixels,
  };
}

function compareNumbers(actual, expected, label) {
  assert(actual === expected, `${label}: ${actual} !== ${expected}`);
}

function compareResult(actual, expected, name) {
  compareNumbers(actual.status, expected.status, `${name} status`);
  if (actual.status === 3) return;
  for (const field of ["width", "height", "ascent", "descent", "advance"]) {
    compareNumbers(actual[field], expected[field], `${name} ${field}`);
  }
  assert(actual.color === expected.color, `${name} color channel mismatch`);
  assert(actual.clusterPrefixes.length === expected.clusterPrefixes.length, `${name} prefix length`);
  actual.clusterPrefixes.forEach((value, index) => compareNumbers(value, expected.clusterPrefixes[index], `${name} prefix ${index}`));
  if (actual.status === 2) {
    assert(actual.pixels.byteLength === 0, `${name} NoInk pixels`);
    return;
  }
  for (const field of ["bearingX", "bearingY"]) compareNumbers(actual[field], expected[field], `${name} ${field}`);
  const bytesPerPixel = actual.color ? 4 : 1;
  assert(actual.pixels.byteLength === actual.width * actual.height * bytesPerPixel, `${name} pixel length`);
  assert(actual.pixels.byteLength === expected.pixels.byteLength, `${name} reference pixel length`);
  let maxDifference = 0;
  for (let index = 0; index < actual.pixels.byteLength; index += 1) {
    maxDifference = Math.max(maxDifference, Math.abs(actual.pixels[index] - expected.pixels[index]));
  }
  assert(maxDifference === 0, `${name} Worker/reference pixel maxDifference=${maxDifference}`);
  if (!actual.color) return;
  for (let index = 0; index < actual.pixels.byteLength; index += 4) {
    const alpha = expected.sourcePixels[index + 3];
    for (let channel = 0; channel < 3; channel += 1) {
      const wanted = alpha === 0 ? 0 : Math.floor((expected.sourcePixels[index + channel] * alpha + 127) / 255);
      assert(actual.pixels[index + channel] === wanted, `${name} premultiplication at ${index + channel}`);
      assert(actual.pixels[index + channel] <= actual.pixels[index + 3], `${name} RGB exceeds alpha`);
    }
    if (alpha === 0) {
      assert(actual.pixels[index] === 0 && actual.pixels[index + 1] === 0 && actual.pixels[index + 2] === 0, `${name} transparent RGB not cleared`);
    }
  }
}

function inkSummary(result) {
  const summary = { nonZero: 0, alphaSum: 0, translucent: 0, sample: null };
  if (result.status !== 0) return summary;
  const stride = result.color ? 4 : 1;
  for (let index = 0; index < result.pixels.length; index += stride) {
    const alpha = result.pixels[index + stride - 1];
    if (alpha === 0) continue;
    summary.nonZero += 1;
    summary.alphaSum += alpha;
    if (alpha < 255) summary.translucent += 1;
    if (!summary.sample && alpha < 255) summary.sample = Array.from(result.pixels.slice(index, index + stride));
  }
  return summary;
}

function makeRequests() {
  const base = { fontStack: ["system-ui"], sizePx: 64, weight: 400, italic: false, lang: "zh-Hans", dpr: 2 };
  const request = (name, text, colorMode, expectedStatus, overrides = {}) => ({
    name,
    text,
    colorMode,
    expectedStatus,
    clusterStarts: [0],
    rightToLeft: false,
    ...overrides,
    style: { ...base, ...(overrides.style || {}) },
  });
  return [
    request("cjk", "中", 0, 0),
    request("cjk-run", "中A", 0, 0, { clusterStarts: [0, 3] }),
    request("zwj", "👨‍👩‍👧‍👦", 1, 0),
    request("skin-tone", "👋🏽", 1, 0),
    request("vs15", "☝︎", 1, 0),
    request("vs16", "☝️", 1, 0),
    request("keycap", "1️⃣", 1, 0),
    request("flag", "🇨🇳", 1, 0),
    request("rtl", "אב", 0, 0, { clusterStarts: [0, 2], rightToLeft: true, style: { lang: "he" } }),
    request("font-case", "中", 0, 0, { style: { fontStack: ["blinkmacsystemfont", "SERIF"], lang: "" } }),
    request("font-case-canonical", "中", 0, 0, { style: { fontStack: ["BlinkMacSystemFont", "serif"], lang: "" } }),
    request("no-ink", " ", 0, 2),
    request("too-large", "中", 0, 3, { style: { sizePx: 2000 } }),
  ];
}

function runWorker(requests) {
  return new Promise((resolve, reject) => {
    const worker = new Worker("/glyph-worker.mjs", { type: "module" });
    worker.onmessage = (event) => {
      worker.terminate();
      if (event.data.fatal) reject(new Error(event.data.fatal));
      else resolve(event.data);
    };
    worker.onerror = (event) => {
      worker.terminate();
      reject(new Error(event.message || String(event)));
    };
    worker.postMessage({ requests });
  });
}

function assertRequestContract(request, actual) {
  assert(actual.status === request.expectedStatus, `${request.name} normative status: ${actual.status} !== ${request.expectedStatus}`);
  if (request.expectedStatus === 3) return;
  if (request.expectedStatus === 2) {
    assert(actual.width === 0 && actual.height === 0, `${request.name} NoInk dimensions`);
    assert(actual.pixels.byteLength === 0, `${request.name} NoInk pixel length`);
    return;
  }
  assert(actual.width > 0 && actual.height > 0, `${request.name} Ready dimensions`);
  assert(inkSummary(actual).nonZero > 0, `${request.name} Ready has no nonzero alpha`);
  assert(actual.clusterPrefixes.length === request.clusterStarts.length + 1, `${request.name} Ready prefix count`);
  assert(actual.clusterPrefixes[0] === 0, `${request.name} Ready prefix origin`);
  for (let index = 1; index < actual.clusterPrefixes.length; index += 1) {
    assert(actual.clusterPrefixes[index] >= actual.clusterPrefixes[index - 1], `${request.name} Ready prefix ${index} decreased`);
  }
  assert(actual.clusterPrefixes[actual.clusterPrefixes.length - 1] === actual.advance, `${request.name} Ready prefix endpoint`);
}

async function main() {
  assertPremultiplicationVectors();
  const requests = makeRequests();
  await document.fonts.ready;
  requests.forEach((request) => referenceRasterize(request));
  const workerResult = await runWorker(requests);
  assert(workerResult.capability === "ready", `Worker capability=${workerResult.capability}`);
  assert(workerResult.before.canvasesCreated === 1, `Canvas instances=${workerResult.before.canvasesCreated}`);
  assert(workerResult.after.capability === "closed", "dispose did not close engine");
  assert(workerResult.after.canvasWidth === 0 && workerResult.after.canvasHeight === 0, "dispose did not zero Canvas");
  assert(workerResult.afterSecondDispose.canvasesCreated === 1, "dispose recreated Canvas");
  assert(workerResult.lateStatus === 4, `post-dispose status=${workerResult.lateStatus}`);

  let translucentSamples = 0;
  const summaries = [];
  for (let index = 0; index < requests.length; index += 1) {
    const request = requests[index];
    const actual = workerResult.results[index];
    assertRequestContract(request, actual);
    const expected = request.name === "font-case"
      ? workerResult.results[requests.findIndex((item) => item.name === "font-case-canonical")]
      : referenceRasterize(request);
    compareResult(actual, expected, request.name);
    if (request.name === "font-case" || request.name === "font-case-canonical") {
      const fonts = workerResult.fontsByRequest[index];
      assert(fonts.length >= 2, `${request.name} did not configure Worker Canvas font`);
      for (const font of fonts) {
        assert(font === "400 64px BlinkMacSystemFont, serif, sans-serif", `${request.name} serialized font: ${font}`);
      }
    }
    if (request.colorMode === 1 && actual.status === 0) {
      for (let pixel = 0; pixel < actual.pixels.length; pixel += 4) {
        const alpha = actual.pixels[pixel + 3];
        if (alpha > 0 && alpha < 255 && (actual.pixels[pixel] || actual.pixels[pixel + 1] || actual.pixels[pixel + 2])) translucentSamples += 1;
      }
    }
    summaries.push({ name: request.name, status: actual.status, width: actual.width || 0, height: actual.height || 0, advance: actual.advance || 0 });
  }
  assert(translucentSamples > 0, "no translucent colored Emoji samples exercised premultiplication");

  const contrasts = [];
  for (const name of ["cjk", "zwj"]) {
    const request = requests.find((item) => item.name === name);
    const black = inkSummary(referenceRasterize(request, "#000000"));
    const white = inkSummary(referenceRasterize(request, "#ffffff"));
    assert(black.nonZero > 0 && white.nonZero > 0, `${name} black/white contrast has no ink`);
    const contrast = { name, black, white };
    contrasts.push(contrast);
    console.log(`WEBGLYPH_CONTRAST ${JSON.stringify(contrast)}`);
  }
  globalThis.__webGlyphReport = { summaries, translucentSamples, contrasts, glyph: workerResult.after };
  globalThis.__webGlyphExitCode = 0;
}

main().catch((error) => {
  globalThis.__webGlyphReport = { error: String(error?.message || error), stack: String(error?.stack || "") };
  globalThis.__webGlyphExitCode = 1;
  console.error(error);
});
"""

LAYOUT_DRIVER_PACKAGE = "internal/cmd/web-glyph-layout-smoke"
LAYOUT_BUILDS = {"gofont": "", "nogofont": "ambi_web_no_gofont"}

LAYOUT_DRIVER_GO = r"""//go:build js && wasm

package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"syscall/js"

	platweb "github.com/linuxsong/ambi/internal/platform/web"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
	"github.com/linuxsong/ambi/internal/webglyph"
)

const size = 32

type recorder struct {
	webglyph.Provider
	calls   int
	results map[string]webglyph.Result
}

func (r *recorder) Rasterize(req webglyph.Request) webglyph.Result {
	if len(req.ClusterStarts) != 1 {
		fail("request %q has %d clusters", req.Text, len(req.ClusterStarts))
	}
	res := r.Provider.Rasterize(req)
	r.calls++
	r.results[req.Text] = res
	return res
}

type diagnostic struct {
	Name     string  `json:"name"`
	Clusters int     `json:"clusters"`
	Sum      float32 `json:"sum"`
	Whole    float32 `json:"whole"`
}

var failures []string

func fail(format string, args ...any) {
	failures = append(failures, fmt.Sprintf(format, args...))
}

func main() {
	rec := &recorder{Provider: platweb.New().WebGlyphProvider(), results: map[string]webglyph.Result{}}
	fs, err := text.NewFontSystem(text.Options{})
	if err != nil {
		fail("NewFontSystem: %v", err)
	}
	fs.SetWebGlyphProvider(rec)
	st := text.Style{Size: size, Scale: 2, Lang: "zh-CN"}
	if m := fs.Metrics(st); !(m.Ascent > 0) || !(m.Descent >= 0) || !(m.LineHeight > 0) {
		fail("metrics %+v", m)
	}

	diagnostics := []diagnostic{}
	for _, c := range []struct {
		name     string
		clusters []string
		color    bool
	}{
		{"hans", []string{"你", "好", "世", "界"}, false},
		{"punctuation", []string{"《", "中", "文", "》", "，", "“", "好", "”", "。"}, false},
		{"kana", []string{"あ", "り", "が", "と", "ヴ", "ァ"}, false},
		{"hangul", []string{"한", "국", "어"}, false},
		{"emoji", []string{"😀", "👍🏽", "👨‍👩‍👧‍👦", "🇨🇳"}, true},
		{"vs16", []string{"©️", "™️", "☺️"}, true},
		{"keycap", []string{"1️⃣", "2️⃣", "3️⃣"}, true},
	} {
		// The Go fonts have the curly quotes.
		sum := checkLayout(fs, rec, st, c.name, c.clusters, c.color, c.name != "punctuation")
		diagnostics = append(diagnostics, diagnostic{c.name, len(c.clusters), sum, wholeWidth(rec, c.clusters, c.color)})
	}
	checkBlocks(fs, rec, st)
	checkNoRequests(fs, rec, st)

	out, err := json.Marshal(map[string]any{"failures": failures, "diagnostics": diagnostics, "calls": rec.calls})
	if err != nil {
		panic(err)
	}
	js.Global().Set("__ambiWebGlyphLayoutReport", string(out))
	fs.Close()
	os.Exit(0)
}

// checkLayout lays out the clusters and returns the width of their line.
func checkLayout(fs *text.FontSystem, rec *recorder, st text.Style, name string, clusters []string, color, provided bool) float32 {
	s := strings.Join(clusters, "")
	p := fs.Layout(s, st, text.LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != len(clusters) {
		fail("%s: layout %+v, want one line of %d glyphs", name, p.Lines, len(clusters))
		return 0
	}
	l, x, at := &p.Lines[0], float32(0), 0
	for i, g := range l.Glyphs {
		if g.Face == 0 || g.ID == 0 || g.Cluster != at || g.X != x {
			fail("%s: glyph %d is %+v, want it at %v, byte %d", name, i, g, x, at)
		}
		if got := l.CaretX(at); got != x {
			fail("%s: caret %d at %v, want %v", name, at, got, x)
		}
		if got, _ := l.IndexAtX(x + g.Advance/4); got != at {
			fail("%s: index at %v is %d, want %d", name, x+g.Advance/4, got, at)
		}
		res, ok := rec.results[clusters[i]]
		if !ok && provided {
			fail("%s: %q was not requested", name, clusters[i])
		}
		if ok && math.Abs(float64(res.Advance-g.Advance)) > 1.0/64 {
			fail("%s: advance of %q is %v, the provider gave %v", name, clusters[i], g.Advance, res.Advance)
		}
		if fs.IsColorFace(g.Face) != color {
			fail("%s: color face of %q is %v", name, clusters[i], !color)
		}
		checkPixels(fs, g, name+" "+clusters[i], color)
		x += g.Advance
		at += len(clusters[i])
	}
	if got := l.CaretX(at); got != x || l.Width != x || !(x > 0) {
		fail("%s: end caret %v and width %v, want %v", name, got, l.Width, x)
	}

	calls := rec.calls
	for w := float32(4); w < x+size; w += 9 {
		q := fs.Layout(s, st, text.LayoutOptions{MaxWidth: w, Wrap: true, BreakWords: true})
		if n := len(q.Lines); n == 0 || q.Lines[n-1].End != len(s) {
			fail("%s: lines at width %v do not cover the text", name, w)
		}
	}
	if rec.calls != calls {
		fail("%s: %d requests while changing the width", name, rec.calls-calls)
	}
	return x
}

func checkPixels(fs *text.FontSystem, g text.Glyph, name string, color bool) {
	if color {
		if cg, ok := fs.ColorGlyph(g.Face, g.ID, g.Size); !ok || cg.Image == nil || !(cg.W > 0) || !(cg.H > 0) {
			fail("%s: no color bitmap", name)
		}
		return
	}
	mask, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size})
	if !ok || mask.Bounds().Empty() {
		fail("%s: no mask", name)
	}
}

// wholeWidth is the width the browser gives the clusters drawn together, for
// comparison only: contextual spacing may make it differ from the sum.
func wholeWidth(rec *recorder, clusters []string, color bool) float32 {
	req := webglyph.Request{
		Style: webglyph.Style{SizePx: size, Weight: 400, Lang: "zh-CN", DPR: 2},
		Text:  strings.Join(clusters, ""),
	}
	if color {
		req.ColorMode = webglyph.ColorModeColor
	}
	at := 0
	for _, c := range clusters {
		req.ClusterStarts = append(req.ClusterStarts, uint32(at))
		at += len(c)
	}
	res := rec.Provider.Rasterize(req)
	if res.Status != webglyph.StatusReady {
		fail("drawing %q together: status %v", req.Text, res.Status)
	}
	return res.Advance
}

func checkBlocks(fs *text.FontSystem, rec *recorder, st text.Style) {
	s := "今天天气真好，\n我们去公园。"
	b := fs.NewBlocks(s, nil, st, text.LayoutOptions{MaxWidth: 4.5 * size})
	if b.Text() != s || b.Paragraphs() != 2 || b.LineCount() != 4 || !(b.Height() > 0) {
		fail("blocks: text %q, %d paragraphs, %d lines, height %v", b.Text(), b.Paragraphs(), b.LineCount(), b.Height())
	}
	calls := rec.calls
	n := len(s)
	s += "新天"
	b.Update(s, nil, n, n, len(s))
	if b.Text() != s || rec.calls != calls+1 {
		fail("blocks: text %q after typing, %d requests, want 1", b.Text(), rec.calls-calls)
	}
	x, y := b.Caret(len(s), text.AffinityStrong, nil)
	if i, _ := b.IndexAt(x, y+1, nil); i != len(s) {
		fail("blocks: index at the end caret is %d, want %d", i, len(s))
	}
}

func checkNoRequests(fs *text.FontSystem, rec *recorder, st text.Style) {
	calls := rec.calls
	for _, s := range []string{"Hello, world", "السلام عليكم", "हिन्दी"} {
		fs.Layout(s, st, text.LayoutOptions{})
		if b := fs.NewBlocks(s, nil, st, text.LayoutOptions{}); b.Text() != s {
			fail("blocks of %q lost the text", s)
		}
	}
	if rec.calls != calls {
		fail("%d requests for Latin, Arabic and Devanagari text", rec.calls-calls)
	}
}
"""

LAYOUT_HTML = """<!doctype html>
<html><head><meta charset="utf-8"><link rel="icon" href="data:,">
<title>ADR-084 Stage 3A-2b Web Glyph Layout Smoke</title></head>
<body><script type="module">
globalThis.__webGlyphExitCode = -1;
globalThis.__webGlyphReport = null;
const finish = (code, report) => {
  globalThis.__webGlyphReport = report;
  globalThis.__webGlyphExitCode = code;
};
const worker = new Worker("/layout-worker.mjs", { type: "module" });
worker.onmessage = (event) => {
  if (event.data?.type !== "webGlyphLayout") return;
  worker.terminate();
  finish(event.data.fatal ? 1 : 0, event.data);
};
worker.onerror = (event) => finish(1, { fatal: event.message || String(event) });
worker.postMessage({ wasm: `/layout-${new URLSearchParams(location.search).get("build")}.wasm` });
</script></body></html>
"""

LAYOUT_WORKER_MJS = """import { createWorkerRuntime } from "/worker.mjs";

async function run(wasm) {
  (0, eval)(await (await fetch("/wasm_exec.js")).text());
  const runtime = createWorkerRuntime({ globalObj: self });
  const go = new globalThis.Go();
  const { instance } = await WebAssembly.instantiate(await (await fetch(wasm)).arrayBuffer(), go.importObject);
  await runtime.runInstance({ canvas: new OffscreenCanvas(1, 1), state: {}, goInst: go, wasmInst: instance });
  if (typeof globalThis.__ambiWebGlyphLayoutReport !== "string") throw new Error("the layout driver gave no report");
  return JSON.parse(globalThis.__ambiWebGlyphLayoutReport);
}

self.onmessage = (event) => {
  run(event.data.wasm).then(
    (report) => postMessage({ type: "webGlyphLayout", ...report }),
    (error) => postMessage({ type: "webGlyphLayout", fatal: String(error?.stack || error) }),
  );
};
"""


def build_layout_wasm(temp: Path) -> dict[str, bytes]:
    driver = temp / "main.go"
    driver.write_text(LAYOUT_DRIVER_GO)
    overlay = temp / "overlay.json"
    virtual = REPO_ROOT / LAYOUT_DRIVER_PACKAGE / "main.go"
    overlay.write_text(json.dumps({"Replace": {str(virtual): str(driver)}}))
    environment = {**os.environ, "GOOS": "js", "GOARCH": "wasm"}
    modules = {}
    for name, tags in LAYOUT_BUILDS.items():
        output = temp / f"{name}.wasm"
        subprocess.check_call(
            ["go", "build", "-overlay", str(overlay), "-tags", tags, "-o", str(output), f"./{LAYOUT_DRIVER_PACKAGE}"],
            cwd=REPO_ROOT,
            env=environment,
        )
        modules[name] = output.read_bytes()
    return modules


def read_wasm_exec() -> bytes:
    goroot = subprocess.check_output(["go", "env", "GOROOT"], text=True, cwd=REPO_ROOT).strip()
    return (Path(goroot) / "lib" / "wasm" / "wasm_exec.js").read_bytes()


class SmokeServer:
    def __init__(self, layout_modules: dict[str, bytes]) -> None:
        worker_source = WORKER_SOURCE.read_text()
        pack_marker = "function packGlyphPixels(image, ink, colorMode) {"
        if worker_source.count(pack_marker) != 1:
            raise RuntimeError("Web glyph pack function export marker missing")
        worker_source = worker_source.replace(pack_marker, f"export {pack_marker}", 1)
        routes = {
            "/": ("text/html; charset=utf-8", INDEX_HTML.encode()),
            "/index.html": ("text/html; charset=utf-8", INDEX_HTML.encode()),
            "/worker.mjs": ("text/javascript; charset=utf-8", worker_source.encode()),
            "/glyph-worker.mjs": ("text/javascript; charset=utf-8", GLYPH_WORKER_MJS.encode()),
            "/smoke.mjs": ("text/javascript; charset=utf-8", SMOKE_MJS.encode()),
            "/layout.html": ("text/html; charset=utf-8", LAYOUT_HTML.encode()),
            "/layout-worker.mjs": ("text/javascript; charset=utf-8", LAYOUT_WORKER_MJS.encode()),
            "/wasm_exec.js": ("text/javascript; charset=utf-8", read_wasm_exec()),
        }
        for name, module in layout_modules.items():
            routes[f"/layout-{name}.wasm"] = ("application/wasm", module)

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self) -> None:
                route = routes.get(self.path.split("?", 1)[0])
                if route is None:
                    self.send_error(404)
                    return
                content_type, payload = route
                self.send_response(200)
                self.send_header("Content-Type", content_type)
                self.send_header("Cache-Control", "no-store")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

            def log_message(self, _format: str, *args: object) -> None:
                pass

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    @property
    def url(self) -> str:
        host, port = self.server.server_address
        return f"http://{host}:{port}/"

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=5)


def launch_browser(playwright: object, name: str, temp: Path) -> object:
    if name == "chromium":
        try:
            return playwright.chromium.launch(channel="chromium", headless=True)
        except Exception as error:
            print(f"channel=chromium unavailable ({error}); using default chromium", flush=True)
            return playwright.chromium.launch(headless=True)
    if name == "firefox":
        environment = dict(os.environ)
        environment["MOZ_APP_DATA"] = str(temp / "firefox-app-data")
        environment["MOZ_LOCAL_APP_DATA"] = str(temp / "firefox-local-data")
        (temp / "firefox-app-data").mkdir(parents=True, exist_ok=True)
        (temp / "firefox-local-data").mkdir(parents=True, exist_ok=True)
        return playwright.firefox.launch(headless=True, env=environment)
    if name == "webkit":
        return playwright.webkit.launch(headless=True)
    raise ValueError(name)


def run_browser(playwright: object, name: str, url: str, temp: Path) -> None:
    browser = launch_browser(playwright, name, temp)
    errors: list[str] = []
    console_errors: list[str] = []
    try:
        context = browser.new_context()
        page = context.new_page()
        page.on("pageerror", lambda error: errors.append(str(error)))
        page.on("console", lambda message: console_errors.append(message.text) if message.type == "error" else None)
        page.goto(url, wait_until="load")
        page.wait_for_function("globalThis.__webGlyphExitCode >= 0", timeout=120_000)
        exit_code = page.evaluate("globalThis.__webGlyphExitCode")
        report = page.evaluate("globalThis.__webGlyphReport")
        if exit_code != 0:
            raise AssertionError(f"smoke failed: {json.dumps(report, ensure_ascii=False)}")
        assert not errors, f"page errors: {errors}"
        assert not console_errors, f"console errors: {console_errors}"
        for contrast in report["contrasts"]:
            print(f"WEBGLYPH_CONTRAST browser={name} {json.dumps(contrast, ensure_ascii=False)}", flush=True)
        print(
            f"WEBGLYPH_OK browser={name} cases={len(report['summaries'])} "
            f"translucent_samples={report['translucentSamples']} canvases=1 closed=true",
            flush=True,
        )
        for build in LAYOUT_BUILDS:
            run_layout(page, name, build, url)
        assert not errors, f"page errors: {errors}"
        assert not console_errors, f"console errors: {console_errors}"
        context.close()
    finally:
        browser.close()


def run_layout(page: object, name: str, build: str, url: str) -> None:
    page.goto(f"{url}layout.html?build={build}", wait_until="load")
    page.wait_for_function("globalThis.__webGlyphExitCode >= 0", timeout=120_000)
    report = page.evaluate("globalThis.__webGlyphReport")
    if report.get("fatal"):
        raise AssertionError(f"layout smoke {build} failed: {report['fatal']}")
    for item in report["diagnostics"]:
        print(
            f"WEBGLYPH_WIDTH browser={name} build={build} case={item['name']} clusters={item['clusters']} "
            f"sum={item['sum']:.3f} whole={item['whole']:.3f} delta={item['whole'] - item['sum']:+.3f}",
            flush=True,
        )
    if report["failures"]:
        raise AssertionError(f"layout smoke {build}: " + "; ".join(report["failures"]))
    assert report["calls"] > 0, f"layout smoke {build} made no provider requests"
    print(f"WEBGLYPH_LAYOUT_OK browser={name} build={build} cases={len(report['diagnostics'])} requests={report['calls']}", flush=True)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browsers", default="chromium,firefox,webkit", help="Comma-separated chromium,firefox,webkit list")
    args = parser.parse_args()
    selected = [item.strip().lower() for item in args.browsers.split(",") if item.strip()]
    valid = {"chromium", "firefox", "webkit"}
    if not selected or set(selected) - valid or len(selected) != len(set(selected)):
        parser.error("--browsers must contain unique values from chromium,firefox,webkit")

    failures = 0
    with tempfile.TemporaryDirectory(prefix="ambi-webglyph-build-") as build_string:
        modules = build_layout_wasm(Path(build_string))
    server = SmokeServer(modules)
    try:
        with tempfile.TemporaryDirectory(prefix="ambi-webglyph-smoke-") as temp_string:
            temp = Path(temp_string)
            with sync_playwright() as playwright:
                for name in selected:
                    try:
                        run_browser(playwright, name, server.url, temp / name)
                    except Exception:
                        failures += 1
                        print(f"WEBGLYPH_FAIL browser={name}\n{traceback.format_exc()}", file=sys.stderr, flush=True)
    finally:
        server.close()
    return 1 if failures else 0


if __name__ == "__main__":
    raise SystemExit(main())

# Replay Ambi draws on Metal

A test-only experiment for Apple silicon. The ordinary Go build does not
select a new renderer. The untagged tests use the production scene encoder
and batching logic with a recording device. They replay actual uploads,
pipeline descriptors, passes, group bindings, scissors and instanced draws
on Metal through purego. The recorder's dummy readback is discarded.

## Run

On a clean checkout in a logged-in macOS arm64 session, run the native tests
before downloading wgpu. The window check opens two small temporary windows.

```sh
export CGO_ENABLED=0
test "$(go env GOOS)/$(go env GOARCH)" = darwin/arm64 || exit 1
go test -count=1 -timeout=90s -v ./internal/gpu/metalprobe
AMBI_METAL_WINDOW=1 go test -count=1 -timeout=90s -v -run '^TestMetalWindow$' ./internal/gpu/metalprobe
scripts/fetch-wgpu.sh darwin-arm64
go test -count=1 -timeout=90s -v -tags ambimetalcompare ./internal/gpu/metalprobe
```

- `TestProductionCapture` checks the actual WGSL, generated MSL, instance
  layout, draw coverage of all five pipelines and a two-pass layer scene.
- `TestMetalNative` checks the original four fixtures against a CPU oracle.
  Rounded borders, nested masks, shadows, glyphs, sampled images and layers
  also have coverage checks. Glyphs use a deterministic coverage mask and
  the production atlas. This does not exercise shaping or font selection.
- `TestMetalWindow` alternates BGRA drawables on two AppKit windows, resizes
  each drawable and presents again after closing the second window. It
  configures the layer in explicit transactions on the main thread. Every
  frame must show a distinct marker in the correct composited window
  (CoreGraphics, sampled in memory). The AppKit host is independent of
  the production event loop.
- `TestMetalWindow/PresentationTiming` requires positive timestamps for all
  five submissions. Only the hosted VM workflow sets
  `AMBI_METAL_VIRTUAL_DISPLAY=1`. On the Apple Paravirtual device this
  reports missing or discarded feedback as a skipped timing check after
  logging each frame. A green window check alone cannot establish timing.
- `TestMetalAgainstWGPU` compares every premultiplied RGBA8 channel against
  the pinned renderer with a tolerance of one quantization step. The
  `ambimetalcompare` tag is required for this test. On Linux it enables
  only the wgpu reference checks.

## Regenerate the embedded Metal source

Only maintainers regenerating shaders need Cargo (tested with Rust 1.92).
Run `go generate ./internal/gpu/metalprobe` from the repository root, then
run the tests above. The generator uses locked Naga 29.0.3 and emits MSL 2.3
from the single WGSL literal in `internal/gpu/pipeline.go`. Buffer 0 holds
the viewport, buffer 1 supplies instanced float4 attributes, texture 0 is
the clip mask, texture 1 the sampled resource, and sampler 0 its filter.
The source and generated file hashes are checked against the actual shader
module. Neither the Go tests nor the application run Cargo.

## Limits

Each recording uses a fresh context. Replay supports the single-submission
fixtures with one upload per buffer. It uses shared textures, synchronous
completion and direct RGBA readback. The BGRA window check uses single-pass
scenes. This does not measure steady-state latency, memory or throughput,
or cover device loss, atlas migration or long-lived resource management.

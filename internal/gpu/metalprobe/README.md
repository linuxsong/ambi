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

## Headless performance experiment

On Apple silicon, from the repository root, with a Go 1.27 toolchain and
access to a Metal device, run the following. These commands open no windows.
Use a fresh checkout for the pre-install check.

```sh
unset AMBI_METAL_WINDOW AMBI_METAL_VIRTUAL_DISPLAY AMBI_WGPU_LIB
export CGO_ENABLED=0
go test -count=1 -tags ambimetalbench ./internal/gpu/metalprobe
scripts/fetch-wgpu.sh darwin-arm64
go run ./cmd/ambi-dependencies verify -components wgpu -target darwin-arm64
internal/gpu/metalprobe/run-headless.sh full
```

The script prints an absolute JSON path. An optional second argument selects
an unused absolute path. Use `smoke` in place of `full` to exercise the
protocol with 2 starts, 2 warmups, 6 frames and 3 release cycles. Linux smoke
tests only exercise wgpu. Smoke results and virtual GPUs are unsuitable for
hardware performance comparisons. Keep the commit, system version, power
mode and machine details alongside the JSON. Run on an idle machine.

The `ambimetalbench` tag enables a test device and two internal GPU hooks.
Both paths use the production scene encoder with a persistent context,
five pipelines, shared atlas keys, one render target and a reusable staging
buffer. No recording or replay occurs in the timed path. The correctness
gate keeps the original ten scenes and checks persistent rendering across
resizes and two alternating 1024×640 states. Each state has 512 rounded
quads, 128 glyphs, 16 shadows and a layer with 16 images. Geometry changes
without changing resource keys. Unbalanced buffer, texture, sampler or
pipeline handles and steady-state recreation of those handles fail the run.

### Measurement protocol

- The same test binary starts a separate worker process per backend and
  mode. Only the wgpu worker loads the pinned library. Both must report
  the same adapter. Scene construction and process creation are untimed.
- Startup uses 20 new processes per backend, alternating which runs first.
  Measure library load, device and queue, context and pipelines, first draw
  and total time through first completion. System caches may remain warm.
- Draw and readback each use two paired rounds in opposite backend order,
  each with 100 warmups and 1,000 samples. One frame is in flight.
  `Submit` includes preparation, uploads, encoding and queue submission.
  `Complete` measures from that same start through a blocking host wait.
  It is not a GPU hardware timestamp. `Total` includes pool cleanup and,
  for readback, copying the mapped rows into reusable RGBA memory. Both
  readback paths encode a padded texture-to-buffer copy before submission.
  Serial FPS excludes sampling pauses and does not predict window FPS.
- Release repeats open, draw, warmup, wait and close 10 times in the same
  process. Inspect the ordered after-close samples for trends. Collection
  after close is outside the close timer. Resident libraries and driver
  caches can outlive a device.
- Raw durations are integer nanoseconds. Summary entries contain counts,
  medians and nearest-rank P95. Inspect per-run FPS and individual frames.
  Physical footprint on macOS, Go heap allocation and Metal device allocation
  overlap. Never sum them. GPU bytes are null when unavailable. Memory peaks
  are sampled, including every 50 frames, and can miss short spikes. Logical
  handle balance cannot establish driver-level leak freedom.

For quick in-process iteration only, use
`go test -tags ambimetalbench,ambimetalcompare -run '^$' -bench BenchmarkHeadless ./internal/gpu/metalprobe`
with the window flags unset. The native device supports only this bounded
offscreen workload. It does not implement surface or device-loss handling.

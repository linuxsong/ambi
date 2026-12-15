# Direct Metal probe

This test-only experiment draws the same integer-aligned solid quads as
`gpu.Context.RenderImage`. It covers transparent clear, reversed source-over
order, clipping at the texture edges and 512 instances in a single draw.
The CPU oracle and the direct Metal comparison check every premultiplied
RGBA8 channel with a tolerance of one quantization step.

On an Apple silicon Mac, run the first test **before** installing wgpu.
The default target has no dependency on the wgpu or AccessKit bindings.

```sh
export CGO_ENABLED=0
test "$(go env GOOS)/$(go env GOARCH)" = darwin/arm64 || exit 1
go test -count=1 -timeout=90s -v ./internal/gpu/metalprobe
scripts/fetch-wgpu.sh darwin-arm64
go test -count=1 -timeout=90s -v -tags ambimetalcompare ./internal/gpu/metalprobe
```

Require a passing `TestMetalNative` followed by a passing
`TestMetalAgainstWGPU`. On Linux, the tagged command only runs the CPU
and wgpu reference checks. A green Linux run or a cross-build cannot
demonstrate Metal support.

The prototype compiles a small MSL shader at runtime and synchronously
reads a shared texture. It does not implement the production device
interface, present a window, translate production WGSL, or measure frame
latency. Keep these results separate from performance benchmarks.

//go:build js && wasm

package gpu

// maxSourceImageBytes bounds decoded source RGBA8 image bytes on js/wasm
// targets (128 MiB = 32 MiP RGBA8, aligned with D4700) to respect monotonic
// Wasm linear memory growth and browser bitmap caps.
const maxSourceImageBytes int64 = 128 << 20

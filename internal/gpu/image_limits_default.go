//go:build !(js && wasm)

package gpu

// maxSourceImageBytes bounds decoded source RGBA8 image bytes on desktop/mobile
// targets (256 MiB = 64 MiP RGBA8, aligned with D4700).
const maxSourceImageBytes int64 = 256 << 20

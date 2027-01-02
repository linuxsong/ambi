//go:build ambi_metrics && !wasm && !android && !ios && !(darwin && arm64 && ambi_metal_native) && !(windows && (amd64 || arm64) && ambi_d3d11_native)

package main

// Mirrors core/real_gpu_wgpu.go: only wgpu builds validate AMBI_WGPU_LIB.
const idleprobeUsesWGPU = true

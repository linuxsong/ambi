//go:build ambi_metrics && (wasm || android || ios || (darwin && arm64 && ambi_metal_native) || (windows && (amd64 || arm64) && ambi_d3d11_native))

package main

// Mirrors non-wgpu core GPU backends (native Metal/D3D11, mobile, WebGPU).
const idleprobeUsesWGPU = false

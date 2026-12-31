//go:build windows && (amd64 || arm64) && ambi_d3d11_native

package core

import "github.com/linuxsong/ambi/internal/platform"

// Compile-isolation placeholder for ADR-133 Stage 3C runtime wiring.
// Native D3D11 GPU backend initialization is wired in a follow-up stage.
func openDefaultGPUBackend() (gpuBackend, error) {
	return nil, platform.ErrUnsupported
}

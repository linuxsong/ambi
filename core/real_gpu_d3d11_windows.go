//go:build windows && (amd64 || arm64) && ambi_d3d11_native

package core

import "github.com/linuxsong/ambi/internal/platform"

func openDefaultGPUBackend() (gpuBackend, error) {
	return nil, platform.ErrUnsupported
}

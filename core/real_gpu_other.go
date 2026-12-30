//go:build wasm || android || ios

package core

import "github.com/linuxsong/ambi/internal/platform"

func openDefaultGPUBackend() (gpuBackend, error) {
	return nil, platform.ErrUnsupported
}

//go:build !wasm && !android && !ios && !(darwin && arm64 && ambi_metal_native) && !(windows && (amd64 || arm64) && ambi_d3d11_native)

package core

import "github.com/linuxsong/ambi/internal/gpu/wgpunative"

func openDefaultGPUBackend() (gpuBackend, error) {
	lib, err := wgpunative.Load()
	if err != nil {
		return nil, err
	}
	dev, err := wgpunative.Open(lib, nil)
	if err != nil {
		return nil, err
	}
	return newGPUContextBackend(dev)
}

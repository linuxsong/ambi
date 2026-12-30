//go:build darwin && arm64 && !ios && ambi_metal_native

package core

import "github.com/linuxsong/ambi/internal/gpu/metalnative"

func openDefaultGPUBackend() (gpuBackend, error) {
	dev, err := metalnative.Open()
	if err != nil {
		return nil, err
	}
	return newGPUContextBackend(dev)
}

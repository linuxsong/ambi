package core

import "github.com/linuxsong/ambi/internal/platform"

func openDefaultPlatform() (platform.Platform, error) {
	return nil, platform.ErrUnsupported
}

func openDefaultGPUBackend() (gpuBackend, error) {
	return nil, platform.ErrUnsupported
}

//go:build linux && !android && (amd64 || arm64)

package core

import (
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
	"github.com/linuxsong/ambi/internal/platform"
)

func probeDefaultWaylandSurface(target platform.SurfaceTarget) error {
	lib, err := wgpunative.Load()
	if err != nil {
		return err
	}
	dev, err := wgpunative.Open(lib, &target)
	if err != nil {
		return err
	}
	dev.Close()
	return nil
}

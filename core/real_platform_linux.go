//go:build linux && !android && (amd64 || arm64)

package core

import (
	"os"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/wayland"
	"github.com/linuxsong/ambi/internal/platform/x11"
)

func openDefaultPlatform() (platform.Platform, error) {
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		if p, err := wayland.New(probeDefaultWaylandSurface); err == nil {
			return p, nil
		}
	}
	return x11.New()
}

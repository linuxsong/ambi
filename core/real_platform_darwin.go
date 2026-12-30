//go:build darwin && !ios && arm64

package core

import (
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/darwin"
)

func openDefaultPlatform() (platform.Platform, error) {
	return darwin.New()
}

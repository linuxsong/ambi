//go:build windows && (amd64 || arm64)

package core

import (
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/win32"
)

func openDefaultPlatform() (platform.Platform, error) {
	return win32.New()
}

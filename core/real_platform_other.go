//go:build !(darwin && !ios && arm64) && !(windows && (amd64 || arm64)) && !(linux && !android && (amd64 || arm64))

package core

import "github.com/linuxsong/ambi/internal/platform"

func openDefaultPlatform() (platform.Platform, error) {
	return nil, platform.ErrUnsupported
}

//go:build !((darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64))

package ui

import (
	"errors"
	"runtime"

	"github.com/linuxsong/ambi/internal/platform"
)

func newPlatform() (platform.Platform, error) {
	return nil, errors.New("ui: no platform support for " + runtime.GOOS + "/" + runtime.GOARCH)
}

func startupActivationToken() string { return "" }

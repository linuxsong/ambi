//go:build darwin && !ios && arm64

package ui

import (
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/darwin"
)

func newPlatform() (platform.Platform, error) { return darwin.New() }

func startupActivationToken() string { return "" }

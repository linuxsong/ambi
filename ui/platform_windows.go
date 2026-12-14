//go:build windows && amd64

package ui

import (
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/win32"
)

func newPlatform() (platform.Platform, error) { return win32.New() }

func startupActivationToken() string { return "" }

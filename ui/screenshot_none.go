//go:build !((darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64))

package ui

import (
	"errors"
	"fmt"
	"image"

	"github.com/linuxsong/ambi/internal/scene"
)

var errNoDesktopRenderer = fmt.Errorf("%w: %w", ErrNoRenderer, &GPUError{
	Stage: GPUStageLibrary,
	Err:   errors.New("desktop GPU renderer unavailable on this platform"),
})

func renderOffscreen(a *App, f *frame) (*image.RGBA, error) { return nil, errNoDesktopRenderer }

func renderOffscreenScene(a *App, sc *scene.Scene) (*image.RGBA, error) {
	return nil, errNoDesktopRenderer
}

func (a *App) releaseOffscreen() {}

func (w *windowRuntime) releaseShotTextures(*scene.Scene) {}

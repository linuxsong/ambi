package ui

import (
	"errors"
	"image"
)

// ErrNoRenderer is returned by Screenshot when no GPU renderer is available.
var ErrNoRenderer = errors.New("ui: no GPU renderer available")

// Screenshot renders the presented frame offscreen with the GPU renderer
// (physical pixels). It returns ErrNoRenderer when wgpu-native or a GPU
// adapter is unavailable.
func (h *Headless) Screenshot() (*image.RGBA, error) {
	type shotResult struct {
		img *image.RGBA
		err error
	}
	var (
		img *image.RGBA
		err error
		ch  chan shotResult
	)
	h.do(func() {
		if h.w.presented == nil {
			err = errors.New("ui: no presented frame")
			return
		}
		if h.app.executor != nil && h.app.executor.deferConfigure() {
			ch = make(chan shotResult, 1)
			h.app.executor.renderScreenshot(h.w, h.w.presented.scene, func(shot *image.RGBA, shotErr error) {
				ch <- shotResult{img: shot, err: shotErr}
			})
			return
		}
		img, err = renderOffscreen(h.app, h.w.presented)
	})
	if ch != nil {
		res := <-ch
		return res.img, res.err
	}
	return img, err
}

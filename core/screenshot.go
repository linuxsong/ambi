package core

import (
	"errors"
	"image"
	"reflect"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/scene"
)

var (
	errNoPresentedFrame     = errors.New("core: no frame has been presented")
	errNoScreenshotRenderer = errors.New("core: offscreen screenshot renderer is not configured")
)

var _ corebridge.HeadlessScreenshotter = (*headlessCore)(nil)

func (w *Window) closeScreenshot() {
	if w == nil || w.offscreenRaster == nil {
		return
	}
	r := w.offscreenRaster
	w.offscreenRaster = nil
	r.Close()
}

func isNilOffscreenRasterizer(r corebridge.OffscreenRasterizer) bool {
	if r == nil {
		return true
	}
	rv := reflect.ValueOf(r)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan, reflect.Interface:
		return rv.IsNil()
	default:
		return false
	}
}

func (w *Window) presentedScreenshotScene() (*scene.Scene, error) {
	sc := w.pipeline.render.presentedScene()
	if sc == nil || sc.Width <= 0 || sc.Height <= 0 || (!w.pipeline.hasCommittedFrame && !w.pipeline.render.hasPresented) {
		return nil, errNoPresentedFrame
	}
	return sc, nil
}

func (w *Window) screenshot(redactPrivate bool) (*image.RGBA, error) {
	if w == nil || w.closed || w.pipeline == nil {
		return nil, errHeadlessClosed
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.Screenshot")
	if w.app != nil && !w.app.isAlive() {
		return nil, errHeadlessClosed
	}
	sc, err := w.presentedScreenshotScene()
	if err != nil {
		return nil, err
	}
	if w.offscreenRaster == nil {
		if w.app == nil || w.app.offscreenRasterFactory == nil {
			return nil, errNoScreenshotRenderer
		}
		r := w.app.offscreenRasterFactory()
		if isNilOffscreenRasterizer(r) {
			return nil, errNoScreenshotRenderer
		}
		w.offscreenRaster = r
	}
	var target *scene.Scene
	if redactPrivate {
		target = sc.Redacted()
	} else {
		target = sc.RedactHostPrivate()
	}
	var gr any
	if w.pipeline != nil && w.pipeline.fonts != nil {
		gr = w.pipeline.fonts
	} else if w.app != nil && w.app.fonts.sys != nil {
		gr = w.app.fonts.sys
	}
	return w.offscreenRaster.RenderImage(target, gr)
}

func (w *Window) screenshotRealWindowForAgent(redactPrivate bool, done func(img *image.RGBA, err *corebridge.AgentError)) {
	if done == nil {
		return
	}
	if w == nil || w.closed || w.pipeline == nil || w.host == nil || w.host.appHost == nil {
		done(nil, agentErrFromScreenshot(errHeadlessClosed))
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.Screenshot")
	h := w.host.appHost
	if (w.app != nil && !w.app.isAlive()) || !w.host.isOpen() || h.isStopping() {
		done(nil, agentErrFromScreenshot(errHeadlessClosed))
		return
	}
	sc, err := w.presentedScreenshotScene()
	if err != nil {
		done(nil, agentErrFromScreenshot(err))
		return
	}
	var target *scene.Scene
	if redactPrivate {
		target = sc.Redacted()
	} else {
		target = sc.RedactHostPrivate()
	}
	pinnedSlot := -1
	var pinnedLease uint64
	exec := h.executor()
	if exec.isThreadedActive() && target == sc {
		pinnedSlot, pinnedLease = w.pipeline.render.pinPresented()
	}
	exec.renderScreenshot(h, w.host, target, pinnedSlot, pinnedLease, done)
}

func (hc *headlessCore) Screenshot(redactPrivate bool) (*image.RGBA, error) {
	if hc == nil || hc.closed || hc.win == nil {
		return nil, errHeadlessClosed
	}
	return hc.win.screenshot(redactPrivate)
}

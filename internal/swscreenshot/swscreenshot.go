// Package swscreenshot adapts internal/swrender behind stdlib-only method
// signatures so ambi/dev can supply offscreen CPU screenshot rasterization to
// ambi/core through internal/corebridge without ambi/core importing swrender.
package swscreenshot

import (
	"errors"
	"image"
	"reflect"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/swrender"
)

var (
	errClosed          = errors.New("swscreenshot: rasterizer is closed")
	errInvalidScene    = errors.New("swscreenshot: scene must be a non-nil *scene.Scene")
	errInvalidGlyphRas = errors.New("swscreenshot: glyph rasterizer must be nil or a non-nil scene.GlyphRasterizer")
)

// Rasterizer owns an independent per-window swrender.Renderer instance.
type Rasterizer struct {
	r      *swrender.Renderer
	closed bool
}

// New creates a new per-window software screenshot rasterizer.
func New() *Rasterizer {
	return &Rasterizer{r: swrender.New()}
}

// RenderImage satisfies corebridge.OffscreenRasterizer via structural typing.
// sceneVal must be a non-nil *scene.Scene (typed nil is rejected);
// glyphRasterizer must be untyped nil or any non-nil scene.GlyphRasterizer
// (value-receiver implementations are valid and supported; typed-nil values of
// any nillable Go kind — Pointer, Slice, Map, Func, Chan, Interface — are
// rejected via reflection to prevent nil-receiver panics inside swrender).
func (s *Rasterizer) RenderImage(sceneVal any, glyphRasterizer any) (*image.RGBA, error) {
	if s == nil || s.closed || s.r == nil {
		return nil, errClosed
	}
	sc, ok := sceneVal.(*scene.Scene)
	if !ok || sc == nil {
		return nil, errInvalidScene
	}
	var gr scene.GlyphRasterizer
	if glyphRasterizer != nil {
		var valid bool
		gr, valid = glyphRasterizer.(scene.GlyphRasterizer)
		if !valid || isTypedNil(glyphRasterizer) {
			return nil, errInvalidGlyphRas
		}
	}
	return s.r.RenderImage(sc, gr)
}

func isTypedNil(v any) bool {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan, reflect.Interface:
		return rv.IsNil()
	default:
		return false
	}
}

// ReleaseImages drops all cached versions for keys from the underlying renderer.
func (s *Rasterizer) ReleaseImages(keys []uint64) {
	if s == nil || s.closed || s.r == nil || len(keys) == 0 {
		return
	}
	s.r.ReleaseImages(keys)
}

// Close resets and releases all cached glyphs, masks, images, and layer pools.
// Safe to call multiple times or on a nil receiver.
func (s *Rasterizer) Close() {
	if s == nil || s.closed {
		return
	}
	s.closed = true
	if s.r != nil {
		s.r.Reset()
		s.r = nil
	}
}

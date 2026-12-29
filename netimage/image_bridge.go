package netimage

import (
	"image"

	"github.com/linuxsong/ambi/core"
)

// buildImageData transfers an exclusively owned, exact-capacity canonical
// *image.RGBA into core.NewImageFromRGBA so handoffBytes == 0 is guaranteed.
// Callers must never read or mutate rgba after this call. The returned
// canonical *core.ImageData stays private inside netimage.
func buildImageData(rgba *image.RGBA) *core.ImageData {
	if rgba == nil {
		panic("netimage: buildImageData requires a non-nil *image.RGBA")
	}
	w, h := rgba.Rect.Dx(), rgba.Rect.Dy()
	if rgba.Rect.Min != (image.Point{}) || w <= 0 || h <= 0 || rgba.Stride != w*4 {
		panic("netimage: buildImageData requires a canonical non-empty *image.RGBA")
	}
	need := int64(h) * int64(rgba.Stride)
	if int64(len(rgba.Pix)) != need || int64(cap(rgba.Pix)) != need {
		panic("netimage: buildImageData requires exact-capacity Pix for zero-copy core.NewImageFromRGBA")
	}
	return core.NewImageFromRGBA(rgba)
}

// cloneImageDataHandle returns an isolated *core.ImageData handle sharing
// canonical's immutable pixel buffer and GPU texture key/version without
// copying pixels.
func cloneImageDataHandle(canonical *core.ImageData) *core.ImageData {
	if canonical == nil {
		return nil
	}
	cp := *canonical
	return &cp
}

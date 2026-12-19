//go:build !windows

package text

import (
	"errors"
	"image"

	"github.com/go-text/typesetting/font"
)

// dwFace is the DirectWrite font face backend on Windows; other platforms have none.
type dwFace struct{}

type dwReleaseRefs struct{}

type dwRasterRefs struct{}

var errNoDirectWrite = errors.New("text: DirectWrite is not available")

func dwriteAvailable() bool { return false }

func newDWFace(string, int, bool, float32, float32) (*dwFace, error) {
	return nil, errNoDirectWrite
}

func (*dwFace) close() {}

func (*dwFace) shapingFont() (*font.Font, error) { return nil, errNoDirectWrite }

func (*dwFace) extents(font.GID) (font.GlyphExtents, bool) { return font.GlyphExtents{}, false }

func (*dwFace) tryRetain() *dwReleaseRefs { return nil }

func (*dwFace) releaseRefs() *dwReleaseRefs { return nil }

func (*dwRasterRefs) add(*dwReleaseRefs) bool { return false }

func (*dwRasterRefs) releaseAll() {}

func rasterizeDW(*dwReleaseRefs, font.GID, float32, float32, bool, bool, uint8, *[]byte) (*image.Alpha, int, int, bool) {
	return nil, 0, 0, false
}

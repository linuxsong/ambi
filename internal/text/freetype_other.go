//go:build !linux || android || (!amd64 && !arm64)

package text

import (
	"errors"
	"image"

	"github.com/go-text/typesetting/font"
)

// ftLibrary is the FreeType library handle on LP64 Linux; other platforms have none.
type ftLibrary struct {
	scratch []byte
}

// ftFace is the FreeType font face backend on LP64 Linux; other platforms have none.
type ftFace struct {
	spec *ftFaceSpec
}

// ftRasterizer is the per-GlyphRasterizer FreeType cache on LP64 Linux; other platforms have none.
type ftRasterizer struct{}

type sceneGlyphArgs struct {
	gid    font.GID
	emSize float32
	shift  float32
	tone   uint8
}

var errNoFreeType = errors.New("text: FreeType is not available")

func freeTypeAvailable() bool { return false }

func newFTLibrary() (*ftLibrary, error) { return nil, errNoFreeType }

func (*ftLibrary) openFontFace(string, int, bool, float32, float32) (*ftFace, error) {
	return nil, errNoFreeType
}

func (*ftLibrary) rasterizeSpecTemp(*ftFaceSpec, bool, bool, sceneGlyphArgs) (*image.Alpha, int, int, bool) {
	return nil, 0, 0, false
}

func (*ftLibrary) close() {}

func (*ftFace) close() {}

func (*ftFace) shapingFont() (*font.Font, error) { return nil, errNoFreeType }

func (*ftFace) extents(font.GID) (font.GlyphExtents, bool) { return font.GlyphExtents{}, false }

func newFTRasterizer() (*ftRasterizer, error) { return nil, errNoFreeType }

func (*ftRasterizer) rasterize(*ftFaceSpec, font.GID, float32, float32, bool, bool, uint8, *[]byte) (*image.Alpha, int, int, bool) {
	return nil, 0, 0, false
}

func (*ftRasterizer) close() {}

func rasterizeFTFace(*ftFace, font.GID, float32, float32, bool, bool, uint8, *[]byte) (*image.Alpha, int, int, bool) {
	return nil, 0, 0, false
}

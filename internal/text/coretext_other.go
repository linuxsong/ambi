//go:build !darwin || ios || !arm64

package text

import (
	"errors"
	"image"

	"github.com/go-text/typesetting/font"
)

// ctFace is the CoreText face; other platforms have none.
type ctFace struct{}

type ctReleaseRefs struct {
	upem float64
}

type ctRasterRefs struct{}

var errNoCoreText = errors.New("text: CoreText is not available")

func coreTextAvailable() bool { return false }

func newCTFace(string, int, bool, float32, float32, bool) (*ctFace, error) { return nil, errNoCoreText }

func newCTFacePS(string, int, string, bool, float32, float32, bool) (*ctFace, error) {
	return nil, errNoCoreText
}

func newCTFaceFromData([]byte, int, bool, float32, float32, bool) (*ctFace, error) {
	return nil, errNoCoreText
}

func newCTFaceFromDataPS([]byte, int, string, bool, float32, float32, bool) (*ctFace, error) {
	return nil, errNoCoreText
}

func (*ctFace) close() {}

func (*ctFace) tryRetain() *ctReleaseRefs { return nil }

func (*ctReleaseRefs) release() {}

func (*ctReleaseRefs) extents(font.GID) (font.GlyphExtents, bool) { return font.GlyphExtents{}, false }

func (*ctReleaseRefs) rasterize(font.GID, float64, float64, float64, int, int, bool) *image.Alpha {
	return nil
}

func (*ctReleaseRefs) rasterizeColor(font.GID, float64, float64, float64, int, int) *image.RGBA {
	return nil
}

func (*ctRasterRefs) add(*ctReleaseRefs) bool { return false }

func (*ctRasterRefs) releaseAll() {}

// ctQuery is the CoreText fallback query font; other platforms have none.
type ctQuery struct{}

func newCTQuery(Weight, bool, float64) *ctQuery { return nil }

func (*ctQuery) close() {}

func (*ctQuery) fallback([]rune, string) (ctFontRef, bool) { return ctFontRef{}, false }

func ctPreferredLanguages() []string { return nil }

func ctRegionalFormat() string { return "" }

func ctEmojiFont() (ctFontRef, bool) { return ctFontRef{}, false }

func (*ctFace) shapingFont() (*font.Font, error) { return nil, errNoCoreText }

func (*ctFace) metrics() (asc, desc, gap, upem float64) { return 0, 0, 0, 0 }

func (*ctFace) extents(font.GID) (font.GlyphExtents, bool) { return font.GlyphExtents{}, false }

func (*ctFace) rasterize(font.GID, float64, float64, float64, int, int, bool) *image.Alpha {
	return nil
}

func (*ctFace) rasterizeColor(font.GID, float64, float64, float64, int, int) *image.RGBA { return nil }

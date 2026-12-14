package win32

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"

	"golang.org/x/image/draw"
)

// Windows clipboard bitmaps are device-independent bitmaps (DIBs): a
// BITMAPINFOHEADER or one of its extensions, optional color masks and
// color table, then rows padded to 4 bytes, bottom-up unless the height
// is negative.

const (
	biRGB       = 0
	biRLE8      = 1
	biRLE4      = 2
	biBitfields = 3

	infoHeaderSize = 40  // BITMAPINFOHEADER
	v5HeaderSize   = 124 // BITMAPV5HEADER
	fileHeaderSize = 14  // BITMAPFILEHEADER

	lcsSRGB     = 0x73524742 // LCS_sRGB
	lcsGMImages = 4          // LCS_GM_IMAGES

	// maxDIBPixels bounds a bitmap read from the clipboard, as the ui
	// bounds the images it decodes.
	maxDIBPixels = 1 << 28
)

var (
	errDIBHeader = errors.New("win32: unsupported clipboard bitmap header")
	errDIBSize   = errors.New("win32: clipboard bitmap larger than its memory")
	errDIBPixels = errors.New("win32: clipboard bitmap too large")
)

var le = binary.LittleEndian

// dibV5 returns img as a CF_DIBV5 bitmap: a BITMAPV5HEADER followed by
// bottom-up 32-bit BGRA rows with straight alpha in sRGB. Fully
// transparent pixels are white, so programs that ignore alpha show a white
// background rather than a black one.
func dibV5(img image.Image) []byte {
	r := img.Bounds()
	width, height := r.Dx(), r.Dy()
	pix, stride, premultiplied := rgbaRows(img)
	out := make([]byte, v5HeaderSize+width*height*4)
	putV5Header(out, width, height)
	for y := range height {
		src := pix[y*stride : y*stride+width*4]
		dst := out[v5HeaderSize+(height-1-y)*width*4:]
		for x := range width {
			s := src[x*4 : x*4+4 : x*4+4]
			red, green, blue, alpha := s[0], s[1], s[2], s[3]
			switch {
			case alpha == 0:
				red, green, blue = 0xff, 0xff, 0xff
			case premultiplied && alpha != 0xff:
				red, green, blue = unpremultiply(red, alpha), unpremultiply(green, alpha), unpremultiply(blue, alpha)
			}
			dst[x*4], dst[x*4+1], dst[x*4+2], dst[x*4+3] = blue, green, red, alpha
		}
	}
	return out
}

// rgbaRows returns the RGBA rows of img starting at its bounds' minimum
// and whether their color is premultiplied by alpha. Images other than
// NRGBA and RGBA are converted to NRGBA.
func rgbaRows(img image.Image) (pix []byte, stride int, premultiplied bool) {
	switch m := img.(type) {
	case *image.NRGBA:
		return m.Pix, m.Stride, false
	case *image.RGBA:
		return m.Pix, m.Stride, true
	}
	r := img.Bounds()
	m := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(m, m.Rect, img, r.Min, draw.Src)
	return m.Pix, m.Stride, false
}

func unpremultiply(c, alpha uint8) uint8 {
	if c >= alpha {
		return 0xff
	}
	return uint8((uint32(c)*0xff + uint32(alpha)/2) / uint32(alpha))
}

// putV5Header writes a BITMAPV5HEADER for 32-bit BGRA rows with straight
// alpha in sRGB to b. A negative height means top-down rows.
func putV5Header(b []byte, width, height int) {
	clear(b[:v5HeaderSize])
	rows := height
	if rows < 0 {
		rows = -rows
	}
	le.PutUint32(b[0:], v5HeaderSize)
	le.PutUint32(b[4:], uint32(int32(width)))
	le.PutUint32(b[8:], uint32(int32(height)))
	le.PutUint16(b[12:], 1)  // planes
	le.PutUint16(b[14:], 32) // bits per pixel
	le.PutUint32(b[16:], biBitfields)
	le.PutUint32(b[20:], uint32(width*rows*4))
	le.PutUint32(b[40:], 0x00ff0000) // red mask
	le.PutUint32(b[44:], 0x0000ff00) // green mask
	le.PutUint32(b[48:], 0x000000ff) // blue mask
	le.PutUint32(b[52:], 0xff000000) // alpha mask
	le.PutUint32(b[56:], lcsSRGB)
	le.PutUint32(b[108:], lcsGMImages)
}

// newBMP returns a BMP file of top-down 32-bit BGRA rows with straight
// alpha and the slice of its rows, for the caller to fill.
func newBMP(width, height int) (file, pix []byte) {
	offset := fileHeaderSize + v5HeaderSize
	file = make([]byte, offset+width*height*4)
	file[0], file[1] = 'B', 'M'
	le.PutUint32(file[2:], uint32(len(file)))
	le.PutUint32(file[10:], uint32(offset))
	putV5Header(file[fileHeaderSize:], width, -height)
	return file, file[offset:]
}

// dibLayout describes a DIB whose header, masks, color table and rows all
// lie within its memory.
type dibLayout struct {
	width, height int // height > 0
	topDown       bool
	bitCount      int
	// bitsOffset is where the rows start, from the start of the header.
	bitsOffset int
	stride     int
	// bgra reports 32-bit rows of blue, green, red and a fourth byte,
	// which may hold alpha. Other layouts need GDI to convert them.
	bgra bool
}

// parseDIB checks the DIB in b, the whole global memory of a CF_DIB.
func parseDIB(b []byte) (dibLayout, error) {
	if len(b) < infoHeaderSize {
		return dibLayout{}, errDIBSize
	}
	headerSize := le.Uint32(b[0:])
	switch headerSize {
	case 40, 52, 56, 108, 124:
	default:
		return dibLayout{}, errDIBHeader
	}
	if uint64(len(b)) < uint64(headerSize) {
		return dibLayout{}, errDIBSize
	}
	width := int64(int32(le.Uint32(b[4:])))
	height := int64(int32(le.Uint32(b[8:])))
	planes := le.Uint16(b[12:])
	bitCount := uint64(le.Uint16(b[14:]))
	compression := le.Uint32(b[16:])
	sizeImage := uint64(le.Uint32(b[20:]))
	colorsUsed := uint64(le.Uint32(b[32:]))
	topDown := height < 0
	if topDown {
		height = -height
	}
	if width <= 0 || height == 0 || planes != 1 {
		return dibLayout{}, errDIBHeader
	}
	switch bitCount {
	case 1, 4, 8, 16, 24, 32:
	default:
		return dibLayout{}, errDIBHeader
	}
	switch {
	case compression == biRGB:
	case compression == biBitfields && (bitCount == 16 || bitCount == 32):
	case compression == biRLE8 && bitCount == 8 && !topDown:
	case compression == biRLE4 && bitCount == 4 && !topDown:
	default:
		return dibLayout{}, errDIBHeader
	}
	if uint64(width)*uint64(height) > maxDIBPixels {
		return dibLayout{}, errDIBPixels
	}

	// The red, green and blue masks of BI_BITFIELDS are at offset 40:
	// inside the newer headers, right after a BITMAPINFOHEADER.
	offset := uint64(headerSize)
	if compression == biBitfields && headerSize == infoHeaderSize {
		offset += 12
	}
	colors := colorsUsed
	if bitCount <= 8 {
		if colors == 0 {
			colors = 1 << bitCount
		}
		if colors > 1<<bitCount {
			return dibLayout{}, errDIBHeader
		}
	}
	if colors > uint64(len(b)) {
		return dibLayout{}, errDIBSize
	}
	offset += colors * 4
	stride := (uint64(width)*bitCount + 31) / 32 * 4
	bitsSize := stride * uint64(height)
	if compression == biRLE8 || compression == biRLE4 {
		if sizeImage == 0 {
			return dibLayout{}, errDIBHeader
		}
		bitsSize = sizeImage
	}
	if offset+bitsSize > uint64(len(b)) {
		return dibLayout{}, errDIBSize
	}
	// Qt 6 and Windows, when it converts CF_DIB to CF_DIBV5, repeat the
	// masks after a newer header (QTBUG-100351); the rows follow them.
	if compression == biBitfields && headerSize > infoHeaderSize &&
		offset+12+bitsSize <= uint64(len(b)) && bytes.Equal(b[offset:offset+12], b[40:52]) {
		offset += 12
	}

	l := dibLayout{
		width:      int(width),
		height:     int(height),
		topDown:    topDown,
		bitCount:   int(bitCount),
		bitsOffset: int(offset),
		stride:     int(stride),
	}
	if bitCount == 32 {
		l.bgra = compression == biRGB ||
			le.Uint32(b[40:]) == 0x00ff0000 && le.Uint32(b[44:]) == 0x0000ff00 && le.Uint32(b[48:]) == 0x000000ff
	}
	return l, nil
}

// copyBGRA copies the rows of a DIB with bgra set from b to the top-down
// rows of pix and fixes their alpha.
func (l dibLayout) copyBGRA(b, pix []byte) {
	for y := range l.height {
		src := y
		if !l.topDown {
			src = l.height - 1 - y
		}
		start := l.bitsOffset + src*l.stride
		copy(pix[y*l.width*4:(y+1)*l.width*4], b[start:start+l.width*4])
	}
	fixAlpha(pix, true)
}

// fixAlpha makes pix opaque unless its source has alpha and some pixel is
// not fully transparent. Windows bitmaps rarely fill the fourth byte:
// most leave it zero, which would make the whole image invisible.
// Nonzero alpha is taken as straight, as CF_DIBV5 writers use it.
func fixAlpha(pix []byte, sourceAlpha bool) {
	if sourceAlpha {
		for i := 3; i < len(pix); i += 4 {
			if pix[i] != 0 {
				return
			}
		}
	}
	for i := 3; i < len(pix); i += 4 {
		pix[i] = 0xff
	}
}

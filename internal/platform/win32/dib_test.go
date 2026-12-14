package win32

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"testing"

	"golang.org/x/image/bmp"
)

// fromDIBV5 decodes a CF_DIBV5 written by dibV5 as the BMP file it
// would be with a file header.
func fromDIBV5(t *testing.T, dib []byte) image.Image {
	t.Helper()
	file := make([]byte, fileHeaderSize, fileHeaderSize+len(dib))
	file[0], file[1] = 'B', 'M'
	le.PutUint32(file[2:], uint32(fileHeaderSize+len(dib)))
	le.PutUint32(file[10:], fileHeaderSize+v5HeaderSize)
	img, err := bmp.Decode(bytes.NewReader(append(file, dib...)))
	if err != nil {
		t.Fatalf("decode DIBV5: %v", err)
	}
	return img
}

func nrgbaAt(img image.Image, x, y int) color.NRGBA {
	return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
}

func TestDIBV5(t *testing.T) {
	src := image.NewNRGBA(image.Rect(10, 20, 13, 22))
	src.SetNRGBA(10, 20, color.NRGBA{R: 200, G: 100, B: 50, A: 128})
	src.SetNRGBA(11, 20, color.NRGBA{R: 1, G: 2, B: 3, A: 0})
	src.SetNRGBA(12, 21, color.NRGBA{R: 9, G: 8, B: 7, A: 255})

	dib := dibV5(src)
	if got := le.Uint32(dib[0:]); got != v5HeaderSize {
		t.Fatalf("header size %d", got)
	}
	if h := int32(le.Uint32(dib[8:])); h != 2 {
		t.Fatalf("height %d, want 2 (bottom-up)", h)
	}
	if got := le.Uint32(dib[56:]); got != lcsSRGB {
		t.Fatalf("color space %#x, want sRGB", got)
	}
	// The bottom row comes first.
	if got := dib[v5HeaderSize+2*4 : v5HeaderSize+3*4]; !bytes.Equal(got, []byte{7, 8, 9, 255}) {
		t.Fatalf("first stored pixel %v, want bottom-right BGRA", got)
	}

	img := fromDIBV5(t, dib)
	if img.Bounds() != image.Rect(0, 0, 3, 2) {
		t.Fatalf("bounds %v", img.Bounds())
	}
	for _, c := range []struct {
		x, y int
		want color.NRGBA
	}{
		{0, 0, color.NRGBA{R: 200, G: 100, B: 50, A: 128}},
		{1, 0, color.NRGBA{R: 255, G: 255, B: 255, A: 0}}, // transparent is white
		{2, 1, color.NRGBA{R: 9, G: 8, B: 7, A: 255}},
	} {
		if got := nrgbaAt(img, c.x, c.y); got != c.want {
			t.Errorf("pixel (%d,%d) = %v, want %v", c.x, c.y, got, c.want)
		}
	}
}

func TestDIBV5Premultiplied(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 2, 1))
	src.SetRGBA(0, 0, color.RGBA{R: 100, G: 50, B: 0, A: 128})
	src.SetRGBA(1, 0, color.RGBA{R: 200, G: 0, B: 0, A: 100}) // invalid: clamped
	img := fromDIBV5(t, dibV5(src))
	if got, want := nrgbaAt(img, 0, 0), (color.NRGBA{R: 199, G: 100, B: 0, A: 128}); got != want {
		t.Errorf("pixel 0 = %v, want %v", got, want)
	}
	if got, want := nrgbaAt(img, 1, 0), (color.NRGBA{R: 255, G: 0, B: 0, A: 100}); got != want {
		t.Errorf("pixel 1 = %v, want %v", got, want)
	}
}

func TestDIBV5OtherImage(t *testing.T) {
	src := image.NewGray(image.Rect(5, 5, 7, 6))
	src.SetGray(6, 5, color.Gray{Y: 77})
	img := fromDIBV5(t, dibV5(src))
	if got, want := nrgbaAt(img, 1, 0), (color.NRGBA{R: 77, G: 77, B: 77, A: 255}); got != want {
		t.Errorf("pixel = %v, want %v", got, want)
	}
}

func TestNewBMP(t *testing.T) {
	file, pix := newBMP(2, 2)
	copy(pix, []byte{
		0, 0, 255, 255, 0, 255, 0, 128, // top row: red, half-transparent green
		255, 0, 0, 255, 0, 0, 0, 0,
	})
	img, err := bmp.Decode(bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := nrgbaAt(img, 0, 0), (color.NRGBA{R: 255, A: 255}); got != want {
		t.Errorf("top-left = %v, want %v", got, want)
	}
	if got, want := nrgbaAt(img, 1, 0), (color.NRGBA{G: 255, A: 128}); got != want {
		t.Errorf("top-right = %v, want %v", got, want)
	}
	if got, want := nrgbaAt(img, 0, 1), (color.NRGBA{B: 255, A: 255}); got != want {
		t.Errorf("bottom-left = %v, want %v", got, want)
	}
}

// testDIB builds a DIB with a BITMAPINFOHEADER of the given fields
// followed by extra bytes (masks, color table, rows).
func testDIB(width, height int32, bitCount uint16, compression, sizeImage, colorsUsed uint32, extra int) []byte {
	b := make([]byte, infoHeaderSize+extra)
	le.PutUint32(b[0:], infoHeaderSize)
	le.PutUint32(b[4:], uint32(width))
	le.PutUint32(b[8:], uint32(height))
	le.PutUint16(b[12:], 1)
	le.PutUint16(b[14:], bitCount)
	le.PutUint32(b[16:], compression)
	le.PutUint32(b[20:], sizeImage)
	le.PutUint32(b[32:], colorsUsed)
	return b
}

func TestParseDIB(t *testing.T) {
	for _, c := range []struct {
		name string
		dib  []byte
		want dibLayout
	}{
		// 3 pixels of 3 bytes pad to 12 bytes a row.
		{"24-bit", testDIB(3, 2, 24, biRGB, 0, 0, 24),
			dibLayout{width: 3, height: 2, bitCount: 24, bitsOffset: 40, stride: 12}},
		{"8-bit palette", testDIB(5, 1, 8, biRGB, 0, 0, 256*4+8),
			dibLayout{width: 5, height: 1, bitCount: 8, bitsOffset: 40 + 1024, stride: 8}},
		{"8-bit short palette", testDIB(5, 1, 8, biRGB, 0, 2, 2*4+8),
			dibLayout{width: 5, height: 1, bitCount: 8, bitsOffset: 48, stride: 8}},
		{"1-bit", testDIB(33, 1, 1, biRGB, 0, 0, 2*4+8),
			dibLayout{width: 33, height: 1, bitCount: 1, bitsOffset: 48, stride: 8}},
		{"32-bit top-down", testDIB(2, -3, 32, biRGB, 0, 0, 24),
			dibLayout{width: 2, height: 3, topDown: true, bitCount: 32, bitsOffset: 40, stride: 8, bgra: true}},
		{"RLE8", testDIB(4, 4, 8, biRLE8, 10, 0, 1024+10),
			dibLayout{width: 4, height: 4, bitCount: 8, bitsOffset: 40 + 1024, stride: 4}},
	} {
		got, err := parseDIB(c.dib)
		if err != nil || got != c.want {
			t.Errorf("%s: parseDIB = %+v, %v; want %+v", c.name, got, err, c.want)
		}
	}

	// BI_BITFIELDS after a BITMAPINFOHEADER: three masks precede the rows.
	for _, c := range []struct {
		masks [3]uint32
		bgra  bool
	}{
		{[3]uint32{0xff0000, 0xff00, 0xff}, true},
		{[3]uint32{0xff, 0xff00, 0xff0000}, false},
	} {
		dib := testDIB(1, 1, 32, biBitfields, 0, 0, 12+4)
		for i, m := range c.masks {
			le.PutUint32(dib[40+4*i:], m)
		}
		got, err := parseDIB(dib)
		if err != nil || got.bitsOffset != 52 || got.bgra != c.bgra {
			t.Errorf("bitfields %x: parseDIB = %+v, %v; want offset 52, bgra %v", c.masks, got, err, c.bgra)
		}
	}

	// A BITMAPV5HEADER holds its masks.
	dib := dibV5(image.NewNRGBA(image.Rect(0, 0, 2, 2)))
	if got, err := parseDIB(dib); err != nil || got.bitsOffset != v5HeaderSize || !got.bgra || got.topDown {
		t.Errorf("DIBV5: parseDIB = %+v, %v", got, err)
	}
	// Qt 6 repeats the masks after it; padding of the same length does not
	// move the rows.
	repeated := append(append(append([]byte(nil), dib[:v5HeaderSize]...), dib[40:52]...), dib[v5HeaderSize:]...)
	if got, err := parseDIB(repeated); err != nil || got.bitsOffset != v5HeaderSize+12 || !got.bgra {
		t.Errorf("DIBV5 with repeated masks: parseDIB = %+v, %v", got, err)
	}
	if got, err := parseDIB(append(dib, make([]byte, 12)...)); err != nil || got.bitsOffset != v5HeaderSize {
		t.Errorf("padded DIBV5: parseDIB = %+v, %v", got, err)
	}

	for _, c := range []struct {
		name string
		dib  []byte
		err  error
	}{
		{"short", make([]byte, 39), errDIBSize},
		{"core header", append(le.AppendUint32(nil, 12), make([]byte, 36)...), errDIBHeader},
		{"rows past the end", testDIB(3, 2, 24, biRGB, 0, 0, 23), errDIBSize},
		{"palette past the end", testDIB(1, 1, 8, biRGB, 0, 0, 1023), errDIBSize},
		{"masks past the end", testDIB(1, 1, 32, biBitfields, 0, 0, 15), errDIBSize},
		{"palette too long", testDIB(1, 1, 4, biRGB, 0, 17, 17*4+4), errDIBHeader},
		{"huge color count", testDIB(1, 1, 24, biRGB, 0, 0xffffffff, 8), errDIBSize},
		{"zero width", testDIB(0, 1, 24, biRGB, 0, 0, 8), errDIBHeader},
		{"zero height", testDIB(1, 0, 24, biRGB, 0, 0, 8), errDIBHeader},
		{"bit count", testDIB(1, 1, 2, biRGB, 0, 0, 64), errDIBHeader},
		{"JPEG", testDIB(1, 1, 0, 4, 0, 0, 64), errDIBHeader},
		{"top-down RLE", testDIB(1, -1, 8, biRLE8, 4, 0, 1024+4), errDIBHeader},
		{"RLE without size", testDIB(1, 1, 8, biRLE8, 0, 0, 1024+4), errDIBHeader},
		{"RLE past the end", testDIB(1, 1, 8, biRLE8, 5, 0, 1024+4), errDIBSize},
		{"too many pixels", testDIB(1<<15, 1<<14, 1, biRGB, 0, 0, 8), errDIBPixels},
		{"most negative height", testDIB(1, -1<<31, 24, biRGB, 0, 0, 8), errDIBPixels},
	} {
		if _, err := parseDIB(c.dib); !errors.Is(err, c.err) {
			t.Errorf("%s: parseDIB error %v, want %v", c.name, err, c.err)
		}
	}
}

func TestCopyBGRA(t *testing.T) {
	rows := []byte{
		1, 2, 3, 0, 4, 5, 6, 0, // bottom row in a bottom-up DIB
		7, 8, 9, 0, 10, 11, 12, 0,
	}
	dib := append(testDIB(2, 2, 32, biRGB, 0, 0, 0), rows...)
	l, err := parseDIB(dib)
	if err != nil {
		t.Fatal(err)
	}
	pix := make([]byte, 16)
	l.copyBGRA(dib, pix)
	// All alpha bytes are zero: the image is opaque.
	want := []byte{7, 8, 9, 255, 10, 11, 12, 255, 1, 2, 3, 255, 4, 5, 6, 255}
	if !bytes.Equal(pix, want) {
		t.Errorf("bottom-up rows = %v, want %v", pix, want)
	}

	rows[3], rows[7] = 128, 0
	dib = append(testDIB(2, -2, 32, biRGB, 0, 0, 0), rows...)
	if l, err = parseDIB(dib); err != nil {
		t.Fatal(err)
	}
	l.copyBGRA(dib, pix)
	// Some alpha is set: it is kept as straight alpha.
	if !bytes.Equal(pix, rows) {
		t.Errorf("top-down rows = %v, want %v", pix, rows)
	}
}

func TestFixAlpha(t *testing.T) {
	pix := []byte{1, 2, 3, 0, 4, 5, 6, 9}
	fixAlpha(pix, false)
	if pix[3] != 255 || pix[7] != 255 {
		t.Errorf("source without alpha: %v, want opaque", pix)
	}
}

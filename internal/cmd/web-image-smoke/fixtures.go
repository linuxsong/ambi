//go:build js && wasm

package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
)

type lsbWriter struct {
	bytes.Buffer
	bits uint64
	n    uint
}

func (w *lsbWriter) put(v uint32, n uint) {
	w.bits |= uint64(v&((1<<n)-1)) << w.n
	w.n += n
	for w.n >= 8 {
		w.WriteByte(byte(w.bits))
		w.bits >>= 8
		w.n -= 8
	}
}

func (w *lsbWriter) finish() []byte {
	if w.n > 0 {
		w.WriteByte(byte(w.bits))
		w.bits = 0
		w.n = 0
	}
	return w.Bytes()
}

func exifTIFF(orientation uint16) []byte {
	b := make([]byte, 26)
	copy(b, "II*\x00")
	binary.LittleEndian.PutUint32(b[4:8], 8)
	binary.LittleEndian.PutUint16(b[8:10], 1)
	binary.LittleEndian.PutUint16(b[10:12], 0x0112)
	binary.LittleEndian.PutUint16(b[12:14], 3)
	binary.LittleEndian.PutUint32(b[14:18], 1)
	binary.LittleEndian.PutUint16(b[18:20], orientation)
	return b
}

// Quadrant colors of the asymmetric JPEG fixture. Four distinct colors in a
// 2x2 layout make each of the eight D4 orientations produce a different
// arrangement, including the pairs {1,4}, {2,3}, {5,6} and {7,8} that a
// two-color fixture cannot tell apart.
var (
	quadRed    = color.RGBA{R: 255, A: 255}
	quadGreen  = color.RGBA{G: 255, A: 255}
	quadBlue   = color.RGBA{B: 255, A: 255}
	quadYellow = color.RGBA{R: 255, G: 255, A: 255}
)

// fourColorJPEG returns a 64x32 JPEG whose top-left, top-right, bottom-left and
// bottom-right 32x16 quadrants are red, green, blue and yellow, with an EXIF
// orientation tag. Every quadrant is a whole number of 16x16 MCUs, so 4:2:0
// chroma subsampling cannot bleed colors across quadrant borders; the 2:1
// aspect ratio keeps orientations 5..8 distinguishable by size (32x64).
func fourColorJPEG(orientation uint16) ([]byte, error) {
	quadrants := [2][2]color.RGBA{{quadRed, quadGreen}, {quadBlue, quadYellow}}
	img := image.NewRGBA(image.Rect(0, 0, 64, 32))
	for y := range 32 {
		for x := range 64 {
			img.SetRGBA(x, y, quadrants[y/16][x/32])
		}
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, img, &jpeg.Options{Quality: 100}); err != nil {
		return nil, err
	}
	raw := encoded.Bytes()
	exif := exifTIFF(orientation)
	app := make([]byte, 4+6+len(exif))
	app[0], app[1] = 0xff, 0xe1
	binary.BigEndian.PutUint16(app[2:4], uint16(len(app)-2))
	copy(app[4:10], "Exif\x00\x00")
	copy(app[10:], exif)
	out := make([]byte, 0, len(raw)+len(app))
	out = append(out, raw[:2]...)
	out = append(out, app...)
	out = append(out, raw[2:]...)
	return out, nil
}

func pngChunk(kind string, payload []byte) []byte {
	b := make([]byte, 12+len(payload))
	binary.BigEndian.PutUint32(b, uint32(len(payload)))
	copy(b[4:8], kind)
	copy(b[8:], payload)
	crc := crc32.NewIEEE()
	crc.Write(b[4 : 8+len(payload)])
	binary.BigEndian.PutUint32(b[8+len(payload):], crc.Sum32())
	return b
}

func insertPNGChunk(raw []byte, chunk []byte) []byte {
	const ihdrEnd = 8 + 25
	out := make([]byte, 0, len(raw)+len(chunk))
	out = append(out, raw[:ihdrEnd]...)
	out = append(out, chunk...)
	out = append(out, raw[ihdrEnd:]...)
	return out
}

func encodePNGWithChunk(img image.Image, kind string, payload []byte) ([]byte, error) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		return nil, err
	}
	return insertPNGChunk(encoded.Bytes(), pngChunk(kind, payload)), nil
}

func orientationPNG() ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 1))
	img.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})
	img.SetRGBA(1, 0, color.RGBA{B: 255, A: 255})
	return encodePNGWithChunk(img, "eXIf", exifTIFF(6))
}

func translucentPNG() ([]byte, *image.RGBA, error) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := range 2 {
		for x := range 2 {
			img.Set(x, y, color.NRGBA{R: 200, G: 50, B: 20, A: 128})
		}
	}
	var encoded bytes.Buffer
	err := png.Encode(&encoded, img)
	raw := encoded.Bytes()
	return raw, img, err
}

func solidColorPNG(c color.RGBA) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := range 2 {
		for x := range 2 {
			img.SetRGBA(x, y, c)
		}
	}
	var out bytes.Buffer
	err := png.Encode(&out, img)
	return out.Bytes(), err
}

func offsetGIF() ([]byte, error) {
	palette := color.Palette{color.NRGBA{}, color.NRGBA{R: 255, A: 255}}
	frame := image.NewPaletted(image.Rect(1, 1, 3, 3), palette)
	for i := range frame.Pix {
		frame.Pix[i] = 1
	}
	var out bytes.Buffer
	err := gif.EncodeAll(&out, &gif.GIF{
		Image: []*image.Paletted{frame},
		Delay: []int{0},
		Config: image.Config{
			ColorModel: palette,
			Width:      4,
			Height:     4,
		},
	})
	return out.Bytes(), err
}

func riffChunk(kind string, payload []byte) []byte {
	b := make([]byte, 8+len(payload)+len(payload)%2)
	copy(b, kind)
	binary.LittleEndian.PutUint32(b[4:8], uint32(len(payload)))
	copy(b[8:], payload)
	return b
}

func solidVP8L(width, height int, c color.NRGBA) []byte {
	var bits lsbWriter
	bits.put(0x2f, 8)
	bits.put(uint32(width-1), 14)
	bits.put(uint32(height-1), 14)
	bits.put(0, 1)
	bits.put(0, 3)
	bits.put(0, 1)
	bits.put(0, 1)
	bits.put(0, 1)
	for _, symbol := range []byte{c.G, c.R, c.B, c.A, 0} {
		bits.put(1, 1)
		bits.put(0, 1)
		bits.put(1, 1)
		bits.put(uint32(symbol), 8)
	}
	return riffChunk("VP8L", bits.finish())
}

func staticWebP(orientation uint16, animated bool) []byte {
	vp8x := make([]byte, 10)
	if orientation != 0 {
		vp8x[0] = 0x08
	}
	if animated {
		vp8x[0] |= 0x02
	}
	vp8x[4] = 1
	vp8x[7] = 0
	body := riffChunk("VP8X", vp8x)
	body = append(body, solidVP8L(2, 1, color.NRGBA{R: 255, A: 255})...)
	if orientation != 0 {
		body = append(body, riffChunk("EXIF", exifTIFF(orientation))...)
	}
	out := make([]byte, 12, 12+len(body))
	copy(out, "RIFF")
	copy(out[8:], "WEBP")
	binary.LittleEndian.PutUint32(out[4:8], uint32(4+len(body)))
	return append(out, body...)
}

func simpleWebP() []byte {
	body := solidVP8L(2, 1, color.NRGBA{R: 255, A: 255})
	out := make([]byte, 12, 12+len(body))
	copy(out, "RIFF")
	copy(out[8:], "WEBP")
	binary.LittleEndian.PutUint32(out[4:8], uint32(4+len(body)))
	return append(out, body...)
}

func be32(b *bytes.Buffer, v uint32) {
	var raw [4]byte
	binary.BigEndian.PutUint32(raw[:], v)
	b.Write(raw[:])
}

func be16(b *bytes.Buffer, v uint16) {
	var raw [2]byte
	binary.BigEndian.PutUint16(raw[:], v)
	b.Write(raw[:])
}

// s15Fixed16 encodes v as an ICC s15Fixed16Number, which is signed.
func s15Fixed16(v float64) uint32 {
	return uint32(int32(math.Round(v * 65536)))
}

func xyzTag(v [3]float64) []byte {
	b := new(bytes.Buffer)
	b.WriteString("XYZ \x00\x00\x00\x00")
	for _, c := range v {
		be32(b, s15Fixed16(c))
	}
	return b.Bytes()
}

// chadTag encodes a 3x3 chromatic adaptation matrix as sf32 (row-major).
func chadTag(m [3][3]float64) []byte {
	b := new(bytes.Buffer)
	b.WriteString("sf32\x00\x00\x00\x00")
	for _, row := range m {
		for _, v := range row {
			be32(b, s15Fixed16(v))
		}
	}
	return b.Bytes()
}

var (
	// Media white points (CIE XYZ, Y=1) for D65 and the ICC PCS illuminant D50.
	whiteD65 = [3]float64{0.95045593, 1, 1.08905775}
	whiteD50 = [3]float64{0.96420288, 1, 0.82490540}

	// Display P3 colorants relative to D65; columns are the red, green and
	// blue primaries.
	displayP3D65 = [3][3]float64{
		{0.4865709, 0.2656677, 0.1982173},
		{0.2289746, 0.6917385, 0.0792869},
		{0.0000000, 0.0451134, 1.0439444},
	}

	bradford = [3][3]float64{
		{0.8951, 0.2664, -0.1614},
		{-0.7502, 1.7135, 0.0367},
		{0.0389, -0.0685, 1.0296},
	}
	bradfordInverse = [3][3]float64{
		{0.9869929, -0.1470543, 0.1599627},
		{0.4323053, 0.5183603, 0.0492912},
		{-0.0085287, 0.0400428, 0.9684867},
	}
)

func mat3Mul(a, b [3][3]float64) (out [3][3]float64) {
	for i := range 3 {
		for j := range 3 {
			for k := range 3 {
				out[i][j] += a[i][k] * b[k][j]
			}
		}
	}
	return out
}

func mat3Vec(m [3][3]float64, v [3]float64) (out [3]float64) {
	for i := range 3 {
		for k := range 3 {
			out[i] += m[i][k] * v[k]
		}
	}
	return out
}

// bradfordD65ToD50 returns the Bradford chromatic adaptation matrix that maps
// XYZ relative to D65 to XYZ relative to the ICC PCS illuminant D50.
func bradfordD65ToD50() [3][3]float64 {
	src, dst := mat3Vec(bradford, whiteD65), mat3Vec(bradford, whiteD50)
	var scale [3][3]float64
	for i := range 3 {
		scale[i][i] = dst[i] / src[i]
	}
	return mat3Mul(bradfordInverse, mat3Mul(scale, bradford))
}

// displayP3ColorantsD50 returns the red, green and blue colorants adapted to D50.
func displayP3ColorantsD50() (colorants [3][3]float64) {
	adapt := bradfordD65ToD50()
	for channel := range 3 {
		column := [3]float64{displayP3D65[0][channel], displayP3D65[1][channel], displayP3D65[2][channel]}
		colorants[channel] = mat3Vec(adapt, column)
	}
	return colorants
}

// iccTextTag encodes text as a multiLocalizedUnicodeType ('mluc') tag with a
// single en-US record, as ICC v4 requires for description and copyright.
func iccTextTag(text string) []byte {
	b := new(bytes.Buffer)
	b.WriteString("mluc")
	be32(b, 0)
	be32(b, 1)
	be32(b, 12)
	b.WriteString("enUS")
	be32(b, uint32(2*len(text)))
	be32(b, 28)
	for _, r := range text {
		be16(b, uint16(r))
	}
	return b.Bytes()
}

func iccTRCTag() []byte {
	b := new(bytes.Buffer)
	b.WriteString("para\x00\x00\x00\x00")
	// Function type 3 carries exactly five parameters g, a, b, c and d
	// (32 bytes in total): Y = (aX+b)^g for X >= d, else Y = cX.
	b.Write([]byte{0, 3, 0, 0})
	values := []float64{2.4, 1 / 1.055, 0.055 / 1.055, 1 / 12.92, 0.04045}
	for _, v := range values {
		be32(b, s15Fixed16(v))
	}
	return b.Bytes()
}

func displayP3ICC() []byte {
	colorants := displayP3ColorantsD50()
	tags := []struct {
		name string
		data []byte
	}{
		{"desc", iccTextTag("Display P3")},
		{"cprt", iccTextTag("Generated for Ambi smoke")},
		// v4 media white is the real (D65) white; chad maps it to the PCS D50.
		{"wtpt", xyzTag(whiteD65)},
		{"chad", chadTag(bradfordD65ToD50())},
		{"rXYZ", xyzTag(colorants[0])},
		{"gXYZ", xyzTag(colorants[1])},
		{"bXYZ", xyzTag(colorants[2])},
		{"rTRC", iccTRCTag()},
		{"gTRC", iccTRCTag()},
		{"bTRC", iccTRCTag()},
	}
	offset := 132 + len(tags)*12
	body := new(bytes.Buffer)
	table := new(bytes.Buffer)
	for _, tag := range tags {
		table.WriteString(tag.name)
		be32(table, uint32(offset))
		be32(table, uint32(len(tag.data)))
		body.Write(tag.data)
		for (132+len(tags)*12+body.Len())%4 != 0 {
			body.WriteByte(0)
		}
		offset = 132 + len(tags)*12 + body.Len()
	}
	out := new(bytes.Buffer)
	be32(out, uint32(offset))
	out.WriteString("ambi")
	be32(out, 0x04000000)
	out.WriteString("mntrRGB XYZ ")
	for _, v := range []uint16{2027, 1, 1, 0, 0, 0} {
		be16(out, v)
	}
	out.WriteString("acsp")
	out.Write(make([]byte, 16))
	be32(out, 0)
	out.Write(make([]byte, 8))
	be32(out, 0x0000f6d6)
	be32(out, 0x00010000)
	be32(out, 0x0000d32d)
	out.WriteString("ambi")
	out.Write(make([]byte, 44))
	be32(out, uint32(len(tags)))
	out.Write(table.Bytes())
	out.Write(body.Bytes())
	binary.BigEndian.PutUint32(out.Bytes()[:4], uint32(out.Len()))
	return out.Bytes()
}

func displayP3PNG() ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := range 2 {
		for x := range 2 {
			img.SetRGBA(x, y, color.RGBA{R: 128, G: 64, B: 32, A: 255})
		}
	}
	name := append([]byte("Display P3"), 0, 0)
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	if _, err := zw.Write(displayP3ICC()); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	payload := make([]byte, 0, len(name)+compressed.Len())
	payload = append(payload, name...)
	payload = append(payload, compressed.Bytes()...)
	return encodePNGWithChunk(img, "iCCP", payload)
}

func oversizedPNGHeader() []byte {
	raw := append([]byte{}, "\x89PNG\r\n\x1a\n"...)
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr, 9000)
	binary.BigEndian.PutUint32(ihdr[4:], 1)
	ihdr[8] = 8
	ihdr[9] = 6
	return append(raw, pngChunk("IHDR", ihdr)...)
}

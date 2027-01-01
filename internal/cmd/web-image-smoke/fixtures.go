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

func twoColorJPEG(orientation uint16) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 4))
	for y := range 4 {
		for x := range 8 {
			if x < 4 {
				img.SetRGBA(x, y, color.RGBA{R: 255, A: 255})
			} else {
				img.SetRGBA(x, y, color.RGBA{B: 255, A: 255})
			}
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

func xyzTag(x, y, z float64) []byte {
	b := new(bytes.Buffer)
	b.WriteString("XYZ \x00\x00\x00\x00")
	for _, v := range []float64{x, y, z} {
		be32(b, uint32(v*65536+0.5))
	}
	return b.Bytes()
}

func iccTextTag(kind, text string) []byte {
	b := new(bytes.Buffer)
	b.WriteString(kind)
	be32(b, 0)
	if kind == "desc" {
		be32(b, uint32(len(text)+1))
	}
	b.WriteString(text)
	b.WriteByte(0)
	if kind == "desc" {
		b.Write(make([]byte, 67))
	}
	return b.Bytes()
}

func iccTRCTag() []byte {
	b := new(bytes.Buffer)
	b.WriteString("para\x00\x00\x00\x00")
	b.Write([]byte{0, 3, 0, 0})
	values := []float64{2.4, 1 / 1.055, 0.055 / 1.055, 1 / 12.92, 0.04045, 0, 0}
	for _, v := range values {
		be32(b, uint32(v*65536+0.5))
	}
	return b.Bytes()
}

func displayP3ICC() []byte {
	tags := []struct {
		name string
		data []byte
	}{
		{"desc", iccTextTag("desc", "Display P3")},
		{"cprt", iccTextTag("text", "Generated for Ambi smoke")},
		{"wtpt", xyzTag(0.950455927, 1, 1.089057751)},
		{"rXYZ", xyzTag(0.486570949, 0.228974564, 0)},
		{"gXYZ", xyzTag(0.265667693, 0.691738522, 0.045113382)},
		{"bXYZ", xyzTag(0.198217285, 0.079286914, 1.043944369)},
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
	be32(out, 0x02400000)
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

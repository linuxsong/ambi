package ui

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
)

func readImageSourceFixture(t testing.TB, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "image-source", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestImageSourceDecodeFormats(t *testing.T) {
	for _, test := range []struct {
		name  string
		size  image.Point
		at    image.Point
		alpha uint8
	}{
		{"alpha.png", image.Pt(3, 2), image.Pt(0, 0), 128},
		{"progressive.jpg", image.Pt(3, 2), image.Pt(0, 0), 255},
		{"offset.gif", image.Pt(4, 3), image.Pt(0, 0), 0},
		{"lossy.webp", image.Pt(3, 2), image.Pt(0, 0), 128},
		{"lossless.webp", image.Pt(3, 2), image.Pt(0, 0), 128},
		{"palette.bmp", image.Pt(3, 2), image.Pt(0, 0), 255},
		{"alpha.bmp", image.Pt(3, 2), image.Pt(0, 0), 128},
		{"first.tiff", image.Pt(3, 2), image.Pt(0, 0), 255},
		{"pages.tiff", image.Pt(3, 2), image.Pt(0, 0), 255},
	} {
		t.Run(test.name, func(t *testing.T) {
			pixels, err := decodeSourceImage(context.Background(), readImageSourceFixture(t, test.name), false, 1)
			if err != nil {
				t.Fatal(err)
			}
			if want := (image.Rectangle{Max: test.size}); pixels.Bounds() != want {
				t.Fatalf("bounds = %v, want %v", pixels.Bounds(), want)
			}
			if got := pixels.RGBAAt(test.at.X, test.at.Y).A; got != test.alpha {
				t.Errorf("alpha at %v = %d, want %d", test.at, got, test.alpha)
			}
		})
	}

	t.Run("first GIF image on transparent canvas", func(t *testing.T) {
		pixels, err := decodeSourceImage(context.Background(), readImageSourceFixture(t, "offset.gif"), false, 1)
		if err != nil {
			t.Fatal(err)
		}
		for y := range 3 {
			for x := range 4 {
				var want color.RGBA
				if y == 2 && (x == 1 || x == 2) {
					want = color.RGBA{R: 255, A: 255}
				}
				if got := pixels.RGBAAt(x, y); got != want {
					t.Errorf("pixel (%d, %d) = %v, want %v", x, y, got, want)
				}
			}
		}
	})
}

func TestImageSourceDecodeErrors(t *testing.T) {
	jpegTIFF := readImageSourceFixture(t, "jpeg-compressed.tiff")
	_, err := decodeSourceImage(context.Background(), jpegTIFF, false, 1)
	if _, ok := errors.AsType[tiff.UnsupportedError](err); !ok {
		t.Errorf("JPEG-compressed TIFF error = %T %v, want tiff.UnsupportedError", err, err)
	}

	// A valid TIFF header with an empty first directory has no image size.
	emptyTIFF := []byte("II\x2a\x00\x08\x00\x00\x00\x00\x00\x00\x00\x00\x00")
	if _, err := decodeSourceImage(context.Background(), emptyTIFF, false, 1); err == nil {
		t.Error("empty TIFF directory unexpectedly decoded")
	} else if _, ok := errors.AsType[tiff.FormatError](err); !ok {
		t.Errorf("empty TIFF directory error = %T %v, want tiff.FormatError", err, err)
	}
	rleBMP := readImageSourceFixture(t, "rle.bmp")
	_, err = decodeSourceImage(context.Background(), rleBMP, false, 1)
	if !errors.Is(err, bmp.ErrUnsupported) {
		t.Errorf("RLE BMP error = %v, want bmp.ErrUnsupported", err)
	}

	if _, err := decodeSourceImage(context.Background(), readImageSourceFixture(t, "animated.webp"), false, 1); !errors.Is(err, image.ErrFormat) {
		t.Errorf("animated WebP error = %v, want image.ErrFormat", err)
	}

	// A registered application format does not expand the source format table.
	const registered = "ambi-test-image-source"
	image.RegisterFormat(registered, registered,
		func(io.Reader) (image.Image, error) { return image.NewGray(image.Rect(0, 0, 1, 1)), nil },
		func(io.Reader) (image.Config, error) { return image.Config{Width: 1, Height: 1}, nil },
	)
	if _, format, err := image.Decode(bytes.NewReader([]byte(registered))); err != nil || format != registered {
		t.Fatalf("application registration didn't reach image.Decode: %q, %v", format, err)
	}

	for _, data := range []string{"", registered, "RIFF\x00\x00\x00\x00WAVE", "II\x2b\x00"} {
		if _, err := decodeSourceImage(context.Background(), []byte(data), false, 1); !errors.Is(err, image.ErrFormat) {
			t.Errorf("unknown format %q: %v, want image.ErrFormat", data, err)
		}
	}

	pngData := readImageSourceFixture(t, "alpha.png")
	badPNG := bytes.Clone(pngData)
	badPNG[12] = 'X' // Corrupt the IHDR chunk name, retaining the PNG signature.
	if _, err := decodeSourceImage(context.Background(), badPNG, false, 1); err == nil {
		t.Error("invalid PNG unexpectedly decoded")
	} else if _, ok := errors.AsType[png.FormatError](err); !ok {
		t.Errorf("invalid PNG error = %T %v, want png.FormatError", err, err)
	}
	jpegData := []byte("\xff\xd8\xff\xc0\x00\x01")
	if _, err := decodeSourceImage(context.Background(), jpegData, false, 1); err == nil {
		t.Error("invalid JPEG unexpectedly decoded")
	} else if _, ok := errors.AsType[jpeg.FormatError](err); !ok {
		t.Errorf("invalid JPEG error = %T %v, want jpeg.FormatError", err, err)
	}
	if _, err := decodeSourceImage(context.Background(), pngData[:len(pngData)-15], false, 1); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("truncated PNG error = %v, want io.ErrUnexpectedEOF", err)
	}
}

func TestImageSourceDecodeLimits(t *testing.T) {
	reachedDecode := errors.New("reached complete decode")
	format := sourceImageFormat{
		name:   "test",
		decode: func(io.Reader) (image.Image, error) { return nil, reachedDecode },
	}
	for _, test := range []struct {
		width, height int
		want          error
	}{
		{8192, 1, reachedDecode},
		{1, 8192, reachedDecode},
		{8000, 4000, reachedDecode},
		{8193, 1, ErrImageTooLarge},
		{1, 8193, ErrImageTooLarge},
		{8000, 4001, ErrImageTooLarge},
		{int(^uint(0) >> 1), int(^uint(0) >> 1), ErrImageTooLarge},
	} {
		format.config = func(io.Reader) (image.Config, error) {
			return image.Config{Width: test.width, Height: test.height}, nil
		}
		if _, err := format.decodeRGBA(context.Background(), nil, false); !errors.Is(err, test.want) {
			t.Errorf("decode %d×%d = %v, want %v", test.width, test.height, err, test.want)
		}
	}
	format.config = func(io.Reader) (image.Config, error) {
		return image.Config{Width: 1, Height: 1}, nil
	}
	format.decode = func(io.Reader) (image.Image, error) {
		return image.NewRGBA(image.Rect(0, 0, 2, 1)), nil
	}
	if _, err := format.decodeRGBA(context.Background(), nil, false); err == nil {
		t.Error("decoded size disagreeing with the header unexpectedly accepted")
	}
}

type imageSourcePanicPixels struct {
	image.Image
}

func (imageSourcePanicPixels) At(int, int) color.Color { panic("pixel access") }

func TestImageSourceDecodeRecoversPanic(t *testing.T) {
	config := func(io.Reader) (image.Config, error) {
		return image.Config{Width: 1, Height: 1}, nil
	}
	for _, format := range []sourceImageFormat{
		{name: "config", config: func(io.Reader) (image.Config, error) { panic("config") }},
		{name: "decode", config: config, decode: func(io.Reader) (image.Image, error) { panic("decode") }},
		{name: "convert", config: config, decode: func(io.Reader) (image.Image, error) {
			return imageSourcePanicPixels{image.NewGray(image.Rect(0, 0, 1, 1))}, nil
		}},
	} {
		t.Run(format.name, func(t *testing.T) {
			if got, err := format.decodeRGBA(context.Background(), nil, false); got != nil || err == nil {
				t.Errorf("got %v, %v, want nil pixels and error", got, err)
			}
		})
	}
}

// jpegWithOrientation inserts a single TIFF IFD0 Orientation entry into the
// JPEG's APP1 segment. The mutator allows testing malformed tag metadata.
func jpegWithOrientation(data []byte, order binary.ByteOrder, orientation uint16, mutate func([]byte)) []byte {
	header := make([]byte, 26)
	copy(header[:2], "II")
	if order == binary.BigEndian {
		copy(header[:2], "MM")
	}
	order.PutUint16(header[2:4], 42)
	order.PutUint32(header[4:8], 8)
	order.PutUint16(header[8:10], 1)
	order.PutUint16(header[10:12], 0x0112)
	order.PutUint16(header[12:14], 3)
	order.PutUint32(header[14:18], 1)
	order.PutUint16(header[18:20], orientation)
	if mutate != nil {
		mutate(header)
	}

	var out []byte
	out = append(out, data[:2]...)
	out = append(out, 0xff, 0xe1)
	out = binary.BigEndian.AppendUint16(out, uint16(2+6+len(header)))
	out = append(out, "Exif\x00\x00"...)
	out = append(out, header...)
	return append(out, data[2:]...)
}

func TestImageSourceJPEGOrientation(t *testing.T) {
	data := readImageSourceFixture(t, "progressive.jpg")
	original, err := decodeSourceImage(context.Background(), data, false, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Positions in the original 3×2 raster, read in destination row order.
	want := [8][6]int{
		{0, 1, 2, 3, 4, 5},
		{2, 1, 0, 5, 4, 3},
		{5, 4, 3, 2, 1, 0},
		{3, 4, 5, 0, 1, 2},
		{0, 3, 1, 4, 2, 5},
		{3, 0, 4, 1, 5, 2},
		{5, 2, 4, 1, 3, 0},
		{2, 5, 1, 4, 0, 3},
	}
	for i, order := range want {
		direction := uint16(i + 1)
		t.Run(fmt.Sprint(direction), func(t *testing.T) {
			byteOrder := binary.ByteOrder(binary.BigEndian)
			if direction%2 == 0 {
				byteOrder = binary.LittleEndian
			}
			input := jpegWithOrientation(data, byteOrder, direction, nil)
			got, err := decodeSourceImage(context.Background(), input, false, 1)
			if err != nil {
				t.Fatal(err)
			}
			width, height := 3, 2
			if direction >= 5 {
				width, height = 2, 3
			}
			if got.Bounds() != image.Rect(0, 0, width, height) {
				t.Fatalf("bounds = %v, want %dx%d", got.Bounds(), width, height)
			}
			for j, source := range order {
				if g, w := got.RGBAAt(j%width, j/width), original.RGBAAt(source%3, source/3); g != w {
					t.Errorf("pixel %d = %v, want %v (original pixel %d)", j, g, w, source)
				}
			}
			raw, err := decodeSourceImage(context.Background(), input, true, 1)
			if err != nil {
				t.Fatal(err)
			}
			if raw.Bounds() != original.Bounds() || !bytes.Equal(raw.Pix, original.Pix) {
				t.Error("ignoring the embedded orientation changed the decoded pixels")
			}
		})
	}
	for _, test := range []struct {
		name   string
		mutate func([]byte)
	}{
		{"unknown tag", func(header []byte) { header[11] = 0 }},
		{"bad byte order", func(header []byte) { header[0] = 'I' }},
		{"bad TIFF version", func(header []byte) { header[3] = 43 }},
		{"IFD overlaps header", func(header []byte) { header[7] = 2 }},
		{"IFD outside segment", func(header []byte) { binary.BigEndian.PutUint32(header[4:8], 0xffffffff) }},
		{"truncated IFD entries", func(header []byte) { header[9] = 2 }},
		{"wrong value type", func(header []byte) { header[13] = 4 }},
		{"wrong value count", func(header []byte) { header[17] = 2 }},
		{"reserved orientation", func(header []byte) { header[19] = 9 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := jpegWithOrientation(data, binary.BigEndian, 6, test.mutate)
			pixels, err := decodeSourceImage(context.Background(), input, false, 1)
			if err != nil {
				t.Fatal(err)
			}
			if pixels.Bounds() != original.Bounds() || !bytes.Equal(pixels.Pix, original.Pix) {
				t.Errorf("broken or absent EXIF orientation changed the pixels")
			}
		})
	}
}

func TestImageSourceDecodeCanceledRead(t *testing.T) {
	for _, read := range []struct {
		name string
		next func(io.Reader) error
	}{
		{"Read", func(r io.Reader) error { _, err := r.Read(make([]byte, 1)); return err }},
		{"ReadAt", func(r io.Reader) error { _, err := r.(io.ReaderAt).ReadAt(make([]byte, 1), 0); return err }},
		{"ReadByte", func(r io.Reader) error {
			var err error
			for range 4096 {
				if _, err = r.(io.ByteReader).ReadByte(); err != nil {
					break
				}
			}
			return err
		}},
	} {
		t.Run(read.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			format := sourceImageFormat{
				name:   "test",
				config: func(io.Reader) (image.Config, error) { return image.Config{Width: 1, Height: 1}, nil },
				decode: func(r io.Reader) (image.Image, error) {
					if read.name == "ReadByte" {
						if _, err := r.(io.ByteReader).ReadByte(); err != nil {
							t.Errorf("initial byte read: %v", err)
						}
					}
					cancel()
					if err := read.next(r); err != context.Canceled {
						t.Errorf("read after cancellation: got %v, want context.Canceled", err)
					}
					return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil
				},
			}
			pixels, err := format.decodeRGBA(ctx, make([]byte, 4096), false)
			if pixels != nil || err != ctx.Err() {
				t.Fatalf("decode after cancellation: pixels=%v, error=%v", pixels, err)
			}
		})
	}
}

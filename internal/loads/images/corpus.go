// Package images defines the deterministic ADR-045 image-list workloads.
package images

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing/fstest"

	"golang.org/x/image/tiff"
)

const (
	hotImages  = 32
	coldImages = 512
	thumbSize  = 256
	inputLimit = 32 << 20
	largeJPEG  = "6000x4000.jpg"
	largePNG   = "8000x4000.png"
	largeTIFF  = "8000x4000.tiff"
)

type corpus struct {
	files *countedFS
	names []string
}

type countedFS struct {
	fs.FS
	opens atomic.Uint64
}

func (f *countedFS) Open(name string) (fs.File, error) {
	f.opens.Add(1)
	return f.FS.Open(name)
}

func (f *countedFS) Stat(name string) (fs.FileInfo, error) { return fs.Stat(f.FS, name) }

func newCorpus(seed uint64, count int) (*corpus, error) {
	files := make(fstest.MapFS, count)
	names := make([]string, count)
	rng := rand.New(rand.NewPCG(seed, 0))
	img := image.NewRGBA(image.Rect(0, 0, thumbSize, thumbSize))
	encoder := png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: new(pngBuffers)}
	for i := range names {
		// Draw an opaque, asymmetric tiled pattern. Colors and tiles are
		// reproducible, and each source has distinct decoded pixels.
		base := rng.Uint32()
		for y := range thumbSize {
			for x := range thumbSize {
				p := img.PixOffset(x, y)
				img.Pix[p+0] = byte(base) + byte(3*(x/16))
				img.Pix[p+1] = byte(base>>8) + byte(7*(y/16))
				img.Pix[p+2] = byte(base>>16) ^ byte((x/16)*(y/16))
				img.Pix[p+3] = 255
			}
		}
		var data bytes.Buffer
		if err := encoder.Encode(&data, img); err != nil {
			return nil, err
		}
		name := fmt.Sprintf("%03d.png", i)
		names[i] = name
		files[name] = &fstest.MapFile{Data: data.Bytes()}
	}
	return &corpus{files: &countedFS{FS: files}, names: names}, nil
}

type pngBuffers struct{ buffer *png.EncoderBuffer }

func (p *pngBuffers) Get() *png.EncoderBuffer       { return p.buffer }
func (p *pngBuffers) Put(buffer *png.EncoderBuffer) { p.buffer = buffer }

// WriteLargeFixtures generates the oversized fixtures for the separate peak
// memory runs. Generate them in this process and replay them in a new one so
// encoder allocations cannot contribute to the measured process peak.
func WriteLargeFixtures(dir string, seed uint64) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	jpegImage := image.NewRGBA(image.Rect(0, 0, 6000, 4000))
	largePattern(jpegImage.Pix, jpegImage.Stride, jpegImage.Bounds(), seed, 4)
	if err := writeFixture(dir, largeJPEG, func(w io.Writer) error {
		return jpeg.Encode(w, jpegImage, &jpeg.Options{Quality: 85})
	}); err != nil {
		return err
	}

	image16 := image.NewRGBA64(image.Rect(0, 0, 8000, 4000))
	largePattern(image16.Pix, image16.Stride, image16.Bounds(), seed, 8)
	if err := writeFixture(dir, largePNG, func(w io.Writer) error {
		encoder := png.Encoder{CompressionLevel: png.BestSpeed}
		return encoder.Encode(w, image16)
	}); err != nil {
		return err
	}
	return writeFixture(dir, largeTIFF, func(w io.Writer) error {
		return tiff.Encode(w, image16, &tiff.Options{Compression: tiff.Deflate})
	})
}

func largePattern(pix []byte, stride int, bounds image.Rectangle, seed uint64, pixelBytes int) {
	for y := range bounds.Dy() {
		for x := range bounds.Dx() {
			p := y*stride + x*pixelBytes
			r := byte(seed) + byte(x/32)
			g := byte(seed>>8) + byte(y/32)
			b := byte(x/32) ^ byte(y/32)
			if pixelBytes == 4 {
				pix[p+0], pix[p+1], pix[p+2], pix[p+3] = r, g, b, 255
			} else {
				pix[p+0], pix[p+1] = r, r^0x91
				pix[p+2], pix[p+3] = g, g^0x34
				pix[p+4], pix[p+5] = b, b^0x5a
				pix[p+6], pix[p+7] = 255, 255
			}
		}
	}
}

func writeFixture(dir, name string, encode func(io.Writer) error) error {
	var data bytes.Buffer
	if err := encode(&data); err != nil {
		return err
	}
	if data.Len() > inputLimit {
		return fmt.Errorf("%s: %d bytes exceed %d-byte input limit", name, data.Len(), inputLimit)
	}
	return os.WriteFile(filepath.Join(dir, name), data.Bytes(), 0o644)
}

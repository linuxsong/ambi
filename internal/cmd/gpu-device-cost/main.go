//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

// Command gpu-device-cost measures the cost of keeping independent GPU
// devices alive for ADR-040's per-window device model.
package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"image"
	"io"
	"os"
	"runtime"
	"strconv"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
	"github.com/linuxsong/ambi/internal/scene"
)

func main() {
	devices := flag.Int("devices", 4, "number of independent GPU devices to keep alive")
	flag.Parse()
	if *devices < 1 || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := measureDevices(os.Stdout, *devices); err != nil {
		fmt.Fprintln(os.Stderr, "gpu-device-cost:", err)
		os.Exit(1)
	}
}

func measureDevices(out io.Writer, count int) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	lib, err := wgpunative.Load()
	if err != nil {
		return err
	}
	sc, raster := sampleScene()
	readResidentBytes, closeCounter, err := residentCounter()
	if err != nil {
		return err
	}
	defer closeCounter()
	previous, err := readResidentBytes()
	if err != nil {
		return err
	}

	var contexts []*gpu.Context
	defer func() {
		for i := len(contexts) - 1; i >= 0; i-- {
			contexts[i].Close()
		}
	}()
	csvOut := csv.NewWriter(out)
	if err := csvOut.WriteAll([][]string{
		{"devices", "adapter", "create_ms", "first_draw_ms", "rss_bytes", "rss_delta_bytes"},
		{"0", "", "", "", strconv.FormatInt(previous, 10), ""},
	}); err != nil {
		return err
	}

	for i := range count {
		index := i + 1
		start := time.Now()
		dev, err := wgpunative.Open(lib, nil)
		if err != nil {
			return fmt.Errorf("device %d: %w", index, err)
		}
		ctx, err := gpu.NewContext(dev)
		if err != nil {
			return fmt.Errorf("device %d context: %w", index, err)
		}
		created := time.Now()
		contexts = append(contexts, ctx)
		if _, err := ctx.RenderImage(&sc, raster); err != nil {
			return fmt.Errorf("device %d offscreen draw: %w", index, err)
		}
		drawTime := time.Since(created)
		rss, err := readResidentBytes()
		if err != nil {
			return fmt.Errorf("device %d resident memory: %w", index, err)
		}
		if err := csvOut.Write([]string{
			strconv.Itoa(index), ctx.Adapter().Name, millis(created.Sub(start)), millis(drawTime),
			strconv.FormatInt(rss, 10), strconv.FormatInt(rss-previous, 10),
		}); err != nil {
			return err
		}
		csvOut.Flush()
		if err := csvOut.Error(); err != nil {
			return err
		}
		previous = rss
	}
	return nil
}

func millis(d time.Duration) string {
	return strconv.FormatFloat(float64(d)/float64(time.Millisecond), 'f', 3, 64)
}

// A fixed opaque mask exercises the real atlas upload without depending on
// installed fonts. Readback waits for the first draw to finish.
type glyphMask struct{ pixels *image.Alpha }

func (m glyphMask) RasterizeGlyph(scene.GlyphKey) (*image.Alpha, int, int, bool) {
	return m.pixels, 0, -m.pixels.Rect.Dy(), true
}

func sampleScene() (scene.Scene, glyphMask) {
	const size = 64
	var sc scene.Scene
	white := scene.Color{R: 1, G: 1, B: 1, A: 1}
	sc.Reset(size, size, scene.Color{A: 1})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 16, H: 16}, Fill: white})
	sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 1, Size: 8}, X: 24, Y: 16, Color: white})
	mask := image.NewAlpha(image.Rect(0, 0, 8, 8))
	for i := range mask.Pix {
		mask.Pix[i] = 0xff
	}
	return sc, glyphMask{pixels: mask}
}

package chart

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/internal/uibridge"
	"github.com/linuxsong/ambi/ui"
)

func TestChartNineGridColdScrollBaselineSHA256(t *testing.T) {
	// Verifies initial render and incremental cold-expose scroll steps across a 3x3
	// 1000-point gradient area dashboard (Scale=2) against the frozen v0.1.0-alpha.3
	// (1c15c5f) baseline.
	const wantColdScrollRGBASHA256 = "cc6c056bb61de6a4ee27b50a7898da7e8e0168761cb9090ceaff168b74a93769"

	newDash := func() (*ui.Headless, *host) {
		v := &host{mk: func() ui.Element {
			return ui.Div().ID("scroll").Column().Width(1160).Height(520).OverflowYScroll().
				Child(makeDashGrid(3, 3, 1000, 0, true)).
				Child(ui.Div().Height(260).Shrink(0))
		}}
		w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 1200, Height: 560, Scale: 2})
		t.Cleanup(w.Close)
		return w, v
	}

	wEn, _ := newDash()
	wDis, _ := newDash()
	uibridge.SetWindowDerivedCacheEnabled(wDis, false)
	wDis.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })

	checkGPU, gpuSkipErr := probeChartGPU(t, wEn)
	var rgbaHash = sha256.New()
	recordFrame := func(label string, stepIdx int) {
		t.Helper()
		if !checkGPU {
			return
		}
		assertChartScreenshotsEqual(t, label, wEn, wDis)
		img, err := wEn.Screenshot()
		if err != nil {
			t.Fatalf("%s screenshot failed: %v", label, err)
		}
		var hdr [12]byte
		binary.LittleEndian.PutUint32(hdr[0:4], uint32(stepIdx))
		binary.LittleEndian.PutUint32(hdr[4:8], uint32(int32(img.Rect.Dx())))
		binary.LittleEndian.PutUint32(hdr[8:12], uint32(int32(img.Rect.Dy())))
		rgbaHash.Write(hdr[:])
		w, h := img.Rect.Dx(), img.Rect.Dy()
		for y := range h {
			off := y * img.Stride
			rgbaHash.Write(img.Pix[off : off+w*4])
		}
	}

	rastersPrev := wEn.PathRasterizations()
	if rastersPrev == 0 {
		t.Fatal("expected initial 3x3 dashboard render to rasterize paths")
	}
	recordFrame("cold_init", 0)

	// Scroll downward in 5 steps of 44 logical px (88 physical px each) to expose
	// previously offscreen cold bottom-row tiles in increments.
	steps := []float32{44, 44, 44, 44, 44}
	totalColdDelta := 0
	for i, dy := range steps {
		if err := wEn.Scroll("root/scroll", dy); err != nil {
			t.Fatalf("step %d wEn scroll failed: %v", i+1, err)
		}
		if err := wDis.Scroll("root/scroll", dy); err != nil {
			t.Fatalf("step %d wDis scroll failed: %v", i+1, err)
		}
		curRasters := wEn.PathRasterizations()
		if curRasters < rastersPrev {
			t.Fatalf("step %d PathRasterizations regressed: %d -> %d", i+1, rastersPrev, curRasters)
		}
		totalColdDelta += curRasters - rastersPrev
		rastersPrev = curRasters
		recordFrame(fmt.Sprintf("cold_step_%d", i+1), i+1)
	}
	if totalColdDelta == 0 {
		t.Fatal("expected downward scroll to expose and rasterize cold bottom-row tiles")
	}

	t.Run("gpu_baseline_rgba", func(t *testing.T) {
		if !checkGPU {
			t.Skipf("GPU offscreen RGBA digest skipped (no renderer available): %v", gpuSkipErr)
		}
		got := hex.EncodeToString(rgbaHash.Sum(nil))
		if got != wantColdScrollRGBASHA256 {
			t.Fatalf("nine-grid cold-scroll GPU RGBA SHA-256 = %s, want %s", got, wantColdScrollRGBASHA256)
		}
	})
}

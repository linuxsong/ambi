package chart

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/uibridge"
	"github.com/linuxsong/ambi/ui"
)

type bareChartHost struct {
	mk func() ui.Element
}

func (h *bareChartHost) Render(cx *ui.Cx) ui.Element {
	var root ui.Element
	return ui.Div().ID("root").Column().SizeFull().Child(ui.Observe(func(*ui.Cx) ui.Element {
		if root == nil {
			root = h.mk()
		}
		return root
	}))
}

func makeDenseMonotoneGrid2016() ui.Element {
	const n = 2016
	ts := times(time.UnixMilli(1750000000000), 5*time.Minute, n)
	grid := ui.Div().Column().Width(1200).Shrink(0)
	for row := range 3 {
		lineRow := ui.Div().Row().Width(1200).Height(270).Shrink(0)
		for col := range 3 {
			p := row*3 + col
			var series [3]*Series
			for s := range 3 {
				vals := make([]float64, n)
				for i := range n {
					k := i + 17*p + 79*s
					if k%173 == 0 {
						vals[i] = float64(100 + k%29)
					} else if k%5 == 0 {
						vals[i] = float64((43*k+7*(k/11))%13) / 4.0
					}
				}
				series[s] = S(fmt.Sprintf("s%d", s), vals)
			}
			ch := Line(fmt.Sprintf("m%d", p), series[0], series[1], series[2]).
				XTime(ts).Curve(Monotone).YFromZero().Height(208)
			lineRow.Child(ui.Div().Width(400).Height(270).Padding(12).Shrink(0).Child(ch))
		}
		grid.Child(lineRow)
	}
	return grid
}

func TestChartNineGridColdScrollBaselineSHA256(t *testing.T) {
	t.Run("area_dashboard_6frames", func(t *testing.T) {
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
		rgbaHash := sha256.New()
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
	})

	t.Run("monotone_2016_33frames", func(t *testing.T) {
		// 3x3 2,016-point 27 Monotone-series dashboard (208px chart height inside 400x270 cells,
		// 1200x680 Scale=2 window, 634px scroll viewport, 32 steps x 4px = 33 frames / 107,712,000 RGBA px).
		const (
			wantFrames       = 33
			wantTotalRGBAPx  = 33 * 2400 * 1360
			wantBoundsHits   = uint64(32 * 27)
			wantKeyHits      = uint64(32 * 27)
			wantInitRasters  = 1157
			want33RGBASHA256 = "ff3591b25654c0ab32b6efc6ea90a4a728ff8f4816c3b7676c38987c767f2806"
		)
		wantStepDeltas := []int{
			0, 0, 0, 96, 0, 0, 0, 0, 0, 0, 0, 96, 0, 0, 0, 0,
			0, 0, 0, 99, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		}

		v := &bareChartHost{mk: func() ui.Element {
			return ui.Div().Column().Width(1200).Height(680).
				Child(ui.Div().ID("scroll").Column().Width(1200).Height(634).OverflowYScroll().
					Child(makeDenseMonotoneGrid2016()))
		}}
		w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 1200, Height: 680, Scale: 2})
		t.Cleanup(w.Close)

		checkGPU, gpuSkipErr := probeChartGPU(t, w)
		rgbaHash := sha256.New()
		totalPixels := 0
		captureFrame := func(frameIdx int) {
			t.Helper()
			if !checkGPU {
				return
			}
			img, err := w.Screenshot()
			if err != nil {
				t.Fatalf("frame %d screenshot failed: %v", frameIdx, err)
			}
			fw, fh := img.Rect.Dx(), img.Rect.Dy()
			if fw != 2400 || fh != 1360 {
				t.Fatalf("frame %d size = %dx%d, want 2400x1360", frameIdx, fw, fh)
			}
			var hdr [12]byte
			binary.LittleEndian.PutUint32(hdr[0:4], uint32(frameIdx))
			binary.LittleEndian.PutUint32(hdr[4:8], uint32(int32(fw)))
			binary.LittleEndian.PutUint32(hdr[8:12], uint32(int32(fh)))
			rgbaHash.Write(hdr[:])
			for y := range fh {
				off := y * img.Stride
				rgbaHash.Write(img.Pix[off : off+fw*4])
			}
			totalPixels += fw * fh
		}

		initRasters := w.PathRasterizations()
		if initRasters != wantInitRasters {
			t.Fatalf("monotone initRasters = %d, want %d", initRasters, wantInitRasters)
		}
		captureFrame(0)

		stBefore := uibridge.WindowDerivedCacheStats(w)
		stepDeltas := make([]int, 32)
		prevRasters := initRasters
		for step := range 32 {
			if err := w.Scroll("root/scroll", 4); err != nil {
				t.Fatalf("step %d scroll failed: %v", step+1, err)
			}
			cur := w.PathRasterizations()
			stepDeltas[step] = cur - prevRasters
			prevRasters = cur
			captureFrame(step + 1)
		}
		stAfter := uibridge.WindowDerivedCacheStats(w)

		if gotBH := stAfter.BoundsHits - stBefore.BoundsHits; gotBH != wantBoundsHits {
			t.Fatalf("BoundsHits delta = %d, want %d", gotBH, wantBoundsHits)
		}
		if gotKH := stAfter.KeyHits - stBefore.KeyHits; gotKH != wantKeyHits {
			t.Fatalf("KeyHits delta = %d, want %d", gotKH, wantKeyHits)
		}
		if stAfter.PathOutlines != stBefore.PathOutlines {
			t.Fatalf("scroll built new path outlines: %d -> %d", stBefore.PathOutlines, stAfter.PathOutlines)
		}
		if !slices.Equal(stepDeltas, wantStepDeltas) {
			t.Fatalf("monotone cold raster deltas = %v, want %v", stepDeltas, wantStepDeltas)
		}

		t.Run("gpu_baseline_rgba_33frames", func(t *testing.T) {
			if !checkGPU {
				t.Skipf("GPU 33-frame offscreen RGBA digest skipped (no renderer available): %v", gpuSkipErr)
			}
			if totalPixels != wantTotalRGBAPx {
				t.Fatalf("total GPU RGBA pixels = %d, want %d (%d frames)", totalPixels, wantTotalRGBAPx, wantFrames)
			}
			got := hex.EncodeToString(rgbaHash.Sum(nil))
			if got != want33RGBASHA256 {
				t.Fatalf("monotone 33-frame GPU RGBA SHA-256 = %s, want %s", got, want33RGBASHA256)
			}
		})
	})
}

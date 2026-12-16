package chart

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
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

const (
	denseGridPts        = 2016
	denseGridWinW       = 1200
	denseGridWinH       = 680
	denseGridScale      = 2
	denseGridScrollH    = 634
	denseGridScrollStep = 4
	denseGridScrollCnt  = 32
)

var denseMonotoneUTCTicks = []time.Time{
	time.Date(2025, 6, 17, 0, 0, 0, 0, time.UTC),
	time.Date(2025, 6, 19, 0, 0, 0, 0, time.UTC),
	time.Date(2025, 6, 21, 0, 0, 0, 0, time.UTC),
}

func formatDenseMonotoneUTCTick(t time.Time) string {
	u := t.In(time.UTC)
	if u.Hour() == 0 && u.Minute() == 0 && u.Second() == 0 {
		return u.Format("01-02")
	}
	return u.Format("15:04")
}

func buildDenseMonotoneSeries2016() ([]time.Time, [9][3][]float64) {
	ts := times(time.UnixMilli(1750000000000).UTC(), 5*time.Minute, denseGridPts)
	var data [9][3][]float64
	for p := range 9 {
		for s := range 3 {
			vals := make([]float64, denseGridPts)
			for i := range denseGridPts {
				k := i + 17*p + 79*s
				if k%173 == 0 {
					vals[i] = float64(100 + k%29)
				} else if k%5 == 0 {
					vals[i] = float64((43*k+7*(k/11))%13) / 4.0
				}
			}
			data[p][s] = vals
		}
	}
	return ts, data
}

func denseMonotoneInputSHA256() string {
	ts, data := buildDenseMonotoneSeries2016()
	h := sha256.New()
	var buf [32]byte
	binary.LittleEndian.PutUint32(buf[0:4], denseGridPts)
	binary.LittleEndian.PutUint32(buf[4:8], denseGridWinW)
	binary.LittleEndian.PutUint32(buf[8:12], denseGridWinH)
	binary.LittleEndian.PutUint32(buf[12:16], denseGridScale)
	binary.LittleEndian.PutUint32(buf[16:20], denseGridScrollH)
	binary.LittleEndian.PutUint32(buf[20:24], denseGridScrollCnt)
	binary.LittleEndian.PutUint64(buf[24:32], math.Float64bits(denseGridScrollStep))
	h.Write(buf[:])
	for _, t := range ts {
		var tb [8]byte
		binary.LittleEndian.PutUint64(tb[:], uint64(t.UnixMilli()))
		h.Write(tb[:])
	}
	for _, tk := range denseMonotoneUTCTicks {
		var tb [8]byte
		binary.LittleEndian.PutUint64(tb[:], uint64(tk.UnixMilli()))
		h.Write(tb[:])
		lbl := formatDenseMonotoneUTCTick(tk)
		binary.LittleEndian.PutUint32(tb[0:4], uint32(len(lbl)))
		h.Write(tb[0:4])
		h.Write([]byte(lbl))
	}
	for p := range 9 {
		for s := range 3 {
			for _, v := range data[p][s] {
				var fb [8]byte
				binary.LittleEndian.PutUint64(fb[:], math.Float64bits(v))
				h.Write(fb[:])
			}
		}
	}
	for step := range denseGridScrollCnt {
		var sb [8]byte
		binary.LittleEndian.PutUint32(sb[0:4], uint32(step))
		binary.LittleEndian.PutUint32(sb[4:8], math.Float32bits(denseGridScrollStep))
		h.Write(sb[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func makeDenseMonotoneGrid2016() ui.Element {
	ts, data := buildDenseMonotoneSeries2016()
	grid := ui.Div().Column().Width(denseGridWinW).Shrink(0)
	for row := range 3 {
		lineRow := ui.Div().Row().Width(denseGridWinW).Height(270).Shrink(0)
		for col := range 3 {
			p := row*3 + col
			var series [3]*Series
			for s := range 3 {
				series[s] = S(fmt.Sprintf("s%d", s), data[p][s])
			}
			// Pin UTC ticks and formatter explicitly so GPU RGBA output is identical across host timezones.
			ch := XY(fmt.Sprintf("m%d", p)).
				XTime(ts).XTimeFormat(formatDenseMonotoneUTCTick).Curve(Monotone).YFromZero().Height(208).
				Layers(
					Grid().Y(),
					AxisLeft(),
					AxisBottom().TickTimes(denseMonotoneUTCTicks...).TimeFormat(formatDenseMonotoneUTCTick).Rule(),
					Lines(series[0], series[1], series[2]),
					Highlight(),
					Tooltip(),
				)
			lineRow.Child(ui.Div().Width(400).Height(270).Padding(12).Shrink(0).Child(ch))
		}
		grid.Child(lineRow)
	}
	return grid
}

func makeDenseMonotoneRoot2016() ui.Element {
	return ui.Div().Column().Width(denseGridWinW).Height(denseGridWinH).
		Child(ui.Div().ID("scroll").Column().Width(denseGridWinW).Height(denseGridScrollH).OverflowYScroll().
			Child(makeDenseMonotoneGrid2016()))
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
		//
		// Note on tile exposure step numbers vs baseline shell prototype:
		//   - Baseline prototype: step 1 (+96 tiles), step 9 (+99 dense bottom-band tiles) = 195 total new tiles.
		//   - Current repo:       step 4 (+96 tiles), step 12 (+96 tiles), step 20 (+99 dense bottom-band tiles) = 291 total new tiles.
		// Both share the 8-step = 64 physical px (1 TileSize) period at 2x Scale (4 logical px/step = 8 physical px/step).
		// Because the bare scroll container places row-2 charts at logical Y [552, 760) inside the 634px viewport
		// (~24 physical px = 3 steps shifted vs the baseline shell), row-2 tile boundaries shift forward
		// by 3 steps and include one extra 96-tile intermediate row (step 12), with step 9 mapping to step 20.
		// Do not equate Scroll32 total wall time directly across tracks; use A/B runs on this same generator.
		const (
			wantFrames       = 33
			wantTotalRGBAPx  = 33 * 2400 * 1360
			wantBoundsHits   = uint64(32 * 27)
			wantKeyHits      = uint64(32 * 27)
			wantInitRasters  = 1157
			wantInputSHA256  = "0b64ad995370815cab4e8adecf8a60fe9b172c16224d5c938d2efbb171eab69e"
			want33RGBASHA256 = "945ac6a318476bff71424f6bb86ed376939609a64cd52a458fac0a6fe4952ee0"
		)
		if gotIn := denseMonotoneInputSHA256(); gotIn != wantInputSHA256 {
			t.Fatalf("monotone input SHA-256 = %s, want %s", gotIn, wantInputSHA256)
		}
		wantStepDeltas := []int{
			0, 0, 0, 96, 0, 0, 0, 0, 0, 0, 0, 96, 0, 0, 0, 0,
			0, 0, 0, 99, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		}

		v := &bareChartHost{mk: makeDenseMonotoneRoot2016}
		w := ui.NewHeadless(v, ui.HeadlessOptions{Width: denseGridWinW, Height: denseGridWinH, Scale: denseGridScale})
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
		stepDeltas := make([]int, denseGridScrollCnt)
		prevRasters := initRasters
		for step := range denseGridScrollCnt {
			if err := w.Scroll("root/scroll", denseGridScrollStep); err != nil {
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

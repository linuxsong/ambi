//go:build windows && (amd64 || arm64)

package gpu

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/d3d11native"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/win32"
	"github.com/linuxsong/ambi/internal/scene"
)

type recordedPresentFrame struct {
	submitID uint64
	signalAt time.Time
	submitAt time.Time
}

type convertedPresentSample struct {
	raw     d3d11native.RawPresentFeedback
	fb      platform.PresentationFeedback
	now     time.Time
	timing  win32.DWMTiming
	dwmOK   bool
	vblankT time.Time
	vbOK    bool
}

func TestD3D11PresentationFeedbackEndToEnd(t *testing.T) {
	win, target := newWin32Window(t, 128, 96)
	rawDev := openD3D11TestDevice(t)
	assertNoForbiddenPreSwapchainDLLs(t, "after Open")

	clock := win32.NewSystemQPCClock()
	var (
		mu      sync.Mutex
		frames  = make(map[uint64]recordedPresentFrame)
		samples []convertedPresentSample
		lastSeq uint32
		haveSeq bool
	)
	binder := d3d11native.NewPresentationBinder(func(raw d3d11native.RawPresentFeedback) {
		now := time.Now()
		timing, dwmOK := win32.QueryDWMTiming()
		fb := clock.ConvertPresentFeedback(now, raw.SubmitID, raw.SyncQPC, raw.QPCNow, raw.Disjoint, timing)
		var vbT time.Time
		var vbOK bool
		if dwmOK && timing.QPCVBlank > 0 {
			vbT, vbOK = clock.ConvertVBlank(now, timing)
		}
		mu.Lock()
		samples = append(samples, convertedPresentSample{
			raw:     raw,
			fb:      fb,
			now:     now,
			timing:  timing,
			dwmOK:   dwmOK,
			vblankT: vbT,
			vbOK:    vbOK,
		})
		mu.Unlock()
	})
	target.Binder = binder

	ctx, err := NewContext(rawDev)
	if err != nil {
		t.Fatalf("NewContext: %v", err)
	}
	t.Cleanup(ctx.Close)

	surf, err := ctx.NewSurface(target)
	if err != nil {
		t.Fatalf("NewSurface: %v", err)
	}
	t.Cleanup(surf.Close)
	assertNoForbiddenPreSwapchainDLLs(t, "after CreateSurface")

	gpuSwapchainEverCreated.Store(true)
	if err := surf.Configure(128, 96); err != nil {
		t.Fatalf("Configure(128x96): %v", err)
	}
	assertNoForbiddenPostSwapchainDLLs(t)

	raster := newFakeRaster()
	raster.solid(1, 8, 8, 255)
	var sc scene.Scene
	start := time.Now()
	var nextID uint64
	presented := 0

	renderBatch := func(w, h, count int) {
		t.Helper()
		for i := range count {
			sc.Reset(w, h, black)
			sc.AddQuad(scene.Quad{
				Bounds: scene.Rect{X: float32(4 + i%20), Y: 4, W: 32, H: 20},
				Fill:   red,
				Radii:  scene.UniformRadii(4),
			})
			sc.AddGlyph(scene.Glyph{Key: key(1), X: 10, Y: 30, Color: white})
			nextID++
			id := nextID
			signalAt := time.Now()
			surf.SetNextFrame(id)
			submitAt := time.Now()
			mu.Lock()
			frames[id] = recordedPresentFrame{submitID: id, signalAt: signalAt, submitAt: submitAt}
			mu.Unlock()
			switch err := surf.Render(&sc, raster); {
			case err == nil:
				presented++
			case errors.Is(err, ErrSkipped), errors.Is(err, ErrOccluded):
				mu.Lock()
				delete(frames, id)
				mu.Unlock()
			default:
				t.Fatalf("Render(%dx%d, frame=%d): %v", w, h, id, err)
			}
			win.pump()
		}
	}

	renderBatch(128, 96, 60)
	win.resize(192, 144)
	if err := surf.Configure(192, 144); err != nil {
		t.Fatalf("Configure(192x144): %v", err)
	}
	renderBatch(192, 144, 10)

	// Drain trailing frame feedback without presenting another frame.
	rawDev.PollPresentFeedback(surf.nativeHandle())
	time.Sleep(30 * time.Millisecond)
	rawDev.PollPresentFeedback(surf.nativeHandle())
	assertNoForbiddenPostSwapchainDLLs(t)

	if presented == 0 {
		t.Fatal("expected at least one presented frame")
	}

	mu.Lock()
	gotSamples := append([]convertedPresentSample(nil), samples...)
	frameCopy := make(map[uint64]recordedPresentFrame, len(frames))
	maps.Copy(frameCopy, frames)
	mu.Unlock()

	// Build an in-memory frames.csv matching profile-summary summarizeFeedback
	// columns (frame, presented, t_ms, glass_ms, queue_ms, no_feedback).
	var csvBuf bytes.Buffer
	cw := csv.NewWriter(&csvBuf)
	if err := cw.Write([]string{"frame", "presented", "t_ms", "glass_ms", "queue_ms", "no_feedback"}); err != nil {
		t.Fatalf("csv header: %v", err)
	}
	byID := make(map[uint64]convertedPresentSample, len(gotSamples))
	validCount, disjointCount, dwmOKCount, vbOKCount := 0, 0, 0, 0
	for _, s := range gotSamples {
		if s.dwmOK {
			dwmOKCount++
		}
		if s.vbOK {
			vbOKCount++
			diff := s.vblankT.Sub(s.now)
			if diff < -10*time.Second || diff > time.Second {
				t.Fatalf("DWMTiming.QPCVBlank out of same-domain bounds: diff=%v", diff)
			}
		}
		if s.raw.Disjoint {
			disjointCount++
			if s.raw.SyncQPC != 0 {
				t.Fatalf("disjoint sample carried non-zero SyncQPC: %+v", s.raw)
			}
			if !s.fb.PresentedAt.IsZero() {
				t.Fatalf("disjoint sample fabricated PresentedAt: %+v", s.fb)
			}
		} else {
			if s.raw.SyncQPC <= 0 || s.raw.QPCNow <= 0 {
				t.Fatalf("valid sample carried non-positive QPC: %+v", s.raw)
			}
			if haveSeq && int32(s.raw.PresentCount-lastSeq) <= 0 {
				t.Fatalf("PresentCount not strictly increasing: prev=%d cur=%d", lastSeq, s.raw.PresentCount)
			}
			lastSeq = s.raw.PresentCount
			haveSeq = true
			if s.fb.PresentedAt.IsZero() {
				// Honest rejection when clock conversion fails is still allowed; never fabricate.
				disjointCount++
			} else {
				validCount++
			}
		}
		byID[s.raw.SubmitID] = s
	}

	var validGlass, validQueue []float64
	noFeedbackRows := 0
	for id := uint64(1); id <= nextID; id++ {
		rec, ok := frameCopy[id]
		if !ok {
			continue
		}
		tMS := float64(rec.submitAt.Sub(start).Microseconds()) / 1000.0
		s, settled := byID[id]
		if !settled || s.fb.PresentedAt.IsZero() {
			noFeedbackRows++
			if err := cw.Write([]string{
				strconv.FormatUint(id, 10), "1", fmt.Sprintf("%.3f", tMS), "", "", "1",
			}); err != nil {
				t.Fatalf("csv write no_feedback row: %v", err)
			}
			continue
		}
		glassMS := float64(s.fb.PresentedAt.Sub(rec.signalAt).Microseconds()) / 1000.0
		queueMS := float64(s.fb.PresentedAt.Sub(rec.submitAt).Microseconds()) / 1000.0
		if math.IsNaN(glassMS) || math.IsInf(glassMS, 0) || math.IsNaN(queueMS) || math.IsInf(queueMS, 0) {
			t.Fatalf("non-finite timing for frame %d: glass=%v queue=%v", id, glassMS, queueMS)
		}
		if glassMS < 0 {
			// A hardware SyncQPCTime rounded across a sub-ms bracket must not fabricate
			// wildly negative glass latency; keep honest tolerance <= 1 ms.
			if glassMS < -1.0 {
				t.Fatalf("invalid negative glass_ms %.3f for frame %d", glassMS, id)
			}
			glassMS = 0
		}
		if queueMS < 0 {
			if queueMS < -1.0 {
				t.Fatalf("invalid negative queue_ms %.3f for frame %d", queueMS, id)
			}
			queueMS = 0
		}
		validGlass = append(validGlass, glassMS)
		validQueue = append(validQueue, queueMS)
		if err := cw.Write([]string{
			strconv.FormatUint(id, 10), "1", fmt.Sprintf("%.3f", tMS),
			fmt.Sprintf("%.3f", glassMS), fmt.Sprintf("%.3f", queueMS), "0",
		}); err != nil {
			t.Fatalf("csv write valid row: %v", err)
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		t.Fatalf("csv flush: %v", err)
	}

	// Re-parse frames.csv strictly following profile-summary's summarizeFeedback contract.
	rows, err := csv.NewReader(&csvBuf).ReadAll()
	if err != nil {
		t.Fatalf("csv readback: %v", err)
	}
	parsedPresented, parsedValid, parsedNoFB := 0, 0, 0
	for _, row := range rows[1:] {
		if row[1] != "1" {
			continue
		}
		parsedPresented++
		if row[5] == "1" {
			parsedNoFB++
			if row[3] != "" || row[4] != "" {
				t.Fatalf("no_feedback row carried timing columns: %v", row)
			}
			continue
		}
		if row[5] != "0" {
			t.Fatalf("unexpected no_feedback flag %q", row[5])
		}
		gv, err := strconv.ParseFloat(row[3], 64)
		if err != nil || gv < 0 {
			t.Fatalf("invalid glass_ms %q (err=%v)", row[3], err)
		}
		qv, err := strconv.ParseFloat(row[4], 64)
		if err != nil || qv < 0 {
			t.Fatalf("invalid queue_ms %q (err=%v)", row[4], err)
		}
		parsedValid++
	}
	if parsedPresented != presented || parsedValid != validCount || parsedNoFB != noFeedbackRows {
		t.Fatalf("csv summary mismatch: presented=%d/%d valid=%d/%d no_feedback=%d/%d",
			parsedPresented, presented, parsedValid, validCount, parsedNoFB, noFeedbackRows)
	}

	var dwmSummary string
	if timing, ok := win32.QueryDWMTiming(); ok {
		dwmSummary = fmt.Sprintf("refresh=%v qpcVBlank=%d qpcFreq=%d", timing.RefreshInterval, timing.QPCVBlank, timing.QPCFreq)
	} else {
		dwmSummary = "unavailable"
	}
	var glassStat, queueStat string
	if len(validGlass) > 0 {
		slices.Sort(validGlass)
		slices.Sort(validQueue)
		p := func(vals []float64, pct float64) float64 {
			idx := int(math.Ceil(pct/100*float64(len(vals)))) - 1
			idx = max(idx, 0)
			idx = min(idx, len(vals)-1)
			return vals[idx]
		}
		glassStat = fmt.Sprintf("p50=%.3fms p95=%.3fms max=%.3fms", p(validGlass, 50), p(validGlass, 95), validGlass[len(validGlass)-1])
		queueStat = fmt.Sprintf("p50=%.3fms p95=%.3fms max=%.3fms", p(validQueue, 50), p(validQueue, 95), validQueue[len(validQueue)-1])
	} else {
		glassStat = "none"
		queueStat = "none"
	}
	t.Logf("D3D11 presentation calibration: presented=%d settled=%d valid=%d disjoint=%d no_feedback=%d dwmOK=%d vblankOK=%d glass={%s} queue={%s} dwm={%s} format=%v",
		presented, len(gotSamples), validCount, disjointCount, noFeedbackRows, dwmOKCount, vbOKCount, glassStat, queueStat, dwmSummary, surf.Format())
}

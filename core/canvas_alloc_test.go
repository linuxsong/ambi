//go:build !ambi_dev && !race

package core

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestAnimationTimeCanvasZeroAllocs(t *testing.T) {
	var last time.Time
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                160,
		Height:               120,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
		Root: Canvas(func(p *Painter) {
			last = AnimationTime(p)
			p.FillRect(2, 2, 20, 20, RGB(0x336699))
		}).Style(NewStyle().Width(80).Height(80).Build()),
	})
	defer hc.Close()

	// Warm double-buffered scenes and subscription buffers.
	for range 3 {
		hc.Advance(16 * time.Millisecond)
		hc.Frame()
	}

	rendersBefore := hc.Counters().Renders
	layoutsBefore := hc.Counters().Layouts
	paintsBefore := hc.Counters().Paints

	allocs := testing.AllocsPerRun(50, func() {
		hc.Advance(16 * time.Millisecond)
		hc.Frame()
	})
	if allocs != 0 {
		t.Fatalf("AnimationTime Canvas frame allocated %v allocs/op, want 0", allocs)
	}
	if hc.Counters().Renders != rendersBefore {
		t.Fatalf("Renders incremented during paint-only AnimationTime frame: %d -> %d", rendersBefore, hc.Counters().Renders)
	}
	if hc.Counters().Layouts != layoutsBefore {
		t.Fatalf("Layouts incremented during paint-only AnimationTime frame: %d -> %d", layoutsBefore, hc.Counters().Layouts)
	}
	if hc.Counters().Paints <= paintsBefore || last.IsZero() {
		t.Fatalf("AnimationTime Canvas did not repaint: paints %d -> %d last=%v", paintsBefore, hc.Counters().Paints, last)
	}
}

func TestImageBufferFourWindowUpdateZeroAllocs(t *testing.T) {
	// 4 windows share the same App on this test goroutine (sameThread == true).
	// Warm once with buf.Update(nil) before measuring AllocsPerRun to eliminate cold-start noise.
	app := NewApp()
	buf := NewImageBuffer(makeTestRGBA(4, 4, 1))
	wins := make([]*headlessCore, 4)
	for i := range wins {
		wins[i] = newTestHeadless(t, corebridge.HeadlessConfig{
			App:                  app,
			Width:                80,
			Height:               80,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Canvas(func(p *Painter) {
				p.DrawImageBuffer(buf, Rect{Width: 20, Height: 20})
			}).Style(NewStyle().Width(40).Height(40).Build()),
		})
	}
	defer func() {
		for _, hc := range wins {
			hc.Close()
		}
		app.closeApp()
	}()

	if got := buf.subCount(); got != 4 {
		t.Fatalf("buf.subCount() = %d, want 4", got)
	}
	buf.Update(nil) // warmup
	allocs4 := testing.AllocsPerRun(50, func() {
		buf.Update(nil)
	})
	if allocs4 != 0 {
		t.Fatalf("4-window ImageBuffer.Update(nil) allocated %v allocs/op, want 0", allocs4)
	}

	// 5th window spills stackSubs [4] -> heapSubs (>= 1 allocs/op).
	win5 := newTestHeadless(t, corebridge.HeadlessConfig{
		App:                  app,
		Width:                80,
		Height:               80,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
		Root: Canvas(func(p *Painter) {
			p.DrawImageBuffer(buf, Rect{Width: 20, Height: 20})
		}).Style(NewStyle().Width(40).Height(40).Build()),
	})
	defer win5.Close()
	if got := buf.subCount(); got != 5 {
		t.Fatalf("buf.subCount() = %d, want 5", got)
	}
	buf.Update(nil) // warmup
	allocs5 := testing.AllocsPerRun(50, func() {
		buf.Update(nil)
	})
	if allocs5 < 1 {
		t.Fatalf("5-window ImageBuffer.Update(nil) allocated %v allocs/op, want >= 1 (heapSubs spill)", allocs5)
	}
}

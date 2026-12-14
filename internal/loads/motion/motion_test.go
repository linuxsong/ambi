package motion

import (
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// frame is a frame interval at 120 Hz.
const frame = time.Second / 120

// BenchmarkMotion measures a frame of the board. churn is the window
// running: a Step every StepInterval and the transitions it starts, with
// the spinner and the chart; repaint is the chart's loop alone, which only
// repaints the Canvas.
func BenchmarkMotion(b *testing.B) {
	b.Run("churn", func(b *testing.B) {
		var handle *ui.Handle
		bd := New(Options{Seed: 1, OnStart: func(h *ui.Handle) { handle = h }})
		h := ui.NewHeadless(bd, ui.HeadlessOptions{Width: Width, Height: Height, ManualClock: true})
		defer h.Close()
		step := func(*ui.App) { handle.Update(func(*ui.Cx) { bd.Step() }) }
		every := int(StepInterval / frame)
		op := func(i int) {
			if i%every == 0 {
				h.Run(step)
			}
			h.Advance(frame)
		}
		for i := range 120 { // a simulated second, transitions overlapping
			op(i)
		}
		b.ReportAllocs()
		runtime.GC()
		b.ResetTimer()
		for i := range b.N {
			op(i)
		}
		b.StopTimer()
		if errs := h.Errors(); len(errs) > 0 {
			b.Fatal(errs)
		}
	})
	b.Run("repaint", func(b *testing.B) {
		h := ui.NewHeadless(New(Options{Seed: 1}), ui.HeadlessOptions{Width: Width, Height: Height, ManualClock: true})
		defer h.Close()
		for range 120 {
			h.Advance(frame)
		}
		b.ReportAllocs()
		runtime.GC()
		b.ResetTimer()
		for range b.N {
			h.Advance(frame)
		}
		b.StopTimer()
		if errs := h.Errors(); len(errs) > 0 {
			b.Fatal(errs)
		}
	})
}

// TestMotion steps the board: the grid must show the tiles in the
// board's order, each Step must replace Churn of them with new ones and
// start transitions, and after Stop the window must go idle once they end.
func TestMotion(t *testing.T) {
	var handle *ui.Handle
	bd := New(Options{Seed: 3, OnStart: func(h *ui.Handle) { handle = h }})
	h := ui.NewHeadless(bd, ui.HeadlessOptions{Width: Width, Height: Height, ManualClock: true})
	defer h.Close()
	if handle == nil {
		t.Fatal("OnStart did not run")
	}
	for _, id := range []string{"header/spinner", "header/wave"} {
		if h.Find(id) == nil {
			t.Fatalf("no %s", id)
		}
	}
	checkGrid(t, h, bd)
	if !h.Animating() {
		t.Fatal("the chart's loop and the spinner do not animate")
	}

	settle := time.Duration(TransitionMS)*time.Millisecond + 2*frame
	for i := range 20 {
		before := slices.Clone(bd.Keys())
		h.Run(func(*ui.App) { handle.Update(func(*ui.Cx) { bd.Step() }) })
		after := bd.Keys()
		if len(after) != Tiles {
			t.Fatalf("step %d: %d tiles", i, len(after))
		}
		kept := 0
		for _, k := range after {
			if slices.Contains(before, k) {
				kept++
			}
		}
		if kept != Tiles-Churn {
			t.Fatalf("step %d: kept %d tiles, want %d", i, kept, Tiles-Churn)
		}
		// The new tiles enter while the window animates.
		h.Advance(frame)
		for _, k := range after {
			if !slices.Contains(before, k) && h.Find("grid/t"+strconv.Itoa(k)) == nil {
				t.Fatalf("step %d: new tile %d not shown", i, k)
			}
		}
		h.Advance(settle)
		checkGrid(t, h, bd)
	}

	h.Run(func(*ui.App) { handle.Update(func(*ui.Cx) { bd.Stop() }) })
	h.Advance(frame)
	if h.Find("header/spinner") != nil {
		t.Fatal("the spinner stays after Stop")
	}
	h.Advance(time.Second)
	if h.Animating() {
		t.Fatal("still animating a second after Stop")
	}
	if s := bd.Summary(); !strings.Contains(s, "20 steps") {
		t.Fatalf("summary %q", s)
	}
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

// checkGrid checks that the grid shows the board's tiles in order, in
// rows from left to right.
func checkGrid(t *testing.T, h *ui.Headless, bd *Board) {
	t.Helper()
	grid := h.Find("grid")
	if grid == nil {
		t.Fatal("no grid")
	}
	var got []string
	for _, c := range grid.Children {
		got = append(got, c.ID)
	}
	want := make([]string, len(bd.Keys()))
	for i, k := range bd.Keys() {
		want[i] = "grid/t" + strconv.Itoa(k)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("grid shows %d tiles %v, want %v", len(got), got, want)
	}
	for i := 1; i < len(grid.Children); i++ {
		a, b := grid.Children[i-1].Bounds, grid.Children[i].Bounds
		if !(b[1] > a[1] || b[1] == a[1] && b[0] > a[0]) {
			t.Fatalf("tile %d at %v does not follow tile %d at %v", i, b, i-1, a)
		}
	}
}

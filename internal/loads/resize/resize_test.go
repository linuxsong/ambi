package resize

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// frame is a frame interval at 120 Hz.
const frame = time.Second / 120

// BenchmarkResize measures a frame of the page resized by one Step a
// frame: the size changes by a few pixels and the page lays out again.
func BenchmarkResize(b *testing.B) {
	var handle *ui.Handle
	v := New(Options{Seed: 1, OnStart: func(h *ui.Handle) { handle = h }})
	h := ui.NewHeadless(v, ui.HeadlessOptions{Width: MinSize.Width, Height: MinSize.Height, ManualClock: true})
	defer h.Close()
	step := func(*ui.App) { handle.Update(v.Step) }
	op := func() {
		h.Advance(frame)
		h.Run(step)
	}
	for range int(Period / frame) { // a whole period
		op()
	}
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for range b.N {
		op()
	}
	b.StopTimer()
	if errs := h.Errors(); len(errs) > 0 {
		b.Fatal(errs)
	}
}

func TestSizeAt(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want ui.Size
	}{
		{0, MinSize},
		{Period / 4, ui.Size{Width: 1120, Height: 750}},
		{Period / 2, MaxSize},
		{3 * Period / 4, ui.Size{Width: 1120, Height: 750}},
		{Period, MinSize},
		{5 * Period / 2, MaxSize},
	} {
		if got := SizeAt(c.d); got != c.want {
			t.Errorf("SizeAt(%v) = %v, want %v", c.d, got, c.want)
		}
	}
}

// TestResize steps the page through a period and a half. The window must
// take the size SizeAt gives, the header must show it, the sidebar must
// show from SidebarFrom wide, and the cards must wrap within the page.
func TestResize(t *testing.T) {
	var handle *ui.Handle
	v := New(Options{Seed: 2, OnStart: func(h *ui.Handle) { handle = h }})
	h := ui.NewHeadless(v, ui.HeadlessOptions{Width: MinSize.Width, Height: MinSize.Height, ManualClock: true})
	defer h.Close()
	if handle == nil {
		t.Fatal("OnStart did not run")
	}
	sidebar := map[bool]int{}
	steps := 3 * int(Period/frame) / 2
	for i := range steps {
		h.Run(func(*ui.App) { handle.Update(v.Step) })
		want := SizeAt(time.Duration(i) * frame)
		if got := h.Window().Size(); got != want {
			t.Fatalf("step %d: window size %v, want %v", i, got, want)
		}
		if n, label := h.Find("main/size"), fmt.Sprintf("%.0f × %.0f", want.Width, want.Height); n == nil || n.Label != label {
			t.Fatalf("step %d: size shown %+v, want %q", i, n, label)
		}
		shown := h.Find("nav") != nil
		if shown != (want.Width >= SidebarFrom) {
			t.Fatalf("step %d: sidebar shown %v at width %v", i, shown, want.Width)
		}
		sidebar[shown]++
		grid := h.Find("main/grid")
		if grid == nil || len(grid.Children) != Cards {
			t.Fatalf("step %d: grid %+v", i, grid)
		}
		right := grid.Bounds[0] + grid.Bounds[2]
		perRow := 0
		for _, c := range grid.Children {
			if c.Bounds[0]+c.Bounds[2] > right+0.5 {
				t.Fatalf("step %d: card %s at %v overflows the grid at %v", i, c.ID, c.Bounds, grid.Bounds)
			}
			if c.Bounds[1] == grid.Children[0].Bounds[1] {
				perRow++
			}
		}
		if wantPerRow := int((grid.Bounds[2] + 12) / (CardWidth + 12)); perRow != wantPerRow {
			t.Fatalf("step %d: %d cards a row in a grid %v wide, want %d", i, perRow, grid.Bounds[2], wantPerRow)
		}
		h.Advance(frame)
	}
	if sidebar[true] == 0 || sidebar[false] == 0 {
		t.Fatalf("sidebar shown and hidden %v times", sidebar)
	}
	if s := v.Summary(); !strings.Contains(s, fmt.Sprintf("%d steps", steps)) {
		t.Fatalf("summary %q", s)
	}
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

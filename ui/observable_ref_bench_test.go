package ui

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

// Keep these fixtures and benchmarks buildable on the stage 2 baseline.
func observableRow(i, tick int, click func(*Cx)) *DivElement {
	label := fmt.Sprint("row ", i)
	if i == 5 {
		label = fmt.Sprint("tick ", tick)
	}
	row := Div().ID(fmt.Sprint("r", i)).Row().Gap(8).
		Child(Text(label).Grow(1)).Child(Text(fmt.Sprint(i * 7)))
	if click != nil {
		row.Child(Button("button", "Change").OnClick(click))
	}
	return row
}

func observableColumn() *DivElement {
	return Div().ID("col").Column().Gap(2).OverflowYScroll().Grow(1)
}

func referenceRowViews(count int, tick *int, clickable bool) View {
	return referenceRowViewTree(count, tick, clickable, false)
}

func referenceRowViewTree(count int, tick *int, clickable, gutter bool) View {
	rows := make([]View, count)
	for i := range rows {
		rows[i] = newView(func(*Cx) Element {
			var click func(*Cx)
			if clickable && i == 5 {
				click = func(*Cx) { *tick++ }
			}
			return observableRow(i, *tick, click)
		})
	}
	return newView(func(*Cx) Element {
		col := observableColumn()
		for _, row := range rows {
			col.Child(Embed(row))
		}
		return observableTreeElement(col, gutter)
	})
}

const observableButtonID = "col/r5/button"

var observableClickScenarios = []string{"SplitFrames", "ReturnToButton", "ReenterList"}

// The gutter gives the pointer a destination in the window, outside col.
// Historical workloads keep their original dimensions.
func observableTreeElement(col *DivElement, gutter bool) Element {
	outer := Div().Column()
	if gutter {
		outer.PaddingRight(32)
	}
	return outer.Child(col)
}

type observableClickFixture func(count int, gutter bool) (View, func(*windowRuntime) int)

func clickRowViews(count int, gutter bool) (View, func(*windowRuntime) int) {
	var tick int
	return referenceRowViewTree(count, &tick, true, gutter), func(*windowRuntime) int { return tick }
}

func BenchmarkLargeTreeClickRowViews(b *testing.B) {
	benchmarkObservableClickFrames(b, clickRowViews)
}

// Each step presents one frame. Only the historical SameFrame control puts
// both pointer edges in a single step.
type observableClickStep struct {
	name   string
	hover  string // deepest ID on the expected hover chain, or empty outside col
	events []platform.PointerEvent
}

func observableClickSteps(tb testing.TB, h *Headless, scenario string) (platform.PointerEvent, []observableClickStep) {
	tb.Helper()
	center := func(id string) Point {
		p, err := h.center(id)
		if err != nil {
			tb.Fatal(err)
		}
		return p
	}
	move := func(p Point) platform.PointerEvent {
		return platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y}
	}
	button := center(observableButtonID)
	onButton := move(button)
	down := platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: button.X, Y: button.Y, Clicks: 1}
	up := platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: button.X, Y: button.Y, Clicks: 1}
	var steps []observableClickStep
	var returnStep string
	switch scenario {
	case "SameFrame":
		return onButton, []observableClickStep{{"DownUp", observableButtonID, []platform.PointerEvent{down, up}}}
	case "SplitFrames":
	case "ReturnToButton":
		returnStep = "ReturnToButton"
		steps = append(steps, observableClickStep{"MoveToRow4", "col/r4", []platform.PointerEvent{move(center("col/r4"))}})
	case "ReenterList":
		returnStep = "EnterList"
		col, err := h.bounds("col")
		if err != nil {
			tb.Fatal(err)
		}
		outside := Point{X: (col.X + col.Width + 800) / 2, Y: button.Y}
		if col.Contains(outside) || outside.X >= 800 {
			tb.Fatalf("no in-window gutter beside col %+v", col)
		}
		steps = append(steps, observableClickStep{"LeaveList", "", []platform.PointerEvent{move(outside)}})
	default:
		tb.Fatalf("unknown click scenario %q", scenario)
	}
	if returnStep != "" {
		steps = append(steps, observableClickStep{returnStep, observableButtonID, []platform.PointerEvent{onButton}})
	}
	steps = append(steps, observableClickStep{"Down", observableButtonID, []platform.PointerEvent{down}},
		observableClickStep{"Up", observableButtonID, []platform.PointerEvent{up}})
	return onButton, steps
}

func (step observableClickStep) present(h *Headless) {
	h.do(func() {
		for _, event := range step.events {
			h.w.pointer(event)
		}
		h.w.produceFrame(true)
	})
}

func benchmarkObservableClickFrames(b *testing.B, fixture observableClickFixture) {
	for _, scenario := range observableClickScenarios {
		b.Run(scenario, func(b *testing.B) {
			root, tick := fixture(3000, true)
			h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 600})
			defer h.Close()
			start, steps := observableClickSteps(b, h, scenario)
			h.HoverAt(start.X, start.Y)
			b.ReportAllocs()
			runtime.GC()
			b.ResetTimer()
			for range b.N {
				for _, step := range steps {
					step.present(h)
				}
			}
			b.StopTimer()
			b.ReportMetric(float64(len(steps)), "frames/op")
			h.do(func() {
				checkObservableClickResult(b, h.w, tick(h.w), b.N)
			})
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
		})
	}
}

// Check both delivery and the label of the committed frame.
func checkObservableClickResult(tb testing.TB, w *windowRuntime, tick, want int) {
	tb.Helper()
	row := w.presented.byID.get("col/r5")
	if tick != want || row == nil || len(row.children) == 0 || row.children[0].text != fmt.Sprint("tick ", want) {
		tb.Errorf("delivered %d clicks, want %d and a matching presented label", tick, want)
	}
}

func BenchmarkLargeTreeClickRowViewsSameFrame(b *testing.B) {
	var tick int
	h := NewHeadless(referenceRowViews(3000, &tick, true), HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	benchmarkObservableClicks(b, h, func() int { return tick })
}

func benchmarkObservableClicks(b *testing.B, h *Headless, value func() int) {
	p, err := h.center("col/r5/button")
	if err != nil {
		b.Fatal(err)
	}
	h.do(func() { h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y}) })
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for range b.N {
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 1})
			h.w.produceFrame(true)
		})
	}
	b.StopTimer()
	var tick int
	h.do(func() { tick = value() })
	if tick != b.N {
		b.Fatalf("delivered %d clicks, want %d", tick, b.N)
	}
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}

type referenceComponentRow struct {
	ComponentBase
	index, tick int
}

func (r *referenceComponentRow) Build(*Cx) Element {
	return observableRow(r.index, r.tick, nil).HoverStyle(func(s *Style) { s.Background(RGB(0x1e2832)) })
}

func BenchmarkLargeTreeComponents(b *testing.B) {
	for _, mode := range []string{"Owner", "Hover"} {
		b.Run(mode, func(b *testing.B) {
			tick := 0
			owner := newView(func(*Cx) Element {
				col := observableColumn()
				for i := range 3000 {
					r := &referenceComponentRow{index: i}
					if i == 5 {
						r.tick = tick
					}
					col.Child(r)
				}
				return Div().Column().Child(col)
			})
			h := NewHeadless(owner, HeadlessOptions{Width: 800, Height: 600})
			defer h.Close()
			points := hoverBenchmarkPoints(b, h, "col/r%d")
			b.ReportAllocs()
			runtime.GC()
			b.ResetTimer()
			for i := range b.N {
				h.do(func() {
					if mode == "Owner" {
						tick++
						h.w.invalidate(owner)
					} else {
						p := points[i%len(points)]
						h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
					}
					h.w.produceFrame(true)
				})
			}
			b.StopTimer()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
		})
	}
}

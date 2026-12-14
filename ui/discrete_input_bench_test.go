package ui

import (
	"fmt"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func discreteBurstTabsView(selected *string) View {
	const tabCount = 8
	return newView(func(*Cx) Element {
		tb := Tabs("tabs", *selected).OnSelect(func(_ *Cx, k string) { *selected = k })
		for i := range tabCount {
			k := fmt.Sprintf("t%d", i)
			tb.Add(Tab(k, fmt.Sprintf("Tab %d", i)).Closable(true).Tooltip("Section " + k))
		}
		panel := Div().ID("panel-" + *selected).Column().Gap(6).Padding(12).Grow(1)
		for r := range 16 {
			panel.Child(Div().ID(fmt.Sprintf("row-%d", r)).Row().Gap(8).AlignItems(Center).Child(
				Button(fmt.Sprintf("btn-%d", r), fmt.Sprintf("%s Action %d", *selected, r)).OnClick(func(*Cx) {}),
				Text(fmt.Sprintf("detail-%s-item-%d", *selected, r)).Grow(1),
				Checkbox(fmt.Sprintf("chk-%d", r), r%2 == 0).Text("Active"),
			))
		}
		return Div().ID("root").Column().SizeFull().Padding(10).Gap(8).Child(tb, panel)
	})
}

func discreteBurstListView(selected *int) View {
	const rowCount = 10000
	items := make([]string, rowCount)
	for i := range items {
		items[i] = fmt.Sprintf("row-%05d", i)
	}
	model := Slice(items, func(s string) string { return s })
	return newView(func(*Cx) Element {
		return Div().ID("root").Column().SizeFull().Padding(8).Child(
			List("list", model, func(_ *Cx, item string, index int) Element {
				return Div().ID("item").Row().Gap(8).Padding(4).Child(
					Text(item).Mono(),
					Text(fmt.Sprintf("line %d status ok", index)),
				)
			}).Height(520).RowHeight(26).Selected(*selected).OnSelect(func(_ *Cx, i int) { *selected = i }),
		)
	})
}

type discreteBurstAXWindow struct {
	fakeWindow
	width, height float32
	axPublishes   int
}

func (w *discreteBurstAXWindow) Size() (float32, float32, float32) { return w.width, w.height, 1 }
func (w *discreteBurstAXWindow) SetCursor(platform.Cursor)         {}
func (w *discreteBurstAXWindow) SetTextInput(*platform.TextInput)  {}
func (w *discreteBurstAXWindow) SetKeyCapture(bool)                {}
func (w *discreteBurstAXWindow) PublishesAccessibility() bool      { return true }
func (w *discreteBurstAXWindow) SetAccessibility(*platform.AXNode) { w.axPublishes++ }
func (w *discreteBurstAXWindow) headlessDrivenAnimations() bool    { return true }

// BenchmarkDiscreteBurst measures same-frame bursts of 2 and 8 discrete key
// events on representative workloads (tab switching with content, and 10k-row
// virtualized List keyboard navigation), isolating flushDiscreteInput build
// quantiles, actual flush counts, AX publication counts, and allocations.
func BenchmarkDiscreteBurst(b *testing.B) {
	workloads := []struct {
		name         string
		extraCommits int // trailing post-commit frames
		setup        func(b *testing.B) (*Headless, func(step int))
	}{
		{
			name:         "Tabs",
			extraCommits: 0,
			setup: func(b *testing.B) (*Headless, func(step int)) {
				selected := "t0"
				h := NewHeadless(discreteBurstTabsView(&selected), HeadlessOptions{Width: 960, Height: 640, ManualClock: true})
				h.Focus("root/tabs")
				step := func(i int) {
					key := "right"
					if (i/7)%2 == 1 {
						key = "left"
					}
					h.w.key(platform.KeyEvent{Down: true, Key: key})
				}
				return h, step
			},
		},
		{
			name: "List",
			setup: func(b *testing.B) (*Headless, func(step int)) {
				selected := 0
				h := NewHeadless(discreteBurstListView(&selected), HeadlessOptions{Width: 960, Height: 640, ManualClock: true})
				h.Focus("root/list")
				step := func(i int) {
					key := "down"
					if (i/15)%2 == 1 {
						key = "up"
					}
					h.w.key(platform.KeyEvent{Down: true, Key: key})
				}
				return h, step
			},
		},
	}

	for _, wl := range workloads {
		for _, burst := range []int{2, 8} {
			b.Run(fmt.Sprintf("%s/%d", wl.name, burst), func(b *testing.B) {
				h, step := wl.setup(b)
				defer h.Close()
				axWin := &discreteBurstAXWindow{width: 960, height: 640}
				h.do(func() {
					h.w.plat = axWin
					h.w.invalidate(h.w.root)
				})
				defer h.do(func() { h.w.plat = nil })
				if errs := h.Errors(); len(errs) != 0 {
					b.Fatal(errs)
				}
				// Warm caches, initial AX tree, and steady first step before ResetTimer.
				h.do(func() {
					step(0)
					h.w.produceFrame(true)
				})
				var genStart uint64
				var axStart int
				h.do(func() {
					genStart = h.w.presented.gen
					axStart = axWin.axPublishes
				})

				samples := make([]time.Duration, 0, b.N*(burst-1))
				flushCount := 0
				flushAXPublishes := 0
				b.ReportAllocs()
				runtime.GC()
				var m0, m1 runtime.MemStats
				runtime.ReadMemStats(&m0)
				seq := 1
				b.ResetTimer()
				for range b.N {
					h.do(func() {
						step(seq)
						seq++
						for k := 1; k < burst; k++ {
							genBefore := h.w.presented.gen
							axBefore := axWin.axPublishes
							t0 := time.Now()
							h.w.flushDiscreteInput()
							dt := time.Since(t0)
							if dgen := int(h.w.presented.gen - genBefore); dgen > 0 {
								flushCount += dgen
								flushAXPublishes += axWin.axPublishes - axBefore
								samples = append(samples, dt)
							}
							genBeforeStep := h.w.presented.gen
							step(seq)
							if h.w.presented.gen != genBeforeStep {
								b.Fatalf("step(%d) unexpectedly flushed after explicit flushDiscreteInput: gen %d -> %d", seq, genBeforeStep, h.w.presented.gen)
							}
							seq++
						}
					})
				}
				b.StopTimer()
				runtime.ReadMemStats(&m1)

				var genEnd uint64
				var axEnd int
				h.do(func() {
					genEnd = h.w.presented.gen
					axEnd = axWin.axPublishes
				})
				if errs := h.Errors(); len(errs) != 0 {
					b.Fatal(errs)
				}
				produced := genEnd - genStart
				want := uint64(b.N * (burst + wl.extraCommits))
				if produced != want {
					b.Fatalf("produced %d frames, want %d", produced, want)
				}
				axTotal := axEnd - axStart
				b.ReportMetric(float64(flushCount)/float64(b.N), "flushes/op")
				b.ReportMetric(float64(axTotal)/float64(b.N), "ax-publishes/op")
				if flushCount > 0 {
					b.ReportMetric(float64(flushAXPublishes)/float64(flushCount), "ax-publishes/flush")
					slices.Sort(samples)
					var totalNs int64
					for _, d := range samples {
						totalNs += d.Nanoseconds()
					}
					b.ReportMetric(float64(totalNs)/float64(len(samples)), "ns/extra")
					for _, q := range []int{50, 95, 99} {
						idx := max((len(samples)*q+99)/100-1, 0)
						b.ReportMetric(float64(samples[idx].Nanoseconds()), fmt.Sprintf("p%d-ns/flush", q))
					}
				}
				if produced > 0 {
					if m1.TotalAlloc >= m0.TotalAlloc {
						b.ReportMetric(float64(m1.TotalAlloc-m0.TotalAlloc)/float64(produced), "B/build")
					}
					if m1.Mallocs >= m0.Mallocs {
						b.ReportMetric(float64(m1.Mallocs-m0.Mallocs)/float64(produced), "allocs/build")
					}
				}
			})
		}
	}
}

//go:build ambi_atspi_bench && linux && !android && (amd64 || arm64)

package ui

import (
	"bytes"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/x11"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

const atspiBenchTitle = "ambi AT-SPI benchmark"

func atspiBenchmarkCase(t testing.TB) string {
	t.Helper()
	scenario := os.Getenv("AMBI_ATSPI_BENCH_CASE")
	switch scenario {
	case "A", "B", "C", "D":
		return scenario
	default:
		t.Fatal("use scripts/linux/atspi-bench.sh to configure a private AT-SPI session")
		return ""
	}
}

func atspiExpectedPublication(scenario string) bool {
	return scenario == "D" && os.Getenv("AMBI_ATSPI_BENCH_VARIANT") == "candidate"
}

func verifyATSPIBenchmarkGate(t testing.TB, w *windowRuntime, scenario string) {
	t.Helper()
	publishes := atspiExpectedPublication(scenario)
	if w.presented == nil || w.plat.PublishesAccessibility() != publishes || (w.presented.ax != nil) != publishes {
		t.Fatalf("scenario %s: publication and committed frame must both match %t", scenario, publishes)
	}
	maps, err := os.ReadFile("/proc/self/maps")
	if err != nil {
		t.Fatal(err)
	}
	loaded := os.Getenv("AMBI_ATSPI_BENCH_VARIANT") == "candidate" && scenario != "A"
	if bytes.Contains(maps, []byte("/libaccesskit.so")) != loaded {
		t.Fatalf("scenario %s: expected loaded AccessKit=%t", scenario, loaded)
	}
}

func BenchmarkATSPILinux(b *testing.B) {
	scenario := atspiBenchmarkCase(b)
	for _, name := range []string{"Input", "Hover", "Scroll", "Rebuild", "ClosedEdit5000", "FirstFocus5000"} {
		switch {
		case name == "ClosedEdit5000" && scenario != "B":
			continue
		case name == "FirstFocus5000" && scenario != "D":
			continue
		}
		b.Run(name, func(b *testing.B) { benchmarkATSPIX11Frame(b, scenario, name) })
	}
}

func benchmarkATSPIX11Frame(b *testing.B, scenario, workload string) {
	b.StopTimer()
	p, err := x11.New()
	if err != nil {
		b.Fatal(err)
	}
	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		b.Fatal(err)
	}
	app := newApp(p, fonts)
	app.instantHeadless = true // Deterministic input without follow-up animation frames.
	app.OnError(func(err error) { b.Error(err) })
	surface := &countingSurface{}
	value := "initial"
	long := workload == "ClosedEdit5000" || workload == "FirstFocus5000"
	if long {
		var doc strings.Builder
		for row := range 5000 {
			if row != 0 {
				doc.WriteByte('\n')
			}
			fmt.Fprintf(&doc, "row %04d alpha beta", row)
		}
		value = doc.String()
	}

	field, serial := "log", 0
	aux, more := "a short notice", "second field"
	root := newView(func(*Cx) Element {
		if long {
			return Div().Column().Child(TextArea(field, value).OnChange(func(_ *Cx, s string) { value = s }).Width(500).Rows(14),
				TextField("aux", aux).OnChange(func(_ *Cx, s string) { aux = s }), TextField("more", more).OnChange(func(_ *Cx, s string) { more = s }), Button("other", "Move focus"))
		}
		if workload == "Input" {
			return Div().Column().Child(TextField(field, value).OnChange(func(_ *Cx, s string) { value = s }).Width(500), Button("other", "Move focus"))
		}
		if workload == "Hover" {
			button := func(id string) Element {
				return Div().ID(id).Width(120).Height(50).Background(RGB(0xe1e5e9)).
					HoverStyle(func(s *Style) { s.Background(RGB(0xc4d7ed)) }).OnClick(func(*Cx) {})
			}
			return Div().Row().Child(button("left"), button("right"))
		}
		col := Div().ID("list").Column().Gap(4).OverflowYScroll().Grow(1)
		for i := range 300 {
			label := fmt.Sprintf("Row %d, version %d", i, serial)
			col.Child(Div().ID(fmt.Sprint("row", i)).Row().Gap(8).AlignItems(Center).
				Child(Checkbox("check", i%2 == 0), Text(label).Grow(1), Button("edit", "Edit")))
		}
		return Div().Column().SizeFull().Child(col)
	})

	err = p.Run(func() {
		w := app.OpenWindow(WindowOptions{Title: atspiBenchTitle, Width: 640, Height: 520}, root).rt
		if w.plat == nil {
			b.Fatal("X11 window creation failed")
		}
		w.surface = surface
		// Let real X11 events and registry callbacks run before driving fixed
		// ticks. In D, wait for a published tree as well as the initial frame.
		deadline := time.Now().Add(5 * time.Second)
		readyAt := time.Now().Add(50 * time.Millisecond)
		var measure func()
		measure = func() {
			if time.Now().After(deadline) {
				b.Error("timed out waiting for the initial X11 frame or AT-SPI publication")
				p.Quit()
				return
			}
			if time.Now().Before(readyAt) || w.presented == nil ||
				(w.presented.ax != nil) != atspiExpectedPublication(scenario) {
				time.AfterFunc(5*time.Millisecond, func() { p.Post(measure) })
				return
			}
			verifyATSPIBenchmarkGate(b, w, scenario)
			measureATSPIX11Frames(b, p, w, surface, root, workload, &field, &serial)
			verifyATSPIBenchmarkGate(b, w, scenario)
			p.Quit()
		}
		p.Post(measure)
	})
	if err != nil {
		b.Fatal(err)
	}
}

func measureATSPIX11Frames(b *testing.B, p platform.Platform, w *windowRuntime, surface *countingSurface, root View, workload string, field *string, serial *int) {
	now := time.Now()
	draw := func() {
		now = now.Add(20 * time.Millisecond)
		x11.BenchmarkFrame(p, now)
	}
	switch workload {
	case "Input", "ClosedEdit5000":
		w.setFocus(*field, true)
		if workload == "ClosedEdit5000" {
			offset := 2500*len("row 0000 alpha beta\n") + 5
			w.selectText(offset, offset)
		}
		draw()
	case "Hover":
		w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 40, Y: 25})
		draw()
	}
	apply := func(i int) {
		switch workload {
		case "Input", "ClosedEdit5000":
			if i%2 == 0 {
				w.textInput("x")
			} else {
				w.key(platform.KeyEvent{Down: true, Key: "backspace"})
			}
		case "Hover":
			w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: float32(160 - (i%2)*120), Y: 25})
		case "Scroll":
			w.scrollEvent(platform.ScrollEvent{X: 90, Y: 90, DY: float32(36 - (i%2)*72), Precise: true})
		case "Rebuild":
			*serial = i + 1
			w.invalidate(root)
		case "FirstFocus5000":
			w.setFocus(*field, true)
		}
	}
	samples := make([]time.Duration, b.N)
	var before, after runtime.MemStats
	var mallocs, allocBytes uint64
	b.ReportAllocs()
	b.ResetTimer()
	if workload != "FirstFocus5000" {
		runtime.ReadMemStats(&before)
		b.StartTimer()
	}
	for i := range b.N {
		if workload == "FirstFocus5000" {
			w.setFocus("other", true)
			*field = fmt.Sprintf("log-%d", i)
			w.invalidate(root)
			draw() // Give every operation a fresh, unfocused editor.
			runtime.ReadMemStats(&before)
			b.StartTimer()
		}
		renders := surface.renders
		start := time.Now()
		apply(i)
		draw()
		samples[i] = time.Since(start)
		if surface.renders != renders+1 {
			b.Fatalf("%s operation %d rendered %d frames, want one", workload, i, surface.renders-renders)
		}
		if workload == "FirstFocus5000" {
			b.StopTimer()
			runtime.ReadMemStats(&after)
			mallocs += after.Mallocs - before.Mallocs
			allocBytes += after.TotalAlloc - before.TotalAlloc
		}
	}
	if workload != "FirstFocus5000" {
		b.StopTimer()
		runtime.ReadMemStats(&after)
		mallocs, allocBytes = after.Mallocs-before.Mallocs, after.TotalAlloc-before.TotalAlloc
	}
	slices.Sort(samples)
	for _, q := range []int{50, 95, 99} {
		// Nearest rank, including the maximum when a round has only 30 frames.
		b.ReportMetric(float64(samples[(len(samples)*q+99)/100-1]), fmt.Sprintf("p%d-ns/frame", q))
	}
	b.ReportMetric(float64(mallocs)/float64(b.N), "mallocs/op")
	b.ReportMetric(float64(allocBytes)/float64(b.N), "bytes/op")
}

type atspiFirstFrameSurface struct {
	gpuSurface
	presented func()
}

func (s *atspiFirstFrameSurface) Render(sc *scene.Scene, r scene.GlyphRasterizer) error {
	err := s.gpuSurface.Render(sc, r)
	if err == nil && s.presented != nil {
		s.presented()
		s.presented = nil
	}
	return err
}

func TestATSPILinuxStartup(t *testing.T) {
	if os.Getenv("AMBI_ATSPI_BENCH_CASE") == "" {
		t.Skip("run through scripts/linux/atspi-bench.sh")
	}
	scenario := atspiBenchmarkCase(t)
	err := Run(AppOptions{}, func(app *App) {
		app.OnError(func(err error) { t.Error(err) })
		root := newView(func(*Cx) Element { return Div().Child(Button("start", "Ready")) })
		w := app.OpenWindow(WindowOptions{Title: atspiBenchTitle, Width: 640, Height: 520}, root).rt
		if w.surface == nil {
			t.Error("Vulkan surface unavailable")
			app.plat.Quit()
			return
		}
		w.surface = &atspiFirstFrameSurface{gpuSurface: w.surface, presented: func() {
			fmt.Printf("atspi first-frame-unix-ns %d\n", time.Now().UnixNano())
			time.AfterFunc(400*time.Millisecond, func() {
				app.plat.Post(func() {
					verifyATSPIBenchmarkGate(t, w, scenario)
					before := x11.BenchmarkIterations(app.plat)
					time.AfterFunc(500*time.Millisecond, func() {
						app.plat.Post(func() {
							// The final observation itself accounts for one iteration.
							iter := x11.BenchmarkIterations(app.plat) - before - 1
							fmt.Printf("atspi idle-iterations-500ms %d\n", iter)
							app.plat.Quit()
						})
					})
				})
			})
		}}
	})
	if err != nil {
		t.Fatal(err)
	}
}

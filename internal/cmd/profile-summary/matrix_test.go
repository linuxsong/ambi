package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Synthetic runs start at matrixStart, measure from 1 s to 11 s, go idle
// at 12 s and are done at 20 s; metrics.csv has a sample every second.
const matrixStart = "2026-01-01T00:00:00Z"

type fakeFrame struct {
	at                   float64 // ms
	kind                 string
	discreteFlush        bool
	frameMS, renderMS    float64
	gcPauses             int
	allocBytes           float64
	continuous, discrete string
	wait                 string // input_wait_ms
}

type fakeRun struct {
	refresh, startup string
	inputColumns     bool
	frames           []fakeFrame
	doneAt           float64 // ms; 0 for 20 s
	// idleEnd, if set, follows "load: phase=idle-end at=<19.5 s>
	// settled=<13.5 s> " in phases.txt.
	idleEnd string
	// metric returns the cumulative value of a metrics.csv column at s
	// seconds; nil for an idle, allocation-free run with no GC.
	metric func(name string, s int) float64
	// noIdleMark leaves out the idle mark column, as runs before D1178
	// did.
	noIdleMark bool
}

var matrixMetrics = []string{
	"/gc/heap/allocs:bytes", "/gc/cycles/total:gc-cycles",
	"/cpu/classes/gc/total:cpu-seconds", "/cpu/classes/gc/mark/idle:cpu-seconds",
	"/cpu/classes/idle:cpu-seconds", "/cpu/classes/total:cpu-seconds",
}

func writeFakeRun(t *testing.T, dir, name string, r fakeRun) {
	t.Helper()
	session := filepath.Join(dir, name, "20260101-000000-1")
	if err := os.MkdirAll(session, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path, data string) {
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	at := func(ms float64) string {
		return fmt.Sprintf("2026-01-01T00:00:%02d.%03dZ", int(ms)/1000, int(ms)%1000)
	}
	done := r.doneAt
	if done == 0 {
		done = 20000
	}
	idleEnd := ""
	if r.idleEnd != "" {
		idleEnd = fmt.Sprintf("load: phase=idle-end at=%s settled=%s %s\n", at(19500), at(13500), r.idleEnd)
	}
	write(filepath.Join(dir, name, "phases.txt"), fmt.Sprintf(
		"test: phase=warmup at=%s\nload: phase=measure at=%s list_window=w1\nload: phase=measure-end at=%s\nload: phase=idle at=%s\n%stest: phase=done at=%s\n",
		at(500), at(1000), at(11000), at(12000), idleEnd, at(done)))
	info := "start=" + matrixStart + "\nos=darwin/arm64\nend=x\nduration=21s\nframes=1\n"
	if r.refresh != "" {
		info += "refresh_interval_ms=" + r.refresh + "\n"
	}
	if r.startup != "" {
		info += "startup_ms=" + r.startup + "\n"
	}
	write(filepath.Join(session, "run.txt"), info)
	var frames strings.Builder
	frames.WriteString("t_ms,window,gen,kind,committed,discrete_flush,frame_ms,acquire_ms,render_ms,gc_pauses,alloc_bytes")
	if r.inputColumns {
		frames.WriteString(",input_continuous_ms,input_discrete_ms,input_wait_ms")
	}
	frames.WriteString("\n")
	for _, f := range r.frames {
		flush := 0
		if f.discreteFlush {
			flush = 1
		}
		fmt.Fprintf(&frames, "%.3f,w1,1,%s,1,%d,%.3f,0.1,%.3f,%d,%g", f.at, f.kind, flush, f.frameMS, f.renderMS, f.gcPauses, f.allocBytes)
		if r.inputColumns {
			fmt.Fprintf(&frames, ",%s,%s,%s", f.continuous, f.discrete, f.wait)
		}
		frames.WriteString("\n")
	}
	write(filepath.Join(session, "frames.csv"), frames.String())
	var metrics strings.Builder
	names := matrixMetrics
	if r.noIdleMark {
		names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == "/cpu/classes/gc/mark/idle:cpu-seconds" })
	}
	metrics.WriteString("t_s," + strings.Join(names, ",") + "\n")
	metric := r.metric
	if metric == nil {
		metric = quietMetric
	}
	for s := 0; s <= 21; s++ {
		fmt.Fprintf(&metrics, "%d", s)
		for _, name := range names {
			fmt.Fprintf(&metrics, ",%g", metric(name, s))
		}
		metrics.WriteString("\n")
	}
	write(filepath.Join(session, "metrics.csv"), metrics.String())
}

// quietMetric is a process with GOMAXPROCS 10 that neither runs nor
// allocates.
func quietMetric(name string, s int) float64 {
	if name == "/cpu/classes/total:cpu-seconds" || name == "/cpu/classes/idle:cpu-seconds" {
		return 10 * float64(s)
	}
	return 0
}

// measuredFrames returns n frames spread over the measure window.
func measuredFrames(n int, f func(i int) fakeFrame) []fakeFrame {
	frames := make([]fakeFrame, n)
	for i := range frames {
		frames[i] = f(i)
		frames[i].at = 1000 + float64(i)*10000/float64(n)
		if frames[i].kind == "" {
			frames[i].kind = "repaint"
		}
	}
	return frames
}

func judgeFake(t *testing.T, it item, runs ...fakeRun) judgment {
	t.Helper()
	dir := t.TempDir()
	for i, r := range runs {
		writeFakeRun(t, dir, fmt.Sprintf("trading-%d", i+1), r)
	}
	loads, err := readMatrix(dir)
	if err != nil {
		t.Fatal(err)
	}
	l := loads["trading"]
	if l == nil || len(l.skipped) > 0 {
		t.Fatalf("trading runs: %+v", l)
	}
	iv, _ := l.refresh()
	return l.judge(it, iv)
}

func steady(n int, ms float64) []fakeFrame {
	return measuredFrames(n, func(int) fakeFrame { return fakeFrame{frameMS: ms, renderMS: ms} })
}

func TestMatrixFrameTargets(t *testing.T) {
	builds := func(n int, ms float64) []fakeFrame {
		return measuredFrames(n, func(int) fakeFrame { return fakeFrame{kind: "build", frameMS: ms} })
	}
	for _, tc := range []struct {
		name string
		it   item
		run  fakeRun
		want verdict
	}{
		// 144 Hz is judged at 120 Hz: half an interval is 4.1667 ms.
		{"steady capped at 120 Hz", itemSteady, fakeRun{refresh: "6.944", frames: steady(100, 4.166)}, met},
		{"steady over", itemSteady, fakeRun{refresh: "6.944", frames: steady(100, 4.168)}, exceeded},
		{"steady at 60 Hz", itemSteady, fakeRun{refresh: "16.667", frames: steady(100, 8.33)}, met},
		{"steady unknown rate is 60 Hz", itemSteady, fakeRun{frames: steady(100, 8.33)}, met},
		{"steady unknown rate over", itemSteady, fakeRun{frames: steady(100, 8.34)}, exceeded},
		{"steady too few frames", itemSteady, fakeRun{refresh: "8.333", frames: steady(99, 1)}, untested},
		{"render", itemRender, fakeRun{refresh: "8.333", frames: steady(100, 4.16)}, met},
		{"render over", itemRender, fakeRun{refresh: "8.333", frames: steady(100, 4.17)}, exceeded},
		{"rebuild", itemRebuild, fakeRun{refresh: "8.333", frames: builds(100, 8.33)}, met},
		{"rebuild over", itemRebuild, fakeRun{refresh: "8.333", frames: builds(100, 8.34)}, exceeded},
		{"rebuild ignores repaints", itemRebuild, fakeRun{refresh: "8.333", frames: steady(100, 1)}, untested},
		{"stutter is reported", itemStutter, fakeRun{refresh: "8.333", frames: steady(100, 20)}, reported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if j := judgeFake(t, tc.it, tc.run); j.verdict != tc.want {
				t.Errorf("%v = %v (%+v), want %v", tc.it, j.verdict, j, tc.want)
			}
		})
	}
}

func TestMatrixFramesOutsideMeasureWindows(t *testing.T) {
	frames := steady(100, 1)
	for _, at := range []float64{500, 999, 11000, 12600} {
		frames = append(frames, fakeFrame{at: at, kind: "repaint", frameMS: 50})
	}
	j := judgeFake(t, itemSteady, fakeRun{refresh: "8.333", frames: frames})
	if j.verdict != met || !strings.Contains(j.value, "n=100") {
		t.Errorf("steady = %+v, want met over the 100 measured frames", j)
	}
}

func TestMatrixExcludesDiscreteFlushesFromSteady(t *testing.T) {
	frames := steady(100, 2.0)
	for i := range 20 {
		frames = append(frames, fakeFrame{
			at:            1005 + float64(i)*100,
			kind:          "build",
			discreteFlush: true,
			frameMS:       9.5,
			renderMS:      0,
		})
	}
	j := judgeFake(t, itemSteady, fakeRun{refresh: "8.333", frames: frames})
	if j.verdict != met || !strings.Contains(j.value, "n=100") || !strings.Contains(j.notes, "同拍离散冲刷 20 次（P95 9.500 ms，不计入稳态）") {
		t.Fatalf("steady with flushes = %+v", j)
	}
	jb := judgeFake(t, itemRebuild, fakeRun{refresh: "8.333", frames: frames})
	if jb.verdict != untested {
		t.Fatalf("rebuild with only flush builds = %+v, want untested", jb)
	}
}

func TestMatrixStutter(t *testing.T) {
	// 100 frames over 10 s, each 2 ms over an 8.333 ms interval.
	j := judgeFake(t, itemStutter, fakeRun{refresh: "8.333", frames: steady(100, 10.333)})
	if j.value != "20.00 ms/s" {
		t.Errorf("stutter = %q, want 20.00 ms/s", j.value)
	}
}

func TestMatrixInputTargets(t *testing.T) {
	inputs := func(n int, continuous, discrete func(i int) string) []fakeFrame {
		return measuredFrames(n, func(i int) fakeFrame {
			return fakeFrame{frameMS: 1, continuous: continuous(i), discrete: discrete(i)}
		})
	}
	none := func(int) string { return "" }
	ms := func(v float64) func(int) string { return func(int) string { return fmt.Sprint(v) } }
	// slowest returns over for the last k of n operations and base before.
	slowest := func(n, k int, base, over float64) func(int) string {
		return func(i int) string {
			if i >= n-k {
				return fmt.Sprint(over)
			}
			return fmt.Sprint(base)
		}
	}
	for _, tc := range []struct {
		name   string
		it     item
		run    fakeRun
		want   verdict
		note   string
		absent string // must not be in the notes
	}{
		{"no input columns", itemContinuous, fakeRun{refresh: "8.333", frames: steady(100, 1)}, untested, "input_continuous_ms", ""},
		{"no discrete column", itemDiscrete, fakeRun{refresh: "8.333", frames: steady(100, 1)}, untested, "D1166", ""},
		// Without input_wait_ms the input fell back to its dispatch time, so
		// its handoff latency already starts at dispatch.
		{"continuous", itemContinuous, fakeRun{refresh: "8.333", inputColumns: true, frames: inputs(100, ms(8.333), none)}, met, "", "跳过"},
		{"continuous over", itemContinuous, fakeRun{refresh: "8.333", inputColumns: true, frames: inputs(100, ms(8.334), none)}, exceeded, "", ""},
		{"continuous too few", itemContinuous, fakeRun{refresh: "8.333", inputColumns: true, frames: inputs(99, ms(1), none)}, untested, "少于 100", ""},
		// Judged from dispatch (D3524): 10 ms from the event time exceeds the
		// interval, 2 ms from dispatch meets it. Frames with a discrete input
		// only count neither way.
		{"continuous from dispatch", itemContinuous, fakeRun{refresh: "8.333", inputColumns: true, frames: measuredFrames(110, func(i int) fakeFrame {
			if i < 100 {
				return fakeFrame{frameMS: 1, continuous: "10", wait: "8"}
			}
			return fakeFrame{frameMS: 1, discrete: "50", wait: "40"}
		})}, met, "从事件时间起算 P95 10.000 ms（P50 10.000）；派发等待（input_wait_ms）P50 8.000、P95 8.000 ms", "跳过"},
		{"continuous dispatch over", itemContinuous, fakeRun{refresh: "8.333", inputColumns: true, frames: measuredFrames(100, func(int) fakeFrame {
			return fakeFrame{frameMS: 1, continuous: "12", wait: "3"}
		})}, exceeded, "派发等待（input_wait_ms）P50 3.000", ""},
		// A later discrete input leaves the continuous one the earliest and its
		// wait usable; an earlier or simultaneous one takes the wait, so the
		// frame is skipped. 10 of 110 is within the 10% bound.
		{"continuous skips discrete first", itemContinuous, fakeRun{refresh: "8.333", inputColumns: true, frames: measuredFrames(110, func(i int) fakeFrame {
			switch {
			case i < 95:
				return fakeFrame{frameMS: 1, continuous: "10", wait: "8"}
			case i < 100:
				return fakeFrame{frameMS: 1, continuous: "10", discrete: "5", wait: "8"}
			case i < 105:
				return fakeFrame{frameMS: 1, continuous: "10", discrete: "10", wait: "0"}
			}
			return fakeFrame{frameMS: 1, continuous: "10", discrete: "30", wait: "28"}
		})}, met, "最早输入可能是离散操作、跳过的帧 10 / 110", "口径不可靠"},
		{"continuous skips too many", itemContinuous, fakeRun{refresh: "8.333", inputColumns: true, frames: measuredFrames(112, func(i int) fakeFrame {
			if i < 100 {
				return fakeFrame{frameMS: 1, continuous: "10", wait: "8"}
			}
			return fakeFrame{frameMS: 1, continuous: "10", discrete: "30", wait: "28"}
		})}, met, "口径不可靠：最早输入可能是离散操作、跳过的帧 12 / 112", ""},
		// Skipped frames do not count toward the 100 samples.
		{"continuous too few after skips", itemContinuous, fakeRun{refresh: "8.333", inputColumns: true, frames: measuredFrames(100, func(i int) fakeFrame {
			if i < 95 {
				return fakeFrame{frameMS: 1, continuous: "10", wait: "8"}
			}
			return fakeFrame{frameMS: 1, continuous: "10", discrete: "30", wait: "28"}
		})}, untested, "从派发起算的连续输入 95 个，少于 100；最早输入可能是离散操作、跳过的帧 5 / 100", ""},
		{"discrete", itemDiscrete, fakeRun{inputColumns: true, frames: inputs(20, none, ms(100))}, met, "0 次", ""},
		// The P95 of 20 operations is the 19th: one hang still meets the target.
		{"discrete one hang", itemDiscrete, fakeRun{inputColumns: true, frames: inputs(20, none, slowest(20, 1, 100, 300))}, met, "1 次", ""},
		{"discrete over", itemDiscrete, fakeRun{inputColumns: true, frames: inputs(20, none, slowest(20, 2, 100, 100.5))}, exceeded, "0 次", ""},
		{"discrete too few", itemDiscrete, fakeRun{inputColumns: true, frames: inputs(19, none, ms(1))}, untested, "少于 20", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := judgeFake(t, tc.it, tc.run)
			if j.verdict != tc.want || !strings.Contains(j.notes, tc.note) || tc.absent != "" && strings.Contains(j.notes, tc.absent) {
				t.Errorf("%v = %v (%+v), want %v with %q without %q", tc.it, j.verdict, j, tc.want, tc.note, tc.absent)
			}
		})
	}
}

func TestMatrixIdle(t *testing.T) {
	quiet := steady(100, 1)
	with := func(frames ...fakeFrame) []fakeFrame { return append(steady(100, 1), frames...) }
	// after returns a quiet process whose name counter is 1 from s0 on.
	after := func(name string, s0 int) func(string, int) float64 {
		return func(n string, s int) float64 {
			if n == name && s >= s0 {
				return 1
			}
			return quietMetric(n, s)
		}
	}
	// fade returns 30 frames of 1 KiB from 800 ms after the idle phase, as
	// an auto-hiding scrollbar fading out (D1178).
	fade := func() []fakeFrame {
		frames := steady(100, 1)
		for i := range 30 {
			frames = append(frames, fakeFrame{at: 12800 + float64(i)*10, kind: "repaint", frameMS: 1, allocBytes: 1024})
		}
		return frames
	}
	for _, tc := range []struct {
		name string
		run  fakeRun
		want verdict
		note string
	}{
		{"quiet", fakeRun{frames: quiet}, met, ""},
		{"frame while settling", fakeRun{frames: with(fakeFrame{at: 12400, kind: "repaint", frameMS: 1})}, met, "稳定前 1 帧"},
		{"fade while settling", fakeRun{frames: fade()}, met, "稳定前 30 帧（不计入），最晚在 idle 后 1090 ms，帧内分配 30.0 KiB"},
		{"frame after settling", fakeRun{frames: with(fakeFrame{at: 13500, kind: "repaint", frameMS: 1})}, exceeded, ""},
		{"frame", fakeRun{frames: with(fakeFrame{at: 15000, kind: "repaint", frameMS: 1})}, exceeded, ""},
		{"empty frame attempt", fakeRun{frames: with(fakeFrame{at: 15000, kind: "none"})}, exceeded, ""},
		{"frame after done", fakeRun{frames: with(fakeFrame{at: 20500, kind: "repaint", frameMS: 1})}, met, ""},
		{"allocation", fakeRun{frames: quiet, metric: after("/gc/heap/allocs:bytes", 18)}, exceeded, "没有 idle-end"},
		{"gc cycle", fakeRun{frames: quiet, metric: after("/gc/cycles/total:gc-cycles", 15)}, exceeded, ""},
		// The window's allocation counts from its first metrics.csv sample, at 14 s.
		{"allocation before the first sample", fakeRun{frames: quiet, metric: after("/gc/heap/allocs:bytes", 14)}, met, ""},
		{"tail too short", fakeRun{frames: quiet, doneAt: 18400}, untested, "6.5 s"},
		// An idle-end line's exact counts replace metrics.csv's (D1178).
		{"exact quiet over a span flush", fakeRun{frames: quiet, metric: after("/gc/heap/allocs:bytes", 18),
			idleEnd: "alloc_bytes=0 allocs=0 gc_cycles=0"}, met, "1 次运行，稳定 1500 ms 后起算"},
		{"exact tiny allocation", fakeRun{frames: quiet, idleEnd: "alloc_bytes=0 allocs=1 gc_cycles=0"}, exceeded, ""},
		{"exact allocation", fakeRun{frames: quiet, idleEnd: "alloc_bytes=16 allocs=1 gc_cycles=0"}, exceeded, ""},
		{"exact gc cycle", fakeRun{frames: quiet, idleEnd: "alloc_bytes=0 allocs=0 gc_cycles=1"}, exceeded, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if j := judgeFake(t, itemIdle, tc.run); j.verdict != tc.want || !strings.Contains(j.notes, tc.note) {
				t.Errorf("idle = %v (%+v), want %v with %q", j.verdict, j, tc.want, tc.note)
			}
		})
	}
	t.Run("exact value", func(t *testing.T) {
		j := judgeFake(t, itemIdle, fakeRun{frames: quiet, idleEnd: "alloc_bytes=48 allocs=3 gc_cycles=0"})
		if want := "分配 48 B（3 个对象），GC 0 次（6.0 s）"; !strings.Contains(j.value, want) || strings.Contains(j.notes, "没有 idle-end") {
			t.Errorf("idle = %+v, want value with %q and no approximation note", j, want)
		}
	})
	t.Run("malformed idle-end", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeRun(t, dir, "trading-1", fakeRun{frames: quiet, idleEnd: "alloc_bytes=x allocs=0 gc_cycles=0"})
		if _, err := readMatrixRun(filepath.Join(dir, "trading-1")); err == nil || !strings.Contains(err.Error(), "alloc_bytes") {
			t.Errorf("readMatrixRun = %v, want an alloc_bytes error", err)
		}
	})
}

func TestMatrixGC(t *testing.T) {
	// GOMAXPROCS 10 with one busy CPU: gcPerSecond of it is GC.
	busy := func(gcPerSecond float64) func(string, int) float64 {
		return func(name string, s int) float64 {
			switch name {
			case "/cpu/classes/total:cpu-seconds":
				return 10 * float64(s)
			case "/cpu/classes/idle:cpu-seconds":
				return 9 * float64(s)
			case "/cpu/classes/gc/total:cpu-seconds":
				return gcPerSecond * float64(s)
			}
			return 0
		}
	}
	for _, tc := range []struct {
		name string
		it   item
		run  fakeRun
		want verdict
	}{
		{"share", itemGCShare, fakeRun{frames: quiet(), metric: busy(0.05)}, met},
		{"share over", itemGCShare, fakeRun{frames: quiet(), metric: busy(0.051)}, exceeded},
		{"share without busy CPU", itemGCShare, fakeRun{frames: quiet()}, untested},
		{"overlap", itemGCOverlap, fakeRun{refresh: "8.333", frames: slowGC(1000, 1, 1)}, met},
		{"overlap over", itemGCOverlap, fakeRun{refresh: "8.333", frames: slowGC(1000, 2, 1)}, exceeded},
		{"slow frames without GC", itemGCOverlap, fakeRun{refresh: "8.333", frames: slowGC(1000, 5, 0)}, met},
		{"overlap too few frames", itemGCOverlap, fakeRun{refresh: "8.333", frames: slowGC(99, 0, 0)}, untested},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if j := judgeFake(t, tc.it, tc.run); j.verdict != tc.want {
				t.Errorf("%v = %v (%+v), want %v", tc.it, j.verdict, j, tc.want)
			}
		})
	}
	// gc CPU of GC per second, idle of it idle mark on spare Ps.
	withIdleMark := func(gc, idle float64) func(string, int) float64 {
		return func(name string, s int) float64 {
			if name == "/cpu/classes/gc/mark/idle:cpu-seconds" {
				return idle * float64(s)
			}
			return busy(gc)(name, s)
		}
	}
	for _, tc := range []struct {
		name         string
		run          fakeRun
		want         verdict
		value, notes string
	}{
		// 0.02 / 0.96 without idle mark meets the limit; 6% with it does not.
		{"idle mark excluded", fakeRun{frames: quiet(), metric: withIdleMark(0.06, 0.04)},
			met, "2.08%", "含空闲标记 6.00%，空闲标记占 4.00%"},
		{"over without idle mark", fakeRun{frames: quiet(), metric: withIdleMark(0.09, 0.04)},
			exceeded, "5.21%", "含空闲标记 9.00%，空闲标记占 4.00%"},
		{"no idle mark column", fakeRun{frames: quiet(), metric: withIdleMark(0.06, 0.04), noIdleMark: true},
			exceeded, "6.00%", "没有空闲标记列"},
		{"busy CPU all idle mark", fakeRun{frames: quiet(), metric: withIdleMark(1, 1)},
			untested, "", "扣除空闲标记后没有忙碌 CPU"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := judgeFake(t, itemGCShare, tc.run)
			if j.verdict != tc.want || j.value != tc.value || !strings.Contains(j.notes, tc.notes) {
				t.Errorf("got %+v, want %v %q with %q", j, tc.want, tc.value, tc.notes)
			}
		})
	}
}

func quiet() []fakeFrame { return steady(100, 1) }

// slowGC returns n frames whose last slow ones take 9 ms with gcPauses.
func slowGC(n, slow, gcPauses int) []fakeFrame {
	return measuredFrames(n, func(i int) fakeFrame {
		if i >= n-slow {
			return fakeFrame{frameMS: 9, gcPauses: gcPauses}
		}
		return fakeFrame{frameMS: 1, gcPauses: 1}
	})
}

func TestMatrixStartup(t *testing.T) {
	runs := func(ms ...string) []fakeRun {
		var r []fakeRun
		for _, v := range ms {
			r = append(r, fakeRun{startup: v, frames: quiet()})
		}
		return r
	}
	ten := func(last string) []fakeRun {
		return runs("300", "300", "300", "300", "300", "300", "300", "300", "400", last)
	}
	for _, tc := range []struct {
		name string
		runs []fakeRun
		want verdict
	}{
		{"met", ten("400"), met},
		{"over", ten("1200"), exceeded},
		{"too few runs", ten("400")[:9], untested},
		{"runs without startup_ms", append(ten("400")[:9], fakeRun{frames: quiet()}), untested},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if j := judgeFake(t, itemStartup, tc.runs...); j.verdict != tc.want {
				t.Errorf("startup = %v (%+v), want %v", j.verdict, j, tc.want)
			}
		})
	}
}

func TestMatrixRefresh(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rates []string
		want  float64
		note  string
	}{
		{"unknown", []string{""}, refreshUnknown, "60 Hz"},
		{"cap", []string{"4.167"}, refreshCap, ""},
		{"strictest run", []string{"16.667", "11.111"}, 11.111, ""},
		{"partly unknown", []string{"16.667", ""}, 16.667, "1 次运行刷新率未知"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := &matrixLoad{}
			for _, rate := range tc.rates {
				v, _ := parseNonNegative(rate)
				l.runs = append(l.runs, &matrixRun{interval: v})
			}
			iv, text := l.refresh()
			if iv != tc.want || !strings.Contains(text, tc.note) {
				t.Errorf("refresh = %v %q, want %v with %q", iv, text, tc.want, tc.note)
			}
		})
	}
}

func TestMatrixReport(t *testing.T) {
	dir := t.TempDir()
	writeFakeRun(t, dir, "trading-1", fakeRun{refresh: "8.333", frames: steady(200, 2)})
	writeFakeRun(t, dir, "trading-2", fakeRun{refresh: "16.667", frames: steady(200, 2)})
	writeFakeRun(t, dir, "image-cold-1", fakeRun{refresh: "8.333", frames: steady(200, 2)})
	if err := os.MkdirAll(filepath.Join(dir, "scroll-list-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := matrix(&b, dir); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"| 持续更新 | trading | 2 | 8.333 ms | 稳态帧 | 达标 | P95 2.000 ms（P50 2.000，P99 2.000，n=400）",
		"| 持续更新 | trading | 2 | 8.333 ms | 空闲 | 达标 |",
		"| 滚动 | scroll-list | 0 | — | 稳态帧 | 未测 | — | — | 未运行 |",
		"| 长跑 | longrun | 0 | — | 内存 | 未测 |",
		"| （未登记） | image-cold | 1 | 8.333 ms | 稳态帧 | 达标 |",
		"- scroll-list-1：0 profile sessions, want 1",
		"| trading-2 | darwin/arm64 |",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("matrix output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "notes") {
		t.Errorf("matrix read a directory that is not <load>-<n>:\n%s", out)
	}
}

// longrunFake is a run measured from 0 for minutes with a metrics.csv and
// an rss.csv sample every 10 s; its live heap and RSS move linearly from
// the first to the second value (MiB). Without rss it has no rss.csv.
func longrunFake(minutes float64, heap [2]float64, rss []float64) *matrixRun {
	total := minutes * 60000
	r := &matrixRun{
		samples: &table{columns: map[string]int{"t_s": 0, "/gc/heap/live:bytes": 1}},
		measure: []span{{0, total}},
	}
	for at := 0.0; at <= total; at += 10000 {
		f := at / total
		r.samples.rows = append(r.samples.rows, []string{fmt.Sprint(at / 1000), fmt.Sprint((heap[0] + f*(heap[1]-heap[0])) * (1 << 20))})
		if rss != nil {
			r.rss = append(r.rss, rssSample{at, (rss[0] + f*(rss[1]-rss[0])) * (1 << 20)})
		}
	}
	return r
}

func TestMatrixMemory(t *testing.T) {
	tests := []struct {
		name  string
		run   *matrixRun
		want  verdict
		notes string
	}{
		{"flat", longrunFake(30, [2]float64{100, 100}, []float64{300, 300}), met, ""},
		{"within slack", longrunFake(30, [2]float64{50, 53}, []float64{300, 330}), met, ""},
		{"heap grows", longrunFake(30, [2]float64{100, 200}, []float64{300, 300}), exceeded, ""},
		{"rss grows", longrunFake(30, [2]float64{100, 100}, []float64{300, 400}), exceeded, ""},
		{"no rss", longrunFake(30, [2]float64{100, 100}, nil), untested, "rss.csv"},
		{"heap grows without rss", longrunFake(30, [2]float64{100, 200}, nil), exceeded, ""},
		{"too short", longrunFake(20, [2]float64{100, 100}, []float64{300, 300}), untested, "25 分钟"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := &matrixLoad{name: "longrun", runs: []*matrixRun{tt.run}}
			j := l.judge(itemMemory, refreshUnknown)
			if j.verdict != tt.want || !strings.Contains(j.notes, tt.notes) {
				t.Fatalf("judgment = %+v, want %v with notes containing %q", j, tt.want, tt.notes)
			}
		})
	}
}

func TestMatrixReadsRSS(t *testing.T) {
	dir := t.TempDir()
	writeFakeRun(t, dir, "longrun-1", fakeRun{})
	start, err := time.Parse(time.RFC3339, matrixStart)
	if err != nil {
		t.Fatal(err)
	}
	csv := fmt.Sprintf("time_unix_ms,rss_bytes\n%d,1048576\n%d,2097152\n", start.UnixMilli()+2000, start.UnixMilli()+3000)
	if err := os.WriteFile(filepath.Join(dir, "longrun-1", "rss.csv"), []byte(csv), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := readMatrixRun(filepath.Join(dir, "longrun-1"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []rssSample{{2000, 1 << 20}, {3000, 2 << 20}}; !slices.Equal(r.rss, want) {
		t.Fatalf("rss = %v, want %v", r.rss, want)
	}
}

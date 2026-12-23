package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSummarize(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("run.txt", "program=demo\ngo=go1.27\nframes=5\nstartup_ms=137.500\n")
	header := "t_ms,window,gen,kind,committed,discrete_flush,frame_ms,build_ms,layout_ms,summarize_ms,paint_ms,semantics_ms,acquire_ms,render_ms,commit_ms,other_ms,alloc_bytes,alloc_objects,gc_cycle,gc_pauses,built,reused\n"
	write("frames.csv", header+
		"10,w1,1,build,1,0,20.000,12,4,1,1,1,0,1,0,0,4096,40,0,0,100,0\n"+
		"1000,w1,2,build,1,0,9.000,5,1,1,1,0,0,1,0,0,2048,20,1,1,10,90\n"+
		"1100,w1,3,build,1,0,3.000,1,1,0,0,0,0,1,0,0,1024,10,1,0,10,90\n"+
		"1150,w1,4,build,1,1,1.000,0.4,0.3,0.1,0.1,0,0,0,0.1,0,512,5,1,0,5,95\n"+
		"1200,w1,4,color,1,0,1.000,0,0,0,0.5,0,0,0.5,0,0,0,0,1,0,0,0\n"+
		"1300,w1,0,none,0,0,0.010,0,0,0,0,0,0,0,0,0.01,0,0,1,0,0,0\n"+
		"1400,w1,5,bui") // a killed run's partial row
	write("metrics.csv", "t_s,/gc/heap/allocs:bytes,/gc/heap/allocs:objects,/gc/heap/live:bytes,/gc/cycles/total:gc-cycles,"+
		"/cpu/classes/gc/total:cpu-seconds,/cpu/classes/idle:cpu-seconds,/cpu/classes/total:cpu-seconds\n"+
		"0.000,0,0,1048576,0,0,0,0\n"+
		"1.000,1048576,1000,2097152,1,0.1,1.0,2.0\n"+
		"2.000,2097152,2000,1048576,2,0.2,2.0,4.0\n")
	var out strings.Builder
	if err := summarize(&out, dir, options{from: 500 * time.Millisecond, budget: 8 * time.Millisecond, top: 5}); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{
		"| program | demo |",
		"| startup_ms | 137.500 |",
		"| build | 2 | 3.000 | 9.000 | 9.000 | 9.000 | 1.5 KiB | 15 | 1 |",
		"| produced | 3 | 3.000 | 9.000 | 9.000 | 9.000 | 1.0 KiB | 10 | 1 |",
		"| discrete_flush | 1 | 1.000 | 1.000 | 1.000 | 1.000 | 512 B | 5 | 0 |",
		"| color | 0.000 | 0.000 | 0.000 | 0.500 | 0.000 | 0.000 | 0.500 | 0.000 | 0.000 |",
		"| discrete_flush | 0.400 | 0.300 | 0.100 | 0.100 | 0.000 | 0.000 | 0.000 | 0.100 | 0.000 |",
		"1 of 3 produced frames (33.33%) took more than 8ms; 1 of them include a GC stop-the-world pause.",
		"| 1.000 | w1 | 2 | build | 9.000 | build 5.000 | 2.0 KiB | 1 |",
		"| allocation rate | 1.00 MiB/s, 1000 objects/s |",
		"| GC share of busy CPU | 10.00% |",
		"| live heap after GC | 1.00 MiB – 2.00 MiB, last 1.00 MiB |",
		"(no allocs.pprof)",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "## Input latency") {
		t.Errorf("a run without input columns has an input section:\n%s", s)
	}
}

func TestSummarizeGCIdleMark(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("run.txt", "program=demo\n")
	write("frames.csv", "t_ms,window,gen,kind,committed,frame_ms\n10,w1,1,build,1,3.000\n")
	// 1 busy CPU per second, 0.1 of it GC and 0.08 of that idle mark.
	write("metrics.csv", "t_s,/cpu/classes/gc/total:cpu-seconds,/cpu/classes/gc/mark/idle:cpu-seconds,/cpu/classes/idle:cpu-seconds,/cpu/classes/total:cpu-seconds\n"+
		"0.000,0,0,0,0\n"+
		"1.000,0.1,0.08,1.0,2.0\n")
	var out strings.Builder
	if err := summarize(&out, dir, options{budget: 8 * time.Millisecond, top: 5}); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{
		"| GC share of busy CPU without idle mark | 2.17% |",
		"| GC share of busy CPU with idle mark | 10.00% |",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
}

func TestSummarizeInput(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("run.txt", "program=demo\nos=windows/amd64\n")
	write("metrics.csv", "t_s\n0.000\n")
	header := "t_ms,window,gen,kind,frame_ms,input_continuous_ms,input_discrete_ms,input_continuous_glass_ms,input_discrete_glass_ms,input_events,input_wait_ms,input_fallbacks\n"
	write("frames.csv", header+
		"10,w1,1,build,1,3.000,,12.000,,2,0.500,0\n"+
		"20,w1,2,repaint,1,9.000,120.000,20.000,130.000,3,1.000,1\n"+
		"30,w1,3,build,1,,300.000,,,1,,1\n"+
		"40,w1,0,none,0,,,,,2,,0\n"+ // not handed off
		"50,w1,4,color,1,,,,,0,,0\n"+
		"60,w1,5,build,1,1200.000,,,,1,0.200,0\n"+
		"70,w1,6,build,1,8.300,,,,1,,0\n"+ // at the budget: not over it
		"80,w2,1,build,1,500.000,,,,1,,0\n") // another window
	var out strings.Builder
	if err := summarize(&out, dir, options{window: "w1", budget: 8300 * time.Microsecond, top: 5}); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{
		"Windows message times are in system ticks",
		"| to | frames | P50 ms | P95 ms | P99 ms | max ms | over 8.3ms |",
		"| handoff | 4 | 8.300 | 1200.000 | 1200.000 | 1200.000 | 2 (50.00%) |",
		"| screen | 2 | 12.000 | 20.000 | 20.000 | 20.000 | 2 (100.00%) |",
		"| to | frames | P50 ms | P95 ms | P99 ms | max ms | over 100 ms | over 250 ms |",
		"| handoff | 2 | 120.000 | 300.000 | 300.000 | 300.000 | 2 (100.00%) | 1 (50.00%) |",
		"| screen | 1 | 130.000 | 130.000 | 130.000 | 130.000 | 1 (100.00%) | 0 (0.00%) |",
		"| class | to | ≤1 | ≤2 | ≤4 | ≤8.3 | ≤16.7 | ≤33.3 | ≤50 | ≤100 | ≤250 | ≤500 | ≤1000 | >1000 |",
		"| continuous | handoff | 0 | 0 | 1 | 1 | 1 | 0 | 0 | 0 | 0 | 0 | 0 | 1 |",
		"| discrete | handoff | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 1 | 1 | 0 | 0 |",
		"| continuous | screen | 0 | 0 | 0 | 0 | 1 | 1 | 0 | 0 | 0 | 0 | 0 | 0 |",
		"10 inputs in 6 frames (per frame P50 1, max 3). Event to dispatch (input_wait_ms): P50 0.500 ms, P95 1.000 ms. " +
			"Started at dispatch for lack of a valid native time: 2 (20.00%). In frames that were not handed off: 2.",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}

	write("run.txt", "program=demo\nos=darwin/arm64\n")
	write("frames.csv", header+"10,w1,1,build,1,,,,,0,,0\n")
	out.Reset()
	if err := summarize(&out, dir, options{budget: 8300 * time.Microsecond, top: 5}); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "No platform input changed a frame.") || strings.Contains(s, "system ticks") {
		t.Errorf("summary of a run without input:\n%s", s)
	}
}

func TestSummarizeViews(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("run.txt", "program=demo\nwasted=1\n")
	write("frames.csv", "t_ms,window,gen,kind,frame_ms\n10,w1,1,build,2\n20,w1,2,build,2\n")
	write("metrics.csv", "t_s\n0.000\n")
	write("views.csv", "t_ms,window,gen,kind,type,owner,scope,cause,cause_id,runs,wasted,time_ms\n"+
		"10,w1,1,view,*app.list,,,new,,1,0,1.000\n"+
		"10,w1,1,component,\"*app.row[int,string]\",*app.list,list,owner,,40,0,2.000\n"+
		"10,w1,1,view,*app.cell,,a,new,,1,0,0.100\n"+
		"10,w1,1,view,*app.cell,,b,new,,1,0,0.100\n"+
		"20,w1,2,view,*app.list,,,event,list/sort,1,1,0.500\n"+
		"20,w1,2,component,\"*app.row[int,string]\",*app.list,list,owner,,40,30,2.000\n")
	var out strings.Builder
	if err := summarize(&out, dir, options{top: 5}); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{
		"84 runs.",
		"| component | *app.row[int,string] | *app.list | 80 | 2 | 38% | 4.000 | 50.0 | owner 100% |",
		"| view | *app.list |  | 2 | 2 | 50% | 1.500 | 750.0 | event 50%, new 50% |",
		"| view | *app.cell |  | 2 | 1 | 0% | 0.200 | 100.0 | new 100% |",
		"| event | list/sort | 1 | 1 | 100% | 0.500 |",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
}

func TestSummarizeImageWindow(t *testing.T) {
	dir := t.TempDir()
	data := map[string]string{
		"run.txt": "program=load\n",
		"frames.csv": "t_ms,window,gen,kind,frame_ms,layout_computes,gpu_image_uploads,gpu_image_bytes,gpu_image_cache_bytes\n" +
			"100,w2,1,build,2,2,3,3072,7000\n" +
			"1000,w1,2,build,8,4,8,4096,8000\n" +
			"1000,w2,2,build,1,1,2,2048,9000\n" +
			"2000,w2,3,build,4,5,6,8192,10000\n",
		"metrics.csv": "t_s\n0.000\n",
	}
	for name, contents := range data {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out strings.Builder
	opts := options{from: time.Second, to: 2 * time.Second, window: "w2", budget: 8 * time.Millisecond}
	if err := summarize(&out, dir, opts); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"| build | 1 | 1.000 |",
		"Layout computations: 1. GPU image uploads: 2 (2.0 KiB), peak context image cache: 8.8 KiB.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("summary lacks %q:\n%s", want, &out)
		}
	}
}

func TestSummarizeLatency(t *testing.T) {
	rows := &table{
		columns: map[string]int{"t_ms": 0, "kind": 1, "discrete_flush": 2, "latency_ms": 3},
		rows: [][]string{
			{"0", "build", "0", "100"},
			{"20", "build", "0", ""},
			{"30", "build", "0", "0"},
			{"35", "build", "1", "10"}, // discrete_flush must still be excluded
			{"40", "repaint", "0", "2"},
			{"45", "none", "0", "3"}, // presented resubmit row must be included
			{"50", "color", "0", "4"},
			{"60", "none", "0", ""},
		},
	}
	var out strings.Builder
	summarizeFrames(&out, rows, options{from: 10 * time.Millisecond})
	if s := out.String(); !strings.Contains(s, "Refresh signal to Present (latency_ms)") ||
		!strings.Contains(s, "| 4 | 2.000 | 4.000 | 4.000 |") {
		t.Fatalf("wrong latency summary:\n%s", s)
	}
	delete(rows.columns, "latency_ms")
	out.Reset()
	summarizeFrames(&out, rows, options{})
	if strings.Contains(out.String(), "latency_ms") {
		t.Fatalf("summary of an older run reported latency:\n%s", out.String())
	}
}

func TestSummarizeStartupBreakdown(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("run.txt", strings.Join([]string{
		"program=counter",
		"frame_scope=handoff",
		"render_executor=threaded",
		"startup_ms=140.000",
		"startup_before_profile_ms=80.000",
		"startup_after_profile_ms=60.000",
		"startup_pre_go_ms=15.000",
		"startup_pre_ui_init_ms=12.000",
		"startup_ui_init_to_run_ms=3.000",
		"startup_single_instance_ms=2.000",
		"startup_platform_ms=30.000",
		"startup_fonts_ms=25.000",
		"startup_app_ms=8.000",
		"startup_platform_run_ms=15.000",
		"startup_setup_ms=3.000",
		"startup_window_ms=15.000",
		"startup_first_frame_wait_ms=5.000",
		"startup_first_frame_ms=22.000",
		"startup_first_frame_ui_ms=9.000",
		"startup_first_frame_build_ms=4.000",
		"startup_first_frame_layout_ms=2.000",
		"startup_first_frame_paint_ms=1.000",
		"startup_first_frame_acquire_ms=3.000",
		"startup_first_frame_render_ms=8.000",
	}, "\n")+"\n")
	write("frames.csv", "t_ms,window,gen,kind,frame_ms\n10,w1,1,build,9\n")
	write("metrics.csv", "t_s\n0.000\n")

	var out strings.Builder
	if err := summarize(&out, dir, options{top: 5}); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{
		"## Startup",
		"| 1. Pre-Go / before ui.Run | 15.000 | 10.7% | OS start -> ui.Run |",
		"| 2. Platform & window init | 60.000 | 42.9% | newPlatform + plat.Run->ready + NewWindow/surface |",
		"| 3. Font init | 25.000 | 17.9% | NewFontSystem |",
		"| 4. App & first frame | 40.000 | 28.6% | single instance, app/setup, frame wait & submit |",
		"| Total (startup_ms) | 140.000 | 100.0% | OS process start -> first submit |",
		"### Startup timeline",
		"| **Before profile subtotal** | **80.000** | **57.1%** |",
		"| **After profile subtotal** | **60.000** | **42.9%** |",
		"Timeline sum check: 140.000 ms vs startup_ms 140.000 ms (delta +0.000 ms, ok).",
		"First frame detail (ADR-040): ui=9.000 ms, build=4.000 ms, layout=2.000 ms, paint=1.000 ms, acquire=3.000 ms, render=8.000 ms.",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
}

func TestSummarizeStartupDegraded(t *testing.T) {
	t.Run("missing_os_process_start", func(t *testing.T) {
		var out strings.Builder
		summarizeStartup(&out, map[string]string{
			"startup_after_profile_ms":  "40.000",
			"startup_ui_init_to_run_ms": "5.000",
			"startup_platform_ms":       "20.000",
			"startup_fonts_ms":          "10.000",
			"startup_first_frame_ms":    "12.000",
		})
		s := out.String()
		for _, want := range []string{
			"## Startup",
			"| 1. Pre-Go / before ui.Run | 5.000 | – | partial: ui_init_to_run |",
			"| 2. Platform & window init | 20.000 | – | partial: platform |",
			"| 3. Font init | 10.000 | – | NewFontSystem |",
			"Partial startup breakdown: 4/11 timeline steps recorded (recorded sum 47.000 ms).",
		} {
			if !strings.Contains(s, want) {
				t.Errorf("summary lacks %q:\n%s", want, s)
			}
		}
	})

	t.Run("no_startup_or_negative", func(t *testing.T) {
		var out strings.Builder
		summarizeStartup(&out, map[string]string{"program": "demo"})
		if out.Len() != 0 {
			t.Fatalf("expected empty output when no startup keys exist, got:\n%s", out.String())
		}
		summarizeStartup(&out, map[string]string{"startup_ms": "-1.000", "startup_platform_ms": "NaN"})
		if out.Len() != 0 {
			t.Fatalf("expected empty output on invalid startup keys, got:\n%s", out.String())
		}
		summarizeStartup(&out, map[string]string{"startup_unknown_ms": "12.345"})
		if out.Len() != 0 {
			t.Fatalf("expected empty output on unknown startup keys, got:\n%s", out.String())
		}
	})
}

func TestSummarizePresentationFeedback(t *testing.T) {
	summary := func(t *testing.T, frames string, opts options) string {
		t.Helper()
		dir := t.TempDir()
		for name, data := range map[string]string{
			"run.txt":     "program=demo\n",
			"frames.csv":  frames,
			"metrics.csv": "t_s\n0.000\n",
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		opts.top = 5
		var out strings.Builder
		if err := summarize(&out, dir, opts); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	const header = "t_ms,window,gen,kind,committed,discrete_flush,frame_ms,latency_ms,glass_ms,queue_ms,no_feedback\n"
	frames := header +
		"10,A,1,build,1,0,2.0,3.0,25.0,22.0,0\n" +
		"20,A,2,build,1,0,2.0,3.5,27.0,23.5,0\n" +
		"30,B,1,build,1,0,2.0,4.0,,,1\n" +
		"40,B,2,build,1,0,2.0,4.0,NaN,-1,1\n" +
		"45,A,3,build,1,1,0.8,9.0,99.0,90.0,1\n" + // discrete_flush must be excluded from latency & feedback
		"50,A,3,none,0,0,0.5,,,,0\n" + // unpresented none attempt stays excluded
		"55,A,3,none,0,0,0.2,3.2,29.0,25.0,0\n" + // presented resubmit row contributes glass/queue/latency
		"60,B,3,none,0,0,0.2,4.5,,,1\n" // presented resubmit row missing feedback counts

	s := summary(t, frames, options{})
	for _, want := range []string{
		"| produced | 4 | 2.000 | 2.000 | 2.000 | 2.000 |",
		"| 6 | 3.500 | 4.500 | 4.500 |",
		"### Refresh signal to Screen (glass_ms)\n\n| frames | P50 ms | P95 ms | P99 ms | max ms |\n| ---: | ---: | ---: | ---: | ---: |\n| 3 | 27.000 | 29.000 | 29.000 | 29.000 |",
		"### Present to Screen (queue_ms)\n\n| frames | P50 ms | P95 ms | P99 ms | max ms |\n| ---: | ---: | ---: | ---: | ---: |\n| 3 | 23.500 | 25.000 | 25.000 | 25.000 |",
		"Presented frames without feedback: 3.",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
	if s := summary(t, frames, options{window: "A"}); !strings.Contains(s, "Presented frames without feedback: 0.") {
		t.Errorf("window A counts other windows' missing feedback:\n%s", s)
	}
	unsupported := header + "10,A,1,build,1,0,2.0,3.0,,,0\n"
	if s := summary(t, unsupported, options{}); strings.Contains(s, "glass_ms") || strings.Contains(s, "without feedback") {
		t.Errorf("surface without feedback reported a feedback section:\n%s", s)
	}
}

func TestSummarizeProbe(t *testing.T) {
	const header = "frame_id,acquire_start_us,acquire_end_us,present_us,presented_raw_s,probe_presented_us,probe_read_gap_ns,feedback_presented_us,feedback_discarded\n"
	probe := func(t *testing.T, rows string) (string, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "present-probe.csv")
		if err := os.WriteFile(path, []byte(header+rows), 0o644); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		err := summarizeProbe(&out, path)
		return out.String(), err
	}
	// shownRow is a frame both sides saw on screen, skew µs apart.
	shownRow := func(id int, gapNS int, skew float64) string {
		start := float64(id) * 8333
		return fmt.Sprintf("%d,%.3f,%.3f,%.3f,12.000000000,%.3f,%d,%.3f,0\n",
			id, start, start+1, start+9000, start+25000, gapNS, start+25000+skew)
	}
	rows := shownRow(1, 500, 1) + // tight read at the gap limit, 1 µs apart: checked and within the limit
		shownRow(2, 200, -0.5) +
		"3,16700.000,16701.000,25600.000,0.000000000,,125,,1\n" + // not shown, both sides agree
		"4,25000.000,25001.000,33900.000,12.024000000,50000.000,125,,\n" + // shown, feedback missing
		"5,33400.000,33401.000,,,,,,\n" + // acquired, never presented
		"6,41700.000,41701.000,50600.000,,,,,\n" // still in flight at exit
	s, err := probe(t, rows)
	if err != nil {
		t.Fatalf("agreeing probe failed: %v\n%s", err, s)
	}
	for _, want := range []string{
		"| 6 | 3 | 1 | 1 | 1 |",
		"### Acquire start to Screen (probe)\n\n| frames | P50 ms | P95 ms | P99 ms | max ms |\n| ---: | ---: | ---: | ---: | ---: |\n| 3 | 25.000 | 25.000 | 25.000 | 25.000 |",
		"Probe agreement: 2 frames shown on both sides; 2 checked (probe read gap at most 500ns): max |feedback - probe| 1.000 µs, 0 over 1µs; 0 excluded (0 wide read gap, 0 unknown time; 0.00%, limit 1%); 0 disagree on discard, 1 shown without feedback.",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}

	// Frames with a wider read gap or an unknown time on either side are left
	// out of the 1 µs check but share the 1% limit: 1 of 100 passes, 2 fail.
	unknownFeedback := func(id int) string { // feedback not discarded, but without a time
		start := float64(id) * 8333
		return fmt.Sprintf("%d,%.3f,%.3f,%.3f,12.000000000,%.3f,125,,0\n", id, start, start+1, start+9000, start+25000)
	}
	unknownProbe := func(id int) string { // shown, but the probe could not convert its time
		start := float64(id) * 8333
		return fmt.Sprintf("%d,%.3f,%.3f,%.3f,12.000000000,,125,%.3f,0\n", id, start, start+1, start+9000, start+25000)
	}
	var tight strings.Builder
	for id := 1; id <= 98; id++ {
		tight.WriteString(shownRow(id, 400, 0.1))
	}
	for name, c := range map[string]struct {
		rows, want string
		ok         bool
	}{
		"one wide gap":       {shownRow(99, 400, 0.1) + shownRow(100, 501, 4), "1 excluded (1 wide read gap, 0 unknown time; 1.00%", true},
		"one unknown":        {shownRow(99, 400, 0.1) + unknownFeedback(100), "1 excluded (0 wide read gap, 1 unknown time; 1.00%", true},
		"two wide gaps":      {shownRow(99, 501, 0.1) + shownRow(100, 3000, 4), "2 excluded (2 wide read gap, 0 unknown time", false},
		"two unknown":        {unknownProbe(99) + unknownFeedback(100), "2 excluded (0 wide read gap, 2 unknown time", false},
		"wide gap + unknown": {shownRow(99, 501, 0.1) + unknownProbe(100), "2 excluded (1 wide read gap, 1 unknown time", false},
	} {
		s, err := probe(t, tight.String()+c.rows)
		if (err == nil) != c.ok || !strings.Contains(s, "100 frames shown on both sides") || !strings.Contains(s, c.want) {
			t.Errorf("%s: err=%v, want ok=%v and %q\n%s", name, err, c.ok, c.want, s)
		}
	}

	for name, rows := range map[string]string{
		"tight read over 1µs":   shownRow(1, 500, 1.001),
		"shown frame discarded": "1,100.000,100.500,9000.000,12.000000000,25100.000,125,,1\n",
		"hidden frame timed":    "1,100.000,100.500,9000.000,0.000000000,,125,25100.000,0\n",
		"nothing to compare":    "1,100.000,100.500,9000.000,12.000000000,25100.000,125,,\n",
		"only wide reads":       shownRow(1, 501, 0),
		"only unknown times":    unknownFeedback(1) + unknownProbe(2),
	} {
		if s, err := probe(t, rows); err == nil {
			t.Errorf("%s: no error\n%s", name, s)
		}
	}

	missingFeedbackRow := func(id int) string {
		start := float64(id) * 8333
		return fmt.Sprintf("%d,%.3f,%.3f,%.3f,12.024000000,%.3f,125,,\n", id, start, start+1, start+9000, start+25000)
	}
	makeShown := func(both, missing int) string {
		var b strings.Builder
		for i := 1; i <= both; i++ {
			b.WriteString(shownRow(i, 400, 0.1))
		}
		for i := 1; i <= missing; i++ {
			b.WriteString(missingFeedbackRow(both + i))
		}
		return b.String()
	}
	for name, tc := range map[string]struct {
		both, missing int
		ok            bool
		want          string
	}{
		"zero missing":        {100, 0, true, "0 shown without feedback."},
		"one tail missing":    {1, 1, true, "1 shown without feedback."},
		"two missing at 1pct": {198, 2, true, "2 shown without feedback."},
		"two missing over 1p": {197, 2, false, "missing presentation feedback"},
		"two missing of four": {2, 2, false, "missing presentation feedback"},
		"only missing":        {0, 1, false, "no frame has both"},
	} {
		s, err := probe(t, makeShown(tc.both, tc.missing))
		if (err == nil) != tc.ok {
			t.Errorf("missing feedback %s: err=%v, want ok=%v\n%s", name, err, tc.ok, s)
		}
		gotText := s
		if err != nil {
			gotText += "\n" + err.Error()
		}
		if !strings.Contains(gotText, tc.want) {
			t.Errorf("missing feedback %s: output lacks %q:\n%s", name, tc.want, gotText)
		}
	}
}

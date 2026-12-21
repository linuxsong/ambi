package main

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/ui"
)

func TestCheckFramesRequiresPresentationTiming(t *testing.T) {
	path := filepath.Join(t.TempDir(), "frames.csv")
	const header = "discrete_flush,latency_ms,glass_ms,queue_ms,no_feedback\n"
	for _, tc := range []struct {
		name, rows string
		want       int
		ok         bool
	}{
		{"short", "0,1,,,0\n", 2, false},
		{"no feedback", "0,,,,1\n", 1, false},
		{"invalid", "0,NaN,-2,+Inf,0\n", 1, false},
		{"flush only", "1,1,,,0\n", 1, false},
		{"present without screen feedback", "0,0,,,0\n", 1, true},
		{"screen", "0,,,,1\n0,,12.4,,0\n", 2, true},
		{"queue", "0,,,5.7,0\n", 1, true},
	} {
		if err := os.WriteFile(path, []byte(header+tc.rows), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := checkFrames(path, tc.want); (err == nil) != tc.ok {
			t.Errorf("%s: checkFrames = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

func TestParseDiagFlags(t *testing.T) {
	cfg, err := parseDiagFlags([]string{"-rows=100", "-active-row=20", "-duration=2s", "-frames=1800"})
	if err != nil {
		t.Fatalf("parseDiagFlags: %v", err)
	}
	if cfg.rows != 100 || cfg.activeRow != 19 || cfg.duration != 2*time.Second || cfg.frames != 1800 {
		t.Fatalf("unexpected parsed config: %+v", cfg)
	}
	if _, err := parseDiagFlags([]string{"-rows=10", "-active-row=11"}); err == nil {
		t.Fatal("expected out-of-range active-row to fail")
	}
}

func TestTableDiagViewBuilds3000RowsAndAnimatesRow20(t *testing.T) {
	cfg := defaultDiagConfig()
	view := newTableDiagView(cfg)
	h := ui.NewHeadless(view, ui.HeadlessOptions{
		Width:       cfg.width,
		Height:      cfg.height,
		ManualClock: true,
	})
	defer h.Close()

	if !h.Animating() {
		t.Fatal("expected live animation on row 20 bar")
	}
	before := h.Find("root/table/row-20/active-readout")
	if before == nil {
		t.Fatal("missing root/table/row-20/active-readout")
	}
	h.Advance(250 * time.Millisecond)
	after := h.Find("root/table/row-20/active-readout")
	if after == nil || after.Label == before.Label {
		t.Fatalf("expected row 20 active-readout to update across frames: before=%+v after=%+v", before, after)
	}
}

func TestDriverScheduleRandomizesWithinRounds(t *testing.T) {
	cfg, err := parseDriverFlags([]string{"-rounds=40", "-seed=7"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.frames != 1800 || !slices.Equal(cfg.conditions, []string{"inline", "threaded"}) {
		t.Fatalf("defaults: %+v", cfg)
	}
	rounds := cfg.schedule()
	firsts := map[string]int{}
	for _, order := range rounds {
		if len(order) != 2 || order[0] == order[1] {
			t.Fatalf("round %v does not run each condition once", order)
		}
		firsts[order[0]]++
	}
	if firsts["inline"] == 0 || firsts["threaded"] == 0 {
		t.Fatalf("order never varies across 40 rounds: %v", firsts)
	}
	if !slices.EqualFunc(rounds, cfg.schedule(), slices.Equal) {
		t.Fatal("the same seed gave another schedule")
	}
	if _, err := parseDriverFlags([]string{"-conditions=inline,vsync"}, io.Discard); err == nil {
		t.Fatal("unknown condition accepted")
	}
	if _, err := parseDriverFlags([]string{"-backend=vulkan"}, io.Discard); err == nil {
		t.Fatal("unknown backend accepted")
	}
	wgpuArgs := workloadBuildArgs("wgpu", "/tmp/app")
	if !slices.Equal(wgpuArgs, []string{"go", "build", "-tags", "ambi_metrics", "-o", "/tmp/app", "./internal/cmd/present-diag"}) {
		t.Fatalf("wgpu build args = %v", wgpuArgs)
	}
	metalArgs := workloadBuildArgs("metal", "/tmp/app")
	if !slices.Equal(metalArgs, []string{"go", "build", "-tags", "ambi_metrics,ambi_metal_native", "-o", "/tmp/app", "./internal/cmd/present-diag"}) {
		t.Fatalf("metal build args = %v", metalArgs)
	}
}

func TestCheckNoWGPUImage(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"empty", "\n", false},
		{"missing metal", "/usr/lib/libSystem.B.dylib\n", false},
		{"has wgpu", "/System/Library/Frameworks/Metal.framework/Metal\n/tmp/libwgpu_native.dylib\n", false},
		{"wgpu dir name ignored", "/tmp/libwgpu_dir/app\n/System/Library/Frameworks/Metal.framework/Metal\n", true},
		{"clean metal", "/System/Library/Frameworks/Metal.framework/Metal\n/usr/lib/libobjc.A.dylib\n", true},
	} {
		path := filepath.Join(dir, tc.name+".txt")
		if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := checkNoWGPUImage(path); (err == nil) != tc.ok {
			t.Errorf("%s: checkNoWGPUImage = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// savedFrameAALoadCSV is the exact benchstat CSV captured on 2026-11-26 23:51
// on M5 Pro under load 10-11 (commit a927637, A/A frame group, D2094).
const savedFrameAALoadCSV = `goos: darwin
goarch: arm64
pkg: github.com/linuxsong/ambi/ui
cpu: Apple M5 Pro
,base,,cand,,,
,sec/op,CI,sec/op,CI,vs base,P
Frame-2,0.0021623930000000003,31%,0.0021585825,27%,~,p=0.579 n=10
HoverFrame-2,3.6628500000000003e-05,69%,4.271800000000001e-05,28%,~,p=0.739 n=10
MotionFrame200-2,0.00010815250000000001,22%,0.000102509,16%,~,p=0.393 n=10
MotionFrame200Still-2,4.0174500000000006e-05,18%,3.712e-05,20%,~,p=0.280 n=10
SpinnerFrame-2,7.255550000000001e-05,29%,6.2281e-05,20%,~,p=0.190 n=10
BusyWindowRebuild-2,0.001086401,30%,0.0010260310000000002,29%,~,p=0.280 n=10
LargeTreeLabel-2,0.0043074375000000005,29%,0.0046306005,33%,~,p=0.971 n=10
LargeTreeRowViews-2,0.00017820900000000003,22%,0.000189809,31%,~,p=0.247 n=10
LargeTreeRowViewsAX-2,0.0002621845,36%,0.000273039,33%,~,p=0.912 n=10
LargeTreeRestart-2,0.0017994025,41%,0.001665125,36%,~,p=0.853 n=10
LargeTreeHover/300-2,1.6731e-05,55%,1.1646e-05,27%,~,p=0.218 n=10
LargeTreeHover/3000-2,1.27045e-05,76%,1.46205e-05,24%,~,p=0.436 n=10
LargeTreeHover/30000-2,1.5505e-05,25%,1.3021e-05,19%,~,p=0.190 n=10
ListHover/10000-2,1.8664000000000003e-05,37%,1.9153500000000002e-05,49%,~,p=0.739 n=10
ListHover/100000-2,1.6776000000000003e-05,54%,2.0441e-05,23%,~,p=0.393 n=10
LargeTreeHoverTransition/3000-2,1.03675e-05,38%,1.1556e-05,69%,~,p=0.631 n=10
LargeTreeHoverTransition/3000Tabs-2,1.3002500000000001e-05,49%,1.6215e-05,30%,~,p=0.280 n=10
ImageFrame/Retained-2,3.3520000000000003e-06,162%,2.8630000000000004e-06,112%,~,p=0.436 n=10
ImageFrame/Update-2,6.539500000000001e-06,149%,3.5830000000000003e-06,67%,~,p=0.075 n=10
LargeTreeClickRowViews/SplitFrames-2,0.00023610600000000003,38%,0.0002003355,45%,~,p=0.853 n=10
LargeTreeClickRowViews/ReturnToButton-2,0.0002390895,41%,0.00024439450000000005,31%,~,p=1.000 n=10
LargeTreeClickRowViews/ReenterList-2,0.0002440335,36%,0.000281263,39%,~,p=0.481 n=10
LargeTreeClickRowViewsSameFrame-2,0.000172275,25%,0.0002058265,41%,~,p=0.436 n=10
LargeTreeComponents/Owner-2,0.010590087500000001,24%,0.010760383000000002,20%,~,p=0.796 n=10
LargeTreeComponents/Hover-2,1.3957000000000002e-05,31%,1.3636000000000001e-05,26%,~,p=0.739 n=10
geomean,9.138194522448665e-05,,8.948367638789999e-05,,-2.08%,

,base,,cand,,,
,B/op,CI,B/op,CI,vs base,P
Frame-2,5.8571655e+06,0%,5.857166e+06,0%,~,p=0.752 n=10
HoverFrame-2,76598,0%,76598,0%,~,p=0.211 n=10
geomean,143123.0715161558,,143122.71427520888,,-0.00%,

,base,,cand,,,
,allocs/op,CI,allocs/op,CI,vs base,P
Frame-2,15660,0%,15660,0%,~,p=1.000 n=10
LargeTreeRowViewsAX-2,139,1%,138,1%,~,p=0.370 n=10
geomean,237.98803032429504,,237.91930694502304,,-0.03%,
`

const savedScrollAALoadCSV = `goos: darwin
goarch: arm64
pkg: github.com/linuxsong/ambi/ui
cpu: Apple M5 Pro
,base,,cand,,,
,sec/op,CI,sec/op,CI,vs base,P
ListScroll/uniform-2,6.16135e-05,4%,6.0685000000000006e-05,2%,~,p=0.280 n=10
ListScroll/variable-2,0.00014673000000000003,8%,0.000142654,7%,~,p=0.190 n=10
ListScroll/variable-rerender-2,0.000677109,9%,0.000674259,6%,~,p=0.481 n=10
geomean,0.00018292980072628966,,0.00018005175299300164,,-1.57%,

,base,,cand,,,
,B/op,CI,B/op,CI,vs base,P
ListScroll/uniform-2,268246,0%,268246,0%,~,p=1.000 n=10
ListScroll/variable-2,349844,0%,349846.5,0%,~,p=0.497 n=10
ListScroll/variable-rerender-2,574007,0%,574021,0%,~,p=0.093 n=10
geomean,377666.35006398853,,377670.3200714459,,+0.00%,

,base,,cand,,,
,allocs/op,CI,allocs/op,CI,vs base,P
ListScroll/uniform-2,471,0%,471,0%,~,p=1.000 n=10
ListScroll/variable-2,730,0%,730,0%,~,p=1.000 n=10
ListScroll/variable-rerender-2,28711,0%,28711,0%,~,p=1.000 n=10
geomean,2145.181430092492,,2145.181430092492,,+0.00%,
`

// TestJudgeBenchCSVEquivalenceWithLegacy verifies that with the noise gate
// disabled (NoisePct: 0), JudgeBenchCSV produces the exact four original
// verdicts of scripts/bench-ab.sh: FAIL, NOTE, SHORT, and ALLOC1.
func TestJudgeBenchCSVEquivalenceWithLegacy(t *testing.T) {
	t.Parallel()
	synthetic := `goos: darwin
goarch: arm64
,base,,cand,,,
,sec/op,CI,sec/op,CI,vs base,P
Regress-2,0.0010,2%,0.00115,2%,+15.00%,p=0.001 n=10
Explain-2,0.0010,2%,0.00107,2%,+7.00%,p=0.010 n=10
ShortFast-2,0.000010,2%,0.000012,2%,+20.00%,p=0.001 n=10
SmallBump-2,0.0010,2%,0.00103,2%,+3.00%,p=0.020 n=10
Faster-2,0.0010,2%,0.00080,2%,-20.00%,p=0.001 n=10
Insignificant-2,0.0010,2%,0.00120,2%,~,p=0.500 n=10
geomean,0.0010,,0.0011,,+10.00%,

,base,,cand,,,
,allocs/op,CI,allocs/op,CI,vs base,P
OffByOne-2,7075,0%,7076,0%,+0.01%,p=0.001 n=10
MoreAllocs-2,100,0%,105,0%,+5.00%,p=0.001 n=10
FewerAllocs-2,100,0%,95,0%,-5.00%,p=0.001 n=10

,base,,cand,,,
,B/op,CI,B/op,CI,vs base,P
MoreBytes-2,1024,0%,1088,0%,+6.25%,p=0.001 n=10
LessBytes-2,1024,0%,960,0%,-6.25%,p=0.001 n=10
`
	rows, err := ParseBenchCSV(strings.NewReader(synthetic))
	if err != nil {
		t.Fatal(err)
	}
	for _, emptyCSV := range []string{"", "goos: darwin\n,base,,cand,,,\n,sec/op,CI,sec/op,CI,vs base,P\n"} {
		if _, err := ParseBenchCSV(strings.NewReader(emptyCSV)); err == nil {
			t.Fatalf("ParseBenchCSV(%q) succeeded, want error on 0 comparison rows", emptyCSV)
		}
	}

	verdicts := JudgeBenchCSV(rows, JudgeOptions{
		FailPct:     10,
		NotePct:     5,
		NoisePct:    0, // legacy equivalence check
		ShortNS:     50000,
		CurCount:    30,
		ShortCount:  5000,
		TieredRerun: false,
		JudgeTiming: true,
	})

	type pair struct {
		kind BenchVerdictKind
		unit string
		name string
	}
	got := make([]pair, 0, len(verdicts))
	for _, v := range verdicts {
		got = append(got, pair{v.Kind, v.Unit, v.Name})
	}
	want := []pair{
		{VerdictFail, "sec/op", "Regress-2"},
		{VerdictNote, "sec/op", "Explain-2"},
		{VerdictShort, "sec/op", "ShortFast-2"},
		{VerdictAlloc1, "allocs/op", "OffByOne-2"},
		{VerdictNote, "allocs/op", "MoreAllocs-2"},
		{VerdictNote, "B/op", "MoreBytes-2"},
	}
	if len(got) != len(want) {
		t.Fatalf("verdicts = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("verdict[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}

	// On the saved high-load A/A frame CSV, legacy mode (NoisePct=0) reports 0 verdicts.
	frameRows, err := ParseBenchCSV(strings.NewReader(savedFrameAALoadCSV))
	if err != nil {
		t.Fatal(err)
	}
	legacyFrame := JudgeBenchCSV(frameRows, JudgeOptions{
		FailPct:     10,
		NotePct:     5,
		NoisePct:    0,
		ShortNS:     50000,
		CurCount:    30,
		ShortCount:  5000,
		TieredRerun: false,
		JudgeTiming: true,
	})
	if len(legacyFrame) != 0 {
		t.Fatalf("legacy mode on saved A/A frame CSV expected 0 verdicts, got %+v", legacyFrame)
	}
}

func TestBenchBuildArgsEnableViewBuildsOnlyForHover(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"internal/loads/hover", "./internal/loads/hover/", "internal/loads/scroll", "ui"} {
		want := []string{"test", "-c", "-trimpath", "-o", "bench.test"}
		if strings.Contains(dir, "loads/hover") {
			want = append(want, "-tags", "ambi_metrics")
		}
		want = append(want, "./"+dir)
		if got := benchBuildArgs(dir, "bench.test"); !slices.Equal(got, want) {
			t.Errorf("benchBuildArgs(%q) = %q, want %q", dir, got, want)
		}
	}
}

func TestNoiseGateOnSavedHighLoadAA(t *testing.T) {
	t.Parallel()
	frameRows, err := ParseBenchCSV(strings.NewReader(savedFrameAALoadCSV))
	if err != nil {
		t.Fatal(err)
	}

	// Without rerun (CurCount: 0), all 25 sec/op entries in frame.csv exceed the default 8% CI gate.
	verdictsNoShort := JudgeBenchCSV(frameRows, JudgeOptions{
		FailPct:     10,
		NotePct:     5,
		NoisePct:    8,
		ShortNS:     50000,
		CurCount:    0,
		ShortCount:  5000,
		JudgeTiming: true,
	})
	noiseCount := 0
	for _, v := range verdictsNoShort {
		if v.Kind != VerdictNoise {
			t.Errorf("unexpected non-noise verdict on A/A frame CSV: %+v", v)
		}
		noiseCount++
	}
	if noiseCount != 25 {
		t.Fatalf("expected all 25 sec/op rows in saved frame CSV to fail noise gate, got %d", noiseCount)
	}

	// With legacy short rerun only (TieredRerun: false), short benchmarks (<50us) route to 5000x
	// with ShortReason == "noise", while longer benchmarks report NOISE immediately.
	verdictsWithShort := JudgeBenchCSV(frameRows, JudgeOptions{
		FailPct:     10,
		NotePct:     5,
		NoisePct:    5,
		ShortNS:     50000,
		CurCount:    30,
		ShortCount:  5000,
		TieredRerun: false,
		JudgeTiming: true,
	})
	shortNoise := 0
	directNoise := 0
	for _, v := range verdictsWithShort {
		switch v.Kind {
		case VerdictShort:
			if v.ShortReason != "noise" || v.RerunCount != 5000 {
				t.Errorf("expected ShortReason=noise RerunCount=5000, got %+v", v)
			}
			shortNoise++
		case VerdictNoise:
			directNoise++
		default:
			t.Errorf("unexpected verdict: %+v", v)
		}
	}
	if shortNoise == 0 || directNoise == 0 || shortNoise+directNoise != 25 {
		t.Fatalf("shortNoise=%d directNoise=%d, want both >0 and sum=25", shortNoise, directNoise)
	}

	// With TieredRerun: true on 30x frame CSV, all 25 rows (<20ms) route to tiered fixed-count reruns.
	verdictsTiered := JudgeBenchCSV(frameRows, JudgeOptions{
		FailPct:     10,
		NotePct:     5,
		NoisePct:    5,
		ShortNS:     50000,
		CurCount:    30,
		ShortCount:  5000,
		TieredRerun: true,
		JudgeTiming: true,
	})
	if len(verdictsTiered) != 25 {
		t.Fatalf("tiered verdicts count = %d, want 25", len(verdictsTiered))
	}
	for _, v := range verdictsTiered {
		if v.Kind != VerdictShort || v.ShortReason != "noise" || v.RerunCount <= 30 {
			t.Errorf("expected tiered VerdictShort rerun >30, got %+v", v)
		}
	}

	// Saved scroll CSV (20000x): uniform (4%/2%) passes 5%, variable (8%/7%) and variable-rerender (9%/6%) fail.
	// Even with TieredRerun: true, CurCount=20000 is above all rerun tiers so they emit VerdictNoise directly.
	scrollRows, err := ParseBenchCSV(strings.NewReader(savedScrollAALoadCSV))
	if err != nil {
		t.Fatal(err)
	}
	scrollVerdicts := JudgeBenchCSV(scrollRows, JudgeOptions{
		FailPct:     10,
		NotePct:     5,
		NoisePct:    5,
		ShortNS:     50000,
		CurCount:    20000,
		ShortCount:  5000,
		TieredRerun: true,
		JudgeTiming: true,
	})
	if len(scrollVerdicts) != 2 || scrollVerdicts[0].Kind != VerdictNoise || scrollVerdicts[0].Name != "ListScroll/variable-2" || scrollVerdicts[1].Kind != VerdictNoise || scrollVerdicts[1].Name != "ListScroll/variable-rerender-2" {
		t.Fatalf("scroll noise verdicts = %+v", scrollVerdicts)
	}
}

func TestNoiseGateEdgeCasesAndNeverMasksRegression(t *testing.T) {
	t.Parallel()
	csvData := `goos: darwin
,base,,cand,,,
,sec/op,CI,sec/op,CI,vs base,P
EmptyCI-2,0.0010,,0.0010,2%,~,p=0.500 n=10
InfCI-2,0.0010,∞,0.0010,2%,~,p=0.500 n=10
BadCI-2,0.0010,n/a,0.0010,2%,~,p=0.500 n=10
Clean-2,0.0010,5%,0.0010,4.9%,~,p=0.500 n=10
RealRegressionNoisy-2,0.0010,12%,0.00120,12%,+20.00%,p=0.001 n=10
`
	rows, err := ParseBenchCSV(strings.NewReader(csvData))
	if err != nil {
		t.Fatal(err)
	}
	verdicts := JudgeBenchCSV(rows, JudgeOptions{
		FailPct:     10,
		NotePct:     5,
		NoisePct:    5,
		ShortNS:     50000,
		CurCount:    0,
		ShortCount:  5000,
		JudgeTiming: true,
	})
	got := map[string]BenchVerdictKind{}
	for _, v := range verdicts {
		got[v.Name] = v.Kind
	}
	if got["EmptyCI-2"] != VerdictNoise || got["InfCI-2"] != VerdictNoise || got["BadCI-2"] != VerdictNoise {
		t.Errorf("invalid/empty/inf CI must be treated as unjudged NOISE: %+v", got)
	}
	if _, exists := got["Clean-2"]; exists {
		t.Errorf("Clean-2 (CI <= 5%%) should pass, got %v", got["Clean-2"])
	}
	if got["RealRegressionNoisy-2"] != VerdictFail {
		t.Errorf("significant >10%% regression must remain FAIL even when noisy, got %v", got["RealRegressionNoisy-2"])
	}
}

func TestAllocationGrowthUsesCentersAfterBenchstatSignificance(t *testing.T) {
	t.Parallel()
	const data = `,allocs/op,CI,allocs/op,CI,vs base,P
FromZero,0,0%,2,0%,?,p=0.000 n=10
OneFromZero,0,0%,1,0%,?,p=0.000 n=10
Rounded,28711,0%,28712,0%,+0.00%,p=0.000 n=10
Noise,0,0%,2,50%,~,p=0.500 n=10
Less,28712,0%,28711,0%,-0.00%,p=0.000 n=10
,B/op,CI,B/op,CI,vs base,P
ZeroBytes,0,0%,64,0%,?,p=0.000 n=10
RoundedBytes,1e6,0%,1000001,0%,+0.00%,p=0.000 n=10
NoiseBytes,1e6,0%,1000001,0%,~,p=0.500 n=10
`
	rows, err := ParseBenchCSV(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, v := range JudgeBenchCSV(rows, JudgeOptions{}) {
		got = append(got, v.Name+"="+string(v.Kind))
	}
	want := []string{"FromZero=NOTE", "OneFromZero=ALLOC1", "Rounded=ALLOC1", "ZeroBytes=NOTE", "RoundedBytes=NOTE"}
	if !slices.Equal(got, want) {
		t.Fatalf("allocation verdicts = %v, want %v", got, want)
	}
}

func TestBenchCSVRejectsMissingSideAlongsideGoodRows(t *testing.T) {
	t.Parallel()
	const paired = `,sec/op,CI,sec/op,CI,vs base,P
RenderBatchedGridWebGPUTest/batched_flat-2,1,0%,1,0%,~,p=1.000 n=10
`
	for _, row := range []string{
		"RenderFrame-2,1,0%", "RenderFrame-2,,,1,0%",
		"RenderFrame-2,1,0%,,,,", "RenderFrame-2,,,1,0%,,",
		",B/op,CI\nRenderFrame-2,64,0%",
	} {
		if _, err := ParseBenchCSV(strings.NewReader(paired + row)); err == nil || !strings.Contains(err.Error(), "RenderFrame-2") {
			t.Errorf("incomplete row %q: got %v", row, err)
		}
	}
}

func TestNoiseGateBeforeTimingNote(t *testing.T) {
	t.Parallel()
	opts := JudgeOptions{JudgeTiming: true, FailPct: 10, NotePct: 5, NoisePct: 8}
	for _, tc := range []struct {
		delta, baseCI, candCI string
		want                  BenchVerdictKind
	}{
		{"+5%", "9%", "1%", VerdictNoise},
		{"+7%", "1%", "", VerdictNoise},
		{"+10%", "1%", "9%", VerdictNoise},
		{"+10%", "8%", "1%", VerdictNote},
		{"+11%", "9%", "9%", VerdictFail},
	} {
		row := BenchRow{Unit: "sec/op", VsBase: tc.delta, BaseCI: tc.baseCI, CandCI: tc.candCI}
		if got := JudgeBenchCSV([]BenchRow{row}, opts); len(got) != 1 || got[0].Kind != tc.want {
			t.Errorf("delta %s, CI %q/%q: got %+v, want only %s", tc.delta, tc.baseCI, tc.candCI, got, tc.want)
		}
	}
}

func TestRenderCoverageRequiresSelectedNativeBenchmarks(t *testing.T) {
	t.Parallel()
	rows := []BenchRow{{Name: "RenderBatchedGridWebGPUTest/batched_flat-2", Unit: "sec/op"}}
	if err := checkRenderCoverage(rows, "^Benchmark"); err == nil {
		t.Fatal("simulated backend alone passed render")
	}
	rows = append(rows, BenchRow{Name: "RenderFrame-2", Unit: "sec/op"})
	if err := checkRenderCoverage(rows, "^Benchmark"); err == nil {
		t.Fatal("partial native coverage passed the full group")
	}
	if err := checkRenderCoverage(rows, "^BenchmarkRenderFrame$"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ImageUpdateRender-2", "LayerComposite/layer-2", "LayerCompositePerspective/direct/frame-2",
		"RenderBatchedGrid/batched_flat-2", "RenderNestedRoundedClips/depth=1-2"} {
		rows = append(rows, BenchRow{Name: name, Unit: "sec/op"})
	}
	if err := checkRenderCoverage(rows, "^Benchmark"); err != nil {
		t.Fatal(err)
	}
}
func TestSplitJudgmentSkipsTimingJudgesAllocations(t *testing.T) {
	t.Parallel()
	csvData := `goos: darwin
,base,,cand,,,
,sec/op,CI,sec/op,CI,vs base,P
Slow-2,0.0010,40%,0.00150,40%,+50.00%,p=0.001 n=10

,base,,cand,,,
,allocs/op,CI,allocs/op,CI,vs base,P
AllocBump-2,100,0%,101,0%,+1.00%,p=0.001 n=10

,base,,cand,,,
,B/op,CI,B/op,CI,vs base,P
ByteBump-2,1024,0%,2048,0%,+100.00%,p=0.001 n=10
`
	rows, err := ParseBenchCSV(strings.NewReader(csvData))
	if err != nil {
		t.Fatal(err)
	}
	verdicts := JudgeBenchCSV(rows, JudgeOptions{
		FailPct:     10,
		NotePct:     5,
		NoisePct:    5,
		ShortNS:     50000,
		CurCount:    30,
		ShortCount:  5000,
		TieredRerun: true,
		JudgeTiming: false, // battery / low power / high load / other benchmarks
	})
	if len(verdicts) != 2 {
		t.Fatalf("expected only allocation verdicts when JudgeTiming=false, got %+v", verdicts)
	}
	if verdicts[0].Kind != VerdictAlloc1 || verdicts[0].Unit != "allocs/op" {
		t.Errorf("verdict[0] = %+v, want ALLOC1", verdicts[0])
	}
	if verdicts[1].Kind != VerdictNote || verdicts[1].Unit != "B/op" {
		t.Errorf("verdict[1] = %+v, want B/op NOTE", verdicts[1])
	}
}

func TestEvaluateTimingPreconditions(t *testing.T) {
	t.Parallel()
	baseNow := time.Unix(1_700_000_000, 0)

	t.Run("on_battery_skips_wait", func(t *testing.T) {
		slept := false
		probe := BenchHostProbe{
			OnBattery:      func() (bool, error) { return true, nil },
			LowPowerMode:   func() (bool, error) { return false, nil },
			LoadAvg:        func() (float64, string, bool) { return 9.0, "9.0 8.0 7.0", true },
			HeavyWorkloads: func(int) []string { return nil },
			Sleep:          func(time.Duration) { slept = true },
		}
		var out bytes.Buffer
		reasons, err := evaluateTimingPreconditions(context.Background(), BenchSettings{
			RequireAC: true,
			MaxLoad:   3.0,
			Wait:      5 * time.Minute,
		}, probe, func() time.Time { return baseNow }, 1, &out)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(reasons) != 1 || !strings.Contains(reasons[0], "on battery") {
			t.Fatalf("reasons = %v, want on battery", reasons)
		}
		if slept {
			t.Fatal("should not sleep waiting for load when already on battery")
		}
	})

	t.Run("low_power_mode", func(t *testing.T) {
		probe := BenchHostProbe{
			OnBattery:      func() (bool, error) { return false, nil },
			LowPowerMode:   func() (bool, error) { return true, nil },
			LoadAvg:        func() (float64, string, bool) { return 0.5, "0.5 0.5 0.5", true },
			HeavyWorkloads: func(int) []string { return nil },
			Sleep:          func(time.Duration) {},
		}
		var out bytes.Buffer
		reasons, err := evaluateTimingPreconditions(context.Background(), BenchSettings{
			RequireAC: true,
			MaxLoad:   3.0,
			Wait:      time.Minute,
		}, probe, func() time.Time { return baseNow }, 1, &out)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(reasons) != 1 || !strings.Contains(reasons[0], "Low Power Mode") {
			t.Fatalf("reasons = %v, want Low Power Mode", reasons)
		}
	})

	t.Run("low_power_mode_without_require_ac", func(t *testing.T) {
		slept := false
		probe := BenchHostProbe{
			OnBattery:      func() (bool, error) { return true, nil },
			LowPowerMode:   func() (bool, error) { return true, nil },
			LoadAvg:        func() (float64, string, bool) { return 9.0, "9.0 8.0 7.0", true },
			HeavyWorkloads: func(int) []string { return nil },
			Sleep:          func(time.Duration) { slept = true },
		}
		var out bytes.Buffer
		reasons, err := evaluateTimingPreconditions(context.Background(), BenchSettings{
			RequireAC: false,
			MaxLoad:   3.0,
			Wait:      time.Minute,
		}, probe, func() time.Time { return baseNow }, 1, &out)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(reasons) != 1 || !strings.Contains(reasons[0], "Low Power Mode") {
			t.Fatalf("reasons = %v, want Low Power Mode", reasons)
		}
		if slept {
			t.Fatal("should not sleep waiting for load when Low Power Mode is on")
		}
	})

	t.Run("on_battery_without_require_ac_waits_for_load", func(t *testing.T) {
		cur := baseNow
		polls := 0
		probe := BenchHostProbe{
			OnBattery:    func() (bool, error) { return true, nil },
			LowPowerMode: func() (bool, error) { return false, nil },
			LoadAvg: func() (float64, string, bool) {
				polls++
				if polls < 2 {
					return 5.5, "5.5 5.0 4.5", true
				}
				return 1.2, "1.2 2.0 3.0", true
			},
			HeavyWorkloads: func(int) []string { return nil },
			Sleep:          func(d time.Duration) { cur = cur.Add(d) },
		}
		var out bytes.Buffer
		reasons, err := evaluateTimingPreconditions(context.Background(), BenchSettings{
			RequireAC: false,
			MaxLoad:   3.0,
			Wait:      time.Minute,
		}, probe, func() time.Time { return cur }, 1, &out)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(reasons) != 0 {
			t.Fatalf("expected battery without Low Power Mode to pass after load dropped, got %v", reasons)
		}
		if polls != 2 {
			t.Fatalf("polls = %d, want 2", polls)
		}
	})

	t.Run("load_drops_before_timeout", func(t *testing.T) {
		cur := baseNow
		polls := 0
		probe := BenchHostProbe{
			OnBattery:    func() (bool, error) { return false, nil },
			LowPowerMode: func() (bool, error) { return false, nil },
			LoadAvg: func() (float64, string, bool) {
				polls++
				if polls < 3 {
					return 5.5, "5.5 5.0 4.5", true
				}
				return 1.2, "1.2 2.0 3.0", true
			},
			HeavyWorkloads: func(int) []string { return nil },
			Sleep:          func(d time.Duration) { cur = cur.Add(d) },
		}
		var out bytes.Buffer
		reasons, err := evaluateTimingPreconditions(context.Background(), BenchSettings{
			RequireAC: true,
			MaxLoad:   3.0,
			Wait:      time.Minute,
		}, probe, func() time.Time { return cur }, 1, &out)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(reasons) != 0 {
			t.Fatalf("expected quiet host after load dropped, got %v", reasons)
		}
		if polls != 3 {
			t.Fatalf("polls = %d, want 3", polls)
		}
	})

	t.Run("load_timeout_returns_unjudged", func(t *testing.T) {
		cur := baseNow
		probe := BenchHostProbe{
			OnBattery:      func() (bool, error) { return false, nil },
			LowPowerMode:   func() (bool, error) { return false, nil },
			LoadAvg:        func() (float64, string, bool) { return 8.4, "8.4 7.2 6.0", true },
			HeavyWorkloads: func(int) []string { return []string{"999 TestIncrementalRandom"} },
			Sleep:          func(d time.Duration) { cur = cur.Add(d) },
		}
		var out bytes.Buffer
		reasons, err := evaluateTimingPreconditions(context.Background(), BenchSettings{
			RequireAC: true,
			MaxLoad:   3.0,
			Wait:      30 * time.Second,
		}, probe, func() time.Time { return cur }, 1, &out)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(reasons) != 2 {
			t.Fatalf("expected load and heavy workload reasons, got %v", reasons)
		}
	})
}

func TestBenchSingleRegex(t *testing.T) {
	t.Parallel()
	got := benchSingleRegex("LargeTreeValueOwner/Plain/3000-2", 2)
	want := `^BenchmarkLargeTreeValueOwner$/^Plain$/^3000$`
	if got != want {
		t.Fatalf("benchSingleRegex = %q, want %q", got, want)
	}
	gotMeta := benchSingleRegex("Foo+Bar(1)/a.b-2", 2)
	wantMeta := `^BenchmarkFoo\+Bar\(1\)$/^a\.b$`
	if gotMeta != wantMeta {
		t.Fatalf("benchSingleRegex(meta) = %q, want %q", gotMeta, wantMeta)
	}
}

func TestRunBenchEndToEndBatteryAndNoiseGate(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("shell mock benchstat requires unix")
	}
	repo := initBenchTestGitRepo(t)
	stateDir := t.TempDir()

	// Create a fake benchstat script that emits whatever CSV is in MOCK_CSV_FILE.
	mockBenchstat := filepath.Join(t.TempDir(), "mock-benchstat.sh")
	script := `#!/usr/bin/env bash
for a in "$@"; do
  if [[ $a == csv ]]; then
    cat "$MOCK_CSV_FILE"
    exit 0
  fi
done
echo "mock benchstat table"
`
	if err := os.WriteFile(mockBenchstat, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	host := runtime.GOOS + "/" + runtime.GOARCH

	runScenario := func(name string, csvBody string, probe BenchHostProbe, extraEnv ...string) (int, string) {
		t.Helper()
		csvFile := filepath.Join(t.TempDir(), "out.csv")
		if err := os.WriteFile(csvFile, []byte(csvBody), 0o644); err != nil {
			t.Fatal(err)
		}
		outDir := filepath.Join(stateDir, "out-"+name)
		lockPath := filepath.Join(stateDir, "exclusive.lock")
		env := append([]string{
			"HOME=" + stateDir,
			"PATH=" + os.Getenv("PATH"),
			"MOCK_CSV_FILE=" + csvFile,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
			"AMBI_TEST_LOCK_FILE=" + lockPath,
			"AMBI_TEST_BENCH_HOSTS=" + host,
			"AMBI_TEST_BENCH_GROUPS=demo",
			"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
			"AMBI_TEST_BENCH_ROUNDS=1",
			"AMBI_TEST_BENCH_FORCE=1",
			"AMBI_TEST_BENCH_NOISE_PCT=5",
			"AMBI_TEST_BENCH_MAX_LOAD=3.0",
			"AMBI_TEST_BENCH_WAIT=0",
			"AMBI_TEST_BENCHSTAT=" + mockBenchstat,
		}, extraEnv...)
		cfg, err := LoadConfig(DefaultManifest(), env)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
		if err != nil {
			t.Fatal(err)
		}
		r.BenchProbe = probe
		rc := r.RunBench(repo, "HEAD", nil, outDir, &out)
		if held, _, err := ProbeExclusiveLock(lockPath); err != nil || held {
			t.Errorf("%s: exclusive lock still held after RunBench (held=%v err=%v)", name, held, err)
		}
		if _, err := os.Stat(lockMetaPath(lockPath)); !os.IsNotExist(err) {
			t.Errorf("%s: lock metadata leaked", name)
		}
		return rc, out.String()
	}

	cleanProbe := BenchHostProbe{
		OnBattery:       func() (bool, error) { return false, nil },
		LowPowerMode:    func() (bool, error) { return false, nil },
		LoadAvg:         func() (float64, string, bool) { return 0.8, "0.80 0.70 0.60", true },
		OtherBenchmarks: func(int) []string { return nil },
		HeavyWorkloads:  func(int) []string { return nil },
		Sleep:           func(time.Duration) {},
	}

	cleanCSV := `goos: darwin
,base,,cand,,,
,sec/op,CI,sec/op,CI,vs base,P
Demo-2,0.0010,2%,0.0010,2%,~,p=0.500 n=10

,base,,cand,,,
,B/op,CI,B/op,CI,vs base,P
Demo-2,64,0%,64,0%,~,p=1.000 n=10

,base,,cand,,,
,allocs/op,CI,allocs/op,CI,vs base,P
Demo-2,1,0%,1,0%,~,p=1.000 n=10
`

	// 1. Default (no RequireAC): on battery without Low Power Mode judges both allocation and timing -> exit 0.
	battProbe := cleanProbe
	battProbe.OnBattery = func() (bool, error) { return true, nil }
	rc, out := runScenario("battery_default_pass", cleanCSV, battProbe)
	if rc != 0 {
		t.Fatalf("battery default rc = %d, want 0\n%s", rc, out)
	}
	if !strings.Contains(out, "bench: allocation: pass") || !strings.Contains(out, "bench: timing: pass") {
		t.Fatalf("battery default output missing pass report:\n%s", out)
	}

	// 1a. Low Power Mode (even without RequireAC): allocation is judged (pass), timing is unjudged -> exit 2.
	lpmProbe := cleanProbe
	lpmProbe.LowPowerMode = func() (bool, error) { return true, nil }
	rc, out = runScenario("low_power_mode", savedFrameAALoadCSV, lpmProbe)
	if rc != 2 {
		t.Fatalf("low power mode rc = %d, want 2\n%s", rc, out)
	}
	if !strings.Contains(out, "bench: allocation: pass") || !strings.Contains(out, "bench: timing: unjudged (Low Power Mode") {
		t.Fatalf("low power mode output missing split report:\n%s", out)
	}

	// 1b. Explicit AMBI_TEST_BENCH_REQUIRE_AC=1 on battery: allocation is judged (pass), timing is unjudged -> exit 2.
	rc, out = runScenario("battery_require_ac", savedFrameAALoadCSV, battProbe, "AMBI_TEST_BENCH_REQUIRE_AC=1")
	if rc != 2 {
		t.Fatalf("battery require-ac rc = %d, want 2\n%s", rc, out)
	}
	if !strings.Contains(out, "bench: allocation: pass") || !strings.Contains(out, "bench: timing: unjudged (on battery") {
		t.Fatalf("battery require-ac output missing split report:\n%s", out)
	}

	// 1c. Empty CSV (e.g. regex matched 0 benchmarks) must fail, never pass.
	rcEmpty, outEmpty := runScenario("empty_csv", "", cleanProbe)
	if rcEmpty != 1 {
		t.Fatalf("empty CSV rc = %d, want 1\n%s", rcEmpty, outEmpty)
	}
	if strings.Contains(outEmpty, "bench: timing: pass") || strings.Contains(outEmpty, "bench: allocation: pass") {
		t.Fatalf("empty CSV erroneously reported pass:\n%s", outEmpty)
	}

	// 2. Saved high-load A/A frame CSV on AC power: allocation passes, timing unjudged (noise) -> exit 2.
	noiseProbe := cleanProbe
	noiseProbe.TopCPU = func(int) []string {
		return []string{"WindowServer(49.7%)", "Antigravity Helper(43.9%)"}
	}
	rc, out = runScenario("frame_noise", savedFrameAALoadCSV, noiseProbe,
		"AMBI_TEST_BENCH_GROUP_demo=pkg 5000x ^BenchmarkDemo$", // skip short reruns in mock to verify direct noise reporting
		"AMBI_TEST_BENCH_NOISE_ROUNDS=0",
	)
	if rc != 2 {
		t.Fatalf("frame noise rc = %d, want 2\n%s", rc, out)
	}
	if !strings.Contains(out, "bench: allocation: pass") || !strings.Contains(out, "noise > 5%") || !strings.Contains(out, "load before 0.80 0.70 0.60") || !strings.Contains(out, "top_cpu WindowServer(49.7%), Antigravity Helper(43.9%)") {
		t.Fatalf("frame noise output missing CI/load/top_cpu/split report:\n%s", out)
	}

	// 3. Clean CSV on AC power with low load: allocation pass, timing pass -> exit 0.
	rc, out = runScenario("clean_pass", cleanCSV, cleanProbe)
	if rc != 0 {
		t.Fatalf("clean pass rc = %d, want 0\n%s", rc, out)
	}
	if !strings.Contains(out, "bench: allocation: pass") || !strings.Contains(out, "bench: timing: pass") {
		t.Fatalf("clean pass output missing split report:\n%s", out)
	}
}

func TestSummarizeBenchTiming(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		timingFails   int
		timingNoises  int
		timingNotes   int
		allocNotes    int
		copyWarnings  int
		timingBlocked []string
		noisePct      float64
		wantStatus    int
		wantLines     []string
	}{
		{
			name:       "pass",
			wantStatus: 0,
			wantLines:  []string{"bench: timing: pass"},
		},
		{
			name:       "pass_with_alloc_note",
			allocNotes: 1,
			wantStatus: 2,
			wantLines:  []string{"bench: timing: pass"},
		},
		{
			name:         "pass_with_copy_warning",
			copyWarnings: 1,
			wantStatus:   2,
			wantLines:    []string{"bench: timing: pass"},
		},
		{
			name:        "notes_only",
			timingNotes: 2,
			wantStatus:  2,
			wantLines:   []string{"bench: timing: explain (2 item(s))"},
		},
		{
			name:         "noise_only",
			timingNoises: 3,
			noisePct:     8,
			wantStatus:   2,
			wantLines:    []string{"bench: timing: unjudged (noise > 8% on 3 item(s))"},
		},
		{
			name:         "noise_and_notes",
			timingNoises: 2,
			timingNotes:  1,
			wantStatus:   2,
			wantLines:    []string{"bench: timing: unjudged (2 noisy item(s), 1 note(s))"},
		},
		{
			name:          "blocked_only",
			timingBlocked: []string{"other benchmarks ran"},
			wantStatus:    2,
			wantLines:     []string{"bench: timing: unjudged (other benchmarks ran)"},
		},
		{
			name:        "regression_only",
			timingFails: 2,
			wantStatus:  1,
			wantLines:   []string{"bench: timing: regression (2 item(s))"},
		},
		{
			name:         "regression_and_noise",
			timingFails:  1,
			timingNoises: 2,
			wantStatus:   1,
			wantLines:    []string{"bench: timing: regression (1 item(s), 2 noisy item(s))"},
		},
		{
			name:          "regression_and_blocked_preserves_fail",
			timingFails:   1,
			timingBlocked: []string{"on battery", "other bench 100%"},
			wantStatus:    1,
			wantLines: []string{
				"bench: timing: regression (1 item(s))",
				"bench: timing: unjudged (on battery; other bench 100%)",
			},
		},
		{
			name:          "regression_noise_and_blocked",
			timingFails:   2,
			timingNoises:  1,
			timingBlocked: []string{"Low Power Mode"},
			wantStatus:    1,
			wantLines: []string{
				"bench: timing: regression (2 item(s), 1 noisy item(s))",
				"bench: timing: unjudged (Low Power Mode)",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			status, lines := summarizeBenchTiming(
				tc.timingFails, tc.timingNoises, tc.timingNotes,
				tc.allocNotes, tc.copyWarnings, tc.timingBlocked, tc.noisePct,
			)
			if status != tc.wantStatus || !slices.Equal(lines, tc.wantLines) {
				t.Fatalf("summarizeBenchTiming() = (%d, %q), want (%d, %q)", status, lines, tc.wantStatus, tc.wantLines)
			}
		})
	}
}

func initBenchTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/benchtest\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(dir, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	benchSrc := `package pkg

import "testing"

func BenchmarkDemo(b *testing.B) {
	for range b.N {
		_ = 1 + 1
	}
}
`
	if err := os.WriteFile(filepath.Join(pkgDir, "demo_test.go"), []byte(benchSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("add", ".")
	run("commit", "-q", "-m", "init")
	return dir
}

func TestTieredRerunCounts(t *testing.T) {
	t.Parallel()
	opts := JudgeOptions{
		ShortNS:     50000,
		CurCount:    30,
		ShortCount:  5000,
		TieredRerun: true,
	}
	cases := []struct {
		name    string
		baseSec float64
		curN    int
		wantN   int
		wantOK  bool
	}{
		{"short_10us", 10e-6, 30, 5000, true},
		{"tier_51us", 51e-6, 30, 1000, true},
		{"tier_240us", 240e-6, 30, 1000, true},
		{"tier_700us", 700e-6, 30, 400, true},
		{"tier_1.5ms", 1.5e-3, 30, 200, true},
		{"tier_3.5ms", 3.5e-3, 30, 200, true},
		{"tier_9ms", 9e-3, 30, 100, true},
		{"long_25ms", 25e-3, 30, 0, false},
		{"already_20000x", 150e-6, 20000, 0, false},
		{"disabled_cur0", 10e-6, 0, 0, false},
	}
	for _, tc := range cases {
		o := opts
		o.CurCount = tc.curN
		gotN, gotOK := rerunCountFor(tc.baseSec, o)
		if gotN != tc.wantN || gotOK != tc.wantOK {
			t.Errorf("%s: rerunCountFor(%g, cur=%d) = (%d, %v), want (%d, %v)",
				tc.name, tc.baseSec, tc.curN, gotN, gotOK, tc.wantN, tc.wantOK)
		}
	}
}

func TestHeavyProcREMatchesGoCommands(t *testing.T) {
	t.Parallel()
	shouldMatch := []string{
		"/usr/local/go/bin/go test ./...",
		"go vet ./...",
		"go build ./cmd/ambi-agent",
		"/tmp/ui.test -test.bench ^BenchmarkFrame$",
		"ui.test -test.run TestIncrementalRandomChanges",
		"qemu-system-aarch64 -m 4G",
	}
	for _, cmd := range shouldMatch {
		if !heavyProcRE.MatchString(cmd) {
			t.Errorf("heavyProcRE should match %q", cmd)
		}
	}
	shouldNotMatch := []string{
		"ambi-test stage",
		"git status",
		"go run golang.org/x/perf/cmd/benchstat@v0.0.0",
	}
	for _, cmd := range shouldNotMatch {
		if heavyProcRE.MatchString(cmd) {
			t.Errorf("heavyProcRE should not match %q", cmd)
		}
	}
}

func TestParseCompetingProcessesSkipsOwnTree(t *testing.T) {
	t.Parallel()
	// 100 is the agent shell wrapping bench-ab and a later go test -bench in
	// one command line; 200 is this run; 300/301 are its own go test and test
	// binary; 400/401 are an unrelated go test; 500 is another ambi-test run.
	ps := `  1     0 /sbin/launchd
  90    1 /bin/zsh
 100   90 /bin/bash -c scripts/bench-ab.sh main layer; go test ./internal/gpu -run ^$ -bench Perspective
 200  100 /state/bin/ambi-test-abc bench main layer
 300  200 go test ./internal/gpu -run ^$ -bench ^BenchmarkLayerComposite$
 301  300 /tmp/go-build1/b001/gpu.test -test.run ^$ -test.bench ^BenchmarkLayerComposite$
 400   90 go test ./ui
 401  400 /tmp/go-build2/b002/ui.test -test.run TestIncrementalRandomChanges
 500   90 /state/bin/ambi-test-abc stage
`
	got := parseCompetingProcesses(ps, 200, heavyProcRE)
	want := []string{
		"400 go test ./ui",
		"401 /tmp/go-build2/b002/ui.test -test.run TestIncrementalRandomChanges",
	}
	if !slices.Equal(got, want) {
		t.Errorf("heavy = %q, want %q", got, want)
	}
	if got := parseCompetingProcesses(ps, 200, otherBenchProcRE); len(got) != 0 {
		t.Errorf("other benchmarks = %q, want none", got)
	}
}

func TestTimingWaiterSharedBudgetAcrossStages(t *testing.T) {
	t.Parallel()
	cur := time.Unix(1_700_000_000, 0)
	loads := []float64{5.0, 1.5, 4.5, 4.2, 4.1}
	idx := 0
	probe := BenchHostProbe{
		OnBattery:    func() (bool, error) { return false, nil },
		LowPowerMode: func() (bool, error) { return false, nil },
		LoadAvg: func() (float64, string, bool) {
			v := loads[min(idx, len(loads)-1)]
			idx++
			return v, "load", true
		},
		HeavyWorkloads: func(int) []string { return nil },
		Sleep:          func(d time.Duration) { cur = cur.Add(d) },
	}
	var out bytes.Buffer
	w := newBenchTimingWaiter(context.Background(), BenchSettings{
		RequireAC: true,
		MaxLoad:   3.0,
		Wait:      30 * time.Second,
	}, probe, func() time.Time { return cur }, 1, &out)

	// Startup waits 15s (uses 15s of 30s budget) and succeeds when load drops to 1.5.
	if reasons, err := w.waitQuiet("startup"); err != nil || len(reasons) != 0 {
		t.Fatalf("startup = (%v, %v), want (nil, nil)", reasons, err)
	}
	// Simulate 5 minutes of benchmark execution time: must NOT consume wait budget.
	cur = cur.Add(5 * time.Minute)

	// Before next group ("value"), load is still high: should wait only the remaining 15s and then time out.
	reasons, err := w.waitQuiet("value")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(reasons) != 1 || !strings.Contains(reasons[0], "before value:") {
		t.Fatalf("value reasons = %v, want timeout before value", reasons)
	}
	if w.waited != 30*time.Second {
		t.Fatalf("total waited = %s, want 30s", w.waited)
	}
}

func TestRunBenchDateAbsoluteWithoutBaseline(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("shell mock benchstat requires unix")
	}
	repo := initBenchTestGitRepo(t)
	stateDir := t.TempDir()

	// Add ui/date_bench_test.go only in the working tree (absent in HEAD baseline),
	// simulating ADR-051's initial date-control baseline.
	uiDir := filepath.Join(repo, "ui")
	if err := os.MkdirAll(uiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dateSrc := `package ui

import "testing"

func BenchmarkDateControls(b *testing.B) {
	for range b.N {
		_ = 1 + 1
	}
}
`
	if err := os.WriteFile(filepath.Join(uiDir, "date_bench_test.go"), []byte(dateSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	mockBenchstat := filepath.Join(t.TempDir(), "mock-benchstat.sh")
	script := `#!/usr/bin/env bash
echo "single-side args: $*"
`
	if err := os.WriteFile(mockBenchstat, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	host := runtime.GOOS + "/" + runtime.GOARCH
	outDir := filepath.Join(stateDir, "out-date-abs")
	env := []string{
		"HOME=" + stateDir,
		"PATH=" + os.Getenv("PATH"),
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
		"AMBI_TEST_LOCK_FILE=" + filepath.Join(stateDir, "exclusive.lock"),
		"AMBI_TEST_BENCH_HOSTS=" + host,
		"AMBI_TEST_BENCH_GROUPS=date",
		"AMBI_TEST_BENCH_ROUNDS=1",
		"AMBI_TEST_BENCH_FORCE=1",
		"AMBI_TEST_BENCH_NOISE_PCT=5",
		"AMBI_TEST_BENCH_MAX_LOAD=3.0",
		"AMBI_TEST_BENCH_WAIT=0",
		"AMBI_TEST_BENCHSTAT=" + mockBenchstat,
	}
	cfg, err := LoadConfig(DefaultManifest(), env)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
	if err != nil {
		t.Fatal(err)
	}
	r.BenchProbe = BenchHostProbe{
		OnBattery:       func() (bool, error) { return false, nil },
		LowPowerMode:    func() (bool, error) { return false, nil },
		LoadAvg:         func() (float64, string, bool) { return 0.5, "0.50 0.50 0.50", true },
		OtherBenchmarks: func(int) []string { return nil },
		HeavyWorkloads:  func(int) []string { return nil },
		Sleep:           func(time.Duration) {},
	}
	rc := r.RunBench(repo, "HEAD", []string{"date"}, outDir, &out)
	if rc != 0 {
		t.Fatalf("date absolute rc = %d, want 0\n%s", rc, out.String())
	}
	if strings.Contains(out.String(), "AMBI_TEST_BENCH_COPY") {
		t.Fatalf("should not warn about AMBI_TEST_BENCH_COPY for new ui/date_bench_test.go:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "bench: date has no baseline at ") || !strings.Contains(out.String(), "single-side args: cand=") {
		t.Fatalf("expected absolute recording output, got:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(outDir, "date.base.txt")); !os.IsNotExist(err) {
		t.Fatalf("date.base.txt should not be created in absolute mode")
	}
}

func TestRoundSideOrderAlternatesPairParity(t *testing.T) {
	t.Parallel()
	both := []string{"base", "cand"}
	r1 := roundSideOrder(both, 1)
	r2 := roundSideOrder(both, 2)
	r3 := roundSideOrder(both, 3)
	if r1[0] != "base" || r1[1] != "cand" {
		t.Fatalf("round 1 = %v, want [base cand]", r1)
	}
	if r2[0] != "cand" || r2[1] != "base" {
		t.Fatalf("round 2 = %v, want [cand base]", r2)
	}
	if r3[0] != "base" || r3[1] != "cand" {
		t.Fatalf("round 3 = %v, want [base cand]", r3)
	}
	single := []string{"cand"}
	if got := roundSideOrder(single, 2); len(got) != 1 || got[0] != "cand" {
		t.Fatalf("single round 2 = %v, want [cand]", got)
	}
}

func TestParseTopCPUProcesses(t *testing.T) {
	t.Parallel()
	sample := strings.Join([]string{
		"  425     1  49.7 /System/Library/PrivateFrameworks/SkyLight.framework/Resources/WindowServer",
		"98680     1  43.9 /Applications/Antigravity.app/Contents/Frameworks/Antigravity Helper.app/Contents/MacOS/Antigravity Helper",
		"98797     1  24,3 /Applications/Antigravity.app/Contents/Frameworks/Antigravity Helper (Renderer).app/Contents/MacOS/Antigravity Helper (Renderer)",
		" 1000     1  88.0 /usr/bin/ambi-test",
		" 1001  1000  95.0 /tmp/base.ui.test",
		"  500     1  14.9 /usr/libexec/mds_stores",
		"  600     1  18.0 /usr/bin/clang",
		"  601     1  18.0 /usr/bin/go",
	}, "\n")
	got := parseTopCPUProcesses(sample, 1000, 15.0, 4)
	want := []string{
		"WindowServer(49.7%)",
		"Antigravity Helper(43.9%)",
		"Antigravity Helper (Renderer)(24.3%)",
		"clang(18.0%)",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d] = %q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}
}

func TestResolveBenchstatCmdCaching(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell test assumes unix executables")
	}
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	workTmp := filepath.Join(tmp, "work")
	if err := os.MkdirAll(workTmp, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Custom non-"go run" command is returned unchanged.
	custom := []string{"sh", "/tmp/fake-benchstat.sh"}
	got, err := resolveBenchstatCmd(tmp, workTmp, stateDir, "darwin", custom, os.Environ(), stepCommands{ctx: t.Context(), log: io.Discard})
	if err != nil {
		t.Fatalf("custom cmd error: %v", err)
	}
	if len(got) != 2 || got[0] != custom[0] || got[1] != custom[1] {
		t.Fatalf("custom cmd = %v, want %v", got, custom)
	}

	// 2. Existing cached binary in StateDir/bin is reused directly without network or go build.
	cached := filepath.Join(stateDir, "bin", "benchstat-v0.0.0-test")
	if err := os.MkdirAll(filepath.Dir(cached), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cached, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err = resolveBenchstatCmd(tmp, workTmp, stateDir, "darwin",
		[]string{"go", "run", "golang.org/x/perf/cmd/benchstat@v0.0.0-test", "-extra"},
		[]string{"PATH=/nonexistent"}, stepCommands{ctx: t.Context(), log: io.Discard})
	if err != nil {
		t.Fatalf("cached hit error: %v", err)
	}
	if len(got) != 2 || got[0] != cached || got[1] != "-extra" {
		t.Fatalf("cached hit = %v, want [%s -extra]", got, cached)
	}

	// 3. Offline build from local GOMODCACHE populates StateDir/bin cache even with GOPROXY=off.
	modCache := filepath.Join(tmp, "modcache")
	modDir := filepath.Join(modCache, "example.com", "mytool@v1.2.3")
	cmdDir := filepath.Join(modDir, "cmd", "mybs")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module example.com/mytool\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdDir, "main.go"), []byte("package main\nimport \"fmt\"\nfunc main(){ fmt.Println(\"ok\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "GOMODCACHE="+modCache, "GOPROXY=off")
	var logBuf bytes.Buffer
	got, err = resolveBenchstatCmd(tmp, workTmp, stateDir, runtime.GOOS,
		[]string{"go", "run", "example.com/mytool/cmd/mybs@v1.2.3"},
		env, stepCommands{ctx: t.Context(), log: &logBuf})
	if err != nil {
		t.Fatalf("offline GOMODCACHE build error: %v\n%s", err, logBuf.String())
	}
	wantCached := filepath.Join(stateDir, "bin", "mybs-v1.2.3")
	if len(got) != 1 || got[0] != wantCached {
		t.Fatalf("offline build = %v, want [%s]", got, wantCached)
	}
	out, err := exec.Command(got[0]).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("built binary output = %q err=%v", string(out), err)
	}
}

func TestRunBenchNoiseRoundsExtension(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("mock benchstat uses /bin/sh")
	}
	repo := initBenchTestGitRepo(t)
	tmp := t.TempDir()

	// A noisy +6% change must still extend the short rerun to 4 rounds.
	// Only the clean final sample counts toward the timing verdict.
	fakeScript := filepath.Join(tmp, "fake-benchstat-ext.sh")
	scriptBody := `#!/bin/sh
is_csv=0
base_file=""
for arg in "$@"; do
  case "$arg" in
    csv) is_csv=1 ;;
    base=*) base_file="${arg#base=}" ;;
  esac
done
n=$(grep -c '^PASS$' "$base_file" 2>/dev/null || echo 0)
if [ "$is_csv" = "1" ]; then
  if [ "$n" -lt 4 ]; then
    cat <<'EOF'
goos: darwin
,base,,cand,,,
,sec/op,CI,sec/op,CI,vs base,P
Demo-2,0.0010,12%,0.00106,10%,+6.00%,p=0.001 n=2

,base,,cand,,,
,B/op,CI,B/op,CI,vs base,P
Demo-2,64,0%,64,0%,~,p=1.000 n=2

,base,,cand,,,
,allocs/op,CI,allocs/op,CI,vs base,P
Demo-2,1,0%,1,0%,~,p=1.000 n=2
EOF
  else
    cat <<'EOF'
goos: darwin
,base,,cand,,,
,sec/op,CI,sec/op,CI,vs base,P
Demo-2,0.0010,2%,0.0010,3%,~,p=0.600 n=4

,base,,cand,,,
,B/op,CI,B/op,CI,vs base,P
Demo-2,64,0%,64,0%,~,p=1.000 n=4

,base,,cand,,,
,allocs/op,CI,allocs/op,CI,vs base,P
Demo-2,1,0%,1,0%,~,p=1.000 n=4
EOF
  fi
else
  echo "mock benchstat n=$n"
fi
`
	if err := os.WriteFile(fakeScript, []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}

	host := runtime.GOOS + "/" + runtime.GOARCH
	stateDir := filepath.Join(tmp, "state")
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
		"AMBI_TEST_LOCK_FILE=" + filepath.Join(stateDir, "exclusive.lock"),
		"AMBI_TEST_BENCH_HOSTS=" + host,
		"AMBI_TEST_BENCH_GROUPS=demo",
		"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
		"AMBI_TEST_BENCH_ROUNDS=2",
		"AMBI_TEST_BENCH_NOISE_ROUNDS=4",
		"AMBI_TEST_BENCH_FORCE=1",
		"AMBI_TEST_BENCH_NOISE_PCT=5",
		"AMBI_TEST_BENCHSTAT=sh " + fakeScript,
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	outDir := filepath.Join(tmp, "out")
	r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
	if err != nil {
		t.Fatal(err)
	}
	r.BenchProbe = BenchHostProbe{
		OnBattery:       func() (bool, error) { return false, nil },
		LowPowerMode:    func() (bool, error) { return false, nil },
		LoadAvg:         func() (float64, string, bool) { return 0.5, "0.50 0.50 0.50", true },
		OtherBenchmarks: func(int) []string { return nil },
		HeavyWorkloads:  func(int) []string { return nil },
		Sleep:           func(time.Duration) {},
	}
	rc := r.RunBench(repo, "HEAD", []string{"demo"}, outDir, &out)
	if rc != 0 {
		t.Fatalf("extended noise rerun rc = %d, want 0\n%s", rc, out.String())
	}
	if !strings.Contains(out.String(), "extending to 4 rounds") || !strings.Contains(out.String(), "bench: timing: pass") {
		t.Fatalf("expected extension to 4 rounds and timing pass:\n%s", out.String())
	}
	// Verify demo.short1.base.txt has all 4 appended PASS lines (2 initial + 2 extended).
	baseData, err := os.ReadFile(filepath.Join(outDir, "demo.short1.base.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if gotN := strings.Count(string(baseData), "\nPASS\n"); gotN != 4 {
		t.Fatalf("demo.short1.base.txt PASS count = %d, want 4\n%s", gotN, string(baseData))
	}
}

func TestEffectiveAllocRounds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		rounds, allocRounds, want int
	}{
		{10, 5, 5},
		{10, 0, 10},
		{10, 10, 10},
		{10, 12, 10},
		{3, 5, 3},
	}
	for _, tc := range cases {
		got := effectiveAllocRounds(BenchSettings{Rounds: tc.rounds, AllocRounds: tc.allocRounds})
		if got != tc.want {
			t.Errorf("effectiveAllocRounds(%d, %d) = %d, want %d", tc.rounds, tc.allocRounds, got, tc.want)
		}
	}
}

func TestRunBenchNonJudgingHostAndAllocOnlyFastPath(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("shell mock benchstat requires unix")
	}
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(repo, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/benchalloconly\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pkg", "pkg_test.go"), []byte(`package pkg

import "testing"

func BenchmarkDemo(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = make([]byte, 64)
	}
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"add", "."},
		{"commit", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	// Mock benchstat returns the CSV in MOCK_CSV_FILE.
	mockBenchstat := filepath.Join(tmp, "mock-benchstat.sh")
	if err := os.WriteFile(mockBenchstat, []byte("#!/bin/sh\ncat \"$MOCK_CSV_FILE\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	allocExplainCSV := `goos: linux
,base,,cand,,,
,sec/op,CI,sec/op,CI,vs base,P
Demo-2,0.0010,25%,0.0020,25%,+100.00%,p=0.008 n=5

,base,,cand,,,
,B/op,CI,B/op,CI,vs base,P
Demo-2,64,0%,128,0%,+100.00%,p=0.008 n=5

,base,,cand,,,
,allocs/op,CI,allocs/op,CI,vs base,P
Demo-2,1,0%,2,0%,+100.00%,p=0.008 n=5
`
	csvFile := filepath.Join(tmp, "alloc.csv")
	if err := os.WriteFile(csvFile, []byte(allocExplainCSV), 0o644); err != nil {
		t.Fatal(err)
	}

	stateDir := filepath.Join(tmp, "state")
	lockPath := filepath.Join(stateDir, "exclusive.lock")

	// Track whether timing-only probes or the exclusive lock are ever touched
	// during allocation-only runs.
	powerCalled := 0
	otherBenchCalled := 0
	loadChecks := 0
	sawLockDuringRun := false
	allocOnlyProbe := BenchHostProbe{
		OnBattery: func() (bool, error) {
			powerCalled++
			return false, nil
		},
		LowPowerMode: func() (bool, error) {
			powerCalled++
			return false, nil
		},
		LoadAvg: func() (float64, string, bool) {
			loadChecks++
			if held, _, _ := ProbeExclusiveLock(lockPath); held {
				sawLockDuringRun = true
			}
			return 12.0, "12.00 11.00 10.00", true
		},
		OtherBenchmarks: func(int) []string {
			otherBenchCalled++
			return []string{"99999 other.test -test.bench=."}
		},
		HeavyWorkloads: func(int) []string {
			return []string{"99998 docker"}
		},
		Sleep: func(time.Duration) {
			t.Errorf("allocation-only run must not sleep waiting for quiet load")
		},
	}

	// 1. Non-judging host with no affected groups exits 0 (does not spuriously return 2).
	{
		cfg, err := LoadConfig(DefaultManifest(), []string{
			"HOME=" + stateDir,
			"PATH=" + os.Getenv("PATH"),
			"MOCK_CSV_FILE=" + csvFile,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
			"AMBI_TEST_LOCK_FILE=" + lockPath,
			"AMBI_TEST_BENCH_HOSTS=otheros/otherarch",
			"AMBI_TEST_BENCH_GROUPS=demo",
			"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
			"AMBI_TEST_BENCH_ROUNDS=6",
			"AMBI_TEST_BENCH_ALLOC_ROUNDS=3",
			"AMBI_TEST_BENCHSTAT=" + mockBenchstat,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
		if err != nil {
			t.Fatal(err)
		}
		r.BenchProbe = allocOnlyProbe
		if rc := r.RunBench(repo, "HEAD", nil, filepath.Join(tmp, "out-skip"), &out); rc != 0 {
			t.Fatalf("non-judging host with no affected groups rc = %d, want 0\n%s", rc, out.String())
		}
	}

	// 2. Non-judging host with affected group runs AllocRounds (3, not 6),
	// skips power/load waits and exclusive lock, catches allocation regressions,
	// and reports timing unjudged -> exit 2.
	{
		outDir := filepath.Join(tmp, "out-nonhost")
		cfg, err := LoadConfig(DefaultManifest(), []string{
			"HOME=" + stateDir,
			"PATH=" + os.Getenv("PATH"),
			"MOCK_CSV_FILE=" + csvFile,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
			"AMBI_TEST_LOCK_FILE=" + lockPath,
			"AMBI_TEST_BENCH_HOSTS=otheros/otherarch",
			"AMBI_TEST_BENCH_GROUPS=demo",
			"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
			"AMBI_TEST_BENCH_ROUNDS=6",
			"AMBI_TEST_BENCH_ALLOC_ROUNDS=3",
			"AMBI_TEST_BENCH_FORCE=1",
			"AMBI_TEST_BENCH_WAIT=5m",
			"AMBI_TEST_BENCHSTAT=" + mockBenchstat,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
		if err != nil {
			t.Fatal(err)
		}
		r.BenchProbe = allocOnlyProbe
		rc := r.RunBench(repo, "HEAD", nil, outDir, &out)
		if rc != 2 {
			t.Fatalf("non-judging host rc = %d, want 2\n%s", rc, out.String())
		}
		got := out.String()
		if !strings.Contains(got, "bench: allocation: explain (2 item(s))") ||
			!strings.Contains(got, "bench: timing: unjudged (host ") ||
			!strings.Contains(got, "does not judge timing") {
			t.Fatalf("unexpected non-judging host output:\n%s", got)
		}
		if powerCalled != 0 || otherBenchCalled != 0 || sawLockDuringRun {
			t.Fatalf("non-judging host should skip power/other-bench/lock: power=%d other=%d sawLock=%v",
				powerCalled, otherBenchCalled, sawLockDuringRun)
		}
		baseData, err := os.ReadFile(filepath.Join(outDir, "demo.base.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if gotN := strings.Count(string(baseData), "\nPASS\n"); gotN != 3 {
			t.Fatalf("non-judging host base PASS count = %d, want 3 (AllocRounds)\n%s", gotN, string(baseData))
		}
		if loadChecks == 0 {
			t.Fatalf("expected load logging during rounds, got 0 calls")
		}
	}

	// 3. Judging host in Low Power Mode runs AllocRounds (3, not 6) and does not
	// acquire the exclusive lock, even with default RequireAC=0.
	{
		outDir := filepath.Join(tmp, "out-lpm-alloc")
		host := runtime.GOOS + "/" + runtime.GOARCH
		sawLock := false
		lpmProbe := BenchHostProbe{
			OnBattery:    func() (bool, error) { return true, nil },
			LowPowerMode: func() (bool, error) { return true, nil },
			LoadAvg: func() (float64, string, bool) {
				if held, _, _ := ProbeExclusiveLock(lockPath); held {
					sawLock = true
				}
				return 0.5, "0.50 0.50 0.50", true
			},
			OtherBenchmarks: func(int) []string {
				t.Errorf("low-power allocation-only run must not probe OtherBenchmarks")
				return nil
			},
			HeavyWorkloads: func(int) []string { return nil },
			Sleep: func(time.Duration) {
				t.Errorf("low-power allocation-only run must not sleep")
			},
		}
		cfg, err := LoadConfig(DefaultManifest(), []string{
			"HOME=" + stateDir,
			"PATH=" + os.Getenv("PATH"),
			"MOCK_CSV_FILE=" + csvFile,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
			"AMBI_TEST_LOCK_FILE=" + lockPath,
			"AMBI_TEST_BENCH_HOSTS=" + host,
			"AMBI_TEST_BENCH_GROUPS=demo",
			"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
			"AMBI_TEST_BENCH_ROUNDS=6",
			"AMBI_TEST_BENCH_ALLOC_ROUNDS=3",
			"AMBI_TEST_BENCH_FORCE=1",
			"AMBI_TEST_BENCHSTAT=" + mockBenchstat,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
		if err != nil {
			t.Fatal(err)
		}
		r.BenchProbe = lpmProbe
		rc := r.RunBench(repo, "HEAD", nil, outDir, &out)
		if rc != 2 {
			t.Fatalf("low-power alloc-only rc = %d, want 2\n%s", rc, out.String())
		}
		if sawLock {
			t.Fatalf("low-power allocation-only run must not acquire exclusive lock")
		}
		baseData, err := os.ReadFile(filepath.Join(outDir, "demo.base.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if gotN := strings.Count(string(baseData), "\nPASS\n"); gotN != 3 {
			t.Fatalf("low-power alloc-only base PASS count = %d, want 3\n%s", gotN, string(baseData))
		}
	}

	// 4. Judging host on battery without Low Power Mode runs full Rounds (6, not 3)
	// and acquires the exclusive lock under default RequireAC=0.
	{
		outDir := filepath.Join(tmp, "out-battery-full")
		host := runtime.GOOS + "/" + runtime.GOARCH
		sawLock := false
		battProbe := BenchHostProbe{
			OnBattery:    func() (bool, error) { return true, nil },
			LowPowerMode: func() (bool, error) { return false, nil },
			LoadAvg: func() (float64, string, bool) {
				if held, _, _ := ProbeExclusiveLock(lockPath); held {
					sawLock = true
				}
				return 0.5, "0.50 0.50 0.50", true
			},
			OtherBenchmarks: func(int) []string { return nil },
			HeavyWorkloads:  func(int) []string { return nil },
			Sleep:           func(time.Duration) {},
		}
		cfg, err := LoadConfig(DefaultManifest(), []string{
			"HOME=" + stateDir,
			"PATH=" + os.Getenv("PATH"),
			"MOCK_CSV_FILE=" + csvFile,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
			"AMBI_TEST_LOCK_FILE=" + lockPath,
			"AMBI_TEST_BENCH_HOSTS=" + host,
			"AMBI_TEST_BENCH_GROUPS=demo",
			"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
			"AMBI_TEST_BENCH_ROUNDS=6",
			"AMBI_TEST_BENCH_ALLOC_ROUNDS=3",
			"AMBI_TEST_BENCH_FORCE=1",
			"AMBI_TEST_BENCHSTAT=" + mockBenchstat,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
		if err != nil {
			t.Fatal(err)
		}
		r.BenchProbe = battProbe
		_ = r.RunBench(repo, "HEAD", nil, outDir, &out)
		if !sawLock {
			t.Fatalf("battery without Low Power Mode must acquire exclusive lock")
		}
		baseData, err := os.ReadFile(filepath.Join(outDir, "demo.base.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if gotN := strings.Count(string(baseData), "\nPASS\n"); gotN != 6 {
			t.Fatalf("battery full-rounds base PASS count = %d, want 6\n%s", gotN, string(baseData))
		}
	}
}

func TestRunBenchExclusiveLockBlockingAndWait(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("shell mock benchstat requires unix")
	}
	repo := initBenchTestGitRepo(t)
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	lockPath := filepath.Join(stateDir, "exclusive.lock")

	mockBenchstat := filepath.Join(tmp, "mock-benchstat.sh")
	csvBody := `goos: darwin
,base,,cand,,,
,sec/op,CI,sec/op,CI,vs base,P
Demo-2,0.0010,2%,0.0010,2%,~,p=0.500 n=10

,base,,cand,,,
,B/op,CI,B/op,CI,vs base,P
Demo-2,64,0%,64,0%,~,p=1.000 n=10

,base,,cand,,,
,allocs/op,CI,allocs/op,CI,vs base,P
Demo-2,1,0%,1,0%,~,p=1.000 n=10
`
	csvFile := filepath.Join(tmp, "clean.csv")
	if err := os.WriteFile(csvFile, []byte(csvBody), 0o644); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
for a in "$@"; do
  if [ "$a" = "csv" ]; then
    cat "$MOCK_CSV_FILE"
    exit 0
  fi
done
echo "mock benchstat"
`
	if err := os.WriteFile(mockBenchstat, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	cleanProbe := BenchHostProbe{
		OnBattery:       func() (bool, error) { return false, nil },
		LowPowerMode:    func() (bool, error) { return false, nil },
		LoadAvg:         func() (float64, string, bool) { return 0.5, "0.50 0.50 0.50", true },
		OtherBenchmarks: func(int) []string { return nil },
		HeavyWorkloads:  func(int) []string { return nil },
		Sleep:           time.Sleep,
	}

	// 1. Active LOCK_EX + HeavyWorkloads non-empty + AMBI_TEST_BENCH_WAIT=10m + AMBI_TEST_LOCK_WAIT=0
	// must fail immediately with 0 sleeps (never stalling inside waitQuiet) and report holder details.
	exHelper := startControlledLockHelper(t, lockPath, "exclusive", "profile-overhead")
	holderPID := exHelper.cmd.Process.Pid

	for _, tc := range []struct {
		name  string
		hosts string
		heavy []string
	}{
		{"timing_zero_sleep", runtime.GOOS + "/" + runtime.GOARCH, []string{"999 go test"}},
		{"alloc_only", "otheros/otherarch", nil},
	} {
		t.Run(tc.name+"_blocked", func(t *testing.T) {
			outDir := filepath.Join(tmp, "out-blocked-"+tc.name)
			cfg, err := LoadConfig(DefaultManifest(), []string{
				"HOME=" + stateDir,
				"PATH=" + os.Getenv("PATH"),
				"MOCK_CSV_FILE=" + csvFile,
				"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
				"AMBI_TEST_STATE_DIR=" + stateDir,
				"AMBI_TEST_LOCK_FILE=" + lockPath,
				"AMBI_TEST_LOCK_WAIT=0",
				"AMBI_TEST_BENCH_WAIT=10m",
				"AMBI_TEST_BENCH_HOSTS=" + tc.hosts,
				"AMBI_TEST_BENCH_GROUPS=demo",
				"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
				"AMBI_TEST_BENCH_ROUNDS=1",
				"AMBI_TEST_BENCH_ALLOC_ROUNDS=1",
				"AMBI_TEST_BENCH_FORCE=1",
				"AMBI_TEST_BENCHSTAT=" + mockBenchstat,
			})
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
			if err != nil {
				t.Fatal(err)
			}
			p := cleanProbe
			p.HeavyWorkloads = func(int) []string { return tc.heavy }
			p.Sleep = func(d time.Duration) {
				t.Fatalf("%s blocked with LOCK_WAIT=0 must not sleep (slept %s)", tc.name, d)
			}
			r.BenchProbe = p
			rc := r.RunBench(repo, "HEAD", nil, outDir, &out)
			if rc != 1 {
				t.Fatalf("%s blocked rc = %d, want 1\n%s", tc.name, rc, out.String())
			}
			gotOut := out.String()
			for _, want := range []string{"pid=" + strconv.Itoa(holderPID), "step=profile-overhead", "branch=feat/helper", "worktree=/tmp/wt-helper"} {
				if !strings.Contains(gotOut, want) {
					t.Fatalf("%s blocked output missing %q:\n%s", tc.name, want, gotOut)
				}
			}
		})
	}
	if err := exHelper.wait(); err != nil {
		t.Fatalf("exclusive lock helper exited with error: %v", err)
	}

	// 2. Concurrent LOCK_SH: while another process holds LOCK_SH, an alloc-only run
	// also takes LOCK_SH without blocking and succeeds (rc=2), while a timing run
	// with HeavyWorkloads/OtherBenchmarks non-empty, AMBI_TEST_BENCH_WAIT=10m, and
	// AMBI_TEST_LOCK_WAIT=0 must detect LOCK_SH before waitQuiet and fail fast with 0 sleeps (rc=1).
	shHelper := startControlledLockHelper(t, lockPath, "shared", "alloc-only")
	{
		outDirAlloc := filepath.Join(tmp, "out-concurrent-sh")
		cfg, err := LoadConfig(DefaultManifest(), []string{
			"HOME=" + stateDir,
			"PATH=" + os.Getenv("PATH"),
			"MOCK_CSV_FILE=" + csvFile,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
			"AMBI_TEST_LOCK_FILE=" + lockPath,
			"AMBI_TEST_LOCK_WAIT=0",
			"AMBI_TEST_BENCH_HOSTS=otheros/otherarch",
			"AMBI_TEST_BENCH_GROUPS=demo",
			"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
			"AMBI_TEST_BENCH_ROUNDS=2",
			"AMBI_TEST_BENCH_ALLOC_ROUNDS=1",
			"AMBI_TEST_BENCH_FORCE=1",
			"AMBI_TEST_BENCHSTAT=" + mockBenchstat,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
		if err != nil {
			t.Fatal(err)
		}
		r.BenchProbe = cleanProbe
		if rc := r.RunBench(repo, "HEAD", nil, outDirAlloc, &out); rc != 2 {
			t.Fatalf("concurrent alloc-only rc = %d, want 2\n%s", rc, out.String())
		}
	}
	{
		outDirTimingZero := filepath.Join(tmp, "out-timing-vs-sh-zero")
		cfg, err := LoadConfig(DefaultManifest(), []string{
			"HOME=" + stateDir,
			"PATH=" + os.Getenv("PATH"),
			"MOCK_CSV_FILE=" + csvFile,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
			"AMBI_TEST_LOCK_FILE=" + lockPath,
			"AMBI_TEST_LOCK_WAIT=0",
			"AMBI_TEST_BENCH_WAIT=10m",
			"AMBI_TEST_BENCH_HOSTS=" + runtime.GOOS + "/" + runtime.GOARCH,
			"AMBI_TEST_BENCH_GROUPS=demo",
			"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
			"AMBI_TEST_BENCH_ROUNDS=2",
			"AMBI_TEST_BENCH_ALLOC_ROUNDS=1",
			"AMBI_TEST_BENCH_FORCE=1",
			"AMBI_TEST_BENCHSTAT=" + mockBenchstat,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
		if err != nil {
			t.Fatal(err)
		}
		p := cleanProbe
		p.HeavyWorkloads = func(int) []string { return []string{"888 go test"} }
		p.OtherBenchmarks = func(int) []string { return []string{"777 other bench"} }
		p.Sleep = func(d time.Duration) {
			t.Fatalf("timing run blocked by LOCK_SH with LOCK_WAIT=0 must not sleep (slept %s)", d)
		}
		r.BenchProbe = p
		if rc := r.RunBench(repo, "HEAD", nil, outDirTimingZero, &out); rc != 1 {
			t.Fatalf("timing run blocked by LOCK_SH with LOCK_WAIT=0 rc = %d, want 1\n%s", rc, out.String())
		}
		if !strings.Contains(out.String(), "active shared lock(s)") {
			t.Fatalf("timing run blocked by LOCK_SH output missing shared-lock detail:\n%s", out.String())
		}
	}

	// 3. Timing run blocked by LOCK_SH with bounded lockWait > 0 times out and
	// cleanly downgrades to alloc-only taking LOCK_SH (rc=2, running AllocRounds=1).
	{
		outDirDowngrade := filepath.Join(tmp, "out-timing-downgrade")
		cfg, err := LoadConfig(DefaultManifest(), []string{
			"HOME=" + stateDir,
			"PATH=" + os.Getenv("PATH"),
			"MOCK_CSV_FILE=" + csvFile,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
			"AMBI_TEST_LOCK_FILE=" + lockPath,
			"AMBI_TEST_LOCK_WAIT=45ms",
			"AMBI_TEST_BENCH_HOSTS=" + runtime.GOOS + "/" + runtime.GOARCH,
			"AMBI_TEST_BENCH_GROUPS=demo",
			"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
			"AMBI_TEST_BENCH_ROUNDS=3",
			"AMBI_TEST_BENCH_ALLOC_ROUNDS=1",
			"AMBI_TEST_BENCH_FORCE=1",
			"AMBI_TEST_BENCHSTAT=" + mockBenchstat,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
		if err != nil {
			t.Fatal(err)
		}
		r.BenchProbe = cleanProbe
		r.lockPollInterval = 15 * time.Millisecond
		rc := r.RunBench(repo, "HEAD", nil, outDirDowngrade, &out)
		if rc != 2 {
			t.Fatalf("timing lock-timeout downgrade rc = %d, want 2\n%s", rc, out.String())
		}
		if !strings.Contains(out.String(), "bench: timing: unjudged") || !strings.Contains(out.String(), "bench: allocation: pass") {
			t.Fatalf("downgraded run missing split judgment output:\n%s", out.String())
		}
		baseData, err := os.ReadFile(filepath.Join(outDirDowngrade, "demo.base.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if gotN := strings.Count(string(baseData), "\nPASS\n"); gotN != 1 {
			t.Fatalf("downgraded alloc-only PASS count = %d, want 1 (AllocRounds)\n%s", gotN, string(baseData))
		}
	}
	if err := shHelper.wait(); err != nil {
		t.Fatalf("shared lock helper exited with error: %v", err)
	}

	// 4. Alloc-only run with AMBI_TEST_LOCK_WAIT=5s waits for active LOCK_EX release and succeeds (rc=2).
	helper := startControlledLockHelper(t, lockPath, "exclusive", "bench")
	outDirWait := filepath.Join(tmp, "out-alloc-wait")
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + stateDir,
		"PATH=" + os.Getenv("PATH"),
		"MOCK_CSV_FILE=" + csvFile,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
		"AMBI_TEST_LOCK_FILE=" + lockPath,
		"AMBI_TEST_LOCK_WAIT=5s",
		"AMBI_TEST_BENCH_HOSTS=otheros/otherarch",
		"AMBI_TEST_BENCH_GROUPS=demo",
		"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
		"AMBI_TEST_BENCH_ROUNDS=2",
		"AMBI_TEST_BENCH_ALLOC_ROUNDS=1",
		"AMBI_TEST_BENCH_FORCE=1",
		"AMBI_TEST_BENCHSTAT=" + mockBenchstat,
	})
	if err != nil {
		t.Fatal(err)
	}
	out := newTriggerWriter("lock: waiting for", helper.release)
	r, err := NewRunner(DefaultManifest(), cfg, repo, out, out)
	if err != nil {
		t.Fatal(err)
	}
	r.BenchProbe = cleanProbe
	r.lockPollInterval = 20 * time.Millisecond
	rc := r.RunBench(repo, "HEAD", nil, outDirWait, out)
	if err := helper.wait(); err != nil {
		t.Fatalf("controlled lock helper exited with error: %v", err)
	}
	if rc != 2 {
		t.Fatalf("alloc-only wait rc = %d, want 2\n%s", rc, out.String())
	}
	if !out.Triggered() {
		t.Fatalf("expected wait log message in output:\n%s", out.String())
	}
}

func TestRunBenchExclusiveLockReleaseLine(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("shell mock benchstat requires unix")
	}
	repo := initBenchTestGitRepo(t)
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	lockPath := filepath.Join(stateDir, "exclusive.lock")
	csvBody := `goos: darwin
,base,,cand,,,
,sec/op,CI,sec/op,CI,vs base,P
Demo-2,0.0010,2%,0.0010,2%,~,p=0.500 n=10

,base,,cand,,,
,B/op,CI,B/op,CI,vs base,P
Demo-2,64,0%,64,0%,~,p=1.000 n=10

,base,,cand,,,
,allocs/op,CI,allocs/op,CI,vs base,P
Demo-2,1,0%,1,0%,~,p=1.000 n=10
`
	csvFile := filepath.Join(tmp, "demo.csv")
	if err := os.WriteFile(csvFile, []byte(csvBody), 0o644); err != nil {
		t.Fatal(err)
	}
	mockBenchstat := filepath.Join(tmp, "mock-benchstat.sh")
	script := "#!/bin/sh\nfor a in \"$@\"; do\n  if [ \"$a\" = \"csv\" ]; then\n    cat \"$MOCK_CSV_FILE\"\n    exit 0\n  fi\ndone\necho \"mock benchstat\"\n"
	if err := os.WriteFile(mockBenchstat, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	const releaseLine = "bench: exclusive lock released"
	host := runtime.GOOS + "/" + runtime.GOARCH
	runCase := func(t *testing.T, name, hosts string, heavyAfterLock bool) (int, string, string) {
		t.Helper()
		outDir := filepath.Join(tmp, "out-"+name)
		cfg, err := LoadConfig(DefaultManifest(), []string{
			"HOME=" + stateDir,
			"PATH=" + os.Getenv("PATH"),
			"MOCK_CSV_FILE=" + csvFile,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
			"AMBI_TEST_LOCK_FILE=" + lockPath,
			"AMBI_TEST_LOCK_WAIT=0",
			"AMBI_TEST_BENCH_WAIT=0",
			"AMBI_TEST_BENCH_HOSTS=" + hosts,
			"AMBI_TEST_BENCH_GROUPS=demo",
			"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
			"AMBI_TEST_BENCH_ROUNDS=1",
			"AMBI_TEST_BENCH_ALLOC_ROUNDS=1",
			"AMBI_TEST_BENCH_FORCE=1",
			"AMBI_TEST_BENCHSTAT=" + mockBenchstat,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
		if err != nil {
			t.Fatal(err)
		}
		heavyCalls := 0
		r.BenchProbe = BenchHostProbe{
			OnBattery:       func() (bool, error) { return false, nil },
			LowPowerMode:    func() (bool, error) { return false, nil },
			LoadAvg:         func() (float64, string, bool) { return 0.5, "0.50 0.50 0.50", true },
			OtherBenchmarks: func(int) []string { return nil },
			HeavyWorkloads: func(int) []string {
				heavyCalls++
				if heavyAfterLock && heavyCalls >= 2 {
					return []string{"999 go test"}
				}
				return nil
			},
			Sleep: func(time.Duration) {},
		}
		rc := r.RunBench(repo, "HEAD", nil, outDir, &out)
		reportBytes, _ := os.ReadFile(filepath.Join(outDir, "report.txt"))
		return rc, out.String(), string(reportBytes)
	}

	// 1. Normal exclusive timing run emits the release line exactly once and never in report.txt.
	rc, outStr, reportStr := runCase(t, "normal", host, false)
	if rc != 0 || strings.Count(outStr, releaseLine) != 1 || strings.Contains(reportStr, releaseLine) {
		t.Fatalf("normal: rc=%d count=%d reportHas=%v\n%s", rc, strings.Count(outStr, releaseLine), strings.Contains(reportStr, releaseLine), outStr)
	}

	// 2. Downgrade via swapToSharedLock emits the release line exactly once and never in report.txt.
	rc, outStr, reportStr = runCase(t, "downgrade", host, true)
	if rc != 2 || strings.Count(outStr, releaseLine) != 1 || strings.Contains(reportStr, releaseLine) {
		t.Fatalf("downgrade: rc=%d count=%d reportHas=%v\n%s", rc, strings.Count(outStr, releaseLine), strings.Contains(reportStr, releaseLine), outStr)
	}

	// 3. Alloc-only run (LOCK_SH only) never emits the exclusive release line.
	rc, outStr, reportStr = runCase(t, "alloc-only", "otheros/otherarch", false)
	if rc != 2 || strings.Contains(outStr, releaseLine) || strings.Contains(reportStr, releaseLine) {
		t.Fatalf("alloc-only: rc=%d count=%d\n%s", rc, strings.Count(outStr, releaseLine), outStr)
	}
}

func TestTimingWaiterCancelStopsWithoutAdvancingWaited(t *testing.T) {
	t.Parallel()
	// 1. Entry cancel.
	ctx1, cancel1 := context.WithCancel(context.Background())
	cancel1()
	var out bytes.Buffer
	w1 := newBenchTimingWaiter(ctx1, BenchSettings{MaxLoad: 3.0, Wait: time.Minute}, BenchHostProbe{
		LoadAvg:        func() (float64, string, bool) { t.Fatal("probe must not run on cancelled entry"); return 0, "", false },
		HeavyWorkloads: func(int) []string { return nil },
		Sleep:          func(time.Duration) { t.Fatal("sleep must not run") },
	}, time.Now, 1, &out)
	if reasons, err := w1.waitQuiet("lock"); !errors.Is(err, context.Canceled) || reasons != nil || w1.waited != 0 {
		t.Fatalf("entry cancel = (%v, %v, waited=%s), want (nil, canceled, 0)", reasons, err, w1.waited)
	}

	// 2. Cancel during probe.
	ctx2, cancel2 := context.WithCancel(context.Background())
	w2 := newBenchTimingWaiter(ctx2, BenchSettings{MaxLoad: 3.0, Wait: time.Minute}, BenchHostProbe{
		LoadAvg: func() (float64, string, bool) { return 9.0, "9.0", true },
		HeavyWorkloads: func(int) []string {
			cancel2()
			return []string{"999 go test"}
		},
		Sleep: func(time.Duration) { t.Fatal("sleep must not run after probe cancel") },
	}, time.Now, 1, &out)
	if _, err := w2.waitQuiet("lock"); !errors.Is(err, context.Canceled) || w2.waited != 0 {
		t.Fatalf("probe cancel = (err=%v waited=%s), want (canceled, 0)", err, w2.waited)
	}

	// 3. Cancel during sleep does not advance waited.
	ctx3, cancel3 := context.WithCancel(context.Background())
	cur := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	w3 := newBenchTimingWaiter(ctx3, BenchSettings{MaxLoad: 3.0, Wait: time.Minute}, BenchHostProbe{
		LoadAvg:        func() (float64, string, bool) { return 9.0, "9.0", true },
		HeavyWorkloads: func(int) []string { return nil },
		Sleep: func(d time.Duration) {
			cur = cur.Add(d)
			cancel3()
		},
	}, func() time.Time { return cur }, 1, &out)
	if _, err := w3.waitQuiet("value"); !errors.Is(err, context.Canceled) || w3.waited != 0 {
		t.Fatalf("sleep cancel = (err=%v waited=%s), want (canceled, 0)", err, w3.waited)
	}
}

func TestRunBenchWaitQuietCancelSkipsDowngrade(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("shell mock benchstat requires unix")
	}
	repo := initBenchTestGitRepo(t)
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	lockPath := filepath.Join(tmp, "bench.lock")
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + stateDir,
		"PATH=" + os.Getenv("PATH"),
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
		"AMBI_TEST_LOCK_FILE=" + lockPath,
		"AMBI_TEST_LOCK_WAIT=0",
		"AMBI_TEST_BENCH_WAIT=0",
		"AMBI_TEST_BENCH_HOSTS=" + runtime.GOOS + "/" + runtime.GOARCH,
		"AMBI_TEST_BENCH_GROUPS=demo",
		"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
		"AMBI_TEST_BENCH_ROUNDS=1",
		"AMBI_TEST_BENCH_ALLOC_ROUNDS=1",
		"AMBI_TEST_BENCH_FORCE=1",
		"AMBI_TEST_BENCHSTAT=false",
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	heavyCalls := 0
	r.BenchProbe = BenchHostProbe{
		OnBattery:       func() (bool, error) { return false, nil },
		LowPowerMode:    func() (bool, error) { return false, nil },
		LoadAvg:         func() (float64, string, bool) { return 0.5, "0.50 0.50 0.50", true },
		OtherBenchmarks: func(int) []string { return nil },
		HeavyWorkloads: func(int) []string {
			heavyCalls++
			if heavyCalls == 2 {
				cancel()
				return []string{"999 go test"}
			}
			return nil
		},
		Sleep: func(time.Duration) {},
	}
	rc := r.runBench(ctx, repo, "HEAD", nil, filepath.Join(tmp, "out"), "bench", &cleanupStack{}, &out)
	gotOut := out.String()
	cancelIdx := strings.Index(gotOut, "bench: context canceled")
	releaseIdx := strings.Index(gotOut, "bench: exclusive lock released")
	if rc != 1 || cancelIdx < 0 || strings.Contains(gotOut, "downgrade to shared lock") || strings.Contains(gotOut, "timing unjudged") || (releaseIdx >= 0 && releaseIdx < cancelIdx) {
		t.Fatalf("cancel during waitQuiet(lock): rc=%d out=%s", rc, gotOut)
	}
	if held, _, err := ProbeExclusiveLock(lockPath); held || err != nil {
		t.Fatalf("lock leaked after cancel: held=%v err=%v", held, err)
	}
}

func TestHeavyProcREMatchesDepsAndPackObjects(t *testing.T) {
	t.Parallel()
	for _, cmd := range []string{
		"/usr/local/bin/ambi-dependencies verify -components wgpu",
		"git pack-objects --revs --thin --stdout",
		"/usr/libexec/git-core/git-pack-objects --all-progress",
	} {
		if !heavyProcRE.MatchString(cmd) {
			t.Errorf("heavyProcRE should match %q", cmd)
		}
	}
	for _, cmd := range []string{
		"/tmp/benchstat -alpha 0.05 base.txt cand.txt",
		"go version",
	} {
		if heavyProcRE.MatchString(cmd) {
			t.Errorf("heavyProcRE should not match %q", cmd)
		}
	}
}

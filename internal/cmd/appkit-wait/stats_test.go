package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/runlooptrace"
)

func TestSummarizeGapsWithinGesture(t *testing.T) {
	// Two gestures; the gap from the first gesture's last change to the
	// second's first change spans an end and a begin and is not counted.
	samples := []sample{
		{event: 1.000, at: 1.001, phase: phaseBegan},
		{event: 1.008, at: 1.010, phase: phaseChanged},
		{event: 1.016, at: 1.020, phase: phaseChanged},
		{event: 1.024, at: 1.025, phase: phaseEnded},
		{event: 2.000, at: 2.001, phase: phaseBegan},
		{event: 2.008, at: 2.009, phase: phaseChanged},
		{event: 2.016, at: 2.026, phase: phaseChanged},
	}
	var b strings.Builder
	summarize(&b, "idle", samples)
	out := b.String()
	for _, want := range []string{
		"runs=1 events=7 begins=2 changes=4 ends=1 others=0",
		"event gap between changes: P50 8.000, P95 8.000",
		"dispatch gap between changes: P50 10.000, P95 17.000",
		"wait (NSEvent.timestamp to scrollWheel:): P50 1.000, P95 10.000",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("summary lacks %q:\n%s", want, out)
		}
	}
}

func TestSummarizePoolsRuns(t *testing.T) {
	// Each run ends on a change; no gap spans the two runs.
	a := []sample{
		{event: 1.000, at: 1.002, phase: phaseChanged},
		{event: 1.008, at: 1.012, phase: phaseChanged},
	}
	b := []sample{
		{event: 5.000, at: 5.006, phase: phaseChanged},
		{event: 5.008, at: 5.020, phase: phaseChanged},
	}
	var out strings.Builder
	summarize(&out, "link", a, b)
	for _, want := range []string{
		"mode=link runs=2 events=4 begins=0 changes=4",
		"dispatch gap between changes: P50 10.000, P95 14.000, P99 14.000, max 14.000, mean 12.000 ms (n=2)",
		"wait (NSEvent.timestamp to scrollWheel:): P50 4.000, P95 12.000",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("summary lacks %q:\n%s", want, out.String())
		}
	}
}

func TestSamplesRoundTrip(t *testing.T) {
	want := []sample{
		{at: 12.345678, event: 12.340001, phase: phaseBegan},
		{at: 12.353, event: 12.348, phase: phaseChanged, dy: -2.5},
		{at: 13.1, event: 13.09, momentum: 2, dy: 7},
	}
	var b strings.Builder
	writeSamples(&b, want)
	got, err := readSamples(strings.NewReader(b.String()))
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("readSamples(writeSamples(%v)) = %v, %v", want, got, err)
	}
	if _, err := readSamples(strings.NewReader("t_ms,frame_ms\n1,2\n")); err == nil {
		t.Error("readSamples accepted a CSV of another kind")
	}
}

func TestHistogramClampsToLastBin(t *testing.T) {
	got := histogram([]float64{-0.1, 0.5, 1, 2.9, 12, 40}, 3)
	if want := []int{2, 1, 3}; !slices.Equal(got, want) {
		t.Errorf("histogram = %v, want %v", got, want)
	}
}

func TestMeasureWindow(t *testing.T) {
	wall := time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC)
	tr := &runlooptrace.Trace{Records: []runlooptrace.Record{
		{T: 100, Kind: runlooptrace.Clock, Arg: float64(wall.UnixNano()) / 1e9},
		{T: 101, Kind: runlooptrace.Mark},
		{T: 140, Kind: runlooptrace.Wake},
	}}
	from, to, err := measureWindow(tr, nil)
	if err != nil || from != 101 || to != 140 {
		t.Errorf("without phases: %v, %v, %v; want 101, 140", from, to, err)
	}
	phases := fmt.Sprintf("driver: phase=warmup at=%s\ndriver: phase=measure at=%s\ndriver: phase=measure-end at=%s\ndriver: phase=idle at=%s\n",
		wall.Format(time.RFC3339Nano), wall.Add(2*time.Second).Format(time.RFC3339Nano),
		wall.Add(32500*time.Millisecond).Format(time.RFC3339Nano), wall.Add(33*time.Second).Format(time.RFC3339Nano))
	from, to, err = measureWindow(tr, []byte(phases))
	if err != nil || math.Abs(from-102) > 1e-6 || math.Abs(to-132.5) > 1e-6 {
		t.Errorf("with phases: %v, %v, %v; want 102, 132.5", from, to, err)
	}
	for _, bad := range []string{
		"driver: phase=measure at=" + wall.Format(time.RFC3339Nano) + "\n",
		"driver: phase=measure at=x\ndriver: phase=measure-end at=" + wall.Format(time.RFC3339Nano) + "\n",
		"driver: phase=measure at=" + wall.Format(time.RFC3339Nano) + "\ndriver: phase=measure-end at=" + wall.Format(time.RFC3339Nano) + "\n",
	} {
		if _, _, err := measureWindow(tr, []byte(bad)); err == nil {
			t.Errorf("measureWindow accepted %q", bad)
		}
	}
	if _, _, err := measureWindow(&runlooptrace.Trace{Records: tr.Records[1:]}, []byte(phases)); err == nil {
		t.Error("measureWindow accepted a trace without a clock record")
	}
}

// Command appkit-wait measures how long AppKit takes to dispatch scroll
// events to a minimal view that uses none of ambi's UI or platform code
// (D3522): the time from NSEvent.timestamp to the view's scrollWheel:, read
// the way ambi's window reads input_wait_ms. The e2e test
// TestDispatchWaitAppKit injects the same touchpad gestures as the
// scrolling loads into it; a person can also scroll it with a real
// touchpad (scripts/dispatch-wait.sh trackpad).
//
// Modes: idle only records; link also runs the view's display link while
// scrolls arrive, as ambi's window does; work adds busy time to each frame;
// metal also presents each frame through a CAMetalLayer set up as ambi's
// window sets up its own. The summary goes to stdout at the end of stdin,
// after -duration, or when the window closes. -summarize pools the
// samples.csv files of several runs into one summary instead of opening a
// window.
//
// -trace records the main run loop with internal/runlooptrace, the only
// ambi package the probe imports (D3523); -summarize-trace reads such
// traces, the probe's or an ambi window's, and reports where the run loop
// was when each scroll event arrived. -coalesce=false turns AppKit's event
// coalescing off (NSEvent.mouseCoalescingEnabled) to tell whether it holds
// scroll events for the display link frame (D3523).
package main

import (
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
)

// sample is one scrollWheel: call.
type sample struct {
	at       float64 // dispatch, seconds of host time (CACurrentMediaTime)
	event    float64 // NSEvent.timestamp, seconds of host time
	phase    uint64  // NSEvent.phase
	momentum uint64  // NSEvent.momentumPhase
	dy       float64 // scrollingDeltaY
}

// wait is the time from the event to its dispatch in milliseconds, what
// ambi records as input_wait_ms (D1167).
func (s sample) wait() float64 { return (s.at - s.event) * 1000 }

// NSEventPhase bits.
const (
	phaseBegan   = 1
	phaseChanged = 4
	phaseEnded   = 8
)

// dist holds nearest-rank percentiles, as profile-summary computes them.
type dist struct {
	n                    int
	p50, p95, p99, worst float64
	mean                 float64
}

func distOf(v []float64) dist {
	if len(v) == 0 {
		return dist{}
	}
	s := slices.Sorted(slices.Values(v))
	sum := 0.0
	for _, x := range s {
		sum += x
	}
	return dist{n: len(s), p50: percentile(s, 50), p95: percentile(s, 95), p99: percentile(s, 99),
		worst: s[len(s)-1], mean: sum / float64(len(s))}
}

func percentile(sorted []float64, p float64) float64 {
	i := int(math.Ceil(p/100*float64(len(sorted)))) - 1
	return sorted[max(i, 0)]
}

func (d dist) String() string {
	if d.n == 0 {
		return "none"
	}
	return fmt.Sprintf("P50 %.3f, P95 %.3f, P99 %.3f, max %.3f, mean %.3f ms (n=%d)", d.p50, d.p95, d.p99, d.worst, d.mean, d.n)
}

// histogram counts v in bins of 1 ms from 0 to bins ms; the last bin also
// holds everything above.
func histogram(v []float64, bins int) []int {
	h := make([]int, bins)
	for _, x := range v {
		h[min(max(int(x), 0), bins-1)]++
	}
	return h
}

func writeHistogram(w io.Writer, title string, v []float64, bins int) {
	fmt.Fprintf(w, "%s (1 ms bins):\n", title)
	if len(v) == 0 {
		return
	}
	for i, c := range histogram(v, bins) {
		label := fmt.Sprintf("%d-%d", i, i+1)
		if i == bins-1 {
			label = fmt.Sprintf(">=%d", i)
		}
		fmt.Fprintf(w, "  %6s ms %6d %5.1f%% %s\n", label, c, 100*float64(c)/float64(len(v)),
			strings.Repeat("#", (c*50+len(v)-1)/len(v)))
	}
}

// summarize writes the waits of the samples of runs and the gaps between
// consecutive changes of a gesture within a run: their event times show
// the injection's cadence, their dispatch times whether the system
// delivers them at another one.
func summarize(w io.Writer, mode string, runs ...[]sample) {
	var events, begins, changes, ends, others int
	var waits, eventGaps, dispatchGaps []float64
	for _, samples := range runs {
		events += len(samples)
		for i, s := range samples {
			waits = append(waits, s.wait())
			switch {
			case s.phase&phaseBegan != 0:
				begins++
			case s.phase&phaseEnded != 0:
				ends++
			case s.phase&phaseChanged != 0:
				changes++
				if i > 0 && samples[i-1].phase&phaseChanged != 0 {
					eventGaps = append(eventGaps, (s.event-samples[i-1].event)*1000)
					dispatchGaps = append(dispatchGaps, (s.at-samples[i-1].at)*1000)
				}
			default: // momentum and phaseless wheel events
				others++
			}
		}
	}
	fmt.Fprintf(w, "appkit-wait: mode=%s runs=%d events=%d begins=%d changes=%d ends=%d others=%d\n", mode, len(runs), events, begins, changes, ends, others)
	fmt.Fprintf(w, "wait (NSEvent.timestamp to scrollWheel:): %v\n", distOf(waits))
	fmt.Fprintf(w, "event gap between changes: %v\n", distOf(eventGaps))
	fmt.Fprintf(w, "dispatch gap between changes: %v\n", distOf(dispatchGaps))
	writeHistogram(w, "wait", waits, 13)
	writeHistogram(w, "dispatch gap between changes", dispatchGaps, 21)
}

const samplesHeader = "at_s,event_s,wait_ms,phase,momentum,dy"

// writeSamples writes samples as CSV, times in seconds of host time.
func writeSamples(w io.Writer, samples []sample) {
	fmt.Fprintln(w, samplesHeader)
	for _, s := range samples {
		fmt.Fprintf(w, "%.6f,%.6f,%.3f,%d,%d,%g\n", s.at, s.event, s.wait(), s.phase, s.momentum, s.dy)
	}
}

// readSamples reads what writeSamples wrote.
func readSamples(r io.Reader) ([]sample, error) {
	rows, err := csv.NewReader(r).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || strings.Join(rows[0], ",") != samplesHeader {
		return nil, fmt.Errorf("not an appkit-wait samples.csv: want the header %s", samplesHeader)
	}
	samples := make([]sample, 0, len(rows)-1)
	for i, row := range rows[1:] {
		var s sample
		var errs [5]error
		s.at, errs[0] = strconv.ParseFloat(row[0], 64)
		s.event, errs[1] = strconv.ParseFloat(row[1], 64)
		s.phase, errs[2] = strconv.ParseUint(row[3], 10, 64)
		s.momentum, errs[3] = strconv.ParseUint(row[4], 10, 64)
		s.dy, errs[4] = strconv.ParseFloat(row[5], 64)
		for _, err := range errs {
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", i+2, err)
			}
		}
		samples = append(samples, s)
	}
	return samples, nil
}

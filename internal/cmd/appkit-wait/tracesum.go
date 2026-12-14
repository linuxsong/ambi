package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/linuxsong/ambi/internal/runlooptrace"
)

// summarizeTraceFile writes the run-loop summary of the trace at path over
// its measured window (measureWindow).
func summarizeTraceFile(w io.Writer, path, phases string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	tr, err := runlooptrace.Read(f)
	if err != nil {
		return err
	}
	var text []byte
	if phases != "" {
		if text, err = os.ReadFile(phases); err != nil {
			return err
		}
	}
	from, to, err := measureWindow(tr, text)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "# %s\n", path)
	runlooptrace.Analyze(tr, from, to).Write(w)
	return nil
}

// measureWindow returns the host times the trace's measurement spans: from
// the measure phase to the measure-end phase of a load's phases.txt, given
// as phases, or else from the trace's last mark, which the probe adds on a
// "measure" line, or its first record, to its last record.
func measureWindow(tr *runlooptrace.Trace, phases []byte) (from, to float64, err error) {
	if len(tr.Records) == 0 {
		return 0, 0, errors.New("empty trace")
	}
	if phases == nil {
		from, to = tr.Records[0].T, tr.Records[len(tr.Records)-1].T
		if m, ok := tr.LastMark(); ok {
			from = m
		}
		return from, to, nil
	}
	start, end, err := phaseTimes(phases)
	if err != nil {
		return 0, 0, err
	}
	from, ok := tr.HostTime(start)
	if !ok {
		return 0, 0, errors.New("the trace has no clock record")
	}
	to, _ = tr.HostTime(end)
	return from, to, nil
}

// phaseTimes reads the measure and measure-end phases from a load's
// phases.txt, whose lines read "driver: phase=<name> at=<RFC 3339 time>".
func phaseTimes(text []byte) (measure, end time.Time, err error) {
	var found [2]bool
	sc := bufio.NewScanner(bytes.NewReader(text))
	for sc.Scan() {
		var name, at string
		for f := range strings.FieldsSeq(sc.Text()) {
			if v, ok := strings.CutPrefix(f, "phase="); ok {
				name = v
			} else if v, ok := strings.CutPrefix(f, "at="); ok {
				at = v
			}
		}
		var i int
		switch name {
		case "measure":
			i = 0
		case "measure-end":
			i = 1
		default:
			continue
		}
		if found[i] {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, at)
		if err != nil {
			return measure, end, fmt.Errorf("phase %s: %w", name, err)
		}
		found[i] = true
		if i == 0 {
			measure = t
		} else {
			end = t
		}
	}
	if !found[0] || !found[1] {
		return measure, end, errors.New("phases lack measure or measure-end")
	}
	if !end.After(measure) {
		return measure, end, errors.New("measure-end is not after measure")
	}
	return measure, end, nil
}

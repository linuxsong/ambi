//go:build !ambi_metrics

package ui

import (
	"image"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func profileBenchmark(*testing.B, *Headless) func() { return func() {} }

func currentPresentationSubmitID() uint64 { return uint64(nextPresentationSubmitSeq.Load()) }

func enableMetricsForPresentationTest(*windowRuntime) {}

func TestProfileNeedsMetricsBuild(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(profileEnv, dir)
	a := newApp(nil, nil)
	var errs []error
	a.onError = func(err error) { errs = append(errs, err) }
	a.startProfile()
	entries, _ := os.ReadDir(dir)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "ambi_metrics") || len(entries) != 0 {
		t.Fatalf("errors %v, files %v", errs, entries)
	}
}

func TestProfileDisabledNoOp(t *testing.T) {
	if frameMetricsEnabled {
		t.Fatal("frameMetricsEnabled must be false in default builds")
	}
	s := noteRunEnter()
	s.notePlatformStart()
	s.notePlatformEnd()
	s.noteFontEnd()

	a := newApp(nil, nil)
	var errs []error
	a.onError = func(err error) { errs = append(errs, err) }
	t.Setenv(profileEnv, "")
	a.startProfile()
	if len(errs) != 0 {
		t.Fatalf("unexpected error when %s is empty: %v", profileEnv, errs)
	}

	a.profileAttachStartup(s)
	a.profileReady()
	w := &windowRuntime{id: "w1"}
	a.profileWindow(w)
	a.profileFirstWindowStart(w)
	a.profileFirstWindowEnd(w)
	w.metricNoteResubmit(1)
	w.profileFirstSubmit(0, firstFrameStartupMetrics{}, time.Time{})
	a.stopProfile()
}

func hasUIStructFieldNamed(t reflect.Type, name string) bool {
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Name == name {
			return true
		}
		if f.Type.Kind() == reflect.Struct && hasUIStructFieldNamed(f.Type, name) {
			return true
		}
	}
	return false
}

func TestDefaultBuildOmitsPresentationHotPathOverhead(t *testing.T) {
	if unsafe.Sizeof(metricsState{}) != 0 || unsafe.Sizeof(renderMetricsSubmit{}) != 0 || unsafe.Sizeof(renderMetricsReceipt{}) != 0 {
		t.Fatalf("expected zero-sized diagnostic structs in !ambi_metrics, got state=%d submit=%d receipt=%d",
			unsafe.Sizeof(metricsState{}), unsafe.Sizeof(renderMetricsSubmit{}), unsafe.Sizeof(renderMetricsReceipt{}))
	}
	type submissionNoMetrics struct {
		_ *windowRuntime             // window
		_ uint64                     // generation
		_ *scene.Scene               // scene
		_ []platform.HostSpec        // hosts
		_ int                        // width
		_ int                        // height
		_ time.Time                  // target
		_ submitFlags                // flags (1 B)
		_ uint8                      // padding (1 B)
		_ uint16                     // acquireStall100us (2 B)
		_ uint32                     // submitSeq (4 B)
		_ time.Time                  // signal
		_ platform.PresentationFrame // presentFrame
	}
	type receiptNoMetrics struct {
		_ *windowRuntime             // window
		_ uint64                     // generation
		_ uint64                     // surfaceGen
		_ uint64                     // deviceEpoch
		_ renderOutcome              // outcome (1 B)
		_ uint8                      // padding (1 B)
		_ receiptFlags               // flags (2 B)
		_ uint32                     // submitSeq (4 B)
		_ error                      // err
		_ platform.PresentationFrame // presentFrame
		_ func()                     // releaseDestroy
		_ func()                     // onShutdownDone
		_ func(*image.RGBA, error)   // onShotDone
		_ *image.RGBA                // shotImage
		_ error                      // shotErr
	}
	if got := unsafe.Sizeof(renderSubmission{}); got != 136 || got != unsafe.Sizeof(submissionNoMetrics{}) {
		t.Fatalf("renderSubmission size = %d, want 136 (layout match %d)",
			got, unsafe.Sizeof(submissionNoMetrics{}))
	}
	if got := unsafe.Sizeof(renderReceipt{}); got != 120 || got != unsafe.Sizeof(receiptNoMetrics{}) {
		t.Fatalf("renderReceipt size = %d, want 120 (layout match %d)",
			got, unsafe.Sizeof(receiptNoMetrics{}))
	}
}

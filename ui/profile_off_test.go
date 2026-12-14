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

func currentPresentationSubmitID() uint64 { return 0 }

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
	if hasUIStructFieldNamed(reflect.TypeOf(renderSubmission{}), "submitID") {
		t.Fatal("default !ambi_metrics renderSubmission must not contain submitID field")
	}
	if hasUIStructFieldNamed(reflect.TypeOf(renderReceipt{}), "submitID") {
		t.Fatal("default !ambi_metrics renderReceipt must not contain submitID field")
	}
	type submissionNoMetrics struct {
		window        *windowRuntime
		generation    uint64
		scene         *scene.Scene
		hosts         []platform.HostSpec
		width, height int
		target        time.Time
		syncResize    bool
		hasExitGhosts bool
		ownFrame      bool
		signal        time.Time
		presentFrame  platform.PresentationFrame
	}
	type receiptNoMetrics struct {
		window            *windowRuntime
		generation        uint64
		surfaceGen        uint64
		deviceEpoch       uint64
		outcome           renderOutcome
		surfaceReady      bool
		ownFrame          bool
		slotFreed         bool
		deviceFailed      bool
		abandonedOverflow bool
		alreadyReported   bool
		windowClosed      bool
		err               error
		presentFrame      platform.PresentationFrame
		releaseDestroy    func()
		onShutdownDone    func()
		onShotDone        func(*image.RGBA, error)
		shotImage         *image.RGBA
		shotErr           error
	}
	if unsafe.Sizeof(renderSubmission{}) != unsafe.Sizeof(submissionNoMetrics{}) {
		t.Fatalf("renderSubmission size = %d, want %d (zero diagnostic overhead)",
			unsafe.Sizeof(renderSubmission{}), unsafe.Sizeof(submissionNoMetrics{}))
	}
	if unsafe.Sizeof(renderReceipt{}) != unsafe.Sizeof(receiptNoMetrics{}) {
		t.Fatalf("renderReceipt size = %d, want %d (zero diagnostic overhead)",
			unsafe.Sizeof(renderReceipt{}), unsafe.Sizeof(receiptNoMetrics{}))
	}
}

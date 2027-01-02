//go:build !ambi_metrics

package core

import (
	"os"
	"testing"
	"unsafe"
)

func TestProfileNeedsMetricsBuild(t *testing.T) {
	if frameMetricsEnabled {
		t.Fatal("frameMetricsEnabled must be false in default build")
	}
	if shouldPreinitFontsForProfile() {
		t.Fatal("shouldPreinitFontsForProfile() must be false in default build")
	}
}

func TestProfileDisabledNoOp(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(profileEnv, dir)
	a := NewApp()
	a.startProfile()
	a.profileAttachStartup(noteRunEnter())
	a.profileReady()
	a.stopProfile()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	if len(entries) != 0 {
		t.Fatalf("default build created profile artifacts: %d entries", len(entries))
	}
}

func TestDefaultBuildOmitsPresentationHotPathOverhead(t *testing.T) {
	if unsafe.Sizeof(appProfile{}) != 0 ||
		unsafe.Sizeof(metricsState{}) != 0 ||
		unsafe.Sizeof(renderMetricsSubmit{}) != 0 ||
		unsafe.Sizeof(renderMetricsReceipt{}) != 0 ||
		unsafe.Sizeof(savedActiveFrame{}) != 0 {
		t.Fatal("metrics stub structs must be 0 B in default build")
	}
}

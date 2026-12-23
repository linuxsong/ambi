//go:build ambi_gpufault && !wasm && !android && !ios

package wgpunative

import (
	"errors"
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestFaultOpenStages(t *testing.T) {
	lib, err := Load()
	if errors.Is(err, ErrLibraryNotFound) {
		skipOrRequireGPU(t, fmt.Errorf("wgpu-native unavailable: %w", err))
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { webgpu.SetFaultForTest("") })

	// instance fault -> StageLibrary, not ErrNoAdapter.
	webgpu.SetFaultForTest("instance:1")
	dev, rep, err := OpenWithOptions(lib, nil, OpenOptions{})
	if dev != nil || err == nil {
		t.Fatalf("instance fault: dev=%v err=%v", dev, err)
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageLibrary {
		t.Fatalf("instance fault stage = (%v, %v), want library (err=%v)", stage, ok, err)
	}
	if errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("instance fault must not match ErrNoAdapter: %v", err)
	}
	if rep == nil || rep.ErrorStage != webgpu.StageLibrary {
		t.Fatalf("instance fault report = %+v", rep)
	}

	// adapter fault -> StageAdapter + ErrNoAdapter.
	webgpu.SetFaultForTest("adapter:1")
	dev, rep, err = OpenWithOptions(lib, nil, OpenOptions{})
	if dev != nil || err == nil {
		t.Fatalf("adapter fault: dev=%v err=%v", dev, err)
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageAdapter {
		t.Fatalf("adapter fault stage = (%v, %v), want adapter (err=%v)", stage, ok, err)
	}
	if !errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("adapter fault must match ErrNoAdapter: %v", err)
	}
	if rep == nil || rep.ErrorStage != webgpu.StageAdapter {
		t.Fatalf("adapter fault report = %+v", rep)
	}

	// Clean open first to check whether a real GPU adapter is accessible in this environment.
	webgpu.SetFaultForTest("")
	dev, rep, err = OpenWithOptions(lib, nil, OpenOptions{})
	if errors.Is(err, webgpu.ErrNoAdapter) {
		skipOrRequireGPU(t, fmt.Errorf("no GPU adapter accessible in this environment: %w", err))
	}
	if err != nil {
		t.Fatalf("clean OpenWithOptions failed: %v", err)
	}
	info := dev.AdapterInfo()
	dev.Close()
	if info.Name == "" || info.MaxTextureDimension2D == 0 || info.WGPUVersion == "" {
		t.Fatalf("incomplete AdapterInfo: %+v", info)
	}
	if rep == nil || rep.Selected == nil || len(rep.Candidates) == 0 {
		t.Fatalf("incomplete OpenReport: %+v", rep)
	}

	// device fault -> StageDevice, MUST NOT match ErrNoAdapter (ADR-056 §4.1).
	webgpu.SetFaultForTest("device")
	dev, rep, err = OpenWithOptions(lib, nil, OpenOptions{})
	if dev != nil || err == nil {
		t.Fatalf("device fault: dev=%v err=%v", dev, err)
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageDevice {
		t.Fatalf("device fault stage = (%v, %v), want device (err=%v)", stage, ok, err)
	}
	if errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("device fault must NOT wrap webgpu.ErrNoAdapter: %v", err)
	}
	if rep == nil || rep.ErrorStage != webgpu.StageDevice || len(rep.Candidates) == 0 {
		t.Fatalf("device fault report = %+v", rep)
	}
}

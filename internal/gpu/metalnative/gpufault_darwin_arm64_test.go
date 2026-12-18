//go:build darwin && arm64 && !ios && ambi_gpufault

package metalnative

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestMetalFaultOpenStages(t *testing.T) {
	t.Cleanup(func() { webgpu.SetFaultForTest("") })

	webgpu.SetFaultForTest("instance:1")
	dev, rep, err := OpenWithOptions(OpenOptions{})
	if dev != nil || err == nil {
		t.Fatalf("instance fault: dev=%v err=%v", dev, err)
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageLibrary {
		t.Fatalf("instance stage = (%v, %v), want StageLibrary (err=%v)", stage, ok, err)
	}
	if errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("instance fault must not match ErrNoAdapter: %v", err)
	}
	if rep == nil || rep.ErrorStage != webgpu.StageLibrary {
		t.Fatalf("instance fault report = %+v", rep)
	}

	webgpu.SetFaultForTest("adapter:1")
	dev, rep, err = OpenWithOptions(OpenOptions{})
	if dev != nil || err == nil {
		t.Fatalf("adapter fault: dev=%v err=%v", dev, err)
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageAdapter {
		t.Fatalf("adapter stage = (%v, %v), want StageAdapter (err=%v)", stage, ok, err)
	}
	if !errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("adapter fault must match ErrNoAdapter: %v", err)
	}

	webgpu.SetFaultForTest("device")
	dev, rep, err = OpenWithOptions(OpenOptions{})
	if dev != nil || err == nil {
		t.Fatalf("device fault: dev=%v err=%v", dev, err)
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageDevice {
		t.Fatalf("device stage = (%v, %v), want StageDevice (err=%v)", stage, ok, err)
	}
	if errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("device fault must NOT wrap ErrNoAdapter: %v", err)
	}
	if rep == nil || rep.ErrorStage != webgpu.StageDevice || len(rep.Candidates) == 0 {
		t.Fatalf("device fault report = %+v", rep)
	}
}

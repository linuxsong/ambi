//go:build linux && !android && (amd64 || arm64) && ambi_gpufault

package vulkannative

import (
	"errors"
	"os"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestOpenWithOptionsGPUFaultInjection(t *testing.T) {
	t.Cleanup(func() { webgpu.SetFaultForTest("") })
	requireVulkanLoaderForTest(t, false)

	// 1. FaultInstance -> StageLibrary, never ErrNoAdapter.
	webgpu.SetFaultForTest("instance:1")
	dev, rep, err := OpenWithOptions(OpenOptions{SuppressDiagnosticPrint: true})
	if dev != nil || err == nil {
		if dev != nil {
			dev.Close()
		}
		t.Fatalf("instance fault: dev=%v err=%v", dev, err)
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageLibrary || rep == nil || rep.ErrorStage != webgpu.StageLibrary {
		t.Fatalf("instance fault stage=(%v, ok=%v) rep=%+v err=%v", stage, ok, rep, err)
	}
	if errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("instance fault must not wrap ErrNoAdapter: %v", err)
	}

	// 2. FaultAdapter -> StageAdapter + ErrNoAdapter.
	webgpu.SetFaultForTest("adapter:1")
	dev, rep, err = OpenWithOptions(OpenOptions{SuppressDiagnosticPrint: true})
	if dev != nil || err == nil {
		if dev != nil {
			dev.Close()
		}
		t.Fatalf("adapter fault: dev=%v err=%v", dev, err)
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageAdapter || rep == nil || rep.ErrorStage != webgpu.StageAdapter {
		t.Fatalf("adapter fault stage=(%v, ok=%v) rep=%+v err=%v", stage, ok, rep, err)
	}
	if !errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("adapter fault must wrap ErrNoAdapter: %v", err)
	}

	// 3. Persistent FaultDevice covers all candidates on multi-GPU hosts.
	webgpu.SetFaultForTest("device")
	dev, rep, err = OpenWithOptions(OpenOptions{SuppressDiagnosticPrint: true})
	if dev != nil {
		dev.Close()
		t.Fatalf("device fault unexpectedly opened device: rep=%+v err=%v", rep, err)
	}
	if errors.Is(err, webgpu.ErrNoAdapter) && os.Getenv("AMBI_REQUIRE_VULKAN") != "1" && os.Getenv("AMBI_REQUIRE_GPU") != "1" {
		t.Skipf("Vulkan 1.2 ICD/device unavailable for FaultDevice check: %v", err)
	}
	if err == nil {
		t.Fatalf("device fault returned nil error: rep=%+v", rep)
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageDevice || rep == nil || rep.ErrorStage != webgpu.StageDevice {
		t.Fatalf("device fault stage=(%v, ok=%v) rep=%+v err=%v", stage, ok, rep, err)
	}
	if errors.Is(err, webgpu.ErrNoAdapter) || len(rep.Candidates) == 0 {
		t.Fatalf("device fault must not wrap ErrNoAdapter and must record candidates: rep=%+v err=%v", rep, err)
	}

	// 4. Clear fault and verify subsequent clean open recovers without leaking collectors.
	webgpu.SetFaultForTest("")
	dev, rep, err = OpenWithOptions(OpenOptions{SuppressDiagnosticPrint: true})
	if err != nil || dev == nil || rep == nil || rep.Selected == nil {
		t.Fatalf("post-fault OpenWithOptions failed: dev=%v rep=%+v err=%v", dev, rep, err)
	}
	dev.Close()
}

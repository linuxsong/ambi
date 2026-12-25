//go:build !linux || android || (!amd64 && !arm64)

package vulkannative

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestNonLinuxOpenWithOptionsReturnsUnsupported(t *testing.T) {
	t.Setenv(AdapterEnv, "")
	if Available() {
		t.Fatal("Available() = true on unsupported target, want false")
	}
	dev, err := Open()
	if dev != nil || !errors.Is(err, ErrUnsupported) || !errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("Open() = (%v, %v), want ErrNoAdapter/ErrUnsupported", dev, err)
	}
	dev, rep, err := OpenWithOptions(OpenOptions{MaxInFlight: 8})
	if dev != nil || !errors.Is(err, ErrUnsupported) || !errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("OpenWithOptions() = (%v, %v), want ErrNoAdapter/ErrUnsupported", dev, err)
	}
	if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageAdapter {
		t.Fatalf("stage = (%v, %v), want StageAdapter", st, ok)
	}
	if rep == nil || rep.Backend != webgpu.BackendVulkan || rep.AdapterFilter != "auto" ||
		rep.MaxInFlight != 4 || rep.ErrorStage != webgpu.StageAdapter || rep.FormatVersion != DiagnosticReportVersion {
		t.Fatalf("OpenReport = %+v, unexpected fields", rep)
	}
}

//go:build !darwin || !arm64 || ios

package metalnative

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestNonDarwinOpenWithOptionsReturnsUnsupported(t *testing.T) {
	t.Setenv(AdapterEnv, "")
	if Available() {
		t.Fatal("Available() = true on non-darwin/arm64 target, want false")
	}
	dev, rep, err := OpenWithOptions(OpenOptions{})
	if dev != nil || !errors.Is(err, ErrUnsupported) || !errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("OpenWithOptions() = (%v, %v), want ErrNoAdapter/ErrUnsupported", dev, err)
	}
	if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageAdapter {
		t.Fatalf("stage = (%v, %v), want StageAdapter", st, ok)
	}
	if rep == nil || rep.AdapterFilter != "auto" || rep.ErrorStage != webgpu.StageAdapter {
		t.Fatalf("OpenReport = %+v, want AdapterFilter=auto and ErrorStage=StageAdapter", rep)
	}
}

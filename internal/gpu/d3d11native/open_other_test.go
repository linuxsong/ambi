//go:build !windows || (!amd64 && !arm64)

package d3d11native

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestOpenOtherReturnsUnsupported(t *testing.T) {
	if Available() {
		t.Fatal("Available() = true on non-windows target, want false")
	}
	dev, err := Open()
	if dev != nil {
		t.Fatal("Open() returned non-nil device on non-windows target")
	}
	if !errors.Is(err, ErrUnsupported) || !errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("Open() err = %v, want ErrNoAdapter wrapping ErrUnsupported", err)
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageAdapter {
		t.Fatalf("StageOf(err) = (%v, %v), want (StageAdapter, true)", stage, ok)
	}
	_, rep, err := OpenWithOptions(OpenOptions{AdapterOverride: "software", MaxInFlight: 4})
	if err == nil || rep == nil {
		t.Fatalf("OpenWithOptions = (rep=%v, err=%v), want report and error", rep, err)
	}
	if rep.Backend != webgpu.BackendD3D11 || rep.AdapterFilter != "software" || rep.MaxInFlight != 4 {
		t.Fatalf("unexpected stub OpenReport: %+v", rep)
	}
}

func TestNormalizeOpenOptionsMaxInFlight(t *testing.T) {
	cases := []struct {
		in   int
		want int
	}{
		{-1, 1},
		{0, 1},
		{1, 1},
		{2, 2},
		{3, 3},
		{4, 4},
		{99, 4},
	}
	for _, tc := range cases {
		filter, got := normalizeOpenOptions(OpenOptions{AdapterOverride: "auto", MaxInFlight: tc.in})
		if filter != "auto" || got != tc.want {
			t.Fatalf("normalizeOpenOptions(MaxInFlight=%d) = (%q, %d), want (\"auto\", %d)", tc.in, filter, got, tc.want)
		}
		_, rep, err := OpenWithOptions(OpenOptions{MaxInFlight: tc.in})
		if err == nil || rep == nil || rep.MaxInFlight != tc.want {
			t.Fatalf("OpenWithOptions(MaxInFlight=%d) = (rep=%+v, err=%v), want MaxInFlight=%d", tc.in, rep, err, tc.want)
		}
	}
}

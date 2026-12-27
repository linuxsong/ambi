package webgpu

import (
	"errors"
	"testing"
)

func TestStageErrorWrapAndExtract(t *testing.T) {
	base := errors.New("boom")
	err := WrapStage(StageDevice, base)
	if !errors.Is(err, base) {
		t.Fatalf("Unwrap lost base error: %v", err)
	}
	stage, ok := StageOf(err)
	if !ok || stage != StageDevice {
		t.Fatalf("StageOf = (%v, %v), want (%v, true)", stage, ok, StageDevice)
	}
	// WrapStage preserves an existing inner stage.
	wrappedAgain := WrapStage(StageSurface, err)
	stage, ok = StageOf(wrappedAgain)
	if !ok || stage != StageDevice {
		t.Fatalf("StageOf after WrapStage = (%v, %v), want (%v, true)", stage, ok, StageDevice)
	}
	// ForceStage overrides the outermost stage while preserving Unwrap chain.
	forced := ForceStage(StageDeviceLost, err)
	stage, ok = StageOf(forced)
	if !ok || stage != StageDeviceLost {
		t.Fatalf("StageOf after ForceStage = (%v, %v), want (%v, true)", stage, ok, StageDeviceLost)
	}
	if !errors.Is(forced, base) {
		t.Fatalf("ForceStage broke Unwrap chain: %v", forced)
	}
	if WrapStage(StageLibrary, nil) != nil {
		t.Fatal("WrapStage(nil) must return nil")
	}
	if _, ok := StageOf(base); ok {
		t.Fatal("StageOf(plain error) should be false")
	}
	// Outer StageUnknown must not mask an inner concrete StageError.
	masked := &StageError{Stage: StageUnknown, Err: WrapStage(StageAdapter, base)}
	if st, ok := StageOf(masked); !ok || st != StageAdapter {
		t.Fatalf("StageOf(StageUnknown wrapping StageAdapter) = (%v, %v), want (adapter, true)", st, ok)
	}
	for _, s := range []Stage{StageLibrary, StageAdapter, StageDevice, StageSurface, StageDeviceLost} {
		if s.String() == "" {
			t.Fatalf("empty string for stage %d", s)
		}
	}
	for _, at := range []AdapterType{AdapterTypeDiscrete, AdapterTypeIntegrated, AdapterTypeVirtual, AdapterTypeSoftware, AdapterTypeOther} {
		if at.String() == "" {
			t.Fatalf("empty string for adapter type %d", at)
		}
	}
	for _, b := range []Backend{BackendD3D11, BackendD3D12, BackendMetal, BackendVulkan, BackendUndefined} {
		if b.String() == "" {
			t.Fatalf("empty string for backend %d", b)
		}
	}
	if got := BackendD3D11.String(); got != "D3D11" {
		t.Fatalf("BackendD3D11.String() = %q, want D3D11", got)
	}
}

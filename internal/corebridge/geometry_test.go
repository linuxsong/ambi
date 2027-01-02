package corebridge

import (
	"testing"
	"unsafe"
)

type stubGeometryBridge struct {
	dto WindowGeometryDTO
	ok  bool
}

func (s stubGeometryBridge) WindowGeometry(any) (WindowGeometryDTO, bool) {
	return s.dto, s.ok
}

func TestWindowGeometryDTOContract(t *testing.T) {
	var bridge GeometryBridge = stubGeometryBridge{
		dto: WindowGeometryDTO{
			Placement:    "mac:v1:opaque",
			NormalWidth:  800,
			NormalHeight: 600,
			State:        1,
		},
		ok: true,
	}
	got, ok := bridge.WindowGeometry("win")
	if !ok || got.Placement != "mac:v1:opaque" || got.NormalWidth != 800 || got.NormalHeight != 600 || got.State != 1 {
		t.Fatalf("WindowGeometry() = (%+v, %v), unexpected", got, ok)
	}
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if sz := unsafe.Sizeof(WindowGeometryDTO{}); sz != 32 {
			t.Fatalf("sizeof(WindowGeometryDTO) = %d, want 32", sz)
		}
	}
}

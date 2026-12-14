//go:build windows

package win32

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestParseScrollbarPreference(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value uint64
		kind  uint32
		err   error
		want  platform.ScrollbarPreference
	}{
		{"always", 0, registry.DWORD, nil, platform.ScrollbarAlways},
		{"automatic", 1, registry.DWORD, nil, platform.ScrollbarAutoHide},
		{"nonzero", 42, registry.DWORD, nil, platform.ScrollbarAutoHide},
		{"missing", 0, 0, registry.ErrNotExist, platform.ScrollbarAutoHide},
		{"wrong type", 0, registry.QWORD, nil, platform.ScrollbarAutoHide},
		{"read failed", 0, registry.DWORD, windows.ERROR_ACCESS_DENIED, platform.ScrollbarAutoHide},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseScrollbarPreference(tc.value, tc.kind, tc.err); got != tc.want {
				t.Fatalf("preference = %v, want %v", got, tc.want)
			}
		})
	}
}

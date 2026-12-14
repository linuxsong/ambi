//go:build windows

package inputinject

import (
	"errors"
	"slices"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestCheckDPIAwareness(t *testing.T) {
	for _, tc := range []struct {
		name      string
		setErr    error
		awareness int32
		want      error
	}{
		{"per monitor", nil, 2, nil},
		{"already per monitor", windows.ERROR_ACCESS_DENIED, 2, nil},
		{"already system aware", windows.ERROR_ACCESS_DENIED, 1, ErrUnsupported},
		{"already unaware", windows.ERROR_ACCESS_DENIED, 0, ErrUnsupported},
		{"thread override", nil, 1, ErrUnsupported},
		{"invalid context", nil, -1, ErrUnsupported},
		{"unexpected failure", windows.ERROR_INVALID_PARAMETER, 2, ErrUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkDPIAwareness(tc.setErr, tc.awareness); !errors.Is(err, tc.want) {
				t.Fatalf("checkDPIAwareness(%v, %d) = %v, want %v", tc.setErr, tc.awareness, err, tc.want)
			}
		})
	}
}

// SendInput rejects records whose size is not sizeof(INPUT).
func TestInputSize(t *testing.T) {
	want := uintptr(40)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		want = 28
	}
	if got := unsafe.Sizeof(Input{}); got != want {
		t.Fatalf("Input is %d bytes, want %d", got, want)
	}
}

func TestPendingReleases(t *testing.T) {
	in := []Input{
		KeyInput(VKLControl, true), KeyInput(VKLeft, true), KeyInput(VKLeft, false),
		MouseInput(MouseLeftDown, 0), MouseInput(MouseRightDown, 0), MouseInput(MouseLeftUp, 0),
		UnicodeInput('a', true), UnicodeInput('a', false), UnicodeInput('b', true),
	}
	want := []Input{KeyInput(VKLControl, false), MouseInput(MouseRightUp, 0), UnicodeInput('b', false)}
	if got := pendingReleases(in); !slices.Equal(got, want) {
		t.Fatalf("pending releases = %+v, want %+v", got, want)
	}
}

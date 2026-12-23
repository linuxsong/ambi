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

func TestMoveInputForAndButtonBounds(t *testing.T) {
	if _, err := moveInputFor(10, 20, 0, 0, 0, 1080); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("zero width err = %v, want ErrUnsupported", err)
	}
	if _, err := moveInputFor(10, 20, 0, 0, 1920, -1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("negative height err = %v, want ErrUnsupported", err)
	}
	in, err := moveInputFor(100, 200, -100, 0, 2000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	wantDX := int32((int64(200)*65536 + 1999) / 2000)
	wantDY := int32((int64(200)*65536 + 999) / 1000)
	if in.kind != inputMouse || in.data.dx != wantDX || in.data.dy != wantDY || in.data.flags != MouseMove|MouseAbsolute|MouseVirtualDesk {
		t.Fatalf("moveInputFor = %+v, want dx=%d dy=%d", in, wantDX, wantDY)
	}
	var w winWindow
	if err := w.button(0, 0, ButtonMiddle+1, true); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("button out of range err = %v, want ErrUnsupported", err)
	}
}

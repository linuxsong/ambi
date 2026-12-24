package web

import (
	"bytes"
	"errors"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestDecodeControlBatchValidAndMulti(t *testing.T) {
	batch := bytes.Join([][]byte{
		EncodeResize(1280, 720, 2, 2560, 1440),
		EncodeFocus(true),
		EncodeVisibility(false),
		EncodeAppearance(true, true),
	}, nil)

	msgs, err := DecodeControlBatch(batch)
	if err != nil {
		t.Fatalf("DecodeControlBatch failed: %v", err)
	}
	if len(msgs) != 4 {
		t.Fatalf("len(msgs) = %d, want 4", len(msgs))
	}
	if msgs[0].Type != MsgResize || msgs[0].Width != 1280 || msgs[0].Height != 720 || msgs[0].Scale != 2 || msgs[0].PhysWidth != 2560 || msgs[0].PhysHeight != 1440 {
		t.Fatalf("unexpected resize msg: %+v", msgs[0])
	}
	if msgs[1].Type != MsgFocus || !msgs[1].Focused {
		t.Fatalf("unexpected focus msg: %+v", msgs[1])
	}
	if msgs[2].Type != MsgVisibility || msgs[2].DocVisible {
		t.Fatalf("unexpected visibility msg: %+v", msgs[2])
	}
	if msgs[3].Type != MsgAppearance || !msgs[3].Dark || !msgs[3].ReducedMotion {
		t.Fatalf("unexpected appearance msg: %+v", msgs[3])
	}

	// Physical sizes above 8192 up to 16384 must be preserved faithfully.
	wide := EncodeResize(16384, 1, 1, 16384, 1)
	wideMsgs, err := DecodeControlBatch(wide)
	if err != nil || wideMsgs[0].PhysWidth != 16384 || wideMsgs[0].PhysHeight != 1 {
		t.Fatalf("wide resize = (%+v, %v), want 16384x1", wideMsgs, err)
	}

	for _, phase := range []LifecyclePhase{LifecycleSuspend, LifecycleResume, LifecycleUnload} {
		lc, err := DecodeControlBatch(EncodePageLifecycle(phase, phase == LifecycleResume))
		if err != nil || len(lc) != 1 || lc[0].Phase != phase || lc[0].DocVisible != (phase == LifecycleResume) {
			t.Fatalf("lifecycle phase %d = (%+v, %v)", phase, lc, err)
		}
	}
}

func TestDecodeControlBatchRejections(t *testing.T) {
	nan32 := float32(math.NaN())
	inf32 := float32(math.Inf(1))

	cases := []struct {
		name string
		data []byte
		want error
	}{
		{name: "empty", data: nil, want: ErrEmptyControlBatch},
		{name: "too_large", data: make([]byte, MaxControlBatchBytes+1), want: ErrControlBatchTooLarge},
		{name: "reserved_op_2", data: []byte{2, 0}, want: ErrUnknownControlMsg},
		{name: "reserved_op_3", data: []byte{3, 0}, want: ErrUnknownControlMsg},
		{name: "reserved_op_4", data: []byte{4, 0}, want: ErrUnknownControlMsg},
		{name: "unknown_op_99", data: []byte{99}, want: ErrUnknownControlMsg},
		{name: "trunc_resize", data: []byte{MsgResize, 0, 0}, want: ErrTruncatedControlMsg},
		{name: "trunc_focus", data: []byte{MsgFocus}, want: ErrTruncatedControlMsg},
		{name: "trunc_visibility", data: []byte{MsgVisibility}, want: ErrTruncatedControlMsg},
		{name: "trunc_appearance", data: []byte{MsgAppearance, 1}, want: ErrTruncatedControlMsg},
		{name: "trunc_lifecycle", data: []byte{MsgPageLifecycle, 1}, want: ErrTruncatedControlMsg},
		{name: "bad_resize_nan_w", data: EncodeResize(nan32, 10, 1, 10, 10), want: ErrInvalidControlValue},
		{name: "bad_resize_inf_h", data: EncodeResize(10, inf32, 1, 10, 10), want: ErrInvalidControlValue},
		{name: "bad_resize_zero_w", data: EncodeResize(0, 10, 1, 10, 10), want: ErrInvalidControlValue},
		{name: "bad_resize_over_max_w", data: EncodeResize(16385, 10, 1, 10, 10), want: ErrInvalidControlValue},
		{name: "bad_resize_over_max_scale", data: EncodeResize(10, 10, 17, 10, 10), want: ErrInvalidControlValue},
		{name: "bad_resize_zero_phys", data: EncodeResize(10, 10, 1, 0, 10), want: ErrInvalidControlValue},
		{name: "bad_resize_over_max_phys", data: EncodeResize(10, 10, 1, 10, 16385), want: ErrInvalidControlValue},
		{name: "bad_focus_bool", data: []byte{MsgFocus, 2}, want: ErrInvalidControlValue},
		{name: "bad_visibility_bool", data: []byte{MsgVisibility, 9}, want: ErrInvalidControlValue},
		{name: "bad_appearance_dark", data: []byte{MsgAppearance, 2, 0}, want: ErrInvalidControlValue},
		{name: "bad_appearance_motion", data: []byte{MsgAppearance, 0, 3}, want: ErrInvalidControlValue},
		{name: "bad_lifecycle_phase_0", data: []byte{MsgPageLifecycle, 0, 0}, want: ErrInvalidControlValue},
		{name: "bad_lifecycle_phase_4", data: []byte{MsgPageLifecycle, 4, 0}, want: ErrInvalidControlValue},
		{name: "bad_lifecycle_bool", data: []byte{MsgPageLifecycle, 1, 2}, want: ErrInvalidControlValue},
		{
			name: "lifecycle_mixed_with_focus",
			data: bytes.Join([][]byte{EncodeFocus(true), EncodePageLifecycle(LifecycleUnload, false)}, nil),
			want: ErrLifecycleMixedBatch,
		},
		{
			name: "lifecycle_leading_mixed_with_visibility",
			data: bytes.Join([][]byte{EncodePageLifecycle(LifecycleSuspend, false), EncodeVisibility(false)}, nil),
			want: ErrLifecycleMixedBatch,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msgs, err := DecodeControlBatch(tc.data)
			if msgs != nil || !errors.Is(err, tc.want) {
				t.Fatalf("DecodeControlBatch(%s) = (%v, %v), want (nil, %v)", tc.name, msgs, err, tc.want)
			}
		})
	}
}

func TestCursorCSS(t *testing.T) {
	cases := []struct {
		c    platform.Cursor
		want string
	}{
		{platform.CursorDefault, "default"},
		{platform.CursorPointer, "pointer"},
		{platform.CursorText, "text"},
		{platform.CursorResizeEW, "ew-resize"},
		{platform.CursorResizeNS, "ns-resize"},
		{platform.CursorGrab, "grab"},
		{platform.CursorGrabbing, "grabbing"},
		{platform.Cursor(255), "default"},
	}
	for _, tc := range cases {
		if got := CursorCSS(tc.c); got != tc.want {
			t.Fatalf("CursorCSS(%d) = %q, want %q", tc.c, got, tc.want)
		}
	}
}

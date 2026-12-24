package web

import (
	"bytes"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestDecodeControlBatchValidAndMulti(t *testing.T) {
	ptrIn := ControlMessage{
		Type:          MsgPointer,
		PointerPhase:  platform.PointerDown,
		PointerType:   platform.PointerPen,
		Eraser:        true,
		Button:        platform.PointerButtonPrimary,
		Buttons:       platform.PointerButtonsPrimary,
		Mods:          platform.ModShift | platform.ModCtrl,
		PointerID:     -7,
		X:             123.5,
		Y:             456.25,
		Pressure:      0.75,
		TiltX:         -30,
		TiltY:         45,
		Twist:         359.5,
		ContactWidth:  12,
		ContactHeight: 16,
		TimestampMs:   1700000000123.5,
	}
	scrollIn := ControlMessage{
		Type:        MsgScroll,
		ScrollPhase: platform.ScrollNoPhase,
		Precise:     false,
		Pinch:       false,
		Mods:        platform.ModCtrl,
		X:           100,
		Y:           200,
		DX:          -12.5,
		DY:          40.25,
		Magnify:     0,
		TimestampMs: 1700000000200,
	}
	pinchIn := ControlMessage{
		Type:        MsgScroll,
		ScrollPhase: platform.ScrollUpdate,
		Precise:     true,
		Pinch:       true,
		Mods:        platform.ModAlt,
		X:           50,
		Y:           60,
		Magnify:     0.25,
		TimestampMs: 1700000000300,
	}
	keyIn := ControlMessage{
		Type:         MsgKey,
		KeyDown:      true,
		KeyRepeat:    true,
		KeyAltGraph:  true,
		KeyIsMac:     true,
		KeyComposing: true,
		Mods:         platform.ModShift | platform.ModCmd,
		KeyLocation:  3,
		TimestampMs:  1700000000400,
		KeyCode:      "KeyA",
		Key:          "你",
	}

	batch := bytes.Join([][]byte{
		EncodeResize(1280, 720, 2, 2560, 1440),
		EncodePointer(ptrIn),
		EncodeScroll(scrollIn),
		EncodeScroll(pinchIn),
		EncodeKey(keyIn),
		EncodeFocus(true),
		EncodeVisibility(false),
		EncodeAppearance(true, true),
	}, nil)

	msgs, err := DecodeControlBatch(batch)
	if err != nil {
		t.Fatalf("DecodeControlBatch failed: %v", err)
	}
	if len(msgs) != 8 {
		t.Fatalf("len(msgs) = %d, want 8", len(msgs))
	}
	if msgs[0].Type != MsgResize || msgs[0].Width != 1280 || msgs[0].Height != 720 || msgs[0].Scale != 2 || msgs[0].PhysWidth != 2560 || msgs[0].PhysHeight != 1440 {
		t.Fatalf("unexpected resize msg: %+v", msgs[0])
	}
	if msgs[1] != ptrIn {
		t.Fatalf("pointer roundtrip mismatch:\ngot:  %+v\nwant: %+v", msgs[1], ptrIn)
	}
	if msgs[2] != scrollIn {
		t.Fatalf("scroll roundtrip mismatch:\ngot:  %+v\nwant: %+v", msgs[2], scrollIn)
	}
	if msgs[3] != pinchIn {
		t.Fatalf("pinch roundtrip mismatch:\ngot:  %+v\nwant: %+v", msgs[3], pinchIn)
	}
	if msgs[4] != keyIn {
		t.Fatalf("key roundtrip mismatch:\ngot:  %+v\nwant: %+v", msgs[4], keyIn)
	}
	if msgs[5].Type != MsgFocus || !msgs[5].Focused {
		t.Fatalf("unexpected focus msg: %+v", msgs[5])
	}
	if msgs[6].Type != MsgVisibility || msgs[6].DocVisible {
		t.Fatalf("unexpected visibility msg: %+v", msgs[6])
	}
	if msgs[7].Type != MsgAppearance || !msgs[7].Dark || !msgs[7].ReducedMotion {
		t.Fatalf("unexpected appearance msg: %+v", msgs[7])
	}

	if got := EncodeKey(ControlMessage{KeyCode: strings.Repeat("a", MaxKeyBytes+1)}); got != nil {
		t.Fatalf("EncodeKey with oversized code must return nil, got len=%d", len(got))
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

	// Verify exact platform enum wire alignment (Leave=4, Cancel=5).
	if platform.PointerLeave != 4 || platform.PointerCancel != 5 {
		t.Fatalf("unexpected platform PointerLeave/Cancel values: %d/%d", platform.PointerLeave, platform.PointerCancel)
	}
	if SyncPolicyKeyCapture != 0x01 || SyncPolicyTextInputActive != 0x04 || SyncPolicyValidMask != 0x05 {
		t.Fatalf("unexpected SyncPolicy bits: key=%x text=%x mask=%x",
			SyncPolicyKeyCapture, SyncPolicyTextInputActive, SyncPolicyValidMask)
	}
}

func mutateByte(src []byte, idx int, val byte) []byte {
	dst := append([]byte(nil), src...)
	dst[idx] = val
	return dst
}

func TestDecodeControlBatchRejections(t *testing.T) {
	nan32 := float32(math.NaN())
	inf32 := float32(math.Inf(1))
	nan64 := math.NaN()

	validPtr := EncodePointer(ControlMessage{
		PointerPhase: platform.PointerMove,
		PointerType:  platform.PointerMouse,
	})
	validScroll := EncodeScroll(ControlMessage{
		ScrollPhase: platform.ScrollNoPhase,
	})
	validKey := EncodeKey(ControlMessage{
		KeyDown: true,
		KeyCode: "KeyA",
		Key:     "a",
	})

	badUTF8Key := EncodeKey(ControlMessage{KeyCode: "KeyA", Key: "a"})
	badUTF8Key[KeyHeaderSize] = 0xff

	badKeyLen := make([]byte, KeyHeaderSize)
	badKeyLen[0] = MsgKey
	badKeyLen[4] = MaxKeyBytes + 1

	cases := []struct {
		name string
		data []byte
		want error
	}{
		{name: "empty", data: nil, want: ErrEmptyControlBatch},
		{name: "too_large", data: make([]byte, MaxControlBatchBytes+1), want: ErrControlBatchTooLarge},
		{name: "unknown_op_99", data: []byte{99}, want: ErrUnknownControlMsg},
		{name: "trunc_resize", data: []byte{MsgResize, 0, 0}, want: ErrTruncatedControlMsg},
		{name: "trunc_pointer", data: validPtr[:PointerPayloadSize-1], want: ErrTruncatedControlMsg},
		{name: "trunc_scroll", data: validScroll[:ScrollPayloadSize-1], want: ErrTruncatedControlMsg},
		{name: "trunc_key_header", data: validKey[:KeyHeaderSize-1], want: ErrTruncatedControlMsg},
		{name: "trunc_key_body", data: validKey[:len(validKey)-1], want: ErrTruncatedControlMsg},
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
		{name: "bad_pointer_phase_0", data: mutateByte(validPtr, 1, 0), want: ErrInvalidControlValue},
		{name: "bad_pointer_phase_6", data: mutateByte(validPtr, 1, 6), want: ErrInvalidControlValue},
		{name: "bad_pointer_type", data: mutateByte(validPtr, 2, 3), want: ErrInvalidControlValue},
		{name: "bad_pointer_primary_flag", data: mutateByte(validPtr, 3, 1), want: ErrInvalidControlValue},
		{name: "bad_pointer_button", data: mutateByte(validPtr, 4, 6), want: ErrInvalidControlValue},
		{name: "bad_pointer_buttons", data: mutateByte(validPtr, 5, 0x20), want: ErrInvalidControlValue},
		{name: "bad_pointer_mods", data: mutateByte(validPtr, 6, 0x10), want: ErrInvalidControlValue},
		{name: "bad_pointer_reserved", data: mutateByte(validPtr, 7, 1), want: ErrInvalidControlValue},
		{name: "bad_pointer_x_oob", data: EncodePointer(ControlMessage{PointerPhase: platform.PointerMove, X: MaxInputCoord + 1}), want: ErrInvalidControlValue},
		{name: "bad_pointer_pressure", data: EncodePointer(ControlMessage{PointerPhase: platform.PointerMove, Pressure: 1.1}), want: ErrInvalidControlValue},
		{name: "bad_pointer_tilt", data: EncodePointer(ControlMessage{PointerPhase: platform.PointerMove, TiltX: -91}), want: ErrInvalidControlValue},
		{name: "bad_pointer_twist_360", data: EncodePointer(ControlMessage{PointerPhase: platform.PointerMove, Twist: 360}), want: ErrInvalidControlValue},
		{name: "bad_pointer_contact", data: EncodePointer(ControlMessage{PointerPhase: platform.PointerMove, ContactWidth: MaxContactSize + 1}), want: ErrInvalidControlValue},
		{name: "bad_pointer_ts_nan", data: EncodePointer(ControlMessage{PointerPhase: platform.PointerMove, TimestampMs: nan64}), want: ErrInvalidControlValue},
		{name: "bad_scroll_phase", data: mutateByte(validScroll, 1, 6), want: ErrInvalidControlValue},
		{name: "bad_scroll_flags", data: mutateByte(validScroll, 2, 0x04), want: ErrInvalidControlValue},
		{name: "bad_scroll_mods", data: mutateByte(validScroll, 3, 0x10), want: ErrInvalidControlValue},
		{name: "bad_scroll_delta_oob", data: EncodeScroll(ControlMessage{DX: MaxInputDelta + 1}), want: ErrInvalidControlValue},
		{name: "bad_scroll_nonpinch_magnify", data: EncodeScroll(ControlMessage{Magnify: 0.1}), want: ErrInvalidControlValue},
		{name: "bad_scroll_pinch_phase_momentum", data: EncodeScroll(ControlMessage{ScrollPhase: platform.ScrollMomentum, Precise: true, Pinch: true}), want: ErrInvalidControlValue},
		{name: "bad_scroll_pinch_not_precise", data: EncodeScroll(ControlMessage{ScrollPhase: platform.ScrollUpdate, Precise: false, Pinch: true}), want: ErrInvalidControlValue},
		{name: "bad_scroll_pinch_nonzero_dx", data: EncodeScroll(ControlMessage{ScrollPhase: platform.ScrollUpdate, Precise: true, Pinch: true, DX: 1}), want: ErrInvalidControlValue},
		{name: "bad_scroll_pinch_magnify_low", data: EncodeScroll(ControlMessage{ScrollPhase: platform.ScrollUpdate, Precise: true, Pinch: true, Magnify: -1}), want: ErrInvalidControlValue},
		{name: "bad_scroll_pinch_magnify_high", data: EncodeScroll(ControlMessage{ScrollPhase: platform.ScrollUpdate, Precise: true, Pinch: true, Magnify: 10.1}), want: ErrInvalidControlValue},
		{name: "bad_scroll_ts_oob", data: EncodeScroll(ControlMessage{TimestampMs: MaxTimestampMs + 1}), want: ErrInvalidControlValue},
		{name: "valid_pinch_boundary_neg", data: EncodeScroll(ControlMessage{ScrollPhase: platform.ScrollNoPhase, Precise: true, Pinch: true, Magnify: -0.999}), want: nil},
		{name: "valid_pinch_boundary_pos", data: EncodeScroll(ControlMessage{ScrollPhase: platform.ScrollEnd, Precise: true, Pinch: true, Magnify: 10}), want: nil},
		{name: "bad_key_flags", data: mutateByte(validKey, 1, 0x20), want: ErrInvalidControlValue},
		{name: "bad_key_mods", data: mutateByte(validKey, 2, 0x10), want: ErrInvalidControlValue},
		{name: "bad_key_location", data: mutateByte(validKey, 3, 4), want: ErrInvalidControlValue},
		{name: "bad_key_codelen", data: badKeyLen, want: ErrInvalidControlValue},
		{name: "bad_key_reserved", data: mutateByte(validKey, 6, 1), want: ErrInvalidControlValue},
		{name: "bad_key_ts", data: EncodeKey(ControlMessage{TimestampMs: -1, KeyCode: "KeyA", Key: "a"}), want: ErrInvalidControlValue},
		{name: "bad_key_utf8", data: badUTF8Key, want: ErrInvalidControlValue},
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
			if tc.want == nil {
				if err != nil || len(msgs) != 1 {
					t.Fatalf("DecodeControlBatch(%s) = (%v, %v), want 1 message and nil error", tc.name, msgs, err)
				}
				return
			}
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

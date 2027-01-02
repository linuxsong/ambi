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
	bridgeKeyIn := ControlMessage{
		Type:                MsgKey,
		KeyDown:             true,
		KeyTextBridgeActive: true,
		KeySeq:              42,
		KeySessionGen:       7,
		TimestampMs:         1700000000410,
		KeyCode:             "KeyA",
		Key:                 "a",
	}
	preeditIn := ControlMessage{
		Type:           MsgTextPreedit,
		TextSessionGen: 7,
		TextCaretU16:   3,
		TimestampMs:    1700000000420,
		TextData:       "你😀",
	}
	commitIn := ControlMessage{
		Type:                MsgTextCommit,
		TextSessionGen:      7,
		OriginKeySeq:        42,
		TextFromComposition: true,
		TimestampMs:         1700000000430,
		TextData:            "你好😀",
	}

	batch := bytes.Join([][]byte{
		EncodeResize(1280, 720, 2, 2560, 1440),
		EncodePointer(ptrIn),
		EncodeScroll(scrollIn),
		EncodeScroll(pinchIn),
		EncodeKey(keyIn),
		EncodeKey(bridgeKeyIn),
		EncodeTextPreedit(preeditIn),
		EncodeTextCommit(commitIn),
		EncodeFocus(true),
		EncodeVisibility(false),
		EncodeAppearance(true, true),
	}, nil)

	msgs, err := DecodeControlBatch(batch)
	if err != nil {
		t.Fatalf("DecodeControlBatch failed: %v", err)
	}
	if len(msgs) != 11 {
		t.Fatalf("len(msgs) = %d, want 11", len(msgs))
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
	if msgs[5] != bridgeKeyIn {
		t.Fatalf("bridge key roundtrip mismatch:\ngot:  %+v\nwant: %+v", msgs[5], bridgeKeyIn)
	}
	if msgs[6] != preeditIn {
		t.Fatalf("preedit roundtrip mismatch:\ngot:  %+v\nwant: %+v", msgs[6], preeditIn)
	}
	if msgs[7] != commitIn {
		t.Fatalf("commit roundtrip mismatch:\ngot:  %+v\nwant: %+v", msgs[7], commitIn)
	}
	if msgs[8].Type != MsgFocus || !msgs[8].Focused {
		t.Fatalf("unexpected focus msg: %+v", msgs[8])
	}
	if msgs[9].Type != MsgVisibility || msgs[9].DocVisible {
		t.Fatalf("unexpected visibility msg: %+v", msgs[9])
	}
	if msgs[10].Type != MsgAppearance || !msgs[10].Dark || !msgs[10].ReducedMotion {
		t.Fatalf("unexpected appearance msg: %+v", msgs[10])
	}

	if got := EncodeKey(ControlMessage{KeyCode: strings.Repeat("a", MaxKeyBytes+1)}); got != nil {
		t.Fatalf("EncodeKey with oversized code must return nil, got len=%d", len(got))
	}
	if got := EncodeTextPreedit(ControlMessage{TextData: strings.Repeat("a", MaxTextPayloadBytes+1)}); got != nil {
		t.Fatalf("EncodeTextPreedit over 60 KiB must return nil, got len=%d", len(got))
	}
	if got := EncodeTextCommit(ControlMessage{TextData: strings.Repeat("a", MaxTextPayloadBytes+1)}); got != nil {
		t.Fatalf("EncodeTextCommit over 60 KiB must return nil, got len=%d", len(got))
	}

	// Exact 60 KiB (20,480 3-byte Han runes) roundtrips atomically inside 64 KiB batch limit.
	exact60k := strings.Repeat("你", MaxTextPayloadBytes/3)
	if len(exact60k) != MaxTextPayloadBytes {
		t.Fatalf("exact60k len = %d, want %d", len(exact60k), MaxTextPayloadBytes)
	}
	bigMsgs, err := DecodeControlBatch(EncodeTextCommit(ControlMessage{TextSessionGen: maxSafeJSInt, TextData: exact60k}))
	if err != nil || len(bigMsgs) != 1 || len(bigMsgs[0].TextData) != MaxTextPayloadBytes || bigMsgs[0].TextSessionGen != maxSafeJSInt {
		t.Fatalf("exact 60 KiB commit roundtrip failed: len=%d err=%v", len(bigMsgs), err)
	}
	bigPre, err := DecodeControlBatch(EncodeTextPreedit(ControlMessage{TextSessionGen: maxSafeJSInt, TextCaretU16: uint32(MaxTextPayloadBytes / 3), TextData: exact60k}))
	if err != nil || len(bigPre) != 1 || len(bigPre[0].TextData) != MaxTextPayloadBytes {
		t.Fatalf("exact 60 KiB preedit roundtrip failed: len=%d err=%v", len(bigPre), err)
	}

	// Physical sizes above 8192 up to 16384 must be preserved faithfully.
	wide := EncodeResize(16384, 1, 1, 16384, 1)
	wideMsgs, err := DecodeControlBatch(wide)
	if err != nil || wideMsgs[0].PhysWidth != 16384 || wideMsgs[0].PhysHeight != 1 {
		t.Fatalf("wide resize = (%+v, %v), want 16384x1", wideMsgs, err)
	}

	for _, tc := range []struct {
		phase LifecyclePhase
		vis   bool
		epoch uint32
		want  []byte
	}{
		{LifecycleSuspend, false, 0, []byte{MsgPageLifecycle, 1, 0, 0, 0, 0, 0, 0}},
		{LifecycleSuspend, false, 7, []byte{MsgPageLifecycle, 1, 0, 0, 7, 0, 0, 0}},
		{LifecycleResume, true, 1, []byte{MsgPageLifecycle, 2, 1, 0, 1, 0, 0, 0}},
		{LifecycleResume, false, 0xffffffff, []byte{MsgPageLifecycle, 2, 0, 0, 0xff, 0xff, 0xff, 0xff}},
		{LifecycleUnload, false, 0, []byte{MsgPageLifecycle, 3, 0, 0, 0, 0, 0, 0}},
		{LifecycleUnload, false, 3, []byte{MsgPageLifecycle, 3, 0, 0, 3, 0, 0, 0}},
	} {
		raw := EncodePageLifecycle(tc.phase, tc.vis, tc.epoch)
		if !bytes.Equal(raw, tc.want) {
			t.Fatalf("EncodePageLifecycle(%d, %t, %d) = %v, want %v", tc.phase, tc.vis, tc.epoch, raw, tc.want)
		}
		lc, err := DecodeControlBatch(raw)
		if err != nil || len(lc) != 1 || lc[0].Phase != tc.phase || lc[0].DocVisible != tc.vis || lc[0].RecoveryEpoch != tc.epoch {
			t.Fatalf("lifecycle phase %d = (%+v, %v)", tc.phase, lc, err)
		}
	}

	// Verify exact platform enum wire alignment (Leave=4, Cancel=5) and single-bit SyncPolicy.
	if platform.PointerLeave != 4 || platform.PointerCancel != 5 {
		t.Fatalf("unexpected platform PointerLeave/Cancel values: %d/%d", platform.PointerLeave, platform.PointerCancel)
	}
	if SyncPolicyKeyCapture != 0x01 || SyncPolicyValidMask != 0x01 || KeyHeaderSize != 24 || MaxTextPayloadBytes != 61440 {
		t.Fatalf("unexpected protocol constants: key=%x mask=%x keyHdr=%d maxText=%d",
			SyncPolicyKeyCapture, SyncPolicyValidMask, KeyHeaderSize, MaxTextPayloadBytes)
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

	validPreedit := EncodeTextPreedit(ControlMessage{TextSessionGen: 2, TextCaretU16: 1, TextData: "a"})
	badUTF8Preedit := EncodeTextPreedit(ControlMessage{TextSessionGen: 2, TextData: "a"})
	badUTF8Preedit[TextPreeditHeaderSize] = 0xff
	overLenPreedit := EncodeTextPreedit(ControlMessage{TextSessionGen: 2, TextData: "a"})
	overLenPreedit[2] = 0x01
	overLenPreedit[3] = 0xf0 // 61441 > MaxTextPayloadBytes (61440)

	validCommit := EncodeTextCommit(ControlMessage{TextSessionGen: 2, OriginKeySeq: 1, TextData: "你"})
	badUTF8Commit := EncodeTextCommit(ControlMessage{TextSessionGen: 2, TextData: "a"})
	badUTF8Commit[TextCommitHeaderSize] = 0xff
	overLenCommit := EncodeTextCommit(ControlMessage{TextSessionGen: 2, TextData: "a"})
	overLenCommit[2] = 0x01
	overLenCommit[3] = 0xf0 // 61441 > MaxTextPayloadBytes (61440)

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
		{name: "trunc_lifecycle", data: []byte{MsgPageLifecycle, 1, 0}, want: ErrTruncatedControlMsg},
		{name: "trunc_lifecycle_7b", data: []byte{MsgPageLifecycle, 1, 0, 0, 0, 0, 0}, want: ErrTruncatedControlMsg},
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
		{name: "bad_key_flags", data: mutateByte(validKey, 1, 0x40), want: ErrInvalidControlValue},
		{name: "bad_key_mods", data: mutateByte(validKey, 2, 0x10), want: ErrInvalidControlValue},
		{name: "bad_key_location", data: mutateByte(validKey, 3, 4), want: ErrInvalidControlValue},
		{name: "bad_key_codelen", data: badKeyLen, want: ErrInvalidControlValue},
		{name: "bad_key_seq_without_bridge", data: mutateByte(validKey, 6, 1), want: ErrInvalidControlValue},
		{name: "bad_key_gen_without_bridge", data: mutateByte(validKey, 16, 1), want: ErrInvalidControlValue},
		{name: "bad_key_bridge_not_down", data: EncodeKey(ControlMessage{KeyDown: false, KeyTextBridgeActive: true, KeySeq: 1, KeySessionGen: 1, KeyCode: "KeyA", Key: "a"}), want: ErrInvalidControlValue},
		{name: "bad_key_bridge_composing", data: EncodeKey(ControlMessage{KeyDown: true, KeyComposing: true, KeyTextBridgeActive: true, KeySeq: 1, KeySessionGen: 1, KeyCode: "KeyA", Key: "a"}), want: ErrInvalidControlValue},
		{name: "bad_key_bridge_zero_seq", data: EncodeKey(ControlMessage{KeyDown: true, KeyTextBridgeActive: true, KeySeq: 0, KeySessionGen: 1, KeyCode: "KeyA", Key: "a"}), want: ErrInvalidControlValue},
		{name: "bad_key_bridge_zero_gen", data: EncodeKey(ControlMessage{KeyDown: true, KeyTextBridgeActive: true, KeySeq: 1, KeySessionGen: 0, KeyCode: "KeyA", Key: "a"}), want: ErrInvalidControlValue},
		{name: "bad_key_bridge_unsafe_gen", data: EncodeKey(ControlMessage{KeyDown: true, KeyTextBridgeActive: true, KeySeq: 1, KeySessionGen: maxSafeJSInt + 1, KeyCode: "KeyA", Key: "a"}), want: ErrInvalidControlValue},
		{name: "bad_key_ts", data: EncodeKey(ControlMessage{TimestampMs: -1, KeyCode: "KeyA", Key: "a"}), want: ErrInvalidControlValue},
		{name: "bad_key_utf8", data: badUTF8Key, want: ErrInvalidControlValue},
		{name: "trunc_preedit_header", data: validPreedit[:TextPreeditHeaderSize-1], want: ErrTruncatedControlMsg},
		{name: "trunc_preedit_body", data: validPreedit[:len(validPreedit)-1], want: ErrTruncatedControlMsg},
		{name: "bad_preedit_reserved", data: mutateByte(validPreedit, 1, 1), want: ErrInvalidControlValue},
		{name: "bad_preedit_len_over_60k", data: overLenPreedit, want: ErrInvalidControlValue},
		{name: "bad_preedit_zero_gen", data: EncodeTextPreedit(ControlMessage{TextSessionGen: 0, TextData: "a"}), want: ErrInvalidControlValue},
		{name: "bad_preedit_unsafe_gen", data: EncodeTextPreedit(ControlMessage{TextSessionGen: maxSafeJSInt + 1, TextData: "a"}), want: ErrInvalidControlValue},
		{name: "bad_preedit_empty_nonzero_caret", data: EncodeTextPreedit(ControlMessage{TextSessionGen: 1, TextCaretU16: 1, TextData: ""}), want: ErrInvalidControlValue},
		{name: "bad_preedit_caret_oob_surrogate", data: EncodeTextPreedit(ControlMessage{TextSessionGen: 1, TextCaretU16: 3, TextData: "😀"}), want: ErrInvalidControlValue},
		{name: "bad_preedit_ts_neg", data: EncodeTextPreedit(ControlMessage{TextSessionGen: 1, TimestampMs: -1, TextData: "a"}), want: ErrInvalidControlValue},
		{name: "bad_preedit_utf8", data: badUTF8Preedit, want: ErrInvalidControlValue},
		{name: "trunc_commit_header", data: validCommit[:TextCommitHeaderSize-1], want: ErrTruncatedControlMsg},
		{name: "trunc_commit_body", data: validCommit[:len(validCommit)-1], want: ErrTruncatedControlMsg},
		{name: "bad_commit_reserved1", data: mutateByte(validCommit, 1, 2), want: ErrInvalidControlValue},
		{name: "bad_commit_reserved2", data: mutateByte(validCommit, 6, 1), want: ErrInvalidControlValue},
		{name: "bad_commit_empty", data: EncodeTextCommit(ControlMessage{TextSessionGen: 1, TextData: ""}), want: ErrInvalidControlValue},
		{name: "bad_commit_len_over_60k", data: overLenCommit, want: ErrInvalidControlValue},
		{name: "bad_commit_zero_gen", data: EncodeTextCommit(ControlMessage{TextSessionGen: 0, TextData: "a"}), want: ErrInvalidControlValue},
		{name: "bad_commit_unsafe_gen", data: EncodeTextCommit(ControlMessage{TextSessionGen: maxSafeJSInt + 1, TextData: "a"}), want: ErrInvalidControlValue},
		{name: "bad_commit_ts_oob", data: EncodeTextCommit(ControlMessage{TextSessionGen: 1, TimestampMs: MaxTimestampMs + 1, TextData: "a"}), want: ErrInvalidControlValue},
		{name: "bad_commit_utf8", data: badUTF8Commit, want: ErrInvalidControlValue},
		{name: "bad_focus_bool", data: []byte{MsgFocus, 2}, want: ErrInvalidControlValue},
		{name: "bad_visibility_bool", data: []byte{MsgVisibility, 9}, want: ErrInvalidControlValue},
		{name: "bad_appearance_dark", data: []byte{MsgAppearance, 2, 0}, want: ErrInvalidControlValue},
		{name: "bad_appearance_motion", data: []byte{MsgAppearance, 0, 3}, want: ErrInvalidControlValue},
		{name: "bad_lifecycle_phase_0", data: []byte{MsgPageLifecycle, 0, 0, 0, 0, 0, 0, 0}, want: ErrInvalidControlValue},
		{name: "bad_lifecycle_phase_4", data: []byte{MsgPageLifecycle, 4, 0, 0, 0, 0, 0, 0}, want: ErrInvalidControlValue},
		{name: "bad_lifecycle_bool", data: []byte{MsgPageLifecycle, 1, 2, 0, 0, 0, 0, 0}, want: ErrInvalidControlValue},
		{name: "bad_lifecycle_reserved", data: []byte{MsgPageLifecycle, 1, 0, 1, 0, 0, 0, 0}, want: ErrInvalidControlValue},
		{name: "bad_lifecycle_resume_zero_epoch", data: EncodePageLifecycle(LifecycleResume, true, 0), want: ErrInvalidControlValue},
		{
			name: "lifecycle_mixed_with_focus",
			data: bytes.Join([][]byte{EncodeFocus(true), EncodePageLifecycle(LifecycleUnload, false, 0)}, nil),
			want: ErrLifecycleMixedBatch,
		},
		{
			name: "lifecycle_leading_mixed_with_visibility",
			data: bytes.Join([][]byte{EncodePageLifecycle(LifecycleSuspend, false, 0), EncodeVisibility(false)}, nil),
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

func TestSystemPrefsAndLocaleProtocol(t *testing.T) {
	prefsIn := ControlMessage{
		Type:                MsgSystemPrefs,
		Dark:                true,
		ReducedMotion:       true,
		HighContrast:        true,
		ForcedColors:        true,
		ReducedTransparency: true,
		TextScale:           1.5,
	}
	prefsWire := EncodeSystemPrefs(prefsIn)
	if len(prefsWire) != SystemPrefsPayloadSize {
		t.Fatalf("len(prefsWire) = %d, want %d", len(prefsWire), SystemPrefsPayloadSize)
	}
	prefsOut, err := DecodeSystemPrefsPacket(prefsWire)
	if err != nil {
		t.Fatalf("DecodeSystemPrefsPacket failed: %v", err)
	}
	if prefsOut != prefsIn {
		t.Fatalf("prefs roundtrip mismatch:\ngot:  %+v\nwant: %+v", prefsOut, prefsIn)
	}

	// Reject out-of-range textScale, unknown flag bits, truncation, and trailing bytes.
	if EncodeSystemPrefs(ControlMessage{TextScale: 0.49}) != nil || EncodeSystemPrefs(ControlMessage{TextScale: 4.01}) != nil {
		t.Fatal("EncodeSystemPrefs accepted out-of-range textScale")
	}
	badFlags := append([]byte(nil), prefsWire...)
	badFlags[1] = 0x20
	if _, err := DecodeSystemPrefsPacket(badFlags); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("bad flags err = %v, want ErrInvalidControlValue", err)
	}
	if _, err := DecodeSystemPrefsPacket(prefsWire[:5]); !errors.Is(err, ErrTruncatedControlMsg) {
		t.Fatalf("truncated prefs err = %v, want ErrTruncatedControlMsg", err)
	}
	if _, err := DecodeSystemPrefsPacket(append(append([]byte(nil), prefsWire...), 0)); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("trailing byte prefs err = %v, want ErrInvalidControlValue", err)
	}
	if _, err := DecodeSystemPrefsPacket([]byte{MsgAppearance, 0, 0, 0, 0, 0}); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("wrong opcode prefs err = %v, want ErrInvalidControlValue", err)
	}

	// Locale roundtrip with en-IN grouping (3,2 repeatLast) and ISO-mapped weekday.
	locIn := webLocaleWire{
		HourCycle:          24,
		FirstWeekday:       2, // Monday
		GroupingKind:       platform.NumberGroupingPattern,
		GroupingCount:      2,
		GroupingRepeatLast: true,
		GroupingSizes:      [8]uint8{3, 2},
		RegionalFormat:     "en-IN",
		DecimalSep:         ".",
		GroupingSep:        ",",
		Languages:          []string{"en-IN", "hi-IN", "zh-Hans-CN"},
	}
	locWire := EncodeLocale(locIn)
	if len(locWire) == 0 || len(locWire) > MaxLocalePayloadBytes {
		t.Fatalf("unexpected locWire len=%d", len(locWire))
	}
	locOut, err := DecodeLocalePacket(locWire)
	if err != nil {
		t.Fatalf("DecodeLocalePacket failed: %v", err)
	}
	if locOut.Locale.HourCycle != 24 || locOut.Locale.FirstWeekday != 2 ||
		locOut.Locale.GroupingKind != platform.NumberGroupingPattern ||
		locOut.Locale.GroupingCount != 2 || !locOut.Locale.GroupingRepeatLast ||
		locOut.Locale.GroupingSizes != [8]uint8{3, 2} ||
		locOut.Locale.RegionalFormat != "en-IN" ||
		locOut.Locale.DecimalSep != "." || locOut.Locale.GroupingSep != "," ||
		len(locOut.Locale.Languages) != 3 || locOut.Locale.Languages[2] != "zh-Hans-CN" {
		t.Fatalf("locale roundtrip mismatch: %+v", locOut.Locale)
	}

	// DecodeControlBatch accepts MsgSystemPrefs + MsgLocale together while
	// DecodeLocalePacket strictly rejects trailing bytes.
	batch := bytes.Join([][]byte{prefsWire, locWire}, nil)
	msgs, err := DecodeControlBatch(batch)
	if err != nil || len(msgs) != 2 || msgs[0].Type != MsgSystemPrefs || msgs[1].Type != MsgLocale {
		t.Fatalf("batch decode prefs+locale failed: msgs=%+v err=%v", msgs, err)
	}
	if _, err := DecodeLocalePacket(batch); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("DecodeLocalePacket accepted trailing bytes: err=%v", err)
	}
	if _, err := DecodeLocalePacket(locWire[:LocaleHeaderSize-1]); !errors.Is(err, ErrTruncatedControlMsg) {
		t.Fatalf("DecodeLocalePacket truncated err=%v", err)
	}
	if _, err := DecodeLocalePacket(append(append([]byte(nil), locWire...), 0)); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("DecodeLocalePacket 1 trailing byte err=%v", err)
	}

	// Scalar hard caps: 129 B tag, 17 B sep, langCount 32 ok / 33 rejected, total > 4096 B trimmed/rejected.
	tag128 := strings.Repeat("a", 8)
	for len(tag128)+9 <= MaxLocaleTagBytes {
		tag128 += "-abcdefg1"
	}
	if len(tag128) > MaxLocaleTagBytes || !isValidBCP47Basic(tag128) {
		t.Fatalf("bad synthetic tag128 len=%d", len(tag128))
	}
	if isValidBCP47Basic("") || isValidBCP47Basic("-en") || isValidBCP47Basic("en-") ||
		isValidBCP47Basic("en--US") || isValidBCP47Basic("123-US") || isValidBCP47Basic("en_US") ||
		isValidBCP47Basic("abcdefghi") || isValidBCP47Basic(strings.Repeat("a", 129)) {
		t.Fatal("isValidBCP47Basic accepted invalid tag")
	}
	if isValidLocaleSep(strings.Repeat(".", MaxLocaleSepBytes+1)) || isValidLocaleSep("\x00") || isValidLocaleSep("\xff") {
		t.Fatal("isValidLocaleSep accepted invalid separator")
	}
	if EncodeLocale(webLocaleWire{DecimalSep: strings.Repeat(".", 17)}) != nil {
		t.Fatal("EncodeLocale accepted 17B decimalSep")
	}
	if EncodeLocale(webLocaleWire{RegionalFormat: strings.Repeat("a", 129)}) != nil {
		t.Fatal("EncodeLocale accepted 129B regionalFormat")
	}
	if EncodeLocale(webLocaleWire{Languages: []string{"bad_tag"}}) != nil {
		t.Fatal("EncodeLocale accepted invalid language tag")
	}

	// langCount 32 accepted; 33 trimmed on encode and rejected on decode.
	langs33 := make([]string, 33)
	for i := range langs33 {
		langs33[i] = "en-US"
	}
	trimmed32 := EncodeLocale(webLocaleWire{Languages: langs33})
	dec32, err := DecodeLocalePacket(trimmed32)
	if err != nil || len(dec32.Locale.Languages) != 32 {
		t.Fatalf("33 langs encode/decode = len=%d err=%v, want 32 nil", len(dec32.Locale.Languages), err)
	}
	badCount := append([]byte(nil), locWire...)
	badCount[14] = 33
	badCount[15] = 0
	if _, err := DecodeLocalePacket(badCount); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("langCount=33 err=%v, want ErrInvalidControlValue", err)
	}

	// Payload > 4096 bytes rejected by DecodeLocalePacket; EncodeLocale trims trailing tags.
	longTag := "en-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcd"
	many := make([]string, 32)
	for i := range many {
		many[i] = longTag
	}
	big := EncodeLocale(webLocaleWire{Languages: many})
	if len(big) == 0 || len(big) > MaxLocalePayloadBytes {
		t.Fatalf("EncodeLocale did not trim to 4096B: len=%d", len(big))
	}
	if _, err := DecodeLocalePacket(big); err != nil {
		t.Fatalf("DecodeLocalePacket rejected trimmed locale: %v", err)
	}
	over4096 := make([]byte, MaxLocalePayloadBytes+1)
	over4096[0] = MsgLocale
	if _, err := DecodeLocalePacket(over4096); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("4097B locale err=%v, want ErrInvalidControlValue", err)
	}

	// Invalid grouping wire combinations.
	for _, g := range []webLocaleWire{
		{HourCycle: 10},
		{FirstWeekday: 8},
		{GroupingKind: 9},
		{GroupingKind: platform.NumberGroupingUnset, GroupingCount: 1},
		{GroupingKind: platform.NumberGroupingDisabled, GroupingRepeatLast: true},
		{GroupingKind: platform.NumberGroupingDisabled, GroupingSizes: [8]uint8{3}},
		{GroupingKind: platform.NumberGroupingPattern, GroupingCount: 0},
		{GroupingKind: platform.NumberGroupingPattern, GroupingCount: 9},
		{GroupingKind: platform.NumberGroupingPattern, GroupingCount: 1, GroupingSizes: [8]uint8{0}},
		{GroupingKind: platform.NumberGroupingPattern, GroupingCount: 1, GroupingSizes: [8]uint8{10}},
		{GroupingKind: platform.NumberGroupingPattern, GroupingCount: 1, GroupingSizes: [8]uint8{3, 2}},
	} {
		if EncodeLocale(g) != nil {
			t.Fatalf("EncodeLocale accepted invalid wire %+v", g)
		}
	}

	// Reject malformed lengths/UTF-8 inside locale payload.
	badTagLen := make([]byte, LocaleHeaderSize+2)
	badTagLen[0] = MsgLocale
	badTagLen[LocaleHeaderSize] = 129
	if _, err := DecodeLocalePacket(badTagLen); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("129B header len err=%v, want ErrInvalidControlValue", err)
	}
	truncStr := make([]byte, LocaleHeaderSize+3)
	truncStr[0] = MsgLocale
	truncStr[LocaleHeaderSize] = 5
	if _, err := DecodeLocalePacket(truncStr); !errors.Is(err, ErrTruncatedControlMsg) {
		t.Fatalf("truncated string err=%v, want ErrTruncatedControlMsg", err)
	}
	badUTF8 := make([]byte, LocaleHeaderSize+4)
	badUTF8[0] = MsgLocale
	badUTF8[LocaleHeaderSize] = 2
	badUTF8[LocaleHeaderSize+2] = 0xff
	badUTF8[LocaleHeaderSize+3] = 0xfe
	if _, err := DecodeLocalePacket(badUTF8); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("bad UTF-8 regional err=%v, want ErrInvalidControlValue", err)
	}
	badReg := EncodeLocale(webLocaleWire{})
	badReg = append(badReg[:LocaleHeaderSize], 1, 0, '!')
	badReg = append(badReg, 0, 0, 0, 0)
	if _, err := DecodeLocalePacket(badReg); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("invalid regional BCP47 err=%v, want ErrInvalidControlValue", err)
	}
	badDec := []byte{
		MsgLocale, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		0, 0,
		1, 0, 0x07,
		0, 0,
	}
	if _, err := DecodeLocalePacket(badDec); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("control decimalSep err=%v, want ErrInvalidControlValue", err)
	}
	badGrp := []byte{
		MsgLocale, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		0, 0,
		0, 0,
		1, 0, 0x07,
	}
	if _, err := DecodeLocalePacket(badGrp); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("control groupingSep err=%v, want ErrInvalidControlValue", err)
	}
	badLang := []byte{
		MsgLocale, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0,
		0, 0,
		0, 0,
		0, 0,
		2, 0, 'a', '_',
	}
	if _, err := DecodeLocalePacket(badLang); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("invalid lang entry err=%v, want ErrInvalidControlValue", err)
	}
	badRepeat := append([]byte(nil), locWire...)
	badRepeat[5] = 2
	if _, err := DecodeLocalePacket(badRepeat); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("bad repeatLast byte err=%v, want ErrInvalidControlValue", err)
	}

	// Valid large control batch combining MsgLocale + 5000B MsgTextCommit (P1-1 symmetry with worker.mjs).
	bigCommit := EncodeTextCommit(ControlMessage{TextSessionGen: 1, TextData: strings.Repeat("a", 5000)})
	comboBatch := append(append([]byte(nil), locWire...), bigCommit...)
	if len(comboBatch) <= MaxLocalePayloadBytes {
		t.Fatalf("comboBatch too small: %d", len(comboBatch))
	}
	comboMsgs, err := DecodeControlBatch(comboBatch)
	if err != nil || len(comboMsgs) != 2 || comboMsgs[0].Type != MsgLocale || comboMsgs[1].Type != MsgTextCommit || len(comboMsgs[1].TextData) != 5000 {
		t.Fatalf("DecodeControlBatch([MsgLocale][5000B Commit]) failed: len=%d err=%v", len(comboMsgs), err)
	}

	// Shared Go<->JS golden byte vectors (mirrored in scripts/web/test_js_runtime.mjs).
	goldenPrefs := []byte{11, 13, 0, 0, 192, 63}
	gotPrefs := EncodeSystemPrefs(ControlMessage{
		Dark:         true,
		HighContrast: true,
		ForcedColors: true,
		TextScale:    1.5,
	})
	if !bytes.Equal(gotPrefs, goldenPrefs) {
		t.Fatalf("golden MsgSystemPrefs mismatch: got %v want %v", gotPrefs, goldenPrefs)
	}
	goldenLocale := []byte{
		12, 24, 1, 2, 2, 1, 3, 2, 0, 0, 0, 0, 0, 0, 2, 0,
		5, 0, 'e', 'n', '-', 'I', 'N',
		1, 0, '.',
		1, 0, ',',
		5, 0, 'e', 'n', '-', 'I', 'N',
		5, 0, 'h', 'i', '-', 'I', 'N',
	}
	gotLocale := EncodeLocale(webLocaleWire{
		HourCycle:          24,
		FirstWeekday:       1,
		GroupingKind:       platform.NumberGroupingPattern,
		GroupingCount:      2,
		GroupingRepeatLast: true,
		GroupingSizes:      [8]uint8{3, 2},
		RegionalFormat:     "en-IN",
		DecimalSep:         ".",
		GroupingSep:        ",",
		Languages:          []string{"en-IN", "hi-IN"},
	})
	if !bytes.Equal(gotLocale, goldenLocale) {
		t.Fatalf("golden MsgLocale mismatch:\ngot:  %v\nwant: %v", gotLocale, goldenLocale)
	}

	// Exact 4096B / 4097B mixed batch boundaries via DecodeControlBatch (bypasses
	// DecodeLocalePacket top-level length check to exercise checkLocalePos).
	makeBCP47Len := func(n int) string {
		var b strings.Builder
		b.Grow(n)
		for b.Len() < n {
			rem := n - b.Len()
			if b.Len() == 0 {
				b.WriteString(strings.Repeat("a", min(rem, 8)))
				continue
			}
			chunk := min(rem-1, 8)
			if rem-1-chunk == 1 {
				chunk-- // leave 2 bytes ("-a") so no trailing '-' is ever emitted
			}
			b.WriteByte('-')
			b.WriteString(strings.Repeat("a", chunk))
		}
		return b.String()
	}
	tag126 := makeBCP47Len(126)
	langs31 := make([]string, MaxLocaleLanguages-1)
	for i := range langs31 {
		langs31[i] = tag126
	}
	langs32 := append(append([]string(nil), langs31...), makeBCP47Len(104))
	loc4096 := EncodeLocale(webLocaleWire{Languages: langs32})
	loc4097 := EncodeLocale(webLocaleWire{Languages: langs31})
	loc4097[14] = MaxLocaleLanguages
	loc4097[15] = 0
	loc4097 = appendLenPrefixed(loc4097, makeBCP47Len(105))
	if len(loc4096) != MaxLocalePayloadBytes || len(loc4097) != MaxLocalePayloadBytes+1 {
		t.Fatalf("boundary locale lengths = %d/%d, want %d/%d",
			len(loc4096), len(loc4097), MaxLocalePayloadBytes, MaxLocalePayloadBytes+1)
	}
	tailKey := EncodeKey(ControlMessage{KeyDown: true, KeyCode: "KeyA", Key: "a"})
	okBatch := append(append([]byte(nil), loc4096...), tailKey...)
	msgs4096, err := DecodeControlBatch(okBatch)
	if err != nil || len(msgs4096) != 2 || msgs4096[0].Type != MsgLocale || msgs4096[1].Type != MsgKey {
		t.Fatalf("DecodeControlBatch(4096B MsgLocale + MsgKey) = (len=%d, %v), want 2 msgs nil err", len(msgs4096), err)
	}
	overBatch := append(append([]byte(nil), loc4097...), tailKey...)
	if msgs4097, err := DecodeControlBatch(overBatch); msgs4097 != nil || !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("DecodeControlBatch(4097B MsgLocale + MsgKey) = (%v, %v), want (nil, ErrInvalidControlValue)", msgs4097, err)
	}
}

func TestAXProtocolGoldenVectors(t *testing.T) {
	act := EncodeAXActivate(true)
	if len(act) != AXActivatePayloadSize || act[0] != MsgAXActivate || act[1] != 1 {
		t.Fatalf("EncodeAXActivate(true) = %v", act)
	}
	msgs, err := DecodeControlBatch(act)
	if err != nil || len(msgs) != 1 || msgs[0].Type != MsgAXActivate || !msgs[0].AXActive {
		t.Fatalf("decode MsgAXActivate = (%+v, %v)", msgs, err)
	}
	if _, err := DecodeControlBatch([]byte{MsgAXActivate, 2}); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("invalid AXActivate bool err = %v", err)
	}
	if _, err := DecodeControlBatch([]byte{MsgAXActivate}); !errors.Is(err, ErrTruncatedControlMsg) {
		t.Fatalf("truncated AXActivate err = %v", err)
	}

	action := EncodeAXAction(AXActionFocus, 42, 7)
	if len(action) != AXActionPayloadSize {
		t.Fatalf("EncodeAXAction len = %d, want %d", len(action), AXActionPayloadSize)
	}
	msgs, err = DecodeControlBatch(action)
	if err != nil || len(msgs) != 1 || msgs[0].Type != MsgAXAction ||
		msgs[0].AXActionCode != AXActionFocus || msgs[0].AXNodeID != 42 || msgs[0].AXActionEpoch != 7 {
		t.Fatalf("decode MsgAXAction = (%+v, %v)", msgs, err)
	}
	badCases := [][]byte{
		{MsgAXAction},
		EncodeAXAction(0, 1, 1),
		EncodeAXAction(7, 1, 1),
		EncodeAXAction(AXActionClick, 0, 1),
		EncodeAXAction(AXActionClick, 1, 0),
	}
	badRes := EncodeAXAction(AXActionClick, 1, 1)
	badRes[2] = 1
	badRes2 := EncodeAXAction(AXActionClick, 1, 1)
	badRes2[15] = 1
	badCases = append(badCases, badRes, badRes2)
	for i, raw := range badCases {
		if _, err := DecodeControlBatch(raw); err == nil {
			t.Fatalf("bad AXAction case %d unexpectedly decoded", i)
		}
	}

	sv := EncodeAXSetValue(99, 3, "你好")
	msgs, err = DecodeControlBatch(sv)
	if err != nil || len(msgs) != 1 || msgs[0].Type != MsgAXSetValue ||
		msgs[0].AXNodeID != 99 || msgs[0].AXActionEpoch != 3 || msgs[0].AXValue != "你好" {
		t.Fatalf("decode MsgAXSetValue = (%+v, %v)", msgs, err)
	}
	if got := EncodeAXSetValue(1, 1, strings.Repeat("a", MaxAXValueBytes+1)); got != nil {
		t.Fatalf("oversized EncodeAXSetValue must return nil")
	}
	badSV := EncodeAXSetValue(1, 1, "ok")
	badSV[1] = 1
	badSV2 := EncodeAXSetValue(1, 1, "ok")
	badSV2[AXSetValueHeaderSize] = 0xff
	badSV3 := EncodeAXSetValue(1, 1, "ok")
	badSV3 = badSV3[:len(badSV3)-1]
	badSV4 := EncodeAXSetValue(0, 1, "ok")
	badSV5 := EncodeAXSetValue(1, 0, "ok")
	badSV6 := EncodeAXSetValue(1, 1, "ok")
	badSV6[12] = 1
	for i, raw := range [][]byte{{MsgAXSetValue}, badSV, badSV2, badSV3, badSV4, badSV5, badSV6} {
		if _, err := DecodeControlBatch(raw); err == nil {
			t.Fatalf("bad AXSetValue case %d unexpectedly decoded", i)
		}
	}
}

func TestDisplayProtocol(t *testing.T) {
	// Shared Go<->JS golden byte vector (mirrored in scripts/web/test_js_runtime.mjs):
	// opcode=16, flags=1 (HDR), gamut=1 (DisplayP3), reserved=0, w=1440.0, h=900.0.
	golden := EncodeDisplay(true, platform.ColorGamutDisplayP3, 1440, 900)
	wantGolden := []byte{16, 1, 1, 0, 0, 0, 180, 68, 0, 0, 97, 68}
	if !bytes.Equal(golden, wantGolden) {
		t.Fatalf("EncodeDisplay golden = %v, want %v", golden, wantGolden)
	}

	// Roundtrip across valid gamuts, zero dimensions, and -0.0 normalization.
	negZero := float32(math.Copysign(0, -1))
	zeroWire := EncodeDisplay(false, platform.ColorGamutSRGB, negZero, negZero)
	posZeroWire := EncodeDisplay(false, platform.ColorGamutSRGB, 0, 0)
	if !bytes.Equal(zeroWire, posZeroWire) {
		t.Fatalf("EncodeDisplay(-0.0) = %v, want +0.0 bytes %v", zeroWire, posZeroWire)
	}

	for _, tc := range []struct {
		hdr   bool
		gamut platform.ColorGamut
		w, h  float32
	}{
		{false, platform.ColorGamutSRGB, 0, 0},
		{true, platform.ColorGamutDisplayP3, 1440, 900},
		{true, platform.ColorGamutRec2020, 3840, 2160},
		{false, platform.ColorGamutRec2020, MaxLogicalSize, MaxLogicalSize},
	} {
		pkt := EncodeDisplay(tc.hdr, tc.gamut, tc.w, tc.h)
		if len(pkt) != DisplayPayloadSize {
			t.Fatalf("len(EncodeDisplay) = %d, want %d", len(pkt), DisplayPayloadSize)
		}
		got, err := DecodeDisplayPacket(pkt)
		if err != nil {
			t.Fatalf("DecodeDisplayPacket(%+v) failed: %v", tc, err)
		}
		want := ControlMessage{
			Type:              MsgDisplay,
			DisplayHDR:        tc.hdr,
			DisplayColorGamut: tc.gamut,
			DisplayScreenW:    tc.w,
			DisplayScreenH:    tc.h,
		}
		if got != want {
			t.Fatalf("DecodeDisplayPacket mismatch:\ngot:  %+v\nwant: %+v", got, want)
		}
		batch, err := DecodeControlBatch(pkt)
		if err != nil || len(batch) != 1 || batch[0] != want {
			t.Fatalf("DecodeControlBatch(display) = (%+v, %v), want [%+v]", batch, err, want)
		}
	}

	// Mixed batch with MsgResize decodes cleanly; mixing with MsgPageLifecycle fails.
	multi := append(EncodeResize(800, 600, 2, 1600, 1200), golden...)
	msgs, err := DecodeControlBatch(multi)
	if err != nil || len(msgs) != 2 || msgs[0].Type != MsgResize || msgs[1].Type != MsgDisplay {
		t.Fatalf("DecodeControlBatch(resize+display) = (%+v, %v)", msgs, err)
	}
	mixedLife := append(EncodePageLifecycle(LifecycleResume, true, 1), golden...)
	if _, err := DecodeControlBatch(mixedLife); !errors.Is(err, ErrLifecycleMixedBatch) {
		t.Fatalf("mixed lifecycle+display err = %v, want ErrLifecycleMixedBatch", err)
	}

	// EncodeDisplay rejects invalid gamut and out-of-range/non-finite dimensions.
	nan := float32(math.NaN())
	posInf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))
	for i, bad := range [][]byte{
		EncodeDisplay(false, platform.ColorGamut(3), 100, 100),
		EncodeDisplay(false, platform.ColorGamutSRGB, -1, 100),
		EncodeDisplay(false, platform.ColorGamutSRGB, 100, -1),
		EncodeDisplay(false, platform.ColorGamutSRGB, nan, 100),
		EncodeDisplay(false, platform.ColorGamutSRGB, 100, posInf),
		EncodeDisplay(false, platform.ColorGamutSRGB, negInf, 100),
		EncodeDisplay(false, platform.ColorGamutSRGB, MaxLogicalSize+1, 100),
		EncodeDisplay(false, platform.ColorGamutSRGB, 100, MaxLogicalSize+1),
	} {
		if bad != nil {
			t.Fatalf("EncodeDisplay bad case %d returned non-nil: %v", i, bad)
		}
	}

	// DecodeDisplayPacket / decodeDisplay domain rejection cases.
	if _, err := DecodeDisplayPacket(golden[:DisplayPayloadSize-1]); !errors.Is(err, ErrTruncatedControlMsg) {
		t.Fatalf("truncated packet err = %v, want ErrTruncatedControlMsg", err)
	}
	if _, err := DecodeControlBatch(golden[:DisplayPayloadSize-1]); !errors.Is(err, ErrTruncatedControlMsg) {
		t.Fatalf("truncated batch err = %v, want ErrTruncatedControlMsg", err)
	}
	if _, err := DecodeDisplayPacket(append(append([]byte(nil), golden...), 0)); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("trailing byte err = %v, want ErrInvalidControlValue", err)
	}
	wrongOp := append([]byte(nil), golden...)
	wrongOp[0] = MsgSystemPrefs
	if _, err := DecodeDisplayPacket(wrongOp); !errors.Is(err, ErrInvalidControlValue) {
		t.Fatalf("wrong opcode err = %v, want ErrInvalidControlValue", err)
	}

	mutate := func(fn func(b []byte)) []byte {
		cp := append([]byte(nil), golden...)
		fn(cp)
		return cp
	}
	putF32 := func(b []byte, off int, v float32) {
		bits := math.Float32bits(v)
		b[off] = byte(bits)
		b[off+1] = byte(bits >> 8)
		b[off+2] = byte(bits >> 16)
		b[off+3] = byte(bits >> 24)
	}
	badPackets := [][]byte{
		mutate(func(b []byte) { b[1] = 0x02 }),
		mutate(func(b []byte) { b[1] = 0xff }),
		mutate(func(b []byte) { b[2] = 3 }),
		mutate(func(b []byte) { b[2] = 255 }),
		mutate(func(b []byte) { b[3] = 1 }),
		mutate(func(b []byte) { putF32(b, 4, nan) }),
		mutate(func(b []byte) { putF32(b, 4, posInf) }),
		mutate(func(b []byte) { putF32(b, 4, -0.5) }),
		mutate(func(b []byte) { putF32(b, 4, MaxLogicalSize+1) }),
		mutate(func(b []byte) { putF32(b, 8, nan) }),
		mutate(func(b []byte) { putF32(b, 8, negInf) }),
		mutate(func(b []byte) { putF32(b, 8, -1) }),
		mutate(func(b []byte) { putF32(b, 8, MaxLogicalSize+1) }),
	}
	for i, pkt := range badPackets {
		if _, err := DecodeDisplayPacket(pkt); !errors.Is(err, ErrInvalidControlValue) {
			t.Fatalf("bad display packet %d err = %v, want ErrInvalidControlValue", i, err)
		}
		if _, err := DecodeControlBatch(pkt); !errors.Is(err, ErrInvalidControlValue) {
			t.Fatalf("bad display batch %d err = %v, want ErrInvalidControlValue", i, err)
		}
	}
}

package web

import (
	"encoding/binary"
	"errors"
	"math"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	// DefaultCanvasID is the single OffscreenCanvas identifier registered by
	// the Worker host in stage 1B-1.
	DefaultCanvasID uint64 = 1

	// MaxControlBatchBytes is the maximum allowed inbound binary control batch size.
	MaxControlBatchBytes = 64 * 1024

	// MaxLogicalSize is the upper bound for logical width and height in pixels.
	MaxLogicalSize float32 = 16384
	// MaxScale is the upper bound for device pixel ratio.
	MaxScale float32 = 16
	// MaxPhysicalSize is the upper bound for physical buffer width and height.
	MaxPhysicalSize = 16384
)

// Control message opcodes. Values 2..4 are reserved for stage 1B-2 input events
// and rejected in stage 1B-1.
const (
	MsgResize        uint8 = 1
	MsgFocus         uint8 = 5
	MsgVisibility    uint8 = 6
	MsgAppearance    uint8 = 7
	MsgPageLifecycle uint8 = 8
)

// Fixed wire sizes (including the leading opcode byte) for each control message.
const (
	ResizePayloadSize     = 21
	FocusPayloadSize      = 2
	VisibilityPayloadSize = 2
	AppearancePayloadSize = 3
	LifecyclePayloadSize  = 3
)

// LifecyclePhase identifies browser page lifecycle transitions carried by MsgPageLifecycle.
type LifecyclePhase uint8

const (
	LifecycleSuspend LifecyclePhase = 1
	LifecycleResume  LifecyclePhase = 2
	LifecycleUnload  LifecyclePhase = 3
)

var (
	// ErrEmptyControlBatch indicates a zero-byte control packet.
	ErrEmptyControlBatch = errors.New("platform/web: empty control batch")
	// ErrControlBatchTooLarge indicates a packet larger than MaxControlBatchBytes.
	ErrControlBatchTooLarge = errors.New("platform/web: control batch exceeds 64 KiB")
	// ErrTruncatedControlMsg indicates insufficient bytes for a message payload.
	ErrTruncatedControlMsg = errors.New("platform/web: truncated control message")
	// ErrUnknownControlMsg indicates an unknown or reserved opcode (including 2..4).
	ErrUnknownControlMsg = errors.New("platform/web: unknown control message opcode")
	// ErrInvalidControlValue indicates a field value outside the protocol domain.
	ErrInvalidControlValue = errors.New("platform/web: invalid control message value")
	// ErrLifecycleMixedBatch indicates MsgPageLifecycle was batched with another message.
	ErrLifecycleMixedBatch = errors.New("platform/web: page lifecycle message cannot be mixed in a batch")
)

// ControlMessage is one decoded inbound browser control event.
type ControlMessage struct {
	Type          uint8
	Width         float32
	Height        float32
	Scale         float32
	PhysWidth     int
	PhysHeight    int
	Focused       bool
	DocVisible    bool
	Dark          bool
	ReducedMotion bool
	Phase         LifecyclePhase
}

func validBoolByte(b uint8) (bool, bool) {
	switch b {
	case 0:
		return false, true
	case 1:
		return true, true
	default:
		return false, false
	}
}

func boolByte(v bool) uint8 {
	if v {
		return 1
	}
	return 0
}

func validFinitePositiveAtMost(v, maxVal float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0) && v > 0 && v <= maxVal
}

func validResizeValues(w, h, scale float32, physW, physH uint32) bool {
	return validFinitePositiveAtMost(w, MaxLogicalSize) &&
		validFinitePositiveAtMost(h, MaxLogicalSize) &&
		validFinitePositiveAtMost(scale, MaxScale) &&
		physW >= 1 && physW <= MaxPhysicalSize &&
		physH >= 1 && physH <= MaxPhysicalSize
}

func decodeResize(data []byte) (ControlMessage, error) {
	if len(data) < ResizePayloadSize {
		return ControlMessage{}, ErrTruncatedControlMsg
	}
	w := math.Float32frombits(binary.LittleEndian.Uint32(data[1:5]))
	h := math.Float32frombits(binary.LittleEndian.Uint32(data[5:9]))
	scale := math.Float32frombits(binary.LittleEndian.Uint32(data[9:13]))
	physW := binary.LittleEndian.Uint32(data[13:17])
	physH := binary.LittleEndian.Uint32(data[17:21])
	if !validResizeValues(w, h, scale, physW, physH) {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return ControlMessage{
		Type:       MsgResize,
		Width:      w,
		Height:     h,
		Scale:      scale,
		PhysWidth:  int(physW),
		PhysHeight: int(physH),
	}, nil
}

func decodeFocus(data []byte) (ControlMessage, error) {
	if len(data) < FocusPayloadSize {
		return ControlMessage{}, ErrTruncatedControlMsg
	}
	focused, ok := validBoolByte(data[1])
	if !ok {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return ControlMessage{Type: MsgFocus, Focused: focused}, nil
}

func decodeVisibility(data []byte) (ControlMessage, error) {
	if len(data) < VisibilityPayloadSize {
		return ControlMessage{}, ErrTruncatedControlMsg
	}
	visible, ok := validBoolByte(data[1])
	if !ok {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return ControlMessage{Type: MsgVisibility, DocVisible: visible}, nil
}

func decodeAppearance(data []byte) (ControlMessage, error) {
	if len(data) < AppearancePayloadSize {
		return ControlMessage{}, ErrTruncatedControlMsg
	}
	dark, okDark := validBoolByte(data[1])
	reduced, okReduced := validBoolByte(data[2])
	if !okDark || !okReduced {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return ControlMessage{Type: MsgAppearance, Dark: dark, ReducedMotion: reduced}, nil
}

func decodeLifecycle(data []byte) (ControlMessage, error) {
	if len(data) < LifecyclePayloadSize {
		return ControlMessage{}, ErrTruncatedControlMsg
	}
	phase := LifecyclePhase(data[1])
	if phase < LifecycleSuspend || phase > LifecycleUnload {
		return ControlMessage{}, ErrInvalidControlValue
	}
	docVisible, ok := validBoolByte(data[2])
	if !ok {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return ControlMessage{Type: MsgPageLifecycle, Phase: phase, DocVisible: docVisible}, nil
}

// DecodeControlBatch validates and decodes an entire binary control packet.
// Empty packets, packets over MaxControlBatchBytes, unknown/reserved opcodes,
// out-of-range field values, and batches mixing MsgPageLifecycle with any other
// message fail atomically with nil slice and a sentinel error.
func DecodeControlBatch(data []byte) ([]ControlMessage, error) {
	if len(data) == 0 {
		return nil, ErrEmptyControlBatch
	}
	if len(data) > MaxControlBatchBytes {
		return nil, ErrControlBatchTooLarge
	}

	var msgs []ControlMessage
	hasLifecycle := false
	for pos := 0; pos < len(data); {
		op := data[pos]
		msg, size, err := decodeOneControl(op, data[pos:])
		if err != nil {
			return nil, err
		}
		if op == MsgPageLifecycle {
			hasLifecycle = true
		}
		msgs = append(msgs, msg)
		pos += size
	}
	if hasLifecycle && len(msgs) > 1 {
		return nil, ErrLifecycleMixedBatch
	}
	return msgs, nil
}

func decodeOneControl(op uint8, rest []byte) (ControlMessage, int, error) {
	switch op {
	case MsgResize:
		msg, err := decodeResize(rest)
		return msg, ResizePayloadSize, err
	case MsgFocus:
		msg, err := decodeFocus(rest)
		return msg, FocusPayloadSize, err
	case MsgVisibility:
		msg, err := decodeVisibility(rest)
		return msg, VisibilityPayloadSize, err
	case MsgAppearance:
		msg, err := decodeAppearance(rest)
		return msg, AppearancePayloadSize, err
	case MsgPageLifecycle:
		msg, err := decodeLifecycle(rest)
		return msg, LifecyclePayloadSize, err
	default:
		return ControlMessage{}, 0, ErrUnknownControlMsg
	}
}

// EncodeResize encodes a MsgResize wire packet.
func EncodeResize(width, height, scale float32, physWidth, physHeight uint32) []byte {
	buf := make([]byte, ResizePayloadSize)
	buf[0] = MsgResize
	binary.LittleEndian.PutUint32(buf[1:5], math.Float32bits(width))
	binary.LittleEndian.PutUint32(buf[5:9], math.Float32bits(height))
	binary.LittleEndian.PutUint32(buf[9:13], math.Float32bits(scale))
	binary.LittleEndian.PutUint32(buf[13:17], physWidth)
	binary.LittleEndian.PutUint32(buf[17:21], physHeight)
	return buf
}

// EncodeFocus encodes a MsgFocus wire packet.
func EncodeFocus(focused bool) []byte {
	return []byte{MsgFocus, boolByte(focused)}
}

// EncodeVisibility encodes a MsgVisibility wire packet.
func EncodeVisibility(docVisible bool) []byte {
	return []byte{MsgVisibility, boolByte(docVisible)}
}

// EncodeAppearance encodes a MsgAppearance wire packet.
func EncodeAppearance(dark, reducedMotion bool) []byte {
	return []byte{MsgAppearance, boolByte(dark), boolByte(reducedMotion)}
}

// EncodePageLifecycle encodes a MsgPageLifecycle wire packet.
func EncodePageLifecycle(phase LifecyclePhase, docVisible bool) []byte {
	return []byte{MsgPageLifecycle, uint8(phase), boolByte(docVisible)}
}

// CursorCSS maps a platform cursor shape to its standard CSS cursor value.
func CursorCSS(c platform.Cursor) string {
	switch c {
	case platform.CursorDefault:
		return "default"
	case platform.CursorPointer:
		return "pointer"
	case platform.CursorText:
		return "text"
	case platform.CursorResizeEW:
		return "ew-resize"
	case platform.CursorResizeNS:
		return "ns-resize"
	case platform.CursorGrab:
		return "grab"
	case platform.CursorGrabbing:
		return "grabbing"
	default:
		return "default"
	}
}

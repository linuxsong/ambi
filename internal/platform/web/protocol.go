package web

import (
	"encoding/binary"
	"errors"
	"math"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	// DefaultCanvasID is the single OffscreenCanvas identifier registered by
	// the Worker host.
	DefaultCanvasID uint64 = 1

	// MaxControlBatchBytes is the maximum allowed inbound binary control batch size.
	MaxControlBatchBytes = 64 * 1024

	// MaxLogicalSize is the upper bound for logical width and height in pixels.
	MaxLogicalSize float32 = 16384
	// MaxScale is the upper bound for device pixel ratio.
	MaxScale float32 = 16
	// MaxPhysicalSize is the upper bound for physical buffer width and height.
	MaxPhysicalSize = 16384

	// MaxInputCoord bounds pointer and scroll coordinates in logical pixels.
	MaxInputCoord float32 = 1e6
	// MaxInputDelta bounds scroll deltas in logical pixels.
	MaxInputDelta float32 = 1e6
	// MaxContactSize bounds touch and pen contact dimensions in logical pixels.
	MaxContactSize float32 = 16384
	// MaxTiltDeg bounds pen tilt angles in degrees.
	MaxTiltDeg float32 = 90
	// MaxTwistDeg is the exclusive upper bound for pen twist in degrees.
	MaxTwistDeg float32 = 360
	// MaxTimestampMs bounds epoch millisecond event timestamps.
	MaxTimestampMs float64 = 1e15
	// MaxKeyBytes bounds UTF-8 byte length for MsgKey code and key fields.
	MaxKeyBytes = 64
	// MaxTextPayloadBytes is the hard single-packet UTF-8 payload cap (60 KiB,
	// fitting inside MaxControlBatchBytes) for MsgTextPreedit and MsgTextCommit
	// per D2924. Longer non-human input is truncated at a valid UTF-8 boundary.
	MaxTextPayloadBytes = 61440
	// MaxLocalePayloadBytes bounds a single MsgLocale wire packet.
	MaxLocalePayloadBytes = 4096
	// MaxLocaleLanguages bounds the preferred language list in MsgLocale.
	MaxLocaleLanguages = 32
	// MaxLocaleTagBytes bounds a single BCP 47 language or regional tag in MsgLocale.
	MaxLocaleTagBytes = 128
	// MaxLocaleSepBytes bounds decimal and grouping separator strings in MsgLocale.
	MaxLocaleSepBytes = 16
	// MinTextScale and MaxTextScale bound MsgSystemPrefs textScale.
	MinTextScale float32 = 0.5
	MaxTextScale float32 = 4.0
	// MaxAXValueBytes bounds UTF-8 payloads for MsgAXSetValue and Announce.
	MaxAXValueBytes = MaxTextPayloadBytes
	// MaxAXNodes caps surviving entries in webAXState.
	MaxAXNodes = 16384
	// MaxAXDepth caps semantic tree traversal depth.
	MaxAXDepth = 256
	// MaxAXPinnedNodes caps root-to-critical-target pinned ancestor chains.
	MaxAXPinnedNodes = 768
	// maxSafeJSInt is the largest integer represented exactly by JS Number.
	maxSafeJSInt uint64 = (1 << 53) - 1
	// MinPinchMagnify is the exclusive lower bound for pinch magnify steps.
	MinPinchMagnify float32 = -1
	// MaxPinchMagnify is the inclusive upper bound for pinch magnify steps.
	MaxPinchMagnify float32 = 10
	// MaxKeyLocation is the highest standard DOM KeyboardEvent.location value.
	MaxKeyLocation uint8 = 3
)

// Control and input message opcodes.
const (
	MsgResize        uint8 = 1
	MsgPointer       uint8 = 2
	MsgScroll        uint8 = 3
	MsgKey           uint8 = 4
	MsgFocus         uint8 = 5
	MsgVisibility    uint8 = 6
	MsgAppearance    uint8 = 7
	MsgPageLifecycle uint8 = 8
	MsgTextPreedit   uint8 = 9
	MsgTextCommit    uint8 = 10
	MsgSystemPrefs   uint8 = 11
	MsgLocale        uint8 = 12
	MsgAXActivate    uint8 = 13
	MsgAXAction      uint8 = 14
	MsgAXSetValue    uint8 = 15
	MsgDisplay       uint8 = 16
)

// Fixed wire sizes (including the leading opcode byte) for each message.
// MsgKey has a 24-byte header followed by codeLen and keyLen UTF-8 bytes.
// MsgTextPreedit and MsgTextCommit have 24-byte headers followed by textLen UTF-8 bytes.
// MsgLocale has a 16-byte header followed by length-prefixed UTF-8 strings.
// MsgAXSetValue has a 16-byte header followed by valueLen UTF-8 bytes.
const (
	ResizePayloadSize      = 21
	PointerPayloadSize     = 52
	ScrollPayloadSize      = 32
	KeyHeaderSize          = 24
	FocusPayloadSize       = 2
	VisibilityPayloadSize  = 2
	AppearancePayloadSize  = 3
	LifecyclePayloadSize   = 8
	TextPreeditHeaderSize  = 24
	TextCommitHeaderSize   = 24
	SystemPrefsPayloadSize = 6
	LocaleHeaderSize       = 16
	AXActivatePayloadSize  = 2
	AXActionPayloadSize    = 16
	AXSetValueHeaderSize   = 16
	DisplayPayloadSize     = 12
)

// Accessibility action codes carried by MsgAXAction.
const (
	AXActionClick     uint8 = 1
	AXActionFocus     uint8 = 2
	AXActionExpand    uint8 = 3
	AXActionCollapse  uint8 = 4
	AXActionIncrement uint8 = 5
	AXActionDecrement uint8 = 6
)

// Wire flag bits for MsgPointer, MsgScroll, and MsgKey.
const (
	// PointerFlagEraser marks an active pen eraser or inverted tip.
	// Bit 0 is reserved (Primary is owned exclusively by Go).
	PointerFlagEraser     uint8 = 1 << 1
	pointerFlagsValidMask uint8 = PointerFlagEraser

	ScrollFlagPrecise    uint8 = 1 << 0
	ScrollFlagPinch      uint8 = 1 << 1
	scrollFlagsValidMask uint8 = ScrollFlagPrecise | ScrollFlagPinch

	KeyFlagDown             uint8 = 1 << 0
	KeyFlagRepeat           uint8 = 1 << 1
	KeyFlagAltGraph         uint8 = 1 << 2
	KeyFlagIsMac            uint8 = 1 << 3
	KeyFlagComposing        uint8 = 1 << 4
	KeyFlagTextBridgeActive uint8 = 1 << 5
	keyFlagsValidMask       uint8 = KeyFlagDown | KeyFlagRepeat | KeyFlagAltGraph | KeyFlagIsMac | KeyFlagComposing | KeyFlagTextBridgeActive

	// TextCommitFlagFromComposition marks a MsgTextCommit emitted by a browser
	// compositionend event rather than plain non-composition typing (D4672).
	TextCommitFlagFromComposition uint8 = 1 << 0
	textCommitFlagsValidMask      uint8 = TextCommitFlagFromComposition

	SystemPrefsFlagDark                uint8 = 1 << 0
	SystemPrefsFlagReducedMotion       uint8 = 1 << 1
	SystemPrefsFlagHighContrast        uint8 = 1 << 2
	SystemPrefsFlagForcedColors        uint8 = 1 << 3
	SystemPrefsFlagReducedTransparency uint8 = 1 << 4
	systemPrefsFlagsValidMask          uint8 = SystemPrefsFlagDark |
		SystemPrefsFlagReducedMotion |
		SystemPrefsFlagHighContrast |
		SystemPrefsFlagForcedColors |
		SystemPrefsFlagReducedTransparency

	DisplayFlagHDR        uint8 = 1 << 0
	displayFlagsValidMask uint8 = DisplayFlagHDR

	modifiersValidMask uint8 = uint8(platform.ModShift | platform.ModCtrl | platform.ModAlt | platform.ModCmd)
	buttonsValidMask   uint8 = uint8(platform.PointerButtonsPrimary |
		platform.PointerButtonsSecondary |
		platform.PointerButtonsMiddle |
		platform.PointerButtonsBack |
		platform.PointerButtonsForward)
)

// SyncPolicy bitmask synchronized unidirectionally from Go to the main thread.
// Text input activation is owned solely by setTextInput (TextBridge.isActive()).
const (
	SyncPolicyKeyCapture uint8 = 1 << 0
	SyncPolicyValidMask  uint8 = SyncPolicyKeyCapture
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
	// ErrUnknownControlMsg indicates an unknown message opcode.
	ErrUnknownControlMsg = errors.New("platform/web: unknown control message opcode")
	// ErrInvalidControlValue indicates a field value outside the protocol domain.
	ErrInvalidControlValue = errors.New("platform/web: invalid control message value")
	// ErrLifecycleMixedBatch indicates MsgPageLifecycle was batched with another message.
	ErrLifecycleMixedBatch = errors.New("platform/web: page lifecycle message cannot be mixed in a batch")
)

// webLocaleWire carries decoded MsgLocale fields without allocating platform
// wrapper structs during batch parsing.
type webLocaleWire struct {
	HourCycle          uint8
	FirstWeekday       uint8 // 0=unset, 1=Sun .. 7=Sat
	GroupingKind       platform.NumberGroupingKind
	GroupingCount      uint8
	GroupingRepeatLast bool
	GroupingSizes      [8]uint8
	RegionalFormat     string
	DecimalSep         string
	GroupingSep        string
	Languages          []string
}

// ControlMessage is one decoded inbound browser control or input event.
type ControlMessage struct {
	Type uint8

	// Resize geometry.
	Width      float32
	Height     float32
	Scale      float32
	PhysWidth  int
	PhysHeight int

	// Focus, visibility, appearance, system preferences, locale, and lifecycle.
	Focused             bool
	DocVisible          bool
	Dark                bool
	ReducedMotion       bool
	HighContrast        bool
	ForcedColors        bool
	ReducedTransparency bool
	TextScale           float32
	Locale              *webLocaleWire
	Phase               LifecyclePhase
	RecoveryEpoch       uint32

	// Shared input metadata.
	Mods        platform.Modifiers
	TimestampMs float64
	X           float32
	Y           float32

	// Pointer fields (MsgPointer).
	PointerPhase  platform.PointerPhase
	PointerType   platform.PointerType
	Eraser        bool
	Button        platform.PointerButton
	Buttons       platform.PointerButtons
	PointerID     int32
	Pressure      float32
	TiltX         float32
	TiltY         float32
	Twist         float32
	ContactWidth  float32
	ContactHeight float32

	// Scroll fields (MsgScroll).
	ScrollPhase platform.ScrollPhase
	Precise     bool
	Pinch       bool
	DX          float32
	DY          float32
	Magnify     float32

	// Key fields (MsgKey).
	KeyDown             bool
	KeyRepeat           bool
	KeyAltGraph         bool
	KeyIsMac            bool
	KeyComposing        bool
	KeyTextBridgeActive bool
	KeyLocation         uint8
	KeySeq              uint16
	KeySessionGen       uint64
	KeyCode             string
	Key                 string

	// Text fields (MsgTextPreedit, MsgTextCommit).
	TextSessionGen      uint64
	TextCaretU16        uint32
	OriginKeySeq        uint16
	TextFromComposition bool
	TextData            string

	// Accessibility fields (MsgAXActivate, MsgAXAction, MsgAXSetValue).
	AXActive      bool
	AXActionCode  uint8
	AXNodeID      uint32
	AXActionEpoch uint32
	AXValue       string

	// Display fields (MsgDisplay).
	DisplayHDR        bool
	DisplayColorGamut platform.ColorGamut
	DisplayScreenW    float32
	DisplayScreenH    float32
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

func validFiniteRange32(v, lo, hi float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0) && v >= lo && v <= hi
}

func validFiniteHalfOpen32(v, lo, hi float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0) && v >= lo && v < hi
}

func validTimestampMs(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= MaxTimestampMs
}

func validResizeValues(w, h, scale float32, physW, physH uint32) bool {
	return validFinitePositiveAtMost(w, MaxLogicalSize) &&
		validFinitePositiveAtMost(h, MaxLogicalSize) &&
		validFinitePositiveAtMost(scale, MaxScale) &&
		physW >= 1 && physW <= MaxPhysicalSize &&
		physH >= 1 && physH <= MaxPhysicalSize
}

func validPointerHeader(phase, pType, flags, button, buttons, mods, reserved uint8) bool {
	return phase >= uint8(platform.PointerMove) && phase <= uint8(platform.PointerCancel) &&
		pType <= uint8(platform.PointerPen) &&
		flags&^pointerFlagsValidMask == 0 &&
		button <= uint8(platform.PointerButtonForward) &&
		buttons&^buttonsValidMask == 0 &&
		mods&^modifiersValidMask == 0 &&
		reserved == 0
}

func validPointerScalars(x, y, pressure, tiltX, tiltY, twist, contactW, contactH float32, tsMs float64) bool {
	return validFiniteRange32(x, -MaxInputCoord, MaxInputCoord) &&
		validFiniteRange32(y, -MaxInputCoord, MaxInputCoord) &&
		validFiniteRange32(pressure, 0, 1) &&
		validFiniteRange32(tiltX, -MaxTiltDeg, MaxTiltDeg) &&
		validFiniteRange32(tiltY, -MaxTiltDeg, MaxTiltDeg) &&
		validFiniteHalfOpen32(twist, 0, MaxTwistDeg) &&
		validFiniteRange32(contactW, 0, MaxContactSize) &&
		validFiniteRange32(contactH, 0, MaxContactSize) &&
		validTimestampMs(tsMs)
}

func validScrollValues(phase, flags, mods uint8, x, y, dx, dy, magnify float32, tsMs float64) bool {
	if phase > uint8(platform.ScrollMomentumEnd) || flags&^scrollFlagsValidMask != 0 || mods&^modifiersValidMask != 0 {
		return false
	}
	if !validFiniteRange32(x, -MaxInputCoord, MaxInputCoord) ||
		!validFiniteRange32(y, -MaxInputCoord, MaxInputCoord) ||
		!validFiniteRange32(dx, -MaxInputDelta, MaxInputDelta) ||
		!validFiniteRange32(dy, -MaxInputDelta, MaxInputDelta) ||
		math.IsNaN(float64(magnify)) || math.IsInf(float64(magnify), 0) ||
		!validTimestampMs(tsMs) {
		return false
	}
	if flags&ScrollFlagPinch != 0 {
		return phase <= uint8(platform.ScrollEnd) &&
			flags&ScrollFlagPrecise != 0 &&
			dx == 0 && dy == 0 &&
			magnify > MinPinchMagnify && magnify <= MaxPinchMagnify
	}
	return magnify == 0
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

func decodePointer(data []byte) (ControlMessage, error) {
	if len(data) < PointerPayloadSize {
		return ControlMessage{}, ErrTruncatedControlMsg
	}
	phase := data[1]
	pType := data[2]
	flags := data[3]
	button := data[4]
	buttons := data[5]
	mods := data[6]
	reserved := data[7]
	if !validPointerHeader(phase, pType, flags, button, buttons, mods, reserved) {
		return ControlMessage{}, ErrInvalidControlValue
	}
	pointerID := int32(binary.LittleEndian.Uint32(data[8:12]))
	x := math.Float32frombits(binary.LittleEndian.Uint32(data[12:16]))
	y := math.Float32frombits(binary.LittleEndian.Uint32(data[16:20]))
	pressure := math.Float32frombits(binary.LittleEndian.Uint32(data[20:24]))
	tiltX := math.Float32frombits(binary.LittleEndian.Uint32(data[24:28]))
	tiltY := math.Float32frombits(binary.LittleEndian.Uint32(data[28:32]))
	twist := math.Float32frombits(binary.LittleEndian.Uint32(data[32:36]))
	contactW := math.Float32frombits(binary.LittleEndian.Uint32(data[36:40]))
	contactH := math.Float32frombits(binary.LittleEndian.Uint32(data[40:44]))
	tsMs := math.Float64frombits(binary.LittleEndian.Uint64(data[44:52]))
	if !validPointerScalars(x, y, pressure, tiltX, tiltY, twist, contactW, contactH, tsMs) {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return ControlMessage{
		Type:          MsgPointer,
		PointerPhase:  platform.PointerPhase(phase),
		PointerType:   platform.PointerType(pType),
		Eraser:        flags&PointerFlagEraser != 0,
		Button:        platform.PointerButton(button),
		Buttons:       platform.PointerButtons(buttons),
		Mods:          platform.Modifiers(mods),
		PointerID:     pointerID,
		X:             x,
		Y:             y,
		Pressure:      pressure,
		TiltX:         tiltX,
		TiltY:         tiltY,
		Twist:         twist,
		ContactWidth:  contactW,
		ContactHeight: contactH,
		TimestampMs:   tsMs,
	}, nil
}

func decodeScroll(data []byte) (ControlMessage, error) {
	if len(data) < ScrollPayloadSize {
		return ControlMessage{}, ErrTruncatedControlMsg
	}
	phase := data[1]
	flags := data[2]
	mods := data[3]
	x := math.Float32frombits(binary.LittleEndian.Uint32(data[4:8]))
	y := math.Float32frombits(binary.LittleEndian.Uint32(data[8:12]))
	dx := math.Float32frombits(binary.LittleEndian.Uint32(data[12:16]))
	dy := math.Float32frombits(binary.LittleEndian.Uint32(data[16:20]))
	magnify := math.Float32frombits(binary.LittleEndian.Uint32(data[20:24]))
	tsMs := math.Float64frombits(binary.LittleEndian.Uint64(data[24:32]))
	if !validScrollValues(phase, flags, mods, x, y, dx, dy, magnify, tsMs) {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return ControlMessage{
		Type:        MsgScroll,
		ScrollPhase: platform.ScrollPhase(phase),
		Precise:     flags&ScrollFlagPrecise != 0,
		Pinch:       flags&ScrollFlagPinch != 0,
		Mods:        platform.Modifiers(mods),
		X:           x,
		Y:           y,
		DX:          dx,
		DY:          dy,
		Magnify:     magnify,
		TimestampMs: tsMs,
	}, nil
}

func validKeyBridgeFields(flags uint8, keySeq uint16, sessionGen uint64) bool {
	if flags&KeyFlagTextBridgeActive != 0 {
		return flags&KeyFlagDown != 0 &&
			flags&KeyFlagComposing == 0 &&
			keySeq >= 1 &&
			sessionGen >= 1 &&
			sessionGen <= maxSafeJSInt
	}
	return keySeq == 0 && sessionGen == 0
}

func utf16LenExact(s string) uint32 {
	var units uint32
	for _, r := range s {
		if r >= 0x10000 {
			units += 2
		} else {
			units++
		}
	}
	return units
}

func decodeKey(data []byte) (ControlMessage, int, error) {
	if len(data) < KeyHeaderSize {
		return ControlMessage{}, 0, ErrTruncatedControlMsg
	}
	flags := data[1]
	mods := data[2]
	location := data[3]
	codeLen := data[4]
	keyLen := data[5]
	keySeq := binary.LittleEndian.Uint16(data[6:8])
	tsMs := math.Float64frombits(binary.LittleEndian.Uint64(data[8:16]))
	sessionGen := binary.LittleEndian.Uint64(data[16:24])
	if codeLen > MaxKeyBytes || keyLen > MaxKeyBytes ||
		flags&^keyFlagsValidMask != 0 ||
		mods&^modifiersValidMask != 0 ||
		location > MaxKeyLocation ||
		!validKeyBridgeFields(flags, keySeq, sessionGen) ||
		!validTimestampMs(tsMs) {
		return ControlMessage{}, 0, ErrInvalidControlValue
	}
	total := KeyHeaderSize + int(codeLen) + int(keyLen)
	if len(data) < total {
		return ControlMessage{}, 0, ErrTruncatedControlMsg
	}
	codeBytes := data[KeyHeaderSize : KeyHeaderSize+int(codeLen)]
	keyBytes := data[KeyHeaderSize+int(codeLen) : total]
	if !utf8.Valid(codeBytes) || !utf8.Valid(keyBytes) {
		return ControlMessage{}, 0, ErrInvalidControlValue
	}
	return ControlMessage{
		Type:                MsgKey,
		KeyDown:             flags&KeyFlagDown != 0,
		KeyRepeat:           flags&KeyFlagRepeat != 0,
		KeyAltGraph:         flags&KeyFlagAltGraph != 0,
		KeyIsMac:            flags&KeyFlagIsMac != 0,
		KeyComposing:        flags&KeyFlagComposing != 0,
		KeyTextBridgeActive: flags&KeyFlagTextBridgeActive != 0,
		Mods:                platform.Modifiers(mods),
		KeyLocation:         location,
		KeySeq:              keySeq,
		KeySessionGen:       sessionGen,
		TimestampMs:         tsMs,
		KeyCode:             string(codeBytes),
		Key:                 string(keyBytes),
	}, total, nil
}

func decodeTextPreedit(data []byte) (ControlMessage, int, error) {
	if len(data) < TextPreeditHeaderSize {
		return ControlMessage{}, 0, ErrTruncatedControlMsg
	}
	reserved := data[1]
	textLen := binary.LittleEndian.Uint16(data[2:4])
	caretU16 := binary.LittleEndian.Uint32(data[4:8])
	sessionGen := binary.LittleEndian.Uint64(data[8:16])
	tsMs := math.Float64frombits(binary.LittleEndian.Uint64(data[16:24]))
	if reserved != 0 ||
		int(textLen) > MaxTextPayloadBytes ||
		sessionGen < 1 || sessionGen > maxSafeJSInt ||
		!validTimestampMs(tsMs) ||
		(textLen == 0 && caretU16 != 0) {
		return ControlMessage{}, 0, ErrInvalidControlValue
	}
	total := TextPreeditHeaderSize + int(textLen)
	if len(data) < total {
		return ControlMessage{}, 0, ErrTruncatedControlMsg
	}
	textBytes := data[TextPreeditHeaderSize:total]
	if !utf8.Valid(textBytes) {
		return ControlMessage{}, 0, ErrInvalidControlValue
	}
	text := string(textBytes)
	if caretU16 > utf16LenExact(text) {
		return ControlMessage{}, 0, ErrInvalidControlValue
	}
	return ControlMessage{
		Type:           MsgTextPreedit,
		TextSessionGen: sessionGen,
		TextCaretU16:   caretU16,
		TimestampMs:    tsMs,
		TextData:       text,
	}, total, nil
}

func decodeTextCommit(data []byte) (ControlMessage, int, error) {
	if len(data) < TextCommitHeaderSize {
		return ControlMessage{}, 0, ErrTruncatedControlMsg
	}
	flags := data[1]
	textLen := binary.LittleEndian.Uint16(data[2:4])
	originKeySeq := binary.LittleEndian.Uint16(data[4:6])
	reserved2 := binary.LittleEndian.Uint16(data[6:8])
	sessionGen := binary.LittleEndian.Uint64(data[8:16])
	tsMs := math.Float64frombits(binary.LittleEndian.Uint64(data[16:24]))
	if flags&^textCommitFlagsValidMask != 0 || reserved2 != 0 ||
		textLen < 1 || int(textLen) > MaxTextPayloadBytes ||
		sessionGen < 1 || sessionGen > maxSafeJSInt ||
		!validTimestampMs(tsMs) {
		return ControlMessage{}, 0, ErrInvalidControlValue
	}
	total := TextCommitHeaderSize + int(textLen)
	if len(data) < total {
		return ControlMessage{}, 0, ErrTruncatedControlMsg
	}
	textBytes := data[TextCommitHeaderSize:total]
	if !utf8.Valid(textBytes) {
		return ControlMessage{}, 0, ErrInvalidControlValue
	}
	return ControlMessage{
		Type:                MsgTextCommit,
		TextSessionGen:      sessionGen,
		OriginKeySeq:        originKeySeq,
		TextFromComposition: flags&TextCommitFlagFromComposition != 0,
		TimestampMs:         tsMs,
		TextData:            string(textBytes),
	}, total, nil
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

func decodeSystemPrefs(data []byte) (ControlMessage, error) {
	if len(data) < SystemPrefsPayloadSize {
		return ControlMessage{}, ErrTruncatedControlMsg
	}
	flags := data[1]
	if flags&^systemPrefsFlagsValidMask != 0 {
		return ControlMessage{}, ErrInvalidControlValue
	}
	scale := math.Float32frombits(binary.LittleEndian.Uint32(data[2:6]))
	if !validFiniteRange32(scale, MinTextScale, MaxTextScale) {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return ControlMessage{
		Type:                MsgSystemPrefs,
		Dark:                flags&SystemPrefsFlagDark != 0,
		ReducedMotion:       flags&SystemPrefsFlagReducedMotion != 0,
		HighContrast:        flags&SystemPrefsFlagHighContrast != 0,
		ForcedColors:        flags&SystemPrefsFlagForcedColors != 0,
		ReducedTransparency: flags&SystemPrefsFlagReducedTransparency != 0,
		TextScale:           scale,
	}, nil
}

// DecodeSystemPrefsPacket validates and decodes a standalone MsgSystemPrefs packet,
// requiring exact byte length with zero trailing bytes.
func DecodeSystemPrefsPacket(data []byte) (ControlMessage, error) {
	if len(data) < SystemPrefsPayloadSize {
		return ControlMessage{}, ErrTruncatedControlMsg
	}
	if len(data) != SystemPrefsPayloadSize || data[0] != MsgSystemPrefs {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return decodeSystemPrefs(data)
}

func isValidBCP47Basic(s string) bool {
	if len(s) == 0 || len(s) > MaxLocaleTagBytes {
		return false
	}
	segLen := 0
	segIdx := 0
	for i := range len(s) {
		b := s[i]
		if b == '-' {
			if segLen == 0 {
				return false
			}
			segLen = 0
			segIdx++
			continue
		}
		isAlpha := isASCIILetter(b)
		isDigit := b >= '0' && b <= '9'
		if segIdx == 0 && !isAlpha {
			return false
		}
		if !isAlpha && !isDigit {
			return false
		}
		segLen++
		if segLen > 8 {
			return false
		}
	}
	return segLen > 0
}

func isValidLocaleSep(s string) bool {
	if len(s) > MaxLocaleSepBytes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if isControlRune(r) {
			return false
		}
	}
	return true
}

func validGroupingWire(kind platform.NumberGroupingKind, count uint8, repeat bool, sizes [8]uint8) bool {
	switch kind {
	case platform.NumberGroupingUnset, platform.NumberGroupingDisabled:
		return count == 0 && !repeat && sizes == [8]uint8{}
	case platform.NumberGroupingPattern:
		if count < 1 || count > 8 {
			return false
		}
		for i := range int(count) {
			if sizes[i] < 1 || sizes[i] > 9 {
				return false
			}
		}
		for i := int(count); i < len(sizes); i++ {
			if sizes[i] != 0 {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func readLenPrefixedUTF8(data []byte, pos int, maxLen int) (string, int, error) {
	if len(data)-pos < 2 {
		return "", 0, ErrTruncatedControlMsg
	}
	n := int(binary.LittleEndian.Uint16(data[pos : pos+2]))
	if n > maxLen {
		return "", 0, ErrInvalidControlValue
	}
	start := pos + 2
	end := start + n
	if len(data) < end {
		return "", 0, ErrTruncatedControlMsg
	}
	raw := data[start:end]
	if !utf8.Valid(raw) {
		return "", 0, ErrInvalidControlValue
	}
	return string(raw), end, nil
}

func checkLocalePos(pos int) error {
	if pos > MaxLocalePayloadBytes {
		return ErrInvalidControlValue
	}
	return nil
}

func decodeLocale(data []byte) (ControlMessage, int, error) {
	if len(data) < LocaleHeaderSize {
		return ControlMessage{}, 0, ErrTruncatedControlMsg
	}
	hourCycle := data[1]
	firstWeekday := data[2]
	groupKind := platform.NumberGroupingKind(data[3])
	groupCount := data[4]
	repeatLast, okRepeat := validBoolByte(data[5])
	var sizes [8]uint8
	copy(sizes[:], data[6:14])
	langCount := int(binary.LittleEndian.Uint16(data[14:16]))

	if (hourCycle != 0 && hourCycle != 12 && hourCycle != 24) ||
		firstWeekday > 7 ||
		!okRepeat ||
		!validGroupingWire(groupKind, groupCount, repeatLast, sizes) ||
		langCount > MaxLocaleLanguages {
		return ControlMessage{}, 0, ErrInvalidControlValue
	}

	pos := LocaleHeaderSize
	regional, pos, err := readLenPrefixedUTF8(data, pos, MaxLocaleTagBytes)
	if err != nil {
		return ControlMessage{}, 0, err
	}
	if regional != "" && !isValidBCP47Basic(regional) {
		return ControlMessage{}, 0, ErrInvalidControlValue
	}
	decimalSep, pos, err := readLenPrefixedUTF8(data, pos, MaxLocaleSepBytes)
	if err != nil {
		return ControlMessage{}, 0, err
	}
	if !isValidLocaleSep(decimalSep) {
		return ControlMessage{}, 0, ErrInvalidControlValue
	}
	groupingSep, pos, err := readLenPrefixedUTF8(data, pos, MaxLocaleSepBytes)
	if err != nil {
		return ControlMessage{}, 0, err
	}
	if !isValidLocaleSep(groupingSep) {
		return ControlMessage{}, 0, ErrInvalidControlValue
	}
	var langs []string
	if langCount > 0 {
		langs = make([]string, 0, langCount)
		for range langCount {
			tag, nextPos, readErr := readLenPrefixedUTF8(data, pos, MaxLocaleTagBytes)
			if readErr != nil {
				return ControlMessage{}, 0, readErr
			}
			if err := checkLocalePos(nextPos); err != nil {
				return ControlMessage{}, 0, err
			}
			if !isValidBCP47Basic(tag) {
				return ControlMessage{}, 0, ErrInvalidControlValue
			}
			langs = append(langs, tag)
			pos = nextPos
		}
	}
	return ControlMessage{
		Type: MsgLocale,
		Locale: &webLocaleWire{
			HourCycle:          hourCycle,
			FirstWeekday:       firstWeekday,
			GroupingKind:       groupKind,
			GroupingCount:      groupCount,
			GroupingRepeatLast: repeatLast,
			GroupingSizes:      sizes,
			RegionalFormat:     regional,
			DecimalSep:         decimalSep,
			GroupingSep:        groupingSep,
			Languages:          langs,
		},
	}, pos, nil
}

// DecodeLocalePacket validates and decodes a standalone MsgLocale packet,
// requiring exact byte consumption with zero trailing bytes.
func DecodeLocalePacket(data []byte) (ControlMessage, error) {
	if len(data) < LocaleHeaderSize {
		return ControlMessage{}, ErrTruncatedControlMsg
	}
	if len(data) > MaxLocalePayloadBytes || data[0] != MsgLocale {
		return ControlMessage{}, ErrInvalidControlValue
	}
	msg, size, err := decodeLocale(data)
	if err != nil {
		return ControlMessage{}, err
	}
	if size != len(data) {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return msg, nil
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
	if !ok || data[3] != 0 {
		return ControlMessage{}, ErrInvalidControlValue
	}
	recoveryEpoch := binary.LittleEndian.Uint32(data[4:8])
	if phase == LifecycleResume && recoveryEpoch < 1 {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return ControlMessage{
		Type:          MsgPageLifecycle,
		Phase:         phase,
		DocVisible:    docVisible,
		RecoveryEpoch: recoveryEpoch,
	}, nil
}

func decodeAXActivate(data []byte) (ControlMessage, error) {
	if len(data) < AXActivatePayloadSize {
		return ControlMessage{}, ErrTruncatedControlMsg
	}
	active, ok := validBoolByte(data[1])
	if !ok {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return ControlMessage{Type: MsgAXActivate, AXActive: active}, nil
}

func decodeAXAction(data []byte) (ControlMessage, error) {
	if len(data) < AXActionPayloadSize {
		return ControlMessage{}, ErrTruncatedControlMsg
	}
	code := data[1]
	nodeID := binary.LittleEndian.Uint32(data[4:8])
	epoch := binary.LittleEndian.Uint32(data[8:12])
	reserved := binary.LittleEndian.Uint32(data[12:16])
	if code < AXActionClick || code > AXActionDecrement ||
		data[2] != 0 || data[3] != 0 ||
		nodeID < 1 || epoch < 1 || reserved != 0 {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return ControlMessage{
		Type:          MsgAXAction,
		AXActionCode:  code,
		AXNodeID:      nodeID,
		AXActionEpoch: epoch,
	}, nil
}

func decodeAXSetValue(data []byte) (ControlMessage, int, error) {
	if len(data) < AXSetValueHeaderSize {
		return ControlMessage{}, 0, ErrTruncatedControlMsg
	}
	valLen := int(binary.LittleEndian.Uint16(data[2:4]))
	nodeID := binary.LittleEndian.Uint32(data[4:8])
	epoch := binary.LittleEndian.Uint32(data[8:12])
	reserved := binary.LittleEndian.Uint32(data[12:16])
	if data[1] != 0 || valLen > MaxAXValueBytes ||
		nodeID < 1 || epoch < 1 || reserved != 0 {
		return ControlMessage{}, 0, ErrInvalidControlValue
	}
	total := AXSetValueHeaderSize + valLen
	if len(data) < total {
		return ControlMessage{}, 0, ErrTruncatedControlMsg
	}
	raw := data[AXSetValueHeaderSize:total]
	if !utf8.Valid(raw) {
		return ControlMessage{}, 0, ErrInvalidControlValue
	}
	return ControlMessage{
		Type:          MsgAXSetValue,
		AXNodeID:      nodeID,
		AXActionEpoch: epoch,
		AXValue:       string(raw),
	}, total, nil
}

func decodeDisplay(data []byte) (ControlMessage, error) {
	if len(data) < DisplayPayloadSize {
		return ControlMessage{}, ErrTruncatedControlMsg
	}
	flags := data[1]
	gamut := platform.ColorGamut(data[2])
	reserved := data[3]
	if flags&^displayFlagsValidMask != 0 || gamut > platform.ColorGamutRec2020 || reserved != 0 {
		return ControlMessage{}, ErrInvalidControlValue
	}
	screenW := math.Float32frombits(binary.LittleEndian.Uint32(data[4:8]))
	screenH := math.Float32frombits(binary.LittleEndian.Uint32(data[8:12]))
	if !validFiniteRange32(screenW, 0, MaxLogicalSize) || !validFiniteRange32(screenH, 0, MaxLogicalSize) {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return ControlMessage{
		Type:              MsgDisplay,
		DisplayHDR:        flags&DisplayFlagHDR != 0,
		DisplayColorGamut: gamut,
		DisplayScreenW:    screenW,
		DisplayScreenH:    screenH,
	}, nil
}

// DecodeDisplayPacket validates and decodes a standalone MsgDisplay packet,
// requiring exact byte length with zero trailing bytes.
func DecodeDisplayPacket(data []byte) (ControlMessage, error) {
	if len(data) < DisplayPayloadSize {
		return ControlMessage{}, ErrTruncatedControlMsg
	}
	if len(data) != DisplayPayloadSize || data[0] != MsgDisplay {
		return ControlMessage{}, ErrInvalidControlValue
	}
	return decodeDisplay(data)
}

// DecodeControlBatch validates and decodes an entire binary control packet.
// Empty packets, packets over MaxControlBatchBytes, unknown opcodes,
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
	case MsgPointer:
		msg, err := decodePointer(rest)
		return msg, PointerPayloadSize, err
	case MsgScroll:
		msg, err := decodeScroll(rest)
		return msg, ScrollPayloadSize, err
	case MsgKey:
		return decodeKey(rest)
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
	case MsgTextPreedit:
		return decodeTextPreedit(rest)
	case MsgTextCommit:
		return decodeTextCommit(rest)
	case MsgSystemPrefs:
		msg, err := decodeSystemPrefs(rest)
		return msg, SystemPrefsPayloadSize, err
	case MsgLocale:
		return decodeLocale(rest)
	case MsgAXActivate:
		msg, err := decodeAXActivate(rest)
		return msg, AXActivatePayloadSize, err
	case MsgAXAction:
		msg, err := decodeAXAction(rest)
		return msg, AXActionPayloadSize, err
	case MsgAXSetValue:
		return decodeAXSetValue(rest)
	case MsgDisplay:
		msg, err := decodeDisplay(rest)
		return msg, DisplayPayloadSize, err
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

// EncodePointer encodes a MsgPointer wire packet.
func EncodePointer(msg ControlMessage) []byte {
	var flags uint8
	if msg.Eraser {
		flags |= PointerFlagEraser
	}
	buf := make([]byte, PointerPayloadSize)
	buf[0] = MsgPointer
	buf[1] = uint8(msg.PointerPhase)
	buf[2] = uint8(msg.PointerType)
	buf[3] = flags
	buf[4] = uint8(msg.Button)
	buf[5] = uint8(msg.Buttons)
	buf[6] = uint8(msg.Mods)
	buf[7] = 0
	binary.LittleEndian.PutUint32(buf[8:12], uint32(msg.PointerID))
	binary.LittleEndian.PutUint32(buf[12:16], math.Float32bits(msg.X))
	binary.LittleEndian.PutUint32(buf[16:20], math.Float32bits(msg.Y))
	binary.LittleEndian.PutUint32(buf[20:24], math.Float32bits(msg.Pressure))
	binary.LittleEndian.PutUint32(buf[24:28], math.Float32bits(msg.TiltX))
	binary.LittleEndian.PutUint32(buf[28:32], math.Float32bits(msg.TiltY))
	binary.LittleEndian.PutUint32(buf[32:36], math.Float32bits(msg.Twist))
	binary.LittleEndian.PutUint32(buf[36:40], math.Float32bits(msg.ContactWidth))
	binary.LittleEndian.PutUint32(buf[40:44], math.Float32bits(msg.ContactHeight))
	binary.LittleEndian.PutUint64(buf[44:52], math.Float64bits(msg.TimestampMs))
	return buf
}

// EncodeScroll encodes a MsgScroll wire packet.
func EncodeScroll(msg ControlMessage) []byte {
	var flags uint8
	if msg.Precise {
		flags |= ScrollFlagPrecise
	}
	if msg.Pinch {
		flags |= ScrollFlagPinch
	}
	buf := make([]byte, ScrollPayloadSize)
	buf[0] = MsgScroll
	buf[1] = uint8(msg.ScrollPhase)
	buf[2] = flags
	buf[3] = uint8(msg.Mods)
	binary.LittleEndian.PutUint32(buf[4:8], math.Float32bits(msg.X))
	binary.LittleEndian.PutUint32(buf[8:12], math.Float32bits(msg.Y))
	binary.LittleEndian.PutUint32(buf[12:16], math.Float32bits(msg.DX))
	binary.LittleEndian.PutUint32(buf[16:20], math.Float32bits(msg.DY))
	binary.LittleEndian.PutUint32(buf[20:24], math.Float32bits(msg.Magnify))
	binary.LittleEndian.PutUint64(buf[24:32], math.Float64bits(msg.TimestampMs))
	return buf
}

// EncodeKey encodes a MsgKey wire packet. It returns nil if KeyCode or Key
// exceeds MaxKeyBytes.
func EncodeKey(msg ControlMessage) []byte {
	if len(msg.KeyCode) > MaxKeyBytes || len(msg.Key) > MaxKeyBytes {
		return nil
	}
	var flags uint8
	if msg.KeyDown {
		flags |= KeyFlagDown
	}
	if msg.KeyRepeat {
		flags |= KeyFlagRepeat
	}
	if msg.KeyAltGraph {
		flags |= KeyFlagAltGraph
	}
	if msg.KeyIsMac {
		flags |= KeyFlagIsMac
	}
	if msg.KeyComposing {
		flags |= KeyFlagComposing
	}
	if msg.KeyTextBridgeActive {
		flags |= KeyFlagTextBridgeActive
	}
	total := KeyHeaderSize + len(msg.KeyCode) + len(msg.Key)
	buf := make([]byte, total)
	buf[0] = MsgKey
	buf[1] = flags
	buf[2] = uint8(msg.Mods)
	buf[3] = msg.KeyLocation
	buf[4] = uint8(len(msg.KeyCode))
	buf[5] = uint8(len(msg.Key))
	binary.LittleEndian.PutUint16(buf[6:8], msg.KeySeq)
	binary.LittleEndian.PutUint64(buf[8:16], math.Float64bits(msg.TimestampMs))
	binary.LittleEndian.PutUint64(buf[16:24], msg.KeySessionGen)
	copy(buf[KeyHeaderSize:], msg.KeyCode)
	copy(buf[KeyHeaderSize+len(msg.KeyCode):], msg.Key)
	return buf
}

// EncodeTextPreedit encodes a MsgTextPreedit wire packet. It returns nil if
// TextData exceeds MaxTextPayloadBytes.
func EncodeTextPreedit(msg ControlMessage) []byte {
	if len(msg.TextData) > MaxTextPayloadBytes {
		return nil
	}
	total := TextPreeditHeaderSize + len(msg.TextData)
	buf := make([]byte, total)
	buf[0] = MsgTextPreedit
	buf[1] = 0
	binary.LittleEndian.PutUint16(buf[2:4], uint16(len(msg.TextData)))
	binary.LittleEndian.PutUint32(buf[4:8], msg.TextCaretU16)
	binary.LittleEndian.PutUint64(buf[8:16], msg.TextSessionGen)
	binary.LittleEndian.PutUint64(buf[16:24], math.Float64bits(msg.TimestampMs))
	copy(buf[TextPreeditHeaderSize:], msg.TextData)
	return buf
}

// EncodeTextCommit encodes a MsgTextCommit wire packet. It returns nil if
// TextData exceeds MaxTextPayloadBytes.
func EncodeTextCommit(msg ControlMessage) []byte {
	if len(msg.TextData) > MaxTextPayloadBytes {
		return nil
	}
	total := TextCommitHeaderSize + len(msg.TextData)
	buf := make([]byte, total)
	buf[0] = MsgTextCommit
	var flags uint8
	if msg.TextFromComposition {
		flags |= TextCommitFlagFromComposition
	}
	buf[1] = flags
	binary.LittleEndian.PutUint16(buf[2:4], uint16(len(msg.TextData)))
	binary.LittleEndian.PutUint16(buf[4:6], msg.OriginKeySeq)
	binary.LittleEndian.PutUint16(buf[6:8], 0)
	binary.LittleEndian.PutUint64(buf[8:16], msg.TextSessionGen)
	binary.LittleEndian.PutUint64(buf[16:24], math.Float64bits(msg.TimestampMs))
	copy(buf[TextCommitHeaderSize:], msg.TextData)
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

// EncodeSystemPrefs encodes a MsgSystemPrefs wire packet. It returns nil if
// textScale is outside [MinTextScale, MaxTextScale].
func EncodeSystemPrefs(msg ControlMessage) []byte {
	scale := msg.TextScale
	if !validFiniteRange32(scale, MinTextScale, MaxTextScale) {
		return nil
	}
	var flags uint8
	if msg.Dark {
		flags |= SystemPrefsFlagDark
	}
	if msg.ReducedMotion {
		flags |= SystemPrefsFlagReducedMotion
	}
	if msg.HighContrast {
		flags |= SystemPrefsFlagHighContrast
	}
	if msg.ForcedColors {
		flags |= SystemPrefsFlagForcedColors
	}
	if msg.ReducedTransparency {
		flags |= SystemPrefsFlagReducedTransparency
	}
	buf := make([]byte, SystemPrefsPayloadSize)
	buf[0] = MsgSystemPrefs
	buf[1] = flags
	binary.LittleEndian.PutUint32(buf[2:6], math.Float32bits(scale))
	return buf
}

func appendLenPrefixed(buf []byte, s string) []byte {
	buf = binary.LittleEndian.AppendUint16(buf, uint16(len(s)))
	return append(buf, s...)
}

// EncodeLocale encodes a MsgLocale wire packet, trimming trailing language tags
// if the serialized payload would exceed MaxLocalePayloadBytes. It returns nil
// when scalar fields violate hard caps or grouping invariants.
func EncodeLocale(l webLocaleWire) []byte {
	if (l.HourCycle != 0 && l.HourCycle != 12 && l.HourCycle != 24) ||
		l.FirstWeekday > 7 ||
		!validGroupingWire(l.GroupingKind, l.GroupingCount, l.GroupingRepeatLast, l.GroupingSizes) ||
		(l.RegionalFormat != "" && !isValidBCP47Basic(l.RegionalFormat)) ||
		!isValidLocaleSep(l.DecimalSep) ||
		!isValidLocaleSep(l.GroupingSep) {
		return nil
	}
	langs := l.Languages
	if len(langs) > MaxLocaleLanguages {
		langs = langs[:MaxLocaleLanguages]
	}
	baseLen := LocaleHeaderSize +
		2 + len(l.RegionalFormat) +
		2 + len(l.DecimalSep) +
		2 + len(l.GroupingSep)
	if baseLen > MaxLocalePayloadBytes {
		return nil
	}
	var fit []string
	total := baseLen
	for _, tag := range langs {
		if !isValidBCP47Basic(tag) {
			return nil
		}
		if total+2+len(tag) > MaxLocalePayloadBytes {
			break
		}
		total += 2 + len(tag)
		fit = append(fit, tag)
	}
	buf := make([]byte, LocaleHeaderSize, total)
	buf[0] = MsgLocale
	buf[1] = l.HourCycle
	buf[2] = l.FirstWeekday
	buf[3] = uint8(l.GroupingKind)
	buf[4] = l.GroupingCount
	buf[5] = boolByte(l.GroupingRepeatLast)
	copy(buf[6:14], l.GroupingSizes[:])
	binary.LittleEndian.PutUint16(buf[14:16], uint16(len(fit)))
	buf = appendLenPrefixed(buf, l.RegionalFormat)
	buf = appendLenPrefixed(buf, l.DecimalSep)
	buf = appendLenPrefixed(buf, l.GroupingSep)
	for _, tag := range fit {
		buf = appendLenPrefixed(buf, tag)
	}
	return buf
}

// EncodePageLifecycle encodes a MsgPageLifecycle wire packet.
func EncodePageLifecycle(phase LifecyclePhase, docVisible bool, recoveryEpoch uint32) []byte {
	buf := make([]byte, LifecyclePayloadSize)
	buf[0] = MsgPageLifecycle
	buf[1] = uint8(phase)
	buf[2] = boolByte(docVisible)
	binary.LittleEndian.PutUint32(buf[4:8], recoveryEpoch)
	return buf
}

// EncodeAXActivate encodes a MsgAXActivate wire packet.
func EncodeAXActivate(active bool) []byte {
	return []byte{MsgAXActivate, boolByte(active)}
}

// EncodeAXAction encodes a MsgAXAction wire packet.
func EncodeAXAction(actionCode uint8, nodeID, actionEpoch uint32) []byte {
	buf := make([]byte, AXActionPayloadSize)
	buf[0] = MsgAXAction
	buf[1] = actionCode
	binary.LittleEndian.PutUint32(buf[4:8], nodeID)
	binary.LittleEndian.PutUint32(buf[8:12], actionEpoch)
	return buf
}

// EncodeAXSetValue encodes a MsgAXSetValue wire packet. It returns nil if
// value exceeds MaxAXValueBytes.
func EncodeAXSetValue(nodeID, actionEpoch uint32, value string) []byte {
	if len(value) > MaxAXValueBytes {
		return nil
	}
	buf := make([]byte, AXSetValueHeaderSize+len(value))
	buf[0] = MsgAXSetValue
	binary.LittleEndian.PutUint16(buf[2:4], uint16(len(value)))
	binary.LittleEndian.PutUint32(buf[4:8], nodeID)
	binary.LittleEndian.PutUint32(buf[8:12], actionEpoch)
	copy(buf[AXSetValueHeaderSize:], value)
	return buf
}

// EncodeDisplay encodes a MsgDisplay wire packet. It returns nil if gamut
// exceeds ColorGamutRec2020 or screenW/screenH is outside [0, MaxLogicalSize].
func EncodeDisplay(hdr bool, gamut platform.ColorGamut, screenW, screenH float32) []byte {
	if gamut > platform.ColorGamutRec2020 ||
		!validFiniteRange32(screenW, 0, MaxLogicalSize) ||
		!validFiniteRange32(screenH, 0, MaxLogicalSize) {
		return nil
	}
	if screenW == 0 {
		screenW = 0
	}
	if screenH == 0 {
		screenH = 0
	}
	var flags uint8
	if hdr {
		flags |= DisplayFlagHDR
	}
	buf := make([]byte, DisplayPayloadSize)
	buf[0] = MsgDisplay
	buf[1] = flags
	buf[2] = uint8(gamut)
	buf[3] = 0
	binary.LittleEndian.PutUint32(buf[4:8], math.Float32bits(screenW))
	binary.LittleEndian.PutUint32(buf[8:12], math.Float32bits(screenH))
	return buf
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

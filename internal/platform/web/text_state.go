package web

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

type webTextMode uint8

const (
	textModeOff webTextMode = iota
	textModeSecure
	textModeIME
)

type webTextWireSnap struct {
	active            bool
	multiline         bool
	sessionGen        uint64
	textBridgeNodeID  uint32
	textBridgeLinkSeq uint64
	x, y, w, h        float32
	caretX            float32
	caretY            float32
	caretH            float32
}

func sameBaseTextWireSnap(a, b webTextWireSnap) bool {
	return a.active == b.active &&
		a.multiline == b.multiline &&
		a.sessionGen == b.sessionGen &&
		a.x == b.x &&
		a.y == b.y &&
		a.w == b.w &&
		a.h == b.h &&
		a.caretX == b.caretX &&
		a.caretY == b.caretY &&
		a.caretH == b.caretH
}

// webTextState tracks the single authoritative declared and effective text-input
// state for a Web window (SSOT row 1) plus the zero-allocation [8]uint16 ring
// pairing MsgKey(keySeq) with MsgTextCommit(originKeySeq) (SSOT row 2).
type webTextState struct {
	// Declared field state persists across focus/visibility/hide loss.
	declared  bool
	session   uint64 // process-wide non-zero IME session token (D4676)
	fieldID   string // optional accessibility semantic ID (orthogonal to session)
	secure    bool
	multiline bool
	rect      [4]float32 // x, y, w, h
	caret     [3]float32 // caretX, caretY, caretH

	// Effective runtime state.
	mode          webTextMode
	sessionGen    uint64
	composing     bool
	preedit       string
	preeditCaret  int
	lastSentSnap  webTextWireSnap
	lastSentValid bool // true only while lastSentSnap is known to match the JS host (D4679)
	hostEverSent  bool // true once any text-bridge side effect was initiated for this window

	// Zero-alloc fixed ring pairing MsgKey(keySeq) with MsgTextCommit(originKeySeq).
	suppressedKeySeqs  [8]uint16
	suppressedWriteIdx uint8
}

func cleanFinite32(v float32) float32 {
	f := float64(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return v
}

func cleanNonNegFinite32(v float32) float32 {
	v = cleanFinite32(v)
	if v < 0 {
		return 0
	}
	return v
}

// sanitizeTextRect preserves negative logical coordinates and clamps only
// non-finite values and negative dimensions to zero.
func sanitizeTextRect(x, y, w, h, cx, cy, ch float32) ([4]float32, [3]float32) {
	rect := [4]float32{
		cleanFinite32(x),
		cleanFinite32(y),
		cleanNonNegFinite32(w),
		cleanNonNegFinite32(h),
	}
	caret := [3]float32{
		cleanFinite32(cx),
		cleanFinite32(cy),
		cleanNonNegFinite32(ch),
	}
	return rect, caret
}

func (s *webTextState) desiredMode(active bool) webTextMode {
	if !active || !s.declared {
		return textModeOff
	}
	if s.secure {
		return textModeSecure
	}
	if s.session == 0 {
		return textModeOff
	}
	return textModeIME
}

func (s *webTextState) clearSuppressedKeys() {
	s.suppressedKeySeqs = [8]uint16{}
	s.suppressedWriteIdx = 0
}

func (s *webTextState) recordSuppressedKey(seq uint16) {
	if seq == 0 {
		return
	}
	for _, existing := range s.suppressedKeySeqs {
		if existing == seq {
			return
		}
	}
	for i := range s.suppressedKeySeqs {
		if s.suppressedKeySeqs[i] == 0 {
			s.suppressedKeySeqs[i] = seq
			return
		}
	}
	slot := s.suppressedWriteIdx & 7
	s.suppressedKeySeqs[slot] = seq
	s.suppressedWriteIdx = (slot + 1) & 7
}

func (s *webTextState) consumeSuppressedKey(seq uint16) bool {
	if seq == 0 {
		return false
	}
	for i := range s.suppressedKeySeqs {
		if s.suppressedKeySeqs[i] == seq {
			s.suppressedKeySeqs[i] = 0
			return true
		}
	}
	return false
}

func (s *webTextState) resetComposition() {
	s.composing = false
	s.preedit = ""
	s.preeditCaret = 0
}

type webTextSetResult struct {
	metaChanged bool
	axLinkDirty bool
	prevSession uint64
}

// setDeclared copies only declared metadata by value from in without retaining
// the caller pointer or document plaintext (D4676). Non-secure inputs require
// a non-zero Session; Session == 0 never falls back to ID. Multiline is
// immutable within each non-zero Session (D4679); if a caller unlawfully flips
// Multiline in place under the same Session, Web defensively rotates
// sessionGen to rebuild the EditHost silently as a fail-safe fallback.
// Changing only the accessibility ID within the same non-zero Session sets
// axLinkDirty without rotating sessionGen or disturbing active composition.
func (s *webTextState) setDeclared(in *platform.TextInput) webTextSetResult {
	res := webTextSetResult{prevSession: s.session}
	if in == nil || (!in.Secure && in.Session == 0) {
		if !s.declared {
			return res
		}
		res.metaChanged = s.mode == textModeIME
		s.declared = false
		s.session = 0
		s.fieldID = ""
		s.secure = false
		s.multiline = false
		s.rect = [4]float32{}
		s.caret = [3]float32{}
		return res
	}
	rect, caret := sanitizeTextRect(in.X, in.Y, in.W, in.H, in.CaretX, in.CaretY, in.CaretH)
	nextSession := in.Session
	if in.Secure {
		nextSession = 0
	}
	sameSession := s.declared && !s.secure && !in.Secure && s.session == nextSession
	res.axLinkDirty = sameSession && s.fieldID != in.ID && s.mode == textModeIME
	res.metaChanged = s.mode == textModeIME && (!sameSession || s.multiline != in.Multiline || s.secure != in.Secure)
	s.declared = true
	s.session = nextSession
	s.fieldID = in.ID
	s.secure = in.Secure
	s.multiline = in.Multiline
	s.rect = rect
	s.caret = caret
	return res
}

func (s *webTextState) invalidateLastSent() {
	s.hostEverSent = true
	s.lastSentValid = false
}

func (s *webTextState) commitLastSent(snap webTextWireSnap) {
	s.lastSentSnap = snap
	s.lastSentValid = true
	s.hostEverSent = true
}

// applyTransition mutates the effective text-input state and produces the
// unidirectional wire snapshot if the main-thread bridge must be updated.
// It commits lastSentSnap immediately for unit tests without JS host callbacks;
// Window.reconcileTextInputWithForce uses planTransitionWithLink plus
// invalidateLastSent/commitLastSent across host side effects (D4679).
func (s *webTextState) applyTransition(active, metaChanged bool) (sessionChanged bool, prevComposing bool, snap webTextWireSnap, shouldSend bool) {
	sessionChanged, prevComposing, snap, shouldSend, _ = s.applyTransitionWithLink(active, metaChanged, nil, false)
	return sessionChanged, prevComposing, snap, shouldSend
}

func (s *webTextState) applyTransitionWithLink(
	active, metaChanged bool,
	peekLink func(wantMode webTextMode) (nodeID uint32, linkSeq uint64, overflow bool),
	forceSend bool,
) (sessionChanged bool, prevComposing bool, snap webTextWireSnap, shouldSend bool, linkOverflow bool) {
	sessionChanged, prevComposing, snap, shouldSend, linkOverflow = s.planTransitionWithLink(active, metaChanged, peekLink, forceSend)
	if shouldSend {
		s.commitLastSent(snap)
	}
	return sessionChanged, prevComposing, snap, shouldSend, linkOverflow
}

func (s *webTextState) planTransitionWithLink(
	active, metaChanged bool,
	peekLink func(wantMode webTextMode) (nodeID uint32, linkSeq uint64, overflow bool),
	forceSend bool,
) (sessionChanged bool, prevComposing bool, snap webTextWireSnap, shouldSend bool, linkOverflow bool) {
	prevComposing = s.composing
	wantMode := s.desiredMode(active)
	sessionChanged = wantMode != s.mode || (wantMode == textModeIME && metaChanged)

	if sessionChanged {
		if s.sessionGen < maxSafeJSInt {
			s.sessionGen++
		} else {
			// Fail closed before overflowing JS Number.MAX_SAFE_INTEGER.
			wantMode = textModeOff
		}
		s.clearSuppressedKeys()
		s.resetComposition()
	}
	s.mode = wantMode

	if wantMode == textModeIME {
		cx, cy, ch := s.caret[0], s.caret[1], s.caret[2]
		if ch <= 0 {
			// CaretH <= 0 falls back to the field bounding rect (X, Y, W, H).
			cx = s.rect[0]
			cy = s.rect[1]
			ch = 0
		}
		snap = webTextWireSnap{
			active:     true,
			multiline:  s.multiline,
			sessionGen: s.sessionGen,
			x:          s.rect[0],
			y:          s.rect[1],
			w:          s.rect[2],
			h:          s.rect[3],
			caretX:     cx,
			caretY:     cy,
			caretH:     ch,
		}
	} else {
		snap = webTextWireSnap{
			active:     false,
			sessionGen: s.sessionGen,
		}
	}

	if wantMode != textModeIME && (!s.hostEverSent || (s.lastSentValid && !s.lastSentSnap.active)) {
		return sessionChanged, prevComposing, snap, false, false
	}
	if !(forceSend && wantMode == textModeIME) && s.lastSentValid && sameBaseTextWireSnap(snap, s.lastSentSnap) {
		return sessionChanged, prevComposing, snap, false, false
	}
	if peekLink != nil {
		nodeID, linkSeq, overflow := peekLink(wantMode)
		if overflow {
			snap.textBridgeNodeID = 0
			snap.textBridgeLinkSeq = maxSafeJSInt
			linkOverflow = true
		} else {
			snap.textBridgeNodeID = nodeID
			snap.textBridgeLinkSeq = linkSeq
		}
	}
	return sessionChanged, prevComposing, snap, true, linkOverflow
}

// utf16OffsetToUTF8 maps a UTF-16 code unit offset in a valid UTF-8 string
// to a UTF-8 byte offset, clamping downward if u16 splits a surrogate pair.
func utf16OffsetToUTF8(s string, u16 uint32) int {
	if u16 == 0 || s == "" {
		return 0
	}
	var curU16 uint32
	for byteOff := 0; byteOff < len(s); {
		if curU16 >= u16 {
			return byteOff
		}
		r, size := utf8.DecodeRuneInString(s[byteOff:])
		units := uint32(1)
		if r >= 0x10000 {
			units = 2
		}
		if curU16+units > u16 {
			return byteOff
		}
		curU16 += units
		byteOff += size
	}
	return len(s)
}

func isDroppedCommitRune(r rune, multiline bool) bool {
	if r == '\r' {
		return true
	}
	if r == '\n' {
		return !multiline
	}
	return isControlRune(r)
}

// sanitizeCommitText normalizes CRLF/CR to LF, strips non-newline C0/C1 control
// runes (including U+007F DEL), and strips newlines for single-line fields.
func sanitizeCommitText(s string, multiline bool) string {
	clean := true
	for _, r := range s {
		if isDroppedCommitRune(r, multiline) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}

	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\r' {
			if i+1 < len(s) && s[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			if multiline {
				b.WriteByte('\n')
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if r == '\n' {
			if multiline {
				b.WriteByte('\n')
			}
			continue
		}
		if isControlRune(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"maps"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

const (
	xmlTextInterface = `
  <interface name="org.a11y.atspi.Text">
    <property name="version" type="u" access="read"/>
    <property name="CharacterCount" type="i" access="read"/>
    <property name="CaretOffset" type="i" access="read"/>
    <method name="GetText"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="out" type="s"/></method>
    <method name="SetCaretOffset"><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="GetTextBeforeOffset"><arg direction="in" type="i"/><arg direction="in" type="u"/><arg direction="out" type="s"/><arg direction="out" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetTextAtOffset"><arg direction="in" type="i"/><arg direction="in" type="u"/><arg direction="out" type="s"/><arg direction="out" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetTextAfterOffset"><arg direction="in" type="i"/><arg direction="in" type="u"/><arg direction="out" type="s"/><arg direction="out" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetStringAtOffset"><arg direction="in" type="i"/><arg direction="in" type="u"/><arg direction="out" type="s"/><arg direction="out" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetCharacterAtOffset"><arg direction="in" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetAttributeValue"><arg direction="in" type="i"/><arg direction="in" type="s"/><arg direction="out" type="s"/></method>
    <method name="GetAttributes"><arg direction="in" type="i"/><arg direction="out" type="a{ss}"/><arg direction="out" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetDefaultAttributes"><arg direction="out" type="a{ss}"/></method>
    <method name="GetDefaultAttributeSet"><arg direction="out" type="a{ss}"/></method>
    <method name="GetCharacterExtents"><arg direction="in" type="i"/><arg direction="in" type="u"/><arg direction="out" type="i"/><arg direction="out" type="i"/><arg direction="out" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetOffsetAtPoint"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="in" type="u"/><arg direction="out" type="i"/></method>
    <method name="GetNSelections"><arg direction="out" type="i"/></method>
    <method name="GetSelection"><arg direction="in" type="i"/><arg direction="out" type="i"/><arg direction="out" type="i"/></method>
    <method name="AddSelection"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="RemoveSelection"><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="SetSelection"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="GetRangeExtents"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="in" type="u"/><arg direction="out" type="i"/><arg direction="out" type="i"/><arg direction="out" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetBoundedRanges"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="in" type="u"/><arg direction="in" type="u"/><arg direction="in" type="u"/><arg direction="out" type="a(iisv)"/></method>
    <method name="GetAttributeRun"><arg direction="in" type="i"/><arg direction="in" type="b"/><arg direction="out" type="a{ss}"/><arg direction="out" type="i"/><arg direction="out" type="i"/></method>
    <method name="ScrollSubstringTo"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="in" type="u"/><arg direction="out" type="b"/></method>
    <method name="ScrollSubstringToPoint"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="in" type="u"/><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
  </interface>`

	xmlEditableTextInterface = `
  <interface name="org.a11y.atspi.EditableText">
    <property name="version" type="u" access="read"/>
    <method name="SetTextContents"><arg direction="in" type="s"/><arg direction="out" type="b"/></method>
    <method name="InsertText"><arg direction="in" type="i"/><arg direction="in" type="s"/><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="CopyText"><arg direction="in" type="i"/><arg direction="in" type="i"/></method>
    <method name="CutText"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="DeleteText"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="PasteText"><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
  </interface>`
)

// boundedRangeWire encodes one element of Text.GetBoundedRanges()'s a(iisv).
type boundedRangeWire struct {
	Start   int32
	End     int32
	Content string
	Data    dbus.Variant
}

func isTextWriteMethod(method string) bool {
	switch method {
	case "SetCaretOffset", "AddSelection", "RemoveSelection", "SetSelection":
		return true
	default:
		return false
	}
}

func isEditableTextWriteMethod(method string) bool {
	switch method {
	case "SetTextContents", "InsertText", "DeleteText":
		return true
	default:
		return false
	}
}

func nodeText(node *pubNode) *pubText {
	if node == nil || node.text == nil {
		return &pubText{}
	}
	return node.text
}

func textCaretOffset(t *pubText) int32 {
	if !t.hasSelection {
		return -1
	}
	return int32(t.caretRune)
}

func getTextProperty(node *pubNode, prop string) (dbus.Variant, error) {
	t := nodeText(node)
	switch prop {
	case "version":
		return dbus.MakeVariant(textIfaceVersion), nil
	case "CharacterCount":
		return dbus.MakeVariant(int32(t.runeCount)), nil
	case "CaretOffset":
		return dbus.MakeVariant(textCaretOffset(t)), nil
	default:
		return dbus.Variant{}, makeDBusError(errUnknownProperty, prop)
	}
}

func allTextProperties(node *pubNode) map[string]dbus.Variant {
	t := nodeText(node)
	return map[string]dbus.Variant{
		"version":        dbus.MakeVariant(textIfaceVersion),
		"CharacterCount": dbus.MakeVariant(int32(t.runeCount)),
		"CaretOffset":    dbus.MakeVariant(textCaretOffset(t)),
	}
}

func getEditableTextProperty(prop string) (dbus.Variant, error) {
	if prop == "version" {
		return dbus.MakeVariant(editableTextIfaceVersion), nil
	}
	return dbus.Variant{}, makeDBusError(errUnknownProperty, prop)
}

func allEditableTextProperties() map[string]dbus.Variant {
	return map[string]dbus.Variant{
		"version": dbus.MakeVariant(editableTextIfaceVersion),
	}
}

func parseOffsetEnumArgs(body []any, method string, maxVal uint32) (int32, uint32, error) {
	if len(body) != 2 {
		return 0, 0, makeDBusError(errInvalidArgs, method+" expects (iu)")
	}
	off, ok1 := body[0].(int32)
	enumVal, ok2 := body[1].(uint32)
	if !ok1 || !ok2 || enumVal > maxVal {
		return 0, 0, makeDBusError(errInvalidArgs, method+" expects (iu) with valid enum")
	}
	return off, enumVal, nil
}

func parseOffsetCoordArgs(body []any, method string) (int32, uint32, error) {
	if len(body) != 2 {
		return 0, 0, makeDBusError(errInvalidArgs, method+" expects (iu)")
	}
	off, ok1 := body[0].(int32)
	coord, ok2 := body[1].(uint32)
	if !ok1 || !ok2 || !validCoordType(coord) {
		return 0, 0, makeDBusError(errInvalidArgs, method+" expects (iu) with valid coordType")
	}
	return off, coord, nil
}

func parseRangeCoordArgs(body []any, method string) (start, end int32, coord uint32, err error) {
	if len(body) != 3 {
		return 0, 0, 0, makeDBusError(errInvalidArgs, method+" expects (iiu)")
	}
	start, ok1 := body[0].(int32)
	end, ok2 := body[1].(int32)
	coord, ok3 := body[2].(uint32)
	if !ok1 || !ok2 || !ok3 || !validCoordType(coord) {
		return 0, 0, 0, makeDBusError(errInvalidArgs, method+" expects (iiu) with valid coordType")
	}
	return start, end, coord, nil
}

func parseBoundedRangesArgs(body []any) (x, y, w, h int32, coord, xClip, yClip uint32, err error) {
	if len(body) != 7 {
		return 0, 0, 0, 0, 0, 0, 0, makeDBusError(errInvalidArgs, "GetBoundedRanges expects (iiiiuuu)")
	}
	x, ok1 := body[0].(int32)
	y, ok2 := body[1].(int32)
	w, ok3 := body[2].(int32)
	h, ok4 := body[3].(int32)
	coord, ok5 := body[4].(uint32)
	xClip, ok6 := body[5].(uint32)
	yClip, ok7 := body[6].(uint32)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 {
		return 0, 0, 0, 0, 0, 0, 0, makeDBusError(errInvalidArgs, "GetBoundedRanges expects (iiiiuuu)")
	}
	if !validCoordType(coord) || xClip > 3 || yClip > 3 {
		return 0, 0, 0, 0, 0, 0, 0, makeDBusError(errInvalidArgs, "GetBoundedRanges invalid coordType or clipType")
	}
	return x, y, w, h, coord, xClip, yClip, nil
}

func argAs[T any](body []any, idx int) (T, bool) {
	v, ok := body[idx].(T)
	return v, ok
}

func parseThreeInt32Args(body []any, method string) (a, b, c int32, err error) {
	if len(body) != 3 {
		return 0, 0, 0, makeDBusError(errInvalidArgs, method+" expects (iii)")
	}
	a, ok1 := argAs[int32](body, 0)
	b, ok2 := argAs[int32](body, 1)
	c, ok3 := argAs[int32](body, 2)
	if !ok1 || !ok2 || !ok3 {
		return 0, 0, 0, makeDBusError(errInvalidArgs, method+" expects (iii)")
	}
	return a, b, c, nil
}

func parseInsertTextArgs(body []any) (pos int32, text string, length int32, err error) {
	if len(body) != 3 {
		return 0, "", 0, makeDBusError(errInvalidArgs, "InsertText expects (isi)")
	}
	pos, ok1 := argAs[int32](body, 0)
	if !ok1 {
		return 0, "", 0, makeDBusError(errInvalidArgs, "InsertText expects (isi)")
	}
	text, ok2 := argAs[string](body, 1)
	if !ok2 {
		return 0, "", 0, makeDBusError(errInvalidArgs, "InsertText expects (isi)")
	}
	length, ok3 := argAs[int32](body, 2)
	if !ok3 {
		return 0, "", 0, makeDBusError(errInvalidArgs, "InsertText expects (isi)")
	}
	return pos, text, length, nil
}

func parseAttributeRunArgs(body []any) (int32, error) {
	if len(body) != 2 {
		return 0, makeDBusError(errInvalidArgs, "GetAttributeRun expects (ib)")
	}
	off, ok1 := body[0].(int32)
	_, ok2 := body[1].(bool)
	if !ok1 || !ok2 {
		return 0, makeDBusError(errInvalidArgs, "GetAttributeRun expects (ib)")
	}
	return off, nil
}

func parseScrollSubstringToArgs(body []any) error {
	if len(body) != 3 {
		return makeDBusError(errInvalidArgs, "ScrollSubstringTo expects (iiu)")
	}
	if _, ok := argAs[int32](body, 0); !ok {
		return makeDBusError(errInvalidArgs, "ScrollSubstringTo expects (iiu)")
	}
	if _, ok := argAs[int32](body, 1); !ok {
		return makeDBusError(errInvalidArgs, "ScrollSubstringTo expects (iiu)")
	}
	if _, ok := argAs[uint32](body, 2); !ok {
		return makeDBusError(errInvalidArgs, "ScrollSubstringTo expects (iiu)")
	}
	return nil
}

func parseScrollSubstringToPointArgs(body []any) error {
	if len(body) != 5 {
		return makeDBusError(errInvalidArgs, "ScrollSubstringToPoint expects (iiuii)")
	}
	_, ok1 := body[0].(int32)
	_, ok2 := body[1].(int32)
	coord, ok3 := body[2].(uint32)
	_, ok4 := body[3].(int32)
	_, ok5 := body[4].(int32)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !validCoordType(coord) {
		return makeDBusError(errInvalidArgs, "ScrollSubstringToPoint expects (iiuii) with valid coordType")
	}
	return nil
}

func (r *connRouter) resolveTextNode(obj routedObject) (*winSnapshot, *pubNode, *pubText, error) {
	_, win, node, err := r.resolveNode(obj)
	if err != nil {
		return nil, nil, nil, err
	}
	if !node.ifaces.has(ifaceText) {
		return nil, nil, nil, makeDBusError(errUnknownInterface, textIface)
	}
	return win, node, nodeText(node), nil
}

func (r *connRouter) resolveEditableTextNode(obj routedObject) (*winSnapshot, *pubNode, *pubText, error) {
	_, win, node, err := r.resolveNode(obj)
	if err != nil {
		return nil, nil, nil, err
	}
	if !node.ifaces.has(ifaceEditableText) {
		return nil, nil, nil, makeDBusError(errUnknownInterface, editableTextIface)
	}
	return win, node, nodeText(node), nil
}

func (r *connRouter) handleText(obj routedObject, method string, body []any) ([]any, error) {
	_, _, t, err := r.resolveTextNode(obj)
	if err != nil {
		return nil, err
	}
	switch method {
	case "GetText":
		start, end, err := parseRowColArgs(body, method)
		if err != nil {
			return nil, err
		}
		if end == -1 {
			end = int32(t.runeCount)
		}
		return []any{t.textSlice(int(start), int(end))}, nil
	case "GetTextBeforeOffset", "GetTextAtOffset", "GetTextAfterOffset":
		return handleTextBoundaryCall(t, method, body)
	case "GetStringAtOffset":
		off, gran, err := parseOffsetEnumArgs(body, method, uint32(TextGranularityParagraph))
		if err != nil {
			return nil, err
		}
		s, start, end := t.stringAtOffset(int(off), TextGranularity(gran))
		return []any{s, start, end}, nil
	case "GetCharacterAtOffset":
		off, err := parseInt32Arg(body, method)
		if err != nil {
			return nil, err
		}
		return []any{t.charAtOffset(int(off))}, nil
	case "GetAttributeValue":
		if len(body) != 2 {
			return nil, makeDBusError(errInvalidArgs, "GetAttributeValue expects (is)")
		}
		_, ok1 := body[0].(int32)
		_, ok2 := body[1].(string)
		if !ok1 || !ok2 {
			return nil, makeDBusError(errInvalidArgs, "GetAttributeValue expects (is)")
		}
		return []any{""}, nil
	case "GetAttributes":
		off, err := parseInt32Arg(body, method)
		if err != nil {
			return nil, err
		}
		return emptyAttributesReply(t, off), nil
	case "GetAttributeRun":
		off, err := parseAttributeRunArgs(body)
		if err != nil {
			return nil, err
		}
		return emptyAttributesReply(t, off), nil
	case "GetDefaultAttributes", "GetDefaultAttributeSet":
		if err := expectNoArgs(body, method); err != nil {
			return nil, err
		}
		return []any{map[string]string{}}, nil
	case "GetCharacterExtents":
		off, coord, err := parseOffsetCoordArgs(body, method)
		if err != nil {
			return nil, err
		}
		box := t.charExtents(int(off), CoordType(coord))
		return []any{box.x, box.y, box.w, box.h}, nil
	case "GetOffsetAtPoint":
		x, y, coord, err := parsePointCoordArgs(body, method)
		if err != nil {
			return nil, err
		}
		return []any{t.offsetAtPoint(x, y, CoordType(coord))}, nil
	case "GetNSelections":
		if err := expectNoArgs(body, method); err != nil {
			return nil, err
		}
		if t.hasSelection && t.anchorRune != t.caretRune {
			return []any{int32(1)}, nil
		}
		return []any{int32(0)}, nil
	case "GetSelection":
		selNum, err := parseInt32Arg(body, method)
		if err != nil {
			return nil, err
		}
		if selNum == 0 && t.hasSelection && t.anchorRune != t.caretRune {
			return []any{int32(min(t.anchorRune, t.caretRune)), int32(max(t.anchorRune, t.caretRune))}, nil
		}
		return []any{int32(0), int32(0)}, nil
	case "GetRangeExtents":
		start, end, coord, err := parseRangeCoordArgs(body, method)
		if err != nil {
			return nil, err
		}
		box := t.rangeExtents(int(start), int(end), CoordType(coord))
		return []any{box.x, box.y, box.w, box.h}, nil
	case "GetBoundedRanges":
		x, y, w, h, coord, xClip, yClip, err := parseBoundedRangesArgs(body)
		if err != nil {
			return nil, err
		}
		return []any{t.boundedRanges(x, y, w, h, CoordType(coord), xClip, yClip)}, nil
	case "ScrollSubstringTo":
		if err := parseScrollSubstringToArgs(body); err != nil {
			return nil, err
		}
		return []any{false}, nil
	case "ScrollSubstringToPoint":
		if err := parseScrollSubstringToPointArgs(body); err != nil {
			return nil, err
		}
		return []any{false}, nil
	default:
		return nil, makeDBusError(errUnknownMethod, method)
	}
}

func handleTextBoundaryCall(t *pubText, method string, body []any) ([]any, error) {
	off, bType, err := parseOffsetEnumArgs(body, method, uint32(TextBoundaryLineEnd))
	if err != nil {
		return nil, err
	}
	rel := 0
	switch method {
	case "GetTextBeforeOffset":
		rel = -1
	case "GetTextAfterOffset":
		rel = 1
	}
	s, start, end := t.textAtBoundary(int(off), TextBoundary(bType), rel)
	return []any{s, start, end}, nil
}

func emptyAttributesReply(t *pubText, offset int32) []any {
	if offset >= 0 && int(offset) < t.runeCount {
		return []any{map[string]string{}, int32(0), int32(t.runeCount)}
	}
	return []any{map[string]string{}, int32(0), int32(0)}
}

func (r *connRouter) handleEditableText(obj routedObject, method string, body []any) ([]any, error) {
	if _, _, _, err := r.resolveEditableTextNode(obj); err != nil {
		return nil, err
	}
	switch method {
	case "CopyText":
		if _, _, err := parseRowColArgs(body, method); err != nil {
			return nil, err
		}
		return nil, nil
	case "CutText":
		if _, _, err := parseRowColArgs(body, method); err != nil {
			return nil, err
		}
		return []any{false}, nil
	case "PasteText":
		if _, err := parseInt32Arg(body, method); err != nil {
			return nil, err
		}
		return []any{false}, nil
	default:
		return nil, makeDBusError(errUnknownMethod, method)
	}
}

func (r *connRouter) handleTextWrite(obj routedObject, method string, env callEnvelope) ([]any, error) {
	pw, hasPending := r.takePending(env.msg)
	submitted := false
	defer func() {
		if hasPending && !submitted {
			r.cancelSlot(pw.queue, pw.seq)
		}
	}()
	startOff, endOff, selNum, err := parseTextWriteArgs(method, env.body)
	if err != nil {
		return nil, err
	}
	if !hasPending || r.terminated.Load() {
		return []any{false}, nil
	}
	win, node, t, err := r.resolveTextNode(obj)
	if err != nil {
		return nil, err
	}
	if win.queue != pw.queue || r.postDrain == nil || !canSubmitNodeWrite(node) || !t.canSelectText {
		return []any{false}, nil
	}
	req, ok := buildTextSelectionWriteRequest(win, node, t, method, startOff, endOff, selNum)
	if !ok {
		return []any{false}, nil
	}
	return r.submitBoolWrite(pw, win, req, &submitted, method)
}

func parseTextWriteArgs(method string, body []any) (startOff, endOff, selNum int32, err error) {
	switch method {
	case "SetCaretOffset":
		off, err := parseInt32Arg(body, method)
		return off, off, 0, err
	case "AddSelection":
		s, e, err := parseRowColArgs(body, method)
		return s, e, 0, err
	case "RemoveSelection":
		num, err := parseInt32Arg(body, method)
		return 0, 0, num, err
	case "SetSelection":
		num, s, e, err := parseThreeInt32Args(body, method)
		return s, e, num, err
	default:
		return 0, 0, 0, makeDBusError(errUnknownMethod, method)
	}
}

func buildTextSelectionWriteRequest(
	win *winSnapshot,
	node *pubNode,
	t *pubText,
	method string,
	startOff, endOff, selNum int32,
) (writeRequest, bool) {
	if selNum != 0 {
		return writeRequest{}, false
	}
	req := writeRequest{
		pubEpoch:     win.pubEpoch,
		winEpoch:     win.winEpoch,
		nodeID:       node.id,
		incarnation:  node.incarnation,
		actionNodeID: node.actionNodeID,
		fp:           node.fp,
		secure:       t.secure,
		origByteLen:  t.origByteLen,
		docHash:      t.docHash,
	}
	if !t.secure {
		req.docText = t.text
	}
	switch method {
	case "SetCaretOffset":
		req.kind = writeSetCaretOffset
	case "AddSelection":
		req.kind = writeAddSelection
	case "SetSelection":
		req.kind = writeSetSelection
	case "RemoveSelection":
		if !t.hasSelection || t.anchorRune == t.caretRune {
			return writeRequest{}, false
		}
		req.kind = writeRemoveSelection
		startOff, endOff = int32(t.caretRune), int32(t.caretRune)
	default:
		return writeRequest{}, false
	}
	sb, ok1 := t.offsetToOrigByte(int(startOff))
	eb, ok2 := t.offsetToOrigByte(int(endOff))
	if !ok1 || !ok2 {
		return writeRequest{}, false
	}
	req.textStartByte = sb
	req.textEndByte = eb
	return req, true
}

func (r *connRouter) handleEditableTextWrite(obj routedObject, method string, env callEnvelope) ([]any, error) {
	pw, hasPending := r.takePending(env.msg)
	submitted := false
	defer func() {
		if hasPending && !submitted {
			r.cancelSlot(pw.queue, pw.seq)
		}
	}()
	req, valid, err := parseEditableTextWriteCall(method, env.body)
	if err != nil {
		return nil, err
	}
	if !valid || !hasPending || r.terminated.Load() {
		return []any{false}, nil
	}
	win, node, t, err := r.resolveEditableTextNode(obj)
	if err != nil {
		return nil, err
	}
	if win.queue != pw.queue || r.postDrain == nil || !canSubmitNodeWrite(node) {
		return []any{false}, nil
	}
	if !populateEditableTextRequest(win, node, t, method, &req) {
		return []any{false}, nil
	}
	return r.submitBoolWrite(pw, win, req, &submitted, method)
}

func parseEditableTextWriteCall(method string, body []any) (writeRequest, bool, error) {
	switch method {
	case "SetTextContents":
		if len(body) != 1 {
			return writeRequest{}, false, makeDBusError(errInvalidArgs, "SetTextContents expects (s)")
		}
		s, ok := body[0].(string)
		if !ok {
			return writeRequest{}, false, makeDBusError(errInvalidArgs, "SetTextContents expects (s)")
		}
		return writeRequest{kind: writeSetTextContents, valueStr: sanitizeText(s)}, true, nil
	case "InsertText":
		pos, text, length, err := parseInsertTextArgs(body)
		if err != nil {
			return writeRequest{}, false, err
		}
		payload, ok := truncateInsertText(text, length)
		if !ok {
			return writeRequest{}, false, nil
		}
		return writeRequest{kind: writeInsertText, textStartByte: int(pos), valueStr: payload}, true, nil
	case "DeleteText":
		s, e, err := parseRowColArgs(body, method)
		if err != nil {
			return writeRequest{}, false, err
		}
		return writeRequest{kind: writeDeleteText, textStartByte: int(s), textEndByte: int(e)}, true, nil
	default:
		return writeRequest{}, false, makeDBusError(errUnknownMethod, method)
	}
}

func populateEditableTextRequest(win *winSnapshot, node *pubNode, t *pubText, method string, req *writeRequest) bool {
	req.pubEpoch = win.pubEpoch
	req.winEpoch = win.winEpoch
	req.nodeID = node.id
	req.incarnation = node.incarnation
	req.actionNodeID = node.actionNodeID
	req.fp = node.fp
	if method == "SetTextContents" {
		return t.canWholeWrite
	}
	if !t.canLocalEdit || t.secure {
		return false
	}
	req.docText = t.text
	if method == "InsertText" {
		pos := req.textStartByte
		if pos < 0 || pos > t.runeCount {
			return false
		}
		b := t.runeToByte(pos)
		req.textStartByte, req.textEndByte = b, b
		return true
	}
	startPos, endPos := req.textStartByte, req.textEndByte
	if startPos < 0 || endPos < startPos || endPos > t.runeCount {
		return false
	}
	req.textStartByte = t.runeToByte(startPos)
	req.textEndByte = t.runeToByte(endPos)
	return true
}

type textWriteMode uint8

const (
	textWriteWholeValue textWriteMode = iota
	textWriteLocalEdit
	textWriteSelect
)

func canPerformTextWriteMode(node *platform.AXNode, req writeRequest, mode textWriteMode) bool {
	switch mode {
	case textWriteWholeValue:
		return axplan.CanAXSetValue(node)
	case textWriteLocalEdit:
		return axplan.IsTextFieldLike(node) && axplan.CanAXSetValue(node) && !node.Secure && !req.secure
	case textWriteSelect:
		return axplan.IsTextFieldLike(node) && !node.Disabled && !node.Busy && !axplan.IsDerivedReadOnly(node) && node.Secure == req.secure
	default:
		return false
	}
}

func (a *WindowAdapter) revalidateTextWriteTarget(
	q *epochWriteQueue,
	slot *writeSlot,
	snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch uint64,
	mode textWriteMode,
) *platform.AXNode {
	if !a.writeSlotActive(q, slot) || a.publishBarrierChanged(snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch) {
		return nil
	}
	live := a.liveActionNode(slot.req)
	if live == nil || !canPerformTextWriteMode(live, slot.req, mode) {
		return nil
	}
	return live
}

func matchesLiveRemoveSelection(live platform.AccessibleText, liveOK bool, reqActionID string, st platform.TextState) bool {
	return liveOK && live.ID == reqActionID && live.Text == st.Text &&
		live.Anchor >= 0 && live.Caret >= 0 &&
		min(live.Anchor, live.Caret) == st.SelStart &&
		max(live.Anchor, live.Caret) == st.SelEnd
}

func (a *WindowAdapter) resolveLiveRemoveCaret(
	q *epochWriteQueue,
	slot *writeSlot,
	snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch uint64,
	th platform.AXTextTargetHandler,
	st platform.TextState,
) (int, bool) {
	req := slot.req
	if st.SelStart == st.SelEnd {
		return 0, false
	}
	tlh, hasLines := a.handler.(platform.TextLinesHandler)
	if !hasLines {
		return st.SelEnd, validByteBoundary(st.Text, st.SelEnd)
	}
	live, liveOK := tlh.TextLines(req.actionNodeID)
	if a.revalidateTextWriteTarget(q, slot, snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch, textWriteSelect) == nil {
		return 0, false
	}
	if !th.AXTextTarget(req.actionNodeID) {
		return 0, false
	}
	if a.revalidateTextWriteTarget(q, slot, snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch, textWriteSelect) == nil {
		return 0, false
	}
	st2, ok := a.handler.TextState()
	if a.revalidateTextWriteTarget(q, slot, snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch, textWriteSelect) == nil {
		return 0, false
	}
	if !ok || st2.MarkStart >= 0 || !matchesTextDocument(st2, req) || st2.SelStart == st2.SelEnd {
		return 0, false
	}
	caret := st2.SelEnd
	if matchesLiveRemoveSelection(live, liveOK, req.actionNodeID, st2) {
		caret = live.Caret
	}
	return caret, validByteBoundary(st2.Text, caret)
}

func (a *WindowAdapter) executeTextWriteSlot(q *epochWriteQueue, slot *writeSlot, node *platform.AXNode) {
	req := slot.req
	snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch := a.stateSeq, a.winEpoch, a.policyGen, a.pubEpoch
	if !canPerformTextWriteMode(node, req, textWriteSelect) {
		q.settle(slot.seq, false)
		return
	}
	th, ok := a.handler.(platform.AXTextTargetHandler)
	if !ok || !th.AXTextTarget(req.actionNodeID) {
		q.settle(slot.seq, false)
		return
	}
	if a.revalidateTextWriteTarget(q, slot, snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch, textWriteSelect) == nil {
		q.settle(slot.seq, false)
		return
	}
	st, ok := a.handler.TextState()
	if a.revalidateTextWriteTarget(q, slot, snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch, textWriteSelect) == nil {
		q.settle(slot.seq, false)
		return
	}
	if !ok || st.MarkStart >= 0 || !matchesTextDocument(st, req) {
		q.settle(slot.seq, false)
		return
	}
	startByte, endByte := req.textStartByte, req.textEndByte
	if req.kind == writeRemoveSelection {
		caret, ok := a.resolveLiveRemoveCaret(q, slot, snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch, th, st)
		if !ok {
			q.settle(slot.seq, false)
			return
		}
		startByte, endByte = caret, caret
	} else if !validByteBoundary(st.Text, startByte) || !validByteBoundary(st.Text, endByte) {
		q.settle(slot.seq, false)
		return
	}
	a.mgr.noteExternal()
	a.handler.SelectText(startByte, endByte)
	a.refreshTextAfterWrite(q.winEpoch)
	q.settle(slot.seq, true)
}

func (a *WindowAdapter) executeSetTextContentsSlot(q *epochWriteQueue, slot *writeSlot, node *platform.AXNode) {
	req := slot.req
	snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch := a.stateSeq, a.winEpoch, a.policyGen, a.pubEpoch
	vh, ok := a.handler.(platform.AXValueHandler)
	if !ok || !canPerformTextWriteMode(node, req, textWriteWholeValue) {
		q.settle(slot.seq, false)
		return
	}
	// Derive knownFocusedFieldID from the validated live node so a staged SetRoot
	// before Update() cannot consult a stale a.focusedFieldID (darwin/win32 parity).
	knownFocused := ""
	if node.Focused && axplan.IsTextFieldLike(node) {
		knownFocused = req.actionNodeID
	}
	if axplan.TargetIsComposing(req.actionNodeID, a.handler, knownFocused) {
		q.settle(slot.seq, false)
		return
	}
	if a.revalidateTextWriteTarget(q, slot, snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch, textWriteWholeValue) == nil {
		q.settle(slot.seq, false)
		return
	}
	a.mgr.noteExternal()
	vh.AXSetValue(req.actionNodeID, req.valueStr)
	a.refreshTextAfterWrite(q.winEpoch)
	q.settle(slot.seq, true)
}

func (a *WindowAdapter) executeEditableTextWriteSlot(q *epochWriteQueue, slot *writeSlot, node *platform.AXNode) {
	req := slot.req
	if req.kind == writeSetTextContents {
		a.executeSetTextContentsSlot(q, slot, node)
		return
	}
	snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch := a.stateSeq, a.winEpoch, a.policyGen, a.pubEpoch
	if !canPerformTextWriteMode(node, req, textWriteLocalEdit) {
		q.settle(slot.seq, false)
		return
	}
	th, ok := a.handler.(platform.AXTextTargetHandler)
	if !ok || !th.AXTextTarget(req.actionNodeID) {
		q.settle(slot.seq, false)
		return
	}
	if a.revalidateTextWriteTarget(q, slot, snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch, textWriteLocalEdit) == nil {
		q.settle(slot.seq, false)
		return
	}
	st, ok := a.handler.TextState()
	if a.revalidateTextWriteTarget(q, slot, snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch, textWriteLocalEdit) == nil {
		q.settle(slot.seq, false)
		return
	}
	if !ok || st.MarkStart >= 0 || st.Text != req.docText {
		q.settle(slot.seq, false)
		return
	}
	if !validByteBoundary(st.Text, req.textStartByte) || !validByteBoundary(st.Text, req.textEndByte) {
		q.settle(slot.seq, false)
		return
	}
	if req.kind == writeDeleteText && req.textStartByte == req.textEndByte {
		q.settle(slot.seq, true)
		return
	}
	a.mgr.noteExternal()
	a.handler.ReplaceText(req.textStartByte, req.textEndByte, req.valueStr)
	a.refreshTextAfterWrite(q.winEpoch)
	q.settle(slot.seq, true)
}

func (a *WindowAdapter) refreshTextAfterWrite(winEpoch uint64) {
	if a.closed || !a.active || a.winEpoch != winEpoch {
		return
	}
	if a.dirty {
		a.Update()
		return
	}
	if len(a.textCache) > 0 {
		a.refreshTextSnapshots()
	}
}

func (a *WindowAdapter) refreshTextSnapshots() {
	if len(a.textCache) == 0 || a.handler == nil {
		return
	}
	_, hasFocused := a.handler.(platform.TextLinesHandler)
	_, hasUnfocused := a.handler.(platform.UnfocusedTextLinesHandler)
	if !hasFocused && !hasUnfocused {
		return
	}
	snap := a.mgr.snapshot.Load()
	if snap == nil {
		return
	}
	ws := snap.windows[a.winEpoch]
	if ws == nil || ws.winID != a.winID || ws.pubEpoch != a.pubEpoch {
		return
	}
	snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch := a.stateSeq, a.winEpoch, a.policyGen, a.pubEpoch
	abort := func() bool {
		return a.publishBarrierChanged(snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch)
	}
	nextCache := make(map[uint64]*fieldTextState, len(a.textCache))
	var changed map[uint64]*pubText
	for id, prev := range a.textCache {
		if abort() {
			return
		}
		focused := prev.input.rawID != "" && prev.input.rawID == a.focusedFieldID
		pt, st, aborted := sampleFieldText(prev.input, focused, prev, a.handler, abort)
		if aborted || abort() {
			return
		}
		nextCache[id] = st
		if pt != prev.pub {
			if changed == nil {
				changed = make(map[uint64]*pubText)
			}
			changed[id] = pt
		}
	}
	if abort() {
		return
	}
	if len(changed) == 0 {
		a.textCache = nextCache
		return
	}
	nextWS := *ws
	nextNodes := maps.Clone(ws.nodes)
	for id, pt := range changed {
		old := nextNodes[id]
		if old == nil {
			continue
		}
		cp := *old
		cp.text = pt
		nextNodes[id] = &cp
	}
	nextWS.nodes = nextNodes
	if a.mgr.commitWindowSnapshot(a.winID, snapPolicyGen, snapWinEpoch, &nextWS) {
		a.textCache = nextCache
		a.stateSeq++
	}
}

package accesskit

import (
	"math"
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/internal/platform"
)

type operation struct {
	target          uint64
	source          *platform.AXNode
	id, name, value string
	anchor, caret   int
	text            string
}

func (m *mapper) action(req actionRequest) (operation, bool) {
	e := m.byID[req.target]
	if e == nil || e.source.ID == "" || (e.node.disabled && req.action != actionFocus) {
		return operation{}, false
	}
	n := e.source
	editing := m.editor.field == req.target && !e.node.readOnly
	text, offset := m.editor.text, m.editor.offset
	if s := req.snapshot; s != nil {
		// IDs are monotonic and never recycled. A still-live ID at or
		// below the watermark names the same element in the old tree.
		if req.target > s.last {
			return operation{}, false
		}
		if s.root != m.byID[rootID].source {
			n = actionNode(s.root, n.ID)
			matcher := sameActionTarget
			if req.action == actionFocus {
				matcher = sameFocusTarget
			}
			if !matcher(n, e.source) {
				return operation{}, false
			}
		}
		editing = editing && s.field == req.target
		text, offset = s.text, s.offset
	}
	op := operation{target: req.target, source: n, id: n.ID, value: req.value}
	switch req.action {
	case actionSetTextSelection:
		if !editing || req.selection == nil {
			return operation{}, false
		}
		anchor, anchorOK := offset(req.selection.anchor)
		caret, caretOK := offset(req.selection.focus)
		if !anchorOK || !caretOK {
			return operation{}, false
		}
		op.name, op.anchor, op.caret, op.text = "select_text", anchor, caret, text
		return op, true
	case actionReplaceSelectedText:
		op.name = "replace_text"
		return op, editing
	case actionSetValue:
		if n.Secure || (isTextInput(n.Role) || m.textFields[req.target] != nil) && !editing || !hasAction(n, "set_value") {
			return operation{}, false
		}
		if req.numeric != nil {
			v := *req.numeric
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return operation{}, false
			}
			op.value = strconv.FormatFloat(v, 'g', -1, 64)
		}
		op.name = "set_value"
		return op, true
	}
	if !slices.Contains(e.node.actions, req.action) {
		return operation{}, false
	}
	switch req.action {
	case actionClick:
		switch {
		case n.HighlightableSuggestion:
			// The macOS adapter also reports changes to a suggestion's
			// selected state as Click. Keep the editor value until accept.
			op.name = "highlight_suggestion"
		case hasAction(n, "select"):
			// AccessKit also sends Click for its platform selection requests.
			// Preserve the direction from the published snapshot while queued.
			if !n.Selected {
				op.name = "select"
			} else if hasAction(n, "deselect") {
				op.name = "deselect"
			}
		case hasAction(n, "toggle"):
			op.name = "toggle"
		default:
			op.name = "press"
		}
	case actionFocus:
		op.name = "focus"
	case actionIncrement:
		op.name = "increment"
	case actionDecrement:
		op.name = "decrement"
	case actionExpand, actionCollapse:
		expand := req.action == actionExpand
		if n.Expanded == nil || *n.Expanded == expand {
			return operation{}, false
		}
		op.name = "collapse"
		if expand {
			op.name = "expand"
		}
	}
	return op, op.name != ""
}

// A later selection or value is allowed. A change to the kind of control
// or the actions it exposes cannot redirect an outstanding request.
func sameActionIdentity(a, b *platform.AXNode) bool {
	return a != nil && b != nil && a.Disabled == b.Disabled &&
		a.ID == b.ID &&
		a.Role == b.Role &&
		a.ReadOnly == b.ReadOnly &&
		a.Busy == b.Busy &&
		a.Secure == b.Secure &&
		a.Editable == b.Editable &&
		a.Modal == b.Modal &&
		a.Multiline == b.Multiline &&
		a.HighlightableSuggestion == b.HighlightableSuggestion &&
		slices.Equal(a.Actions, b.Actions)
}

func sameActionTarget(a, b *platform.AXNode) bool {
	return sameActionIdentity(a, b) && !a.Disabled
}

func sameFocusTarget(a, b *platform.AXNode) bool {
	return sameActionIdentity(a, b) && hasAction(a, "focus")
}

func sameTargetForAction(action string, a, b *platform.AXNode) bool {
	if action == "focus" {
		return sameFocusTarget(a, b)
	}
	return sameActionTarget(a, b)
}

func (m *mapper) liveAction(op operation, root *platform.AXNode, handler platform.Handler) bool {
	e := m.byID[op.target]
	if e == nil || !sameTargetForAction(op.name, op.source, e.source) {
		return false
	}
	// A new UI tree can be staged before its native update runs.
	if root != m.byID[rootID].source && !sameTargetForAction(op.name, op.source, actionNode(root, op.id)) {
		return false
	}
	textValue := op.name == "set_value" && (isTextInput(op.source.Role) || m.textFields[op.target] != nil)
	if textValue || op.name == "select_text" || op.name == "replace_text" {
		target, ok := handler.(platform.AXTextTargetHandler)
		return ok && m.editor.field == op.target && target.AXTextTarget(op.id)
	}
	return true
}

//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

type ifaceMask uint16

const (
	ifaceAccessible ifaceMask = 1 << iota
	ifaceComponent
	ifaceAction
	ifaceValue
	ifaceSelection
	ifaceTable
	ifaceTableCell
	ifaceText
	ifaceEditableText
)

func (m ifaceMask) has(bit ifaceMask) bool {
	return m&bit != 0
}

func (m ifaceMask) names() []string {
	out := make([]string, 0, 9)
	out = append(out, accessibleIface, componentIface)
	if m.has(ifaceAction) {
		out = append(out, actionIface)
	}
	if m.has(ifaceValue) {
		out = append(out, valueIface)
	}
	if m.has(ifaceSelection) {
		out = append(out, selectionIface)
	}
	if m.has(ifaceTable) {
		out = append(out, tableIface)
	}
	if m.has(ifaceTableCell) {
		out = append(out, tableCellIface)
	}
	if m.has(ifaceText) {
		out = append(out, textIface)
	}
	if m.has(ifaceEditableText) {
		out = append(out, editableTextIface)
	}
	return out
}

type actionEntry struct {
	name       string
	actionName string
}

// actionInfo encodes one element of Action.GetActions()'s a(sss) return tuple
// strictly in AT-SPI2 order: (LocalizedName, Description, KeyBinding).
type actionInfo struct {
	LocalizedName string
	Description   string
	KeyBinding    string
}

type pubValue struct {
	current  float64
	min      float64
	max      float64
	text     string
	writable bool
}

// actionFingerprint captures all fields checked by axplan.SameActionTarget
// plus Disabled so UI-thread write validation rejects TOCTOU drifts.
type actionFingerprint struct {
	disabled                bool
	id                      string
	role                    string
	readOnly                bool
	busy                    bool
	secure                  bool
	editable                bool
	modal                   bool
	multiline               bool
	highlightableSuggestion bool
	actions                 []string
}

func captureFingerprint(n *platform.AXNode) actionFingerprint {
	return actionFingerprint{
		disabled:                n.Disabled,
		id:                      n.ID,
		role:                    n.Role,
		readOnly:                n.ReadOnly,
		busy:                    n.Busy,
		secure:                  n.Secure,
		editable:                n.Editable,
		modal:                   n.Modal,
		multiline:               n.Multiline,
		highlightableSuggestion: n.HighlightableSuggestion,
		actions:                 slices.Clone(n.Actions),
	}
}

func (fp actionFingerprint) matchesIdentityFields(n *platform.AXNode) bool {
	if n == nil || fp.disabled != n.Disabled {
		return false
	}
	return fp.id == n.ID &&
		fp.role == n.Role &&
		fp.readOnly == n.ReadOnly &&
		fp.busy == n.Busy &&
		fp.secure == n.Secure &&
		fp.editable == n.Editable &&
		fp.modal == n.Modal &&
		fp.multiline == n.Multiline &&
		fp.highlightableSuggestion == n.HighlightableSuggestion
}

func (fp actionFingerprint) matchesIdentity(n *platform.AXNode) bool {
	return !fp.disabled && fp.matchesIdentityFields(n)
}

func (fp actionFingerprint) matches(n *platform.AXNode) bool {
	return fp.matchesIdentity(n) && slices.Equal(fp.actions, n.Actions)
}

func (fp actionFingerprint) matchesFocus(n *platform.AXNode) bool {
	return fp.matchesIdentityFields(n) && slices.Equal(fp.actions, n.Actions) && axplan.HasAction(n, "focus")
}

func buildActions(n *platform.AXNode) []actionEntry {
	if n == nil || n.Disabled {
		return nil
	}
	var entries []actionEntry
	if n.HighlightableSuggestion {
		entries = append(entries, actionEntry{name: "click", actionName: "highlight_suggestion"})
	} else {
		if axplan.HasAction(n, "press") {
			entries = append(entries, actionEntry{name: "click", actionName: "press"})
		}
		if axplan.HasAction(n, "toggle") {
			entries = append(entries, actionEntry{name: "toggle", actionName: "toggle"})
		}
		if !n.Selected && axplan.HasAction(n, "select") {
			entries = append(entries, actionEntry{name: "select", actionName: "select"})
		}
		if n.Selected && axplan.HasAction(n, "deselect") {
			entries = append(entries, actionEntry{name: "deselect", actionName: "deselect"})
		}
	}
	if axplan.HasAction(n, "increment") {
		entries = append(entries, actionEntry{name: "increment", actionName: "increment"})
	}
	if axplan.HasAction(n, "decrement") {
		entries = append(entries, actionEntry{name: "decrement", actionName: "decrement"})
	}
	if n.Expanded != nil && (axplan.HasAction(n, "expand") || axplan.HasAction(n, "collapse")) {
		entries = append(entries,
			actionEntry{name: "expand", actionName: "expand"},
			actionEntry{name: "collapse", actionName: "collapse"},
		)
	}
	return entries
}

func isActionValidNow(n *platform.AXNode, actionName string) bool {
	if n == nil || n.Disabled {
		return false
	}
	switch actionName {
	case "highlight_suggestion":
		return n.HighlightableSuggestion
	case "select":
		return !n.Selected && axplan.HasAction(n, "select")
	case "deselect":
		return n.Selected && axplan.HasAction(n, "deselect")
	case "press", "toggle", "increment", "decrement":
		return axplan.HasAction(n, actionName)
	case "expand":
		return n.Expanded != nil && !*n.Expanded && (axplan.HasAction(n, "expand") || axplan.HasAction(n, "collapse"))
	case "collapse":
		return n.Expanded != nil && *n.Expanded && (axplan.HasAction(n, "expand") || axplan.HasAction(n, "collapse"))
	default:
		return false
	}
}

func exposesValueInterface(n *platform.AXNode) bool {
	if n == nil {
		return false
	}
	switch n.Role {
	case "slider", "spinbutton", "progressbar":
		return true
	case "separator":
		return axplan.IsRangedControl(n)
	default:
		return false
	}
}

func finiteOrZero(p *float64) float64 {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return 0
	}
	return *p
}

func buildValue(n *platform.AXNode, actionNodeID string) (pubValue, bool) {
	if !exposesValueInterface(n) {
		return pubValue{}, false
	}
	v := pubValue{
		min:      finiteOrZero(n.Min),
		max:      finiteOrZero(n.Max),
		writable: axplan.CanAXSetValue(n) && axplan.IsRangedControl(n) && actionNodeID != "",
	}
	if !n.Secure {
		if cur, ok := axplan.ParseFiniteNumber(n.Value); ok {
			v.current = cur
		}
		if n.ValueText != "" {
			v.text = sanitizeText(n.ValueText)
		} else {
			v.text = sanitizeText(n.Value)
		}
	}
	return v, true
}

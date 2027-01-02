package axplan

import (
	"math"
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/internal/platform"
)

func isFinite64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// HasAction reports whether n advertises action.
func HasAction(n *platform.AXNode, action string) bool {
	return n != nil && action != "" && slices.Contains(n.Actions, action)
}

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

// SameActionTarget reports whether a and b still identify the same enabled
// control target across asynchronous accessibility action dispatch (TOCTOU guard).
func SameActionTarget(a, b *platform.AXNode) bool {
	return sameActionIdentity(a, b) && !a.Disabled
}

// SameFocusTarget reports whether a and b still identify the same focusable
// target across asynchronous accessibility focus dispatch (TOCTOU guard).
// Semantically disabled nodes remain eligible when they still advertise "focus".
func SameFocusTarget(a, b *platform.AXNode) bool {
	return sameActionIdentity(a, b) && HasAction(a, "focus")
}

// IsInteractiveList reports whether a non-table list exposes interactive listbox
// semantics using only static traits. Dynamic Selected state is intentionally
// excluded so selection changes never cause list/listbox role churn.
func IsInteractiveList(n *platform.AXNode) bool {
	if n == nil {
		return false
	}
	if n.Multiselectable {
		return true
	}
	for _, c := range n.Children {
		if c == nil || c.Role != "row" {
			continue
		}
		if c.HighlightableSuggestion || HasAction(c, "select") || HasAction(c, "deselect") || HasAction(c, "press") {
			return true
		}
	}
	return false
}

// EffectiveLive resolves n's effective ARIA live mode, honoring explicit Live
// values (including "off" -> "") and applying role defaults only when Live is empty.
func EffectiveLive(n *platform.AXNode) string {
	if n == nil {
		return ""
	}
	switch n.Live {
	case "off":
		return ""
	case "polite", "assertive":
		return n.Live
	case "":
		switch n.Role {
		case "status":
			return "polite"
		case "alert":
			return "assertive"
		default:
			return ""
		}
	default:
		return ""
	}
}

// NormalizeChecked normalizes tri-state checked values for binary roles
// (switch, radio, menuitemradio) by mapping mixed (2) to unchecked (0).
// Values outside [-1, 2] normalize to -1 (not checkable).
func NormalizeChecked(role string, checked int8) int8 {
	if checked < 0 || checked > 2 {
		return -1
	}
	if checked == 2 && (role == "switch" || role == "radio" || role == "menuitemradio") {
		return 0
	}
	return checked
}

// IsRangedControl reports whether n carries finite Min and Max bounds with *Min <= *Max.
func IsRangedControl(n *platform.AXNode) bool {
	return n != nil && n.Min != nil && n.Max != nil &&
		isFinite64(*n.Min) && isFinite64(*n.Max) && *n.Min <= *n.Max
}

// IsTextFieldLike reports whether n behaves as a text-input control: textfield,
// searchbox, or editable combobox (excluding non-editable selects, dates, colors, and numbers).
func IsTextFieldLike(n *platform.AXNode) bool {
	if n == nil {
		return false
	}
	return n.Role == "textfield" || n.Role == "searchbox" || (n.Role == "combobox" && n.Editable)
}

// IsDerivedReadOnly reports whether n is explicitly ReadOnly or is a value-entry
// role lacking "set_value". It intentionally never returns true solely due to Secure.
func IsDerivedReadOnly(n *platform.AXNode) bool {
	if n == nil {
		return false
	}
	if n.ReadOnly {
		return true
	}
	switch n.Role {
	case "textfield", "searchbox", "spinbutton", "datefield", "timefield", "colorwell", "daterangefield":
		return !HasAction(n, "set_value")
	case "combobox":
		return n.Editable && !HasAction(n, "set_value")
	default:
		return false
	}
}

// CanAXSetValue reports whether n may accept whole-value writes via AXValueHandler.AXSetValue.
// It intentionally does not require focus; callers also guard active IME composition with
// TargetIsComposing. Secure fields are rejected for defense in depth without marking them read-only.
func CanAXSetValue(n *platform.AXNode) bool {
	return n != nil && !n.Disabled && !n.Busy && !IsDerivedReadOnly(n) && !n.Secure && HasAction(n, "set_value")
}

// TargetIsComposing reports whether targetID is currently the focused text input
// with an active IME composition (MarkStart >= 0). When h implements
// TextInputFocusHandler, it is authoritative; otherwise knownFocusedFieldID is used.
func TargetIsComposing(targetID string, h platform.Handler, knownFocusedFieldID string) bool {
	if targetID == "" || h == nil {
		return false
	}
	focused := knownFocusedFieldID == targetID
	if fh, ok := h.(platform.TextInputFocusHandler); ok {
		focused = fh.TextInputFocused(targetID)
	}
	if !focused {
		return false
	}
	st, ok := h.TextState()
	return ok && st.MarkStart >= 0
}

// ParseFiniteNumber parses raw as a finite float64, rejecting empty strings,
// invalid syntax, NaN, and +/-Inf.
func ParseFiniteNumber(raw string) (float64, bool) {
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || !isFinite64(v) {
		return 0, false
	}
	return v, true
}

// hasExplicitContainerSemantics reports whether a non-nil container carries
// explicit accessibility semantics that must be preserved instead of eliding it
// as an anonymous layout shell. Multiselectable is excluded because it
// propagates to the owning collection rather than making a wrapper semantic on
// its own.
func hasExplicitContainerSemantics(n *platform.AXNode) bool {
	if n.Label != "" || n.Description != "" || n.Count != nil {
		return true
	}
	if (n.LabelFromRelation && len(n.LabelledByIDs) > 0) ||
		(n.DescFromRelation && len(n.DescribedByIDs) > 0) {
		return true
	}
	if n.Focused || n.ActiveDescendantID != "" {
		return true
	}
	if n.Live != "" || n.LiveAtomic {
		return true
	}
	if (!n.Disabled && len(n.Actions) > 0) || HasAction(n, "focus") {
		return true
	}
	if n.Modal || n.Busy || n.Invalid {
		return true
	}
	return n.Expanded != nil || n.HasPopup != "" || n.Selected || NormalizeChecked(n.Role, n.Checked) >= 0
}

// IsAnonymousLayoutGroup reports whether n is a pure anonymous layout group
// without scroller behavior or explicit container semantics.
func IsAnonymousLayoutGroup(n *platform.AXNode) bool {
	return n != nil && n.Role == "group" && !n.Scroller && !hasExplicitContainerSemantics(n)
}

// IsNeutralTableWrapper reports whether n is a pure layout wrapper inside a
// table container (role group, rowgroup, or scrollarea) without explicit
// container semantics. Scroller is exempted only for scrollarea so scrolling
// group and rowgroup containers are retained.
func IsNeutralTableWrapper(n *platform.AXNode) bool {
	if n == nil {
		return false
	}
	switch n.Role {
	case "group", "rowgroup":
		if n.Scroller {
			return false
		}
	case "scrollarea":
	default:
		return false
	}
	return !hasExplicitContainerSemantics(n)
}

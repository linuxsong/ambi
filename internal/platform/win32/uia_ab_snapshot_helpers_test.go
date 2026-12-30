package win32

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// uiaABSnapshot captures the normalized UIA3 state collected by the same MTA
// CUIAutomation8 client across both the native UIA and AccessKit backends.
type uiaABSnapshot struct {
	Backend string            `json:"backend"`
	Root    uiaABNode         `json:"root"`
	Actions uiaABActionResult `json:"actions"`
}

type uiaABNode struct {
	Path                string      `json:"path"`
	ControlType         int32       `json:"control_type"`
	Name                string      `json:"name"`
	AutomationID        string      `json:"automation_id,omitempty"`
	AriaRole            string      `json:"aria_role,omitempty"`
	AriaProperties      string      `json:"aria_properties,omitempty"`
	Enabled             bool        `json:"enabled"`
	Focusable           bool        `json:"focusable"`
	Focused             bool        `json:"focused"`
	Offscreen           bool        `json:"offscreen"`
	Password            bool        `json:"password"`
	RelBounds           [4]int32    `json:"rel_bounds"`
	HasValue            bool        `json:"has_value,omitempty"`
	Value               string      `json:"value,omitempty"`
	ReadOnly            bool        `json:"read_only,omitempty"`
	HasToggle           bool        `json:"has_toggle,omitempty"`
	ToggleState         int32       `json:"toggle_state,omitempty"`
	HasSelection        bool        `json:"has_selection,omitempty"`
	CanSelectMultiple   bool        `json:"can_select_multiple,omitempty"`
	HasSelectionItem    bool        `json:"has_selection_item,omitempty"`
	IsSelected          bool        `json:"is_selected,omitempty"`
	HasExpandCollapse   bool        `json:"has_expand_collapse,omitempty"`
	ExpandCollapseState int32       `json:"expand_collapse_state,omitempty"`
	HasRange            bool        `json:"has_range,omitempty"`
	RangeValue          float64     `json:"range_value,omitempty"`
	RangeMin            float64     `json:"range_min,omitempty"`
	RangeMax            float64     `json:"range_max,omitempty"`
	HasGrid             bool        `json:"has_grid,omitempty"`
	RowCount            int32       `json:"row_count,omitempty"`
	ColCount            int32       `json:"col_count,omitempty"`
	HasTable            bool        `json:"has_table,omitempty"`
	ColumnHeaderCount   int         `json:"column_header_count,omitempty"`
	HasWindow           bool        `json:"has_window,omitempty"`
	WindowVisualState   int32       `json:"window_visual_state,omitempty"`
	HasText             bool        `json:"has_text,omitempty"`
	Text                string      `json:"text,omitempty"`
	HasLiveSetting      bool        `json:"has_live_setting,omitempty"`
	LiveSetting         int32       `json:"live_setting,omitempty"`
	HasHeadingLevel     bool        `json:"has_heading_level,omitempty"`
	HeadingLevel        int32       `json:"heading_level,omitempty"`
	HasLevel            bool        `json:"has_level,omitempty"`
	Level               int32       `json:"level,omitempty"`
	HasPosInSet         bool        `json:"has_pos_in_set,omitempty"`
	PosInSet            int32       `json:"pos_in_set,omitempty"`
	HasSizeOfSet        bool        `json:"has_size_of_set,omitempty"`
	SizeOfSet           int32       `json:"size_of_set,omitempty"`
	HasLandmarkType     bool        `json:"has_landmark_type,omitempty"`
	LandmarkType        int32       `json:"landmark_type,omitempty"`
	HasIsDialog         bool        `json:"has_is_dialog,omitempty"`
	IsDialog            bool        `json:"is_dialog,omitempty"`
	Children            []uiaABNode `json:"children,omitempty"`
}

type uiaABAnnounceObs struct {
	Channel    string `json:"channel"`
	Kind       int32  `json:"kind,omitempty"`
	Processing int32  `json:"processing,omitempty"`
	ActivityID string `json:"activity_id,omitempty"`
	Message    string `json:"message"`
}

type uiaABActionResult struct {
	InvokeClicks            int                `json:"invoke_clicks"`
	ToggleAfter             int32              `json:"toggle_after"`
	NotesAfterSetValue      string             `json:"notes_after_set_value"`
	SliderAfterSetValue     float64            `json:"slider_after_set_value"`
	ExpandedAfter           bool               `json:"expanded_after"`
	SelectedOption          string             `json:"selected_option"`
	PasswordSetValueBlocked bool               `json:"password_set_value_blocked"`
	PasswordFindPlainFound  bool               `json:"password_find_plain_found"`
	TextDocument            string             `json:"text_document"`
	TextSelection           string             `json:"text_selection"`
	TextWord                string             `json:"text_word"`
	TextLine                string             `json:"text_line"`
	TextFindHit             string             `json:"text_find_hit"`
	TextRectNonEmpty        bool               `json:"text_rect_non_empty"`
	TextCaretActive         bool               `json:"text_caret_active"`
	TextAfterSelect         string             `json:"text_after_select"`
	Announcements           []uiaABAnnounceObs `json:"announcements,omitempty"`
}

// uiaABAllowlistEntry documents one exact (Key, Field) difference between the
// AccessKit baseline and native UIA. Global field-only ignores are forbidden.
// When WantNative is non-empty, only that exact native value is allowlisted.
type uiaABAllowlistEntry struct {
	Key        string
	Field      string
	WantNative string
	Reason     string
}

type uiaABDiff struct {
	Key      string
	Field    string
	Baseline string
	Native   string
	Reason   string
}

type uiaABDiffReport struct {
	Mismatches      []uiaABDiff
	Allowlisted     []uiaABDiff
	UnusedAllowlist []uiaABAllowlistEntry
}

func (r uiaABDiffReport) ok() bool {
	return len(r.Mismatches) == 0
}

func (r uiaABDiffReport) format() string {
	var b strings.Builder
	for _, d := range r.Mismatches {
		fmt.Fprintf(&b, "MISMATCH key=%s field=%s baseline=%s native=%s\n", d.Key, d.Field, d.Baseline, d.Native)
	}
	for _, d := range r.Allowlisted {
		fmt.Fprintf(&b, "ALLOWLISTED key=%s field=%s baseline=%s native=%s reason=%s\n", d.Key, d.Field, d.Baseline, d.Native, d.Reason)
	}
	for _, u := range r.UnusedAllowlist {
		fmt.Fprintf(&b, "UNUSED_ALLOWLIST key=%s field=%s reason=%s\n", u.Key, u.Field, u.Reason)
	}
	return b.String()
}

type uiaABDiffer struct {
	allow map[uiaABAllowKey]uiaABAllowlistEntry
	used  map[uiaABAllowKey]bool
	rep   uiaABDiffReport
}

type uiaABAllowKey struct {
	key   string
	field string
}

func uiaNodeMatchKey(n uiaABNode) string {
	if n.AutomationID != "" {
		return "id:" + n.AutomationID
	}
	return fmt.Sprintf("ct:%d:name:%s", n.ControlType, n.Name)
}

func uiaNodeBoundsClose(a, b [4]int32) bool {
	for i := range 4 {
		diff := int(a[i]) - int(b[i])
		if diff < -2 || diff > 2 {
			return false
		}
	}
	return true
}

func uiaFloatClose(a, b float64) bool {
	if math.IsNaN(a) || math.IsNaN(b) {
		return math.IsNaN(a) && math.IsNaN(b)
	}
	return math.Abs(a-b) <= 0.5
}

func (d *uiaABDiffer) record(key, field, baseVal, nativeVal string) {
	ak := uiaABAllowKey{key: key, field: field}
	if entry, ok := d.allow[ak]; ok && entry.Reason != "" && (entry.WantNative == "" || entry.WantNative == nativeVal) {
		d.used[ak] = true
		d.rep.Allowlisted = append(d.rep.Allowlisted, uiaABDiff{
			Key:      key,
			Field:    field,
			Baseline: baseVal,
			Native:   nativeVal,
			Reason:   entry.Reason,
		})
		return
	}
	d.rep.Mismatches = append(d.rep.Mismatches, uiaABDiff{
		Key:      key,
		Field:    field,
		Baseline: baseVal,
		Native:   nativeVal,
	})
}

func uiaCmpVal[T comparable](d *uiaABDiffer, key, field string, a, b T) {
	if a != b {
		d.record(key, field, fmt.Sprintf("%v", a), fmt.Sprintf("%v", b))
	}
}

func uiaCmpOpt[T comparable](d *uiaABDiffer, key, field string, aHas bool, aVal T, bHas bool, bVal T) {
	if aHas == bHas && (!aHas || aVal == bVal) {
		return
	}
	d.record(key, field, formatOpt(aHas, aVal), formatOpt(bHas, bVal))
}

func formatOpt[T any](present bool, val T) string {
	if !present {
		return "<absent>"
	}
	return fmt.Sprintf("%v", val)
}

func (d *uiaABDiffer) compareNodeScalars(key string, base, native uiaABNode) {
	uiaCmpVal(d, key, "control_type", base.ControlType, native.ControlType)
	uiaCmpVal(d, key, "name", base.Name, native.Name)
	uiaCmpVal(d, key, "automation_id", base.AutomationID, native.AutomationID)
	uiaCmpVal(d, key, "aria_role", base.AriaRole, native.AriaRole)
	uiaCmpVal(d, key, "aria_properties", base.AriaProperties, native.AriaProperties)
	uiaCmpVal(d, key, "enabled", base.Enabled, native.Enabled)
	uiaCmpVal(d, key, "focusable", base.Focusable, native.Focusable)
	uiaCmpVal(d, key, "focused", base.Focused, native.Focused)
	uiaCmpVal(d, key, "offscreen", base.Offscreen, native.Offscreen)
	uiaCmpVal(d, key, "password", base.Password, native.Password)
	if !uiaNodeBoundsClose(base.RelBounds, native.RelBounds) {
		d.record(key, "rel_bounds", fmt.Sprintf("%v", base.RelBounds), fmt.Sprintf("%v", native.RelBounds))
	}
}

func (d *uiaABDiffer) compareNodePatterns(key string, base, native uiaABNode) {
	uiaCmpVal(d, key, "has_value", base.HasValue, native.HasValue)
	if base.HasValue && native.HasValue {
		uiaCmpVal(d, key, "value", base.Value, native.Value)
		uiaCmpVal(d, key, "read_only", base.ReadOnly, native.ReadOnly)
	}
	uiaCmpOpt(d, key, "toggle", base.HasToggle, base.ToggleState, native.HasToggle, native.ToggleState)
	uiaCmpOpt(d, key, "selection", base.HasSelection, base.CanSelectMultiple, native.HasSelection, native.CanSelectMultiple)
	uiaCmpOpt(d, key, "selection_item", base.HasSelectionItem, base.IsSelected, native.HasSelectionItem, native.IsSelected)
	uiaCmpOpt(d, key, "expand_collapse", base.HasExpandCollapse, base.ExpandCollapseState, native.HasExpandCollapse, native.ExpandCollapseState)
	if base.HasRange != native.HasRange || (base.HasRange &&
		(!uiaFloatClose(base.RangeValue, native.RangeValue) || !uiaFloatClose(base.RangeMin, native.RangeMin) || !uiaFloatClose(base.RangeMax, native.RangeMax))) {
		d.record(key, "range",
			fmt.Sprintf("(%v:%.2f[%.2f..%.2f])", base.HasRange, base.RangeValue, base.RangeMin, base.RangeMax),
			fmt.Sprintf("(%v:%.2f[%.2f..%.2f])", native.HasRange, native.RangeValue, native.RangeMin, native.RangeMax))
	}
	if base.HasGrid != native.HasGrid || (base.HasGrid && (base.RowCount != native.RowCount || base.ColCount != native.ColCount)) {
		d.record(key, "grid",
			fmt.Sprintf("(%v:%dx%d)", base.HasGrid, base.RowCount, base.ColCount),
			fmt.Sprintf("(%v:%dx%d)", native.HasGrid, native.RowCount, native.ColCount))
	}
	uiaCmpOpt(d, key, "table_col_headers", base.HasTable, int32(base.ColumnHeaderCount), native.HasTable, int32(native.ColumnHeaderCount))
	uiaCmpOpt(d, key, "window_visual_state", base.HasWindow, base.WindowVisualState, native.HasWindow, native.WindowVisualState)
	if base.HasText != native.HasText || (base.HasText && base.Text != native.Text) {
		d.record(key, "text", formatOpt(base.HasText, base.Text), formatOpt(native.HasText, native.Text))
	}
	uiaCmpOpt(d, key, "live_setting", base.HasLiveSetting, base.LiveSetting, native.HasLiveSetting, native.LiveSetting)
	uiaCmpOpt(d, key, "heading_level", base.HasHeadingLevel, base.HeadingLevel, native.HasHeadingLevel, native.HeadingLevel)
	uiaCmpOpt(d, key, "level", base.HasLevel, base.Level, native.HasLevel, native.Level)
	uiaCmpOpt(d, key, "position_in_set", base.HasPosInSet, base.PosInSet, native.HasPosInSet, native.PosInSet)
	uiaCmpOpt(d, key, "size_of_set", base.HasSizeOfSet, base.SizeOfSet, native.HasSizeOfSet, native.SizeOfSet)
	uiaCmpOpt(d, key, "landmark_type", base.HasLandmarkType, base.LandmarkType, native.HasLandmarkType, native.LandmarkType)
	uiaCmpOpt(d, key, "is_dialog", base.HasIsDialog, base.IsDialog, native.HasIsDialog, native.IsDialog)
}

func (d *uiaABDiffer) compareNode(base, native uiaABNode) {
	key := uiaNodeMatchKey(base)
	if native.AutomationID != "" {
		key = uiaNodeMatchKey(native)
	}
	d.compareNodeScalars(key, base, native)
	d.compareNodePatterns(key, base, native)
	d.compareChildren(key, base.Children, native.Children)
}

func (d *uiaABDiffer) compareChildren(parentKey string, baseKids, nativeKids []uiaABNode) {
	baseUsed := make([]bool, len(baseKids))
	nativeUsed := make([]bool, len(nativeKids))
	pairedNI := make([]int, len(baseKids))
	for i := range pairedNI {
		pairedNI[i] = -1
	}
	pair := func(match func(a, b uiaABNode) bool) {
		for bi := range baseKids {
			if baseUsed[bi] {
				continue
			}
			for ni := range nativeKids {
				if nativeUsed[ni] {
					continue
				}
				if match(baseKids[bi], nativeKids[ni]) {
					baseUsed[bi] = true
					nativeUsed[ni] = true
					pairedNI[bi] = ni
					d.compareNode(baseKids[bi], nativeKids[ni])
					break
				}
			}
		}
	}
	// Match by shared non-empty AutomationID first, then (ControlType, Name),
	// then non-empty Name (pairing items like AccessKit columnheader DataItem vs HeaderItem).
	pair(func(a, b uiaABNode) bool {
		return a.AutomationID != "" && a.AutomationID == b.AutomationID
	})
	pair(func(a, b uiaABNode) bool {
		return a.ControlType == b.ControlType && a.Name == b.Name
	})
	pair(func(a, b uiaABNode) bool {
		return a.Name != "" && a.Name == b.Name
	})
	prevNI := -1
	for bi, ni := range pairedNI {
		if ni < 0 {
			continue
		}
		if ni <= prevNI {
			d.record(parentKey+"/"+uiaNodeMatchKey(nativeKids[ni]), "child_order",
				fmt.Sprintf("base_idx=%d(prev_native=%d)", bi, prevNI),
				fmt.Sprintf("native_idx=%d", ni))
		} else {
			prevNI = ni
		}
	}
	for bi := range baseKids {
		if !baseUsed[bi] {
			d.record(parentKey+"/"+uiaNodeMatchKey(baseKids[bi]), "child_presence", "present", "missing")
		}
	}
	for ni := range nativeKids {
		if !nativeUsed[ni] {
			d.record(parentKey+"/"+uiaNodeMatchKey(nativeKids[ni]), "child_presence", "missing", "present")
		}
	}
}

func (d *uiaABDiffer) compareActions(base, native uiaABActionResult) {
	const key = "actions"
	uiaCmpVal(d, key, "invoke_clicks", base.InvokeClicks, native.InvokeClicks)
	uiaCmpVal(d, key, "toggle_after", base.ToggleAfter, native.ToggleAfter)
	uiaCmpVal(d, key, "notes_after_set_value", base.NotesAfterSetValue, native.NotesAfterSetValue)
	if !uiaFloatClose(base.SliderAfterSetValue, native.SliderAfterSetValue) {
		d.record(key, "slider_after_set_value", fmt.Sprintf("%.2f", base.SliderAfterSetValue), fmt.Sprintf("%.2f", native.SliderAfterSetValue))
	}
	uiaCmpVal(d, key, "expanded_after", base.ExpandedAfter, native.ExpandedAfter)
	uiaCmpVal(d, key, "selected_option", base.SelectedOption, native.SelectedOption)
	uiaCmpVal(d, key, "password_set_value_blocked", base.PasswordSetValueBlocked, native.PasswordSetValueBlocked)
	uiaCmpVal(d, key, "password_find_plain_found", base.PasswordFindPlainFound, native.PasswordFindPlainFound)
	uiaCmpVal(d, key, "text_document", base.TextDocument, native.TextDocument)
	uiaCmpVal(d, key, "text_selection", base.TextSelection, native.TextSelection)
	uiaCmpVal(d, key, "text_word", base.TextWord, native.TextWord)
	uiaCmpVal(d, key, "text_line", base.TextLine, native.TextLine)
	uiaCmpVal(d, key, "text_find_hit", base.TextFindHit, native.TextFindHit)
	uiaCmpVal(d, key, "text_rect_non_empty", base.TextRectNonEmpty, native.TextRectNonEmpty)
	uiaCmpVal(d, key, "text_caret_active", base.TextCaretActive, native.TextCaretActive)
	uiaCmpVal(d, key, "text_after_select", base.TextAfterSelect, native.TextAfterSelect)
	if !slices.Equal(base.Announcements, native.Announcements) {
		d.record(key, "announcements", fmt.Sprintf("%+v", base.Announcements), fmt.Sprintf("%+v", native.Announcements))
	}
}

func uiaDiffABSnapshots(baseline, native uiaABSnapshot, allowlist []uiaABAllowlistEntry) uiaABDiffReport {
	d := uiaABDiffer{
		allow: make(map[uiaABAllowKey]uiaABAllowlistEntry, len(allowlist)),
		used:  make(map[uiaABAllowKey]bool, len(allowlist)),
	}
	for _, entry := range allowlist {
		d.allow[uiaABAllowKey{key: entry.Key, field: entry.Field}] = entry
	}
	d.compareNode(baseline.Root, native.Root)
	d.compareActions(baseline.Actions, native.Actions)
	for _, entry := range allowlist {
		ak := uiaABAllowKey{key: entry.Key, field: entry.Field}
		if !d.used[ak] {
			d.rep.UnusedAllowlist = append(d.rep.UnusedAllowlist, entry)
		}
	}
	return d.rep
}

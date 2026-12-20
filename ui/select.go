package ui

import (
	"maps"
	"slices"
	"strconv"
	"strings"
)

// RoleComboBox is the semantic role of Select.
const RoleComboBox Role = "combobox"

const (
	defaultSelectPopupMaxHeight float32 = 280
	defaultSelectRowHeight      float32 = 28
	maxAgentSelectOptions               = 200
	selectFilterIndexThreshold          = 32
)

// OptionState describes a Select option or an editable field suggestion.
type OptionState struct {
	// Selected reports whether the option is the Select's current value.
	// It is always false for Combobox and SearchField suggestions.
	Selected bool
	// Highlighted reports whether the keyboard highlight is on this option.
	// The Select trigger's content is never highlighted.
	Highlighted bool
	// Disabled reports whether the option is non-interactive.
	Disabled bool
	// Query is the active trimmed search query for custom match highlighting.
	Query string
}

// selectExtra holds low-frequency configuration for SelectElement[T] so the
// hot element struct stays compact (<= 600 B) with zero extra allocations when
// advanced options are unused.
type selectExtra[T any] struct {
	sections       func(T, int) bool
	optionDisabled func(T, int) bool
	optionContent  func(*Cx, T, OptionState) Element
	valueContent   func(*Cx, []T) Element
	match          func(T, string) bool
	onSearchChange func(*Cx, string)
	placeholder    string
	emptyContent   Element
	popupMaxHeight float32
	popupMinWidth  float32
	estRowHeight   float32
}

// SelectElement is a generic virtualized dropdown choosing a single item from
// a ListModel[T]. Create it with Select() or SelectStrings().
type SelectElement[T any] struct {
	base
	model       ListModel[T]
	labelFn     func(T) string
	selectedKey string
	onSelect    func(*Cx, string, T)
	extra       *selectExtra[T]
	searchable  bool
	clearable   bool
	loading     bool
}

func (*SelectElement[T]) isElement() {}

func (s *SelectElement[T]) ensureExtra() *selectExtra[T] {
	if s.extra == nil {
		s.extra = &selectExtra[T]{}
	}
	return s.extra
}

func (s *SelectElement[T]) selectID() string { return s.id }

// Select returns a generic virtualized dropdown backed by model. label converts
// an item to its display text, semantic value, and default search/typeahead
// string. Selection is controlled via SelectedKey and OnSelect; the element
// does not mutate external state by itself.
// Its default minimum width is 80. Set Width to override it or MinWidth(0) to
// let the parent size it below that minimum.
func Select[T any](id string, model ListModel[T], label func(T) string) *SelectElement[T] {
	el := &SelectElement[T]{model: model, labelFn: label}
	el.id = id
	return el
}

// SelectStrings returns a SelectElement[string] backed by options using each
// option string as its logical key (duplicate or empty entries receive
// collision-free internal keys).
func SelectStrings(id string, options []string) *SelectElement[string] {
	el := &SelectElement[string]{
		model:   newStringListModel(options),
		labelFn: identityString,
	}
	el.id = id
	return el
}

func identityString(s string) string { return s }

// SelectedKey sets the logical key of the currently selected option ("" for none).
func (s *SelectElement[T]) SelectedKey(key string) *SelectElement[T] {
	s.selectedKey = key
	return s
}

// OnSelect runs fn with the chosen option's logical key and item. When cleared
// via Clearable or Agent set_value(""), fn receives "" and the zero value of T.
func (s *SelectElement[T]) OnSelect(fn func(cx *Cx, key string, item T)) *SelectElement[T] {
	s.onSelect = fn
	return s
}

// Sections marks items for which isHeader(item, index) returns true as
// non-selectable section headers. Navigation, typeahead, selection, and option
// counts exclude headers. When filtering matches no items under a header, that
// header is hidden automatically.
func (s *SelectElement[T]) Sections(isHeader func(item T, index int) bool) *SelectElement[T] {
	if isHeader == nil && s.extra == nil {
		return s
	}
	s.ensureExtra().sections = isHeader
	return s
}

// OptionDisabled marks items for which fn(item, index) returns true as
// non-interactive options skipped by keyboard navigation and typeahead.
func (s *SelectElement[T]) OptionDisabled(fn func(item T, index int) bool) *SelectElement[T] {
	if fn == nil && s.extra == nil {
		return s
	}
	s.ensureExtra().optionDisabled = fn
	return s
}

// OptionContent customizes display-only rendering for each option row (and the
// selected trigger value when ValueContent is unset). The outer option node
// keeps interaction handling, hover/highlight visuals, and accessible labels.
func (s *SelectElement[T]) OptionContent(fn func(cx *Cx, item T, state OptionState) Element) *SelectElement[T] {
	if fn == nil && s.extra == nil {
		return s
	}
	s.ensureExtra().optionContent = fn
	return s
}

// ValueContent customizes display-only rendering for the selected value inside
// the trigger. Accessible value text continues to come from the label function.
func (s *SelectElement[T]) ValueContent(fn func(cx *Cx, items []T) Element) *SelectElement[T] {
	if fn == nil && s.extra == nil {
		return s
	}
	s.ensureExtra().valueContent = fn
	return s
}

// Searchable enables a search field at the top of the popup list.
func (s *SelectElement[T]) Searchable() *SelectElement[T] {
	s.searchable = true
	return s
}

// Match overrides the built-in case-insensitive substring filter used by Searchable.
func (s *SelectElement[T]) Match(fn func(item T, query string) bool) *SelectElement[T] {
	if fn == nil && s.extra == nil {
		return s
	}
	s.ensureExtra().match = fn
	return s
}

// OnSearchChange switches Searchable to external filtering and notifies fn when
// the search query changes (including reset to "" when the popup closes, or
// after the frame commits when disabled while open).
func (s *SelectElement[T]) OnSearchChange(fn func(cx *Cx, query string)) *SelectElement[T] {
	if fn == nil && s.extra == nil {
		return s
	}
	s.ensureExtra().onSearchChange = fn
	return s
}

// Placeholder sets the muted text shown in the trigger when nothing is selected.
func (s *SelectElement[T]) Placeholder(text string) *SelectElement[T] {
	if text == "" && s.extra == nil {
		return s
	}
	s.ensureExtra().placeholder = text
	return s
}

// Clearable shows a clear button inside the trigger when an option is selected
// and allows Agent set_value("") to clear the selection.
func (s *SelectElement[T]) Clearable(v bool) *SelectElement[T] {
	s.clearable = v
	return s
}

// EmptyContent overrides the default no-matches placeholder in the popup list.
func (s *SelectElement[T]) EmptyContent(el Element) *SelectElement[T] {
	if el == nil && s.extra == nil {
		return s
	}
	s.ensureExtra().emptyContent = el
	return s
}

// PopupMaxHeight sets the maximum height of the popup list (default 280).
func (s *SelectElement[T]) PopupMaxHeight(px float32) *SelectElement[T] {
	if px <= 0 && s.extra == nil {
		return s
	}
	s.ensureExtra().popupMaxHeight = px
	return s
}

// PopupMinWidth sets the minimum width of the popup list.
func (s *SelectElement[T]) PopupMinWidth(px float32) *SelectElement[T] {
	if px <= 0 && s.extra == nil {
		return s
	}
	s.ensureExtra().popupMinWidth = px
	return s
}

// EstimatedRowHeight enables variable-height row measurement for the popup list.
func (s *SelectElement[T]) EstimatedRowHeight(px float32) *SelectElement[T] {
	if px <= 0 && s.extra == nil {
		return s
	}
	s.ensureExtra().estRowHeight = px
	return s
}

// Loading shows a loading spinner in the popup list.
func (s *SelectElement[T]) Loading(v bool) *SelectElement[T] {
	s.loading = v
	return s
}

// Label sets the semantic label for the trigger.
func (s *SelectElement[T]) Label(label string) *SelectElement[T] {
	s.label, s.hasLabel = label, true
	return s
}

// Invalid marks the trigger as invalid (red border and semantic invalid state).
func (s *SelectElement[T]) Invalid(v bool) *SelectElement[T] {
	s.setInvalid(v)
	return s
}

// Disabled disables the trigger and closes any open popup silently.
func (s *SelectElement[T]) Disabled(v bool) *SelectElement[T] {
	s.disabled = v
	return s
}

func (s *SelectElement[T]) labelOf(item T) string {
	if s.labelFn == nil {
		return ""
	}
	return s.labelFn(item)
}

func (s *SelectElement[T]) hasSections() bool {
	return s.extra != nil && s.extra.sections != nil
}

func (s *SelectElement[T]) hasExternalSearch() bool {
	return s.extra != nil && s.extra.onSearchChange != nil
}

func (s *SelectElement[T]) hasMatchFn() bool {
	return s.extra != nil && s.extra.match != nil
}

func (s *SelectElement[T]) isHeaderItem(item T, idx int) bool {
	return s.hasSections() && s.extra.sections(item, idx)
}

func (s *SelectElement[T]) isDisabledItem(item T, idx int) bool {
	return s.extra != nil && s.extra.optionDisabled != nil && s.extra.optionDisabled(item, idx)
}

func (s *SelectElement[T]) popupMaxHeight() float32 {
	if s.extra != nil && s.extra.popupMaxHeight > 0 {
		return s.extra.popupMaxHeight
	}
	return defaultSelectPopupMaxHeight
}

func (s *SelectElement[T]) popupMinWidth() float32 {
	if s.extra != nil && s.extra.popupMinWidth > 0 {
		return s.extra.popupMinWidth
	}
	return 0
}

type selectLowerable interface {
	selectID() string
	lowerSelect(b *builder, owner View, scope string, direction LayoutDirection, disabled bool) (*DivElement, string)
}

// stringListModel backs SelectStrings with lazy collision-free keys. Empty
// strings and duplicates receive synthetic occurrence keys so "" remains
// reserved for the unselected state and original strings stay intact for display.
type stringListModel struct {
	items        []string
	keysChecked  bool
	keys         []string
	indexByValue map[string]int
}

// newStringListModel returns an untyped nil ListModel[string] for empty slices
// so downstream nil checks never hit a typed-nil interface trap.
func newStringListModel(options []string) ListModel[string] {
	if len(options) == 0 {
		return nil
	}
	return &stringListModel{items: options}
}

func (m *stringListModel) Len() int {
	if m == nil {
		return 0
	}
	return len(m.items)
}

func (m *stringListModel) Item(i int) string { return m.items[i] }

func (m *stringListModel) Key(i int) string {
	m.ensureKeys()
	if m.keys != nil {
		return m.keys[i]
	}
	return m.items[i]
}

func (m *stringListModel) indexByRowKey(key string, hint int) int {
	if m == nil || key == "" {
		return -1
	}
	m.ensureKeys()
	if hint >= 0 && hint < len(m.items) && m.Key(hint) == key {
		return hint
	}
	if m.indexByValue != nil {
		if i, ok := m.indexByValue[key]; ok {
			return i
		}
		return -1
	}
	return slices.Index(m.items, key)
}

func (m *stringListModel) ensureKeys() {
	if m == nil || m.keysChecked {
		return
	}
	m.keysChecked = true
	needsKeys := false
	seen := make(map[string]int, len(m.items))
	for i, s := range m.items {
		if s == "" {
			needsKeys = true
			continue
		}
		if _, dup := seen[s]; dup {
			needsKeys = true
			continue
		}
		seen[s] = i
	}
	if !needsKeys {
		if len(m.items) > selectFilterIndexThreshold {
			m.indexByValue = seen
		}
		return
	}
	keys := make([]string, len(m.items))
	taken := make(map[string]int, len(m.items))
	counts := make(map[string]int, len(m.items))
	for i, s := range m.items {
		if s != "" {
			if _, exists := taken[s]; !exists {
				keys[i] = s
				taken[s] = i
				counts[s] = 1
				continue
			}
		}
		base := s
		if s == "" {
			base = "\x00#empty"
		}
		k := counts[base] + 1
		cand := base + "\x00#" + strconv.Itoa(k)
		for {
			_, inRaw := seen[cand]
			_, inTaken := taken[cand]
			if !inRaw && !inTaken {
				break
			}
			k++
			cand = base + "\x00#" + strconv.Itoa(k)
		}
		counts[base] = k
		keys[i] = cand
		taken[cand] = i
	}
	m.keys = keys
	m.indexByValue = taken
}

type selectFilterEntry struct {
	origIdx  int
	key      string
	isHeader bool
}

// selectFilterSnapshot is a strictly immutable filtered view constructed once
// per query/model version. It deliberately does not implement observableListModel
// so rowHeights tracks snapshot pointer identity without aliasing the base model.
type selectFilterSnapshot[T any] struct {
	sel        *SelectElement[T]
	base       ListModel[T]
	query      string
	lowerQ     string
	entries    []selectFilterEntry
	prefix     []int32 // len == len(entries)+1; prefix[i] counts non-header rows in [0, i)
	itemCount  int
	indexByKey map[string]int // built once at construction when len(entries) > 32
}

func (m *selectFilterSnapshot[T]) rowSnapshotID() any { return m }

func (m *selectFilterSnapshot[T]) sectionCounts() (int, []int32) { return m.itemCount, m.prefix }

func (m *selectFilterSnapshot[T]) Len() int {
	if m == nil {
		return 0
	}
	return len(m.entries)
}

func (m *selectFilterSnapshot[T]) Key(i int) string {
	if m == nil || i < 0 || i >= len(m.entries) {
		return ""
	}
	return m.entries[i].key
}

func (m *selectFilterSnapshot[T]) resolveOrig(i int) int {
	if m == nil || m.base == nil || i < 0 || i >= len(m.entries) {
		return -1
	}
	e := m.entries[i]
	n := m.base.Len()
	if e.origIdx >= 0 && e.origIdx < n && m.base.Key(e.origIdx) == e.key {
		return e.origIdx
	}
	idx := selectIndexOfKey(m.base, n, e.key, e.origIdx)
	if idx < 0 || idx >= n {
		return -1
	}
	return idx
}

func (m *selectFilterSnapshot[T]) liveResolveRow(i int) bool {
	orig := m.resolveOrig(i)
	if orig < 0 {
		return false
	}
	if m.sel == nil {
		return true
	}
	it, ok := m.sel.baseItemAt(orig)
	if !ok {
		return false
	}
	if !m.entries[i].isHeader {
		return !m.sel.isHeaderItem(it, orig) && m.sel.matchesFilter(it, m.query, m.lowerQ)
	}
	return true
}

func (m *selectFilterSnapshot[T]) Item(i int) T {
	var zero T
	orig := m.resolveOrig(i)
	if orig < 0 {
		return zero
	}
	return m.base.Item(orig)
}

func (m *selectFilterSnapshot[T]) indexByRowKey(key string, hint int) int {
	if m == nil || key == "" || len(m.entries) == 0 {
		return -1
	}
	if hint >= 0 && hint < len(m.entries) && m.entries[hint].key == key {
		return hint
	}
	if m.indexByKey != nil {
		if i, ok := m.indexByKey[key]; ok {
			return i
		}
		return -1
	}
	for i, e := range m.entries {
		if e.key == key {
			return i
		}
	}
	return -1
}

func (s *SelectElement[T]) matchesFilter(it T, query, lowerQ string) bool {
	if s.extra != nil && s.extra.match != nil {
		return s.extra.match(it, query)
	}
	_, matched := optionMatch(s.labelOf(it), lowerQ)
	return matched
}

func buildSelectFilterSnapshot[T any](s *SelectElement[T], baseLen int, query string) *selectFilterSnapshot[T] {
	lowerQ := strings.ToLower(query)
	snap := &selectFilterSnapshot[T]{sel: s, base: s.model, query: query, lowerQ: lowerQ, prefix: []int32{0}}
	if s.model == nil || baseLen == 0 {
		return snap
	}
	var entries []selectFilterEntry
	prefix := make([]int32, 1, 16)
	itemCount := 0
	pendingHeader := -1
	pendingHeaderKey := ""
	for i := range baseLen {
		it := s.model.Item(i)
		if s.isHeaderItem(it, i) {
			pendingHeader = i
			pendingHeaderKey = s.model.Key(i)
			continue
		}
		if !s.matchesFilter(it, query, lowerQ) {
			continue
		}
		if pendingHeader >= 0 {
			entries = append(entries, selectFilterEntry{origIdx: pendingHeader, key: pendingHeaderKey, isHeader: true})
			prefix = append(prefix, int32(itemCount))
			pendingHeader = -1
		}
		entries = append(entries, selectFilterEntry{origIdx: i, key: s.model.Key(i)})
		itemCount++
		prefix = append(prefix, int32(itemCount))
	}
	snap.entries = entries
	snap.prefix = prefix
	snap.itemCount = itemCount
	if len(entries) > selectFilterIndexThreshold {
		idxMap := make(map[string]int, len(entries))
		for i, e := range entries {
			idxMap[e.key] = i
		}
		snap.indexByKey = idxMap
	}
	return snap
}

// selectProjection carries the active popup ListModel (either the unfiltered
// s.model directly or an immutable *selectFilterSnapshot[T]) without wrapping
// the unfiltered path in an adapter struct.
type selectProjection[T any] struct {
	model ListModel[T]
	snap  *selectFilterSnapshot[T]
	n     int
}

func (p selectProjection[T]) origIndex(i int) int {
	if p.snap != nil {
		return p.snap.resolveOrig(i)
	}
	return i
}

func (p selectProjection[T]) keyAt(i int) string {
	if p.model == nil || i < 0 || i >= p.n {
		return ""
	}
	return p.model.Key(i)
}

func (p selectProjection[T]) isHeader(s *SelectElement[T], i int) bool {
	if p.snap != nil {
		return i >= 0 && i < len(p.snap.entries) && p.snap.entries[i].isHeader
	}
	it, ok := s.baseItemAt(i)
	return ok && s.isHeaderItem(it, i)
}

func (s *SelectElement[T]) baseItemAt(orig int) (T, bool) {
	var zero T
	if orig < 0 || s.model == nil || orig >= s.model.Len() {
		return zero, false
	}
	return s.model.Item(orig), true
}

func (p selectProjection[T]) isDisabled(s *SelectElement[T], i int) bool {
	orig := p.origIndex(i)
	it, ok := s.baseItemAt(orig)
	if !ok {
		return false
	}
	return s.isDisabledItem(it, orig)
}

func (p selectProjection[T]) selectableAt(s *SelectElement[T], i int) bool {
	if i < 0 || i >= p.n || p.isHeader(s, i) {
		return false
	}
	orig := p.origIndex(i)
	it, ok := s.baseItemAt(orig)
	if !ok || s.isHeaderItem(it, orig) || s.isDisabledItem(it, orig) {
		return false
	}
	if p.snap != nil {
		return s.matchesFilter(it, p.snap.query, p.snap.lowerQ)
	}
	return true
}

func (p selectProjection[T]) indexOfKey(key string, hint int) int {
	return selectIndexOfKey(p.model, p.n, key, hint)
}

type selectSpec struct {
	options     []string // populated only when normal item count <= maxAgentSelectOptions
	placeholder string
	clearable   bool
	resolve     func(v string) (key string, clearSel bool, errCode string)
	apply       func(cx *Cx, key string, clearSel bool) (ok bool, errCode string)
}

// selectOpaqueMap owns opaque row node IDs for one open popup lifetime so a
// presented frame never observes maps mutated or cleared by a later close.
type selectOpaqueMap struct {
	byKey map[string]string
	byID  map[string]string
	next  uint64
}

func newSelectOpaqueMap() *selectOpaqueMap {
	return &selectOpaqueMap{
		byKey: make(map[string]string),
		byID:  make(map[string]string),
	}
}

func (m *selectOpaqueMap) idOf(_ int, key string) string {
	if m == nil {
		return "o0"
	}
	if id, ok := m.byKey[key]; ok {
		return id
	}
	if m.byKey == nil {
		m.byKey = make(map[string]string)
		m.byID = make(map[string]string)
	}
	id := "o" + strconv.FormatUint(m.next, 36)
	m.next++
	m.byKey[key] = id
	m.byID[id] = key
	return id
}

func (m *selectOpaqueMap) keyOf(rowID string) string {
	if m == nil {
		return ""
	}
	return m.byID[rowID]
}

func (m *selectOpaqueMap) clone() *selectOpaqueMap {
	if m == nil {
		return nil
	}
	return &selectOpaqueMap{
		byKey: maps.Clone(m.byKey),
		byID:  maps.Clone(m.byID),
		next:  m.next,
	}
}

func (m *selectOpaqueMap) equal(other *selectOpaqueMap) bool {
	if m == nil || other == nil {
		return m == other
	}
	return m.next == other.next && maps.Equal(m.byKey, other.byKey) && maps.Equal(m.byID, other.byID)
}

// selectState stores per-instance popup query, active highlight key, cached
// immutable filter snapshot, section count cache, and opaque row ID mapping.
type selectState struct {
	query     string
	activeKey string

	snapshot         any // *selectFilterSnapshot[T] when built-in filtering is active
	snapshotOwner    any // *SelectElement[T] declaring pointer for closure/model identity
	snapshotNotifier *ModelNotifier
	snapshotStruct   uint64
	snapshotKeyVer   uint64
	snapshotLen      int
	snapshotQuery    string

	opaque   *selectOpaqueMap
	sections *popupSectionCache
}

func (ss *selectState) ensureOpaque() *selectOpaqueMap {
	if ss.opaque == nil {
		ss.opaque = newSelectOpaqueMap()
	}
	return ss.opaque
}

func (ss *selectState) ensureSectionCache() *popupSectionCache {
	if ss.sections == nil {
		ss.sections = &popupSectionCache{}
	}
	return ss.sections
}

func (ss *selectState) resetPopup() {
	if ss == nil {
		return
	}
	ss.query = ""
	ss.activeKey = ""
	ss.snapshot = nil
	ss.snapshotOwner = nil
	ss.snapshotNotifier = nil
	ss.snapshotStruct = 0
	ss.snapshotKeyVer = 0
	ss.snapshotLen = 0
	ss.snapshotQuery = ""
	ss.opaque = nil
	ss.sections = nil
}

func closedCx(cx *Cx) bool {
	return cx == nil || cx.w == nil || cx.w.closed
}

// optionMatch returns where query (lowercase) is in option ignoring case:
// the byte range in option, ok false when it is not. The range is empty
// when it cannot be mapped back (lowercasing changed the length).
func optionMatch(option, query string) (TextRange, bool) {
	if query == "" {
		return TextRange{}, true
	}
	lower := strings.ToLower(option)
	i := strings.Index(lower, query)
	if i < 0 {
		return TextRange{}, false
	}
	if len(lower) != len(option) {
		return TextRange{}, true
	}
	return TextRange{i, i + len(query)}, true
}

func selectModelLen[T any](m ListModel[T]) int {
	if m == nil {
		return 0
	}
	return m.Len()
}

func selectModelNotifier[T any](m ListModel[T]) *ModelNotifier {
	if om, ok := any(m).(observableListModel); ok {
		return om.modelNotifier()
	}
	return nil
}

func selectIndexOfKey[T any](m ListModel[T], n int, key string, hint int) int {
	if m == nil || key == "" || n == 0 {
		return -1
	}
	return modelIndexOf(n, m.Key, m, key, hint)
}

func (s *SelectElement[T]) resolveSelected(n int) (idx int, item T, ok bool) {
	if s.model == nil || s.selectedKey == "" || n == 0 {
		return -1, item, false
	}
	i := selectIndexOfKey(s.model, n, s.selectedKey, -1)
	if i < 0 || i >= n {
		return -1, item, false
	}
	it := s.model.Item(i)
	if s.isHeaderItem(it, i) {
		return -1, item, false
	}
	return i, it, true
}

func (s *SelectElement[T]) collectAgentOptions(n int, disabled bool) (opts []string, scannedRows bool) {
	if disabled || s.model == nil || n == 0 {
		return nil, false
	}
	if !s.hasSections() {
		if n > maxAgentSelectOptions {
			return nil, false
		}
		out := make([]string, n)
		for i := range n {
			out[i] = s.labelOf(s.model.Item(i))
		}
		return out, true
	}
	out := make([]string, 0, min(n, maxAgentSelectOptions))
	for i := range n {
		it := s.model.Item(i)
		if s.extra.sections(it, i) {
			continue
		}
		if len(out) >= maxAgentSelectOptions {
			return nil, true
		}
		out = append(out, s.labelOf(it))
	}
	if len(out) == 0 {
		return nil, true
	}
	return out, true
}

func (s *SelectElement[T]) resolveAgentValue(v string) (key string, clearSel bool, errCode string) {
	if v == "" {
		if !s.clearable {
			return "", false, "bad_request"
		}
		return "", true, ""
	}
	n := selectModelLen(s.model)
	if n == 0 {
		return "", false, "bad_request"
	}
	if idx := selectIndexOfKey(s.model, n, v, -1); idx >= 0 && idx < n {
		it := s.model.Item(idx)
		if !s.isHeaderItem(it, idx) {
			if s.isDisabledItem(it, idx) {
				return "", false, "disabled"
			}
			return v, false, ""
		}
	}
	disabledHit := false
	for i := range n {
		it := s.model.Item(i)
		if s.isHeaderItem(it, i) || s.labelOf(it) != v {
			continue
		}
		if s.isDisabledItem(it, i) {
			disabledHit = true
			continue
		}
		return s.model.Key(i), false, ""
	}
	if disabledHit {
		return "", false, "disabled"
	}
	return "", false, "bad_request"
}

func (s *SelectElement[T]) trackModelReads(
	b *builder, cx *Cx, notifier *ModelNotifier,
	open, hasSelected, scannedRows, builtinFilterActive bool,
) {
	if notifier == nil || cx == nil {
		return
	}
	notifier.syncBeforeRead(cx)
	if b.w.verifying() || b.w.rechecking {
		return
	}
	notifier.trackSource(cx, &notifier.lenSrc, nil)
	if open || scannedRows || !hasSelected {
		notifier.trackSource(cx, &notifier.structSrc, nil)
	}
	if s.selectedKey != "" {
		notifier.trackRowKey(cx, s.selectedKey, nil)
	}
	if scannedRows || (open && builtinFilterActive) {
		ext := notifier.enableRowChanges()
		notifier.trackSource(cx, &ext.changeSrc, nil)
	}
}

func (s *SelectElement[T]) activeQuery(open bool, ss *selectState) string {
	if !open || !s.searchable || ss == nil {
		return ""
	}
	return strings.TrimSpace(ss.query)
}

func (s *SelectElement[T]) liveProjection(ss *selectState, notifier *ModelNotifier, query string) selectProjection[T] {
	n := selectModelLen(s.model)
	if query == "" || s.hasExternalSearch() || s.model == nil || n == 0 {
		return selectProjection[T]{model: s.model, n: n}
	}
	if ss != nil && notifier != nil &&
		ss.snapshotOwner == any(s) &&
		ss.snapshotNotifier == notifier &&
		ss.snapshotStruct == notifier.structVer &&
		ss.snapshotKeyVer == notifier.keyChangeVer &&
		ss.snapshotLen == n &&
		ss.snapshotQuery == query {
		if snap, ok := ss.snapshot.(*selectFilterSnapshot[T]); ok && snap != nil {
			return selectProjection[T]{model: snap, snap: snap, n: snap.Len()}
		}
	}
	snap := buildSelectFilterSnapshot(s, n, query)
	if ss != nil {
		ss.snapshot = snap
		ss.snapshotOwner = any(s)
		ss.snapshotNotifier = notifier
		ss.snapshotLen = n
		ss.snapshotQuery = query
		if notifier != nil {
			ss.snapshotStruct = notifier.structVer
			ss.snapshotKeyVer = notifier.keyChangeVer
		} else {
			ss.snapshotStruct = 0
			ss.snapshotKeyVer = 0
		}
	}
	return selectProjection[T]{model: snap, snap: snap, n: snap.Len()}
}

func (s *SelectElement[T]) nextEnabled(proj selectProjection[T], from, delta int) int {
	for i := from + delta; i >= 0 && i < proj.n; i += delta {
		if proj.selectableAt(s, i) {
			return i
		}
	}
	return -1
}

func (s *SelectElement[T]) stepPage(proj selectProjection[T], cur, dir, page int) int {
	if proj.n == 0 {
		return -1
	}
	target := max(0, min(proj.n-1, max(cur, 0)+dir*page))
	if proj.selectableAt(s, target) {
		return target
	}
	if i := s.nextEnabled(proj, target, dir); i >= 0 {
		return i
	}
	if i := s.nextEnabled(proj, target, -dir); i >= 0 {
		return i
	}
	if proj.selectableAt(s, cur) {
		return cur
	}
	return -1
}

func (s *SelectElement[T]) resolveActive(ss *selectState, proj selectProjection[T], selectedIdx int) int {
	if ss == nil || proj.n == 0 {
		return -1
	}
	if ss.activeKey != "" {
		if idx := proj.indexOfKey(ss.activeKey, -1); idx >= 0 && proj.selectableAt(s, idx) {
			return idx
		}
	}
	if selectedIdx >= 0 && proj.selectableAt(s, selectedIdx) {
		ss.activeKey = proj.keyAt(selectedIdx)
		return selectedIdx
	}
	first := s.nextEnabled(proj, -1, 1)
	if first >= 0 {
		ss.activeKey = proj.keyAt(first)
	} else {
		ss.activeKey = ""
	}
	return first
}

func (s *SelectElement[T]) initialOpenTarget(proj selectProjection[T], selIdx int, delta int) (int, string) {
	if proj.n == 0 {
		return -1, ""
	}
	var targetIdx int
	switch {
	case delta == 0:
		if selIdx >= 0 && proj.selectableAt(s, selIdx) {
			targetIdx = selIdx
		} else {
			targetIdx = s.nextEnabled(proj, -1, 1)
		}
	case selIdx >= 0:
		targetIdx = s.nextEnabled(proj, selIdx, delta)
		if targetIdx < 0 && proj.selectableAt(s, selIdx) {
			targetIdx = selIdx
		}
	case delta > 0:
		targetIdx = s.nextEnabled(proj, -1, 1)
	default:
		targetIdx = s.nextEnabled(proj, proj.n, -1)
	}
	if targetIdx < 0 {
		return -1, ""
	}
	return targetIdx, proj.keyAt(targetIdx)
}

type selectSession[T any] struct {
	sel               *SelectElement[T]
	w                 *windowRuntime
	st                *elemState
	ss                *selectState
	notifier          *ModelNotifier
	full              string
	listFullID        string
	effectiveDisabled bool
	page              int
}

func (m *selectSession[T]) ensureState() *selectState {
	if m.st == nil {
		return nil
	}
	if m.ss == nil {
		m.ss = &selectState{}
		m.st.comp = m.ss
	}
	return m.ss
}

func (m *selectSession[T]) syncLive(cx *Cx) (selectProjection[T], int) {
	if m.notifier != nil && cx != nil {
		m.notifier.syncBeforeRead(cx)
	}
	query := m.sel.activeQuery(m.st != nil && m.st.open, m.ss)
	proj := m.sel.liveProjection(m.ss, m.notifier, query)
	selIdx := -1
	if m.sel.selectedKey != "" && proj.n > 0 {
		if idx := proj.indexOfKey(m.sel.selectedKey, -1); idx >= 0 && !proj.isHeader(m.sel, idx) {
			selIdx = idx
		}
	}
	return proj, selIdx
}

func (m *selectSession[T]) openList(cx *Cx, delta int, keyboard bool) {
	if m.st == nil || m.effectiveDisabled {
		return
	}
	if m.notifier != nil && cx != nil {
		m.notifier.syncBeforeRead(cx)
	}
	n := selectModelLen(m.sel.model)
	fullProj := selectProjection[T]{model: m.sel.model, n: n}
	selIdx, _, _ := m.sel.resolveSelected(n)
	targetIdx, targetKey := m.sel.initialOpenTarget(fullProj, selIdx, delta)
	state := m.ensureState()
	state.resetPopup()
	state.activeKey = targetKey
	m.st.setOpen(true)
	m.w.markDirty()
	if m.sel.searchable {
		m.w.setFocus(joinID(m.full, "search"), keyboard)
	}
	if targetIdx >= 0 && targetKey != "" {
		cx.requestScroll(scrollCommand{id: m.listFullID, kind: scrollCommandIndex, index: targetIdx, rowKey: targetKey})
	}
}

func (m *selectSession[T]) closePopup(cx *Cx, restoreFocus, restoreIfEmpty, keyboard bool) {
	if m.st == nil {
		return
	}
	hadQuery := m.ss != nil && m.ss.query != ""
	if !m.st.open && !hadQuery {
		return
	}
	// Step 1: pure state reset (idempotent for re-entrancy) + dirty mark.
	m.st.setOpen(false)
	m.ss.resetPopup()
	m.w.markDirty()
	// Step 2: end active composition before restoring focus so focus.go does
	// not block the move and leavePreedit cannot write stale text back.
	if m.w.composing && onOrIn(m.w.focus, m.full) {
		m.w.cancelComposition()
	}
	if restoreFocus && m.w.focus != m.full && onOrIn(m.w.focus, m.full) {
		m.w.setFocus(m.full, keyboard)
	} else if restoreIfEmpty && m.w.focus == "" {
		m.w.setFocus(m.full, keyboard)
	}
	// Step 3: notify search reset outside the state transition.
	if hadQuery && !closedCx(cx) && m.sel.hasExternalSearch() {
		m.sel.extra.onSearchChange(cx, "")
	}
}

func (m *selectSession[T]) commitSelection(cx *Cx, key string, clearSel, closeLayer, checkFilter, keyboard bool) (bool, string) {
	if closedCx(cx) {
		return false, "not_found"
	}
	if m.notifier != nil {
		m.notifier.syncBeforeRead(cx)
	}
	if clearSel {
		if !m.sel.clearable {
			return false, "bad_request"
		}
		if closeLayer {
			m.closePopup(cx, true, m.sel.searchable, keyboard)
		}
		if cx.w.closed {
			return false, "not_found"
		}
		if m.sel.onSelect != nil && m.sel.selectedKey != "" {
			var zero T
			m.sel.onSelect(cx, "", zero)
		}
		return true, ""
	}
	n := selectModelLen(m.sel.model)
	idx := selectIndexOfKey(m.sel.model, n, key, -1)
	if idx < 0 || idx >= n {
		return false, "not_found"
	}
	it := m.sel.model.Item(idx)
	if m.sel.isHeaderItem(it, idx) {
		return false, "bad_request"
	}
	if m.sel.isDisabledItem(it, idx) {
		return false, "disabled"
	}
	if checkFilter && !m.sel.hasExternalSearch() {
		if query := m.sel.activeQuery(m.st != nil && m.st.open, m.ss); query != "" {
			if !m.sel.matchesFilter(it, query, strings.ToLower(query)) {
				return false, "not_found"
			}
		}
	}
	// Close and reset search before firing OnSelect, passing the captured item
	// so a synchronous OnSearchChange(cx, "") mutation cannot invalidate it.
	if closeLayer {
		m.closePopup(cx, true, m.sel.searchable, keyboard)
	}
	if cx.w.closed {
		return false, "not_found"
	}
	if m.sel.onSelect != nil && key != m.sel.selectedKey {
		m.sel.onSelect(cx, key, it)
	}
	return true, ""
}

func (m *selectSession[T]) moveActive(cx *Cx, proj selectProjection[T], next int) {
	if next < 0 || next >= proj.n {
		return
	}
	state := m.ensureState()
	key := proj.keyAt(next)
	state.activeKey = key
	cx.requestScroll(scrollCommand{id: m.listFullID, kind: scrollCommandIndex, index: next, rowKey: key})
	cx.w.markDirty()
}

// lowerSelect builds the trigger button and, when open, the virtualized option layer.
func (s *SelectElement[T]) lowerSelect(b *builder, owner View, scope string, direction LayoutDirection, disabled bool) (*DivElement, string) {
	th, w := b.th, b.w
	full := joinID(scope, s.id)
	var st *elemState
	var ss *selectState
	if s.id != "" {
		st = b.w.state(full)
		ss, _ = st.comp.(*selectState)
	}
	dir := s.style.layoutDirection.resolve(direction)
	readOnly := b.formReadOnly()
	effectiveDisabled := disabled || s.disabled
	if (effectiveDisabled || readOnly) && st != nil && st.open {
		hadQuery := ss != nil && ss.query != ""
		// Collapse silently during build; defer external search reset to post-commit
		// so build stays free of synchronous callbacks and verification passes skip it.
		st.setOpen(false)
		ss.resetPopup()
		if hadQuery && s.hasExternalSearch() {
			if dst := w.postCommitTarget(true); dst != nil {
				*dst = append(*dst, postCommitEvent{
					kind:       postCommitTextChange,
					afterEvent: true,
					owner:      owner,
					dir:        dir,
					th:         th,
					id:         full,
					text:       "",
					onText:     s.extra.onSearchChange,
				})
			}
		}
	}
	open := !readOnly && st != nil && st.open && !effectiveDisabled
	if open && ss == nil {
		ss = &selectState{}
		st.comp = ss
	}
	notifier := selectModelNotifier(s.model)
	if ss != nil && (notifier == nil || !s.hasSections()) {
		ss.sections = nil
	}
	readCx := b.scopedCallbackContext(owner, "", dir, th, false)
	if notifier != nil {
		notifier.syncBeforeRead(readCx)
	}
	n := selectModelLen(s.model)
	selIdx, selItem, hasSelected := s.resolveSelected(n)
	agentOpts, scannedRows := s.collectAgentOptions(n, effectiveDisabled || readOnly)
	query := s.activeQuery(open, ss)
	builtinFilterActive := query != "" && !s.hasExternalSearch()
	s.trackModelReads(b, readCx, notifier, open, hasSelected, scannedRows, builtinFilterActive)
	valueText := ""
	if hasSelected {
		valueText = s.labelOf(selItem)
	}
	metrics := b.controlMetrics(&s.style)
	rowH := metrics.menuRowMinH
	maxH := s.popupMaxHeight()
	stepH := rowH
	if s.extra != nil && s.extra.estRowHeight > 0 {
		stepH = s.extra.estRowHeight
	}
	sess := &selectSession[T]{
		sel:               s,
		w:                 w,
		st:                st,
		ss:                ss,
		notifier:          notifier,
		full:              full,
		listFullID:        joinID(full, "options"),
		effectiveDisabled: effectiveDisabled,
		page:              max(1, int(maxH/max(1, stepH))-1),
	}
	d := s.buildTrigger(b, th, w, readCx, sess, valueText, selItem, hasSelected, open, readOnly, metrics)
	if readOnly {
		d.ownAttrs().semReadOnly = true
		return d, valueText
	}
	placeholder := ""
	if s.extra != nil {
		placeholder = s.extra.placeholder
	}
	d.sel = &selectSpec{
		options:     agentOpts,
		placeholder: placeholder,
		clearable:   s.clearable,
		resolve: func(v string) (string, bool, string) {
			if sess.notifier != nil {
				sess.notifier.syncBeforeRead(nil)
			}
			return s.resolveAgentValue(v)
		},
		apply: func(cx *Cx, key string, clearSel bool) (bool, string) {
			return sess.commitSelection(cx, key, clearSel, true, false, false)
		},
	}
	if !open {
		d.onKeyDown = s.makeClosedKeyHandler(sess)
		return d, valueText
	}
	proj := s.liveProjection(ss, notifier, query)
	selProjIdx := -1
	if hasSelected {
		selProjIdx = proj.indexOfKey(s.selectedKey, selIdx)
	}
	activeProjIdx := s.resolveActive(ss, proj, selProjIdx)
	openKey := s.makeOpenKeyHandler(sess)
	if !s.searchable {
		d.onKeyDown = openKey
	} else {
		d.onKeyDown = func(cx *Cx, e KeyEvent) bool {
			if cx.w.focus != sess.full {
				return false
			}
			return openKey(cx, e)
		}
	}
	layer := s.buildPopupLayer(b, th, sess, query, rowH, maxH, proj, selProjIdx, activeProjIdx, openKey, metrics)
	d.children = append(d.children, layer)
	return d, valueText
}

func (s *SelectElement[T]) buildTrigger(
	b *builder, th *Theme, w *windowRuntime, cx *Cx,
	sess *selectSession[T], valueText string, selItem T, hasSelected, open, readOnly bool, metrics controlMetrics,
) *DivElement {
	d := &DivElement{base: s.base, focusable: true}
	d.role = RoleComboBox
	if !readOnly && sess.st != nil {
		d.Expanded(open)
		d.onClick = func(cx *Cx) {
			if sess.st.open {
				sess.closePopup(cx, true, false, false)
				return
			}
			sess.openList(cx, 0, false)
		}
	}
	invalid := s.isInvalid()
	cursor := CursorPointer
	var hoverStates []func(*Style)
	if readOnly {
		cursor = CursorDefault
	} else {
		hoverStates = []func(*Style){func(st *Style) { st.Background(th.SurfaceHover) }}
	}
	def := &Style{}
	def.Row().AlignItems(Center).JustifyContent(SpaceBetween).Gap(metrics.gap+2).
		Height(metrics.minHeight).PaddingX(metrics.selectPadX).Radius(metrics.radius).
		Border(1, invalidBorderColor(th, invalid)).Background(th.Surface).TextColor(th.Text).
		applyControlBodyDefaults(metrics.fontSize).Cursor(cursor).MinWidth(80)
	th.fastTransition(def)
	d.defaults = def
	d.flags |= divSingleLineTextControl
	d.defStates = inputFocusStates(th, invalid,
		hoverStates,
		[]func(*Style){func(st *Style) { st.Opacity(0.5).Cursor(CursorDefault) }},
	)
	value := s.buildTriggerValue(w, cx, th, sess.full, valueText, selItem, hasSelected, sess.effectiveDisabled)
	d.children = append(d.children, value)
	if readOnly {
		return d
	}
	if s.clearable && hasSelected && !sess.effectiveDisabled {
		str := b.appStrings()
		clearBtn := Div().ID("clear").Role(RoleButton).Label(str.Clear).
			Width(18).Height(18).Shrink(0).Radius(th.RadiusSmall).
			AlignItems(Center).JustifyContent(Center).Cursor(CursorPointer).
			HoverStyle(func(st *Style) { st.Background(th.SurfaceHover) }).
			ActiveStyle(func(st *Style) { st.Background(th.SurfaceActive) }).
			OnClick(func(cx *Cx) {
				sess.commitSelection(cx, "", true, true, false, false)
			}).
			Child(Icon(IconClose).FontSize(12).TextColor(th.TextMuted))
		d.children = append(d.children, clearBtn)
	}
	d.children = append(d.children, Icon(IconChevronDown).FontSize(metrics.fontSize).TextColor(th.TextMuted).Shrink(0))
	return d
}

func (s *SelectElement[T]) buildTriggerValue(
	w *windowRuntime, cx *Cx, th *Theme, full, valueText string,
	selItem T, hasSelected, disabled bool,
) Element {
	if !hasSelected {
		placeholder := ""
		if s.extra != nil {
			placeholder = s.extra.placeholder
		}
		return (&TextElement{text: placeholder}).TextColor(th.TextMuted).Truncate().MinWidth(0)
	}
	var valueFn func(*Cx, []T) Element
	var optFn func(*Cx, T, OptionState) Element
	if s.extra != nil {
		valueFn, optFn = s.extra.valueContent, s.extra.optionContent
	}
	if valueFn != nil || optFn != nil {
		box := Div().Row().AlignItems(Center).AlignSelf(Stretch).Shrink(1).MinWidth(0).OverflowHidden()
		box.presentational = true
		box.localChild(verifyValue(w, "select value:"+full, func() Element {
			if valueFn != nil {
				return valueFn(cx, []T{selItem})
			}
			return optFn(cx, selItem, OptionState{Selected: true, Disabled: disabled})
		}))
		return box
	}
	return (&TextElement{text: valueText}).Truncate().MinWidth(0)
}

func (s *SelectElement[T]) makeClosedKeyHandler(sess *selectSession[T]) func(*Cx, KeyEvent) bool {
	return func(cx *Cx, e KeyEvent) bool {
		if cx.w.focus != sess.full || cx.w.composing || (sess.st != nil && sess.st.open) {
			return false
		}
		switch {
		case e.Mods == 0 && (e.Key == KeyEnter || e.Key == KeySpace),
			e.Mods == ModAlt && e.Key == KeyDown:
			sess.openList(cx, 0, true)
			return true
		case e.Mods == 0 && (e.Key == KeyUp || e.Key == KeyDown):
			delta := 1
			if e.Key == KeyUp {
				delta = -1
			}
			sess.openList(cx, delta, true)
			return true
		case s.onSelect == nil || e.Mods&^ModShift != 0:
			return false
		default:
			if sess.notifier != nil {
				sess.notifier.syncBeforeRead(cx)
			}
			n := selectModelLen(s.model)
			if n == 0 {
				return false
			}
			fullProj := selectProjection[T]{model: s.model, n: n}
			selIdx, _, _ := s.resolveSelected(n)
			i, ok := cx.w.typeahead(sess.full, e, n, selIdx, func(i int) string {
				if !fullProj.selectableAt(s, i) {
					return ""
				}
				return s.labelOf(s.model.Item(i))
			})
			if !ok {
				return false
			}
			if i >= 0 {
				sess.commitSelection(cx, fullProj.keyAt(i), false, false, false, true)
			}
			return true
		}
	}
}

func (s *SelectElement[T]) makeOpenKeyHandler(sess *selectSession[T]) func(*Cx, KeyEvent) bool {
	return func(cx *Cx, e KeyEvent) bool {
		if sess.st == nil || !sess.st.open || cx.w.composing {
			return false
		}
		if e.Key == KeyTab && e.Mods&^ModShift == 0 {
			sess.closePopup(cx, true, false, true)
			cx.w.tabFromSelect(sess.full, e.Mods == ModShift)
			return true
		}
		if e.Mods != 0 {
			if !s.searchable && e.Mods == ModShift {
				proj, selIdx := sess.syncLive(cx)
				cur := s.resolveActive(sess.ss, proj, selIdx)
				return s.handleOpenTypeahead(cx, sess, proj, cur, e)
			}
			return false
		}
		switch e.Key {
		case KeyDown, KeyUp:
			proj, selIdx := sess.syncLive(cx)
			cur := s.resolveActive(sess.ss, proj, selIdx)
			s.handleOpenArrow(cx, sess, proj, cur, e.Key == KeyUp)
			return true
		case KeyHome:
			proj, _ := sess.syncLive(cx)
			if first := s.nextEnabled(proj, -1, 1); first >= 0 {
				sess.moveActive(cx, proj, first)
			}
			return true
		case KeyEnd:
			proj, _ := sess.syncLive(cx)
			if last := s.nextEnabled(proj, proj.n, -1); last >= 0 {
				sess.moveActive(cx, proj, last)
			}
			return true
		case KeyPageDown, KeyPageUp:
			proj, selIdx := sess.syncLive(cx)
			cur := s.resolveActive(sess.ss, proj, selIdx)
			dir := 1
			if e.Key == KeyPageUp {
				dir = -1
			}
			if next := s.stepPage(proj, cur, dir, sess.page); next >= 0 {
				sess.moveActive(cx, proj, next)
			}
			return true
		case KeyEnter:
			proj, selIdx := sess.syncLive(cx)
			cur := s.resolveActive(sess.ss, proj, selIdx)
			if cur >= 0 && proj.selectableAt(s, cur) {
				sess.commitSelection(cx, proj.keyAt(cur), false, true, true, true)
			}
			return true
		case KeySpace:
			if s.searchable {
				return false
			}
			proj, selIdx := sess.syncLive(cx)
			cur := s.resolveActive(sess.ss, proj, selIdx)
			if cur >= 0 && proj.selectableAt(s, cur) {
				sess.commitSelection(cx, proj.keyAt(cur), false, true, true, true)
			}
			return true
		default:
			if s.searchable {
				return false
			}
			proj, selIdx := sess.syncLive(cx)
			cur := s.resolveActive(sess.ss, proj, selIdx)
			return s.handleOpenTypeahead(cx, sess, proj, cur, e)
		}
	}
}

func (s *SelectElement[T]) handleOpenArrow(cx *Cx, sess *selectSession[T], proj selectProjection[T], cur int, up bool) {
	if proj.n == 0 {
		return
	}
	delta := 1
	if up {
		delta = -1
	}
	next := s.nextEnabled(proj, cur, delta)
	if cur < 0 && delta < 0 {
		next = s.nextEnabled(proj, proj.n, -1)
	}
	if next >= 0 {
		sess.moveActive(cx, proj, next)
	}
}

func (s *SelectElement[T]) handleOpenTypeahead(cx *Cx, sess *selectSession[T], proj selectProjection[T], cur int, e KeyEvent) bool {
	i, ok := cx.w.typeahead(sess.full, e, proj.n, cur, func(i int) string {
		if !proj.selectableAt(s, i) {
			return ""
		}
		it, ok := s.baseItemAt(proj.origIndex(i))
		if !ok {
			return ""
		}
		return s.labelOf(it)
	})
	if !ok {
		return false
	}
	if i >= 0 {
		sess.moveActive(cx, proj, i)
	}
	return true
}

func (s *SelectElement[T]) autoPopupMinWidth(b *builder, proj selectProjection[T], fontSize float32) float32 {
	explicit := s.popupMinWidth()
	if b.fonts == nil || proj.n == 0 || proj.n > maxAgentSelectOptions || s.model == nil {
		return explicit
	}
	var widest string
	baseLen := s.model.Len()
	for i := range proj.n {
		orig := proj.origIndex(i)
		if orig < 0 || orig >= baseLen {
			continue
		}
		lbl := s.labelOf(s.model.Item(orig))
		if len(lbl) > len(widest) {
			widest = lbl
		}
	}
	if widest == "" {
		return explicit
	}
	ts := textStyle{size: fontSize, weight: Regular, lineHeight: 1}
	ts.fixedTextScale = b.fixedTextScale
	st, opt := b.textOptions(ts, 0)
	opt.Wrap = false
	p := b.fonts.Layout(widest, st, opt)
	autoW := p.Width + 28 // horizontal padding (20) + border (2) + weight/rounding slack (6)
	return max(explicit, autoW)
}

func (s *SelectElement[T]) buildPopupLayer(
	b *builder, th *Theme, sess *selectSession[T], query string, rowH, maxH float32,
	proj selectProjection[T], selProjIdx, activeProjIdx int, openKey func(*Cx, KeyEvent) bool, metrics controlMetrics,
) *AnchoredElement {
	str := b.appStrings()
	ownerID := sess.full
	if s.searchable {
		ownerID = joinID(sess.full, "search")
	}
	listBody := s.buildPopupList(b, th, sess, ownerID, query, rowH, maxH, proj, selProjIdx, activeProjIdx, str, metrics)
	minW := s.autoPopupMinWidth(b, proj, metrics.fontSize)
	var popup Element
	var popupStyle *Style
	wrapPopup := s.searchable || s.loading
	if !wrapPopup {
		switch p := listBody.(type) {
		case *ListElement[T]:
			popup, popupStyle = p, p.styleRef()
		case *DivElement:
			popup, popupStyle = p, p.styleRef()
		}
		popupStyle.Background(th.Surface).Border(1, th.Border).Radius(metrics.radius)
		if minW > 0 {
			popupStyle.MinWidth(minW)
		}
	} else {
		box := Div().Column().Background(th.Surface).Border(1, th.Border).Radius(metrics.radius)
		if s.searchable {
			tf := &TextFieldElement{value: sess.ss.query, placeholder: str.SearchPlaceholder,
				onChange: func(cx *Cx, v string) {
					if sess.st == nil || !sess.st.open {
						return
					}
					state := sess.ensureState()
					if v == state.query {
						return
					}
					state.query = v
					state.activeKey = ""
					cx.w.markDirty()
					if s.hasExternalSearch() {
						s.extra.onSearchChange(cx, v)
					}
				}}
			tf.id = "search"
			search := tf.lowerWithMetrics(th, sess.ss.query, nil, metrics, false)
			search.tf.dynamicValue = true
			search.Margin(4).Shrink(0).FontSize(metrics.fontSize).FontWeight(Regular).LineHeight(0)
			search.tf.onKey = openKey
			box.Child(search)
		}
		box.Child(listBody)
		if s.loading && proj.n > 0 {
			box.Child(Div().Row().AlignItems(Center).JustifyContent(Center).PaddingY(4).Shrink(0).Child(Spinner()))
		}
		if minW > 0 {
			box.MinWidth(minW)
		}
		box.attrs().exposure = semanticChildrenOnly
		popup, popupStyle = box, box.styleRef()
	}
	popupMotionStyle(popupStyle, th)
	layer := Anchored(popup).MatchWidth().OnDismiss(func(cx *Cx) { sess.closePopup(cx, true, false, false) })
	layer.onDismissByKey = func(cx *Cx, keyboard bool) { sess.closePopup(cx, true, false, keyboard) }
	layer.popup, layer.triggerID = true, sess.full
	if wrapPopup {
		layer.motionID = "select-popup"
	}
	return layer
}

func (s *SelectElement[T]) buildPopupList(
	b *builder, th *Theme, sess *selectSession[T], ownerID, query string, rowH, maxH float32,
	proj selectProjection[T], selProjIdx, activeProjIdx int, str *Strings, metrics controlMetrics,
) Element {
	if proj.n == 0 {
		wrap := Div().ID("options").Role(RoleListBox).Column().PaddingY(4).MaxHeight(maxH)
		if s.loading {
			wrap.Child(Div().Row().AlignItems(Center).JustifyContent(Center).PaddingX(metrics.selectPadX).MinHeight(rowH).
				Child(Spinner()))
			return wrap
		}
		if s.extra != nil && s.extra.emptyContent != nil {
			wrap.Child(s.extra.emptyContent)
			return wrap
		}
		wrap.Child(Div().Row().AlignItems(Center).PaddingX(metrics.selectPadX).MinHeight(rowH).
			FontSize(metrics.fontSize).FontWeight(Regular).LineHeight(0).
			Child(Text(str.NoMatches).TextColor(th.TextMuted)))
		return wrap
	}
	var lowerQ string
	if query != "" && !s.hasMatchFn() && !s.hasExternalSearch() {
		lowerQ = strings.ToLower(query)
	}
	var optFn func(*Cx, T, OptionState) Element
	if s.extra != nil {
		optFn = s.extra.optionContent
	}
	opaque := sess.ss.ensureOpaque()
	// Filtered mode uses an immutable *selectFilterSnapshot[T]; unfiltered mode
	// passes s.model directly with zero wrapper overhead.
	listEl := List("options", proj.model, func(rowCx *Cx, item T, projIdx int) Element {
		rowKey := proj.keyAt(projIdx)
		if sess.notifier != nil && rowCx != nil && rowKey != "" {
			sess.notifier.trackRowKey(rowCx, rowKey, nil)
		}
		if proj.isHeader(s, projIdx) {
			lbl := s.labelOf(item)
			hdr := Div().Row().AlignItems(Center).PaddingX(metrics.selectPadX).MinHeight(rowH).
				Role(RoleHeading).
				TextRole(TextRoleCaption).TextColor(th.TextMuted).Bold().
				Label(lbl).
				Child(Text(lbl).Truncate())
			hdr.presentational = true
			return hdr
		}
		selected := projIdx == selProjIdx
		highlighted := projIdx == activeProjIdx
		disabled := proj.isDisabled(s, projIdx)
		return s.buildOptionContent(b.w, rowCx, th, sess.full, rowKey, item, rowH, query, lowerQ, optFn, selected, highlighted, disabled, opaque, metrics)
	})
	listEl.Role(RoleListBox).MaxHeight(maxH).PaddingY(4).Selected(selProjIdx)
	if s.hasSections() {
		listEl.SectionHeaders(func(projIdx int) bool {
			return proj.isHeader(s, projIdx)
		})
	}
	if s.extra != nil && s.extra.estRowHeight > 0 {
		listEl.EstimatedRowHeight(s.extra.estRowHeight)
	} else if optFn != nil {
		listEl.EstimatedRowHeight(rowH)
	} else {
		listEl.RowHeight(rowH)
	}
	ps := &popupListSpec{
		ownerID:        ownerID,
		activeRow:      activeProjIdx,
		hasActiveRow:   true,
		customRowStyle: true,
		rowID:          opaque.idOf,
		resolveRowID:   opaque.keyOf,
		rowLabel: func(projIdx int) string {
			it, ok := s.baseItemAt(proj.origIndex(projIdx))
			if !ok {
				return ""
			}
			return s.labelOf(it)
		},
		onSelect: func(cx *Cx, _ int, key string, want bool) {
			if want {
				sess.commitSelection(cx, key, false, true, true, false)
			}
		},
	}
	if proj.snap == nil && s.hasSections() && sess.notifier != nil {
		ps.cacheOwner = any(s)
		ps.sectionCache = sess.ss.ensureSectionCache()
	}
	if s.extra != nil && s.extra.optionDisabled != nil {
		ps.isDisabled = func(projIdx int) bool {
			return proj.isDisabled(s, projIdx)
		}
	}
	listEl.withPopupSpec(ps)
	return listEl
}

func (s *SelectElement[T]) buildOptionContent(
	w *windowRuntime, cx *Cx, th *Theme, full, logicalKey string, item T, rowH float32,
	query, lowerQ string, optFn func(*Cx, T, OptionState) Element,
	selected, highlighted, disabled bool, opaque *selectOpaqueMap, metrics controlMetrics,
) Element {
	optText := s.labelOf(item)
	row := Div().Row().AlignItems(Center).PaddingX(metrics.selectPadX).MinHeight(rowH).Shrink(0)
	if !disabled {
		row.Cursor(CursorPointer)
	} else {
		row.Opacity(0.5).Cursor(CursorDefault)
	}
	if optFn != nil {
		row.presentational = true
		rowID := opaque.idOf(0, logicalKey)
		state := OptionState{Selected: selected, Highlighted: highlighted, Disabled: disabled, Query: query}
		row.localChild(verifyValue(w, "select option:"+full+"/"+rowID, func() Element {
			return optFn(cx, item, state)
		}))
	} else {
		row.presentational = true
		var label Element = Text(optText).Truncate()
		if lowerQ != "" {
			if m, ok := optionMatch(optText, lowerQ); ok && m.End > m.Start {
				label = Rich(MatchedSpans(optText, []TextRange{m}, func(sp TextSpan) TextSpan { return sp.FontWeight(Semibold) })...).Truncate()
			}
		}
		row.FontSize(metrics.fontSize).FontWeight(Regular).LineHeight(0).Child(label)
	}
	if selected {
		row.TextColor(th.Accent).Bold()
	}
	return row
}

// The presented order still contains the closing search field. Move from
// the trigger without focusing the field again, even when wrapping around.
func (w *windowRuntime) tabFromSelect(full string, reverse bool) {
	if w.closed || w.focus != full {
		return
	}
	defer w.refAsk.userMovedFocus()
	f := w.presented
	trigger := f.byID.get(full)
	order := f.focusOrderWith(w.toolbarFocus)
	at := slices.Index(order, trigger)
	if at < 0 {
		if group := f.rovingTabOwner(trigger); group != nil {
			at = slices.IndexFunc(order, func(n *node) bool { return f.rovingTabOwner(n) == group })
		}
	}
	delta := 1
	if reverse {
		delta = -1
		at = max(at, 0)
	}
	all := w.app.effectiveFullKeyboardAccess()
	for step := 1; step <= len(order); step++ {
		target := order[(at+step*delta+len(order))%len(order)]
		if !f.contains(trigger, target) && (all || partialKeyboardFocusTarget(target)) {
			w.moveFocusTo(target)
			return
		}
	}
}

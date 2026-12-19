package ui

import (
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

// OptionDisabled marks items for which isDisabled(item, index) returns true as
// non-interactive. Navigation, typeahead, and confirmation skip disabled items.
func (s *SelectElement[T]) OptionDisabled(isDisabled func(item T, index int) bool) *SelectElement[T] {
	if isDisabled == nil && s.extra == nil {
		return s
	}
	s.ensureExtra().optionDisabled = isDisabled
	return s
}

// OptionContent sets a display-only content builder for dropdown rows. It also
// renders the trigger value when ValueContent is nil. Pass nil to restore the
// default text row.
func (s *SelectElement[T]) OptionContent(fn func(cx *Cx, item T, state OptionState) Element) *SelectElement[T] {
	if fn == nil && s.extra == nil {
		return s
	}
	s.ensureExtra().optionContent = fn
	return s
}

// ValueContent sets the display-only content builder for the trigger's value.
// It runs only when an item is selected (with len(selected) == 1 in single-select
// mode). Pass nil to fall back to OptionContent or the default label text.
func (s *SelectElement[T]) ValueContent(fn func(cx *Cx, selected []T) Element) *SelectElement[T] {
	if fn == nil && s.extra == nil {
		return s
	}
	s.ensureExtra().valueContent = fn
	return s
}

// Searchable places a search field at the top of the open dropdown. Typing
// filters options (or calls OnSearchChange when set).
func (s *SelectElement[T]) Searchable() *SelectElement[T] { s.searchable = true; return s }

// Match overrides the default case-insensitive substring matcher used when
// Searchable is enabled and OnSearchChange is nil.
func (s *SelectElement[T]) Match(fn func(item T, query string) bool) *SelectElement[T] {
	if fn == nil && s.extra == nil {
		return s
	}
	s.ensureExtra().match = fn
	return s
}

// OnSearchChange switches Searchable into external filtering mode: typing calls
// fn with the new query instead of running the built-in Match filter.
func (s *SelectElement[T]) OnSearchChange(fn func(cx *Cx, query string)) *SelectElement[T] {
	if fn == nil && s.extra == nil {
		return s
	}
	s.ensureExtra().onSearchChange = fn
	return s
}

// Placeholder sets the muted text shown in the trigger when no item is selected.
func (s *SelectElement[T]) Placeholder(text string) *SelectElement[T] {
	if text == "" && s.extra == nil {
		return s
	}
	s.ensureExtra().placeholder = text
	return s
}

// Clearable shows a clear button inside the trigger when an item is selected
// and allows clearing via Agent set_value("").
func (s *SelectElement[T]) Clearable(clearable bool) *SelectElement[T] {
	s.clearable = clearable
	return s
}

// EmptyContent overrides the default Strings.NoMatches content shown when no
// options match or the model is empty.
func (s *SelectElement[T]) EmptyContent(el Element) *SelectElement[T] {
	if el == nil && s.extra == nil {
		return s
	}
	s.ensureExtra().emptyContent = el
	return s
}

// PopupMaxHeight sets the maximum height of the option list in logical pixels
// (default 280).
func (s *SelectElement[T]) PopupMaxHeight(px float32) *SelectElement[T] {
	if px <= 0 && s.extra == nil {
		return s
	}
	s.ensureExtra().popupMaxHeight = px
	return s
}

// PopupMinWidth sets the minimum width of the popup surface in logical pixels.
// By default the popup matches the trigger width.
func (s *SelectElement[T]) PopupMinWidth(px float32) *SelectElement[T] {
	if px <= 0 && s.extra == nil {
		return s
	}
	s.ensureExtra().popupMinWidth = px
	return s
}

// EstimatedRowHeight enables variable-height row measurement inside the popup
// virtual list with h as the initial estimate per row.
func (s *SelectElement[T]) EstimatedRowHeight(px float32) *SelectElement[T] {
	if px <= 0 && s.extra == nil {
		return s
	}
	s.ensureExtra().estRowHeight = px
	return s
}

// Loading shows a loading indicator in the popup (centered when empty, or at
// the bottom of the list when options are present).
func (s *SelectElement[T]) Loading(loading bool) *SelectElement[T] {
	s.loading = loading
	return s
}

// Label sets the semantic label.
func (s *SelectElement[T]) Label(label string) *SelectElement[T] {
	s.label, s.hasLabel = label, true
	return s
}

// Invalid marks the select as having failed validation.
func (s *SelectElement[T]) Invalid(invalid bool) *SelectElement[T] {
	s.setInvalid(invalid)
	return s
}

// Disabled makes the select non-interactive.
func (s *SelectElement[T]) Disabled(disabled bool) *SelectElement[T] {
	s.disabled = disabled
	return s
}

func (s *SelectElement[T]) labelOf(item T) string {
	if s.labelFn == nil {
		return ""
	}
	return s.labelFn(item)
}

func (s *SelectElement[T]) isHeaderItem(item T, index int) bool {
	return s.extra != nil && s.extra.sections != nil && s.extra.sections(item, index)
}

func (s *SelectElement[T]) isDisabledItem(item T, index int) bool {
	return s.extra != nil && s.extra.optionDisabled != nil && s.extra.optionDisabled(item, index)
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
	lowerSelect(b *builder, owner View, scope string, direction LayoutDirection) (*DivElement, string)
}

type selectKeyedModel interface {
	indexBySelectKey(key string, hint int) int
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

func newStringListModel(options []string) *stringListModel {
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

func (m *stringListModel) indexBySelectKey(key string, hint int) int {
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
		if len(m.items) > 32 {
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

// selectProjectedModel adapts either the full model or a filtered index slice
// for the popup virtual List while preserving original model indices.
type selectProjectedModel[T any] struct {
	base     ListModel[T]
	filtered bool
	indices  []int
}

func (m selectProjectedModel[T]) Len() int {
	if m.base == nil {
		return 0
	}
	if m.filtered {
		return len(m.indices)
	}
	return m.base.Len()
}

func (m selectProjectedModel[T]) origIndex(i int) int {
	if m.filtered {
		return m.indices[i]
	}
	return i
}

func (m selectProjectedModel[T]) Key(i int) string {
	return m.base.Key(m.origIndex(i))
}

func (m selectProjectedModel[T]) Item(i int) T {
	return m.base.Item(m.origIndex(i))
}

type selectSpec struct {
	options     []string // populated only when normal item count <= maxAgentSelectOptions
	placeholder string
	clearable   bool
	resolve     func(v string) (key string, clearSel bool, errCode string)
	apply       func(cx *Cx, key string, clearSel bool) (ok bool, errCode string)
	close       func()
}

// selectState stores per-instance popup query, active highlight key, filtered
// index cache, section count cache, and opaque row ID mapping.
type selectState struct {
	query     string
	activeKey string

	filteredValid    bool
	filteredQuery    string
	filteredNotifier *ModelNotifier
	filteredStruct   uint64
	filteredKeyVer   uint64
	filteredLen      int
	filtered         []int

	opaqueByKey map[string]string
	keyByOpaque map[string]string
	nextOpaque  uint64

	sections *popupSectionCache
}

func (ss *selectState) opaqueID(logicalKey string) string {
	if ss == nil {
		return "o0"
	}
	if id, ok := ss.opaqueByKey[logicalKey]; ok {
		return id
	}
	if ss.opaqueByKey == nil {
		ss.opaqueByKey = make(map[string]string)
		ss.keyByOpaque = make(map[string]string)
	}
	id := "o" + strconv.FormatUint(ss.nextOpaque, 36)
	ss.nextOpaque++
	ss.opaqueByKey[logicalKey] = id
	ss.keyByOpaque[id] = logicalKey
	return id
}

func (ss *selectState) resolveOpaqueID(rowID string) string {
	if ss == nil {
		return ""
	}
	return ss.keyByOpaque[rowID]
}

func (ss *selectState) resetPopup() {
	if ss == nil {
		return
	}
	ss.query = ""
	ss.activeKey = ""
	ss.filteredValid = false
	ss.filteredQuery = ""
	ss.filteredNotifier = nil
	ss.filtered = nil
	clear(ss.opaqueByKey)
	clear(ss.keyByOpaque)
	ss.nextOpaque = 0
}

func (ss *selectState) ensureSectionCache() *popupSectionCache {
	if ss.sections == nil {
		ss.sections = &popupSectionCache{}
	}
	return ss.sections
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
	if km, ok := any(m).(keyedVersionModel); ok {
		return km.indexByRowKey(key, hint)
	}
	if sm, ok := any(m).(selectKeyedModel); ok {
		return sm.indexBySelectKey(key, hint)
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

func (s *SelectElement[T]) collectAgentOptions(n int) []string {
	if s.disabled || s.model == nil || n == 0 {
		return nil
	}
	hasSections := s.extra != nil && s.extra.sections != nil
	if !hasSections {
		if n > maxAgentSelectOptions {
			return nil
		}
		out := make([]string, n)
		for i := range n {
			out[i] = s.labelOf(s.model.Item(i))
		}
		return out
	}
	out := make([]string, 0, min(n, maxAgentSelectOptions))
	for i := range n {
		it := s.model.Item(i)
		if s.extra.sections(it, i) {
			continue
		}
		if len(out) >= maxAgentSelectOptions {
			return nil
		}
		out = append(out, s.labelOf(it))
	}
	if len(out) == 0 {
		return nil
	}
	return out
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
	if idx := selectIndexOfKey(s.model, n, v, -1); idx >= 0 {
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

func (s *SelectElement[T]) commitKey(cx *Cx, key string, clearSel bool) (ok bool, errCode string) {
	if cx == nil || cx.w == nil || cx.w.closed {
		return false, "not_found"
	}
	if clearSel {
		if !s.clearable {
			return false, "bad_request"
		}
		if s.selectedKey == "" {
			return true, ""
		}
		if s.onSelect != nil {
			var zero T
			s.onSelect(cx, "", zero)
		}
		return true, ""
	}
	n := selectModelLen(s.model)
	idx := selectIndexOfKey(s.model, n, key, -1)
	if idx < 0 || idx >= n {
		return false, "not_found"
	}
	it := s.model.Item(idx)
	if s.isHeaderItem(it, idx) {
		return false, "bad_request"
	}
	if s.isDisabledItem(it, idx) {
		return false, "disabled"
	}
	if s.onSelect != nil && key != s.selectedKey {
		s.onSelect(cx, key, it)
	}
	return true, ""
}

func (s *SelectElement[T]) trackModelReads(b *builder, cx *Cx, notifier *ModelNotifier, open, hasSelected, includeAllRows bool) {
	if notifier == nil || cx == nil {
		return
	}
	notifier.syncBeforeRead(cx)
	if b.w.verifying() || b.w.rechecking {
		return
	}
	notifier.trackSource(cx, &notifier.lenSrc, nil)
	if open || includeAllRows || !hasSelected {
		notifier.trackSource(cx, &notifier.structSrc, nil)
	}
	if s.selectedKey != "" {
		notifier.trackRowKey(cx, s.selectedKey, nil)
	}
	needsAllRows := includeAllRows
	if open && !needsAllRows {
		hasSections := s.extra != nil && s.extra.sections != nil
		builtinSearch := s.searchable && (s.extra == nil || s.extra.onSearchChange == nil)
		needsAllRows = hasSections || builtinSearch
	}
	if needsAllRows {
		ext := notifier.enableRowChanges()
		notifier.trackSource(cx, &ext.changeSrc, nil)
	}
}

func (s *SelectElement[T]) projectModel(ss *selectState, notifier *ModelNotifier, n int, query string) selectProjectedModel[T] {
	external := s.extra != nil && s.extra.onSearchChange != nil
	if query == "" || external || s.model == nil || n == 0 {
		return selectProjectedModel[T]{base: s.model}
	}
	if ss != nil && notifier != nil && ss.filteredValid &&
		ss.filteredNotifier == notifier &&
		ss.filteredStruct == notifier.structVer &&
		ss.filteredKeyVer == notifier.keyChangeVer &&
		ss.filteredLen == n &&
		ss.filteredQuery == query {
		return selectProjectedModel[T]{base: s.model, filtered: true, indices: ss.filtered}
	}
	lowerQ := strings.ToLower(query)
	var matchFn func(T, string) bool
	if s.extra != nil {
		matchFn = s.extra.match
	}
	var filtered []int
	if ss != nil {
		filtered = ss.filtered[:0]
	}
	pendingHeader := -1
	for i := range n {
		it := s.model.Item(i)
		if s.isHeaderItem(it, i) {
			pendingHeader = i
			continue
		}
		var matched bool
		if matchFn != nil {
			matched = matchFn(it, query)
		} else {
			_, matched = optionMatch(s.labelOf(it), lowerQ)
		}
		if !matched {
			continue
		}
		if pendingHeader >= 0 {
			filtered = append(filtered, pendingHeader)
			pendingHeader = -1
		}
		filtered = append(filtered, i)
	}
	if ss != nil {
		ss.filtered = filtered
		ss.filteredValid = notifier != nil
		ss.filteredNotifier = notifier
		ss.filteredQuery = query
		ss.filteredLen = n
		if notifier != nil {
			ss.filteredStruct = notifier.structVer
			ss.filteredKeyVer = notifier.keyChangeVer
		}
	}
	return selectProjectedModel[T]{base: s.model, filtered: true, indices: filtered}
}

func (s *SelectElement[T]) selectableIndex(proj selectProjectedModel[T], i int) bool {
	if i < 0 || i >= proj.Len() {
		return false
	}
	orig := proj.origIndex(i)
	it := proj.base.Item(orig)
	return !s.isHeaderItem(it, orig) && !s.isDisabledItem(it, orig)
}

func (s *SelectElement[T]) nextEnabled(proj selectProjectedModel[T], from, delta int) int {
	n := proj.Len()
	for i := from + delta; i >= 0 && i < n; i += delta {
		if s.selectableIndex(proj, i) {
			return i
		}
	}
	return -1
}

func (s *SelectElement[T]) stepPage(proj selectProjectedModel[T], cur, dir, page int) int {
	n := proj.Len()
	if n == 0 {
		return -1
	}
	target := max(0, min(n-1, max(cur, 0)+dir*page))
	if s.selectableIndex(proj, target) {
		return target
	}
	if i := s.nextEnabled(proj, target, dir); i >= 0 {
		return i
	}
	if i := s.nextEnabled(proj, target, -dir); i >= 0 {
		return i
	}
	if s.selectableIndex(proj, cur) {
		return cur
	}
	return -1
}

func (s *SelectElement[T]) resolveActive(ss *selectState, proj selectProjectedModel[T], selectedIdx int) int {
	if ss == nil || proj.Len() == 0 {
		return -1
	}
	if ss.activeKey != "" {
		if idx := selectIndexOfProj(proj, ss.activeKey, -1); idx >= 0 && s.selectableIndex(proj, idx) {
			return idx
		}
	}
	if selectedIdx >= 0 && s.selectableIndex(proj, selectedIdx) {
		ss.activeKey = proj.Key(selectedIdx)
		return selectedIdx
	}
	first := s.nextEnabled(proj, -1, 1)
	if first >= 0 {
		ss.activeKey = proj.Key(first)
	} else {
		ss.activeKey = ""
	}
	return first
}

func selectIndexOfProj[T any](proj selectProjectedModel[T], key string, hint int) int {
	n := proj.Len()
	if key == "" || n == 0 {
		return -1
	}
	if !proj.filtered {
		return selectIndexOfKey(proj.base, n, key, hint)
	}
	if hint >= 0 && hint < n && proj.Key(hint) == key {
		return hint
	}
	for i := range n {
		if proj.Key(i) == key {
			return i
		}
	}
	return -1
}

// lowerSelect builds the trigger button and, when open, the virtualized option layer.
func (s *SelectElement[T]) lowerSelect(b *builder, owner View, scope string, direction LayoutDirection) (*DivElement, string) {
	th, w := b.th, b.w
	full := joinID(scope, s.id)
	var st *elemState
	var ss *selectState
	if s.id != "" {
		st = w.state(full)
		ss, _ = st.comp.(*selectState)
	}
	open := st != nil && st.open && !s.disabled
	ensureState := func() *selectState {
		if st == nil {
			return nil
		}
		if ss == nil {
			ss = &selectState{}
			st.comp = ss
		}
		return ss
	}
	if open {
		ss = ensureState()
	}
	notifier := selectModelNotifier(s.model)
	dir := s.style.layoutDirection.resolve(direction)
	readCx := b.scopedCallbackContext(owner, "", dir, th, false)
	if notifier != nil {
		notifier.syncBeforeRead(readCx)
	}
	n := selectModelLen(s.model)
	selIdx, selItem, hasSelected := s.resolveSelected(n)
	includeAgentOpts := !s.disabled && n <= maxAgentSelectOptions
	s.trackModelReads(b, readCx, notifier, open, hasSelected, includeAgentOpts)
	valueText := ""
	if hasSelected {
		valueText = s.labelOf(selItem)
	}
	listFullID := joinID(full, "options")
	closeList := func(keyboard bool) {
		if st == nil {
			return
		}
		st.setOpen(false)
		ss.resetPopup()
		w.markDirty()
		if w.focus != full && onOrIn(w.focus, full) {
			w.setFocus(full, keyboard)
		}
	}
	openList := func(cx *Cx, targetKey string, targetIdx int) {
		if st == nil {
			return
		}
		state := ensureState()
		state.resetPopup()
		state.activeKey = targetKey
		st.setOpen(true)
		w.markDirty()
		if s.searchable {
			cx.Focus(joinID(full, "search"))
		}
		if targetIdx >= 0 && targetKey != "" {
			cx.requestScroll(scrollCommand{id: listFullID, kind: scrollCommandIndex, index: targetIdx, rowKey: targetKey})
		}
	}
	chooseKey := func(cx *Cx, key string, keyboard bool) {
		closeList(keyboard)
		if s.searchable && w.focus == "" {
			w.setFocus(full, keyboard)
		}
		if cx == nil || cx.w == nil || cx.w.closed {
			return
		}
		s.commitKey(cx, key, false)
	}
	d := s.buildTrigger(b, th, w, readCx, full, st, valueText, selItem, hasSelected, open, closeList, openList, n)
	placeholder := ""
	if s.extra != nil {
		placeholder = s.extra.placeholder
	}
	d.sel = &selectSpec{
		options:     s.collectAgentOptions(n),
		placeholder: placeholder,
		clearable:   s.clearable,
		resolve:     s.resolveAgentValue,
		apply:       s.commitKey,
		close:       func() { closeList(false) },
	}
	if !open {
		d.onKeyDown = s.makeClosedKeyHandler(full, n, selIdx, openList)
		return d, valueText
	}
	query := ""
	if s.searchable {
		query = strings.TrimSpace(ss.query)
	}
	proj := s.projectModel(ss, notifier, n, query)
	selProjIdx := -1
	if hasSelected {
		selProjIdx = selectIndexOfProj(proj, s.selectedKey, selIdx)
	}
	activeProjIdx := s.resolveActive(ss, proj, selProjIdx)
	rowH := defaultSelectRowHeight * b.controlHeightScale(&s.style)
	maxH := s.popupMaxHeight()
	page := max(1, int(maxH/max(1, rowH))-1)
	moveActive := func(cx *Cx, next int) {
		if next < 0 || next >= proj.Len() {
			return
		}
		key := proj.Key(next)
		ss.activeKey = key
		cx.requestScroll(scrollCommand{id: listFullID, kind: scrollCommandIndex, index: next, rowKey: key})
		cx.w.markDirty()
	}
	openKey := s.makeOpenKeyHandler(full, proj, page, func() int { return activeProjIdx }, moveActive, chooseKey, closeList)
	if !s.searchable {
		d.onKeyDown = openKey
	}
	layer := s.buildPopupLayer(b, th, full, query, rowH, maxH, proj, selProjIdx, activeProjIdx, ss, notifier, openKey, chooseKey, closeList)
	d.children = append(d.children, layer)
	return d, valueText
}

func (s *SelectElement[T]) buildTrigger(
	b *builder, th *Theme, w *windowRuntime, cx *Cx, full string, st *elemState,
	valueText string, selItem T, hasSelected, open bool,
	closeList func(bool), openList func(*Cx, string, int), n int,
) *DivElement {
	d := &DivElement{base: s.base, focusable: true}
	d.role = RoleComboBox
	if st != nil {
		d.Expanded(open)
		d.onClick = func(cx *Cx) {
			if st.open {
				closeList(false)
				return
			}
			fullProj := selectProjectedModel[T]{base: s.model}
			idx, _, ok := s.resolveSelected(n)
			targetIdx, targetKey := -1, ""
			if ok && s.selectableIndex(fullProj, idx) {
				targetIdx, targetKey = idx, s.selectedKey
			} else if first := s.nextEnabled(fullProj, -1, 1); first >= 0 {
				targetIdx, targetKey = first, fullProj.Key(first)
			}
			openList(cx, targetKey, targetIdx)
		}
	}
	invalid := s.isInvalid()
	def := &Style{}
	def.Row().AlignItems(Center).JustifyContent(SpaceBetween).Gap(8).
		Height(th.ControlHeight*b.controlHeightScale(&s.style)).PaddingX(10).Radius(th.Radius).
		Border(1, invalidBorderColor(th, invalid)).Background(th.Surface).TextColor(th.Text).
		applyBodyDefaults(th).Cursor(CursorPointer).MinWidth(80)
	th.fastTransition(def)
	d.defaults = def
	d.flags |= divSingleLineTextControl
	d.defStates = inputFocusStates(th, invalid,
		[]func(*Style){func(st *Style) { st.Background(th.SurfaceHover) }},
		[]func(*Style){func(st *Style) { st.Opacity(0.5).Cursor(CursorDefault) }},
	)
	value := s.buildTriggerValue(w, cx, th, full, valueText, selItem, hasSelected)
	d.children = append(d.children, value)
	if s.clearable && hasSelected && !s.disabled {
		str := b.appStrings()
		clearBtn := Div().ID("clear").Role(RoleButton).Label(str.Clear).
			Width(18).Height(18).Shrink(0).Radius(th.RadiusSmall).
			AlignItems(Center).JustifyContent(Center).Cursor(CursorPointer).
			HoverStyle(func(st *Style) { st.Background(th.SurfaceHover) }).
			ActiveStyle(func(st *Style) { st.Background(th.SurfaceActive) }).
			OnClick(func(cx *Cx) {
				closeList(false)
				if cx.w.focus != full && onOrIn(cx.w.focus, full) {
					cx.w.setFocus(full, cx.w.focusVisible)
				}
				s.commitKey(cx, "", true)
			}).
			Child(Icon(IconClose).FontSize(12).TextColor(th.TextMuted))
		d.children = append(d.children, clearBtn)
	}
	d.children = append(d.children, Icon(IconChevronDown).FontSize(14).TextColor(th.TextMuted).Shrink(0))
	return d
}

func (s *SelectElement[T]) buildTriggerValue(w *windowRuntime, cx *Cx, th *Theme, full, valueText string, selItem T, hasSelected bool) Element {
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
			return optFn(cx, selItem, OptionState{Selected: true})
		}))
		return box
	}
	return (&TextElement{text: valueText}).Truncate().MinWidth(0)
}

func (s *SelectElement[T]) makeClosedKeyHandler(full string, n, selIdx int, openList func(*Cx, string, int)) func(*Cx, KeyEvent) bool {
	return func(cx *Cx, e KeyEvent) bool {
		if cx.w.focus != full {
			return false
		}
		fullProj := selectProjectedModel[T]{base: s.model}
		switch {
		case e.Mods == 0 && (e.Key == KeyEnter || e.Key == KeySpace),
			e.Mods == ModAlt && e.Key == KeyDown:
			targetIdx, targetKey := -1, ""
			if selIdx >= 0 && s.selectableIndex(fullProj, selIdx) {
				targetIdx, targetKey = selIdx, s.selectedKey
			} else if first := s.nextEnabled(fullProj, -1, 1); first >= 0 {
				targetIdx, targetKey = first, fullProj.Key(first)
			}
			openList(cx, targetKey, targetIdx)
			return true
		case e.Mods == 0 && (e.Key == KeyUp || e.Key == KeyDown):
			delta := 1
			if e.Key == KeyUp {
				delta = -1
			}
			var targetIdx int
			if selIdx >= 0 {
				targetIdx = s.nextEnabled(fullProj, selIdx, delta)
				if targetIdx < 0 && s.selectableIndex(fullProj, selIdx) {
					targetIdx = selIdx
				}
			} else if delta > 0 {
				targetIdx = s.nextEnabled(fullProj, -1, 1)
			} else {
				targetIdx = s.nextEnabled(fullProj, n, -1)
			}
			targetKey := ""
			if targetIdx >= 0 {
				targetKey = fullProj.Key(targetIdx)
			}
			openList(cx, targetKey, targetIdx)
			return true
		case s.onSelect == nil || n == 0:
			return false
		default:
			i, ok := cx.w.typeahead(full, e, n, selIdx, func(i int) string {
				if !s.selectableIndex(fullProj, i) {
					return ""
				}
				return s.labelOf(fullProj.base.Item(i))
			})
			if !ok {
				return false
			}
			if i >= 0 {
				s.commitKey(cx, fullProj.Key(i), false)
			}
			return true
		}
	}
}

func (s *SelectElement[T]) makeOpenKeyHandler(
	full string, proj selectProjectedModel[T], page int,
	getActive func() int, moveActive func(*Cx, int),
	chooseKey func(*Cx, string, bool), closeList func(bool),
) func(*Cx, KeyEvent) bool {
	return func(cx *Cx, e KeyEvent) bool {
		if e.Key == KeyTab && e.Mods&^ModShift == 0 {
			closeList(true)
			if s.searchable {
				cx.w.tabFromSelect(full, e.Mods == ModShift)
				return true
			}
			return false
		}
		if e.Mods != 0 {
			return false
		}
		cur := getActive()
		switch e.Key {
		case KeyDown, KeyUp:
			if proj.Len() == 0 {
				return true
			}
			delta := 1
			if e.Key == KeyUp {
				delta = -1
			}
			next := s.nextEnabled(proj, cur, delta)
			if cur < 0 && delta < 0 {
				next = s.nextEnabled(proj, proj.Len(), -1)
			}
			if next >= 0 {
				moveActive(cx, next)
			}
			return true
		case KeyHome:
			if first := s.nextEnabled(proj, -1, 1); first >= 0 {
				moveActive(cx, first)
			}
			return true
		case KeyEnd:
			if last := s.nextEnabled(proj, proj.Len(), -1); last >= 0 {
				moveActive(cx, last)
			}
			return true
		case KeyPageDown:
			if next := s.stepPage(proj, cur, 1, page); next >= 0 {
				moveActive(cx, next)
			}
			return true
		case KeyPageUp:
			if next := s.stepPage(proj, cur, -1, page); next >= 0 {
				moveActive(cx, next)
			}
			return true
		case KeyEnter:
			if cur >= 0 && s.selectableIndex(proj, cur) {
				chooseKey(cx, proj.Key(cur), true)
			}
			return true
		case KeySpace:
			if s.searchable {
				return false
			}
			if cur >= 0 && s.selectableIndex(proj, cur) {
				chooseKey(cx, proj.Key(cur), true)
			}
			return true
		default:
			if s.searchable {
				return false
			}
			i, ok := cx.w.typeahead(full, e, proj.Len(), cur, func(i int) string {
				if !s.selectableIndex(proj, i) {
					return ""
				}
				return s.labelOf(proj.base.Item(proj.origIndex(i)))
			})
			if !ok {
				return false
			}
			if i >= 0 {
				moveActive(cx, i)
			}
			return true
		}
	}
}

func (s *SelectElement[T]) autoPopupMinWidth(b *builder, th *Theme, proj selectProjectedModel[T]) float32 {
	explicit := s.popupMinWidth()
	if b.fonts == nil || proj.Len() == 0 || proj.Len() > maxAgentSelectOptions {
		return explicit
	}
	var widest string
	for i := range proj.Len() {
		lbl := s.labelOf(proj.base.Item(proj.origIndex(i)))
		if len(lbl) > len(widest) {
			widest = lbl
		}
	}
	if widest == "" {
		return explicit
	}
	ts := textStyle{size: th.FontSize, weight: Regular, lineHeight: 1}
	ts.fixedTextScale = b.fixedTextScale
	st, opt := b.textOptions(ts, 0)
	opt.Wrap = false
	p := b.fonts.Layout(widest, st, opt)
	autoW := p.Width + 28 // horizontal padding (20) + border (2) + weight/rounding slack (6)
	return max(explicit, autoW)
}

func (s *SelectElement[T]) buildPopupLayer(
	b *builder, th *Theme, full, query string, rowH, maxH float32,
	proj selectProjectedModel[T], selProjIdx, activeProjIdx int,
	ss *selectState, notifier *ModelNotifier,
	openKey func(*Cx, KeyEvent) bool, chooseKey func(*Cx, string, bool), closeList func(bool),
) *AnchoredElement {
	str := b.appStrings()
	ownerID := full
	if s.searchable {
		ownerID = joinID(full, "search")
	}
	listBody := s.buildPopupList(b, th, full, ownerID, query, rowH, maxH, proj, selProjIdx, activeProjIdx, ss, notifier, chooseKey, str)
	minW := s.autoPopupMinWidth(b, th, proj)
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
		popupStyle.Background(th.Surface).Border(1, th.Border).Radius(th.Radius)
		if minW > 0 {
			popupStyle.MinWidth(minW)
		}
	} else {
		box := Div().Column().Background(th.Surface).Border(1, th.Border).Radius(th.Radius)
		if s.searchable {
			tf := &TextFieldElement{value: ss.query, placeholder: str.SearchPlaceholder,
				onChange: func(cx *Cx, v string) {
					ss.query = v
					ss.activeKey = ""
					if s.extra != nil && s.extra.onSearchChange != nil {
						s.extra.onSearchChange(cx, v)
					}
					cx.w.markDirty()
				}}
			tf.id = "search"
			search := tf.lowerWithScaled(th, ss.query, nil, b.controlHeightScale(&s.style))
			search.tf.dynamicValue = true
			search.Margin(4).Shrink(0).TextRole(TextRoleBody)
			search.tf.onKey = openKey
			box.Child(search)
		}
		box.Child(listBody)
		if s.loading && proj.Len() > 0 {
			box.Child(Div().Row().AlignItems(Center).JustifyContent(Center).PaddingY(4).Shrink(0).Child(Spinner()))
		}
		if minW > 0 {
			box.MinWidth(minW)
		}
		box.attrs().exposure = semanticChildrenOnly
		popup, popupStyle = box, box.styleRef()
	}
	popupMotionStyle(popupStyle, th)
	layer := Anchored(popup).MatchWidth().OnDismiss(func(*Cx) { closeList(true) })
	layer.popup, layer.triggerID = true, full
	if wrapPopup {
		layer.motionID = "select-popup"
	}
	return layer
}

func (s *SelectElement[T]) buildPopupList(
	b *builder, th *Theme, full, ownerID, query string, rowH, maxH float32,
	proj selectProjectedModel[T], selProjIdx, activeProjIdx int,
	ss *selectState, notifier *ModelNotifier,
	chooseKey func(*Cx, string, bool), str *Strings,
) Element {
	if proj.Len() == 0 {
		wrap := Div().ID("options").Column().PaddingY(4).MaxHeight(maxH)
		if s.loading {
			wrap.Child(Div().Row().AlignItems(Center).JustifyContent(Center).PaddingX(10).MinHeight(rowH).
				Child(Spinner()))
			return wrap
		}
		if s.extra != nil && s.extra.emptyContent != nil {
			wrap.Child(s.extra.emptyContent)
			return wrap
		}
		wrap.Child(Div().Row().AlignItems(Center).PaddingX(10).MinHeight(rowH).TextRole(TextRoleBody).
			Child(Text(str.NoMatches).TextColor(th.TextMuted)))
		return wrap
	}
	var lowerQ string
	if query != "" && (s.extra == nil || s.extra.match == nil) && (s.extra == nil || s.extra.onSearchChange == nil) {
		lowerQ = strings.ToLower(query)
	}
	var optFn func(*Cx, T, OptionState) Element
	if s.extra != nil {
		optFn = s.extra.optionContent
	}
	listEl := List("options", proj, func(rowCx *Cx, item T, projIdx int) Element {
		origIdx := proj.origIndex(projIdx)
		if notifier != nil && rowCx != nil {
			notifier.trackRowKey(rowCx, proj.Key(projIdx), nil)
		}
		if s.isHeaderItem(item, origIdx) {
			return Div().Row().AlignItems(Center).PaddingX(10).MinHeight(rowH).
				TextRole(TextRoleCaption).TextColor(th.TextMuted).Bold().
				Child(Text(s.labelOf(item)).Truncate())
		}
		selected := projIdx == selProjIdx
		highlighted := projIdx == activeProjIdx
		disabled := s.isDisabledItem(item, origIdx)
		return s.buildOptionContent(b.w, rowCx, th, full, proj.Key(projIdx), item, rowH, query, lowerQ, optFn, selected, highlighted, disabled, ss)
	})
	listEl.Role(RoleListBox).MaxHeight(maxH).PaddingY(4).Selected(selProjIdx)
	if s.extra != nil && s.extra.sections != nil {
		listEl.SectionHeaders(func(projIdx int) bool {
			origIdx := proj.origIndex(projIdx)
			return s.isHeaderItem(proj.base.Item(origIdx), origIdx)
		})
	}
	if s.extra != nil && s.extra.estRowHeight > 0 {
		listEl.EstimatedRowHeight(s.extra.estRowHeight)
	} else if optFn != nil {
		listEl.EstimatedRowHeight(rowH)
	} else {
		listEl.RowHeight(rowH)
	}
	listEl.OnSelect(func(cx *Cx, projIdx int) {
		if projIdx >= 0 && projIdx < proj.Len() {
			chooseKey(cx, proj.Key(projIdx), false)
		}
	})
	ps := &popupListSpec{
		ownerID:        ownerID,
		activeRow:      activeProjIdx,
		hasActiveRow:   true,
		customRowStyle: true,
		rowID:          func(_ int, key string) string { return ss.opaqueID(key) },
		resolveRowID:   ss.resolveOpaqueID,
		rowLabel:       func(projIdx int) string { return s.labelOf(proj.base.Item(proj.origIndex(projIdx))) },
		onOptionClick:  func(cx *Cx, _ int, key string) { chooseKey(cx, key, false) },
		sectionCache:   ss.ensureSectionCache(),
	}
	if s.extra != nil && s.extra.optionDisabled != nil {
		ps.isDisabled = func(projIdx int) bool {
			origIdx := proj.origIndex(projIdx)
			return s.isDisabledItem(proj.base.Item(origIdx), origIdx)
		}
	}
	listEl.withPopupSpec(ps)
	return listEl
}

func (s *SelectElement[T]) buildOptionContent(
	w *windowRuntime, cx *Cx, th *Theme, full, logicalKey string, item T, rowH float32,
	query, lowerQ string, optFn func(*Cx, T, OptionState) Element,
	selected, highlighted, disabled bool, ss *selectState,
) Element {
	optText := s.labelOf(item)
	row := Div().Row().AlignItems(Center).PaddingX(10).MinHeight(rowH).Shrink(0)
	if !disabled {
		row.Cursor(CursorPointer)
	} else {
		row.Opacity(0.5).Cursor(CursorDefault)
	}
	if highlighted && !disabled {
		row.Background(th.SurfaceHover)
	}
	if optFn != nil {
		row.presentational = true
		rowID := ss.opaqueID(logicalKey)
		state := OptionState{Selected: selected, Highlighted: highlighted, Disabled: disabled, Query: query}
		row.localChild(verifyValue(w, "select option:"+full+"/"+rowID, func() Element {
			return optFn(cx, item, state)
		}))
	} else {
		var label Element = Text(optText).Truncate()
		if lowerQ != "" {
			if m, ok := optionMatch(optText, lowerQ); ok && m.End > m.Start {
				label = Rich(MatchedSpans(optText, []TextRange{m}, func(sp TextSpan) TextSpan { return sp.FontWeight(Semibold) })...).Truncate()
			}
		}
		row.TextRole(TextRoleBody).Child(label)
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

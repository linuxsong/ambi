package widgets

import (
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/core"
)

const maxMenuDepth = 8 // depths 0..7 (8 menu levels total)

type menuItemKind uint8

const (
	menuItemNormal menuItemKind = iota
	menuItemCheckbox
	menuItemRadio
	menuItemRadioGroup
)

// MenuItem describes one entry in a cross-platform popup menu used by
// ContextMenu, MenuButton, and Toolbar overflow menus.
// Desktop-specific menu roles belong in the desktop package rather than widgets.
type MenuItem struct {
	ID          string
	Title       string
	Subtitle    string
	Icon        core.Element
	Keys        string
	Separator   bool
	Destructive bool
	Disabled    bool
	Action      core.ActionCall
	OnSelect    func(cx *core.Cx)
	Items       []MenuItem

	// Unexported fields populated by MenuSection, MenuCheckboxItem, and MenuRadioGroup.
	section      bool
	kind         menuItemKind
	checked      bool
	group        *menuRadioGroup
	radioGroup   *menuRadioGroup
	radioGroupID string
	radioIndex   int
	radioCount   int
	srcIndex     int
}

// MenuSeparator is a horizontal divider entry in a menu's item list.
var MenuSeparator = MenuItem{Separator: true}

type menuRadioOption struct {
	item    MenuItem
	checked bool
}

type menuRadioGroup struct {
	id      string
	options []menuRadioOption
}

// MenuSection returns a non-interactive section heading inside a menu.
// It cannot be focused or activated and is skipped by keyboard navigation.
func MenuSection(title string) MenuItem {
	return MenuItem{Title: title, section: true}
}

// MenuSubmenu returns a submenu item containing items. Nesting deeper than
// eight menu levels is truncated during normalization.
func MenuSubmenu(title string, items ...MenuItem) MenuItem {
	if items == nil {
		items = []MenuItem{}
	}
	return MenuItem{Title: title, Items: slices.Clone(items)}
}

// MenuCheckboxItem returns a checkable menu item with the given checked state.
// Invalid combinations (wrapping a separator, section header, submenu, another
// checkbox item, or a radio group) drop the invalid checkable flag.
func MenuCheckboxItem(checked bool, item MenuItem) MenuItem {
	switch item.kind {
	case menuItemRadioGroup:
		return item
	case menuItemCheckbox:
		item.kind, item.checked = menuItemNormal, false
		return item
	case menuItemNormal, menuItemRadio:
	}
	if item.Separator || item.section || item.Items != nil {
		item.kind, item.checked = menuItemNormal, false
		return item
	}
	item.kind = menuItemCheckbox
	item.checked = checked
	return item
}

// MenuRadioGroupBuilder constructs a controlled mutually exclusive group of
// radio menu items. Add choices with Item, optionally call ID and Disabled,
// and finish with Action or OnSelect.
type MenuRadioGroupBuilder[T comparable] struct {
	id           string
	selected     T
	uncomparable bool
	disabled     bool
	seen         []T
	values       []T
	options      []menuRadioOption
}

// MenuRadioGroup starts a controlled mutually exclusive group of menu items.
// The choice whose value equals selected is checked; if none matches (or if
// selected or a choice value is dynamically uncomparable at runtime), no choice
// is checked. Call ID to assign an explicit group identifier and finish the
// group with Action or OnSelect.
func MenuRadioGroup[T comparable](selected T) *MenuRadioGroupBuilder[T] {
	return &MenuRadioGroupBuilder[T]{
		selected:     selected,
		uncomparable: !core.IsComparable(selected),
	}
}

// ID sets the explicit identifier for the radio group container.
func (g *MenuRadioGroupBuilder[T]) ID(id string) *MenuRadioGroupBuilder[T] {
	if g == nil {
		return nil
	}
	g.id = id
	return g
}

func sanitizeRadioOption(item *MenuItem) {
	switch item.kind {
	case menuItemCheckbox, menuItemRadio:
		item.kind, item.checked = menuItemNormal, false
	case menuItemNormal, menuItemRadioGroup:
	}
	item.Action = nil
	item.OnSelect = nil
	item.Items = nil
	item.Separator = false
	item.section = false
}

// Item adds a radio choice with value to the group.
func (g *MenuRadioGroupBuilder[T]) Item(value T, item MenuItem) *MenuRadioGroupBuilder[T] {
	if g == nil || item.kind == menuItemRadioGroup {
		return g
	}
	sanitizeRadioOption(&item)

	checked := false
	if !core.IsComparable(value) {
		g.uncomparable = true
		for i := range g.options {
			g.options[i].checked = false
		}
	} else if !g.uncomparable {
		if slices.Contains(g.seen, value) {
			item.Keys = ""
		} else {
			g.seen = append(g.seen, value)
			checked = value == g.selected
		}
	}
	g.values = append(g.values, value)
	g.options = append(g.options, menuRadioOption{item: item, checked: checked})
	return g
}

// Disabled disables or enables the whole radio group.
func (g *MenuRadioGroupBuilder[T]) Disabled(disabled bool) *MenuRadioGroupBuilder[T] {
	if g == nil {
		return nil
	}
	g.disabled = disabled
	return g
}

// Action finishes the radio group, dispatching a.With(value) when a choice is selected.
func (g *MenuRadioGroupBuilder[T]) Action(a *core.ActionOf[T]) MenuItem {
	if g == nil {
		return MenuItem{}
	}
	opts := make([]menuRadioOption, len(g.options))
	for i := range g.options {
		opt := g.options[i]
		if a != nil {
			opt.item.Action = a.With(g.values[i])
		}
		opts[i] = opt
	}
	return MenuItem{
		Disabled: g.disabled,
		kind:     menuItemRadioGroup,
		group: &menuRadioGroup{
			id:      g.id,
			options: opts,
		},
	}
}

// OnSelect finishes the radio group, invoking fn(cx, value) when a choice is selected.
func (g *MenuRadioGroupBuilder[T]) OnSelect(fn func(cx *core.Cx, value T)) MenuItem {
	if g == nil {
		return MenuItem{}
	}
	opts := make([]menuRadioOption, len(g.options))
	for i := range g.options {
		opt := g.options[i]
		if fn != nil {
			v := g.values[i]
			opt.item.OnSelect = func(cx *core.Cx) { fn(cx, v) }
		}
		opts[i] = opt
	}
	return MenuItem{
		Disabled: g.disabled,
		kind:     menuItemRadioGroup,
		group: &menuRadioGroup{
			id:      g.id,
			options: opts,
		},
	}
}

// cloneMenuItems deep-copies items while preserving nil vs non-nil empty slices
// so empty submenus ([]MenuItem{}) remain distinguishable from leaf items (nil).
func cloneMenuItems(items []MenuItem) []MenuItem {
	if items == nil {
		return nil
	}
	if len(items) == 0 {
		return []MenuItem{}
	}
	out := make([]MenuItem, len(items))
	copy(out, items)
	for i := range out {
		if out[i].Items != nil {
			out[i].Items = cloneMenuItems(out[i].Items)
		}
	}
	return out
}

func hasNormalizedVisibleContent(items []MenuItem) bool {
	for i := range items {
		it := &items[i]
		if it.Separator {
			continue
		}
		if it.kind == menuItemRadioGroup {
			if it.group != nil && len(it.group.options) > 0 {
				return true
			}
			continue
		}
		return true
	}
	return false
}

func hasUsableMenuItems(items []MenuItem) bool {
	_, ok := usableMenuItems(items)
	return ok
}

func menuItemHasInvalidCheckbox(it *MenuItem) bool {
	return it.kind == menuItemCheckbox && (it.Items != nil || it.Separator || it.section)
}

func menuNeedsNormalizeAt(items []MenuItem, depth int) bool {
	seenVisible := false
	pendingSep := false
	for i := range items {
		it := &items[i]
		if it.kind == menuItemRadioGroup || menuItemHasInvalidCheckbox(it) {
			return true
		}
		if it.Separator {
			if it.Items != nil || !seenVisible || pendingSep {
				return true
			}
			pendingSep = true
			continue
		}
		pendingSep = false
		seenVisible = true
		if it.section {
			if it.Items != nil {
				return true
			}
			continue
		}
		if it.Items != nil && (depth+1 >= maxMenuDepth || menuNeedsNormalizeAt(it.Items, depth+1)) {
			return true
		}
	}
	return pendingSep
}

// normalizeMenuItems expands radio groups, sanitizes invalid checkboxes, trims
// leading/trailing/consecutive separators, and enforces maxMenuDepth without
// mutating items in place.
func normalizeMenuItems(items []MenuItem) []MenuItem {
	return normalizeMenuItemsAt(items, 0)
}

func usableMenuItems(items []MenuItem) ([]MenuItem, bool) {
	norm := normalizeMenuItems(items)
	return norm, len(norm) > 0
}

func normalizeMenuItemsAt(items []MenuItem, depth int) []MenuItem {
	if !menuNeedsNormalizeAt(items, depth) {
		return items
	}
	out := make([]MenuItem, 0, len(items))
	seenVisible := false
	pendingSep := false
	for srcIdx := range items {
		it := items[srcIdx]
		if menuItemHasInvalidCheckbox(&it) {
			it.kind, it.checked = menuItemNormal, false
		}
		if it.Separator {
			if seenVisible {
				pendingSep = true
			}
			continue
		}
		if it.kind == menuItemRadioGroup {
			if it.group == nil || len(it.group.options) == 0 {
				continue
			}
			if pendingSep {
				out = append(out, MenuSeparator)
				pendingSep = false
			}
			out = appendExpandedRadioGroup(out, &it, srcIdx)
			seenVisible = true
			continue
		}
		if pendingSep {
			out = append(out, MenuSeparator)
			pendingSep = false
		}
		if it.srcIndex == 0 {
			it.srcIndex = srcIdx + 1
		}
		if it.section {
			it.Items = nil
			out = append(out, it)
			seenVisible = true
			continue
		}
		if it.Items != nil {
			normalizeSubmenuItem(&it, depth)
		}
		out = append(out, it)
		seenVisible = true
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func appendExpandedRadioGroup(out []MenuItem, it *MenuItem, srcIdx int) []MenuItem {
	grp := it.group
	// Allocate a distinct identity per expansion so reusing the same group
	// value twice in one menu level produces separate RoleGroup containers.
	groupID := &menuRadioGroup{id: grp.id}
	for optIdx := range grp.options {
		o := grp.options[optIdx].item
		o.Disabled = o.Disabled || it.Disabled
		o.kind = menuItemRadio
		o.checked = grp.options[optIdx].checked
		o.radioGroup = groupID
		o.radioGroupID = grp.id
		o.radioIndex = optIdx
		o.radioCount = len(grp.options)
		o.srcIndex = srcIdx + 1
		out = append(out, o)
	}
	return out
}

func normalizeSubmenuItem(it *MenuItem, depth int) {
	if depth+1 >= maxMenuDepth {
		if !hasNormalizedVisibleContent(it.Items) {
			// At the depth ceiling, collapse an empty submenu to a disabled leaf
			// so normalization is idempotent with menuNeedsNormalizeAt.
			it.Items = nil
			it.Disabled = true
			return
		}
		it.Items = nil
		return
	}
	sub := normalizeMenuItemsAt(it.Items, depth+1)
	if len(sub) == 0 {
		it.Items = []MenuItem{}
		return
	}
	it.Items = sub
}

func menuItemChoosable(it *MenuItem) bool {
	return !it.Separator && !it.section && !it.Disabled && (it.Items == nil || len(it.Items) > 0)
}

func menuStep(items []MenuItem, from, dir int) int {
	n := len(items)
	if n == 0 {
		return -1
	}
	for k := 1; k <= n; k++ {
		j := ((from+dir*k)%n + n) % n
		if menuItemChoosable(&items[j]) {
			return j
		}
	}
	return -1
}

type resolvedMenuIDs struct {
	rows   []string // raw unescaped node ID passed to Div.ID
	groups []string // raw unescaped radio group container ID passed to WithScopeID
	full   []string // collision-free escaped internal key ("r:<row>" or "g:<grp>/<row>")
	stable []bool   // true only when explicit ID won uniqueness competition with zero conflicts
}

type menuItemToken struct {
	fullID string
	stable bool
	epoch  uint64 // always 0 when stable==true; otherwise layer structEpoch/viewEpoch
}

func tokenFor(ids resolvedMenuIDs, i int, epoch uint64) menuItemToken {
	if i < 0 || i >= len(ids.full) {
		return menuItemToken{}
	}
	if ids.stable[i] {
		return menuItemToken{fullID: ids.full[i], stable: true, epoch: 0}
	}
	return menuItemToken{fullID: ids.full[i], stable: false, epoch: epoch}
}

func resolveToken(tok menuItemToken, ids resolvedMenuIDs, epoch uint64) (int, bool) {
	if tok.fullID == "" {
		return -1, false
	}
	if !tok.stable && tok.epoch != epoch {
		return -1, false
	}
	for i := range ids.full {
		if ids.full[i] == tok.fullID && ids.stable[i] == tok.stable {
			return i, true
		}
	}
	return -1, false
}

func preferredRegularID(it *MenuItem, i int) (pref string, explicit bool) {
	if it.ID != "" {
		return it.ID, true
	}
	if it.srcIndex > 0 {
		return "item" + strconv.Itoa(it.srcIndex-1), false
	}
	return "item" + strconv.Itoa(i), false
}

func preferredGroupID(it *MenuItem, i int) (pref string, explicit bool) {
	if it.radioGroupID != "" {
		return it.radioGroupID, true
	}
	if it.srcIndex > 0 {
		return "group" + strconv.Itoa(it.srcIndex-1), false
	}
	return "group" + strconv.Itoa(i), false
}

func preferredOptionID(it *MenuItem) (pref string, explicit bool) {
	if it.ID != "" {
		return it.ID, true
	}
	return "item" + strconv.Itoa(it.radioIndex), false
}

func claimUniqueID(seen map[string]struct{}, preferred, fallbackPrefix string, index int) string {
	candidate := preferred
	if candidate == "" {
		candidate = fallbackPrefix + strconv.Itoa(index)
	}
	if _, dup := seen[candidate]; dup {
		base := fallbackPrefix + strconv.Itoa(index)
		candidate = base
		for suffix := 1; ; suffix++ {
			if _, exists := seen[candidate]; !exists {
				break
			}
			candidate = base + "_" + strconv.Itoa(suffix)
		}
	}
	seen[candidate] = struct{}{}
	return candidate
}

// resolveUniqueMenuIDs runs a two-pass competition scan so explicit IDs that
// collide with either another explicit ID or a synthetic fallback lose
// stability together, while uncontested explicit radio group options remain
// stable across reorders.
func resolveUniqueMenuIDs(items []MenuItem) resolvedMenuIDs {
	res := resolvedMenuIDs{
		rows:   make([]string, len(items)),
		groups: make([]string, len(items)),
		full:   make([]string, len(items)),
		stable: make([]bool, len(items)),
	}
	topPrefCount := make(map[string]int, len(items))
	optPrefCount := make(map[*menuRadioGroup]map[string]int)
	countedGroups := make(map[*menuRadioGroup]struct{})

	for i := range items {
		it := &items[i]
		if it.Separator {
			continue
		}
		if it.radioGroup != nil {
			if _, done := countedGroups[it.radioGroup]; !done {
				countedGroups[it.radioGroup] = struct{}{}
				gPref, _ := preferredGroupID(it, i)
				topPrefCount[gPref]++
				optPrefCount[it.radioGroup] = make(map[string]int, it.radioCount)
			}
			oPref, _ := preferredOptionID(it)
			optPrefCount[it.radioGroup][oPref]++
			continue
		}
		pref, _ := preferredRegularID(it, i)
		topPrefCount[pref]++
	}

	seenTop := make(map[string]struct{}, len(items))
	groupIDs := make(map[*menuRadioGroup]string, len(countedGroups))
	groupStable := make(map[*menuRadioGroup]bool, len(countedGroups))
	groupOpts := make(map[*menuRadioGroup]map[string]struct{}, len(countedGroups))

	for i := range items {
		it := &items[i]
		if it.Separator {
			continue
		}
		if it.radioGroup != nil {
			gid, ok := groupIDs[it.radioGroup]
			if !ok {
				gPref, gExp := preferredGroupID(it, i)
				gid = claimUniqueID(seenTop, gPref, "group", i)
				groupIDs[it.radioGroup] = gid
				groupStable[it.radioGroup] = gExp && topPrefCount[gPref] == 1 && gid == gPref
				groupOpts[it.radioGroup] = make(map[string]struct{}, it.radioCount)
			}
			oPref, oExp := preferredOptionID(it)
			optID := claimUniqueID(groupOpts[it.radioGroup], oPref, "item", it.radioIndex)
			res.groups[i] = gid
			res.rows[i] = optID
			res.full[i] = "g:" + core.EscapePathSegment(gid) + "/" + core.EscapePathSegment(optID)
			res.stable[i] = groupStable[it.radioGroup] && oExp && optPrefCount[it.radioGroup][oPref] == 1 && optID == oPref
			continue
		}
		pref, exp := preferredRegularID(it, i)
		id := claimUniqueID(seenTop, pref, "item", i)
		res.rows[i] = id
		res.full[i] = "r:" + core.EscapePathSegment(id)
		res.stable[i] = exp && topPrefCount[pref] == 1 && id == pref
	}
	return res
}

type menuItemDesc struct {
	kind         menuItemKind
	separator    bool
	section      bool
	disabled     bool
	fullID       string
	stable       bool
	groupID      string
	hasSubmenu   bool
	submenuEmpty bool
	choosable    bool
	title        string
}

func buildMenuItemsDesc(items []MenuItem, ids resolvedMenuIDs) []menuItemDesc {
	if len(items) == 0 {
		return nil
	}
	desc := make([]menuItemDesc, len(items))
	for i := range items {
		it := &items[i]
		desc[i] = menuItemDesc{
			kind:         it.kind,
			separator:    it.Separator,
			section:      it.section,
			disabled:     it.Disabled,
			fullID:       ids.full[i],
			stable:       ids.stable[i],
			groupID:      ids.groups[i],
			hasSubmenu:   it.Items != nil,
			submenuEmpty: it.Items != nil && len(it.Items) == 0,
			choosable:    menuItemChoosable(it),
			title:        it.Title,
		}
	}
	return desc
}

func menuColumns(items []MenuItem) (checks, icons bool) {
	for i := range items {
		it := &items[i]
		if it.Separator || it.section {
			continue
		}
		if it.kind == menuItemCheckbox || it.kind == menuItemRadio {
			checks = true
		}
		if _, hasIcon := core.SingleSlot(it.Icon); hasIcon {
			icons = true
		}
		if checks && icons {
			return true, true
		}
	}
	return checks, icons
}

func menuItemRole(kind menuItemKind) core.SemanticRole {
	switch kind {
	case menuItemCheckbox:
		return core.RoleMenuItemCheckbox
	case menuItemRadio:
		return core.RoleMenuItemRadio
	default:
		return core.RoleMenuItem
	}
}

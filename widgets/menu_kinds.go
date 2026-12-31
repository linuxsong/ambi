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

func (it *MenuItem) radioOptionID() string {
	if it.ID != "" {
		return it.ID
	}
	return "item" + strconv.Itoa(it.radioIndex)
}

// MenuSection returns a non-interactive section heading inside a menu.
// It cannot be focused or activated and is skipped by keyboard navigation.
func MenuSection(title string) MenuItem {
	return MenuItem{Title: title, section: true}
}

// MenuSubmenu returns a submenu item containing items. Nesting deeper than
// eight menu levels is truncated during expansion.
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
		item.checked = checked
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
	if core.IsComparable(value) && !g.uncomparable {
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

func hasNonSeparatorMenuItem(items []MenuItem) bool {
	for i := range items {
		if !items[i].Separator {
			return true
		}
	}
	return false
}

func menuItemHasInvalidCheckbox(it *MenuItem) bool {
	return it.kind == menuItemCheckbox && (it.Items != nil || it.Separator || it.section)
}

func menuNeedsExpandAt(items []MenuItem, depth int) bool {
	for i := range items {
		it := &items[i]
		if it.kind == menuItemRadioGroup || menuItemHasInvalidCheckbox(it) {
			return true
		}
		if it.Separator || it.section {
			if it.Items != nil {
				return true
			}
			continue
		}
		if it.Items != nil && (depth+1 >= maxMenuDepth || menuNeedsExpandAt(it.Items, depth+1)) {
			return true
		}
	}
	return false
}

// expandMenuItems flattens MenuRadioGroup entries into individual radio items,
// normalizes invalid combinations, and enforces maxMenuDepth without mutating
// the caller's slice when expansion is unnecessary.
func expandMenuItems(items []MenuItem) []MenuItem {
	return expandMenuItemsAt(items, 0)
}

func expandMenuItemsAt(items []MenuItem, depth int) []MenuItem {
	if !menuNeedsExpandAt(items, depth) {
		return items
	}
	out := make([]MenuItem, 0, len(items))
	for srcIdx := range items {
		it := items[srcIdx]
		if menuItemHasInvalidCheckbox(&it) {
			it.kind, it.checked = menuItemNormal, false
		}
		if it.kind == menuItemRadioGroup {
			out = appendExpandedRadioGroup(out, &it, srcIdx)
			continue
		}
		if it.srcIndex == 0 {
			it.srcIndex = srcIdx + 1
		}
		if it.Separator || it.section {
			it.Items = nil
			out = append(out, it)
			continue
		}
		if it.Items != nil {
			expandSubmenuItem(&it, depth)
		}
		out = append(out, it)
	}
	return out
}

func appendExpandedRadioGroup(out []MenuItem, it *MenuItem, srcIdx int) []MenuItem {
	grp := it.group
	if grp == nil || len(grp.options) == 0 {
		return out
	}
	grpID := grp.id
	if grpID == "" {
		grpID = "group" + strconv.Itoa(srcIdx)
	}
	// Allocate a distinct identity per expansion so reusing the same group
	// value twice in one menu level produces separate RoleGroup containers.
	groupID := &menuRadioGroup{id: grpID}
	for optIdx := range grp.options {
		o := grp.options[optIdx].item
		o.Disabled = o.Disabled || it.Disabled
		o.kind = menuItemRadio
		o.checked = grp.options[optIdx].checked
		o.radioGroup = groupID
		o.radioGroupID = grpID
		o.radioIndex = optIdx
		o.radioCount = len(grp.options)
		out = append(out, o)
	}
	return out
}

func expandSubmenuItem(it *MenuItem, depth int) {
	if depth+1 >= maxMenuDepth {
		if len(it.Items) == 0 {
			it.Disabled = true
		}
		it.Items = nil
		return
	}
	it.Items = expandMenuItemsAt(it.Items, depth+1)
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
	rows   []string // unique node ID within the direct parent (menu list or radio group)
	full   []string // unique logical key within the menu level ("<group>/<opt>" for radio options)
	groups []string // unique group container ID for radio option items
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

// resolveUniqueMenuIDs assigns collision-free IDs across regular rows, radio
// group containers, and radio options in a single pass so rendering never
// computes or re-deduplicates IDs.
func resolveUniqueMenuIDs(items []MenuItem) resolvedMenuIDs {
	res := resolvedMenuIDs{
		rows:   make([]string, len(items)),
		full:   make([]string, len(items)),
		groups: make([]string, len(items)),
	}
	seenTop := make(map[string]struct{}, len(items))
	groupIDs := make(map[*menuRadioGroup]string)
	groupOpts := make(map[*menuRadioGroup]map[string]struct{})
	for i := range items {
		it := &items[i]
		if it.Separator {
			continue
		}
		if it.radioGroup != nil {
			gid, ok := groupIDs[it.radioGroup]
			if !ok {
				gid = claimUniqueID(seenTop, it.radioGroupID, "group", i)
				groupIDs[it.radioGroup] = gid
				groupOpts[it.radioGroup] = make(map[string]struct{}, it.radioCount)
			}
			optID := claimUniqueID(groupOpts[it.radioGroup], it.radioOptionID(), "item", it.radioIndex)
			res.groups[i] = gid
			res.rows[i] = optID
			res.full[i] = gid + "/" + optID
			continue
		}
		preferred := it.ID
		if preferred == "" && it.srcIndex > 0 {
			preferred = "item" + strconv.Itoa(it.srcIndex-1)
		}
		id := claimUniqueID(seenTop, preferred, "item", i)
		res.rows[i] = id
		res.full[i] = id
	}
	return res
}

func resolveItemIndexByID(items []MenuItem, id string) int {
	if id == "" || len(items) == 0 {
		return -1
	}
	ids := resolveUniqueMenuIDs(items)
	for i := range ids.full {
		if ids.full[i] == id {
			return i
		}
	}
	return -1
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

package ui

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"sync"

	"github.com/linuxsong/ambi/internal/platform"
)

type menuItemKind uint8

const (
	menuItemNormal menuItemKind = iota
	menuItemCheckbox
	menuItemRadio
	menuItemRadioGroup
)

func (it MenuItem) platformKind() platform.MenuItemKind {
	switch it.kind {
	case menuItemCheckbox:
		return platform.MenuItemCheckbox
	case menuItemRadio:
		return platform.MenuItemRadio
	default:
		return platform.MenuItemNormal
	}
}

func (it MenuItem) radioOptionID() string {
	if it.ID != "" {
		return it.ID
	}
	return "item" + strconv.Itoa(it.radioIndex)
}

type menuRadioOption struct {
	item    MenuItem
	checked bool
}

type menuRadioGroup struct {
	id       string
	options  []menuRadioOption
	onSelect bool // built with OnSelect rather than Action
	errs     []string
}

var menuRadioIfaceCache sync.Map // reflect.Type -> bool

func typeContainsInterface(t reflect.Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind() {
	case reflect.Interface:
		return true
	case reflect.Array:
		return typeContainsInterface(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			if typeContainsInterface(t.Field(i).Type) {
				return true
			}
		}
	}
	return false
}

func menuRadioHasInterfaceType[T comparable]() bool {
	t := reflect.TypeFor[T]()
	if v, ok := menuRadioIfaceCache.Load(t); ok {
		return v.(bool)
	}
	res := typeContainsInterface(t)
	menuRadioIfaceCache.Store(t, res)
	return res
}

// MenuSection returns a non-interactive section heading inside a menu.
// It cannot be focused or activated and is skipped by keyboard navigation.
func MenuSection(title string) MenuItem {
	return MenuItem{Title: title, section: true}
}

// MenuSubmenu returns a submenu item containing items. Nesting deeper than
// the maximum supported menu depth reports a non-fatal error and truncates the
// deeper items.
func MenuSubmenu(title string, items ...MenuItem) MenuItem {
	if items == nil {
		items = []MenuItem{}
	}
	return MenuItem{Title: title, Items: items}
}

// MenuCheckboxItem returns a checkable menu item with the given checked state.
// Actions, callbacks, shortcuts, titles, subtitles, icons, destructive flags,
// IDs and Disabled are set on item. Submenus (Items), separators, section
// headers and MenuItemRole cannot be checkable: supplying Items, Separator or
// a section header reports a build error and drops the checkable state, and
// supplying Role reports a build error and drops the role.
func MenuCheckboxItem(checked bool, item MenuItem) MenuItem {
	switch item.kind {
	case menuItemRadioGroup:
		if item.group != nil {
			grp := *item.group
			grp.errs = append(slices.Clone(grp.errs), "MenuCheckboxItem cannot wrap a MenuRadioGroup")
			item.group = &grp
		}
		return item
	case menuItemCheckbox:
		item.checked = checked
		item.buildErr = appendBuildErr(item.buildErr, "MenuCheckboxItem cannot wrap another MenuCheckboxItem")
		return item
	}
	if item.Separator {
		item.buildErr = appendBuildErr(item.buildErr, "MenuCheckboxItem cannot be a separator")
		item.kind, item.checked = menuItemNormal, false
		return item
	}
	if item.section {
		item.buildErr = appendBuildErr(item.buildErr, "MenuCheckboxItem cannot be a section header")
		item.kind, item.checked = menuItemNormal, false
		return item
	}
	if item.Items != nil {
		item.buildErr = appendBuildErr(item.buildErr, "MenuCheckboxItem cannot have a submenu")
		item.kind, item.checked = menuItemNormal, false
		return item
	}
	if item.Role != MenuItemRoleNone {
		item.buildErr = appendBuildErr(item.buildErr, "MenuCheckboxItem cannot have a MenuItemRole")
		item.Role = MenuItemRoleNone
	}
	item.kind = menuItemCheckbox
	item.checked = checked
	return item
}

func appendBuildErr(existing, msg string) string {
	if existing == "" {
		return msg
	}
	return existing + "; " + msg
}

// MenuRadioGroupBuilder builds a mutually exclusive group of radio menu items.
// Start one with MenuRadioGroup, add choices with Item (and optionally call
// Disabled), and finish with Action or OnSelect.
type MenuRadioGroupBuilder[T comparable] struct {
	id        string
	selected  T
	ifaceType bool
	disabled  bool
	seen      []T
	values    []T
	options   []menuRadioOption
	errs      []string
}

// MenuRadioGroup starts a controlled mutually exclusive group of menu items.
// The item whose value equals selected is checked; if none matches, no item
// in the group is checked. Finish the group with Action or OnSelect to obtain
// a MenuItem that flattens its choices into the enclosing menu level.
//
// Each choice's relative ID is "<id>/<item ID>" (or "<id>/item<N>" when the
// item has no ID, N being its zero-based index in the group). Call Disabled on
// the builder or set Disabled on the returned MenuItem to disable the whole
// group; all other exported fields on the group item must remain zero.
// Choosing an already-checked item still dispatches, so handlers should be
// idempotent.
func MenuRadioGroup[T comparable](id string, selected T) *MenuRadioGroupBuilder[T] {
	g := &MenuRadioGroupBuilder[T]{id: id, selected: selected}
	if menuRadioHasInterfaceType[T]() {
		g.ifaceType = true
		g.errs = append(g.errs, fmt.Sprintf("menu radio group %q: value type %s contains an interface; use a concrete comparable type", id, reflect.TypeFor[T]()))
	}
	return g
}

// Item adds a radio choice with value to the group. Choices may set ID, Title,
// Subtitle, Icon, Keys, Destructive and Disabled; setting Action, OnSelect,
// Items, Separator, section headers or Role, nesting a checkbox item or radio
// group, or repeating a value reports a build error and ignores the invalid
// field (duplicate values leave only the first choice eligible for checking
// and shortcuts).
func (g *MenuRadioGroupBuilder[T]) Item(value T, item MenuItem) *MenuRadioGroupBuilder[T] {
	if g == nil {
		return nil
	}
	idx := len(g.options)
	itemDesc := item.ID
	if itemDesc == "" {
		itemDesc = item.Title
	}
	if itemDesc == "" {
		itemDesc = "item" + strconv.Itoa(idx)
	}
	addErr := func(msg string) {
		g.errs = append(g.errs, fmt.Sprintf("menu radio group %q item %q: %s", g.id, itemDesc, msg))
	}
	if item.buildErr != "" {
		addErr(item.buildErr)
		item.buildErr = ""
	}
	switch item.kind {
	case menuItemRadioGroup:
		addErr("cannot nest a MenuRadioGroup inside a MenuRadioGroup")
		return g
	case menuItemCheckbox:
		addErr("cannot use MenuCheckboxItem inside a MenuRadioGroup")
		item.kind, item.checked = menuItemNormal, false
	case menuItemRadio:
		addErr("cannot nest a radio item inside a MenuRadioGroup")
		item.kind, item.checked = menuItemNormal, false
	}
	if item.Action != nil {
		addErr("Action must be set on the group, not on an option")
		item.Action = nil
	}
	if item.OnSelect != nil {
		addErr("OnSelect must be set on the group, not on an option")
		item.OnSelect = nil
	}
	if item.Items != nil {
		addErr("options cannot have submenus")
		item.Items = nil
	}
	if item.Separator {
		addErr("options cannot be separators")
		item.Separator = false
	}
	if item.section {
		addErr("options cannot be section headers")
		item.section = false
	}
	if item.Role != MenuItemRoleNone {
		addErr("options cannot have a MenuItemRole")
		item.Role = MenuItemRoleNone
	}
	checked := false
	if !g.ifaceType {
		if slices.Contains(g.seen, value) {
			addErr(fmt.Sprintf("duplicate value %v", value))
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

// Disabled disables or enables the whole radio group. When finished with
// Action or OnSelect, the setting is copied to the returned MenuItem's
// Disabled field.
func (g *MenuRadioGroupBuilder[T]) Disabled(disabled bool) *MenuRadioGroupBuilder[T] {
	if g == nil {
		return nil
	}
	g.disabled = disabled
	return g
}

// Action finishes the radio group, dispatching a.With(value) when a choice is
// selected. It works in popup menus, menu bars (SetMenus) and tray menus.
func (g *MenuRadioGroupBuilder[T]) Action(a *ActionOf[T]) MenuItem {
	if g == nil {
		return MenuItem{}
	}
	opts := make([]menuRadioOption, len(g.options))
	for i, opt := range g.options {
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
			errs:    slices.Clone(g.errs),
		},
	}
}

// OnSelect finishes the radio group, calling fn(cx, value) when a choice is
// selected. OnSelect is supported in popup menus only: SetMenus reports an
// error and drops the callbacks, and tray menus reject the whole menu.
func (g *MenuRadioGroupBuilder[T]) OnSelect(fn func(cx *Cx, value T)) MenuItem {
	if g == nil {
		return MenuItem{}
	}
	opts := make([]menuRadioOption, len(g.options))
	for i, opt := range g.options {
		if fn != nil {
			v := g.values[i]
			opt.item.OnSelect = func(cx *Cx) { fn(cx, v) }
		}
		opts[i] = opt
	}
	return MenuItem{
		Disabled: g.disabled,
		kind:     menuItemRadioGroup,
		group: &menuRadioGroup{
			id:       g.id,
			options:  opts,
			onSelect: true,
			errs:     slices.Clone(g.errs),
		},
	}
}

type menuExpandMode uint8

const (
	menuExpandPopup menuExpandMode = iota
	menuExpandBar
	menuExpandTray
)

func menuNeedsExpand(items []MenuItem, recursive bool) bool {
	return menuNeedsExpandAt(items, recursive, 0)
}

func menuNeedsExpandAt(items []MenuItem, recursive bool, depth int) bool {
	for i := range items {
		it := &items[i]
		if it.kind == menuItemRadioGroup || it.buildErr != "" {
			return true
		}
		if it.kind == menuItemCheckbox && (it.Items != nil || it.Separator || it.section || it.Role != MenuItemRoleNone) {
			return true
		}
		if it.Separator || it.section {
			if it.Items != nil {
				return true
			}
			continue
		}
		if recursive && it.Items != nil && (depth+1 >= maxMenuDepth || menuNeedsExpandAt(it.Items, true, depth+1)) {
			return true
		}
	}
	return false
}

// expandMenuItems flattens any MenuRadioGroup entries into individual radio
// items, enforces maxMenuDepth, and reports construction errors through report.
// When items needs no expansion or truncation, it returns items unchanged
// without allocating.
func expandMenuItems(items []MenuItem, path string, mode menuExpandMode, recursive bool, report func(error)) []MenuItem {
	return expandMenuItemsAt(items, path, mode, recursive, 0, report)
}

func expandMenuItemsAt(items []MenuItem, path string, mode menuExpandMode, recursive bool, depth int, report func(error)) []MenuItem {
	if !menuNeedsExpandAt(items, recursive, depth) {
		return items
	}
	reportf := func(format string, args ...any) {
		if report == nil {
			return
		}
		msg := fmt.Sprintf(format, args...)
		if path != "" {
			report(fmt.Errorf("ui: menu %q: %s", path, msg))
		} else {
			report(fmt.Errorf("ui: %s", msg))
		}
	}
	out := make([]MenuItem, 0, len(items))
	for srcIdx, it := range items {
		if it.buildErr != "" {
			reportf("%s", it.buildErr)
			it.buildErr = ""
		}
		if it.kind == menuItemCheckbox {
			switch {
			case it.Separator:
				reportf("item %q: MenuCheckboxItem cannot be a separator", menuItemDesc(it, srcIdx))
				it.kind, it.checked = menuItemNormal, false
			case it.section:
				reportf("item %q: MenuCheckboxItem cannot be a section header", menuItemDesc(it, srcIdx))
				it.kind, it.checked = menuItemNormal, false
			case it.Items != nil:
				reportf("item %q: MenuCheckboxItem cannot have a submenu", menuItemDesc(it, srcIdx))
				it.kind, it.checked = menuItemNormal, false
			case it.Role != MenuItemRoleNone:
				reportf("item %q: MenuCheckboxItem cannot have a MenuItemRole", menuItemDesc(it, srcIdx))
				it.Role = MenuItemRoleNone
			}
		}
		if it.kind == menuItemRadioGroup {
			grp := it.group
			if grp == nil {
				continue
			}
			grpID := grp.id
			if grpID == "" {
				grpID = "item" + strconv.Itoa(srcIdx)
			}
			for _, msg := range grp.errs {
				reportf("%s", msg)
			}
			checkGroupItemFields(it, grpID, reportf)
			if grp.onSelect {
				switch mode {
				case menuExpandBar:
					reportf("menu radio group %q: OnSelect is not supported in menu bars (use Action)", grpID)
				case menuExpandTray:
					reportf("menu radio group %q: OnSelect is not supported in tray menus (use Action with App.On)", grpID)
				}
			}
			if len(grp.options) == 0 {
				continue
			}
			// A fresh group identity per expansion separates repeated use of
			// the same group value in the same menu level.
			groupID := &menuRadioGroup{id: grpID}
			for optIdx, opt := range grp.options {
				o := opt.item
				if mode == menuExpandBar && grp.onSelect {
					o.OnSelect = nil
				}
				o.Disabled = o.Disabled || it.Disabled
				o.private = o.private || it.private
				o.kind = menuItemRadio
				o.checked = opt.checked
				o.radioGroup = groupID
				o.radioGroupID = grpID
				o.radioIndex = optIdx
				o.radioCount = len(grp.options)
				out = append(out, o)
			}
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
		if recursive && it.Items != nil {
			subPath := it.Title
			if path != "" {
				subPath = path + " > " + it.Title
			}
			if depth+1 >= maxMenuDepth {
				if len(it.Items) == 0 {
					it.Disabled = true
				}
				reportf("submenu %q: submenu nesting exceeds maximum depth of %d", subPath, maxMenuDepth)
				it.Items = nil
			} else {
				it.Items = expandMenuItemsAt(it.Items, subPath, mode, true, depth+1, report)
			}
		}
		out = append(out, it)
	}
	return out
}

func menuItemDesc(it MenuItem, index int) string {
	if it.ID != "" {
		return it.ID
	}
	if it.Title != "" {
		return it.Title
	}
	return "item" + strconv.Itoa(index)
}

func checkGroupItemFields(it MenuItem, grpID string, reportf func(string, ...any)) {
	if it.Title != "" {
		reportf("menu radio group %q: group item Title must be empty", grpID)
	}
	if it.Subtitle != "" {
		reportf("menu radio group %q: group item Subtitle must be empty", grpID)
	}
	if normalizeIconSource(it.Icon) != nil {
		reportf("menu radio group %q: group item Icon must be nil", grpID)
	}
	if it.Destructive {
		reportf("menu radio group %q: group item Destructive must be false", grpID)
	}
	if it.Keys != "" {
		reportf("menu radio group %q: group item Keys must be empty", grpID)
	}
	if it.Action != nil {
		reportf("menu radio group %q: group item Action must be nil", grpID)
	}
	if it.Role != MenuItemRoleNone {
		reportf("menu radio group %q: group item Role must be zero", grpID)
	}
	if it.Separator {
		reportf("menu radio group %q: group item Separator must be false", grpID)
	}
	if it.section {
		reportf("menu radio group %q: group item cannot be a section header", grpID)
	}
	if it.OnSelect != nil {
		reportf("menu radio group %q: group item OnSelect must be nil", grpID)
	}
	if it.Items != nil {
		reportf("menu radio group %q: group item Items must be nil", grpID)
	}
	if it.ID != "" {
		reportf("menu radio group %q: group item ID must be empty (pass the ID to MenuRadioGroup)", grpID)
	}
}

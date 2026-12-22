package platform

import "slices"

// MenuItemsEqual reports whether two top-level menu item slices are equal.
// At the top level, nil and empty slices are treated as equal because hosts
// present both as an empty menu. Within nested items, a nil Items slice
// (action item) and a non-nil empty Items slice (empty submenu) are distinct.
func MenuItemsEqual(a, b []MenuItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !menuItemEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

func menuItemEqual(a, b MenuItem) bool {
	if a.ID != b.ID ||
		a.Title != b.Title ||
		a.Key != b.Key ||
		a.KeyLabel != b.KeyLabel ||
		a.Role != b.Role ||
		a.Kind != b.Kind ||
		a.Separator != b.Separator ||
		a.Disabled != b.Disabled ||
		a.Checked != b.Checked {
		return false
	}
	if (a.Items == nil) != (b.Items == nil) {
		return false
	}
	return MenuItemsEqual(a.Items, b.Items)
}

// CloneMenuItems returns a deep copy of items, preserving the distinction
// between a nil slice and a non-nil empty slice at every level.
func CloneMenuItems(items []MenuItem) []MenuItem {
	cloned := slices.Clone(items)
	for i := range cloned {
		cloned[i].Items = CloneMenuItems(cloned[i].Items)
	}
	return cloned
}

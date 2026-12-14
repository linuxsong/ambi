package sni

import (
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"

	"github.com/linuxsong/ambi/internal/platform"
)

// menu is an immutable dbusmenu layout.
type menu struct {
	revision uint32
	nodes    map[int32]*menuNode // by dbusmenu ID; the root is 0
}

type menuNode struct {
	id       int32
	itemID   string // platform.MenuItem.ID
	action   bool   // a click selects itemID
	props    map[string]dbus.Variant
	children []*menuNode
}

// newMenu builds the next revision of the menu. Its items get IDs never
// used before, so events meant for an outdated layout match no item.
func (it *Item) newMenu(items []platform.MenuItem) *menu {
	it.revision++
	m := &menu{revision: it.revision, nodes: map[int32]*menuNode{}}
	root := &menuNode{props: map[string]dbus.Variant{"children-display": dbus.MakeVariant("submenu")}}
	m.nodes[0] = root
	root.children = m.add(items, &it.nextID, false)
	return m
}

func (m *menu) add(items []platform.MenuItem, nextID *int32, disabled bool) []*menuNode {
	nodes := make([]*menuNode, 0, len(items))
	for _, mi := range items {
		*nextID++
		mi.Disabled = mi.Disabled || disabled
		n := &menuNode{
			id: *nextID, itemID: mi.ID, props: nodeProps(mi),
			action: !mi.Separator && !mi.Disabled && mi.Items == nil,
		}
		m.nodes[n.id] = n
		if !mi.Separator {
			n.children = m.add(mi.Items, nextID, mi.Disabled)
		}
		nodes = append(nodes, n)
	}
	return nodes
}

// nodeProps returns the dbusmenu properties of mi that differ from the
// defaults.
func nodeProps(mi platform.MenuItem) map[string]dbus.Variant {
	if mi.Separator {
		return map[string]dbus.Variant{"type": dbus.MakeVariant("separator")}
	}
	// "_" marks a mnemonic; "__" is a literal underscore.
	p := map[string]dbus.Variant{"label": dbus.MakeVariant(strings.ReplaceAll(mi.Title, "_", "__"))}
	if mi.Disabled {
		p["enabled"] = dbus.MakeVariant(false)
	}
	var toggleType string
	switch mi.Kind {
	case platform.MenuItemCheckbox:
		toggleType = "checkmark"
	case platform.MenuItemRadio:
		toggleType = "radio"
	}
	if toggleType != "" {
		p["toggle-type"] = dbus.MakeVariant(toggleType)
		state := int32(0)
		if mi.Checked {
			state = 1
		}
		p["toggle-state"] = dbus.MakeVariant(state)
	}
	if len(mi.Items) > 0 {
		p["children-display"] = dbus.MakeVariant("submenu")
	} else if mi.Items == nil && mi.Key != "" {
		if sc, ok := dbusMenuShortcut(mi.Key); ok {
			p["shortcut"] = dbus.MakeVariant(sc)
		}
	}
	return p
}

var dbusMenuKeyNames = map[string]string{
	"enter":     "Return",
	"escape":    "Escape",
	"tab":       "Tab",
	"backspace": "BackSpace",
	"delete":    "Delete",
	"insert":    "Insert",
	"space":     "space",
	"left":      "Left",
	"right":     "Right",
	"up":        "Up",
	"down":      "Down",
	"home":      "Home",
	"end":       "End",
	"pageup":    "Page_Up",
	"pagedown":  "Page_Down",
	"menu":      "Menu",
	"f1":        "F1",
	"f2":        "F2",
	"f3":        "F3",
	"f4":        "F4",
	"f5":        "F5",
	"f6":        "F6",
	"f7":        "F7",
	"f8":        "F8",
	"f9":        "F9",
	"f10":       "F10",
	"f11":       "F11",
	"f12":       "F12",
	"-":         "minus",
	"=":         "equal",
	"+":         "plus",
	",":         "comma",
	".":         "period",
	"/":         "slash",
	"\\":        "backslash",
	";":         "semicolon",
	"'":         "apostrophe",
	"`":         "grave",
	"[":         "bracketleft",
	"]":         "bracketright",
}

// dbusMenuShortcut converts a keystroke in ui keymap syntax (with "mod" meaning
// Control on Linux) to a com.canonical.dbusmenu "shortcut" value (signature aas).
func dbusMenuShortcut(spec string) ([][]string, bool) {
	spec = strings.TrimSpace(strings.ToLower(spec))
	if spec == "" {
		return nil, false
	}
	var keyPart string
	var modParts []string
	switch {
	case spec == "-":
		keyPart = "-"
	case strings.HasSuffix(spec, "--"):
		keyPart = "-"
		if rest := strings.TrimSuffix(spec, "--"); rest != "" {
			modParts = strings.Split(rest, "-")
		}
	default:
		parts := strings.Split(spec, "-")
		keyPart = parts[len(parts)-1]
		modParts = parts[:len(parts)-1]
	}
	const (
		modCtrl = 1 << iota
		modAlt
		modShift
		modSuper
	)
	var mask int
	for _, m := range modParts {
		switch m {
		case "mod", "ctrl", "control":
			mask |= modCtrl
		case "alt", "option":
			mask |= modAlt
		case "shift":
			mask |= modShift
		case "cmd", "command", "super":
			mask |= modSuper
		default:
			return nil, false
		}
	}
	var keyName string
	if mapped, ok := dbusMenuKeyNames[keyPart]; ok {
		keyName = mapped
	} else if r, size := utf8.DecodeRuneInString(keyPart); size > 0 && size == len(keyPart) && r != utf8.RuneError && unicode.IsPrint(r) && !unicode.IsSpace(r) {
		if r >= 'a' && r <= 'z' {
			keyName = strings.ToUpper(keyPart)
		} else {
			keyName = keyPart
		}
	} else {
		return nil, false
	}
	seq := make([]string, 0, 5)
	if mask&modCtrl != 0 {
		seq = append(seq, "Control")
	}
	if mask&modAlt != 0 {
		seq = append(seq, "Alt")
	}
	if mask&modShift != 0 {
		seq = append(seq, "Shift")
	}
	if mask&modSuper != 0 {
		seq = append(seq, "Super")
	}
	seq = append(seq, keyName)
	return [][]string{seq}, true
}

// layoutNode is a dbusmenu layout item, (ia{sv}av).
type layoutNode struct {
	ID       int32
	Props    map[string]dbus.Variant
	Children []dbus.Variant
}

// layout returns n with depth levels of children (all when negative) and
// the named properties (all when names is empty).
func (n *menuNode) layout(depth int32, names []string) layoutNode {
	l := layoutNode{ID: n.id, Props: n.filter(names), Children: []dbus.Variant{}}
	if depth != 0 {
		for _, c := range n.children {
			l.Children = append(l.Children, dbus.MakeVariant(c.layout(depth-1, names)))
		}
	}
	return l
}

func (n *menuNode) filter(names []string) map[string]dbus.Variant {
	if len(names) == 0 {
		return n.props
	}
	p := map[string]dbus.Variant{}
	for _, name := range names {
		if v, ok := n.props[name]; ok {
			p[name] = v
		}
	}
	return p
}

// event handles a dbusmenu event for item id of m and reports whether m
// has that item. A click on an enabled action selects it.
func (it *Item) event(m *menu, id int32, eventID string) bool {
	if id == 0 && eventID == "opened" {
		it.dispatchMenuOpening()
	}
	n := m.nodes[id]
	if n == nil {
		return false
	}
	if eventID == "clicked" && n.action {
		it.dispatch(func(h platform.TrayHandler) {
			// A newer layout may have been installed while the click was queued.
			if (*dbusMenu)(it).current() == m {
				h.MenuSelected(n.itemID)
			}
		})
	}
	return true
}

var menuProps = map[string]dbus.Variant{
	"Version":       dbus.MakeVariant(uint32(3)),
	"TextDirection": dbus.MakeVariant("ltr"),
	"Status":        dbus.MakeVariant("normal"),
	"IconThemePath": dbus.MakeVariant([]string{}),
}

// dbusMenu exports the com.canonical.dbusmenu methods of an Item.
type dbusMenu Item

func (d *dbusMenu) current() *menu {
	it := (*Item)(d)
	it.mu.Lock()
	defer it.mu.Unlock()
	return it.menu
}

func (d *dbusMenu) GetLayout(parentID, depth int32, names []string) (uint32, layoutNode, *dbus.Error) {
	m := d.current()
	n := m.nodes[parentID]
	if n == nil {
		return 0, layoutNode{}, errInvalidArgs("unknown menu item")
	}
	return m.revision, n.layout(depth, names), nil
}

// itemProperties is an entry of GetGroupProperties, (ia{sv}).
type itemProperties struct {
	ID    int32
	Props map[string]dbus.Variant
}

// GetGroupProperties returns the named properties (all when names is
// empty) of the items ids (all when ids is empty); unknown IDs are skipped.
func (d *dbusMenu) GetGroupProperties(ids []int32, names []string) ([]itemProperties, *dbus.Error) {
	m := d.current()
	if len(ids) == 0 {
		ids = slices.Sorted(maps.Keys(m.nodes))
	}
	out := []itemProperties{}
	for _, id := range ids {
		if n := m.nodes[id]; n != nil {
			out = append(out, itemProperties{id, n.filter(names)})
		}
	}
	return out, nil
}

func (d *dbusMenu) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	n := d.current().nodes[id]
	if n == nil {
		return dbus.Variant{}, errInvalidArgs("unknown menu item")
	}
	v, ok := n.props[name]
	if !ok {
		return dbus.Variant{}, errInvalidArgs("unknown property")
	}
	return v, nil
}

func (d *dbusMenu) Event(id int32, eventID string, data dbus.Variant, timestamp uint32) *dbus.Error {
	(*Item)(d).event(d.current(), id, eventID)
	return nil
}

// menuEvent is an entry of EventGroup, (isvu).
type menuEvent struct {
	ID        int32
	EventID   string
	Data      dbus.Variant
	Timestamp uint32
}

// EventGroup handles events and returns the unknown IDs; it fails when
// none is known.
func (d *dbusMenu) EventGroup(events []menuEvent) ([]int32, *dbus.Error) {
	m := d.current()
	idErrors := []int32{}
	for _, e := range events {
		if !(*Item)(d).event(m, e.ID, e.EventID) {
			idErrors = append(idErrors, e.ID)
		}
	}
	if len(events) > 0 && len(idErrors) == len(events) {
		return nil, errInvalidArgs("unknown menu items")
	}
	return idErrors, nil
}

// AboutToShow never asks for an update: Update signals every change.
func (d *dbusMenu) AboutToShow(id int32) (bool, *dbus.Error) {
	if id == 0 {
		(*Item)(d).dispatchMenuOpening()
	}
	return false, nil
}

func (d *dbusMenu) AboutToShowGroup(ids []int32) ([]int32, []int32, *dbus.Error) {
	if slices.Contains(ids, 0) {
		(*Item)(d).dispatchMenuOpening()
	}
	m := d.current()
	idErrors := []int32{}
	for _, id := range ids {
		if m.nodes[id] == nil {
			idErrors = append(idErrors, id)
		}
	}
	return []int32{}, idErrors, nil
}

const menuXML = introspect.IntrospectDeclarationString + `<node>
	<interface name="com.canonical.dbusmenu">
		<property name="Version" type="u" access="read"/>
		<property name="TextDirection" type="s" access="read"/>
		<property name="Status" type="s" access="read"/>
		<property name="IconThemePath" type="as" access="read"/>
		<method name="GetLayout">
			<arg name="parentId" type="i" direction="in"/>
			<arg name="recursionDepth" type="i" direction="in"/>
			<arg name="propertyNames" type="as" direction="in"/>
			<arg name="revision" type="u" direction="out"/>
			<arg name="layout" type="(ia{sv}av)" direction="out"/>
		</method>
		<method name="GetGroupProperties">
			<arg name="ids" type="ai" direction="in"/>
			<arg name="propertyNames" type="as" direction="in"/>
			<arg name="properties" type="a(ia{sv})" direction="out"/>
		</method>
		<method name="GetProperty">
			<arg name="id" type="i" direction="in"/>
			<arg name="name" type="s" direction="in"/>
			<arg name="value" type="v" direction="out"/>
		</method>
		<method name="Event">
			<arg name="id" type="i" direction="in"/>
			<arg name="eventId" type="s" direction="in"/>
			<arg name="data" type="v" direction="in"/>
			<arg name="timestamp" type="u" direction="in"/>
		</method>
		<method name="EventGroup">
			<arg name="events" type="a(isvu)" direction="in"/>
			<arg name="idErrors" type="ai" direction="out"/>
		</method>
		<method name="AboutToShow">
			<arg name="id" type="i" direction="in"/>
			<arg name="needUpdate" type="b" direction="out"/>
		</method>
		<method name="AboutToShowGroup">
			<arg name="ids" type="ai" direction="in"/>
			<arg name="updatesNeeded" type="ai" direction="out"/>
			<arg name="idErrors" type="ai" direction="out"/>
		</method>
		<signal name="LayoutUpdated">
			<arg name="revision" type="u"/>
			<arg name="parent" type="i"/>
		</signal>
	</interface>` + prop.IntrospectDataString + introspect.IntrospectDataString + `</node>`

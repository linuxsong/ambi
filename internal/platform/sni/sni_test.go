package sni

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/sni/snitest"
)

const wait = 10 * time.Second

var realWatcher struct {
	once  sync.Once
	owned bool
}

// Bus tests play the watcher and the host on a private session bus:
//
//	dbus-run-session -- go test ./internal/platform/sni/
//
// They skip on a bus where a real watcher runs (a desktop session), which
// they would disturb.
func requireBus(t *testing.T) {
	t.Helper()
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		t.Skip("needs a session bus: run under dbus-run-session")
	}
	realWatcher.once.Do(func() { // before any test starts a fake watcher
		call(t, client(t), "org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus.NameHasOwner", watcherName).Store(&realWatcher.owned)
	})
	if realWatcher.owned {
		t.Skip("a StatusNotifierWatcher runs on this session bus: use a private one (dbus-run-session)")
	}
}

// startWatcher retries while the bus still assigns the name to a watcher
// that just disconnected.
func startWatcher(t *testing.T) *snitest.Watcher {
	t.Helper()
	for deadline := time.Now().Add(wait); ; time.Sleep(10 * time.Millisecond) {
		w, err := snitest.Start()
		if err == nil {
			t.Cleanup(func() { w.Close() })
			return w
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
}

// client returns a connection for the host side.
func client(t *testing.T) *dbus.Conn {
	t.Helper()
	c, err := connect()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// fakeUI queues posted functions; the test goroutine plays the UI thread.
type fakeUI chan func()

func (u fakeUI) post(fn func()) { u <- fn }

func (u fakeUI) next(t *testing.T) func() {
	t.Helper()
	select {
	case fn := <-u:
		return fn
	case <-time.After(wait):
		t.Fatal("nothing posted")
		return nil
	}
}

// idle fails if anything is posted. Methods post before they reply, so
// after a call it needs no waiting; signal-driven posts get a grace time.
func (u fakeUI) idle(t *testing.T, grace time.Duration) {
	t.Helper()
	select {
	case <-u:
		t.Error("unexpected posted function")
	case <-time.After(grace):
	}
}

// events records TrayHandler calls.
type events []string

func (e *events) Activated()             { *e = append(*e, "activated") }
func (e *events) MenuSelected(id string) { *e = append(*e, "selected:"+id) }

func newItem(t *testing.T, spec platform.TraySpec, h platform.TrayHandler) (*Item, fakeUI) {
	t.Helper()
	ui := make(fakeUI, 64)
	it, err := New(spec, h, ui.post)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(it.Close)
	return it, ui
}

func expectRegistered(t *testing.T, w *snitest.Watcher, name string) {
	t.Helper()
	if got, ok := w.Registered(wait); !ok || got != name {
		t.Fatalf("registered %q (%v), want %q", got, ok, name)
	}
}

func call(t *testing.T, c *dbus.Conn, name string, path dbus.ObjectPath, method string, args ...any) *dbus.Call {
	t.Helper()
	res := c.Object(name, path).Call(method, 0, args...)
	if res.Err != nil {
		t.Fatalf("%s: %v", method, res.Err)
	}
	return res
}

// getAll returns the properties as received: Store would rebuild the
// variants and lose their wire signatures.
func getAll(t *testing.T, c *dbus.Conn, name string, path dbus.ObjectPath, iface string) map[string]dbus.Variant {
	t.Helper()
	props, ok := call(t, c, name, path, propsIface+".GetAll", iface).Body[0].(map[string]dbus.Variant)
	if !ok {
		t.Fatal("GetAll did not return a{sv}")
	}
	return props
}

func uniform(w, h int, c color.NRGBA) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	return img
}

func TestItemProperties(t *testing.T) {
	requireBus(t)
	w := startWatcher(t)
	icon := uniform(64, 32, color.NRGBA{R: 0x11, G: 0x22, B: 0x33, A: 0xff})
	it, _ := newItem(t, platform.TraySpec{Icon: icon, Template: true, Tooltip: "Tip"}, &events{})
	if !regexp.MustCompile(`^org\.kde\.StatusNotifierItem-\d+-\d+$`).MatchString(it.name) {
		t.Errorf("bus name %q", it.name)
	}
	expectRegistered(t, w, it.name)
	c := client(t)

	props := getAll(t, c, it.name, itemPath, itemIface)
	id := filepath.Base(os.Args[0])
	for name, want := range map[string]any{
		"Category": "ApplicationStatus", "Id": id, "Title": id, "Status": "Active",
		"IconName": "", "WindowId": int32(0), "ItemIsMenu": true, "Menu": menuPath,
		"OverlayIconName": "", "AttentionIconName": "", "AttentionMovieName": "",
	} {
		if got := props[name].Value(); got != want {
			t.Errorf("%s = %#v, want %#v", name, got, want)
		}
	}
	if sig := props["IconPixmap"].Signature().String(); sig != "a(iiay)" {
		t.Errorf("IconPixmap signature %s", sig)
	}
	var pms []pixmap
	if err := props["IconPixmap"].Store(&pms); err != nil {
		t.Fatal(err)
	}
	var sizes []string
	for _, pm := range pms {
		sizes = append(sizes, fmt.Sprintf("%dx%d", pm.Width, pm.Height))
		if len(pm.Data) != int(4*pm.Width*pm.Height) || string(pm.Data[:4]) != "\xff\x11\x22\x33" {
			t.Errorf("%dx%d pixmap: %d bytes, first pixel % x", pm.Width, pm.Height, len(pm.Data), pm.Data[:4])
		}
	}
	if got := fmt.Sprint(sizes); got != "[16x8 22x11 24x12 32x16 48x24]" {
		t.Errorf("pixmap sizes %s", got)
	}
	if sig := props["ToolTip"].Signature().String(); sig != "(sa(iiay)ss)" {
		t.Errorf("ToolTip signature %s", sig)
	}
	var tip toolTip
	if err := props["ToolTip"].Store(&tip); err != nil || tip.Title != "Tip" || tip.IconName != "" || len(tip.IconPixmap) != 0 || tip.Description != "" {
		t.Errorf("ToolTip = %+v (%v)", tip, err)
	}
	var xml string
	call(t, c, it.name, itemPath, introspectIface+".Introspect").Store(&xml)
	for _, want := range []string{`<interface name="org.kde.StatusNotifierItem">`, `<interface name="org.freedesktop.DBus.Properties">`} {
		if !strings.Contains(xml, want) {
			t.Errorf("introspection lacks %s", want)
		}
	}
	if err := c.Object(it.name, itemPath).Call(propsIface+".Set", 0, itemIface, "Title", dbus.MakeVariant("x")).Err; err == nil {
		t.Error("Set succeeded")
	}

	menuProps := getAll(t, c, it.name, menuPath, menuIface)
	if menuProps["Version"].Value() != uint32(3) || menuProps["TextDirection"].Value() != "ltr" ||
		menuProps["Status"].Value() != "normal" || menuProps["IconThemePath"].Signature().String() != "as" {
		t.Errorf("dbusmenu properties %v", menuProps)
	}

	// With Activate the primary click is not the menu; Title is used.
	it2, _ := newItem(t, platform.TraySpec{Activate: true, Title: "Named"}, &events{})
	expectRegistered(t, w, it2.name)
	var v dbus.Variant
	call(t, c, it2.name, itemPath, propsIface+".Get", itemIface, "ItemIsMenu").Store(&v)
	if v.Value() != false {
		t.Errorf("ItemIsMenu with Activate = %v", v)
	}
	call(t, c, it2.name, itemPath, propsIface+".Get", itemIface, "Title").Store(&v)
	if v.Value() != "Named" {
		t.Errorf("Title = %v", v)
	}
	call(t, c, it2.name, itemPath, propsIface+".Get", itemIface, "IconPixmap").Store(&v)
	if v.Signature().String() != "a(iiay)" || fmt.Sprint(v.Value()) != "[]" {
		t.Errorf("IconPixmap without an icon = %v", v)
	}
}

// node is a decoded GetLayout item.
type node struct {
	id       int32
	props    map[string]dbus.Variant
	children []node
}

func decodeLayout(t *testing.T, l layoutNode) node {
	t.Helper()
	n := node{id: l.ID, props: l.Props}
	for _, v := range l.Children {
		var c layoutNode
		if err := v.Store(&c); err != nil {
			t.Fatal(err)
		}
		n.children = append(n.children, decodeLayout(t, c))
	}
	return n
}

func getLayout(t *testing.T, c *dbus.Conn, name string, parent, depth int32, props ...string) (uint32, node) {
	t.Helper()
	var rev uint32
	var l layoutNode
	if err := call(t, c, name, menuPath, menuIface+".GetLayout", parent, depth, append([]string{}, props...)).Store(&rev, &l); err != nil {
		t.Fatal(err)
	}
	return rev, decodeLayout(t, l)
}

// dump writes the tree with sorted properties, one item per line.
func (n node) dump(b *strings.Builder, indent string) {
	var props []string
	for k, v := range n.props {
		props = append(props, fmt.Sprintf("%s=%v", k, v.Value()))
	}
	sort.Strings(props)
	fmt.Fprintf(b, "%s%s\n", indent, strings.Join(props, " "))
	for _, c := range n.children {
		c.dump(b, indent+"  ")
	}
}

func (n node) String() string {
	var b strings.Builder
	n.dump(&b, "")
	return b.String()
}

// ids maps labels (and "separator") to item IDs.
func (n node) ids(m map[string]int32) map[string]int32 {
	if m == nil {
		m = map[string]int32{}
	}
	if l, ok := n.props["label"]; ok {
		m[l.Value().(string)] = n.id
	} else if _, ok := n.props["type"]; ok {
		m["separator"] = n.id
	}
	for _, c := range n.children {
		c.ids(m)
	}
	return m
}

var testMenu = []platform.MenuItem{
	{ID: "show", Title: "Show_Window"},
	{Separator: true},
	{ID: "off", Title: "Off", Disabled: true},
	{ID: "debug", Title: "Debug", Kind: platform.MenuItemCheckbox, Checked: true},
	{ID: "trace", Title: "Trace", Kind: platform.MenuItemCheckbox},
	{ID: "more", Title: "More", Items: []platform.MenuItem{
		{ID: "a", Title: "A", Kind: platform.MenuItemRadio, Checked: true},
		{ID: "b", Title: "B", Kind: platform.MenuItemRadio, Disabled: true},
	}},
	{ID: "quit", Title: "Quit"},
}

func TestNodePropsKinds(t *testing.T) {
	cases := []struct {
		name       string
		item       platform.MenuItem
		wantType   string
		wantState  int32
		wantToggle bool
	}{
		{"normal", platform.MenuItem{Title: "Plain"}, "", 0, false},
		{"checkbox unchecked", platform.MenuItem{Title: "Wrap", Kind: platform.MenuItemCheckbox}, "checkmark", 0, true},
		{"checkbox checked", platform.MenuItem{Title: "Wrap", Kind: platform.MenuItemCheckbox, Checked: true}, "checkmark", 1, true},
		{"radio unchecked", platform.MenuItem{Title: "All", Kind: platform.MenuItemRadio}, "radio", 0, true},
		{"radio checked", platform.MenuItem{Title: "All", Kind: platform.MenuItemRadio, Checked: true}, "radio", 1, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := nodeProps(tc.item)
			tt, hasType := p["toggle-type"]
			ts, hasState := p["toggle-state"]
			if !tc.wantToggle {
				if hasType || hasState {
					t.Fatalf("unexpected toggle properties: %v", p)
				}
				return
			}
			if !hasType || tt.Value() != tc.wantType || !hasState || ts.Value() != tc.wantState {
				t.Fatalf("toggle props = (%v, %v), want (%q, %d)", tt, ts, tc.wantType, tc.wantState)
			}
		})
	}
}

func TestDBusMenuShortcut(t *testing.T) {
	cases := []struct {
		spec string
		want [][]string
		ok   bool
	}{
		{"mod-q", [][]string{{"Control", "Q"}}, true},
		{"  Mod-Shift-Z ", [][]string{{"Control", "Shift", "Z"}}, true},
		{"ctrl-alt-shift-super-a", [][]string{{"Control", "Alt", "Shift", "Super", "A"}}, true},
		{"ctrl-control-q", [][]string{{"Control", "Q"}}, true},
		{"mod-enter", [][]string{{"Control", "Return"}}, true},
		{"escape", [][]string{{"Escape"}}, true},
		{"mod-backspace", [][]string{{"Control", "BackSpace"}}, true},
		{"shift-delete", [][]string{{"Shift", "Delete"}}, true},
		{"mod-pageup", [][]string{{"Control", "Page_Up"}}, true},
		{"mod-pagedown", [][]string{{"Control", "Page_Down"}}, true},
		{"alt-up", [][]string{{"Alt", "Up"}}, true},
		{"f12", [][]string{{"F12"}}, true},
		{"mod-space", [][]string{{"Control", "space"}}, true},
		{"mod--", [][]string{{"Control", "minus"}}, true},
		{"-", [][]string{{"minus"}}, true},
		{"mod-=", [][]string{{"Control", "equal"}}, true},
		{"mod-,", [][]string{{"Control", "comma"}}, true},
		{"mod-/", [][]string{{"Control", "slash"}}, true},
		{"mod-1", [][]string{{"Control", "1"}}, true},
		{"", nil, false},
		{"bogus-q", nil, false},
		{"mod-unknownkey", nil, false},
		{"mod-", nil, false},
	}
	for _, tc := range cases {
		got, ok := dbusMenuShortcut(tc.spec)
		if ok != tc.ok || !slices.EqualFunc(got, tc.want, slices.Equal[[]string, string]) {
			t.Errorf("dbusMenuShortcut(%q) = %v, %v; want %v, %v", tc.spec, got, ok, tc.want, tc.ok)
		}
	}
}

func TestNodePropsShortcut(t *testing.T) {
	p := nodeProps(platform.MenuItem{ID: "quit", Title: "Quit", Key: "mod-q"})
	v, ok := p["shortcut"]
	if !ok {
		t.Fatal("missing shortcut property")
	}
	if sig := v.Signature().String(); sig != "aas" {
		t.Fatalf("shortcut signature = %s, want aas", sig)
	}
	var got [][]string
	if err := v.Store(&got); err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{"Control", "Q"}}; !slices.EqualFunc(got, want, slices.Equal[[]string, string]) {
		t.Fatalf("shortcut = %v, want %v", got, want)
	}

	disabled := nodeProps(platform.MenuItem{ID: "off", Title: "Off", Disabled: true, Key: "mod-u"})
	if _, ok := disabled["shortcut"]; !ok {
		t.Error("disabled item dropped shortcut property")
	}
	if _, ok := nodeProps(platform.MenuItem{Separator: true, Key: "mod-x"})["shortcut"]; ok {
		t.Error("separator should not emit shortcut property")
	}
	sub := nodeProps(platform.MenuItem{
		ID: "more", Title: "More", Key: "mod-p",
		Items: []platform.MenuItem{{ID: "more/s", Title: "Sub", Key: "mod-s"}},
	})
	if _, ok := sub["shortcut"]; ok {
		t.Error("submenu parent should not emit shortcut property")
	}
	emptySub := nodeProps(platform.MenuItem{
		ID: "emptyMore", Title: "EmptyMore", Key: "mod-p",
		Items: []platform.MenuItem{},
	})
	if _, ok := emptySub["shortcut"]; ok {
		t.Error("empty submenu parent should not emit shortcut property")
	}
	if _, ok := nodeProps(platform.MenuItem{ID: "bad", Title: "Bad", Key: "bogus-q"})["shortcut"]; ok {
		t.Error("invalid key should omit shortcut property")
	}
}

func TestMenuShortcutBus(t *testing.T) {
	requireBus(t)
	it, _ := newItem(t, platform.TraySpec{
		Menu: []platform.MenuItem{
			{ID: "quit", Title: "Quit", Key: "mod-q"},
		},
	}, &events{})
	c := client(t)
	_, root := getLayout(t, c, it.name, 0, -1)
	ids := root.ids(nil)
	var v dbus.Variant
	call(t, c, it.name, menuPath, menuIface+".GetProperty", ids["Quit"], "shortcut").Store(&v)
	if sig := v.Signature().String(); sig != "aas" {
		t.Fatalf("wire shortcut signature = %s, want aas", sig)
	}
	var got [][]string
	if err := v.Store(&got); err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{"Control", "Q"}}; !slices.EqualFunc(got, want, slices.Equal[[]string, string]) {
		t.Fatalf("wire shortcut = %v, want %v", got, want)
	}

	sigs := make(chan *dbus.Signal, 16)
	c.Signal(sigs)
	if err := c.AddMatchSignal(dbus.WithMatchSender(it.name)); err != nil {
		t.Fatal(err)
	}
	it.Update(platform.TraySpec{
		Menu: []platform.MenuItem{
			{ID: "quit", Title: "Quit", Key: "mod-shift-q"},
		},
	})
	seenLayout := false
	deadline := time.After(wait)
	for !seenLayout {
		select {
		case sig := <-sigs:
			if strings.HasSuffix(sig.Name, ".LayoutUpdated") {
				seenLayout = true
			}
		case <-deadline:
			t.Fatal("updating shortcut Key did not emit LayoutUpdated")
		}
	}
}

func TestMenuLayout(t *testing.T) {
	requireBus(t)
	it, _ := newItem(t, platform.TraySpec{Menu: testMenu}, &events{})
	c := client(t)
	rev, root := getLayout(t, c, it.name, 0, -1)
	const want = `children-display=submenu
  label=Show__Window
  type=separator
  enabled=false label=Off
  label=Debug toggle-state=1 toggle-type=checkmark
  label=Trace toggle-state=0 toggle-type=checkmark
  children-display=submenu label=More
    label=A toggle-state=1 toggle-type=radio
    enabled=false label=B toggle-state=0 toggle-type=radio
  label=Quit
`
	if got := root.String(); rev != 1 || root.id != 0 || got != want {
		t.Errorf("revision %d, root %d, layout:\n%s\nwant:\n%s", rev, root.id, got, want)
	}
	ids := root.ids(nil)
	seen := map[int32]bool{0: true}
	for _, id := range ids {
		if seen[id] {
			t.Errorf("item IDs %v", ids)
		}
		seen[id] = true
	}
	if len(ids) != 9 {
		t.Errorf("item IDs %v", ids)
	}

	// Depth and property filters.
	_, top := getLayout(t, c, it.name, 0, 1, "label")
	if got := top.String(); got != "\n  label=Show__Window\n  \n  label=Off\n  label=Debug\n  label=Trace\n  label=More\n  label=Quit\n" {
		t.Errorf("depth 1, label only:\n%s", got)
	}
	if _, more := getLayout(t, c, it.name, ids["More"], 0); len(more.children) != 0 || more.props["label"].Value() != "More" {
		t.Errorf("depth 0 of More: %v", more)
	}
	if _, more := getLayout(t, c, it.name, ids["More"], -1); len(more.children) != 2 {
		t.Errorf("More: %v", more)
	}
	if err := c.Object(it.name, menuPath).Call(menuIface+".GetLayout", 0, int32(9999), int32(-1), []string{}).Err; err == nil {
		t.Error("GetLayout of an unknown item succeeded")
	}

	var group []itemProperties
	call(t, c, it.name, menuPath, menuIface+".GetGroupProperties", []int32{ids["Debug"], 9999}, []string{"toggle-state"}).Store(&group)
	if len(group) != 1 || group[0].ID != ids["Debug"] || len(group[0].Props) != 1 || group[0].Props["toggle-state"].Value() != int32(1) {
		t.Errorf("GetGroupProperties = %v", group)
	}
	call(t, c, it.name, menuPath, menuIface+".GetGroupProperties", []int32{}, []string{}).Store(&group)
	if len(group) != 10 {
		t.Errorf("GetGroupProperties of all items: %d entries", len(group))
	}
	var v dbus.Variant
	call(t, c, it.name, menuPath, menuIface+".GetProperty", ids["Off"], "enabled").Store(&v)
	if v.Value() != false {
		t.Errorf("GetProperty enabled = %v", v)
	}
	for _, args := range [][]any{{ids["Off"], "toggle-state"}, {int32(9999), "label"}} {
		if err := c.Object(it.name, menuPath).Call(menuIface+".GetProperty", 0, args...).Err; err == nil {
			t.Errorf("GetProperty%v succeeded", args)
		}
	}
	var needUpdate bool
	call(t, c, it.name, menuPath, menuIface+".AboutToShow", int32(0)).Store(&needUpdate)
	var updates, idErrors []int32
	call(t, c, it.name, menuPath, menuIface+".AboutToShowGroup", []int32{0, 9999}).Store(&updates, &idErrors)
	if needUpdate || len(updates) != 0 || !slices.Equal(idErrors, []int32{9999}) {
		t.Errorf("AboutToShow: %v; AboutToShowGroup: %v, %v", needUpdate, updates, idErrors)
	}
}

func TestMenuClickRechecksLayoutAfterPost(t *testing.T) {
	h := &events{}
	ui := make(fakeUI, 8)
	it := &Item{h: h, post: ui.post}
	items := []platform.MenuItem{
		{ID: "pick"},
		{ID: "sub", Disabled: true, Items: []platform.MenuItem{{ID: "sub/leaf"}}},
		{ID: "empty", Items: []platform.MenuItem{}},
	}
	it.menu = it.newMenu(items)
	dm := (*dbusMenu)(it)
	nodes := it.menu.nodes[0].children
	for _, n := range []*menuNode{nodes[1].children[0], nodes[2]} {
		dm.Event(n.id, "clicked", dbus.Variant{}, 0)
	}
	if len(ui) != 0 {
		t.Fatal("disabled child or empty submenu posted a click")
	}
	dm.Event(nodes[0].id, "clicked", dbus.Variant{}, 0)
	queued := ui.next(t)
	it.menu = it.newMenu(items)
	queued()
	if len(*h) != 0 {
		t.Fatalf("stale selection reached handler: %v", *h)
	}
	dm.Event(nodes[0].id, "clicked", dbus.Variant{}, 0)
	if len(ui) != 0 {
		t.Fatal("old node ID posted a click")
	}
	dm.Event(it.menu.nodes[0].children[0].id, "clicked", dbus.Variant{}, 0)
	ui.next(t)()
	if !slices.Equal(*h, []string{"selected:pick"}) {
		t.Fatalf("current selection = %v", *h)
	}
}

// A click on an enabled action reaches MenuSelected on the UI thread; other
// events and items are ignored.
func TestMenuEvents(t *testing.T) {
	requireBus(t)
	h := &events{}
	it, ui := newItem(t, platform.TraySpec{Menu: testMenu}, h)
	c := client(t)
	_, root := getLayout(t, c, it.name, 0, -1)
	ids := root.ids(nil)
	event := func(id int32, eventID string) {
		t.Helper()
		call(t, c, it.name, menuPath, menuIface+".Event", id, eventID, dbus.MakeVariant(""), uint32(0))
	}

	event(ids["Show__Window"], "clicked")
	fn := ui.next(t)
	if len(*h) != 0 {
		t.Errorf("handler called before the UI thread ran: %v", *h)
	}
	fn()
	event(ids["A"], "clicked")
	ui.next(t)()
	if !slices.Equal(*h, []string{"selected:show", "selected:a"}) {
		t.Errorf("events %v", *h)
	}
	event(ids["Show__Window"], "hovered")
	for _, label := range []string{"Off", "B", "More", "separator"} {
		event(ids[label], "clicked")
	}
	event(0, "clicked")
	event(9999, "clicked")
	ui.idle(t, 0)

	var idErrors []int32
	call(t, c, it.name, menuPath, menuIface+".EventGroup", []menuEvent{
		{ids["Quit"], "clicked", dbus.MakeVariant(""), 0},
		{9999, "clicked", dbus.MakeVariant(""), 0},
	}).Store(&idErrors)
	ui.next(t)()
	if !slices.Equal(idErrors, []int32{9999}) || (*h)[len(*h)-1] != "selected:quit" {
		t.Errorf("EventGroup: idErrors %v, events %v", idErrors, *h)
	}
	if err := c.Object(it.name, menuPath).Call(menuIface+".EventGroup", 0, []menuEvent{{9999, "clicked", dbus.MakeVariant(""), 0}}).Err; err == nil {
		t.Error("EventGroup of unknown items succeeded")
	}
}

// Activate reaches Activated only with TraySpec.Activate; the other SNI
// methods do nothing.
func TestActivate(t *testing.T) {
	requireBus(t)
	h := &events{}
	it, ui := newItem(t, platform.TraySpec{}, h)
	c := client(t)
	activate := func() { call(t, c, it.name, itemPath, itemIface+".Activate", int32(1), int32(2)) }
	activate()
	call(t, c, it.name, itemPath, itemIface+".ContextMenu", int32(1), int32(2))
	call(t, c, it.name, itemPath, itemIface+".SecondaryActivate", int32(1), int32(2))
	call(t, c, it.name, itemPath, itemIface+".Scroll", int32(1), "vertical")
	call(t, c, it.name, itemPath, itemIface+".ProvideXdgActivationToken", "token")
	ui.idle(t, 0)

	it.Update(platform.TraySpec{Activate: true})
	activate()
	ui.next(t)()
	if !slices.Equal(*h, []string{"activated"}) {
		t.Errorf("events %v", *h)
	}
}

func TestItemIsMenuSignalOnTrayPanelChange(t *testing.T) {
	// Capture real D-Bus wire messages without requiring a session bus.
	var wire bytes.Buffer
	conn, err := dbus.NewConn(struct {
		io.ReadCloser
		io.Writer
	}{io.NopCloser(&wire), &wire})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	it := &Item{conn: conn}
	it.props = it.itemProps(platform.TraySpec{})
	for _, activate := range []bool{true, false} {
		spec := platform.TraySpec{Activate: activate}
		it.Update(spec)
		it.Update(spec)
		msg, err := dbus.DecodeMessage(&wire)
		if err != nil {
			t.Fatal(err)
		}
		if msg.Type != dbus.TypeSignal || msg.Headers[dbus.FieldPath].Value() != itemPath ||
			msg.Headers[dbus.FieldInterface].Value() != propsIface || msg.Headers[dbus.FieldMember].Value() != "PropertiesChanged" ||
			msg.Headers[dbus.FieldSignature].Value() != dbus.SignatureOf(itemIface, map[string]dbus.Variant{}, []string{}) ||
			len(msg.Body) != 3 || msg.Body[0] != itemIface || wire.Len() != 0 {
			t.Fatalf("expected one PropertiesChanged signal, got %v (%d bytes left)", msg, wire.Len())
		}
		changed := msg.Body[1].(map[string]dbus.Variant)
		if len(changed) != 1 || changed["ItemIsMenu"].Value() != !activate || len(msg.Body[2].([]string)) != 0 ||
			it.currentProps()["ItemIsMenu"].Value() != !activate {
			t.Fatalf("Activate=%v: signal %v, properties %v", activate, msg.Body, it.currentProps())
		}
	}
}

// Update emits a signal for each changed property and LayoutUpdated with
// a higher revision for a changed menu, and nothing for an equal spec.
func TestUpdate(t *testing.T) {
	requireBus(t)
	spec := platform.TraySpec{
		Icon:    uniform(32, 32, color.NRGBA{R: 0xff, A: 0xff}),
		Tooltip: "one",
		Menu:    []platform.MenuItem{{ID: "x", Title: "X"}},
	}
	it, _ := newItem(t, spec, &events{})
	c := client(t)
	sigs := make(chan *dbus.Signal, 64)
	c.Signal(sigs)
	if err := c.AddMatchSignal(dbus.WithMatchSender(it.name)); err != nil {
		t.Fatal(err)
	}
	// Signals of one sender arrive in order, so each expectation also
	// shows that nothing was emitted before.
	expect := func(want ...string) {
		t.Helper()
		for i := 0; i < len(want); {
			select {
			case sig := <-sigs:
				if strings.HasPrefix(sig.Name, "org.freedesktop.DBus.") {
					continue // NameAcquired for the client's own name
				}
				got := sig.Name[strings.LastIndex(sig.Name, ".")+1:]
				if got == "LayoutUpdated" {
					got = fmt.Sprintf("LayoutUpdated%v", sig.Body)
				}
				if got != want[i] {
					t.Fatalf("signal %s, want %s", got, want[i])
				}
				i++
			case <-time.After(wait):
				t.Fatalf("no signal %s", want[i])
			}
		}
	}

	same := spec
	same.Icon = uniform(32, 32, color.NRGBA{R: 0xff, A: 0xff})
	same.Menu = cloneItems(spec.Menu)
	it.Update(same)
	spec.Tooltip = "two"
	it.Update(spec)
	expect("NewToolTip")

	spec.Icon = uniform(32, 32, color.NRGBA{B: 0xff, A: 0xff})
	spec.Title = "T"
	spec.Menu = []platform.MenuItem{{ID: "y", Title: "Y"}}
	it.Update(spec)
	expect("NewIcon", "NewTitle", "LayoutUpdated[2 0]")
	props := getAll(t, c, it.name, itemPath, itemIface)
	var pms []pixmap
	var tip toolTip
	props["IconPixmap"].Store(&pms)
	props["ToolTip"].Store(&tip)
	if props["Title"].Value() != "T" || tip.Title != "two" || len(pms) == 0 || string(pms[0].Data[:4]) != "\xff\x00\x00\xff" {
		t.Errorf("after Update: Title %v, tooltip %q, pixmaps %d", props["Title"], tip.Title, len(pms))
	}
	if rev, root := getLayout(t, c, it.name, 0, -1); rev != 2 || root.String() != "children-display=submenu\n  label=Y\n" {
		t.Errorf("revision %d:\n%s", rev, root)
	}

	// The menu is copied: changing the caller's items (including Kind) is a change.
	spec.Menu[0].Title = "Y2"
	it.Update(spec)
	expect("LayoutUpdated[3 0]")
	spec.Menu[0].Kind = platform.MenuItemRadio
	it.Update(spec)
	expect("LayoutUpdated[4 0]")
	if rev, root := getLayout(t, c, it.name, 0, -1); rev != 4 || root.String() != "children-display=submenu\n  label=Y2 toggle-state=0 toggle-type=radio\n" {
		t.Errorf("revision %d:\n%s", rev, root)
	}
	spec.Menu = nil
	it.Update(spec)
	spec.Tooltip = "end"
	it.Update(spec)
	expect("LayoutUpdated[5 0]", "NewToolTip")
	if rev, root := getLayout(t, c, it.name, 0, -1); rev != 5 || len(root.children) != 0 {
		t.Errorf("revision %d:\n%s", rev, root)
	}
}

// The item registers again with a restarted watcher.
func TestWatcherRestart(t *testing.T) {
	requireBus(t)
	it, _ := newItem(t, platform.TraySpec{}, &events{})
	w := startWatcher(t)
	expectRegistered(t, w, it.name)
	w.Close()
	expectRegistered(t, startWatcher(t), it.name)
}

// The monitor reports availability changes through post, and nothing after
// Close, including changes posted before.
func TestMonitor(t *testing.T) {
	requireBus(t)
	ui := make(fakeUI, 64)
	var got []bool
	m, err := NewMonitor(ui.post, func(available bool) { got = append(got, available) })
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	expect := func(want ...bool) {
		t.Helper()
		ui.next(t)()
		if !slices.Equal(got, want) || m.Available() != want[len(want)-1] {
			t.Fatalf("changes %v, Available %v, want %v", got, m.Available(), want)
		}
	}
	if m.Available() {
		t.Error("available without a watcher")
	}
	w := startWatcher(t)
	ui.idle(t, 300*time.Millisecond) // a watcher without a host
	w.SetHost(true)
	expect(true)
	w.SetHost(false)
	expect(true, false)
	w.SetHost(true)
	expect(true, false, true)
	w.Close()
	expect(true, false, true, false)

	w = startWatcher(t)
	w.SetHost(true)
	expect(true, false, true, false, true)
	m2, err := NewMonitor(func(func()) { t.Error("second monitor posted") }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !m2.Available() {
		t.Error("a new monitor is not available with a host")
	}
	m2.Close()

	w.SetHost(false)
	fn := ui.next(t)
	m.Close()
	fn()
	w.SetHost(true)
	ui.idle(t, 300*time.Millisecond)
	if len(got) != 5 {
		t.Errorf("changes after Close: %v", got)
	}
}

// Close releases the bus name and drops events, also those posted before.
func TestClose(t *testing.T) {
	requireBus(t)
	h := &events{}
	it, ui := newItem(t, platform.TraySpec{Activate: true}, h)
	c := client(t)
	call(t, c, it.name, itemPath, itemIface+".Activate", int32(0), int32(0))
	fn := ui.next(t)
	it.Close()
	fn()
	it.Close()
	it.Update(platform.TraySpec{Tooltip: "closed"})
	if len(*h) != 0 {
		t.Errorf("events after Close: %v", *h)
	}
	for deadline := time.Now().Add(wait); ; time.Sleep(10 * time.Millisecond) {
		var has bool
		if err := c.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, it.name).Store(&has); err != nil {
			t.Fatal(err)
		}
		if !has {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("bus name not released")
		}
	}
	if err := c.Object(it.name, itemPath).Call(itemIface+".Activate", 0, int32(0), int32(0)).Err; err == nil {
		t.Error("Activate after Close succeeded")
	}
	ui.idle(t, 0)
}

type tokenEvents struct{ events }

func (h *tokenEvents) WithXdgActivationToken(token string, action func()) {
	h.events = append(h.events, token)
	action()
}

func TestActivationTokenIsScopedToOneTrayAction(t *testing.T) {
	h := &tokenEvents{}
	var posted []func()
	it := &Item{h: h, activate: true, post: func(f func()) { posted = append(posted, f) }}
	notifier := (*statusNotifier)(it)
	notifier.ProvideXdgActivationToken("primary")
	notifier.Activate(0, 0)
	notifier.Activate(0, 0)
	notifier.ProvideXdgActivationToken("menu")
	it.menu = it.newMenu([]platform.MenuItem{{ID: "open"}})
	it.event(it.menu, 1, "clicked")
	notifier.ProvideXdgActivationToken("expired")
	it.tokenUntil = time.Now().Add(-time.Second)
	notifier.Activate(0, 0)
	for _, action := range posted {
		action()
	}
	want := []string{"primary", "activated", "activated", "menu", "selected:open", "activated"}
	if !slices.Equal(h.events, want) {
		t.Fatalf("tray actions = %v, want %v", h.events, want)
	}
}

type trayPanelHookEvents struct {
	events
	tokens  []string
	anchors []platform.TrayAnchor
	points  [][2]int32
	opens   int
	usePt   bool
}

func (h *trayPanelHookEvents) WithXdgActivationToken(token string, action func()) {
	h.tokens = append(h.tokens, token)
	action()
}

func (h *trayPanelHookEvents) ActivatedAt(a platform.TrayAnchor) {
	h.anchors = append(h.anchors, a)
}

func (h *trayPanelHookEvents) MenuOpening() {
	h.opens++
	h.events = append(h.events, "opening")
}

type trayPanelPointHookEvents struct {
	trayPanelHookEvents
}

func (h *trayPanelPointHookEvents) ActivatedAtPoint(x, y int32) {
	h.points = append(h.points, [2]int32{x, y})
}

func TestTrayPanelHooks(t *testing.T) {
	hAnchor := &trayPanelHookEvents{}
	var posted []func()
	m := &menu{nodes: map[int32]*menuNode{
		0: {},
		1: {itemID: "show", action: true},
	}}
	it := &Item{h: hAnchor, activate: true, menu: m, post: func(f func()) { posted = append(posted, f) }}
	notifier := (*statusNotifier)(it)
	dm := (*dbusMenu)(it)

	notifier.Activate(120, 40)
	notifier.Activate(0, 0)
	notifier.ProvideXdgActivationToken("menu-tok")
	_, _ = dm.AboutToShow(0)
	_, _, _ = dm.AboutToShowGroup([]int32{0, 1})
	_ = dm.Event(0, "opened", dbus.Variant{}, 0)
	_ = notifier.ContextMenu(50, 60)
	// Confirm MenuOpening did not consume "menu-tok" before clicked fires.
	_ = dm.Event(1, "clicked", dbus.Variant{}, 0)
	for _, fn := range posted {
		fn()
	}
	wantAnchors := []platform.TrayAnchor{
		{HasPoint: true, X: 120, Y: 40},
		{},
	}
	if !slices.Equal(hAnchor.anchors, wantAnchors) {
		t.Fatalf("ActivatedAt anchors = %+v, want %+v", hAnchor.anchors, wantAnchors)
	}
	if hAnchor.opens != 4 {
		t.Fatalf("MenuOpening count = %d, want 4", hAnchor.opens)
	}
	if !slices.Equal(hAnchor.tokens, []string{"menu-tok"}) {
		t.Fatalf("consumed tokens = %v, want [menu-tok]", hAnchor.tokens)
	}
	wantEvents := []string{"opening", "opening", "opening", "opening", "selected:show"}
	if !slices.Equal(hAnchor.events, wantEvents) {
		t.Fatalf("events = %v, want %v", hAnchor.events, wantEvents)
	}

	hPt := &trayPanelPointHookEvents{}
	posted = nil
	itPt := &Item{h: hPt, activate: true, menu: m, post: func(f func()) { posted = append(posted, f) }}
	(*statusNotifier)(itPt).Activate(310, 22)
	for _, fn := range posted {
		fn()
	}
	if !slices.Equal(hPt.points, [][2]int32{{310, 22}}) || len(hPt.anchors) != 0 {
		t.Fatalf("ActivatedAtPoint got points=%v anchors=%v", hPt.points, hPt.anchors)
	}
}

func TestTrayPanelHooksDBus(t *testing.T) {
	requireBus(t)
	_ = startWatcher(t)
	h := &trayPanelHookEvents{}
	it, ui := newItem(t, platform.TraySpec{
		Activate: true,
		Menu:     []platform.MenuItem{{ID: "show", Title: "Show"}},
	}, h)
	c := client(t)

	call(t, c, it.name, itemPath, itemIface+".ProvideXdgActivationToken", "dbus-tok")
	call(t, c, it.name, menuPath, menuIface+".AboutToShow", int32(0))
	ui.next(t)()
	call(t, c, it.name, itemPath, itemIface+".ContextMenu", int32(15), int32(25))
	ui.next(t)()
	call(t, c, it.name, menuPath, menuIface+".Event", int32(1), "clicked", dbus.MakeVariant(""), uint32(0))
	ui.next(t)()
	call(t, c, it.name, itemPath, itemIface+".Activate", int32(222), int32(18))
	ui.next(t)()

	if h.opens != 2 || !slices.Equal(h.tokens, []string{"dbus-tok"}) {
		t.Fatalf("D-Bus opens=%d tokens=%v", h.opens, h.tokens)
	}
	if !slices.Equal(h.anchors, []platform.TrayAnchor{{HasPoint: true, X: 222, Y: 18}}) {
		t.Fatalf("D-Bus anchors = %+v", h.anchors)
	}
}

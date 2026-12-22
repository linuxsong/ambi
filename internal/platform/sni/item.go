package sni

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
	"golang.org/x/image/draw"

	"github.com/linuxsong/ambi/internal/platform"
)

// iconSizes are the pixmap sizes (longer side, pixels) offered to hosts,
// which pick one for their panel.
var iconSizes = [...]int{16, 22, 24, 32, 48}

// callTimeout bounds calls to the watcher made off the UI thread.
const callTimeout = 25 * time.Second

var itemCount atomic.Int32

// Item is a StatusNotifierItem with its dbusmenu.
type Item struct {
	conn *dbus.Conn
	name string // well-known bus name
	id   string // Id property: the program name
	h    platform.TrayHandler
	post func(func())

	closed atomic.Bool

	mu              sync.Mutex
	props           map[string]dbus.Variant // SNI properties; replaced, never modified
	menu            *menu                   // replaced, never modified
	activate        bool                    // TraySpec.Activate
	activationToken string
	tokenUntil      time.Time

	// UI thread only.
	items    []platform.MenuItem // deep copy of the menu shown
	revision uint32
	nextID   int32
}

// New shows spec as a status item; h receives its events through post. It
// fails only without a session bus: without a watcher the item registers
// once one appears.
func New(spec platform.TraySpec, h platform.TrayHandler, post func(func())) (*Item, error) {
	conn, err := connect()
	if err != nil {
		return nil, err
	}
	it := &Item{
		conn: conn, h: h, post: post,
		name: fmt.Sprintf("org.kde.StatusNotifierItem-%d-%d", os.Getpid(), itemCount.Add(1)),
		id:   filepath.Base(os.Args[0]),
	}
	it.props, it.activate = it.itemProps(spec), spec.Activate
	it.items, it.menu = platform.CloneMenuItems(spec.Menu), it.newMenu(spec.Menu)
	if err := it.start(); err != nil {
		conn.Close()
		return nil, err
	}
	return it, nil
}

// start exports the objects, takes the bus name and starts registering
// with the watcher.
func (it *Item) start() error {
	menuProperties := func() map[string]dbus.Variant { return menuProps }
	exports := []struct {
		v     any
		path  dbus.ObjectPath
		iface string
	}{
		{(*statusNotifier)(it), itemPath, itemIface},
		{properties{itemIface, it.currentProps}, itemPath, propsIface},
		{introspect.Introspectable(itemXML), itemPath, introspectIface},
		{(*dbusMenu)(it), menuPath, menuIface},
		{properties{menuIface, menuProperties}, menuPath, propsIface},
		{introspect.Introspectable(menuXML), menuPath, introspectIface},
	}
	for _, e := range exports {
		if err := it.conn.Export(e.v, e.path, e.iface); err != nil {
			return err
		}
	}
	reply, err := it.conn.RequestName(it.name, dbus.NameFlagDoNotQueue)
	if err != nil {
		return err
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		return fmt.Errorf("sni: bus name %s is taken", it.name)
	}
	if err := watchWatcherOwner(it.conn); err != nil {
		return err
	}
	signals := make(chan *dbus.Signal, 16)
	it.conn.Signal(signals)
	go it.watch(signals)
	return nil
}

// watch registers the item with the watcher, and again whenever a watcher
// starts, until the connection is closed.
func (it *Item) watch(signals <-chan *dbus.Signal) {
	it.register()
	for sig := range signals {
		if owner, ok := watcherOwnerChanged(sig); ok && owner != "" {
			it.register()
		}
	}
}

// register fails while there is no watcher; watch retries when one starts.
func (it *Item) register() {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	it.conn.Object(watcherName, watcherPath).CallWithContext(ctx, watcherIface+".RegisterStatusNotifierItem", 0, it.name)
}

// Update replaces what the item shows and signals the changes to hosts.
func (it *Item) Update(spec platform.TraySpec) {
	if it.closed.Load() {
		return
	}
	props := it.itemProps(spec)
	var m *menu
	if !platform.MenuItemsEqual(spec.Menu, it.items) {
		it.items, m = platform.CloneMenuItems(spec.Menu), it.newMenu(spec.Menu)
	}
	it.mu.Lock()
	old := it.props
	it.props, it.activate = props, spec.Activate
	if m != nil {
		it.menu = m
	}
	it.mu.Unlock()
	if !variantEqual(old["IconPixmap"], props["IconPixmap"], pixmapsEqual) {
		_ = it.conn.Emit(itemPath, itemIface+".NewIcon")
	}
	if !variantEqual(old["Title"], props["Title"], func(a, b string) bool { return a == b }) {
		_ = it.conn.Emit(itemPath, itemIface+".NewTitle")
	}
	if !variantEqual(old["ToolTip"], props["ToolTip"], toolTipEqual) {
		_ = it.conn.Emit(itemPath, itemIface+".NewToolTip")
	}
	if old["ItemIsMenu"].Value() != props["ItemIsMenu"].Value() {
		it.conn.Emit(itemPath, propsIface+".PropertiesChanged", itemIface,
			map[string]dbus.Variant{"ItemIsMenu": props["ItemIsMenu"]}, []string{})
	}
	if m != nil {
		it.conn.Emit(menuPath, menuIface+".LayoutUpdated", m.revision, int32(0))
	}
}

// Close removes the item: closing the connection releases its name, so the
// watcher drops it. No handler method is called afterwards.
func (it *Item) Close() {
	if !it.closed.Swap(true) {
		it.conn.Close()
	}
}

// dispatch calls fn with the handler on the UI thread unless the item is
// closed by then.
func (it *Item) dispatch(fn func(platform.TrayHandler)) {
	if it.closed.Load() {
		return
	}
	it.mu.Lock()
	token, until := it.activationToken, it.tokenUntil
	it.activationToken, it.tokenUntil = "", time.Time{}
	it.mu.Unlock()
	it.post(func() {
		if it.closed.Load() {
			return
		}
		if handler, ok := it.h.(interface{ WithXdgActivationToken(string, func()) }); ok && token != "" && time.Now().Before(until) {
			handler.WithXdgActivationToken(token, func() { fn(it.h) })
			return
		}
		fn(it.h)
	})
}

// dispatchNoToken calls fn with the handler on the UI thread without
// consuming any pending XDG activation token.
func (it *Item) dispatchNoToken(fn func(platform.TrayHandler)) {
	if it.closed.Load() {
		return
	}
	it.post(func() {
		if it.closed.Load() {
			return
		}
		fn(it.h)
	})
}

func (it *Item) dispatchMenuOpening() {
	if _, ok := it.h.(platform.TrayMenuOpeningHandler); !ok {
		return
	}
	it.dispatchNoToken(func(h platform.TrayHandler) {
		if mo, ok := h.(platform.TrayMenuOpeningHandler); ok {
			mo.MenuOpening()
		}
	})
}

func (it *Item) currentProps() map[string]dbus.Variant {
	it.mu.Lock()
	defer it.mu.Unlock()
	return it.props
}

// pixmap is an SNI icon image, (iiay).
type pixmap struct {
	Width, Height int32
	Data          []byte // ARGB32 in network byte order, not premultiplied
}

// toolTip is the SNI ToolTip property, (sa(iiay)ss).
type toolTip struct {
	IconName    string
	IconPixmap  []pixmap
	Title       string
	Description string
}

// itemProps returns the SNI properties for spec. Title falls back to the
// program name; Template is ignored.
func (it *Item) itemProps(spec platform.TraySpec) map[string]dbus.Variant {
	title := spec.Title
	if title == "" {
		title = it.id
	}
	none := []pixmap{}
	v := dbus.MakeVariant
	return map[string]dbus.Variant{
		"Category":            v("ApplicationStatus"),
		"Id":                  v(it.id),
		"Title":               v(title),
		"Status":              v("Active"),
		"WindowId":            v(int32(0)),
		"IconThemePath":       v(""),
		"IconName":            v(""),
		"IconPixmap":          v(pixmaps(spec.Icon)),
		"OverlayIconName":     v(""),
		"OverlayIconPixmap":   v(none),
		"AttentionIconName":   v(""),
		"AttentionIconPixmap": v(none),
		"AttentionMovieName":  v(""),
		"ToolTip":             v(toolTip{IconPixmap: none, Title: spec.Tooltip}),
		"ItemIsMenu":          v(!spec.Activate),
		"Menu":                v(menuPath),
	}
}

// pixmaps scales img to iconSizes, keeping its aspect ratio.
func pixmaps(img image.Image) []pixmap {
	out := []pixmap{}
	if img == nil || img.Bounds().Empty() {
		return out
	}
	b := img.Bounds()
	for _, size := range iconSizes {
		w, h := size, size
		if b.Dx() > b.Dy() {
			h = max(1, size*b.Dy()/b.Dx())
		} else {
			w = max(1, size*b.Dx()/b.Dy())
		}
		dst := image.NewNRGBA(image.Rect(0, 0, w, h))
		draw.CatmullRom.Scale(dst, dst.Rect, img, b, draw.Src, nil)
		data := make([]byte, len(dst.Pix))
		for i := 0; i < len(data); i += 4 {
			data[i], data[i+1], data[i+2], data[i+3] = dst.Pix[i+3], dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2]
		}
		out = append(out, pixmap{int32(w), int32(h), data})
	}
	return out
}

func variantEqual[T any](a, b dbus.Variant, eq func(T, T) bool) bool {
	av, aOK := a.Value().(T)
	bv, bOK := b.Value().(T)
	return aOK && bOK && eq(av, bv)
}

func pixmapsEqual(a, b []pixmap) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Width != b[i].Width || a[i].Height != b[i].Height || !bytes.Equal(a[i].Data, b[i].Data) {
			return false
		}
	}
	return true
}

func toolTipEqual(a, b toolTip) bool {
	return a.IconName == b.IconName &&
		a.Title == b.Title &&
		a.Description == b.Description &&
		pixmapsEqual(a.IconPixmap, b.IconPixmap)
}

// statusNotifier exports the org.kde.StatusNotifierItem methods of an Item.
type statusNotifier Item

// Activate is the primary click. It reaches the handler only with
// TraySpec.Activate; otherwise ItemIsMenu asks hosts to open the menu.
func (s *statusNotifier) Activate(x, y int32) *dbus.Error {
	it := (*Item)(s)
	it.mu.Lock()
	activate := it.activate
	it.mu.Unlock()
	if activate {
		it.dispatch(func(h platform.TrayHandler) {
			if ph, ok := h.(interface{ ActivatedAtPoint(x, y int32) }); ok {
				ph.ActivatedAtPoint(x, y)
				return
			}
			if ah, ok := h.(platform.TrayAnchorHandler); ok {
				var anchor platform.TrayAnchor
				if x != 0 || y != 0 {
					anchor = platform.TrayAnchor{HasPoint: true, X: float32(x), Y: float32(y)}
				}
				ah.ActivatedAt(anchor)
				return
			}
			h.Activated()
		})
	}
	return nil
}

// ContextMenu notifies TrayMenuOpeningHandler before hosts open the menu.
func (s *statusNotifier) ContextMenu(x, y int32) *dbus.Error {
	(*Item)(s).dispatchMenuOpening()
	return nil
}

// SecondaryActivate (middle click) does nothing.
func (s *statusNotifier) SecondaryActivate(x, y int32) *dbus.Error { return nil }

// Scroll does nothing.
func (s *statusNotifier) Scroll(delta int32, orientation string) *dbus.Error { return nil }

// ProvideXdgActivationToken stores the host's token for the next action.
func (s *statusNotifier) ProvideXdgActivationToken(token string) *dbus.Error {
	it := (*Item)(s)
	it.mu.Lock()
	it.activationToken, it.tokenUntil = token, time.Now().Add(5*time.Second)
	it.mu.Unlock()
	return nil
}

const itemXML = introspect.IntrospectDeclarationString + `<node>
	<interface name="org.kde.StatusNotifierItem">
		<property name="Category" type="s" access="read"/>
		<property name="Id" type="s" access="read"/>
		<property name="Title" type="s" access="read"/>
		<property name="Status" type="s" access="read"/>
		<property name="WindowId" type="i" access="read"/>
		<property name="IconThemePath" type="s" access="read"/>
		<property name="IconName" type="s" access="read"/>
		<property name="IconPixmap" type="a(iiay)" access="read"/>
		<property name="OverlayIconName" type="s" access="read"/>
		<property name="OverlayIconPixmap" type="a(iiay)" access="read"/>
		<property name="AttentionIconName" type="s" access="read"/>
		<property name="AttentionIconPixmap" type="a(iiay)" access="read"/>
		<property name="AttentionMovieName" type="s" access="read"/>
		<property name="ToolTip" type="(sa(iiay)ss)" access="read"/>
		<property name="ItemIsMenu" type="b" access="read"/>
		<property name="Menu" type="o" access="read"/>
		<method name="Activate">
			<arg name="x" type="i" direction="in"/>
			<arg name="y" type="i" direction="in"/>
		</method>
		<method name="ContextMenu">
			<arg name="x" type="i" direction="in"/>
			<arg name="y" type="i" direction="in"/>
		</method>
		<method name="SecondaryActivate">
			<arg name="x" type="i" direction="in"/>
			<arg name="y" type="i" direction="in"/>
		</method>
		<method name="Scroll">
			<arg name="delta" type="i" direction="in"/>
			<arg name="orientation" type="s" direction="in"/>
		</method>
		<method name="ProvideXdgActivationToken">
			<arg name="token" type="s" direction="in"/>
		</method>
		<signal name="NewTitle"/>
		<signal name="NewIcon"/>
		<signal name="NewToolTip"/>
	</interface>` + prop.IntrospectDataString + introspect.IntrospectDataString + `</node>`

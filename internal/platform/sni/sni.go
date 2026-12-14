// Package sni shows Linux status items (tray icons) over D-Bus: an Item is
// a StatusNotifierItem (org.kde.StatusNotifierItem) whose menu is exported
// as com.canonical.dbusmenu, and a Monitor reports whether a tray host
// shows status items. Both are independent of the window system.
//
// Every Item and Monitor has its own private session bus connection
// (github.com/godbus/dbus/v5, pure Go). A missing session bus is an error;
// no bus is autolaunched. An Item owns the name
// org.kde.StatusNotifierItem-<pid>-<n>, exports /StatusNotifierItem and
// /MenuBar and registers with org.kde.StatusNotifierWatcher, again whenever
// the watcher's owner changes, so it appears once a tray host starts.
// Hosts draw the menu themselves from GetLayout.
//
// Threading: godbus calls exported methods on its own goroutines. They are
// answered from immutable snapshots under a mutex and never wait for the UI
// thread. Events (Activate, a clicked menu item, availability changes) are
// handed to the post function given to New or NewMonitor, which runs them
// on the UI thread. Update and Close must be called on that thread; after
// Close no event is delivered, including events posted before Close.
package sni

import (
	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

const (
	watcherName  = "org.kde.StatusNotifierWatcher"
	watcherPath  = dbus.ObjectPath("/StatusNotifierWatcher")
	watcherIface = "org.kde.StatusNotifierWatcher"

	itemPath  = dbus.ObjectPath("/StatusNotifierItem")
	itemIface = "org.kde.StatusNotifierItem"
	menuPath  = dbus.ObjectPath("/MenuBar")
	menuIface = "com.canonical.dbusmenu"

	propsIface      = "org.freedesktop.DBus.Properties"
	introspectIface = "org.freedesktop.DBus.Introspectable"
)

// connect opens a private connection to the session bus. Unlike
// dbus.ConnectSessionBus it never autolaunches a bus (dbus-launch).
func connect() (*dbus.Conn, error) {
	conn, err := dbus.SessionBusPrivateNoAutoStartup()
	if err != nil {
		return nil, err
	}
	if err = conn.Auth(nil); err == nil {
		err = conn.Hello()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// watcherOwnerChanged reports whether sig is a NameOwnerChanged signal for
// the watcher's name, and its new owner ("" when the watcher went away).
func watcherOwnerChanged(sig *dbus.Signal) (owner string, ok bool) {
	if sig.Name != "org.freedesktop.DBus.NameOwnerChanged" || len(sig.Body) != 3 {
		return "", false
	}
	name, _ := sig.Body[0].(string)
	owner, _ = sig.Body[2].(string)
	return owner, name == watcherName
}

// watchWatcherOwner subscribes conn to the watcher's NameOwnerChanged.
func watchWatcherOwner(conn *dbus.Conn) error {
	return conn.AddMatchSignal(
		dbus.WithMatchSender("org.freedesktop.DBus"),
		dbus.WithMatchInterface("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchArg(0, watcherName))
}

// properties implements org.freedesktop.DBus.Properties for one interface
// with read-only values. all returns a map that is never modified. (godbus's
// prop.Properties is not used: it updates slice values in place, while a
// reply holding the old value may still be encoded.)
type properties struct {
	iface string
	all   func() map[string]dbus.Variant
}

func (p properties) Get(iface, name string) (dbus.Variant, *dbus.Error) {
	if iface != p.iface && iface != "" {
		return dbus.Variant{}, prop.ErrIfaceNotFound
	}
	v, ok := p.all()[name]
	if !ok {
		return dbus.Variant{}, prop.ErrPropNotFound
	}
	return v, nil
}

func (p properties) GetAll(iface string) (map[string]dbus.Variant, *dbus.Error) {
	if iface != p.iface && iface != "" {
		return nil, prop.ErrIfaceNotFound
	}
	return p.all(), nil
}

func (p properties) Set(string, string, dbus.Variant) *dbus.Error { return prop.ErrReadOnly }

// errInvalidArgs is returned for unknown menu item IDs and properties.
func errInvalidArgs(msg string) *dbus.Error {
	return dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", []any{msg})
}

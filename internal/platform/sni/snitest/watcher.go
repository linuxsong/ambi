// Package snitest provides a fake StatusNotifierWatcher, with a fake tray
// host, on the session bus for tests (run them under dbus-run-session).
package snitest

import (
	"fmt"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

const (
	name  = "org.kde.StatusNotifierWatcher"
	path  = dbus.ObjectPath("/StatusNotifierWatcher")
	iface = "org.kde.StatusNotifierWatcher"
)

// Watcher owns org.kde.StatusNotifierWatcher and records registrations.
type Watcher struct {
	conn       *dbus.Conn
	props      *prop.Properties
	registered chan string
}

// Start takes the watcher's name on the session bus, without a host.
func Start() (*Watcher, error) {
	conn, err := dbus.SessionBusPrivateNoAutoStartup()
	if err != nil {
		return nil, err
	}
	if err = conn.Auth(nil); err == nil {
		err = conn.Hello()
	}
	w := &Watcher{conn: conn, registered: make(chan string, 64)}
	if err == nil {
		err = conn.Export((*methods)(w), path, iface)
	}
	if err == nil {
		w.props, err = prop.Export(conn, path, prop.Map{iface: {
			"IsStatusNotifierHostRegistered": {Value: false, Emit: prop.EmitFalse},
		}})
	}
	var reply dbus.RequestNameReply
	if err == nil {
		reply, err = conn.RequestName(name, dbus.NameFlagDoNotQueue)
	}
	if err == nil && reply != dbus.RequestNameReplyPrimaryOwner {
		err = fmt.Errorf("snitest: %s is taken", name)
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return w, nil
}

// Registered returns the service of the next RegisterStatusNotifierItem
// call, or false after timeout.
func (w *Watcher) Registered(timeout time.Duration) (string, bool) {
	select {
	case s := <-w.registered:
		return s, true
	case <-time.After(timeout):
		return "", false
	}
}

// SetHost changes IsStatusNotifierHostRegistered and emits
// StatusNotifierHostRegistered or StatusNotifierHostUnregistered.
func (w *Watcher) SetHost(registered bool) error {
	w.props.SetMust(iface, "IsStatusNotifierHostRegistered", registered)
	signal := "StatusNotifierHostUnregistered"
	if registered {
		signal = "StatusNotifierHostRegistered"
	}
	return w.conn.Emit(path, iface+"."+signal)
}

// Close disconnects, which releases the watcher's name.
func (w *Watcher) Close() error { return w.conn.Close() }

// Conn returns the watcher's connection, for calls a host would make.
func (w *Watcher) Conn() *dbus.Conn { return w.conn }

type methods Watcher

func (m *methods) RegisterStatusNotifierItem(service string) *dbus.Error {
	select {
	case m.registered <- service:
	default:
	}
	return nil
}

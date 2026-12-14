package sni

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
)

// firstQueryTimeout bounds the query NewMonitor makes on the UI thread; a
// watcher that is slower is queried again off the UI thread.
const firstQueryTimeout = time.Second

// Monitor tracks whether a tray host shows status items: a
// StatusNotifierWatcher exists and reports a registered host.
type Monitor struct {
	conn      *dbus.Conn
	post      func(func())
	changed   func(available bool)
	available atomic.Bool
	closed    atomic.Bool
}

// NewMonitor starts tracking availability; changed is called through post
// whenever Available changes. It fails only without a session bus.
func NewMonitor(post func(func()), changed func(available bool)) (*Monitor, error) {
	conn, err := connect()
	if err != nil {
		return nil, err
	}
	m := &Monitor{conn: conn, post: post, changed: changed}
	err = watchWatcherOwner(conn)
	for _, member := range []string{"StatusNotifierHostRegistered", "StatusNotifierHostUnregistered"} {
		if err == nil {
			err = conn.AddMatchSignal(dbus.WithMatchInterface(watcherIface), dbus.WithMatchMember(member))
		}
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	signals := make(chan *dbus.Signal, 16)
	conn.Signal(signals)
	m.available.Store(m.query(firstQueryTimeout))
	go m.watch(signals)
	return m, nil
}

// Available reports whether a tray host shows status items.
func (m *Monitor) Available() bool { return m.available.Load() }

// Close stops tracking; changed is not called afterwards.
func (m *Monitor) Close() {
	if !m.closed.Swap(true) {
		m.conn.Close()
	}
}

// watch queries the watcher again (also after a first query that timed
// out) and after every signal, until the connection is closed.
func (m *Monitor) watch(signals <-chan *dbus.Signal) {
	m.refresh()
	for range signals {
		m.refresh()
	}
}

func (m *Monitor) refresh() {
	available := m.query(callTimeout)
	if m.available.Swap(available) == available || m.closed.Load() {
		return
	}
	m.post(func() {
		if !m.closed.Load() {
			m.changed(available)
		}
	})
}

// query asks the watcher, without starting one, whether a host is
// registered.
func (m *Monitor) query(timeout time.Duration) bool {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var v dbus.Variant
	err := m.conn.Object(watcherName, watcherPath).CallWithContext(ctx, propsIface+".Get", dbus.FlagNoAutoStart,
		watcherIface, "IsStatusNotifierHostRegistered").Store(&v)
	registered, _ := v.Value().(bool)
	return err == nil && registered
}

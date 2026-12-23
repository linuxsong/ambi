//go:build linux && !android && (amd64 || arm64)

package accesskit

import (
	"context"
	"sync"
	"time"
)

type listenerObserver func(context.Context, func(int))

var unixRegistry registryMonitor

// registryMonitor shares one auxiliary-bus connection across native window
// registrations. A replacement joins only on its own activation callback.
type registryMonitor struct {
	mu        sync.Mutex
	members   map[*unixRegistration]struct{}
	stop      context.CancelFunc
	listeners int
	ready     bool
}

func (m *registryMonitor) add(registration *unixRegistration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.members == nil {
		m.members = make(map[*unixRegistration]struct{})
	}
	m.members[registration] = struct{}{}
	if m.stop == nil {
		m.start(registration.adapter.observeListeners)
	}
}

func (m *registryMonitor) remove(registration *unixRegistration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.members, registration)
	if len(m.members) == 0 {
		m.ready, m.listeners = false, 0
		if m.stop != nil {
			m.stop()
		}
	}
}

func (m *registryMonitor) count(registration *unixRegistration) (int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, joined := m.members[registration]
	return m.listeners, joined && m.ready
}

type notifyTarget struct {
	reg  *unixRegistration
	post func(func())
}

// start is called with mu held. Keep a canceled watch installed until it
// finishes closing so its replacement cannot open a second connection.
func (m *registryMonitor) start(observe listenerObserver) {
	ctx, cancel := context.WithCancel(context.Background())
	m.stop = cancel
	go func() {
		// A failed bus query can end the watch without a native activation
		// change. Keep the registrations and retry on this same goroutine.
		for delay := 100 * time.Millisecond; ctx.Err() == nil; delay = min(delay*2, 5*time.Second) {
			watch, stop := context.WithCancel(ctx)
			observe(watch, func(listeners int) {
				m.mu.Lock()
				var targets []notifyTarget
				if watch.Err() == nil {
					targets = m.takeNotifyTargets(listeners, true)
				}
				m.mu.Unlock()
				dispatchNotifyTargets(targets)
			})
			stop()
			m.notify(0, false)
			select {
			case <-ctx.Done():
			case <-time.After(delay):
			}
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.stop = nil
		for r := range m.members {
			// A new window joined while the canceled watch was closing.
			m.start(r.adapter.observeListeners)
			break
		}
	}()
}

// takeNotifyTargets updates the snapshot under mu and returns the registrations
// to notify after releasing mu so post callbacks never run while holding mu.
func (m *registryMonitor) takeNotifyTargets(listeners int, ready bool) []notifyTarget {
	changed := m.ready != ready || (m.listeners > 0) != (listeners > 0)
	m.listeners, m.ready = listeners, ready
	if !changed {
		return nil
	}
	targets := make([]notifyTarget, 0, len(m.members))
	for r := range m.members {
		if r.post != nil {
			targets = append(targets, notifyTarget{reg: r, post: r.post})
		}
	}
	return targets
}

func dispatchNotifyTargets(targets []notifyTarget) {
	for _, t := range targets {
		t.post(func() { t.reg.adapter.registryChanged(t.reg) })
	}
}

func (m *registryMonitor) notify(listeners int, ready bool) {
	m.mu.Lock()
	targets := m.takeNotifyTargets(listeners, ready)
	m.mu.Unlock()
	dispatchNotifyTargets(targets)
}

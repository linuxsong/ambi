//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"slices"
	"sync"

	"github.com/godbus/dbus/v5"
)

const defaultOrderedEventCap = 256

type senderBatch struct {
	readyPending  bool
	hasSnap       bool
	snap          *busSnapshot
	ordered       []busSignal
	overflow      bool
	overflowError string
}

// signalSender serializes all outbound AT-SPI2 Cache and Event D-Bus signals
// for one connection on a single goroutine.
// Lock order: busManager.mu -> busManager.pubMu -> signalSender.mu (leaf).
// No D-Bus I/O or UI Post runs while holding mu. sent is owned exclusively by
// the sender goroutine.
type signalSender struct {
	connGen     uint64
	conn        *dbus.Conn
	busName     string
	orderedCap  int
	onOverflow  func(connGen uint64, reason string)
	onWriteFail func(connGen uint64)
	emitFn      func(path dbus.ObjectPath, name string, values ...any) error

	mu             sync.Mutex
	closed         bool
	readyPending   bool
	latestSnap     *busSnapshot
	hasLatestSnap  bool
	ordered        []busSignal
	overflow       bool
	overflowReason string
	overflowOnce   sync.Once

	wakeCh chan struct{}
	done   chan struct{}

	// Sender-goroutine-exclusive state (no lock).
	sent *busSnapshot
}

func newSignalSender(
	connGen uint64,
	conn *dbus.Conn,
	busName string,
	orderedCap int,
	onOverflow func(connGen uint64, reason string),
	onWriteFail func(connGen uint64),
) *signalSender {
	if orderedCap <= 0 {
		orderedCap = defaultOrderedEventCap
	}
	s := &signalSender{
		connGen:     connGen,
		conn:        conn,
		busName:     busName,
		orderedCap:  orderedCap,
		onOverflow:  onOverflow,
		onWriteFail: onWriteFail,
		wakeCh:      make(chan struct{}, 1),
		done:        make(chan struct{}),
	}
	if conn != nil {
		s.emitFn = conn.Emit
	}
	go s.run()
	return s
}

func (s *signalSender) notifyOverflow(reason string) {
	if s.onOverflow == nil {
		return
	}
	s.overflowOnce.Do(func() {
		s.onOverflow(s.connGen, reason)
	})
}

func (s *signalSender) markReady() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.readyPending = true
	s.mu.Unlock()
	notifyWake(s.wakeCh)
}

func (s *signalSender) publishSnapshot(snap *busSnapshot) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.latestSnap = snap
	s.hasLatestSnap = true
	s.mu.Unlock()
	notifyWake(s.wakeCh)
}

// publishOrderedSnapshot preserves a discrete transition (such as a legacy
// fallback Status slot clear-then-announce frame) without letting a subsequent
// latestSnap overwrite coalesce it away. It remains strictly bounded by orderedCap.
func (s *signalSender) publishOrderedSnapshot(snap *busSnapshot) {
	if s == nil {
		return
	}
	var reason string
	overflowed := false
	s.mu.Lock()
	if s.closed || s.overflow {
		s.mu.Unlock()
		return
	}
	extra := 1
	if s.hasLatestSnap {
		extra = 2
	}
	if len(s.ordered)+extra > s.orderedCap {
		s.overflow = true
		s.overflowReason = "ordered AT-SPI event queue overflow"
		s.ordered = nil
		s.latestSnap = nil
		s.hasLatestSnap = false
		reason = s.overflowReason
		overflowed = true
	} else {
		if s.hasLatestSnap {
			s.ordered = append(s.ordered, busSignal{kind: sigSnapshotBarrier, snap: s.latestSnap})
			s.latestSnap = nil
			s.hasLatestSnap = false
		}
		s.ordered = append(s.ordered, busSignal{kind: sigSnapshotBarrier, snap: snap})
	}
	s.mu.Unlock()
	notifyWake(s.wakeCh)
	if overflowed {
		s.notifyOverflow(reason)
	}
}

// enqueueOrdered appends an ordered non-coalescible signal (such as
// Event.Object.Announcement) without blocking the UI thread. When ordered
// reaches orderedCap, overflow is latched and onOverflow is invoked outside mu.
func (s *signalSender) enqueueOrdered(sig busSignal) (accepted, overflowed bool) {
	if s == nil {
		return false, false
	}
	var reason string
	s.mu.Lock()
	if s.closed || s.overflow {
		s.mu.Unlock()
		return false, false
	}
	if len(s.ordered) >= s.orderedCap {
		s.overflow = true
		s.overflowReason = "ordered AT-SPI event queue overflow"
		s.ordered = nil
		reason = s.overflowReason
		overflowed = true
	} else {
		s.ordered = append(s.ordered, sig)
		accepted = true
	}
	s.mu.Unlock()
	notifyWake(s.wakeCh)
	if overflowed {
		s.notifyOverflow(reason)
	}
	return accepted, overflowed
}

func (s *signalSender) beginClose() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	s.ordered = nil
	s.latestSnap = nil
	s.hasLatestSnap = false
	s.readyPending = false
	s.mu.Unlock()
	notifyWake(s.wakeCh)
}

func (s *signalSender) waitDone() {
	if s == nil {
		return
	}
	<-s.done
}

func (s *signalSender) takeBatch() (batch senderBatch, hasWork, closed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return senderBatch{}, false, true
	}
	if s.overflow {
		return senderBatch{overflow: true, overflowError: s.overflowReason}, true, false
	}
	if !s.readyPending && !s.hasLatestSnap && len(s.ordered) == 0 {
		return senderBatch{}, false, false
	}
	batch.readyPending = s.readyPending
	s.readyPending = false
	if s.hasLatestSnap {
		batch.hasSnap = true
		batch.snap = s.latestSnap
		s.hasLatestSnap = false
	}
	if len(s.ordered) > 0 {
		batch.ordered = s.ordered
		s.ordered = nil
	}
	return batch, true, false
}

func (s *signalSender) isClosed() bool {
	s.mu.Lock()
	c := s.closed
	s.mu.Unlock()
	return c
}

func (s *signalSender) run() {
	defer close(s.done)
	for {
		batch, hasWork, closed := s.takeBatch()
		if closed {
			return
		}
		if !hasWork {
			<-s.wakeCh
			continue
		}
		if batch.overflow {
			s.notifyOverflow(batch.overflowError)
			return
		}
		if !s.processBatch(batch) {
			return
		}
	}
}

func (s *signalSender) processBatch(batch senderBatch) bool {
	if batch.readyPending {
		// Align sent cursor to the snapshot visible at Ready so clients calling
		// GetItems() immediately after Ready do not receive duplicate AddAccessible.
		readySnap := batch.snap
		if !batch.hasSnap {
			for i := range slices.Backward(batch.ordered) {
				if batch.ordered[i].kind == sigSnapshotBarrier {
					readySnap = batch.ordered[i].snap
					break
				}
			}
		}
		if readySnap != nil {
			s.sent = readySnap
		} else {
			s.sent = &busSnapshot{connGen: s.connGen}
		}
		if !s.emitSignal(busSignal{kind: sigCacheReady, path: cachePath, iface: cacheIface, member: "Ready"}) {
			return false
		}
		for i := range batch.ordered {
			if batch.ordered[i].kind != sigSnapshotBarrier {
				if !s.emitSignal(batch.ordered[i]) {
					return false
				}
			}
		}
		return true
	}
	// Flush ordered snapshot barriers first so discrete fallback clear frames
	// stay strictly ordered ahead of any newer coalesced latestSnap.
	for i := range batch.ordered {
		if batch.ordered[i].kind != sigSnapshotBarrier {
			continue
		}
		if !s.emitSnapshotDiff(batch.ordered[i].snap) {
			return false
		}
	}
	if batch.hasSnap && !s.emitSnapshotDiff(batch.snap) {
		return false
	}
	for i := range batch.ordered {
		if batch.ordered[i].kind == sigSnapshotBarrier {
			continue
		}
		if !s.emitSignal(batch.ordered[i]) {
			return false
		}
	}
	return true
}

func (s *signalSender) emitSnapshotDiff(next *busSnapshot) bool {
	diffs := diffBusSnapshots(s.busName, s.sent, next)
	for i := range diffs {
		if !s.emitSignal(diffs[i]) {
			return false
		}
	}
	s.sent = next
	return true
}

func (s *signalSender) emitSignal(sig busSignal) bool {
	if s.isClosed() {
		return false
	}
	if s.emitFn == nil {
		return true
	}
	var err error
	fullName := sig.iface + "." + sig.member
	switch sig.kind {
	case sigCacheReady:
		err = s.emitFn(sig.path, fullName)
	case sigCacheAdd:
		err = s.emitFn(sig.path, fullName, sig.cacheItem)
	case sigCacheRemove:
		err = s.emitFn(sig.path, fullName, sig.cacheRef)
	case sigEvent:
		err = s.emitFn(sig.path, fullName, sig.detail, sig.detail1, sig.detail2, sig.anyData, emptyEventProps)
	case sigSnapshotBarrier:
		return true
	}
	if err == nil {
		return true
	}
	if !s.isClosed() && s.onWriteFail != nil {
		s.onWriteFail(s.connGen)
	}
	return false
}

//go:build linux && !android && (amd64 || arm64)

package atspi

import (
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
	emitFn func(path dbus.ObjectPath, name string, values ...any) error,
	busName string,
	orderedCap int,
	onOverflow func(connGen uint64, reason string),
	onWriteFail func(connGen uint64),
) *signalSender {
	if orderedCap <= 0 {
		orderedCap = defaultOrderedEventCap
	}
	if emitFn == nil && conn != nil {
		emitFn = conn.Emit
	}
	s := &signalSender{
		connGen:     connGen,
		conn:        conn,
		busName:     busName,
		orderedCap:  orderedCap,
		onOverflow:  onOverflow,
		onWriteFail: onWriteFail,
		emitFn:      emitFn,
		wakeCh:      make(chan struct{}, 1),
		done:        make(chan struct{}),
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
	if s.closed || s.overflow {
		s.mu.Unlock()
		return
	}
	s.latestSnap = snap
	s.hasLatestSnap = true
	s.mu.Unlock()
	notifyWake(s.wakeCh)
}

func (s *signalSender) appendOrderedLocked(sig busSignal) (accepted, overflowed bool, reason string) {
	if s.closed || s.overflow {
		return false, false, ""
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
		return false, true, s.overflowReason
	}
	if s.hasLatestSnap {
		s.ordered = append(s.ordered, busSignal{kind: sigSnapshotBarrier, snap: s.latestSnap})
		s.latestSnap = nil
		s.hasLatestSnap = false
	}
	s.ordered = append(s.ordered, sig)
	return true, false, ""
}

// publishOrderedSnapshot preserves a discrete transition (such as a TextChanged
// edit or a legacy fallback Status slot step) without letting a subsequent
// latestSnap overwrite coalesce it away. It remains strictly bounded by orderedCap.
func (s *signalSender) publishOrderedSnapshot(snap *busSnapshot) {
	if s == nil {
		return
	}
	s.mu.Lock()
	_, overflowed, reason := s.appendOrderedLocked(busSignal{kind: sigSnapshotBarrier, snap: snap})
	s.mu.Unlock()
	notifyWake(s.wakeCh)
	if overflowed {
		s.notifyOverflow(reason)
	}
}

// enqueueOrdered appends an ordered non-coalescible signal (such as
// Event.Object.Announcement) without blocking the UI thread. Any prior
// latestSnap is frozen into ordered first to preserve strict causal ordering.
func (s *signalSender) enqueueOrdered(sig busSignal) (accepted, overflowed bool) {
	if s == nil {
		return false, false
	}
	s.mu.Lock()
	accepted, overflowed, reason := s.appendOrderedLocked(sig)
	s.mu.Unlock()
	notifyWake(s.wakeCh)
	if overflowed {
		s.notifyOverflow(reason)
	}
	return accepted, overflowed
}

// cancelWindowAnnouncements drops queued direct Announcement signals belonging
// to winID before they leave the sender goroutine.
func (s *signalSender) cancelWindowAnnouncements(winID uint64) {
	if s == nil || winID == 0 {
		return
	}
	s.mu.Lock()
	if !s.closed && len(s.ordered) > 0 {
		dst := 0
		for i := range s.ordered {
			if s.ordered[i].kind == sigAnnouncement && s.ordered[i].winID == winID {
				continue
			}
			if dst != i {
				s.ordered[dst] = s.ordered[i]
			}
			dst++
		}
		clear(s.ordered[dst:])
		s.ordered = s.ordered[:dst]
	}
	s.mu.Unlock()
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
		// Initialize sent to the empty application root before emitting Ready so
		// any queued or coalesced window snapshots still emit full initial events.
		s.sent = &busSnapshot{connGen: s.connGen}
		if !s.emitSignal(busSignal{kind: sigCacheReady, path: cachePath, iface: cacheIface, member: "Ready"}) {
			return false
		}
	}
	// Replay ordered items in strict arrival order (snapshot barriers interleaved
	// with announcements), then flush the newest coalesced latestSnap last.
	for i := range batch.ordered {
		if batch.ordered[i].kind == sigSnapshotBarrier {
			if !s.emitSnapshotDiff(batch.ordered[i].snap) {
				return false
			}
			continue
		}
		if !s.emitSignal(batch.ordered[i]) {
			return false
		}
	}
	if batch.hasSnap && !s.emitSnapshotDiff(batch.snap) {
		return false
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
	case sigEvent, sigAnnouncement:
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

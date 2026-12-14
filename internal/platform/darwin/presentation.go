//go:build ambi_metrics

package darwin

import (
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	presentSlotStaticCap = 32
	presentSlotSlowCap   = 64
	feedbackRingCap      = 64
	feedbackOverflowCap  = 512
	staleSlotTimeout     = 2 * time.Second
)

var (
	slotTimeOrigin            = time.Now()
	metalLayerPendingBindings atomic.Int64
	metalLayerSlots           *presentSlotPool
)

const (
	slotFree uint64 = iota
	slotBusy
	slotBound
	slotConsuming
)

const (
	slotStateMask = uint64(3)
	slotGenShift  = 2
	slotGenStep   = uint64(1) << slotGenShift
)

func slotState(stateGen uint64) uint64 { return stateGen & slotStateMask }

func slotGen(stateGen uint64) uint64 { return stateGen >> slotGenShift }

func slotWithState(cur, state uint64) uint64 {
	return (cur &^ slotStateMask) | (state & slotStateMask)
}

func slotNextGen(cur, state uint64) uint64 {
	return ((cur &^ slotStateMask) + slotGenStep) | (state & slotStateMask)
}

// presentedTimestamp converts a CoreAnimation / Metal media timestamp
// (mach_absolute_time seconds, matching CACurrentMediaTime) into Go's monotonic
// time.Time domain anchored to the paired (now, mediaNow) sample.
func presentedTimestamp(now time.Time, mediaNow, presentedTime float64) (time.Time, bool) {
	if presentedTime <= 0 || mediaNow <= 0 ||
		math.IsNaN(presentedTime) || math.IsNaN(mediaNow) ||
		math.IsInf(presentedTime, 0) || math.IsInf(mediaNow, 0) {
		return time.Time{}, false
	}
	delta := presentedTime - mediaNow
	if delta < -10 || delta > 10 {
		return time.Time{}, false
	}
	return now.Add(time.Duration(math.Round(delta * float64(time.Second)))), true
}

type mediaClockAnchor struct {
	host  time.Time
	media float64
}

// mediaClockConverter anchors Go's monotonic time.Time domain to CoreAnimation's
// CACurrentMediaTime domain using a minimum-bracket RTT sample so per-frame
// conversions avoid per-frame FFI jitter and recalibrate automatically after sleep.
type mediaClockConverter struct {
	mu     sync.Mutex
	anchor atomic.Pointer[mediaClockAnchor]
}

func (c *mediaClockConverter) ensure(sampleMedia func() float64) *mediaClockAnchor {
	if a := c.anchor.Load(); a != nil {
		return a
	}
	return c.recalibrate(sampleMedia, true)
}

func (c *mediaClockConverter) recalibrate(sampleMedia func() float64, keepExisting bool) *mediaClockAnchor {
	if sampleMedia == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if keepExisting {
		if a := c.anchor.Load(); a != nil {
			return a
		}
	}
	var best *mediaClockAnchor
	bestSpan := time.Duration(math.MaxInt64)
	for range 16 {
		t1 := time.Now()
		m := sampleMedia()
		t2 := time.Now()
		if m <= 0 || math.IsNaN(m) || math.IsInf(m, 0) {
			continue
		}
		if span := t2.Sub(t1); span >= 0 && span < bestSpan {
			bestSpan = span
			best = &mediaClockAnchor{
				host:  t1.Add(span / 2),
				media: m,
			}
		}
	}
	if best != nil {
		c.anchor.Store(best)
	}
	return best
}

func (c *mediaClockConverter) convert(now time.Time, presentedTime float64, sampleMedia func() float64) (time.Time, bool) {
	if presentedTime <= 0 || math.IsNaN(presentedTime) || math.IsInf(presentedTime, 0) {
		return time.Time{}, false
	}
	a := c.ensure(sampleMedia)
	if a == nil {
		return time.Time{}, false
	}
	expected := a.media + now.Sub(a.host).Seconds()
	skew := presentedTime - expected
	if skew < -0.5 || skew > 0.5 {
		a = c.recalibrate(sampleMedia, false)
		if a == nil {
			return time.Time{}, false
		}
		skew = presentedTime - (a.media + now.Sub(a.host).Seconds())
		if skew < -10 || skew > 10 {
			return time.Time{}, false
		}
	}
	return a.host.Add(time.Duration(math.Round((presentedTime - a.media) * float64(time.Second)))), true
}

// presentSlot represents one reusable presentation callback binding.
// Pre-allocated static slots allow hot-path nextDrawable interception without
// heap allocations or Objective-C block creation.
type presentSlot struct {
	stateGen     atomic.Uint64
	slow         bool
	windowToken  atomic.Uint64
	frameID      atomic.Uint64
	drawable     atomic.Uintptr
	acquiredNano atomic.Int64
	handler      uintptr
	pool         *presentSlotPool
}

// presentSlotPool manages fixed pre-allocated callback slots plus a bounded
// dynamic slow path when static capacity is temporarily exhausted.
type presentSlotPool struct {
	staticSlots   []presentSlot
	slowCap       int
	initHandler   func(*presentSlot) uintptr
	cursor        atomic.Uint64
	slowMu        sync.Mutex
	slowSlots     []*presentSlot
	slowAllocHits atomic.Uint64
	overflowDrops atomic.Uint64
	staleReclaims atomic.Uint64
	cancels       atomic.Uint64
}

func newPresentSlotPool(staticCap, slowCap int, initHandler func(*presentSlot) uintptr) *presentSlotPool {
	p := &presentSlotPool{
		staticSlots: make([]presentSlot, staticCap),
		slowCap:     slowCap,
		initHandler: initHandler,
	}
	for i := range p.staticSlots {
		s := &p.staticSlots[i]
		s.pool = p
		if initHandler != nil {
			s.handler = initHandler(s)
		}
	}
	return p
}

func (p *presentSlotPool) acquire(windowToken, frameID uint64) *presentSlot {
	return p.acquireDrawableAt(windowToken, frameID, 0, int64(time.Since(slotTimeOrigin)))
}

func (p *presentSlotPool) acquireDrawable(windowToken, frameID uint64, drawable uintptr) *presentSlot {
	return p.acquireDrawableAt(windowToken, frameID, drawable, int64(time.Since(slotTimeOrigin)))
}

func bindSlot(s *presentSlot, curBusy uint64, windowToken, frameID uint64, drawable uintptr, nowNano int64) *presentSlot {
	s.windowToken.Store(windowToken)
	s.frameID.Store(frameID)
	s.drawable.Store(drawable)
	s.acquiredNano.Store(nowNano)
	s.stateGen.Store(slotWithState(curBusy, slotBound))
	return s
}

func (p *presentSlotPool) acquireDrawableAt(windowToken, frameID uint64, drawable uintptr, nowNano int64) *presentSlot {
	if p == nil || windowToken == 0 || frameID == 0 {
		return nil
	}
	n := len(p.staticSlots)
	if n > 0 {
		start := int(p.cursor.Add(1)-1) % n
		for i := 0; i < n; i++ {
			s := &p.staticSlots[(start+i)%n]
			cur := s.stateGen.Load()
			if slotState(cur) != slotFree {
				continue
			}
			busy := slotNextGen(cur, slotBusy)
			if s.stateGen.CompareAndSwap(cur, busy) {
				return bindSlot(s, busy, windowToken, frameID, drawable, nowNano)
			}
		}
	}
	return p.acquireSlowAt(windowToken, frameID, drawable, nowNano)
}

func (p *presentSlotPool) acquireSlowAt(windowToken, frameID uint64, drawable uintptr, nowNano int64) *presentSlot {
	if p.slowCap <= 0 {
		if s, busy, ok := p.reclaimStaleStatic(nowNano); ok {
			return bindSlot(s, busy, windowToken, frameID, drawable, nowNano)
		}
		p.overflowDrops.Add(1)
		return nil
	}
	p.slowMu.Lock()
	defer p.slowMu.Unlock()
	for _, s := range p.slowSlots {
		cur := s.stateGen.Load()
		if slotState(cur) != slotFree {
			continue
		}
		busy := slotNextGen(cur, slotBusy)
		if s.stateGen.CompareAndSwap(cur, busy) {
			p.slowAllocHits.Add(1)
			return bindSlot(s, busy, windowToken, frameID, drawable, nowNano)
		}
	}
	if len(p.slowSlots) < p.slowCap {
		s := &presentSlot{slow: true, pool: p}
		busy := slotGenStep | slotBusy
		s.stateGen.Store(busy)
		bindSlot(s, busy, windowToken, frameID, drawable, nowNano)
		if p.initHandler != nil {
			s.handler = p.initHandler(s)
		}
		p.slowSlots = append(p.slowSlots, s)
		p.slowAllocHits.Add(1)
		return s
	}
	if s, busy, ok := p.reclaimStaleLocked(nowNano); ok {
		return bindSlot(s, busy, windowToken, frameID, drawable, nowNano)
	}
	p.overflowDrops.Add(1)
	return nil
}

func (p *presentSlotPool) tryReclaimSlot(s *presentSlot, nowNano int64) (uint64, bool) {
	cur := s.stateGen.Load()
	if slotState(cur) != slotBound {
		return 0, false
	}
	acquired := s.acquiredNano.Load()
	if nowNano-acquired <= int64(staleSlotTimeout) {
		return 0, false
	}
	consuming := slotWithState(cur, slotConsuming)
	if !s.stateGen.CompareAndSwap(cur, consuming) {
		return 0, false
	}
	// Re-verify timestamp after claiming exclusive consuming ownership so a
	// newly rebound slot reused concurrently is never reclaimed early.
	if nowNano-s.acquiredNano.Load() <= int64(staleSlotTimeout) {
		s.stateGen.Store(cur)
		return 0, false
	}
	s.windowToken.Store(0)
	s.frameID.Store(0)
	s.drawable.Store(0)
	s.acquiredNano.Store(0)
	busy := slotNextGen(consuming, slotBusy)
	s.stateGen.Store(busy)
	p.staleReclaims.Add(1)
	return busy, true
}

func (p *presentSlotPool) reclaimStaleStatic(nowNano int64) (*presentSlot, uint64, bool) {
	for i := range p.staticSlots {
		s := &p.staticSlots[i]
		if busy, ok := p.tryReclaimSlot(s, nowNano); ok {
			return s, busy, true
		}
	}
	return nil, 0, false
}

func (p *presentSlotPool) reclaimStaleLocked(nowNano int64) (*presentSlot, uint64, bool) {
	if s, busy, ok := p.reclaimStaleStatic(nowNano); ok {
		return s, busy, true
	}
	for _, s := range p.slowSlots {
		if busy, ok := p.tryReclaimSlot(s, nowNano); ok {
			return s, busy, true
		}
	}
	return nil, 0, false
}

func clearAndFreeSlot(s *presentSlot) {
	cur := s.stateGen.Load()
	s.windowToken.Store(0)
	s.frameID.Store(0)
	s.drawable.Store(0)
	s.acquiredNano.Store(0)
	s.stateGen.Store(slotNextGen(cur, slotFree))
}

// cancel releases any still-bound slot belonging to (windowToken, frameID).
func (p *presentSlotPool) cancel(windowToken, frameID uint64) {
	if p == nil || windowToken == 0 || frameID == 0 {
		return
	}
	tryCancel := func(s *presentSlot) {
		cur := s.stateGen.Load()
		if slotState(cur) != slotBound || s.windowToken.Load() != windowToken || s.frameID.Load() != frameID {
			return
		}
		if !s.stateGen.CompareAndSwap(cur, slotWithState(cur, slotConsuming)) {
			return
		}
		if s.windowToken.Load() == windowToken && s.frameID.Load() == frameID {
			clearAndFreeSlot(s)
			p.cancels.Add(1)
		} else {
			s.stateGen.Store(cur)
		}
	}
	for i := range p.staticSlots {
		tryCancel(&p.staticSlots[i])
	}
	p.slowMu.Lock()
	slow := p.slowSlots
	p.slowMu.Unlock()
	for _, s := range slow {
		tryCancel(s)
	}
}

// cancelWindow releases all still-bound slots owned by windowToken on close/teardown.
func (p *presentSlotPool) cancelWindow(windowToken uint64) {
	if p == nil || windowToken == 0 {
		return
	}
	tryCancel := func(s *presentSlot) {
		cur := s.stateGen.Load()
		if slotState(cur) != slotBound || s.windowToken.Load() != windowToken {
			return
		}
		if !s.stateGen.CompareAndSwap(cur, slotWithState(cur, slotConsuming)) {
			return
		}
		if s.windowToken.Load() == windowToken {
			clearAndFreeSlot(s)
			p.cancels.Add(1)
		} else {
			s.stateGen.Store(cur)
		}
	}
	for i := range p.staticSlots {
		tryCancel(&p.staticSlots[i])
	}
	p.slowMu.Lock()
	slow := p.slowSlots
	p.slowMu.Unlock()
	for _, s := range slow {
		tryCancel(s)
	}
}

// consume reads the bound window and frame IDs, clears the payload fields,
// and releases the slot back to the pool.
func (s *presentSlot) consume() (windowToken, frameID uint64) {
	return s.consumeIfDrawable(0)
}

func (s *presentSlot) consumeIfDrawable(drawable uintptr) (windowToken, frameID uint64) {
	if s == nil {
		return 0, 0
	}
	cur := s.stateGen.Load()
	if slotState(cur) != slotBound {
		return 0, 0
	}
	if drawable != 0 && s.drawable.Load() != drawable {
		return 0, 0
	}
	if !s.stateGen.CompareAndSwap(cur, slotWithState(cur, slotConsuming)) {
		return 0, 0
	}
	if drawable != 0 && s.drawable.Load() != drawable {
		s.stateGen.Store(cur)
		return 0, 0
	}
	windowToken = s.windowToken.Load()
	frameID = s.frameID.Load()
	clearAndFreeSlot(s)
	return windowToken, frameID
}

// layerBinder implements platform.PresentationBinder for one macOS window.
// It is a comparable pointer type stored in platform.SurfaceTarget.Binder.
type layerBinder struct {
	windowToken uint64
	pending     atomic.Uint64
	slots       *presentSlotPool
}

func (b *layerBinder) PrepareAcquire(frameID uint64) {
	if b == nil {
		return
	}
	old := b.pending.Swap(frameID)
	if old == 0 && frameID != 0 {
		metalLayerPendingBindings.Add(1)
	} else if old != 0 && frameID == 0 {
		metalLayerPendingBindings.Add(-1)
	}
}

func (b *layerBinder) CancelAcquire(submitID uint64) {
	if b == nil || submitID == 0 {
		return
	}
	if b.pending.CompareAndSwap(submitID, 0) {
		metalLayerPendingBindings.Add(-1)
	}
	pool := b.slots
	if pool == nil {
		pool = metalLayerSlots
	}
	if pool != nil && b.windowToken != 0 {
		pool.cancel(b.windowToken, submitID)
	}
}

func (b *layerBinder) takePending() uint64 {
	if b == nil {
		return 0
	}
	fid := b.pending.Swap(0)
	if fid != 0 {
		metalLayerPendingBindings.Add(-1)
	}
	return fid
}

// layerBinderRegistry maps CAMetalLayer pointers to active layerBinders
// without boxing pointers as any interfaces on lookup.
type layerBinderRegistry struct {
	mu      sync.RWMutex
	binders map[uintptr]*layerBinder
}

func (r *layerBinderRegistry) register(layerPtr uintptr, b *layerBinder) {
	if layerPtr == 0 || b == nil {
		return
	}
	r.mu.Lock()
	if r.binders == nil {
		r.binders = make(map[uintptr]*layerBinder)
	}
	r.binders[layerPtr] = b
	r.mu.Unlock()
}

func (r *layerBinderRegistry) unregister(layerPtr uintptr) {
	if layerPtr == 0 {
		return
	}
	r.mu.Lock()
	delete(r.binders, layerPtr)
	r.mu.Unlock()
}

func (r *layerBinderRegistry) lookup(layerPtr uintptr) *layerBinder {
	if layerPtr == 0 {
		return nil
	}
	r.mu.RLock()
	b := r.binders[layerPtr]
	r.mu.RUnlock()
	return b
}

type queuedPresentationFeedback struct {
	windowToken uint64
	fb          platform.PresentationFeedback
}

// presentationFeedbackQueue batches background presentation callbacks onto
// the UI main thread with a fixed pre-allocated ring and bounded overflow.
type presentationFeedbackQueue struct {
	mu        sync.Mutex
	ring      [feedbackRingCap]queuedPresentationFeedback
	head      int
	count     int
	overflow  []queuedPresentationFeedback
	scheduled atomic.Bool
	dropped   atomic.Uint64
}

func (q *presentationFeedbackQueue) push(windowToken uint64, fb platform.PresentationFeedback, wakeMain func()) {
	item := queuedPresentationFeedback{windowToken: windowToken, fb: fb}
	q.mu.Lock()
	if q.count < len(q.ring) {
		idx := (q.head + q.count) % len(q.ring)
		q.ring[idx] = item
		q.count++
	} else if len(q.overflow) < feedbackOverflowCap {
		q.overflow = append(q.overflow, item)
	} else {
		q.dropped.Add(1)
	}
	needWake := !q.scheduled.Swap(true)
	q.mu.Unlock()
	if needWake && wakeMain != nil {
		wakeMain()
	}
}

func (q *presentationFeedbackQueue) drain(buf []queuedPresentationFeedback, handle func(uint64, platform.PresentationFeedback)) []queuedPresentationFeedback {
	q.mu.Lock()
	for q.count > 0 || len(q.overflow) > 0 {
		buf = buf[:0]
		for q.count > 0 {
			buf = append(buf, q.ring[q.head])
			q.ring[q.head] = queuedPresentationFeedback{}
			q.head = (q.head + 1) % len(q.ring)
			q.count--
		}
		if len(q.overflow) > 0 {
			buf = append(buf, q.overflow...)
			clear(q.overflow)
			q.overflow = q.overflow[:0]
		}
		q.mu.Unlock()
		for _, item := range buf {
			if handle != nil {
				handle(item.windowToken, item.fb)
			}
		}
		q.mu.Lock()
	}
	q.scheduled.Store(false)
	q.mu.Unlock()
	return buf
}

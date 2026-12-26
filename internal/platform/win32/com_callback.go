package win32

import (
	"math"
	"sync"
	"sync/atomic"
)

// comRefCount manages a COM callback object's thread-safe reference count
// without holding Go pointers so it can be embedded directly in off-heap
// CoTaskMemAlloc structs.
type comRefCount struct {
	refs atomic.Int32
}

func (r *comRefCount) init() {
	r.refs.Store(1)
}

func (r *comRefCount) load() int32 {
	return r.refs.Load()
}

// addRef increments a positive reference count and returns the updated count.
// Once the count reaches zero or math.MaxInt32 (cannot be incremented without
// overflow), addRef leaves the count unchanged and returns 0 so callers such as
// QueryInterface fail instead of returning S_OK without adding a reference.
func (r *comRefCount) addRef() uint32 {
	for {
		cur := r.refs.Load()
		if cur <= 0 || cur == math.MaxInt32 {
			return 0
		}
		if r.refs.CompareAndSwap(cur, cur+1) {
			return uint32(cur + 1)
		}
	}
}

// release decrements a positive reference count and returns (remaining, freed).
// freed is true only on the single 1 -> 0 transition; repeated releases at zero
// are no-ops returning (0, false) so the counter never underflows and teardown
// executes at most once.
func (r *comRefCount) release() (remaining uint32, freed bool) {
	for {
		cur := r.refs.Load()
		if cur <= 0 {
			return 0, false
		}
		next := cur - 1
		if r.refs.CompareAndSwap(cur, next) {
			return uint32(next), next == 0
		}
	}
}

// comSlotPool maps integer slot indices stored in off-heap COM callback structs
// back to Go values without storing Go pointers in native memory. All methods
// are safe for concurrent calls across COM apartments and goroutines.
type comSlotPool[T any] struct {
	mu    sync.Mutex
	slots []T
	used  []bool
	gens  []uint32
	free  []int
}

func nextCOMSlotGen(gen uint32) uint32 {
	gen++
	if gen == 0 {
		return 1
	}
	return gen
}

func (p *comSlotPool[T]) allocLocked(v T) (int, uint32) {
	if n := len(p.free); n > 0 {
		slot := p.free[n-1]
		p.free = p.free[:n-1]
		p.slots[slot] = v
		p.used[slot] = true
		if p.gens[slot] == 0 {
			p.gens[slot] = 1
		}
		return slot, p.gens[slot]
	}
	slot := len(p.slots)
	p.slots = append(p.slots, v)
	p.used = append(p.used, true)
	p.gens = append(p.gens, 1)
	return slot, 1
}

func (p *comSlotPool[T]) alloc(v T) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	slot, _ := p.allocLocked(v)
	return slot
}

func (p *comSlotPool[T]) allocWithGen(v T) (int, uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.allocLocked(v)
}

func (p *comSlotPool[T]) validLocked(slot int) bool {
	return slot >= 0 && slot < len(p.slots) && p.used[slot]
}

func (p *comSlotPool[T]) validGenLocked(slot int, gen uint32) bool {
	return gen != 0 && p.validLocked(slot) && p.gens[slot] == gen
}

func (p *comSlotPool[T]) get(slot int) T {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.validLocked(slot) {
		var zero T
		return zero
	}
	return p.slots[slot]
}

func (p *comSlotPool[T]) getWithGen(slot int, gen uint32) (T, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.validGenLocked(slot, gen) {
		var zero T
		return zero, false
	}
	return p.slots[slot], true
}

func (p *comSlotPool[T]) clear(slot int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.validLocked(slot) {
		return
	}
	var zero T
	p.slots[slot] = zero
}

// clearWithGen drops the stored Go reference only when gen matches the slot's
// current generation, keeping used[slot] true and gens[slot] intact so
// activeCount remains accurate until the final 1 -> 0 Release recycles it.
func (p *comSlotPool[T]) clearWithGen(slot int, gen uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.validGenLocked(slot, gen) {
		return
	}
	var zero T
	p.slots[slot] = zero
}

// replaceWithGen swaps the stored Go value only when gen matches the slot's
// current generation, keeping used[slot] true, gens[slot] intact, and
// activeCount unchanged until the final 1 -> 0 Release recycles the slot.
func (p *comSlotPool[T]) replaceWithGen(slot int, gen uint32, v T) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.validGenLocked(slot, gen) {
		return false
	}
	p.slots[slot] = v
	return true
}

func (p *comSlotPool[T]) takeAndFreeLocked(slot int) T {
	v := p.slots[slot]
	var zero T
	p.slots[slot] = zero
	p.used[slot] = false
	p.gens[slot] = nextCOMSlotGen(p.gens[slot])
	p.free = append(p.free, slot)
	return v
}

// takeAndFree removes and returns the stored value and recycles slot.
// Repeated calls for an already freed or out-of-range slot return (zero, false).
func (p *comSlotPool[T]) takeAndFree(slot int) (T, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.validLocked(slot) {
		var zero T
		return zero, false
	}
	return p.takeAndFreeLocked(slot), true
}

// takeAndFreeWithGen removes and returns the stored value only when gen matches
// the slot's current generation, then bumps the generation and recycles slot.
func (p *comSlotPool[T]) takeAndFreeWithGen(slot int, gen uint32) (T, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.validGenLocked(slot, gen) {
		var zero T
		return zero, false
	}
	return p.takeAndFreeLocked(slot), true
}

func (p *comSlotPool[T]) activeCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.slots) - len(p.free)
}

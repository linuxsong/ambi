package ui

import (
	"iter"
	"slices"
)

type noCopy struct{}

func (*noCopy) Lock()   {}
func (*noCopy) Unlock() {}

type navTransitionDir uint8

const (
	navDirNone navTransitionDir = iota
	navDirPush
	navDirPop
	navDirReplace
)

// zeroNavEntryID is the stable entry ID of the implicit initial entry in a
// zero-value NavigationHistory before it is materialized into h.entries.
const zeroNavEntryID uint64 = 1

type navEntry[T any] struct {
	value T
	id    uint64
}

// NavigationHistory tracks linear back/forward and drill-down stack navigation
// state for an application view.
//
// Its zero value is ready to use with the current item set to the zero value
// of T, Len() == 1, Index() == 0, CurrentID() == 1, CanGoBack() == false, and
// CanGoForward() == false. When the initial page is not the zero value of T,
// construct it with NewNavigationHistory or call Replace on a zero-value
// history before pushing new entries; calling Push directly on a zero-value
// history keeps the zero value at the bottom of the back stack.
//
// Push discards any forward entries (matching browser history), does not
// deduplicate values equal to Current(), and imposes no capacity limit by
// default. Call SetMaxEntries to cap the number of retained entries and
// MaxEntries to query the current limit. Replace swaps only the current entry
// while preserving the back and forward stacks. Reset clears both stacks and
// sets the current entry to initial while preserving any configured entry limit.
// Pop, PopTo, and PopToRoot return to a preceding entry while discarding the
// popped top and any forward entries. Back, Forward, Go, GoTo, Pop, PopTo, and
// PopToRoot return false without modifying state when out of bounds or when
// the active entry does not change. Len, Index, At, All, CurrentID, and
// EntryID inspect the non-empty history sequence from oldest (0) to newest
// (Len()-1), while RemoveAt and RemoveFunc delete entries while maintaining
// Len() >= 1. CurrentSource exposes a read-only observable source for reactive
// views, derived computations, and NavigationStack.
//
// NavigationHistory is not safe for concurrent use; use it on the UI thread
// like other view state. It holds slices and an optional observable source, so
// keep it by pointer or as a field on a pointer-held View and do not copy it
// by value (guarded by go vet).
//
// Example:
//
//	var h ui.NavigationHistory[string]
//	h.Replace("/home")
//	h.Push("/settings")
//	h.Back() // true, Current() == "/home"
type NavigationHistory[T any] struct {
	_          noCopy // first field so the zero-size guard adds no trailing padding
	entries    []navEntry[T]
	removals   []bool // scratch reserved by Push for allocation-free RemoveFunc
	revSource  *Value[uint64]
	index      int
	maxEntries int // <= 0 means unlimited; > 0 caps len(entries)
	nextID     uint64
	rev        uint64
	lastDir    navTransitionDir
}

// NewNavigationHistory returns a NavigationHistory whose single initial entry
// is initial, with CanGoBack() == false and CanGoForward() == false.
func NewNavigationHistory[T any](initial T) *NavigationHistory[T] {
	return &NavigationHistory[T]{
		entries: []navEntry[T]{{value: initial, id: zeroNavEntryID}},
		nextID:  zeroNavEntryID,
	}
}

func (h *NavigationHistory[T]) allocID() uint64 {
	if h.nextID < zeroNavEntryID {
		h.nextID = zeroNavEntryID
	}
	h.nextID++
	return h.nextID
}

func (h *NavigationHistory[T]) canWrite() bool {
	if h.revSource != nil {
		return h.revSource.source.canWrite()
	}
	if computingDerived(nil) {
		panic("Value write during Derived computation")
	}
	if valueChecks.Load() != 0 && inValueCheck() {
		return false
	}
	return true
}

func (h *NavigationHistory[T]) recordChange(dir navTransitionDir) {
	h.rev++
	h.lastDir = dir
	if h.revSource != nil {
		h.revSource.value = h.rev
		h.revSource.source.changed()
	}
}

func (h *NavigationHistory[T]) revValue() *Value[uint64] {
	if h.revSource == nil {
		h.revSource = &Value[uint64]{value: h.rev}
	}
	return h.revSource
}

type navHistorySource[T any] struct {
	h *NavigationHistory[T]
}

func (s navHistorySource[T]) Get(at ReadContext) T {
	if s.h == nil {
		var zero T
		return zero
	}
	_ = s.h.revValue().Get(at)
	return s.h.Current()
}

func (s navHistorySource[T]) readSource(at FrameClock) T { return s.Get(at) }

// CurrentSource returns a read-only observable source of the current history
// entry. Reading it from a view, component, Derived computation, or text/paint
// binding invalidates that subscriber whenever navigation changes the history,
// including when T is a non-comparable type or equal values are pushed.
// Calling CurrentSource on a nil NavigationHistory returns an inert source
// producing the zero value of T.
func (h *NavigationHistory[T]) CurrentSource() ReadSource[T] {
	return navHistorySource[T]{h: h}
}

// Current returns the active history entry, or the zero value of T on an
// uninitialized zero-value history.
func (h *NavigationHistory[T]) Current() T {
	if len(h.entries) == 0 {
		var zero T
		return zero
	}
	return h.entries[h.index].value
}

// CurrentID returns the monotonic unique identifier of the active history
// entry. An uninitialized zero-value history reports 1 for its implicit root
// entry and preserves that ID if materialized by Push.
func (h *NavigationHistory[T]) CurrentID() uint64 {
	if len(h.entries) == 0 {
		return zeroNavEntryID
	}
	return h.entries[h.index].id
}

// EntryID returns the stable monotonic identifier of the entry at index within
// [0, Len()). When index is out of range, EntryID returns (0, false).
func (h *NavigationHistory[T]) EntryID(index int) (uint64, bool) {
	if len(h.entries) == 0 {
		if index == 0 {
			return zeroNavEntryID, true
		}
		return 0, false
	}
	if index < 0 || index >= len(h.entries) {
		return 0, false
	}
	return h.entries[index].id, true
}

// Push appends v after the current entry, discarding any forward entries, and
// makes v current. On a zero-value history, Push preserves T's zero value as
// the back entry so Back returns to it unless SetMaxEntries(1) is active. Equal
// consecutive values are pushed without deduplication. When SetMaxEntries has
// capped the history length, the oldest entry is dropped once full.
func (h *NavigationHistory[T]) Push(v T) {
	if !h.canWrite() {
		return
	}
	id := h.allocID()
	if len(h.entries) == 0 {
		if h.maxEntries == 1 {
			h.entries = []navEntry[T]{{value: v, id: id}}
			h.index = 0
			h.recordChange(navDirPush)
			return
		}
		var zero T
		h.entries = []navEntry[T]{{value: zero, id: zeroNavEntryID}, {value: v, id: id}}
		h.removals = make([]bool, 0, 2)
		h.index = 1
		h.recordChange(navDirPush)
		return
	}
	if next := h.index + 1; next < len(h.entries) {
		clear(h.entries[next:])
		h.entries = h.entries[:next]
	}
	if h.maxEntries > 0 && len(h.entries) >= h.maxEntries {
		if h.maxEntries == 1 {
			h.entries[0] = navEntry[T]{value: v, id: id}
			h.index = 0
			h.recordChange(navDirPush)
			return
		}
		copy(h.entries, h.entries[1:])
		h.entries[len(h.entries)-1] = navEntry[T]{value: v, id: id}
		h.index = len(h.entries) - 1
		h.recordChange(navDirPush)
		return
	}
	h.entries = append(h.entries, navEntry[T]{value: v, id: id})
	h.removals = slices.Grow(h.removals, len(h.entries))
	h.index++
	h.recordChange(navDirPush)
}

// Pop moves back one entry and truncates the popped entry together with any
// forward entries, clearing vacated slots so discarded values can be garbage
// collected. It returns false without modifying h when CanGoBack() is false.
func (h *NavigationHistory[T]) Pop() bool {
	if !h.canWrite() || h.index == 0 {
		return false
	}
	keep := h.index
	clear(h.entries[keep:])
	h.entries = h.entries[:keep]
	h.index--
	h.recordChange(navDirPop)
	return true
}

// PopTo moves back to the ancestor entry at index (0 <= index < Index()) and
// discards every entry after it, clearing vacated slots. It returns false
// without modifying h when index is out of range or not before Index().
func (h *NavigationHistory[T]) PopTo(index int) bool {
	if !h.canWrite() || index < 0 || index >= h.index {
		return false
	}
	keep := index + 1
	clear(h.entries[keep:])
	h.entries = h.entries[:keep]
	h.index = index
	h.recordChange(navDirPop)
	return true
}

// PopToRoot pops directly to the root entry at index 0, discarding every entry
// after it. It is equivalent to PopTo(0) and returns false when already at 0.
func (h *NavigationHistory[T]) PopToRoot() bool {
	return h.PopTo(0)
}

// Replace replaces the current entry with v while keeping all back and
// forward entries intact. The replacement receives a new entry ID.
func (h *NavigationHistory[T]) Replace(v T) {
	if !h.canWrite() {
		return
	}
	id := h.allocID()
	if len(h.entries) == 0 {
		h.entries = []navEntry[T]{{value: v, id: id}}
		h.index = 0
		h.recordChange(navDirReplace)
		return
	}
	h.entries[h.index] = navEntry[T]{value: v, id: id}
	h.recordChange(navDirReplace)
}

// Reset clears the back and forward stacks and sets the current entry to
// initial with a fresh entry ID. Any limit set by SetMaxEntries is preserved.
func (h *NavigationHistory[T]) Reset(initial T) {
	if !h.canWrite() {
		return
	}
	id := h.allocID()
	clear(h.entries)
	h.entries = []navEntry[T]{{value: initial, id: id}}
	h.removals = nil
	h.index = 0
	h.recordChange(navDirReplace)
}

// SetMaxEntries caps the total number of retained entries (including Current())
// to n. Passing n <= 0 removes the limit without dropping existing entries.
// When the history currently holds more than n entries, the oldest back
// entries are dropped first, followed by the farthest forward entries if
// needed, always keeping Current().
func (h *NavigationHistory[T]) SetMaxEntries(n int) {
	if !h.canWrite() {
		return
	}
	if n <= 0 {
		h.maxEntries = 0
		return
	}
	h.maxEntries = n
	if len(h.entries) <= n {
		return
	}
	dropBack := min(len(h.entries)-n, h.index)
	keep := make([]navEntry[T], n)
	copy(keep, h.entries[dropBack:dropBack+n])
	clear(h.entries)
	h.entries = keep
	h.removals = make([]bool, 0, n)
	h.index -= dropBack
	h.recordChange(navDirNone)
}

// Back moves to the previous entry and reports whether the current entry
// changed. When CanGoBack() is false, Back returns false without modifying h.
func (h *NavigationHistory[T]) Back() bool {
	if !h.canWrite() || h.index == 0 {
		return false
	}
	h.index--
	h.recordChange(navDirPop)
	return true
}

// Forward moves to the next entry and reports whether the current entry
// changed. When CanGoForward() is false, Forward returns false without
// modifying h.
func (h *NavigationHistory[T]) Forward() bool {
	if !h.canWrite() || h.index+1 >= len(h.entries) {
		return false
	}
	h.index++
	h.recordChange(navDirPush)
	return true
}

// CanGoBack reports whether Back can move to a previous entry.
func (h *NavigationHistory[T]) CanGoBack() bool {
	return h.index > 0
}

// CanGoForward reports whether Forward can move to a following entry.
func (h *NavigationHistory[T]) CanGoForward() bool {
	return h.index+1 < len(h.entries)
}

// Len reports the total number of entries in the history from oldest to newest.
// A zero-value NavigationHistory reports 1 for its implicit zero-value entry.
func (h *NavigationHistory[T]) Len() int {
	if len(h.entries) == 0 {
		return 1
	}
	return len(h.entries)
}

// Index reports the zero-based position of Current() within the history
// sequence [0, Len()).
func (h *NavigationHistory[T]) Index() int {
	return h.index
}

// At returns the entry at index within [0, Len()). When index is out of range,
// At returns the zero value of T and false.
func (h *NavigationHistory[T]) At(index int) (T, bool) {
	if len(h.entries) == 0 {
		var zero T
		return zero, index == 0
	}
	if index < 0 || index >= len(h.entries) {
		var zero T
		return zero, false
	}
	return h.entries[index].value, true
}

// All returns a zero-allocation iterator over (index, entry) pairs ordered from
// oldest (0) to newest (Len()-1).
//
// Callers must not mutate h (such as calling Push, Reset, RemoveAt, or
// RemoveFunc) while iterating over the returned sequence.
func (h *NavigationHistory[T]) All() iter.Seq2[int, T] {
	return func(yield func(int, T) bool) {
		if len(h.entries) == 0 {
			var zero T
			yield(0, zero)
			return
		}
		for i, entry := range h.entries {
			if !yield(i, entry.value) {
				return
			}
		}
	}
}

// MaxEntries reports the maximum number of retained entries configured via
// SetMaxEntries, or 0 when unlimited.
func (h *NavigationHistory[T]) MaxEntries() int {
	return h.maxEntries
}

// GoTo moves the current position to index within [0, Len()) without
// discarding any back or forward entries. It returns false without modifying h
// if index is out of range or already equal to Index().
func (h *NavigationHistory[T]) GoTo(index int) bool {
	if !h.canWrite() || index < 0 || index >= h.Len() || index == h.index {
		return false
	}
	dir := navDirPop
	if index > h.index {
		dir = navDirPush
	}
	h.index = index
	h.recordChange(dir)
	return true
}

// Go moves the current position by delta steps relative to Index() without
// discarding any back or forward entries. Negative deltas move backward and
// positive deltas move forward. It returns false without modifying h if
// delta == 0 or Index()+delta would fall outside [0, Len()).
func (h *NavigationHistory[T]) Go(delta int) bool {
	if !h.canWrite() || delta == 0 {
		return false
	}
	if delta < 0 {
		if delta < -h.index {
			return false
		}
		h.index += delta
		h.recordChange(navDirPop)
		return true
	}
	if delta > h.Len()-1-h.index {
		return false
	}
	h.index += delta
	h.recordChange(navDirPush)
	return true
}

// RemoveAt deletes the entry at index from the history and shifts subsequent
// entries left in place without allocation. It returns false without modifying
// h if index is out of range or if h currently holds only one entry (preserving
// the non-empty history invariant; use Reset to change a sole root entry).
//
// Removing a back entry (index < Index()) shifts Index() left by 1 so Current()
// remains unchanged. Removing Current() when Index() > 0 moves to the preceding
// entry (Index()-1); removing Current() at index 0 advances to the following
// entry at index 0. Any vacated trailing slot is cleared to release references.
func (h *NavigationHistory[T]) RemoveAt(index int) bool {
	if !h.canWrite() || len(h.entries) <= 1 || index < 0 || index >= len(h.entries) {
		return false
	}
	oldIndex := h.index
	last := len(h.entries) - 1
	copy(h.entries[index:], h.entries[index+1:])
	clear(h.entries[last:])
	h.entries = h.entries[:last]
	if index < h.index || (index == h.index && h.index > 0) {
		h.index--
	}
	dir := navDirNone
	if index == oldIndex {
		if oldIndex > 0 {
			dir = navDirPop
		} else {
			dir = navDirReplace
		}
	}
	h.recordChange(dir)
	return true
}

// RemoveFunc calls match once per entry from oldest to newest, then deletes
// matches in place and returns the number removed. Reads inside match see the
// original history. If match panics, the history is unchanged. Vacated slots
// are cleared to release references.
//
// If match is nil or h holds only one entry (including an uninitialized
// zero-value history), RemoveFunc returns 0 without calling match. If Current()
// is among the removed entries while other entries survive, Index() moves to the
// nearest surviving back entry, or the nearest surviving forward entry when all
// back entries were also removed. If match returns true for every entry, the
// existing Current() entry is preserved as the sole remaining entry so the
// non-empty history invariant holds, and RemoveFunc returns Len()-1.
//
// Callers must not mutate h inside match.
func (h *NavigationHistory[T]) RemoveFunc(match func(T) bool) int {
	if !h.canWrite() || match == nil || len(h.entries) <= 1 {
		return 0
	}
	oldLen := len(h.entries)
	oldIndex := h.index
	oldCurID := h.entries[oldIndex].id
	remove := h.removals[:oldLen]
	for i, entry := range h.entries {
		remove[i] = match(entry.value)
	}

	// Fall back to the last survivor at or before the cursor, or the first
	// survivor if the entire prefix was removed.
	w, newIndex := 0, 0
	hadBackSurvivor := false
	for i, removed := range remove {
		if removed {
			continue
		}
		if w != i {
			h.entries[w] = h.entries[i]
		}
		if i <= oldIndex {
			newIndex = w
			if i < oldIndex {
				hadBackSurvivor = true
			}
		}
		w++
	}

	if w == 0 {
		h.entries[0] = h.entries[oldIndex]
		w = 1
	}
	if w == oldLen {
		return 0
	}
	clear(h.entries[w:])
	h.entries = h.entries[:w]
	h.index = newIndex
	dir := navDirNone
	if h.entries[newIndex].id != oldCurID {
		if hadBackSurvivor {
			dir = navDirPop
		} else {
			dir = navDirReplace
		}
	}
	h.recordChange(dir)
	return oldLen - w
}

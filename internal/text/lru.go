package text

import "container/list"

// lru is a least-recently-used cache. It is not synchronized;
// FontSystem.mu guards it.
//
// Once frames are signaled (advance), entries used within the last keep
// frames are not evicted for capacity: the cache grows to hold the working
// set of the frames being drawn, up to hard entries, so a window with more
// text than cap does not reshape every string on every frame. Entries left
// over the capacity are dropped once they go unused for keep frames. Until
// the first advance it is a plain fixed-capacity LRU.
type lru[K comparable, V any] struct {
	cap, hard     int
	byteCap       int // 0 disables the byte budget
	byteHard      int
	maxEntryBytes int // 0 caches every entry regardless of size
	bytes         int
	keep          uint64
	gen           uint64
	m             map[K]*list.Element
	l             list.List
}

type lruEntry[K comparable, V any] struct {
	k     K
	v     V
	bytes int
	gen   uint64
}

func newLRU[K comparable, V any](capacity, hard int, keep uint64) *lru[K, V] {
	return newByteLRU[K, V](capacity, hard, keep, 0, 0, 0)
}

func newByteLRU[K comparable, V any](capacity, hard int, keep uint64, byteCap, byteHard, maxEntry int) *lru[K, V] {
	if byteCap > 0 && byteHard < byteCap {
		byteHard = byteCap
	}
	return &lru[K, V]{
		cap:           capacity,
		hard:          max(hard, capacity),
		byteCap:       byteCap,
		byteHard:      byteHard,
		maxEntryBytes: maxEntry,
		keep:          keep,
		m:             make(map[K]*list.Element, max(capacity, 0)),
	}
}

func (c *lru[K, V]) get(k K) (V, bool) {
	if e, ok := c.m[k]; ok {
		c.l.MoveToFront(e)
		ent := e.Value.(*lruEntry[K, V])
		ent.gen = c.gen
		return ent.v, true
	}
	var zero V
	return zero, false
}

func (c *lru[K, V]) put(k K, v V) {
	c.putSized(k, v, 0)
}

func (c *lru[K, V]) putSized(k K, v V, size int) {
	if size < 0 {
		size = 0
	}
	if c.maxEntryBytes > 0 && size > c.maxEntryBytes {
		if e, ok := c.m[k]; ok {
			c.remove(e, e.Value.(*lruEntry[K, V]))
		}
		return
	}
	if e, ok := c.m[k]; ok {
		ent := e.Value.(*lruEntry[K, V])
		c.bytes += size - ent.bytes
		ent.v, ent.bytes, ent.gen = v, size, c.gen
		c.l.MoveToFront(e)
		c.trim()
		return
	}
	c.m[k] = c.l.PushFront(&lruEntry[K, V]{k: k, v: v, bytes: size, gen: c.gen})
	c.bytes += size
	c.trim()
}

// advance starts a new frame and drops entries over the capacity or byte
// budget that the last keep frames did not use.
func (c *lru[K, V]) advance() {
	c.gen++
	c.trim()
}

func (c *lru[K, V]) remove(e *list.Element, ent *lruEntry[K, V]) {
	c.l.Remove(e)
	e.Value = nil
	delete(c.m, ent.k)
	c.bytes -= ent.bytes
}

func (c *lru[K, V]) delete(k K) {
	if c == nil {
		return
	}
	if e, ok := c.m[k]; ok {
		if ent, ok := e.Value.(*lruEntry[K, V]); ok {
			c.remove(e, ent)
		}
	}
}

func (c *lru[K, V]) overSoft() bool {
	return c.l.Len() > c.cap || (c.byteCap > 0 && c.bytes > c.byteCap)
}

func (c *lru[K, V]) overHard() bool {
	return c.l.Len() > c.hard || (c.byteCap > 0 && c.bytes > c.byteHard)
}

func (c *lru[K, V]) trim() {
	for c.overSoft() && c.l.Len() > 0 {
		last := c.l.Back()
		ent := last.Value.(*lruEntry[K, V])
		// The list is in recency order: a recent tail means all are recent.
		if c.gen > 0 && c.gen-ent.gen < c.keep && !c.overHard() {
			return
		}
		c.remove(last, ent)
	}
}

func (c *lru[K, V]) clear() {
	if c == nil {
		return
	}
	clear(c.m)
	c.l.Init()
	c.bytes = 0
}

func (c *lru[K, V]) len() int        { return c.l.Len() }
func (c *lru[K, V]) totalBytes() int { return c.bytes }

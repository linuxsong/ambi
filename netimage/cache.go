package netimage

import (
	"container/list"
	"time"

	"github.com/linuxsong/ambi/core"
)

type encodedCacheKey struct {
	canonicalURL string
	version      string
}

type decodedCacheKey struct {
	encoded           encodedCacheKey
	ignoreOrientation bool
}

type repEpochState struct {
	epoch       uint64
	activeCount int
}

// compactBytes returns an independent exact-capacity copy of src (len == cap).
func compactBytes(src []byte) []byte {
	if len(src) == 0 {
		return nil
	}
	dst := make([]byte, len(src))
	copy(dst, src)
	return dst
}

type decodedEntry struct {
	key       decodedCacheKey
	canonical *core.ImageData
	expiresAt time.Time
	bytes     int64
}

type decodedCache struct {
	budget     int64
	totalBytes int64
	ll         *list.List
	entries    map[decodedCacheKey]*list.Element
}

func newDecodedCache(budget int) decodedCache {
	return decodedCache{
		budget:  max(0, int64(budget)),
		ll:      list.New(),
		entries: make(map[decodedCacheKey]*list.Element),
	}
}

func (c *decodedCache) get(key decodedCacheKey, now time.Time) (canonical *core.ImageData, hit, expired bool) {
	elem, ok := c.entries[key]
	if !ok {
		return nil, false, false
	}
	entry, _ := elem.Value.(*decodedEntry)
	if !now.Before(entry.expiresAt) {
		c.removeElement(elem)
		return nil, false, true
	}
	c.ll.MoveToFront(elem)
	return entry.canonical, true, false
}

func (c *decodedCache) put(key decodedCacheKey, canonical *core.ImageData, expiresAt, now time.Time, onEvict func(encodedCacheKey)) {
	if c.budget <= 0 || canonical == nil || !now.Before(expiresAt) {
		return
	}
	w, h := canonical.Size()
	size := int64(w) * int64(h) * 4
	if size <= 0 || size > c.budget {
		return
	}
	if elem, ok := c.entries[key]; ok {
		entry, _ := elem.Value.(*decodedEntry)
		c.totalBytes += size - entry.bytes
		entry.canonical = canonical
		entry.expiresAt = expiresAt
		entry.bytes = size
		c.ll.MoveToFront(elem)
	} else {
		entry := &decodedEntry{
			key:       key,
			canonical: canonical,
			expiresAt: expiresAt,
			bytes:     size,
		}
		c.entries[key] = c.ll.PushFront(entry)
		c.totalBytes += size
	}
	c.evictOverflow(onEvict)
}

func (c *decodedCache) evictOverflow(onEvict func(encodedCacheKey)) {
	for c.totalBytes > c.budget && c.ll.Len() > 0 {
		back := c.ll.Back()
		entry, _ := back.Value.(*decodedEntry)
		c.removeElement(back)
		if onEvict != nil {
			onEvict(entry.key.encoded)
		}
	}
}

func (c *decodedCache) removeElement(elem *list.Element) {
	entry, _ := elem.Value.(*decodedEntry)
	c.ll.Remove(elem)
	delete(c.entries, entry.key)
	c.totalBytes -= entry.bytes
}

func (c *decodedCache) deleteByEncodedKey(eKey encodedCacheKey) {
	for _, ignore := range [2]bool{false, true} {
		if elem, ok := c.entries[decodedCacheKey{encoded: eKey, ignoreOrientation: ignore}]; ok {
			c.removeElement(elem)
		}
	}
}

func (c *decodedCache) hasEncodedKey(eKey encodedCacheKey) bool {
	_, okFalse := c.entries[decodedCacheKey{encoded: eKey, ignoreOrientation: false}]
	_, okTrue := c.entries[decodedCacheKey{encoded: eKey, ignoreOrientation: true}]
	return okFalse || okTrue
}

func (c *decodedCache) clear() {
	c.ll.Init()
	clear(c.entries)
	c.totalBytes = 0
}

type encodedEntry struct {
	key       encodedCacheKey
	data      []byte
	expiresAt time.Time
	repEpoch  uint64
}

type encodedCache struct {
	budget     int64
	totalBytes int64
	ll         *list.List
	entries    map[encodedCacheKey]*list.Element
}

func newEncodedCache(budget int) encodedCache {
	return encodedCache{
		budget:  max(0, int64(budget)),
		ll:      list.New(),
		entries: make(map[encodedCacheKey]*list.Element),
	}
}

func (c *encodedCache) get(key encodedCacheKey, expectedEpoch uint64, now time.Time) (data []byte, expiresAt time.Time, hit, removed bool) {
	elem, ok := c.entries[key]
	if !ok {
		return nil, time.Time{}, false, false
	}
	entry, _ := elem.Value.(*encodedEntry)
	if !now.Before(entry.expiresAt) || entry.repEpoch != expectedEpoch {
		c.removeElement(elem)
		return nil, time.Time{}, false, true
	}
	c.ll.MoveToFront(elem)
	return entry.data, entry.expiresAt, true, false
}

func (c *encodedCache) put(key encodedCacheKey, data []byte, expiresAt, now time.Time, repEpoch uint64, onEvict func(encodedCacheKey)) {
	if c.budget <= 0 || len(data) == 0 || !now.Before(expiresAt) {
		return
	}
	if len(data) != cap(data) {
		panic("netimage: encodedCache.put requires exact-capacity slice (len == cap)")
	}
	size := int64(len(data))
	if size > c.budget {
		return
	}
	if elem, ok := c.entries[key]; ok {
		entry, _ := elem.Value.(*encodedEntry)
		c.totalBytes += size - int64(len(entry.data))
		entry.data = data
		entry.expiresAt = expiresAt
		entry.repEpoch = repEpoch
		c.ll.MoveToFront(elem)
	} else {
		entry := &encodedEntry{
			key:       key,
			data:      data,
			expiresAt: expiresAt,
			repEpoch:  repEpoch,
		}
		c.entries[key] = c.ll.PushFront(entry)
		c.totalBytes += size
	}
	c.evictOverflow(onEvict)
}

func (c *encodedCache) evictOverflow(onEvict func(encodedCacheKey)) {
	for c.totalBytes > c.budget && c.ll.Len() > 0 {
		back := c.ll.Back()
		entry, _ := back.Value.(*encodedEntry)
		c.removeElement(back)
		if onEvict != nil {
			onEvict(entry.key)
		}
	}
}

func (c *encodedCache) removeElement(elem *list.Element) {
	entry, _ := elem.Value.(*encodedEntry)
	c.ll.Remove(elem)
	delete(c.entries, entry.key)
	c.totalBytes -= int64(len(entry.data))
}

func (c *encodedCache) delete(key encodedCacheKey) {
	if elem, ok := c.entries[key]; ok {
		c.removeElement(elem)
	}
}

func (c *encodedCache) hasKey(key encodedCacheKey) bool {
	_, ok := c.entries[key]
	return ok
}

func (c *encodedCache) clear() {
	c.ll.Init()
	clear(c.entries)
	c.totalBytes = 0
}

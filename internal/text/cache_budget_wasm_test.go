//go:build js

package text

import "testing"

func TestWasmCacheBudgetsAndLRUEviction(t *testing.T) {
	const (
		wantSoft     = 8 << 20
		wantHard     = 16 << 20
		wantMaxEntry = 8 << 20
	)
	if layoutCacheBytes != wantSoft || layoutCacheBytesHard != wantHard || layoutCacheMaxEntry != wantMaxEntry {
		t.Fatalf("layout cache budgets = (%d, %d, %d), want (%d, %d, %d)",
			layoutCacheBytes, layoutCacheBytesHard, layoutCacheMaxEntry, wantSoft, wantHard, wantMaxEntry)
	}
	if shapeCacheBytes != wantSoft || shapeCacheBytesHard != wantHard || shapeCacheMaxEntry != wantMaxEntry {
		t.Fatalf("shape cache budgets = (%d, %d, %d), want (%d, %d, %d)",
			shapeCacheBytes, shapeCacheBytesHard, shapeCacheMaxEntry, wantSoft, wantHard, wantMaxEntry)
	}

	// Exercise overSoft, overHard, frame retention/eviction, and putSized max-entry skip.
	c := newByteLRU[string, int](16, 32, 2, shapeCacheBytes, shapeCacheBytesHard, shapeCacheMaxEntry)

	// Entry exceeding maxEntryBytes is skipped and removes any existing entry for that key.
	c.putSized("k0", 1, 4<<20)
	if c.len() != 1 || c.totalBytes() != 4<<20 {
		t.Fatalf("after seed: len=%d bytes=%d", c.len(), c.totalBytes())
	}
	c.putSized("k0", 2, shapeCacheMaxEntry+1)
	if c.len() != 0 || c.totalBytes() != 0 {
		t.Fatalf("oversized overwrite must evict existing key: len=%d bytes=%d", c.len(), c.totalBytes())
	}
	c.putSized("giant", 99, shapeCacheMaxEntry+1)
	if c.len() != 0 || c.totalBytes() != 0 {
		t.Fatalf("oversized insert must be skipped: len=%d bytes=%d", c.len(), c.totalBytes())
	}

	// Exact boundary: maxEntryBytes is accepted.
	c.putSized("a", 1, 6<<20)
	c.putSized("b", 2, 6<<20) // 12 MiB > 8 MiB soft, before first advance => plain LRU evicts "a".
	if c.len() != 1 || c.totalBytes() != 6<<20 {
		t.Fatalf("pre-advance soft eviction failed: len=%d bytes=%d", c.len(), c.totalBytes())
	}

	// After advance, recent entries may grow past soft (8 MiB) up to hard (16 MiB).
	c.advance()
	c.putSized("c", 3, 6<<20) // 12 MiB (overSoft=true, overHard=false, recent => kept).
	if c.len() != 2 || c.totalBytes() != 12<<20 {
		t.Fatalf("recent soft overflow should be retained: len=%d bytes=%d", c.len(), c.totalBytes())
	}

	// Adding another 6 MiB hits overHard (18 MiB > 16 MiB), evicting oldest "b".
	c.putSized("d", 4, 6<<20)
	if c.len() != 2 || c.totalBytes() != 12<<20 {
		t.Fatalf("hard ceiling eviction failed: len=%d bytes=%d", c.len(), c.totalBytes())
	}
	if _, ok := c.get("b"); ok {
		t.Fatal("expected oldest entry 'b' to be evicted at hard ceiling")
	}

	// Advancing keep frames trims remaining excess back down to soft (8 MiB).
	for range 2 {
		c.advance()
	}
	if c.totalBytes() > shapeCacheBytes {
		t.Fatalf("post-advance trim failed: bytes=%d > soft=%d", c.totalBytes(), shapeCacheBytes)
	}
}

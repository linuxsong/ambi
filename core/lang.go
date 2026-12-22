package core

import (
	"math"
	"strings"
	"sync"
	"sync/atomic"
)

// langID is an interned BCP 47 tag stored inside resolvedStyle without pointer overhead.
// Zero represents "" (the system's preferred languages).
type langID uint16

type langInterner struct {
	mu    sync.Mutex
	ids   map[string]langID
	tags  atomic.Pointer[[]string]
	limit int
}

var globalLangTags = newLangInterner(math.MaxUint16)

func newLangInterner(limit int) *langInterner {
	return &langInterner{limit: limit}
}

func internLang(tag string) langID {
	return globalLangTags.intern(tag)
}

func (t *langInterner) intern(tag string) langID {
	if tag == "" {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if id, ok := t.ids[tag]; ok {
		return id
	}
	tags := []string{""}
	if p := t.tags.Load(); p != nil {
		tags = *p
	} else {
		t.ids = make(map[string]langID)
	}
	limit := t.limit
	if limit <= 0 || limit > math.MaxUint16 {
		limit = math.MaxUint16
	}
	// Entry 0 is "", so up to limit non-empty tags fit in langID.
	if len(tags) > limit {
		return 0
	}
	id := langID(len(tags))
	tag = strings.Clone(tag)
	tags = append(tags, tag)
	t.ids[tag] = id
	t.tags.Store(&tags)
	return id
}

func (t *langInterner) lookup(id langID) string {
	if id == 0 {
		return ""
	}
	p := t.tags.Load()
	if p == nil || int(id) >= len(*p) {
		return ""
	}
	return (*p)[id]
}

// String returns the interned language tag, or "".
func (id langID) String() string {
	return globalLangTags.lookup(id)
}

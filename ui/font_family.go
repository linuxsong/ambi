package ui

import (
	"math"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/text"
)

// Generic font family names recognized by FontFamilies.
const (
	FontSansSerif = text.FontSansSerif
	FontSerif     = text.FontSerif
	FontMonospace = text.FontMonospace
	FontSystemUI  = text.FontSystemUI
)

// FontFamily is an ordered list of font family names (registered, installed
// or generic). Comparable; the zero value inherits (Style) or means
// FontSansSerif (Theme).
type FontFamily struct {
	id familyID
}

// FontFamilies constructs a comparable, immutable FontFamily from an ordered
// list of font family names. Each argument is exactly one family name, such as
// a name returned by App.RegisterFont; commas and quotes are part of the name,
// not separators. Names are trimmed and match case-insensitively.
func FontFamilies(names ...string) FontFamily {
	canon := text.FormatFamilies(names...)
	if canon == "" {
		return FontFamily{}
	}
	return FontFamily{id: internFamily(canon)}
}

// familyID is an interned canonical font family list (newline-separated
// lowercased names). Style, textStyle and TextSpan store it instead of a string
// to stay small and comparable; 0 means unset / default.
type familyID uint16

type familyInterner struct {
	mu    sync.Mutex
	ids   map[string]familyID
	list  atomic.Pointer[[]string]
	limit int
}

var globalFamilies = newFamilyInterner(math.MaxUint16)

var monoGenericID = globalFamilies.intern(FontMonospace)

func newFamilyInterner(limit int) *familyInterner {
	t := &familyInterner{limit: limit}
	for _, g := range [4]string{FontSansSerif, FontSerif, FontMonospace, FontSystemUI} {
		t.intern(g)
	}
	return t
}

func internFamily(canon string) familyID {
	return globalFamilies.intern(canon)
}

func monoFamilyID() familyID {
	return monoGenericID
}

func (t *familyInterner) intern(canon string) familyID {
	if canon == "" {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if id, ok := t.ids[canon]; ok {
		return id
	}
	list := []string{""}
	if p := t.list.Load(); p != nil {
		list = *p
	} else {
		t.ids = make(map[string]familyID)
	}
	limit := t.limit
	if limit <= 0 || limit > math.MaxUint16 {
		limit = math.MaxUint16
	}
	// Entry 0 is "", so up to limit non-empty lists fit in familyID.
	if len(list) > limit {
		return 0
	}
	id := familyID(len(list))
	canon = strings.Clone(canon)
	list = append(list, canon)
	t.ids[canon] = id
	t.list.Store(&list)
	return id
}

func (t *familyInterner) lookup(id familyID) string {
	if id == 0 {
		return ""
	}
	p := t.list.Load()
	if p == nil || int(id) >= len(*p) {
		return ""
	}
	return (*p)[id]
}

// String returns the canonical newline-separated family list, or "".
func (id familyID) String() string {
	return globalFamilies.lookup(id)
}

func resolveTextStyleFamily(st TextStyle, fallback familyID) familyID {
	if st.Family.id != 0 {
		return st.Family.id
	}
	if st.Mono {
		return monoFamilyID()
	}
	return fallback
}

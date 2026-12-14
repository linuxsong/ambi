package ui

import (
	"math"
	"strings"
	"sync"
	"sync/atomic"
)

// langID is an interned BCP 47 tag. Style, textStyle and TextSpan keep it
// instead of a string so a language costs them no space (D408); 0 is ""
// (the preferred languages).
type langID uint16

// langTags interns tags for all apps. It only grows: real apps use a few
// tags, and it holds at most math.MaxUint16 of them.
var langTags struct {
	mu  sync.Mutex
	ids map[string]langID
	// tags[id] is the tag. Additions append under mu and then publish the
	// longer slice, so readers need no lock.
	tags atomic.Pointer[[]string]
}

// internLang returns the ID of tag as given (the text package normalizes
// tags). Once the table is full, new tags get 0.
func internLang(tag string) langID {
	if tag == "" {
		return 0
	}
	langTags.mu.Lock()
	defer langTags.mu.Unlock()
	if id, ok := langTags.ids[tag]; ok {
		return id
	}
	tags := []string{""}
	if p := langTags.tags.Load(); p != nil {
		tags = *p
	} else {
		langTags.ids = make(map[string]langID)
	}
	if len(tags) > math.MaxUint16 {
		return 0
	}
	id := langID(len(tags))
	tag = strings.Clone(tag)
	tags = append(tags, tag)
	langTags.ids[tag] = id
	langTags.tags.Store(&tags)
	return id
}

// String returns the tag.
func (id langID) String() string {
	if id == 0 {
		return ""
	}
	return (*langTags.tags.Load())[id]
}

package ui

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// typeaheadDelay is how long after a letter the next one still extends the
// typed prefix, as in native lists and popup buttons.
const typeaheadDelay = time.Second

// typeahead is the prefix typed to jump to an item of the focused element.
// One per window: only the focused element gets letters.
type typeahead struct {
	id     string // element the prefix was typed in
	prefix string // lowercase
	at     time.Time
}

// typeahead handles key e typed to jump to an item of element id with
// count items, cur the current one (-1: none) and label returning item i's
// text. It reports whether e was a letter to jump with and the item to go
// to: the next one starting with the letters typed within typeaheadDelay of
// each other, or with a repeated letter the next one starting with it (-1:
// no match). Space continues a prefix but does not start one.
func (w *windowRuntime) typeahead(id string, e KeyEvent, count, cur int, label func(i int) string) (int, bool) {
	if e.Mods&^ModShift != 0 {
		return -1, false
	}
	r, size := utf8.DecodeRuneInString(e.Text)
	if size == 0 || size != len(e.Text) || !unicode.IsPrint(r) {
		return -1, false
	}
	t := &w.typed
	now := w.app.now()
	if t.id != id || now.Sub(t.at) > typeaheadDelay {
		t.prefix = ""
	}
	if r == ' ' && t.prefix == "" {
		return -1, false
	}
	t.id, t.at = id, now
	t.prefix += string(unicode.ToLower(r))
	search, start := t.prefix, cur
	if first, _ := utf8.DecodeRuneInString(search); strings.Count(search, string(first)) == utf8.RuneCountInString(search) {
		search, start = string(first), cur+1 // the same letter again: the next match
	}
	start = max(start, 0)
	for k := range count {
		i := (start + k) % count
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(label(i))), search) {
			return i, true
		}
	}
	return -1, true
}

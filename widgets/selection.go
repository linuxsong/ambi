package widgets

import (
	"hash/maphash"
	"iter"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/core"
)

// SelectionMode specifies how a collection accepts selection changes.
type SelectionMode uint8

const (
	SelectionModeNone SelectionMode = iota
	SelectionModeSingle
	SelectionModeMultiple
)

// Selection is an immutable set of keys or the complement of such a set.
// Its zero value selects nothing. It is comparable for use with core.NewState.
// Use Equal for set equality across independently constructed selections.
type Selection struct {
	inverted bool
	hasOne   bool
	single   string
	many     *selectionSet
}

type selectionSet struct {
	keys map[string]struct{}
	hash uint64
}

var selectionSeed = maphash.MakeSeed()

// SelectionNone selects nothing.
func SelectionNone() Selection { return Selection{} }

// SelectionOf selects the given keys, including any empty string.
func SelectionOf(keys ...string) Selection { return SelectionNone().With(keys...) }

// SelectionSingle selects key, treating an empty key as no selection.
func SelectionSingle(key string) Selection {
	if key == "" {
		return SelectionNone()
	}
	return SelectionOf(key)
}

// SelectionAll selects every key, including future additions.
func SelectionAll() Selection { return Selection{inverted: true} }

// SelectionAllExcept selects every key except the given keys.
func SelectionAllExcept(keys ...string) Selection { return SelectionAll().Without(keys...) }

// IsEmpty reports whether no keys are selected in include mode.
func (s Selection) IsEmpty() bool { return s == SelectionNone() }

// IsAll reports whether every key is selected without exceptions.
func (s Selection) IsAll() bool { return s == SelectionAll() }

// IsInverted reports whether the stored keys are exclusions.
func (s Selection) IsInverted() bool { return s.inverted }

// Contains reports whether key is selected.
func (s Selection) Contains(key string) bool {
	found := s.hasOne && s.single == key
	if s.many != nil {
		_, found = s.many.keys[key]
	}
	return found != s.inverted
}

// Single returns the sole explicitly included key, if present.
func (s Selection) Single() (string, bool) {
	if s.inverted || !s.hasOne {
		return "", false
	}
	return s.single, true
}

func (s Selection) size() int {
	if s.many != nil {
		return len(s.many.keys)
	}
	if s.hasOne {
		return 1
	}
	return 0
}

// Count returns the selected count assuming all stored keys belong to the
// domain of total keys. A nonpositive total always gives zero.
func (s Selection) Count(total int) int {
	if total <= 0 {
		return 0
	}
	if s.inverted {
		return max(0, total-s.size())
	}
	return s.size()
}

// ExactLen returns the selected count in include mode and (0, false) otherwise.
func (s Selection) ExactLen() (int, bool) {
	if s.inverted {
		return 0, false
	}
	return s.size(), true
}

// ExcludedLen returns the number of explicit exclusions.
func (s Selection) ExcludedLen() int {
	if s.inverted {
		return s.size()
	}
	return 0
}

// Equal reports whether both selections have the same mode and stored keys.
func (s Selection) Equal(other Selection) bool {
	if s.inverted != other.inverted {
		return false
	}
	if s.many == other.many {
		return s == other
	}
	a, b := s.many, other.many
	if a == nil || b == nil {
		return false
	}
	return len(a.keys) == len(b.keys) && a.hash == b.hash && maps.Equal(a.keys, b.keys)
}

// Keys yields explicitly included keys in lexical order.
func (s Selection) Keys() iter.Seq[string] {
	return func(yield func(string) bool) {
		if !s.inverted {
			s.yieldKeys(yield)
		}
	}
}

// ExcludedKeys yields explicitly excluded keys in lexical order.
func (s Selection) ExcludedKeys() iter.Seq[string] {
	return func(yield func(string) bool) {
		if s.inverted {
			s.yieldKeys(yield)
		}
	}
}

func (s Selection) yieldKeys(yield func(string) bool) {
	if s.hasOne {
		yield(s.single)
	}
	if s.many != nil {
		for _, key := range slices.Sorted(maps.Keys(s.many.keys)) {
			if !yield(key) {
				return
			}
		}
	}
}

// With returns a selection including keys.
func (s Selection) With(keys ...string) Selection { return s.change(keys, true) }

// Without returns a selection excluding keys.
func (s Selection) Without(keys ...string) Selection { return s.change(keys, false) }

// Toggle reverses the membership of key.
func (s Selection) Toggle(key string) Selection {
	return s.change([]string{key}, !s.Contains(key))
}

// change stays inline until a second distinct key is needed. Once a map
// exists, copy it only at the first effective edit of the entire batch.
func (s Selection) change(keys []string, want bool) Selection {
	add := want != s.inverted
	for i, key := range keys {
		if s.Contains(key) == want {
			continue
		}
		if s.many != nil || (add && s.hasOne) {
			return s.changeSet(keys[i:], add)
		}
		s.single, s.hasOne = key, add
		if !add {
			s.single = ""
		}
	}
	return s
}

func (s Selection) changeSet(keys []string, add bool) Selection {
	var set map[string]struct{}
	if s.many != nil {
		set = maps.Clone(s.many.keys)
	} else {
		set = make(map[string]struct{}, len(keys)+1)
		set[s.single] = struct{}{}
	}
	for _, key := range keys {
		if add {
			set[key] = struct{}{}
		} else {
			delete(set, key)
		}
	}
	out := Selection{inverted: s.inverted}
	if len(set) < 2 {
		for key := range set {
			out.single, out.hasOne = key, true
		}
		return out
	}
	var hash uint64
	for key := range set {
		hash += maphash.String(selectionSeed, key)
	}
	out.many = &selectionSet{keys: set, hash: hash}
	return out
}

type collectionView struct {
	count           int
	keyAt           func(int) string
	selectable      func(int) bool
	hasUnselectable bool
}

func (v collectionView) nextSelectable(from int) int {
	for i := from + 1; i < v.count; i++ {
		if v.selectable(i) {
			return i
		}
	}
	return -1
}

func (v collectionView) prevSelectable(from int) int {
	for i := from - 1; i >= 0; i-- {
		if v.selectable(i) {
			return i
		}
	}
	return -1
}

func (v collectionView) firstSelectable() int { return v.nextSelectable(-1) }
func (v collectionView) lastSelectable() int  { return v.prevSelectable(v.count) }

func (v collectionView) resolveKeyIndex(key string, hint int) int {
	if hint < 0 {
		return -1
	}
	if hint < v.count && v.selectable(hint) && v.keyAt(hint) == key {
		return hint
	}
	for i := range v.count {
		if v.selectable(i) && v.keyAt(i) == key {
			return i
		}
	}
	return -1
}

// Negative hints distinguish unset cursors from a real empty key.
type selectionEngine struct {
	activeKey  string
	activeHint int
	anchorKey  string
	anchorHint int
}

func (e *selectionEngine) resolveActiveIndex(v collectionView, sel Selection) int {
	if i := v.resolveKeyIndex(e.activeKey, e.activeHint); i >= 0 {
		return i
	}
	first := v.firstSelectable()
	if sel.IsEmpty() || sel.IsAll() {
		return first
	}
	for i := first; i >= 0; i = v.nextSelectable(i) {
		if sel.Contains(v.keyAt(i)) {
			return i
		}
	}
	return first
}

func (e *selectionEngine) move(v collectionView, index int) {
	e.activeKey, e.activeHint = v.keyAt(index), index
}

func (e *selectionEngine) pickOnly(v collectionView, index int) Selection {
	e.move(v, index)
	e.anchorKey, e.anchorHint = e.activeKey, index
	return SelectionOf(e.activeKey)
}

func (e *selectionEngine) pickToggle(v collectionView, index int, sel Selection) Selection {
	e.move(v, index)
	e.anchorKey, e.anchorHint = e.activeKey, index
	return sel.Toggle(e.activeKey)
}

func (e *selectionEngine) pickRange(v collectionView, active, index int) Selection {
	anchor := v.resolveKeyIndex(e.anchorKey, e.anchorHint)
	if anchor < 0 {
		anchor = active
	}
	if anchor < 0 {
		anchor = index
	}
	e.anchorKey, e.anchorHint = v.keyAt(anchor), anchor
	e.move(v, index)
	return v.selectionBetween(min(anchor, index), max(anchor, index))
}

func (v collectionView) selectionBetween(first, last int) Selection {
	keys := make([]string, 0, last-first+1)
	for i := first; i <= last; i++ {
		if v.selectable(i) {
			keys = append(keys, v.keyAt(i))
		}
	}
	return SelectionOf(keys...)
}

func (v collectionView) selectAll() Selection {
	if !v.hasUnselectable {
		return SelectionAll()
	}
	return v.selectionBetween(0, v.count-1)
}

type typeaheadState struct {
	prefix string
	timer  core.TimerHandle
}

func (s *typeaheadState) reset() {
	s.prefix = ""
	s.timer = core.TimerHandle{}
}

func (s *typeaheadState) stop() {
	s.timer.Stop()
	s.reset()
}

func (s *typeaheadState) input(cx *core.Cx, ev core.KeyEvent) bool {
	if ev.Modifiers&^core.ModifierShift != 0 {
		return false
	}
	text := ev.Text
	if text == "" {
		text = string(ev.Key)
	}
	if ev.Key == core.KeySpace {
		text = " "
	}
	r, n := utf8.DecodeRuneInString(text)
	if n != len(text) || r == utf8.RuneError || !unicode.IsPrint(r) {
		return false
	}
	if unicode.IsSpace(r) && s.prefix == "" {
		return false
	}
	ch := string(unicode.ToLower(r))
	if s.prefix != ch {
		s.prefix += ch
	}
	s.timer.Stop()
	s.timer = cx.After(time.Second, func(*core.Cx) { s.reset() })
	return true
}

func (s *typeaheadState) find(v collectionView, current int, label func(int) string) int {
	start := current + 1
	if utf8.RuneCountInString(s.prefix) > 1 {
		start = current
	}
	for offset := range v.count {
		i := (start + offset) % v.count
		if v.selectable(i) && strings.HasPrefix(strings.ToLower(label(i)), s.prefix) {
			return i
		}
	}
	return -1
}

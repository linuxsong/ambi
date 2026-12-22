package collections_test

import (
	"cmp"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/collections"
	"github.com/linuxsong/ambi/core"
)

var (
	_ core.ListSource[int] = (*collections.FilterList[int])(nil)
	_ core.ListSource[int] = (*collections.SortList[int])(nil)
)

type testItem struct {
	id    int
	score int
	tag   string
}

func assertPanics(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if r := recover(); r == nil {
			t.Fatalf("%s: expected panic, got none", name)
		}
	}()
	fn()
}

// replayStrict applies recorded splices against mirror and verifies that every
// untouched element already matches the synchronized source without refetching it.
func replayStrict(t *testing.T, mirror []testItem, src core.ListSource[testItem], sinceVer uint64) ([]testItem, uint64) {
	t.Helper()
	curVer := src.Version(nil)
	splices, gotVer, ok := src.SplicesSince(sinceVer)
	if gotVer != curVer {
		t.Fatalf("SplicesSince curVer=%d != Version=%d", gotVer, curVer)
	}
	if !ok {
		return src.PeekSlice(), curVer
	}
	dirty := make([]bool, len(mirror))
	for i, sp := range splices {
		switch sp.Kind {
		case core.ListSpliceEdit:
			if sp.Index < 0 || sp.DeleteCount < 0 || sp.InsertCount < 0 ||
				sp.Index > len(mirror) || sp.DeleteCount > len(mirror)-sp.Index {
				t.Fatalf("splice[%d] Edit out of bounds: %+v for mirror len %d", i, sp, len(mirror))
			}
			if sp.DeleteCount > 0 {
				mirror = slices.Delete(mirror, sp.Index, sp.Index+sp.DeleteCount)
				dirty = slices.Delete(dirty, sp.Index, sp.Index+sp.DeleteCount)
			}
			if sp.InsertCount > 0 {
				mirror = slices.Insert(mirror, sp.Index, make([]testItem, sp.InsertCount)...)
				insDirty := make([]bool, sp.InsertCount)
				for j := range insDirty {
					insDirty[j] = true
				}
				dirty = slices.Insert(dirty, sp.Index, insDirty...)
			}
		case core.ListSpliceSet:
			if sp.Index < 0 || sp.Index >= len(mirror) {
				t.Fatalf("splice[%d] Set out of bounds: %+v for mirror len %d", i, sp, len(mirror))
			}
			dirty[sp.Index] = true
		default:
			t.Fatalf("splice[%d] unknown kind %d", i, sp.Kind)
		}
	}
	if len(mirror) != src.PeekLen() {
		t.Fatalf("after replaying %d splices, mirror len=%d != source len=%d", len(splices), len(mirror), src.PeekLen())
	}
	for i := range mirror {
		actual := src.PeekAt(i)
		if dirty[i] {
			mirror[i] = actual
			continue
		}
		if mirror[i] != actual {
			t.Fatalf("untouched mirror[%d] = %+v != source %+v after replaying %+v", i, mirror[i], actual, splices)
		}
	}
	return mirror, curVer
}

func assertEqualItems(t *testing.T, label string, got, want []testItem) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s mismatch:\n  got:  %v\n  want: %v", label, got, want)
	}
}

func cmpIntAsc(_ core.ReadContext, a, b int) int {
	return cmp.Compare(a, b)
}

func cmpScoreAsc(_ core.ReadContext, a, b testItem) int {
	return cmp.Compare(a.score, b.score)
}

func TestContractsAndGuards(t *testing.T) {
	t.Parallel()
	src := core.NewList(1, 2, 3)

	assertPanics(t, "NewFilterList(nil, fn)", func() {
		collections.NewFilterList[int](nil, func(core.ReadContext, int) bool { return true })
	})
	assertPanics(t, "NewFilterList(src, nil)", func() {
		collections.NewFilterList[int](src, nil)
	})
	assertPanics(t, "NewSortList(nil, fn)", func() {
		collections.NewSortList[int](nil, cmpIntAsc)
	})
	assertPanics(t, "NewSortList(src, nil)", func() {
		collections.NewSortList[int](src, nil)
	})

	var zeroFilter collections.FilterList[int]
	var zeroSort collections.SortList[int]
	assertPanics(t, "zero FilterList.Len", func() { _ = zeroFilter.Len(nil) })
	assertPanics(t, "zero SortList.Len", func() { _ = zeroSort.Len(nil) })
	assertPanics(t, "zero FilterList.PeekLen", func() { _ = zeroFilter.PeekLen() })
	assertPanics(t, "zero SortList.PeekLen", func() { _ = zeroSort.PeekLen() })

	var nilFilter *collections.FilterList[int]
	var nilSort *collections.SortList[int]
	if nilFilter.Len(nil) != 0 || nilFilter.Version(nil) != 0 || nilFilter.PeekLen() != 0 || nilFilter.PeekSlice() != nil {
		t.Fatalf("nil *FilterList must behave as empty")
	}
	if nilSort.Len(nil) != 0 || nilSort.Version(nil) != 0 || nilSort.PeekLen() != 0 || nilSort.PeekSlice() != nil {
		t.Fatalf("nil *SortList must behave as empty")
	}
	if sp, cur, ok := nilFilter.SplicesSince(0); !ok || sp != nil || cur != 0 {
		t.Fatalf("nil *FilterList.SplicesSince(0) = (%v, %d, %v)", sp, cur, ok)
	}
	if _, _, ok := nilFilter.SplicesSince(1); ok {
		t.Fatalf("nil *FilterList.SplicesSince(1) must return ok=false")
	}
	if sp, cur, ok := nilSort.SplicesSince(0); !ok || sp != nil || cur != 0 {
		t.Fatalf("nil *SortList.SplicesSince(0) = (%v, %d, %v)", sp, cur, ok)
	}
	if _, _, ok := nilSort.SplicesSince(1); ok {
		t.Fatalf("nil *SortList.SplicesSince(1) must return ok=false")
	}
	assertPanics(t, "nil *FilterList.At", func() { _ = nilFilter.At(nil, 0) })
	assertPanics(t, "nil *FilterList.PeekAt", func() { _ = nilFilter.PeekAt(0) })
	assertPanics(t, "nil *SortList.At", func() { _ = nilSort.At(nil, 0) })
	assertPanics(t, "nil *SortList.PeekAt", func() { _ = nilSort.PeekAt(0) })

	// Typed-nil *core.List[int] satisfies non-nil interface and acts as empty.
	var typedNilList *core.List[int]
	emptyF := collections.NewFilterList(typedNilList, func(core.ReadContext, int) bool { return true })
	emptyS := collections.NewSortList(typedNilList, cmpIntAsc)
	if emptyF.Len(nil) != 0 || emptyF.PeekSlice() != nil || emptyS.Len(nil) != 0 || emptyS.PeekSlice() != nil {
		t.Fatalf("typed-nil source projections must be empty")
	}
	assertPanics(t, "emptyF.At(0)", func() { _ = emptyF.At(nil, 0) })
	assertPanics(t, "emptyF.PeekAt(-1)", func() { _ = emptyF.PeekAt(-1) })
	assertPanics(t, "emptyS.At(0)", func() { _ = emptyS.At(nil, 0) })
	assertPanics(t, "emptyS.PeekAt(-1)", func() { _ = emptyS.PeekAt(-1) })

	// Bounds checks and defensive PeekSlice copy.
	f := collections.NewFilterList(src, func(core.ReadContext, int) bool { return true })
	s := collections.NewSortList(src, cmpIntAsc)
	if f.At(nil, 1) != 2 || s.At(nil, 2) != 3 {
		t.Fatalf("unexpected At values")
	}
	if f.PeekAt(0) != 1 || s.PeekAt(1) != 2 {
		t.Fatalf("unexpected PeekAt values")
	}
	assertPanics(t, "FilterList.At oob", func() { _ = f.At(nil, 3) })
	assertPanics(t, "FilterList.PeekAt neg", func() { _ = f.PeekAt(-1) })
	assertPanics(t, "SortList.At oob", func() { _ = s.At(nil, 3) })
	assertPanics(t, "SortList.PeekAt neg", func() { _ = s.PeekAt(-1) })

	cp := f.PeekSlice()
	cp[0] = 999
	if f.PeekAt(0) != 1 {
		t.Fatalf("PeekSlice mutation leaked into FilterList")
	}
}

func TestHighRiskMultiSpliceSameHeadInsertAndCancel(t *testing.T) {
	t.Parallel()
	src := core.NewList(
		testItem{id: 1, score: 10, tag: "X"},
	)
	f := collections.NewFilterList(src, func(core.ReadContext, testItem) bool { return true })
	s := collections.NewSortList(src, cmpScoreAsc)
	if f.PeekLen() != 1 || s.PeekLen() != 1 {
		t.Fatalf("initial sync failed")
	}

	// Double head insert in the same batch before syncing: must yield [B, A, X], never [B, B, X].
	a := testItem{id: 2, score: 10, tag: "A"}
	b := testItem{id: 3, score: 10, tag: "B"}
	src.Splice(0, 0, a)
	src.Splice(0, 0, b)
	want := []testItem{b, a, {id: 1, score: 10, tag: "X"}}
	assertEqualItems(t, "FilterList double head insert", f.PeekSlice(), want)
	assertEqualItems(t, "SortList double head insert (stable tie)", s.PeekSlice(), want)

	// Insert then delete the same placeholder within one batch (plus Set then delete, Set then Set).
	vFilterBefore := f.Version(nil)
	src.Splice(0, 0, testItem{id: 99, score: 5, tag: "TEMP"})
	src.Splice(0, 1) // cancel newly inserted placeholder
	if got := f.PeekSlice(); !slices.Equal(got, want) {
		t.Fatalf("FilterList after insert+cancel = %v, want %v", got, want)
	}
	if f.Version(nil) != vFilterBefore {
		t.Fatalf("FilterList outVer advanced on cancelled insert+delete: %d -> %d", vFilterBefore, f.Version(nil))
	}
	assertEqualItems(t, "SortList after insert+cancel", s.PeekSlice(), want)

	// Same-batch Set then Set on same index, plus Set then delete on another index.
	src.Set(0, testItem{id: 3, score: 50, tag: "B1"})
	src.Set(0, testItem{id: 3, score: 1, tag: "B2"})
	src.Set(2, testItem{id: 1, score: 99, tag: "X1"})
	src.Splice(2, 1)
	wantAfter := []testItem{{id: 3, score: 1, tag: "B2"}, a}
	assertEqualItems(t, "FilterList set+set & set+delete", f.PeekSlice(), wantAfter)
	assertEqualItems(t, "SortList set+set & set+delete", s.PeekSlice(), wantAfter)

	// Same-batch insert then Set on the newly inserted placeholder.
	src.Splice(1, 0, testItem{id: 4, score: 40, tag: "C0"})
	src.Set(1, testItem{id: 4, score: 0, tag: "C1"})
	assertEqualItems(t, "FilterList insert+set", f.PeekSlice(), []testItem{
		{id: 3, score: 1, tag: "B2"},
		{id: 4, score: 0, tag: "C1"},
		a,
	})
	assertEqualItems(t, "SortList insert+set", s.PeekSlice(), []testItem{
		{id: 4, score: 0, tag: "C1"},
		{id: 3, score: 1, tag: "B2"},
		a,
	})
}

func TestHighRiskDeleteOnlyKeepsConditionSubscriptions(t *testing.T) {
	t.Parallel()
	t.Run("FilterList", func(t *testing.T) {
		t.Parallel()
		src := core.NewList(1, 2, 3, 4)
		minVal := core.NewState(2)
		f := collections.NewFilterList(src, func(rc core.ReadContext, v int) bool {
			return v >= minVal.Get(rc)
		})
		if !slices.Equal(f.PeekSlice(), []int{2, 3, 4}) {
			t.Fatalf("initial filter = %v", f.PeekSlice())
		}
		// Pure delete splice must not reset condTracker or drop minVal subscription.
		src.Splice(0, 1)
		if !slices.Equal(f.PeekSlice(), []int{2, 3, 4}) {
			t.Fatalf("after pure delete = %v", f.PeekSlice())
		}
		minVal.Set(4)
		if got := f.PeekSlice(); !slices.Equal(got, []int{4}) {
			t.Fatalf("condition update after pure delete lost edge: got %v, want [4]", got)
		}
	})

	t.Run("SortList", func(t *testing.T) {
		t.Parallel()
		src := core.NewList(10, 30, 20)
		desc := core.NewState(false)
		s := collections.NewSortList(src, func(rc core.ReadContext, a, b int) int {
			d := cmp.Compare(a, b)
			if desc.Get(rc) {
				return -d
			}
			return d
		})
		if !slices.Equal(s.PeekSlice(), []int{10, 20, 30}) {
			t.Fatalf("initial sort = %v", s.PeekSlice())
		}
		src.Splice(0, 1)
		if !slices.Equal(s.PeekSlice(), []int{20, 30}) {
			t.Fatalf("after pure delete = %v", s.PeekSlice())
		}
		desc.Set(true)
		if got := s.PeekSlice(); !slices.Equal(got, []int{30, 20}) {
			t.Fatalf("condition update after pure delete lost edge: got %v, want [30 20]", got)
		}
	})
}

func TestHighRiskCombinedSpliceAndConditionAndPanicRecovery(t *testing.T) {
	t.Parallel()
	t.Run("combined_splice_and_condition", func(t *testing.T) {
		t.Parallel()
		src := core.NewList(1, 2, 3, 4)
		even := core.NewState(true)
		desc := core.NewState(false)

		f := collections.NewFilterList(src, func(rc core.ReadContext, v int) bool {
			return (v%2 == 0) == even.Get(rc)
		})
		s := collections.NewSortList(src, func(rc core.ReadContext, a, b int) int {
			d := cmp.Compare(a, b)
			if desc.Get(rc) {
				return -d
			}
			return d
		})
		_ = f.PeekSlice()
		_ = s.PeekSlice()

		// Mutate both source and external condition before next pull.
		src.Splice(4, 0, 5, 6)
		src.Splice(0, 1)
		even.Set(false)
		desc.Set(true)

		if got := f.PeekSlice(); !slices.Equal(got, []int{3, 5}) {
			t.Fatalf("FilterList combined update = %v, want [3 5]", got)
		}
		if got := s.PeekSlice(); !slices.Equal(got, []int{6, 5, 4, 3, 2}) {
			t.Fatalf("SortList combined update = %v, want [6 5 4 3 2]", got)
		}
	})

	t.Run("panic_recovery_filter", func(t *testing.T) {
		t.Parallel()
		src := core.NewList(1, 2, 3)
		boom := false
		f := collections.NewFilterList(src, func(_ core.ReadContext, v int) bool {
			if boom && v == 99 {
				panic("filter boom")
			}
			return v%2 != 0
		})
		// Initial panic recovery.
		src.Splice(3, 0, 99)
		boom = true
		assertPanics(t, "initial filter panic", func() { _ = f.PeekLen() })
		boom = false
		if got := f.PeekSlice(); !slices.Equal(got, []int{1, 3, 99}) {
			t.Fatalf("FilterList recovery after initial panic = %v", got)
		}

		// Incremental panic recovery (Phase 1 deletes 1, Phase 2 panics on new 99).
		vBeforeInc := f.Version(nil)
		src.Splice(0, 1)
		src.Splice(3, 0, 99)
		boom = true
		assertPanics(t, "incremental filter panic", func() { _ = f.PeekLen() })
		// While needFullRebuild is set, SplicesSince must return ok=false even for current outVer.
		if _, curDamaged, ok := f.SplicesSince(vBeforeInc); ok {
			t.Fatalf("SplicesSince(prev) after panic must return ok=false")
		} else if _, _, okCur := f.SplicesSince(curDamaged); okCur {
			t.Fatalf("SplicesSince(cur=%d) after panic must return ok=false", curDamaged)
		}
		boom = false
		if got := f.PeekSlice(); !slices.Equal(got, []int{3, 99, 99}) {
			t.Fatalf("FilterList recovery after incremental panic = %v", got)
		}
		vRec := f.Version(nil)
		if sp, cur, ok := f.SplicesSince(vRec); !ok || sp != nil || cur != vRec {
			t.Fatalf("SplicesSince after recovery failed: ok=%v sp=%v cur=%d", ok, sp, cur)
		}
	})

	t.Run("panic_recovery_sort", func(t *testing.T) {
		t.Parallel()
		src := core.NewList(30, 10, 20)
		boom := false
		s := collections.NewSortList(src, func(_ core.ReadContext, a, b int) int {
			if boom && (a == 99 || b == 99) {
				panic("sort boom")
			}
			return cmp.Compare(a, b)
		})
		if got := s.PeekSlice(); !slices.Equal(got, []int{10, 20, 30}) {
			t.Fatalf("initial sort = %v", got)
		}
		// Trigger panic while repositioning dirty entry.
		vBefore := s.Version(nil)
		boom = true
		src.Set(0, 99)
		assertPanics(t, "sort dirty panic", func() { _ = s.PeekLen() })
		if _, curDamaged, ok := s.SplicesSince(vBefore); ok {
			t.Fatalf("SortList SplicesSince(prev) after panic must return ok=false")
		} else if _, _, okCur := s.SplicesSince(curDamaged); okCur {
			t.Fatalf("SortList SplicesSince(cur=%d) after panic must return ok=false", curDamaged)
		}
		boom = false
		if got := s.PeekSlice(); !slices.Equal(got, []int{10, 20, 99}) {
			t.Fatalf("SortList recovery after dirty panic = %v, want [10 20 99]", got)
		}
		vRec := s.Version(nil)
		if sp, cur, ok := s.SplicesSince(vRec); !ok || sp != nil || cur != vRec {
			t.Fatalf("SortList SplicesSince after recovery failed: ok=%v sp=%v cur=%d", ok, sp, cur)
		}
	})
}

func TestFilterDynamicDependencySwitchAndSetTransitions(t *testing.T) {
	t.Parallel()
	src := core.NewList(1, 2, 3, 4)
	useA := core.NewState(true)
	condA := core.NewState(2)
	condB := core.NewState(3)

	evals := 0
	f := collections.NewFilterList(src, func(rc core.ReadContext, v int) bool {
		evals++
		if useA.Get(rc) {
			return v >= condA.Get(rc)
		}
		return v >= condB.Get(rc)
	})
	// Use tracked Len/At inside Computed (no Peek) to keep downstream reactive cleanly.
	readAll := core.NewComputed(func(rc core.ReadContext) int {
		n := f.Len(rc)
		sum := 0
		for i := range n {
			sum += f.At(rc, i)
		}
		return sum
	})
	if got := readAll.Peek(); got != 9 {
		t.Fatalf("initial sum = %d, want 9", got)
	}

	// Switch branch from condA to condB.
	useA.Set(false)
	if got := readAll.Peek(); got != 7 {
		t.Fatalf("sum after switch to condB = %d, want 7", got)
	}
	// Mutating old condA must not trigger filter re-evaluation.
	evalsBefore := evals
	condA.Set(100)
	if got := readAll.Peek(); got != 7 {
		t.Fatalf("sum changed unexpectedly after condA update: %d", got)
	}
	if evals != evalsBefore {
		t.Fatalf("stale dependency condA triggered %d evals", evals-evalsBefore)
	}
	// Mutating active condB must trigger rebuild.
	condB.Set(4)
	if got := readAll.Peek(); got != 4 {
		t.Fatalf("sum after condB=4 = %d, want 4", got)
	}

	// Exercise all Set transitions: stay-out, enter, stay-in, exit.
	src.Set(0, 0) // stay-out
	v0 := f.Version(nil)
	src.Set(0, 1) // still out
	if got := f.PeekSlice(); !slices.Equal(got, []int{4}) || f.Version(nil) != v0 {
		t.Fatalf("stay-out Set should not advance version: got=%v v=%d->%d", got, v0, f.Version(nil))
	}
	src.Set(0, 10) // enter
	if got := f.PeekSlice(); !slices.Equal(got, []int{10, 4}) {
		t.Fatalf("enter Set = %v, want [10 4]", got)
	}
	src.Set(0, 12) // stay-in (emits ListSpliceSet)
	vStay := f.Version(nil)
	if got := f.PeekSlice(); !slices.Equal(got, []int{12, 4}) {
		t.Fatalf("stay-in Set = %v, want [12 4]", got)
	}
	src.Set(0, 1) // exit
	if got := f.PeekSlice(); !slices.Equal(got, []int{4}) {
		t.Fatalf("exit Set = %v, want [4]", got)
	}
	sp, cur, ok := f.SplicesSince(vStay - 1)
	if !ok || cur != f.Version(nil) || len(sp) != 2 || sp[0].Kind != core.ListSpliceSet || sp[1].Kind != core.ListSpliceEdit || sp[1].DeleteCount != 1 {
		t.Fatalf("unexpected Set transition splices: ok=%v cur=%d sp=%+v", ok, cur, sp)
	}

	// Replace resets baseline so older consumer receives ok=false.
	src.Replace([]int{5, 6, 7})
	if got := f.PeekSlice(); !slices.Equal(got, []int{5, 6, 7}) {
		t.Fatalf("after Replace = %v, want [5 6 7]", got)
	}
	if _, _, ok := f.SplicesSince(cur); ok {
		t.Fatalf("SplicesSince across Replace fallback must return ok=false")
	}
}

func TestSortListStabilityAndMultiDirtyInvariants(t *testing.T) {
	t.Parallel()
	src := core.NewList(
		testItem{id: 1, score: 20, tag: "a"},
		testItem{id: 2, score: 10, tag: "b"},
		testItem{id: 3, score: 20, tag: "c"},
		testItem{id: 4, score: 10, tag: "d"},
		testItem{id: 5, score: 30, tag: "e"},
	)
	s := collections.NewSortList(src, cmpScoreAsc)
	wantInitial := []testItem{
		{id: 2, score: 10, tag: "b"},
		{id: 4, score: 10, tag: "d"},
		{id: 1, score: 20, tag: "a"},
		{id: 3, score: 20, tag: "c"},
		{id: 5, score: 30, tag: "e"},
	}
	assertEqualItems(t, "initial stable sort", s.PeekSlice(), wantInitial)

	// Multiple dirty Set updates in the same batch must preserve RB-tree ordering.
	src.Set(0, testItem{id: 1, score: 40, tag: "a'"})
	src.Set(4, testItem{id: 5, score: 5, tag: "e'"})
	src.Set(1, testItem{id: 2, score: 20, tag: "b'"})
	wantDirty := []testItem{
		{id: 5, score: 5, tag: "e'"},
		{id: 4, score: 10, tag: "d"},
		{id: 2, score: 20, tag: "b'"},
		{id: 3, score: 20, tag: "c"},
		{id: 1, score: 40, tag: "a'"},
	}
	assertEqualItems(t, "multi dirty sort", s.PeekSlice(), wantDirty)
}

func TestChainedPipelinesAndCutoffTruncation(t *testing.T) {
	t.Parallel()
	src := core.NewList(
		testItem{id: 1, score: 30, tag: "a"},
		testItem{id: 2, score: 10, tag: "b"},
		testItem{id: 3, score: 20, tag: "c"},
	)
	minScore := core.NewState(15)
	desc := core.NewState(false)

	sortRecomputes := 0
	// List -> FilterList -> SortList
	filtered := collections.NewFilterList(src, func(rc core.ReadContext, it testItem) bool {
		return it.score >= minScore.Get(rc)
	})
	sorted := collections.NewSortList(filtered, func(rc core.ReadContext, a, b testItem) int {
		sortRecomputes++
		d := cmp.Compare(a.score, b.score)
		if desc.Get(rc) {
			return -d
		}
		return d
	})
	// Reverse chain: List -> SortList -> FilterList
	revSorted := collections.NewSortList(src, cmpScoreAsc)
	revFiltered := collections.NewFilterList(revSorted, func(rc core.ReadContext, it testItem) bool {
		return it.score >= minScore.Get(rc)
	})

	downRuns := 0
	down := core.NewComputed(func(rc core.ReadContext) int {
		downRuns++
		if sorted.Len(rc) == 0 {
			return -1
		}
		return sorted.At(rc, 0).id
	})

	if got := down.Peek(); got != 3 {
		t.Fatalf("initial down = %d, want 3", got)
	}
	assertEqualItems(t, "Filter->Sort", sorted.PeekSlice(), []testItem{
		{id: 3, score: 20, tag: "c"},
		{id: 1, score: 30, tag: "a"},
	})
	assertEqualItems(t, "Sort->Filter", revFiltered.PeekSlice(), []testItem{
		{id: 3, score: 20, tag: "c"},
		{id: 1, score: 30, tag: "a"},
	})

	// Insert non-matching item into source: FilterList outVer stays flat,
	// downstream SortList and Computed must perform ZERO recomputations.
	fVerBefore := filtered.Version(nil)
	sortRecomputesBefore := sortRecomputes
	downRunsBefore := downRuns
	src.Splice(3, 0, testItem{id: 4, score: 5, tag: "ignored"})
	if got := down.Peek(); got != 3 {
		t.Fatalf("down after non-matching insert = %d, want 3", got)
	}
	if filtered.Version(nil) != fVerBefore {
		t.Fatalf("FilterList outVer changed on non-matching insert: %d -> %d", fVerBefore, filtered.Version(nil))
	}
	if sortRecomputes != sortRecomputesBefore {
		t.Fatalf("SortList recomputed %d times on truncated FilterList insert", sortRecomputes-sortRecomputesBefore)
	}
	if downRuns != downRunsBefore {
		t.Fatalf("downstream Computed recomputed %d times on truncated FilterList insert", downRuns-downRunsBefore)
	}

	// Flip sort order and verify both pipelines stay consistent.
	desc.Set(true)
	if got := down.Peek(); got != 1 {
		t.Fatalf("down after desc=true = %d, want 1", got)
	}
	// Updating a matching item in-place propagates through FilterList -> SortList.
	src.Set(2, testItem{id: 3, score: 99, tag: "c'"})
	if got := down.Peek(); got != 3 {
		t.Fatalf("down after matching Set = %d, want 3", got)
	}
	assertEqualItems(t, "Sort->Filter after Set", revFiltered.PeekSlice(), []testItem{
		{id: 1, score: 30, tag: "a"},
		{id: 3, score: 99, tag: "c'"},
	})
}

func TestSpliceRingBoundariesAndSlowPaths(t *testing.T) {
	t.Parallel()
	const ringCap = 256

	t.Run("upstream_overflow_triggers_full_rebuild", func(t *testing.T) {
		t.Parallel()
		src := core.NewList[int]()
		f := collections.NewFilterList(src, func(_ core.ReadContext, v int) bool { return v%2 == 0 })
		s := collections.NewSortList(src, cmpIntAsc)
		_ = f.PeekLen()
		_ = s.PeekLen()

		for i := range ringCap + 5 {
			src.Splice(src.PeekLen(), 0, i)
		}
		if got := f.PeekLen(); got != (ringCap+5+1)/2 {
			t.Fatalf("FilterList len after upstream overflow = %d", got)
		}
		if got := s.PeekLen(); got != ringCap+5 {
			t.Fatalf("SortList len after upstream overflow = %d", got)
		}
		if got := s.PeekAt(0); got != 0 {
			t.Fatalf("SortList[0] = %d, want 0", got)
		}
		if got := s.PeekAt(ringCap + 4); got != ringCap+4 {
			t.Fatalf("SortList[last] = %d, want %d", got, ringCap+4)
		}
	})

	t.Run("derived_ring_256_ok_257_overflow", func(t *testing.T) {
		t.Parallel()
		src := core.NewList[int]()
		f := collections.NewFilterList(src, func(core.ReadContext, int) bool { return true })
		baseVer := f.Version(nil)

		for i := range ringCap {
			src.Splice(i, 0, i)
			_ = f.PeekLen()
		}
		sp, cur, ok := f.SplicesSince(baseVer)
		if !ok || len(sp) != ringCap || cur != baseVer+ringCap {
			t.Fatalf("cap=%d SplicesSince = (ok=%v len=%d cur=%d base=%d)", ringCap, ok, len(sp), cur, baseVer)
		}
		// Up-to-date query returns nil, cur, true.
		if sp2, cur2, ok2 := f.SplicesSince(cur); !ok2 || sp2 != nil || cur2 != cur {
			t.Fatalf("up-to-date SplicesSince = (%v, %d, %v)", sp2, cur2, ok2)
		}
		// Ahead version returns ok=false.
		if _, _, okAhead := f.SplicesSince(cur + 1); okAhead {
			t.Fatalf("ahead SplicesSince must return ok=false")
		}
		// 257th edit overflows baseVer.
		src.Splice(0, 0, -1)
		_ = f.PeekLen()
		if _, curAfter, okOver := f.SplicesSince(baseVer); okOver || curAfter != baseVer+ringCap+1 {
			t.Fatalf("cap+1 overflow = (ok=%v cur=%d)", okOver, curAfter)
		}
		if spTail, _, okTail := f.SplicesSince(baseVer + 1); !okTail || len(spTail) != ringCap {
			t.Fatalf("tail cap SplicesSince = (ok=%v len=%d)", okTail, len(spTail))
		}
	})

	t.Run("single_batch_exceeding_ring_resets_baseline", func(t *testing.T) {
		t.Parallel()
		src := core.NewList[int]()
		f := collections.NewFilterList(src, func(core.ReadContext, int) bool { return true })
		baseVer := f.Version(nil)
		// Batch 1: exactly 256 insertions stays readable.
		for i := range ringCap {
			src.Splice(i, 0, i)
		}
		_ = f.Version(nil)
		if sp, _, ok := f.SplicesSince(baseVer); !ok || len(sp) != ringCap {
			t.Fatalf("single batch cap=%d should succeed: ok=%v len=%d", ringCap, ok, len(sp))
		}
		// Batch 2: 1 upstream splice deleting 257 items produces 257 output splices
		// inside applyIncremental, exceeding spliceRingCap and resetting ringBaseVer=outVer.
		extra := make([]int, 1)
		src.Splice(0, 0, extra...)
		vBeforeHuge := f.Version(nil)
		src.Splice(0, ringCap+1)
		v2 := f.Version(nil)
		if _, _, ok := f.SplicesSince(vBeforeHuge); ok {
			t.Fatalf("single batch > cap must reset ringBaseVer=outVer and return ok=false")
		}
		if sp, cur, ok := f.SplicesSince(v2); !ok || sp != nil || cur != v2 {
			t.Fatalf("query at reset baseline failed: ok=%v sp=%v cur=%d", ok, sp, cur)
		}
		if v2 != vBeforeHuge+ringCap+1 {
			t.Fatalf("outVer=%d, want %d (1:1 with output splices)", v2, vBeforeHuge+ringCap+1)
		}
	})

	t.Run("dense_same_point_insert_triggers_relabel", func(t *testing.T) {
		t.Parallel()
		src := core.NewList(0, 1000)
		f := collections.NewFilterList(src, func(core.ReadContext, int) bool { return true })
		// All-tie SortList relies purely on orderTag across multiple relabel rounds.
		tieSort := collections.NewSortList(src, func(core.ReadContext, int, int) int { return 0 })
		_ = f.PeekLen()
		_ = tieSort.PeekLen()
		want := []int{0, 1000}
		// Always insert between index 0 and 1 so bisection exhausts the gap after ~60 steps.
		for i := 1; i <= 160; i++ {
			src.Splice(1, 0, i)
			want = slices.Insert(want, 1, i)
			_ = f.PeekLen()
			_ = tieSort.PeekLen()
		}
		if got := f.PeekSlice(); !slices.Equal(got, want) {
			t.Fatalf("dense same-point insert mismatch: got len=%d want len=%d", len(got), len(want))
		}
		if got := tieSort.PeekSlice(); !slices.Equal(got, want) {
			t.Fatalf("all-tie SortList relabel stability mismatch: got len=%d want len=%d", len(got), len(want))
		}
	})
}

type reactiveFaultySource struct {
	verState *core.State[uint64]
	items    []int
	splices  []core.ListSplice
	retVer   uint64
}

func (s *reactiveFaultySource) Len(core.ReadContext) int         { return len(s.items) }
func (s *reactiveFaultySource) At(_ core.ReadContext, i int) int { return s.items[i] }
func (s *reactiveFaultySource) Version(rc core.ReadContext) uint64 {
	return s.verState.Get(rc)
}
func (s *reactiveFaultySource) SplicesSince(uint64) ([]core.ListSplice, uint64, bool) {
	return s.splices, s.retVer, true
}
func (s *reactiveFaultySource) PeekLen() int     { return len(s.items) }
func (s *reactiveFaultySource) PeekAt(i int) int { return s.items[i] }
func (s *reactiveFaultySource) PeekSlice() []int { return slices.Clone(s.items) }

func TestReactiveFaultyUpstreamFallsBack(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		next    []int
		splices []core.ListSplice
		retVer  uint64
	}{
		{name: "negative_edit", next: []int{10, 20, 30}, splices: []core.ListSplice{{Kind: core.ListSpliceEdit, Index: -1}}, retVer: 2},
		{name: "negative_delete", next: []int{10, 20, 30}, splices: []core.ListSplice{{Kind: core.ListSpliceEdit, Index: 0, DeleteCount: -1}}, retVer: 2},
		{name: "negative_insert", next: []int{10, 20, 30}, splices: []core.ListSplice{{Kind: core.ListSpliceEdit, Index: 0, InsertCount: -1}}, retVer: 2},
		{name: "edit_oob", next: []int{10, 20, 30}, splices: []core.ListSplice{{Kind: core.ListSpliceEdit, Index: 1, DeleteCount: 5}}, retVer: 2},
		{name: "set_oob", next: []int{10, 20, 30}, splices: []core.ListSplice{{Kind: core.ListSpliceSet, Index: 99, DeleteCount: 1, InsertCount: 1}}, retVer: 2},
		{name: "unknown_kind", next: []int{10, 20, 30}, splices: []core.ListSplice{{Kind: core.ListSpliceKind(99)}}, retVer: 2},
		{name: "len_mismatch", next: []int{10, 20, 30}, splices: []core.ListSplice{{Kind: core.ListSpliceEdit, Index: 0, InsertCount: 2}}, retVer: 2},
		{name: "version_mismatch", next: []int{10, 20, 30}, splices: nil, retVer: 999},
		{name: "huge_insert_count", next: []int{10, 20, 30}, splices: []core.ListSplice{{Kind: core.ListSpliceEdit, Index: 0, InsertCount: 1 << 30}}, retVer: 2},
		{name: "max_int32_insert", next: []int{10, 20, 30}, splices: []core.ListSplice{{Kind: core.ListSpliceEdit, Index: 0, InsertCount: math.MaxInt32}}, retVer: 2},
		{name: "after_del_plus_insert_overflow", next: []int{10, 20, 30}, splices: []core.ListSplice{{Kind: core.ListSpliceEdit, Index: 0, InsertCount: math.MaxInt32 - 1}}, retVer: 2},
		{name: "cumulative_inserts_overflow", next: []int{10, 20}, splices: []core.ListSplice{
			{Kind: core.ListSpliceEdit, Index: 0, InsertCount: math.MaxInt32/2 + 1},
			{Kind: core.ListSpliceEdit, Index: 0, DeleteCount: math.MaxInt32/2 + 1},
			{Kind: core.ListSpliceEdit, Index: 0, InsertCount: math.MaxInt32/2 + 1},
		}, retVer: 2},
		{name: "cancelling_huge_insert_delete", next: []int{10, 20}, splices: []core.ListSplice{
			{Kind: core.ListSpliceEdit, Index: 0, InsertCount: 1 << 30},
			{Kind: core.ListSpliceEdit, Index: 0, DeleteCount: 1 << 30},
		}, retVer: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := &reactiveFaultySource{
				verState: core.NewState[uint64](1),
				items:    []int{1, 2},
				retVer:   1,
			}
			f := collections.NewFilterList(src, func(core.ReadContext, int) bool { return true })
			if got := f.PeekSlice(); !slices.Equal(got, []int{1, 2}) {
				t.Fatalf("initial = %v", got)
			}
			src.items = tc.next
			src.splices = tc.splices
			src.retVer = tc.retVer
			src.verState.Set(2)
			if got := f.PeekSlice(); !slices.Equal(got, tc.next) {
				t.Fatalf("fallback rebuild = %v, want %v", got, tc.next)
			}
		})
	}

	t.Run("idempotent_early_exit_on_unchanged_versions", func(t *testing.T) {
		t.Parallel()
		ping := core.NewState(0)
		// Wrap ping so Version returns a constant value while still invalidating sync.
		src := &pingVersionSource{ping: ping, items: []int{1, 2, 3}}
		evals := 0
		f := collections.NewFilterList(src, func(_ core.ReadContext, _ int) bool {
			evals++
			return true
		})
		v0 := f.Version(nil)
		evals0 := evals
		ping.Set(1)
		v1 := f.Version(nil)
		if v1 != v0 || evals != evals0 {
			t.Fatalf("unchanged versions must early-exit with zero side effects: v=%d->%d evals=%d->%d", v0, v1, evals0, evals)
		}
	})
}

type pingVersionSource struct {
	ping  *core.State[int]
	items []int
}

func (s *pingVersionSource) Len(core.ReadContext) int         { return len(s.items) }
func (s *pingVersionSource) At(_ core.ReadContext, i int) int { return s.items[i] }
func (s *pingVersionSource) Version(rc core.ReadContext) uint64 {
	_ = s.ping.Get(rc)
	return 1
}
func (s *pingVersionSource) SplicesSince(uint64) ([]core.ListSplice, uint64, bool) {
	return nil, 1, true
}
func (s *pingVersionSource) PeekLen() int     { return len(s.items) }
func (s *pingVersionSource) PeekAt(i int) int { return s.items[i] }
func (s *pingVersionSource) PeekSlice() []int { return slices.Clone(s.items) }

func TestDifferential5000Steps(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(20261222, 1))
	src := core.NewList[testItem]()
	modFilter := core.NewState(0) // 0: all, 1: even score, 2: odd score
	sortDesc := core.NewState(false)

	matchFn := func(rc core.ReadContext, it testItem) bool {
		switch modFilter.Get(rc) {
		case 1:
			return it.score%2 == 0
		case 2:
			return it.score%2 != 0
		default:
			return true
		}
	}
	cmpFn := func(rc core.ReadContext, a, b testItem) int {
		d := cmp.Compare(a.score, b.score)
		if sortDesc.Get(rc) {
			return -d
		}
		return d
	}

	filtered := collections.NewFilterList(src, matchFn)
	sorted := collections.NewSortList(src, cmpFn)
	chained := collections.NewSortList(filtered, cmpFn)

	filterMirror := filtered.PeekSlice()
	filterVer := filtered.Version(nil)
	sortMirror := sorted.PeekSlice()
	sortVer := sorted.Version(nil)
	chainMirror := chained.PeekSlice()
	chainVer := chained.Version(nil)

	nextID := 1
	randItem := func() testItem {
		id := nextID
		nextID++
		return testItem{id: id, score: rng.IntN(40)}
	}

	const steps = 5000
	for step := range steps {
		// Occasionally execute 2 mutations before syncing to stress multi-splice batches.
		ops := 1
		if step%7 == 0 {
			ops = 2
		}
		for range ops {
			n := src.PeekLen()
			roll := rng.IntN(100)
			switch {
			case roll < 40 || n == 0:
				idx := rng.IntN(n + 1)
				cnt := 1 + rng.IntN(3)
				ins := make([]testItem, cnt)
				for i := range ins {
					ins[i] = randItem()
				}
				src.Splice(idx, 0, ins...)
			case roll < 65:
				idx := rng.IntN(n)
				delMax := min(3, n-idx)
				src.Splice(idx, 1+rng.IntN(delMax))
			case roll < 85:
				idx := rng.IntN(n)
				old := src.PeekAt(idx)
				src.Set(idx, testItem{id: old.id, score: rng.IntN(40)})
			case roll < 90:
				newLen := rng.IntN(12)
				rep := make([]testItem, newLen)
				for i := range rep {
					rep[i] = randItem()
				}
				src.Replace(rep)
			case roll < 95:
				modFilter.Set(rng.IntN(3))
			default:
				sortDesc.Set(!sortDesc.Peek())
			}
		}

		base := src.PeekSlice()
		mode := modFilter.Peek()
		desc := sortDesc.Peek()

		var wantFiltered []testItem
		for _, it := range base {
			if mode == 0 || (mode == 1 && it.score%2 == 0) || (mode == 2 && it.score%2 != 0) {
				wantFiltered = append(wantFiltered, it)
			}
		}
		cmpNaive := func(a, b testItem) int {
			d := cmp.Compare(a.score, b.score)
			if desc {
				return -d
			}
			return d
		}
		wantSorted := slices.Clone(base)
		slices.SortStableFunc(wantSorted, cmpNaive)
		wantChained := slices.Clone(wantFiltered)
		slices.SortStableFunc(wantChained, cmpNaive)

		// Verify projections and strict splice-ring replay stay 100% aligned.
		filterMirror, filterVer = replayStrict(t, filterMirror, filtered, filterVer)
		sortMirror, sortVer = replayStrict(t, sortMirror, sorted, sortVer)
		chainMirror, chainVer = replayStrict(t, chainMirror, chained, chainVer)

		assertEqualItems(t, "FilterList", filtered.PeekSlice(), wantFiltered)
		assertEqualItems(t, "FilterList mirror", filterMirror, wantFiltered)
		assertEqualItems(t, "SortList", sorted.PeekSlice(), wantSorted)
		assertEqualItems(t, "SortList mirror", sortMirror, wantSorted)
		assertEqualItems(t, "Filter->Sort", chained.PeekSlice(), wantChained)
		assertEqualItems(t, "Filter->Sort mirror", chainMirror, wantChained)
	}
}

func TestLogarithmicCompareCountOn10000Items(t *testing.T) {
	t.Parallel()
	const n = 10000
	items := make([]testItem, n)
	for i := range n {
		items[i] = testItem{id: i, score: (i * 7919) % n}
	}
	src := core.NewList(items...)
	var compares int
	s := collections.NewSortList(src, func(_ core.ReadContext, a, b testItem) int {
		compares++
		return cmp.Compare(a.score, b.score)
	})
	if s.PeekLen() != n {
		t.Fatalf("initial len = %d, want %d", s.PeekLen(), n)
	}

	compares = 0
	src.Splice(n/2, 0, testItem{id: n + 1, score: n / 3})
	if s.PeekLen() != n+1 {
		t.Fatalf("len after insert = %d", s.PeekLen())
	}
	if compares >= 200 {
		t.Fatalf("single insert compares = %d, want < 200", compares)
	}

	compares = 0
	src.Splice(n/2, 1)
	if s.PeekLen() != n {
		t.Fatalf("len after delete = %d", s.PeekLen())
	}
	if compares != 0 {
		t.Fatalf("single delete compares = %d, want 0", compares)
	}

	compares = 0
	src.Set(1234, testItem{id: 1234, score: n - 1})
	_ = s.PeekLen()
	if compares >= 200 {
		t.Fatalf("single Set compares = %d, want < 200", compares)
	}
}

type atTrackedSource struct {
	ver     *core.State[uint64]
	atDep   *core.State[int]
	items   []int
	splices []core.ListSplice
	retVer  uint64
}

func (s *atTrackedSource) Len(core.ReadContext) int { return len(s.items) }
func (s *atTrackedSource) At(rc core.ReadContext, i int) int {
	_ = s.atDep.Get(rc)
	return s.items[i]
}
func (s *atTrackedSource) Version(rc core.ReadContext) uint64 { return s.ver.Get(rc) }
func (s *atTrackedSource) SplicesSince(uint64) ([]core.ListSplice, uint64, bool) {
	return s.splices, s.retVer, true
}
func (s *atTrackedSource) PeekLen() int     { return len(s.items) }
func (s *atTrackedSource) PeekAt(i int) int { return s.items[i] }
func (s *atTrackedSource) PeekSlice() []int { return slices.Clone(s.items) }

func TestR1ReplacePointerPayloadAndNoSourceLeak(t *testing.T) {
	t.Parallel()

	t.Run("is_verify_readonly_nil", func(t *testing.T) {
		t.Parallel()
		if core.IsVerifyReadOnly(nil) {
			t.Fatalf("core.IsVerifyReadOnly(nil) must be false")
		}
	})

	t.Run("sort_replace_releases_and_reacquires_cond", func(t *testing.T) {
		t.Parallel()
		src := core.NewList(30, 10, 20)
		desc := core.NewState(false)
		compares := 0
		s := collections.NewSortList(src, func(rc core.ReadContext, a, b int) int {
			compares++
			d := cmp.Compare(a, b)
			if desc.Get(rc) {
				return -d
			}
			return d
		})
		if got := s.PeekSlice(); !slices.Equal(got, []int{10, 20, 30}) {
			t.Fatalf("initial sort = %v", got)
		}

		// Replace to n == 1 triggers rebuildFull -> condTracker.Replace(rc, nil).
		src.Replace([]int{42})
		if got := s.PeekSlice(); !slices.Equal(got, []int{42}) {
			t.Fatalf("single-item sort = %v, want [42]", got)
		}
		comparesBefore := compares
		desc.Set(true)
		if got := s.PeekSlice(); !slices.Equal(got, []int{42}) || compares != comparesBefore {
			t.Fatalf("stale desc triggered rebuild on n==1: got=%v compares=%d->%d", got, comparesBefore, compares)
		}

		// Replace to empty also releases deps cleanly via Replace(rc, nil).
		src.Replace(nil)
		if got := s.PeekSlice(); got != nil {
			t.Fatalf("empty sort = %v, want nil", got)
		}
		desc.Set(false)
		if compares != comparesBefore {
			t.Fatalf("stale desc triggered compare on empty SortList")
		}

		// Subsequent incremental insertions re-acquire desc dependency via Track.
		src.Splice(0, 0, 50, 10)
		if got := s.PeekSlice(); !slices.Equal(got, []int{10, 50}) {
			t.Fatalf("after reinsert = %v, want [10 50]", got)
		}
		desc.Set(true)
		if got := s.PeekSlice(); !slices.Equal(got, []int{50, 10}) {
			t.Fatalf("reacquired desc did not reverse sort: got %v, want [50 10]", got)
		}
	})

	t.Run("sort_pointer_payload_multi_dirty_and_splice_set", func(t *testing.T) {
		t.Parallel()
		type row struct {
			id    int
			score int
		}
		r1 := &row{id: 1, score: 10}
		r2 := &row{id: 2, score: 20}
		r3 := &row{id: 3, score: 30}
		r4 := &row{id: 4, score: 40}
		src := core.NewList(r1, r2, r3, r4)
		s := collections.NewSortList(src, func(_ core.ReadContext, a, b *row) int {
			return cmp.Compare(a.score, b.score)
		})
		mirror := s.PeekSlice()
		ver := s.Version(nil)

		// Mutate reference payloads in place across multiple dirty Set + Splice ops before pulling.
		r1.score = 100
		src.Set(0, r1)
		r4.score = 5
		src.Set(3, r4)
		r2.score = 50
		src.Set(1, r2)
		r2.score = 25
		src.Set(1, r2)
		r5 := &row{id: 5, score: 25}
		src.Splice(2, 0, r5)

		curVer := s.Version(nil)
		splices, gotVer, ok := s.SplicesSince(ver)
		if !ok || gotVer != curVer {
			t.Fatalf("pointer SortList SplicesSince failed: ok=%v gotVer=%d curVer=%d", ok, gotVer, curVer)
		}
		dirty := make([]bool, len(mirror))
		for _, sp := range splices {
			switch sp.Kind {
			case core.ListSpliceEdit:
				if sp.DeleteCount > 0 {
					mirror = slices.Delete(mirror, sp.Index, sp.Index+sp.DeleteCount)
					dirty = slices.Delete(dirty, sp.Index, sp.Index+sp.DeleteCount)
				}
				if sp.InsertCount > 0 {
					mirror = slices.Insert(mirror, sp.Index, make([]*row, sp.InsertCount)...)
					insDirty := make([]bool, sp.InsertCount)
					for i := range insDirty {
						insDirty[i] = true
					}
					dirty = slices.Insert(dirty, sp.Index, insDirty...)
				}
			case core.ListSpliceSet:
				dirty[sp.Index] = true
			}
		}
		got := s.PeekSlice()
		want := []*row{r4, r2, r5, r3, r1}
		if !slices.Equal(got, want) {
			t.Fatalf("pointer SortList order mismatch: got=%v want=%v", got, want)
		}
		if len(mirror) != len(got) {
			t.Fatalf("mirror len=%d != got len=%d", len(mirror), len(got))
		}
		for i := range mirror {
			if !dirty[i] && mirror[i] != got[i] {
				t.Fatalf("untouched pointer mirror[%d]=%p != got[%d]=%p", i, mirror[i], i, got[i])
			}
		}
	})

	t.Run("incremental_source_at_not_tracked_in_cond_tracker", func(t *testing.T) {
		t.Parallel()
		src := &atTrackedSource{
			ver:   core.NewState[uint64](1),
			atDep: core.NewState(0),
			items: []int{1, 2},
		}
		evals := 0
		f := collections.NewFilterList(src, func(_ core.ReadContext, _ int) bool {
			evals++
			return true
		})
		_ = f.Version(nil)

		// Perform one incremental insert so applyPending calls source.At outside Track.
		src.items = []int{1, 2, 3}
		src.splices = []core.ListSplice{{Kind: core.ListSpliceEdit, Index: 2, InsertCount: 1}}
		src.retVer = 2
		src.ver.Set(2)
		vInc := f.Version(nil)
		evalsAfterInc := evals

		// Mutating atDep must NOT advance condTracker and must NOT trigger rebuildFull.
		src.splices = nil
		src.atDep.Set(1)
		vAfter := f.Version(nil)
		if vAfter != vInc || evals != evalsAfterInc {
			t.Fatalf("source.At leaked into condTracker: v=%d->%d evals=%d->%d", vInc, vAfter, evalsAfterInc, evals)
		}
		if sp, cur, ok := f.SplicesSince(vInc); !ok || sp != nil || cur != vInc {
			t.Fatalf("expected incremental ring preserved, got ok=%v sp=%v cur=%d", ok, sp, cur)
		}
	})
}

type countingVersionList struct {
	inner    *core.List[int]
	verCalls int
}

func (s *countingVersionList) Len(rc core.ReadContext) int       { return s.inner.Len(rc) }
func (s *countingVersionList) At(rc core.ReadContext, i int) int { return s.inner.At(rc, i) }
func (s *countingVersionList) Version(rc core.ReadContext) uint64 {
	s.verCalls++
	return s.inner.Version(rc)
}
func (s *countingVersionList) SplicesSince(since uint64) ([]core.ListSplice, uint64, bool) {
	return s.inner.SplicesSince(since)
}
func (s *countingVersionList) PeekLen() int     { return s.inner.PeekLen() }
func (s *countingVersionList) PeekAt(i int) int { return s.inner.PeekAt(i) }
func (s *countingVersionList) PeekSlice() []int { return s.inner.PeekSlice() }

func TestR2ShrinkDropsStaleComputedWithoutPanic(t *testing.T) {
	t.Parallel()

	t.Run("filter_replace_nil_no_div0", func(t *testing.T) {
		t.Parallel()
		src := core.NewList(1, 2, 3)
		divisor := core.NewState(2)
		comp := core.NewComputed(func(rc core.ReadContext) int {
			return 10 / divisor.Get(rc)
		})
		f := collections.NewFilterList(src, func(rc core.ReadContext, v int) bool {
			return v < comp.Get(rc)
		})
		if got := f.PeekSlice(); !slices.Equal(got, []int{1, 2, 3}) {
			t.Fatalf("initial = %v", got)
		}
		src.Replace(nil)
		divisor.Set(0)
		if got := f.PeekSlice(); got != nil {
			t.Fatalf("after Replace(nil) + divisor=0 = %v, want nil", got)
		}
	})

	t.Run("sort_replace_nil_no_div0", func(t *testing.T) {
		t.Parallel()
		src := core.NewList(3, 1, 2)
		divisor := core.NewState(2)
		comp := core.NewComputed(func(rc core.ReadContext) int {
			return 10 / divisor.Get(rc)
		})
		s := collections.NewSortList(src, func(rc core.ReadContext, a, b int) int {
			_ = comp.Get(rc)
			return cmp.Compare(a, b)
		})
		if got := s.PeekSlice(); !slices.Equal(got, []int{1, 2, 3}) {
			t.Fatalf("initial = %v", got)
		}
		src.Replace(nil)
		divisor.Set(0)
		if got := s.PeekSlice(); got != nil {
			t.Fatalf("after Replace(nil) + divisor=0 = %v, want nil", got)
		}
	})

	t.Run("filter_splice_delete_all_matched_and_unmatched", func(t *testing.T) {
		t.Parallel()
		src := core.NewList(1, 2, 3)
		divisor := core.NewState(2)
		comp := core.NewComputed(func(rc core.ReadContext) int {
			return 10 / divisor.Get(rc)
		})
		f := collections.NewFilterList(src, func(rc core.ReadContext, v int) bool {
			return v < comp.Get(rc)
		})
		v0 := f.Version(nil)
		src.Splice(0, 3)
		divisor.Set(0)
		if got := f.PeekSlice(); got != nil {
			t.Fatalf("after Splice delete all = %v, want nil", got)
		}
		sp, cur, ok := f.SplicesSince(v0)
		if !ok || len(sp) != 3 || cur != v0+3 {
			t.Fatalf("expected 3 delete splices preserved, got ok=%v len=%d cur=%d", ok, len(sp), cur)
		}

		// All-unmatched delete-to-empty must NOT advance outVer while still dropping comp.
		src2 := core.NewList(1, 2, 3)
		div2 := core.NewState(2)
		comp2Calls := 0
		comp2 := core.NewComputed(func(rc core.ReadContext) int {
			comp2Calls++
			return 10 / div2.Get(rc)
		})
		f2 := collections.NewFilterList(src2, func(rc core.ReadContext, v int) bool {
			return comp2.Get(rc) > 0 && v > 100
		})
		vInit := f2.Version(nil)
		if comp2Calls != 1 {
			t.Fatalf("expected comp2Calls=1 after initial sync, got %d", comp2Calls)
		}
		src2.Splice(0, 3)
		div2.Set(0)
		if got := f2.PeekSlice(); got != nil {
			t.Fatalf("unmatched delete all = %v, want nil", got)
		}
		if f2.Version(nil) != vInit {
			t.Fatalf("unmatched delete all advanced outVer: %d -> %d", vInit, f2.Version(nil))
		}
		// Further divisor changes must remain ignored.
		div2.Set(5)
		if got := f2.PeekLen(); got != 0 || f2.Version(nil) != vInit {
			t.Fatalf("stale comp remained subscribed after unmatched delete all")
		}
		if comp2Calls != 1 {
			t.Fatalf("expected comp2Calls to stay 1 after dropping comp2, got %d", comp2Calls)
		}
	})

	t.Run("sort_splice_shrink_to_one_and_set_no_div0", func(t *testing.T) {
		t.Parallel()
		src := core.NewList(30, 10, 20)
		divisor := core.NewState(2)
		comp := core.NewComputed(func(rc core.ReadContext) int {
			return 10 / divisor.Get(rc)
		})
		s := collections.NewSortList(src, func(rc core.ReadContext, a, b int) int {
			_ = comp.Get(rc)
			return cmp.Compare(a, b)
		})
		v0 := s.Version(nil)
		src.Splice(0, 2)
		divisor.Set(0)
		if got := s.PeekSlice(); !slices.Equal(got, []int{20}) {
			t.Fatalf("shrink to one = %v, want [20]", got)
		}
		sp, cur, ok := s.SplicesSince(v0)
		if !ok || len(sp) != 2 || cur != v0+2 {
			t.Fatalf("expected 2 delete splices on shrink to 1, got ok=%v len=%d cur=%d", ok, len(sp), cur)
		}

		// Variant: shrink to 1 and Set that single surviving item in the same batch.
		src2 := core.NewList(30, 10, 20)
		div2 := core.NewState(2)
		comp2 := core.NewComputed(func(rc core.ReadContext) int {
			return 10 / div2.Get(rc)
		})
		s2 := collections.NewSortList(src2, func(rc core.ReadContext, a, b int) int {
			_ = comp2.Get(rc)
			return cmp.Compare(a, b)
		})
		vInit := s2.Version(nil)
		src2.Splice(0, 2)
		src2.Set(0, 99)
		div2.Set(0)
		if got := s2.PeekSlice(); !slices.Equal(got, []int{99}) {
			t.Fatalf("shrink+set to one = %v, want [99]", got)
		}
		sp2, cur2, ok2 := s2.SplicesSince(vInit)
		if !ok2 || len(sp2) != 4 || cur2 != vInit+4 {
			t.Fatalf("expected exact incremental splices (2 del + 1 dirty del + 1 insert), got ok=%v sp=%+v cur=%d", ok2, sp2, cur2)
		}
	})

	t.Run("need_full_rebuild_replace_nil_no_div0", func(t *testing.T) {
		t.Parallel()
		for _, isSort := range []bool{false, true} {
			src := core.NewList(1, 2, 3)
			divisor := core.NewState(2)
			comp := core.NewComputed(func(rc core.ReadContext) int {
				return 10 / divisor.Get(rc)
			})
			boom := false
			if !isSort {
				f := collections.NewFilterList(src, func(rc core.ReadContext, v int) bool {
					if boom && v == 99 {
						panic("filter inc boom")
					}
					return v < comp.Get(rc)
				})
				_ = f.PeekSlice()
				boom = true
				src.Splice(3, 0, 99)
				assertPanics(t, "filter inc boom", func() { _ = f.PeekLen() })
				boom = false
				src.Replace(nil)
				divisor.Set(0)
				if got := f.PeekSlice(); got != nil {
					t.Fatalf("filter recovery Replace(nil) = %v, want nil", got)
				}
				continue
			}
			s := collections.NewSortList(src, func(rc core.ReadContext, a, b int) int {
				if boom && (a == 99 || b == 99) {
					panic("sort inc boom")
				}
				_ = comp.Get(rc)
				return cmp.Compare(a, b)
			})
			_ = s.PeekSlice()
			boom = true
			src.Set(0, 99)
			assertPanics(t, "sort inc boom", func() { _ = s.PeekLen() })
			boom = false
			src.Replace(nil)
			divisor.Set(0)
			if got := s.PeekSlice(); got != nil {
				t.Fatalf("sort recovery Replace(nil) = %v, want nil", got)
			}
		}
	})
}

func TestR2WriteAfterReadNoStaleNoExtraRecompute(t *testing.T) {
	t.Parallel()
	checkPath := func(t *testing.T, name string, setup func(src *countingVersionList, flag *core.State[int], cond *core.State[int], armed *bool, boom *bool, f *collections.FilterList[int])) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := &countingVersionList{inner: core.NewList(1, 2)}
			flag := core.NewState(0)
			cond := core.NewState(0)
			armed := false
			boom := false
			f := collections.NewFilterList(src, func(rc core.ReadContext, v int) bool {
				_ = cond.Get(rc)
				if boom && v == 99 {
					panic("stage needFullRebuild")
				}
				if armed && v == 1 {
					if flag.Get(rc) == 0 {
						flag.Set(1)
						return true
					}
					return false
				}
				return true
			})
			setup(src, flag, cond, &armed, &boom, f)
			if got := f.PeekSlice(); !slices.Equal(got, []int{1, 2}) {
				t.Fatalf("first read after write-after-read = %v, want [1 2]", got)
			}
			if got := f.PeekSlice(); !slices.Equal(got, []int{2}) {
				t.Fatalf("second read must converge via Replace newDrifted: got %v, want [2]", got)
			}
			callsBefore := src.verCalls
			if got := f.PeekSlice(); !slices.Equal(got, []int{2}) {
				t.Fatalf("third read = %v, want [2]", got)
			}
			if src.verCalls != callsBefore {
				t.Fatalf("third read triggered redundant recompute: verCalls %d -> %d", callsBefore, src.verCalls)
			}
		})
	}

	checkPath(t, "cold_start", func(_ *countingVersionList, _ *core.State[int], _ *core.State[int], armed *bool, _ *bool, _ *collections.FilterList[int]) {
		*armed = true
	})
	checkPath(t, "cond_ver_changed", func(_ *countingVersionList, _ *core.State[int], cond *core.State[int], armed *bool, _ *bool, f *collections.FilterList[int]) {
		_ = f.PeekSlice()
		*armed = true
		cond.Set(1)
	})
	checkPath(t, "source_replace", func(src *countingVersionList, _ *core.State[int], _ *core.State[int], armed *bool, _ *bool, f *collections.FilterList[int]) {
		src.inner.Replace(nil)
		_ = f.PeekSlice()
		*armed = true
		src.inner.Replace([]int{1, 2})
	})
	checkPath(t, "need_full_rebuild_recovery", func(src *countingVersionList, _ *core.State[int], _ *core.State[int], armed *bool, boom *bool, f *collections.FilterList[int]) {
		src.inner.Replace([]int{2, 3})
		_ = f.PeekSlice()
		*boom = true
		src.inner.Splice(2, 0, 99)
		assertPanics(t, "stage needFullRebuild", func() { _ = f.PeekLen() })
		*boom = false
		*armed = true
		src.inner.Replace([]int{1, 2})
	})

	t.Run("pure_readonly_replace_zero_extra_recompute", func(t *testing.T) {
		t.Parallel()
		src := &countingVersionList{inner: core.NewList(1, 2)}
		minVal := core.NewState(0)
		f := collections.NewFilterList(src, func(rc core.ReadContext, v int) bool {
			return v >= minVal.Get(rc)
		})
		_ = f.PeekSlice()
		src.inner.Replace([]int{3, 4})
		if got := f.PeekSlice(); !slices.Equal(got, []int{3, 4}) {
			t.Fatalf("after Replace = %v, want [3 4]", got)
		}
		callsBefore := src.verCalls
		if got := f.PeekSlice(); !slices.Equal(got, []int{3, 4}) {
			t.Fatalf("steady read = %v, want [3 4]", got)
		}
		if src.verCalls != callsBefore {
			t.Fatalf("pure readonly Replace caused extra recompute: verCalls %d -> %d", callsBefore, src.verCalls)
		}
	})
}

func TestR2RebuildPanicPreservationFilterReplaceAndPointerDelete(t *testing.T) {
	t.Parallel()

	t.Run("initialized_rebuild_panic_preserves_old_state", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			replace bool
		}{
			{name: "cond_change", replace: false},
			{name: "source_replace", replace: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				srcF := core.NewList(1, 2, 3)
				condF := core.NewState(0)
				boomF := false
				f := collections.NewFilterList(srcF, func(rc core.ReadContext, v int) bool {
					if boomF {
						panic("filter rebuild boom")
					}
					return v >= condF.Get(rc)
				})
				v0 := f.Version(nil)
				if got := f.PeekSlice(); !slices.Equal(got, []int{1, 2, 3}) {
					t.Fatalf("initial filter = %v", got)
				}
				boomF = true
				if tc.replace {
					srcF.Replace([]int{10, 20})
				} else {
					condF.Set(2)
				}
				assertPanics(t, "filter rebuild panic", func() { _ = f.PeekLen() })
				// Because rebuildFull performs zero writes before callbacks succeed, SplicesSince stays intact.
				if sp, cur, ok := f.SplicesSince(v0); !ok || sp != nil || cur != v0 {
					t.Fatalf("filter SplicesSince corrupted by rebuild panic: ok=%v sp=%v cur=%d", ok, sp, cur)
				}
				boomF = false
				wantF := []int{2, 3}
				if tc.replace {
					wantF = []int{10, 20}
				}
				if got := f.PeekSlice(); !slices.Equal(got, wantF) {
					t.Fatalf("filter recovery = %v, want %v", got, wantF)
				}

				srcS := core.NewList(30, 10, 20)
				descS := core.NewState(false)
				boomS := false
				s := collections.NewSortList(srcS, func(rc core.ReadContext, a, b int) int {
					if boomS {
						panic("sort rebuild boom")
					}
					d := cmp.Compare(a, b)
					if descS.Get(rc) {
						return -d
					}
					return d
				})
				vs0 := s.Version(nil)
				if got := s.PeekSlice(); !slices.Equal(got, []int{10, 20, 30}) {
					t.Fatalf("initial sort = %v", got)
				}
				boomS = true
				if tc.replace {
					srcS.Replace([]int{5, 1})
				} else {
					descS.Set(true)
				}
				assertPanics(t, "sort rebuild panic", func() { _ = s.PeekLen() })
				if sp, cur, ok := s.SplicesSince(vs0); !ok || sp != nil || cur != vs0 {
					t.Fatalf("sort SplicesSince corrupted by rebuild panic: ok=%v sp=%v cur=%d", ok, sp, cur)
				}
				boomS = false
				wantS := []int{30, 20, 10}
				if tc.replace {
					wantS = []int{1, 5}
				}
				if got := s.PeekSlice(); !slices.Equal(got, wantS) {
					t.Fatalf("sort recovery = %v, want %v", got, wantS)
				}
			})
		}
	})

	t.Run("filter_replace_nil_releases_and_reacquires_cond", func(t *testing.T) {
		t.Parallel()
		src := core.NewList(1, 2, 3)
		minVal := core.NewState(2)
		evals := 0
		f := collections.NewFilterList(src, func(rc core.ReadContext, v int) bool {
			evals++
			return v >= minVal.Get(rc)
		})
		if got := f.PeekSlice(); !slices.Equal(got, []int{2, 3}) {
			t.Fatalf("initial filter = %v", got)
		}
		src.Replace(nil)
		if got := f.PeekSlice(); got != nil {
			t.Fatalf("empty filter = %v, want nil", got)
		}
		evalsBefore := evals
		minVal.Set(10)
		if got := f.PeekSlice(); got != nil || evals != evalsBefore {
			t.Fatalf("stale minVal triggered eval on empty FilterList: evals %d -> %d", evalsBefore, evals)
		}
		src.Splice(0, 0, 5, 15)
		if got := f.PeekSlice(); !slices.Equal(got, []int{15}) {
			t.Fatalf("after reinsert = %v, want [15]", got)
		}
		minVal.Set(1)
		if got := f.PeekSlice(); !slices.Equal(got, []int{5, 15}) {
			t.Fatalf("reacquired minVal did not update filter: got %v, want [5 15]", got)
		}
	})

	t.Run("sort_pointer_payload_set_then_delete", func(t *testing.T) {
		t.Parallel()
		type row struct {
			id    int
			score int
		}
		r1 := &row{id: 1, score: 10}
		r2 := &row{id: 2, score: 20}
		r3 := &row{id: 3, score: 30}
		r4 := &row{id: 4, score: 40}
		src := core.NewList(r1, r2, r3, r4)
		s := collections.NewSortList(src, func(_ core.ReadContext, a, b *row) int {
			return cmp.Compare(a.score, b.score)
		})
		_ = s.PeekSlice()

		// Mutate payloads in place, Set r2 then delete r2 in the same batch.
		r1.score = 100
		src.Set(0, r1)
		r2.score = 1
		src.Set(1, r2)
		src.Splice(1, 1) // remove r2 after marking dirty
		r4.score = 5
		src.Set(2, r4) // index shifted after deleting r2

		got := s.PeekSlice()
		want := []*row{r4, r3, r1}
		if !slices.Equal(got, want) {
			t.Fatalf("pointer SortList after set+delete = %v, want %v", got, want)
		}
	})
}

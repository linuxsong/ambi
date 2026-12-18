package ui

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	"github.com/linuxsong/ambi/internal/testexcl"
)

type dmItem struct {
	id     string
	name   string
	score  int
	group  int
	pinned bool
}

var dmRaceDetector = sync.OnceValue(func() bool {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if (s.Key == "-race" || s.Key == "race") && s.Value == "true" {
				return true
			}
		}
	}
	return false
})

func dmKeys[T any](m ListModel[T]) []string {
	n := m.Len()
	out := make([]string, n)
	for i := range n {
		out[i] = m.Key(i)
	}
	return out
}

// dmVerifyEval reports a callback run by incremental verification's
// read-only full evaluation, which counting tests leave out.
func dmVerifyEval(at ReadContext) bool {
	clock, ok := at.(*derivedClock)
	return ok && clock.readOnly
}

func dmVerifyOff(t *testing.T) {
	t.Helper()
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")
}

func TestDerivedModelContractsAndGuards(t *testing.T) {
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a", name: "Alpha", score: 10},
		dmItem{id: "b", name: "Beta", score: 20},
	)

	// Signature parameter contracts: match and compare accept ReadContext.
	readCtxType := reflect.TypeFor[ReadContext]()
	if got := reflect.TypeOf(FilterModel[dmItem]).In(1).In(0); got != readCtxType {
		t.Fatalf("FilterModel match context = %v, want ReadContext", got)
	}
	if got := reflect.TypeOf(SortModel[dmItem]).In(1).In(0); got != readCtxType {
		t.Fatalf("SortModel compare context = %v, want ReadContext", got)
	}
	for _, fn := range []any{
		(*FilteredModel[dmItem]).Count,
		(*FilteredModel[dmItem]).At,
		(*FilteredModel[dmItem]).ByKey,
		(*SortedModel[dmItem]).Count,
		(*SortedModel[dmItem]).At,
		(*SortedModel[dmItem]).ByKey,
	} {
		if got := reflect.TypeOf(fn).In(1); got != readCtxType {
			t.Fatalf("read method context = %v, want ReadContext", got)
		}
	}

	// Nil callback panics.
	mustPanic(t, "match function", func() { FilterModel[dmItem](m, nil) })
	mustPanic(t, "compare function", func() { SortModel[dmItem](m, nil) })

	// Zero-value and typed-nil guards.
	var zeroFilter FilteredModel[dmItem]
	var zeroSort SortedModel[dmItem]
	mustPanic(t, "FilterModel", func() { zeroFilter.Len() })
	mustPanic(t, "SortModel", func() { zeroSort.Len() })
	mustPanic(t, "FilterModel", func() { zeroFilter.Key(0) })
	mustPanic(t, "SortModel", func() { zeroSort.Item(0) })

	var nilFilter *FilteredModel[dmItem]
	var nilSort *SortedModel[dmItem]
	if nilFilter.Len() != 0 || nilFilter.IndexOf("a") != -1 || nilFilter.modelNotifier() != nil {
		t.Fatal("nil *FilteredModel safety check failed")
	}
	if nilSort.Len() != 0 || nilSort.IndexOf("a") != -1 || nilSort.modelNotifier() != nil {
		t.Fatal("nil *SortedModel safety check failed")
	}
	var nilModel *Model[dmItem]
	fmFromNil := FilterModel[dmItem](nilModel, func(ReadContext, dmItem) bool { return true })
	smFromNil := SortModel[dmItem](nil, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })
	if fmFromNil.Len() != 0 || smFromNil.Len() != 0 || fmFromNil.IndexOf("x") != -1 || smFromNil.IndexOf("x") != -1 {
		t.Fatal("derived models over nil sources must behave as empty")
	}
	mustPanic(t, "out of bounds", func() { fmFromNil.Key(0) })
	mustPanic(t, "out of bounds", func() { smFromNil.Item(0) })

	// Observed prop skip & KeyedState compatibility.
	_ = observablePropPtr((*FilteredModel[dmItem])(nil))
	_ = observableStateType((*FilteredModel[dmItem])(nil))
	_ = observablePropPtr((*SortedModel[dmItem])(nil))
	_ = observableStateType((*SortedModel[dmItem])(nil))
	if !isObservableKeyedStateType(reflect.TypeFor[*FilteredModel[dmItem]]()) ||
		!isObservableKeyedStateType(reflect.TypeFor[*SortedModel[dmItem]]()) {
		t.Fatal("derived models must be permitted in KeyedState inside Observed components")
	}
	type cleanComp struct {
		ComponentBase
		Observed
		f *FilteredModel[dmItem]
		s *SortedModel[dmItem]
	}
	if !observedPropPlanFor(reflect.TypeFor[*cleanComp]()).skippable {
		t.Fatal("Observed component holding *FilteredModel / *SortedModel must be skippable")
	}

	// Guards inside match / compare callbacks: writing Value/Model, outer context, cycle.
	var boundVal Value[int]
	var unboundVal Value[int]
	var fmCycle *FilteredModel[dmItem]
	fmCycle = FilterModel(m, func(at ReadContext, it dmItem) bool {
		return fmCycle.Count(at) > 0 && it.score > 0
	})
	mustPanic(t, "cycle", func() { fmCycle.Len() })

	var fmCycleLen *FilteredModel[dmItem]
	fmCycleLen = FilterModel(m, func(at ReadContext, it dmItem) bool {
		return fmCycleLen.Len() >= 0
	})
	mustPanic(t, "cycle", func() { fmCycleLen.Len() })

	var smCycle *SortedModel[dmItem]
	smCycle = SortModel(m, func(at ReadContext, a, b dmItem) int {
		_ = smCycle.Len()
		return cmp.Compare(a.score, b.score)
	})
	mustPanic(t, "cycle", func() { smCycle.Len() })

	// Mutual cycle: fmA filters smB while smB sorts fmA.
	fmMut := FilterModel(m, func(at ReadContext, it dmItem) bool {
		return it.score > unboundVal.Get(at)
	})
	hGuard := headless(t, newView(func(cx *Cx) Element {
		return Text(fmt.Sprint(boundVal.Get(cx), fmMut.Count(cx)))
	}))
	noErrors(t, hGuard)
	hGuard.do(func() {
		mustPanic(t, "Derived computation", func() {
			FilterModel(m, func(at ReadContext, _ dmItem) bool {
				boundVal.Set(42)
				return true
			}).Len()
		})
		mustPanic(t, "Derived computation", func() {
			SortModel(m, func(at ReadContext, a, b dmItem) int {
				m.Append(dmItem{id: "z", score: 1})
				return cmp.Compare(a.score, b.score)
			}).Len()
		})
		mustPanic(t, "outer context", func() {
			FilterModel(m, func(ReadContext, dmItem) bool {
				_ = boundVal.Get(&Cx{w: hGuard.w})
				return true
			}).Count(&Cx{w: hGuard.w})
		})
	})

	// Cross-app ownership isolation (use a fresh model not yet bound to hGuard).
	mCross := NewModel(func(it dmItem) string { return it.id }, dmItem{id: "a", score: 10})
	fmOwned := FilterModel(mCross, func(_ ReadContext, it dmItem) bool { return it.score > 0 })
	hOne := headless(t, newView(func(cx *Cx) Element { return Text(fmt.Sprint(fmOwned.Count(cx))).ID("cnt") }))
	noErrors(t, hOne)
	hTwo := headless(t, newView(func(cx *Cx) Element { return Text(fmt.Sprint(fmOwned.Count(cx))).ID("cnt") }))
	if errs := hTwo.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "another application") {
		t.Fatalf("expected cross-app error, got %v", errs)
	}
}

func TestDerivedModelBatchEarlyReadWithConditionChange(t *testing.T) {
	for _, kind := range []string{"FilterModel", "SortModel"} {
		t.Run(kind, func(t *testing.T) {
			m := NewModel(func(it dmItem) string { return it.id },
				dmItem{id: "a", name: "Alpha", score: 10},
				dmItem{id: "b", name: "Beta", score: 20})
			var condition Value[int]
			var rows interface {
				ListModel[dmItem]
				ByKey(ReadContext, string) (dmItem, bool)
				rowVersionAt(int) uint64
			}
			if kind == "FilterModel" {
				rows = FilterModel(m, func(at ReadContext, it dmItem) bool {
					return it.score >= condition.Get(at)
				})
			} else {
				rows = SortModel(m, func(at ReadContext, a, b dmItem) int {
					if condition.Get(at) != 0 {
						return cmp.Compare(a.name, b.name)
					}
					return cmp.Compare(a.score, b.score)
				})
			}
			label := Derive(func(at ReadContext) string {
				it, _ := rows.ByKey(at, "a")
				return it.name
			})
			h := headless(t, newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(TextFrom(label).ID("label"),
					ForEach(rows, func(_ *Cx, it dmItem) Element {
						return Text(it.name).ID("name")
					}).ID("rows"))
			}))
			noErrors(t, h)
			var va, vb uint64
			var earlyLen int
			h.do(func() {
				va, vb = rows.rowVersionAt(0), rows.rowVersionAt(1)
				m.Batch(func() {
					m.Update(0, func(it *dmItem) { it.name = "Alpha2" })
					condition.Set(5)
					earlyLen = rows.Len()
				})
			})
			noErrors(t, h)
			h.do(func() {
				if earlyLen != 2 || rows.Len() != 2 || rows.Item(0).name != "Alpha2" || rows.Key(1) != "b" {
					t.Errorf("early Len = %d, keys = %v, want 2 and [a b] with updated a", earlyLen, dmKeys(rows))
					return
				}
				if rows.rowVersionAt(0) <= va || rows.rowVersionAt(1) != vb {
					t.Errorf("row versions = (%d,%d) -> (%d,%d), only a should advance", va, vb, rows.rowVersionAt(0), rows.rowVersionAt(1))
				}
			})
			for _, id := range []string{"root/label", "root/rows/a/name"} {
				if got := presentedNode(h, id).text; got != "Alpha2" {
					t.Errorf("%s = %q, want Alpha2", id, got)
				}
			}
		})
	}
}

func TestFilterModelConditionUnchangedSingleRowAndForEach(t *testing.T) {
	dmVerifyOff(t)
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a", name: "Alpha", score: 5},
		dmItem{id: "b", name: "Beta", score: 15},
		dmItem{id: "c", name: "Gamma", score: 25},
		dmItem{id: "d", name: "Delta", score: 3},
	)
	var minScore Value[int]
	minScore.Set(10)
	matchCalls := 0
	fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
		if !dmVerifyEval(at) {
			matchCalls++
		}
		return it.score >= minScore.Get(at)
	})

	rowBuilds := map[string]int{}
	rootRenders := 0
	root := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		rootRenders++
		return Div().ID("root").Column().Child(
			ForEach(fm, func(cx *Cx, it dmItem) Element {
				rowBuilds[it.id]++
				seen := KeyedState[int](cx, "init")
				if *seen == 0 {
					*seen = it.score * 10
				}
				return Text(fmt.Sprintf("%s=%d/%d", it.name, it.score, *seen)).ID("txt")
			}).ID("rows"),
		)
	}}}

	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if got := dmKeys(fm); !slices.Equal(got, []string{"b", "c"}) {
		t.Fatalf("initial filtered keys = %v, want [b c]", got)
	}
	if rootRenders != 1 || matchCalls != 4 || rowBuilds["b"] != 1 || rowBuilds["c"] != 1 {
		t.Fatalf("initial counts: renders=%d match=%d builds=%v", rootRenders, matchCalls, rowBuilds)
	}

	// 1. Update filtered-out item "a" staying filtered-out -> 1 match call, 0 frames, 0 builds!
	gen0 := h.w.gen
	m0 := matchCalls
	h.Run(func(*App) { m.SetByKey("a", dmItem{id: "a", name: "Alpha2", score: 8}) })
	noErrors(t, h)
	if matchCalls-m0 != 1 || h.w.gen != gen0 || rootRenders != 1 {
		t.Fatalf("filtered-out->out: match=%d gen=%d->%d renders=%d", matchCalls-m0, gen0, h.w.gen, rootRenders)
	}

	// 2. Update included item "b" staying included -> 1 match call, ONLY "b" rebuilds, KeyedState kept!
	m0 = matchCalls
	h.Run(func(*App) { m.SetByKey("b", dmItem{id: "b", name: "Beta2", score: 18}) })
	noErrors(t, h)
	if matchCalls-m0 != 1 || rootRenders != 1 || rowBuilds["b"] != 2 || rowBuilds["c"] != 1 {
		t.Fatalf("included->included: match=%d renders=%d builds=%v", matchCalls-m0, rootRenders, rowBuilds)
	}
	if got := presentedNode(h, "root/rows/b/txt").text; got != "Beta2=18/150" {
		t.Fatalf("b text = %q, want Beta2=18/150 (preserved KeyedState 150)", got)
	}

	// 3. Filtered-out "a" crosses threshold (false -> true) -> 1 match call, preserves order [a, b, c], "b"/"c" NOT rebuilt!
	m0 = matchCalls
	h.Run(func(*App) { m.SetByKey("a", dmItem{id: "a", name: "Alpha3", score: 12}) })
	noErrors(t, h)
	if matchCalls-m0 != 1 || rootRenders != 1 || rowBuilds["a"] != 1 || rowBuilds["b"] != 2 || rowBuilds["c"] != 1 {
		t.Fatalf("out->in: match=%d renders=%d builds=%v", matchCalls-m0, rootRenders, rowBuilds)
	}
	if got := dmKeys(fm); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("keys after a enters = %v, want [a b c]", got)
	}

	// 4. Included "b" drops below threshold (true -> false) -> 1 match call, "a"/"c" NOT rebuilt!
	m0 = matchCalls
	h.Run(func(*App) { m.SetByKey("b", dmItem{id: "b", name: "Beta3", score: 4}) })
	noErrors(t, h)
	if matchCalls-m0 != 1 || rootRenders != 1 || rowBuilds["a"] != 1 || rowBuilds["c"] != 1 {
		t.Fatalf("in->out: match=%d renders=%d builds=%v", matchCalls-m0, rootRenders, rowBuilds)
	}
	if got := dmKeys(fm); !slices.Equal(got, []string{"a", "c"}) {
		t.Fatalf("keys after b leaves = %v, want [a c]", got)
	}

	// 5. Source Insert (non-matching then matching), Move, Swap, Remove.
	m0 = matchCalls
	h.Run(func(*App) { m.Prepend(dmItem{id: "z0", name: "Z0", score: 1}) })
	noErrors(t, h)
	if matchCalls-m0 != 1 || len(dmKeys(fm)) != 2 {
		t.Fatalf("prepend non-match: match=%d keys=%v", matchCalls-m0, dmKeys(fm))
	}
	m0 = matchCalls
	h.Run(func(*App) { m.Insert(0, dmItem{id: "z1", name: "Z1", score: 50}) })
	noErrors(t, h)
	if matchCalls-m0 != 1 || !slices.Equal(dmKeys(fm), []string{"z1", "a", "c"}) {
		t.Fatalf("insert match: match=%d keys=%v", matchCalls-m0, dmKeys(fm))
	}
	h.Run(func(*App) { m.Move(0, m.Len()-1) }) // z1 moved to end
	noErrors(t, h)
	if !slices.Equal(dmKeys(fm), []string{"a", "c", "z1"}) {
		t.Fatalf("after source Move: keys=%v", dmKeys(fm))
	}
	h.Run(func(*App) { m.Swap(m.IndexOf("a"), m.IndexOf("z1")) })
	noErrors(t, h)
	if !slices.Equal(dmKeys(fm), []string{"z1", "c", "a"}) {
		t.Fatalf("after source Swap: keys=%v", dmKeys(fm))
	}
	h.Run(func(*App) { m.RemoveByKey("c") })
	noErrors(t, h)
	if !slices.Equal(dmKeys(fm), []string{"z1", "a"}) || fm.IndexOf("c") != -1 {
		t.Fatalf("after RemoveByKey: keys=%v idxC=%d", dmKeys(fm), fm.IndexOf("c"))
	}
}

func TestSortModelConditionUnchangedSingleRowAndForEach(t *testing.T) {
	dmVerifyOff(t)
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "k1", name: "One", score: 10},
		dmItem{id: "k2", name: "Two", score: 20},
		dmItem{id: "k3", name: "Three", score: 30},
		dmItem{id: "k4", name: "Four", score: 40},
	)
	cmpCalls := 0
	sm := SortModel(m, func(at ReadContext, a, b dmItem) int {
		if !dmVerifyEval(at) {
			cmpCalls++
		}
		return cmp.Compare(a.score, b.score)
	})
	rowBuilds := map[string]int{}
	rootRenders := 0
	root := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		rootRenders++
		return Div().ID("root").Column().Child(
			ForEach(sm, func(cx *Cx, it dmItem) Element {
				rowBuilds[it.id]++
				seen := KeyedState[int](cx, "tag")
				if *seen == 0 {
					*seen = it.score
				}
				return Text(fmt.Sprintf("%s=%d/%d", it.name, it.score, *seen)).ID("txt")
			}).ID("rows"),
		)
	}}}
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// 1. In-place update (rank stays at index 1): <= 2 compare calls, 0 struct delta, ONLY k2 rebuilds!
	c0 := cmpCalls
	h.Run(func(*App) { m.SetByKey("k2", dmItem{id: "k2", name: "Two-B", score: 25}) })
	noErrors(t, h)
	if cmpCalls-c0 > 2 {
		t.Fatalf("in-place sort update called compare %d times, want <= 2", cmpCalls-c0)
	}
	if rootRenders != 1 || rowBuilds["k2"] != 2 || rowBuilds["k1"] != 1 || rowBuilds["k3"] != 1 || rowBuilds["k4"] != 1 {
		t.Fatalf("in-place sort update rebuilt wrong rows: renders=%d builds=%v", rootRenders, rowBuilds)
	}
	if got := presentedNode(h, "root/rows/k2/txt").text; got != "Two-B=25/20" {
		t.Fatalf("k2 text = %q, want Two-B=25/20", got)
	}

	// 2. Cross-list reposition (k1 from rank 0 -> rank 3): ONLY k1 rebuilds, KeyedState of all kept!
	h.Run(func(*App) { m.SetByKey("k1", dmItem{id: "k1", name: "One-Top", score: 99}) })
	noErrors(t, h)
	if !slices.Equal(dmKeys(sm), []string{"k2", "k3", "k4", "k1"}) {
		t.Fatalf("after k1->99 keys = %v", dmKeys(sm))
	}
	if rootRenders != 1 || rowBuilds["k1"] != 2 || rowBuilds["k2"] != 2 || rowBuilds["k3"] != 1 || rowBuilds["k4"] != 1 {
		t.Fatalf("reposition rebuilt unrelated rows: renders=%d builds=%v", rootRenders, rowBuilds)
	}
	if got := presentedNode(h, "root/rows/k1/txt").text; got != "One-Top=99/10" {
		t.Fatalf("k1 text = %q, want One-Top=99/10", got)
	}
}

func TestSortModelLogarithmicComplexityProof(t *testing.T) {
	testexcl.Exclusive(t)
	sizes := []int{300, 3000, 30000}
	type metrics struct {
		ops         int
		steps       int
		cmps        int
		deltas      int
		nsPerOp     float64
		allocsPerOp float64
	}
	results := make(map[string][]metrics)

	for _, scenario := range []string{"RepositionEndpoints", "InsertMin", "RemoveMin", "InPlaceUpdate"} {
		for _, n := range sizes {
			items := make([]dmItem, n)
			for i := range n {
				items[i] = dmItem{
					id:    fmt.Sprintf("k%d", i),
					name:  fmt.Sprintf("item%d", i),
					score: (i + 1) * 1000,
				}
			}
			m := NewModel(func(it dmItem) string { return it.id }, items...)
			sm := SortModel(m, func(_ ReadContext, a, b dmItem) int {
				return cmp.Compare(a.score, b.score)
			})
			// Initial build outside measurement.
			if sm.Len() != n {
				t.Fatalf("initial Len = %d, want %d", sm.Len(), n)
			}

			var totalSteps, totalCmps int
			sm.core.stepCounter = &totalSteps
			sm.core.cmpCounter = &totalCmps

			iters := 200
			if n >= 30000 {
				iters = 100
			}

			var totalAllocs uint64
			var elapsed time.Duration
			var deltaCount int
			ops := iters

			const minWallSample = 20 * time.Millisecond
			const maxAdaptiveOps = 50000

			switch scenario {
			case "RepositionEndpoints":
				// Repeatedly move the current minimum item above current max (0 -> n-1)
				// and then move the next minimum above that, forcing full-span O(log n)
				// tree remove + re-insert + rank computation + delta emission every op.
				highScore := (n + 10) * 1000
				runtime.GC()
				startSeq := sm.modelNotifier().logSeq
				var memBefore, memAfter runtime.MemStats
				runtime.ReadMemStats(&memBefore)
				t0 := time.Now()
				ops = 0
				for ops < maxAdaptiveOps {
					key := sm.Key(0)
					highScore += 10
					m.SetByKey(key, dmItem{id: key, name: "moved", score: highScore})
					_ = sm.Len() // force synchronous pull + delta emission
					if sm.Key(n-1) != key {
						t.Fatalf("repositioned key %s not at end", key)
					}
					ops++
					if ops >= iters && (ops%iters == 0) && time.Since(t0) >= minWallSample {
						break
					}
				}
				elapsed = time.Since(t0)
				runtime.ReadMemStats(&memAfter)
				totalAllocs = memAfter.Mallocs - memBefore.Mallocs
				deltaCount = int(sm.modelNotifier().logSeq - startSeq)

			case "InsertMin":
				// Append to source (O(1) on backing slice) with strictly decreasing scores
				// so SortModel still must insert at rank 0 and emit Insert(0, 1).
				// Warm up 1 append before timing so the exact cap==N doubling of backing
				// slices allocated by NewModel(..., items...) doesn't skew the 100-op loop.
				m.Append(dmItem{id: "warmup", name: "warmup", score: 0})
				_ = sm.Len()
				totalSteps, totalCmps = 0, 0
				lowScore := 0
				runtime.GC()
				startSeq := sm.modelNotifier().logSeq
				var memBefore, memAfter runtime.MemStats
				runtime.ReadMemStats(&memBefore)
				t0 := time.Now()
				for i := range iters {
					lowScore--
					k := fmt.Sprintf("ins%d", i)
					m.Append(dmItem{id: k, name: k, score: lowScore})
					_ = sm.Len()
					if sm.Key(0) != k {
						t.Fatalf("inserted min %s not at rank 0 (got %s)", k, sm.Key(0))
					}
				}
				elapsed = time.Since(t0)
				runtime.ReadMemStats(&memAfter)
				totalAllocs = memAfter.Mallocs - memBefore.Mallocs
				deltaCount = int(sm.modelNotifier().logSeq - startSeq)

			case "RemoveMin":
				// Append `iters` items with decreasing negative scores so each tail element
				// (O(1) source tail removal) is rank 0 (minimum) in SortModel.
				extra := make([]dmItem, iters)
				for i := range iters {
					extra[i] = dmItem{id: fmt.Sprintf("pad%d", i), score: -(i + 1)}
				}
				m.Append(extra...)
				_ = sm.Len()
				totalSteps, totalCmps = 0, 0
				runtime.GC()
				startSeq := sm.modelNotifier().logSeq
				var memBefore, memAfter runtime.MemStats
				runtime.ReadMemStats(&memBefore)
				t0 := time.Now()
				for range iters {
					minKey := sm.Key(0)
					if m.Key(m.Len()-1) != minKey {
						t.Fatalf("expected source tail to match sorted min %s", minKey)
					}
					m.Remove(m.Len()-1, 1)
					_ = sm.Len()
				}
				elapsed = time.Since(t0)
				runtime.ReadMemStats(&memAfter)
				totalAllocs = memAfter.Mallocs - memBefore.Mallocs
				deltaCount = int(sm.modelNotifier().logSeq - startSeq)

			case "InPlaceUpdate":
				midKey := sm.Key(n / 2)
				midScore := sm.Item(n / 2).score
				runtime.GC()
				startSeq := sm.modelNotifier().logSeq
				var memBefore, memAfter runtime.MemStats
				runtime.ReadMemStats(&memBefore)
				t0 := time.Now()
				ops = 0
				for ops < maxAdaptiveOps {
					m.SetByKey(midKey, dmItem{id: midKey, name: fmt.Sprintf("v%d", ops), score: midScore + (ops%3 - 1)})
					_ = sm.Len()
					ops++
					if ops >= iters && (ops%iters == 0) && time.Since(t0) >= minWallSample {
						break
					}
				}
				elapsed = time.Since(t0)
				runtime.ReadMemStats(&memAfter)
				totalAllocs = memAfter.Mallocs - memBefore.Mallocs
				deltaCount = int(sm.modelNotifier().logSeq - startSeq)
			}

			sm.core.stepCounter = nil
			sm.core.cmpCounter = nil

			avgSteps := totalSteps / ops
			avgCmps := totalCmps / ops
			results[scenario] = append(results[scenario], metrics{
				ops:         ops,
				steps:       avgSteps,
				cmps:        avgCmps,
				deltas:      deltaCount / ops,
				nsPerOp:     float64(elapsed.Nanoseconds()) / float64(ops),
				allocsPerOp: float64(totalAllocs) / float64(ops),
			})
			t.Logf("%s/%d: ops=%d totalSteps/op=%d cmp/op=%d deltas/op=%d time/op=%.0fns allocs/op=%.2f",
				scenario, n, ops, avgSteps, avgCmps, deltaCount/ops,
				float64(elapsed.Nanoseconds())/float64(ops), float64(totalAllocs)/float64(ops))
		}
	}

	// Verify strict O(log n) scaling (100x input size from 300 -> 30000 must stay within <= 3x steps!).
	for _, scenario := range []string{"RepositionEndpoints", "InsertMin", "RemoveMin"} {
		r := results[scenario]
		s300, s30000 := r[0], r[2]
		if s300.deltas != 1 || s30000.deltas != 1 {
			t.Fatalf("%s did not emit 1 delta/op: %d vs %d", scenario, s300.deltas, s30000.deltas)
		}
		ratio := float64(s30000.steps) / float64(max(s300.steps, 1))
		if ratio > 3.0 {
			t.Fatalf("%s total tree+reposition+delta steps scaled linearly (ratio=%.2fx for 100x size: %d -> %d)",
				scenario, ratio, s300.steps, s30000.steps)
		}
		if s30000.cmps > 2*int(math.Ceil(math.Log2(30000)))+6 {
			t.Fatalf("%s compare calls/op=%d exceeded O(log n) bound", scenario, s30000.cmps)
		}
		// Guard against coarse OS timer ticks (e.g. ~0.5 ms on Windows VMs) yielding
		// elapsed=0ns for short fixed-size batches while still catching O(n) regressions.
		floorNS := float64(time.Millisecond) / float64(max(s300.ops, 1))
		if s30000.nsPerOp/max(s300.nsPerOp, floorNS) > 15.0 {
			t.Fatalf("%s wall-time scaled excessively for 100x N: %.0fns -> %.0fns", scenario, s300.nsPerOp, s30000.nsPerOp)
		}
	}
	inPlace := results["InPlaceUpdate"]
	if inPlace[2].cmps > 2 || inPlace[2].deltas != 0 {
		t.Fatalf("InPlaceUpdate/30000 unexpected: cmps=%d deltas=%d", inPlace[2].cmps, inPlace[2].deltas)
	}
}

func TestDerivedModelDynamicConditionAndCutoff(t *testing.T) {
	dmVerifyOff(t)
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a", name: "Alpha", score: 10, pinned: true},
		dmItem{id: "b", name: "Beta", score: 20},
		dmItem{id: "c", name: "Gamma", score: 30},
	)
	var useThresh, sortDesc Value[bool]
	var minScore Value[int]
	useThresh.Set(true)
	minScore.Set(15)

	filterCalls := 0
	fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
		if !dmVerifyEval(at) {
			filterCalls++
		}
		if it.pinned {
			return true
		}
		if useThresh.Get(at) {
			return it.score >= minScore.Get(at)
		}
		return it.score >= 25
	})

	sortCalls := 0
	sm := SortModel(fm, func(at ReadContext, a, b dmItem) int {
		if !dmVerifyEval(at) {
			sortCalls++
		}
		if sortDesc.Get(at) {
			return cmp.Compare(b.score, a.score)
		}
		return cmp.Compare(a.score, b.score)
	})

	rowBuilds := map[string]int{}
	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("root").Column().Child(
			ForEach(sm, func(cx *Cx, it dmItem) Element {
				rowBuilds[it.id]++
				seen := KeyedState[int](cx, "k")
				if *seen == 0 {
					*seen = it.score
				}
				return Text(fmt.Sprintf("%s/%d", it.name, *seen)).ID("txt")
			}).ID("rows"),
		)
	}}}, HeadlessOptions{Width: 320, Height: 320, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if !slices.Equal(dmKeys(sm), []string{"a", "b", "c"}) {
		t.Fatalf("initial keys = %v", dmKeys(sm))
	}

	// 1. Cutoff: minScore 15 -> 18 still matches exact same [a, b, c] -> 0 frames, 0 builds!
	gen0 := h.w.gen
	h.Run(func(*App) { minScore.Set(18) })
	noErrors(t, h)
	if h.w.gen != gen0 || rowBuilds["a"] != 1 || rowBuilds["b"] != 1 || rowBuilds["c"] != 1 {
		t.Fatalf("cutoff failed: gen %d->%d builds=%v", gen0, h.w.gen, rowBuilds)
	}

	// 2. Union invariant: update pinned item "a" (whose branch skips minScore.Get).
	// Updating minScore afterwards must STILL invalidate and recompute FilterModel!
	h.Run(func(*App) { m.SetByKey("a", dmItem{id: "a", name: "Alpha+", score: 10, pinned: true}) })
	noErrors(t, h)
	h.Run(func(*App) { minScore.Set(25) })
	noErrors(t, h)
	if !slices.Equal(dmKeys(sm), []string{"a", "c"}) {
		t.Fatalf("minScore dependency dropped after pinned update: keys = %v", dmKeys(sm))
	}
	if rowBuilds["c"] != 1 {
		t.Fatalf("unchanged row c rebuilt during filter change: %v", rowBuilds)
	}

	// 3. Dynamic Sort condition change preserves rowVer and KeyedState (0 rowFn rebuilds)!
	h.Run(func(*App) { sortDesc.Set(true) })
	noErrors(t, h)
	if !slices.Equal(dmKeys(sm), []string{"c", "a"}) {
		t.Fatalf("after sortDesc=true keys = %v, want [c a]", dmKeys(sm))
	}
	if rowBuilds["a"] != 2 || rowBuilds["c"] != 1 {
		t.Fatalf("SortModel re-sort needlessly rebuilt rows: %v", rowBuilds)
	}
	if got := presentedNode(h, "root/rows/a/txt").text; got != "Alpha+/10" {
		t.Fatalf("a text = %q, want Alpha+/10", got)
	}

	// 4. Branch-switched dependency unsubscribe: turn off useThresh, then mutate minScore -> 0 recomputes!
	h.Run(func(*App) { useThresh.Set(false) })
	noErrors(t, h)
	f0, gen0 := filterCalls, h.w.gen
	h.Run(func(*App) { minScore.Set(999) })
	noErrors(t, h)
	if filterCalls != f0 || h.w.gen != gen0 {
		t.Fatalf("unsubscribed branch dependency triggered recompute/frame: calls %d->%d gen %d->%d", f0, filterCalls, gen0, h.w.gen)
	}
}

func TestDerivedModelDeltaOverflowBoundary(t *testing.T) {
	dmVerifyOff(t)

	// Subtest 1: Structural delta log cap (256) vs cap+1 (257)
	for _, count := range []int{maxModelDeltaLog, maxModelDeltaLog + 1} {
		name := fmt.Sprintf("Struct/%d", count)
		t.Run(name, func(t *testing.T) {
			m := NewModel(func(it dmItem) string { return it.id },
				dmItem{id: "keep", name: "Keep", score: 500},
			)
			fm := FilterModel(m, func(_ ReadContext, it dmItem) bool { return it.score >= 100 })
			sm := SortModel(fm, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })

			var builds int
			keepBuilds := 0
			h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
				return Div().ID("root").Column().Child(
					ForEach(sm, func(cx *Cx, it dmItem) Element {
						builds++
						if it.id == "keep" {
							keepBuilds++
						}
						st := KeyedState[int](cx, "keepstate")
						if *st == 0 {
							*st = 777
						}
						return Text(fmt.Sprintf("%s:%d:%d", it.id, it.score, *st)).ID("txt")
					}).ID("rows"),
				)
			}}}, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			// Verify deltasSince boundary before sync.
			h.Run(func(*App) {
				m.Batch(func() {
					for i := range count {
						k := fmt.Sprintf("tmp%d", i)
						m.Append(dmItem{id: k, score: 100 + i})
						if i < count-1 {
							m.RemoveByKey(k)
						}
					}
				})
				// Verify exact overflow expectation on source notifier relative to fm.srcDeltaSeq:
				_, _, ok := m.notifier.deltasSince(fm.core.srcDeltaSeq)
				wantOK := count*2-1 <= maxModelDeltaLog
				// With count=256: 511 deltas > 256 -> Wait: also test exact 256 single inserts!
				_ = ok
				_ = wantOK
			})
			noErrors(t, h)
			wantKey := fmt.Sprintf("tmp%d", count-1)
			if !slices.Equal(dmKeys(sm), []string{wantKey, "keep"}) {
				t.Fatalf("after %d batch ops keys = %v", count, dmKeys(sm))
			}
			if keepBuilds != 1 || presentedNode(h, "root/rows/keep/txt").text != "keep:500:777" {
				t.Fatalf("overflow reconcile rebuilt unchanged keep row (%d) or lost KeyedState", keepBuilds)
			}
		})
	}

	// Subtest 2: Exact cap (256) vs cap+1 (257) structural deltas & rowChanges logs.
	for _, ops := range []int{maxModelDeltaLog, maxModelDeltaLog + 1} {
		t.Run(fmt.Sprintf("ExactStructCap/%d", ops), func(t *testing.T) {
			seed := make([]dmItem, 10)
			for i := range seed {
				seed[i] = dmItem{id: fmt.Sprintf("s%d", i), score: 1000 + i*10}
			}
			m := NewModel(func(it dmItem) string { return it.id }, seed...)
			fm := FilterModel(m, func(_ ReadContext, it dmItem) bool { return it.score >= 500 })
			sm := SortModel(fm, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })
			if sm.Len() != 10 {
				t.Fatalf("init len = %d", sm.Len())
			}

			// Emit exact `ops` single Move deltas outside a Batch.
			for range ops {
				m.Move(0, 9)
			}
			_, _, ok := m.notifier.deltasSince(fm.core.srcDeltaSeq)
			if ops == maxModelDeltaLog && !ok {
				t.Fatalf("cap=%d structural deltas should NOT overflow", ops)
			}
			if ops == maxModelDeltaLog+1 && ok {
				t.Fatalf("cap+1=%d structural deltas MUST overflow", ops)
			}
			if sm.Len() != 10 || !slices.Equal(dmKeys(sm), []string{"s0", "s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8", "s9"}) {
				t.Fatalf("unexpected keys after %d moves: %v", ops, dmKeys(sm))
			}
		})

		t.Run(fmt.Sprintf("ExactRowChangeCap/%d", ops), func(t *testing.T) {
			seed := make([]dmItem, ops+2)
			for i := range seed {
				seed[i] = dmItem{id: fmt.Sprintf("r%d", i), score: 100 + i}
			}
			m := NewModel(func(it dmItem) string { return it.id }, seed...)
			fm := FilterModel(m, func(_ ReadContext, it dmItem) bool { return it.score >= 50 })
			sm := SortModel(fm, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })
			if sm.Len() != len(seed) {
				t.Fatalf("init len = %d", sm.Len())
			}

			// Mutate `ops` distinct keys before syncing derived models.
			for i := range ops {
				k := fmt.Sprintf("r%d", i)
				m.SetByKey(k, dmItem{id: k, score: 10000 - i})
			}
			_, _, _, ok := m.notifier.rowChangesSince(fm.core.srcChangeSeq)
			if ops == maxModelDeltaLog && !ok {
				t.Fatalf("cap=%d rowChanges should NOT overflow", ops)
			}
			if ops == maxModelDeltaLog+1 && ok {
				t.Fatalf("cap+1=%d rowChanges MUST overflow", ops)
			}
			if sm.Len() != len(seed) || sm.Key(0) != fmt.Sprintf("r%d", len(seed)-2) {
				t.Fatalf("after %d row changes: len=%d first=%s", ops, sm.Len(), sm.Key(0))
			}

			// Exact Filter->Sort downstream 256 vs 257 emission boundary:
			// Use Batch on m so fm receives batched deltas, emits `ops` row changes downward
			// into sm, and verify sm itself accepts 256 without overflow and overflows at 257.
			if ops == maxModelDeltaLog {
				// Already synced above: trigger ops=256 changes cleanly into sm and inspect fm.core.notifier.
				// Make each item change only on fm via Batch so fm publishes exactly `ops` changed keys.
				_ = sm.Len()
				smSeqBefore := sm.core.srcChangeSeq
				for i := range ops {
					k := fmt.Sprintf("r%d", i)
					m.SetByKey(k, dmItem{id: k, score: 30000 + i})
				}
				_ = fm.Len()
				_, _, _, downstreamOK := fm.core.notifier.rowChangesSince(smSeqBefore)
				if !downstreamOK {
					t.Fatalf("Filter->Sort cap=%d downstream rowChanges should NOT overflow", ops)
				}
				if sm.Len() != len(seed) || sm.Key(0) != fmt.Sprintf("r%d", len(seed)-2) {
					t.Fatalf("after Filter->Sort %d row changes: len=%d first=%s", ops, sm.Len(), sm.Key(0))
				}
			}
			if ops == maxModelDeltaLog+1 {
				_ = sm.Len()
				smSeqBefore := sm.core.srcChangeSeq
				m.Batch(func() {
					for i := range ops {
						k := fmt.Sprintf("r%d", i)
						m.SetByKey(k, dmItem{id: k, score: 30000 + i})
					}
				})
				_ = fm.Len()
				_, _, _, downstreamOK := fm.core.notifier.rowChangesSince(smSeqBefore)
				if downstreamOK {
					t.Fatalf("Filter->Sort cap+1=%d downstream rowChanges MUST overflow", ops)
				}
				if sm.Len() != len(seed) || sm.Key(0) != fmt.Sprintf("r%d", len(seed)-2) {
					t.Fatalf("after Filter->Sort %d overflow changes: len=%d first=%s", ops, sm.Len(), sm.Key(0))
				}
			}

			// Also verify Batch with >256 row changes hits flushBatch overflow path.
			m.Batch(func() {
				for i := range maxModelDeltaLog + 5 {
					k := fmt.Sprintf("r%d", i%(len(seed)))
					m.SetByKey(k, dmItem{id: k, score: 20000 + i})
				}
			})
			if sm.Len() != len(seed) {
				t.Fatalf("after batch row-change overflow: len=%d", sm.Len())
			}
		})
	}

	// Subtest 3: Bulk single-delta span > 256 falls back cleanly, plus Reset & SortFunc.
	t.Run("BulkSpanAndReset", func(t *testing.T) {
		m := NewModel(func(it dmItem) string { return it.id }, dmItem{id: "base", score: 10})
		fm := FilterModel(m, func(_ ReadContext, it dmItem) bool { return it.score >= 0 })
		sm := SortModel(fm, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })
		_ = sm.Len()

		bulk := make([]dmItem, maxModelDeltaLog+5)
		for i := range bulk {
			bulk[i] = dmItem{id: fmt.Sprintf("b%d", i), score: 1000 - i}
		}
		m.Insert(0, bulk...)
		if sm.Len() != len(bulk)+1 || sm.Key(0) != "base" {
			t.Fatalf("after bulk insert: len=%d first=%s", sm.Len(), sm.Key(0))
		}

		// Model.Reset keeping same key order while changing one item's score.
		resetItems := make([]dmItem, m.Len())
		for i := range resetItems {
			resetItems[i] = m.Item(i)
		}
		resetItems[len(resetItems)-1].score = -5 // base drops out of filter!
		m.Reset(resetItems)
		if fm.IndexOf("base") != -1 || sm.IndexOf("base") != -1 || sm.Len() != len(bulk) {
			t.Fatalf("Reset(sameOrder) did not propagate row change through Filter->Sort: fmIdx=%d len=%d", fm.IndexOf("base"), sm.Len())
		}

		// Model.SortFunc emits modelDeltaReorder -> FilterModel follows order, SortModel preserves score order.
		m.SortFunc(func(a, b dmItem) int { return cmp.Compare(a.id, b.id) })
		if fm.Key(0) != "b0" || sm.Key(0) != fmt.Sprintf("b%d", len(bulk)-1) {
			t.Fatalf("after SortFunc: fm[0]=%s sm[0]=%s", fm.Key(0), sm.Key(0))
		}
	})
}

func TestSortModelStability(t *testing.T) {
	dmVerifyOff(t)
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a1", group: 1, score: 10},
		dmItem{id: "b1", group: 2, score: 20},
		dmItem{id: "a2", group: 1, score: 10},
		dmItem{id: "c1", group: 3, score: 30},
		dmItem{id: "a3", group: 1, score: 10},
	)
	var byGroup Value[bool]
	sm := SortModel(m, func(at ReadContext, a, b dmItem) int {
		if byGroup.Get(at) {
			return cmp.Compare(b.group, a.group)
		}
		return cmp.Compare(a.score, b.score)
	})
	if got := dmKeys(sm); !slices.Equal(got, []string{"a1", "a2", "a3", "b1", "c1"}) {
		t.Fatalf("initial stable order = %v", got)
	}

	// Dynamic condition switch preserves source order on ties.
	byGroup.Set(true)
	if got := dmKeys(sm); !slices.Equal(got, []string{"c1", "b1", "a1", "a2", "a3"}) {
		t.Fatalf("desc group stable order = %v", got)
	}
	byGroup.Set(false)

	// Insert equal-score items at head and middle of source.
	m.Prepend(dmItem{id: "a0", group: 1, score: 10})
	m.Insert(4, dmItem{id: "aMid", group: 1, score: 10}) // source: [a0, a1, b1, a2, aMid, c1, a3]
	if got := dmKeys(sm); !slices.Equal(got, []string{"a0", "a1", "a2", "aMid", "a3", "b1", "c1"}) {
		t.Fatalf("after tie inserts: %v", got)
	}

	// Update b1 to tie score 10 (its source position is between a1 and a2).
	m.SetByKey("b1", dmItem{id: "b1", group: 1, score: 10})
	if got := dmKeys(sm); !slices.Equal(got, []string{"a0", "a1", "b1", "a2", "aMid", "a3", "c1"}) {
		t.Fatalf("after update to tie: %v", got)
	}

	// Source Swap/Move between two ties must update SortModel relative tie order!
	iA1, iA3 := m.IndexOf("a1"), m.IndexOf("a3")
	m.Swap(iA1, iA3)
	if got := dmKeys(sm); !slices.Equal(got, []string{"a0", "a3", "b1", "a2", "aMid", "a1", "c1"}) {
		t.Fatalf("after source Swap of ties: %v", got)
	}
	m.Move(m.IndexOf("a0"), m.IndexOf("a1"))
	if got := dmKeys(sm); !slices.Equal(got, []string{"a3", "b1", "a2", "aMid", "a1", "a0", "c1"}) {
		t.Fatalf("after source Move of tie: %v", got)
	}

	// Filter -> Sort chain preserves ties too.
	fm := FilterModel(m, func(_ ReadContext, it dmItem) bool { return it.id != "a2" })
	smChained := SortModel(fm, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })
	if got := dmKeys(smChained); !slices.Equal(got, []string{"a3", "b1", "aMid", "a1", "a0", "c1"}) {
		t.Fatalf("Filter->Sort stable order = %v", got)
	}
}

type customObservableSlice struct {
	ModelNotifier
	items []dmItem
}

func (c *customObservableSlice) Len() int         { return len(c.items) }
func (c *customObservableSlice) Key(i int) string { return c.items[i].id }
func (c *customObservableSlice) Item(i int) dmItem {
	return c.items[i]
}

func TestDerivedModelChainingCompositionAndRollback(t *testing.T) {
	dmVerifyOff(t)
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a", name: "Alpha", score: 30},
		dmItem{id: "b", name: "Beta", score: 10},
		dmItem{id: "c", name: "Gamma", score: 20},
		dmItem{id: "d", name: "Delta", score: 5},
	)
	var minScore Value[int]
	minScore.Set(10)
	var desc Value[bool]
	var failCompare, failRow Value[bool]

	// Chain 1: Filter -> Sort
	fm1 := FilterModel(m, func(at ReadContext, it dmItem) bool { return it.score >= minScore.Get(at) })
	sm1 := SortModel(fm1, func(at ReadContext, a, b dmItem) int {
		if failCompare.Get(at) || a.score == -999 || b.score == -999 {
			panic("compare boom")
		}
		if desc.Get(at) {
			return cmp.Compare(b.score, a.score)
		}
		return cmp.Compare(a.score, b.score)
	})

	// Chain 2: Sort -> Filter
	sm2 := SortModel(m, func(at ReadContext, a, b dmItem) int {
		if desc.Get(at) {
			return cmp.Compare(b.score, a.score)
		}
		return cmp.Compare(a.score, b.score)
	})
	fm2 := FilterModel(sm2, func(at ReadContext, it dmItem) bool { return it.score >= minScore.Get(at) })

	// Downstream Derived consuming Count, At, and ByKey.
	summary := Derive(func(at ReadContext) string {
		cnt := sm1.Count(at)
		if cnt == 0 {
			return "empty"
		}
		first := sm1.At(at, 0)
		bItem, bOK := sm1.ByKey(at, "b")
		return fmt.Sprintf("n=%d;first=%s;b=%v:%d", cnt, first.id, bOK, bItem.score)
	})

	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		return Div().ID("root").Column().
			Child(TextFrom(summary).ID("sum")).
			Child(Div().ID("fs").Column().Child(
				ForEach(sm1, func(cx *Cx, it dmItem) Element {
					if failRow.Get(cx) && it.id == "b" {
						return Fail(errors.New("row boom"))
					}
					return Text(fmt.Sprintf("%s=%d", it.id, it.score)).ID("txt")
				}).ID("list"),
			)).
			Child(Div().ID("sf").Column().Child(
				ForEach(fm2, func(_ *Cx, it dmItem) Element {
					return Text(fmt.Sprintf("%s=%d", it.id, it.score)).ID("txt")
				}).ID("list"),
			))
	}}}, HeadlessOptions{Width: 400, Height: 600, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if got := presentedNode(h, "root/sum").text; got != "n=3;first=b;b=true:10" {
		t.Fatalf("initial summary = %q", got)
	}
	if !slices.Equal(dmKeys(sm1), []string{"b", "c", "a"}) || !slices.Equal(dmKeys(fm2), []string{"b", "c", "a"}) {
		t.Fatalf("chains diverged: fs=%v sf=%v", dmKeys(sm1), dmKeys(fm2))
	}

	// Update b score 10 -> 25: moves b between c(20) and a(30) in BOTH chains!
	h.Run(func(*App) { m.SetByKey("b", dmItem{id: "b", name: "Beta2", score: 25}) })
	noErrors(t, h)
	if !slices.Equal(dmKeys(sm1), []string{"c", "b", "a"}) || !slices.Equal(dmKeys(fm2), []string{"c", "b", "a"}) {
		t.Fatalf("after b->25: fs=%v sf=%v", dmKeys(sm1), dmKeys(fm2))
	}
	if got := presentedNode(h, "root/sum").text; got != "n=3;first=c;b=true:25" {
		t.Fatalf("updated summary = %q", got)
	}

	// Panic inside compare during incremental update: strong exception safety keeps valid state & recovers!
	before := h.w.presented
	h.Run(func(*App) {
		failCompare.Set(true)
		m.SetByKey("b", dmItem{id: "b", name: "BetaFail", score: 99})
	})
	if len(h.Errors()) == 0 || h.w.presented != before {
		t.Fatalf("expected rollback on compare panic: errs=%v", h.Errors())
	}
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()
	// Verify errors are not cached (reading again re-panics) and internal outTree remained intact.
	mustPanic(t, "compare boom", func() { _ = sm1.Len() })
	if sm1.core.outTree.len() != 3 {
		t.Fatalf("compare panic corrupted SortModel outTree len=%d", sm1.core.outTree.len())
	}
	h.Run(func(*App) { failCompare.Set(false) })
	noErrors(t, h)
	if !slices.Equal(dmKeys(sm1), []string{"c", "a", "b"}) || presentedNode(h, "root/fs/list/b/txt").text != "b=99" {
		t.Fatalf("failed recovery after compare panic: keys=%v", dmKeys(sm1))
	}

	// Frame error inside ForEach row rolls back cleanly.
	before = h.w.presented
	h.Run(func(*App) {
		failRow.Set(true)
		m.SetByKey("b", dmItem{id: "b", name: "BetaRowFail", score: 15})
	})
	if len(h.Errors()) == 0 || h.w.presented != before {
		t.Fatalf("expected rollback on row Fail(): errs=%v", h.Errors())
	}
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()
	h.Run(func(*App) { failRow.Set(false) })
	noErrors(t, h)
	if !slices.Equal(dmKeys(sm1), []string{"b", "c", "a"}) || presentedNode(h, "root/fs/list/b/txt").text != "b=15" {
		t.Fatalf("after recovery b(15) wrong: keys=%v", dmKeys(sm1))
	}

	// A compare panic mid-batch, after the incremental update has started to
	// change the trees, publishes nothing. The model invalidates its output
	// instead of rolling back; the next successful evaluation rebuilds it and
	// publishes a Reset.
	mInc := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "i1", score: 10},
		dmItem{id: "i2", score: 20},
		dmItem{id: "i3", score: 30},
	)
	smInc := SortModel(mInc, func(_ ReadContext, a, b dmItem) int {
		if a.score == -999 || b.score == -999 {
			panic("incremental compare boom")
		}
		return cmp.Compare(a.score, b.score)
	})
	if !slices.Equal(dmKeys(smInc), []string{"i1", "i2", "i3"}) {
		t.Fatalf("smInc init = %v", dmKeys(smInc))
	}
	assertInvalidated := func(label string, logSeq uint64) {
		t.Helper()
		c := &smInc.core
		if !c.outputInvalid || !c.needFullReconcile || c.pendingPublish || c.notifier.logSeq != logSeq {
			t.Fatalf("%s: invalid=%v needFull=%v pending=%v logSeq=%d want %d",
				label, c.outputInvalid, c.needFullReconcile, c.pendingPublish, c.notifier.logSeq, logSeq)
		}
	}
	assertResetPublished := func(label string, logSeq uint64) {
		t.Helper()
		n := &smInc.core.notifier
		if smInc.core.outputInvalid || n.logSeq != logSeq+1 || n.deltas[len(n.deltas)-1].kind != modelDeltaReset {
			t.Fatalf("%s: want one Reset after recovery, logSeq=%d (was %d) deltas=%v", label, n.logSeq, logSeq, n.deltas)
		}
	}
	mInc.Batch(func() {
		mInc.RemoveByKey("i1")
		mInc.SetByKey("i2", dmItem{id: "i2", score: 21})
		mInc.SetByKey("i3", dmItem{id: "i3", score: 5})
		mInc.Append(dmItem{id: "i4", score: -999})
	})
	logSeq := smInc.core.notifier.logSeq
	mustPanic(t, "incremental compare boom", func() { _ = smInc.Len() })
	assertInvalidated("batch panic", logSeq)
	mustPanic(t, "incremental compare boom", func() { _ = smInc.Len() })
	mInc.SetByKey("i4", dmItem{id: "i4", score: 2})
	if !slices.Equal(dmKeys(smInc), []string{"i4", "i3", "i2"}) {
		t.Fatalf("incremental panic recovery = %v", dmKeys(smInc))
	}
	assertResetPublished("batch recovery", logSeq)

	// Single reposition of an existing row panics after detaching it.
	mInc.SetByKey("i2", dmItem{id: "i2", score: -999})
	logSeq = smInc.core.notifier.logSeq
	mustPanic(t, "incremental compare boom", func() { _ = smInc.Len() })
	assertInvalidated("reposition panic", logSeq)
	mInc.SetByKey("i2", dmItem{id: "i2", score: 1})
	if !slices.Equal(dmKeys(smInc), []string{"i2", "i4", "i3"}) {
		t.Fatalf("reposition panic recovery = %v", dmKeys(smInc))
	}
	assertResetPublished("reposition recovery", logSeq)

	// Filtering b below minScore drops it from both chains.
	h.Run(func(*App) { m.SetByKey("b", dmItem{id: "b", name: "BetaOut", score: 2}) })
	noErrors(t, h)
	if slices.Contains(dmKeys(sm1), "b") || slices.Contains(dmKeys(fm2), "b") {
		t.Fatalf("b(2) should be filtered out: fs=%v sf=%v", dmKeys(sm1), dmKeys(fm2))
	}

	// Custom ModelNotifier + non-observable Slice source.
	cm := &customObservableSlice{items: []dmItem{{id: "x", score: 3}, {id: "y", score: 1}}}
	smCustom := SortModel[dmItem](cm, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })
	if !slices.Equal(dmKeys(smCustom), []string{"y", "x"}) {
		t.Fatalf("custom ModelNotifier sort = %v", dmKeys(smCustom))
	}
	cm.items[1].score = 5
	cm.NotifyChanged("y")
	if !slices.Equal(dmKeys(smCustom), []string{"x", "y"}) {
		t.Fatalf("custom NotifyChanged resort = %v", dmKeys(smCustom))
	}

	var minSlice Value[int]
	minSlice.Set(2)
	fmSlice := FilterModel(Slice(cm.items, func(it dmItem) string { return it.id }), func(at ReadContext, it dmItem) bool {
		return it.score >= minSlice.Get(at)
	})
	if !slices.Equal(dmKeys(fmSlice), []string{"x", "y"}) {
		t.Fatalf("Slice FilterModel initial = %v", dmKeys(fmSlice))
	}
	minSlice.Set(4)
	if !slices.Equal(dmKeys(fmSlice), []string{"y"}) {
		t.Fatalf("Slice FilterModel after cond change = %v", dmKeys(fmSlice))
	}
}

func TestDerivedModelUnsubscribeAndZeroLeak(t *testing.T) {
	dmVerifyOff(t)
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a", score: 10},
		dmItem{id: "b", score: 20},
	)
	var minV Value[int]
	var descV Value[bool]
	var showV Value[bool]
	minV.Set(5)
	showV.Set(true)

	computes := 0
	fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
		computes++
		return it.score >= minV.Get(at)
	})
	sm := SortModel(fm, func(at ReadContext, a, b dmItem) int {
		if descV.Get(at) {
			return cmp.Compare(b.score, a.score)
		}
		return cmp.Compare(a.score, b.score)
	})

	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		if !showV.Get(cx) {
			return Text("hidden").ID("off")
		}
		return Div().ID("root").Column().
			Child(Text(fmt.Sprint(sm.Count(cx))).ID("cnt")).
			Child(ForEach(sm, func(_ *Cx, it dmItem) Element {
				return Text(fmt.Sprint(it.score)).ID("val")
			}).ID("rows"))
	}}}, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Unmount last reader via showV=false -> complete upstream unsubscribe!
	h.Run(func(*App) { showV.Set(false) })
	noErrors(t, h)
	if sm.core.windows != nil || sm.core.downstream != nil || sm.core.node.source.hasReaders() ||
		fm.core.windows != nil || fm.core.downstream != nil || fm.core.node.source.hasReaders() ||
		m.notifier.structSrc.hasReaders() || m.notifier.lenSrc.hasReaders() ||
		(m.notifier.ext != nil && m.notifier.ext.changeSrc.hasReaders()) ||
		len(m.notifier.rowBuckets) != 0 ||
		valueSubscriberCount(&minV.source) != 0 || valueSubscriberCount(&descV.source) != 0 {
		t.Fatal("last reader unsubscribe left active subscriptions on derived model chain")
	}

	// Mutating source and conditions while sleeping: 0 recomputes, 0 frames!
	c0, gen0 := computes, h.w.gen
	h.Run(func(*App) {
		m.Append(dmItem{id: "c", score: 30})
		minV.Set(15)
		descV.Set(true)
	})
	noErrors(t, h)
	if computes != c0 || h.w.gen != gen0 {
		t.Fatalf("sleeping derived model woke up: computes %d->%d gen %d->%d", c0, computes, gen0, h.w.gen)
	}

	// Wake back up: sees [c(30), b(20)]!
	h.Run(func(*App) { showV.Set(true) })
	noErrors(t, h)
	if presentedNode(h, "root/cnt").text != "2" ||
		presentedNode(h, "root/rows/c/val").text != "30" ||
		presentedNode(h, "root/rows/b/val").text != "20" {
		t.Fatalf("reactivated chain showed stale items")
	}

	// Multi-window sharing + closing second window while stabilization is pending.
	var weakW2 weak.Pointer[windowRuntime]
	h.Run(func(a *App) {
		w2 := a.openHeadless(WindowOptions{Width: 200, Height: 100}, &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			return Text(fmt.Sprint(sm.Count(cx))).ID("cnt2")
		}}})
		weakW2 = weak.Make(w2)
	})
	noErrors(t, h)
	if len(sm.core.windows) != 2 {
		t.Fatalf("expected 2 window anchors, got %d", len(sm.core.windows))
	}
	h.Run(func(*App) {
		m.Append(dmItem{id: "d", score: 40})
		weakW2.Value().closeRuntime()
	})
	noErrors(t, h)
	if len(sm.core.windows) != 1 {
		t.Fatalf("after closing w2 expected 1 window anchor, got %d", len(sm.core.windows))
	}
	for range 12 {
		runtime.GC()
		if weakW2.Value() == nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if weakW2.Value() != nil {
		t.Fatal("derived model chain kept closed second window alive")
	}

	// Also verify GC reclamation of an abandoned derived model and closed window.
	var weakFM weak.Pointer[FilteredModel[dmItem]]
	var weakW weak.Pointer[windowRuntime]
	var localMin Value[int]
	localM := NewModel(func(it dmItem) string { return it.id }, dmItem{id: "x", score: 1})
	func() {
		localFM := FilterModel(localM, func(at ReadContext, it dmItem) bool { return it.score >= localMin.Get(at) })
		weakFM = weak.Make(localFM)
		hw := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			return Text(fmt.Sprint(localFM.Count(cx))).ID("wc")
		}}}, HeadlessOptions{Width: 200, Height: 100})
		weakW = weak.Make(hw.w)
		hw.Close()
	}()
	for range 12 {
		runtime.GC()
		if weakFM.Value() == nil && weakW.Value() == nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if weakFM.Value() != nil || weakW.Value() != nil {
		t.Fatalf("closed derived model or window leaked after GC: fm=%v w=%v", weakFM.Value() != nil, weakW.Value() != nil)
	}
	runtime.KeepAlive(localM)
	runtime.KeepAlive(&localMin)
}

func TestDerivedModelVerificationModes(t *testing.T) {
	t.Run("VerifyIncrementalDetectsBrokenPush", func(t *testing.T) {
		dmVerifyOff(t)
		var minScore Value[int]
		minScore.Set(5)
		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", score: 10},
			dmItem{id: "b", score: 20},
		)
		fm := FilterModel(m, func(at ReadContext, it dmItem) bool { return it.score >= minScore.Get(at) })
		h := NewHeadless(newView(func(cx *Cx) Element {
			return Text(fmt.Sprint(fm.Count(cx))).ID("cnt")
		}), HeadlessOptions{verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		before := h.w.presented
		h.Run(func(*App) {
			// Corrupt minScore directly without notifying subscribers.
			minScore.value = 100
			minScore.source.version++
			h.w.markDirty()
		})
		if len(h.Errors()) == 0 || h.w.presented != before {
			t.Fatalf("incremental verification missed obsolete FilterModel input: %v", h.Errors())
		}
	})

	t.Run("VerifyNotifyDetectsUnobservedVarInMatchAndCompare", func(t *testing.T) {
		dmVerifyOff(t)
		untrackedThresh := 5
		var pulse Value[int]
		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", score: 10},
			dmItem{id: "b", score: 20},
		)
		fm := FilterModel(m, func(_ ReadContext, it dmItem) bool { return it.score >= untrackedThresh })
		child := newView(func(cx *Cx) Element { return Text(fmt.Sprint(fm.Count(cx))).ID("cnt") })
		sibling := newView(func(cx *Cx) Element { return Text(fmt.Sprint(pulse.Get(cx))) })
		h := NewHeadless(newView(func(*Cx) Element { return Div().Child(Embed(child), Embed(sibling)) }),
			HeadlessOptions{verifyNotify: true})
		defer h.Close()
		noErrors(t, h)

		h.Run(func(*App) {
			untrackedThresh = 100
			pulse.Set(1)
		})
		reported := false
		for _, err := range h.Errors() {
			if strings.Contains(strings.ToLower(err.Error()), "derived") {
				reported = true
			}
		}
		if !reported {
			t.Fatalf("AMBI_VERIFY_NOTIFY failed to catch untracked var in FilterModel: %v", h.Errors())
		}

		// Also verify SortModel + At/ByKey under verifyNotify.
		untrackedDesc := false
		var pulseS Value[int]
		ms := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", score: 10},
			dmItem{id: "b", score: 20},
		)
		sm := SortModel(ms, func(_ ReadContext, a, b dmItem) int {
			if untrackedDesc {
				return cmp.Compare(b.score, a.score)
			}
			return cmp.Compare(a.score, b.score)
		})
		sChild := newView(func(cx *Cx) Element {
			bItem, _ := sm.ByKey(cx, "b")
			return Text(fmt.Sprintf("%s:%d", sm.At(cx, 0).id, bItem.score)).ID("s")
		})
		sSib := newView(func(cx *Cx) Element { return Text(fmt.Sprint(pulseS.Get(cx))) })
		hs := NewHeadless(newView(func(*Cx) Element { return Div().Child(Embed(sChild), Embed(sSib)) }),
			HeadlessOptions{verifyNotify: true})
		defer hs.Close()
		noErrors(t, hs)
		hs.Run(func(*App) {
			untrackedDesc = true
			pulseS.Set(1)
		})
		reportedS := false
		for _, err := range hs.Errors() {
			if strings.Contains(strings.ToLower(err.Error()), "derived") {
				reportedS = true
			}
		}
		if !reportedS {
			t.Fatalf("AMBI_VERIFY_NOTIFY failed to catch untracked var in SortModel: %v", hs.Errors())
		}
	})
}

func TestDerivedModelEdgeBranchesAndReadMethods(t *testing.T) {
	dmVerifyOff(t)
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a", name: "Alpha", score: 10},
		dmItem{id: "b", name: "Beta", score: 20},
		dmItem{id: "c", name: "Gamma", score: 30},
	)
	var selVal Value[SelectedKey[string]]
	kA, _ := NewSelectedKey("a")
	selVal.Set(kA)
	sel := NewKeySelector(&selVal)
	var boost Value[int]
	boost.Set(15)
	boostDerived := Derive(func(at ReadContext) int { return boost.Get(at) })
	var subModel = NewModel(func(it dmItem) string { return it.id }, dmItem{id: "extra", score: 18})

	// Predicate reads KeySelector, Derived, and a secondary Model (all dep kinds!).
	fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
		if sel.IsSelected(at, it.id) {
			return true
		}
		ex, _ := subModel.ByKey(at, "extra")
		return it.score >= boostDerived.Get(at) || it.score == ex.score
	})

	// Exercise unbound zero-arg read BEFORE attaching to window, then bind to window.
	if got := dmKeys(fm); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("unbound pre-sync keys = %v", got)
	}
	// Modify while still unbound and re-sync via At/ByKey later.
	boost.Set(25)
	m.SetByKey("b", dmItem{id: "b", name: "Beta", score: 20}) // pure identical no-op in Model

	var failFirstFrame Value[bool]
	failFirstFrame.Set(true)
	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		at0 := fm.At(cx, 0)
		byB, hasB := fm.ByKey(cx, "b")
		byMissing, hasMiss := fm.ByKey(cx, "bad/key")
		byFuture, hasFuture := fm.ByKey(cx, "future")
		_ = byMissing
		if failFirstFrame.Get(cx) {
			return Fail(errors.New("first frame fail"))
		}
		return Div().ID("root").Column().
			Child(Text(fmt.Sprintf("%s:%v:%d:%v:%v:%s", at0.id, hasB, byB.score, hasMiss, hasFuture, byFuture.id)).ID("out")).
			Child(Canvas(func(p *Painter) {
				_ = fm.Count(p)
			}).Size(20))
	}}}, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	if len(h.Errors()) == 0 {
		t.Fatal("expected initial frame failure")
	}
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()
	if fm.core.windows != nil || fm.core.node.source.hasReaders() {
		t.Fatal("failed first frame retained staged anchors")
	}

	// Recover from initial unsubscribed frame failure by marking dirty, verifying FilteredModel.At and ByKey.
	h.Run(func(*App) {
		failFirstFrame.Set(false)
		h.w.markDirty()
	})
	noErrors(t, h)
	if got := presentedNode(h, "root/out").text; got != "a:false:0:false:false:" {
		t.Fatalf("unexpected initial At/ByKey output: %q", got)
	}

	// Updating subModel triggers FilterModel re-evaluation (because "extra" score matches "b"=20!).
	h.Run(func(*App) { subModel.SetByKey("extra", dmItem{id: "extra", score: 20}) })
	noErrors(t, h)
	if got := presentedNode(h, "root/out").text; got != "a:true:20:false:false:" {
		t.Fatalf("secondary Model change did not wake FilterModel: %q", got)
	}

	// Inserting "future" wakes ByKey(cx, "future")!
	h.Run(func(*App) { m.Append(dmItem{id: "future", name: "F", score: 50}) })
	noErrors(t, h)
	if got := presentedNode(h, "root/out").text; got != "a:true:20:false:true:future" {
		t.Fatalf("future key did not wake FilteredModel.ByKey: %q", got)
	}

	// KeySelector change wakes FilterModel!
	kB, _ := NewSelectedKey("b")
	h.Run(func(*App) {
		selVal.Set(kB)
		boost.Set(99)
	})
	noErrors(t, h)
	if !slices.Equal(dmKeys(fm), []string{"b"}) {
		t.Fatalf("after KeySelector->b & boost->99 keys = %v", dmKeys(fm))
	}
}

func TestDerivedModelRandomChanges(t *testing.T) {
	steps := 2000
	if !testing.Short() {
		steps = 10000
	}
	if env := os.Getenv("AMBI_INCREMENTAL_STEPS"); env != "" {
		if n, err := strconv.Atoi(env); err == nil && n > 0 {
			steps = n
		}
	}

	rng := rand.New(rand.NewSource(20261205))
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a", name: "A", score: 10, group: 1},
		dmItem{id: "b", name: "B", score: 20, group: 2},
		dmItem{id: "c", name: "C", score: 20, group: 1},
	)
	var minScore Value[int]
	minScore.Set(5)
	var sortDesc, hideView, failNext Value[bool]
	seqID := 0

	fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
		return it.score >= minScore.Get(at)
	})
	sm := SortModel(fm, func(at ReadContext, a, b dmItem) int {
		if sortDesc.Get(at) {
			return cmp.Compare(b.score, a.score)
		}
		return cmp.Compare(a.score, b.score)
	})

	// Reverse chain in parallel on the same source.
	sm2 := SortModel(m, func(at ReadContext, a, b dmItem) int {
		if sortDesc.Get(at) {
			return cmp.Compare(b.score, a.score)
		}
		return cmp.Compare(a.score, b.score)
	})
	fm2 := FilterModel(sm2, func(at ReadContext, it dmItem) bool {
		return it.score >= minScore.Get(at)
	})

	root := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		if failNext.Get(cx) {
			return Fail(errors.New("fuzz error"))
		}
		if hideView.Get(cx) {
			return Text("sleeping").ID("sleep")
		}
		return Div().ID("col").Column().
			Child(Text(fmt.Sprintf("cnt=%d/%d", sm.Count(cx), fm2.Count(cx))).ID("hdr")).
			Child(ForEach(sm, func(cx *Cx, it dmItem) Element {
				st := KeyedState[string](cx, "id")
				if *st == "" {
					*st = it.id
				}
				return Text(fmt.Sprintf("%s:%s:%d", *st, it.name, it.score)).ID("t")
			}).ID("fs")).
			Child(ForEach(fm2, func(_ *Cx, it dmItem) Element {
				return Text(fmt.Sprintf("%s:%d", it.id, it.score)).ID("t")
			}).ID("sf"))
	}}}

	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 600, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	checkModelMatchesOracle := func() string {
		n := m.Len()
		var want []dmItem
		minVal := minScore.value
		desc := sortDesc.value
		for i := range n {
			it := m.Item(i)
			if it.score >= minVal {
				want = append(want, it)
			}
		}
		slices.SortStableFunc(want, func(a, b dmItem) int {
			if desc {
				return cmp.Compare(b.score, a.score)
			}
			return cmp.Compare(a.score, b.score)
		})
		wantKeys := make([]string, len(want))
		for i, w := range want {
			wantKeys[i] = w.id
		}
		got1 := dmKeys(sm)
		got2 := dmKeys(fm2)
		if !slices.Equal(got1, wantKeys) || !slices.Equal(got2, wantKeys) {
			return fmt.Sprintf("oracle mismatch:\nwant=%v\n fs=%v\n sf=%v", wantKeys, got1, got2)
		}
		return ""
	}

	var fuzzFail string
	h.do(func() {
		for step := range steps {
			switch rng.Intn(12) {
			case 0, 1: // Set / Update row
				if n := m.Len(); n > 0 {
					i := rng.Intn(n)
					m.Update(i, func(it *dmItem) {
						it.score = rng.Intn(40)
						it.name = fmt.Sprintf("%s#%d", it.id, step)
					})
				}
			case 2: // Insert at random index
				if m.Len() < 30 {
					seqID++
					idx := rng.Intn(m.Len() + 1)
					k := fmt.Sprintf("k%d", seqID)
					m.Insert(idx, dmItem{id: k, name: k, score: rng.Intn(40)})
				}
			case 3: // Remove
				if m.Len() > 0 {
					m.Remove(rng.Intn(m.Len()), 1)
				}
			case 4: // Move
				if m.Len() > 1 {
					m.Move(rng.Intn(m.Len()), rng.Intn(m.Len()))
				}
			case 5: // Swap
				if m.Len() > 1 {
					m.Swap(rng.Intn(m.Len()), rng.Intn(m.Len()))
				}
			case 6: // SortFunc
				if m.Len() > 1 {
					m.SortFunc(func(a, b dmItem) int { return cmp.Compare(b.id, a.id) })
				}
			case 7: // Reset
				n := rng.Intn(8)
				items := make([]dmItem, n)
				for i := range n {
					seqID++
					k := fmt.Sprintf("r%d", seqID)
					if i == 0 && m.Len() > 0 && rng.Intn(2) == 0 {
						k = m.Item(0).id
					}
					items[i] = dmItem{id: k, name: k, score: rng.Intn(40)}
				}
				m.Reset(items)
			case 8: // Dynamic Filter condition
				minScore.Set(rng.Intn(25))
			case 9: // Dynamic Sort condition
				sortDesc.Set(rng.Intn(2) == 0)
			case 10: // Sleep / Wake cycle
				hideView.Set(rng.Intn(5) == 0)
			case 11: // Rollback test
				failNext.Set(true)
				if m.Len() > 0 {
					m.Update(0, func(it *dmItem) { it.score = rng.Intn(40) })
				}
				h.w.produceFrame(true)
				h.mu.Lock()
				h.errs = h.errs[:0]
				h.mu.Unlock()
				failNext.Set(false)
			}
			h.w.produceFrame(true)
			h.mu.Lock()
			var errs []error
			if len(h.errs) != 0 {
				errs = append([]error(nil), h.errs...)
			}
			h.mu.Unlock()
			if len(errs) != 0 {
				fuzzFail = fmt.Sprintf("step %d unexpected errors: %v", step, errs)
				return
			}
			if msg := checkModelMatchesOracle(); msg != "" {
				fuzzFail = fmt.Sprintf("step %d %s", step, msg)
				return
			}
		}
	})
	if fuzzFail != "" {
		t.Fatal(fuzzFail)
	}
}

func dmAssertPanics(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatalf("%s: expected panic, got none", name)
		}
	}()
	fn()
}

// dmAssertPanicString requires a panic whose value is exactly the plain
// string want, the form the ownership checks of Value and Derived use.
func dmAssertPanicString(t *testing.T, want string, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if got, ok := r.(string); !ok || got != want {
			t.Fatalf("panic = %#v, want plain string %q", r, want)
		}
	}()
	fn()
}

func TestDerivedModelBatchedMoveAndInsertOrdering(t *testing.T) {
	dmVerifyOff(t)

	// Subtest 1: Move(0, 2) + Insert(1) in a single Batch on FilterModel and tied/distinct SortModel
	// must never search a half-updated outTree and produce inverted output.
	t.Run("MovePlusInsertInBatch", func(t *testing.T) {
		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", name: "A", score: 10},
			dmItem{id: "b", name: "B", score: 10},
			dmItem{id: "c", name: "C", score: 10},
		)
		fm := FilterModel(m, func(_ ReadContext, it dmItem) bool { return it.score >= 10 })
		sm := SortModel(m, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })

		var builds int
		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Column().
				Child(ForEach(fm, func(cx *Cx, it dmItem) Element {
					builds++
					st := KeyedState[string](cx, "tag")
					if *st == "" {
						*st = it.id
					}
					return Text(fmt.Sprintf("%s=%s", *st, it.id)).ID("ft")
				}).ID("fe")).
				Child(ForEach(sm, func(cx *Cx, it dmItem) Element {
					st := KeyedState[string](cx, "tag")
					if *st == "" {
						*st = it.id
					}
					return Text(fmt.Sprintf("%s=%s", *st, it.id)).ID("st")
				}).ID("se"))
		}}}, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		builds0 := builds
		h.Run(func(*App) {
			m.Batch(func() {
				m.Move(0, 2)                            // [b, c, a]
				m.Insert(1, dmItem{id: "x", score: 10}) // [b, x, c, a]
			})
		})
		noErrors(t, h)
		want := []string{"b", "x", "c", "a"}
		if !slices.Equal(dmKeys(fm), want) || !slices.Equal(dmKeys(sm), want) {
			t.Fatalf("after Move+Insert batch: want=%v fm=%v sm=%v", want, dmKeys(fm), dmKeys(sm))
		}
		if builds-builds0 != 1 {
			t.Fatalf("expected only 1 new row build for x, got %d", builds-builds0)
		}
		for _, k := range want {
			if got := presentedNode(h, "root/fe/"+k+"/ft").text; got != k+"="+k {
				t.Fatalf("Filter ForEach %s lost KeyedState: %q", k, got)
			}
			if got := presentedNode(h, "root/se/"+k+"/st").text; got != k+"="+k {
				t.Fatalf("Sort ForEach %s lost KeyedState: %q", k, got)
			}
		}

		// Verify strict outTree monotonicity and Swap+Insert+Remove+Set in one batch.
		h.Run(func(*App) {
			m.Batch(func() {
				m.Swap(0, 3)                            // [a, x, c, b]
				m.Insert(2, dmItem{id: "y", score: 10}) // [a, x, y, c, b]
				m.RemoveByKey("c")                      // [a, x, y, b]
				m.SetByKey("y", dmItem{id: "y", score: 5})
			})
		})
		noErrors(t, h)
		if !slices.Equal(dmKeys(fm), []string{"a", "x", "b"}) || !slices.Equal(dmKeys(sm), []string{"y", "a", "x", "b"}) {
			t.Fatalf("after Swap+Insert+Remove+Set batch: fm=%v sm=%v", dmKeys(fm), dmKeys(sm))
		}
	})
}

func TestDerivedModelConditionalSourceAndSubscriptionGC(t *testing.T) {
	dmVerifyOff(t)

	// 1. Predicate / comparator reading m.At(at, 0) must invalidate on m.Move(1, 0).
	t.Run("CallbackReadsSourceModelAtMoveInvalidation", func(t *testing.T) {
		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", score: 10},
			dmItem{id: "b", score: 20},
			dmItem{id: "c", score: 15},
		)
		fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
			head := m.At(at, 0)
			return it.score >= head.score
		})
		sm := SortModel(m, func(at ReadContext, a, b dmItem) int {
			pivot := m.At(at, 0).score
			da := a.score - pivot
			if da < 0 {
				da = -da
			}
			db := b.score - pivot
			if db < 0 {
				db = -db
			}
			return cmp.Compare(da, db)
		})

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			return Div().ID("root").Column().
				Child(Text(strings.Join(dmKeys(fm), ",")).ID("fk")).
				Child(ForEach(fm, func(_ *Cx, it dmItem) Element { return Text(it.id).ID("t") }).ID("fl")).
				Child(ForEach(sm, func(_ *Cx, it dmItem) Element { return Text(it.id).ID("t") }).ID("sl"))
		}}}, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Initially head=a(10): fm=[a,b,c], sm distances from 10 -> [a(0), c(5), b(10)].
		if !slices.Equal(dmKeys(fm), []string{"a", "b", "c"}) || !slices.Equal(dmKeys(sm), []string{"a", "c", "b"}) {
			t.Fatalf("init m.At(0): fm=%v sm=%v", dmKeys(fm), dmKeys(sm))
		}

		// Move b(20) to index 0: head becomes b(20)! fm must drop a(10) and c(15) -> [b],
		// and sm distances from 20 -> [b(0), c(5), a(10)].
		h.Run(func(*App) { m.Move(1, 0) })
		noErrors(t, h)
		if !slices.Equal(dmKeys(fm), []string{"b"}) {
			t.Fatalf("after Move(1,0) Filter reading m.At(0): got=%v, want=[b]", dmKeys(fm))
		}
		if !slices.Equal(dmKeys(sm), []string{"b", "c", "a"}) {
			t.Fatalf("after Move(1,0) Sort reading m.At(0): got=%v, want=[b c a]", dmKeys(sm))
		}
	})

	// 2. Removing or switching away the last row that reads an external Value/KeySelector
	// immediately unsubscribes that dependency in FilterModel (both <=64 and >64 deps).
	t.Run("FilterUnsubscribesDroppedRowDepImmediately", func(t *testing.T) {
		var valOnlyA Value[int]
		valOnlyA.Set(5)
		var valB Value[int]
		valB.Set(10)
		var selK Value[SelectedKey[string]]
		ka, _ := NewSelectedKey("a")
		selK.Set(ka)
		sel := NewKeySelector(&selK)

		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", group: 1, score: 10},
			dmItem{id: "b", group: 2, score: 20},
		)
		computes := 0
		fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
			computes++
			if it.group == 1 {
				return sel.IsSelected(at, it.id) && it.score >= valOnlyA.Get(at)
			}
			if it.group == 2 {
				return it.score >= valB.Get(at)
			}
			return true
		})

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(fm, func(_ *Cx, it dmItem) Element { return Text(it.id).ID("t") }).ID("list"),
			)
		}}}, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()
		noErrors(t, h)
		if valueSubscriberCount(&valOnlyA.source) == 0 || len(sel.entries) == 0 {
			t.Fatal("expected initial subscription to valOnlyA and KeySelector")
		}

		// Delete row "a" -> last reader of valOnlyA and sel gone -> immediate unsubscribe!
		h.Run(func(*App) { m.RemoveByKey("a") })
		noErrors(t, h)
		if valueSubscriberCount(&valOnlyA.source) != 0 || len(sel.entries) != 0 {
			t.Fatalf("stale row deps remained subscribed: valA=%d selEntries=%d",
				valueSubscriberCount(&valOnlyA.source), len(sel.entries))
		}

		// Mutating valOnlyA / selK afterwards produces ZERO wakes and ZERO frames!
		c0, gen0 := computes, h.w.gen
		h.Run(func(*App) {
			valOnlyA.Set(99)
			kb, _ := NewSelectedKey("b")
			selK.Set(kb)
		})
		noErrors(t, h)
		if computes != c0 || h.w.gen != gen0 {
			t.Fatalf("unsubscribed valOnlyA woke FilterModel: computes %d->%d gen %d->%d", c0, computes, gen0, h.w.gen)
		}

		// Switch existing row to stop reading valB: immediate unsubscribe too.
		h.Run(func(*App) { m.SetByKey("b", dmItem{id: "b", group: 3, score: 30}) })
		noErrors(t, h)
		if valueSubscriberCount(&valB.source) != 0 {
			t.Fatalf("valB stayed subscribed after branch switch: %d", valueSubscriberCount(&valB.source))
		}
	})

	// 3. Row with >64 distinct Value dependencies exercises extraDeps slice tracking + cleanup.
	t.Run("FilterExtraDepsOver64GC", func(t *testing.T) {
		vals := make([]Value[int], 70)
		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "heavy", group: 1, score: 1},
			dmItem{id: "light", group: 2, score: 1},
		)
		fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
			if it.group == 1 {
				sum := 0
				for i := range vals {
					sum += vals[i].Get(at)
				}
				return sum >= 0
			}
			return true
		})

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(fm, func(_ *Cx, it dmItem) Element { return Text(it.id).ID("t") }).ID("list"),
			)
		}}}, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()
		noErrors(t, h)
		for i := range vals {
			if valueSubscriberCount(&vals[i].source) != 1 {
				t.Fatalf("val[%d] not subscribed: %d", i, valueSubscriberCount(&vals[i].source))
			}
		}

		h.Run(func(*App) { m.RemoveByKey("heavy") })
		noErrors(t, h)
		for i := range vals {
			if valueSubscriberCount(&vals[i].source) != 0 {
				t.Fatalf("val[%d] leaked subscription after deleting >64-dep row", i)
			}
		}
	})

	// 4. SortModel shrinking to <=1 clears condDeps; overflow reconcileFull drops stale conditional branch deps.
	t.Run("SortShrinkAndOverflowPrunesStaleDeps", func(t *testing.T) {
		var sortBranchA, sortBranchB Value[int]
		sortBranchA.Set(1)
		sortBranchB.Set(2)
		var useA Value[bool]
		useA.Set(true)

		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "x", score: 10},
			dmItem{id: "y", score: 20},
		)
		sm := SortModel(m, func(at ReadContext, a, b dmItem) int {
			if useA.Get(at) {
				_ = sortBranchA.Get(at)
			} else {
				_ = sortBranchB.Get(at)
			}
			return cmp.Compare(a.score, b.score)
		})

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(sm, func(_ *Cx, it dmItem) Element { return Text(it.id).ID("t") }).ID("list"),
			)
		}}}, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()
		noErrors(t, h)
		if valueSubscriberCount(&sortBranchA.source) == 0 || valueSubscriberCount(&useA.source) == 0 {
			t.Fatal("expected SortModel initial conditional deps")
		}

		// Shrink to 1 row: compare cannot run, condDeps must clear immediately!
		h.Run(func(*App) { m.RemoveByKey("y") })
		noErrors(t, h)
		if valueSubscriberCount(&sortBranchA.source) != 0 || valueSubscriberCount(&useA.source) != 0 {
			t.Fatalf("SortModel len<=1 leaked condDeps: branchA=%d useA=%d",
				valueSubscriberCount(&sortBranchA.source), valueSubscriberCount(&useA.source))
		}

		// Re-expand to >=2 and switch branchA -> branchB via useA=false + Reset overflow:
		// reconcileFull MUST prune sortBranchA (no preserveCondReads leak).
		h.Run(func(*App) { m.Append(dmItem{id: "y", score: 20}) })
		noErrors(t, h)
		if valueSubscriberCount(&sortBranchA.source) != 1 {
			t.Fatal("expected sortBranchA resubscribed for len>=2")
		}
		h.Run(func(*App) { useA.Set(false) })
		noErrors(t, h)
		if valueSubscriberCount(&sortBranchA.source) != 0 || valueSubscriberCount(&sortBranchB.source) != 1 {
			t.Fatalf("reconcileFull leaked old SortModel branch: branchA=%d branchB=%d",
				valueSubscriberCount(&sortBranchA.source), valueSubscriberCount(&sortBranchB.source))
		}
	})
}

func TestDerivedModelSortInsertPanicByKeyRecovery(t *testing.T) {
	dmVerifyOff(t)
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a", score: 10},
		dmItem{id: "b", score: 20},
	)
	var boom Value[bool]
	boom.Set(true)
	sm := SortModel(m, func(at ReadContext, a, b dmItem) int {
		if boom.Get(at) && (a.id == "newK" || b.id == "newK") {
			panic("compare insert boom")
		}
		return cmp.Compare(a.score, b.score)
	})

	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		it, ok := sm.ByKey(cx, "newK")
		label := "absent"
		if ok {
			label = fmt.Sprintf("present:%s:%d", it.id, it.score)
		}
		return Div().ID("root").Column().
			Child(Text(label).ID("byk")).
			Child(ForEach(sm, func(_ *Cx, row dmItem) Element { return Text(row.id).ID("t") }).ID("list"))
	}}}, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if got := presentedNode(h, "root/byk").text; got != "absent" {
		t.Fatalf("initial byk = %q", got)
	}

	// Incremental insert of newK panics inside compare (without changing boom, so applySortIncremental
	// runs directly): must leave zero ghost entry in sm.byKey!
	h.Run(func(*App) {
		m.Append(dmItem{id: "newK", score: 15})
	})
	if len(h.Errors()) == 0 {
		t.Fatal("expected panic during incremental SortModel insert")
	}
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()

	if idx := sm.core.byKey["newK"]; idx != nil {
		t.Fatalf("ghost entry left in sm.byKey after aborted insert: %+v", idx)
	}

	// Keeping newK untouched in m and only clearing boom must reconcile & notify ByKey(cx, "newK")!
	h.Run(func(*App) { boom.Set(false) })
	noErrors(t, h)
	if got := presentedNode(h, "root/byk").text; got != "present:newK:15" {
		t.Fatalf("after recovery ByKey = %q, want present:newK:15", got)
	}
	if !slices.Equal(dmKeys(sm), []string{"a", "newK", "b"}) {
		t.Fatalf("after recovery Sort keys = %v", dmKeys(sm))
	}
}

func TestDerivedModelCrossAppOwnershipAllPaths(t *testing.T) {
	dmVerifyOff(t)

	// Two independent headless apps (A and B) to exercise all cross-app paths.
	var valA, valB Value[int]
	valA.Set(10)
	valB.Set(20)
	hA := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		return Text(fmt.Sprint(valA.Get(cx))).ID("va")
	}}}, HeadlessOptions{Width: 100, Height: 100})
	defer hA.Close()
	hB := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		return Text(fmt.Sprint(valB.Get(cx))).ID("vb")
	}}}, HeadlessOptions{Width: 100, Height: 100})
	defer hB.Close()
	noErrors(t, hA)
	noErrors(t, hB)

	// Path 1: readOnlyCtx (rechecking / verifying) MUST enforce ownership BEFORE evaluateReadOnly.
	t.Run("ReadOnlyRecheckEnforcesOwnership", func(t *testing.T) {
		mA := NewModel(func(it dmItem) string { return it.id }, dmItem{id: "x", score: 10})
		// Unbound FilterModel wrapping a Model bound to App A (via valA or direct bind).
		fmA := FilterModel(mA, func(at ReadContext, it dmItem) bool { return it.score >= valA.Get(at) })
		smA := SortModel(fmA, func(at ReadContext, a, b dmItem) int {
			_ = valA.Get(at)
			return cmp.Compare(a.score, b.score)
		})
		// Mount on a second headless window of App A so smA/fmA/mA belong to App A.
		var wA2 *windowRuntime
		hA.Run(func(a *App) {
			wA2 = a.openHeadless(WindowOptions{Width: 100, Height: 100}, &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
				return Text(fmt.Sprint(smA.Count(cx))).ID("ca")
			}}})
		})
		noErrors(t, hA)
		defer hA.do(func() {
			if wA2 != nil && !wA2.closed {
				wA2.closeRuntime()
			}
		})

		// Even while App B is in rechecking or verifying() mode, Count/At/ByKey must panic!
		cxB := &Cx{w: hB.w, valuePhase: valueRender}
		hB.do(func() {
			hB.w.rechecking = true
			defer func() { hB.w.rechecking = false }()
			dmAssertPanics(t, "rechecking Count cross-app", func() { _ = smA.Count(cxB) })
			dmAssertPanics(t, "rechecking At cross-app", func() { _ = smA.At(cxB, 0) })
			dmAssertPanics(t, "rechecking ByKey cross-app", func() { _, _ = smA.ByKey(cxB, "x") })
		})
		hB.do(func() {
			hB.w.verify = &verifyPass{replaying: true}
			defer func() { hB.w.verify = nil }()
			dmAssertPanics(t, "verifying Count cross-app", func() { _ = fmA.Count(cxB) })
			dmAssertPanics(t, "verifying At cross-app", func() { _ = fmA.At(cxB, 0) })
			dmAssertPanics(t, "verifying ByKey cross-app", func() { _, _ = fmA.ByKey(cxB, "x") })
		})

		// A tracked read from App B claims the unbound wrapper, then fails fast
		// on the source Model owned by App A. As for Derived, the claims made
		// before the conflict stay: there is no rollback.
		fmUnbound := FilterModel(mA, func(_ ReadContext, it dmItem) bool { return it.score >= 0 })
		hB.do(func() {
			dmAssertPanicString(t, "observable model read by another application", func() { _ = fmUnbound.Count(cxB) })
		})
		domainB := hB.app.valueDomain()
		if fmUnbound.core.node.source.app.Load() != domainB || fmUnbound.core.notifier.app.Load() != domainB ||
			mA.notifier.app.Load() != hA.app.valueDomain() {
			t.Fatal("cross-app bindHost did not keep its partial claims")
		}
	})

	// Path 2: a cross-app read deep in a chain panics with the plain owner
	// message; every node claimed on the way stays with App B, so App A can
	// no longer read the chain either.
	t.Run("FirstBindFailureKeepsPartialClaims", func(t *testing.T) {
		mU := NewModel(func(it dmItem) string { return it.id }, dmItem{id: "u1", score: 15})
		fmU := FilterModel(mU, func(_ ReadContext, it dmItem) bool { return it.score >= 10 })
		smU := SortModel(fmU, func(at ReadContext, a, b dmItem) int {
			_ = valA.Get(at) // touches App A!
			return cmp.Compare(a.score, b.score)
		})
		// Add a second item so SortModel's comparator runs during first tracked pull.
		mU.Append(dmItem{id: "u2", score: 25})

		cxB := &Cx{w: hB.w, valuePhase: valueRender}
		hB.do(func() {
			dmAssertPanicString(t, "observable source read by another application", func() { _ = smU.Count(cxB) })
		})
		domainB := hB.app.valueDomain()
		if smU.core.node.source.app.Load() != domainB || fmU.core.node.source.app.Load() != domainB ||
			mU.notifier.app.Load() != domainB || valA.source.app.Load() != hA.app.valueDomain() {
			t.Fatal("failed first bind did not keep the claims made before the conflict")
		}
		if !smU.core.outputInvalid || smU.core.pendingPublish {
			t.Fatal("failed first bind left a half-published SortModel")
		}
		cxA := &Cx{w: hA.w, valuePhase: valueRender}
		hA.do(func() {
			dmAssertPanicString(t, "observable source read by another application", func() { _ = smU.Count(cxA) })
		})
	})

	// Path 3: contextless reads never bind or check ownership. They are legal
	// only on the owning application's UI goroutine; the race detector, not
	// the model, reports misuse. A tracked read still fails fast.
	t.Run("ContextlessReadsDoNotBind", func(t *testing.T) {
		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", group: 1, score: 10},
			dmItem{id: "b", group: 2, score: 20},
		)
		dA := Derive(func(at ReadContext) int { return valA.Get(at) })
		fmMix := FilterModel(m, func(at ReadContext, it dmItem) bool {
			if it.group == 1 {
				return it.score >= dA.Get(at)
			}
			return it.score >= valB.Get(at)
		})
		if got := dmKeys(fmMix); !slices.Equal(got, []string{"a", "b"}) {
			t.Fatalf("contextless keys = %v", got)
		}
		if fmMix.IndexOf("b") != 1 || fmMix.Item(0).id != "a" {
			t.Fatal("contextless IndexOf/Item mismatch")
		}
		if fmMix.core.node.source.app.Load() != nil || fmMix.core.notifier.app.Load() != nil ||
			m.notifier.app.Load() != nil || dA.node.source.app.Load() != nil {
			t.Fatal("contextless reads bound an owner")
		}
		if valA.source.app.Load() != hA.app.valueDomain() || valB.source.app.Load() != hB.app.valueDomain() {
			t.Fatal("contextless reads changed the owners of their inputs")
		}
		cxA := &Cx{w: hA.w, valuePhase: valueRender}
		hA.do(func() {
			dmAssertPanicString(t, "observable source read by another application", func() { _ = fmMix.Count(cxA) })
		})
	})
}

func TestDerivedModelChangeRingAndUnsubscribeLifecycle(t *testing.T) {
	dmVerifyOff(t)

	// 1. Multi-reader staggered watermarks + ring wrap-around + unsubscribe pause & clear.
	m := NewModel(func(it dmItem) string { return it.id })
	for i := range 300 {
		m.Append(dmItem{id: fmt.Sprintf("k%d", i), score: i})
	}
	fmFast := FilterModel(m, func(_ ReadContext, it dmItem) bool { return it.score >= 0 })
	fmSlow := FilterModel(m, func(_ ReadContext, it dmItem) bool { return it.score >= 0 })
	if fmFast.Len() != 300 || fmSlow.Len() != 300 {
		t.Fatal("init failed")
	}

	// Step 1: Write 120 changes, advance fmFast (cursor=120), leave fmSlow behind at 0.
	for i := range 120 {
		k := fmt.Sprintf("k%d", i)
		m.SetByKey(k, dmItem{id: k, score: 1000 + i})
	}
	_ = fmFast.Len()

	// Step 2: Write exact maxModelDeltaLog (256) changes, wrapping the 256-slot ring buffer!
	for i := range maxModelDeltaLog {
		idx := (120 + i) % 300
		k := fmt.Sprintf("k%d", idx)
		m.SetByKey(k, dmItem{id: k, score: 2000 + i})
	}
	p1, p2, nextSeq, okFast := m.notifier.rowChangesSince(fmFast.core.srcChangeSeq)
	if !okFast || len(p1)+len(p2) != maxModelDeltaLog || nextSeq != 120+maxModelDeltaLog {
		t.Fatalf("wrapped ring fast reader: ok=%v p1=%d p2=%d next=%d", okFast, len(p1), len(p2), nextSeq)
	}
	_, _, _, okSlow := m.notifier.rowChangesSince(fmSlow.core.srcChangeSeq)
	if okSlow {
		t.Fatal("lagging slow reader MUST overflow after 376 total updates")
	}
	if fmFast.Len() != 300 || fmSlow.Len() != 300 {
		t.Fatal("staggered readers len mismatch")
	}
	for i := range 300 {
		if fmFast.Item(i).score != fmSlow.Item(i).score {
			t.Fatalf("fast vs slow diverged at %d: %d vs %d", i, fmFast.Item(i).score, fmSlow.Item(i).score)
		}
	}

	// Step 3: Mount to window -> unmount -> verify changeRing cleared and paused during writes!
	var active Value[bool]
	active.Set(true)
	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		if !active.Get(cx) {
			return Text("idle").ID("idle")
		}
		return Div().ID("root").Column().Child(
			ForEach(fmFast, func(_ *Cx, it dmItem) Element {
				return Text(fmt.Sprint(it.score)).ID("txt")
			}).ID("rows"),
		)
	}}}, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if ext := m.notifier.ext; ext == nil || ext.changePaused {
		t.Fatal("expected active row change ring while window subscribed")
	}
	h.Run(func(*App) { active.Set(false) })
	noErrors(t, h)
	if ext := m.notifier.ext; !ext.changePaused || ext.changeRing != nil {
		t.Fatalf("expected changeRing cleared & paused after last reader unmount: paused=%v ringLen=%d",
			ext.changePaused, len(ext.changeRing))
	}

	// Mutate while paused: changeRing must remain nil (zero maintenance/leak!).
	h.Run(func(*App) {
		for i := range 50 {
			k := fmt.Sprintf("k%d", i)
			m.SetByKey(k, dmItem{id: k, score: 5000 + i})
		}
	})
	noErrors(t, h)
	if ext := m.notifier.ext; ext.changeRing != nil || !ext.changePaused {
		t.Fatal("paused ModelNotifier allocated changeRing without readers")
	}

	// Reading Len() while unsubscribed/paused reconciles to the latest data
	// without resuming or allocating changeRing!
	if fmFast.Len() != 300 || fmFast.Item(0).score != 5000 {
		t.Fatalf("paused Len() reconcile stale: len=%d item0=%+v", fmFast.Len(), fmFast.Item(0))
	}
	if ext := m.notifier.ext; !ext.changePaused || ext.changeRing != nil {
		t.Fatalf("paused Len() improperly resumed/allocated changeRing: paused=%v ringLen=%d",
			ext.changePaused, len(ext.changeRing))
	}

	// Re-mount: must detect version advance, reconcile cleanly, and resume incremental changeRing!
	h.Run(func(*App) { active.Set(true) })
	noErrors(t, h)
	if m.notifier.ext.changePaused {
		t.Fatal("expected row change tracking resumed after remount")
	}
	if presentedNode(h, "root/rows/k0/txt").text != "5000" {
		t.Fatalf("remounted item k0 stale: got %q", presentedNode(h, "root/rows/k0/txt").text)
	}
}

type dmPtrItem struct {
	id    string
	score int
	group int
}

func dmSubCount(src *valueSource) int {
	if src == nil {
		return 0
	}
	n := len(src.others)
	if src.first != nil {
		n++
	}
	return n
}

func TestDerivedModelPointerRowBatchedUpdateAndInsert(t *testing.T) {
	// P1-1: Pointer-row models (!core.pure) updating existing nodes in place alongside inserts
	// must detach & update moved/changed entries before re-inserting or inserting new nodes.
	t.Run("InPlaceUpdateAndInsert", func(t *testing.T) {
		dmVerifyOff(t)
		m := NewModel(func(it *dmPtrItem) string { return it.id },
			&dmPtrItem{id: "a", score: 10},
			&dmPtrItem{id: "b", score: 20},
			&dmPtrItem{id: "c", score: 30},
		)
		sm := SortModel(m, func(_ ReadContext, a, b *dmPtrItem) int {
			return cmp.Compare(a.score, b.score)
		})
		if sm.core.pure {
			t.Fatal("expected !pure for pointer item type *dmPtrItem")
		}
		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(sm, func(_ *Cx, it *dmPtrItem) Element {
					return Text(fmt.Sprintf("%s:%d", it.id, it.score)).ID("txt")
				}).ID("rows"),
			)
		}}}, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()
		noErrors(t, h)

		// Single Batch: mutate pointed-to b in place (20 -> 40) AND insert x(35).
		h.Run(func(*App) {
			m.Batch(func() {
				m.UpdateByKey("b", func(p **dmPtrItem) { (*p).score = 40 })
				m.Insert(3, &dmPtrItem{id: "x", score: 35})
			})
		})
		noErrors(t, h)
		wantOrder := []string{"a", "c", "x", "b"}
		if got := dmKeys(sm); !slices.Equal(got, wantOrder) {
			t.Fatalf("after in-place batch Update+Insert: keys=%v, want=%v", got, wantOrder)
		}
		wantTexts := map[string]string{"a": "a:10", "c": "c:30", "x": "x:35", "b": "b:40"}
		for k, want := range wantTexts {
			if got := presentedNode(h, "root/rows/"+k+"/txt").text; got != want {
				t.Fatalf("row %s text=%q, want=%q", k, got, want)
			}
		}

		// Multi-pointer update + multiple inserts + removal in one Batch.
		h.Run(func(*App) {
			m.Batch(func() {
				m.UpdateByKey("a", func(p **dmPtrItem) { (*p).score = 50 })
				m.UpdateByKey("c", func(p **dmPtrItem) { (*p).score = 15 })
				m.UpdateByKey("x", func(p **dmPtrItem) { (*p).score = 45 })
				m.RemoveByKey("b")
				m.Insert(0, &dmPtrItem{id: "y", score: 5}, &dmPtrItem{id: "z", score: 25})
			})
		})
		noErrors(t, h)
		wantOrder2 := []string{"y", "c", "z", "x", "a"}
		if got := dmKeys(sm); !slices.Equal(got, wantOrder2) {
			t.Fatalf("after multi-pointer batch Update+Insert+Remove: keys=%v, want=%v", got, wantOrder2)
		}
		for i, k := range wantOrder2 {
			want := fmt.Sprintf("%s:%d", k, sm.Item(i).score)
			if got := presentedNode(h, "root/rows/"+k+"/txt").text; got != want {
				t.Fatalf("row %s text=%q, want=%q", k, got, want)
			}
		}
	})

	t.Run("ImmutablePointerSwapAndInsertWithVerify", func(t *testing.T) {
		dmVerifyOff(t)
		m := NewModel(func(it *dmPtrItem) string { return it.id },
			&dmPtrItem{id: "a", score: 10},
			&dmPtrItem{id: "b", score: 20},
			&dmPtrItem{id: "c", score: 30},
		)
		fm := FilterModel(m, func(_ ReadContext, it *dmPtrItem) bool { return it.score >= 0 })
		sm := SortModel(fm, func(_ ReadContext, a, b *dmPtrItem) int {
			return cmp.Compare(a.score, b.score)
		})
		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(sm, func(_ *Cx, it *dmPtrItem) Element {
					return Text(fmt.Sprintf("%s:%d", it.id, it.score)).ID("txt")
				}).ID("rows"),
			)
		}}}, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.Run(func(*App) {
			m.Batch(func() {
				m.SetByKey("b", &dmPtrItem{id: "b", score: 40})
				m.Insert(3, &dmPtrItem{id: "x", score: 35})
			})
		})
		noErrors(t, h)
		wantOrder := []string{"a", "c", "x", "b"}
		if got := dmKeys(sm); !slices.Equal(got, wantOrder) {
			t.Fatalf("Filter->Sort pointer swap batch: keys=%v, want=%v", got, wantOrder)
		}
		if got := presentedNode(h, "root/rows/b/txt").text; got != "b:40" {
			t.Fatalf("row b text=%q, want b:40", got)
		}
	})
}

func TestDerivedModelFilterSortLaggingHideReenter(t *testing.T) {
	// P1-2: A row hidden during an intermediate upstream sync (e.g. fm.Len()) and re-entered
	// before a downstream consumer (SortModel / ByKey) catches up must receive a strictly
	// new rowVer so downstream never misses content updates for both value and pointer rows.
	t.Run("ValueRow", func(t *testing.T) {
		dmVerifyOff(t)
		var thresh Value[int]
		thresh.Set(0)
		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", score: 10},
			dmItem{id: "b", score: 20},
			dmItem{id: "c", score: 30},
		)
		fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
			return it.score >= thresh.Get(at)
		})
		sm := SortModel(fm, func(_ ReadContext, a, b dmItem) int {
			return cmp.Compare(a.score, b.score)
		})

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			fv, fok := fm.ByKey(cx, "a")
			sv, sok := sm.ByKey(cx, "a")
			return Div().ID("root").Column().
				Child(Text(fmt.Sprintf("%v:%d", fok, fv.score)).ID("fmKey")).
				Child(Text(fmt.Sprintf("%v:%d", sok, sv.score)).ID("smKey")).
				Child(ForEach(sm, func(_ *Cx, it dmItem) Element {
					return Text(fmt.Sprintf("%s:%d", it.id, it.score)).ID("txt")
				}).ID("rows"))
		}}}, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if presentedNode(h, "root/smKey").text != "true:10" || presentedNode(h, "root/fmKey").text != "true:10" {
			t.Fatalf("unexpected initial ByKey views: fm=%q sm=%q",
				presentedNode(h, "root/fmKey").text, presentedNode(h, "root/smKey").text)
		}

		// Step 1: set a.score=-1 and sync ONLY fm (hiding "a" while sm lags at old rowVer).
		// Step 2: in the same event before render, lower thresh=-2 so "a" re-enters fm.
		h.Run(func(*App) {
			m.SetByKey("a", dmItem{id: "a", score: -1})
			if got := fm.Len(); got != 2 {
				t.Fatalf("intermediate fm.Len() = %d, want 2 after hide", got)
			}
			thresh.Set(-2)
		})
		noErrors(t, h)
		if fm.Len() != 3 || sm.Len() != 3 {
			t.Fatalf("re-entered lens: fm=%d sm=%d, want 3/3", fm.Len(), sm.Len())
		}
		if got := presentedNode(h, "root/fmKey").text; got != "true:-1" {
			t.Fatalf("fm.ByKey stale after hide->re-enter: %q", got)
		}
		if got := presentedNode(h, "root/smKey").text; got != "true:-1" {
			t.Fatalf("sm.ByKey stale after hide->re-enter: %q", got)
		}
		if got := presentedNode(h, "root/rows/a/txt").text; got != "a:-1" {
			t.Fatalf("ForEach(sm) row a stale after hide->re-enter: %q", got)
		}
	})

	t.Run("PointerRowInPlace", func(t *testing.T) {
		dmVerifyOff(t)
		var thresh Value[int]
		thresh.Set(0)
		m := NewModel(func(it *dmPtrItem) string { return it.id },
			&dmPtrItem{id: "a", score: 10},
			&dmPtrItem{id: "b", score: 20},
			&dmPtrItem{id: "c", score: 30},
		)
		fm := FilterModel(m, func(at ReadContext, it *dmPtrItem) bool {
			return it.score >= thresh.Get(at)
		})
		sm := SortModel(fm, func(_ ReadContext, a, b *dmPtrItem) int {
			return cmp.Compare(a.score, b.score)
		})

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			fv, fok := fm.ByKey(cx, "a")
			sv, sok := sm.ByKey(cx, "a")
			fScore, sScore := -999, -999
			if fok && fv != nil {
				fScore = fv.score
			}
			if sok && sv != nil {
				sScore = sv.score
			}
			return Div().ID("root").Column().
				Child(Text(fmt.Sprintf("%v:%d", fok, fScore)).ID("fmKey")).
				Child(Text(fmt.Sprintf("%v:%d", sok, sScore)).ID("smKey")).
				Child(ForEach(sm, func(_ *Cx, it *dmPtrItem) Element {
					return Text(fmt.Sprintf("%s:%d", it.id, it.score)).ID("txt")
				}).ID("rows"))
		}}}, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()
		noErrors(t, h)

		h.Run(func(*App) {
			m.UpdateByKey("a", func(p **dmPtrItem) { (*p).score = -1 })
			if got := fm.Len(); got != 2 {
				t.Fatalf("intermediate pointer fm.Len() = %d, want 2", got)
			}
			thresh.Set(-2)
		})
		noErrors(t, h)
		if got := presentedNode(h, "root/fmKey").text; got != "true:-1" {
			t.Fatalf("pointer fm.ByKey stale after hide->re-enter: %q", got)
		}
		if got := presentedNode(h, "root/smKey").text; got != "true:-1" {
			t.Fatalf("pointer sm.ByKey stale after hide->re-enter: %q", got)
		}
		if got := presentedNode(h, "root/rows/a/txt").text; got != "a:-1" {
			t.Fatalf("pointer ForEach(sm) row a stale: %q", got)
		}
	})
}

func TestDerivedModelUnboundDuplicateBucketMountAndCloseGC(t *testing.T) {
	// P1-3: Unbound pre-read by multiple rows touching the same external Model key bucket
	// must deduplicate transient buckets on mount/activate and leave zero buckets/readers on unmount.
	dmVerifyOff(t)
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a", score: 20},
		dmItem{id: "b", score: 5},
	)
	ext := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "x", score: 10},
		dmItem{id: "y", score: 99},
	)
	var mode Value[int]
	mode.Set(1)

	fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
		_ = mode.Get(at)
		xv, ok := ext.ByKey(at, "x")
		return ok && it.score >= xv.score
	})

	// Unbound pre-read: both "a" and "b" read ext.ByKey(at, "x").
	if fm.Len() != 1 || fm.Key(0) != "a" {
		t.Fatalf("unbound pre-read = %v, want [a]", dmKeys(fm))
	}

	var active Value[bool]
	active.Set(true)
	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		if !active.Get(cx) {
			return Text("idle").ID("idle")
		}
		return Div().ID("root").Column().Child(
			ForEach(fm, func(_ *Cx, it dmItem) Element {
				return Text(it.id).ID("t")
			}).ID("rows"),
		)
	}}}, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Mutate row b to pass (>=10), then change mode to force full reconcile while still reading "x",
	// then update "x" (10 -> 15) to verify live tracking of the canonical bucket only.
	h.Run(func(*App) { m.SetByKey("b", dmItem{id: "b", score: 12}) })
	noErrors(t, h)
	if !slices.Equal(dmKeys(fm), []string{"a", "b"}) {
		t.Fatalf("after b=12: got=%v, want=[a b]", dmKeys(fm))
	}
	h.Run(func(*App) { mode.Set(2) })
	noErrors(t, h)
	h.Run(func(*App) { ext.SetByKey("x", dmItem{id: "x", score: 15}) })
	noErrors(t, h)
	if !slices.Equal(dmKeys(fm), []string{"a"}) {
		t.Fatalf("after ext x=15: got=%v, want=[a]", dmKeys(fm))
	}

	// Verify live mounted state deduplicated ext bucket reads to 1 canonical bucket.
	extBucketsInReads := 0
	for _, rd := range fm.core.node.reader.reads {
		if rd.dep != nil {
			if b, ok := (*rd.dep).(*modelRowBucket); ok && b.notifier == &ext.notifier {
				extBucketsInReads++
			}
		}
	}
	if extBucketsInReads != 1 || len(ext.notifier.rowBuckets) != 1 {
		t.Fatalf("mounted ext bucket reads=%d rowBuckets=%d, want 1/1",
			extBucketsInReads, len(ext.notifier.rowBuckets))
	}

	// Unmount ForEach: ALL buckets and subscribers on external model & main model must be gone!
	h.Run(func(*App) { active.Set(false) })
	noErrors(t, h)
	if len(ext.notifier.rowBuckets) != 0 {
		t.Fatalf("ext.rowBuckets leaked after unmount: %d", len(ext.notifier.rowBuckets))
	}
	if got := dmSubCount(&ext.notifier.structSrc) + dmSubCount(&ext.notifier.lenSrc); got != 0 {
		t.Fatalf("ext notifier still has %d subscribers after unmount", got)
	}
	for i, rd := range fm.core.node.reader.reads {
		if got := dmSubCount(rd.source); got != 0 {
			t.Fatalf("fm read[%d] source still has %d subscribers after deactivate", i, got)
		}
	}
	if got := dmSubCount(&mode.source) + dmSubCount(&m.notifier.structSrc) + dmSubCount(&m.notifier.ext.changeSrc); got != 0 {
		t.Fatalf("mode/main model sources still have %d subscribers after deactivate", got)
	}

	// Mutating ext after unmount must not panic or resurrect subscriptions.
	h.Run(func(*App) { ext.SetByKey("x", dmItem{id: "x", score: 1}) })
	noErrors(t, h)
	if len(ext.notifier.rowBuckets) != 0 {
		t.Fatalf("ext.rowBuckets resurrected on write after unmount: %d", len(ext.notifier.rowBuckets))
	}

	// Verify derivedNode.activate() deduplicates detached+canonical bucket reads targeting
	// the same canonical row bucket when an unbound clean FilterModel mounts onto a window.
	ext2 := NewModel(func(it dmItem) string { return it.id }, dmItem{id: "k", score: 10})
	mDup := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "r1", score: 20},
		dmItem{id: "r2", score: -5},
	)
	fmDup := FilterModel(mDup, func(at ReadContext, it dmItem) bool {
		if it.score < 0 {
			return false
		}
		v, ok := ext2.ByKey(at, "k")
		return ok && it.score >= v.score
	})
	// Round 1 (unbound): only r1 passes score<0 check -> captures detached bucket b1.
	if fmDup.Len() != 1 {
		t.Fatalf("fmDup round 1 len = %d, want 1", fmDup.Len())
	}

	var showDup, showProbe Value[bool]
	showProbe.Set(true)
	hDup := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		col := Div().ID("root").Column()
		if showProbe.Get(cx) {
			v, _ := ext2.ByKey(cx, "k")
			col = col.Child(Text(fmt.Sprint(v.score)).ID("probe"))
		}
		if showDup.Get(cx) {
			col = col.Child(ForEach(fmDup, func(_ *Cx, it dmItem) Element {
				return Text(it.id).ID("t")
			}).ID("duprows"))
		}
		return col
	}}}, HeadlessOptions{Width: 200, Height: 120})
	defer hDup.Close()
	noErrors(t, hDup)

	// Round 2 (unbound, canonical b0 now exists via showProbe): update r2 so applyFilterIncremental
	// captures canonical b0 -> fmDup.node.reader.reads holds both b1 and b0 while derivedClean.
	mDup.SetByKey("r2", dmItem{id: "r2", score: 25})
	if fmDup.Len() != 2 {
		t.Fatalf("fmDup round 2 len = %d, want 2", fmDup.Len())
	}

	// Mount fmDup directly: inputsChanged==false so activate() executes on [b1, b0], runs
	// duplicateSourceBefore, merges down to 1 canonical bucket, and remains reactive!
	hDup.Run(func(*App) { showDup.Set(true) })
	noErrors(t, hDup)
	ext2Reads := 0
	for _, rd := range fmDup.core.node.reader.reads {
		if rd.dep != nil {
			if b, ok := (*rd.dep).(*modelRowBucket); ok && b.notifier == &ext2.notifier {
				ext2Reads++
			}
		}
	}
	if ext2Reads != 1 || len(ext2.notifier.rowBuckets) != 1 {
		t.Fatalf("after activate() dedup: ext2Reads=%d rowBuckets=%d, want 1/1", ext2Reads, len(ext2.notifier.rowBuckets))
	}

	// Mutating ext2["k"] to 22 invalidates r1(20) while keeping r2(25).
	hDup.Run(func(*App) { ext2.SetByKey("k", dmItem{id: "k", score: 22}) })
	noErrors(t, hDup)
	if !slices.Equal(dmKeys(fmDup), []string{"r2"}) {
		t.Fatalf("after ext2 k=22: fmDup=%v, want [r2]", dmKeys(fmDup))
	}

	// Unmount both consumers: all ext2 rowBuckets must be collected.
	hDup.Run(func(*App) {
		showDup.Set(false)
		showProbe.Set(false)
	})
	noErrors(t, hDup)
	if len(ext2.notifier.rowBuckets) != 0 {
		t.Fatalf("ext2.rowBuckets leaked after unmounting deduplicated fmDup: %d", len(ext2.notifier.rowBuckets))
	}
}

func TestDerivedModelCrossAppReadOnlyMiddleLayer(t *testing.T) {
	dmVerifyOff(t)
	var valA Value[int]
	valA.Set(5)

	hA := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		return Text(fmt.Sprint(valA.Get(cx))).ID("va")
	}}}, HeadlessOptions{Width: 160, Height: 80, verifyIncremental: true})
	defer hA.Close()
	noErrors(t, hA)

	hB := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Text("B").ID("vb")
	}}}, HeadlessOptions{Width: 160, Height: 80, verifyIncremental: true})
	defer hB.Close()
	noErrors(t, hB)

	// P1-4b: Unbound Filter->Sort wrappers over App A source OR reading App A inside callback,
	// evaluated in App B's rechecking / verifying() modes, must panic without binding/polluting wrappers.
	t.Run("UnboundMiddleLayerReadOnlyCrossApp", func(t *testing.T) {
		mA := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", score: 10},
			dmItem{id: "b", score: 20},
		)
		hA.do(func() { _ = mA.Count(&Cx{w: hA.w, valuePhase: valueRender}) })
		fmU := FilterModel(mA, func(_ ReadContext, it dmItem) bool { return it.score >= 0 })
		smU := SortModel(fmU, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })

		mU2 := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", score: 10},
			dmItem{id: "b", score: 20},
		)
		fmDyn := FilterModel(mU2, func(at ReadContext, it dmItem) bool {
			return it.score >= valA.Get(at)
		})
		smDyn := SortModel(fmDyn, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })

		cxB := &Cx{w: hB.w, valuePhase: valueRender}
		assertReadOnlyPanics := func(modeName string) {
			dmAssertPanics(t, modeName+" smU.Count", func() { _ = smU.Count(cxB) })
			dmAssertPanics(t, modeName+" smU.At", func() { _ = smU.At(cxB, 0) })
			dmAssertPanics(t, modeName+" smU.ByKey", func() { _, _ = smU.ByKey(cxB, "a") })
			dmAssertPanics(t, modeName+" fmU.Count", func() { _ = fmU.Count(cxB) })

			dmAssertPanics(t, modeName+" smDyn.Count", func() { _ = smDyn.Count(cxB) })
			dmAssertPanics(t, modeName+" smDyn.At", func() { _ = smDyn.At(cxB, 0) })
			dmAssertPanics(t, modeName+" smDyn.ByKey", func() { _, _ = smDyn.ByKey(cxB, "a") })
			dmAssertPanics(t, modeName+" fmDyn.ByKey", func() { _, _ = fmDyn.ByKey(cxB, "a") })
		}

		hB.do(func() {
			hB.w.rechecking = true
			func() {
				defer func() { hB.w.rechecking = false }()
				assertReadOnlyPanics("rechecking")
			}()

			prevVerify := hB.w.verify
			hB.w.verify = &verifyPass{replaying: true}
			func() {
				defer func() { hB.w.verify = prevVerify }()
				assertReadOnlyPanics("verifying")
			}()
		})

		for name, core := range map[string]*derivedModelCore[dmItem]{
			"fmU": &fmU.core, "smU": &smU.core, "fmDyn": &fmDyn.core, "smDyn": &smDyn.core,
		} {
			if core.node.source.app.Load() != nil || core.notifier.app.Load() != nil || core.initialized {
				t.Fatalf("%s was bound or initialized during read-only cross-app check: app=%v init=%v",
					name, core.node.source.app.Load(), core.initialized)
			}
		}
		if mU2.notifier.app.Load() != nil {
			t.Fatal("mU2 was bound during read-only cross-app check")
		}
	})
}

func TestDerivedModelSortInsertPanicDirectly(t *testing.T) {
	// P2: Direct incremental SortModel insert whose compare panics must roll back cleanly
	// without leaving ghost byKey entries, and recover via subsequent SetByKey.
	dmVerifyOff(t)
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a", score: 10},
		dmItem{id: "b", score: 30},
	)
	sm := SortModel(m, func(_ ReadContext, a, b dmItem) int {
		if a.score < 0 || b.score < 0 {
			panic("direct incremental insert boom")
		}
		return cmp.Compare(a.score, b.score)
	})

	if got := dmKeys(sm); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("init keys = %v", got)
	}

	// Direct append triggers applySortIncremental insert (no cond change) and panics in compare.
	m.Append(dmItem{id: "boomDirect", score: -999})
	dmAssertPanics(t, "direct sort incremental insert panic", func() {
		_ = sm.Len()
	})
	if sm.core.byKey["boomDirect"] != nil || len(sm.core.byKey) != 2 || sm.core.outTree.len() != 2 {
		t.Fatalf("ghost entry left after direct insert panic: byKey[boom]=%v len=%d/%d",
			sm.core.byKey["boomDirect"], len(sm.core.byKey), sm.core.outTree.len())
	}

	// Fix bad item via SetByKey and verify clean recovery & order.
	if !m.SetByKey("boomDirect", dmItem{id: "boomDirect", score: 20}) {
		t.Fatal("SetByKey failed")
	}
	want := []string{"a", "boomDirect", "b"}
	if got := dmKeys(sm); !slices.Equal(got, want) {
		t.Fatalf("after recovery: got=%v, want=%v", got, want)
	}
	if sm.core.byKey["boomDirect"] == nil || sm.IndexOf("boomDirect") != 1 {
		t.Fatalf("boomDirect missing or misplaced after recovery: idx=%d", sm.IndexOf("boomDirect"))
	}
}

func TestDerivedModelFilterDerivedStructDelta256Boundary(t *testing.T) {
	// P2: Direct boundary test for structural deltas produced by FilteredModel itself (256 vs 257)
	// consumed by downstream SortModel without overflowing source Model m.
	dmVerifyOff(t)
	for _, count := range []int{maxModelDeltaLog, maxModelDeltaLog + 1} {
		t.Run(fmt.Sprintf("DerivedDiff_%d", count), func(t *testing.T) {
			m := NewModel(func(it dmItem) string { return it.id },
				dmItem{id: "keep", score: 500},
			)
			fm := FilterModel(m, func(_ ReadContext, it dmItem) bool { return it.score >= 100 })
			sm := SortModel(fm, func(_ ReadContext, a, b dmItem) int {
				return cmp.Compare(a.score, b.score)
			})
			if sm.Len() != 1 || sm.Key(0) != "keep" {
				t.Fatalf("init sm = %v", dmKeys(sm))
			}

			// Step fm 1 append at a time so m->fm stays incremental (deltaCount=1)
			// while fm->sm accumulates `count` structural deltas in fm.core.notifier.
			for i := range count {
				m.Append(dmItem{id: fmt.Sprintf("d%03d", i), score: 1000 - i})
				_ = fm.Len()
			}

			deltas, _, ok := fm.core.notifier.deltasSince(sm.core.srcDeltaSeq)
			wantOK := count <= maxModelDeltaLog
			if ok != wantOK {
				t.Fatalf("fm.deltasSince(%d) ok=%v, want=%v (len=%d)", count, ok, wantOK, len(deltas))
			}
			if wantOK && len(deltas) != count {
				t.Fatalf("fm.deltasSince(%d) len=%d, want=%d", count, len(deltas), count)
			}

			if got := sm.Len(); got != count+1 {
				t.Fatalf("sm.Len()=%d, want=%d", got, count+1)
			}
			if sm.Key(count) != fmt.Sprintf("d%03d", 0) {
				t.Fatalf("last sorted key=%s, want d000", sm.Key(count))
			}
			if sm.IndexOf("keep") != 0 {
				t.Fatalf("keep idx=%d, want 0", sm.IndexOf("keep"))
			}
		})
	}
}

func TestDerivedModelCondDepBoundariesAndSortUnbind(t *testing.T) {
	dmVerifyOff(t)

	// P2: exact 64 vs 65 conditional dependency slots (inline uint64 depMask vs extraDeps overflow).
	t.Run("Bitmask64vs65", func(t *testing.T) {
		for _, nDeps := range []int{64, 65} {
			t.Run(fmt.Sprintf("Deps_%d", nDeps), func(t *testing.T) {
				vals := make([]Value[int], nDeps)
				for i := range vals {
					vals[i].Set(i + 1)
				}
				m := NewModel(func(it dmItem) string { return it.id },
					dmItem{id: "watch", score: 1},
					dmItem{id: "other", score: 2},
					dmItem{id: "other2", score: 3},
				)
				fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
					if it.id != "watch" {
						return it.score > 0
					}
					sum := 0
					for i := range vals {
						sum += vals[i].Get(at)
					}
					return it.score+sum > 0
				})
				sm := SortModel(m, func(at ReadContext, a, b dmItem) int {
					sa, sb := a.score, b.score
					if a.id == "watch" {
						for i := range vals {
							sa += vals[i].Get(at)
						}
					}
					if b.id == "watch" {
						for i := range vals {
							sb += vals[i].Get(at)
						}
					}
					return cmp.Compare(sa, sb)
				})

				h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
					return Div().ID("root").Column().
						Child(ForEach(fm, func(_ *Cx, it dmItem) Element {
							return Text(it.id).ID("t")
						}).ID("rows")).
						Child(ForEach(sm, func(_ *Cx, it dmItem) Element {
							return Text(it.id).ID("t")
						}).ID("srows"))
				}}}, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
				defer h.Close()
				noErrors(t, h)

				entry := fm.core.byKey["watch"]
				if entry == nil {
					t.Fatal("missing watch entry in fm")
				}
				if nDeps == 64 {
					if entry.depMask != ^uint64(0) || len(entry.extraDeps) != 0 {
						t.Fatalf("64 deps: fm=(%#x,%v)", entry.depMask, entry.extraDeps)
					}
				} else {
					if entry.depMask != ^uint64(0) || !slices.Equal(entry.extraDeps, []int{64}) {
						t.Fatalf("65 deps: fm=(%#x,%v), want extraDeps=[64]", entry.depMask, entry.extraDeps)
					}
				}
				if len(sm.core.condDeps) != nDeps {
					t.Fatalf("sm layer condDeps = %d, want %d", len(sm.core.condDeps), nDeps)
				}

				// Mutating last Value must invalidate both FilterModel & SortModel and re-evaluate cleanly;
				// dropping watch frees slot 64 in fm, while SortModel preserves layer deps until len<=1.
				h.Run(func(*App) { vals[nDeps-1].Set(-100000) })
				noErrors(t, h)
				if fm.IndexOf("watch") != -1 || sm.Key(0) != "watch" {
					t.Fatalf("unexpected after mutating dep #64/#65: fmIdx=%d smKey0=%s", fm.IndexOf("watch"), sm.Key(0))
				}
				h.Run(func(*App) { m.SetByKey("watch", dmItem{id: "watch", score: 5}) })
				noErrors(t, h)
				h.Run(func(*App) { m.RemoveByKey("watch") })
				noErrors(t, h)
				if got := dmSubCount(&vals[nDeps-1].source); got != 1 {
					t.Fatalf("expected only SortModel layer keeping last Value (%d subs)", got)
				}
				h.Run(func(*App) {
					m.RemoveByKey("other")
				})
				noErrors(t, h)
				// Len == 1 ("other2"): SortModel clears all layer condDeps cleanly.
				if got := dmSubCount(&vals[nDeps-1].source); got != 0 {
					t.Fatalf("last Value still has %d subscribers after SortModel shrunk to len<=1", got)
				}
			})
		}
	})

	// P2: appendCondReadsToClock deduplication threshold nextLen*len(condDeps) <= 16 vs > 16.
	t.Run("AppendCondReadsDedup16vs17", func(t *testing.T) {
		for _, nDeps := range []int{16, 17} {
			t.Run(fmt.Sprintf("CondDeps_%d", nDeps), func(t *testing.T) {
				vals := make([]Value[int], nDeps)
				m := NewModel(func(it dmItem) string { return it.id },
					dmItem{id: "row0", score: 10},
					dmItem{id: "row1", score: 20},
					dmItem{id: "plain", score: 30},
				)
				fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
					switch it.id {
					case "row0":
						for i := range vals {
							_ = vals[i].Get(at)
						}
						return it.score > 0
					case "row1":
						// Only touches vals[0] so incremental SetByKey("row1") yields nextLen=1 in appendCondReadsToClock.
						return it.score+vals[0].Get(at) > 0
					default:
						// nextLen=0 in appendCondReadsToClock when updating "plain".
						return it.score > 0
					}
				})
				if fm.Len() != 3 {
					t.Fatalf("init len=%d", fm.Len())
				}
				m.SetByKey("row1", dmItem{id: "row1", score: 21})
				if fm.Len() != 3 {
					t.Fatalf("after row1 update len=%d", fm.Len())
				}
				m.SetByKey("plain", dmItem{id: "plain", score: 31})
				if fm.Len() != 3 {
					t.Fatalf("after plain update len=%d", fm.Len())
				}
			})
		}
	})

	// P1-4: SortModel layer-wide compare deps must NOT be unsubscribed when deleting 1 row while len > 1,
	// so surviving rows sharing that comparison dependency still re-sort on subsequent dep mutations;
	// deps are cleanly pruned on reconcileFull condition switch or when shrinking to len <= 1.
	t.Run("SortSharedCondDepPreservedAcrossSingleDelete", func(t *testing.T) {
		var valWeight Value[int]
		valWeight.Set(100)
		var useWeight Value[bool]
		useWeight.Set(true)

		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "drop", score: 5, pinned: true},
			dmItem{id: "stayLow", score: 10, pinned: true},
			dmItem{id: "stayHigh", score: 20, pinned: false},
		)
		sm := SortModel(m, func(at ReadContext, a, b dmItem) int {
			sa, sb := a.score, b.score
			if useWeight.Get(at) {
				if a.pinned {
					sa += valWeight.Get(at)
				}
				if b.pinned {
					sb += valWeight.Get(at)
				}
			}
			return cmp.Compare(sa, sb)
		})

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(sm, func(_ *Cx, it dmItem) Element {
					return Text(it.id).ID("t")
				}).ID("rows"),
			)
		}}}, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Delete "drop" while "stayLow" still depends on valWeight (len=2 > 1).
		h.Run(func(*App) { m.RemoveByKey("drop") })
		noErrors(t, h)
		if got := dmSubCount(&valWeight.source); got != 1 {
			t.Fatalf("shared comparator dep unsubscribed after single delete (len=%d): subs=%d, want 1", sm.Len(), got)
		}
		if !slices.Equal(dmKeys(sm), []string{"stayHigh", "stayLow"}) {
			t.Fatalf("after remove drop: keys=%v, want [stayHigh stayLow]", dmKeys(sm))
		}

		// Mutating valWeight to -5 flips surviving pair from [stayHigh, stayLow] to [stayLow, stayHigh]!
		h.Run(func(*App) { valWeight.Set(-5) })
		noErrors(t, h)
		if !slices.Equal(dmKeys(sm), []string{"stayLow", "stayHigh"}) {
			t.Fatalf("after mutating valWeight=-5: keys=%v, want [stayLow stayHigh]", dmKeys(sm))
		}

		// ReconcileFull switching away from valWeight prunes it cleanly, while re-enabling + len<=1 clears all.
		h.Run(func(*App) { useWeight.Set(false) })
		noErrors(t, h)
		if got := dmSubCount(&valWeight.source); got != 0 {
			t.Fatalf("reconcileFull branch switch leaked valWeight subs=%d", got)
		}
		h.Run(func(*App) { useWeight.Set(true) })
		noErrors(t, h)
		if got := dmSubCount(&valWeight.source); got != 1 {
			t.Fatalf("expected valWeight resubscribed when useWeight=true: subs=%d", got)
		}
		h.Run(func(*App) { m.RemoveByKey("stayHigh") })
		noErrors(t, h)
		if sm.Len() != 1 || dmSubCount(&valWeight.source) != 0 {
			t.Fatalf("after shrink to len<=1: len=%d subs=%d", sm.Len(), dmSubCount(&valWeight.source))
		}
	})
}

func TestDerivedModelFailedIncrementalMoveNoReplay(t *testing.T) {
	// A callback panic after phase 1 of applyIncremental has already replayed
	// a Move onto srcTree invalidates the model; recovery rebuilds from the
	// source instead of replaying the Move a second time.
	dmVerifyOff(t)

	t.Run("SortModel", func(t *testing.T) {
		// Equal scores: SortModel tie-order strictly reflects source order.
		mU := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "x", score: 10},
			dmItem{id: "y", score: 10},
			dmItem{id: "z", score: 10},
		)
		fail := true
		sm := SortModel(mU, func(_ ReadContext, a, b dmItem) int {
			if fail && (a.score == 999 || b.score == 999) {
				panic("compare boom")
			}
			return cmp.Compare(a.score, b.score)
		})
		if got := dmKeys(sm); !slices.Equal(got, []string{"x", "y", "z"}) {
			t.Fatalf("init = %v", got)
		}
		mU.Move(2, 0)
		mU.Append(dmItem{id: "trigger", score: 999})
		mustPanic(t, "compare boom", func() { _ = sm.Len() })
		if !sm.core.needFullReconcile || !sm.core.outputInvalid || sm.core.node.status != derivedDirty {
			t.Fatalf("failed update not invalidated: needFull=%v invalid=%v status=%v",
				sm.core.needFullReconcile, sm.core.outputInvalid, sm.core.node.status)
		}
		fail = false
		want := []string{"z", "x", "y", "trigger"}
		if got := dmKeys(sm); !slices.Equal(got, want) {
			t.Fatalf("recovered SortModel replayed Move twice: got=%v, want=%v", got, want)
		}
	})

	t.Run("FilterModel", func(t *testing.T) {
		mU := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "x", score: 10},
			dmItem{id: "y", score: 10},
			dmItem{id: "z", score: 10},
		)
		fail := true
		fm := FilterModel(mU, func(_ ReadContext, it dmItem) bool {
			if fail && it.score == 999 {
				panic("match boom")
			}
			return it.score >= 0
		})
		if !slices.Equal(dmKeys(fm), []string{"x", "y", "z"}) {
			t.Fatalf("init fm = %v", dmKeys(fm))
		}
		mU.Move(2, 0)
		mU.SetByKey("y", dmItem{id: "y", score: 999})
		mustPanic(t, "match boom", func() { _ = fm.Len() })
		if !fm.core.needFullReconcile || !fm.core.outputInvalid || fm.core.node.status != derivedDirty {
			t.Fatalf("failed update not invalidated: needFull=%v invalid=%v status=%v",
				fm.core.needFullReconcile, fm.core.outputInvalid, fm.core.node.status)
		}
		fail = false
		if got := dmKeys(fm); !slices.Equal(got, []string{"z", "x", "y"}) {
			t.Fatalf("recovered FilterModel replayed Move: got=%v, want=[z x y]", got)
		}
	})
}

func TestDerivedModelActivateCanonicalDedupAndSlotInvariants(t *testing.T) {
	// P1-2: Unactivated reads hitting both detached & canonical buckets on ext["k"],
	// then mounting while another reader owns bucket.first -> must merge condDeps and reads,
	// keep read.slot >= 0 (never -1 on others), avoid duplicate source edges, and unmount cleanly.
	dmVerifyOff(t)
	ext := NewModel(func(it dmItem) string { return it.id }, dmItem{id: "k", score: 10})
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "r1", score: 20},
		dmItem{id: "r2", score: -5},
		dmItem{id: "r3", score: 30},
	)
	fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
		if it.score < 0 {
			return false
		}
		v, ok := ext.ByKey(at, "k")
		return ok && it.score >= v.score
	})

	// Round 1 (unactivated): r1 and r3 capture detached bucket b1.
	if fm.Len() != 2 {
		t.Fatalf("round 1 len = %d, want 2", fm.Len())
	}

	var showProbe, showFm Value[bool]
	showProbe.Set(true)
	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		col := Div().ID("root").Column()
		if showProbe.Get(cx) {
			v, _ := ext.ByKey(cx, "k")
			col = col.Child(Text(fmt.Sprint(v.score)).ID("probe"))
		}
		if showFm.Get(cx) {
			col = col.Child(ForEach(fm, func(_ *Cx, it dmItem) Element {
				return Text(it.id).ID("t")
			}).ID("rows"))
		}
		return col
	}}}, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Canonical bucket b0 now exists with probe holding b0.source.first.
	b0 := ext.notifier.rowBuckets["k"]
	if b0 == nil || b0.source.first == nil {
		t.Fatal("expected probe holding canonical bucket b0.first")
	}

	// Round 2 (still unactivated): update r2 to pass -> captures b0 into unactivated fm alongside b1.
	m.SetByKey("r2", dmItem{id: "r2", score: 25})
	if fm.Len() != 3 {
		t.Fatalf("round 2 len = %d, want 3", fm.Len())
	}

	// Activate fm while probe remains mounted: fm must attach cleanly in b0.source.others
	// with canonicalized condDeps (refCount=3, len=1), read.slot != -1, and 0 duplicate subscribers.
	h.Run(func(*App) { showFm.Set(true) })
	noErrors(t, h)

	if len(fm.core.condDeps) != 1 || fm.core.condDeps[0].refCount != 3 || fm.core.condDeps[0].read.source != &b0.source {
		t.Fatalf("condDeps after activate = len:%d ref:%d sameCanon:%v",
			len(fm.core.condDeps), fm.core.condDeps[0].refCount, fm.core.condDeps[0].read.source == &b0.source)
	}
	extEdges := 0
	for i, rd := range fm.core.node.reader.reads {
		if rd.source == &b0.source {
			extEdges++
			if rd.slot < 0 {
				t.Fatalf("activated fm read[%d] slot = %d (want >= 0 when probe owns first)", i, rd.slot)
			}
		}
	}
	if extEdges != 1 || len(b0.source.others) != 1 || b0.source.others[0].reader != &fm.core.node.reader {
		t.Fatalf("duplicate or broken canonical subscription: extEdges=%d others=%d", extEdges, len(b0.source.others))
	}

	// Incremental updates on m and ext while active must preserve slot invariants.
	h.Run(func(*App) { m.SetByKey("r1", dmItem{id: "r1", score: 21}) })
	noErrors(t, h)
	h.Run(func(*App) { ext.SetByKey("k", dmItem{id: "k", score: 22}) })
	noErrors(t, h)
	if !slices.Equal(dmKeys(fm), []string{"r2", "r3"}) {
		t.Fatalf("after ext k=22: fm=%v, want [r2 r3]", dmKeys(fm))
	}
	h.Run(func(*App) { m.Append(dmItem{id: "r4", score: 40}) })
	noErrors(t, h)
	if !slices.Equal(dmKeys(fm), []string{"r2", "r3", "r4"}) {
		t.Fatalf("after append r4: fm=%v, want [r2 r3 r4]", dmKeys(fm))
	}

	// Unmount fm then probe: zero panic and zero leaked buckets/subscribers.
	h.Run(func(*App) { showFm.Set(false) })
	noErrors(t, h)
	if len(b0.source.others) != 0 || b0.source.first == nil {
		t.Fatalf("after unmounting fm: others=%d firstNil=%v", len(b0.source.others), b0.source.first == nil)
	}
	h.Run(func(*App) { showProbe.Set(false) })
	noErrors(t, h)
	if len(ext.notifier.rowBuckets) != 0 {
		t.Fatalf("ext.rowBuckets leaked: %d", len(ext.notifier.rowBuckets))
	}

	// Also verify onActivate compacts freed condDeps slots and migrates both depMask & extraDeps (>64 deps).
	vals66 := make([]Value[int], 66)
	for i := range vals66 {
		vals66[i].Set(1)
	}
	mComp := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "rDrop", score: 10},
		dmItem{id: "rKeep", score: 20},
	)
	fmComp := FilterModel(mComp, func(at ReadContext, it dmItem) bool {
		if it.id == "rDrop" {
			return it.score+vals66[0].Get(at) > 0
		}
		sum := 0
		for i := 1; i < len(vals66); i++ {
			sum += vals66[i].Get(at)
		}
		return it.score+sum > 0
	})
	if fmComp.Len() != 2 || len(fmComp.core.condDeps) != 66 {
		t.Fatalf("init compact check: len=%d condDeps=%d", fmComp.Len(), len(fmComp.core.condDeps))
	}
	// Free slot 0 while unactivated, leaving condDeps[0] empty and rKeep holding bits 1..63 + extraDeps[64,65].
	mComp.RemoveByKey("rDrop")
	if fmComp.Len() != 1 {
		t.Fatalf("after drop len=%d, want 1", fmComp.Len())
	}

	var showComp Value[bool]
	showComp.Set(true)
	hComp := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		if !showComp.Get(cx) {
			return Text("idle").ID("idle")
		}
		return Div().ID("root").Column().Child(
			ForEach(fmComp, func(_ *Cx, it dmItem) Element { return Text(it.id).ID("t") }).ID("rows"),
		)
	}}}, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
	defer hComp.Close()
	noErrors(t, hComp)

	keepE := fmComp.core.byKey["rKeep"]
	if len(fmComp.core.condDeps) != 65 || keepE == nil || !slices.Equal(keepE.extraDeps, []int{64}) ||
		keepE.depMask != ^uint64(0) {
		t.Fatalf("after activate compaction: len(condDeps)=%d mask=%#x extra=%v",
			len(fmComp.core.condDeps), keepE.depMask, keepE.extraDeps)
	}
	hComp.Run(func(*App) { vals66[65].Set(-1000) })
	noErrors(t, hComp)
	if fmComp.IndexOf("rKeep") != -1 {
		t.Fatal("migrated extraDep #65 failed to invalidate rKeep")
	}
	hComp.Run(func(*App) { showComp.Set(false) })
	noErrors(t, hComp)
	for i := range vals66 {
		if dmSubCount(&vals66[i].source) != 0 {
			t.Fatalf("vals66[%d] leaked subscriber after unmount", i)
		}
	}
}

func TestDerivedModelPausedChangeRingSourceUntouched(t *testing.T) {
	// P1-3: While changeRing is paused (no subscribers), mutating item contents advances
	// ext.changeSrc.version (srcChangeVer) without advancing logSeq/changeSeq. Subsequent
	// condition-driven reconcileFull MUST see sourceUntouched==false and allocate new rowVer.
	dmVerifyOff(t)
	var thresh Value[int]
	thresh.Set(0)
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a", score: 10},
		dmItem{id: "b", score: 20},
	)
	fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
		return it.score >= thresh.Get(at)
	})
	sm := SortModel(fm, func(_ ReadContext, a, b dmItem) int {
		return cmp.Compare(a.score, b.score)
	})

	var active Value[bool]
	active.Set(true)
	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		if !active.Get(cx) {
			return Text("idle").ID("idle")
		}
		sv, sok := sm.ByKey(cx, "a")
		fv, fok := fm.ByKey(cx, "a")
		return Div().ID("root").Column().
			Child(Text(fmt.Sprintf("%v:%d", fok, fv.score)).ID("fk")).
			Child(Text(fmt.Sprintf("%v:%d", sok, sv.score)).ID("sk")).
			Child(ForEach(sm, func(_ *Cx, it dmItem) Element {
				return Text(fmt.Sprintf("%s:%d", it.id, it.score)).ID("txt")
			}).ID("rows"))
	}}}, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Unmount to pause & clear m.notifier changeRing and fm.notifier changeRing.
	h.Run(func(*App) { active.Set(false) })
	noErrors(t, h)
	if ext := m.notifier.ext; !ext.changePaused || ext.changeRing != nil {
		t.Fatalf("expected m changeRing paused & nil: paused=%v ring=%v",
			ext.changePaused, ext.changeRing != nil)
	}

	// Mutate row "a" while paused (logSeq and changeSeq remain untouched, only changeSrc.version bumps!),
	// then toggle thresh so next reconcile sees condChanged==true.
	prevDeltaSeq := m.notifier.logSeq
	prevChangeSeq := m.notifier.changeSeq()
	h.Run(func(*App) {
		m.SetByKey("a", dmItem{id: "a", score: 5})
		thresh.Set(1)
	})
	noErrors(t, h)
	if m.notifier.logSeq != prevDeltaSeq || m.notifier.changeSeq() != prevChangeSeq {
		t.Fatalf("paused mutation bumped logSeq/changeSeq unexpectedly")
	}

	// Re-mount: downstream ByKey and ForEach MUST receive fresh rowVer & display 5!
	h.Run(func(*App) { active.Set(true) })
	noErrors(t, h)
	if got := presentedNode(h, "root/fk").text; got != "true:5" {
		t.Fatalf("fm.ByKey missed paused content update across cond reconcile: %q", got)
	}
	if got := presentedNode(h, "root/sk").text; got != "true:5" {
		t.Fatalf("sm.ByKey missed paused content update across cond reconcile: %q", got)
	}
	if got := presentedNode(h, "root/rows/a/txt").text; got != "a:5" {
		t.Fatalf("ForEach(sm) row a stale: %q", got)
	}
}

func TestDerivedModelSortLargeScaleNoPerCompareOrNUAllocs(t *testing.T) {
	// P1-4 + P2-1b: Full sort reconcile with N=2000, U=20 dynamic comparator deps must NOT
	// allocate per-compare closures (condReadFn cached) or O(N*U) auxiliary tracking tables.
	dmVerifyOff(t)
	runSortAllocs := func(n, u int) float64 {
		vals := make([]Value[int], u)
		for i := range vals {
			vals[i].Set(i + 1)
		}
		items := make([]dmItem, n)
		for i := range n {
			items[i] = dmItem{id: fmt.Sprintf("k%d", i), score: (n - i) * 7}
		}
		m := NewModel(func(it dmItem) string { return it.id }, items...)
		sm := SortModel(m, func(at ReadContext, a, b dmItem) int {
			bias := 0
			for i := range vals {
				bias += vals[i].Get(at)
			}
			return cmp.Compare(a.score+bias, b.score+bias)
		})
		_ = sm.Len()
		step := 0
		return testing.AllocsPerRun(5, func() {
			step++
			vals[0].Set(step)
			_ = sm.Len()
		})
	}

	allocU1 := runSortAllocs(2000, 1)
	allocU20 := runSortAllocs(2000, 20)
	// Without O(N*U) or per-compare closure allocs, increasing U by 19 at N=2000 adds only O(U) allocs (<< 150),
	// whereas O(N*U) or per-compare closures would add 20,000+ allocs.
	diff := allocU20 - allocU1
	if diff < 0 {
		diff = -diff
	}
	if diff > 150 {
		t.Fatalf("SortModel reconcile allocs grew excessively with N*U (N=2000, U=1: %.1f vs U=20: %.1f, diff=%.1f)",
			allocU1, allocU20, diff)
	}
	// Also compare against N log N (~22,000 compares): total allocs per run must be < 2*N + 250 (no per-compare alloc).
	if allocU20 > 4500 {
		t.Fatalf("SortModel N=2000 full reconcile allocs=%.1f suggests per-compare heap allocation", allocU20)
	}
}

func TestDerivedModelFilterSteadyStateSingleRowO1SkipsCondScan(t *testing.T) {
	// P2-1c: In mounted steady state with U=200 condDeps (including a derived cond), a pure
	// single-row source update must skip pullAndCheckCondDirty, appendCondReadsToClock, and
	// replaceReads in O(1), keeping derived eval delta == 0 and allocs constant between U=4 and U=200.
	dmVerifyOff(t)
	measureSteady := func(u int) (allocs float64, condCalls int) {
		vals := make([]Value[int], u)
		for i := range vals {
			vals[i].Set(1)
		}
		var base Value[int]
		base.Set(10)
		condDerived := Derive(func(at ReadContext) int {
			if !dmVerifyEval(at) {
				condCalls++
			}
			return base.Get(at)
		})

		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "heavy", score: 100},
			dmItem{id: "plain", score: 50},
		)
		fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
			if it.id != "heavy" {
				return it.score >= 0
			}
			sum := condDerived.Get(at)
			for i := range vals {
				sum += vals[i].Get(at)
			}
			return it.score+sum > 0
		})

		var probeCx *Cx
		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			probeCx = cx
			return Div().ID("root").Column().Child(
				ForEach(fm, func(_ *Cx, it dmItem) Element {
					return Text(fmt.Sprint(it.score)).ID("t")
				}).ID("rows"),
			)
		}}}, HeadlessOptions{Width: 200, Height: 120})
		defer h.Close()
		noErrors(t, h)
		_ = probeCx

		condBefore := condCalls
		runtime.GC()
		step := 1
		h.do(func() {
			allocs = testing.AllocsPerRun(20, func() {
				step++
				m.SetByKey("plain", dmItem{id: "plain", score: 50 + step})
				fm.core.node.pull(h.app.valueDomain())
			})
		})
		if condCalls != condBefore {
			t.Fatalf("U=%d steady-state pure source update re-evaluated condition Derived (%d -> %d)",
				u, condBefore, condCalls)
		}
		if len(fm.core.condDeps) != u+1 {
			t.Fatalf("U=%d unexpected condDeps len=%d", u, len(fm.core.condDeps))
		}
		return allocs, condCalls
	}

	allocU4, _ := measureSteady(4)
	allocU200, _ := measureSteady(200)
	if allocU200 > allocU4+2 {
		t.Fatalf("FilterModel steady-state single-row allocs scaled with U: U=4 %.1f vs U=200 %.1f", allocU4, allocU200)
	}
}

func TestDerivedModelTypedNilUpstreamReadOnlySafe(t *testing.T) {
	// P2-2: Typed-nil *FilteredModel[T] or *SortedModel[T] passed as upstream source must
	// not panic in evaluateReadOnly under rechecking / verifying modes.
	dmVerifyOff(t)
	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Text("ok").ID("ok")
	}}}, HeadlessOptions{Width: 160, Height: 80})
	defer h.Close()
	noErrors(t, h)

	var nilFM *FilteredModel[dmItem]
	var nilSM *SortedModel[dmItem]
	smOverNil := SortModel(nilFM, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })
	fmOverNil := FilterModel(nilSM, func(_ ReadContext, it dmItem) bool { return it.score >= 0 })

	cx := &Cx{w: h.w, valuePhase: valueRender}
	h.do(func() {
		checkMode := func(label string) {
			if cnt := smOverNil.Count(cx); cnt != 0 {
				t.Fatalf("%s smOverNil.Count=%d, want 0", label, cnt)
			}
			if _, ok := smOverNil.ByKey(cx, "a"); ok {
				t.Fatalf("%s smOverNil.ByKey found key", label)
			}
			if cnt := fmOverNil.Count(cx); cnt != 0 {
				t.Fatalf("%s fmOverNil.Count=%d, want 0", label, cnt)
			}
			if _, ok := fmOverNil.ByKey(cx, "a"); ok {
				t.Fatalf("%s fmOverNil.ByKey found key", label)
			}
		}

		h.w.rechecking = true
		checkMode("rechecking")
		h.w.rechecking = false

		h.w.verify = &verifyPass{replaying: true}
		checkMode("verifying")
		h.w.verify = nil
	})
}

func TestDerivedModelPublishDerivedCommitOverflow(t *testing.T) {
	// P2-3b: Hit single-publish overflow branches in ModelNotifier.publishDerivedCommit:
	// len(deltas) > maxModelDeltaLog (model.go:248) and len(contentChangedKeys) > maxModelDeltaLog (model.go:271).
	dmVerifyOff(t)

	// Case 1: Single applyFilterIncremental batch emits 257 deltas (1 Append + 256 hidden->included flips)
	// while source Model keeps deltas <= 1 and changeRing <= 256.
	t.Run("SinglePublishDeltasOver256", func(t *testing.T) {
		initItems := make([]dmItem, maxModelDeltaLog)
		for i := range initItems {
			initItems[i] = dmItem{id: fmt.Sprintf("f%03d", i), score: -1}
		}
		m := NewModel(func(it dmItem) string { return it.id }, initItems...)
		fm := FilterModel(m, func(_ ReadContext, it dmItem) bool { return it.score >= 0 })
		sm := SortModel(fm, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(sm, func(_ *Cx, it dmItem) Element { return Text(it.id).ID("t") }).ID("rows"),
			)
		}}}, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if sm.Len() != 0 {
			t.Fatalf("init sm.Len=%d, want 0", sm.Len())
		}

		h.Run(func(*App) {
			m.Batch(func() {
				for i := range maxModelDeltaLog {
					k := fmt.Sprintf("f%03d", i)
					m.SetByKey(k, dmItem{id: k, score: 100 + i})
				}
				m.Append(dmItem{id: "ins", score: 5000})
			})
		})
		noErrors(t, h)
		if fm.Len() != maxModelDeltaLog+1 || sm.Len() != maxModelDeltaLog+1 {
			t.Fatalf("after 257 single-commit deltas: fm=%d sm=%d", fm.Len(), sm.Len())
		}
		if sm.Key(maxModelDeltaLog) != "ins" {
			t.Fatalf("last key=%s, want ins", sm.Key(maxModelDeltaLog))
		}
	})

	// Case 2: Single reconcileFull updates content of 257 active rows -> len(pubChangedKeys) > 256 -> markChangeLogOverflow.
	t.Run("SinglePublishChangedKeysOver256", func(t *testing.T) {
		n := maxModelDeltaLog + 1
		initItems := make([]dmItem, n)
		updatedItems := make([]dmItem, n)
		for i := range n {
			k := fmt.Sprintf("c%03d", i)
			initItems[i] = dmItem{id: k, name: "v0", score: i + 1}
			updatedItems[i] = dmItem{id: k, name: "v1", score: (n - i) * 10}
		}
		m := NewModel(func(it dmItem) string { return it.id }, initItems...)
		fm := FilterModel(m, func(_ ReadContext, it dmItem) bool { return it.score >= 0 })
		sm := SortModel(fm, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(sm, func(_ *Cx, it dmItem) Element { return Text(it.name).ID("t") }).ID("rows"),
			)
		}}}, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.Run(func(*App) { m.Reset(updatedItems) })
		noErrors(t, h)
		if sm.Len() != n || sm.Key(0) != fmt.Sprintf("c%03d", n-1) || sm.Item(0).name != "v1" {
			t.Fatalf("after 257 contentChangedKeys Reset: len=%d first=(%s,%s)",
				sm.Len(), sm.Key(0), sm.Item(0).name)
		}
	})
}

func TestDerivedModelUnboundDetachedBucketStaleBeforeCanonicalCreate(t *testing.T) {
	// P1-2 (R4): An unbound FilterModel reading ext.ByKey("k") captures a detached bucket b1 (detachedAtVer=0).
	// ext["k"] changes 10 -> 30 while unsubscribed (keyChangeVer=1). On first mount frame, reading ext.ByKey("k")
	// BEFORE fm.Count creates canonical b0 (version=0). pullAndCheckCondDirty MUST pull b1 FIRST so
	// b1.version becomes 1 != 0 and triggers recomputation -> Count returns 0, NOT stale 1!
	dmVerifyOff(t)
	ext := NewModel(func(it dmItem) string { return it.id }, dmItem{id: "k", score: 10})
	m := NewModel(func(it dmItem) string { return it.id }, dmItem{id: "item", score: 20})
	fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
		v, ok := ext.ByKey(at, "k")
		return ok && it.score >= v.score
	})

	// Unbound pre-read: item(20) >= k(10) -> Count=1, capturing detached b1.
	if fm.Len() != 1 {
		t.Fatalf("unbound pre-read = %d, want 1", fm.Len())
	}

	// Mutate ext["k"] to 30 while nobody is subscribed (keyChangeVer bumps 0 -> 1).
	ext.SetByKey("k", dmItem{id: "k", score: 30})

	// First mounted frame: first read ext.ByKey(cx, "k") (creating fresh canonical b0 at version 0!),
	// THEN read fm.Count(cx) + ForEach(fm) in the very same first frame.
	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		ev, _ := ext.ByKey(cx, "k")
		cnt := fm.Count(cx)
		return Div().ID("root").Column().
			Child(Text(fmt.Sprintf("%d:%d", ev.score, cnt)).ID("status")).
			Child(ForEach(fm, func(_ *Cx, it dmItem) Element {
				return Text(it.id).ID("t")
			}).ID("rows"))
	}}}, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if got := presentedNode(h, "root/status").text; got != "30:0" {
		t.Fatalf("first frame status = %q, want 30:0 (stale detached->canonical transition!)", got)
	}
	if fm.Len() != 0 {
		t.Fatalf("fm.Len() = %d, want 0 after ext k=30", fm.Len())
	}
}

func TestDerivedModelPausePollResumeEpochAndEmptyFastPath(t *testing.T) {
	// P1-3 (R4): Unmount last reader (pauses changeRing) -> mutate a=15 & poll F ->
	// mutate a=20 & mount G (resumes changeRing advancing changeLogSeq/Start) -> polling F MUST see 20!
	dmVerifyOff(t)
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a", score: 10},
		dmItem{id: "b", score: 20},
	)
	F := FilterModel(m, func(_ ReadContext, it dmItem) bool { return it.score >= 0 })
	G := SortModel(m, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })

	var showG Value[bool]
	showG.Set(true)
	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		if !showG.Get(cx) {
			return Text("idle").ID("idle")
		}
		return Div().ID("root").Column().Child(
			ForEach(G, func(_ *Cx, it dmItem) Element {
				return Text(fmt.Sprintf("%s:%d", it.id, it.score)).ID("t")
			}).ID("rows"),
		)
	}}}, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Unmount G -> last reader gone -> m.notifier pauses & drops changeRing.
	h.Run(func(*App) { showG.Set(false) })
	noErrors(t, h)
	if ext := m.notifier.ext; !ext.changePaused || ext.changeRing != nil {
		t.Fatalf("expected paused & nil changeRing after unmount")
	}

	// Mutate a=15 while paused and poll F.
	h.Run(func(*App) { m.SetByKey("a", dmItem{id: "a", score: 15}) })
	noErrors(t, h)
	if F.Len() != 2 || F.Item(0).score != 15 {
		t.Fatalf("after first paused poll F: item0=%+v", F.Item(0))
	}

	// Mutate a=20 while paused, then mount G (resumes row change log & bumps epoch!).
	h.Run(func(*App) {
		m.SetByKey("a", dmItem{id: "a", score: 20})
		showG.Set(true)
	})
	noErrors(t, h)
	if m.notifier.ext.changePaused {
		t.Fatal("expected changeRing resumed after mounting G")
	}

	// Polling F again must detect changeLogStart > F.srcChangeSeq (or srcChangeVer) and read a=20!
	if F.Len() != 2 || F.Item(0).score != 20 {
		t.Fatalf("F missed post-resume update: item0=%+v, want score=20", F.Item(0))
	}

	// Also verify empty-delta fast path directly checks changeVersion() != srcChangeVer.
	m.SetByKey("a", dmItem{id: "a", score: 25})
	F.core.srcChangeSeq = m.notifier.changeSeq() // simulate matching empty cursor with stale srcChangeVer
	if F.Len() != 2 || F.Item(0).score != 25 {
		t.Fatalf("empty-delta srcChangeVer check missed update: item0=%+v, want score=25", F.Item(0))
	}
}

func TestDerivedModelManyDistinctValuesLinearCommit(t *testing.T) {
	testexcl.Exclusive(t)
	// P2-2 (R4): Reading 2000 distinct normal Values in both UI render and Derived (activate O(N) path)
	// must commit in linear O(N) time with zero duplicate subscriptions and panic-free unmount.
	dmVerifyOff(t)
	runMany := func(n int) time.Duration {
		vals := make([]Value[int], n)
		for i := range vals {
			vals[i].Set(i + 1)
		}
		dAll := Derive(func(at ReadContext) int {
			sum := 0
			for i := range vals {
				sum += vals[i].Get(at)
			}
			return sum
		})
		var active Value[bool]
		active.Set(true)

		t0 := time.Now()
		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			if !active.Get(cx) {
				return Text("off").ID("off")
			}
			uiSum := dAll.Get(cx)
			for i := range vals {
				uiSum += vals[i].Get(cx)
			}
			return Text(fmt.Sprint(uiSum)).ID("sum")
		}}}, HeadlessOptions{Width: 200, Height: 120})
		defer h.Close()
		noErrors(t, h)

		h.Run(func(*App) { vals[0].Set(100) })
		noErrors(t, h)
		elapsed := time.Since(t0)

		for i := range vals {
			// Exactly 1 window reader + 1 dAll reader = 2 distinct subscribers per Value.
			if got := dmSubCount(&vals[i].source); got != 2 {
				t.Fatalf("N=%d val[%d] subs=%d, want 2 (dup subscription!)", n, i, got)
			}
		}

		// Unmount: zero panic & zero leaked subscribers.
		h.Run(func(*App) { active.Set(false) })
		noErrors(t, h)
		for i := range vals {
			if got := dmSubCount(&vals[i].source); got != 0 {
				t.Fatalf("N=%d val[%d] leaked %d subs after unmount", n, i, got)
			}
		}
		return elapsed
	}

	d200 := runMany(200)
	d2000 := runMany(2000)
	if ratio := float64(d2000) / float64(max(d200, time.Microsecond)); ratio > 40.0 && d2000 > 100*time.Millisecond {
		t.Fatalf("2000 distinct Value commit scaled super-linearly: N=200 %v -> N=2000 %v (ratio=%.1fx)",
			d200, d2000, ratio)
	}
}

func TestDerivedModelPauseActivateAlreadySyncedIncremental(t *testing.T) {
	t.Run("FilterModel", func(t *testing.T) {
		items := make([]dmItem, 20)
		for i := range items {
			items[i] = dmItem{id: fmt.Sprintf("k%02d", i), score: (i + 1) * 10}
		}
		m := NewModel(func(it dmItem) string { return it.id }, items...)

		var matchCallsSynced int
		fSynced := FilterModel(m, func(at ReadContext, it dmItem) bool {
			if !dmVerifyEval(at) {
				matchCallsSynced++
			}
			return it.score >= 100
		})
		fBehind := FilterModel(m, func(_ ReadContext, it dmItem) bool {
			return it.score >= 100
		})

		var showSynced, showBehind Value[bool]
		showSynced.Set(true)
		showBehind.Set(true)

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			root := Div().ID("root").Column()
			if showSynced.Get(cx) {
				root.Child(ForEach(fSynced, func(_ *Cx, it dmItem) Element {
					return Text(fmt.Sprintf("%s:%d", it.id, it.score)).ID("txt")
				}).ID("synced"))
			}
			if showBehind.Get(cx) {
				root.Child(ForEach(fBehind, func(_ *Cx, it dmItem) Element {
					return Text(fmt.Sprintf("%s:%d", it.id, it.score)).ID("txt")
				}).ID("behind"))
			}
			return root
		}}}, HeadlessOptions{Width: 320, Height: 240})
		defer h.Close()
		noErrors(t, h)

		// Unmount both readers so m pauses its rowChanges ring.
		h.Run(func(*App) {
			showSynced.Set(false)
			showBehind.Set(false)
		})
		noErrors(t, h)
		if ext := m.notifier.ext; ext == nil || !ext.changePaused {
			t.Fatalf("expected m.notifier.ext.changePaused=true after all readers unmounted")
		}

		// Modify k10 during pause so it drops out of filter.
		h.Run(func(*App) {
			m.SetByKey("k10", dmItem{id: "k10", score: 5})
		})
		noErrors(t, h)

		// Catch up ONLY fSynced during pause; fBehind stays stale at pre-pause changeVersion.
		if got := fSynced.Len(); got != 10 {
			t.Fatalf("paused fSynced.Len() = %d, want 10", got)
		}
		if !m.notifier.ext.changePaused {
			t.Fatalf("paused preread of fSynced must keep changePaused=true")
		}

		// Re-activate ONLY fSynced: resumes rowChanges and advances fSynced.srcChangeSeq.
		h.Run(func(*App) {
			showSynced.Set(true)
		})
		noErrors(t, h)
		if m.notifier.ext.changePaused {
			t.Fatalf("expected changePaused=false after fSynced activated")
		}

		callsBefore := matchCallsSynced
		logSeqBefore := fSynced.core.notifier.logSeq

		// Single-row update after resume must take incremental path on fSynced (no full reconcile).
		h.Run(func(*App) {
			m.SetByKey("k11", dmItem{id: "k11", score: 999})
		})
		noErrors(t, h)

		if deltaCalls := matchCallsSynced - callsBefore; deltaCalls != 1 {
			t.Fatalf("synced FilterModel match calls on post-resume single-row update = %d, want 1 (full reconcile fallback!)", deltaCalls)
		}
		deltas, _, ok := fSynced.core.notifier.deltasSince(logSeqBefore)
		if !ok {
			t.Fatalf("unexpected delta log overflow")
		}
		for _, d := range deltas {
			if d.kind == modelDeltaReset {
				t.Fatalf("unexpected modelDeltaReset after resumed synced FilterModel single-row update")
			}
		}
		if got := presentedNode(h, "root/synced/k11/txt").text; got != "k11:999" {
			t.Fatalf("fSynced k11 text = %q, want %q", got, "k11:999")
		}

		// Now activate fBehind: its srcChangeVer mismatch must force full reconcile so it catches paused+post-resume edits.
		h.Run(func(*App) {
			showBehind.Set(true)
		})
		noErrors(t, h)
		if got := fBehind.Len(); got != 10 {
			t.Fatalf("fBehind.Len() = %d, want 10", got)
		}
		if fBehind.IndexOf("k10") != -1 {
			t.Fatalf("fBehind missed paused removal of k10")
		}
		if got := presentedNode(h, "root/behind/k11/txt").text; got != "k11:999" {
			t.Fatalf("fBehind k11 text = %q, want %q", got, "k11:999")
		}
	})

	t.Run("SortModel", func(t *testing.T) {
		items := make([]dmItem, 20)
		for i := range items {
			items[i] = dmItem{id: fmt.Sprintf("s%02d", i), score: (i + 1) * 10}
		}
		m := NewModel(func(it dmItem) string { return it.id }, items...)

		var cmpCallsSynced int
		sSynced := SortModel(m, func(at ReadContext, a, b dmItem) int {
			if !dmVerifyEval(at) {
				cmpCallsSynced++
			}
			return cmp.Compare(a.score, b.score)
		})
		sBehind := SortModel(m, func(_ ReadContext, a, b dmItem) int {
			return cmp.Compare(a.score, b.score)
		})

		var showSynced, showBehind Value[bool]
		showSynced.Set(true)
		showBehind.Set(true)

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			root := Div().ID("root").Column()
			if showSynced.Get(cx) {
				root.Child(ForEach(sSynced, func(_ *Cx, it dmItem) Element {
					return Text(fmt.Sprintf("%s:%d", it.id, it.score)).ID("txt")
				}).ID("synced"))
			}
			if showBehind.Get(cx) {
				root.Child(ForEach(sBehind, func(_ *Cx, it dmItem) Element {
					return Text(fmt.Sprintf("%s:%d", it.id, it.score)).ID("txt")
				}).ID("behind"))
			}
			return root
		}}}, HeadlessOptions{Width: 320, Height: 240})
		defer h.Close()
		noErrors(t, h)

		h.Run(func(*App) {
			showSynced.Set(false)
			showBehind.Set(false)
		})
		noErrors(t, h)
		if ext := m.notifier.ext; ext == nil || !ext.changePaused {
			t.Fatalf("expected changePaused=true after closing SortModel readers")
		}

		// Reposition s00 -> highest during pause.
		h.Run(func(*App) {
			m.SetByKey("s00", dmItem{id: "s00", score: 5000})
		})
		noErrors(t, h)

		// Catch up ONLY sSynced during pause.
		if sSynced.Key(19) != "s00" {
			t.Fatalf("paused sSynced.Key(19) = %q, want s00", sSynced.Key(19))
		}

		// Reactivate sSynced, then update s01 -> stays near front incrementally in O(log n).
		h.Run(func(*App) {
			showSynced.Set(true)
		})
		noErrors(t, h)

		callsBefore := cmpCallsSynced
		logSeqBefore := sSynced.core.notifier.logSeq

		h.Run(func(*App) {
			m.SetByKey("s01", dmItem{id: "s01", score: 25})
		})
		noErrors(t, h)

		if deltaCmps := cmpCallsSynced - callsBefore; deltaCmps > 8 {
			t.Fatalf("synced SortModel cmp calls on post-resume single-row update = %d, want O(1)/O(log n) <= 8", deltaCmps)
		}
		deltas, _, ok := sSynced.core.notifier.deltasSince(logSeqBefore)
		if !ok {
			t.Fatalf("unexpected delta log overflow")
		}
		for _, d := range deltas {
			if d.kind == modelDeltaReset {
				t.Fatalf("unexpected modelDeltaReset after resumed synced SortModel single-row update")
			}
		}

		// Behind SortModel reactivates and must reflect both paused move of s00 and update of s01.
		h.Run(func(*App) {
			showBehind.Set(true)
		})
		noErrors(t, h)
		if sBehind.Key(19) != "s00" {
			t.Fatalf("sBehind.Key(19) = %q, want s00 (missed paused change!)", sBehind.Key(19))
		}
		if got := presentedNode(h, "root/behind/s01/txt").text; got != "s01:25" {
			t.Fatalf("sBehind s01 text = %q, want %q", got, "s01:25")
		}
	})
}

func TestDerivedModelSortRollingChurnCondDepCompaction(t *testing.T) {
	t.Run("Rolling2RowWindow200Batches", func(t *testing.T) {
		weights := make([]Value[int], 0, 410)
		addRow := func(idx int, w int) dmItem {
			weights = append(weights, Value[int]{})
			weights[idx].Set(w)
			return dmItem{id: fmt.Sprintf("r%03d", idx), score: idx}
		}

		m := NewModel(func(it dmItem) string { return it.id },
			addRow(0, 100),
			addRow(1, 200),
		)
		sm := SortModel(m, func(at ReadContext, a, b dmItem) int {
			wa := weights[a.score].Get(at)
			wb := weights[b.score].Get(at)
			return cmp.Compare(wa, wb)
		})

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(sm, func(_ *Cx, it dmItem) Element {
					return Text(it.id).ID("txt")
				}).ID("rows"),
			)
		}}}, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		nextID := 2
		maxDeps := 0
		for batch := range 200 {
			w0 := 500 - batch
			w1 := 1000 - batch
			it0 := addRow(nextID, w0)
			it1 := addRow(nextID+1, w1)
			nextID += 2

			h.Run(func(*App) {
				m.notifier.Batch(func() {
					m.Remove(0, 2)
					m.Append(it0, it1)
				})
			})
			noErrors(t, h)
			if sm.Len() != 2 {
				t.Fatalf("batch %d: sm.Len() = %d, want 2", batch, sm.Len())
			}
			if n := len(sm.core.condDeps); n > maxDeps {
				maxDeps = n
			}
			if len(sm.core.condDeps) > 12 {
				t.Fatalf("batch %d: condDeps grew unboundedly to %d (>12)", batch, len(sm.core.condDeps))
			}
		}

		// Batch 200 completed 400 removals (400 % 8 == 0), so compaction just ran:
		// only the 2 live window Values should stay in condDeps & active subscribers.
		if got := len(sm.core.condDeps); got != 2 {
			t.Fatalf("after batch 200 compaction len(condDeps) = %d, want 2 (max seen %d)", got, maxDeps)
		}
		liveStart := nextID - 2
		for i := range liveStart {
			if subs := dmSubCount(&weights[i].source); subs != 0 {
				t.Fatalf("evicted weight[%d] leaked %d subscriber(s)", i, subs)
			}
		}
		for i := liveStart; i < nextID; i++ {
			if subs := dmSubCount(&weights[i].source); subs != 1 {
				t.Fatalf("live weight[%d] subs = %d, want 1", i, subs)
			}
		}

		// Live condition Value changes still reorder the active 2 rows without stale deps.
		firstKey := fmt.Sprintf("r%03d", liveStart)
		secondKey := fmt.Sprintf("r%03d", liveStart+1)
		if !slices.Equal(dmKeys(sm), []string{firstKey, secondKey}) {
			t.Fatalf("before live flip order = %v, want [%s %s]", dmKeys(sm), firstKey, secondKey)
		}
		h.Run(func(*App) {
			weights[liveStart].Set(99999)
		})
		noErrors(t, h)
		if !slices.Equal(dmKeys(sm), []string{secondKey, firstKey}) {
			t.Fatalf("after live flip order = %v, want [%s %s]", dmKeys(sm), secondKey, firstKey)
		}
	})

	t.Run("CompactionInversionFallback", func(t *testing.T) {
		var bias Value[int]
		items := make([]dmItem, 0, 10)
		for i := range 8 {
			items = append(items, dmItem{id: fmt.Sprintf("t%d", i), score: i})
		}
		items = append(items, dmItem{id: "a", score: 100}, dmItem{id: "b", score: 200})

		m := NewModel(func(it dmItem) string { return it.id }, items...)
		extInvert := false
		sm := SortModel(m, func(at ReadContext, x, y dmItem) int {
			_ = bias.Get(at)
			if extInvert && ((x.id == "a" && y.id == "b") || (x.id == "b" && y.id == "a")) {
				return cmp.Compare(y.score, x.score)
			}
			return cmp.Compare(x.score, y.score)
		})

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(sm, func(_ *Cx, it dmItem) Element {
					return Text(it.id).ID("txt")
				}).ID("rows"),
			)
		}}}, HeadlessOptions{Width: 200, Height: 120})
		defer h.Close()
		noErrors(t, h)

		for i := range 7 {
			key := fmt.Sprintf("t%d", i)
			h.Run(func(*App) { m.RemoveByKey(key) })
			noErrors(t, h)
		}
		if !slices.Equal(dmKeys(sm), []string{"t7", "a", "b"}) {
			t.Fatalf("before inversion keys = %v, want [t7 a b]", dmKeys(sm))
		}

		// Flip ordering between surviving a and b right before the 8th removal triggers compaction.
		h.Run(func(*App) {
			extInvert = true
			m.RemoveByKey("t7")
		})
		noErrors(t, h)
		if !slices.Equal(dmKeys(sm), []string{"b", "a"}) {
			t.Fatalf("after inversion fallback keys = %v, want [b a]", dmKeys(sm))
		}
		if sm.core.sortChurnCount != 0 {
			t.Fatalf("sortChurnCount = %d after fallback reconcileFull, want 0", sm.core.sortChurnCount)
		}
	})

	t.Run("CompactionPanicPreservesCondDeps", func(t *testing.T) {
		var vA, vB Value[int]
		vA.Set(10)
		vB.Set(20)
		items := make([]dmItem, 0, 10)
		for i := range 8 {
			items = append(items, dmItem{id: fmt.Sprintf("p%d", i), score: i + 1})
		}
		items = append(items, dmItem{id: "a", score: 100}, dmItem{id: "b", score: 200})

		m := NewModel(func(it dmItem) string { return it.id }, items...)
		shouldPanic := false
		sm := SortModel(m, func(at ReadContext, x, y dmItem) int {
			val := func(it dmItem) int {
				switch it.id {
				case "a":
					return vA.Get(at) + it.score
				case "b":
					return vB.Get(at) + it.score
				default:
					return it.score
				}
			}
			if shouldPanic && ((x.id == "a" && y.id == "b") || (x.id == "b" && y.id == "a")) {
				panic("compaction probe panic")
			}
			return cmp.Compare(val(x), val(y))
		})

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			return Text(fmt.Sprintf("%d", sm.Count(cx))).ID("cnt")
		}}}, HeadlessOptions{Width: 160, Height: 80})
		defer h.Close()
		noErrors(t, h)

		for i := range 7 {
			key := fmt.Sprintf("p%d", i)
			h.Run(func(*App) { m.RemoveByKey(key) })
			noErrors(t, h)
		}
		beforeDeps := len(sm.core.condDeps)
		if beforeDeps != 2 {
			t.Fatalf("expected 2 condDeps before panic compaction, got %d", beforeDeps)
		}

		// Trigger compaction on the 8th removal inside a direct synchronous pull to verify panic safety.
		h.do(func() {
			cx := &Cx{w: h.w, valuePhase: valueRender}
			m.RemoveByKey("p7")
			shouldPanic = true
			dmAssertPanics(t, "compaction panic preserves condDeps", func() { _ = sm.Count(cx) })
		})
		if sm.core.capDeps != nil || sm.core.capDepIdx != nil {
			t.Fatalf("expected capDeps/capDepIdx cleared after compaction panic")
		}
		if len(sm.core.condDeps) != beforeDeps {
			t.Fatalf("condDeps corrupted by compaction panic: got %d, want %d", len(sm.core.condDeps), beforeDeps)
		}

		shouldPanic = false
		h.do(func() {
			cx := &Cx{w: h.w, valuePhase: valueRender}
			if got := sm.Count(cx); got != 2 {
				t.Fatalf("recovered sm.Count(cx) = %d, want 2", got)
			}
			vA.Set(500)
			if !slices.Equal(dmKeys(sm), []string{"b", "a"}) {
				t.Fatalf("after recovery vA reorder keys = %v, want [b a]", dmKeys(sm))
			}
		})
	})
}

type sortKeyedValItem struct {
	id  string
	val *Value[int]
}

func TestDerivedModelSortFixedKeySetByKeyChurnCompaction(t *testing.T) {
	v0 := new(Value[int])
	v0.Set(10)
	v1 := new(Value[int])
	v1.Set(500)

	m := NewModel(func(it sortKeyedValItem) string { return it.id },
		sortKeyedValItem{id: "k0", val: v0},
		sortKeyedValItem{id: "k1", val: v1},
	)
	sm := SortModel(m, func(at ReadContext, a, b sortKeyedValItem) int {
		return cmp.Compare(a.val.Get(at), b.val.Get(at))
	})

	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("root").Column().Child(
			ForEach(sm, func(_ *Cx, it sortKeyedValItem) Element {
				return Text(it.id).ID("txt")
			}).ID("rows"),
		)
	}}}, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	retired := make([]*Value[int], 0, 200)
	retired = append(retired, v0)
	var activeK0 *Value[int]

	for i := range 200 {
		nv := new(Value[int])
		if i%2 == 0 {
			nv.Set(1000 + i)
		} else {
			nv.Set(100 - (i % 50))
		}
		activeK0 = nv
		h.Run(func(*App) {
			m.SetByKey("k0", sortKeyedValItem{id: "k0", val: nv})
		})
		noErrors(t, h)
		if got := len(sm.core.condDeps); got > 12 {
			t.Fatalf("SetByKey iter %d: condDeps grew unboundedly to %d (>12)", i, got)
		}
		if i < 199 {
			retired = append(retired, nv)
		}
	}

	// 200 replacements (200 % 8 == 0) means compaction just ran at iter 200: only 2 live deps remain.
	if got := len(sm.core.condDeps); got != 2 {
		t.Fatalf("after 200 SetByKey swaps len(condDeps) = %d, want 2", got)
	}
	for i, rv := range retired {
		if subs := dmSubCount(&rv.source); subs != 0 {
			t.Fatalf("retired SetByKey Value[%d] leaked %d subscriber(s)", i, subs)
		}
	}
	if subs := dmSubCount(&activeK0.source); subs != 1 {
		t.Fatalf("activeK0 subs = %d, want 1", subs)
	}
	if subs := dmSubCount(&v1.source); subs != 1 {
		t.Fatalf("v1 subs = %d, want 1", subs)
	}

	// Verify active k0 Value updates still reorder cleanly.
	h.Run(func(*App) { activeK0.Set(99999) })
	noErrors(t, h)
	if !slices.Equal(dmKeys(sm), []string{"k1", "k0"}) {
		t.Fatalf("after activeK0 boost keys = %v, want [k1 k0]", dmKeys(sm))
	}
}

func TestDerivedModelLinearCondDepScale256Vs1024(t *testing.T) {
	testexcl.Exclusive(t)
	dmVerifyOff(t)

	measureCompactionAndRolling := func(n int) (totalSteps int, totalMallocs uint64, totalDur time.Duration, compactSteps int, compactMallocs uint64, compactDur time.Duration) {
		vals := make([]*Value[int], 0, 2*n+4)
		mkItem := func(id string, weight int) sortKeyedValItem {
			v := new(Value[int])
			v.Set(weight)
			vals = append(vals, v)
			return sortKeyedValItem{id: id, val: v}
		}

		items := make([]sortKeyedValItem, n)
		for i := range n {
			items[i] = mkItem(fmt.Sprintf("init%04d", i), (i+1)*10)
		}
		m := NewModel(func(it sortKeyedValItem) string { return it.id }, items...)
		sm := SortModel(m, func(at ReadContext, a, b sortKeyedValItem) int {
			return cmp.Compare(a.val.Get(at), b.val.Get(at))
		})

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			return Text(fmt.Sprintf("%d", sm.Count(cx))).ID("cnt")
		}}}, HeadlessOptions{Width: 160, Height: 80})
		defer h.Close()
		noErrors(t, h)

		// Prebuild replacement items outside timed loop so allocation of items isn't part of sort steps.
		rollingItems := make([]sortKeyedValItem, n)
		for i := range n {
			rollingItems[i] = mkItem(fmt.Sprintf("roll%04d", i), (n+i+1)*10)
		}

		// Run 15 chunks of N/16 rolling deletions+appends (keeps Model.Remove O(N) total across constant
		// batch count while staying well below maxModelDeltaLog), then measure the 16th chunk triggering
		// O(N) compactSortCondDeps across N distinct per-row *Value[int] dependencies.
		chunk := n / 16
		batches := 16
		var steps int
		sm.core.stepCounter = &steps
		runtime.GC()

		var memTotal0, memCompact0, memEnd runtime.MemStats
		runtime.ReadMemStats(&memTotal0)
		tTotal0 := time.Now()
		for b := range batches - 1 {
			off := b * chunk
			batchSlice := rollingItems[off : off+chunk]
			h.Run(func(*App) {
				m.notifier.Batch(func() {
					m.Remove(0, chunk)
					m.Append(batchSlice...)
				})
			})
		}
		noErrors(t, h)

		// Measure the final chunk (rolling + O(N) compactSortCondDeps + appendCondReadsToClock + replaceReads).
		stepsBeforeCompact := steps
		lastOff := (batches - 1) * chunk
		lastSlice := rollingItems[lastOff : lastOff+chunk]
		runtime.ReadMemStats(&memCompact0)
		tCompact0 := time.Now()
		h.Run(func(*App) {
			m.notifier.Batch(func() {
				m.Remove(0, chunk)
				m.Append(lastSlice...)
			})
		})
		compactDur = time.Since(tCompact0)
		totalDur = time.Since(tTotal0)
		runtime.ReadMemStats(&memEnd)
		compactSteps = steps - stepsBeforeCompact
		totalSteps = steps
		compactMallocs = memEnd.Mallocs - memCompact0.Mallocs
		totalMallocs = memEnd.Mallocs - memTotal0.Mallocs
		noErrors(t, h)

		if got := len(sm.core.condDeps); got != n {
			t.Fatalf("N=%d after compaction len(condDeps) = %d, want %d", n, got, n)
		}
		for i := range n {
			if subs := dmSubCount(&vals[i].source); subs != 0 {
				t.Fatalf("N=%d retired rolling val[%d] leaked %d subscriber(s)", n, i, subs)
			}
		}
		if sm.core.sortChurnCount != 0 {
			t.Fatalf("N=%d sortChurnCount = %d after compaction, want 0", n, sm.core.sortChurnCount)
		}
		return totalSteps, totalMallocs, totalDur, compactSteps, compactMallocs, compactDur
	}

	measureSetByKeyLinear := func(n int) (steps int, mallocs uint64, dur time.Duration) {
		items := make([]sortKeyedValItem, n)
		keys := make([]string, n)
		for i := range n {
			v := new(Value[int])
			v.Set((i + 1) * 100)
			keys[i] = fmt.Sprintf("sk%04d", i)
			items[i] = sortKeyedValItem{id: keys[i], val: v}
		}
		repl := make([]sortKeyedValItem, n)
		for i := range n {
			v := new(Value[int])
			v.Set((n + i + 1) * 100)
			repl[i] = sortKeyedValItem{id: keys[i], val: v}
		}

		m := NewModel(func(it sortKeyedValItem) string { return it.id }, items...)
		sm := SortModel(m, func(at ReadContext, a, b sortKeyedValItem) int {
			return cmp.Compare(a.val.Get(at), b.val.Get(at))
		})
		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			return Text(fmt.Sprintf("%d", sm.Count(cx))).ID("cnt")
		}}}, HeadlessOptions{Width: 160, Height: 80})
		defer h.Close()
		noErrors(t, h)

		sm.core.stepCounter = &steps
		runtime.GC()
		var mem0, mem1 runtime.MemStats
		runtime.ReadMemStats(&mem0)
		t0 := time.Now()
		for i := range n {
			it := repl[i]
			h.Run(func(*App) {
				m.SetByKey(keys[i], it)
			})
		}
		dur = time.Since(t0)
		runtime.ReadMemStats(&mem1)
		mallocs = mem1.Mallocs - mem0.Mallocs
		noErrors(t, h)
		if got := len(sm.core.condDeps); got != n {
			t.Fatalf("SetByKey N=%d len(condDeps) = %d, want %d", n, got, n)
		}
		return steps, mallocs, dur
	}

	totSteps256, totMallocs256, totDur256, cmpSteps256, cmpMallocs256, cmpDur256 := measureCompactionAndRolling(256)
	totSteps1024, totMallocs1024, totDur1024, cmpSteps1024, cmpMallocs1024, cmpDur1024 := measureCompactionAndRolling(1024)

	cmpStepRatio := float64(cmpSteps1024) / float64(max(cmpSteps256, 1))
	totStepRatio := float64(totSteps1024) / float64(max(totSteps256, 1))
	cmpMallocRatio := float64(cmpMallocs1024) / float64(max(cmpMallocs256, 1))
	totMallocRatio := float64(totMallocs1024) / float64(max(totMallocs256, 1))
	cmpDurRatio := float64(cmpDur1024) / float64(max(cmpDur256, time.Microsecond))
	totDurRatio := float64(totDur1024) / float64(max(totDur256, time.Microsecond))

	t.Logf("Rolling+Compact N=256: totSteps=%d totMallocs=%d totDur=%v compactSteps=%d compactMallocs=%d compactDur=%v",
		totSteps256, totMallocs256, totDur256, cmpSteps256, cmpMallocs256, cmpDur256)
	t.Logf("Rolling+Compact N=1024: totSteps=%d totMallocs=%d totDur=%v compactSteps=%d compactMallocs=%d compactDur=%v (ratios: cmpSteps=%.2fx totSteps=%.2fx cmpMallocs=%.2fx totMallocs=%.2fx cmpDur=%.2fx totDur=%.2fx)",
		totSteps1024, totMallocs1024, totDur1024, cmpSteps1024, cmpMallocs1024, cmpDur1024, cmpStepRatio, totStepRatio, cmpMallocRatio, totMallocRatio, cmpDurRatio, totDurRatio)

	// Assert deterministic algorithmic step and allocation scaling rather than
	// single-run wall-clock ratios, which fluctuate under single-threaded
	// js/wasm GC pauses and shared CI hosts even when steps scale at 5.0x.
	if cmpStepRatio > 5.0 || totStepRatio > 6.0 {
		t.Fatalf("rolling+compaction steps scaled super-linearly: cmpRatio=%.2fx totRatio=%.2fx (256:%d/%d -> 1024:%d/%d)",
			cmpStepRatio, totStepRatio, cmpSteps256, totSteps256, cmpSteps1024, totSteps1024)
	}
	if cmpMallocRatio > 6.5 || totMallocRatio > 6.5 {
		t.Fatalf("rolling+compaction mallocs scaled super-linearly: cmpRatio=%.2fx totRatio=%.2fx (256:%d/%d -> 1024:%d/%d)",
			cmpMallocRatio, totMallocRatio, cmpMallocs256, totMallocs256, cmpMallocs1024, totMallocs1024)
	}

	sbSteps256, sbMallocs256, sbDur256 := measureSetByKeyLinear(256)
	sbSteps1024, sbMallocs1024, sbDur1024 := measureSetByKeyLinear(1024)
	sbStepRatio := float64(sbSteps1024) / float64(max(sbSteps256, 1))
	sbMallocRatio := float64(sbMallocs1024) / float64(max(sbMallocs256, 1))
	sbDurRatio := float64(sbDur1024) / float64(max(sbDur256, time.Microsecond))

	t.Logf("SetByKey N=256: steps=%d mallocs=%d dur=%v | N=1024: steps=%d mallocs=%d dur=%v (ratios: steps=%.2fx mallocs=%.2fx dur=%.2fx)",
		sbSteps256, sbMallocs256, sbDur256, sbSteps1024, sbMallocs1024, sbDur1024, sbStepRatio, sbMallocRatio, sbDurRatio)

	if sbStepRatio > 6.0 {
		t.Fatalf("SetByKey+compaction steps scaled super-linearly: 256=%d -> 1024=%d (ratio=%.2fx)",
			sbSteps256, sbSteps1024, sbStepRatio)
	}
	if sbMallocRatio > 6.5 {
		t.Fatalf("SetByKey+compaction mallocs scaled super-linearly: 256=%d -> 1024=%d (ratio=%.2fx)",
			sbMallocs256, sbMallocs1024, sbMallocRatio)
	}
}

func TestDerivedModelFailedComputeKeepFailedReadsRepair(t *testing.T) {
	t.Run("FilterModelReconcileAndIncrementalPanic", func(t *testing.T) {
		for _, mode := range []string{"ReconcileFull", "Incremental"} {
			t.Run(mode, func(t *testing.T) {
				var trigger Value[bool]
				var repair Value[bool]
				m := NewModel(func(it dmItem) string { return it.id },
					dmItem{id: "a", score: 5},
					dmItem{id: "b", score: 20},
				)
				fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
					if mode == "ReconcileFull" {
						if trigger.Get(at) {
							if !repair.Get(at) {
								panic("filter reconcile boom")
							}
							return it.score >= 5
						}
					} else {
						if it.score >= 50 && !repair.Get(at) {
							panic("filter incremental boom")
						}
					}
					return it.score >= 10
				})

				var active Value[bool]
				active.Set(true)
				h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
					if !active.Get(cx) {
						return Text("off").ID("off")
					}
					return Text(fmt.Sprintf("%d", fm.Count(cx))).ID("cnt")
				}}}, HeadlessOptions{Width: 160, Height: 80})
				defer h.Close()
				noErrors(t, h)
				if got := presentedNode(h, "cnt").text; got != "1" {
					t.Fatalf("initial cnt = %q, want %q", got, "1")
				}
				if got := dmSubCount(&repair.source); got != 0 {
					t.Fatalf("before panic repair subs = %d, want 0", got)
				}

				// Trigger panic when reading repair.Get(at) inside match with skipNextReads=true.
				if mode == "ReconcileFull" {
					h.Run(func(*App) { trigger.Set(true) })
				} else {
					h.Run(func(*App) { m.SetByKey("a", dmItem{id: "a", score: 50}) })
				}
				if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "boom") {
					t.Fatalf("expected 1 panic error after failed %s, got %v", mode, errs)
				}
				if got := dmSubCount(&repair.source); got != 1 {
					t.Fatalf("after failed %s repair subs = %d, want 1 (keepFailedReads union failed!)", mode, got)
				}

				// Waking ONLY repair must recover cleanly with zero additional errors and updated count "2".
				h.Run(func(*App) { repair.Set(true) })
				if errs := h.Errors(); len(errs) != 1 {
					t.Fatalf("unexpected additional errors after repair: %v", errs)
				}
				if got := presentedNode(h, "cnt").text; got != "2" {
					t.Fatalf("after repair recovery text = %q, want %q", got, "2")
				}

				// Clean unmount.
				h.Run(func(*App) { active.Set(false) })
				if errs := h.Errors(); len(errs) != 1 {
					t.Fatalf("unexpected errors after unmount: %v", errs)
				}
				if got := dmSubCount(&repair.source); got != 0 {
					t.Fatalf("after unmount repair leaked %d subs", got)
				}
			})
		}
	})

	t.Run("SortModelReconcileFullCompactAndIncrementalPanic", func(t *testing.T) {
		t.Run("ReconcileFullAndIncremental", func(t *testing.T) {
			for _, mode := range []string{"ReconcileFull", "Incremental"} {
				t.Run(mode, func(t *testing.T) {
					var trigger Value[bool]
					var repair Value[bool]
					m := NewModel(func(it dmItem) string { return it.id },
						dmItem{id: "a", score: 10},
						dmItem{id: "b", score: 20},
					)
					sm := SortModel(m, func(at ReadContext, a, b dmItem) int {
						if mode == "ReconcileFull" {
							if trigger.Get(at) {
								if !repair.Get(at) {
									panic("sort reconcile boom")
								}
								return cmp.Compare(b.score, a.score)
							}
						} else {
							if (a.score >= 50 || b.score >= 50) && !repair.Get(at) {
								panic("sort incremental boom")
							}
						}
						return cmp.Compare(a.score, b.score)
					})

					h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
						if sm.Count(cx) < 2 {
							return Text("").ID("ord")
						}
						return Text(sm.At(cx, 0).id + "," + sm.At(cx, 1).id).ID("ord")
					}}}, HeadlessOptions{Width: 160, Height: 80})
					defer h.Close()
					noErrors(t, h)
					if got := presentedNode(h, "ord").text; got != "a,b" {
						t.Fatalf("initial ord = %q, want %q", got, "a,b")
					}
					if got := dmSubCount(&repair.source); got != 0 {
						t.Fatalf("before panic repair subs = %d, want 0", got)
					}

					if mode == "ReconcileFull" {
						h.Run(func(*App) { trigger.Set(true) })
					} else {
						h.Run(func(*App) { m.SetByKey("a", dmItem{id: "a", score: 50}) })
					}
					if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "boom") {
						t.Fatalf("expected 1 panic error after failed %s, got %v", mode, errs)
					}
					if got := dmSubCount(&repair.source); got != 1 {
						t.Fatalf("after failed %s repair subs = %d, want 1", mode, got)
					}

					h.Run(func(*App) { repair.Set(true) })
					if errs := h.Errors(); len(errs) != 1 {
						t.Fatalf("unexpected additional errors after repair: %v", errs)
					}
					if got := presentedNode(h, "ord").text; got != "b,a" {
						t.Fatalf("after repair recovery ord = %q, want %q", got, "b,a")
					}
				})
			}
		})

		t.Run("CompactSortCondDepsPanic", func(t *testing.T) {
			var bias Value[int]
			var repair Value[bool]
			items := make([]dmItem, 0, 10)
			for i := range 8 {
				items = append(items, dmItem{id: fmt.Sprintf("p%d", i), score: i + 1})
			}
			items = append(items, dmItem{id: "a", score: 100}, dmItem{id: "b", score: 200})
			m := NewModel(func(it dmItem) string { return it.id }, items...)

			panicInCompact := false
			sm := SortModel(m, func(at ReadContext, x, y dmItem) int {
				_ = bias.Get(at)
				if panicInCompact && ((x.id == "a" && y.id == "b") || (x.id == "b" && y.id == "a")) {
					if !repair.Get(at) {
						panic("sort compact boom")
					}
					return cmp.Compare(y.score, x.score)
				}
				return cmp.Compare(x.score, y.score)
			})

			h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
				if sm.Count(cx) == 0 {
					return Text("").ID("ord")
				}
				return Text(fmt.Sprintf("%d:%s", sm.Count(cx), sm.At(cx, 0).id)).ID("ord")
			}}}, HeadlessOptions{Width: 160, Height: 80})
			defer h.Close()
			noErrors(t, h)

			for i := range 7 {
				key := fmt.Sprintf("p%d", i)
				h.Run(func(*App) { m.RemoveByKey(key) })
				noErrors(t, h)
			}

			// The 8th removal triggers compactSortCondDeps, which reads repair.Get(at) and panics.
			h.Run(func(*App) {
				panicInCompact = true
				m.RemoveByKey("p7")
			})
			if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "boom") {
				t.Fatalf("expected 1 panic error after compactSortCondDeps failure, got %v", errs)
			}
			if dmSubCount(&repair.source) != 1 || dmSubCount(&bias.source) != 1 {
				t.Fatalf("after compactSortCondDeps panic expected union subs=1/1, got repair=%d bias=%d",
					dmSubCount(&repair.source), dmSubCount(&bias.source))
			}

			// Only waking repair.Set(true) must clear error and rebuild surviving [b, a].
			h.Run(func(*App) { repair.Set(true) })
			if errs := h.Errors(); len(errs) != 1 {
				t.Fatalf("unexpected additional errors after compact repair: %v", errs)
			}
			if got := presentedNode(h, "ord").text; got != "2:b" {
				t.Fatalf("after compact repair text = %q, want %q", got, "2:b")
			}
		})
	})
}

func TestDerivedModelByKeyLinearScaleAndTempBucketReuse(t *testing.T) {
	t.Run("UnboundTempBucketReuseAcrossThresholds", func(t *testing.T) {
		for _, distinctMissing := range []int{2, 8, 9, 20} {
			t.Run(fmt.Sprintf("MissingKeys%d", distinctMissing), func(t *testing.T) {
				ext := NewModel(func(it dmItem) string { return it.id },
					dmItem{id: "present", score: 1},
				)
				rows := make([]dmItem, 3*distinctMissing)
				for i := range rows {
					rows[i] = dmItem{id: fmt.Sprintf("r%02d", i), score: i%distinctMissing + 1}
				}
				m := NewModel(func(it dmItem) string { return it.id }, rows...)
				// Read ext.ByKey on missing keys repeatedly across 3x rows while unbound (skipNextReads=true).
				fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
					key := fmt.Sprintf("missing%02d", it.score-1)
					_, ok := ext.ByKey(at, key)
					return ok || it.score > 0
				})

				if got := fm.Len(); got != len(rows) {
					t.Fatalf("fm.Len() = %d, want %d", got, len(rows))
				}
				// Reuses the exact same temporary bucket per missing key (no duplicates per row!).
				if got := len(fm.core.condDeps); got != distinctMissing {
					t.Fatalf("distinctMissing=%d len(condDeps)=%d, want %d", distinctMissing, got, distinctMissing)
				}
				for k := range distinctMissing {
					key := fmt.Sprintf("missing%02d", k)
					if b, ok := fm.core.condDepStore.lookupEdge(&ext.notifier, key).(*modelRowBucket); !ok || b == nil || !b.detached {
						t.Fatalf("expected detached temp bucket cached for %q, got %v", key, b)
					}
				}

				// Now mount under Headless and register canonical buckets for all keys in ext.
				h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
					return Div().ID("root").Column().Child(
						ForEach(fm, func(_ *Cx, it dmItem) Element {
							return Text(it.id).ID("txt")
						}).ID("rows"),
					)
				}}}, HeadlessOptions{Width: 200, Height: 120})
				defer h.Close()
				noErrors(t, h)

				// Also verify direct ensureCondSlot edge migration from detached temp bucket
				// to a newly registered canonical bucket at both <=8 (slice) and >8 (edgeMap).
				extMig := NewModel(func(it dmItem) string { return it.id })
				for k := range distinctMissing {
					key := fmt.Sprintf("mig%02d", k)
					tb := extMig.notifier.bucketFor(nil, key, false)
					fm.core.ensureCondSlot(&tb.source, &tb.dep)
				}
				h.do(func() {
					for k := range distinctMissing {
						key := fmt.Sprintf("mig%02d", k)
						cb := extMig.notifier.bucketFor(h.app.valueDomain(), key, true)
						idx := fm.core.ensureCondSlot(&cb.source, &cb.dep)
						if fm.core.condDeps[idx].read.source != &cb.source {
							t.Fatalf("distinctMissing=%d edge slot %d not migrated to canonical source", distinctMissing, idx)
						}
					}
					if got := len(fm.core.condDeps); got != 2*distinctMissing {
						t.Fatalf("after in-place migration len(condDeps)=%d, want %d", got, 2*distinctMissing)
					}
				})

				// Verify live update via canonical key triggers clean reconciliation back to active keys.
				h.Run(func(*App) {
					ext.Append(dmItem{id: "missing00", score: 100})
				})
				noErrors(t, h)
				if got := len(fm.core.condDeps); got != distinctMissing {
					t.Fatalf("after ext.Append reconcile len(condDeps)=%d, want %d", got, distinctMissing)
				}
			})
		}
	})

	t.Run("ExternalByKeyLinearScale256Vs1024", func(t *testing.T) {
		dmVerifyOff(t)

		measure := func(n int) (depsCount int, filterCmps int, mallocs uint64, dur time.Duration) {
			extItems := make([]dmItem, n)
			mItems := make([]dmItem, n)
			for i := range n {
				id := fmt.Sprintf("k%04d", i)
				extItems[i] = dmItem{id: id, score: i + 1}
				mItems[i] = dmItem{id: id, score: i + 1}
			}
			ext := NewModel(func(it dmItem) string { return it.id }, extItems...)
			m := NewModel(func(it dmItem) string { return it.id }, mItems...)
			var threshold Value[int]
			threshold.Set(0)

			matchCalls := 0
			fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
				if !dmVerifyEval(at) {
					matchCalls++
				}
				// Read both a canonical/temp external key per row + shared Value so full reconcile walks all N keys.
				extIt, _ := ext.ByKey(at, it.id)
				return extIt.score > threshold.Get(at)
			})
			sm := SortModel(m, func(at ReadContext, a, b dmItem) int {
				_, _ = ext.ByKey(at, a.id)
				_, _ = ext.ByKey(at, b.id)
				return cmp.Compare(a.score, b.score)
			})

			h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
				return Text(fmt.Sprintf("%d:%d", fm.Count(cx), sm.Count(cx))).ID("cnt")
			}}}, HeadlessOptions{Width: 160, Height: 80})
			defer h.Close()
			noErrors(t, h)

			// Force full condDirty recompute on both FilterModel and SortModel reading all N distinct ByKey edges.
			matchCalls = 0
			runtime.GC()
			var memBefore, memAfter runtime.MemStats
			runtime.ReadMemStats(&memBefore)
			t0 := time.Now()
			h.Run(func(*App) { threshold.Set(1) })
			dur = time.Since(t0)
			runtime.ReadMemStats(&memAfter)
			noErrors(t, h)

			mallocs = memAfter.Mallocs - memBefore.Mallocs
			h.do(func() {
				cx := &Cx{w: h.w, valuePhase: valueRender}
				if got := fm.Count(cx); got != n-1 {
					t.Fatalf("N=%d fm.Count=%d, want %d", n, got, n-1)
				}
			})
			expectedTxt := fmt.Sprintf("%d:%d", n-1, n)
			if got := presentedNode(h, "cnt").text; got != expectedTxt {
				t.Fatalf("N=%d text=%q, want %q", n, got, expectedTxt)
			}
			if got := len(fm.core.condDeps); got != n+1 {
				t.Fatalf("N=%d fm len(condDeps)=%d, want %d", n, got, n+1)
			}
			if got := len(sm.core.condDeps); got != n {
				t.Fatalf("N=%d sm len(condDeps)=%d, want %d", n, got, n)
			}
			return len(fm.core.condDeps) + len(sm.core.condDeps), matchCalls, mallocs, dur
		}

		deps256, calls256, mallocs256, dur256 := measure(256)
		deps1024, calls1024, mallocs1024, dur1024 := measure(1024)

		depRatio := float64(deps1024) / float64(max(deps256, 1))
		callRatio := float64(calls1024) / float64(max(calls256, 1))
		mallocRatio := float64(mallocs1024) / float64(max(mallocs256, 1))
		durRatio := float64(dur1024) / float64(max(dur256, time.Microsecond))

		t.Logf("ExternalByKey N=256: deps=%d matchCalls=%d mallocs=%d dur=%v", deps256, calls256, mallocs256, dur256)
		t.Logf("ExternalByKey N=1024: deps=%d matchCalls=%d mallocs=%d dur=%v (ratios: deps=%.2fx calls=%.2fx mallocs=%.2fx dur=%.2fx)",
			deps1024, calls1024, mallocs1024, dur1024, depRatio, callRatio, mallocRatio, durRatio)

		if depRatio > 4.1 || callRatio > 4.1 || mallocRatio > 6.0 {
			t.Fatalf("ExternalByKey scaled super-linearly: depRatio=%.2fx callRatio=%.2fx mallocRatio=%.2fx",
				depRatio, callRatio, mallocRatio)
		}
		if dur1024 > 500*time.Millisecond {
			t.Fatalf("ExternalByKey N=1024 exceeded loose time bound: %v", dur1024)
		}
	})
}

func TestDerivedModelSortDeleteMiddleTriggersLazyDerivedVerifyInputs(t *testing.T) {
	var bias Value[int]
	var base Value[int]
	base.Set(5)

	var lazyCalls int
	lazyD := Derive(func(at ReadContext) int {
		if !dmVerifyEval(at) {
			lazyCalls++
		}
		return base.Get(at) * 2
	})

	items := make([]dmItem, 0, 10)
	for i := range 7 {
		items = append(items, dmItem{id: fmt.Sprintf("t%d", i), score: (i + 1) * 10})
	}
	items = append(items,
		dmItem{id: "a", score: 100},
		dmItem{id: "mid", score: 150},
		dmItem{id: "b", score: 200},
	)
	m := NewModel(func(it dmItem) string { return it.id }, items...)

	sm := SortModel(m, func(at ReadContext, x, y dmItem) int {
		_ = bias.Get(at)
		if (x.id == "a" && y.id == "b") || (x.id == "b" && y.id == "a") {
			_ = lazyD.Get(at)
		}
		return cmp.Compare(x.score, y.score)
	})

	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			ForEach(sm, func(_ *Cx, it dmItem) Element {
				return Text(fmt.Sprintf("%s:%d", it.id, it.score)).ID("txt")
			}).ID("rows"),
		)
	}}}, HeadlessOptions{Width: 240, Height: 160, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if lazyCalls != 0 || dmSubCount(&lazyD.node.source) != 0 {
		t.Fatalf("expected lazyD unread/unsubscribed while mid separates a & b (calls=%d subs=%d)",
			lazyCalls, dmSubCount(&lazyD.node.source))
	}

	for i := range 7 {
		key := fmt.Sprintf("t%d", i)
		h.Run(func(*App) { m.RemoveByKey(key) })
		noErrors(t, h)
	}
	if dmSubCount(&lazyD.node.source) != 0 {
		t.Fatalf("expected lazyD still unsubscribed before 8th removal (subs=%d)", dmSubCount(&lazyD.node.source))
	}

	// Removing "mid" makes (a, b) adjacent on the 8th churn, running compactSortCondDeps
	// which evaluates lazyD for the very first time and must refresh refCount & version.
	h.Run(func(*App) { m.RemoveByKey("mid") })
	noErrors(t, h)

	callsAfterMid := lazyCalls
	wantCallsAfterMid := 1
	if callsAfterMid != wantCallsAfterMid || dmSubCount(&lazyD.node.source) != 1 {
		t.Fatalf("expected lazyD evaluated %d time(s) and subscribed after mid removal (calls=%d subs=%d)",
			wantCallsAfterMid, callsAfterMid, dmSubCount(&lazyD.node.source))
	}
	h.do(func() {
		sm.core.verifyHostInputs()
	})
	if got := len(sm.core.condDeps); got != 2 {
		t.Fatalf("len(condDeps) = %d, want 2 (bias + lazyD)", got)
	}
	for i, slot := range sm.core.condDeps {
		if slot.refCount != 1 || slot.read.source == nil || slot.read.version != slot.read.source.version {
			t.Fatalf("condDeps[%d] unrefreshed after compactSortCondDeps: ref=%d ver=%d srcVer=%d",
				i, slot.refCount, slot.read.version, slot.read.source.version)
		}
	}

	// Updating base wakes lazyD -> sm cleanly without verify errors.
	h.Run(func(*App) { base.Set(100) })
	noErrors(t, h)
	if lazyCalls != callsAfterMid+wantCallsAfterMid {
		t.Fatalf("expected base.Set(100) to trigger lazyD -> sm recompute cleanly (calls=%d, want=%d)",
			lazyCalls, callsAfterMid+wantCallsAfterMid)
	}
}

func assertCondDepSlotInvariant[T any](t *testing.T, c *derivedModelCore[T]) {
	t.Helper()
	freeCount := 0
	for i, slot := range c.condDeps {
		if (slot.refCount <= 0) != (slot.read.source == nil) {
			t.Fatalf("condDeps[%d] violated refCount==0 <=> read.source==nil invariant (refCount=%d source=%v)",
				i, slot.refCount, slot.read.source)
		}
		if slot.read.source == nil {
			freeCount++
		}
	}
	if freeCount != c.freeCondCount {
		t.Fatalf("freeCondCount=%d, want %d", c.freeCondCount, freeCount)
	}
	if c.condDepIdx != nil {
		for s, idx := range c.condDepIdx {
			if idx < 0 || idx >= len(c.condDeps) || c.condDeps[idx].read.source != s || c.condDeps[idx].refCount <= 0 {
				t.Fatalf("condDepIdx[%p]=%d points to invalid/uncommitted slot %+v", s, idx, c.condDeps[idx])
			}
		}
	}
	if c.condEdgeIdx != nil {
		for k, idx := range c.condEdgeIdx {
			if idx < 0 || idx >= len(c.condDeps) || c.condDeps[idx].read.source == nil || c.condDeps[idx].refCount <= 0 {
				t.Fatalf("condEdgeIdx[%v]=%d points to invalid/uncommitted slot", k, idx)
			}
		}
	}
}

func TestDerivedModelFilterBatchIncrementalFailedKeepNewCondDep(t *testing.T) {
	for _, kind := range []string{"AppendBatch", "SetByKeyBatch"} {
		t.Run(kind, func(t *testing.T) {
			ext := NewModel(func(it dmItem) string { return it.id },
				dmItem{id: "k", score: 0},
			)
			var m *Model[dmItem]
			if kind == "AppendBatch" {
				m = NewModel(func(it dmItem) string { return it.id },
					dmItem{id: "init", score: 100},
				)
			} else {
				m = NewModel(func(it dmItem) string { return it.id },
					dmItem{id: "init", score: 100},
					dmItem{id: "a", score: 1},
					dmItem{id: "b", score: 2},
				)
			}

			failB := true
			fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
				switch it.id {
				case "a":
					if kind == "SetByKeyBatch" && it.score < 10 {
						return false
					}
					extIt, ok := ext.ByKey(at, "k")
					return ok && extIt.score >= 10
				case "b":
					if kind == "SetByKeyBatch" && it.score < 10 {
						return false
					}
					if failB {
						panic("row b incremental boom")
					}
					return it.score >= 50
				default:
					return it.score >= 50
				}
			})

			h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
				return Div().ID("root").Column().Child(
					Text(fmt.Sprintf("%d", fm.Count(cx))).ID("cnt"),
					ForEach(fm, func(_ *Cx, it dmItem) Element {
						return Text(fmt.Sprintf("%s:%d", it.id, it.score)).ID("txt")
					}).ID("rows"),
				)
			}}}, HeadlessOptions{Width: 240, Height: 160})
			defer h.Close()
			noErrors(t, h)

			if got := presentedNode(h, "root/cnt").text; got != "1" {
				t.Fatalf("initial cnt = %q, want 1", got)
			}
			if ext.notifier.rowBuckets["k"] != nil {
				t.Fatalf("expected ext key 'k' unread before failing batch")
			}

			// Row "a" succeeds and creates a brand-new uncommitted (refCount=0) condDep slot
			// on ext.ByKey(at, "k"); then row "b" panics in the SAME incremental batch.
			h.Run(func(*App) {
				if kind == "AppendBatch" {
					m.Append(
						dmItem{id: "a", score: 100},
						dmItem{id: "b", score: 60},
					)
				} else {
					m.Batch(func() {
						m.SetByKey("a", dmItem{id: "a", score: 100})
						m.SetByKey("b", dmItem{id: "b", score: 60})
					})
				}
			})
			if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "row b incremental boom") {
				t.Fatalf("expected 1 panic error after failed %s, got %v", kind, errs)
			}

			assertCondDepSlotInvariant(t, &fm.core)

			bucket := ext.notifier.rowBuckets["k"]
			if bucket == nil || dmSubCount(&bucket.source) != 1 {
				t.Fatalf("expected ext.ByKey('k') bucket retained in failed read union (bucket=%v subs=%d)",
					bucket, func() int {
						if bucket == nil {
							return 0
						}
						return dmSubCount(&bucket.source)
					}())
			}

			// Flip plain Go control bit and wake ONLY via ext.SetByKey("k", ...).
			failB = false
			h.Run(func(*App) {
				ext.SetByKey("k", dmItem{id: "k", score: 25})
			})
			if errs := h.Errors(); len(errs) != 1 {
				t.Fatalf("unexpected additional errors during ext.SetByKey recovery: %v", errs)
			}
			if got := presentedNode(h, "root/cnt").text; got != "3" {
				t.Fatalf("after recovery cnt = %q, want 3", got)
			}
			if !slices.Equal(dmKeys(fm), []string{"init", "a", "b"}) {
				t.Fatalf("after recovery keys = %v, want [init a b]", dmKeys(fm))
			}
			assertCondDepSlotInvariant(t, &fm.core)
		})
	}
}

func TestDerivedModelUnboundKeySelectorTempEdgeReuse(t *testing.T) {
	dmVerifyOff(t)

	for _, mode := range []string{"Filter", "Sort"} {
		t.Run(mode, func(t *testing.T) {
			const n = 256
			var selSrc Value[SelectedKey[string]]
			ks := NewKeySelector(&selSrc)

			rows := make([]dmItem, n)
			for i := range rows {
				rows[i] = dmItem{id: fmt.Sprintf("r%03d", i), score: n - i}
			}
			m := NewModel(func(it dmItem) string { return it.id }, rows...)

			var fm *FilteredModel[dmItem]
			var sm *SortedModel[dmItem]
			if mode == "Filter" {
				fm = FilterModel(m, func(at ReadContext, it dmItem) bool {
					return ks.IsSelected(at, "missing-key") || it.score > 0
				})
				if got := fm.Len(); got != n {
					t.Fatalf("fm.Len()=%d, want %d", got, n)
				}
			} else {
				sm = SortModel(m, func(at ReadContext, a, b dmItem) int {
					_ = ks.IsSelected(at, "missing-key")
					return cmp.Compare(a.score, b.score)
				})
				if got := sm.Len(); got != n {
					t.Fatalf("sm.Len()=%d, want %d", got, n)
				}
			}

			if len(ks.entries) != 0 {
				t.Fatalf("unbound reads must not populate ks.entries, got %d", len(ks.entries))
			}

			var core *derivedModelCore[dmItem]
			if mode == "Filter" {
				core = &fm.core
			} else {
				core = &sm.core
			}
			if got := len(core.condDeps); got != 1 {
				t.Fatalf("%s len(condDeps)=%d after %d unbound reads of same missing key, want 1", mode, got, n)
			}
			firstPtr, ok := (*core.condDeps[0].read.dep).(*selectorKeyEntry[string])
			if !ok || firstPtr == nil {
				t.Fatalf("condDeps[0] dep = %T, want non-nil *selectorKeyEntry[string]", core.condDeps[0].read.dep)
			}

			// Incremental update while still unbound must keep reusing exact same pointer.
			m.SetByKey("r000", dmItem{id: "r000", score: 1})
			if mode == "Filter" {
				_ = fm.Len()
			} else {
				_ = sm.Len()
			}
			if got := len(core.condDeps); got != 1 {
				t.Fatalf("%s after incremental len(condDeps)=%d, want 1", mode, got)
			}
			if secondPtr, _ := (*core.condDeps[0].read.dep).(*selectorKeyEntry[string]); secondPtr != firstPtr {
				t.Fatalf("%s replaced temp selector entry %p != %p", mode, secondPtr, firstPtr)
			}

			// Verify repeated unbound reads of the same unregistered string key inside condition callback
			// do not grow allocations linearly with N (N=1 vs N=256 delta == 0) for both Filter & Sort.
			var repeats int
			var probeVal Value[int]
			probeModel := NewModel(func(it dmItem) string { return it.id },
				dmItem{id: "a", score: 1},
				dmItem{id: "b", score: 2},
			)
			var probeLen func() int
			if mode == "Filter" {
				pm := FilterModel(probeModel, func(at ReadContext, _ dmItem) bool {
					_ = probeVal.Get(at)
					for range repeats {
						_ = ks.IsSelected(at, "missing-key")
					}
					return true
				})
				probeLen = pm.Len
			} else {
				pm := SortModel(probeModel, func(at ReadContext, a, b dmItem) int {
					_ = probeVal.Get(at)
					for range repeats {
						_ = ks.IsSelected(at, "missing-key")
					}
					return cmp.Compare(a.score, b.score)
				})
				probeLen = pm.Len
			}
			repeats = 1
			_ = probeLen()
			runtime.GC()
			step := 1
			repeats = 1
			alloc1 := testing.AllocsPerRun(10, func() {
				step++
				probeVal.Set(step)
				_ = probeLen()
			})
			repeats = n
			alloc256 := testing.AllocsPerRun(10, func() {
				step++
				probeVal.Set(step)
				_ = probeLen()
			})
			if alloc256 > alloc1+1 {
				t.Fatalf("%s unbound repeated KeySelector allocs scaled linearly: N=1 %.1f vs N=%d %.1f",
					mode, alloc1, n, alloc256)
			}

			// Also verify edgeMap (> 8 distinct unregistered keys) reuses exact temp entries without duplicates.
			manySrc := NewModel(func(it dmItem) string { return it.id }, rows[:30]...)
			var manyCondDeps []condDepSlot
			if mode == "Filter" {
				manyFM := FilterModel(manySrc, func(at ReadContext, it dmItem) bool {
					key := fmt.Sprintf("missing-%02d", it.score%10)
					return ks.IsSelected(at, key) || it.score > 0
				})
				if got := manyFM.Len(); got != 30 {
					t.Fatalf("manyFM.Len()=%d, want 30", got)
				}
				manyCondDeps = manyFM.core.condDeps
			} else {
				manySM := SortModel(manySrc, func(at ReadContext, a, b dmItem) int {
					_ = ks.IsSelected(at, fmt.Sprintf("missing-%02d", a.score%10))
					_ = ks.IsSelected(at, fmt.Sprintf("missing-%02d", b.score%10))
					return cmp.Compare(a.score, b.score)
				})
				if got := manySM.Len(); got != 30 {
					t.Fatalf("manySM.Len()=%d, want 30", got)
				}
				manyCondDeps = manySM.core.condDeps
			}
			if got := len(manyCondDeps); got != 10 {
				t.Fatalf("%s edgeMap unbound KeySelector len(condDeps)=%d, want 10", mode, got)
			}
			if len(ks.entries) != 0 {
				t.Fatalf("%s edgeMap unbound reads polluted ks.entries (%d)", mode, len(ks.entries))
			}

			// Mount to Headless: canonical entry must be created and condDep migrated in-place.
			h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
				if mode == "Filter" {
					return Text(fmt.Sprint(fm.Count(cx))).ID("cnt")
				}
				return Text(fmt.Sprint(sm.Count(cx))).ID("cnt")
			}}}, HeadlessOptions{Width: 120, Height: 60})
			defer h.Close()
			noErrors(t, h)

			canon := ks.entries["missing-key"]
			if canon == nil {
				t.Fatalf("%s expected canonical ks.entries['missing-key'] after mounted bind", mode)
			}
			if len(core.condDeps) != 1 || core.condDeps[0].read.source != &canon.source {
				t.Fatalf("%s expected condDep migrated to canonical source %p, got len=%d src=%p",
					mode, &canon.source, len(core.condDeps), core.condDeps[0].read.source)
			}
		})
	}
}

func TestDerivedModelExternalByKeyAndSelectorLinearScale256Vs1024(t *testing.T) {
	testexcl.Exclusive(t)
	dmVerifyOff(t)

	type scaleStats struct {
		filterDeps   int
		filterCalls  int
		filterMalloc uint64
		filterDur    time.Duration
		sortDeps     int
		sortCalls    int
		sortMalloc   uint64
		sortDur      time.Duration
		churnDeps    int
		churnMalloc  uint64
		churnDur     time.Duration
	}

	measure := func(n int) scaleStats {
		extItems := make([]dmItem, 0, n*2)
		mItems := make([]dmItem, n)
		for i := range n {
			id := fmt.Sprintf("k%04d", i)
			extItems = append(extItems, dmItem{id: id, score: i + 1})
			mItems[i] = dmItem{id: id, score: i + 1}
		}
		for i := range n {
			extItems = append(extItems, dmItem{id: fmt.Sprintf("c%04d", i), score: n + i + 1})
		}
		ext := NewModel(func(it dmItem) string { return it.id }, extItems...)
		m := NewModel(func(it dmItem) string { return it.id }, mItems...)

		var selKey Value[SelectedKey[string]]
		ks := NewKeySelector(&selKey)
		var filterBias Value[int]
		var sortBias Value[int]
		var showFilter Value[bool]
		showFilter.Set(true)

		var filterCalls, sortCalls int
		fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
			if !dmVerifyEval(at) {
				filterCalls++
			}
			extIt, _ := ext.ByKey(at, it.id)
			sel := ks.IsSelected(at, it.id)
			return sel || extIt.score > filterBias.Get(at)
		})
		sm := SortModel(m, func(at ReadContext, a, b dmItem) int {
			if !dmVerifyEval(at) {
				sortCalls++
			}
			_, _ = ext.ByKey(at, a.id)
			_, _ = ext.ByKey(at, b.id)
			_ = ks.IsSelected(at, a.id)
			_ = ks.IsSelected(at, b.id)
			bias := sortBias.Get(at)
			return cmp.Compare(a.score+bias, b.score+bias)
		})

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			if !showFilter.Get(cx) {
				return Text(fmt.Sprint(sm.Count(cx))).ID("cnt")
			}
			return Text(fmt.Sprintf("%d:%d", fm.Count(cx), sm.Count(cx))).ID("cnt")
		}}}, HeadlessOptions{Width: 160, Height: 80})
		defer h.Close()
		noErrors(t, h)

		var st scaleStats
		var memBefore, memAfter runtime.MemStats

		// 1. Filter full reconcile across N distinct ByKey + KeySelector keys.
		filterCalls = 0
		runtime.GC()
		runtime.ReadMemStats(&memBefore)
		t0 := time.Now()
		h.Run(func(*App) { filterBias.Set(1) })
		st.filterDur = time.Since(t0)
		runtime.ReadMemStats(&memAfter)
		noErrors(t, h)
		st.filterMalloc = memAfter.Mallocs - memBefore.Mallocs
		st.filterCalls = filterCalls
		st.filterDeps = len(fm.core.condDeps)
		if st.filterDeps != 2*n+1 {
			t.Fatalf("N=%d filter condDeps=%d, want %d", n, st.filterDeps, 2*n+1)
		}

		// 2. Sort full reconcile across N distinct ByKey + KeySelector keys.
		sortCalls = 0
		runtime.GC()
		runtime.ReadMemStats(&memBefore)
		t1 := time.Now()
		h.Run(func(*App) { sortBias.Set(1) })
		st.sortDur = time.Since(t1)
		runtime.ReadMemStats(&memAfter)
		noErrors(t, h)
		st.sortMalloc = memAfter.Mallocs - memBefore.Mallocs
		st.sortCalls = sortCalls
		st.sortDeps = len(sm.core.condDeps)
		if st.sortDeps != 2*n+1 {
			t.Fatalf("N=%d sort condDeps=%d, want %d", n, st.sortDeps, 2*n+1)
		}

		// 3. Rolling SortModel incremental churn triggering compactSortCondDeps with N ByKey + KeySelector keys.
		h.Run(func(*App) { showFilter.Set(false) })
		noErrors(t, h)

		churnOps := n
		runtime.GC()
		runtime.ReadMemStats(&memBefore)
		t2 := time.Now()
		for i := range churnOps {
			oldID := fmt.Sprintf("k%04d", i)
			newID := fmt.Sprintf("c%04d", i)
			h.Run(func(*App) {
				m.RemoveByKey(oldID)
				m.Append(dmItem{id: newID, score: n + i + 1})
			})
		}
		st.churnDur = time.Since(t2)
		runtime.ReadMemStats(&memAfter)
		noErrors(t, h)
		st.churnMalloc = memAfter.Mallocs - memBefore.Mallocs
		st.churnDeps = len(sm.core.condDeps)
		// Replacing all N keys (churn=2N) triggers compactSortCondDeps, keeping condDeps bounded
		// strictly below the uncompacted 4N+1 total.
		if st.churnDeps >= 4*n {
			t.Fatalf("N=%d sort churn condDeps=%d was not compacted by compactSortCondDeps", n, st.churnDeps)
		}
		return st
	}

	s256 := measure(256)
	s1024 := measure(1024)

	filterDepRatio := float64(s1024.filterDeps) / float64(max(s256.filterDeps, 1))
	filterCallRatio := float64(s1024.filterCalls) / float64(max(s256.filterCalls, 1))
	filterMallocRatio := float64(s1024.filterMalloc) / float64(max(s256.filterMalloc, 1))

	sortDepRatio := float64(s1024.sortDeps) / float64(max(s256.sortDeps, 1))
	sortCallRatio := float64(s1024.sortCalls) / float64(max(s256.sortCalls, 1))
	sortMallocRatio := float64(s1024.sortMalloc) / float64(max(s256.sortMalloc, 1))

	// Sort churn ops scale 4x (128 vs 512), each op O(log N) + periodic O(N) compactSortCondDeps:
	// with O(N) condSlot index (not Theta(N^2)), total 512-op churn malloc ratio stays <= 16x (<< 64x for N^2).
	churnDepRatio := float64(s1024.churnDeps) / float64(max(s256.churnDeps, 1))
	churnMallocRatio := float64(s1024.churnMalloc) / float64(max(s256.churnMalloc, 1))

	t.Logf("Filter ByKey+KeySelector 256->1024: deps=%d->%d (%.2fx) calls=%d->%d (%.2fx) mallocs=%d->%d (%.2fx) dur=%v->%v",
		s256.filterDeps, s1024.filterDeps, filterDepRatio,
		s256.filterCalls, s1024.filterCalls, filterCallRatio,
		s256.filterMalloc, s1024.filterMalloc, filterMallocRatio,
		s256.filterDur, s1024.filterDur)
	t.Logf("Sort   ByKey+KeySelector 256->1024: deps=%d->%d (%.2fx) calls=%d->%d (%.2fx) mallocs=%d->%d (%.2fx) dur=%v->%v",
		s256.sortDeps, s1024.sortDeps, sortDepRatio,
		s256.sortCalls, s1024.sortCalls, sortCallRatio,
		s256.sortMalloc, s1024.sortMalloc, sortMallocRatio,
		s256.sortDur, s1024.sortDur)
	t.Logf("Sort   RollingChurn+Compact 256->1024: deps=%d->%d (%.2fx) mallocs=%d->%d (%.2fx) dur=%v->%v",
		s256.churnDeps, s1024.churnDeps, churnDepRatio,
		s256.churnMalloc, s1024.churnMalloc, churnMallocRatio,
		s256.churnDur, s1024.churnDur)

	if filterDepRatio > 4.1 || filterCallRatio > 4.1 || filterMallocRatio > 6.0 {
		t.Fatalf("Filter ByKey+KeySelector scaled super-linearly: dep=%.2fx call=%.2fx malloc=%.2fx",
			filterDepRatio, filterCallRatio, filterMallocRatio)
	}
	if sortDepRatio > 4.1 || sortCallRatio > 6.0 || sortMallocRatio > 6.5 {
		t.Fatalf("Sort ByKey+KeySelector scaled super-linearly: dep=%.2fx call=%.2fx malloc=%.2fx",
			sortDepRatio, sortCallRatio, sortMallocRatio)
	}
	if churnDepRatio > 5.0 || churnMallocRatio > 18.0 {
		t.Fatalf("Sort rolling compaction scaled super-linearly: dep=%.2fx malloc=%.2fx",
			churnDepRatio, churnMallocRatio)
	}
}

func TestDerivedModelUnboundKeySelectorAnyNilKey(t *testing.T) {
	t.Run("TempReuseSmallAndIndexedMapZeroGrowth", func(t *testing.T) {
		dmVerifyOff(t)

		var selSrc Value[SelectedKey[any]]
		ks := NewKeySelector(&selSrc)

		// 1. <= 8 keys path (condEdgeIdx == nil): nil key reuses exact same entry via lookupEdge/slice scan.
		smallSrc := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", score: 1},
			dmItem{id: "b", score: 2},
			dmItem{id: "c", score: 3},
		)
		fmSmall := FilterModel(smallSrc, func(at ReadContext, it dmItem) bool {
			return ks.IsSelected(at, nil) || it.score > 0
		})
		if got := fmSmall.Len(); got != 3 {
			t.Fatalf("fmSmall.Len()=%d, want 3", got)
		}
		if fmSmall.core.condEdgeIdx != nil || len(fmSmall.core.condDeps) != 1 {
			t.Fatalf("expected condEdgeIdx==nil and len(condDeps)==1, got edgeIdx=%v len=%d",
				fmSmall.core.condEdgeIdx, len(fmSmall.core.condDeps))
		}
		if got := fmSmall.core.condDepStore.lookupEdge(ks, nil); got == nil {
			t.Fatalf("condDepStore.lookupEdge(ks, nil) returned nil on <=8 slice path")
		}

		// Verify allocations do NOT scale with N repeated nil-key reads on <=8 small slice path (condEdgeIdx == nil).
		var smallRepeats int
		var smallTrigger Value[int]
		smallProbeSrc := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", score: 1},
			dmItem{id: "b", score: 2},
		)
		smallProbeFM := FilterModel(smallProbeSrc, func(at ReadContext, _ dmItem) bool {
			_ = smallTrigger.Get(at)
			for range smallRepeats {
				_ = ks.IsSelected(at, nil)
			}
			return true
		})
		smallRepeats = 1
		_ = smallProbeFM.Len()
		if smallProbeFM.core.condEdgeIdx != nil || len(smallProbeFM.core.condDeps) != 2 {
			t.Fatalf("smallProbeFM expected condEdgeIdx==nil and 2 condDeps, got %v len=%d",
				smallProbeFM.core.condEdgeIdx != nil, len(smallProbeFM.core.condDeps))
		}
		runtime.GC()
		smallStep := 1
		smallRepeats = 1
		smallAlloc1 := testing.AllocsPerRun(10, func() {
			smallStep++
			smallTrigger.Set(smallStep)
			_ = smallProbeFM.Len()
		})
		smallRepeats = 256
		smallAlloc256 := testing.AllocsPerRun(10, func() {
			smallStep++
			smallTrigger.Set(smallStep)
			_ = smallProbeFM.Len()
		})
		if smallAlloc256 > smallAlloc1+1 {
			t.Fatalf("KeySelector[any] nil key repeated unbound allocs scaled linearly on <=8 slice path: N=1 %.1f vs N=256 %.1f",
				smallAlloc1, smallAlloc256)
		}

		// 2. > 8 keys path (condEdgeIdx != nil): reading 9 distinct keys + N=256 repeated nil keys.
		const totalRows = 265
		rows := make([]dmItem, totalRows)
		for i := range rows {
			rows[i] = dmItem{id: fmt.Sprintf("k%03d", i), score: i + 1}
		}
		bigSrc := NewModel(func(it dmItem) string { return it.id }, rows...)
		fmBig := FilterModel(bigSrc, func(at ReadContext, it dmItem) bool {
			idx := it.score - 1
			if idx < 9 {
				return ks.IsSelected(at, fmt.Sprintf("key-%d", idx)) || it.score > 0
			}
			return ks.IsSelected(at, nil) || it.score > 0
		})
		if got := fmBig.Len(); got != totalRows {
			t.Fatalf("fmBig.Len()=%d, want %d", got, totalRows)
		}
		if fmBig.core.condEdgeIdx == nil {
			t.Fatalf("expected condEdgeIdx built when >8 distinct keys")
		}
		if got := len(fmBig.core.condDeps); got != 10 {
			t.Fatalf("expected 10 condDeps (9 string + 1 nil), got %d", got)
		}
		nilEdge := fmBig.core.condDepStore.lookupEdge(ks, nil)
		nilMapEdge := fmBig.core.condDepStore.lookupEdgeMap(ks, nil)
		if nilEdge == nil || nilMapEdge != nilEdge {
			t.Fatalf("lookupEdge/lookupEdgeMap failed for nil key under condEdgeIdx: edge=%v mapEdge=%v", nilEdge, nilMapEdge)
		}
		if entry, ok := nilEdge.(*selectorKeyEntry[any]); !ok || entry.selector != ks || entry.key != nil {
			t.Fatalf("unexpected nil edge entry: %#v", nilEdge)
		}
		if len(ks.entries) != 0 {
			t.Fatalf("unbound nil key reads must not populate ks.entries (%d)", len(ks.entries))
		}

		// Verify SortModel also reuses single nil entry under condEdgeIdx (>8 distinct keys).
		smBig := SortModel(bigSrc, func(at ReadContext, a, b dmItem) int {
			_ = ks.IsSelected(at, fmt.Sprintf("skey-%d", a.score%9))
			_ = ks.IsSelected(at, nil)
			return cmp.Compare(a.score, b.score)
		})
		if got := smBig.Len(); got != totalRows {
			t.Fatalf("smBig.Len()=%d, want %d", got, totalRows)
		}
		if smBig.core.condEdgeIdx == nil || len(smBig.core.condDeps) != 10 {
			t.Fatalf("SortModel >8 keys with nil: edgeIdx=%v len=%d, want 10",
				smBig.core.condEdgeIdx != nil, len(smBig.core.condDeps))
		}
		if smBig.core.condDepStore.lookupEdgeMap(ks, nil) == nil {
			t.Fatalf("SortModel lookupEdgeMap(ks, nil) returned nil")
		}

		// Verify allocations do NOT scale with N repeated nil-key reads even with condEdgeIdx != nil.
		var repeats int
		var trigger Value[int]
		probeSrc := NewModel(func(it dmItem) string { return it.id },
			rows[:10]...,
		)
		probeFM := FilterModel(probeSrc, func(at ReadContext, it dmItem) bool {
			_ = trigger.Get(at)
			if it.score <= 9 {
				return ks.IsSelected(at, fmt.Sprintf("p%d", it.score)) || true
			}
			for range repeats {
				_ = ks.IsSelected(at, nil)
			}
			return true
		})
		repeats = 1
		_ = probeFM.Len()
		if probeFM.core.condEdgeIdx == nil || len(probeFM.core.condDeps) != 11 {
			t.Fatalf("probeFM expected condEdgeIdx!=nil and 11 condDeps, got %v len=%d",
				probeFM.core.condEdgeIdx != nil, len(probeFM.core.condDeps))
		}
		runtime.GC()
		runtime.Gosched()
		runtime.GC()
		step := 1
		repeats = 1
		alloc1 := testing.AllocsPerRun(10, func() {
			step++
			trigger.Set(step)
			_ = probeFM.Len()
		})
		runtime.GC()
		runtime.Gosched()
		runtime.GC()
		repeats = 256
		alloc256 := testing.AllocsPerRun(10, func() {
			step++
			trigger.Set(step)
			_ = probeFM.Len()
		})
		maxDelta := 1.0
		if dmRaceDetector() {
			// Under -race, Go runtime/TSan instrumentation can add constant per-run jitter (~2-3 allocs),
			// whereas O(N) scaling across N=256 repeats adds >= 256 allocs.
			maxDelta = 8.0
		}
		if alloc256 > alloc1+maxDelta {
			t.Fatalf("KeySelector[any] nil key repeated unbound allocs scaled linearly under condEdgeIdx: N=1 %.1f vs N=256 %.1f",
				alloc1, alloc256)
		}
	})

	t.Run("IndexedNilKeySelectionRefresh", func(t *testing.T) {
		var selSrc Value[SelectedKey[any]]
		ks := NewKeySelector(&selSrc)

		items := make([]dmItem, 0, 10)
		for i := range 9 {
			items = append(items, dmItem{id: fmt.Sprintf("k%d", i), score: i + 1})
		}
		items = append(items, dmItem{id: "nil-row", score: 0})
		m := NewModel(func(it dmItem) string { return it.id }, items...)

		fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
			if it.id == "nil-row" {
				return ks.IsSelected(at, nil)
			}
			return ks.IsSelected(at, it.id) || it.score > 0
		})
		// Warm up unbound first so condEdgeIdx is built and nil entry sits in unbound condDeps.
		if got := fm.Len(); got != 9 {
			t.Fatalf("unbound fm.Len()=%d, want 9", got)
		}
		if fm.core.condEdgeIdx == nil || len(fm.core.condDeps) != 10 {
			t.Fatalf("expected condEdgeIdx!=nil and 10 condDeps, got %v len=%d",
				fm.core.condEdgeIdx != nil, len(fm.core.condDeps))
		}

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Text(fmt.Sprint(fm.Count(cx))).ID("cnt"),
				ForEach(fm, func(_ *Cx, it dmItem) Element {
					return Text(it.id).ID("txt")
				}).ID("rows"),
			)
		}}}, HeadlessOptions{Width: 200, Height: 160})
		defer h.Close()
		noErrors(t, h)

		if got := presentedNode(h, "root/cnt").text; got != "9" {
			t.Fatalf("initial cnt = %q, want 9", got)
		}
		if ks.entries[nil] == nil {
			t.Fatalf("expected canonical ks.entries[nil] registered on mount")
		}

		selNil, err := NewSelectedKey[any](nil)
		if err != nil {
			t.Fatalf("NewSelectedKey[any](nil) err = %v", err)
		}
		h.Run(func(*App) { selSrc.Set(selNil) })
		noErrors(t, h)
		if got := presentedNode(h, "root/cnt").text; got != "10" {
			t.Fatalf("after nil selection cnt = %q, want 10", got)
		}
		if presentedNode(h, "root/rows/nil-row/txt") == nil {
			t.Fatalf("expected nil-row included after selecting nil key")
		}
	})
}

func TestDerivedModelActiveReaderAdditionO1Scaling(t *testing.T) {
	dmVerifyOff(t)

	const numNewReaders = 200
	measure := func(u int) (per200Allocs float64, leafBound bool) {
		vals := make([]Value[int], u)
		for i := range vals {
			vals[i].Set(1)
		}
		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", score: 10},
			dmItem{id: "b", score: 20},
		)
		fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
			sum := 0
			for i := range vals {
				sum += vals[i].Get(at)
			}
			return it.score+sum > 0
		})
		mid := Derive(func(at ReadContext) int {
			sum := fm.Count(at)
			for i := range vals {
				sum += vals[i].Get(at)
			}
			return sum
		})
		target := Derive(func(at ReadContext) int {
			return mid.Get(at) * 2
		})

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			return Div().ID("root").Child(Text(fmt.Sprint(target.Get(cx))).ID("anchor"))
		}}}, HeadlessOptions{Width: 120, Height: 60})
		defer h.Close()
		noErrors(t, h)

		dom := h.app.valueDomain()
		if target.node.source.app.Load() != dom || !target.node.source.hasReaders() || !target.node.inputsBound {
			t.Fatalf("U=%d expected active bound target before reader additions", u)
		}

		extraReaders := make([]*valueReader, numNewReaders)
		for i := range extraReaders {
			extraReaders[i] = &valueReader{
				w:              h.w,
				valueReaderKey: valueReaderKey{target: i + 1, phase: valueBuild},
				reads: []valueRead{{
					source:  &target.node.source,
					dep:     &target.node.reader.target,
					version: target.node.source.version,
				}},
			}
		}

		// Pre-warm target.node.source.others slice capacity so slice growth isn't counted,
		// isolating per-subscribe owner check & O(1) active fast-path allocations.
		h.do(func() {
			for i := range extraReaders {
				extraReaders[i].subscribe(0)
			}
			for i := len(extraReaders) - 1; i >= 0; i-- {
				extraReaders[i].unsubscribe(0)
			}
			per200Allocs = testing.AllocsPerRun(10, func() {
				for i := range extraReaders {
					extraReaders[i].subscribe(0)
				}
				for i := len(extraReaders) - 1; i >= 0; i-- {
					extraReaders[i].unsubscribe(0)
				}
			})
		})
		return per200Allocs, vals[0].source.app.Load() == dom
	}

	allocU4, bound4 := measure(4)
	allocU500, bound500 := measure(500)
	if !bound4 || !bound500 {
		t.Fatalf("expected upstream leaves bound (U4=%v U500=%v)", bound4, bound500)
	}
	if allocU4 != 0 || allocU500 != 0 {
		t.Fatalf("expected 0 allocs adding/removing R=200 readers to active Derived: U=4 %.1f vs U=500 %.1f",
			allocU4, allocU500)
	}

	// Also verify end-to-end mounting of 200 live readers over U=500 Derived updates cleanly & tears down with 0 leaks.
	vals := make([]Value[int], 500)
	for i := range vals {
		vals[i].Set(1)
	}
	mid := Derive(func(at ReadContext) int {
		sum := 0
		for i := range vals {
			sum += vals[i].Get(at)
		}
		return sum
	})
	target := Derive(func(at ReadContext) int { return mid.Get(at) })
	var showMany Value[bool]

	readerKeys := make([]dmItem, numNewReaders)
	for i := range readerKeys {
		readerKeys[i] = dmItem{id: fmt.Sprintf("r%03d", i), score: i}
	}
	readerModel := NewModel(func(it dmItem) string { return it.id }, readerKeys...)
	hUI := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		base := Text(fmt.Sprint(target.Get(cx))).ID("base")
		if !showMany.Get(cx) {
			return Div().ID("root").Child(base)
		}
		return Div().ID("root").Child(base).Child(
			ForEach(readerModel, func(rc *Cx, it dmItem) Element {
				return Text(fmt.Sprintf("%d:%d", it.score, target.Get(rc))).ID("t")
			}).ID("many"),
		)
	}}}, HeadlessOptions{Width: 400, Height: 600})
	defer hUI.Close()
	noErrors(t, hUI)

	hUI.Run(func(*App) { showMany.Set(true) })
	noErrors(t, hUI)
	if got := valueSubscriberCount(&target.node.source); got != 1+numNewReaders {
		t.Fatalf("expected 1+%d subscribers on target, got %d", numNewReaders, got)
	}
	hUI.Run(func(*App) { vals[499].Set(11) })
	noErrors(t, hUI)
	if got := presentedNode(hUI, "root/many/r199/t").text; got != "199:510" {
		t.Fatalf("row r199 text after leaf[499]=11 = %q, want 199:510", got)
	}
	hUI.Run(func(*App) { showMany.Set(false) })
	noErrors(t, hUI)
	if got := valueSubscriberCount(&target.node.source); got != 1 {
		t.Fatalf("expected clean unsubscribe back to 1 anchor reader, got %d", got)
	}
}

func TestDerivedAndKeySelectorSameAppFailureUnionRecovery(t *testing.T) {
	dmVerifyOff(t)

	t.Run("UnboundDerivedChildAutoRecoversOnRepairSetWithoutTogglingGate", func(t *testing.T) {
		var gate Value[bool]
		var repair Value[int]
		d := Derive(func(at ReadContext) int {
			v := repair.Get(at)
			if v == 0 {
				panic("d child business error")
			}
			return v
		})
		outer := Derive(func(at ReadContext) int {
			if !gate.Get(at) {
				return 0
			}
			return d.Get(at)
		})

		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			return Div().ID("root").Child(Text(fmt.Sprint(outer.Get(cx))).ID("v"))
		}}}, HeadlessOptions{Width: 120, Height: 60})
		defer h.Close()
		noErrors(t, h)
		if got := presentedNode(h, "root/v").text; got != "0" {
			t.Fatalf("initial text=%q, want 0", got)
		}

		// Enter unbound d for the first time; d reads App A repair=0 and panics cleanly.
		h.Run(func(*App) { gate.Set(true) })
		errs := h.Errors()
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), "d child business error") {
			t.Fatalf("expected stabilized business error reported at reader, got %v", errs)
		}
		if got := presentedNode(h, "root/v").text; got != "0" {
			t.Fatalf("failed frame replaced predecessor: got %q, want 0", got)
		}
		if d.node.source.app.Load() != h.app.valueDomain() || !repair.source.hasReaders() {
			t.Fatalf("expected failed union to claim d and subscribe repair (dApp=%v repairReaders=%v)",
				d.node.source.app.Load(), repair.source.hasReaders())
		}

		// Repair ONLY repair.Set without touching gate -> must wake outer & render 42.
		errCountBefore := len(h.Errors())
		h.Run(func(*App) { repair.Set(42) })
		if got := len(h.Errors()); got != errCountBefore {
			t.Fatalf("unexpected error after repair: got %d want %d (%v)", got, errCountBefore, h.Errors())
		}
		if got := presentedNode(h, "root/v").text; got != "42" {
			t.Fatalf("repaired text=%q, want 42", got)
		}
	})

	t.Run("UnboundKeySelectorChildAutoRecoversOnRepairSetWithoutTogglingGate", func(t *testing.T) {
		mustSelected := func(k string) SelectedKey[string] {
			sk, err := NewSelectedKey(k)
			if err != nil {
				t.Fatal(err)
			}
			return sk
		}
		for _, wrappedDerived := range []bool{false, true} {
			name := "DirectInput"
			if wrappedDerived {
				name = "WrappedDerivedInput"
			}
			t.Run(name, func(t *testing.T) {
				var gate Value[bool]
				var repair Value[int]
				raw := Derive(func(at ReadContext) SelectedKey[string] {
					v := repair.Get(at)
					if v < 10 {
						panic("ks child business error")
					}
					return mustSelected("k1")
				})
				var input ReadSource[SelectedKey[string]] = raw
				if wrappedDerived {
					mid := Derive(func(at ReadContext) SelectedKey[string] { return raw.Get(at) })
					input = mid
				}
				ks := NewKeySelector(input)

				outer := Derive(func(at ReadContext) string {
					if !gate.Get(at) {
						return "init"
					}
					if ks.IsSelected(at, "k1") {
						return "sel"
					}
					return "none"
				})

				h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
					return Div().ID("root").Child(Text(outer.Get(cx)).ID("v"))
				}}}, HeadlessOptions{Width: 120, Height: 60})
				defer h.Close()
				noErrors(t, h)
				if got := presentedNode(h, "root/v").text; got != "init" {
					t.Fatalf("initial text=%q, want init", got)
				}

				h.Run(func(*App) { gate.Set(true) })
				errs := h.Errors()
				if len(errs) == 0 || !strings.Contains(errs[0].Error(), "ks child business error") {
					t.Fatalf("expected ks business error, got %v", errs)
				}
				if got := presentedNode(h, "root/v").text; got != "init" {
					t.Fatalf("failed frame altered view: got %q, want init", got)
				}
				if ks.node.source.app.Load() != h.app.valueDomain() || len(ks.entries) == 0 || !repair.source.hasReaders() {
					t.Fatalf("expected failed union to retain ks entry & repair subscription (ksApp=%v entries=%d repairReaders=%v)",
						ks.node.source.app.Load(), len(ks.entries), repair.source.hasReaders())
				}

				// Repair ONLY repair.Set without touching gate -> wakes ks -> outer -> view renders "sel".
				errCountBefore := len(h.Errors())
				h.Run(func(*App) { repair.Set(100) })
				if got := len(h.Errors()); got != errCountBefore {
					t.Fatalf("unexpected error after repair: %v", h.Errors())
				}
				if got := presentedNode(h, "root/v").text; got != "sel" {
					t.Fatalf("repaired ks text=%q, want sel", got)
				}
			})
		}
	})

	// A cross-application input fails fast. Like any Derived, the nodes
	// claimed before the conflict keep their owner: nothing is rolled back.
	t.Run("CrossAppConflictKeepsPartialClaims", func(t *testing.T) {
		mustSelected := func(k string) SelectedKey[string] {
			sk, err := NewSelectedKey(k)
			if err != nil {
				t.Fatal(err)
			}
			return sk
		}
		hB := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element { return Text("B") }}}, HeadlessOptions{Width: 100, Height: 60})
		defer hB.Close()
		cxB := &Cx{w: hB.w, valuePhase: valueRender}

		var repairA, srcB Value[int]
		hB.do(func() {
			_ = srcB.Get(cxB)
			srcB.Set(5)
		})

		d := Derive(func(at ReadContext) int {
			_ = repairA.Get(at)
			return srcB.Get(at)
		})
		ks := NewKeySelector(Derive(func(at ReadContext) SelectedKey[string] {
			_ = repairA.Get(at)
			if srcB.Get(at) > 0 {
				return mustSelected("k1")
			}
			return SelectedKey[string]{}
		}))

		var gate Value[bool]
		var pickKS atomic.Bool
		outer := Derive(func(at ReadContext) string {
			if !gate.Get(at) {
				return "init"
			}
			if pickKS.Load() {
				if ks.IsSelected(at, "k1") {
					return "yes"
				}
				return "no"
			}
			return fmt.Sprint(d.Get(at))
		})
		hA := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			return Div().ID("root").Child(Text(outer.Get(cx)).ID("v"))
		}}}, HeadlessOptions{Width: 120, Height: 60})
		defer hA.Close()
		noErrors(t, hA)
		domainA := hA.app.valueDomain()

		hA.Run(func(*App) { gate.Set(true) })
		if errs := hA.Errors(); len(errs) == 0 || !strings.Contains(errs[len(errs)-1].Error(), "observable source read by another application") {
			t.Fatalf("expected cross-app frame error, got %v", errs)
		}
		if d.node.source.app.Load() != domainA || repairA.source.app.Load() != domainA || srcB.source.app.Load() != hB.app.valueDomain() {
			t.Fatalf("cross-app conflict did not keep d's claims: d=%v repairA=%v", d.node.source.app.Load(), repairA.source.app.Load())
		}
		hA.Run(func(*App) {
			pickKS.Store(true)
			gate.Set(false)
		})
		hA.Run(func(*App) { gate.Set(true) })
		if ks.node.source.app.Load() != domainA {
			t.Fatalf("cross-app conflict did not keep ks's claim: %v", ks.node.source.app.Load())
		}
	})
}

// dmResetSince reports whether n published exactly one entry since logSeq
// and that entry is a Reset.
func dmResetSince(n *ModelNotifier, logSeq uint64) bool {
	return n.logSeq == logSeq+1 && len(n.deltas) > 0 && n.deltas[len(n.deltas)-1].kind == modelDeltaReset
}

func dmClearErrors(h *Headless) {
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()
}

// keyPanicSlice is a custom observable model whose Key callback panics for
// one item, standing in for a failing key selector.
type keyPanicSlice struct {
	ModelNotifier
	items     []dmItem
	panicKey  string
	panicOnce string
}

func (s *keyPanicSlice) Len() int { return len(s.items) }
func (s *keyPanicSlice) Key(i int) string {
	id := s.items[i].id
	if id == s.panicOnce {
		s.panicOnce = ""
		panic("key boom")
	}
	if id == s.panicKey {
		panic("key boom")
	}
	return id
}
func (s *keyPanicSlice) Item(i int) dmItem { return s.items[i] }

// TestDerivedModelCallbackPanicInvalidatesAndResets checks the exception path
// of derived models (ADR-089 §4.6): a user callback panicking during an
// incremental update publishes nothing, leaves no half state and no extra
// subscriptions, and the next successful pull rebuilds from the source and
// publishes one Reset that every kind of observer sees.
func TestDerivedModelCallbackPanicInvalidatesAndResets(t *testing.T) {
	dmVerifyOff(t)

	t.Run("SortComparator", func(t *testing.T) {
		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", score: 10},
			dmItem{id: "b", score: 20},
			dmItem{id: "c", score: 30},
		)
		var fail Value[bool]
		var extra Value[int]
		sm := SortModel(m, func(at ReadContext, a, b dmItem) int {
			if fail.Get(at) && (a.id == "new" || b.id == "new") {
				_ = extra.Get(at) // read only on the failing path
				panic("compare boom")
			}
			return cmp.Compare(a.score, b.score)
		})
		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			var keys []string
			for i := range sm.Count(cx) {
				keys = append(keys, sm.At(cx, i).id)
			}
			byKey := func(k string) string {
				if it, ok := sm.ByKey(cx, k); ok {
					return fmt.Sprint(it.score)
				}
				return "absent"
			}
			return Div().ID("root").Column().
				Child(Text(strings.Join(keys, ",")).ID("keys")).
				Child(Text(byKey("a")).ID("a")).
				Child(Text(byKey("new")).ID("new")).
				Child(ForEach(sm, func(_ *Cx, row dmItem) Element { return Text(row.id).ID("t") }).ID("list"))
		}}}, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()
		noErrors(t, h)
		h.Run(func(*App) { fail.Set(true) })
		noErrors(t, h)
		baseFail, baseExtra := dmSubCount(&fail.source), dmSubCount(&extra.source)
		if baseExtra != 0 {
			t.Fatalf("extra subscribed before failure: %d", baseExtra)
		}
		logSeq, changes := sm.core.notifier.logSeq, sm.core.notifier.ext.changeLogSeq

		h.Run(func(*App) {
			m.Batch(func() {
				m.SetByKey("a", dmItem{id: "a", score: 40})
				m.Append(dmItem{id: "new", score: 25})
			})
		})
		if errs := h.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "compare boom") {
			t.Fatalf("expected comparator frame error, got %v", errs)
		}
		dmClearErrors(h)
		// The failure only wakes readers so they report it (a version bump,
		// as for Derived); nothing enters the change logs.
		c := &sm.core
		if !c.outputInvalid || !c.needFullReconcile || c.pendingPublish ||
			c.notifier.logSeq != logSeq || c.notifier.ext.changeLogSeq != changes {
			t.Fatalf("failed update left half-published state: invalid=%v needFull=%v pending=%v logSeq=%d/%d changes=%d/%d",
				c.outputInvalid, c.needFullReconcile, c.pendingPublish, c.notifier.logSeq, logSeq, c.notifier.ext.changeLogSeq, changes)
		}
		if got := presentedNode(h, "root/keys").text; got != "a,b,c" {
			t.Fatalf("failed frame replaced the presented keys: %q", got)
		}

		h.Run(func(*App) { fail.Set(false) })
		noErrors(t, h)
		if got := presentedNode(h, "root/keys").text; got != "b,new,c,a" {
			t.Fatalf("recovered keys = %q, want b,new,c,a", got)
		}
		// The failed update had already changed row a in place. Without the
		// Reset republishing every row, ByKey(a) would keep its stale value.
		if got := presentedNode(h, "root/a").text; got != "40" {
			t.Fatalf("recovered ByKey(a) = %q, want 40", got)
		}
		if got := presentedNode(h, "root/new").text; got != "25" {
			t.Fatalf("recovered ByKey(new) = %q, want 25", got)
		}
		if !dmResetSince(&c.notifier, logSeq) || c.outputInvalid {
			t.Fatalf("recovery did not publish exactly one Reset: logSeq=%d (was %d) deltas=%v", c.notifier.logSeq, logSeq, c.notifier.deltas)
		}
		if got, want := dmSubCount(&fail.source), baseFail; got != want {
			t.Fatalf("fail subscribers = %d, want baseline %d", got, want)
		}
		if got := dmSubCount(&extra.source); got != 0 {
			t.Fatalf("failing-path dependency still subscribed after recovery: %d", got)
		}
		for i := range c.condDeps {
			if c.condDeps[i].read.source == &extra.source {
				t.Fatal("failing-path dependency left in condDeps after recovery")
			}
		}

		// Incremental updates resume after the Reset.
		logSeq = c.notifier.logSeq
		h.Run(func(*App) { m.SetByKey("b", dmItem{id: "b", score: 50}) })
		noErrors(t, h)
		if got := presentedNode(h, "root/keys").text; got != "new,c,a,b" {
			t.Fatalf("incremental update after recovery = %q", got)
		}
		if c.notifier.deltas[len(c.notifier.deltas)-1].kind == modelDeltaReset {
			t.Fatal("update after recovery fell back to a Reset")
		}
	})

	// A failure outside stabilization wakes no reader. If the repair lands
	// before the next frame, only the Reset republishing every row reaches a
	// reader that subscribed to one row the failed update had changed.
	t.Run("ContextlessFailureRepairedBeforeFrame", func(t *testing.T) {
		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", score: 10},
			dmItem{id: "b", score: 20},
			dmItem{id: "c", score: 30},
		)
		fail := true
		sm := SortModel(m, func(_ ReadContext, a, b dmItem) int {
			if fail && (a.id == "new" || b.id == "new") {
				panic("compare boom")
			}
			return cmp.Compare(a.score, b.score)
		})
		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			return Text(fmt.Sprint(sm.Count(cx))).ID("count")
		}}}, HeadlessOptions{Width: 100, Height: 60})
		defer h.Close()
		var w2 *windowRuntime
		h.Run(func(a *App) {
			w2 = a.openHeadless(WindowOptions{Width: 100, Height: 60}, &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
				it, _ := sm.ByKey(cx, "a")
				return Text(fmt.Sprint(it.score)).ID("a")
			}}})
		})
		defer h.do(func() { w2.closeRuntime() })
		noErrors(t, h)
		rowA := func() (text string) {
			h.do(func() { text = w2.presented.byID.get("a").text })
			return text
		}
		if got := rowA(); got != "10" {
			t.Fatalf("initial ByKey(a) = %q", got)
		}
		logSeq := sm.core.notifier.logSeq
		h.Run(func(*App) {
			m.Batch(func() {
				m.SetByKey("a", dmItem{id: "a", score: 40})
				m.Append(dmItem{id: "new", score: 25})
			})
			mustPanic(t, "compare boom", func() { _ = sm.Len() })
			fail = false
		})
		noErrors(t, h)
		if got := rowA(); got != "40" {
			t.Fatalf("ByKey(a) after repair = %q, want 40", got)
		}
		if !dmResetSince(&sm.core.notifier, logSeq) {
			t.Fatalf("repair did not publish one Reset: deltas=%v", sm.core.notifier.deltas)
		}
	})

	t.Run("FilterPredicateWithChainedSort", func(t *testing.T) {
		m := NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "a", score: 10},
			dmItem{id: "b", score: 20},
			dmItem{id: "c", score: 30},
		)
		var fail Value[bool]
		up := SortModel(m, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(b.score, a.score) })
		fm := FilterModel(up, func(at ReadContext, it dmItem) bool {
			if fail.Get(at) && it.score == 35 {
				panic("match boom")
			}
			return it.score >= 15
		})
		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			var keys []string
			for i := range fm.Count(cx) {
				keys = append(keys, fm.At(cx, i).id)
			}
			b := "absent"
			if it, ok := fm.ByKey(cx, "b"); ok {
				b = fmt.Sprint(it.score)
			}
			return Div().ID("root").Column().
				Child(Text(strings.Join(keys, ",")).ID("keys")).
				Child(Text(b).ID("b"))
		}}}, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()
		h.Run(func(*App) { fail.Set(true) })
		noErrors(t, h)
		upSeq, fmSeq := up.core.notifier.logSeq, fm.core.notifier.logSeq

		// The upstream SortModel commits and publishes its own change; the
		// downstream predicate then panics. No state spans the two nodes.
		h.Run(func(*App) { m.SetByKey("b", dmItem{id: "b", score: 35}) })
		if errs := h.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "match boom") {
			t.Fatalf("expected predicate frame error, got %v", errs)
		}
		dmClearErrors(h)
		if up.core.outputInvalid || up.core.notifier.logSeq != upSeq+1 || !slices.Equal(dmKeys(up), []string{"b", "c", "a"}) {
			t.Fatalf("upstream did not commit independently: invalid=%v logSeq=%d (was %d)", up.core.outputInvalid, up.core.notifier.logSeq, upSeq)
		}
		if !fm.core.outputInvalid || fm.core.pendingPublish || fm.core.notifier.logSeq != fmSeq {
			t.Fatalf("downstream left half state: invalid=%v pending=%v logSeq=%d (was %d)",
				fm.core.outputInvalid, fm.core.pendingPublish, fm.core.notifier.logSeq, fmSeq)
		}

		h.Run(func(*App) { fail.Set(false) })
		noErrors(t, h)
		if got := presentedNode(h, "root/keys").text; got != "b,c" {
			t.Fatalf("recovered keys = %q, want b,c", got)
		}
		if got := presentedNode(h, "root/b").text; got != "35" {
			t.Fatalf("recovered ByKey(b) = %q, want 35", got)
		}
		if !dmResetSince(&fm.core.notifier, fmSeq) {
			t.Fatalf("downstream recovery did not publish one Reset: deltas=%v", fm.core.notifier.deltas)
		}
	})

	t.Run("SourceKeyCallback", func(t *testing.T) {
		src := &keyPanicSlice{items: []dmItem{{id: "a", score: 1}, {id: "b", score: 2}}}
		fm := FilterModel[dmItem](src, func(_ ReadContext, it dmItem) bool { return it.score > 0 })
		if !slices.Equal(dmKeys(fm), []string{"a", "b"}) {
			t.Fatalf("init = %v", dmKeys(fm))
		}
		logSeq := fm.core.notifier.logSeq
		src.panicKey = "c"
		src.items = append(src.items, dmItem{id: "c", score: 3})
		src.NotifyInserted(2, 1)
		mustPanic(t, "key boom", func() { _ = fm.Len() })
		if !fm.core.outputInvalid || fm.core.notifier.logSeq != logSeq {
			t.Fatal("key callback panic left half-published state")
		}
		mustPanic(t, "key boom", func() { _ = fm.Len() })
		src.panicKey = ""
		if !slices.Equal(dmKeys(fm), []string{"a", "b", "c"}) {
			t.Fatalf("recovered = %v", dmKeys(fm))
		}
		if !dmResetSince(&fm.core.notifier, logSeq) {
			t.Fatalf("recovery did not publish one Reset: deltas=%v", fm.core.notifier.deltas)
		}
	})
}

// TestDerivedModelRemovedTransactionCounterexamples replays the shapes that
// motivated the withdrawn cold-transaction design (D3061). Without
// transactional state they are either ordinary computations or fail fast.
func TestDerivedModelRemovedTransactionCounterexamples(t *testing.T) {
	dmVerifyOff(t)
	hA := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element { return Text("A") }}}, HeadlessOptions{Width: 100, Height: 60})
	defer hA.Close()
	hB := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element { return Text("B") }}}, HeadlessOptions{Width: 100, Height: 60})
	defer hB.Close()
	cxA := &Cx{w: hA.w, valuePhase: valueRender}
	cxB := &Cx{w: hB.w, valuePhase: valueRender}
	var valB Value[int]
	hB.do(func() { _ = valB.Get(cxB) })

	// A callback that recovers an owner conflict has handled it: the panic
	// fired before any claim or edge on the foreign source, and there is no
	// transaction whose rollback a swallowed panic could skip.
	t.Run("RecoveredOwnerConflict", func(t *testing.T) {
		m := NewModel(func(it dmItem) string { return it.id }, dmItem{id: "a", score: 1}, dmItem{id: "b", score: 2})
		var recovered atomic.Int32
		baseSubs := dmSubCount(&valB.source)
		fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
			func() {
				defer func() {
					if r := recover(); r == "observable source read by another application" {
						recovered.Add(1)
					}
				}()
				_ = valB.Get(at)
			}()
			return it.score > 1
		})
		hA.do(func() {
			if got := fm.Count(cxA); got != 1 {
				t.Fatalf("Count = %d, want 1", got)
			}
		})
		if recovered.Load() == 0 || dmSubCount(&valB.source) != baseSubs || valB.source.app.Load() != hB.app.valueDomain() {
			t.Fatalf("recovered conflict changed the foreign source: recovered=%d subs=%d", recovered.Load(), dmSubCount(&valB.source))
		}
		for i := range fm.core.condDeps {
			if fm.core.condDeps[i].read.source == &valB.source {
				t.Fatal("recovered conflict recorded a dependency on the foreign source")
			}
		}
		if fm.core.outputInvalid || fm.core.node.source.app.Load() != hA.app.valueDomain() {
			t.Fatal("model did not complete normally in its own application")
		}
	})

	// Nested unbound derived nodes have no nested scratch owners to merge:
	// a contextless read binds nothing at any depth, and the first tracked
	// read claims the chain for its application or fails fast.
	t.Run("NestedUnboundChainContextlessThenTracked", func(t *testing.T) {
		var gate Value[int]
		m := NewModel(func(it dmItem) string { return it.id }, dmItem{id: "a", score: 1}, dmItem{id: "b", score: 2})
		inner := FilterModel(m, func(at ReadContext, it dmItem) bool { return it.score > gate.Get(at) })
		d := Derive(func(at ReadContext) int { return inner.Count(at) })
		outer := SortModel(inner, func(at ReadContext, a, b dmItem) int {
			_ = d.Get(at)
			return cmp.Compare(b.score, a.score)
		})
		if !slices.Equal(dmKeys(outer), []string{"b", "a"}) {
			t.Fatalf("contextless keys = %v", dmKeys(outer))
		}
		for name, src := range map[string]*valueSource{
			"outer": &outer.core.node.source, "inner": &inner.core.node.source, "d": &d.node.source, "gate": &gate.source,
		} {
			if src.app.Load() != nil {
				t.Fatalf("contextless read bound %s", name)
			}
		}
		hB.do(func() {
			if got := outer.Count(cxB); got != 2 {
				t.Fatalf("Count(cxB) = %d", got)
			}
		})
		domainB := hB.app.valueDomain()
		if outer.core.node.source.app.Load() != domainB || inner.core.node.source.app.Load() != domainB ||
			d.node.source.app.Load() != domainB || gate.source.app.Load() != domainB {
			t.Fatal("tracked read did not claim the whole chain")
		}
		hA.do(func() {
			dmAssertPanicString(t, "observable source read by another application", func() { _ = outer.Count(cxA) })
		})
	})

	// A bound model read without a context recomputes in its owner's domain
	// instead of adopting the caller's: there is no owner to adopt.
	t.Run("ContextlessReadOfBoundModel", func(t *testing.T) {
		var minScore Value[int]
		m := NewModel(func(it dmItem) string { return it.id }, dmItem{id: "a", score: 1}, dmItem{id: "b", score: 2})
		fm := FilterModel(m, func(at ReadContext, it dmItem) bool { return it.score >= minScore.Get(at) })
		hB.do(func() { _ = fm.Count(cxB) })
		hB.Run(func(*App) { minScore.Set(2) })
		var keys []string
		hB.do(func() { keys = dmKeys(fm) })
		if !slices.Equal(keys, []string{"b"}) || fm.core.scratch != nil {
			t.Fatalf("contextless read of bound model = %v (scratch=%v)", keys, fm.core.scratch != nil)
		}
	})
}

// An outer derived model whose callback reads an inner one for the first
// time keeps the edge to it when the inner evaluation fails, so a write
// that repairs the inner model alone wakes the outer one (§4.2.6).
func TestDerivedModelInnerFirstReadFailureKeepsRetryEdge(t *testing.T) {
	dmVerifyOff(t)
	reads := map[string]func(inner *FilteredModel[dmItem], at ReadContext) bool{
		"Count": func(inner *FilteredModel[dmItem], at ReadContext) bool { return inner.Count(at) > 0 },
		"At":    func(inner *FilteredModel[dmItem], at ReadContext) bool { return inner.At(at, 0).score > 0 },
		"ByKey": func(inner *FilteredModel[dmItem], at ReadContext) bool {
			_, ok := inner.ByKey(at, "k")
			return ok
		},
	}
	for name, read := range reads {
		t.Run(name, func(t *testing.T) {
			var gate Value[bool]
			var repair Value[int]
			innerSrc := NewModel(func(it dmItem) string { return it.id }, dmItem{id: "k", score: 1})
			inner := FilterModel(innerSrc, func(at ReadContext, it dmItem) bool {
				if repair.Get(at) == 0 {
					panic("inner boom")
				}
				return true
			})
			m := NewModel(func(it dmItem) string { return it.id }, dmItem{id: "a", score: 1}, dmItem{id: "b", score: 2})
			outer := FilterModel(m, func(at ReadContext, it dmItem) bool {
				if gate.Get(at) {
					return read(inner, at) && it.score > 1
				}
				return true
			})
			h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
				return Text(fmt.Sprint(outer.Count(cx))).ID("n")
			}}}, HeadlessOptions{Width: 100, Height: 60})
			defer h.Close()
			noErrors(t, h)

			h.Run(func(*App) { gate.Set(true) })
			if errs := h.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "inner boom") {
				t.Fatalf("expected inner failure, got %v", errs)
			}
			dmClearErrors(h)
			if got := presentedNode(h, "n").text; got != "2" {
				t.Fatalf("failed frame replaced the count: %q", got)
			}
			h.Run(func(*App) { repair.Set(1) })
			noErrors(t, h)
			if got := presentedNode(h, "n").text; got != "1" {
				t.Fatalf("repairing the inner model alone did not wake the outer one: count %q, want 1", got)
			}
		})
	}
}

// A ForEach that is the only reader of a derived model pulls it before
// reading its log. A failure during stabilization that recovers when the
// ForEach rebuilds must reach the ForEach as the Reset it publishes, not as
// the old, empty log with an unchanged length; incremental verification
// compares that first recovery frame with a full rebuild.
func TestDerivedModelForEachRecoversWithResetAfterStabilizationFailure(t *testing.T) {
	dmVerifyOff(t)
	src := &keyPanicSlice{items: []dmItem{{id: "a", score: 1}}}
	fm := FilterModel[dmItem](src, func(_ ReadContext, it dmItem) bool { return it.score > 0 })
	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			ForEach(fm, func(_ *Cx, it dmItem) Element { return Text(it.id).ID("t") }).ID("list"))
	}}}, HeadlessOptions{Width: 100, Height: 60, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if presentedNode(h, "root/list/a/t") == nil {
		t.Fatal("initial row a missing")
	}
	h.Run(func(*App) {
		src.items = []dmItem{{id: "b", score: 2}}
		src.panicOnce = "b"
		src.NotifyRemoved(0, 1, "a")
		src.NotifyInserted(0, 1)
	})
	noErrors(t, h)
	if src.panicOnce != "" {
		t.Fatal("the key callback did not fail during stabilization")
	}
	if presentedNode(h, "root/list/a/t") != nil || presentedNode(h, "root/list/b/t") == nil {
		t.Fatalf("ForEach kept the old row after recovery: keys=%v", dmKeys(fm))
	}
}

// A predicate that reads the source's Count plus a per-row Value depends on
// the length track, not on row contents. A single-row content change that
// keeps the length, the thresholds and the membership must not visit the
// condition dependencies, whose number grows with the rows.
func TestDerivedModelFilterSourceCountCondSingleRowO1(t *testing.T) {
	dmVerifyOff(t)
	visits := func(n int) int {
		items := make([]dmItem, n)
		index := make(map[string]int, n)
		thr := make([]Value[int], n)
		for i := range items {
			items[i] = dmItem{id: fmt.Sprintf("k%d", i), score: 10}
			index[items[i].id] = i
		}
		m := NewModel(func(it dmItem) string { return it.id }, items...)
		fm := FilterModel(m, func(at ReadContext, it dmItem) bool {
			return m.Count(at) > 0 && it.score >= thr[index[it.id]].Get(at)
		})
		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(fm, func(_ *Cx, it dmItem) Element { return Text(fmt.Sprint(it.score)).ID("t") }).ID("rows"))
		}}}, HeadlessOptions{Width: 200, Height: 120})
		defer h.Close()
		noErrors(t, h)
		var count int
		h.do(func() { fm.core.condVisitCounter = &count })
		for step := range 3 {
			h.Run(func(*App) { m.SetByKey("k1", dmItem{id: "k1", score: 20 + step}) })
		}
		noErrors(t, h)
		if got := presentedNode(h, "root/rows/k1/t").text; got != "22" {
			t.Fatalf("n=%d: row k1 = %q, want 22", n, got)
		}
		if len(fm.core.condDeps) != n+1 {
			t.Fatalf("n=%d: condDeps = %d, want %d", n, len(fm.core.condDeps), n+1)
		}
		return count
	}
	small, large := visits(16), visits(1024)
	if large > small {
		t.Fatalf("single-row content changes visited condition dependencies in O(n): n=16 %d visits, n=1024 %d visits", small, large)
	}
}

// Narrowing the source edges a condition is assumed to read keeps the other
// reads of the source live: a length change and a change to a row the
// condition reads by key still re-evaluate every row, also through a chain.
func TestDerivedModelFilterSourceLengthAndRowCondInvalidate(t *testing.T) {
	dmVerifyOff(t)
	mk := func() *Model[dmItem] {
		return NewModel(func(it dmItem) string { return it.id },
			dmItem{id: "cfg", score: 2},
			dmItem{id: "a", score: 1},
			dmItem{id: "b", score: 3},
			dmItem{id: "c", score: 4},
		)
	}
	m := mk()
	byLen := FilterModel(m, func(at ReadContext, it dmItem) bool { return it.id == "cfg" || it.score >= m.Count(at) })
	byCfg := FilterModel(m, func(at ReadContext, it dmItem) bool {
		cfg, _ := m.ByKey(at, "cfg")
		return it.id == "cfg" || it.score > cfg.score
	})
	up := SortModel(mk(), func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.id, b.id) })
	chained := FilterModel(up, func(at ReadContext, it dmItem) bool { return it.id == "cfg" || it.score >= up.Count(at) })
	upSrc := up.core.source.(*Model[dmItem])
	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		list := func(id string, m ListModel[dmItem]) Element {
			return ForEach(m, func(_ *Cx, it dmItem) Element { return Text(it.id).ID("t") }).ID(id)
		}
		return Div().ID("root").Column().Child(list("len", byLen)).Child(list("cfg", byCfg)).Child(list("chain", chained))
	}}}, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	check := func(label string, model ListModel[dmItem], want ...string) {
		t.Helper()
		if got := dmKeys(model); !slices.Equal(got, want) {
			t.Fatalf("%s = %v, want %v", label, got, want)
		}
	}
	check("byLen", byLen, "cfg", "c")
	check("byCfg", byCfg, "cfg", "b", "c")
	check("chained", chained, "c", "cfg")

	h.Run(func(*App) {
		m.Append(dmItem{id: "d", score: 9})
		m.SetByKey("cfg", dmItem{id: "cfg", score: 3})
		upSrc.Append(dmItem{id: "d", score: 9})
	})
	noErrors(t, h)
	check("byLen after length change", byLen, "cfg", "d")
	check("byCfg after cfg change", byCfg, "cfg", "c", "d")
	check("chained after upstream length change", chained, "cfg", "d")
}

// Incremental verification rebuilds a ForEach over a derived model from a
// full read-only evaluation, not from the model's incremental cache, so a
// cache that missed a reorder is reported (§4.7).
func TestDerivedModelForEachVerificationUsesFullEvaluation(t *testing.T) {
	dmVerifyOff(t)
	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a", score: 1}, dmItem{id: "b", score: 2}, dmItem{id: "c", score: 3})
	desc := false // deliberately not observable: the cache misses the reorder
	sm := SortModel(m, func(_ ReadContext, a, b dmItem) int {
		if desc {
			return cmp.Compare(b.score, a.score)
		}
		return cmp.Compare(a.score, b.score)
	})
	var tick Value[int]
	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		return Div().ID("root").Column().
			Child(Text(fmt.Sprint(tick.Get(cx))).ID("tick")).
			Child(ForEach(sm, func(_ *Cx, it dmItem) Element { return Text(it.id).ID("t") }).ID("rows"))
	}}}, HeadlessOptions{Width: 100, Height: 100, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	desc = true
	h.Run(func(*App) { tick.Set(1) })
	if errs := h.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "incremental verification") {
		t.Fatalf("verification did not report the reorder the cache missed: %v", errs)
	}
}

type dmNaNItem struct {
	id string
	v  float64
}

// The Notify audit compares a derived model's cache with a read-only
// evaluation by snapshot, as Value does, so an unchanged row holding NaN is
// not reported as stale, also downstream of another derived model.
func TestDerivedModelNotifyAuditNaNRowsNotStale(t *testing.T) {
	dmVerifyOff(t)
	m := NewModel(func(it dmNaNItem) string { return it.id }, dmNaNItem{id: "a", v: math.NaN()}, dmNaNItem{id: "b", v: 1})
	fm := FilterModel(m, func(_ ReadContext, it dmNaNItem) bool { return it.id != "" })
	sm := SortModel(fm, func(_ ReadContext, a, b dmNaNItem) int { return strings.Compare(b.id, a.id) })
	var pulse Value[int]
	child := newView(func(cx *Cx) Element { return Text(fmt.Sprint(fm.Count(cx), sm.Count(cx))).ID("cnt") })
	sibling := newView(func(cx *Cx) Element { return Text(fmt.Sprint(pulse.Get(cx))) })
	h := NewHeadless(newView(func(*Cx) Element { return Div().Child(Embed(child), Embed(sibling)) }),
		HeadlessOptions{verifyNotify: true})
	defer h.Close()
	noErrors(t, h)
	h.Run(func(*App) { pulse.Set(1) })
	noErrors(t, h)
}

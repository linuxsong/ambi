package ui

import (
	"cmp"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
)

type modelTestItem struct {
	id    string
	label string
	score int
}

type customRingItem struct {
	id   string
	text string
}

type customTestModel struct {
	ModelNotifier
	items []customRingItem
}

func (m *customTestModel) Len() int                  { return len(m.items) }
func (m *customTestModel) Key(i int) string          { return m.items[i].id }
func (m *customTestModel) Item(i int) customRingItem { return m.items[i] }

func mustPanic(t *testing.T, wantSubstr string, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("expected panic containing %q, did not panic", wantSubstr)
		}
		if wantSubstr != "" && !strings.Contains(fmt.Sprint(r), wantSubstr) {
			t.Fatalf("panic = %q, want substring %q", fmt.Sprint(r), wantSubstr)
		}
	}()
	fn()
}

func TestModelBasicAndValidation(t *testing.T) {
	mustPanic(t, "key function", func() { NewModel[modelTestItem](nil) })
	mustPanic(t, "empty", func() {
		NewModel(func(it modelTestItem) string { return it.id }, modelTestItem{id: ""})
	})
	mustPanic(t, "'/'", func() {
		NewModel(func(it modelTestItem) string { return it.id }, modelTestItem{id: "a/b"})
	})
	mustPanic(t, "duplicate", func() {
		NewModel(func(it modelTestItem) string { return it.id }, modelTestItem{id: "k1"}, modelTestItem{id: "k1"})
	})

	var uninit Model[modelTestItem]
	if uninit.Len() != 0 || uninit.IndexOf("k1") != -1 {
		t.Fatalf("zero Model Len=%d IndexOf=%d, want 0/-1", uninit.Len(), uninit.IndexOf("k1"))
	}
	mustPanic(t, "NewModel", func() { uninit.Set(0, modelTestItem{id: "a"}) })

	m := NewModel(func(it modelTestItem) string { return it.id },
		modelTestItem{id: "a", label: "A", score: 10},
		modelTestItem{id: "b", label: "B", score: 20},
	)
	if m.Len() != 2 || m.Key(0) != "a" || m.Key(1) != "b" || m.Item(1).score != 20 || m.IndexOf("b") != 1 || m.IndexOf("missing") != -1 {
		t.Fatalf("unexpected initial state: len=%d k1=%s idx=%d", m.Len(), m.Key(1), m.IndexOf("b"))
	}

	m.Append(modelTestItem{id: "c", label: "C", score: 30})
	m.Prepend(modelTestItem{id: "z", label: "Z", score: 5})
	if m.Len() != 4 || m.Key(0) != "z" || m.Key(3) != "c" {
		t.Fatalf("after append/prepend: len=%d keys=[%s,%s]", m.Len(), m.Key(0), m.Key(3))
	}

	m.Move(3, 1) // [z, c, a, b]
	if m.Key(0) != "z" || m.Key(1) != "c" || m.Key(2) != "a" || m.Key(3) != "b" {
		t.Fatalf("after Move(3,1): %s %s %s %s", m.Key(0), m.Key(1), m.Key(2), m.Key(3))
	}
	m.Swap(0, 2) // [a, c, z, b]
	if m.Key(0) != "a" || m.Key(2) != "z" || m.IndexOf("z") != 2 || m.IndexOf("a") != 0 {
		t.Fatalf("after Swap(0,2): %s %s idxZ=%d idxA=%d", m.Key(0), m.Key(2), m.IndexOf("z"), m.IndexOf("a"))
	}

	m.SortFunc(func(x, y modelTestItem) int { return cmp.Compare(x.score, y.score) })
	if m.Key(0) != "z" || m.Key(1) != "a" || m.Key(2) != "b" || m.Key(3) != "c" {
		t.Fatalf("after SortFunc: %s %s %s %s", m.Key(0), m.Key(1), m.Key(2), m.Key(3))
	}

	// Update exception safety: collision before commit leaves item untouched.
	mustPanic(t, "duplicate", func() {
		m.Update(0, func(it *modelTestItem) { it.id = "a" })
	})
	if m.Key(0) != "z" {
		t.Fatalf("failed Update mutated key to %q", m.Key(0))
	}
	if !m.UpdateByKey("b", func(it *modelTestItem) { it.label = "B2" }) || m.UpdateByKey("missing", func(*modelTestItem) {}) {
		t.Fatal("UpdateByKey returned unexpected result")
	}
	if m.Item(m.IndexOf("b")).label != "B2" {
		t.Fatalf("UpdateByKey did not apply: %+v", m.Item(m.IndexOf("b")))
	}
	if !m.SetByKey("a", modelTestItem{id: "a", label: "A2", score: 11}) || m.SetByKey("missing", modelTestItem{}) {
		t.Fatal("SetByKey returned unexpected result")
	}
	if !m.RemoveByKey("z") || m.RemoveByKey("z") {
		t.Fatal("RemoveByKey returned unexpected result")
	}
	m.Clear()
	if m.Len() != 0 {
		t.Fatalf("after Clear len=%d", m.Len())
	}
}

func TestModelRemoveBounds(t *testing.T) {
	m := NewModel(func(s string) string { return s }, "a", "b")
	for _, r := range [][2]int{
		{math.MaxInt, 1}, {1, math.MaxInt}, {math.MaxInt, math.MaxInt},
		{math.MaxInt, 0}, {0, math.MaxInt}, {-1, 1}, {1, -1}, {1, 2},
	} {
		mustPanic(t, "ui: Model.Remove range", func() { m.Remove(r[0], r[1]) })
		if m.Len() != 2 || m.IndexOf("a") != 0 || m.IndexOf("b") != 1 {
			t.Fatalf("Remove(%d, %d) mutated the model", r[0], r[1])
		}
	}
	m.Remove(m.Len(), 0)
	m.Remove(1, 1)
	if m.Len() != 1 || m.Item(0) != "a" {
		t.Fatal("valid removal at the end failed")
	}
}

func TestModelGranularSubscriptionsAndBatch(t *testing.T) {
	m := NewModel(func(it modelTestItem) string { return it.id },
		modelTestItem{id: "k1", label: "one", score: 1},
		modelTestItem{id: "k2", label: "two", score: 2},
		modelTestItem{id: "k3", label: "three", score: 3},
	)
	var countRenders, atRenders, byKey2Renders, byKeyMissingRenders int

	type countView struct{ Observed }
	cv := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		countRenders++
		return Text(fmt.Sprint("n=", m.Count(cx))).ID("cnt")
	}}}
	atV := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		atRenders++
		return Text(m.At(cx, 0).label).ID("at0")
	}}}
	k2V := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		byKey2Renders++
		if it, ok := m.ByKey(cx, "k2"); ok {
			return Text(it.label).ID("k2")
		}
		return Text("gone").ID("k2")
	}}}
	missV := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		byKeyMissingRenders++
		if it, ok := m.ByKey(cx, "future"); ok {
			return Text(it.label).ID("miss")
		}
		return Text("absent").ID("miss")
	}}}
	_ = countView{}

	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().
			Child(Embed(cv), Embed(atV), Embed(k2V), Embed(missV))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var verifyNotify bool
	h.do(func() { verifyNotify = h.w.verifyNotify })

	// Equal pure values leave both active reads and dormant checks untouched.
	domain := m.notifier.app.Load()
	writes, version, row := domain.writes, m.notifier.keyChangeVer, m.rowVersionAt(1)
	h.Run(func(*App) {
		m.Set(1, modelTestItem{id: "k2", label: "two", score: 2})
		m.Update(1, func(it *modelTestItem) { it.score = 2 })
		m.Reset([]modelTestItem{m.Item(0), m.Item(1), m.Item(2)})
	})
	noErrors(t, h)
	if domain.writes != writes || m.notifier.keyChangeVer != version || m.rowVersionAt(1) != row {
		t.Fatal("equal pure-value writes advanced versions")
	}
	if !verifyNotify && (countRenders != 1 || atRenders != 1 || byKey2Renders != 1 || byKeyMissingRenders != 1) {
		t.Fatalf("equal writes triggered renders: %d %d %d %d", countRenders, atRenders, byKey2Renders, byKeyMissingRenders)
	}

	// Updating k2 wakes ONLY byKey2.
	h.Run(func(*App) { m.SetByKey("k2", modelTestItem{id: "k2", label: "TWO", score: 20}) })
	noErrors(t, h)
	if presentedNode(h, "root/k2").text != "TWO" {
		t.Fatalf("SetByKey(k2) text=%q, want TWO", presentedNode(h, "root/k2").text)
	}
	if !verifyNotify && (countRenders != 1 || atRenders != 1 || byKey2Renders != 2 || byKeyMissingRenders != 1) {
		t.Fatalf("SetByKey(k2): renders=(%d,%d,%d,%d)", countRenders, atRenders, byKey2Renders, byKeyMissingRenders)
	}

	// Prepend non-matching key wakes count & at0, NOT k2 or missing!
	h.Run(func(*App) { m.Prepend(modelTestItem{id: "k0", label: "ZERO", score: 0}) })
	noErrors(t, h)
	if !verifyNotify && (countRenders != 2 || atRenders != 2 || byKey2Renders != 2 || byKeyMissingRenders != 1) {
		t.Fatalf("Prepend(k0): renders=(%d,%d,%d,%d)", countRenders, atRenders, byKey2Renders, byKeyMissingRenders)
	}
	if presentedNode(h, "root/at0").text != "ZERO" || presentedNode(h, "root/cnt").text != "n=4" {
		t.Fatalf("unexpected texts after prepend")
	}

	// Move does NOT wake count or k2, only at0.
	h.Run(func(*App) { m.Swap(0, 1) })
	noErrors(t, h)
	if !verifyNotify && (countRenders != 2 || atRenders != 3 || byKey2Renders != 2 || byKeyMissingRenders != 1) {
		t.Fatalf("Swap(0,1): renders=(%d,%d,%d,%d)", countRenders, atRenders, byKey2Renders, byKeyMissingRenders)
	}

	// Inserting "future" wakes ONLY missV.
	h.Run(func(*App) { m.Append(modelTestItem{id: "future", label: "HERE", score: 99}) })
	noErrors(t, h)
	if presentedNode(h, "root/miss").text != "HERE" {
		t.Fatalf("Append(future) text=%q, want HERE", presentedNode(h, "root/miss").text)
	}
	if !verifyNotify && (byKeyMissingRenders != 2 || byKey2Renders != 2) {
		t.Fatalf("Append(future): renders=(k2=%d,miss=%d)", byKey2Renders, byKeyMissingRenders)
	}

	// Batch combines multiple mutations into a single flush/render.
	beforeCnt, beforeK2 := countRenders, byKey2Renders
	h.Run(func(*App) {
		m.Batch(func() {
			m.Append(modelTestItem{id: "k4", label: "4"})
			m.Append(modelTestItem{id: "k5", label: "5"})
			m.SetByKey("k2", modelTestItem{id: "k2", label: "TWO-B", score: 22})
			m.Batch(func() {
				m.SetByKey("k2", modelTestItem{id: "k2", label: "TWO-C", score: 23})
			})
		})
	})
	noErrors(t, h)
	if presentedNode(h, "root/k2").text != "TWO-C" || presentedNode(h, "root/cnt").text != "n=7" {
		t.Fatalf("Batch texts: k2=%q cnt=%q", presentedNode(h, "root/k2").text, presentedNode(h, "root/cnt").text)
	}
	if !verifyNotify && (countRenders != beforeCnt+1 || byKey2Renders != beforeK2+1) {
		t.Fatalf("Batch: cnt=%d->%d k2=%d->%d", beforeCnt, countRenders, beforeK2, byKey2Renders)
	}

	// Closing window prunes all rowBuckets and subscriptions cleanly.
	h.Run(func(*App) {
		h.w.closeRuntime()
	})
	if len(m.notifier.rowBuckets) != 0 || m.notifier.lenSrc.hasReaders() || m.notifier.structSrc.hasReaders() {
		t.Fatalf("close leaked subscribers: buckets=%d len=%v struct=%v",
			len(m.notifier.rowBuckets), m.notifier.lenSrc.hasReaders(), m.notifier.structSrc.hasReaders())
	}
}

func TestModelWithDerivedAndSleepReactivation(t *testing.T) {
	m := NewModel(func(it modelTestItem) string { return it.id },
		modelTestItem{id: "a", label: "alpha", score: 10},
		modelTestItem{id: "b", label: "beta", score: 20},
	)
	computes := 0
	scoreA := Derive(func(at ReadContext) int {
		computes++
		if it, ok := m.ByKey(at, "a"); ok {
			return it.score
		}
		return -1
	})
	total := Derive(func(at ReadContext) int {
		return m.Count(at)*100 + scoreA.Get(at)
	})

	var show Value[bool]
	show.Set(true)
	v := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		if !show.Get(cx) {
			return Text("hidden").ID("out")
		}
		return Text(fmt.Sprintf("%d", total.Get(cx))).ID("out")
	}}}
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var verifyNotify bool
	h.do(func() { verifyNotify = h.w.verifyNotify })

	if presentedNode(h, "out").text != "210" || (!verifyNotify && computes != 1) {
		t.Fatalf("initial derived = %q, computes=%d", presentedNode(h, "out").text, computes)
	}

	// Put Derived to sleep: no readers remain on Model.
	h.Run(func(*App) { show.Set(false) })
	noErrors(t, h)
	if len(m.notifier.rowBuckets) != 0 || m.notifier.lenSrc.hasReaders() {
		t.Fatalf("sleeping Derived left readers: buckets=%d len=%v", len(m.notifier.rowBuckets), m.notifier.lenSrc.hasReaders())
	}

	// Mutate while sleeping: does NOT compute Derived or wake window.
	computesWhileHidden := computes
	h.Run(func(*App) {
		m.SetByKey("a", modelTestItem{id: "a", label: "alpha", score: 45})
		m.Append(modelTestItem{id: "c", label: "gamma", score: 30})
	})
	noErrors(t, h)
	if computes != computesWhileHidden {
		t.Fatalf("sleeping Derived recomputed eagerly: computes=%d -> %d", computesWhileHidden, computes)
	}

	// Wake up: sees both new Count=3 and new scoreA=45 -> 345!
	h.Run(func(*App) { show.Set(true) })
	noErrors(t, h)
	if presentedNode(h, "out").text != "345" || (!verifyNotify && computes != 2) {
		t.Fatalf("reactivated derived = %q (want 345), computes=%d", presentedNode(h, "out").text, computes)
	}

	// Writing Model inside Derived must panic safely.
	bad := Derive(func(at ReadContext) int {
		m.Append(modelTestItem{id: "bad", label: "x"})
		return m.Count(at)
	})
	h.do(func() {
		mustPanic(t, "Model write during Derived computation", func() {
			bad.Get(&Cx{w: h.w})
		})
	})
}

func TestModelDormantDerivedContentWrites(t *testing.T) {
	for _, op := range []string{"Reset", "SetByKey", "Update", "Batch"} {
		t.Run(op, func(t *testing.T) {
			a, b := modelTestItem{id: "a", label: "old"}, modelTestItem{id: "b"}
			m := NewModel(func(it modelTestItem) string { return it.id }, a, b)
			computes := 0
			label := Derive(func(at ReadContext) string {
				computes++
				item, _ := m.ByKey(at, "a")
				return item.label
			})
			// A Value controlling visibility would itself advance the write epoch.
			visible := true
			v := newView(func(cx *Cx) Element {
				if !visible {
					return Text("hidden").ID("out")
				}
				return Text(label.Get(cx)).ID("out")
			})
			h := headless(t, v)
			noErrors(t, h)
			if got := presentedNode(h, "out").text; got != "old" {
				t.Fatalf("initial label = %q", got)
			}
			h.do(func() { visible = false; h.w.invalidate(v) })
			noErrors(t, h)
			if len(m.notifier.rowBuckets) != 0 || m.notifier.hasRowChanges() {
				t.Fatal("dormant derived left row subscriptions")
			}
			before := computes
			domain := m.notifier.app.Load()
			writes, version := domain.writes, m.notifier.keyChangeVer
			a.label = "new"
			h.do(func() {
				switch op {
				case "Reset":
					m.Reset([]modelTestItem{a, b})
				case "SetByKey":
					m.SetByKey("a", a)
				case "Update":
					m.Update(0, func(item *modelTestItem) { item.label = a.label })
				case "Batch":
					m.Batch(func() {
						m.Reset([]modelTestItem{a, b})
						m.Batch(func() { m.Update(1, func(item *modelTestItem) { item.score++ }) })
					})
				}
			})
			noErrors(t, h)
			if computes != before || len(m.notifier.rowBuckets) != 0 {
				t.Fatalf("hidden computes = %d, buckets = %d", computes-before, len(m.notifier.rowBuckets))
			}
			if domain.writes != writes+1 || m.notifier.keyChangeVer != version+1 {
				t.Errorf("write and key version increments = %d, %d, want 1, 1", domain.writes-writes, m.notifier.keyChangeVer-version)
			}
			h.do(func() { visible = true; h.w.invalidate(v) })
			noErrors(t, h)
			if got := presentedNode(h, "out").text; got != "new" {
				t.Fatalf("first reactivated label = %q, want new", got)
			}
		})
	}
}

func TestModelWriteGuardsAndCrossAppIsolation(t *testing.T) {
	m := NewModel(func(it modelTestItem) string { return it.id }, modelTestItem{id: "a", label: "A"})
	// Write inside Render triggers error.
	badView := newView(func(cx *Cx) Element {
		_ = m.Count(cx)
		m.Append(modelTestItem{id: "x", label: "X"})
		return Div()
	})
	h := NewHeadless(badView, HeadlessOptions{Width: 200, Height: 100})
	defer h.Close()
	if errs := h.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "Model write during build or paint") {
		t.Fatalf("expected build-phase write error, got %v", errs)
	}

	// Cross-App isolation.
	m2 := NewModel(func(it modelTestItem) string { return it.id }, modelTestItem{id: "a", label: "A"})
	v1 := newView(func(cx *Cx) Element { return Text(fmt.Sprint(m2.Count(cx))).ID("t1") })
	v2 := newView(func(cx *Cx) Element { return Text(fmt.Sprint(m2.Count(cx))).ID("t2") })
	h1 := NewHeadless(v1, HeadlessOptions{Width: 200, Height: 100})
	defer h1.Close()
	noErrors(t, h1)
	h2 := NewHeadless(v2, HeadlessOptions{Width: 200, Height: 100})
	defer h2.Close()
	if errs := h2.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "another application") {
		t.Fatalf("expected cross-app error, got %v", errs)
	}
}

func TestModelObservedSkipAndKeyedStateGuard(t *testing.T) {
	m := NewModel(func(it modelTestItem) string { return it.id }, modelTestItem{id: "a", label: "A", score: 1})
	type rowComp struct {
		ComponentBase
		Observed
		model  *Model[modelTestItem]
		builds *int
	}
	var builds int
	root := newView(func(*Cx) Element {
		return &rowComp{model: m, builds: &builds}
	})
	_ = root
	_ = observablePropPtr((*Model[modelTestItem])(nil))
	_ = observableStateType((*Model[modelTestItem])(nil))
	if !isObservableKeyedStateType(reflect.TypeFor[*Model[modelTestItem]]()) {
		t.Fatal("*Model[T] should be allowed in KeyedState inside Observed components")
	}
	// Verify pointer field *Model[T] passes Observed skip planner.
	plan := observedPropPlanFor(reflect.TypeFor[*rowComp]())
	if plan.skippable {
		t.Fatal("test fixture expected false due to *int field; verify *Model[T] alone is skippable")
	}
	type cleanRowComp struct {
		ComponentBase
		Observed
		model *Model[modelTestItem]
	}
	if !observedPropPlanFor(reflect.TypeFor[*cleanRowComp]()).skippable {
		t.Fatal("*Model[T] field should make Observed component skippable")
	}
}

func TestModelCallbackReentrancyGuardAndZeroAllocs(t *testing.T) {
	keyFn := func(it modelTestItem) string { return it.id }

	assertUnchanged := func(t *testing.T, m *Model[modelTestItem], want ...modelTestItem) {
		t.Helper()
		if m.Len() != len(want) {
			t.Fatalf("len=%d, want %d", m.Len(), len(want))
		}
		for i, w := range want {
			if got := m.Item(i); got != w {
				t.Fatalf("item[%d]=%+v, want %+v", i, got, w)
			}
			if gotIdx := m.IndexOf(w.id); gotIdx != i {
				t.Fatalf("IndexOf(%q)=%d, want %d", w.id, gotIdx, i)
			}
		}
	}

	t.Run("Update-and-UpdateByKey-reentrant-writes", func(t *testing.T) {
		base := []modelTestItem{
			{id: "a", label: "A", score: 1},
			{id: "b", label: "B", score: 2},
		}
		cases := []struct {
			name string
			op   func(m *Model[modelTestItem])
		}{
			{"Remove", func(m *Model[modelTestItem]) { m.Remove(0, 1) }},
			{"RemoveByKey", func(m *Model[modelTestItem]) { m.RemoveByKey("b") }},
			{"Insert", func(m *Model[modelTestItem]) { m.Insert(0, modelTestItem{id: "x", label: "X"}) }},
			{"Append", func(m *Model[modelTestItem]) { m.Append(modelTestItem{id: "x", label: "X"}) }},
			{"Prepend", func(m *Model[modelTestItem]) { m.Prepend(modelTestItem{id: "x", label: "X"}) }},
			{"Swap", func(m *Model[modelTestItem]) { m.Swap(0, 1) }},
			{"Move", func(m *Model[modelTestItem]) { m.Move(0, 1) }},
			{"Set", func(m *Model[modelTestItem]) { m.Set(1, modelTestItem{id: "b", label: "B2"}) }},
			{"SetByKey", func(m *Model[modelTestItem]) { m.SetByKey("b", modelTestItem{id: "b", label: "B2"}) }},
			{"Update", func(m *Model[modelTestItem]) { m.Update(1, func(it *modelTestItem) { it.score = 99 }) }},
			{"UpdateByKey", func(m *Model[modelTestItem]) { m.UpdateByKey("a", func(it *modelTestItem) { it.score = 99 }) }},
			{"SortFunc", func(m *Model[modelTestItem]) {
				m.SortFunc(func(a, b modelTestItem) int { return cmp.Compare(b.score, a.score) })
			}},
			{"Reset", func(m *Model[modelTestItem]) { m.Reset(nil) }},
			{"Clear", func(m *Model[modelTestItem]) { m.Clear() }},
			{"Batch", func(m *Model[modelTestItem]) { m.Batch(func() {}) }},
			{"NotifyChanged", func(m *Model[modelTestItem]) { m.notifier.NotifyChanged("a") }},
		}
		for _, tc := range cases {
			t.Run("Update/"+tc.name, func(t *testing.T) {
				m := NewModel(keyFn, base...)
				mustPanic(t, "Model write during Model callback", func() {
					m.Update(0, func(it *modelTestItem) {
						it.score = 777
						tc.op(m)
					})
				})
				assertUnchanged(t, m, base...)
				// Guard must be released so subsequent updates succeed normally.
				m.Update(0, func(it *modelTestItem) { it.score = 10 })
				if m.Item(0).score != 10 {
					t.Fatalf("subsequent Update failed: %+v", m.Item(0))
				}
			})
			t.Run("UpdateByKey/"+tc.name, func(t *testing.T) {
				m := NewModel(keyFn, base...)
				mustPanic(t, "Model write during Model callback", func() {
					m.UpdateByKey("a", func(it *modelTestItem) {
						it.score = 777
						tc.op(m)
					})
				})
				assertUnchanged(t, m, base...)
				if !m.UpdateByKey("a", func(it *modelTestItem) { it.score = 11 }) || m.Item(0).score != 11 {
					t.Fatalf("subsequent UpdateByKey failed: %+v", m.Item(0))
				}
			})
		}
	})

	t.Run("SortFunc-comparator-reentrancy", func(t *testing.T) {
		base := []modelTestItem{
			{id: "a", score: 20},
			{id: "b", score: 10},
			{id: "c", score: 30},
		}
		for _, tc := range []struct {
			name string
			op   func(m *Model[modelTestItem])
		}{
			{"Remove", func(m *Model[modelTestItem]) { m.Remove(0, 1) }},
			{"Append", func(m *Model[modelTestItem]) { m.Append(modelTestItem{id: "x"}) }},
			{"Swap", func(m *Model[modelTestItem]) { m.Swap(0, 1) }},
			{"Clear", func(m *Model[modelTestItem]) { m.Clear() }},
			{"Update", func(m *Model[modelTestItem]) { m.Update(0, func(it *modelTestItem) { it.score = 1 }) }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				m := NewModel(keyFn, base...)
				mustPanic(t, "Model write during Model callback", func() {
					m.SortFunc(func(a, b modelTestItem) int {
						tc.op(m)
						return cmp.Compare(a.score, b.score)
					})
				})
				assertUnchanged(t, m, base...)
				// Subsequent normal SortFunc succeeds.
				m.SortFunc(func(a, b modelTestItem) int { return cmp.Compare(a.score, b.score) })
				if m.Key(0) != "b" || m.Key(1) != "a" || m.Key(2) != "c" {
					t.Fatalf("post-recovery sort order = [%s %s %s]", m.Key(0), m.Key(1), m.Key(2))
				}
			})
		}
	})

	t.Run("keyFn-reentrancy-in-Set-Insert-Reset", func(t *testing.T) {
		reenter := false
		var m *Model[modelTestItem]
		m = NewModel(func(it modelTestItem) string {
			if reenter && m != nil {
				m.Remove(0, 1)
			}
			return it.id
		}, modelTestItem{id: "a", score: 1}, modelTestItem{id: "b", score: 2})

		reenter = true
		mustPanic(t, "Model write during Model callback", func() {
			m.Set(0, modelTestItem{id: "a", score: 9})
		})
		reenter = false
		assertUnchanged(t, m, modelTestItem{id: "a", score: 1}, modelTestItem{id: "b", score: 2})

		reenter = true
		mustPanic(t, "Model write during Model callback", func() {
			m.Insert(0, modelTestItem{id: "c", score: 3})
		})
		reenter = false
		assertUnchanged(t, m, modelTestItem{id: "a", score: 1}, modelTestItem{id: "b", score: 2})

		reenter = true
		mustPanic(t, "Model write during Model callback", func() {
			m.Reset([]modelTestItem{{id: "x"}})
		})
		reenter = false
		assertUnchanged(t, m, modelTestItem{id: "a", score: 1}, modelTestItem{id: "b", score: 2})

		m.Append(modelTestItem{id: "c", score: 3})
		if m.Len() != 3 {
			t.Fatalf("post keyFn recovery Append len=%d, want 3", m.Len())
		}
	})

	t.Run("callback-panic-releases-guard", func(t *testing.T) {
		m := NewModel(keyFn, modelTestItem{id: "a", score: 2}, modelTestItem{id: "b", score: 1})
		mustPanic(t, "user boom", func() {
			m.UpdateByKey("a", func(it *modelTestItem) {
				it.score = 999
				panic("user boom")
			})
		})
		mustPanic(t, "cmp boom", func() {
			m.SortFunc(func(a, b modelTestItem) int { panic("cmp boom") })
		})
		mustPanic(t, "duplicate Model key", func() {
			m.Update(0, func(it *modelTestItem) { it.id = "b" })
		})
		assertUnchanged(t, m, modelTestItem{id: "a", score: 2}, modelTestItem{id: "b", score: 1})

		// Verify normal mutations work after all panics.
		m.UpdateByKey("a", func(it *modelTestItem) { it.score = 5 })
		m.SortFunc(func(a, b modelTestItem) int { return cmp.Compare(a.score, b.score) })
		if m.Key(0) != "b" || m.Key(1) != "a" || m.Item(1).score != 5 {
			t.Fatalf("after panic recovery: [%s(%d) %s(%d)]", m.Key(0), m.Item(0).score, m.Key(1), m.Item(1).score)
		}
	})

	t.Run("reads-other-models-and-Batch-still-allowed", func(t *testing.T) {
		m1 := NewModel(keyFn, modelTestItem{id: "a", score: 2}, modelTestItem{id: "b", score: 1})
		m2 := NewModel(keyFn, modelTestItem{id: "other", score: 1})
		m1.Batch(func() {
			m1.UpdateByKey("a", func(it *modelTestItem) {
				if m1.Len() != 2 || m1.Item(1).id != "b" || m1.IndexOf("b") != 1 {
					t.Fatalf("read inside Update failed")
				}
				m2.Append(modelTestItem{id: "added", score: 2})
				it.score = 10
			})
			m1.SortFunc(func(a, b modelTestItem) int {
				_ = m1.Len()
				m2.Set(0, modelTestItem{id: "other", score: a.score + b.score})
				return cmp.Compare(a.score, b.score)
			})
		})
		if m1.Key(0) != "b" || m1.Key(1) != "a" || m2.Len() != 2 {
			t.Fatalf("Batch/read/cross-model failed: m1=[%s %s] m2.len=%d", m1.Key(0), m1.Key(1), m2.Len())
		}
	})

	t.Run("zero-allocs-hot-path", func(t *testing.T) {
		m := NewModel(keyFn, modelTestItem{id: "a", score: 1}, modelTestItem{id: "b", score: 2})
		allocsSet := testing.AllocsPerRun(100, func() {
			m.Set(0, modelTestItem{id: "a", score: 2})
			m.Set(0, modelTestItem{id: "a", score: 3})
		})
		allocsUpdate := testing.AllocsPerRun(100, func() {
			m.Update(0, func(it *modelTestItem) { it.score++ })
		})
		allocsUpdateByKey := testing.AllocsPerRun(100, func() {
			if !m.UpdateByKey("a", func(it *modelTestItem) { it.score++ }) {
				t.Fatal("UpdateByKey returned false")
			}
		})
		// Set is 0 allocs; Update/UpdateByKey allocate at most the escaped local `next` copy (<= 1),
		// with 0 allocations added by the reentrancy guard defer.
		if allocsSet != 0 || allocsUpdate > 1 || allocsUpdateByKey > 1 {
			t.Fatalf("Model.Set/Update/UpdateByKey allocs = %v/%v/%v, want 0/<=1/<=1", allocsSet, allocsUpdate, allocsUpdateByKey)
		}
	})
}

type nilEmbeddedModelWrapper struct{ *Model[modelTestItem] }

func (nilEmbeddedModelWrapper) Len() int         { return 2 }
func (nilEmbeddedModelWrapper) Key(i int) string { return []string{"a", "b"}[i] }
func (w nilEmbeddedModelWrapper) Item(i int) modelTestItem {
	return modelTestItem{id: w.Key(i)}
}

type nilEmbeddedFilteredWrapper struct{ *FilteredModel[modelTestItem] }

func (nilEmbeddedFilteredWrapper) Len() int         { return 2 }
func (nilEmbeddedFilteredWrapper) Key(i int) string { return []string{"x", "y"}[i] }
func (w nilEmbeddedFilteredWrapper) Item(i int) modelTestItem {
	return modelTestItem{id: w.Key(i)}
}

type nilEmbeddedSortedWrapper struct{ *SortedModel[modelTestItem] }

func (nilEmbeddedSortedWrapper) Len() int         { return 2 }
func (nilEmbeddedSortedWrapper) Key(i int) string { return []string{"p", "q"}[i] }
func (w nilEmbeddedSortedWrapper) Item(i int) modelTestItem {
	return modelTestItem{id: w.Key(i)}
}

func TestNilModelIndexByRowKey(t *testing.T) {
	var nm *Model[modelTestItem]
	var nf *FilteredModel[modelTestItem]
	var ns *SortedModel[modelTestItem]
	if nm.indexByRowKey("a", 0) != -1 || nf.indexByRowKey("x", 0) != -1 || ns.indexByRowKey("p", 0) != -1 {
		t.Fatal("nil indexByRowKey did not return -1")
	}

	mw := nilEmbeddedModelWrapper{}
	fw := nilEmbeddedFilteredWrapper{}
	sw := nilEmbeddedSortedWrapper{}
	if got := modelIndexOf(mw.Len(), mw.Key, mw, "b", -1); got != 1 {
		t.Fatalf("modelIndexOf with nil *Model = %d, want 1", got)
	}
	if got := modelIndexOf(fw.Len(), fw.Key, fw, "y", -1); got != 1 {
		t.Fatalf("modelIndexOf with nil *FilteredModel = %d, want 1", got)
	}
	if got := modelIndexOf(sw.Len(), sw.Key, sw, "q", -1); got != 1 {
		t.Fatalf("modelIndexOf with nil *SortedModel = %d, want 1", got)
	}
}

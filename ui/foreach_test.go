package ui

import (
	"cmp"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"testing"
)

type feRowData struct {
	id    string
	label string
	val   int
	hide  bool
}

func TestForEachStructureThenRowValue(t *testing.T) {
	m := NewModel(func(key string) string { return key }, "direct", "nested")
	var direct, nested Value[string]
	root := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("root").Child(ForEach(m, func(cx *Cx, key string) Element {
			switch key {
			case "direct":
				return Text(direct.Get(cx)).ID("text")
			case "nested":
				return Div().Child(TextFrom(&nested).ID("text"))
			default:
				return Text(key)
			}
		}))
	}}}
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	for _, value := range []string{"insert", "remove", "row only"} {
		h.Run(func(*App) {
			switch value {
			case "insert":
				m.Prepend("extra")
			case "remove":
				m.RemoveByKey("extra")
			}
			direct.Set(value)
			nested.Set(value)
		})
		noErrors(t, h)
		for _, key := range []string{"direct", "nested"} {
			if got := presentedNode(h, "root/"+key+"/text"); got == nil || got.text != value {
				t.Fatalf("%s after %s: got %v", key, value, got)
			}
		}
	}
}

func TestForEachSiblingShiftRollbackLinear(t *testing.T) {
	const n = 64
	var w windowRuntime
	b := builder{w: &w}
	var outer viewBuildCache
	for i := range n {
		s := &forEachSlot{committedValid: true, committedStart: 3 * i, committedEnd: 3*i + 1}
		outer.views = append(outer.views, &viewBuildCache{component: s},
			&viewBuildCache{input: viewBuildInput{index: 3*i + 1}},
			&viewBuildCache{input: viewBuildInput{index: 3*i + 2}})
	}
	for _, delta := range []int{1, -1} {
		for i := range n {
			d := outer.views[3*i]
			s := d.component.(*forEachSlot)
			w.stageForEachSlot(s)
			b.shiftForEachSiblings(&outer, s, d, delta)
		}
		records := 0
		for i := range n {
			s := outer.views[3*i].component.(*forEachSlot)
			records += len(s.stagedShifts)
			if s.activeStart() != (3+delta)*i || s.activeEnd() != (3+delta)*i+1 {
				t.Fatalf("slot %d shifted to [%d,%d)", i, s.activeStart(), s.activeEnd())
			}
			for j := 3*i + 1; j <= 3*i+2; j++ {
				if got, want := outer.views[j].input.index, j+(i+1)*delta; got != want {
					t.Fatalf("view %d shifted to %d, want %d", j, got, want)
				}
			}
		}
		if records != 2*n {
			t.Fatalf("rollback records = %d, want one per ordinary sibling (%d)", records, 2*n)
		}
		w.rollbackForEaches()
		for i, d := range outer.views {
			if s, ok := d.component.(*forEachSlot); ok {
				if s.stagedHasRange || s.activeStart() != i || s.activeEnd() != i+1 {
					t.Fatalf("slot %d retained staged range after rollback", i)
				}
			} else if d.input.index != i {
				t.Fatalf("view %d rolled back to %d", i, d.input.index)
			}
		}
	}
}

func TestForEachAnonymousSlotKeyDelimiter(t *testing.T) {
	// The second key spells the anonymous descendant path of the first row.
	key := "a:" + strconv.Itoa(int(kindDiv)) + "#0"
	m := NewModel(func(k string) string { return k }, "a", key)
	root := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("rows").Child(ForEach(m, func(_ *Cx, k string) Element {
			if k == "a" {
				return Div().Child(Text("nested"))
			}
			return Text("direct")
		}))
	}}}
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	rows := presentedNode(h, "rows").children
	nested, direct := rows[0].children[0].slot, rows[1].slot
	if nested == direct || nested.key == direct.key {
		t.Fatal("a valid row key aliased an anonymous descendant slot")
	}
	h.Run(func(*App) { m.Swap(0, 1) })
	noErrors(t, h)
	rows = presentedNode(h, "rows").children
	if rows[0].slot != direct || rows[1].children[0].slot != nested {
		t.Fatal("reordering lost the row layout slots")
	}
}

func TestForEachTransparentExpansionAndMultiSegmentIDs(t *testing.T) {
	asks := NewModel(func(it feRowData) string { return it.id },
		feRowData{id: "lvl0", label: "ask0", val: 101},
		feRowData{id: "lvl1", label: "ask1", val: 102},
	)
	bids := NewModel(func(it feRowData) string { return it.id },
		feRowData{id: "lvl0", label: "bid0", val: 99},
	)

	var lastRow *Value[string]
	var lv Value[string]
	lv.Set("99.5")
	lastRow = &lv

	root := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("book").Column().Gap(2).
			Child(Div().ID("head").Height(18).Child(Text("Header"))).
			Child(ForEach(asks, func(_ *Cx, it feRowData) Element {
				return Div().Height(20).Row().Child(Text(fmt.Sprintf("%s=%d", it.label, it.val)).ID("txt"))
			}).ID("asks")).
			Child(Div().ID("spread").Height(24).Child(TextFrom(lastRow).ID("mid"))).
			Child(ForEach(bids, func(_ *Cx, it feRowData) Element {
				return Div().Height(20).Row().Child(Text(fmt.Sprintf("%s=%d", it.label, it.val)).ID("txt"))
			}).ID("bids")).
			Child(Text("Footer"))
	}}}

	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Transparent expansion: Div("book") holds direct children without wrapper boxes!
	var bookChildren int
	var footerText string
	h.do(func() {
		if book := h.w.presented.byID.get("book"); book != nil {
			bookChildren = len(book.children)
			if len(book.children) > 5 {
				footerText = book.children[5].text
			}
		}
	})
	if bookChildren != 6 {
		t.Fatalf("book direct children = %d, want 6 (head + 2 asks + spread + 1 bid + footer)", bookChildren)
	}
	if presentedNode(h, "book/asks/lvl0/txt").text != "ask0=101" ||
		presentedNode(h, "book/bids/lvl0/txt").text != "bid0=99" ||
		presentedNode(h, "book/spread/mid").text != "99.5" ||
		footerText != "Footer" {
		t.Fatalf("unexpected initial expanded nodes")
	}

	// Insert into asks, update bids, update spread Value in same window run!
	h.Run(func(*App) {
		asks.Prepend(feRowData{id: "lvl2", label: "ask2", val: 103})
		bids.Append(feRowData{id: "lvl1", label: "bid1", val: 98})
		lastRow.Set("100.0")
	})
	noErrors(t, h)
	h.do(func() {
		if book := h.w.presented.byID.get("book"); book != nil {
			bookChildren = len(book.children)
			if len(book.children) > 7 {
				footerText = book.children[7].text
			}
		}
	})
	if bookChildren != 8 {
		t.Fatalf("book direct children after inserts = %d, want 8", bookChildren)
	}
	if presentedNode(h, "book/asks/lvl2/txt").text != "ask2=103" ||
		presentedNode(h, "book/bids/lvl1/txt").text != "bid1=98" ||
		presentedNode(h, "book/spread/mid").text != "100.0" ||
		footerText != "Footer" {
		t.Fatalf("unexpected post-insert nodes")
	}

	// Non-container misuse produces clear frame error without crashing.
	badRoot := newView(func(*Cx) Element {
		return ForEach(asks, func(_ *Cx, it feRowData) Element { return Text(it.label) })
	})
	hb := NewHeadless(badRoot, HeadlessOptions{Width: 200, Height: 100})
	defer hb.Close()
	if errs := hb.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "direct child of a container") {
		t.Fatalf("expected non-container error, got %v", errs)
	}
}

func TestForEachOperationsKeyedStateAndCompositions(t *testing.T) {
	m := NewModel(func(it feRowData) string { return it.id },
		feRowData{id: "k1", label: "One", val: 1},
		feRowData{id: "k2", label: "Two", val: 2},
		feRowData{id: "k3", label: "Three", val: 3},
	)
	var selectedKey Value[SelectedKey[string]]
	sel := NewKeySelector(&selectedKey)
	var accentColor Value[Color]
	accentColor.Set(RGB(0x224466))
	var dynSuffix Value[string]
	dynSuffix.Set("!")

	buildCounts := map[string]int{}
	renders := 0

	root := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		renders++
		return Div().ID("root").Column().Child(
			ForEach(m, func(cx *Cx, it feRowData) Element {
				buildCounts[it.id]++
				if it.hide {
					return nil
				}
				// Each row retains KeyedState across moves/sorts and composes stage 2c + 4a + 4b!
				seen := KeyedState[int](cx, "seen")
				if *seen == 0 {
					*seen = it.val * 10
				}
				if sel.IsSelected(cx, it.id) {
					return Div().ID("row").BackgroundFrom(&accentColor).Row().
						Child(Text(fmt.Sprintf("*%s(%d)", it.label, *seen)).ID("txt")).
						Child(TextFrom(&dynSuffix).ID("sfx"))
				}
				return Div().ID("row").Row().
					Child(Text(fmt.Sprintf("%s(%d)", it.label, *seen)).ID("txt")).
					Child(TextFrom(&dynSuffix).ID("sfx"))
			}),
		)
	}}}

	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var verifyNotify bool
	h.do(func() { verifyNotify = h.w.verifyNotify })
	if !verifyNotify && (renders != 1 || buildCounts["k1"] != 1 || buildCounts["k2"] != 1 || buildCounts["k3"] != 1) {
		t.Fatalf("initial builds=%v renders=%d", buildCounts, renders)
	}

	// Single row Set rebuilds ONLY k2.
	h.Run(func(*App) { m.Set(1, feRowData{id: "k2", label: "Two!", val: 20}) })
	noErrors(t, h)
	if !verifyNotify && (renders != 1 || buildCounts["k1"] != 1 || buildCounts["k2"] != 2 || buildCounts["k3"] != 1) {
		t.Fatalf("single Set builds=%v renders=%d", buildCounts, renders)
	}
	// KeyedState stayed initialized at 20 (from first frame, NOT reset to 200!).
	if got := presentedNode(h, "root/k2/row/txt").text; got != "Two!(20)" {
		t.Fatalf("k2 text = %q, want Two!(20)", got)
	}

	// Move / Swap / SortFunc keep ALL unchanged rows without calling row().
	h.Run(func(*App) { m.Move(0, 2) }) // [k2, k3, k1]
	noErrors(t, h)
	h.Run(func(*App) { m.SortFunc(func(a, b feRowData) int { return cmp.Compare(b.val, a.val) }) }) // [k2(20), k3(3), k1(1)]
	noErrors(t, h)
	if !verifyNotify && (renders != 1 || buildCounts["k1"] != 1 || buildCounts["k2"] != 2 || buildCounts["k3"] != 1) {
		t.Fatalf("reorder rebuilt rows: builds=%v renders=%d", buildCounts, renders)
	}

	// KeySelector wakes ONLY selected key (k2 -> now first).
	k2Sel, _ := NewSelectedKey("k2")
	h.Run(func(*App) { selectedKey.Set(k2Sel) })
	noErrors(t, h)
	if !verifyNotify && (buildCounts["k2"] != 3 || buildCounts["k1"] != 1 || buildCounts["k3"] != 1) {
		t.Fatalf("KeySelector builds=%v", buildCounts)
	}
	if got := presentedNode(h, "root/k2/row/txt").text; got != "*Two!(20)" {
		t.Fatalf("selected row text = %q", got)
	}

	// Stage 4b TextFrom inside ForEach row updates ONLY TextFrom node without rebuilding row!
	h.Run(func(*App) { dynSuffix.Set("?") })
	noErrors(t, h)
	if !verifyNotify && (renders != 1 || buildCounts["k1"] != 1 || buildCounts["k2"] != 3 || buildCounts["k3"] != 1) {
		t.Fatalf("nested TextFrom rebuilt parent row: builds=%v renders=%d", buildCounts, renders)
	}
	if got := presentedNode(h, "root/k2/row/sfx").text; got != "?" {
		t.Fatalf("sfx = %q, want ?", got)
	}

	// Toggle row k1 to return nil, then back to non-nil.
	h.Run(func(*App) { m.UpdateByKey("k1", func(it *feRowData) { it.hide = true }) })
	noErrors(t, h)
	if got := len(presentedNode(h, "root").children); got != 2 {
		t.Fatalf("after hide expected 2 children, got %d", got)
	}
	h.Run(func(*App) { m.UpdateByKey("k1", func(it *feRowData) { it.hide = false }) })
	noErrors(t, h)
	if got := len(presentedNode(h, "root").children); got != 3 {
		t.Fatalf("after unhide expected 3 children, got %d", got)
	}

	// Removing k1 retires its KeyedState and subscriptions on commit.
	h.Run(func(*App) { m.RemoveByKey("k1") })
	noErrors(t, h)
	var retainedBucket bool
	h.do(func() {
		retainedBucket = m.notifier.rowBuckets["k1"] != nil
	})
	if retainedBucket {
		t.Fatal("removed key retained bucket")
	}

	// Overflow delta log (>256 deltas in one batch/sequence) falls back to clean reconcile.
	h.Run(func(*App) {
		m.Batch(func() {
			for i := range 270 {
				k := fmt.Sprintf("tmp%d", i)
				m.Append(feRowData{id: k, label: k, val: i})
				m.RemoveByKey(k)
			}
		})
	})
	noErrors(t, h)

	// Clear to 0 rows then Insert back from 0!
	h.Run(func(*App) { m.Clear() })
	noErrors(t, h)
	h.Run(func(*App) { m.Insert(0, feRowData{id: "revived", label: "Revived", val: 7}) })
	noErrors(t, h)
	if got := presentedNode(h, "root/revived/row/txt").text; got != "Revived(70)" {
		t.Fatalf("revived text = %q", got)
	}
}

func TestForEachCustomNotifierAndSliceAndRollback(t *testing.T) {
	cm := &customTestModel{items: []customRingItem{{id: "r0", text: "zero"}, {id: "r1", text: "one"}}}
	plainSlice := []customRingItem{{id: "s0", text: "S0"}}

	var failFlag Value[bool]
	var builds int
	root := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		return Div().ID("root").Column().
			Child(ForEach[customRingItem](cm, func(cx *Cx, it customRingItem) Element {
				if failFlag.Get(cx) && it.id == "r1" {
					return Fail(errors.New("boom"))
				}
				return Text(it.text).ID("val")
			}).ID("custom")).
			Child(ForEach(Slice(plainSlice, func(it customRingItem) string { return it.id }), func(_ *Cx, it customRingItem) Element {
				builds++
				return Text(it.text).ID("sv")
			}).ID("slice"))
	}}}

	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Custom ModelNotifier incremental change + insert.
	h.Run(func(*App) {
		cm.items[0].text = "ZERO"
		cm.NotifyChanged("r0")
	})
	noErrors(t, h)
	if got := presentedNode(h, "root/custom/r0/val").text; got != "ZERO" {
		t.Fatalf("custom model changed text = %q", got)
	}
	h.Run(func(*App) {
		cm.items = append([]customRingItem{{id: "rTop", text: "TOP"}}, cm.items...)
		cm.NotifyInserted(0, 1)
	})
	noErrors(t, h)
	if got := presentedNode(h, "root/custom/rTop/val").text; got != "TOP" {
		t.Fatalf("custom model inserted text = %q", got)
	}

	// Frame failure rollback preserves prior valid presented frame & state.
	h.Run(func(*App) {
		cm.items[1] = customRingItem{id: "r0", text: "SHOULD_NOT_SHOW"}
		cm.NotifyChanged("r0")
		failFlag.Set(true)
	})
	var rollbackFail string
	h.do(func() {
		h.mu.Lock()
		hasErr := len(h.errs) > 0
		h.errs = nil
		h.mu.Unlock()
		if !hasErr {
			rollbackFail = "expected frame error during failure step"
			return
		}
		n := h.w.presented.byID.get("root/custom/r0/val")
		if n == nil || n.text != "ZERO" {
			rollbackFail = fmt.Sprintf("rollback leaked uncommitted node %+v", n)
		}
	})
	if rollbackFail != "" {
		t.Fatal(rollbackFail)
	}
	h.Run(func(*App) {
		failFlag.Set(false)
	})
	noErrors(t, h)
	if got := presentedNode(h, "root/custom/r0/val").text; got != "SHOULD_NOT_SHOW" {
		t.Fatalf("recovery failed: got %q", got)
	}
}

func TestModelForEachRandomChanges(t *testing.T) {
	steps := 10000
	if env := os.Getenv("AMBI_INCREMENTAL_STEPS"); env != "" {
		if n, err := strconv.Atoi(env); err == nil && n > 0 {
			steps = n
		}
	}

	rng := rand.New(rand.NewSource(202611305))
	m := NewModel(func(it feRowData) string { return it.id },
		feRowData{id: "a", label: "A0", val: 1},
		feRowData{id: "b", label: "B0", val: 2},
		feRowData{id: "c", label: "C0", val: 3},
	)
	var extra Value[string]
	extra.Set("x0")
	var showAlt Value[bool]
	var failNext Value[bool]
	seqID := 0

	root := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		if failNext.Get(cx) {
			return Fail(errors.New("fuzz error"))
		}
		col := Div().ID("col").Column().Gap(2).
			Child(Text(fmt.Sprintf("cnt=%d", m.Count(cx))).ID("hdr"))
		if showAlt.Get(cx) {
			col.Child(ForEach(m, func(cx *Cx, it feRowData) Element {
				if it.hide {
					return nil
				}
				return Div().ID("item").Row().
					Child(Text(fmt.Sprintf("%s#%d", it.label, it.val)).ID("t")).
					Child(TextFrom(&extra).ID("ext"))
			}).ID("fe"))
		} else {
			col.Child(ForEach(m, func(cx *Cx, it feRowData) Element {
				return Div().ID("item").Row().
					Child(Text(it.label).ID("t")).
					Child(Observe(func(cx *Cx) Element {
						return Text(extra.Get(cx)).ID("o")
					}))
			}).ID("fe"))
		}
		col.Child(Text("tail"))
		return col
	}}}

	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 600, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var fuzzFail string
	h.do(func() {
		for step := range steps {
			switch rng.Intn(10) {
			case 0, 1: // Set / Update existing row
				if n := m.Len(); n > 0 {
					i := rng.Intn(n)
					m.Update(i, func(it *feRowData) {
						it.val++
						it.label = fmt.Sprintf("%s-%d", it.id, step)
						if step%7 == 0 {
							it.hide = !it.hide
						}
					})
				}
			case 2: // Insert at random index (incl. 0 and end)
				if m.Len() < 24 {
					seqID++
					idx := rng.Intn(m.Len() + 1)
					k := fmt.Sprintf("k%d", seqID)
					m.Insert(idx, feRowData{id: k, label: k, val: seqID})
				}
			case 3: // Remove at random index
				if m.Len() > 0 {
					idx := rng.Intn(m.Len())
					m.Remove(idx, 1)
				}
			case 4: // Move
				if m.Len() > 1 {
					m.Move(rng.Intn(m.Len()), rng.Intn(m.Len()))
				}
			case 5: // SortFunc
				if m.Len() > 1 {
					m.SortFunc(func(a, b feRowData) int {
						if step%2 == 0 {
							return cmp.Compare(a.val, b.val)
						}
						return cmp.Compare(b.id, a.id)
					})
				}
			case 6: // Reset
				n := rng.Intn(6)
				items := make([]feRowData, n)
				for i := range n {
					seqID++
					k := fmt.Sprintf("r%d", seqID)
					if i == 0 && m.Len() > 0 && rng.Intn(2) == 0 {
						old := m.Item(0)
						k = old.id
					}
					items[i] = feRowData{id: k, label: k, val: seqID}
				}
				m.Reset(items)
			case 7: // Nested TextFrom / Observe source update
				extra.Set(fmt.Sprintf("x%d", step))
			case 8: // Outer Observed re-render toggling alternate closure
				showAlt.Set(rng.Intn(2) == 0)
			case 9: // Error rollback check
				failNext.Set(true)
				if m.Len() > 0 {
					m.Update(0, func(it *feRowData) { it.val += 5 })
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
		}
	})
	if fuzzFail != "" {
		t.Fatal(fuzzFail)
	}
}

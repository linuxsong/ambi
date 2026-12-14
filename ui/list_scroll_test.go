package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestListTableSelectionScrollFollowsKey(t *testing.T) {
	for _, kind := range []string{"list", "table"} {
		t.Run(kind, func(t *testing.T) {
			rows, selected := tableRows(100), 0
			id := "root/list"
			if kind == "table" {
				id = "root/t/rows"
			}
			selectRow := func(cx *Cx, i int) {
				// Replace the model so the old slice cannot resolve the new index.
				rows = slices.Clone(rows)
				rows[i], rows[80] = rows[80], rows[i]
				selected = 80
			}
			h := headless(t, newView(func(*Cx) Element {
				root := Div().ID("root").Column()
				if kind == "table" {
					return root.Child(testTable(rows).Selected(selected).OnSelect(selectRow))
				}
				return root.Child(List("list", Slice(rows, tableKey), func(*Cx, tableRow, int) Element {
					return Div()
				}).RowHeight(20).Grow(1).Selected(selected).OnSelect(selectRow))
			}))
			h.Focus(id)
			must(t, h.Press("down"))
			row, vp := h.Find(id+"/file1"), h.Find(id).Bounds
			if row == nil || !row.Selected || row.Bounds[1] < vp[1] || row.Bounds[1]+row.Bounds[3] > vp[1]+vp[3] {
				t.Fatalf("reordered selection outside viewport %v: %+v", vp, row)
			}
			noErrors(t, h)
		})
	}
}

func TestListSelectionScrollRemovalAndOverride(t *testing.T) {
	for _, action := range []string{"delete", "override"} {
		t.Run(action, func(t *testing.T) {
			items := intKeys(100)
			h := headless(t, newView(func(*Cx) Element {
				return List("list", Slice(items, rowKey), func(*Cx, rowItem, int) Element {
					return Div()
				}).RowHeight(20).OnSelect(func(cx *Cx, i int) {
					if action == "delete" {
						items = items[:i]
					} else {
						cx.ScrollToIndex("list", 0, ScrollOptions{})
					}
				})
			}))
			h.Focus("list")
			must(t, h.Press("end"))
			if y := placedScroll(h, "list").Y; y != 0 || action == "delete" && len(items) != 99 {
				t.Fatalf("after %s: offset %v, count %d", action, y, len(items))
			}
			noErrors(t, h)
		})
	}
}

func TestSmoothScrollToIndexVirtualized(t *testing.T) {
	for _, estimated := range []bool{false, true} {
		t.Run(fmt.Sprintf("estimated=%v", estimated), func(t *testing.T) {
			items := intKeys(3000)
			v := newView(func(*Cx) Element {
				list := List("list", Slice(items, rowKey), func(_ *Cx, item rowItem, _ int) Element {
					return Div().Height(vlHeight(item.id))
				}).Height(140)
				if estimated {
					list.EstimatedRowHeight(32)
				} else {
					list.RowHeight(32)
				}
				return Div().ID("root").Column().Child(list)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 160, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			const target = 2300
			id := fmt.Sprintf("root/list/%d", target)
			settled, rowAtSettle := 0, false
			sample := func() (offset float32, count int) {
				h.do(func() {
					n := h.w.presented.byID.get("root/list")
					offset, count = n.scroll.Y, len(n.children[0].children)
				})
				return offset, count
			}
			h.do(func() {
				(&Cx{w: h.w, view: v}).ScrollToIndex("root/list", target, ScrollOptions{Smooth: true, OnSettled: func(cx *Cx) {
					settled++
					rowAtSettle = cx.w.presented.byID.get(id) != nil
				}})
				if settled != 0 {
					t.Error("OnSettled ran within ScrollToIndex")
				}
			})
			if off, _ := sample(); off != 0 || settled != 0 || !h.Animating() {
				t.Fatalf("first frame offset %v, settled %d", off, settled)
			}
			h.Advance(40 * time.Millisecond)
			if off, count := sample(); off <= 0 || off >= target*32 || count > 30 || settled != 0 || h.Find(id) != nil {
				t.Fatalf("mid-flight offset %v, built %d rows, settled %d", off, count, settled)
			}
			finishSmoothIndex(t, h)
			if !vlFullyVisible(h, id) || settled != 1 || !rowAtSettle {
				t.Fatalf("destination %q not revealed at settlement %d (%v)", id, settled, rowAtSettle)
			}
			noErrors(t, h)
		})
	}
}

func TestSmoothScrollToIndexRetainsRowKey(t *testing.T) {
	items := intKeys(2000)
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(List("list", Slice(items, rowKey), func(_ *Cx, item rowItem, _ int) Element {
			return Div().Height(vlHeight(item.id))
		}).EstimatedRowHeight(25).Height(120))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	settled := 0
	start := func(index int) {
		h.do(func() {
			(&Cx{w: h.w, view: v}).ScrollToIndex("root/list", index, ScrollOptions{Smooth: true, OnSettled: func(*Cx) { settled++ }})
		})
	}
	start(1620)
	h.Advance(25 * time.Millisecond)
	update(h, v, func() {
		items = slices.Clone(items)
		items[72], items[1620] = items[1620], items[72]
	})
	finishSmoothIndex(t, h)
	if settled != 1 || !vlFullyVisible(h, "root/list/1620") || h.Find("root/list/72") != nil {
		t.Fatalf("request did not follow the reordered key: settled %d", settled)
	}
	start(1900)
	h.Advance(25 * time.Millisecond)
	update(h, v, func() { items = slices.Delete(slices.Clone(items), 1900, 1901) })
	finishSmoothIndex(t, h)
	if settled != 1 {
		t.Fatalf("removed key ran OnSettled, calls %d", settled)
	}
	noErrors(t, h)
}

func TestSmoothScrollToIndexReorderedAwayFromBottom(t *testing.T) {
	for _, dest := range []int{10, 98} {
		t.Run(fmt.Sprint(dest), func(t *testing.T) {
			model := NewModel(rowKey, intKeys(100)...)
			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(List("list", model, func(*Cx, rowItem, int) Element {
					return Div().Height(20)
				}).RowHeight(20).Height(100).StickToBottom())
			})
			h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 160, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			testScrollTo(h, v, "root/list", 0, ScrollOptions{})
			settled := 0
			h.do(func() {
				(&Cx{w: h.w, view: v}).ScrollToIndex("root/list", 99, ScrollOptions{Smooth: true, OnSettled: func(cx *Cx) {
					settled++
					if n := cx.w.presented.byID.get("root/list/99"); n == nil || n.attrs.index != dest {
						t.Error("settled before the moved key was placed")
					}
				}})
			})
			h.Advance(30 * time.Millisecond)
			if !h.Animating() || settled != 0 {
				t.Fatal("expected a pending scroll to the tail")
			}
			update(h, v, func() { model.Swap(99, dest) })
			finishSmoothIndex(t, h)
			h.Advance(time.Second)
			if y := placedScroll(h, "root/list").Y; y != float32(min(dest*20, 1900)) || settled != 1 || h.Animating() || !vlFullyVisible(h, "root/list/99") {
				t.Fatalf("offset %v, settlements %d, animating %v", y, settled, h.Animating())
			}
			noErrors(t, h)
		})
	}
}

func TestSmoothScrollToIndexCorrectsTallReverseRow(t *testing.T) {
	items := intKeys(180)
	var ref Ref
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(List("list", Slice(items, rowKey), func(_ *Cx, item rowItem, _ int) Element {
			height := float32(20)
			if item.id == 120 {
				height = 150
			}
			return Div().Height(height)
		}).Ref(&ref).ColumnReverse().PaddingTop(6).PaddingBottom(10).Border(1, red).EstimatedRowHeight(20).Height(100))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	settled := 0
	request := func(index int) {
		h.do(func() {
			ref.ScrollToIndex(&Cx{w: h.w, view: v}, index, ScrollOptions{Smooth: true, OnSettled: func(*Cx) { settled++ }})
		})
	}
	request(120)
	if settled != 0 || !h.Animating() || h.Find("root/list/120") != nil {
		t.Fatal("jumped to the estimated target in the accepting frame")
	}
	finishSmoothIndex(t, h)
	row := vlBounds(t, h, "root/list/120")
	list := vlBounds(t, h, "root/list")
	if settled != 1 || absDiff(row[1]+row[3], list[1]+list[3]-1) > 1 {
		t.Fatalf("reverse tall row %v not aligned to the start of the viewport %v at settlement %d", row, list, settled)
	}
	setTestMotionMode(h, platform.MotionWithoutMovement)
	request(10)
	if h.Animating() || !vlFullyVisible(h, "root/list/10") || settled != 2 {
		t.Fatalf("reduced movement did not reveal the Ref target immediately, settled %d", settled)
	}
	noErrors(t, h)
}

func TestSmoothScrollToIndexPreservesAnchorAfterFailedFrame(t *testing.T) {
	items := intKeys(220)
	changed, fail := -1, false
	v := newView(func(*Cx) Element {
		list := List("list", Slice(items, rowKey), func(_ *Cx, item rowItem, _ int) Element {
			height := float32(20)
			if item.id == changed {
				height = 40
			}
			return Div().Height(height)
		}).EstimatedRowHeight(20).Height(140)
		return Div().ID("root").Column().Child(list, Canvas(func(*Painter) {
			if fail {
				panic("list paint after measurement")
			}
		}).Size(8))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	const target = 180
	h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("root/list", target, ScrollOptions{Smooth: true}) })
	h.Advance(40 * time.Millisecond)
	var anchor int
	var before float32
	h.do(func() {
		n := h.w.presented.byID.get("root/list")
		before = n.scroll.Y
		anchor = n.list.rowAt(listFlowOf(n).offset(before))
	})
	if anchor < 2 || anchor >= target || !h.Animating() {
		t.Fatalf("invalid intermediate anchor %d, offset %v", anchor, before)
	}
	id := fmt.Sprintf("root/list/%d", anchor)
	box := vlBounds(t, h, id)
	update(h, v, func() { changed, fail = anchor-1, true })
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "list paint after measurement") {
		t.Fatalf("expected deliberate paint failure, got %v", errs)
	}
	if got := vlBounds(t, h, id); got != box {
		t.Fatalf("failed frame moved anchor %v -> %v", box, got)
	}
	update(h, v, func() { fail = false })
	if got := vlBounds(t, h, id); got != box {
		t.Fatalf("retry moved the measured anchor %v -> %v", box, got)
	}
	var after float32
	h.do(func() { after = h.w.presented.byID.get("root/list").scroll.Y })
	if !close01(after, before+20) {
		t.Fatalf("retry rebase = %v, want %v", after-before, float32(20))
	}
	finishSmoothIndex(t, h)
	if !vlFullyVisible(h, "root/list/180") || len(h.Errors()) != 1 {
		t.Fatalf("measured request did not settle: %v", h.Errors())
	}
}

func finishSmoothIndex(t *testing.T, h *Headless) {
	t.Helper()
	for i := 0; h.Animating() && i < 120; i++ {
		h.Advance(10 * time.Millisecond)
	}
	if h.Animating() {
		h.do(func() {
			n := h.w.presented.byID.get("root/list")
			m := h.w.scrollMotions[n.id]
			t.Errorf("ScrollToIndex did not settle: offset %v, target %v, row %+v", n.scroll, m.segment.to, m.row)
		})
		t.FailNow()
	}
}

package ui

import (
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func multiColRows(n int) []tableRow {
	rows := make([]tableRow, n)
	for i := range rows {
		rows[i] = tableRow{name: fmt.Sprintf("item%d", i), size: i * 10}
	}
	return rows
}

func columnIDsInOrder(t *testing.T, h *Headless, tableID string) []string {
	t.Helper()
	header := h.Find(tableID + "/header")
	if header == nil {
		t.Fatalf("missing header for %q", tableID)
	}
	ids := make([]string, 0, len(header.Children))
	prefix := tableID + "/header/"
	for _, c := range header.Children {
		ids = append(ids, strings.TrimPrefix(c.ID, prefix))
	}
	return ids
}

func TestTableMultiSortAndKeyboard(t *testing.T) {
	t.Run("shift_click_multi_sort_and_max", func(t *testing.T) {
		var sorts []TableSort
		allowUnsort := false
		multiSort := true
		maxCols := 0
		h := headless(t, newView(func(*Cx) Element {
			return Table("t", Slice(multiColRows(3), tableKey),
				TextCol("name", "Name", func(r tableRow) string { return r.name }).Width(90).Sortable(),
				TextCol("size", "Size", func(r tableRow) string { return strconv.Itoa(r.size) }).Width(90).Sortable(),
				TextCol("kind", "Kind", func(r tableRow) string { return "file" }).Width(90).Sortable(),
			).Height(120).
				Sort(sorts...).
				MultiSort(multiSort).
				AllowUnsort(allowUnsort).
				MaxSortColumns(maxCols).
				OnSort(func(_ *Cx, next []TableSort) { sorts = next })
		}))

		must(t, h.Click("t/header/name"))
		if !slices.Equal(sorts, []TableSort{{ColumnID: "name", Descending: false}}) {
			t.Fatalf("plain click sorts = %+v", sorts)
		}
		if n := h.Find("t/header/name"); n.SortDirection != "ascending" || n.Value != "" {
			t.Fatalf("name header = %+v", n)
		}
		if runtime.GOOS == "darwin" {
			if n := h.Find("t/header/name"); n.ValueText != "Ascending" {
				t.Fatalf("darwin single-sort ValueText = %q, want Ascending", n.ValueText)
			}
		}

		// Shift+Click appends secondary sort, shows numeric badges, flips, then removes.
		must(t, h.ClickWith("t/header/size", ModShift))
		if !slices.Equal(sorts, []TableSort{
			{ColumnID: "name", Descending: false},
			{ColumnID: "size", Descending: false},
		}) {
			t.Fatalf("shift-click append sorts = %+v", sorts)
		}
		if n := presentedNode(h, "t/header/name"); n == nil || len(n.children) < 4 || n.children[2].text != "1" {
			t.Fatalf("expected priority badge 1 on name header")
		}
		if n := presentedNode(h, "t/header/size"); n == nil || len(n.children) < 4 || n.children[2].text != "2" {
			t.Fatalf("expected priority badge 2 on size header")
		}
		if runtime.GOOS == "darwin" {
			if n := h.Find("t/header/size"); n.ValueText != "Ascending (2)" {
				t.Fatalf("darwin multi-sort ValueText = %q, want Ascending (2)", n.ValueText)
			}
		}

		// MaxSortColumns prevents appending a third column.
		h.do(func() { maxCols = 2; h.w.invalidate(h.w.root) })
		must(t, h.ClickWith("t/header/kind", ModShift))
		if len(sorts) != 2 {
			t.Fatalf("max sort columns violated: %+v", sorts)
		}

		// Shift+Click secondary column flips asc -> desc, then removes it.
		must(t, h.ClickWith("t/header/size", ModShift))
		if !slices.Equal(sorts, []TableSort{
			{ColumnID: "name", Descending: false},
			{ColumnID: "size", Descending: true},
		}) {
			t.Fatalf("shift-click flip sorts = %+v", sorts)
		}
		must(t, h.ClickWith("t/header/size", ModShift))
		if !slices.Equal(sorts, []TableSort{{ColumnID: "name", Descending: false}}) {
			t.Fatalf("shift-click remove sorts = %+v", sorts)
		}

		// AllowUnsort cycles asc -> desc -> nil.
		h.do(func() { allowUnsort = true; h.w.invalidate(h.w.root) })
		must(t, h.Click("t/header/name"))
		if !slices.Equal(sorts, []TableSort{{ColumnID: "name", Descending: true}}) {
			t.Fatalf("allowUnsort desc = %+v", sorts)
		}
		must(t, h.Click("t/header/name"))
		if len(sorts) != 0 {
			t.Fatalf("allowUnsort clear = %+v", sorts)
		}

		// MultiSort(false) replaces primary sort even with Shift.
		h.do(func() { multiSort = false; maxCols = 0; h.w.invalidate(h.w.root) })
		must(t, h.Click("t/header/name"))
		must(t, h.ClickWith("t/header/size", ModShift))
		if !slices.Equal(sorts, []TableSort{{ColumnID: "size", Descending: false}}) {
			t.Fatalf("MultiSort(false) shift click = %+v", sorts)
		}
		noErrors(t, h)
	})

	t.Run("header_keyboard_roving_and_sort_and_resize", func(t *testing.T) {
		var sorts []TableSort
		h := headless(t, newView(func(*Cx) Element {
			return Div().Column().Child(
				Button("before", "Before"),
				Table("t", Slice(multiColRows(2), tableKey),
					TextCol("name", "Name", func(r tableRow) string { return r.name }).Width(100).Sortable(),
					TextCol("size", "Size", func(r tableRow) string { return strconv.Itoa(r.size) }).Width(100).Sortable(),
					TextCol("kind", "Kind", func(r tableRow) string { return "file" }).Width(100).Sortable(),
				).Height(120).Sort(sorts...).OnSort(func(_ *Cx, next []TableSort) { sorts = next }),
				Button("after", "After"),
			)
		}))
		// Header row takes a single Tab stop before moving to the button after the table.
		h.Focus("before")
		must(t, h.Press("tab"))
		if got := h.Focused(); got != "t/header/name" {
			t.Fatalf("first tab focused %q, want t/header/name", got)
		}
		must(t, h.Press("right"))
		if got := h.Focused(); got != "t/header/size" {
			t.Fatalf("right arrow focused %q, want t/header/size", got)
		}
		must(t, h.Press("enter"))
		must(t, h.Press("end"))
		if got := h.Focused(); got != "t/header/kind" {
			t.Fatalf("end focused %q, want t/header/kind", got)
		}
		must(t, h.Press("shift-space"))
		if !slices.Equal(sorts, []TableSort{
			{ColumnID: "size", Descending: false},
			{ColumnID: "kind", Descending: false},
		}) {
			t.Fatalf("keyboard sorts = %+v", sorts)
		}
		// mod+Right resizes focused header by +10 px.
		w0 := mustBounds(t, h, "t/header/kind").Width
		must(t, h.Press("mod-right"))
		if w := mustBounds(t, h, "t/header/kind").Width; !near(w, w0+10) {
			t.Fatalf("mod-right width = %v, want %v", w, w0+10)
		}
		must(t, h.Press("home"))
		if got := h.Focused(); got != "t/header/name" {
			t.Fatalf("home focused %q, want t/header/name", got)
		}
		must(t, h.Press("tab"))
		if got := h.Focused(); got != "after" {
			t.Fatalf("tab out of header focused %q, want after", got)
		}
		noErrors(t, h)
	})
}

func TestFormatSortFallbackText(t *testing.T) {
	s := DefaultStrings()
	s.SortAscending = "Aufsteigend"
	s.SortDescending = "Absteigend"
	s.SortPriority = func(dir string, p int) string { return fmt.Sprintf("%s #%d", dir, p) }
	if got := formatSortFallbackText(&s, false, 1, 1); got != "Aufsteigend" {
		t.Fatalf("single asc = %q", got)
	}
	if got := formatSortFallbackText(&s, true, 2, 3); got != "Absteigend #2" {
		t.Fatalf("multi desc = %q", got)
	}
}

func TestTableColumnReorderAndVisibility(t *testing.T) {
	t.Run("drag_reorder_indicator_and_resize_isolation", func(t *testing.T) {
		var orders [][]string
		var resizes []string
		h := headless(t, newView(func(*Cx) Element {
			return Table("t", Slice(multiColRows(3), tableKey),
				TextCol("a", "A", func(r tableRow) string { return r.name }).Width(90).Movable(false),
				TextCol("b", "B", func(r tableRow) string { return r.name }).Width(90),
				TextCol("c", "C", func(r tableRow) string { return r.name }).Width(90),
				TextCol("d", "D", func(r tableRow) string { return r.name }).Width(90),
			).Width(380).Height(120).
				ReorderableColumns(true).
				OnColumnOrderChange(func(_ *Cx, ids []string) { orders = append(orders, ids) }).
				OnColumnResize(func(_ *Cx, colID string, _ float32) { resizes = append(resizes, colID) })
		}))

		// Locked column "a" cannot be dragged or crossed.
		pa := mustBounds(t, h, "t/header/a").Center()
		pc := mustBounds(t, h, "t/header/c").Center()
		h.Drag(pa.X, pa.Y, pc.X+20, pc.Y)
		if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"a", "b", "c", "d"}) {
			t.Fatalf("locked column moved: %v", got)
		}
		// Dragging "c" onto the left edge of "a" is blocked (cannot cross locked "a").
		ab := mustBounds(t, h, "t/header/a")
		h.Drag(pc.X, pc.Y, ab.X+5, ab.Y+ab.Height/2)
		if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"a", "b", "c", "d"}) {
			t.Fatalf("column crossed locked first column: %v", got)
		}

		// Dragging "d" onto the left half of "b" shows the 2px insertion line and reorders.
		pb := mustBounds(t, h, "t/header/b")
		pd := mustBounds(t, h, "t/header/d").Center()
		h.PressAt(pd.X, pd.Y)
		h.MoveAt(pb.X+10, pb.Y+pb.Height/2)
		var hasIndicator bool
		h.do(func() {
			for _, q := range h.w.presented.scene.Quads {
				if near(q.Bounds.W, 2) && near(q.Bounds.H, pb.Height) {
					hasIndicator = true
					break
				}
			}
		})
		if !hasIndicator {
			t.Fatal("missing 2px column drag insertion indicator")
		}
		h.ReleaseAt(pb.X+10, pb.Y+pb.Height/2)
		if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"a", "d", "b", "c"}) {
			t.Fatalf("after drag reorder = %v, want [a d b c]", got)
		}
		if len(orders) != 1 || !slices.Equal(orders[0], []string{"a", "d", "b", "c"}) {
			t.Fatalf("order callbacks = %v", orders)
		}

		// Dragging the resize handle only resizes and never triggers column reorder.
		rh := mustBounds(t, h, "t/header/b/resize").Center()
		h.Drag(rh.X, rh.Y, rh.X+25, rh.Y)
		if len(resizes) == 0 || resizes[len(resizes)-1] != "b" {
			t.Fatalf("expected resize callback for b, got %v", resizes)
		}
		if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"a", "d", "b", "c"}) {
			t.Fatalf("resize unexpectedly reordered columns: %v", got)
		}
		noErrors(t, h)
	})

	t.Run("keyboard_reorder_rtl_mirror", func(t *testing.T) {
		for _, rtl := range []bool{false, true} {
			t.Run(directionName(rtl), func(t *testing.T) {
				dir := LayoutDirectionLeftToRight
				forward := "alt-right"
				backward := "alt-left"
				if rtl {
					dir = LayoutDirectionRightToLeft
					forward = "alt-left"
					backward = "alt-right"
				}
				h := NewHeadless(newView(func(*Cx) Element {
					return Table("t", Slice(multiColRows(2), tableKey),
						TextCol("a", "A", func(r tableRow) string { return r.name }).Width(80),
						TextCol("b", "B", func(r tableRow) string { return r.name }).Width(80),
						TextCol("c", "C", func(r tableRow) string { return r.name }).Width(80),
					).Width(300).Height(120).LayoutDirection(dir).ReorderableColumns(true)
				}), HeadlessOptions{Width: 320, Height: 140, LayoutDirection: dir, verifyIncremental: true})
				defer h.Close()

				h.Focus("t/header/b")
				must(t, h.Press(forward))
				if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"a", "c", "b"}) || h.Focused() != "t/header/b" {
					t.Fatalf("after %s: order=%v focus=%q", forward, got, h.Focused())
				}
				must(t, h.Press(backward))
				must(t, h.Press(backward))
				if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"b", "a", "c"}) || h.Focused() != "t/header/b" {
					t.Fatalf("after 2x %s: order=%v focus=%q", backward, got, h.Focused())
				}
				noErrors(t, h)
			})
		}
	})

	t.Run("horizontal_auto_scroll_on_column_drag", func(t *testing.T) {
		h := NewHeadless(newView(func(*Cx) Element {
			return Table("t", Slice(multiColRows(2), tableKey),
				TextCol("a", "A", func(r tableRow) string { return r.name }).Width(120),
				TextCol("b", "B", func(r tableRow) string { return r.name }).Width(120),
				TextCol("c", "C", func(r tableRow) string { return r.name }).Width(120),
				TextCol("d", "D", func(r tableRow) string { return r.name }).Width(120),
			).Width(200).Height(120).ReorderableColumns(true)
		}), HeadlessOptions{Width: 220, Height: 140, ManualClock: true})
		defer h.Close()

		pa := mustBounds(t, h, "t/header/a").Center()
		h.PressAt(pa.X, pa.Y)
		h.MoveAt(195, pa.Y) // near right edge of 200px viewport
		h.Advance(50 * time.Millisecond)
		var scrollX float32
		h.do(func() { scrollX = h.w.states["t"].scroll.X })
		h.ReleaseAt(195, pa.Y)
		if scrollX <= 0 {
			t.Fatalf("expected horizontal auto-scroll > 0, got %v", scrollX)
		}
		noErrors(t, h)
	})

	t.Run("controlled_order_and_hidden_guard_and_wrap_remeasure", func(t *testing.T) {
		order := []string{"msg", "id"}
		hidden := []string{"id", "msg", "extra"}
		h := headless(t, newView(func(*Cx) Element {
			return Table("t", Slice([]tableRow{{name: "r0", size: 1}}, tableKey),
				TextCol("id", "ID", func(r tableRow) string { return r.name }).Width(60),
				TextCol("msg", "Message", func(r tableRow) string { return strings.Repeat("wrapped words ", 12) }).Flex(1).MinWidth(80).Wrap(0),
				TextCol("extra", "Extra", func(r tableRow) string { return "x" }).Width(140).Hideable(true),
			).Width(300).Height(200).
				ColumnOrder(order).
				HiddenColumns(hidden)
		}))
		// Hiding every column still keeps at least one visible column.
		if got := columnIDsInOrder(t, h, "t"); len(got) != 1 || got[0] != "msg" {
			t.Fatalf("fallback visible cols = %v, want [msg]", got)
		}
		h.do(func() {
			hidden = nil
			order = []string{"id", "msg", "extra"}
			h.w.invalidate(h.w.root)
		})
		if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"id", "msg", "extra"}) {
			t.Fatalf("controlled order with all visible = %v", got)
		}
		narrowH := mustBounds(t, h, "t/rows/r0").Height
		// Keeping wrap enabled while hiding a sibling widens the flex wrap column and re-measures rows.
		h.do(func() {
			hidden = []string{"extra"}
			h.w.invalidate(h.w.root)
		})
		if wideH := mustBounds(t, h, "t/rows/r0").Height; wideH >= narrowH {
			t.Fatalf("widening wrapped flex column by hiding sibling did not shrink row height: %v -> %v", narrowH, wideH)
		}
		noErrors(t, h)
	})

	t.Run("drag_noop_over_hidden_column_boundary", func(t *testing.T) {
		var orders [][]string
		h := headless(t, newView(func(*Cx) Element {
			return Table("t", Slice(multiColRows(2), tableKey),
				TextCol("a", "A", func(r tableRow) string { return r.name }).Width(90),
				TextCol("b", "B", func(r tableRow) string { return r.name }).Width(90),
				TextCol("c", "C", func(r tableRow) string { return r.name }).Width(90),
			).Width(300).Height(120).
				ReorderableColumns(true).
				ColumnMenu(true).
				OnColumnOrderChange(func(_ *Cx, ids []string) { orders = append(orders, ids) })
		}))
		// Hide middle column "b" so visible columns are [a, c].
		must(t, h.RightClick("t/header/b"))
		must(t, h.Click("t/header/b/menu/col-b"))
		if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"a", "c"}) {
			t.Fatalf("visible cols after hiding b = %v, want [a c]", got)
		}
		var savedHiddenOrder []string
		h.do(func() { savedHiddenOrder = slices.Clone(h.w.states["t"].table.order) })

		checkNoOpDrag := func(srcID, dstID string, dstX float32, dstH float32, dstY float32) {
			t.Helper()
			src := mustBounds(t, h, srcID).Center()
			h.PressAt(src.X, src.Y)
			h.MoveAt(dstX, dstY)
			var sawIndicator bool
			h.do(func() {
				for _, q := range h.w.presented.scene.Quads {
					if near(q.Bounds.W, 2) && near(q.Bounds.H, dstH) {
						sawIndicator = true
						break
					}
				}
			})
			h.ReleaseAt(dstX, dstY)
			if sawIndicator {
				t.Fatalf("unexpected insertion indicator for visual no-op drag %s -> %s", srcID, dstID)
			}
		}

		// Drag "a" onto the left half of "c" and "c" onto the right half of "a".
		cb := mustBounds(t, h, "t/header/c")
		checkNoOpDrag("t/header/a", "t/header/c", cb.X+10, cb.Height, cb.Y+cb.Height/2)
		ab := mustBounds(t, h, "t/header/a")
		checkNoOpDrag("t/header/c", "t/header/a", ab.X+ab.Width-10, ab.Height, ab.Y+ab.Height/2)

		if len(orders) != 0 {
			t.Fatalf("visual no-op drags emitted OnColumnOrderChange: %v", orders)
		}
		var afterOrder []string
		h.do(func() { afterOrder = slices.Clone(h.w.states["t"].table.order) })
		if !slices.Equal(afterOrder, savedHiddenOrder) {
			t.Fatalf("visual no-op drags mutated hidden column order: %v -> %v", savedHiddenOrder, afterOrder)
		}
		noErrors(t, h)
	})

	t.Run("keyboard_reorder_reveals_moved_header", func(t *testing.T) {
		h := headless(t, newView(func(*Cx) Element {
			return Table("t", Slice(multiColRows(2), tableKey),
				TextCol("a", "A", func(r tableRow) string { return r.name }).Width(100),
				TextCol("b", "B", func(r tableRow) string { return r.name }).Width(100),
				TextCol("c", "C", func(r tableRow) string { return r.name }).Width(100),
				TextCol("d", "D", func(r tableRow) string { return r.name }).Width(100),
			).Width(180).Height(120).ReorderableColumns(true)
		}))
		h.Focus("t/header/b")
		must(t, h.Press("alt-right"))
		must(t, h.Press("alt-right"))
		var scrollX float32
		h.do(func() { scrollX = h.w.states["t"].scroll.X })
		if scrollX <= 0 {
			t.Fatalf("expected horizontal reveal scroll > 0 after moving focused header right, got %v", scrollX)
		}
		noErrors(t, h)
	})

	t.Run("keyboard_reorder_reveal_guards", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			onOrder     string // "nil", "reject", "focusID", "focusRef"
			wantInstant bool
			wantFocus   string
		}{
			{"observed_readonly_controlled_order", "nil", false, "t/header/a"},
			{"observed_reject_controlled_order", "reject", true, "t/header/a"},
			// cx.Focus sets revealFocus for the new target ("other") itself; shouldRevealMovedHeader still returns false.
			{"callback_focuses_pending_id", "focusID", true, "other"},
			{"callback_focuses_pending_ref", "focusRef", false, "other"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var otherRef Ref
				showOther := false
				order := []string{"a", "b", "c"}
				calls := 0
				v := &obsViewFunc{}
				v.fn = func(*Cx) Element {
					tb := Table("t", Slice(multiColRows(1), tableKey),
						TextCol("a", "A", func(r tableRow) string { return r.name }).Width(100),
						TextCol("b", "B", func(r tableRow) string { return r.name }).Width(100),
						TextCol("c", "C", func(r tableRow) string { return r.name }).Width(100),
					).Width(200).Height(120).
						ReorderableColumns(true).
						ColumnOrder(order)
					if tc.onOrder != "nil" {
						tb.OnColumnOrderChange(func(cx *Cx, _ []string) {
							calls++
							switch tc.onOrder {
							case "focusID":
								showOther = true
								cx.Focus("other")
								cx.Notify()
							case "focusRef":
								showOther = true
								otherRef.Focus(cx)
								cx.Notify()
							}
						})
					}
					root := Div().Column().Child(tb)
					if showOther {
						root.Child(Button("other", "Other").Ref(&otherRef))
					}
					return root
				}
				h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 200, ManualClock: true})
				defer h.Close()

				h.Focus("t/header/a")
				var instantReveal, instantDirty bool
				h.do(func() {
					h.w.key(platform.KeyEvent{Down: true, Key: string(KeyRight), Mods: platform.Modifiers(ModAlt)})
					instantReveal = h.w.revealFocus
					instantDirty = h.w.needsFrame
				})
				if instantReveal != tc.wantInstant {
					t.Fatalf("instant revealFocus = %v, want %v", instantReveal, tc.wantInstant)
				}
				if tc.wantInstant && !instantDirty {
					t.Fatal("revealFocus set without matching markDirty()")
				}
				if tc.onOrder != "nil" && calls != 1 {
					t.Fatalf("OnColumnOrderChange calls = %d, want 1", calls)
				}
				h.do(func() { h.w.produceFrame(true) })
				var finalReveal, canPaint bool
				h.do(func() {
					finalReveal = h.w.revealFocus
					canPaint = h.w.canPaintFrame()
				})
				if finalReveal || !canPaint {
					t.Fatalf("after frame: revealFocus=%v canPaintFrame=%v, want false/true", finalReveal, canPaint)
				}
				if got := h.Focused(); got != tc.wantFocus {
					t.Fatalf("focus = %q, want %q", got, tc.wantFocus)
				}
				noErrors(t, h)
			})
		}

		// Directly verify every guard condition of shouldRevealMovedHeader.
		var r Ref
		ro := tableColumnEngine[tableRow]{columnOrder: []string{"a", "b"}}
		rw := tableColumnEngine[tableRow]{columnOrder: []string{"a", "b"}, onOrderChange: func(*Cx, []string) {}}
		if ro.shouldRevealMovedHeader(&windowRuntime{focus: "t/header/a"}, "t/header", "a") {
			t.Fatal("readonly controlled ColumnOrder must not reveal")
		}
		for _, tc := range []struct {
			name string
			w    *windowRuntime
			want bool
		}{
			{"match", &windowRuntime{focus: "t/header/a"}, true},
			{"moved_focus", &windowRuntime{focus: "other"}, false},
			{"focus_asked", &windowRuntime{focus: "t/header/a", focusAsked: "other"}, false},
			{"focus_want", &windowRuntime{focus: "t/header/a", focusWant: "other"}, false},
			{"ref_pending", &windowRuntime{focus: "t/header/a", refAsk: refRequests{focus: &r}}, false},
		} {
			if got := rw.shouldRevealMovedHeader(tc.w, "t/header", "a"); got != tc.want {
				t.Fatalf("shouldRevealMovedHeader(%s) = %v, want %v", tc.name, got, tc.want)
			}
		}
	})

	t.Run("resize_press_without_move_keeps_width", func(t *testing.T) {
		h := headless(t, newView(func(*Cx) Element {
			return Table("t", Slice(multiColRows(2), tableKey),
				TextCol("fixed", "Fixed", func(r tableRow) string { return r.name }).Width(120).MinWidth(40).Sortable(),
				TextCol("flex", "Flex", func(r tableRow) string { return r.name }).Flex(1).MinWidth(40).Sortable(),
			).Width(320).Height(120).OnSort(func(*Cx, []TableSort) {})
		}))
		for _, id := range []string{"fixed", "flex"} {
			w0 := mustBounds(t, h, "t/header/"+id).Width
			hp := mustBounds(t, h, "t/header/"+id+"/resize").Center()
			h.PressAt(hp.X, hp.Y)
			wPress := mustBounds(t, h, "t/header/"+id).Width
			h.ReleaseAt(hp.X, hp.Y)
			if !near(wPress, w0) {
				t.Fatalf("column %s shrank on handle PressAt before move: %v -> %v", id, w0, wPress)
			}
		}
		noErrors(t, h)
	})
}

func TestTableColumnMenuRTLAndSeparators(t *testing.T) {
	t.Run("rtl_move_direction_and_bounds", func(t *testing.T) {
		h := NewHeadless(newView(func(*Cx) Element {
			return Table("t", Slice(multiColRows(1), tableKey),
				TextCol("a", "Alpha", func(r tableRow) string { return r.name }).Width(100),
				TextCol("b", "Beta", func(r tableRow) string { return r.name }).Width(100),
				TextCol("c", "Gamma", func(r tableRow) string { return r.name }).Width(100),
			).Width(320).Height(140).
				LayoutDirection(LayoutDirectionRightToLeft).
				ReorderableColumns(true).
				ColumnMenu(true)
		}), HeadlessOptions{Width: 340, Height: 160, LayoutDirection: LayoutDirectionRightToLeft, verifyIncremental: true})
		defer h.Close()

		// In RTL, logical first column "a" sits at the physical right edge:
		// MoveRight (toward start) is disabled, MoveLeft (toward end) moves "a" leftwards.
		must(t, h.RightClick("t/header/a"))
		menuA := "t/header/a/menu"
		if n := h.Find(menuA + "/move-right"); n == nil || !n.Disabled {
			t.Fatalf("RTL first col move-right = %+v, want disabled", n)
		}
		if n := h.Find(menuA + "/move-left"); n == nil || n.Disabled {
			t.Fatalf("RTL first col move-left = %+v, want enabled", n)
		}
		must(t, h.Click(menuA+"/move-left"))
		if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"b", "a", "c"}) {
			t.Fatalf("RTL after move-left on a: order = %v, want [b a c]", got)
		}
		must(t, h.RightClick("t/header/a"))
		must(t, h.Click(menuA+"/move-right"))
		if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"a", "b", "c"}) {
			t.Fatalf("RTL after move-right on a: order = %v, want [a b c]", got)
		}
		// Logical last column "c" sits at the physical left edge: MoveLeft is disabled.
		must(t, h.RightClick("t/header/c"))
		if n := h.Find("t/header/c/menu/move-left"); n == nil || !n.Disabled {
			t.Fatalf("RTL last col move-left = %+v, want disabled", n)
		}
		noErrors(t, h)
	})

	t.Run("no_orphan_or_double_separators_when_non_hideable", func(t *testing.T) {
		for _, reorderable := range []bool{false, true} {
			t.Run(fmt.Sprintf("reorderable=%v", reorderable), func(t *testing.T) {
				var items []MenuItem
				e := tableColumnEngine[tableRow]{
					tableID:            "t",
					reorderableColumns: reorderable,
					columnMenu:         true,
				}
				cA := TextCol("a", "A", func(r tableRow) string { return r.name }).Hideable(false)
				cB := TextCol("b", "B", func(r tableRow) string { return r.name }).Hideable(false)
				layout := tableColumnLayout[tableRow]{
					rawCols:  []*TableColumn[tableRow]{cA, cB},
					rawIDs:   []string{"a", "b"},
					byID:     map[string]*TableColumn[tableRow]{"a": cA, "b": cB},
					allOrder: []string{"a", "b"},
					cols:     []*TableColumn[tableRow]{cA, cB},
				}
				h := headless(t, newView(func(*Cx) Element { return Div() }))
				h.do(func() {
					items = e.buildColumnMenuItems(&Cx{w: h.w}, "a", &tableState{}, layout)
				})
				if len(items) == 0 || items[0].Separator || items[len(items)-1].Separator {
					t.Fatalf("orphan edge separator in items: %+v", items)
				}
				for i := 1; i < len(items); i++ {
					if items[i].Separator && items[i-1].Separator {
						t.Fatalf("double separator at index %d: %+v", i, items)
					}
				}
				noErrors(t, h)
			})
		}
	})
}

func TestTableColumnMenuAndContextMenu(t *testing.T) {
	var orderCalls [][]string
	var visCalls []string
	var customCalls int
	h := headless(t, newView(func(*Cx) Element {
		return Table("t", Slice(multiColRows(2), tableKey),
			TextCol("a", "Alpha", func(r tableRow) string { return r.name }).Width(100),
			TextCol("b", "Beta", func(r tableRow) string { return r.name }).Width(100),
			TextCol("c", "Gamma", func(r tableRow) string { return r.name }).Width(100).Hideable(false),
		).Width(320).Height(140).
			ReorderableColumns(true).
			ColumnMenu(true).
			OnColumnOrderChange(func(_ *Cx, ids []string) { orderCalls = append(orderCalls, ids) }).
			OnColumnVisibilityChange(func(_ *Cx, id string, vis bool) {
				visCalls = append(visCalls, fmt.Sprintf("%s=%v", id, vis))
			}).
			ColumnContextMenu(func(_ *Cx, colID string) []MenuItem {
				return []MenuItem{{ID: "custom", Title: "Inspect " + colID, OnSelect: func(*Cx) { customCalls++ }}}
			})
	}))

	// Apply custom framework strings and verify Shift+F10 opens localized menu.
	custom := DefaultStrings()
	custom.MoveLeft = "Links"
	custom.MoveRight = "Rechts"
	custom.ResetColumns = "Zuruecksetzen"
	h.Run(func(a *App) { a.SetStrings(custom) })

	h.Focus("t/header/a")
	must(t, h.Press("shift-f10"))
	menuID := "t/header/a/menu"
	if n := h.Find(menuID + "/move-left"); n == nil || n.Label != "Links" || !n.Disabled {
		t.Fatalf("move-left item = %+v", n)
	}
	if n := h.Find(menuID + "/move-right"); n == nil || n.Label != "Rechts" || n.Disabled {
		t.Fatalf("move-right item = %+v", n)
	}
	if n := h.Find(menuID + "/col-c"); n != nil {
		t.Fatalf("non-hideable column c should not appear as toggleable checkbox: %+v", n)
	}
	if n := h.Find(menuID + "/reset-columns"); n == nil || n.Label != "Zuruecksetzen" {
		t.Fatalf("reset item = %+v", n)
	}
	if n := h.Find(menuID + "/custom"); n == nil || n.Label != "Inspect a" {
		t.Fatalf("custom item = %+v", n)
	}

	// Activate move-right and confirm focus returns to the moved header.
	must(t, h.Click(menuID+"/move-right"))
	if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"b", "a", "c"}) {
		t.Fatalf("after menu move-right order = %v", got)
	}
	if got := h.Focused(); got != "t/header/a" {
		t.Fatalf("focus after closing menu = %q, want t/header/a", got)
	}

	// Resize a column, hide Alpha, then verify ResetColumns clears all overrides.
	rh := mustBounds(t, h, "t/header/a/resize").Center()
	h.Drag(rh.X, rh.Y, rh.X+30, rh.Y)
	must(t, h.RightClick("t/header/a"))
	must(t, h.Click(menuID+"/col-a"))
	if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"b", "c"}) {
		t.Fatalf("after hiding a order = %v", got)
	}
	must(t, h.RightClick("t/header/b"))
	must(t, h.Click("t/header/b/menu/custom"))
	if customCalls != 1 {
		t.Fatalf("customCalls = %d, want 1", customCalls)
	}
	must(t, h.RightClick("t/header/b"))
	must(t, h.Click("t/header/b/menu/reset-columns"))
	if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("after reset order = %v", got)
	}
	if w := mustBounds(t, h, "t/header/a").Width; !near(w, 100) {
		t.Fatalf("after reset width of a = %v, want 100", w)
	}
	if len(orderCalls) < 2 || len(visCalls) < 2 {
		t.Fatalf("expected order/visibility callbacks, got orders=%v vis=%v", orderCalls, visCalls)
	}
	noErrors(t, h)
}

func TestTableColumnMenuLastVisibleDisabled(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return Table("t", Slice(multiColRows(1), tableKey),
			TextCol("a", "A", func(r tableRow) string { return r.name }).Width(100),
			TextCol("b", "B", func(r tableRow) string { return r.name }).Width(100),
		).Width(240).Height(120).ColumnMenu(true)
	}))
	must(t, h.RightClick("t/header/a"))
	must(t, h.Click("t/header/a/menu/col-a"))
	if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("after hiding a order = %v, want [b]", got)
	}
	must(t, h.RightClick("t/header/b"))
	if n := h.Find("t/header/b/menu/col-b"); n == nil || !n.Disabled {
		t.Fatalf("last visible column checkbox must be disabled: %+v", n)
	}
	noErrors(t, h)
}

func TestTableColumnCrossTableDragIgnored(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().Gap(8).Child(
			Table("t1", Slice(multiColRows(1), tableKey),
				TextCol("a", "A", func(r tableRow) string { return r.name }).Width(100),
				TextCol("b", "B", func(r tableRow) string { return r.name }).Width(100),
			).Width(220).Height(80).ReorderableColumns(true),
			Table("t2", Slice(multiColRows(1), tableKey),
				TextCol("a", "A", func(r tableRow) string { return r.name }).Width(100),
				TextCol("b", "B", func(r tableRow) string { return r.name }).Width(100),
			).Width(220).Height(80).ReorderableColumns(true),
		)
	}))
	src := mustBounds(t, h, "t1/header/a").Center()
	dst := mustBounds(t, h, "t2/header/b").Center()
	h.Drag(src.X, src.Y, dst.X, dst.Y)
	if !slices.Equal(columnIDsInOrder(t, h, "t1"), []string{"a", "b"}) ||
		!slices.Equal(columnIDsInOrder(t, h, "t2"), []string{"a", "b"}) {
		t.Fatalf("cross-table drag mutated orders: t1=%v t2=%v", columnIDsInOrder(t, h, "t1"), columnIDsInOrder(t, h, "t2"))
	}
	noErrors(t, h)
}

func TestTableColumnsIncrementalRandom(t *testing.T) {
	steps := 80
	if raw := os.Getenv("AMBI_INCREMENTAL_STEPS"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			steps = n
		}
	}
	rng := rand.New(rand.NewSource(75))
	allIDs := []string{"a", "b", "c", "d"}
	var sorts []TableSort
	var order []string
	var hidden []string
	allowUnsort := false
	wrap := false
	v := newView(func(*Cx) Element {
		msg := TextCol("c", "C", func(r tableRow) string { return strings.Repeat(r.name+" ", 6) }).Width(90)
		if wrap {
			msg.Wrap(2)
		}
		tb := Table("t", Slice(multiColRows(12), tableKey),
			TextCol("a", "A", func(r tableRow) string { return r.name }).Width(80).Sortable(),
			TextCol("b", "B", func(r tableRow) string { return strconv.Itoa(r.size) }).Width(80).Sortable(),
			msg.Sortable(),
			TextCol("d", "D", func(r tableRow) string { return "ok" }).Width(80).Hideable(false).Sortable(),
		).Width(340).Height(160).
			Sort(sorts...).
			AllowUnsort(allowUnsort).
			ReorderableColumns(true).
			ColumnMenu(true).
			OnSort(func(_ *Cx, next []TableSort) { sorts = next })
		if order != nil {
			tb.ColumnOrder(order)
		}
		if hidden != nil {
			tb.HiddenColumns(hidden)
		}
		return tb
	})
	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 380, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	for step := range steps {
		switch rng.Intn(7) {
		case 0:
			col := allIDs[rng.Intn(len(allIDs))]
			if h.Find("t/header/"+col) != nil {
				mods := Modifiers(0)
				if rng.Intn(2) == 0 {
					mods = ModShift
				}
				must(t, h.ClickWith("t/header/"+col, mods))
			}
		case 1:
			perm := slices.Clone(allIDs)
			rng.Shuffle(len(perm), func(i, j int) { perm[i], perm[j] = perm[j], perm[i] })
			h.do(func() {
				if rng.Intn(4) == 0 {
					order = nil
				} else {
					order = perm
				}
				h.w.invalidate(v)
			})
		case 2:
			h.do(func() {
				if rng.Intn(4) == 0 {
					hidden = nil
				} else {
					var next []string
					for _, id := range allIDs {
						if rng.Intn(2) == 0 {
							next = append(next, id)
						}
					}
					hidden = next
				}
				h.w.invalidate(v)
			})
		case 3:
			h.do(func() {
				allowUnsort = rng.Intn(2) == 0
				wrap = rng.Intn(2) == 0
				h.w.invalidate(v)
			})
		case 4:
			ids := columnIDsInOrder(t, h, "t")
			if len(ids) == 0 {
				t.Fatalf("step %d: table ended up with zero visible columns", step)
			}
			pick := ids[rng.Intn(len(ids))]
			h.Focus("t/header/" + pick)
			if rng.Intn(2) == 0 {
				must(t, h.Press("alt-left"))
			} else {
				must(t, h.Press("alt-right"))
			}
		case 5:
			ids := columnIDsInOrder(t, h, "t")
			if len(ids) >= 2 {
				srcID := ids[rng.Intn(len(ids))]
				dstID := ids[rng.Intn(len(ids))]
				src := mustBounds(t, h, "t/header/"+srcID).Center()
				dstB := mustBounds(t, h, "t/header/"+dstID)
				dstX := dstB.X + 10
				if rng.Intn(2) == 0 {
					dstX = dstB.X + dstB.Width - 10
				}
				h.Drag(src.X, src.Y, dstX, dstB.Y+dstB.Height/2)
			}
		case 6:
			ids := columnIDsInOrder(t, h, "t")
			pick := ids[rng.Intn(len(ids))]
			menuID := "t/header/" + pick + "/menu"
			must(t, h.RightClick("t/header/"+pick))
			choices := []string{"move-left", "move-right", "col-a", "col-b", "col-c", "reset-columns"}
			choice := choices[rng.Intn(len(choices))]
			itemID := menuID + "/" + choice
			if n := h.Find(itemID); n != nil && !n.Disabled {
				must(t, h.Click(itemID))
			} else {
				must(t, h.Press("escape"))
			}
		}
		if len(columnIDsInOrder(t, h, "t")) == 0 {
			t.Fatalf("step %d: zero visible columns invariant violated", step)
		}
		noErrors(t, h)
	}
}

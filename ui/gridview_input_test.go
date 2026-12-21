package ui

import (
	"fmt"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func gridTestItems(n int) []string {
	items := make([]string, n)
	for i := range items {
		items[i] = fmt.Sprintf("item%02d", i)
	}
	return items
}

func gridTestModel(items []string) ListModel[string] {
	return Slice(items, func(s string) string { return s })
}

func gridTestText(_ *Cx, item string, _ int) Element { return Text(item) }

func TestGridViewKeyboardSelection(t *testing.T) {
	inModesWith(t, HeadlessOptions{ManualClock: true}, testGridViewKeyboardSelection)
}

func testGridViewKeyboardSelection(t *testing.T, headless func(*testing.T, View) *Headless) {
	items := gridTestItems(41)
	items[35], items[37] = "Zebra", "zinc"
	sel := Selection{cursor: "private-to-list"}
	sel.Set(items[4])
	changes := 0
	v := newView(func(*Cx) Element {
		return Div().Column().Child(Button("before", "Before"),
			GridView("grid", gridTestModel(items), gridTestText).Width(150).Height(150).CellSize(50, 50).
				Selection(&sel).OnSelectionChange(func(*Cx) { changes++ }).Typeahead(func(item string) string { return item }),
			Button("after", "After"))
	})
	h := headless(t, v)
	press := func(k string) { t.Helper(); must(t, h.Press(k)) }
	h.Run(func(app *App) {
		for _, keys := range []Keystroke{{Key: KeyF2}, {Key: KeyHome, Mods: ModCtrl}, {Key: KeyTab, Mods: ModShift}} {
			if !slices.ContainsFunc(app.KeyUses(keys), func(use KeyUse) bool { return use.Builtin == "grid navigation and cell interaction" }) {
				t.Errorf("grid binding missing from KeyUses(%v)", keys)
			}
		}
	})
	focus := func() int {
		t.Helper()
		n := h.w.presented.byID.get("grid")
		if h.Focused() != "grid" {
			t.Fatalf("grid lost physical focus to %q", h.Focused())
		}
		if n.list.grid.columns != 3 {
			t.Fatalf("unexpected test geometry: %d columns", n.list.grid.columns)
		}
		if sel.cursor != "private-to-list" {
			t.Fatalf("grid changed Selection.cursor to %q", sel.cursor)
		}
		return n.list.grid.state.focusIndex
	}
	assertOnly := func(i int) {
		t.Helper()
		if focus() != i || sel.Len() != 1 || !sel.Has(items[i]) || sel.anchor != items[i] {
			t.Fatalf("want cell %d alone, got focus %d keys %v anchor %q", i, focus(), sel.Keys(), sel.anchor)
		}
	}
	h.Focus("before")
	press("tab")
	if focus() != 4 || sel.anchor != "" || changes != 0 {
		t.Fatal("initial focus did not restore the selected cell independently of its anchor")
	}
	press("shift-down")
	if focus() != 7 || sel.anchor != items[4] || !slices.Equal(sel.Keys(), items[4:8]) {
		t.Fatalf("no-anchor range: focus %d, keys %v, anchor %q", focus(), sel.Keys(), sel.anchor)
	}
	press("shift-right")
	if focus() != 8 || !slices.Equal(sel.Keys(), items[4:9]) {
		t.Fatal("moving range lost its anchor")
	}
	press("home")
	assertOnly(6)
	press("left")
	assertOnly(6)
	press("end")
	assertOnly(8)
	press("right")
	assertOnly(8)
	press("pagedown")
	assertOnly(14)
	press("pageup")
	assertOnly(8)
	press("ctrl-end")
	assertOnly(40)
	press("up")
	assertOnly(37)
	press("right")
	assertOnly(38)
	press("down")
	assertOnly(40) // last row has only columns zero and one
	press("down")
	assertOnly(40)
	press("ctrl-home")
	assertOnly(0)
	prev := changes
	press("ctrl-right")
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		if focus() != 1 || !sel.Has(items[0]) || sel.anchor != items[0] || changes != prev {
			t.Fatal("Ctrl+Right changed the selection or anchor")
		}
		press("ctrl-pagedown")
		if focus() != 7 || !sel.Has(items[0]) || sel.Len() != 1 || sel.anchor != items[0] || changes != prev {
			t.Fatal("Ctrl+PageDown failed to move only the focus")
		}
		press("ctrl-pageup")
		if focus() != 1 || changes != prev {
			t.Fatal("Ctrl+PageUp failed to return along the same column")
		}
	} else if focus() != 0 || changes != prev {
		t.Fatal("Ctrl+Right handled on this platform")
	} else {
		press("ctrl-pagedown")
		if focus() != 0 || changes != prev {
			t.Fatal("Ctrl+PageDown handled on this platform")
		}
	}
	press("z")
	assertOnly(35)
	press("z")
	assertOnly(37)
	h.Advance(2 * time.Second)
	press("i")
	assertOnly(38)
	press("space")
	if sel.Len() != 0 {
		t.Fatal("Space did not toggle its cell")
	}
	press("ctrl-space")
	assertOnly(38)
	press("mod-a")
	if sel.Len() != len(items) {
		t.Fatalf("select all: %d", sel.Len())
	}
	press("ctrl-home")
	assertOnly(0)
	must(t, h.ClickWith("grid/"+items[2], modKey()))
	if focus() != 2 || !slices.Equal(sel.Keys(), []string{items[0], items[2]}) {
		t.Fatalf("modified click: focus %d keys %v", focus(), sel.Keys())
	}
	must(t, h.ClickWith("grid/"+items[6], ModShift))
	if focus() != 6 || !slices.Equal(sel.Keys(), items[2:7]) {
		t.Fatalf("shift click: %v", sel.Keys())
	}
	press("tab")
	if h.Focused() != "after" {
		t.Fatalf("Tab left at %q", h.Focused())
	}
	press("shift-tab")
	if focus() != 6 {
		t.Fatal("Tab re-entry lost current cell")
	}
	noErrors(t, h)
}

func TestGridViewRecordKeysBeforeCellNavigation(t *testing.T) {
	recording := true
	var keys []string
	model := gridTestModel(gridTestItems(1))
	v := newView(func(*Cx) Element {
		return GridView("grid", model, func(*Cx, string, int) Element {
			rec := Div().ID("rec").Focusable().Height(20)
			if recording {
				rec.RecordKeys(func(_ *Cx, k Keystroke) { keys = append(keys, k.String()) })
			}
			return Div().Column().Child(rec, Button("ok", "OK"))
		}).Width(240).Height(160).CellSize(80, 80).Selected(0)
	})
	h := headless(t, v)
	h.Focus("grid")
	press := func(key, want string) {
		t.Helper()
		must(t, h.Press(key))
		if got := h.Focused(); got != want {
			t.Fatalf("after %s: focus %q, want %q", key, got, want)
		}
	}
	const rec = "grid/item00/rec"
	press("f2", rec)
	want := []string{"tab", "shift-tab", "f2"}
	for _, key := range want {
		press(key, rec)
	}
	update(h, v, func() { recording = false })
	press("tab", "grid/item00/ok")
	press("shift-tab", rec)
	press("f2", "grid")
	if !slices.Equal(keys, want) {
		t.Fatalf("recorded %v, want %v", keys, want)
	}
	noErrors(t, h)
}

func TestGridViewInteraction(t *testing.T) { inModes(t, testGridViewInteraction) }

func TestGridViewPopoverTabCycle(t *testing.T) {
	for _, auto := range []bool{false, true} {
		t.Run(fmt.Sprintf("focusOnOpen=%t", auto), func(t *testing.T) {
			var trigger Ref
			open := false
			v := newView(func(*Cx) Element {
				grid := GridView("grid", gridTestModel(gridTestItems(2)), func(_ *Cx, _ string, i int) Element {
					if i != 0 {
						return Button("other", "Other")
					}
					cell := Div().Column().Child(
						Button("show", "Show").Ref(&trigger).OnClick(func(*Cx) { open = true }),
						Button("last", "Last"))
					if open {
						cell.Child(Popover("pop").Trigger(&trigger).FocusOnOpen(auto).
							OnDismiss(func(*Cx) { open = false }).
							Content(Div().Column().Child(Button("a", "A"), Button("b", "B"))))
					}
					return cell
				}).Width(240).Height(100).CellSize(120, 100)
				return Div().Column().Child(grid, Button("after", "After"))
			})
			h := headless(t, v)
			h.Focus("grid")
			press := func(key, want string) {
				t.Helper()
				must(t, h.Press(key))
				if got := h.Focused(); got != want {
					t.Fatalf("after %s focus = %q, want %q", key, got, want)
				}
			}
			const cell = "grid/item00/"
			press("f2", cell+"show")
			if auto {
				press("enter", cell+"pop/a")
			} else {
				press("enter", cell+"show")
				press("tab", cell+"pop/a")
			}
			press("tab", cell+"pop/b")
			press("tab", cell+"last")
			press("tab", cell+"show")
			press("shift-tab", cell+"last")
			press("shift-tab", cell+"pop/b")
			press("shift-tab", cell+"pop/a")
			press("shift-tab", cell+"show")
			press("f2", "grid")
			press("tab", "after")
			if !open {
				t.Fatal("moving focus dismissed the popover")
			}
			noErrors(t, h)
		})
	}
}

func testGridViewInteraction(t *testing.T, headless func(*testing.T, View) *Headless) {
	items := gridTestItems(50)
	selected := 1
	openEnabled, consumeEscape := true, true
	var opened []int
	var text string
	buttons := 0
	v := newView(func(*Cx) Element {
		g := GridView("grid", gridTestModel(items), func(_ *Cx, item string, i int) Element {
			if item == "item04" {
				return Text(item)
			}
			return Div().Column().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
				if e.Key == KeyEscape && consumeEscape {
					consumeEscape = false
					return true
				}
				return false
			}).Child(TextField("edit", text).OnChange(func(_ *Cx, s string) { text = s }), Button("ok", "OK").OnClick(func(*Cx) { buttons++ }))
		}).Width(240).Height(160).CellSize(80, 80).Selected(selected).OnSelect(func(_ *Cx, i int) { selected = i })
		if openEnabled {
			g.OnActivate(func(_ *Cx, i int) { opened = append(opened, i) })
		}
		return Div().Column().Child(Button("before", "Before"), g, Button("after", "After"))
	})
	h := headless(t, v)
	press := func(k string) { t.Helper(); must(t, h.Press(k)) }
	expectFocus := func(id string) {
		t.Helper()
		if h.Focused() != id {
			t.Fatalf("physical focus %q, want %q", h.Focused(), id)
		}
	}
	h.Focus("before")
	press("tab")
	expectFocus("grid")
	press("tab")
	expectFocus("after")
	press("shift-tab")
	expectFocus("grid")
	press("enter")
	if !slices.Equal(opened, []int{1}) {
		t.Fatalf("opened %v", opened)
	}
	expectFocus("grid")
	press("f2")
	expectFocus("grid/item01/edit")
	h.Type("abc")
	press("left")
	if _, caret, _ := h.FieldText("grid/item01/edit"); caret != 2 || selected != 1 {
		t.Fatal("editing arrow moved the grid")
	}
	press("shift-tab")
	expectFocus("grid/item01/ok")
	press("enter")
	if buttons != 1 || len(opened) != 1 {
		t.Fatal("inner Enter opened grid item")
	}
	press("tab")
	expectFocus("grid/item01/edit")
	press("tab")
	expectFocus("grid/item01/ok")
	press("escape")
	expectFocus("grid/item01/ok") // child handles it
	press("escape")
	expectFocus("grid")
	press("f2")
	expectFocus("grid/item01/edit")
	press("f2")
	expectFocus("grid")
	must(t, h.Click("grid/item02/edit"))
	expectFocus("grid/item02/edit")
	if st := h.w.presented.byID.get("grid").list.grid.state; st.focusIndex != 2 || !st.editing {
		t.Fatalf("pointer entered %+v", st)
	}
	h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("grid", 49, ScrollOptions{}) })
	if h.Find("grid/item02/edit") == nil || h.Focused() != "grid/item02/edit" {
		t.Fatal("offscreen editing cell was discarded")
	}
	// Reorder preserves both the edited control's full ID and its keyboard cell.
	h.do(func() { items[2], items[40] = items[40], items[2]; h.w.invalidate(v) })
	if st := h.w.presented.byID.get("grid").list.grid.state; st.focusIndex != 40 || !st.editing {
		t.Fatalf("reordered edited cell %+v", st)
	}
	h.do(func() { items = slices.Delete(items, 40, 41); h.w.invalidate(v) })
	expectFocus("grid")
	if s := h.w.presented.byID.get("grid").list.grid.state; s.editing || s.focusIndex != selected {
		t.Fatalf("deleted edited item: %+v, selection %d", s, selected)
	}
	h.do(func() { openEnabled = false; h.w.invalidate(v) })
	press("enter")
	expectFocus("grid/item01/edit")
	press("f2")
	expectFocus("grid")
	h.do(func() { selected = 4; h.w.invalidate(v) })
	if st := h.w.presented.byID.get("grid").list.grid.state; st.focusIndex != 1 {
		t.Fatal("controlled selection reset a valid keyboard cell")
	}
	press("down")
	press("f2")
	expectFocus("grid") // item04 has no control
	// A navigation key followed by entry can target an unpublished cell.
	h.do(func() {
		h.w.key(platform.KeyEvent{Down: true, Key: "end", Mods: platform.ModCtrl})
		h.w.key(platform.KeyEvent{Down: true, Key: "f2"})
	})
	expectFocus("grid/item49/edit")
	press("f2")
	h.do(func() {
		h.w.key(platform.KeyEvent{Down: true, Key: "home", Mods: platform.ModCtrl})
		h.w.key(platform.KeyEvent{Down: true, Key: "f2"})
		h.w.setFocus("after", true)
	})
	h.Focus("grid")
	expectFocus("grid") // blurring before the frame cancels the pending entry
	noErrors(t, h)
}

type liveGridItems []string

func (m *liveGridItems) Len() int          { return len(*m) }
func (m *liveGridItems) Key(i int) string  { return (*m)[i] }
func (m *liveGridItems) Item(i int) string { return (*m)[i] }

func TestGridViewLiveModelEvents(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		items := liveGridItems{"a", "b", "c"}
		var selection Selection
		var opened []int
		v := newView(func(*Cx) Element {
			return GridView("grid", &items, gridTestText).Selection(&selection).
				OnActivate(func(_ *Cx, i int) {
					opened = append(opened, i)
					items = slices.Delete(items, i, i+1)
				})
		})
		h := headless(t, v)
		h.Focus("grid")
		h.do(func() {
			w := h.w
			session := agentSession{app: h.app, granted: Mutate, hello: true}
			act := func(key, op string) *agent.Error {
				_, err := session.act(w, agent.ActParams{Rev: w.semRev, Target: "grid/" + key, Op: op})
				return err
			}
			oldB := w.presented.byID.get("grid/b").bounds
			w.key(platform.KeyEvent{Down: true, Key: "enter"}) // removes a before the next frame
			if err := act("c", agent.OpSelect); err == nil || err.Code != agent.ErrStale {
				t.Fatalf("pre-flush select c: %v, want ErrStale", err)
			}
			if err := act("c", agent.OpSelect); err != nil || !selection.Has("c") {
				t.Fatalf("select reordered cell: %v, keys %v", err, selection.Keys())
			}
			for _, op := range []string{agent.OpSelect, agent.OpFocus, agent.OpActivate} {
				if err := act("a", op); err == nil || err.Code != agent.ErrNotFound {
					t.Fatalf("%s on deleted cell: %v", op, err)
				}
			}
			p := oldB
			e := platform.PointerEvent{Phase: platform.PointerDown, X: p.X + p.Width/2, Y: p.Y + p.Height/2, Button: platform.PointerButtonPrimary, Clicks: 2}
			w.pointer(e)
			e.Phase = platform.PointerUp
			w.pointer(e)
			if !selection.Has("c") || !slices.Equal(opened, []int{0, 1}) {
				t.Fatalf("double-click reordered cell: selection %v, opened %v", selection.Keys(), opened)
			}
			if err := act("b", agent.OpActivate); err == nil || err.Code != agent.ErrStale {
				t.Fatalf("pre-flush activate b: %v, want ErrStale", err)
			}
			if err := act("b", agent.OpActivate); err != nil {
				t.Fatal(err)
			}
			w.key(platform.KeyEvent{Down: true, Key: "right"}) // no cells remain
		})
		if len(items) != 0 || h.Focused() != "grid" || !h.Find("grid").Focused {
			t.Fatalf("empty live grid: %v, focus %q", items, h.Focused())
		}
		noErrors(t, h)

		// Without a prior pending discrete flush, liveCollectionItem still relocates by key.
		relocateItems := liveGridItems{"a", "b", "c"}
		var relocateSelection Selection
		hr := headless(t, newView(func(*Cx) Element {
			return GridView("grid", &relocateItems, gridTestText).Selection(&relocateSelection)
		}))
		hr.do(func() {
			w := hr.w
			session := agentSession{app: hr.app, granted: Mutate, hello: true}
			act := func(key, op string) *agent.Error {
				_, err := session.act(w, agent.ActParams{Rev: w.semRev, Target: "grid/" + key, Op: op})
				return err
			}
			relocateItems = slices.Delete(relocateItems, 0, 1)
			rev0 := w.semRev
			for _, op := range []string{agent.OpSelect, agent.OpFocus, agent.OpActivate} {
				if err := act("a", op); err == nil || err.Code != agent.ErrNotFound {
					t.Fatalf("%s on deleted cell without flush: %v", op, err)
				}
			}
			if err := act("c", agent.OpSelect); err != nil || !relocateSelection.Has("c") || w.semRev != rev0 {
				t.Fatalf("unflushed live relocate select: err=%v keys=%v rev=%d->%d", err, relocateSelection.Keys(), rev0, w.semRev)
			}
		})
		noErrors(t, hr)

		// P1-2: Wrapper models embedding *Model[string] with overridden Key/Item must verify IndexOf against Key(i).
		keyFn := func(s string) string { return s }
		innerRev := NewModel(keyFn, "a", "b", "c", "d") // reversed order: [d, c, b, a]
		var revSel Selection
		var revOpened []int
		hRev := headless(t, newView(func(*Cx) Element {
			return GridView("grid", reversedWrappedModel{innerRev}, gridTestText).
				Selection(&revSel).OnActivate(func(_ *Cx, i int) { revOpened = append(revOpened, i) })
		}))
		must(t, hRev.Click("grid/a"))
		if !revSel.Has("a") {
			t.Fatalf("reversed grid click did not select a: %v", revSel.Keys())
		}
		hRev.do(func() {
			p := hRev.w.presented.byID.get("grid/a").bounds
			innerRev.Swap(0, 1) // inner: [b, a, c, d] -> wrapper: [d, c, a, b] ("a" at wrapped 2 != old hint 3 != inner 1)
			e := platform.PointerEvent{Phase: platform.PointerDown, X: p.X + p.Width/2, Y: p.Y + p.Height/2, Button: platform.PointerButtonPrimary, Clicks: 2}
			hRev.w.pointer(e)
			e.Phase = platform.PointerUp
			hRev.w.pointer(e)
		})
		if !slices.Equal(revOpened, []int{2}) {
			t.Fatalf("reversed grid double-click activated %v, want [2]", revOpened)
		}
		noErrors(t, hRev)

		innerPref := NewModel(keyFn, "a", "b", "c")
		var prefSel Selection
		hPref := headless(t, newView(func(*Cx) Element {
			return GridView("grid", prefixedWrappedModel{innerPref}, gridTestText).Selection(&prefSel)
		}))
		hPref.do(func() {
			session := agentSession{app: hPref.app, granted: Mutate, hello: true}
			innerPref.Remove(0, 1) // "p:b" moves 1 -> 0 while innerPref.IndexOf("p:b") returns -1
			if _, err := session.act(hPref.w, agent.ActParams{Rev: hPref.w.semRev, Target: "grid/p:b", Op: agent.OpSelect}); err != nil {
				t.Fatalf("prefixed grid live select failed: %v", err)
			}
		})
		if !prefSel.Has("p:b") {
			t.Fatalf("prefixed grid select did not select p:b: %v", prefSel.Keys())
		}
		noErrors(t, hPref)
	})
}

func TestGridViewNestedInteraction(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		items := gridTestItems(70)
		v := newView(func(*Cx) Element {
			return GridView("outer", gridTestModel(items), func(_ *Cx, key string, i int) Element {
				if i == 0 {
					return GridView("inner", gridTestModel([]string{"a"}), func(*Cx, string, int) Element {
						return Button("edit", "Edit")
					}).CellSize(70, 50)
				}
				return Text(key)
			}).CellSize(150, 80).Width(150).Height(160)
		})
		h := headless(t, v)
		h.Focus("outer")
		must(t, h.Press("f2"))
		must(t, h.Press("f2"))
		h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("outer", 69, ScrollOptions{}) })
		if id := h.Focused(); id != "outer/item00/inner/a/edit" || h.Find("outer/item69") == nil {
			t.Fatalf("outer grid lost the edited row while scrolling: focus %q", id)
		}
		noErrors(t, h)
	})
}

func TestGridViewDialogTabOrder(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		open := false
		v := newView(func(*Cx) Element {
			return GridView("grid", gridTestModel([]string{"a"}), func(*Cx, string, int) Element {
				if open {
					return Dialog("dialog").Content(Column(Button("one", "One"), Button("two", "Two")).Gap(12))
				}
				return Button("open", "Open").OnClick(func(*Cx) { open = true })
			})
		})
		h := headless(t, v)
		h.Focus("grid")
		must(t, h.Press("f2"))
		must(t, h.Press("enter"))
		for _, key := range []string{"tab", "shift-tab"} {
			for _, want := range []string{"two", "one"} {
				must(t, h.Press(key))
				if got := h.Focused(); got != "grid/a/dialog/body/"+want {
					t.Fatalf("%s moved dialog focus to %q, want button %q", key, got, want)
				}
			}
		}
		noErrors(t, h)
	})
}

func TestGridViewTypeaheadAndSingleSelectLiveModel(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		keyFn := func(s string) string { return s }

		t.Run("typeahead-mid-scan-mutation", func(t *testing.T) {
			for _, multi := range []bool{false, true} {
				mode := "single"
				if multi {
					mode = "multi"
				}
				t.Run(mode, func(t *testing.T) {
					model := NewModel(keyFn, "alpha", "bravo", "charlie")
					var sel Selection
					selected := -1
					var selCalls []int
					removes := 0
					var visited []string
					taAction := ""
					v := newView(func(*Cx) Element {
						g := GridView("grid", model, gridTestText).
							CellSize(80, 40).Width(300).Height(120).
							Typeahead(func(s string) string {
								visited = append(visited, s)
								switch taAction {
								case "shrink":
									if s == "alpha" && model.Len() == 3 {
										removes++
										model.Remove(1, 2) // shrink mid-scan before iterations 1..2 read model.Item
									}
								case "self-delete":
									if s == "bravo" && model.Len() == 3 {
										model.Remove(1, 1) // self-delete matched item; "charlie" moves into index 1
									}
								case "swap":
									if s == "bravo" && model.Len() == 3 {
										model.Swap(1, 2) // [alpha, charlie, bravo] during match callback
									}
								}
								return s
							})
						if multi {
							g.Selection(&sel)
						} else {
							g.Selected(selected).OnSelect(func(_ *Cx, i int) {
								selected = i
								selCalls = append(selCalls, i)
							})
						}
						return Div().ID("root").Column().Child(g)
					})
					h := headless(t, v)

					// Shrink mid-scan stops cleanly without out-of-bounds panic.
					taAction = "shrink"
					h.Focus("root/grid")
					h.do(func() {
						if gn := h.w.presented.byID.get("root/grid"); gn != nil && gn.list != nil {
							// Position focus at last cell ("charlie") so typing 'b' wraps to index 0 ("alpha") first.
							gn.list.grid.state.focusIndex = 2
							gn.list.grid.state.focusKey = "charlie"
						}
					})
					must(t, h.Press("b"))
					if removes != 1 || !slices.Equal(visited, []string{"alpha"}) ||
						model.Len() != 1 || len(selCalls) != 0 || len(sel.Keys()) != 0 {
						t.Fatalf("grid shrink: removes=%d visited=%v len=%d selCalls=%v sel=%v",
							removes, visited, model.Len(), selCalls, sel.Keys())
					}

					// Self-delete during match cancels selection cleanly (does not select replacement "charlie" at index 1).
					update(h, v, func() {
						model.Reset([]string{"alpha", "bravo", "charlie"})
						sel.Clear()
						sel.anchor, sel.cursor = "", ""
						selected = -1
						selCalls = nil
						visited = nil
						taAction = "self-delete"
					})
					h.Focus("root/grid")
					h.do(func() { h.w.typed = typeahead{} })
					must(t, h.Press("b"))
					var focusKey string
					h.do(func() {
						if gn := h.w.presented.byID.get("root/grid"); gn != nil && gn.list != nil {
							focusKey = gn.list.grid.state.focusKey
						}
					})
					if model.Len() != 2 || len(selCalls) != 0 || len(sel.Keys()) != 0 || focusKey == "charlie" {
						t.Fatalf("grid self-delete: len=%d selCalls=%v sel=%v focusKey=%q",
							model.Len(), selCalls, sel.Keys(), focusKey)
					}

					// Swap during match relocates to "bravo" at new index 2.
					update(h, v, func() {
						model.Reset([]string{"alpha", "bravo", "charlie"})
						sel.Clear()
						sel.anchor, sel.cursor = "", ""
						selected = -1
						selCalls = nil
						visited = nil
						taAction = "swap"
					})
					h.Focus("root/grid")
					h.do(func() { h.w.typed = typeahead{} })
					must(t, h.Press("b"))
					var focusIdx int
					h.do(func() {
						if gn := h.w.presented.byID.get("root/grid"); gn != nil && gn.list != nil {
							focusKey = gn.list.grid.state.focusKey
							focusIdx = gn.list.grid.state.focusIndex
						}
					})
					if model.Len() != 3 || model.Key(2) != "bravo" || focusKey != "bravo" || focusIdx != 2 {
						t.Fatalf("grid swap state: len=%d key(2)=%q focus=(%q,%d)", model.Len(), model.Key(2), focusKey, focusIdx)
					}
					if multi {
						if !slices.Equal(sel.Keys(), []string{"bravo"}) {
							t.Fatalf("grid swap multi sel=%v, want [bravo]", sel.Keys())
						}
					} else if selected != 2 || !slices.Equal(selCalls, []int{2}) {
						t.Fatalf("grid swap single selected=%d calls=%v, want 2 [2]", selected, selCalls)
					}
					noErrors(t, h)
				})
			}
		})

		t.Run("single-select-blur-and-live-relocation", func(t *testing.T) {
			model := NewModel(keyFn, "alpha", "beta", "charlie")
			num := 1.0
			selected := 1 // "beta"
			var selCalls []int
			blurMode := ""
			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					NumberField("qty", num).OnChange(func(_ *Cx, n float64) {
						num = n
						switch blurMode {
						case "remove-selected":
							if model.Len() == 3 {
								model.Remove(1, 1) // deletes "beta"; "charlie" moves 2 -> 1
								selected = -1
							}
						case "remove-preceding":
							if model.Len() == 3 {
								model.Remove(0, 1) // deletes "alpha"; "beta" 1->0, "charlie" 2->1
								selected = 0
							}
						}
					}),
					GridView("grid", model, gridTestText).
						CellSize(80, 40).Width(300).Height(120).
						Selected(selected).OnSelect(func(_ *Cx, i int) {
						selected = i
						selCalls = append(selCalls, i)
					}),
				)
			})
			h := headless(t, v)

			// Case A: Blur deletes selected item ("beta"); activating replacement "charlie" now at index 1 must NOT be swallowed.
			blurMode = "remove-selected"
			h.Focus("root/qty")
			h.Type("5")
			c := hello(t, h, agent.CapInteract)
			if _, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: "root/grid/charlie", Op: agent.OpActivate}); err != nil {
				t.Fatalf("blur remove-selected activate charlie: %v", err)
			}
			if selected != 1 || !slices.Equal(selCalls, []int{1}) || model.Key(1) != "charlie" {
				t.Fatalf("blur remove-selected activate replacement: selected=%d calls=%v key(1)=%q, want 1 [1] charlie",
					selected, selCalls, model.Key(1))
			}

			// Case B: Blur removes preceding item ("alpha"), shifting "beta" to 0 and "charlie" to 1, while app sets selected=0.
			// Activating "charlie" (index 1, same as old spec.selected) must compare against live s.selected (0) and invoke OnSelect(1).
			update(h, v, func() {
				model.Reset([]string{"alpha", "beta", "charlie"})
				selected = 1
				selCalls = nil
				blurMode = "remove-preceding"
				num = 1.0
			})
			h.Focus("root/qty")
			h.Type("7")
			if _, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: "root/grid/charlie", Op: agent.OpActivate}); err != nil {
				t.Fatalf("blur remove-preceding activate charlie: %v", err)
			}
			if selected != 1 || !slices.Equal(selCalls, []int{1}) || model.Key(1) != "charlie" {
				t.Fatalf("blur remove-preceding activate shifted replacement: selected=%d calls=%v key(1)=%q, want 1 [1] charlie",
					selected, selCalls, model.Key(1))
			}

			// Clicking/activating the shifted original item ("beta", moved 1 -> 0) updates selected to 0.
			update(h, v, func() {
				model.Reset([]string{"alpha", "beta", "charlie"})
				selected = 1
				selCalls = nil
				blurMode = "remove-preceding"
				num = 1.0
			})
			h.Focus("root/qty")
			h.Type("8")
			if _, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: "root/grid/beta", Op: agent.OpActivate}); err != nil {
				t.Fatalf("blur remove-preceding activate beta: %v", err)
			}
			if selected != 0 || !slices.Equal(selCalls, []int{0}) || model.Key(0) != "beta" {
				t.Fatalf("blur remove-preceding activate shifted selected: selected=%d calls=%v key(0)=%q, want 0 [0] beta",
					selected, selCalls, model.Key(0))
			}

			// Case C: Live mutation before commit + Agent OpSelect on replacement cell at old cur index delivers OnSelect(1).
			update(h, v, func() {
				model.Reset([]string{"alpha", "beta", "charlie"})
				selected = 1
				selCalls = nil
				blurMode = ""
			})
			h.do(func() {
				session := agentSession{app: h.app, granted: Mutate, hello: true}
				model.Remove(1, 1) // deletes "beta"; "charlie" moves 2 -> 1 while presented spec still has cur=1 ("beta")
				selected = -1
				if _, err := session.act(h.w, agent.ActParams{Rev: h.w.semRev, Target: "root/grid/charlie", Op: agent.OpSelect}); err != nil {
					t.Fatalf("agent OpSelect after live remove-selected: %v", err)
				}
			})
			if selected != 1 || !slices.Equal(selCalls, []int{1}) {
				t.Fatalf("agent OpSelect replacement: selected=%d calls=%v, want 1 [1]", selected, selCalls)
			}

			// Case D: restoreGridFocus on first focus after live remove-preceding uses live s.selected (0 = "beta"), not stale 1 ("charlie").
			initModel := NewModel(keyFn, "alpha", "beta", "charlie")
			vInit := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					GridView("grid", initModel, gridTestText).
						CellSize(80, 40).Width(300).Height(120).
						Selected(1).OnSelect(func(*Cx, int) {}),
				)
			})
			hInit := headless(t, vInit)
			var initFocusKey string
			var initFocusIdx int
			hInit.do(func() {
				initModel.Remove(0, 1) // live: "beta" moves 1 -> 0 before grid ever received focus
				hInit.w.setFocus("root/grid", true)
				if gn := hInit.w.presented.byID.get("root/grid"); gn != nil && gn.list != nil {
					initFocusKey = gn.list.grid.state.focusKey
					initFocusIdx = gn.list.grid.state.focusIndex
				}
			})
			if initFocusKey != "beta" || initFocusIdx != 0 {
				t.Fatalf("initial restoreGridFocus after live remove-preceding: (%q,%d), want (beta,0)",
					initFocusKey, initFocusIdx)
			}
			noErrors(t, h)
			noErrors(t, hInit)
		})
	})
}

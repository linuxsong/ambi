package ui

import (
	"fmt"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestEmptyContextMenu(t *testing.T) {
	for _, table := range []bool{false, true} {
		t.Run(fmt.Sprintf("table=%v", table), func(t *testing.T) {
			show := false
			calls, outerCalls := 0, 0
			items := func(*Cx) []MenuItem {
				calls++
				if show {
					return []MenuItem{{ID: "item", Title: "Option"}}
				}
				return nil
			}
			target, keyFocus := "outer/div", "outer/div"
			if table {
				target, keyFocus = "outer/t/rows/file0/name", "outer/t/rows"
			}
			v := newView(func(*Cx) Element {
				outer := Div().ID("outer").Column().ContextMenu(func(*Cx) []MenuItem {
					outerCalls++
					return []MenuItem{{Title: "Outer"}}
				}).Child(Button("other", "Other"), Button("popup", "Popup").Menu(MenuItem{Title: "Other menu"}))
				if !table {
					return outer.Child(Div().ID("div").Height(36).Focusable().ContextMenu(items))
				}
				return outer.Child(testTable(tableRows(1)).Selected(0).OnSelect(func(*Cx, int) {}).
					RowContextMenu(func(cx *Cx, _ tableRow, _ int) []MenuItem { return items(cx) }))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 320, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			if calls != 0 {
				t.Fatal("callback ran before a menu was requested")
			}
			checkEmpty := func(focus string, visible bool, before int) {
				t.Helper()
				checkMenuFocus(t, h, focus, visible)
				if h.Find(target+"/menu") != nil || h.Find("outer/menu") != nil || calls <= before || outerCalls != 0 {
					t.Fatalf("empty menu: inner calls %d (before %d), outer calls %d", calls, before, outerCalls)
				}
			}
			h.Focus("outer/other")
			before := calls
			must(t, h.RightClick(target))
			checkEmpty("outer/other", true, before)

			// Opening by keyboard preserves both visible and hidden focus rings.
			for _, visible := range []bool{false, true} {
				h.do(func() { h.w.setFocus(keyFocus, visible) })
				before := calls
				must(t, h.Press("shift-f10"))
				checkEmpty(keyFocus, visible, before)
			}
			c := hello(t, h, agent.CapInteract)
			h.Focus("outer/other")
			before = calls
			must(t, act(t, h, c, target, agent.OpContextMenu))
			checkEmpty("outer/other", true, before)

			must(t, h.Click("outer/popup"))
			if h.Find("outer/popup/menu") == nil {
				t.Fatal("the other popup did not open")
			}
			must(t, act(t, h, c, target, agent.OpContextMenu))
			if h.Find("outer/popup/menu") != nil || h.Find(target+"/menu") != nil {
				t.Fatal("the empty request restored a popup previously dismissed by D057")
			}

			update(h, v, func() { show = true })
			h.Focus("outer/other")
			must(t, h.RightClick(target))
			if got := h.Find(target + "/menu/item"); got == nil {
				t.Fatal("the menu did not open once the callback supplied items")
			}
			update(h, v, func() { show = false })
			if h.Find(target+"/menu") != nil {
				t.Fatal("the open menu did not close after its items became empty")
			}
			checkMenuFocus(t, h, keyFocus, false)
			noErrors(t, h)
		})
	}
}

func checkMenuFocus(t *testing.T, h *Headless, id string, visible bool) {
	t.Helper()
	h.do(func() {
		if h.w.focus != id || h.w.focusVisible != visible {
			t.Errorf("focus = %q (ring %v), want %q (ring %v)", h.w.focus, h.w.focusVisible, id, visible)
		}
	})
}

func TestTabContextMenuRouting(t *testing.T) {
	for _, rtl := range []bool{false, true} {
		t.Run(fmt.Sprintf("rtl=%v", rtl), func(t *testing.T) {
			selected := "a"
			var action, closed, builtFor string
			selects, calls := 0, 0
			v := newView(func(*Cx) Element {
				return Div().ID("outer").Column().PaddingX(190).
					ContextMenu(func(*Cx) []MenuItem { return []MenuItem{{ID: "outer", Title: "Outer"}} }).
					Child(Tabs("tabs", selected).WidthFull().Tab("a", "Active").
						Add(Tab("b", "Background").Icon(IconFile).Content(Text("Custom"))).
						OnSelect(func(*Cx, string) { selects++ }).OnClose(func(_ *Cx, key string) { closed = key }).
						TabContextMenu(func(_ *Cx, key string) []MenuItem {
							builtFor, calls = key, calls+1
							return []MenuItem{{ID: "action", Title: "Copy " + key, OnSelect: func(*Cx) { action = key }}}
						}))
			})
			direction := LayoutDirectionLeftToRight
			if rtl {
				direction = LayoutDirectionRightToLeft
			}
			h := NewHeadless(v, HeadlessOptions{Width: 720, Height: 240, LayoutDirection: direction,
				ManualClock: true, verifyIncremental: true})
			defer h.Close()
			const tabs = "outer/tabs"
			if calls != 0 || slices.Contains(h.Find(tabs).Actions, agent.OpContextMenu) {
				t.Fatal("the unopened menus ran, or the bar advertises its own context menu")
			}
			expect := func(key string, p Point) {
				t.Helper()
				id := tabs + "/" + key
				item := h.Find(id + "/menu/action")
				if item == nil || item.Label != "Copy "+key || builtFor != key || selects != 0 || !h.Find(tabs+"/a").Selected {
					t.Fatalf("menu for %q: item=%+v, callback key=%q, selection calls=%d", key, item, builtFor, selects)
				}
				box := mustBounds(t, h, id+"/menu")
				x := p.X
				if rtl {
					x -= box.Width
				}
				if !near(box.X, x) || !near(box.Y, p.Y) {
					t.Errorf("menu at %v, want (%g, %g)", box, x, p.Y)
				}
			}
			for _, target := range []struct{ suffix, key string }{{"/a", "a"}, {"/b", "b"}, {"/b/close", "b"}} {
				id := tabs + target.suffix
				p := mustBounds(t, h, id).Center()
				must(t, h.RightClick(id))
				expect(target.key, p)
				must(t, h.Click(tabs+"/"+target.key+"/menu/action"))
				if action != target.key {
					t.Fatalf("action key = %q, want %q", action, target.key)
				}
			}
			must(t, h.MiddleClick(tabs+"/b"))
			if closed != "b" || selects != 0 {
				t.Fatalf("middle click: closed %q, selection calls %d", closed, selects)
			}
			for _, key := range []string{"shift-f10", "menu"} {
				h.Focus(tabs)
				must(t, h.Press(key))
				expect("a", mustBounds(t, h, tabs+"/a").Center())
				must(t, h.Press("escape"))
			}
			// A pointer on the unused part of the bar reaches the outside menu.
			bar, active, background := mustBounds(t, h, tabs), mustBounds(t, h, tabs+"/a"), mustBounds(t, h, tabs+"/b")
			x := (max(active.X+active.Width, background.X+background.Width) + bar.X + bar.Width) / 2
			if rtl {
				x = (min(active.X, background.X) + bar.X) / 2
			}
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonSecondary, X: x, Y: bar.Center().Y})
			})
			if h.Find("outer/menu/outer") == nil {
				t.Fatal("empty bar space did not reach the outer menu")
			}
			must(t, h.Press("escape"))
			update(h, v, func() { selected = "missing" })
			h.Focus(tabs)
			must(t, h.Press("menu"))
			if h.Find("outer/menu/outer") == nil {
				t.Fatal("without a matching selected tab the keyboard did not reach the outer menu")
			}
			noErrors(t, h)
		})
	}
}

func TestTabContextMenuDisabled(t *testing.T) {
	for _, state := range []string{"enabled", "tab", "bar", "ancestor"} {
		for _, configured := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/configured=%v", state, configured), func(t *testing.T) {
				var chosen bool
				menu := func(*Cx, string) []MenuItem {
					return []MenuItem{{ID: "tab", Title: "Tab action", OnSelect: func(*Cx) { chosen = true }}}
				}
				v := newView(func(*Cx) Element {
					tabs := Tabs("tabs", "a").Disabled(state == "bar").OnClose(func(*Cx, string) {}).
						Add(Tab("a", "Selected").Disabled(state == "tab"))
					if configured {
						tabs.TabContextMenu(menu)
					}
					return Div().ID("outer").Column().ContextMenu(func(*Cx) []MenuItem {
						return []MenuItem{{ID: "outer", Title: "Outer action"}}
					}).Child(Div().ID("inner").Column().Disabled(state == "ancestor").Child(tabs))
				})
				h := headless(t, v)
				const tabs = "outer/inner/tabs"
				const tab = tabs + "/a"
				const tabMenu = tab + "/menu/tab"
				const outerMenu = "outer/menu/outer"
				blocked := state == "bar" || state == "ancestor"
				actions := h.Find(tab).Actions
				if slices.Contains(actions, agent.OpContextMenu) != (configured && !blocked) {
					t.Fatalf("tab operations = %v", actions)
				}
				if state == "tab" && configured && !slices.Equal(actions, []string{agent.OpContextMenu}) {
					t.Fatalf("disabled tab actions = %v", actions)
				}
				expect := func(want string) {
					t.Helper()
					if (h.Find(tabMenu) != nil) != (want == tabMenu) || (h.Find(outerMenu) != nil) != (want == outerMenu) {
						t.Fatalf("expected %q, tab menu=%v outer menu=%v", want, h.Find(tabMenu), h.Find(outerMenu))
					}
					if want != "" {
						must(t, h.Press("escape"))
					}
				}
				want := outerMenu
				if configured {
					want = tabMenu
					if blocked {
						want = ""
					}
				}
				for _, id := range []string{tab, tab + "/close"} {
					must(t, h.RightClick(id))
					expect(want)
				}
				h.Focus(tabs)
				if blocked {
					if h.Focused() == tabs {
						t.Fatal("disabled bar took keyboard focus")
					}
				} else {
					must(t, h.Press("shift-f10"))
					expect(want)
				}
				c := hello(t, h, agent.CapInteract)
				for _, id := range []string{tab, tabs} {
					err := act(t, h, c, id, agent.OpContextMenu)
					if blocked || id == tab && state == "tab" && !configured {
						if agent.ErrorCode(err) != agent.ErrDisabled {
							t.Errorf("Agent on %s: %v, want ErrDisabled", id, err)
						}
						expect("")
					} else {
						must(t, err)
						expect(want)
					}
				}
				if state == "tab" && configured {
					if err := act(t, h, c, tab, agent.OpActivate); agent.ErrorCode(err) != agent.ErrDisabled {
						t.Fatalf("Agent activated a disabled tab: %v", err)
					}
					must(t, h.RightClick(tab+"/close"))
					must(t, h.Click(tabMenu))
					if !chosen {
						t.Fatal("menu item inherited its disabled tab's state")
					}
				}
				noErrors(t, h)
			})
		}
	}
}

func TestTabContextMenuStateChanges(t *testing.T) {
	var empty, disabled, barDisabled, removed bool
	v := newView(func(*Cx) Element {
		tabs := Tabs("tabs", "a").Disabled(barDisabled).Tab("b", "Second").
			TabContextMenu(func(*Cx, string) []MenuItem {
				if empty {
					return nil
				}
				return []MenuItem{{ID: "item", Title: "Option"}}
			})
		if !removed {
			tabs.Add(Tab("a", "First").Disabled(disabled))
		}
		return Div().ID("outer").Column().ContextMenu(func(*Cx) []MenuItem {
			return []MenuItem{{ID: "outer", Title: "Outer"}}
		}).Child(tabs)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	const tab, menu = "outer/tabs/a", "outer/tabs/a/menu"
	update(h, v, func() { empty = true })
	must(t, h.RightClick(tab))
	if h.Find(menu) != nil || h.Find("outer/menu") != nil {
		t.Fatal("empty tab menu opened or fell through")
	}
	update(h, v, func() { empty = false })
	open := func() {
		t.Helper()
		must(t, h.RightClick(tab))
		if h.Find(menu+"/item") == nil {
			t.Fatal("tab menu did not open")
		}
	}
	open()
	update(h, v, func() { disabled = true })
	if h.Find(menu+"/item") == nil || h.Find(menu+"/item").Disabled {
		t.Fatal("disabling the tab changed its open menu")
	}
	update(h, v, func() { barDisabled = true })
	if h.Find(menu) != nil {
		t.Fatal("disabling the bar left a menu open")
	}
	update(h, v, func() { barDisabled = false })
	if h.Find(menu) != nil {
		t.Fatal("re-enabling the bar reopened its menu")
	}
	open()
	update(h, v, func() { removed = true })
	if h.Find(menu) != nil {
		t.Fatal("removing a tab left its menu open")
	}
	update(h, v, func() { removed = false })
	if h.Find(menu) != nil {
		t.Fatal("the tab's reappearance reopened its menu")
	}
	open()
	noErrors(t, h)
}

func TestTabContextMenuUsesFrameworkBar(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return Div().ID("outer").Column().ContextMenu(func(*Cx) []MenuItem {
			return []MenuItem{{Title: "Outer"}}
		}).Child(Div().ID("custom").Role(RoleTabList).Focusable().Child(
			Div().ID("item").Role(RoleTab).Selected(true).Height(30).ContextMenu(func(*Cx) []MenuItem {
				return []MenuItem{{Title: "Custom"}}
			}),
		))
	}))
	h.Focus("outer/custom")
	must(t, h.Press("menu"))
	if h.Find("outer/menu") == nil || h.Find("outer/custom/item/menu") != nil {
		t.Fatal("an application-defined tablist was treated as a framework Tabs control")
	}
	noErrors(t, h)
}

func TestTabContextMenuUsesScrolledTabCenter(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		tabs := Tabs("tabs", "a").Width(120).Tab("a", "Selected").
			TabContextMenu(func(*Cx, string) []MenuItem {
				return []MenuItem{{Title: "Option"}}
			})
		for i := range 10 {
			tabs.Tab(fmt.Sprint(i), "Long tab")
		}
		return Div().Column().Child(tabs)
	}))
	h.Focus("tabs")
	must(t, h.Scroll("tabs", 220))
	var tab Rect
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("tabs/a")
		g := f.window(n)
		tab = g.rect(n.bounds)
		if !tab.Intersect(g.clip).Empty() {
			t.Fatal("the selected tab did not scroll out of view")
		}
	})
	must(t, h.Press("shift-f10"))
	h.do(func() {
		ms := h.w.states["tabs/a"].menu
		if ms.at == nil || *ms.at != tab.Center() {
			t.Errorf("menu anchor = %v, want selected tab center %v", ms.at, tab.Center())
		}
	})
	if menu := h.Find("tabs/a/menu"); menu == nil || menu.Bounds[0] < 0 {
		t.Fatalf("menu was not clamped to the window: %+v", menu)
	}
	noErrors(t, h)
}

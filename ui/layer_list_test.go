package ui

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

func inLayerListModes(t *testing.T, test func(t *testing.T, headless func(*testing.T, View) *Headless)) {
	t.Helper()
	for _, verify := range []bool{false, true} {
		name := "plain"
		if verify {
			name = "verify"
		}
		t.Run(name, func(t *testing.T) {
			test(t, func(t *testing.T, v View) *Headless {
				t.Helper()
				h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 640, verifyIncremental: verify})
				t.Cleanup(h.Close)
				return h
			})
		})
	}
}

func makeLayerListItems(count int) []string {
	items := make([]string, count)
	for i := range items {
		items[i] = fmt.Sprintf("Item %03d", i)
	}
	return items
}

func TestLayerListVirtualizationFixedAndVariableHeight(t *testing.T) {
	items := makeLayerListItems(200)
	for _, tc := range []struct {
		name     string
		popover  bool
		variable bool
	}{
		{name: "anchored/fixed", popover: false, variable: false},
		{name: "anchored/variable", popover: false, variable: true},
		{name: "popover/fixed", popover: true, variable: false},
		{name: "popover/variable", popover: true, variable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inLayerListModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
				t.Helper()
				selected := -1
				var trigRef Ref
				listID := "root/trig/opts"
				if tc.popover {
					listID = "root/pop/opts"
				}
				v := newView(func(cx *Cx) Element {
					lst := List("opts", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, i int) Element {
						h := float32(32)
						if tc.variable {
							h = float32(28 + (i%3)*16)
						}
						return Div().Height(h).JustifyContent(Center).PaddingX(8).Child(Text(item))
					}).Role(RoleListBox).MaxHeight(128).Width(220).Selected(selected).OnSelect(func(cx *Cx, i int) {
						selected = i
						cx.Notify()
					})
					if tc.variable {
						lst.EstimatedRowHeight(24)
					} else {
						lst.RowHeight(32)
					}
					if tc.popover {
						return Div().ID("root").Width(640).Height(640).
							Child(Button("trig", "Open").Ref(&trigRef)).
							Child(Popover("pop").Label("Options").Trigger(&trigRef).
								OnDismiss(func(*Cx) {}).Content(lst))
					}
					return Div().ID("root").Width(640).Height(640).
						Child(Div().ID("trig").Focusable().Padding(6).Child(Text("Open")).
							Child(Anchored(Div().Background(cx.Theme().Surface).Border(1, cx.Theme().Border).Child(lst))))
				})
				h := headless(t, v)

				// 1. Viewport converges to 128 rather than the 640 window height,
				// keeping the realized row window strictly virtualized.
				var vp float32
				var builtRows int
				var rowsMeasured bool
				h.do(func() {
					if st := h.w.states[listID]; st != nil {
						vp = st.viewport.Height
						rowsMeasured = st.rows != nil
					}
					if ln := h.w.presented.byID.get(listID); ln != nil && len(ln.children) > 0 {
						builtRows = len(ln.children[0].children)
					}
				})
				if vp != 128 {
					t.Fatalf("layer list viewport.Height = %v, want 128", vp)
				}
				if tc.variable && !rowsMeasured {
					t.Fatal("variable-height layer list missing rowHeights measurements")
				}
				if builtRows == 0 || builtRows > 20 {
					t.Fatalf("builtRows = %d out of %d items, expected bounded virtualized window <= 20", builtRows, len(items))
				}
				if h.Find(listID+"/"+items[len(items)-1]) != nil {
					t.Fatalf("last row %q should be culled before scrolling", items[len(items)-1])
				}

				// 2. Scroll wheel moves viewport down and realizes middle rows.
				must(t, h.Scroll(listID, 800))
				var scrollY1 float32
				h.do(func() {
					if st := h.w.states[listID]; st != nil {
						scrollY1 = st.scroll.Y
					}
				})
				if scrollY1 <= 0 {
					t.Fatalf("wheel scroll.Y = %v, want > 0", scrollY1)
				}
				if h.Find(listID+"/"+items[0]) != nil {
					t.Fatalf("first row %q still realized at scroll.Y=%v", items[0], scrollY1)
				}

				// 3. Scrollbar drag further scrolls the layer list cleanly.
				var track, th Rect
				var hasBar bool
				h.do(func() {
					if ln := h.w.presented.byID.get(listID); ln != nil {
						track, hasBar = h.w.presented.windowScrollbar(ln)
						th = h.w.presented.windowThumb(ln)
					}
				})
				if !hasBar {
					t.Fatal("expected vertical scrollbar on 200-item layer list")
				}
				h.Drag(th.Center().X, th.Center().Y, track.Center().X, track.Y+track.Height-4)
				var scrollY2 float32
				h.do(func() {
					if st := h.w.states[listID]; st != nil {
						scrollY2 = st.scroll.Y
					}
				})
				if scrollY2 <= scrollY1 {
					t.Fatalf("scrollbar drag scroll.Y = %v, want > %v", scrollY2, scrollY1)
				}

				// 4. Scroll back to top, click row 1, then verify keyboard navigation.
				must(t, h.Scroll(listID, -10000))
				must(t, h.Click(listID+"/"+items[1]))
				if selected != 1 || h.Focused() != listID {
					t.Fatalf("after click: selected=%d focused=%q, want 1 / %q", selected, h.Focused(), listID)
				}
				must(t, h.Press("down"))
				if selected != 2 {
					t.Fatalf("after Down key: selected=%d, want 2", selected)
				}
				if ln := findAX(presentAX(t, h), listID); ln == nil || ln.Role != string(RoleListBox) ||
					ln.ActiveDescendantID != listID+"/"+items[2] {
					t.Fatalf("focused layer listbox AX = %+v", ln)
				}
				must(t, h.Press("end"))
				if selected != len(items)-1 {
					t.Fatalf("after End key: selected=%d, want %d", selected, len(items)-1)
				}
				if h.Find(listID+"/"+items[len(items)-1]) == nil {
					t.Fatalf("End key failed to reveal last row %q", items[len(items)-1])
				}
				must(t, h.Press("home"))
				if selected != 0 {
					t.Fatalf("after Home key: selected=%d, want 0", selected)
				}
				noErrors(t, h)
			})
		})
	}
}

func TestLayerListPopupModeFocusAndSelection(t *testing.T) {
	t.Run("trigger-owned", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			popover bool
		}{
			{name: "anchored-child", popover: false},
			{name: "popover-trigger", popover: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				inLayerListModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
					t.Helper()
					open := true
					selected := 1
					items := makeLayerListItems(40)
					var trigRef Ref
					const trigID = "root/trig"
					listID := "root/trig/opts"
					if tc.popover {
						listID = "root/pop/opts"
					}
					v := newView(func(cx *Cx) Element {
						root := Div().ID("root").Width(640).Height(640)
						lst := List("opts", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, i int) Element {
							if i == 0 {
								return Text("Section A")
							}
							if i == 2 {
								return Button("dis-"+strconv.Itoa(i), item).Disabled(true)
							}
							return Div().Height(30).PaddingX(8).JustifyContent(Center).Child(Text(item))
						}).withPopupMode("").Role(RoleListBox).RowHeight(30).MaxHeight(150).Width(200).PaddingBottom(24).
							SectionHeaders(func(i int) bool { return i == 0 }).
							Selected(selected).
							OnSelect(func(cx *Cx, i int) {
								selected = i
								cx.Notify()
							})
						if tc.popover {
							trig := Button("trig", "Fruit").Ref(&trigRef).OnClick(func(cx *Cx) {
								open = !open
								cx.Notify()
							})
							root.Child(trig)
							if open {
								root.Child(Popover("pop").Label("Choices").Trigger(&trigRef).
									OnDismiss(func(cx *Cx) {
										open = false
										cx.Notify()
									}).Content(lst))
							}
							return root
						}
						trig := Div().ID("trig").Focusable().Role(RoleComboBox).Label("Fruit").Expanded(open).Padding(6).Child(Text("Fruit"))
						if open {
							layer := Anchored(Div().Background(cx.Theme().Surface).Border(1, cx.Theme().Border).Child(lst))
							layer.noBackdropDismiss = true
							trig.Child(layer)
						}
						return root.Child(trig)
					})
					h := headless(t, v)
					h.Focus(trigID)

					// Verify Tab focusOrder excludes the popover card, popup list, and options.
					h.do(func() {
						for _, fn := range h.w.presented.focusOrder() {
							if fn.id != trigID {
								t.Fatalf("unexpected node in focusOrder: %q", fn.id)
							}
						}
					})

					// Explicit semantic roles and initial ActiveDescendantID on focused trigger.
					ax := presentAX(t, h)
					trigAX := findAX(ax, trigID)
					if trigAX == nil || !trigAX.Focused || trigAX.ActiveDescendantID != listID+"/"+items[1] {
						t.Fatalf("initial trigger AX = %+v, want ActiveDescendantID=%q", trigAX, listID+"/"+items[1])
					}
					listAX := findAX(ax, listID)
					if listAX == nil || listAX.Role != string(RoleListBox) || listAX.Focused || listAX.ActiveDescendantID != "" {
						t.Fatalf("popup list AX = %+v, want unfocused RoleListBox without ActiveDescendantID", listAX)
					}
					hdrAX := findAX(ax, listID+"/"+items[0])
					if hdrAX == nil || hdrAX.Role != string(RoleHeading) {
						t.Fatalf("header AX = %+v, want RoleHeading", hdrAX)
					}
					opt1AX := findAX(ax, listID+"/"+items[1])
					if opt1AX == nil || opt1AX.Role != string(RoleOption) || !opt1AX.Selected || opt1AX.Focused {
						t.Fatalf("option 1 AX = %+v, want selected unfocused RoleOption", opt1AX)
					}

					// Clicking option row updates selection without stealing focus.
					must(t, h.Click(listID+"/"+items[3]))
					if selected != 3 || h.Focused() != trigID {
						t.Fatalf("click option: selected=%d focused=%q, want 3 / %q", selected, h.Focused(), trigID)
					}
					if cur := findAX(presentAX(t, h), trigID); cur == nil || cur.ActiveDescendantID != listID+"/"+items[3] {
						t.Fatalf("updated trigger AX = %+v, want ActiveDescendantID=%q", cur, listID+"/"+items[3])
					}
					if trigAX.ActiveDescendantID != listID+"/"+items[1] {
						t.Fatal("mutated previous frame trigger AX snapshot")
					}

					// Clicking section header row, disabled button inside row, and blank list padding all keep focus.
					must(t, h.Click(listID+"/"+items[0]))
					if selected != 3 || h.Focused() != trigID {
						t.Fatalf("click header: selected=%d focused=%q, want 3 / %q", selected, h.Focused(), trigID)
					}
					must(t, h.Click(listID+"/"+items[2]+"/dis-2"))
					if selected != 3 || h.Focused() != trigID {
						t.Fatalf("click disabled row: selected=%d focused=%q, want 3 / %q", selected, h.Focused(), trigID)
					}
					var blank Point
					h.do(func() {
						if r := h.w.presented.byID.get(listID); r != nil {
							g := h.w.presented.window(r).rect(r.bounds)
							blank = Point{g.X + 4, g.Y + g.Height - 4}
						}
					})
					h.ClickAt(blank.X, blank.Y)
					if h.Focused() != trigID {
						t.Fatalf("click list padding lost focus: %q", h.Focused())
					}

					// Wheel scroll and scrollbar drag preserve trigger focus.
					must(t, h.Scroll(listID, 300))
					if h.Focused() != trigID {
						t.Fatalf("wheel scroll moved focus to %q", h.Focused())
					}
					var track, th Rect
					var hasBar bool
					h.do(func() {
						if ln := h.w.presented.byID.get(listID); ln != nil {
							track, hasBar = h.w.presented.windowScrollbar(ln)
							th = h.w.presented.windowThumb(ln)
						}
					})
					if !hasBar {
						t.Fatal("expected scrollbar on 40-item popup list")
					}
					h.Drag(th.Center().X, th.Center().Y, track.Center().X, track.Y+track.Height-4)
					if h.Focused() != trigID {
						t.Fatalf("scrollbar drag moved focus to %q", h.Focused())
					}
					must(t, h.Scroll(listID, -10000))

					// Agent OpFocus on list or option rejects without moving focus.
					c := h.Agent()
					if _, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapInteract}}); err != nil {
						t.Fatalf("Hello failed: %v", err)
					}
					for _, target := range []string{listID, listID + "/" + items[1]} {
						if _, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: target, Op: agent.OpFocus}); agent.ErrorCode(err) != agent.ErrBadRequest {
							t.Fatalf("OpFocus(%q) err = %v, want ErrBadRequest", target, err)
						}
						if h.Focused() != trigID {
							t.Fatalf("failed OpFocus(%q) changed focus to %q", target, h.Focused())
						}
					}

					// Agent OpSelect updates selection without changing focus.
					if _, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: listID + "/" + items[1], Op: agent.OpSelect}); err != nil {
						t.Fatalf("OpSelect failed: %v", err)
					}
					if selected != 1 || h.Focused() != trigID {
						t.Fatalf("OpSelect: selected=%d focused=%q, want 1 / %q", selected, h.Focused(), trigID)
					}

					// AXAction focus is blocked; AXAction select works without stealing focus, ignoring headers.
					h.do(func() {
						ph := (*platformHandler)(h.w)
						ph.AXAction(listID+"/"+items[4], "focus")
					})
					if h.Focused() != trigID {
						t.Fatalf("AX focus stole focus to %q", h.Focused())
					}
					h.do(func() {
						ph := (*platformHandler)(h.w)
						ph.AXAction(listID+"/"+items[0], "select")
					})
					if selected != 1 || h.Focused() != trigID {
						t.Fatalf("AX select on header: selected=%d focused=%q, want 1 / %q", selected, h.Focused(), trigID)
					}
					h.do(func() {
						ph := (*platformHandler)(h.w)
						ph.AXAction(listID+"/"+items[4], "select")
					})
					if selected != 4 || h.Focused() != trigID {
						t.Fatalf("AX select: selected=%d focused=%q, want 4 / %q", selected, h.Focused(), trigID)
					}
					if cur := findAX(presentAX(t, h), trigID); cur == nil || cur.ActiveDescendantID != listID+"/"+items[4] {
						t.Fatalf("AX select ActiveDescendantID = %+v, want %q", cur, listID+"/"+items[4])
					}

					// Closing the popup clears ActiveDescendantID cleanly with no cache leak.
					h.do(func() {
						open = false
						h.w.invalidate(v)
					})
					if cur := findAX(presentAX(t, h), trigID); cur == nil || cur.ActiveDescendantID != "" {
						t.Fatalf("closed trigger AX = %+v, want empty ActiveDescendantID", cur)
					}
					noErrors(t, h)
				})
			})
		}
	})

	t.Run("sibling-search-preedit-multiselect", func(t *testing.T) {
		inLayerListModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
			t.Helper()
			query := ""
			sel := &Selection{}
			items := makeLayerListItems(30)
			var trigRef Ref
			const searchID = "root/pop/search"
			const listID = "root/pop/opts"
			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Width(640).Height(640).
					Child(Button("trig", "Search Pick").Ref(&trigRef)).
					Child(Popover("pop").Label("Filter Picker").Trigger(&trigRef).
						OnDismiss(func(*Cx) {}).Content(
						Div().Column().Gap(6).
							Child(TextField("search", query).Placeholder("Type to filter").OnChange(func(cx *Cx, s string) {
								query = s
								cx.Notify()
							})).
							Child(List("opts", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, i int) Element {
								if i == 0 {
									return Text("Matches")
								}
								return Div().Height(28).PaddingX(8).JustifyContent(Center).Child(Text(item))
							}).withPopupMode("root/pop/search").Role(RoleListBox).RowHeight(28).MaxHeight(140).Width(220).
								SectionHeaders(func(i int) bool { return i == 0 }).
								Selection(sel).OnSelectionChange(func(cx *Cx) { cx.Notify() })),
					))
			})
			h := headless(t, v)
			h.Focus(searchID)
			h.do(func() { h.w.preeditInput("ni", 2) })

			// Clicking option row preserves sibling TextField focus and live IME composition.
			must(t, h.Click(listID+"/"+items[1]))
			if !sel.Has(items[1]) || h.Focused() != searchID {
				t.Fatalf("after click: selected=%v focused=%q, want %s / %q", sel.Has(items[1]), h.Focused(), items[1], searchID)
			}
			var composing bool
			h.do(func() { composing = h.w.composing })
			if !composing {
				t.Fatal("pointer down on popup-mode list canceled sibling IME composition")
			}

			// Multiselectable and ActiveDescendantID published on the focused sibling input.
			ax := presentAX(t, h)
			if searchAX := findAX(ax, searchID); searchAX == nil || !searchAX.Focused || searchAX.ActiveDescendantID != listID+"/"+items[1] {
				t.Fatalf("search box AX = %+v, want ActiveDescendantID=%q", searchAX, listID+"/"+items[1])
			}
			if listAX := findAX(ax, listID); listAX == nil || !listAX.Multiselectable || listAX.Focused || listAX.ActiveDescendantID != "" {
				t.Fatalf("multiselect popup list AX = %+v", listAX)
			}

			// Shift-click range selection extends range while preserving focus and IME preedit.
			must(t, h.ClickWith(listID+"/"+items[3], ModShift))
			for _, idx := range []int{1, 2, 3} {
				if !sel.Has(items[idx]) {
					t.Fatalf("shift-click missing item %d", idx)
				}
			}
			h.do(func() { composing = h.w.composing })
			if h.Focused() != searchID || !composing {
				t.Fatalf("shift-click disturbed focus/IME: focused=%q composing=%v", h.Focused(), composing)
			}
			if searchAX := findAX(presentAX(t, h), searchID); searchAX == nil || searchAX.ActiveDescendantID != listID+"/"+items[3] {
				t.Fatalf("shift-click search ActiveDescendantID = %+v, want %q", searchAX, listID+"/"+items[3])
			}

			// Clicking section header keeps focus and preedit.
			must(t, h.Click(listID+"/"+items[0]))
			h.do(func() { composing = h.w.composing })
			if h.Focused() != searchID || !composing {
				t.Fatalf("header click disturbed focus/IME: focused=%q composing=%v", h.Focused(), composing)
			}
			h.do(func() { h.w.preeditInput("", 0) })
			noErrors(t, h)
		})
	})

	t.Run("outside-unrelated-focus-clears", func(t *testing.T) {
		inLayerListModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
			t.Helper()
			items := makeLayerListItems(5)
			v := newView(func(cx *Cx) Element {
				layer := Anchored(List("opts", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
					return Text(item)
				}).withPopupMode("").Role(RoleListBox).RowHeight(28).MaxHeight(120).Width(180).Selected(0).
					OnSelect(func(*Cx, int) {}))
				layer.noBackdropDismiss = true
				return Div().ID("root").Width(640).Height(640).Column().Gap(8).
					Child(TextField("unrelated", "")).
					Child(Div().ID("trig").Focusable().Padding(4).Child(Text("Anchor")).Child(layer))
			})
			h := headless(t, v)
			h.Focus("root/unrelated")
			must(t, h.Click("root/trig/opts/"+items[1]))
			if h.Focused() != "" {
				t.Fatalf("unrelated outside focus stayed %q, want cleared", h.Focused())
			}
			noErrors(t, h)
		})
	})

	t.Run("untriggered-popover-and-modal-blocked", func(t *testing.T) {
		inLayerListModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
			t.Helper()
			items := makeLayerListItems(5)
			phase := 0 // 0: untriggered Popover, 1: untriggered Anchored in Div, 2: modal-blocked Popover
			v := newView(func(cx *Cx) Element {
				root := Div().ID("root").Width(640).Height(640).Column().Gap(8).
					Child(TextField("unrelated", ""))
				switch phase {
				case 0:
					root.Child(Popover("pop").Label("Untriggered").Content(
						List("opts", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
							return Text(item)
						}).withPopupMode("").Role(RoleListBox).RowHeight(28).MaxHeight(120).Width(180).Selected(0).
							OnSelect(func(*Cx, int) {}),
					))
				case 1:
					root.Child(Div().ID("panel").Column().
						Child(TextField("panel-field", "")).
						Child(Anchored(List("panel-opts", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
							return Text(item)
						}).withPopupMode("").Role(RoleListBox).RowHeight(28).MaxHeight(120).Width(180).Selected(0).
							OnSelect(func(*Cx, int) {}))))
				case 2:
					root.Child(Popover("bg-pop").Label("Blocked").Content(
						List("bg-opts", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
							return Text(item)
						}).withPopupMode("root/dlg/confirm").Role(RoleListBox).RowHeight(28).MaxHeight(120).Width(180).Selected(0).
							OnSelect(func(*Cx, int) {}),
					))
					root.Child(Dialog("dlg").Title("Confirm").Confirm("OK", func(*Cx) {}))
				}
				return root
			})
			h := headless(t, v)

			// 1. Unrelated sibling of an untriggered Popover receives no ActiveDescendantID,
			// and clicking the popup clears both focus and IME preedit.
			h.Focus("root/unrelated")
			h.do(func() { h.w.preeditInput("xy", 2) })
			if cur := findAX(presentAX(t, h), "root/unrelated"); cur == nil || cur.ActiveDescendantID != "" {
				t.Fatalf("unrelated field AX = %+v, want empty ActiveDescendantID", cur)
			}
			must(t, h.Click("root/pop/opts/"+items[1]))
			var composing bool
			h.do(func() { composing = h.w.composing })
			if h.Focused() != "" || composing {
				t.Fatalf("untriggered popover click: focused=%q composing=%v, want cleared/false", h.Focused(), composing)
			}

			// 2. Sibling field inside non-trigger parent container of an untriggered Anchored
			// layer neither gets ActiveDescendantID nor keeps focus/IME.
			h.do(func() {
				phase = 1
				h.w.invalidate(v)
			})
			h.Focus("root/panel/panel-field")
			h.do(func() { h.w.preeditInput("zw", 2) })
			if cur := findAX(presentAX(t, h), "root/panel/panel-field"); cur == nil || cur.ActiveDescendantID != "" {
				t.Fatalf("panel sibling AX = %+v, want empty ActiveDescendantID", cur)
			}
			must(t, h.Click("root/panel/panel-opts/"+items[1]))
			h.do(func() { composing = h.w.composing })
			if h.Focused() != "" || composing {
				t.Fatalf("anchored sibling click: focused=%q composing=%v, want cleared/false", h.Focused(), composing)
			}

			// 3. Background popup layer blocked by a modal Dialog does not forward ActiveDescendantID.
			h.do(func() {
				phase = 2
				h.w.invalidate(v)
			})
			h.Focus("root/dlg/confirm")
			if cur := findAX(presentAX(t, h), "root/dlg/confirm"); cur == nil || cur.ActiveDescendantID != "" {
				t.Fatalf("modal button got blocked popup ActiveDescendantID = %+v", cur)
			}
			noErrors(t, h)
		})
	})

	t.Run("explicit-full-owner-cross-container-and-sibling-button", func(t *testing.T) {
		inLayerListModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
			t.Helper()
			items := makeLayerListItems(6)
			selected := 1
			var trigRef Ref
			const trigID = "root/trig"
			const searchID = "root/pop/header/search"
			const clearID = "root/pop/header/clear"
			const listID = "root/pop/opts"
			ownerID := trigID
			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Width(640).Height(640).
					Child(Button("trig", "Trigger").Ref(&trigRef)).
					Child(Popover("pop").Label("Explicit Owner").Trigger(&trigRef).
						OnDismiss(func(*Cx) {}).Content(
						Div().Column().Gap(6).
							Child(Div().ID("header").Row().Gap(4).
								Child(TextField("search", "")).
								Child(Button("clear", "Clear"))).
							Child(List("opts", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
								return Div().Height(28).Child(Text(item))
							}).withPopupMode(ownerID).Role(RoleListBox).RowHeight(28).MaxHeight(140).Width(220).
								Selected(selected).OnSelect(func(cx *Cx, i int) {
								selected = i
								cx.Notify()
							})),
					))
			})
			h := headless(t, v)

			// Full ID points outside Popover scope onto root/trig.
			h.Focus(trigID)
			if ax := findAX(presentAX(t, h), trigID); ax == nil || ax.ActiveDescendantID != listID+"/"+items[1] {
				t.Fatalf("explicit root trigger AX = %+v, want ActiveDescendantID=%q", ax, listID+"/"+items[1])
			}
			must(t, h.Click(listID+"/"+items[2]))
			if selected != 2 || h.Focused() != trigID {
				t.Fatalf("click with external explicit owner: selected=%d focused=%q, want 2 / %q", selected, h.Focused(), trigID)
			}

			// Switch explicit full ID across named subcontainer "header" onto "root/pop/header/search".
			h.do(func() {
				ownerID = searchID
				h.w.invalidate(v)
			})
			h.Focus(searchID)
			if ax := findAX(presentAX(t, h), searchID); ax == nil || ax.ActiveDescendantID != listID+"/"+items[2] {
				t.Fatalf("cross-container search AX = %+v, want ActiveDescendantID=%q", ax, listID+"/"+items[2])
			}

			// Search box with live IME preedit yields focus and exits preedit when clicking sibling focusable control.
			h.do(func() { h.w.preeditInput("ni", 2) })
			must(t, h.Click(clearID))
			var composing bool
			h.do(func() { composing = h.w.composing })
			if h.Focused() != clearID || composing {
				t.Fatalf("clicking sibling button from IME preedit: focused=%q composing=%v, want %q / false", h.Focused(), composing, clearID)
			}

			// Focusing same-layer auxiliary button preserves focus on click without receiving ActiveDescendantID.
			if ax := findAX(presentAX(t, h), clearID); ax == nil || ax.ActiveDescendantID != "" {
				t.Fatalf("sibling clear button AX = %+v, want empty ActiveDescendantID", ax)
			}
			must(t, h.Click(listID+"/"+items[3]))
			if selected != 3 || h.Focused() != clearID {
				t.Fatalf("sibling button click focus loss: selected=%d focused=%q, want 3 / %q", selected, h.Focused(), clearID)
			}
			noErrors(t, h)
		})
	})

	t.Run("modal-popup-active-descendant-and-isolation", func(t *testing.T) {
		inLayerListModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
			t.Helper()
			items := makeLayerListItems(5)
			mode := 0 // 0: background only, 1: modal Dialog, 2: modal Sheet (FocusOnOpen false), 3: nested inner Dialog over outer modal
			v := newView(func(cx *Cx) Element {
				root := Div().ID("root").Width(640).Height(640).Column().Gap(8).
					Child(TextField("bg-field", "")).
					Child(Popover("bg-pop").Label("Bg").Content(
						List("bg-opts", Slice(items, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
							return Text(s)
						}).withPopupMode("root/bg-field").Role(RoleListBox).RowHeight(28).MaxHeight(100).Width(160).Selected(0).
							OnSelect(func(*Cx, int) {}),
					))
				switch mode {
				case 1:
					root.Child(Dialog("dlg").Title("Pick").Content(
						Div().Column().Gap(6).
							Child(TextField("search", "")).
							Child(List("opts", Slice(items, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
								return Text(s)
							}).withPopupMode("root/dlg/body/search").Role(RoleListBox).RowHeight(28).MaxHeight(100).Width(180).Selected(1).
								OnSelect(func(*Cx, int) {})),
					))
				case 2:
					root.Child(Sheet("sh").Edge(SheetEdgeEnd).Size(240).Modal(true).FocusOnOpen(false).
						Child(Div().Column().Gap(6).
							Child(TextField("sh-search", "")).
							Child(List("sh-opts", Slice(items, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
								return Text(s)
							}).withPopupMode("root/sh/body/sh-search").Role(RoleListBox).RowHeight(28).MaxHeight(100).Width(180).Selected(0).
								OnSelect(func(*Cx, int) {}))))
				case 3:
					root.Child(Dialog("outer").Title("Outer").Content(
						Div().Column().
							Child(List("outer-opts", Slice(items, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
								return Text(s)
							}).withPopupMode("root/outer/body/inner/confirm").Role(RoleListBox).RowHeight(28).MaxHeight(100).Width(180).Selected(1).
								OnSelect(func(*Cx, int) {})).
							Child(Dialog("inner").Title("Inner").Confirm("OK", func(*Cx) {})),
					))
				}
				return root
			})
			h := headless(t, v)

			// 0. Baseline without modal: bg-field receives background ActiveDescendantID.
			h.Focus("root/bg-field")
			if cur := findAX(presentAX(t, h), "root/bg-field"); cur == nil || cur.ActiveDescendantID != "root/bg-pop/bg-opts/"+items[0] {
				t.Fatalf("baseline bg-field AX = %+v, want ActiveDescendantID=%q", cur, "root/bg-pop/bg-opts/"+items[0])
			}

			// 1. Inside modal Dialog: sibling input receives ActiveDescendantID.
			h.do(func() {
				mode = 1
				h.w.invalidate(v)
			})
			h.Focus("root/dlg/body/search")
			if cur := findAX(presentAX(t, h), "root/dlg/body/search"); cur == nil || cur.ActiveDescendantID != "root/dlg/body/opts/"+items[1] {
				t.Fatalf("modal Dialog search AX = %+v, want ActiveDescendantID=%q", cur, "root/dlg/body/opts/"+items[1])
			}

			// 2. Return to baseline focus on bg-field, then open modal Sheet (FocusOnOpen false):
			// capture every published AX frame and verify blocked bg-field never receives background ActiveDescendantID.
			h.do(func() {
				mode = 0
				h.w.invalidate(v)
			})
			h.Focus("root/bg-field")
			if cur := findAX(presentAX(t, h), "root/bg-field"); cur == nil || cur.ActiveDescendantID != "root/bg-pop/bg-opts/"+items[0] {
				t.Fatalf("restored bg-field AX = %+v", cur)
			}
			axPlat := &axWindow{}
			h.do(func() {
				h.w.plat, h.w.surface = axPlat, &countingSurface{}
				mode = 2
				h.w.invalidate(v)
			})
			h.Settle()
			h.do(func() {
				h.w.plat, h.w.surface = nil, nil
			})
			if len(axPlat.trees) == 0 {
				t.Fatal("expected published AX trees across modal Sheet transition")
			}
			for idx, tree := range axPlat.trees {
				if cur := findAX(tree, "root/bg-field"); cur != nil && cur.ActiveDescendantID != "" {
					t.Fatalf("AX frame %d leaked blocked bg-field ActiveDescendantID: %+v", idx, cur)
				}
			}
			// Also confirm sh-search receives its own ActiveDescendantID inside modal Sheet.
			last := axPlat.trees[len(axPlat.trees)-1]
			if cur := findAX(last, "root/sh/body/sh-search"); cur == nil || !cur.Focused || cur.ActiveDescendantID != "root/sh/body/sh-opts/"+items[0] {
				t.Fatalf("modal Sheet search AX = %+v, want Focused=true ActiveDescendantID=%q", cur, "root/sh/body/sh-opts/"+items[0])
			}

			// 3. Outer modal's list cannot forward ActiveDescendantID when inner modal blocks it.
			h.do(func() {
				mode = 3
				h.w.invalidate(v)
			})
			h.Focus("root/outer/body/inner/confirm")
			if cur := findAX(presentAX(t, h), "root/outer/body/inner/confirm"); cur == nil || cur.ActiveDescendantID != "" {
				t.Fatalf("inner modal got outer modal ActiveDescendantID = %+v", cur)
			}
			noErrors(t, h)
		})
	})

	t.Run("nested-child-overlay-no-trigger-bleed", func(t *testing.T) {
		for _, explicitOwner := range []string{"", "root/trig"} {
			name := "auto-owner"
			if explicitOwner != "" {
				name = "explicit-owner"
			}
			t.Run(name, func(t *testing.T) {
				inLayerListModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
					t.Helper()
					items := makeLayerListItems(5)
					var trigRef Ref
					v := newView(func(cx *Cx) Element {
						pop2Layer := Anchored(Div().Background(cx.Theme().Surface).Border(1, cx.Theme().Border).Padding(6).
							Child(TextField("pop2-search", "")))
						pop2Layer.noBackdropDismiss = true

						pop1Layer := Anchored(Div().Background(cx.Theme().Surface).Border(1, cx.Theme().Border).Padding(6).Column().Gap(4).
							Child(List("opts1", Slice(items, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
								return Div().Height(28).Child(Text(s))
							}).withPopupMode(explicitOwner).Role(RoleListBox).RowHeight(28).MaxHeight(100).Width(180).Selected(0).
								OnSelect(func(*Cx, int) {})).
							Child(Div().ID("nested-host").Child(Text("Host")).Child(pop2Layer)))
						pop1Layer.Trigger(&trigRef)
						pop1Layer.noBackdropDismiss = true

						return Div().ID("root").Width(640).Height(640).
							Child(Div().ID("trig").Ref(&trigRef).Focusable().Padding(6).Child(Text("Trigger")).Child(pop1Layer))
					})
					h := headless(t, v)

					const pop2Search = "root/trig/nested-host/pop2-search"
					h.Focus(pop2Search)
					h.do(func() { h.w.preeditInput("ab", 2) })
					if cur := findAX(presentAX(t, h), pop2Search); cur == nil || cur.ActiveDescendantID != "" {
						t.Fatalf("nested pop2 field hijacked pop1 ActiveDescendantID: %+v", cur)
					}
					must(t, h.Click("root/trig/opts1/"+items[1]))
					var composing bool
					h.do(func() { composing = h.w.composing })
					if h.Focused() != "" || composing {
						t.Fatalf("clicking pop1 did not clear nested pop2 focus/IME: focused=%q composing=%v", h.Focused(), composing)
					}
					noErrors(t, h)
				})
			})
		}
	})

	t.Run("popup-chrome-and-empty-area-preserves-focus", func(t *testing.T) {
		inLayerListModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
			t.Helper()
			var emptyItems []string
			var trigRef Ref
			const trigID = "root/trig"
			const searchID = "root/pop/search"
			const listID = "root/pop/opts"
			ownerID := searchID
			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Width(640).Height(640).
					Child(Button("trig", "Open").Ref(&trigRef)).
					Child(Popover("pop").Label("Empty Picker").Trigger(&trigRef).
						OnDismiss(func(*Cx) {}).Content(
						Div().Column().Gap(10).
							Child(TextField("search", "")).
							Child(List("opts", Slice(emptyItems, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
								return Text(s)
							}).withPopupMode(ownerID).Role(RoleListBox).Height(80).Width(200).
								Selected(-1).OnSelect(func(*Cx, int) {})),
					))
			})
			h := headless(t, v)
			h.Advance(time.Second)

			var padPt, borderPt, gapPt, emptyListPt Point
			h.do(func() {
				f := h.w.presented
				popRect := f.window(f.byID.get("root/pop")).rect(f.byID.get("root/pop").bounds)
				searchRect := f.window(f.byID.get(searchID)).rect(f.byID.get(searchID).bounds)
				listRect := f.window(f.byID.get(listID)).rect(f.byID.get(listID).bounds)
				padPt = Point{popRect.X + 4, popRect.Y + 4}
				borderPt = Point{popRect.X + popRect.Width - 0.5, popRect.Y + popRect.Height/2}
				gapPt = Point{searchRect.X + 20, (searchRect.Y + searchRect.Height + listRect.Y) / 2}
				emptyListPt = listRect.Center()
			})

			// 1. Sibling search box focused with live IME preedit.
			h.Focus(searchID)
			h.do(func() { h.w.preeditInput("ni", 2) })
			for name, pt := range map[string]Point{
				"popover-padding": padPt,
				"popover-border":  borderPt,
				"search-list-gap": gapPt,
				"empty-list":      emptyListPt,
			} {
				h.ClickAt(pt.X, pt.Y)
				var composing bool
				h.do(func() { composing = h.w.composing })
				if h.Focused() != searchID || !composing {
					t.Fatalf("%s click disturbed search focus/IME: focused=%q composing=%v", name, h.Focused(), composing)
				}
			}
			h.do(func() { h.w.preeditInput("", 0) })

			// 2. External trigger focused also stays intact across non-list popup clicks.
			h.do(func() {
				ownerID = trigID
				h.w.invalidate(v)
			})
			h.Focus(trigID)
			for name, pt := range map[string]Point{
				"popover-padding": padPt,
				"search-list-gap": gapPt,
				"empty-list":      emptyListPt,
			} {
				h.ClickAt(pt.X, pt.Y)
				if h.Focused() != trigID {
					t.Fatalf("%s click lost trigger focus: %q", name, h.Focused())
				}
			}
			noErrors(t, h)
		})
	})
}

func TestLayerListKeyboardFocusTargetAndModalSheet(t *testing.T) {
	inLayerListModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Helper()
		items := []string{"One", "Two"}
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Width(640).Height(640).
				Child(Div().ID("custom-lb").Focusable().Role(RoleListBox).Width(120).Height(60).Child(Text("Custom"))).
				Child(Sheet("sh").Edge(SheetEdgeEnd).Size(240).Modal(true).FocusOnOpen(false).
					Child(List("sh-opts", Slice(items, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
						return Text(s)
					}).withPopupMode("root/custom-lb").Role(RoleListBox).RowHeight(30).Height(90).Selected(0).
						OnSelect(func(*Cx, int) {})))
		})
		h := headless(t, v)
		var isTarget, sheetFocusable bool
		h.do(func() {
			f := h.w.presented
			isTarget = partialKeyboardFocusTarget(f.byID.get("root/custom-lb"))
			if sh := f.byID.get("root/sh"); sh != nil {
				sheetFocusable = sh.focusable
			}
		})
		if !isTarget {
			t.Fatal("partialKeyboardFocusTarget(RoleListBox) = false, want true")
		}
		if !sheetFocusable {
			t.Fatal("modal Sheet with popup-mode list lost fallback focusable host")
		}
		noErrors(t, h)
	})
}

func TestLayerListSemanticsListBoxAndOption(t *testing.T) {
	t.Run("text-collection-and-live-binding", func(t *testing.T) {
		inLayerListModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
			t.Helper()
			badge := Value[string]{value: "new"}
			items := []string{"Alpha", "Beta"}
			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Width(400).Height(300).Child(
					Div().ID("trig").Focusable().Padding(4).Child(Text("Open")).Child(
						Anchored(
							List("opts", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, i int) Element {
								if i == 0 {
									return Div().Row().Gap(4).Child(Text(item)).Child(TextFrom(&badge))
								}
								return Text(item)
							}).withPopupMode("").Role(RoleListBox).RowHeight(30).MaxHeight(90).Width(180).Selected(0).
								OnSelect(func(*Cx, int) {}),
						),
					),
				)
			})
			h := headless(t, v)
			const listID = "root/trig/opts"
			opt0 := findAX(presentAX(t, h), listID+"/Alpha")
			if opt0 == nil || opt0.Role != string(RoleOption) || opt0.Label != "Alpha new" {
				t.Fatalf("option 0 AX = %+v, want RoleOption label 'Alpha new'", opt0)
			}
			h.do(func() { badge.Set("updated") })
			opt0Next := findAX(presentAX(t, h), listID+"/Alpha")
			if opt0Next == nil || opt0Next.Label != "Alpha updated" {
				t.Fatalf("updated option 0 AX = %+v, want label 'Alpha updated'", opt0Next)
			}
			noErrors(t, h)
		})
	})

	t.Run("option-count-virtualized-sectioned-and-inert-dynamic", func(t *testing.T) {
		inLayerListModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
			t.Helper()
			// 1. 100-item virtualized selectable RoleListBox reports Count=100 on realized RoleOptions.
			items100 := makeLayerListItems(100)
			// 2. 25-item sectioned RoleListBox (header every 5 items -> 5 headers + 20 options) excludes headers from Count=20.
			itemsSec := makeLayerListItems(25)
			// 3. Read-only inert RoleListBox dynamically mutating 5 -> 8 -> 3 preserves accurate Count incrementally.
			inertItems := makeLayerListItems(5)
			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Width(640).Height(640).Column().Gap(8).
					Child(List("virt", Slice(items100, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
						return Text(s)
					}).Role(RoleListBox).RowHeight(30).Height(120).Width(180).Selected(0).OnSelect(func(*Cx, int) {})).
					Child(List("sec", Slice(itemsSec, func(s string) string { return s }), func(_ *Cx, s string, i int) Element {
						return Text(s)
					}).Role(RoleListBox).RowHeight(30).Height(210).Width(180).SectionHeaders(func(i int) bool { return i%5 == 0 }).
						Selected(1).OnSelect(func(*Cx, int) {})).
					Child(List("inert", Slice(inertItems, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
						return Text(s)
					}).Role(RoleListBox).RowHeight(30).Height(120).Width(180))
			})
			h := headless(t, v)
			ax := presentAX(t, h)

			if opt := findAX(ax, "root/virt/"+items100[0]); opt == nil || opt.Role != string(RoleOption) ||
				opt.Count == nil || *opt.Count != 100 {
				t.Fatalf("virtualized option 0 AX = %+v, want RoleOption Count=100", opt)
			}
			if hdr := findAX(ax, "root/sec/"+itemsSec[0]); hdr == nil || hdr.Role != string(RoleHeading) ||
				hdr.Count != nil || hdr.Index != nil {
				t.Fatalf("section header AX = %+v, want RoleHeading with nil Count and Index", hdr)
			}
			if opt := findAX(ax, "root/sec/"+itemsSec[1]); opt == nil || opt.Role != string(RoleOption) ||
				opt.Count == nil || *opt.Count != 20 || opt.Index == nil || *opt.Index != 0 {
				t.Fatalf("sectioned option 1 AX = %+v, want Count=20 Index=0", opt)
			}
			if opt := findAX(ax, "root/sec/"+itemsSec[6]); opt == nil || opt.Role != string(RoleOption) ||
				opt.Count == nil || *opt.Count != 20 || opt.Index == nil || *opt.Index != 4 {
				t.Fatalf("sectioned option 6 AX = %+v, want Count=20 Index=4", opt)
			}
			for _, wantN := range []int{5, 8, 3} {
				h.do(func() {
					inertItems = makeLayerListItems(wantN)
					h.w.invalidate(v)
				})
				ax = presentAX(t, h)
				if opt := findAX(ax, "root/inert/"+inertItems[0]); opt == nil || opt.Role != string(RoleOption) ||
					opt.Count == nil || *opt.Count != wantN {
					t.Fatalf("inert RoleListBox(%d) option 0 AX = %+v, want Count=%d", wantN, opt, wantN)
				}
			}
			noErrors(t, h)
		})
	})
}

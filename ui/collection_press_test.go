package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
)

func TestCollectionRowPress(t *testing.T) {
	for _, kind := range []string{"list", "table", "tree"} {
		for _, mode := range []string{"select", "open", "select-and-open"} {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				items := []string{"alpha", "beta"}
				key := func(v string) string { return v }
				model := Slice(items, key)
				var selected, opened []string
				var onSelect, onOpen func(*Cx, int)
				var selectKey, openKey func(*Cx, string)
				if mode != "open" {
					selectKey = func(_ *Cx, k string) { selected = append(selected, k) }
					onSelect = func(cx *Cx, i int) { selectKey(cx, items[i]) }
				}
				if mode != "select" {
					openKey = func(_ *Cx, k string) { opened = append(opened, k) }
					onOpen = func(cx *Cx, i int) { openKey(cx, items[i]) }
				}
				h := headless(t, newView(func(*Cx) Element {
					switch kind {
					case "list":
						return List("items", model, func(_ *Cx, v string, _ int) Element { return Text(v) }).OnSelect(onSelect).OnActivate(onOpen)
					case "table":
						return Table("items", model, TextCol("name", "Name", key)).OnSelect(onSelect).OnActivate(onOpen)
					default:
						model := TreeOf(items, key, func(string) []string { return nil })
						return Tree("items", model, func(_ *Cx, v string) Element { return Text(v) }).OnSelect(selectKey).OnActivate(openKey)
					}
				}))
				prefix := "items/"
				if kind == "table" {
					prefix += "rows/"
				}
				row := h.Find(prefix + "beta")
				if row == nil || !slices.Contains(row.Actions, agent.OpActivate) || slices.Contains(row.Actions, agent.OpSelect) != (onSelect != nil) {
					t.Fatalf("row actions: %+v", row)
				}
				interact := hello(t, h, agent.CapInteract)
				act := func(c *agent.Client, op string) error {
					_, err := c.Act(agent.ActParams{Target: prefix + "beta", Rev: h.Rev(), Op: op})
					return err
				}
				if onOpen != nil {
					if err := act(interact, agent.OpActivate); agent.ErrorCode(err) != agent.ErrDenied || len(opened)+len(selected) != 0 {
						t.Fatalf("opening with interact: %v, callbacks %v/%v", err, opened, selected)
					}
					must(t, act(hello(t, h, agent.CapMutate), agent.OpActivate))
				} else {
					must(t, act(interact, agent.OpActivate))
				}
				h.do(func() { (*platformHandler)(h.w).AXAction(prefix+"alpha", "press") })
				want := []string{"beta", "alpha"}
				if onOpen != nil {
					if !slices.Equal(opened, want) || len(selected) != 0 {
						t.Fatalf("open: opened %v, selected %v", opened, selected)
					}
					if onSelect != nil {
						must(t, act(interact, agent.OpSelect))
						if !slices.Equal(selected, []string{"beta"}) || !slices.Equal(opened, want) {
							t.Fatalf("explicit select: opened %v, selected %v", opened, selected)
						}
					}
				} else if !slices.Equal(selected, want) || len(opened) != 0 {
					t.Fatalf("selection: selected %v, opened %v", selected, opened)
				}
				noErrors(t, h)
			})
		}
	}
}

func TestAXCollectionSelection(t *testing.T) {
	for _, kind := range []string{"list", "tree", "table", "grid", "single"} {
		t.Run(kind, func(t *testing.T) {
			items := []string{"alpha", "beta"}
			key := func(item string) string { return item }
			model := Slice(items, key)
			var selection Selection
			single := 0
			opened := -1
			open := func(_ *Cx, index int) { opened = index }
			row := func(_ *Cx, item string, _ int) Element { return Text(item) }
			h := headless(t, newView(func(*Cx) Element {
				switch kind {
				case "list":
					return List("items", model, row).Selection(&selection).OnActivate(open)
				case "tree":
					return Tree("items", TreeOf(items, key, func(string) []string { return nil }),
						func(_ *Cx, item string) Element { return Text(item) }).Selection(&selection).
						OnActivate(func(_ *Cx, item string) { opened = slices.Index(items, item) })
				case "table":
					return Table("items", model, TextCol("name", "Name", key)).Selection(&selection).OnActivate(open)
				case "grid":
					return GridView("items", model, row).Selection(&selection).OnActivate(open)
				default:
					return List("items", model, row).Selected(single).OnSelect(func(_ *Cx, i int) { single = i }).OnActivate(open)
				}
			}))
			collection := "items"
			if kind == "table" {
				collection += "/rows"
			}
			item := collection + "/beta"
			ax := findAX(presentAX(t, h), item)
			if ax == nil || !slices.Contains(ax.Actions, "select") || slices.Contains(ax.Actions, "deselect") != (kind != "single") {
				t.Fatalf("selection actions: %+v", ax)
			}
			apply := func(action string) {
				h.do(func() {
					handler := (*platformHandler)(h.w)
					handler.AXAction(item, action)
					handler.AXAction(item, action)
				})
			}
			apply("select")
			if !h.Find(item).Selected || h.w.focus != collection || opened != -1 {
				t.Fatalf("select: item %+v, focus %q, opened %d", h.Find(item), h.w.focus, opened)
			}
			apply("deselect")
			if h.Find(item).Selected != (kind == "single") || opened != -1 {
				t.Fatalf("deselect: item %+v, opened %d", h.Find(item), opened)
			}
			must(t, h.Press("enter"))
			if opened != 1 {
				t.Fatalf("Enter opened %d, want beta", opened)
			}
		})
	}
}

func TestCollectionRowMovedToHeaderRejected(t *testing.T) {
	keyFn := func(item string) string { return item }

	for _, multi := range []bool{false, true} {
		mode := "single"
		if multi {
			mode = "multi"
		}
		t.Run(mode, func(t *testing.T) {
			// Index 0 is a section header ("h0"). Initial items: ["h0", "a", "b"].
			model := NewModel(keyFn, "h0", "a", "b")
			var sel Selection
			selected := -1
			selCalls := 0
			var activated []int
			v := newView(func(*Cx) Element {
				lst := List("items", model, func(_ *Cx, item string, _ int) Element { return Text(item) }).
					SectionHeaders(func(i int) bool { return i == 0 }).
					OnActivate(func(_ *Cx, i int) { activated = append(activated, i) }).
					Height(160)
				if multi {
					lst.Selection(&sel).OnSelectionChange(func(*Cx) { selCalls++ })
				} else {
					lst.Selected(selected).OnSelect(func(_ *Cx, i int) {
						selected = i
						selCalls++
					})
				}
				return Div().ID("root").Column().Child(
					Button("outside", "Outside"),
					lst,
				)
			})
			h := headless(t, v)

			// Baseline: published header "h0" rejects Agent ops with ErrBadRequest (cf. section_header_test.go).
			c := hello(t, h, agent.CapMutate)
			rev0 := h.Rev()
			for _, op := range []string{agent.OpSelect, agent.OpDeselect, agent.OpActivate, agent.OpFocus} {
				if op == agent.OpDeselect && !multi {
					continue
				}
				_, err := c.Act(agent.ActParams{Rev: rev0, Target: "root/items/h0", Op: op})
				if agent.ErrorCode(err) != agent.ErrBadRequest {
					t.Fatalf("published header %s: err=%v, want bad_request", op, err)
				}
			}

			h.Focus("root/outside")
			if got := h.Focused(); got != "root/outside" {
				t.Fatalf("pre-focus = %q, want root/outside", got)
			}

			// Swap "h0" and "a" live before frame commit so published ordinary node "a" now sits at header index 0.
			h.do(func() {
				model.Swap(0, 1) // model now ["a", "h0", "b"]; index 0 ("a") is now a header!
				w := h.w
				session := agentSession{app: h.app, granted: Mutate, hello: true}
				act := func(op string) *agent.Error {
					_, err := session.act(w, agent.ActParams{Rev: w.semRev, Target: "root/items/a", Op: op})
					return err
				}
				for _, op := range []string{agent.OpActivate, agent.OpFocus, agent.OpSelect, agent.OpDeselect} {
					if op == agent.OpDeselect && !multi {
						continue
					}
					if err := act(op); err == nil || err.Code != agent.ErrNotFound {
						t.Fatalf("moved-to-header agent %s: err=%v, want not_found", op, err)
					}
				}
				handler := (*platformHandler)(w)
				handler.AXAction("root/items/a", "press")
				handler.AXAction("root/items/a", "select")
				if w.focus != "root/outside" {
					t.Fatalf("moved-to-header AX select stole focus: got %q, want root/outside", w.focus)
				}
				handler.AXAction("root/items/a", "focus")
				if w.focus != "root/outside" {
					t.Fatalf("moved-to-header AX focus stole focus: got %q, want root/outside", w.focus)
				}
			})
			if got := h.Focused(); got != "root/outside" {
				t.Fatalf("moved-to-header final focus = %q, want root/outside", got)
			}
			if len(activated) != 0 || selCalls != 0 || selected != -1 || len(sel.Keys()) != 0 {
				t.Fatalf("moved-to-header mutated state: activated=%v selCalls=%d selected=%d sel=%v",
					activated, selCalls, selected, sel.Keys())
			}
			noErrors(t, h)
		})
	}
}

func TestAXCollectionSelectAndFocusBlurMutatesModel(t *testing.T) {
	keyFn := func(item string) string { return item }

	for _, kind := range []string{"list-multi", "list-single", "table-multi", "table-single"} {
		for _, scenario := range []string{"remove-before", "remove-target", "clear"} {
			t.Run(kind+"/"+scenario, func(t *testing.T) {
				isTable := strings.HasPrefix(kind, "table-")
				isMulti := strings.HasSuffix(kind, "-multi")
				model := NewModel(keyFn, "alpha", "beta", "charlie")
				var sel Selection
				single := -1
				var selectedIndices []int
				num := 1.0
				blurCalls := 0
				v := newView(func(*Cx) Element {
					nf := NumberField("qty", num).OnChange(func(_ *Cx, n float64) {
						blurCalls++
						num = n
						switch scenario {
						case "remove-before":
							if model.Len() == 3 {
								model.Remove(0, 1) // "alpha" removed -> "beta" moves 1 -> 0
							}
						case "remove-target":
							if model.Len() == 3 {
								model.Remove(1, 1) // "beta" removed -> [alpha, charlie]
							}
						case "clear":
							model.Clear()
						}
					})
					var col Element
					if isTable {
						tb := Table("items", model, TextCol("name", "Name", keyFn)).Height(120)
						if isMulti {
							tb.Selection(&sel)
						} else {
							tb.Selected(single).OnSelect(func(_ *Cx, i int) {
								single = i
								selectedIndices = append(selectedIndices, i)
							})
						}
						col = tb
					} else {
						lst := List("items", model, func(_ *Cx, item string, _ int) Element { return Text(item) }).Height(120)
						if isMulti {
							lst.Selection(&sel)
						} else {
							lst.Selected(single).OnSelect(func(_ *Cx, i int) {
								single = i
								selectedIndices = append(selectedIndices, i)
							})
						}
						col = lst
					}
					return Div().ID("root").Column().Child(nf, col)
				})
				h := headless(t, v)
				collection := "root/items"
				if isTable {
					collection += "/rows"
				}
				target := collection + "/beta"

				// Focus and edit NumberField so moving focus to collection triggers blur OnChange.
				h.Focus("root/qty")
				h.Type("7")
				h.do(func() {
					(*platformHandler)(h.w).AXAction(target, "select")
				})
				if blurCalls != 1 {
					t.Fatalf("AX select blurCalls=%d, want 1", blurCalls)
				}
				switch scenario {
				case "remove-before":
					if isMulti {
						if !slices.Equal(sel.Keys(), []string{"beta"}) {
							t.Fatalf("AX select after remove-before: selection %v, want [beta]", sel.Keys())
						}
					} else if single != 0 || !slices.Equal(selectedIndices, []int{0}) {
						t.Fatalf("AX select after remove-before: single=%d calls=%v, want 0 [0]", single, selectedIndices)
					}
				case "remove-target", "clear":
					if isMulti {
						if len(sel.Keys()) != 0 {
							t.Fatalf("AX select after %s selected %v, want empty", scenario, sel.Keys())
						}
					} else if single != -1 || len(selectedIndices) != 0 {
						t.Fatalf("AX select after %s selected=%d calls=%v, want -1 []", scenario, single, selectedIndices)
					}
				}

				// Also cover AXAction "focus" (focusSemantic) triggering blur mutation.
				update(h, v, func() {
					model.Reset([]string{"alpha", "beta", "charlie"})
					sel.Clear()
					sel.anchor, sel.cursor = "", ""
					single = -1
					selectedIndices = nil
					num = 1.0
				})
				h.Focus("root/qty")
				h.Type("8")
				h.do(func() {
					(*platformHandler)(h.w).AXAction(target, "focus")
				})
				if blurCalls != 2 {
					t.Fatalf("AX focus blurCalls=%d, want 2", blurCalls)
				}
				switch scenario {
				case "remove-before":
					if isMulti {
						if !slices.Equal(sel.Keys(), []string{"beta"}) {
							t.Fatalf("AX focus after remove-before: selection %v, want [beta]", sel.Keys())
						}
					} else if single != 0 || !slices.Equal(selectedIndices, []int{0}) {
						t.Fatalf("AX focus after remove-before: single=%d calls=%v, want 0 [0]", single, selectedIndices)
					}
				case "remove-target", "clear":
					if isMulti {
						if len(sel.Keys()) != 0 {
							t.Fatalf("AX focus after %s selected %v, want empty", scenario, sel.Keys())
						}
					} else if single != -1 || len(selectedIndices) != 0 {
						t.Fatalf("AX focus after %s selected=%d calls=%v, want -1 []", scenario, single, selectedIndices)
					}
				}
				noErrors(t, h)
			})
		}
	}
}

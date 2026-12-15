package ui

import (
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
)

type discreteObservedView struct {
	Observed
	render func(*Cx) Element
}

func (v *discreteObservedView) Render(cx *Cx) Element { return v.render(cx) }

func sendDiscreteKey(w *windowRuntime, key string, mods platform.Modifiers, repeat bool) {
	w.key(platform.KeyEvent{Down: true, Key: key, Mods: mods, Repeat: repeat})
}

func sendDiscreteClick(w *windowRuntime, p Point) {
	w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.ButtonLeft, Clicks: 1})
	w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.ButtonLeft, Clicks: 1})
}

func elementCenter(t *testing.T, w *windowRuntime, id string) Point {
	t.Helper()
	n := w.presented.byID.get(id)
	if n == nil {
		t.Fatalf("missing presented node %q", id)
	}
	return Point{X: n.bounds.X + n.bounds.Width/2, Y: n.bounds.Y + n.bounds.Height/2}
}

func TestDiscreteInputTable1Controls(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Run("Tabs_arrows", func(t *testing.T) {
			selected := "a"
			v := newView(func(*Cx) Element {
				return Tabs("tabs", selected).OnSelect(func(_ *Cx, k string) { selected = k }).
					Add(Tab("a", "A"), Tab("b", "B"), Tab("c", "C"))
			})
			h := headless(t, v)
			h.Focus("tabs")
			h.do(func() {
				sendDiscreteKey(h.w, "right", 0, false)
				sendDiscreteKey(h.w, "right", 0, false)
			})
			if selected != "c" {
				t.Fatalf("tabs right+right: selected = %q, want %q", selected, "c")
			}

			update(h, v, func() { selected = "a" })
			h.Focus("tabs")
			h.do(func() {
				sendDiscreteKey(h.w, "right", 0, false)
				sendDiscreteKey(h.w, "left", 0, false)
			})
			if selected != "a" {
				t.Fatalf("tabs right+left: selected = %q, want %q", selected, "a")
			}
			noErrors(t, h)
		})

		t.Run("Tabs_clicks", func(t *testing.T) {
			selected := "a"
			v := newView(func(*Cx) Element {
				return Tabs("tabs", selected).OnSelect(func(_ *Cx, k string) { selected = k }).
					Add(Tab("a", "Same"), Tab("b", "Same"), Tab("c", "Same"))
			})
			h := headless(t, v)
			h.do(func() {
				pa := elementCenter(t, h.w, "tabs/a")
				pb := elementCenter(t, h.w, "tabs/b")
				sendDiscreteClick(h.w, pb)
				sendDiscreteClick(h.w, pa)
			})
			if selected != "a" {
				t.Fatalf("tabs click b then a: selected = %q, want %q", selected, "a")
			}
			noErrors(t, h)
		})

		t.Run("Tabs_closable_double_click_same_point", func(t *testing.T) {
			selected := "a"
			order := []string{"a", "b", "c"}
			var closed []string
			v := newView(func(*Cx) Element {
				tb := Tabs("tabs", selected).
					OnSelect(func(_ *Cx, k string) { selected = k }).
					OnClose(func(_ *Cx, k string) {
						closed = append(closed, k)
						order = slices.DeleteFunc(order, func(s string) bool { return s == k })
					})
				for _, k := range order {
					tb.Add(Tab(k, "Same").Closable(true))
				}
				return tb
			})
			h := headless(t, v)
			h.do(func() {
				// Use identical labels so closing "a" shifts "b/close" to the exact old "a/close" center.
				p := elementCenter(t, h.w, "tabs/a/close")
				sendDiscreteClick(h.w, p)
				sendDiscreteClick(h.w, p)
			})
			if want := []string{"a", "b"}; !slices.Equal(closed, want) {
				t.Fatalf("double close same point: closed = %v, want %v", closed, want)
			}
			noErrors(t, h)
		})

		t.Run("Segmented_single", func(t *testing.T) {
			selected := "a"
			v := newView(func(*Cx) Element {
				return Segmented("seg", selected).OnSelect(func(_ *Cx, k string) { selected = k }).
					Add(Segment("a", "A"), Segment("b", "B"), Segment("c", "C"))
			})
			h := headless(t, v)
			h.do(func() {
				pa := elementCenter(t, h.w, "seg/a")
				pb := elementCenter(t, h.w, "seg/b")
				sendDiscreteClick(h.w, pb)
				sendDiscreteClick(h.w, pa)
			})
			if selected != "a" || h.Focused() != "seg/a" {
				t.Fatalf("segmented click b then a: selected=%q focus=%q", selected, h.Focused())
			}

			h.Focus("seg/a")
			h.do(func() {
				sendDiscreteKey(h.w, "right", 0, false)
				sendDiscreteKey(h.w, "left", 0, false)
			})
			if selected != "a" || h.Focused() != "seg/a" {
				t.Fatalf("segmented right+left: selected=%q focus=%q", selected, h.Focused())
			}
			noErrors(t, h)
		})

		t.Run("Segmented_multi", func(t *testing.T) {
			selected := map[string]bool{}
			v := newView(func(*Cx) Element {
				var keys []string
				for _, k := range []string{"a", "b"} {
					if selected[k] {
						keys = append(keys, k)
					}
				}
				return Segmented("seg", "").SelectedKeys(keys).AllowEmpty(true).
					OnToggle(func(_ *Cx, k string, on bool) { selected[k] = on }).
					Add(Segment("a", "A"), Segment("b", "B"))
			})
			h := headless(t, v)
			h.do(func() {
				pa := elementCenter(t, h.w, "seg/a")
				sendDiscreteClick(h.w, pa)
				sendDiscreteClick(h.w, pa)
			})
			if selected["a"] {
				t.Fatal("multi-select segmented double click stayed selected")
			}
			noErrors(t, h)
		})

		t.Run("Disclosure", func(t *testing.T) {
			expanded := false
			v := newView(func(*Cx) Element {
				return Disclosure("details", "More", expanded).
					OnToggle(func(_ *Cx, on bool) { expanded = on }).
					Content(Text("Body"))
			})
			h := headless(t, v)
			h.do(func() {
				p := elementCenter(t, h.w, "details/title")
				sendDiscreteClick(h.w, p)
				sendDiscreteClick(h.w, p)
			})
			if expanded {
				t.Fatal("disclosure double click stayed expanded")
			}
			noErrors(t, h)
		})

		t.Run("RadioGroup", func(t *testing.T) {
			selected := 0
			v := newView(func(*Cx) Element {
				return RadioGroup("rg", selected).OnSelect(func(_ *Cx, v int) { selected = v }).
					Child(Radio("r0", 0).Text("Zero"), Radio("r1", 1).Text("One"))
			})
			h := headless(t, v)
			h.Focus("rg/r0")
			h.do(func() {
				sendDiscreteKey(h.w, "down", 0, false)
				sendDiscreteKey(h.w, "up", 0, false)
			})
			if selected != 0 || h.Focused() != "rg/r0" {
				t.Fatalf("radio down+up: selected=%d focus=%q", selected, h.Focused())
			}
			noErrors(t, h)
		})
	})
}

func TestDiscreteInputPatchedControlsAndClosure(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Run("Checkbox_Select_List_Slider_TextField", func(t *testing.T) {
			checked := false
			var cbCalls []bool
			sel := 0
			var selCalls []int
			listSel := 0
			var listCalls []int
			sliderVal := float32(50)
			var sliderCalls []float32
			tfText := ""
			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().Gap(4).Padding(8).Child(
					Checkbox("cb", checked).Text("Enable").OnToggle(func(_ *Cx, on bool) {
						checked = on
						cbCalls = append(cbCalls, on)
					}),
					Select("sel", []string{"Zero", "One", "Two"}, sel).OnChange(func(_ *Cx, i int) {
						sel = i
						selCalls = append(selCalls, i)
					}),
					List("list", Slice([]string{"i0", "i1", "i2"}, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
						return Text(s)
					}).Height(96).RowHeight(24).Selected(listSel).OnSelect(func(_ *Cx, i int) {
						listSel = i
						listCalls = append(listCalls, i)
					}),
					Slider("slider", sliderVal, 0, 100).Step(10).Width(200).OnChange(func(_ *Cx, x float32) {
						sliderVal = x
						sliderCalls = append(sliderCalls, x)
					}),
					TextField("tf", tfText).OnChange(func(_ *Cx, s string) { tfText = s }),
				)
			})
			h := headless(t, v)

			h.do(func() {
				p := elementCenter(t, h.w, "root/cb")
				sendDiscreteClick(h.w, p)
				sendDiscreteClick(h.w, p)
			})
			if checked || !slices.Equal(cbCalls, []bool{true, false}) {
				t.Fatalf("checkbox double click: checked=%v calls=%v", checked, cbCalls)
			}

			h.Focus("root/sel")
			h.do(func() {
				sendDiscreteKey(h.w, "down", 0, false)
				sendDiscreteKey(h.w, "down", 0, false)
			})
			if sel != 2 || !slices.Equal(selCalls, []int{1, 2}) {
				t.Fatalf("select down+down: sel=%d calls=%v", sel, selCalls)
			}

			h.Focus("root/list")
			h.do(func() {
				sendDiscreteKey(h.w, "down", 0, false)
				sendDiscreteKey(h.w, "down", 0, false)
			})
			if listSel != 2 || !slices.Equal(listCalls, []int{1, 2}) {
				t.Fatalf("list down+down: sel=%d calls=%v", listSel, listCalls)
			}

			h.Focus("root/slider")
			h.do(func() {
				sendDiscreteKey(h.w, "right", 0, false)
				sendDiscreteKey(h.w, "right", 0, false)
			})
			if sliderVal != 70 || !slices.Equal(sliderCalls, []float32{60, 70}) {
				t.Fatalf("slider right+right: val=%v calls=%v", sliderVal, sliderCalls)
			}

			h.Focus("root/tf")
			h.do(func() {
				h.w.textInput("ab")
				sendDiscreteKey(h.w, "left", 0, false)
				h.w.textInput("X")
			})
			if tfText != "aXb" {
				t.Fatalf("textfield burst edit: text=%q, want %q", tfText, "aXb")
			}
			noErrors(t, h)
		})

		t.Run("Table2_stale_closure_replaced_after_delete", func(t *testing.T) {
			rows := []string{"first", "second"}
			var clicked []string
			v := newView(func(*Cx) Element {
				col := Div().ID("col").Column().Gap(4)
				for _, key := range rows {
					name := key
					col.Child(Button("btn-"+name, name).Height(28).OnClick(func(*Cx) {
						clicked = append(clicked, name)
						rows = slices.DeleteFunc(rows, func(s string) bool { return s == name })
					}))
				}
				return col
			})
			h := headless(t, v)
			h.do(func() {
				p := elementCenter(t, h.w, "col/btn-first")
				sendDiscreteClick(h.w, p)
				// Second click at the same coordinate must hit "second" after flush removes "first",
				// and a third click hits empty space without invoking any deleted closure again.
				sendDiscreteClick(h.w, p)
				sendDiscreteClick(h.w, p)
			})
			if want := []string{"first", "second"}; !slices.Equal(clicked, want) {
				t.Fatalf("row deletion burst: clicked=%v, want %v", clicked, want)
			}
			noErrors(t, h)
		})
	})
}

func TestDiscreteInputFlushConditionsAndGuards(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Run("All_triggers_repeat_pointer_ax_drop", func(t *testing.T) {
			step := 0
			var drops []string
			var log []string
			v := newView(func(*Cx) Element {
				renderedStep := step
				col := Div().ID("root").Column().Gap(4).Padding(4)
				switch renderedStep {
				case 0:
					col.Child(
						Button("go", "Go").Height(32).OnClick(func(*Cx) { step = renderedStep + 1; log = append(log, fmt.Sprintf("go:%d", renderedStep)) }),
						Div().ID("drop").Width(100).Height(32).OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool {
							drops = append(drops, fmt.Sprintf("old:%d", renderedStep))
							return true
						}),
					)
				case 1:
					col.Child(
						Button("next", "Next").Height(32).OnClick(func(*Cx) { step = renderedStep + 1; log = append(log, fmt.Sprintf("next:%d", renderedStep)) }),
						Div().ID("drop2").Width(100).Height(32).OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool {
							drops = append(drops, fmt.Sprintf("new:%d", renderedStep))
							return true
						}),
					)
				case 2:
					col.Child(Button("done", "Done").Height(32).OnClick(func(*Cx) { step = renderedStep + 1; log = append(log, fmt.Sprintf("done:%d", renderedStep)) }))
				}
				col.OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					if e.Key == "n" {
						step = renderedStep + 1
						log = append(log, fmt.Sprintf("key:%d:%t", renderedStep, e.Repeat))
						return true
					}
					return false
				})
				return col
			})
			h := headless(t, v)

			// 1. Auto-repeat key triggers flush so it sees renderedStep==1, then AXAction
			// flushes renderedStep==2 ("root/done" exists only after repeat flush), then
			// another auto-repeat key flushes renderedStep==3. Every closure captures renderedStep.
			h.do(func() {
				sendDiscreteKey(h.w, "n", 0, false)
				sendDiscreteKey(h.w, "n", 0, true)
				(*platformHandler)(h.w).AXAction("root/done", "press")
				sendDiscreteKey(h.w, "n", 0, true)
			})
			if step != 4 || !slices.Equal(log, []string{"key:0:false", "key:1:true", "done:2", "key:3:true"}) {
				t.Fatalf("key+repeat+ax+repeat trigger chain: step=%d log=%v", step, log)
			}

			// 2. PointerDown mutating focus/dirty flushes before PointerUp activates, and
			// PointerDown right-click menu state change flushes before subsequent ExternalDragDrop.
			update(h, v, func() {
				step = 0
				log = nil
				drops = nil
			})
			h.do(func() {
				h.w.setFocus("", false)
				h.w.produceFrame(true)
			})
			h.do(func() {
				dropPt := elementCenter(t, h.w, "root/drop")
				btnPt := elementCenter(t, h.w, "root/go")
				genBeforeDown := h.w.presented.gen
				// PointerDown moves focus to "root/go" -> markDirty (non-paintOnly);
				// PointerUp at the same point must flush that focus build before OnClick runs.
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: btnPt.X, Y: btnPt.Y, Button: platform.ButtonLeft, Clicks: 1})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: btnPt.X, Y: btnPt.Y, Button: platform.ButtonLeft, Clicks: 1})
				if h.w.presented.gen != genBeforeDown+1 {
					t.Fatalf("PointerDown focus markDirty did not flush before PointerUp: gen %d -> %d", genBeforeDown, h.w.presented.gen)
				}
				// ExternalDragDrop on old drop coordinates must flush first and deliver to root/drop2.
				h.w.externalDragDrop(dropPt, DataFormatText, DropCopy, TextPackage("hi"))
			})
			if step != 1 || !slices.Equal(drops, []string{"new:1"}) {
				t.Fatalf("pointer+drop flush: step=%d drops=%v", step, drops)
			}

			// 3. AXSetValue flushes prior state so target rendered by prior discrete event is visible.
			sliderVal := float32(10)
			tfVal := ""
			hasTargets := false
			vf := newView(func(*Cx) Element {
				col := Div().ID("root").Column().Child(
					Button("open", "Open").OnClick(func(*Cx) { hasTargets = true }),
				)
				if hasTargets {
					col.Child(
						Slider("slider", sliderVal, 0, 100).Width(120).OnChange(func(_ *Cx, x float32) { sliderVal = x }),
						TextField("tf", tfVal).OnChange(func(_ *Cx, s string) { tfVal = s }),
					)
				}
				return col
			})
			hf := headless(t, vf)
			hf.do(func() {
				sendDiscreteClick(hf.w, elementCenter(t, hf.w, "root/open"))
				(*platformHandler)(hf.w).AXSetValue("root/slider", "75")
				(*platformHandler)(hf.w).AXAction("root/tf", "focus")
				(*platformHandler)(hf.w).AXSetValue("root/tf", "updated")
			})
			if sliderVal != 75 || tfVal != "updated" {
				t.Fatalf("AXSetValue after click flush: sliderVal=%v tfVal=%q", sliderVal, tfVal)
			}
			noErrors(t, h)
			noErrors(t, hf)
		})

		t.Run("Skip_conditions_and_guards", func(t *testing.T) {
			count := 0
			var hoverColor bool
			v := newView(func(*Cx) Element {
				bg := RGB(0x222222)
				if hoverColor {
					bg = RGB(0x444444)
				}
				return Div().ID("root").Column().Gap(4).Padding(4).Child(
					Button("btn", fmt.Sprintf("Count %d", count)).Transition(0).Background(bg).
						HoverStyle(func(s *Style) { s.Background(RGB(0x555555)) }).
						OnClick(func(*Cx) { count++ }),
					Button("noop", "Noop").Transition(0).OnClick(func(*Cx) {}),
					Div().ID("paintOnly").Width(40).Height(20).Transition(0).HoverStyle(func(s *Style) { s.Background(RGB(0x777777)) }),
				)
			})
			h := headless(t, v)

			// 1. KeyUp, PointerMove, Scroll, Text, Preedit, DragExternalAt must neither flush nor arm pending flag.
			h.do(func() {
				w := h.w
				btnPt := elementCenter(t, w, "root/btn")
				paintPt := elementCenter(t, w, "root/paintOnly")
				// First click on focused btn mutates state -> discreteInputPending=true.
				w.setFocus("root/btn", true)
				sendDiscreteClick(w, btnPt)
				genAfterClick := w.presented.gen

				// Non-discrete events must NOT flush the pending click!
				w.key(platform.KeyEvent{Down: false, Key: "right"})
				w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: paintPt.X, Y: paintPt.Y})
				w.scrollEvent(platform.ScrollEvent{X: paintPt.X, Y: paintPt.Y, DY: 5})
				w.textInput("abc")
				w.preeditInput("", 0)
				w.externalDragMove(paintPt, DataFormatText, DropCopy)
				if w.presented.gen != genAfterClick {
					t.Fatalf("non-discrete events unexpectedly flushed: gen %d -> %d", genAfterClick, w.presented.gen)
				}
				w.externalDragLeave()

				// Now send discrete key press -> SHOULD flush the pending click!
				sendDiscreteKey(w, "a", 0, false)
				if w.presented.gen != genAfterClick+1 {
					t.Fatalf("discrete key after non-discrete events did not flush: gen %d -> %d", genAfterClick, w.presented.gen)
				}
			})

			// 2. Paint-only dirty state must NOT flush on discrete event.
			h.do(func() {
				w := h.w
				w.setFocus("root/btn", false)
				w.produceFrame(true)
				w.discreteInputPending = false
				btnPt := elementCenter(t, w, "root/btn")
				genBefore := w.presented.gen
				// Button press when already focused only marks paintOnly (pressed highlight).
				w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: btnPt.X, Y: btnPt.Y, Button: platform.ButtonLeft, Clicks: 1})
				if !w.needsFrame || !w.paintOnly {
					t.Fatalf("expected paintOnly after PointerDown on focused button: focus=%q needsFrame=%v paintOnly=%v", w.focus, w.needsFrame, w.paintOnly)
				}
				w.discreteInputPending = true // even if armed, paintOnly suppresses flush
				w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: btnPt.X, Y: btnPt.Y, Button: platform.ButtonLeft, Clicks: 1})
				if w.presented.gen != genBefore {
					t.Fatalf("paintOnly state unexpectedly flushed: gen %d -> %d", genBefore, w.presented.gen)
				}
			})

			// 3. Anim-only dirty state must NOT flush on discrete event.
			h.do(func() {
				w := h.w
				genBefore := w.presented.gen
				w.needsFrame = true
				w.paintOnly = false
				w.animOnly = true
				w.discreteInputPending = true
				sendDiscreteKey(w, "b", 0, false)
				if w.presented.gen != genBefore {
					t.Fatalf("animOnly state unexpectedly flushed: gen %d -> %d", genBefore, w.presented.gen)
				}
				w.animOnly = false
				w.needsFrame = false
				w.discreteInputPending = false
			})

			// 4. Observed / no-op click must NOT flush nor trigger flush after a continuous hover repaint.
			h.do(func() {
				w := h.w
				noopPt := elementCenter(t, w, "root/noop")
				paintPt := elementCenter(t, w, "root/paintOnly")
				w.setFocus("root/noop", true)
				h.w.markPaintState("root/noop")
				_ = noopPt
				_ = paintPt
			})
			h.do(func() {
				w := h.w
				noopPt := elementCenter(t, w, "root/noop")
				paintPt := elementCenter(t, w, "root/paintOnly")
				genBefore := w.presented.gen
				sendDiscreteClick(w, noopPt) // leaves no pending invalidation
				// A move triggering full repaint after a no-op discrete input must not flush.
				w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: paintPt.X, Y: paintPt.Y})
				w.repaint = true
				w.needsFrame = true
				w.paintOnly = false
				w.animOnly = false
				sendDiscreteKey(w, "x", 0, false)
				if w.presented.gen != genBefore {
					t.Fatalf("no-op discrete event + hover repaint unexpectedly flushed: gen %d -> %d", genBefore, w.presented.gen)
				}
			})

			// 5. Guards: composing, producingFrame, frozenTrayPanel, closed.
			h.do(func() {
				w := h.w
				genBefore := w.presented.gen
				w.markDirty()
				w.discreteInputPending = true

				w.composing = true
				sendDiscreteKey(w, "c", 0, false)
				if w.presented.gen != genBefore {
					t.Fatalf("composing guard failed: gen %d -> %d", genBefore, w.presented.gen)
				}
				w.composing = false

				w.producingFrame = true
				sendDiscreteKey(w, "c", 0, false)
				if w.presented.gen != genBefore {
					t.Fatalf("producingFrame guard failed: gen %d -> %d", genBefore, w.presented.gen)
				}
				w.producingFrame = false

				savedTray := w.trayPanel
				savedHidden := w.hidden
				w.trayPanel = &trayPanel{}
				w.hidden = true
				sendDiscreteKey(w, "c", 0, false)
				if w.presented.gen != genBefore {
					t.Fatalf("frozenTrayPanel guard failed: gen %d -> %d", genBefore, w.presented.gen)
				}
				w.trayPanel = savedTray
				w.hidden = savedHidden

				w.closed = true
				sendDiscreteKey(w, "c", 0, false)
				if w.presented.gen != genBefore {
					t.Fatalf("closed guard failed: gen %d -> %d", genBefore, w.presented.gen)
				}
				w.closed = false

				// With all guards cleared, the retained discreteInputPending flushes now.
				sendDiscreteKey(w, "c", 0, false)
				if w.presented.gen != genBefore+1 {
					t.Fatalf("expected flush after guards cleared: gen %d -> %d", genBefore, w.presented.gen)
				}
			})
			noErrors(t, h)
		})

		t.Run("Observed_rejected_mutation_and_Derived_flush", func(t *testing.T) {
			// AMBI_VERIFY_NOTIFY=1 forces markDirty() in afterHandler for Observed views,
			// which contradicts the clean-window assertions under rejected/cutoff updates.
			t.Setenv("AMBI_VERIFY_NOTIFY", "")
			var rejectVal Value[int]
			var source Value[int]
			delta := 10
			tens := Derive(func(cx ReadContext) int {
				return source.Get(cx) / 10
			})
			observedReads := 0
			v := &discreteObservedView{render: func(cx *Cx) Element {
				observedReads++
				_ = rejectVal.Get(cx)
				return Div().ID("root").Column().Child(
					Button("reject", "Reject").OnClick(func(*Cx) {
						rejectVal.Set(rejectVal.value) // same value: cutoff
					}),
					Text(fmt.Sprintf("tens=%d", tens.Get(cx))).ID("label"),
					Button("bump", "Bump").OnClick(func(*Cx) {
						source.Set(source.value + delta)
					}),
				)
			}}
			h := headless(t, v)

			// 1. Observed view rejecting mutation does not mark dirty and does not flush.
			h.do(func() {
				h.w.setFocus("root/reject", false)
				h.w.produceFrame(true)
			})
			h.do(func() {
				genBefore := h.w.presented.gen
				readsBefore := observedReads
				p := elementCenter(t, h.w, "root/reject")
				sendDiscreteClick(h.w, p)
				sendDiscreteClick(h.w, p)
				if h.w.presented.gen != genBefore || observedReads != readsBefore {
					t.Fatalf("observed rejected mutation triggered flush: gen %d->%d reads %d->%d",
						genBefore, h.w.presented.gen, readsBefore, observedReads)
				}
			})

			// 2. Derived queued without needsFrame flushes before the next discrete event.
			h.do(func() {
				h.w.setFocus("root/bump", true)
				h.w.produceFrame(true)
			})
			h.do(func() {
				genBefore := h.w.presented.gen
				sendDiscreteKey(h.w, "enter", 0, false)
				if h.w.needsFrame || !h.w.app.values.hasPendingDerived() {
					t.Fatalf("expected derived pending without needsFrame: needsFrame=%v pendingDerived=%v",
						h.w.needsFrame, h.w.app.values.hasPendingDerived())
				}
				// Next discrete key must trigger stabilizeDerived + build + commit!
				sendDiscreteKey(h.w, "down", 0, false)
				if h.w.presented.gen != genBefore+1 {
					t.Fatalf("derived flush did not commit: gen %d -> %d", genBefore, h.w.presented.gen)
				}
				if got := h.w.presented.sem.Find("root/label").Label; got != "tens=1" {
					t.Fatalf("label after derived flush = %q, want %q", got, "tens=1")
				}
			})

			// 3. Derived cutoff triggered by a discrete event must clear discreteInputPending cleanly.
			h.do(func() {
				h.w.setFocus("root/bump", true)
				h.w.produceFrame(true)
			})
			h.do(func() {
				delta = 5 // 10 -> 15, tens stays 1 (cutoff)
				genBefore := h.w.presented.gen
				sendDiscreteKey(h.w, "enter", 0, false)
				if h.w.needsFrame || !h.w.app.values.hasPendingDerived() {
					t.Fatalf("expected pending derived without needsFrame after cutoff key: needsFrame=%v pendingDerived=%v",
						h.w.needsFrame, h.w.app.values.hasPendingDerived())
				}
				sendDiscreteKey(h.w, "f12", 0, false)
				if h.w.presented.gen != genBefore || h.w.needsFrame {
					t.Fatalf("cutoff derived triggered frame/dirty: gen %d -> %d needsFrame=%v", genBefore, h.w.presented.gen, h.w.needsFrame)
				}
				if h.w.discreteInputPending {
					t.Fatal("cutoff derived left discreteInputPending set")
				}
			})
			noErrors(t, h)
		})
	})
}

func TestDiscreteInputFlushSkipsSubmitKeepsVisualStaleAndResubmits(t *testing.T) {
	// AMBI_VERIFY_NOTIFY=1 reruns Render for idempotency/reuse checks, inflating exact viewRenders counts.
	t.Setenv("AMBI_VERIFY_NOTIFY", "")
	count := 0
	viewRenders := 0
	v := newView(func(*Cx) Element {
		viewRenders++
		return Div().ID("root").Column().Child(
			Text(fmt.Sprintf("count=%d", count)).ID("label"),
			Button("inc", "Inc").Width(80).Height(30).OnClick(func(*Cx) { count++ }),
			Div().ID("blank").Width(80).Height(30),
		)
	})
	h := headless(t, v)
	h.do(func() {
		w, probe := h.w, &occlusionFrameProbe{}
		w.plat, w.surface = probe, probe
		inline := w.app.executor
		defer func() {
			w.app.executor = inline
			w.stopOcclusionRetries()
			w.plat, w.surface = nil, nil
		}()

		var submissions []renderSubmission
		w.app.executor = observingExecutor(func(s renderSubmission, timing *gpu.RenderTiming) renderReceipt {
			submissions = append(submissions, s)
			return inline.(inlineRenderExecutor).render(s, timing)
		})

		// First produce and present initial frame cleanly.
		w.invalidate(v)
		w.produceFrame(true)
		if len(submissions) != 1 || w.visualStale {
			t.Fatalf("initial present: submits=%d stale=%v", len(submissions), w.visualStale)
		}
		// Case 1: Discrete action mutates count 0->1, followed by an unbound discrete key
		// (F12) in the same frame: F12 triggers flush of count=1 without creating a second dirty state.
		btnPt := elementCenter(t, w, "root/inc")
		w.setFocus("root/inc", false)
		w.produceFrame(true)
		submissions = nil
		initialGen := w.presented.gen
		initialRenders := viewRenders
		sendDiscreteClick(w, btnPt) // count -> 1, needsFrame = true
		if len(submissions) != 0 {
			t.Fatalf("after click 1 before flush: submits=%d", len(submissions))
		}
		// Unbound F12 triggers flush of count=1 while adding no new dirty frame request.
		sendDiscreteKey(w, "f12", 0, false)

		if len(submissions) != 0 {
			t.Fatalf("flush unexpectedly called executor.submit: got %d, want 0", len(submissions))
		}
		if !w.visualStale || w.presented.gen != initialGen+1 || w.needsFrame {
			t.Fatalf("after flush: visualStale=%v gen=%d (want %d) needsFrame=%v",
				w.visualStale, w.presented.gen, initialGen+1, w.needsFrame)
		}
		if got := w.presented.sem.Find("root/label").Label; got != "count=1" {
			t.Fatalf("flushed label = %q, want count=1", got)
		}

		// Next Frame() callback sees visualStale && !needsFrame -> resubmits without rebuilding!
		rendersBeforeFrame := viewRenders
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		if len(submissions) != 1 || w.visualStale || w.visualGen != initialGen+1 || viewRenders != rendersBeforeFrame {
			t.Fatalf("next frame resubmit: submits=%d stale=%v visualGen=%d renders=%d->%d",
				len(submissions), w.visualStale, w.visualGen, rendersBeforeFrame, viewRenders)
		}
		if viewRenders != initialRenders+1 {
			t.Fatalf("total view renders = %d, want %d", viewRenders, initialRenders+1)
		}
	})
	noErrors(t, h)
}

type discreteHostWindow struct {
	blockingPresentWindow
	specs  []platform.HostSpec
	begins int
}

func (*discreteHostWindow) SupportsHost(kind platform.HostKind) bool {
	return kind == platform.HostWebView
}

func (p *discreteHostWindow) SyncHosts(specs []platform.HostSpec) {
	p.specs = slices.Clone(specs)
}

func (p *discreteHostWindow) BeginHostFrame(specs []platform.HostSpec) func(bool) {
	p.begins++
	captured := slices.Clone(specs)
	return func(presented bool) {
		if presented {
			p.specs = captured // Win32 applies the captured layout on success.
		}
	}
}

func TestDiscreteInputFlushSupersedesInFlightHostFrame(t *testing.T) {
	app := newApp(nil, testFonts(t))
	defer app.shutdown()
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	surf := newGatedSurface(gate)
	backend := newFakeScriptedBackend()
	backend.surfaces[1] = surf
	exec := newThreadedRenderExecutor(app, backend)
	app.executor = exec
	show := true
	w := app.openHeadless(WindowOptions{}, newView(func(*Cx) Element {
		root := Div().ID("root").Column().Child(Button("remove", "Remove").OnClick(func(*Cx) { show = false }))
		if show {
			root.Child(WebView("web").Size(100))
		}
		return root
	}))
	p := &discreteHostWindow{}
	p.target.WaylandSurface = 1
	w.plat = p
	exec.registerWindow(w, p.target)
	w.setFocus("root/remove", false)
	w.produceFrame(true)
	select {
	case <-surf.enterRender:
	case <-time.After(2 * time.Second):
		t.Fatal("first frame did not reach the render thread")
	}
	first := w.presented.gen
	if len(p.specs) != 1 || p.specs[0].Mode != platform.HostLive || p.specs[0].Clip.Empty() {
		t.Fatalf("initial host specs = %+v", p.specs)
	}

	sendDiscreteKey(w, "enter", 0, false)
	sendDiscreteKey(w, "f12", 0, false)
	if w.presented.gen != first+1 || p.begins != 1 || len(p.specs) != 1 || p.specs[0].Mode != platform.HostHidden || !p.specs[0].Clip.Empty() {
		t.Fatalf("logical flush: gen=%d begins=%d specs=%+v", w.presented.gen, p.begins, p.specs)
	}
	hidden := p.specs[0]
	w.awaitingRecoveryPresent = true
	release()
	waitForCond(t, "first frame receipt", 2*time.Second, func() bool {
		exec.drainReceipts()
		return w.lastReceiptGen == first
	})
	if len(p.specs) != 1 || p.specs[0] != hidden || w.hostFrames[0].end != nil || w.hostFrames[1].end != nil {
		t.Fatalf("stale host completion: specs=%+v, want %+v", p.specs, hidden)
	}
	if !slices.Equal(p.completed, []bool{true}) || w.awaitingRecoveryPresent || !w.visualStale {
		t.Fatalf("present=%v awaiting recovery=%v visual stale=%v", p.completed, w.awaitingRecoveryPresent, w.visualStale)
	}
}

func discreteScrollBox() *DivElement {
	return Div().ID("sc").Column().Width(160).Height(80).Shrink(0).OverflowYScroll().Child(
		Div().ID("inner").Height(240).Shrink(0),
	)
}

func TestDiscreteInputP1Regressions(t *testing.T) {
	t.Run("Scroll_or_background_dirty_not_armed_by_noop_key", func(t *testing.T) {
		var src Value[int]
		src.Set(10)
		tens := Derive(func(cx ReadContext) int { return src.Get(cx) / 10 })
		v := &discreteObservedView{render: func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				discreteScrollBox(),
				Text(fmt.Sprintf("tens=%d", tens.Get(cx))).ID("label"),
			)
		}}
		h := headless(t, v)
		h.do(func() {
			w := h.w
			scPt := elementCenter(t, w, "root/sc")
			genBefore := w.presented.gen
			w.scrollEvent(platform.ScrollEvent{X: scPt.X, Y: scPt.Y, DY: 20})
			if !w.needsFrame || w.paintOnly || w.animOnly || w.discreteInputPending {
				t.Fatalf("expected non-paintOnly/non-animOnly scroll dirty without discretePending: needs=%v paintOnly=%v animOnly=%v pending=%v",
					w.needsFrame, w.paintOnly, w.animOnly, w.discreteInputPending)
			}
			sendDiscreteKey(w, "f12", 0, false)
			if w.presented.gen != genBefore || w.discreteInputPending {
				t.Fatalf("noop key armed or flushed scroll dirty: gen %d->%d pending=%v", genBefore, w.presented.gen, w.discreteInputPending)
			}
			sendDiscreteKey(w, "enter", 0, false)
			if w.presented.gen != genBefore || w.discreteInputPending {
				t.Fatalf("second discrete key flushed scroll dirty: gen %d->%d pending=%v", genBefore, w.presented.gen, w.discreteInputPending)
			}
		})
		h.do(func() {
			w := h.w
			genBefore := w.presented.gen
			src.Set(25) // background derived enqueue without discrete event
			if !w.app.values.hasPendingDerived() || w.discreteInputPending {
				t.Fatalf("expected pending derived without discretePending: pending=%v discrete=%v", w.app.values.hasPendingDerived(), w.discreteInputPending)
			}
			sendDiscreteKey(w, "f12", 0, false)
			if w.presented.gen != genBefore || w.discreteInputPending {
				t.Fatalf("noop key armed or flushed background derived: gen %d->%d pending=%v", genBefore, w.presented.gen, w.discreteInputPending)
			}
			sendDiscreteKey(w, "enter", 0, false)
			if w.presented.gen != genBefore || w.discreteInputPending {
				t.Fatalf("second discrete key flushed background derived: gen %d->%d pending=%v", genBefore, w.presented.gen, w.discreteInputPending)
			}
		})
		noErrors(t, h)
	})

	t.Run("Normal_Frame_clears_discreteInputPending_after_derived_cutoff", func(t *testing.T) {
		// AMBI_VERIFY_NOTIFY=1 forces markDirty() in afterHandler for Observed views,
		// breaking the needsFrame=false invariant on derived-only updates.
		t.Setenv("AMBI_VERIFY_NOTIFY", "")
		var src Value[int]
		src.Set(10)
		tens := Derive(func(cx ReadContext) int { return src.Get(cx) / 10 })
		v := &discreteObservedView{render: func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				discreteScrollBox(),
				Text(fmt.Sprintf("tens=%d", tens.Get(cx))).ID("label"),
				Button("bump", "Bump").OnClick(func(*Cx) { src.Set(15) }),
			)
		}}
		h := headless(t, v)
		h.Focus("root/bump")
		h.do(func() {
			w, probe := h.w, &occlusionFrameProbe{}
			w.plat, w.surface = probe, probe
			defer func() {
				w.stopOcclusionRetries()
				w.plat, w.surface, w.needsFrame = nil, nil, false
			}()
			w.invalidate(v)
			w.produceFrame(true)
			genBefore := w.presented.gen

			sendDiscreteKey(w, "enter", 0, false)
			if w.needsFrame || !w.app.values.hasPendingDerived() || !w.discreteInputPending {
				t.Fatalf("expected derived-only discretePending: needs=%v derived=%v pending=%v",
					w.needsFrame, w.app.values.hasPendingDerived(), w.discreteInputPending)
			}
			// Normal Frame stabilizes the cutoff Derived and takes the !needsFrame path.
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if w.presented.gen != genBefore || w.needsFrame || w.app.values.hasPendingDerived() || w.discreteInputPending {
				t.Fatalf("normal Frame did not cleanly settle derived cutoff: gen %d->%d needs=%v derived=%v pending=%v",
					genBefore, w.presented.gen, w.needsFrame, w.app.values.hasPendingDerived(), w.discreteInputPending)
			}
			// Subsequent scroll dirty + noop key must not resurrect a flushed frame.
			scPt := elementCenter(t, w, "root/sc")
			w.scrollEvent(platform.ScrollEvent{X: scPt.X, Y: scPt.Y, DY: 20})
			if !w.needsFrame {
				t.Fatal("expected scrollEvent to dirty frame")
			}
			sendDiscreteKey(w, "f12", 0, false)
			if w.presented.gen != genBefore || w.discreteInputPending {
				t.Fatalf("residual discretePending flushed scroll frame: gen %d->%d pending=%v",
					genBefore, w.presented.gen, w.discreteInputPending)
			}
		})
		noErrors(t, h)
	})

	t.Run("Derived_cutoff_preserves_paintOnly_and_animOnly", func(t *testing.T) {
		// AMBI_VERIFY_NOTIFY=1 forces markDirty() in afterHandler for Observed views,
		// preventing subsequent pointer hover from keeping paintOnly=true.
		t.Setenv("AMBI_VERIFY_NOTIFY", "")
		var src Value[int]
		src.Set(10)
		nextVal := 15
		tens := Derive(func(cx ReadContext) int { return src.Get(cx) / 10 })
		v := &discreteObservedView{render: func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Div().ID("hoverBox").Width(80).Height(30).Transition(0).HoverStyle(func(s *Style) { s.Background(RGB(0x555555)) }),
				Text(fmt.Sprintf("tens=%d", tens.Get(cx))).ID("label"),
				Button("bump", "Bump").OnClick(func(*Cx) { src.Set(nextVal) }),
			)
		}}
		h := headless(t, v)
		h.Focus("root/bump")
		h.do(func() {
			w := h.w
			hoverPt := elementCenter(t, w, "root/hoverBox")
			genBefore := w.presented.gen

			// 1. Discrete event queues cutoff Derived, then pointer hover marks paintOnly.
			sendDiscreteKey(w, "enter", 0, false)
			w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: hoverPt.X, Y: hoverPt.Y})
			if !w.needsFrame || !w.paintOnly || !w.app.values.hasPendingDerived() || !w.discreteInputPending {
				t.Fatalf("precondition failed: needs=%v paintOnly=%v derived=%v pending=%v",
					w.needsFrame, w.paintOnly, w.app.values.hasPendingDerived(), w.discreteInputPending)
			}
			sendDiscreteKey(w, "f12", 0, false)
			if w.presented.gen != genBefore || w.app.values.hasPendingDerived() || !w.needsFrame || !w.paintOnly || w.discreteInputPending {
				t.Fatalf("derived cutoff consumed paintOnly frame: gen %d->%d derived=%v needs=%v paintOnly=%v pending=%v",
					genBefore, w.presented.gen, w.app.values.hasPendingDerived(), w.needsFrame, w.paintOnly, w.discreteInputPending)
			}
			w.produceFrame(true)
			if w.presented.gen != genBefore+1 || !w.presented.repainted {
				t.Fatalf("expected subsequent paintOnly frame repaint: gen %d->%d repainted=%v",
					genBefore, w.presented.gen, w.presented.repainted)
			}

			// 2. Derived cutoff must not eat animOnly frame either.
			nextVal = 18
			genBefore = w.presented.gen
			sendDiscreteKey(w, "enter", 0, false)
			w.needsFrame = true
			w.paintOnly = false
			w.animOnly = true
			sendDiscreteKey(w, "f12", 0, false)
			if w.presented.gen != genBefore || w.app.values.hasPendingDerived() || !w.needsFrame || !w.animOnly || w.discreteInputPending {
				t.Fatalf("derived cutoff consumed animOnly frame: gen %d->%d derived=%v needs=%v animOnly=%v pending=%v",
					genBefore, w.presented.gen, w.app.values.hasPendingDerived(), w.needsFrame, w.animOnly, w.discreteInputPending)
			}
			w.animOnly = false
			w.needsFrame = false
		})
		noErrors(t, h)
	})

	t.Run("Flush_error_closing_window_aborts_key_dispatch", func(t *testing.T) {
		step := 0
		keyAfterClose := false
		v := newView(func(*Cx) Element {
			col := Div().ID("root").Column().OnKeyDown(func(*Cx, KeyEvent) bool {
				keyAfterClose = true
				return true
			})
			switch step {
			case 0:
				return col.Child(Button("bad", "Bad").OnClick(func(*Cx) { step = 1 }))
			default:
				// Duplicate element ID makes buildFrame fail deterministically.
				return col.Child(Div().ID("dup"), Div().ID("dup"))
			}
		})
		h := headless(t, v)
		var appErrs []error
		h.app.OnError(func(err error) {
			appErrs = append(appErrs, err)
			h.Window().Close()
		})
		h.do(func() {
			sendDiscreteClick(h.w, elementCenter(t, h.w, "root/bad"))
			if handled := h.w.key(platform.KeyEvent{Down: true, Key: "x"}); handled {
				t.Fatal("key after flush-induced window close returned handled=true")
			}
		})
		if len(appErrs) == 0 || !h.w.closed || keyAfterClose {
			t.Fatalf("expected flush build error to close window and abort key dispatch: errs=%v closed=%v keyAfterClose=%v",
				appErrs, h.w.closed, keyAfterClose)
		}
	})

	t.Run("Failed_build_after_flush_requests_visual_resubmit", func(t *testing.T) {
		step := 0
		v := newView(func(*Cx) Element {
			col := Div().ID("root").Column().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
				if e.Key == "x" {
					step = 2
					return true
				}
				return false
			})
			if step == 2 {
				return col.Child(Div().ID("dup"), Div().ID("dup"))
			}
			return col.Child(
				Button("okbtn", fmt.Sprintf("step=%d", step)).OnClick(func(*Cx) { step = 1 }),
			)
		})
		h := headless(t, v)
		var appErrs []error
		h.app.OnError(func(err error) { appErrs = append(appErrs, err) })
		h.do(func() {
			w, probe := h.w, &occlusionFrameProbe{}
			w.plat, w.surface = probe, probe
			inline := w.app.executor
			defer func() {
				w.app.executor = inline
				w.stopOcclusionRetries()
				w.plat, w.surface, w.needsFrame = nil, nil, false
			}()
			var submissions []renderSubmission
			w.app.executor = observingExecutor(func(s renderSubmission, timing *gpu.RenderTiming) renderReceipt {
				submissions = append(submissions, s)
				return inline.(inlineRenderExecutor).render(s, timing)
			})
			w.invalidate(v)
			w.produceFrame(true)
			w.setFocus("root/okbtn", false)
			w.produceFrame(true)
			submissions = nil

			// 1. Click sets step=1; key "x" flushes step=1 (visualStale=true) and marks step=2 dirty.
			sendDiscreteClick(w, elementCenter(t, w, "root/okbtn"))
			sendDiscreteKey(w, "x", 0, false)
			flushedGen := w.presented.gen
			if len(submissions) != 0 || !w.visualStale || !w.needsFrame {
				t.Fatalf("after flush+dirty: submits=%d stale=%v needs=%v", len(submissions), w.visualStale, w.needsFrame)
			}

			// 2. Normal Frame builds step=2 and fails; must still request follow-up resubmit of step=1.
			reqBefore := probe.requests
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if len(appErrs) != 1 || w.needsFrame || !w.visualStale || !w.ownFrameAsked || probe.requests <= reqBefore {
				t.Fatalf("failed build after flush lost resubmit request: errs=%v needs=%v stale=%v ownFrame=%v req=%d->%d",
					appErrs, w.needsFrame, w.visualStale, w.ownFrameAsked, reqBefore, probe.requests)
			}

			// 3. Follow-up Frame resubmits the already-committed step=1 frame cleanly.
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if len(submissions) != 1 || w.visualStale || w.visualGen != flushedGen {
				t.Fatalf("resubmit after failed build failed: submits=%d stale=%v visualGen=%d (want %d)",
					len(submissions), w.visualStale, w.visualGen, flushedGen)
			}
		})
	})

	t.Run("Failed_Frame_clears_discretePending_before_scroll_and_noop_key", func(t *testing.T) {
		makeFail := false
		v := newView(func(*Cx) Element {
			col := Div().ID("root").Column().Child(discreteScrollBox())
			if makeFail {
				return col.Child(Div().ID("dup"), Div().ID("dup"))
			}
			return col.Child(Button("fail", "Fail").OnClick(func(*Cx) { makeFail = true }))
		})
		h := headless(t, v)
		var appErrs []error
		h.app.OnError(func(err error) { appErrs = append(appErrs, err) })
		h.do(func() {
			w := h.w

			// Discrete click marks frame dirty with makeFail=true -> discreteInputPending=true.
			sendDiscreteClick(w, elementCenter(t, w, "root/fail"))
			if !w.needsFrame || !w.discreteInputPending {
				t.Fatalf("precondition failed: needsFrame=%v discretePending=%v", w.needsFrame, w.discreteInputPending)
			}
			genBeforeFail := w.presented.gen

			// Normal Frame consumes needsFrame and fails during buildFrame (before commit).
			// discreteInputPending must NOT leak past this consumed build attempt.
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if len(appErrs) != 1 || w.needsFrame || w.discreteInputPending || w.presented.gen != genBeforeFail {
				t.Fatalf("after failed build: errs=%v needsFrame=%v discretePending=%v gen=%d->%d",
					appErrs, w.needsFrame, w.discreteInputPending, genBeforeFail, w.presented.gen)
			}

			// Restore valid state, then perform non-discrete scroll followed by noop F12.
			// F12 must not flush the unrelated scroll invalidation.
			makeFail = false
			scPt := elementCenter(t, w, "root/sc")
			w.scrollEvent(platform.ScrollEvent{X: scPt.X, Y: scPt.Y, DY: 20})
			if !w.needsFrame || w.discreteInputPending {
				t.Fatalf("scroll dirty state invalid: needsFrame=%v discretePending=%v", w.needsFrame, w.discreteInputPending)
			}
			sendDiscreteKey(w, "f12", 0, false)
			if w.presented.gen != genBeforeFail || !w.needsFrame || w.discreteInputPending {
				t.Fatalf("noop key flushed unrelated scroll after prior failed Frame: gen %d->%d needsFrame=%v discretePending=%v",
					genBeforeFail, w.presented.gen, w.needsFrame, w.discreteInputPending)
			}
		})
	})

	t.Run("Chained_derived_same_wave_redirty_sets_pending_and_flushes", func(t *testing.T) {
		// AMBI_VERIFY_NOTIFY=1 forces markDirty() in afterHandler for Observed views,
		// breaking the needsFrame=false precondition before the second key triggers flush.
		t.Setenv("AMBI_VERIFY_NOTIFY", "")
		var chainedSrc, singleSrc, danglingSrc Value[int]
		inner := Derive(func(cx ReadContext) int { return chainedSrc.Get(cx) * 2 })
		outer := Derive(func(cx ReadContext) int { return inner.Get(cx) * 5 })
		single := Derive(func(cx ReadContext) int { return singleSrc.Get(cx) * 100 })

		danglingInner := Derive(func(cx ReadContext) int { return danglingSrc.Get(cx) * 2 })
		danglingOuter := Derive(func(cx ReadContext) int { return danglingInner.Get(cx) + 1 })
		_ = danglingOuter

		var observedChained, observedSingle string
		var danglingRead int
		v := &discreteObservedView{render: func(cx *Cx) Element {
			return Div().ID("root").Column().Focusable().
				OnKeyDown(func(cx *Cx, e KeyEvent) bool {
					switch e.Key {
					case "1":
						chainedSrc.Set(2)
						return true
					case "2":
						observedChained = cx.Window().rt.presented.sem.Find("root/chained").Label
						return true
					case "3":
						singleSrc.Set(2)
						return true
					case "4":
						observedSingle = cx.Window().rt.presented.sem.Find("root/single").Label
						return true
					case "d":
						danglingSrc.Set(2)
						danglingRead = danglingOuter.Get(cx)
						return true
					default:
						return false
					}
				}).
				Child(
					Text(fmt.Sprintf("outer=%d", outer.Get(cx))).ID("chained"),
					Text(fmt.Sprintf("single=%d", single.Get(cx))).ID("single"),
				)
		}}
		h := headless(t, v)
		h.Focus("root")

		// 1. Two-level Value -> inner -> outer -> ObservedView:
		// Background write dirtying outer in the current wave followed by a discrete
		// key mutating chainedSrc must set discreteInputPending and flush before key "2".
		h.do(func() {
			w := h.w
			chainedSrc.Set(1) // non-discrete write marks inner & queues outer in current wave
			if w.discreteInputPending || w.needsFrame || !w.app.values.hasPendingDerived() {
				t.Fatalf("after background set: pending=%v needsFrame=%v derived=%v",
					w.discreteInputPending, w.needsFrame, w.app.values.hasPendingDerived())
			}
			sendDiscreteKey(w, "1", 0, false) // discrete write to chainedSrc -> same wave redirty
			if !w.discreteInputPending || w.needsFrame || !w.app.values.hasPendingDerived() {
				t.Fatalf("two-level same-wave discrete redirty failed to arm pending: pending=%v needsFrame=%v derived=%v",
					w.discreteInputPending, w.needsFrame, w.app.values.hasPendingDerived())
			}
			sendDiscreteKey(w, "2", 0, false)
			if observedChained != "outer=20" {
				t.Fatalf("key 2 read %q, want %q", observedChained, "outer=20")
			}
		})
		noErrors(t, h)

		// 2. Single-level Value -> single -> ObservedView: same wave redirty sets discreteInputPending and flushes before key "4".
		h.do(func() {
			w := h.w
			singleSrc.Set(1)
			if w.discreteInputPending || w.needsFrame || !w.app.values.hasPendingDerived() {
				t.Fatalf("single-level after background set: pending=%v needsFrame=%v derived=%v",
					w.discreteInputPending, w.needsFrame, w.app.values.hasPendingDerived())
			}
			sendDiscreteKey(w, "3", 0, false)
			if !w.discreteInputPending || w.needsFrame || !w.app.values.hasPendingDerived() {
				t.Fatalf("single-level same-wave discrete redirty failed to arm pending: pending=%v needsFrame=%v derived=%v",
					w.discreteInputPending, w.needsFrame, w.app.values.hasPendingDerived())
			}
			sendDiscreteKey(w, "4", 0, false)
			if observedSingle != "single=200" {
				t.Fatalf("key 4 read %q, want %q", observedSingle, "single=200")
			}
		})
		noErrors(t, h)

		// 3. Dangling chain (no window readers): same-wave writes must not enqueue, request frame, or arm pending.
		h.do(func() {
			w := h.w
			danglingSrc.Set(1)
			genBefore := w.presented.gen
			sendDiscreteKey(w, "d", 0, false)
			if w.presented.gen != genBefore || w.discreteInputPending || w.app.values.hasPendingDerived() || danglingRead != 5 {
				t.Fatalf("dangling derived wrongly affected window: gen %d->%d pending=%v hasPendingDerived=%v read=%d",
					genBefore, w.presented.gen, w.discreteInputPending, w.app.values.hasPendingDerived(), danglingRead)
			}
			sendDiscreteKey(w, "f12", 0, false)
			if w.presented.gen != genBefore || w.discreteInputPending || w.app.values.hasPendingDerived() {
				t.Fatalf("dangling follow-up noop wrongly affected window: gen %d->%d pending=%v hasPendingDerived=%v",
					genBefore, w.presented.gen, w.discreteInputPending, w.app.values.hasPendingDerived())
			}
		})
		noErrors(t, h)
	})

	t.Run("Same_target_same_point_drop_flush_renegotiates_extOp", func(t *testing.T) {
		negotiatedOp := DropCopy
		overCalls := 0
		var drops []DropOperation
		v := newView(func(*Cx) Element {
			curOp := negotiatedOp
			return Div().ID("drop").Focusable().Width(160).Height(80).
				OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					switch e.Key {
					case "1":
						negotiatedOp = DropMove
						return true
					case "2":
						negotiatedOp = DropNone
						return true
					}
					return false
				}).
				OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
					if !e.Leave {
						overCalls++
						return curOp
					}
					return DropNone
				}).
				OnExternalDrop(DataFormatText, func(_ *Cx, e ExternalDropEvent) bool {
					drops = append(drops, e.Operation)
					return true
				})
		})
		h := headless(t, v)
		h.Focus("drop")
		pt := Point{X: 40, Y: 40}

		// 1. Hover establishes cached d.extOp = DropCopy at pt.
		if op := h.DragExternalAt(pt.X, pt.Y, DataFormatText, DropMove|DropCopy); op != DropCopy || overCalls != 1 {
			t.Fatalf("initial hover: op=%v overCalls=%d, want (DropCopy, 1)", op, overCalls)
		}
		// 2. Discrete key switches target state to DropMove without moving pointer,
		//    then same-coordinate drop triggers pre-drop flush and must re-negotiate.
		h.do(func() {
			sendDiscreteKey(h.w, "1", 0, false)
			if overCalls != 1 {
				t.Fatalf("overCalls changed before drop: %d", overCalls)
			}
			op := h.w.externalDragDrop(pt, DataFormatText, DropMove|DropCopy, TextPackage("m"))
			if op != DropMove || overCalls != 2 {
				t.Fatalf("flush+drop renegotiation: op=%v overCalls=%d, want (DropMove, 2)", op, overCalls)
			}
		})
		if want := []DropOperation{DropMove}; !slices.Equal(drops, want) {
			t.Fatalf("drops = %v, want %v", drops, want)
		}

		// 3. Re-hover at same target/coordinate with DropMove cached, discrete key switches
		//    to DropNone, and same-coordinate drop must re-negotiate and reject.
		if op := h.DragExternalAt(pt.X, pt.Y, DataFormatText, DropMove|DropCopy); op != DropMove || overCalls != 3 {
			t.Fatalf("re-hover: op=%v overCalls=%d, want (DropMove, 3)", op, overCalls)
		}
		h.do(func() {
			sendDiscreteKey(h.w, "2", 0, false)
			op := h.w.externalDragDrop(pt, DataFormatText, DropMove|DropCopy, TextPackage("rejected"))
			if op != DropNone || overCalls != 4 {
				t.Fatalf("flush+drop rejection renegotiation: op=%v overCalls=%d, want (DropNone, 4)", op, overCalls)
			}
		})
		if want := []DropOperation{DropMove}; !slices.Equal(drops, want) {
			t.Fatalf("rejected drop unexpectedly invoked OnExternalDrop: %v", drops)
		}
		noErrors(t, h)
	})

	t.Run("Flush_error_hiding_or_freezing_window_aborts_key_and_pointer_dispatch", func(t *testing.T) {
		run := func(t *testing.T, asTray, focusTF bool, sendSecond func(h *Headless, afterPt Point, textChanged *bool, tfText *string)) (errs int, dispatched bool) {
			t.Helper()
			step := 0
			tfText := ""
			textChanged := false
			v := newView(func(*Cx) Element {
				col := Div().ID("root").Column().
					OnKeyDown(func(_ *Cx, e KeyEvent) bool {
						switch e.Key {
						case KeyF5:
							step = 1
							return true
						case "x":
							dispatched = true
							return true
						}
						return false
					})
				if step == 0 {
					return col.Child(
						Button("bad", "Bad").OnClick(func(*Cx) { step = 1 }),
						Button("after", "After").OnClick(func(*Cx) { dispatched = true }),
						TextField("tf", tfText).OnChange(func(_ *Cx, s string) {
							tfText = s
							textChanged = true
						}),
					)
				}
				return col.Child(Div().ID("dup"), Div().ID("dup"))
			})
			h := headless(t, v)
			if focusTF {
				h.Focus("root/tf")
			}
			h.do(func() {
				if asTray {
					h.w.trayPanel = &trayPanel{}
				}
				badPt := elementCenter(t, h.w, "root/bad")
				afterPt := elementCenter(t, h.w, "root/after")
				h.app.OnError(func(error) {
					errs++
					h.Window().Hide()
				})

				if focusTF {
					sendDiscreteKey(h.w, "f5", 0, false)
				} else {
					sendDiscreteClick(h.w, badPt)
				}

				// Before the second same-tick event, the window must still be visible/unfrozen
				// with discreteInputPending armed so the second input runs prepareDiscreteInput.
				if errs != 0 || h.w.hidden || h.w.frozenTrayPanel() || !h.w.discreteInputPending {
					t.Fatalf("expected visible pending state before second discrete input: errs=%d hidden=%v frozen=%v pending=%v",
						errs, h.w.hidden, h.w.frozenTrayPanel(), h.w.discreteInputPending)
				}
				if focusTF {
					if fn := h.w.focusedNode(); fn == nil || fn.id != "root/tf" {
						t.Fatalf("focus left TextField before second input: focused=%v", fn)
					}
				}

				sendSecond(h, afterPt, &textChanged, &tfText)
			})
			return errs, dispatched
		}

		// 1. Key dispatch after OnError -> Window.Hide() during flush must return handled=true
		// (blocking OS Key->Text forwarding) and textInput guard must also drop committed text.
		errs, dispatched := run(t, false, true, func(h *Headless, _ Point, textChanged *bool, tfText *string) {
			if handled := h.w.key(platform.KeyEvent{Down: true, Key: "x"}); !handled {
				t.Fatal("printable key intercepted by flush-induced Hide() returned handled=false")
			}
			if !h.w.hidden {
				t.Fatal("expected Window.Hide() to set hidden=true")
			}
			h.w.textInput("x")
			if *textChanged || *tfText != "" {
				t.Fatalf("hidden window accepted textInput after flush Hide(): changed=%v text=%q", *textChanged, *tfText)
			}
		})
		if errs == 0 || dispatched {
			t.Fatalf("key after flush-induced Hide(): errs=%d dispatched=%v, want (>0, false)", errs, dispatched)
		}

		// 2. PointerDown dispatch after OnError -> Window.Hide() during flush must abort OnClick.
		errs, dispatched = run(t, false, false, func(h *Headless, afterPt Point, _ *bool, _ *string) {
			sendDiscreteClick(h.w, afterPt)
			if !h.w.hidden {
				t.Fatal("expected Window.Hide() to set hidden=true on pointer")
			}
		})
		if errs == 0 || dispatched {
			t.Fatalf("pointer after flush-induced Hide(): errs=%d dispatched=%v, want (>0, false)", errs, dispatched)
		}

		// 3. Tray panel frozen during flush (OnError -> Hide -> frozenTrayPanel()) must return
		// handled=true for printable keys, abort OnKeyDown, and drop textInput.
		errs, dispatched = run(t, true, true, func(h *Headless, _ Point, textChanged *bool, tfText *string) {
			if handled := h.w.key(platform.KeyEvent{Down: true, Key: "x"}); !handled {
				t.Fatal("printable key intercepted by flush-induced tray freeze returned handled=false")
			}
			if !h.w.frozenTrayPanel() {
				t.Fatal("expected tray panel to be frozen")
			}
			h.w.textInput("x")
			if *textChanged || *tfText != "" {
				t.Fatalf("frozen tray panel accepted textInput: changed=%v text=%q", *textChanged, *tfText)
			}
		})
		if errs == 0 || dispatched {
			t.Fatalf("key after flush-induced tray freeze: errs=%d dispatched=%v, want (>0, false)", errs, dispatched)
		}
	})

	t.Run("Hide_settles_ime_preedit_by_platform_and_blocks_subsequent_text", func(t *testing.T) {
		for _, commitsOnBlur := range []bool{true, false} {
			name := "cancel_on_blur"
			if commitsOnBlur {
				name = "commit_on_blur"
			}
			t.Run(name, func(t *testing.T) {
				cw := newHeadlessCompositedWindow()
				cw.commitsOnBlur = commitsOnBlur
				tfText := ""
				changes := 0
				v := newView(func(*Cx) Element {
					return Div().ID("root").Child(
						TextField("tf", tfText).Width(200).OnChange(func(_ *Cx, s string) {
							tfText = s
							changes++
						}),
					)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, compositedHost: cw})
				t.Cleanup(h.Close)
				h.Focus("root/tf")

				h.do(func() {
					h.w.preeditInput("中文", len("中文"))
					if !h.w.composing || h.w.preedit != "中文" || changes != 0 || tfText != "" {
						t.Fatalf("unexpected preedit start state: composing=%v preedit=%q changes=%d tfText=%q",
							h.w.composing, h.w.preedit, changes, tfText)
					}

					h.Window().Hide()
					if !h.w.hidden || h.w.composing || h.w.preedit != "" {
						t.Fatalf("hideSelf did not settle composition cleanly: hidden=%v composing=%v preedit=%q",
							h.w.hidden, h.w.composing, h.w.preedit)
					}
					if commitsOnBlur {
						if changes != 1 || tfText != "中文" {
							t.Fatalf("commit-on-blur platform Hide(): changes=%d tfText=%q, want (1, %q)", changes, tfText, "中文")
						}
					} else if changes != 0 || tfText != "" {
						t.Fatalf("non-commit platform Hide(): changes=%d tfText=%q, want (0, %q)", changes, tfText, "")
					}

					// Subsequent committed text delivered while hidden must remain blocked.
					h.w.textInput("z")
					if commitsOnBlur {
						if changes != 1 || tfText != "中文" {
							t.Fatalf("hidden textInput leaked after commit Hide(): changes=%d tfText=%q", changes, tfText)
						}
					} else if changes != 0 || tfText != "" {
						t.Fatalf("hidden textInput leaked after cancel Hide(): changes=%d tfText=%q", changes, tfText)
					}

					// Re-activating and hiding again with no active preedit must not double-commit.
					h.Window().Activate()
					h.w.produceFrame(true)
					h.Window().Hide()
					if (commitsOnBlur && (changes != 1 || tfText != "中文")) || (!commitsOnBlur && (changes != 0 || tfText != "")) {
						t.Fatalf("repeat Hide() re-settled cleared composition: changes=%d tfText=%q", changes, tfText)
					}
				})
				noErrors(t, h)
			})
		}
	})

	t.Run("PointerUp_flush_abort_hide_clears_capture_without_callbacks", func(t *testing.T) {
		t.Run("capture_and_OnDrag", func(t *testing.T) {
			step := 0
			clicks := 0
			errs := 0
			var phases []DragPhase
			v := newView(func(*Cx) Element {
				col := Div().ID("root").Column()
				if step == 0 {
					return col.Child(
						Div().ID("drag").Width(120).Height(40).
							OnClick(func(*Cx) { clicks++ }).
							OnDrag(func(_ *Cx, e DragEvent) {
								phases = append(phases, e.Phase)
								if e.Phase == DragStart {
									step = 1
								}
							}),
					)
				}
				return col.Child(Div().ID("dup"), Div().ID("dup"))
			})
			h := headless(t, v)

			h.do(func() {
				pt := elementCenter(t, h.w, "root/drag")
				h.app.OnError(func(error) {
					errs++
					h.Window().Hide()
				})

				h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: pt.X, Y: pt.Y, Button: platform.ButtonLeft, Clicks: 1})
				st := h.w.states["root/drag"]
				if errs != 0 || h.w.hidden || !h.w.discreteInputPending || h.w.interact.captureID() != "root/drag" ||
					st == nil || !st.pressed || !slices.Equal(phases, []DragPhase{DragStart}) {
					t.Fatalf("unexpected state after PointerDown: errs=%d hidden=%v pending=%v capture=%q st=%+v phases=%v",
						errs, h.w.hidden, h.w.discreteInputPending, h.w.interact.captureID(), st, phases)
				}

				// Same-tick PointerUp triggers flush -> dup-ID error -> OnError -> Window.Hide().
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: pt.X, Y: pt.Y, Button: platform.ButtonLeft, Clicks: 1})
				if errs == 0 || !h.w.hidden || h.w.closed {
					t.Fatalf("expected flush Hide() on PointerUp: errs=%d hidden=%v closed=%v", errs, h.w.hidden, h.w.closed)
				}
				if h.w.interact.captureID() != "" || st.pressed || h.w.interact.primary.gesture.suppressPress || h.w.interact.primary.gesture.linkPressID != "" ||
					clicks != 0 || !slices.Equal(phases, []DragPhase{DragStart}) {
					t.Fatalf("aborted PointerUp left stale state or fired callbacks: capture=%q pressed=%v clicks=%d phases=%v",
						h.w.interact.captureID(), st.pressed, clicks, phases)
				}

				// Recover view state, re-activate window, and move pointer: must NOT dispatch DragMove.
				step = 0
				h.Window().Activate()
				h.w.invalidate(v)
				h.w.produceFrame(true)
				if h.w.hidden {
					t.Fatal("expected Window.Activate() to clear hidden")
				}
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X + 24, Y: pt.Y + 12})
				if clicks != 0 || !slices.Equal(phases, []DragPhase{DragStart}) {
					t.Fatalf("moving pointer after re-activate triggered stale click/drag: clicks=%d phases=%v", clicks, phases)
				}
			})
		})

		t.Run("middle_press_and_draggable", func(t *testing.T) {
			step := 0
			middles := 0
			drops := 0
			dragOvers := 0
			errs := 0
			v := newView(func(*Cx) Element {
				col := Div().ID("root").Column().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					if e.Key == KeyF5 {
						step = 1
						return true
					}
					return false
				})
				if step == 0 {
					mid := Div().ID("mid").Width(80).Height(30)
					mid.onMiddle = func(*Cx) {
						middles++
					}
					return col.Child(
						mid,
						Div().ID("src").Width(80).Height(30).Draggable("item").OnClick(func(*Cx) { step = 1 }),
						Div().ID("dst").Width(80).Height(30).
							OnDragOver(func(*Cx, DropEvent) { dragOvers++ }).
							OnDrop(func(*Cx, DropEvent) { drops++ }),
					)
				}
				return col.Child(Div().ID("dup"), Div().ID("dup"))
			})
			h := headless(t, v)

			h.do(func() {
				midPt := elementCenter(t, h.w, "root/mid")
				srcPt := elementCenter(t, h.w, "root/src")
				dstPt := elementCenter(t, h.w, "root/dst")
				h.app.OnError(func(error) {
					errs++
					h.Window().Hide()
				})

				// Left down on Draggable source arms w.dnd & w.capture; middle down arms w.middlePress;
				// F5 dirties step=1 via a real discrete key so the next PointerUp runs prepareDiscreteInput.
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: srcPt.X, Y: srcPt.Y, Button: platform.ButtonLeft, Clicks: 1})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: midPt.X, Y: midPt.Y, Button: platform.ButtonMiddle, Clicks: 1})
				sendDiscreteKey(h.w, "f5", 0, false)
				if errs != 0 || h.w.hidden || !h.w.discreteInputPending ||
					h.w.interact.dnd == nil || h.w.interact.middlePress != "root/mid" || h.w.interact.captureID() != "root/src" {
					t.Fatalf("unexpected armed state: errs=%d hidden=%v pending=%v dnd=%+v middle=%q capture=%q",
						errs, h.w.hidden, h.w.discreteInputPending, h.w.interact.dnd, h.w.interact.middlePress, h.w.interact.captureID())
				}

				// Middle PointerUp aborts via flush Hide(): clears middlePress without firing onMiddle.
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: midPt.X, Y: midPt.Y, Button: platform.ButtonMiddle, Clicks: 1})
				if errs == 0 || !h.w.hidden || h.w.interact.middlePress != "" || middles != 0 {
					t.Fatalf("aborted middle PointerUp: errs=%d hidden=%v middle=%q middles=%d", errs, h.w.hidden, h.w.interact.middlePress, middles)
				}

				// Left PointerUp clears dnd + capture without firing OnClick/OnDrop; move after reactivate stays idle.
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: srcPt.X, Y: srcPt.Y, Button: platform.ButtonLeft, Clicks: 1})
				if h.w.interact.dnd != nil || h.w.interact.captureID() != "" || drops != 0 || dragOvers != 0 {
					t.Fatalf("aborted left PointerUp leaked dnd/capture: dnd=%+v capture=%q drops=%d dragOvers=%d",
						h.w.interact.dnd, h.w.interact.captureID(), drops, dragOvers)
				}

				step = 0
				h.Window().Activate()
				h.w.invalidate(v)
				h.w.produceFrame(true)
				if h.w.hidden {
					t.Fatal("expected Window.Activate() to clear hidden")
				}
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dstPt.X, Y: dstPt.Y})
				if dragOvers != 0 || drops != 0 || middles != 0 {
					t.Fatalf("post-reactivate move fired stale dnd/middle callbacks: dragOvers=%d drops=%d middles=%d",
						dragOvers, drops, middles)
				}
			})
		})
	})

	t.Run("Cascade_hide_preedit_reactivating_parent_keeps_children_visible", func(t *testing.T) {
		cwParent := newHeadlessCompositedWindow()
		cwParent.commitsOnBlur = true
		cwChild1 := newHeadlessCompositedWindow()
		cwChild1.commitsOnBlur = true
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 320, Height: 240, compositedHost: cwParent})
		t.Cleanup(h.Close)

		var child1, child2, grandchild *Window
		tfText := ""
		changes := 0
		h.Run(func(a *App) {
			parent := h.Window()
			child1 = a.OpenWindow(WindowOptions{Title: "Child1", Parent: parent}, newView(func(*Cx) Element {
				return Div().ID("root").Child(
					TextField("tf", tfText).Width(200).OnChange(func(_ *Cx, s string) {
						tfText = s
						changes++
						parent.Activate()
					}),
				)
			}))
			grandchild = a.OpenWindow(WindowOptions{Title: "Grandchild", Parent: child1}, emptyView())
			child2 = a.OpenWindow(WindowOptions{Title: "Child2", Parent: parent}, emptyView())
		})

		h.do(func() {
			child1.rt.plat = cwChild1
			defer func() {
				if child1 != nil && child1.rt != nil {
					child1.rt.plat = nil
				}
			}()
			for _, w := range []*windowRuntime{child1.rt, grandchild.rt, child2.rt} {
				if w.presented == nil {
					w.produceFrame(true)
				}
			}
			child1.rt.setFocus("root/tf", false)
			child1.rt.preeditInput("中文", len("中文"))
			if !child1.rt.composing {
				t.Fatal("expected child1 to be composing before parent.Hide()")
			}

			h.Window().Hide()

			if changes != 1 || tfText != "中文" || child1.rt.composing {
				t.Fatalf("unexpected child1 commit state: changes=%d tfText=%q composing=%v",
					changes, tfText, child1.rt.composing)
			}
			for _, tc := range []struct {
				name string
				w    *windowRuntime
			}{
				{"parent", h.w},
				{"child1", child1.rt},
				{"grandchild", grandchild.rt},
				{"child2", child2.rt},
			} {
				if tc.w.hidden || tc.w.hiddenByParent {
					t.Fatalf("%s left hidden after preedit OnChange parent.Activate(): hidden=%v hiddenByParent=%v",
						tc.name, tc.w.hidden, tc.w.hiddenByParent)
				}
			}
		})
		noErrors(t, h)
	})

	t.Run("Coexisting_left_capture_and_right_hostCapture_clear_on_flush_hide", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		step := 0
		clicks := 0
		errs := 0
		v := newView(func(*Cx) Element {
			col := Div().ID("root").Column().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
				if e.Key == KeyF5 {
					step = 1
					return true
				}
				return false
			})
			if step == 0 {
				return col.Child(
					Div().ID("btn").Width(120).Height(40).OnClick(func(*Cx) { clicks++ }),
					WebView("wv").Width(120).Height(40),
				)
			}
			return col.Child(Div().ID("dup"), Div().ID("dup"))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, compositedHost: cw})
		t.Cleanup(h.Close)

		h.do(func() {
			btnPt := elementCenter(t, h.w, "root/btn")
			wvPt := elementCenter(t, h.w, "root/wv")
			h.app.OnError(func(error) {
				errs++
				h.Window().Hide()
			})

			// Establish ordinary left capture and composited-host right hostCapture simultaneously.
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: btnPt.X, Y: btnPt.Y, Button: platform.ButtonLeft, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: wvPt.X, Y: wvPt.Y, Button: platform.ButtonRight, Clicks: 1})
			// ModCmd bypasses HostKey so KeyF5 bubbles to root.OnKeyDown while keeping both captures intact.
			sendDiscreteKey(h.w, "f5", platform.ModCmd, false)

			st := h.w.states["root/btn"]
			if errs != 0 || h.w.hidden || !h.w.discreteInputPending ||
				h.w.interact.captureID() != "root/btn" || st == nil || !st.pressed ||
				h.w.interact.hostMatchedCaptureID() != "root/wv" || h.w.interact.hostMatchedCaptureBtn() != platform.ButtonRight {
				t.Fatalf("unexpected coexisting capture state: errs=%d hidden=%v pending=%v capture=%q st=%+v host=%q btn=%v",
					errs, h.w.hidden, h.w.discreteInputPending, h.w.interact.captureID(), st, h.w.interact.hostMatchedCaptureID(), h.w.interact.hostMatchedCaptureBtn())
			}
			hostPtrsBefore := len(cw.pointers)

			// First lift left button: flush Hide() aborts PointerUp; must penetrate right hostCapture
			// and clear left capture + pressed without firing OnClick or forwarding HostPointer.
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: btnPt.X, Y: btnPt.Y, Button: platform.ButtonLeft, Clicks: 1})
			if errs == 0 || !h.w.hidden || h.w.interact.captureID() != "" || st.pressed || clicks != 0 ||
				h.w.interact.hasActiveHostCapture() || h.w.interact.hostMatchedCaptureID() != "root/wv" || len(cw.pointers) != hostPtrsBefore {
				t.Fatalf("left PointerUp failed to clear left capture cleanly: errs=%d hidden=%v capture=%q pressed=%v clicks=%d host=%q ptrs=%d->%d",
					errs, h.w.hidden, h.w.interact.captureID(), st.pressed, clicks, h.w.interact.hostMatchedCaptureID(), hostPtrsBefore, len(cw.pointers))
			}

			// Then lift right button: clears right hostCapture without forwarding HostPointer.
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: wvPt.X, Y: wvPt.Y, Button: platform.ButtonRight, Clicks: 1})
			if h.w.interact.hostMatchedCaptureID() != "" || h.w.interact.hostMatchedCaptureBtn() != 0 || len(cw.pointers) != hostPtrsBefore {
				t.Fatalf("right PointerUp did not clear hostCapture cleanly: host=%q btn=%v ptrs=%d->%d",
					h.w.interact.hostMatchedCaptureID(), h.w.interact.hostMatchedCaptureBtn(), hostPtrsBefore, len(cw.pointers))
			}
		})
	})

	t.Run("Active_internal_drag_without_drop_target_clears_anim_and_marks_dirty_on_flush_hide", func(t *testing.T) {
		step := 0
		errs := 0
		v := newView(func(*Cx) Element {
			col := Div().ID("root").Column().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
				if e.Key == KeyF5 {
					step = 1
					return true
				}
				return false
			})
			if step == 0 {
				return col.Child(
					Div().ID("src").Width(100).Height(40).
						Opacity(1).Transition(100 * time.Millisecond).
						Draggable("item").
						DraggingStyle(func(s *Style) { s.Opacity(0.5) }),
				)
			}
			return col.Child(Div().ID("dup"), Div().ID("dup"))
		})
		h := headless(t, v)

		h.do(func() {
			srcPt := elementCenter(t, h.w, "root/src")
			dragPt := Point{X: srcPt.X + 16, Y: srcPt.Y}
			needsFrameDuringOnError := true
			h.app.OnError(func(error) {
				errs++
				needsFrameDuringOnError = h.w.needsFrame
				h.Window().Hide()
			})

			// Press and move beyond dragThreshold to activate internal drag with no drop target (d.over == "").
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: srcPt.X, Y: srcPt.Y, Button: platform.ButtonLeft, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dragPt.X, Y: dragPt.Y})
			h.w.produceFrame(true)

			st := h.w.states["root/src"]
			if h.w.interact.dnd == nil || !h.w.interact.dnd.active || h.w.interact.dnd.over != "" ||
				st == nil || !st.dragging || st.anim == nil || !st.anim.opacity.init {
				t.Fatalf("expected active drag with initialized opacity transition and empty over: dnd=%+v st=%+v",
					h.w.interact.dnd, st)
			}

			sendDiscreteKey(h.w, "f5", 0, false)
			if errs != 0 || h.w.hidden || !h.w.discreteInputPending {
				t.Fatalf("expected armed visible window before PointerUp: errs=%d hidden=%v pending=%v",
					errs, h.w.hidden, h.w.discreteInputPending)
			}

			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: dragPt.X, Y: dragPt.Y, Button: platform.ButtonLeft, Clicks: 1})
			if errs == 0 || needsFrameDuringOnError || !h.w.hidden || h.w.interact.dnd != nil || h.w.released != nil ||
				st.dragging || st.anim.opacity.init || !h.w.needsFrame {
				t.Fatalf("active drag abort cleanup incomplete: errs=%d errNeeds=%v hidden=%v dnd=%+v released=%+v dragging=%v opacityInit=%v needsFrame=%v",
					errs, needsFrameDuringOnError, h.w.hidden, h.w.interact.dnd, h.w.released, st.dragging, st.anim.opacity.init, h.w.needsFrame)
			}
		})
	})

	t.Run("Active_internal_drag_with_drop_target_clears_without_drag_leave_on_flush_hide", func(t *testing.T) {
		step := 0
		errs := 0
		dragOvers := 0
		dragLeaves := 0
		drops := 0
		v := newView(func(*Cx) Element {
			col := Div().ID("root").Column().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
				if e.Key == KeyF5 {
					step = 1
					return true
				}
				return false
			})
			if step == 0 {
				return col.Child(
					Div().ID("src").Width(100).Height(40).
						Opacity(1).Transition(100*time.Millisecond).
						Draggable("item").
						DraggingStyle(func(s *Style) { s.Opacity(0.5) }),
					Div().ID("dst").Width(100).Height(40).
						OnDragOver(func(_ *Cx, e DropEvent) {
							if e.Leave {
								dragLeaves++
							} else {
								dragOvers++
							}
						}).
						OnDrop(func(*Cx, DropEvent) { drops++ }),
				)
			}
			return col.Child(Div().ID("dup"), Div().ID("dup"))
		})
		h := headless(t, v)

		h.do(func() {
			srcPt := elementCenter(t, h.w, "root/src")
			dstPt := elementCenter(t, h.w, "root/dst")
			needsFrameDuringOnError := true
			h.app.OnError(func(error) {
				errs++
				needsFrameDuringOnError = h.w.needsFrame
				h.Window().Hide()
			})

			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: srcPt.X, Y: srcPt.Y, Button: platform.ButtonLeft, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dstPt.X, Y: dstPt.Y})
			h.w.produceFrame(true)

			st := h.w.states["root/src"]
			dstSt := h.w.states["root/dst"]
			if h.w.interact.dnd == nil || !h.w.interact.dnd.active || h.w.interact.dnd.over != "root/dst" || dragOvers == 0 ||
				st == nil || !st.dragging || st.anim == nil || !st.anim.opacity.init || dstSt == nil || !dstSt.dragOver {
				t.Fatalf("expected active drag over dst: dnd=%+v overs=%d st=%+v dstSt=%+v",
					h.w.interact.dnd, dragOvers, st, dstSt)
			}

			sendDiscreteKey(h.w, "f5", 0, false)
			if errs != 0 || h.w.hidden || !h.w.discreteInputPending {
				t.Fatalf("expected armed visible window before PointerUp: errs=%d hidden=%v pending=%v",
					errs, h.w.hidden, h.w.discreteInputPending)
			}

			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: dstPt.X, Y: dstPt.Y, Button: platform.ButtonLeft, Clicks: 1})
			if errs == 0 || needsFrameDuringOnError || !h.w.hidden || h.w.interact.dnd != nil || h.w.released != nil ||
				st.dragging || st.anim.opacity.init || dstSt.dragOver || dragLeaves != 0 || drops != 0 || !h.w.needsFrame {
				t.Fatalf("active drag-over abort cleanup incomplete: errs=%d errNeeds=%v hidden=%v dnd=%+v released=%+v dragging=%v opacityInit=%v dragOver=%v leaves=%d drops=%d needsFrame=%v",
					errs, needsFrameDuringOnError, h.w.hidden, h.w.interact.dnd, h.w.released, st.dragging, st.anim.opacity.init, dstSt.dragOver, dragLeaves, drops, h.w.needsFrame)
			}
		})
	})

	t.Run("Active_internal_drag_with_drop_target_clears_without_drag_leave_on_keydown_flush_hide", func(t *testing.T) {
		for _, flushByKey := range []bool{true, false} {
			name := "ordinary_hide_delivers_DragLeave"
			if flushByKey {
				name = "keydown_flush_hide_suppresses_DragLeave"
			}
			t.Run(name, func(t *testing.T) {
				step := 0
				errs := 0
				dragLeaves := 0
				drops := 0
				v := newView(func(*Cx) Element {
					col := Div().ID("root").Row().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
						if e.Key == KeyF5 {
							step = 1
							return true
						}
						return false
					})
					if step == 0 {
						return col.Child(
							Div().ID("src").Width(80).Height(40).
								Opacity(1).Transition(100*time.Millisecond).
								Draggable("item").
								DraggingStyle(func(s *Style) { s.Opacity(0.5) }),
							Div().ID("dst").Width(80).Height(40).
								DragOverStyle(func(s *Style) { s.Background(RGB(0xff0000)) }).
								OnDragOver(func(_ *Cx, e DropEvent) {
									if e.Leave {
										dragLeaves++
									}
								}).
								OnDrop(func(*Cx, DropEvent) { drops++ }),
						)
					}
					return col.Child(Div().ID("dup"), Div().ID("dup"))
				})
				h := headless(t, v)

				h.do(func() {
					srcPt := elementCenter(t, h.w, "root/src")
					dstPt := elementCenter(t, h.w, "root/dst")
					h.app.OnError(func(error) {
						errs++
						h.Window().Hide()
					})

					h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: srcPt.X, Y: srcPt.Y, Button: platform.ButtonLeft, Clicks: 1})
					h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dstPt.X, Y: dstPt.Y})
					h.w.produceFrame(true)

					st := h.w.states["root/src"]
					dstSt := h.w.states["root/dst"]
					if h.w.interact.dnd == nil || !h.w.interact.dnd.active || h.w.interact.dnd.over != "root/dst" ||
						st == nil || !st.dragging || dstSt == nil || !dstSt.dragOver {
						t.Fatalf("expected active drag over dst: dnd=%+v st=%+v dstSt=%+v", h.w.interact.dnd, st, dstSt)
					}

					if flushByKey {
						sendDiscreteKey(h.w, "f5", 0, false)
						if errs != 0 || h.w.hidden || !h.w.discreteInputPending {
							t.Fatalf("expected armed visible window before KeyDown flush: errs=%d hidden=%v pending=%v",
								errs, h.w.hidden, h.w.discreteInputPending)
						}
						sendDiscreteKey(h.w, "f6", 0, false)
						if errs == 0 || !h.w.hidden || h.w.interact.dnd != nil || st.dragging || dstSt.dragOver || dragLeaves != 0 || drops != 0 {
							t.Fatalf("keydown flush-abort hide leaked DragLeave or state: errs=%d hidden=%v dnd=%+v dragging=%v dragOver=%v leaves=%d drops=%d",
								errs, h.w.hidden, h.w.interact.dnd, st.dragging, dstSt.dragOver, dragLeaves, drops)
						}
					} else {
						h.Window().Hide()
						if !h.w.hidden || h.w.interact.dnd != nil || st.dragging || dstSt.dragOver || dragLeaves != 1 || drops != 0 {
							t.Fatalf("ordinary hide expected 1 DragLeave and clean teardown: hidden=%v dnd=%+v dragging=%v dragOver=%v leaves=%d drops=%d",
								h.w.hidden, h.w.interact.dnd, st.dragging, dstSt.dragOver, dragLeaves, drops)
						}
					}
				})
			})
		}
	})

	t.Run("Commit_capture_cancel_suppresses_DragEnd_when_OnError_hides_window", func(t *testing.T) {
		for _, hideOnError := range []bool{true, false} {
			name := "visible_window_dispatches_DragEnd"
			if hideOnError {
				name = "hidden_window_suppresses_DragEnd"
			}
			t.Run(name, func(t *testing.T) {
				disable := false
				errs := 0
				var phases []DragPhase
				v := newView(func(*Cx) Element {
					d := Div().ID("drag").Width(120).Height(40).
						OnDrag(func(cx *Cx, e DragEvent) {
							phases = append(phases, e.Phase)
							if e.Phase == DragStart {
								disable = true
								if hideOnError {
									cx.Focus("missing-focus-target")
								}
							}
						})
					if disable {
						d.Disabled(true)
					}
					return Div().ID("root").Child(d)
				})
				h := headless(t, v)

				h.do(func() {
					pt := elementCenter(t, h.w, "root/drag")
					h.app.OnError(func(error) {
						errs++
						if hideOnError {
							h.Window().Hide()
						}
					})

					h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: pt.X, Y: pt.Y, Button: platform.ButtonLeft, Clicks: 1})
					st := h.w.states["root/drag"]
					if errs != 0 || h.w.hidden || !h.w.discreteInputPending || h.w.interact.captureID() != "root/drag" ||
						st == nil || !st.pressed || !slices.Equal(phases, []DragPhase{DragStart}) {
						t.Fatalf("unexpected state after PointerDown: errs=%d hidden=%v pending=%v capture=%q st=%+v phases=%v",
							errs, h.w.hidden, h.w.discreteInputPending, h.w.interact.captureID(), st, phases)
					}

					// PointerUp flushes into commit(): disabled element cancels capture.
					h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: pt.X, Y: pt.Y, Button: platform.ButtonLeft, Clicks: 1})
					if h.w.interact.captureID() != "" || st.pressed {
						t.Fatalf("commit capture cancellation left stale capture/pressed: capture=%q pressed=%v",
							h.w.interact.captureID(), st.pressed)
					}
					if hideOnError {
						if errs == 0 || !h.w.hidden || !slices.Equal(phases, []DragPhase{DragStart}) {
							t.Fatalf("hidden commit capture cancel unexpectedly fired DragEnd: errs=%d hidden=%v phases=%v",
								errs, h.w.hidden, phases)
						}
					} else {
						if errs != 0 || h.w.hidden || !slices.Equal(phases, []DragPhase{DragStart, DragEnd}) {
							t.Fatalf("visible commit capture cancel did not fire DragEnd once: errs=%d hidden=%v phases=%v",
								errs, h.w.hidden, phases)
						}
					}
				})
			})
		}
	})

	t.Run("Win32_CommitComposition_commits_native_result_once_before_hide_and_blocks_text", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		cw.commitsOnBlur = true
		tfText := ""
		changes := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Child(
				TextField("tf", tfText).Width(200).OnChange(func(_ *Cx, s string) {
					tfText = s
					changes++
				}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, compositedHost: cw})
		t.Cleanup(h.Close)
		h.Focus("root/tf")

		w32 := &testWin32IMEWindow{headlessCompositedWindow: cw}
		h.do(func() {
			h.w.plat = w32
			defer func() {
				if h.w != nil {
					h.w.plat = cw
				}
			}()
			w32.commitFn = func() {
				// Simulate real Win32 imeComposition clearing preedit before committing result text.
				h.w.preeditInput("", 0)
				h.w.textInput("你好")
			}

			h.w.preeditInput("ni'hao", len("ni'hao"))
			if !h.w.composing || h.w.preedit != "ni'hao" || changes != 0 || tfText != "" {
				t.Fatalf("unexpected preedit state: composing=%v preedit=%q changes=%d tfText=%q",
					h.w.composing, h.w.preedit, changes, tfText)
			}

			h.Window().Hide()
			if w32.commits != 1 || !h.w.hidden || h.w.composing || h.w.preedit != "" || changes != 1 || tfText != "你好" {
				t.Fatalf("Win32 CommitComposition on Hide(): commits=%d hidden=%v composing=%v preedit=%q changes=%d tfText=%q",
					w32.commits, h.w.hidden, h.w.composing, h.w.preedit, changes, tfText)
			}

			// Subsequent textInput while hidden must be dropped without modifying tfText.
			h.w.textInput("z")
			if changes != 1 || tfText != "你好" {
				t.Fatalf("hidden textInput leaked after Win32 Hide(): changes=%d tfText=%q", changes, tfText)
			}

			// Re-activate and hide again with no composition: must not commit a second time.
			h.Window().Activate()
			h.w.produceFrame(true)
			h.Window().Hide()
			if w32.commits != 1 || changes != 1 || tfText != "你好" {
				t.Fatalf("second Hide() double-committed: commits=%d changes=%d tfText=%q", w32.commits, changes, tfText)
			}
		})
		noErrors(t, h)
	})
}

type testWin32IMEWindow struct {
	*headlessCompositedWindow
	commitFn func()
	commits  int
}

func (w *testWin32IMEWindow) CommitComposition() {
	w.commits++
	if w.commitFn != nil {
		w.commitFn()
	}
}

type discreteTable3Log struct {
	builds      int
	selBuilds   int
	cbCalls     []bool
	tbCalls     []bool
	selCalls    []int
	listCalls   []int
	sliderCalls []float32
	sliderEnds  []float32
	rangeCalls  [][2]float32
	rangeEnds   [][2]float32
}

var discreteTable3Logs [2]*discreteTable3Log

type discreteTable3Comp struct {
	ComponentBase
	Observed
	LogIndex      int
	Checked       bool
	ToggleChecked bool
	SliderVal     float32
	RangeStart    float32
	RangeEnd      float32
}

func (c *discreteTable3Comp) Build(cx *Cx) Element {
	log := discreteTable3Logs[c.LogIndex]
	if !cx.w.rechecking {
		log.builds++
	}
	return Div().Column().Gap(4).Child(
		Checkbox("cb", c.Checked).Text("Agree").OnToggle(func(_ *Cx, b bool) { log.cbCalls = append(log.cbCalls, b) }),
		Button("tb", "Mute").Checked(c.ToggleChecked).OnToggle(func(_ *Cx, b bool) { log.tbCalls = append(log.tbCalls, b) }),
		Slider("sl", c.SliderVal, 0, 100).Step(10).Width(216).
			OnChange(func(_ *Cx, v float32) { log.sliderCalls = append(log.sliderCalls, v) }).
			OnChangeEnd(func(_ *Cx, v float32) { log.sliderEnds = append(log.sliderEnds, v) }),
		RangeSlider("rs", c.RangeStart, c.RangeEnd, 0, 100).Step(10).Width(216).
			OnChange(func(_ *Cx, a, b float32) { log.rangeCalls = append(log.rangeCalls, [2]float32{a, b}) }).
			OnChangeEnd(func(_ *Cx, a, b float32) { log.rangeEnds = append(log.rangeEnds, [2]float32{a, b}) }),
	)
}

type discreteTable3SelectListComp struct {
	ComponentBase
	Observed
	LogIndex     int
	Selected     int
	ListSelected int
}

func (c *discreteTable3SelectListComp) Build(cx *Cx) Element {
	log := discreteTable3Logs[c.LogIndex]
	if !cx.w.rechecking {
		log.selBuilds++
	}
	return Div().Column().Gap(4).Child(
		Select("sel", []string{"Zero", "One", "Two"}, c.Selected).OnChange(func(_ *Cx, i int) {
			log.selCalls = append(log.selCalls, i)
		}),
		List("list", Slice([]string{"i0", "i1", "i2"}, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
			return Text(s)
		}).Height(96).RowHeight(24).Selected(c.ListSelected).OnSelect(func(_ *Cx, i int) {
			log.listCalls = append(log.listCalls, i)
		}),
	)
}

func TestDiscreteInputTable3ObservedRejectedMutations(t *testing.T) {
	if !observedPropPlanFor(reflect.TypeFor[*discreteTable3Comp]()).skippable {
		t.Fatal("discreteTable3Comp must stay skippable by Observed planner")
	}
	if !observedPropPlanFor(reflect.TypeFor[*discreteTable3SelectListComp]()).skippable {
		t.Fatal("discreteTable3SelectListComp must stay skippable by Observed planner")
	}

	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Run("Observed_view_rejected_across_frames_and_same_frame", func(t *testing.T) {
			var cbCalls, tbCalls []bool
			var selCalls, taCalls, listCalls, gridCalls []int
			var sliderCalls, sliderEnds, splitChanges, splitEnds []float32
			var rangeCalls, rangeEnds [][2]float32
			gridItems := liveGridItems{"a", "b", "c"}
			listItems := []string{"i0", "i1", "i2"}

			v := &discreteObservedView{render: func(*Cx) Element {
				return Div().ID("root").Row().Gap(8).Width(396).Child(
					Div().ID("c1").Column().Gap(4).Width(170).Child(
						Checkbox("cb", false).Text("Agree").OnToggle(func(_ *Cx, b bool) {
							cbCalls = append(cbCalls, b)
						}),
						Button("tb", "Mute").Checked(false).OnToggle(func(_ *Cx, b bool) {
							tbCalls = append(tbCalls, b)
						}),
						Select("sel", []string{"Zero", "One", "Two"}, 0).OnChange(func(_ *Cx, i int) {
							selCalls = append(selCalls, i)
						}),
						Select("ta", []string{"apple", "apricot", "cherry"}, 0).OnChange(func(_ *Cx, i int) {
							taCalls = append(taCalls, i)
						}),
					),
					Div().ID("c2").Column().Gap(4).Width(218).Child(
						Slider("sl", 50, 0, 100).Step(10).Width(216).
							OnChange(func(_ *Cx, v float32) { sliderCalls = append(sliderCalls, v) }).
							OnChangeEnd(func(_ *Cx, v float32) { sliderEnds = append(sliderEnds, v) }),
						RangeSlider("rs", 20, 80, 0, 100).Step(10).Width(216).
							OnChange(func(_ *Cx, a, b float32) { rangeCalls = append(rangeCalls, [2]float32{a, b}) }).
							OnChangeEnd(func(_ *Cx, a, b float32) { rangeEnds = append(rangeEnds, [2]float32{a, b}) }),
						List("list", Slice(listItems, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
							return Text(s)
						}).Height(96).RowHeight(24).Selected(0).OnSelect(func(_ *Cx, i int) {
							listCalls = append(listCalls, i)
						}),
						GridView("grid", &gridItems, gridTestText).CellSize(60, 28).Width(200).Height(40).
							Selected(0).OnSelect(func(_ *Cx, i int) { gridCalls = append(gridCalls, i) }),
						Split("sp",
							Pane("a", nil).Size(100).
								OnResize(func(_ *Cx, v float32) { splitChanges = append(splitChanges, v) }).
								OnResizeEnd(func(_ *Cx, v float32) { splitEnds = append(splitEnds, v) }),
							Pane("b", nil).Flex(1),
						).Width(206).Height(30),
					),
				)
			}}
			h := headless(t, v)
			noErrors(t, h)
			mustDo := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}

			// 1. Separate frames between inputs (Table 3 core guarantee).
			mustDo(h.Click("root/c1/cb"))
			mustDo(h.Click("root/c1/cb"))
			if !slices.Equal(cbCalls, []bool{true, true}) {
				t.Fatalf("Checkbox across-frame rejected = %v, want [true true]", cbCalls)
			}

			mustDo(h.Click("root/c1/tb"))
			mustDo(h.Click("root/c1/tb"))
			if !slices.Equal(tbCalls, []bool{true, true}) {
				t.Fatalf("Toggle button across-frame rejected = %v, want [true true]", tbCalls)
			}

			h.Focus("root/c1/sel")
			mustDo(h.Press("down"))
			mustDo(h.Press("down"))
			if !slices.Equal(selCalls, []int{1, 1}) {
				t.Fatalf("Select across-frame rejected = %v, want [1 1]", selCalls)
			}

			h.Focus("root/c1/ta")
			mustDo(h.Press("a"))
			mustDo(h.Press("a"))
			if !slices.Equal(taCalls, []int{1, 1}) {
				t.Fatalf("Select typeahead across-frame rejected = %v, want [1 1]", taCalls)
			}

			h.Focus("root/c2/sl")
			mustDo(h.Press("right"))
			mustDo(h.Press("right"))
			if !slices.Equal(sliderCalls, []float32{60, 60}) || !slices.Equal(sliderEnds, []float32{60, 60}) {
				t.Fatalf("Slider key across-frame rejected: changes=%v ends=%v, want [60 60]", sliderCalls, sliderEnds)
			}
			// Repeated pointer clicks at x for value 80 (track span=200 from x+8).
			b := mustBounds(t, h, "root/c2/sl")
			p := Point{X: b.X + sliderKnob/2 + 0.8*200, Y: b.Y + b.Height/2}
			h.do(func() {
				sendDiscreteClick(h.w, p)
			})
			h.do(func() {
				sendDiscreteClick(h.w, p)
			})
			if !slices.Equal(sliderCalls, []float32{60, 60, 80, 80}) || !slices.Equal(sliderEnds, []float32{60, 60, 80, 80}) {
				t.Fatalf("Slider click across-frame rejected: changes=%v ends=%v", sliderCalls, sliderEnds)
			}

			h.Focus("root/c2/rs/start")
			mustDo(h.Press("right"))
			mustDo(h.Press("right"))
			h.Focus("root/c2/rs/end")
			mustDo(h.Press("left"))
			mustDo(h.Press("left"))
			wantRange := [][2]float32{{30, 80}, {30, 80}, {20, 70}, {20, 70}}
			if !slices.Equal(rangeCalls, wantRange) || !slices.Equal(rangeEnds, wantRange) {
				t.Fatalf("RangeSlider across-frame rejected: changes=%v ends=%v, want %v", rangeCalls, rangeEnds, wantRange)
			}

			h.Focus("root/c2/list")
			mustDo(h.Press("down"))
			mustDo(h.Press("down"))
			if !slices.Equal(listCalls, []int{1, 1}) {
				t.Fatalf("List across-frame rejected = %v, want [1 1]", listCalls)
			}

			// GridView decouples focus cell from controlled Selected (ADR-037 §4):
			// KeyRight advances focus 0->1, and repeating Space at cell 1 reads display Selected(0) -> [1 1 1].
			h.Focus("root/c2/grid")
			mustDo(h.Press("right"))
			mustDo(h.Press("space"))
			mustDo(h.Press("space"))
			if !slices.Equal(gridCalls, []int{1, 1, 1}) {
				t.Fatalf("GridView across-frame rejected = %v, want [1 1 1]", gridCalls)
			}

			h.Focus("root/c2/sp/a-divider")
			mustDo(h.Press("right"))
			mustDo(h.Press("right"))
			if !slices.Equal(splitChanges, []float32{110, 110}) || !slices.Equal(splitEnds, []float32{110, 110}) {
				t.Fatalf("Split across-frame rejected: changes=%v ends=%v, want [110 110]", splitChanges, splitEnds)
			}

			// 2. Same-frame burst when Observed rejects mutation also sees display values.
			cbCalls, tbCalls, selCalls, listCalls = nil, nil, nil, nil
			sliderCalls, sliderEnds, splitChanges, splitEnds = nil, nil, nil, nil
			rangeCalls, rangeEnds = nil, nil
			h.do(func() {
				cbPt := elementCenter(t, h.w, "root/c1/cb")
				sendDiscreteClick(h.w, cbPt)
				sendDiscreteClick(h.w, cbPt)
				tbPt := elementCenter(t, h.w, "root/c1/tb")
				sendDiscreteClick(h.w, tbPt)
				sendDiscreteClick(h.w, tbPt)
				h.w.setFocus("root/c1/sel", true)
				sendDiscreteKey(h.w, "down", 0, false)
				sendDiscreteKey(h.w, "down", 0, false)
				h.w.setFocus("root/c2/sl", true)
				sendDiscreteKey(h.w, "right", 0, false)
				sendDiscreteKey(h.w, "right", 0, false)
				h.w.setFocus("root/c2/rs/start", true)
				sendDiscreteKey(h.w, "right", 0, false)
				sendDiscreteKey(h.w, "right", 0, false)
				h.w.setFocus("root/c2/list", true)
				sendDiscreteKey(h.w, "down", 0, false)
				sendDiscreteKey(h.w, "down", 0, false)
				h.w.setFocus("root/c2/sp/a-divider", true)
				sendDiscreteKey(h.w, "right", 0, false)
				sendDiscreteKey(h.w, "right", 0, false)
			})
			if !slices.Equal(cbCalls, []bool{true, true}) ||
				!slices.Equal(tbCalls, []bool{true, true}) ||
				!slices.Equal(selCalls, []int{1, 1}) ||
				!slices.Equal(sliderCalls, []float32{60, 60}) ||
				!slices.Equal(rangeCalls, [][2]float32{{30, 80}, {30, 80}}) ||
				!slices.Equal(listCalls, []int{1, 1}) ||
				!slices.Equal(splitChanges, []float32{110, 110}) {
				t.Fatalf("Observed same-frame rejected mismatch: cb=%v tb=%v sel=%v sl=%v rs=%v list=%v sp=%v",
					cbCalls, tbCalls, selCalls, sliderCalls, rangeCalls, listCalls, splitChanges)
			}
			noErrors(t, h)
		})

		t.Run("Observed_component_skips_build_and_rejects_consistently", func(t *testing.T) {
			tick := &Value[int]{}
			log := &discreteTable3Log{}
			discreteTable3Logs[0] = log
			defer func() { discreteTable3Logs[0] = nil }()

			v := newView(func(cx *Cx) Element {
				_ = tick.Get(cx)
				return Div().ID("root").Child(&discreteTable3Comp{
					LogIndex:   0,
					Checked:    false,
					SliderVal:  50,
					RangeStart: 20,
					RangeEnd:   80,
				})
			})
			h := headless(t, v)
			noErrors(t, h)
			if !h.w.verifyNotify && log.builds != 1 {
				t.Fatalf("initial compBuilds = %d, want 1", log.builds)
			}
			if !h.w.verifying() && len(h.w.skipSlots) != 1 {
				t.Fatalf("expected 1 skipSlot for Observed component, got %d", len(h.w.skipSlots))
			}

			// Unrelated parent rebuild skips Observed component Build while retaining unchanged props.
			h.do(func() { tick.Set(1) })
			if !h.w.verifyNotify && log.builds != 1 {
				t.Fatalf("comp rebuilt on unrelated parent update: %d", log.builds)
			}

			h.Click("root/cb")
			h.Click("root/cb")
			h.Click("root/tb")
			h.Click("root/tb")
			h.Focus("root/sl")
			h.Press("right")
			h.Press("right")
			h.Focus("root/rs/start")
			h.Press("right")
			h.Press("right")

			if !h.w.verifyNotify && log.builds != 1 {
				t.Fatalf("Observed component rebuilt on rejected inputs: %d", log.builds)
			}
			if !slices.Equal(log.cbCalls, []bool{true, true}) ||
				!slices.Equal(log.tbCalls, []bool{true, true}) ||
				!slices.Equal(log.sliderCalls, []float32{60, 60}) ||
				!slices.Equal(log.sliderEnds, []float32{60, 60}) ||
				!slices.Equal(log.rangeCalls, [][2]float32{{30, 80}, {30, 80}}) ||
				!slices.Equal(log.rangeEnds, [][2]float32{{30, 80}, {30, 80}}) {
				t.Fatalf("Observed component rejected mismatch: %+v", log)
			}

			// Select and List inside a scalar Observed component skip Build on parent rebuilds and read displayed values.
			tick2 := &Value[int]{}
			log2 := &discreteTable3Log{}
			discreteTable3Logs[1] = log2
			defer func() { discreteTable3Logs[1] = nil }()
			hs := headless(t, newView(func(cx *Cx) Element {
				_ = tick2.Get(cx)
				return Div().ID("box").Child(&discreteTable3SelectListComp{
					LogIndex:     1,
					Selected:     0,
					ListSelected: 0,
				})
			}))
			if !hs.w.verifyNotify && log2.selBuilds == 0 {
				t.Fatalf("initial selBuilds = %d, want > 0", log2.selBuilds)
			}
			initSelBuilds := log2.selBuilds
			if !hs.w.verifying() && len(hs.w.skipSlots) != 1 {
				t.Fatalf("expected 1 skipSlot for Observed Select/List component, got %d", len(hs.w.skipSlots))
			}
			hs.do(func() { tick2.Set(1) })
			if !hs.w.verifyNotify && log2.selBuilds != initSelBuilds {
				t.Fatalf("Select/List comp rebuilt on unrelated parent update: %d -> %d", initSelBuilds, log2.selBuilds)
			}
			hs.Focus("box/sel")
			hs.Press("down")
			hs.Press("down")
			hs.Focus("box/list")
			hs.Press("down")
			hs.Press("down")
			if !hs.w.verifyNotify && log2.selBuilds != initSelBuilds {
				t.Fatalf("Observed Select/List component rebuilt on rejected inputs: %d -> %d", initSelBuilds, log2.selBuilds)
			}
			if !slices.Equal(log2.selCalls, []int{1, 1}) || !slices.Equal(log2.listCalls, []int{1, 1}) {
				t.Fatalf("Observed Select/List component rejected: sel=%v list=%v, want [1 1]", log2.selCalls, log2.listCalls)
			}
			noErrors(t, hs)
			noErrors(t, h)
		})
	})
}

func TestDiscreteInputOnChangeEndAndDragLifecycle(t *testing.T) {
	dragOf := func(st *elemState) *sliderDragState {
		if st == nil {
			return nil
		}
		d, _ := st.comp.(*sliderDragState)
		return d
	}
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Run("Slider_endOnly_drag_clears_before_discrete_key", func(t *testing.T) {
			var ends []float32
			v := &discreteObservedView{render: func(*Cx) Element {
				return Slider("s", 10, 0, 100).Step(10).Width(216).
					OnChangeEnd(func(_ *Cx, val float32) { ends = append(ends, val) })
			}}
			h := headless(t, v)
			bs := mustBounds(t, h, "s")
			h.do(func() {
				y := bs.Y + bs.Height/2
				xFor := func(val float32) float32 { return bs.X + sliderKnob/2 + val/100*200 }
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: xFor(70), Y: y, Button: platform.ButtonLeft, Clicks: 1})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: xFor(80), Y: y, Button: platform.ButtonLeft})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: xFor(70), Y: y, Button: platform.ButtonLeft})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: xFor(80), Y: y, Button: platform.ButtonLeft})
				if d := dragOf(h.w.states["s"]); d == nil || d.values[0] != 80 {
					t.Fatalf("active drag state = %+v, want 80", d)
				}
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: xFor(80), Y: y, Button: platform.ButtonLeft})
				if d := dragOf(h.w.states["s"]); d != nil {
					t.Fatalf("drag state not cleared on PointerUp: %+v", d)
				}
			})
			// Subsequent discrete key must read display value (10 + 10 = 20), not stale drag 80.
			h.Focus("s")
			h.Press("right")
			if !slices.Equal(ends, []float32{80, 20}) {
				t.Fatalf("Slider endOnly ends = %v, want [80 20]", ends)
			}
			noErrors(t, h)
		})

		t.Run("RangeSlider_met_thumbs_endOnly_drag_and_key", func(t *testing.T) {
			var ends [][2]float32
			v := &discreteObservedView{render: func(*Cx) Element {
				return RangeSlider("rs", 50, 50, 0, 100).Step(10).Width(216).
					OnChangeEnd(func(_ *Cx, a, b float32) { ends = append(ends, [2]float32{a, b}) })
			}}
			h := headless(t, v)
			br := mustBounds(t, h, "rs")
			h.do(func() {
				y := br.Y + br.Height/2
				xFor := func(val float32) float32 { return br.X + sliderKnob/2 + val/100*200 }
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: xFor(50), Y: y, Button: platform.ButtonLeft, Clicks: 1})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: xFor(80), Y: y, Button: platform.ButtonLeft})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: xFor(70), Y: y, Button: platform.ButtonLeft})
				if d := dragOf(h.w.states["rs"]); d == nil || d.values != [2]float32{50, 70} {
					t.Fatalf("active range drag state = %+v, want [50 70]", d)
				}
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: xFor(70), Y: y, Button: platform.ButtonLeft})
				if st := h.w.states["rs"]; st != nil && (dragOf(st) != nil || st.thumb != rangeThumbNone) {
					t.Fatalf("range drag state not cleared on PointerUp: %+v", st)
				}
			})
			h.Focus("rs/end")
			h.Press("right")
			if want := [][2]float32{{50, 70}, {50, 60}}; !slices.Equal(ends, want) {
				t.Fatalf("RangeSlider met thumbs ends = %v, want %v", ends, want)
			}
			noErrors(t, h)
		})

		t.Run("Drag_cancel_by_disabled_unload_replace_and_hide", func(t *testing.T) {
			// 1. Disabled mid-drag fires OnChangeEnd and clears transient drag state in comp.
			dis := &Value[bool]{}
			var disEnds []float32
			hd := headless(t, newView(func(cx *Cx) Element {
				return Slider("s", 10, 0, 100).Step(10).Width(216).Disabled(dis.Get(cx)).
					OnChangeEnd(func(_ *Cx, val float32) { disEnds = append(disEnds, val) })
			}))
			bd := mustBounds(t, hd, "s")
			hd.do(func() {
				x70 := bd.X + sliderKnob/2 + 0.7*200
				y := bd.Y + bd.Height/2
				hd.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: x70, Y: y, Button: platform.ButtonLeft, Clicks: 1})
				hd.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: x70, Y: y, Button: platform.ButtonLeft})
			})
			hd.do(func() { dis.Set(true) })
			hd.do(func() {
				if st := hd.w.states["s"]; st != nil && (dragOf(st) != nil || st.thumb != rangeThumbNone) {
					t.Fatalf("disabled mid-drag retained slider state: %+v", st)
				}
				dis.Set(false)
			})
			hd.Focus("s")
			hd.Press("right")
			if !slices.Equal(disEnds, []float32{70, 20}) {
				t.Fatalf("disabled mid-drag ends = %v, want [70 20]", disEnds)
			}
			noErrors(t, hd)

			// 2. Unloaded mid-drag preserves cancelState for OnChangeEnd and prunes w.states.
			show := &Value[bool]{value: true}
			var unloadEnds []float32
			hu := headless(t, newView(func(cx *Cx) Element {
				if !show.Get(cx) {
					return Div().ID("root")
				}
				return Div().ID("root").Child(Slider("s", 10, 0, 100).Step(10).Width(216).
					OnChangeEnd(func(_ *Cx, val float32) { unloadEnds = append(unloadEnds, val) }))
			}))
			bu := mustBounds(t, hu, "root/s")
			hu.do(func() {
				x70 := bu.X + sliderKnob/2 + 0.7*200
				y := bu.Y + bu.Height/2
				hu.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: x70, Y: y, Button: platform.ButtonLeft, Clicks: 1})
				hu.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: x70, Y: y, Button: platform.ButtonLeft})
			})
			hu.do(func() { show.Set(false) })
			hu.do(func() {
				if _, ok := hu.w.states["root/s"]; ok {
					t.Fatal("unloaded slider leaked entry in w.states")
				}
			})
			if !slices.Equal(unloadEnds, []float32{70}) {
				t.Fatalf("unloaded mid-drag ends = %v, want [70]", unloadEnds)
			}
			noErrors(t, hu)

			// 3. Same ID replaced by non-draggable element clears slider drag state.
			isSlider := &Value[bool]{value: true}
			hr := headless(t, newView(func(cx *Cx) Element {
				if isSlider.Get(cx) {
					return Slider("s", 10, 0, 100).Step(10).Width(216)
				}
				return Div().ID("s").Width(216).Height(20)
			}))
			brp := mustBounds(t, hr, "s")
			hr.do(func() {
				x70 := brp.X + sliderKnob/2 + 0.7*200
				hr.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: x70, Y: brp.Y + brp.Height/2, Button: platform.ButtonLeft, Clicks: 1})
			})
			hr.do(func() { isSlider.Set(false) })
			hr.do(func() {
				if st := hr.w.states["s"]; st != nil && (dragOf(st) != nil || st.thumb != rangeThumbNone) {
					t.Fatalf("non-draggable replacement retained slider state: %+v", st)
				}
			})
			noErrors(t, hr)

			// 3b. Same ID replaced mid-drag by disabled Tabs preserves *tabsState and fires fallback OnChangeEnd cleanly.
			tabMode := &Value[bool]{}
			var tabReplaceEnds []float32
			ht := headless(t, newView(func(cx *Cx) Element {
				if !tabMode.Get(cx) {
					return Slider("s", 10, 0, 100).Step(10).Width(216).
						OnChangeEnd(func(_ *Cx, val float32) { tabReplaceEnds = append(tabReplaceEnds, val) })
				}
				return Tabs("s", "a").Disabled(true).Add(Tab("a", "A"), Tab("b", "B"))
			}))
			btp := mustBounds(t, ht, "s")
			ht.do(func() {
				x70 := btp.X + sliderKnob/2 + 0.7*200
				ht.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: x70, Y: btp.Y + btp.Height/2, Button: platform.ButtonLeft, Clicks: 1})
			})
			ht.do(func() { tabMode.Set(true) })
			ht.do(func() {
				st := ht.w.states["s"]
				if st == nil {
					t.Fatal("missing tabs state after same-ID replacement")
				}
				if _, ok := st.comp.(*tabsState); !ok {
					t.Fatalf("clearSliderDrag disturbed non-slider comp state: %T", st.comp)
				}
				if dragOf(st) != nil || st.thumb != rangeThumbNone {
					t.Fatalf("retained slider drag state on Tabs replacement: %+v", st)
				}
			})
			if len(tabReplaceEnds) != 1 {
				t.Fatalf("replaced mid-drag OnChangeEnd count = %d, want 1", len(tabReplaceEnds))
			}
			noErrors(t, ht)

			// 4. Hiding window mid-drag clears capture and slider drag state.
			hh := headless(t, newView(func(*Cx) Element {
				return Slider("s", 10, 0, 100).Step(10).Width(216)
			}))
			bh := mustBounds(t, hh, "s")
			hh.do(func() {
				x70 := bh.X + sliderKnob/2 + 0.7*200
				hh.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: x70, Y: bh.Y + bh.Height/2, Button: platform.ButtonLeft, Clicks: 1})
				hh.Window().Hide()
				if hh.w.interact.captureID() != "" {
					t.Fatalf("hide retained capture %q", hh.w.interact.captureID())
				}
				if st := hh.w.states["s"]; st != nil && (dragOf(st) != nil || st.thumb != rangeThumbNone) {
					t.Fatalf("hide retained slider state: %+v", st)
				}
			})
			noErrors(t, hh)
		})

		t.Run("Hot_replace_slider_rangeslider_div_drag_isolation", func(t *testing.T) {
			// 1. Slider -> RangeSlider mid-drag cancels old drag and isolates drag state.
			mode := &Value[int]{value: 0} // 0=Slider, 1=RangeSlider, 2=Div.OnDrag, 3=RoleGroup+OnDrag+Slider
			var slEnds []float32
			var rsEnds [][2]float32
			var divPhases, groupDivPhases []DragPhase
			h := headless(t, newView(func(cx *Cx) Element {
				switch mode.Get(cx) {
				case 0:
					return Slider("s", 10, 0, 100).Step(10).Width(216).
						OnChangeEnd(func(_ *Cx, val float32) { slEnds = append(slEnds, val) })
				case 1:
					return RangeSlider("s", 20, 80, 0, 100).Step(10).Width(216).
						OnChangeEnd(func(_ *Cx, a, b float32) { rsEnds = append(rsEnds, [2]float32{a, b}) })
				case 3:
					return Div().ID("s").Role(RoleGroup).Width(216).Height(20).OnDrag(func(_ *Cx, e DragEvent) {
						groupDivPhases = append(groupDivPhases, e.Phase)
					}).Child(Slider("thumb", 50, 0, 100).Width(216))
				default:
					return Div().ID("s").Width(216).Height(20).OnDrag(func(_ *Cx, e DragEvent) {
						divPhases = append(divPhases, e.Phase)
					})
				}
			}))
			bs := mustBounds(t, h, "s")
			xFor := func(val float32) float32 { return bs.X + sliderKnob/2 + val/100*200 }
			y := bs.Y + bs.Height/2
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: xFor(70), Y: y, Button: platform.ButtonLeft, Clicks: 1})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: xFor(80), Y: y, Button: platform.ButtonLeft})
			})
			h.do(func() { mode.Set(1) })
			h.do(func() {
				if h.w.interact.captureID() != "" {
					t.Fatalf("Slider -> RangeSlider retained capture %q", h.w.interact.captureID())
				}
				if d := dragOf(h.w.states["s"]); d != nil {
					t.Fatalf("Slider -> RangeSlider leaked drag state: %+v", d)
				}
				// Mid-air Move/Up must not deliver to newly mounted RangeSlider.
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: xFor(30), Y: y, Button: platform.ButtonLeft})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: xFor(30), Y: y, Button: platform.ButtonLeft})
			})
			if !slices.Equal(slEnds, []float32{80}) || len(rsEnds) != 0 {
				t.Fatalf("Slider -> RangeSlider: slEnds=%v rsEnds=%v", slEnds, rsEnds)
			}

			// 2. RangeSlider -> Slider mid-drag isolates drag state cleanly.
			br := mustBounds(t, h, "s")
			y = br.Y + br.Height/2
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: xFor(20), Y: y, Button: platform.ButtonLeft, Clicks: 1})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: xFor(40), Y: y, Button: platform.ButtonLeft})
			})
			h.do(func() { mode.Set(0) })
			h.do(func() {
				if h.w.interact.captureID() != "" || dragOf(h.w.states["s"]) != nil {
					t.Fatalf("RangeSlider -> Slider leaked capture=%q state=%+v", h.w.interact.captureID(), h.w.states["s"])
				}
			})
			if !slices.Equal(rsEnds, [][2]float32{{40, 80}}) {
				t.Fatalf("RangeSlider -> Slider rsEnds=%v, want [[40 80]]", rsEnds)
			}

			// 3. Slider -> Div.OnDrag mid-drag cancels Slider and clears any stale slider state on PointerUp.
			bs = mustBounds(t, h, "s")
			y = bs.Y + bs.Height/2
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: xFor(60), Y: y, Button: platform.ButtonLeft, Clicks: 1})
			})
			h.do(func() { mode.Set(2) })
			h.do(func() {
				if h.w.interact.captureID() != "" {
					t.Fatalf("Slider -> Div.OnDrag retained capture %q", h.w.interact.captureID())
				}
				if len(divPhases) != 0 {
					t.Fatalf("Div.OnDrag received stale drag phases: %v", divPhases)
				}
				// Even if comp had a stale sliderDragState injected before Div.OnDrag PointerUp, release clears it.
				st := h.w.state("s")
				st.comp = &sliderDragState{values: [2]float32{55, 0}}
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: xFor(50), Y: y, Button: platform.ButtonLeft, Clicks: 1})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: xFor(50), Y: y, Button: platform.ButtonLeft})
				if d := dragOf(h.w.states["s"]); d != nil {
					t.Fatalf("Div.OnDrag PointerUp left stale sliderDragState: %+v", d)
				}
			})

			// 4. RangeSlider -> Div.Role(RoleGroup).OnDrag with embedded Slider cancels old RangeSlider drag.
			rsEnds = nil
			h.do(func() { mode.Set(1) })
			br = mustBounds(t, h, "s")
			y = br.Y + br.Height/2
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: xFor(20), Y: y, Button: platform.ButtonLeft, Clicks: 1})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: xFor(40), Y: y, Button: platform.ButtonLeft})
			})
			h.do(func() { mode.Set(3) })
			h.do(func() {
				if st := h.w.states["s"]; h.w.interact.captureID() != "" || (st != nil && (dragOf(st) != nil || st.thumb != rangeThumbNone)) {
					t.Fatalf("RangeSlider -> RoleGroup+OnDrag+Slider leaked capture=%q st=%+v", h.w.interact.captureID(), st)
				}
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: xFor(60), Y: y, Button: platform.ButtonLeft})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: xFor(60), Y: y, Button: platform.ButtonLeft})
			})
			if !slices.Equal(rsEnds, [][2]float32{{40, 80}}) || len(groupDivPhases) != 0 {
				t.Fatalf("RangeSlider -> RoleGroup+OnDrag+Slider: rsEnds=%v groupDivPhases=%v", rsEnds, groupDivPhases)
			}
			noErrors(t, h)
		})

		for _, surface := range []string{"Dialog", "Sheet"} {
			t.Run(surface+"_interrupts_RangeSlider_drag", func(t *testing.T) {
				var open bool
				var changes, ends [][2]float32
				v := newView(func(*Cx) Element {
					root := Div().Column().Child(RangeSlider("rs", 20, 80, 0, 100).Step(10).Width(216).
						OnChange(func(_ *Cx, a, b float32) { changes = append(changes, [2]float32{a, b}) }).
						OnChangeEnd(func(_ *Cx, a, b float32) { ends = append(ends, [2]float32{a, b}) }))
					if open {
						if surface == "Dialog" {
							root.Child(Dialog("modal").Title("Paused").Confirm("OK", func(*Cx) {}))
						} else {
							root.Child(Sheet("modal").Modal(true).Title("Paused").OnDismiss(func(*Cx) {}))
						}
					}
					return root
				})
				h := headless(t, v)
				b := mustBounds(t, h, "rs")
				x, y := b.X+sliderKnob/2, b.Center().Y
				h.PressAt(x+40, y)
				h.MoveAt(x+80, y)
				want := [][2]float32{{40, 80}}
				if !slices.Equal(changes, want) || len(ends) != 0 || h.w.interact.captureID() != "rs" {
					t.Fatalf("before modal: changes %v ends %v capture %q", changes, ends, h.w.interact.captureID())
				}
				update(h, v, func() { open = true })
				check := func() {
					t.Helper()
					st := h.w.states["rs"]
					if !slices.Equal(changes, want) || !slices.Equal(ends, want) || h.w.interact.captureID() != "" ||
						st == nil || st.pressed || dragOf(st) != nil || st.thumb != rangeThumbNone {
						t.Fatalf("modal: changes %v ends %v capture %q state %+v", changes, ends, h.w.interact.captureID(), st)
					}
				}
				check()
				h.MoveAt(x+120, y)
				h.ReleaseAt(x+140, y)
				check()
				noErrors(t, h)
			})
		}

		t.Run("Cross_window_modal_interrupts_RangeSlider_drag_preserving_last_value", func(t *testing.T) {
			var ends [][2]float32
			h := headless(t, newView(func(*Cx) Element {
				return RangeSlider("rs", 20, 80, 0, 100).Step(10).Width(216).
					OnChangeEnd(func(_ *Cx, a, b float32) { ends = append(ends, [2]float32{a, b}) })
			}))
			br := mustBounds(t, h, "rs")
			xFor := func(val float32) float32 { return br.X + sliderKnob/2 + val/100*200 }
			y := br.Y + br.Height/2
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: xFor(20), Y: y, Button: platform.ButtonLeft, Clicks: 1})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: xFor(40), Y: y, Button: platform.ButtonLeft})
			})
			var modalChild *Window
			h.Run(func(a *App) {
				modalChild = a.OpenWindow(WindowOptions{
					Title: "Modal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
				}, newView(func(*Cx) Element { return Div() }))
			})
			if !slices.Equal(ends, [][2]float32{{40, 80}}) {
				t.Fatalf("modal interrupt RangeSlider OnChangeEnd = %v, want [[40 80]]", ends)
			}
			h.do(func() {
				if st := h.w.states["rs"]; h.w.interact.captureID() != "" || (st != nil && (dragOf(st) != nil || st.thumb != rangeThumbNone)) {
					t.Fatalf("modal interrupt left capture=%q st=%+v", h.w.interact.captureID(), st)
				}
			})
			if modalChild != nil {
				modalChild.Close()
			}
			noErrors(t, h)
		})

		t.Run("RangeSlider_across_frame_drag_preserves_app_update_to_other_thumb", func(t *testing.T) {
			rsStart := &Value[float32]{value: 20}
			rsEnd := &Value[float32]{value: 80}
			var changes, ends [][2]float32
			h := headless(t, newView(func(cx *Cx) Element {
				return RangeSlider("rs", rsStart.Get(cx), rsEnd.Get(cx), 0, 100).Step(10).Width(216).
					OnChange(func(_ *Cx, a, b float32) {
						rsStart.Set(a)
						rsEnd.Set(b)
						changes = append(changes, [2]float32{a, b})
					}).
					OnChangeEnd(func(_ *Cx, a, b float32) {
						ends = append(ends, [2]float32{a, b})
					})
			}))
			br := mustBounds(t, h, "rs")
			xFor := func(val float32) float32 { return br.X + sliderKnob/2 + val/100*200 }
			y := br.Y + br.Height/2
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: xFor(20), Y: y, Button: platform.ButtonLeft, Clicks: 1})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: xFor(30), Y: y, Button: platform.ButtonLeft})
			})
			// App concurrently moves the untouched end thumb down to 60 across frame, then drag continues to 40.
			h.do(func() { rsEnd.Set(60) })
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: xFor(40), Y: y, Button: platform.ButtonLeft})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: xFor(40), Y: y, Button: platform.ButtonLeft})
			})
			if wantC := [][2]float32{{30, 80}, {40, 60}}; !slices.Equal(changes, wantC) {
				t.Fatalf("RangeSlider across-frame changes = %v, want %v", changes, wantC)
			}
			if wantE := [][2]float32{{40, 60}}; !slices.Equal(ends, wantE) {
				t.Fatalf("RangeSlider across-frame ends = %v, want %v", ends, wantE)
			}

			// Zero-span fallback clamps dragged thumb against app-updated other thumb (no inverted range).
			ends = nil
			hzStart := &Value[float32]{value: 40}
			hzEnd := &Value[float32]{value: 90}
			zero := &Value[bool]{}
			hz := headless(t, newView(func(cx *Cx) Element {
				w := float32(216)
				if zero.Get(cx) {
					w = sliderKnob // span == 0
				}
				return RangeSlider("rs", hzStart.Get(cx), hzEnd.Get(cx), 0, 100).Step(10).Width(w).
					OnChangeEnd(func(_ *Cx, a, b float32) { ends = append(ends, [2]float32{a, b}) })
			}))
			bz := mustBounds(t, hz, "rs")
			hz.do(func() {
				y := bz.Y + bz.Height/2
				hz.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: bz.X + sliderKnob/2 + 0.4*200, Y: y, Button: platform.ButtonLeft, Clicks: 1})
				hz.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: bz.X + sliderKnob/2 + 0.7*200, Y: y, Button: platform.ButtonLeft})
			})
			hz.do(func() {
				hzEnd.Set(50) // app moves end to 50 (< active dragged start 70)
				zero.Set(true)
			})
			hz.do(func() {
				hz.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: bz.X, Y: bz.Y + bz.Height/2, Button: platform.ButtonLeft})
			})
			if !slices.Equal(ends, [][2]float32{{50, 50}}) {
				t.Fatalf("zero-span RangeSlider clamp ends = %v, want [[50 50]]", ends)
			}

			// Zero-span branch also clamps against updated [min, max] bounds.
			ends = nil
			hmStart := &Value[float32]{value: 20}
			hmEnd := &Value[float32]{value: 80}
			hmMin := &Value[float32]{value: 0}
			hmMax := &Value[float32]{value: 100}
			hmZero := &Value[bool]{}
			hm := headless(t, newView(func(cx *Cx) Element {
				w := float32(216)
				if hmZero.Get(cx) {
					w = sliderKnob // span == 0
				}
				return RangeSlider("rs", hmStart.Get(cx), hmEnd.Get(cx), hmMin.Get(cx), hmMax.Get(cx)).Step(10).Width(w).
					OnChangeEnd(func(_ *Cx, a, b float32) { ends = append(ends, [2]float32{a, b}) })
			}))
			bm := mustBounds(t, hm, "rs")
			hm.do(func() {
				y := bm.Y + bm.Height/2
				hm.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: bm.X + sliderKnob/2 + 0.2*200, Y: y, Button: platform.ButtonLeft, Clicks: 1})
				hm.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: bm.X + sliderKnob/2 + 0.1*200, Y: y, Button: platform.ButtonLeft})
			})
			hm.do(func() {
				hmMin.Set(30) // raise min above dragged start (10)
				hmZero.Set(true)
			})
			hm.do(func() {
				hm.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: bm.X, Y: bm.Y + bm.Height/2, Button: platform.ButtonLeft})
			})
			if !slices.Equal(ends, [][2]float32{{30, 80}}) {
				t.Fatalf("zero-span raised min clamp ends = %v, want [[30 80]]", ends)
			}
			// Symmetrically lowering max clamps active end drag down to new max.
			ends = nil
			hm.do(func() {
				hmMin.Set(0)
				hmMax.Set(100)
				hmZero.Set(false)
			})
			hm.do(func() {
				y := bm.Y + bm.Height/2
				hm.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: bm.X + sliderKnob/2 + 0.8*200, Y: y, Button: platform.ButtonLeft, Clicks: 1})
				hm.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: bm.X + sliderKnob/2 + 0.9*200, Y: y, Button: platform.ButtonLeft})
			})
			hm.do(func() {
				hmMax.Set(70) // lower max below dragged end (90)
				hmZero.Set(true)
			})
			hm.do(func() {
				hm.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: bm.X, Y: bm.Y + bm.Height/2, Button: platform.ButtonLeft})
			})
			if !slices.Equal(ends, [][2]float32{{20, 70}}) {
				t.Fatalf("zero-span lowered max clamp ends = %v, want [[20 70]]", ends)
			}
			noErrors(t, hm)
			noErrors(t, hz)
			noErrors(t, h)
		})

		t.Run("Accepted_same_frame_burst_across_controls", func(t *testing.T) {
			var tbVal bool
			var rsStart, rsEnd float32 = 20, 80
			var tbCalls []bool
			var rsCalls [][2]float32
			h := headless(t, newView(func(*Cx) Element {
				return Div().Column().Gap(4).Child(
					Button("tb", "Mute").Checked(tbVal).OnToggle(func(_ *Cx, b bool) {
						tbVal = b
						tbCalls = append(tbCalls, b)
					}),
					RangeSlider("rs", rsStart, rsEnd, 0, 100).Step(10).Width(216).OnChange(func(_ *Cx, a, b float32) {
						rsStart, rsEnd = a, b
						rsCalls = append(rsCalls, [2]float32{a, b})
					}),
				)
			}))
			h.do(func() {
				tbPt := elementCenter(t, h.w, "tb")
				sendDiscreteClick(h.w, tbPt)
				sendDiscreteClick(h.w, tbPt)
				h.w.setFocus("rs/start", true)
				sendDiscreteKey(h.w, "right", 0, false)
				sendDiscreteKey(h.w, "right", 0, false)
			})
			if tbVal || !slices.Equal(tbCalls, []bool{true, false}) {
				t.Fatalf("toggle button burst = %v (val=%v), want [true false]", tbCalls, tbVal)
			}
			if rsStart != 40 || rsEnd != 80 || !slices.Equal(rsCalls, [][2]float32{{30, 80}, {40, 80}}) {
				t.Fatalf("RangeSlider burst = %v (%v, %v), want [30 80] [40 80]", rsCalls, rsStart, rsEnd)
			}
			noErrors(t, h)
		})
	})
}

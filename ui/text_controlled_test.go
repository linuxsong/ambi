package ui

import (
	"encoding/json"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestControlledTextCaretAndUndoContinuity(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		for _, mode := range []string{"controlled", "bind"} {
			for _, kind := range []string{"TextField", "TextArea", "Editor", "SearchField", "Combobox"} {
				t.Run(mode+"/"+kind, func(t *testing.T) {
					plain := "ac"
					var bound Value[string]
					bound.Set("ac")
					opts := []string{"alpha", "beta"}

					makeWidget := func() Element {
						if mode == "bind" {
							switch kind {
							case "TextField":
								return TextField("f", "").Bind(&bound).Width(220)
							case "TextArea":
								return TextArea("f", "").Bind(&bound).Width(220).Rows(3)
							case "Editor":
								return Editor("f", "").Bind(&bound).Width(220).Rows(2)
							case "SearchField":
								return SearchField("f", "").Bind(&bound).Suggestions(opts).Width(220)
							default:
								return Combobox("f", "", opts).Bind(&bound).Width(220)
							}
						}
						onChange := func(_ *Cx, s string) { plain = s }
						switch kind {
						case "TextField":
							return TextField("f", plain).OnChange(onChange).Width(220)
						case "TextArea":
							return TextArea("f", plain).OnChange(onChange).Width(220).Rows(3)
						case "Editor":
							return Editor("f", plain).OnChange(onChange).Width(220).Rows(2)
						case "SearchField":
							return SearchField("f", plain).OnChange(onChange).Suggestions(opts).Width(220)
						default:
							return Combobox("f", plain, opts).OnChange(onChange).Width(220)
						}
					}
					current := func() string {
						if mode == "bind" {
							return bound.value
						}
						return plain
					}

					v := newView(func(*Cx) Element {
						return Div().ID("root").Column().Child(makeWidget())
					})
					h := headless(t, v)
					const id = "root/f"
					h.Focus(id)
					// Move caret between "a" and "c" (offset 1).
					must(t, h.Press("left"))
					if txt, caret, anchor := h.FieldText(id); txt != "ac" || caret != 1 || anchor != 1 {
						t.Fatalf("after left: text=%q caret=%d anchor=%d", txt, caret, anchor)
					}
					// Insert "b" in the middle: caret must stay at 2, not jump to end (3).
					h.Type("b")
					if txt, caret, anchor := h.FieldText(id); txt != "abc" || caret != 2 || anchor != 2 || current() != "abc" {
						t.Fatalf("mid-insert: text=%q caret=%d anchor=%d model=%q", txt, caret, anchor, current())
					}
					// Move right once then insert "!" as a distinct undo step.
					must(t, h.Press("right"))
					h.Type("!")
					if txt, caret, _ := h.FieldText(id); txt != "abc!" || caret != 4 || current() != "abc!" {
						t.Fatalf("append: text=%q caret=%d model=%q", txt, caret, current())
					}
					// Undo twice and redo once: Undo/Redo history stayed continuous across frames.
					must(t, h.Press("mod-z"))
					if txt, caret, _ := h.FieldText(id); txt != "abc" || caret != 3 || current() != "abc" {
						t.Fatalf("undo 1: text=%q caret=%d model=%q", txt, caret, current())
					}
					must(t, h.Press("mod-z"))
					if txt, caret, _ := h.FieldText(id); txt != "ac" || caret != 1 || current() != "ac" {
						t.Fatalf("undo 2: text=%q caret=%d model=%q", txt, caret, current())
					}
					must(t, h.Press("mod-shift-z"))
					if txt, caret, _ := h.FieldText(id); txt != "abc" || caret != 2 || current() != "abc" {
						t.Fatalf("redo 1: text=%q caret=%d model=%q", txt, caret, current())
					}
					noErrors(t, h)
				})
			}
		}
	})
}

func TestControlledRejectionSyncAndRebuildPreservesUndo(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		isDigits := func(s string) bool {
			for i := range len(s) {
				if s[i] < '0' || s[i] > '9' {
					return false
				}
			}
			return true
		}

		for _, scenario := range []string{"sync-observed", "rebuild-plain", "rebuild-bind-revert"} {
			t.Run(scenario, func(t *testing.T) {
				plain := "13"
				var val Value[string]
				val.Set("13")
				var errMsg Value[string]
				rejectUndo := false

				var root View
				switch scenario {
				case "sync-observed":
					root = &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
						return Div().ID("root").Column().Child(
							Observe(func(cx *Cx) Element {
								return TextField("num", val.Get(cx)).Width(200).
									OnChange(func(_ *Cx, next string) {
										if !isDigits(next) || (rejectUndo && next == "13") {
											errMsg.Set("rejected:" + next)
											return
										}
										errMsg.Set("")
										val.Set(next)
									})
							}),
							TextFrom(&errMsg).ID("err"),
						)
					}}}
				case "rebuild-plain":
					root = newView(func(*Cx) Element {
						return Div().ID("root").Column().Child(
							TextField("num", plain).Width(200).
								OnChange(func(_ *Cx, next string) {
									if !isDigits(next) || (rejectUndo && next == "13") {
										errMsg.Set("rejected:" + next)
										return
									}
									errMsg.Set("")
									plain = next
								}),
							TextFrom(&errMsg).ID("err"),
						)
					})
				case "rebuild-bind-revert":
					root = &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
						return Div().ID("root").Column().Child(
							TextField("num", "").Bind(&val).Width(200).
								OnChange(func(_ *Cx, next string) {
									if !isDigits(next) || (rejectUndo && next == "13") {
										errMsg.Set("rejected:" + next)
										val.Set("123")
										return
									}
									errMsg.Set("")
								}),
							TextFrom(&errMsg).ID("err"),
						)
					}}}
				}

				h := headless(t, root)
				const id = "root/num"
				h.Focus(id)

				// Build real undo and redo history:
				// "13" -> insert "2" at 1 => "123" -> move right, insert "4" => "1234" -> undo => "123" (undo has "13"->"123", redo has "123"->"1234").
				must(t, h.Press("left"))
				h.Type("2")
				must(t, h.Press("right"))
				h.Type("4")
				must(t, h.Press("mod-z"))
				// Move caret to middle (offset 1, between '1' and '2'), and select '2' (anchor=1, caret=2).
				must(t, h.Press("home"))
				must(t, h.Press("right"))
				must(t, h.Press("shift-right"))
				if txt, caret, anchor := h.FieldText(id); txt != "123" || caret != 2 || anchor != 1 {
					t.Fatalf("setup: text=%q caret=%d anchor=%d", txt, caret, anchor)
				}

				checkStateIntact := func(step string) {
					t.Helper()
					txt, caret, anchor := h.FieldText(id)
					if txt != "123" || caret != 2 || anchor != 1 {
						t.Fatalf("%s: text=%q caret=%d anchor=%d, want \"123\" caret=2 anchor=1", step, txt, caret, anchor)
					}
					h.do(func() {
						ed := h.w.states[id].edit
						if len(ed.undo) != 1 || len(ed.redo) != 1 {
							t.Errorf("%s: undo=%d redo=%d, want 1/1", step, len(ed.undo), len(ed.redo))
						}
					})
				}

				// 1. Rejected typing must restore text, selection, and both undo & redo stacks.
				h.Type("x")
				checkStateIntact("rejected typing")
				if got := h.Find("root/err").Label; got != "rejected:1x3" {
					t.Fatalf("sibling error text = %q, want rejected:1x3", got)
				}

				// 2. Rejected paste must restore selection and undo/redo stacks.
				h.Run(func(a *App) { _ = a.WriteClipboard(TextPackage("abc")) })
				must(t, h.Press("mod-v"))
				checkStateIntact("rejected paste")

				// 3. Rejected Agent.SetValue must restore selection and undo/redo stacks.
				c, rev := agentHello(t, h, agent.CapMutate)
				raw, _ := json.Marshal("bad")
				if _, err := c.Act(agent.ActParams{Rev: rev, Target: id, Op: agent.OpSetValue, Value: raw}); err != nil {
					t.Fatalf("Agent set_value: %v", err)
				}
				checkStateIntact("rejected Agent.SetValue")

				// 4. Rejected Undo itself must restore undo/redo stacks without losing history.
				rejectUndo = true
				must(t, h.Press("mod-z"))
				checkStateIntact("rejected undo")

				// 5. Once allowed again, Redo and Undo still replay the exact original history!
				rejectUndo = false
				must(t, h.Press("mod-shift-z"))
				if txt, _, _ := h.FieldText(id); txt != "1234" {
					t.Fatalf("redo after rejections = %q, want 1234", txt)
				}
				must(t, h.Press("mod-z"))
				must(t, h.Press("mod-z"))
				if txt, _, _ := h.FieldText(id); txt != "13" {
					t.Fatalf("undo to base after rejections = %q, want 13", txt)
				}
				noErrors(t, h)
			})
		}
	})
}

func TestControlledExternalFormatAndReset(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var val Value[string]
		val.Set("AB")
		v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Child(
				TextField("code", "").Bind(&val).Width(200).
					OnChange(func(_ *Cx, s string) {
						up := strings.ToUpper(s)
						if len(up) > 4 {
							up = up[:4]
						}
						if up != s {
							val.Set(up)
						}
					}),
			)
		}}}
		h := headless(t, v)
		const id = "root/code"
		h.Focus(id)
		// Typing lowercase triggers OnChange formatting ("ABc" -> "ABC") -> Case 2 reset.
		h.Type("c")
		if txt, caret, _ := h.FieldText(id); txt != "ABC" || caret != 3 || h.Find(id).Value != "ABC" {
			t.Fatalf("formatted: text=%q caret=%d sem=%q", txt, caret, h.Find(id).Value)
		}
		// External Value.Set resets edit state and clears undo history.
		h.Run(func(*App) { val.Set("EXT") })
		if txt, caret, _ := h.FieldText(id); txt != "EXT" || caret != 3 || h.Find(id).Value != "EXT" {
			t.Fatalf("external set: text=%q caret=%d sem=%q", txt, caret, h.Find(id).Value)
		}
		h.do(func() {
			if ed := h.w.states[id].edit; len(ed.undo) != 0 || len(ed.redo) != 0 {
				t.Errorf("external set kept stale history: undo=%d redo=%d", len(ed.undo), len(ed.redo))
			}
		})
		noErrors(t, h)
	})
}

// TestEditPendingInlineAndOverflowCapBoundaries exercises editPending's inline
// single-delta slot (cap=1), multi-edit heap spill (cap+1=2 and larger),
// maxUndo overflow rollback, multiline editLines rollback, and cross-frame reuse.
func TestEditPendingInlineAndOverflowCapBoundaries(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		text := "line1\nline2"
		accept := true
		v := newView(func(*Cx) Element {
			return Div().ID("root").Child(
				TextArea("doc", text).Width(240).Rows(4).
					OnChange(func(_ *Cx, s string) {
						if accept {
							text = s
						}
					}),
			)
		})
		h := headless(t, v)
		const id = "root/doc"
		h.Focus(id)

		// Initialize multiline editLines via accessibility text snapshot.
		h.do(func() {
			if _, ok := (*platformHandler)(h.w).TextLines(id); !ok {
				t.Error("failed to initialize editLines")
			}
		})

		// Seed 1 accepted edit + 1 undo so both undo and redo are non-empty.
		h.Type("\nline3")
		h.Type("!")
		must(t, h.Press("mod-z")) // undo "!" -> redo non-empty, text="line1\nline2\nline3"
		wantBase := text
		var baseLinesIDs []uint64
		var baseUndoLen, baseRedoLen int
		h.do(func() {
			ed := h.w.states[id].edit
			baseLinesIDs = slices.Clone(ed.lines.ids)
			baseUndoLen, baseRedoLen = len(ed.undo), len(ed.redo)
		})

		// 1. cap = 1 (inline first slot): single rejected edit before frame rebuild.
		accept = false
		h.Type("\nrejected")
		if got, _, _ := h.FieldText(id); got != wantBase {
			t.Fatalf("cap=1 rejected text = %q, want %q", got, wantBase)
		}
		h.do(func() {
			ed := h.w.states[id].edit
			if ed.pending.active || len(ed.undo) != baseUndoLen || len(ed.redo) != baseRedoLen || !slices.Equal(ed.lines.ids, baseLinesIDs) {
				t.Errorf("cap=1 state drift: pending=%v undo=%d/%d redo=%d/%d lines=%v/%v",
					ed.pending.active, len(ed.undo), baseUndoLen, len(ed.redo), baseRedoLen, ed.lines.ids, baseLinesIDs)
			}
		})

		// 2. cap + 1 = 2 (and cap + 3 = 4) burst in one turn before frame commit:
		// exercises editPending.more heap spill across push, merge, undo and redo deltas.
		h.do(func() {
			n := h.w.focusedNode()
			ed := h.w.fieldEdit(n)
			// Delta 1 (inline first): editDeltaPush
			ed.record(editTyping)
			ed.insert("\na")
			h.w.fieldChanged(n, ed)
			// Delta 2 (spills into more[0]): editDeltaMerge
			ed.record(editTyping)
			ed.insert("b")
			h.w.fieldChanged(n, ed)
			// Delta 3 (more[1]): editDeltaUndo
			if !ed.restore(&ed.undo, &ed.redo) {
				t.Error("expected undo in burst")
			}
			h.w.fieldChanged(n, ed)
			// Delta 4 (more[2]): editDeltaRedo
			if !ed.restore(&ed.redo, &ed.undo) {
				t.Error("expected redo in burst")
			}
			h.w.fieldChanged(n, ed)
			if len(ed.pending.more) != 3 {
				t.Errorf("pending.more len = %d, want 3", len(ed.pending.more))
			}
		})
		h.Settle()
		if got, _, _ := h.FieldText(id); got != wantBase {
			t.Fatalf("cap+1 burst rejected text = %q, want %q", got, wantBase)
		}
		h.do(func() {
			ed := h.w.states[id].edit
			if ed.pending.active || len(ed.undo) != baseUndoLen || len(ed.redo) != baseRedoLen || !slices.Equal(ed.lines.ids, baseLinesIDs) {
				t.Errorf("cap+1 burst drift: pending=%v undo=%d/%d redo=%d/%d lines=%v/%v",
					ed.pending.active, len(ed.undo), baseUndoLen, len(ed.redo), baseRedoLen, ed.lines.ids, baseLinesIDs)
			}
		})

		// 3. Cross-frame reuse: accept a burst, confirm clearPending, then fill undo to maxUndo=200 and reject overflow edit.
		accept = true
		h.do(func() {
			n := h.w.focusedNode()
			ed := h.w.fieldEdit(n)
			for len(ed.undo) < maxUndo {
				ed.record(editOther)
				ed.insert("x")
				h.w.fieldChanged(n, ed)
			}
		})
		h.Settle()
		var firstUndoBefore editStep
		var firstLineUndoLen int
		h.do(func() {
			ed := h.w.states[id].edit
			if len(ed.undo) != maxUndo || ed.pending.active {
				t.Fatalf("filled undo=%d pending=%v", len(ed.undo), ed.pending.active)
			}
			firstUndoBefore = ed.undo[0]
			firstLineUndoLen = len(ed.lines.undo)
		})
		fullText := text
		accept = false
		h.Type("\noverflow")
		if got, _, _ := h.FieldText(id); got != fullText {
			t.Fatalf("maxUndo overflow rollback text mismatch")
		}
		h.do(func() {
			ed := h.w.states[id].edit
			if len(ed.undo) != maxUndo || ed.undo[0].before != firstUndoBefore.before || ed.undo[0].after != firstUndoBefore.after || len(ed.lines.undo) != firstLineUndoLen {
				t.Errorf("maxUndo overflow lost oldest step: undo=%d linesUndo=%d/%d", len(ed.undo), len(ed.lines.undo), firstLineUndoLen)
			}
		})
		noErrors(t, h)
	})
}

func TestTextBindObservedAndObserveZeroOuterRender(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		for _, kind := range []string{"TextField", "TextArea", "Editor", "SearchField", "Combobox"} {
			t.Run("bind/"+kind, func(t *testing.T) {
				var val Value[string]
				val.Set("init")
				opts := []string{"alpha", "beta"}
				var observedChanges []string
				renders := 0
				sibBuilds := 0

				v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
					renders++
					onCh := func(_ *Cx, s string) {
						// Bind writes v before OnChange runs.
						if val.value != s {
							t.Errorf("Bind did not update Value before OnChange: got %q, want %q", val.value, s)
						}
						observedChanges = append(observedChanges, s)
					}
					var field Element
					switch kind {
					case "TextField":
						field = TextField("f", "").Bind(&val).OnChange(onCh).Width(200)
					case "TextArea":
						field = TextArea("f", "").Bind(&val).OnChange(onCh).Width(200).Rows(2)
					case "Editor":
						field = Editor("f", "").Bind(&val).OnChange(onCh).Width(200).Rows(2)
					case "SearchField":
						field = SearchField("f", "").Bind(&val).OnChange(onCh).Suggestions(opts).Width(200)
					default:
						field = Combobox("f", "", opts).Bind(&val).OnChange(onCh).Width(200)
					}
					return Div().ID("root").Column().Child(
						&obsSiblingComp{onBuild: func() { sibBuilds++ }},
						field,
					)
				}}}
				h := headless(t, v)
				renders0, sib0 := renders, sibBuilds
				const id = "root/f"

				h.Focus(id)
				h.Type("!")
				if val.value != "init!" || h.Find(id).Value != "init!" {
					t.Fatalf("typed: val=%q sem=%q", val.value, h.Find(id).Value)
				}
				if !h.w.verifyNotify && (renders != renders0 || sibBuilds != sib0) {
					t.Fatalf("typing re-rendered outer view or sibling: renders %d->%d, sib %d->%d", renders0, renders, sib0, sibBuilds)
				}

				// External Value.Set updates field without outer Render.
				h.Run(func(*App) { val.Set("ext") })
				if h.Find(id).Value != "ext" {
					t.Fatalf("external Set: sem=%q", h.Find(id).Value)
				}
				if !h.w.verifyNotify && (renders != renders0 || sibBuilds != sib0) {
					t.Fatalf("Value.Set re-rendered outer view or sibling: renders %d->%d, sib %d->%d", renders0, renders, sib0, sibBuilds)
				}

				// Agent.SetValue updates Bind and fires OnChange with 0 outer Render.
				c, rev := agentHello(t, h, agent.CapMutate)
				raw, _ := json.Marshal("agent-val")
				if _, err := c.Act(agent.ActParams{Rev: rev, Target: id, Op: agent.OpSetValue, Value: raw}); err != nil {
					t.Fatalf("Agent set_value: %v", err)
				}
				if val.value != "agent-val" || h.Find(id).Value != "agent-val" {
					t.Fatalf("Agent set_value: val=%q sem=%q", val.value, h.Find(id).Value)
				}
				if !slices.Equal(observedChanges, []string{"init!", "agent-val"}) {
					t.Fatalf("OnChange log = %v", observedChanges)
				}
				if !h.w.verifyNotify && renders != renders0 {
					t.Fatalf("Agent set_value re-rendered outer view: %d -> %d", renders0, renders)
				}

				// Exercise suggestion accept on Combobox and clear on SearchField with 0 outer Render.
				if kind == "Combobox" {
					must(t, h.Press("down"))
					must(t, h.Press("enter"))
					if val.value != "alpha" || h.Find(id).Value != "alpha" {
						t.Fatalf("Combobox accept: val=%q sem=%q", val.value, h.Find(id).Value)
					}
				}
				if kind == "SearchField" {
					must(t, h.Click(id+"/clear"))
					if val.value != "" || h.Find(id).Value != "" {
						t.Fatalf("SearchField clear: val=%q sem=%q", val.value, h.Find(id).Value)
					}
				}
				if !h.w.verifyNotify && renders != renders0 {
					t.Fatalf("control action re-rendered outer view: %d -> %d", renders0, renders)
				}
				noErrors(t, h)
			})
		}

		// Observed view + nested ui.Observe + .Bind(&v) and Dialog layer .Bind(&v).
		t.Run("observe-nested-and-dialog", func(t *testing.T) {
			var innerVal Value[string]
			innerVal.Set("hi")
			var dlgVal Value[string]
			dlgVal.Set("dlg")
			var open Value[bool]
			renders := 0

			v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
				renders++
				return Div().ID("root").Column().Child(
					Observe(func(cx *Cx) Element {
						return TextField("obsbind", "").Bind(&innerVal).Width(200)
					}),
					Observe(func(cx *Cx) Element {
						if !open.Get(cx) {
							return Div().ID("closed")
						}
						return Dialog("modal").Title("Edit").Content(
							Column(
								TextField("dlgbind", "").Bind(&dlgVal).Width(200),
								TextField("dlgfixed", "const").Width(200),
							),
						)
					}),
				)
			}}}
			h := headless(t, v)
			renders0 := renders

			h.Focus("root/obsbind")
			h.Type("!")
			if innerVal.value != "hi!" || h.Find("root/obsbind").Value != "hi!" {
				t.Fatalf("Observe+Bind: val=%q sem=%q", innerVal.value, h.Find("root/obsbind").Value)
			}
			if !h.w.verifyNotify && renders != renders0 {
				t.Fatalf("Observe+Bind re-rendered outer: %d -> %d", renders0, renders)
			}

			// Open Dialog containing Bind field and fixed rejected field.
			h.Run(func(*App) { open.Set(true) })
			h.Focus("root/modal/body/dlgbind")
			h.Type("2")
			if dlgVal.value != "dlg2" || h.Find("root/modal/body/dlgbind").Value != "dlg2" {
				t.Fatalf("Dialog+Bind: val=%q sem=%q", dlgVal.value, h.Find("root/modal/body/dlgbind").Value)
			}
			h.Focus("root/modal/body/dlgfixed")
			h.Type("nope")
			if txt, _, _ := h.FieldText("root/modal/body/dlgfixed"); txt != "const" {
				t.Fatalf("Dialog fixed field was not synchronously rolled back: %q", txt)
			}
			if !h.w.verifyNotify && renders != renders0 {
				t.Fatalf("Dialog edits re-rendered outer: %d -> %d", renders0, renders)
			}
			noErrors(t, h)
		})
	})
}

func TestTextBindMutualExclusionFrameError(t *testing.T) {
	for _, kind := range []string{"TextField", "TextArea", "Editor", "SearchField", "Combobox"} {
		t.Run(kind, func(t *testing.T) {
			var v Value[string]
			v.Set("bound")
			bad := false
			root := newView(func(*Cx) Element {
				if !bad {
					return Div().ID("root").Child(Text("ok").ID("safe"))
				}
				var field Element
				switch kind {
				case "TextField":
					field = TextField("f", "initial").Bind(&v)
				case "TextArea":
					field = TextArea("f", "initial").Bind(&v)
				case "Editor":
					field = Editor("f", "initial").Bind(&v)
				case "SearchField":
					field = SearchField("f", "initial").Bind(&v)
				default:
					field = Combobox("f", "initial", []string{"a"}).Bind(&v)
				}
				return Div().ID("root").Child(field)
			})
			h := headless(t, root)
			update(h, root, func() { bad = true })
			errs := h.Errors()
			if len(errs) == 0 || !strings.Contains(errs[len(errs)-1].Error(), "cannot set both initial text and Bind(Value[string])") {
				t.Fatalf("%s expected mutual-exclusion error, got %v", kind, errs)
			}
			if h.Find("root/safe") == nil {
				t.Fatalf("%s failed frame did not preserve prior frame", kind)
			}
		})
	}

	// Bind(nil) clears binding and works as an ordinary controlled field.
	val := "ok"
	h := headless(t, newView(func(*Cx) Element {
		return Div().ID("root").Child(
			TextField("f", val).Bind(nil).OnChange(func(_ *Cx, s string) { val = s }),
		)
	}))
	h.Focus("root/f")
	h.Type("!")
	if val != "ok!" {
		t.Fatalf("Bind(nil) text = %q, want ok!", val)
	}
	noErrors(t, h)
}

func TestTextPreeditDoesNotWriteBindOrOnChange(t *testing.T) {
	var val Value[string]
	val.Set("hi")
	changes := 0
	allow := false
	v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("root").Child(
			TextField("f", "").Bind(&val).Width(200).
				OnChange(func(_ *Cx, s string) {
					changes++
					if !allow {
						val.Set("hi")
					}
				}),
		)
	}}}
	h := headless(t, v)
	h.Focus("root/f")
	h.do(func() { h.w.preeditInput("nihao", 5) })
	if val.value != "hi" || changes != 0 {
		t.Fatalf("preedit leaked to Bind/OnChange: val=%q changes=%d", val.value, changes)
	}
	// Commit while rejected: rolls back cleanly without corrupting text.
	h.do(func() {
		h.w.preeditInput("", 0)
		h.w.textInput("你好")
	})
	if txt, _, _ := h.FieldText("root/f"); txt != "hi" || val.value != "hi" || changes != 1 {
		t.Fatalf("rejected commit: field=%q val=%q changes=%d", txt, val.value, changes)
	}
	// Commit while accepted.
	allow = true
	h.do(func() { h.w.textInput("你好") })
	if txt, _, _ := h.FieldText("root/f"); txt != "hi你好" || val.value != "hi你好" || changes != 2 {
		t.Fatalf("accepted commit: field=%q val=%q changes=%d", txt, val.value, changes)
	}
	noErrors(t, h)
}

func TestInternalDraftControlsInObservedView(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Run("ColorPickerHexDraft", func(t *testing.T) {
			var color Value[Color]
			color.Set(RGB(0xff0000))
			v := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
				return Div().ID("root").Child(
					ColorPicker("cp", color.Get(cx)).OnChange(func(_ *Cx, c Color) { color.Set(c) }),
				)
			}}}
			h := headless(t, v)
			const hexID = "root/cp/hex"
			h.Focus(hexID)
			must(t, h.Press("mod-a"))
			must(t, h.Press("backspace"))
			// Partial Hex drafts must not be swallowed by controlled rollback!
			for _, ch := range []string{"#", "0", "0", "f", "f", "0", "0"} {
				h.Type(ch)
			}
			if txt, _, _ := h.FieldText(hexID); txt != "#00ff00" {
				t.Fatalf("ColorPicker partial hex draft swallowed: got %q, want #00ff00", txt)
			}
			must(t, h.Press("enter"))
			if color.value != RGB(0x00ff00) {
				t.Fatalf("ColorPicker commit hex = %v, want #00ff00", color.value)
			}
			// Invalid draft stays editable and Escape reverts to canonical hex.
			must(t, h.Press("mod-a"))
			h.Type("zzz")
			if txt, _, _ := h.FieldText(hexID); txt != "zzz" {
				t.Fatalf("invalid hex draft = %q, want zzz", txt)
			}
			must(t, h.Press("enter"))
			if !h.Find(hexID).Invalid || color.value != RGB(0x00ff00) {
				t.Fatalf("invalid hex commit: invalid=%v color=%v", h.Find(hexID).Invalid, color.value)
			}
			must(t, h.Press("escape"))
			if txt, _, _ := h.FieldText(hexID); !strings.EqualFold(txt, "#00ff00") || h.Find(hexID).Invalid {
				t.Fatalf("escape revert hex: text=%q invalid=%v", txt, h.Find(hexID).Invalid)
			}
			noErrors(t, h)
		})

		t.Run("SearchableSelectAndNumberField", func(t *testing.T) {
			var sel Value[int]
			var num Value[float64]
			num.Set(10)
			v := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
				return Div().ID("root").Column().Child(
					SelectStrings("fruit", []string{"Apple", "Blueberry", "Cherry"}).SelectedKey([]string{"Apple", "Blueberry", "Cherry"}[sel.Get(cx)]).
						Searchable().Width(180).OnSelect(func(_ *Cx, _ string, item string) {
						sel.Set(slices.Index([]string{"Apple", "Blueberry", "Cherry"}, item))
					}),
					NumberField("qty", num.Get(cx)).Min(0).Max(100).Precision(1).
						OnChange(func(_ *Cx, f float64) { num.Set(f) }),
				)
			}}}
			h := headless(t, v)
			// Searchable Select in Observed view must retain query draft.
			h.Focus("root/fruit")
			must(t, h.Press("enter"))
			h.Type("er")
			optsNode := h.Find("root/fruit/options")
			if h.Find("root/fruit/search").Value != "er" || optsNode == nil || len(optsNode.Children) != 2 || optsNode.Children[0].Label != "Blueberry" {
				t.Fatalf("Observed Select search draft swallowed: %+v / %+v", h.Find("root/fruit/search"), optsNode)
			}
			must(t, h.Press("enter"))
			if sel.value != 1 {
				t.Fatalf("Observed Select chose %d, want 1", sel.value)
			}

			// NumberField partial draft in Observed view must not be swallowed.
			h.Focus("root/qty")
			must(t, h.Press("mod-a"))
			h.Type("12.")
			if txt, _, _ := h.FieldText("root/qty"); txt != "12." || num.value != 10 {
				t.Fatalf("NumberField partial draft: text=%q num=%v", txt, num.value)
			}
			h.Type("5")
			must(t, h.Press("enter"))
			if num.value != 12.5 || h.Find("root/qty").Value != "12.5" {
				t.Fatalf("NumberField commit: num=%v sem=%q", num.value, h.Find("root/qty").Value)
			}
			noErrors(t, h)
		})

		t.Run("DateFieldSegments", func(t *testing.T) {
			var date Value[Date]
			date.Set(DateOf(2026, time.May, 10))
			v := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
				return Div().ID("root").Child(
					DateField("d", date.Get(cx)).Locale(Locale{RegionalFormat: "en-US"}).
						OnChange(func(_ *Cx, d Date) { date.Set(d) }),
				)
			}}}
			h := headless(t, v)
			h.Focus("root/d/day")
			h.Type("25")
			if date.value != DateOf(2026, time.May, 25) {
				t.Fatalf("DateField segment edit = %+v", date.value)
			}
			noErrors(t, h)
		})

		t.Run("WebViewDialogPrompt", func(t *testing.T) {
			v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
				return Div().ID("root").Column().Size(400).Child(
					WebView("wv").Width(360).Height(240).URL("https://example.com"),
				)
			}}}
			h := headless(t, v)
			h.Focus(dialogHost)
			base := len(h.hostCommands(dialogHost))
			ev := webDialogEvent(platform.WebViewDialogPrompt, 7)
			ev.Origin, ev.MainFrame, ev.Default = "https://example.com", true, "init"
			h.emitHostEvent(dialogHost, ev)
			const inputID = dialogHost + "/dialog/input"
			if h.Focused() != inputID {
				t.Fatalf("prompt focus = %q, want %q", h.Focused(), inputID)
			}
			// Default text is selected; move to end then append to test partial draft retention.
			must(t, h.Press("right"))
			h.Type("-ok")
			if txt, _, _ := h.FieldText(inputID); txt != "init-ok" {
				t.Fatalf("WebViewDialog prompt draft swallowed: got %q, want init-ok", txt)
			}
			must(t, h.Press("enter"))
			wantCommands(t, hostCommandsSince(h, base), reply(7, true, "init-ok"))
			noErrors(t, h)
		})
	})
}

func TestPaintLiveSourcesExcludesTextFields(t *testing.T) {
	var val Value[string]
	val.Set("hello")
	img := NewImage(image.NewRGBA(image.Rect(0, 0, 8, 8)))
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			TextField("tf", "").Bind(&val),
			TextArea("ta", "area"),
			Editor("ed", "editor"),
			SearchField("sf", "query"),
			Combobox("cb", "combo", []string{"a", "b"}),
			NumberField("nf", 42),
			Image(img).ID("img"),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		if len(f.paintLiveSources) != 1 || f.paintLiveSources[0].n.kind != kindImage {
			t.Errorf("paintLiveSources = %+v, want only kindImage", f.paintLiveSources)
		}
		for _, id := range []string{"root/tf", "root/ta", "root/ed", "root/sf", "root/cb", "root/nf"} {
			if n := f.byID.get(id); n == nil || n.sub&subLive != 0 {
				t.Errorf("%s unexpectedly has subLive: %+v", id, n)
			}
		}
	})
}

type observedConstFieldComp struct {
	ComponentBase
	Observed
	Text string
}

func (c *observedConstFieldComp) Build(*Cx) Element {
	return TextField("f", c.Text).Width(200)
}

// TestControlledRejectionInsideMemoAndObservedChild verifies that when a
// non-Observed parent View re-renders after a rejected edit, but an enclosing
// Memo or Observed child component skips rebuilding and reuses its cached
// TextField node, buildFrame still reconciles the deferred pending snapshot
// without sticking on the rejected text or wiping Undo/Redo history.
func TestControlledRejectionInsideMemoAndObservedChild(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		for _, wrapper := range []string{"memo", "observed-child"} {
			t.Run(wrapper, func(t *testing.T) {
				text := "13"
				accept := true
				v := newView(func(*Cx) Element {
					var inner Element
					if wrapper == "memo" {
						inner = Memo(text, func(*Cx) Element {
							return TextField("f", text).Width(200).
								OnChange(func(_ *Cx, s string) {
									if accept {
										text = s
									}
								})
						})
					} else {
						inner = &observedConstFieldComp{Text: text}
					}
					return Div().ID("root").Column().Child(inner)
				})
				h := headless(t, v)
				const id = "root/f"
				h.Focus(id)

				if wrapper == "memo" {
					// Build real undo and redo history first while edits are accepted.
					must(t, h.Press("left"))
					h.Type("2")
					must(t, h.Press("right"))
					h.Type("4")
					must(t, h.Press("mod-z"))
					must(t, h.Press("home"))
					must(t, h.Press("right"))
					must(t, h.Press("shift-right"))
					if txt, caret, anchor := h.FieldText(id); txt != "123" || caret != 2 || anchor != 1 {
						t.Fatalf("setup: text=%q caret=%d anchor=%d", txt, caret, anchor)
					}

					// Now reject edits: parent View re-renders, Memo key ("123") is unchanged so Memo reuses its cached subtree.
					accept = false
					h.Type("x")
					if txt, caret, anchor := h.FieldText(id); txt != "123" || caret != 2 || anchor != 1 {
						t.Fatalf("after rejected edit in Memo: text=%q caret=%d anchor=%d, want \"123\" 2/1", txt, caret, anchor)
					}
					h.do(func() {
						ed := h.w.states[id].edit
						if len(ed.undo) != 1 || len(ed.redo) != 1 || ed.pending.active {
							t.Errorf("undo=%d redo=%d pending=%v, want 1/1/false", len(ed.undo), len(ed.redo), ed.pending.active)
						}
					})
					accept = true
					must(t, h.Press("mod-shift-z"))
					if txt, _, _ := h.FieldText(id); txt != "1234" {
						t.Fatalf("redo after Memo rejection = %q, want 1234", txt)
					}
				} else {
					// Observed child with constant prop: parent View re-renders on edit, Observed child skips Build.
					must(t, h.Press("left"))
					h.Type("x")
					if txt, caret, anchor := h.FieldText(id); txt != "13" || caret != 1 || anchor != 1 {
						t.Fatalf("after rejected edit in Observed child: text=%q caret=%d anchor=%d, want \"13\" 1/1", txt, caret, anchor)
					}
					h.do(func() {
						ed := h.w.states[id].edit
						if len(ed.undo) != 0 || len(ed.redo) != 0 || ed.pending.active {
							t.Errorf("undo=%d redo=%d pending=%v, want 0/0/false", len(ed.undo), len(ed.redo), ed.pending.active)
						}
					})
				}
				noErrors(t, h)
			})
		}
	})
}

// TestControlledDerivedTextFieldContinuityAndCutoff verifies that a TextField
// fed by a lazy Derived[string] inside an Observed view + Observe boundary
// stabilizes before deciding synchronous rollback:
//   - Identity pass-through keeps caret and Undo/Redo continuous (no spurious reset).
//   - Equal cutoff (filtering invalid input back to the prior string) rolls back
//     via the uncommitted snapshot while preserving prior caret, selection and Undo/Redo.
//   - Transforming formatting (upper-casing) resets to the formatted value.
func TestControlledDerivedTextFieldContinuityAndCutoff(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Run("identity-and-cutoff", func(t *testing.T) {
			var raw Value[string]
			raw.Set("13")
			digitsOnly := Derive(func(at ReadContext) string {
				s := raw.Get(at)
				var b strings.Builder
				for i := range len(s) {
					if s[i] >= '0' && s[i] <= '9' {
						b.WriteByte(s[i])
					}
				}
				return b.String()
			})
			outerRenders := 0
			v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
				outerRenders++
				return Div().ID("root").Column().Child(
					Observe(func(cx *Cx) Element {
						return TextField("num", digitsOnly.Get(cx)).Width(200).
							OnChange(func(_ *Cx, s string) { raw.Set(s) })
					}),
				)
			}}}
			h := headless(t, v)
			renders0 := outerRenders
			var wRenders0 int
			h.do(func() { wRenders0 = h.w.renders })
			const id = "root/num"
			h.Focus(id)

			// Valid mid-string insert through lazy Derived must keep caret and Undo history.
			must(t, h.Press("left"))
			h.Type("2")
			if txt, caret, anchor := h.FieldText(id); txt != "123" || caret != 2 || anchor != 2 {
				t.Fatalf("derived mid-insert: text=%q caret=%d anchor=%d, want \"123\" 2/2", txt, caret, anchor)
			}
			must(t, h.Press("right"))
			h.Type("4")
			must(t, h.Press("mod-z"))
			must(t, h.Press("home"))
			must(t, h.Press("right"))
			must(t, h.Press("shift-right"))
			if txt, caret, anchor := h.FieldText(id); txt != "123" || caret != 2 || anchor != 1 {
				t.Fatalf("setup: text=%q caret=%d anchor=%d", txt, caret, anchor)
			}

			// Type a non-digit replacing selection? Wait: keep '2' and insert 'x' at offset 1
			// so raw becomes "1x23", digitsOnly cuts off equally to "123"!
			must(t, h.Press("left"))
			h.Type("x")
			if txt, caret, anchor := h.FieldText(id); txt != "123" || caret != 1 || anchor != 1 {
				t.Fatalf("derived equal-cutoff rollback: text=%q caret=%d anchor=%d, want \"123\" 1/1", txt, caret, anchor)
			}
			h.do(func() {
				ed := h.w.states[id].edit
				if len(ed.undo) != 1 || len(ed.redo) != 1 || ed.pending.active {
					t.Errorf("after cutoff: undo=%d redo=%d pending=%v, want 1/1/false", len(ed.undo), len(ed.redo), ed.pending.active)
				}
			})
			// Original Undo/Redo history still replays intact.
			must(t, h.Press("mod-shift-z"))
			if txt, _, _ := h.FieldText(id); txt != "1234" {
				t.Fatalf("redo after derived cutoff = %q, want 1234", txt)
			}
			var wRenders int
			h.do(func() { wRenders = h.w.renders })
			if wRenders != wRenders0 {
				t.Fatalf("outer Observed view window renders %d -> %d, want unchanged", wRenders0, wRenders)
			}
			if !h.w.verifyNotify && outerRenders != renders0 {
				t.Fatalf("outer Observed view re-rendered %d -> %d, want unchanged", renders0, outerRenders)
			}
			noErrors(t, h)
		})

		t.Run("transform-upper", func(t *testing.T) {
			var raw Value[string]
			upper := Derive(func(at ReadContext) string { return strings.ToUpper(raw.Get(at)) })
			v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
				return Div().ID("root").Column().Child(
					Observe(func(cx *Cx) Element {
						return TextField("code", upper.Get(cx)).Width(200).
							OnChange(func(_ *Cx, s string) { raw.Set(s) })
					}),
				)
			}}}
			h := headless(t, v)
			h.Focus("root/code")
			h.Type("ab")
			if txt, caret, _ := h.FieldText("root/code"); txt != "AB" || caret != 2 {
				t.Fatalf("derived upper: text=%q caret=%d, want \"AB\" 2", txt, caret)
			}
			noErrors(t, h)
		})
	})
}

// TestControlledMultilineLazyLinesInitDuringPendingRollback regresses P1-1:
// when a multiline editor's ed.lines is nil at capturePendingBase(), lazily
// initialized via TextLines() against uncommitted multiline text while pending
// is active, and then rolled back (including after an additional same-frame
// edit), rollbackPending must realign ed.lines to p.text without panicking on
// subsequent newline edits.
func TestControlledMultilineLazyLinesInitDuringPendingRollback(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		text := "first"
		accept := false
		initLinesInOnChange := true
		var h *Headless
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextArea("ta", text).Width(240).Rows(4).
					OnChange(func(_ *Cx, s string) {
						if initLinesInOnChange {
							// Trigger lazy ed.lines initialization while pending is active
							// and ed.text holds uncommitted multi-line text.
							_, _ = (*platformHandler)(h.w).TextLines("root/ta")
						}
						if accept {
							text = s
						}
					}),
			)
		})
		h = headless(t, v)
		const id = "root/ta"
		h.Focus(id)

		// Verify ed.lines starts nil before any accessibility query.
		h.do(func() {
			if st := h.w.states[id]; st != nil && st.edit != nil && st.edit.lines != nil {
				t.Fatalf("precondition: ed.lines already initialized")
			}
		})

		// Rejected paste adds two hard breaks; OnChange lazily initializes ed.lines
		// against "first\nsecond\nthird" before rebuild rollback restores "first".
		h.Run(func(a *App) { _ = a.WriteClipboard(TextPackage("\nsecond\nthird")) })
		must(t, h.Press("mod-v"))
		if got, caret, _ := h.FieldText(id); got != "first" || caret != len("first") {
			t.Fatalf("after rollback: text=%q caret=%d, want \"first\" %d", got, caret, len("first"))
		}
		h.do(func() {
			ed := h.w.states[id].edit
			if ed.lines == nil {
				t.Fatalf("expected ed.lines to have been lazily initialized")
			}
			if got, want := len(ed.lines.ids), hardBreaks(ed.text)+1; got != want {
				t.Fatalf("len(ed.lines.ids)=%d, want %d for %q", got, want, ed.text)
			}
			if len(ed.lines.undo) != 0 || len(ed.lines.redo) != 0 {
				t.Fatalf("ed.lines undo/redo = %d/%d, want 0/0", len(ed.lines.undo), len(ed.lines.redo))
			}
		})

		// Also exercise a second same-frame edit after lazy init before rollback.
		h.do(func() {
			ed := h.w.states[id].edit
			ed.lines = nil // reset to test multi-delta pending + mid-burst lazy init
			n := h.w.presented.byID.get(id)
			ed.record(editOther)
			ed.insert("\na\nb")
			ed.finishEdit()
			_, _ = (*platformHandler)(h.w).TextLines(id)
			ed.record(editOther)
			ed.insert("\nc")
			ed.finishEdit()
			if !ed.rollbackPending("first") {
				t.Fatalf("expected rollbackPending to succeed")
			}
			if got, want := len(ed.lines.ids), hardBreaks(n.value)+1; got != want {
				t.Fatalf("multi-delta rollback len(ed.lines.ids)=%d, want %d", got, want)
			}
		})

		// Now accept newline edits: must never panic in editLines.apply.
		accept = true
		initLinesInOnChange = false
		must(t, h.Press("enter"))
		h.Type("line2")
		must(t, h.Press("enter"))
		h.Type("line3")
		if got, _, _ := h.FieldText(id); got != "first\nline2\nline3" {
			t.Fatalf("after accepted multiline edit: got %q", got)
		}
		h.do(func() {
			at, ok := (*platformHandler)(h.w).TextLines(id)
			ed := h.w.states[id].edit
			if !ok || at.Text != "first\nline2\nline3" || len(ed.lines.ids) != 3 {
				t.Fatalf("TextLines ok=%v text=%q ids=%d, want true/3", ok, at.Text, len(ed.lines.ids))
			}
		})
		noErrors(t, h)
	})
}

type nonPtrValueFieldComp struct {
	val    *Value[string]
	accept *bool
}

func (nonPtrValueFieldComp) isElement() {}
func (nonPtrValueFieldComp) component() {}

func (c nonPtrValueFieldComp) Build(cx *Cx) Element {
	return TextField("vf", c.val.Get(cx)).Width(200).
		OnChange(func(_ *Cx, s string) {
			if *c.accept {
				c.val.Set(s)
			}
		})
}

// TestControlledObservedOverlayForEachAndValueComponent regresses P1-2:
// controlled fields inside overlay ForEach (buildForEachUncached) and inside
// non-pointer value components (!cache) in an Observed view must preserve
// caret and Undo/Redo on accepted edits and roll back cleanly on rejection.
func TestControlledObservedOverlayForEachAndValueComponent(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		for _, tc := range []string{"dialog-foreach", "popover-foreach", "value-component"} {
			t.Run(tc, func(t *testing.T) {
				var val Value[string]
				val.Set("ac")
				accept := true
				var trig Ref
				items := Slice([]string{"row0"}, func(s string) string { return s })

				v := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
					var content Element
					switch tc {
					case "dialog-foreach":
						content = Dialog("dlg").Title("Edit").Content(
							Div().ID("rows").Column().Child(
								ForEach(items, func(cx *Cx, _ string) Element {
									return TextField("f", val.Get(cx)).Width(200).
										OnChange(func(_ *Cx, s string) {
											if accept {
												val.Set(s)
											}
										})
								}),
							),
						)
					case "popover-foreach":
						content = Div().Column().Child(
							Button("open", "Open").Ref(&trig),
							Popover("pop").Trigger(&trig).OnDismiss(func(*Cx) {}).Content(
								Div().ID("rows").Column().Child(
									ForEach(items, func(cx *Cx, _ string) Element {
										return TextField("f", val.Get(cx)).Width(200).
											OnChange(func(_ *Cx, s string) {
												if accept {
													val.Set(s)
												}
											})
									}),
								),
							),
						)
					case "value-component":
						content = nonPtrValueFieldComp{val: &val, accept: &accept}
					}
					return Div().ID("root").Column().Child(content)
				}}}
				h := headless(t, v)
				var id string
				switch tc {
				case "dialog-foreach":
					id = "root/dlg/body/rows/row0/f"
				case "popover-foreach":
					id = "root/pop/rows/row0/f"
				case "value-component":
					id = "root/vf"
				}
				h.Focus(id)

				// Mid-string insert must keep caret at 2 and keep Undo/Redo history.
				must(t, h.Press("left"))
				h.Type("b")
				if txt, caret, anchor := h.FieldText(id); txt != "abc" || caret != 2 || anchor != 2 || val.value != "abc" {
					t.Fatalf("mid-insert: text=%q caret=%d anchor=%d val=%q", txt, caret, anchor, val.value)
				}
				must(t, h.Press("right"))
				h.Type("!")
				must(t, h.Press("mod-z"))
				if txt, caret, _ := h.FieldText(id); txt != "abc" || caret != 3 {
					t.Fatalf("after undo: text=%q caret=%d, want \"abc\" 3", txt, caret)
				}

				// Rejection must roll back without losing caret or Undo/Redo history.
				must(t, h.Press("left"))
				accept = false
				h.Type("x")
				if txt, caret, anchor := h.FieldText(id); txt != "abc" || caret != 2 || anchor != 2 {
					t.Fatalf("after rejection: text=%q caret=%d anchor=%d, want \"abc\" 2/2", txt, caret, anchor)
				}
				h.do(func() {
					ed := h.w.states[id].edit
					if len(ed.undo) != 1 || len(ed.redo) != 1 {
						t.Errorf("undo=%d redo=%d, want 1/1", len(ed.undo), len(ed.redo))
					}
				})
				accept = true
				must(t, h.Press("mod-shift-z"))
				if txt, _, _ := h.FieldText(id); txt != "abc!" {
					t.Fatalf("redo after rejection = %q, want \"abc!\"", txt)
				}
				noErrors(t, h)
			})
		}
	})
}

// TestControlledNoOpCommitsPreserveRedoHistory regresses P1-3: same-value
// commits via Agent.SetValue, Combobox selection, SearchField suggestion/clear,
// control-character textInput, and no-op replaceText must not push empty undo
// steps, destroy ed.redo, or spuriously reset an Observed field.
func TestControlledNoOpCommitsPreserveRedoHistory(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var comboVal Value[string]
		comboVal.Set("alpha")
		var searchVal Value[string]
		searchVal.Set("go")
		var emptySearch Value[string]
		var comboSelected []int

		v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Column().Gap(8).Child(
				Combobox("cb", "", []string{"alpha", "beta"}).Bind(&comboVal).Width(200).
					OnSelect(func(_ *Cx, i int) { comboSelected = append(comboSelected, i) }),
				SearchField("sf", "").Bind(&searchVal).Suggestions([]string{"go", "gofmt"}).Width(200),
				SearchField("sf-empty", "").Bind(&emptySearch).Width(200),
			)
		}}}
		h := headless(t, v)

		// Build real undo + redo history on Combobox ("alpha" -> "alpha!" -> undo -> "alpha", undo=0? add base step first).
		const cbID = "root/cb"
		h.Focus(cbID)
		h.Type("1")
		must(t, h.Press("mod-z")) // undo=0, redo=1 ("alpha" -> "alpha1")
		// Add a base undo step while keeping redo: go "alpha" -> "alpha" via "x" then backspace then undo? Simpler:
		// "alpha" -> insert "1" -> move left, insert "2" -> undo => text="alpha1", undo=1, redo=1.
		comboVal.Set("alpha")
		h.Run(func(*App) { comboVal.Set("alp") })
		h.Focus(cbID)
		h.Type("ha")
		must(t, h.Press("left"))
		h.Type("!")
		must(t, h.Press("mod-z")) // text="alpha", caret=4, undo=1, redo=1

		checkCBIntact := func(step string) {
			t.Helper()
			if txt, caret, _ := h.FieldText(cbID); txt != "alpha" || caret != 4 {
				t.Fatalf("%s: text=%q caret=%d, want \"alpha\" 4", step, txt, caret)
			}
			h.do(func() {
				ed := h.w.states[cbID].edit
				if len(ed.undo) != 1 || len(ed.redo) != 1 {
					t.Errorf("%s: undo=%d redo=%d, want 1/1", step, len(ed.undo), len(ed.redo))
				}
			})
		}
		checkCBIntact("setup")

		// 1. Same-value Agent.SetValue (with stripped control char) keeps caret and redo.
		c, rev := agentHello(t, h, agent.CapMutate)
		raw, _ := json.Marshal("alpha\x00")
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: cbID, Op: agent.OpSetValue, Value: raw}); err != nil {
			t.Fatalf("Agent set_value: %v", err)
		}
		checkCBIntact("same-value Agent.SetValue")
		if len(comboSelected) != 1 || comboSelected[0] != 0 {
			t.Fatalf("same-value Agent.SetValue should still invoke OnSelect: %v", comboSelected)
		}

		// 2. Same-value Combobox suggestion accept keeps caret and redo, and still calls OnSelect.
		must(t, h.Press("down"))
		must(t, h.Press("enter"))
		checkCBIntact("same-value Combobox accept")
		if len(comboSelected) != 2 || comboSelected[1] != 0 {
			t.Fatalf("same-value Combobox accept should invoke OnSelect: %v", comboSelected)
		}

		// 3. Control-character textInput (sanitizes to "") with no selection keeps redo.
		h.do(func() { h.w.textInput("\x00") })
		checkCBIntact("control-char textInput")

		// 4. Same-text replaceText keeps redo.
		h.do(func() { h.w.replaceText(0, 5, "alpha") })
		checkCBIntact("same-text replaceText")

		// 5. SearchField: same-value suggestion accept and clearSearch on empty field keep redo.
		const sfID = "root/sf"
		h.Focus(sfID)
		h.Type("!")
		must(t, h.Press("mod-z")) // text="go", redo=1
		must(t, h.Press("down"))
		must(t, h.Press("enter")) // accepts "go" (same value)
		h.do(func() {
			ed := h.w.states[sfID].edit
			if ed.text != "go" || len(ed.redo) != 1 {
				t.Errorf("SearchField same-value accept: text=%q undo=%d redo=%d, want \"go\" redo=1", ed.text, len(ed.undo), len(ed.redo))
			}
		})

		const emptyID = "root/sf-empty"
		h.Focus(emptyID)
		h.Type("x")
		must(t, h.Press("mod-z")) // text="", redo=1
		h.do(func() {
			if n := h.w.presented.byID.get(emptyID); n != nil {
				h.w.clearSearch(n)
			}
			ed := h.w.states[emptyID].edit
			if ed.text != "" || len(ed.undo) != 0 || len(ed.redo) != 1 {
				t.Errorf("empty clearSearch: text=%q undo=%d redo=%d, want \"\" 0/1", ed.text, len(ed.undo), len(ed.redo))
			}
		})
		noErrors(t, h)
	})
}

// TestTextBindSwitchingAndUnsubscription verifies switching a field across
// Bind(&v1) -> Bind(&v2) -> controlled mode unsubscribes retired Values.
func TestTextBindSwitchingAndUnsubscription(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var v1, v2 Value[string]
		v1.Set("one")
		v2.Set("two")
		mode := 0
		plain := "three"
		v := newView(func(*Cx) Element {
			var f Element
			switch mode {
			case 0:
				f = TextField("f", "").Bind(&v1).Width(200)
			case 1:
				f = TextField("f", "").Bind(&v2).Width(200)
			default:
				f = TextField("f", plain).OnChange(func(_ *Cx, s string) { plain = s }).Width(200)
			}
			return Div().ID("root").Column().Child(f)
		})
		h := headless(t, v)
		const id = "root/f"

		if h.Find(id).Value != "one" {
			t.Fatalf("mode 0 value = %q, want one", h.Find(id).Value)
		}
		h.do(func() {
			if !v1.source.hasReaders() || v2.source.hasReaders() {
				t.Fatalf("mode 0 readers: v1=%v v2=%v, want true/false", v1.source.hasReaders(), v2.source.hasReaders())
			}
		})

		// Switch to Bind(&v2): v1 must have zero readers left.
		update(h, v, func() { mode = 1 })
		if h.Find(id).Value != "two" {
			t.Fatalf("mode 1 value = %q, want two", h.Find(id).Value)
		}
		h.do(func() {
			if v1.source.hasReaders() || !v2.source.hasReaders() {
				t.Fatalf("mode 1 readers: v1=%v v2=%v, want false/true", v1.source.hasReaders(), v2.source.hasReaders())
			}
		})
		h.Focus(id)
		h.Type("!")
		if v1.value != "one" || v2.value != "two!" {
			t.Fatalf("edit on v2: v1=%q v2=%q, want one / two!", v1.value, v2.value)
		}

		// Switch to plain controlled mode: v2 must also be unsubscribed.
		update(h, v, func() { mode = 2 })
		if h.Find(id).Value != "three" {
			t.Fatalf("mode 2 value = %q, want three", h.Find(id).Value)
		}
		h.do(func() {
			if v1.source.hasReaders() || v2.source.hasReaders() {
				t.Fatalf("mode 2 readers: v1=%v v2=%v, want false/false", v1.source.hasReaders(), v2.source.hasReaders())
			}
		})
		h.Type("!")
		if plain != "three!" || v2.value != "two!" {
			t.Fatalf("edit in plain mode: plain=%q v2=%q", plain, v2.value)
		}
		noErrors(t, h)
	})
}

// TestTextBindContainerTransparency verifies that Bind(*Value[string]) adds no
// extra node or ID segment inside Field, GridView, Popover, Sheet, and ForEach.
func TestTextBindContainerTransparency(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var emailVal, gridVal, popVal, sheetVal, feVal Value[string]
		emailVal.Set("a@b")
		gridVal.Set("g0")
		popVal.Set("p0")
		sheetVal.Set("s0")
		feVal.Set("r0")
		var trig Ref
		gridItems := Slice([]string{"c0"}, func(s string) string { return s })
		feItems := Slice([]string{"k1"}, func(s string) string { return s })
		showPop, showSheet := false, false
		renders := 0

		v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			renders++
			var pop Element
			if showPop {
				pop = Popover("pop").Trigger(&trig).OnDismiss(func(*Cx) {}).Content(
					TextField("pf", "").Bind(&popVal).Width(160),
				)
			}
			return Div().ID("root").Column().Gap(8).Child(
				Field("Email", TextField("email", "").Bind(&emailVal).Width(180)).Required().Description("Work email"),
				GridView("grid", gridItems, func(_ *Cx, _ string, _ int) Element {
					return TextField("gf", "").Bind(&gridVal).Width(120)
				}).CellSize(140, 44).Width(160).Height(60),
				Div().ID("rows").Column().Child(
					ForEach(feItems, func(_ *Cx, _ string) Element {
						return TextField("rf", "").Bind(&feVal).Width(160)
					}),
				),
				Button("open", "Open").Ref(&trig),
				pop,
				Sheet("sh").Open(showSheet).Child(
					TextField("sf", "").Bind(&sheetVal).Width(160),
				),
			)
		}}}
		h := headless(t, v)

		// 1. Field transparency: ID has no intermediate segment, semantic label/required/description merged,
		// and clicking the Field label focuses root/email.
		emailNode := h.Find("root/email")
		if emailNode == nil || emailNode.Label != "Email" || !emailNode.Required || emailNode.Description != "Work email" {
			t.Fatalf("Field semantic merge broken: %+v", emailNode)
		}
		var labelRect Rect
		h.do(func() {
			var findLabel func(n *node)
			findLabel = func(n *node) {
				if n == nil || !labelRect.Empty() {
					return
				}
				if n.attrs != nil && n.attrs.labelFor == "root/email" {
					labelRect = n.bounds
					return
				}
				for _, ch := range n.children {
					findLabel(ch)
				}
			}
			findLabel(h.w.presented.root)
		})
		if labelRect.Empty() {
			t.Fatalf("missing Field labelFor=\"root/email\"")
		}
		h.ClickAt(labelRect.X+labelRect.Width/2, labelRect.Y+labelRect.Height/2)
		if h.Focused() != "root/email" {
			t.Fatalf("clicking Field label focused %q, want root/email", h.Focused())
		}
		renders0 := renders
		h.Type(".com")
		if emailVal.value != "a@b.com" {
			t.Fatalf("Field Bind value = %q, want a@b.com", emailVal.value)
		}
		if !h.w.verifyNotify && renders != renders0 {
			t.Fatalf("Field Bind typing re-rendered outer Observed view: %d -> %d", renders0, renders)
		}

		// 2. GridView and ForEach Bind transparency & IDs.
		h.Focus("root/grid/c0/gf")
		h.Type("!")
		if gridVal.value != "g0!" {
			t.Fatalf("GridView Bind value = %q, want g0!", gridVal.value)
		}
		h.Focus("root/rows/k1/rf")
		h.Type("!")
		if feVal.value != "r0!" {
			t.Fatalf("ForEach Bind value = %q, want r0!", feVal.value)
		}

		// 3. Popover Bind transparency & 0 outer Render.
		update(h, v, func() { showPop = true })
		renders0 = renders
		h.Focus("root/pop/pf")
		h.Type("!")
		if popVal.value != "p0!" {
			t.Fatalf("Popover Bind value = %q, want p0!", popVal.value)
		}
		if !h.w.verifyNotify && renders != renders0 {
			t.Fatalf("Popover Bind typing re-rendered outer view: %d -> %d", renders0, renders)
		}

		// 4. Sheet Bind transparency & 0 outer Render.
		update(h, v, func() { showPop, showSheet = false, true })
		renders0 = renders
		h.Focus("root/sh/sf")
		h.Type("!")
		if sheetVal.value != "s0!" {
			t.Fatalf("Sheet Bind value = %q, want s0!", sheetVal.value)
		}
		if !h.w.verifyNotify && renders != renders0 {
			t.Fatalf("Sheet Bind typing re-rendered outer view: %d -> %d", renders0, renders)
		}
		noErrors(t, h)
	})
}

// TestEditLinesSyntheticRestoreRollback exercises editLines.restoreTracked's
// synthetic==true branch (undo/redo of an edit recorded before ed.lines was
// lazily initialized) followed by controlled rejection rollbackPending.
func TestEditLinesSyntheticRestoreRollback(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var val Value[string]
		val.Set("line1")
		accept := true
		v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Observe(func(cx *Cx) Element {
					return TextArea("ta", val.Get(cx)).Width(220).Rows(4).
						OnChange(func(_ *Cx, s string) {
							if accept {
								val.Set(s)
							}
						})
				}),
			)
		}}}
		h := headless(t, v)
		const id = "root/ta"
		h.Focus(id)

		// Record a multiline edit while ed.lines is still nil.
		must(t, h.Press("enter"))
		h.Type("line2")
		if got, _, _ := h.FieldText(id); got != "line1\nline2" {
			t.Fatalf("setup text = %q", got)
		}

		// Now lazily initialize ed.lines: ed.lines.undo is empty while ed.undo has 1 step.
		var beforeIDs []uint64
		h.do(func() {
			_, _ = (*platformHandler)(h.w).TextLines(id)
			ed := h.w.states[id].edit
			if ed.lines == nil || len(ed.lines.ids) != 2 || len(ed.lines.undo) != 0 {
				t.Fatalf("unexpected lazy lines state: %+v", ed.lines)
			}
			beforeIDs = slices.Clone(ed.lines.ids)
		})

		// Reject Undo: restoreTracked hits synthetic==true, then rollbackPending must
		// restore ids and keep ed.lines.undo/redo empty (not push the synthetic splice).
		accept = false
		must(t, h.Press("mod-z"))
		if got, _, _ := h.FieldText(id); got != "line1\nline2" {
			t.Fatalf("after rejected synthetic undo: text=%q", got)
		}
		h.do(func() {
			ed := h.w.states[id].edit
			if !slices.Equal(ed.lines.ids, beforeIDs) {
				t.Fatalf("ed.lines.ids = %v, want %v", ed.lines.ids, beforeIDs)
			}
			if len(ed.lines.undo) != 0 || len(ed.lines.redo) != 0 || len(ed.undo) == 0 || len(ed.redo) != 0 {
				t.Fatalf("lines undo/redo=%d/%d edit undo/redo=%d/%d", len(ed.lines.undo), len(ed.lines.redo), len(ed.undo), len(ed.redo))
			}
		})

		// Accept Undo (now ed.lines.redo gets synthetic entry), then reject Redo.
		accept = true
		must(t, h.Press("mod-z"))
		if got, _, _ := h.FieldText(id); got != "line1" {
			t.Fatalf("after accepted undo: text=%q", got)
		}
		// Clear ed.lines.redo to also test synthetic==true on Redo + rejection rollback.
		var undoIDs []uint64
		h.do(func() {
			ed := h.w.states[id].edit
			ed.lines.redo = nil
			undoIDs = slices.Clone(ed.lines.ids)
		})
		accept = false
		must(t, h.Press("mod-shift-z"))
		if got, _, _ := h.FieldText(id); got != "line1" {
			t.Fatalf("after rejected synthetic redo: text=%q", got)
		}
		h.do(func() {
			ed := h.w.states[id].edit
			if !slices.Equal(ed.lines.ids, undoIDs) || len(ed.lines.undo) != 0 || len(ed.lines.redo) != 0 {
				t.Fatalf("after rejected synthetic redo: ids=%v (want %v) lines undo/redo=%d/%d",
					ed.lines.ids, undoIDs, len(ed.lines.undo), len(ed.lines.redo))
			}
		})

		// Re-enable accept and verify Redo succeeds cleanly.
		accept = true
		must(t, h.Press("mod-shift-z"))
		if got, _, _ := h.FieldText(id); got != "line1\nline2" {
			t.Fatalf("final redo = %q, want line1\\nline2", got)
		}
		noErrors(t, h)
	})
}

// TestFieldScratchReuseAndPanicReset verifies that windowRuntime.fieldScratch
// reuses its backing arrays across frames, clears all pointer slots when fields
// disappear, and resets cleanly (including inDynamicLower) even when a build
// pass panics mid-traversal.
func TestFieldScratchReuseAndPanicReset(t *testing.T) {
	showFields := true
	shouldPanic := false
	text := "hi"
	var v View
	v = newView(func(*Cx) Element {
		root := Div().ID("root").Column().Gap(4)
		if shouldPanic {
			// Populate fieldNodes, enter a component boundary, and enter an
			// uncached dynamic lower (non-pointer value component) before
			// panicking mid-build so reset clears every scratch field.
			root.Child(
				TextField("pre_panic", text).Width(160),
				Observe(func(*Cx) Element {
					return panicValueComp{}
				}),
			)
			return root
		}
		if showFields {
			root.Child(
				TextField("f1", text).Width(160).OnChange(func(cx *Cx, s string) {
					text = s
					cx.Notify()
				}),
				Observe(func(*Cx) Element {
					return TextField("f2", text).Width(160)
				}),
			)
		} else {
			root.Child(Text("no fields").ID("plain"))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()

	assertScratchCleared := func(step string) {
		t.Helper()
		h.do(func() {
			s := &h.w.fieldScratch
			if len(s.boundaries) != 0 || len(s.fieldNodes) != 0 || s.boundaryCache != nil || s.inDynamicLower {
				t.Fatalf("%s: dirty fieldScratch len(boundaries)=%d len(fieldNodes)=%d cache=%v inDyn=%v",
					step, len(s.boundaries), len(s.fieldNodes), s.boundaryCache != nil, s.inDynamicLower)
			}
			for i, fb := range s.boundaries[:cap(s.boundaries)] {
				if fb.owner != nil || fb.comp != nil {
					t.Fatalf("%s: retained boundary pointer at slot %d: %+v", step, i, fb)
				}
			}
			for i, n := range s.fieldNodes[:cap(s.fieldNodes)] {
				if n != nil {
					t.Fatalf("%s: retained node pointer at slot %d", step, i)
				}
			}
		})
	}

	// Frame 1: fields present; scratch buffers allocated and cleared at pass end.
	var prevBoundCap, prevNodeCap int
	h.do(func() {
		prevBoundCap = cap(h.w.fieldScratch.boundaries)
		prevNodeCap = cap(h.w.fieldScratch.fieldNodes)
	})
	if prevBoundCap == 0 || prevNodeCap == 0 {
		t.Fatalf("expected reused scratch capacity after frame 1, got caps %d/%d", prevBoundCap, prevNodeCap)
	}
	assertScratchCleared("frame1-with-fields")

	// Frame 2: transition from fields to no fields; scratch stays cleared and retains capacity.
	update(h, v, func() { showFields = false })
	assertScratchCleared("frame2-no-fields")
	h.do(func() {
		if cap(h.w.fieldScratch.boundaries) < prevBoundCap || cap(h.w.fieldScratch.fieldNodes) < prevNodeCap {
			t.Fatalf("scratch capacity dropped across frames: %d/%d -> %d/%d",
				prevBoundCap, prevNodeCap, cap(h.w.fieldScratch.boundaries), cap(h.w.fieldScratch.fieldNodes))
		}
	})

	// Frame 3: panic inside nested boundary + inDynamicLower must still reset scratch.
	update(h, v, func() { shouldPanic = true })
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "intentional test panic") {
		t.Fatalf("expected exactly one intentional panic error, got %v", errs)
	}
	assertScratchCleared("frame3-after-panic")

	// Frame 4: recover cleanly; f1 must not inherit stale inDynamicLower from the panicked pass.
	update(h, v, func() {
		shouldPanic = false
		showFields = true
	})
	assertScratchCleared("frame4-recovered")
	h.do(func() {
		n := h.w.presented.byID.get("root/f1")
		if n == nil || n.tf == nil {
			t.Fatal("root/f1 missing after recovery")
		}
		if n.tf.dynamicValue {
			t.Fatal("root/f1 inherited stale dynamicValue=true after panicked pass")
		}
	})
	h.Focus("root/f1")
	h.Type("!")
	if got, _, _ := h.FieldText("root/f1"); got != "hi!" || text != "hi!" {
		t.Fatalf("post-recovery edit: got=%q text=%q, want hi!", got, text)
	}
	if errs := h.Errors(); len(errs) != 1 {
		t.Fatalf("unexpected extra errors after recovery: %v", errs)
	}
}

type panicValueComp struct{}

func (panicValueComp) isElement() {}
func (panicValueComp) component() {}
func (panicValueComp) Build(*Cx) Element {
	panic("intentional test panic")
}

// TestFieldBoundarySnapshotSharingAndInvalidation verifies the single-owner
// zero-clone fast path, shared immutable boundary snapshots within one scope,
// and cache invalidation on pushBoundary/popBoundary so sibling and nested
// scopes never alias stale boundary chains.
func TestFieldBoundarySnapshotSharingAndInvalidation(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var outerVal, innerVal Value[string]
		outerVal.Set("out")
		innerVal.Set("in")
		topText := "top"

		var v View
		v = &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
			return Div().ID("root").Column().Gap(4).Child(
				TextField("top1", topText).Width(140).OnChange(func(cx *Cx, s string) {
					topText = s
					cx.Notify()
				}),
				TextField("top2", topText).Width(140),
				Observe(func(cx *Cx) Element {
					ov := outerVal.Get(cx)
					return Div().ID("c1").Column().Gap(4).Child(
						TextField("a1", ov).Width(140).OnChange(func(_ *Cx, s string) { outerVal.Set(s) }),
						TextField("a2", ov).Width(140),
						Observe(func(cx *Cx) Element {
							iv := innerVal.Get(cx)
							return Div().ID("c2").Column().Gap(4).Child(
								TextField("b1", iv).Width(140).OnChange(func(_ *Cx, s string) { innerVal.Set(s) }),
								TextField("b2", iv).Width(140),
							)
						}),
						TextField("a3", ov).Width(140),
					)
				}),
			)
		}}}
		h := headless(t, v)

		h.do(func() {
			get := func(id string) *node {
				n := h.w.presented.byID.get(id)
				if n == nil || n.tf == nil {
					t.Fatalf("missing text field %q", id)
				}
				return n
			}
			top1, top2 := get("root/top1"), get("root/top2")
			a1, a2, a3 := get("root/c1/a1"), get("root/c1/a2"), get("root/c1/a3")
			b1, b2 := get("root/c1/c2/b1"), get("root/c1/c2/b2")

			// Single-owner fields skip boundary slice cloning.
			if top1.tf.boundaries != nil || top2.tf.boundaries != nil {
				t.Fatalf("single-owner fields should have nil boundaries, got %v / %v", top1.tf.boundaries, top2.tf.boundaries)
			}
			// Siblings in C1 share one immutable 2-boundary snapshot.
			if len(a1.tf.boundaries) != 2 || len(a2.tf.boundaries) != 2 {
				t.Fatalf("C1 boundary lengths = %d/%d, want 2/2", len(a1.tf.boundaries), len(a2.tf.boundaries))
			}
			if &a1.tf.boundaries[0] != &a2.tf.boundaries[0] {
				t.Fatal("a1 and a2 in the same boundary scope should share one immutable snapshot")
			}
			// Nested C2 invalidated the cache on pushBoundary and shares its own 3-boundary snapshot.
			if len(b1.tf.boundaries) != 3 || len(b2.tf.boundaries) != 3 {
				t.Fatalf("C2 boundary lengths = %d/%d, want 3/3", len(b1.tf.boundaries), len(b2.tf.boundaries))
			}
			if &b1.tf.boundaries[0] != &b2.tf.boundaries[0] {
				t.Fatal("b1 and b2 in the same nested scope should share one immutable snapshot")
			}
			if &b1.tf.boundaries[0] == &a1.tf.boundaries[0] {
				t.Fatal("nested C2 must not alias outer C1 snapshot")
			}
			// Field a3 built after popping C2 must not see C2's cached snapshot.
			if len(a3.tf.boundaries) != 2 {
				t.Fatalf("a3 boundary length after pop = %d, want 2", len(a3.tf.boundaries))
			}
			if !slices.Equal(a3.tf.boundaries, a1.tf.boundaries) {
				t.Fatalf("a3 boundaries %+v != a1 boundaries %+v", a3.tf.boundaries, a1.tf.boundaries)
			}
		})

		// Verify controlled edits work across single-owner, C1, and nested C2 boundaries.
		h.Focus("root/top1")
		h.Type("!")
		if got, _, _ := h.FieldText("root/top1"); got != "top!" {
			t.Fatalf("top1 after edit = %q, want top!", got)
		}
		h.Focus("root/c1/a1")
		h.Type("!")
		if got, _, _ := h.FieldText("root/c1/a1"); got != "out!" {
			t.Fatalf("a1 after edit = %q, want out!", got)
		}
		h.Focus("root/c1/c2/b1")
		h.Type("!")
		if got, _, _ := h.FieldText("root/c1/c2/b1"); got != "in!" {
			t.Fatalf("b1 after edit = %q, want in!", got)
		}
		noErrors(t, h)
	})
}

// TestFieldDeferredLayerBoundaryRestoration verifies single-owner, multi-level
// ancestor, and nested deferred layers (Popover inside Popover) preserve
// accurate fieldPropEpoch, fieldBoundaryMarkedDirty, shared snapshots, and
// controlled rollback behavior under incremental verification.
func TestFieldDeferredLayerBoundaryRestoration(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Run("single-owner-popover", func(t *testing.T) {
			text := "abc"
			accept := true
			var trig Ref
			var v View
			v = newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					Button("open", "Open").Ref(&trig),
					Popover("pop").Trigger(&trig).OnDismiss(func(*Cx) {}).Content(
						Div().ID("body").Child(
							TextField("f", text).Width(160).OnChange(func(cx *Cx, s string) {
								if accept {
									text = s
								}
								cx.Notify()
							}),
						),
					),
				)
			})
			h := headless(t, v)
			const id = "root/pop/body/f"
			var epoch1 uint64
			h.do(func() {
				n := h.w.presented.byID.get(id)
				if n == nil || n.tf == nil {
					t.Fatalf("missing %s", id)
				}
				if n.tf.boundaries != nil {
					t.Fatalf("single-owner layer field should skip clone, got %+v", n.tf.boundaries)
				}
				epoch1 = n.tf.propEpoch
			})

			h.Focus(id)
			h.Type("d")
			if got, caret, _ := h.FieldText(id); got != "abcd" || caret != 4 {
				t.Fatalf("after accept: got=%q caret=%d", got, caret)
			}
			// Rejection via view rebuild must advance propEpoch and roll back while keeping Undo history.
			accept = false
			must(t, h.Press("left"))
			h.Type("x")
			if got, caret, _ := h.FieldText(id); got != "abcd" || caret != 3 {
				t.Fatalf("after rebuild rejection: got=%q caret=%d, want abcd/3", got, caret)
			}
			h.do(func() {
				n := h.w.presented.byID.get(id)
				if n.tf.propEpoch == epoch1 {
					t.Fatal("single-owner layer field propEpoch did not advance after root Render")
				}
				if ed := h.w.states[id].edit; len(ed.undo) != 1 {
					t.Fatalf("undo len = %d, want 1", len(ed.undo))
				}
			})
			noErrors(t, h)
		})

		t.Run("multi-ancestor-and-nested-popover", func(t *testing.T) {
			var outerVal, nestedVal Value[string]
			outerVal.Set("p1")
			nestedVal.Set("n1")
			acceptNested := true
			var outerTrig, innerTrig Ref

			v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
				return Div().ID("root").Column().Child(
					Button("open-outer", "Outer").Ref(&outerTrig),
					Observe(func(cx *Cx) Element {
						ov := outerVal.Get(cx)
						return Popover("outer-pop").Trigger(&outerTrig).OnDismiss(func(*Cx) {}).Content(
							Div().ID("outer-body").Column().Gap(4).Child(
								TextField("p1", ov).Width(140).OnChange(func(_ *Cx, s string) { outerVal.Set(s) }),
								TextField("p2", ov).Width(140),
								Button("open-inner", "Inner").Ref(&innerTrig),
								Observe(func(cx *Cx) Element {
									nv := nestedVal.Get(cx)
									return Popover("inner-pop").Trigger(&innerTrig).OnDismiss(func(*Cx) {}).Content(
										Div().ID("inner-body").Child(
											TextField("nf", nv).Width(140).OnChange(func(_ *Cx, s string) {
												if acceptNested {
													nestedVal.Set(s)
												}
											}),
										),
									)
								}),
							),
						)
					}),
				)
			}}}
			h := headless(t, v)

			const p1ID = "root/outer-pop/outer-body/p1"
			const p2ID = "root/outer-pop/outer-body/p2"
			const nfID = "root/outer-pop/outer-body/inner-pop/inner-body/nf"

			h.do(func() {
				p1 := h.w.presented.byID.get(p1ID)
				p2 := h.w.presented.byID.get(p2ID)
				nf := h.w.presented.byID.get(nfID)
				if p1 == nil || p2 == nil || nf == nil {
					t.Fatalf("missing layer fields: p1=%v p2=%v nf=%v", p1 != nil, p2 != nil, nf != nil)
				}
				if len(p1.tf.boundaries) != 2 || len(p2.tf.boundaries) != 2 {
					t.Fatalf("outer layer boundaries = %d/%d, want 2/2", len(p1.tf.boundaries), len(p2.tf.boundaries))
				}
				if &p1.tf.boundaries[0] != &p2.tf.boundaries[0] {
					t.Fatal("sibling fields in same deferred layer should share pre-populated boundary snapshot")
				}
				if len(nf.tf.boundaries) != 3 {
					t.Fatalf("nested layer boundaries = %d, want 3 ([rootView, outerObserve, innerObserve])", len(nf.tf.boundaries))
				}
			})

			// Edit outer popover field.
			h.Focus(p1ID)
			h.Type("!")
			if got, _, _ := h.FieldText(p1ID); got != "p1!" || outerVal.value != "p1!" {
				t.Fatalf("outer popover edit: got=%q val=%q", got, outerVal.value)
			}

			// Edit and reject inside nested popover: must preserve caret and Undo history.
			h.Focus(nfID)
			h.Type("2")
			if got, caret, _ := h.FieldText(nfID); got != "n12" || caret != 3 || nestedVal.value != "n12" {
				t.Fatalf("nested popover accept: got=%q caret=%d val=%q", got, caret, nestedVal.value)
			}
			must(t, h.Press("left"))
			acceptNested = false
			h.Type("x")
			if got, caret, _ := h.FieldText(nfID); got != "n12" || caret != 2 {
				t.Fatalf("nested popover rejection: got=%q caret=%d, want n12/2", got, caret)
			}
			h.do(func() {
				if ed := h.w.states[nfID].edit; len(ed.undo) != 1 || len(ed.redo) != 0 {
					t.Fatalf("nested popover undo/redo = %d/%d, want 1/0", len(ed.undo), len(ed.redo))
				}
			})
			acceptNested = true
			must(t, h.Press("mod-z"))
			if got, _, _ := h.FieldText(nfID); got != "n1" || nestedVal.value != "n1" {
				t.Fatalf("nested popover undo after rejection: got=%q val=%q", got, nestedVal.value)
			}
			noErrors(t, h)
		})
	})
}

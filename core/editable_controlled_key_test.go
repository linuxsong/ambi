package core

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestControlledStrictSelectionOnlyKeys(t *testing.T) {
	for _, action := range []string{"input", "tab", "paste", "cut", "undo", "redo"} {
		t.Run(action, func(t *testing.T) {
			const doc = "a\nb"
			initial, want := TextSelection{Focus: len(doc)}, CollapsedSelection(1)
			st := NewTextFieldState(doc)
			st.SetSelection(initial)
			// Ordinary selection changes do not create history. Seed a
			// zero-length replacement to exercise both restoration paths.
			switch action {
			case "undo":
				st.pushUndo(0, "", "", want, initial, st.affinity, st.affinity, editMergeNone)
			case "redo":
				st.pushUndo(0, "", "", initial, want, st.affinity, st.affinity, editMergeNone)
				st.redo, st.undo = st.undo, nil
			}
			st.syncHistoryFlip()
			var changes, selections int
			hc := headlessConfigWithVerify(func() Element {
				return EditableText(EditableTextSpec{
					State: st, LineLimits: MultiLine(2, 5), AcceptsTab: true,
					Controlled: ControlledText{Mode: ControlledTextStrict, Text: doc},
					InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
						return ch.OldText, want, true
					},
					OnChange: func(*Cx, string) { changes++ },
					OnSelectionChange: func(_ *Cx, sel TextSelection) {
						selections++
						if sel != want {
							t.Errorf("selection callback got %+v, want %+v", sel, want)
						}
					},
				}).ID("ed").Style(NewStyle().Width(200).Height(90).Build())
			})
			defer hc.Close()
			w := hc.win
			id, _ := w.pipeline.tree.lookupByID("ed")
			hc.Focus(uint64(id))
			hc.Settle()
			ec := w.pipeline.tree.arena.resolve(id).editableCold()
			seq, rev := w.ime.editSeq, st.pasteEditRev
			switch action {
			case "input":
				hc.SendText("x")
			case "tab":
				w.sendKey(KeyEvent{Key: KeyTab})
			case "paste":
				w.dispatchPasteSync(platform.PasteData{HasText: true, Text: "p"})
			case "cut":
				w.sendKey(KeyEvent{Key: "x", Modifiers: modKey()})
			case "undo":
				w.sendKey(KeyEvent{Key: "z", Modifiers: modKey()})
			case "redo":
				w.sendKey(KeyEvent{Key: "z", Modifiers: modKey() | ModifierShift})
			}
			if st.text != doc || st.sel != want || changes != 0 || selections != 1 {
				t.Fatalf("document=%q selection=%+v changes=%d selections=%d", st.text, st.sel, changes, selections)
			}
			if ec.strictBase.active || ec.strictBase.state != nil || w.focus.activeEdit.editedSinceFocus {
				t.Fatal("selection-only edit installed a strict baseline or recorded a text edit")
			}
			if action != "paste" {
				rev++
			}
			if st.pasteEditRev != rev || w.ime.editSeq != seq+1 {
				t.Fatalf("paste revision=%d edit sequence=%d, want %d and %d", st.pasteEditRev, w.ime.editSeq, rev, seq+1)
			}
			hc.Settle()
			assertNoVerifyErr(t, hc)
		})
	}
}

func TestControlledStrictBlockIndentFilter(t *testing.T) {
	const doc = "a\nb"
	initial := TextSelection{Focus: len(doc)}
	st := NewTextFieldState(doc)
	st.SetSelection(initial)
	mode := "panic"
	hc := headlessConfigWithVerify(func() Element {
		return EditableText(EditableTextSpec{
			State: st, LineLimits: MultiLine(2, 5), AcceptsTab: true,
			Controlled: ControlledText{Mode: ControlledTextStrict, Text: doc},
			InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
				switch mode {
				case "panic":
					panic("filter")
				case "reject":
					return "", TextSelection{}, false
				case "error":
					return "\xff", TextSelection{}, true
				case "selection":
					return ch.OldText, CollapsedSelection(1), true
				default:
					return ch.NewText, ch.NewSelection, true
				}
			},
		}).ID("ed").Style(NewStyle().Width(200).Height(90).Build())
	})
	defer hc.Close()
	id, _ := hc.win.pipeline.tree.lookupByID("ed")
	hc.Focus(uint64(id))
	hc.Settle()
	ec := hc.win.pipeline.tree.arena.resolve(id).editableCold()
	tab := func() {
		t.Helper()
		if !dispatchEditableKeyOS(hc, id, KeyEvent{Key: KeyTab}, "linux") {
			t.Fatal("Tab was not consumed")
		}
	}
	if got := assertPanics(t, "strict block indent", tab); got != "filter" {
		t.Fatalf("unexpected panic: %v", got)
	}
	if ec.strictBase.active || ec.strictBase.state != nil || st.inMutation {
		t.Fatal("panicking filter leaked a mutation lock or strict baseline")
	}
	mode = "reject"
	tab()
	if len(hc.Errors()) != 0 {
		t.Fatalf("reject reported an error: %v", hc.Errors())
	}
	mode = "error"
	tab()
	if errs := hc.Errors(); len(errs) != 1 || !errors.Is(errs[0], errInvalidUTF8Text) {
		t.Fatalf("invalid filter output: %v", errs)
	}
	if ec.strictBase.active || st.text != doc || st.sel != initial {
		t.Fatal("failed filter left a partial edit or baseline")
	}

	mode = "accept"
	tab()
	if !ec.strictBase.active || st.text != "\ta\n\tb" {
		t.Fatal("accepted indent did not install a baseline")
	}
	post := st.sel
	mode = "selection"
	tab()
	if !ec.strictBase.active || ec.strictBase.postEditSel != post || st.sel != CollapsedSelection(1) {
		t.Fatal("selection-only indent overwrote the active baseline")
	}
	hc.Settle()
	if st.text != doc || st.sel != CollapsedSelection(1) || ec.strictBase.active {
		t.Fatalf("strict revert lost the later selection: text=%q selection=%+v", st.text, st.sel)
	}
	assertNoVerifyErr(t, hc)
}

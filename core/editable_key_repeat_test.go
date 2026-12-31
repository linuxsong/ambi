package core

import "testing"

func TestEditableKeyRepeat(t *testing.T) {
	for _, goos := range []string{"darwin", "windows", "linux", "js"} {
		t.Run(goos+"/single", func(t *testing.T) { checkEditableKeyRepeat(t, goos, SingleLine()) })
		t.Run(goos+"/multi", func(t *testing.T) { checkEditableKeyRepeat(t, goos, MultiLine(2, 5)) })
	}
}

func checkEditableKeyRepeat(t *testing.T, goos string, limits LineLimits) {
	t.Helper()
	st := NewTextFieldState("ab")
	st.SetSelection(TextSelection{Anchor: 1, Focus: 2})
	var submits, selections, changes, filters int
	hc := headlessConfigWithVerify(func() Element {
		return EditableText(EditableTextSpec{
			State: st, LineLimits: limits, AcceptsTab: true,
			OnSubmit:          func(*Cx) { submits++ },
			OnSelectionChange: func(*Cx, TextSelection) { selections++ },
			OnChange:          func(*Cx, string) { changes++ },
			InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
				filters++
				return ch.NewText, ch.NewSelection, true
			},
		}).ID("ed").Style(NewStyle().Width(200).Height(90).Build())
	})
	defer hc.Close()
	plat := &stubRichPlatform{}
	hc.app.attachPlatform(plat)
	id, err := hc.win.pipeline.tree.lookupByID("ed")
	if err != nil {
		t.Fatal(err)
	}
	hc.Focus(uint64(id))
	hc.Settle()
	mod := modKeyForOS(goos)
	send := func(key KeyName, mods Modifiers, repeat, wantHandled bool) {
		t.Helper()
		ev := KeyEvent{Key: key, Modifiers: mods, Repeat: repeat}
		if got := dispatchEditableKeyOS(hc, id, ev, goos); got != wantHandled {
			t.Fatalf("%+v handled = %v, want %v", ev, got, wantHandled)
		}
	}
	var submitMods Modifiers
	if limits.isMulti() {
		submitMods = mod
	} else {
		send(KeyEnter, mod, false, false)
		send(KeyEnter, mod, true, false)
	}
	send(KeyEnter, submitMods, true, true)
	send("a", mod, true, true)
	send("c", mod, true, true)
	send("x", mod, true, true)
	if submits != 0 || selections != 0 || changes != 0 || filters != 0 || plat.writeTextCall != 0 {
		t.Fatalf("repeat side effects: submits=%d selections=%d changes=%d filters=%d writes=%d",
			submits, selections, changes, filters, plat.writeTextCall)
	}
	if st.text != "ab" || st.sel != (TextSelection{Anchor: 1, Focus: 2}) {
		t.Fatalf("repeat changed document: %q %+v", st.text, st.sel)
	}

	send(KeyEnter, submitMods, false, true)
	send("a", mod, false, true)
	send("c", mod, false, true)
	if submits != 1 || selections != 1 || plat.writeTextCall != 1 || plat.readData.Text != "ab" {
		t.Fatalf("first press: submits=%d selections=%d writes=%d clipboard=%q", submits, selections, plat.writeTextCall, plat.readData.Text)
	}
	send("x", mod, false, true)
	if plat.writeTextCall != 2 || st.text != "" || changes != 1 || filters != 1 {
		t.Fatalf("cut: writes=%d text=%q changes=%d filters=%d", plat.writeTextCall, st.text, changes, filters)
	}

	checkText := func(want string) {
		t.Helper()
		if st.text != want {
			t.Fatalf("text = %q, want %q", st.text, want)
		}
	}
	send("v", mod, true, true)
	hc.Settle()
	checkText("ab")
	send("z", mod, true, true)
	checkText("")
	send("z", mod|ModifierShift, true, true)
	checkText("ab")
	send("z", mod, true, true)
	send("y", mod, true, goos != "darwin")
	if goos == "darwin" {
		checkText("")
		send("z", mod|ModifierShift, true, true)
	}
	checkText("ab")
	send(KeyLeft, ModifierNone, true, true)
	send(KeyBackspace, ModifierNone, true, true)
	checkText("b")
	send(KeyDelete, ModifierNone, true, true)
	checkText("")
	send(KeyTab, ModifierNone, true, true)
	checkText("\t")
	if !dispatchEditableKeyOS(hc, id, KeyEvent{Key: "k", Text: "k", Repeat: true}, goos) {
		t.Fatal("repeated text was not consumed")
	}
	send(KeySpace, ModifierNone, true, true)
	checkText("\tk ")
	if limits.isMulti() {
		send(KeyEnter, ModifierNone, true, true)
		checkText("\tk \n")
		send("a", mod, false, true)
		send(KeyTab, ModifierNone, true, true)
		checkText("\t\tk \n")
		send(KeyTab, ModifierShift, true, true)
		checkText("\tk \n")
	}
	hc.Settle()
	for _, pair := range [][2]KeyName{{KeyLeft, KeyRight}, {KeyHome, KeyEnd}, {KeyUp, KeyDown}, {KeyPageUp, KeyPageDown}} {
		// Shift keeps Home/End and Page keys in caret mode on macOS.
		st.SetSelection(CollapsedSelection(0))
		send(pair[1], ModifierShift, true, true)
		if st.sel.Focus == 0 {
			t.Fatalf("repeated Shift+%s did not advance the caret", pair[1])
		}
		send(pair[0], ModifierShift, true, true)
		if st.sel.Focus != 0 {
			t.Fatalf("repeated Shift+%s did not return to the start", pair[0])
		}
	}
	hc.Settle()
	assertNoVerifyErr(t, hc)
}

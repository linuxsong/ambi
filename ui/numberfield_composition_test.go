package ui

import "testing"

func TestNumberFieldAXStepDuringComposition(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		v := &numberView{port: 12}
		h := headless(t, v)
		const id = "root/port"
		h.Focus(id)
		h.Type("3")
		h.do(func() { h.w.preeditInput("4", 1) })
		for _, action := range []string{"increment", "decrement"} {
			axAction(h, id, action)
			if v.changes != 0 || v.port != 12 || h.Focused() != id {
				t.Fatalf("%s during composition: changes=%d port=%v focus=%q", action, v.changes, v.port, h.Focused())
			}
			h.do(func() {
				if ed := h.w.states[id].edit; ed.text != "123" || !h.w.composing || h.w.preedit != "4" || h.w.preeditCaret != 1 {
					t.Errorf("%s changed draft or preedit: %q %q at %d", action, ed.text, h.w.preedit, h.w.preeditCaret)
				}
			})
		}
		h.do(func() { h.w.preeditInput("", 0) })
		h.Type("4")
		axAction(h, id, "increment")
		if v.changes != 1 || v.port != 1235 {
			t.Fatalf("increment after composition: changes=%d port=%v", v.changes, v.port)
		}
		axAction(h, id, "decrement")
		if v.changes != 2 || v.port != 1234 {
			t.Fatalf("decrement after composition: changes=%d port=%v", v.changes, v.port)
		}
		noErrors(t, h)
	})
}

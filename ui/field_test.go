package ui

import "testing"

func TestFieldLabelSkipsDisabledControl(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().Child(
			Field("Name", TextField("name", "")),
			Field("Email", TextField("email", "").Disabled(true)),
			Field("Options", Div().ID("options").Disabled(true).Child(Checkbox("choice", false))),
		)
	}))
	noErrors(t, h)
	for _, tc := range []struct{ id, want string }{{"name", "name"}, {"email", ""}, {"options", ""}} {
		r, ok := findNodeRect(h, func(n *node) bool { return n.attrs != nil && n.attrs.labelFor == tc.id })
		if !ok {
			t.Fatalf("missing label for %q", tc.id)
		}
		h.Focus("")
		p := r.Center()
		h.ClickAt(p.X, p.Y)
		if got := h.Focused(); got != tc.want {
			t.Errorf("label for %q focused %q, want %q", tc.id, got, tc.want)
		}
	}
}

package ui

import "testing"

func TestIMETextRectActualRange(t *testing.T) {
	const value = "ab אבג\n中😀\nnext"
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().
			Child(TextArea("area", value).OnChange(func(*Cx, string) {}).Width(300).Height(120)).
			Child(TextField("field", "ab אבג").OnChange(func(*Cx, string) {}).Width(300))
	}))
	for _, tc := range []struct {
		id               string
		start, end, last int
	}{
		{"area", 1, len("ab א"), 3},
		{"field", 1, len("ab א"), 3},
		{"area", 0, len(value), len("ab אבג")},
		{"area", len("ab אבג\n中"), len(value), len("ab אבג\n中😀")},
		{"area", 1, 1, 1},
	} {
		h.Focus(tc.id)
		h.do(func() {
			handler := (*platformHandler)(h.w)
			box, start, last, ok := handler.TextRectRange(tc.start, tc.end)
			want, _, _, _ := handler.TextRectRange(tc.start, tc.last)
			if !ok || start != tc.start || last != tc.last || box != want || box.H <= 0 {
				t.Fatalf("%+v: got [%d,%d) %+v, want box %+v", tc, start, last, box, want)
			}
		})
	}
}

func TestIMESelectionDirectionDuringComposition(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return TextField("field", "a中z").OnChange(func(*Cx, string) {})
	}))
	h.Focus("field")
	h.do(func() {
		for _, sel := range [][2]int{{4, 1}, {1, 4}} {
			h.w.selectText(sel[0], sel[1])
			h.w.preeditInput("x", 1)
			st, ok := h.w.imeState()
			if !ok || st.Text != "axz" || st.SelStart != 2 || st.SelEnd != 2 || st.SelectionReversed != (sel[1] < sel[0]) {
				t.Fatalf("selection %v during composition: %+v", sel, st)
			}
			h.w.preeditInput("", 0)
		}
	})
}

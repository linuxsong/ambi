package ui

import (
	"strings"
	"testing"
)

func TestTextFieldSanitizeLineBreaks(t *testing.T) {
	breaks := []string{"\u2028", "\u2029", "\u0085", "\v", "\f", "\x1c", "\x1d", "\x1e", "\r\n", "\r", "\n", "\t"}
	input := "a" + strings.Join(breaks, "b") + "尾\x00"
	want := "a" + strings.Repeat(" b", len(breaks)-1) + " 尾"
	for _, op := range []string{"type", "paste", "replace", "set"} {
		t.Run(op, func(t *testing.T) {
			var value Value[string]
			value.Set("old")
			h := headless(t, newView(func(*Cx) Element {
				return TextField("f", "").Bind(&value)
			}))
			h.Focus("f")
			must(t, h.Press("mod-a"))
			switch op {
			case "type":
				h.Type(input)
			case "paste":
				must(t, h.SetClipboardData(DataPackage{Text: input}))
				must(t, h.Press("mod-v"))
			case "replace":
				h.do(func() { (*platformHandler)(h.w).ReplaceText(0, 3, input) })
			case "set":
				h.do(func() { h.w.commitFieldText(h.w.focusedNode(), input, causeAgent, false, nil) })
			}
			if s, c, a := h.FieldText("f"); s != want || value.value != want || c != len(want) || a != c {
				t.Fatalf("got %q, binding %q, selection %d..%d; want %q", s, value.value, a, c, want)
			}
			must(t, h.Press("mod-z"))
			if value.value != "old" {
				t.Fatalf("undo = %q", value.value)
			}
			noErrors(t, h)
		})
	}
}

func TestTextFieldSanitizePreeditOffsets(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element { return TextField("f", "ab") }))
	h.Focus("f")
	h.do(func() {
		handler := (*platformHandler)(h.w)
		handler.Preedit("x\u2029中\v", len("x\u2029"))
		if st, ok := handler.TextState(); !ok || st.Text != "abx 中 " || st.SelStart != 4 || st.MarkEnd != len(st.Text) {
			t.Errorf("sanitized preedit = %+v", st)
		}
	})
}

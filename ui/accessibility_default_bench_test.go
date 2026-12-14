package ui

import (
	"strings"
	"testing"
)

// BenchmarkDefaultTextAreaEdit exercises the key and presentation path with
// no accessibility client or text-line requests.
func BenchmarkDefaultTextAreaEdit(b *testing.B) {
	value := strings.Repeat("same log line\n", 4999) + "same log line"
	h := NewHeadless(newView(func(*Cx) Element {
		return TextArea("doc", value).OnChange(func(_ *Cx, s string) { value = s }).Rows(14).Width(520)
	}), HeadlessOptions{Width: 640, Height: 520})
	defer h.Close()
	h.Focus("doc")
	h.do(func() { offset := len(value) / 2; h.w.selectText(offset, offset) })
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		if i%2 == 0 {
			h.Type("x")
		} else if err := h.Press("backspace"); err != nil {
			b.Fatal(err)
		}
	}
}

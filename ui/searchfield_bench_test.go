package ui

import "testing"

// BenchmarkSearchFieldEdit alternates typing and deleting a character in
// the focused field. Each edit presents a frame and updates the clear button.
func BenchmarkSearchFieldEdit(b *testing.B) {
	for _, name := range []string{"Plain", "Suggestions"} {
		b.Run(name, func(b *testing.B) {
			var query string
			v := newView(func(*Cx) Element {
				field := SearchField("query", query).OnChange(func(_ *Cx, s string) { query = s }).Width(240)
				if name == "Suggestions" {
					field.Suggestions([]string{"Alpha", "Alpine", "Atlas"})
				}
				return field
			})
			h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, ManualClock: true})
			defer h.Close()
			h.Focus("query")
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if i%2 == 0 {
					h.Type("a")
				} else if err := h.Press("backspace"); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			if len(query) != b.N%2 || len(h.Errors()) != 0 {
				b.Fatalf("query %q, errors %v", query, h.Errors())
			}
		})
	}
}

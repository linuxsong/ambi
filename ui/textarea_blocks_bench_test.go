package ui

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// BenchmarkAreaBlocks measures end-to-end TextArea layout, editing, wrapping,
// IME composition, navigation and accessibility across the ADR-094 §6.2
// document fixtures.
func BenchmarkAreaBlocks(b *testing.B) {
	b.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	b.Setenv("AMBI_VERIFY_NOTIFY", "")
	ascii1MiB := makeASCIIBlocksDoc(1, 1<<20)
	mixed1MiB := makeMixedBlocksDoc(1, 8107)
	lines5000 := makeMixedBlocksDoc(1, 5000)
	para256KiB := makeSingleParagraphDoc(256 << 10)
	paste100KB := strings.Repeat("inserted block line with mixed words; ", 100<<10/len("inserted block line with mixed words; "))

	jumpEndKey := "ctrl-end"
	jumpHomeKey := "ctrl-home"
	if macTextKeys {
		jumpEndKey = "mod-down"
		jumpHomeKey = "mod-up"
	}

	for _, doc := range []struct {
		name string
		text string
	}{
		{"ascii1MiB", ascii1MiB},
		{"mixed1MiB", mixed1MiB},
		{"lines5000", lines5000},
		{"paragraph256KiB", para256KiB},
	} {
		b.Run(doc.name, func(b *testing.B) {
			newBenchWindow := func(initial string, width float32) (*Headless, *string, *float32, View) {
				value := initial
				areaW := width
				var root View
				root = newView(func(*Cx) Element {
					return Div().ID("root").Column().Child(
						TextArea("doc", value).OnChange(func(_ *Cx, s string) { value = s }).Width(areaW).Rows(14).FontSize(14).LineHeight(1.25),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 720, Height: 480, Scale: 1})
				b.Cleanup(h.Close)
				h.Focus("root/doc")
				return h, &value, &areaW, root
			}

			mid := len(doc.text) / 2
			for mid < len(doc.text) && (doc.text[mid] == '\n' || !utf8.RuneStart(doc.text[mid])) {
				mid++
			}
			runTyping := func(name string, pos int) {
				b.Run(name, func(b *testing.B) {
					h, _, _, _ := newBenchWindow(doc.text, 560)
					h.do(func() { h.w.selectText(pos, pos) })
					_, _, shapedBefore, brokenBefore, _ := areaCacheSnapshot(h, "root/doc")
					insert := true
					n := 0
					b.ReportAllocs()
					for b.Loop() {
						if insert {
							h.Type("x")
						} else if err := h.Press("backspace"); err != nil {
							b.Fatal(err)
						}
						insert = !insert
						n++
					}
					_, _, shapedAfter, brokenAfter, _ := areaCacheSnapshot(h, "root/doc")
					if n > 0 {
						b.ReportMetric(float64(shapedAfter-shapedBefore)/float64(n), "reshaped/op")
						b.ReportMetric(float64(brokenAfter-brokenBefore)/float64(n), "rebroken/op")
					}
				})
			}

			runTyping("typeStart", 0)
			runTyping("typeMiddle", mid)
			runTyping("typeEnd", len(doc.text))

			b.Run("width", func(b *testing.B) {
				h, _, areaW, root := newBenchWindow(doc.text, 560)
				_, _, shapedBefore, brokenBefore, _ := areaCacheSnapshot(h, "root/doc")
				n := 0
				b.ReportAllocs()
				for b.Loop() {
					w := float32(560)
					if n%2 == 0 {
						w = 480
					}
					update(h, root, func() { *areaW = w })
					n++
				}
				_, _, shapedAfter, brokenAfter, _ := areaCacheSnapshot(h, "root/doc")
				if shapedAfter != shapedBefore {
					b.Fatalf("width benchmark reshaped %d paragraphs, want 0", shapedAfter-shapedBefore)
				}
				if n > 0 {
					b.ReportMetric(0, "reshaped/op")
					b.ReportMetric(float64(brokenAfter-brokenBefore)/float64(n), "rebroken/op")
				}
			})

			b.Run("paste100KB", func(b *testing.B) {
				h, _, _, _ := newBenchWindow(doc.text, 560)
				h.do(func() { h.w.selectText(mid, mid) })
				_, _, shapedBefore, brokenBefore, _ := areaCacheSnapshot(h, "root/doc")
				paste := true
				n := 0
				b.ReportAllocs()
				for b.Loop() {
					if paste {
						h.Type(paste100KB)
					} else if err := h.Press("mod-z"); err != nil {
						b.Fatal(err)
					}
					paste = !paste
					n++
				}
				_, _, shapedAfter, brokenAfter, _ := areaCacheSnapshot(h, "root/doc")
				if n > 0 {
					b.ReportMetric(float64(shapedAfter-shapedBefore)/float64(n), "reshaped/op")
					b.ReportMetric(float64(brokenAfter-brokenBefore)/float64(n), "rebroken/op")
				}
			})

			b.Run("preedit", func(b *testing.B) {
				h, _, _, _ := newBenchWindow(doc.text, 560)
				h.do(func() { h.w.selectText(mid, mid) })
				_, _, shapedBefore, brokenBefore, _ := areaCacheSnapshot(h, "root/doc")
				n := 0
				b.ReportAllocs()
				for b.Loop() {
					p := "ni"
					if n%2 == 0 {
						p = "nih"
					}
					h.do(func() { h.w.preeditInput(p, len(p)) })
					n++
				}
				h.do(func() { h.w.preeditInput("", 0) })
				_, _, shapedAfter, brokenAfter, _ := areaCacheSnapshot(h, "root/doc")
				if n > 0 {
					b.ReportMetric(float64(shapedAfter-shapedBefore)/float64(n), "reshaped/op")
					b.ReportMetric(float64(brokenAfter-brokenBefore)/float64(n), "rebroken/op")
				}
			})

			b.Run("ctrlEnd", func(b *testing.B) {
				h, _, _, _ := newBenchWindow(doc.text, 560)
				toEnd := true
				_, _, shapedBefore, _, _ := areaCacheSnapshot(h, "root/doc")
				b.ReportAllocs()
				for b.Loop() {
					key := jumpHomeKey
					if toEnd {
						key = jumpEndKey
					}
					if err := h.Press(key); err != nil {
						b.Fatal(fmt.Sprintf("%s: %v", key, err))
					}
					toEnd = !toEnd
				}
				_, _, shapedAfter, _, _ := areaCacheSnapshot(h, "root/doc")
				if shapedAfter != shapedBefore {
					b.Fatalf("ctrlEnd/Home navigation reshaped %d paragraphs, want 0", shapedAfter-shapedBefore)
				}
			})

			b.Run("axTextLines", func(b *testing.B) {
				h, _, _, _ := newBenchWindow(doc.text, 560)
				h.do(func() { h.w.selectText(mid, mid) })
				handler := (*platformHandler)(h.w)
				move := true
				b.ReportAllocs()
				for b.Loop() {
					b.StopTimer()
					if move {
						if err := h.Press("right"); err != nil {
							b.Fatal(err)
						}
					} else {
						if err := h.Press("left"); err != nil {
							b.Fatal(err)
						}
					}
					move = !move
					b.StartTimer()
					h.do(func() {
						if _, ok := handler.TextLines("root/doc"); !ok {
							b.Fatal("TextLines failed")
						}
					})
				}
			})
		})
	}
}

package ui

import (
	"testing"

	"github.com/linuxsong/ambi/internal/text"
)

func TestRichEmptySpansKeepLinkRunsDense(t *testing.T) {
	clicked := ""
	spans := make([]TextSpan, maxRichRuns+4)
	spans[0] = Span("A").Link(func(*Cx) { clicked = "A" })
	spans[1] = Span("").PaddingX(30).Href("https://example.com/empty")
	spans[len(spans)-2] = Span(" / ")
	spans[len(spans)-1] = Span("B").Link(func(*Cx) { clicked = "B" })
	root := newView(func(*Cx) Element {
		return Div().Child(Rich(spans...).ID("rich"))
	})
	h := headless(t, root)
	noErrors(t, h)
	if err := h.Click("rich/link1"); err != nil || clicked != "B" {
		t.Fatalf("click after empty spans = %q, %v", clicked, err)
	}
	var old *node
	h.do(func() {
		old = h.w.presented.byID.get("rich")
		if old.text != "A / B" || len(old.spans) != 3 || len(old.children) != 2 ||
			linkFor(old, 0) != old.children[0] || linkFor(old, 1) != nil || linkFor(old, 2) != old.children[1] {
			t.Errorf("text %q, %d spans, %d links", old.text, len(old.spans), len(old.children))
		}
	})
	if spans[1].text != "" || spans[len(spans)-1].child != 0 {
		t.Fatal("Rich modified caller-owned spans")
	}
	update(h, root, func() { spans = spans[len(spans)-1:] })
	noErrors(t, h)
	clicked = ""
	if err := h.Click("rich/link0"); err != nil || clicked != "B" {
		t.Fatalf("reused span clicked %q, %v", clicked, err)
	}
	if linkFor(old, 2) != old.children[1] {
		t.Fatal("old frame lost the original link mapping")
	}
}

func TestRichRunLimitKeepsPlainTail(t *testing.T) {
	spans := make([]TextSpan, maxRichRuns+2)
	for i := range spans {
		spans[i] = Span("x")
	}
	spans[0] = Span("A").Href("https://example.com/first")
	spans[maxRichRuns-1] = Span("B").Href("https://example.com/last")
	spans[maxRichRuns] = Span("C").Href("https://example.com/overflow")
	spans[maxRichRuns+1] = Span("D").Href("https://example.com/wrap")
	for n := maxRichRuns; n <= len(spans); n++ {
		el := Rich(spans[:n]...)
		if len(el.spans) != maxRichRuns || len(el.text) != n || el.text[maxRichRuns-1:] != "BCD"[:n-maxRichRuns+1] {
			t.Fatalf("%d spans: got %d runs, %d bytes", n, len(el.spans), len(el.text))
		}
	}
	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer fonts.Close()
	el := Rich(spans...)
	layout := func(el *TextElement) *text.Paragraph {
		return fonts.LayoutRuns(el.text, richRuns(el.spans, textStyle{}, 1), text.Style{Size: 14}, text.LayoutOptions{})
	}
	p := layout(el)
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != len(spans) {
		t.Fatalf("unexpected layout for %d ASCII characters", len(spans))
	}
	for i, g := range p.Lines[0].Glyphs[maxRichRuns-1:] {
		if want := min(maxRichRuns-1+i, maxRichRuns); g.Run != want {
			t.Errorf("tail glyph %d mapped to run %d, want %d", i, g.Run, want)
		}
	}
	n := &node{
		nodeBuild: &nodeBuild{kind: kindText, spans: el.spans},
		nodeFrame: nodeFrame{para: p, zoom: 1},
		children: []*node{
			{nodeBuild: &nodeBuild{role: RoleLink, linkSpan: 0}},
			{nodeBuild: &nodeBuild{role: RoleLink, linkSpan: maxRichRuns - 1}},
		},
	}
	b := &builder{scale: 1, w: &windowRuntime{}}
	b.placeLinks(n, Rect{Width: p.Lines[0].Width, Height: p.Lines[0].Height}, false)
	if linkFor(n, maxRichRuns) != nil || len(n.children[0].hits) != 1 || len(n.children[1].hits) != 1 {
		t.Errorf("tail acquired a link: first %v, last %v", n.children[0].hits, n.children[1].hits)
	}
	fonts.NextFrame()
	if got := layout(Rich(spans[maxRichRuns:]...)).Lines[0].Glyphs[1].Run; got != 1 {
		t.Errorf("reused tail run = %d, want 1", got)
	}
	if got := p.Lines[0].Glyphs[maxRichRuns+1].Run; got != maxRichRuns {
		t.Errorf("old paragraph's tail run changed to %d", got)
	}
}

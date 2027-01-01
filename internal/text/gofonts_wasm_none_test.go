//go:build js && ambi_web_no_gofont

package text

import (
	"strings"
	"testing"
)

func TestNoGoFontsEmptyTextSafe(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem failed: %v", err)
	}
	defer fs.Close()
	if len(fs.goSans) != 0 || len(fs.goMono) != 0 {
		t.Fatalf("expected zero bundled Go fonts, got goSans=%d goMono=%d", len(fs.goSans), len(fs.goMono))
	}

	st := Style{Size: 14}
	// Layout/LayoutRuns go through shapeRunsCached and must return early without incrementing ShapeCalls.
	if p := fs.Layout("hello", st, LayoutOptions{}); p == nil || len(p.Lines) != 0 {
		t.Fatalf("Layout without fonts = %+v, want empty Paragraph", p)
	}
	if calls := fs.ShapeCalls(); calls != 0 {
		t.Fatalf("Layout without fonts incremented ShapeCalls() to %d, want 0", calls)
	}
	for _, s := range []string{"", "\n", "a\nb"} {
		b := fs.NewBlocks(s, nil, st, LayoutOptions{})
		if b.Paragraphs() < 1 || len(b.paras[0].p.Lines) < 1 {
			t.Fatalf("Blocks(%q) violated non-empty paragraph/line invariant", s)
		}
		_, _, _ = b.LineOf(0, AffinityStrong)
		_, _, _ = b.LineOf(len(b.Text()), AffinityAfter)
		_, _ = b.LineAtY(-1)
		_, _ = b.LineAtY(0)
		_, _ = b.LineAtY(100)
		_, _ = b.Caret(0, AffinityStrong, nil)
		_, _ = b.Caret(len(b.Text()), AffinityStrong, nil)
		_, _ = b.CaretLine(0, AffinityStrong)
		_, _ = b.LineBounds(0, AffinityStrong)
		if _, _, _, ok := b.ExtractEditSpan(0, 0); !ok {
			t.Fatalf("ExtractEditSpan(0, 0) for %q returned ok=false", s)
		}
	}

	// Text that no font can shape keeps its bytes in Blocks.
	for _, s := range []string{"hello", "a\n中\r\nb"} {
		if b := fs.NewBlocks(s, nil, st, LayoutOptions{}); b.Text() != s || b.Paragraphs() != strings.Count(s, "\n")+1 {
			t.Fatalf("Blocks(%q) has text %q in %d paragraphs", s, b.Text(), b.Paragraphs())
		}
	}
	if m := fs.Metrics(st); m != (Metrics{}) {
		t.Fatalf("Metrics without fonts = %+v, want zero", m)
	}

	// White-box check hitting shape's primary==nil guard and breakLocked's empty-Lines guard directly.
	b := fs.NewBlocks("", nil, st, LayoutOptions{})
	fs.mu.Lock()
	if sh := fs.shape("", nil, st); sh != nil {
		fs.mu.Unlock()
		t.Fatalf("shape without primary face returned %+v, want nil", sh)
	}
	blk := block{sh: &shaped{}}
	ok := b.breakLocked(&blk)
	fs.mu.Unlock()
	if ok {
		t.Fatal("breakLocked must return false when layoutShaped produces zero lines")
	}
}

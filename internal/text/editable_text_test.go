package text

import (
	"math"
	"strings"
	"testing"
	"unsafe"
)

func TestNoHangTrailingSpace(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(LayoutOptions{}); got != 24 {
			t.Fatalf("unsafe.Sizeof(LayoutOptions{}) = %d, want 24", got)
		}
		if got := unsafe.Sizeof(layoutKey{}); got > 104 {
			t.Fatalf("unsafe.Sizeof(layoutKey{}) = %d, want <= 104", got)
		}
	}
	fs := newGoFS(t)
	st := Style{Size: 16}

	hang := fs.Layout("abc   ", st, LayoutOptions{MaxWidth: 0, Wrap: true})
	noHang := fs.Layout("abc   ", st, LayoutOptions{MaxWidth: 0, Wrap: true, NoHangTrailingSpace: true})
	noWrap := fs.Layout("abc   ", st, LayoutOptions{MaxWidth: 0, Wrap: false})

	if !ParagraphEqual(noHang, noWrap) {
		t.Fatal("NoHangTrailingSpace with MaxWidth<=0 must normalize identically to Wrap:false")
	}
	if len(hang.Lines) != 1 || len(noHang.Lines) != 1 {
		t.Fatalf("unexpected line counts: hang=%d noHang=%d", len(hang.Lines), len(noHang.Lines))
	}
	if noHang.Lines[0].Width <= hang.Lines[0].Width {
		t.Fatalf("trailing spaces still hung: noHang=%v hang=%v", noHang.Lines[0].Width, hang.Lines[0].Width)
	}
	// Cache key must not split when normalized options match.
	normA := (LayoutOptions{MaxWidth: 0, Wrap: true, NoHangTrailingSpace: true}).normalize()
	normB := (LayoutOptions{MaxWidth: 0, Wrap: false}).normalize()
	if normA != normB {
		t.Fatalf("normalize mismatch: %+v != %+v", normA, normB)
	}
	// Blocks honors NoHangTrailingSpace when MaxWidth <= 0, and stays wrapped when MaxWidth > 0.
	bNoHang := fs.NewBlocks("abc   ", nil, st, LayoutOptions{MaxWidth: 0, NoHangTrailingSpace: true})
	bWrap := fs.NewBlocks("abc   ", nil, st, LayoutOptions{MaxWidth: 0, Wrap: true})
	if bNoHang.opt.Wrap {
		t.Fatal("blocksOptions kept Wrap=true for NoHangTrailingSpace with MaxWidth<=0")
	}
	if bNoHang.Width() <= bWrap.Width() {
		t.Fatalf("Blocks trailing spaces still hung: noHang=%v wrap=%v", bNoHang.Width(), bWrap.Width())
	}
	bBounded := fs.NewBlocks("abc   ", nil, st, LayoutOptions{MaxWidth: 120, NoHangTrailingSpace: true})
	if !bBounded.opt.Wrap {
		t.Fatal("blocksOptions must keep Wrap=true when MaxWidth > 0")
	}
}

func TestItemizeControlRunIsolation(t *testing.T) {
	fs := newBidiFS(t)
	st := Style{Size: 16}

	cases := []struct {
		name string
		s    string
	}{
		{"lf_combining", "\n\u0301"},
		{"tab_combining", "\t\u0301"},
		{"us_letter", "\x1fA"},
		{"us_lf", "a\x1f\nb"},
		{"crlf", "a\r\nb"},
		{"ls", "a\u2028b"},
		{"vt", "a\vb"},
		{"trailing_lf", "hello\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := fs.Layout(tc.s, st, LayoutOptions{MaxWidth: 0, Wrap: false, NoHangTrailingSpace: true})
			if len(p.Lines) == 0 {
				t.Fatal("expected at least one line")
			}
			// Hard line breaks split into multiple lines and exclude trailing terminators from Line.End.
			wantEnd := len(strings.TrimRight(tc.s, "\n"))
			if gotEnd := p.Lines[len(p.Lines)-1].End; gotEnd != wantEnd {
				t.Fatalf("%s: last line.End=%d, want %d (lines=%d)", tc.name, gotEnd, wantEnd, len(p.Lines))
			}
			for li := range p.Lines {
				line := &p.Lines[li]
				cx := line.CaretXAffinity(line.End, AffinityStrong)
				if math.IsNaN(float64(cx)) || math.IsInf(float64(cx), 0) || cx < 0 {
					t.Fatalf("%s line %d: invalid end CaretXAffinity=%v", tc.name, li, cx)
				}
				exts := line.RangeExtents(line.Start, line.End)
				if line.Width > 0 && len(exts) == 0 {
					t.Fatalf("%s line %d: expected non-empty RangeExtents for width=%v", tc.name, li, line.Width)
				}
				for _, ext := range exts {
					if math.IsNaN(float64(ext.Left)) || math.IsNaN(float64(ext.Right)) || ext.Right < ext.Left {
						t.Fatalf("%s line %d: invalid extent %+v", tc.name, li, ext)
					}
				}
			}
		})
	}

	// 50,000 consecutive tabs after 'W' must collapse into exactly 2 runs.
	manyTabs := "W" + strings.Repeat("\t", 50000)
	items := testItems(fs, manyTabs, nil, st)
	if len(items) != 2 {
		t.Fatalf("expected 2 runs for W + 50000 tabs, got %d", len(items))
	}
	if items[0].start != 0 || items[0].end != 1 || items[1].start != 1 || items[1].end != len(manyTabs) {
		t.Fatalf("unexpected run bounds: %+v", items)
	}
}

func TestParagraphAndBlocksEqual(t *testing.T) {
	fs := newGoFS(t)
	st := Style{Size: 16}
	opt := LayoutOptions{MaxWidth: 160, Wrap: true}

	p1 := fs.Layout("hello world", st, opt)
	p2 := fs.Layout("hello world", st, opt)
	if !ParagraphEqual(p1, p2) {
		t.Fatal("identical paragraphs should be equal")
	}
	if !ParagraphEqual(nil, nil) || ParagraphEqual(p1, nil) {
		t.Fatal("nil paragraph comparison mismatch")
	}
	cp := *p1
	cp.Lines = append([]Line(nil), p1.Lines...)
	cp.Truncated = !cp.Truncated
	if ParagraphEqual(p1, &cp) {
		t.Fatal("Truncated diff should be detected")
	}
	cp = *p1
	cp.Lines = append([]Line(nil), p1.Lines...)
	cp.Lines[0].hangingSpace = !cp.Lines[0].hangingSpace
	if ParagraphEqual(p1, &cp) {
		t.Fatal("hangingSpace diff should be detected")
	}
	cp = *p1
	cp.Lines = append([]Line(nil), p1.Lines...)
	cp.Lines[0].extra = &lineExtra{glyphAdv: []lineGlyphAdv{{left: 1, right: 2}}}
	if ParagraphEqual(p1, &cp) {
		t.Fatal("lineExtra diff should be detected")
	}
	cp = *p1
	cp.truncSlow = []uint8{1}
	if ParagraphEqual(p1, &cp) {
		t.Fatal("truncSlow diff should be detected")
	}

	b1 := fs.NewBlocks("line1\nline2\nline3", nil, st, opt)
	b2 := fs.NewBlocks("line1\nline2\nline3", nil, st, opt)
	// Mutate runtime stats only; BlocksEqual must ignore them.
	b1.Update("line1\nline2X\nline3", nil, 11, 11, 12)
	b3 := fs.NewBlocks("line1\nline2X\nline3", nil, st, opt)
	if !BlocksEqual(b1, b3) {
		t.Fatal("BlocksEqual must treat incrementally updated and freshly built Blocks as equal")
	}
	// BlocksEqual skips redundant per-line src string comparison when top-level b.s matches.
	b3.paras[0].p = &Paragraph{}
	*b3.paras[0].p = *b1.paras[0].p
	b3.paras[0].p.Lines = append([]Line(nil), b1.paras[0].p.Lines...)
	b3.paras[0].p.Lines[0].src = "ignored-in-blocks-equal"
	if !BlocksEqual(b1, b3) {
		t.Fatal("BlocksEqual must skip redundant line.src check when top-level text matches")
	}
	if ParagraphEqual(b1.paras[0].p, b3.paras[0].p) {
		t.Fatal("ParagraphEqual must still compare line.src")
	}
	if BlocksEqual(b1, b2) {
		t.Fatal("BlocksEqual must detect text difference")
	}
	if !BlocksEqual(nil, nil) || BlocksEqual(b1, nil) {
		t.Fatal("nil Blocks comparison mismatch")
	}
}

package text

import (
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/image/font/gofont/goregular"
)

// checkSame checks that b is laid out exactly as NewBlocks lays out its
// text and runs.
func checkSame(t *testing.T, b *Blocks) bool {
	t.Helper()
	want := b.fs.NewBlocks(b.s, b.runs, b.st, b.opt)
	if len(b.paras) != len(want.paras) {
		t.Errorf("%q: %d paragraphs, want %d", short(b.s), len(b.paras), len(want.paras))
		return false
	}
	for k := range want.paras {
		w, g := &want.paras[k], &b.paras[k]
		if g.start != w.start || g.top != w.top || g.run != w.run || g.nRuns != w.nRuns {
			t.Errorf("%q: paragraph %d at %d, top %v, runs[%d:+%d]; want %d, %v, runs[%d:+%d]",
				short(b.s), k, g.start, g.top, g.run, g.nRuns, w.start, w.top, w.run, w.nRuns)
			return false
		}
		if d := deepDiff(w.p, g.p); d != "" {
			t.Errorf("%q: paragraph %d %q: %s", short(b.s), k, short(b.s[g.start:b.end(k)]), d)
			return false
		}
	}
	if b.width != want.width || b.height != want.height || b.lines != want.lines {
		t.Errorf("%q: width %v, height %v, %d lines; want %v, %v, %d",
			short(b.s), b.width, b.height, b.lines, want.width, want.height, want.lines)
		return false
	}
	return true
}

// checkRebreak breaks the lines of b again at another width and back
// without shaping, checking it against a full build each time: the shaped
// paragraphs updates kept must still be those of the text and runs.
func checkRebreak(t *testing.T, b *Blocks) {
	t.Helper()
	for _, opt := range []LayoutOptions{{MaxWidth: 40, BreakWords: true}, b.opt} {
		shaped := b.reshaped
		b.SetOptions(opt)
		if b.reshaped != shaped {
			t.Errorf("%+v: %d paragraphs shaped, want 0", opt, b.reshaped-shaped)
		}
		if !checkSame(t, b) {
			return
		}
	}
}

// paragraphSpans returns the byte ranges of the paragraphs of s.
func paragraphSpans(s string) [][2]int {
	starts := paragraphStarts(s)
	spans := make([][2]int, len(starts))
	for k, ps := range starts {
		pe := len(s)
		if k+1 < len(starts) {
			pe = starts[k+1]
		}
		spans[k] = [2]int{ps, pe}
	}
	return spans
}

// clippedRuns returns the runs styling the paragraph s[ps:pe] as it is
// shaped alone: End relative to ps and clamped to the paragraph.
func clippedRuns(runs []Run, ps, pe int) []Run {
	i, n := clipRuns(runs, 0, ps, pe)
	out := slices.Clone(runs[i : i+n])
	for k := range out {
		out[k].End = min(max(out[k].End-ps, 0), pe-ps)
	}
	return out
}

// minReshaped returns how many paragraphs of s no update from old can
// keep: all but those with the bounds and runs of an old paragraph, in
// place before the edit or moved by it after. An update from or to the
// empty text lays out everything.
func minReshaped(old string, oldRuns []Run, s string, runs []Run, start, oldEnd, newEnd int) int {
	if old == "" || s == "" {
		return len(paragraphStarts(s))
	}
	delta := newEnd - oldEnd
	kept := map[[2]int]bool{}
	for _, p := range paragraphSpans(old) {
		kept[p] = true
	}
	n := 0
	for _, p := range paragraphSpans(s) {
		o := p
		switch {
		case start == oldEnd && start == newEnd, p[1] <= start:
		case p[0] >= newEnd:
			o = [2]int{p[0] - delta, p[1] - delta}
		default:
			n++
			continue
		}
		if !kept[o] || !slices.Equal(clippedRuns(oldRuns, o[0], o[1]), clippedRuns(runs, p[0], p[1])) {
			n++
		}
	}
	return n
}

// shiftRuns moves the run ends as an editor does for an edit replacing
// [start, oldEnd) by [start, newEnd): ends in the replaced bytes move to
// start, later ones by the length change, and runs left empty are dropped.
func shiftRuns(runs []Run, start, oldEnd, newEnd int) []Run {
	if runs == nil {
		return nil
	}
	out := []Run{}
	prev := 0
	for _, r := range runs {
		switch {
		case r.End >= oldEnd:
			r.End += newEnd - oldEnd
		case r.End > start:
			r.End = start
		}
		if r.End > prev {
			out = append(out, r)
			prev = r.End
		}
	}
	return out
}

func TestBlocksUpdate(t *testing.T) {
	fs := newBidiFS(t)
	const s3 = "abc\ndef\nghi"
	for _, c := range []struct {
		name          string
		s             string
		runs          []Run
		start, oldEnd int
		repl          string
		restyle       bool // newRuns replace runs; otherwise they shift
		newRuns       []Run
		want          int // paragraphs shaped
	}{
		{name: "insert at start", s: s3, start: 0, oldEnd: 0, repl: "X", want: 1},
		{name: "insert in middle", s: s3, start: 5, oldEnd: 5, repl: "X", want: 1},
		{name: "insert at end", s: s3, start: 11, oldEnd: 11, repl: "X", want: 1},
		{name: "delete at start", s: s3, start: 0, oldEnd: 1, want: 1},
		{name: "delete in middle", s: s3, start: 5, oldEnd: 6, want: 1},
		{name: "delete at end", s: s3, start: 10, oldEnd: 11, want: 1},
		{name: "replace", s: s3, start: 4, oldEnd: 7, repl: "xyz", want: 1},
		{name: "unchanged", s: s3, start: 4, oldEnd: 4, want: 0},

		{name: "split", s: s3, start: 5, oldEnd: 5, repl: "\n", want: 2},
		{name: "split cr lf", s: s3, start: 5, oldEnd: 5, repl: "\r\n", want: 2},
		{name: "split cr", s: s3, start: 5, oldEnd: 5, repl: "\r", want: 2},
		{name: "split u+2029", s: s3, start: 5, oldEnd: 5, repl: "\u2029", want: 2},
		{name: "split u+0085", s: s3, start: 5, oldEnd: 5, repl: "\u0085", want: 2},
		{name: "split u+001c", s: s3, start: 5, oldEnd: 5, repl: "\x1c", want: 2},
		{name: "split cr lf pair", s: "ab\r\ncd", start: 3, oldEnd: 3, repl: "X", want: 2},
		{name: "line break", s: s3, start: 5, oldEnd: 5, repl: "\v", want: 1},
		{name: "insert empty line", s: s3, start: 4, oldEnd: 4, repl: "\n", want: 1},
		{name: "insert paragraph", s: s3, start: 4, oldEnd: 4, repl: "xy\n", want: 1},
		{name: "insert paragraphs", s: s3, start: 5, oldEnd: 5, repl: "1\n2\n3", want: 3},

		{name: "merge", s: s3, start: 3, oldEnd: 4, want: 1},
		{name: "merge around separator", s: s3, start: 2, oldEnd: 6, want: 1},
		{name: "delete across paragraphs", s: s3, start: 2, oldEnd: 9, want: 1},
		{name: "delete cr lf", s: "ab\r\ncd", start: 2, oldEnd: 4, want: 1},
		{name: "delete cr of cr lf", s: "ab\r\ncd", start: 2, oldEnd: 3, want: 1},
		{name: "delete lf of cr lf", s: "ab\r\ncd", start: 3, oldEnd: 4, want: 1},
		{name: "delete separator of empty line", s: "a\n\n\nb", start: 2, oldEnd: 3, want: 0},

		{name: "replace paragraph", s: s3, start: 4, oldEnd: 8, repl: "xy\n", want: 1},
		{name: "delete paragraph", s: s3, start: 4, oldEnd: 8, want: 0},
		{name: "delete first paragraph", s: s3, start: 0, oldEnd: 4, want: 0},
		{name: "delete last paragraph", s: s3, start: 7, oldEnd: 11, want: 1},
		{name: "replace everything", s: s3, start: 0, oldEnd: 11, repl: "x\ny\nz", want: 3},
		{name: "replace separator", s: s3, start: 3, oldEnd: 4, repl: "\u2029", want: 1},
		{name: "replace cr lf", s: "ab\r\ncd", start: 2, oldEnd: 4, repl: "\n", want: 1},
		{name: "lf joins cr", s: "ab\rcd", start: 3, oldEnd: 3, repl: "\n", want: 1},
		{name: "delete joins cr lf", s: "ab\rX\ncd", start: 3, oldEnd: 4, want: 1},

		{name: "append after final separator", s: "abc\n", start: 4, oldEnd: 4, repl: "def", want: 1},
		{name: "append paragraphs", s: "abc\n", start: 4, oldEnd: 4, repl: "d\ne", want: 2},
		{name: "append after final u+0085", s: "abc\u0085", start: 5, oldEnd: 5, repl: "d", want: 1},
		{name: "append after final u+2029", s: "abc\u2029", start: 6, oldEnd: 6, repl: "d", want: 1},
		{name: "append separator", s: "abc", start: 3, oldEnd: 3, repl: "\n", want: 1},
		{name: "delete final separator", s: "abc\n", start: 3, oldEnd: 4, want: 1},
		{name: "rtl", s: "שלום\nעולם\nabc", start: 6, oldEnd: 6, repl: "מ", want: 1},

		{name: "restyle one paragraph", s: "aa\nbb\ncc", runs: []Run{{End: 4, Weight: 700}},
			restyle: true, newRuns: []Run{{End: 5, Weight: 700}}, want: 1},
		{name: "split run", s: "aa\nbb\ncc", runs: []Run{{End: 8, Weight: 700}},
			restyle: true, newRuns: []Run{{End: 1, Weight: 700}, {End: 8, Weight: 700}}, want: 1},
		{name: "run across paragraphs", s: "aa\nbb\ncc\ndd",
			restyle: true, newRuns: []Run{{End: 2}, {End: 7, Italic: true}}, want: 3},
		{name: "drop runs", s: "aa\nbb\ncc", runs: []Run{{End: 4, Weight: 700}},
			restyle: true, newRuns: []Run{}, want: 2},
		{name: "restyle without change", s: "aa\nbb\ncc", runs: []Run{{End: 4, Weight: 700}},
			restyle: true, newRuns: []Run{{End: 4, Weight: 700}}, want: 0},
		{name: "insert with runs", s: "Bold\nnext\nlast", runs: []Run{{End: 4, Weight: 700}, {End: 14, Italic: true}},
			start: 7, oldEnd: 7, repl: "X", want: 1},
		{name: "insert before run end", s: s3, runs: []Run{{End: 9, Weight: 700}},
			start: 1, oldEnd: 1, repl: "X", want: 1},
		{name: "delete run", s: s3, runs: []Run{{End: 2}, {End: 5, Weight: 700}, {End: 11}},
			start: 1, oldEnd: 6, want: 1},
		{name: "split with runs", s: s3, runs: []Run{{End: 5, Size: 20}, {End: 11, Italic: true}},
			start: 5, oldEnd: 5, repl: "\n", want: 2},
		{name: "merge with runs", s: s3, runs: []Run{{End: 3, Size: 20}, {End: 9, Italic: true}},
			start: 3, oldEnd: 4, want: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := c.s[:c.start] + c.repl + c.s[c.oldEnd:]
			newEnd := c.start + len(c.repl)
			runs := shiftRuns(c.runs, c.start, c.oldEnd, newEnd)
			if c.restyle {
				runs = c.newRuns
			}
			if n := minReshaped(c.s, c.runs, s, runs, c.start, c.oldEnd, newEnd); n != c.want {
				t.Fatalf("no update can shape fewer than %d paragraphs, want %d", n, c.want)
			}
			for _, opt := range []LayoutOptions{{}, {MaxWidth: 40}} {
				b := fs.NewBlocks(c.s, c.runs, Style{Size: 15}, opt)
				shaped, broken := b.reshaped, b.rebroken
				b.Update(s, runs, c.start, c.oldEnd, newEnd)
				if n := b.reshaped - shaped; n != c.want || b.rebroken-broken != n {
					t.Errorf("%+v: %d paragraphs shaped, %d broken; want %d", opt, n, b.rebroken-broken, c.want)
				}
				if checkSame(t, b) {
					checkRebreak(t, b)
				}
			}
		})
	}
}

func TestBlocksUpdateRemapVisits(t *testing.T) {
	fs := newGoFS(t)
	prefix := strings.Repeat("unchanged\n", 128)
	s := prefix + "ab"
	runs := []Run{{End: len(prefix)}}
	b := fs.NewBlocks(s, runs, Style{Size: 16}, LayoutOptions{})
	// Only the tail needs new indexes. The old paragraphs do not use
	// the base style whose global index moved from 1 to 2.
	before, shaped := b.remapped, b.reshaped
	b.Update(s, append(runs, Run{End: len(prefix) + 1}), 0, 0, 0)
	if visits := b.remapped - before; visits != 2 || b.reshaped-shaped != 1 {
		t.Fatalf("appending a run visited %d glyphs and reshaped %d paragraphs, want 2 and 1", visits, b.reshaped-shaped)
	}
	tail := b.paras[len(b.paras)-1].p.Lines[0].Glyphs
	if tail[0].Run != 1 || tail[1].Run != 2 || b.paras[0].p.Lines[0].Glyphs[0].Run != 0 {
		t.Fatal("wrong prefix, decorated tail or base style after appending a run")
	}
	// Splitting the first run renumbers the remaining paragraphs, including
	// the tail's unstyled glyph. These remaps must still happen.
	before = b.remapped
	b.Update(s, []Run{{End: 1}, {End: len(prefix)}, {End: len(prefix) + 1}}, 0, 0, 0)
	if visits := b.remapped - before; visits != 127*len("unchanged")+2 {
		t.Fatalf("splitting the first run visited %d glyphs", visits)
	}
	tail = b.paras[len(b.paras)-1].p.Lines[0].Glyphs
	if tail[0].Run != 2 || tail[1].Run != 3 {
		t.Fatalf("tail after renumbering: %+v", tail)
	}
	checkSame(t, b)
}

// TestBlocksUpdateRandom applies random edits to text with and without
// runs, checking every update against a full build, and that it shapes
// only the paragraphs no update could keep.
func TestBlocksUpdateRandom(t *testing.T) {
	tokens := []string{"abc ", "de", "שלום ", "مرحبا", "12", " ", "\u0301", "\v", "“", ".",
		"\n", "\r", "\r\n", "\u2029", "\u0085", "\x1c", "\n\n"}
	styles := []Run{{}, {Weight: 700}, {Italic: true}, {Size: 20}, {Mono: true}}
	widths := []LayoutOptions{{MaxWidth: 120}, {MaxWidth: 40, BreakWords: true}, {}, {MaxWidth: 80, LineHeight: 30}}
	for _, styled := range []bool{false, true} {
		name := "plain"
		if styled {
			name = "runs"
		}
		t.Run(name, func(t *testing.T) {
			fs := newBidiFS(t)
			r := rand.New(rand.NewPCG(1, 2))
			text := func(n int) string {
				var sb strings.Builder
				for range n {
					sb.WriteString(tokens[r.IntN(len(tokens))])
				}
				return sb.String()
			}
			bounds := func(s string) []int {
				var bs []int
				for i := range s {
					bs = append(bs, i)
				}
				return append(bs, len(s))
			}
			// randomRuns styles s with runs ending at rune boundaries,
			// some past its end and some leaving its end unstyled.
			randomRuns := func(s string) []Run {
				bs := bounds(s)
				runs := []Run{}
				for end := 0; end < len(s); {
					end = bs[min(sort.SearchInts(bs, end)+1+r.IntN(12), len(bs)-1)]
					st := styles[r.IntN(len(styles))]
					st.End = end
					runs = append(runs, st)
				}
				if len(runs) > 0 {
					switch r.IntN(3) {
					case 0:
						runs[len(runs)-1].End += 5
					case 1:
						runs = runs[:len(runs)-1]
					}
				}
				return runs
			}
			s := text(30)
			var runs []Run
			if styled {
				runs = randomRuns(s)
			}
			b := fs.NewBlocks(s, runs, Style{Size: 15}, widths[0])
			for step := range 400 {
				bs := bounds(s)
				j := r.IntN(len(bs))
				start, oldEnd := bs[j], bs[j]
				switch {
				case len(s) > 400:
					oldEnd = bs[min(j+10+r.IntN(30), len(bs)-1)]
				case r.IntN(2) == 0:
					oldEnd = bs[min(j+r.IntN(8), len(bs)-1)]
				}
				repl := text(r.IntN(4))
				ns := s[:start] + repl + s[oldEnd:]
				newEnd := start + len(repl)
				nruns := shiftRuns(runs, start, oldEnd, newEnd)
				if styled && (len(nruns) == 0 || r.IntN(4) == 0) {
					nruns = slices.Clone(nruns)
					switch k := r.IntN(max(len(nruns), 1)); {
					case len(nruns) == 0 || r.IntN(4) == 0:
						nruns = randomRuns(ns)
					case r.IntN(2) == 0:
						// Restyle run k.
						end := nruns[k].End
						nruns[k] = styles[r.IntN(len(styles))]
						nruns[k].End = end
					default:
						// Split run k in two of the same style.
						lo := 0
						if k > 0 {
							lo = nruns[k-1].End
						}
						mid := min(lo+(nruns[k].End-lo)/2, len(ns))
						for mid > lo && !isRuneStart(ns, mid) {
							mid--
						}
						if mid > lo {
							half := nruns[k]
							half.End = mid
							nruns = slices.Insert(nruns, k, half)
						}
					}
				}
				want := minReshaped(s, runs, ns, nruns, start, oldEnd, newEnd)
				shaped, broken := b.reshaped, b.rebroken
				b.Update(ns, nruns, start, oldEnd, newEnd)
				if n := b.reshaped - shaped; n != want || b.rebroken-broken != n {
					t.Errorf("%d paragraphs shaped, %d broken; want %d", n, b.rebroken-broken, want)
				}
				checkSame(t, b)
				if step%25 == 24 {
					opt := widths[r.IntN(len(widths))]
					shaped := b.reshaped
					b.SetOptions(opt)
					if b.reshaped != shaped {
						t.Errorf("%+v: %d paragraphs shaped, want 0", opt, b.reshaped-shaped)
					}
					checkSame(t, b)
				}
				if t.Failed() {
					t.Fatalf("step %d: Update(%q, %v, %d, %d, %d) of %q, %v",
						step, short(ns), nruns, start, oldEnd, newEnd, short(s), runs)
				}
				s, runs = ns, nruns
			}
		})
	}
}

// isRuneStart reports whether byte i of s starts a rune.
func isRuneStart(s string, i int) bool {
	return i == len(s) || s[i]&0xC0 != 0x80
}

func TestBlocksSetOptions(t *testing.T) {
	fs := newBidiFS(t)
	const s = "First paragraph with several words to wrap\nsecond one\n\nthird שלום עולם\nlast"
	runs := []Run{{End: 5, Weight: 700}, {End: 30}, {End: 50, Italic: true}}
	b := fs.NewBlocks(s, runs, Style{Size: 15}, LayoutOptions{})
	for _, opt := range []LayoutOptions{
		{MaxWidth: 120},
		{MaxWidth: 120, LineHeight: 41},
		{MaxWidth: 120, LineHeight: 41, BreakWords: true},
		{MaxWidth: 40, LineHeight: 41, BreakWords: true},
	} {
		shaped, broken := b.reshaped, b.rebroken
		b.SetOptions(opt)
		if n := b.reshaped - shaped; n != 0 || b.rebroken-broken != b.Paragraphs() {
			t.Errorf("%+v: %d paragraphs shaped, %d broken; want 0, %d", opt, n, b.rebroken-broken, b.Paragraphs())
		}
		checkSame(t, b)
	}
	// Options Blocks ignores change nothing.
	shaped, broken := b.reshaped, b.rebroken
	b.SetOptions(LayoutOptions{MaxWidth: 40, LineHeight: 41, BreakWords: true, MaxLines: 1, Ellipsis: true})
	b.SetStyle(Style{Size: 15})
	if b.reshaped != shaped || b.rebroken != broken {
		t.Errorf("unchanged options and style: %d paragraphs shaped, %d broken; want 0", b.reshaped-shaped, b.rebroken-broken)
	}
	b.SetStyle(Style{Size: 20, Weight: 700})
	if n := b.reshaped - shaped; n != b.Paragraphs() {
		t.Errorf("new style: %d paragraphs shaped, want %d", n, b.Paragraphs())
	}
	checkSame(t, b)
}

// TestBlocksRebuild checks the updates that lay out everything again.
func TestBlocksRebuild(t *testing.T) {
	fs := newGoFS(t)
	b := fs.NewBlocks("abc\ndef\nghi", nil, Style{Size: 15}, LayoutOptions{MaxWidth: 40})
	rebuilt := func(name string, update func()) {
		t.Helper()
		shaped := b.reshaped
		update()
		if n := b.reshaped - shaped; n != b.Paragraphs() {
			t.Errorf("%s: %d paragraphs shaped, want all %d", name, n, b.Paragraphs())
		}
		checkSame(t, b)
	}
	// Ranges inconsistent with the texts.
	rebuilt("old end past the text", func() { b.Update("abc\ndeX\nghi", nil, 6, 20, 7) })
	rebuilt("start after old end", func() { b.Update("abc\ndeY\nghi", nil, 7, 6, 7) })
	rebuilt("lengths", func() { b.Update("abc\ndefX\nghi", nil, 6, 6, 6) })
	// U+2029 to U+3029 changes one byte, splitting the separator.
	b.Update("a\u2029b", nil, 0, len(b.s), len("a\u2029b"))
	rebuilt("split separator", func() { b.Update("a\u3029b", nil, 1, 2, 2) })
	// The empty text.
	rebuilt("to empty", func() { b.Update("", nil, 0, len(b.s), 0) })
	rebuilt("from empty", func() { b.Update("x\ny", nil, 0, 0, 3) })
	// New fonts.
	register := func(family string) {
		t.Helper()
		gen := fs.Generation()
		data := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: family, weight: 400, fsSel: 0x0040})
		if _, err := fs.RegisterFont(data); err != nil {
			t.Fatal(err)
		}
		if fs.Generation() == gen {
			t.Fatalf("registering %s left the generation at %d", family, gen)
		}
	}
	register("Blocks Sans A")
	rebuilt("new fonts", func() { b.Update("x\nyz", nil, 3, 3, 4) })
	register("Blocks Sans B")
	rebuilt("new fonts, same options", func() { b.SetOptions(b.opt) })
	register("Blocks Sans C")
	rebuilt("new fonts, same style", func() { b.SetStyle(b.st) })
}

// TestBlocksUpdateCopies checks that the paragraphs updates lay out do not
// refer to the texts of the updates, which edits in different paragraphs
// would otherwise all keep alive, while those of the full build share its
// text.
func TestBlocksUpdateCopies(t *testing.T) {
	fs := newGoFS(t)
	built := strings.Repeat("some words\n", 20)
	b := fs.NewBlocks(built, nil, Style{Size: 15}, LayoutOptions{MaxWidth: 40})
	var texts []string
	edited := map[int]bool{}
	for k := 0; k < 20; k += 2 {
		i := b.paras[k].start + 2
		s := b.s[:i] + "x" + b.s[i:]
		b.Update(s, nil, i, i, i+1)
		texts = append(texts, s)
		edited[k] = true
	}
	// Restyling paragraph 1 shapes it and paragraph 0 again.
	b.Update(b.s, []Run{{End: b.paras[1].start}, {End: b.end(1), Weight: 700}}, 0, 0, 0)
	edited[1] = true
	if !checkSame(t, b) {
		return
	}
	within := func(src, text string) bool {
		p, q := uintptr(unsafe.Pointer(unsafe.StringData(src))), uintptr(unsafe.Pointer(unsafe.StringData(text)))
		return src != "" && p >= q && p < q+uintptr(len(text))
	}
	for k := range b.paras {
		blk := &b.paras[k]
		srcs := []string{blk.sh.src}
		for _, l := range blk.p.Lines {
			srcs = append(srcs, l.src)
		}
		for _, src := range srcs {
			for j, text := range texts {
				if within(src, text) {
					t.Errorf("paragraph %d refers to the text of update %d", k, j)
				}
			}
			if within(src, built) == edited[k] {
				t.Errorf("paragraph %d (laid out again: %v) shares the built text: %v", k, edited[k], !edited[k])
			}
		}
	}

	// Nor do the paragraphs an update or a rebuild drops stay behind the
	// others.
	dropped := func(when string) {
		for k, blk := range b.paras[len(b.paras):cap(b.paras)] {
			if blk.sh != nil || blk.p != nil {
				t.Errorf("%s: slot %d after the %d paragraphs keeps a layout", when, len(b.paras)+k, len(b.paras))
				return
			}
		}
	}
	i := b.paras[10].start
	b.Update(b.s[:i], b.runs, i, len(b.s), i)
	if len(b.paras) != 10 || !checkSame(t, b) {
		t.Fatalf("deleting the last 10 paragraphs left %d", len(b.paras))
	}
	dropped("deleting paragraphs")
	b.Update("x", nil, 0, 0, 0)
	if len(b.paras) != 1 || !checkSame(t, b) {
		t.Fatalf("rebuilding left %d paragraphs", len(b.paras))
	}
	dropped("rebuilding")
}

func TestBlocksLinesFromResetCountsAndShapeCalls(t *testing.T) {
	fs := newGoFS(t)
	s := "first line\nsecond wrapped line\nthird"
	opt := LayoutOptions{MaxWidth: 60}
	st := Style{Size: 15}
	baseCalls := fs.ShapeCalls()
	b := fs.NewBlocks(s, nil, st, opt)
	if got := fs.ShapeCalls() - baseCalls; got != 3 {
		t.Fatalf("initial ShapeCalls = %d, want 3", got)
	}
	reshaped, rebroken := b.Counts()
	if reshaped != 3 || rebroken != 3 {
		t.Fatalf("initial Counts = (%d, %d), want (3, 3)", reshaped, rebroken)
	}

	var all []BlockLine
	for bl := range b.Lines(0, len(s)) {
		all = append(all, bl)
	}
	collect := func(k, li int) []BlockLine {
		var out []BlockLine
		for bl := range b.LinesFrom(k, li) {
			out = append(out, bl)
		}
		return out
	}
	if got := collect(-1, -3); len(got) != len(all) {
		t.Fatalf("LinesFrom(-1, -3) = %d lines, want %d", len(got), len(all))
	}
	// Repeating iteration over the same iter.Seq must yield identical results.
	seq := b.LinesFrom(1, 0)
	for pass := range 2 {
		var rep []BlockLine
		for bl := range seq {
			rep = append(rep, bl)
		}
		want := collect(1, 0)
		if !slices.Equal(rep, want) {
			t.Fatalf("LinesFrom repeat pass %d = %+v, want %+v", pass, rep, want)
		}
	}
	for startIdx, want := range all {
		got := collect(want.Paragraph, want.Index)
		if len(got) != len(all)-startIdx {
			t.Fatalf("LinesFrom(%d, %d) = %d lines, want %d", want.Paragraph, want.Index, len(got), len(all)-startIdx)
		}
		for j := range got {
			if got[j] != all[startIdx+j] {
				t.Fatalf("LinesFrom(%d, %d)[%d] = %+v, want %+v", want.Paragraph, want.Index, j, got[j], all[startIdx+j])
			}
		}
	}
	if got := collect(b.Paragraphs(), 0); len(got) != 0 {
		t.Fatalf("LinesFrom past end = %d lines, want 0", len(got))
	}

	// SetOptions only breaks lines again (zero shaping calls).
	callsBeforeOpt := fs.ShapeCalls()
	b.SetOptions(LayoutOptions{MaxWidth: 120})
	if fs.ShapeCalls() != callsBeforeOpt {
		t.Fatalf("SetOptions incremented ShapeCalls from %d to %d", callsBeforeOpt, fs.ShapeCalls())
	}
	reshaped2, rebroken2 := b.Counts()
	if reshaped2 != reshaped || rebroken2 <= rebroken {
		t.Fatalf("Counts after SetOptions = (%d, %d), prev (%d, %d)", reshaped2, rebroken2, reshaped, rebroken)
	}

	// Reset lays out everything in place with the new text and style.
	b.Reset("alpha\nbeta", nil, Style{Size: 20}, LayoutOptions{MaxWidth: 200})
	if !checkSame(t, b) {
		t.Fatal("Reset result does not match NewBlocks")
	}
	reshaped3, rebroken3 := b.Counts()
	if reshaped3 != reshaped2+2 || rebroken3 != rebroken2+2 {
		t.Fatalf("Counts after Reset = (%d, %d), want (%d, %d)", reshaped3, rebroken3, reshaped2+2, rebroken2+2)
	}
}

func TestBlocksExtractEditSpan(t *testing.T) {
	fs := newGoFS(t)
	st := Style{Size: 14}
	opt := LayoutOptions{MaxWidth: 80}

	t.Run("boundsAndStale", func(t *testing.T) {
		b := fs.NewBlocks("ab\ncd", nil, st, opt)
		for _, r := range [][2]int{{-1, 0}, {3, 2}, {0, 6}} {
			if span, _, _, ok := b.ExtractEditSpan(r[0], r[1]); ok || span != nil {
				t.Fatalf("ExtractEditSpan(%d, %d) = (%v, ok=%v), want (nil, false)", r[0], r[1], span, ok)
			}
		}
		b.gen--
		if span, _, _, ok := b.ExtractEditSpan(0, 1); ok || span != nil {
			t.Fatalf("stale font gen ExtractEditSpan = (%v, ok=%v), want (nil, false)", span, ok)
		}
	})

	t.Run("runsAndMultiWidth", func(t *testing.T) {
		s := "first paragraph wrapped\nsecond middle wrapped line\nthird styled tail\nfourth final"
		runs := []Run{
			{End: len("first "), Weight: WeightBold},
			{End: len("first paragraph wrapped\nsecond middle"), Italic: true},
			{End: len("first paragraph wrapped\nsecond middle wrapped line\nthird styled"), Weight: WeightBold},
		}
		b := fs.NewBlocks(s, runs, st, opt)
		start := len("first paragraph wrapped\nsecond ")
		oldEnd := len("first paragraph wrapped\nsecond middle")

		callsBefore := fs.ShapeCalls()
		span, head, tail, ok := b.ExtractEditSpan(start, oldEnd)
		if !ok || span == nil {
			t.Fatalf("ExtractEditSpan failed: span=%v ok=%v", span, ok)
		}
		if fs.ShapeCalls() != callsBefore {
			t.Fatalf("ExtractEditSpan incremented ShapeCalls from %d to %d", callsBefore, fs.ShapeCalls())
		}
		if head != 1 || tail != 2 {
			t.Fatalf("head=%d tail=%d, want (1, 2)", head, tail)
		}
		if !checkSame(t, span) {
			t.Fatal("initial extracted span does not match NewBlocks")
		}

		// Simulate splicing composition (even with internal newline) and rebreaking across widths.
		composed := s[:start] + "nihao\nshijie" + s[oldEnd:]
		compRuns := []Run{
			runs[0],
			{End: start, Italic: true},
			{End: start + len("nihao\nshijie")},
			{End: runs[2].End + len("nihao\nshijie") - (oldEnd - start), Weight: WeightBold},
		}
		b.Update(composed, compRuns, start, oldEnd, start+len("nihao\nshijie"))

		for _, w := range []float32{45, 110, 80} {
			testOpt := LayoutOptions{MaxWidth: w}
			cBefore := fs.ShapeCalls()
			b.SetOptions(testOpt)
			span.SetOptions(testOpt)
			if fs.ShapeCalls() != cBefore {
				t.Fatalf("width %v: SetOptions incremented ShapeCalls from %d to %d", w, cBefore, fs.ShapeCalls())
			}
			if !checkSame(t, span) {
				t.Fatalf("width %v: span does not match NewBlocks", w)
			}
			// Reconstructing committed line count from b's untouched prefix/suffix + span must match fresh committed layout.
			wantCommitted := fs.NewBlocks(s, runs, st, testOpt)
			var headLines, tailLines int
			for i := 0; i < head; i++ {
				p, _, _ := b.Paragraph(i)
				headLines += len(p.Lines)
			}
			for i := b.Paragraphs() - tail; i < b.Paragraphs(); i++ {
				p, _, _ := b.Paragraph(i)
				tailLines += len(p.Lines)
			}
			if gotLines := headLines + span.LineCount() + tailLines; gotLines != wantCommitted.LineCount() {
				t.Fatalf("width %v: reconstructed lines %d != want %d", w, gotLines, wantCommitted.LineCount())
			}
		}
	})

	t.Run("trailingSeparatorsAndEmpty", func(t *testing.T) {
		// Empty text.
		bEmpty := fs.NewBlocks("", nil, st, opt)
		calls := fs.ShapeCalls()
		span, head, tail, ok := bEmpty.ExtractEditSpan(0, 0)
		if !ok || span == nil || head != 0 || tail != 0 || span.Text() != "" {
			t.Fatalf("empty ExtractEditSpan = (%v, %d, %d, %v)", span, head, tail, ok)
		}
		if fs.ShapeCalls() != calls {
			t.Fatalf("empty ExtractEditSpan shaped")
		}

		// Trailing '\n': span is nil at end, prefix owns all paragraphs.
		bLF := fs.NewBlocks("hello\n", nil, st, opt)
		calls = fs.ShapeCalls()
		span, head, tail, ok = bLF.ExtractEditSpan(len("hello\n"), len("hello\n"))
		if !ok || span != nil || head != 1 || tail != 0 {
			t.Fatalf("trailing LF ExtractEditSpan = (%v, %d, %d, %v), want (nil, 1, 0, true)", span, head, tail, ok)
		}
		if fs.ShapeCalls() != calls {
			t.Fatalf("trailing LF ExtractEditSpan shaped")
		}

		// Trailing '\r': preceding paragraph must be included in span so later '\n' preserves prefix boundary.
		bCR := fs.NewBlocks("first\rsecond", nil, st, opt)
		pos := len("first\r")
		span, head, tail, ok = bCR.ExtractEditSpan(pos, pos)
		if !ok || span == nil || head != 0 || tail != 0 || span.Text() != "first\rsecond" {
			t.Fatalf("CR ExtractEditSpan = (%q, %d, %d, %v), want (%q, 0, 0, true)", span.Text(), head, tail, ok, "first\rsecond")
		}
		if !checkSame(t, span) {
			t.Fatal("CR extracted span does not match NewBlocks")
		}
		// Insert '\n' after CR inside bCR without changing head/tail invariants.
		bCR.Update("first\r\nsecond", nil, pos, pos, pos+1)
		bCR.SetOptions(LayoutOptions{MaxWidth: 40})
		span.SetOptions(LayoutOptions{MaxWidth: 40})
		if bCR.Paragraphs()-tail < head {
			t.Fatalf("invalid prefix/suffix bounds after CR+LF join: paras=%d head=%d tail=%d", bCR.Paragraphs(), head, tail)
		}
	})

	t.Run("independentGlyphsOnNoRemap", func(t *testing.T) {
		// 1) All paragraphs covered by a single run (r0 == 0, len(spanRuns) == len(b.runs) -> remap == false).
		s := "alpha\nbeta"
		runs := []Run{{End: len(s), Italic: true}}
		b := fs.NewBlocks(s, runs, st, opt)
		span, head, tail, ok := b.ExtractEditSpan(len("alpha\n"), len(s))
		if !ok || span == nil || head != 1 || tail != 0 {
			t.Fatalf("ExtractEditSpan = (%v, %d, %d, %v), want (non-nil, 1, 0, true)", span, head, tail, ok)
		}
		// Edit paragraph 0 and prepend a run so paragraph 1 in b keeps clipped runs and hits remapRuns.
		nextRuns := []Run{{End: 2, Weight: WeightBold}, {End: 2 + len(s), Italic: true}}
		b.Update("XX"+s, nextRuns, 0, 0, 2)
		if !checkSame(t, b) {
			t.Fatal("updated b mismatch")
		}
		if !checkSame(t, span) {
			t.Fatal("span Glyph.Run mutated when original Blocks hit remapRuns")
		}

		// 2) Plain text (runs == nil -> remap == false): extract the tail paragraph that keeps
		// the implicit base style when original Blocks adds a run strictly before it, hitting remapRuns.
		bPlain := fs.NewBlocks(s, nil, st, opt)
		spanPlain, _, _, ok := bPlain.ExtractEditSpan(len("alpha\n"), len(s))
		if !ok || spanPlain == nil {
			t.Fatal("plain ExtractEditSpan failed")
		}
		reshapedBefore, _ := bPlain.Counts()
		bPlain.Update(s, []Run{{End: len("alpha"), Weight: WeightBold}}, 0, 0, 0)
		if reshapedAfter, _ := bPlain.Counts(); reshapedAfter != reshapedBefore+1 {
			t.Fatalf("expected only prefix paragraph reshaped (tail remapped in place): reshaped %d->%d", reshapedBefore, reshapedAfter)
		}
		if !checkSame(t, bPlain) {
			t.Fatal("updated bPlain mismatch")
		}
		if !checkSame(t, spanPlain) {
			t.Fatal("plain span Glyph.Run mutated when original Blocks hit remapRuns")
		}
	})
}

func TestBlocksClone(t *testing.T) {
	var nilBlocks *Blocks
	if nilBlocks.Clone() != nil {
		t.Fatal("(*Blocks)(nil).Clone() != nil")
	}

	fs := newGoFS(t)
	st := Style{Size: 16}
	opt := LayoutOptions{MaxWidth: 200}

	t.Run("zeroShapeAndBidirectionalIsolation", func(t *testing.T) {
		s := "alpha\nbeta\ngamma"
		runs := []Run{{End: len(s), Italic: true}}
		orig := fs.NewBlocks(s, runs, st, opt)
		calls := fs.ShapeCalls()

		cp := orig.Clone()
		if fs.ShapeCalls() != calls {
			t.Fatalf("Clone shaped paragraphs: calls %d -> %d", calls, fs.ShapeCalls())
		}
		if reshaped, rebroken := cp.Counts(); reshaped != 0 || rebroken != 0 {
			t.Fatalf("Clone counts = (%d, %d), want (0, 0)", reshaped, rebroken)
		}
		if cp.runBuf != nil {
			t.Fatalf("Clone runBuf != nil")
		}
		for i := range orig.paras {
			if !orig.paras[i].sharedP || !cp.paras[i].sharedP {
				t.Fatalf("para %d sharedP: orig=%v cp=%v, want both true", i, orig.paras[i].sharedP, cp.paras[i].sharedP)
			}
		}
		if !checkSame(t, cp) {
			t.Fatal("initial clone mismatch")
		}

		// Mutate clone with prepended run so untouched paragraphs hit remapRuns COW.
		cpRuns := []Run{{End: 2, Weight: WeightBold}, {End: 2 + len(s), Italic: true}}
		cp.Update("XX"+s, cpRuns, 0, 0, 2)
		if !checkSame(t, cp) {
			t.Fatal("updated clone mismatch")
		}
		if !checkSame(t, orig) {
			t.Fatal("original mutated by clone Update")
		}
		if orig.Text() != s {
			t.Fatalf("orig.Text() = %q, want %q", orig.Text(), s)
		}

		// Clone again and mutate original so original hits remapRuns COW without affecting cp2.
		cp2 := orig.Clone()
		origRuns := []Run{{End: 3, Weight: WeightBold}, {End: 3 + len(s), Italic: true}}
		orig.Update("YYY"+s, origRuns, 0, 0, 3)
		if !checkSame(t, orig) {
			t.Fatal("updated original mismatch")
		}
		if !checkSame(t, cp2) {
			t.Fatal("cp2 mutated by original Update")
		}
		if cp2.Text() != s {
			t.Fatalf("cp2.Text() = %q, want %q", cp2.Text(), s)
		}

		// Rebreaking clone must leave original options and line counts intact.
		cp2.SetOptions(LayoutOptions{MaxWidth: 40, BreakWords: true})
		if !checkSame(t, cp2) {
			t.Fatal("rebroken cp2 mismatch")
		}
		if !checkSame(t, orig) {
			t.Fatal("orig affected by cp2.SetOptions")
		}
	})

	t.Run("plainMultiLinePreeditRoundTrip", func(t *testing.T) {
		var sb strings.Builder
		for range 50 {
			sb.WriteString("line content here\n")
		}
		base := sb.String()
		orig := fs.NewBlocks(base, nil, st, opt)
		cp := orig.Clone()

		insertAt := len("line content here\n")
		composed := base[:insertAt] + "nihao" + base[insertAt:]
		cp.Update(composed, nil, insertAt, insertAt, insertAt+len("nihao"))
		reshaped, rebroken := cp.Counts()
		if reshaped != 1 || rebroken != 1 {
			t.Fatalf("single-paragraph preedit update counts = (%d, %d), want (1, 1)", reshaped, rebroken)
		}
		if !checkSame(t, cp) {
			t.Fatal("composed clone mismatch")
		}
		if !checkSame(t, orig) {
			t.Fatal("original corrupted by preedit clone update")
		}
	})
}

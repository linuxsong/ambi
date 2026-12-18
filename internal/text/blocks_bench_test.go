package text

import (
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf8"
)

// asciiDocument returns lines of English sentences, a fifth of them blank,
// until it holds size bytes (ADR-094 §6.2).
func asciiDocument(seed uint64, size int) string {
	r := rand.New(rand.NewPCG(seed, 0x74657874))
	var b strings.Builder
	for i := 0; b.Len() < size; i++ {
		if i > 0 {
			b.WriteByte('\n')
		}
		if r.IntN(5) == 0 {
			continue
		}
		for s := range 1 + r.IntN(3) {
			if s > 0 {
				b.WriteByte(' ')
			}
			english(r, &b)
		}
	}
	return b.String()
}

// longParagraph returns size bytes of the 1b document as one paragraph,
// its line breaks made spaces.
func longParagraph(size int) string {
	s := strings.ReplaceAll(newDocument(1, 5000), "\n", " ")
	for !utf8.RuneStart(s[size]) {
		size--
	}
	return s[:size]
}

// BenchmarkBlocks lays out the documents of ADR-094 §6.2 and updates them
// after one-character edits, a paragraph split and a width change. Each
// document has a control: the whole text laid out from scratch, as a
// LayoutRuns miss does after the same edit.
func BenchmarkBlocks(b *testing.B) {
	fs, err := NewFontSystem(Options{System: true, Languages: []string{"zh-Hans"}})
	if err != nil {
		b.Fatal(err)
	}
	st := Style{Size: 26, Scale: 2}
	opt := LayoutOptions{MaxWidth: 1600}
	for _, doc := range []struct{ name, s string }{
		{"1b", newDocument(1, 5000)},
		{"mixed1MiB", newDocument(1, 8107)},
		{"ascii1MiB", asciiDocument(1, 1<<20)},
		{"paragraph256KiB", longParagraph(256 << 10)},
	} {
		s := doc.s
		// The middle edit goes into the paragraph holding the middle byte.
		mid := len(s) / 2
		for s[mid] == '\n' || !utf8.RuneStart(s[mid]) {
			mid++
		}
		b.Run(doc.name+"/build", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				fs.NewBlocks(s, nil, st, opt)
			}
		})
		blk := fs.NewBlocks(s, nil, st, opt)
		// edit inserts ins at i and deletes it again, in turns.
		edit := func(name string, i int, ins string) {
			b.Run(doc.name+"/"+name, func(b *testing.B) {
				edited := s[:i] + ins + s[i:]
				shaped, n := blk.reshaped, 0
				b.ReportAllocs()
				for b.Loop() {
					if n%2 == 0 {
						blk.Update(edited, nil, i, i, i+len(ins))
					} else {
						blk.Update(s, nil, i, i+len(ins), i)
					}
					n++
				}
				b.ReportMetric(float64(blk.reshaped-shaped)/float64(n), "shaped/op")
				if n%2 == 1 {
					blk.Update(s, nil, i, i+len(ins), i)
				}
			})
		}
		edit("start", 0, "x")
		edit("middle", mid, "x")
		edit("end", len(s), "x")
		edit("separator", mid, "\n")
		b.Run(doc.name+"/width", func(b *testing.B) {
			shaped, broken, n := blk.reshaped, blk.rebroken, 0
			b.ReportAllocs()
			for b.Loop() {
				o := opt
				if n%2 == 0 {
					o.MaxWidth -= 40
				}
				blk.SetOptions(o)
				n++
			}
			b.ReportMetric(float64(blk.rebroken-broken)/float64(n), "broken/op")
			blk.SetOptions(opt)
			if blk.reshaped != shaped {
				b.Fatalf("width changes shaped %d paragraphs, want 0", blk.reshaped-shaped)
			}
		})
		// Queries spread over the text: carets and hit tests at 64 places,
		// and every line, as painting and scrolling read them.
		b.Run(doc.name+"/caret", func(b *testing.B) {
			var at [64]int
			for q := range at {
				i := q * len(s) / len(at)
				for !utf8.RuneStart(s[i]) {
					i++
				}
				at[q] = i
			}
			b.ReportAllocs()
			for b.Loop() {
				for q := range at {
					blk.Caret(at[q], AffinityStrong, nil)
				}
			}
		})
		b.Run(doc.name+"/hit", func(b *testing.B) {
			h := blk.Height()
			b.ReportAllocs()
			for b.Loop() {
				for q := range 64 {
					blk.LineAtY(float32(q) * h / 64)
				}
			}
		})
		b.Run(doc.name+"/lines", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var y float32
				for l := range blk.Lines(0, len(s)) {
					y = l.Top
				}
				_ = y
			}
		})
		b.Run(doc.name+"/whole", func(b *testing.B) {
			edited := s[:mid] + "x" + s[mid:]
			st, opt := st.normalize(), blocksOptions(opt)
			n := 0
			b.ReportAllocs()
			for b.Loop() {
				t := s
				if n%2 == 0 {
					t = edited
				}
				n++
				// Bypass both caches, as a miss does.
				fs.mu.Lock()
				fs.layoutShaped(fs.shape(t, nil, st), st, opt)
				fs.mu.Unlock()
			}
		})
	}
}

// TestBlocksUpdateAllocs checks that a one-character edit allocates as
// much in a long document as in a short one, and within the 1000
// allocations of ADR-094 §6.1.
func TestBlocksUpdateAllocs(t *testing.T) {
	fs := newGoFS(t)
	const para = "The caret moves after each edit, and the layout wraps every line of the paragraph again."
	var allocs []float64
	for _, n := range []int{10, 2000} {
		s := strings.Repeat(para+"\n", n)
		i := n/2*len(para+"\n") + 4
		edited := s[:i] + "x" + s[i:]
		b := fs.NewBlocks(s, nil, Style{Size: 15}, LayoutOptions{MaxWidth: 200})
		odd := false
		step := func() {
			if odd = !odd; odd {
				b.Update(edited, nil, i, i, i+1)
			} else {
				b.Update(s, nil, i, i+1, i)
			}
		}
		step()
		step()
		allocs = append(allocs, testing.AllocsPerRun(20, step))
	}
	if allocs[0] > 1000 || allocs[1] > allocs[0] {
		t.Errorf("an edit allocated %v times in a document of 10 paragraphs and %v in one of 2000; want the same, at most 1000",
			allocs[0], allocs[1])
	}
}

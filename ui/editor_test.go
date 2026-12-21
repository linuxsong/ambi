package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

var orColor = RGB(0xc0102a)

// orDecorations colors every "OR".
func orDecorations(s string) []Decoration {
	var ds []Decoration
	for i := 0; i+2 <= len(s); i++ {
		if s[i:i+2] == "OR" {
			ds = append(ds, Decorate(i, i+2).TextColor(orColor))
			i++
		}
	}
	return ds
}

// glyphsColored counts the presented glyphs drawn in color c.
func glyphsColored(h *Headless, c Color) int {
	n := 0
	h.do(func() {
		want := toSceneColor(c, 1)
		for _, g := range h.w.presented.scene.Glyphs {
			if g.Color == want {
				n++
			}
		}
	})
	return n
}

// quadsColored counts the presented quads filled with color c.
func quadsColored(h *Headless, c Color) int {
	n := 0
	h.do(func() {
		want := toSceneColor(c, 1)
		for _, q := range h.w.presented.scene.Quads {
			if q.Fill == want {
				n++
			}
		}
	})
	return n
}

func TestEditorDecorations(t *testing.T) {
	q := "a OR b"
	bad := false
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Editor("q", q).OnChange(func(_ *Cx, s string) { q = s }).Width(300).Decorations(func(s string) []Decoration {
			if bad {
				return []Decoration{Decorate(0, 3).TextColor(orColor), Decorate(5, 99).TextColor(orColor), Decorate(4, 2).TextColor(orColor)}
			}
			return orDecorations(s)
		}))
	})
	h := headless(t, v)
	if n := glyphsColored(h, orColor); n != 2 {
		t.Fatalf("decorated glyphs = %d, want 2", n)
	}
	if n := h.Find("q"); n.Role != "textfield" || n.Value != q {
		t.Fatalf("semantics %+v", n)
	}

	// A composition shifts the decorations after it and is drawn plain;
	// one inside a decoration splits it.
	h.Focus("q")
	h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(0, false); h.w.markDirty() })
	h.do(func() { h.w.preeditInput("OR", 2) })
	if n := glyphsColored(h, orColor); n != 2 {
		t.Fatalf("decorated glyphs with a composition before them = %d, want 2", n)
	}
	h.do(func() { h.w.preeditInput("", 0); h.w.fieldEdit(h.w.focusedNode()).move(3, false); h.w.markDirty() })
	h.do(func() { h.w.preeditInput("zz", 2) })
	if n := glyphsColored(h, orColor); n != 2 {
		t.Fatalf("decorated glyphs around a composition inside the decoration = %d, want 2", n)
	}
	h.do(func() { h.w.preeditInput("", 0) })

	// Invalid decorations are dropped (the valid one stays) and reported once.
	h.do(func() { bad = true; h.w.invalidate(v) })
	h.do(func() { h.w.invalidate(v) })
	if n := glyphsColored(h, orColor); n != 3 {
		t.Fatalf("decorated glyphs with invalid decorations = %d, want 3", n)
	}
	errs := h.Errors()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "decoration [5, 99) is out of range") {
		t.Fatalf("errors %v", errs)
	}
}

func TestEditorDecorationRunBoundary(t *testing.T) {
	fs := testFonts(t)
	for _, count := range []int{65535, 65536, 65537} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			// One run per letter, with a trailing '!' in the base style.
			// The separator introduces an extra plain run until deletion.
			mid := count / 2
			joined := strings.Repeat("x", count) + "!"
			split := joined[:mid] + "\n" + joined[mid:]
			ed := &editState{text: split, caret: mid, anchor: mid}
			var cache areaLayoutCache
			check := func(paragraphs, wantRuns int) {
				t.Helper()
				ds := make([]Decoration, 0, count)
				for i, r := range ed.text {
					if r == 'x' {
						ds = append(ds, Decorate(i, i+1).TextColor(RGB(uint32(len(ds)))))
					}
				}
				runs, styles := cache.resolveCommittedRuns(decorationSegments(ds))
				cache.ensureCommitted(fs, fs.Generation(), ed, ed.text, runs, styles, text.Style{Size: 16}, text.LayoutOptions{})
				if cache.blocks.Paragraphs() != paragraphs || len(styles) != wantRuns {
					t.Fatalf("got %d paragraphs, %d runs, want %d, %d", cache.blocks.Paragraphs(), len(styles), paragraphs, wantRuns)
				}
				p, _, _ := cache.blocks.Paragraph(paragraphs - 1)
				gs := p.Lines[0].Glyphs
				last, base := gs[len(gs)-2].Run, gs[len(gs)-1].Run
				if last != wantRuns-1 || base != wantRuns || !styles[last].hasColor || styles[last].color != RGB(uint32(count-1)) {
					t.Fatalf("last decorated run %d, base %d, want %d, %d and the last letter's color", last, base, wantRuns-1, wantRuns)
				}
			}
			check(2, count+1)
			ed.record(editDeleting)
			ed.deleteForward()
			ed.finishEdit()
			check(1, count)
			if !ed.restore(&ed.undo, &ed.redo) || ed.text != split {
				t.Fatal("undo did not restore the separator")
			}
			check(2, count+1)
		})
	}
}

// Overlapping decorations: each property comes from the last decoration
// that sets it.
func TestEditorOverlappingDecorations(t *testing.T) {
	q := "abcdef"
	red, blue := RGB(0xd01010), RGB(0x1030d0)
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Editor("q", q).OnChange(func(_ *Cx, s string) { q = s }).Width(300).Decorations(func(string) []Decoration {
			return []Decoration{Decorate(1, 2).TextColor(blue), Decorate(0, 6).TextColor(red), Decorate(2, 4).TextColor(blue).Underline()}
		}))
	})
	h := headless(t, v)
	if r, b := glyphsColored(h, red), glyphsColored(h, blue); r != 4 || b != 2 {
		t.Fatalf("red glyphs %d, blue glyphs %d; want 4 and 2", r, b)
	}
	if n := quadsColored(h, blue); n != 1 {
		t.Fatalf("blue quads %d, want one underline", n)
	}
}

func TestDecorationSegments(t *testing.T) {
	red, blue := RGB(0xd01010), RGB(0x1030d0)
	seg := func(s, e int) Decoration { return Decorate(s, e) }
	for _, c := range []struct {
		name     string
		in, want []Decoration
	}{
		{"none", nil, nil},
		{"sorted with gaps",
			[]Decoration{seg(0, 2).TextColor(red), seg(5, 6).Bold()},
			[]Decoration{seg(0, 2).TextColor(red), seg(5, 6).Bold()}},
		{"unsorted",
			[]Decoration{seg(5, 6).Bold(), seg(0, 2).TextColor(red)},
			[]Decoration{seg(0, 2).TextColor(red), seg(5, 6).Bold()}},
		{"nested, later wins",
			[]Decoration{seg(0, 10).TextColor(red).Bold(), seg(3, 5).TextColor(blue).Italic()},
			[]Decoration{seg(0, 3).TextColor(red).Bold(), seg(3, 5).TextColor(blue).Bold().Italic(), seg(5, 10).TextColor(red).Bold()}},
		{"nested, earlier loses",
			[]Decoration{seg(3, 5).TextColor(blue).Underline(), seg(0, 10).TextColor(red)},
			[]Decoration{seg(0, 3).TextColor(red), seg(3, 5).TextColor(red).Underline(), seg(5, 10).TextColor(red)}},
		{"crossing",
			[]Decoration{seg(0, 4).Italic(), seg(2, 6).Strikethrough()},
			[]Decoration{seg(0, 2).Italic(), seg(2, 4).Italic().Strikethrough(), seg(4, 6).Strikethrough()}},
	} {
		if got := decorationSegments(c.in); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

// A Ref on an Editor names and focuses it (D054).
func TestEditorRef(t *testing.T) {
	var ed Ref
	q := ""
	v := newView(func(cx *Cx) Element {
		return Div().ID("app").Column().
			Child(Editor("q", q).OnChange(func(_ *Cx, s string) { q = s }).Ref(&ed)).
			Child(Button("go", "Go").OnClick(func(cx *Cx) { ed.Focus(cx) }))
	})
	h := headless(t, v)
	if ed.ID() != "app/q" {
		t.Fatalf("ID %q", ed.ID())
	}
	if err := h.Click("app/go"); err != nil {
		t.Fatal(err)
	}
	if f := h.Focused(); f != "app/q" {
		t.Fatalf("focus %q", f)
	}
	noErrors(t, h)
}

func TestValidDecorations(t *testing.T) {
	text := "aé b" // é is the bytes [1, 3)
	in := []Decoration{Decorate(1, 1), Decorate(1, 2), Decorate(-1, 1), Decorate(3, 2), Decorate(4, 6), Decorate(0, 3), Decorate(3, 5)}
	got, bad := validDecorations(text, in)
	if want := []Decoration{Decorate(0, 3), Decorate(3, 5)}; !slices.Equal(got, want) {
		t.Fatalf("valid %+v, want %+v", got, want)
	}
	if bad != "decoration [1, 2) splits a character" {
		t.Fatalf("reported %q", bad)
	}
}

// wordCompleter completes the letters before the caret from words.
func wordCompleter(words ...string) func(cx *Cx, r *CompletionRequest) {
	return func(cx *Cx, r *CompletionRequest) {
		i := r.Caret
		for i > 0 && r.Text[i-1] >= 'A' && r.Text[i-1] <= 'z' {
			i--
		}
		prefix := strings.ToUpper(r.Text[i:r.Caret])
		if prefix == "" && r.Trigger != TriggerExplicit {
			return
		}
		var items []Completion
		for _, w := range words {
			if strings.HasPrefix(w, prefix) {
				it := Completion{Label: w, Detail: "keyword", From: i, To: r.Caret}
				if w == "AND" {
					it.Insert, it.Retrigger = "AND ", true
				}
				items = append(items, it)
			}
		}
		r.Show(items)
	}
}

func rowsOf(h *Headless, id string) []string {
	n := h.Find(id + "/completions")
	if n == nil {
		return nil
	}
	var labels []string
	for _, c := range n.Children {
		if c.Role == "row" {
			labels = append(labels, c.Label)
		}
	}
	return labels
}

func TestEditorCompletion(t *testing.T) {
	q, other, submitted := "", "", ""
	v := newView(func(cx *Cx) Element {
		return Div().Column().Gap(8).Padding(10).
			Child(TextField("other", other).OnChange(func(_ *Cx, s string) { other = s }).Width(300)). // above: the list opens below the editor
			Child(Editor("q", q).OnChange(func(_ *Cx, s string) { q = s }).Width(300).SubmitOnEnter().OnSubmit(func(*Cx) { submitted = q }).
				Complete(wordCompleter("AND", "AS", "ASC", "AVG")))
	})
	h := headless(t, v)
	h.Click("q")
	if rows := rowsOf(h, "q"); rows != nil {
		t.Fatalf("list open on focus without a prefix: %v", rows)
	}
	h.Type("a")
	if rows := rowsOf(h, "q"); strings.Join(rows, ",") != "AND,AS,ASC,AVG" {
		t.Fatalf("rows %v", rows)
	}
	if n := h.Find("q/completions"); n.Role != "list" || n.Children[0].Selected {
		t.Fatalf("list %+v: want role list and nothing selected", n)
	}
	h.Press("down")
	if !h.Find("q/completions/0").Selected {
		t.Fatal("down did not select the first row")
	}
	h.Press("enter")
	if _, caret, _ := h.FieldText("q"); q != "AND " || caret != len(q) {
		t.Fatalf("after accept: %q caret %d", q, caret)
	}
	// Retrigger asked again: all words for an empty prefix.
	if rows := rowsOf(h, "q"); len(rows) != 4 {
		t.Fatalf("retrigger rows %v", rows)
	}
	h.Press("escape")
	if rowsOf(h, "q") != nil || h.Focused() != "q" {
		t.Fatalf("escape: rows %v focus %q", rowsOf(h, "q"), h.Focused())
	}
	// Enter with the list open and nothing selected submits and closes it.
	h.Type("a")
	h.Press("enter")
	if submitted != "AND a" || rowsOf(h, "q") != nil {
		t.Fatalf("submit: %q, rows %v", submitted, rowsOf(h, "q"))
	}
	// Deleting asks again; moving the caret closes.
	h.Type("v")
	h.Press("backspace")
	if rows := rowsOf(h, "q"); len(rows) != 4 {
		t.Fatalf("after backspace: %v", rows)
	}
	h.Press("left")
	if rowsOf(h, "q") != nil {
		t.Fatal("caret move did not close the list")
	}
	// Clicking an item accepts it and keeps focus.
	h.Press("right")
	h.Type("v")
	if err := h.Click("q/completions/0"); err != nil {
		t.Fatal(err)
	}
	if q != "AND AVG" || h.Focused() != "q" || rowsOf(h, "q") != nil {
		t.Fatalf("click accept: %q focus %q", q, h.Focused())
	}
	// Ctrl-Space asks explicitly; leaving the editor closes the list.
	h.Type(" ")
	if rowsOf(h, "q") != nil {
		t.Fatal("list open without a prefix")
	}
	h.Press("ctrl-space")
	if rows := rowsOf(h, "q"); len(rows) != 4 {
		t.Fatalf("explicit rows %v", rows)
	}
	h.Click("other")
	if rowsOf(h, "q") != nil {
		t.Fatal("blur did not close the list")
	}
	// Shift-Enter inserts a newline.
	h.Click("q")
	h.Press("shift-enter")
	if !strings.HasSuffix(q, "\n") {
		t.Fatalf("shift-enter: %q", q)
	}
	noErrors(t, h)
}

// findText reports whether the semantic subtree n has a node labeled s.
func findText(n *SemNode, s string) bool {
	if n == nil {
		return false
	}
	if n.Label == s {
		return true
	}
	for _, c := range n.Children {
		if findText(c, s) {
			return true
		}
	}
	return false
}

// Matched parts of default rows are drawn in the accent color (only
// semibold on the selected row); invalid ranges are dropped and reported,
// keeping the item.
func TestEditorCompletionMatches(t *testing.T) {
	q := ""
	bad := false
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Editor("q", q).OnChange(func(_ *Cx, s string) { q = s }).Width(300).Complete(func(cx *Cx, r *CompletionRequest) {
			items := []Completion{{Label: "GROUP BY", To: r.Caret}, {Label: "ORDER BY", To: r.Caret}}
			if bad {
				items[1].Matched = []TextRange{{0, 99}}
				r.Show(items)
				return
			}
			r.Show(FilterCompletions(r.Text[:r.Caret], items))
		}))
	})
	h := headless(t, v)
	h.Click("q")
	h.Type("gr")
	if rows := rowsOf(h, "q"); strings.Join(rows, ",") != "GROUP BY" {
		t.Fatalf("rows %v", rows)
	}
	accent := h.app.theme.Accent
	if n := glyphsColored(h, accent); n != 2 {
		t.Fatalf("matched glyphs = %d, want 2", n)
	}
	h.Press("down")
	if n := glyphsColored(h, accent); n != 0 {
		t.Fatalf("accent glyphs on the selected row = %d, want 0", n)
	}
	h.do(func() { bad = true })
	h.Press("ctrl-space")
	if rows := rowsOf(h, "q"); strings.Join(rows, ",") != "GROUP BY,ORDER BY" {
		t.Fatalf("rows with an invalid range %v", rows)
	}
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), `item "ORDER BY" has a matched range`) {
		t.Fatalf("errors %v", errs)
	}
}

// CompletionRow replaces the rows' content; the editor keeps selection,
// scrolling (rows taller than the default) and accepting.
func TestEditorCompletionRow(t *testing.T) {
	q := ""
	selected := map[string]bool{}
	var words []Completion
	for i := 0; i < 12; i++ {
		words = append(words, Completion{Label: fmt.Sprintf("w%02d", i)})
	}
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Editor("q", q).OnChange(func(_ *Cx, s string) { q = s }).Width(300).
			Complete(func(cx *Cx, r *CompletionRequest) {
				items := slices.Clone(words)
				for i := range items {
					items[i].To = r.Caret
				}
				r.Show(FilterCompletions(r.Text[:r.Caret], items))
			}).
			CompletionRow(func(cx *Cx, it Completion, sel bool) Element {
				selected[it.Label] = sel
				spans := MatchedSpans(it.Label, it.Matched, func(s TextSpan) TextSpan { return s.Underline() })
				return Div().Column().Height(40).Child(Rich(spans...)).Child(Text("custom " + it.Label))
			}))
	})
	h := headless(t, v)
	h.Click("q")
	if rows := rowsOf(h, "q"); len(rows) != 12 {
		t.Fatalf("rows %v", rows)
	}
	row := h.Find("q/completions/0")
	if row.Role != "row" || row.Label != "w00" || !findText(row, "custom w00") || row.Bounds[3] < 40 {
		t.Fatalf("custom row %+v", row)
	}
	for i := 0; i < 10; i++ {
		h.Press("down")
	}
	if !selected["w09"] || selected["w08"] {
		t.Fatalf("selected %v", selected)
	}
	lb, rb := h.Find("q/completions").Bounds, h.Find("q/completions/9").Bounds
	if rb[1] < lb[1] || rb[1]+rb[3] > lb[1]+lb[3]+0.5 {
		t.Fatalf("selected row %v outside the list %v", rb, lb)
	}
	h.Press("enter")
	if q != "w09" {
		t.Fatalf("accepted %q", q)
	}
	for range 3 {
		h.Press("backspace")
	}
	h.Type("w1")
	if rows := rowsOf(h, "q"); strings.Join(rows, ",") != "w10,w11" {
		t.Fatalf("rows for w1: %v", rows)
	}
	if err := h.Click("q/completions/0"); err != nil {
		t.Fatal(err)
	}
	if q != "w10" || h.Focused() != "q" {
		t.Fatalf("click accept: %q focus %q", q, h.Focused())
	}
	noErrors(t, h)
}

func TestEditorEmptyCompletion(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		async, goFirst, emptyResult bool
	}{
		{"show-then-go", true, false, false},
		{"go-then-show", true, true, false},
		{"show-only", false, false, false},
		{"empty-result", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			remote := func(ctx context.Context) []Completion {
				select {
				case <-ctx.Done():
					return nil
				case <-release:
					if tc.emptyResult {
						return nil
					}
					return []Completion{{Label: "remote"}}
				}
			}
			var seq uint64
			var hidden bool
			h := headless(t, newView(func(*Cx) Element {
				return Editor("q", "a").Complete(func(_ *Cx, r *CompletionRequest) {
					if r.Trigger == TriggerFocus {
						r.Show([]Completion{{Label: "local"}})
						return
					}
					seq = r.key.seq
					if tc.goFirst {
						r.Go(remote)
					}
					r.Show(nil)
					c := &r.w.states[r.key.id].edit.cmp
					hidden = !c.open && len(c.items) == 0 && c.seq == seq
					if tc.async && !tc.goFirst {
						r.Go(remote)
					}
				})
			}))
			h.Focus("q")
			if rows := rowsOf(h, "q"); !slices.Equal(rows, []string{"local"}) {
				t.Fatalf("initial rows %v", rows)
			}
			must(t, h.Press("ctrl-space"))
			var c completionState
			h.do(func() { c = h.w.states["q"].edit.cmp })
			close(release)
			if !hidden || c.open || c.pending != tc.async || (c.seq == seq) != tc.async {
				t.Fatalf("after provider: hidden %v, state %+v, request %d", hidden, c, seq)
			}
			h.Settle()
			h.do(func() { c = h.w.states["q"].edit.cmp })
			want := tc.async && !tc.emptyResult
			if c.pending || c.open != want || (c.seq == seq) != want || want && (len(c.items) != 1 || c.items[0].Label != "remote") {
				t.Fatalf("settled: %+v, request %d", c, seq)
			}
			noErrors(t, h)
		})
	}
}

func TestEditorAsyncCompletion(t *testing.T) {
	q := ""
	var done atomic.Int32
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Editor("q", q).OnChange(func(_ *Cx, s string) { q = s }).Width(300).SubmitOnEnter().
			Complete(func(cx *Cx, r *CompletionRequest) {
				r.Go(func(ctx context.Context) []Completion {
					select {
					case <-ctx.Done():
						return nil
					case <-time.After(30 * time.Millisecond):
					}
					done.Add(1)
					return []Completion{{Label: "v:" + r.Text, From: 0, To: r.Caret}}
				})
			}))
	})
	h := headless(t, v)
	h.Click("q")
	h.Type("a")
	h.Type("b")
	h.Type("c")
	h.Settle()
	if rows := rowsOf(h, "q"); len(rows) != 1 || rows[0] != "v:abc" {
		t.Fatalf("rows %v", rows)
	}
	if n := done.Load(); n != 1 {
		t.Fatalf("%d requests finished, want only the last", n)
	}
	// The previous list stays visible while the next answer is pending,
	// but cannot be accepted: Enter submits and nothing reopens.
	h.Type("d")
	if rows := rowsOf(h, "q"); len(rows) != 1 || rows[0] != "v:abc" {
		t.Fatalf("pending rows %v", rows)
	}
	h.Press("down")
	h.Press("enter")
	h.Settle()
	if q != "abcd" || rowsOf(h, "q") != nil {
		t.Fatalf("after submit while pending: %q rows %v", q, rowsOf(h, "q"))
	}
	noErrors(t, h)
}

func TestEditorKeysAndGrowth(t *testing.T) {
	q := ""
	history := 0
	v := newView(func(cx *Cx) Element {
		return Div().Column().Padding(10).Child(Editor("q", q).OnChange(func(_ *Cx, s string) { q = s }).Width(300).MaxRows(3).
			OnKeyDown(func(cx *Cx, e KeyEvent) bool {
				start, _, ok := cx.EditorSelection("q")
				if e.Key == "up" && e.Mods == 0 && ok && !strings.Contains(q[:start], "\n") {
					history++
					return true
				}
				return false
			}))
	})
	h := headless(t, v)
	height := func() float32 { return h.Find("q").Bounds[3] }
	one := height()
	h.Click("q")
	h.Type("one")
	h.Press("enter")
	h.Type("two")
	if height() <= one {
		t.Fatalf("height %v did not grow from %v", height(), one)
	}
	h.Press("enter")
	h.Type("three")
	three := height()
	h.Press("enter")
	h.Type("four")
	if height() != three {
		t.Fatalf("height %v grew past MaxRows (%v)", height(), three)
	}
	// Up moves between lines until the first line, where OnKeyDown takes it.
	for i := 0; i < 3; i++ {
		h.Press("up")
	}
	if history != 0 {
		t.Fatalf("history browsed from a lower line")
	}
	h.Press("up")
	if history != 1 {
		t.Fatalf("history = %d", history)
	}
	// Word-wise movement and deletion.
	q = "alpha beta"
	h.do(func() { h.w.invalidate(v) })
	h.Click("q")
	h.Press("end")
	word := "ctrl"
	if wordMod() == ModAlt {
		word = "alt"
	}
	h.Press(word + "-backspace")
	if q != "alpha " {
		t.Fatalf("word delete: %q", q)
	}
	h.Press(word + "-left")
	if _, caret, _ := h.FieldText("q"); caret != 0 {
		t.Fatalf("word left: caret %d", caret)
	}
	h.Press(word + "-right")
	if _, caret, _ := h.FieldText("q"); caret != len("alpha") {
		t.Fatalf("word right: caret %d", caret)
	}
}

// fakeWindow is a platform window stub that commits compositions on blur,
// like macOS.
type fakeWindow struct {
	inputs   []*platform.TextInput
	captures []bool
	cursors  []platform.Cursor
}

func (f *fakeWindow) Target() platform.SurfaceTarget         { return platform.SurfaceTarget{} }
func (f *fakeWindow) Size() (w, h, s float32)                { return 400, 300, 1 }
func (f *fakeWindow) SetTitle(string)                        {}
func (f *fakeWindow) RequestFrame()                          {}
func (f *fakeWindow) SetCursor(c platform.Cursor)            { f.cursors = append(f.cursors, c) }
func (f *fakeWindow) SetTextInput(ti *platform.TextInput)    { f.inputs = append(f.inputs, ti) }
func (f *fakeWindow) CommitsCompositionOnBlur() bool         { return true }
func (f *fakeWindow) SetKeyCapture(on bool)                  { f.captures = append(f.captures, on) }
func (f *fakeWindow) PublishesAccessibility() bool           { return true }
func (f *fakeWindow) SetAccessibility(*platform.AXNode)      {}
func (f *fakeWindow) SyncHosts([]platform.HostSpec)          {}
func (f *fakeWindow) HostCommand(string, any) error          { return platform.ErrUnsupported }
func (f *fakeWindow) HostSnapshot(string) platform.HostImage { return platform.HostImage{} }
func (f *fakeWindow) Activate()                              {}
func (f *fakeWindow) Minimize()                              {}
func (f *fakeWindow) ToggleMaximize()                        {}
func (f *fakeWindow) Hide()                                  {}
func (f *fakeWindow) Close()                                 {}

func (f *fakeWindow) last() *platform.TextInput {
	if len(f.inputs) == 0 {
		return nil
	}
	return f.inputs[len(f.inputs)-1]
}

func TestEditorIMEQueriesAndBlurCommit(t *testing.T) {
	q, field := "ab", "x"
	v := newView(func(cx *Cx) Element {
		return Div().Column().Gap(8).Padding(10).
			Child(Editor("q", q).OnChange(func(_ *Cx, s string) { q = s }).Width(300).Decorations(orDecorations)).
			Child(TextField("f", field).OnChange(func(_ *Cx, s string) { field = s }).Width(300))
	})
	h := headless(t, v)
	fw := &fakeWindow{}
	h.do(func() { h.w.plat = fw })
	h.Click("q")
	if ti := fw.last(); ti == nil || ti.ID != "q" {
		t.Fatalf("editor text input %+v", ti)
	}
	h.Type("c")
	if q != "abc" {
		t.Fatalf("typing: %q", q)
	}
	var st platform.TextState
	var ok bool
	h.do(func() { st, ok = h.w.imeState() })
	if !ok || st.Text != "abc" || st.SelStart != 3 || st.MarkStart != -1 {
		t.Fatalf("state %+v %v", st, ok)
	}
	h.do(func() { h.w.preeditInput("你好", len("你")) })
	h.do(func() { st, ok = h.w.imeState() })
	if st.Text != "abc你好" || st.MarkStart != 3 || st.MarkEnd != len(st.Text) || st.SelStart != 3+len("你") {
		t.Fatalf("composing state %+v", st)
	}
	var x0, x1, y, rh float32
	h.do(func() {
		x0, y, _, rh, _ = h.w.imeRect(3, 3)
		x1, _, _, _, _ = h.w.imeRect(st.MarkEnd, st.MarkEnd)
	})
	b := h.Find("q").Bounds
	if x0 <= b[0] || x1 <= x0 || y < b[1] || y+rh > b[1]+b[3] {
		t.Fatalf("rects x %v..%v y %v h %v in editor %v", x0, x1, y, rh, b)
	}
	var at int
	h.do(func() { at = h.w.imeIndexAt(x1+1, y+rh/2) })
	if at != st.MarkEnd {
		t.Fatalf("index at the composition end = %d, want %d", at, st.MarkEnd)
	}
	// Clicking another field commits the composition to the editor.
	h.Click("f")
	if q != "abc你好" || h.Focused() != "f" {
		t.Fatalf("commit on blur: %q focus %q", q, h.Focused())
	}
	if ti := fw.last(); ti == nil || ti.ID != "f" {
		t.Fatalf("field text input %+v", ti)
	}
	h.Type("!")
	if field != "x!" {
		t.Fatalf("self-drawn field typed by ui: %q, want %q", field, "x!")
	}
	// Input methods rewrite committed text.
	h.Click("q")
	h.do(func() { h.w.replaceText(0, 1, "A") })
	if q != "Abc你好" {
		t.Fatalf("replace: %q", q)
	}
	h.do(func() { h.w.replaceText(4, 5, "x") }) // inside 你: ignored
	if q != "Abc你好" {
		t.Fatalf("replace inside a character: %q", q)
	}
}

// Every focused editable field reports its selection and whether a held
// pointer is still extending it; read-only fields get no input method.
func TestTextInputSelection(t *testing.T) {
	name, code := "abc", "x"
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().Column().Child(TextField("f", name).OnChange(func(_ *Cx, s string) { name = s }).Width(200)).Child(TextField("code", code).OnChange(func(_ *Cx, s string) { code = s }).ReadOnly(true))
	}))
	fw := &fakeWindow{}
	h.do(func() { h.w.plat = fw })
	sel := func(step string, start, end int, selecting bool) {
		t.Helper()
		var ti *platform.TextInput
		h.do(func() { ti = fw.last() })
		if ti == nil || ti.ID != "f" || ti.SelStart != start || ti.SelEnd != end || ti.Selecting != selecting {
			t.Fatalf("%s: text input %+v, want selection %d..%d selecting %v", step, ti, start, end, selecting)
		}
	}
	h.Focus("f")
	sel("focus", 3, 3, false)
	must(t, h.Press("shift-left"))
	sel("shift-left", 2, 3, false)
	must(t, h.Press("mod-a"))
	sel("select all", 0, 3, false)
	// Assistive technologies set the selection.
	h.do(func() { h.w.selectText(1, 2) })
	sel("assistive selection", 1, 2, false)
	sent := len(fw.inputs)
	h.do(func() { h.w.selectText(1, 4) }) // past the end: ignored
	if len(fw.inputs) != sent || name != "abc" {
		t.Fatalf("selection past the end: text input %+v, value %q", fw.last(), name)
	}
	// The pointer selects until it is released.
	b := h.Find("f").Bounds
	y := b[1] + b[3]/2
	h.PressAt(b[0]+1, y)
	sel("pressed", 0, 0, true)
	h.MoveAt(b[0]+b[2]-1, y)
	sel("dragged", 0, 3, true)
	h.ReleaseAt(b[0]+b[2]-1, y)
	sel("released", 0, 3, false)
	h.Focus("code")
	if ti := fw.last(); ti != nil {
		t.Fatalf("read-only field: text input %+v", ti)
	}
}

// A double click in a field selects the word at the caret, a triple click
// the paragraph of a multi-line field or all of a single-line one; a
// password field selects all on a double click (D1118).
func TestFieldClickSelection(t *testing.T) {
	notes := "Alpha one two\nBravo red blue\nCharlie end now"
	for _, c := range []struct {
		text              string
		caret, clicks     int
		multiline, secure bool
		want              string
	}{
		{notes, 21, 2, true, false, "red"},
		{notes, 21, 3, true, false, "Bravo red blue\n"},
		{notes, 31, 3, true, false, "Charlie end now"},
		{"Hello world", 2, 2, false, false, "Hello"},
		{"Hello world", 2, 3, false, false, "Hello world"},
		{"שלום עולם", 11, 2, false, false, "עולם"},
		{"pass word", 2, 2, false, true, "pass word"},
	} {
		e := &editState{text: c.text, caret: c.caret, anchor: c.caret}
		e.selectClicks(c.clicks, c.multiline, c.secure)
		if a, b := e.selRange(); c.text[a:b] != c.want {
			t.Errorf("%d clicks at %d in %q: selected %q, want %q", c.clicks, c.caret, c.text, c.text[a:b], c.want)
		}
	}

	name := "Hello world"
	h := headless(t, newView(func(cx *Cx) Element {
		return TextField("f", name).OnChange(func(_ *Cx, s string) { name = s }).Width(200)
	}))
	fw := &fakeWindow{}
	h.do(func() { h.w.plat = fw })
	b := h.Find("f").Bounds
	x, y := b[0]+1, b[1]+b[3]/2
	h.ClickAt(x, y)
	press := func(kind platform.PointerPhase, clicks, start, end int, selecting bool) {
		t.Helper()
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: kind, Button: pointerButtonForPhase(kind, platform.PointerButtonPrimary), X: x, Y: y, Clicks: clicks})
		})
		var ti *platform.TextInput
		h.do(func() { ti = fw.last() })
		if ti == nil || ti.SelStart != start || ti.SelEnd != end || ti.Selecting != selecting {
			t.Fatalf("%d clicks: text input %+v, want selection %d..%d selecting %v", clicks, ti, start, end, selecting)
		}
	}
	// A double or triple press selects words or paragraphs, told as it
	// goes (D1361).
	press(platform.PointerDown, 2, 0, 5, false)
	press(platform.PointerUp, 2, 0, 5, false)
	press(platform.PointerDown, 3, 0, 11, false)
	press(platform.PointerUp, 3, 0, 11, false)
}

func TestEditorParagraphSelection(t *testing.T) {
	for _, sep := range []string{"\n", "\u2029", "\u0085", "\r", "\r\n", "\x1c", "\x1d", "\x1e"} {
		const head, body = "head\n", "a\vb\fc\u2028末"
		s := head + body + sep + sep + sep + "tail" + sep
		ed := &editState{text: s}
		check := func(anchor, caret int) {
			t.Helper()
			if ed.anchor != anchor || ed.caret != caret {
				t.Fatalf("separator %q: selection %d..%d, want %d..%d", sep, ed.anchor, ed.caret, anchor, caret)
			}
		}
		// A paragraph includes its separator and any internal hard breaks.
		firstEmpty := len(head + body + sep)
		for i := range body + sep {
			ed.caret = len(head) + i
			ed.selectClicks(3, true, false)
			check(len(head), firstEmpty)
		}

		ed.caret = firstEmpty
		unit := ed.selectClicks(3, true, false)
		secondEmpty := firstEmpty + len(sep)
		check(firstEmpty, secondEmpty)
		ed.extendUnit(unit, secondEmpty+len(sep))
		check(firstEmpty, secondEmpty+len(sep))
		ed.extendUnit(unit, len(head)+2)
		check(secondEmpty, len(head))

		ed.caret = len(s)
		ed.selectClicks(3, true, false)
		check(len(s), len(s))
	}
}

// A double or triple press held in a field extends the selection by the
// words or paragraphs the pointer goes past, keeping the one it selected,
// and tells each change at once (D1361).
func TestFieldSelectByUnit(t *testing.T) {
	const hello, notes, hebrew = "Hello world", "Alpha one two\nBravo red blue\nCharlie end now", "שלום עולם"
	word := func(s, w string) selectUnit {
		a := strings.Index(s, w)
		return selectUnit{start: a, end: a + len(w)}
	}
	paragraph := func(s, p string) selectUnit {
		u := word(s, p)
		u.paragraph = true
		return u
	}
	for _, c := range []struct {
		text string
		unit selectUnit
		at   int
		want string
	}{
		{hello, word(hello, "Hello"), 3, "Hello"},
		{hello, word(hello, "Hello"), 6, "Hello "},
		{hello, word(hello, "Hello"), 7, "Hello world"},
		{hello, word(hello, "world"), 5, " world"},
		{hello, word(hello, "world"), 4, "Hello world"},
		{hebrew, word(hebrew, "שלום"), len("שלום "), "שלום "},
		{hebrew, word(hebrew, "שלום"), len("שלום ע"), hebrew},
		{notes, paragraph(notes, "Bravo red blue\n"), 31, "Bravo red blue\nCharlie end now"},
		{notes, paragraph(notes, "Bravo red blue\n"), 13, "Alpha one two\nBravo red blue\n"},
		{"pass word", selectUnit{paragraph: true, end: 9}, 4, "pass word"},
	} {
		e := &editState{text: c.text}
		e.extendUnit(c.unit, c.at)
		a, b := e.selRange()
		if c.text[a:b] != c.want {
			t.Errorf("%q from %d..%d to %d: selected %q, want %q", c.text, c.unit.start, c.unit.end, c.at, c.text[a:b], c.want)
		}
		if back := c.at < c.unit.start; back != (e.caret < e.anchor) {
			t.Errorf("%q from %d..%d to %d: caret %d, anchor %d", c.text, c.unit.start, c.unit.end, c.at, e.caret, e.anchor)
		}
	}

	name := hello
	h := headless(t, newView(func(cx *Cx) Element {
		return TextField("f", name).OnChange(func(_ *Cx, s string) { name = s }).Width(200)
	}))
	fw := &fakeWindow{}
	h.do(func() { h.w.plat = fw })
	b := h.Find("f").Bounds
	x, y := b[0]+1, b[1]+b[3]/2
	h.ClickAt(x, y)
	right := b[0] + b[2] - 1
	pointer := func(kind platform.PointerPhase, x float32, clicks, start, end int, selecting bool) {
		t.Helper()
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: kind, Button: pointerButtonForPhase(kind, platform.PointerButtonPrimary), X: x, Y: y, Clicks: clicks})
		})
		var ti *platform.TextInput
		h.do(func() { ti = fw.last() })
		if ti == nil || ti.SelStart != start || ti.SelEnd != end || ti.Selecting != selecting {
			t.Fatalf("pointer %v at %v: text input %+v, want selection %d..%d selecting %v", kind, x, ti, start, end, selecting)
		}
	}
	pointer(platform.PointerDown, x, 2, 0, 5, false)
	pointer(platform.PointerMove, right, 2, 0, 11, false)
	pointer(platform.PointerMove, x, 2, 0, 5, false)
	pointer(platform.PointerUp, x, 2, 0, 5, false)
	// A later single press selects by characters again.
	pointer(platform.PointerDown, x, 1, 0, 0, true)
	pointer(platform.PointerMove, right, 1, 0, 11, true)
	pointer(platform.PointerUp, right, 1, 0, 11, false)
}

// A field with a selection draws no insertion point (D1362).
func TestFieldCaretHiddenWithSelection(t *testing.T) {
	ink := RGB(0x123456)
	for _, area := range []bool{false, true} {
		value := "Hello world"
		h := headless(t, newView(func(cx *Cx) Element {
			if area {
				return TextArea("f", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200).TextColor(ink)
			}
			return TextField("f", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200).TextColor(ink)
		}))
		h.Focus("f")
		carets := func(step string, want int) {
			t.Helper()
			if n := quadsColored(h, ink); n != want {
				t.Fatalf("area %v, %s: %d caret quads, want %d", area, step, n, want)
			}
		}
		carets("focus", 1)
		must(t, h.Press("mod-a"))
		carets("select all", 0)
		must(t, h.Press("right"))
		carets("collapsed", 1)
	}
}

// A selection going on past a line of a multi-line field fills that line to
// the field's edge at the line's end, like NSTextView (D1366); its last
// line covers only the selected text.
func TestAreaSelectionFillsLineEnd(t *testing.T) {
	for _, value := range []string{"ab\ncd", "אב\nגד"} {
		rtl := value != "ab\ncd"
		h := headless(t, newView(func(cx *Cx) Element {
			return Div().Padding(10).Child(TextArea("f", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200).Height(80))
		}))
		h.Focus("f")
		must(t, h.Press("mod-a"))
		// The start (left for ltr) and end edges of the selection on each line.
		var edge, content [2]float32
		h.do(func() {
			n := h.w.presented.byID.get("f")
			cb, s := n.contentBox(), h.w.scale
			content = [2]float32{cb.X * s, (cb.X + cb.Width) * s}
			lineH := h.w.states["f"].area.blocks.LineHeight() * n.zoom
			want := toSceneColor(h.w.app.theme.Selection, 1)
			ends := [2][2]float32{{1e9, -1e9}, {1e9, -1e9}}
			for _, q := range h.w.presented.scene.Quads {
				if q.Fill != want {
					continue
				}
				li := min(int((q.Bounds.Y-cb.Y*s)/lineH+0.5), 1)
				ends[li] = [2]float32{min(ends[li][0], q.Bounds.X), max(ends[li][1], q.Bounds.X+q.Bounds.W)}
			}
			side := 1
			if rtl {
				side = 0
			}
			edge = [2]float32{ends[0][side], ends[1][side]}
		})
		at := content[1]
		if rtl {
			at = content[0]
		}
		if !within(edge[0], at, 0.5) {
			t.Errorf("%q: first line's selection ends at %v, want the field's edge %v", value, edge[0], at)
		}
		if within(edge[1], at, 4) {
			t.Errorf("%q: last line's selection reaches the field's edge %v", value, at)
		}
	}
}

// Single-line fields answer the input method's queries where paintField
// draws them (ADR-022): the composition, a scrolled line, a password
// field's bullets.
func TestFieldIMEQueries(t *testing.T) {
	name, long, pass := "abc", "abcdefghijklmnopqrstuvwxyz0123456789", "pé"
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().Column().Gap(8).Padding(10).
			Child(TextField("name", name).OnChange(func(_ *Cx, s string) { name = s }).Width(200)).
			Child(TextField("long", long).OnChange(func(_ *Cx, s string) { long = s }).Width(80)).
			Child(TextField("pass", pass).OnChange(func(_ *Cx, s string) { pass = s }).Secure().Width(200))
	}))
	type box struct{ x, y, w, h float32 }
	rect := func(start, end int) (r box) {
		h.do(func() { r.x, r.y, r.w, r.h, _ = h.w.imeRect(start, end) })
		return r
	}
	drawn := func(id string) (r Rect) {
		h.do(func() { r = h.w.presented.byID.get(id).caret })
		return r
	}
	atCaret := func(step, id string, r box) {
		t.Helper()
		c := drawn(id)
		if r.w != 0 || !within(r.x, c.X, 1) || !within(r.y, c.Y, 0.5) || !within(r.h, c.Height, 0.5) {
			t.Fatalf("%s: rect %+v, caret drawn at %+v", step, r, c)
		}
	}
	indexAt := func(x, y float32) (i int) {
		h.do(func() { i = h.w.imeIndexAt(x, y) })
		return i
	}

	h.Focus("name")
	h.do(func() { h.w.preeditInput("你好", len("你")) })
	var st platform.TextState
	var ok bool
	h.do(func() { st, ok = h.w.imeState() })
	if !ok || st.Text != "abc你好" || st.MarkStart != 3 || st.MarkEnd != len(st.Text) || st.SelStart != 3+len("你") {
		t.Fatalf("composing state %+v %v", st, ok)
	}
	atCaret("composition caret", "name", rect(st.SelStart, st.SelStart))
	start, end, all := rect(st.MarkStart, st.MarkStart), rect(st.MarkEnd, st.MarkEnd), rect(st.MarkStart, st.MarkEnd)
	if all.x != start.x || !within(all.x+all.w, end.x, 0.5) || all.w <= 0 {
		t.Fatalf("composition %+v from %+v to %+v", all, start, end)
	}
	if i := indexAt(end.x+1, end.y+end.h/2); i != st.MarkEnd {
		t.Fatalf("index after the composition = %d, want %d", i, st.MarkEnd)
	}
	h.do(func() { h.w.preeditInput("", 0) })

	// The line scrolled to show the caret at the end.
	h.Focus("long")
	cb := contentOf(h, "long")
	atCaret("scrolled end", "long", rect(len(long), len(long)))
	if r := rect(0, 0); r.x >= cb.X {
		t.Fatalf("start of the scrolled line at %v, field from %v", r.x, cb.X)
	}
	if i := indexAt(cb.X+cb.Width-1, cb.Y+cb.Height/2); i < len(long)-2 {
		t.Fatalf("index at the right edge = %d", i)
	}

	// Offsets of the text map to its bullets and back.
	h.Focus("pass")
	atCaret("password end", "pass", rect(len(pass), len(pass)))
	p := rect(1, 1)
	if r := rect(0, 0); p.x <= r.x {
		t.Fatalf("after the first character at %v, start at %v", p.x, r.x)
	}
	if i := indexAt(p.x+0.5, p.y+p.h/2); i != 1 {
		t.Fatalf("index after the first bullet = %d", i)
	}
	if i := indexAt(contentOf(h, "pass").X+150, p.y+p.h/2); i != len(pass) {
		t.Fatalf("index after the bullets = %d, want %d", i, len(pass))
	}
}

// D057 and the Editor: an Agent (or cx.Focus) focusing the Editor keeps
// its completion list open; focusing elsewhere closes it, and opening a
// context menu closes it too.
func TestEditorCompletionAndPopupDismissal(t *testing.T) {
	q, other := "", ""
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(8).Padding(10).
			Child(Div().ID("box").Size(40).ContextMenu(func(*Cx) []MenuItem { // above: the list opens below the editor
				return []MenuItem{{Title: "One", OnSelect: func(*Cx) {}}}
			})).
			Child(TextField("other", other).OnChange(func(_ *Cx, s string) { other = s }).Width(300)).
			Child(Editor("q", q).OnChange(func(_ *Cx, s string) { q = s }).Width(300).Complete(wordCompleter("AND", "AS")))
	})
	h := headless(t, v)
	h.Click("root/q")
	h.Type("a")
	if len(rowsOf(h, "root/q")) != 2 {
		t.Fatal("completion list not open")
	}
	h.Focus("root/q") // keyboard-style focus on the anchor itself
	if len(rowsOf(h, "root/q")) != 2 {
		t.Fatal("focusing the editor closed its completion list")
	}
	if err := h.RightClick("root/box"); err != nil {
		t.Fatal(err)
	}
	if rowsOf(h, "root/q") != nil || h.Find("root/box/menu") == nil {
		t.Fatal("opening a context menu did not replace the completion list")
	}
	noErrors(t, h)
}

func TestSyncTextInputRevisionDeduplication(t *testing.T) {
	doc := strings.Repeat("long document line 0123456789abcdef\n", 3500) // ~126 KB
	other := "other"
	v := newView(func(cx *Cx) Element {
		return Div().Column().
			Child(TextArea("doc", doc).OnChange(func(_ *Cx, s string) { doc = s }).Width(400).Height(200)).
			Child(TextField("other", other).OnChange(func(_ *Cx, s string) { other = s }).Width(200))
	})
	h := headless(t, v)
	fw := &fakeWindow{}
	h.do(func() { h.w.plat = fw })
	h.Focus("doc")
	count := func() int {
		var n int
		h.do(func() { n = len(fw.inputs) })
		return n
	}
	if count() != 1 || fw.last() == nil || fw.last().ID != "doc" {
		t.Fatalf("initial sync inputs = %d, last = %+v", count(), fw.last())
	}

	// Unchanged long document deduplicates via revision/epoch without heap
	// allocation or calling SetTextInput again.
	before := count()
	var allocs float64
	h.do(func() {
		w, f := h.w, h.w.presented
		allocs = testing.AllocsPerRun(50, func() {
			w.syncTextInput(f)
		})
	})
	if count() != before {
		t.Fatalf("repeated unchanged syncTextInput triggered %d extra calls", count()-before)
	}
	if allocs != 0 {
		t.Fatalf("unchanged syncTextInput allocs = %v, want 0", allocs)
	}

	// Selection move advances textRevision and synchronizes.
	before = count()
	must(t, h.Press("shift-left"))
	if count() <= before {
		t.Fatal("selection move did not trigger SetTextInput")
	}
	if ti := fw.last(); ti == nil || ti.SelStart != len(doc)-1 || ti.SelEnd != len(doc) {
		t.Fatalf("after shift-left: %+v", ti)
	}

	// Text edit advances textRevision and synchronizes.
	before = count()
	h.Type("!")
	if count() <= before {
		t.Fatal("typing edit did not trigger SetTextInput")
	}
	if ti := fw.last(); ti == nil || !strings.HasSuffix(ti.Text, "!") {
		t.Fatalf("after typing: suffix mismatch, len=%d", len(ti.Text))
	}

	// Composition change advances compRevision and synchronizes.
	before = count()
	h.do(func() { h.w.preeditInput("你好", len("你")) })
	if count() <= before {
		t.Fatal("preedit start did not trigger SetTextInput")
	}
	before = count()
	h.do(func() { h.w.preeditInput("", 0) })
	if count() <= before {
		t.Fatal("preedit clear did not trigger SetTextInput")
	}

	// External value change resets editState and advances textRevision.
	before = count()
	h.do(func() {
		doc = "external update"
		h.w.invalidate(v)
	})
	h.Settle()
	if count() <= before {
		t.Fatal("external value change did not trigger SetTextInput")
	}
	if ti := fw.last(); ti == nil || ti.Text != "external update" {
		t.Fatalf("after external value update: %+v", ti)
	}

	// Moving focus away sends nil, focusing back sends active state again.
	before = count()
	h.Focus("other")
	if count() <= before || fw.last() == nil || fw.last().ID != "other" {
		t.Fatalf("focus switch did not synchronize other field: %+v", fw.last())
	}
	before = count()
	h.Focus("doc")
	if count() <= before || fw.last() == nil || fw.last().ID != "doc" {
		t.Fatalf("refocus doc did not synchronize: %+v", fw.last())
	}

	// Fallback path when node has no entry in w.states (ed == nil).
	h.do(func() {
		delete(h.w.states, "doc")
		n := h.w.presented.byID.get("doc")
		n.value = "no-state-a"
		h.w.syncTextInput(h.w.presented)
		first := fw.last()
		if first == nil || first.Text != "no-state-a" {
			t.Errorf("fallback first sync = %+v", first)
		}
		calls := len(fw.inputs)
		h.w.syncTextInput(h.w.presented)
		if len(fw.inputs) != calls {
			t.Errorf("fallback unchanged triggered extra sync: %d vs %d", len(fw.inputs), calls)
		}
		n.value = "no-state-b"
		h.w.syncTextInput(h.w.presented)
		if len(fw.inputs) != calls+1 || fw.last().Text != "no-state-b" {
			t.Errorf("fallback changed value = %+v", fw.last())
		}
	})
	noErrors(t, h)
}

func TestEditorDecorationsClearRawOnCommit(t *testing.T) {
	q := "a OR b"
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(
			Editor("q", q).OnChange(func(_ *Cx, s string) { q = s }).Width(300).Decorations(orDecorations),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 140, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	checkCommittedDeco := func(wantText string) {
		t.Helper()
		var checkErr string
		h.do(func() {
			st := h.w.states["q"]
			if st == nil || st.deco == nil {
				checkErr = fmt.Sprintf("missing deco cache on editor state: %+v", st)
				return
			}
			if st.deco.raw != nil {
				checkErr = fmt.Sprintf("deco.raw not cleared after frame commit: len=%d", len(st.deco.raw))
				return
			}
			if !st.deco.hasPresented || st.deco.presentedText != wantText || len(st.deco.presentedSegs) == 0 {
				checkErr = fmt.Sprintf("unexpected presented deco state: hasPresented=%v text=%q segs=%d",
					st.deco.hasPresented, st.deco.presentedText, len(st.deco.presentedSegs))
			}
		})
		if checkErr != "" {
			t.Fatal(checkErr)
		}
	}

	checkCommittedDeco(q)

	h.Focus("q")
	h.do(func() { h.w.markPaintState("q") })
	h.Settle()
	noErrors(t, h)
	checkCommittedDeco(q)

	h.Type(" OR c")
	h.Settle()
	noErrors(t, h)
	checkCommittedDeco(q)
	if n := glyphsColored(h, orColor); n != 4 {
		t.Fatalf("decorated glyphs after typing = %d, want 4", n)
	}
}

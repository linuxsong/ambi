package ui

import (
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

func TestAccessibleTextVisualLines(t *testing.T) {
	first := "alpha e\u0301 👩‍💻\n"
	second := "\n"
	third := "שלום עולם\n"
	value := first + second + third + strings.Repeat("wrap ", 20) + "end\n"
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().Child(TextArea("note", value).OnChange(func(_ *Cx, s string) { value = s }).Width(140).Rows(2).ReadOnly(true))
	}))
	snapshot := func() (got platform.AccessibleText) {
		h.do(func() { got, _ = (*platformHandler)(h.w).TextLines("") })
		return
	}
	if s := snapshot(); s.ID != "" {
		t.Fatalf("text exposed without focus: %+v", s)
	}
	h.Focus("note")
	h.do(func() { h.w.selectText(len("alpha"), 0) })
	s := snapshot()
	if s.ID != "note" || s.Text != value || s.Anchor != len("alpha") || s.Caret != 0 || s.Selecting {
		t.Fatalf("snapshot identity and selection: ID %q text %q selection %d→%d selecting %t",
			s.ID, s.Text, s.Anchor, s.Caret, s.Selecting)
	}
	if s.LineCount() <= 4 {
		t.Fatalf("expected wrapping, got %d lines", s.LineCount())
	}
	if got := s.Line(0); got.Start != 0 || got.End != len(first) ||
		!slices.Equal(got.Clusters, []int{1, 1, 1, 1, 1, 1, 3, 1, 11, 1}) ||
		!slices.Equal(got.WordStarts, []int{0, 6, 8}) || got.RightToLeft {
		t.Fatalf("first line %+v", got)
	}
	l := s.Line(0)
	if len(l.ClusterX) != len(l.Clusters) || len(l.ClusterWidth) != len(l.Clusters) ||
		l.ClusterWidth[0] <= 0 || l.ClusterWidth[len(l.Clusters)-1] != 0 || l.ClusterX[0] < l.X {
		t.Fatalf("visible line geometry %+v", l)
	}
	if blank := s.Line(1); s.Text[blank.Start:blank.End] != second || !slices.Equal(blank.Clusters, []int{1}) {
		t.Fatalf("blank hard line %+v", blank)
	}
	if rtl := s.Line(2); s.Text[rtl.Start:rtl.End] != third || !rtl.RightToLeft {
		t.Fatalf("right-to-left line %+v", rtl)
	}
	start, offscreen := 0, false
	for i := range s.LineCount() {
		line := s.Line(i)
		if line.Start != start || line.End <= line.Start {
			t.Fatalf("line does not continue at byte %d: %+v", start, line)
		}
		end := start
		for _, c := range line.Clusters {
			end += c
		}
		if end != line.End {
			t.Fatalf("graphemes end at %d, want %d", end, line.End)
		}
		start = line.End
		offscreen = offscreen || line.ClusterX == nil && line.ClusterWidth == nil
	}
	if start != len(s.Text) || !offscreen {
		t.Fatalf("line coverage ends at %d, want %d (offscreen=%t)", start, len(s.Text), offscreen)
	}

	p := contentOf(h, "note")
	h.PressAt(p.X+2, p.Y+2)
	h.MoveAt(p.X+25, p.Y+2)
	if s := snapshot(); !s.Selecting {
		t.Fatal("held character selection is not reported in a read-only field")
	}
	h.ReleaseAt(p.X+25, p.Y+2)
	if s := snapshot(); s.Selecting {
		t.Fatal("released character selection is still reported as held")
	}
}

func TestSearchFieldAccessibleText(t *testing.T) {
	value := "New York"
	h := headless(t, newView(func(*Cx) Element {
		return SearchField("search", value).OnChange(func(_ *Cx, s string) { value = s })
	}))
	h.Focus("search")
	h.do(func() {
		handler := (*platformHandler)(h.w)
		h.w.selectText(4, 8)
		snapshot, ok := handler.TextLines("search")
		if !ok || snapshot.ID != "search" || snapshot.Text != value || snapshot.LineCount() != 1 ||
			snapshot.Anchor != 4 || snapshot.Caret != 8 || !slices.Equal(snapshot.Line(0).WordStarts, []int{0, 4}) {
			t.Errorf("search text snapshot = %+v, valid = %t", snapshot, ok)
		}
		handler.Preedit("北", len("北"))
		marked, ok := handler.TextLines("search")
		if !ok || marked.Text != "New 北" || marked.LineCount() != 1 || value != "New York" {
			t.Errorf("composing search snapshot = %+v, value = %q, valid = %t", marked, value, ok)
		}
		handler.AXSetValue("search", "during composition")
		if value != "New York" {
			t.Errorf("AX write replaced composition: %q", value)
		}
		handler.Preedit("", 0)
		handler.AXSetValue("search", "Tokyo")
		if value != "Tokyo" {
			t.Errorf("focused AX write = %q", value)
		}
	})
}

func TestUnfocusedAccessibilityText(t *testing.T) {
	value := "e\u0301 👩‍💻\r\nשלום עולם\n" + strings.Repeat("wrap abc ", 12)
	password := "e\u0301👩‍💻Ｚ"
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().Child(TextArea("note", value).OnChange(func(_ *Cx, s string) { value = s }).Width(140).Rows(2).ReadOnly(true),
			TextField("secret", password).OnChange(func(_ *Cx, s string) { password = s }).Secure(), Button("button", "Move focus"))
	}))
	handler := (*platformHandler)(h.w)
	var outside platform.UnfocusedText
	h.do(func() {
		if _, ok := handler.UnfocusedTextLines("note", outside); ok {
			t.Error("produced a snapshot with publication disabled")
		}
		h.w.plat = &axWindow{fakeWindow: fakeWindow{}}
		h.w.markDirty()
		h.w.produceFrame(true)
		var ok bool
		outside, ok = handler.UnfocusedTextLines("note", outside)
		if !ok || outside.Text != value || outside.Source == nil || outside.Source.Count <= 3 {
			t.Errorf("unfocused visual lines: valid %t, text %q", ok, outside.Text)
			return
		}
		same, _ := handler.UnfocusedTextLines("note", outside)
		if same.Source != outside.Source {
			t.Error("an unchanged document lost its line source")
		}
		masked, ok := handler.UnfocusedTextLines("secret", platform.UnfocusedText{})
		if !ok || masked.Text != "" || masked.Source != nil || masked.Layout != nil || masked.MaskedLength != 3 {
			t.Error("password snapshot exposed more than its grapheme count")
		}
		if _, ok := handler.UnfocusedTextLines("button", platform.UnfocusedText{}); ok {
			t.Error("non-editor returned a text snapshot")
		}
	})
	defer h.do(func() { h.w.plat = nil })
	if t.Failed() {
		return
	}
	h.Focus("note")
	h.do(func() {
		inside, ok := handler.TextLines("note")
		if !ok || inside.LineCount() != outside.Source.Count {
			t.Errorf("focused text line count = %d, want %d", inside.LineCount(), outside.Source.Count)
			return
		}
		for i := range inside.LineCount() {
			a, b := outside.Source.At(i), inside.Line(i)
			if a.Start != b.Start || a.End != b.End || a.RightToLeft != b.RightToLeft ||
				!slices.Equal(a.Clusters, b.Clusters) || !slices.Equal(a.WordStarts, b.WordStarts) {
				t.Errorf("lexical boundaries changed with focus on line %d", i)
			}
			if a.X != 0 || a.Y != 0 || a.Width != 0 || a.Height != 0 || a.ClusterX != nil || a.ClusterWidth != nil {
				t.Errorf("unfocused line %d exposed geometry", i)
			}
		}
	})
}

func TestAccessibilityTextWrites(t *testing.T) {
	edit, readOnly, secure := "old", "read only", "e\u0301👩‍💻"
	value := float32(2)
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().
			Child(TextField("edit", edit).OnChange(func(_ *Cx, s string) { edit = s })).
			Child(TextField("readOnly", readOnly).OnChange(func(_ *Cx, s string) { readOnly = s }).ReadOnly(true)).
			Child(TextField("secure", secure).OnChange(func(_ *Cx, s string) { secure = s }).Secure()).
			Child(Slider("range", value, 0, 10).OnChange(func(_ *Cx, v float32) { value = v }))
	}))
	write := func(id, replacement string) {
		h.do(func() { (*platformHandler)(h.w).AXSetValue(id, replacement) })
	}
	write("edit", "unfocused")
	write("range", "7")
	if edit != "old" || value != 7 {
		t.Fatalf("unfocused edit = %q, range = %g", edit, value)
	}

	h.Focus("edit")
	write("edit", "new\nvalue")
	if edit != "new value" {
		t.Fatalf("focused edit = %q", edit)
	}
	h.do(func() { (*platformHandler)(h.w).Preedit("你好", len("你")) })
	h.do(func() {
		handler := (*platformHandler)(h.w)
		s, ok := handler.TextLines("")
		doc, _ := handler.TextState()
		if !ok || !strings.HasSuffix(s.Text, "你好") || s.Text != doc.Text ||
			s.Anchor != doc.SelStart || s.Caret != doc.SelEnd || handler.AXTextTarget("edit") {
			t.Errorf("composition snapshot %+v, IME %+v", s, doc)
		}
	})
	write("edit", "during composition")
	if edit != "new value" {
		t.Fatalf("composition was overwritten: %q", edit)
	}
	h.do(func() { (*platformHandler)(h.w).Preedit("", 0) })

	h.Focus("readOnly")
	write("readOnly", "changed")
	h.do(func() {
		handler := (*platformHandler)(h.w)
		if s, ok := handler.TextLines(""); !ok || s.Text != "read only" || handler.AXTextTarget("readOnly") ||
			handler.AXTextTarget("edit") {
			t.Errorf("read-only field has no text or accepted a write target: %+v", s)
		}
	})
	if readOnly != "read only" {
		t.Fatalf("read-only field changed to %q", readOnly)
	}

	h.Focus("secure")
	write("secure", "changed")
	h.do(func() {
		s, ok := (*platformHandler)(h.w).TextLines("")
		if !ok || s.LineCount() != 1 || !slices.Equal(s.Line(0).Clusters, []int{3, 11}) ||
			!slices.Equal(s.Line(0).WordStarts, []int{0}) {
			t.Errorf("secure field needs grapheme offsets and one word: %+v", s.Lines)
		}
	})
	if secure != "e\u0301👩‍💻" {
		t.Fatal("secure field accepted AXSetValue")
	}
}

func TestAccessibilityTreeDisclosure(t *testing.T) {
	v := newTreeView()
	h := headless(t, v)
	const id = "root/tree/docs"
	initial := findAX(presentAX(t, h), id)
	if initial == nil || !slices.Contains(initial.Actions, "expand") || !slices.Contains(initial.Actions, "collapse") {
		t.Fatalf("tree item action projection %+v", initial)
	}
	action := func(name string) {
		h.do(func() { (*platformHandler)(h.w).AXAction(id, name) })
	}
	action("expand")
	action("expand")
	if !v.expanded["docs"] || !slices.Equal(v.expands, []string{"docs"}) || v.selected != "" {
		t.Fatalf("AX expand changed state to open %v, callbacks %v, selected %q", v.expanded, v.expands, v.selected)
	}
	action("collapse")
	if v.expanded["docs"] || !slices.Equal(v.expands, []string{"docs", "docs"}) {
		t.Fatalf("AX collapse changed state to open %v, callbacks %v", v.expanded, v.expands)
	}
}

// BenchmarkAccessibleTextArea5000 measures the snapshot supplied to the
// adapter after a real editor key. Text layout and painting for the key
// happen before the timer. The mapper and C adapter are measured separately.
func BenchmarkAccessibleTextArea5000(b *testing.B) {
	value := strings.Repeat("A log entry contains a timestamp and level.\n", 4999) + "Last log entry."
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Column().Child(TextArea("log", value).OnChange(func(_ *Cx, s string) { value = s }).Rows(12).Width(500))
	}), HeadlessOptions{Width: 600, Height: 400})
	defer h.Close()
	h.Focus("log")
	handler := (*platformHandler)(h.w)
	b.ReportAllocs()
	insert := true
	for b.Loop() {
		b.StopTimer()
		if insert {
			h.Type("x")
		} else if err := h.Press("backspace"); err != nil {
			b.Fatal(err)
		}
		insert = !insert
		b.StartTimer()
		h.do(func() {
			snapshot, ok := handler.TextLines("")
			if !ok || snapshot.LineCount() != 5000 {
				b.Errorf("got %d visual lines (ok=%t), want 5000", snapshot.LineCount(), ok)
			}
		})
	}
}

// frozenTextLines keeps independent copies of what a consumer observed,
// including all slices whose storage may be reused across an edit.
func frozenTextLines(s platform.AccessibleText) []platform.TextLine {
	lines := make([]platform.TextLine, s.LineCount())
	for i := range lines {
		l := s.Line(i)
		l.Clusters = slices.Clone(l.Clusters)
		l.WordStarts = slices.Clone(l.WordStarts)
		l.ClusterX = slices.Clone(l.ClusterX)
		l.ClusterWidth = slices.Clone(l.ClusterWidth)
		lines[i] = l
	}
	return lines
}

func TestAccessibleTextEditsAndRetainedSnapshots(t *testing.T) {
	value := "first e\u0301\r\nשלום עולם\n" + strings.Repeat("longword", 8) + "\n🇯🇵🇨🇳क्‍ष👩‍💻🇦🇧🇨"
	width := float32(166)
	v := newView(func(*Cx) Element {
		return Div().Column().Child(TextArea("doc", value).OnChange(func(_ *Cx, s string) { value = s }).Width(width).Rows(3))
	})
	h := headless(t, v)
	h.Focus("doc")
	handler := (*platformHandler)(h.w)
	type saved struct {
		s               platform.AccessibleText
		lines, borrowed []platform.TextLine
	}
	var history []saved
	read := func() (s platform.AccessibleText) {
		h.do(func() { s, _ = handler.TextLines("doc") })
		return
	}
	compare := func(operation string) platform.AccessibleText {
		t.Helper()
		s := read()
		if s.ID != "doc" || s.LineCount() == 0 {
			t.Fatalf("%s: missing snapshot", operation)
		}
		got := frozenTextLines(s)
		// The editing rules segment the entire document. A visual wrap
		// in the middle of a word must not create a new word start.
		bounds := text.GraphemeBoundaries(s.Text)
		wantLengths := make([]int, len(bounds)-1)
		for i := range wantLengths {
			wantLengths[i] = bounds[i+1] - bounds[i]
		}
		wantWords := text.AppendWordStarts(s.Text, 0, bounds, nil)
		var lengths, words []int
		offset := 0
		for _, line := range got {
			if line.Start != offset {
				t.Fatalf("%s: line starts at %d, want %d", operation, line.Start, offset)
			}
			for _, word := range line.WordStarts {
				words = append(words, len(lengths)+word)
			}
			lengths = append(lengths, line.Clusters...)
			for _, n := range line.Clusters {
				offset += n
			}
			if offset != line.End {
				t.Fatalf("%s: line clusters end at %d, want %d", operation, offset, line.End)
			}
		}
		if offset != len(s.Text) || !slices.Equal(lengths, wantLengths) || !slices.Equal(words, wantWords) {
			t.Fatalf("%s: lexical data differ from whole-document editing rules", operation)
		}
		// Rebuild all line geometry without consulting the previous layout.
		h.do(func() {
			used := h.w.accessibleText
			h.w.accessibleText = nil
			cold, _ := handler.TextLines("doc")
			h.w.accessibleText = used
			if !reflect.DeepEqual(got, frozenTextLines(cold)) {
				t.Errorf("%s: retained line geometry differs from a fresh snapshot", operation)
			}
		})
		for _, old := range history {
			if !reflect.DeepEqual(old.lines, frozenTextLines(old.s)) || !reflect.DeepEqual(old.lines, old.borrowed) {
				t.Fatalf("%s changed an earlier snapshot of %q", operation, old.s.Text)
			}
		}
		borrowed := make([]platform.TextLine, s.LineCount())
		for i := range borrowed {
			borrowed[i] = s.Line(i)
		}
		history = append(history, saved{s, got, borrowed})
		return s
	}
	edit := func(start, end int, replacement string) {
		h.do(func() { handler.ReplaceText(start, end, replacement) })
		h.Settle()
	}
	h.do(func() { handler.SelectText(0, 0) })
	initial := compare("initial")
	if initial.Source != read().Source {
		t.Fatal("identical field rebuilt its visual lines")
	}
	h.do(func() { handler.SelectText(0, len("first")) })
	selected := read()
	if selected.Source != initial.Source || selected.Anchor != 0 || selected.Caret != len("first") {
		t.Fatal("selection-only change did not reuse the visual lines")
	}
	edit(0, 1, "F")
	first := compare("first line edit")
	if &first.Line(1).Clusters[0] != &initial.Line(1).Clusters[0] ||
		&first.Line(1).WordStarts[0] != &initial.Line(1).WordStarts[0] {
		t.Fatal("unchanged RTL line lost its lexical slices")
	}
	middle := strings.Index(value, "עולם")
	edit(middle, middle, "אב")
	compare("middle RTL edit")
	edit(len(value), len(value), " cafe\u0301")
	compare("tail edit")
	edit(0, 0, "inserted\n")
	added := compare("line insertion")
	if &added.Line(1).Clusters[0] != &first.Line(0).Clusters[0] {
		t.Fatal("line insertion failed to reuse shifted lexical slices")
	}
	edit(0, len("inserted\n"), "")
	compare("line deletion")
	width = 90
	h.do(func() { h.w.invalidate(v) })
	h.Settle()
	reflowed := compare("soft wrap reflow")
	if reflowed.LineCount() <= initial.LineCount() {
		t.Fatal("width change did not trigger reflow")
	}
	// Setting the selection preserves the viewport. The retained
	// snapshot still has coordinates only for its own visible lines.
	before := placedScroll(h, "doc")
	h.do(func() { handler.SelectText(len(value), len(value)) })
	if got := placedScroll(h, "doc"); got != before {
		t.Fatalf("setting the selection scrolled from %v to %v", before, got)
	}
	testScrollTo(h, v, "doc", float32(math.Inf(1)), ScrollOptions{})
	scrolled := compare("scroll to last line")
	if scrolled.Source == reflowed.Source || scrolled.Line(0).Y == reflowed.Line(0).Y ||
		scrolled.Line(scrolled.LineCount()-1).ClusterX == nil || scrolled.Line(0).ClusterX != nil {
		t.Fatal("scroll did not update line origins and visible glyph coordinates")
	}
	width = 33
	h.do(func() { h.w.invalidate(v) })
	h.Settle()
	compare("narrow wrap across grapheme sequences")
	h.Resize(480, 320, 2)
	compare("scale and bounds")
	h.do(func() { handler.SelectText(0, 2); handler.Preedit("にほん", len("に")) })
	marked := compare("composition")
	if !strings.HasPrefix(marked.Text, "にほん") || marked.Caret != len("に") {
		t.Fatalf("wrong composition %+v", marked)
	}
	h.do(func() { handler.Preedit("にほん", len("にほ")) })
	moved := read()
	if moved.Source != marked.Source || moved.Caret != len("にほ") {
		t.Fatal("composition-caret move changed the visual lines")
	}
	h.do(func() { handler.Preedit("", 0) })
	compare("composition cancellation")
}

func TestAccessibleTextCachePasswordAndFieldIdentity(t *testing.T) {
	password, other := "e\u0301 אב 👩‍💻", "e\u0301 אב 👩‍💻"
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().Child(TextField("one", password).OnChange(func(_ *Cx, s string) { password = s }).Secure()).
			Child(TextField("two", other).OnChange(func(_ *Cx, s string) { other = s }).Secure())
	}))
	handler := (*platformHandler)(h.w)
	h.Focus("one")
	var old platform.AccessibleText
	h.do(func() {
		old, _ = handler.TextLines("one")
		if _, ok := handler.TextLines("two"); ok {
			t.Error("unfocused ID returned text")
		}
	})
	before := frozenTextLines(old)
	h.Type("x")
	h.do(func() {
		next, _ := handler.TextLines("one")
		l := next.Line(0)
		if !slices.Equal(l.WordStarts, []int{0}) || len(l.Clusters) != len(before[0].Clusters)+1 {
			t.Errorf("wrong password lexical data %+v", l)
		}
		if !reflect.DeepEqual(before, frozenTextLines(old)) {
			t.Error("password edit mutated earlier snapshot")
		}
		if len(h.w.accessibleText.lines.words) != 1 {
			t.Error("password cache retained an obsolete value")
		}
	})
	h.Focus("two")
	h.do(func() {
		if h.w.accessibleText != nil {
			t.Error("old focused field cache survived blur")
		}
		now, _ := handler.TextLines("two")
		if now.ID != "two" || now.Text != other || old.Source == now.Source {
			t.Error("wrong field's snapshot after focus transfer")
		}
	})
}

func TestAccessibleTextUAX29MultiScriptWordStarts(t *testing.T) {
	value := "don't 3.14 foo_bar हिन्दी 你好 👩‍💻 🇯🇵🇨🇳"
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().Child(TextArea("doc", value).OnChange(func(_ *Cx, s string) { value = s }).Width(160).Rows(4))
	}))
	h.Focus("doc")
	var s platform.AccessibleText
	h.do(func() { s, _ = (*platformHandler)(h.w).TextLines("doc") })

	var words []string
	for i := range s.LineCount() {
		line := s.Line(i)
		bounds := make([]int, len(line.Clusters)+1)
		bounds[0] = line.Start
		for j, n := range line.Clusters {
			bounds[j+1] = bounds[j] + n
		}
		for _, ws := range line.WordStarts {
			a := bounds[ws]
			_, b, w := text.WordAt(s.Text, a)
			if !w {
				t.Fatalf("line %d wordStart %d (%q) is not a UAX #29 word", i, ws, s.Text[a:bounds[ws+1]])
			}
			words = append(words, s.Text[a:b])
		}
	}
	want := []string{"don't", "3.14", "foo_bar", "हिन्दी", "你", "好", "👩‍💻", "🇯🇵", "🇨🇳"}
	if !slices.Equal(words, want) {
		t.Fatalf("AccessKit WordStarts words = %q, want %q", words, want)
	}
}

func TestAccessibleTextNonASCIILongLinearAndWordStartsConsistency(t *testing.T) {
	// Long non-ASCII document with CJK + U+200B, Arabic runs, and a long
	// unbroken Devanagari run soft-wrapped across many visual lines.
	longText := strings.Repeat("汉字测试段落\u200b边界", 350) + "\n" +
		strings.Repeat("مرحبا بكم في اختبار ", 350) + "\n" +
		strings.Repeat("कखगघङचछजझञटठडढण", 120)
	noteText := longText

	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Column().Gap(8).Child(
			TextArea("doc", longText).OnChange(func(_ *Cx, s string) { longText = s }).Width(180).Rows(8),
			TextArea("note", noteText).OnChange(func(_ *Cx, s string) { noteText = s }).Width(180).Rows(8),
		)
	}), HeadlessOptions{Width: 400, Height: 600})
	defer h.Close()

	bounds := text.GraphemeBoundaries(longText)
	wantWords := text.AppendWordStarts(longText, 0, bounds, nil)

	verifyLines := func(label string, count int, at func(int) platform.TextLine) {
		t.Helper()
		if count <= 20 {
			t.Fatalf("%s: expected soft-wrapped many visual lines, got %d", label, count)
		}
		var words []int
		clusterBase, byteOffset := 0, 0
		for i := range count {
			l := at(i)
			if l.Start != byteOffset {
				t.Fatalf("%s line %d: Start=%d, want %d", label, i, l.Start, byteOffset)
			}
			for _, w := range l.WordStarts {
				words = append(words, clusterBase+w)
			}
			clusterBase += len(l.Clusters)
			for _, sz := range l.Clusters {
				byteOffset += sz
			}
			if byteOffset != l.End {
				t.Fatalf("%s line %d: End=%d, clusters end at %d", label, i, l.End, byteOffset)
			}
		}
		if byteOffset != len(longText) {
			t.Fatalf("%s: total covered bytes=%d, want %d", label, byteOffset, len(longText))
		}
		if !slices.Equal(words, wantWords) {
			t.Fatalf("%s: visual line WordStarts (%d) diverged from whole-document UAX #29 words (%d)",
				label, len(words), len(wantWords))
		}
	}

	handler := (*platformHandler)(h.w)

	// 1) Focused TextArea (fieldTextLines.prepare + Line(i)) must finish linearly and match.
	h.Focus("doc")
	start := time.Now()
	var focused platform.AccessibleText
	var ok bool
	h.do(func() { focused, ok = handler.TextLines("doc") })
	if !ok {
		t.Fatal("focused TextLines returned ok=false")
	}
	verifyLines("focused-TextArea", focused.LineCount(), focused.Line)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("focused TextLines on long non-ASCII text took %v (expected linear time)", elapsed)
	}

	// 2) Unfocused selectable Text (UnfocusedTextLines) must also finish linearly and match.
	var unfocused platform.UnfocusedText
	h.do(func() {
		h.w.plat = &axWindow{fakeWindow: fakeWindow{}}
		h.w.markDirty()
		h.w.produceFrame(true)
	})
	defer h.do(func() { h.w.plat = nil })

	startUnfocused := time.Now()
	h.do(func() { unfocused, ok = handler.UnfocusedTextLines("note", unfocused) })
	if !ok || unfocused.Source == nil {
		t.Fatalf("UnfocusedTextLines failed: ok=%t source=%v", ok, unfocused.Source)
	}
	verifyLines("unfocused-SelectableText", unfocused.Source.Count, unfocused.Source.At)
	if elapsed := time.Since(startUnfocused); elapsed > 2*time.Second {
		t.Fatalf("UnfocusedTextLines on long non-ASCII text took %v (expected linear time)", elapsed)
	}
	noErrors(t, h)
}

func TestAXTextTargetRequiresSemanticReachability(t *testing.T) {
	exposed := true
	v := newView(func(*Cx) Element {
		parent := Div().Child(TextField("edit", "value").OnChange(func(*Cx, string) {}))
		if !exposed {
			parent.attrs().exposure = semanticHidden
		}
		return parent
	})
	h := headless(t, v)
	h.Focus("edit")
	check := func(want bool) {
		t.Helper()
		h.do(func() {
			if n := h.w.focusedNode(); n == nil || n.id != "edit" {
				t.Fatal("the field must still be focused in the layout tree")
			}
			if got := (*platformHandler)(h.w).AXTextTarget("edit"); got != want {
				t.Errorf("AXTextTarget = %t, want %t", got, want)
			}
		})
	}
	check(true)
	update(h, v, func() { exposed = false })
	check(false)
	update(h, v, func() { exposed = true })
	check(true)
}

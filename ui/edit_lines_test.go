package ui

import (
	"math/rand"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestHardLineEditing(t *testing.T) {
	const value = "same\nsame\nsame\nsame"
	for _, tc := range []struct {
		name       string
		start, end int
		add        string
		want       []int
	}{
		{"insert at start", 0, 0, "\n", []int{-1, 0, 1, 2, 3}},
		{"insert in middle", 7, 7, "\n", []int{0, 1, -1, 2, 3}},
		{"insert at end", len(value), len(value), "\n", []int{0, 1, 2, 3, -1}},
		{"remove first line", 0, 5, "", []int{1, 2, 3}},
		{"join middle lines", 9, 10, "", []int{0, 1, 3}},
		{"join final lines", 14, 15, "", []int{0, 1, 2}},
		{"paste duplicate lines", 5, 5, "same\nsame\n", []int{0, -1, -1, 1, 2, 3}},
		{"replace across lines", 7, 12, "p\nq\nr", []int{0, 1, -1, 2, 3}},
		{"remove across lines", 2, 12, "", []int{0, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := editState{text: value, lines: &editLines{}}
			e.lines.reset(e.text)
			old := e.lines.ids
			e.record(editOther)
			e.replace(tc.start, tc.end, tc.add)
			check := func(want []int) {
				t.Helper()
				if len(e.lines.ids) != len(want) {
					t.Fatalf("IDs %v, want positions %v", e.lines.ids, want)
				}
				seen := map[uint64]bool{}
				for i, idx := range want {
					id := e.lines.ids[i]
					if id == 0 || seen[id] || idx >= 0 && id != old[idx] || idx < 0 && slices.Contains(old, id) {
						t.Fatalf("IDs %v, original %v, want positions %v", e.lines.ids, old, want)
					}
					seen[id] = true
				}
			}
			check(tc.want)
			forward := slices.Clone(e.lines.ids)
			if !e.restore(&e.undo, &e.redo) || e.text != value {
				t.Fatal("undo")
			}
			for i, id := range old {
				if slices.Contains(forward, id) && e.lines.ids[i] != id || !slices.Contains(forward, id) && slices.Contains(e.lines.ids, id) {
					t.Fatalf("undo reused a retired ID or moved a survivor: %v -> %v -> %v", old, forward, e.lines.ids)
				}
			}
			undo := slices.Clone(e.lines.ids)
			if !e.restore(&e.redo, &e.undo) {
				t.Fatal("redo")
			}
			for i, id := range forward {
				if slices.Contains(undo, id) && e.lines.ids[i] != id || !slices.Contains(undo, id) && slices.Contains(e.lines.ids, id) {
					t.Fatalf("redo reused a retired ID or moved a survivor: %v -> %v -> %v", forward, undo, e.lines.ids)
				}
			}
			if !slices.Equal(old, []uint64{1, 2, 3, 4}) {
				t.Fatal("changed original snapshot", old)
			}
		})
	}
}

func TestHardLineBreaks(t *testing.T) {
	e := editState{text: "a\r\nb\u2028c\u2029d\ve\ff\u0085g", lines: &editLines{}}
	e.lines.reset(e.text)
	original := e.lines.ids
	if len(original) != 7 {
		t.Fatal(original)
	}
	e.replace(2, 2, "x")
	if len(e.lines.ids) != 8 || e.lines.ids[0] != original[0] || !slices.Equal(e.lines.ids[2:], original[1:]) {
		t.Fatal("split CRLF", e.lines.ids)
	}
	e.replace(2, 3, "")
	if !slices.Equal(e.lines.ids, original) {
		t.Fatal("rejoin CRLF", e.lines.ids)
	}
}

func TestAccessibleVisualLineIdentity(t *testing.T) {
	value := "start\n" + strings.Repeat("wrap words ", 13) + "\nsame\nsame"
	width := float32(180)
	v := newView(func(*Cx) Element {
		return Div().Column().Child(TextArea("doc", value).OnChange(func(_ *Cx, s string) { value = s }).Width(width).Rows(4))
	})
	h := headless(t, v)
	h.Focus("doc")
	handler := (*platformHandler)(h.w)
	get := func() platform.AccessibleText {
		var v platform.AccessibleText
		h.do(func() {
			var ok bool
			v, ok = handler.TextLines("doc")
			if !ok {
				t.Fatal("missing field")
			}
		})
		return v
	}
	groups := func(v platform.AccessibleText) []uint64 {
		var ids []uint64
		var wrap int
		for i := range v.LineCount() {
			l := v.Line(i)
			if l.WrapIndex == 0 {
				if l.ID == 0 || slices.Contains(ids, l.ID) {
					t.Fatalf("duplicate or missing ID at %d: %+v", i, l)
				}
				ids = append(ids, l.ID)
				wrap = 0
			}
			if len(ids) == 0 || ids[len(ids)-1] != l.ID || l.WrapIndex != wrap {
				t.Fatalf("line %d: ID %d wrap %d, groups %v", i, l.ID, l.WrapIndex, ids)
			}
			wrap++
		}
		return ids
	}
	before := get()
	frozen := frozenTextLines(before)
	ids := groups(before)
	if len(ids) != 4 || before.LineCount() <= 4 {
		t.Fatalf("initial layout %v, lines %d", ids, before.LineCount())
	}
	h.do(func() { width = 300; h.w.invalidate(v) })
	h.Settle()
	wider := get()
	if wider.LineCount() >= before.LineCount() || !slices.Equal(groups(wider), ids) {
		t.Fatalf("width change lost IDs %v", groups(wider))
	}
	h.do(func() { handler.SelectText(9, 9); handler.Preedit("拼音", len("拼")) })
	h.Settle()
	composition := get()
	if !slices.Equal(groups(composition), ids) {
		t.Fatalf("composition changed hard lines %v", groups(composition))
	}
	h.do(func() { handler.Preedit("", 0); handler.ReplaceText(6, 6, "same\nsame\n") })
	h.Settle()
	after := groups(get())
	if len(after) != 6 || after[0] != ids[0] || !slices.Equal(after[3:], ids[1:]) {
		t.Fatalf("paste changed surviving lines %v -> %v", ids, after)
	}
	if !reflect.DeepEqual(frozenTextLines(before), frozen) || !slices.Equal(groups(composition), ids) {
		t.Fatal("published snapshot changed")
	}
	h.do(func() { value += "\nappended"; h.w.invalidate(v) })
	h.Settle()
	appended := groups(get())
	if len(appended) != len(after)+1 || !slices.Equal(appended[:len(after)], after) {
		t.Fatalf("external append lost visual line IDs: %v -> %v", after, appended)
	}
}

func TestHardLineHistoryAndExternalReset(t *testing.T) {
	e := editState{text: "a\na\na"}
	e.record(editTyping)
	e.replace(0, 0, "old\n")
	if e.lines != nil {
		t.Fatal("ordinary editing initialized line IDs")
	}
	e.lines = &editLines{}
	e.lines.reset(e.text)
	first := e.lines.ids
	e.record(editOther)
	e.replace(5, 5, "\n\n")
	if !e.restore(&e.undo, &e.redo) || !slices.Equal(e.lines.ids, first) {
		t.Fatalf("known undo changed survivors %v", e.lines.ids)
	}
	if !e.restore(&e.undo, &e.redo) || e.text != "a\na\na" {
		t.Fatal("pre-activation undo")
	}
	second := e.lines.ids
	for _, id := range second {
		if slices.Contains(first, id) {
			t.Fatal("reissued an ID from unknown history", id)
		}
	}
	if !e.restore(&e.redo, &e.undo) || e.text != "old\na\na\na" {
		t.Fatal("pre-activation redo")
	}
	old := e.lines.ids
	e.reset(e.text)
	if !slices.Equal(e.lines.ids, old) {
		t.Fatal("refocus changed IDs")
	}
	e.reset("a\na\na")
	if !slices.Equal(e.lines.ids, old[1:]) {
		t.Fatalf("external reset lost the surviving lines: %v -> %v", old, e.lines.ids)
	}
	if len(e.lines.undo) != 0 || len(e.lines.redo) != 0 || len(e.undo) != 0 || len(e.redo) != 0 {
		t.Fatal("external reset retained edit history")
	}
	e.record(editTyping)
	e.insert("!")
	if e.text != "a\na\na!" || !e.restore(&e.undo, &e.redo) || e.text != "a\na\na" ||
		!e.restore(&e.redo, &e.undo) || e.text != "a\na\na!" || !slices.Equal(e.lines.ids, old[1:]) {
		t.Fatalf("editing after external reset: %q, IDs %v", e.text, e.lines.ids)
	}
}

func TestExternalHardLineChanges(t *testing.T) {
	for _, tc := range []struct {
		name, before, after string
		retained            []int
	}{
		{"append one", "one\ntwo", "one\ntwo\nthree", []int{0, 1, -1}},
		{"append several", "one\ntwo", "one\ntwo\nthree\nfour", []int{0, 1, -1, -1}},
		{"prepend", "one\ntwo", "zero\none\ntwo", []int{-1, 0, 1}},
		{"replace middle", "one\nold\nlast", "one\nnew\nlast", []int{0, 1, 2}},
		{"replace all", "one\ntwo", "X\nY\nZ", []int{-1, -1, 1}},
		{"remove a Unicode break", "a\u2028b\nc", "a€b\nc", []int{0, 2}},
		{"replace a Unicode break", "a\u2028b\nc", "a\u2029b\nc", []int{0, 1, 2}},
		{"split CRLF", "a\r\nb", "a\rx\nb", []int{0, -1, 1}},
		{"form CRLF", "a\rx\nb", "a\r\nb", []int{0, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := editState{text: tc.before, lines: &editLines{}}
			e.lines.reset(e.text)
			old := e.lines.ids
			frozen := slices.Clone(old)
			e.reset(tc.after)
			if len(e.lines.ids) != hardBreaks(tc.after)+1 || len(e.lines.ids) != len(tc.retained) {
				t.Fatalf("wrong number of IDs: %v for %q", e.lines.ids, tc.after)
			}
			for i, id := range e.lines.ids {
				want := tc.retained[i]
				if want >= 0 && id != old[want] || want < 0 && slices.Contains(old, id) {
					t.Fatalf("unexpected ID for line %d: %v -> %v", i, old, e.lines.ids)
				}
			}
			if !slices.Equal(old, frozen) {
				t.Fatal("changed old published ID slice")
			}
		})
	}
}

func TestAccessibleLineIdentityFallback(t *testing.T) {
	lines := fieldTextLines{multiline: true, hardIDs: []uint64{1}}
	if id, wrap := lines.identity(1); id != 0 || wrap != 0 {
		t.Fatalf("out-of-range identity = (%d, %d)", id, wrap)
	}
	lines.wraps = []wrappedHardLine{{first: 1, last: 2, hard: 1}}
	if id, wrap := lines.identity(2); id != 0 || wrap != 0 {
		t.Fatalf("out-of-range wrapped identity = (%d, %d)", id, wrap)
	}
}

func TestHardLineRandomEdits(t *testing.T) {
	for _, seed := range []int64{1, 42, 20261111} {
		t.Run(strconv.FormatInt(seed, 10), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			e := editState{text: "same\nsame\r\nsame", lines: &editLines{}}
			e.lines.reset(e.text)
			retired := map[uint64]bool{}
			for step := 0; step < 300; step++ {
				old := e.lines.ids
				frozen := slices.Clone(old)
				switch mode := rng.Intn(7); mode {
				case 0:
					e.restore(&e.undo, &e.redo)
				case 1:
					e.restore(&e.redo, &e.undo)
				default:
					offsets := make([]int, 0, len(e.text)+1)
					for i := range e.text {
						offsets = append(offsets, i)
					}
					offsets = append(offsets, len(e.text))
					a, b := offsets[rng.Intn(len(offsets))], offsets[rng.Intn(len(offsets))]
					if a > b {
						a, b = b, a
					}
					add := []string{"", "x", "same\nsame\n", "\r", "\n", "\r\n", "א", "\u2028", "\u0085", "\u2029", "\v", "\f"}[rng.Intn(12)]
					if mode == 2 {
						e.reset(e.text[:a] + add + e.text[b:])
					} else {
						e.record(editKind(1 + rng.Intn(3)))
						e.replace(a, b, add)
					}
				}
				normalized := strings.ReplaceAll(e.text, "\r\n", "\n")
				want := 1
				for _, r := range "\n\r\v\f\u0085\u2028\u2029" {
					want += strings.Count(normalized, string(r))
				}
				if len(e.lines.ids) != want || len(e.lines.ids) != hardBreaks(e.text)+1 || !slices.Equal(old, frozen) {
					t.Fatalf("step %d text %q IDs %v (want %d), old %v expected %v", step, e.text, e.lines.ids, want, old, frozen)
				}
				for i, id := range e.lines.ids {
					if id == 0 || retired[id] || slices.Contains(e.lines.ids[:i], id) {
						t.Fatalf("step %d reused ID %d", step, id)
					}
				}
				for _, id := range old {
					if !slices.Contains(e.lines.ids, id) {
						retired[id] = true
					}
				}
			}
		})
	}
}

func TestAccessibleComposedLineBoundaries(t *testing.T) {
	for _, endLine := range []string{"c", "d"} {
		t.Run("through "+endLine, func(t *testing.T) {
			value := "a\r\nb\u2028c\u2029d\ve\ff\u0085g\n"
			v := newView(func(*Cx) Element {
				return Div().Column().Child(TextArea("doc", value).OnChange(func(_ *Cx, s string) { value = s }).Width(160).Rows(3))
			})
			h := headless(t, v)
			h.Focus("doc")
			handler := (*platformHandler)(h.w)
			snapshot := func() platform.AccessibleText {
				var s platform.AccessibleText
				h.do(func() {
					var ok bool
					s, ok = handler.TextLines("doc")
					if !ok {
						t.Fatal("missing snapshot")
					}
				})
				return s
			}
			ids := func(s platform.AccessibleText) []uint64 {
				var result []uint64
				for i := range s.LineCount() {
					line := s.Line(i)
					if line.WrapIndex != 0 {
						t.Fatal("unexpected soft wrap")
					}
					result = append(result, line.ID)
				}
				return result
			}
			before := snapshot()
			old := ids(before)
			frozen := frozenTextLines(before)
			start, end := strings.Index(value, "b"), strings.Index(value, endLine)+1
			// Preedit normalizes LF to a space and allows Unicode hard breaks.
			h.do(func() { handler.SelectText(start, end); handler.Preedit("一\n二\u2028三\u2029四", len("一")) })
			h.Settle()
			first := snapshot()
			marked := ids(first)
			firstLines := frozenTextLines(first)
			if first.Text != value[:start]+"一 二\u2028三\u2029四"+value[end:] || !slices.Equal(marked[:2], old[:2]) {
				t.Fatalf("composition lost its starting line: %v -> %v", old, marked)
			}
			// The composed last fragment includes the original end line's suffix;
			// all later hard lines must keep their identities as well.
			endIndex := strings.Index("abcd", endLine)
			if !slices.Equal(marked[4:], old[endIndex+1:]) {
				t.Fatalf("changed following lines: %v -> %v", old, marked)
			}
			h.do(func() { handler.Preedit("甲\n乙\u2028丙\u2029丁", len("甲")) })
			h.Settle()
			updated := snapshot()
			if updated.Text != value[:start]+"甲 乙\u2028丙\u2029丁"+value[end:] || !slices.Equal(ids(updated), marked) {
				t.Fatalf("full marked-text update changed identities: %v -> %v", marked, ids(updated))
			}
			h.do(func() { handler.Preedit("", 0) })
			h.Settle()
			restored := snapshot()
			if restored.Text != before.Text || !slices.Equal(ids(restored), old) {
				t.Fatalf("cancel lost original lines %v", ids(restored))
			}
			for i := range restored.LineCount() {
				l, previous := restored.Line(i), before.Line(i)
				if l.Start != previous.Start || l.End != previous.End {
					t.Fatalf("cancel changed source range at line %d", i)
				}
			}
			if !reflect.DeepEqual(frozenTextLines(before), frozen) || !reflect.DeepEqual(frozenTextLines(first), firstLines) {
				t.Fatal("retained snapshot geometry changed")
			}
		})
	}
}

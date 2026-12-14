package accesskit

import (
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

func (m *mapper) updateSnapshot(root *platform.AXNode, text platform.AccessibleText) treeUpdate {
	return m.update(root, func(id string) (platform.AccessibleText, bool) { return text, id == text.ID })
}

func TestTextSnapshotRequestedByFocus(t *testing.T) {
	var m mapper
	field := editField("notes", true)
	button := &platform.AXNode{ID: "send", Role: "button", Focused: true}
	field.Focused = false
	calls := 0
	get := func(id string) (platform.AccessibleText, bool) {
		calls++
		if id != "notes" {
			t.Fatalf("unexpected text request for %q", id)
		}
		return platform.AccessibleText{ID: id}, true
	}
	m.update(windowTree(field, button), get)
	focused := *field
	focused.Focused = true
	u := m.update(windowTree(&focused), get)
	if calls != 1 || len(nodeWithID(t, u, m.id("notes")).children) != 1 {
		t.Fatalf("focused snapshot calls = %d, update = %+v", calls, u)
	}
}

func TestImmutableTextSourceUpdates(t *testing.T) {
	reads := 0
	text := platform.AccessibleText{ID: "notes", Text: "ab", Source: &platform.TextLineSource{
		Count: 1,
		At: func(int) platform.TextLine {
			reads++
			return platform.TextLine{End: 2, Clusters: []int{1, 1}, Width: 12, Height: 10}
		},
	}}
	var m mapper
	root := windowTree(editField(text.ID, true))
	m.updateSnapshot(root, text)
	field := m.id(text.ID)
	run := m.editor.children[0]
	initialReads := reads
	if u := m.updateSnapshot(root, text); len(u.nodes) != 0 || reads != initialReads {
		t.Fatalf("equivalent snapshot read %d lines and updated %d nodes", reads-initialReads, len(u.nodes))
	}

	text.Caret = 2
	u := m.updateSnapshot(root, text)
	if len(u.nodes) != 1 || nodeWithID(t, u, field).selection.focus.index != 2 || reads != initialReads {
		t.Fatalf("caret change read %d lines, update = %+v", reads-initialReads, u)
	}

	// Some text providers can describe the document without a selection.
	text.Anchor, text.Caret = -1, -1
	u = m.updateSnapshot(root, text)
	if n := nodeWithID(t, u, field); n.selection != nil || n.children[0] != run || reads != initialReads {
		t.Fatalf("absent selection became a caret or invalidated the text: %+v", n)
	}
	text.Anchor, text.Caret = 0, 2
	u = m.updateSnapshot(root, text)
	if n := nodeWithID(t, u, field); n.selection == nil || n.selection.focus.index != 2 || reads != initialReads {
		t.Fatalf("restored selection lost its range: %+v", n)
	}

	fieldChange := *root.Children[0]
	fieldChange.Label = "New label"
	root = windowTree(&fieldChange)
	u = m.updateSnapshot(root, text)
	n := nodeWithID(t, u, field)
	if reads != initialReads || n.label != fieldChange.Label || n.children[0] != run || n.selection.focus.index != 2 {
		t.Fatalf("semantic update lost cached editor state: %+v", n)
	}

	// The line source describes offsets and geometry; its shape can be
	// shared even when the document bytes change.
	text.Text = "ax"
	u = m.updateSnapshot(root, text)
	if n := nodeWithID(t, u, run); n.value != "ax" {
		t.Fatalf("stale run value %q", n.value)
	}

	narrow := *root
	narrow.W = 5
	u = m.updateSnapshot(&narrow, text)
	if got := nodeWithID(t, u, run).bounds; got != (rect{0, 0, 5, 10}) {
		t.Fatalf("ancestor clip left stale run bounds %+v", got)
	}
}

func TestSharedLineRangesFollowEditedPrefix(t *testing.T) {
	var m mapper
	field := editField("notes", true)
	root := windowTree(field)
	suffix := platform.TextLine{Clusters: []int{3}, WordStarts: []int{0}}
	snapshot := func(text string, first []int) platform.AccessibleText {
		last := suffix
		last.Start, last.End = len(text)-3, len(text)
		return platform.AccessibleText{ID: "notes", Text: text, Caret: len(text), Lines: []platform.TextLine{
			{End: last.Start, Clusters: first}, last,
		}}
	}
	m.updateSnapshot(root, snapshot("a\n猫", []int{1, 1}))
	suffixID := m.editor.children[1]
	const textValue = "新a\n猫"
	u := m.updateSnapshot(root, snapshot(textValue, []int{3, 1, 1}))
	if len(u.nodes) != 2 || nodeWithID(t, u, m.editor.field).value != textValue || nodeWithID(t, u, m.editor.children[0]).value != "新a\n" {
		t.Fatalf("prefix edit also published unchanged suffix: %+v", u)
	}
	p := textPosition{suffixID, 1}
	if offset, ok := m.editor.offset(p); !ok || offset != len("新a\n猫") || m.editor.position(offset) != p {
		t.Fatalf("cached suffix has stale document position: %+v -> %d (%t)", p, offset, ok)
	}
}

func TestEditorCompositionValue(t *testing.T) {
	for _, kind := range []string{"single", "multi", "password"} {
		t.Run(kind, func(t *testing.T) {
			var m mapper
			field := editField("input", kind == "multi")
			field.Secure = kind == "password"
			prefix := ""
			if field.Multiline {
				prefix = "a\n"
			}
			const suffix = "🚲"
			published := make(map[uint64]node)
			for _, step := range []struct{ name, composing, committed string }{
				{"initial", "", ""},
				{"insert", "ni", ""},
				{"replace at same caret", "na", ""},
				{"cancel", "", ""},
				{"convert", "你", ""},
				{"commit", "", "你"},
				{"compose again before blur", "好", "你"},
			} {
				semantic := *field
				semantic.Value = prefix + step.committed + suffix
				current := prefix + step.committed + step.composing
				doc := current + suffix
				text := platform.AccessibleText{ID: field.ID, Text: doc, Anchor: len(current), Caret: len(current)}
				start := 0
				for line := range strings.Lines(doc) {
					l := platform.TextLine{Start: start, End: start + len(line)}
					start = l.End
					for _, r := range line {
						l.Clusters = append(l.Clusters, utf8.RuneLen(r))
					}
					text.Lines = append(text.Lines, l)
				}
				u := m.updateSnapshot(windowTree(&semantic), text)
				for _, n := range u.nodes {
					published[n.id] = n
				}
				n := published[m.id(field.ID)]
				var runs strings.Builder
				var characters int
				for _, id := range n.children {
					run := published[id]
					var bytes int
					for _, size := range run.text.lengths {
						part := run.value[bytes : bytes+int(size)]
						characters += len(utf16.Encode([]rune(part)))
						bytes += int(size)
					}
					if bytes != len(run.value) {
						t.Fatalf("%s: character lengths describe %d bytes of %q", step.name, bytes, run.value)
					}
					runs.WriteString(run.value)
				}
				wantRuns := doc
				if field.Secure {
					wantRuns = strings.Repeat(passwordBullet, utf8.RuneCountInString(doc))
					if n.hasEditorValue || n.value != "" {
						t.Fatalf("%s: password field published a value", step.name)
					}
				} else if !n.hasEditorValue || n.value != doc {
					t.Fatalf("%s: field value %q, want %q", step.name, n.value, doc)
				}
				if runs.String() != wantRuns || characters != len(utf16.Encode([]rune(wantRuns))) {
					t.Fatalf("%s: runs contain %q, want %q", step.name, runs.String(), wantRuns)
				}
				if n.selection == nil || n.selection.focus != n.selection.anchor {
					t.Fatalf("%s: expected a collapsed selection", step.name)
				}
				if got, ok := m.editor.offset(n.selection.focus); !ok || got != len(current) {
					t.Fatalf("%s: caret at byte %d, want %d", step.name, got, len(current))
				}
			}
			blurred := *field
			blurred.Focused, blurred.Value = false, prefix+"你"+suffix
			u := m.updateSnapshot(windowTree(&blurred), platform.AccessibleText{})
			got := nodeWithID(t, u, m.id(field.ID))
			want := blurred.Value
			if field.Secure {
				want = ""
			}
			if got.hasEditorValue || got.value != want || got.selection != nil || len(got.children) != 0 {
				t.Fatalf("blur did not restore the semantic node: %+v", got)
			}
		})
	}
}

func TestVerticallyClippedTextRun(t *testing.T) {
	var m mapper
	root := windowTree(editField("notes", true))
	snapshot := func(y, width float32) platform.AccessibleText {
		return platform.AccessibleText{ID: "notes", Text: "x", Lines: []platform.TextLine{{
			End: 1, X: 2, Y: y, Width: width, Height: 12, Clusters: []int{1},
		}}}
	}
	first := m.updateSnapshot(root, snapshot(-15, 23))
	run := m.editor.children[0]
	if got := nodeWithID(t, first, run).bounds; got != (rect{2, 0, 2, 0}) {
		t.Fatalf("above viewport: %+v", got)
	}
	if u := m.updateSnapshot(root, snapshot(-15, 23.0078125)); len(u.nodes) != 0 {
		t.Fatalf("a clipped width change republished %d nodes", len(u.nodes))
	}
	if u := m.updateSnapshot(root, snapshot(-6, 23.0078125)); nodeWithID(t, u, run).bounds != (rect{2, 0, 25.0078125, 6}) {
		t.Fatal("partly visible run lost its real width")
	}
	if u := m.updateSnapshot(root, snapshot(120, 23)); nodeWithID(t, u, run).bounds != (rect{2, 100, 2, 100}) {
		t.Fatal("run below viewport lost its bottom-edge anchor")
	}
}

func stableLineSnapshot(ids ...uint64) platform.AccessibleText {
	s := platform.AccessibleText{ID: "doc"}
	for i, id := range ids {
		value := "x\n"
		lengths := []int{1, 1}
		if i == len(ids)-1 {
			value = "x"
			lengths = lengths[:1]
		}
		start := len(s.Text)
		s.Text += value
		s.Lines = append(s.Lines, platform.TextLine{ID: id, Start: start, End: len(s.Text), Clusters: lengths})
	}
	return s
}

func TestSelectionAcrossStableLineEdits(t *testing.T) {
	var m mapper
	root := windowTree(editField("doc", true))
	before := stableLineSnapshot(1, 2, 3)
	before.Anchor, before.Caret = 3, 3
	initial := m.updateSnapshot(root, before)
	originalField := nodeWithID(t, initial, m.editor.field)
	p := originalField.selection.focus
	if p != m.editor.position(3) {
		t.Fatalf("published selection: %+v", p)
	}
	req := actionRequest{action: actionSetTextSelection, target: m.editor.field, selection: &textSelection{p, p}}
	original, ok := m.action(req)
	if !ok || original.anchor != 3 || original.text != before.Text {
		t.Fatal(original, ok)
	}
	u := m.updateSnapshot(root, stableLineSnapshot(1, 4, 2, 3))
	if len(u.nodes) != 2 {
		t.Fatalf("insert published %d nodes, want field and inserted run", len(u.nodes))
	}
	current, ok := m.action(req)
	if !ok || current.anchor != 5 || m.editor.position(5) != p || original.anchor != 3 || original.text != before.Text || before.Line(1).Start != 2 {
		t.Fatalf("old and current selection: %+v / %+v", original, current)
	}
	// The retained original tree must still decode the same opaque position
	// as byte 3, while the current tree decodes it as byte 5.
	var oldOffset int
	for _, id := range originalField.children {
		run := nodeWithID(t, initial, id)
		if id == p.node {
			for _, size := range run.text.lengths[:p.index] {
				oldOffset += int(size)
			}
			break
		}
		oldOffset += len(run.value)
	}
	if oldOffset != 3 {
		t.Fatalf("retained tree resolved %+v to %d", p, oldOffset)
	}
	m.updateSnapshot(root, stableLineSnapshot(1, 4, 3))
	if _, ok = m.action(req); ok {
		t.Fatal("selection accepted for removed run")
	}
	m.updateSnapshot(root, stableLineSnapshot(1, 4, 5, 3))
	if _, ok = m.action(req); ok {
		t.Fatal("replacement reused removed run")
	}
}

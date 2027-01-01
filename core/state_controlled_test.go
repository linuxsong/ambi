package core

import (
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/text"
)

func TestControlledNotifyExcluding(t *testing.T) {
	var empty subList
	empty.notifyExcluding(nil, true, &nodeSubscriber{})
	if !empty.notifyNodeSubsOnly() {
		t.Fatal("empty subscriber list fell back to slow notification")
	}

	// Put one host first and the other last to exercise both sides of the spill.
	for _, count := range []int{inlineSubCap, inlineSubCap + 1, 17} {
		s := NewTextFieldState("before")
		textNodes, selNodes := make([]nodeSubscriber, count), make([]nodeSubscriber, count)
		for i := range count {
			s.textDep.src.subs.add(&textNodes[i])
			s.selDep.src.subs.add(&selNodes[i])
		}
		textHost, selHost := &textNodes[0], &selNodes[count-1]
		ec := editableCold{state: s, spec: EditableTextSpec{Controlled: ControlledText{Mode: ControlledTextExternal, Text: "x"}}}
		proj := ec.computeControlledProjection()
		tc, sc := s.commitControlledProjection(proj, &ec.strictBase, textHost, selHost)
		if !tc || !sc || s.text != "x" || s.sel != CollapsedSelection(1) {
			t.Fatalf("count=%d: commit returned (%t,%t) for %q, %+v", count, tc, sc, s.text, s.sel)
		}
		for i := range count {
			if (textNodes[i].state == computedDirty) != (i != 0) || (selNodes[i].state == computedDirty) != (i != count-1) {
				t.Fatalf("count=%d: wrong subscriber dirtied at index %d", count, i)
			}
		}
		if !s.Undo() || s.text != "before" || !s.Redo() || s.text != "x" {
			t.Fatalf("count=%d: controlled sync did not record a reversible change", count)
		}
		if textHost.state != computedDirty || selHost.state != computedDirty {
			t.Fatalf("count=%d: host subscriptions were lost", count)
		}
	}
}

func TestControlledNotifyMixedInline(t *testing.T) {
	s := NewTextFieldState("")
	textHost, selHost := &nodeSubscriber{}, &nodeSubscriber{}
	s.textDep.src.subs.add(textHost)
	s.selDep.src.subs.add(selHost)
	textReader, selReader, historyReader := &testSub{}, &testSub{}, &testSub{}
	s.textDep.src.subs.add(textReader)
	s.selDep.src.subs.add(selReader)
	s.historyDep.src.subs.add(historyReader)
	var reconciles int
	s.textDep.src.subs.add(&selectorCore{reconcileFn: func(*notifyPass, map[subscriber]struct{}) { reconciles++ }})
	ec := editableCold{state: s, spec: EditableTextSpec{Controlled: ControlledText{Mode: ControlledTextStrict, Text: "initial"}}}
	s.commitControlledProjection(ec.computeControlledProjection(), &ec.strictBase, textHost, selHost)
	if textReader.hits != 1 || selReader.hits != 1 || historyReader.hits != 0 || reconciles != 1 || s.PeekCanUndo() {
		t.Fatalf("initial notifications: text=%d selection=%d history=%d selector=%d", textReader.hits, selReader.hits, historyReader.hits, reconciles)
	}
	ec.spec.Controlled.Text = ""
	s.commitControlledProjection(ec.computeControlledProjection(), &ec.strictBase, textHost, selHost)
	if textReader.hits != 2 || selReader.hits != 2 || historyReader.hits != 1 || reconciles != 2 || !s.PeekCanUndo() {
		t.Fatalf("clear notifications: text=%d selection=%d history=%d selector=%d", textReader.hits, selReader.hits, historyReader.hits, reconciles)
	}
	if textHost.state != computedClean || selHost.state != computedClean {
		t.Fatal("host dirtied by controlled commit")
	}
}

func TestControlledRevertRestoresIndependentHistory(t *testing.T) {
	s := NewTextFieldState("")
	s.SetText("a")
	s.SetText("ab")
	s.Undo()
	ec := editableCold{state: s, spec: EditableTextSpec{Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"}}}
	ec.withStrictEditMutation(&Window{}, 1, s, func() bool {
		tc, _ := s.commitChange(strings.Repeat("x", undoMaxBytes+1), CollapsedSelection(0), editMergeNone)
		return tc
	})
	base := &ec.strictBase
	if s.historyClearRev != 0 || len(s.undo)+len(s.redo) != 0 || len(base.baseUndo) != 1 || len(base.baseRedo) != 1 {
		t.Fatal("budget eviction must preserve both baseline stacks without counting as a public clear")
	}
	s.commitControlledProjection(ec.computeControlledProjection(), base, nil, nil)
	if s.text != "a" || !slices.Equal(s.undo, base.baseUndo) || !slices.Equal(s.redo, base.baseRedo) ||
		s.undoBytes != base.baseUndoBytes || s.redoBytes != base.baseRedoBytes {
		t.Fatal("strict revert lost history")
	}
	if &s.undo[0] == &base.baseUndo[0] || &s.redo[0] == &base.baseRedo[0] || !s.Redo() || s.text != "ab" {
		t.Fatal("restored history shares baseline storage or no longer replays")
	}
}

func TestControlledRevertAffinityOnly(t *testing.T) {
	s := NewTextFieldState("a")
	s.affinity = text.AffinityBefore
	ec := editableCold{state: s, spec: EditableTextSpec{Controlled: ControlledText{Mode: ControlledTextStrict, Text: s.text}}}
	ec.withStrictEditMutation(&Window{}, 1, s, func() bool {
		tc, _ := s.commitChange("b", s.sel, editMergeNone)
		return tc
	})
	s.SetText("a")
	paste, rev, selVersion := s.pasteEditRev, s.textRev, s.selDep.src.version
	tc, sc := s.commitControlledProjection(ec.computeControlledProjection(), &ec.strictBase, nil, nil)
	if tc || !sc || s.affinity != text.AffinityBefore || s.selDep.src.version != selVersion+1 {
		t.Fatalf("affinity-only commit returned (%t,%t), affinity=%v", tc, sc, s.affinity)
	}
	if s.pasteEditRev != paste || s.textRev != rev {
		t.Fatal("affinity alone invalidated paste or recorded a diff")
	}
}

func TestControlledRewriteDiffAndHistoryHaveDifferentOrigins(t *testing.T) {
	for _, cleared := range []bool{false, true} {
		s := NewTextFieldState("ab")
		s.SetText("abc")
		s.SetSelection(CollapsedSelection(2))
		ec := editableCold{state: s, spec: EditableTextSpec{Controlled: ControlledText{Mode: ControlledTextStrict, Text: "abxyz"}}}
		ec.withStrictEditMutation(&Window{}, 1, s, func() bool {
			tc, _ := s.commitChange("abcd", CollapsedSelection(4), editMergeInsert)
			return tc
		})
		if cleared {
			s.ClearHistory()
			s.SetText("abcde")
		}
		rev, prevLen := s.textRev, len(s.text)
		s.commitControlledProjection(ec.computeControlledProjection(), &ec.strictBase, nil, nil)
		diffs, count, ok := s.diffsSince(rev)
		want := editDiffEntry{start: 2, oldEnd: prevLen, newEnd: 5}
		if !ok || count != 1 || diffs[0] != want || s.text != "abxyz" {
			t.Fatalf("clear=%t: backing document diff=%v, want %v", cleared, diffs[0], want)
		}
		if cleared {
			if s.historyClearRev != 1 || s.PeekCanUndo() || s.PeekCanRedo() {
				t.Fatal("a public clear must survive the rewrite")
			}
			continue
		}
		if !s.Undo() || s.text != "abc" || s.sel != CollapsedSelection(2) || !s.Undo() || s.text != "ab" {
			t.Fatal("undo must skip the unpublished edit and preserve earlier entries")
		}
	}
}

func TestControlledRevertRespectsMergeBarrier(t *testing.T) {
	for _, interrupt := range []bool{false, true} {
		s := NewTextFieldState("")
		s.commitChange("a", CollapsedSelection(1), editMergeInsert)
		ec := editableCold{state: s, spec: EditableTextSpec{Controlled: ControlledText{Mode: ControlledTextStrict, Text: s.text}}}
		ec.withStrictEditMutation(&Window{}, 1, s, func() bool {
			tc, _ := s.commitChange("ab", CollapsedSelection(2), editMergeInsert)
			return tc
		})
		if interrupt {
			s.SetText("a")
		}
		s.commitControlledProjection(ec.computeControlledProjection(), &ec.strictBase, nil, nil)
		s.commitChange("ac", CollapsedSelection(2), editMergeInsert)
		want := ""
		if interrupt {
			want = "a"
		}
		if !s.Undo() || s.text != want {
			t.Fatalf("interrupted=%t: undo returned %q, want %q", interrupt, s.text, want)
		}
	}
}

func TestControlledMergeRevisions(t *testing.T) {
	s := NewTextFieldState("a")
	s.commitChange("ab", CollapsedSelection(2), editMergeInsert)
	s.commitChange("ab", s.sel, editMergeNone)
	if s.coalesceBreakRev != 0 || s.lastMerge != editMergeInsert {
		t.Fatal("no-op commit broke a typing run")
	}
	s.commitChange("ab", CollapsedSelection(0), editMergeNone)
	s.SetText("abc")
	s.Undo()
	s.Redo()
	s.ClearHistory()
	if s.coalesceBreakRev != 5 || s.historyClearRev != 1 {
		t.Fatalf("got merge breaks=%d clears=%d, want 5 and 1", s.coalesceBreakRev, s.historyClearRev)
	}
}

func TestControlledOracleMismatch(t *testing.T) {
	s := NewTextFieldState("a")
	newNode := func() *RenderNode {
		ec := &editableCold{
			state:             s,
			spec:              EditableTextSpec{Controlled: ControlledText{Mode: ControlledTextExternal, Text: "a"}},
			controlledTracked: true,
			controlledState:   s,
			lastControlled:    ControlledText{Mode: ControlledTextExternal, Text: "a"},
		}
		return &RenderNode{cold: &nodeCold{editable: ec}}
	}
	if err := compareNodeEditable("controlled", newNode(), newNode()); err != nil {
		t.Fatalf("equal controlled state failed comparison: %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*editableCold)
	}{
		{"controlledTracked", func(ec *editableCold) { ec.controlledTracked = false }},
		{"controlledState", func(ec *editableCold) { ec.controlledState = nil }},
		{"specControlled", func(ec *editableCold) { ec.spec.Controlled.Text = "b" }},
		{"lastControlled", func(ec *editableCold) { ec.lastControlled.Text = "b" }},
		{"proj", func(ec *editableCold) { ec.proj.kind = controlledProjSync }},
		{"strictBase", func(ec *editableCold) { ec.strictBase.active = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main, ref := newNode(), newNode()
			tc.mutate(ref.cold.editable)
			err := compareNodeEditable("controlled", main, ref)
			if err == nil || !strings.Contains(err.Error(), "controlled editable mismatch") {
				t.Fatalf("controlled mismatch error = %v", err)
			}
		})
	}
}

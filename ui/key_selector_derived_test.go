package ui

import (
	"fmt"
	"testing"
)

func TestKeySelectorAsDerivedDependency(t *testing.T) {
	var selected Value[SelectedKey[int]]
	selected.Set(mustSelectedKeyValue(t, 0))
	var show Value[bool]
	show.Set(true)
	s := NewKeySelector(&selected)
	d := Derive(func(at ReadContext) bool { return s.IsSelected(at, 1) })
	root := newView(func(cx *Cx) Element {
		if show.Get(cx) {
			return Text(fmt.Sprint(d.Get(cx))).ID("result")
		}
		return Div()
	})
	h := headless(t, root)
	assertDerivedText(t, h.w, "result", "false")
	h.Run(func(*App) { mustSelectKey(t, &selected, 1) })
	assertDerivedText(t, h.w, "result", "true")
	h.Run(func(*App) { show.Set(false) })
	if s.entries != nil || s.downstream != nil || s.node.source.hasReaders() || selected.source.hasReaders() {
		t.Fatal("derived reader retained selector dependencies")
	}
	h.Run(func(*App) { mustSelectKey(t, &selected, 2) })
	var value bool
	h.Run(func(*App) { value = d.Get(&Cx{w: h.w}) })
	if value {
		t.Fatal("unobserved derived returned a stale selector result")
	}
	h.Run(func(*App) { show.Set(true) })
	assertDerivedText(t, h.w, "result", "false")
	h.Run(func(*App) { mustSelectKey(t, &selected, 1) })
	assertDerivedText(t, h.w, "result", "true")
	noErrors(t, h)
}

func TestKeySelectorSleepingDerivedRejoinsCanonicalKey(t *testing.T) {
	var selected Value[SelectedKey[int]]
	selected.Set(mustSelectedKeyValue(t, 0))
	var showDerived, showDirect Value[bool]
	showDerived.Set(true)
	s := NewKeySelector(&selected)
	d := Derive(func(at ReadContext) bool { return s.IsSelected(at, 0) })
	h := headless(t, newView(func(cx *Cx) Element {
		root := Div().Column()
		if showDerived.Get(cx) {
			root.Child(Text(fmt.Sprint(d.Get(cx))).ID("derived"))
		}
		if showDirect.Get(cx) {
			root.Child(Text(fmt.Sprint(s.IsSelected(cx, 0))).ID("direct"))
		}
		return root
	}))
	assertDerivedText(t, h.w, "derived", "true")
	old := s.entries[0]
	h.Run(func(*App) { showDerived.Set(false) })
	if s.entries != nil || s.downstream != nil || selected.source.hasReaders() {
		t.Fatal("sleeping Derived kept its key registered")
	}
	h.Run(func(*App) { mustSelectKey(t, &selected, 1); showDirect.Set(true) })
	canonical := s.entries[0]
	if canonical == nil || canonical == old {
		t.Fatal("the direct reader did not create a new canonical entry")
	}
	h.Run(func(*App) { showDerived.Set(true) })
	assertDerivedText(t, h.w, "derived", "false")
	if s.entries[0] != canonical || valueSubscriberCount(&canonical.source) != 2 || old.source.hasReaders() {
		t.Fatal("reactivated Derived did not join the live key entry")
	}
	h.Run(func(*App) { mustSelectKey(t, &selected, 0) })
	assertDerivedText(t, h.w, "direct", "true")
	assertDerivedText(t, h.w, "derived", "true")
	noErrors(t, h)
}

func TestKeySelectorDerivedEventReadBeforeTrackedRead(t *testing.T) {
	var selected Value[SelectedKey[int]]
	s := NewKeySelector(&selected)
	d := Derive(func(at ReadContext) bool { return s.IsSelected(at, 1) })
	var show Value[bool]
	h := headless(t, newView(func(cx *Cx) Element {
		if show.Get(cx) {
			return Text(fmt.Sprint(d.Get(cx))).ID("result")
		}
		return Text("off")
	}))
	// Populate the downstream Derived cache in an untracked event context before
	// any tracked window read has bound the selector or upstream Value.
	var initial bool
	h.Run(func(*App) {
		initial = d.Get(&Cx{w: h.w})
	})
	if initial {
		t.Fatal("unselected key reported true")
	}
	if s.node.source.app.Load() != nil || selected.source.app.Load() != nil {
		t.Fatal("untracked read bound selector or upstream Value")
	}
	// First tracked read promotes and activates the graph without missing bindings.
	h.Run(func(*App) { show.Set(true) })
	assertDerivedText(t, h.w, "result", "false")
	h.Run(func(*App) { mustSelectKey(t, &selected, 1) })
	assertDerivedText(t, h.w, "result", "true")
	h.Run(func(*App) { selected.Set(SelectedKey[int]{}) })
	assertDerivedText(t, h.w, "result", "false")
	noErrors(t, h)
}

func TestKeySelectorDerivedFailureKeepsRepairableReads(t *testing.T) {
	var key Value[int]
	var selected Value[SelectedKey[int]]
	selected.Set(mustSelectedKeyValue(t, 0))
	s := NewKeySelector(&selected)
	d := Derive(func(at ReadContext) bool {
		k := key.Get(at)
		result := s.IsSelected(at, k)
		if k == 1 {
			panic("failed downstream selector computation")
		}
		return result
	})
	h := headless(t, newView(func(cx *Cx) Element {
		return Text(fmt.Sprint(d.Get(cx))).ID("result")
	}))
	before := h.w.presented
	h.Run(func(*App) { key.Set(1) })
	if h.w.presented != before || len(h.Errors()) == 0 {
		t.Fatal("a failed downstream computation presented a frame")
	}
	if s.entries[0] == nil || s.entries[1] == nil || s.entries[0].staged != 0 || s.entries[1].staged != 0 {
		t.Fatal("the failed computation lost repair edges or retained staging")
	}
	h.Run(func(*App) { key.Set(2); mustSelectKey(t, &selected, 2) })
	assertDerivedText(t, h.w, "result", "true")
	if len(s.entries) != 1 || s.entries[2] == nil {
		t.Fatal("successful recovery did not replace failed dependencies")
	}
}

func TestKeySelectorCycleKeepsPriorWindowReads(t *testing.T) {
	var cycle Value[bool]
	var selector *KeySelector[int]
	input := Derive(func(at ReadContext) SelectedKey[int] {
		if cycle.Get(at) && selector.IsSelected(at, 1) {
			return SelectedKey[int]{key: 1, present: true}
		}
		return SelectedKey[int]{key: 0, present: true}
	})
	selector = NewKeySelector(input)
	h := headless(t, newView(func(cx *Cx) Element {
		return Text(fmt.Sprint(selector.IsSelected(cx, 0))).ID("result")
	}))
	noErrors(t, h)
	before := h.w.presented
	entry := selector.entries[0]
	h.Run(func(*App) { cycle.Set(true) })
	if h.w.presented != before || len(h.Errors()) == 0 {
		t.Fatal("a selector cycle did not preserve the previous frame")
	}
	if len(selector.entries) != 1 || selector.entries[0] != entry || selector.downstream != nil {
		t.Fatal("the cyclic attempt damaged the committed dependencies")
	}
	h.Run(func(*App) { cycle.Set(false) })
	assertDerivedText(t, h.w, "result", "true")
}

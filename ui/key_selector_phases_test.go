package ui

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestKeySelectorCanvasRepaintAndRelease(t *testing.T) {
	var selected Value[SelectedKey[int]]
	selected.Set(mustSelectedKeyValue(t, 0))
	var show Value[bool]
	show.Set(true)
	s := NewKeySelector(&selected)
	h := headless(t, newView(func(cx *Cx) Element {
		if !show.Get(cx) {
			return Div()
		}
		return Canvas(func(p *Painter) {
			color := RGB(0)
			if s.IsSelected(p, 0) {
				color = RGB(0xff0000)
			}
			p.FillRect(0, 0, 20, 20, color)
		}).Size(20)
	}))
	noErrors(t, h)
	oldScene, oldLayouts := h.w.presented.scene, h.w.layouts
	h.Run(func(*App) { mustSelectKey(t, &selected, 1) })
	noErrors(t, h)
	if h.w.layouts != oldLayouts || !h.w.presented.repainted || reflect.DeepEqual(oldScene, h.w.presented.scene) {
		t.Fatal("selection read in Canvas did not produce a repaint-only scene change")
	}
	h.do(func() {
		w, probe := h.w, &webFrameProbe{}
		w.plat, w.surface = probe, probe
		defer func() { w.plat, w.surface = nil, nil }()
		before := w.presented
		mustSelectKey(t, &selected, 0)
		mustSelectKey(t, &selected, 1)
		if w.needsFrame {
			t.Fatal("pending selection stabilization requested a rebuild")
		}
		probe.nextError = errSkipped
		handler := (*platformHandler)(w)
		handler.Frame(platform.FrameInfo{ContentLost: true})
		if w.presented != before || !w.visualStale || probe.renders != 1 {
			t.Fatal("coalesced selection changes did not replay the committed Canvas scene after content loss")
		}
		handler.Frame(platform.FrameInfo{})
		if w.presented != before || w.visualStale || probe.renders != 2 {
			t.Fatal("the Canvas replay did not clear the stale frame without rebuilding")
		}
	})
	h.Run(func(*App) { show.Set(false) })
	if s.entries != nil || s.windows != nil || selected.source.hasReaders() || h.w.app.values.hasPendingDerived() {
		t.Fatal("removed Canvas retained selection state")
	}
	noErrors(t, h)
}

func TestKeySelectorVirtualRowsReleaseOffscreenKeys(t *testing.T) {
	var selected Value[SelectedKey[int]]
	selected.Set(mustSelectedKeyValue(t, 0))
	s := NewKeySelector(&selected)
	items := make([]int, 1000)
	for i := range items {
		items[i] = i
	}
	h := headless(t, newView(func(*Cx) Element {
		return List("list", Slice(items, func(i int) string { return fmt.Sprint(i) }),
			func(cx *Cx, key int, _ int) Element {
				return Text(fmt.Sprint(s.IsSelected(cx, key))).ID("selected")
			}).RowHeight(20).Height(120)
	}))
	noErrors(t, h)
	assertDerivedText(t, h.w, "list/0/selected", "true")
	sizeBefore := len(s.entries)
	if sizeBefore == 0 || sizeBefore >= len(items) {
		t.Fatalf("expected only visible keys, got %d", sizeBefore)
	}
	vlMust(t, h.Scroll("list", 1e9))
	noErrors(t, h)
	assertDerivedText(t, h.w, "list/999/selected", "false")
	if s.entries[0] != nil || s.entries[999] == nil {
		t.Fatal("scrolling did not replace the tracked key range")
	}
	h.Run(func(*App) { mustSelectKey(t, &selected, 999) })
	assertDerivedText(t, h.w, "list/999/selected", "true")
	noErrors(t, h)
}

func TestKeySelectorApplicationOwnership(t *testing.T) {
	var left, right Value[SelectedKey[int]]
	left.Set(mustSelectedKeyValue(t, 0))
	right.Set(mustSelectedKeyValue(t, 0))
	a, b := NewKeySelector(&left), NewKeySelector(&right)
	root := func(s *KeySelector[int]) View {
		return newView(func(cx *Cx) Element { return Text(fmt.Sprint(s.IsSelected(cx, 0))).ID("selected") })
	}
	one, two := headless(t, root(a)), headless(t, root(b))
	one.Run(func(*App) { mustSelectKey(t, &left, 1) })
	assertDerivedText(t, one.w, "selected", "false")
	assertDerivedText(t, two.w, "selected", "true")
	noErrors(t, one)
	noErrors(t, two)

	foreign := headless(t, root(a))
	errs := foreign.Errors()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "another application") {
		t.Fatalf("reading a selector from another application: %v", errs)
	}
	if len(a.windows) != 1 || len(a.entries) != 1 {
		t.Fatal("a foreign read registered selector dependencies")
	}
}

func TestKeySelectorVerificationModes(t *testing.T) {
	t.Run("IncrementalDetectsMissedPush", func(t *testing.T) {
		var selected Value[SelectedKey[int]]
		selected.Set(mustSelectedKeyValue(t, 0))
		s := NewKeySelector(&selected)
		child := newView(func(cx *Cx) Element { return Text(fmt.Sprint(s.IsSelected(cx, 0))).ID("result") })
		h := NewHeadless(newView(func(*Cx) Element { return Div().Child(Embed(child)) }), HeadlessOptions{verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		old := h.w.presented
		h.Run(func(*App) { selected.value = mustSelectedKeyValue(t, 1); h.w.markDirty() })
		if len(h.Errors()) == 0 || h.w.presented != old {
			t.Fatalf("missed push escaped incremental verification: %v", h.Errors())
		}
	})

	t.Run("NotifyDetectsMissedPush", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		var selected, pulse Value[SelectedKey[int]]
		selected.Set(mustSelectedKeyValue(t, 0))
		s := NewKeySelector(&selected)
		child := newView(func(cx *Cx) Element { return Text(fmt.Sprint(s.IsSelected(cx, 0))).ID("result") })
		sibling := newView(func(cx *Cx) Element {
			k, _ := pulse.Get(cx).Key()
			return Text(fmt.Sprint(k))
		})
		h := NewHeadless(newView(func(*Cx) Element { return Div().Child(Embed(child), Embed(sibling)) }), HeadlessOptions{verifyNotify: true})
		defer h.Close()
		noErrors(t, h)
		h.Run(func(*App) {
			selected.value = mustSelectedKeyValue(t, 1)
			mustSelectKey(t, &pulse, 1)
		})
		if len(h.Errors()) == 0 {
			t.Fatal("missed push escaped Notify verification")
		}
	})

	t.Run("NotifyDetectsUnobservedSourceChangeOnReuse", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		untrackedKey := 1
		var pulse Value[int]
		s := NewKeySelector[int](customKeySource[int]{fn: func(ReadContext) SelectedKey[int] {
			return SelectedKey[int]{key: untrackedKey, present: true}
		}})
		child := newView(func(cx *Cx) Element {
			// Key 0 stays false before and after untrackedKey changes 1 -> 2,
			// so outputDiff alone would miss it without reportMissingDerived.
			return Text(fmt.Sprint(s.IsSelected(cx, 0))).ID("result")
		})
		sibling := newView(func(cx *Cx) Element { return Text(fmt.Sprint(pulse.Get(cx))) })
		h := NewHeadless(newView(func(*Cx) Element { return Div().Child(Embed(child), Embed(sibling)) }), HeadlessOptions{verifyNotify: true})
		defer h.Close()
		noErrors(t, h)
		h.Run(func(*App) {
			untrackedKey = 2
			pulse.Set(1)
		})
		var reported bool
		for _, err := range h.Errors() {
			if strings.Contains(strings.ToLower(err.Error()), "derived") {
				reported = true
			}
		}
		if !reported {
			t.Fatalf("unobserved source mutation escaped Notify reuse audit: %v", h.Errors())
		}
	})
}

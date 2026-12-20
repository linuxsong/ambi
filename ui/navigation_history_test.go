package ui

import (
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unsafe"
)

func TestNavigationHistoryZeroValue(t *testing.T) {
	var h NavigationHistory[int]
	if got := h.Current(); got != 0 {
		t.Fatalf("zero Current() = %d, want 0", got)
	}
	if h.CanGoBack() || h.CanGoForward() {
		t.Fatalf("zero CanGoBack=%v CanGoForward=%v, want false/false", h.CanGoBack(), h.CanGoForward())
	}
	if h.Back() || h.Forward() {
		t.Fatal("zero Back()/Forward() returned true")
	}
	if got := h.Current(); got != 0 || h.CanGoBack() || h.CanGoForward() {
		t.Fatalf("state mutated after failed Back/Forward: cur=%d back=%v fwd=%v", got, h.CanGoBack(), h.CanGoForward())
	}

	h.Push(10)
	if h.Current() != 10 || !h.CanGoBack() || h.CanGoForward() {
		t.Fatalf("after Push(10): cur=%d back=%v fwd=%v", h.Current(), h.CanGoBack(), h.CanGoForward())
	}
	if !h.Back() || h.Current() != 0 || h.CanGoBack() || !h.CanGoForward() {
		t.Fatalf("after Back(): cur=%d back=%v fwd=%v", h.Current(), h.CanGoBack(), h.CanGoForward())
	}

	var r NavigationHistory[string]
	r.Replace("/home")
	if r.Current() != "/home" || r.CanGoBack() || r.CanGoForward() {
		t.Fatalf("after zero Replace: cur=%q back=%v fwd=%v", r.Current(), r.CanGoBack(), r.CanGoForward())
	}
	r.Push("/settings")
	if !r.Back() || r.Current() != "/home" || r.CanGoBack() {
		t.Fatalf("after Replace+Push+Back: cur=%q back=%v", r.Current(), r.CanGoBack())
	}

	var z NavigationHistory[string]
	z.Reset("/root")
	if z.Current() != "/root" || z.CanGoBack() || z.CanGoForward() {
		t.Fatalf("after zero Reset: cur=%q back=%v fwd=%v", z.Current(), z.CanGoBack(), z.CanGoForward())
	}
}

func TestNavigationHistoryNewAndReset(t *testing.T) {
	h := NewNavigationHistory("/home")
	if h.Current() != "/home" || h.CanGoBack() || h.CanGoForward() {
		t.Fatalf("NewNavigationHistory: cur=%q back=%v fwd=%v", h.Current(), h.CanGoBack(), h.CanGoForward())
	}
	if h.Back() || h.Forward() {
		t.Fatal("NewNavigationHistory initial Back/Forward succeeded")
	}

	h.Push("/docs")
	h.Push("/docs/api")
	if !h.Back() || h.Current() != "/docs" || !h.CanGoBack() || !h.CanGoForward() {
		t.Fatalf("mid state: cur=%q back=%v fwd=%v", h.Current(), h.CanGoBack(), h.CanGoForward())
	}

	h.Reset("/workspace-2")
	if h.Current() != "/workspace-2" || h.CanGoBack() || h.CanGoForward() {
		t.Fatalf("after Reset: cur=%q back=%v fwd=%v", h.Current(), h.CanGoBack(), h.CanGoForward())
	}
	if h.Back() || h.Forward() {
		t.Fatal("Reset left non-empty back/forward stack")
	}

	h.Push("/workspace-2/files")
	if h.Current() != "/workspace-2/files" || !h.CanGoBack() || h.CanGoForward() {
		t.Fatalf("after Push post-Reset: cur=%q back=%v fwd=%v", h.Current(), h.CanGoBack(), h.CanGoForward())
	}
	if !h.Back() || h.Current() != "/workspace-2" {
		t.Fatalf("after Back post-Reset: cur=%q", h.Current())
	}
}

func TestNavigationHistoryPushBackForwardReplace(t *testing.T) {
	h := NewNavigationHistory("a")
	h.Push("b")
	h.Push("c")
	h.Push("c") // equal consecutive values are pushed without deduplication
	if h.Current() != "c" || !h.CanGoBack() || h.CanGoForward() {
		t.Fatalf("after pushes: cur=%q back=%v fwd=%v", h.Current(), h.CanGoBack(), h.CanGoForward())
	}

	// Walk back to the beginning, then past it.
	for _, want := range []string{"c", "b", "a"} {
		if !h.Back() || h.Current() != want {
			t.Fatalf("Back() -> cur=%q, want %q", h.Current(), want)
		}
	}
	if h.CanGoBack() || h.Back() || h.Current() != "a" {
		t.Fatalf("Back past beginning: cur=%q back=%v", h.Current(), h.CanGoBack())
	}

	// Replace at start preserves forward stack.
	h.Replace("a2")
	if h.Current() != "a2" || h.CanGoBack() || !h.CanGoForward() {
		t.Fatalf("Replace at start: cur=%q back=%v fwd=%v", h.Current(), h.CanGoBack(), h.CanGoForward())
	}

	// Forward into middle, then Replace in middle preserves both stacks.
	if !h.Forward() || h.Current() != "b" {
		t.Fatalf("Forward to b: cur=%q", h.Current())
	}
	h.Replace("b2")
	if h.Current() != "b2" || !h.CanGoBack() || !h.CanGoForward() {
		t.Fatalf("Replace in middle: cur=%q back=%v fwd=%v", h.Current(), h.CanGoBack(), h.CanGoForward())
	}

	// Pushing from middle clears the forward stack.
	h.Push("d")
	if h.Current() != "d" || !h.CanGoBack() || h.CanGoForward() || h.Forward() {
		t.Fatalf("Push from middle: cur=%q back=%v fwd=%v", h.Current(), h.CanGoBack(), h.CanGoForward())
	}

	// Replace at end preserves back stack.
	h.Replace("d2")
	if h.Current() != "d2" || !h.CanGoBack() || h.CanGoForward() {
		t.Fatalf("Replace at end: cur=%q back=%v fwd=%v", h.Current(), h.CanGoBack(), h.CanGoForward())
	}

	// Verify full path back and forward to the end boundary.
	for _, want := range []string{"b2", "a2"} {
		if !h.Back() || h.Current() != want {
			t.Fatalf("Back after Replace -> cur=%q, want %q", h.Current(), want)
		}
	}
	if h.Back() || h.Current() != "a2" {
		t.Fatalf("extra Back at start: cur=%q", h.Current())
	}
	for _, want := range []string{"b2", "d2"} {
		if !h.Forward() || h.Current() != want {
			t.Fatalf("Forward after Replace -> cur=%q, want %q", h.Current(), want)
		}
	}
	if h.CanGoForward() || h.Forward() || h.Current() != "d2" {
		t.Fatalf("Forward past end: cur=%q fwd=%v", h.Current(), h.CanGoForward())
	}
}

func TestNavigationHistoryClearsDiscardedEntries(t *testing.T) {
	v1, v2, v3, v4 := 1, 2, 3, 4
	h := NewNavigationHistory(&v1)
	h.Push(&v2)
	h.Push(&v3)

	if !h.Back() || !h.Back() {
		t.Fatal("failed to walk back")
	}
	backing := h.entries[:cap(h.entries)]
	h.Push(&v4)
	for i := len(h.entries); i < len(backing); i++ {
		if backing[i].value != nil || backing[i].id != 0 {
			t.Fatalf("truncated forward slot %d not cleared: %+v", i, backing[i])
		}
	}

	oldBacking := h.entries[:cap(h.entries)]
	v5 := 5
	h.Reset(&v5)
	for i, p := range oldBacking {
		if p.value != nil || p.id != 0 {
			t.Fatalf("slot %d not cleared on Reset: %+v", i, p)
		}
	}
	if h.Current() != &v5 {
		t.Fatalf("after Reset: Current() = %v, want %v", h.Current(), &v5)
	}
}

func TestNavigationHistoryTypes(t *testing.T) {
	t.Run("struct", func(t *testing.T) {
		type route struct {
			name string
			id   int
		}
		var h NavigationHistory[route]
		if h.Current() != (route{}) {
			t.Fatalf("zero struct: %+v", h.Current())
		}
		h.Replace(route{name: "home", id: 1})
		h.Push(route{name: "item", id: 42})
		if h.Current() != (route{name: "item", id: 42}) {
			t.Fatalf("after Push: %+v", h.Current())
		}
		if !h.Back() || h.Current() != (route{name: "home", id: 1}) {
			t.Fatalf("after Back: %+v", h.Current())
		}
	})

	t.Run("pointer", func(t *testing.T) {
		type doc struct{ title string }
		a, b := &doc{title: "A"}, &doc{title: "B"}
		var h NavigationHistory[*doc]
		if h.Current() != nil {
			t.Fatalf("zero pointer: %v", h.Current())
		}
		h.Push(a)
		h.Push(b)
		if !h.Back() || h.Current() != a {
			t.Fatalf("back to a: %v", h.Current())
		}
		if !h.Back() || h.Current() != nil {
			t.Fatalf("back to nil: %v", h.Current())
		}
		if !h.Forward() || h.Current() != a {
			t.Fatalf("forward to a: %v", h.Current())
		}
	})

	t.Run("interface", func(t *testing.T) {
		var h NavigationHistory[fmt.Stringer]
		if h.Current() != nil {
			t.Fatalf("zero interface: %v", h.Current())
		}
		p1 := navPageA{id: 1}
		p2 := navPageB{slug: "about"}
		h.Replace(p1)
		h.Push(p2)
		if h.Current().String() != "B:about" {
			t.Fatalf("current = %v", h.Current())
		}
		if !h.Back() || h.Current().String() != "A:1" {
			t.Fatalf("back = %v", h.Current())
		}
		if !h.Forward() || h.Current().String() != "B:about" {
			t.Fatalf("forward = %v", h.Current())
		}
	})
}

type navPageA struct{ id int }

func (p navPageA) String() string { return fmt.Sprintf("A:%d", p.id) }

type navPageB struct{ slug string }

func (p navPageB) String() string { return "B:" + p.slug }

func TestNavigationHistoryLayoutSize(t *testing.T) {
	if off := unsafe.Offsetof(NavigationHistory[int]{}.entries); off != 0 {
		t.Fatalf("offsetof NavigationHistory[int].entries = %d, want 0 (leading noCopy added padding)", off)
	}
	if got := unsafe.Sizeof(NavigationHistory[int]{}); got > 96 {
		t.Fatalf("sizeof NavigationHistory[int] = %d, want <= 96", got)
	}
	if off := unsafe.Offsetof(NavigationHistory[[]string]{}.entries); off != 0 {
		t.Fatalf("offsetof NavigationHistory[[]string].entries = %d, want 0", off)
	}
	if got := unsafe.Sizeof(NavigationHistory[[]string]{}); got > 96 {
		t.Fatalf("sizeof NavigationHistory[[]string] = %d, want <= 96", got)
	}
}

func TestNavigationHistoryMaxEntries(t *testing.T) {
	t.Run("unlimited by default", func(t *testing.T) {
		h := NewNavigationHistory(0)
		for i := 1; i <= 300; i++ {
			h.Push(i)
		}
		if h.Current() != 300 {
			t.Fatalf("Current() = %d, want 300", h.Current())
		}
		for i := 299; i >= 0; i-- {
			if !h.Back() || h.Current() != i {
				t.Fatalf("Back() -> %d, want %d", h.Current(), i)
			}
		}
		if h.CanGoBack() {
			t.Fatal("expected CanGoBack() == false at start")
		}
	})

	t.Run("cap 3 drops oldest on push", func(t *testing.T) {
		h := NewNavigationHistory("a")
		h.SetMaxEntries(3)
		h.Push("b")
		h.Push("c")
		h.Push("d")
		h.Push("e")
		if h.Current() != "e" || !h.CanGoBack() || h.CanGoForward() {
			t.Fatalf("after pushes: cur=%q back=%v fwd=%v", h.Current(), h.CanGoBack(), h.CanGoForward())
		}
		for _, want := range []string{"d", "c"} {
			if !h.Back() || h.Current() != want {
				t.Fatalf("Back() -> %q, want %q", h.Current(), want)
			}
		}
		if h.CanGoBack() || h.Back() || h.Current() != "c" {
			t.Fatalf("expected oldest dropped before 'c', cur=%q canBack=%v", h.Current(), h.CanGoBack())
		}
		for _, want := range []string{"d", "e"} {
			if !h.Forward() || h.Current() != want {
				t.Fatalf("Forward() -> %q, want %q", h.Current(), want)
			}
		}
		if h.CanGoForward() {
			t.Fatal("expected CanGoForward() == false at end")
		}
	})

	t.Run("cap 1 zero value and initialized", func(t *testing.T) {
		var z NavigationHistory[string]
		z.SetMaxEntries(1)
		z.Push("/a")
		if z.Current() != "/a" || z.CanGoBack() || z.CanGoForward() {
			t.Fatalf("zero + SetMaxEntries(1) + Push: cur=%q back=%v fwd=%v", z.Current(), z.CanGoBack(), z.CanGoForward())
		}
		z.Push("/b")
		if z.Current() != "/b" || z.CanGoBack() || z.CanGoForward() {
			t.Fatalf("zero second Push: cur=%q back=%v fwd=%v", z.Current(), z.CanGoBack(), z.CanGoForward())
		}

		h := NewNavigationHistory("/home")
		h.SetMaxEntries(1)
		h.Push("/docs")
		if h.Current() != "/docs" || h.CanGoBack() || h.CanGoForward() {
			t.Fatalf("init + SetMaxEntries(1) + Push: cur=%q back=%v fwd=%v", h.Current(), h.CanGoBack(), h.CanGoForward())
		}
	})

	t.Run("dynamic shrink from middle keeps current", func(t *testing.T) {
		makeSample := func() *NavigationHistory[string] {
			h := NewNavigationHistory("a")
			h.Push("b")
			h.Push("c")
			h.Push("d")
			h.Push("e")
			if !h.Back() || !h.Back() || h.Current() != "c" {
				t.Fatalf("setup cur=%q", h.Current())
			}
			return h
		}

		// Drop oldest back entry: [b, c, d, e], current at c.
		h4 := makeSample()
		h4.SetMaxEntries(4)
		if h4.Current() != "c" {
			t.Fatalf("SetMaxEntries(4) cur=%q, want c", h4.Current())
		}
		if !h4.Back() || h4.Current() != "b" || h4.CanGoBack() {
			t.Fatalf("SetMaxEntries(4) back: cur=%q canBack=%v", h4.Current(), h4.CanGoBack())
		}
		for _, want := range []string{"c", "d", "e"} {
			if !h4.Forward() || h4.Current() != want {
				t.Fatalf("SetMaxEntries(4) fwd -> %q, want %q", h4.Current(), want)
			}
		}

		// Drop all back entries: [c, d, e], current at c.
		h3 := makeSample()
		h3.SetMaxEntries(3)
		if h3.Current() != "c" || h3.CanGoBack() || !h3.CanGoForward() {
			t.Fatalf("SetMaxEntries(3) cur=%q back=%v fwd=%v", h3.Current(), h3.CanGoBack(), h3.CanGoForward())
		}
		for _, want := range []string{"d", "e"} {
			if !h3.Forward() || h3.Current() != want {
				t.Fatalf("SetMaxEntries(3) fwd -> %q, want %q", h3.Current(), want)
			}
		}

		// Drop back entries and farthest forward entry: [c, d], current at c.
		h2 := makeSample()
		h2.SetMaxEntries(2)
		if h2.Current() != "c" || h2.CanGoBack() || !h2.CanGoForward() {
			t.Fatalf("SetMaxEntries(2) cur=%q back=%v fwd=%v", h2.Current(), h2.CanGoBack(), h2.CanGoForward())
		}
		if !h2.Forward() || h2.Current() != "d" || h2.CanGoForward() {
			t.Fatalf("SetMaxEntries(2) fwd -> %q canFwd=%v", h2.Current(), h2.CanGoForward())
		}

		// Shrink to 1: [c] only.
		h1 := makeSample()
		h1.SetMaxEntries(1)
		if h1.Current() != "c" || h1.CanGoBack() || h1.CanGoForward() {
			t.Fatalf("SetMaxEntries(1) cur=%q back=%v fwd=%v", h1.Current(), h1.CanGoBack(), h1.CanGoForward())
		}
	})

	t.Run("clears discarded pointers on shrink and push", func(t *testing.T) {
		v1, v2, v3, v4, v5 := 1, 2, 3, 4, 5
		h := NewNavigationHistory(&v1)
		h.Push(&v2)
		h.Push(&v3)
		h.Push(&v4)
		oldBacking := h.entries[:cap(h.entries)]

		h.SetMaxEntries(2)
		for i, p := range oldBacking {
			if p.value != nil || p.id != 0 {
				t.Fatalf("oldBacking[%d] not cleared on SetMaxEntries: %+v", i, p)
			}
		}
		if h.Current() != &v4 || !h.Back() || h.Current() != &v3 || h.CanGoBack() {
			t.Fatalf("after shrink to 2: cur=%v canBack=%v", h.Current(), h.CanGoBack())
		}
		h.Forward()
		h.Push(&v5)
		if h.Current() != &v5 || !h.Back() || h.Current() != &v4 || h.CanGoBack() {
			t.Fatalf("after push at cap 2: cur=%v canBack=%v", h.Current(), h.CanGoBack())
		}
		for _, p := range h.entries {
			if p.value == &v3 {
				t.Fatal("stale pointer &v3 remained in entries after full-cap Push")
			}
		}
	})

	t.Run("remove limit and reset preserves limit", func(t *testing.T) {
		h := NewNavigationHistory(0)
		h.SetMaxEntries(2)
		h.Push(1)
		h.Push(2) // [1, 2]
		h.Reset(10)
		if h.Current() != 10 || h.CanGoBack() || h.CanGoForward() {
			t.Fatalf("after Reset: cur=%d back=%v fwd=%v", h.Current(), h.CanGoBack(), h.CanGoForward())
		}
		h.Push(11)
		h.Push(12) // limit 2 preserved -> [11, 12]
		if !h.Back() || h.Current() != 11 || h.CanGoBack() {
			t.Fatalf("Reset did not preserve limit: cur=%d canBack=%v", h.Current(), h.CanGoBack())
		}
		h.Forward()

		h.SetMaxEntries(0)
		h.Push(13)
		h.Push(14)
		h.SetMaxEntries(-5)
		h.Push(15)
		for _, want := range []int{14, 13, 12, 11} {
			if !h.Back() || h.Current() != want {
				t.Fatalf("after removing limit: Back() -> %d, want %d", h.Current(), want)
			}
		}
	})

	t.Run("zero allocs on steady-state push at cap", func(t *testing.T) {
		h := NewNavigationHistory(0)
		h.SetMaxEntries(5)
		for i := 1; i <= 5; i++ {
			h.Push(i)
		}
		allocs := testing.AllocsPerRun(50, func() {
			h.Push(42)
		})
		if allocs != 0 {
			t.Fatalf("Push at full cap allocs = %v, want 0", allocs)
		}
	})
}

var (
	testNavHistoryBack    = NewAction("test.nav_history.back", Interact)
	testNavHistoryForward = NewAction("test.nav_history.forward", Interact)
)

func TestNavigationHistoryShortcutsAndBackButton(t *testing.T) {
	macKeys := [2]string{"mod-[", "mod-]"}
	otherKeys := [2]string{"alt-left", "alt-right"}
	allKeys := []string{macKeys[0], macKeys[1], otherKeys[0], otherKeys[1]}

	parsed := make(map[string]Keystroke, len(allKeys))
	for _, s := range allKeys {
		k, err := ParseKeystroke(s)
		if err != nil {
			t.Fatalf("ParseKeystroke(%q): %v", s, err)
		}
		parsed[s] = k
	}

	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		query := "one two"
		nav := NewNavigationHistory("home")
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Gap(8).
				On(testNavHistoryBack.Handle(func(cx *Cx) error {
					nav.Back()
					return nil
				})).
				On(testNavHistoryForward.Handle(func(cx *Cx) error {
					nav.Forward()
					return nil
				})).
				Child(
					Div().ID("bar").Row().Gap(8).Child(
						Button("back", "").Icon(IconChevronBackward).Label("Back").
							Action(testNavHistoryBack).Disabled(!nav.CanGoBack()),
						Button("forward", "").Icon(IconChevronForward).Label("Forward").
							Action(testNavHistoryForward).Disabled(!nav.CanGoForward()),
					),
					TextField("search", query).OnChange(func(_ *Cx, s string) { query = s }).Width(200),
					Text(nav.Current()).ID("page"),
				)
		})
		h := headless(t, v)

		h.Run(func(app *App) {
			if err := app.BindKeys(
				Key(macKeys[0], testNavHistoryBack),
				Key(macKeys[1], testNavHistoryForward),
				Key(otherKeys[0], testNavHistoryBack),
				Key(otherKeys[1], testNavHistoryForward),
			); err != nil {
				t.Fatalf("BindKeys: %v", err)
			}
			if conflicts := app.KeyConflicts(); len(conflicts) != 0 {
				t.Fatalf("unexpected KeyConflicts: %v", conflicts)
			}

			platformKeys := otherKeys
			if runtime.GOOS == "darwin" {
				platformKeys = macKeys
			}
			for _, s := range platformKeys {
				uses := app.KeyUses(parsed[s])
				if len(uses) != 1 || uses[0].Builtin != "" || uses[0].Action == nil {
					t.Fatalf("KeyUses(%q) = %+v, want single app binding without Builtin", s, uses)
				}
			}
			if runtime.GOOS == "darwin" {
				for _, s := range otherKeys {
					uses := app.KeyUses(parsed[s])
					if !slices.ContainsFunc(uses, func(u KeyUse) bool { return u.Builtin == "text editing" }) {
						t.Fatalf("darwin KeyUses(%q) = %+v, want text editing builtin", s, uses)
					}
				}
			}
		})

		checkState := func(wantPage string, wantBackDisabled, wantFwdDisabled bool) {
			t.Helper()
			if got := h.Find("root/page").Label; got != wantPage {
				t.Fatalf("page = %q, want %q", got, wantPage)
			}
			backBtn := h.Find("root/bar/back")
			if backBtn.Label != "Back" || backBtn.Disabled != wantBackDisabled {
				t.Fatalf("back button = %+v, want Label=Back Disabled=%v", backBtn, wantBackDisabled)
			}
			fwdBtn := h.Find("root/bar/forward")
			if fwdBtn.Disabled != wantFwdDisabled {
				t.Fatalf("forward button Disabled = %v, want %v", fwdBtn.Disabled, wantFwdDisabled)
			}
		}

		// Initial state: Back disabled, Forward disabled.
		checkState("home", true, true)

		// Push pages via UI thread update, then click Back button.
		h.do(func() {
			nav.Push("docs")
			nav.Push("detail")
			h.w.invalidate(v)
		})
		checkState("detail", false, true)

		must(t, h.Click("root/bar/back"))
		checkState("docs", false, false)

		must(t, h.Click("root/bar/back"))
		checkState("home", true, false)

		// Non-field focus: both shortcut sets trigger Forward and Back.
		h.Focus("root/bar/forward")
		for _, pair := range [][2]string{macKeys, otherKeys} {
			must(t, h.Press(pair[1]))
			checkState("docs", false, false)
			must(t, h.Press(pair[0]))
			checkState("home", true, false)
		}

		// Advance once so both Back and Forward are available, then focus the TextField.
		must(t, h.Press(macKeys[1]))
		checkState("docs", false, false)
		h.Focus("root/search")

		platformKeys := otherKeys
		if runtime.GOOS == "darwin" {
			platformKeys = macKeys
		}
		must(t, h.Press(platformKeys[0]))
		checkState("home", true, false)
		must(t, h.Press(platformKeys[1]))
		checkState("docs", false, false)
		if query != "one two" {
			t.Fatalf("TextField text modified by navigation shortcut: %q", query)
		}

		if runtime.GOOS == "darwin" {
			// On macOS, alt-left in a TextField is word-left editing and must not trigger Back.
			must(t, h.Press("mod-a"))
			must(t, h.Press("right"))
			_, endPos, _ := h.FieldText("root/search")
			must(t, h.Press("alt-left"))
			_, caretAfter, _ := h.FieldText("root/search")
			if caretAfter >= endPos {
				t.Fatalf("alt-left did not move caret by word in TextField: before=%d after=%d", endPos, caretAfter)
			}
			checkState("docs", false, false)
		}

		noErrors(t, h)
	})
}

func assertNavHistoryState[T comparable](t *testing.T, h *NavigationHistory[T], wantEntries []T, wantIndex int) {
	t.Helper()
	if gotLen := h.Len(); gotLen != len(wantEntries) {
		t.Fatalf("Len() = %d, want %d (want=%v)", gotLen, len(wantEntries), wantEntries)
	}
	if gotIdx := h.Index(); gotIdx != wantIndex {
		t.Fatalf("Index() = %d, want %d", gotIdx, wantIndex)
	}
	if gotCur := h.Current(); gotCur != wantEntries[wantIndex] {
		t.Fatalf("Current() = %v, want %v", gotCur, wantEntries[wantIndex])
	}
	for i, want := range wantEntries {
		got, ok := h.At(i)
		if !ok || got != want {
			t.Fatalf("At(%d) = (%v, %v), want (%v, true)", i, got, ok, want)
		}
	}
	if got, ok := h.At(-1); ok || got != *new(T) {
		t.Fatalf("At(-1) = (%v, %v), want (zero, false)", got, ok)
	}
	if got, ok := h.At(len(wantEntries)); ok || got != *new(T) {
		t.Fatalf("At(%d) = (%v, %v), want (zero, false)", len(wantEntries), got, ok)
	}
	var collected []T
	var indices []int
	for i, v := range h.All() {
		indices = append(indices, i)
		collected = append(collected, v)
	}
	if !slices.Equal(collected, wantEntries) {
		t.Fatalf("All() values = %v, want %v", collected, wantEntries)
	}
	for i, gotIdx := range indices {
		if gotIdx != i {
			t.Fatalf("All() index[%d] = %d, want %d", i, gotIdx, i)
		}
	}
}

func TestNavigationHistoryInspection(t *testing.T) {
	var zero NavigationHistory[string]
	assertNavHistoryState(t, &zero, []string{""}, 0)
	if zero.MaxEntries() != 0 {
		t.Fatalf("zero MaxEntries() = %d, want 0", zero.MaxEntries())
	}

	h := NewNavigationHistory("a")
	h.Push("b")
	h.Push("c")
	h.Back()
	assertNavHistoryState(t, h, []string{"a", "b", "c"}, 1)

	// Verify early break on All() stops iteration cleanly.
	var seen []string
	for _, v := range h.All() {
		seen = append(seen, v)
		if v == "b" {
			break
		}
	}
	if !slices.Equal(seen, []string{"a", "b"}) {
		t.Fatalf("early-break All() = %v, want [a b]", seen)
	}

	// Verify zero-value early break as well.
	zeroCalls := 0
	for range zero.All() {
		zeroCalls++
		break
	}
	if zeroCalls != 1 {
		t.Fatalf("zero early-break count = %d, want 1", zeroCalls)
	}

	// MaxEntries getter tracks SetMaxEntries and Reset preserves limit.
	h.SetMaxEntries(5)
	if h.MaxEntries() != 5 {
		t.Fatalf("MaxEntries() after SetMaxEntries(5) = %d, want 5", h.MaxEntries())
	}
	h.Reset("r")
	if h.MaxEntries() != 5 {
		t.Fatalf("MaxEntries() after Reset = %d, want 5", h.MaxEntries())
	}
	assertNavHistoryState(t, h, []string{"r"}, 0)
	h.SetMaxEntries(0)
	if h.MaxEntries() != 0 {
		t.Fatalf("MaxEntries() after SetMaxEntries(0) = %d, want 0", h.MaxEntries())
	}
}

func TestNavigationHistoryGoAndGoTo(t *testing.T) {
	var zero NavigationHistory[int]
	if zero.Go(0) || zero.Go(1) || zero.Go(-1) || zero.GoTo(0) || zero.GoTo(1) || zero.GoTo(-1) {
		t.Fatal("zero Go/GoTo should all return false")
	}

	h := NewNavigationHistory("p0")
	h.Push("p1")
	h.Push("p2")
	h.Push("p3")
	h.Push("p4")
	assertNavHistoryState(t, h, []string{"p0", "p1", "p2", "p3", "p4"}, 4)

	// No-op and out-of-bounds checks (including integer overflow boundaries).
	for _, delta := range []int{0, 1, -5, math.MinInt, math.MaxInt} {
		if h.Go(delta) {
			t.Fatalf("Go(%d) succeeded at index=%d len=%d", delta, h.Index(), h.Len())
		}
	}
	for _, idx := range []int{-1, 4, 5, math.MinInt, math.MaxInt} {
		if h.GoTo(idx) {
			t.Fatalf("GoTo(%d) succeeded at index=%d len=%d", idx, h.Index(), h.Len())
		}
	}
	assertNavHistoryState(t, h, []string{"p0", "p1", "p2", "p3", "p4"}, 4)

	// Jump back 3 steps to p1.
	if !h.Go(-3) {
		t.Fatal("Go(-3) returned false")
	}
	assertNavHistoryState(t, h, []string{"p0", "p1", "p2", "p3", "p4"}, 1)

	// Jump forward 2 steps to p3 without discarding p4.
	if !h.Go(2) {
		t.Fatal("Go(2) returned false")
	}
	assertNavHistoryState(t, h, []string{"p0", "p1", "p2", "p3", "p4"}, 3)
	if !h.CanGoBack() || !h.CanGoForward() {
		t.Fatalf("CanGoBack=%v CanGoForward=%v after Go(2), want true/true", h.CanGoBack(), h.CanGoForward())
	}

	// Extreme overflow at middle index.
	if h.Go(math.MaxInt) || h.Go(math.MinInt) {
		t.Fatal("overflow Go succeeded from middle index")
	}
	if h.Index() != 3 {
		t.Fatalf("index mutated after overflow Go: got %d, want 3", h.Index())
	}

	// Direct jump to head and tail via GoTo.
	if !h.GoTo(0) {
		t.Fatal("GoTo(0) returned false")
	}
	assertNavHistoryState(t, h, []string{"p0", "p1", "p2", "p3", "p4"}, 0)
	if !h.GoTo(4) {
		t.Fatal("GoTo(4) returned false")
	}
	assertNavHistoryState(t, h, []string{"p0", "p1", "p2", "p3", "p4"}, 4)
}

func TestNavigationHistoryRemoveAt(t *testing.T) {
	var zero NavigationHistory[int]
	if zero.RemoveAt(0) || zero.RemoveAt(-1) || zero.RemoveAt(1) {
		t.Fatal("zero RemoveAt should return false")
	}

	// Single initialized item refuses RemoveAt.
	single := NewNavigationHistory("only")
	if single.RemoveAt(0) || single.RemoveAt(-1) || single.RemoveAt(1) {
		t.Fatal("single-entry RemoveAt should return false")
	}
	assertNavHistoryState(t, single, []string{"only"}, 0)

	// [a, b, c, d, e], index=2 (c)
	h := NewNavigationHistory("a")
	for _, s := range []string{"b", "c", "d", "e"} {
		h.Push(s)
	}
	h.GoTo(2)

	// Remove out of range.
	if h.RemoveAt(-1) || h.RemoveAt(5) {
		t.Fatal("out-of-range RemoveAt returned true")
	}

	// Remove back entry index 0 ("a") -> index shifts left, Current stays "c".
	if !h.RemoveAt(0) {
		t.Fatal("RemoveAt(0) returned false")
	}
	assertNavHistoryState(t, h, []string{"b", "c", "d", "e"}, 1)

	// Remove forward entry index 2 ("d") -> index stays 1, Current stays "c".
	if !h.RemoveAt(2) {
		t.Fatal("RemoveAt(2) returned false")
	}
	assertNavHistoryState(t, h, []string{"b", "c", "e"}, 1)

	// Remove middle current entry index 1 ("c") -> falls back to oldIndex-1 = 0 ("b").
	if !h.RemoveAt(1) {
		t.Fatal("RemoveAt(1) returned false")
	}
	assertNavHistoryState(t, h, []string{"b", "e"}, 0)

	// Remove index 0 when it is current -> advances to remaining forward item ("e") at 0.
	if !h.RemoveAt(0) {
		t.Fatal("RemoveAt(0) on current at 0 returned false")
	}
	assertNavHistoryState(t, h, []string{"e"}, 0)

	// Last remaining item refuses removal.
	if h.RemoveAt(0) {
		t.Fatal("RemoveAt(0) succeeded on last item")
	}

	// Interaction with SetMaxEntries: removing opens headroom before eviction.
	capHist := NewNavigationHistory("x")
	capHist.SetMaxEntries(3)
	capHist.Push("y")
	capHist.Push("z")
	if !capHist.RemoveAt(0) {
		t.Fatal("capHist.RemoveAt(0) failed")
	}
	capHist.Push("w")
	assertNavHistoryState(t, capHist, []string{"y", "z", "w"}, 2)

	// Verify vacated trailing slots are cleared to nil pointers.
	type item struct{ id int }
	ph := NewNavigationHistory(&item{1})
	ph.Push(&item{2})
	ph.Push(&item{3})
	backing := ph.entries[:cap(ph.entries)]
	if !ph.RemoveAt(0) {
		t.Fatal("ph.RemoveAt(0) failed")
	}
	if backing[2].value != nil || backing[2].id != 0 {
		t.Fatalf("vacated trailing slot backing[2] = %+v, want zero", backing[2])
	}
}

func TestNavigationHistoryRemoveFunc(t *testing.T) {
	// Zero value, single element, and nil match must return 0 without calling match.
	var zero NavigationHistory[int]
	zeroCalls := 0
	if n := zero.RemoveFunc(func(int) bool { zeroCalls++; return true }); n != 0 || zeroCalls != 0 {
		t.Fatalf("zero RemoveFunc = (%d, calls=%d), want (0, 0)", n, zeroCalls)
	}
	single := NewNavigationHistory("only")
	singleCalls := 0
	if n := single.RemoveFunc(func(string) bool { singleCalls++; return true }); n != 0 || singleCalls != 0 {
		t.Fatalf("single RemoveFunc = (%d, calls=%d), want (0, 0)", n, singleCalls)
	}
	h := NewNavigationHistory("a")
	h.Push("b")
	if n := h.RemoveFunc(nil); n != 0 {
		t.Fatalf("RemoveFunc(nil) = %d, want 0", n)
	}
	assertNavHistoryState(t, h, []string{"a", "b"}, 1)

	// Partial removal across back + forward while preserving Current, single call per entry.
	h = NewNavigationHistory("keep1")
	h.Push("drop1")
	h.Push("keep2")
	h.Push("drop2")
	h.Push("keep3")
	h.GoTo(2) // "keep2"
	calls := 0
	n := h.RemoveFunc(func(s string) bool {
		calls++
		return s == "drop1" || s == "drop2"
	})
	if n != 2 || calls != 5 {
		t.Fatalf("partial RemoveFunc = (n=%d, calls=%d), want (2, 5)", n, calls)
	}
	assertNavHistoryState(t, h, []string{"keep1", "keep2", "keep3"}, 1)

	// No matches returns 0 and leaves state untouched.
	if n := h.RemoveFunc(func(s string) bool { return s == "missing" }); n != 0 {
		t.Fatalf("no-match RemoveFunc = %d, want 0", n)
	}
	assertNavHistoryState(t, h, []string{"keep1", "keep2", "keep3"}, 1)

	// Removing Current with a surviving back entry falls back to nearest surviving back entry.
	h = NewNavigationHistory("a")
	h.Push("x1")
	h.Push("x2")
	h.Push("b")
	h.GoTo(2) // "x2"
	n = h.RemoveFunc(func(s string) bool { return s == "x1" || s == "x2" })
	if n != 2 {
		t.Fatalf("RemoveFunc with back fallback removed %d, want 2", n)
	}
	assertNavHistoryState(t, h, []string{"a", "b"}, 0)

	// Removing Current and ALL back entries advances to the nearest surviving forward entry.
	h = NewNavigationHistory("d1")
	h.Push("d2")
	h.Push("d3")
	h.Push("surv1")
	h.Push("surv2")
	h.GoTo(1) // "d2"
	n = h.RemoveFunc(func(s string) bool { return s[0] == 'd' })
	if n != 3 {
		t.Fatalf("RemoveFunc with forward fallback removed %d, want 3", n)
	}
	assertNavHistoryState(t, h, []string{"surv1", "surv2"}, 0)

	// All-match cases preserve Current() as the sole surviving entry, regardless of index position.
	for _, startIdx := range []int{0, 1, 2} {
		allH := NewNavigationHistory("p0")
		allH.Push("p1")
		allH.Push("p2")
		if startIdx != 2 {
			allH.GoTo(startIdx)
		}
		wantCur := allH.Current()
		removed := allH.RemoveFunc(func(string) bool { return true })
		if removed != 2 {
			t.Fatalf("all-match at index %d removed %d, want 2", startIdx, removed)
		}
		assertNavHistoryState(t, allH, []string{wantCur}, 0)
	}

	// Verify cleared trailing slots after partial and all-match RemoveFunc.
	type doc struct{ name string }
	dh := NewNavigationHistory(&doc{"d0"})
	dh.Push(&doc{"d1"})
	dh.Push(&doc{"d2"})
	dh.GoTo(1)
	backing := dh.entries[:cap(dh.entries)]
	removed := dh.RemoveFunc(func(*doc) bool { return true })
	if removed != 2 || dh.Current().name != "d1" || backing[0].value.name != "d1" || backing[1].value != nil || backing[2].value != nil {
		t.Fatalf("all-match pointer cleanup failed: removed=%d cur=%v backing=%+v", removed, dh.Current(), backing)
	}
}

func TestNavigationHistoryRemoveFuncSnapshot(t *testing.T) {
	for _, tc := range []struct {
		entries []string
		current int
		want    []string
		index   int
	}{
		{[]string{"A", "B", "A"}, 0, []string{"B"}, 0},
		{[]string{"A", "B", "C", "A", "D", "A"}, 3, []string{"B", "C", "D"}, 1},
		{[]string{"A", "A", "B", "C", "A"}, 1, []string{"B", "C"}, 0},
	} {
		h := NewNavigationHistory(tc.entries[0])
		for _, v := range tc.entries[1:] {
			h.Push(v)
		}
		h.GoTo(tc.current)
		var calls []string
		removed := h.RemoveFunc(func(v string) bool {
			assertNavHistoryState(t, h, tc.entries, tc.current)
			calls = append(calls, v)
			return v == h.Current()
		})
		if !slices.Equal(calls, tc.entries) || removed != len(tc.entries)-len(tc.want) {
			t.Fatalf("calls = %v, removed = %d", calls, removed)
		}
		assertNavHistoryState(t, h, tc.want, tc.index)
	}
}

func TestNavigationHistoryRemoveFuncAfterGrowth(t *testing.T) {
	var h NavigationHistory[int]
	h.Push(1)
	limit := cap(h.removals)
	for i := h.Len(); i < limit; i++ {
		h.Push(i)
	}
	for _, size := range []int{limit, limit + 1} {
		if h.Len() < size {
			h.Push(size - 1)
		}
		if n := h.RemoveFunc(func(v int) bool { return v == size-1 }); n != 1 || h.Current() != size-2 {
			t.Fatalf("size %d: removed %d, current %d", size, n, h.Current())
		}
		h.Push(size - 1)
	}
	h.SetMaxEntries(2)
	h.RemoveFunc(func(v int) bool { return v == h.Current() })
	assertNavHistoryState(t, &h, []int{limit - 1}, 0)
}

func TestNavigationHistoryRemoveFuncPanic(t *testing.T) {
	var h NavigationHistory[int]
	h.Push(1)
	h.Push(2)
	h.Push(3)
	h.GoTo(1)
	func() {
		defer func() {
			if got := recover(); got != "stop" {
				t.Fatalf("panic = %v, want stop", got)
			}
		}()
		h.RemoveFunc(func(v int) bool {
			if v == 3 {
				panic("stop")
			}
			return v != 2
		})
	}()
	assertNavHistoryState(t, &h, []int{0, 1, 2, 3}, 1)
	h.RemoveFunc(func(v int) bool { return v == 2 })
	assertNavHistoryState(t, &h, []int{0, 1, 3}, 1)
}

func TestNavigationHistoryOpsZeroAllocs(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping alloc count check in short mode")
	}

	h := NewNavigationHistory(0)
	for i := 1; i < 16; i++ {
		h.Push(i)
	}

	// All() iteration.
	sum := 0
	allocsAll := testing.AllocsPerRun(200, func() {
		sum = 0
		for _, v := range h.All() {
			sum += v
		}
	})
	if allocsAll != 0 || sum != 120 {
		t.Fatalf("All() allocs=%v sum=%d, want 0 allocs and sum=120", allocsAll, sum)
	}

	// Go and GoTo.
	allocsGo := testing.AllocsPerRun(200, func() {
		h.GoTo(2)
		h.Go(5)
		h.Go(-7)
		h.Go(100)
	})
	if allocsGo != 0 {
		t.Fatalf("Go/GoTo allocs=%v, want 0", allocsGo)
	}

	// Steady-state RemoveAt + Push within existing backing capacity.
	allocsRemoveAt := testing.AllocsPerRun(200, func() {
		h.RemoveAt(0)
		h.Push(99)
	})
	if allocsRemoveAt != 0 {
		t.Fatalf("RemoveAt+Push allocs=%v, want 0", allocsRemoveAt)
	}

	// Steady-state RemoveFunc + Push within existing backing capacity: no match, partial, all-match.
	allocsNoMatch := testing.AllocsPerRun(200, func() {
		if got := h.RemoveFunc(func(v int) bool { return v < 0 }); got != 0 {
			t.Fatalf("unexpected remove count %d", got)
		}
	})
	if allocsNoMatch != 0 {
		t.Fatalf("RemoveFunc(no-match) allocs=%v, want 0", allocsNoMatch)
	}

	h.Reset(1)
	h.Push(2)
	h.Push(3)
	h.Push(4)
	h.Push(5)
	allocsPartial := testing.AllocsPerRun(200, func() {
		h.RemoveFunc(func(v int) bool { return v%2 == 0 })
		h.Push(2)
		h.Push(4)
	})
	if allocsPartial != 0 {
		t.Fatalf("RemoveFunc(partial)+Push allocs=%v, want 0", allocsPartial)
	}

	allocsAllMatch := testing.AllocsPerRun(200, func() {
		h.RemoveFunc(func(int) bool { return true })
		h.Push(2)
		h.Push(3)
	})
	if allocsAllMatch != 0 {
		t.Fatalf("RemoveFunc(all-match)+Push allocs=%v, want 0", allocsAllMatch)
	}
}

var (
	testNavHistoryJump  = NewActionOf[int]("test.nav_history.jump", Interact)
	testNavHistoryClose = NewActionOf[string]("test.nav_history.close", Mutate)
)

func TestNavigationHistoryMenuJumpAndPrune(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		nav := NewNavigationHistory("home")
		nav.Push("doc-a")
		nav.Push("doc-b")
		nav.Push("doc-a")
		nav.Push("doc-c")

		v := newView(func(cx *Cx) Element {
			menu := Div().ID("history-list").Row().Gap(4)
			for i, page := range nav.All() {
				btnID := fmt.Sprintf("item-%d", i)
				menu = menu.Child(Button(btnID, page).Action(testNavHistoryJump.With(i)))
			}
			return Div().ID("root").Column().Gap(8).
				On(testNavHistoryBack.Handle(func(cx *Cx) error {
					nav.Back()
					return nil
				})).
				On(testNavHistoryJump.Handle(func(cx *Cx, idx int) error {
					nav.GoTo(idx)
					return nil
				})).
				On(testNavHistoryClose.Handle(func(cx *Cx, doc string) error {
					nav.RemoveFunc(func(p string) bool { return p == doc })
					return nil
				})).
				Child(
					Button("back", "").Icon(IconChevronBackward).Label("Back").
						Action(testNavHistoryBack).Disabled(!nav.CanGoBack()),
					menu,
					Text(nav.Current()).ID("page"),
				)
		})
		h := headless(t, v)

		checkView := func(wantPage string, wantLen, wantIdx int, wantBackDisabled bool) {
			t.Helper()
			if got := h.Find("root/page").Label; got != wantPage {
				t.Fatalf("page = %q, want %q", got, wantPage)
			}
			if nav.Len() != wantLen || nav.Index() != wantIdx {
				t.Fatalf("nav Len=%d Index=%d, want %d/%d", nav.Len(), nav.Index(), wantLen, wantIdx)
			}
			if back := h.Find("root/back"); back.Disabled != wantBackDisabled {
				t.Fatalf("back button Disabled=%v, want %v", back.Disabled, wantBackDisabled)
			}
		}

		// Initial state: at "doc-c" (index 4 of 5).
		checkView("doc-c", 5, 4, false)

		// Click history item 1 ("doc-a") to jump directly back 3 steps.
		must(t, h.Click("root/history-list/item-1"))
		checkView("doc-a", 5, 1, false)

		// Close "doc-a" while currently viewing "doc-a": both occurrences of "doc-a" are pruned,
		// cursor falls back to index 0 ("home"), leaving ["home", "doc-b", "doc-c"].
		must(t, h.Dispatch(testNavHistoryClose.With("doc-a")))
		checkView("home", 3, 0, true)

		// Jump to last item "doc-c" (index 2), then close everything else or remaining doc.
		must(t, h.Click("root/history-list/item-2"))
		checkView("doc-c", 3, 2, false)

		noErrors(t, h)
	})
}

func TestNavigationHistoryPopAndIdentity(t *testing.T) {
	// Zero-value implicit root has stable ID 1 and rejects Pop/PopTo/PopToRoot.
	var zero NavigationHistory[string]
	if id := zero.CurrentID(); id != 1 {
		t.Fatalf("zero CurrentID() = %d, want 1", id)
	}
	if id, ok := zero.EntryID(0); !ok || id != 1 {
		t.Fatalf("zero EntryID(0) = (%d, %v), want (1, true)", id, ok)
	}
	if id, ok := zero.EntryID(1); ok || id != 0 {
		t.Fatalf("zero EntryID(1) = (%d, %v), want (0, false)", id, ok)
	}
	if id, ok := zero.EntryID(-1); ok || id != 0 {
		t.Fatalf("zero EntryID(-1) = (%d, %v), want (0, false)", id, ok)
	}
	if zero.Pop() || zero.PopTo(0) || zero.PopTo(-1) || zero.PopToRoot() {
		t.Fatal("zero Pop/PopTo/PopToRoot should all return false")
	}
	if zero.rev != 0 || zero.lastDir != navDirNone {
		t.Fatalf("failed zero pops mutated metadata: rev=%d dir=%d", zero.rev, zero.lastDir)
	}

	// Materializing zero value via Push keeps root entry ID 1 and assigns 2 to pushed item.
	zero.Push("detail")
	if id, ok := zero.EntryID(0); !ok || id != 1 {
		t.Fatalf("after Push, root EntryID(0) = (%d, %v), want (1, true)", id, ok)
	}
	if id := zero.CurrentID(); id != 2 {
		t.Fatalf("after Push, CurrentID() = %d, want 2", id)
	}
	if zero.lastDir != navDirPush || zero.rev != 1 {
		t.Fatalf("after Push, rev=%d dir=%d, want 1/push", zero.rev, zero.lastDir)
	}

	// Pushing duplicate values assigns distinct monotonic IDs.
	h := NewNavigationHistory("home")
	id0 := h.CurrentID()
	h.Push("item")
	id1 := h.CurrentID()
	h.Push("item")
	id2 := h.CurrentID()
	h.Push("sub")
	id3 := h.CurrentID()
	if !(id0 < id1 && id1 < id2 && id2 < id3) {
		t.Fatalf("IDs not strictly increasing: %d, %d, %d, %d", id0, id1, id2, id3)
	}

	// Pop discards top and any forward entries while clearing pointers.
	v1, v2, v3, v4 := 1, 2, 3, 4
	ph := NewNavigationHistory(&v1)
	ph.Push(&v2)
	ph.Push(&v3)
	ph.Push(&v4)
	if !ph.Back() { // index 2 (&v3), forward [&v4]
		t.Fatal("Back failed")
	}
	backing := ph.entries[:cap(ph.entries)]
	if !ph.Pop() { // pops &v3 and discards &v4 -> [&v1, &v2], index 1
		t.Fatal("Pop failed")
	}
	if ph.Current() != &v2 || ph.Len() != 2 || ph.Index() != 1 || ph.CanGoForward() {
		t.Fatalf("after Pop: cur=%v len=%d idx=%d fwd=%v", ph.Current(), ph.Len(), ph.Index(), ph.CanGoForward())
	}
	if ph.lastDir != navDirPop {
		t.Fatalf("after Pop: lastDir=%d, want pop", ph.lastDir)
	}
	for i := ph.Len(); i < len(backing); i++ {
		if backing[i].value != nil || backing[i].id != 0 {
			t.Fatalf("Pop left un-cleared slot %d: %+v", i, backing[i])
		}
	}

	// PopTo bounds and truncation.
	if h.PopTo(-1) || h.PopTo(3) || h.PopTo(4) {
		t.Fatal("out-of-range or current PopTo returned true")
	}
	if !h.PopTo(1) {
		t.Fatal("PopTo(1) returned false")
	}
	assertNavHistoryState(t, h, []string{"home", "item"}, 1)
	if h.CurrentID() != id1 || h.lastDir != navDirPop {
		t.Fatalf("after PopTo(1): id=%d (want %d) dir=%d", h.CurrentID(), id1, h.lastDir)
	}
	if !h.PopToRoot() {
		t.Fatal("PopToRoot returned false")
	}
	assertNavHistoryState(t, h, []string{"home"}, 0)
	if h.CurrentID() != id0 || h.PopToRoot() {
		t.Fatalf("after PopToRoot: id=%d (want %d) or second PopToRoot succeeded", h.CurrentID(), id0)
	}

	// Replace and Reset assign fresh IDs and set navDirReplace.
	prevID := h.CurrentID()
	h.Replace("home-replaced")
	if h.CurrentID() <= prevID || h.lastDir != navDirReplace {
		t.Fatalf("Replace id=%d prev=%d dir=%d", h.CurrentID(), prevID, h.lastDir)
	}
	prevID = h.CurrentID()
	h.Reset("fresh")
	if h.CurrentID() <= prevID || h.lastDir != navDirReplace {
		t.Fatalf("Reset id=%d prev=%d dir=%d", h.CurrentID(), prevID, h.lastDir)
	}

	// Direction tracking across Go/GoTo/RemoveAt/RemoveFunc/SetMaxEntries.
	h.Push("b")
	h.Push("c")
	if !h.Go(-2) || h.lastDir != navDirPop {
		t.Fatalf("Go(-2) dir=%d, want pop", h.lastDir)
	}
	if !h.Go(1) || h.lastDir != navDirPush {
		t.Fatalf("Go(1) dir=%d, want push", h.lastDir)
	}
	if !h.GoTo(0) || h.lastDir != navDirPop {
		t.Fatalf("GoTo(0) dir=%d, want pop", h.lastDir)
	}
	if !h.GoTo(2) || h.lastDir != navDirPush {
		t.Fatalf("GoTo(2) dir=%d, want push", h.lastDir)
	}
	// Removing a non-current entry keeps lastDir = navDirNone and increments rev.
	revBefore := h.rev
	if !h.RemoveAt(0) || h.lastDir != navDirNone || h.rev != revBefore+1 {
		t.Fatalf("RemoveAt(back) dir=%d rev=%d/%d", h.lastDir, h.rev, revBefore)
	}
	// Removing current at index > 0 yields navDirPop.
	if !h.RemoveAt(1) || h.lastDir != navDirPop {
		t.Fatalf("RemoveAt(current) dir=%d, want pop", h.lastDir)
	}
	// Removing current at index 0 yields navDirReplace.
	h.Push("next")
	h.Back()
	if !h.RemoveAt(0) || h.lastDir != navDirReplace {
		t.Fatalf("RemoveAt(current at 0) dir=%d, want replace", h.lastDir)
	}

	// Zero-alloc steady-state Push + Pop (including with CurrentSource initialized).
	if !testing.Short() {
		zh := NewNavigationHistory(0)
		_ = zh.CurrentSource()
		zh.Push(1)
		zh.Pop()
		allocs := testing.AllocsPerRun(200, func() {
			zh.Push(1)
			zh.Pop()
		})
		if allocs != 0 {
			t.Fatalf("steady-state Push+Pop with CurrentSource allocs = %v, want 0", allocs)
		}
	}
}

type observedNavSourceView struct {
	Observed
	nav     *NavigationHistory[string]
	summary *Derived[string]
	renders int
}

func (v *observedNavSourceView) Render(cx *Cx) Element {
	v.renders++
	cur := v.nav.CurrentSource().Get(cx)
	return Div().ID("root").Column().Child(
		Text(fmt.Sprintf("%s|back=%v|fwd=%v|id=%d", cur, v.nav.CanGoBack(), v.nav.CanGoForward(), v.nav.CurrentID())).ID("status"),
		TextFrom(v.nav.CurrentSource()).ID("direct"),
		TextFrom(v.summary).ID("derived"),
	)
}

func TestNavigationHistoryCurrentSourceReactive(t *testing.T) {
	// Nil receiver returns an inert source producing zero value.
	var nilHist *NavigationHistory[string]
	var _ Source[string] = nilHist.CurrentSource()

	eachVerifyMode(t, func(t *testing.T, verify bool) {
		t.Helper()
		var nav NavigationHistory[string] // zero value: lazy initialization of CurrentSource
		summary := Derive(func(at ReadContext) string {
			cur := nav.CurrentSource().Get(at)
			return fmt.Sprintf("cur=%q back=%v fwd=%v len=%d", cur, nav.CanGoBack(), nav.CanGoForward(), nav.Len())
		})
		v := &observedNavSourceView{nav: &nav, summary: summary}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 120, verifyIncremental: verify})
		defer h.Close()

		check := func(wantDirect, wantDerived string) {
			t.Helper()
			if got := h.Find("root/direct").Label; got != wantDirect {
				t.Fatalf("direct = %q, want %q", got, wantDirect)
			}
			if got := h.Find("root/derived").Label; got != wantDerived {
				t.Fatalf("derived = %q, want %q", got, wantDerived)
			}
		}

		check("", `cur="" back=false fwd=false len=1`)

		// Push from zero value without manual Cx.Notify updates Observed view, TextFrom, and Derived.
		h.Run(func(*App) { nav.Push("home") })
		check("home", `cur="home" back=true fwd=false len=2`)

		// Pushing equal value still notifies (ID and stack depth changed).
		prevRenders := v.renders
		h.Run(func(*App) { nav.Push("home") })
		if v.renders <= prevRenders {
			t.Fatalf("equal-value Push did not invalidate Observed subscriber: renders %d -> %d", prevRenders, v.renders)
		}
		check("home", `cur="home" back=true fwd=false len=3`)

		h.Run(func(*App) { nav.Back() })
		check("home", `cur="home" back=true fwd=true len=3`)

		h.Run(func(*App) { nav.Forward() })
		check("home", `cur="home" back=true fwd=false len=3`)

		h.Run(func(*App) { nav.Push("detail") })
		check("detail", `cur="detail" back=true fwd=false len=4`)

		h.Run(func(*App) { nav.Pop() })
		check("home", `cur="home" back=true fwd=false len=3`)

		h.Run(func(*App) { nav.PopToRoot() })
		check("", `cur="" back=false fwd=false len=1`)

		h.Run(func(*App) { nav.Replace("root") })
		check("root", `cur="root" back=false fwd=false len=1`)

		h.Run(func(*App) { nav.Push("a"); nav.Push("b") })
		check("b", `cur="b" back=true fwd=false len=3`)

		// RemoveAt on back entry updates CanGoBack / Len subscribers even though Current() is unchanged.
		h.Run(func(*App) { nav.RemoveAt(0); nav.RemoveAt(0) })
		check("b", `cur="b" back=false fwd=false len=1`)

		h.Run(func(*App) { nav.Reset("end") })
		check("end", `cur="end" back=false fwd=false len=1`)

		noErrors(t, h)
	})
}

type observedNonComparableNavView struct {
	Observed
	nav     *NavigationHistory[[]string]
	path    *Derived[string]
	renders int
}

func (v *observedNonComparableNavView) Render(cx *Cx) Element {
	v.renders++
	cur := v.nav.CurrentSource().Get(cx)
	return Div().ID("root").Column().Child(
		Text(fmt.Sprintf("%d:%d:%d", v.nav.Len(), v.nav.CurrentID(), len(cur))).ID("meta"),
		TextFrom(v.path).ID("path"),
	)
}

func TestNavigationHistoryNonComparableAndWriteGuard(t *testing.T) {
	t.Run("non-comparable CurrentSource Derive and TextFrom", func(t *testing.T) {
		var nilHist *NavigationHistory[[]string]
		if got := nilHist.CurrentSource().Get(nil); got != nil {
			t.Fatalf("nil CurrentSource().Get = %v, want nil", got)
		}

		var nav NavigationHistory[[]string]
		path := Derive(func(at ReadContext) string {
			return strings.Join(nav.CurrentSource().Get(at), "/")
		})
		v := &observedNonComparableNavView{nav: &nav, path: path}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 120, verifyIncremental: true, verifyNotify: true})
		defer h.Close()

		check := func(wantPath string) {
			t.Helper()
			if got := h.Find("root/path").Label; got != wantPath {
				t.Fatalf("path = %q, want %q", got, wantPath)
			}
		}
		check("")

		h.Run(func(*App) { nav.Push([]string{"docs", "api"}) })
		check("docs/api")

		// Equal slice content still notifies subscribers and advances entry ID.
		prevRenders := v.renders
		prevID := nav.CurrentID()
		h.Run(func(*App) { nav.Push([]string{"docs", "api"}) })
		if v.renders <= prevRenders || nav.CurrentID() <= prevID {
			t.Fatalf("equal non-comparable Push did not notify: renders %d->%d id %d->%d",
				prevRenders, v.renders, prevID, nav.CurrentID())
		}
		check("docs/api")

		h.Run(func(*App) { nav.Replace([]string{"settings", "keys"}) })
		check("settings/keys")

		h.Run(func(*App) { nav.Back() })
		check("docs/api")

		h.Run(func(*App) { nav.Forward() })
		check("settings/keys")

		h.Run(func(*App) { nav.Pop() })
		check("docs/api")

		h.Run(func(*App) { nav.Reset([]string{"home"}) })
		check("home")

		if !testing.Short() && !frameMetricsEnabled {
			r1 := []string{"a"}
			r2 := []string{"b"}
			nav.Push(r1)
			nav.Push(r2)
			nav.Pop()
			allocsPushPop := testing.AllocsPerRun(200, func() {
				nav.Push(r2)
				nav.Pop()
			})
			if allocsPushPop != 0 {
				t.Fatalf("non-comparable subscribed Push+Pop allocs = %v, want 0", allocsPushPop)
			}
			nav.Push(r2)
			allocsBackFwd := testing.AllocsPerRun(200, func() {
				nav.Back()
				nav.Forward()
			})
			if allocsBackFwd != 0 {
				t.Fatalf("non-comparable subscribed Back+Forward allocs = %v, want 0", allocsBackFwd)
			}
		}

		noErrors(t, h)
	})

	t.Run("writes during Derived panic without corrupting history", func(t *testing.T) {
		type mutCase struct {
			name string
			op   func(h *NavigationHistory[string], matchCalls *int)
		}
		ops := []mutCase{
			{"Push", func(h *NavigationHistory[string], _ *int) { h.Push("x") }},
			{"Pop", func(h *NavigationHistory[string], _ *int) { h.Pop() }},
			{"PopTo", func(h *NavigationHistory[string], _ *int) { h.PopTo(0) }},
			{"PopToRoot", func(h *NavigationHistory[string], _ *int) { h.PopToRoot() }},
			{"Replace", func(h *NavigationHistory[string], _ *int) { h.Replace("x") }},
			{"Reset", func(h *NavigationHistory[string], _ *int) { h.Reset("x") }},
			{"SetMaxEntries", func(h *NavigationHistory[string], _ *int) { h.SetMaxEntries(2) }},
			{"Back", func(h *NavigationHistory[string], _ *int) { h.Back() }},
			{"Forward", func(h *NavigationHistory[string], _ *int) { h.Forward() }},
			{"GoTo", func(h *NavigationHistory[string], _ *int) { h.GoTo(0) }},
			{"Go", func(h *NavigationHistory[string], _ *int) { h.Go(1) }},
			{"RemoveAt", func(h *NavigationHistory[string], _ *int) { h.RemoveAt(0) }},
			{"RemoveFunc", func(h *NavigationHistory[string], calls *int) {
				h.RemoveFunc(func(s string) bool { *calls++; return s == "a" })
			}},
		}

		for _, subscribed := range []bool{false, true} {
			mode := "unsubscribed"
			if subscribed {
				mode = "subscribed"
			}
			t.Run(mode, func(t *testing.T) {
				var runInIdle func(*Cx)
				v := newView(func(*Cx) Element {
					return Button("trigger", "Run").OnClick(func(cx *Cx) {
						if runInIdle != nil {
							runInIdle(cx)
						}
					})
				})
				hd := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100})
				defer hd.Close()

				for _, tc := range ops {
					t.Run(tc.name, func(t *testing.T) {
						h := NewNavigationHistory("a")
						h.Push("b")
						h.Push("c")
						h.GoTo(1) // middle so Back/Forward/Pop/Remove* are all valid

						var panicVal any
						matchCalls := 0
						runInIdle = func(cx *Cx) {
							if subscribed {
								_ = h.CurrentSource().Get(cx)
							}
							d := Derive(func(at ReadContext) int {
								tc.op(h, &matchCalls)
								return h.Len()
							})
							defer func() { panicVal = recover() }()
							_ = d.Get(cx)
						}
						wantRev := h.rev
						wantID := h.CurrentID()
						wantDir := h.lastDir
						wantMax := h.MaxEntries()

						must(t, hd.Click("trigger"))

						if panicVal != "Value write during Derived computation" {
							t.Fatalf("%s (%s): panic = %v, want %q", tc.name, mode, panicVal, "Value write during Derived computation")
						}
						if matchCalls != 0 {
							t.Fatalf("%s (%s): RemoveFunc called match %d times before panicking", tc.name, mode, matchCalls)
						}
						if !subscribed && h.revSource != nil {
							t.Fatalf("%s: unsubscribed history lazily allocated revSource on blocked write", tc.name)
						}
						assertNavHistoryState(t, h, []string{"a", "b", "c"}, 1)
						if h.rev != wantRev || h.CurrentID() != wantID || h.lastDir != wantDir || h.MaxEntries() != wantMax {
							t.Fatalf("%s (%s): metadata mutated after blocked write: rev=%d/%d id=%d/%d dir=%d/%d max=%d/%d",
								tc.name, mode, h.rev, wantRev, h.CurrentID(), wantID, h.lastDir, wantDir, h.MaxEntries(), wantMax)
						}
					})
				}
				noErrors(t, hd)
			})
		}
	})

	t.Run("writes during valueAppCheck are silent no-ops without lazy allocation", func(t *testing.T) {
		exerciseAllWrites := func(t *testing.T, h *NavigationHistory[string]) int {
			t.Helper()
			matchCalls := 0
			h.Push("x")
			if h.Pop() || h.PopTo(0) || h.PopToRoot() || h.Back() || h.Forward() || h.GoTo(0) || h.Go(1) || h.RemoveAt(0) {
				t.Fatal("boolean history mutation returned true during valueAppCheck")
			}
			h.Replace("x")
			h.Reset("x")
			h.SetMaxEntries(2)
			if n := h.RemoveFunc(func(string) bool { matchCalls++; return true }); n != 0 {
				t.Fatalf("RemoveFunc returned %d during valueAppCheck, want 0", n)
			}
			return matchCalls
		}

		// 1. Unsubscribed history (revSource == nil) inside valueCheckOutput.
		unsub := NewNavigationHistory("a")
		unsub.Push("b")
		unsub.Push("c")
		unsub.GoTo(1)
		wantRev := unsub.rev
		wantID := unsub.CurrentID()
		var unsubMatchCalls int
		valueCheckOutput(func() Element {
			unsubMatchCalls = exerciseAllWrites(t, unsub)
			return nil
		})
		if unsub.revSource != nil {
			t.Fatal("unsubscribed history allocated revSource during valueAppCheck")
		}
		if unsubMatchCalls != 0 {
			t.Fatalf("unsubscribed RemoveFunc called match %d times during valueAppCheck", unsubMatchCalls)
		}
		assertNavHistoryState(t, unsub, []string{"a", "b", "c"}, 1)
		if unsub.rev != wantRev || unsub.CurrentID() != wantID || unsub.MaxEntries() != 0 {
			t.Fatalf("unsubscribed history mutated during valueAppCheck: rev=%d/%d id=%d/%d max=%d",
				unsub.rev, wantRev, unsub.CurrentID(), wantID, unsub.MaxEntries())
		}

		// 2. Subscribed history (revSource != nil, bound to app) inside windowRuntime.rerun.
		sub := NewNavigationHistory("a")
		sub.Push("b")
		sub.Push("c")
		sub.GoTo(1)
		v := newView(func(cx *Cx) Element {
			return Text(sub.CurrentSource().Get(cx)).ID("cur")
		})
		hd := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100})
		defer hd.Close()

		subWantRev := sub.rev
		subWantID := sub.CurrentID()
		var subMatchCalls int
		var rerunErr string
		hd.do(func() {
			_, rerunErr = hd.w.rerun(func() Element {
				subMatchCalls = exerciseAllWrites(t, sub)
				return nil
			})
		})
		if rerunErr != "" {
			t.Fatalf("rerun failed: %s", rerunErr)
		}
		if subMatchCalls != 0 {
			t.Fatalf("subscribed RemoveFunc called match %d times during valueAppCheck", subMatchCalls)
		}
		assertNavHistoryState(t, sub, []string{"a", "b", "c"}, 1)
		if sub.rev != subWantRev || sub.CurrentID() != subWantID || sub.MaxEntries() != 0 {
			t.Fatalf("subscribed history mutated during valueAppCheck: rev=%d/%d id=%d/%d max=%d",
				sub.rev, subWantRev, sub.CurrentID(), subWantID, sub.MaxEntries())
		}
		noErrors(t, hd)
	})
}

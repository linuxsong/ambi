package ui

import (
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

const textClickTestInterval = platform.DefaultDoubleClickInterval

func textClickHeadless(t *testing.T, root View) *Headless {
	t.Helper()
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 220, ManualClock: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	return h
}

func TestTextClickConfirmedAfterInterval(t *testing.T) {
	var calls []TextClickEvent
	h := textClickHeadless(t, newView(func(*Cx) Element {
		return Div().Column().AlignItems(Start).Padding(8).
			Child(Text("First line\nSecond line").ID("value").Selectable().Padding(4).
				OnClick(func(_ *Cx, e TextClickEvent) { calls = append(calls, e) }))
	}))
	p := selectableTextPoint(h, "value", 1, len("First line\nSec"))
	h.PressAt(p.X, p.Y)
	h.Advance(textClickTestInterval)
	h.ReleaseAt(p.X, p.Y)
	h.Advance(textClickTestInterval - time.Millisecond)
	if len(calls) != 0 {
		t.Fatalf("click fired before the interval: %+v", calls)
	}
	h.Advance(time.Millisecond)
	h.Advance(textClickTestInterval)
	if len(calls) != 1 {
		t.Fatalf("clicks: %+v, want one", calls)
	}
	var want Rect
	h.do(func() {
		n := h.w.presented.byID.get("value")
		line := n.para.Lines[1]
		box := n.contentBox()
		want = Rect{box.X + line.GlyphLeft, box.Y + line.Top(), line.GlyphRight - line.GlyphLeft, line.Height}
	})
	if got := calls[0]; !got.Pointer || got.X != p.X || got.Y != p.Y || got.Anchor != want {
		t.Fatalf("click %+v, want pointer %v and anchor %v", got, p, want)
	}
}

func TestTextClickDoubleClickSelectsWord(t *testing.T) {
	calls := 0
	h := textClickHeadless(t, newView(func(*Cx) Element {
		return Div().Column().AlignItems(Start).
			Child(Text("book guide news").ID("value").Selectable().
				OnClick(func(*Cx, TextClickEvent) { calls++ }))
	}))
	must(t, h.DoubleClick("value"))
	h.Advance(2 * textClickTestInterval)
	must(t, h.Press("mod-c"))
	if got := h.Clipboard(); calls != 0 || got != "guide" {
		t.Fatalf("double click called %d times and selected %q", calls, got)
	}
}

func TestTextClickDragCancels(t *testing.T) {
	calls := 0
	h := textClickHeadless(t, newView(func(*Cx) Element {
		return Div().Column().AlignItems(Start).
			Child(Text("some selectable text").ID("value").Selectable().
				OnClick(func(*Cx, TextClickEvent) { calls++ }))
	}))
	p := selectableTextPoint(h, "value", 0, 1)
	end := selectableTextPoint(h, "value", 0, 8)
	h.Drag(p.X, p.Y, end.X, end.Y)
	h.Advance(textClickTestInterval)
	must(t, h.Press("mod-c"))
	if calls != 0 || h.Clipboard() != "ome sel" {
		t.Fatalf("drag called %d times and selected %q", calls, h.Clipboard())
	}
	h.Drag(p.X, p.Y, p.X+3, p.Y)
	h.Advance(textClickTestInterval)
	if calls != 1 {
		t.Fatalf("small move called %d times, want 1", calls)
	}

	// Leaving the element on release also cancels a click that did not move far.
	r := mustBounds(t, h, "value")
	h.PressAt(p.X, r.Y+1)
	h.ReleaseAt(p.X, r.Y-1)
	h.Advance(textClickTestInterval)
	if calls != 1 {
		t.Fatalf("release outside activated text: %d callbacks", calls)
	}
}

func TestTextClickCanceled(t *testing.T) {
	for _, scenario := range []string{"elsewhere", "escape", "tab", "inactive", "removed", "disabled", "no callback", "changed text", "select all", "modified"} {
		t.Run(scenario, func(t *testing.T) {
			value, removed, disabled, callback := "some selectable text", false, false, true
			calls := 0
			root := newView(func(*Cx) Element {
				d := Div().Column().AlignItems(Start)
				if !removed {
					el := Text(value).ID("value").Selectable()
					if callback {
						el.OnClick(func(*Cx, TextClickEvent) { calls++ })
					}
					d.Child(Div().Disabled(disabled).Child(el))
				}
				return d.Child(Button("other", "Other"))
			})
			h := textClickHeadless(t, root)
			h.do(func() { (*platformHandler)(h.w).FocusChanged(true) })
			if scenario == "modified" {
				must(t, h.ClickWith("value", ModShift))
			} else {
				must(t, h.Click("value"))
			}
			switch scenario {
			case "elsewhere":
				must(t, h.Click("other"))
			case "escape", "tab":
				must(t, h.Press(scenario))
			case "inactive":
				h.do(func() { (*platformHandler)(h.w).FocusChanged(false) })
				h.do(func() { (*platformHandler)(h.w).FocusChanged(true) })
			case "removed":
				update(h, root, func() { removed = true })
			case "disabled":
				update(h, root, func() { disabled = true })
			case "no callback":
				update(h, root, func() { callback = false })
				update(h, root, func() { callback = true })
			case "select all":
				must(t, h.Press("mod-a"))
			case "changed text":
				update(h, root, func() { value = "changed text" })
				update(h, root, func() { value = "some selectable text" })
			}
			h.Advance(2 * textClickTestInterval)
			if calls != 0 {
				t.Fatalf("canceled click called %d times", calls)
			}
		})
	}
}

func TestTextClickPressDismissingLayer(t *testing.T) {
	for _, scenario := range []string{"same text", "another text", "double click", "drag", "right click", "agent", "enter", "space", "accessibility", "no trigger"} {
		t.Run(scenario, func(t *testing.T) {
			var first, second Ref
			opened, calls, dismissals := "", 0, 0
			var anchor Rect
			h := textClickHeadless(t, newView(func(*Cx) Element {
				d := Div().ID("root").Column().Gap(68).AlignItems(Start).
					ContextMenu(func(*Cx) []MenuItem { return []MenuItem{{Title: "Context option"}} })
				value := func(id string, ref *Ref) *TextElement {
					return Text("book guide news\nSecond line").ID(id).Ref(ref).Selectable().OnClick(func(_ *Cx, e TextClickEvent) {
						opened, anchor = id, e.Anchor
						calls++
					})
				}
				d.Child(value("first", &first), value("second", &second))
				if opened != "" {
					ref := &first
					if opened == "second" {
						ref = &second
					}
					a := Anchored(Text("Card").ID("card")).AnchorRect(anchor).OnDismiss(func(cx *Cx) {
						opened = ""
						dismissals++
						ref.Focus(cx)
					})
					if scenario != "no trigger" {
						a.Trigger(ref)
					}
					d.Child(a)
				}
				return d
			}))
			const id = "root/first"
			line := selectableTextPoint(h, id, 0, 7)
			secondLine := selectableTextPoint(h, id, 1, len("book guide news\nSec"))
			h.ClickAt(secondLine.X, secondLine.Y)
			h.Advance(textClickTestInterval)
			if opened != "first" || calls != 1 {
				t.Fatalf("first click: opened %q, calls %d", opened, calls)
			}
			switch scenario {
			case "same text", "no trigger":
				h.PressAt(line.X, line.Y)
				if opened != "" || dismissals != 1 {
					t.Fatalf("press: opened %q, dismissals %d", opened, dismissals)
				}
				h.ReleaseAt(line.X, line.Y)
			case "another text":
				must(t, h.Click("root/second"))
			case "double click":
				h.do(func() {
					h.w.pointer(platform.PointerEvent{
						Phase: platform.PointerDown, X: line.X, Y: line.Y, Button: platform.PointerButtonPrimary, Clicks: 1,
					})
				})
				h.ReleaseAt(line.X, line.Y)
				h.do(func() {
					e := platform.PointerEvent{Phase: platform.PointerDown, X: line.X, Y: line.Y, Button: platform.PointerButtonPrimary, Clicks: 2}
					h.w.pointer(e)
					e.Phase = platform.PointerUp
					h.w.pointer(e)
				})
				must(t, h.Press("mod-c"))
				if got := h.Clipboard(); got != "guide" {
					t.Fatalf("double click selected %q, want guide", got)
				}
			case "drag":
				from := selectableTextPoint(h, id, 0, 0)
				to := selectableTextPoint(h, id, 0, len("book"))
				h.Drag(from.X, from.Y, to.X, to.Y)
				must(t, h.Press("mod-c"))
				if got := h.Clipboard(); got != "book" {
					t.Fatalf("drag selected %q, want book", got)
				}
			case "right click":
				must(t, h.RightClick(id))
				if !hasLabel(h.Tree(), "Context option") {
					t.Fatal("right click did not open the ancestor's context menu")
				}
			case "agent":
				c := h.Agent()
				_, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapMutate}})
				must(t, err)
				obs, err := c.Observe(agent.ObserveParams{})
				must(t, err)
				_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: id, Op: agent.OpActivate})
				must(t, err)
			case "enter", "space":
				must(t, h.Press(scenario))
			case "accessibility":
				h.do(func() { (*platformHandler)(h.w).AXAction(id, "press") })
			}
			if opened != "" || dismissals != 1 || calls != 1 {
				t.Fatalf("dismissal: opened %q, dismissals %d, calls %d", opened, dismissals, calls)
			}
			h.Advance(2 * textClickTestInterval)
			want, wantCalls := "", 1
			switch scenario {
			case "another text":
				want, wantCalls = "second", 2
			case "no trigger":
				want, wantCalls = "first", 2
			}
			if opened != want || calls != wantCalls {
				t.Fatalf("after interval: opened %q, calls %d, want %q and %d", opened, calls, want, wantCalls)
			}
			noErrors(t, h)
		})
	}
}

func TestTextClickRightClick(t *testing.T) {
	calls, menus := 0, 0
	var selection string
	h := textClickHeadless(t, newView(func(*Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).OnContextMenu(func(cx *Cx, _, _ float32) {
			menus++
			if st := cx.w.states["root/value"]; st != nil && st.edit != nil && st.edit.hasSelection() {
				selection = st.edit.selected()
			}
		}).Child(Text("some selectable text").ID("value").Selectable().
			OnClick(func(*Cx, TextClickEvent) { calls++ }))
	}))
	must(t, h.Click("root/value"))
	must(t, h.RightClick("root/value"))
	h.Advance(2 * textClickTestInterval)
	if calls != 0 || menus != 1 {
		t.Fatalf("right click: %d activations and %d context menus", calls, menus)
	}
	must(t, h.Press("mod-a"))
	must(t, h.RightClick("root/value"))
	must(t, h.Press("mod-c"))
	if calls != 0 || menus != 2 || selection != "some selectable text" || h.Clipboard() != selection {
		t.Fatalf("right click changed selection: %d activations, %d menus, selection %q, copied %q",
			calls, menus, selection, h.Clipboard())
	}
}

func TestTextClickKeyboardAndAgent(t *testing.T) {
	var calls []TextClickEvent
	callback, shown := true, false
	const value = "First line\nSecond line"
	const id, menu = "root/value", "root/menu"
	root := newView(func(*Cx) Element {
		d := Div().ID("root").Column().AlignItems(Start).ContextMenu(func(*Cx) []MenuItem {
			return []MenuItem{{Title: "Context option", OnSelect: func(*Cx) {}}}
		})
		text := Text(value).ID("value").Selectable()
		if callback {
			text.OnClick(func(cx *Cx, e TextClickEvent) {
				calls = append(calls, e)
				shown = true
				cx.Focus(menu)
			})
		}
		d.Child(text)
		if shown {
			d.Child(Anchored(Button("menu", "Click menu")).Position(160, 65).OnDismiss(func(cx *Cx) {
				shown = false
				cx.Focus(id)
			}))
		}
		return d
	})
	h := textClickHeadless(t, root)
	must(t, h.Press("tab"))
	if got := h.Focused(); got != id {
		t.Fatalf("Tab focused %q, want %q", got, id)
	}
	var anchor Rect
	h.do(func() {
		n := h.w.presented.byID.get(id)
		l := n.para.Lines[0]
		cb := n.contentBox()
		anchor = Rect{cb.X + l.GlyphLeft, cb.Y + l.Top(), l.GlyphRight - l.GlyphLeft, l.Height}
	})
	check := func(want int) {
		t.Helper()
		center := anchor.Center()
		if len(calls) != want || calls[want-1] != (TextClickEvent{X: center.X, Y: center.Y, Anchor: anchor}) ||
			!shown || h.Focused() != menu {
			t.Fatalf("immediate activation: calls %+v, menu shown %v, focus %q, want %d calls and anchor %v",
				calls, shown, h.Focused(), want, anchor)
		}
		must(t, h.Press("escape"))
		if shown || h.Focused() != id {
			t.Fatalf("Escape left menu shown %v and focus %q", shown, h.Focused())
		}
	}

	must(t, h.Press("enter"))
	check(1)
	must(t, h.Press("space"))
	check(2)
	must(t, h.Press("shift-f10"))
	if !hasLabel(h.Tree(), "Context option") || len(calls) != 2 {
		t.Fatal("Shift+F10 did not open the ancestor menu")
	}
	must(t, h.Press("escape"))
	node := h.Find(id)
	if node.Role != string(RoleText) || !slices.Contains(node.Actions, agent.OpActivate) {
		t.Fatalf("clickable text semantics: %+v", node)
	}
	c := h.Agent()
	_, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapMutate}})
	must(t, err)
	obs, err := c.Observe(agent.ObserveParams{})
	must(t, err)
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: id, Op: agent.OpActivate})
	must(t, err)
	check(3)
	h.do(func() { (*platformHandler)(h.w).AXAction(id, "press") })
	check(4)
	update(h, root, func() { callback = false })
	if slices.Contains(h.Find(id).Actions, agent.OpActivate) {
		t.Fatal("activation remained in the semantics after removing the callback")
	}
}

func TestTextClickFocusRing(t *testing.T) {
	h := textClickHeadless(t, newView(func(*Cx) Element {
		return Div().Column().AlignItems(Start).Child(
			Text("Clickable").ID("value").Selectable().OnClick(func(*Cx, TextClickEvent) {}),
			Text("Selectable").ID("plain").Selectable(),
		)
	}))
	for _, want := range []struct{ focus, ring string }{{"value", "value"}, {"plain", ""}} {
		must(t, h.Press("tab"))
		focus := h.Focused()
		var ring string
		h.do(func() { ring = h.w.presented.focusRings.shown.focus })
		if focus != want.focus || ring != want.ring {
			t.Fatalf("Tab: focus %q, ring %q, want %+v", focus, ring, want)
		}
	}
}

func TestSelectableTextCursor(t *testing.T) {
	h := textClickHeadless(t, newView(func(*Cx) Element {
		click := func(*Cx, TextClickEvent) {}
		return Div().Column().AlignItems(Start).Child(
			Text("Clickable").ID("click").Selectable().OnClick(click),
			Text("Text cursor").ID("text").Selectable().OnClick(click).Cursor(CursorText),
			Text("Default cursor").ID("default").Selectable().Cursor(CursorDefault),
			Text("State cursor").ID("state").Selectable().OnClick(click).
				HoverStyle(func(s *Style) { s.Cursor(CursorGrab) }).
				ActiveStyle(func(s *Style) { s.Cursor(CursorGrabbing) }),
			Rich(Span("A link").Link(func(*Cx) {})).ID("rich").Selectable().OnClick(click),
		)
	}))
	fw := &fakeWindow{}
	h.do(func() { h.w.plat = fw })
	check := func(want Cursor) {
		t.Helper()
		var got Cursor
		h.do(func() { got = Cursor(fw.cursors[len(fw.cursors)-1]) })
		if got != want {
			t.Fatalf("cursor = %v, want %v", got, want)
		}
	}
	for _, want := range []struct {
		id     string
		cursor Cursor
	}{
		{"click", CursorPointer}, {"text", CursorText}, {"default", CursorDefault},
		{"rich/link0", CursorPointer}, {"state", CursorGrab},
	} {
		must(t, h.Hover(want.id))
		check(want.cursor)
	}
	p, err := h.center("state")
	must(t, err)
	h.PressAt(p.X, p.Y)
	check(CursorGrabbing)
	h.ReleaseAt(p.X, p.Y)
	check(CursorGrab)
}

func TestTextClickFirstVisibleLine(t *testing.T) {
	var click TextClickEvent
	h := textClickHeadless(t, newView(func(*Cx) Element {
		return Div().Column().Child(Div().ID("scroll").Column().Height(40).OverflowYScroll().Child(
			Text("First line\nVisible overflow").ID("value").Selectable().Height(9).Shrink(0).
				OnClick(func(_ *Cx, e TextClickEvent) { click = e }),
			Div().Height(150).Shrink(0),
		))
	}))
	const id = "scroll/value"
	var scroll float32
	h.do(func() {
		n := h.w.presented.byID.get(id)
		first := n.para.Lines[0]
		scroll = first.Top() + first.Height + 1
	})
	must(t, h.Scroll("scroll", scroll))
	var want Rect
	h.do(func() {
		f := h.w.presented
		n := f.byID.get(id)
		g := f.window(n)
		box := n.contentBox()
		line := n.para.Lines[1]
		want = g.rect(Rect{box.X + line.GlyphLeft, box.Y + line.Top(), line.GlyphRight - line.GlyphLeft, line.Height})
		if b := g.rect(n.bounds); !b.Intersect(g.clip).Empty() || want.Intersect(g.clip).Empty() {
			t.Errorf("fixture must clip the layout box %v and retain the line %v within %v", b, want, g.clip)
		}
		(*platformHandler)(h.w).AXAction(id, "press")
	})
	if click.Pointer || click.Anchor != want {
		t.Fatalf("activation anchor %v, want first visible line %v", click.Anchor, want)
	}
}

func TestTextClickMenu(t *testing.T) {
	var clicks, builds int
	h := textClickHeadless(t, newView(func(*Cx) Element {
		items := func(*Cx) []MenuItem {
			builds++
			return []MenuItem{{ID: "copy", Title: "Copy"}}
		}
		return Div().Column().AlignItems(Start).Gap(65).Child(
			Text("First line\nSecond line").ID("first").Selectable().Menu(items).
				OnClick(func(*Cx, TextClickEvent) { clicks++ }),
			Text("Another value").ID("second").Selectable().Menu(items),
		)
	}))
	var line Rect
	h.do(func() {
		n := h.w.presented.byID.get("first")
		l := n.para.Lines[1]
		cb := n.contentBox()
		line = Rect{cb.X + l.GlyphLeft, cb.Y + l.Top(), l.GlyphRight - l.GlyphLeft, l.Height}
	})
	p := line.Center()
	h.ClickAt(p.X, p.Y)
	h.Advance(textClickTestInterval - time.Millisecond)
	if h.Find("first/menu") != nil || builds != 0 {
		t.Fatal("items were built before the click was confirmed")
	}
	h.Advance(time.Millisecond)
	if menu := h.Find("first/menu"); menu == nil || menu.Bounds[1] != line.Y+line.Height+4 || h.Focused() != menu.ID {
		t.Fatalf("menu did not take focus below line %v: %+v, focus %q", line, menu, h.Focused())
	}
	if got := highlighted(h, "first/menu"); got != "" {
		t.Fatalf("pointer opening highlighted %q", got)
	}
	must(t, h.Press("escape"))
	if h.Find("first/menu") != nil || h.Focused() != "first" {
		t.Fatalf("Escape left focus on %q", h.Focused())
	}
	h.ClickAt(p.X, p.Y)
	h.Advance(textClickTestInterval)
	must(t, h.Click("second"))
	if h.Find("first/menu") != nil || h.Find("second/menu") != nil {
		t.Fatal("press did not close the first menu immediately")
	}
	h.Advance(textClickTestInterval)
	if h.Find("second/menu") == nil {
		t.Fatal("one click did not switch to the second menu")
	}
	must(t, h.Click("second"))
	h.Advance(2 * textClickTestInterval)
	if h.Find("second/menu") != nil || clicks != 0 {
		t.Fatalf("trigger reopened the menu or ran OnClick (%d calls)", clicks)
	}
	noErrors(t, h)
}

func TestTextClickMenuKeyboardFirstVisibleLine(t *testing.T) {
	h := textClickHeadless(t, newView(func(*Cx) Element {
		return Div().Column().Child(Div().ID("scroll").Column().Height(40).OverflowYScroll().Child(
			Text("First line\nVisible overflow").ID("value").Selectable().Height(9).Shrink(0).
				Menu(func(*Cx) []MenuItem { return []MenuItem{{Title: "Copy"}} }),
			Div().Height(150).Shrink(0),
		))
	}))
	const id = "scroll/value"
	const menu = id + "/menu"
	h.Focus(id)
	var scroll float32
	h.do(func() {
		first := h.w.presented.byID.get(id).para.Lines[0]
		scroll = first.Top() + first.Height + 1
	})
	must(t, h.Scroll("scroll", scroll))
	var anchor Rect
	h.do(func() {
		f := h.w.presented
		n := f.byID.get(id)
		g := f.window(n)
		l, box := n.para.Lines[1], n.contentBox()
		anchor = g.rect(Rect{box.X + l.GlyphLeft, box.Y + l.Top(), l.GlyphRight - l.GlyphLeft, l.Height})
		if b := g.rect(n.bounds); !b.Intersect(g.clip).Empty() || anchor.Intersect(g.clip).Empty() {
			t.Errorf("fixture must clip bounds %v and retain line %v within %v", b, anchor, g.clip)
		}
	})
	for _, key := range []string{"enter", "space"} {
		must(t, h.Press(key))
		if n := h.Find(menu); n == nil || n.Bounds[1] != anchor.Y+anchor.Height+4 || highlighted(h, menu) != menu+"/item0" {
			t.Fatalf("%s did not highlight the first item in a menu below %v: %+v", key, anchor, n)
		}
		must(t, h.Press("escape"))
	}
	noErrors(t, h)
}

func TestTextClickMenuAgentAndSelection(t *testing.T) {
	h := textClickHeadless(t, newView(func(*Cx) Element {
		text := Rich(Span("Some selectable text "), Span("with a link").Link(func(*Cx) {}))
		return text.ID("value").Selectable().Menu(func(*Cx) []MenuItem { return []MenuItem{{Title: "Copy"}} })
	}))
	const id, menu = "value", "value/menu"
	theme := LightTheme()
	theme.Selection, theme.SelectionInactive = RGB(0x1246ab), RGB(0xca791c)
	h.do(func() {
		h.app.SetTheme(theme)
		(*platformHandler)(h.w).FocusChanged(true)
	})
	h.Focus(id)
	must(t, h.Press("mod-a"))
	c := h.Agent()
	_, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}})
	must(t, err)
	check := func(open bool) {
		t.Helper()
		n := h.Find(id)
		if n.Expanded == nil || *n.Expanded != open || (h.Find(menu) != nil) != open {
			t.Fatalf("want expanded=%v, got %+v", open, n)
		}
		want := id
		if open {
			want = menu
		}
		if h.Focused() != want {
			t.Fatalf("focus %q, want %q", h.Focused(), want)
		}
	}
	check(false)
	must(t, act(t, h, c, id, agent.OpExpand))
	check(true)
	if got := highlighted(h, menu); got != menu+"/item0" {
		t.Fatalf("Agent expansion highlighted %q", got)
	}
	if a, i := quadsColored(h, theme.Selection), quadsColored(h, theme.SelectionInactive); a != 0 || i != 1 {
		t.Fatalf("menu selection quads active/inactive %d/%d, want 0/1", a, i)
	}
	must(t, act(t, h, c, id, agent.OpCollapse))
	check(false)
	must(t, act(t, h, c, id, agent.OpActivate))
	check(true)
	must(t, act(t, h, c, id, agent.OpActivate))
	check(false)
	h.do(func() { (*platformHandler)(h.w).AXAction(id, "press") })
	check(true)
	h.do(func() { (*platformHandler)(h.w).AXAction(id, "press") })
	check(false)
	noErrors(t, h)
}

func TestTextClickMenuRichLink(t *testing.T) {
	links := 0
	h := textClickHeadless(t, newView(func(*Cx) Element {
		return Div().Column().AlignItems(Start).Child(
			Rich(Span("Read the "), Span("documentation").Link(func(*Cx) { links++ })).ID("value").Selectable().
				Menu(func(*Cx) []MenuItem { return []MenuItem{{Title: "Copy"}} }),
		)
	}))
	must(t, h.Click("value/link0"))
	h.Advance(textClickTestInterval)
	if links != 1 || h.Find("value/menu") != nil {
		t.Fatalf("link opened menu or ran %d times, want one activation", links)
	}
	h.Focus("value")
	must(t, h.Press("enter"))
	must(t, h.Click("value/link0"))
	if links != 1 || h.Find("value/menu") != nil {
		t.Fatalf("dismissing the menu activated the link or left the menu open: %d activations", links)
	}
	noErrors(t, h)
}

type customIntervalPlatform struct {
	menuTestPlatform
	interval time.Duration
}

func (p *customIntervalPlatform) DoubleClickInterval() time.Duration { return p.interval }

func TestSelectableTextZeroDelayWithoutOnClickAndSingleValueInterval(t *testing.T) {
	// 1. Plain Selectable() text without OnClick has zero click delay and never arms textClick.
	h := textClickHeadless(t, newView(func(*Cx) Element {
		return Div().Column().AlignItems(Start).Child(
			Text("plain selectable text").ID("plain").Selectable(),
		)
	}))
	p0 := selectableTextPoint(h, "plain", 0, 0)
	p1 := selectableTextPoint(h, "plain", 0, len("plain"))
	h.PressAt(p0.X, p0.Y)
	h.do(func() {
		if h.w.interact.textClick.id != "" {
			t.Fatalf("plain Selectable armed pending textClick: %+v", h.w.interact.textClick)
		}
	})
	h.MoveAt(p1.X, p1.Y)
	h.ReleaseAt(p1.X, p1.Y)
	h.do(func() {
		if h.w.interact.textClick.stop != nil {
			t.Fatal("plain Selectable started a click timer on release")
		}
	})
	must(t, h.Press("mod-c"))
	if got := h.Clipboard(); got != "plain" {
		t.Fatalf("plain Selectable drag without advancing clock copied %q, want %q", got, "plain")
	}

	// 2. App.doubleClickInterval uses single-value Platform.DoubleClickInterval and
	// safely falls back to DefaultDoubleClickInterval when <= 0 or plat == nil.
	if got := h.App().doubleClickInterval(); got != platform.DefaultDoubleClickInterval {
		t.Fatalf("headless nil-platform interval = %v, want %v", got, platform.DefaultDoubleClickInterval)
	}
	plat := &customIntervalPlatform{interval: 220 * time.Millisecond}
	customApp := newApp(plat, nil)
	if got := customApp.doubleClickInterval(); got != 220*time.Millisecond {
		t.Fatalf("custom interval = %v, want 220ms", got)
	}
	plat.interval = 0
	if got := customApp.doubleClickInterval(); got != platform.DefaultDoubleClickInterval {
		t.Fatalf("zero interval fallback = %v, want %v", got, platform.DefaultDoubleClickInterval)
	}
	plat.interval = -10 * time.Millisecond
	if got := customApp.doubleClickInterval(); got != platform.DefaultDoubleClickInterval {
		t.Fatalf("negative interval fallback = %v, want %v", got, platform.DefaultDoubleClickInterval)
	}
}

func TestTextMenuSwitchFromClosedBuiltinTextUntracksCleanly(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		customMenu := false
		picked := false
		var root View
		root = newView(func(*Cx) Element {
			txt := Text("Selectable text").ID("item").Selectable()
			if customMenu {
				txt.Menu(func(*Cx) []MenuItem {
					return []MenuItem{{ID: "act", Title: "Custom Action", OnSelect: func(*Cx) { picked = true }}}
				})
			}
			return Div().ID("root").Column().AlignItems(Start).Child(txt)
		})
		h := headless(t, root)
		noErrors(t, h)
		const id = "root/item"

		// 1) Switching from an OPEN built-in selectable text menu to custom .Menu(...)
		// closes the old menu, untracks builtinTextMenus, and replaces st.menu cleanly.
		must(t, h.RightClick(id))
		if h.Find(id+"/menu/selectAll") == nil {
			t.Fatal("built-in selectable text menu did not open")
		}
		h.do(func() {
			if !slices.Contains(h.w.builtinTextMenus, id) {
				t.Fatalf("builtinTextMenus missing %q: %v", id, h.w.builtinTextMenus)
			}
		})
		update(h, root, func() { customMenu = true })
		noErrors(t, h)
		h.do(func() {
			st := h.w.states[id]
			if st == nil || st.menu == nil || st.menu.builtinText || st.menu.open {
				t.Fatalf("after open switch: st.menu = %+v", st)
			}
			if len(h.w.builtinTextMenus) != 0 {
				t.Fatalf("after open switch: builtinTextMenus not empty: %v", h.w.builtinTextMenus)
			}
		})

		// Switch back to plain Selectable text.
		update(h, root, func() { customMenu = false })
		noErrors(t, h)

		// 2) Switching from a CLOSED (!open) builtinText menuState that still has a
		// stale entry in builtinTextMenus must symmetrically untrack it in buildTextMenu.
		h.do(func() {
			st := h.w.state(id)
			st.menu = &menuState{open: false, builtinText: true}
			h.w.trackBuiltinTextMenu(id)
			customMenu = true
			h.w.invalidate(root)
		})
		noErrors(t, h)
		h.do(func() {
			st := h.w.states[id]
			if st == nil || st.menu == nil || st.menu.builtinText || st.menu.open {
				t.Fatalf("after closed switch: st.menu = %+v", st)
			}
			if len(h.w.builtinTextMenus) != 0 {
				t.Fatalf("after closed switch: stale builtinTextMenus leaked: %v", h.w.builtinTextMenus)
			}
		})

		// Custom .Menu(...) still opens and invokes its action normally afterward.
		h.Focus(id)
		must(t, h.Press("enter"))
		if h.Find(id+"/menu/act") == nil {
			t.Fatal("custom text menu did not open after builtin cleanup")
		}
		must(t, h.Click(id+"/menu/act"))
		if !picked {
			t.Fatal("custom text menu action did not fire")
		}
		noErrors(t, h)
	})
}

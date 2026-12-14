package ui

import (
	"testing"

	"github.com/linuxsong/ambi/agent"
)

func TestLayoutDirectionSources(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	var read, fixed, callback LayoutDirection
	root := newView(func(cx *Cx) Element { read = cx.LayoutDirection(); return Text("1") })
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	if read != ltr {
		t.Fatalf("default direction %v", read)
	}
	h.Run(func(a *App) {
		a.OpenWindow(WindowOptions{LayoutDirection: ltr}, newView(func(cx *Cx) Element {
			fixed = cx.LayoutDirection()
			return Text("2")
		}))
		a.OnSystemLocaleChange(func(Locale) { callback = a.resolvedDirection() })
	})
	h.SetSystemLocale(Locale{Languages: []string{"az-Arab"}})
	if callback != rtl || read != rtl || fixed != ltr {
		t.Fatalf("system change: callback %v, automatic %v, fixed %v", callback, read, fixed)
	}
	h.Run(func(a *App) { a.SetLayoutDirection(ltr) })
	h.Settle()
	if read != ltr {
		t.Fatal("application did not override the system")
	}
	h.Run(func(*App) { h.Window().SetLayoutDirection(rtl) })
	h.Settle()
	if read != rtl {
		t.Fatal("window did not override the application")
	}
	h.Run(func(*App) { h.Window().SetLayoutDirection(LayoutDirectionAutomatic) })
	h.Settle()
	if read != ltr {
		t.Fatal("window did not resume application inheritance")
	}
	h.Run(func(a *App) { a.SetLayoutDirection(LayoutDirectionAutomatic) })
	h.Settle()
	if read != rtl {
		t.Fatal("application did not resume system inheritance")
	}
	noErrors(t, h)
}

type layoutDirectionProbe struct {
	ComponentBase
	got LayoutDirection
}

func (p *layoutDirectionProbe) Build(cx *Cx) Element {
	p.got = cx.LayoutDirection()
	return Text("12")
}

func TestLayoutDirectionScopedBuildsAndPresentation(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	var childDirection, layerDirection, eventDirection LayoutDirection
	probe := &layoutDirectionProbe{}
	child := newView(func(cx *Cx) Element {
		childDirection = cx.LayoutDirection()
		return Div().Child(probe)
	})
	layer := newView(func(cx *Cx) Element { layerDirection = cx.LayoutDirection(); return Text("12") })
	var override LayoutDirection
	root := newView(func(cx *Cx) Element {
		return Div().Column().Child(Div().ID("scope").LayoutDirection(override).Child(
			Embed(child), Button("button", "Click").OnClick(func(cx *Cx) { eventDirection = cx.LayoutDirection() }),
			Anchored(Embed(layer)).PassThrough()))
	})
	h := NewHeadless(root, HeadlessOptions{LayoutDirection: rtl, verifyIncremental: true})
	defer h.Close()
	check := func(want LayoutDirection) {
		t.Helper()
		if childDirection != want || layerDirection != want || probe.got != want {
			t.Fatalf("got view %v, layer %v, component %v, want %v", childDirection, layerDirection, probe.got, want)
		}
		noErrors(t, h)
	}
	check(rtl)
	update(h, root, func() { override = ltr })
	check(ltr)
	var old *node
	h.do(func() { old = h.w.presented.byID.get("scope/button") })
	update(h, root, func() { override = LayoutDirectionAutomatic })
	check(rtl)
	if old.ts.layoutDirection != ltr {
		t.Fatal("old frame changed direction")
	}
	h.do(func() {
		h.Window().SetLayoutDirection(ltr)
		// Dispatch before the requested frame is built.
		if err := h.w.activate(h.w.presented.byID.get("scope/button")); err != nil {
			t.Error(err)
		}
	})
	if eventDirection != rtl {
		t.Fatalf("event read pending direction %v", eventDirection)
	}
	h.Settle()
	check(ltr)
}

func TestLayoutDirectionAgentAndPointer(t *testing.T) {
	const rtl = LayoutDirectionRightToLeft
	checked := true
	var clicks int
	var eventDirection LayoutDirection
	root := newView(func(cx *Cx) Element {
		return Div().ID("row").Role(RoleGroup).Row().JustifyContent(SpaceBetween).Child(
			Checkbox("check", checked).Text("First").OnToggle(func(cx *Cx, v bool) {
				checked = v
				clicks++
				eventDirection = cx.LayoutDirection()
			}), Button("last", "Last"))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 80, verifyIncremental: true})
	defer h.Close()
	h.Focus("row/check")
	left := h.Find("row/check").Bounds
	h.Run(func(*App) { h.Window().SetLayoutDirection(rtl) })
	h.Settle()
	noErrors(t, h)
	c, _ := agentHello(t, h, agent.CapMutate)
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	row := obs.Tree.Find("row")
	if row == nil || len(row.Children) != 2 || row.Children[0].ID != "row/check" || row.Children[1].ID != "row/last" {
		t.Fatalf("tree order after mirroring: %+v", row)
	}
	n := row.Children[0]
	if n.Bounds[0] <= left[0] || n.Bounds[0] <= row.Children[1].Bounds[0] || !n.Focused || n.Checked == nil || !*n.Checked || !checked {
		t.Fatalf("mirrored bounds %v, original %v, focus %v, value %v", n.Bounds, left, n.Focused, checked)
	}
	if _, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: n.ID, Op: agent.OpActivate}); err != nil {
		t.Fatal(err)
	}
	if checked || clicks != 1 || eventDirection != rtl {
		t.Fatalf("Agent activate: %v, %d, %v", checked, clicks, eventDirection)
	}
	h.ClickAt(n.Bounds[0]+n.Bounds[2]/2, n.Bounds[1]+n.Bounds[3]/2)
	if !checked || clicks != 2 {
		t.Fatal("physical pointer missed the mirrored target")
	}
	h.Press("tab")
	if h.Focused() != "row/last" {
		t.Fatalf("next Tab target %q", h.Focused())
	}
	noErrors(t, h)
}

// A component and its enclosing view can have different inherited directions.
// Keep the same Render output while the component's scope changes on hover.
func TestLayoutDirectionComponentCache(t *testing.T) {
	probe := &layoutDirectionProbe{}
	calls := 0
	root := newView(func(cx *Cx) Element {
		calls++
		return Div().Column().Child(Div().ID("scope").Size(80).
			HoverStyle(func(s *Style) { s.LayoutDirection(LayoutDirectionRightToLeft) }).Child(probe))
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	before := calls
	if probe.got != LayoutDirectionLeftToRight {
		t.Fatal(probe.got)
	}
	if err := h.Hover("scope"); err != nil {
		t.Fatal(err)
	}
	if calls != before || probe.got != LayoutDirectionRightToLeft {
		t.Fatalf("Render calls %d -> %d; Build direction %v", before, calls, probe.got)
	}
	h.HoverAt(300, 300)
	if probe.got != LayoutDirectionLeftToRight {
		t.Fatal("cached component kept hover direction")
	}
	noErrors(t, h)
}

func TestLayoutDirectionMoveAcrossAnonymousParents(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	moved := false
	label := Text("12").ID("value").PaddingStart(7)
	child := newView(func(*Cx) Element { return Div().ID("stable").Focusable().Child(label) })
	root := newView(func(*Cx) Element {
		left, right := Div().LayoutDirection(ltr), Div().LayoutDirection(rtl)
		if moved {
			right.Child(Embed(child))
		} else {
			left.Child(Embed(child))
		}
		return Div().Row().Child(left, right)
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	h.Focus("stable")
	check := func(direction LayoutDirection, left, right float32) {
		t.Helper()
		noErrors(t, h)
		if h.Focused() != "stable" {
			t.Fatal("focus lost on move")
		}
		h.do(func() {
			n := h.w.presented.byID.get("stable/value")
			if n == nil || n.ts.layoutDirection != direction || n.style.padding[3] != left || n.style.padding[1] != right {
				t.Errorf("moved element did not resolve its new scope")
			}
		})
	}
	check(ltr, 7, 0)
	update(h, root, func() { moved = true })
	check(rtl, 0, 7)
	update(h, root, func() { moved = false })
	check(ltr, 7, 0)
}

// A shared pointer already has an alias for its second ID scope. Hovering
// changes that occurrence's inputs; its committed component identity and
// the other occurrence's subscription must survive the change.
func TestLayoutDirectionSharedComponentSite(t *testing.T) {
	var left, right Value[string]
	left.Set("left")
	right.Set("right")
	shared := &boundaryCallback{build: func(cx *Cx) Element {
		source := &left
		if cx.LayoutDirection() == LayoutDirectionRightToLeft {
			source = &right
		}
		return Text(source.Get(cx)).ID("text")
	}}
	root := newView(func(*Cx) Element {
		return Div().Column().Child(Div().ID("first").Size(60).Child(shared),
			Div().ID("second").Size(60).HoverStyle(func(s *Style) { s.LayoutDirection(LayoutDirectionRightToLeft) }).Child(shared))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	defer h.Close()
	var second *componentSite
	for k, site := range h.w.componentSites {
		if k.scope == "second" {
			second = site
		}
	}
	if second == nil {
		t.Fatal("shared pointer has no second occurrence")
	}
	check := func(want string) {
		t.Helper()
		noErrors(t, h)
		if h.w.presented.byID.get("first/text").text != "left" || h.w.presented.byID.get("second/text").text != want ||
			!h.w.componentReadsValue(root, second) || len(h.w.componentSites) != 1 {
			t.Fatalf("changing the second occurrence's direction lost its identity or output, want %q", want)
		}
	}
	check("left")
	for range 2 {
		if err := h.Hover("second"); err != nil {
			t.Fatal(err)
		}
		check("right")
		h.HoverAt(180, 180)
		check("left")
	}
}

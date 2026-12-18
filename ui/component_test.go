package ui

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
)

// card is a component with an interactive element and a nested component.
type card struct {
	ComponentBase
	id      string
	onOK    func(cx *Cx)
	builds  *int
	idInner *string // cx.ID("ok") seen by Build
}

func (c *card) Build(cx *Cx) Element {
	*c.builds++
	if c.idInner != nil {
		*c.idInner = cx.ID("ok")
	}
	return Div().ID(c.id).Column().
		Child(Button("ok", "OK").OnClick(c.onOK)).
		Child(&badge{text: "new"})
}

type badge struct {
	ComponentBase
	text string
}

func (b *badge) Build(cx *Cx) Element { return Text(b.text).ID("badge") }

func TestComponentNestedAndInteractive(t *testing.T) {
	renders, builds, clicks := 0, 0, 0
	var inner string
	v := newView(func(cx *Cx) Element {
		renders++
		return Div().ID("panel").Child(&card{id: "c1", builds: &builds, idInner: &inner,
			onOK: func(cx *Cx) { clicks++ }})
	})
	h := headless(t, v)
	noErrors(t, h)
	if h.Find("panel/c1/ok") == nil || h.Find("panel/c1/badge") == nil {
		t.Fatalf("component elements missing: %+v", h.Tree())
	}
	if inner != "panel/ok" {
		t.Fatalf("cx.ID in Build = %q, want the component's scope", inner)
	}
	if err := h.Click("panel/c1/ok"); err != nil {
		t.Fatal(err)
	}
	if clicks != 1 || renders != 2 || builds != 2 {
		t.Fatalf("click: clicks=%d renders=%d builds=%d", clicks, renders, builds)
	}
	h.Focus("")
	if err := h.Press("tab"); err != nil {
		t.Fatal(err)
	}
	if got := h.Focused(); got != "panel/c1/ok" {
		t.Fatalf("focus = %q", got)
	}
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "panel/c1/ok", Op: agent.OpActivate}); err != nil {
		t.Fatal(err)
	}
	if clicks != 2 {
		t.Fatalf("agent activate: clicks=%d", clicks)
	}
	noErrors(t, h)
}

// Build results are reused while the view is not re-rendered.
func TestComponentBuildCachedWithView(t *testing.T) {
	builds := 0
	sib := &child{}
	v := newView(func(cx *Cx) Element {
		return Div().Child(&card{id: "c", builds: &builds, onOK: func(*Cx) {}}).Child(Embed(sib))
	})
	h := headless(t, v)
	if err := h.Click("child"); err != nil { // re-renders only the sibling view
		t.Fatal(err)
	}
	if builds != 1 || sib.renders != 2 {
		t.Fatalf("builds=%d sibling renders=%d", builds, sib.renders)
	}
	h.do(func() { h.w.invalidate(v) })
	if builds != 2 {
		t.Fatalf("builds after re-render = %d", builds)
	}
	noErrors(t, h)
}

// TestComponentBuildResultsReleasedWithRows checks that a view built again
// without rendering (a scrolled List) drops the Build results of rows that
// left, while keeping its output cached (ADR-016 §6.1, 2.3c).
func TestComponentBuildResultsReleasedWithRows(t *testing.T) {
	rows := make([]int, 200)
	for i := range rows {
		rows[i] = i
	}
	renders := 0
	v := newView(func(cx *Cx) Element {
		renders++
		return Div().ID("root").Column().SizeFull().Child(List("list", Slice(rows, func(i int) string { return fmt.Sprint(i) }),
			func(cx *Cx, item, _ int) Element { return &badge{text: fmt.Sprint(item)} }).RowHeight(20).Height(100))
	})
	h := headless(t, v)
	if err := h.Scroll("root/list", 2000); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		e, gen := h.w.views[v], h.w.presented.gen
		if renders != 1 || len(e.comps) == 0 {
			t.Errorf("renders=%d comps=%d: the scroll did not rebuild the view's rows", renders, len(e.comps))
			return
		}
		for _, r := range e.comps {
			if r.seen != gen {
				t.Errorf("kept the Build result of a row that left (%d results)", len(e.comps))
				return
			}
		}
	})
}

type noBuild struct{ ComponentBase }

type recursive struct {
	ComponentBase
	self bool
}

func (r *recursive) Build(cx *Cx) Element {
	if r.self {
		return r
	}
	return Div().Child(&recursive{})
}

func TestComponentErrors(t *testing.T) {
	var el Element
	v := newView(func(cx *Cx) Element { return Div().Child(Text("ok").ID("ok")).Child(el) })
	h := headless(t, v)
	for _, tc := range []struct {
		el   Element
		want string
	}{
		{&noBuild{}, "has no Build"},
		{&recursive{}, "nested more than 64"},
		{&recursive{self: true}, "nested more than 64"},
	} {
		el = tc.el
		before := len(h.Errors())
		h.do(func() { h.w.invalidate(v) })
		errs := h.Errors()
		if len(errs) != before+1 || !strings.Contains(errs[before].Error(), tc.want) {
			t.Fatalf("%T: errors %v, want %q", tc.el, errs[before:], tc.want)
		}
		if h.Find("ok") == nil {
			t.Fatal("previous frame lost")
		}
	}
}

// A Build returning a typed nil builds nothing.
type nilComponent struct{ ComponentBase }

func (*nilComponent) Build(cx *Cx) Element { return (*DivElement)(nil) }

func TestComponentNilResult(t *testing.T) {
	v := newView(func(cx *Cx) Element { return Div().Child(&nilComponent{}).Child(Text("x").ID("x")) })
	h := headless(t, v)
	noErrors(t, h)
	if h.Find("x") == nil {
		t.Fatal("sibling missing")
	}
}

type stateA struct{ n int }
type stateB struct{ n int }

func TestKeyedState(t *testing.T) {
	take := true
	var a1, a2, b1 *stateA
	var c1 *stateB
	v := newView(func(cx *Cx) Element {
		if take {
			a1 = KeyedState[stateA](cx, "a")
			a2 = KeyedState[stateA](cx, "other")
			b1 = KeyedState[stateA](cx, "a")
			c1 = KeyedState[stateB](cx, "a")
		}
		return Div()
	})
	h := headless(t, v)
	if a1 != b1 || a1 == a2 || a1.n != 0 || any(a1) == any(c1) {
		t.Fatal("same key must share a state; IDs and types must not")
	}
	a1.n, c1.n = 5, 7
	first := a1
	h.do(func() { h.w.invalidate(v) })
	if a1 != first || a1.n != 5 || c1.n != 7 {
		t.Fatalf("not kept across renders: %+v %+v", a1, c1)
	}
	// Frames without a render keep the states.
	take = false
	h.do(func() { h.w.markDirty() })
	take = true
	h.do(func() { h.w.invalidate(v) })
	if a1 != first {
		t.Fatal("dropped by a frame that did not render the view")
	}
	// A render that does not ask for them drops them.
	take = false
	h.do(func() { h.w.invalidate(v) })
	take = true
	h.do(func() { h.w.invalidate(v) })
	if a1 == first || a1.n != 0 {
		t.Fatalf("not dropped: %+v", a1)
	}
	noErrors(t, h)
}

func TestKeyedStateScopeAndRelease(t *testing.T) {
	type st struct{ _ int } // non-zero size so distinct allocations have distinct addresses
	var inChild, inRoot *st
	c := newView(func(cx *Cx) Element {
		inChild = KeyedState[st](cx, "s")
		return Div()
	})
	show := true
	v := newView(func(cx *Cx) Element {
		inRoot = KeyedState[st](cx, "s")
		d := Div()
		if show {
			d.Child(Div().ID("box").Child(Embed(c)))
		}
		return d
	})
	h := headless(t, v)
	if inChild == nil || inChild == inRoot {
		t.Fatal("each view must have its own state")
	}
	var ids []string
	h.do(func() {
		for k := range h.w.keyed {
			ids = append(ids, k.id)
		}
	})
	slices.Sort(ids)
	if strings.Join(ids, ",") != "box/s,s" {
		t.Fatalf("keyed IDs = %v", ids)
	}
	show = false
	h.do(func() { h.w.invalidate(v) })
	var n int
	h.do(func() { n = len(h.w.keyed) })
	if n != 1 {
		t.Fatalf("state of a removed view kept: %d states", n)
	}
	h.Window().Close()
	h.do(func() { n = len(h.w.keyed) })
	if n != 0 {
		t.Fatalf("states kept after close: %d", n)
	}
}

// hostedInner is the child view a hostedChart component keeps.
type hostedInner struct {
	value   int // set by the component
	hover   int // own state
	renders int
}

func (v *hostedInner) Render(cx *Cx) Element {
	v.renders++
	return Button("bump", fmt.Sprintf("%d/%d", v.value, v.hover)).OnClick(func(cx *Cx) { v.hover++ })
}

type hostedChart struct {
	ComponentBase
	id     string
	value  int
	builds *int
}

func (c *hostedChart) Build(cx *Cx) Element {
	*c.builds++
	inner := KeyedState[hostedInner](cx, c.id)
	inner.value = c.value
	cx.NotifyView(inner)
	return Div().ID(c.id).Child(Embed(inner))
}

func TestComponentHostedView(t *testing.T) {
	value, parentRenders, builds := 0, 0, 0
	sib := &child{}
	v := newView(func(cx *Cx) Element {
		parentRenders++
		return Div().Column().
			Child(Button("set", "set").OnClick(func(cx *Cx) { value++ })).
			Child(&hostedChart{id: "chart", value: value, builds: &builds}).
			Child(Embed(sib))
	})
	h := headless(t, v)
	var inner *hostedInner
	h.do(func() {
		for _, s := range h.w.keyed {
			if p, ok := s.val.(*hostedInner); ok {
				inner = p
			}
		}
	})
	if inner == nil || inner.renders != 1 || h.Find("chart/bump").Label != "0/0" {
		t.Fatalf("first frame: %+v", h.Find("chart/bump"))
	}
	gen := func() (g uint64) { h.do(func() { g = h.w.gen }); return }

	// The parent renders: the child view renders with the new value in
	// the same frame, and no further frame is needed.
	g0 := gen()
	h.do(func() { value = 1; h.w.invalidate(v) })
	if g := gen(); g != g0+1 {
		t.Fatalf("parent render built %d frames, want 1", g-g0)
	}
	if parentRenders != 2 || inner.renders != 2 || builds != 2 || h.Find("chart/bump").Label != "1/0" {
		t.Fatalf("parent render: parent=%d inner=%d builds=%d label=%q",
			parentRenders, inner.renders, builds, h.Find("chart/bump").Label)
	}

	// The child view's own event re-renders only the child view.
	if err := h.Click("chart/bump"); err != nil {
		t.Fatal(err)
	}
	if parentRenders != 2 || inner.renders != 3 || builds != 2 || h.Find("chart/bump").Label != "1/1" {
		t.Fatalf("inner click: parent=%d inner=%d builds=%d label=%q",
			parentRenders, inner.renders, builds, h.Find("chart/bump").Label)
	}

	// Unrelated frames render neither.
	if err := h.Click("child"); err != nil {
		t.Fatal(err)
	}
	if parentRenders != 2 || inner.renders != 3 || builds != 2 {
		t.Fatalf("sibling click: parent=%d inner=%d builds=%d", parentRenders, inner.renders, builds)
	}

	// The parent's own event: same frame again, child state kept.
	if err := h.Click("set"); err != nil {
		t.Fatal(err)
	}
	if parentRenders != 3 || inner.renders != 4 || h.Find("chart/bump").Label != "2/1" {
		t.Fatalf("parent click: parent=%d inner=%d label=%q", parentRenders, inner.renders, h.Find("chart/bump").Label)
	}
	noErrors(t, h)
}

// A component rejecting its options with Fail fails the frame like a
// build error: the error is reported and the previous frame stays.
func TestFailElement(t *testing.T) {
	bad := false
	v := newView(func(cx *Cx) Element {
		if bad {
			return Div().ID("root").Child(Fail(fmt.Errorf("widget %q: bad option", "w")))
		}
		return Div().ID("root").Child(Text("ok").ID("ok")).Child(Fail(nil))
	})
	h := headless(t, v)
	if errs := h.Errors(); len(errs) > 0 || h.Find("root/ok") == nil {
		t.Fatalf("errors %v", errs)
	}
	h.Run(func(app *App) { bad = true; app.SetTheme(LightTheme()) })
	errs := h.Errors()
	if len(errs) != 1 || errs[0].Error() != `widget "w": bad option` {
		t.Fatalf("errors %v", errs)
	}
	if h.Find("root/ok") == nil {
		t.Fatal("previous frame not kept")
	}
}

func TestFailJoinedInvalidInputReportsBuildError(t *testing.T) {
	var failure error
	h := headless(t, newView(func(*Cx) Element {
		if failure != nil {
			return Fail(failure)
		}
		return Text("previous").ID("ok")
	}))
	h.Run(func(a *App) {
		failure = errors.Join(ErrInvalidInput, io.ErrUnexpectedEOF)
		a.SetTheme(LightTheme())
	})
	if errs := h.Errors(); len(errs) != 1 || errs[0] != failure {
		t.Fatalf("build errors = %v, want the original joined error once", errs)
	}
	if h.Find("ok") == nil {
		t.Fatal("failed build replaced the previous frame")
	}
}

// DivElement.Value reaches the semantic tree; Beside layers sit right of their
// anchor and flip left at the window edge.
func TestDivValueAndBesideLayer(t *testing.T) {
	x := float32(20)
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").SizeFull().Child(
			Div().ID("gauge").Role(RoleSlider).Label("Load").Value("42%").Size(10).Absolute().Left(x).Top(20).
				Child(Anchored(Div().ID("tip").Width(100).Height(30)).Beside().Gap(8).PassThrough()))
	})
	h := headless(t, v)
	if n := h.Find("root/gauge"); n.Value != "42%" || n.Label != "Load" {
		t.Fatalf("node %+v", n)
	}
	if b := h.Find("root/gauge/tip").Bounds; b[0] != 38 || b[1] != 12 {
		t.Errorf("beside at %v, want x 38 y 12", b)
	}
	x = 350 // no room on the right of 400: flips to the left
	h.Run(func(app *App) { app.SetTheme(LightTheme()) })
	if b := h.Find("root/gauge/tip").Bounds; b[0] != 350-8-100 {
		t.Errorf("flipped beside at %v", b)
	}
}

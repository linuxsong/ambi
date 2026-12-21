package ui

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// viewFunc adapts a function to View for tests.
type viewFunc struct{ fn func(cx *Cx) Element }

func (v *viewFunc) Render(cx *Cx) Element { return v.fn(cx) }

func newView(fn func(cx *Cx) Element) *viewFunc { return &viewFunc{fn: fn} }

func headless(t *testing.T, v View) *Headless {
	t.Helper()
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
	t.Cleanup(h.Close)
	return h
}

func noErrors(t *testing.T, h *Headless) {
	t.Helper()
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestModalFocusReturnsThroughLiveStack(t *testing.T) {
	parent, child := false, false
	v := newView(func(*Cx) Element {
		root := Div().ID("root").Child(Button("open", "Open"))
		if parent {
			root.Child(Dialog("parent").Confirm("Open child", nil))
		}
		if child {
			root.Child(Dialog("child").Cancel("Close", nil))
		}
		return root
	})
	h := headless(t, v)
	h.Focus("root/open")
	check := func(depth int, focus string) {
		t.Helper()
		h.do(func() {
			if len(h.w.modalFocus) != depth || h.w.focus != focus {
				t.Errorf("stack=%+v focus=%q, want depth %d focus %q", h.w.modalFocus, h.w.focus, depth, focus)
			}
		})
	}
	update(h, v, func() { parent = true })
	for range 200 {
		update(h, v, func() { child = true })
		check(2, "root/child/cancel")
		update(h, v, func() { child = false })
		check(1, "root/parent/confirm")
	}
	update(h, v, func() { parent = false })
	check(0, "root/open")

	// Removing a covered parent must not strand the child's return focus.
	update(h, v, func() { parent = true })
	update(h, v, func() { child = true })
	update(h, v, func() { parent = false })
	check(1, "root/child/cancel")
	update(h, v, func() { child = false })
	check(0, "root/open")
	noErrors(t, h)
}

func TestGenerationNeverReusedAndFailKeepsOld(t *testing.T) {
	dup := false
	v := newView(func(cx *Cx) Element {
		d := Div().Child(Button("a", "A"))
		if dup {
			d.Child(Button("a", "again"))
		}
		return d
	})
	h := headless(t, v)
	var gen1, presented1 uint64
	h.do(func() { gen1, presented1 = h.w.gen, h.w.presented.gen })
	h.do(func() { dup = true; h.w.invalidate(v) })
	var gen2, presented2 uint64
	h.do(func() { gen2, presented2 = h.w.gen, h.w.presented.gen })
	if len(h.Errors()) == 0 || !strings.Contains(h.Errors()[0].Error(), "duplicate element ID") {
		t.Fatalf("expected duplicate ID error, got %v", h.Errors())
	}
	if gen2 <= gen1 {
		t.Fatalf("generation not consumed by failed build: %d -> %d", gen1, gen2)
	}
	if presented2 != presented1 {
		t.Fatalf("failed build replaced the presented frame: %d -> %d", presented1, presented2)
	}
	if h.Find("a") == nil {
		t.Fatal("old frame lost")
	}
	h.do(func() { dup = false; h.w.invalidate(v) })
	var presented3 uint64
	h.do(func() { presented3 = h.w.presented.gen })
	if presented3 <= gen2 {
		t.Fatalf("new frame reused a generation: %d <= %d", presented3, gen2)
	}
}

type child struct {
	n       int
	renders int
}

func (c *child) Render(cx *Cx) Element {
	c.renders++
	return Button("child", fmt.Sprintf("child %d", c.n)).OnClick(func(cx *Cx) { c.n++ })
}

func TestViewCaching(t *testing.T) {
	c := &child{}
	parentRenders, count := 0, 0
	v := newView(func(cx *Cx) Element {
		parentRenders++
		return Div().Column().
			Child(Button("parent", fmt.Sprintf("parent %d", count)).OnClick(func(cx *Cx) { count++ })).
			Child(Embed(c))
	})
	h := headless(t, v)
	if err := h.Click("parent"); err != nil {
		t.Fatal(err)
	}
	if parentRenders != 2 || c.renders != 1 {
		t.Fatalf("parent click: parent=%d child=%d renders", parentRenders, c.renders)
	}
	if err := h.Click("child"); err != nil {
		t.Fatal(err)
	}
	if parentRenders != 2 || c.renders != 2 {
		t.Fatalf("child click: parent=%d child=%d renders", parentRenders, c.renders)
	}
	if got := h.Find("child").Label; got != "child 1" {
		t.Fatalf("child label = %q", got)
	}
	noErrors(t, h)
}

func TestHoverActiveDisabledAndCapture(t *testing.T) {
	clicks := map[string]int{}
	disabled := true
	v := newView(func(cx *Cx) Element {
		mk := func(id string) *DivElement {
			return Div().ID(id).Size(80).Background(RGB(0x111111)).
				HoverStyle(func(s *Style) { s.Background(RGB(0x222222)) }).
				OnClick(func(cx *Cx) { clicks[id]++ })
		}
		return Div().Row().Gap(10).
			Child(mk("a")).Child(mk("b")).Child(mk("off").Disabled(disabled))
	})
	h := headless(t, v)
	if err := h.Hover("a"); err != nil {
		t.Fatal(err)
	}
	var bg Color
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("a")
		s := n.style
		if override, ok := f.paintOverrides[n]; ok {
			s = override
		}
		bg = s.bg
	})
	if bg != RGB(0x222222) {
		t.Fatalf("hover style not applied: %+v", bg)
	}
	// Press on a, release on b: no click anywhere.
	pa, _ := h.center("a")
	pb, _ := h.center("b")
	h.do(func() { h.w.pointer(pe(pDown, pa)) })
	h.do(func() { h.w.pointer(pe(pMove, pb)) })
	h.do(func() { h.w.pointer(pe(pUp, pb)) })
	if clicks["a"] != 0 || clicks["b"] != 0 {
		t.Fatalf("capture violated: %v", clicks)
	}
	if err := h.Click("off"); err != nil {
		t.Fatal(err)
	}
	if clicks["off"] != 0 {
		t.Fatal("disabled element was clicked")
	}
	if n := h.Find("off"); !n.Disabled || len(n.Actions) != 0 {
		t.Fatalf("disabled semantics: %+v", n)
	}
	h.do(func() { disabled = false; h.w.invalidate(v) })
	if err := h.Click("off"); err != nil {
		t.Fatal(err)
	}
	if clicks["off"] != 1 {
		t.Fatal("re-enabled element not clickable")
	}
}

func TestActiveCursorWithoutMove(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Div().ID("pan").Size(80).Cursor(CursorGrab).
			ActiveStyle(func(s *Style) { s.Cursor(CursorGrabbing) }).
			OnDrag(func(cx *Cx, e DragEvent) {}))
	})
	h := headless(t, v)
	fw := &fakeWindow{}
	h.do(func() { h.w.plat = fw })
	p, _ := h.center("pan")
	for _, step := range []struct {
		kind platform.PointerPhase
		want platform.Cursor
	}{{pMove, platform.CursorGrab}, {pDown, platform.CursorGrabbing}, {pUp, platform.CursorGrab}} {
		var got platform.Cursor
		h.do(func() { h.w.pointer(pe(step.kind, p)) })
		h.do(func() { got = fw.cursors[len(fw.cursors)-1] })
		if got != step.want {
			t.Fatalf("after pointer %v: cursor %v, want %v", step.kind, got, step.want)
		}
	}
	noErrors(t, h)
}

func TestOverlayBlocksClicks(t *testing.T) {
	clicked := false
	v := newView(func(cx *Cx) Element {
		return Div().SizeFull().
			Child(Button("under", "Under").OnClick(func(cx *Cx) { clicked = true })).
			Child(Div().ID("overlay").Absolute().Inset(0).Background(RGBA(0, 0.3)))
	})
	h := headless(t, v)
	err := h.Click("under")
	if err == nil || !strings.Contains(err.Error(), "covered") {
		t.Fatalf("expected covered error, got %v", err)
	}
	p, _ := h.center("overlay")
	h.ClickAt(p.X, p.Y)
	if clicked {
		t.Fatal("click went through the overlay")
	}
}

func TestFocusDropsWhenElementDisappears(t *testing.T) {
	show := true
	v := newView(func(cx *Cx) Element {
		d := Div().Column()
		if show {
			d.Child(Button("x", "X"))
		}
		return d.Child(Button("y", "Y"))
	})
	h := headless(t, v)
	h.Focus("x")
	if h.Focused() != "x" {
		t.Fatal("focus not set")
	}
	h.do(func() { show = false; h.w.invalidate(v) })
	if f := h.Focused(); f != "" {
		t.Fatalf("focus should be cleared, got %q", f)
	}
}

func TestResizeDoesNotChangeSemanticRev(t *testing.T) {
	v := newView(func(cx *Cx) Element { return Div().Child(Button("b", "B")) })
	h := headless(t, v)
	rev := h.Rev()
	h.Resize(500, 400, 2)
	if h.Rev() != rev {
		t.Fatalf("resize changed rev %d -> %d", rev, h.Rev())
	}
	if got := h.Find("b").Bounds; got[2] == 0 {
		t.Fatalf("bad bounds %v", got)
	}
}

var testDispatch = NewAction("test.dispatch", Interact)

func TestActionDispatchAndKeymap(t *testing.T) {
	act := testDispatch
	var log []string
	v := newView(func(cx *Cx) Element {
		return Div().ID("outer").On(act.Handle(func(cx *Cx) error { log = append(log, "outer"); return nil })).
			Child(Div().ID("inner").On(act.Handle(func(cx *Cx) error { log = append(log, "inner"); return errors.New("boom") })).
				Child(Button("btn", "Go").Action(act))).
			Child(Button("other", "Other").Action(act))
	})
	h := headless(t, v)
	h.Run(func(app *App) { app.BindKeys(Key("mod-k", act)) })
	if err := h.Click("outer/inner/btn"); err != nil {
		t.Fatal(err)
	}
	if err := h.Click("outer/other"); err != nil {
		t.Fatal(err)
	}
	h.Focus("outer/inner/btn")
	if err := h.Press("mod-k"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(log, ",") != "inner,outer,inner" {
		t.Fatalf("dispatch order = %v", log)
	}
	if errs := h.Errors(); len(errs) != 2 || !strings.Contains(errs[0].Error(), "boom") {
		t.Fatalf("handler errors = %v", errs)
	}
}

var testMenuAct = NewAction("test.menu", Interact)

// Menu shortcuts work without a native menu bar; BindKeys wins on clashes.
func TestMenuKeysAreBindings(t *testing.T) {
	var log []string
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").
			On(testMenuAct.Handle(func(cx *Cx) error { log = append(log, "menu"); return nil })).
			On(testDispatch.Handle(func(cx *Cx) error { log = append(log, "bound"); return nil }))
	})
	h := headless(t, v)
	h.Run(func(app *App) {
		app.BindKeys(Key("mod-j", testDispatch))
		app.SetMenus(Menu{Title: "T", Items: []MenuItem{
			{Title: "M", Keys: "mod-m", Action: testMenuAct},
			{Title: "J", Keys: "mod-j", Action: testMenuAct},
		}})
	})
	for _, k := range []string{"mod-m", "mod-j"} {
		if err := h.Press(k); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(log, ",") != "menu,bound" {
		t.Fatalf("got %v", log)
	}
}

func TestScrollContainer(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		col := Div().ID("scroll").Column().Width(200).Height(100).OverflowYScroll()
		for i := 0; i < 20; i++ {
			col.Child(Div().ID(fmt.Sprint("r", i)).Height(30).Shrink(0))
		}
		return Div().Child(col)
	})
	h := headless(t, v)
	if err := h.Scroll("scroll", 1000); err != nil {
		t.Fatal(err)
	}
	var sy, maxY float32
	h.do(func() { n := h.w.presented.byID.get("scroll"); sy, maxY = n.scroll.Y, n.scrollMax.Y })
	if maxY != 500 || sy != 500 {
		t.Fatalf("scroll = %v / %v, want 500/500", sy, maxY)
	}
	if err := h.Click("scroll/r19"); err != nil {
		t.Fatalf("last row not reachable after scrolling: %v", err)
	}
	if err := h.Click("scroll/r0"); err == nil {
		t.Fatal("first row should be scrolled out of view")
	}
}

func TestHiddenAncestorPreservesScrollOffset(t *testing.T) {
	hidden := false
	v := newView(func(cx *Cx) Element {
		scroll := Div().ID("scroll").Column().Height(100).OverflowYScroll().
			Child(Div().ID("content").Height(400).Shrink(0))
		return Div().ID("parent").Column().Hidden(hidden).Child(scroll)
	})
	h := headless(t, v)
	if err := h.Scroll("parent/scroll", 140); err != nil {
		t.Fatal(err)
	}
	contentY := func() float32 { return mustBounds(t, h, "parent/scroll/content").Y }
	if y := contentY(); y != -140 {
		t.Fatalf("scrolled content at %g, want -140", y)
	}
	update(h, v, func() { hidden = true })
	update(h, v, func() { hidden = false })
	if y := contentY(); y != -140 {
		t.Fatalf("restored content at %g, want -140", y)
	}
	noErrors(t, h)
}

type rowItem struct{ id int }

func TestVirtualList(t *testing.T) {
	items := make([]rowItem, 10000)
	for i := range items {
		items[i].id = i
	}
	built := 0
	v := newView(func(cx *Cx) Element {
		return Div().Column().SizeFull().Child(
			List("list", Slice(items, func(r rowItem) string { return fmt.Sprint(r.id) }),
				func(cx *Cx, r rowItem, i int) Element {
					built++
					return Button("b", fmt.Sprint("row ", r.id)).OnClick(func(cx *Cx) {})
				}).RowHeight(20).Grow(1))
	})
	h := headless(t, v)
	if built > 40 {
		t.Fatalf("built %d rows for a 300px viewport", built)
	}
	if h.Find("list/9999") != nil || h.Find("list/0/b") == nil {
		t.Fatal("unexpected rows present")
	}
	if err := h.Scroll("list", 1e9); err != nil {
		t.Fatal(err)
	}
	if err := h.Click("list/9999/b"); err != nil {
		t.Fatalf("last row: %v", err)
	}
	noErrors(t, h)
}

func TestTextFieldEditing(t *testing.T) {
	value := ""
	submitted := ""
	v := newView(func(cx *Cx) Element {
		return Div().Column().Child(TextField("f", value).OnChange(func(_ *Cx, s string) { value = s }).Placeholder("Name").OnSubmit(func(cx *Cx) { submitted = value }))
	})
	h := headless(t, v)
	if n := h.Find("f"); n.Label != "Name" || n.Value != "" {
		t.Fatalf("field semantics %+v", n)
	}
	if err := h.Click("f"); err != nil {
		t.Fatal(err)
	}
	h.Type("héllo wörld")
	for i := 0; i < 3; i++ {
		h.Press("left")
	}
	h.Press("shift-left")
	h.Press("shift-left")
	if txt, c, a := h.FieldText("f"); txt != "héllo wörld" || c != len("héllo ") || a != len("héllo wö") {
		t.Fatalf("editor = %q caret %d anchor %d", txt, c, a)
	}
	h.Press("backspace")
	h.Type("W")
	h.Press("mod-a")
	h.Press("mod-c")
	h.Press("end")
	h.Press("mod-v")
	if value != "héllo Wrldhéllo Wrld" {
		t.Fatalf("value = %q", value)
	}
	h.Press("enter")
	if submitted != value {
		t.Fatalf("submitted %q", submitted)
	}
	h.Type("\x00a\nb")
	if !strings.HasSuffix(value, "a b") || strings.ContainsRune(value, 0) {
		t.Fatalf("sanitize failed: %q", value)
	}
	// External change resets the editor.
	h.do(func() { value = "reset"; h.w.invalidate(v) })
	if txt, c, _ := h.FieldText("f"); txt != "reset" || c != 5 {
		t.Fatalf("external change: %q %d", txt, c)
	}
}

func TestHandleUpdateFromGoroutine(t *testing.T) {
	n := 0
	var hd *Handle
	var once sync.Once
	ready := make(chan struct{})
	v := newView(func(cx *Cx) Element {
		once.Do(func() { hd = cx.Handle(); close(ready) })
		return Text(fmt.Sprint("n=", n)).ID("t")
	})
	h := headless(t, v)
	<-ready
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); hd.Update(func(cx *Cx) { n++ }) }()
	}
	wg.Wait()
	deadline := time.Now().Add(2 * time.Second)
	for h.Find("t").Label != "n=10" {
		if time.Now().After(deadline) {
			t.Fatalf("label = %q", h.Find("t").Label)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Handle.Update is inlined at the call site, so the Cx it hands to fn does
// not escape: an update allocates only the closures it queues.
func TestHandleUpdateKeepsCxOffHeap(t *testing.T) {
	n := 0
	var hd *Handle
	v := newView(func(cx *Cx) Element {
		hd = cx.Handle()
		return Text(fmt.Sprint("n=", n)).ID("t")
	})
	h := headless(t, v)
	var allocs float64
	h.do(func() {
		a := h.app
		allocs = testing.AllocsPerRun(100, func() {
			hd.Update(func(cx *Cx) { n++ })
			a.mu.Lock()
			q := a.queue
			a.queue = a.queue[:0]
			a.mu.Unlock()
			for _, fn := range q {
				fn()
			}
		})
	})
	if n < 100 {
		t.Fatalf("ran %d updates, want at least 100", n)
	}
	// fn's closure and the one queued by Update.
	if allocs > 2 {
		t.Errorf("Handle.Update allocates %v times, want at most 2", allocs)
	}
}

func TestTransitionsDoNotChangeRev(t *testing.T) {
	v := newView(func(cx *Cx) Element { return Div().Child(Button("b", "B")) })
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, ManualClock: true})
	defer h.Close()
	rev := h.Rev()
	bg := func() Color {
		var c Color
		h.do(func() {
			f := h.w.presented
			n := f.byID.get("b")
			s := n.style
			if override, ok := f.paintOverrides[n]; ok {
				s = override
			}
			c = s.bg
		})
		return c
	}
	start := bg()
	if err := h.Hover("b"); err != nil {
		t.Fatal(err)
	}
	if !h.Animating() || bg() != start {
		t.Fatalf("hover should start a transition from %v, got %v", start, bg())
	}
	h.Advance(60 * time.Millisecond)
	mid := bg()
	if mid == start || mid == h.App().theme.SurfaceHover {
		t.Fatalf("expected an intermediate color, got %v", mid)
	}
	h.Advance(200 * time.Millisecond)
	if bg() != h.App().theme.SurfaceHover || h.Animating() {
		t.Fatalf("transition did not finish: %v animating=%v", bg(), h.Animating())
	}
	if h.Rev() != rev {
		t.Fatalf("animation frames changed rev %d -> %d", rev, h.Rev())
	}
}

func TestGrowingScrollContainerFillsFreeSpace(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		col := Div().ID("scroll").Column().Grow(1).OverflowYScroll()
		for i := 0; i < 100; i++ {
			col.Child(Div().Height(30).Shrink(0))
		}
		return Div().Column().Child(col).Child(Div().ID("footer").Height(40).Child(Button("ok", "OK")))
	})
	h := headless(t, v)
	var sh, fy float32
	h.do(func() {
		sh = h.w.presented.byID.get("scroll").bounds.Height
		fy = h.w.presented.byID.get("footer").bounds.Y
	})
	if sh != 260 || fy != 260 {
		t.Fatalf("scroll height %v footer y %v, want 260/260", sh, fy)
	}
	if err := h.Click("footer/ok"); err != nil {
		t.Fatal(err)
	}
}

func TestScrollToIndex(t *testing.T) {
	items := make([]rowItem, 100000)
	for i := range items {
		items[i].id = i
	}
	var cx0 *Cx
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().
			Child(Button("go", "Go").OnClick(func(cx *Cx) { cx.ScrollToIndex("root/list", len(items)-1, ScrollOptions{}) })).
			Child(List("list", Slice(items, func(r rowItem) string { return fmt.Sprint(r.id) }),
				func(cx *Cx, r rowItem, i int) Element { return Text(fmt.Sprint("row ", r.id)).ID("t") }).
				RowHeight(22).Grow(1))
	})
	_ = cx0
	h := headless(t, v)
	if err := h.Click("root/go"); err != nil {
		t.Fatal(err)
	}
	if h.Find("root/list/99999/t") == nil {
		var sy float32
		h.do(func() { sy = h.w.states["root/list"].scroll.Y })
		t.Fatalf("last row not built; scroll=%v", sy)
	}
}

func TestModalScope(t *testing.T) {
	open := false
	clicked := 0
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").Column().Gap(8).
			Child(Button("behind", "Behind").OnClick(func(cx *Cx) { clicked++ })).
			Child(Button("open", "Open").OnClick(func(cx *Cx) { open = true }))
		if open {
			root.Child(Overlay("dlg").Child(
				Div().Column().Gap(8).Padding(16).Background(White).
					Child(Text("Sure?")).
					Child(Button("ok", "OK").OnClick(func(cx *Cx) { open = false })).
					Child(Button("cancel", "Cancel").OnClick(func(cx *Cx) { open = false }))))
		}
		return root
	})
	h := headless(t, v)
	if err := h.Click("root/open"); err != nil {
		t.Fatal(err)
	}
	if f := h.Focused(); f != "root/dlg/ok" {
		t.Fatalf("focus should move into the dialog, got %q", f)
	}
	if n := h.Find("root/dlg"); n == nil || n.Role != "dialog" {
		t.Fatalf("dialog semantics: %+v", n)
	}
	// Clicks and focus outside the modal are blocked.
	p, _ := h.center("root/behind")
	h.ClickAt(p.X, p.Y)
	h.Focus("root/behind")
	if clicked != 0 || h.Focused() != "root/dlg/ok" {
		t.Fatalf("modal leaked: clicked=%d focus=%q", clicked, h.Focused())
	}
	// Tab cycles inside the dialog only.
	h.Press("tab")
	h.Press("tab")
	if f := h.Focused(); f != "root/dlg/ok" {
		t.Fatalf("tab left the dialog: %q", f)
	}
	// Agents cannot act behind the dialog.
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	obs, _ := c.Observe(agent.ObserveParams{})
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/behind", Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrDisabled {
		t.Fatalf("agent acted behind modal: %v", err)
	}
	h.Press("enter")
	if h.Find("root/dlg") != nil {
		t.Fatal("enter on OK should close the dialog")
	}
	if err := h.Click("root/behind"); err != nil || clicked != 1 {
		t.Fatalf("after close: %v clicked=%d", err, clicked)
	}
}

func TestCompositionBlocksFocusChange(t *testing.T) {
	a, b := "", ""
	v := newView(func(cx *Cx) Element {
		return Div().Column().Child(TextField("a", a).OnChange(func(_ *Cx, s string) { a = s })).Child(TextField("b", b).OnChange(func(_ *Cx, s string) { b = s }))
	})
	h := headless(t, v)
	h.Focus("a")
	h.do(func() { h.w.composing = true })
	h.Focus("b")
	if h.Focused() != "a" {
		t.Fatal("focus moved during IME composition")
	}
	h.do(func() { h.w.composing = false })
	h.Focus("b")
	if h.Focused() != "b" {
		t.Fatal("focus stuck after composition ended")
	}
}

func TestDragAndScrollbar(t *testing.T) {
	width := float32(100)
	var phases []DragPhase
	v := newView(func(cx *Cx) Element {
		col := Div().ID("scroll").Column().Width(150).Height(100).OverflowYScroll()
		for i := 0; i < 10; i++ {
			col.Child(Div().Height(50).Shrink(0))
		}
		return Div().Row().
			Child(Div().ID("pane").Width(width).Height(50).Background(Black)).
			Child(Div().ID("splitter").Width(6).Height(50).Cursor(CursorResizeEW).
				OnDrag(func(cx *Cx, e DragEvent) {
					phases = append(phases, e.Phase)
					if e.Phase == DragMove {
						width = 100 + e.DX
					}
				})).
			Child(col)
	})
	h := headless(t, v)
	p, _ := h.center("splitter")
	h.do(func() { h.w.pointer(pe(pDown, p)) })
	h.do(func() { h.w.pointer(pe(pMove, Point{p.X + 40, p.Y})) })
	h.do(func() { h.w.pointer(pe(pUp, Point{p.X + 40, p.Y})) })
	if width != 140 || len(phases) != 3 || phases[2] != DragEnd {
		t.Fatalf("drag: width=%v phases=%v", width, phases)
	}
	if got := h.Find("pane").Bounds[2]; got != 140 {
		t.Fatalf("pane width = %v", got)
	}
	// Drag the scrollbar thumb to the bottom of the track.
	var track Rect
	h.do(func() { track, _ = h.w.presented.windowScrollbar(h.w.presented.byID.get("scroll")) })
	top := Point{track.X + 5, track.Y + 5}
	h.do(func() { h.w.pointer(pe(pDown, top)) })
	h.do(func() { h.w.pointer(pe(pMove, Point{top.X, track.Y + track.Height + 50})) })
	h.do(func() { h.w.pointer(pe(pUp, Point{top.X, track.Y + track.Height + 50})) })
	var sy float32
	h.do(func() { sy = h.w.presented.byID.get("scroll").scroll.Y })
	if sy != 400 {
		t.Fatalf("scrollbar drag: scroll=%v want 400", sy)
	}
}

// The step-by-step pointer helpers drive OnDrag one event at a time, and
// Cx.Modifiers reports the keys held during a click.
func TestHeadlessPointerStepsAndModifiers(t *testing.T) {
	var phases []DragPhase
	var mods []Modifiers
	v := newView(func(cx *Cx) Element {
		return Div().Row().
			Child(Div().ID("pad").Size(100).OnDrag(func(cx *Cx, e DragEvent) {
				phases = append(phases, e.Phase)
				mods = append(mods, cx.Modifiers())
			})).
			Child(Div().ID("btn").Size(40).OnClick(func(cx *Cx) { mods = append(mods, cx.Modifiers()) }))
	})
	h := headless(t, v)
	h.PressAt(10, 10)
	h.MoveAt(30, 10)
	if len(phases) != 2 || phases[1] != DragMove {
		t.Fatalf("phases after press and move: %v", phases)
	}
	h.ReleaseAt(30, 10)
	if len(phases) != 3 || phases[2] != DragEnd {
		t.Fatalf("phases %v", phases)
	}
	mods = nil
	if err := h.ClickWith("btn", ModCmd|ModShift); err != nil {
		t.Fatal(err)
	}
	if err := h.Click("btn"); err != nil {
		t.Fatal(err)
	}
	if len(mods) != 2 || mods[0] != ModCmd|ModShift || mods[1] != 0 {
		t.Fatalf("mods %v", mods)
	}
}

func TestTextFieldUndoRedo(t *testing.T) {
	value := ""
	v := newView(func(cx *Cx) Element {
		return Div().Child(TextField("f", value).OnChange(func(_ *Cx, s string) { value = s }))
	})
	h := headless(t, v)
	h.Focus("f")
	h.Type("h")
	h.Type("i")
	h.Press("space")
	h.Type("yo")
	h.Press("left")
	h.Type("X")
	h.Press("backspace")
	h.Press("backspace")
	steps := []string{}
	for i := 0; i < 4; i++ {
		h.Press("mod-z")
		steps = append(steps, value)
	}
	if got := strings.Join(steps, "|"); got != "hi yXo|hi yo||" {
		// Typing "hi yo" is one group, "X" another, two backspaces a third.
		t.Fatalf("undo steps = %q", got)
	}
	h.Press("mod-shift-z")
	if value != "hi yo" {
		t.Fatalf("redo = %q", value)
	}
}

func TestSelectPopoverAndDismiss(t *testing.T) {
	options := []string{"Low", "Medium", "High"}
	sel := 0
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(8).Padding(10).
			Child(SelectStrings("prio", options).SelectedKey(options[sel]).Width(120).OnSelect(func(cx *Cx, _ string, item string) {
				sel = slices.Index(options, item)
			})).
			Child(Button("other", "Other").OnClick(func(cx *Cx) {}))
	})
	h := headless(t, v)
	if n := h.Find("root/prio"); n.Role != "combobox" || n.Value != "Low" {
		t.Fatalf("select semantics %+v", n)
	}
	if err := h.Click("root/prio"); err != nil {
		t.Fatal(err)
	}
	optsNode := h.Find("root/prio/options")
	if optsNode == nil || len(optsNode.Children) != 3 {
		t.Fatal("options not shown")
	}
	opt := optsNode.Children[2]
	// The popover is above the other button (layer) and at least as wide as the select.
	if opt.Bounds[2] < 118 {
		t.Fatalf("option width %v", opt.Bounds[2])
	}
	if err := h.Click(opt.ID); err != nil {
		t.Fatal(err)
	}
	if sel != 2 || h.Find("root/prio/options") != nil || h.Find("root/prio").Value != "High" {
		t.Fatalf("after choose: sel=%d", sel)
	}
	// Outside click dismisses; Escape dismisses.
	h.Click("root/prio")
	h.Click("root/other")
	if h.Find("root/prio/options") != nil {
		t.Fatal("outside click did not dismiss")
	}
	h.Click("root/prio")
	h.Press("escape")
	if h.Find("root/prio/options") != nil {
		t.Fatal("escape did not dismiss")
	}
	const id, popup = "root/prio", "root/prio/options"
	p, err := h.center(id)
	must(t, err)
	for _, drag := range []bool{false, true} {
		must(t, h.Click(id))
		h.PressAt(p.X, p.Y)
		if h.Find(popup) != nil {
			t.Fatal("the trigger press did not close Select")
		}
		release := p
		if drag {
			release.X += 150
			h.MoveAt(release.X, release.Y)
		}
		h.ReleaseAt(release.X, release.Y)
		if h.Find(popup) != nil || sel != 2 {
			t.Fatalf("release reopened Select or changed selection (drag=%v, selection=%d)", drag, sel)
		}
	}
	h.Focus(id)
	for _, key := range []string{"enter", "space"} {
		open := h.Find(popup) != nil
		must(t, h.Press(key))
		if (h.Find(popup) != nil) == open {
			t.Fatalf("keyboard %s did not change open=%v", key, open)
		}
	}
	c := h.Agent()
	_, err = c.Hello(agent.HelloParams{Capabilities: []string{agent.CapMutate}})
	must(t, err)
	for _, op := range []string{agent.OpExpand, agent.OpCollapse, agent.OpActivate, agent.OpActivate} {
		open := h.Find(popup) != nil
		must(t, act(t, h, c, id, op))
		if (h.Find(popup) != nil) == open {
			t.Fatalf("Agent %s did not change open=%v", op, open)
		}
	}
	// Agents choose by value.
	obs, _ := c.Observe(agent.ObserveParams{})
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/prio", Op: agent.OpSetValue, Value: []byte(`"Medium"`)}); err != nil || sel != 1 {
		t.Fatalf("agent select: %v sel=%d", err, sel)
	}
}

func TestTooltipAndContextMenu(t *testing.T) {
	var menuAt *Point
	v := newView(func(cx *Cx) Element {
		area := Div().ID("area").Size(200).Background(White).
			OnContextMenu(func(cx *Cx, x, y float32) { menuAt = &Point{x, y} })
		if menuAt != nil {
			area.Child(Anchored(Div().Column().Background(White).Border(1, Black).
				Child(Button("copy", "Copy").OnClick(func(cx *Cx) { menuAt = nil }))).
				Position(menuAt.X, menuAt.Y).OnDismiss(func(cx *Cx) { menuAt = nil }))
		}
		return Div().ID("root").Row().Gap(10).
			Child(Button("tip", "Hover me").Tooltip("Helpful text")).
			Child(area)
	})
	h := headless(t, v)
	if err := h.Hover("root/tip"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	found := false
	for !found && time.Now().Before(deadline) {
		h.Tree().Walk(func(n *SemNode) { found = found || n.Label == "Helpful text" })
		time.Sleep(20 * time.Millisecond)
	}
	if !found {
		t.Fatal("tooltip never appeared")
	}
	p, _ := h.center("root/area")
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.PointerButtonSecondary})
	})
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.PointerButtonSecondary})
	})
	n := h.Find("root/area/copy")
	if n == nil || n.Bounds[0] != p.X+1 || n.Bounds[1] != p.Y+1 { // inside the menu's 1px border
		t.Fatalf("context menu at %v: %+v", p, n)
	}
	if err := h.Click("root/area/copy"); err != nil || h.Find("root/area/copy") != nil {
		t.Fatalf("menu item: %v", err)
	}
}

func TestTextArea(t *testing.T) {
	value := ""
	submitted := ""
	v := newView(func(cx *Cx) Element {
		return Div().Column().Padding(10).Child(
			TextArea("notes", value).OnChange(func(_ *Cx, s string) { value = s }).Rows(4).Width(200).Placeholder("Notes").
				OnSubmit(func(cx *Cx) { submitted = value }))
	})
	h := headless(t, v)
	if n := h.Find("notes"); n.Role != "textfield" || n.Label != "Notes" || n.Bounds[3] < 4*14 {
		t.Fatalf("textarea semantics %+v", n)
	}
	if ax := findAX(presentAX(t, h), "notes"); ax == nil || !ax.Multiline {
		t.Fatalf("textarea accessibility %+v", ax)
	}
	h.Click("notes")
	h.Type("first line")
	h.Press("enter")
	h.Type("second")
	h.Press("enter")
	if value != "first line\nsecond\n" {
		t.Fatalf("value = %q", value)
	}
	if _, c, _ := h.FieldText("notes"); c != len(value) {
		t.Fatalf("caret %d", c)
	}
	h.Press("up") // to the start of "second" line (x = 0)
	h.Press("up") // to "first line" at x = 0
	h.Press("end")
	h.Type("!")
	if value != "first line!\nsecond\n" {
		t.Fatalf("after up/end: %q", value)
	}
	h.Press("down")
	h.Press("home")
	h.Type(">")
	if value != "first line!\n>second\n" {
		t.Fatalf("after down/home: %q", value)
	}
	// Pasted text keeps newlines but drops carriage returns and NULs.
	h.Type("a\r\nb\x00")
	if !strings.Contains(value, ">a\nbsecond") {
		t.Fatalf("sanitize: %q", value)
	}
	h.Press("mod-enter")
	if submitted != value {
		t.Fatalf("submit %q", submitted)
	}
	// Long text wraps inside the 200px width.
	h.do(func() { value = strings.Repeat("word ", 40); h.w.invalidate(v) })
	var lines int
	h.do(func() { lines = h.w.states["notes"].area.blocks.LineCount() })
	if lines < 4 {
		t.Fatalf("expected wrapping, got %d lines", lines)
	}
}

// TestTextAreaClipsItsText checks that the lines of a fixed-height text
// area beyond its box are clipped to it, as overflow hidden says.
func TestTextAreaClipsItsText(t *testing.T) {
	value := strings.Repeat("line\n", 20)
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Column().Child(TextArea("a", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200).Height(60))
	})
	h := headless(t, v)
	noErrors(t, h)
	b := h.Find("a").Bounds
	sc := sceneOf(h)
	var clip *scene.Rect
	glyphs := 0
	for _, c := range sc.Cmds {
		switch c.Kind {
		case scene.CmdClip:
			clip = &sc.Clips[c.Start].Rect
		case scene.CmdGlyphs:
			glyphs += c.End - c.Start
			if clip == nil || clip.X < b[0] || clip.Y < b[1] || clip.X+clip.W > b[0]+b[2] || clip.Y+clip.H > b[1]+b[3] {
				t.Fatalf("glyphs %d..%d clipped to %v, area %v", c.Start, c.End, clip, b)
			}
		}
	}
	if glyphs == 0 {
		t.Fatal("no glyphs")
	}
}

func TestKeystrokesFasterThanFrames(t *testing.T) {
	value := ""
	v := newView(func(cx *Cx) Element {
		return Div().Child(TextField("f", value).OnChange(func(_ *Cx, s string) { value = s }))
	})
	h := headless(t, v)
	h.Focus("f")
	// Several keystrokes before the next frame is built (real typing).
	h.do(func() {
		for _, s := range []string{"a", "b", "c", "d"} {
			h.w.textInput(s)
		}
		h.w.key(platform.KeyEvent{Down: true, Key: "backspace"})
		h.w.textInput("e")
	})
	if value != "abce" {
		t.Fatalf("value = %q", value)
	}
}

// Escape in a text field reaches OnKeyDown (closing a dialog) and key
// bindings; unhandled, it clears focus.
func TestEscapeInTextFieldReachesHandlers(t *testing.T) {
	var value string
	open, closed := true, 0
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").Child(TextField("plain", value).OnChange(func(_ *Cx, s string) { value = s }))
		if open {
			root.Child(Overlay("box").
				OnKeyDown(func(cx *Cx, e KeyEvent) bool {
					if e.Key == "escape" {
						closed++
						open = false
						return true
					}
					return false
				}).
				Child(TextField("f", value).OnChange(func(_ *Cx, s string) { value = s })))
		}
		return root
	})
	h := headless(t, v)
	if err := h.Click("root/box/f"); err != nil {
		t.Fatal(err)
	}
	if err := h.Press("escape"); err != nil {
		t.Fatal(err)
	}
	if closed != 1 || h.Find("root/box") != nil {
		t.Fatalf("closed = %d, dialog still shown: %v", closed, h.Find("root/box") != nil)
	}
	if err := h.Click("root/plain"); err != nil {
		t.Fatal(err)
	}
	if err := h.Press("escape"); err != nil {
		t.Fatal(err)
	}
	if f := h.Focused(); f != "" {
		t.Fatalf("focus after escape = %q", f)
	}
}

var testInvalid = NewAction("test.invalid", Interact)

// Errors wrapping ErrInvalidInput fail the action without being reported.
func TestInvalidInputErrorsAreNotReported(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").
			On(testInvalid.Handle(func(cx *Cx) error { return fmt.Errorf("%w: bad amount", ErrInvalidInput) })).
			Child(Button("go", "Go").Action(testInvalid))
	})
	h := headless(t, v)
	if err := h.Click("root/go"); err != nil {
		t.Fatal(err)
	}
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("reported %v", errs)
	}
}

func TestInvalidInputBuildErrorReachesOnError(t *testing.T) {
	var fail bool
	h := headless(t, newView(func(*Cx) Element {
		if fail {
			return Fail(ErrInvalidInput)
		}
		return Div()
	}))
	var reported []error
	h.Run(func(a *App) {
		a.OnError(func(err error) { reported = append(reported, err) })
		fail = true
		a.SetTheme(LightTheme())
	})
	if len(reported) != 1 || reported[0] != ErrInvalidInput {
		t.Fatalf("OnError got %v", reported)
	}
}

// The painted caret of self-drawn fields is recorded for the IME spot.
func TestCaretRectFollowsTyping(t *testing.T) {
	var one, many string
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(TextField("f", one).OnChange(func(_ *Cx, s string) { one = s })).Child(TextArea("a", many).OnChange(func(_ *Cx, s string) { many = s }).Height(100))
	})
	h := headless(t, v)
	caret := func(id string) (c Rect) {
		h.do(func() { c = h.w.presented.byID.get(id).caret })
		return
	}
	if err := h.Click("root/f"); err != nil {
		t.Fatal(err)
	}
	c0 := caret("root/f")
	h.Type("hello")
	c1 := caret("root/f")
	if c0.Height <= 0 || c1.X <= c0.X || c1.Y != c0.Y {
		t.Fatalf("field caret %v -> %v", c0, c1)
	}
	if err := h.Click("root/a"); err != nil {
		t.Fatal(err)
	}
	if c := caret("root/f"); c != (Rect{}) {
		t.Fatalf("unfocused field keeps caret %v", c)
	}
	a0 := caret("root/a")
	h.Type("x")
	if err := h.Press("enter"); err != nil {
		t.Fatal(err)
	}
	if a1 := caret("root/a"); a1.Y <= a0.Y {
		t.Fatalf("area caret %v -> %v", a0, a1)
	}
}

func TestMissingIDSuggestsScopedPath(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("app").Child(Div().ID("summary").Child(Button("total", "T")))
	})
	h := headless(t, v)
	err := h.Click("app/total")
	if err == nil || !strings.Contains(err.Error(), `did you mean "app/summary/total"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestSelectListsOptions(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("r").Child(SelectStrings("s", []string{"A", "B"}).SelectedKey("B"))
	})
	h := headless(t, v)
	n := h.Find("r/s")
	if n == nil || strings.Join(n.Options, ",") != "A,B" || n.Value != "B" {
		t.Fatalf("select node %+v", n)
	}
}

var (
	testModalUndo = NewAction("test.modal_undo", Mutate)
	testModalSave = NewAction("test.modal_save", Mutate)
)

// While a modal is shown, shortcuts and Agent invokes reach only actions the
// modal handles or exposes; its own buttons still reach root handlers.
func TestModalConfinesIndirectActions(t *testing.T) {
	var log []string
	open := true
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").
			On(testModalUndo.Handle(func(cx *Cx) error { log = append(log, "undo"); return nil })).
			On(testModalSave.Handle(func(cx *Cx) error { log = append(log, "save"); open = false; return nil })).
			Child(Button("behind", "Behind"))
		if open {
			root.Child(Overlay("dlg").Child(Button("save", "Save").Action(testModalSave)))
		}
		return root
	})
	h := headless(t, v)
	h.Run(func(app *App) {
		app.BindKeys(Key("mod-z", testModalUndo), Key("mod-s", testModalSave))
	})
	h.Focus("root/dlg/save")
	if err := h.Dispatch(testModalUndo); !errors.As(err, new(errModalBlocked)) {
		t.Fatalf("Headless.Dispatch behind modal = %v", err)
	}
	if err := h.Press("mod-z"); err != nil {
		t.Fatal(err)
	}
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	_, err := c.Invoke(agent.InvokeParams{Action: "test.modal_undo"})
	var ae *agent.Error
	if !errors.As(err, &ae) || ae.Code != agent.ErrDisabled {
		t.Fatalf("invoke behind modal: %v", err)
	}
	if len(log) != 0 {
		t.Fatalf("blocked actions ran: %v", log)
	}
	h.Run(func(*App) {
		cx := &Cx{w: h.w, view: h.w.root}
		if err := cx.Dispatch(testModalUndo); err != nil {
			t.Errorf("explicit Cx.Dispatch behind modal = %v", err)
		}
	})
	if err := h.Press("mod-s"); err != nil { // bound to the dialog's button
		t.Fatal(err)
	}
	if err := h.Press("mod-z"); err != nil { // dialog closed
		t.Fatal(err)
	}
	if strings.Join(log, ",") != "undo,save,undo" {
		t.Fatalf("log = %v", log)
	}
}

// cx.Focus and cx.ScrollIntoView report unknown IDs; ScrollIntoView scrolls
// an element added by the same handler into view.
func TestFocusAndScrollIntoViewReport(t *testing.T) {
	n := 3
	v := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Width(100).Height(100).OverflowYScroll()
		for i := 0; i < n; i++ {
			col.Child(Div().ID(fmt.Sprint("r", i)).Height(40).Shrink(0))
		}
		return Div().ID("root").Child(col)
	})
	h := headless(t, v)
	h.Run(func(*App) {})
	var cx *Cx
	h.do(func() { cx = &Cx{w: h.w, view: v} })
	h.do(func() {
		n = 20
		h.w.invalidate(v)
		cx.ScrollIntoView("root/col/r19", ScrollOptions{})
		cx.Focus("root/nope")
	})
	h.Settle()
	if y := h.Find("root/col/r19").Bounds[1]; y < 0 || y > 100 {
		t.Fatalf("r19 at y=%v, not scrolled into view", y)
	}
	errs := fmt.Sprint(h.Errors())
	if !strings.Contains(errs, `Focus: no element "root/nope"`) {
		t.Fatalf("errors = %s", errs)
	}
}

func TestIconButtons(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("r").Gap(8).
			Child(Button("add", "Add").Icon(IconPlus)).
			Child(Button("close", "").Icon(IconClose).Label("Close"))
	})
	h := headless(t, v)
	add, cl := h.Find("r/add"), h.Find("r/close")
	if add.Label != "Add" || cl.Label != "Close" {
		t.Fatalf("labels %q %q", add.Label, cl.Label)
	}
	th := LightTheme()
	if w, hh := cl.Bounds[2], cl.Bounds[3]; w != th.ControlHeight || hh != th.ControlHeight {
		t.Fatalf("icon-only button is %vx%v, want square %v", w, hh, th.ControlHeight)
	}
	if add.Bounds[2] <= cl.Bounds[2] {
		t.Fatalf("labeled button narrower than icon button: %v", add.Bounds)
	}
}

func TestCloseRequest(t *testing.T) {
	dirty, asked := true, 0
	v := newView(func(cx *Cx) Element { return Div() })
	h := NewHeadless(v, HeadlessOptions{OnCloseRequest: func(cx *Cx) bool { asked++; return !dirty }})
	defer h.Close()
	if h.RequestClose() || asked != 1 {
		t.Fatalf("closed with unsaved changes (asked %d)", asked)
	}
	dirty = false
	if !h.RequestClose() {
		t.Fatal("did not close")
	}
}

type menuTestPlatform struct {
	platform.Platform
	menus      []platform.Menu
	selectItem func(string)
	options    platform.WindowOptions
	handler    platform.Handler
}

func (p *menuTestPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	p.options, p.handler = opts, h
	return &fakeWindow{}, nil
}

func (p *menuTestPlatform) SetMenus(menus []platform.Menu, onSelect func(string)) {
	p.menus, p.selectItem = menus, onSelect
}
func (p *menuTestPlatform) MotionMode(forceReduction bool) platform.MotionMode {
	if forceReduction {
		return platform.MotionInstant
	}
	return platform.MotionFull
}
func (p *menuTestPlatform) DoubleClickInterval() time.Duration { return 0 }

func TestNativeMenuKeys(t *testing.T) {
	p := &menuTestPlatform{}
	app := newApp(p, nil)
	calls := 0
	app.OpenWindow(WindowOptions{NoMenuBar: true}, newView(func(cx *Cx) Element {
		return Div().On(testMenuAct.Handle(func(cx *Cx) error { calls++; return nil }))
	}))
	if !p.options.NoMenuBar {
		t.Fatal("OpenWindow did not forward NoMenuBar")
	}
	p.handler.Frame(platform.FrameInfo{})

	menu := Menu{Title: "File"}
	cases := []struct{ keys, native string }{
		{"ctrl-o", "ctrl-o"}, {"mod-n", "mod-n"}, {"mod-shift-z", "mod-shift-z"},
		{"f5", ""}, {"delete", ""}, {"alt-left", ""}, {"shift-tab", ""}, {"", ""},
	}
	for _, c := range cases {
		menu.Items = append(menu.Items, MenuItem{Title: c.keys, Keys: c.keys, Action: testMenuAct})
	}
	if err := app.SetMenus(menu); err != nil {
		t.Fatal(err)
	}
	if len(p.menus) != 1 || len(p.menus[0].Items) != len(cases) {
		t.Fatalf("unexpected menus: %+v", p.menus)
	}
	for i, c := range cases {
		k, _ := ParseKeystroke(c.keys)
		it := p.menus[0].Items[i]
		if it.Key != c.native || it.KeyLabel != app.KeystrokeLabel(k) {
			t.Errorf("shortcut %q: got (%q, %q), want (%q, %q)", c.keys, it.Key, it.KeyLabel, c.native, app.KeystrokeLabel(k))
		}
	}
	if !p.handler.Key(platform.KeyEvent{Key: "o", Mods: platform.ModCtrl, Down: true}) || calls != 1 {
		t.Fatalf("Ctrl+O in a NoMenuBar window: action calls = %d, want 1", calls)
	}
}

func TestNativeMenuRoles(t *testing.T) {
	p := &menuTestPlatform{}
	app := newApp(p, nil)
	var reported []error
	app.OnError(func(err error) { reported = append(reported, err) })
	var calls []string
	action := NewActionOf[string]("test.menu_role", Interact)
	app.OpenWindow(WindowOptions{}, newView(func(*Cx) Element {
		return Div().On(action.Handle(func(_ *Cx, item string) error {
			calls = append(calls, item)
			return nil
		}))
	}))
	p.handler.Frame(platform.FrameInfo{})
	p.handler.FocusChanged(true)

	file := Menu{Title: "File", Items: []MenuItem{
		{Title: "Divider", Separator: true, Role: MenuItemRoleAbout},
		{Title: "Parent", Role: MenuItemRoleSettings, Items: []MenuItem{
			{Title: "Child", Role: MenuItemRoleAbout, Action: action.With("child")},
		}},
		{Title: "Settings…", ID: "settings", Role: MenuItemRoleSettings, Keys: "mod-,", Action: action.With("settings")},
	}}
	help := Menu{Title: "Help", Role: MenuRoleHelp, Items: []MenuItem{
		{Title: "About…", Role: MenuItemRoleAbout, Action: action.With("about")},
		{Title: "Other Settings…", Role: MenuItemRoleSettings, Action: action.With("duplicate")},
		{Title: "Unknown", Role: MenuItemRole(255)},
	}}
	err := app.SetMenus(file, help)
	wantErrors := []string{"File > Divider", "File > Parent", "File > Parent > Child", "Help > Other Settings…", "Help > Unknown"}
	if err == nil || len(reported) != len(wantErrors) {
		t.Fatalf("SetMenus = %v, OnError = %v", err, reported)
	}
	for i, path := range wantErrors {
		if !errors.Is(err, reported[i]) || !strings.Contains(reported[i].Error(), path) {
			t.Errorf("OnError[%d] = %v, want %q in %v", i, reported[i], path, err)
		}
	}
	var native []platform.MenuItem
	native = append(native, p.menus[0].Items...)
	native = append(native, p.menus[0].Items[1].Items...)
	native = append(native, p.menus[1].Items...)
	if len(native) != 7 {
		t.Fatalf("native items = %+v", native)
	}
	for i, want := range []struct {
		id   string
		role platform.MenuItemRole
	}{
		{"m0.0", platform.MenuItemRoleNone},
		{"m0.1", platform.MenuItemRoleNone},
		{"m0.2", platform.MenuItemRoleSettings},
		{"m0.1.0", platform.MenuItemRoleNone},
		{"m1.0", platform.MenuItemRoleAbout},
		{"m1.1", platform.MenuItemRoleNone},
		{"m1.2", platform.MenuItemRoleNone},
	} {
		if got := native[i]; got.ID != want.id || got.Role != want.role {
			t.Errorf("native item %d = %+v, want ID %q role %v", i, got, want.id, want.role)
		}
		p.selectItem(want.id)
	}
	if !slices.Equal(calls, []string{"settings", "child", "about", "duplicate"}) {
		t.Errorf("native selected actions = %v", calls)
	}
	keys, _ := ParseKeystroke("mod-,")
	bindings := app.KeyBindings()
	if len(bindings) != 1 || bindings[0].Keys != keys || bindings[0].Menu != "File > Settings…" ||
		bindings[0].Action == nil || native[2].Key != "mod-," || native[4].Key != "" {
		t.Fatalf("bindings = %+v, native roles = %+v, %+v", bindings, native[2], native[4])
	}
	if !p.handler.Key(platform.KeyEvent{Key: ",", Mods: platform.Modifiers(keys.Mods), Down: true}) || calls[len(calls)-1] != "settings" {
		t.Fatalf("settings binding did not dispatch: %v", calls)
	}
	if file.Items[0].Role != MenuItemRoleAbout || file.Items[1].Items[0].Role != MenuItemRoleAbout {
		t.Fatal("role validation modified the caller's menu")
	}
	must(t, app.SetMenus(Menu{Title: "Other", Items: []MenuItem{{Title: "Settings…", Role: MenuItemRoleSettings}}}))
	if p.menus[0].Items[0].Role != platform.MenuItemRoleSettings {
		t.Fatal("a previous menu publication reserved the role")
	}
}

func TestNativeMenuSubmenus(t *testing.T) {
	p := &menuTestPlatform{}
	app := newApp(p, nil)
	var reported []error
	app.OnError(func(err error) { reported = append(reported, err) })
	var calls []string
	action := NewActionOf[string]("test.menu_submenu", Mutate)
	app.OpenWindow(WindowOptions{}, newView(func(*Cx) Element {
		return Div().On(action.Handle(func(_ *Cx, choice string) error {
			calls = append(calls, choice)
			return nil
		}))
	}))
	p.handler.Frame(platform.FrameInfo{})
	p.handler.FocusChanged(true)

	deepLeaf := MenuItem{Title: "DeepLeaf", Keys: "ctrl-i", Action: action.With("deeper"), Items: []MenuItem{
		{Title: "Ignored", Keys: "invalid-ignored-key"},
	}}
	deep := []MenuItem{deepLeaf}
	for range maxMenuDepth - 3 {
		deep = []MenuItem{{Title: "Level", Items: deep}}
	}
	err := app.SetMenus(Menu{Title: "File", Items: []MenuItem{
		{Title: "Recent", Keys: "invalid-parent-key", Action: action.With("parent"), Items: []MenuItem{
			MenuCheckboxItem(true, MenuItem{Title: "Open", ID: "custom", Keys: "ctrl-o", Action: action.With("open")}),
			{Title: "Nested", Items: deep},
			{Title: "Disabled", Disabled: true, Keys: "invalid-disabled-key", Action: action.With("disabled")},
		}},
		{Title: "Locked", Disabled: true, Items: []MenuItem{
			{Title: "Hidden", Keys: "ctrl-u", Action: action.With("hidden")},
			{Title: "Invalid", Keys: "invalid-hidden-key"},
		}},
		{Title: "Empty", Action: action.With("empty"), Keys: "invalid-empty-key", Items: []MenuItem{}},
	}})
	if err == nil || len(reported) != 3 {
		t.Fatalf("SetMenus error = %v, reported = %v", err, reported)
	}
	for _, path := range []string{"DeepLeaf", "File > Recent > Disabled", "File > Locked > Invalid"} {
		if !strings.Contains(err.Error(), path) || !slices.ContainsFunc(reported, func(e error) bool {
			return strings.Contains(e.Error(), path)
		}) {
			t.Errorf("missing validation error for %q: %v", path, err)
		}
	}

	recent, locked, empty := p.menus[0].Items[0], p.menus[0].Items[1], p.menus[0].Items[2]
	for _, parent := range []platform.MenuItem{recent, locked, empty} {
		if parent.Items == nil || parent.Key != "" || parent.KeyLabel != "" {
			t.Errorf("native submenu parent = %+v", parent)
		}
		p.selectItem(parent.ID)
	}
	if !locked.Disabled || !locked.Items[0].Disabled || !empty.Disabled || len(empty.Items) != 0 {
		t.Errorf("disabled and empty submenus: locked=%+v empty=%+v", locked, empty)
	}
	open, nested, disabled := recent.Items[0], recent.Items[1], recent.Items[2]
	deeper := nested
	for range maxMenuDepth - 2 {
		if len(deeper.Items) != 1 {
			t.Fatalf("expected nested level before max depth, got %+v", deeper)
		}
		deeper = deeper.Items[0]
	}
	if open.ID != "m0.0.0" || open.Kind != platform.MenuItemCheckbox || !open.Checked || open.Key != "ctrl-o" || open.KeyLabel == "" ||
		deeper.Items != nil || deeper.Key != "ctrl-i" || !disabled.Disabled {
		t.Errorf("native submenu items = %+v (deeper=%+v)", recent.Items, deeper)
	}
	for _, it := range []platform.MenuItem{open, deeper, disabled, locked.Items[0]} {
		p.selectItem(it.ID)
	}
	if !slices.Equal(calls, []string{"open", "deeper"}) {
		t.Errorf("native selected actions = %v", calls)
	}
}

// Handle.Go work keeps the window busy until its update has run: Settle
// and Agent idle waits see the result.
func TestHandleGoIsAwaited(t *testing.T) {
	release := make(chan struct{})
	result := ""
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Text(result).ID("r")).
			Child(Button("load", "Load").OnClick(func(cx *Cx) {
				cx.Handle().Go(func() func(*Cx) {
					<-release
					return func(*Cx) { result = "loaded" }
				})
			}))
	})
	h := headless(t, v)
	if err := h.Click("root/load"); err != nil {
		t.Fatal(err)
	}
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "t"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.Wait(agent.WaitParams{Idle: true, TimeoutMS: 5000})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("wait returned while work was pending: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	h.Settle()
	if got := h.Find("root/r").Label; got != "loaded" {
		t.Fatalf("label %q", got)
	}
}

func TestHandleGoIsBusyDuringUpdate(t *testing.T) {
	var handle *Handle
	h := headless(t, newView(func(cx *Cx) Element {
		handle = cx.Handle()
		return Div()
	}))

	entered, release := make(chan struct{}), make(chan struct{})
	applied := false
	handle.Go(func() func(*Cx) {
		return func(*Cx) {
			close(entered)
			<-release
			applied = true
		}
	})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("Handle.Go update did not start")
	}
	// Sample the shared idle count while the UI update is still blocked.
	busy := h.w.busyTasks()
	close(release)
	if busy != 1 {
		t.Fatalf("busy tasks during Handle.Go update = %d, want 1", busy)
	}
	h.Settle()
	if !applied {
		t.Fatal("Settle returned before the Handle.Go update completed")
	}
	noErrors(t, h)
}

// Double clicks, context menus (pointer, keyboard, Agent), expanded state,
// text labels and the ID slash rule.
func TestDoubleClickContextMenuExpanded(t *testing.T) {
	var log []string
	open := false
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Role(RoleTree).
			Child(Div().ID("item").Role(RoleTreeItem).Expanded(open).Focusable().
				OnClick(func(cx *Cx) { log = append(log, "click") }).
				OnDoubleClick(func(cx *Cx) { open = !open; log = append(log, "double") }).
				OnContextMenu(func(cx *Cx, x, y float32) { log = append(log, "menu") }).
				Child(Text("📁 docs").Label("docs folder")))
	})
	h := headless(t, v)
	if err := h.DoubleClick("root/item"); err != nil {
		t.Fatal(err)
	}
	n := h.Find("root/item")
	if strings.Join(log, ",") != "click,click,double" || n.Expanded == nil || !*n.Expanded || n.Role != "treeitem" {
		t.Fatalf("log %v node %+v", log, n)
	}
	if n.Children[0].Label != "docs folder" {
		t.Fatalf("text label %q", n.Children[0].Label)
	}
	log = nil
	h.RightClick("root/item")
	h.Focus("root/item")
	h.Press("shift-f10")
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	obs, _ := c.Observe(agent.ObserveParams{})
	if !slices.Contains(obs.Tree.Find("root/item").Actions, agent.OpContextMenu) {
		t.Fatalf("actions %v", obs.Tree.Find("root/item").Actions)
	}
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/item", Op: agent.OpContextMenu}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(log, ",") != "menu,menu,menu" {
		t.Fatalf("context menu log %v", log)
	}

	bad := NewHeadless(newView(func(cx *Cx) Element { return Div().Child(Button("a/b", "x")) }), HeadlessOptions{})
	defer bad.Close()
	if errs := fmt.Sprint(bad.Errors()); !strings.Contains(errs, "contains '/'") {
		t.Fatalf("slash ID accepted: %s", errs)
	}
}

func TestListSelection(t *testing.T) {
	sel, opened := -1, -1
	items := make([]int, 100)
	for i := range items {
		items[i] = i
	}
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("l", Slice(items, func(i int) string { return fmt.Sprint(i) }), func(cx *Cx, i, _ int) Element {
				return Text(fmt.Sprint("item ", i))
			}).RowHeight(20).Height(200).Selected(sel).
				OnSelect(func(cx *Cx, i int) { sel = i }).
				OnActivate(func(cx *Cx, i int) { opened = i }))
	})
	h := headless(t, v)
	if err := h.Click("root/l/3"); err != nil || sel != 3 || h.Focused() != "root/l" {
		t.Fatalf("click: %v sel %d focus %q", err, sel, h.Focused())
	}
	if n := h.Find("root/l/3"); !n.Selected {
		t.Fatal("row 3 not marked selected")
	}
	for _, k := range []string{"down", "down", "pageup", "end"} {
		h.Press(k)
	}
	if sel != 99 || h.Find("root/l/99") == nil {
		t.Fatalf("after keys sel %d, row 99 built: %v", sel, h.Find("root/l/99") != nil)
	}
	h.Press("home")
	h.Press("enter")
	if sel != 0 || opened != 0 {
		t.Fatalf("home/enter: sel %d opened %d", sel, opened)
	}
	if err := h.DoubleClick("root/l/2"); err != nil || opened != 2 || sel != 2 {
		t.Fatalf("double click: %v opened %d sel %d", err, opened, sel)
	}
}

func TestListRowMenusKeysAndAgents(t *testing.T) {
	sel := 1
	var log []string
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("l", Slice([]string{"a", "b", "c"}, func(s string) string { return s }), func(cx *Cx, s string, _ int) Element {
				return Div().ID("cell").OnContextMenu(func(cx *Cx, x, y float32) { log = append(log, "menu "+s) }).
					HoverStyle(nil).Child(Text(s))
			}).Height(120).Role(RoleTree).Label("Files").Selected(sel).
				OnSelect(func(cx *Cx, i int) { sel = i }).
				OnKeyDown(func(cx *Cx, e KeyEvent) bool {
					if e.Key == "down" && e.Mods == ModAlt {
						log = append(log, "alt-down")
						return true
					}
					return false
				}))
	})
	h := headless(t, v)
	if n := h.Find("root/l"); n.Role != "tree" || n.Label != "Files" {
		t.Fatalf("list node %+v", n)
	}
	h.Focus("root/l")
	h.Press("shift-f10")
	h.Press("alt-down")
	if strings.Join(log, ",") != "menu b,alt-down" || sel != 1 {
		t.Fatalf("log %v sel %d", log, sel)
	}
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	obs, _ := c.Observe(agent.ObserveParams{})
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/l/c", Op: agent.OpActivate}); err != nil || sel != 2 {
		t.Fatalf("interact agent selecting a row: %v sel %d", err, sel)
	}
}

func TestHeadlessSecondWindow(t *testing.T) {
	count := 0
	var main View
	var counter View = newView(func(cx *Cx) Element {
		return Div().ID("c").Child(Text(fmt.Sprint(count)).ID("n")).
			Child(Button("inc", "+").OnClick(func(cx *Cx) {
				count++
				cx.NotifyView(main) // the first window shows the count too
			}))
	})
	v := newView(func(cx *Cx) Element {
		return Div().ID("main").Child(Text(fmt.Sprint(count)).ID("n")).
			Child(Button("open", "Open").OnClick(func(cx *Cx) {
				cx.App().OpenWindow(WindowOptions{Title: "Second", Width: 200, Height: 100}, counter)
			}))
	})
	main = v
	h := headless(t, v)
	if err := h.Click("main/open"); err != nil {
		t.Fatal(err)
	}
	ws := h.Windows()
	if len(ws) != 2 || ws[1].Title() != "Second" {
		t.Fatalf("windows %d", len(ws))
	}
	if err := ws[1].Click("c/inc"); err != nil {
		t.Fatal(err)
	}
	if ws[1].Find("c/n").Label != "1" || h.Find("main/n").Label != "1" {
		t.Fatalf("second %q main %q", ws[1].Find("c/n").Label, h.Find("main/n").Label)
	}
	if !ws[1].RequestClose() || len(h.Windows()) != 1 {
		t.Fatal("second window did not close")
	}
}

// A column-reverse scroll container shows its end and scrolls up into the
// overflow (bottom-anchored logs).
func TestColumnReverseScroll(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		col := Div().ID("log").ColumnReverse().Width(200).Height(100).OverflowYScroll()
		for i := 49; i >= 0; i-- { // newest first in the reverse column
			col.Child(Text(fmt.Sprint("m", i)).ID(fmt.Sprint("m", i)).Height(20).Shrink(0))
		}
		return Div().ID("root").Child(col)
	})
	h := headless(t, v)
	at := func(id string) float32 { return h.Find("root/log/" + id).Bounds[1] }
	if y := at("m49"); y < 70 || y > 90 {
		t.Fatalf("newest message at y=%v, want at the bottom", y)
	}
	if err := h.Scroll("root/log", -300); err != nil {
		t.Fatal(err)
	}
	if y := at("m49"); y < 300 {
		t.Fatalf("after scrolling up the newest is at y=%v", y)
	}
	h.Scroll("root/log", -10000)
	if y := at("m0"); y != 0 {
		t.Fatalf("oldest at y=%v after scrolling to the top", y)
	}
	h.Scroll("root/log", 10000)
	if y := at("m49"); y < 70 || y > 90 {
		t.Fatalf("back at the bottom: y=%v", y)
	}
}

func TestStickToBottomOnScrollAndKeys(t *testing.T) {
	n := 20
	var infos []ScrollInfo
	v := newView(func(cx *Cx) Element {
		col := Div().ID("log").Column().Width(200).Height(100).OverflowYScroll().Focusable().StickToBottom().
			OnScroll(func(cx *Cx, s ScrollInfo) { infos = append(infos, s) })
		for i := 0; i < n; i++ {
			col.Child(Div().Height(20).Shrink(0))
		}
		return Div().ID("root").Child(col).
			Child(Button("add", "Add").OnClick(func(cx *Cx) { n++ })).
			Child(Button("top", "Top").OnClick(func(cx *Cx) { cx.ScrollTo("root/log", float32(math.Inf(-1)), ScrollOptions{}) }))
	})
	h := headless(t, v)
	last := func() ScrollInfo { return infos[len(infos)-1] }
	if s := last(); s.Y != 300 || !s.AtBottom() || s.ViewportHeight != 100 {
		t.Fatalf("starts at %+v, want the bottom", s)
	}
	h.Click("root/add")
	if s := last(); s.Y != 320 || s.MaxY != 320 {
		t.Fatalf("after growing %+v, want stuck to the bottom", s)
	}
	h.Scroll("root/log", -100)
	h.Click("root/add")
	if s := last(); s.Y != 220 || s.AtBottom() {
		t.Fatalf("scrolled up then grew: %+v, want detached", s)
	}
	h.Focus("root/log")
	h.Press("end")
	h.Click("root/add") // focus moves to the button; content grows
	if s := last(); !s.AtBottom() || s.MaxY != 360 {
		t.Fatalf("End re-attaches: %+v", s)
	}
	h.Click("root/top")
	if s := last(); s.Y != 0 {
		t.Fatalf("ScrollTo -Inf: %+v", s)
	}
	h.Focus("root/log")
	h.Press("pagedown")
	if s := last(); s.Y != 90 {
		t.Fatalf("pagedown: %+v", s)
	}
}

func TestCxIDResolvesInsideEmbeddedView(t *testing.T) {
	var draft string
	pane := newView(func(cx *Cx) Element {
		return Div().Child(TextField("composer", draft).OnChange(func(_ *Cx, s string) { draft = s })).
			Child(Button("reply", "Reply").OnClick(func(cx *Cx) { cx.Focus(cx.ID("composer")) }))
	})
	v := newView(func(cx *Cx) Element {
		return Div().ID("chat").Child(Div().ID("conv").Child(Embed(pane)))
	})
	h := headless(t, v)
	if err := h.Click("chat/conv/reply"); err != nil {
		t.Fatal(err)
	}
	if f := h.Focused(); f != "chat/conv/composer" {
		t.Fatalf("focus %q", f)
	}
}

func TestWindowTitleAndOnClosed(t *testing.T) {
	closed := 0
	v := newView(func(cx *Cx) Element { return Div() })
	h := NewHeadless(v, HeadlessOptions{Title: "Main", OnClosed: func() { closed++ }})
	defer h.Close()
	if h.Title() != "Main" {
		t.Fatalf("title %q", h.Title())
	}
	h.Run(func(app *App) { app.Windows()[0].Activate() }) // no-op without a platform
	if !h.RequestClose() || closed != 1 {
		t.Fatalf("closed %d", closed)
	}
}

func TestHeadlessActivate(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("m").Child(Button("open", "Open").OnClick(func(cx *Cx) {
			cx.App().OpenWindow(WindowOptions{Title: "Two"}, newView(func(cx *Cx) Element { return Div() }))
		}))
	})
	h := headless(t, v)
	h.Click("m/open")
	ws := h.Windows()
	h.Run(func(*App) { ws[1].Window().Activate() })
	if !ws[1].Active() || ws[0].Active() {
		t.Fatal("second window not active")
	}
	h.Run(func(*App) { h.Window().Activate() })
	if !h.Active() || ws[1].Active() {
		t.Fatal("first window not active again")
	}
}

// Context menus stay inside a modal: Shift-F10 or a right click in a
// dialog does not open the menu of the content behind it.
func TestModalConfinesContextMenu(t *testing.T) {
	menus := 0
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().OnContextMenu(func(cx *Cx, x, y float32) { menus++ }).
			Child(Button("behind", "Behind")).
			Child(Overlay("dlg").Child(Button("ok", "OK")))
	})
	h := headless(t, v)
	h.Focus("root/dlg/ok")
	if err := h.Press("shift-f10"); err != nil {
		t.Fatal(err)
	}
	if err := h.RightClick("root/dlg/ok"); err != nil {
		t.Fatal(err)
	}
	if menus != 0 {
		t.Fatalf("%d context menus opened behind the modal", menus)
	}
	noErrors(t, h)
}

// Several ScrollIntoView calls in one handler apply in order; the last one
// wins even though the element positions are from before the first.
func TestScrollIntoViewTwice(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		list := Div().ID("list").Column().Width(200).Height(100).OverflowYScroll()
		for i := 0; i < 20; i++ {
			list.Child(Div().ID(fmt.Sprint("i", i)).Height(30).Shrink(0))
		}
		return Div().ID("root").Column().Child(list).
			Child(Button("go", "Go").OnClick(func(cx *Cx) {
				cx.ScrollIntoView("root/list/i19", ScrollOptions{})
				cx.ScrollIntoView("root/list/i0", ScrollOptions{})
			}))
	})
	h := headless(t, v)
	if err := h.Click("root/go"); err != nil {
		t.Fatal(err)
	}
	var y float32
	h.do(func() { y = h.w.states["root/list"].scroll.Y })
	if y != 0 {
		t.Fatalf("scrolled to %v, want 0 (i0 visible)", y)
	}
	noErrors(t, h)
}

var testKeyOrder = NewAction("test.key_order", Interact)

// OnKeyDown of the focused element runs before key bindings, and neither
// keys nor the wheel reach content behind a modal.
func TestKeyOrderAndModalKeys(t *testing.T) {
	var log []string
	dialog := false
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").Column().
			On(testKeyOrder.Handle(func(cx *Cx) error { log = append(log, "binding"); return nil })).
			OnKeyDown(func(cx *Cx, e KeyEvent) bool { log = append(log, "root "+string(e.Key)); return e.Key == "x" })
		col := Div().ID("col").Column().Height(50).OverflowYScroll()
		for i := 0; i < 10; i++ {
			col.Child(Div().Height(20).Shrink(0))
		}
		root.Child(col).Child(Div().ID("box").Focusable().
			OnKeyDown(func(cx *Cx, e KeyEvent) bool { log = append(log, "box "+string(e.Key)); return e.Key == "delete" }))
		if dialog {
			root.Child(Overlay("dlg").Child(Button("ok", "OK")))
		}
		return root
	})
	h := headless(t, v)
	h.Run(func(app *App) { app.BindKeys(Key("delete", testKeyOrder), Key("y", testKeyOrder)) })
	h.Focus("root/box")
	h.Press("delete") // the box handles it: the binding does not run
	h.Press("y")      // nobody handles it: the binding runs
	if got := strings.Join(log, ","); got != "box delete,box y,root y,binding" {
		t.Fatalf("order %s", got)
	}
	log = nil
	h.Run(func(*App) { dialog = true; h.w.invalidate(v) })
	h.Press("x")
	h.Scroll("root/dlg", 30)
	var y float32
	h.do(func() { y = h.w.states["root/col"].scroll.Y })
	if len(log) != 0 || y != 0 {
		t.Fatalf("behind the modal: keys %v, scroll %v", log, y)
	}
}

// Keyboard focus (Tab, cx.Focus, the Agent and accessibility focus) scrolls
// the focused element into view at the next frame, as browsers do; a click
// focuses without scrolling.
func TestKeyboardFocusRevealsElement(t *testing.T) {
	var cx *Cx
	v := newView(func(c *Cx) Element {
		cx = c
		col := Div().ID("col").Column().Width(200).Height(110).OverflowYScroll()
		for i := 0; i < 6; i++ {
			col.Child(TextField(fmt.Sprint("f", i), "").Height(40).Shrink(0))
		}
		return Div().ID("root").Child(col)
	})
	h := headless(t, v)
	visible := func(id string) bool {
		b := h.Find(id).Bounds
		return b[1] >= 0 && b[1]+b[3] <= 110
	}
	h.Focus("root/col/f1")
	h.Settle()
	for _, want := range []string{"root/col/f2", "root/col/f3", "root/col/f4"} {
		h.Press("tab")
		if !visible(want) {
			t.Fatalf("tab to %s left it at %v", want, h.Find(want).Bounds)
		}
	}
	h.do(func() { cx.Focus("root/col/f0") })
	h.Settle()
	if !visible("root/col/f0") {
		t.Fatalf("cx.Focus left f0 at %v", h.Find("root/col/f0").Bounds)
	}
	// A click on the partly visible f2 focuses it where it is.
	before := h.Find("root/col/f2").Bounds
	if err := h.Click("root/col/f2"); err != nil {
		t.Fatal(err)
	}
	if after := h.Find("root/col/f2").Bounds; after != before {
		t.Fatalf("click scrolled f2 from %v to %v", before, after)
	}
}

// Settle waits for Handle.Go work started while rendering (a view loading
// its data when first shown), not only for work pending before the frame.
func TestSettleWaitsForWorkStartedByRender(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1)) // the race needs a single P to show reliably
	for i := 0; i < 20; i++ {
		loaded, started := "", false
		v := newView(func(cx *Cx) Element {
			if !started {
				started = true
				cx.Handle().Go(func() func(*Cx) {
					return func(*Cx) { loaded = "ready" }
				})
			}
			return Div().ID("root").Child(Text(loaded).ID("status"))
		})
		h := headless(t, v)
		if got := h.Find("root/status").Label; got != "ready" {
			t.Fatalf("run %d: status = %q after NewHeadless", i, got)
		}
		h.Close()
	}
}

func TestSettleWaitsForPostedWindowTask(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		status := "loading"
		child := newView(func(cx *Cx) Element {
			if status == "loading" {
				status = "pending"
				cx.Handle().Go(func() func(*Cx) {
					time.Sleep(time.Second)
					return func(*Cx) { status = "ready" }
				})
			}
			return Text(status).ID("status")
		})
		start := time.Now()
		h := NewHeadless(newView(func(cx *Cx) Element {
			a := cx.App()
			a.Post(func() { a.OpenWindow(WindowOptions{}, child) })
			return Div()
		}), HeadlessOptions{})
		defer h.Close()
		// Check before another Headless call could drain the task update.
		if elapsed := time.Since(start); elapsed < time.Second {
			t.Fatalf("startup Settle returned before the new window task was released (%v)", elapsed)
		}
		if got := h.Windows()[1].Find("status").Label; got != "ready" {
			t.Fatalf("second window status = %q", got)
		}
		noErrors(t, h)
	})
}

func TestSettleTimeoutDuringContinuousFrames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		h := NewHeadless(newView(func(cx *Cx) Element {
			// Keep scheduling past the deadline, with a finite fallback
			// so a regression fails without hanging the test.
			if time.Since(start) < 2*headlessTimeout {
				cx.Handle().Update(func(*Cx) { time.Sleep(time.Second) })
			}
			return Div()
		}), HeadlessOptions{})
		defer h.Close()
		if elapsed, errs := time.Since(start), h.Errors(); elapsed != headlessTimeout || len(errs) != 1 || !strings.Contains(errs[0].Error(), "Settle") {
			t.Fatalf("startup took %v, errors = %v", elapsed, errs)
		}
	})
}

func TestManualClockAdvanceMonotonicAndBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{ManualClock: true})
		defer h.Close()
		var before, after time.Time
		h.Run(func(*App) { before = (&Cx{w: h.w}).Now() })
		h.Advance(-time.Hour)
		h.Run(func(*App) { after = (&Cx{w: h.w}).Now() })
		if !after.Equal(before) {
			t.Fatalf("negative advance moved Cx.Now from %v to %v", before, after)
		}
		if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "negative duration") {
			t.Fatalf("negative advance errors = %v", errs)
		}
		wantCalls := int(headlessTimeout / time.Second)
		var calls int
		h.Run(func(a *App) {
			var again func()
			again = func() {
				calls++
				time.Sleep(time.Second)
				if calls < 2*wantCalls {
					a.after(0, again)
				}
			}
			a.after(0, again)
		})
		h.Advance(0)
		if errs := h.Errors(); calls != wantCalls || len(errs) != 2 || !strings.Contains(errs[1].Error(), "Advance") {
			t.Fatalf("zero-delay callbacks = %d, errors = %v", calls, errs)
		}
	})
}

// TestTextFieldPreedit covers on-the-spot composition in self-drawn fields:
// shown underlined at the caret without touching the value, blocking
// programmatic focus moves, ended by a click elsewhere.
func TestTextFieldPreedit(t *testing.T) {
	value, area, other := "ab", "", ""
	v := newView(func(cx *Cx) Element {
		return Div().Column().Gap(8).Padding(10).
			Child(TextField("f", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200)).
			Child(TextArea("area", area).OnChange(func(_ *Cx, s string) { area = s }).Width(200).Placeholder("Notes")).
			Child(TextField("other", other).OnChange(func(_ *Cx, s string) { other = s }).Width(200))
	})
	h := headless(t, v)
	type view struct {
		caretX        float32
		quads, glyphs int
		focus         string
		composing     bool
	}
	look := func(id string) view {
		var r view
		h.do(func() {
			f := h.w.presented
			r = view{f.byID.get(id).caret.X, len(f.scene.Quads), len(f.scene.Glyphs), h.w.focus, h.w.composing}
		})
		return r
	}
	preedit := func(s string, caret int) { h.do(func() { h.w.preeditInput(s, caret) }) }

	h.Click("f")
	h.Press("left")
	before := look("f")
	preedit("nǐhǎo", len("nǐ"))
	during := look("f")
	if !during.composing || during.caretX <= before.caretX {
		t.Fatalf("composing %v, caret %v -> %v; want the caret inside the composition", during.composing, before.caretX, during.caretX)
	}
	if during.glyphs != before.glyphs+5 || during.quads != before.quads+1 {
		t.Fatalf("glyphs %d -> %d, quads %d -> %d; want the composition and its underline", before.glyphs, during.glyphs, before.quads, during.quads)
	}
	if n := h.Find("f"); value != "ab" || n.Value != "ab" {
		t.Fatalf("composition leaked into the value: %q, semantics %q", value, n.Value)
	}
	h.Focus("other")
	if got := look("f").focus; got != "f" {
		t.Fatalf("programmatic focus moved to %q while composing", got)
	}

	// Commit replaces the composition (the input method ends it).
	h.Type("你好")
	preedit("", 0)
	if after := look("f"); value != "a你好b" || after.composing || after.quads != before.quads {
		t.Fatalf("after commit: value %q composing %v quads %d", value, after.composing, after.quads)
	}

	// Multi-line: the placeholder gives way to the composition.
	h.Click("area")
	empty := look("area")
	preedit("zhong", 5)
	if got := look("area"); got.glyphs != empty.glyphs-len("Notes")+5 || got.caretX <= empty.caretX {
		t.Fatalf("area composition: glyphs %d -> %d, caret %v -> %v", empty.glyphs, got.glyphs, empty.caretX, got.caretX)
	}

	// A click elsewhere ends the composition and moves focus.
	h.Click("other")
	if got := look("other"); got.focus != "other" || got.composing || area != "" {
		t.Fatalf("after click: focus %q composing %v area %q", got.focus, got.composing, area)
	}
	// Composition without a focused text field is ignored.
	h.Press("escape")
	preedit("x", 1)
	if look("other").composing {
		t.Fatal("composition without a focused field")
	}
	noErrors(t, h)
}

// Headless.Dispatch runs an action from the focus, like a key binding, and
// returns the handler's error without reporting ErrInvalidInput.
func TestHeadlessDispatch(t *testing.T) {
	act := NewActionOf[int]("test.add", Mutate)
	sum := 0
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").On(act.Handle(func(cx *Cx, n int) error {
			if n < 0 {
				return fmt.Errorf("%w: negative", ErrInvalidInput)
			}
			sum += n
			return nil
		})).Child(Button("b", "B"))
	})
	h := headless(t, v)
	if err := h.Dispatch(act.With(2)); err != nil || sum != 2 {
		t.Fatalf("err %v sum %d", err, sum)
	}
	if err := h.Dispatch(act.With(-1)); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("err = %v", err)
	}
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("reported %v", errs)
	}
}
